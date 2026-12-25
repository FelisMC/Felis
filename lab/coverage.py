#!/usr/bin/env python3
"""coverage.py PHASE [ARGS]: the ledger that proves every operation of the API contract in both platform modes; the phases share HUNT_ROOT."""
import atexit
import base64
import collections
import contextlib
import datetime
import email
import email.policy
import fnmatch
import functools
import gzip
import hashlib
import hmac
import http.client
import http.server
import io
import itertools
import json
import os
import re
import secrets
import shlex
import shutil
import socketserver
import ssl
import struct
import subprocess
import sys
import tarfile
import threading
import time
import traceback
import urllib.parse
import uuid
import zlib

ROOT = os.environ["HUNT_ROOT"]
OUT = os.environ["COVERAGE_OUT"]
ADDR = os.environ["COVERAGE_ADDR"]
RUNNER = os.environ["COVERAGE_RUNNER"]
SSH = shlex.split(os.environ["COVERAGE_SSH"]) + ["root@" + ADDR]
PLAYER_SITE = "console.play.test:30443"
STAFF_SITE = "op.console.play.test:30443"
API = "/api/v1"
BARE = ("/api/", "/healthz", "/readyz", "/metrics", "/session/")
METHODS = ("get", "post", "put", "patch", "delete")
OWNER_PASSWORD = "Tr0ub4dor&Horse#2026"
MODES = ("community", "team")
TLS = ssl._create_unverified_context()

STATE = os.path.join(ROOT, "coverage.json")
CONTRACT = os.path.join(ROOT, "contract.json")
COMMANDS = os.path.join(ROOT, "commands.txt")
PODS = os.path.join(ROOT, "pods.json")
MAIL = os.path.join(ROOT, "mail")
LEDGER = os.path.join(OUT, "coverage-ledger.jsonl")
FAULTS = os.path.join(OUT, "coverage-faults.jsonl")
DIRECT = os.path.join(OUT, "coverage-commands.txt")

GAME = "cov-run"
PLAYER = "CovGuest"
ABSENT = -1


# ---------------------------------------------------------------- state

def load(path, default):
    try:
        with open(path) as f:
            return json.load(f)
    except FileNotFoundError:
        return default


def lines_of(path):
    if not os.path.exists(path):
        return []
    with open(path) as f:
        return [json.loads(line) for line in f]


S = load(STATE, {"users": {}, "sessions": {}, "totp": {}, "steps": {}, "keys": {}, "uuids": {}, "tokens": {}, "staff": [], "done": [], "builds": {}})
RUN = {"phase": "", "mode": "", "group": ""}


def keep():
    part = STATE + ".part"
    with os.fdopen(os.open(part, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "w") as f:
        json.dump(S, f)
    os.replace(part, STATE)


def append(path, row):
    with open(path, "a") as f:
        f.write(json.dumps(row) + "\n")


FOUND = {}


def fault(kind, op, who, what):
    print(f"  FAULT {kind}: {op} {who}: {what}", flush=True)
    row = FOUND.setdefault((kind, op, what), {"mode": RUN["mode"], "group": RUN["group"], "kind": kind, "op": op, "who": [], "what": what})
    if who not in row["who"]:
        row["who"].append(who)


def flush_faults():
    for row in FOUND.values():
        append(FAULTS, row)
    FOUND.clear()


# ---------------------------------------------------------------- the contract

def is_kind(value, kind):
    return {
        "object": isinstance(value, dict),
        "array": isinstance(value, list),
        "string": isinstance(value, str),
        "boolean": isinstance(value, bool),
        "integer": isinstance(value, int) and not isinstance(value, bool) or isinstance(value, float) and value.is_integer(),
        "number": isinstance(value, (int, float)) and not isinstance(value, bool),
        "null": value is None,
    }[kind]


class Contract:
    def __init__(self):
        with open(CONTRACT) as f:
            self.doc = json.load(f)
        self.common = self.doc.get("x-felis-common-responses", [])
        self.ops, self.by_method = {}, collections.defaultdict(list)
        for path, item in self.doc["paths"].items():
            for method in METHODS:
                if method in item:
                    spec = dict(item[method])
                    spec["parameters"] = item.get("parameters", []) + spec.get("parameters", [])
                    op = f"{method.upper()} {path}"
                    self.ops[op] = spec
                    self.by_method[method.upper()].append((op, path.split("/")))

    def find(self, method, path):
        """The operation that serves a concrete path, literal segments first, and its path values."""
        parts, best = path.split("/"), None
        for op, wanted in self.by_method[method]:
            if len(wanted) == len(parts) and all(w == p or w.startswith("{") for w, p in zip(wanted, parts)):
                literal = [w == p for w, p in zip(wanted, parts)]
                if best is None or literal > best[0]:
                    best = literal, op, {w[1:-1]: urllib.parse.unquote(p) for w, p in zip(wanted, parts) if w.startswith("{")}
        return best[1:] if best else (None, {})

    def deref(self, node):
        while isinstance(node, dict) and "$ref" in node:
            target = self.doc
            for part in node["$ref"][2:].split("/"):
                target = target[part.replace("~1", "/").replace("~0", "~")]
            node = {**target, **{k: v for k, v in node.items() if k != "$ref"}}
        return node

    def outside(self, op):
        return "external" in self.ops[op]["x-felis-face"]

    def inside(self, op):
        return "internal" in self.ops[op]["x-felis-face"]

    def takes(self, op, scheme):
        return any(scheme in entry for entry in self.ops[op].get("security", []))

    def media(self, op):
        return list(self.deref(self.ops[op].get("requestBody", {})).get("content", {}))

    def wants_digest(self, op):
        return any(self.deref(p).get("name") == "Content-Digest" for p in self.ops[op]["parameters"])

    def fields(self, op):
        schema = self.deref(self.deref(self.ops[op]["requestBody"])["content"]["application/json"]["schema"])
        return {name for part_ in [schema, *map(self.deref, schema.get("allOf", []))] for name in part_.get("properties", {})}

    def applies(self, when, op):
        session = self.takes(op, "sessionCookie")
        return {
            "any": True,
            "internal": self.takes(op, "serviceToken"),
            "session": session,
            "setup-locked": session and not self.ops[op].get("x-felis-setup-allowed"),
            "json-body": "application/json" in self.media(op),
        }[when]

    def response(self, op, status, code):
        """What the contract says about this answer, or None when it does not list it."""
        listed = self.ops[op]["responses"]
        for key in (str(status), f"{status // 100}XX", "default"):
            if key in listed:
                return self.deref(listed[key])
        for rule in self.common:
            if rule["status"] == status and rule.get("code", code) == code and self.applies(rule["when"], op):
                return self.deref(rule["response"])
        return None

    def wrong(self, response, answer):
        content = response.get("content", {})
        if not content or answer.status == 304:
            return
        kind = next((k for k in content if fnmatch.fnmatch(answer.kind, k)), None)
        if kind is None:
            yield f"{answer.status} comes as {answer.kind}, documented as {', '.join(content)}"
        elif kind == "application/json":
            for fault_ in self.mismatch(content[kind].get("schema", {}), answer.data, "body"):
                yield f"{answer.status}: {fault_}"

    def mismatch(self, schema, value, at):
        schema = self.deref(schema)
        if not isinstance(schema, dict) or value is None and schema.get("nullable"):
            return
        for part in schema.get("allOf", []):
            yield from self.mismatch(part, value, at)
        for word in ("anyOf", "oneOf"):
            if word in schema and all(any(True for _ in self.mismatch(part, value, at)) for part in schema[word]):
                yield f"{at} fits none of its documented alternatives"
        kinds = schema.get("type", [])
        kinds = [kinds] if isinstance(kinds, str) else kinds
        if value is None and "null" in kinds:
            return
        if kinds and not any(is_kind(value, kind) for kind in kinds):
            yield f"{at} is {json.dumps(value)[:60]}, documented as {' or '.join(kinds)}"
            return
        if "enum" in schema and value not in schema["enum"]:
            yield f"{at} is {json.dumps(value)[:60]}, which is none of the documented values"
        if "const" in schema and value != schema["const"]:
            yield f"{at} is {json.dumps(value)[:60]}, documented as {json.dumps(schema['const'])}"
        if isinstance(value, dict):
            known, others = schema.get("properties", {}), schema.get("additionalProperties")
            for name in schema.get("required", []):
                if name not in value:
                    yield f"{at}.{name} is missing"
            for name, item in value.items():
                if name in known:
                    yield from self.mismatch(known[name], item, f"{at}.{name}")
                elif others is False:
                    yield f"{at}.{name} is not documented"
                elif isinstance(others, dict):
                    yield from self.mismatch(others, item, f"{at}.*")
        if isinstance(value, list) and "items" in schema:
            for item in value[:50]:
                yield from self.mismatch(schema["items"], item, f"{at}[]")


@functools.lru_cache(None)
def contract():
    return Contract()


def as_json(path):
    if shutil.which("yq"):
        done = subprocess.run(["yq", "-o=json", "explode(.)", path], capture_output=True, text=True)
        if done.returncode == 0:
            return json.loads(done.stdout)
        print(done.stderr.strip())
    import yaml
    with open(path) as f:
        return json.loads(json.dumps(yaml.safe_load(f), default=str))


def read_contract(path):
    doc = as_json(path)
    with open(CONTRACT, "w") as f:
        json.dump(doc, f)
    ops = contract().ops
    print(f"{len(ops)} operations on {len(doc['paths'])} paths")
    if len(ops) < 200:
        sys.exit("that is not the whole contract")


# ---------------------------------------------------------------- calls

class Answer:
    def __init__(self, status, headers=None, body=b"", size=0, why=""):
        self.status, self.headers, self.body, self.size, self.why = status, headers, body, size, why

    @property
    def ok(self):
        return 200 <= self.status < 300

    @property
    def kind(self):
        return self.headers.get_content_type() if self.headers is not None else ""

    @functools.cached_property
    def data(self):
        try:
            return json.loads(self.body)
        except ValueError:
            return {}

    @property
    def error(self):
        found = self.data.get("error") if isinstance(self.data, dict) else None
        return found if isinstance(found, dict) else {}

    @property
    def code(self):
        return self.error.get("code", "")

    @property
    def session(self):
        found = re.search(r"__Host-felis_session=([^;]+)", "; ".join(self.headers.get_all("Set-Cookie") or []))
        return found and found[1]

    def __str__(self):
        return " ".join(filter(None, (str(self.status), self.code, self.error.get("message", "")[:200], self.why)))


class Line:
    """A keep-alive connection to one face of felis-api."""

    def __init__(self, face):
        self.face, self.conn = face, None

    def close(self):
        if self.conn is not None:
            self.conn.close()
        self.conn = None

    def dial(self):
        if self.face == "external":
            return http.client.HTTPSConnection(ADDR, 30443, context=TLS, timeout=180)
        return http.client.HTTPConnection("127.0.0.1", tunnel(), timeout=180)

    def call(self, method, url, headers, data):
        while True:
            reused = self.conn is not None
            if not reused:
                self.conn = self.dial()
            try:
                self.conn.request(method, url, body=data, headers=headers)
                res = self.conn.getresponse()
                break
            except (http.client.HTTPException, OSError) as err:
                self.close()
                if not reused or isinstance(err, TimeoutError):
                    return Answer(0, why=f"{type(err).__name__}: {err}")
        if res.headers.get_content_type() == "text/event-stream":
            return self.glance(res)
        body, size = bytearray(), 0
        try:
            while chunk := res.read(1 << 20):
                size += len(chunk)
                body += chunk[:max(0, (4 << 20) - len(body))]
        except (http.client.HTTPException, OSError) as err:
            self.close()
            return Answer(0, why=f"{res.status} broke off after {size} bytes: {err}")
        return Answer(res.status, res.headers, bytes(body), size)

    def glance(self, res):
        """An event stream never ends, so the first lines are enough."""
        if self.conn.sock:
            self.conn.sock.settimeout(5)
        try:
            body = res.read1(65536)
        except OSError:
            body = b""
        self.close()
        return Answer(res.status, res.headers, body, len(body))


LINES = {}
TUNNEL = {"process": None, "port": 18081}
Visitor = collections.namedtuple("Visitor", "name session site")


def tunnel():
    """The local port that leads to the internal face through the node."""
    if TUNNEL["process"] is None or TUNNEL["process"].poll() is not None:
        target = kubectl("-n felis get service felis-api-internal -o jsonpath={.spec.clusterIP}")
        TUNNEL["process"] = subprocess.Popen(
            SSH[:-1] + ["-N", "-L", f"127.0.0.1:{TUNNEL['port']}:{target}:8081", SSH[-1]], stdin=subprocess.DEVNULL)
        atexit.register(TUNNEL["process"].kill)
        time.sleep(3)
    return TUNNEL["port"]


def host(command, timeout=120):
    done = subprocess.run(SSH + [command], capture_output=True, text=True, timeout=timeout, stdin=subprocess.DEVNULL)
    if done.returncode:
        raise RuntimeError(f"{command[:120]} ended with {done.returncode}: {done.stderr.strip()[:300]}")
    return done.stdout


def kubectl(args, **more):
    return host("k3s kubectl " + args, **more)


# Who calls: anon has no credentials, *_key is an API key, *_akey one with administrator scope, *_ph an administrator's session on the player address, own_op a player's session on the operator address.
ACTORS = ("anon", "none", "own", "mgr", "opr", "adm", "adm2", "owner", "dis", "half", "adm_key", "adm_akey", "own_key", "owner_key", "owner_akey",
          "owner_ph", "own_op")
KEYS = {"adm_key": ("adm", False), "adm_akey": ("adm", True), "own_key": ("own", False), "owner_key": ("owner", False), "owner_akey": ("owner", True)}
ALIASES = {"owner_ph": "owner", "own_op": "own"}
STAFF_SIDE = ("owner", "adm_akey", "owner_akey", "own_op")


def site_of(who):
    return STAFF_SITE if who in STAFF_SIDE or who in S["staff"] else PLAYER_SITE


def credential(token):
    if not token:
        return {}
    if token.startswith("felis_pat_"):
        return {"Authorization": "Bearer " + token}
    return {"Cookie": "__Host-felis_session=" + token}


def caller(who):
    """The face, the headers and the printed name of a caller; @velocity and its like are machines on the internal face."""
    if isinstance(who, Visitor):
        return "external", {"Host": who.site, **credential(who.session)}, who.name
    if who == "@nobody":
        return "internal", {}, who
    if who.startswith("@"):
        return "internal", {"Authorization": "Bearer " + S["tokens"].get(who[1:], "not-a-token")}, who
    token = S["keys"].get(who) if who in KEYS else S["sessions"].get(ALIASES.get(who, who))
    if token is None and who != "anon":
        raise RuntimeError(f"{who} has no session")
    return "external", {"Host": site_of(who), **credential(token)}, who


def send(face, method, url, headers, data=None):
    return LINES.setdefault(face, Line(face)).call(method, url, headers, data)


# Answers that name a passing condition of the platform; do waits for them, and only their persistence is a fault.
WAITS = {"runtime_unavailable": 900, "software_metadata_unavailable": 180, "maintenance_in_progress": 240, "node_operation_busy": 300,
         "server_transitioning": 180, "too_many_file_ops": 90, "files_no_room": 180, "schedule_running": 90, "submission_cooldown": 90,
         "otp_resend_cooldown": 90, "mail_rate_limited": 300, "rate_limited": 240, "export_busy": 120}
TOLERATED = ("runtime_unavailable", "software_metadata_unavailable", "files_no_room", "distributed_unavailable", "build_logs_unavailable")


def judge(op, who, answer):
    if answer.status == 0:
        fault("5xx", op, who, f"no answer: {answer.why}")
        return
    if answer.status >= 500 and answer.code not in TOLERATED:
        fault("5xx", op, who, str(answer))
    response = contract().response(op, answer.status, answer.code)
    if response is None:
        fault("undocumented", op, who, f"answers {answer.status} {answer.code}, which the contract does not list")
        return
    for problem in itertools.islice(contract().wrong(response, answer), 3):
        fault("schema", op, who, problem)


def ask(who, call, body=None, raw=None, ctype=None, headers=None):
    """One call, written into the ledger and compared with the contract."""
    method, target = call.split(" ", 1)
    url = target if target.startswith(BARE) else API + target
    op, values = contract().find(method, url.partition("?")[0])
    if op is None:
        print(f"  this contract has no {call}", flush=True)
        return Answer(ABSENT, why="not in this contract")
    face, head, name = caller(who)
    data = raw
    if raw is not None:
        ctype = ctype or contract().media(op)[0]
        if contract().wants_digest(op):
            head["Content-Digest"] = f"sha-256=:{base64.b64encode(hashlib.sha256(raw).digest()).decode()}:"
    elif body is not None:
        data, ctype = body if isinstance(body, bytes) else json.dumps(body).encode(), ctype or "application/json"
    if data is not None:
        head["Content-Type"] = ctype
    head.update(headers or {})
    answer = send(face, method, url, head, data)
    append(LEDGER, {"phase": RUN["phase"], "mode": RUN["mode"], "op": op, "actor": name, "server": values.get("name", ""),
                    "status": answer.status, "code": answer.code})
    judge(op, name, answer)
    return answer


class Halt(Exception):
    """The rest of this part needs what just failed."""


class Absent(Exception):
    """The contract of the installed version does not have the operation."""


def fits(answer, want):
    for choice in want.split("|"):
        status, _, code = choice.partition(" ")
        if code in ("", answer.code) and (answer.ok if status == "2xx" else str(answer.status) == status):
            return True
    return False


def pause(answer, most=15):
    after = answer.headers.get("Retry-After", "") if answer.headers is not None else ""
    time.sleep(min(most, max(1, int(after))) if after.isdigit() else 5)


def do(who, call, body=None, want="2xx", **more):
    """Calls until the answer is the wanted one, waiting only for the conditions in WAITS."""
    since = {}
    while True:
        answer = ask(who, call, body() if callable(body) else body, **more)
        if answer.status == ABSENT or fits(answer, want):
            return answer
        if time.time() - since.setdefault(answer.code, time.time()) < WAITS.get(answer.code, -1):
            pause(answer)
            continue
        fault("exercise", call, caller(who)[2], f"wanted {want}, got {answer}")
        return answer


def must(who, call, body=None, **more):
    answer = do(who, call, body, **more)
    if answer.status == ABSENT:
        raise Absent(call)
    if not answer.ok:
        raise Halt(call)
    return answer


def verify(holds, what):
    if not holds:
        fault("exercise", RUN["group"] or RUN["phase"], "", what)
    return bool(holds)


def until(probe, secs, what, every=3):
    end = time.time() + secs
    while True:
        got = probe()
        if got:
            return got
        if time.time() > end:
            verify(False, f"{what}: still not so after {secs} s")
            raise Halt(what)
        time.sleep(every)


@contextlib.contextmanager
def part(title):
    print(f"{time.strftime('%H:%M:%S')} {title}", flush=True)
    try:
        yield
    except Absent as missing:
        print(f"  left out, the installed version does not have {missing}", flush=True)
    except Halt as cause:
        print(f"  ended at: {cause}", flush=True)
    except Exception as err:
        traceback.print_exc()
        fault("exercise", title, "", f"{type(err).__name__}: {err}")


# ---------------------------------------------------------------- mail, login source and heartbeat on the runner

class Mailbox(socketserver.StreamRequestHandler):
    def say(self, line):
        self.wfile.write(line.encode() + b"\r\n")

    def handle(self):
        self.say("220 lab ESMTP")
        to = []
        while line := self.rfile.readline():
            word = line[:4].upper()
            if word == b"DATA":
                self.say("354 go on")
                self.store(to, self.message())
                to = []
                self.say("250 kept")
            elif word == b"QUIT":
                self.say("221 bye")
                return
            else:
                if word == b"RCPT":
                    to.append(re.search(rb"<([^>]*)>", line)[1].decode())
                self.say("250 lab")

    def message(self):
        body = b""
        while (line := self.rfile.readline()) not in (b".\r\n", b""):
            body += line[1:] if line.startswith(b"..") else line
        return email.message_from_bytes(body, policy=email.policy.default)

    @staticmethod
    def store(to, message):
        plain = message.get_body(("plain", "html"))
        row = {"to": to, "at": time.time(), "subject": str(message["Subject"]), "text": plain.get_content() if plain else ""}
        path = os.path.join(MAIL, f"{time.time_ns()}.json")
        with open(path + ".part", "w") as f:
            json.dump(row, f)
        os.replace(path + ".part", path)


def native_id(name):
    return hashlib.md5(name.lower().encode()).hexdigest()


class LoginSource(http.server.BaseHTTPRequestHandler):
    """A Yggdrasil login source that knows every name beginning with cov."""
    protocol_version = "HTTP/1.1"
    names = {native_id(name): name for name in (PLAYER, "covbanned", "covprofile")}

    def answer(self, status, body=None):
        data = b"" if body is None else json.dumps(body).encode()
        self.send_response(status)
        if status != 204:
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def profile(self, name):
        self.names[native_id(name)] = name
        return {"id": native_id(name), "name": name, "properties": []}

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if self.path == "/lab/api/profiles/minecraft":
            self.answer(200, [self.profile(name) for name in json.loads(body) if name.lower().startswith("cov")])
        else:
            self.answer(200, {})

    def do_GET(self):
        url = urllib.parse.urlparse(self.path)
        session = "/lab/sessionserver/session/minecraft/"
        name = urllib.parse.parse_qs(url.query).get("username", [""])[0]
        if url.path == "/heartbeat":
            self.answer(200, {})
        elif url.path == session + "hasJoined" and name.lower().startswith("cov"):
            self.answer(200, self.profile(name))
        elif url.path.startswith(session + "profile/") and url.path.rsplit("/", 1)[1] in self.names:
            self.answer(200, self.profile(self.names[url.path.rsplit("/", 1)[1]]))
        else:
            self.answer(204 if url.path.startswith(session) else 404)

    def log_message(self, form, *args):
        print(time.strftime("%H:%M:%S"), form % args, flush=True)


class MailServer(socketserver.ThreadingTCPServer):
    allow_reuse_address = daemon_threads = True


def serve():
    os.makedirs(MAIL, exist_ok=True)
    threading.Thread(target=MailServer(("", 2525), Mailbox).serve_forever, daemon=True).start()
    http.server.ThreadingHTTPServer(("", 18080), LoginSource).serve_forever()


def address(who):
    return f"cov{who}@play.test"


def mailed(to, since, secs=90):
    """The six digits of the newest mail to an address that has any."""
    def look():
        for name in sorted(os.listdir(MAIL), reverse=True):
            if name.endswith(".json"):
                with open(os.path.join(MAIL, name)) as f:
                    row = json.load(f)
                found = re.search(r"(?<!\d)\d{6}(?!\d)", row["text"])
                if found and row["at"] >= since and to in row["to"]:
                    return found[0]
        return None
    return until(look, secs, f"a mail with a code reaches {to}", every=1)


# ---------------------------------------------------------------- factors

def totp(secret, step):
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    digest = hmac.new(key, struct.pack(">Q", step), hashlib.sha1).digest()
    at = digest[-1] & 15
    return "%06d" % ((struct.unpack(">I", digest[at:at + 4])[0] & 0x7FFFFFFF) % 1000000)


def one_time_code(who):
    """A code whose time step was not used yet, because each opens only one door."""
    while (step := int(time.time()) // 30) <= S["steps"].get(who, 0):
        time.sleep(1)
    S["steps"][who] = step
    return {"code": totp(S["totp"][who], step)}


def b64(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def cbor(value):
    def head(major, n):
        if n < 24:
            return bytes([major << 5 | n])
        return bytes([major << 5 | 24, n]) if n < 256 else bytes([major << 5 | 25]) + struct.pack(">H", n)
    if isinstance(value, int):
        return head(0, value) if value >= 0 else head(1, -1 - value)
    if isinstance(value, bytes):
        return head(2, len(value)) + value
    if isinstance(value, str):
        return head(3, len(value.encode())) + value.encode()
    return head(5, len(value)) + b"".join(cbor(k) + cbor(v) for k, v in value.items())


class Passkey:
    def __init__(self):
        self.path = os.path.join(ROOT, "secrets", f"passkey-{secrets.token_hex(4)}.pem")
        self.id, self.uses, self.user = secrets.token_bytes(16), 0, ""
        subprocess.run(["openssl", "ecparam", "-name", "prime256v1", "-genkey", "-noout", "-out", self.path], check=True, capture_output=True)

    def openssl(self, *args, data=None):
        return subprocess.run(["openssl", *args], input=data, check=True, capture_output=True).stdout

    def authenticator(self, options, flags, extra=b""):
        site = options.get("rpId") or options["rp"]["id"]
        self.uses += 1
        return hashlib.sha256(site.encode()).digest() + bytes([flags]) + struct.pack(">I", self.uses) + extra

    @staticmethod
    def client(kind, options, site):
        return json.dumps({"type": kind, "challenge": options["challenge"], "origin": "https://" + site, "crossOrigin": False}).encode()

    def credential(self, response):
        return {"id": b64(self.id), "rawId": b64(self.id), "type": "public-key", "response": response, "clientExtensionResults": {}}

    def enrol(self, options, site):
        options = options.get("publicKey", options)
        self.user = options["user"]["id"]
        point = self.openssl("ec", "-in", self.path, "-pubout", "-outform", "DER")[-64:]
        key = cbor({1: 2, 3: -7, -1: 1, -2: point[:32], -3: point[32:]})
        data = self.authenticator(options, 0x45, bytes(16) + struct.pack(">H", len(self.id)) + self.id + key)
        return self.credential({"clientDataJSON": b64(self.client("webauthn.create", options, site)),
                                "attestationObject": b64(cbor({"fmt": "none", "attStmt": {}, "authData": data}))})

    def sign(self, options, site):
        options = options.get("publicKey", options)
        client, data = self.client("webauthn.get", options, site), self.authenticator(options, 0x05)
        signature = self.openssl("dgst", "-sha256", "-sign", self.path, data=data + hashlib.sha256(client).digest())
        return self.credential({"clientDataJSON": b64(client), "authenticatorData": b64(data), "signature": b64(signature), "userHandle": self.user})


def new_passkey(who):
    key = Passkey()
    options = must(who, "POST /account/passkey/register/begin").data
    must(who, "POST /account/passkey/register/finish", {"name": "coverage", "attestation": key.enrol(options, site_of(who))})
    return key


# ---------------------------------------------------------------- people and servers

def stranger(who):
    """Somebody at the address where this person signs in, without a session."""
    return Visitor(f"{who} signing in", None, site_of(who))


def owner_in():
    if "owner" in S["sessions"] and send("external", "GET", API + "/me", caller("owner")[1]).ok:
        return
    S["sessions"]["owner"] = must(stranger("owner"), "POST /auth/password/login", {"email": "owner", "password": OWNER_PASSWORD}).session
    keep()


def redeem(who):
    token = must("owner", f"POST /users/{S['users'][who]}/setup-link").data["token"]
    S["sessions"][who] = must(stranger(who), "POST /auth/setup/redeem", {"token": token}).session
    verify(S["sessions"][who], f"the setup link of {who} answers without a session")


def enroll(who):
    S["totp"][who] = must(who, "POST /account/totp/enroll/begin", {}).data["secret"]
    must(who, "POST /account/totp/enroll/finish", lambda: one_time_code(who))


def confirm_mail(who):
    since = time.time()
    must(who, "POST /account/email/start", {"email": address(who)})
    must(who, "POST /account/email/verify", {"code": mailed(address(who), since)})


def register(who, role="user"):
    S["users"][who] = must("owner", "POST /users", {"username": "cov" + who, "role": role}).data["id"]
    if role == "admin" and who not in S["staff"]:
        S["staff"].append(who)


def person(who, role="user", factor=True, mail=False):
    register(who, role)
    redeem(who)
    if factor:
        enroll(who)
    if mail:
        confirm_mail(who)
    keep()


def sign_in(who):
    return must(stranger(who), "POST /auth/totp/login", lambda: {"email": "cov" + who, **one_time_code(who)}).session


def issue(key):
    who, admin = KEYS[key]
    S["keys"][key] = must(who, "POST /account/api-tokens", {"name": key, "expires_at": in_hours(48), "admin": admin}).data["token"]
    keep()


def offline_uuid(name):
    digest = bytearray(hashlib.md5(b"OfflinePlayer:" + name.encode()).digest())
    digest[6] = digest[6] & 0x0F | 0x30
    digest[8] = digest[8] & 0x3F | 0x80
    return uuid.UUID(bytes=bytes(digest))


def linked(who):
    """Links the game identity of a person with a code from inside the game, once."""
    if who not in S["uuids"]:
        identity = str(offline_uuid("cov" + who))
        code = must("@velocity", "POST /internal/account/link/code", {"mc_uuid": identity}).data["code"]
        must(who, "POST /account/link/verify", {"code": code})
        S["uuids"][who] = identity
        keep()
    return S["uuids"][who]


def new_server(name):
    return {"name": name, "subdomain": name, "memory": "1Gi", "storage": "2Gi", "acceptEula": True,
            "software": {"type": "paper", "minecraftVersion": "26.3"}}


def give(name, who):
    must("owner", f"POST /servers/{name}/assignment", {"user_id": S["users"][who], "allow_over_quota": True})


def share(name, **roles):
    for who, role in roles.items():
        must("owner", f"PUT /servers/{name}/collaborators/{S['users'][who]}", {"role": role})


def status(name):
    return must("owner", f"GET /servers/{name}/status").data


def up(name, secs=600):
    def running():
        now = status(name)
        return now["phase"] == "Running" and now["ready"]
    until(running, secs, f"{name} runs")


def reach(name, phase, secs=240):
    until(lambda: status(name)["phase"] == phase, secs, f"{name} is {phase}")


def change(path, **new):
    """Saves a settings page the way the panel does: everything as it was read, with the changed fields."""
    now = must("owner", f"GET {path}").data
    fields = contract().fields(f"PUT {API}{path}")
    return must("owner", f"PUT {path}", {**{k: v for k, v in now.items() if k in fields}, **new}).data


def swap(path, field, value, seen=None):
    """Changes one field, reads it back, lets seen look at the effect and restores it."""
    was = must("owner", f"GET {path}").data.get(field)
    verify(was != value, f"{path} already has {field} at {value}, so saving it proves nothing")
    change(path, **{field: value})
    verify(must("owner", f"GET {path}").data.get(field) == value, f"{path} does not show the saved {field}")
    if seen:
        seen()
    change(path, **{field: was})
    verify(must("owner", f"GET {path}").data.get(field) == was, f"{path} does not show the restored {field}")


def mail_relay(**new):
    return change("/settings/smtp", **{"host": RUNNER, "port": 2525, "from": "felis@play.test", "username": "", "require_tls": False,
                                       "max_per_hour": 500, **new})


def lab_source():
    return {"tag": "lab", "prefix": "LAB", "url": f"http://{RUNNER}:18080/lab/sessionserver/session/minecraft/hasJoined", "api_url": "", "enabled": True}


def begin(phase, mode):
    RUN.update(phase=phase, mode=mode, group="")
    owner_in()


def done(what):
    S["done"].append(what)
    keep()


UNLIMITED = {"max_servers": None, "max_cpu_milli": None, "max_memory_mb": None, "max_storage_gb": None}


def world():
    """The people, the servers and the settings both modes work with; ordinary accounts can only be admitted in community mode."""
    begin("world", "community")
    for name, secret in (("velocity", "felis-service-token"), ("limbo", "felis-limbo-token"), ("build", "felis-build-token"), ("ops", "felis-ops-token")):
        S["tokens"][name] = base64.b64decode(kubectl(f"-n felis get secret {secret} -o jsonpath={{.data.token}}")).decode().strip()
    S["forwarding"] = kubectl("-n felis get secret felis-forwarding-secret -o jsonpath={.data.secret}")
    keep()
    change("/settings/features", mode="community", customImages=True, allowSubmissions=True)
    change("/settings/api-tokens", enabled=True)
    change("/settings/wake-policy", wakeCooldownSeconds=0)
    change("/settings/archive-policy", manualCooldownMinutes=0)
    change("/settings/self-service", enabled=True, **UNLIMITED)
    mail_relay()
    sources = must("owner", "GET /settings/auth-sources").data["sources"]
    change("/settings/auth-sources", sources=sources + [lab_source()])

    for who in ("none", "mgr", "opr", "dis", "dstc", "dstt"):
        person(who)
    for who in ("own", "srcc", "srct"):
        person(who, mail=True)
        must("owner", f"PUT /users/{S['users'][who]}/quotas", UNLIMITED)
    person("adm", "admin", mail=True)
    person("adm2", "admin")
    person("half", "admin", factor=False)
    for key in KEYS:
        issue(key)
    must("owner", f"POST /users/{S['users']['dis']}/disable", {"disabled": True})

    for name, who in ((GAME, "own"), ("cov-main", "own"), ("cov-prot", "own"), ("cov-free", None), ("cov-mig", "srct"), ("cov-claim", None), ("cov-claim2", None)):
        must("owner", "POST /servers", new_server(name))
        if who:
            give(name, who)
    for name in (GAME, "cov-main", "cov-prot"):
        share(name, mgr="manager", opr="operator")
    share("cov-prot", adm2="operator")
    share(GAME, dstt="operator")
    must("owner", "PUT /servers/cov-prot/protection", {"protected": True})
    must("owner", f"PATCH /servers/{GAME}", {"idleStopSeconds": 0})
    must("opr", f"POST /servers/{GAME}/wake")
    done("world")


def switch(mode):
    begin("world", mode)
    change("/settings/features", mode=mode)
    now = must("owner", "GET /settings/features").data["mode"]
    if now != mode:
        sys.exit(f"the platform is in {now} mode")
    print(f"{mode} mode")


# ---------------------------------------------------------------- the access matrix

SERVERS = {
    "main": ACTORS,
    "prot": ("none", "own", "mgr", "opr", "adm", "adm2", "owner", "adm_akey", "owner_akey", "owner_ph"),
    "free": ("none", "own", "adm", "owner"),
    "login": ("none", "own", "adm", "owner", "adm_akey", "owner_akey"),
}
RETIRE = f"PUT {API}/servers/{{name}}/retirement"

# The permission table of the documentation, guide/servers; what is not named here needs an operator.
LEVEL = {
    "GET /api/v1/servers/{name}/status": "user",
    "POST /api/v1/servers/{name}/claim": "user",
    "POST /api/v1/servers/{name}/kill": "manage",
    "PUT /api/v1/servers/{name}/retirement": "release",
    "DELETE /api/v1/servers/{name}/retirement": "release",
    "PUT /api/v1/servers/{name}/tags": "manage",
    "GET /api/v1/servers/{name}/startup-settings": "manage",
    "POST /api/v1/servers/{name}/restore-backup": "manage",
    "POST /api/v1/servers/{name}/backups/{id}/export": "manage",
    "POST /api/v1/servers/{name}/world/export": "manage",
    "DELETE /api/v1/servers/{name}/exports": "manage",
    "GET /api/v1/servers/{name}/extensions": "manage",
    "PATCH /api/v1/me/servers/{name}": "manage",
}
MANAGE_PREFIX = ("/api/v1/servers/{name}/file", "/api/v1/servers/{name}/schedules", "/api/v1/servers/{name}/config/",
                 "/api/v1/servers/{name}/access/permission", "/api/v1/servers/{name}/access/group", "/api/v1/servers/{name}/access/luckperms")
GRANTS = {
    "operate": {"platform", "admin", "owner", "manager", "operator"},
    "manage": {"platform", "admin", "owner", "manager"},
    "release": {"platform", "admin", "owner"},
}
# An allowed caller would start the server; the exercise proves those rows.
START_OPS = {"POST /api/v1/servers/{name}/wake", "POST /api/v1/servers/{name}/restart", "DELETE /api/v1/servers/{name}/stop"}
COMMUNITY_ONLY = {
    "POST /api/v1/me/servers", "GET /api/v1/me/server-quota", "GET /api/v1/servers/{name}/assignment", "POST /api/v1/servers/{name}/assignment",
    "POST /api/v1/servers/{name}/claim", "POST /api/v1/internal/servers/{name}/claim",
}

NOBODY = "c0c0c0c0-0000-4000-8000-0000000000c0"
BROKEN = b'{"broken":'
PARAM = {"id": "cov-no-such-id", "node": "cov-no-such-node", "type": "paper", "version": "26.3", "player": "CovNobody", "uuid": NOBODY,
         "mc_uuid": NOBODY, "ticket": "0" * 64, "hash": "cov-no-such-hash", "user_id": "cov-no-such-id"}
BODY = {
    "POST /servers/{name}/command": {"command": "list"},
    "POST /servers/{name}/access/whitelist": {"player": "CovNobody", "action": "add", "joined": True},
    "POST /servers/{name}/access/ban": {"uuid": NOBODY, "action": "pardon"},
    "POST /servers/{name}/access/kick": {"player": "CovNobody"},
    "POST /servers/{name}/access/permission": {"action": "set", "player": "CovNobody", "node": "coverage.test", "value": True},
    "POST /servers/{name}/access/group": {"action": "add", "player": "CovNobody", "group": "default"},
    "PUT /servers/{name}/allowlist/{uuid}": {"can_wake": True},
    "PUT /servers/{name}/tags": {"tags": ["coverage"]},
    "PATCH /me/servers/{name}": {"displayName": "coverage matrix"},
    "PATCH /servers/{name}": {"displayName": "coverage matrix"},
    "POST /servers/{name}/migrations": {"targetNode": "cov-no-such-node"},
    "POST /servers/{name}/assignment": {"user_id": "cov-no-such-id"},
    "PUT /servers/{name}/collaborators/{user_id}": {"role": "operator"},
    "POST /servers/{name}/restore-backup": {"backup_id": "cov-no-such-backup"},
    "PATCH /servers/{name}/config/paper-global": {"values": {}, "expect_sha256": "0" * 64},
    "PUT /servers/{name}/file": {"content": "", "content_sha256": "0" * 64},
    "POST /servers/{name}/files/rename": {"to": ""},
    "POST /servers/{name}/files/download": {"paths": []},
    "POST /servers/{name}/files/uploads": {"size": 0},
    "POST /servers/{name}/files/uploads/{id}/commit": {},
    "POST /servers/{name}/files/unzip": {},
    "POST /servers/{name}/files/transfer": {"op": "copy", "paths": [], "to": ""},
    "POST /servers/{name}/files/zip": {"paths": [], "to": ""},
    "POST /servers/{name}/files/from-url": {"url": "", "path": ""},
    "POST /servers/{name}/schedules": {"steps": [], "weekdays": 127, "timezone": "UTC"},
    "PUT /servers/{name}/schedules/{id}": {"steps": [], "weekdays": 127, "timezone": "UTC"},
    "POST /me/servers": {}, "POST /servers": {}, "POST /images": {}, "POST /images/build": {},
    "POST /submissions/{id}/approve": {"expected_digest": "0" * 64},
    "POST /submissions/{id}/reject": {"reason": "coverage"},
    "POST /me/submissions": {"display_name": ""},
    "POST /account/link/verify": {"code": "cov"},
    "POST /account/link/profile": {"source": "covnone", "profile_uuid": NOBODY},
    "POST /account/email/start": {"email": "not-an-address"},
    "POST /account/email/verify": {"code": "x"},
    "POST /account/email": {"email": "not-an-address"},
    "POST /account/api-tokens": {"name": "", "expires_at": None},
    "POST /account/migrate/issue-code": {"target_user_id": "cov-no-such-id"},
    "POST /account/migrate/redeem": {"code": "cov"},
    "POST /account/migrate/confirm/totp": {"code": "x"},
    "POST /account/totp/enroll/finish": {"code": "x"},
}
# An API key is refused after the body was read, so these need a valid one.
KEY_BODY = {"POST /account/email/start": {"email": "covmatrix@play.test"}, "POST /account/email": {"email": "covmatrix@play.test"}}
QUERY = {
    "GET /servers/{name}/assignment": "user_id=cov-no-such-id",
    "GET /account/link/profile": "source=covnone&profile=covnone",
    "PUT /servers/{name}/files/uploads/{id}": "offset=0",
    "PUT /me/submissions/{id}/context/upload": "offset=0",
    "GET /platform/audit": "limit=1",
    "GET /users": "limit=1",
    "GET /servers/{name}/collaborators": "query=cov",
    "DELETE /images": "ref=registry.felis.svc:5000/user-uploads/none:1",
}
SKIP = {"DELETE /api/v1/account/totp"}
ONLY = {"POST /api/v1/auth/logout": ("anon", "dis"), "POST /api/v1/account/sessions/revoke-others": ("anon", "dis", "none")}
OWNER_LIKE = ("owner", "owner_key", "owner_akey", "owner_ph")
# These act without a body, on the whole platform or on the Owner's own account.
OWNER_SKIP = {f"{method} {API}{rest}" for method, paths in {
    "POST": ("/platform/offsite/key", "/account/password", "/account/totp/enroll/begin", "/account/totp/enroll/finish", "/account/link/start",
             "/account/link/verify", "/account/link/profile", "/account/email", "/account/email/start", "/account/email/verify",
             "/account/passkey/register/begin", "/account/migrate/confirm/otp/start", "/account/migrate/confirm/otp/verify",
             "/account/migrate/confirm/passkey/begin", "/account/migrate/confirm/totp", "/account/migrate/issue-code", "/account/migrate/redeem"),
    "DELETE": ("/account/password", "/settings/branding/logo", "/settings/branding/background", "/settings/archive-policy", "/settings/heartbeat",
               "/settings/smtp"),
}.items() for rest in paths}


def short(op):
    return op.replace(" " + API, " ", 1)


def identity(who):
    """The account and whether it acts with administrator rights."""
    return {"adm_akey": ("adm", True), "adm_key": ("adm", False), "owner_akey": ("owner", True), "owner_key": ("owner", False),
            "owner_ph": ("owner", False), "own_key": ("own", False), "adm": ("adm", True), "adm2": ("adm2", True), "half": ("half", True),
            "owner": ("owner", True)}.get(who, (who, False))


def role_on(who, server):
    account, staff = identity(who)
    if account == "owner" and staff:
        return "platform"
    if server == "prot" and account == "adm2":
        return "operator"
    if staff:
        return "readonly" if server == "prot" else "admin"
    if server in ("main", "prot"):
        return {"own": "owner", "mgr": "manager", "opr": "operator"}.get(account, "none")
    return "none"


def expected(op, who, server, mode, autostart):
    """pass, deny or 401, from the tier in the contract and the permission table of the documentation."""
    spec, path = contract().ops[op], op.split(" ")[1]
    tier, (account, staff) = spec["x-felis-tier"], identity(who)
    if tier == "public":
        return "pass"
    if who in ("anon", "dis"):
        return "401"
    refused = (
        who == "own_op"
        or who == "half" and not spec.get("x-felis-setup-allowed")
        or who in KEYS and not contract().takes(op, "apiKey")
        or tier in ("admin", "owner") and not staff
        or tier == "owner" and account != "owner"
        or mode == "team" and (op in COMMUNITY_ONLY or account == "none")
    )
    if refused:
        return "deny"
    if not server:
        return "pass"
    role = role_on(who, server)
    if server == "login" and (role == "none" or path.endswith(("/schedules", "/allowlist", "/collaborators", "/assignment"))):
        return "deny"
    if tier == "admin":
        return "pass" if role in ("platform", "admin") or "/migrations" in path else "deny"
    if tier == "owner":
        return "pass"
    level = LEVEL.get(op) or ("manage" if path.startswith(MANAGE_PREFIX) else "operate")
    if level == "user":
        return "pass"
    if op == RETIRE and server == "prot":
        return "pass" if role == "platform" and mode == "team" else "deny"  # attempt() deletes in team mode and gives up otherwise
    if level == "release" and server == "prot":
        return "pass" if role in ("platform", "owner") else "deny"
    if op == RETIRE and mode == "team" and role == "owner":
        return "deny"
    if op == "POST /api/v1/servers/{name}/wake" and autostart == "public" and server != "prot":
        return "pass"
    return "pass" if role in GRANTS[level] else "deny"


def observed(op, answer):
    if answer.status == 0 or answer.status >= 500 and answer.status not in (501, 503):
        return "error"
    if answer.status == 401:
        return "401"
    if answer.status == 403 or answer.status == 400 and "is reserved" in answer.error.get("message", ""):
        return "deny"
    if op.endswith("/retirement") and answer.code == "server_protected":
        return "deny"
    return "pass"


def filled(path, server=""):
    path = path.replace("{name}", server if server == "login" else f"cov-{server or 'main'}")
    return re.sub(r"\{(\w+)\}", lambda m: PARAM[m[1]], path)


def attempt(op, who, server, mode):
    method, path = op.split(" ")
    url, name, media = filled(path, server), short(op), contract().media(op)
    if name in QUERY:
        url += "?" + QUERY[name]
    if op == RETIRE:
        return ask(who, f"{method} {url}", {"confirm": "cov-wrong-name", "delete": mode == "team"})
    if who in KEYS and name in KEY_BODY:
        return ask(who, f"{method} {url}", KEY_BODY[name])
    if name in BODY:
        return ask(who, f"{method} {url}", BODY[name])
    if not media:
        return ask(who, f"{method} {url}")
    digest = {"Content-Digest": "sha-256=:AAAA:"} if contract().wants_digest(op) else {}
    return ask(who, f"{method} {url}", BROKEN, ctype=media[0], headers=digest)


def left_out(op, who):
    if op in SKIP or who not in ONLY.get(op, ACTORS) or who in OWNER_LIKE and op in OWNER_SKIP:
        return True
    return f" {API}/auth/" in op and contract().ops[op]["x-felis-tier"] == "public" and who not in ("anon", "none")


def matrix(mode):
    begin("matrix", mode)
    autostart = {server: status("cov-" + server).get("autostartPolicy") for server in ("main", "prot", "free")}
    calls = 0
    for op in contract().ops:
        if not contract().outside(op):
            continue
        per_server = "/servers/{name}" in op
        for server in SERVERS if per_server else ("",):
            if server == "login" and not op.startswith("GET "):
                continue
            for who in SERVERS[server] if server else ACTORS:
                if left_out(op, who):
                    continue
                want = expected(op, who, server, mode, autostart.get(server))
                if op in START_OPS and want == "pass":
                    continue
                answer = attempt(op, who, server, mode)
                for _ in range(4):
                    if not (answer.status == 429 and "/auth/" in op):
                        break
                    pause(answer, 60)
                    answer = attempt(op, who, server, mode)
                calls += 1
                if observed(op, answer) not in (want, "error"):
                    fault("access", op, f"{who}@{server}" if server else who, f"documented: {want}, answered: {answer.status} {answer.code}")
    print(f"{calls} calls in {mode} mode")
    for server in ("main", "prot"):
        ask("owner", f"DELETE /servers/cov-{server}/exports")
    done(f"matrix/{mode}")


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
    """A connection to the port of the game Pod through the node, as the proxy uses it."""

    def __init__(self, ip):
        self.tunnel = subprocess.Popen(SSH[:-1] + ["-W", f"{ip}:25565", SSH[-1]], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        self.wire, self.packed = Bytes(fill=self.tunnel.stdout.read1), False

    def close(self):
        self.tunnel.kill()
        self.tunnel.wait()

    def send(self, pid, body=b""):
        data = varint(pid) + body
        if self.packed:
            data = varint(0) + data
        self.tunnel.stdin.write(varint(len(data)) + data)
        self.tunnel.stdin.flush()

    def packet(self):
        frame = Bytes(self.wire.take(self.wire.varint()))
        if self.packed:
            size = frame.varint()
            if size:
                frame = Bytes(zlib.decompress(frame.data))
        return frame.varint(), frame

    def hello(self, protocol, then):
        self.send(0, varint(protocol) + text("127.0.0.1") + struct.pack(">H", 25565) + varint(then))


class Player:
    """Keeps a forwarded player on the server by joining again whenever the connection ends."""

    def __init__(self, name):
        self.name, self.leave, self.since, self.game, self.last = name, threading.Event(), None, None, "never tried"
        self.secret = base64.b64decode(S["forwarding"]).strip()
        self.thread = threading.Thread(target=self.run, daemon=True)

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *_):
        self.leave.set()
        if self.game:
            self.game.close()
        self.thread.join(20)

    def fresh(self):
        """Just joined, so the connection holds for the next seconds."""
        since = self.since
        return since is not None and 2 < time.time() - since < 12

    def run(self):
        while not self.leave.is_set():
            try:
                self.stay(kubectl(f"-n minecraft get pod {GAME}-0 -o jsonpath={{.status.podIP}}", timeout=20))
            except (OSError, EOFError, RuntimeError, ValueError, zlib.error, subprocess.TimeoutExpired) as err:
                self.last = f"{type(err).__name__}: {err}"
            self.since = None
            self.leave.wait(1)
        print(f"  the player left; last: {self.last}", flush=True)

    def protocol(self, ip):
        game = Game(ip)
        try:
            game.hello(0, 1)
            game.send(0)
            return json.loads(game.packet()[1].text())["version"]["protocol"]
        finally:
            game.close()

    def stay(self, ip):
        protocol = self.protocol(ip)
        self.game = Game(ip)
        guard = threading.Timer(90, self.game.close)
        guard.start()
        try:
            self.log_in(protocol)
            self.settle_in()
            self.since = time.time()
            while not self.leave.is_set():
                self.game.packet()
        finally:
            guard.cancel()
            self.game.close()

    def log_in(self, protocol):
        game, who = self.game, offline_uuid(self.name)
        game.hello(protocol, 2)
        game.send(0, text(self.name) + who.bytes)
        while True:
            pid, body = game.packet()
            if pid == 0:
                raise ValueError("refused: " + body.text()[:200])
            if pid == 1:
                raise ValueError("the server asks for an online account")
            if pid == 2:
                game.send(3)
                game.send(0, text("en_us") + b"\x02" + varint(0) + b"\x01\x7f" + varint(1) + b"\x00\x01" + varint(0))
                return
            if pid == 3:
                game.packed = True
            if pid == 4:
                number, channel = body.varint(), body.text()
                if channel != "velocity:player_info":
                    game.send(2, varint(number) + b"\x00")
                    continue
                data = varint(1) + text("127.0.0.1") + who.bytes + text(self.name) + varint(0)
                game.send(2, varint(number) + b"\x01" + hmac.new(self.secret, data, hashlib.sha256).digest() + data)

    def settle_in(self):
        game = self.game
        while True:
            pid, body = game.packet()
            if pid == 2:
                raise ValueError("refused: " + body.data.decode(errors="replace")[:200])
            if pid == 3:
                game.send(3)
                return
            if pid in (4, 5):
                game.send(pid, body.data)
            elif pid in (0x0E, 0x0F) and b"core" in body.data:
                game.send(7, body.data)
            elif pid in (0x13, 0x14):
                game.send(9)


# ---------------------------------------------------------------- the exercise: every operation succeeds for somebody who may use it

GROUPS = {}


def group(name, title):
    def add(function):
        GROUPS[name] = title, function
        return function
    return add


def tag():
    return RUN["mode"][0]


def community():
    return RUN["mode"] == "community"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def png(side):
    row = b"\x00" + bytes((40, 120, 200)) * side
    chunks = ((b"IHDR", struct.pack(">IIBBBBB", side, side, 8, 2, 0, 0, 0)), (b"IDAT", zlib.compress(row * side)), (b"IEND", b""))
    return b"\x89PNG\r\n\x1a\n" + b"".join(struct.pack(">I", len(d)) + k + d + struct.pack(">I", zlib.crc32(k + d)) for k, d in chunks)


def in_hours(hours):
    return (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=hours)).strftime("%Y-%m-%dT%H:%M:%SZ")


@group("entrance", "the public pages, the pictures and the health checks answer without a sign-in")
def entrance():
    for call in ("GET /healthz", "GET /panel/language", "GET /branding", "GET /auth/owner-status"):
        do("anon", call)
    for call in ("GET /healthz", "GET /readyz", "GET /metrics"):
        do("@nobody", call)
    for kind, side in (("logo", 64), ("background", 320)):
        with part(f"the {kind}"):
            picture = png(side)
            must("owner", f"PUT /settings/branding/{kind}", raw=picture, ctype="image/png")
            verify(must("anon", f"GET /branding/{kind}").body == picture, f"the published {kind} is another picture")
            must("owner", f"DELETE /settings/branding/{kind}")
            do("anon", f"GET /branding/{kind}", want="404")


@group("software", "the software catalogue answers")
def software():
    types = {row["type"] for row in must("own", "GET /software").data["types"]}
    verify({"paper", "fabric", "vanilla"} <= types, f"the catalogue lists only {sorted(types)}")
    versions = must("own", "GET /software/paper/versions").data["versions"]
    verify("26.3" in json.dumps(versions), "the catalogue does not list Paper 26.3")
    verify(must("own", "GET /software/paper/versions/26.3").data["builds"], "Paper 26.3 has no builds")


@group("newcomer", "a new account sets itself up, uses every sign-in method and is deleted")
def newcomer():
    who, role = "new" + tag(), "user" if community() else "admin"
    with part("setup link, authenticator and sessions"):
        person(who, role)
        me = must(who, "GET /me").data
        verify((me["username"], me["role"]) == ("cov" + who, role), f"/me names {me['username']} with the role {me['role']}")
        verify(must(who, "GET /auth/setup/status").data.get("has_totp"),"the setup status misses the authenticator")
        verify(must(who, "GET /account/totp").data["enabled"], "the authenticator is not shown as enabled")
        do(who, "GET /me/servers")
        other = Visitor("a removed session", sign_in(who), site_of(who))
        rows = must(who, "GET /account/sessions").data["sessions"]
        verify(len(rows) == 2, f"two sign-ins show as {len(rows)} sessions")
        do(who, f"DELETE /account/sessions/{next(row['token_hash'] for row in rows if not row.get('current'))}")
        do(other, "GET /me", want="401")
        other = Visitor("a revoked session", sign_in(who), site_of(who))
        do(who, "POST /account/sessions/revoke-others")
        do(other, "GET /me", want="401")
    with part("mail address"):
        must(who, "POST /account/email", {"email": address(who)})
        confirm_mail(who)
        verify(must(who, "GET /me").data["email_verified"], "the confirmed address is not shown as confirmed")
        verify("totp" in must(stranger(who), "POST /auth/options", {"email": address(who)}).data["methods"], "the sign-in page does not offer the authenticator")
    with part("passkey"):
        key = new_passkey(who)
        rows = must(who, "GET /account/passkey/credentials").data["credentials"]
        verify(len(rows) == 1, f"one passkey shows as {len(rows)}")
        options = must(stranger(who), "POST /auth/passkey/login/begin", {"email": address(who)}).data
        got = must(stranger(who), "POST /auth/passkey/login/finish", {"email": address(who), "assertion": key.sign(options, site_of(who))})
        verify(got.data["user_id"] == S["users"][who], "the passkey opens another account")
        options = must(stranger(who), "POST /auth/passkey/login/discoverable/begin", {}).data
        body = {"login_id": options["login_id"], "assertion": key.sign(options, site_of(who))}
        verify(must(stranger(who), "POST /auth/passkey/login/discoverable/finish", body).data["user_id"] == S["users"][who], "the passkey opens another account")
        must(who, "DELETE /account/totp")
        verify(not must(who, "GET /account/totp").data["enabled"], "the removed authenticator is still enabled")
        enroll(who)
        must(who, f"DELETE /account/passkey/credentials/{urllib.parse.quote(rows[0]['id'], safe='')}")
        verify(not must(who, "GET /account/passkey/credentials").data["credentials"], "the removed passkey is still listed")
    with part("API key"):
        made = must(who, "POST /account/api-tokens", {"name": "coverage", "expires_at": in_hours(24), "admin": False}).data
        machine = Visitor("a new API key", made["token"], PLAYER_SITE)
        verify(must(machine, "GET /me").data["user_id"] == S["users"][who], "the key acts for another account")
        verify(any(row["id"] == made["id"] for row in must(who, "GET /account/api-tokens").data["tokens"]), "the new key is not listed")
        must(who, f"DELETE /account/api-tokens/{made['id']}")
        do(machine, "GET /me", want="401")
    with part("game identity"):
        must(who, "POST /account/link/start")
        identity_ = linked(who)
        verify([row["mc_uuid"] for row in must(who, "GET /account/links").data["links"]] == [identity_], "the linked identity is not listed")
        must(who, f"DELETE /account/links/{identity_}")
        verify(not must(who, "GET /account/links").data["links"], "the removed identity is still listed")
        del S["uuids"][who]
    with part("sign out and deletion"):
        must(who, "POST /auth/logout")
        do(who, "GET /me", want="401")
        must("owner", f"DELETE /users/{S['users'][who]}")
        verify(must("owner", f"GET /users/{S['users'][who]}").data.get("deleted_at"), "the deleted account is not shown as deleted")


@group("doors", "mail code, in-game code, authenticator, approved staff sign-in and Owner password open a session")
def doors():
    def opened(session, who, site):
        verify(session and must(Visitor(f"the new session of {who}", session, site), "GET /me").data["user_id"] == S["users"][who], f"the door opened no session of {who}")

    door = stranger("own")
    with part("mail code"):
        verify({"totp", "email_otp"} <= set(must(door, "POST /auth/options", {"email": address("own")}).data["methods"]), "the sign-in page hides a method")
        since = time.time()
        must(door, "POST /auth/email/start", {"email": address("own")})
        opened(must(door, "POST /auth/email/verify", {"email": address("own"), "code": mailed(address("own"), since)}).session, "own", PLAYER_SITE)
    with part("authenticator"):
        opened(sign_in("own"), "own", PLAYER_SITE)
    with part("in-game code"):
        code = must("@velocity", "POST /internal/account/link/code", {"mc_uuid": linked("own")}).data["code"]
        got = must(door, "POST /auth/bind", {"code": code})
        verify(got.data["signed_in"], "the in-game code does not sign in")
        opened(got.session, "own", PLAYER_SITE)
    with part("staff sign-in approved from inside the game"):
        approver, desk, since = linked("adm"), stranger("adm"), time.time()
        wanted = must(desk, "POST /auth/op-login/start", {"email": address("adm")}).data["request_id"]
        code = mailed(address("adm"), since)
        verify(not must(desk, f"GET /auth/op-login/status/{wanted}").data["approved"], "the request is approved before anybody approved it")
        verify(any(row["request_id"] == wanted for row in must("@velocity", "GET /internal/op-login/pending").data["pending"]), "the request is not listed in the game")
        name = must("@velocity", f"GET /internal/op-login/{wanted}?approver_uuid={approver}").data["username"]
        verify(name == "covadm", f"the request is shown as one of {name}")
        must("@velocity", f"POST /internal/op-login/{wanted}/approve", {"approver_uuid": approver, "username": name})
        verify(must(desk, f"GET /auth/op-login/status/{wanted}").data["approved"], "the approved request is not shown as approved")
        opened(must(desk, "POST /auth/op-login/finish", {"request_id": wanted, "code": code}).session, "adm", STAFF_SITE)
    with part("Owner password"):
        got = must(stranger("owner"), "POST /auth/password/login", {"email": "owner", "password": OWNER_PASSWORD})
        must(Visitor("the new session of the Owner", got.session, STAFF_SITE), "GET /users?limit=1")


@group("people", "the Owner creates, changes, limits, signs out, disables and deletes an account")
def people():
    who, role = "tmp" + tag(), "user" if community() else "admin"
    with part("create, change and limit"):
        register(who, role)
        base = f"/users/{S['users'][who]}"
        verify([row["id"] for row in must("owner", f"GET /users?query=cov{who}").data["users"]] == [S["users"][who]], "the search does not find the account")
        must("owner", f"PATCH {base}", {"email": address(who + "2")})
        verify(must("owner", f"GET {base}").data.get("email") == address(who + "2"), "the new address is not saved")
        must("owner", f"PUT {base}/quotas", {**UNLIMITED, "max_servers": 3})
        now = must("owner", f"GET {base}/quotas").data
        verify(now["custom"] and now["max_servers"] == 3, f"the saved quota reads {now}")
        must("owner", f"DELETE {base}/quotas")
        verify(not must("owner", f"GET {base}/quotas").data["custom"], "the removed quota is still in force")
    with part("game identity set by the Owner"):
        given = str(offline_uuid("cov" + who))
        must("owner", f"POST {base}/links", {"mc_uuid": given, "auth_source": "thirdparty"})
        verify(given in json.dumps(must("owner", f"GET {base}").data), "the account does not show the identity")
        must("owner", f"DELETE {base}/links/{given}")
        verify(given not in json.dumps(must("owner", f"GET {base}").data), "the account still shows the removed identity")
    with part("sessions and factors"):
        redeem(who)
        enroll(who)
        new_passkey(who)
        first = must("owner", f"GET {base}/sessions").data["sessions"][0]["token_hash"]
        must("owner", f"DELETE {base}/sessions/{first}")
        do(who, "GET /me", want="401")
        S["sessions"][who] = sign_in(who)
        must("owner", f"DELETE {base}/sessions")
        do(who, "GET /me", want="401")
        do("owner", f"DELETE {base}/passkeys")
        do("owner", f"DELETE {base}/totp")
    with part("disable and delete"):
        verify(must("owner", f"POST {base}/disable", {"disabled": True}).data["disabled"], "the account is not disabled")
        must("owner", f"POST {base}/disable", {"disabled": False})
        verify(must("owner", f"DELETE {base}").data["deleted"], "the account is not deleted")
        verify(must("owner", f"GET {base}").data.get("deleted_at"), "the deleted account is not shown as deleted")
        verify(not must("owner", f"GET /users?query=cov{who}").data["users"], "the deleted account is still in the list")
    with part("an administrator links a role found by name"):
        verify("lab" in [row["tag"] for row in must("adm2", "GET /account/link/sources").data["sources"]], "the login source is not offered")
        role_ = must("adm2", "GET /account/link/profile?source=lab&profile=covprofile").data
        must("adm2", "POST /account/link/profile", {"source": "lab", "profile_uuid": role_["profile_uuid"]})
        verify([row["mc_uuid"] for row in must("adm2", "GET /account/links").data["links"]] == [role_["mc_uuid"]], "the linked role is not listed")
        must("adm2", f"DELETE /account/links/{role_['mc_uuid']}")


@group("servers", "an administrator creates, changes, shares, protects and deletes a server")
def servers():
    name = f"cov-adm-{tag()}"
    base = f"/servers/{name}"
    mgr = S["users"]["mgr"]
    with part("create and change"):
        must("adm", "POST /servers", new_server(name))
        must("adm", f"PATCH {base}", {"displayName": "Coverage"})
        must("adm", f"PUT {base}/tags", {"tags": ["coverage"]})
        listed = next((row for row in must("adm", "GET /fleet").data["servers"] if row["name"] == name), {})
        verify(listed.get("displayName") == "Coverage" and listed.get("tags") == ["coverage"], f"the server list shows {json.dumps(listed)[:300]}")
        do("adm", "GET /fleet/usage")
        do("adm", f"GET {base}/startup-settings")
        do("adm", f"GET {base}/usage")
    with part("collaborators"):
        verify(mgr in json.dumps(must("adm", f"GET {base}/collaborators?query=covmgr").data["candidates"]), "the search for collaborators finds nobody")
        do("mgr", f"GET {base}/startup-settings", want="403")
        must("adm", f"PUT {base}/collaborators/{mgr}", {"role": "manager"})
        do("mgr", f"GET {base}/startup-settings")
        must("adm", f"DELETE {base}/collaborators/{mgr}")
        do("mgr", f"GET {base}/startup-settings", want="403")
    with part("protection"):
        must("owner", f"PUT {base}/protection", {"protected": True})
        do("adm", f"PATCH {base}", {"displayName": "Refused"}, want="403")
        must("owner", f"PUT {base}/protection", {"protected": False})
        do("adm", f"PATCH {base}", {"displayName": "Coverage again"})
    with part("delete, call it off and delete"):
        must("adm", f"PUT {base}/retirement", {"confirm": name, "delete": True})
        verify(status(name).get("retiring"), "the deleted server is not shown as leaving")
        must("adm", f"DELETE {base}/retirement")
        verify(not status(name).get("retiring"), "the kept server is still shown as leaving")
        must("adm", f"PUT {base}/retirement", {"confirm": name, "delete": True})


@group("ownership", "servers are created, claimed and given up by players in community mode only")
def ownership():
    own, mgr = S["users"]["own"], S["users"]["mgr"]
    if not community():
        with part("refused in team mode"):
            for who, call, body in (
                ("own", "POST /me/servers", new_server("cov-self")),
                ("own", "GET /me/server-quota", None),
                ("own", "POST /servers/cov-free/claim", None),
                ("own", f"PUT /servers/{GAME}/retirement", {"confirm": GAME, "delete": False}),
                ("owner", f"GET /servers/cov-free/assignment?user_id={own}", None),
                ("owner", "POST /servers/cov-free/assignment", {"user_id": own}),
                ("@velocity", "POST /internal/servers/cov-free/claim", {"mc_uuid": linked("own")}),
            ):
                do(who, call, body, want="403 feature_disabled")
        with part("the owner of a server changes it"):
            must("own", f"PATCH /me/servers/{GAME}", {"displayName": "Coverage team"})
            row = next(row for row in must("own", "GET /me/servers").data["servers"] if row["name"] == GAME)
            verify(row.get("displayName") == "Coverage team", "the new name is not shown")
        return

    def owned(who):
        return {row["name"] for row in must(who, "GET /me/servers").data["servers"] if row["owned"]}

    with part("an own server"):
        must("own", "GET /me/server-quota")
        must("own", "POST /me/servers", new_server("cov-self"))
        must("own", "PATCH /me/servers/cov-self", {"displayName": "Coverage self"})
        verify("cov-self" in owned("own"), "the new server is not in the player's list")
        must("owner", f"GET /servers/cov-self/assignment?user_id={mgr}")
        give("cov-self", "mgr")
        verify("cov-self" in owned("mgr") and "cov-self" not in owned("own"), "the server did not change its owner")
        give("cov-self", "own")
        must("own", "PUT /servers/cov-self/retirement", {"confirm": "cov-self", "delete": False})
        must("own", "DELETE /servers/cov-self/retirement")
        must("owner", "PUT /servers/cov-self/retirement", {"confirm": "cov-self", "delete": True})
    with part("claims"):
        must("srcc", "POST /servers/cov-claim/claim")
        verify("cov-claim" in owned("srcc"), "the claimed server is not in the player's list")
        must("@velocity", "POST /internal/servers/cov-claim2/claim", {"mc_uuid": linked("own")})
        verify("cov-claim2" in owned("own"), "the server claimed in the game is not in the player's list")


def pod_uid():
    return kubectl(f"-n minecraft get pod {GAME}-0 --ignore-not-found -o jsonpath={{.metadata.uid}}")


def jobs(name):
    """Every restore of a server has the same job name, so the start time tells them apart."""
    return {(row["name"], row.get("started_at")): row for row in must("own", f"GET /servers/{name}/jobs").data["jobs"]}


@contextlib.contextmanager
def job(kind, secs=420):
    """Runs its body and waits for the job of that kind it starts on the game server."""
    before = set(jobs(GAME))
    yield
    row = until(lambda: next((r for n, r in jobs(GAME).items() if n not in before and r["kind"] == kind and r["state"] != "running"), None),
                secs, f"the {kind} of {GAME} ends")
    verify(row["state"] == "succeeded", f"the {kind} of {GAME} {row['state']}: {row.get('message')}")


def landed(who, call, body=None):
    """Starts a file operation and waits for its end."""
    op = must(who, call, body).data["op"]

    def ended():
        return next((row for row in must(who, f"GET /servers/{GAME}/files/ops").data["ops"] if row["id"] == op["id"] and row["state"] != "running"), None)
    row = until(ended, 300, f"{call.split('?')[0]} ends")
    verify(row["state"] == "succeeded", f"{call.split('?')[0]} failed: {row.get('error')}")


@functools.lru_cache(None)
def plugin_url():
    with open(os.path.join(ROOT, "game-stack.lock")) as f:
        return re.search(r"^LUCKPERMS_JAR_URL=(\S+)", f.read(), re.M)[1]


@group("live", "a running server: console, commands, players, permissions, schedules, live backup, restart, stop")
def live():
    base = f"/servers/{GAME}"
    guest = str(offline_uuid(PLAYER))
    with part("start, console and commands"):
        if status(GAME)["phase"] != "Running":
            must("opr", f"POST {base}/wake")
        up(GAME, 900)
        verify(b"data:" in must("opr", f"GET {base}/console").body, "the console of a running server shows no line")
        verify("players online" in must("opr", f"POST {base}/command", {"command": "list"}).data.get("output", ""), "the command list prints no players")
        do("opr", f"POST {base}/command", {"command": "op CovGuest"}, want="403 permission_command_needs_manager")
        must("own", f"POST {base}/command", {"command": "whitelist off"})
        do("opr", f"GET {base}/usage")
        do("@velocity", f"POST /internal/servers/{GAME}/ready")
    with part("a plugin from its address and a restart"):
        if "LuckPerms" not in json.dumps(must("mgr", f"GET {base}/extensions").data):
            landed("mgr", f"POST {base}/files/from-url", {"url": plugin_url(), "path": "plugins/LuckPerms.jar", "overwrite": True})
        before = pod_uid()
        must("own", f"POST {base}/restart")
        until(lambda: pod_uid() not in ("", before), 420, "the restart brings a new Pod")
        up(GAME, 600)
        verify("LuckPerms" in json.dumps(must("mgr", f"GET {base}/extensions").data), "the plugin is not listed")

    def rows(which):
        return [row["uuid"] for row in must("opr", f"GET {base}/access/{which}").data["players"]]

    def names():
        return must("opr", f"GET {base}/access/players").data["players"]

    with part("a player on the server"), Player(PLAYER) as guest_:
        until(lambda: guest_.fresh() and PLAYER in names(), 180, "the joined player is listed as online")
        do("opr", f"GET {base}/access/sources")
        must("opr", f"POST {base}/access/whitelist", {"action": "add", "player": PLAYER, "joined": True})
        verify(guest in rows("whitelist"), "the added player is not on the whitelist")
        must("opr", f"POST {base}/access/whitelist", {"action": "remove", "uuid": guest})
        verify(guest not in rows("whitelist"), "the removed player is still on the whitelist")
        until(lambda: guest_.fresh() and PLAYER in names(), 90, "the player is online again")
        must("opr", f"POST {base}/access/kick", {"player": PLAYER})
        must("opr", f"POST {base}/access/ban", {"action": "ban", "player": PLAYER, "joined": True})
        verify(guest in rows("ban"), "the banned player is not on the list")
        must("opr", f"POST {base}/access/ban", {"action": "pardon", "uuid": guest})
        verify(guest not in rows("ban"), "the pardoned player is still on the list")
    with part("permissions"):
        def seen():
            return must("mgr", f"GET {base}/access/luckperms/{PLAYER}").data
        must("mgr", f"POST {base}/command", {"command": "lp creategroup covgroup"})
        must("mgr", f"POST {base}/access/permission", {"action": "set", "player": PLAYER, "node": "coverage.test", "value": True})
        must("mgr", f"POST {base}/access/group", {"action": "add", "player": PLAYER, "group": "covgroup"})
        now = seen()
        verify("covgroup" in now["groups"] and any(row["node"] == "coverage.test" for row in now["permissions"]), f"LuckPerms shows {json.dumps(now)[:300]}")
        must("mgr", f"POST {base}/access/permission", {"action": "unset", "player": PLAYER, "node": "coverage.test"})
        must("mgr", f"POST {base}/access/group", {"action": "remove", "player": PLAYER, "group": "covgroup"})
        now = seen()
        verify("covgroup" not in now["groups"] and not any(row["node"] == "coverage.test" for row in now["permissions"]), f"LuckPerms still shows {json.dumps(now)[:300]}")
    with part("schedules"):
        plan = {"label": "coverage", "steps": [{"type": "command", "command": "say coverage"}], "weekdays": 127, "timezone": "UTC", "minute_of_day": 0, "enabled": True}
        number = must("mgr", f"POST {base}/schedules", plan).data["id"]

        def task_():
            return next(row for row in must("mgr", f"GET {base}/schedules").data["schedules"] if row["id"] == number)
        must("mgr", f"PUT {base}/schedules/{number}", {**plan, "label": "coverage changed"})
        verify(task_()["label"] == "coverage changed", "the changed schedule is not saved")
        must("mgr", f"POST {base}/schedules/{number}/run")

        def ran():
            row = task_()
            return row if row["run_state"] == "" and row["last_result"] else None
        verify(until(ran, 180, "the schedule runs")["last_result"] == "ok", f"the run ended with {task_()['last_result']}: {task_()['last_detail']}")
        must("mgr", f"DELETE {base}/schedules/{number}")
    with part("a backup of the running server"), job("backup"):
        must("opr", f"POST {base}/backup")
    with part("a stop with a player online is called off"), Player(PLAYER) as guest_:
        until(lambda: guest_.fresh() and PLAYER in names(), 180, "the player is online")
        must("mgr", f"POST {base}/stop")
        until(lambda: ask("mgr", f"DELETE {base}/stop").ok, 25, "the stop is called off", every=1)
        time.sleep(35)
        verify(status(GAME)["phase"] == "Running", "the server stopped although the stop was called off")
    with part("stop and force stop"):
        must("opr", f"POST {base}/stop")
        do("mgr", f"POST {base}/kill")
        reach(GAME, "Stopped")


def fetch(who, call, body=None):
    """Orders a download, waits for it and takes it."""
    ticket = must(who, call, body).data["ticket"]

    def ready():
        now = must(who, f"GET /exports/{ticket}").data
        if now["state"] == "failed":
            verify(False, f"{call.split('?')[0]}: the download failed: {now.get('message')}")
            raise Halt(call)
        return now["state"] == "ready"
    until(ready, 300, f"{call.split('?')[0]} is ready", every=1)
    return must(who, f"GET /exports/{ticket}/download")


@group("files", "a manager reads, writes, uploads, packs, moves and downloads files")
def files():
    base, me, box = f"/servers/{GAME}", "mgr", f"coverage-{tag()}"

    def names(path):
        return {row["name"] for row in must(me, f"GET {base}/files?path={path}").data["entries"]}

    words, blob = b"one\ntwo\n", secrets.token_bytes(300_000)
    with part("one file"):
        verify("server.properties" in names(""), "the world root is not listed")
        must(me, f"POST {base}/files/mkdir?path={box}")
        must(me, f"POST {base}/files/mkdir?path={box}/out")
        must(me, f"PUT {base}/file?path={box}/a.txt", {"content": base64.b64encode(words).decode(), "content_sha256": sha(words)})
        verify(base64.b64decode(must(me, f"GET {base}/file?path={box}/a.txt").data["content"]) == words, "the file reads back differently")
        must(me, f"POST {base}/files/rename?path={box}/a.txt", {"to": f"{box}/b.txt"})
        verify(names(box) == {"b.txt", "out"}, "the renamed file is not where it belongs")
        verify("b.txt" in json.dumps(must(me, f"GET {base}/files/search?path={box}&q=b.txt").data["entries"]), "the search does not find the file")
    with part("uploads"):
        must(me, f"PUT {base}/files/upload?path={box}/whole.bin", raw=blob)
        half = len(blob) // 2
        upload = f"{base}/files/uploads/" + must(me, f"POST {base}/files/uploads?path={box}/parts.bin", {"size": len(blob)}).data["id"]
        must(me, f"PUT {upload}?offset=0", raw=blob[:half])
        verify(must(me, f"GET {upload}").data["received"] == half, "the upload forgot its first part")
        must(me, f"PUT {upload}?offset={half}", raw=blob[half:])
        landed(me, f"POST {upload}/commit", {})
        verify(fetch(me, f"POST {base}/files/download?path={box}/parts.bin").body == blob, "the uploaded file comes back differently")
        upload = f"{base}/files/uploads/" + must(me, f"POST {base}/files/uploads?path={box}/dropped.bin", {"size": 10}).data["id"]
        must(me, f"DELETE {upload}")
        do(me, f"GET {upload}", want="404")
    with part("archives, copies and downloads from an address"):
        landed(me, f"POST {base}/files/zip", {"paths": [f"{box}/b.txt"], "to": f"{box}/pack.zip"})
        landed(me, f"POST {base}/files/transfer", {"op": "copy", "paths": [f"{box}/pack.zip"], "to": f"{box}/out"})
        landed(me, f"POST {base}/files/transfer", {"op": "move", "paths": [f"{box}/whole.bin"], "to": f"{box}/out"})
        verify("whole.bin" not in names(box) and {"pack.zip", "whole.bin"} <= names(f"{box}/out"), "copy and move did not do what they were asked")
        landed(me, f"POST {base}/files/unzip?path={box}/out/pack.zip", {"overwrite": True})
        verify("b.txt" in json.dumps(must(me, f"GET {base}/files/search?path={box}/out&q=b.txt").data["entries"]), "the archive did not contain the file")
        landed(me, f"POST {base}/files/from-url", {"url": plugin_url(), "path": f"{box}/plugin.jar", "overwrite": True})
        verify("plugin.jar" in names(box), "the file from the address is missing")
        op = must(me, f"POST {base}/files/from-url", {"url": plugin_url(), "path": f"{box}/cancelled.jar"}).data["op"]["id"]
        must(me, f"DELETE {base}/files/ops/{op}")
        rows = until(lambda: [r for r in must(me, f"GET {base}/files/ops").data["ops"] if r["id"] == op and r["state"] != "running"], 60, "the cancelled download ends")
        verify(rows[0]["error"]["code"] == "download_cancelled" and "cancelled.jar" not in names(box), f"the cancelled download ended as {rows[0]}")
        got = fetch(me, f"POST {base}/files/download", {"paths": [f"{box}/b.txt", f"{box}/out"]})
        verify(got.size > len(blob) // 2 and got.body[:2] in (b"\x1f\x8b", b"PK"), f"several files come as {got.size} bytes of {got.kind}")
    with part("delete a file"):
        must(me, f"DELETE {base}/file?path={box}/b.txt")
        do(me, f"GET {base}/file?path={box}/b.txt", want="404")


@group("paper", "a manager changes and restores a value of Paper's global configuration")
def paper():
    page, key = f"/servers/{GAME}/config/paper-global", "player-auto-save.rate"
    now = must("mgr", f"GET {page}").data
    was = now["values"][key]
    must("mgr", f"PATCH {page}", {"values": {key: 1234}, "expect_sha256": now["sha256"]})
    now = must("mgr", f"GET {page}").data
    verify(now["values"][key] == 1234, f"the saved value reads {now['values'][key]}")
    must("mgr", f"PATCH {page}", {"values": {key: was}, "expect_sha256": now["sha256"]})
    verify(must("mgr", f"GET {page}").data["values"][key] == was, "the restored value is not saved")


def present():
    return [row for row in must("own", f"GET /backups?server={GAME}&limit=100").data["backups"] if row["status"] == "present"]


@group("backups", "backups are taken, downloaded, restored and deleted, and a woken server is stopped at once")
def backups():
    base = f"/servers/{GAME}"
    with part("a backup ordered by the operations caller"), job("backup"):
        must("@ops", f"POST /internal/servers/{GAME}/backup", {"os_user": "coverage"})
    with part("downloads"):
        for who, call in (("mgr", f"POST {base}/backups/{present()[0]['id']}/export"), ("own", f"POST {base}/world/export")):
            got = fetch(who, call)
            verify(got.size > 1000 and got.body[:2] in (b"\x1f\x8b", b"PK"), f"{call.split(' ')[1]} gives {got.size} bytes of {got.kind}")
        if f"DELETE {API}/servers/{{name}}/exports" in contract().ops:
            ticket = must("mgr", f"POST {base}/world/export").data["ticket"]
            must("mgr", f"DELETE {base}/exports")

            def ended():
                now = ask("mgr", f"GET /exports/{ticket}")
                return not now.ok or now.data["state"] == "failed"
            until(ended, 90, "the ended download is gone")
    with part("restore a chosen backup"), job("restore"):
        must("mgr", f"POST {base}/restore-backup", {"backup_id": present()[0]["id"], "safety_snapshot": False})
    with part("a restore ordered by the operations caller"), job("restore"):
        must("@ops", f"POST /internal/servers/{GAME}/restore")
    with part("delete a backup"):
        kept = present()
        must("mgr", f"DELETE /backups/{kept[-1]['id']}")
        verify(kept[-1]["id"] not in [row["id"] for row in present()], "the deleted backup is still listed as present")
    with part("a player, then an operator starts the server and the Owner stops it at once"):
        for who, call, body in (("@velocity", f"POST /internal/servers/{GAME}/wake", {"mc_uuid": linked("own")}), ("opr", f"POST {base}/wake", None)):
            must(who, call, body)
            until(lambda: status(GAME)["phase"] in ("Starting", "Running"), 180, f"the server woken by {who} starts")
            must("owner", f"POST {base}/emergency-stop", {"confirm": GAME})
            reach(GAME, "Stopped")
        page = must("opr", f"GET {base}/console/history").data
        verify(base64.b64decode(page["content"]), "a server that ran has no stored log")


def tarball(**entries):
    out = io.BytesIO()
    with tarfile.open(fileobj=out, mode="w") as tar:
        for name, body in entries.items():
            info = tarfile.TarInfo(name.replace("_", "."))
            info.size, info.mode = len(body), 0o644
            tar.addfile(info, io.BytesIO(body))
    return gzip.compress(out.getvalue())


def tools_ready():
    rows = json.loads(kubectl("-n felis get jobs -o json"))["items"]
    return any(row["metadata"]["name"].startswith("felis-build-tools") and row["status"].get("succeeded") for row in rows)


@group("images", "an image is submitted, approved, built and scanned; another is refused, one build is cancelled")
def images():
    recipe = b"FROM scratch\nCOPY hello.txt /hello.txt\n"
    pack = tarball(Dockerfile=recipe, hello_txt=b"hello from the coverage run\n")

    def submit():
        return must("own", "POST /me/submissions", {"display_name": f"coverage {tag()}"}).data["id"]

    def build():
        return must("adm", f"GET /images/build/{S['builds'][tag()]}").data

    with part("submit and approve"):
        until(tools_ready, 900, "the build tools are copied to the registry", every=10)
        verify(must("own", "GET /me/submissions/limits").data["max_context_bytes"] > len(pack), "the size limit is smaller than a tiny image")
        number = submit()
        mine = f"/me/submissions/{number}/context/upload"
        half = len(pack) // 2
        must("own", f"PUT {mine}?offset=0", raw=pack[:half])
        do("own", f"GET {mine}")
        must("own", f"PUT {mine}?offset={half}", raw=pack[half:])
        must("own", f"POST {mine}/complete")
        verify(any(row["id"] == number for row in must("own", "GET /me/submissions").data["submissions"]), "the submission is not in the player's list")
        verify(any(row["id"] == number for row in must("adm", "GET /submissions?status=pending_review").data["submissions"]), "the submission waits for nobody")
        verify(must("adm", f"GET /submissions/{number}/context").body == pack, "the administrator reads other files than the player sent")
        got = must("adm", f"POST /submissions/{number}/approve", {"expected_digest": sha(pack)}).data
        S["builds"][tag()], S["context_ref"] = got["build_id"], got["context_ref"]
    with part("follow the build and read its scan"):
        page = f"/images/build/{S['builds'][tag()]}"
        until(lambda: ask("adm", f"GET {page}/logs").ok, 300, "the log of the build opens")
        verify(any(row["id"] == S["builds"][tag()] for row in must("adm", "GET /images/build").data["builds"]), "the build is not listed")
        until(lambda: build()["status"] not in ("pending", "building"), 1200, "the build ends", every=10)
        verify(build()["status"] == "succeeded", f"the build ended as {build()['status']}: {build().get('error')}")
        for page_ in ("scan", "scan/report", "sbom"):
            do("adm", f"GET {page}/{page_}")
        verify(build()["image_ref"] in json.dumps(must("adm", "GET /images").data), "the built image is not offered")
    with part("build directly and cancel"):
        body = {"image_ref": f"registry.felis.svc:5000/coverage/{RUN['mode']}:1", "dockerfile": recipe.decode(), "context_ref": S["context_ref"]}
        number = must("adm", "POST /images/build", body).data["id"]
        must("adm", f"POST /images/build/{number}/cancel")
        until(lambda: must("adm", f"GET /images/build/{number}").data["status"] == "cancelled", 120, "the build is cancelled")
    with part("allow an image by hand"):
        ref = "docker.io/library/busybox:1.36"
        must("adm", "POST /images", {"image_ref": ref})
        verify(ref in json.dumps(must("adm", "GET /images").data), "the allowed image is not listed")
        must("adm", f"DELETE /images?ref={urllib.parse.quote(ref, safe='')}")
        verify(ref not in json.dumps(must("adm", "GET /images").data), "the removed image is still listed")
    with part("refuse and withdraw submissions"):
        number = submit()
        must("own", f"POST /me/submissions/{number}/context", raw=pack)
        must("adm", f"POST /submissions/{number}/reject", {"reason": "coverage"})
        row = next(row for row in must("own", "GET /me/submissions").data["submissions"] if row["id"] == number)
        verify((row["status"], row["reject_reason"]) == ("rejected", "coverage"), f"the player sees {row['status']}: {row['reject_reason']}")
        must("adm", f"DELETE /submissions/{number}")
        number = submit()
        must("own", f"DELETE /me/submissions/{number}")
        verify(all(row["id"] != number for row in must("own", "GET /me/submissions").data["submissions"]), "the withdrawn submission is still listed")


@group("settings", "every setting is changed, takes effect, and is restored")
def settings():
    with part("hosting, players and language"):
        swap("/settings/features", "allowSubmissions", False)
        now = must("owner", "GET /settings/entry-policy").data["offlineAction"]
        swap("/settings/entry-policy", "offlineAction", "wake" if now == "disconnect" else "disconnect")
        swap("/settings/wake-policy", "maxRunningServers", 7)
        swap("/settings/self-service", "max_servers", 9)
        swap("/settings/failover", "afterMinutes", 30)
        swap("/settings/default-language", "language", "zh-CN",
             lambda: verify(must("anon", "GET /panel/language").data.get("language") == "zh-CN", "the panel is not offered in the default language"))
        swap("/settings/branding", "name", "Coverage Games",
             lambda: verify("Coverage Games" in json.dumps(must("anon", "GET /branding").data, ensure_ascii=False), "visitors do not see the new name"))
    with part("API keys off and on"):
        do("own_key", "GET /me")
        swap("/settings/api-tokens", "enabled", False, lambda: do("own_key", "GET /me", want="401|403"))
        do("own_key", "GET /me")
    with part("backup rules"):
        was = must("owner", "GET /settings/archive-policy").data
        swap("/settings/archive-policy", "manualKeep", was["manualKeep"] + 1)
        must("owner", "DELETE /settings/archive-policy")
        verify(must("owner", "GET /settings/archive-policy").data["source"] == "host", "the reset rules still come from the panel")
        change("/settings/archive-policy", **{k: v for k, v in was.items() if k not in ("source", "revision")})
        verify(must("owner", "GET /settings/archive-policy").data["manualCooldownMinutes"] == 0, "the restored rules are not saved")
    with part("mail"):
        swap("/settings/smtp", "max_per_hour", 77)
        now = must("owner", "GET /settings/smtp").data
        since = time.time()
        fields = contract().fields(f"POST {API}/settings/smtp/test")
        to = must("owner", "POST /settings/smtp/test", {k: v for k, v in now.items() if k in fields}).data["sent_to"]
        verify(to, "the test names no recipient")
        verify(any(int(name.split(".")[0]) / 1e9 >= since for name in os.listdir(MAIL)), "the relay received no test mail")
        must("owner", "DELETE /settings/smtp")
        verify(must("owner", "GET /settings/smtp").data["source"] != "panel", "the removed relay is still in use")
        mail_relay()
    with part("login sources"):
        now = must("owner", "GET /settings/auth-sources").data["sources"]
        change("/settings/auth-sources", sources=[{**row, "prefix": "COV"} if row["tag"] == "lab" else row for row in now])
        verify("COV" in [row["prefix"] for row in must("owner", "GET /settings/auth-sources").data["sources"]], "the new prefix is not saved")
        change("/settings/auth-sources", sources=now)
        verify("COV" not in [row["prefix"] for row in must("owner", "GET /settings/auth-sources").data["sources"]], "the old prefix is not restored")
        verify(must("owner", "POST /settings/auth-sources/test", lab_source()).data["ok"], "the login source is reported as unusable")
    with part("heartbeat"):
        change("/settings/heartbeat", url=f"http://{RUNNER}:18080/heartbeat")
        now = must("owner", "GET /settings/heartbeat").data
        verify(now["set"] and RUNNER in now["display"], f"the saved heartbeat reads {now['display']}")
        must("owner", "DELETE /settings/heartbeat")
        verify(not must("owner", "GET /settings/heartbeat").data["set"], "the removed heartbeat is still set")
    with part("update window"):
        window = {"start": in_hours(24), "end": in_hours(26)}
        must("owner", "PUT /updates/window", window)
        now = must("owner", "GET /updates/window").data
        verify(now["start"][:19] == window["start"][:19] and now["end"][:19] == window["end"][:19], f"the saved window reads {now}")
        must("owner", "PUT /updates/window", {"start": None, "end": None})
        verify(must("owner", "GET /updates/window").data["start"] is None, "the removed window is still set")
    with part("player blacklist"):
        must("owner", "POST /settings/player-blacklist", {"source": "lab", "player": "covbanned", "reason": "coverage"})
        row = next(row for row in must("owner", "GET /settings/player-blacklist").data["entries"] if row["username"].endswith("covbanned"))
        for who in ("@velocity", "@limbo"):
            verify(must(who, f"GET /internal/player/blacklist/{row['mc_uuid']}").data["blacklisted"], "the proxy does not learn of the blacklist")
        must("owner", f"DELETE /settings/player-blacklist/{row['mc_uuid']}")
        verify(not must("@velocity", f"GET /internal/player/blacklist/{row['mc_uuid']}").data["blacklisted"], "the proxy still bars the removed player")


TASKS = "/settings/node-control/tasks"


def order(action, **params):
    return {"action": action, "name": "", "params": params, "secrets": {}, "confirmMaintenance": True}


def ended(number, secs=600):
    def over():
        now = must("owner", f"GET {TASKS}/{number}").data
        return now if now["state"] != "running" else None
    return until(over, secs, f"the platform task {number} ends")


@group("tasks", "platform tasks run, report, hand out their file and can be retried")
def tasks():
    with part("a health check"):
        verify(must("owner", "GET /settings/node-control").data["available"], "platform tasks are not available")
        got = ended(must("owner", f"POST {TASKS}", order("doctor")).data["id"])
        verify(got["state"] == "succeeded", f"the health check ended as {got['state']}: {got.get('error')}")
        verify(any(row["id"] == got["id"] for row in must("owner", f"GET {TASKS}").data["tasks"]), "the task is not listed")
    with part("a support bundle"):
        got = ended(must("owner", f"POST {TASKS}", order("support-bundle", serverLogs="true")).data["id"])
        verify(got["state"] == "succeeded", f"the support bundle ended as {got['state']}: {got.get('error')}")
        bundle = must("owner", f"GET {TASKS}/{got['id']}/artifact")
        verify(bundle.size > 1000, f"the support bundle has {bundle.size} bytes")
    with part("a task that fails and its retry"):
        first = ended(must("owner", f"POST {TASKS}", order("db-verify", bundle="felis-db-20200101T000000Z-daily.tar")).data["id"])
        verify(first["state"] == "failed" and first.get("error"), f"checking a missing backup ended as {first['state']}")
        again = ended(must("owner", f"POST {TASKS}/{first['id']}/retry").data["id"])
        verify(again["state"] == "failed", f"the retry ended as {again['state']}")
        # The Jobs of both would count as failed work when the scenario looks at the health of the platform.
        left = " ".join("felis-db-verify-" + task["id"].removeprefix("k8s-") for task in (first, again))
        kubectl(f"-n felis delete job {left} --ignore-not-found --timeout=60s")
    with part("a task ordered by the operations caller"):
        number = must("@ops", "POST /internal/host-tasks", order("domain-check")).data["id"]
        until(lambda: any(row["id"] == number and row["state"] != "running" for row in must("@ops", "GET /internal/host-tasks").data["tasks"]), 300, "the task ends")


@group("platform", "the platform overview, its reports, the audit log and the off-site key")
def platform():
    with part("overview and alerts"):
        alerts = must("owner", "GET /platform/host").data["alerts"]
        key = alerts[0]["key"] if alerts else "alerts/relay"
        must("owner", "POST /platform/host/quiet", {"until": in_hours(1)})
        verify(must("owner", "GET /platform/host").data.get("quietUntil"), "the pause of the alerts is not shown")
        must("owner", "POST /platform/host/quiet", {"until": None})
        verify(not must("owner", "GET /platform/host").data.get("quietUntil"), "the lifted pause is still shown")
        must("owner", "POST /platform/host/ignore", {"key": key, "ignored": True})
        verify(key in json.dumps(must("owner", "GET /platform/host").data), "the ignored alert is not shown")
        must("owner", "POST /platform/host/ignore", {"key": key, "ignored": False})
    with part("reports"):
        for call in ("GET /platform/db-backup", "GET /updates/report"):
            do("owner", call)
    with part("audit log"):
        verify(must("owner", "GET /platform/audit?limit=5&action=server.create").data["entries"], "the audit log has no created server")
        today = time.strftime("%Y-%m-%d", time.gmtime())
        rows = must("owner", f"GET /platform/audit-export?since={today}").body.splitlines()
        verify(len(rows) > 5 and all(isinstance(json.loads(row), dict) for row in rows[:50]), f"the exported log has {len(rows)} rows")
    with part("off-site key"):
        do("owner", "POST /platform/offsite/key", want="404")
        key = kubectl("-n felis exec deploy/felis-api -c api -- /usr/local/bin/felis offsite keygen").strip().splitlines()[-1].strip()
        kubectl(f"-n felis create secret generic felis-offsite --from-literal=key={shlex.quote(key)}")
        try:
            verify(must("owner", "POST /platform/offsite/key").data["key"] == key,"the stored off-site key is not handed out")
        finally:
            kubectl("-n felis delete secret felis-offsite")


@group("inside", "the proxy, the lobby and the operations caller get what they ask the internal address for")
def inside():
    own, guest = linked("own"), str(offline_uuid(PLAYER))
    verify(GAME in [row["name"] for row in must("@velocity", "GET /servers").data["servers"]], "the proxy does not learn of the server")
    for page in ("status", "menu"):
        verify(must("@velocity", f"GET /internal/servers/{GAME}/{page}").data["name"] == GAME, f"the {page} is another server's")
    do("@velocity", f"GET /internal/player/menu-access/{own}")
    for who in ("@velocity", "@limbo"):
        verify(must(who, f"GET /internal/account/link/status/{own}").data["linked"], "a linked player is not known as linked")
        do(who, "GET /internal/settings/entry-policy")
    verify("console.play.test" in must("@velocity", "GET /internal/console-urls").data["panel_url"], "players are sent to another panel address")
    with part("codes for a player who signs in"):
        profile = must("@nobody", f"GET /session/minecraft/hasJoined?username={PLAYER}&serverId=coverage{tag()}").data
        verify(profile["name"].endswith(PLAYER) and re.fullmatch("[0-9a-f]{32}", profile["id"]), f"the joined player is {profile['name']} with {profile['id']}")
        do("@velocity", "POST /internal/account/link/code", {"mc_uuid": guest})
        do("@limbo", "POST /internal/account/link/code", {"mc_uuid": str(uuid.UUID(profile["id"]))})
        do("@limbo", "POST /internal/account/link/code", {"mc_uuid": NOBODY}, want="403 player_not_joined")
    with part("who may start a server"):
        must("@velocity", f"POST /internal/servers/{GAME}/join-event", {"mc_uuid": own})
        must("own", f"PUT /servers/{GAME}/allowlist/{own}", {"can_wake": True})
        rows = {row["mc_uuid"]: row["can_wake"] for row in must("own", f"GET /servers/{GAME}/allowlist").data["entries"]}
        verify(rows.get(own) is True, f"the list of players who may start the server reads {rows}")


@group("moving", "an account moves to another one after each kind of confirmation")
def moving():
    source, target = ("srcc", "dstc") if community() else ("srct", "dstt")
    page = "/account/migrate"

    def start():
        must("@velocity", "POST /internal/account/migrate/start", {"mc_uuid": linked(source)})

    with part("confirmed by mail"):
        start()
        verify(must(source, f"GET {page}").data["active"], "the started move is not shown")
        since = time.time()
        must(source, f"POST {page}/confirm/otp/start")
        must(source, f"POST {page}/confirm/otp/verify", {"code": mailed(address(source), since)})
    with part("confirmed with the authenticator"):
        start()
        must(source, f"POST {page}/confirm/totp", lambda: one_time_code(source))
        verify(must(source, f"GET {page}").data["state"] == "confirmed", "the confirmed move is not shown as confirmed")
    with part("confirmed with a passkey and carried out"):
        key = new_passkey(source)
        start()
        do(source, f"POST {page}/confirm/otp/start", want="409 passkey_required")
        options = must(source, f"POST {page}/confirm/passkey/begin").data
        must(source, f"POST {page}/confirm/passkey/finish", {"assertion": key.sign(options, site_of(source))})
        code = must(source, f"POST {page}/issue-code", {"target_user_id": S["users"][target]}).data["code"]
        must(target, f"POST {page}/redeem", {"code": code})
        want = "cov-claim" if community() else "cov-mig"
        verify(want in [row["name"] for row in must(target, "GET /me/servers").data["servers"] if row["owned"]], f"{want} did not move with the account")
        do(source, "GET /me", want="401|403")


@group("callers", "a machine token opens its own operations only, and each address serves its own operations only")
def callers():
    machines = ("velocity", "limbo", "build", "ops")
    probes = 0
    for op, spec in contract().ops.items():
        method, path = op.split(" ")
        url, body = filled(path), BROKEN if contract().media(op) else None
        if contract().takes(op, "serviceToken"):
            for who, want in [("@nobody", "401"), ("@garbage", "401")] + [(f"@{name}", "403 wrong_caller") for name in machines if name not in spec["x-felis-callers"]]:
                probes += 1
                answer = ask(who, f"{method} {url}", body)
                if not fits(answer, want):
                    fault("exercise", op, who, f"wanted {want}, got {answer}")
        if not contract().inside(op):
            answer = send("internal", method, url, {}, body)
        elif not contract().outside(op):
            answer = send("external", method, url, caller("owner")[1], body)
        else:
            continue
        probes += 1
        if answer.status not in (404, 405) and answer.kind != "text/html":
            fault("exercise", op, "the other address", f"answers {answer}")
    print(f"  {probes} probes")
    verify(probes > 250, f"only {probes} probes")


@group("owner", "the Owner exchanges the password for an authenticator and back")
def owner():
    door = stranger("owner")
    with part("authenticator instead of the password"):
        verify(must("owner", "GET /account/password").data["enabled"], "the Owner's password is not shown as set")
        enroll("owner")
        verify(must("owner", "GET /account/totp").data["enabled"], "the Owner's authenticator is not enabled")
        must("owner", "DELETE /account/password")
        do(door, "POST /auth/password/login", {"email": "owner", "password": OWNER_PASSWORD}, want="400|401|403")
        S["sessions"]["owner"] = must(door, "POST /auth/totp/login", lambda: {"email": "owner", **one_time_code("owner")}).session
        keep()
    with part("the password again"):
        must("owner", "POST /account/password", {"password": OWNER_PASSWORD})
        must("owner", "DELETE /account/totp")
        S["sessions"]["owner"] = must(door, "POST /auth/password/login", {"email": "owner", "password": OWNER_PASSWORD}).session
        keep()
    with part("the API keys after a changed sign-in"):
        for key in ("owner_key", "owner_akey"):
            do(key, "GET /me", want="401")
            issue(key)
            do(key, "GET /me")


# Only a Job with its one-time address can call these; the counters of felis-api show that it did.
ONE_TIME = ("GET /api/v1/internal/file-uploads/{id}", "DELETE /api/v1/internal/file-uploads/{id}", "POST /api/v1/internal/file-browser/{id}",
            "PUT /api/v1/internal/exports/{id}", "GET /api/v1/internal/submissions/{id}/context")


def handled():
    """How often felis-api answered each operation of the internal address with success."""
    total = collections.Counter()
    for ip in kubectl("-n felis get pods -l app.kubernetes.io/component=api -o jsonpath='{.items[*].status.podIP}'").split():
        for line in host(f"curl -sS -m 20 http://{ip}:8081/metrics").splitlines():
            found = re.fullmatch(r"felis_http_requests_total\{(.*)\} (\S+)", line)
            row = dict(re.findall(r'(\w+)="([^"]*)"', found[1])) if found else {}
            if row.get("face") == "internal" and row["code"].startswith("2"):
                total[f"{row['method']} {row['route'].split(' ')[-1]}", row["code"]] += float(found[2])
    return total


def exercise(mode, *only):
    begin("exercise", mode)
    before = handled()
    for who in ("own", "adm", "srcc" if community() else "srct"):
        linked(who)
    for name, (title, run) in GROUPS.items():
        if only and name not in only:
            continue
        RUN["group"] = name
        with part(f"{name}: {title}"):
            run()
        done(f"{mode}/{name}")
        flush_faults()
    RUN["group"] = ""
    for (op, code), count in handled().items():
        more = count - before[op, code] if count >= before[op, code] else count
        if op in ONE_TIME and more > 0:
            append(LEDGER, {"phase": "exercise", "mode": mode, "op": op, "actor": f"a Job, {more:.0f} times", "server": "", "status": int(code), "code": ""})
    done(f"exercise/{mode}")


# ---------------------------------------------------------------- verdicts

DISTRIBUTED = ("distributed_unavailable", "needs an installation with several nodes")
TEAM = ("feature_disabled", "exists in community mode only")


def exemption(op, mode):
    """The answer that takes the place of a success, and why."""
    if "/nodes" in op or "/migrations" in op:
        return 503, *DISTRIBUTED
    if mode == "team" and op in COMMUNITY_ONLY:
        return 403, *TEAM
    return None


def tally():
    rows = collections.defaultdict(list)
    for row in lines_of(LEDGER):
        rows[row["op"], row["mode"]].append(row)
    return rows


def standing(op, mode, rows):
    """Whether the operation counts as proven in this mode, and the words for the table."""
    good = [row for row in rows if 200 <= row["status"] < 300]
    if good:
        best = min(good, key=lambda row: row["phase"] == "matrix")
        return True, f"{best['status']} {best['actor']}"
    excuse = exemption(op, mode)
    if excuse and any((row["status"], row["code"]) == excuse[:2] for row in rows):
        return True, f"{excuse[0]} {excuse[1]}"
    seen = collections.Counter(f"{row['status']} {row['code']}".strip() for row in rows)
    return False, ", ".join(f"{what} ({count})" for what, count in seen.most_common(3)) or "never called"


def complain(rows, what):
    for row in rows[:20]:
        print(f"{row['op']} [{', '.join(filter(None, row['who']))[:80]}] {row['what'][:260]}")
    if len(rows) > 20:
        print(f"and {len(rows) - 20} more in coverage-faults.jsonl")
    print(what)
    sys.exit(1 if rows else 0)


def verdict(kind, mode, name=""):
    """Fails when the calls of this mode found a fault of the kind, or when they were not made."""
    needed = {"access": [f"matrix/{mode}"], "exercise": [f"{mode}/{name}"]}.get(kind, [f"matrix/{mode}", f"exercise/{mode}"])
    for step in needed:
        if step not in S["done"]:
            sys.exit(f"{step} did not reach its end")
    calls = sum(1 for row in lines_of(LEDGER) if row["mode"] == mode and (kind != "access" or row["phase"] == "matrix"))
    if calls < 1000:
        sys.exit(f"only {calls} calls")
    rows = [row for row in lines_of(FAULTS) if (row["kind"], row["mode"]) == (kind, mode) and (kind != "exercise" or row["group"] == name)]
    complain(rows, f"{len(rows)} faults in {calls} calls")


def missing(mode):
    rows = tally()
    left = [(op, words) for op in contract().ops for good, words in [standing(op, mode, rows[op, mode])] if not good]
    for op, words in left:
        print(f"{op}: {words}")
    print(f"{len(contract().ops) - len(left)} of {len(contract().ops)} operations proven in {mode} mode")
    sys.exit(1 if left else 0)


def report(*modes):
    rows, modes = tally(), modes or MODES
    print(f"{'operation':<78}", *(f"{mode + ' mode':<34}" for mode in modes))
    without = []
    for op in sorted(contract().ops, key=lambda op: op.split(" ")[::-1]):
        cells = []
        for mode in modes:
            good, words = standing(op, mode, rows[op, mode])
            excuse = exemption(op, mode)
            cells.append(words if good else "NONE")
            if not any(200 <= row["status"] < 300 for row in rows[op, mode]):
                without.append(f"{op} in {mode} mode: {excuse[2] if good else 'NOT PROVEN, ' + words}")
        print(f"{op:<78}", *(f"{cell[:33]:<34}" for cell in cells))
    print(f"\n{len(without)} operations without a success:")
    print("\n".join(without))
    faults = lines_of(FAULTS)
    print(f"\n{len(faults)} faults:")
    for row in faults:
        print(f"{row['mode']} {row['group'] or 'matrix'} {row['kind']}: {row['op']} [{', '.join(filter(None, row['who']))}] {row['what']}")


def groups():
    for name, (title, _) in GROUPS.items():
        print(f"{name}\t{title}")


# ---------------------------------------------------------------- the command line of the binary

# Commands a run on one machine starts nowhere, with the reason; for them the help text has to do.
HELP_ONLY = {
    "nano": "runs in the Felis-nano container; the nano scenario covers it",
    "restore-host": "replaces the whole installation; the offsite scenario covers it",
    "archive-serve": "runs only with backup storage shared by several nodes",
    "node-io": "runs only with several nodes",
    "controller-watch": "runs only with controller high availability; the ha scenarios cover it",
    "hibernate": "runs only when an idle server is frozen",
    "quit-game": "runs only when a server of a version that hangs on SIGTERM stops; the software scenarios cover it",
    "init-volume": "runs only for servers with a changed volume layout",
}


def command_names(path):
    with open(path) as f:
        table = re.search(r"var commands = map\[string\][^{]*\{(.*?)\n\}", f.read(), re.S)[1]
    names = re.findall(r'^\s*"([\w-]+)":', table, re.M)
    if len(names) < 30:
        sys.exit(f"only {len(names)} commands: {names}")
    with open(COMMANDS, "w") as f:
        f.write("\n".join(names) + "\n")
    print(" ".join(names))


def documents(path):
    """The Pods of a watch, one JSON document after the other; the last may be cut off."""
    with open(path) as f:
        rows, decoder, at = f.read(), json.JSONDecoder(), 0
    while (at := rows.find("{", at)) >= 0:
        try:
            row, at = decoder.raw_decode(rows, at)
        except ValueError:
            at = rows.find("\n{\n", at) + 1
            if at == 0:
                return
            continue
        yield from row.get("items", [row])


def subcommand(container, names):
    words = (container.get("command") or []) + (container.get("args") or [])
    for at, word in enumerate(words):
        if os.path.basename(word) == "felis":
            return next((w for w in words[at + 1:at + 2] if w in names), None)
    return words[0] if words and not container.get("command") and words[0] in names else None


def run_by_pods(names):
    """The subcommands containers of the cluster ran to a good end or are serving."""
    proven = {}
    for pod in documents(PODS):
        states = {row["name"]: row for key in ("initContainerStatuses", "containerStatuses") for row in pod.get("status", {}).get(key) or []}
        for container in (pod["spec"].get("initContainers") or []) + pod["spec"]["containers"]:
            name, state = subcommand(container, names), states.get(container["name"], {})
            ended_ = state.get("state", {}).get("terminated", {}).get("exitCode") == 0
            if name and (ended_ or state.get("ready")):
                proven[name] = f"{pod['metadata']['namespace']}/{pod['metadata']['name']}"
    return proven


def commands():
    with open(COMMANDS) as f:
        names = f.read().split()
    direct = set()
    if os.path.exists(DIRECT):
        with open(DIRECT) as f:
            direct = set(f.read().split())
    pods, left = run_by_pods(names), []
    for name in names:
        if name in direct:
            words = "called by this run"
        elif name in pods:
            words = f"ran in {pods[name]}"
        elif name in HELP_ONLY:
            words = f"help text only: {HELP_ONLY[name]}"
        else:
            words = "NOT RUN"
            left.append(name)
        print(f"felis {name:<20} {words}")
    if left:
        sys.exit("not run: " + " ".join(left))


PHASES = {"contract": read_contract, "names": command_names, "serve": serve, "world": world, "mode": switch, "matrix": matrix, "exercise": exercise,
          "groups": groups, "verdict": verdict, "missing": missing, "report": report, "commands": commands}

if __name__ == "__main__":
    try:
        PHASES[sys.argv[1]](*sys.argv[2:])
    except (Halt, Absent) as stop:
        sys.exit(f"ended at: {stop}")
    finally:
        flush_faults()
