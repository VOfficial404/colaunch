package core

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/plugins"

	"github.com/coder/websocket"
)

type forwardRelay struct {
	done chan struct{}
	once sync.Once
	dial func(context.Context, int) (net.Conn, error)
}

func newForwardRelay(dial func(context.Context, int) (net.Conn, error)) *forwardRelay {
	return &forwardRelay{done: make(chan struct{}), dial: dial}
}

func (r *forwardRelay) DialPort(ctx context.Context, port int) (net.Conn, error) {
	select {
	case <-r.done:
		return nil, net.ErrClosed
	default:
		return r.dial(ctx, port)
	}
}

func (r *forwardRelay) Done() <-chan struct{} { return r.done }
func (r *forwardRelay) Close() error {
	r.once.Do(func() { close(r.done) })
	return nil
}

func localRelay(t *testing.T, backends map[int]*httptest.Server) *forwardRelay {
	t.Helper()
	return newForwardRelay(func(ctx context.Context, port int) (net.Conn, error) {
		backend := backends[port]
		if backend == nil {
			t.Errorf("unexpected relay port %d", port)
			return nil, net.ErrClosed
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", backend.Listener.Addr().String())
	})
}

func runtimeRefresh(t *testing.T, fresh *colab.Connection, lookups *atomic.Int32) *Account {
	t.Helper()
	a := acct("a@example.com")
	a.Client = &colab.Client{
		Token: func(context.Context) (string, error) { return "access-token", nil },
		HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.URL.Path != "/v1beta/runtimes/test-runtime" {
				t.Errorf("unexpected runtime request: %s %s", r.Method, r.URL.Path)
			}
			lookups.Add(1)
			return forwardRuntimeResponse(r, fresh), nil
		})},
	}
	return a
}

func noControlTransport(t *testing.T, m *Manager) {
	t.Helper()
	m.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected control or port proxy request: %s %s", r.Method, r.URL.Path)
		return nil, errors.New("unexpected transport")
	})}
}

func TestKernelForwardsShareAuthAndPreserveAppTraffic(t *testing.T) {
	var stats, webGets, models atomic.Int32
	comfyBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.CloseNow()
			kind, body, err := ws.Read(r.Context())
			if err == nil {
				err = ws.Write(r.Context(), kind, body)
			}
			if err != nil {
				t.Error(err)
			}
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/system_stats" {
			t.Errorf("unexpected Comfy probe: %s %s", r.Method, r.URL.Path)
		}
		stats.Add(1)
		fmt.Fprint(w, `{"system":{"os":"test"}}`)
	}))
	defer comfyBackend.Close()
	webBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/missing" {
			t.Errorf("unexpected Web request: %s %s", r.Method, r.URL.Path)
		}
		webGets.Add(1)
		http.NotFound(w, r)
	}))
	defer webBackend.Close()
	next := make(chan struct{})
	apiBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			models.Add(1)
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
		case "/v1/chat/completions":
			body, err := io.ReadAll(r.Body)
			if err != nil || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer app-key" || string(body) != `{"stream":true}` {
				t.Errorf("unexpected API request: %s %q %v", r.Method, body, err)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: one\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-next:
				fmt.Fprint(w, "data: two\n\n")
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("first event was not streamed to the local client")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer apiBackend.Close()

	var opens, lookups atomic.Int32
	old := &colab.Connection{URL: "https://original.invalid/runtime", Token: "old"}
	fresh := &colab.Connection{URL: old.URL, Token: "fresh"}
	a := runtimeRefresh(t, fresh, &lookups)
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	noControlTransport(t, m)
	wait := forwardPosts(t, m)
	s := &Session{rid: "test-runtime", conn: old, Phase: PhaseRunning, announceHTTP: plugins.PortComfy}
	m.Sessions = []*Session{s}
	ready := 0
	m.Notify = func(kind, _, text string) {
		if kind == "success" {
			ready++
			if !strings.HasPrefix(text, "http://127.0.0.1:") {
				t.Errorf("ready notice is missing the loopback URL: %q", text)
			}
		}
	}
	r := localRelay(t, map[int]*httptest.Server{8188: comfyBackend, 8765: apiBackend, 8090: webBackend})
	m.openKernel = func(_ context.Context, conn *colab.Connection, client *http.Client, ports ...int) (kernelRelay, error) {
		n := opens.Add(1)
		if conn.URL != old.URL || client != m.http || !slices.Equal(ports, []int{8188, 8765, 8090}) {
			t.Errorf("relay opened with an unexpected URL, client or ports %v", ports)
		}
		if n == 1 && conn.Token == old.Token {
			return nil, fmt.Errorf("handshake rejected: %w", colab.ErrRuntimeProxyAuth)
		}
		if n != 2 || conn.Token != fresh.Token {
			t.Errorf("unexpected open %d or credentials", n)
		}
		return r, nil
	}
	m.forwardAll(s, a, 0, []plugins.Port{
		{Remote: 8188, Kind: plugins.PortComfy, Path: "/"},
		{Remote: 8765, Kind: plugins.PortOpenAI, Path: "/"},
		{Remote: 8090, Kind: plugins.PortWeb, Path: "/missing"},
	}, []plugins.Port{{Remote: 9000, Kind: plugins.PortTCP}})
	wait(func() bool { return len(s.Forwards) == 4 })
	comfy, api, web, tcp := s.Forwards[0], s.Forwards[1], s.Forwards[2], s.Forwards[3]
	if !comfy.Checking || comfy.Address() != "" || !tcp.Extra || tcp.kernel != nil || tcp.Checking {
		t.Fatal("ComfyUI was advertised before its check or the extra TCP forward used the relay")
	}
	wait(func() bool { return !comfy.Checking && !api.Checking && !web.Checking })
	if !comfy.Verified || !api.Verified || !web.Verified || ready != 1 || stats.Load() != 1 || models.Load() != 1 || webGets.Load() != 1 {
		t.Fatalf("unexpected probes or notice: stats %d, models %d, web %d, notices %d", stats.Load(), models.Load(), webGets.Load(), ready)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://"+comfy.Address()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if _, data, err := ws.Read(ctx); err != nil || string(data) != "hello" {
		t.Fatalf("WebSocket echo %q, %v", data, err)
	}

	for _, app := range []struct {
		url    string
		status int
	}{{"http://" + api.Address() + "/v1/models", http.StatusUnauthorized}, {web.URL(), http.StatusNotFound}} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, app.url, nil)
		resp, err := localForwardHTTP.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != app.status {
			t.Fatalf("application response was rewritten: %s", resp.Status)
		}
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+api.Address()+"/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	req.Header.Set("Authorization", "Bearer app-key")
	resp, err := localForwardHTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	if first, err := reader.ReadString('\n'); err != nil || first != "data: one\n" {
		t.Fatalf("first SSE event %q, %v", first, err)
	}
	close(next)
	if rest, err := io.ReadAll(reader); err != nil || string(rest) != "\ndata: two\n\n" {
		t.Fatalf("rest of SSE stream %q, %v", rest, err)
	}
	if lookups.Load() != 1 || opens.Load() != 2 || models.Load() != 2 || webGets.Load() != 2 {
		t.Fatalf("application errors refreshed credentials or replayed a request: lookups %d, opened %d, models %d, web %d", lookups.Load(), opens.Load(), models.Load(), webGets.Load())
	}
}

func TestKernelForwardOpeningFailureStaysOnRelay(t *testing.T) {
	for _, tc := range []struct {
		name          string
		err           error
		opens, reload int32
	}{
		{"persistent auth refusal", &colab.APIError{Status: http.StatusForbidden}, 2, 1},
		{"missing relay route", colab.ErrKernelRelayRoute, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opens, lookups atomic.Int32
			conn := &colab.Connection{URL: "https://original.invalid/runtime", Token: "old"}
			a := runtimeRefresh(t, &colab.Connection{URL: conn.URL, Token: "fresh"}, &lookups)
			m := New(t.TempDir(), mapSecrets{})
			defer m.Close()
			noControlTransport(t, m)
			wait := forwardPosts(t, m)
			s := &Session{rid: "test-runtime", conn: conn, Phase: PhaseRunning, announceHTTP: plugins.PortComfy}
			m.Sessions = []*Session{s}
			m.openKernel = func(context.Context, *colab.Connection, *http.Client, ...int) (kernelRelay, error) {
				opens.Add(1)
				return nil, tc.err
			}
			m.forwardAll(s, a, 0, []plugins.Port{
				{Remote: 8188, Kind: plugins.PortComfy}, {Remote: 8765, Kind: plugins.PortOpenAI},
			}, nil)
			wait(func() bool { return len(s.Forwards) == 2 && !s.Forwards[0].Checking && !s.Forwards[1].Checking })
			f := s.Forwards[0]
			if f.Address() != "" || f.CheckErr == "" || s.announceHTTP != plugins.PortComfy || opens.Load() != tc.opens || lookups.Load() != tc.reload {
				t.Fatalf("unexpected failed relay check: opens %d, refreshes %d, state %+v", opens.Load(), lookups.Load(), f)
			}
		})
	}
}

func TestKernelForwardRechecksSameListenerAfterDrop(t *testing.T) {
	var valid atomic.Bool
	var stats atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/system_stats" {
			t.Errorf("unexpected readiness request: %s %s", r.Method, r.URL.Path)
		}
		stats.Add(1)
		if valid.Load() {
			fmt.Fprint(w, `{"system":{"os":"test"}}`)
			return
		}
		fmt.Fprint(w, `{"unrelated":true}`)
	}))
	defer backend.Close()
	backends := map[int]*httptest.Server{8188: backend}
	first, second := localRelay(t, backends), localRelay(t, backends)
	allowReplacement := make(chan struct{})
	var opens atomic.Int32
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	noControlTransport(t, m)
	wait := forwardPosts(t, m)
	s := &Session{rid: "test-runtime", conn: &colab.Connection{Token: "old"}, Phase: PhaseRunning, announceHTTP: plugins.PortComfy}
	m.Sessions = []*Session{s}
	ready, alerts := 0, 0
	m.Notify = func(kind, _, _ string) {
		if kind == "success" {
			ready++
		}
	}
	m.Alert = func(event, _, _ string) {
		if event == "ready" {
			alerts++
		}
	}
	m.openKernel = func(ctx context.Context, _ *colab.Connection, _ *http.Client, _ ...int) (kernelRelay, error) {
		switch opens.Add(1) {
		case 1:
			return first, nil
		case 2:
			select {
			case <-allowReplacement:
				return second, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			t.Error("unexpected extra relay open")
			return nil, net.ErrClosed
		}
	}
	m.forwardAll(s, nil, 0, []plugins.Port{{Remote: 8188, Kind: plugins.PortComfy}}, nil)
	wait(func() bool { return len(s.Forwards) == 1 && !s.Forwards[0].Checking })
	f := s.Forwards[0]
	if f.Address() != "" || f.CheckErr == "" || ready != 0 || alerts != 0 || stats.Load() != 1 {
		t.Fatal("an unrelated JSON response marked ComfyUI as ready")
	}
	valid.Store(true)
	m.RetryForward(s, f)
	wait(func() bool { return f.Verified })
	addr := f.Address()
	if addr == "" || ready != 1 || alerts != 1 || stats.Load() != 2 {
		t.Fatal("real ComfyUI statistics did not verify the listener and announce readiness")
	}
	first.Close()
	if f.Address() != "" {
		t.Fatal("disconnected ComfyUI stayed available before the UI processed the disconnect")
	}
	wait(func() bool { return f.Checking && !f.Verified })
	close(allowReplacement)
	wait(func() bool { return f.Verified })
	if f.Address() != addr || stats.Load() != 3 || ready != 1 || alerts != 1 || opens.Load() != 2 {
		t.Fatal("the replacement did not reverify the same listener exactly once")
	}
	m.Close()
	select {
	case <-second.Done():
	default:
		t.Fatal("closing the manager left the shared relay alive")
	}
}

func TestReattachOpensKernelForwardWhileControlIsBusy(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/system_stats" {
			t.Errorf("unexpected readiness request: %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `{"system":{"os":"test"}}`)
	}))
	defer backend.Close()
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	noControlTransport(t, m)
	wait := forwardPosts(t, m)
	var lookups atomic.Int32
	a := runtimeRefresh(t, &colab.Connection{URL: "https://original.invalid/runtime", Token: "old"}, &lookups)
	s := &Session{rid: "test-runtime", Phase: PhaseReattaching}
	s.Account = a.Email
	s.Result = &plugins.Result{Ports: []plugins.Port{{Remote: 8188, Kind: plugins.PortComfy}}}
	m.Sessions = []*Session{s}
	unlock, err := s.lockTransport(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	m.openKernel = func(context.Context, *colab.Connection, *http.Client, ...int) (kernelRelay, error) {
		return localRelay(t, map[int]*httptest.Server{8188: backend}), nil
	}
	done := make(chan struct{})
	go func() { defer close(done); m.reattach(s, a) }()
	defer func() {
		m.Close()
		<-done
	}()
	wait(func() bool { return len(s.Forwards) == 1 && s.Forwards[0].Verified })
	if s.Phase != PhaseReattaching || lookups.Load() != 1 || s.Forwards[0].Address() == "" {
		t.Fatal("restored forward did not verify independently of the control connection")
	}
}

func TestWatchRestoresHTTPAfterControlFailure(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer backend.Close()
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	var controls, lookups atomic.Int32
	m.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/colab/ssh" {
			t.Errorf("unexpected control request %s", r.URL.Path)
		}
		controls.Add(1)
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody, Request: r}, nil
	})}
	wait := forwardPosts(t, m)
	a := runtimeRefresh(t, &colab.Connection{URL: "https://original.invalid", Token: "old"}, &lookups)
	s := &Session{rid: "test-runtime", Phase: PhaseRunning}
	s.Result = &plugins.Result{Ports: []plugins.Port{{Remote: 8090, Kind: plugins.PortWeb}}}
	m.Sessions = []*Session{s}
	r := localRelay(t, map[int]*httptest.Server{8090: backend})
	m.openKernel = func(context.Context, *colab.Connection, *http.Client, ...int) (kernelRelay, error) {
		return r, nil
	}
	go m.watch(s, a)
	wait(func() bool { return len(s.Forwards) == 1 && s.Forwards[0].Verified })
	if controls.Load() != 1 || lookups.Load() != 1 || s.Status != nil {
		t.Fatal("watcher failed to restore HTTP independently of the SSH channel")
	}
}

func TestKernelRefreshCannotCrossRuntimeIDs(t *testing.T) {
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	old := &colab.Connection{Token: "old"}
	other := &colab.Connection{Token: "other"}
	s := &Session{rid: "test-runtime", conn: old}
	m.Sessions = []*Session{s}
	refreshing, finishRefresh := make(chan struct{}), make(chan struct{})
	a := acct("a@example.com")
	a.Client = &colab.Client{
		Token: func(context.Context) (string, error) { return "access-token", nil },
		HTTP: &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/v1beta/runtimes/test-runtime" {
				t.Errorf("unexpected refresh path %s", req.URL.Path)
			}
			close(refreshing)
			<-finishRefresh
			return forwardRuntimeResponse(req, &colab.Connection{Token: "fresh"}), nil
		})},
	}
	var opens atomic.Int32
	m.openKernel = func(context.Context, *colab.Connection, *http.Client, ...int) (kernelRelay, error) {
		opens.Add(1)
		return nil, colab.ErrRuntimeProxyAuth
	}
	k := m.kernelForwards(s, a, 0, []int{8188})
	result := make(chan error, 1)
	go func() {
		_, err := m.acquireKernel(t.Context(), s, k)
		result <- err
	}()
	select {
	case <-refreshing:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for credential refresh")
	}
	s.mu.Lock()
	s.rid, s.conn = "another-runtime", other
	s.mu.Unlock()
	close(finishRefresh)
	select {
	case err := <-result:
		if !errors.Is(err, errReplaced) {
			t.Fatalf("stale refresh returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the relay to reject stale credentials")
	}
	if next := m.kernelForwards(s, a, 0, []int{8188}); next == k || next.rid != "another-runtime" || s.conn != other || opens.Load() != 1 {
		t.Fatal("a refresh from the old runtime was reused after reassignment")
	}
}

func TestStopCancelsKernelOpenAndDiscardsLateSuccess(t *testing.T) {
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	wait := forwardPosts(t, m)
	s := &Session{rid: "test-runtime", conn: &colab.Connection{Token: "test"}, Phase: PhaseRunning, announceHTTP: plugins.PortComfy}
	m.Sessions = []*Session{s}
	a := releaseAccount("owner@example.com", func(*http.Request) (int, string) { return 204, "" })
	s.Account, m.Accounts = a.Email, []*Account{a}
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r := localRelay(t, nil)
	m.openKernel = func(ctx context.Context, _ *colab.Connection, _ *http.Client, _ ...int) (kernelRelay, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release
		return r, nil
	}
	m.Notify = func(kind, _, _ string) {
		if kind == "success" {
			t.Error("a canceled check announced readiness")
		}
	}
	m.forwardAll(s, nil, 0, []plugins.Port{{Remote: 8188, Kind: plugins.PortComfy}}, nil)
	wait(func() bool { return len(s.Forwards) == 1 })
	f := s.Forwards[0]
	await := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for relay lifecycle event")
		}
	}
	await(started)
	m.Stop(s, "user")
	await(canceled)
	close(release)
	await(r.Done())
	wait(func() bool { return s.Phase == PhaseStopped })
	if len(s.Forwards) != 0 || f.Verified || m.hasForward(s, f, 0) {
		t.Fatal("late relay success reinstalled a stopped forward")
	}
	if c, err := net.DialTimeout("tcp", f.ListeningAddress(), time.Second); err == nil {
		c.Close()
		t.Fatal("stop left the local listener open")
	}
}
