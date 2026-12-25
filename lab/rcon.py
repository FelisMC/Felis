#!/usr/bin/env python3
"""Runs console commands over RCON in one session: rcon.py HOST PORT PASSWORD SECONDS COMMAND..."""
import os
import socket
import struct
import sys
import time


def read(sock, size):
    data = b""
    while len(data) < size:
        part = sock.recv(size - len(data))
        if not part:
            sys.exit("the server closed the RCON session")
        data += part
    return data


def ask(sock, number, kind, text):
    body = struct.pack("<ii", number, kind) + text.encode() + b"\0\0"
    sock.sendall(struct.pack("<i", len(body)) + body)
    size = struct.unpack("<i", read(sock, 4))[0]
    answer = read(sock, size)
    return struct.unpack("<i", answer[:4])[0], answer[8:-2].decode(errors="replace")


host, port, password, seconds, *commands = sys.argv[1:]
with socket.create_connection((host, int(port)), timeout=float(seconds)) as conn:
    if ask(conn, 1, 3, password)[0] == -1:
        sys.exit("wrong RCON password")
    for number, command in enumerate(commands, 2):
        start = time.time()
        try:
            print(f"{command}: {ask(conn, number, 2, command)[1].strip()[:200]!r} after {time.time() - start:.1f}s", flush=True)
        except TimeoutError:
            sys.exit(f"{command}: NO ANSWER within {seconds}s")
    time.sleep(float(os.environ.get("RCON_HOLD", 0)))
