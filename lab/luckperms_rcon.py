#!/usr/bin/env python3
"""Shows how much of LuckPerms' answers RCON delivers with different ways of polling: luckperms_rcon.py HOST PORT PASSWORD UUID"""
import re
import socket
import struct
import sys
import time

ENTRIES = {"lab.yes", "lab.no", "lab.place", "lab.short", "group.staff"}


class Console:
    def __init__(self, host, port, password):
        self.sock = socket.create_connection((host, int(port)), timeout=30)
        self.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        self.number = 1
        self.ask(password, 3)

    def exact(self, size):
        data = b""
        while len(data) < size:
            part = self.sock.recv(size - len(data))
            if not part:
                sys.exit("the server closed the RCON session")
            data += part
        return data

    def send(self, text, kind=2):
        self.number += 1
        body = struct.pack("<ii", self.number, kind) + text.encode() + b"\0\0"
        self.sock.sendall(struct.pack("<i", len(body)) + body)

    def take(self):
        size = struct.unpack("<i", self.exact(4))[0]
        return self.exact(size)[8:-2].decode(errors="replace")

    def ask(self, text, kind=2):
        self.send(text, kind)
        return self.take()


def plain(text):
    return re.sub("§.", "", text)


def complete(text):
    found = plain(text)
    return all(entry in found for entry in ENTRIES)


def poll(console, command, polling, gap, limit=1.0):
    """Sends command once, then polling until everything arrived; returns the pieces with their times."""
    start = time.time()
    pieces = [(0.0, console.ask(command))]
    while time.time() - start < limit and not complete("".join(p for _, p in pieces)):
        time.sleep(gap)
        pieces.append((time.time() - start, console.ask(polling)))
    return pieces


def batch(console, command, polling, count):
    """Sends command and count polls without waiting for the answers in between."""
    start = time.time()
    console.send(command)
    for _ in range(count):
        console.send(polling)
    return [(time.time() - start, console.take()) for _ in range(count + 1)]


def show(name, tries):
    whole = sum(complete("".join(p for _, p in pieces)) for pieces in tries)
    some = sum("[LP]" in plain("".join(p for _, p in pieces)) for pieces in tries)
    print(f"  {name}: {whole} of {len(tries)} complete, {some} with any LuckPerms text", flush=True)
    seen = [(round(at * 1000, 1), piece) for at, piece in tries[0] if "There are" not in piece and piece.strip()]
    print(f"    first try: {len(tries[0])} replies in {tries[0][-1][0] * 1000:.1f} ms; those with text: {seen[:6]!r}", flush=True)


host, port, password, player = sys.argv[1:]
console = Console(host, port, password)
print("  set-up answers:")
for command in (
    "lp creategroup staff",
    f"lp user {player} permission set lab.yes true",
    f"lp user {player} permission set lab.no false",
    f"lp user {player} permission set lab.place true world=world_nether",
    f"lp user {player} permission settemp lab.short true 1h",
    f"lp user {player} parent add staff",
):
    print(f"    {command}: {console.ask(command)!r}")
    time.sleep(1)
    print(f"      a second later, list: {console.ask('list')!r}")

info = f"lp user {player} permission info 1"
ENTRIES.discard("group.staff")
for name, polling, gap in (
    ("list without a pause", "list", 0),
    ("list every 5 ms", "list", 0.005),
    ("list every 50 ms", "list", 0.05),
    ("help without a pause", "minecraft:help", 0),
    ("the question itself without a pause", info, 0),
    ("the question itself every 20 ms", info, 0.02),
    ("version without a pause", "version", 0),
):
    show(name, [poll(console, info, polling, gap) for _ in range(20)])
for count in (5, 50, 200):
    show(f"{count} list commands sent ahead", [batch(console, info, "list", count) for _ in range(20)])
    show(f"{count} questions sent ahead", [batch(console, info, info, count) for _ in range(20)])

other = Console(host, port, password)
answers = []
for _ in range(20):
    pieces = [(0.0, other.ask(info))]
    start = time.time()
    while time.time() - start < 0.5:
        pieces.append((time.time() - start, console.ask("list")))
    answers.append(pieces)
show("the question on one session, list on another", answers)
