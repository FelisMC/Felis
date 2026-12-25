#!/usr/bin/env python3
"""Mod pack uploads, image builds and mail for images.sh; FELIS_BASE is the panel, HUNT_ROOT holds sessions and what was built."""
import base64, email, email.policy, hashlib, http.client, http.cookiejar, io, json, os, re, socketserver, ssl, sys, tarfile, threading, time, urllib.error, urllib.request

ROOT = os.environ["HUNT_ROOT"]
JRE = "registry.felis.svc:5000/mirror/eclipse-temurin:%s-jre"
MAIL_SETTINGS = "/api/v1/settings/smtp"


def once(jar, method, url, body, headers):
    cookies = http.cookiejar.MozillaCookieJar(os.path.join(ROOT, "jars", jar + ".jar"))
    if os.path.exists(cookies.filename):
        cookies.load(ignore_discard=True, ignore_expires=True)
    tls = urllib.request.HTTPSHandler(context=ssl._create_unverified_context())
    opener = urllib.request.build_opener(tls, urllib.request.HTTPCookieProcessor(cookies))
    req = urllib.request.Request(os.environ["FELIS_BASE"] + url, data=body, method=method, headers=headers)
    try:
        with opener.open(req, timeout=300) as res:
            status, data = res.status, res.read()
    except urllib.error.HTTPError as err:
        return err.code, err.read(), int(err.headers.get("Retry-After") or 5)
    except (OSError, http.client.HTTPException) as err:
        return 0, repr(err).encode(), 5
    cookies.save(ignore_discard=True, ignore_expires=True)
    return status, data, 0


def call(jar, method, url, body=None, headers=None):
    """Returns status and bytes and waits out a cooldown; a body that is not bytes goes out as JSON."""
    headers = dict(headers or {})
    if body is not None and not isinstance(body, bytes):
        body = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    elif body is not None:
        headers["Content-Type"] = "application/octet-stream"
    end = time.time() + 240
    while True:
        status, data, wait = once(jar, method, url, body, headers)
        if status != 429 or time.time() + wait > end:
            return status, data
        time.sleep(wait)


def must(jar, method, url, body=None):
    status, data = call(jar, method, url, body)
    if not 200 <= status < 300:
        sys.exit(f"{method} {url} -> HTTP {status}\n{data.decode(errors='replace')}")
    return json.loads(data) if data.strip() else {}


def memory():
    try:
        with open(os.path.join(ROOT, "images.json")) as f:
            return json.load(f)
    except FileNotFoundError:
        return {}


def remember(key, **facts):
    known = memory()
    known.setdefault(key, {}).update(facts)
    with open(os.path.join(ROOT, "images.json"), "w") as f:
        json.dump(known, f, indent=1)


def fact(key, field):
    value = memory().get(key, {}).get(field)
    if not value:
        sys.exit(f"no {field} is known for {key}; an earlier step failed")
    return value


def recall(key, field):
    print(fact(key, field))


def read(file):
    with open(file, "rb") as f:
        return f.read()


def pack(out, files, links=(), mode="w:gz"):
    options = {"compresslevel": 1} if mode == "w:gz" else {}
    with tarfile.open(out, mode, **options) as tar:
        for name, data in files.items():
            info = tarfile.TarInfo(name)
            info.size, info.mode, info.mtime = len(data), 0o644, int(time.time())
            tar.addfile(info, io.BytesIO(data))
        for name, target in links:
            info = tarfile.TarInfo(name)
            info.type, info.linkname = tarfile.SYMTYPE, target
            tar.addfile(info)


def ctx(out, kind, *args):
    """Writes a build context of the given kind."""
    lines, files = [f"FROM {JRE % 21}", "COPY lab-marker.txt /lab-marker.txt"], {"lab-marker.txt": f"{kind} {args}\n".encode()}
    if kind == "marker":
        files["lab-marker.txt"] = args[0].encode()
    elif kind == "padded":
        files["pad.bin"] = os.urandom(int(args[0]) << 20)
    elif kind == "fail":
        lines.append("RUN echo lab-$((6 * 7))-printed && exit 7")
    elif kind == "sleep":
        lines.append(f"RUN sleep {int(args[0])}")
    elif kind == "big":
        lines.append(f"RUN head -c {int(args[0])}M /dev/urandom > /blob")
    elif kind == "paper":
        jar, entrypoint, marker = args
        files = {"paper.jar": read(jar), "entrypoint.sh": read(entrypoint), "lab-marker.txt": marker.encode()}
        lines = [f"FROM {JRE % 25}", "COPY paper.jar /paper/paper.jar", "COPY entrypoint.sh /usr/local/bin/felis-entrypoint.sh",
                 "COPY lab-marker.txt /lab-marker.txt", "WORKDIR /data", "RUN chown 1000:1000 /data", "USER 1000:1000",
                 "ENV FELIS_GAME_PORT=25565 EULA=TRUE", 'ENTRYPOINT ["/bin/sh", "/usr/local/bin/felis-entrypoint.sh"]']
    elif kind == "truncated":
        files["pad.bin"] = os.urandom(200_000)
    elif kind not in ("notgzip", "nodocker", "symlink"):
        sys.exit(f"unknown kind {kind}")
    if kind != "nodocker":
        files["Dockerfile"] = ("\n".join(lines) + "\n").encode()
    pack(out, files, [("link", "/etc/passwd")] if kind == "symlink" else (), "w" if kind == "notgzip" else "w:gz")
    if kind == "truncated":
        os.truncate(out, os.path.getsize(out) // 2)


def create(jar, key):
    sub = must(jar, "POST", "/api/v1/me/submissions", {"display_name": f"lab {key}"})
    remember(key, submission=sub["id"], context=sub["context_ref"])
    print(sub["id"])


def send(jar, key, data, how):
    """Sends the parts and completes the upload; returns the first answer that is not 200, or the last one."""
    url = f"/api/v1/me/submissions/{fact(key, 'submission')}/context/upload"
    status, answer = call(jar, "GET", url)
    if status != 200:
        return status, answer
    at = json.loads(answer)
    offset = at["received"] if how == "resume" else 0
    if how == "resume" and not 0 < offset <= len(data):
        sys.exit(f"the panel holds {offset} of {len(data)} bytes; there is nothing to continue")
    while offset < len(data):
        part = data[offset:offset + at["part_max_bytes"]]
        digest = base64.b64encode(hashlib.sha256(part).digest()).decode()
        status, answer = call(jar, "PUT", f"{url}?offset={offset}", part, {"Content-Digest": f"sha-256=:{digest}:"})
        if status != 200:
            return status, answer
        offset = json.loads(answer)["received"]
        print(f"{offset} of {len(data)} bytes are up", flush=True)
        if how == "part":
            return status, answer
    return call(jar, "POST", url + "/complete")


def upload(jar, key, file, how="whole"):
    """whole starts at byte 0, part stops after the first part, resume continues where the panel stands."""
    data = read(file)
    status, answer = send(jar, key, data, how)
    text = answer.decode(errors="replace")
    if status != 200:
        sys.exit(f"HTTP {status}\n{text}")
    if how == "part":
        if json.loads(text)["received"] >= len(data):
            sys.exit("the first part already held the whole file, so this shows nothing")
        return
    sha = hashlib.sha256(data).hexdigest()
    if json.loads(text).get("context_sha256") != sha:
        sys.exit(f"the panel holds other bytes than {sha}\n{text}")
    remember(key, sha=sha)


def refused_upload(jar, key, file, status, text, how="whole"):
    got, answer = send(jar, key, read(file), how)
    answer = answer.decode(errors="replace")
    print(f"HTTP {got}\n{answer}")
    if got != int(status) or text.lower() not in answer.lower():
        sys.exit(f"expected HTTP {status} with {text!r}")


def approve(key, jar="anna"):
    """Reviews like an admin: downloads the pack, compares it with what was sent and approves those bytes."""
    url = f"/api/v1/submissions/{fact(key, 'submission')}"
    status, data = call(jar, "GET", url + "/context")
    sha = hashlib.sha256(data).hexdigest()
    if status != 200 or sha != fact(key, "sha"):
        sys.exit(f"the download answers HTTP {status} with {len(data)} bytes, sha256 {sha}; sent was {fact(key, 'sha')}")
    sub = must(jar, "POST", url + "/approve", {"expected_digest": sha})
    remember(key, build=sub["build_id"], image=sub["image_ref"])
    print(f"build {sub['build_id']} for {sub['image_ref']}")


def build(key, ref, new, jar="anna"):
    """Starts a build by hand from the context of KEY and remembers it as NEW."""
    body = {"image_ref": ref, "dockerfile": "# see the uploaded context", "context_ref": fact(key, "context")}
    got = must(jar, "POST", "/api/v1/images/build", body)
    remember(new, build=got["id"], image=got["image_ref"])
    print(f"build {got['id']} for {ref}")


def state(key):
    print(must("anna", "GET", f"/api/v1/images/build/{fact(key, 'build')}")["status"])


def ended(key, want, secs="900", text=""):
    """Waits until the build has ended as WANT, or any way with any, and its error holds TEXT."""
    url, end, last = f"/api/v1/images/build/{fact(key, 'build')}", time.time() + int(secs), None
    while True:
        status, data = call("anna", "GET", url)
        now = json.loads(data) if status == 200 else {}
        if now.get("status", status) != last:
            last = now.get("status", status)
            print(time.strftime("%H:%M:%S"), last, flush=True)
        if last in ("succeeded", "failed", "cancelled"):
            break
        if time.time() > end:
            sys.exit(f"the build has not ended within {secs}s: {data.decode(errors='replace')[:1500]}")
        time.sleep(3)
    error = now.get("error", "")
    print(error)
    if want not in ("any", last):
        sys.exit(f"expected {want}")
    if last == "failed" and text.lower() not in error.lower():
        sys.exit(f"the error does not name {text!r}")


def cancel(key):
    status, data = call("anna", "POST", f"/api/v1/images/build/{fact(key, 'build')}/cancel")
    print(f"HTTP {status}\n{data.decode(errors='replace')}")
    if status not in (200, 409):
        sys.exit(1)


def listed(key, want="yes"):
    """The image of KEY has to be on the whitelist, or with no it must not be."""
    ref, images = fact(key, "image"), must("anna", "GET", "/api/v1/images")["images"] or []
    print("\n".join(f"{i['image_ref']} enabled={i['enabled']}" for i in images))
    if any(i["image_ref"] == ref and i["enabled"] for i in images) != (want == "yes"):
        sys.exit(f"{ref} on the whitelist: expected {want}")


def seen(jar, key, status, text=""):
    """The submitter's own list has to show the build of KEY ended as STATUS with TEXT in its error."""
    page = must(jar, "GET", "/api/v1/me/submissions?limit=100")["submissions"]
    mine = next((s for s in page if s["id"] == fact(key, "submission")), None)
    print(json.dumps(mine, ensure_ascii=False, indent=1))
    if not mine or mine.get("build_status") != status or text not in mine.get("build_error", ""):
        sys.exit(f"expected {status} with {text!r}")


def pending(jar, key):
    """The pack has to wait for review and hold the bytes that were sent."""
    page = must(jar, "GET", "/api/v1/submissions?limit=100")["submissions"]
    sub = next((s for s in page if s["id"] == fact(key, "submission")), None)
    print(json.dumps(sub, ensure_ascii=False, indent=1))
    if not sub or sub.get("build_id") or sub.get("context_sha256") != fact(key, "sha"):
        sys.exit("expected a pack without a build, holding the bytes that were sent")


def log(key, text):
    """The build log has to hold TEXT within two minutes."""
    end, seen_lines = time.time() + 120, b""
    while text.encode() not in seen_lines:
        if time.time() > end:
            sys.exit(f"the log never showed {text!r}; its end is\n{seen_lines[-3000:].decode(errors='replace')}")
        status, seen_lines = call("anna", "GET", f"/api/v1/images/build/{fact(key, 'build')}/logs")
        if status != 200:
            print(f"HTTP {status} {seen_lines[:300]}", flush=True)
        time.sleep(3)
    print("found")


def answers(status, code, jar, method, url, body=None):
    """The panel has to answer exactly STATUS with CODE in the body."""
    got, data = call(jar, method, url, None if body is None else json.loads(body))
    text = data.decode(errors="replace")
    print(f"HTTP {got}\n{text[:2000]}")
    if got != int(status) or code not in text:
        sys.exit(f"expected HTTP {status} {code}")


def server(name, image, owner=None):
    """Creates a server from IMAGE, or with Paper on the volume when IMAGE is paper."""
    body = {"name": name, "subdomain": name, "memory": "1Gi", "storage": "2Gi", "acceptEula": True}
    if image == "paper":
        body["software"] = {"type": "paper", "minecraftVersion": "26.3"}
    else:
        body["image"] = image
    if owner:
        body["ownerId"] = owner
    print(must("main", "POST", "/api/v1/servers", body))


class Sink(socketserver.StreamRequestHandler):
    """Takes every message and appends it as one JSON line to the file in self.server.box."""
    lock = threading.Lock()

    def answer(self, line):
        self.wfile.write(line.encode() + b"\r\n")

    def handle(self):
        rcpt = []
        self.answer("220 lab.test ESMTP")
        while raw := self.rfile.readline():
            line = raw.decode(errors="replace").strip()
            verb = line.upper()
            if verb.startswith("EHLO"):
                self.answer("250-lab.test\r\n250 8BITMIME")
            elif verb.startswith("RCPT TO:"):
                rcpt.append(line[line.index("<") + 1:line.index(">")].lower())
                self.answer("250 ok")
            elif verb == "DATA":
                self.answer("354 go on")
                self.keep(rcpt)
                rcpt = []
                self.answer("250 taken")
            elif verb == "QUIT":
                self.answer("221 bye")
                return
            else:
                self.answer("250 ok")

    def keep(self, rcpt):
        data = b""
        while (line := self.rfile.readline()) and line != b".\r\n":
            data += line[1:] if line.startswith(b".") else line
        if not line:
            raise ConnectionError("the message broke off")
        msg = email.message_from_bytes(data, policy=email.policy.default)
        part = msg.get_body(preferencelist=("plain", "html"))
        text = part.get_content() if part else ""
        entry = {"at": time.time(), "rcpt": rcpt, "subject": str(msg["Subject"]), "body": text}
        with self.lock, open(self.server.box, "a") as f:
            f.write(json.dumps(entry, ensure_ascii=False) + "\n")


def sink(host, port, box):
    socketserver.ThreadingTCPServer.allow_reuse_address = True
    socketserver.ThreadingTCPServer.daemon_threads = True
    with socketserver.ThreadingTCPServer((host, int(port)), Sink) as listener:
        listener.box = box
        listener.serve_forever()


def smtp(host, port, sender):
    now = must("main", "GET", MAIL_SETTINGS)
    must("main", "PUT", MAIL_SETTINGS, {"host": host, "port": int(port), "from": sender, "username": "", "password": "",
                                        "require_tls": False, "max_per_hour": 200, "revision": now["revision"]})
    print("saved")


def matching(box, to, since, text=""):
    try:
        with open(box) as f:
            entries = [json.loads(line) for line in f if line.endswith("\n")]
    except FileNotFoundError:
        return []
    return [e for e in entries if e["at"] >= float(since) and to in e["rcpt"] and text in e["subject"] + "\n" + e["body"]]


def mail(box, to, since, text, secs):
    """A message to TO that holds TEXT has to arrive within SECS."""
    end = time.time() + int(secs)
    while not (hits := matching(box, to, since, text)):
        if time.time() > end:
            sys.exit(f"no message to {to} holds {text!r}; it got {[e['subject'] for e in matching(box, to, since)]}")
        time.sleep(2)
    print(f"{hits[-1]['subject']}\n{hits[-1]['body']}")


def mails(box, to, since, text, count):
    """Exactly COUNT messages to TO hold TEXT."""
    hits = matching(box, to, since, text)
    for e in hits:
        print(time.strftime("%H:%M:%S", time.localtime(e["at"])), e["subject"])
    if len(hits) != int(count):
        sys.exit(f"{len(hits)} messages to {to} hold {text!r}, expected {count}")


def code_from(box, to, since):
    end = time.time() + 90
    while time.time() < end:
        for e in reversed(matching(box, to, since)):
            if code := re.search(r"^\s*(\d{6})\s*$", e["body"], re.M):
                return code.group(1)
        time.sleep(1)
    sys.exit(f"no code reached {to} within 90s")


def verify(jar, address, box):
    """Proves an address for the account signed in as JAR."""
    since = time.time()
    must(jar, "POST", "/api/v1/account/email/start", {"email": address})
    must(jar, "POST", "/api/v1/account/email/verify", {"code": code_from(box, address, since)})
    print(f"{address} is verified")


def mailsignin(jar, address, box, who):
    """Signs in with a mailed code in the empty session JAR and expects the account WHO."""
    since = time.time()
    must(jar, "POST", "/api/v1/auth/email/start", {"email": address})
    code = code_from(box, address, since)
    remember(jar, code=code)
    must(jar, "POST", "/api/v1/auth/email/verify", {"email": address, "code": code})
    me = must(jar, "GET", "/api/v1/me")
    print(json.dumps(me, ensure_ascii=False)[:600])
    if me.get("username") != who or not me.get("email_verified"):
        sys.exit(f"expected {who} with a verified address")


commands = {f.__name__: f for f in (ctx, create, upload, refused_upload, approve, build, state, ended, cancel, listed, seen, pending,
                                    log, recall, answers, server, sink, smtp, mail, mails, verify, mailsignin)}
if __name__ == "__main__":
    commands[sys.argv[1]](*sys.argv[2:])
