package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/plugins"
)

type modelRecorder struct {
	plugins.Llama
	steps []string
	fail  string
}

func (p *modelRecorder) Validate(context.Context, map[string]string, string) (*plugins.Hardware, error) {
	p.steps = append(p.steps, "validate")
	if p.fail == "validate" {
		return nil, errors.New("invalid")
	}
	return nil, nil
}

func (p *modelRecorder) Deploy(_ context.Context, e *plugins.Env) (*plugins.Result, error) {
	step := "restart "
	if e.Settings["download_only"] == "1" {
		step = "fetch "
	}
	step += e.Values["repo"]
	p.steps = append(p.steps, step)
	if p.fail == step || (p.fail == "both" && strings.HasPrefix(step, "restart")) {
		return nil, errors.New("deployment failed")
	}
	return &plugins.Result{Model: e.Values["repo"], Info: [][2]string{{"quant", "Q4_K_M"}}}, nil
}

func TestModelDeploymentTransaction(t *testing.T) {
	for _, tc := range []struct {
		name, fail, steps, want        string
		switchModel, recovered, failed bool
	}{
		{"download", "", "validate,fetch org/new", "org/new", false, false, false},
		{"reject", "validate", "validate", "", true, false, true},
		{"missing", "fetch org/new", "validate,fetch org/new", "", true, false, true},
		{"stopped", "gate", "validate,fetch org/new,gate", "", true, false, true},
		{"switch", "", "validate,fetch org/new,gate,restart org/new", "org/new", true, false, false},
		{"recover", "restart org/new", "validate,fetch org/new,gate,restart org/new,restart org/old", "org/old", true, true, true},
		{"unconfirmed", "both", "validate,fetch org/new,gate,restart org/new,restart org/old", "", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &modelRecorder{fail: tc.fail}
			env := &plugins.Env{Settings: map[string]string{}, Phase: func(string) {}, Control: func(context.Context) (colab.Transport, error) { return &shareTestTransport{}, nil }}
			values := map[string]string{"repo": "org/new", "quant": "AUTO"}
			res, restored, err := runModelDeployment(t.Context(), p, env, values, map[string]string{"repo": "org/old"}, tc.switchModel, true, func() error {
				p.steps = append(p.steps, "gate")
				if values["quant"] != "Q4_K_M" {
					t.Fatal("did not pin the downloaded quantization")
				}
				if tc.fail == "gate" {
					return context.Canceled
				}
				return nil
			})
			got := ""
			if res != nil {
				got = res.Model
			}
			if strings.Join(p.steps, ",") != tc.steps || restored != tc.recovered || (err != nil) != tc.failed || got != tc.want {
				t.Fatalf("steps %s, result %s, restored %v, err %v", p.steps, got, restored, err)
			}
		})
	}
}

func TestModelValuesStayOnTheirRuntime(t *testing.T) {
	s := &Session{}
	s.Plugin = "llama"
	s.Values = map[string]string{"repo": "org/old:Q8_0", "api_key": "source-fixture", "local_port": "8012", "ctx": "16384"}
	v, err := modelValues(s, "org/new:Q4_K_M")
	if err != nil || v["repo"] != "org/new" || v["quant"] != "Q4_K_M" || v["api_key"] != s.Values["api_key"] || v["local_port"] != "8012" || v["ctx"] != "16384" || s.Values["repo"] != "org/old:Q8_0" {
		t.Fatal("model switch crossed service settings")
	}
	for _, sref := range []string{"org/..", "org/.", "../bad", "org/new:Q4_K_M && bad", "bad"} {
		if _, e := modelValues(s, sref); e == nil {
			t.Fatal(sref)
		}
	}
	s.Plugin = "comfyui"
	s.Values = map[string]string{"repo": "org/old:Q8_0", "family": "qwen-image", "lora": "org/old/asset.safetensors"}
	v, err = modelValues(s, "org/new")
	if err != nil || v["lora"] != "" || v["family"] != "AUTO" || v["quant"] != "AUTO" {
		t.Fatal("carried incompatible LoRA or family")
	}
	v, err = modelValues(s, "org/old:Q6_K")
	if err != nil || v["lora"] == "" || v["family"] != "qwen-image" {
		t.Fatal("lost same-model customization")
	}
}

func TestModelGuardsAndCacheSnapshot(t *testing.T) {
	m := managerWith(t, &colab.Quota{Tier: "PRO", Balance: 50})
	m.Accounts[0].Client = &colab.Client{}
	posted := postChan(m)
	s := runningSession(m, "model", llamaPort)
	s.RuntimeID, s.rid = "bound", "bound"
	s.Values = map[string]string{"repo": "org/original", "api_key": "source-fixture"}
	s.Result.APIKey = "source-fixture"
	s.Result.Info = [][2]string{{"quant", "Q8_0"}}
	s.Guards = Guards{StopAfter: 140, SpendCap: 15}
	s.Created = time.Now()
	s.StartBalance = 50
	s.BalanceKnown = true
	id := strings.Repeat("a", 64)
	calls := make(chan string, 16)
	s.shell = &shareTestTransport{run: func(command string) (string, int, error) {
		calls <- command
		if strings.HasSuffix(command, " status") {
			return `{"cpus":4}`, 0, nil
		}
		if strings.HasSuffix(command, "models.py llama ''") {
			return fmt.Sprintf(`{"models":[{"id":"%s","name":"model-Q8_0.gguf","directory":"org__original","size":21,"parts":1},{"id":"%s","name":"model-Q4_K_M.gguf","directory":"org__other","size":18,"parts":1}]}`, strings.Repeat("b", 64), id), 0, nil
		}
		if strings.HasSuffix(command, "models.py llama '"+id+"'") {
			return `{"models":[]}`, 0, nil
		}
		return "", 1, errors.New("unexpected")
	}}
	m.Settings.Risky.PublicLinks = true
	s.apis = map[int]*ModelAPI{plugins.LlamaPort: {Remote: 48001}}
	if m.ManageModel(s, SwitchModel, "org/other") == nil {
		t.Fatal("public gateway was allowed during replacement")
	}
	s.apis = nil
	s.Models.Action = SwitchModel
	if m.allowSharing(s) == nil {
		t.Fatal("allowed publication during switch")
	}
	s.Models.Action = ""
	if m.deploySettings()["drive_cache"] != "" {
		t.Fatal("drive must be opt in")
	}
	m.Settings.DriveCache = true
	if m.deploySettings()["drive_cache"] != "1" {
		t.Fatal("missing drive option")
	}
	if err := m.ManageModel(s, ListModels, ""); err != nil {
		t.Fatal(err)
	}
	if m.ManageModel(s, ListModels, "") == nil {
		t.Fatal("second operation admitted")
	}
	runUntil(t, posted, func() bool { return s.Models.Action == "" })
	if s.Models.Err != "" || s.Status.CPUs != 4 || len(s.Models.Inventory.Models) != 2 || s.Models.Updated.IsZero() {
		t.Fatalf("snapshot missing %+v", s.Models)
	}
	rows := s.Models.Inventory.Models
	if CachedModelRef(rows[1]) != "org/other:Q4_K_M" || CachedModelRef(agent.CachedWeights{Directory: "org__a__b", Name: rows[1].Name}) != "" {
		t.Fatal("ambiguous repo")
	}
	if m.ManageModel(s, RemoveModel, rows[0].ID) == nil || m.ManageModel(s, RemoveModel, "unknown") == nil {
		t.Fatal("unverified deletion")
	}
	s.ModelPending = true
	if m.ManageModel(s, RemoveModel, id) == nil || m.allowSharing(s) == nil {
		t.Fatal("unconfirmed service not protected")
	}
	m.saveState()
	b, _ := os.ReadFile(filepath.Join(m.Dir, "state.json"))
	if strings.Contains(string(b), "source-fixture") || !strings.Contains(string(b), `"model_pending": true`) {
		t.Fatal("unconfirmed model or credentials persisted incorrectly")
	}
	s.ModelPending = false
	if err := m.ManageModel(s, RemoveModel, id); err != nil {
		t.Fatal(err)
	}
	runUntil(t, posted, func() bool { return s.Models.Action == "" })
	if s.Models.Err != "" || len(s.Models.Inventory.Models) != 0 || s.Models.Notice == "" {
		t.Fatal("remove not confirmed")
	}
	if s.StartBalance != 50 || s.Guards.SpendCap != 15 || s.Guards.StopAfter != 140 || s.RuntimeID != "bound" || s.Values["repo"] != "org/original" || len(m.Sessions) != 1 {
		t.Fatal("runtime or budget changed")
	}
	close(calls)
	for cmd := range calls {
		if strings.Contains(cmd, "source-fixture") {
			t.Fatal("credential in command")
		}
	}
}
