package colab_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/e2e"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// stalledForwardSSH serves SSH whose exec channels run the real agent.py
// relay and whose direct-tcpip opens are never answered, as reported on a
// live runtime.
func stalledForwardSSH(t *testing.T) (*colab.SSH, *e2e.Relay, *atomic.Int32) {
	t.Helper()
	relay := e2e.NewRelay(t)
	host := sshKey(t)
	var stalled atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		cfg := &ssh.ServerConfig{NoClientAuth: true}
		cfg.AddHostKey(host)
		conn, channels, requests, err := ssh.NewServerConn(websocket.NetConn(context.Background(), ws, websocket.MessageBinary), cfg)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		go ssh.DiscardRequests(requests)
		var pending []ssh.NewChannel
		for ch := range channels {
			switch ch.ChannelType() {
			case "session":
				go relay.Serve(t, ch)
			case "direct-tcpip":
				stalled.Add(1)
				pending = append(pending, ch) // never answered
			default:
				ch.Reject(ssh.UnknownChannelType, "unsupported")
			}
		}
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, err := colab.DialSSH(ctx, &colab.Connection{URL: srv.URL, Token: testProxyToken}, sshKey(t), colab.SSHOptions{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client, relay, &stalled
}

func TestRelayPortWhenDirectTCPStalls(t *testing.T) {
	client, relay, stalled := stalledForwardSSH(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	_, err := client.DialPortWithin(ctx, 8188, 200*time.Millisecond)
	if !errors.Is(err, colab.ErrForwardStalled) || !errors.Is(err, context.DeadlineExceeded) || !colab.Alive(client) || stalled.Load() != 1 {
		t.Fatalf("stalled direct-tcpip = %v, connection alive: %t", err, colab.Alive(client))
	}

	// The server answers once its input ends, so this checks both
	// directions of the half-close and a payload over 1 MiB.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				got, _ := io.ReadAll(c)
				c.Write(append([]byte("got:"), got...))
			}()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	data := make([]byte, 3<<19)
	rand.Read(data)
	conn, err := client.RelayPort(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	wrote := make(chan error, 1)
	go func() {
		_, err := conn.Write(data)
		if err == nil {
			err = conn.(interface{ CloseWrite() error }).CloseWrite()
		}
		wrote <- err
	}()
	got, err := io.ReadAll(conn)
	if err != nil || <-wrote != nil {
		t.Fatalf("relay read %d bytes: %v", len(got), err)
	}
	if !bytes.Equal(got, append([]byte("got:"), data...)) {
		t.Fatalf("relay returned %d bytes, want %d unchanged", len(got), len(data)+4)
	}

	ln.Close()
	refused, err := client.RelayPort(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	defer refused.Close()
	if _, err := io.ReadAll(refused); err == nil || !strings.Contains(err.Error(), "relay: cannot connect") {
		t.Fatalf("refused relay = %v", err)
	}
	if relay.Execs() != 2 || stalled.Load() != 1 || !colab.Alive(client) {
		t.Fatalf("relay commands %d, direct-tcpip opens %d", relay.Execs(), stalled.Load())
	}
	if _, err := client.RelayPort(ctx, 0); err == nil {
		t.Fatal("relay accepted port 0")
	}
}
