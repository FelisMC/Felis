#!/usr/bin/env python3
"""Scheduled tasks, retention and archives for approved.sh; FELIS_BASE is the panel, HUNT_ROOT holds sessions."""
import io, json, sys, tarfile, time

from images import call, fact, must, remember

POLICY = "/api/v1/settings/archive-policy"


def schedules(server):
    return f"/api/v1/servers/{server}/schedules"


def server(jar, name, owner, seed):
    """Creates a Paper server for an account, once the platform has its runtime image."""
    body = {"name": name, "subdomain": name, "memory": "1Gi", "storage": "2Gi", "acceptEula": True, "ownerId": owner, "seed": seed,
            "software": {"type": "paper", "minecraftVersion": "26.3"}}
    end = time.time() + 900
    while (made := call(jar, "POST", "/api/v1/servers", body))[0] == 503 and b"runtime_unavailable" in made[1] and time.time() < end:
        time.sleep(5)
    print(made[0], made[1].decode(errors="replace")[:600])
    if made[0] not in (200, 201, 202):
        sys.exit(1)


def world_number(seed):
    """The number Minecraft makes of a seed: a number stays, a text becomes its Java hash."""
    if seed.lstrip("-").isdigit():
        return int(seed)
    number = 0
    for char in seed:
        number = (number * 31 + ord(char)) & 0xFFFFFFFF
    return number - (1 << 32) if number >> 31 else number


def grown_from(jar, name, seed):
    """The running world has to be the one of this seed."""
    said = json.dumps(must(jar, "POST", f"/api/v1/servers/{name}/command", {"command": "seed"}), ensure_ascii=False)
    print(said, "expected", world_number(seed))
    if f"[{world_number(seed)}]" not in said:
        sys.exit("another seed")


def task(jar, name, label, *steps):
    """Saves a scheduled task that is due in twelve hours, so that it runs only by hand."""
    noon_away = (int(time.time()) // 60 + 720) % 1440
    kinds = [{"type": "backup"} if step == "backup" else {"type": "command", "command": step} for step in steps]
    saved = must(jar, "POST", schedules(name), {"label": label, "steps": kinds, "every_minutes": 0, "minute_of_day": noon_away,
                                                "weekdays": 127, "timezone": "UTC", "max_runs": 0, "warn_minutes": 0, "enabled": True})
    remember(label, id=saved["id"])
    print(saved)


def ran(jar, name, label, want, secs="300"):
    """Runs a task now and wants this result."""
    ident, end = fact(label, "id"), time.time() + int(secs)
    must(jar, "POST", f"{schedules(name)}/{ident}/run")
    while time.time() < end:
        time.sleep(3)
        found = must(jar, "GET", schedules(name))
        now = next(s for s in found["schedules"] if s["id"] == ident)
        if not now["run_state"]:
            print(now["last_result"], now["last_detail"])
            return None if now["last_result"] == want else sys.exit(f"expected {want}")
    sys.exit(f"the task still runs after {secs}s")


def keep_tasks(count):
    """Sets how many backups of scheduled tasks are kept, as the platform owner does on the page."""
    now = must("main", "GET", POLICY)
    sent = {k: now[k] for k in ("manualKeep", "manualRetentionDays", "manualCooldownMinutes", "scheduledEveryHours", "scheduledKeep",
                                   "scheduledRetentionDays", "releasedRetentionDays", "maxStoreGiB", "auditRetentionDays")}
    print(must("main", "PUT", POLICY, {**sent, "taskKeep": int(count), "revision": now["revision"]}))


def backups(jar, name):
    return [b for b in must(jar, "GET", f"/api/v1/backups?server={name}")["backups"] if b["status"] == "present"]


def kept(name, reason, count):
    """Exactly COUNT backups of the server were made for this reason."""
    found = [b["reason"] for b in backups("main", name)]
    print(found)
    if found.count(reason) != int(count):
        sys.exit(f"{found.count(reason)} are {reason}, expected {count}")


def archive(jar, name):
    """The newest backup in the list of archives, which holds only worlds whose server is gone."""
    found = [b for b in must(jar, "GET", "/api/v1/backups?detached=true")["backups"] if b["server_name"] == name]
    print(json.dumps(found, ensure_ascii=False)[:1500])
    if not found:
        sys.exit(f"{jar} sees no archive of {name}")
    remember(f"archive-{name}", id=max(found, key=lambda b: b["created_at"])["id"])


def no_archive(jar, name):
    found = [b for b in must(jar, "GET", "/api/v1/backups?detached=true")["backups"] if b["server_name"] == name]
    if found:
        sys.exit(f"{jar} sees {found}")


def download(jar, name, *files):
    """Downloads the archive and wants it to be whole and to hold these files."""
    ident = fact(f"archive-{name}", "id")
    ticket, end = must(jar, "POST", f"/api/v1/backups/{ident}/export")["ticket"], time.time() + 300
    while (state := must(jar, "GET", f"/api/v1/exports/{ticket}"))["state"] != "ready":
        if state["state"] == "failed" or time.time() > end:
            sys.exit(f"the download is {state}")
        time.sleep(1)
    status, data = call(jar, "GET", f"/api/v1/exports/{ticket}/download")
    if status != 200:
        sys.exit(f"HTTP {status} {data[:300]}")
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as tar:
        names = [entry.name for entry in tar if entry.isfile()]
    print(f"{len(data)} bytes, {len(names)} files, among them {names[:12]}")
    if missing := [f for f in files if not any(n.endswith(f) for n in names)]:
        sys.exit(f"the archive lacks {missing}")


def barred(jar, name):
    """Refuses the download to an account that does not see the archive."""
    status, data = call(jar, "POST", f"/api/v1/backups/{fact(f'archive-{name}', 'id')}/export")
    print(status, data[:300])
    if status not in (403, 404):
        sys.exit("expected a refusal")


commands = {f.__name__: f for f in (server, grown_from, task, ran, keep_tasks, kept, archive, no_archive, download, barred)}
if __name__ == "__main__":
    commands[sys.argv[1]](*sys.argv[2:])
