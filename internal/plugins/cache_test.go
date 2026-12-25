package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
)

// Use a temporary runtime, real bash, Python and curl. Git Bash lacks
// flock. Shorten only the post-completion wait, never the transfer.
func runCache(t *testing.T, dir, script string, success bool) string {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	py := os.Getenv("COLAUNCH_TEST_PYTHON")
	if py == "" {
		if runtime.GOOS == "windows" {
			t.Skip("set COLAUNCH_TEST_PYTHON")
		}
		py = "python3"
	}
	// Resolve before entering the shell. An unqualified "python3" would
	// otherwise recursively dispatch to the fixture function of that name.
	py, err = exec.LookPath(py)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "-s")
	cmd.WaitDelay = 2 * time.Second // a timed-out child may still hold a copy of stdout
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NO_PROXY=*", "no_proxy=*", "PY="+filepath.ToSlash(py))
	cmd.Stdin = strings.NewReader(`
python3() { command "$PY" "$@"; }
command -v flock >/dev/null || flock() { :; }
sleep() { if [ "$1" != 120 ]; then command sleep 0.25 >/dev/null 2>&1; fi; }
export COLAUNCH_HOME=home COLAUNCH_BUSY=busy COLAUNCH_PLUGIN_DIR=plugin
mkdir -p home plugin
` + script)
	out, err := cmd.CombinedOutput()
	if (err == nil) != success || ctx.Err() != nil {
		t.Fatalf("bash: %v\n%s", err, out)
	}
	return string(out)
}

func TestCacheDownloadOnly(t *testing.T) {
	const model = "0123456789"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(model)))
	var requests, resumed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Range") == "bytes=4-" {
			resumed.Add(1)
		}
		if r.URL.Path == "/fail" {
			w.Write([]byte("short"))
			return
		}
		http.ServeContent(w, r, "file", time.Time{}, strings.NewReader(model))
	}))
	defer srv.Close()
	shared := strings.NewReplacer("'=https'", "'=http'", "Path('/content/drive')", "Path('drive')", "mount.is_mount()", "mount.is_dir()").Replace(cacheScript)
	for _, tc := range []struct{ prefix, script, root, file string }{
		{"C", comfyScript, "home/comfy/ComfyUI/models/", "diffusion_models/colaunch/a__b/model.gguf"},
		{"L", llamaScript, "home/models/a__b/", "sub/model.gguf"},
	} {
		t.Run(tc.prefix, func(t *testing.T) {
			dir := t.TempDir()
			dest := filepath.Join(dir, tc.root, tc.file)
			write := func(path, data string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			deployment := filepath.Join(dir, "home/comfy/ComfyUI/user/default/colaunch.json")
			write(deployment, "active")
			remote := filepath.Join(dir, "drive/MyDrive/Colaunch-cache-v1", sum)
			write(remote, "untrusted!")
			write(dest, "damaged!!!")
			write(dest+".sha256", sum)
			write(dest+".part", model[:4])
			run := func(url, hash, drive string, ok bool) {
				t.Helper()
				write(filepath.Join(dir, "plugin/complete"), "stale")
				write(filepath.Join(dir, "token"), "fixture")
				vars := fmt.Sprintf(`export %[1]s_DOWNLOAD_ONLY=1 %[1]s_DRIVE_CACHE=%[2]s %[1]s_HF_TOKEN_FILE=token L_REPO=a/b
export %[1]s_DOWNLOADS='%[3]s %[4]s 10 %[5]s -'
`, tc.prefix, drive, srv.URL+url, hash, tc.file)
				out := runCache(t, dir, vars+shared+tc.script, ok)
				if strings.Contains(out, "@@PHASE start") || strings.Contains(out, "@@PHASE install") || strings.Contains(out, "@@PHASE llama") {
					t.Fatal(out)
				}
				if _, err := os.Stat(filepath.Join(dir, "token")); !os.IsNotExist(err) {
					t.Fatal("token left behind")
				}
				if b, err := os.ReadFile(filepath.Join(dir, "plugin/complete")); (err == nil) != ok || len(b) != 0 {
					t.Fatalf("completion: %q, %v", b, err)
				}
				if b, _ := os.ReadFile(deployment); string(b) != "active" {
					t.Fatal("overwrote deployment")
				}
				if b, _ := os.ReadFile(dest); ok && string(b) != model {
					t.Fatalf("model: %q", b)
				}
			}
			requests.Store(0)
			resumed.Store(0)
			run("/file", sum, "1", true)
			write(dest+".sha256", "stale")
			run("/file", sum, "0", true)
			if b, _ := os.ReadFile(dest + ".sha256"); strings.TrimSpace(string(b)) != sum {
				t.Fatal("did not repair sidecar")
			}
			write(dest, "damaged!!!")
			run("/file", sum, "1", true)
			if resumed.Load() != 1 || requests.Load() != 1 {
				t.Fatalf("requests %d resumed %d", requests.Load(), resumed.Load())
			}
			run("/file", "-", "1", true)
			run("/file", "-", "1", true)
			write(dest, "damaged!!!")
			run("/file", "-", "1", true)
			if requests.Load() != 3 {
				t.Fatalf("weak cache: %d requests", requests.Load())
			}
			run("/fail", strings.Repeat("1", 64), "0", false)
			if b, _ := os.ReadFile(dest); string(b) != model {
				t.Fatal("failed transfer overwrote previous model")
			}
		})
	}
}

// Exercise the installer with local repositories, pip and torch stand-ins.
// Only the temporary fixture has files written by these commands.
func TestCacheComfyInstall(t *testing.T) {
	dir := t.TempDir()
	install, _, _ := strings.Cut(comfyScript, `cache_models "$MODELS"`)
	fixture := `
set -e
export C_HF_TOKEN_FILE='' C_DOWNLOAD_ONLY=0 C_DRIVE_CACHE=0
export C_COMFY_UPSTREAM=app C_COMFY_COMMIT=v1 C_COMFY_TAG=v1 C_GGUF_COMMIT=node C_GGUF_UPSTREAM=gguf
mkdir -p home/comfy/ComfyUI/models home/comfy/ComfyUI/user
printf weights > home/comfy/ComfyUI/models/weights
printf workflow > home/comfy/ComfyUI/user/flow
printf 'class version: cuda="12.0"\nclass cuda:\n    def is_available(): return False\n__version__="2.0"\n' >torch.py
export PYTHONDONTWRITEBYTECODE=1
git() {
  case "$1 $2" in
    '-c advice.detachedHead=false')
      local folder="${!#}"
      mkdir -p "$folder/.git" "$folder/custom_nodes" "$folder/models"
      printf 'torch>=2\nav\naiohttp' > "$folder/requirements.txt"
      echo app >> clones ;;
    'init -q') mkdir -p "$3/.git" ;;
    '-C '*)
      local name=app rev=v1
      if [[ "$2" = *GGUF* ]]; then name=gguf; rev=node; fi
      case "$3" in
        rev-parse) echo "$rev" ;;
        remote) echo "$name" ;;
        fetch) : ;;
        switch) [ "$5" = --detach ] && [ "$6" = FETCH_HEAD ] || return 1
          echo gguf > "$2/requirements.txt"; echo node >> clones ;;
        diff) [ ! -f "$2/damaged" ] ;;
        *) return 1 ;;
      esac ;;
    *) return 1 ;;
  esac
}
python3() {
  case "$1 $2" in
    '-m pip')
      if [ "$3" = list ]; then echo torch==2.0; return; fi
      echo install >> installs
      touch gguf.py av.py aiohttp.py ;;
    *) command "$PY" "$@" ;;
  esac
}
`
	// Run multiple installs in one shell to mutate the actual fingerprint
	// inputs independently of the pinned git revisions.
	runCache(t, dir, fixture+cacheScript+install+`
[ -f "$MODELS/weights" ] && [ -f "$APP/user/flow" ] || exit 2
[ "$(cat "$ROOT/requirements.txt")" = $'av\naiohttp\ngguf' ] || exit 3
install_comfy
[ "$(wc -l < installs)" -eq 1 ] || exit 4
echo 'version.cuda="12.1"' >> torch.py
install_comfy
echo '__version__="2.1"' >> torch.py
install_comfy
echo more >> "$NODE/requirements.txt"
install_comfy
rm gguf.py
install_comfy
[ "$(wc -l < installs)" -eq 5 ] || exit 5
touch "$APP/damaged"
install_comfy
[ "$(wc -l < clones)" -eq 4 ] && [ -f "$MODELS/weights" ] && [ -f "$APP/user/flow" ] || exit 6
cache_finish
`, true)
}

func TestCacheLlamaInstall(t *testing.T) {
	installer, _, _ := strings.Cut(llamaScript, `if [ "$DOWNLOAD_ONLY" != 1 ]; then install_llama`)
	runCache(t, t.TempDir(), `
set -e
export L_HF_TOKEN_FILE='' L_DOWNLOAD_ONLY=0 L_DRIVE_CACHE=0 L_REPO=a/b
`+cacheScript+installer+`
ARCH=x86_64
HARDWARE=cpu1
mkdir -p "$ROOT"
mkdir -p fixture/sub
printf '#!/bin/bash\n[ "$1" = --version ]\n' >fixture/sub/llama-server
printf library >fixture/sub/lib.so
tar czf fixture.tar.gz -C fixture sub
sum="$(python3 -I -c 'import hashlib; print(hashlib.sha256(open("fixture.tar.gz", "rb").read()).hexdigest())')"
cache_file() { echo fetch >> downloads; cp fixture.tar.gz "$4"; }
prebuilt cpu fixture "$sum"
first="$SERVER"
prebuilt cpu fixture "$sum"
[ "$(wc -l < downloads)" -eq 1 ] || exit 2
printf damaged >"$(dirname "$SERVER")/lib.so"
prebuilt cpu fixture "$sum"
[ "$(wc -l < downloads)" -eq 2 ] || exit 3
HARDWARE=cpu2
prebuilt cpu fixture "$sum"
[ "$SERVER" != "$first" ] || exit 4
[ "$(install_dir built-0 v1)" != "$(install_dir built-0 v2)" ] || exit 5
[ "$(install_dir built-0 v1)" != "$(install_dir built-1 v1)" ] || exit 6
cache_finish
`, true)
}

type cacheTransport struct {
	colab.Transport
	commands, script, path, private string
}

func (s *cacheTransport) Run(_ context.Context, command string) (string, int, error) {
	s.commands += command + "\n"
	args := strings.Fields(strings.ReplaceAll(command, "'", ""))
	if len(args) == 4 && args[2] == "private" {
		return agent.PluginDir(args[3]) + "/private/fixture", 0, nil
	}
	return "", 0, nil
}

func (s *cacheTransport) Upload(_ context.Context, path string, data []byte) error {
	if strings.HasSuffix(path, "/hf-token") {
		s.private = path
		return nil
	}
	s.path, s.script = path, string(data)
	return nil
}

func TestCachePrivateFetch(t *testing.T) {
	sh := new(cacheTransport)
	var id string
	env := &Env{Shell: sh, Settings: map[string]string{"download_only": "1"}, HFToken: "fixture-secret", Log: t.Logf,
		ReadWaitStatus: func(_ context.Context, plugin, nonce string) (colab.WaitStatus, error) {
			id = plugin
			return colab.WaitStatus{Nonce: nonce, State: "ready", UpdatedAt: time.Now().Unix()}, nil
		},
	}
	for range 2 {
		previous := id
		vars := map[string]string{"HF_ENDPOINT": "https://huggingface.co"}
		if err := deployBuiltin(t.Context(), env, "llama", "L", vars, llamaScript, "false"); err != nil {
			t.Fatal(err)
		}
		if previous == id || !strings.HasPrefix(id, "model-fetch-") || sh.private != agent.PluginDir(id)+"/private/fixture/hf-token" || strings.Contains(sh.script, env.HFToken) || !strings.Contains(sh.script, sh.private) {
			t.Fatalf("fetch %q after %q, private %q", id, previous, sh.private)
		}
	}
	if completeShards([]string{"model-00001-of-00002.gguf"}) || completeShards([]string{"a-00002-of-00002.gguf", "a-00002-of-00002.gguf"}) {
		t.Fatal("accepted incomplete shard set")
	}
}

func TestCacheDeploy(t *testing.T) {
	fakeHF(t)
	var status agent.Status
	if err := json.Unmarshal([]byte(`{"gpus":[{"memory_total_mb":40000}]}`), &status); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		plugin     Plugin
		repo, file string
	}{
		{Comfy{}, "city96/Qwen-Image-gguf:Q4_K_M", "diffusion_models/colaunch/city96__Qwen-Image-gguf"},
		{Llama{}, "Qwen/Qwen2.5-7B-Instruct-GGUF", "00002-of-00002.gguf - 689900000"},
	} {
		sh := new(cacheTransport)
		var id string
		env := &Env{Shell: sh, Status: &status, Values: map[string]string{"repo": tc.repo, "api_key": "never-export"},
			Settings: map[string]string{"download_only": "1", "drive_cache": "1"}, Log: t.Logf, Phase: func(string) {},
			ReadWaitStatus: func(_ context.Context, plugin, nonce string) (colab.WaitStatus, error) {
				id = plugin
				return colab.WaitStatus{Nonce: nonce, State: "ready", UpdatedAt: time.Now().Unix()}, nil
			},
		}
		result, err := tc.plugin.Deploy(context.Background(), env)
		if err != nil {
			t.Fatal(err)
		}
		check := base64.StdEncoding.EncodeToString([]byte("test -f " + agent.PluginDir(id) + "/complete"))
		if !strings.HasPrefix(id, "model-fetch-") || sh.path != agent.PluginDir(id)+"/run.sh" || !strings.Contains(sh.commands, check) || !strings.Contains(sh.commands, " stop "+id) || strings.Contains(sh.commands, " stop "+tc.plugin.ID()) {
			t.Fatal(sh.commands)
		}
		if !strings.Contains(sh.script, tc.file) || strings.Contains(sh.script, "never-export") || len(result.Ports) != 0 || result.Model == "" || len(result.Info) < 2 {
			t.Fatalf("unexpected fetch for %s: %+v", tc.repo, result)
		}
	}
}
