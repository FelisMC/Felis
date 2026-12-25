#!/usr/bin/env python3
"""mc.py HOST [PORT] [VHOST]: prints the Minecraft server list entry."""
import json, socket, struct, sys


def varint(n):
    out = b""
    while True:
        byte, n = n & 0x7F, n >> 7
        out += bytes([byte | (0x80 if n else 0)])
        if not n:
            return out


def read_varint(s):
    value = shift = 0
    while True:
        chunk = s.recv(1)
        if not chunk:
            raise EOFError("connection closed")
        value |= (chunk[0] & 0x7F) << shift
        shift += 7
        if not chunk[0] & 0x80:
            return value


host = sys.argv[1]
port = int(sys.argv[2]) if len(sys.argv) > 2 else 25565
vhost = (sys.argv[3] if len(sys.argv) > 3 else host).encode()
with socket.create_connection((host, port), timeout=10) as s:
    s.settimeout(10)
    hello = varint(0) + varint(767) + varint(len(vhost)) + vhost + struct.pack(">H", port) + varint(1)
    s.sendall(varint(len(hello)) + hello + b"\x01\x00")
    read_varint(s)
    read_varint(s)
    size, body = read_varint(s), b""
    while len(body) < size:
        chunk = s.recv(size - len(body))
        if not chunk:
            raise EOFError("connection closed")
        body += chunk
print(json.dumps(json.loads(body), ensure_ascii=False)[:600])
