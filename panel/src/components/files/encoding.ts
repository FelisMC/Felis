export const BINARY_EXTENSION =
  /\.(jar|zip|gz|tar|7z|rar|dat|mca|mcr|schem|schematic|nbt|db|sqlite|png|jpe?g|gif|webp|ico|ogg|mp[34]|pdf|class|exe|dll|so|bin)$/i;

/** Returns null for invalid UTF-8 or NUL bytes: such files open read-only because a textarea round-trip would corrupt them. */
export function decodeText(bytes: Uint8Array): string | null {
  try {
    const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    return text.includes("\u0000") ? null : text;
  } catch {
    return null;
  }
}

/** hasBOM reports a UTF-8 byte order mark, which decodeText leaves out of the text. */
export function hasBOM(bytes: Uint8Array): boolean {
  return bytes[0] === 0xef && bytes[1] === 0xbb && bytes[2] === 0xbf;
}

export function encodeText(text: string, bom = false): Uint8Array {
  return new TextEncoder().encode(bom ? `\ufeff${text}` : text);
}

/** dominantLineBreak returns the most frequent line break of text, "\n" when it has none. */
export function dominantLineBreak(text: string): "\r\n" | "\r" | "\n" {
  const count = (pattern: RegExp) => text.match(pattern)?.length ?? 0;
  const crlf = count(/\r\n/g);
  const cr = count(/\r/g) - crlf;
  const lf = count(/\n/g) - crlf;
  if (crlf > 0 && crlf >= cr && crlf >= lf) return "\r\n";
  return cr > lf ? "\r" : "\n";
}

export function isArchive(name: string): boolean {
  return /\.(zip|tar|tar\.gz|tgz)$/i.test(name);
}
