#!/usr/bin/env python3
"""Asks an emulator that has not come to its end where its processors are, twice: does the machine go on, or has the
emulator itself come to a stand? still.py <its monitor's socket> <seconds until then> <the kernel with its names>

Until then it says a word to the emulator every ten seconds. On GitHub's machines QEMU 10.2 now and then sleeps through
the clocks of all four processors at once, each of which has one set for at most a second ahead, and goes on as soon as
its monitor hears something. That does not hide a clock that our kernel forgot: a word wakes QEMU, but no processor."""
import re, socket, subprocess, sys, time

end = time.monotonic() + float(sys.argv[2])
time.sleep(min(10, float(sys.argv[2])))
s = socket.socket(socket.AF_UNIX)
try:
    s.connect(sys.argv[1])
except OSError:
    sys.exit()  # it has ended
s.settimeout(3)


def ask(what):
    s.sendall(what + b"\n")
    said = b""
    try:
        while not said.rstrip().endswith(b"(qemu)"):
            more = s.recv(65536)
            if not more:
                sys.exit()
            said += more
    except OSError:
        said += b" ...and no more"
    return said.decode(errors="replace")


ask(b"")
while time.monotonic() < end:
    time.sleep(max(0, min(10, end - time.monotonic())))
    try:
        ask(b"info status")
    except OSError:
        sys.exit()
for _ in range(2):
    print("still there:", ask(b"info status").splitlines()[-2:][0].strip())
    said = ask(b"info registers -a")
    for cpu, (at, state) in enumerate(re.findall(r" PC=(\w+).*?PSTATE=(\w+)", said, re.S)):
        where = subprocess.run(["aarch64-linux-gnu-addr2line", "-ife", sys.argv[3], at], capture_output=True, text=True).stdout.split("\n")[:4]
        print(f"  processor {cpu} at {at}, state {state}:", " ".join(where), flush=True)
    time.sleep(1)
