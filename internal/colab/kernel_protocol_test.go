package colab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const kernelTestOwned = kernelTestAPI + "/owned-kernel"

func TestKernelRelayHandshakeFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		create   int
		upgrade  int
		location string
		want     error
	}{
		{name: "REST route missing", create: http.StatusNotFound, want: ErrKernelRelayRoute},
		{name: "REST authentication", create: http.StatusUnauthorized, want: ErrRuntimeProxyAuth},
		{name: "REST busy", create: http.StatusTooManyRequests, want: ErrKernelRelayBusy},
		{name: "REST no redirect", create: http.StatusTemporaryRedirect, want: ErrKernelRelayRoute},
		{name: "existing kernel response", create: http.StatusOK},
		{name: "ambiguous ownership", create: http.StatusCreated, location: kernelTestAPI + "/different-kernel"},
		{name: "upgrade route missing", create: http.StatusCreated, upgrade: http.StatusNotFound, want: ErrKernelRelayRoute},
		{name: "upgrade authentication or origin", create: http.StatusCreated, upgrade: http.StatusForbidden, want: ErrRuntimeProxyAuth},
		{name: "upgrade busy", create: http.StatusCreated, upgrade: http.StatusServiceUnavailable, want: ErrKernelRelayBusy},
		{name: "upgrade no redirect", create: http.StatusCreated, upgrade: http.StatusTemporaryRedirect, want: ErrKernelRelayRoute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var post, upgrade, redirected atomic.Int32
			deleted := make(chan struct{}, 1)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				checkKernelTestRequest(t, r)
				switch {
				case r.Method == http.MethodPost && r.URL.Path == kernelTestAPI:
					post.Add(1)
					checkKernelCreateBody(t, r)
					location := tc.location
					if location == "" {
						location = kernelTestOwned
					}
					if tc.create == http.StatusOK || tc.create == http.StatusCreated {
						writeKernelTestModel(w, tc.create, location)
						return
					}
					w.Header().Set("Location", "/redirected")
					w.WriteHeader(tc.create)
				case r.Method == http.MethodGet && r.URL.Path == kernelTestOwned+"/channels" && tc.upgrade != 0:
					upgrade.Add(1)
					w.Header().Set("Location", "/redirected")
					w.WriteHeader(tc.upgrade)
				case r.Method == http.MethodDelete && r.URL.Path == kernelTestOwned && tc.upgrade != 0:
					w.WriteHeader(http.StatusNoContent)
					deleted <- struct{}{}
					return
				default:
					redirected.Add(1)
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
				io.WriteString(w, kernelTestToken) // Error bodies must not be exposed.
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			r, err := OpenKernelRelay(ctx, &Connection{URL: server.URL + "/runtime/", Token: kernelTestToken}, server.Client())
			if r != nil {
				r.Close()
				t.Fatal("unexpected relay")
			}
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) || strings.Contains(err.Error(), kernelTestToken) {
				t.Errorf("expected sanitized error of kind %v, got %v", tc.want, err)
			}
			if tc.upgrade != 0 {
				select {
				case <-deleted:
				case <-ctx.Done():
					t.Error("failed handshake did not delete the owned kernel")
				}
				if upgrade.Load() != 1 {
					t.Errorf("upgrade attempts = %d", upgrade.Load())
				}
			}
			if post.Load() != 1 || redirected.Load() != 0 {
				t.Errorf("unexpected HTTP requests: POST=%d other=%d", post.Load(), redirected.Load())
			}
		})
	}
}

func TestKernelRelayWireFlow(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	started, ack, reset := make(chan struct{}), make(chan struct{}), make(chan struct{})
	streamClosed := make(chan struct{})
	frames := make(chan kernelFrame, kernelWindow)
	deleted := make(chan struct{}, 1)
	deleteRelease := make(chan struct{})
	var handlers sync.WaitGroup
	var upgrades atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		checkKernelTestRequest(t, req)
		switch {
		case req.Method == http.MethodPost && req.URL.Path == kernelTestAPI:
			checkKernelCreateBody(t, req)
			writeKernelTestModel(w, http.StatusCreated, kernelTestOwned)
		case req.Method == http.MethodDelete && req.URL.Path == kernelTestOwned:
			deleted <- struct{}{}
			select {
			case <-deleteRelease:
			case <-ctx.Done():
			}
			w.WriteHeader(http.StatusNoContent)
		case req.Method == http.MethodGet && req.URL.Path == kernelTestOwned+"/channels":
			handlers.Add(1)
			defer handlers.Done()
			upgrades.Add(1)
			serveKernelWire(t, ctx, w, req, func(read func() kernelFrame, send func(kernelFrame)) {
				first := read()
				if first.Op != "open" || first.Port != 8188 {
					t.Errorf("expected ComfyUI TCP open, got %+v", first)
					return
				}
				close(started)
				select {
				case <-ack:
				case <-ctx.Done():
					return
				}
				send(kernelFrame{Op: "opened", ID: first.ID})
				second := read()
				if second.Op != "open" || second.Port != 8765 || first.ID == second.ID {
					t.Errorf("expected separate llama TCP open, got %+v", second)
					return
				}
				if frame := read(); frame.Op != "reset" || frame.ID != second.ID {
					t.Errorf("canceled open did not reset its own stream: %+v", frame)
					return
				}
				close(reset)
				for range kernelWindow {
					frame := read()
					if frame.Op != "data" || frame.ID != first.ID || len(frame.Data) != kernelFrameSize {
						t.Errorf("unexpected data frame: op=%s id=%s size=%d", frame.Op, frame.ID, len(frame.Data))
						return
					}
					frames <- frame
				}
				// The writer can only make progress after the peer grants credit.
				if frame := read(); frame.Op != "reset" || frame.ID != first.ID {
					t.Errorf("expected stream close, got %s", frame.Op)
				}
				close(streamClosed)
				// Force the final comm_close read to lag behind the DELETE request.
				<-deleteRelease
			})
		default:
			t.Errorf("unexpected control request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	// Stop new requests before waiting. Server.Close does not join hijacked handlers.
	defer handlers.Wait()
	defer server.Close()
	defer close(deleteRelease)
	r, err := OpenKernelRelay(ctx, &Connection{URL: server.URL + "/runtime/", Token: kernelTestToken}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if c, err := r.DialPort(ctx, 9000); c != nil || !errors.Is(err, ErrKernelRelayPort) {
		t.Fatalf("dial outside the default allowlist: %v", err)
	}
	type result struct {
		conn net.Conn
		err  error
	}
	opened := make(chan result, 1)
	go func() {
		c, err := r.DialPort(ctx, 8188)
		opened <- result{c, err}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no TCP open request")
	}
	select {
	case got := <-opened:
		t.Fatalf("DialPort completed before ACK: %+v", got)
	case <-time.After(25 * time.Millisecond):
	}
	close(ack)
	var conn net.Conn
	select {
	case got := <-opened:
		if got.err != nil || got.conn == nil {
			t.Fatalf("DialPort after ACK: %v", got.err)
		}
		conn = got.conn
	case <-ctx.Done():
		t.Fatal("TCP open did not acknowledge")
	}
	defer conn.Close()
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if c, err := r.DialPort(short, 8765); c != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unacknowledged open should time out: %v", err)
	}
	select {
	case <-reset:
	case <-ctx.Done():
		t.Fatal("timed-out stream was not reset")
	}

	deadline := time.Now().Add(300 * time.Millisecond)
	conn.SetDeadline(deadline)
	if n, err := conn.Write(bytes.Repeat([]byte{0, 0xff}, (kernelWindow+1)*kernelFrameSize/2)); n != kernelWindow*kernelFrameSize || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write without returned credit: n=%d err=%v", n, err)
	}
	if n, err := conn.Read(make([]byte, 1)); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read deadline: n=%d err=%v", n, err)
	}
	for range kernelWindow {
		select {
		case <-frames:
		case <-ctx.Done():
			t.Fatal("missing payload frame")
		}
	}
	conn.Close()
	select {
	case <-streamClosed:
	case <-ctx.Done():
		t.Fatal("stream close was not sent to the kernel")
	}
	done := make(chan struct{})
	go func() { r.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close blocked on cleanup")
	}
	select {
	case <-r.Done():
	default:
		t.Fatal("Close did not signal Done")
	}
	select {
	case <-deleted:
	case <-ctx.Done():
		t.Fatal("owned kernel was not deleted")
	}
	if upgrades.Load() != 1 {
		t.Fatalf("stream multiplexing used %d sockets", upgrades.Load())
	}
}

func TestKernelRelayClosesOnIOPubRateLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	release := make(chan struct{})
	var handlers sync.WaitGroup
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		ws, err := websocket.Accept(w, req, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		const warning = `{"channel":"iopub","header":{"msg_type":"stream"},"content":{"name":"stderr","text":"IOPub message rate exceeded.\nThe Jupyter server will temporarily stop sending output."}}`
		if err := ws.Write(ctx, websocket.MessageText, []byte(warning)); err != nil {
			t.Error(err)
		}
		<-release
	}))
	defer handlers.Wait()
	defer server.Close()
	defer close(release)
	ws, _, err := websocket.Dial(ctx, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	r := &KernelRelay{ws: ws, done: make(chan struct{})}
	go r.readLoop()
	select {
	case <-r.Done():
	case <-ctx.Done():
		t.Fatal("relay stayed open after Jupyter reported dropped frames")
	}
}

func checkKernelTestRequest(t *testing.T, req *http.Request) {
	t.Helper()
	if req.TLS == nil || req.Header.Get(proxyTokenHeader) != kernelTestToken || req.Header.Get(clientAgentHeader) != ClientAgent ||
		req.Header.Get("Cookie") != "" || req.Header.Get("Origin") != "" || req.Header.Get("Authorization") != "" {
		t.Error("wrong runtime origin or auth headers")
	}
	if strings.HasSuffix(req.URL.Path, "/channels") {
		q := req.URL.Query()
		if len(q) != 2 || q.Get("colab-runtime-proxy-token") != kernelTestToken || q.Get("session_id") == "" ||
			req.Header.Get("Sec-WebSocket-Protocol") != "" {
			t.Error("wrong channels query or WebSocket subprotocol")
		}
	} else if req.URL.RawQuery != "" {
		t.Error("unexpected token query on REST request")
	}
}

func checkKernelCreateBody(t *testing.T, req *http.Request) {
	t.Helper()
	var model map[string]any
	if req.Header.Get("Content-Type") != "application/json" || json.NewDecoder(req.Body).Decode(&model) != nil ||
		len(model) != 1 || model["name"] != "python3" {
		t.Error("expected creation of a new Python kernel with no existing ID")
	}
}

func writeKernelTestModel(w http.ResponseWriter, status int, location string) {
	w.Header().Set("Location", location)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, `{"id":"owned-kernel","name":"python3"}`)
}

func serveKernelWire(t *testing.T, ctx context.Context, w http.ResponseWriter, req *http.Request, exchange func(func() kernelFrame, func(kernelFrame))) {
	t.Helper()
	ws, err := websocket.Accept(w, req, nil)
	if err != nil {
		t.Error(err)
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(kernelWireLimit)
	session := req.URL.Query().Get("session_id")
	read := func() kernelMessage {
		kind, data, err := ws.Read(ctx)
		if err != nil {
			t.Errorf("mock kernel read: %v", err)
			return kernelMessage{}
		}
		var msg kernelMessage
		if kind != websocket.MessageText || json.Unmarshal(data, &msg) != nil || msg.Header.Session != session ||
			msg.Channel != "shell" || msg.Header.ID == "" || msg.Header.Version != "5.3" {
			t.Error("invalid Jupyter shell message")
		}
		return msg
	}
	send := func(channel, msgType string, parent kernelHeader, content any) {
		data, _ := json.Marshal(content)
		msg := kernelMessage{Header: kernelHeader{Type: msgType}, Channel: channel, Parent: parent, Content: data}
		body, _ := json.Marshal(msg)
		if err := ws.Write(ctx, websocket.MessageText, body); err != nil {
			t.Errorf("mock kernel write: %v", err)
		}
	}
	install := read()
	if install.Header.Type != "execute_request" || !bytes.Contains(install.Content, []byte("_colaunch_install")) {
		t.Error("missing Python bootstrap request")
		return
	}
	send("shell", "execute_reply", kernelHeader{ID: "other", Session: session}, map[string]string{"status": "error"})
	send("shell", "execute_reply", install.Header, map[string]string{"status": "ok"})
	open := read()
	var comm kernelComm
	if open.Header.Type != "comm_open" || json.Unmarshal(open.Content, &comm) != nil || comm.Target != kernelRelayTarget || comm.ID == "" {
		t.Error("missing relay comm open request")
		return
	}
	send("iopub", "comm_msg", open.Header, kernelComm{ID: comm.ID, Data: kernelFrame{Op: "ready"}})
	exchange(func() kernelFrame {
		msg := read()
		var frame kernelComm
		if msg.Header.Type != "comm_msg" || json.Unmarshal(msg.Content, &frame) != nil || frame.ID != comm.ID {
			t.Error("expected relay comm message")
		}
		return frame.Data
	}, func(frame kernelFrame) {
		send("iopub", "comm_msg", kernelHeader{}, kernelComm{ID: comm.ID, Data: frame})
	})
	last := read()
	var closing kernelComm
	if last.Header.Type != "comm_close" || json.Unmarshal(last.Content, &closing) != nil || closing.ID != comm.ID {
		t.Error("expected comm_close before deleting the kernel")
	}
}
