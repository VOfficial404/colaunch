package colab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

type kernelStream struct {
	relay *KernelRelay
	id    string
	port  int

	mu        sync.Mutex
	changed   chan struct{}
	failure   error
	closed    bool
	reset     bool
	requested bool
	opened    bool

	in         [][]byte
	out        [][]byte
	pendingACK int
	inFlight   int
	readFIN    bool
	writeFIN   bool
	finSent    bool
	readUntil  time.Time
	writeUntil time.Time
}

var _ net.Conn = (*kernelStream)(nil)

// The caller holds mu for state changes and queue operations.
func (s *kernelStream) signal() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *kernelStream) stop(err error, reset bool) {
	if reset {
		s.in = nil
	}
	if s.failure == nil {
		s.failure = err
		s.reset = reset
		s.out = nil
		s.signal()
		s.relay.notifyWriter()
	}
}

func (s *kernelStream) err() error {
	select {
	case <-s.relay.done:
		return net.ErrClosed
	default:
	}
	if s.closed {
		return net.ErrClosed
	}
	return s.failure
}

func (s *kernelStream) receive(f kernelFrame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return
	}
	switch f.Op {
	case "opened":
		if s.requested && !s.opened {
			s.opened = true
			s.signal()
			return
		}
	case "error":
		if s.requested {
			s.stop(kernelStreamError(f.Code, s.port), false)
			return
		}
	case "data":
		if s.opened && !s.readFIN && len(f.Data) > 0 && len(f.Data) <= kernelFrameSize && len(s.in)+s.pendingACK < kernelWindow {
			s.in = append(s.in, f.Data)
			s.signal()
			return
		}
	case "credit":
		if s.opened && f.N > 0 && f.N <= s.inFlight {
			s.inFlight -= f.N
			s.signal()
			return
		}
	case "fin":
		if s.opened && !s.readFIN {
			s.readFIN = true
			s.signal()
			s.relay.notifyWriter()
			return
		}
	}
	s.stop(errors.New("colab: invalid Jupyter stream frame"), true)
}

func kernelStreamError(code string, port int) error {
	var cause error
	switch code {
	case "busy":
		cause = ErrKernelRelayBusy
	case "port":
		cause = ErrKernelRelayPort
	case "timeout":
		cause = context.DeadlineExceeded
	case "refused":
		cause = errors.New("loopback TCP connection refused")
	default:
		cause = errors.New("loopback TCP stream failed")
	}
	return fmt.Errorf("colab: Jupyter relay port %d: %w", port, cause)
}

func (s *kernelStream) nextFrame() (kernelFrame, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	frame := kernelFrame{ID: s.id}
	switch {
	case s.failure != nil:
		if s.reset && s.requested {
			frame.Op = "reset"
		}
		return frame, true
	case !s.requested:
		s.requested = true
		frame.Op, frame.Port = "open", s.port
	case s.pendingACK > 0:
		frame.Op, frame.N = "credit", s.pendingACK
		s.pendingACK = 0
	case len(s.out) > 0:
		frame.Op, frame.Data = "data", s.out[0]
		s.out[0] = nil
		s.out = s.out[1:]
		s.inFlight++
	case s.writeFIN && !s.finSent:
		s.finSent = true
		frame.Op = "fin"
	case s.finSent && s.readFIN && len(s.in) == 0:
		return frame, true
	}
	return frame, false
}

func (s *kernelStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if err := s.err(); err != nil && (len(s.in) == 0 || errors.Is(err, net.ErrClosed)) {
			return 0, err
		}
		if !s.readUntil.IsZero() && !time.Now().Before(s.readUntil) {
			return 0, os.ErrDeadlineExceeded
		}
		if len(s.in) > 0 {
			n := copy(p, s.in[0])
			if n == len(s.in[0]) {
				s.in[0] = nil
				s.in = s.in[1:]
				s.pendingACK++
				s.relay.notifyWriter()
			} else {
				s.in[0] = s.in[0][n:]
			}
			return n, nil
		}
		if s.readFIN {
			return 0, io.EOF
		}
		s.wait(s.readUntil)
	}
}

func (s *kernelStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	written := 0
	for len(p) > 0 {
		if err := s.err(); err != nil {
			return written, err
		}
		if s.writeFIN {
			return written, net.ErrClosed
		}
		if !s.writeUntil.IsZero() && !time.Now().Before(s.writeUntil) {
			return written, os.ErrDeadlineExceeded
		}
		if len(s.out)+s.inFlight == kernelWindow {
			s.wait(s.writeUntil)
			continue
		}
		n := min(len(p), kernelFrameSize)
		s.out = append(s.out, append([]byte(nil), p[:n]...))
		s.relay.notifyWriter()
		written += n
		p = p[n:]
	}
	return written, nil
}

func (s *kernelStream) wait(deadline time.Time) {
	changed := s.changed
	var timeout <-chan time.Time
	if !deadline.IsZero() {
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		timeout = timer.C
	}
	s.mu.Unlock()
	select {
	case <-changed:
	case <-timeout:
	case <-s.relay.done:
	}
	s.mu.Lock()
}

// CloseWrite sends FIN after queued bytes while keeping the read side open.
func (s *kernelStream) CloseWrite() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.err(); err != nil {
		return err
	}
	s.writeFIN = true
	s.signal()
	s.relay.notifyWriter()
	return nil
}

func (s *kernelStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// After both FINs, let the writer finish any pending outbound data and
	// FIN. A caller commonly closes as soon as both copies have returned.
	if !s.closed {
		s.closed = true
		if s.writeFIN && s.readFIN && len(s.in) == 0 {
			s.signal()
			s.relay.notifyWriter()
		} else {
			s.stop(net.ErrClosed, true)
		}
	}
	return nil
}

func (s *kernelStream) LocalAddr() net.Addr { return kernelRelayAddr("jupyter-kernel") }
func (s *kernelStream) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: s.port}
}

type kernelRelayAddr string

func (a kernelRelayAddr) Network() string { return "jupyter" }
func (a kernelRelayAddr) String() string  { return string(a) }

func (s *kernelStream) SetDeadline(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readUntil, s.writeUntil = t, t
	s.signal()
	return s.err()
}

func (s *kernelStream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readUntil = t
	s.signal()
	return s.err()
}

func (s *kernelStream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeUntil = t
	s.signal()
	return s.err()
}
