package agent

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func relayCommand(t *testing.T, port string) *exec.Cmd {
	t.Helper()
	script := filepath.Join(t.TempDir(), "agent.py")
	if err := os.WriteFile(script, Script, 0o644); err != nil {
		t.Fatal(err)
	}
	return exec.Command(python(t), "-u", script, "relay", port)
}

// The relay carries binary data both ways and passes each direction's EOF
// on by itself: the server here answers only after its input ends.
func TestRelayHalfClose(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	served := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			served <- err
			return
		}
		defer c.Close()
		got, err := io.ReadAll(c)
		if err != nil {
			served <- err
			return
		}
		// Reply with the input reversed, after the client's half-close.
		for i, j := 0, len(got)-1; i < j; i, j = i+1, j-1 {
			got[i], got[j] = got[j], got[i]
		}
		_, err = c.Write(got)
		served <- err
	}()
	data := make([]byte, 1<<20+4093)
	rand.Read(data)
	cmd := relayCommand(t, strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	done := make(chan struct{})
	var out []byte
	go func() {
		out, err = cmd.Output()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		cmd.Process.Kill()
		t.Fatal("relay did not exit after both directions ended")
	}
	if err != nil {
		t.Fatalf("relay: %v %s", err, stderr.String())
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if len(out) != len(data) {
		t.Fatalf("relay returned %d bytes, want %d", len(out), len(data))
	}
	for i := range data {
		if out[len(out)-1-i] != data[i] {
			t.Fatalf("relay changed byte %d", i)
		}
	}
}

func TestRelayErrors(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	for _, port := range []string{"0", "65536", "-1", "x", closed} {
		cmd := relayCommand(t, port)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil || len(out) != 0 || !strings.HasPrefix(stderr.String(), "relay: ") {
			t.Errorf("relay %s = %q, %v, stderr %q", port, out, err, stderr.String())
		}
	}
}
