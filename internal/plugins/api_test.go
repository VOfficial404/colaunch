package plugins

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestPortAPIBase(t *testing.T) {
	const origin = "https://models.example.test:8443"
	for _, tc := range []struct {
		kind       PortKind
		path, want string
	}{
		{PortComfy, "/", origin}, {PortOpenAI, "/ui/", origin + "/v1"},
		{PortAPI, "", origin}, {PortAPI, "/api/v2/", origin + "/api/v2"},
		{PortWeb, "/page?session=private", origin}, {PortTCP, "", ""}, {"unknown", "/", ""},
	} {
		p := Port{Kind: tc.kind, Path: tc.path}
		if got := p.APIBase(origin + "/"); got != tc.want || tc.kind.HTTP() != (tc.want != "") {
			t.Errorf("%+v: got %q, want %q", p, got, tc.want)
		}
	}
	p := Port{Kind: PortAPI, Path: "/api"}
	for _, raw := range []string{"", "//host", "http://", "file:///tmp", "https://user@example.org", origin + "/page", origin + "?foo=1"} {
		if got := p.APIBase(raw); got != "" {
			t.Errorf("invalid origin %q accepted", raw)
		}
	}
}

func TestNativeAPIManifest(t *testing.T) {
	p := testPack()
	p.Manifest.Fields = append(p.Manifest.Fields, Field{Key: "service_key", Kind: FieldPassword})
	port := Port{Name: "Vector API", Remote: 8300, Local: 8301, Kind: PortAPI, Path: "/api/v2", BearerField: "service_key"}
	p.Manifest.Ports = []Port{port}
	parsed, err := Parse(mustJSON(t, p))
	if err != nil || parsed.Manifest.Ports[0] != port {
		t.Fatalf("native API declaration lost on import: %v", err)
	}
	for _, path := range []string{"v1", "//host", "/..", "/%2e%2e/private", "/a\\b", "/v1#x", "/a?k=v", "/%00", "/%0D", "/base path"} {
		p.Manifest.Ports[0].Path = path
		if err := ValidateTask(p.Manifest, p.Script); !errors.Is(err, ErrInvalid) || p.Manifest.Ports[0].APIBase("http://localhost") != "" {
			t.Errorf("unsafe base %q", path)
		}
	}
	for _, change := range []func(*Manifest){
		func(m *Manifest) { m.Ports[0].Kind = PortTCP },
		func(m *Manifest) { m.Ports[0].BearerField = "model" },
		func(m *Manifest) { m.Ports[0].BearerField = "missing" },
		func(m *Manifest) { m.Fields[2].Default = "embedded" },
		func(m *Manifest) { m.ModelField = "service_key" },
	} {
		m := cloneManifest(parsed.Manifest)
		change(&m)
		if !errors.Is(ValidateTask(m, p.Script), ErrInvalid) {
			t.Error("unsafe credential mapping accepted")
		}
	}
}

func TestHandwrittenPluginsUseImportValidation(t *testing.T) {
	for id, manifest := range map[string]string{
		"gw-8010": `{}`, "domain-a": `{}`, "share-8123": `{}`,
		"reserved": `{"ports":[{"kind":"api","remote":8080}]}`,
		"unknown":  `{"ports":[{"kind":"gateway","remote":9000}]}`,
		"leak":     `{"fields":[{"key":"pass","kind":"password"}],"model_field":"pass"}`,
	} {
		dir := filepath.Join(t.TempDir(), id)
		writePlugin(t, dir, manifest, map[string]string{"run.sh": "echo ok\n"})
		if _, err := LoadScriptPlugin(dir); !errors.Is(err, ErrInvalid) {
			t.Errorf("unexpected load result for %s: %v", id, err)
		}
	}
}
