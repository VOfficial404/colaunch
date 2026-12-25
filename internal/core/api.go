package core

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

const PortGateway plugins.PortKind = "gateway"
const gatewayHealth = "/__colaunch/health"

// ModelAPI owns one runtime loopback listener. Only the listener can be
// published, and only by a separate request after startup succeeds.
type ModelAPI struct {
	Source             plugins.Port
	Remote             int
	Key                string               `json:"-"`
	Usage              []agent.GatewayUsage `json:"-"`
	UsageBusy          bool                 `json:"-"`
	UsageError         string               `json:"-"`
	keys               map[int]string
	lastKey            int
	Starting, Stopping bool
	Err                string

	cancel    context.CancelFunc
	done      <-chan struct{} // current launch or private control operation
	stopDone  <-chan struct{}
	uncertain bool // failed cleanup still reserves the source
	disable   bool // close after both kinds of tunnel have stopped
}

func (s *Session) ModelAPI(source int) *ModelAPI { return s.apis[source] }

func (g *ModelAPI) active() bool {
	return g != nil && (g.Starting || g.Stopping || g.Remote != 0 || g.uncertain)
}

func (s *Session) gatewayAt(remote int) *ModelAPI {
	for _, g := range s.apis {
		if remote > 0 && g.Remote == remote {
			return g
		}
	}
	return nil
}

// GatewayPort resolves a ready listener independently of its local forwards.
func (s *Session) GatewayPort(remote int) (plugins.Port, bool) {
	g := s.gatewayAt(remote)
	if g == nil || g.Key == "" || g.Starting || g.Stopping || g.uncertain || g.Err != "" {
		return plugins.Port{}, false
	}
	return plugins.Port{Name: g.Source.Name, Remote: remote, Kind: PortGateway, Path: gatewayHealth}, true
}

func (s *Session) linked(port int) bool {
	return s.Public[port].Live() || s.Domains[port].Live()
}

// SourceKey resolves credentials from the deployed port, never from the
// caller's choice of a field or from another service on the same runtime.
func (s *Session) SourceKey(remote int) string {
	p, ok := s.declaredPort(remote)
	if !ok || (p.Kind != plugins.PortOpenAI && p.Kind != plugins.PortAPI) {
		return ""
	}
	if s.Plugin == "llama" && remote == plugins.LlamaPort && p.Kind == plugins.PortOpenAI && s.Result != nil {
		return s.Result.APIKey
	}
	if p.BearerField != "" {
		return s.Values[p.BearerField]
	}
	return ""
}

var openAPIGateway = agent.OpenAPIGateway
var stopAPIGateway = agent.StopAPIGateway

// StartModelAPI creates a fresh credential in memory. Never surface transport
// output from a gateway operation, even on a failed upload or a bad reply.
func (m *Manager) StartModelAPI(s *Session, source int) error {
	if err := m.allowSharing(s); err != nil {
		return err
	}
	p, ok := s.declaredPort(source)
	if !ok || !p.Kind.HTTP() {
		return errors.New(i18n.T("gateway.source"))
	}
	if s.linked(source) {
		return errors.New(i18n.T("gateway.close_links"))
	}
	old := s.ModelAPI(source)
	// A failed launch has no listener to show. Retrying must first
	// confirm that the previous process is gone.
	recoverLaunch := old != nil && old.uncertain && !old.Stopping && old.Remote == 0
	if recoverLaunch {
		select {
		case <-old.done:
		default:
			return errors.New(i18n.T("gateway.stop_first"))
		}
	}
	if old.active() && !recoverLaunch {
		if old.Stopping || old.uncertain || old.disable {
			return errors.New(i18n.T("gateway.stop_first"))
		}
		return nil
	}
	a := m.Account(s.Account)
	if a == nil {
		return errors.New(i18n.T("share.account_missing"))
	}
	gen, live := s.liveGeneration()
	if !live {
		return errReplaced
	}
	upstream := s.SourceKey(source)
	if p.BearerField != "" && upstream == "" {
		return errors.New(i18n.T("gateway.missing_key"))
	}
	basePath := ""
	if p.Kind == plugins.PortAPI {
		basePath = p.Path
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return errors.New(i18n.T("gateway.start_failed"))
	}
	key := base64.RawURLEncoding.EncodeToString(secret[:])
	ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
	done := make(chan struct{})
	g := &ModelAPI{Source: p, Starting: true, cancel: cancel, done: done}
	if s.apis == nil {
		s.apis = make(map[int]*ModelAPI)
	}
	s.apis[source] = g
	go func() {
		defer close(done)
		defer cancel()
		sh, err := m.shellOfGeneration(ctx, s, a, gen)
		remote, uncertain := 0, recoverLaunch
		if err == nil && recoverLaunch {
			err = stopAPIGateway(ctx, sh, source)
			uncertain = err != nil
		}
		if err == nil && ctx.Err() == nil {
			remote, err = openAPIGateway(ctx, sh, source, string(p.Kind), key, upstream, basePath)
			if err != nil || ctx.Err() != nil || remote < 1 || remote > 65535 || remote == source {
				cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
				uncertain = stopAPIGateway(cleanup, sh, source) != nil
				stop()
				remote = 0
			}
		}
		m.Post(func() {
			if s.apis[source] != g || g.Stopping || !s.currentGeneration(gen) {
				return
			}
			g.Starting, g.uncertain = false, uncertain
			if remote == 0 {
				g.Err = i18n.T("gateway.start_failed")
				if uncertain {
					g.Err += " " + i18n.T("gateway.stop_failed")
				}
				m.Notify("error", s.Title(), g.Err)
				return
			}
			g.Remote, g.Key = remote, key
			g.Usage = []agent.GatewayUsage{{ID: 0}}
			_, declared := s.declaredPort(remote)
			if declared || s.linked(remote) || !m.Settings.Risky.PublicLinks || s.Phase != PhaseRunning {
				g.Key = ""
				_ = m.StopModelAPI(s, source)
			}
		})
	}()
	return nil
}

// StopModelAPI reserves the source through cancellation and any failed stop.
func (m *Manager) StopModelAPI(s *Session, source int) error {
	g := s.ModelAPI(source)
	if g == nil || g.Stopping {
		return nil
	}
	if g.Remote != 0 && s.linked(g.Remote) {
		return errors.New(i18n.T("gateway.close_links"))
	}
	if !g.active() {
		delete(s.apis, source)
		return nil
	}
	if g.cancel != nil {
		g.cancel()
	}
	gen, _ := s.liveGeneration()
	a, launch := m.Account(s.Account), g.done
	done := make(chan struct{})
	g.Starting, g.Stopping, g.stopDone = false, true, done
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
		defer cancel()
		err := waitLaunch(ctx, launch)
		if err == nil && a != nil {
			sh, e := m.shellOfGeneration(ctx, s, a, gen)
			err = e
			if err == nil {
				err = stopAPIGateway(ctx, sh, source)
			}
		}
		m.Post(func() {
			if s.apis[source] != g || !s.currentGeneration(gen) {
				return
			}
			if err != nil || a == nil {
				g.Stopping, g.uncertain, g.Err = false, true, i18n.T("gateway.stop_failed")
				m.Notify("error", s.Title(), g.Err)
				return
			}
			g.Key, g.keys, g.Usage = "", nil, nil
			delete(s.apis, source)
		})
	}()
	return nil
}

func waitLaunch(ctx context.Context, done <-chan struct{}) error {
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) finishDisabledGateway(s *Session, remote int) {
	for source, g := range s.apis {
		if g.disable && g.Remote == remote && !s.linked(remote) {
			_ = m.StopModelAPI(s, source)
		}
	}
}
