package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"colaunch/internal/colab"
	"colaunch/internal/plugins"
)

func releaseAccount(email string, respond func(*http.Request) (int, string)) *Account {
	a := acct(email)
	a.Client = &colab.Client{
		Token: func(context.Context) (string, error) { return "test", nil },
		HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			status, body := respond(r)
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})},
	}
	return a
}

func TestReleaseFailureStopsGrabAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, mapSecrets{})
	defer m.Close()
	wait := forwardPosts(t, m)
	var creates, deletes atomic.Int32
	a := releaseAccount("owner@example.com", func(r *http.Request) (int, string) {
		switch r.Method {
		case http.MethodPost:
			if creates.Add(1) > 1 {
				return 403, `{}`
			}
			return 200, `{"done":true,"response":{"name":"runtimes/r1","connectionInfo":{"url":"https://test.invalid","token":"test"}}}`
		case http.MethodDelete:
			deletes.Add(1)
			return 503, `{}`
		}
		return 403, `{}`
	})
	m.http = a.Client.HTTP
	m.Accounts = []*Account{a}
	s := &Session{Phase: PhaseValidating}
	s.ID, s.Account = "task", a.Email
	m.Sessions = []*Session{s}
	machine := Machine{Variant: "gpu", Accelerator: "A100", Fallbacks: []string{"T4"}, Grab: true}
	go m.launch(m.ctx, s, a, &plugins.ScriptPlugin{}, machine, 3, 0)
	wait(func() bool { return s.Ended() || s.Phase == PhaseRunning })
	if s.Ended() || s.RuntimeID != "r1" || s.runtimeID() != "r1" || !s.StopPending || creates.Load() != 1 || deletes.Load() != 1 {
		t.Fatalf("phase=%s id=%q creates=%d deletes=%d", s.Phase, s.RuntimeID, creates.Load(), deletes.Load())
	}
	m.Close()
	restored := New(dir, mapSecrets{})
	defer restored.Close()
	if len(restored.Sessions) != 1 {
		t.Fatal("lost pending session")
	}
	s = restored.Sessions[0]
	if s.Account != a.Email || s.runtimeID() != "r1" || !strings.Contains(s.Err, a.Email) {
		t.Fatalf("lost ownership or warning: %q %q %q", s.Account, s.runtimeID(), s.Err)
	}
	wait = forwardPosts(t, restored)
	other := releaseAccount("other@example.com", func(*http.Request) (int, string) {
		t.Error("used a different account")
		return 404, `{}`
	})
	restored.Accounts = []*Account{other}
	restored.Settings.ActiveAccount = other.Email
	info := 0
	restored.Notify = func(kind, _, _ string) {
		if kind == "info" {
			info++
		}
	}
	restored.reattach(s, nil)
	wait(func() bool { return s.Phase != PhaseReattaching })
	restored.Stop(s, "user")
	wait(func() bool { return s.Phase != PhaseStopping })
	restored.resumeAccount(other)
	if s.Phase != PhaseRunning || !s.waitingForAccount || s.runtimeID() != "r1" || info != 0 || !strings.Contains(s.Err, a.Email) {
		t.Fatalf("missing owner: %s %q notices=%d", s.Phase, s.Err, info)
	}
	owner := releaseAccount(a.Email, func(r *http.Request) (int, string) {
		if r.Method == http.MethodDelete {
			if r.URL.Path != "/v1beta/runtimes/r1" {
				t.Errorf("wrong runtime %s", r.URL.Path)
			}
			deletes.Add(1)
			return 404, `{}`
		}
		return 503, `{}`
	})
	restored.Accounts = append(restored.Accounts, owner)
	restored.resumeAccount(owner)
	if s.Phase != PhaseReattaching {
		t.Fatal("owner login did not resume the session")
	}
	wait(func() bool { return s.Phase == PhaseRunning })
	if !strings.Contains(s.Err, a.Email) || deletes.Load() != 1 {
		t.Fatal("reattach lost warning or attempted automatic deletion")
	}
	restored.Stop(s, "user")
	wait(func() bool { return s.Phase == PhaseStopped })
	if s.StopPending || s.Err != "" || deletes.Load() != 2 || info != 1 {
		t.Fatal("confirmed absence did not finish the retry exactly once")
	}
	again := New(dir, mapSecrets{})
	defer again.Close()
	if len(again.Sessions) != 0 {
		t.Fatal("confirmed release was still pending on disk")
	}
}

func TestStopWaitsForLateAssignment(t *testing.T) {
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	wait := forwardPosts(t, m)
	s := &Session{Phase: PhaseValidating}
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	s.cancel = cancel
	var deletes atomic.Int32
	a := releaseAccount("owner@example.com", func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			m.Post(func() { m.Stop(s, "user") })
			<-ctx.Done()
			return 200, `{"done":true,"response":{"name":"runtimes/late","connectionInfo":{}}}`
		}
		if r.Method == http.MethodDelete && r.URL.Path == "/v1beta/runtimes/late" {
			deletes.Add(1)
		}
		return 503, `{}`
	})
	s.Account, s.ID = a.Email, "late-task"
	m.Accounts, m.Sessions = []*Account{a}, []*Session{s}
	go m.launch(ctx, s, a, &plugins.ScriptPlugin{}, Machine{}, 1, 0)
	wait(func() bool { return s.Ended() || s.Phase == PhaseRunning })
	if s.Ended() || !s.StopPending || s.RuntimeID != "late" || deletes.Load() != 1 {
		t.Fatalf("late assignment: %s %q deletes=%d", s.Phase, s.RuntimeID, deletes.Load())
	}
}

func TestFailedDeploymentKeepsRuntimeOnDeleteError(t *testing.T) {
	m := New(t.TempDir(), mapSecrets{})
	defer m.Close()
	wait := forwardPosts(t, m)
	var deletes atomic.Int32
	a := releaseAccount("owner@example.com", func(r *http.Request) (int, string) {
		if r.Method == http.MethodDelete && deletes.Add(1) == 1 {
			return 503, `{}`
		}
		return 204, ""
	})
	m.Accounts = []*Account{a}
	s := &Session{rid: "assigned", Phase: PhaseDeploying}
	s.Account, s.ID = a.Email, "task"
	m.Sessions = []*Session{s}
	m.Settings.KeepFailed = false
	m.fail(s, a, errors.New("deployment failed"))
	wait(func() bool { return s.Phase != PhaseDeploying })
	if s.Ended() || s.RuntimeID != "assigned" || !s.StopPending || s.Err == "" || deletes.Load() != 1 {
		t.Fatalf("lost failed deployment: %s %q", s.Phase, s.Err)
	}
	m.Stop(s, "user")
	wait(func() bool { return s.Phase == PhaseStopped })
	if deletes.Load() != 2 || s.StopPending {
		t.Fatal("retry did not release the runtime")
	}
}
