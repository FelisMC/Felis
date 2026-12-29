#!/usr/bin/env python3
"""Mutation check: each entry of mutants.json changes one place in the code, and the test it names must fail then.

run.py shard TREE INDEX TOTAL RESULTS.json   check one share of the entries in the checkout TREE
run.py cluster TREE RESULTS.json             check the k8sint entries, which the shares leave out
run.py table DIR                             join the results-*.json of all shares into one table

An entry has these fields:
  name     what the mutant breaks, unique in the list
  kind     go, pgint (Go with -tags pgint against PostgreSQL), k8sint (Go with -tags k8sint against
           the cluster of KUBECONFIG, where the chart is installed), java or panel
  package  directory of the test package, Gradle module or panel, relative to TREE
  test     Go test name, Gradle task, a main class with its package, which runs without Gradle, or a panel test file
  file     file to change, relative to TREE
  old      text that occurs exactly once in the file
  new      its replacement, which must compile
"""
import functools
import glob
import json
import os
import re
import subprocess
import sys
import tempfile
import time

FIELDS = {"name", "kind", "package", "test", "file", "old", "new"}
PASS, FAIL, NO_COMPILE, NO_VERDICT = "pass", "fail", "does not compile", "no verdict"
CAUGHT, SURVIVED = "caught", "SURVIVED"
COMMAND_SECONDS = 20 * 60
EVIDENCE = re.compile(r"^(?:.*(?:_test\.go:\d+: |AssertionError|Exception in thread)|panic: |fatal error: ).*$", re.M)


def load():
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "mutants.json"), encoding="utf-8") as f:
        entries = json.load(f)
    for e in entries:
        if set(e) != FIELDS or e["kind"] not in ("go", "pgint", "k8sint", "java", "panel"):
            sys.exit(f"mutants.json: wrong fields or kind in {e}")
    if not entries or len({e["name"] for e in entries}) != len(entries):
        sys.exit("mutants.json needs at least one entry, and every name only once")
    return sorted(entries, key=lambda e: (e["kind"], e["package"], e["test"]))


def run(cmd, cwd):
    """Returns the exit status, None after a timeout, and the merged output."""
    with tempfile.TemporaryFile() as out:
        try:
            status = subprocess.run(cmd, cwd=cwd, stdin=subprocess.DEVNULL, stdout=out,
                                    stderr=subprocess.STDOUT, timeout=COMMAND_SECONDS).returncode
        except subprocess.TimeoutExpired:
            status = None
        out.seek(0)
        log = out.read().decode(errors="replace")
    return status, log if status is not None else f"{log}\nstopped after {COMMAND_SECONDS} seconds"


def judge_go(tree, kind, package, test):
    with tempfile.TemporaryDirectory() as work:
        binary = os.path.join(work, "package.test")
        tags = [] if kind == "go" else ["-tags", kind]
        status, log = run(["go", "test", "-c", "-race", "-vet=off", *tags, "-o", binary, "./" + package], tree)
        if status != 0:
            return NO_COMPILE, log
        status, log = run([binary, f"-test.run=^{test}$", "-test.v", "-test.timeout=5m"], os.path.join(tree, package))
    if status == 0:
        # A skipped or missing test also ends with status 0.
        return (PASS if f"--- PASS: {test} (" in log else NO_VERDICT), log
    crashed = re.search(rf"=== RUN +{test}$.*^(?:panic|fatal error): ", log, re.M | re.S)
    return (FAIL if f"--- FAIL: {test} (" in log or crashed else NO_VERDICT), log


def judge_gradle_task(tree, package, task):
    cmd = ["./gradlew", "--no-daemon", "--console=plain", "--init-script", "../shared/build-progress.gradle"]
    if package == "plugins/limbo":
        with open(os.path.join(tree, "deploy", "game-stack.lock"), encoding="utf-8") as f:
            cmd.append("-PlimboVersion=" + re.search(r"^LIMBO_VERSION=(\S+)$", f.read(), re.M)[1])
    status, log = run([*cmd, task], os.path.join(tree, package))
    if status == 0:
        return PASS, log
    if f"Execution failed for task ':{task}'" in log:
        return FAIL, log
    return (NO_COMPILE if re.search(r"Execution failed for task ':compile\w*Java'", log) else NO_VERDICT), log


def judge_java_main(tree, package, main):
    roots = ["plugins/shared/src/main/java", package + "/src/main/java", package + "/test"]
    with tempfile.TemporaryDirectory() as classes:
        status, log = run(["javac", "-d", classes, "-sourcepath", os.pathsep.join(roots),
                           f"{package}/test/{main.replace('.', '/')}.java"], tree)
        if status != 0:
            return NO_COMPILE, log
        status, log = run(["java", "-cp", classes, main], tree)
    return {0: PASS, None: NO_VERDICT}.get(status, FAIL), log


def judge_panel(tree, package, test):
    status, log = run(["node_modules/.bin/vitest", "run", "--no-color", test], os.path.join(tree, package))
    if status == 0:
        return PASS, log
    return (FAIL if "AssertionError" in log else NO_VERDICT), log


def judge(tree, kind, package, test):
    if kind == "panel":
        return judge_panel(tree, package, test)
    if kind != "java":
        return judge_go(tree, kind, package, test)
    return (judge_java_main if "." in test else judge_gradle_task)(tree, package, test)


judge_unchanged = functools.lru_cache(maxsize=None)(judge)


def write(path, content):
    with open(path, "wb") as f:
        f.write(content)


def deploy(tree, file):
    """Brings the cluster in line with the chart after file of it changed."""
    if not file.startswith("charts/felis/templates/"):
        return
    manifest = subprocess.run(["helm", "template", "felis", "charts/felis", "--namespace", "felis",
                               "--set", "downloads.dockerMirror=https://mirror.gcr.io", "--show-only",file.removeprefix("charts/felis/")], cwd=tree, check=True, capture_output=True).stdout
    subprocess.run(["kubectl", "apply", "--server-side", "--force-conflicts", "-f", "-"], input=manifest, check=True)
    # The API server compiles a changed admission policy only seconds after it is stored.
    time.sleep(15)


def check(tree, entry):
    path = os.path.join(tree, entry["file"])
    if not os.path.isfile(path):
        return "file is missing", ""
    with open(path, "rb") as f:
        original = f.read()
    old = entry["old"].encode()
    if original.count(old) != 1:
        return f"text found {original.count(old)} times", ""
    target = (tree, entry["kind"], entry["package"], entry["test"])
    verdict, log = judge_unchanged(*target)
    if verdict != PASS:
        return f"unchanged code: {verdict}", log
    try:
        write(path, original.replace(old, entry["new"].encode()))
        deploy(tree, entry["file"])
        verdict, log = judge(*target)
    finally:
        write(path, original)
        deploy(tree, entry["file"])
    return {FAIL: CAUGHT, PASS: SURVIVED}.get(verdict, verdict), log


def shard(tree, index, total, results):
    entries = [e for e in load() if e["kind"] != "k8sint"]
    check_all(tree, entries[index * len(entries) // total:(index + 1) * len(entries) // total], results)


def check_all(tree, entries, results):
    tree = os.path.abspath(tree)
    commit = subprocess.check_output(["git", "-C", tree, "rev-parse", "HEAD"], text=True).strip()
    rows = []
    for e in entries:
        start = time.monotonic()
        result, log = check(tree, e)
        evidence = EVIDENCE.search(log)
        rows.append({"name": e["name"], "result": result, "commit": commit,
                     "seconds": round(time.monotonic() - start),
                     "evidence": evidence[0].strip()[:160] if evidence else ""})
        print(f"{result}: {e['name']} ({e['test']}, {rows[-1]['seconds']} s)", flush=True)
        if result != CAUGHT:
            print("\n".join("    " + line for line in log.splitlines()[-60:]), flush=True)
    with open(results, "w", encoding="utf-8") as f:
        json.dump(rows, f)
    sys.exit(0 if all(row["result"] == CAUGHT for row in rows) else 1)


def table(directory):
    rows = {}
    for path in glob.glob(os.path.join(directory, "results-*.json")):
        with open(path, encoding="utf-8") as f:
            rows.update((row["name"], row) for row in json.load(f))
    lines = ["| result | mutant | kind | package | test | seconds | what the test said |",
             "|---|---|---|---|---|---|---|"]
    caught, entries = 0, load()
    for e in entries:
        row = rows.get(e["name"], {"result": "no result", "seconds": "", "evidence": ""})
        caught += row["result"] == CAUGHT
        cells = [row["result"], e["name"], e["kind"], e["package"], e["test"], str(row["seconds"]), row["evidence"]]
        lines.append("| " + " | ".join(cell.replace("|", "\\|") for cell in cells) + " |")
    commits = ", ".join(sorted({row["commit"] for row in rows.values()})) or "none"
    lines += ["", f"{caught} of {len(entries)} mutants caught; commit under test: {commits}"]
    print("\n".join(lines))
    if "GITHUB_STEP_SUMMARY" in os.environ:
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as f:
            f.write("\n".join(lines) + "\n")
    sys.exit(0 if caught == len(entries) else 1)


if __name__ == "__main__":
    if len(sys.argv) == 6 and sys.argv[1] == "shard":
        shard(sys.argv[2], int(sys.argv[3]), int(sys.argv[4]), sys.argv[5])
    elif len(sys.argv) == 4 and sys.argv[1] == "cluster":
        check_all(sys.argv[2], [e for e in load() if e["kind"] == "k8sint"], sys.argv[3])
    elif len(sys.argv) == 3 and sys.argv[1] == "table":
        table(sys.argv[2])
    else:
        sys.exit(__doc__)
