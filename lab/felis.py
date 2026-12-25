#!/usr/bin/env python3
"""Panel API helper for the lab; FELIS_BASE is the panel, HUNT_ROOT holds sessions."""
import base64, hashlib, hmac, http.cookiejar, json, os, ssl, struct, sys, time, urllib.error, urllib.parse, urllib.request

ROOT = os.environ["HUNT_ROOT"]
BASE = os.environ["FELIS_BASE"]
PASSWORD = "lab-owner-password-1"


def path(*parts):
    return os.path.join(ROOT, *parts)


def call(jar, method, url, body=None):
    cookies = http.cookiejar.MozillaCookieJar(path("jars", jar + ".jar"))
    if os.path.exists(cookies.filename):
        cookies.load(ignore_discard=True, ignore_expires=True)
    ctx = ssl._create_unverified_context()
    opener = urllib.request.build_opener(urllib.request.HTTPSHandler(context=ctx), urllib.request.HTTPCookieProcessor(cookies))
    req = urllib.request.Request(BASE + url, method=method, data=None if body is None else body.encode())
    if body is not None:
        req.add_header("Content-Type", "application/json")
    start = time.time()
    try:
        with opener.open(req, timeout=150) as res:
            status, text = res.status, res.read().decode(errors="replace")
    except urllib.error.HTTPError as err:
        status, text = err.code, err.read().decode(errors="replace")
    except OSError as err:
        return 0, json.dumps({"error": str(err)}), time.time() - start
    cookies.save(ignore_discard=True, ignore_expires=True)
    return status, text, time.time() - start


def must(jar, method, url, body=None):
    status, text, _ = call(jar, method, url, None if body is None else json.dumps(body))
    if not 200 <= status < 300:
        sys.exit(f"{method} {url} -> HTTP {status}\n{text}")
    return json.loads(text) if text.strip() else {}


def totp(secret):
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    digest = hmac.new(key, struct.pack(">Q", int(time.time()) // 30), hashlib.sha1).digest()
    at = digest[-1] & 15
    return "%06d" % ((struct.unpack(">I", digest[at:at + 4])[0] & 0x7FFFFFFF) % 1000000)


def setup(token):
    must("main", "POST", "/api/v1/auth/setup/redeem", {"token": token})
    must("main", "POST", "/api/v1/account/password", {"password": PASSWORD})
    owner()


def owner(jar="main"):
    must(jar, "POST", "/api/v1/auth/password/login", {"email": "owner", "password": PASSWORD})
    print("signed in as owner")


def mkuser(name, role):
    uid = must("main", "POST", "/api/v1/users", {"username": name, "role": role})["id"]
    link = must("main", "POST", f"/api/v1/users/{uid}/setup-link", {})
    must(name, "POST", "/api/v1/auth/setup/redeem", {"token": link["token"]})
    secret = must(name, "POST", "/api/v1/account/totp/enroll/begin", {})["secret"]
    with open(path("secrets", name), "w") as f:
        f.write(secret)
    must(name, "POST", "/api/v1/account/totp/enroll/finish", {"code": totp(secret)})
    print(f"user {name} role {role} id {uid}")


def login(name):
    time.sleep(31 - time.time() % 30)
    with open(path("secrets", name)) as f:
        must(name, "POST", "/api/v1/auth/totp/login", {"email": name, "code": totp(f.read())})
    print(f"signed in as {name}")


def features(**want):
    now = must("main", "GET", "/api/v1/settings/features")
    body = {k: now[k] for k in ("mode", "customImages", "allowSubmissions", "revision") if k in now}
    must("main", "PUT", "/api/v1/settings/features", body | want)


def mksrv(name, kind="paper", mc="26.3", memory="1Gi", storage="2Gi", node=None):
    body = {"name": name, "subdomain": name, "memory": memory, "storage": storage, "acceptEula": True,
            "software": {"type": kind, "minecraftVersion": mc}}
    if node:
        body["nodeName"] = node
    end, waited = time.time() + 900, False
    while True:
        status, text, _ = call("main", "POST", "/api/v1/servers", json.dumps(body))
        if status != 503 or "runtime_unavailable" not in text or time.time() > end:
            break
        waited = True
        time.sleep(5)
    if waited:
        print("waited for the runtime image")
    if status not in (200, 201, 202):
        sys.exit(f"HTTP {status}\n{text}")
    print(text)


def wait(server, phase, secs="300"):
    end, last = time.time() + int(secs), None
    while time.time() < end:
        status, text, _ = call("main", "GET", f"/api/v1/servers/{server}/status")
        if 400 <= status < 500:
            sys.exit(f"HTTP {status} {text[:200]}")
        now = json.loads(text).get("phase") if status == 200 else f"HTTP {status}"
        if now != last:
            print(time.strftime("%H:%M:%S"), now, flush=True)
            last = now
        if now == phase:
            return
        time.sleep(3)
    sys.exit(f"{server} did not reach {phase} in {secs}s; last {last}: {text[:600]}")


def put(server, file, text):
    data = text.encode()
    body = {"content": base64.b64encode(data).decode(), "content_sha256": hashlib.sha256(data).hexdigest()}
    must("main", "PUT", f"/api/v1/servers/{server}/file?path={urllib.parse.quote(file)}", body)
    print("written")


def expect(server, file, text):
    got = base64.b64decode(must("main", "GET", f"/api/v1/servers/{server}/file?path={urllib.parse.quote(file)}")["content"]).decode()
    if got != text:
        sys.exit(f"{file} holds {got!r}, expected {text!r}")
    print("as expected")


def api(jar, method, url, body=None):
    status, text, secs = call(jar, method.upper(), url, body)
    print(f"{text.rstrip()}\nHTTP {status} {secs:.2f}s")
    if not 200 <= status < 300:
        sys.exit(1)


def feature(*pairs):
    parse = {"true": True, "false": False}
    features(**{k: parse.get(v, v) for k, v in (p.split("=", 1) for p in pairs)})
    print("saved")


commands = {f.__name__: f for f in (setup, owner, mkuser, login, feature, mksrv, wait, put, expect, api)}
commands[sys.argv[1]](*sys.argv[2:])
