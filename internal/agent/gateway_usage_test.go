package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const usageTestKey = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"

func (g *gatewayRuntime) runUsage(ctx context.Context, cmd string) (string, int, error) {
	code := "exec(" + strconv.Quote(usageControl) + ")"
	prefix := "python3 -I -c " + shellQuote(code) + " " + shellQuote(PluginDir(g.id)+"/private/test/usage.json") + " "
	args, ok := strings.CutPrefix(cmd, prefix)
	fields := strings.Fields(args)
	if !ok || len(fields) != 2 || strings.Contains(cmd, usageTestKey) {
		g.t.Fatal("unexpected usage command or exposed key")
	}
	file := filepath.Join(filepath.Dir(g.config), "usage.json")
	out, err := exec.CommandContext(ctx, python(g.t), "-I", "-c", code, file, fields[0], fields[1]).CombinedOutput()
	g.public(string(out))
	if strings.Contains(string(out), usageTestKey) {
		g.t.Fatal("key in control reply")
	}
	if _, stat := os.Stat(file); !os.IsNotExist(stat) {
		g.t.Fatal("private command retained")
	}
	return string(out), 0, err
}

func (g *gatewayRuntime) usage(cmd GatewayChange) []GatewayUsage {
	g.t.Helper()
	source, _ := strconv.Atoi(strings.TrimPrefix(g.id, GatewayPrefix))
	remote, _ := strconv.Atoi(strings.Fields(g.log)[2])
	rows, err := ManageGateway(g.t.Context(), g, source, remote, gatewayTestKey, cmd)
	if err != nil {
		g.t.Fatal(err)
	}
	return rows
}

func TestGatewayUsage(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+backendTestKey {
			t.Error("incorrect upstream credential")
		}
		if r.URL.Path == "/hold" {
			io.WriteString(w, "ok")
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			case <-time.After(8 * time.Second):
			}
			return
		}
		io.Copy(w, r.Body)
	}))
	defer server.Close()
	base, g, _ := startGateway(t, server, "api", backendTestKey, "")
	g.usage(GatewayChange{Op: "set", Limit: 1})
	g.usage(GatewayChange{Op: "add", ID: 1, Key: usageTestKey, Limit: 2, Concurrent: 1})
	gatewayRequest(t, "GET", base+"/__colaunch/usage", gatewayTestKey, nil, 403)
	gatewayRequest(t, "POST", base+"/echo", "bad", []byte("ignored"), 401)
	gatewayRequest(t, "GET", base+"/__colaunch/health", usageTestKey, nil, 200)
	hold := gatewayRequest(t, "GET", base+"/hold", usageTestKey, nil, 200)
	gatewayRequest(t, "GET", base+"/echo", usageTestKey, nil, 429)
	gatewayRequest(t, "POST", base+"/echo", gatewayTestKey, []byte("abc"), 200)
	gatewayRequest(t, "GET", base+"/echo", gatewayTestKey, nil, 429)
	rows := g.usage(GatewayChange{Op: "list"})
	if len(rows) != 2 || rows[0] != (GatewayUsage{Limit: 1, Requests: 1, Up: 3, Down: 3}) || rows[1] != (GatewayUsage{ID: 1, Limit: 2, Concurrent: 1, Requests: 1, Active: 1, Down: 2}) {
		t.Fatalf("isolated counters: %+v", rows)
	}
	close(release)
	if data, err := io.ReadAll(hold.Body); err != nil || string(data) != "ok" {
		t.Fatal("stream did not finish")
	}
	gatewayRequest(t, "POST", base+"/echo", usageTestKey, []byte("test"), 200)
	gatewayRequest(t, "GET", base+"/echo", usageTestKey, nil, 429)
	rows = g.usage(GatewayChange{Op: "set", ID: 1})
	if rows[1] != (GatewayUsage{ID: 1, Requests: 2, Up: 4, Down: 6}) {
		t.Fatalf("adjust reset usage: %+v", rows)
	}
	gatewayRequest(t, "GET", base+"/echo", usageTestKey, nil, 200)
	if len(g.usage(GatewayChange{Op: "revoke", ID: 1})) != 1 {
		t.Fatal("revoke failed")
	}
	gatewayRequest(t, "GET", base+"/echo", usageTestKey, nil, 401)
	g.usage(GatewayChange{Op: "set", Limit: 4})
	// Simultaneously compete for the three remaining requests.
	start := make(chan struct{})
	results := make(chan int, 12)
	for range cap(results) {
		go func() {
			<-start
			req, _ := http.NewRequest("GET", base+"/echo", nil)
			req.Header.Set("Authorization", "Bearer "+gatewayTestKey)
			res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
			if err != nil {
				results <- 0
				return
			}
			res.Body.Close()
			results <- res.StatusCode
		}()
	}
	close(start)
	counts := map[int]int{}
	for range cap(results) {
		counts[<-results]++
	}
	if counts[200] != 3 || counts[429] != 9 || g.usage(GatewayChange{Op: "list"})[0].Requests != 4 {
		t.Fatalf("quota race: %v", counts)
	}
}

func TestGatewayUsageGlobalLimit(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	base, g, _ := startGateway(t, server, "web", "", "")
	g.usage(GatewayChange{Op: "add", ID: 1, Key: usageTestKey})
	for range 16 {
		gatewayRequest(t, "GET", base+"/stream", gatewayTestKey, nil, 200)
		gatewayRequest(t, "GET", base+"/stream", usageTestKey, nil, 200)
	}
	req, _ := http.NewRequest("GET", base+"/stream", nil)
	req.Header.Set("Authorization", "Bearer "+gatewayTestKey)
	if res, err := (&http.Client{Timeout: time.Second}).Do(req); err == nil {
		res.Body.Close()
		t.Fatal("accepted connection 33")
	}
	// The private control channel must remain available at saturation.
	rows := g.usage(GatewayChange{Op: "list"})
	if len(rows) != 2 || rows[0].Active != 16 || rows[1].Active != 16 || rows[0].Requests != 16 || rows[1].Requests != 16 {
		t.Fatalf("global cap: %+v", rows)
	}
}

// Reading Content-Length bytes can complete before Python returns from
// sendall and releases the connection slot. Establish that boundary through
// the private control channel without retrying a billable HTTP request.
func (g *gatewayRuntime) idleUsage(requests uint64) GatewayUsage {
	g.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rows := g.usage(GatewayChange{Op: "list"})
		if len(rows) != 1 || rows[0].Requests != requests {
			g.t.Fatalf("unexpected admission count after %d requests: %+v", requests, rows)
		}
		if rows[0].Active == 0 {
			return rows[0]
		}
		if time.Now().After(deadline) {
			g.t.Fatalf("connection slot not released: %+v", rows[0])
		}
	}
}

func TestGatewayUsageImages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/userdata/colaunch.json" {
			t.Error("unexpected backend route")
		}
		fmt.Fprint(w, `{"family":"flux1-schnell","unet":"test.gguf"}`)
	}))
	defer server.Close()
	base, g, _ := startGateway(t, server, "comfyui", "", "")
	g.usage(GatewayChange{Op: "set", Limit: 2, Concurrent: 1})
	gatewayReject(t, base, "POST /v1/images/generations", "Upgrade: websocket\r\n")
	gatewayReject(t, base, "POST /v1/images/generations", "Expect: other\r\n")
	model := gatewayRequest(t, "GET", base+"/v1/models/", gatewayTestKey, nil, 200)
	body, err := io.ReadAll(model.Body)
	if err != nil {
		t.Fatal(err)
	}
	if row := g.idleUsage(1); row.Down != uint64(len(body)) || row.Up != 0 {
		t.Fatalf("model list accounting: %+v", row)
	}
	bad := gatewayRequest(t, "POST", base+"/v1/images/generations", gatewayTestKey, []byte("{"), 400)
	msg, err := io.ReadAll(bad.Body)
	if err != nil {
		t.Fatal(err)
	}
	g.idleUsage(2) // 429 below must be the quota, not a concurrent request.
	gatewayRequest(t, "POST", base+"/v1/images/generations", gatewayTestKey, nil, 429)
	row := g.idleUsage(2)
	if row.Requests != 2 || row.Active != 0 || row.Up != 1 || row.Down != uint64(len(body)+len(msg)) {
		t.Fatalf("images accounting: %+v", row)
	}
}
