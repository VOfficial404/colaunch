package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"colaunch/internal/core"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

func TestModelAPISettings(t *testing.T) {
	i18n.SetLang("en")
	a := newTestApp(t)
	a.page = pagePorts
	s := a.m.Session("a1")
	s.Result.Ports = []plugins.Port{s.Forwards[0].Port}
	s.Public, s.Domains, s.Forwards = nil, nil, nil
	a.m.Settings.Risky.PublicLinks = false
	tt := ui.NewTester(a.view, 390, 2400)
	tt.Frame()
	click(t, tt, i18n.T("modelui.title"))
	if tt.HasText(i18n.T("modelui.start")) || strings.Contains(strings.Join(tt.Texts(), " "), s.Result.APIKey) {
		t.Fatal("risk setting bypassed or source key exposed")
	}
	click(t, tt, i18n.T("freeweb.enable"))
	if a.page != pageSettings || a.m.Settings.Risky.PublicLinks {
		t.Fatal("settings shortcut must leave the switch off")
	}
}

func TestModelAPISwitchFromDirect(t *testing.T) {
	i18n.SetLang("en")
	a := newTestApp(t)
	a.m.Post = func(func()) {}
	a.page = pageRuntimes
	s := a.m.Session("a1")
	source := s.Forwards[0].Port.Remote
	tt := ui.NewTester(a.view, 1120, 3200)
	tt.SetDark(true)
	tt.Frame()
	click(t, tt, i18n.T("modelui.title"))
	if tt.HasText(i18n.T("modelui.start")) || !s.Exposed() {
		t.Fatal("gateway offered alongside direct links")
	}
	click(t, tt, i18n.T("share.stop"))
	if tt.HasText(i18n.T("modelui.start")) || !s.HasDomainLink() {
		t.Fatal("source domain still connected")
	}
	click(t, tt, i18n.T("domain.disconnect"))
	s.Result.APIKey = ""
	tt.Frame()
	click(t, tt, i18n.T("modelui.start"))
	if g := s.ModelAPI(source); g == nil || !g.Starting || s.Exposed() {
		t.Fatal("an unkeyed OpenAI source should start only the protected gateway")
	}
	click(t, tt, i18n.T("cancel"))
	if !s.ModelAPI(source).Stopping {
		t.Fatal("cancel did not stop gateway startup")
	}
}

func TestModelAPIPublication(t *testing.T) {
	i18n.SetLang("en")
	for _, page := range []string{pageRuntimes, pagePorts} {
		t.Run(page, func(t *testing.T) {
			a := newTestApp(t)
			// No runtime ID. Drop the asynchronous failure and supply a ready
			// gateway on the UI thread to exercise both confirmation flows.
			a.m.Post = func(func()) {}
			a.page = page
			s := a.m.Session("a1")
			p := plugins.Port{Name: "Native", Remote: 8100, Kind: plugins.PortAPI, Path: "/api/models"}
			s.Public, s.Domains, s.Forwards = nil, nil, nil
			s.Result.Ports = []plugins.Port{p, p}
			if page == pagePorts {
				s.Forwards = []*core.ForwardState{{Port: p, Err: "bind failed"}}
			}
			tt := ui.NewTester(a.view, 1120, 3200)
			tt.Frame()
			click(t, tt, i18n.T("modelui.title"))
			if tt.HasText(i18n.T("share.make")) || tt.HasText(i18n.T("domain.publish")) || tt.HasText(i18n.T("modelui.local")) {
				t.Fatal("native source exposed or unavailable local address offered")
			}
			click(t, tt, i18n.T("modelui.start"))
			g := s.ModelAPI(p.Remote)
			if g == nil || !g.Starting || s.Exposed() {
				t.Fatal("expected loopback startup only")
			}
			g.Starting, g.Remote, g.Key = false, 42001, "gateway-test-secret"
			tt.Frame()
			click(t, tt, i18n.T("share.make"))
			if !a.runtimes.shareConfirm || a.runtimes.sharePort != g.Remote || s.Exposed() {
				t.Fatal("quick link did not ask for gateway port")
			}
			click(t, tt, i18n.T("cancel"))
			click(t, tt, i18n.T("domain.publish"))
			click(t, tt, i18n.F("domain.target_done", "ai.example.com", fmt.Sprintf("http://127.0.0.1:%d", g.Remote)))
			click(t, tt, i18n.T("domain.publish_go"))
			if !a.domains.bindConfirm || a.domains.bindPort != g.Remote || s.Exposed() {
				t.Fatal("domain did not ask for gateway port")
			}
			click(t, tt, i18n.T("cancel"))
			s.Public = map[int]*core.PublicLink{g.Remote: {Remote: g.Remote, URL: "https://quick.example.org/health", Verified: true}}
			s.Domains = map[int]*core.DomainLink{g.Remote: {Remote: g.Remote, URL: "https://ai.example.com/"}}
			tt.Frame()
			if ports := unforwardedPorts(s); len(ports)+len(s.Forwards) != 1 || len(ports) == 1 && ports[0].Remote != p.Remote {
				t.Fatal("gateway listed as another source port")
			}
			if strings.Contains(strings.Join(tt.Texts(), " "), g.Key) {
				t.Fatal("gateway key exposed")
			}
			for _, want := range []string{"http://127.0.0.1:42001", "https://quick.example.org/api/models", "https://ai.example.com/api/models"} {
				if !tt.HasText(want) {
					t.Errorf("missing %s", want)
				}
			}
			tt.Click(i18n.T("modelui.stop"))
			tt.Frame()
			if g.Stopping || !s.Exposed() {
				t.Fatal("stopped before disconnecting")
			}
			s.Public, s.Domains = nil, nil
			tt.Frame()
			click(t, tt, i18n.T("modelui.stop"))
			if !g.Stopping {
				t.Fatal("gateway did not stop")
			}
		})
	}
}

func TestModelAPIBases(t *testing.T) {
	for _, tc := range []struct {
		kind plugins.PortKind
		want string
	}{{plugins.PortOpenAI, "/v1"}, {plugins.PortWeb, ""}, {plugins.PortComfy, ""}, {plugins.PortAPI, "/service"}} {
		p := plugins.Port{Kind: tc.kind, Path: "/service", Local: 8080}
		if localBase(p, "") != "" {
			t.Error("invented a local URL without a working listener")
		}
		for _, address := range []string{"127.0.0.1:8080", "127.0.0.1:50111"} {
			if got := localBase(p, address); got != "http://"+address+tc.want {
				t.Errorf("%s at %s got %q", tc.kind, address, got)
			}
		}
		if got := publishedBase(p, "https://example.org:8443/ui?token=private"); got != "https://example.org:8443"+tc.want {
			t.Errorf("%s got %q", tc.kind, got)
		}
	}
}
