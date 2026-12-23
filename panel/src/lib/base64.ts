/** Chunked to stay under the String.fromCharCode argument limit. */
export function bytesToBase64(bytes: Uint8Array): string {
  let bin = "";
  for (let i = 0; i < bytes.length; i += 0x8000) {
    bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  }
  return btoa(bin);
}

export function base64ToBytes(b64: string): Uint8Array<ArrayBuffer> {
  return Uint8Array.from(atob(b64), (char) => char.charCodeAt(0));
}

export function bytesToBase64url(bytes: ArrayBuffer): string {
  return bytesToBase64(new Uint8Array(bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function base64urlToBytes(str: string): Uint8Array<ArrayBuffer> {
  return base64ToBytes(str.replace(/-/g, "+").replace(/_/g, "/"));
}
