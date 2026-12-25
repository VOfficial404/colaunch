"""Private gateway control and in-memory accounting. No HTTP control routes."""
import hmac
import json
import os
import re
import threading
import time


class GatewayUsage:
    def __init__(self, key, backend):
        self.lock = threading.Lock()
        self.backend = backend
        self.keys = {0: self.entry(0, key, 0, 0)}

    @staticmethod
    def entry(index, key, limit, concurrent):
        return dict(id=index, auth=('Bearer ' + key).encode('ascii'), limit=limit,
                    concurrent=concurrent, requests=0, active=0, up=0, down=0)

    def authenticate(self, auth):
        with self.lock:
            return next((k for k in self.keys.values() if hmac.compare_digest(auth, k['auth'])), None)

    def admit(self, k):
        with self.lock:
            # Revocation can race with parsing and route validation.
            if self.keys.get(k['id']) is not k:
                return 401
            if ((k['limit'] and k['requests'] >= k['limit']) or
                    (k['concurrent'] and k['active'] >= k['concurrent'])):
                return 429
            k['requests'] += 1
            k['active'] += 1
            return 0

    def count(self, k, field, delta):
        with self.lock:
            k[field] += delta

    def apply(self, cmd):
        op, index = cmd['op'], cmd['id']
        limit, concurrent = cmd['limit'], cmd['concurrent']
        if (not all(type(n) is int and 0 <= n <= 2147483647 for n in (index, limit, concurrent))
                or concurrent > 32):
            raise ValueError
        with self.lock:
            if not hmac.compare_digest(self.keys[0]['auth'], ('Bearer ' + cmd['master']).encode('ascii')):
                raise ValueError
            if op == 'add':
                key = cmd['key']
                if (index in self.keys or not re.fullmatch('[A-Za-z0-9_-]{43}', key)
                        or key == self.backend or any(k['auth'] == ('Bearer ' + key).encode() for k in self.keys.values())):
                    raise ValueError
                self.keys[index] = self.entry(index, key, limit, concurrent)
            elif op == 'set':
                k = self.keys[index]
                k['limit'], k['concurrent'] = limit, concurrent
            elif op == 'revoke' and index != 0:
                del self.keys[index]
            elif op != 'list':
                raise ValueError
            return [{name: k[name] for name in ('id', 'limit', 'concurrent', 'requests', 'active', 'up', 'down')}
                    for k in self.keys.values()]

    def control(self, directory, port):
        # The agent creates this owner-only directory. Only renamed, sealed
        # files are visible here. Poll independently of the 32 HTTP workers.
        while directory.is_dir():
            for request in directory.glob(f'usage-{port}-*.req'):
                try:
                    try:
                        data = request.read_bytes()
                        request.unlink()
                        result = self.apply(json.loads(data))
                    except Exception:
                        result = None
                    temp = request.with_suffix('.tmp')
                    temp.write_text(json.dumps(result, separators=(',', ':')), encoding='ascii')
                    os.replace(temp, request.with_suffix('.out'))
                except OSError:
                    pass
            time.sleep(0.1)


class UsageStream:
    """Count client payload bytes, including WS frames, excluding HTTP headers."""
    def __init__(self, handler, stream):
        self.usage = handler.server.usage
        self.account = handler.account
        self.stream = stream

    def __getattr__(self, name):
        return getattr(self.stream, name)

    def received(self, data):
        self.usage.count(self.account, 'up', len(data))
        return data

    def read(self, size=-1):
        return self.received(self.stream.read(size))

    def read1(self, size=-1):
        return self.received(self.stream.read1(size))

    def write(self, data):
        n = self.stream.write(data)
        self.usage.count(self.account, 'down', n)
        return n
