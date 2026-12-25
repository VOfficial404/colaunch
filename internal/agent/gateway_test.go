package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/colab"
	"github.com/coder/websocket"
)

const (
	gatewayTestKey = "test-gateway-credential"
	backendTestKey = "test-backend-credential"
)

// Emulate the agent's private directory and process management. Run the
// actual Python from the uploaded heredoc, including its readiness protocol.
type gatewayRuntime struct {
	colab.Transport
	t                                 *testing.T
	id, config, activity, script, log string
	cmd                               *exec.Cmd
	stderr                            bytes.Buffer
}

func (g *gatewayRuntime) public(text string) {
	g.t.Helper()
	if strings.Contains(text, gatewayTestKey) || strings.Contains(text, backendTestKey) {
		g.t.Fatal("credential outside private file")
	}
}

func (g *gatewayRuntime) Upload(_ context.Context, path string, data []byte) error {
	switch path {
	case PluginDir(g.id) + "/private/test/gateway.json":
		if err := os.Mkdir(filepath.Dir(g.config), 0700); err != nil {
			return err
		}
		return os.WriteFile(g.config, data, 0600)
	case PluginDir(g.id) + "/private/test/usage.json":
		if err := os.MkdirAll(filepath.Dir(g.config), 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(filepath.Dir(g.config), "usage.json"), data, 0600)
	case PluginDir(g.id) + "/run.sh":
		g.script = string(data)
		g.public(g.script)
		return nil
	}
	return fmt.Errorf("unexpected upload")
}

func (g *gatewayRuntime) Run(ctx context.Context, cmd string) (string, int, error) {
	g.public(cmd)
	switch {
	case strings.HasPrefix(cmd, "python3 -I -c "):
		return g.runUsage(ctx, cmd)
	case strings.Contains(cmd, "'private'"):
		return PluginDir(g.id) + "/private/test", 0, nil
	case strings.Contains(cmd, "'seal'"), strings.Contains(cmd, "'prepare'"):
		return "", 0, nil
	case strings.Contains(cmd, " run "+g.id+" "):
		_, script, ok := strings.Cut(g.script, "<<'PY'\n")
		if !ok {
			g.t.Fatal("missing gateway script")
		}
		g.cmd = exec.Command(python(g.t), "-I", "-u", "-", g.config)
		g.cmd.Stdin = strings.NewReader(strings.TrimSuffix(script, "\nPY\n"))
		g.cmd.Env = append(os.Environ(), "COLAUNCH_ACTIVITY="+g.activity)
		g.cmd.Stderr = &g.stderr
		out, err := g.cmd.StdoutPipe()
		if err != nil {
			g.t.Fatal(err)
		}
		if err := g.cmd.Start(); err != nil {
			g.t.Fatal(err)
		}
		ready := make(chan string, 1)
		go func() { line, _ := bufio.NewReader(out).ReadString('\n'); ready <- line }()
		select {
		case g.log = <-ready:
			g.public(g.log)
			if g.log == "" {
				g.t.Fatal("gateway exited before ready")
			}
		case <-ctx.Done():
			return "", 1, ctx.Err()
		}
		return "", 0, nil
	case strings.Contains(cmd, " logs "+g.id+" "):
		return "GATEWAY 0123456789abcdef0123456789abcdef 9999\n" + g.log, 0, nil
	case strings.HasSuffix(cmd, " stop "+g.id):
		if g.cmd != nil && g.cmd.Process != nil {
			_ = g.cmd.Process.Kill()
			_ = g.cmd.Wait()
			g.cmd = nil
			g.public(g.stderr.String())
			if g.stderr.Len() != 0 {
				g.t.Error("unexpected Python stderr")
			}
		}
		return "stopped", 0, nil
	}
	return "", 1, fmt.Errorf("unexpected command")
}

func startGateway(t *testing.T, server *httptest.Server, kind, backend, basePath string) (string, *gatewayRuntime, func()) {
	t.Helper()
	dir := t.TempDir()
	source := server.Listener.Addr().(*net.TCPAddr).Port
	g := &gatewayRuntime{t: t, id: "gw-" + strconv.Itoa(source), config: filepath.Join(dir, "test", "private.json"), activity: filepath.Join(dir, "activity")}
	stop := func() {
		if g.cmd != nil {
			if err := StopAPIGateway(context.Background(), g, source); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(stop)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	port, err := OpenAPIGateway(ctx, g, source, kind, gatewayTestKey, backend, basePath)
	if err != nil {
		t.Fatal(err)
	}
	if port == source || port == 8080 || !strings.HasSuffix(strings.TrimSpace(g.log), " "+strconv.Itoa(port)) {
		t.Fatal("wrong listener")
	}
	if _, err := os.Stat(g.config); !os.IsNotExist(err) {
		t.Fatal("config retained")
	}
	return "http://127.0.0.1:" + strconv.Itoa(port), g, stop
}

func gatewayRequest(t *testing.T, method, url, key string, body []byte, status int) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Host = "override.invalid"
	for _, name := range []string{"Cookie", "Forwarded", "X-Forwarded-For", "X-Colab-Token", "Proxy-Authorization", "X-Original-URL", "Range"} {
		req.Header.Set(name, "private")
	}
	req.Header.Set("Connection", "Range")
	req.Header.Add("Connection", "keep-alive")
	req.Header.Set("Cf-Access-Jwt-Assertion", "private")
	req.Header.Set("Cf-Connecting-Ip", "private")
	if strings.HasSuffix(url, "/chat/completions") {
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Last-Event-ID", "42")
		req.Header.Set("Cache-Control", "no-cache")
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != status || res.Header.Get("X-Colaunch-Gateway") != "1" {
		t.Fatalf("%s got %d, want %d", url, res.StatusCode, status)
	}
	return res
}

func gatewayReject(t *testing.T, base, line, extra string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintf(conn, "%s HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer %s\r\n%s\r\n", line, gatewayTestKey, extra)
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 4 {
		t.Fatalf("%q %q returned %d", line, extra, response.StatusCode)
	}
}

func TestGatewayAPIPath(t *testing.T) {
	for _, prefix := range []string{"", "/", "/api/v2", "/api/v2/"} {
		t.Run("base="+prefix, func(t *testing.T) {
			var connections atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, r.RequestURI)
			}))
			server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			server.Start()
			defer server.Close()
			base, _, _ := startGateway(t, server, "api", "", prefix)
			for _, target := range []string{
				"//other.invalid/api/v2", "https://other.invalid/api/v2", "/api/v2/../admin", "/api/v2/./x",
				"/api/v2/.%2E/admin", "/api/v2/%252e%252e/admin", "/api/v2/%25252e%25252e/admin",
				"/api/v2/%25%32%65./admin", "/api/v2/a%2fb", "/api/v2/%255cadmin", `/api/v2/..\admin`,
				"/api/v2/%5Cadmin", "/api/v2/%00", "/api/v2/%09", "/api/v2/%7f", "/api/v2/%250d",
				"/api/v2/%zz", "/api/v2/%c0%ae", "/api/v2/..;/admin", "/api/v2/%3f/x", "/api/v2/#x",
				"/__colaunch/private", "/%5f_colaunch/health",
			} {
				gatewayReject(t, base, "GET "+target, "")
			}
			paths := []string{"/api/v2", "/api/v2/", "/api/v2?q=1", "/api/v2/jobs/a%20b?url=https%3A%2F%2Fexample.org&v=%252F"}
			if prefix == "" || prefix == "/" {
				paths = append(paths, "/", "/other")
			} else {
				for _, path := range []string{"/", "/api", "/api/v20", "/api/v2-private", "/admin?next=/api/v2"} {
					gatewayRequest(t, "GET", base+path, gatewayTestKey, nil, 403)
				}
			}
			if n := connections.Load(); n != 0 {
				t.Fatalf("rejected requests opened %d backend connections", n)
			}
			gatewayRequest(t, "GET", base+"/__colaunch/health", gatewayTestKey, nil, 200)
			for _, path := range paths {
				res := gatewayRequest(t, "GET", base+path, gatewayTestKey, nil, 200)
				if body, err := io.ReadAll(res.Body); err != nil || string(body) != path {
					t.Fatalf("target %q became %q: %v", path, body, err)
				}
			}
		})
	}
}

func TestGatewayHTTP(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != r.Context().Value(http.LocalAddrContextKey).(net.Addr).String() || r.Header.Get("Authorization") != "Bearer "+backendTestKey {
			t.Error("bad destination or backend auth")
		}
		for _, values := range r.Header {
			if strings.Contains(strings.Join(values, ","), "private") {
				t.Error("private header reached backend")
			}
		}
		w.Header().Set("Set-Cookie", "secret")
		w.Header().Set("X-Colab-Token", "secret")
		switch r.RequestURI {
		case "/redirect":
			http.Redirect(w, r, "http://override.invalid/", 307)
		case "/error":
			http.Error(w, backendTestKey, 500)
		case "/upload/image?size=1":
			if r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Error("content type lost")
			}
			io.Copy(w, r.Body)
		default:
			t.Error("unexpected request")
		}
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	base, g, stop := startGateway(t, server, "api", backendTestKey, "")
	for _, key := range []string{"", "wrong"} {
		res := gatewayRequest(t, "GET", base+"/__colaunch/health", key, nil, 401)
		if res.Header.Get("WWW-Authenticate") != `Bearer realm="Colaunch"` {
			t.Fatal("missing challenge")
		}
		gatewayRequest(t, "POST", base+"/upload/image", key, nil, 401)
	}
	for _, bad := range []string{"Authorization: Bearer other", "Content-Length: 1\r\nContent-Length: 1", "Transfer-Encoding: chunked\r\nContent-Length: 1", "Content-Length: +1", " folded", "CONNECT 127.0.0.1:8080", "GET http://override.invalid/", "GET //override.invalid/", "GET /%0d%0a"} {
		line, extra := "POST /upload/image", bad+"\r\n"
		if strings.HasPrefix(bad, "GET ") || strings.HasPrefix(bad, "CONNECT ") {
			line, extra = bad, ""
		}
		gatewayReject(t, base, line, extra)
	}
	if connections.Load() != 0 {
		t.Fatal("contacted upstream before validation")
	}
	health := gatewayRequest(t, "GET", base+"/__colaunch/health", gatewayTestKey, nil, 200)
	if b, _ := io.ReadAll(health.Body); string(b) != `{"ok":true}` {
		t.Fatal("unexpected health body")
	}
	if _, err := os.Stat(g.activity); !os.IsNotExist(err) {
		t.Fatal("probe marked activity")
	}
	data := make([]byte, 2<<20+17)
	rand.Read(data)
	res := gatewayRequest(t, "POST", base+"/upload/image?size=1", gatewayTestKey, data, 200)
	if b, err := io.ReadAll(res.Body); err != nil || !bytes.Equal(data, b) {
		t.Fatalf("binary round trip: %d bytes, %v", len(b), err)
	}
	if res.Header.Get("Set-Cookie") != "" || res.Header.Get("X-Colab-Token") != "" {
		t.Fatal("response header leaked")
	}
	if _, err := os.Stat(g.activity); err != nil {
		t.Fatal(err)
	}
	for path, status := range map[string]int{"/redirect": 502, "/error": 500} {
		res := gatewayRequest(t, "GET", base+path, gatewayTestKey, nil, status)
		if b, _ := io.ReadAll(res.Body); len(b) != 0 || res.Header.Get("Location") != "" {
			t.Fatal("unsafe response")
		}
	}
	server.Close()
	gatewayRequest(t, "GET", base+"/__colaunch/health", gatewayTestKey, nil, 503)
	stop()
	if c, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second); err == nil {
		c.Close()
		t.Fatal("listener survived stop")
	}
}

// The client deliberately waits for the first part of the response before
// sending the rest. This reproduces a full TCP window without relying on a
// platform-specific buffer size or reducing the large binary round trip.
func TestGatewayDuplexUpload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		if err := rc.EnableFullDuplex(); err != nil {
			t.Error(err)
			return
		}
		var buf [3]byte
		if _, err := io.ReadFull(r.Body, buf[:]); err != nil || string(buf[:]) != "abc" {
			t.Error("incomplete first request chunk")
			return
		}
		if r.URL.Path == "/oversize" {
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			if err := rc.Flush(); err != nil {
				t.Error(err)
			}
			return
		}
		io.WriteString(w, "ack")
		if err := rc.Flush(); err != nil {
			t.Error(err)
			return
		}
		if _, err := io.ReadFull(r.Body, buf[:]); err != nil || string(buf[:]) != "def" {
			t.Error("incomplete second request chunk")
			return
		}
		io.WriteString(w, "done")
	}))
	defer server.Close()
	base, _, stop := startGateway(t, server, "api", "", "")
	defer stop()
	for _, path := range []string{"upload", "oversize"} {
		t.Run(path, func(t *testing.T) {
			conn, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			fmt.Fprintf(conn, "POST /%s HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer %s\r\nContent-Length: 6\r\n\r\nabc", path, gatewayTestKey)
			res, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if path == "oversize" {
				if res.StatusCode != http.StatusRequestEntityTooLarge {
					t.Fatalf("early denial: HTTP %d", res.StatusCode)
				}
				return
			}
			var ack [3]byte
			if _, err := io.ReadFull(res.Body, ack[:]); err != nil || string(ack[:]) != "ack" {
				t.Fatalf("no response during upload: %v", err)
			}
			if _, err := io.WriteString(conn, "def"); err != nil {
				t.Fatal(err)
			}
			if end, err := io.ReadAll(res.Body); err != nil || string(end) != "done" {
				t.Fatalf("upload did not complete: %v", err)
			}
		})
	}
}

func TestGatewayStreaming(t *testing.T) {
	release := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("gateway credential forwarded")
		}
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[]}`)
			return
		}
		if r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Last-Event-ID") != "42" ||
			r.Header.Get("Cf-Access-Jwt-Assertion") != "" || r.Header.Get("Cf-Connecting-Ip") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected SSE headers")
		}
		if b, _ := io.ReadAll(r.Body); string(b) != `{"stream":true}` {
			t.Error("request body changed")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
			io.WriteString(w, "data: done\n\n")
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	base, _, _ := startGateway(t, server, "openai", "", "")
	gatewayRequest(t, "GET", base+"/v1/models", gatewayTestKey, nil, 200)
	gatewayRequest(t, "POST", base+"/v1/models/load", gatewayTestKey, nil, 403)
	gatewayRequest(t, "GET", base+"/admin", gatewayTestKey, nil, 403)
	res := gatewayRequest(t, "POST", base+"/v1/chat/completions", gatewayTestKey, []byte(`{"stream":true}`), 200)
	reader := bufio.NewReader(res.Body)
	if s, err := reader.ReadString('\n'); err != nil || s != "data: first\n" {
		t.Fatalf("first event: %v", err)
	}
	release <- struct{}{}
	if b, err := io.ReadAll(reader); err != nil || string(b) != "\ndata: done\n\n" {
		t.Fatalf("final event: %v", err)
	}
}

func TestGatewayComfyWebSocket(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/ws?clientId=test" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected WS request")
		}
		for _, name := range []string{"Cookie", "Origin", "Cf-Access-Jwt-Assertion", "X-Forwarded-For", "Sec-WebSocket-Extensions"} {
			if r.Header.Get(name) != "" {
				t.Errorf("unexpected WS header %s", name)
			}
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		c.SetReadLimit(128 << 10)
		kind, data, err := c.Read(r.Context())
		if err == nil {
			err = c.Write(r.Context(), kind, data)
		}
		if err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	base, runtime, _ := startGateway(t, server, "comfyui", "", "")
	runtime.usage(GatewayChange{Op: "set", Concurrent: 1})
	gatewayRequest(t, "POST", base+"/manager/install", gatewayTestKey, nil, 403)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	headers := http.Header{"Authorization": {"Bearer " + gatewayTestKey}}
	headers.Set("Origin", "https://public.invalid")
	headers.Set("Cookie", "session=private")
	headers.Set("Cf-Access-Jwt-Assertion", "private")
	headers.Set("X-Forwarded-For", "192.0.2.1")
	headers.Set("Sec-WebSocket-Extensions", "permessage-deflate")
	c, _, err := websocket.Dial(ctx, base+"/ws?clientId=test", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	gatewayRequest(t, "GET", base+"/system_stats", gatewayTestKey, nil, 429)
	data := make([]byte, 128<<10)
	rand.Read(data)
	c.SetReadLimit(int64(len(data)))
	if err := c.Write(ctx, websocket.MessageBinary, data); err != nil {
		t.Fatal(err)
	}
	kind, got, err := c.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || !bytes.Equal(data, got) {
		t.Fatalf("WS round trip: %v", err)
	}
	c.CloseNow()
	row := runtime.usage(GatewayChange{Op: "list"})[0]
	if row.Requests != 1 || row.Active != 0 || row.Up < uint64(len(data)) || row.Down < uint64(len(data)) {
		t.Fatalf("WS accounting: %+v", row)
	}
}

func TestGatewayIsolation(t *testing.T) {
	image := make([]byte, 256<<10)
	rand.Read(image)
	comfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/upload/image" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected ComfyUI request")
		}
		b, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(b, image) {
			t.Error("image upload changed")
		}
		io.WriteString(w, `{"name":"test.png"}`)
	}))
	defer comfy.Close()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/custom/run?q=1" || r.Header.Get("Authorization") != "Bearer "+backendTestKey {
			t.Error("unexpected web request")
		}
		io.WriteString(w, "web")
	}))
	defer web.Close()
	a, _, stop := startGateway(t, comfy, "comfyui", "", "")
	b, _, _ := startGateway(t, web, "web", backendTestKey, "")
	if a == b {
		t.Fatal("gateways share a listener")
	}
	res := gatewayRequest(t, "POST", a+"/upload/image", gatewayTestKey, image, 200)
	if body, err := io.ReadAll(res.Body); err != nil || string(body) != `{"name":"test.png"}` {
		t.Fatal("unexpected ComfyUI response")
	}
	stop()
	res = gatewayRequest(t, "GET", b+"/custom/run?q=1", gatewayTestKey, nil, 200)
	if body, err := io.ReadAll(res.Body); err != nil || string(body) != "web" {
		t.Fatal("second gateway disrupted by shutdown")
	}
}

func TestGatewayInvalid(t *testing.T) {
	for _, path := range []string{"api", "//host", "/api/..", "/api/%252e", "/api%2fv2", "/api?x", "/api#x", `/api\v2`, "/api/%09"} {
		if _, err := OpenAPIGateway(t.Context(), nil, 9000, "api", gatewayTestKey, "", path); err == nil {
			t.Fatalf("accepted invalid base %q", path)
		}
	}
	for _, source := range []int{-1, 0, 8080, 65536} {
		if _, err := OpenAPIGateway(t.Context(), nil, source, "web", gatewayTestKey, "", ""); err == nil {
			t.Fatal(source)
		}
		if err := StopAPIGateway(t.Context(), nil, source); err == nil {
			t.Fatal(source)
		}
	}
	for _, args := range [][3]string{{"tcp", gatewayTestKey, ""}, {"api", "", ""}, {"api", gatewayTestKey, "bad\r\n"}, {"api", gatewayTestKey, gatewayTestKey}} {
		if _, err := OpenAPIGateway(t.Context(), nil, 9000, args[0], args[1], args[2], ""); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}
