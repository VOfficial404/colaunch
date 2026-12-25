package core

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"colaunch/internal/plugins"
)

func TestPluginSecretLifecycle(t *testing.T) {
	dir, store := t.TempDir(), mapSecrets{}
	m := New(dir, store)
	defer m.Close()
	const id = "private-test"
	p := &plugins.ScriptPlugin{Manifest: plugins.Manifest{ID: id, Fields: []plugins.Field{{Key: "old", Kind: plugins.FieldPassword}}}}
	if err := plugins.Register(p); err != nil {
		t.Fatal(err)
	}
	defer plugins.Unregister(id)
	s := &Session{Phase: PhaseRunning, sessionRecord: sessionRecord{ID: "one", Plugin: id,
		Values: map[string]string{"old": "original-session", "name": "public-name"}}}
	m.Sessions = []*Session{s}
	m.Settings.Deploy.Values[id] = map[string]string{"old": "original-preset"}
	m.SaveSettings()
	m.saveState()
	p.Manifest.Fields = []plugins.Field{{Key: "old", Kind: plugins.FieldText}, {Key: "new", Kind: plugins.FieldPassword}}
	s.Values["new"] = "second-session"
	m.Settings.Deploy.Values[id]["new"] = "second-preset"
	m.saveState()
	m.SaveSettings()
	check := func() {
		t.Helper()
		for _, f := range []string{"state.json", "settings.json"} {
			for _, secret := range []string{"original-session", "second-session", "original-preset", "second-preset"} {
				if fileHas(t, filepath.Join(dir, f), secret) {
					t.Fatalf("credential leaked in %s", f)
				}
			}
		}
	}
	check()
	plugins.Unregister(id)
	m.saveState()
	m.SaveSettings()
	check()
	// Simulate a settings file from before field names were remembered.
	if err := writeJSON(filepath.Join(dir, "settings.json"), defaultSettings()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		restored := New(dir, store)
		v := restored.Sessions[0].Values
		if v["old"] != "original-session" || v["new"] != "second-session" || v["name"] != "public-name" {
			t.Fatal("session values were lost")
		}
		if strings.Contains(restored.redact(v["old"]), v["old"]) {
			t.Fatal("notice exposed an uninstalled plugin's password")
		}
		delete(v, "old") // A partial update still preserves old credentials.
		restored.saveState()
		restored.SaveSettings()
		restored.Close()
		check()
	}
	if string(store[settingSecretKey(id, "old")]) != "original-preset" || string(store[settingSecretKey(id, "new")]) != "second-preset" {
		t.Fatal("preset credentials were lost")
	}
}

type lockedStore struct {
	mapSecrets
	locked bool
}

func (s *lockedStore) Get(k string) ([]byte, error) {
	if s.locked {
		return nil, errors.New("locked")
	}
	return s.mapSecrets.Get(k)
}

func (s *lockedStore) Set(k string, v []byte) error {
	if s.locked {
		return errors.New("locked")
	}
	return s.mapSecrets.Set(k, v)
}

func TestSecretWriteFailureNeverFallsBackToPlaintext(t *testing.T) {
	store := &lockedStore{mapSecrets{}, true}
	m := New(t.TempDir(), store)
	defer m.Close()
	values := map[string]string{"api_key": "private-value"}
	m.Settings.Deploy.Values["llama"] = values
	m.Sessions = []*Session{{Phase: PhaseRunning, sessionRecord: sessionRecord{ID: "one", Plugin: "llama", Values: values}}}
	m.SaveSettings()
	m.saveState()
	for _, f := range []string{"settings.json", "state.json"} {
		if fileHas(t, filepath.Join(m.Dir, f), "private-value") {
			t.Fatalf("failed write leaked credential to %s", f)
		}
	}
	store.locked = false
	m.SaveSettings()
	m.saveState()
	r := New(m.Dir, store)
	defer r.Close()
	if r.Settings.Deploy.Values["llama"]["api_key"] != "private-value" || r.Sessions[0].Values["api_key"] != "private-value" {
		t.Fatal("credentials did not survive retry")
	}
}

func TestUnreadSessionBundleSurvivesSave(t *testing.T) {
	dir := t.TempDir()
	const bundle = `{"values":{"unknown":"previous-password"},"api_key":"previous-api"}`
	store := &lockedStore{mapSecrets{sessionSecretKey("one"): []byte(bundle), settingSecretKey("llama", "api_key"): []byte("saved-preset")}, true}
	path := filepath.Join(dir, "state.json")
	if err := writeJSON(path, stateFile{Sessions: []sessionRecord{{ID: "one", Plugin: "llama", Result: &plugins.Result{}}}}); err != nil {
		t.Fatal(err)
	}
	m := New(dir, store)
	defer m.Close()
	m.Sessions[0].Values = map[string]string{"api_key": "new-password"}
	m.Settings.Deploy.Values["llama"] = map[string]string{"repo": "a/b", "api_key": ""}
	m.saveState()
	if string(store.mapSecrets[sessionSecretKey("one")]) != bundle || fileHas(t, path, "new-password") {
		t.Fatal("an unread bundle was overwritten or a new password leaked")
	}
	store.locked = false
	m.SaveSettings()
	m.saveState()
	r := New(dir, store)
	defer r.Close()
	s := r.Sessions[0]
	if s.Values["unknown"] != "previous-password" || s.Values["api_key"] != "new-password" || s.Result.APIKey != "previous-api" || r.Settings.Deploy.Values["llama"]["api_key"] != "saved-preset" {
		t.Fatal("credentials were lost after unlocking")
	}
	if fileHas(t, path, "previous-") || fileHas(t, path, "new-password") {
		t.Fatal("unlocking leaked credentials")
	}
}
