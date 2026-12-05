def _colaunch_install(target_name, session, ports, frame_size, window, stream_limit):
    import asyncio
    import base64
    import binascii
    import os
    import socket
    import time

    # execute_request and the shell comm callbacks share this ipykernel loop.
    # Socket I/O is nonblocking and all comm sends stay on that same loop.
    loop = asyncio.get_running_loop()
    manager = get_ipython().kernel.comm_manager
    allowed = frozenset(ports)
    streams = {}
    channel = None
    lease = None
    send_lock = asyncio.Lock()
    tokens = 64.0
    last_send = time.monotonic()
    home = os.environ.get("COLAUNCH_HOME") or (
        "/content/colaunch" if os.path.isdir("/content") else os.path.expanduser("~/.colaunch"))
    activity = os.path.join(home, "activity")
    last_activity = float("-inf")

    def mark_activity():
        nonlocal last_activity
        now = time.monotonic()
        if now - last_activity < 10:
            return
        last_activity = now
        try:
            with open(activity, "a") as marker:
                # A previous relay or the watchdog may have just touched it.
                age = time.time() - os.fstat(marker.fileno()).st_mtime
                if 0 <= age < 10:
                    last_activity = now - age
                else:
                    os.utime(activity, None)
        except OSError:
            pass  # The watchdog directory may not exist yet.

    async def send(op, stream_id, **fields):
        nonlocal tokens, last_send
        # Jupyter Server limits IOPub message rate across the entire channel.
        # Allow short bursts and pace all stream tasks below its default limit.
        async with send_lock:
            while True:
                now = time.monotonic()
                tokens = min(64.0, tokens + (now - last_send) * 400)
                last_send = now
                if tokens >= 1:
                    tokens -= 1
                    break
                await asyncio.sleep((1 - tokens) / 400)
            if channel is not None:
                channel.send(dict(op=op, id=stream_id, **fields))
                if op == "data":
                    mark_activity()

    class Stream:
        def __init__(self, stream_id):
            self.id = stream_id
            self.sock = None
            self.task = None
            self.closing = False
            self.opened = False
            self.inbound = asyncio.Queue(window + 1)  # room for FIN
            self.pending = 0
            self.peer_fin = False
            self.outstanding = 0
            self.can_read = asyncio.Event()
            self.can_read.set()

        def stop(self):
            if not self.closing:
                self.closing = True
                self.task.cancel()

        def finished(self, task):
            del streams[self.id]
            if self.sock is not None:
                self.sock.close()
            if not task.cancelled():
                task.result()

        def receive(self, frame):
            if self.closing:
                return True
            op = frame.get("op")
            if op == "reset":
                self.stop()
                return True
            if not self.opened:
                return False
            if op == "data" and not self.peer_fin and self.pending < window:
                encoded = frame.get("data")
                if not isinstance(encoded, str) or len(encoded) > (frame_size + 2) // 3 * 4:
                    return False
                try:
                    chunk = base64.b64decode(encoded, validate=True)
                except (ValueError, binascii.Error):
                    return False
                if 0 < len(chunk) <= frame_size:
                    self.pending += 1
                    self.inbound.put_nowait(chunk)
                    return True
            if op == "fin" and not self.peer_fin:
                self.peer_fin = True
                self.inbound.put_nowait(None)
                return True
            n = frame.get("n")
            if op == "credit" and type(n) is int and 0 < n <= self.outstanding:
                self.outstanding -= n
                self.can_read.set()
                return True
            return False

        async def to_tcp(self):
            while True:
                chunk = await self.inbound.get()
                if chunk is None:
                    self.sock.shutdown(socket.SHUT_WR)
                    return
                await loop.sock_sendall(self.sock, chunk)
                mark_activity()
                await send("credit", self.id, n=1)
                self.pending -= 1

        async def from_tcp(self):
            while True:
                if self.outstanding == window:
                    self.can_read.clear()
                    await self.can_read.wait()
                chunk = await loop.sock_recv(self.sock, frame_size)
                if not chunk:
                    await send("fin", self.id)
                    return
                self.outstanding += 1
                await send("data", self.id, data=base64.b64encode(chunk).decode("ascii"))

        async def run(self, port):
            transfers = ()
            try:
                self.sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
                self.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
                self.sock.setblocking(False)
                await asyncio.wait_for(loop.sock_connect(self.sock, ("127.0.0.1", port)), 5)
                await send("opened", self.id)
                self.opened = True
                transfers = (loop.create_task(self.to_tcp()), loop.create_task(self.from_tcp()))
                await asyncio.gather(*transfers)
            except asyncio.TimeoutError:
                await send("error", self.id, code="timeout")
            except ConnectionRefusedError:
                await send("error", self.id, code="refused")
            except OSError:
                await send("error", self.id, code="io")
            finally:
                for task in transfers:
                    task.cancel()
                await asyncio.gather(*transfers, return_exceptions=True)

    def close():
        nonlocal channel
        lease.cancel()
        try:
            if channel is None:
                manager.unregister_target(target_name, target)
            else:
                comm, channel = channel, None
                comm.close()
        finally:
            for stream in streams.values():
                stream.stop()

    def renew():
        nonlocal lease
        if lease is not None:
            lease.cancel()
        lease = loop.call_later(45, close)

    def on_message(msg):
        if msg["header"].get("session") != session:
            return
        frame = msg["content"].get("data")
        if not isinstance(frame, dict):
            return
        op, stream_id = frame.get("op"), frame.get("id")
        if op == "ping" and stream_id is None:
            renew()
            channel.send(dict(op="pong"))
            return
        if not isinstance(stream_id, str) or not 1 <= len(stream_id) <= 20 or not stream_id.isascii() or not stream_id.isdecimal():
            return
        stream = streams.get(stream_id)
        if op == "open" and stream is None:
            port = frame.get("port")
            if type(port) is not int or port not in allowed:
                channel.send(dict(op="error", id=stream_id, code="port"))
            elif len(streams) >= stream_limit:
                channel.send(dict(op="error", id=stream_id, code="busy"))
            else:
                stream = streams[stream_id] = Stream(stream_id)
                stream.task = loop.create_task(stream.run(port))
                stream.task.add_done_callback(stream.finished)
        elif stream is not None and not stream.receive(frame):
            stream.stop()
            channel.send(dict(op="error", id=stream_id, code="protocol"))

    def target(comm, msg):
        nonlocal channel
        if msg["header"].get("session") != session:
            comm.close()
            return
        manager.unregister_target(target_name, target)
        channel = comm
        comm.on_msg(on_message)
        comm.on_close(lambda _: close())
        renew()
        comm.send(dict(op="ready"))

    manager.register_target(target_name, target)
    renew()
