package core

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/i18n"
)

// StopPlugin only returns transport errors. A successful command can still
// report that the process was left running. Never forward its output.
type confirmedStop struct{ colab.Transport }

func (sh confirmedStop) Run(ctx context.Context, cmd string) (string, int, error) {
	out, code, err := sh.Transport.Run(ctx, cmd)
	out = strings.TrimSpace(out)
	if err != nil || code != 0 || strings.Contains(out, "left running") || out[strings.LastIndexByte(out, '\n')+1:] != "stopped" {
		return "", code, errors.New(i18n.T("gateway.stale"))
	}
	return "stopped", 0, nil
}

// A generation may still have pending launch or stop commands. Wait for
// them before closing tunnels, and keep listeners bound if any stop fails.
type sharingCleanup struct {
	wait            []<-chan struct{}
	shares, sources []int
	domains         []string
}

func (s *Session) dropSharing() sharingCleanup {
	var c sharingCleanup
	for _, l := range s.Public {
		c.wait = append(c.wait, l.launchDone, l.stopDone)
	}
	for _, l := range s.Domains {
		c.wait = append(c.wait, l.launchDone, l.stopDone)
	}
	c.shares, c.domains = s.dropPublicLinks(), s.dropDomainLinks()
	for source, g := range s.apis {
		if g.cancel != nil {
			g.cancel()
		}
		g.Key = ""
		if g.active() {
			c.sources = append(c.sources, source)
			c.wait = append(c.wait, g.done, g.stopDone)
		}
	}
	s.apis = nil
	return c
}

func (c sharingCleanup) needed() bool { return len(c.shares)+len(c.domains)+len(c.sources) > 0 }

func (c sharingCleanup) stop(ctx context.Context, sh colab.Transport) bool {
	for _, done := range c.wait {
		if waitLaunch(ctx, done) != nil {
			return false
		}
	}
	ok := true
	for _, remote := range c.shares {
		if stopShare(ctx, sh, remote) != nil {
			ok = false
		}
	}
	for _, config := range c.domains {
		if stopDomain(ctx, sh, config) != nil {
			ok = false
		}
	}
	if !ok {
		return false
	}
	for _, source := range c.sources {
		if stopAPIGateway(ctx, sh, source) != nil {
			ok = false
		}
	}
	return ok
}

var domainConfigID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func cleanupRestoredSharing(ctx context.Context, sh colab.Transport, st *agent.Status) bool {
	if st == nil {
		return false
	}
	var c sharingCleanup
	for _, id := range leftShares(st) {
		switch {
		case strings.HasPrefix(id, agent.DomainPrefix):
			config := strings.TrimPrefix(id, agent.DomainPrefix)
			if !domainConfigID.MatchString(config) {
				return false
			}
			c.domains = append(c.domains, config)
		default:
			prefix := agent.SharePrefix
			if strings.HasPrefix(id, agent.GatewayPrefix) {
				prefix = agent.GatewayPrefix
			}
			n, err := strconv.Atoi(strings.TrimPrefix(id, prefix))
			if err != nil || n < 1 || n > 65535 || prefix+strconv.Itoa(n) != id {
				return false
			}
			if prefix == agent.SharePrefix {
				c.shares = append(c.shares, n)
			} else {
				c.sources = append(c.sources, n)
			}
		}
	}
	return c.stop(ctx, sh)
}

func (s *Session) blockSharing() {
	s.sharingBlocked = true
	s.Err = strings.TrimSpace(s.Err + " " + i18n.T("gateway.stale"))
}
