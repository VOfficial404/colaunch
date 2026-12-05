package colab

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/tunnel"

	"github.com/coder/websocket"
)

const (
	kernelTestToken = "local-proxy-a+b/&=?"
	kernelTestAPI   = "/runtime/api/kernels"
)

// Run with COLAUNCH_JUPYTER_PYTHON pointing to a local Python executable with
// jupyter_server and ipykernel installed. All listeners are loopback only.
func TestKernelRelayRealJupyter(t *testing.T) {
	python := os.Getenv("COLAUNCH_JUPYTER_PYTHON")
	if python == "" {
		t.Skip("set COLAUNCH_JUPYTER_PYTHON to run against local Jupyter and ipykernel")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	home := t.TempDir()
	activity := filepath.Join(home, "activity")
	upstream, auth := startRelayJupyter(t, ctx, python, home)
	upstreamClient := &http.Client{Timeout: 10 * time.Second}
	callAPI := func(method, path string, body io.Reader) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, upstream.String()+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")
		resp, err := upstreamClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	preexisting := callAPI(http.MethodPost, kernelTestAPI, strings.NewReader(`{"name":"python3"}`))
	var previous struct{ ID string }
	err := json.NewDecoder(preexisting.Body).Decode(&previous)
	preexisting.Body.Close()
	if err != nil || preexisting.StatusCode != http.StatusCreated || previous.ID == "" {
		t.Fatalf("failed to start a preexisting kernel: status=%d, err=%v", preexisting.StatusCode, err)
	}
	defer func() { callAPI(http.MethodDelete, kernelTestAPI+"/"+previous.ID, nil).Body.Close() }()
	kernelIDs := func() []string {
		t.Helper()
		resp := callAPI(http.MethodGet, kernelTestAPI, nil)
		defer resp.Body.Close()
		var list []struct{ ID string }
		if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("list kernels: status=%d err=%v", resp.StatusCode, err)
		}
		ids := make([]string, 0, len(list))
		for _, kernel := range list {
			ids = append(ids, kernel.ID)
		}
		return ids
	}
	checkCleanup := func() {
		t.Helper()
		if ids := kernelIDs(); len(ids) != 1 || ids[0] != previous.ID {
			t.Fatalf("expected only the preexisting kernel, got %v", ids)
		}
	}

	proxy := httputil.NewSingleHostReverseProxy(upstream)
	var holdCreate, failDelete atomic.Bool
	created, releaseCreate := make(chan struct{}), make(chan struct{})
	lateDeleted := make(chan struct{}, 1)
	proxy.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.Method == http.MethodPost && resp.StatusCode == http.StatusCreated && holdCreate.CompareAndSwap(true, false) {
			close(created)
			select {
			case <-releaseCreate:
			case <-ctx.Done():
			}
		}
		if resp.Request.Method == http.MethodDelete && resp.StatusCode == http.StatusNoContent {
			select {
			case lateDeleted <- struct{}{}:
			default:
			}
		}
		return nil
	}
	direct := proxy.Director
	proxy.Director = func(req *http.Request) {
		direct(req)
		req.Host = upstream.Host
		req.Header.Set("Authorization", auth)
		req.Header.Del(proxyTokenHeader)
		req.Header.Del(clientAgentHeader)
		q := req.URL.Query()
		q.Del("colab-runtime-proxy-token")
		req.URL.RawQuery = q.Encode()
	}
	proxyServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == kernelTestAPI:
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/channels") && strings.HasPrefix(req.URL.Path, kernelTestAPI+"/"):
			if req.URL.Query().Get("colab-runtime-proxy-token") != kernelTestToken || req.URL.Query().Get("session_id") == "" ||
				req.Header.Get("Sec-WebSocket-Protocol") != "" {
				t.Error("unexpected Jupyter WebSocket query or subprotocol")
			}
		case req.Method == http.MethodDelete && strings.HasPrefix(req.URL.Path, kernelTestAPI+"/"):
		default:
			t.Errorf("unexpected proxy request: %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.HasPrefix(req.URL.Path, kernelTestAPI+"/"+previous.ID) || req.Header.Get(proxyTokenHeader) != kernelTestToken ||
			req.Header.Get(clientAgentHeader) != ClientAgent || req.Header.Get("Cookie") != "" || req.Header.Get("Origin") != "" ||
			req.Header.Get("Authorization") != "" || req.Header.Get("X-XSRFToken") != "" {
			t.Error("wrong kernel or unexpected credentials to runtime proxy")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if req.Method == http.MethodDelete && failDelete.CompareAndSwap(true, false) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(w, req)
	}))
	defer proxyServer.Close()

	backend := httptest.NewServer(http.HandlerFunc(relayJupyterApp))
	defer backend.Close()
	appPort := backend.Listener.Addr().(*net.TCPAddr).Port
	binaryListener := localRelayTestListener(t)
	defer binaryListener.Close()
	binaryPort := binaryListener.Addr().(*net.TCPAddr).Port
	refusedListener := localRelayTestListener(t)
	refusedPort := refusedListener.Addr().(*net.TCPAddr).Port
	refusedListener.Close()
	payload := make([]byte, 2<<20)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	binaryResult := make(chan error, 1)
	go func() {
		c, err := binaryListener.AcceptTCP()
		if err != nil {
			binaryResult <- err
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(55 * time.Second))
		if _, err = c.Write(payload); err == nil {
			err = c.CloseWrite()
		}
		if err == nil {
			var received []byte
			received, err = io.ReadAll(io.LimitReader(c, int64(len(payload)+1)))
			if err == nil && !bytes.Equal(received, payload) {
				err = fmt.Errorf("reverse half-close lost binary upload, received %d bytes", len(received))
			}
		}
		binaryResult <- err
	}()

	openRelay := func(ctx context.Context) (*KernelRelay, error) {
		return OpenKernelRelayForPorts(ctx, &Connection{URL: proxyServer.URL + "/runtime/", Token: kernelTestToken}, proxyServer.Client(), appPort, binaryPort, refusedPort)
	}
	startup, cancelStartup := context.WithCancel(ctx)
	r, err := openRelay(startup)
	cancelStartup()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { r.Close(); waitKernelCleanup(t, r) }()
	t.Logf("Jupyter TLS proxy %s; runtime HTTP/WS/SSE port %d, binary TCP port %d, refused TCP port %d", proxyServer.URL, appPort, binaryPort, refusedPort)
	if c, err := r.DialPort(ctx, 8080); c != nil || !errors.Is(err, ErrKernelRelayPort) {
		t.Fatalf("expected a rejected port: %v", err)
	}
	if c, err := r.DialPort(ctx, refusedPort); c != nil || err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("expected actual TCP refusal before returning a connection: %v", err)
	}
	idle, err := r.DialPort(ctx, appPort)
	if err != nil {
		t.Fatal(err)
	}
	if err := idle.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	idle.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := idle.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("expected an empty half-close: read %d bytes, err=%v", n, err)
	}
	idle.Close()
	if _, err := os.Stat(activity); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bootstrap, refused dial and empty stream must leave activity absent: %v", err)
	}
	readActivity := func() time.Time {
		t.Helper()
		info, err := os.Stat(activity)
		if err != nil {
			t.Fatal(err)
		}
		return info.ModTime()
	}
	dialCtx, cancelDial := context.WithCancel(ctx)
	binary, err := r.DialPort(dialCtx, binaryPort)
	cancelDial()
	if err != nil {
		t.Fatal(err)
	}
	defer binary.Close()
	binary.SetDeadline(time.Now().Add(50 * time.Second))

	// Wait for the slow client to consume its credit, then exercise other
	// streams before reading any bytes from it.
	stream := binary.(*kernelStream)
	for {
		stream.mu.Lock()
		full := len(stream.in) == kernelWindow
		stream.mu.Unlock()
		if full {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("binary stream did not exhaust its credit")
		case <-r.Done():
			t.Fatal("Jupyter relay closed before binary stream exhausted credit")
		case <-time.After(10 * time.Millisecond):
		}
	}
	firstActivity := readActivity()
	forward, err := tunnel.Listen("127.0.0.1:0", appPort, tunnel.ForwardDialFunc(func(ctx context.Context, port int) (io.ReadWriteCloser, error) {
		return r.DialPort(ctx, port)
	}), tunnel.ForwardOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer forward.Close()
	t.Logf("local app forward %s", forward.Local)
	checkRelayJupyterApp(t, ctx, forward.Local)
	if got := readActivity(); !got.Equal(firstActivity) {
		t.Fatalf("traffic refreshed activity within 10 seconds: first=%v latest=%v", firstActivity, got)
	}

	got, err := io.ReadAll(io.LimitReader(binary, int64(len(payload)+1)))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("binary download: received %d bytes, err=%v", len(got), err)
	}
	lastActivity := readActivity()
	// The backend sent FIN. Stay idle long enough to require heartbeats.
	select {
	case <-time.After(kernelPongLimit + time.Second):
	case <-r.Done():
		t.Fatal("relay closed while idle")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if got := readActivity(); !got.Equal(lastActivity) {
		t.Fatalf("idle heartbeat refreshed activity: before=%v after=%v", lastActivity, got)
	}
	if n, err := binary.Write(payload); n != len(payload) || err != nil {
		t.Fatalf("binary upload after remote half-close: sent %d bytes, err=%v", n, err)
	}
	if err := binary.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	binary.Close()
	select {
	case err := <-binaryResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if got := readActivity(); got.Sub(lastActivity) < 10*time.Second {
		t.Fatalf("TCP upload did not refresh activity after the interval: before=%v after=%v", lastActivity, got)
	}

	// A broken channels socket wakes blocked readers and releases the dedicated kernel.
	waiting, err := r.DialPort(ctx, appPort)
	if err != nil {
		t.Fatal(err)
	}
	defer waiting.Close()
	blocked := make(chan error, 1)
	go func() {
		_, err := waiting.Read(make([]byte, 1))
		blocked <- err
	}()
	_ = r.ws.CloseNow()
	select {
	case err := <-blocked:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("pending read after disconnect: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Jupyter disconnect did not unblock the stream")
	}
	waitKernelCleanup(t, r)
	checkCleanup()
	select {
	case <-lateDeleted:
	default:
		t.Fatal("disconnected relay did not receive a successful DELETE response")
	}

	// Cancel startup after Jupyter has created the kernel, before the proxy returns its ID.
	func() {
		defer close(releaseCreate)
		holdCreate.Store(true)
		start, stop := context.WithCancel(ctx)
		defer stop()
		result := make(chan error, 1)
		go func() {
			relay, err := openRelay(start)
			if relay != nil {
				relay.Close()
			}
			result <- err
		}()
		select {
		case <-created:
		case err := <-result:
			t.Fatalf("startup returned before kernel creation: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		failDelete.Store(true)
		stop()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled startup: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("canceled startup waited for the POST response")
		}
	}()
	select {
	case <-lateDeleted:
	case <-time.After(kernelDeleteTime + 2*time.Second):
		t.Fatal("late-created kernel survived a transient DELETE failure")
	}
	checkCleanup()

	for range 3 {
		reconnected, err := openRelay(ctx)
		if err != nil {
			t.Fatal(err)
		}
		reconnected.Close()
		waitKernelCleanup(t, reconnected)
		checkCleanup()
	}
}

func waitKernelCleanup(t *testing.T, r *KernelRelay) {
	t.Helper()
	select {
	case <-r.cleaned:
	case <-time.After(kernelDeleteTime + 2*time.Second):
		t.Error("dedicated kernel cleanup did not finish")
	}
}

func localRelayTestListener(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func startRelayJupyter(t *testing.T, ctx context.Context, python, home string) (*url.URL, string) {
	t.Helper()
	portReservation := localRelayTestListener(t)
	port := portReservation.Addr().(*net.TCPAddr).Port
	portReservation.Close()
	const token = "isolated-native-jupyter-auth"
	auth := "token " + token
	root := t.TempDir()
	cmd := exec.CommandContext(ctx, python, "-m", "jupyter_server", "--no-browser", "--allow-root", "--ServerApp.ip=127.0.0.1",
		fmt.Sprintf("--ServerApp.port=%d", port), "--ServerApp.port_retries=0", "--ServerApp.base_url=/runtime/",
		"--ServerApp.root_dir="+root, "--IdentityProvider.token="+token)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "JUPYTER_CONFIG_DIR="+filepath.Join(root, "config"), "JUPYTER_DATA_DIR="+filepath.Join(root, "data"),
		"JUPYTER_RUNTIME_DIR="+filepath.Join(root, "runtime"), "IPYTHONDIR="+filepath.Join(root, "ipython"), "COLAUNCH_HOME="+home)
	log, err := os.Create(filepath.Join(root, "jupyter.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		log.Close()
		t.Fatal(err)
	}
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait(); close(exit) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exit
		log.Close()
		if t.Failed() {
			data, _ := os.ReadFile(log.Name())
			t.Logf("Jupyter server log:\n%s", data)
		}
	})
	u := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}
	client := &http.Client{Timeout: time.Second}
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+kernelTestAPI, nil)
		req.Header.Set("Authorization", auth)
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return u, auth
			}
		}
		select {
		case err := <-exit:
			t.Fatalf("Jupyter exited before ready: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func relayJupyterApp(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(proxyTokenHeader) != "" || r.Header.Get(clientAgentHeader) != "" {
		http.Error(w, "transport headers leaked to backend", http.StatusBadRequest)
		return
	}
	switch r.URL.Path {
	case "/http":
		xsrf, err := r.Cookie("_xsrf")
		if r.Method != http.MethodPost || r.Header.Get("Origin") != "http://"+r.Host || err != nil || xsrf.Value != r.Header.Get("X-XSRFToken") {
			http.Error(w, "origin or XSRF failed", http.StatusForbidden)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 128))
		w.Write(body)
	case "/ws":
		ws, err := websocket.Accept(w, r, nil) // Standard same-origin check.
		if err != nil {
			return
		}
		defer ws.CloseNow()
		kind, body, err := ws.Read(r.Context())
		if err == nil {
			_ = ws.Write(r.Context(), kind, body)
		}
	case "/events":
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{"data: first\n\n", "data: second\n\n"} {
			fmt.Fprint(w, event)
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	default:
		http.NotFound(w, r)
	}
}

func checkRelayJupyterApp(t *testing.T, ctx context.Context, local string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	origin := "http://" + local
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/http", strings.NewReader("through kernel"))
	req.Header.Set("Origin", origin)
	req.AddCookie(&http.Cookie{Name: "_xsrf", Value: "app-token"})
	req.Header.Set("X-XSRFToken", "app-token")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "through kernel" {
		t.Fatalf("forwarded HTTP: status=%d body=%q err=%v", resp.StatusCode, body, err)
	}

	// Run SSE alongside a WebSocket and an unrelated stream with no read credit.
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, origin+"/events", nil)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var wantEvents = []string{"data: first\n", "\n", "data: second\n", "\n"}
	reader := bufio.NewReader(resp.Body)
	for _, want := range wantEvents {
		if got, err := reader.ReadString('\n'); got != want || err != nil {
			t.Fatalf("SSE event = %q, err=%v, want %q", got, err, want)
		}
	}

	wsURL := "ws://" + local + "/ws"
	ws, reject, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://127.0.0.1:1"}}})
	if err == nil || reject == nil || reject.StatusCode != http.StatusForbidden {
		if ws != nil {
			ws.CloseNow()
		}
		t.Fatalf("expected service to reject cross-origin WebSocket: %v", err)
	}
	ws, _, err = websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	binary := []byte{0, 0xff, 0x80, '\r', '\n'}
	if err := ws.Write(ctx, websocket.MessageBinary, binary); err != nil {
		t.Fatal(err)
	}
	kind, echoed, err := ws.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || !bytes.Equal(echoed, binary) {
		t.Fatalf("forwarded WebSocket: kind=%v body=%x err=%v", kind, echoed, err)
	}
}
