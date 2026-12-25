"""Publish a sealed request atomically. stdout carries only numeric usage."""
import os
import sys
import time
from pathlib import Path

source = Path(sys.argv[1])
request = source.parent.parent / ('usage-' + sys.argv[2] + '-' + sys.argv[3] + '.req')
reply = request.with_suffix('.out')
try:
    os.replace(source, request)
    deadline = time.monotonic() + 5
    while not reply.exists():
        if time.monotonic() >= deadline:
            sys.exit(1)
        time.sleep(0.03)
    print(sys.argv[3], reply.read_text(encoding='ascii'))
finally:
    source.unlink(missing_ok=True)
    request.unlink(missing_ok=True)
    reply.unlink(missing_ok=True)
    try:
        source.parent.rmdir()
    except OSError:
        pass
