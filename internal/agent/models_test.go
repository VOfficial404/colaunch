package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"colaunch/internal/colab"
)

// Keep all fixture files in a throwaway runtime. Execute the actual script
// uploaded by InspectModels with the arguments extracted from its command.
type modelRuntime struct {
	colab.Transport
	home, py string
}

func (m *modelRuntime) Upload(_ context.Context, name string, data []byte) error {
	if name != Home+"/models.py" {
		return fmt.Errorf("unexpected upload")
	}
	return os.WriteFile(filepath.Join(m.home, "models.py"), data, 0600)
}
func (m *modelRuntime) Run(ctx context.Context, cmd string) (string, int, error) {
	parts := strings.Fields(cmd)
	if len(parts) != 5 || parts[0] != "python3" || parts[1] != "-I" || parts[2] != Home+"/models.py" {
		return "", 1, fmt.Errorf("unexpected command")
	}
	run := exec.CommandContext(ctx, m.py, "-I", filepath.Join(m.home, "models.py"), parts[3], strings.Trim(parts[4], "'"))
	b, err := run.CombinedOutput()
	return string(b), run.ProcessState.ExitCode(), err
}

func TestModelInventoryAndSafeDeletion(t *testing.T) {
	for plugin, root := range map[string]string{"llama": "models", "comfyui": "comfy/ComfyUI/models/diffusion_models/colaunch"} {
		t.Run(plugin, func(t *testing.T) {
			m := &modelRuntime{home: t.TempDir(), py: python(t)}
			dir := filepath.Join(m.home, root, "org__sample", "sub")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			put := func(name, body string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const first = "model-Q4_K_M-00001-of-00002.gguf"
			const last = "model-Q4_K_M-00002-of-00002.gguf"
			for _, name := range []string{first, last, first + ".sha256", "mmproj-Q4_K_M.gguf", "unfinished-Q8_0.gguf", "unfinished-Q8_0.gguf.part", "a-Q3_K_M-00001-of-00003.gguf", "keep.txt"} {
				put(name, "12345")
			}
			_ = os.Symlink(filepath.Join(dir, "keep.txt"), filepath.Join(dir, "symlink-Q6_K.gguf"))
			inspect := func(id string, ok bool) ModelInventory {
				i, err := InspectModels(t.Context(), m, plugin, id)
				if (err == nil) != ok {
					t.Fatalf("inventory ok=%t got %v, %v", ok, i, err)
				}
				return i
			}
			before := inspect("", true)
			if len(before.Models) != 1 || before.Truncated {
				t.Fatalf("snapshot %+v", before)
			}
			row := before.Models[0]
			if row.Size != 10 || row.Parts != 2 || row.Name != first || row.Directory != "org__sample" {
				t.Fatalf("wrong grouping %+v", row)
			}
			put(last, "changed")
			inspect(row.ID, false)
			fresh := inspect("", true)
			if len(fresh.Models) != 1 || fresh.Models[0].ID == row.ID {
				t.Fatal("stale selection survived")
			}
			if got := inspect(fresh.Models[0].ID, true); len(got.Models) != 0 {
				t.Fatal(got)
			}
			for _, name := range []string{first, last, first + ".sha256"} {
				if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
					t.Fatalf("left %q", name)
				}
			}
			for _, name := range []string{"keep.txt", "mmproj-Q4_K_M.gguf", "unfinished-Q8_0.gguf", "a-Q3_K_M-00001-of-00003.gguf"} {
				if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestModelInventoryUntrustedSelection(t *testing.T) {
	for _, tc := range [][2]string{{"other", ""}, {"llama", "../file"}, {"comfyui", "a'; true"}, {"llama", strings.Repeat("f", 65)}} {
		if _, err := InspectModels(t.Context(), nil, tc[0], tc[1]); err == nil {
			t.Fatal("accepted untrusted input")
		}
	}
	m := &modelRuntime{home: t.TempDir(), py: python(t)}
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(m.home, "models")); err == nil {
		if data, err := InspectModels(t.Context(), m, "llama", ""); err == nil {
			b, _ := json.Marshal(data)
			t.Fatalf("followed symlink %s", b)
		}
	}
}
