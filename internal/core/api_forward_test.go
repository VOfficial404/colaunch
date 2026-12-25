package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"colaunch/internal/colab"
	"colaunch/internal/plugins"
)

func TestHTTPPortsWaitForVerifiedBackend(t *testing.T) {
	for _, kind := range []plugins.PortKind{plugins.PortOpenAI, plugins.PortAPI, plugins.PortWeb} {
		t.Run(string(kind), func(t *testing.T) {
			m := New(t.TempDir(), mapSecrets{})
			defer m.Close()
			noControlTransport(t, m)
			wait := forwardPosts(t, m)
			p := plugins.Port{Kind: kind, Remote: 8010, Path: "/api"}
			probePath := "/api"
			if kind == plugins.PortOpenAI {
				p.Path, probePath = "/", "/v1/models"
			}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != probePath || req.Header.Get("Authorization") != "" {
					t.Error("probe sent to the wrong path or with credentials")
				}
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer backend.Close()
			relay := localRelay(t, map[int]*httptest.Server{8010: backend})
			m.openKernel = func(_ context.Context, _ *colab.Connection, _ *http.Client, ports ...int) (kernelRelay, error) {
				if !slices.Equal(ports, []int{8010}) {
					t.Errorf("unexpected relay scope: %v", ports)
				}
				return relay, nil
			}
			ports := []plugins.Port{p}
			s := &Session{rid: "test-runtime", conn: &colab.Connection{Token: "test"}, Phase: PhaseRunning, announceHTTP: primaryHTTP(ports)}
			m.Sessions = []*Session{s}
			var notices []string
			m.Notify = func(level, _, text string) {
				if level == "success" {
					notices = append(notices, text)
				}
			}
			m.forwardAll(s, acct("test@example.org"), 0, ports, nil)
			wait(func() bool { return len(s.Forwards) == 1 })
			f := s.Forwards[0]
			if f.ListeningAddress() == "" || f.Address() != "" || f.URL() != "" || s.OpenAI() != "" || len(notices) != 0 {
				t.Fatal("a listener alone was treated as a verified API")
			}
			wait(func() bool { return !f.Checking })
			want := p.APIBase("http://" + f.ListeningAddress())
			if !f.Verified || f.Address() == "" || !slices.Equal(notices, []string{want}) || (kind == plugins.PortOpenAI && s.OpenAI() != want) {
				t.Fatalf("unexpected verified state: %v, notices %v", f.CheckErr, notices)
			}
			m.RetryForward(s, f)
			wait(func() bool { return !f.Checking })
			relay.Close()
			if f.Address() != "" || f.URL() != "" || s.OpenAI() != "" || len(notices) != 1 {
				t.Fatal("stale API advertised or duplicate notification")
			}
		})
	}
}

func TestNativeAPIPortScopedCredentials(t *testing.T) {
	p := plugins.Port{Kind: plugins.PortAPI, Remote: 8000, Path: "/embed", BearerField: "source_key"}
	m, s, posted := gatewaySession(t, p)
	s.Plugin = "custom"
	s.Result.Ports = append(s.Result.Ports, plugins.Port{Remote: 8020, Kind: plugins.PortOpenAI})
	if err := m.StartModelAPI(s, p.Remote); err == nil || s.ModelAPI(p.Remote) != nil {
		t.Fatal("gateway accepted a missing upstream credential")
	}
	s.Values = map[string]string{"source_key": "mock-upstream"}
	if s.SourceKey(8020) != "" || s.SourceKey(9000) != "" || s.SourceKey(p.Remote) != s.Values["source_key"] {
		t.Fatal("upstream credential crosses port boundaries")
	}
	openAPIGateway = func(_ context.Context, _ colab.Transport, source int, kind, key, upstream, base string) (int, error) {
		if source != 8000 || kind != "api" || key == upstream || upstream != "mock-upstream" || base != "/embed" {
			t.Error("gateway did not receive the scoped credential and path")
		}
		return testGatewayPort, nil
	}
	g := startGateway(t, m, s, posted)
	if g.Key == "" || g.Key == s.Values["source_key"] {
		t.Fatal("no independent gateway credential")
	}
}
