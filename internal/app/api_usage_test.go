package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"colaunch/internal/agent"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

func TestAPIUsagePhone(t *testing.T) {
	lang := i18n.Lang()
	defer i18n.SetLang(lang)
	for _, tag := range i18n.Languages {
		t.Run(tag, func(t *testing.T) {
			a := newTestApp(t)
			i18n.SetLang(tag)
			a.m.Post = func(func()) {}
			s := a.m.Session("a1")
			s.Public, s.Domains, s.Forwards = nil, nil, nil
			s.Result.Ports = []plugins.Port{{Remote: 8100, Kind: plugins.PortAPI}}
			if err := a.m.StartModelAPI(s, 8100); err != nil {
				t.Fatal(err)
			}
			g := s.ModelAPI(8100)
			g.Starting, g.Remote, g.Key = false, 42001, "usage-ui-test-private"
			g.Usage = []agent.GatewayUsage{{ID: 0, Requests: 5, Limit: 10, Concurrent: 2}}
			tt := ui.NewTester(func(c *ui.Context) { a.gatewayPanel(c, s, g.Source, g, false) }, 320, 1800)
			tt.Frame()
			click(t, tt, i18n.T("usage.adjust"))
			click(t, tt, i18n.T("cancel"))
			if g.UsageBusy || tt.HasText(i18n.T("usage.revoke")) || strings.Contains(strings.Join(tt.Texts(), " "), g.Key) {
				t.Fatal("cancel changed state, primary revocable or key visible")
			}
			click(t, tt, i18n.T("usage.add"))
			click(t, tt, i18n.T("save"))
			if !g.UsageBusy || g.Key != "usage-ui-test-private" || g.Stopping {
				t.Fatal("adding a key should only submit a usage operation")
			}
		})
	}
}
