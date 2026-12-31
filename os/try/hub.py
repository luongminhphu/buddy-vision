#!/usr/bin/env python3
"""Tries the hub on an emulated machine: unshare -rn python3 hub.py <arch> <folder that prepare-hub.sh made> <trial>...
Here the app itself runs, with its database. Without the name of a trial it lists them."""
import asyncio, base64, hashlib, http.client, http.server, importlib, json, os, queue, re, shutil, socket, ssl, struct, subprocess, sys, tempfile, threading, time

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

    def hand(self, data):
        """Becomes /data/spoke/new.tar there."""
        with socket.create_server((house.HERE, 0)) as s:
            def send():
                c, _ = s.accept()
                with c:
                    c.sendall(data)
            threading.Thread(target=send, daemon=True).start()
            is_(self.ask(f"fetch {house.HERE}:{s.getsockname()[1]} {len(data)}", 60), "ok")

    def get(self, path, wait=5, at=house.THERE):
        c = http.client.HTTPSConnection(at, timeout=wait, context=ANY)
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


def stands(m):
    """The app stands still: it is ended and started again, and the database beside it goes on."""
    m.on().well()
    for name in "buddy-vision", "buddy-db":
        was = m.ask(f"mtime /run/alive/{name}")
        m.until(f"mtime /run/alive/{name}", lambda s: s != was, 40 * base.SLOW)
    before = m.ask("sql select pg_postmaster_start_time()")
    is_(m.ask("stop buddy-vision"), "ok")
    began = time.monotonic()
    time.sleep(1)
    try:
        status = m.get("/healthz", wait=5)[0]
        raise AssertionError(f"it still answers: {status}")
    except OSError:
        pass
    m.well(300 + 60 * base.SLOW)
    print(f"   the app answers again after {time.monotonic() - began:.0f} s")
    is_(m.ask("sql select pg_postmaster_start_time()"), before)
    assert "buddy-vision stands still" in m.words


def loaded(m):
    """While eight videos of 1080p are decoded, the database falls twice and recovers from its log: for longer than a program
    may be silent, none is taken for one that stands still."""
    m.on().well()
    wide, high = 1920, 1080
    size = 54 + wide * high * 3
    m.hand(b"BM" + struct.pack("<IIIIiiHHIIiiII", size, 0, 54, 40, wide, high, 1, 24, 0, 0, 0, 0, 0, 0) + bytes(range(240)) * (wide * high * 3 // 240))
    is_(m.ask("run ffmpeg -v error -y -loop 1 -i new.tar -frames:v 50 -c:v libx264 -pix_fmt yuv420p -f mpegts v.ts", 600), "exit status: 0")
    decodes = [threading.Thread(target=base.quiet, args=(m.ask, f"run ffmpeg -v error -threads 1 -stream_loop -1 -i v.ts -c:v mjpeg -f mjpeg -y /dev/null", 3600), daemon=True) for _ in range(8)]
    [t.start() for t in decodes]
    began = time.monotonic()
    is_(m.ask("sql create table trial (n int, more text)", 60), "ok")
    for turn in range(2):
        base.quiet(m.ask, "sql insert into trial select n, repeat('x', 500) from generate_series(1, 100000) n", 120)
        before = m.ask("sql select pg_postmaster_start_time()", 60)
        # It looks at this file once a minute, and gives up at once, without a word to the disk, when it is not its own.
        m.ask("sql copy (select 1) to '/data/db/db/postmaster.pid'", 60)
        fell = time.monotonic()
        m.until("sql select pg_postmaster_start_time()", lambda s: not s.startswith("error") and s != before, 300)
        print(f"   the database is back {time.monotonic() - fell:.0f} s after it was told to fall")
    time.sleep(max(0, 420 - (time.monotonic() - began)))
    assert all(t.is_alive() for t in decodes), "the load ended"
    print(f"   load {m.ask('read /proc/loadavg', 60)}")
    for name in "buddy-vision", "buddy-db":
        was = m.ask(f"mtime /run/alive/{name}", 60)
        m.until(f"mtime /run/alive/{name}", lambda s: s != was, 120)
    assert "stands still" not in m.words, "taken for one that stands still"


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

    if hasattr(images, "server"):  # of the trial before
        images.server.shutdown()
        images.server.server_close()
    images.server = http.server.ThreadingHTTPServer((house.HERE, IMAGES), Answer)
    threading.Thread(target=images.server.serve_forever, daemon=True).start()


def update(m):
    """An admin asks for the new version in the app: it is fetched, tried and kept by the app itself, and the data stays."""
    images(m, "s200")
    m.on().well()
    is_(m.ask("sql create table trial as select 7 n"), "ok")
    is_(m.ask("touch /data/server/update/ask/update"), "ok")
    m.until("init state", lambda s: s.startswith("ok running=s200 trial=false"), 120 + 120 * base.SLOW)  # it has to be well for two minutes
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


def video(m):
    """The video tools find a camera by its name, speak with it encrypted, and know the formats between a picture and H.264."""
    m.on().well()
    with tempfile.TemporaryDirectory() as home, socket.create_server((house.HERE, 322)) as s:
        crt, key, _ = certificate(home, "house.test")
        about = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        about.load_cert_chain(crt, key)
        heard = []

        def camera():
            c, _ = s.accept()
            with about.wrap_socket(c, server_side=True) as c:
                heard.append(c.recv(1000))

        threading.Thread(target=camera, daemon=True).start()
        m.ask("run ffprobe -v error -rtsp_transport tcp rtsps://house.test/live", 60)
    assert heard and heard[0].startswith(b"OPTIONS rtsps://house.test:322/live"), heard
    wide, high = 320, 240
    size = 54 + wide * high * 3
    m.hand(b"BM" + struct.pack("<IIIIiiHHIIiiII", size, 0, 54, 40, wide, high, 1, 24, 0, 0, 0, 0, 0, 0) + bytes(range(240)) * (wide * high * 3 // 240))
    for step in "-f bmp_pipe -i new.tar -c:v libx264 -pix_fmt yuv420p -f mpegts a.ts", "-i a.ts -vf scale=160:-2 -frames:v 1 -c:v mjpeg -f mjpeg a.jpg":
        said = m.ask(f"run ffmpeg -v error -y {step}", 60)
        assert said == "exit status: 0", said
    assert "h264|320|240" in m.ask("run ffprobe -v error -show_entries stream=codec_name,width,height -of default=nk=1:nw=1 a.ts", 60)
    assert "mjpeg|160|120" in m.ask("run ffprobe -v error -show_entries stream=codec_name,width,height -of default=nk=1:nw=1 a.jpg", 60)


def certificate(home, name):
    """One for that name, its key, and the authority that both sides may trust."""
    def openssl(*words):
        subprocess.run(["openssl", *words], cwd=home, check=True, capture_output=True)

    new = ["req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "30"]
    openssl(*new, "-subj", "/CN=a trial's authority", "-keyout", "ca.key", "-out", "ca.crt")
    openssl(*new, "-subj", f"/CN={name}", "-addext", f"subjectAltName=DNS:{name}", "-addext", "basicConstraints=critical,CA:FALSE", "-CA", "ca.crt", "-CAkey", "ca.key", "-keyout", "key", "-out", "crt")
    return f"{home}/crt", f"{home}/key", f"{home}/ca.crt"


class Leader:
    """A hub of the usual kind, on this machine: the same programs, with a proxy in front that speaks HTTPS as Caddy does."""
    SHARED = "10.9.0.77"

    def __init__(self, code):
        self.home = tempfile.mkdtemp(prefix="buddy-lead-")
        self.root = f"{self.home}/root"
        os.mkdir(self.root)
        subprocess.run(["cp", "-a", os.environ.get("LEADER", f"{base.MADE}/hub") + "/.", self.root], check=True)
        shutil.copy(f"{base.__file__.rsplit('/', 1)[0]}/program/target/{os.uname().machine}-unknown-linux-musl/release/program", f"{self.root}/bin/")
        for folder, who, mode in ("data/hub", 10001, 0o755), ("data/db", 70, 0o700), ("data/server", 10001, 0o700), ("run/db", 70, 0o2750), ("proc", 0, 0o755), ("dev", 0, 0o755), ("tmp", 0, 0o1777):
            os.makedirs(f"{self.root}/{folder}", exist_ok=True)
            os.chown(f"{self.root}/{folder}", who, 10001 if folder == "run/db" else who)
            os.chmod(f"{self.root}/{folder}", mode)
        os.makedirs(f"{self.root}/var/run")
        os.symlink("/run/db", f"{self.root}/var/run/postgresql")  # where it is on Docker
        for what in "proc", "dev":
            subprocess.run(["mount", "--rbind", f"/{what}", f"{self.root}/{what}"], check=True)
        state = f"{self.root}/data/hub/state.json"
        with open(state, "w") as f:
            json.dump({"address": self.SHARED, "code": hashlib.sha256(code.encode()).hexdigest(), "until": int(time.time()) + 3600}, f)
        os.chown(state, 10001, 10001)
        crt, key, self.authority = certificate(self.home, "hub.test")
        self.all = [self.run("buddy-db", 70, HOME="/data/db", LOCPATH="/lib/locale")]
        while not os.path.exists(f"{self.root}/run/db/.s.PGSQL.5432"):
            time.sleep(0.1)
        self.all += [self.run("program", 10001), self.run("buddy-vision", 10001, HOME="/data/server", BV_DATABASE_URL="postgres://buddy@/buddy?host=/run/db", BV_BIND=house.HERE,
                     **dict(l.split("=", 1) for l in SETTINGS.splitlines()[1:]))]
        self.loop = asyncio.new_event_loop()
        about = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        about.load_cert_chain(crt, key)
        self.door = self.loop.run_until_complete(asyncio.start_server(self.carry, house.HERE, 443, ssl=about))
        threading.Thread(target=self.loop.run_forever, daemon=True).start()

    def run(self, name, user, **words):
        def become():
            os.chroot(self.root)
            os.chdir("/data/server" if user == 10001 else "/")
            os.setgroups([])
            os.setgid(user)
            os.setuid(user)

        with open(f"{self.home}/{name}.log", "wb") as log:
            return subprocess.Popen([f"/bin/{name}"], env={"PATH": "/bin", **words}, preexec_fn=become, stdout=log, stderr=log)

    async def carry(self, r, w):
        async def pump(r, w):
            try:
                while b := await r.read(1 << 16):
                    w.write(b)
                    await w.drain()
            except OSError:
                pass
            w.close()

        try:
            r2, w2 = await asyncio.open_connection("127.0.0.1", 8080)
        except OSError:
            return w.close()
        await asyncio.gather(pump(r, w2), pump(r2, w))

    def end(self):
        """Its power fails."""
        self.loop.call_soon_threadsafe(self.loop.stop)
        [p.kill() for p in self.all]
        self.door.close()


def second(m):
    """This machine is the second hub of one that runs already: it takes the copy, follows, throws out a new system whose database
    does not start, and leads by itself when the first one is gone. It needs a real root: sudo unshare -nmp --fork --mount-proc python3 hub.py ..."""
    key = base64.b64encode(os.urandom(32)).decode()
    code = "a-code-that-is-only-here"
    global SETTINGS
    SETTINGS += f"BV_SECRET_KEY={key}\n"
    lead = Leader(code)
    try:
        with open(m.image, "r+b") as f:
            f.seek(SEED_AT)
            f.write((SETTINGS + f"BV_FOLLOW={code}\nBV_FOLLOW_AT={house.HERE}:443\nSSL_CERT_FILE=/data/spoke/new.tar\n").encode())
        there = lambda ask: lead_ask(f"sql {ask}")
        lead_ask = lambda line: m.ask(line, at=house.HERE)
        there("create table trial (n int primary key, name text)")
        there("insert into trial select n, 'Ổi ' || n from generate_series(1, 5000) n")
        m.on().ready()
        m.hand(open(lead.authority, "rb").read())
        m.ask("kill buddy-vision")
        follows = lambda wait: m.until("sql select count(*) from trial, pg_stat_wal_receiver where status = 'streaming'", lambda s: s not in ("0",) and s.isdigit(), wait)
        is_(follows(90 * base.SLOW), "5000")
        there("insert into trial values (5001, 'new')")
        m.until("sql select name from trial where n = 5001", lambda s: s == "new", 20)
        is_(m.ask("sql select pg_is_in_recovery()"), "t")
        print(f"   {time.monotonic() - m.began:.0f} s from power until it follows")
        ids = [ask("sql select system_identifier from pg_control_system()") for ask in (lead_ask, m.ask)]
        is_(*ids)
        images(m, "s400")
        is_(m.ask("touch /data/server/update/ask/update"), "ok")
        m.until("init state", lambda s: s.startswith("ok running=s400 trial=true"), 120 * base.SLOW)
        # Long enough for the app to say that it stays, if it did not look at the database.
        m.until("read /data/server/update/state/status", lambda s: s.startswith("phase=failed|reason=back"), 240 + 120 * base.SLOW)
        assert "running=s100" in m.ask("init state")
        there("insert into trial values (5002, 'newer')")
        m.until("sql select name from trial where n = 5002", lambda s: s == "newer", 60 * base.SLOW)
        time.sleep(10)  # it says that it is ready
        lead.end()
        gone = time.monotonic()
        m.until("sql select pg_is_in_recovery()", lambda s: s == "f", 420)
        m.well()
        m.until("sql select count(*) from trial", lambda s: s == "5002", 60)
        is_(m.ask("sql insert into trial values (5003, 'here')"), "ok")
        end, said = time.monotonic() + 60, None
        while said != (200, True):
            assert time.monotonic() < end, said
            try:
                status, body = m.get("/hub/state", at=Leader.SHARED)
                said = status, json.loads(body)["leads"]
            except OSError as e:  # it starts again as the leader
                said = e
                time.sleep(0.5)
        print(f"   {time.monotonic() - gone:.0f} s from the end of the first hub until this one leads, at the same address")
    except BaseException:
        for one in "buddy-db", "buddy-vision":
            print(f"--- the first hub's {one}:\n" + open(f"{lead.home}/{one}.log").read()[-3000:])
        raise
    finally:
        lead.end()
        for what in "proc", "dev":
            subprocess.run(["umount", "-l", f"{lead.root}/{what}"])
        subprocess.run(["rm", "-rf", "--one-file-system", lead.home])  # should one of the two still be there


class Stick:
    """The stand-in Zigbee stick of stick/: a program on this machine that the emulator offers as a USB serial port."""

    def __init__(self):
        path = os.environ.get("STICK", f"{base.__file__.rsplit('/', 1)[0]}/stick/target/release/stick")
        self.program = subprocess.Popen([path], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        self.lines = queue.Queue()
        threading.Thread(target=lambda: [self.lines.put(line.split()) for line in self.program.stdout], daemon=True).start()
        self.port = self.next("port")[1]

    def next(self, word, wait=60 * base.SLOW):
        end = time.monotonic() + wait
        while True:
            line = self.lines.get(timeout=max(0.1, end - time.monotonic()))
            if line[0] == word:
                return line

    def do(self, words):
        self.program.stdin.write(words + "\n")
        self.program.stdin.flush()
        return self.next("done")[1] == "true"


def zigbee(m):
    """A Zigbee stick is taken into use, devices pair, and a flow switches one. After a power cut all of it goes on without pairing again, as after the stick was pulled out."""
    stick = Stick()
    plug = {"driver": "usb-serial", "chardev": "z", "id": "u", "serial": "Zigbee-trial"}
    m.more = ["-chardev", f"serial,id=z,path={stick.port}", "-device", ",".join([plug["driver"], *(f"{k}={v}" for k, v in plug.items() if k != "driver")]),
              # another serial port of the same chip, which does not call itself a Zigbee one, such as a UPS
              "-chardev", "null,id=n", "-device", "usb-serial,chardev=n,id=other,serial=UPS"]
    token, door, socket_ = "a-session-of-this-trial-only", "zigbee/0x00124b0000000003", "zigbee/0x0017880100000002"

    def api(method, path, body=None, want=(200, 204)):
        c = http.client.HTTPSConnection(house.THERE, timeout=30 * base.SLOW, context=ANY)
        try:
            c.request(method, path, None if body is None else json.dumps(body), {"Authorization": f"Bearer {token}"})
            r = c.getresponse()
            said = r.read()
            assert r.status in want, f"{method} {path}: {r.status} {said}"
            return json.loads(said) if said else None
        finally:
            c.close()

    def until(what, good, wait=60 * base.SLOW):
        end, said = time.monotonic() + wait, None
        while time.monotonic() < end:
            try:
                said = api("GET", "/api/gateways")[0]
                if good(said):
                    return said
            except (OSError, http.client.HTTPException) as e:
                said = e
            time.sleep(0.5)
        raise AssertionError(f"never {what}: {said}")

    def phase(want):
        return until(want, lambda g: (g.get("zigbee") or {}).get("phase") == want)

    def things(g):
        return {t["id"]: t for t in g["things"] if t["online"]}

    def owners(port, mine):
        """The port in use is the app's, and every other serial port stays root's."""
        for name in m.ask("list /sys/class/tty").split():
            if name.startswith("ttyUSB"):
                want = "10001" if mine and port == f"/dev/{name}" else "0"
                m.until(f"owner /dev/{name}", lambda uid: uid == want, 30 * base.SLOW)

    def locked_in():
        """The driver can't gain rights, and the kernel filters what it may ask."""
        for pid in m.ask("list /proc").split():
            status = m.ask(f"read /proc/{pid}/status") if pid.isdigit() else ""
            facts = dict(line.split(":", 1) for line in status.split("|") if ":" in line)
            if facts.get("Name", "").strip() == "bv-zigbee":
                is_((facts["NoNewPrivs"].strip(), facts["Seccomp"].strip()), ("1", "2"))
                return
        raise AssertionError("the driver does not run")

    def flow(what):
        """The door opens, and the flow's order reaches the stick."""
        m.until("sql select state from sensors", lambda s: s == "ok", 60 * base.SLOW)
        time.sleep(1.1)  # one reading of a sensor a second
        began = time.monotonic()
        stick.do("alarm door 1")
        stick.next("order")
        print(f"   {what}: {(time.monotonic() - began) * 1000:.0f} ms from the door to the order, in an emulator")
        time.sleep(1.1)
        stick.do("alarm door 0")

    m.on().well()
    m.ask("sql with u as (insert into users (provider, principal, role, name) values ('google', 'someone@house.test', 'admin', 'Someone') on conflict (provider, principal) do update set role = 'admin' returning id) "
          f"insert into sessions select '{hashlib.sha256(token.encode()).hexdigest()}', id, extract(epoch from now())::bigint, extract(epoch from now())::bigint from u")
    g = until("a stick found", lambda g: (g.get("zigbee") or {}).get("sticks"))
    assert g["zigbee"]["own"], g
    api("PUT", "/api/nodes/0/gateway", {"on": True})
    assert len(g["zigbee"]["sticks"]) == 1, g
    api("PUT", "/api/zigbee", {"on": True, "port": g["zigbee"]["sticks"][0]["port"], "adapter": "ember"})
    g = phase("running")
    owners(g["zigbee"]["port"], True)
    locked_in()
    api("PUT", "/api/zigbee/pairing", {"on": True})
    for name in "door", "plug":
        assert stick.do(f"join {name}"), name
    until("both paired", lambda g: {door, socket_} <= things(g).keys() and any(p["id"] == "state" and p["value"] == 1 for p in things(g)[socket_]["points"]))
    api("POST", "/api/sensors", {"node": 0, "kind": "device", "address": door, "field": "contact", "measures": "contact", "name": "Door", "unit": "", "low": None, "high": None})
    api("POST", "/api/gadgets", {"node": 0, "device": socket_, "option": "state", "kind": "light", "name": "Light"})
    sensor, gadget = (int(m.ask(f"sql select id from {t}")) for t in ("sensors", "gadgets"))
    api("POST", "/api/automations", {"name": "Door lights", "enabled": True, "when": {"kind": "sensor", "sensors": [sensor], "becomes": "high"}, "ifs": [], "thens": [{"kind": "switch", "gadget": gadget, "seconds": 3600}]})
    api("POST", f"/api/gadgets/{gadget}/switch", {"on": False})
    stick.next("order")
    stick.do("alarm door 0")
    flow("first")
    m.until("sql select count(*) from gateways where zigbee_enc is not null", lambda s: s == "1", 30)

    time.sleep(6)  # the driver writes what it knows of the devices at most every 5 s
    m.cut()
    m.on().well()
    phase("running")
    until("both there again", lambda g: {door, socket_} <= things(g).keys())
    stick.do("alarm door 0")
    flow("after a power cut, nothing paired again")

    m.monitor("device_del", id="u")
    phase("gone")
    assert m.get("/healthz")[0] == 200
    # the emulator does not let go of the first line to the stick's port, so it goes in again on a second one
    m.monitor("chardev-add", id="z2", backend={"type": "serial", "data": {"device": stick.port}})
    m.monitor("device_add", **plug | {"chardev": "z2"})
    phase("running")
    stick.do("alarm door 0")
    flow("after it was put in again")
    port = phase("running")["zigbee"]["port"]
    owners(port, True)
    api("PUT", "/api/zigbee", {"on": False})
    owners(port, False)
    stick.program.kill()


def onvif():
    """As much of an ONVIF camera as the app asks before it shows one. Its video does not come."""
    said = {
        "GetCapabilities": f"<Capabilities><Media><XAddr>http://{house.HERE}:8899/media</XAddr></Media></Capabilities>",
        "GetProfiles": '<Profiles token="main"><Name>main</Name><VideoEncoderConfiguration token="e"><Resolution><Width>1280</Width>'
                       "<Height>720</Height></Resolution></VideoEncoderConfiguration></Profiles>",
        "GetStreamUri": f"<MediaUri><Uri>rtsp://{house.HERE}:1/none</Uri></MediaUri>",
    }

    class Camera(http.server.BaseHTTPRequestHandler):
        def do_POST(self):
            asked = self.rfile.read(int(self.headers["Content-Length"])).decode()
            op = next((k for k in said if k in asked), "Nothing")
            body = (f'<Envelope xmlns="http://www.w3.org/2003/05/soap-envelope"><Body><{op}Response>{said.get(op, "")}'
                    f"</{op}Response></Body></Envelope>").encode()
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *a):
            pass

    server = http.server.ThreadingHTTPServer((house.HERE, 8899), Camera)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


class Phone:
    """One connection that speaks HTTP/2, as browsers do: as much of it as asking and reading to the end takes."""

    def __init__(self, cookie):
        tls = ssl.create_default_context()
        tls.check_hostname, tls.verify_mode = False, ssl.CERT_NONE
        tls.set_alpn_protocols(["h2"])
        self.s = tls.wrap_socket(socket.create_connection((house.THERE, 443), timeout=120 * base.SLOW))
        is_(self.s.selected_alpn_protocol(), "h2")
        self.f, self.cookie, self.stream = self.s.makefile("rb"), cookie, 1
        # Room for all that will ever come, so that none has to be asked for again.
        self.s.sendall(b"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")
        self.frame(4, 0, 0, struct.pack(">HI", 4, 2**31 - 1))
        self.frame(8, 0, 0, struct.pack(">I", 2**31 - 65536))

    def frame(self, kind, flags, stream, body):
        self.s.sendall(struct.pack(">I", len(body))[1:] + struct.pack(">BBI", kind, flags, stream) + body)

    def get(self, path):
        """How many bytes came."""
        heads = [(":method", "GET"), (":scheme", "https"), (":authority", house.THERE), (":path", path), ("cookie", self.cookie)]
        text = lambda t: bytes([len(t)]) + t.encode()  # each shorter than 127
        self.frame(1, 5, self.stream, b"".join(b"\0" + text(k) + text(v) for k, v in heads))
        got = 0
        while True:
            head = self.f.read(9)
            size, kind, flags, stream = int.from_bytes(head[:3], "big"), head[3], head[4], int.from_bytes(head[5:], "big")
            body = self.f.read(size)
            assert kind not in (3, 7), (kind, body)  # the other side gave up
            if kind in (4, 6) and not flags & 1:
                self.frame(kind, 1, 0, body if kind == 6 else b"")
            if stream == self.stream:
                got += size if kind == 0 else 0
                if flags & 1:
                    self.stream += 2
                    return got


def live(m):
    """The connection with live video gets BBR once it shows loss, with the API that shares it, and not on a good line."""
    m.tap += ",vnet_hdr=off"  # or the line would lose 64 KB at a time
    m.on().well()
    camera = onvif()
    token, now = "trial" * 8, int(time.time())
    signed_in = hashlib.sha256(token.encode()).hexdigest()  # the admin of the settings is there from the start
    is_(m.ask("sql insert into sessions (token_hash, user_id, created_at, last_seen) "
              f"select '{signed_in}', id, {now}, {now} from users where principal = 'someone@house.test'"), "ok")
    other = http.client.HTTPSConnection(house.THERE, timeout=60 * base.SLOW, context=ANY)

    def ask(method, path, body=None):
        other.request(method, path, None if body is None else json.dumps(body), {"Cookie": f"__Host-bv_session={token}", "Content-Type": "application/json"})
        r = other.getresponse()
        return r.status, r.read()

    status, body = ask("POST", "/api/cameras", {"name": "a", "url": f"http://{house.HERE}:8899/onvif/device_service"})
    assert status == 201, (status, body)
    status, body = ask("POST", f"/api/cameras/{json.loads(body)['id']}/live", {})
    assert status == 201, (status, body)
    path = json.loads(body)["path"]  # there is no video behind it, but each ask for it is one for live video

    def watched():
        """A phone downloads some megabytes over one connection, asking for video in between. Which way it has then."""
        phone = Phone(f"__Host-bv_session={token}")
        for _ in range(4):
            assert sum(phone.get("/app.js") for _ in range(12)) > 3 << 20
            phone.get(path)
        return m.ask(f"congestion {phone.s.getsockname()[1]}", 60)

    is_(watched(), "cubic")
    lose = "INPUT -i house -p tcp -m statistic --mode random --probability 0.01 -j DROP".split()  # 1 % of what the hub sends
    subprocess.run(["iptables", "-A", *lose], check=True)
    try:
        is_(watched(), "bbr")
    finally:
        subprocess.run(["iptables", "-D", *lose], check=True)
    is_(m.ask(f"congestion {other.sock.getsockname()[1]}", 60), "cubic")
    camera.shutdown()


TRIALS = {t.__name__: t for t in [first_start, power, falls, stands, loaded, shared, video, live, update, bad_update, zigbee]}
if sys.argv[3:] != ["all"]:
    TRIALS["second"] = second

if __name__ == "__main__":
    base.main(TRIALS, lambda _: Hub())
