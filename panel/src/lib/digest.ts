import { base64ToBytes, bytesToBase64 } from "./base64";
import type { ApiError } from "./types";

// Return hex and RFC 9530 digests; unreadable files fail before upload.
export async function sha256Of(blob: Blob): Promise<{ hex: string; header: string }> {
  let bytes: ArrayBuffer;
  try {
    bytes = await blob.arrayBuffer();
  } catch (e) {
    const err: ApiError = { status: 0, code: "file_unreadable", message: e instanceof Error ? e.message : String(e) };
    throw err;
  }
  const sum = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  const hex = Array.from(sum, (b) => b.toString(16).padStart(2, "0")).join("");
  return { hex, header: `sha-256=:${bytesToBase64(sum)}:` };
}

// Hash decoded base64 file bytes for read/write integrity checks; invalid base64 throws.
export async function base64Sha256(b64: string): Promise<string> {
  return (await sha256Of(new Blob([base64ToBytes(b64)]))).hex;
}
