#!/usr/bin/env python3
"""Takes smoltcp from where Rust's crates are, keeps what Buddy OS uses of it, and applies ours.patch.

What is here was made by this and is not to be edited by hand but for ours.patch: change a file, then `take.py --patch`
writes the patch anew. For a newer version raise VERSION and SUM, run it, and try with ../net/try.sh.
"""
import hashlib, io, pathlib, re, subprocess, sys, tarfile, tempfile, urllib.request

VERSION, SUM = "0.14.0", "b6f8b28ad56c6e35524a37dd492af5d1a47e31e1a4d175cd12f89c075f01980f"
KEEP = """lib macros parsers rand time phy/mod storage/mod storage/assembler storage/packet_buffer storage/ring_buffer
iface/mod iface/fragmentation iface/packet iface/route iface/socket_meta iface/socket_set iface/neighbor iface/interface/mod
iface/interface/ethernet iface/interface/ipv4 iface/interface/multicast iface/interface/tcp
socket/mod socket/tcp socket/tcp/congestion socket/tcp/congestion/reno socket/tcp/congestion/no_control
phy/fault_injector phy/fuzz_injector phy/pcap_writer phy/tracer
wire/mod wire/pretty_print wire/arp wire/dhcpv4 wire/ethernet wire/icmp wire/icmpv4 wire/igmp wire/ip wire/ipv4 wire/tcp wire/udp""".split()
here = pathlib.Path(__file__).parent


def taken():
    b = urllib.request.urlopen(f"https://static.crates.io/crates/smoltcp/smoltcp-{VERSION}.crate").read()
    assert hashlib.sha256(b).hexdigest() == SUM, "not what it was"
    files = {}
    with tarfile.open(fileobj=io.BytesIO(b)) as t:
        files["LICENSE-0BSD.txt"] = t.extractfile(f"smoltcp-{VERSION}/LICENSE-0BSD.txt").read().decode()
        for name in KEEP:
            s = t.extractfile(f"smoltcp-{VERSION}/src/{name}.rs").read().decode()
            # Its own tests stand at the end of each file; ours are in ../net.
            s = re.split(r"(?m)^(?:#\[cfg\(feature[^\n]*\]\n)?(?:// TODO: TCP should work.*\n(?://.*\n)*)?#\[cfg\((?:all\()?test[^\n]*\]\n(?:#\[cfg.*\n)*(?:pub\(crate\) )?mod tests? \{", s)[0].rstrip() + "\n"
            files[f"src/{name}.rs"] = s
    return files


def write(to, files):
    for name, s in files.items():
        (to / name).parent.mkdir(parents=True, exist_ok=True)
        (to / name).write_text(s)


files = taken()
if "--patch" in sys.argv:
    with tempfile.TemporaryDirectory() as d:
        a, b = pathlib.Path(d, "a"), pathlib.Path(d, "b")
        write(a, files)
        write(b, {name: (here / name).read_text() for name in files})
        said = subprocess.run(["diff", "-U3", "-r", "a", "b"], cwd=d, capture_output=True, text=True).stdout
        (here / "ours.patch").write_text(re.sub(r"(?m)^(---|\+\+\+) (\S+).*$", r"\1 \2", re.sub(r"(?m)^diff .*\n", "", said)))
else:
    write(here, files)
    if (here / "ours.patch").exists():
        subprocess.run(["patch", "-p1", "-s", "-i", "ours.patch"], cwd=here, check=True)
