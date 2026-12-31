"""A disk that behaves as real ones do when the power fails: what was written but not flushed yet may be there or not, in any
mixture, in pieces of 512 bytes. It speaks NBD, which QEMU understands."""
import os, random, socket, struct, threading, time

PIECE = 512


class Disk:
    def __init__(self, path, where):
        self.file = os.open(path, os.O_RDWR)
        self.size = os.fstat(self.file).st_size
        self.lock = threading.Lock()
        self.waits = {}  # piece -> all that it has been since the last flush, the newest last
        self.lost = self.flushes = self.sure = self.writes = 0
        self.on = True
        self.due = threading.Event()
        self.cut_at = lambda at: False  # told of each write; True: the power fails there, and nothing more gets through
        self.ill = set()  # pieces that can no longer be read, which the disk says only after a while
        self.slow = 0  # seconds that each request takes
        self.rot = set()  # places, in bytes, where the next write is not kept as it was written, and says nothing of it
        self.server = socket.socket(socket.AF_UNIX)
        self.server.bind(where)
        self.server.listen()
        threading.Thread(target=self.serve, daemon=True).start()

    def piece(self, n):
        return self.waits[n][-1] if n in self.waits else os.pread(self.file, PIECE, n * PIECE)

    def read(self, at, size):
        first, last = at // PIECE, (at + size - 1) // PIECE
        if not any(n in self.waits for n in range(first, last + 1)):
            return os.pread(self.file, size, at)
        whole = b"".join(self.piece(n) for n in range(first, last + 1))
        return whole[at - first * PIECE:][:size]

    def write(self, at, data):
        while data:
            n, skip = divmod(at, PIECE)
            part = data[:PIECE - skip]
            old = self.piece(n)
            self.waits.setdefault(n, []).append(old[:skip] + part + old[skip + len(part):])
            at, data = at + len(part), data[len(part):]

    def flush(self, only=None):
        for n in list(self.waits) if only is None else only:
            if n in self.waits:
                os.pwrite(self.file, self.waits.pop(n)[-1], n * PIECE)

    def cut(self, luck):
        """The power fails. Of each piece any state since the last flush may be the one that is left."""
        with self.lock:
            self.on = False
            for n, states in self.waits.items():
                i = luck.randrange(len(states) + 1)
                self.lost += i != len(states)
                if i:
                    os.pwrite(self.file, states[i - 1], n * PIECE)
            self.waits = {}
        self.server.close()

    def serve(self):
        while True:
            try:
                c, _ = self.server.accept()
            except OSError:
                return
            threading.Thread(target=self.talk, args=(c,), daemon=True).start()

    def talk(self, c):
        def take(n):
            b = bytearray()
            while len(b) < n:
                more = c.recv(n - len(b))
                if not more:
                    raise EOFError
                b += more
            return bytes(b)

        flags = 1 | 4 | 8 | 32 | 64  # flush, FUA, discard, zeroes
        try:
            c.sendall(b"NBDMAGICIHAVEOPT" + struct.pack(">H", 3))
            take(4)
            while True:
                _, option, size = struct.unpack(">QII", take(16))
                more = take(size)
                say = lambda kind, b=b"": c.sendall(struct.pack(">QIII", 0x3E889045565A9, option, kind, len(b)) + b)
                if option in (6, 7):
                    say(3, struct.pack(">HQH", 0, self.size, flags))
                    say(1)
                    if option == 7:
                        break
                elif option == 1:
                    c.sendall(struct.pack(">QH", self.size, flags))
                    break
                elif option == 2:
                    say(1)
                    return
                else:
                    say(1 << 31 | 1)
            while True:
                _, flag, what, handle, at, size = struct.unpack(">IHHQQI", take(28))
                data = take(size) if what == 1 else b""
                back = b""
                time.sleep(self.slow)
                if what == 0 and any(at <= n * PIECE < at + size for n in self.ill):
                    time.sleep(3)
                    c.sendall(struct.pack(">IIQ", 0x67446698, 5, handle))
                    continue
                with self.lock:
                    if not self.on or what == 2:
                        return
                    if what == 0:
                        back = self.read(at, size)
                    elif what in (1, 6):
                        for bad in [bad for bad in self.rot if at <= bad < at + size]:
                            self.rot.remove(bad)
                            data = bytearray(data or bytes(size))
                            data[bad - at] ^= 1
                        self.write(at, data or bytes(size))
                        self.writes += 1
                        if self.cut_at(at):
                            self.on = False
                            self.due.set()
                            return
                        if flag & 1:
                            self.sure += 1
                            self.flush(range(at // PIECE, (at + size - 1) // PIECE + 1))
                    elif what == 3:
                        self.flush()
                        self.flushes += 1
                c.sendall(struct.pack(">IIQ", 0x67446698, 0, handle) + back)
        except (EOFError, OSError):
            pass
        finally:
            c.close()
