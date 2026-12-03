package e2e

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"colaunch/internal/agent"
)

// RelayCommand is the exec command colab.SSH.RelayPort sends, before its port.
const RelayCommand = "python3 -u " + agent.Path + " relay "

// Relay answers SSH session channels as a runtime's sshd does for
// `agent.py relay`, running the real agent.py with Python. Other commands
// exit 0 without output.
type Relay struct {
	python, script string

	mu    sync.Mutex
	execs int
}

// NewRelay writes agent.py to a temporary folder; without Python, the test
// is skipped.
func NewRelay(t testing.TB) *Relay {
	py := Python(t)
	script := filepath.Join(t.TempDir(), "agent.py")
	if err := os.WriteFile(script, agent.Script, 0o644); err != nil {
		t.Fatal(err)
	}
	return &Relay{python: py, script: script}
}

// Execs is how many relay commands have run.
func (r *Relay) Execs() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.execs
}

// Serve answers one session channel.
func (r *Relay) Serve(t testing.TB, pending ssh.NewChannel) {
	ch, requests, err := pending.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	for req := range requests {
		if req.Type != "exec" {
			req.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		if ssh.Unmarshal(req.Payload, &payload) != nil {
			req.Reply(false, nil)
			return
		}
		req.Reply(true, nil)
		var code uint32
		if port, ok := strings.CutPrefix(payload.Command, RelayCommand); ok {
			r.mu.Lock()
			r.execs++
			r.mu.Unlock()
			code = r.run(t, ch, port)
		}
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
		return
	}
}

// run passes EOF on as sshd does: the channel's EOF closes the command's
// stdin, and the command's closed stdout sends EOF, each independently.
func (r *Relay) run(t testing.TB, ch ssh.Channel, port string) uint32 {
	cmd := exec.Command(r.python, "-u", r.script, "relay", port)
	cmd.Env = append(os.Environ(), "NO_PROXY=*", "no_proxy=*")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Error(err)
		return 1
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Error(err)
		return 1
	}
	cmd.Stderr = ch.Stderr()
	if err := cmd.Start(); err != nil {
		t.Error(err)
		return 1
	}
	go func() {
		io.Copy(stdin, ch)
		stdin.Close()
	}()
	io.Copy(ch, stdout)
	ch.CloseWrite()
	if err := cmd.Wait(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return uint32(exit.ExitCode())
		}
		t.Error(err)
		return 1
	}
	return 0
}
