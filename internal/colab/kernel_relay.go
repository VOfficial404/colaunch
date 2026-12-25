package colab

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	kernelFrameSize  = 16 << 10
	kernelWindow     = 8 // frames of credit per stream in each direction
	kernelStreams    = 32
	kernelPortLimit  = 64
	kernelWireLimit  = 64 << 10
	kernelStartLimit = 30 * time.Second
	kernelOpenLimit  = 8 * time.Second
	kernelWriteLimit = 5 * time.Second
	kernelHeartbeat  = 10 * time.Second
	kernelPongLimit  = 30 * time.Second
	kernelDeleteTime = 5 * time.Second
)

var (
	ErrKernelRelayRoute = errors.New("Jupyter kernel route unavailable")
	ErrKernelRelayBusy  = errors.New("Jupyter kernel relay busy")
	ErrKernelRelayPort  = errors.New("Jupyter kernel relay port not allowed")
	kernelIDPattern     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
)

//go:embed kernel_relay.py
var kernelRelaySource string

// KernelRelay forwards TCP to an immutable set of runtime loopback ports via
// one Jupyter channels WebSocket and one dedicated Python kernel.
type KernelRelay struct {
	ws      *websocket.Conn
	session string
	commID  string
	ports   map[int]struct{}
	done    chan struct{}
	cleaned chan struct{}
	wake    chan struct{}
	pong    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	streams map[string]*kernelStream
	nextID  uint64

	writerDone chan struct{} // nil if startup failed before the writer started
}

// OpenKernelRelay permits the built-in ComfyUI (8188) and llama-server (8765)
// runtime ports. The context covers startup. Close releases the running relay.
func OpenKernelRelay(ctx context.Context, conn *Connection, client *http.Client) (*KernelRelay, error) {
	return OpenKernelRelayForPorts(ctx, conn, client, 8188, 8765)
}

// OpenKernelRelayForPorts uses only the explicit runtime ports submitted by the
// caller. Pass the session's configured remote ports, not request-derived ports.
func OpenKernelRelayForPorts(ctx context.Context, conn *Connection, client *http.Client, ports ...int) (*KernelRelay, error) {
	if len(ports) == 0 || len(ports) > kernelPortLimit {
		return nil, ErrKernelRelayPort
	}
	ports = slices.Clone(ports)
	allowed := make(map[int]struct{}, len(ports))
	for _, port := range ports {
		if port < 1 || port > 65535 || port == 8080 { // Colab Jupyter itself
			return nil, ErrKernelRelayPort
		}
		allowed[port] = struct{}{}
	}
	endpoint, err := kernelAPIURL(conn)
	if err != nil {
		return nil, err
	}
	session, commID := rand.Text(), rand.Text()
	ctx, cancel := context.WithTimeout(ctx, kernelStartLimit)
	defer cancel()
	client = proxyWebSocketClient(client)
	client.Jar = nil // Native proxy credentials, without browser cookies or XSRF state.
	header := make(http.Header)
	header.Set(proxyTokenHeader, conn.Token)
	header.Set(clientAgentHeader, ClientAgent)

	owned, err := startRelayKernel(ctx, client, endpoint, header)
	if err != nil {
		return nil, err
	}
	r := &KernelRelay{
		session: session, commID: commID, ports: allowed,
		done: make(chan struct{}), cleaned: make(chan struct{}), wake: make(chan struct{}, 1),
		pong: make(chan struct{}, 1), streams: make(map[string]*kernelStream),
	}
	go r.cleanup(client, owned, header)

	channels := appendKernelPath(owned, "/channels")
	channels.Scheme = "wss"
	channels.RawQuery = url.Values{
		"session_id": {session}, "colab-runtime-proxy-token": {conn.Token},
	}.Encode()
	r.ws, err = dialKernelChannels(ctx, channels, client, header)
	if err == nil {
		r.ws.SetReadLimit(kernelWireLimit)
		err = r.bootstrap(ctx, ports)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		r.Close()
		return nil, err
	}
	r.writerDone = make(chan struct{})
	go r.readLoop()
	go r.writeLoop()
	return r, nil
}

func kernelAPIURL(conn *Connection) (*url.URL, error) {
	if conn == nil || conn.Token == "" {
		return nil, fmt.Errorf("colab: Jupyter relay: %w", ErrRuntimeProxyAuth)
	}
	base, err := url.Parse(conn.URL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		base.Opaque != "" || base.ForceQuery || base.RawQuery != "" || strings.Contains(conn.URL, "#") {
		return nil, fmt.Errorf("colab: invalid HTTPS runtime URL: %w", ErrKernelRelayRoute)
	}
	return appendKernelPath(base, "/api/kernels"), nil
}

func appendKernelPath(base *url.URL, suffix string) *url.URL {
	next := *base
	escaped := base.EscapedPath()
	if strings.HasSuffix(escaped, "/") {
		next.Path = strings.TrimSuffix(next.Path, "/")
	}
	next.Path += suffix
	next.RawPath = strings.TrimSuffix(escaped, "/") + suffix
	return &next
}

func kernelHTTPError(operation string, status int) error {
	var cause error
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		cause = ErrRuntimeProxyAuth
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusGone, http.StatusNotImplemented:
		cause = ErrKernelRelayRoute
	case http.StatusConflict, http.StatusLocked, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		cause = ErrKernelRelayBusy
	}
	if status >= 300 && status < 400 {
		cause = ErrKernelRelayRoute
	}
	if cause != nil {
		return fmt.Errorf("colab: Jupyter %s: HTTP %d: %w", operation, status, cause)
	}
	return fmt.Errorf("colab: Jupyter %s: HTTP %d", operation, status)
}

func kernelIOError(ctx context.Context, err error, operation string) error {
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, cause) {
			return fmt.Errorf("colab: Jupyter %s: %w", operation, cause)
		}
	}
	// net/http and WebSocket errors can include the URL or a response body.
	return fmt.Errorf("colab: Jupyter %s failed", operation)
}

func startRelayKernel(ctx context.Context, client *http.Client, endpoint *url.URL, header http.Header) (*url.URL, error) {
	type result struct {
		owned *url.URL
		err   error
	}
	created := make(chan result)
	go func() {
		if ctx.Err() != nil {
			return
		}
		// A canceled caller can return immediately. Once POST is in flight,
		// keep reading its response so we can delete a kernel created late.
		createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), kernelStartLimit)
		owned, err := createRelayKernel(createCtx, client, endpoint, header)
		cancel()
		select {
		case created <- result{owned, err}:
		case <-ctx.Done():
			if owned != nil {
				deleteRelayKernel(client, owned, header)
			}
		}
	}()
	select {
	case result := <-created:
		return result.owned, result.err
	case <-ctx.Done():
		return nil, kernelIOError(ctx, ctx.Err(), "create kernel")
	}
}

func createRelayKernel(ctx context.Context, client *http.Client, endpoint *url.URL, header http.Header) (*url.URL, error) {
	// With no kernel_id Jupyter's POST always creates a separate kernel.
	// Confirm the 201 model and its Location before using or deleting it.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewBufferString(`{"name":"python3"}`))
	if err != nil {
		return nil, kernelIOError(ctx, err, "create kernel")
	}
	req.Header = header.Clone()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, kernelIOError(ctx, err, "create kernel")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return nil, kernelHTTPError("create kernel", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, kernelWireLimit+1))
	if err != nil {
		return nil, kernelIOError(ctx, err, "read created kernel")
	}
	var model struct{ ID, Name string }
	location, locErr := resp.Location()
	if len(data) > kernelWireLimit || json.Unmarshal(data, &model) != nil || !kernelIDPattern.MatchString(model.ID) ||
		model.Name != "python3" || locErr != nil {
		return nil, errors.New("colab: Jupyter did not confirm creation of a Python kernel")
	}
	owned := appendKernelPath(endpoint, "/"+model.ID)
	if location.Scheme != owned.Scheme || location.Host != owned.Host || location.EscapedPath() != owned.EscapedPath() ||
		location.User != nil || location.RawQuery != "" || location.ForceQuery || location.Fragment != "" {
		return nil, errors.New("colab: Jupyter returned an unexpected created kernel location")
	}
	return owned, nil
}

func dialKernelChannels(ctx context.Context, channels *url.URL, client *http.Client, header http.Header) (*websocket.Conn, error) {
	// No Sec-WebSocket-Protocol selects Jupyter's default JSON wire protocol.
	ws, resp, err := websocket.Dial(ctx, channels.String(), &websocket.DialOptions{HTTPHeader: header, HTTPClient: client})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, kernelHTTPError("channels handshake", resp.StatusCode)
		}
		return nil, kernelIOError(ctx, err, "channels handshake")
	}
	return ws, nil
}

func (r *KernelRelay) cleanup(client *http.Client, owned *url.URL, header http.Header) {
	<-r.done
	defer close(r.cleaned)
	r.mu.Lock()
	streams := r.streams
	r.streams = nil
	r.mu.Unlock()
	for _, stream := range streams {
		stream.mu.Lock()
		stream.stop(net.ErrClosed, true)
		stream.mu.Unlock()
	}
	if r.ws != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		// A frame already selected by writeLoop must not follow comm_close.
		// Share the shutdown deadline so a stalled writer cannot delay DELETE.
		if r.writerDone != nil {
			select {
			case <-r.writerDone:
			case <-ctx.Done():
			}
		}
		if ctx.Err() == nil {
			_ = r.send(ctx, "comm_close", kernelComm{ID: r.commID})
		}
		cancel()
		_ = r.ws.CloseNow()
	}
	deleteRelayKernel(client, owned, header)
}

func deleteRelayKernel(client *http.Client, owned *url.URL, header http.Header) {
	ctx, cancel := context.WithTimeout(context.Background(), kernelDeleteTime)
	defer cancel()
	for attempt := range 3 {
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * 200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, owned.String(), nil)
		if err != nil {
			return
		}
		req.Header = header.Clone()
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
				return
			}
		}
	}
}

// Done closes when the relay stops accepting work. Kernel deletion is bounded
// and runs in the background.
func (r *KernelRelay) Done() <-chan struct{} { return r.done }

func (r *KernelRelay) Close() error {
	r.once.Do(func() { close(r.done) })
	return nil
}

// DialPort returns only after the runtime TCP connect has been acknowledged.
// The dial context does not control the returned connection's lifetime.
func (r *KernelRelay) DialPort(ctx context.Context, port int) (net.Conn, error) {
	if _, ok := r.ports[port]; !ok {
		return nil, fmt.Errorf("%w: %d", ErrKernelRelayPort, port)
	}
	ctx, cancel := context.WithTimeout(ctx, kernelOpenLimit)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	select {
	case <-r.done:
		r.mu.Unlock()
		return nil, net.ErrClosed
	default:
	}
	if len(r.streams) >= kernelStreams {
		r.mu.Unlock()
		return nil, ErrKernelRelayBusy
	}
	r.nextID++
	stream := &kernelStream{relay: r, id: strconv.FormatUint(r.nextID, 10), port: port, changed: make(chan struct{})}
	r.streams[stream.id] = stream
	r.mu.Unlock()
	r.notifyWriter()

	stream.mu.Lock()
	defer stream.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			stream.stop(err, true)
			return nil, err
		}
		if err := stream.err(); err != nil {
			return nil, err
		}
		if stream.opened {
			return stream, nil
		}
		changed := stream.changed
		stream.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		case <-r.done:
		}
		stream.mu.Lock()
	}
}
