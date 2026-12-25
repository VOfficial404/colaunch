// Package core is Colaunch without its interface: the accounts, the
// runtimes it assigned and what runs on them, and the limits on what they
// cost. Its state changes on the main thread only, through Manager.Post, so
// that the view reads it without locks.
package core

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/google"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

// Secrets keeps what shouldn't sit in a file: the system's keychain in the
// app, a map in tests.
type Secrets interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// Settings are the app's settings.
type Settings struct {
	// Language is "", following the system, "en", "zh-Hans" or "zh-Hant".
	Language string `json:"language"`
	// Theme is "system", "light" or "dark".
	Theme string `json:"theme"`
	// Background is enabled by default, including for settings saved before it existed.
	Background *bool `json:"background,omitempty"`
	// AutoUpdateCheck checks for updates in the background; nil is on.
	AutoUpdateCheck *bool `json:"auto_update_check,omitempty"`
	// OAuth is the client accounts sign in with.
	OAuth google.Client `json:"oauth"`
	// HFEndpoint is Hugging Face's address, for mirrors.
	HFEndpoint string `json:"hf_endpoint,omitempty"`
	// LlamaCUDAURL is where prebuilt llama.cpp for CUDA downloads from.
	LlamaCUDAURL string `json:"llama_cuda_url,omitempty"`
	DriveCache   bool   `json:"drive_cache,omitempty"`
	// ActiveAccount is the email of the account new runtimes go to.
	ActiveAccount string `json:"active_account"`
	// MaxAttempts is how many times to assign a GPU before giving up
	// waiting for one with enough memory.
	MaxAttempts int `json:"max_attempts"`
	// KeepFailed keeps a runtime whose plugin failed, to look into it,
	// instead of giving it back.
	KeepFailed bool `json:"keep_failed"`
	// Deploy is the deploy form as it was last.
	Deploy DeployForm `json:"deploy"`
	// SecretFields remembers password field names across plugin changes.
	SecretFields map[string][]string `json:"secret_fields,omitempty"`
	// Notifications are where notices go; their secrets are in Secrets.
	Notifications Notifications `json:"notifications"`
	// Risky are features that make Colab likelier to end runtimes or
	// restrict the account; all off, as in settings saved before them.
	Risky Risky `json:"risky"`
}

// Risky are the features the settings' "Risky features" turn on. None
// breaks Colab's rules by itself, but each makes it likelier that Colab
// ends a runtime or restricts the account (docs/risky.md).
type Risky struct {
	// PublicLinks lets a runtime's web, OpenAI and ComfyUI ports be
	// reached from the internet, through a Cloudflare quick tunnel.
	PublicLinks bool `json:"public_links"`
	// FastGrab lowers the least wait between rounds of grabbing from
	// MinRetrySeconds to FastRetrySeconds.
	FastGrab bool `json:"fast_grab"`
	// FreeWebUI lets an account on the free tier deploy tasks used
	// through a web page, as ComfyUI.
	FreeWebUI bool `json:"free_web_ui"`
	// Domains are the user's own hostnames ports can be published on,
	// through named Cloudflare Tunnels, while PublicLinks is on; their
	// tokens are in Secrets.
	Domains []DomainConfig `json:"domains,omitempty"`
}

// The least wait between rounds of grabbing, in seconds: normally, and
// with Risky.FastGrab.
const (
	MinRetrySeconds  = 10
	FastRetrySeconds = 3
)

// MinRetry is the least wait between rounds of grabbing the settings
// allow, in seconds.
func (s Settings) MinRetry() float64 {
	if s.Risky.FastGrab {
		return FastRetrySeconds
	}
	return MinRetrySeconds
}

func (s Settings) BackgroundEnabled() bool {
	return s.Background == nil || *s.Background
}

// AutoUpdateChecks reports whether the app checks for updates by itself.
func (s Settings) AutoUpdateChecks() bool {
	return s.AutoUpdateCheck == nil || *s.AutoUpdateCheck
}

// DeployForm is what the Deploy page asks.
type DeployForm struct {
	Plugin string                       `json:"plugin"`
	Values map[string]map[string]string `json:"values"`
	Machine
	Guards
}

// Machine is the hardware asked for.
type Machine struct {
	// Variant is "cpu", "gpu" or "tpu".
	Variant     string `json:"variant"`
	Accelerator string `json:"accelerator"`
	HighMem     bool   `json:"high_mem"`
	// MinVRAM is the least GPU memory to keep a runtime, in GB: a
	// runtime with less is given back and another assigned, as A100s come
	// with 40 or 80.
	MinVRAM float64 `json:"min_vram"`
	// Fallbacks are accelerators to ask for, in order, when Accelerator
	// isn't available.
	Fallbacks []string `json:"fallbacks,omitempty"`
	// Grab keeps asking, round after round, until a runtime is assigned.
	Grab bool `json:"grab"`
	// RetrySeconds is the wait between rounds while grabbing.
	RetrySeconds float64 `json:"retry_seconds"`
	// MaxWait gives up grabbing after so many minutes, 0 for never.
	MaxWait float64 `json:"max_wait"`
}

// Candidates are the accelerators to ask for, in order.
func (m Machine) Candidates() []string {
	first := m.Spec().Accelerator
	out := []string{first}
	if first == "NONE" {
		return out
	}
	for _, f := range m.Fallbacks {
		if f != "" && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// Spec is the Colab spec of the machine.
func (m Machine) Spec() colab.Spec {
	s := colab.Spec{Variant: colab.CPU, Accelerator: "NONE", Shape: colab.Standard}
	switch m.Variant {
	case "gpu":
		s.Variant = colab.GPU
		s.Accelerator = m.Accelerator
	case "tpu":
		s.Variant = colab.TPU
		s.Accelerator = m.Accelerator
	}
	if s.Accelerator == "" {
		s.Accelerator = "NONE"
	}
	if m.HighMem {
		s.Shape = colab.HighMem
	}
	return s
}

// Guards are the limits on what a runtime costs. Zero turns one off.
type Guards struct {
	// StopAfter stops the runtime this many minutes after it starts.
	StopAfter float64 `json:"stop_after"`
	// IdleStop stops it after this many minutes without use.
	IdleStop float64 `json:"idle_stop"`
	// SpendCap stops it once the account has spent this many compute
	// units since it started.
	SpendCap float64 `json:"spend_cap"`
	// BalanceFloor stops it once the account's balance is down to this.
	BalanceFloor float64 `json:"balance_floor"`
}

// Any reports whether any guard is on.
func (g Guards) Any() bool {
	return g.StopAfter > 0 || g.IdleStop > 0 || g.SpendCap > 0 || g.BalanceFloor > 0
}

func defaultSettings() Settings {
	return Settings{
		Theme:       "system",
		MaxAttempts: 6,
		Deploy: DeployForm{
			Plugin:  "llama",
			Values:  map[string]map[string]string{},
			Machine: Machine{Variant: "gpu", Accelerator: "T4", RetrySeconds: 30},
			Guards:  Guards{IdleStop: 30, StopAfter: 240},
		},
	}
}

// accountRecord is an account as it's kept; its refresh token is in
// Secrets.
type accountRecord struct {
	Email   string    `json:"email"`
	Name    string    `json:"name"`
	Picture string    `json:"picture"`
	Added   time.Time `json:"added"`
}

// sessionRecord is a session as it's kept, to find its runtime again
// after the app restarts.
type sessionRecord struct {
	ID          string `json:"id"`
	RuntimeID   string `json:"runtime_id"`
	StopPending bool   `json:"stop_pending,omitempty"`
	// A service restart interrupted by app exit must not re-advertise a stale model.
	ModelPending bool              `json:"model_pending,omitempty"`
	Account      string            `json:"account"`
	Spec         colab.Spec        `json:"spec"`
	Plugin       string            `json:"plugin"`
	Values       map[string]string `json:"values"`
	Guards       Guards            `json:"guards"`
	Created      time.Time         `json:"created"`
	StartBalance float64           `json:"start_balance"`
	BalanceKnown bool              `json:"balance_known,omitempty"`
	Result       *plugins.Result   `json:"result,omitempty"`
	Extra        []plugins.Port    `json:"extra_ports,omitempty"`
	VRAM         int64             `json:"vram_mb"`
	GPUName      string            `json:"gpu_name"`
}

type stateFile struct {
	Accounts []accountRecord `json:"accounts"`
	Sessions []sessionRecord `json:"sessions"`
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// The values of password fields, as the llama plugin's API key, are kept in
// Secrets, not in settings.json or state.json: a plugin's, as last typed,
// under "plugin/<plugin>/<field>"; a session's together under
// "session/<id>".

func settingSecretKey(plugin, field string) string { return "plugin/" + plugin + "/" + field }

func sessionSecretKey(id string) string { return "session/" + id }

// passwordFields are the keys of a plugin's password fields, none for a
// plugin that isn't loaded.
func passwordFields(plugin string) []string {
	p := plugins.Get(plugin)
	if p == nil {
		return nil
	}
	var keys []string
	for _, f := range p.Fields() {
		if f.Kind == plugins.FieldPassword {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

// putSecret keeps value under key, writing only when it changed, and
// deletes the key for an empty value.
func putSecret(sec Secrets, key string, value []byte) error {
	old, _ := sec.Get(key)
	if len(value) == 0 {
		if len(old) == 0 {
			return nil
		}
		return sec.Delete(key)
	}
	if string(old) == string(value) {
		return nil
	}
	return sec.Set(key, value)
}

// splitSecret takes the password fields out of a copy of values.
func splitSecret(keys []string, values map[string]string) (public, secret map[string]string) {
	if values == nil {
		return nil, nil
	}
	public = make(map[string]string, len(values))
	for k, v := range values {
		public[k] = v
	}
	for _, k := range keys {
		if v, ok := public[k]; ok {
			delete(public, k)
			if v != "" {
				if secret == nil {
					secret = map[string]string{}
				}
				secret[k] = v
			}
		}
	}
	return public, secret
}

// settingsToSave returns the settings as settings.json keeps them, without
// password values, which it keeps in Secrets.
func (m *Manager) settingsToSave() Settings {
	out := m.Settings
	out.Deploy.Values = make(map[string]map[string]string, len(m.Settings.Deploy.Values))
	for plugin, values := range m.Settings.Deploy.Values {
		keys := m.rememberFields(plugin)
		public, secret := splitSecret(keys, values)
		out.Deploy.Values[plugin] = public
		for _, k := range keys {
			key := settingSecretKey(plugin, k)
			if v, present := values[k]; !present || v == "" && !m.presetLoaded[key] {
				continue
			}
			if err := putSecret(m.Secrets, key, []byte(secret[k])); err != nil {
				m.secretWarning()
				continue
			}
			m.presetLoaded[key] = secret[k] != ""
		}
	}
	out.SecretFields = m.Settings.SecretFields
	out.Notifications.Channels = m.channelsToSave()
	out.Risky.Domains = m.domainsToSave()
	return out
}

// loadSettingSecrets puts the password values kept in Secrets back in the
// settings, and reports whether settings.json had any, written before
// they were kept apart, to write it again without them.
func (m *Manager) loadSettingSecrets() (plain bool) {
	m.presetLoaded = map[string]bool{}
	m.rememberPluginFields()
	for id, fields := range m.Settings.SecretFields {
		for _, k := range fields {
			if m.Settings.Deploy.Values[id][k] != "" {
				plain = true
			}
		}
	}
	for _, p := range plugins.All() {
		for _, k := range passwordFields(p.ID()) {
			values := m.Settings.Deploy.Values[p.ID()]
			if v := values[k]; v != "" {
				plain = true
				continue
			}
			b, err := m.Secrets.Get(settingSecretKey(p.ID(), k))
			if err != nil || len(b) == 0 {
				continue
			}
			if values == nil {
				values = map[string]string{}
				m.Settings.Deploy.Values[p.ID()] = values
			}
			values[k] = string(b)
			m.presetLoaded[settingSecretKey(p.ID(), k)] = true
		}
	}
	if m.loadChannelSecrets() {
		plain = true
	}
	if m.loadDomainSecrets() {
		plain = true
	}
	return plain
}

// sessionSecret is what a session keeps in Secrets.
type sessionSecret struct {
	Values map[string]string `json:"values,omitempty"`
	APIKey string            `json:"api_key,omitempty"`
}

// Reloads can add password fields but cannot declassify existing values.
func (m *Manager) rememberFields(id string, keys ...string) []string {
	if m.Settings.SecretFields == nil {
		m.Settings.SecretFields = map[string][]string{}
	}
	fields := m.Settings.SecretFields[id]
	for _, k := range append(passwordFields(id), keys...) {
		if !slices.Contains(fields, k) {
			fields = append(fields, k)
		}
	}
	if len(fields) != 0 {
		m.Settings.SecretFields[id] = fields
	}
	return fields
}

func (m *Manager) rememberPluginFields() {
	for _, p := range plugins.All() {
		m.rememberFields(p.ID())
	}
}

func (m *Manager) secretWarning() {
	msg := i18n.T("secrets.unavailable")
	log.Print(msg)
	m.Notify("error", i18n.T("secrets.title"), msg)
}

// Strip credentials even when the store cannot be read. Never replace
// an unread bundle with a partial set of values.
func (m *Manager) recordToSave(s *Session) sessionRecord {
	if s.secretUnread {
		m.loadSessionSecrets(s)
	}
	r := s.sessionRecord
	s.secretFields = m.rememberFields(r.Plugin, s.secretFields...)
	var sec sessionSecret
	r.Values, sec.Values = splitSecret(s.secretFields, r.Values)
	if r.Result != nil {
		res := *r.Result
		sec.APIKey, res.APIKey = res.APIKey, ""
		r.Result = &res
	}
	// Session credentials expire together when the session ends. A partial
	// result or a plugin dropping a field must not erase the previous value.
	for k, v := range s.savedSecret.Values {
		if sec.Values == nil {
			sec.Values = map[string]string{}
		}
		if sec.Values[k] == "" {
			sec.Values[k] = v
		}
	}
	if sec.APIKey == "" {
		sec.APIKey = s.savedSecret.APIKey
	}
	if r.ID == "" || s.secretUnread || len(sec.Values) == 0 && sec.APIKey == "" {
		return r
	}
	b, _ := json.Marshal(sec)
	if err := putSecret(m.Secrets, sessionSecretKey(r.ID), b); err != nil {
		m.secretWarning()
	} else {
		s.savedSecret = sec
	}
	return r
}

// loadSessionSecrets restores the bundle and detects legacy plaintext.
func (m *Manager) loadSessionSecrets(s *Session) (plain bool) {
	var sec sessionSecret
	if s.ID != "" {
		b, err := m.Secrets.Get(sessionSecretKey(s.ID))
		s.secretUnread = err != nil || len(b) > 0 && json.Unmarshal(b, &sec) != nil
		if s.secretUnread {
			sec = sessionSecret{}
			m.secretWarning()
		}
	}
	s.savedSecret = sec
	var keys []string
	for k := range sec.Values {
		keys = append(keys, k)
	}
	s.secretFields = m.rememberFields(s.Plugin, keys...)
	for _, k := range s.secretFields {
		if s.Values[k] != "" {
			plain = true
		}
	}
	for k, v := range sec.Values {
		if s.Values == nil {
			s.Values = map[string]string{}
		}
		if s.Values[k] == "" {
			s.Values[k] = v
		}
	}
	if s.Result != nil {
		if s.Result.APIKey != "" {
			plain = true
		} else {
			s.Result.APIKey = sec.APIKey
		}
	}
	return plain
}
