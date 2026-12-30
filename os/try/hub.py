#!/usr/bin/env python3
"""Tries the hub on an emulated machine: unshare -rn python3 hub.py <arch> <folder that prepare-hub.sh made> <trial>...
Here the app itself runs, with its database. Without the name of a trial it lists them."""
import hashlib, http.client, http.server, importlib, json, os, re, socket, ssl, threading, time

import house

base = importlib.import_module("try")
is_ = base.is_
ANY = ssl._create_unverified_context()  # no authority plays here, so it shows the certificate that it made itself
IMAGES = 8000
SEED_AT = 2 << 20  # ../init/src/settings.rs
SETTINGS = f"""BUDDYHUB
BV_PUBLIC_URL=https://hub.test
BV_ADMINS=google:someone@house.test
GOOGLE_CLIENT_ID=trial
GOOGLE_CLIENT_SECRET=trial
BV_OS_IMAGES=http://{house.HERE}:{IMAGES}
"""


class Hub(base.Machine):
    def __init__(self):
        super().__init__(usb=True, size=6 << 30)
        self.memory = "2048"
        with open(self.image, "r+b") as f:
            f.seek(SEED_AT)
            f.write(SETTINGS.encode())

    def get(self, path, wait=5):
        c = http.client.HTTPSConnection(house.THERE, timeout=wait, context=ANY)
        try:
            c.request("GET", path)
            r = c.getresponse()
            return r.status, r.read()
        finally:
            c.close()

    def well(self, wait=60 * base.SLOW):
        """The app answers, and so does its database."""
        end, said = time.monotonic() + wait, None
        while time.monotonic() < end:
            try:
                said = self.get("/healthz")
                if said[0] == 200:
                    return
            except (OSError, http.client.HTTPException) as e:
                said = e
            time.sleep(0.05)
        raise AssertionError(f"not well after {wait} s: {said}")


def first_start(m):
    """The first start makes the database, the app answers with HTTPS, and only it reaches the database."""
    m.on().well()
    print(f"   {time.monotonic() - m.began:.1f} s from power to the first good answer, in an emulator")
    status, body = m.get("/api/info")
    is_(status, 200)
    assert b"google" in body, body
    with socket.create_connection((house.THERE, 80), timeout=5) as s:
        s.sendall(b"GET /x HTTP/1.0\r\n\r\n")
        assert b"https://hub.test/x" in s.recv(4096)
    for port in 5432, 8080:
        try:
            socket.create_connection((house.THERE, port), timeout=3).close()
            raise AssertionError(f"port {port} is open")
        except ConnectionRefusedError:
            pass
    is_(m.ask("sql select collname from pg_collation where collname = 'vi-x-icu'"), "vi-x-icu")
    is_(m.ask("sql select string_agg(x, '' order by x) from unnest(array['đ', 'e', 'd', 'ă', 'â', 'a', 'b']) x"), "aăâbdđe")
    assert "Permission denied" in m.ask("read /data/settings") and "Permission denied" in m.ask("list /data/db")
    free = int(re.search(r"MemAvailable: +(\d+)", m.ask("read /proc/meminfo"))[1])
    print(f"   {int(m.memory) - free // 1024} MB of {m.memory} are in use, the kernel's included")
    for one in "buddy-vision", "buddy-db":
        print(f"   {one}: {int(m.ask(f'read /sys/fs/cgroup/{one}/memory.current')) >> 20} MB, what it has read from the disk included")
    m.cut()
    with open(m.image, "rb") as f:
        f.seek(SEED_AT)
        is_(f.read(4096), bytes(4096))  # the keys are only where nobody else reads them
    m.on().well()
    print(f"   {time.monotonic() - m.began:.1f} s after a power cut")


def power(m):
    """The power fails again and again while four write to the database. What it said is kept must be there, and nothing torn."""
    known = [0] * 4
    for turn in range(int(os.environ.get("CUTS", 4))):
        m.on().well()
        if turn == 0:
            is_(m.ask("sql create table trial (who int, n int, more text, primary key (who, n))"), "ok")
        for who in range(4):
            there = [int(n) for n in m.ask(f"sql select n from trial where who = {who} order by n").split("|") if n != "ok"]
            assert there == list(range(len(there))) and known[who] <= len(there) <= known[who] + 1, f"turn {turn}: {len(there)} records, {known[who]} promised"
            known[who] = len(there)
        is_(m.ask("sql select count(*) from trial where more <> repeat(n::text, 400)"), "0")
        is_(m.ask("sql set enable_seqscan = off; select count(*) from trial"), str(sum(known)))  # its index knows the same ones

        def write(who):
            while on and base.quiet(m.ask, f"sql insert into trial values ({who}, {known[who]}, repeat('{known[who]}', 400))", 5) == "ok":
                known[who] += 1
                if base.luck.randrange(60) == 0:
                    base.quiet(m.ask, "sql checkpoint", 5)

        on, before = True, sum(known)
        all = [threading.Thread(target=write, args=(who,), daemon=True) for who in range(4)]
        [t.start() for t in all]
        time.sleep(1 + base.luck.random() * 6)
        m.cut()
        on = False
        [t.join() for t in all]
        assert sum(known) > before, "nothing was written"
    print(f"   {m.starts} cuts, {sum(known)} records, {m.lost} pieces of 512 bytes never got to the disk")


def falls(m):
    """The app is killed, and then the database under it. Both are there again, with all that was in it."""
    m.on().well()
    is_(m.ask("sql create table trial as select 7 n"), "ok")
    before = m.ask("sql select pg_postmaster_start_time()")
    is_(m.ask("kill buddy-vision"), "ok")
    began = time.monotonic()
    time.sleep(0.2)
    m.well()
    print(f"   the app is there again after {time.monotonic() - began:.1f} s")
    is_(m.ask("sql select pg_postmaster_start_time()"), before)
    # Nobody but itself may end it. It looks at this file once a minute, and gives up at once when it is not its own.
    m.ask("sql copy (select 1) to '/data/db/db/postmaster.pid'")
    m.until("sql select n from trial", lambda s: s == "7" and m.ask("sql select pg_postmaster_start_time()") != before, 150)
    m.well()


def shared(m):
    """The address that two hubs share comes here when the server says so, is let go again, and is not taken from another one."""
    at = "10.9.0.77"
    m.on().well()

    def wish(mode):
        is_(m.ask('put /data/hub/address {"address":"%s","mode":"%s","at":%d}' % (at, mode, int(m.ask("clock")) // 1000)), "ok")

    def there():
        try:
            socket.create_connection((at, 443), timeout=1).close()
            return True
        except OSError:
            return False

    def until(good, mode, wait):
        end = time.monotonic() + wait
        while there() != good:
            assert time.monotonic() < end, f"{at} is {'not ' if good else ''}there after {wait} s"
            if mode:
                wish(mode)
            time.sleep(0.5)

    until(True, "hold", 30)
    until(True, "hold", 5)
    until(False, None, 60)  # nobody says so any more, as when the server hangs
    until(True, "spare", 30)
    is_(m.get("/healthz")[0], 200)  # its own address stays
    wish("")
    until(False, None, 10)
    theirs = threading.Event()
    threading.Thread(target=house.has, args=(at, theirs), daemon=True).start()
    for _ in range(10):
        wish("spare")
        time.sleep(1)
    assert "10.9.0.77" not in m.ask("read /proc/net/fib_trie"), "taken from another machine"
    until_held = time.monotonic() + 100
    while at not in m.ask("read /proc/net/fib_trie"):  # but the one that leads takes it after a minute
        assert time.monotonic() < until_held
        wish("hold")
        time.sleep(1)
    theirs.set()


def images(m, system):
    """Plays the place that new systems come from."""
    raw = open(f"{base.MADE}/{system}", "rb").read()
    about = {"id": int(system[1:]), "commit": "abc", "size": len(raw), "sum": hashlib.sha256(raw).hexdigest(), "changes": ["a change"], "releases": []}

    class Answer(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            body = json.dumps(about).encode() if "about" in self.path else raw
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    server = http.server.ThreadingHTTPServer((house.HERE, IMAGES), Answer)
    threading.Thread(target=server.serve_forever, daemon=True).start()


def update(m):
    """An admin asks for the new version in the app: it is fetched, tried and kept by the app itself, and the data stays."""
    images(m, "s200")
    m.on().well()
    is_(m.ask("sql create table trial as select 7 n"), "ok")
    is_(m.ask("touch /data/server/update/ask/update"), "ok")
    m.until("init state", lambda s: s.startswith("ok running=s200 trial=false"), 120 * base.SLOW)
    m.until("read /data/server/update/state/status", lambda s: s.startswith("phase=done"), 30)
    is_(m.ask("sql select n from trial"), "7")
    m.cut()
    m.on().well()
    assert "running=s200" in m.ask("init state")


def bad_update(m):
    """In the new version the app does not work. The old one comes back by itself, says so, and the data is as it was."""
    images(m, "s300")
    m.on().well()
    is_(m.ask("sql create table trial as select 7 n"), "ok")
    is_(m.ask("touch /data/server/update/ask/update"), "ok")
    m.until("init state", lambda s: s.startswith("ok running=s300 trial=true"), 120 * base.SLOW)
    m.until("read /data/server/update/state/status", lambda s: s.startswith("phase=failed|reason=back"), 120 * base.SLOW)
    m.well()
    assert "running=s100" in m.ask("init state")
    is_(m.ask("sql select n from trial"), "7")


TRIALS = {t.__name__: t for t in [first_start, power, falls, shared, update, bad_update]}

if __name__ == "__main__":
    base.main(TRIALS, lambda _: Hub())
