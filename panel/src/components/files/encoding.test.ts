import { describe, expect, it } from "vitest";
import { base64ToBytes, bytesToBase64, decodeText, isArchive } from "./encoding";

describe("file encoding helpers", () => {
  it("round-trips UTF-8 bytes through base64 and rejects NUL or invalid UTF-8", () => {
    const src = new TextEncoder().encode("felis-你好");
    const roundTripped = base64ToBytes(bytesToBase64(src));
    expect(decodeText(roundTripped)).toBe("felis-你好");
    expect(decodeText(new Uint8Array([0x61, 0x00, 0x62]))).toBeNull();
    expect(decodeText(new Uint8Array([0xff, 0xfe]))).toBeNull();
  });

  it.each([
    ["world.zip", true],
    ["backup.tar.gz", true],
    ["pack.tgz", true],
    ["server.properties", false],
  ])("detects archive extension for %s", (name, expected) => {
    expect(isArchive(name)).toBe(expected);
  });
});
