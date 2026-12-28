#!/usr/bin/env python3
"""Helpers of worlds.sh: panel checks and a joining player on the runner, process handling on the host (Python 3.9)."""
import base64, ctypes, hashlib, http.client, http.cookiejar, http.server, json, os, re, signal, socket, ssl, struct, sys, threading, time
import urllib.error, urllib.parse, urllib.request, uuid, zlib

SESSION_PORT = 8099
RESTORE_MARKER = ".felis-restore-incomplete"


# Panel

def call(jar, method, url, body=None, timeout=240):
    """Reads the session without writing it back, so that threads and background jobs can share it."""
    cookies = http.cookiejar.MozillaCookieJar(os.path.join(os.environ["HUNT_ROOT"], "jars", jar + ".jar"))
    cookies.load(ignore_discard=True, ignore_expires=True)
    opener = urllib.request.build_opener(urllib.request.HTTPSHandler(context=ssl._create_unverified_context()),
                                         urllib.request.HTTPCookieProcessor(cookies))
    req = urllib.request.Request(os.environ["FELIS_BASE"] + url, method=method, data=None if body is None else json.dumps(body).encode())
    if body is not None:
        req.add_header("Content-Type", "application/json")
    try:
        with opener.open(req, timeout=timeout) as res:
            status, text = res.status, res.read().decode(errors="replace")
    except urllib.error.HTTPError as err:
        status, text = err.code, err.read().decode(errors="replace")
    except (OSError, http.client.HTTPException) as err:
        return 0, {"error": {"code": "unreachable", "message": str(err)}}
    try:
        return status, json.loads(text) if text.strip() else {}
    except ValueError:
        return status, {"error": {"code": "", "message": text[:300]}}


def problem(answer):
    err = answer.get("error")
    return (err.get("code", ""), err.get("message", "")) if isinstance(err, dict) else ("", "")


def must(jar, method, url, body=None):
    code, answer = call(jar, method, url, body)
    if not 200 <= code < 300:
        sys.exit(f"{method} {url} -> HTTP {code} {problem(answer)}")
    return answer


def base(server):
    return f"/api/v1/servers/{server}"


def log(*parts):
    print(time.strftime("%H:%M:%S"), *parts, flush=True)


def status(server):
    code, answer = call("main", "GET", base(server) + "/status")
    return answer if code == 200 else {}


def watch(server, secs, done, goal):
    end, last = time.time() + float(secs), None
    while True:
        now = status(server)
        stage = now.get("startup") or {}
        line = " ".join(f"{k}={now.get(k)}" for k in ("phase", "desiredState", "ready"))
        line += " " + " ".join(str(stage[k]) for k in ("stage", "container", "reason", "message") if stage.get(k))
        if line != last:
            log(line[:500])
            last = line
        if now and done(now):
            return now
        if time.time() > end:
            sys.exit(f"{server} is not {goal} after {secs}s\n{json.dumps(now)[:1800]}")
        time.sleep(2)


def is_running(now):
    return now.get("phase") == "Running" and now.get("ready") and now.get("desiredState") == "Running"


def running(server, secs="60"):
    watch(server, secs, is_running, "running")


def request_start(server, secs, give_up=lambda message: False):
    """Asks for a start until it is accepted; a cooldown or a world still in use is waited out."""
    end, last = time.time() + float(secs), None
    while True:
        code, answer = call("main", "POST", base(server) + "/wake")
        if code in (200, 202):
            return None
        kind, message = problem(answer)
        if (code, message) != last:
            log("start refused:", code, kind, message)
            last = (code, message)
        if give_up(message):
            return message
        if code in (400, 403, 404) or time.time() > end:
            sys.exit(f"{server} cannot be started")
        time.sleep(5)


def up(server, secs="420"):
    request_start(server, secs)
    running(server, secs)


def down(server, secs="240"):
    must("main", "POST", base(server) + "/stop")
    watch(server, secs, lambda now: now.get("phase") == "Stopped", "stopped")


def stays(server, phase, secs):
    end = time.time() + float(secs)
    while time.time() < end:
        now = status(server)
        if now and now.get("phase") != phase:
            sys.exit(f"{server} turned {now.get('phase')}: {json.dumps(now)[:1200]}")
        time.sleep(3)
    if not status(server):
        sys.exit("the status could not be read")
    log(server, "stayed", phase)


def unstartable(server, want, secs="240"):
    """Passes when the start is refused, or fails, with a reason that matches want."""
    def reason(now):
        found = re.search(want, json.dumps([now.get("startup"), now.get("lastCrash")]), re.I | re.S)
        return now.get("phase") == "Running" or found

    message = request_start(server, secs, lambda text: re.search(want, text, re.I))
    if message is None and watch(server, secs, reason, f"refusing the start with {want!r}").get("phase") == "Running":
        sys.exit(f"{server} started")


def refusal(jar, method, url, body, code, kind, want="."):
    end = time.time() + 90
    while True:
        got, answer = call(jar, method, url, None if body == "-" else json.loads(body))
        if got != 429 or time.time() > end:
            break
        time.sleep(4)
    print(f"{method} {url} -> HTTP {got} {problem(answer)}")
    if got != int(code) or problem(answer)[0] != kind or not re.search(want, problem(answer)[1]):
        sys.exit(f"expected HTTP {code} {kind} with a message that matches {want!r}")


def run(server, command, want="", secs="90"):
    end = time.time() + float(secs)
    while True:
        code, answer = call("main", "POST", base(server) + "/command", {"command": command})
        # The console input takes a command while RCON is still out of reach, but returns no output.
        unread = want and code == 200 and answer.get("transport") == "stdin" and command != "save-on"
        if code == 200 and (not unread or time.time() > end):
            break
        # A repeated save-on would report the state that the lost first one left behind.
        if code in (400, 403, 404) or (code == 502 and command == "save-on") or time.time() > end:
            sys.exit(f"{command}: HTTP {code} {problem(answer)}")
        time.sleep(3)
    print(f"{command} -> {answer.get('output')!r} over {answer.get('transport')}")
    if want and not re.search(want, answer.get("output") or "", re.I):
        sys.exit(f"expected an answer that matches {want!r}")


def end_process(server):
    """Has the game end itself, which may cut off its own answer."""
    print(call("main", "POST", base(server) + "/command", {"command": "execute run stop"}))


def seen(server, player, secs):
    end, last = time.time() + float(secs), None
    while time.time() < end:
        code, answer = call("main", "POST", base(server) + "/command", {"command": "list"})
        now = answer.get("output") if code == 200 else problem(answer)
        if now != last:
            log("list:", now)
            last = now
        if code == 200 and player in (now or ""):
            return
        time.sleep(2)
    sys.exit(f"{player} never appeared on {server}")


def auto_stopped(server, reason, secs="240"):
    now = watch(server, secs, lambda s: s.get("phase") == "Stopped", "stopped")
    got = (now.get("autoStop") or {}).get("reason")
    if got != reason:
        sys.exit(f"recorded reason {got!r}, expected {reason!r}")


def retiring(server, want):
    now = status(server)
    if not now or bool(now.get("retiring")) != (want == "true"):
        sys.exit(f"retiring is {now.get('retiring')}, protected {now.get('protected')}")


def owned(jar, server, want):
    row = next((s for s in must(jar, "GET", "/api/v1/me/servers")["servers"] if s["name"] == server), None)
    if row is None or row["owned"] != (want == "true"):
        sys.exit(f"{jar} sees {row}")


def usage(server, least, secs):
    now = watch(server, secs, lambda s: (s.get("disk") or {}).get("usedBytes", 0) >= int(least), f"measured at {least} bytes")
    print(now["disk"])


def seq(server):
    now = status(server)
    if not now:
        sys.exit("the status could not be read")
    print(max([e["seq"] for e in now.get("events") or []] or [0]))


def event(server, kind, reason, since, secs):
    def matching(now):
        return [e for e in now.get("events") or [] if e["seq"] > int(since) and e["type"] == kind and e.get("reason") == reason]

    print(matching(watch(server, secs, matching, f"showing the event {kind} {reason}")))


def quiet(server, since, kind):
    now = status(server)
    if not now:
        sys.exit("the status could not be read")
    found = [e for e in now.get("events") or [] if e["seq"] > int(since) and e["type"] == kind]
    if found:
        sys.exit(f"events of {server}: {found}")


def show(*servers):
    for server in servers:
        for url in (base(server) + "/status", base(server) + "/jobs", f"/api/v1/backups?server={server}"):
            print(url, json.dumps(call("main", "GET", url), indent=1, ensure_ascii=False))


# Files

def file_url(server, path):
    return base(server) + "/file?path=" + urllib.parse.quote(path)


def read(jar, url):
    end = time.time() + 90
    while True:
        code, answer = call(jar, "GET", url)
        if code == 200:
            return base64.b64decode(answer["content"]), answer["sha256"]
        if time.time() > end:
            sys.exit(f"GET {url} -> HTTP {code} {problem(answer)}")
        time.sleep(3)


def write(jar, url, data, expected=None):
    body = {"content": base64.b64encode(data).decode(), "content_sha256": hashlib.sha256(data).hexdigest()}
    if expected:
        body["expect_sha256"] = expected
    return call(jar, "PUT", url, body)


def write_in_turn(jar, url, data, expected=None):
    """Waits while another file operation holds the world."""
    end = time.time() + 90
    while True:
        code, answer = write(jar, url, data, expected)
        if code not in (0, 409, 429, 503) or problem(answer)[0] == "file_changed" or time.time() > end:
            return code, answer
        time.sleep(3)


def race(server, path, first, second, rounds="5"):
    url = file_url(server, path)
    code, answer = write_in_turn(first, url, b"round 0\n")
    if code != 200:
        sys.exit(f"first save: HTTP {code} {problem(answer)}")
    for turn in range(1, int(rounds) + 1):
        _, old = read(first, url)
        texts = {jar: f"round {turn} by {jar}\n".encode() * 200 for jar in (first, second)}
        gate, got = threading.Barrier(2), {}

        def save(jar):
            gate.wait()
            got[jar] = write(jar, url, texts[jar], old)

        threads = [threading.Thread(target=save, args=(jar,)) for jar in texts]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        print(turn, {jar: (code, problem(answer)) for jar, (code, answer) in got.items()})
        winners = [jar for jar in got if got[jar][0] == 200]
        if len(winners) != 1:
            sys.exit(f"{len(winners)} of two saves succeeded")
        loser = second if winners[0] == first else first
        code, answer = got[loser]
        if code != 409 or not all(problem(answer)):
            sys.exit("the other save got no clear refusal")
        if read(first, url)[0] != texts[winners[0]]:
            sys.exit("the file does not hold what the successful save sent")
        code, answer = write_in_turn(loser, url, texts[loser], old)
        if (code, problem(answer)[0]) != (409, "file_changed"):
            sys.exit(f"a late save over the new content: HTTP {code} {problem(answer)}")


def properties(server, *pairs):
    url, want = file_url(server, "server.properties"), dict(p.split("=", 1) for p in pairs)
    data, old = read("main", url)
    lines = [line for line in data.decode().splitlines() if line.split("=", 1)[0] not in want]
    code, answer = write_in_turn("main", url, ("\n".join(lines + list(pairs)) + "\n").encode(), old)
    if code != 200:
        sys.exit(f"HTTP {code} {problem(answer)}")


def has_properties(server, *pairs):
    lines = read("main", file_url(server, "server.properties"))[0].decode().splitlines()
    missing = [p for p in pairs if p not in lines]
    if missing:
        keys = {p.split("=", 1)[0] for p in pairs}
        sys.exit(f"missing {missing}; the file has {[line for line in lines if line.split('=', 1)[0] in keys]}")


# Backups

def archives(server):
    return must("main", "GET", f"/api/v1/backups?server={server}")["backups"]


def archive_count(server, want):
    found = archives(server)
    if len(found) != int(want):
        sys.exit(f"{len(found)} backups are listed, expected {want}: {found}")


def jobs(server):
    code, answer = call("main", "GET", base(server) + "/jobs")
    return answer.get("jobs") or [] if code == 200 else []


def job_key(job):
    return job["name"], job.get("started_at")


def finished(server, kind, known, secs):
    end, last = time.time() + float(secs), None
    while time.time() < end:
        new = [j for j in jobs(server) if j["kind"] == kind and job_key(j) not in known]
        if new and new[0] != last:
            last = new[0]
            log(json.dumps(last))
        if new and new[0]["state"] != "running":
            return new[0]
        time.sleep(3)
    sys.exit(f"no {kind} of {server} ended within {secs}s: {jobs(server)}")


def job(server, kind, state, want="", secs="240"):
    found = finished(server, kind, (), secs)
    if found["state"] != state or not re.search(want, found.get("message") or "", re.I):
        sys.exit(f"expected a {kind} that {state} with {want!r}")


def backup(server, secs="420"):
    """Prints the id of the new backup last."""
    old, known = {b["id"] for b in archives(server)}, {job_key(j) for j in jobs(server)}
    end = time.time() + 120
    while True:
        code, answer = call("main", "POST", base(server) + "/backup")
        log("backup request:", code, problem(answer))
        if code == 202:
            break
        if code != 409 or time.time() > end:
            sys.exit("the backup was refused")
        time.sleep(5)
    if finished(server, "backup", known, secs)["state"] != "succeeded":
        sys.exit("the backup failed")
    end = time.time() + 60
    while time.time() < end:
        new = [b for b in archives(server) if b["id"] not in old]
        if new:
            print(new[0])
            print(new[0]["id"])
            return
        time.sleep(3)
    sys.exit("the backup succeeded, but no new copy is listed")


def no_backup(server, want, secs="240"):
    """Passes when a backup is refused, or fails, with a reason that matches want and leaves no copy."""
    old, known = len(archives(server)), {job_key(j) for j in jobs(server)}
    code, answer = call("main", "POST", base(server) + "/backup")
    if code == 202:
        found = finished(server, "backup", known, secs)
        if found["state"] == "succeeded":
            sys.exit("the backup succeeded")
        message = found.get("message") or ""
    else:
        message = problem(answer)[1]
        print(f"HTTP {code} {message}")
    if not re.search(want, message, re.I):
        sys.exit(f"expected a reason that matches {want!r}")
    time.sleep(15)
    archive_count(server, old)


def restore(server, backup_id):
    print(must("main", "POST", base(server) + "/restore-backup", {"backup_id": backup_id, "safety_snapshot": False}))


def restore_latest(server, expected, secs="600"):
    """Restores without naming a backup; the platform then takes the copy it holds for current."""
    old, known = len(archives(server)), {job_key(j) for j in jobs(server)}
    answer = must("main", "POST", base(server) + "/restore-backup", {})
    print(answer)
    if finished(server, "restore", known, secs)["state"] != "succeeded":
        sys.exit("the repeated restore failed")
    if answer["backup_id"] != expected:
        sys.exit(f"the platform took {answer['backup_id']} for the current copy, expected {expected}")
    archive_count(server, old)


def restore_archive(server, backup_id, secs="600"):
    known = {job_key(j) for j in jobs(server)}
    restore(server, backup_id)
    if finished(server, "restore", known, secs)["state"] != "succeeded":
        sys.exit("the restore failed")


def removed(server, secs):
    """Waits until the server is gone and prints the id of its newest archive last."""
    end = time.time() + float(secs)
    while call("main", "GET", base(server) + "/status")[0] != 404:
        if time.time() > end:
            sys.exit(f"{server} is still there after {secs}s: {status(server)}")
        time.sleep(5)
    found = archives(server)
    if not found:
        sys.exit("the server is gone and left no archive")
    print(found[0])
    print(found[0]["id"])


def unlisted(jar, server):
    found = must(jar, "GET", f"/api/v1/backups?server={server}")["backups"]
    if found:
        sys.exit(f"{jar} sees {found}")


def schedule(server, command, secs="420"):
    url = base(server) + "/schedules"
    made = must("main", "POST", url, {"label": "lab", "steps": [{"type": "command", "command": command}],
                                      "every_minutes": 0, "minute_of_day": 0, "weekdays": 127, "timezone": "UTC"})
    must("main", "POST", f"{url}/{made['id']}/run")
    end, last = time.time() + float(secs), None
    while time.time() < end:
        row = next(s for s in must("main", "GET", url)["schedules"] if s["id"] == made["id"])
        now = {k: row.get(k) for k in ("run_state", "last_result", "last_detail")}
        if now != last:
            log(now)
            last = now
        if now["last_result"] and not now["run_state"]:
            break
        time.sleep(2)
    must("main", "DELETE", f"{url}/{made['id']}")
    if last["last_result"] != "ok":
        sys.exit("the task did not end well")


# Joining player

def entry(server, session_url):
    url = "/api/v1/settings/auth-sources"
    must("main", "PUT", url, {"mojang": {"enabled": False, "position": 0}, "revision": must("main", "GET", url)["revision"],
                              "sources": [{"tag": "lab", "prefix": "LB", "url": session_url, "enabled": True}]})
    url = "/api/v1/settings/entry-policy"
    must("main", "PUT", url, {"useLobby": False, "mode": "domain", "defaultServer": server, "requireAccountLink": False,
                              "offlineAction": "wake", "waitingSpace": "login", "fallbackServer": "",
                              "revision": must("main", "GET", url)["revision"]})


SESSIONS = {}


class Sessions(http.server.BaseHTTPRequestHandler):
    """Answers hasJoined like a Yggdrasil session server."""

    def do_GET(self):
        url = urllib.parse.urlparse(self.path)
        query = dict(urllib.parse.parse_qsl(url.query))
        name = SESSIONS.get(query.get("serverId")) if url.path.endswith("/hasJoined") else None
        known = name is not None and name.lower() == query.get("username", "").lower()
        data = json.dumps({"id": hashlib.md5(name.lower().encode()).hexdigest(), "name": name, "properties": []}).encode() if known else b""
        self.send_response(200 if known else 204)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, fmt, *args):
        log("session server:", args[1] if len(args) > 1 else fmt)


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


class Buf:
    def __init__(self, data):
        self.data, self.at = data, 0

    def take(self, n):
        if n < 0 or self.at + n > len(self.data):
            raise EOFError("short packet")
        self.at += n
        return self.data[self.at - n:self.at]

    def byte(self):
        return self.take(1)[0]

    def varint(self):
        n = shift = 0
        while True:
            b = self.byte()
            n |= (b & 0x7F) << shift
            if not b & 0x80:
                return n
            shift += 7

    def string(self):
        return self.take(self.varint()).decode(errors="replace")

    def unpack(self, fmt):
        return struct.unpack(">" + fmt, self.take(struct.calcsize(">" + fmt)))[0]


def nbt(buf, kind):
    if 1 <= kind <= 6:
        return buf.unpack(" bhiqfd"[kind])
    if kind == 7:
        return list(buf.take(buf.unpack("i")))
    if kind == 8:
        return buf.take(buf.unpack("H")).decode(errors="replace")
    if kind == 9:
        inner, count = buf.byte(), buf.unpack("i")
        return [nbt(buf, inner) for _ in range(count)]
    if kind == 10:
        out = {}
        while True:
            inner = buf.byte()
            if inner == 0:
                return out
            key = buf.take(buf.unpack("H")).decode(errors="replace")
            out[key] = nbt(buf, inner)
    if kind in (11, 12):
        return [buf.unpack("i" if kind == 11 else "q") for _ in range(buf.unpack("i"))]
    raise ValueError(f"nbt tag {kind}")


def plain(part):
    if isinstance(part, list):
        return "".join(plain(p) for p in part)
    if not isinstance(part, dict):
        return str(part)
    text = str(part.get("text", part.get("", "")))
    if "translate" in part:
        text += f"{part['translate']}({', '.join(plain(p) for p in part.get('with', []))})"
    return text + plain(part.get("extra", []))


def der(data, at):
    """Returns the start and the end of the DER value at a position."""
    size, at = data[at + 1], at + 2
    if size & 0x80:
        octets = size & 0x7F
        size, at = int.from_bytes(data[at:at + octets], "big"), at + octets
    return at, at + size


def rsa_encrypt(key, message):
    """PKCS #1 v1.5 encryption with a SubjectPublicKeyInfo key."""
    at, _ = der(key, 0)
    _, at = der(key, at)
    at, _ = der(key, at)
    at, _ = der(key, at + 1)
    start, stop = der(key, at)
    modulus = int.from_bytes(key[start:stop], "big")
    start, stop = der(key, stop)
    exponent = int.from_bytes(key[start:stop], "big")
    size = (modulus.bit_length() + 7) // 8
    padding = bytes(b % 255 + 1 for b in os.urandom(size - 3 - len(message)))
    return pow(int.from_bytes(b"\0\2" + padding + b"\0" + message, "big"), exponent, modulus).to_bytes(size, "big")


class Cfb8:
    """AES-128-CFB8 of the system's OpenSSL with the key as the start value."""

    def __init__(self, key, encrypt):
        self.lib = ctypes.CDLL("libcrypto.so.3")
        self.lib.EVP_CIPHER_CTX_new.restype = ctypes.c_void_p
        self.lib.EVP_aes_128_cfb8.restype = ctypes.c_void_p
        self.lib.EVP_CipherInit_ex.argtypes = [ctypes.c_void_p] * 3 + [ctypes.c_char_p, ctypes.c_char_p, ctypes.c_int]
        self.lib.EVP_CipherUpdate.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.POINTER(ctypes.c_int), ctypes.c_char_p, ctypes.c_int]
        self.ctx = self.lib.EVP_CIPHER_CTX_new()
        if self.lib.EVP_CipherInit_ex(self.ctx, self.lib.EVP_aes_128_cfb8(), None, key, key, int(encrypt)) != 1:
            raise RuntimeError("no AES")

    def update(self, data):
        out, size = ctypes.create_string_buffer(len(data) + 32), ctypes.c_int(0)
        if self.lib.EVP_CipherUpdate(self.ctx, out, ctypes.byref(size), data, len(data)) != 1:
            raise RuntimeError("AES failed")
        return out.raw[:size.value]


class Closed(Exception):
    pass


class Player:
    """A Minecraft 1.21.1 client that signs in, follows transfers and keeps the connection alive."""
    PROTOCOL = 767

    def __init__(self, host, name, port=25565):
        self.host, self.port, self.name = host, port, name
        self.sock = socket.create_connection((host, port), timeout=40)
        self.state, self.threshold, self.worlds = "login", -1, 0
        self.enc = self.dec = None

    def send(self, packet, data=b""):
        body = varint(packet) + data
        if self.threshold >= 0:
            body = varint(0) + body if len(body) < self.threshold else varint(len(body)) + zlib.compress(body)
        frame = varint(len(body)) + body
        self.sock.sendall(self.enc.update(frame) if self.enc else frame)

    def read(self, n):
        out = b""
        while len(out) < n:
            part = self.sock.recv(n - len(out))
            if not part:
                raise Closed("the connection was closed")
            out += part
        return self.dec.update(out) if self.dec and out else out

    def packet(self):
        n = shift = 0
        while True:
            b = self.read(1)[0]
            n |= (b & 0x7F) << shift
            if not b & 0x80:
                break
            shift += 7
        buf = Buf(self.read(n))
        if self.threshold >= 0 and buf.varint():
            buf = Buf(zlib.decompress(buf.data[buf.at:]))
        return buf.varint(), buf

    def login(self):
        self.send(0, varint(self.PROTOCOL) + string(self.host) + struct.pack(">H", self.port) + varint(2))
        self.send(0, string(self.name) + uuid.uuid3(uuid.NAMESPACE_DNS, self.name).bytes)

    def settings(self):
        self.send(0, string("en_us") + bytes([4]) + varint(0) + b"\x01\x7f" + varint(1) + b"\x00\x01")

    def encrypt(self, buf):
        server_id, key, token = buf.string(), buf.take(buf.varint()), buf.take(buf.varint())
        secret = os.urandom(16)
        digest = hashlib.sha1(server_id.encode() + secret + key).digest()
        SESSIONS[format(int.from_bytes(digest, "big", signed=True), "x")] = self.name
        secret_part, token_part = rsa_encrypt(key, secret), rsa_encrypt(key, token)
        self.send(1, varint(len(secret_part)) + secret_part + varint(len(token_part)) + token_part)
        self.enc, self.dec = Cfb8(secret, True), Cfb8(secret, False)

    def on_login(self, packet, buf):
        if packet == 0:
            raise Closed("refused: " + plain(json.loads(buf.string())))
        if packet == 1:
            self.encrypt(buf)
        elif packet == 2:
            log("signed in as", uuid.UUID(bytes=buf.take(16)), buf.string())
            self.send(3)
            self.state = "config"
            self.settings()
        elif packet == 3:
            self.threshold = buf.varint()
        elif packet == 4:
            self.send(2, varint(buf.varint()) + b"\x00")

    def on_config(self, packet, buf):
        if packet == 2:
            raise Closed("disconnected: " + plain(nbt(buf, buf.byte())))
        if packet == 3:
            self.send(3)
            self.state = "play"
        elif packet == 4:
            self.send(4, buf.take(8))
        elif packet == 5:
            self.send(5, buf.take(4))
        elif packet == 9:
            self.send(6, buf.take(16) + varint(0))
        elif packet == 14:
            self.send(7, varint(0))

    def on_play(self, packet, buf):
        if packet == 0x1D:
            raise Closed("disconnected: " + plain(nbt(buf, buf.byte())))
        if packet == 0x26:
            self.send(0x18, buf.take(8))
        elif packet == 0x2B:
            self.worlds += 1
            log("entered world", self.worlds)
        elif packet == 0x35:
            self.send(0x27, buf.take(4))
        elif packet == 0x0C:
            self.send(0x08, struct.pack(">f", 20.0))
        elif packet == 0x3C:
            self.send(0x09, varint(0))
        elif packet == 0x40:
            buf.take(33)
            self.send(0x00, varint(buf.varint()))
        elif packet == 0x69:
            self.send(0x0C)
            self.state = "config"
            self.settings()
        elif packet in (0x1E, 0x4C, 0x6C):
            log("message:", plain(nbt(buf, buf.byte())))

    def ready(self):
        self.sock.settimeout(1)
        try:
            if not self.sock.recv(1, socket.MSG_PEEK):
                raise Closed("the connection was closed")
            return True
        except socket.timeout:
            return False
        finally:
            self.sock.settimeout(40)

    def stay(self, seconds):
        end = time.time() + seconds
        while time.time() < end:
            if not self.ready():
                continue
            packet, buf = self.packet()
            handler = {"login": self.on_login, "config": self.on_config, "play": self.on_play}[self.state]
            try:
                handler(packet, buf)
            except (EOFError, ValueError, struct.error) as err:
                log(f"packet {packet:#x} in {self.state} is unreadable: {err}")


def join(host, name, seconds):
    server = http.server.ThreadingHTTPServer(("", SESSION_PORT), Sessions)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    player = Player(host, name)
    try:
        player.login()
        player.stay(float(seconds))
    except (Closed, OSError) as err:
        sys.exit(f"{time.strftime('%H:%M:%S')} {name} is out in state {player.state}: {err}")


# On the host

def find_java(server):
    for pid in filter(str.isdigit, os.listdir("/proc")):
        try:
            with open(f"/proc/{pid}/comm") as comm, open(f"/proc/{pid}/mountinfo") as mounts:
                if comm.read().strip() == "java" and f"world-{server}-0" in mounts.read():
                    return int(pid)
        except OSError:
            pass
    sys.exit(f"{server} has no java process")


def java(server):
    print(find_java(server))


def freeze(server):
    pid = find_java(server)
    os.kill(pid, signal.SIGSTOP)
    print(pid)


def slow_save(server, secs):
    """Stops the game for some seconds when the next flushing save reaches its RCON port."""
    pid = str(find_java(server))
    os.execvp("nsenter", ["nsenter", "-t", pid, "-n", "python3", os.path.abspath(__file__), "hold-save", pid, secs])


def hold_save(pid, secs):
    wire = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
    wire.settimeout(120)
    log("listening")
    end = time.time() + 180
    while b"save-all flush" not in wire.recv(65535):
        if time.time() > end:
            sys.exit("no flushing save came")
    os.kill(int(pid), signal.SIGSTOP)
    log("stopped the game in its save")
    time.sleep(float(secs))
    os.kill(int(pid), signal.SIGCONT)
    log(f"resumed after {secs}s")


def world_job(verb):
    for pid in filter(str.isdigit, os.listdir("/proc")):
        try:
            with open(f"/proc/{pid}/cmdline", "rb") as f:
                argv = f.read().split(b"\0")
        except OSError:
            continue
        if len(argv) > 1 and b"felis" in argv[0] and argv[1] == verb.encode():
            return int(pid)
    return None


def catch(verb, secs, volume=""):
    """Stops the platform's world job in the middle of its work and prints its process id last."""
    end, pid = time.time() + float(secs), None
    log("watching")
    while not pid:
        if time.time() > end:
            sys.exit(f"no {verb} ran")
        pid = world_job(verb)
        time.sleep(0.005)
    marker = os.path.join(volume, RESTORE_MARKER)
    if volume:
        while not os.path.exists(marker):
            if time.time() > end or not os.path.exists(f"/proc/{pid}"):
                sys.exit(f"{verb} ended before it wrote to the world")
            time.sleep(0.005)
        time.sleep(0.3)
    os.kill(pid, signal.SIGSTOP)
    if volume and not os.path.exists(marker):
        os.kill(pid, signal.SIGCONT)
        sys.exit(f"{verb} was faster than the test")
    print(pid)


commands = {f.__name__.replace("_", "-"): f for f in (
    running, up, down, stays, unstartable, refusal, run, end_process, seen, auto_stopped, retiring, owned, usage, seq, event, quiet, show,
    race, properties, has_properties, archive_count, job, backup, no_backup, restore, restore_latest, restore_archive, removed, unlisted,
    schedule, entry, join, java, freeze, slow_save, hold_save, catch)}
commands[sys.argv[1]](*sys.argv[2:])
