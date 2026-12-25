# Shared by the built-in installers. Serialize repository replacements and
# downloads, but release the lock before waiting for readiness or serving.
cache_begin() {
  umask 077
  unset HF_TOKEN HUGGING_FACE_HUB_TOKEN
  TOKEN_FILE="$1"
  DOWNLOAD_ONLY="$2"
  DRIVE_CACHE="$3"
  trap 'forget_token' EXIT
  if [ "$DOWNLOAD_ONLY" = 1 ]; then
    rm -f "$COLAUNCH_PLUGIN_DIR/complete" || die "cannot reset completion marker"
  fi
  exec 9>>"$COLAUNCH_HOME/model-cache.lock" || die "cannot open install lock"
  flock 9 || die "cannot lock installer"
  ( while true; do touch "$COLAUNCH_BUSY"; sleep 30; done ) 9>&- &
  BUSY_PID=$!
  trap 'kill "$BUSY_PID" 2>/dev/null; forget_token' EXIT
}

forget_token() {
  if [ -n "$TOKEN_FILE" ]; then
    rm -f "$TOKEN_FILE" || return 1
    TOKEN_FILE=""
  fi
  unset L_HF_TOKEN_FILE C_HF_TOKEN_FILE
}

cache_finish() {
  forget_token || die "couldn't remove token"
  exec 9>&-
  kill "$BUSY_PID" 2>/dev/null
  trap - EXIT
  if [ "$DOWNLOAD_ONLY" = 1 ]; then
    touch "$COLAUNCH_PLUGIN_DIR/complete" || die "cannot publish completion"
    # The agent publishes ready only while the installer is alive. The
    # caller stops just this fetch after reading it. Bound orphan lifetime.
    sleep 120
    exit 0
  fi
}

# cache_file URL SHA256 SIZE DEST TOKEN. A zero size is allowed for
# checksummed release archives. Old .sha256 files alone prove nothing.
cache_file() {
  python3 -I - "$@" "$TOKEN_FILE" "$DRIVE_CACHE" <<'CACHE'
import hashlib, re, shutil, subprocess, sys, tempfile
from pathlib import Path

url, want, size, name, auth, secret, persist = sys.argv[1:]
size = int(size)
want = want.lower() if want != '-' else ''
if size < 0 or not (size or want) or (want and not re.fullmatch('[0-9a-f]{64}', want)):
    sys.exit('Invalid download metadata')
dest = Path(name)
if '..' in dest.parts or any(p.is_symlink() for p in dest.parents):
    sys.exit('Unsafe cache path')
dest.parent.mkdir(parents=True, exist_ok=True)
part = Path(name + '.part')
marker = Path(name + '.sha256')
source = hashlib.sha256(url.encode()).hexdigest()


def digest(path):
    if path.is_symlink() or not path.is_file() or path.stat().st_nlink != 1:
        return ''
    n = path.stat().st_size
    if not n or (size and n != size):
        return ''
    h = hashlib.sha256()
    with path.open('rb') as f:
        for block in iter(lambda: f.read(4 << 20), b''):
            h.update(block)
    return h.hexdigest()


def write_marker(value):
    with tempfile.NamedTemporaryFile(dir=dest.parent, delete=False) as out:
        out.write((value + '\n').encode())
    Path(out.name).replace(marker)


def valid_local():
    if want:
        if digest(dest) != want:
            return False
        if (marker.is_symlink() or not marker.is_file() or marker.stat().st_size > 256
                or marker.read_bytes().strip() != want.encode()):
            write_marker(want)
        return True
    # Without an upstream hash, only reuse bytes from our own previously
    # completed transfer of the same URL and exact expected size.
    if marker.is_symlink() or not marker.is_file() or marker.stat().st_size > 256:
        return False
    fields = marker.read_bytes().split()
    return (len(fields) == 3 and fields[:2] == [b'v1', source.encode()]
            and fields[2] == digest(dest).encode())


def drive_path():
    mount = Path('/content/drive')
    home = mount / 'MyDrive'
    folder = home / 'Colaunch-cache-v1'
    if (persist == '1' and want and mount.is_mount() and home.is_dir()
            and not any(p.is_symlink() for p in (mount, home, folder))):
        folder.mkdir(exist_ok=True)
        return folder / want


def publish(remote):
    try:
        with tempfile.NamedTemporaryFile(dir=remote.parent, delete=False) as out:
            tmp = Path(out.name)
            with dest.open('rb') as f:
                shutil.copyfileobj(f, out, 4 << 20)
        tmp.replace(remote)
    finally:
        if 'tmp' in locals():
            tmp.unlink(missing_ok=True)


def fetch():
    header = b''
    if auth == '1' and secret:
        token = Path(secret).read_bytes().strip()
        if not re.fullmatch(rb'[A-Za-z0-9_.-]+', token):
            sys.exit('Invalid token')
        header = b'Authorization: Bearer ' + token + b'\n'
    for attempt in range(3):
        offset = part.stat().st_size if part.exists() else 0
        if offset and (not want or (size and offset >= size) or attempt == 2):
            part.unlink()
            offset = 0
        if size - offset > shutil.disk_usage(dest.parent).free:
            sys.exit('Insufficient disk space for ' + dest.name)
        args = ['curl', '-q', '-fsSL', '--proto', '=https', '--globoff', '-H', '@-']
        if offset:
            args += ['-C', '-']
        result = subprocess.run(args + ['-o', str(part), '--', url], input=header)
        if result.returncode == 0:
            got = digest(part)
            if got and (not want or got == want):
                return got
            part.unlink(missing_ok=True)
        elif result.returncode in (22, 33, 36):
            part.unlink(missing_ok=True)
        if attempt < 2:
            print('Retrying', dest.name, flush=True)
    sys.exit('Download or integrity check failed for ' + dest.name)


if part.is_symlink() or (part.exists() and (not part.is_file() or part.stat().st_nlink != 1)):
    part.unlink()
if valid_local():
    part.unlink(missing_ok=True)
    print('Have', dest.name)
    sys.exit(0)
remote = None
restored = False
try:
    remote = drive_path()
    if remote and not remote.is_symlink() and remote.is_file() and (not size or remote.stat().st_size == size):
        with tempfile.NamedTemporaryFile(dir=dest.parent, delete=False) as out:
            local = Path(out.name)
            with remote.open('rb') as f:
                shutil.copyfileobj(f, out, 4 << 20)
        if digest(local) == want:
            local.replace(part)
            restored = True
except OSError:
    print('Drive cache unavailable')
finally:
    if 'local' in locals():
        local.unlink(missing_ok=True)
if restored or (want and digest(part) == want):
    got = want
else:
    print('Downloading', dest.name, flush=True)
    got = fetch()
part.replace(dest)
write_marker(want or 'v1 ' + source + ' ' + got)
if remote and not restored:
    try:
        publish(remote)
    except OSError:
        print('Could not write Drive cache')
CACHE
}

cache_models() {
  phase download
  local url sum size name auth
  [ -n "$2" ] || die "empty model list"
  while read -r url sum size name auth; do
    case "$name" in ''|/*|../*|*/../*|*/..) die "unsafe model path" ;; esac
    cache_file "$url" "$sum" "$size" "$1/$name" "$auth" 9>&- || die "couldn't download $name"
  done <<<"$2"
  if [ "$DOWNLOAD_ONLY" = 1 ]; then cache_finish; fi
}
