#!/usr/bin/env python3
"""Measures a whole hub on an emulated machine: unshare -n python3 measure.py <arch> <folder of today> <folder of the new>...
Each folder is one that tune.sh made. In every round each is measured once, one after the other, so that what else the machine
does falls on all alike. Only with KVM do the times mean anything. Set by the environment: ROUNDS, SECONDS, OUT (a JSON line per
measuring), WHAT (of "boot mem idle api commit video face net"); net needs a real root and tc."""
import http.client, json, os, re, statistics, struct, subprocess, sys, tempfile, threading, time

import house
import hub

base = hub.base
ROUNDS = int(os.environ.get("ROUNDS", 5))
SECONDS = int(os.environ.get("SECONDS", 20))
WHAT = os.environ.get("WHAT", "boot mem idle api commit video face net").split()
QUICK = not base.KVM  # where each instruction is played, only little of each, to see that it works
CAMERAS, COMMITS, PICTURES = (2, 100, 2) if QUICK else (8, 2000, 10)
MORE_IS_BETTER = ("commits/s", "Mbit/s")


class Measured(hub.Hub):
    def __init__(self):
        super().__init__()
        self.usb = False  # NVMe, as in the machines that are meant
        self.more = ["-smp", "2"]  # the other two processors of the runner are for those that ask

    def drive(self, at):
        """A plain disk: the one that forgets is a program of its own, and would be what is measured."""
        return f"driver=raw,node-name=d,file.driver=file,file.filename={self.image}"

    def off(self):
        self.emulator.kill()
        self.emulator.wait()

    def run(self, line):
        said = self.ask(line, 120 * base.SLOW)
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

    def phone(path):
        c = http.client.HTTPSConnection(house.THERE, timeout=30, context=hub.ANY)
        due = time.monotonic()
        while not end.is_set():
            began = time.monotonic()
            try:
                c.request("GET", path)
                r = c.getresponse()
                r.read()
                assert r.status == 200, r.status
                times.append((time.monotonic() - began) * 1000)
            except (OSError, http.client.HTTPException, AssertionError) as e:
                failed.append(e)
                c.close()
            due = max(due + 0.02, time.monotonic())
            time.sleep(due - time.monotonic())

    all = [threading.Thread(target=phone, args=(["/healthz", "/api/info"][i % 2],)) for i in range(8)]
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
    """Seconds that bv-face takes for one picture, without the time it takes to read its models."""
    def took(n):
        m.hand((b"\0" + struct.pack(">I", len(jpeg)) + jpeg) * n)
        began = time.monotonic()
        m.run("feed new.tar bv-face /usr/local/share/buddy-face people")
        return time.monotonic() - began

    return (took(1 + PICTURES) - took(1)) / PICTURES


COMMIT = """create table if not exists tune (n int, more text); create table if not exists tune_said (rate float8, p99 float8);
truncate tune, tune_said; do $$ declare t timestamptz; d float8[] := '{}'; began timestamptz := clock_timestamp(); begin
for i in 1..%d loop t := clock_timestamp(); insert into tune values (i, repeat('x', 200)); commit;
d := d || (1000 * extract(epoch from clock_timestamp() - t))::float8; end loop;
insert into tune_said select %d / extract(epoch from clock_timestamp() - began), percentile_cont(0.99) within group (order by x) from unnest(d) x; end $$""".replace("\n", " ")


def sent(total, piece, ms):
    """The hub sends over TCP, with its kernel's way of going easy on a full line. When each piece arrived, from the first byte."""
    import socket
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


def weak_line(on):
    """20 ms each way, 20 Mbit/s and 1 % lost on the way from the hub, as to a phone far away."""
    def tc(*words):
        subprocess.run(["tc", *words], check=on)

    if not on:
        for words in (["qdisc", "del", "dev", "house", "root"], ["qdisc", "del", "dev", "house", "ingress"], ["qdisc", "del", "dev", "ifb0", "root"]):
            tc(*words)
        return
    subprocess.run(["ip", "link", "add", "ifb0", "type", "ifb"], capture_output=True)  # there already is fine
    subprocess.run(["ip", "link", "set", "ifb0", "up"], check=True)
    tc("qdisc", "add", "dev", "house", "root", "netem", "delay", "20ms")
    tc("qdisc", "add", "dev", "house", "handle", "ffff:", "ingress")
    tc("filter", "add", "dev", "house", "parent", "ffff:", "matchall", "action", "mirred", "egress", "redirect", "dev", "ifb0")
    tc("qdisc", "add", "dev", "ifb0", "root", "netem", "delay", "20ms", "loss", "1%", "rate", "20mbit")


def measure(folder, files):
    base.MADE = folder
    m, out = Measured(), {"kernel KB": os.path.getsize(f"{folder}/kernel/kernel") // 1024, "system KB": os.path.getsize(f"{folder}/s100") // 1024}
    if "net" in WHAT:
        m.tap += ",vnet_hdr=off"  # or the line would lose 64 KB at a time
    try:
        m.on().well(120 * base.SLOW)  # the first start lays the database down
        m.ask("sql checkpoint")
        time.sleep(3)
        m.off()
        m.on().well(120 * base.SLOW)
        if "boot" in WHAT:
            out["boot s"] = time.monotonic() - m.began
        time.sleep(10)
        if "mem" in WHAT:
            free = int(re.search(r"MemAvailable: +(\d+)", m.ask("read /proc/meminfo"))[1])
            out["memory MB"] = int(m.memory) - free // 1024
        if "idle" in WHAT:
            used = cpu(m.emulator.pid)
            time.sleep(SECONDS)
            out["idle CPU %"] = 100 * (cpu(m.emulator.pid) - used) / SECONDS
        if "api" in WHAT:
            t = asked(SECONDS)
            out["api p50 ms"], out["api p99 ms"] = pct(t, 0.5), pct(t, 0.99)
        if "commit" in WHAT:
            is_ = base.is_
            is_(m.ask("sql " + COMMIT % (COMMITS, COMMITS), 120 * base.SLOW), "ok")
            out["commits/s"] = float(m.ask("sql select rate from tune_said"))
            out["commit p99 ms"] = float(m.ask("sql select p99 from tune_said"))
        if "video" in WHAT:
            m.hand(files["cam"])
            m.run("run ffmpeg -v error -y -i new.tar -c copy -f mpegts cam.ts")
            out["8 decodes s" if CAMERAS == 8 else "decodes s"] = statistics.median(decodes(m) for _ in range(1 if QUICK else 3))
            if "api" in WHAT:
                t = asked(SECONDS, during=lambda: decodes(m))
                out["busy api p50 ms"], out["busy api p99 ms"] = pct(t, 0.5), pct(t, 0.99)
        if "face" in WHAT:
            out["picture s"] = faces(m, files["jpeg"])
        if "net" in WHAT:
            weak_line(True)
            try:
                size = 1 if QUICK else 20
                out["bulk Mbit/s"] = 8 * size / sent(size << 20, 1 << 16, 0)[-1]
                # 4 Mbit/s: a piece of 16 KB each 32 ms. How late a piece is, against when it was sent.
                late = [(at - i * 0.032) * 1000 for i, at in enumerate(sent((2 if QUICK else SECONDS) * 31 << 14, 1 << 14, 32))]
                out["video late p99 ms"] = pct(late, 0.99)
            finally:
                weak_line(False)
    except BaseException:
        print(f"--- {folder}, the machine said:\n{m.words[-4000:]}", file=sys.stderr)
        raise
    finally:
        if m.emulator:
            m.off()
        subprocess.run(["rm", "-rf", m.home])
    return out


def table(all):
    """Median [least..most] of each folder. A difference is only called one when every round of one lies beyond every round of the other."""
    today = list(all)[0]
    for name, rounds in all.items():
        print(f"\n## {name}" + ("" if name == today else f" against {today}"))
        for key in rounds[0]:
            new, old = [r[key] for r in rounds], [r[key] for r in all[today]]
            line = f"{key:20} {statistics.median(new):10.2f} [{min(new):.2f} .. {max(new):.2f}]"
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
