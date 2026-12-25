"""OpenAI Images adapter, prepended to gateway.py with Go-generated graphs."""
import json
import secrets
import select
import uuid
from urllib.parse import urlencode


class ImageRequestError(Exception):
    pass


class ImageDisconnected(Exception):
    pass


def image_check(handler, deadline, wait=0):
    remaining = deadline - time.monotonic()
    if remaining <= 0:
        raise TimeoutError
    # The gateway serves one request per socket. No more input is expected.
    if select.select([handler.connection], [], [], min(wait, remaining))[0]:
        raise ImageDisconnected
    handler.activity()
    return min(30, remaining)


def image_fetch(handler, deadline, path, body=None, limit=1024**2, cleanup=False):
    timeout = 2 if cleanup else image_check(handler, deadline)
    conn = http.client.HTTPConnection(*handler.server.origin, timeout=timeout)
    try:
        if body is None:
            conn.request('GET', path)
        else:
            conn.request('POST', path, json.dumps(body, allow_nan=False).encode(),
                         {'Content-Type': 'application/json'})
        with conn.getresponse() as response:
            if response.status != 200 or (response.length is not None and response.length > limit):
                raise ValueError
            if cleanup:
                return
            data = bytearray()
            while True:
                image_check(handler, deadline)
                block = response.read1(min(65536, limit + 1 - len(data)))
                if not block:
                    break
                data.extend(block)
                if len(data) > limit:
                    raise ValueError
            if response.length:
                raise ValueError
            if path.startswith('/view?'):
                if not data.startswith(b'\x89PNG\r\n\x1a\n'):
                    raise ValueError
                return data
            return json.loads(data)
    finally:
        conn.close()


def image_request(handler, headers, size):
    if size > 65536:
        raise ImageRequestError('body_too_large')
    if not size or headers.get('content-encoding', 'identity').lower() != 'identity':
        raise ImageRequestError('invalid_body')
    try:
        raw = handler.rfile.read(size)
        if len(raw) != size:
            raise ImageDisconnected
        args = json.loads(raw.decode('utf-8'))
        json.dumps(args, ensure_ascii=False, allow_nan=False).encode()
    except (ValueError, RecursionError):
        raise ImageRequestError('invalid_json')
    allowed = {'prompt', 'negative_prompt', 'model', 'size', 'n', 'response_format', 'seed', 'steps', 'cfg'}
    if not isinstance(args, dict) or args.keys() - allowed:
        raise ImageRequestError('unsupported_parameter')
    for key in ('prompt', 'negative_prompt', 'model'):
        text = args.get(key, '')
        if (not isinstance(text, str) or len(text) > (256 if key == 'model' else 4096)
                or '\x00' in text or (key == 'prompt' and not text.strip())):
            raise ImageRequestError('invalid_' + key)
    if args.get('response_format', 'b64_json') != 'b64_json':
        raise ImageRequestError('unsupported_response_format')
    for key, low, high in [('n', 1, 4), ('steps', 1, 100), ('seed', -1, 2**63 - 1)]:
        if key in args and (type(args[key]) is not int or not low <= args[key] <= high):
            raise ImageRequestError('invalid_' + key)
    if 'cfg' in args and (type(args['cfg']) not in (int, float) or not 0 < args['cfg'] <= 30):
        raise ImageRequestError('invalid_cfg')
    if args.get('size', 'auto') != 'auto':
        if not isinstance(args['size'], str) or not re.fullmatch('[1-9][0-9]{2,3}x[1-9][0-9]{2,3}', args['size']):
            raise ImageRequestError('invalid_size')
        args['width'], args['height'] = map(int, args['size'].split('x'))
    return args


def image_path(name):
    return (isinstance(name, str) and 0 < len(name) <= 512
            and all(part not in ('', '.', '..') and re.fullmatch(r'[\w. -]+', part)
                    for part in name.split('/')))


def image_workflow(deployment, family, args):
    defaults = family['defaults']
    width, height = args.get('width', defaults['Width']), args.get('height', defaults['Height'])
    n = args.get('n', 1)
    if (any(not 256 <= x <= 2048 or x % family['step'] for x in (width, height))
            or width * height * n > 4194304):
        raise ImageRequestError('invalid_size')
    if 'negative_prompt' in args and not family['negative']:
        raise ImageRequestError('unsupported_negative_prompt')
    if 'cfg' in args and not family['guidance']:
        raise ImageRequestError('unsupported_cfg')
    negative = args.get('negative_prompt', '')
    if not negative.strip():
        negative = defaults['Negative']
    steps, cfg = args.get('steps', defaults['Steps']), args.get('cfg', defaults['CFG'])
    seed = args.get('seed', -1)
    lora = deployment.get('lora', '')
    values = dict(prompt=args['prompt'], negative_prompt=negative, width=width, height=height,
                  n=n, steps=steps, cfg=cfg, seed=secrets.randbits(50) if seed == -1 else seed,
                  unet=deployment['unet'], lora=lora, lora_strength=deployment.get('lora_strength') or 1)
    graphs = family['graphs']
    key = 'lora' if lora else ''
    if steps == defaults['Steps'] and key + '/default' in graphs:
        key += '/default'
    elif cfg <= 1 and not negative and key + '/zero' in graphs:
        key += '/zero'
    graph = {}
    for node_id, node in graphs[key].items():
        inputs = {k: values[v['param']] if isinstance(v, dict) and 'param' in v else v
                  for k, v in node['inputs'].items()}
        graph[node_id] = dict(node, inputs=inputs)
        if node['class_type'] == 'SaveImage':
            output = node_id
    return graph, output, n


def image_generate(handler, deadline, graph, output, n):
    job = str(uuid.uuid4())
    try:
        result = image_fetch(handler, deadline, '/prompt', {'prompt': graph, 'prompt_id': job})
        if result.get('error') or result.get('node_errors') or not re.fullmatch('[a-zA-Z0-9_-]{1,128}', result['prompt_id']):
            raise ValueError
        job = result['prompt_id']
        while True:
            entry = image_fetch(handler, deadline, '/history/' + job).get(job)
            if entry is not None:
                status = entry.get('status', {})
                if status.get('status_str') == 'error':
                    raise ValueError
                if status.get('completed') or status.get('status_str') == 'success' or (not status and entry.get('outputs')):
                    break
            image_check(handler, deadline, 0.5)
    except (ImageDisconnected, TimeoutError):
        # As in comfy.Client, only remove/interrupt this specific job.
        for path, body in [('/queue', {'delete': [job]}), ('/interrupt', {'prompt_id': job})]:
            try:
                image_fetch(handler, deadline, path, body, cleanup=True)
            except (OSError, http.client.HTTPException, ValueError):
                pass
        raise
    files = entry['outputs'][output]['images']
    if not isinstance(files, list) or len(files) != n:
        raise ValueError
    data = []
    remaining = 32 * 1024**2
    for item in files:
        name, folder = item['filename'], item.get('subfolder', '')
        if (item.get('type') != 'output' or not image_path(name) or '/' in name
                or not name.lower().endswith('.png') or (folder != '' and not image_path(folder))):
            raise ValueError
        query = urlencode(dict(filename=name, subfolder=folder, type='output'))
        png = image_fetch(handler, deadline, '/view?' + query, limit=min(remaining, 16 * 1024**2))
        remaining -= len(png)
        data.append({'b64_json': base64.b64encode(png).decode('ascii')})
    return {'created': int(time.time()), 'data': data}


def serve_images(self, method, path, headers, size):
    route = method, path.removesuffix('/')
    if route not in (('GET', '/v1/models'), ('POST', '/v1/images/generations')):
        return self.reply(403)
    try:
        self.connection.settimeout(15)
        args = image_request(self, headers, size) if method == 'POST' else {}
        self.connection.settimeout(IDLE)
        deadline = time.monotonic() + 600
        dep = image_fetch(self, deadline, '/userdata/colaunch.json', limit=65536)
        family = IMAGE_FAMILIES.get(dep['family'])
        model = dep.get('model') or dep['family']
        if (not family or not image_path(dep['unet']) or not dep['unet'].lower().endswith('.gguf')
                or (dep.get('lora', '') != '' and not image_path(dep['lora']))
                or type(dep.get('lora_strength', 1)) not in (int, float)
                or not isinstance(model, str) or not re.fullmatch(r'[\w./-]{1,256}', model)):
            raise ValueError
        if method == 'GET':
            result = {'object': 'list', 'data': [{'id': model, 'object': 'model', 'created': 0, 'owned_by': 'colaunch'}]}
        else:
            if args.get('model', model) not in (model, dep['family']):
                raise ImageRequestError('model_not_found')
            result = image_generate(self, deadline, *image_workflow(dep, family, args))
        status = 200
    except ImageDisconnected:
        return
    except ImageRequestError as exc:
        code = str(exc)
        status = {'body_too_large': 413, 'model_not_found': 404}.get(code, 400)
    except TimeoutError:
        status, code = 504, 'image_timeout'
    except (OSError, http.client.HTTPException, ValueError, KeyError, TypeError, AttributeError, RecursionError):
        status, code = 502, 'image_backend_error'
    if status != 200:
        result = {'error': {'type': 'invalid_request_error' if status < 500 else 'server_error',
                            'code': code, 'message': code.replace('_', ' ')}}
    self.reply(status, body=json.dumps(result, separators=(',', ':')).encode())
