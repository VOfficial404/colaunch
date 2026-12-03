package colab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"colaunch/internal/i18n"

	"golang.org/x/crypto/ssh"
)

// AgentPath is where agent.py is uploaded on the runtime (agent.Path).
const AgentPath = "/content/colaunch/agent.py"

// ErrForwardStalled reports a direct-tcpip open the server left unanswered.
var ErrForwardStalled = transportError("transport.forward_stalled")

const (
	relayStderrLimit = 4 << 10
	// relayExitWait is how long an EOF before any output waits for the
	// relay's exit status, which reports why it could not connect.
	relayExitWait = 500 * time.Millisecond
)

// DialPortWithin opens a direct-tcpip channel like DialPort, but gives up
// after wait without closing the connection: some servers run commands on
// it while leaving forwarding requests unanswered. A channel that opens
// after the caller gave up is closed.
func (s *SSH) DialPortWithin(ctx context.Context, port int, wait time.Duration) (net.Conn, error) {
	if port < 1 || port > 65535 {
		return nil, errors.New(i18n.T("transport.port_invalid"))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-s.done:
		return nil, ErrSSHClosed
	default:
	}
	type result struct {
		conn net.Conn
		err  error
	}
	opened := make(chan result, 1)
	go func() {
		conn, err := s.client.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		opened <- result{conn, err}
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case r := <-opened:
		if r.err == nil {
			return r.conn, nil
		}
		var rejected *ssh.OpenChannelError
		if errors.As(r.err, &rejected) {
			return nil, &ssh.OpenChannelError{Reason: rejected.Reason, Message: redactSSHToken(rejected.Message, s.token)}
		}
		s.Close()
		return nil, s.operationError(r.err)
	case <-timer.C:
	case <-ctx.Done():
	}
	go func() {
		if r := <-opened; r.err == nil {
			r.conn.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %w", ErrForwardStalled, context.DeadlineExceeded)
}

// RelayPort carries a connection to the runtime's loopback port through
// `agent.py relay` on an exec channel, for servers without direct-tcpip.
// The command's stdout is read and its stdin written; CloseWrite ends stdin.
func (s *SSH) RelayPort(ctx context.Context, port int) (net.Conn, error) {
	if port < 1 || port > 65535 {
		return nil, errors.New(i18n.T("transport.port_invalid"))
	}
	sess, err := openSSHChannel(ctx, s, s.client.NewSession)
	if err != nil {
		return nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, s.operationError(err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, s.operationError(err)
	}
	c := &relayConn{sess: sess, stdin: stdin, stdout: stdout, port: port, token: s.token, exited: make(chan struct{})}
	sess.Stderr = &c.stderr
	started := make(chan error, 1)
	go func() {
		started <- sess.Start(fmt.Sprintf("python3 -u %s relay %d", AgentPath, port))
	}()
	select {
	case err := <-started:
		if err != nil {
			sess.Close()
			return nil, s.operationError(err)
		}
	case <-ctx.Done():
		go sess.Close()
		return nil, ctx.Err()
	}
	go func() {
		c.exitErr = sess.Wait()
		close(c.exited)
	}()
	return c, nil
}

// relayConn is a net.Conn over a relay command's stdin and stdout.
type relayConn struct {
	sess   *ssh.Session
	stdin  io.WriteCloser
	stdout io.Reader
	stderr boundedBuffer
	port   int
	token  string

	read    atomic.Int64
	exited  chan struct{}
	exitErr error
	once    sync.Once
}

var _ net.Conn = (*relayConn)(nil)

// Read reports the relay's own failure, such as a refused connection, in
// place of the EOF that follows it.
func (c *relayConn) Read(p []byte) (int, error) {
	n, err := c.stdout.Read(p)
	c.read.Add(int64(n))
	if errors.Is(err, io.EOF) {
		// A relay that connected may keep running after its output ends,
		// while it carries the other direction. One that couldn't connect
		// printed nothing and exits at once.
		wait := relayExitWait
		if c.read.Load() > 0 {
			wait = 0
		}
		select {
		case <-c.exited:
		default:
			select {
			case <-c.exited:
			case <-time.After(wait):
				return n, err
			}
		}
		var exit *ssh.ExitError
		if errors.As(c.exitErr, &exit) && exit.ExitStatus() != 0 {
			reason := strings.TrimSpace(redactSSHToken(c.stderr.String(), c.token))
			return n, errors.New(i18n.F("transport.relay_failed", c.port, exit.ExitStatus(), reason))
		}
	}
	return n, err
}

func (c *relayConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }

// CloseWrite ends the command's stdin, which the relay passes on as a half-close.
func (c *relayConn) CloseWrite() error { return c.stdin.Close() }

// Close ends the command's SSH channel.
func (c *relayConn) Close() error {
	c.once.Do(func() { c.sess.Close() })
	return nil
}

func (c *relayConn) LocalAddr() net.Addr { return relayAddr("ssh-exec") }
func (c *relayConn) RemoteAddr() net.Addr {
	return relayAddr(net.JoinHostPort("127.0.0.1", strconv.Itoa(c.port)))
}

// Deadlines aren't supported by SSH channels; callers bound the relay with Close.
func (c *relayConn) SetDeadline(time.Time) error      { return nil }
func (c *relayConn) SetReadDeadline(time.Time) error  { return nil }
func (c *relayConn) SetWriteDeadline(time.Time) error { return nil }

type relayAddr string

func (a relayAddr) Network() string { return "ssh-relay" }
func (a relayAddr) String() string  { return string(a) }

// boundedBuffer keeps the first relayStderrLimit bytes written to it.
type boundedBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := relayStderrLimit - len(b.buf); room > 0 {
		b.buf = append(b.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
