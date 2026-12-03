package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

const (
	testProxyURL = "https://8080-m-s-test.prod.colab.dev"
	oldToken     = "tok-old-1f2e"
	newToken     = "tok-new-9a8b"
)

// colabProxy is a TLS server for every host: Colab's runtime proxy, with
// /colab/ssh on the 8080 host and ports by the host's first label.
func colabProxy(t *testing.T, sshDial func(ssh.NewChannel), ports map[string]http.Handler) (*httptest.Server, *http.Client) {
	t.Helper()
	var sshHandler http.Handler
	if sshDial != nil {
		sshHandler = sshProxyHandler(t, sshDial)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		label, _, _ := strings.Cut(r.Host, ".")
		port, _, _ := strings.Cut(label, "-")
		if port == "8080" && r.URL.Path == "/colab/ssh" && sshHandler != nil {
			sshHandler.ServeHTTP(w, r)
			return
		}
		if h := ports[port]; h != nil {
			h.ServeHTTP(w, r)
			return
		}
		t.Errorf("unexpected proxy request %s %s", r.Host, r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	client := srv.Client()
	tr := client.Transport.(*http.Transport)
	// The test certificate names example.com; any host dials the server.
	tr.TLSClientConfig.ServerName = "example.com"
	addr := srv.Listener.Addr().String()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	return srv, client
}

func hasLog(s *Session, text string) bool {
	for _, l := range s.Log {
		if l.Text == text {
			return true
		}
	}
	return false
}

func TestHTTPSPortProxy(t *testing.T) {
	var statsCalls, deny, denied, sshCalls atomic.Int32
	sseNext, ndNext := make(chan struct{}), make(chan struct{})
	comfyPort := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "8188-m-s-test.prod.colab.dev" || r.Header.Get(colabClientAgent) != colab.ClientAgent {
			t.Errorf("upstream request to %s, agent %q", r.Host, r.Header.Get(colabClientAgent))
		}
		if r.URL.Path == "/always401" {
			denied.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get(colabProxyToken) != newToken {
			deny.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/system_stats":
			statsCalls.Add(1)
			fmt.Fprint(w, `{"system":{"os":"test"},"devices":[]}`)
		case "/headers":
			w.Header().Set("Set-Cookie", "colab=1")
			w.Header().Set("X-Colab-Debug", "x")
			json.NewEncoder(w).Encode(r.Header)
		case "/redirect":
			w.Header().Set("Location", "https://8188-m-s-test.prod.colab.dev/next?a=1")
			w.WriteHeader(http.StatusFound)
		case "/elsewhere":
			w.Header().Set("Location", "https://example.org/x")
			w.WriteHeader(http.StatusFound)
		case "/ws":
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.CloseNow()
			for {
				typ, data, err := ws.Read(r.Context())
				if err != nil {
					return
				}
				ws.Write(r.Context(), typ, data)
			}
		default:
			http.NotFound(w, r)
		}
	})
	apiPort := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(colabProxyToken) != newToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, "llama-server")
		case "/api/generate":
			// A chunked stream that is not text/event-stream also arrives in pieces.
			w.Header().Set("Content-Type", "application/x-ndjson")
			fmt.Fprintln(w, `{"n":1}`)
			w.(http.Flusher).Flush()
			select {
			case <-ndNext:
			case <-time.After(5 * time.Second):
				t.Error("the first line did not reach the client before the second was written")
			}
			fmt.Fprintln(w, `{"n":2}`)
		case "/v1/chat/completions":
			if r.Header.Get("Authorization") != "Bearer sk-user" {
				t.Errorf("API key not passed: %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: one\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-sseNext:
			case <-time.After(5 * time.Second):
				t.Error("the first event did not reach the client before the second was written")
			}
			fmt.Fprint(w, "data: two\n\n")
		default:
			http.NotFound(w, r)
		}
	})
	_, client := colabProxy(t, func(ch ssh.NewChannel) {
		sshCalls.Add(1)
		ch.Reject(ssh.Prohibited, "SSH is not used")
	}, map[string]http.Handler{"8188": comfyPort, "8081": apiPort})

	var lookups atomic.Int32
	a := acct("a@example.com")
	a.Client = &colab.Client{
		Token: func(context.Context) (string, error) { return "access-token", nil },
		HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			lookups.Add(1)
			return forwardRuntimeResponse(r, &colab.Connection{URL: testProxyURL, Token: newToken}), nil
		})},
	}
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	m.http = client
	wait := forwardPosts(t, m)
	s := &Session{rid: "test-runtime", Phase: PhaseRunning, conn: &colab.Connection{URL: testProxyURL, Token: oldToken}}
	m.Sessions = []*Session{s}
	ports := []plugins.Port{
		{Name: "ComfyUI", Remote: 8188, Kind: plugins.PortComfy, Path: "/"},
		{Name: "llama-server", Remote: 8081, Kind: plugins.PortOpenAI, Path: "/"},
	}
	m.forwardAll(s, a, 0, ports, nil)
	wait(func() bool { return len(s.Forwards) == 2 })
	f, api := s.Forwards[0], s.Forwards[1]
	wait(func() bool {
		return f.Verified && hasLog(s, i18n.F("forward.https", 8188)) && hasLog(s, i18n.F("forward.https", 8081))
	})
	// The first check met a 401 with the old token, refreshed once and retried.
	if deny.Load() != 1 || statsCalls.Load() != 1 || lookups.Load() != 1 || s.conn.Token != newToken || f.Address() == "" {
		t.Fatalf("401 refresh: denied %d, stats %d, lookups %d, token %q, %+v", deny.Load(), statsCalls.Load(), lookups.Load(), s.conn.Token, f)
	}
	base := "http://" + f.Address()
	local := &http.Client{Transport: &http.Transport{}, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	req, _ := http.NewRequest(http.MethodGet, base+"/headers", nil)
	req.Header.Set("Authorization", "Bearer sk-user")
	req.Header.Set("X-Colab-Runtime-Proxy-Token", "spoofed")
	req.Header.Set("X-Colab-Other", "x")
	req.Header.Set("Cookie", "local=1")
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("Origin", base)
	resp, err := local.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var got http.Header
	json.NewDecoder(resp.Body).Decode(&got)
	resp.Body.Close()
	if got.Get("Authorization") != "Bearer sk-user" || got.Get(colabProxyToken) != newToken || got.Get("X-Colab-Other") != "" ||
		got.Get("Cookie") != "" || got.Get("X-Forwarded-For") != "" || got.Get("Origin") != "" {
		t.Fatalf("upstream headers: %v", got)
	}
	if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("X-Colab-Debug") != "" {
		t.Fatalf("response headers reached the client: %v", resp.Header)
	}
	for k, v := range resp.Header {
		if strings.Contains(strings.Join(v, " "), "tok-") {
			t.Fatalf("token in response header %s", k)
		}
	}

	resp, err = local.Get(base + "/redirect")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusFound || loc != base+"/next?a=1" {
		t.Fatalf("redirect Location %q", loc)
	}
	resp, err = local.Get(base + "/elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "https://example.org/x" {
		t.Fatalf("foreign Location rewritten to %q", loc)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://"+f.Address()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range []string{"hello", "again"} {
		if err := ws.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
		if _, data, err := ws.Read(ctx); err != nil || string(data) != msg {
			t.Fatalf("WebSocket echo %q, %v", data, err)
		}
	}
	ws.Close(websocket.StatusNormalClosure, "")

	req, _ = http.NewRequest(http.MethodPost, "http://"+api.Address()+"/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	req.Header.Set("Authorization", "Bearer sk-user")
	resp, err = local.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(resp.Body)
	if line, err := r.ReadString('\n'); err != nil || line != "data: one\n" {
		t.Fatalf("first event %q, %v", line, err)
	}
	close(sseNext)
	rest, _ := io.ReadAll(r)
	resp.Body.Close()
	if string(rest) != "\ndata: two\n\n" {
		t.Fatalf("rest of stream %q", rest)
	}

	resp, err = local.Get("http://" + api.Address() + "/api/generate")
	if err != nil {
		t.Fatal(err)
	}
	r = bufio.NewReader(resp.Body)
	if line, err := r.ReadString('\n'); err != nil || line != "{\"n\":1}\n" {
		t.Fatalf("first line %q, %v", line, err)
	}
	close(ndNext)
	rest, _ = io.ReadAll(r)
	resp.Body.Close()
	if string(rest) != "{\"n\":2}\n" {
		t.Fatalf("rest of stream %q", rest)
	}

	// A request that keeps failing authorization refreshes once; one with a
	// body is not sent twice.
	resp, err = local.Get(base + "/always401")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || denied.Load() != 2 || lookups.Load() != 2 {
		t.Fatalf("retry: status %d, upstream %d, lookups %d", resp.StatusCode, denied.Load(), lookups.Load())
	}
	resp, err = local.Post(base+"/always401", "text/plain", strings.NewReader("body"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if denied.Load() != 3 || lookups.Load() != 2 {
		t.Fatalf("request with a body: upstream %d, lookups %d", denied.Load(), lookups.Load())
	}
	if sshCalls.Load() != 0 {
		t.Fatalf("HTTPS forwarding opened %d SSH channels", sshCalls.Load())
	}
	wait(func() bool { return len(s.Log) > 0 })
	for _, l := range s.Log {
		if strings.Contains(l.Text, "tok-") {
			t.Fatalf("token logged: %s", l.Text)
		}
	}
}

// A port the HTTPS proxy refuses falls back to SSH for that runtime.
func TestHTTPSPortFallsBackToSSH(t *testing.T) {
	var refused, backendCalls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendCalls.Add(1)
		fmt.Fprint(w, `{"system":{"os":"test"},"devices":[]}`)
	}))
	defer backend.Close()
	_, client := colabProxy(t, func(ch ssh.NewChannel) {
		if ch.ChannelType() == "session" {
			ch.Reject(ssh.Prohibited, "watchdog ping not needed by this test")
			return
		}
		sendForward(t, ch, backend.Listener.Addr().String())
	}, map[string]http.Handler{"8188": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refused.Add(1)
		w.WriteHeader(http.StatusForbidden)
	})})
	conn := &colab.Connection{URL: testProxyURL, Token: oldToken}
	var lookups atomic.Int32
	a := acct("a@example.com")
	a.Client = &colab.Client{
		Token: func(context.Context) (string, error) { return "access-token", nil },
		HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			lookups.Add(1)
			return forwardRuntimeResponse(r, conn), nil
		})},
	}
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	m.http = client
	wait := forwardPosts(t, m)
	s := &Session{rid: "test-runtime", Phase: PhaseRunning}
	m.Sessions = []*Session{s}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sh, err := m.openTransport(ctx, s, conn, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.storeTransport(ctx, sh, conn, 0); err != nil {
		t.Fatal(err)
	}
	m.observeSSHForwards(s, sh, 0)
	m.forwardAll(s, a, 0, []plugins.Port{{Name: "ComfyUI", Remote: 8188, Kind: plugins.PortComfy, Path: "/"}}, nil)
	wait(func() bool { return len(s.Forwards) == 1 })
	f := s.Forwards[0]
	fallback := i18n.F("forward.https_fallback", 8188, "HTTP 403")
	wait(func() bool { return f.Verified && hasLog(s, fallback) })
	if refused.Load() != 2 || lookups.Load() != 1 || backendCalls.Load() != 1 || f.viaHTTPS || s.httpsRoute(0, 8188) != routeSSH {
		t.Fatalf("403: proxy %d, lookups %d, backend %d, %+v", refused.Load(), lookups.Load(), backendCalls.Load(), f)
	}
	resp, err := http.Get("http://" + f.Address() + "/system_stats")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if backendCalls.Load() != 2 || refused.Load() != 2 {
		t.Fatalf("later requests: backend %d, proxy %d", backendCalls.Load(), refused.Load())
	}
	// Another generation probes HTTPS again.
	if s.httpsRoute(1, 8188) != routeProbe {
		t.Fatal("route remembered across generations")
	}
}

const (
	colabProxyToken  = "X-Colab-Runtime-Proxy-Token"
	colabClientAgent = "X-Colab-Client-Agent"
)
