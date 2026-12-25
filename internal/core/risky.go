package core

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

// What the settings' risky features refuse while they're off.
var (
	// ErrFreeWebUI is a task used through a web page refused on the free
	// tier, which Colab's FAQ restricts.
	ErrFreeWebUI = errors.New("on Colab's free tier, tasks used through a web page are off: turn them on under Settings → Risky features")
	// ErrPublicLinksOff is a public link asked for with them off.
	ErrPublicLinksOff = errors.New("public links are off: turn them on under Settings → Risky features")
	// ErrPublicLinkNeedsKey is a public link to an OpenAI API that takes
	// no API key, which anyone could use.
	ErrPublicLinkNeedsKey = errors.New("the API has no API key: set one and deploy again before making it public")
)

// grabMachine is the machine as grab asks for it: the wait between rounds
// no shorter than the settings allow.
func (m *Manager) grabMachine(machine Machine) Machine {
	machine.RetrySeconds = max(machine.RetrySeconds, m.Settings.MinRetry())
	return machine
}

// FreeTier reports whether the account has only Colab's free tier: no
// subscription, or no compute units left. False while its quota is unknown.
func (a *Account) FreeTier() bool {
	if a == nil || a.Quota == nil {
		return false
	}
	switch a.Quota.Tier {
	case "NONE", "FREE", "UNSPECIFIED":
		return true
	}
	return a.Quota.Balance <= 0
}

// portLister is a plugin that says which ports it serves before it runs.
type portLister interface{ Ports() []plugins.Port }

// WebTask reports whether a plugin is used through a web page: ComfyUI, or
// one that serves a port of kind web or comfyui. The llama plugin's OpenAI
// API isn't.
func WebTask(p plugins.Plugin) bool {
	if p == nil {
		return false
	}
	if p.ID() == "comfyui" {
		return true
	}
	var ports []plugins.Port
	switch x := p.(type) {
	case *plugins.ScriptPlugin:
		ports = x.Manifest.Ports
	case portLister:
		ports = x.Ports()
	}
	for _, port := range ports {
		if port.Kind == plugins.PortWeb || port.Kind == plugins.PortComfy {
			return true
		}
	}
	return false
}

// Shareable reports whether a port of this kind can have a public link.
func Shareable(k plugins.PortKind) bool {
	return k == plugins.PortWeb || k == plugins.PortOpenAI || k == plugins.PortComfy || k == PortGateway
}

func (s *Session) declaredPort(remote int) (plugins.Port, bool) {
	if remote > 0 && remote <= 65535 {
		if s.Result != nil {
			for _, p := range s.Result.Ports {
				if p.Remote == remote {
					return p, true
				}
			}
		}
		for _, f := range s.Forwards {
			if !f.Extra && f.Port.Remote == remote {
				return f.Port, true
			}
		}
	}
	return plugins.Port{}, false
}

func (m *Manager) allowSharing(s *Session) error {
	if s.ModelPending || s.Models.Action == SwitchModel {
		return errors.New(i18n.T("models.busy"))
	}
	if !m.Settings.Risky.PublicLinks {
		return ErrPublicLinksOff
	}
	if s.Phase != PhaseRunning {
		return errors.New(i18n.T("gateway.runtime"))
	}
	if s.sharingBlocked {
		return errors.New(i18n.T("gateway.stale"))
	}
	return nil
}

func (m *Manager) publicationPort(s *Session, remote int) (plugins.Port, error) {
	if err := m.allowSharing(s); err != nil {
		return plugins.Port{}, err
	}
	if g := s.gatewayAt(remote); g != nil {
		p, ready := s.GatewayPort(remote)
		if !ready || g.disable {
			return p, errors.New(i18n.T("gateway.stop_first"))
		}
		return p, nil
	}
	p, ok := s.declaredPort(remote)
	if !ok || p.Kind == PortGateway {
		return plugins.Port{}, errors.New(i18n.T("gateway.source"))
	}
	if s.ModelAPI(remote).active() {
		return p, errors.New(i18n.T("gateway.stop_first"))
	}
	if p.Kind == plugins.PortAPI {
		return p, errors.New(i18n.T("gateway.required"))
	}
	if !Shareable(p.Kind) {
		return p, errors.New(i18n.T("gateway.source"))
	}
	if p.Kind == plugins.PortOpenAI && (s.Result == nil || strings.TrimSpace(s.Result.APIKey) == "") {
		return p, ErrPublicLinkNeedsKey
	}
	return p, nil
}

// PublicLink tracks a Cloudflare quick tunnel, independently of its latest
// public check. The app keeps it in memory for the lifetime of the session.
type PublicLink struct {
	Remote int
	URL    string
	// Err is the latest startup, check or stop diagnostic.
	Err      string
	Starting bool
	Checking bool
	Stopping bool
	stopDone <-chan struct{}
	Verified bool

	port       plugins.Port
	cancel     context.CancelFunc
	launchDone <-chan struct{}
}

// Live reports whether the tunnel may still be running or starting.
func (l *PublicLink) Live() bool { return l != nil && (l.Starting || l.URL != "" || l.Stopping) }

// PublicLink is the public link of a port of the session's runtime, nil
// for none.
func (s *Session) PublicLink(remote int) *PublicLink { return s.Public[remote] }

// HasPublicLink reports whether any port of the session is public, or
// about to be.
func (s *Session) HasPublicLink() bool {
	for _, l := range s.Public {
		if l.Live() {
			return true
		}
	}
	return false
}

// openShare starts the tunnel on the runtime; tests replace it.
var openShare = agent.OpenShare

// stopShare closes it.
var stopShare = agent.StopShare

// StartPublicLink makes a public link to a port of a running session, in
// the background; s.Public says how it goes. Call it from the main thread.
func (m *Manager) StartPublicLink(s *Session, remote int) error {
	port, err := m.publicationPort(s, remote)
	if err != nil {
		return err
	}
	if s.Public[remote].Live() {
		return nil
	}
	a := m.Account(s.Account)
	if a == nil {
		return errors.New("no account")
	}
	gen, live := s.liveGeneration()
	if !live {
		return errReplaced
	}
	ctx, cancel := context.WithCancel(m.ctx)
	done := make(chan struct{})
	l := &PublicLink{Remote: remote, Starting: true, port: port, cancel: cancel, launchDone: done}
	if s.Public == nil {
		s.Public = map[int]*PublicLink{}
	}
	s.Public[remote] = l
	title := s.Title()
	m.logf(s, "%s", i18n.F("share.launch_port", remote))
	go func() {
		defer close(done)
		defer cancel()
		shellCtx, shellCancel := context.WithTimeout(ctx, 30*time.Second)
		sh, err := m.shellOfGeneration(shellCtx, s, a, gen)
		shellCancel()
		base := ""
		if err != nil {
			err = errors.New(i18n.F("share.runtime_unavailable", errText(err)))
		} else {
			base, err = openShare(ctx, sh, remote)
			if base != "" && !agent.ValidShareURL(base) {
				base, err = "", errors.New(i18n.T("share.invalid_address"))
			}
		}
		if base == "" && err == nil {
			err = errors.New(i18n.T("share.invalid_address"))
		}
		var cleanupErr error
		if sh != nil && (base == "" || ctx.Err() != nil) {
			cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
			cleanupErr = stopShare(cleanup, sh, remote)
			stop()
		}
		if ctx.Err() != nil {
			return
		}
		if base == "" {
			m.Post(func() {
				if s.Public[remote] != l || l.Stopping {
					return
				}
				// Keep the existing Cancel action if remote cleanup is uncertain.
				l.Starting = cleanupErr != nil
				if cleanupErr != nil {
					err = errors.Join(err, errors.New(i18n.F("share.close_unconfirmed", errText(cleanupErr))))
				}
				m.reportPublicLink(s, l, title, "error", errText(err))
			})
			return
		}
		m.Post(func() {
			if s.Public[remote] != l || l.Stopping {
				return
			}
			l.URL, l.Starting, l.Checking = base, false, true
			m.logf(s, "%s", i18n.F("share.address_assigned", remote, base))
		})
		m.checkPublicLink(ctx, s, l, title, base, port, err, func(context.Context) (colab.Transport, error) {
			return sh, nil
		})
	}()
	return nil
}

// CheckPublicLink repeats the check of an assigned URL without restarting
// the tunnel. Call it from the main thread.
func (m *Manager) CheckPublicLink(s *Session, remote int) {
	l := s.Public[remote]
	if l == nil || l.URL == "" || l.Checking || l.Stopping || !m.Settings.Risky.PublicLinks || s.Phase != PhaseRunning {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	l.cancel, l.Checking, l.Verified = cancel, true, false
	base, port, a, title := l.URL, l.port, m.Account(s.Account), s.Title()
	go func() {
		defer cancel()
		m.checkPublicLink(ctx, s, l, title, base, port, nil, func(ctx context.Context) (colab.Transport, error) {
			if a == nil {
				return nil, errors.New(i18n.T("share.account_missing"))
			}
			return m.shellOf(ctx, s, a)
		})
	}()
}

func (m *Manager) checkPublicLink(ctx context.Context, s *Session, l *PublicLink, title, base string, port plugins.Port, startupErr error, shell func(context.Context) (colab.Transport, error)) {
	status, err := checkPublicShare(ctx, base, port, shell)
	if ctx.Err() != nil {
		return
	}
	m.Post(func() {
		if s.Public[port.Remote] != l || l.Stopping {
			return
		}
		l.Checking, l.Verified = false, err == nil
		if err != nil {
			m.reportPublicLink(s, l, title, "error", errText(errors.Join(startupErr, err)))
			return
		}
		key := "share.public_answered"
		if port.Kind == plugins.PortComfy {
			key = "share.comfy_answered"
		} else if port.Kind == PortGateway {
			key = "gateway.verified"
		} else if status >= 300 {
			key = "share.redirect_answered"
		}
		m.reportPublicLink(s, l, title, "success", i18n.F(key, status))
	})
}

func (m *Manager) reportPublicLink(s *Session, l *PublicLink, title, kind, message string) {
	l.Err = ""
	if kind == "error" {
		l.Err = message
	}
	m.logf(s, "%s", i18n.F("share.port_diagnostic", l.Remote, message))
	m.Notify(kind, title, message)
}

// StopPublicLink closes the public link of a port. Call it from the main
// thread.
func (m *Manager) StopPublicLink(s *Session, remote int) {
	l := s.Public[remote]
	if l == nil || l.Stopping {
		return
	}
	if l.cancel != nil {
		l.cancel()
	}
	s.mu.Lock()
	hasRuntime := s.rid != "" || s.shell != nil
	s.mu.Unlock()
	if !l.Live() || s.Ended() || !hasRuntime {
		delete(s.Public, remote)
		return
	}
	doneStop := make(chan struct{})
	l.stopDone = doneStop
	l.Stopping, l.Checking = true, false
	a, done, title := m.Account(s.Account), l.launchDone, s.Title()
	gen, _ := s.liveGeneration()
	m.logf(s, "%s", i18n.F("share.closing_port", remote))
	go func() {
		defer close(doneStop)
		ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
		defer cancel()
		err := waitLaunch(ctx, done)
		if a == nil {
			err = errors.New(i18n.T("share.account_missing"))
		} else if err == nil {
			var sh colab.Transport
			sh, err = m.shellOfGeneration(ctx, s, a, gen)
			if err == nil {
				err = stopShare(ctx, sh, remote)
			}
		}
		m.Post(func() {
			if s.Public[remote] != l {
				return
			}
			if err == nil {
				delete(s.Public, remote)
				m.finishDisabledGateway(s, remote)
				return
			}
			l.Stopping, l.Verified = false, false
			m.reportPublicLink(s, l, title, "error", i18n.F("share.close_unconfirmed", errText(err)))
		})
	}()
}

// StopAllPublicLinks closes every session's public links, and disconnects
// their domains, as when the setting is turned off. Call it from the main
// thread.
func (m *Manager) StopAllPublicLinks() {
	for _, s := range m.Sessions {
		for _, remote := range publicPorts(s) {
			m.StopPublicLink(s, remote)
		}
	}
	m.StopAllDomainLinks()
	for _, s := range m.Sessions {
		for source, g := range s.apis {
			g.disable = true
			if !s.linked(g.Remote) {
				_ = m.StopModelAPI(s, source)
			}
		}
	}
}

// publicPorts are the ports of the session that have a public link.
func publicPorts(s *Session) []int {
	var out []int
	for remote := range s.Public {
		out = append(out, remote)
	}
	sort.Ints(out)
	return out
}

// dropPublicLinks forgets a session's public links, on the main thread,
// and returns their ports, for the runtime to close.
func (s *Session) dropPublicLinks() []int {
	ports := publicPorts(s)
	for _, l := range s.Public {
		if l.cancel != nil {
			l.cancel()
		}
	}
	s.Public = nil
	return ports
}

// leftShares are the tunnels still running on a runtime, as after the app
// restarted, which nothing here shows any more.
func leftShares(st *agent.Status) []string {
	if st == nil {
		return nil
	}
	var ids []string
	for id, p := range st.Plugins {
		if (strings.HasPrefix(id, agent.SharePrefix) || strings.HasPrefix(id, agent.DomainPrefix) || strings.HasPrefix(id, agent.GatewayPrefix)) && p.Running {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
