# The box end of Hexaship's way out where no unix socket can be mounted into a box (macOS: the boxes run in the podman machine
# VM, and a socket made on the Mac cannot be opened there). It listens on 127.0.0.1:PORT and carries every connection over its
# own stdin and stdout, which `podman exec` joins to the host's proxy (bridge.go). It adds no way out: the host end only ever
# connects these streams to the same proxy socket a Linux box has mounted.
#
# Frame: stream (4 bytes), kind (1), length (4), then that many bytes.
import asyncio, struct, sys

HDR = struct.Struct('>IBI')
OPEN, DATA, EOF, CLOSE, ACK = 1, 2, 3, 4, 5
WINDOW, CHUNK = 256 * 1024, 32 * 1024


class Stream:
    def __init__(self, writer):
        self.writer, self.credit, self.more, self.inbox, self.closed = writer, WINDOW, asyncio.Event(), asyncio.Queue(), False

    def close(self):  # the host end dropped it: the program that connected must see that now
        self.closed = True
        self.more.set()
        self.inbox.put_nowait(None)
        self.writer.close()


async def main(port, ready):
    loop = asyncio.get_running_loop()
    frames = asyncio.StreamReader()
    await loop.connect_read_pipe(lambda: asyncio.StreamReaderProtocol(frames), sys.stdin.buffer)
    transport, protocol = await loop.connect_write_pipe(asyncio.streams.FlowControlMixin, sys.stdout.buffer)
    out = asyncio.StreamWriter(transport, protocol, None, loop)
    streams, last = {}, [0]
    draining = asyncio.Lock()

    async def send(sid, kind, data=b''):
        out.write(HDR.pack(sid, kind, len(data)) + data)
        # One waiter at a time: before Python 3.12 a second drain() on a full pipe fails an assertion, and the stream is lost.
        async with draining:
            await out.drain()

    async def up(sid, s, reader):
        while True:
            while s.credit <= 0 and not s.closed:
                s.more.clear()
                await s.more.wait()
            if s.closed:
                return
            data = await reader.read(min(CHUNK, s.credit))
            if s.closed:
                return
            if not data:
                await send(sid, EOF)
                return
            s.credit -= len(data)
            await send(sid, DATA, data)

    async def down(sid, s, writer):
        while True:
            data = await s.inbox.get()
            if data is None:
                if not s.closed and writer.can_write_eof():
                    writer.write_eof()
                return
            writer.write(data)
            await writer.drain()
            await send(sid, ACK, struct.pack('>I', len(data)))

    async def serve(reader, writer):
        last[0] += 1
        sid, s = last[0], Stream(writer)
        streams[sid] = s
        tasks = []
        try:
            await send(sid, OPEN)
            tasks = [loop.create_task(up(sid, s, reader)), loop.create_task(down(sid, s, writer))]
            for done in asyncio.as_completed(tasks):
                await done
        except (OSError, RuntimeError):
            pass
        finally:
            for t in tasks:
                t.cancel()
            streams.pop(sid, None)
            writer.close()
            if not s.closed:
                await send(sid, CLOSE)

    server = await asyncio.start_server(serve, '127.0.0.1', port)
    if ready:
        open(ready, 'w').close()
    async with server:
        try:
            while True:
                sid, kind, n = HDR.unpack(await frames.readexactly(HDR.size))
                if n > CHUNK:
                    break
                data = await frames.readexactly(n)
                s = streams.get(sid)
                if s is None:
                    continue
                if kind == DATA:
                    s.inbox.put_nowait(data)
                elif kind == EOF:
                    s.inbox.put_nowait(None)
                elif kind == ACK:
                    s.credit += struct.unpack('>I', data)[0]
                    s.more.set()
                elif kind == CLOSE:
                    s.close()
        except asyncio.IncompleteReadError:
            pass


asyncio.run(main(int(sys.argv[1]), sys.argv[2] if len(sys.argv) > 2 else ''))
