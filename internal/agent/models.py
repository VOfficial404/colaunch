"""List managed GGUF groups. Remove only a group from an unchanged snapshot."""
import hashlib
import json
import os
import re
import stat
import sys
from pathlib import Path


ROOTS = {'llama': 'models', 'comfyui': 'comfy/ComfyUI/models/diffusion_models/colaunch'}
PART = re.compile(r'-(\d{5})-of-(\d{5})\.gguf$', re.I)
SAFE = re.compile(r'[A-Za-z0-9_][A-Za-z0-9._-]{0,254}')
MAX_FILES = 4096
MAX_ROWS = 256


def inventory(home, plugin):
    base = home / ROOTS[plugin]
    if not base.is_dir():
        return [], False
    if base.resolve() != base:
        raise ValueError('unexpected model root')
    groups = {}
    visited = 0
    truncated = False
    for directory, dirs, files in os.walk(base, followlinks=False):
        folder = Path(directory)
        dirs[:] = sorted(d for d in dirs if SAFE.fullmatch(d) and not (folder / d).is_symlink())
        if len(folder.relative_to(base).parts) > 12:
            dirs.clear()
            truncated = True
        visited += len(files) + len(dirs)
        if visited > MAX_FILES:
            return [], True
        if folder == base:
            continue
        for name in sorted(files):
            if not name.lower().endswith('.gguf') or not SAFE.fullmatch(name):
                continue
            path = folder / name
            rel = path.relative_to(base)
            repo = rel.parts[0]
            if '__' not in repo or any('mmproj' in p.lower() for p in rel.parts[1:]):
                continue
            info = path.lstat()
            if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_size == 0:
                continue
            if (folder / (name + '.part')).exists():
                continue
            part = PART.search(name)
            ident = (folder, name[:part.start()] if part else name, int(part[2]) if part else 0)
            groups.setdefault(ident, []).append((path, info, int(part[1]) if part else 0))
    rows = []
    for (folder, stem, count), entries in groups.items():
        if count and (len(entries) != count or any(x[2] != i for i, x in enumerate(entries, 1))):
            continue  # A download is still in progress or was interrupted.
        if len(rows) == MAX_ROWS:
            truncated = True
            break
        digest = hashlib.sha256(plugin.encode())
        for path, st, _ in entries:
            digest.update(json.dumps([str(path.relative_to(base)), st.st_dev, st.st_ino,
                                      st.st_size, st.st_mtime_ns, st.st_ctime_ns]).encode())
        first = entries[0][0].relative_to(base)
        row = {'id': digest.hexdigest(), 'directory': first.parts[0], 'name': first.name,
               'size': sum(e[1].st_size for e in entries), 'parts': len(entries)}
        rows.append((row, entries))
    return rows, truncated


def remove(home, entries):
    # On Colab, anchor the unlink to the actual directory. Reject symlinks
    # in any component, including changes between the scan and the removal.
    parent = entries[0][0].parent
    if parent.resolve() != parent:
        raise ValueError('directory changed')
    fd = None
    try:
        if os.name == 'posix':
            flags = os.O_DIRECTORY | os.O_NOFOLLOW | os.O_RDONLY
            fd = os.open(home, flags)
            for part in parent.relative_to(home).parts:
                nxt = os.open(part, flags, dir_fd=fd)
                os.close(fd)
                fd = nxt
        for path, st, _ in entries:
            current = os.stat(path.name, dir_fd=fd, follow_symlinks=False) if fd is not None else path.lstat()
            if (not os.path.samestat(current, st) or current.st_size != st.st_size
                    or current.st_mtime_ns != st.st_mtime_ns or current.st_ctime_ns != st.st_ctime_ns):
                raise ValueError('file changed')
        for path, _, _ in entries:
            for suffix in ('', '.sha256'):
                try:
                    if fd is not None:
                        os.unlink(path.name + suffix, dir_fd=fd)
                    else:
                        Path(str(path) + suffix).unlink()
                except FileNotFoundError:
                    if not suffix:
                        raise
    finally:
        if fd is not None:
            os.close(fd)


def main():
    home = Path(__file__).resolve().parent
    plugin, target = sys.argv[1:]
    if target and os.name == 'posix':
        import fcntl
        lock = os.open(home / 'model-cache.lock', os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    rows, truncated = inventory(home, plugin)
    if target:
        matches = [files for row, files in rows if row['id'] == target]
        if len(matches) != 1:
            raise ValueError('stale selection')
        remove(home, matches[0])
        rows, truncated = inventory(home, plugin)
    print(json.dumps({'models': [row for row, _ in rows], 'truncated': truncated}, separators=(',', ':')))


if __name__ == '__main__':
    try:
        main()
    except (KeyError, ValueError, OSError):
        sys.exit(1)
