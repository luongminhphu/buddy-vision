#!/usr/bin/env python3
"""Plays the house around the machine: a router that gives addresses and tells the time, and a computer with Linux's own
network that programs in the machine talk to. In between is a wire that can lose, double and delay frames.
Needs a network of its own: unshare -rn python3 wire.py <what goes wrong>... -- <emulator> <its arguments>...
  lose=<n> double=<n> late=<n>   each once in so many frames, each way
  pull=<s>                       after so many seconds the cable is out for 3 seconds
  <name>                         what a computer in the house does meanwhile, see below
It gives the emulator "-netdev dgram,id=n,..." and a card, and says what the machine says."""
import fcntl, os, random, select, signal, socket, struct, subprocess, sys, threading, time

signal.signal(signal.SIGTERM, lambda *_: sys.exit(1))  # and the emulator ends too
HERE, THERE = "10.9.0.1", "10.9.0.2"
cut = sys.argv.index("--")
wrong = dict(a.split("=") for a in sys.argv[1:cut] if "=" in a)
plays = [a for a in sys.argv[1:cut] if "=" not in a]
lose, double, late = (int(wrong.get(k, 0)) for k in ("lose", "double", "late"))
once_in = lambda n: n and random.randrange(n) == 0


def ask(name, call, more):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        return fcntl.ioctl(s, call, struct.pack("16s24s", name, more))


tap = os.open("/dev/net/tun", os.O_RDWR)
fcntl.ioctl(tap, 0x400454CA, struct.pack("16sH22x", b"house", 0x1002))
name = lambda a: struct.pack("HH4s8x", socket.AF_INET, 0, socket.inet_aton(a))
ask(b"house", 0x8916, name(HERE))
ask(b"house", 0x891C, name("255.255.255.0"))
for card in (b"house", b"lo"):
    ask(card, 0x8914, struct.pack("H22x", 0x1043))
ours, theirs = socket.socketpair(socket.AF_UNIX, socket.SOCK_DGRAM)
for s in ours, theirs:
    s.setsockopt(socket.SOL_SOCKET, socket.SO_SNDBUF, 4 << 20)
out_until = 0
frames = [0, 0]


def carry(read, write, which):
    waits = []  # those that are late
    while True:
        now = time.monotonic()
        while waits and waits[0][0] <= now:
            write(waits.pop(0)[1])
        ready, _, _ = select.select([read], [], [], max(0, waits[0][0] - now) if waits else None)
        if not ready:
            continue
        frame = os.read(tap, 2000) if read == tap else ours.recv(2000)
        frames[which] += 1
        if once_in(lose) or time.monotonic() < out_until:
            continue
        for _ in range(2 if once_in(double) else 1):
            if once_in(late):
                waits.append((time.monotonic() + random.random() * 0.02, frame))
                waits.sort()
            else:
                write(frame)


def quiet(f):
    def g(x):
        try:
            f(x)
        except (OSError, ValueError): # a program that is tried at random says anything
            pass
    return g


threading.Thread(target=carry, args=(tap, quiet(lambda f: ours.send(f)), 0), daemon=True).start()
threading.Thread(target=carry, args=(ours, quiet(lambda f: os.write(tap, f)), 1), daemon=True).start()


def router():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
    s.setsockopt(socket.SOL_SOCKET, 25, b"house")
    s.bind(("", 67))
    while True:
        b, _ = s.recvfrom(2000)
        said, at = 0, 240
        while b[at] != 255:
            if b[at] == 53:
                said = b[at + 2]
            at += 2 + b[at + 1] if b[at] else 1
        option = lambda n, v: bytes([n, len(v)]) + v
        me = socket.inet_aton(HERE)
        answer = bytes([2, 1, 6, 0]) + b[4:8] + bytes(8) + socket.inet_aton(THERE) + me + bytes(4) + b[28:236] + b[236:240]
        answer += option(53, bytes([2 if said == 1 else 5])) + option(54, me) + option(51, struct.pack(">I", 3600))
        answer += option(1, bytes([255, 255, 255, 0])) + option(3, me) + option(6, me) + option(42, me) + b"\xff"
        s.sendto(answer, ("255.255.255.255", 68))


def clock():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind((HERE, 123))
    while True:
        b, who = s.recvfrom(100)
        now = time.time() + 2208988800
        stamp = struct.pack(">II", int(now), int(now % 1 * 2**32))
        s.sendto(bytes([0x24, 2]) + bytes(22) + b[40:48] + stamp + stamp, who)


def names():  # house.test is here, and there is no other
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind((HERE, 53))
    while True:
        b, who = s.recvfrom(600)
        end = b.index(0, 12) + 5
        known, v4 = b[12:end - 4] == b"\5house\4test\0", b[end - 4:end - 2] == b"\0\1"
        answer = b"\xc0\x0c\0\1\0\1\0\0\0\x3c\0\4" + socket.inet_aton(HERE) if known and v4 else b""
        s.sendto(b[:2] + (b"\x81\x80" if known else b"\x81\x83") + b"\0\1" + (b"\0\1" if answer else b"\0\0") + bytes(4) + b[12:end] + answer, who)


def serve(port, each):
    s = socket.create_server((HERE, port), backlog=500)
    while True:
        c, _ = s.accept()
        threading.Thread(target=quiet(each), args=(c,), daemon=True).start()


def echo(c):
    while b := c.recv(1 << 16):
        c.sendall(b)
    c.close()


def breaks_off(c):
    c.recv(1)
    c.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
    c.close()


def gives(c):  # as much as it is asked for, as fast as it can
    n = int(c.recv(20))
    part = bytes(range(256)) * 256
    while n > 0:
        n -= c.send(part[:n])
    c.close()


def takes(c):
    n = 0
    while b := c.recv(1 << 20):
        n += len(b)
    c.sendall(b"%d" % n)
    c.close()


def says_nothing(c):
    time.sleep(1000)


def datagrams():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP, socket.inet_aton("239.255.255.250") + socket.inet_aton(HERE))
    s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(HERE))
    s.bind(("", 7))
    while True:
        b, who = s.recvfrom(1 << 16)
        s.sendto(b, who if b != b"to all" else ("239.255.255.250", who[1]))


for f in router, clock, names, datagrams:
    threading.Thread(target=quiet(lambda _, f=f: f()), args=(0,), daemon=True).start()
for port, each in (7, echo), (9, breaks_off), (19, gives), (20, takes), (21, says_nothing):
    threading.Thread(target=serve, args=(port, each), daemon=True).start()


def knock(patience=20):
    c = socket.create_connection((THERE, 80), timeout=patience)
    c.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
    return c


def talk(c, b):
    c.sendall(b)
    got = b""
    while len(got) < len(b):
        more = c.recv(1 << 16)
        assert more, "it ended after %d of %d" % (len(got), len(b))
        got += more
    assert got == b, "other bytes came back"


def crowd():  # many at once, some of which go without a word
    all = [knock() for _ in range(200)]
    for round in range(3):
        for i, c in enumerate(all):
            talk(c, b"%d %d" % (round, i) * 100)
        for c in all[round::10]:
            c.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", round % 2, 0))
            c.close()
            all.remove(c)
    [c.close() for c in all]
    return "200 at once"


def short():
    since = time.monotonic()
    for i in range(1000):
        with knock() as c:
            talk(c, b"%d" % i)
    return "1000 short ones, %d us each" % ((time.monotonic() - since) * 1000)


def back_and_forth():
    c, took = knock(), []
    for i in range(3000):
        since = time.perf_counter()
        talk(c, b"x" * 100)
        took.append(time.perf_counter() - since)
    took.sort()
    return "there and back in %d us, 99 of 100 within %d" % (took[1500] * 1e6, took[2970] * 1e6)


def large():
    c, all = knock(60), os.urandom(3 << 20)
    threading.Thread(target=c.sendall, args=(all,), daemon=True).start()
    got = bytearray()
    while len(got) < len(all):
        got += c.recv(1 << 20)
    assert got == all, "other bytes came back"
    return "3 MB there and back"


def flood():  # of first packets that nobody means, while somebody who does comes in
    raw = socket.socket(socket.AF_INET, socket.SOCK_RAW, socket.IPPROTO_TCP)
    end = time.monotonic() + 2

    def sum16(b):
        s = sum(struct.unpack(">%dH" % (len(b) // 2), b))
        return ~((s & 0xFFFF) + (s >> 16)) & 0xFFFF

    def pour():
        while time.monotonic() < end:
            head = struct.pack(">HHIIHHHH", random.randrange(1024, 32000), 80, random.getrandbits(32), 0, 0x5002, 1000, 0, 0)
            s = sum16(socket.inet_aton(HERE) + socket.inet_aton(THERE) + struct.pack(">HH", 6, 20) + head)
            raw.sendto(head[:16] + struct.pack(">HH", s, 0), (THERE, 0))
            time.sleep(0.0003)  # or the wire here loses most of them

    threading.Thread(target=pour, daemon=True).start()
    n = 0
    while time.monotonic() < end:
        with knock() as c:
            talk(c, b"I mean it")
        n += 1
    assert n > 5, "only %d came in" % n
    return "%d came in beside a flood" % n


def finish():
    talk(knock(), b"that was all")
    return "the last one"


with subprocess.Popen(sys.argv[cut + 1:] + ["-netdev", f"dgram,id=n,local.type=fd,local.str={theirs.fileno()}"], pass_fds=[theirs.fileno()], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE) as p:
    def pull():
        global out_until
        time.sleep(float(wrong["pull"]))
        out_until = time.monotonic() + 3

    def play():
        for what in plays:
            try:
                print("house: %s, fine" % globals()[what](), flush=True)
            except (OSError, AssertionError) as e:
                print("house: %s WRONG: %r" % (what, e), flush=True)

    if "pull" in wrong:
        threading.Thread(target=pull, daemon=True).start()
    try:
        for line in p.stdout:
            sys.stdout.buffer.write(line)
            sys.stdout.flush()
            if line.startswith(b"open") and plays:
                threading.Thread(target=play, daemon=True).start()
    finally:
        p.kill()
    print("house: %d frames to the machine, %d from it" % tuple(frames))
