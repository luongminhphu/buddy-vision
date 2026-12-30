#!/usr/bin/env python3
"""Tries Buddy OS on an emulated machine: unshare -rn python3 try.py <arch> <folder that prepare.sh made> <trial>...
A program that stands in for the app does what the trial asks, see program/. Without the name of a trial it lists them."""
import json, os, random, re, shutil, socket, subprocess, sys, tempfile, threading, time

import house
from disk import Disk

ARCH, MADE = sys.argv[1], sys.argv[2]
SEED = int(os.environ.get("SEED", time.time_ns() % 1_000_000))
luck = random.Random(SEED)
KVM = os.path.exists("/dev/kvm") and ARCH == {"aarch64": "arm64"}.get(os.uname().machine, os.uname().machine)
SLOW = 1 if KVM else 5  # how much longer things take when each instruction is played


class Machine:
    def __init__(self, image="disk.img", size=2 << 30):
        self.home = tempfile.mkdtemp(prefix="buddy-try-")
        self.image = f"{self.home}/disk"
        subprocess.run(["cp", "--sparse=always", f"{MADE}/{image}", self.image], check=True)
        os.truncate(self.image, size)
        shutil.copy(f"{MADE}/vars", f"{self.home}/vars")
        self.words, self.lost, self.starts = "", 0, 0
        self.emulator = None

    def on(self):
        at = f"{self.home}/{self.starts}"
        self.starts += 1
        self.disk = Disk(self.image, f"{at}.disk")
        kvm = ["-accel", "kvm", "-cpu", "host"] if KVM else []
        machine = {
            "x86_64": ["qemu-system-x86_64", "-machine", "q35", "-cpu", "max", "-device", "e1000e,netdev=n,id=card,mac=52:54:00:00:00:01"],
            "arm64": ["qemu-system-aarch64", "-machine", "virt,acpi=off", "-cpu", "cortex-a76", "-device", "virtio-net-pci,netdev=n,id=card,mac=52:54:00:00:00:01"],
        }[ARCH]
        self.emulator = subprocess.Popen(machine + kvm + [
            "-smp", "4", "-m", "1024", "-display", "none", "-serial", "stdio", "-qmp", f"unix:{at}.qmp,server,nowait",
            "-drive", f"if=pflash,format=raw,readonly=on,file={MADE}/code", "-drive", f"if=pflash,format=raw,file={self.home}/vars",
            "-blockdev", f"driver=nbd,node-name=d,server.type=unix,server.path={at}.disk,cache.direct=on", "-device", "nvme,drive=d,serial=1,bootindex=0",
            "-netdev", "tap,id=n,ifname=house,script=no,downscript=no", "-device", "virtio-rng-pci", "-device", "i6300esb",
        ], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.at = at
        self.began = time.monotonic()
        threading.Thread(target=self.hear, args=(self.emulator,), daemon=True).start()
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

    def ask(self, line, wait=20):
        with socket.create_connection((house.THERE, 7000), timeout=wait) as s:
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
        """Hands a new system over, as the app would after a download."""
        data = open(f"{MADE}/{system}.tar", "rb").read()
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
    assert m.ask("touch /boot/x").startswith("error Read-only")
    assert m.ask("touch /bin/x").startswith("error Read-only")
    is_(m.ask("alone"), "1")  # it does not even see the other processes
    m.until("clock", lambda s: abs(int(s) / 1000 - time.time() - house.off) < 2, 30)
    assert house.HERE in m.ask("name house.test")
    assert int(m.ask("read /sys/class/block/nvme0n1p2/size")) * 512 > 1.8 * 2**30
    is_(m.ask("init nonsense"), "error what?")
    assert m.ask("init install /etc/passwd").startswith("error not a file of the app")
    m.monitor("system_reset")  # and without a word before
    time.sleep(1)
    m.ready("s100")
    # The clock is right from the start, though nobody tells the time.
    m.cut()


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
    print(f"   {m.starts} cuts, {len(known)} records, {m.lost} pieces of 4096 bytes never got to the disk")


def quiet(f, *a):
    try:
        f(*a)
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
    assert "trial=false failed=" in said, said
    assert m.install("s100").startswith("error s100 is not newer")
    is_(m.ask("read records"), "before")


def comes_back(system):
    def f(m):
        m.on().ready("s100")
        is_(m.install(system), f"ok {system}")
        m.restart()
        time.sleep(3)
        began = time.monotonic()
        said = m.until("init state", lambda s: "running=s100 " in s and "failed=" + system in s, 60 * SLOW)
        print(f"   the old one is back after {time.monotonic() - began:.0f} s")
        is_(m.ask("write after"), "ok")
    return f


bad_kernel = comes_back("s201")
bad_kernel.__doc__ = "A new system whose kernel is damaged: the old one starts."
bad_init = comes_back("s202")
bad_init.__doc__ = "A new system that falls at once: the old one starts."
hangs = comes_back("s203")
hangs.__doc__ = "A new system that stands still: the watchdog leads back to the old one."
never_keeps = comes_back("s204")
never_keeps.__doc__ = "A new system that runs, but never shows that it works: its time runs out, and the old one starts."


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
    """The power fails at any moment while a new system is laid down, or becomes the one that stays."""
    seen = {}
    for turn in range(int(os.environ.get("CUTS", 4))):
        said = m.on().ready()
        now = re.search("running=(s\\d+)", said)[1]
        seen[now] = seen.get(now, 0) + 1
        if now == "s100":
            m.give("s200")
            t = threading.Thread(target=lambda: quiet(m.ask, "init install /data/spoke/new.tar", 60), daemon=True)
        elif "trial=true" in said:
            t = threading.Thread(target=lambda: quiet(m.ask, "init keep", 60), daemon=True)
        else:
            break
        t.start()
        time.sleep(luck.random() * (1.5 if now == "s100" else 0.1))
        m.cut()
    m.on().ready()
    print(f"   it started as {seen}, and {m.lost} pieces never got to the disk")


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


TRIALS = [first_start, falls, power, cuts_at_first, update, bad_kernel, bad_init, hangs, never_keeps, cut_on_trial, cuts_in_update, cable]
NAMES = {next(k for k, v in list(globals().items()) if v is t): t for t in TRIALS}

if __name__ == "__main__":
    if len(sys.argv) < 4:
        for name, t in NAMES.items():
            print(f"{name:16}{t.__doc__}")
        sys.exit()
    house.begin()
    for name in sys.argv[3:]:
        m = Machine()
        print(f"{ARCH} {name}: {NAMES[name].__doc__} (SEED={SEED})", flush=True)
        try:
            NAMES[name](m)
            print("   good", flush=True)
        except BaseException as e:
            print(f"   FAILED: {type(e).__name__} {e}\n--- what the machine said last ---\n" + re.sub("\x1b\\[[0-9;?=]*[A-Za-z]|\r", "", m.words)[-3500:])
            print("--- where it stands ---")
            for _ in range(2):
                print(m.where(), flush=True)
                time.sleep(1)
            sys.exit(1)
        finally:
            if m.emulator and m.emulator.poll() is None:
                m.emulator.kill()
                m.emulator.wait()
            shutil.rmtree(m.home, ignore_errors=True)
