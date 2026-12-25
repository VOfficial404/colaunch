package core

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/i18n"
)

var manageGateway = agent.ManageGateway

// APIKey returns a credential only for an acknowledged, live key.
func (g *ModelAPI) APIKey(id int) string {
	if g.Key == "" || g.Stopping || g.disable || g.uncertain {
		return ""
	}
	if id == 0 {
		return g.Key
	}
	for _, row := range g.Usage {
		if row.ID == id {
			return g.keys[id]
		}
	}
	return ""
}

func (m *Manager) RefreshAPIUsage(s *Session, source int) error {
	return m.updateAPIUsage(s, source, agent.GatewayChange{Op: "list"})
}

func (m *Manager) AddAPIKey(s *Session, source, limit, concurrent int) error {
	return m.updateAPIUsage(s, source, agent.GatewayChange{Op: "add", Limit: limit, Concurrent: concurrent})
}

func (m *Manager) SetAPIKeyLimits(s *Session, source, id, limit, concurrent int) error {
	return m.updateAPIUsage(s, source, agent.GatewayChange{Op: "set", ID: id, Limit: limit, Concurrent: concurrent})
}

func (m *Manager) RevokeAPIKey(s *Session, source, id int) error {
	return m.updateAPIUsage(s, source, agent.GatewayChange{Op: "revoke", ID: id})
}

func (m *Manager) updateAPIUsage(s *Session, source int, change agent.GatewayChange) error {
	if err := m.allowSharing(s); err != nil {
		return err
	}
	g := s.ModelAPI(source)
	if g == nil || g.APIKey(0) == "" || g.Remote == 0 || g.Starting || g.Err != "" || g.UsageBusy {
		return errors.New(i18n.T("usage.unavailable"))
	}
	a := m.Account(s.Account)
	if a == nil {
		return errors.New(i18n.T("share.account_missing"))
	}
	gen, live := s.liveGeneration()
	if !live {
		return errReplaced
	}
	if change.Op == "add" {
		var secret [32]byte
		rand.Read(secret[:])
		change.Key = base64.RawURLEncoding.EncodeToString(secret[:])
		change.ID = g.lastKey + 1
	}
	if !change.Valid() || (change.Op != "add" && g.APIKey(change.ID) == "") {
		return errors.New(i18n.T("usage.invalid"))
	}
	if change.Op == "add" {
		// Keep the secret until a snapshot resolves a lost acknowledgement.
		if g.keys == nil {
			g.keys = make(map[int]string)
		}
		g.lastKey = change.ID
		g.keys[change.ID] = change.Key
	}
	g.UsageBusy, g.UsageError = true, ""
	remote, master := g.Remote, g.Key
	// Stop and session cleanup cancel and wait for the current private upload.
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
	done := make(chan struct{})
	g.cancel, g.done = cancel, done
	go func() {
		defer close(done)
		defer cancel()
		sh, err := m.shellOfGeneration(ctx, s, a, gen)
		var rows []agent.GatewayUsage
		if err == nil {
			rows, err = manageGateway(ctx, sh, source, remote, master, change)
		}
		m.Post(func() {
			if !s.currentGeneration(gen) || s.ModelAPI(source) != g || g.Stopping || g.disable || g.Key != master {
				return
			}
			g.UsageBusy = false
			if err != nil {
				g.UsageError = i18n.T("usage.failed")
				return
			}
			keys := make(map[int]string)
			for _, r := range rows {
				if r.ID != 0 {
					keys[r.ID] = g.keys[r.ID]
				}
			}
			g.keys, g.Usage = keys, rows
		})
	}()
	return nil
}
