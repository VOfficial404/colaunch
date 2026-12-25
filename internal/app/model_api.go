package app

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"colaunch/internal/core"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

func gatewayUpstream(remote int) string {
	return fmt.Sprintf("http://127.0.0.1:%d", remote)
}

func gatewayRemote(s *core.Session, remote int) bool {
	_, ok := s.GatewayPort(remote)
	return ok
}

func needsSourceKey(s *core.Session, p plugins.Port) bool {
	return p.Kind == plugins.PortOpenAI && (s.Result == nil || strings.TrimSpace(s.Result.APIKey) == "")
}

func publishable(p plugins.Port) bool {
	return p.Kind != plugins.PortAPI && core.Shareable(p.Kind)
}

func published(s *core.Session, remote int) bool {
	return s.PublicLink(remote).Live() || s.DomainLink(remote).Live()
}

// A local listener may have fallen back to a different port than requested.
func localBase(p plugins.Port, address string) string {
	if address == "" {
		return ""
	}
	return p.APIBase("http://" + address)
}

// A link can point at a web page. Only the source port determines the API path.
func publishedBase(p plugins.Port, link string) string {
	u, err := url.Parse(link)
	if err != nil || u.User != nil || u.Host == "" {
		return ""
	}
	return p.APIBase(u.Scheme + "://" + u.Host)
}

func (a *App) publishedBases(c *ui.Context, s *core.Session, p plugins.Port, remote int) {
	if l := s.PublicLink(remote); l != nil && l.Verified && !l.Stopping {
		if base := publishedBase(p, l.URL); base != "" {
			a.copyable(c, i18n.T("modelui.public"), base)
		}
	}
	if l := s.DomainLink(remote); l != nil && !l.Stopping {
		if base := publishedBase(p, l.URL); base != "" {
			a.copyable(c, i18n.T("modelui.domain"), base)
		}
	}
}

func (a *App) maskedKey(c *ui.Context, label, key string) {
	ui.Row(c.Key(label)).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, label).FontSize(13).TextColor(c.Theme().TextMuted)
		ui.Text(c, "••••••••").FontSize(13)
		if iconButton(c, iconCopy, i18n.F("modelui.copy", label)).Clicked() {
			if err := mygo.Clipboard.Write(transfer.TextData(key), mygo.ClipboardOptions{Concealed: true}); err != nil {
				a.toasts = append(a.toasts, ui.Toast{Title: i18n.T("modelui.copyFailed"), Type: "error", Timeout: 5e9})
			} else {
				a.toasts = append(a.toasts, ui.Toast{Title: i18n.T("copied"), Type: "success", Timeout: 1500e6})
			}
		}
	})
}

func apiHint(p plugins.Port) string {
	switch p.Kind {
	case plugins.PortOpenAI:
		return i18n.T("modelui.openai")
	case plugins.PortComfy:
		return i18n.T("modelui.comfy")
	case plugins.PortAPI:
		return i18n.F("modelui.native", "/"+strings.Trim(p.Path, "/"))
	default:
		return i18n.T("modelui.web")
	}
}

// portActions is shared by both pages, including ports with no local listener.
// Only source ports enter here. A gateway goes straight to the publishing controls.
func (a *App) portActions(c *ui.Context, s *core.Session, p plugins.Port, f *core.ForwardState) {
	if !p.Kind.HTTP() {
		return
	}
	if f != nil && f.Err == "" {
		a.forwardHealth(c.Key("health"), s, f)
	}
	g := s.ModelAPI(p.Remote)
	active := g != nil
	direct := published(s, p.Remote)
	id := fmt.Sprintf("%s/%d", s.ID, p.Remote)
	if a.ports.apiOpen == nil {
		a.ports.apiOpen = map[string]bool{}
	}
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		icon := iconChevronRight
		if a.ports.apiOpen[id] {
			icon = iconChevronDown
		}
		if labeledButton(c, icon, i18n.T("modelui.title"), false).Clicked() {
			a.ports.apiOpen[id] = !a.ports.apiOpen[id]
			if a.domains.bindSession == s.ID && a.domains.bindPort == p.Remote {
				a.domains.bindOpen = false
			}
		}
		if active {
			switch {
			case g.Stopping:
				ui.Text(c, i18n.T("modelui.stopping")).FontSize(12).TextColor(t.TextMuted)
			case g.Starting:
				ui.Text(c, i18n.T("modelui.starting")).FontSize(12).TextColor(t.TextMuted)
			case g.Err != "":
				ui.Icon(c, iconAlert).TextColor(t.Danger)
			default:
				ui.Text(c, i18n.T("modelui.gateway")).FontSize(12).TextColor(t.Accent)
			}
		}
		if direct {
			ui.Text(c, i18n.T("modelui.direct")).FontSize(12).TextColor(t.Warning)
		}
	})
	if a.ports.apiOpen[id] {
		ui.Column(c.Key("api")).Gap(8).Padding(10).Radius(8).Border(1, t.Border).Children(func() {
			ui.Text(c, apiHint(p)).FontSize(13).Selectable()
			if p.Kind == plugins.PortWeb || (p.Kind == plugins.PortAPI && strings.Trim(p.Path, "/") == "") {
				ui.Text(c, i18n.T("modelui.rootScope")).FontSize(12).TextColor(t.Warning)
			}
			if a.m.Settings.Risky.PublicLinks && p.Kind != plugins.PortComfy {
				ui.Text(c, i18n.T("modelui.quickSSE")).FontSize(12).TextColor(t.TextMuted)
			}
			if f != nil && f.Err == "" && (a.page != pageRuntimes || p.Kind != plugins.PortOpenAI) {
				if base := localBase(p, f.Address()); base != "" {
					a.copyable(c, i18n.T("modelui.local"), base)
				}
			}
			if s.Result != nil {
				if s.Result.Model != "" {
					a.copyable(c, i18n.T("ep.model"), s.Result.Model)
				}
				if key := s.SourceKey(p.Remote); key != "" {
					a.maskedKey(c, i18n.T("modelui.localKey"), key)
				}
			}
			if direct {
				a.publishedBases(c, s, p, p.Remote)
			}
			a.gatewayPanel(c, s, p, g, direct)
		})
	}
	// Keep direct publishing separate from the opt-in gateway workflow.
	offerDirect := !active && !a.ports.apiOpen[id]
	if offerDirect || s.PublicLink(p.Remote).Live() {
		a.publicLink(c, s, p)
	}
	if offerDirect || s.DomainLink(p.Remote).Live() {
		a.domainLink(c, s, p)
	}
	if active && !g.Starting && !g.Stopping {
		if gateway, ok := s.GatewayPort(g.Remote); ok {
			gateway.Name = i18n.F("modelui.target", p.Name, gateway.Remote)
			ui.Column(c.Key("gateway-links")).Gap(6).Children(func() {
				a.publicLink(c, s, gateway)
				a.domainLink(c, s, gateway)
			})
		}
	}
}

func (a *App) gatewayPanel(c *ui.Context, s *core.Session, p plugins.Port, g *core.ModelAPI, direct bool) {
	t := c.Theme()
	active := g != nil
	if g != nil && g.Err != "" {
		msg := g.Err
		if g.Key != "" {
			msg = strings.ReplaceAll(msg, g.Key, "••••••••")
		}
		ui.Text(c, msg).FontSize(12).TextColor(t.Danger)
	}
	if !a.m.Settings.Risky.PublicLinks {
		ui.Text(c, strings.Join([]string{i18n.T("nav.settings"), i18n.T("risky.title"), i18n.T("risky.public_links")}, " → ")).FontSize(12).TextColor(t.Warning)
		if labeledButton(c, iconSettings, i18n.T("freeweb.enable"), false).Clicked() {
			a.page = pageSettings
		}
		if !active {
			return
		}
	}
	report := func(err error) {
		if err != nil {
			a.toasts = append(a.toasts, ui.Toast{Title: err.Error(), Type: "error", Timeout: 5e9})
		}
	}
	switch {
	case !active && direct:
		ui.Text(c, i18n.T("modelui.closeDirect")).FontSize(12).TextColor(t.Warning)
	case !active:
		ui.Text(c, i18n.T("modelui.loopback")).FontSize(12).TextColor(t.TextMuted)
		if labeledButton(c, iconShield, i18n.T("modelui.start"), false).Disabled(s.Phase != core.PhaseRunning).Clicked() {
			report(a.m.StartModelAPI(s, p.Remote))
		}
	case g.Stopping:
		return
	case g.Starting:
		if ui.Button(c, i18n.T("cancel")).Clicked() {
			report(a.m.StopModelAPI(s, p.Remote))
		}
	case g.Err != "" || g.Remote == 0:
		if ui.Button(c, i18n.T("modelui.stop")).Clicked() {
			report(a.m.StopModelAPI(s, p.Remote))
		}
	default:
		a.copyable(c, i18n.T("modelui.upstream"), gatewayUpstream(g.Remote))
		if g.Key != "" {
			a.maskedKey(c, i18n.T("modelui.key"), g.Key)
			ui.Text(c, i18n.T("modelui.bearer")).FontSize(12).Selectable()
		}
		a.publishedBases(c, s, p, g.Remote)
		a.imageEndpoint(c, s, p, g)
		if g.Key != "" && a.m.Settings.Risky.PublicLinks {
			a.apiUsage(c, s, g, report)
		}
		busy := published(s, g.Remote)
		if busy {
			ui.Text(c, i18n.T("modelui.closeLinks")).FontSize(12).TextColor(t.Warning)
		}
		if labeledButton(c, iconStop, i18n.T("modelui.stop"), false).Disabled(busy).Clicked() {
			report(a.m.StopModelAPI(s, p.Remote))
		}
	}
}
