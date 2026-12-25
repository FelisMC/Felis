#!/usr/bin/env python3
"""Panel API helper for the lab; FELIS_BASE is the panel, HUNT_ROOT holds sessions."""
import base64, hashlib, hmac, http.client, http.cookiejar, json, os, re, ssl, struct, sys, time, urllib.error, urllib.parse, urllib.request

ROOT = os.environ["HUNT_ROOT"]
BASE = os.environ["FELIS_BASE"]
# Ordinary users are refused on the address of the admin console.
USER_BASE = os.environ.get("FELIS_USER_BASE", BASE)
PASSWORD = "Tr0ub4dor&Horse#2026"
OWNER = {"email": "owner", "password": PASSWORD}
TASKS = "/api/v1/settings/node-control/tasks"


def path(*parts):
    return os.path.join(ROOT, *parts)


def call(jar, method, url, body=None):
    policy = http.cookiejar.DefaultCookiePolicy(strict_ns_domain=http.cookiejar.DefaultCookiePolicy.DomainStrictNonDomain)
    cookies = http.cookiejar.MozillaCookieJar(path("jars", jar + ".jar"), policy=policy)
    if os.path.exists(cookies.filename):
        cookies.load(ignore_discard=True, ignore_expires=True)
    ctx = ssl._create_unverified_context()
    opener = urllib.request.build_opener(urllib.request.HTTPSHandler(context=ctx), urllib.request.HTTPCookieProcessor(cookies))
    base = BASE if jar == "main" else USER_BASE
    req = urllib.request.Request(base + url, method=method, data=None if body is None else body.encode())
    if body is not None:
        req.add_header("Content-Type", "application/json")
    start = time.time()
    try:
        with opener.open(req, timeout=150) as res:
            status, text = res.status, res.read().decode(errors="replace")
    except urllib.error.HTTPError as err:
        status, text = err.code, err.read().decode(errors="replace")
    except (OSError, http.client.HTTPException) as err:
        return 0, json.dumps({"error": {"code": "no_answer", "message": str(err)}}), time.time() - start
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
    status, text, _ = call("main", "POST", "/api/v1/account/password", json.dumps({"password": PASSWORD}))
    if status == 400 and "risk_acknowledgement_required" in text:
        must("main", "POST", "/api/v1/account/password", {"password": PASSWORD, "acknowledge_risk": True})
    elif not 200 <= status < 300:
        sys.exit(f"setting the password -> HTTP {status}\n{text}")
    owner()


def owner(jar="main"):
    must(jar, "POST", "/api/v1/auth/password/login", OWNER)
    print("signed in as owner")


def mkuser(name, role):
    uid = must("main", "POST", "/api/v1/users", {"username": name, "role": role})["id"]
    link = must("main", "POST", f"/api/v1/users/{uid}/setup-link", {})
    enroll(name, link["token"])
    print(f"user {name} role {role} id {uid}")


def enroll(name, token):
    must(name, "POST", "/api/v1/auth/setup/redeem", {"token": token})
    secret = must(name, "POST", "/api/v1/account/totp/enroll/begin", {})["secret"]
    with open(path("secrets", name), "w") as f:
        f.write(secret)
    must(name, "POST", "/api/v1/account/totp/enroll/finish", {"code": totp(secret)})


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
    end, last, text = time.time() + int(secs), None, ""
    while time.time() < end:
        status, text, _ = call("main", "GET", f"/api/v1/servers/{server}/status")
        if 400 <= status < 500 and status != 429:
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
    url, end = f"/api/v1/servers/{server}/file?path={urllib.parse.quote(file)}", time.time() + 120
    while True:
        status, text, _ = call("main", "PUT", url, json.dumps(body))
        if "maintenance_in_progress" not in text or time.time() > end:
            break
        print("waited for a backup")
        time.sleep(5)
    if not 200 <= status < 300:
        sys.exit(f"PUT {url} -> HTTP {status}\n{text}")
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


def refusal(jar, method, url, body, want, reason):
    """Passes when the request is answered with the status and an error that matches the pattern."""
    status, text, _ = call(jar, method.upper(), url, body or None)
    print(f"{text.rstrip()}\nHTTP {status}")
    if status != int(want) or not re.search(reason, text, re.I):
        sys.exit(f"expected HTTP {want} with {reason}")


def follow(task_id, end):
    """Returns how a platform task ended with the last answer; the Owner signs in again if the task ends the session."""
    text = ""
    while time.time() < end:
        time.sleep(3)
        status, text, _ = call("main", "GET", f"{TASKS}/{task_id}")
        if status == 401:
            call("main", "POST", "/api/v1/auth/password/login", json.dumps(OWNER))
            time.sleep(7)
        if status == 200 and json.loads(text)["state"] in ("succeeded", "failed"):
            return json.loads(text)["state"], text
    return "unfinished", text


def run_task(body, secs):
    """Starts a platform task and returns how it ended with the last answer."""
    end = time.time() + secs
    while True:
        status, text, _ = call("main", "POST", TASKS, body)
        if status not in (0, 502, 503) and "node_operation_busy" not in text:
            break
        if time.time() > end:
            return "busy", text
        time.sleep(5)
    if not 200 <= status < 300:
        return "refused", text
    return follow(json.loads(text)["id"], end)


def task(body, secs="300"):
    state, text = run_task(body, int(secs))
    print(text.rstrip())
    if state != "succeeded":
        sys.exit(f"the task is {state}")


def task_result(task_id, secs="300"):
    """Passes when a task started earlier, perhaps at another address of the panel, ends well."""
    state, text = follow(task_id, time.time() + int(secs))
    print(text.rstrip())
    if state != "succeeded":
        sys.exit(f"the task is {state}")


def task_refused(body, reason, secs="300"):
    """Passes when the task is refused or fails and the message matches the pattern."""
    state, text = run_task(body, int(secs))
    print(text.rstrip())
    answer = json.loads(text) if text.startswith("{") else {}
    said = f"{answer.get('error', '')} {answer.get('log', '')}"
    if state not in ("refused", "failed") or not re.search(reason, said, re.I):
        sys.exit(f"the task is {state}, expected a refusal with {reason}")


def feature(*pairs):
    parse = {"true": True, "false": False}
    features(**{k: parse.get(v, v) for k, v in (p.split("=", 1) for p in pairs)})
    print("saved")


commands = {f.__name__: f for f in (setup, owner, mkuser, enroll, login, feature, mksrv, wait, put, expect, api, refusal, task, task_result, task_refused)}
commands[sys.argv[1]](*sys.argv[2:])
