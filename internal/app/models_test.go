package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"colaunch/internal/agent"
	"colaunch/internal/core"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

func TestModelCenterActions(t *testing.T) {
	lang := i18n.Lang()
	defer i18n.SetLang(lang)
	for _, size := range sizes {
		t.Run(size.name, func(t *testing.T) {
			i18n.SetLang("zh-Hans")
			a := newTestApp(t)
			defer a.m.Close()
			s := a.m.Session("a1")
			s.Values = map[string]string{"repo": "org/Qwen3-32B-GGUF"}
			s.Public, s.Domains = nil, nil
			s.Models.Updated = time.Now()
			s.Models.Inventory.Models = []agent.CachedWeights{
				{Directory: "org__Qwen3-32B-GGUF", Name: "Qwen3-32B-Q8_0.gguf", ID: strings.Repeat("1", 64), Size: 34 << 30, Parts: 1},
				{Directory: "unsloth__Qwen3-8B-GGUF", Name: "Qwen3-8B-Q4_K_M.gguf", ID: strings.Repeat("2", 64), Size: 5 << 30, Parts: 1},
			}
			a.page = pageModels
			tt := ui.NewTester(a.view, size.w, 1300)
			tt.SetDark(size.w < 720)
			tt.Frame()
			if path := os.Getenv("COLAUNCH_MODEL_SHOTS"); path != "" {
				save(t, tt, filepath.Join(path, "models-"+size.name+".png"))
			}
			if s.ModelVRAM(s.Models.Inventory.Models[1]) <= 5<<30 {
				t.Fatal("missing context overhead")
			}
			click(t, tt, i18n.T("models.delete"))
			if !a.models.confirm || a.models.pending.target != s.Models.Inventory.Models[1].ID {
				t.Fatal("delete action missing or targeted active files")
			}
			click(t, tt, i18n.T("cancel"))
			if a.models.confirm || s.Models.Action != "" || len(s.Models.Inventory.Models) != 2 {
				t.Fatal("cancel changed inventory")
			}
			a.models.repo = "other/example:Q6_K"
			tt.Frame()
			click(t, tt, i18n.T("models.switch"))
			if !a.models.confirm || a.models.pending.action != core.SwitchModel || a.models.pending.session != s {
				t.Fatal("switch skipped confirmation")
			}
			click(t, tt, i18n.T("cancel"))
			a.chat.convs = map[string]*conversation{s.ID: {streaming: true}}
			a.performModel(modelChoice{session: s, action: core.SwitchModel, target: "org/other"})
			if s.Models.Err != i18n.T("models.generating") || s.Models.Action != "" {
				t.Fatal("interrupted active chat")
			}
		})
	}
}

func TestImageEndpointUsesProtectedOrigin(t *testing.T) {
	a := newTestApp(t)
	defer a.m.Close()
	s := a.m.Session("a1")
	s.Plugin = comfyPlugin
	s.Result.Info = [][2]string{{"family", "qwen-image"}}
	p := plugins.Port{Remote: plugins.ComfyPort, Kind: plugins.PortComfy}
	g := &core.ModelAPI{Remote: 45432, Source: p}
	s.Public = map[int]*core.PublicLink{g.Remote: {URL: "https://images.example.org/foo", Verified: true}}
	s.Domains = map[int]*core.DomainLink{g.Remote: {URL: "https://studio.example.org/"}}
	tt := ui.NewTester(func(c *ui.Context) { a.imageEndpoint(c, s, p, g) }, 390, 850)
	tt.Frame()
	if !tt.HasText("https://images.example.org/v1") || !tt.HasText("https://studio.example.org/v1") {
		t.Fatal(tt.Texts())
	}
	s.Public[g.Remote].Verified = false
	s.Domains = nil
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), " "), "http") {
		t.Fatal("offered unverified or runtime-only endpoint")
	}
	s.Public[g.Remote].Verified = true
	s.Result.Info = [][2]string{{"family", "wan22-ti2v-5b"}}
	tt.Frame()
	if tt.HasText("https://images.example.org/v1") {
		t.Fatal("advertised a video model for Images")
	}
}
