#!/usr/bin/env python3
"""Tries Buddy OS on an emulated machine: unshare -rn python3 try.py <arch> <folder that prepare.sh made> <trial>...
A program that stands in for the app does what the trial asks, see program/. Without the name of a trial it lists them."""
import json, os, random, re, shutil, socket, subprocess, sys, tempfile, traceback, threading, time, zlib

import house
from disk import Disk

ARCH, MADE = sys.argv[1], sys.argv[2]
SEED = int(os.environ.get("SEED", time.time_ns() % 1_000_000))
luck = random.Random(SEED)
KVM = os.path.exists("/dev/kvm") and ARCH == {"aarch64": "arm64"}.get(os.uname().machine, os.uname().machine)
SLOW = 1 if KVM else 5  # how much longer things take when each instruction is played


PLACES = (4 + 64) << 20  # where the places for systems begin, and how large each is: ../image/disk.sh, prepare.sh
PLACE = 48 << 20
SIGN = os.path.join(os.path.dirname(os.path.abspath(__file__)), "../image/sign.sh")


class Machine:
    def __init__(self, usb=False, image="disk.img", size=2 << 30):
        self.usb = usb
        self.home = tempfile.mkdtemp(prefix="buddy-try-")
        self.image = f"{self.home}/disk"
        subprocess.run(["cp", "--sparse=always", f"{MADE}/{image}", self.image], check=True)
        os.truncate(self.image, size)
        shutil.copy(f"{MADE}/vars", f"{self.home}/vars")
        self.words, self.lost, self.starts = "", 0, 0
        self.emulator = None
        self.more = []  # words for the emulator
        self.memory = "1024"
        self.tap = "tap,id=n,ifname=house,script=no,downscript=no"

    def drive(self, at):
        """The disk as the emulator sees it: one that forgets what was not flushed."""
        self.disk = Disk(self.image, f"{at}.disk")
        return f"driver=nbd,node-name=d,server.type=unix,server.path={at}.disk,cache.direct=on"

    def on(self):
        at = f"{self.home}/{self.starts}"
        self.starts += 1
        blockdev = self.drive(at)
        kvm = ["-accel", "kvm", "-cpu", "host"] if KVM else []
        machine = {
            "x86_64": ["qemu-system-x86_64", "-machine", "q35", "-cpu", "max", "-device", "e1000e,netdev=n,id=card,mac=52:54:00:00:00:01,romfile=",
                       "-global", "ICH9-LPC.noreboot=off"],  # its watchdog is the one that Intel's chips have,
            "arm64": ["qemu-system-aarch64", "-machine", "virt,acpi=off", "-cpu", "cortex-a76", "-device", "virtio-net-pci,netdev=n,id=card,mac=52:54:00:00:00:01,romfile=",
                      "-device", "virtio-rng-pci", "-device", "i6300esb"],
        }[ARCH]
        drive = ["-device", "qemu-xhci", "-device", "usb-storage,drive=d,bootindex=0"] if self.usb else ["-device", "nvme,drive=d,serial=1,bootindex=0"]
        self.emulator = subprocess.Popen(machine + kvm + [
            "-smp", "4", "-m", self.memory, "-display", "none", "-serial", "stdio", "-qmp", f"unix:{at}.qmp,server,nowait",
            "-drive", f"if=pflash,format=raw,readonly=on,file={MADE}/code", "-drive", f"if=pflash,format=raw,file={self.home}/vars",
            "-blockdev", blockdev,
            "-netdev", self.tap,
        ] + drive + self.more, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.at = at
        self.began = time.monotonic()
        said = len(self.words)
        threading.Thread(target=self.hear, args=(self.emulator,), daemon=True).start()
        while "BdsDxe: loading" not in self.words[said:] and time.monotonic() < self.began + 20 * SLOW:
            time.sleep(0.02)
        if "BdsDxe: loading" not in self.words[said:]:
            # Seen on GitHub, a machine in a machine: the firmware, which is not ours, waits for ever before it reads any disk.
            print("   the emulator stood still from the start: once more", flush=True)
            self.cut()
            return self.on()
        return self

    def hear(self, emulator):
        while b := os.read(emulator.stdout.fileno(), 4096):
            text = b.decode(errors="replace")
            self.words += text
            if os.environ.get("LOUD"):
                print(text, end="", flush=True)

    def cut(self):
        """The power fails."""
        self.disk.cut(luck)
        self.emulator.kill()
        self.emulator.wait()
        self.lost += self.disk.lost
        if os.environ.get("LOUD"):
            print(f"[{self.disk.writes} writes, {self.disk.sure} of them sure, {self.disk.flushes} flushes, {self.disk.lost} lost]")

    def monitor(self, what, **more):
        with socket.socket(socket.AF_UNIX) as s:
            s.connect(f"{self.at}.qmp")
            f = s.makefile("rw")
            f.readline()
            for say in {"execute": "qmp_capabilities"}, {"execute": what, "arguments": more}:
                f.write(json.dumps(say) + "\n")
                f.flush()
                while "return" not in (said := json.loads(f.readline())):
                    assert "error" not in said, said
            return said["return"]

    def where(self):
        """What the emulator does, for a trial that failed."""
        if self.emulator.poll() is not None:
            return f"the emulator ended with {self.emulator.returncode}"
        lines = self.monitor("human-monitor-command", **{"command-line": "info registers -a"}).splitlines()
        lines = [l for l in lines if re.match(r"CPU#|RIP=| ?PC=|CR3=", l.strip())]
        return f"{self.disk.writes} writes, {self.disk.flushes} flushes\n" + "\n".join(lines)

    def ask(self, line, wait=20, at=house.THERE):
        with socket.create_connection((at, 7000), timeout=wait) as s:
            s.settimeout(wait)
            s.sendall(line.encode() + b"\n")
            said = s.makefile().readline().strip()
            if not said:
                raise ConnectionError("no answer")
            return said

    def until(self, line, good, wait):
        """Asks until the answer is good."""
        end = time.monotonic() + wait
        said = None
        while time.monotonic() < end:
            try:
                said = self.ask(line, 3)
                if good(said):
                    return said
            except OSError as e:
                said = e
            time.sleep(0.05)
        raise AssertionError(f"{line!r} after {wait} s: {said}")

    def ready(self, system=None, wait=30 * SLOW):
        said = self.until("init state", lambda s: s.startswith("ok") and (system is None or f"running={system} " in s), wait)
        return said

    def give(self, system):
        """Hands a new system over, as the app would after a download. A name, or the bytes themselves."""
        data = system if isinstance(system, bytes) else open(f"{MADE}/{system}", "rb").read()
        with socket.create_server((house.HERE, 0)) as s:
            def send():
                c, _ = s.accept()
                with c:
                    c.sendall(data)
            threading.Thread(target=send, daemon=True).start()
            assert self.ask(f"fetch {house.HERE}:{s.getsockname()[1]} {len(data)}", 60) == "ok"

    def restart(self):
        try:
            is_(self.ask("init restart"), "ok")
        except OSError:
            pass  # the program may be gone before it has passed the answer on

    def install(self, system):
        self.give(system)
        return self.ask("init install /data/spoke/new.tar", 60)


def is_(a, b):
    assert a == b, f"{a!r} is not {b!r}"


def first_start(m):
    """The disk grows to its size, the program runs without rights, with the network and the right time."""
    house.off = 86400.0
    m.on().ready("s100")
    print(f"   {time.monotonic() - m.began:.1f} s from power to the first answer, in an emulator")
    free = int(re.search(r"MemAvailable: +(\d+)", m.ask("read /proc/meminfo"))[1])
    print(f"   {(1 << 20) // 1024 - free // 1024} MB of 1024 are in use, the kernel's included")
    assert m.ask("touch /data/x").startswith("error Permission denied")
    assert m.ask("touch /bin/x").startswith("error Read-only")
    is_(m.ask("alone"), "1")  # it does not even see the other processes
    m.until("clock", lambda s: abs(int(s) / 1000 - time.time() - house.off) < 2, 30)
    assert house.HERE in m.ask("name house.test")
    assert int(m.ask("read /sys/class/block/nvme0n1p4/size")) * 512 > 1.8 * 2**30
    is_(m.ask("init nonsense"), "error what?")
    assert m.ask("init install /etc/passwd").startswith("error not a file of the app")
    m.monitor("system_reset")  # and without a word before
    time.sleep(1)
    m.ready("s100")
    assert "SigBlk:\t0000000000000000|" in m.ask("read /proc/self/status")
    # A machine without a clock of its own goes on from when it was last, though nobody tells the time.
    m.restart()
    m.ready("s100")
    m.cut()
    house.tells, m.more = False, ["-rtc", "base=2000-01-01"]
    m.on().ready("s100")
    late = time.time() + house.off - int(m.ask("clock")) / 1000
    assert 0 < late < 60 * SLOW, late
    house.tells = True


def falls(m):
    """A program that ends is started again, and nothing of the old one is left."""
    m.on().ready()
    for i in range(3):
        is_(m.ask("stay"), "ok")
        is_(m.ask("alone"), "2")
        began = time.monotonic()
        try:
            m.ask("crash")
        except OSError:
            pass
        m.until("alone", lambda s: s == "1", 20 * SLOW)
        print(f"   there again after {time.monotonic() - began:.2f} s")


def stands(m):
    """A program that stands still is noticed and started again. One that never said it is alive may take as long as it likes."""
    m.on().ready("s100")
    is_(m.install("s220"), "ok s220")
    m.restart()
    m.ready("s220")
    is_(m.ask("init keep"), "ok")
    app, db = m.ask("pid"), m.until("read /run/db/pid", str.isdigit, 30)
    time.sleep(230)  # the app has said nothing yet, as during a long recovery
    is_(m.ask("pid"), app)
    is_(m.ask("read /run/db/pid"), db)
    is_(m.ask("beat"), "ok")
    time.sleep(30)
    is_(m.ask("pid"), app)
    began = time.monotonic()
    is_(m.ask("put /tmp/stall x"), "ok")
    quiet(m.ask, "freeze", 3)
    m.until("pid", lambda s: s != app, 260)
    print(f"   the app is there again {time.monotonic() - began:.0f} s after it stood still")
    m.until("read /run/db/pid", lambda s: s.isdigit() and s != db, 60)
    print(f"   and the database after {time.monotonic() - began:.0f} s")
    assert "buddy-spoke stands still" in m.words and "buddy-db stands still" in m.words
    assert m.words.count("BdsDxe: starting") == 2, "only the programs started again"


def greed(m):
    """A program that eats all memory is ended alone, and one that wants threads without end gets no more."""
    m.on().ready()
    assert int(m.ask("threads", 60)) < 4100
    m.monitor("system_reset")
    m.ready()
    try:
        m.ask("eat", 60 * SLOW)
        raise AssertionError("it was not ended")
    except OSError:
        pass
    m.ready()
    assert int(m.ask("read /sys/fs/cgroup/buddy-spoke/memory.events").split("oom_kill ")[1].split("|")[0]) >= 1


DATA = PLACES + 2 * PLACE  # where the last partition begins
FIRST, COPY = DATA, DATA + 32768 * 4096  # the first block of the data, and the first copy of it


def hurt(m, *where):
    """Damages the disk itself, and gives back what was there."""
    with open(m.image, "r+b") as f:
        was = [(at, os.pread(f.fileno(), size, at)) for at, size in where]
        for at, size in where:
            os.pwrite(f.fileno(), luck.randbytes(size), at)
    return was


def no_data(m):
    """The data cannot be read any more: the program runs all the same, and knows. Once it can be read again, it is there."""
    m.on().ready()
    is_(m.ask("write 1"), "ok")
    assert m.ask("init repair").startswith("error the data is not broken")
    m.cut()
    hurt(m, (FIRST + 1024 + 1020, 4))
    m.on().ready()
    is_(m.ask("read records"), "1")  # half of its head was old
    m.cut()
    was = hurt(m, (FIRST, 1 << 20), (COPY, 1 << 20))
    m.on().ready(wait=60 + 30 * SLOW)
    assert "BUDDY_DATA_LOST" in m.ask("env")
    assert m.ask("read records").startswith("error")
    assert m.ask("touch /data/x").startswith("error Permission denied")
    for at, back in was:  # as if its cable were in again
        os.pwrite(m.disk.file, back, at)
    m.until("read records", lambda s: s == "1", 120 + 30 * SLOW)
    m.cut()
    hurt(m, (FIRST, 1 << 20), (COPY, 1 << 20))
    m.on().ready(wait=60 + 30 * SLOW)
    repaired(m)  # and how the tool ended was not taken away by who waits for the programs
    m.restart()
    m.until("env", lambda s: "HOME" in s and "BUDDY_DATA_LOST" not in s, 60 * SLOW)


def repaired(m):
    is_(m.ask("init repair"), "ok")
    return m.until("init state", lambda s: s.endswith("repair=done"), 100)


def long_repair(m):
    """While the data is repaired, on a slow disk, the door says how far it is and opens for nothing else. A power cut in the
    middle of it does no more harm, and one that cannot be done says why."""
    m.on().ready()
    is_(m.ask("write 1"), "ok")
    m.cut()
    hurt(m, (FIRST, 1 << 20), (COPY, 1 << 20))
    m.on().ready(wait=60 + 30 * SLOW)
    m.disk.slow = 0.1
    is_(m.ask("init repair"), "ok")
    seen = set()
    end = time.monotonic() + 60
    while len(seen) < 2 and time.monotonic() < end:
        state = m.ask("init state")
        seen.add(re.search(r"repair=(\d+)$", state)[1])
        for no in "repair", "restart", "keep", "install /data/spoke/new.tar", "again buddy-spoke", "stick":
            is_(m.ask("init " + no), "error the data is being repaired")
    assert len(seen) >= 2, f"it says nothing of how far it is: {seen}"
    m.cut()  # in the middle of it
    said = m.on().ready(wait=60 + 30 * SLOW)
    assert "repair=" not in said
    if "BUDDY_DATA_LOST" in m.ask("env"):
        repaired(m)
        m.restart()
    m.until("env", lambda s: "HOME" in s and "BUDDY_DATA_LOST" not in s, 60 * SLOW)
    m.cut()
    hurt(m, (FIRST, 1 << 20), (COPY, 1 << 20))
    m.on().ready(wait=60 + 30 * SLOW)
    m.disk.ill = {(FIRST + (64 << 20)) // 512 + n for n in range(0, 1 << 16, 8)} | {DATA // 512 + 2}
    is_(m.ask("init repair"), "ok")
    state = m.until("init state", lambda s: "repair=failed why=e2fsck" in s, 120 + 60 * SLOW)
    print(f"   {state.split('why=')[1]}")


def two_dogs(m):
    """A machine with two watchdogs: both are fed."""
    if ARCH != "arm64":
        return print("   the emulator's second one needs ARM")
    m.more = ["-device", "i6300esb"]
    m.on().ready()
    assert "watchdog1" in m.ask("list /sys/class/watchdog")
    m.until("read /proc/uptime", lambda s: float(s.split()[0]) > 100, 120)
    assert m.words.count("BdsDxe: starting") == 1


def other_disk(m):
    """A second disk with Buddy OS is there, such as an old memory card: only the one that the machine started from is used."""
    if ARCH != "x86_64":
        return print("   the emulator's memory card needs a PC")
    m.on().ready()
    is_(m.ask("write old"), "ok")
    m.cut()
    subprocess.run(["cp", "--sparse=always", m.image, m.image + "2"], check=True)
    m.on().ready()
    is_(m.ask("write new"), "ok")
    m.cut()
    m.more = ["-drive", f"if=none,id=card2,format=raw,file={m.image}2", "-device", "sdhci-pci", "-device", "sd-card,drive=card2"]
    m.on().ready()
    is_(m.ask("read records"), "old|new")
    assert "mmcblk0p1" in m.ask("list /sys/class/block")


def power(m):
    """The power fails again and again while the program writes. What it was told is on the disk must be there."""
    known = []
    for turn in range(int(os.environ.get("CUTS", 5))):
        m.on().ready("s100")
        there = [] if turn == 0 else [int(n) for n in m.ask("read records").split("|")]
        # All that was promised, in order, and at most the one that was under way.
        assert there[:len(known)] == known and len(there) <= len(known) + 1, f"turn {turn}: {len(there)} records, {len(known)} promised"
        known = there
        end = time.monotonic() + luck.random() * 4
        while time.monotonic() < end or len(known) < 5:
            assert m.ask(f"write {len(known)}") == "ok"
            known.append(len(known))
            if luck.randrange(30) == 0:
                m.ask(f"litter {luck.randrange(4)}")
        # And in the middle of one more, perhaps.
        t = threading.Thread(target=lambda: quiet(m.ask, f"write {len(known)}"), daemon=True)
        t.start()
        time.sleep(luck.random() * 0.05)
        m.cut()
    print(f"   {m.starts} cuts, {len(known)} records, {m.lost} pieces of 512 bytes never got to the disk")


def quiet(f, *a):
    try:
        return f(*a)
    except OSError:
        pass


def cuts_at_first(m):
    """The power fails while a new disk is being prepared, at any moment of that."""
    for turn in range(int(os.environ.get("CUTS", 5))):
        m.on()
        mark = m.words.count("starts")
        end = time.monotonic() + 60 * SLOW
        while m.disk.flushes == 0 and time.monotonic() < end:
            time.sleep(0.002)
        time.sleep(luck.random() * 1.5)
        m.cut()
    m.on().ready("s100")
    is_(m.ask("write 1"), "ok")
    print(f"   {m.lost} pieces never got to the disk")


def update(m):
    """A new system is tried, stays once it works, and is the one that starts from then on."""
    m.on().ready("s100")
    is_(m.ask("write before"), "ok")
    said = m.install("s200")
    is_(said, "ok s200")
    m.restart()
    said = m.ready("s200")
    assert "trial=true" in said, said
    assert m.install("s300").startswith("error the running system has yet to show")
    is_(m.ask("init keep"), "ok")
    m.cut()
    said = m.on().ready("s200")
    assert said.endswith("trial=false waiting= failed="), said
    assert m.install("s100").startswith("error s100 is not newer")
    is_(m.ask("read records"), "before")


def comes_back(system):
    def f(m):
        m.on().ready("s100")
        is_(m.install(system), f"ok {system}")
        m.restart()
        time.sleep(3)
        began = time.monotonic()
        said = m.until("init state", lambda s: "running=s100 " in s and "failed=" + system in s, 90 + 60 * SLOW)
        print(f"   the old one is back after {time.monotonic() - began:.0f} s")
        is_(m.ask("write after"), "ok")
    return f


bad_kernel = comes_back("s201")
bad_kernel.__doc__ = "A new system whose kernel is damaged: the old one starts."
bad_init = comes_back("s202")
bad_init.__doc__ = "A new system that falls at once: the old one starts."
hangs = comes_back("s203")
hangs.__doc__ = "A new system that stands still before its init is awake: the watchdog leads back to the old one."
never_keeps = comes_back("s204")
never_keeps.__doc__ = "A new system that runs, but never shows that it works: its time runs out, and the old one starts."


def signed(m, raw, key):
    """The same system, signed with one of the keys that keys.sh made."""
    path = f"{m.home}/signed"
    with open(path, "wb") as f:
        f.write(raw)
    subprocess.run(["sh", SIGN, f"{MADE}/{key}.pem", path], check=True)
    with open(path, "rb") as f:
        return f.read()


def headed(raw, id=None, body=None, line=None):
    """The same header with another number or other bytes behind it, and the CRC that fits them, as a forger would make it."""
    first, second = raw[:512].split(b"\n")[:2]
    words = first.decode().split()
    body = raw[512:] if body is None else body
    words[2], words[3], words[4] = f"s{id}" if id else words[2], str(len(body)), str(zlib.crc32(body))
    second = second if line is None else line
    return (" ".join(words).encode() + b"\n" + second + b"\n").ljust(512, b"\0") + body


def forged(m):
    """What is not signed by one of our keys, whole and as it was signed, is not taken, and costs nothing that was there."""
    m.on().ready("s100")
    is_(m.install("s200"), "ok s200")
    old, new = (open(f"{MADE}/{s}", "rb").read() for s in ("s200", "s300"))
    turned = bytearray(new[512:])
    turned[len(turned) // 2] ^= 1
    for name, raw, why in [
        ("signed by a stranger", signed(m, new, "stranger"), "not signed"),
        ("not signed", headed(new, line=b""), "not signed"),
        ("one bit changed", headed(new, body=bytes(turned)), "not signed"),
        ("another number", headed(old, id=900), "not signed"),
        ("the bytes of another", headed(new, body=old[512:]), "not signed"),
        ("cut short", new[:len(new) // 2], "cut short"),
        ("one bit changed, and not its CRC", new[:512] + bytes(turned), "damaged"),
    ]:
        said = m.install(raw)
        assert said.startswith("error") and why in said, f"{name}: {said}"
        assert "running=s100 " in (state := m.ask("init state")) and "waiting=s200" in state, f"{name}: {state}"
    m.restart()
    m.ready("s200")


def years_off(m):
    """A machine whose clock says nothing of use, long before or long after, still takes a new system."""
    for year in "2000", "2060":
        house.tells, m.more = False, ["-rtc", f"base={year}-01-01"]
        m.on().ready()
        is_(m.install("s200" if year == "2000" else "s300"), "ok " + ("s200" if year == "2000" else "s300"))
        m.restart()
        m.ready("s200" if year == "2000" else "s300")
        is_(m.ask("init keep"), "ok")
        m.cut()
    house.tells = True


def new_keys(m):
    """A new system signed with the spare key is taken, and brings the keys that count from then on."""
    m.on().ready("s100")
    is_(m.install("s210"), "ok s210")  # signed with the spare, and built with the next key alone
    m.restart()
    m.ready("s210")
    is_(m.ask("init keep"), "ok")
    new = open(f"{MADE}/s300", "rb").read()
    assert "not signed" in m.install(new), "the first key counts no more"
    is_(m.install(signed(m, new, "next")), "ok s300")


def cut_on_trial(m):
    """The power fails while a new system is on trial: the old one starts."""
    m.on().ready("s100")
    is_(m.install("s200"), "ok s200")
    m.restart()
    m.ready("s200")
    m.cut()
    said = m.on().ready("s100")
    assert "failed=s200" in said, said


def cuts_in_update(m):
    """The power fails at each single write that decides which system starts, and somewhere in the middle of the rest."""
    m.on().ready("s100")
    m.give("s200")
    m.cut()
    keep = f"{m.home}/kept"
    subprocess.run(["cp", "--sparse=always", m.image, keep], check=True)
    seen = {}
    for what in "install /data/spoke/new.tar", "keep":
        n = 0
        while True:
            subprocess.run(["cp", "--sparse=always", keep, m.image], check=True)
            m.on().ready("s200" if what == "keep" else "s100")
            left, end = [n], PLACES + 2 * PLACE

            def here(at):
                if n == 0:
                    return luck.random() < 0.05
                if at < PLACES or end - 4096 <= at < end:  # the small files, and the page with the label
                    left[0] -= 1
                    return left[0] == 0
                return False
            m.disk.cut_at = here
            answers = []
            t = threading.Thread(target=lambda: quiet(lambda: answers.append(m.ask("init " + what, 60))), daemon=True)
            t.start()
            while t.is_alive() and not m.disk.due.is_set():
                time.sleep(0.01)
            whole = not m.disk.due.is_set()
            m.cut()
            assert not whole or answers[0].startswith("ok"), answers
            said = " ".join(re.match(r"ok running=(\w+) trial=(\w+) ", m.on().ready()).groups())
            now = f"{what.split()[0]}: {said}"
            seen[now] = seen.get(now, 0) + 1
            assert said in (["s100 false", "s200 true" if what != "keep" else "s200 false"]), said
            if said == "s100 false" and what != "keep":
                is_(m.install("s200"), "ok s200")
                m.restart()
                m.ready("s200")
            m.cut()
            if whole and n:
                break
            n += 1
        print(f"   {what.split()[0]}: {n - 1} writes, and the power failed at each")
        if what == "keep":
            break
        subprocess.run(["cp", "--sparse=always", keep, m.image], check=True)
        m.on().ready("s100")
        is_(m.install("s200"), "ok s200")
        m.cut()
        subprocess.run(["cp", "--sparse=always", m.image, keep], check=True)
    print(f"   {seen}, and {m.lost} pieces never got to the disk")


def fallback(m):
    """A part of the usual system is damaged on the disk: the one from before starts."""
    m.on().ready("s100")
    is_(m.install("s200"), "ok s200")
    m.restart()
    m.ready("s200")
    is_(m.ask("init keep"), "ok")
    m.cut()
    place = PLACES + PLACE
    parts = [(place, 1 << 20)]
    for name in "init", "kernel", "system":
        subprocess.run(["mcopy", "-n", "-o", "-i", f"{m.image}@@{place}", f"::/{name}", f"{m.home}/part"], check=True)
        part, whole = open(f"{m.home}/part", "rb").read(), open(m.image, "rb")
        whole.seek(place)
        there = whole.read(PLACE)
        for at in [0, len(part) // 8192 * 4096] if name == "system" else [len(part) // 8192 * 4096]:
            parts.append((place + there.index(part[at:at + 4096]), 4096))
    subprocess.run(["cp", "--sparse=always", m.image, m.image + ".good"], check=True)
    for n, part in enumerate(parts):
        hurt(m, part)
        said = m.on().ready("s100", 60 + 60 * SLOW)
        assert "trial=true" in said, said
        if n == len(parts) - 1:  # it is left once, and not again and again
            m.monitor("system_reset")
            assert "damaged=true" in m.ready("s200")
            time.sleep(75)
            assert float(m.ask("read /proc/uptime").split()[0]) > 70
        m.cut()
        os.replace(m.image + ".good", m.image) if n == len(parts) - 1 else subprocess.run(["cp", "--sparse=always", m.image + ".good", m.image], check=True)
    m.on().ready("s200")


def labels(m):
    """The loader falls back only to a place with its label. A label that the disk has lost is written again for the running
    system, which meanwhile still knows its own number."""
    label = lambda place: (PLACES + (place - 1) * PLACE - 512, 512)  # where on the disk that of partition 2 or 3 is
    m.on().ready("s100")
    is_(m.install("s200"), "ok s200")
    m.restart()
    m.ready("s200")
    is_(m.ask("init keep"), "ok")
    m.cut()
    hurt(m, label(3))  # the usual one has lost its label
    m.on().ready("s200")
    assert "not newer than s200" in m.install("s100")
    time.sleep(70 + 30 * SLOW)  # the whole system is looked at a minute after the start
    m.cut()
    with open(m.image, "rb") as f:
        f.seek(label(3)[0])
        assert f.read(64).split(b"\n")[0].endswith(b" s200 1 0"), "it was not written again"
    subprocess.run(["mcopy", "-n", "-o", "-i", f"{m.image}@@{PLACES + PLACE}", "::/kernel", f"{m.home}/part"], check=True)
    with open(f"{m.home}/part", "rb") as part, open(m.image, "rb") as whole:
        whole.seek(PLACES + PLACE)
        kernel = PLACES + PLACE + whole.read(PLACE).index(part.read()[1 << 20:][:4096])
    hurt(m, (kernel, 4096))  # the usual one cannot be started
    was = hurt(m, label(2))  # and the other has no label, as one that was never laid down whole
    m.on()
    end = time.monotonic() + 30 * SLOW
    while "nothing here can be started" not in m.words:
        assert time.monotonic() < end, "it was started, or nothing was said"
        time.sleep(0.2)
    assert "holds no whole system" in m.words
    m.cut()
    with open(m.image, "r+b") as f:
        os.pwrite(f.fileno(), was[0][1], was[0][0])
    m.on().ready("s100")  # with its label it is


def lying_disk(m):
    """A disk that does not keep what was written: what was written gets no label, so nothing starts it."""
    m.on().ready("s100")
    m.disk.rot = {PLACES + PLACE + (3 << 20)}
    said = m.install("s200")
    assert "did not keep" in said, said
    is_(m.ask("init state"), "ok running=s100 trial=false waiting= failed=")
    m.cut()
    with open(m.image, "rb") as f:
        f.seek(PLACES + 2 * PLACE - 512)
        assert not f.read(512).strip(b"\0"), "it has a label"
    m.on().ready("s100")
    is_(m.install("s200"), "ok s200")


def ill_disk(m):
    """The disk cannot read some places any more, and takes long to say so: what says which system starts, and the head of the data."""
    m.on().ready()
    m.cut()
    with open(m.image, "rb") as f:
        usual = f.read(PLACES).index(b"2".ljust(512, b"\n"))
    for turn, (ill, lost) in enumerate([(usual, False), (FIRST + 1024, True)]):
        m.on()
        m.disk.ill = {ill // 512}
        m.ready(wait=120 + 60 * SLOW)
        assert ("BUDDY_DATA_LOST" in m.ask("env")) == lost
        assert m.words.count("BdsDxe: starting") == turn + 2, "it started again"
        m.cut()


def ill_label(m):
    """The label of the place to fall back to cannot be read: it is started all the same. Not on the USB stick: after one
    failed read the emulator's stick gives the firmware nothing more."""
    m.on().ready("s100")
    m.cut()
    with open(m.image, "r+b") as f:
        os.pwrite(f.fileno(), os.pread(f.fileno(), PLACE, PLACES), PLACES + PLACE)  # the same system in the other place
    subprocess.run(["mcopy", "-n", "-o", "-i", f"{m.image}@@{PLACES}", "::/kernel", f"{m.home}/part"], check=True)
    with open(f"{m.home}/part", "rb") as part, open(m.image, "rb") as whole:
        whole.seek(PLACES)
        kernel = PLACES + whole.read(PLACE).index(part.read()[1 << 20:][:4096])
    hurt(m, (kernel, 4096))  # the usual one cannot be started
    m.on()
    m.disk.ill = {(PLACES + 2 * PLACE - 512) // 512}
    m.ready("s100", wait=120 + 60 * SLOW)
    assert "a kernel is missing or damaged" in m.words and "place=3" in m.ask("read /proc/cmdline"), "it did not come from the other place"


def pi4(m):
    """A Raspberry Pi 4 as far as the emulator has one: its own description, card, watchdog and network. We play its firmware."""
    pi = os.environ.get("QEMU_PI", "qemu-system-aarch64")
    if ARCH != "arm64" or "raspi4b" not in subprocess.run([pi, "-M", "help"], capture_output=True, text=True).stdout:
        return print("   there is no Raspberry Pi 4 in this emulator")
    if tuple(map(int, re.search(r"version (\d+)\.(\d+)", subprocess.run([pi, "--version"], capture_output=True, text=True).stdout).groups())) < (11, 2):
        return print("   NOT TRIED: this emulator's watchdog bites at once when it is set, whatever the time (hw/misc/bcm2835_powermgt.c)")
    at = lambda name: f"{m.home}/{name}"
    with open(f"{MADE}/s200", "rb") as f, open(at("fat"), "wb") as to:
        f.seek(512)
        shutil.copyfileobj(f, to)
    subprocess.run(["mcopy", "-n", "-i", at("fat"), "::/kernel", "::/init", "::/bcm2711-rpi-4-b.dtb", m.home], check=True)
    says = lambda *more: subprocess.run(["fdtput", *more], check=True)
    says("-p", "-c", at("bcm2711-rpi-4-b.dtb"), "/chosen/bootloader")
    for name, n in ("partition", "2"), ("boot-mode", "1"):
        says("-t", "x", at("bcm2711-rpi-4-b.dtb"), "/chosen/bootloader", name, n)
    m.emulator = subprocess.Popen([
        pi, "-M", "raspi4b", "-kernel", at("kernel"), "-initrd", at("init"), "-dtb", at("bcm2711-rpi-4-b.dtb"),
        "-append", "ignore_loglevel earlycon=pl011,0xfe201000 console=ttyAMA10 watchdog.open_timeout=60",
        "-drive", f"file={m.image},if=sd,format=raw", "-display", "none", "-serial", "stdio", "-no-reboot",
    ], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    threading.Thread(target=m.hear, args=(m.emulator,), daemon=True).start()
    began = time.monotonic()
    while "init: buddy-spoke starts" not in m.words:
        assert m.emulator.poll() is None, f"the emulator ended with {m.emulator.returncode} after {time.monotonic() - began:.0f} s"
        assert time.monotonic() - began < 900, "it did not get there"
        time.sleep(0.2)
    for sign in "the watchdog waits 15 s", "eth0 has a cable", "the data is there":
        if sign not in m.words:
            print(f"   not seen: {sign}")
    print(f"   the program starts after {time.monotonic() - began:.0f} s")


def cable(m):
    """The cable is out for a while, the router gives an address for a short time only, or none for a while."""
    house.lasts = 60
    m.on().ready()
    m.monitor("set_link", name="card", up=False)
    time.sleep(3)
    m.monitor("set_link", name="card", up=True)
    began = time.monotonic()
    m.until("alone", lambda s: s == "1", 60)
    print(f"   there again {time.monotonic() - began:.1f} s after the cable")
    house.gives = False
    time.sleep(70)
    try:
        m.ask("alone", 3)
        raise AssertionError("it kept an address that is not its own any more")
    except OSError:
        pass
    house.gives = True
    m.until("alone", lambda s: s == "1", 40)


TRIALS = [first_start, falls, stands, greed, two_dogs, no_data, long_repair, labels, lying_disk, ill_disk, ill_label, other_disk, fallback, power, cuts_at_first, update, forged, years_off, new_keys, bad_kernel, bad_init, hangs, never_keeps, cut_on_trial, cuts_in_update, cable, pi4]
# These count on what the disk has said to be written. They have it on USB, because the emulator's NVMe takes "write this through"
# (FUA) and does not do it, up to QEMU 11.2 at the least.
CUTS = {no_data, long_repair, labels, lying_disk, other_disk, fallback, power, cuts_at_first, update, years_off, new_keys, cut_on_trial, cuts_in_update}
NAMES = {next(k for k, v in list(globals().items()) if v is t): t for t in TRIALS}


def main(trials, make):
    """Runs those that are asked for. "trials": name -> function."""
    if len(sys.argv) < 4:
        for name, t in trials.items():
            print(f"{name:16}{t.__doc__}")
        sys.exit()
    house.begin()
    for name in trials if sys.argv[3:] == ["all"] else sys.argv[3:]:
        m = make(name)
        print(f"{ARCH} {name}: {trials[name].__doc__} (SEED={SEED})", flush=True)
        try:
            trials[name](m)
            print("   good", flush=True)
        except BaseException as e:
            print(f"   FAILED: {type(e).__name__} {e} in line {[f.lineno for f in traceback.extract_tb(e.__traceback__)]}\n--- what the machine said last ---\n" + re.sub("\x1b\\[[0-9;?=]*[A-Za-z]|\r", "", m.words)[-3500:])
            print("--- where it stands ---")
            for _ in range(2 if hasattr(m, "at") else 0):
                print(m.where(), flush=True)
                time.sleep(1)
            sys.exit(1)
        finally:
            if m.emulator and m.emulator.poll() is None:
                m.emulator.kill()
                m.emulator.wait()
            shutil.rmtree(m.home, ignore_errors=True)


if __name__ == "__main__":
    main(NAMES, lambda name: Machine(NAMES[name] in CUTS))
