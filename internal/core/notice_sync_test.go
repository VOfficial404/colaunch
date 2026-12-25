package core

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/notify"
)

type noticeTransport struct {
	calls chan string
	hold  chan struct{}
	fail  atomic.Bool
}

func (sh *noticeTransport) Done() <-chan struct{} { return nil }
func (sh *noticeTransport) Close() error          { return nil }
func (sh *noticeTransport) Run(_ context.Context, cmd string) (string, int, error) {
	if strings.Contains(cmd, "status") {
		return "{}", 0, nil
	}
	sh.calls <- cmd
	if sh.fail.Swap(false) {
		return "", 1, errors.New("sensitive-transport-output")
	}
	return agent.Home + "/notices", 0, nil
}

func (sh *noticeTransport) Upload(ctx context.Context, path string, _ []byte) error {
	sh.calls <- path
	select {
	case <-sh.hold:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (sh *noticeTransport) expect(t *testing.T, want string) {
	t.Helper()
	select {
	case cmd := <-sh.calls:
		if !strings.Contains(cmd, "notices") || !strings.Contains(cmd, want) {
			t.Fatalf("expected notices %s", want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for notices %s", want)
	}
}

func noticeFixture(t *testing.T) (*Manager, *Session, *noticeTransport) {
	m := New(t.TempDir(), mapSecrets{})
	t.Cleanup(m.Close)
	a := acct("test@example.invalid")
	sh := &noticeTransport{calls: make(chan string, 10), hold: make(chan struct{})}
	s := &Session{Phase: PhaseDeploying, shell: sh, sessionRecord: sessionRecord{Account: a.Email}}
	m.Accounts, m.Sessions = []*Account{a}, []*Session{s}
	m.Settings.Notifications.Channels = []notify.Channel{{ID: "one", Kind: notify.KindWebhook, Enabled: true, Runtime: true,
		Events: []string{notify.EventStopped}, Secret: map[string]string{"url": "https://example.invalid/hook"}}}
	return m, s, sh
}

func TestNoticeDeleteDuringDeployment(t *testing.T) {
	m, s, sh := noticeFixture(t)
	go m.applyNotices(m.ctx, s, sh)
	sh.expect(t, "prepare")
	sh.expect(t, agent.NoticesPath)
	m.DeleteChannel("one")
	close(sh.hold)
	sh.expect(t, "seal")
	sh.expect(t, "clear")
	s.notices.mu.Lock()
	defer s.notices.mu.Unlock()
	if s.notices.shell != sh || len(sh.calls) != 0 {
		t.Fatal("the clear was not the last completed write")
	}
}

func TestNoticeDisableRetriesAndReconnects(t *testing.T) {
	m, s, sh := noticeFixture(t)
	posted := make(chan func(), 8)
	m.Post = func(fn func()) { posted <- fn }
	m.Peek = func(fn func()) { fn() }
	sh.fail.Store(true)
	ch, _ := m.Channel("one")
	ch.Runtime = false
	m.SaveChannel(ch)
	sh.expect(t, "clear")
	select {
	case flush := <-posted:
		flush()
	case <-time.After(3 * time.Second):
		t.Fatal("no failure log")
	}
	if len(s.Log) == 0 || strings.Contains(s.Log[0].Text, "sensitive-transport-output") {
		t.Fatal("missing or unsafe sync failure warning")
	}
	if !s.notices.pending() {
		t.Fatal("failed clear was acknowledged")
	}
	m.due(false, true, false)
	sh.expect(t, "clear")
	s.Phase = PhaseRunning
	m.watch(s, m.Accounts[0])
	if len(sh.calls) != 0 {
		t.Fatal("successful clear repeated on the same shell")
	}
	next := &noticeTransport{calls: make(chan string, 4)}
	s.mu.Lock()
	s.shell = next
	s.mu.Unlock()
	m.watch(s, m.Accounts[0])
	next.expect(t, "clear")
}
