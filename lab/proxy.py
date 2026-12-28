#!/usr/bin/env python3
"""proxy.py PORT LOG [USER:PASSWORD]: an HTTP proxy that only tunnels; it logs each host and sends the addresses of the branch under test to the runner."""
import base64, select, socket, sys, threading

RUNNER = "10.77.0.1"
OURS = {"ghcr.io", "github.com", "raw.githubusercontent.com"}
port, log = int(sys.argv[1]), open(sys.argv[2], "a", buffering=1)
key = "Basic " + base64.b64encode(sys.argv[3].encode()).decode() if len(sys.argv) > 3 else None


def relay(a, b):
    while True:
        ready, _, _ = select.select([a, b], [], [], 300)
        if not ready:
            return
        for one in ready:
            data = one.recv(65536)
            if not data:
                return
            (b if one is a else a).sendall(data)


def request(client):
    head = b""
    while b"\r\n\r\n" not in head and len(head) < 65536:
        data = client.recv(4096)
        if not data:
            return None
        head += data
    lines = head.decode("latin-1").split("\r\n")
    method, target = lines[0].split()[:2]
    return method, target, {k.strip().lower(): v.strip() for k, _, v in (line.partition(":") for line in lines[1:])}


def serve(client):
    with client:
        while asked := request(client):
            method, target, headers = asked
            if not key or headers.get("proxy-authorization") == key:
                break
            log.write(f"DENIED {target}\n")
            client.sendall(b"HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"lab\"\r\nContent-Length: 0\r\n\r\n")
        else:
            return
        if method != "CONNECT":
            log.write(f"REFUSED {method} {target}\n")
            return client.sendall(b"HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")
        host, _, number = target.rpartition(":")
        log.write(f"{host}\n")
        with socket.create_connection((RUNNER if host in OURS else host, int(number)), 30) as server:
            client.sendall(b"HTTP/1.1 200 Connection established\r\n\r\n")
            relay(client, server)


def guarded(client):
    try:
        serve(client)
    except (OSError, ValueError) as err:
        log.write(f"FAILED {err}\n")


with socket.create_server(("0.0.0.0", port), backlog=128) as door:
    while True:
        threading.Thread(target=guarded, args=(door.accept()[0],), daemon=True).start()
