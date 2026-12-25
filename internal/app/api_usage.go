package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"colaunch/internal/agent"
	"colaunch/internal/core"
	"colaunch/internal/i18n"
)

type usageEditor struct {
	editing, confirming bool
	limit, concurrent   float64
}

func usageLimit(n int) string {
	if n == 0 {
		return i18n.T("usage.unlimited")
	}
	return strconv.Itoa(n)
}

func (a *App) apiUsage(c *ui.Context, s *core.Session, g *core.ModelAPI, report func(error)) {
	source := g.Source.Remote
	ui.Column(c.Key("usage")).Gap(8).Children(func() {
		ui.Row(c).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("usage.title")).FontSize(14)
			if ui.Button(c, i18n.T("refresh")).Disabled(g.UsageBusy).Clicked() {
				report(a.m.RefreshAPIUsage(s, source))
			}
			if g.UsageBusy {
				ui.Text(c, i18n.T("usage.busy")).FontSize(12).TextColor(c.Theme().TextMuted)
			}
		})
		ui.Text(c, i18n.T("usage.hint")).FontSize(12).TextColor(c.Theme().TextMuted)
		if g.UsageError != "" {
			ui.Text(c, g.UsageError).FontSize(12).TextColor(c.Theme().Danger)
		}
		for _, row := range g.Usage {
			a.usageRow(c, s, g, row, report)
		}
		a.usageRow(c, s, g, agent.GatewayUsage{ID: -1}, report)
	})
}

func (a *App) usageRow(c *ui.Context, s *core.Session, g *core.ModelAPI, row agent.GatewayUsage, report func(error)) {
	source, id := g.Source.Remote, row.ID
	box := ui.Column(c.Key(id)).Gap(6)
	draft := ui.Local(box, g.Remote, func() usageEditor { return usageEditor{} })
	box.Children(func() {
		if id == 0 {
			ui.Text(c, i18n.T("usage.master")).FontSize(13)
		} else if id > 0 {
			a.maskedKey(c, i18n.F("usage.key", id), g.APIKey(id))
		}
		if id >= 0 {
			ui.Row(c).Wrap().Gap(8).Children(func() {
				ui.Text(c, i18n.F("usage.requests", row.Requests, usageLimit(row.Limit))).FontSize(13)
				ui.Text(c, i18n.F("usage.active", row.Active, usageLimit(row.Concurrent))).FontSize(13)
			})
			ui.Row(c).Wrap().Gap(8).Children(func() {
				ui.Text(c, i18n.F("usage.up", row.Up)).FontSize(12).TextColor(c.Theme().TextMuted)
				ui.Text(c, i18n.F("usage.down", row.Down)).FontSize(12).TextColor(c.Theme().TextMuted)
			})
		}
		if draft.editing {
			ui.Field(c, i18n.T("usage.limit"), func() {
				ui.NumberInput(c, &draft.limit, 0, agent.MaxGatewayRequests, 1).Width(170)
			})
			ui.Field(c, i18n.T("usage.concurrent"), func() {
				ui.NumberInput(c, &draft.concurrent, 0, agent.MaxGatewayConnections, 1).Width(170)
			})
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			switch {
			case draft.confirming:
				if ui.Button(c, i18n.T("usage.confirm")).Disabled(g.UsageBusy).Clicked() {
					report(a.m.RevokeAPIKey(s, source, id))
					draft.confirming = false
				}
			case draft.editing:
				if ui.Button(c, i18n.T("save")).Disabled(g.UsageBusy).Clicked() {
					limit, concurrent := int(draft.limit), int(draft.concurrent)
					var err error
					if id < 0 {
						err = a.m.AddAPIKey(s, source, limit, concurrent)
					} else {
						err = a.m.SetAPIKeyLimits(s, source, id, limit, concurrent)
					}
					report(err)
					draft.editing = err != nil
				}
			default:
				label := i18n.T("usage.adjust")
				if id < 0 {
					label = i18n.T("usage.add")
				}
				if ui.Button(c, label).Disabled(g.UsageBusy).Clicked() {
					*draft = usageEditor{editing: true, limit: float64(row.Limit), concurrent: float64(row.Concurrent)}
				}
				if id > 0 && ui.Button(c, i18n.T("usage.revoke")).Disabled(g.UsageBusy).Clicked() {
					draft.confirming = true
				}
				return
			}
			if ui.Button(c, i18n.T("cancel")).Clicked() {
				*draft = usageEditor{}
			}
		})
	})
}
