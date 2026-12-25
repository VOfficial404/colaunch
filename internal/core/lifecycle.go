package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"colaunch/internal/i18n"
)

// Never classify a DELETE failure as a transient allocation error.
var errReleasePending = errors.New("runtime release unconfirmed")

func deleteRuntime(a *Account, owner, id string) error {
	if a == nil || a.Client == nil || owner == "" || a.Email != owner {
		return fmt.Errorf("%w: %s", errReleasePending, i18n.F("runtime.owner_missing", id, owner))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// DeleteRuntime also accepts a confirmed 404.
	if err := a.Client.DeleteRuntime(ctx, id); err != nil {
		return fmt.Errorf("%w: %s", errReleasePending, errText(err))
	}
	return nil
}

// Save only the condition, never a raw network error or credentials.
func (s *Session) releaseWarning() string {
	if s.waitingForAccount {
		return i18n.F("runtime.owner_missing", s.RuntimeID, s.Account)
	}
	if s.StopPending {
		return i18n.F("runtime.release_pending", s.RuntimeID, s.Account)
	}
	return ""
}

func (m *Manager) releaseFailed(s *Session, id string, err error, blockSharing bool) {
	s.RuntimeID, s.StopPending = id, true
	s.Phase, s.StopReason = PhaseRunning, ""
	s.waitingForAccount = m.Account(s.Account) == nil
	s.Err = s.releaseWarning()
	m.logf(s, "✗ %s", errText(err))
	if blockSharing {
		s.blockSharing()
	}
	m.saveState()
	m.Notify("error", s.Title(), s.Err)
}

func (m *Manager) resumeAccount(a *Account) {
	for _, s := range m.Sessions {
		if s.Account == a.Email && s.waitingForAccount && s.Phase == PhaseRunning {
			s.waitingForAccount = false
			s.Phase, s.Err = PhaseReattaching, s.releaseWarning()
			go m.reattach(s, a)
		}
	}
}
