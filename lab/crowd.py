#!/usr/bin/env python3
"""crowd.py PHASE [ARGS]: many people working on one Felis installation at once; the phases share HUNT_ROOT/crowd.json."""
import base64
import collections
import datetime
import functools
import hashlib
import hmac
import http.client
import itertools
import json
import os
import random
import re
import socket
import ssl
import struct
import subprocess
import sys
import threading
import time
import traceback
import urllib.parse
import uuid
import zlib

HOST = os.environ["CROWD_IP"]
KEY = os.environ["CROWD_KEY"]
OUT = os.environ["CROWD_OUT"]
SEED = os.environ["CROWD_SEED"]
STATE = os.path.join(os.environ["HUNT_ROOT"], "crowd.json")
PORT = 30443
API = "/api/v1"
OWNER_PASSWORD = "Tr0ub4dor&Horse#2026"
SSH = ["ssh", "-i", KEY, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
       "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=6"]
TLS = ssl._create_unverified_context()

SERVERS = ("hub", "isle", "fern", "oak", "ash", "elm", "fir", "bay", "yew")
RUNNING = ("hub", "isle", "fern")
FILED = ("hub", "isle", "fern", "oak")
BACKED = ("hub", "isle", "oak", "ash")
POWERED = ("hub", "isle", "fern", "oak", "ash", "elm")
OPERATE, MANAGE, STAFF = 1, 2, 3
ACCESS = {
    "hub": {"mia": MANAGE, "max": MANAGE, "oli": OPERATE, "ona": OPERATE},
    "isle": {"una": MANAGE, "oli": OPERATE, "sam": OPERATE},
    "fern": {"uwe": MANAGE, "ona": OPERATE},
    "oak": {"sam": MANAGE, "mia": OPERATE, "uwe": OPERATE, "pia": OPERATE},
    "ash": {"max": MANAGE, "una": OPERATE},
    "bay": {"mia": MANAGE},
}
LEADS = {"hub": "mia", "isle": "una", "fern": "uwe", "oak": "sam", "ash": "max", "bay": "mia", "elm": "una"}
ADMINS = ("ada", "abe")
PLAYERS = ("mia", "max", "oli", "ona", "una", "uwe", "pia", "sam")
GUESTS = ("CrowdOne", "CrowdTwo", "CrowdThree", "CrowdFour")
GATES = {"hub": (210, 6), "isle": (290, 5), "fern": (370, 5)}
LOCKS = tuple("felis.lolicon.best/" + k for k in ("maintenance", "kill", "restart", "start-retry", "live-backup"))
ELSEWHERE = {"auth_source_unavailable", "auth_sources_unavailable", "software_metadata_unavailable", "download_failed"}
OPEN = {"platform_unavailable", "files_interrupted"}
# After a machine restart k3s sends single connections to the old pod address until the tracked connections expire.
STALE_ROUTE_SECS = 150
WAIT_HINT = re.compile(r"\b(retry|again|shortly|once|wait|minutes)\b", re.I)
NO_REASON = re.compile(r"(BackoffLimitExceeded|Job has reached the specified backoff limit)?")
RUN = "%x" % int(time.time() * 1000)
NUMBERS = itertools.count(1)
SIZES = {s: itertools.count(1025) for s in FILED}


def offline_uuid(name):
    digest = bytearray(hashlib.md5(b"OfflinePlayer:" + name.encode()).digest())
    digest[6] = digest[6] & 0x0F | 0x30
    digest[8] = digest[8] & 0x3F | 0x80
    return uuid.UUID(bytes=bytes(digest))


def sha(data):
    return hashlib.sha256(data).hexdigest()


def quote(path):
    return urllib.parse.quote(path, safe="")


def clock(at=None):
    return time.strftime("%H:%M:%S", time.localtime(at))


def totp(secret):
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    digest = hmac.new(key, struct.pack(">Q", int(time.time()) // 30), hashlib.sha1).digest()
    at = digest[-1] & 15
    return "%06d" % ((struct.unpack(">I", digest[at:at + 4])[0] & 0x7FFFFFFF) % 1000000)


# ---------------------------------------------------------------- requests

class Answer:
    def __init__(self, method, path, rid):
        self.method, self.path, self.rid = method, path, rid
        self.status, self.raw, self.data, self.wait = 0, b"", {}, None
        self.start = self.end = time.time()

    @property
    def ok(self):
        """True for an accepted request, False for a refused one, None when the outcome is open."""
        if 200 <= self.status < 300:
            return True
        if 400 <= self.status < 500 or (self.status == 503 and self.code and self.code not in OPEN):
            return False
        return None

    @property
    def secs(self):
        return self.end - self.start

    @property
    def problem(self):
        found = self.data.get("error") if isinstance(self.data, dict) else None
        return found if isinstance(found, dict) else {}

    @property
    def code(self):
        return self.problem.get("code", "")

    @property
    def message(self):
        return self.problem.get("message", "") or (self.raw[:200].decode(errors="replace") if self.ok is not True else "")

    def __str__(self):
        shown = re.sub(r"/exports/[^/?]+", "/exports/TICKET", self.path)
        return f"{clock(self.start)} {self.method} {shown} -> {self.status} {self.code} {self.message[:200]} ({self.secs:.1f}s, {self.rid})"


class Person:
    def __init__(self, name, role="user", uid="", cookies=None, token="", secret=""):
        self.name, self.role, self.uid = name, role, uid
        self.cookies, self.token, self.secret = dict(cookies or {}), token, secret
        self.may_lose = False

    def head(self):
        head = {"X-Request-Id": f"crowd-{RUN}-{next(NUMBERS)}", "Connection": "close"}
        if self.token:
            head["Authorization"] = "Bearer " + self.token
        elif self.cookies:
            head["Cookie"] = "; ".join(f"{k}={v}" for k, v in list(self.cookies.items()))
        return head

    def keep(self, lines):
        fresh = dict(self.cookies)
        for line in lines or ():
            name, _, value = line.split(";", 1)[0].partition("=")
            if value and "max-age=0" not in line.lower():
                fresh[name.strip()] = value.strip()
            else:
                fresh.pop(name.strip(), None)
        self.cookies = fresh

    def call(self, method, path, body=None, raw=None, head=None, timeout=60):
        send = self.head()
        send.update(head or {})
        if body is not None:
            raw = json.dumps(body).encode()
            send["Content-Type"] = "application/json"
        a = Answer(method, path, send["X-Request-Id"])
        conn = http.client.HTTPSConnection(HOST, PORT, timeout=timeout, context=TLS)
        try:
            conn.request(method, API + path, raw, send)
            res = conn.getresponse()
            data = res.read()
            a.status, a.raw, a.wait = res.status, data, res.getheader("Retry-After")
            self.keep(res.msg.get_all("Set-Cookie"))
            if "json" in (res.getheader("Content-Type") or "") and data.strip():
                a.data = json.loads(data)
        except (OSError, http.client.HTTPException, ValueError) as err:
            a.status, a.raw = 0, f"no usable answer: {type(err).__name__}: {err}".encode()
        finally:
            conn.close()
            a.end = time.time()
        return a

    def must(self, method, path, body=None, tries=1, codes=(), **kw):
        """Repeats the request while the answer carries one of the given codes, and gives up on any other refusal."""
        while True:
            a = self.call(method, path, body, **kw)
            if a.ok:
                return a.data
            tries -= 1
            if tries <= 0 or (a.code not in codes and a.status not in codes):
                sys.exit(f"{self.name}: {a}")
            time.sleep(5)

    def saved(self):
        return {"role": self.role, "uid": self.uid, "cookies": self.cookies, "secret": self.secret}


def patch_path(me, server):
    return ("/servers/" if me.role in ("owner", "admin") else "/me/servers/") + server


class Stream:
    """An open console; closed is the moment the server ended it."""

    def __init__(self, me, server):
        head = me.head()
        self.answer = a = Answer("GET", f"/servers/{server}/console", head["X-Request-Id"])
        self.closed, self.revoked, self.leaving, self.watcher, self.sock = None, False, False, None, None
        lines = [f"GET {API}{a.path} HTTP/1.1", f"Host: {HOST}:{PORT}", "Accept: text/event-stream"]
        lines += [f"{k}: {v}" for k, v in head.items()]
        data = b""
        try:
            self.sock = TLS.wrap_socket(socket.create_connection((HOST, PORT), timeout=30))
            self.sock.sendall(("\r\n".join(lines) + "\r\n\r\n").encode())
            while b"\r\n\r\n" not in data:
                chunk = self.sock.recv(65536)
                if not chunk:
                    raise OSError("the connection ended before the answer")
                data += chunk
            top, _, rest = data.partition(b"\r\n\r\n")
            a.status = int(top.split(b" ", 2)[1])
            if a.status != 200:
                while chunk := self.sock.recv(65536):
                    rest += chunk
                found = re.search(rb"\{.*\}", rest, re.S)
                a.data = json.loads(found.group()) if found else {}
        except (OSError, ValueError, IndexError) as err:
            a.status, a.raw = 0, f"no usable answer: {type(err).__name__}: {err}".encode()
        a.end = time.time()
        if a.status == 200:
            self.sock.settimeout(1)
            self.watcher = threading.Thread(target=self.watch, daemon=True)
            self.watcher.start()
        elif self.sock:
            self.sock.close()

    def watch(self):
        tail = b""
        while not self.leaving:
            try:
                chunk = self.sock.recv(65536)
            except TimeoutError:
                continue
            except OSError:
                break
            if not chunk:
                break
            tail = (tail + chunk)[-4096:]
            self.revoked = self.revoked or b"event: revoked" in tail
        if not self.leaving:
            self.closed = time.time()

    def leave(self):
        self.leaving = True
        if self.watcher:
            self.watcher.join(5)
            self.sock.close()


def ssh(command, timeout=60):
    try:
        done = subprocess.run(SSH + ["root@" + HOST, command], capture_output=True, text=True, timeout=timeout, stdin=subprocess.DEVNULL)
    except subprocess.TimeoutExpired:
        return None
    return done.stdout if done.returncode == 0 else None


# ---------------------------------------------------------------- Minecraft

def varint(n):
    n, out = n & 0xFFFFFFFF, b""
    while True:
        byte, n = n & 0x7F, n >> 7
        out += bytes([byte | (0x80 if n else 0)])
        if not n:
            return out


def text(s):
    return varint(len(s.encode())) + s.encode()


class Bytes:
    def __init__(self, data=b"", fill=None):
        self.data, self.fill = data, fill

    def take(self, n):
        while len(self.data) < n:
            more = self.fill(65536) if self.fill else b""
            if not more:
                raise EOFError("the connection ended")
            self.data += more
        out, self.data = self.data[:n], self.data[n:]
        return out

    def varint(self):
        value = shift = 0
        while True:
            byte = self.take(1)[0]
            value |= (byte & 0x7F) << shift
            shift += 7
            if byte < 0x80:
                return value

    def text(self):
        return self.take(self.varint()).decode(errors="replace")


class Game:
    """Packets of the Minecraft protocol over a pair of read and write functions."""

    def __init__(self, read, write):
        self.wire, self.write, self.packed = Bytes(fill=read), write, False

    def send(self, pid, body=b""):
        data = varint(pid) + body
        if self.packed:
            data = varint(0) + data
        self.write(varint(len(data)) + data)

    def packet(self):
        frame = Bytes(self.wire.take(self.wire.varint()))
        if self.packed:
            size = frame.varint()
            if size:
                frame = Bytes(zlib.decompress(frame.data))
        return frame.varint(), frame

    def hello(self, protocol, vhost, port, then):
        self.send(0, varint(protocol) + text(vhost) + struct.pack(">H", port) + varint(then))

    def listing(self, vhost, port, protocol):
        self.hello(protocol, vhost, port, 1)
        self.send(0)
        _, body = self.packet()
        return json.loads(body.text())

    def login(self, vhost, port, protocol, name, secret=b""):
        """Returns what the other side made of the login: encryption, joined or the reason of a refusal."""
        who = offline_uuid(name)
        self.hello(protocol, vhost, port, 2)
        self.send(0, text(name) + (who.bytes if protocol >= 764 else b""))
        while True:
            pid, body = self.packet()
            if pid == 0:
                return "refused: " + body.text()[:300]
            if pid == 1:
                return "encryption"
            if pid == 2:
                return "joined" if body.take(16) == who.bytes else "joined under another identity"
            if pid == 3:
                self.packed = True
            if pid == 4:
                number, channel = body.varint(), body.text()
                if channel != "velocity:player_info":
                    self.send(2, varint(number) + b"\x00")
                    continue
                data = varint(1) + text("127.0.0.1") + who.bytes + text(name) + varint(0)
                self.send(2, varint(number) + b"\x01" + hmac.new(secret, data, hashlib.sha256).digest() + data)


def at_proxy(use):
    with socket.create_connection((HOST, 25565), timeout=10) as s:
        s.settimeout(10)
        return use(Game(s.recv, s.sendall))


def at_pod(ip, use):
    """Reaches a game port through the node, because the cluster network is closed to everybody else."""
    tunnel = subprocess.Popen(SSH + ["-W", f"{ip}:25565", "root@" + HOST], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    guard = threading.Timer(30, tunnel.kill)
    guard.start()

    def write(data):
        tunnel.stdin.write(data)
        tunnel.stdin.flush()

    try:
        return use(Game(tunnel.stdout.read1, write))
    finally:
        guard.cancel()
        tunnel.kill()
        tunnel.wait()


# ---------------------------------------------------------------- the record of the storm

def explain(writes, value, seen_from, seen_to):
    """None when a reader may see value between the two moments, otherwise why it is wrong."""
    why = "nobody wrote this value"
    for w in writes:
        if w["value"] != value or w["start"] > seen_to:
            continue
        if w["ok"] is None:
            return None
        if w["ok"] is False:
            why = f"the write of {w['who']} was refused"
            continue
        newer = next((o for o in writes if o["ok"] and not o["soft"] and o["start"] > w["end"] and o["end"] < seen_from), None)
        if newer is None:
            return None
        why = f"{newer['who']} had replaced it by {newer['value']} at {clock(newer['end'])}"
    return why


def chain_faults(name, chain, final):
    """Compare-and-set edits of one text: no two accepted from the same version, and the last one is what is there."""
    edits, faults = chain["edits"], []
    taken = collections.Counter(e["base"] for e in edits if e["ok"])
    for base, count in taken.items():
        if count > 1:
            faults.append(f"{name}: {count} edits based on the same version were accepted: " + ", ".join(e["who"] for e in edits if e["ok"] and e["base"] == base))
    if final is None:
        return faults
    if taken[final]:
        faults.append(f"{name}: an edit accepted after the present version is missing")
    elif any(e["ok"] is False and e["result"] == final for e in edits):
        faults.append(f"{name}: holds a refused edit")
    elif final != chain["first"] and all(e["result"] != final for e in edits):
        faults.append(f"{name}: holds a version nobody wrote")
    return faults


class Storm:
    def __init__(self, saved=None):
        saved = saved or {}
        self.lock = threading.RLock()
        self.began = saved.get("began", time.time())
        self.end = saved.get("end", time.time())
        self.cells = collections.defaultdict(list, saved.get("cells", {}))
        self.chains = saved.get("chains", {})
        self.files = saved.get("files", {})
        self.findings = collections.defaultdict(list, saved.get("findings", {}))
        self.stats = collections.Counter(saved.get("stats", {}))
        self.expected = saved.get("expected", [])
        self.backups = saved.get("backups", [])
        self.dropped = saved.get("dropped", [])
        self.gone = saved.get("gone", [])
        self.peaks = saved.get("peaks", {})
        self.made = saved.get("made", [])
        self.troubles = saved.get("troubles", [])
        self.reads, self.uncertain, self.downs, self.taken = [], [], collections.defaultdict(list), collections.Counter()
        self.log, self.scale = None, 1.0

    def saved(self):
        return {k: getattr(self, k) for k in ("began", "end", "cells", "chains", "files", "findings", "stats", "expected", "backups", "dropped", "gone", "peaks",
                                              "made", "troubles")}

    def left(self):
        return self.end - time.time()

    def shaken(self, start, end=None, grace=10, part="platform"):
        """The trouble that touches the given time and part, which excuses a lost answer or a dead pod but never a wrong one."""
        end = end or time.time()
        for t in self.troubles:
            if part in t["parts"] and t["start"] - 2 <= end and start <= (t["end"] or time.time()) + grace:
                return t["what"]
        return None

    def deadline(self, since, secs):
        """The moment something must have happened, counted anew after each trouble."""
        with self.lock:
            felt = [t for t in self.troubles if "platform" in t["parts"]]
        if any(t["end"] is None for t in felt):
            return time.time() + 5
        return max([since] + [t["end"] for t in felt]) + secs

    def find(self, topic, what):
        with self.lock:
            self.findings[topic].append(str(what))

    def count(self, what, n=1):
        with self.lock:
            self.stats[what] += n

    def take(self, what, limit):
        with self.lock:
            if self.taken[what] >= limit:
                return False
            self.taken[what] += 1
            return True

    def write(self, key, value, a, who, soft=False):
        with self.lock:
            self.cells[key].append({"value": value, "start": a.start, "end": a.end, "ok": a.ok, "who": who, "soft": soft})

    def read(self, key, value, a, who):
        with self.lock:
            self.reads.append((key, value, a.start, a.end, who))

    def edit(self, key, base, result, a, who):
        with self.lock:
            self.chains[key]["edits"].append({"base": base, "result": result, "end": a.end, "ok": a.ok, "who": f"{who} at {clock(a.start)}"})

    def judge(self, me, a, op, server, right=True, limit=30, may=()):
        """Counts the answer and notes everything no documented rule explains."""
        with self.lock:
            self.stats["requests"] += 1
            self.stats["requests on hub"] += server == "hub"
            self.stats[f"{op}: " + {True: "accepted", False: "refused", None: "open"}[a.ok]] += 1
            if a.status >= 400:
                self.stats[f"answer {a.status} {a.code}"] += 1
            if self.log:
                shown = re.sub(r"/exports/[^/?]+", "/exports/TICKET", a.path)
                self.log.write(json.dumps([round(a.start, 2), me.name, op, server, a.method, shown, a.status, a.code, round(a.secs, 2), a.rid]) + "\n")
            line = f"{me.name}: {a}"
            trouble = self.shaken(a.start, a.end)
            if a.status == 0:
                stale = "No route to host" in a.message and self.shaken(a.start, a.end, STALE_ROUTE_SECS) in ("the machine restarts", "the power fails")
                self.findings["lost in trouble" if trouble or stale else "errors"].append(line)
            elif a.status >= 500 and a.code in ELSEWHERE:
                self.findings["elsewhere"].append(line)
            elif a.code == "command_outcome_unknown":
                self.uncertain.append((server, a.start, a.end, line))
            elif a.status >= 500 and not (a.status == 503 and (a.wait or WAIT_HINT.search(a.message))):
                self.findings["rough in trouble" if trouble else "errors"].append(f"{line} [{trouble}]" if trouble else line)
            elif a.status == 401 and not me.may_lose:
                self.findings["sessions"].append(line)
            elif a.status == 403 and a.code in ("forbidden", "team_mode_staff_only", "quota_exceeded") and right:
                self.findings["rights"].append(line)
            elif a.status in (400, 404, 405, 411, 413, 415, 422) and a.code not in may and right:
                self.findings["wellformed"].append(line)
            if a.secs > limit and not trouble:
                self.findings["slow"].append(line)


S = Storm()
PEOPLE = {}
MODE = ""


def act(me, op, server, method, path, body=None, audit=(), cells=None, soft=False, strict=True, right=True, limit=30, may=(), **kw):
    """One operation of the storm: sent, judged, and remembered for the read-back and the audit log."""
    a = me.call(method, path, body, **kw)
    S.judge(me, a, op, server, right, limit, may)
    for key, value in (cells or {}).items():
        S.write(key, value, a, me.name, soft)
    if audit:
        with S.lock:
            unchanged = a.ok and isinstance(a.data, dict) and a.data.get("changed") is False
            S.expected.append({"rid": a.rid, "actions": [audit] if isinstance(audit, str) else list(audit), "uid": me.uid,
                               "ok": None if unchanged else a.ok, "strict": strict, "what": f"{me.name}: {a}"})
    return a


def level(me, server):
    if me.role == "owner":
        return STAFF
    if me.role == "admin":
        return 0 if server in ("fir", "yew") else STAFF
    return ACCESS.get(server, {}).get(me.name, 0)


# ---------------------------------------------------------------- what can be read

def mebibytes(quantity):
    m = re.fullmatch(r"(\d+)(Ki|Mi|Gi|)", quantity or "")
    return str(int(m[1]) * {"Ki": 1024, "Mi": 1 << 20, "Gi": 1 << 30, "": 1}[m[2]] >> 20) if m else str(quantity)


def status_cells(server, v, full):
    """The remembered values one status answer shows; staff see all of them, others only what their role lists."""
    sw = v.get("software") or {}
    shown = {
        "desired": ("desiredState", v.get("desiredState")),
        "name": ("displayName", v.get("displayName") or "-"),
        "memory": ("memory", mebibytes(v.get("memory"))),
        "tags": ("tags", " ".join(v.get("tags") or [])),
        "software": ("software", f"{sw.get('type', '')} {sw.get('minecraftVersion', '')} {sw.get('jar', '')}".strip()),
        "protected": ("protected", "yes" if v.get("protected") else "no"),
        "retiring": ("retiring", "yes" if v.get("retiring") else "no"),
    }
    return {f"{server} {k}": value for k, (field, value) in shown.items() if full or field in v}


def read_status(me, server):
    a = act(me, "status", server, "GET", f"/servers/{server}/status")
    if not a.ok:
        return None
    if level(me, server):
        for key, value in status_cells(server, a.data, me.role in ("owner", "admin")).items():
            S.read(key, value, a, me.name)
    return a.data


def list_cells(server, which, a):
    listed = {p["name"] for p in a.data.get("players") or []}
    return {f"{server} {which} {name}": "listed" if name in listed else "-" for name in GUESTS}


def motd_of(content):
    found = re.search(r"^motd=(.*)$", content, re.M)
    return found[1].strip() if found else "-"


def env_hash(env):
    return sha(json.dumps([[e.get("name"), e.get("value", "")] for e in env]).encode())


def content_of(a):
    return base64.b64decode(a.data.get("content") or "").decode(errors="replace")


def patiently(me, path, secs=90):
    """Reads again while the server starts, stops or holds a short lock."""
    until = time.time() + secs
    while True:
        a = me.call("GET", path)
        if a.ok or time.time() > until or not (a.status in (0, 409, 429) or a.status >= 500):
            return a
        time.sleep(3)


def snapshot(me):
    """Everything the storm changes, read back one by one: {key: (value, answer)}, and what could not be read."""
    out, missing = {}, []

    def ask(path):
        a = patiently(me, path)
        if not a.ok:
            missing.append(f"{path}: {a}")
        return a if a.ok else None

    for server in SERVERS:
        if server in S.gone:
            continue
        if a := ask(f"/servers/{server}/status"):
            out.update({k: (v, a) for k, v in status_cells(server, a.data, True).items()})
    for server in FILED:
        for n in range(3):
            if a := ask(f"/servers/{server}/file?path={quote(f'crowd/up-{n}.txt')}"):
                out[f"{server} up-{n}"] = (a.data["sha256"], a)
        if a := ask(f"/servers/{server}/file?path=server.properties"):
            out[f"{server} motd"] = (motd_of(content_of(a)), a)
        if a := ask(f"/servers/{server}/file?path={quote('crowd/notes.txt')}"):
            out[f"{server} notes"] = (a.data["sha256"], a)
        if a := ask(f"/servers/{server}/startup-settings"):
            out[f"{server} env"] = (env_hash(a.data.get("env") or []), a)
        for which in ("whitelist", "ban"):
            if a := ask(f"/servers/{server}/access/{which}"):
                out.update({k: (v, a) for k, v in list_cells(server, which, a).items()})
    for server in ("fern", "bay", "hub"):
        if a := ask(f"/servers/{server}/collaborators"):
            roles = {c["user_id"]: c["role"] for c in a.data.get("collaborators") or []}
            out[f"{server} role pia"] = (roles.get(PEOPLE["pia"].uid, "-"), a)
    if a := ask(f"/users/{PEOPLE['uwe'].uid}/quotas"):
        out["quota uwe"] = (str(a.data.get("max_memory_mb")), a)
    if a := ask("/settings/branding"):
        out["branding"] = (a.data["name"], a)
    if a := ask("/users?limit=100"):
        rows = {u["id"]: u for u in a.data.get("users") or []}
        for uid in known_people():
            out.update({k: (v, a) for k, v in user_cells(uid, rows.get(uid)).items()})
    if MODE == "community":
        for name in ("una", "uwe"):
            a = patiently(PEOPLE[name], "/me/servers")
            if a.ok and any(v["name"] == "elm" and v.get("owned") for v in a.data.get("servers") or []):
                out["elm owner"] = (name, a)
    return out, missing


# ---------------------------------------------------------------- operations

POWER = {
    "start": ("POST", "wake", ("wake", "retry_start"), "Running"),
    "stop": ("POST", "stop", "stop", "Stopped"),
    "cancel": ("DELETE", "stop", "stop.cancel", "Running"),
    "kill": ("POST", "kill", "server.kill", "Stopped"),
    "restart": ("POST", "restart", "server.restart", "Running"),
}


def gate_open(server):
    every, width = GATES[server]
    return 0 <= (time.time() - S.began) % every - every / 2 < width


def send_power(me, server, what):
    method, route, audit, value = POWER[what]
    a = act(me, what, server, method, f"/servers/{server}/{route}", audit=audit, cells={f"{server} desired": value}, soft=what == "restart")
    if what in ("stop", "kill", "restart") and a.ok is not False:
        with S.lock:
            S.downs[server].append((a.start, a.end))
    if what == "start" and a.ok:
        with S.lock:
            S.taken[f"{server} up since"] = int(a.end)
    return a


def do_power(me, server, rnd):
    if server not in POWERED:
        return
    if server in GATES and gate_open(server):
        what = rnd.choice(["stop", "restart", "restart", "cancel"] + (["kill"] if level(me, server) >= MANAGE else []))
    else:
        view = read_status(me, server)
        if view is None:
            return
        up = view.get("desiredState") == "Running"
        if not up and rnd.random() < (0.9 if server in RUNNING else 0.35):
            what = "start"
        elif up and server not in RUNNING and time.time() - S.taken[f"{server} up since"] > 45:
            what = "stop"
        elif up and rnd.random() < 0.3:
            what = "start"
        else:
            return
    a = send_power(me, server, what)
    if a.ok and what == "stop" and rnd.random() < 0.35:
        send_power(me, server, "cancel")
    if a.code == "at_capacity" and server in RUNNING:
        make_room(me)


def make_room(me):
    """Stops one of the servers meant to be stopped, so that a busy one can start again."""
    for server in ("oak", "ash", "elm"):
        if level(me, server):
            view = read_status(me, server)
            if view and view.get("desiredState") == "Running":
                return send_power(me, server, "stop")


def do_status(me, server, rnd):
    read_status(me, server)


def do_command(me, server, rnd):
    line = rnd.choice([f"say {me.name} {next(NUMBERS)}", "list"])
    act(me, "command", server, "POST", f"/servers/{server}/command", {"command": line}, audit="console.command")


def do_players(me, server, rnd):
    which = rnd.choice(["whitelist", "ban"])
    path = f"/servers/{server}/access/{which}"
    if rnd.random() < 0.3:
        a = act(me, which + " read", server, "GET", path)
        if a.ok:
            for key, value in list_cells(server, which, a).items():
                S.read(key, value, a, me.name)
        return
    name = rnd.choice(GUESTS)
    add, remove = ("add", "remove") if which == "whitelist" else ("ban", "pardon")
    adding = rnd.random() < 0.55
    body = {"action": add, "player": name, "joined": True} if adding else {"action": remove, "uuid": str(offline_uuid(name))}
    act(me, which, server, "POST", path, body, audit=f"access.{which}.{body['action']}",
        cells={f"{server} {which} {name}": "listed" if adding else "-"}, may=("not_found",))


def do_jobs(me, server, rnd):
    act(me, "jobs", server, "GET", f"/servers/{server}/jobs")


def do_stream(me, server, rnd):
    stream = Stream(me, server)
    S.judge(me, stream.answer, "stream", server)
    with S.lock:
        S.expected.append({"rid": stream.answer.rid, "actions": ["console.attach"], "uid": me.uid, "ok": stream.answer.ok,
                           "strict": True, "what": f"{me.name}: {stream.answer}"})
    time.sleep(rnd.uniform(3, 15))
    if stream.revoked:
        S.find("rights", f"{me.name}: the console of {server} ended with a withdrawn access at {clock()}")
    stream.leave()


def present_backups(me, server):
    a = act(me, "backup list", server, "GET", f"/backups?server={server}&limit=100")
    return [b for b in (a.data.get("backups") or []) if b.get("status") == "present"] if a.ok else []


def do_backup(me, server, rnd):
    if server not in BACKED or not S.take("backup", 12 * S.scale):
        return read_status(me, server)
    a = act(me, "backup", server, "POST", f"/servers/{server}/backup", audit="backup.create", limit=180, timeout=300)
    if a.ok:
        with S.lock:
            S.backups.append({"server": server, "start": a.start, "end": a.end})
    elif a.ok is False:
        with S.lock:
            S.taken["backup"] -= 1


def do_mode(me, server, rnd):
    a = act(me, "mode", "platform", "GET", "/settings/features")
    if a.ok and a.data.get("mode") != MODE:
        S.find("updates", f"{me.name} read the mode {a.data.get('mode')} at {clock(a.start)}; the Owner chose {MODE}")


def do_tags(me, server, rnd, right=True):
    tags = [f"t{next(NUMBERS)}", me.name]
    return act(me, "tags", server, "PUT", f"/servers/{server}/tags", {"tags": tags}, audit="server.tags",
               cells={f"{server} tags": " ".join(tags)}, right=right)


def do_name(me, server, rnd):
    name = f"{server} {next(NUMBERS)}"
    act(me, "name", server, "PATCH", patch_path(me, server), {"displayName": name}, audit="server.patch", cells={f"{server} name": name})


def do_memory(me, server, rnd):
    size = next(SIZES[server])
    if size < 1300:
        act(me, "memory", server, "PATCH", patch_path(me, server), {"memory": f"{size}Mi"}, audit="server.patch", cells={f"{server} memory": str(size)})


def do_env(me, server, rnd):
    a = act(me, "startup read", server, "GET", f"/servers/{server}/startup-settings")
    if not a.ok:
        return
    env = a.data.get("env") or []
    new = env[-19:] + [{"name": f"CROWD_{next(NUMBERS)}", "value": me.name}]
    time.sleep(rnd.uniform(0, 0.6))
    b = act(me, "startup", server, "PATCH", patch_path(me, server), {"env": new, "base": {"env": env}}, audit="server.patch")
    S.edit(f"{server} env", env_hash(env), env_hash(new), b, me.name)


def write_file(me, op, server, path, content, cells=None, **extra):
    data = content.encode()
    body = {"content": base64.b64encode(data).decode(), "content_sha256": sha(data)} | extra
    return act(me, op, server, "PUT", f"/servers/{server}/file?path={quote(path)}", body, audit="file.write", cells=cells)


def do_motd(me, server, rnd):
    a = act(me, "properties read", server, "GET", f"/servers/{server}/file?path=server.properties")
    if not a.ok:
        return
    old = content_of(a)
    S.read(f"{server} motd", motd_of(old), a, me.name)
    motd = f"crowd-{next(NUMBERS)}"
    new = re.sub(r"^motd=.*$", "motd=" + motd, old, flags=re.M) if motd_of(old) != "-" else old.rstrip("\n") + f"\nmotd={motd}\n"
    write_file(me, "properties", server, "server.properties", new, {f"{server} motd": motd}, expect_sha256=a.data["sha256"])


def do_notes(me, server, rnd):
    path = "crowd/notes.txt"
    a = act(me, "notes read", server, "GET", f"/servers/{server}/file?path={quote(path)}")
    if not a.ok:
        return
    new = content_of(a) + f"{me.name} {next(NUMBERS)}\n"
    b = write_file(me, "notes", server, path, new, expect_sha256=a.data["sha256"])
    S.edit(f"{server} notes", a.data["sha256"], sha(new.encode()), b, me.name)


def upload(me, op, server, path, content, cells=None):
    data = content.encode()
    head = {"Content-Type": "application/octet-stream", "Content-Digest": "sha-256=:" + base64.b64encode(hashlib.sha256(data).digest()).decode() + ":"}
    return act(me, op, server, "PUT", f"/servers/{server}/files/upload?path={quote(path)}&overwrite=true", audit="file.upload",
               cells=cells, raw=data, head=head)


def do_upload(me, server, rnd):
    n = rnd.randrange(3)
    content = f"{me.name} {next(NUMBERS)}\n" * rnd.randrange(200, 4000)
    upload(me, "upload", server, f"crowd/up-{n}.txt", content, {f"{server} up-{n}": sha(content.encode())})


def do_read(me, server, rnd):
    n = rnd.randrange(3)
    a = act(me, "file read", server, "GET", f"/servers/{server}/file?path={quote(f'crowd/up-{n}.txt')}")
    if a.ok:
        S.read(f"{server} up-{n}", a.data["sha256"], a, me.name)


def do_folder(me, server, rnd):
    act(me, "folder", server, "GET", f"/servers/{server}/files?path=crowd")


def keep_file(server, path, a, state):
    if a.ok is not False:
        with S.lock:
            S.files[f"{server} {path}"] = state if a.ok else "open"
    return a.ok


def rename(me, server, old, new):
    a = act(me, "move", server, "POST", f"/servers/{server}/files/rename?path={quote(old)}", {"to": new}, audit="file.rename")
    keep_file(server, new, a, "present")
    return keep_file(server, old, a, "absent")


def do_trip(me, server, rnd):
    first = f"crowd/{me.name}-{next(NUMBERS)}.txt"
    second = first.replace(".txt", "-moved.txt")
    if not keep_file(server, first, write_file(me, "new file", server, first, "trip\n", create_only=True), "present"):
        return
    last = second if rename(me, server, first, second) else first
    if rnd.random() < 0.5:
        a = act(me, "delete", server, "DELETE", f"/servers/{server}/file?path={quote(last)}", audit="file.delete", may=("not_found", "file_not_found"))
        keep_file(server, last, a, "absent")


def finished(me, server, a, secs=150):
    """Waits for a file operation that answered 202."""
    if not a.ok:
        return False
    wanted = a.data["op"]["id"]
    while time.time() < S.deadline(a.end, secs):
        time.sleep(1.5)
        seen = act(me, "file jobs", server, "GET", f"/servers/{server}/files/ops")
        op = next((o for o in seen.data.get("ops") or [] if o["id"] == wanted), None) if seen.ok else None
        if op and op["state"] == "succeeded":
            return True
        if op and op["state"] == "failed":
            topic = "failed in trouble" if S.shaken(a.start, grace=60) else "jobs"
            S.find(topic, f"{me.name}: accepted file operation failed: {json.dumps(op)[:400]}")
            return False
    S.find("jobs", f"{me.name}: accepted file operation {wanted} on {server} was not over after {secs} s")
    return False


def do_pack(me, server, rnd):
    top = f"crowd/{me.name}-pack-{next(NUMBERS)}"
    content = f"packed by {me.name} {top}\n" * 3000
    for folder in (top, top + "/box"):
        if not act(me, "folder new", server, "POST", f"/servers/{server}/files/mkdir?path={quote(folder)}", audit="file.mkdir").ok:
            return
    if not upload(me, "upload", server, top + "/box/one.txt", content).ok:
        return
    a = act(me, "pack", server, "POST", f"/servers/{server}/files/zip", {"paths": [top + "/box"], "to": top + "/pack.zip"}, audit="file.zip")
    if not finished(me, server, a) or not rename(me, server, top + "/box", top + "/old"):
        return
    a = act(me, "unpack", server, "POST", f"/servers/{server}/files/unzip?path={quote(top + '/pack.zip')}", {"overwrite": True}, audit="file.unzip")
    if not finished(me, server, a):
        return
    a = act(me, "file read", server, "GET", f"/servers/{server}/file?path={quote(top + '/box/one.txt')}", right=False)
    if a.ok is False and a.status not in (409, 429, 503) or a.ok and a.data["sha256"] != sha(content.encode()):
        S.find("updates", f"{me.name}: the extracted file differs from the packed one: {a}")


def do_schedule(me, server, rnd):
    path = f"/servers/{server}/schedules"
    number = next(NUMBERS)
    body = {"label": f"crowd {number}", "every_minutes": 5, "minute_of_day": 0, "weekdays": 127, "timezone": "UTC", "max_runs": 0, "warn_minutes": 0,
            "enabled": True, "steps": [{"type": "command", "command": f"say schedule {number}"}, {"type": "delay", "seconds": 2}]}
    a = act(me, "schedules", server, "GET", path)
    if not a.ok:
        return
    rows = {str(r["id"]): r for r in a.data.get("schedules") or [] if r["label"].startswith("crowd ")}
    with S.lock:
        known = [k for k in S.cells if k.startswith(f"{server} schedule ")]
    for key in known:
        row = rows.get(key.rsplit(" ", 1)[1])
        S.read(key, row["label"] if row else "-", a, me.name)
    what = rnd.random()
    if len(rows) < 4 or what < 0.3:
        b = act(me, "schedule new", server, "POST", path, body, audit="schedule.create")
        if b.ok:
            key = f"{server} schedule {b.data['id']}"
            with S.lock:
                S.cells[key].append({"value": "-", "start": 0, "end": 0, "ok": True, "who": "before", "soft": False})
            S.write(key, body["label"], b, me.name)
        return
    row = rnd.choice(sorted(rows.values(), key=lambda r: r["id"]))
    one, key = f"{path}/{row['id']}", f"{server} schedule {row['id']}"
    gone = ("not_found", "schedule_not_found")
    if what < 0.6:
        act(me, "schedule change", server, "PUT", one, body | {"updated_at": row["updated_at"]}, audit="schedule.update", cells={key: body["label"]}, may=gone)
    elif what < 0.8:
        act(me, "schedule run", server, "POST", one + "/run", audit="schedule.run_now", strict=False, may=gone)
    else:
        act(me, "schedule delete", server, "DELETE", one, audit="schedule.delete", cells={key: "-"}, may=gone)


def do_export(me, server, rnd):
    stored = present_backups(me, server)
    if not stored or not S.take("export", 8 * S.scale):
        return
    chosen = rnd.choice(stored)["id"]
    if server not in RUNNING and rnd.random() < 0.5:
        a = act(me, "world export", server, "POST", f"/servers/{server}/world/export", audit="world.export")
    else:
        a = act(me, "export", server, "POST", f"/servers/{server}/backups/{chosen}/export", audit="backup.export", may=("no_backup", "not_found"))
    if not a.ok:
        with S.lock:
            S.taken["export"] -= 1
        return
    ticket, state = a.data["ticket"], {}
    while time.time() < S.deadline(a.end, 240) and state.get("state") not in ("ready", "failed"):
        time.sleep(2)
        seen = act(me, "export state", server, "GET", f"/exports/{ticket}", may=("not_found",) if S.shaken(a.start) else ())
        state = seen.data
        if seen.status in (403, 404, 410):
            break
    if state.get("state") != "ready":
        if chosen not in S.dropped:
            topic = "failed in trouble" if S.shaken(a.start, grace=60) else "jobs"
            S.find(topic, f"{me.name}: an export of {server} ended as {json.dumps(state)[:300]}")
        return
    if rnd.random() < 0.35:
        return S.count("export left behind")
    a = act(me, "download", server, "GET", f"/exports/{ticket}/download", limit=180, timeout=180)
    if not a.ok:
        return
    unpack = zlib.decompressobj(31)
    try:
        for at in range(0, len(a.raw), 1 << 20):
            unpack.decompress(a.raw[at:at + (1 << 20)])
    except zlib.error:
        pass
    if not unpack.eof:
        S.find("failed in trouble" if S.shaken(a.start, a.end) else "jobs", f"{me.name}: the downloaded export of {server} ({len(a.raw)} bytes) is no complete archive")


def do_role(me, server, rnd):
    server, uid = rnd.choice(["fern", "bay"]), PEOPLE["pia"].uid
    path = f"/servers/{server}/collaborators"
    role = rnd.choice(["operator", "manager", "-"])
    if role == "-":
        act(me, "role", server, "DELETE", f"{path}/{uid}", audit="server.collaborator.remove", cells={f"{server} role pia": "-"}, may=("not_found",))
    else:
        act(me, "role", server, "PUT", f"{path}/{uid}", {"role": role}, audit="server.collaborator.set", cells={f"{server} role pia": role})
    a = act(me, "roles", server, "GET", path)
    if a.ok:
        roles = {c["user_id"]: c["role"] for c in a.data.get("collaborators") or []}
        S.read(f"{server} role pia", roles.get(uid, "-"), a, me.name)


def do_software(me, server, rnd):
    if rnd.random() < 0.7:
        jar = f"crowd-{next(NUMBERS)}.jar"
        want, value = {"type": "custom", "java": 25, "jar": jar}, f"custom  {jar}"
    else:
        kind = rnd.choice(["paper", "vanilla"])
        want, value = {"type": kind, "minecraftVersion": "26.3"}, f"{kind} 26.3"
    act(me, "software", "bay", "PATCH", patch_path(me, "bay"), {"software": want, "confirmSoftwareChange": True}, audit="server.software",
        cells={"bay software": value})


def do_restore(me, server, rnd):
    stored = present_backups(me, "ash")
    if not stored:
        return do_backup(me, "ash", rnd)
    if S.take("restore", 4 * S.scale) and not act(me, "restore", "ash", "POST", "/servers/ash/restore-backup",
                                        {"backup_id": rnd.choice(stored)["id"], "safety_snapshot": rnd.random() < 0.4}, audit="backup.restore",
                                        may=("no_backup", "not_found")).ok:
        with S.lock:
            S.taken["restore"] -= 1


def do_quota(me, server, rnd):
    path, size = f"/users/{PEOPLE['uwe'].uid}/quotas", 60000 + next(NUMBERS)
    act(me, "quota", "platform", "PUT", path, {"max_servers": 20, "max_memory_mb": size, "max_storage_gb": 500},
        audit="user.set_quotas", cells={"quota uwe": str(size)})
    a = act(me, "quota read", "platform", "GET", path)
    if a.ok:
        S.read("quota uwe", str(a.data.get("max_memory_mb")), a, me.name)


def do_drop(me, server, rnd):
    stored = present_backups(me, "hub")
    if len(stored) < 3 or not S.take("drop", 2 * S.scale):
        return
    chosen = min(stored, key=lambda b: b["created_at"])["id"]
    with S.lock:
        S.dropped.append(chosen)
    if not act(me, "backup delete", "hub", "DELETE", f"/backups/{chosen}", audit="backup.delete").ok:
        with S.lock:
            S.dropped.remove(chosen)


def user_cells(uid, u):
    if u is None:
        return {f"user {uid} {k}": "-" for k in ("name", "role", "state")}
    return {f"user {uid} name": u["username"], f"user {uid} role": u["role"], f"user {uid} state": "off" if u["disabled"] else "on"}


def known_people():
    with S.lock:
        return {k.split(" ")[1] for k in S.cells if k.startswith("user ")}


def do_people(me, server, rnd):
    """Two Owners create, rename, promote, disable and delete the same accounts."""
    known = known_people()
    a = act(me, "people", "platform", "GET", "/users?limit=100")
    if not a.ok:
        return
    rows = {u["id"]: u for u in a.data.get("users") or [] if u["username"].startswith("temp")}
    for uid in known:
        for key, value in user_cells(uid, rows.get(uid)).items():
            S.read(key, value, a, me.name)
    what, name = rnd.random(), f"temp{next(NUMBERS)}"
    if len(rows) < 4 or what < 0.2:
        role = rnd.choice(["user", "admin"])
        b = act(me, "person new", "platform", "POST", "/users", {"username": name, "role": role}, audit="user.create")
        if b.ok:
            for key, value in user_cells(b.data["id"], {"username": name, "role": role, "disabled": False}).items():
                with S.lock:
                    S.cells[key].append({"value": "-", "start": 0, "end": 0, "ok": True, "who": "before", "soft": False})
                S.write(key, value, b, me.name)
        return
    uid = rnd.choice(sorted(rows))
    path, key, gone = f"/users/{uid}", f"user {uid} ", ("not_found",)
    if what < 0.4:
        act(me, "person rename", "platform", "PATCH", path, {"username": name}, audit="user.patch", cells={key + "name": name}, may=gone)
    elif what < 0.6:
        role = rnd.choice(["user", "admin"])
        act(me, "person role", "platform", "PATCH", path, {"role": role}, audit="user.patch", cells={key + "role": role}, may=gone)
    elif what < 0.8:
        off = not rows[uid]["disabled"]
        act(me, "person off" if off else "person on", "platform", "POST", path + "/disable", {"disabled": off},
            audit="user.disable" if off else "user.enable", cells={key + "state": "off" if off else "on"}, may=gone)
    else:
        act(me, "person delete", "platform", "DELETE", path, audit="user.delete", cells=user_cells(uid, None), may=gone)


def do_brand(me, server, rnd):
    a = act(me, "brand read", "platform", "GET", "/settings/branding")
    if not a.ok:
        return
    name = f"crowd {next(NUMBERS)}"
    time.sleep(rnd.uniform(0, 0.6))
    b = act(me, "brand", "platform", "PUT", "/settings/branding", {"name": name, "notice": me.name, "show_powered_by": True, "revision": a.data["revision"]},
            audit="platform.branding")
    S.edit("branding", a.data["name"], name, b, me.name)


def new_server(me, name, rnd):
    body = {"name": name, "subdomain": name, "memory": "1Gi", "storage": "1Gi", "acceptEula": True, "software": {"type": "paper", "minecraftVersion": "26.3"}}
    if MODE == "community" and me.role == "owner" and rnd.random() < 0.5:
        body["ownerId"] = PEOPLE["pia"].uid
    return act(me, "server new", name, "POST", "/servers", body, audit="server.create", limit=60)


def do_new_server(me, server, rnd):
    """Servers come and go; a lost answer is followed by the same request again, the way a person would do it."""
    with S.lock:
        made = [m for m in S.made if m["state"] == "made"]
    if len(made) > 1 and rnd.random() < 0.6:
        chosen = rnd.choice(made)
        a = act(me, "server delete", chosen["name"], "PUT", f"/servers/{chosen['name']}/retirement", {"confirm": chosen["name"], "delete": True}, audit="server.delete",
                may=("not_found",))
        if a.ok is not False:
            chosen["state"] = "deleted" if a.ok else "open"
        return
    if not S.take("server new", 5 * S.scale):
        return
    name = f"tmp{next(NUMBERS)}"
    a = new_server(me, name, rnd)
    if a.ok is None:
        while S.shaken(time.time(), grace=5):
            time.sleep(2)
        again = new_server(me, name, rnd)
        if again.ok is False and again.code != "already_exists" and again.code not in ELSEWHERE:
            S.find("half made", f"{me.name}: after a lost answer the server cannot be created again: {a}, then {again}")
        a = again
    if a.ok or a.code == "already_exists":
        with S.lock:
            S.made.append({"name": name, "state": "made"})


def forbidden(me):
    """Requests the person's role must not allow, all of them well formed."""
    hub, own, leak = "/servers/hub", me.uid, f"leak{next(NUMBERS)}"
    if me.role == "admin":
        return [
            ("POST", "/users", {"username": leak, "role": "user"}), ("PUT", hub + "/protection", {"protected": False}), ("GET", "/platform/audit?limit=1", None),
            ("GET", f"/users/{own}/quotas", None), ("PUT", "/settings/wake-policy", {"maxRunningServers": 9, "wakeCooldownSeconds": 0, "revision": "x"}),
            ("PUT", "/settings/features", {"mode": MODE, "customImages": True, "allowSubmissions": True, "revision": "x"}),
            ("DELETE", f"/users/{PEOPLE['mia'].uid}/sessions", None), ("POST", "/servers/yew/stop", None), ("PUT", "/servers/yew/tags", {"tags": [leak]}),
            ("PATCH", "/servers/yew", {"displayName": leak}), ("POST", "/servers/yew/kill", None), ("PUT", "/servers/yew/retirement", {"confirm": "yew", "delete": True}),
        ]
    out = [
        ("GET", "/fleet", None), ("GET", "/platform/audit?limit=1", None), ("GET", "/users", None), ("POST", "/users", {"username": leak, "role": "user"}),
        ("GET", hub + "/collaborators", None), ("PUT", f"{hub}/collaborators/{own}", {"role": "manager"}), ("PUT", hub + "/protection", {"protected": True}),
        ("POST", "/servers", {"name": leak, "subdomain": leak, "memory": "1Gi", "storage": "1Gi", "acceptEula": True, "software": {"type": "paper", "minecraftVersion": "26.3"}}),
        ("PUT", "/settings/features", {"mode": MODE, "customImages": True, "allowSubmissions": True, "revision": "x"}),
        ("PUT", hub + "/retirement", {"confirm": "hub", "delete": True}), ("PATCH", hub, {"displayName": leak}),
    ]
    data = {"content": base64.b64encode(leak.encode()).decode(), "content_sha256": sha(leak.encode())}
    if level(me, "hub") < MANAGE:
        out += [
            ("GET", hub + "/files?path=", None), ("GET", hub + "/file?path=server.properties", None), ("PUT", f"{hub}/file?path=crowd%2F{leak}.txt", data),
            ("PUT", hub + "/tags", {"tags": [leak]}), ("POST", hub + "/kill", None), ("PATCH", "/me" + hub, {"displayName": leak}), ("GET", hub + "/schedules", None),
            ("GET", hub + "/startup-settings", None), ("POST", hub + "/world/export", None), ("POST", hub + "/command", {"command": "op CrowdOne"}),
        ]
    if level(me, "hub") < OPERATE:
        out += [
            ("POST", hub + "/stop", None), ("DELETE", hub + "/stop", None), ("POST", hub + "/restart", None), ("POST", hub + "/command", {"command": "list"}),
            ("GET", hub + "/jobs", None), ("POST", hub + "/backup", None), ("GET", hub + "/access/whitelist", None),
            ("POST", hub + "/access/ban", {"action": "ban", "player": "CrowdOne", "joined": True}),
        ]
    return out


def do_probe(me, server, rnd):
    if me.role == "owner":
        return do_mode(me, server, rnd)
    if level(me, "hub") < OPERATE and rnd.random() < 0.2:
        if rnd.random() < 0.5:
            a = act(me, "probe", "hub", "GET", "/backups?server=hub&limit=10", right=False)
            if a.ok and a.data.get("backups"):
                S.find("leaks", f"{me.name} sees {len(a.data['backups'])} backups of hub: {a}")
            return
        stream = Stream(me, "hub")
        S.judge(me, stream.answer, "probe", "hub", right=False)
        if stream.answer.ok:
            S.find("leaks", f"{me.name} reads the console of hub: {stream.answer}")
        return stream.leave()
    method, path, body = rnd.choice(forbidden(me))
    a = act(me, "probe", "hub" if "/hub" in path else "platform", method, path, body, right=False)
    if a.ok:
        S.find("leaks", f"{me.name}: {a}")


ANY = SERVERS
OPS = (
    # function, weight, least level, servers
    (do_status, 7, OPERATE, ANY), (do_power, 9, OPERATE, POWERED), (do_command, 10, OPERATE, RUNNING + ("oak",)), (do_players, 9, OPERATE, FILED),
    (do_jobs, 2, OPERATE, ANY), (do_stream, 2, OPERATE, RUNNING), (do_backup, 2, OPERATE, BACKED), (do_mode, 1, OPERATE, ANY), (do_probe, 4, OPERATE, ANY),
    (do_tags, 5, MANAGE, FILED), (do_name, 3, MANAGE, FILED), (do_memory, 3, MANAGE, FILED), (do_env, 4, MANAGE, FILED), (do_motd, 4, MANAGE, FILED),
    (do_notes, 6, MANAGE, FILED), (do_upload, 4, MANAGE, FILED), (do_read, 4, MANAGE, FILED), (do_trip, 4, MANAGE, FILED), (do_pack, 1, MANAGE, FILED),
    (do_folder, 1, MANAGE, FILED), (do_schedule, 5, MANAGE, FILED), (do_export, 1, MANAGE, BACKED),
    (do_software, 6, MANAGE, ("bay",)), (do_role, 3, STAFF, ANY), (do_restore, 2, STAFF, ANY), (do_restore, 3, MANAGE, ("ash",)),
)
OWNER_OPS = ((do_quota, 3, STAFF, ANY), (do_drop, 1, STAFF, ANY))
WIDE_OWNER_OPS = OWNER_OPS + ((do_people, 14, STAFF, ANY), (do_brand, 6, STAFF, ANY))
WIDE_STAFF_OPS = ((do_new_server, 4, STAFF, ANY),)


def offered(me):
    """The calm storm keeps its set of operations; the one with trouble adds accounts, branding and new servers."""
    wide = S.scale > 1
    out = OPS + (WIDE_STAFF_OPS if wide and me.role in ("owner", "admin") else ())
    return out + ((WIDE_OWNER_OPS if wide else OWNER_OPS) if me.role == "owner" else ())


def step(me, rnd):
    reach = [s for s in SERVERS if s not in ("fir", "yew") and level(me, s)]
    if "hub" in reach and rnd.random() < 0.68:
        server = "hub"
    elif "hub" not in reach and rnd.random() < 0.15:
        return do_probe(me, "hub", rnd)
    else:
        server = rnd.choice([s for s in reach if s != "hub"])
    if server in GATES and gate_open(server) and rnd.random() < 0.7:
        return do_power(me, server, rnd)
    fits = [op for op in offered(me) if level(me, server) >= op[2] and server in op[3]]
    op = rnd.choices(fits, [w for _, w, _, _ in fits])[0]
    op[0](me, server, rnd)


# ---------------------------------------------------------------- people with a task of their own

def expect_refused(what, ask, since):
    """Asks until the refusal comes, for 20 seconds at most."""
    late, a = 0.0, ask()
    while a.status not in (401, 403, 404) and time.time() < S.deadline(since, 20):
        if a.ok:
            late = a.start - since
        time.sleep(0.4)
        a = ask()
    S.count("withdrawals")
    if a.status not in (401, 403, 404):
        S.find("revocation", f"{clock(since)} {what}: not refused within 20 s, last answer {a}")
    elif late > 5:
        S.find("revocation", f"{clock(since)} {what}: still accepted {late:.1f} s later")


def watch_end(stream, since, what):
    """A console that was open when the access went must be closed within 75 seconds."""
    while stream.closed is None and time.time() < S.deadline(since, 75):
        time.sleep(1)
    if stream.closed is None and S.shaken(since):
        S.count("streams that trouble left open at the reader's end")
    elif stream.closed is None:
        S.count("streams kept")
        S.find("streams", f"{what} at {clock(since)}; the console was still open 75 s later")
    else:
        S.count("streams cut" if stream.revoked else "streams ended with the server")


def expect_allowed(what, ask):
    until = time.time() + 5
    a = ask()
    while not a.ok and a.status in (401, 403, 404) and time.time() < until:
        time.sleep(0.4)
        a = ask()
    if a.status in (401, 403, 404):
        S.find("rights", f"{what}: {a}")
    return a.ok


def comings_and_goings(rnd):
    """pia gets a role on the busiest server and loses it again, over and over."""
    pia, path = PEOPLE["pia"], f"/servers/hub/collaborators/{PEOPLE['pia'].uid}"

    def jobs():
        return act(pia, "pia tries", "hub", "GET", "/servers/hub/jobs", right=False)

    def files():
        return act(pia, "pia tries", "hub", "GET", "/servers/hub/files?path=", right=False)

    while S.left() > 100:
        time.sleep(rnd.uniform(2, 8))
        giver = PEOPLE[rnd.choice(["ada", "abe", "owner"])]
        role = rnd.choice(["operator", "manager"])
        if not act(giver, "role", "hub", "PUT", path, {"role": role}, audit="server.collaborator.set", cells={"hub role pia": role}).ok:
            continue
        expect_allowed("pia was just added to hub", jobs)
        stream = Stream(pia, "hub")
        S.judge(pia, stream.answer, "stream", "hub")
        for _ in range(rnd.randrange(3, 8)):
            rnd.choice([do_status, do_command, do_players, do_jobs])(pia, "hub", rnd)
            time.sleep(rnd.uniform(0.2, 1.5))
        if role == "manager":
            expect_allowed("pia manages hub", files)
            a = act(giver, "role", "hub", "PUT", path, {"role": "operator"}, audit="server.collaborator.set", cells={"hub role pia": "operator"})
            if a.ok:
                expect_refused("pia went from manager to operator of hub and reads its files", files, a.end)
        a = act(giver, "role", "hub", "DELETE", path, audit="server.collaborator.remove", cells={"hub role pia": "-"})
        if not a.ok:
            stream.leave()
            continue
        was_open = stream.answer.ok and stream.closed is None
        expect_refused("pia lost her role on hub", jobs, a.end)
        while time.time() < a.end + 20:
            method, where, body = rnd.choice(forbidden(Person("", "user", pia.uid))[11:])
            b = act(pia, "probe", "hub", method, where, body, right=False)
            if b.ok:
                S.find("leaks", f"pia, removed from hub at {clock(a.end)}: {b}")
            time.sleep(rnd.uniform(0.5, 2))
        if was_open:
            watch_end(stream, a.end, "pia lost her role on hub")
        stream.leave()


def sign_in_again(me):
    began, tries = time.time(), 0
    while tries < 4 or time.time() < S.deadline(began, 120):
        tries += 1
        time.sleep(31 - time.time() % 30)
        a = act(me, "sign in", "platform", "POST", "/auth/totp/login", {"email": me.name, "code": totp(me.secret)}, right=False)
        if a.ok:
            return True
    S.find("sessions", f"{me.name} cannot sign in again after the sessions were ended: {a}")
    return False


def signed_out(rnd):
    """sam works until the Owner ends his sessions, then signs in again."""
    sam, owner = PEOPLE["sam"], PEOPLE["owner"]
    while S.left() > 90:
        until = time.time() + rnd.uniform(20, 50)
        while time.time() < until:
            step(sam, rnd)
            time.sleep(rnd.uniform(0.3, 1.5))
        stream = Stream(sam, "isle")
        S.judge(sam, stream.answer, "stream", "isle")
        sam.may_lose = True
        a = act(owner, "sessions", "platform", "DELETE", f"/users/{sam.uid}/sessions", audit="user.revoke_sessions")
        if a.ok:
            was_open = stream.answer.ok and stream.closed is None
            old = Person("sam", "user", sam.uid, sam.cookies)
            old.may_lose = True
            expect_refused("the Owner ended the sessions of sam", lambda: act(old, "sam tries", "platform", "GET", "/me/servers", right=False), a.end)
            if was_open:
                watch_end(stream, a.end, "the sessions of sam ended")
            b = act(old, "sam tries", "platform", "GET", "/servers/oak/jobs", right=False)
            if b.ok:
                S.find("leaks", f"a session ended at {clock(a.end)} works again: {b}")
        if a.ok is not False and not sign_in_again(sam):
            return stream.leave()
        sam.may_lose = False
        stream.leave()


def keys(rnd):
    """una makes an API key, uses it, revokes it."""
    una = PEOPLE["una"]
    while S.left() > 40:
        time.sleep(rnd.uniform(10, 30))
        until = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 86400))
        a = act(una, "key new", "platform", "POST", "/account/api-tokens", {"name": f"crowd-{next(NUMBERS)}", "expires_at": until, "admin": False},
                audit="account.api_token.create")
        if not a.ok:
            continue
        robot = Person("una-key", "user", una.uid, token=a.data["token"])

        def mine():
            return act(robot, "key", "isle", "GET", "/servers/isle/jobs", right=False)

        expect_allowed("una's new API key on her own server", mine)
        act(robot, "command", "isle", "POST", "/servers/isle/command", {"command": f"say key {next(NUMBERS)}"}, audit="console.command")
        b = act(robot, "probe", "hub", "GET", "/servers/hub/jobs", right=False)
        if b.ok:
            S.find("leaks", f"the API key of una reads hub: {b}")
        time.sleep(rnd.uniform(2, 10))
        robot.may_lose = True
        b = act(una, "key revoke", "platform", "DELETE", f"/account/api-tokens/{a.data['id']}", audit="account.api_token.revoke")
        if b.ok:
            expect_refused("una revoked her API key", mine, b.end)


def protection(owner, abe, rnd):
    a = act(owner, "protect", "fir", "PUT", "/servers/fir/protection", {"protected": True}, audit="server.protection", cells={"fir protected": "yes"})
    if a.ok:
        expect_refused("the Owner protected fir and an administrator tags it", lambda: do_tags(abe, "fir", rnd, right=False), a.end)
    a = act(owner, "protect", "fir", "PUT", "/servers/fir/protection", {"protected": False}, audit="server.protection", cells={"fir protected": "no"})
    if a.ok:
        expect_allowed("fir is no longer protected and an administrator tags it", lambda: do_tags(abe, "fir", rnd, right=False))


def retirement(owner, rnd):
    if time.gmtime().tm_min % 15 in (13, 14, 0, 1):
        return
    a = act(owner, "retire", "fir", "PUT", "/servers/fir/retirement", {"confirm": "fir", "delete": True}, audit="server.delete",
            cells={"fir retiring": "yes", "fir desired": "Stopped"})
    if a.ok is False:
        return
    if a.ok:
        read_status(owner, "fir")
        b = act(owner, "start", "fir", "POST", "/servers/fir/wake", cells={"fir desired": "Running"})
        if b.ok:
            S.find("updates", f"a server waiting for its deletion was started: {b}")
    time.sleep(rnd.uniform(1, 6))
    b, tries = None, 0
    while b is None or b.ok is None or (b.ok is False and b.status == 503 and tries < 200):
        b, tries = act(owner, "retire cancel", "fir", "DELETE", "/servers/fir/retirement", audit="server.retire_cancel" if a.ok and not tries else (),
                       cells={"fir retiring": "no"}, may=("not_found",)), tries + 1
        time.sleep(0 if b.ok else 3)
    if b.code in ("removal_started", "not_found"):
        S.gone.append("fir")


def handover(owner):
    turn = S.taken["handover"] % 2
    old, new = PEOPLE[("una", "uwe")[turn]], PEOPLE[("uwe", "una")[turn]]
    a = act(owner, "assign", "elm", "POST", "/servers/elm/assignment", {"user_id": new.uid, "allow_over_quota": True},
            audit="server.assign", cells={"elm owner": new.name}, right=False)
    if MODE == "team":
        if a.ok:
            S.find("leaks", f"a server got a new owner in team mode: {a}")
        return
    if a.ok or a.code == "already_owner":
        S.take("handover", 1000)
    if not a.ok:
        return
    expect_refused(f"elm went from {old.name} to {new.name}", lambda: act(old, "former owner", "elm", "GET", "/servers/elm/jobs", right=False), a.end)
    expect_allowed(f"elm went to {new.name}", lambda: act(new, "new owner", "elm", "GET", "/servers/elm/jobs", right=False))


def owner_rounds(rnd):
    owner, abe = PEOPLE["owner"], PEOPLE["abe"]
    while S.left() > 30:
        if "fir" not in S.gone:
            protection(owner, abe, rnd)
            retirement(owner, rnd)
        handover(owner)
        time.sleep(rnd.uniform(8, 20))


# ---------------------------------------------------------------- watching

def pods(namespace):
    seen = ssh(f"k3s kubectl -n {namespace} get pods -o json", 40)
    out = {}
    for pod in json.loads(seen)["items"] if seen else ():
        kind = (pod["metadata"].get("ownerReferences") or [{}])[0].get("kind")
        if kind not in ("ReplicaSet", "StatefulSet", "DaemonSet"):
            continue
        boxes = (pod["status"].get("containerStatuses") or []) + (pod["status"].get("initContainerStatuses") or [])
        ends = [(c.get("lastState") or {}).get("terminated") or {} for c in boxes]
        serves = any(c["type"] == "Ready" and c["status"] == "True" for c in pod["status"].get("conditions") or [])
        out[pod["metadata"]["uid"]] = {"name": pod["metadata"]["name"], "serves": serves, "restarts": sum(c.get("restartCount", 0) for c in boxes),
                                       "oom": any(e.get("reason") == "OOMKilled" for e in ends), "why": [e.get("reason") for e in ends if e]}
    return out if seen else None


def watch_games(before, games, since):
    """A game that lets players in ends only because somebody asked for it or because it was hit itself."""
    for uid, was in before.items():
        now, server = games.get(uid), was["name"].rsplit("-", 1)[0]
        if not was["serves"] or now and now["restarts"] == was["restarts"]:
            continue
        with S.lock:
            asked = any(down[1] > since - 240 for down in S.downs[server])
        if not asked and server in SERVERS and not S.shaken(since - 60, grace=240, part=server):
            how = f"restarted ({', '.join(map(str, now['why']))})" if now else "went away"
            S.find("games", f"{clock()} {was['name']} {how} between {clock(since)} and now although nobody stopped it; trouble at that time: {S.shaken(since - 60, grace=60)}")


def observe(rnd):
    """Memory and restarts of the platform every quarter of a minute."""
    first, before, blind, told, seen_at = None, {}, 0, set(), time.time()
    while S.left() > 0 or first is None:
        asked = time.time()
        now = pods("felis")
        games = pods("minecraft") if now else None
        usage = ssh("k3s kubectl -n felis top pods --no-headers; free -m | awk 'NR == 2 { print \"node-available - \" $7 \"Mi\" }'", 40)
        if not now or games is None:
            blind = 0 if S.shaken(seen_at) else blind + 1
            if blind == 8:
                S.find("pods", f"{clock()} the cluster did not list its pods for two minutes")
            time.sleep(5)
            continue
        blind, first = 0, first or now
        if S.shaken(seen_at, grace=90, part="pods"):
            first = now
        watch_games(before, games, seen_at)
        before, seen_at = games, asked
        S.count("samples")
        with open(os.path.join(OUT, "crowd-platform.jsonl"), "a") as f:
            f.write(json.dumps({"at": clock(), "restarts": {p["name"]: p["restarts"] for p in now.values()}, "memory": (usage or "").splitlines()}) + "\n")
        for uid, was in first.items():
            pod = now.get(uid)
            if pod is None:
                fault = f"{was['name']} was replaced"
            elif pod["restarts"] > was["restarts"]:
                fault = f"{pod['name']} restarted {pod['restarts'] - was['restarts']} times ({', '.join(map(str, pod['why']))})"
            else:
                continue
            if fault not in told:
                told.add(fault)
                S.find("pods", f"{clock()} {fault}")
        for uid, pod in games.items():
            if pod["oom"] and uid not in told:
                told.add(uid)
                S.find("games", f"{clock()} {pod['name']} was killed for lack of memory")
        for line in (usage or "").splitlines():
            part = line.split()
            if len(part) == 3 and part[2].endswith("Mi"):
                name = re.sub(r"(-[a-z0-9]{8,10})?-[a-z0-9]{5}$", "", part[0])
                size, pick = int(part[2][:-2]), min if name == "node-available" else max
                S.peaks[name] = pick(S.peaks.get(name, size), size)
        time.sleep(15)
    killed = ssh("dmesg | grep -E 'Out of memory: Killed' | tail -n 5") or ""
    for line in killed.splitlines():
        if "Memory cgroup" not in line:
            S.find("pods", "the machine ran out of memory: " + line)


def ping_proxy(rnd):
    """A script asks the game proxy for its server list entry every two seconds."""
    good, worst = time.time(), 0.0
    while S.left() > 0:
        start = time.time()
        try:
            at_proxy(lambda g: g.listing(rnd.choice(SERVERS), 25565, 767))
            S.count("pings")
            if start - good > 15 and not S.shaken(good, start, part="proxy"):
                S.find("proxy", f"no answer from the game proxy between {clock(good)} and {clock(start)}; trouble at that time: {S.shaken(good, start)}")
            good, worst = time.time(), max(worst, time.time() - start)
        except (OSError, EOFError, ValueError, IndexError) as err:
            S.count(f"ping failed: {type(err).__name__}")
        time.sleep(2)
    if time.time() - good > 15 and not S.shaken(good, part="proxy"):
        S.find("proxy", f"no answer from the game proxy since {clock(good)}")
    S.peaks["slowest ping in ms"] = int(worst * 1000)


# ---------------------------------------------------------------- trouble

HERE = os.path.dirname(os.path.abspath(__file__))
MACHINE = "host1"
INSTALLER = os.environ.get("CROWD_RAW", "https://raw.githubusercontent.com/FelisMC/Felis/main/deploy") + "/install.sh"
EVERYTHING = ("platform", "pods", "proxy") + SERVERS


def at_runner(*command):
    done = subprocess.run(["sudo", *command], capture_output=True, text=True)
    if done.returncode:
        raise RuntimeError(f"{' '.join(command)}: {done.stderr}")


def pod_dies(app, rnd, space="felis"):
    """The pod is removed without notice, or its processes are killed where they stand."""
    mine = f"k3s kubectl -n {space} get pods -o name | grep '^pod/{app}-'"
    if rnd.random() < 0.5:
        ssh(f"{mine} | xargs -r k3s kubectl -n {space} delete --grace-period=0 --force --wait=false")
    else:
        kill_processes(mine, space)
    time.sleep(5)


def kill_processes(pod_names, space, only=""):
    chosen = f'[ "$(cat "$p/comm")" = {only} ]' if only else '[ "$(cat "$p/comm")" != pause ]'
    ssh(f"""for pod in $({pod_names}); do
        uid="$(k3s kubectl -n {space} get "$pod" -o jsonpath='{{.metadata.uid}}')"
        for f in $(grep -lsE "$uid|$(tr - _ <<< "$uid")" /proc/[0-9]*/cgroup); do p="${{f%/cgroup}}"; {chosen} && kill -9 "${{p#/proc/}}"; done
      done; true""")


def database_away(rnd):
    ssh("k3s kubectl -n felis scale deploy/felis-postgres --replicas=0")
    time.sleep(rnd.uniform(30, 90))
    ssh("k3s kubectl -n felis scale deploy/felis-postgres --replicas=1")


def cluster_restarts(rnd):
    ssh("systemctl restart k3s", 120)


def cluster_away(rnd):
    ssh("systemctl stop k3s", 120)
    time.sleep(rnd.uniform(20, 60))
    ssh("systemctl start k3s", 120)


def game_dies(rnd):
    """Kills the game process of one running server and waits until it runs again or somebody stopped it."""
    names = sorted({p["name"].rsplit("-", 1)[0] for p in (pods("minecraft") or {}).values()} & set(SERVERS))
    if not names:
        return None
    server = rnd.choice(names)
    with S.lock:
        S.troubles[-1]["parts"] = (server,)
        S.troubles[-1]["what"] += " on " + server
        S.downs[server].append((time.time(), time.time() + 60))
    kill_processes(f"echo pod/{server}-0", "minecraft", "java")
    time.sleep(10)

    def back():
        view = PEOPLE["owner"].call("GET", f"/servers/{server}/status").data
        return view.get("desiredState") == "Stopped" or view.get("phase") == "Running" and view.get("ready")
    return back


ADDRESSES = r"""PATH="$PATH:/var/lib/rancher/k3s/data/current/bin/aux"
    last=
    for i in $(seq 400); do
      now="$(iptables-save -t nat 2> /dev/null | grep 'felis/felis-api:https' | grep -v '^:'; ip -4 neigh show dev cni0 2> /dev/null | grep -E 'FAILED|INCOMPLETE')"
      if [ "$now" != "$last" ]; then
        date '+== %T.%3N'
        echo "$now"
        k3s kubectl -n felis get pods -o wide --no-headers 2>&1 | grep -E '^felis-api|refused|unable' | tail -n 3
        last="$now"
      fi
      sleep 0.4
    done"""


def note_addresses():
    """Records which addresses the port of the website leads to in the first minutes after a machine came back."""
    def record():
        while ssh("true", 5) is None:
            time.sleep(1)
        with open(os.path.join(OUT, f"addresses-{int(time.time())}.txt"), "w") as out:
            subprocess.run(SSH + ["root@" + HOST, ADDRESSES], stdin=subprocess.DEVNULL, stdout=out, stderr=out)
    threading.Thread(target=record, daemon=True).start()


def machine_restarts(rnd):
    ssh("systemctl reboot", 20)
    time.sleep(20)
    note_addresses()


IN_THE_CLUSTER = ("desired", "name", "memory", "software")


def power_fails(rnd):
    """What the game wrote in the last minute and what the cluster stored in the last 40 seconds may be gone; everything else may not."""
    at_runner("bash", os.path.join(HERE, "vm.sh"), "off", MACHINE)
    with S.lock:
        for key, writes in S.cells.items():
            game = " whitelist " in key or " ban " in key
            if not game and not (key.split()[0] in SERVERS and key.split()[-1] in IN_THE_CLUSTER):
                continue
            for w in writes:
                if w["ok"] and w["end"] > time.time() - (60 if game else 40):
                    w["ok"] = None
        for key, chain in S.chains.items():
            for e in chain["edits"]:
                if key.endswith(" env") and e["ok"] and e["end"] > time.time() - 40:
                    e["ok"] = None
    time.sleep(rnd.uniform(3, 20))
    at_runner("bash", os.path.join(HERE, "vm.sh"), "start", MACHINE)
    time.sleep(15)
    note_addresses()


def disk_full(rnd):
    """The node refuses ordinary pods for five more minutes after the space is back."""
    ssh('fallocate -l "$(($(df --output=avail -B1 / | tail -1) - 200000000))" /var/lib/filler')
    time.sleep(rnd.uniform(60, 150))
    while ssh("rm -f /var/lib/filler; df -h / | tail -1") is None:
        time.sleep(3)
    with S.lock:
        S.troubles.insert(-1, {"what": "the disk was full", "parts": ("pods",), "start": time.time(), "end": time.time() + 400})


def processor_busy(rnd):
    ssh("for i in 1 2 3 4 5 6 7 8 9 10 11 12; do timeout 75 sh -c 'while :; do :; done' & done; wait", 150)


def cable_out(rnd):
    at_runner("bash", os.path.join(HERE, "vm.sh"), "unplug", MACHINE)
    time.sleep(rnd.uniform(10, 40))
    at_runner("bash", os.path.join(HERE, "vm.sh"), "plug", MACHINE)


def internet_away(rnd):
    rules = [["FORWARD", "-i", "br-lab", "!", "-o", "br-lab"]] + [["INPUT", "-i", "br-lab", "-p", kind, "--dport", port]
                                                                    for kind, port in (("tcp", "443"), ("tcp", "53"), ("udp", "53"))]
    for rule in rules:
        at_runner("iptables", "-I", *rule, "-j", "DROP")
    time.sleep(rnd.uniform(60, 120))
    for rule in rules:
        at_runner("iptables", "-D", *rule, "-j", "DROP")


def installed_again(rnd):
    """The documented command runs once more while everybody works."""
    done = subprocess.run(SSH + ["root@" + HOST, f"set -o pipefail; curl -fsSL {INSTALLER} | bash -s -- --dev"], capture_output=True, text=True, stdin=subprocess.DEVNULL)
    with open(os.path.join(OUT, f"install-during-{int(time.time())}.log"), "w") as f:
        f.write(done.stdout + done.stderr)
    if done.returncode:
        S.find("recovery", f"{clock()} the installer, run again during work, ended with {done.returncode}: {(done.stdout + done.stderr)[-700:]}")


def every_job_now(rnd):
    ssh("""for space in felis minecraft; do
        k3s kubectl -n $space get cronjobs -o jsonpath='{range .items[?(@.spec.suspend!=true)]}{.metadata.name}{"\\n"}{end}' |
          while read -r name; do k3s kubectl -n $space create job "$name-now-$(date +%s)" --from="cronjob/$name" < /dev/null; done
      done""")


TROUBLES = {f"{app} dies": (functools.partial(pod_dies, app), parts, 180) for app, parts in (
    ("felis-api", ("platform", "pods")), ("felis-operator", ("pods",)), ("felis-postgres", ("platform", "pods")), ("felis-velocity", ("pods", "proxy")),
    ("registry", ("pods",)), ("felis-artifacts", ("pods",)))} | {
    "coredns dies": (functools.partial(pod_dies, "coredns", space="kube-system"), ("platform",), 180),
    "the database is away": (database_away, ("platform", "pods"), 240),
    "k3s restarts": (cluster_restarts, ("platform", "pods"), 240),
    "k3s is away": (cluster_away, ("platform", "pods"), 300),
    "a game process dies": (game_dies, (), 420),
    "the machine restarts": (machine_restarts, EVERYTHING, 480),
    "the power fails": (power_fails, EVERYTHING, 480),
    "the disk is full": (disk_full, EVERYTHING, 720),
    "the processor is busy": (processor_busy, ("platform", "pods"), 120),
    "the cable is out": (cable_out, ("platform", "proxy"), 60),
    "the internet is away": (internet_away, (), 60),
    "the installer runs again": (installed_again, ("platform", "pods"), 300),
    "every scheduled job runs now": (every_job_now, (), 60),
}


def well():
    """The Owner is served from the database and the cluster, players get an answer, and every platform pod is ready."""
    owner = PEOPLE["owner"]
    if not all(owner.call("GET", path, timeout=10).ok for path in ("/me", "/fleet", "/servers/hub/status")):
        return False
    try:
        at_proxy(lambda g: g.listing("hub", 25565, 767))
    except (OSError, EOFError, ValueError, IndexError):
        return False
    short = ssh("k3s kubectl -n felis get deploy -o jsonpath='{range .items[*]}{.spec.replicas} {.status.readyReplicas}{\"\\n\"}{end}'", 30)
    return short is not None and all(line.split()[0] == "0" or line.split()[0] == line.split()[-1] and len(line.split()) == 2 for line in short.splitlines())


def recovered(back, secs):
    """Waits for three good looks in a row; reports it when they take longer than allowed, and gives up after another quarter of an hour."""
    start, good, late = time.time(), 0, False
    while good < 3 and time.time() < start + secs + 900:
        good = good + 1 if back() else 0
        time.sleep(1 if good else 3)
        if not late and good < 3 and time.time() > start + secs:
            late = True
            S.find("recovery", f"{clock()} not well {secs} s after: {S.troubles[-1]['what']}")
            dump_machine()
    if good < 3:
        S.find("recovery", f"{clock()} never well again after: {S.troubles[-1]['what']}")


def dump_machine():
    with open(os.path.join(HERE, "dump.sh")) as script, open(os.path.join(OUT, f"dump-trouble-{int(time.time())}.txt"), "w") as out:
        try:
            subprocess.run(SSH + ["root@" + HOST, "bash -s"], stdin=script, stdout=out, stderr=out, timeout=150)
        except subprocess.TimeoutExpired:
            pass


def keep_api_faults():
    """Saves the reasons felis-api logged for its answers with 500 before a new pod takes the log away."""
    found = ssh("grep -rhE 'unmapped error|panic' /var/log/pods/felis_felis-api-*/ | tail -n 200", 60)
    with open(os.path.join(OUT, "api-faults.txt"), "a") as f:
        f.write(f"after: {S.troubles[-1]['what']}\n{found or ''}")


def trouble(rnd):
    """One thing after the other goes wrong in random order; everything happens once before anything happens twice."""
    deck = []
    while S.left() > 120:
        time.sleep(rnd.uniform(25, 75))
        deck = deck or rnd.sample(sorted(TROUBLES), len(TROUBLES))
        what = deck.pop()
        work, parts, secs = TROUBLES[what]
        now = {"what": what, "parts": parts, "start": time.time(), "end": None}
        with S.lock:
            S.troubles.append(now)
        S.count("trouble: " + what)
        try:
            back = work(rnd)
            recovered(back or well, secs)
        finally:
            now["end"] = time.time()
            keep_api_faults()
            with open(os.path.join(OUT, "crowd-trouble.txt"), "a") as f:
                f.write(f"{clock(now['start'])} {now['what']}: well again after {now['end'] - now['start']:.0f} s\n")


# ---------------------------------------------------------------- phases

def save():
    os.makedirs(os.path.dirname(STATE), exist_ok=True)
    with open(STATE + ".new", "w") as f:
        json.dump({"mode": MODE, "people": {n: p.saved() for n, p in PEOPLE.items()}, "storm": S.saved()}, f)
    os.replace(STATE + ".new", STATE)


def load():
    global S, MODE
    with open(STATE) as f:
        kept = json.load(f)
    MODE, S = kept["mode"], Storm(kept["storm"])
    for name, p in kept["people"].items():
        PEOPLE[name] = Person(name, p["role"], p["uid"], p["cookies"], "", p["secret"])


def owner_session(name):
    p = Person(name, "owner")
    p.must("POST", "/auth/password/login", {"email": "owner", "password": OWNER_PASSWORD}, tries=12, codes=(429,))
    p.uid = p.must("GET", "/me")["user_id"]
    return p


def make_server(owner, name):
    body = {"name": name, "subdomain": name, "memory": "1Gi", "storage": "2Gi", "acceptEula": True, "software": {"type": "paper", "minecraftVersion": "26.3"}}
    owner.must("POST", "/servers", body, tries=200, codes=("runtime_unavailable", "software_metadata_unavailable"))
    owner.must("PATCH", "/servers/" + name, {"idleStopSeconds": 0, "displayName": name})
    owner.must("PUT", f"/servers/{name}/tags", {"tags": ["start"]})


def make_person(owner, name, role):
    p = Person(name, role)
    p.uid = owner.must("POST", "/users", {"username": name, "role": role})["id"]
    return p


def give_sign_in(owner, p):
    link = owner.must("POST", f"/users/{p.uid}/setup-link", {})
    p.must("POST", "/auth/setup/redeem", {"token": link["token"]}, tries=12, codes=(429,))
    p.secret = p.must("POST", "/account/totp/enroll/begin", {})["secret"]
    p.must("POST", "/account/totp/enroll/finish", {"code": totp(p.secret)})


def setup(mode):
    """The Owner, two administrators, eight ordinary users and nine servers in the wanted mode."""
    global MODE
    MODE = mode
    owner = PEOPLE["owner"] = owner_session("owner")
    PEOPLE["owner2"] = owner_session("owner2")
    now = owner.must("GET", "/settings/features")
    owner.must("PUT", "/settings/features", {k: now[k] for k in ("customImages", "allowSubmissions", "revision")} | {"mode": mode})
    now = owner.must("GET", "/settings/wake-policy")
    owner.must("PUT", "/settings/wake-policy", {"maxRunningServers": 3, "wakeCooldownSeconds": 5, "revision": now["revision"]})
    now = owner.must("GET", "/settings/api-tokens")
    owner.must("PUT", "/settings/api-tokens", {"enabled": True, "revision": now["revision"]})
    for name in SERVERS:
        make_server(owner, name)
    for name in ADMINS + PLAYERS:
        PEOPLE[name] = make_person(owner, name, "admin" if name in ADMINS else "user")
    for name in PLAYERS:
        owner.must("PUT", f"/users/{PEOPLE[name].uid}/quotas", {"max_servers": 20, "max_memory_mb": 60000, "max_storage_gb": 500})
    if mode == "community":
        for server, name in LEADS.items():
            owner.must("POST", f"/servers/{server}/assignment", {"user_id": PEOPLE[name].uid, "allow_over_quota": True})
    for server, roles in ACCESS.items():
        for name, rights in roles.items():
            if mode == "team" or LEADS[server] != name:
                role = "manager" if rights == MANAGE else "operator"
                owner.must("PUT", f"/servers/{server}/collaborators/{PEOPLE[name].uid}", {"role": role})
    owner.must("PUT", "/servers/yew/protection", {"protected": True})
    for name in ADMINS + PLAYERS:
        give_sign_in(owner, PEOPLE[name])
    save()
    print(f"seed {SEED}, {mode} mode, {len(SERVERS)} servers, {len(PEOPLE) - 1} people")


def wait_phase(me, server, phase, secs):
    until, view = time.time() + secs, None
    while time.time() < until:
        a = me.call("GET", f"/servers/{server}/status")
        view = a.data if a.ok else {"phase": str(a)}
        if view.get("phase") == phase and (phase != "Running" or view.get("ready")):
            return None
        time.sleep(2)
    return f"{server} did not become {phase} within {secs} s: {json.dumps(view)[:500]}"


def start_server(me, server, secs=480):
    me.must("POST", f"/servers/{server}/wake", tries=30, codes=("cooldown", "at_capacity", "maintenance_in_progress", "conflict"))
    return wait_phase(me, server, "Running", secs)


def stop_server(me, server, secs=180):
    me.must("POST", f"/servers/{server}/stop", tries=10, codes=("maintenance_in_progress", "conflict"))
    return wait_phase(me, server, "Stopped", secs)


def together(work, names):
    """Runs work(name) for all names at once and gives back every problem."""
    problems = []

    def one(name):
        try:
            found = work(name)
        except SystemExit as err:
            found = str(err)
        except Exception:
            found = traceback.format_exc()
        if found:
            problems.append(f"{name}: {found}")

    threads = [threading.Thread(target=one, args=(name,)) for name in names]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    return problems


def stop_or_exit(problems):
    if problems:
        sys.exit("\n".join(problems))


def put_text(owner, server, path, content):
    data = content.encode()
    owner.must("PUT", f"/servers/{server}/file?path={quote(path)}", {"content": base64.b64encode(data).decode(), "content_sha256": sha(data)},
               tries=20, codes=("server_transitioning", "maintenance_in_progress", "too_many_file_ops", "files_no_room"))


def seed_files(owner, server):
    """Players the game already knows and the files the storm works on."""
    known = [{"name": n, "uuid": str(offline_uuid(n)), "expiresOn": "2099-01-01 00:00:00 +0000"} for n in GUESTS]
    owner.must("POST", f"/servers/{server}/files/mkdir?path=crowd", tries=20, codes=("server_transitioning", "maintenance_in_progress", "too_many_file_ops"))
    put_text(owner, server, "usercache.json", json.dumps(known))
    put_text(owner, server, "crowd/notes.txt", "start\n")
    for n in range(3):
        put_text(owner, server, f"crowd/up-{n}.txt", f"start {server} {n}\n")


def ready():
    """First starts in waves of three; hub, isle and fern run at the end."""
    load()
    owner = PEOPLE["owner"]

    def first(server):
        return start_server(owner, server) or stop_server(owner, server) or seed_files(owner, server)

    stop_or_exit(together(first, RUNNING))
    stop_or_exit(together(first, ("oak", "ash", "elm")))
    stop_or_exit(together(lambda s: start_server(owner, s), RUNNING))
    print("hub, isle and fern run; oak, ash, elm, fir, bay and yew are stopped")


def loop(name, work, rnd):
    def run():
        while S.left() > 0:
            try:
                work(rnd)
            except Exception:
                S.find("scenario", f"{name}: {traceback.format_exc()}")
                time.sleep(2)
            time.sleep(rnd.uniform(0.3, 1.6))
    return threading.Thread(target=run, name=name, daemon=True)


def evaluate():
    """Holds everything read during the storm against the accepted writes."""
    for key, value, start, end, who in S.reads:
        if key in S.cells and (why := explain(S.cells[key], value, start, end)):
            S.find("updates", f"{clock(start)} {who} read {key} = {value}: {why}")
    for server, start, end, line in S.uncertain:
        if not S.shaken(start - 5, end) and not any(down[0] - 5 <= end and start <= down[1] + 120 for down in S.downs[server]):
            S.find("uncertain", line)
    S.stats["values read"] = len(S.reads)


def storm(minutes, weather="calm"):
    load()
    before, missing = snapshot(PEOPLE["owner"])
    stop_or_exit(missing)
    for key, (value, _) in before.items():
        if key.endswith((" notes", " env")) or key == "branding":
            S.chains[key] = {"first": value, "edits": []}
        else:
            S.cells[key].append({"value": value, "start": 0, "end": 0, "ok": True, "who": "before the storm", "soft": False})
    S.began = time.time()
    S.end = S.began + 60 * float(minutes)
    print(f"seed {SEED}, {MODE} mode, from {clock()} to {clock(S.end)}", flush=True)
    with open(os.path.join(OUT, "crowd-requests.jsonl"), "a", buffering=1 << 16) as S.log:
        crews = [loop(n, lambda rnd, me=PEOPLE[n]: step(me, rnd), random.Random(f"{SEED}:{n}"))
                 for n in ("owner", "owner2", "ada", "abe", "mia", "max", "oli", "ona", "una", "uwe")]
        crews += [loop(f.__name__, f, random.Random(f"{SEED}:{f.__name__}")) for f in (comings_and_goings, signed_out, keys, owner_rounds, observe, ping_proxy)]
        patience = 420
        if weather == "trouble":
            S.scale, patience = max(1.01, float(minutes) / 20), 1500
            crews += [loop("trouble", trouble, random.Random(f"{SEED}:trouble"))]
        for t in crews:
            t.start()
        for t in crews:
            t.join(max(1, S.end + patience - time.time()))
            if t.is_alive():
                S.find("slow", f"{t.name} still waited for an answer {patience // 60} minutes after the storm")
        with S.lock:
            log, S.log = S.log, None
            log.flush()
    with S.lock:
        S.end = time.time()
        evaluate()
        enough()
        save()
        with open(os.path.join(OUT, "crowd-storm.json"), "w") as f:
            json.dump({"stats": dict(sorted(S.stats.items())), "peaks": S.peaks, "findings": S.findings}, f, indent=1)
        print(summary())


def enough():
    """The storm proves nothing unless every kind of work went through at least once."""
    wanted = ["start", "stop", "kill", "restart", "command", "whitelist", "ban", "tags", "name", "memory", "startup", "properties", "notes", "upload",
              "new file", "move", "delete", "pack", "unpack", "schedule new", "schedule change", "schedule run", "schedule delete", "backup", "restore",
              "export", "download", "stream", "role", "quota", "software", "protect", "retire", "retire cancel", "key new", "key revoke", "sessions", "mode"]
    wanted += ["assign"] if MODE == "community" else []
    if S.scale > 1:
        wanted += ["person new", "person rename", "person role", "person off", "person on", "person delete", "brand", "server new", "server delete"]
        for what in TROUBLES:
            if not S.stats["trouble: " + what]:
                S.find("real", f"it never happened: {what}")
    for op in wanted:
        if not S.stats[op + ": accepted"]:
            S.find("real", f"no '{op}' was accepted; refused {S.stats[op + ': refused']} times, open {S.stats[op + ': open']} times")
    accepted = sum(e["ok"] is True for e in S.expected)
    share = S.stats["requests on hub"] / max(1, S.stats["requests"])
    S.stats["accepted changes"], S.stats["share of hub in %"] = accepted, round(100 * share)
    for name, got, least in (("requests", S.stats["requests"], 1500), ("accepted changes", accepted, 400), ("probes refused", S.stats["probe: refused"], 60),
                             ("withdrawals", S.stats["withdrawals"], 10), ("streams cut", S.stats["streams cut"] + S.stats["streams kept"], 2),
                             ("pings", S.stats["pings"], 300), ("samples", S.stats["samples"], 20), ("values read", S.stats["values read"], 300)):
        if got < least:
            S.find("real", f"only {got} {name}, at least {least} are needed")
    for name in ("felis-api", "felis-operator", "felis-postgres", "felis-velocity", "node-available"):
        if name not in S.peaks:
            S.find("real", f"the memory use of {name} was never recorded")
    if not 0.35 <= share <= 0.65 and S.scale == 1:
        S.find("real", f"{share:.0%} of the requests went to hub, about half were planned")


def summary():
    top = {k: v for k, v in S.stats.items() if ":" not in k and not k.startswith("answer")}
    busy = {k: v for k, v in sorted(S.stats.items()) if k.startswith("answer")}
    return f"{top}\npeak memory in Mi (lowest for node-available): {S.peaks}\nrefusals: {busy}"


def verdict(*topics):
    load()
    if not S.expected:
        sys.exit("the storm left no report")
    found = [f"[{topic}] {line}" for topic in topics for line in S.findings.get(topic, [])]
    print("\n".join(line[:600] for line in found[-20:]))
    if found:
        sys.exit(f"{len(found)} in all")
    print("nothing found")


def report():
    load()
    print(summary())
    for line in S.findings.get("elsewhere", [])[:5]:
        print("answer of an outside service:", line)
    for topic in ("rough in trouble", "failed in trouble", "lost in trouble"):
        lines = S.findings.get(topic, [])
        print(f"{topic}: {len(lines)}")
        for line in lines[:8]:
            print("   ", line[:400])


def came_and_went():
    """Every server deleted during the storm is gone with its volume and its claim, and every other new one starts."""
    load()
    owner = PEOPLE["owner"]
    ssh("k3s kubectl -n minecraft create job storm-reaper --from=cronjob/felis-reaper")
    gone, kept = [m["name"] for m in S.made if m["state"] == "deleted"], [m["name"] for m in S.made if m["state"] == "made"]
    until, left = time.time() + 1500, gone
    while left and time.time() < until:
        time.sleep(10)
        left = [s for s in gone if owner.call("GET", f"/servers/{s}/status").status != 404]
    volumes = (ssh("k3s kubectl -n minecraft get pvc -o name") or "no answer").split()
    problems = [f"{s} was deleted and is still there" for s in left]
    problems += [f"{s} was deleted and its volume {v} is still there" for s in gone for v in volumes if re.search(rf"[/-]{s}(-|$)", v)]
    if kept:
        problems += together(lambda s: stop_server(owner, s), [s for s in SERVERS if s not in S.gone])
    for at in range(0, len(kept), 3):
        problems += together(lambda s: start_server(owner, s) or stop_server(owner, s), kept[at:at + 3])
    print(f"{len(gone)} servers were deleted, {len(kept)} new ones kept")
    stop_or_exit(problems)


def unsettled(owner):
    problems = []
    for server in SERVERS:
        if server in S.gone:
            continue
        a = owner.call("GET", f"/servers/{server}/status")
        v = a.data if a.ok else {}
        if not a.ok:
            problems.append(str(a))
        elif v.get("retiring") or (v.get("phase"), v.get("desiredState")) not in (("Running", "Running"), ("Stopped", "Stopped")) or bool(v.get("ready")) != (v.get("phase") == "Running"):
            problems.append(f"{server}: phase {v.get('phase')}, wanted {v.get('desiredState')}, ready {v.get('ready')}, retiring {v.get('retiring')}")
        a = owner.call("GET", f"/servers/{server}/jobs")
        for job in a.data.get("jobs") or [] if a.ok else [{"state": str(a)}]:
            if job["state"] not in ("succeeded", "failed") or job.get("then_restore") == "pending":
                problems.append(f"{server}: job {json.dumps(job)[:300]}")
        a = owner.call("GET", f"/servers/{server}/files/ops")
        for op in a.data.get("ops") or [] if a.ok else [{"state": str(a)}]:
            if op["state"] not in ("succeeded", "failed"):
                problems.append(f"{server}: file operation {json.dumps(op)[:300]}")
    return problems


def settle(secs="600"):
    load()
    start = time.time()
    while problems := unsettled(PEOPLE["owner"]):
        if time.time() - start > float(secs):
            sys.exit(f"after {secs} s:\n" + "\n".join(problems))
        time.sleep(5)
    print(f"settled {time.time() - S.end:.0f} s after the storm")


def silent_failures():
    """A backup, restore or export that failed says why."""
    load()
    bad = []
    for server in SERVERS:
        if server not in S.gone:
            for job in PEOPLE["owner"].must("GET", f"/servers/{server}/jobs").get("jobs") or []:
                if job["state"] == "failed":
                    print(server, json.dumps(job)[:400])
                    bad += [f"{server}: {job['name']} failed without a reason"] if NO_REASON.fullmatch(job.get("message", "").strip()) else []
    stop_or_exit(bad)


def locks(secs="180"):
    """No lock annotation and no unfinished job of a server is left."""
    load()
    until, left = time.time() + float(secs), ["the cluster did not answer"]
    while time.time() < until:
        seen = ssh("k3s kubectl -n minecraft get minecraftservers,jobs -o json", 60)
        if seen:
            left = []
            for item in json.loads(seen)["items"]:
                meta = item["metadata"]
                if item["kind"] == "MinecraftServer":
                    left += [f"{meta['name']}: {k} = {v[:200]}" for k, v in (meta.get("annotations") or {}).items() if k in LOCKS]
                elif item.get("status", {}).get("active") and "felis.lolicon.best/server" in (meta.get("labels") or {}):
                    left.append(f"job {meta['name']} still runs")
            if not left:
                return print("no lock is left")
        time.sleep(5)
    sys.exit("\n".join(left))


def complete(owner):
    """The backups listed as complete, by their id."""
    return {b["id"]: b for b in owner.must("GET", "/backups?limit=100").get("backups") or [] if b.get("status") == "present"}


def readback():
    """Everything is what the last accepted write made it."""
    load()
    owner = PEOPLE["owner"]
    now, bad = snapshot(owner)
    for key, (value, a) in now.items():
        if key in S.chains:
            bad += chain_faults(key, S.chains[key], value)
        elif why := explain(S.cells[key], value, a.start, a.end):
            bad.append(f"{key} = {value}: {why}")
    for key in S.chains:
        if key not in now:
            bad += chain_faults(key, S.chains[key], None)
    if MODE == "community" and "elm owner" not in now:
        bad.append("elm belongs to neither una nor uwe")
    for server in FILED:
        a = patiently(owner, f"/servers/{server}/schedules")
        if not a.ok:
            bad.append(str(a))
            continue
        rows = {str(r["id"]): r["label"] for r in a.data.get("schedules") or []}
        for key in [k for k in S.cells if k.startswith(f"{server} schedule ")]:
            label = rows.pop(key.rsplit(" ", 1)[1], "-")
            if why := explain(S.cells[key], label, a.start, a.end):
                bad.append(f"{key} = {label}: {why}")
        bad += [f"{server} has a schedule no accepted request made: {label}" for label in rows.values()]
        a = patiently(owner, f"/servers/{server}/files?path=crowd")
        if not a.ok:
            bad.append(str(a))
            continue
        there ={e["name"] for e in a.data.get("entries") or []}
        for key, state in S.files.items():
            where, path = key.split(" ", 1)
            if where == server and path.count("/") == 1 and state != "open" and not a.data.get("truncated") and (path.split("/")[1] in there) != (state == "present"):
                bad.append(f"{server}: {path} should be {state}")
        bad += [f"{server}: a refused write left {name}" for name in there if name.startswith("leak")]
    stored = complete(owner)
    bad +=[f"backup {b} was deleted and is still listed as complete" for b in S.dropped if b in stored]
    names = {u["username"] for u in owner.must("GET", "/users?limit=100").get("users") or []}
    bad += [f"a refused request created the user {n}" for n in names if n.startswith("leak")]
    if not set(ADMINS + PLAYERS) <= names:
        bad.append(f"the user list lacks {sorted(set(ADMINS + PLAYERS) - names)}")
    stop_or_exit(bad[:40])
    print(f"{len(now)} values, {len(S.files)} files and {sum(' schedule ' in k for k in S.cells)} schedules are as the accepted writes left them")


def audit_log():
    """Every accepted change is there with its author; a refused request left no entry of success."""
    load()
    owner, entries, cursor = PEOPLE["owner"], collections.defaultdict(list), ""
    since = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(S.began - 30))
    while True:
        page = owner.must("GET", f"/platform/audit?since={quote(since)}&limit=200&cursor={quote(cursor)}" if cursor else f"/platform/audit?since={quote(since)}&limit=200")
        for e in page["entries"]:
            entries[e.get("request_id")].append((e["action"], e.get("actor_user_id")))
        cursor = page.get("next_cursor") or ""
        if not cursor:
            break
    bad, accepted = [], 0
    for want in S.expected:
        seen = entries.get(want["rid"], [])
        hit = [uid for action, uid in seen if action in want["actions"]]
        if want["ok"]:
            accepted += 1
            if not hit:
                bad.append(f"no {'/'.join(want['actions'])} for {want['what'][:300]}")
            elif want["uid"] not in hit:
                bad.append(f"another author for {want['what'][:300]}")
        elif want["ok"] is False and want["strict"] and hit:
            bad.append(f"logged as done although refused: {want['what'][:300]}")
    if bad:
        sys.exit("\n".join(bad[:20]) + f"\n{len(bad)} of {len(S.expected)} requests")
    print(f"{accepted} accepted changes, all logged with their author")


JOINING = threading.Lock()


def join_game(server, secret):
    """The proxy takes the login up and the server lets the forwarded player in."""
    answer = ""
    for _ in range(5):
        with JOINING:
            time.sleep(4)
            try:
                answer = at_proxy(lambda g: g.login(HOST, 25565, 767, "CrowdGuest"))
            except (OSError, EOFError) as err:
                answer = f"no answer: {err}"
        if answer == "encryption":
            break
    if answer != "encryption":
        return f"the proxy answered the login with: {answer}"
    ip = (ssh(f"k3s kubectl -n minecraft get pod {server}-0 -o jsonpath='{{.status.podIP}}'") or "").strip()
    if not ip:
        return "the pod has no address"
    for _ in range(5):
        try:
            protocol = at_pod(ip, lambda g: g.listing(server, 25565, -1))["version"]["protocol"]
            answer = at_pod(ip, lambda g: g.login(server, 25565, protocol, "CrowdGuest", secret))
        except (OSError, EOFError, ValueError, KeyError, zlib.error) as err:
            answer = f"no answer: {type(err).__name__} {err}"
        if answer == "joined":
            return None
        time.sleep(5)
    return f"the server answered the login with: {answer}"


def cycle():
    """Every server starts, lets a player in, stops, and takes a file write afterwards."""
    load()
    owner = PEOPLE["owner"]
    names = [s for s in SERVERS if s not in S.gone]
    secret = base64.b64decode(ssh("k3s kubectl -n felis get secret felis-forwarding-secret -o jsonpath='{.data.secret}'") or "")
    stop_or_exit([] if secret else ["the forwarding secret cannot be read"])
    owner.must("PATCH", "/servers/bay", {"software": {"type": "paper", "minecraftVersion": "26.3"}, "confirmSoftwareChange": True}, tries=12,
               codes=("software_metadata_unavailable", "runtime_unavailable"))
    stop_or_exit(together(lambda s: stop_server(owner, s), names))

    def one(server):
        start = time.time()
        if problem := start_server(owner, server):
            return problem
        up = time.time()
        problem = join_game(server, secret)
        problem = stop_server(owner, server) or problem
        put_text(owner, server, "crowd-after.txt", "after\n")
        print(f"{server}: started in {up - start:.0f} s, {problem or 'joined, stopped and written to'}")
        return problem

    problems = []
    for at in range(0, len(names), 3):
        problems += together(one, names[at:at + 3])
    stop_or_exit(problems)


def restore_one(owner, backup):
    server = backup["server_name"]
    # Every restore of a server has the same job name.
    before = {(j["name"], j.get("started_at")) for j in owner.must("GET", f"/servers/{server}/jobs").get("jobs") or []}
    owner.must("POST", f"/servers/{server}/restore-backup", {"backup_id": backup["id"], "safety_snapshot": False}, tries=24,
               codes=("maintenance_in_progress", "restore_in_progress", "not_stopped"))
    until, job = time.time() + 420, None
    while time.time() < until and (job is None or job["state"] not in ("succeeded", "failed")):
        time.sleep(3)
        jobs = owner.must("GET", f"/servers/{server}/jobs", tries=5, codes=(0,)).get("jobs") or []
        job = next((j for j in jobs if j["kind"] == "restore" and (j["name"], j.get("started_at")) not in before), None)
    if job is None or job["state"] != "succeeded":
        return f"backup {backup['id']} was not restored: {json.dumps(job)}"
    if server == "ash":
        a = patiently(owner, "/servers/ash/file?path=crowd%2Fup-0.txt")
        return None if a.ok and a.data["sha256"] == sha(b"start ash 0\n") else f"backup {backup['id']} of ash came back without its file: {a}"
    at = datetime.datetime.fromisoformat(backup["created_at"]).timestamp()
    asked = max((b["start"] for b in S.backups if b["server"] == server and b["start"] <= at + 5), default=at - 60)
    for n in range(3):
        a = patiently(owner, f"/servers/{server}/file?path={quote(f'crowd/up-{n}.txt')}")
        if not a.ok:
            return f"backup {backup['id']}: {a}"
        if why := explain(S.cells[f"{server} up-{n}"], a.data["sha256"], asked, max(at, asked) + 240):
            return f"backup {backup['id']} of {server} brought back a file that was not there at {clock(asked)}: {why}"
    return None


def restores():
    """Every backup marked complete is restored, then the restored servers start again."""
    load()
    owner, groups = PEOPLE["owner"], collections.defaultdict(list)
    for b in complete(owner).values():
        if b["server_name"] in SERVERS and b["server_name"] not in S.gone:
            groups[b["server_name"]].append(b)
    stop_or_exit([] if groups else ["no backup is marked complete"])
    until, done = time.time() + 1200, []

    def one(server):
        for b in sorted(groups[server], key=lambda b: b["created_at"]):
            if b.get("corrupt"):
                return f"backup {b['id']} is marked complete and damaged"
            if time.time() > until:
                return "ran out of time before all backups were restored"
            if b["id"] not in complete(owner):
                if sum(o["reason"] == b["reason"] for o in groups[server]) <= 3:
                    return f"backup {b['id']} is gone, although at least three of its kind are kept"
                print(f"backup {b['id']} of {server} was one too many and is gone")
                continue
            if problem := restore_one(owner, b):
                return problem
            done.append(b["id"])
        return None

    problems = together(one, sorted(groups))
    print(f"{len(done)} of {sum(map(len, groups.values()))} backups restored")
    problems += [] if done else ["no backup was restored"]
    problems += together(lambda s: start_server(owner, s), sorted(groups)[:3])
    stop_or_exit(problems)


if __name__ == "__main__":
    phases = {f.__name__: f for f in (setup, ready, storm, verdict, report, settle, silent_failures, locks, readback, audit_log, came_and_went, cycle, restores)}
    phases[sys.argv[1]](*sys.argv[2:])
