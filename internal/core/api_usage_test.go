package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/plugins"
)

func TestAPIUsageControl(t *testing.T) {
	const source = 8111
	m, s, posted := gatewaySession(t, plugins.Port{Kind: plugins.PortAPI, Remote: source})
	g := startGateway(t, m, s, posted)
	primary := g.Key
	old := manageGateway
	t.Cleanup(func() { manageGateway = old })
	var secondary string
	manageGateway = func(_ context.Context, _ colab.Transport, port, remote int, master string, c agent.GatewayChange) ([]agent.GatewayUsage, error) {
		if port != source || remote != testGatewayPort || master != primary {
			t.Error("incorrect gateway identity")
		}
		switch c.Op {
		case "add":
			if c.ID != 1 || c.Limit != 10 || c.Concurrent != 2 || len(c.Key) != 43 || c.Key == master {
				t.Error("bad secondary key")
			}
			secondary = c.Key
			return nil, errors.New(master + secondary)
		case "revoke":
			if c.ID != 1 {
				t.Error("wrong revoke target")
			}
			return []agent.GatewayUsage{{Limit: 4}}, nil
		case "set":
			if c.ID != 0 || c.Limit != 4 || c.Concurrent != 0 {
				t.Error("wrong primary limit")
			}
		case "list":
		default:
			t.Error("unknown operation")
		}
		return []agent.GatewayUsage{{Limit: c.Limit}, {ID: 1, Limit: 10, Concurrent: 2}}, nil
	}
	if m.AddAPIKey(s, source, -1, 1) == nil || m.AddAPIKey(s, source, 1, 33) == nil || m.RevokeAPIKey(s, source, 0) == nil || m.SetAPIKeyLimits(s, source, 3, 2, 1) == nil {
		t.Fatal("invalid change accepted")
	}
	wait := func(err error) {
		t.Helper()
		if err != nil || !g.UsageBusy || m.RefreshAPIUsage(s, source) == nil {
			t.Fatal("control serialization", err)
		}
		runUntil(t, posted, func() bool { return !g.UsageBusy })
	}
	wait(m.AddAPIKey(s, source, 10, 2))
	if g.APIKey(1) != "" || g.UsageError == "" || strings.Contains(g.UsageError, primary) || strings.Contains(g.UsageError, secondary) || g.Err != "" {
		t.Fatal("uncertain add exposed a key or broke publication")
	}
	wait(m.RefreshAPIUsage(s, source))
	if g.APIKey(1) != secondary || g.UsageError != "" {
		t.Fatal("lost acknowledgement not recovered")
	}
	wait(m.SetAPIKeyLimits(s, source, 0, 4, 0))
	if g.Usage[0].Limit != 4 || g.APIKey(0) != primary {
		t.Fatal("primary credential changed")
	}
	for _, value := range []any{g, m.Settings, s} {
		data, err := json.Marshal(value)
		if err != nil || strings.Contains(string(data), primary) || strings.Contains(string(data), secondary) {
			t.Fatal("credential persisted or marshal failed", err)
		}
	}
	wait(m.RevokeAPIKey(s, source, 1))
	if len(g.Usage) != 1 || g.APIKey(1) != "" || len(g.keys) != 0 {
		t.Fatal("revoked secret retained")
	}
}

func TestAPIUsageStaleReply(t *testing.T) {
	m, s, posted := gatewaySession(t, plugins.Port{Kind: plugins.PortWeb, Remote: 8100})
	g := startGateway(t, m, s, posted)
	old := manageGateway
	t.Cleanup(func() { manageGateway = old })
	manageGateway = func(context.Context, colab.Transport, int, int, string, agent.GatewayChange) ([]agent.GatewayUsage, error) {
		return []agent.GatewayUsage{{Requests: 77}}, nil
	}
	if err := m.RefreshAPIUsage(s, 8100); err != nil {
		t.Fatal(err)
	}
	callback := <-posted
	s.mu.Lock()
	s.gen++
	s.mu.Unlock()
	callback()
	if g.Usage[0].Requests != 0 || !g.UsageBusy {
		t.Fatal("stale result applied")
	}
}
