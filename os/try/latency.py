#!/usr/bin/env python3
"""From a sensor's frame at the port of the Zigbee stick to the flow's order there, while eight videos are decoded, with one way
of sharing the processor or another, in turns. Natively or with KVM, never under TCG. It needs PostgreSQL as the server's tests
do, ffmpeg, and these built: the driver (server/zigbee), the stand-in stick (stick/) and the trials (go test -c ./server).

    latency.py <server.test> <bv-zigbee> <stick> [rounds] [variant ...]
    latency.py --starve [rounds]          how long the eight take beside four programs that never stop asking

A variant is app,driver,videos: for each a way or "-", and "none" for no videos. Ways: idle, batch, fifo, slice, nice<n> and
cg<shares> (a cgroup of its own against 1024 for all else; cgroup v1, as root). What came out is in ../README.md."""
import ctypes, glob, os, re, statistics, struct, subprocess, sys, tempfile, threading, time

GROUP = "/sys/fs/cgroup/cpu/latency"
VARIANTS = ["-,-,none", "-,-,-", "-,-,idle", "-,-,nice10", "-,fifo,-", "fifo,fifo,-", "slice,slice,-", "-,-,cg1024", "-,-,cg128"]


def become(how):
    """This process, and what it starts from now on, shares the processor this way."""
    if how == "idle":
        os.sched_setscheduler(0, os.SCHED_IDLE, os.sched_param(0))
    elif how == "batch":
        os.sched_setscheduler(0, os.SCHED_BATCH, os.sched_param(0))
    elif how == "fifo":
        os.sched_setscheduler(0, os.SCHED_FIFO, os.sched_param(1))
    elif how == "slice":  # EEVDF: a slice of 0.1 ms of its own, which needs no rights
        number = {"x86_64": 314, "aarch64": 274}[os.uname().machine]  # sched_setattr
        assert ctypes.CDLL(None).syscall(number, 0, struct.pack("IIQiIQQQ", 48, 0, 0, 0, 0, 100_000, 0, 0), 0) == 0
    elif how.startswith("nice"):
        os.setpriority(os.PRIO_PROCESS, 0, int(how[4:]))
    elif how.startswith("cg"):
        os.makedirs(GROUP, exist_ok=True)
        for name, value in ("cpu.shares", how[2:]), ("cgroup.procs", str(os.getpid())):
            with open(f"{GROUP}/{name}", "w") as f:
                f.write(value)


def start(how, words, **more):
    return subprocess.Popen(words, preexec_fn=lambda: become(how), **more)


def decode(how, video, *more):
    return start(how, ["ffmpeg", "-nostdin", "-v", "error", *more, "-i", video, "-f", "null", "-"])


def trial(variant, test, driver, stick, video, home):
    """One run of TestOwnZigbee with 500 rounds: median, p99 and most in ms, and the processors that the videos got."""
    app, drv, videos = variant.split(",")
    with open(f"{home}/driver", "w") as f:  # the app starts it, so the way is chosen on the way in
        f.write(f'#!/bin/sh\nexec {sys.executable} {os.path.abspath(__file__)} --as {drv} {driver} "$@"\n')
    os.chmod(f"{home}/driver", 0o755)
    all = [] if videos == "none" else [decode(videos, video, "-stream_loop", "-1") for _ in range(8)]
    began = time.monotonic()
    try:
        env = dict(os.environ, BV_TEST_ZIGBEE=f"{home}/driver", BV_TEST_STICK=stick, BV_ROUNDS="500", BV_PACE="20ms")
        run = start(app, [test, "-test.run", "TestOwnZigbee$", "-test.v"], env=env, stdout=subprocess.PIPE, text=True)
        said = run.communicate(timeout=600)[0]
        got = 0.0
        for p in all:
            assert p.poll() is None, "a video ended"
            with open(f"/proc/{p.pid}/stat") as f:
                words = f.read().rsplit(") ", 1)[1].split()
            got += (int(words[11]) + int(words[12])) / os.sysconf("SC_CLK_TCK")
    finally:
        for p in all:
            p.kill()
            p.wait()
    found = re.search(r"median ([\d.]+)(\D+?), p99 ([\d.]+)(\D+?), most ([\d.]+)(\D+?s)", said)
    assert found and run.returncode == 0, said[-2000:]
    unit = {"µs": 0.001, "ms": 1, "s": 1000}
    ms = [float(found[i]) * unit[found[i + 1]] for i in (1, 3, 5)]
    return [*ms, got / (time.monotonic() - began)]


def starve(how, busy, video):
    """Seconds that eight decodes take beside so many programs that never stop."""
    hogs = [subprocess.Popen([sys.executable, "-c", "while True: pass"]) for _ in range(busy)]
    try:
        began = time.monotonic()
        assert not any(p.wait(timeout=900) for p in [decode(how, video) for _ in range(8)])
        return time.monotonic() - began
    finally:
        for p in hogs:
            p.kill()
            p.wait()


def main():
    words = sys.argv[1:]
    with tempfile.TemporaryDirectory() as home:
        video = f"{home}/video.mp4"
        subprocess.run(["ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=15:duration=6",
                        "-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", video], check=True)
        starving = words[:1] == ["--starve"]
        if starving:
            rounds, ways = int(words[1]) if words[1:] else 5, ["-", "idle", "nice19", "cg1024", "cg128"]
        else:
            test, driver, stick = map(os.path.abspath, words[:3])
            rounds, ways = int(words[3]) if words[3:] else 5, words[4:] or VARIANTS
        got = {}
        for turn in range(rounds):
            for way in ways[turn % len(ways):] + ways[:turn % len(ways)]:  # in turns, as the machine changes over time
                if starving:
                    for busy in 0, 4:
                        got.setdefault(f"{way:7} beside {busy} busy, s", []).append([starve(way, busy, video)])
                else:
                    got.setdefault(way, []).append(trial(way, test, driver, stick, video, home))
                    print(turn, way, ["%.2f" % n for n in got[way][-1]], flush=True)
        for name, all in got.items():
            print(f"{name:28}", "  ".join(f"{statistics.median(c):7.2f} [{min(c):.2f} .. {max(c):.2f}]" for c in zip(*all)))
    if os.path.isdir(GROUP):
        os.rmdir(GROUP)


if __name__ == "__main__":
    if sys.argv[1:2] == ["--as"]:
        become(sys.argv[2])
        os.execv(sys.argv[3], sys.argv[3:])
    main()
