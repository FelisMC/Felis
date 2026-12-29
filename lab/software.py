#!/usr/bin/env python3
"""Helpers of software.sh: panel calls, an account server and a Minecraft client for every protocol from 1.7 to 26.4."""
import base64, ctypes, ctypes.util, gzip, hashlib, hmac, http.client, http.cookiejar, http.server, json, os, re, socket, ssl
import struct, subprocess, sys, threading, time, urllib.error, urllib.parse, urllib.request, uuid, zlib

ACCOUNTS = "http://10.77.0.1:8000/lab"
HAS_JOINED = ACCOUNTS + "/sessionserver/session/minecraft/hasJoined"


# Panel

def call(method, url, body=None, headers=None):
    jar = http.cookiejar.MozillaCookieJar(os.path.join(os.environ["HUNT_ROOT"], "jars", "main.jar"))
    jar.load(ignore_discard=True, ignore_expires=True)
    opener = urllib.request.build_opener(urllib.request.HTTPSHandler(context=ssl._create_unverified_context()),
                                         urllib.request.HTTPCookieProcessor(jar))
    data = body if body is None or isinstance(body, bytes) else json.dumps(body).encode()
    if data is not None and headers is None:
        headers = {"Content-Type": "application/json"}
    req = urllib.request.Request(os.environ["FELIS_BASE"] + url, method=method, data=data, headers=headers or {})
    try:
        with opener.open(req, timeout=240) as res:
            code, text = res.status, res.read().decode(errors="replace")
    except urllib.error.HTTPError as err:
        code, text = err.code, err.read().decode(errors="replace")
    except (OSError, http.client.HTTPException) as err:
        return 0, {"error": {"code": "unreachable", "message": str(err)}}
    try:
        return code, json.loads(text) if text.strip() else {}
    except ValueError:
        return code, {"error": {"code": "", "message": text[:300]}}


def problem(answer):
    err = answer.get("error")
    return f"{err.get('code')}: {err.get('message')}" if isinstance(err, dict) else json.dumps(answer, ensure_ascii=False)[:600]


def must(method, url, body=None, headers=None, patience=0, empty=None):
    """The answer; the status named as empty counts as an answer without content."""
    end = time.time() + patience
    while True:
        code, answer = call(method, url, body, headers)
        if 200 <= code < 300:
            return answer
        if code == empty:
            return {}
        if code not in (0, 409, 429, 502, 503) or time.time() > end:
            sys.exit(f"{method} {url} -> HTTP {code} {problem(answer)}")
        time.sleep(4)


def base(name):
    return f"/api/v1/servers/{name}"


def log(*parts):
    print(time.strftime("%H:%M:%S"), *parts, flush=True)


def policy():
    """Lets players of the lab's account server reach a server by its own name without a limit on running servers."""
    url = "/api/v1/settings/wake-policy"
    must("PUT", url, {"maxRunningServers": 0, "wakeCooldownSeconds": 0, "revision": must("GET", url)["revision"]})
    url = "/api/v1/settings/auth-sources"
    must("PUT", url, {"mojang": {"enabled": False, "position": 0}, "revision": must("GET", url)["revision"],
                      "sources": [{"tag": "lab", "prefix": "LB", "url": HAS_JOINED, "api_url": "", "enabled": True}]})
    url = "/api/v1/settings/entry-policy"
    must("PUT", url, {"useLobby": False, "mode": "domain", "defaultServer": "", "requireAccountLink": False, "offlineAction": "wake",
                      "waitingSpace": "login", "fallbackServer": "", "revision": must("GET", url)["revision"]})
    print("saved")


# Catalogue and life of a server

def versions(kind):
    return must("GET", f"/api/v1/software/{kind}/versions", patience=60)["versions"]


def detail(kind, version, empty=None):
    return must("GET", f"/api/v1/software/{kind}/versions/{urllib.parse.quote(version)}", patience=60, empty=empty)


def newest(kind):
    print(next((r["id"] for r in versions(kind) if r["stable"]), None) or sys.exit(f"{kind} offers no release"))


def unfinished(kind):
    """Prints the newest pre-release or snapshot with a build and a Java version, or an empty line without any."""
    tried = [r["id"] for r in versions(kind) if not r["stable"]][:20]
    for version in tried:
        answer = detail(kind, version, empty=400)
        if answer.get("java") and (answer["builds"] or kind == "vanilla"):
            return print(version)
    print()
    if len(tried) == 20:
        sys.exit(f"none of these can run: {tried}")


def offers(kind, oldest, *more):
    offered = versions(kind)
    rows, releases = [r["id"] for r in offered], [r["id"] for r in offered if r["stable"]]
    print(f"{len(rows)} versions, releases from {releases[0]} to {releases[-1]}")
    if releases[-1] != oldest:
        sys.exit(f"the oldest release is {releases[-1]}, documented is {oldest}")
    missing = [v for v in more if v not in rows]
    if missing:
        sys.exit(f"not offered: {missing}")


def build(kind, version, which):
    rows = detail(kind, version)["builds"]
    print(rows[0 if which == "newest" else -1]["id"])


def software(kind, version, given):
    spec = {"type": kind, **given}
    if version != "-":
        spec["minecraftVersion"] = version
    if "java" in spec:
        spec["java"] = int(spec["java"])
    return spec


def make(name, kind, version, *options):
    given = dict(o.split("=", 1) for o in options)
    body = {"name": name, "subdomain": name, "memory": given.pop("memory", "2Gi"), "storage": given.pop("storage", "4Gi"),
            "acceptEula": True, "software": software(kind, version, given)}
    end = time.time() + 900
    while True:
        code, answer = call("POST", "/api/v1/servers", body)
        if code != 503 or "runtime_unavailable" not in problem(answer) or time.time() > end:
            break
        time.sleep(5)
    if code != 201:
        sys.exit(f"HTTP {code} {problem(answer)}")
    print(answer)
    must("PATCH", base(name), {"idleStopSeconds": 0}, patience=60)


def switch(name, kind, version, *options):
    spec = software(kind, version, dict(o.split("=", 1) for o in options))
    print(must("PATCH", base(name), {"software": spec, "confirmSoftwareChange": True}, patience=60))
    now = status(name).get("software") or {}
    if (now.get("type"), now.get("minecraftVersion")) != (kind, version):
        sys.exit(f"the server still names {now}")


def unconfirmed(name, kind, version):
    code, answer = call("PATCH", base(name), {"software": software(kind, version, {})})
    if code != 409 or "software_change_unconfirmed" not in problem(answer):
        sys.exit(f"HTTP {code} {problem(answer)}")
    now = status(name)["software"]
    if now["type"] == kind:
        sys.exit(f"the refused change was saved: {now}")


def status(name):
    code, answer = call("GET", base(name) + "/status")
    return answer if code == 200 else {}


def watch(name, secs, done):
    start, last = time.time(), None
    while True:
        now = status(name)
        stage = now.get("startup") or {}
        line = " ".join(f"{k}={now.get(k)}" for k in ("phase", "ready")) + " " + str(stage.get("stage") or "")
        if line != last:
            log(line)
            last = line
        if now and done(now):
            return now
        waited = time.time() - start
        given_up = waited > 30 and (now.get("startGaveUp") or now.get("crashStopped"))
        if waited > float(secs) or given_up:
            sys.exit(f"{name} after {waited:.0f}s: {json.dumps(now, ensure_ascii=False)[:1800]}")
        time.sleep(2)


def running(name, secs="600"):
    watch(name, secs, lambda now: now.get("phase") == "Running" and now.get("ready"))


def crashed_and_back(name, reason, secs):
    """Waits for a crash that is newer than the last one on record and for the server to run again after it."""
    before = (status(name).get("lastCrash") or {}).get("at")

    def back(now):
        crash = now.get("lastCrash") or {}
        return crash.get("at") != before and crash.get("reason") == reason and now.get("phase") == "Running" and now.get("ready")

    watch(name, secs, back)


def up(name, secs="900"):
    must("POST", base(name) + "/wake", patience=180)
    running(name, secs)


def down(name, secs="240"):
    must("POST", base(name) + "/stop", patience=60)
    watch(name, secs, lambda now: now.get("phase") == "Stopped")


def stays_stopped(name, secs="45"):
    watch(name, 240, lambda now: now.get("phase") == "Stopped")
    end = time.time() + float(secs)
    while time.time() < end:
        now = status(name)
        if now and (now["phase"], now["desiredState"]) != ("Stopped", "Stopped"):
            sys.exit(f"it went on: {json.dumps(now, ensure_ascii=False)[:900]}")
        time.sleep(3)


def ended(name):
    """The last stop was a clean one: the game saved its worlds and no crash is on record."""
    end = time.time() + 30
    while True:
        now = status(name)
        events = now.get("events") or []
        if events and events[-1]["type"] == "Stopped" or time.time() > end:
            break
        time.sleep(3)
    print(json.dumps(events, ensure_ascii=False))
    if now.get("lastCrash") or [e for e in events if e["type"] in ("Crashed", "StartFailed", "HostRestarted")]:
        sys.exit(f"a crash is on record: {now.get('lastCrash')}")
    if not events or events[-1]["type"] != "Stopped":
        sys.exit("the stop is not on record")
    if b"saving worlds" in read(name, "logs/latest.log").lower():
        return
    # Log4j of old versions stops writing as soon as the game is told to end.
    started = [e["at"] for e in events if e["type"] == "Started"][-1][:19]
    saved = next(e["mod_time"] for e in must("GET", f"{base(name)}/files?path=world", patience=90)["entries"] if e["name"] == "level.dat")[:19]
    print(f"started {started}, level.dat written {saved}")
    if saved <= started:
        sys.exit("neither the log nor the world says that the worlds were saved")


# Files

def read(name, path):
    return base64.b64decode(must("GET", f"{base(name)}/file?path={urllib.parse.quote(path)}", patience=90)["content"])


def folder(name, path):
    """Makes the folder unless the server has it."""
    end = time.time() + 180
    while True:
        code, answer = call("POST", f"{base(name)}/files/mkdir?path={urllib.parse.quote(path)}")
        if 200 <= code < 300 or "exist" in problem(answer):
            return print(code)
        if code not in (0, 409, 429, 502, 503) or time.time() > end:
            sys.exit(f"HTTP {code} {problem(answer)}")
        time.sleep(4)


def upload(name, path, file):
    with open(file, "rb") as f:
        data = f.read()
    digest = hashlib.sha256(data)
    headers = {"Content-Type": "application/octet-stream", "Content-Digest": f"sha-256=:{base64.b64encode(digest.digest()).decode()}:"}
    answer = must("PUT", f"{base(name)}/files/upload?path={urllib.parse.quote(path)}&overwrite=true", data, headers, patience=180)
    print(answer)
    if answer["sha256"] != digest.hexdigest():
        sys.exit("the server stored something else")


def upload_parts(name, path, file):
    """Sends a file over the 64 MiB of one request the way the panel does."""
    with open(file, "rb") as f:
        data = f.read()
    url = f"{base(name)}/files/uploads"
    session = must("POST", f"{url}?path={urllib.parse.quote(path)}", {"size": len(data)}, patience=180)
    size = session["part_max_bytes"]
    for offset in range(0, len(data), size):
        part = data[offset:offset + size]
        digest = base64.b64encode(hashlib.sha256(part).digest()).decode()
        must("PUT", f"{url}/{session['id']}?offset={offset}", part, {"Content-Type": "application/octet-stream", "Content-Digest": f"sha-256=:{digest}:"})
    op = must("POST", f"{url}/{session['id']}/commit", {"overwrite": True}, patience=60)["op"]
    end = time.time() + 180
    while op["state"] == "running" and time.time() < end:
        time.sleep(2)
        op = next(o for o in must("GET", f"{base(name)}/files/ops")["ops"] if o["id"] == op["id"])
    print(f"{len(data)} bytes", op)
    if op["state"] != "succeeded":
        sys.exit("the file did not land")


def latest_log(name):
    print(read(name, "logs/latest.log").decode(errors="replace"))


def log_has(name, want):
    text = read(name, "logs/latest.log").decode(errors="replace")
    found = [line for line in text.splitlines() if re.search(want, line, re.I)]
    print("\n".join(found[:5]))
    if not found:
        sys.exit(f"no line of {len(text)} characters matches {want!r}\n{text[:1500]}")


def log_lacks(name, bad):
    found = [line for line in read(name, "logs/latest.log").decode(errors="replace").splitlines() if re.search(bad, line, re.I)]
    if found:
        sys.exit("\n".join(found[:5]))


def operators(name, *players):
    """ops.json names exactly these players."""
    text = read(name, "ops.json").decode(errors="replace")
    print(text)
    if sorted(row["name"] for row in json.loads(text or "[]")) != sorted(players):
        sys.exit(f"expected {players}")


# Backups

def archives(name):
    return must("GET", f"/api/v1/backups?server={name}", patience=30)["backups"]


def jobs(name, kind):
    rows = must("GET", base(name) + "/jobs", patience=30)["jobs"]
    return {(j["name"], j.get("started_at")): j for j in rows if j["kind"] == kind}


def finish_job(name, kind, known):
    end, last = time.time() + 600, None
    while time.time() < end:
        now = next((j for key, j in jobs(name, kind).items() if key not in known), None)
        if now != last:
            log(json.dumps(now))
            last = now
        if now and now["state"] != "running":
            return now["state"] == "succeeded" or sys.exit(f"the {kind} {now['state']}")
        time.sleep(3)
    sys.exit(f"no {kind} ended within 10 minutes")


def backup(name):
    """Prints the id of the new backup last."""
    old, known = {b["id"] for b in archives(name)}, jobs(name, "backup")
    must("POST", base(name) + "/backup", patience=120)
    finish_job(name, "backup", known)
    end = time.time() + 60
    while time.time() < end:
        new = [b["id"] for b in archives(name) if b["id"] not in old]
        if new:
            return print(new[0])
        time.sleep(3)
    sys.exit("the new backup is not listed")


def restore(name, backup_id):
    known = jobs(name, "restore")
    must("POST", base(name) + "/restore-backup", {"backup_id": backup_id, "safety_snapshot": False}, patience=300)
    finish_job(name, "restore", known)


# Console

def run(name, command, want="", secs="60"):
    """Runs the command until its answer matches."""
    end = time.time() + float(secs)
    while True:
        code, answer = call("POST", base(name) + "/command", {"command": command})
        output = (answer.get("output") or "") if code == 200 else problem(answer)
        if code == 200 and re.search(want, output, re.I | re.S):
            return print(f"{command} -> {output}")
        if code in (400, 403, 404) or time.time() > end:
            sys.exit(f"{command} -> HTTP {code} {output!r}, expected {want!r}")
        time.sleep(4)


def typed(name, *commands):
    for command in commands:
        must("POST", base(name) + "/command", {"command": command, "console": True}, patience=30)
        time.sleep(1)


PLACES = {"overworld": 200, "the_nether": 100, "the_end": 100}


def mark(name):
    for place, y in PLACES.items():
        run(name, f"execute in minecraft:{place} run forceload add 0 0")
        run(name, f"execute in minecraft:{place} run setblock 0 {y} 0 minecraft:diamond_block", "changed the block")
    marked(name)


def marked(name):
    for place, y in PLACES.items():
        run(name, f"execute in minecraft:{place} run forceload add 0 0")
        run(name, f"execute in minecraft:{place} if block 0 {y} 0 minecraft:diamond_block", "test passed")


# Account server

class Accounts(http.server.BaseHTTPRequestHandler):
    """A Yggdrasil account and session server that knows every name and accepts every password."""
    joined, names = {}, {}

    def profile(self, name):
        player = hashlib.md5(name.lower().encode()).hexdigest()
        self.names.setdefault(player, name)
        return {"id": player, "name": self.names[player], "properties": []}

    def answer(self, body=None):
        data = b"" if body is None else json.dumps(body).encode()
        self.send_response(204 if body is None else 200)
        self.send_header("Content-Type", "application/json")
        if body is not None:
            self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)))
        if self.path.endswith("/join"):
            self.joined[body["serverId"]] = body.get("name") or self.names[body["selectedProfile"].replace("-", "")]
            return self.answer()
        if self.path.endswith("/authenticate"):
            profile = self.profile(body["username"])
            return self.answer({"accessToken": "lab-" + profile["id"], "clientToken": "lab", "availableProfiles": [profile], "selectedProfile": profile})
        if self.path.endswith("/refresh"):
            profile = self.profile(self.names[body["accessToken"].removeprefix("lab-")])
            return self.answer({"accessToken": body["accessToken"], "clientToken": "lab", "selectedProfile": profile})
        if not isinstance(body, list):
            return self.answer()
        self.answer([self.profile(n) for n in body if re.fullmatch(r"\w{1,16}", n)])

    def do_GET(self):
        url = urllib.parse.urlparse(self.path)
        if url.path.rstrip("/") == urllib.parse.urlparse(ACCOUNTS).path:
            return self.answer({"meta": {"serverName": "lab"}, "skinDomains": []})
        if url.path.endswith("/hasJoined"):
            query = dict(urllib.parse.parse_qsl(url.query))
            name = self.joined.get(query.get("serverId"))
            return self.answer(self.profile(name) if name and name.lower() == query.get("username", "").lower() else None)
        name = self.names.get(url.path.rsplit("/", 1)[-1].replace("-", ""))
        self.answer(self.profile(name) if name else None)

    def log_message(self, fmt, *args):
        log(fmt % args)


def accounts(port):
    http.server.ThreadingHTTPServer(("", int(port)), Accounts).serve_forever()


def listen(port, file):
    """Records who connects; the file has one line per connection."""
    with socket.create_server(("", int(port))) as server:
        while True:
            peer, address = server.accept()
            with peer, open(file, "a") as out:
                print(time.strftime("%H:%M:%S"), address[0], file=out)


# Ciphers of the login

class Cfb8:
    lib = None

    def __init__(self, key, iv, sealing):
        if Cfb8.lib is None:
            lib = Cfb8.lib = ctypes.CDLL(ctypes.util.find_library("crypto") or "libcrypto.so.3")
            lib.EVP_CIPHER_CTX_new.restype = lib.EVP_aes_128_cfb8.restype = ctypes.c_void_p
            lib.EVP_CipherInit_ex.argtypes = [ctypes.c_void_p] * 3 + [ctypes.c_char_p] * 2 + [ctypes.c_int]
            lib.EVP_CipherUpdate.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.POINTER(ctypes.c_int), ctypes.c_char_p, ctypes.c_int]
        self.ctx = self.lib.EVP_CIPHER_CTX_new()
        if not self.lib.EVP_CipherInit_ex(self.ctx, self.lib.EVP_aes_128_cfb8(), None, key, iv, int(sealing)):
            sys.exit("libcrypto has no AES-CFB8")

    def run(self, data):
        out, size = ctypes.create_string_buffer(len(data) + 16), ctypes.c_int()
        self.lib.EVP_CipherUpdate(self.ctx, out, ctypes.byref(size), data, len(data))
        return out.raw[:size.value]


def der(data, at):
    """Start and end of the content of the DER element at this offset."""
    size, at = data[at + 1], at + 2
    if size & 0x80:
        width = size & 0x7F
        size, at = int.from_bytes(data[at:at + width], "big"), at + width
    return at, at + size


def rsa(key, message):
    at, _ = der(key, 0)
    _, at = der(key, at)
    at, _ = der(key, at)
    at, _ = der(key, at + 1)
    start, end = der(key, at)
    modulus = int.from_bytes(key[start:end], "big")
    start, end = der(key, end)
    exponent = int.from_bytes(key[start:end], "big")
    size = (modulus.bit_length() + 7) // 8
    padding = bytes(b % 255 + 1 for b in os.urandom(size - 3 - len(message)))
    return pow(int.from_bytes(b"\0\2" + padding + b"\0" + message, "big"), exponent, modulus).to_bytes(size, "big")


P = 2 ** 255 - 19
X25519_DER = bytes.fromhex("302a300506032b656e032100")
SALTS = struct.pack(">3q", 3195254534265565831, 8302438179253405948, 6794457759077931664)


def x25519(secret, point=b"\x09" + bytes(31)):
    k = int.from_bytes(secret, "little") & ((1 << 255) - 8) | 1 << 254
    x1 = int.from_bytes(point, "little") & ((1 << 255) - 1)
    x2, z2, x3, z3, swapped = 1, 0, x1, 1, 0
    for t in range(254, -1, -1):
        bit = k >> t & 1
        if swapped != bit:
            x2, x3, z2, z3 = x3, x2, z3, z2
        swapped = bit
        a, b = x2 + z2, x2 - z2
        aa, bb = a * a % P, b * b % P
        e, da, cb = aa - bb, (x3 - z3) * a % P, (x3 + z3) * b % P
        x3, z3 = (da + cb) ** 2 % P, x1 * (da - cb) ** 2 % P
        x2, z2 = aa * bb % P, e * (aa + 121665 * e) % P
    if swapped:
        x2, z2 = x3, z3
    return (x2 * pow(z2, P - 2, P) % P).to_bytes(32, "little")


def java_random(seed, count):
    """What java.util.Random writes into a byte array."""
    mask = (1 << 48) - 1
    state, out = (seed ^ 0x5DEECE66D) & mask, b""
    while len(out) < count:
        state = (state * 0x5DEECE66D + 0xB) & mask
        out += (state >> 16).to_bytes(4, "little")
    return out[:count]


def java_hash(data):
    """java.util.Arrays.hashCode of a byte array."""
    n = 1
    for b in data:
        n = (31 * n + (b - 256 if b > 127 else b)) & 0xFFFFFFFF
    return n - (1 << 32) if n >> 31 else n


def selftest():
    """Published vectors for the parts of the login that the standard library lacks."""
    assert x25519(bytes.fromhex("5dab087e624a8a4b79e17f8b83800ee66f3bb1292618b6fd1c2f8b27ff88e0eb")).hex() \
        == "de9edb7d7b7dc1b4d35b61c2ece435373f8343c85b78674dadfc7e146f882b4f"
    assert java_random(0, 4).hex() == "60b420bb"
    assert str(offline_id("Notch")) == "b50ad385-829d-3141-a216-7e7d7539ba7f"
    key, iv = bytes.fromhex("2b7e151628aed2a6abf7158809cf4f3c"), bytes(range(16))
    plain_text = bytes.fromhex("6bc1bee22e409f96e93d7e117393172aae2d")
    sealed = Cfb8(key, iv, True).run(plain_text)
    assert sealed.hex() == "3b79424c9c0dd436bace9e0ed4586a4f32b9"
    assert Cfb8(key, iv, False).run(sealed) == plain_text
    print("as published")


# Minecraft

def varint(n):
    out = b""
    while True:
        n, low = n >> 7, n & 0x7F
        out += bytes([low | (0x80 if n else 0)])
        if not n:
            return out


def string(text):
    data = text.encode()
    return varint(len(data)) + data


def offline_id(name):
    d = bytearray(hashlib.md5(b"OfflinePlayer:" + name.encode()).digest())
    d[6], d[8] = d[6] & 0x0F | 0x30, d[8] & 0x3F | 0x80
    return uuid.UUID(bytes=bytes(d))


def plain(part):
    """The readable text of a chat component."""
    if isinstance(part, list):
        return "".join(plain(p) for p in part)
    if not isinstance(part, dict):
        return str(part)
    return "".join(str(part.get(k, "")) for k in ("text", "translate")) + plain(part.get("with", [])) + plain(part.get("extra", []))


class Closed(Exception):
    pass


class Buf:
    def __init__(self, data):
        self.data, self.at = data, 0

    def take(self, n):
        if self.at + n > len(self.data):
            raise Closed(f"a short packet: {self.data[:80].hex()}")
        self.at += n
        return self.data[self.at - n:self.at]

    def rest(self):
        return self.take(len(self.data) - self.at)

    def byte(self):
        return self.take(1)[0]

    def varint(self):
        n = shift = 0
        while True:
            b = self.byte()
            n |= (b & 0x7F) << shift
            if b < 0x80:
                return n
            shift += 7

    def string(self):
        return self.take(self.varint()).decode(errors="replace")

    def unpack(self, fmt):
        return struct.unpack(">" + fmt, self.take(struct.calcsize(">" + fmt)))[0]

    def text(self):
        return "".join(c if c.isprintable() else " " for c in self.data[self.at:].decode(errors="replace")).strip()[:400]


class Wire:
    def __init__(self, host, port):
        self.sock = socket.create_connection((host, int(port)), timeout=10)
        self.sock.settimeout(1)
        self.buffer, self.opened, self.sealed, self.threshold = bytearray(), None, None, -1

    def send(self, pid, data=b""):
        body = varint(pid) + data
        if self.threshold >= 0:
            body = varint(0) + body if len(body) < self.threshold else varint(len(body)) + zlib.compress(body)
        frame = varint(len(body)) + body
        self.sock.sendall(self.sealed.run(frame) if self.sealed else frame)

    def encrypt(self, opened, sealed):
        self.opened, self.sealed = opened, sealed
        self.buffer = bytearray(opened.run(bytes(self.buffer)))

    def fill(self, size):
        while len(self.buffer) < size:
            part = self.sock.recv(65536)
            if not part:
                raise Closed("")
            self.buffer += self.opened.run(part) if self.opened else part

    def packet(self):
        """The next packet, or None when no complete one is there within a second."""
        at = size = 0
        try:
            while True:
                self.fill(at + 1)
                b = self.buffer[at]
                size |= (b & 0x7F) << 7 * at
                at += 1
                if b < 0x80:
                    break
            self.fill(at + size)
        except socket.timeout:
            return None
        buf = Buf(bytes(self.buffer[at:at + size]))
        del self.buffer[:at + size]
        if self.threshold >= 0 and buf.varint():
            buf = Buf(zlib.decompress(buf.rest()))
        return buf.varint(), buf


def ping(host, port, protocol=767, vhost=None):
    wire = Wire(host, port)
    wire.send(0, varint(protocol) + string(vhost or host) + struct.pack(">H", 25565) + varint(1))
    wire.send(0)
    end = time.time() + 15
    while time.time() < end:
        got = wire.packet()
        if got:
            wire.sock.close()
            return json.loads(got[1].string())
    raise Closed("no answer to the ping")


# Protocols whose keep-alive ids this client knows: clientbound, serverbound.
KEEP_ALIVE = {5: (0x00, 0x00), 47: (0x00, 0x00), 335: (0x1F, 0x0C), 338: (0x1F, 0x0B), 340: (0x1F, 0x0B), 767: (0x26, 0x18),
              769: (0x27, 0x1A), 777: (0x2D, 0x1C), 778: (0x2E, 0x1C), 779: (0x2E, 0x1C)}


class Player:
    """One login; state is login, config, play or closed, and reason tells how it ended."""

    def __init__(self, name, protocol, host, port, vhost=None):
        self.name = self.given = name
        self.protocol, self.online = int(protocol), vhost is not None
        self.state, self.reason, self.last, self.id = "login", "", "", None
        self.announced, self.keys = -1, None
        self.wire = Wire(host, port)
        self.send = self.wire.send
        own, p = offline_id(name).bytes, self.protocol
        self.send(0, varint(p) + string(vhost or "localhost") + struct.pack(">H", 25565) + varint(2))
        if p < 759:
            tail = b""
        elif p < 761:
            tail = b"\0" if p == 759 else b"\0\1" + own
        else:
            tail = b"\1" + own if p < 764 else own
        self.send(0, string(name) + tail)

    def stay(self, secs):
        """Handles packets for some seconds; tells whether the player is still connected."""
        end = time.time() + secs
        try:
            while time.time() < end and self.state != "closed":
                got = self.wire.packet()
                if got:
                    getattr(self, "on_" + self.state)(*got)
        except (Closed, OSError, struct.error, zlib.error) as err:
            self.reason = f"in the {self.state} phase: {str(err) or self.last or 'the connection was closed without a reason'}"
            self.state = "closed"
            self.wire.sock.close()
        return self.state != "closed"

    def claim(self, server_id):
        if not self.online:
            raise Closed("the server asks for an account")
        req = urllib.request.Request(ACCOUNTS + "/sessionserver/session/minecraft/join", method="POST",
                                     data=json.dumps({"serverId": server_id, "name": self.name}).encode())
        urllib.request.urlopen(req, timeout=10).read()

    def on_login(self, pid, buf):
        if pid == 0:
            raise Closed(plain(json.loads(buf.string())))
        if pid == 1:
            self.exchange(buf) if self.protocol >= 778 else self.share(buf)
        elif pid == 2:
            self.admitted(buf)
        elif pid == 3:
            self.announced = buf.varint()
            if self.protocol < 778:
                self.wire.threshold = self.announced
        elif pid == 4:
            self.send(2, varint(buf.varint()) + b"\0")
        elif pid == 6:
            options = buf.byte()
            self.send(5)
            if options & 1:
                self.wire.encrypt(*self.keys)
            if options & 2:
                self.wire.threshold = self.announced

    def share(self, buf):
        """The key exchange up to 26.3."""
        short = self.protocol < 47
        server_id = buf.string()
        key, token = (buf.take(buf.unpack("H") if short else buf.varint()) for _ in range(2))
        secret = os.urandom(16)
        digest = hashlib.sha1(server_id.encode() + secret + key).digest()
        self.claim(format(int.from_bytes(digest, "big", signed=True), "x"))
        parts = [rsa(key, secret), rsa(key, token)]
        self.send(1, b"".join((struct.pack(">H", len(p)) if short else varint(len(p))) + p for p in parts))
        self.wire.encrypt(Cfb8(secret, secret, False), Cfb8(secret, secret, True))

    def exchange(self, buf):
        """The key exchange from 26.4 on."""
        salt, server_id, key, online = buf.take(8), buf.string(), buf.take(buf.varint()), buf.byte()
        own = os.urandom(32)
        public = X25519_DER + x25519(own)
        root = hmac.digest(salt + SALTS, x25519(own, key[len(X25519_DER):]), "sha256")
        parties = f"a={server_id};b={self.name}"

        def derive(purpose, size, tail=""):
            return hmac.digest(root, f"{purpose};{parties}{tail}".encode() + b"\1", "sha256")[:size]

        version = f";protocol={self.protocol}"
        signed = [struct.pack(">i", self.protocol), salt, b"\1" if online else b"\2", server_id.encode(), key, self.name.encode(), public]
        signature = hmac.digest(derive("verify", 32), b"+".join(signed), "sha256")
        if online:
            proof = hmac.digest(derive("authenticate", 32), key + b"+" + public, "sha256")
            self.claim(base64.b32hexencode(proof[:25]).decode())
        self.send(1, varint(len(public)) + public + signature)
        ivs = java_random(java_hash(signature), 32)
        self.keys = Cfb8(derive("a_to_b", 16, version), ivs[:16], False), Cfb8(derive("b_to_a", 16, version), ivs[16:], True)

    def admitted(self, buf):
        p = self.protocol
        self.id = str(uuid.UUID(bytes=buf.take(16)) if p >= 735 else uuid.UUID(buf.string()))
        self.given = buf.string()
        if p < 764:
            self.state = "play"
            return
        self.send(3)
        if p >= 778 and buf.data[-1] & 2:
            self.wire.threshold = self.announced
        self.state = "config"
        particles = varint(0) if p >= 768 else b""
        self.send(0, string("zh_cn") + b"\2" + varint(0) + b"\1\x7f" + varint(1) + b"\0\1" + particles)

    def on_config(self, pid, buf):
        p = self.protocol
        first = 2 if p >= 766 else 1
        if pid == first:
            raise Closed(buf.text())
        if pid == first + 1:
            self.send(pid)
            self.state = "play"
        elif pid in (first + 2, first + 3):
            self.send(pid, buf.rest())
        elif p >= 766 and pid == 9:
            self.send(6, buf.take(16) + varint(0))
        elif p >= 766 and pid == (0x0F if p >= 777 else 0x0E):
            self.send(7, buf.rest())
        elif p >= 766 and pid == (0x14 if p >= 777 else 0x13):
            self.send(9)

    def on_play(self, pid, buf):
        asked, answered = KEEP_ALIVE.get(self.protocol, (None, None))
        if pid == asked:
            self.send(answered, buf.rest())
        elif len(buf.data) < 2000:
            self.last = buf.text()


# Checks with the client

def tidy(text):
    text = re.sub("release candidate", "rc", re.sub("pre-?release", "pre", text.lower()))
    return re.sub(r"[^a-z0-9.]", "", text)


def patiently(secs, attempt):
    """Repeats the attempt until it returns no complaint."""
    start = time.time()
    while True:
        try:
            complaint = attempt()
        except (Closed, OSError, ValueError) as err:
            complaint = f"{type(err).__name__} {err}"
        if not complaint:
            return print(f"after {time.time() - start:.0f}s")
        if time.time() - start > secs:
            sys.exit(complaint)
        time.sleep(2)


def answers(host, port, version):
    def attempt():
        found = ping(host, port)["version"]
        print(found)
        exact = r"(?<![\d.])" + re.escape(tidy(version)) + r"(?!\.?\d|rc|pre|snapshot)"
        return None if re.search(exact, tidy(found["name"])) else f"it calls itself {found}, expected {version}"

    patiently(30, attempt)


def protocol(host, port):
    print(ping(host, port)["version"]["protocol"])


def listed(name, *protocols):
    """The list entry behind the server's own name is online for clients of these protocols."""
    def attempt():
        for wanted in protocols:
            asked = 767 if wanted == "any" else int(wanted)
            answer = ping(os.environ["LAB_HOST"], 25565, asked, f"{name}.play.test")
            text, shown = plain(answer["description"]), answer["version"]
            if not re.search(r"(?<!不)在线|\bonline", text, re.I):
                return f"a client of protocol {wanted} sees {text!r}"
            if wanted != "any" and shown["protocol"] != asked:
                return f"a client of protocol {wanted} is told {shown}"
            print(wanted, shown, text)
        return None

    patiently(60, attempt)


def guests():
    path = os.path.join(os.environ["HUNT_ROOT"], "guests.json")
    if not os.path.exists(path):
        return path, {}
    with open(path) as f:
        return path, json.load(f)


def visit(name, player, number, port):
    """Without a port the player comes through the proxy, by the name of the server."""
    time.sleep(5)  # the proxy and Bukkit refuse a second login from one address within four seconds
    if port:
        return Player(player, number, "127.0.0.1", port)
    return Player(player, number, os.environ["LAB_HOST"], 25565, f"{name}.play.test")


def online(name):
    code, answer = call("GET", base(name) + "/access/players")
    return answer.get("players") or [] if code == 200 else [problem(answer)]


def arrive(name, guest):
    """Waits until the panel lists the player, within the 30 seconds that an idle connection lasts."""
    end, names = time.time() + 26, []
    while time.time() < end:
        if not guest.stay(1.5):
            sys.exit(f"{guest.name} was turned away {guest.reason}")
        if guest.state == "play":
            names = online(name)
            if guest.given in names:
                return
    sys.exit(f"{guest.name} is in the {guest.state} phase, and the panel lists {names}")


def enter(name, player, number, port=None):
    guest = visit(name, player, number, port)
    arrive(name, guest)
    if not guest.stay(2):
        sys.exit(f"{player} was thrown out {guest.reason}")
    print(f"{guest.given} {guest.id} is in the game")
    path, known = guests()
    known[f"{name}/{player}"] = [guest.given, guest.id]
    with open(path, "w") as f:
        json.dump(known, f)


def refused(name, player, number, port, want):
    guest = visit(name, player, number, port)
    if guest.stay(12):
        sys.exit(f"{player} got in ({guest.state} phase)")
    print(guest.reason)
    if not re.search(want, guest.reason, re.I):
        sys.exit(f"expected a reason that matches {want!r}")


def chat_key(name, player, want, port=None):
    """A 1.21.4 player sends a chat key signed for another id, like that of an online account; want is kept or closed."""
    guest = visit(name, player, 769, port)
    arrive(name, guest)
    pair = subprocess.run(["openssl", "genrsa", "2048"], check=True, capture_output=True).stdout
    key = subprocess.run(["openssl", "rsa", "-pubout", "-outform", "DER"], input=pair, check=True, capture_output=True).stdout
    until = struct.pack(">q", int(time.time() + 86400) * 1000)
    guest.send(8, uuid.uuid4().bytes + until + varint(len(key)) + key + varint(512) + bytes(512))
    kept = guest.stay(6)
    print("still in the game" if kept else guest.reason)
    if kept != (want == "kept"):
        sys.exit(f"expected the connection to be {want}")


def bungeecord(name):
    """Makes the server trust the identity in the handshake, as the documentation asks of its owner."""
    text = read(name, "spigot.yml").decode()
    if text.count("bungeecord: false") != 1:
        sys.exit(f"spigot.yml holds {text[:2000]}")
    data = text.replace("bungeecord: false", "bungeecord: true").encode()
    must("PUT", f"{base(name)}/file?path=spigot.yml",
         {"content": base64.b64encode(data).decode(), "content_sha256": hashlib.sha256(data).hexdigest()}, patience=90)
    print("saved")


def identity(name, player):
    """The game knows the player by the id the panel promises: the proxy's, or the one derived from the name."""
    given, forwarded = guests()[1][f"{name}/{player}"]
    now = status(name)
    forwarding = "legacy" if now.get("legacyForwarding") else now["software"]["forwarding"]
    derived = str(offline_id(given))
    if forwarding != "none" and forwarded == derived:
        sys.exit("the proxy handed out an offline id")
    want = derived if forwarding == "none" else forwarded
    found = [row["uuid"] for row in json.loads(read(name, "usercache.json")) if row["name"] == given]
    print(f"forwarding {forwarding}, {given}: {found}, expected {want}")
    # The newest entry comes first; an id from before a change of the forwarding stays behind it.
    if found[:1] == [want]:
        return
    # Vanilla 1.8 writes usercache.json only when a command looks a name up.
    saved = [e["name"] for e in must("GET", f"{base(name)}/files?path=world/playerdata", patience=90)["entries"]]
    print(f"playerdata: {saved}")
    if found or f"{want}.dat" not in saved:
        sys.exit(1)


# Whitelist and bans

def change(name, kind, action, player, by, want):
    """by is a source, "joined", or for removals "listed"; want is what the answer says about its effect."""
    url = f"{base(name)}/access/{kind}"
    body = {"action": action, "player": player}
    if by == "listed":
        rows = must("GET", url, patience=60)["players"]
        body = {"action": action, "uuid": next((r["uuid"] for r in rows if r["name"] == player), None) or sys.exit(f"the list has {rows}")}
    elif by == "joined":
        body["joined"] = True
    else:
        body["source"] = by
    answer = must("POST", url, body)
    print(answer)
    derived = str(offline_id(answer["player"]["name"]))
    if not answer["changed"] or answer["applied"] != want or answer["player"]["uuid"] != derived:
        sys.exit(f"expected a change that applies {want} to {derived}")
    now = [r["uuid"] for r in must("GET", url, patience=60)["players"]]
    if (derived in now) != (action in ("add", "ban")):
        sys.exit(f"the list has {now}")


def ban_needs_stop(name, player):
    code, answer = call("POST", base(name) + "/access/ban", {"action": "ban", "player": player, "source": "lab"})
    if code != 409 or "ban_needs_stop" not in problem(answer):
        sys.exit(f"HTTP {code} {problem(answer)}")


def ban_in_game(name, player, number, port):
    guest = visit(name, player, number, port)
    arrive(name, guest)
    playing = threading.Thread(target=guest.stay, args=(12,), daemon=True)
    playing.start()
    change(name, "ban", "ban", player, "joined", "live")
    playing.join()
    if guest.state != "closed":
        sys.exit(f"{player} is still in the game")
    print(guest.reason)
    if not re.search("banned", guest.reason, re.I):
        sys.exit("the reason does not say so")


# LuckPerms

def exported(name, player):
    """The player's entries by LuckPerms' own export, apart from the group everyone is in."""
    file = f"lab{int(time.time() * 1000)}"
    typed(name, f"lp export {file}")
    folder = "plugins/LuckPerms" if status(name)["software"]["type"] == "paper" else "mods/luckperms"
    end = time.time() + 60
    while True:
        code, answer = call("GET", f"{base(name)}/file?path={folder}/{file}.json.gz")
        try:
            if code == 200:
                users = json.loads(gzip.decompress(base64.b64decode(answer["content"])))["users"]
                break
        except (EOFError, OSError, ValueError, zlib.error):
            pass
        if time.time() > end:
            sys.exit(f"no export: HTTP {code} {problem(answer)[:300]}")
        time.sleep(2)
    nodes = next((u.get("nodes") or [] for u in users.values() if (u.get("username") or "").lower() == player.lower()), [])
    return sorted(json.dumps(n, sort_keys=True) for n in nodes if n["key"] != "group.default")


def shown(name, player):
    """The player's groups and permissions as the page gets them."""
    answer = must("GET", f"{base(name)}/access/luckperms/{player}", patience=30)
    rows = [(p["node"], p.get("value"), p.get("world") or "", bool(p.get("temporary"))) for p in answer.get("permissions") or []]
    return sorted(g for g in answer.get("groups") or [] if g != "default"), sorted(rows)


def entries(name, player):
    print("\n".join(exported(name, player)))


def grant(name, player):
    typed(name, "lp creategroup staff", "lp creategroup vip", f"lp user {player} parent add staff",
          f"lp user {player} permission set lab.yes true", f"lp user {player} permission set lab.no false",
          f"lp user {player} permission set lab.place true world=world_nether",
          f"lp user {player} permission settemp lab.short true 2h")
    held = exported(name, player)
    print("\n".join(held))
    if len(held) != 5:
        sys.exit("LuckPerms did not take the five entries")


def visible(name, player, unknown=""):
    yes, no = (None, None) if unknown else (True, False)
    want = ["staff"], [("lab.no", no, "", False), ("lab.place", yes, "world_nether", False),
                       ("lab.short", yes, "", True), ("lab.yes", yes, "", False)]
    got = shown(name, player)
    if got != want:
        sys.exit(f"shown:    {got}\nexpected: {want}")


def undo(name, player, kind, action, target, value="", world="", refusable=""):
    """Makes one change the way the page does, takes it back with the offered undo and compares every entry."""
    before = exported(name, player), shown(name, player)
    url = f"{base(name)}/access/{kind}"
    body = {"action": action, "player": player, "group" if kind == "group" else "node": target}
    if value:
        body["value"] = value == "true"
    if world:
        body["world"] = world
    answer = must("POST", url, body)
    print(answer)
    during = exported(name, player)
    if answer["result"] != "changed" or during == before[0]:
        sys.exit(f"the change is reported as {answer['result']}, LuckPerms holds {during}")
    if not answer.get("undo"):
        return print("no undo is offered") if refusable else sys.exit("no undo is offered")
    body.pop("value", None)
    answer = must("POST", url, {**body, **answer["undo"]})
    print(answer)
    after = exported(name, player), shown(name, player)
    if after != before:
        sys.exit(f"before: {before}\nafter:  {after}")


commands = {f.__name__: f for f in (
    selftest, accounts, listen, policy, newest, unfinished, offers, build, make, switch, unconfirmed, up, running, down, stays_stopped, crashed_and_back, ended, folder, upload, upload_parts, latest_log, log_has, log_lacks, operators,
    backup, restore, run, typed, mark, marked, answers, protocol, listed, enter, refused, chat_key, bungeecord, identity, change, ban_needs_stop, ban_in_game,
    grant, visible, undo, entries)}
if __name__ == "__main__":
    commands[sys.argv[1]](*sys.argv[2:])
