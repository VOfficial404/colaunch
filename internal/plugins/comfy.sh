# ComfyUI installer, appended to cache.sh by deployBuiltin.
set -uo pipefail
phase() { echo "@@PHASE $1@@"; }
die() { echo "ERROR: $*"; exit 1; }
cache_begin "$C_HF_TOKEN_FILE" "$C_DOWNLOAD_ONLY" "$C_DRIVE_CACHE"
ROOT="$COLAUNCH_HOME/comfy"
APP="$ROOT/ComfyUI"
MODELS="$APP/models"
NODE="$APP/custom_nodes/ComfyUI-GGUF"
STAMP="$ROOT/.packages-v2"

# Validate tracked files as well as HEAD. Stage replacements before moving
# the old tree, which may contain models from a download-only run.
git_at() {
  local dir="$1" url="$2" ref="$3" commit="$4" stage="$1.new" old="$1.previous"
  # Finish interrupted swaps before clearing staging. Never discard user
  # data if a separate download has since populated the destination.
  if [ -d "$old" ]; then
    if [ -d "$stage" ]; then
      [ ! -e "$dir" ] && mv "$stage" "$dir" || return 1
    fi
    finish_swap "$dir" "$old" || return 1
  fi
  if [ -d "$dir/.git" ] && [ "$(git -C "$dir" rev-parse HEAD)" = "$commit" ] &&
     [ "$(git -C "$dir" remote get-url origin)" = "$url" ] &&
     git -C "$dir" diff --quiet HEAD --; then
    return 0
  fi
  rm -f "$STAMP" || return 1
  rm -rf "$stage" || return 1
  if [ -n "$ref" ]; then
    git -c advice.detachedHead=false clone -q --depth 1 --branch "$ref" "$url" "$stage" || return 1
  else
    git init -q "$stage" && git -C "$stage" remote add origin "$url" &&
      git -C "$stage" fetch -q --depth 1 origin "$commit" &&
      git -C "$stage" switch -q --detach FETCH_HEAD || return 1
  fi
  [ "$(git -C "$stage" rev-parse HEAD)" = "$commit" ] || return 1
  if [ -e "$dir" ]; then
    [ ! -e "$old" ] && mv "$dir" "$old" || return 1
  fi
  mv "$stage" "$dir" || return 1
  finish_swap "$dir" "$old"
}

finish_swap() {
  local dir="$1" old="$2" keep
  if [ "$dir" = "$APP" ]; then
    for keep in models user; do
      if [ -d "$old/$keep" ]; then
        if [ -d "$dir/$keep" ]; then
          cp -rn "$dir/$keep/." "$old/$keep/" || return 1
          rm -rf "$dir/$keep" || return 1
        fi
        mv "$old/$keep" "$dir/" || return 1
      fi
    done
  fi
  rm -rf "$old"
}

# Hash the environment after installation too. A package removed or changed
# outside Colaunch invalidates the stamp even if its requirements didn't move.
package_key() {
  python3 - "$APP/requirements.txt" "$NODE/requirements.txt" "$REQS" "$CONSTRAINTS" <<'PY'
import hashlib, importlib.metadata, os, platform, sys, torch
h = hashlib.sha256()
for name in ('C_COMFY_COMMIT', 'C_GGUF_COMMIT'):
    h.update(os.environ[name].encode())
for path in sys.argv[1:]:
    with open(path, 'rb') as f:
        h.update(hashlib.sha256(f.read()).digest())
gpu = torch.cuda.is_available()
versions = sorted((d.metadata['Name'] or '', d.version or '') for d in importlib.metadata.distributions())
h.update(repr((sys.executable, sys.version, platform.machine(), torch.__version__,
               torch.version.cuda, gpu, torch.cuda.get_device_capability() if gpu else None,
               versions)).encode())
print(h.hexdigest())
PY
}

imports() { python3 -c 'import torch, gguf, av, aiohttp'; }

install_comfy() {
  phase install
  mkdir -p "$ROOT" || die "no ComfyUI directory"
  git_at "$APP" "$C_COMFY_UPSTREAM" "$C_COMFY_TAG" "$C_COMFY_COMMIT" || die "couldn't get ComfyUI $C_COMFY_TAG"
  git_at "$NODE" "$C_GGUF_UPSTREAM" "" "$C_GGUF_COMMIT" || die "couldn't get ComfyUI-GGUF"
  local CONSTRAINTS="$ROOT/constraints.txt" REQS="$ROOT/requirements.txt" key
  python3 -m pip list --disable-pip-version-check --format=freeze |
    grep -iE '^(torch|torchvision|torchaudio|triton)==' | sort >"$CONSTRAINTS" || die "can't pin PyTorch"
  grep -qi '^torch==' "$CONSTRAINTS" || die "PyTorch is missing"
  awk 'tolower($0) !~ /^[[:space:]]*(torch|torchvision|torchaudio|triton)[[:space:]]*([<>=!~;[]|$)/' \
    "$APP/requirements.txt" "$NODE/requirements.txt" >"$REQS" || die "missing requirements"
  key="$(package_key)" || die "can't inspect Python environment"
  if [ -n "$key" ] && [ "$(cat "$STAMP" 2>/dev/null)" = "$key" ] && imports; then
    return 0
  fi
  rm -f "$STAMP" || die "cannot reset package stamp"
  local pip=(python3 -m pip install -q --disable-pip-version-check -r "$REQS" -c "$CONSTRAINTS")
  "${pip[@]}" || die "couldn't install ComfyUI's packages"
  if ! imports; then
    "${pip[@]}" --force-reinstall --no-deps --no-cache-dir && imports || die "ComfyUI's packages don't import"
  fi
  package_key >"$STAMP.tmp" && mv -f "$STAMP.tmp" "$STAMP" || die "cannot save package stamp"
}

if [ "$DOWNLOAD_ONLY" != 1 ]; then install_comfy 9>&-; fi
cache_models "$MODELS" "$C_DOWNLOADS" || die "model download failed"

USERDIR="$APP/user/default"
mkdir -p "$USERDIR/workflows" || die "no workflow directory"
printf '%s' "$C_DEPLOYMENT" | base64 -d >"$USERDIR/colaunch.json" || die "couldn't write the deployment"
printf '%s' "$C_WORKFLOW" | base64 -d >"$USERDIR/workflows/colaunch-$C_FAMILY.json" || die "couldn't write the workflow"
echo "Workflow: workflows/colaunch-$C_FAMILY.json"

cache_finish
phase start
cd "$APP" || die "no ComfyUI"
ARGS=(main.py --listen 127.0.0.1 --port "$C_PORT" --disable-auto-launch --preview-method auto)
[ -n "$C_OFFLOAD" ] && ARGS+=(--lowvram)
echo "python3 ${ARGS[*]}"
unset C_DOWNLOADS C_DEPLOYMENT C_WORKFLOW
exec python3 "${ARGS[@]}"
