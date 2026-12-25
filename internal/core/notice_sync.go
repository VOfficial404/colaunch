package core

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/i18n"
)

// Serialize the whole prepare/upload/seal sequence with clear. Only a
// successful write acknowledges the revision seen before taking the snapshot.
type noticeSync struct {
	wanted atomic.Uint64
	mu     sync.Mutex
	sent   uint64
	shell  colab.Transport
	warned bool
}

// Main thread. The watchdog may already have credentials during deployment.
func (m *Manager) pushNotices() {
	for _, s := range m.Sessions {
		s.notices.wanted.Add(1)
		switch s.Phase {
		case PhaseGuarding, PhaseDeploying, PhaseForwarding, PhaseRunning:
			m.queueNotices(s)
		}
	}
}

// Deployment can run for many ticks before regular runtime watches start.
// Never wait on the main thread while a writer is requesting its snapshot.
func (n *noticeSync) pending() bool {
	if !n.mu.TryLock() {
		return false
	}
	defer n.mu.Unlock()
	return n.shell == nil || n.sent != n.wanted.Load()
}

func (m *Manager) queueNotices(s *Session) {
	a := m.Account(s.Account)
	gen, live := s.liveGeneration()
	if !live || a == nil || m.ctx.Err() != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
		defer cancel()
		sh, err := m.shellOfGeneration(ctx, s, a, gen)
		if !s.currentGeneration(gen) || m.ctx.Err() != nil {
			return
		}
		if err != nil {
			sh = nil
		}
		m.applyNotices(ctx, s, sh)
	}()
}

// Called with notices.mu held. Transport errors can contain request data.
func (m *Manager) noticeFailure(s *Session) {
	s.notices.shell = nil
	if !s.notices.warned {
		m.logf(s, "✗ %s", i18n.T("notice.sync_failed"))
		s.notices.warned = true
	}
}
