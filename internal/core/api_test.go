package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/plugins"
)

const testGatewayPort = 45123

func gatewaySession(t *testing.T, p plugins.Port) (*Manager, *Session, chan func()) {
	t.Helper()
	m := managerWith(t, nil)
	posted := postChan(m)
	m.Settings.Risky.PublicLinks = true
	s := runningSession(m, "test", p)
	s.shell = &shareTestTransport{}
	s.Result.Ports = []plugins.Port{p}
	s.Forwards = nil
	open, stop := openAPIGateway, stopAPIGateway
	t.Cleanup(func() { openAPIGateway, stopAPIGateway = open, stop })
	openAPIGateway = func(context.Context, colab.Transport, int, string, string, string, string) (int, error) {
		return testGatewayPort, nil
	}
	stopAPIGateway = func(context.Context, colab.Transport, int) error { return nil }
	return m, s, posted
}

func startGateway(t *testing.T, m *Manager, s *Session, posted chan func()) *ModelAPI {
	t.Helper()
	source := s.Result.Ports[0].Remote
	if err := m.StartModelAPI(s, source); err != nil {
		t.Fatal(err)
	}
	g := s.ModelAPI(source)
	if g == nil || !g.Starting {
		t.Fatal("missing pending gateway")
	}
	if _, ok := s.GatewayPort(testGatewayPort); ok {
		t.Fatal("published before ready")
	}
	runUntil(t, posted, func() bool { return !g.Starting })
	return g
}

func TestModelAPIGates(t *testing.T) {
	m, s, _ := gatewaySession(t, plugins.Port{Kind: plugins.PortAPI, Remote: 8000})
	m.Settings.Risky.PublicLinks = false
	if !errors.Is(m.StartModelAPI(s, 8000), ErrPublicLinksOff) {
		t.Fatal("gateway without opt-in")
	}
	m.Settings.Risky.PublicLinks = true
	s.Phase = PhaseDeploying
	if m.StartModelAPI(s, 8000) == nil {
		t.Fatal("gateway while deploying")
	}
	s.Phase = PhaseRunning
	s.Forwards = []*ForwardState{{Extra: true, Port: plugins.Port{Kind: plugins.PortWeb, Remote: 9000}}, {Port: plugins.Port{Kind: plugins.PortTCP, Remote: 22}}, {Port: plugins.Port{Kind: PortGateway, Remote: 10000}}}
	for _, port := range []int{22, 9000, 10000, 4567} {
		if m.StartModelAPI(s, port) == nil || m.StartPublicLink(s, port) == nil {
			t.Fatal("unsupported source", port)
		}
	}
	if m.StartPublicLink(s, 8000) == nil || errors.Is(m.StartDomainLink(s, 8000, "missing"), ErrNoDomain) {
		t.Fatal("raw native API allowed")
	}
	s.Result.Ports[0].Kind = plugins.PortWeb
	s.Public = map[int]*PublicLink{8000: {Starting: true}}
	if m.StartModelAPI(s, 8000) == nil {
		t.Fatal("raw share pending")
	}
	s.Public = nil
	s.Domains = map[int]*DomainLink{8000: {Stopping: true}}
	if m.StartModelAPI(s, 8000) == nil {
		t.Fatal("raw domain closing")
	}
}

func TestModelAPICredentials(t *testing.T) {
	for _, tc := range []struct {
		plugin string
		kind   plugins.PortKind
		port   int
		want   string
	}{
		{"llama", plugins.PortOpenAI, plugins.LlamaPort, "private-upstream"},
		{"custom", plugins.PortOpenAI, plugins.LlamaPort, ""},
		{"llama", plugins.PortOpenAI, 8888, ""},
		{"custom", plugins.PortAPI, 8000, ""},
		{"custom", plugins.PortWeb, 7860, ""},
		{"custom", plugins.PortComfy, 8188, ""},
	} {
		t.Run(tc.plugin+string(tc.kind), func(t *testing.T) {
			p := plugins.Port{Kind: tc.kind, Remote: tc.port, Path: "/private?secret"}
			m, s, posted := gatewaySession(t, p)
			s.Plugin = tc.plugin
			s.Result.APIKey = "private-upstream"
			var previous string
			openAPIGateway = func(_ context.Context, _ colab.Transport, source int, kind, key, upstream, _ string) (int, error) {
				b, err := base64.RawURLEncoding.DecodeString(key)
				if source != tc.port || kind != string(tc.kind) || upstream != tc.want || err != nil || len(b) < 32 || key == previous {
					t.Error("wrong credential handoff")
				}
				previous = key
				return testGatewayPort, nil
			}
			for range 2 {
				g := startGateway(t, m, s, posted)
				gateway, ok := s.GatewayPort(testGatewayPort)
				if !ok || gateway.Kind != PortGateway || !Shareable(gateway.Kind) || gateway.Path != "/__colaunch/health" || gateway.Remote != g.Remote || g.Source.Remote != tc.port || g.Key == "" || g.Key != previous || s.Exposed() {
					t.Fatal("wrong listener or automatic publication")
				}
				if _, ok := s.GatewayPort(tc.port); ok || m.StartPublicLink(s, tc.port) == nil || errors.Is(m.StartDomainLink(s, tc.port, "missing"), ErrNoDomain) {
					t.Fatal("raw bypass")
				}
				data, err := json.Marshal(g)
				if err != nil || strings.Contains(string(data), previous) {
					t.Fatal("serialized credential")
				}
				if err := m.StopModelAPI(s, tc.port); err != nil {
					t.Fatal(err)
				}
				if _, ok := s.GatewayPort(testGatewayPort); ok {
					t.Fatal("stopping listener still eligible")
				}
				runUntil(t, posted, func() bool { return s.ModelAPI(tc.port) == nil })
				if g.Key != "" {
					t.Fatal("credential retained")
				}
			}
		})
	}
}

func TestModelAPIErrorsAndCancel(t *testing.T) {
	m, s, posted := gatewaySession(t, llamaPort)
	s.Result.APIKey = "private-upstream"
	var leaked, notification string
	m.Notify = func(_, _, msg string) { notification = msg }
	openAPIGateway = func(_ context.Context, _ colab.Transport, _ int, _, key, upstream, _ string) (int, error) {
		leaked = key
		return 0, errors.New(key + upstream)
	}
	stopAPIGateway = func(context.Context, colab.Transport, int) error { return errors.New(leaked) }
	g := startGateway(t, m, s, posted)
	if g.Err == "" || g.Key != "" || strings.Contains(g.Err+notification, leaked) || strings.Contains(g.Err+notification, s.Result.APIKey) || m.StartPublicLink(s, plugins.LlamaPort) == nil {
		t.Fatal("unsafe failed launch")
	}
	stopAPIGateway = func(context.Context, colab.Transport, int) error { return nil }
	if err := m.StopModelAPI(s, plugins.LlamaPort); err != nil {
		t.Fatal(err)
	}
	runUntil(t, posted, func() bool { return s.ModelAPI(plugins.LlamaPort) == nil })
	entered := make(chan struct{})
	openAPIGateway = func(ctx context.Context, _ colab.Transport, _ int, _, _, _, _ string) (int, error) {
		close(entered)
		<-ctx.Done()
		return testGatewayPort, nil
	}
	if err := m.StartModelAPI(s, plugins.LlamaPort); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("launch never started")
	}
	m.Settings.Risky.PublicLinks = false
	m.StopAllPublicLinks()
	runUntil(t, posted, func() bool { return s.ModelAPI(plugins.LlamaPort) == nil })
	if _, ok := s.GatewayPort(testGatewayPort); ok {
		t.Fatal("late launch revived")
	}
}

func TestGatewayPublicationAndDisable(t *testing.T) {
	h := hookDomains(t)
	m, s, posted := gatewaySession(t, llamaPort)
	g := startGateway(t, m, s, posted)
	d := m.SaveDomain(DomainConfig{Mode: DomainAPI, ZoneName: "example.com", Subdomain: "ai", ZoneID: "z", AccountID: "a", APIToken: "private"})
	if err := m.StartDomainLink(s, g.Remote, d.ID); err != nil {
		t.Fatal(err)
	}
	runUntil(t, posted, func() bool { return !s.DomainLink(g.Remote).Starting })
	if len(h.published) != 1 || h.published[0] != testGatewayPort || m.StopModelAPI(s, plugins.LlamaPort) == nil {
		t.Fatal("domain did not reserve listener")
	}
	oldOpen, oldStop, oldClient := openShare, stopShare, publicShareHTTP
	t.Cleanup(func() { openShare, stopShare, publicShareHTTP = oldOpen, oldStop, oldClient })
	openShare = func(_ context.Context, _ colab.Transport, port int) (string, error) {
		if port != testGatewayPort {
			t.Error("public tunnel targets source")
		}
		return testShareURL, nil
	}
	publicShareHTTP = localShareHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/__colaunch/health" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" {
			t.Error("probe sent credentials or wrong path")
		}
		w.Header().Set("X-Colaunch-Gateway", "1")
		w.Header().Set("WWW-Authenticate", `Bearer realm="gateway"`)
		w.WriteHeader(401)
	})
	var quick, domain atomic.Bool
	stopShare = func(context.Context, colab.Transport, int) error { quick.Store(true); return nil }
	stopDomain = func(context.Context, colab.Transport, string) error { return errors.New("stop failed") }
	stopAPIGateway = func(context.Context, colab.Transport, int) error {
		if !quick.Load() || !domain.Load() {
			t.Error("freed a published listener")
		}
		return errors.New(g.Key)
	}
	if err := m.StartPublicLink(s, g.Remote); err != nil {
		t.Fatal(err)
	}
	runUntil(t, posted, func() bool { return s.PublicLink(g.Remote).Verified })
	m.Settings.Risky.PublicLinks = false
	m.StopAllPublicLinks()
	runUntil(t, posted, func() bool { return s.PublicLink(g.Remote) == nil && !s.DomainLink(g.Remote).Stopping })
	if s.DomainLink(g.Remote).Err == "" || m.StopModelAPI(s, plugins.LlamaPort) == nil {
		t.Fatal("forgot a failed domain close")
	}
	stopDomain = func(context.Context, colab.Transport, string) error { domain.Store(true); return nil }
	m.StopDomainLink(s, g.Remote)
	runUntil(t, posted, func() bool { return g.Err != "" })
	if strings.Contains(g.Err, g.Key) || s.ModelAPI(plugins.LlamaPort) != g || g.Stopping {
		t.Fatal("failed stop lost or leaked key")
	}
	stopAPIGateway = func(context.Context, colab.Transport, int) error { return nil }
	if err := m.StopModelAPI(s, plugins.LlamaPort); err != nil {
		t.Fatal(err)
	}
	runUntil(t, posted, func() bool { return s.ModelAPI(plugins.LlamaPort) == nil })
}

func TestGatewayDomainTokenAndMove(t *testing.T) {
	h := hookDomains(t)
	m, s, posted := gatewaySession(t, plugins.Port{Remote: 8000, Kind: plugins.PortAPI})
	g := startGateway(t, m, s, posted)
	d := m.SaveDomain(DomainConfig{Mode: DomainToken, Hostname: "ai.example.com", TunnelToken: "bad-token"})
	open := openDomain
	openDomain = func(_ context.Context, _ colab.Transport, _, token string) error {
		return errors.New("rejected " + token)
	}
	if err := m.StartDomainLink(s, g.Remote, d.ID); err != nil {
		t.Fatal(err)
	}
	runUntil(t, posted, func() bool { return !s.DomainLink(g.Remote).Starting })
	l := s.DomainLink(g.Remote)
	if l.Live() || l.Err == "" || strings.Contains(l.Err, d.TunnelToken) || len(h.stopped) != 1 {
		t.Fatal("bad token left an active tunnel or leaked credentials")
	}
	openDomain = open
	d.TunnelToken = "replacement"
	m.SaveDomain(d)
	if err := m.StartDomainLink(s, g.Remote, d.ID); err != nil {
		t.Fatal(err)
	}
	runUntil(t, posted, func() bool { return !s.DomainLink(g.Remote).Starting })
	if l := s.DomainLink(g.Remote); l.Protected || l.URL == "" || len(h.published) != 0 {
		t.Fatal("manual tunnel incorrectly configured or marked protected")
	}
	other := runningSession(m, "other", plugins.Port{Remote: 7777, Kind: plugins.PortWeb})
	m.StopDomainLink(s, g.Remote)
	if err := m.StartDomainLink(other, 7777, d.ID); err != nil {
		t.Fatal(err)
	}
	if other.DomainLink(7777) != nil || m.StopModelAPI(s, 8000) == nil {
		t.Fatal("move released the old listener too soon")
	}
	runUntil(t, posted, func() bool { return other.DomainLink(7777) != nil && !other.DomainLink(7777).Starting })
	if len(h.stopped) != 2 || len(h.opened) != 2 || s.DomainLink(g.Remote) != nil {
		t.Fatal("move did not wait for the old tunnel")
	}
}

func TestGatewayDropRejectsLateCallback(t *testing.T) {
	m, s, posted := gatewaySession(t, llamaPort)
	if err := m.StartModelAPI(s, plugins.LlamaPort); err != nil {
		t.Fatal(err)
	}
	g := s.ModelAPI(plugins.LlamaPort)
	select {
	case <-g.done:
	case <-time.After(5 * time.Second):
		t.Fatal("launch timed out")
	}
	cleanup := s.dropSharing()
	if !cleanup.needed() || !cleanup.stop(context.Background(), s.shell) {
		t.Fatal("dropped gateway omitted from cleanup")
	}
	for len(posted) > 0 {
		(<-posted)()
	}
	if g.Key != "" || s.ModelAPI(plugins.LlamaPort) != nil {
		t.Fatal("stale startup published a key")
	}
}

func TestGatewayProbeRejectsImpostors(t *testing.T) {
	for _, tc := range []struct {
		status            int
		marker, challenge string
	}{{200, "1", "Bearer"}, {302, "1", "Bearer"}, {401, "", "Bearer"}, {401, "1", ""}, {401, "1", "BearerBad"}, {401, "0", "Bearer"}} {
		client := localShareHTTP(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Colaunch-Gateway", tc.marker)
			w.Header().Set("WWW-Authenticate", tc.challenge)
			w.WriteHeader(tc.status)
		})
		if _, err := probePublicShare(context.Background(), client, testShareURL, gatewayHealth, PortGateway); err == nil {
			t.Error("accepted", tc)
		}
	}
}

func TestGatewayRestoredCleanup(t *testing.T) {
	var st agent.Status
	if err := json.Unmarshal([]byte(`{"plugins":{"gw-8765":{"running":true},"share-45123":{"running":true},"domain-one":{"running":true},"llama":{"running":true}}}`), &st); err != nil {
		t.Fatal(err)
	}
	var commands []string
	fail := true
	sh := &shareTestTransport{run: func(cmd string) (string, int, error) {
		commands = append(commands, cmd)
		if fail && strings.Contains(cmd, "domain-one") {
			return "left running", 0, nil
		}
		return "stopped", 0, nil
	}}
	if cleanupRestoredSharing(context.Background(), sh, &st) || len(commands) != 2 {
		t.Fatal("unsafe cleanup", commands)
	}
	fail = false
	commands = nil
	if !cleanupRestoredSharing(context.Background(), sh, &st) || len(commands) != 3 || !strings.HasSuffix(commands[2], "gw-8765") {
		t.Fatal("wrong cleanup order", commands)
	}
}
