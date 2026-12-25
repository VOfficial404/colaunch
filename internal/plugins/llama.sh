# Colaunch's llama.cpp plugin, run on the runtime by agent.py. The app puts
# its settings in L_* variables above. Lines "@@PHASE name@@" tell the app
# what it's doing.
set -uo pipefail

phase() { echo "@@PHASE $1@@"; }
die() { echo "ERROR: $*"; exit 1; }

cache_begin "$L_HF_TOKEN_FILE" "$L_DOWNLOAD_ONLY" "$L_DRIVE_CACHE"
ROOT="$COLAUNCH_HOME/llama"
DIR="$COLAUNCH_HOME/models/${L_REPO//\//__}"

# ------------------------------------------------------------ checking

# release_json URL prints a release from GitHub's API.
release_json() {
  curl -fsSL --retry 3 -H "Accept: application/vnd.github+json" "$1"
}

# gh_release reads a release's JSON and prints its tag (gh_release tag),
# or "address sha256" of its asset named NAME (gh_release name NAME) or of
# the first one ending in a SUFFIX (gh_release suffix SUFFIX...). The
# sha256 is the asset's digest, "" when GitHub gives none.
gh_release() {
  python3 -c '
import json, sys
rel = json.load(sys.stdin)
what, args = sys.argv[1], sys.argv[2:]
if what == "tag":
    print(rel.get("tag_name") or "")
    sys.exit(0)
for a in rel.get("assets") or []:
    n = a.get("name") or ""
    if (what == "name" and n == args[0]) or (what == "suffix" and any(n.endswith(s) for s in args)):
        d = a.get("digest") or ""
        print(a.get("browser_download_url") or "", d[len("sha256:"):] if d.startswith("sha256:") else "")
        break
' "$@" 2>/dev/null
}

is_sha256() { [[ "$1" =~ ^[0-9a-fA-F]{64}$ ]]; }

# safe_extract ARCHIVE DIR unpacks a .tar.gz or .zip into DIR: regular
# files only, none outside DIR. A link to a file beside it, as libraries'
# versioned names are, becomes a copy of that file; other links, hard
# links and devices are left out.
safe_extract() {
  python3 - "$1" "$2" <<'PY'
import os, shutil, stat, sys, tarfile, zipfile

src, dest = sys.argv[1], sys.argv[2]
os.makedirs(dest, exist_ok=True)
dest = os.path.realpath(dest)


def where(name):
    name = name.replace("\\", "/")
    parts = [p for p in name.split("/") if p not in ("", ".")]
    if name.startswith("/") or not parts or ".." in parts or ":" in parts[0]:
        sys.exit("unsafe path in the archive: %r" % name)
    return os.path.join(dest, *parts)


def write(path, data, mode):
    folder = os.path.dirname(path)
    os.makedirs(folder, mode=0o755, exist_ok=True)
    # Nothing here makes links, but make sure no folder leads out.
    if os.path.commonpath([dest, os.path.realpath(folder)]) != dest:
        sys.exit("unsafe path in the archive: %r" % path)
    flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC | getattr(os, "O_NOFOLLOW", 0)
    fd = os.open(path, flags, 0o755 if mode & 0o111 else 0o644)
    with os.fdopen(fd, "wb") as f:
        shutil.copyfileobj(data, f, 1 << 20)


links = []
if zipfile.is_zipfile(src):
    with zipfile.ZipFile(src) as z:
        for info in z.infolist():
            if info.is_dir():
                continue
            path = where(info.filename)
            mode = info.external_attr >> 16
            if stat.S_ISLNK(mode):
                links.append((path, z.read(info).decode("utf-8", "replace")))
            elif mode == 0 or stat.S_ISREG(mode):
                with z.open(info) as data:
                    write(path, data, mode or 0o644)
else:
    with tarfile.open(src, "r:*") as t:
        for m in t:
            if m.isdir():
                continue
            path = where(m.name)
            if m.issym():
                links.append((path, m.linkname))
            elif m.isfile():
                write(path, t.extractfile(m), m.mode)

for _ in range(len(links)):
    rest = []
    for path, target in links:
        if "/" in target or "\\" in target or target in ("", ".", ".."):
            continue
        source = os.path.join(os.path.dirname(path), target)
        if os.path.isfile(source) and not os.path.islink(source):
            with open(source, "rb") as data:
                write(path, data, os.stat(source).st_mode)
        else:
            rest.append((path, target))
    if len(rest) == len(links):
        break
    links = rest
PY
}

# Key the install by the exact release and the machine it runs on. The
# manifest covers libraries and newly added files as well as the server.
install_dir() {
  local key
  key="$(printf '%s\0' v2 "$ARCH" "$HARDWARE" "$@" |
    python3 -I -c 'import hashlib, sys; print(hashlib.sha256(sys.stdin.buffer.read()).hexdigest())')" || return 1
  is_sha256 "$key" && printf '%s/%s-%s' "$ROOT" "$1" "$key"
}

manifest() {
  # One traversal. Refuse unexpected links and devices before probing a cached executable.
  python3 -I - "$1" <<'PY'
import hashlib, json, stat, sys
from pathlib import Path


def visit(folder, root):
    for item in sorted(folder.iterdir()):
        mode = item.lstat().st_mode
        if stat.S_ISDIR(mode):
            visit(item, root)
        elif stat.S_ISREG(mode):
            h = hashlib.sha256()
            with item.open('rb') as src:
                for chunk in iter(lambda: src.read(4 << 20), b''):
                    h.update(chunk)
            print(h.hexdigest(), json.dumps(item.relative_to(root).as_posix()))
        else:
            sys.exit(1)


root = Path(sys.argv[1])
if not stat.S_ISDIR(root.lstat().st_mode):
    sys.exit(1)
visit(root, root)
PY
}

use_server() {
  local dir="$1" bin
  if [ "$2" = cached ]; then
    [ -s "$dir.sha256" ] && [ ! -L "$dir" ] &&
      manifest "$dir" | cmp -s - "$dir.sha256" || return 1
  fi
  bin="$(find "$dir" -name llama-server -type f -print | sed -n '1p')" || return 1
  [ -n "$bin" ] && [ -x "$bin" ] && "$bin" --version >/dev/null 2>&1 || return 1
  if [ "$2" = new ]; then
    manifest "$dir" >"$dir.tmp" && mv -f "$dir.tmp" "$dir.sha256" || return 1
  fi
  SERVER="$bin"
}

prebuilt() {
  local dir archive
  dir="$(install_dir "$1" "$2" "$3")" || return 1
  use_server "$dir" cached && return 0
  archive="$ROOT/$3.archive"
  cache_file "$2" "$3" 0 "$archive" - || return 1
  rm -rf "$dir" && safe_extract "$archive" "$dir" || return 1
  rm -f "$archive" "$archive.sha256"
  find "$dir" -type f -name llama-server -exec chmod +x {} + || return 1
  use_server "$dir" new
}

LATEST=""
# latest_release keeps llama.cpp's latest release in LATEST.
latest_release() {
  [ -n "$LATEST" ] || LATEST="$(release_json https://api.github.com/repos/ggml-org/llama.cpp/releases/latest 2>/dev/null)"
  [ -n "$LATEST" ]
}

# ------------------------------------------------------------ llama.cpp

get_cuda_prebuilt() {
  [[ "$L_CUDA_URL" == https://* ]] && [ "$ARCH" = x86_64 ] || return 1
  # The checksum: the asset's digest in GitHub's API, else the .sha256
  # published beside it.
  local want=""
  if [ -n "$L_CUDA_API" ]; then
    want="$(release_json "$L_CUDA_API" 2>/dev/null | gh_release name "$L_CUDA_ASSET" | awk '{print $2}')"
  fi
  is_sha256 "$want" || want="$(curl -q -fsSL --proto =https --globoff --retry 3 -- "$L_CUDA_URL.sha256" 2>/dev/null | awk 'NR==1{print $1}')"
  is_sha256 "$want" || return 1
  prebuilt cuda "$L_CUDA_URL" "$want"
}

# latest_tag prints the tag of llama.cpp's latest release, which a build
# from source checks out rather than whatever the default branch has.
latest_tag() {
  local tag=""
  latest_release && tag="$(printf '%s' "$LATEST" | gh_release tag)"
  if [ -z "$tag" ]; then
    tag="$(git ls-remote --tags --refs https://github.com/ggml-org/llama.cpp 'refs/tags/b*' 2>/dev/null |
      awk -F/ '{print $3}' | grep -E '^b[0-9]+$' | sort -V | tail -1)"
  fi
  [[ "$tag" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || return 1
  echo "$tag"
}

build_from_source() {
  local dir="$ROOT/src" cuda="$1"
  local tag
  tag="$(latest_tag)" || { echo "Couldn't find llama.cpp's latest release."; return 1; }
  local out
  out="$(install_dir "built-$cuda" "$tag")" || return 1
  use_server "$out" cached && return 0
  phase build
  echo "Building llama.cpp $tag (CUDA=$cuda). This takes a few minutes."
  command -v cmake >/dev/null || pip install -q cmake || return 1
  rm -rf "$dir" || return 1
  git -c advice.detachedHead=false clone --depth 1 --branch "$tag" https://github.com/ggml-org/llama.cpp "$dir" || return 1
  local flags=(-DLLAMA_CURL=OFF -DBUILD_SHARED_LIBS=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF -DCMAKE_BUILD_TYPE=Release)
  if [ "$cuda" = 1 ]; then
    local cc
    cc="$(nvidia-smi --query-gpu=compute_cap --format=csv,noheader | head -1 | tr -d . )"
    export PATH="/usr/local/cuda/bin:$PATH"
    flags+=(-DGGML_CUDA=ON "-DCMAKE_CUDA_ARCHITECTURES=${cc:-75}")
  fi
  cmake -S "$dir" -B "$dir/build" "${flags[@]}" >/dev/null || return 1
  cmake --build "$dir/build" --target llama-server -j"$(nproc)" 2>&1 | awk '/^\[ *[0-9]+%\]/ && NR%10==0' || return 1
  rm -rf "$out" && mkdir -p "$out" && cp "$dir/build/bin/llama-server" "$out/" || return 1
  use_server "$out" new
}

get_cpu_prebuilt() {
  local want="ubuntu-x64"
  [ "$ARCH" = aarch64 ] && want="ubuntu-arm64"
  latest_release || return 1
  local url="" sum=""
  read -r url sum < <(printf '%s' "$LATEST" | gh_release suffix "-bin-$want.tar.gz" "-bin-$want.zip")
  [ -n "$url" ] || return 1
  if ! is_sha256 "$sum"; then
    echo "llama.cpp's release gives no checksum for $url: not running it unverified."
    return 1
  fi
  prebuilt cpu "$url" "$sum"
}

install_llama() {
  phase llama
  mkdir -p "$ROOT" || die "no llama directory"
  ARCH="$(uname -m)"
  export LD_LIBRARY_PATH="/usr/local/cuda/lib64:/usr/lib64-nvidia:${LD_LIBRARY_PATH:-}"
  HARDWARE="$(grep -m1 -E '^(flags|Features)' /proc/cpuinfo; getconf GNU_LIBC_VERSION)"
  if [ "$L_GPU" = 1 ]; then
    HARDWARE+="$(nvidia-smi --query-gpu=name,driver_version,compute_cap --format=csv,noheader; /usr/local/cuda/bin/nvcc --version)"
    get_cuda_prebuilt || build_from_source 1 || die "couldn't get llama.cpp for CUDA"
  else
    get_cpu_prebuilt || build_from_source 0 || die "couldn't get llama.cpp"
  fi
  echo "llama-server: $SERVER"
}

if [ "$DOWNLOAD_ONLY" != 1 ]; then install_llama 9>&-; fi
cache_models "$DIR" "$L_DOWNLOADS" || die "model download failed"

# ------------------------------------------------------------ serve

cache_finish
phase start
FIRST="$DIR/${L_FILES%% *}"
ARGS=(-m "$FIRST" --host 127.0.0.1 --port "$L_PORT" -c "$L_CTX" -np "$L_PARALLEL" --alias "$L_ALIAS" --jinja --metrics)
[ -n "$L_NGL" ] && ARGS+=(-ngl "$L_NGL")
[ -n "$L_MMPROJ" ] && ARGS+=(--mmproj "$DIR/$L_MMPROJ")
[ -n "$L_API_KEY" ] && ARGS+=(--api-key "$L_API_KEY")
# shellcheck disable=SC2206
[ -n "$L_EXTRA" ] && ARGS+=($L_EXTRA)
# The command as the log shows it: API keys, which may have spaces, masked
# as whole arguments.
SHOWN=()
hide=0
for a in "${ARGS[@]}"; do
  if [ "$hide" = 1 ]; then SHOWN+=("***"); hide=0; continue; fi
  case "$a" in
    --api-key | --api-key-file) SHOWN+=("$a"); hide=1 ;;
    --api-key=*) SHOWN+=("--api-key=***") ;;
    *) if [ -n "$L_API_KEY" ] && [ "$a" = "$L_API_KEY" ]; then SHOWN+=("***"); else SHOWN+=("$a"); fi ;;
  esac
done
echo "$SERVER ${SHOWN[*]}"
unset L_API_KEY SHOWN
exec "$SERVER" "${ARGS[@]}"
