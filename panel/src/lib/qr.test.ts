import { describe, it, expect } from "vitest";
import { encodeQR } from "./qr";

describe("encodeQR", () => {
  it("encodes a standard otpauth TOTP URI into a valid QR matrix with finder and timing patterns", () => {
    const uri = "otpauth://totp/Felis:owner%40mock.felis.local?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=Felis&algorithm=SHA1&digits=6&period=30";
    const qr = encodeQR(uri);

    expect(qr.version).toBeGreaterThanOrEqual(6);
    expect(qr.version).toBeLessThanOrEqual(10);
    expect(qr.size).toBe(qr.version * 4 + 17);
    expect(qr.modules.length).toBe(qr.size);

    // Top-left 7x7 finder outer border and 3x3 center must be dark.
    for (let i = 0; i < 7; i++) {
      expect(qr.modules[0][i]).toBe(true);
      expect(qr.modules[6][i]).toBe(true);
      expect(qr.modules[i][0]).toBe(true);
      expect(qr.modules[i][6]).toBe(true);
    }
    expect(qr.modules[3][3]).toBe(true);
    // Dark module fixed at (4*version + 9, 8).
    expect(qr.modules[qr.version * 4 + 9][8]).toBe(true);
  });

  it("encodes version 1 short ASCII text with exact 21x21 dimensions", () => {
    const qr = encodeQR("HELLO WORLD");
    expect(qr.version).toBe(1);
    expect(qr.size).toBe(21);
    // Timing pattern alternates starting dark at (6, 8).
    expect(qr.modules[6][8]).toBe(true);
    expect(qr.modules[6][9]).toBe(false);
    expect(qr.modules[6][10]).toBe(true);
  });
});
