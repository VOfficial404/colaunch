package core

import (
	"context"
	"errors"
	"math"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/i18n"
)

func validBalance(q *colab.Quota) bool {
	return q != nil && q.Balance >= 0 && !math.IsInf(q.Balance, 0)
}

// Old versions wrote zero for both an unknown balance and a real zero.
func (s *sessionRecord) hasBaseline() bool {
	return s.StartBalance > 0 || (s.StartBalance == 0 && s.BalanceKnown)
}

func (a *Account) budgetQuota(now time.Time) *colab.Quota {
	if a == nil || a.SignedOut || a.QuotaErr != "" || !validBalance(a.Quota) {
		return nil
	}
	// Allow two normal polling intervals. Older snapshots may predate a top-up.
	if at := a.Quota.FetchedAt; !at.IsZero() && now.Sub(at) > 2*time.Minute {
		return nil
	}
	return a.Quota
}

func (s *sessionRecord) captureBalance(a *Account, now time.Time) error {
	if q := a.budgetQuota(now); q != nil {
		s.StartBalance, s.BalanceKnown = q.Balance, true
	} else if s.Guards.SpendCap > 0 {
		return errors.New(i18n.T("budget.refresh"))
	}
	return nil
}

// remainingBudget uses the same account-wide balance delta locally and on
// the runtime. A top-up cannot extend the allowance beyond the whole cap.
func (s *sessionRecord) remainingBudget(q *colab.Quota) (float64, string) {
	left, reason := math.Inf(1), ""
	if s.Guards.SpendCap > 0 {
		if !s.hasBaseline() {
			return 0, "budget"
		}
		left, reason = s.Guards.SpendCap-max(0, s.StartBalance-q.Balance), "budget"
	}
	if floor := s.Guards.BalanceFloor; floor > 0 && left > 0 && q.Balance-floor < left {
		return q.Balance - floor, "floor"
	}
	return left, reason
}

// Validation and grabbing can take minutes. Check again before each paid
// attempt without moving the initial baseline.
func (m *Manager) checkAssignmentBudget(ctx context.Context, s *Session, a *Account) error {
	result := make(chan error, 1)
	m.peek(func() {
		if s.Guards.SpendCap > 0 {
			q := a.budgetQuota(time.Now())
			if m.Account(s.Account) != a || q == nil || !s.hasBaseline() {
				result <- errors.New(i18n.T("budget.refresh"))
				return
			}
			if left, _ := s.remainingBudget(q); left <= 0 {
				result <- errors.New(i18n.T("budget.exhausted"))
				return
			}
		}
		result <- nil
	})
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Called on the main thread, including when a quota arrives during deployment.
func (m *Manager) stopAtBudget(s *Session, q *colab.Quota) bool {
	if s.Guards.SpendCap > 0 && !s.hasBaseline() {
		msg := i18n.T("budget.legacy")
		m.logf(s, "%s", msg)
		m.Notify("error", s.Title(), msg)
		m.Stop(s, "budget")
		return true
	}
	if validBalance(q) {
		if left, reason := s.remainingBudget(q); left <= 0 {
			m.Stop(s, reason)
			return true
		}
	}
	return false
}

func (m *Manager) warnBudget(s *Session, key string) {
	if !s.budgetWarn {
		s.budgetWarn = true
		msg := i18n.T(key)
		m.logf(s, "%s", msg)
		m.Notify("error", s.Title(), msg)
	}
}

func (m *Manager) syncBudget(s *Session, w *agent.Watchdog) {
	var a *Account
	s.watchdogMu.Lock()
	defer s.watchdogMu.Unlock()
	current := make(chan *Account, 1)
	m.peek(func() {
		if s.sentWD != w || s.Ended() || s.Phase == PhaseStopping {
			current <- nil
			return
		}
		current <- m.Account(s.Account)
	})
	select {
	case a = <-current:
		if a == nil {
			return
		}
	case <-m.ctx.Done():
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
	defer cancel()
	sh, err := m.shellOf(ctx, s, a)
	if err == nil {
		err = agent.SetWatchdog(ctx, sh, *w)
	}
	m.Post(func() {
		if s.sentWD != w {
			return
		}
		if err != nil {
			s.sentWD = nil
			m.warnBudget(s, "budget.sync_failed")
		} else if s.budgetWarn {
			s.budgetWarn = false
			m.logf(s, "%s", i18n.T("budget.synced"))
		}
	})
}
