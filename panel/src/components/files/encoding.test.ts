import { describe, expect, it } from "vitest";
import { base64ToBytes, bytesToBase64 } from "@/lib/base64";
import { decodeText, encodeText, hasBOM } from "./encoding";

describe("file encoding helpers", () => {
  it("round-trips UTF-8 bytes through base64 and rejects NUL or invalid UTF-8", () => {
    const src = new TextEncoder().encode("felis-你好");
    const roundTripped = base64ToBytes(bytesToBase64(src));
    expect(decodeText(roundTripped)).toBe("felis-你好");
    expect(decodeText(new Uint8Array([0x61, 0x00, 0x62]))).toBeNull();
    expect(decodeText(new Uint8Array([0xff, 0xfe]))).toBeNull();
  });

  it("writes the byte order mark of an edited file back", () => {
    const file = new Uint8Array([0xef, 0xbb, 0xbf, 0x61]);
    const edited = `${decodeText(file)}b`;
    expect(edited).toBe("ab");
    expect([...encodeText(edited, hasBOM(file))]).toEqual([0xef, 0xbb, 0xbf, 0x61, 0x62]);
  });
});
