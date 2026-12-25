package core

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

func TestBudgetLaunch(t *testing.T) {
	register(t, webPlugin{kind: plugins.PortOpenAI}) // Validation always stops before the network.
	form := DeployForm{Plugin: "webtest", Guards: Guards{SpendCap: 5}}
	for _, a := range []*Account{
		{},
		{Quota: &colab.Quota{Balance: 40}, QuotaErr: "offline"},
		{Quota: &colab.Quota{Balance: 40}, SignedOut: true},
		{Quota: &colab.Quota{Balance: 40, FetchedAt: time.Now().Add(-time.Hour)}},
	} {
		m := managerWith(t, a.Quota)
		m.Active().QuotaErr, m.Active().SignedOut = a.QuotaErr, a.SignedOut
		if s, err := m.Launch(form); err == nil || err.Error() != i18n.T("budget.refresh") || s != nil || len(m.Sessions) != 0 {
			t.Fatalf("unsafe launch: %v, %v", s, err)
		}
	}
	for _, balance := range []float64{0, 40} {
		m := managerWith(t, &colab.Quota{Balance: balance})
		s, err := m.Launch(form)
		if err != nil || !s.BalanceKnown || s.StartBalance != balance {
			t.Fatalf("balance %v: %v, %v", balance, s, err)
		}
	}
	form.SpendCap = 0
	if s, err := managerWith(t, nil).Launch(form); err != nil || s.BalanceKnown {
		t.Fatalf("uncapped launch: %v, %v", s, err)
	}
}

func TestBudgetBeforeRetry(t *testing.T) {
	m := managerWith(t, &colab.Quota{Balance: 100})
	m.Peek = func(fn func()) { fn() }
	a := m.Active()
	s := &Session{sessionRecord: sessionRecord{Account: a.Email, Guards: Guards{SpendCap: 5}}}
	if err := s.captureBalance(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	a.Quota = &colab.Quota{Balance: 97, RateHourly: 4}
	if err := m.checkAssignmentBudget(t.Context(), s, a); err != nil || s.StartBalance != 100 {
		t.Fatalf("retry reset balance: %v, %v", s.StartBalance, err)
	}
	now := time.Unix(1700000000, 0)
	a.Quota.FetchedAt = now.Add(-time.Minute)
	if w := watchdogFor(&s.sessionRecord, a.Quota, now); w.BudgetAt != now.Add(29*time.Minute).Unix() {
		t.Fatalf("missed assignment cost or snapshot age: %+v", w)
	}
	a.Quota = &colab.Quota{Balance: 95}
	if err := m.checkAssignmentBudget(t.Context(), s, a); err == nil || err.Error() != i18n.T("budget.exhausted") {
		t.Fatalf("exhausted retry: %v", err)
	}
	a.Quota = nil
	if err := m.checkAssignmentBudget(t.Context(), s, a); err == nil {
		t.Fatal("retry without quota")
	}
}

func TestBudgetRestartAndLogin(t *testing.T) {
	m := managerWith(t, nil)
	for _, r := range []sessionRecord{
		{ID: "legacy-positive", StartBalance: 20},
		{ID: "legacy-unknown"},
		{ID: "zero", BalanceKnown: true},
	} {
		r.Account, r.Guards.SpendCap = m.Active().Email, 5
		m.Sessions = append(m.Sessions, &Session{sessionRecord: r, Phase: PhaseRunning})
	}
	m.saveState()
	restarted := New(m.Dir, mapSecrets{})
	defer restarted.Close()
	restarted.Post = func(func()) {}
	old := restarted.Active()
	old.SignedOut, old.Quota = false, &colab.Quota{Balance: 15}
	a := &Account{accountRecord: old.accountRecord, Quota: &colab.Quota{Balance: 16}}
	restarted.Accounts[0] = a
	restarted.checkBalance(old)
	positive, unknown, zero := restarted.Sessions[0], restarted.Sessions[1], restarted.Sessions[2]
	if positive.Phase != PhaseReattaching {
		t.Fatal("obsolete account stopped restored session")
	}
	restarted.checkBalance(a)
	if unknown.StopReason != "budget" || positive.StopReason != "" || zero.StopReason != "" || !zero.hasBaseline() {
		t.Fatalf("restored stop reasons: %q %q %q", unknown.StopReason, positive.StopReason, zero.StopReason)
	}
	a.Quota = &colab.Quota{Balance: 15}
	restarted.checkBalance(a)
	if positive.StopReason != "budget" || positive.StartBalance != 20 {
		t.Fatal("legacy positive baseline lost")
	}
}

type budgetShell struct {
	writes []agent.Watchdog
	fail   bool
}

func (sh *budgetShell) Upload(_ context.Context, path string, data []byte) error {
	if path == agent.Home+"/watchdog.json" {
		if sh.fail {
			return errors.New("offline")
		}
		var w agent.Watchdog
		if err := json.Unmarshal(data, &w); err != nil {
			return err
		}
		sh.writes = append(sh.writes, w)
	}
	return nil
}

func (*budgetShell) Run(context.Context, string) (string, int, error) { return "", 0, nil }
func (*budgetShell) Done() <-chan struct{}                            { return nil }
func (*budgetShell) Close() error                                     { return nil }

func TestBudgetRateRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(t.TempDir(), mapSecrets{})
		defer m.Close()
		a := &Account{accountRecord: accountRecord{Email: "test@example.com"}, Quota: &colab.Quota{Balance: 96}}
		sh := &budgetShell{}
		s := &Session{Phase: PhaseDeploying, shell: sh, sessionRecord: sessionRecord{Account: a.Email, StartBalance: 100, Guards: Guards{SpendCap: 10}}}
		m.Accounts, m.Sessions = []*Account{a}, []*Session{s}
		if err := m.applyWatchdog(t.Context(), s, a, sh); err != nil {
			t.Fatal(err)
		}
		if !s.budgetWarn || len(sh.writes) != 1 || sh.writes[0].BudgetAt != 0 {
			t.Fatal("missing local-only warning or invented deadline")
		}
		a.Quota.RateHourly, sh.fail = 4, true
		m.checkBalance(a)
		synctest.Wait()
		if s.sentWD != nil || !s.budgetWarn {
			t.Fatal("failed write recorded as installed")
		}
		sh.fail = false
		m.checkBalance(a)
		synctest.Wait()
		if s.budgetWarn || len(sh.writes) != 2 || sh.writes[1].BudgetAt != time.Now().Add(90*time.Minute).Unix() {
			t.Fatalf("recovered watchdog: %+v", sh.writes)
		}
		a.Quota.RateHourly = 0
		m.checkBalance(a)
		synctest.Wait()
		if len(sh.writes) != 2 || !s.budgetWarn {
			t.Fatal("rate outage erased installed deadline or lacked warning")
		}
		a.Quota.Balance = 90
		m.checkBalance(a)
		synctest.Wait()
		if s.StopReason != "budget" {
			t.Fatal("deployment continued at cap without rate")
		}
	})
}
