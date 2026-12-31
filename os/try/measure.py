#!/usr/bin/env python3
"""Measures a whole hub on an emulated machine: unshare -n python3 measure.py <arch> <folder of today> <folder of the new>...
Each folder is one that tune.sh made. In every round each is measured once, one after the other, so that what else the machine
does falls on all alike. Only with KVM do the times mean anything. Set by the environment: ROUNDS, SECONDS, OUT (a JSON line per
measuring), WHAT (of "boot mem idle api commit video face net"); net needs a real root and tc."""
import http.client, json, os, re, socket, statistics, struct, subprocess, sys, tempfile, threading, time

import house
import hub

base = hub.base
ROUNDS = int(os.environ.get("ROUNDS", 5))
SECONDS = int(os.environ.get("SECONDS", 20))
WHAT = os.environ.get("WHAT", "boot mem idle api commit video face net").split()
QUICK = not base.KVM  # where each instruction is played, only little of each, to see that it works
CAMERAS, COMMITS, PICTURES = (2, 100, 0) if QUICK else (8, 5000, 10)
MORE_IS_BETTER = ("commits/s", "Mbit/s")


class Measured(hub.Hub):
    def __init__(self):
        super().__init__()
        self.usb = False  # NVMe, as in the machines that are meant
        self.more = ["-smp", "2"]  # the other two processors of the runner are for those that ask

    def drive(self, at):
        """A plain disk: the one that forgets is a program of its own, and would be what is measured."""
        return f"driver=raw,node-name=d,file.driver=file,file.filename={self.image}"

    def cut(self):
        """The power goes. Also what on() does when the firmware stands still."""
        self.emulator.kill()
        self.emulator.wait()

    def run(self, line):
        said = self.ask(line, 600 * base.SLOW)  # bv-face takes long where each instruction is played
        assert said.startswith("exit status: 0"), (line, said[:500])
        return said


def made(*words):
    """A file made on this machine with its own ffmpeg."""
    return subprocess.run(["ffmpeg", "-v", "error", "-f", "lavfi", "-i", *words, "-"], check=True, capture_output=True).stdout


def pct(all, p):
    return sorted(all)[min(len(all) - 1, int(len(all) * p))]


def cpu(pid):
    with open(f"/proc/{pid}/stat") as f:
        words = f.read().rsplit(") ", 1)[1].split()
    return (int(words[11]) + int(words[12])) / os.sysconf("SC_CLK_TCK")


def asked(seconds, during=None):
    """Eight phones, each asking 50 times a second. The answer times in ms. With during, only while that runs, again and again."""
    times, failed, end = [], [], threading.Event()

    def phone(path, due):
        c = http.client.HTTPSConnection(house.THERE, timeout=30, context=hub.ANY)
        while not end.is_set():
            time.sleep(max(0, due - time.monotonic()))
            try:
                c.request("GET", path)
                r = c.getresponse()
                r.read()
                assert r.status == 200, r.status
                # From when it was due: a machine that stands still also holds back the asks that would have come meanwhile.
                times.append((time.monotonic() - due) * 1000)
            except (OSError, http.client.HTTPException, AssertionError) as e:
                failed.append(e)
                c.close()
            due += 0.02

    now = time.monotonic()
    all = [threading.Thread(target=phone, args=(["/healthz", "/api/info"][i % 2], now + i * 0.0025)) for i in range(8)]
    [t.start() for t in all]
    try:
        if during:
            began = time.monotonic()
            while time.monotonic() < began + seconds:
                during()
        else:
            time.sleep(seconds)
    finally:
        end.set()
        [t.join() for t in all]
    assert times and len(failed) <= len(times) // 100, (len(times), failed[:3])
    return times


def decodes(m):
    """What eight cameras ask of ffmpeg at once: their H.264 to small pictures (server/shrink.go, lookback.go)."""
    broke = []

    def one(i):
        try:
            m.run(f"run ffmpeg -v error -y -i cam.ts -vf scale=640:-2 -q:v 5 -f mjpeg small{i}.mjpeg")
        except Exception as e:
            broke.append(e)

    began = time.monotonic()
    all = [threading.Thread(target=one, args=(i,)) for i in range(CAMERAS)]
    [t.start() for t in all]
    [t.join() for t in all]
    assert not broke, broke[0]
    return time.monotonic() - began


def faces(m, jpeg):
    """Seconds that bv-face takes for one picture, without the time it takes to read its models. Where instructions are played
    it only reads them: a picture takes ten minutes there."""
    def took(n):
        m.hand((b"\0" + struct.pack(">I", len(jpeg)) + jpeg) * n)
        began = time.monotonic()
        m.run("feed new.tar bv-face /usr/local/share/buddy-face people")
        return time.monotonic() - began

    if QUICK:
        took(0)
        return None
    took(1)  # not counted: the first one also reads the models from the disk
    return (took(1 + PICTURES) - took(1)) / PICTURES


def memory(m):
    """MB in use, the kernel's included, and MB of files held in memory."""
    said = m.ask("read /proc/meminfo")
    kb = lambda name: int(re.search(rf"\b{name}: +(\d+)", said)[1])
    return int(m.memory) - kb("MemAvailable") // 1024, kb("Cached") // 1024


def resent(m):
    """TCP segments that the hub has sent once more."""
    names, values = [l.split()[1:] for l in m.ask("read /proc/net/snmp").split("|") if l.startswith("Tcp:")]
    return int(values[names.index("RetransSegs")])


def looked(m):
    """Waits until init has read the whole system, which it does a minute after start: that would be measured with the rest.
    Nothing says when it is done, so: well past that minute, and the disk has been left alone for a while."""
    before, quiet = None, 0
    end = time.monotonic() + 600 * base.SLOW
    while quiet < 5:
        assert time.monotonic() < end, "the disk is never left alone"
        time.sleep(1)
        read = sum(int(l.split()[5]) for l in m.ask("read /proc/diskstats").split("|") if l.split()[2] == "nvme0n1")
        quiet = quiet + 1 if read == before and float(m.ask("read /proc/uptime").split()[0]) > 70 else 0
        before = read


def commits(m):
    """Small durable commits, one after the other on one connection, as fast as the disk allows. Each row says when it was made."""
    one = "begin; insert into tune (t, more) values (clock_timestamp(), repeat('x', 200)); commit; "
    base.is_(m.ask("sql create table if not exists tune (i serial, t timestamptz, more text); truncate tune; " + one * COMMITS, 120 * base.SLOW), "ok")
    rate = m.ask("sql select (count(*) - 1) / extract(epoch from max(t) - min(t)) from tune")
    p99 = m.ask("sql select percentile_cont(0.99) within group (order by ms) from (select 1000 * extract(epoch from t - lag(t) over (order by i)) ms from tune) x")
    return float(rate), float(p99)


def sent(total, piece, ms):
    """The hub sends over TCP, with its kernel's way of going easy on a full line. When each piece arrived, from the first byte."""
    with socket.create_connection((house.THERE, 7000), timeout=120) as s:
        s.sendall(f"send {total} {piece} {ms}\n".encode())
        got, began, arrived = 0, None, []
        while b := s.recv(1 << 16):
            began = began or time.monotonic()
            got += len(b)
            while got >= (len(arrived) + 1) * piece:
                arrived.append(time.monotonic() - began)
    assert got == total, (got, total)
    return arrived


# What the way to a phone far away may be like: per cent lost, and packets that wait at most where it is narrow.
LINES = {"0.1% lost": ("0.1", 1000), "1% lost": ("1", 1000), "short queue": ("0", 20)}


def weak_line(how):
    """20 ms each way, and 20 Mbit/s from the hub with the loss and queue of "how". None takes it away again."""
    def tc(words, check=True):
        subprocess.run(["tc", *words.split()], check=check)

    for words in "qdisc del dev house root", "qdisc del dev house ingress", "qdisc del dev ifb0 root":
        subprocess.run(["tc", *words.split()], capture_output=True)
    if not how:
        return
    loss, queue = LINES[how]
    subprocess.run(["ip", "link", "add", "ifb0", "type", "ifb"], capture_output=True)  # there already is fine
    subprocess.run(["ip", "link", "set", "ifb0", "up"], check=True)
    tc("qdisc add dev house root netem delay 40ms limit 10000")  # both ways' time on the way back, so it is not in the queue
    tc("qdisc add dev house handle ffff: ingress")
    tc("filter add dev house parent ffff: matchall action mirred egress redirect dev ifb0")
    tc("qdisc add dev ifb0 root handle 1: htb default 1")
    tc("class add dev ifb0 parent 1: classid 1:1 htb rate 20mbit quantum 1514")
    tc(f"qdisc add dev ifb0 parent 1:1 netem loss {loss}% limit {queue}")


def measure(folder, files):
    base.MADE = folder
    m, out = Measured(), {"kernel KB": os.path.getsize(f"{folder}/kernel/kernel") // 1024, "system KB": os.path.getsize(f"{folder}/s100") // 1024}
    if "net" in WHAT:
        m.tap += ",vnet_hdr=off"  # or the line would lose 64 KB at a time
    try:
        m.on().well(120 * base.SLOW)  # the first start lays the database down
        m.ask("sql checkpoint")
        time.sleep(3)
        m.cut()
        said = len(m.words)
        m.on()
        while "BdsDxe: starting" not in m.words[said:]:
            assert time.monotonic() < m.began + 60 * base.SLOW, "the firmware never started ours"
            time.sleep(0.01)
        started = time.monotonic()
        m.well(120 * base.SLOW)
        if "boot" in WHAT:
            out["boot s"] = time.monotonic() - m.began
            out["from loader s"] = time.monotonic() - started  # without the firmware's own time
            out["uptime s"] = float(m.ask("read /proc/uptime").split()[0])
        if "mem" in WHAT:
            began = time.monotonic()
            m.run("run ffmpeg -version")  # nothing has asked for it since the start
            out["ffmpeg first run s"] = time.monotonic() - began
        looked(m)
        time.sleep(10)
        if "mem" in WHAT:
            out["memory MB"], out["cached MB"] = memory(m)
        if "idle" in WHAT:
            used = cpu(m.emulator.pid)
            time.sleep(SECONDS)
            out["idle CPU %"] = 100 * (cpu(m.emulator.pid) - used) / SECONDS
        if "api" in WHAT:
            t = asked(SECONDS)
            out["api p50 ms"], out["api p99 ms"] = pct(t, 0.5), pct(t, 0.99)
        if "commit" in WHAT:
            out["commits/s"], out["commit p99 ms"] = commits(m)
        if "video" in WHAT:
            m.hand(files["cam"])
            m.run("run ffmpeg -v error -y -i new.tar -c copy -f mpegts cam.ts")
            out["8 decodes s" if CAMERAS == 8 else "decodes s"] = statistics.median(decodes(m) for _ in range(1 if QUICK else 3))
            if "api" in WHAT:
                t = asked(SECONDS, during=lambda: decodes(m))
                out["busy api p50 ms"], out["busy api p99 ms"] = pct(t, 0.5), pct(t, 0.99)
        if "face" in WHAT:
            took = faces(m, files["jpeg"])
            if took is not None:
                out["picture s"] = took
        if "mem" in WHAT and ("video" in WHAT or "face" in WHAT):
            out["loaded memory MB"], out["loaded cached MB"] = memory(m)
        if "net" in WHAT:
            try:
                for how in LINES:
                    weak_line(how)
                    before = resent(m)
                    size = 1 if QUICK else 10
                    out[f"{how}: bulk Mbit/s"] = 8 * size / sent(size << 20, 1 << 16, 0)[-1]
                    # 4 Mbit/s: a piece of 16 KB each 32 ms. How late a piece is, against when it was sent.
                    late = [(at - i * 0.032) * 1000 for i, at in enumerate(sent((2 if QUICK else SECONDS) * 31 << 14, 1 << 14, 32))]
                    out[f"{how}: video late p99 ms"] = pct(late, 0.99)
                    out[f"{how}: resent"] = resent(m) - before
            finally:
                weak_line(None)
    except BaseException:
        print(f"--- {folder}, the machine said:\n{m.words[-4000:]}", file=sys.stderr)
        raise
    finally:
        if m.emulator:
            m.cut()
        subprocess.run(["rm", "-rf", m.home])
    return out


def table(all):
    """Median [least..most] of each folder. A difference is only called one when every round of one lies beyond every round of the other."""
    today = list(all)[0]
    for name, rounds in all.items():
        print(f"\n## {name}" + ("" if name == today else f" against {today}"))
        for key in rounds[0]:
            new, old = [r[key] for r in rounds], [r[key] for r in all[today]]
            line = f"{key:30} {statistics.median(new):10.2f} [{min(new):.2f} .. {max(new):.2f}]"
            if name != today:
                mine, his = statistics.median(new), statistics.median(old)
                line += f"  today {his:.2f} [{min(old):.2f} .. {max(old):.2f}]"
                line += f"  {100 * (mine - his) / his:+.1f} %" if his else ""
                if min(new) > max(old) or max(new) < min(old):
                    line += "  BETTER" if (mine > his) == key.endswith(MORE_IS_BETTER) else "  WORSE"
                else:
                    line += "  within noise"
            print(line)


def main():
    house.begin()
    files = {}
    if "video" in WHAT:
        files["cam"] = made(f"testsrc2=size=1920x1080:rate=15:duration={1 if QUICK else 6}", "-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-f", "mpegts")
    if "face" in WHAT:
        files["jpeg"] = made("testsrc2=size=640x360", "-frames:v", "1", "-f", "mjpeg")
    folders = sys.argv[2:]
    all = {os.path.basename(f.rstrip("/")): [] for f in folders}
    for turn in range(ROUNDS):
        for folder in folders if turn % 2 == 0 else folders[::-1]:
            out = measure(folder, files)
            name = os.path.basename(folder.rstrip("/"))
            all[name].append(out)
            line = json.dumps({"arch": base.ARCH, "kvm": base.KVM, "round": turn, "of": name, **out})
            print(line, flush=True)
            if os.environ.get("OUT"):
                with open(os.environ["OUT"], "a") as f:
                    f.write(line + "\n")
    table(all)


if __name__ == "__main__":
    main()
