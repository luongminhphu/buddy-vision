"""Plays the house around the machine: a router that gives addresses, knows names and tells the time. It needs a network of its
own: unshare -rn."""
import fcntl, os, socket, struct, threading, time

HERE, THERE = "10.9.0.1", "10.9.0.2"
off = 0.0  # how wrong the time is that it tells
lasts = 3600  # for how long it gives an address, in seconds
gives = True
tells = True  # the time


def begin():
    def ask(name, call, more):
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            return fcntl.ioctl(s, call, struct.pack("16s24s", name, more))

    tap = os.open("/dev/net/tun", os.O_RDWR)
    fcntl.ioctl(tap, 0x400454CA, struct.pack("16sH22x", b"house", 0x1002))
    fcntl.ioctl(tap, 0x400454CB, 1)  # it stays when the emulator goes
    os.close(tap)
    name = lambda a: struct.pack("HH4s8x", socket.AF_INET, 0, socket.inet_aton(a))
    ask(b"house", 0x8916, name(HERE))
    ask(b"house", 0x891C, name("255.255.255.0"))
    for card in (b"house", b"lo"):
        ask(card, 0x8914, struct.pack("H22x", 0x1043))
    for f in router, clock, names:
        threading.Thread(target=f, daemon=True).start()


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
        if not gives:
            continue
        option = lambda n, v: bytes([n, len(v)]) + v
        me = socket.inet_aton(HERE)
        answer = bytes([2, 1, 6, 0]) + b[4:8] + bytes(8) + socket.inet_aton(THERE) + me + bytes(4) + b[28:236] + b[236:240]
        answer += option(53, bytes([2 if said == 1 else 5])) + option(54, me) + option(51, struct.pack(">I", lasts))
        answer += option(1, bytes([255, 255, 255, 0])) + option(3, me) + option(6, me) + option(42, me) + b"\xff"
        s.sendto(answer, ("255.255.255.255", 68))


def clock():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind((HERE, 123))
    while True:
        b, who = s.recvfrom(100)
        if not tells:
            continue
        now = time.time() + off + 2208988800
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


def has(address, end):
    """Another machine of the house that has this address, until "end"."""
    s = socket.socket(socket.AF_PACKET, socket.SOCK_DGRAM, socket.htons(0x0806))
    s.bind(("house", 0x0806))
    s.settimeout(0.5)
    me, at = b"\x02\x00\x00\x00\x00\x77", socket.inet_aton(address)
    while not end.is_set():
        try:
            b, whom = s.recvfrom(100)
        except TimeoutError:
            continue
        if b[6:8] == b"\x00\x01" and b[24:28] == at and b[8:14] != me:
            s.sendto(b[:6] + b"\x00\x02" + me + at + b[8:18], ("house", 0x0806, 0, 0, b[8:14]))
