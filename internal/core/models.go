package core

import (
	"bufio"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/comfy"
	"colaunch/internal/hf"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

// Model work always belongs to a specific existing runtime. The normal
// watchdog, budget clock, account and listeners continue to belong to it.
type ModelAction string

const (
	ListModels    ModelAction = "list"
	DownloadModel ModelAction = "download"
	SwitchModel   ModelAction = "switch"
	RemoveModel   ModelAction = "remove"
)

type ModelState struct {
	Inventory          agent.ModelInventory
	Updated            time.Time
	Action             ModelAction
	Stage, Err, Notice string
	cancel             context.CancelFunc
}

func (s *Session) cancelModelWork() {
	if s.Models.cancel != nil {
		s.Models.cancel()
	}
	s.Models = ModelState{}
}

func (s *Session) SupportsModels() bool {
	return s.Plugin == "llama" || s.Plugin == "comfyui"
}

func resultField(r *plugins.Result, name string) string {
	if r != nil {
		for _, pair := range r.Info {
			if pair[0] == name {
				return pair[1]
			}
		}
	}
	return ""
}

func (s *Session) ModelQuant() string { return resultField(s.Result, "quant") }

// Repo names with multiple double underscores cannot be reconstructed
// unambiguously. Show their filenames but never guess a download target.
func CachedModelRef(row agent.CachedWeights) string {
	if strings.Count(row.Directory, "__") != 1 || strings.Contains(row.Directory, "___") {
		return ""
	}
	repo := strings.Replace(row.Directory, "__", "/", 1)
	q := hf.QuantOf(row.Name)
	if _, err := hf.ParseRef(repo); err != nil || q == "" {
		return ""
	}
	return repo + ":" + q
}

// ModelVRAM projects full GPU residency using the same estimates as Deploy.
// The runtime's actual GPU utilization is reported separately by Status.
func (s *Session) ModelVRAM(row agent.CachedWeights) int64 {
	if s.Status == nil || s.Status.VRAMMB() == 0 || row.Size <= 0 {
		return 0
	}
	switch s.Plugin {
	case "llama":
		n, err := strconv.Atoi(s.Values["ctx"])
		if err != nil || n < 1 {
			n = 8192
		}
		return hf.Need(row.Size, n)
	case "comfyui":
		repo, _, _ := strings.Cut(CachedModelRef(row), ":")
		if f, err := comfy.Detect(repo, nil); err == nil {
			return f.Need(row.Size)
		}
	}
	return 0
}

func (s *Session) ModelInUse(row agent.CachedWeights) bool {
	ref, err := hf.ParseRef(s.Values["repo"])
	if err != nil || s.ModelPending || s.Result == nil {
		return true
	}
	if strings.ReplaceAll(ref.Repo, "/", "__") != row.Directory {
		return false
	}
	q := hf.QuantOf(row.Name)
	return q == "" || s.ModelQuant() == "" || strings.EqualFold(q, s.ModelQuant())
}

func (s *Session) ModelShared() bool {
	if s.sharingBlocked {
		return true
	}
	for _, link := range s.Public {
		if link.Live() {
			return true
		}
	}
	for _, link := range s.Domains {
		if link.Live() {
			return true
		}
	}
	for _, g := range s.apis {
		if g.active() {
			return true
		}
	}
	return false
}

func (m *Manager) deploySettings() map[string]string {
	v := map[string]string{"llama_cuda_url": m.Settings.LlamaCUDAURL}
	if m.Settings.DriveCache {
		v["drive_cache"] = "1"
	}
	return v
}

func (m *Manager) deploymentEnv(s *Session, a *Account, sh colab.Transport, gen int, st *agent.Status) *plugins.Env {
	env := &plugins.Env{
		Shell: sh, Status: st,
		Log:     func(f string, args ...any) { m.logf(s, f, args...) },
		Control: func(ctx context.Context) (colab.Transport, error) { return m.shellOfGeneration(ctx, s, a, gen) },
		ReadWaitStatus: func(ctx context.Context, plugin, nonce string) (colab.WaitStatus, error) {
			if !s.currentGeneration(gen) {
				return colab.WaitStatus{}, errReplaced
			}
			return runtimeWaitStatus(ctx, s, a, plugin, nonce)
		},
	}
	if _, ok := sh.(*colab.SSH); ok {
		env.Stream = func(ctx context.Context, command, ready string) (plugins.StreamConn, *bufio.Reader, error) {
			return m.stream(ctx, s, a, command, ready)
		}
	}
	return env
}

// Only the model selector changes. In particular never take the source key,
// command-line flags or local port from a cache row or another session.
func modelValues(s *Session, target string) (map[string]string, error) {
	r, err := hf.ParseRef(target)
	if err != nil || len(r.Repo) > 240 || len(r.Quant) > 32 || strings.HasSuffix(r.Repo, "/.") || strings.HasSuffix(r.Repo, "/..") || (r.Quant != "" && hf.QuantOf("m-"+r.Quant+".gguf") != r.Quant) {
		return nil, errors.New(i18n.T("models.invalid"))
	}
	values := plugins.Defaults(plugins.Get(s.Plugin))
	maps.Copy(values, s.Values)
	values["repo"], values["quant"] = r.Repo, r.Quant
	if r.Quant == "" {
		values["quant"] = "AUTO"
	}
	if s.Plugin == "comfyui" {
		old, _ := hf.ParseRef(s.Values["repo"])
		if old.Repo != r.Repo {
			values["family"], values["lora"] = "AUTO", ""
		}
	}
	return values, nil
}

// A delete takes an immutable selection from the last inventory, never a path.
// Make a second check here even if the UI has already disabled the action.
func (s *Session) canRemoveModel(id string) bool {
	return id != "" && slices.ContainsFunc(s.Models.Inventory.Models, func(row agent.CachedWeights) bool {
		return row.ID == id && !s.ModelInUse(row)
	})
}

// ManageModel is called on the main thread. Download and switch take a HF
// reference, removal takes a cache ID. Only one action may run per session.
func (m *Manager) ManageModel(s *Session, action ModelAction, target string) error {
	if s == nil || m.Session(s.ID) != s || !s.SupportsModels() || s.Phase != PhaseRunning || s.StopPending || s.RuntimeID == "" || s.runtimeID() != s.RuntimeID || s.Models.Action != "" {
		return errors.New(i18n.T("models.busy"))
	}
	a := m.Account(s.Account)
	gen, live := s.liveGeneration()
	if !live || a == nil || a.SignedOut || a.Client == nil {
		return errors.New(i18n.T("models.unavailable"))
	}
	p := plugins.Get(s.Plugin)
	switch p.(type) {
	case plugins.Comfy, plugins.Llama:
	default:
		return errors.New(i18n.T("models.unavailable"))
	}
	var values map[string]string
	var removeID string
	limit := time.Minute
	switch action {
	case ListModels:
	case RemoveModel:
		if !s.canRemoveModel(target) {
			return errors.New(i18n.T("models.protected"))
		}
		removeID = target
	case DownloadModel, SwitchModel:
		if action == SwitchModel {
			if s.ModelShared() {
				return errors.New(i18n.T("models.sharing"))
			}
			if s.secretUnread || (s.Result != nil && s.Result.APIKey != "" && s.Values["api_key"] != s.Result.APIKey) {
				return errors.New(i18n.T("models.credentials"))
			}
			if WebTask(p) && a.FreeTier() && !m.Settings.Risky.FreeWebUI {
				return ErrFreeWebUI
			}
		}
		var err error
		values, err = modelValues(s, target)
		if err != nil {
			return err
		}
		limit = 3 * time.Hour
	default:
		return errors.New(i18n.T("models.invalid"))
	}
	ctx, cancel := context.WithTimeout(m.ctx, limit)
	s.Models.Action, s.Models.cancel, s.Models.Stage, s.Models.Err, s.Models.Notice = action, cancel, "", "", ""
	prior := maps.Clone(s.Values)
	if prior != nil && s.ModelQuant() != "" {
		prior["quant"] = s.ModelQuant()
	}
	spec, settings, lang := s.Spec, m.deploySettings(), m.Lang()
	canRestore := s.Result != nil && !s.ModelPending && prior["repo"] != ""
	current := func() bool {
		return m.ctx.Err() == nil && s.currentGeneration(gen) && s.Phase == PhaseRunning && s.Models.Action == action && m.Account(s.Account) == a
	}
	go func() {
		defer cancel()
		var st *agent.Status
		var result *plugins.Result
		var inv agent.ModelInventory
		var restored bool
		sh, err := m.shellOfGeneration(ctx, s, a, gen)
		if err == nil {
			st, err = agent.GetStatus(ctx, sh)
		}
		if err == nil && values != nil {
			env := m.deploymentEnv(s, a, sh, gen, st)
			env.Spec, env.Settings, env.Lang, env.HFToken = spec, settings, lang, m.HFToken()
			env.Phase = func(stage string) {
				m.Post(func() {
					if current() {
						s.Models.Stage = stage
					}
				})
			}
			begin := func() error {
				ready := make(chan bool, 1)
				m.Post(func() {
					if !current() || ctx.Err() != nil || s.ModelShared() || s.StopPending || a.SignedOut || (WebTask(p) && a.FreeTier() && !m.Settings.Risky.FreeWebUI) {
						ready <- false
						return
					}
					s.ModelPending = true
					m.saveState()
					ready <- true
				})
				select {
				case ok := <-ready:
					if ok {
						return nil
					}
					return errors.New(i18n.T("models.busy"))
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			result, restored, err = runModelDeployment(ctx, p, env, values, prior, action == SwitchModel, canRestore, begin)
		}
		if err == nil || restored {
			probe, stop := context.WithTimeout(ctx, 30*time.Second)
			if fresh, e := m.shellOfGeneration(probe, s, a, gen); e == nil {
				inv, _ = agent.InspectModels(probe, fresh, p.ID(), removeID)
				if state, e := agent.GetStatus(probe, fresh); e == nil {
					st = state
				}
			}
			stop()
		}
		m.Post(func() {
			if !s.currentGeneration(gen) || s.Models.Action != action {
				return
			}
			valid := current()
			s.Models.Action, s.Models.Stage, s.Models.cancel = "", "", nil
			if !valid {
				return
			}
			if st != nil {
				s.Status = st
			}
			if inv.Models != nil {
				s.Models.Inventory, s.Models.Updated = inv, time.Now()
			} else if err == nil {
				s.Models.Inventory, s.Models.Updated = agent.ModelInventory{}, time.Time{}
				s.Models.Err = i18n.T("models.refresh_failed")
			}
			if result != nil && action == SwitchModel {
				if !restored {
					s.Values = values
				}
				s.ModelPending, s.Result = false, result
				m.saveState()
				m.restoreForwards(s, a, gen)
				for _, f := range s.Forwards {
					if !f.Extra && f.Port.Kind.HTTP() {
						m.RetryForward(s, f)
					}
				}
			}
			if err != nil {
				s.Models.Err = errText(err)
				if restored {
					s.Models.Err = i18n.F("models.restored", s.Models.Err)
				}
				if s.ModelPending {
					s.Models.Err = i18n.T("models.pending") + " " + s.Models.Err
				}
			} else if inv.Models != nil || result != nil {
				switch action {
				case SwitchModel:
					s.Models.Notice = i18n.F("models.switched", result.Model)
				case DownloadModel:
					s.Models.Notice = i18n.F("models.downloaded", result.Model)
				case RemoveModel:
					s.Models.Notice = i18n.T("models.removed")
				}
			}
			if s.Models.Err != "" {
				m.Notify("error", s.Title(), s.Models.Err)
			} else if s.Models.Notice != "" {
				m.Notify("success", s.Title(), s.Models.Notice)
			}
		})
	}()
	return nil
}

// Preflight and download before restarting. A failed download leaves the
// current service untouched. A failed restart gets one recovery attempt.
func runModelDeployment(ctx context.Context, p plugins.Plugin, env *plugins.Env, values, prior map[string]string, change, canRestore bool, begin func() error) (*plugins.Result, bool, error) {
	env.Phase("resolve")
	if _, err := p.Validate(ctx, values, env.HFToken); err != nil {
		return nil, false, err
	}
	deploy := func(v map[string]string, fetch bool) (*plugins.Result, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sh, err := env.Control(ctx)
		if err != nil {
			return nil, err
		}
		env.Values, env.Shell = v, sh
		delete(env.Settings, "download_only")
		if fetch {
			env.Settings["download_only"] = "1"
		}
		return p.Deploy(ctx, env)
	}
	download, err := deploy(values, true)
	if err != nil {
		return nil, false, err
	}
	if !change {
		return download, false, nil
	}
	if q := resultField(download, "quant"); q != "" {
		values["quant"] = q
	}
	if err := begin(); err != nil {
		return nil, false, err
	}
	res, err := deploy(values, false)
	if err == nil {
		return res, false, nil
	}
	if canRestore && ctx.Err() == nil {
		if restored, e := deploy(prior, false); e == nil {
			return restored, true, err
		}
	}
	return nil, false, err
}
