"""One authenticated request per connection, to one fixed runtime service."""
import base64
import hashlib
import hmac
import http.client
import json
import os
import re
import socket
import socketserver
import sys
import threading
import time
from pathlib import Path
from urllib.parse import unquote


BLOCK = 64 * 1024
IDLE = 300
ACTIVITY = Path(os.environ.get('COLAUNCH_ACTIVITY', '/content/colaunch/activity'))
HEALTH = '/__colaunch/health'
REQUEST = {'accept', 'accept-language', 'content-type', 'content-encoding',
           'range', 'if-range', 'if-none-match', 'if-modified-since', 'last-event-id'}
RESPONSE = {'content-type', 'content-encoding', 'content-disposition', 'content-range',
            'accept-ranges', 'etag', 'last-modified', 'retry-after'}
OPENAI = {'chat/completions', 'completions', 'responses', 'responses/compact',
          'embeddings', 'audio/transcriptions', 'audio/translations', 'audio/speech',
          'images/generations', 'images/edits', 'images/variations', 'moderations',
          'rerank', 'messages', 'messages/count_tokens'}


def api_path(raw):
    # Decode once for authorization only. A remaining '%' could change the
    # route on a second decode. Never let an escape introduce a separator.
    if not raw.startswith('/') or '//' in raw or re.search(r'%2[fF]', raw):
        raise ValueError
    path = unquote(raw, errors='strict')
    if (re.search(r'[\\%?#;\x00-\x1f\x7f-\x9f]', path)
            or any(part.strip() in ('.', '..') for part in path.split('/'))):
        raise ValueError
    return path


def allowed(kind, method, path, base):
    if kind == 'openai':
        if method in ('GET', 'HEAD'):
            return re.fullmatch(r'/v1/models(?:/[\w.:-]+)*/?', path, re.ASCII)
        return method == 'POST' and path.startswith('/v1/') and path[4:].removesuffix('/') in OPENAI
    if kind == 'comfyui':
        path = path.removeprefix('/api/') if path.startswith('/api/') else path[1:]
        if method in ('GET', 'HEAD'):
            return re.fullmatch(r'(prompt|history|view|system_stats|object_info|queue|ws|'
                                r'(history|object_info)/[\w.:-]+)', path, re.ASCII)
        return method == 'POST' and path in ('prompt', 'upload/image', 'upload/mask')
    if kind == 'api' and path != base and not path.startswith(base + '/'):
        return False
    return method in ('GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS')


def filtered(headers, names):
    hidden = {name.strip().lower() for name in headers.get('connection', '').split(',')}
    return {k: v for k, v in headers.items() if k in names - hidden and
            not re.search(r'[\x00-\x1f\x7f]', v)}


def packet(line, headers):
    return (line + '\r\n' + ''.join(f'{k}: {v}\r\n' for k, v in headers.items()) + '\r\n').encode('latin1')


class Gateway(socketserver.ThreadingTCPServer):
    daemon_threads = True
    request_queue_size = 32
    slots = threading.BoundedSemaphore(32)

    def process_request(self, request, address):
        if not self.slots.acquire(False):
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, address)
        except Exception:
            self.slots.release()
            raise

    def process_request_thread(self, request, address):
        try:
            super().process_request_thread(request, address)
        finally:
            self.slots.release()

    def handle_error(self, request, address):
        pass  # No request data or tracebacks in plugin logs.


class Handler(socketserver.StreamRequestHandler):
    timeout = 15
    sent = False
    account = None
    last_touch = 0

    def activity(self):
        now = time.monotonic()
        if now - self.last_touch >= 5:
            self.last_touch = now
            try:
                ACTIVITY.touch()
            except OSError:
                pass

    def reply(self, status, headers=None, body=b''):
        fields = {'X-Colaunch-Gateway': '1', 'Cache-Control': 'no-store', 'Connection': 'close'}
        if headers is None:
            fields['Content-Length'] = str(len(body))
            if body:
                fields['Content-Type'] = 'application/json'
            if status == 401:
                fields['WWW-Authenticate'] = 'Bearer realm="Colaunch"'
        else:
            fields.update(headers)
        self.sent = True
        reason = http.client.responses.get(status, '')
        self.header_writer.write(packet(f'HTTP/1.1 {status} {reason}', fields))
        if body:
            self.wfile.write(body)

    def handle(self):
        self.header_writer = self.wfile
        try:
            self.request_once()
        except Exception:
            if not self.sent:
                self.reply(502)
        finally:
            if self.account is not None:
                self.server.usage.count(self.account, 'active', -1)

    def request_once(self):
        # Parse the raw target before any library can normalize // or obs-fold.
        line = self.rfile.readline(8193)
        match = re.fullmatch(rb'([A-Z]+) ([!-~]+) HTTP/1\.[01]\r\n', line)
        if not match or len(line) > 8192:
            return self.reply(400)
        method, target = (s.decode('ascii') for s in match.groups())
        headers = {}
        remaining = BLOCK
        while True:
            line = self.rfile.readline(8193)
            remaining -= len(line)
            if line == b'\r\n':
                break
            field = re.fullmatch(rb"([!#$%&'*+.^_`|~0-9a-zA-Z-]+):([\t\x20-\x7e\x80-\xff]*)\r\n", line)
            if not field or remaining < 0 or len(headers) >= 100 or len(line) > 8192:
                return self.reply(400)
            name = field[1].decode('ascii').lower()
            value = field[2].strip().decode('latin1')
            if name in headers:
                # Proxies can split list fields across lines. Keep every
                # Connection token so filtering still removes nominated fields.
                if name not in ('connection', 'accept', 'accept-encoding', 'cache-control'):
                    return self.reply(401 if name == 'authorization' else 400)
                value = headers[name] + ', ' + value
            headers[name] = value
        auth = headers.get('authorization', '').encode('latin1')
        account = self.server.usage.authenticate(auth)
        if account is None:
            return self.reply(401)
        path = target.partition('?')[0]
        if (not path.startswith('/') or path.startswith('//') or '#' in target or '\\' in path
                or re.search(r'(?i)%(00|0a|0d)', target) or re.search(r'(^|/)\.{1,2}(/|$)', path)
                or 'transfer-encoding' in headers or 'trailer' in headers):
            return self.reply(400)
        size = headers.get('content-length', '0')
        if not re.fullmatch(r'0|[1-9][0-9]{0,9}', size):
            return self.reply(400)
        if int(size) > 1024 ** 3:
            return self.reply(413)
        if method in ('HEAD', 'GET') and int(size):
            return self.reply(400)
        if path == HEALTH and method == 'GET':
            try:
                with socket.create_connection(self.server.origin, timeout=3):
                    pass
            except OSError:
                return self.reply(503, body=b'{"ok":false}')
            return self.reply(200, body=b'{"ok":true}')
        kind = self.server.kind
        if kind == 'api':
            try:
                path = api_path(path)
            except ValueError:
                return self.reply(400)
        images = kind == 'comfyui' and (method, path.rstrip('/')) in (
            ('POST', '/v1/images/generations'), ('GET', '/v1/models'))
        if path.startswith('/__colaunch/') or not (images or allowed(kind, method, path, self.server.base)):
            return self.reply(403)
        dest = filtered(headers, REQUEST)
        dest.update(Host='127.0.0.1:%d' % self.server.origin[1], Connection='close')
        if self.server.backend:
            dest['Authorization'] = self.server.backend
        if 'content-length' in headers:
            dest['Content-Length'] = size
        ws = kind == 'comfyui' and path in ('/ws', '/api/ws')
        if ws:
            key = headers.get('sec-websocket-key', '')
            if (method != 'GET' or headers.get('upgrade', '').lower() != 'websocket'
                    or 'upgrade' not in [v.strip() for v in headers.get('connection', '').lower().split(',')]
                    or headers.get('sec-websocket-version') != '13'
                    or not re.fullmatch(r'[a-zA-Z0-9+/]{22}==', key)):
                return self.reply(400)
            dest.update(Connection='Upgrade', Upgrade='websocket')
            dest['Sec-WebSocket-Key'] = key
            dest['Sec-WebSocket-Version'] = '13'
        elif 'upgrade' in headers:
            return self.reply(400)
        if 'expect' in headers and headers['expect'].lower() != '100-continue':
            return self.reply(417)
        denial = self.server.usage.admit(account)
        if denial:
            return self.reply(denial)
        self.account = account
        if 'expect' in headers:
            self.wfile.write(b'HTTP/1.1 100 Continue\r\n\r\n')
        self.connection.settimeout(IDLE)
        self.rfile = UsageStream(self, self.rfile)
        self.wfile = UsageStream(self, self.wfile)
        if images:
            self.activity()
            headers.pop('authorization', None)
            return serve_images(self, method, path, headers, int(size))
        with socket.create_connection(self.server.origin, timeout=5) as upstream:
            upstream.settimeout(IDLE)
            upstream.sendall(packet(f'{method} {target} HTTP/1.1', dest))
            self.activity()
            # The model server may answer while it is still consuming a large
            # upload. Drain its response concurrently so neither TCP window
            # has to hold an entire file. Each accepted connection owns at
            # most one extra worker (uploads and upgrades are exclusive).
            sender = None
            if int(size):
                sender = threading.Thread(target=self.upload, args=(upstream, int(size)), daemon=True)
                sender.start()
            try:
                with http.client.HTTPResponse(upstream, method=method) as response:
                    response.begin()
                    if ws:
                        return self.websocket(upstream, response, key)
                    self.download(response)
            finally:
                if sender is not None:
                    # An early final response (e.g. 413) ends the request.
                    # Unblock both possible waits before closing the readers.
                    if sender.is_alive():
                        for sock in (self.connection, upstream):
                            try:
                                sock.shutdown(socket.SHUT_RDWR)
                            except OSError:
                                pass
                    sender.join()

    def upload(self, upstream, left):
        try:
            while left:
                data = self.rfile.read1(min(BLOCK, left))
                if not data:
                    break
                upstream.sendall(data)
                left -= len(data)
                self.activity()
        except OSError:
            pass
        if left:
            # Tell the backend about a truncated body. It may still return a
            # useful status, so the response reader owns the other direction.
            try:
                upstream.shutdown(socket.SHUT_WR)
            except OSError:
                pass

    def download(self, response):
        # Never relay redirects, backend diagnostics or authentication challenges.
        status = response.status
        if not 200 <= status < 300:
            return self.reply(status if 400 <= status <= 599 else 502)
        fields = response.headers
        lengths = fields.get_all('content-length', [])
        encodings = fields.get_all('transfer-encoding', [])
        if (fields.defects or len(lengths) > 1 or len(fields.get_all('connection', [])) > 1
                or (lengths and not re.fullmatch('[0-9]{1,19}', lengths[0]))
                or (encodings and (lengths or len(encodings) != 1 or not response.chunked))):
            return self.reply(502)
        dest = filtered({k.lower(): v for k, v in fields.items()}, RESPONSE)
        if lengths and status != 204:
            dest['Content-Length'] = lengths[0]
        self.reply(status, dest)
        # read1 forwards even a short SSE event immediately. Close delimits
        # dechunked streams, and a short fixed-length body remains detectable.
        while data := response.read1(BLOCK):
            self.wfile.write(data)
            self.activity()

    def websocket(self, upstream, response, key):
        # Only switch after the native endpoint proves it accepted this handshake.
        challenge = (key + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').encode()
        accept = base64.b64encode(hashlib.sha1(challenge).digest()).decode()
        fields = response.headers
        if (response.status != 101 or fields.get('Upgrade', '').lower() != 'websocket'
                or fields.get('Connection', '').lower() != 'upgrade'
                or fields.get_all('Sec-WebSocket-Accept') != [accept]
                or 'Sec-WebSocket-Extensions' in fields or 'Sec-WebSocket-Protocol' in fields
                or 'Transfer-Encoding' in fields or 'Content-Length' in fields):
            return self.reply(502)
        self.reply(101, {'Connection': 'Upgrade', 'Upgrade': 'websocket', 'Sec-WebSocket-Accept': accept})

        def pump(reader, writer):
            try:
                while data := reader.read1(BLOCK):
                    writer(data)
                    self.activity()
            except OSError:
                pass
            finally:
                for sock in (upstream, self.connection):
                    try:
                        sock.shutdown(socket.SHUT_RDWR)
                    except OSError:
                        pass

        sender = threading.Thread(target=pump, args=(self.rfile, upstream.sendall), daemon=True)
        sender.start()
        pump(response.fp, self.wfile.write)
        sender.join()


def main():
    config = Path(sys.argv[1])
    try:
        data = json.loads(config.read_bytes())
    finally:
        config.unlink()
    port, kind = data['source'], data['kind']
    key, backend = data['key'], data['upstream']
    if (type(port) is not int or not 0 < port <= 65535 or port == 8080
            or kind not in ('openai', 'comfyui', 'web', 'api') or not key or key == backend
            or any(',' in s or not re.fullmatch('[!-~]{0,4096}', s) for s in (key, backend))
            or not re.fullmatch('[0-9a-f]{32}', data['nonce'])):
        sys.exit(1)
    with Gateway(('127.0.0.1', 0), Handler) as server:
        bound = server.server_address[1]
        if bound in (port, 8080):
            sys.exit(1)
        server.origin = ('127.0.0.1', port)
        server.kind = kind
        server.base = api_path(data['basePath'] or '/').removesuffix('/')
        server.usage = GatewayUsage(key, backend)
        threading.Thread(target=server.usage.control, args=(config.parent.parent, bound), daemon=True).start()
        server.backend = 'Bearer ' + backend if backend else ''
        print('GATEWAY', data['nonce'], bound, flush=True)
        server.serve_forever()


if __name__ == '__main__':
    try:
        main()
    except Exception:
        sys.exit(1)
