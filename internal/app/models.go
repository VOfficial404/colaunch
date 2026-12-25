package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"colaunch/internal/agent"
	"colaunch/internal/comfy"
	"colaunch/internal/core"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

type modelsState struct {
	selected, formSession, repo string
	confirm                     bool
	pending                     modelChoice
}

type modelChoice struct {
	session         *core.Session
	action          core.ModelAction
	target, display string
}

func (a *App) modelsPage(c *ui.Context) {
	state := &a.models
	t := c.Theme()
	var running []*core.Session
	var selected *core.Session
	var names []string
	chosen := ""
	for _, s := range a.m.Live() {
		if !s.SupportsModels() || s.Phase != core.PhaseRunning {
			continue
		}
		running = append(running, s)
		name := fmt.Sprintf("%s · %s · %s", shortTitle(s), s.Spec, s.ID)
		names = append(names, name)
		if s.ID == state.selected || selected == nil {
			selected, chosen = s, name
		}
	}
	pageFrame(c, i18n.T("nav.models"), a.backToSettings(c), func() {
		if selected != nil && iconButton(c, iconRefresh, i18n.T("refresh")).Disabled(selected.Models.Action != "").Clicked() {
			a.performModel(modelChoice{session: selected, action: core.ListModels})
		}
	}, func() {
		if selected == nil {
			card(c, func() {
				ui.Text(c, i18n.T("models.empty")).TextColor(t.TextMuted)
				if labeledButton(c, iconRocket, i18n.T("nav.deploy"), true).Clicked() {
					a.page = pageDeploy
				}
			})
			return
		}
		if len(running) > 1 {
			ui.Field(c, i18n.T("ports.runtime"), func() {
				if ui.Select(c, &chosen, names).Changed() {
					for i, name := range names {
						if chosen == name {
							selected = running[i]
							break
						}
					}
				}
			})
		}
		s := selected
		state.selected = s.ID
		if state.formSession != s.ID {
			state.formSession, state.repo, state.confirm = s.ID, "", false
		}
		ui.Column(c.Key(s.ID)).Gap(14).Children(func() {
			card(c, func() {
				ui.Row(c).AlignItems(ui.Center).Wrap().Gap(8).Children(func() {
					ui.Text(c, s.Title()).Bold().FontSize(17).Selectable().Shrink(1)
					if q := s.ModelQuant(); q != "" {
						ui.Badge(c, q)
					}
					if !s.ModelPending && s.Result != nil {
						ui.Text(c, i18n.T("models.active")).FontSize(12).TextColor(t.Success)
					}
				})
				ui.Text(c, strings.Join([]string{s.Account, s.Spec.String(), s.Plugin}, " · ")).TextColor(t.TextMuted).FontSize(12).Selectable()
				if s.ModelPending && s.Models.Action != core.SwitchModel {
					ui.Text(c, i18n.T("models.pending")).TextColor(t.Warning).FontSize(13)
				}
				if s.Status == nil || len(s.Status.GPUs) == 0 {
					ui.Text(c, i18n.T("models.unavailable_vram")).FontSize(12).TextColor(t.TextMuted)
				}
				a.resources(c, s)
				if s.Models.Action != "" {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c)
						label := i18n.T("models.working")
						if k := "pphase." + s.Models.Stage; s.Models.Stage != "" && i18n.Has(k) {
							label = i18n.T(k)
						}
						ui.Text(c, label).FontSize(13).TextColor(t.Accent)
						if ui.Button(c, i18n.T("runtimes.log")).Clicked() {
							a.runtimes.init()
							a.runtimes.showLog[s.ID] = true
							a.page = pageRuntimes
						}
					})
				}
				if s.Models.Notice != "" {
					ui.Text(c, s.Models.Notice).TextColor(t.Success).FontSize(13)
				}
				a.errorNotice(c, "model-"+s.ID, s.Models.Err)
			})
			a.modelActions(c, s)
			a.cachedModels(c, s)
		})
	}, nil)
	if state.confirm && selected == state.pending.session {
		choice := state.pending
		title, body := i18n.T("models.switch"), i18n.F("models.switch_confirm", choice.display)
		if choice.action == core.RemoveModel {
			title, body = i18n.T("models.delete"), i18n.F("models.delete_confirm", choice.display)
		} else if choice.session.Plugin == comfyPlugin && isFreeTier(a.m.Account(choice.session.Account)) {
			body += "\n" + i18n.T("free.text")
		}
		switch dangerConfirm(c, &state.confirm, title, body, i18n.T("cancel"), title) {
		case 1:
			a.performModel(choice)
			state.pending = modelChoice{}
		case 0:
			state.pending = modelChoice{}
		}
	} else if state.confirm {
		state.confirm = false
		state.pending = modelChoice{}
	}
}

func (a *App) modelActions(c *ui.Context, s *core.Session) {
	t := c.Theme()
	section(c, i18n.T("models.add"), func() {
		placeholder := "unsloth/Qwen3-8B-GGUF:Q4_K_M"
		if s.Plugin == comfyPlugin {
			placeholder = "unsloth/Z-Image-Turbo-GGUF:Q4_K_M"
		}
		ui.Field(c, i18n.T("models.repo"), func() {
			ui.TextInput(c, &a.models.repo).Placeholder(placeholder).Autocorrect(false).Capitalize(ui.CapitalizeNone)
		})
		ui.Text(c, i18n.T("models.help")).FontSize(12).TextColor(t.TextMuted)
		if a.m.Settings.DriveCache {
			ui.Text(c, i18n.T("models.drive_on")).FontSize(12).TextColor(t.Warning)
		}
		if s.ModelShared() {
			ui.Text(c, i18n.T("models.sharing")).FontSize(12).TextColor(t.Warning)
		}
		if s.Plugin == comfyPlugin && isFreeTier(a.m.Account(s.Account)) {
			ui.Text(c, i18n.T("free.text")).FontSize(12).TextColor(t.Warning)
		}
		ui.Row(c).Gap(8).Wrap().Children(func() {
			ref := strings.TrimSpace(a.models.repo)
			busy := s.Models.Action != "" || ref == "" || s.StopPending
			if labeledButton(c, iconDownload, i18n.T("models.download"), true).Disabled(busy).Clicked() {
				a.performModel(modelChoice{s, core.DownloadModel, ref, ref})
			}
			if ui.Button(c, i18n.T("models.switch")).Disabled(busy || s.ModelShared()).Clicked() {
				a.models.ask(s, core.SwitchModel, ref, ref)
			}
		})
	})
}

func (a *App) cachedModels(c *ui.Context, s *core.Session) {
	t := c.Theme()
	inv := s.Models.Inventory
	section(c, i18n.T("models.cache"), func() {
		if s.Models.Updated.IsZero() {
			ui.Text(c, i18n.T("models.scan_help")).FontSize(13).TextColor(t.TextMuted)
			if labeledButton(c, iconRefresh, i18n.T("models.scan"), false).Disabled(s.Models.Action != "").Clicked() {
				a.performModel(modelChoice{session: s, action: core.ListModels})
			}
			return
		}
		var total int64
		for _, row := range inv.Models {
			total += row.Size
		}
		ui.Text(c, i18n.F("models.summary", len(inv.Models), float64(total)/(1<<30), s.Models.Updated.Format("15:04:05"))).TextColor(t.TextMuted).FontSize(13)
		if inv.Truncated {
			ui.Text(c, i18n.T("models.truncated")).TextColor(t.Warning).FontSize(12)
		}
		for _, row := range inv.Models {
			a.modelRow(c.Key(row.ID), s, row)
		}
	})
}

func (a *App) modelRow(c *ui.Context, s *core.Session, row agent.CachedWeights) {
	t := c.Theme()
	ref := core.CachedModelRef(row)
	locked := s.ModelInUse(row)
	busy := s.Models.Action != "" || s.StopPending
	ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(t.Border).PaddingY(8).Gap(4).Children(func() {
		if ref != "" {
			ui.Text(c, ref).Bold().FontSize(14).Selectable()
		}
		ui.Text(c, row.Name).FontSize(12).TextColor(t.TextMuted).Selectable()
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.F("models.files", row.Parts, float64(row.Size)/(1<<30))).FontSize(12).TextColor(t.TextMuted)
			if need := s.ModelVRAM(row); need > 0 {
				color := t.TextMuted
				if need > s.Status.VRAMMB()<<20 {
					color = t.Warning
				}
				ui.Text(c, i18n.F("models.estimate", float64(need)/(1<<30))).FontSize(12).TextColor(color)
			}
			if locked {
				ui.Badge(c, i18n.T("models.locked"))
				return
			}
			ui.Spacer(c)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ref != "" && ui.Button(c, i18n.T("models.switch")).Disabled(busy || s.ModelShared()).Clicked() {
					a.models.ask(s, core.SwitchModel, ref, ref)
				}
				if iconButton(c, iconTrash, i18n.T("models.delete")).Disabled(busy).TextColor(t.Danger).Clicked() {
					a.models.ask(s, core.RemoveModel, row.ID, row.Name)
				}
			})
		})
	})
}

func (state *modelsState) ask(s *core.Session, action core.ModelAction, target, display string) {
	state.pending = modelChoice{s, action, target, display}
	state.confirm = true
}

func (a *App) performModel(choice modelChoice) {
	s := choice.session
	if choice.action == core.SwitchModel {
		cv := a.chat.convs[s.ID]
		if a.create.jobs[s.ID] != nil || cv != nil && cv.streaming {
			s.Models.Err = i18n.T("models.generating")
			return
		}
	}
	if err := a.m.ManageModel(s, choice.action, choice.target); err != nil {
		s.Models.Err = err.Error()
		return
	}
	if choice.action == core.SwitchModel {
		if a.create.input != nil && a.create.input.session == s.ID {
			a.create.input = nil
		}
		delete(a.create.picked, s.ID)
	}
}

// Both URLs are gateway endpoints. A direct ComfyUI forward has no /v1.
func (a *App) imageEndpoint(c *ui.Context, s *core.Session, p plugins.Port, g *core.ModelAPI) {
	if p.Kind != plugins.PortComfy || s.Plugin != comfyPlugin || s.ModelPending {
		return
	}
	if f := a.sessionFamily(s); f == nil || f.Kind != comfy.Image {
		return
	}
	ui.Text(c, i18n.T("models.images")).FontSize(12).Selectable()
	show := func(label, link string) {
		if base := publishedBase(p, link); base != "" {
			a.copyable(c, label, strings.TrimRight(base, "/")+"/v1")
		}
	}
	if link := s.PublicLink(g.Remote); link != nil && link.Verified && !link.Stopping {
		show(i18n.T("models.image_base"), link.URL)
	}
	if link := s.DomainLink(g.Remote); link != nil && !link.Stopping {
		show(i18n.T("models.image_domain"), link.URL)
	}
}
