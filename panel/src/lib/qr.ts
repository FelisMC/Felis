// Minimal offline ISO/IEC 18004 QR encoder (Byte mode, ECC-M, Versions 1-10) so TOTP secrets never leave the browser.

interface VersionSpec {
  version: number;
  dataCodewords: number;
  ecPerBlock: number;
  blocks: readonly [count: number, dataWords: number][];
  alignments: readonly number[];
}

// Capacity and Reed-Solomon block tables for Error Correction Level M (ISO/IEC 18004 Table 9).
const VERSIONS_M: readonly VersionSpec[] = [
  { version: 1, dataCodewords: 16, ecPerBlock: 10, blocks: [[1, 16]], alignments: [] },
  { version: 2, dataCodewords: 28, ecPerBlock: 16, blocks: [[1, 28]], alignments: [6, 18] },
  { version: 3, dataCodewords: 44, ecPerBlock: 26, blocks: [[1, 44]], alignments: [6, 22] },
  { version: 4, dataCodewords: 64, ecPerBlock: 18, blocks: [[2, 32]], alignments: [6, 26] },
  { version: 5, dataCodewords: 86, ecPerBlock: 24, blocks: [[2, 43]], alignments: [6, 30] },
  { version: 6, dataCodewords: 108, ecPerBlock: 16, blocks: [[4, 27]], alignments: [6, 34] },
  { version: 7, dataCodewords: 124, ecPerBlock: 18, blocks: [[4, 31]], alignments: [6, 22, 38] },
  { version: 8, dataCodewords: 154, ecPerBlock: 22, blocks: [[2, 38], [2, 39]], alignments: [6, 24, 42] },
  { version: 9, dataCodewords: 182, ecPerBlock: 22, blocks: [[3, 36], [2, 37]], alignments: [6, 26, 46] },
  { version: 10, dataCodewords: 216, ecPerBlock: 26, blocks: [[4, 43], [1, 44]], alignments: [6, 28, 50] },
];

const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255];
})();

function gfMul(a: number, b: number): number {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsGenerator(degree: number): Uint8Array {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i++) {
    const next = new Uint8Array(poly.length + 1);
    const factor = GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], factor);
    }
    poly = next;
  }
  return poly;
}

function rsRemainder(data: Uint8Array, ecCount: number): Uint8Array {
  const gen = rsGenerator(ecCount);
  const rem = new Uint8Array(ecCount);
  for (const byte of data) {
    const factor = byte ^ rem[0];
    rem.copyWithin(0, 1);
    rem[ecCount - 1] = 0;
    if (factor !== 0) {
      for (let j = 0; j < ecCount; j++) {
        rem[j] ^= gfMul(gen[j + 1], factor);
      }
    }
  }
  return rem;
}

function selectVersion(byteLen: number): VersionSpec {
  for (const spec of VERSIONS_M) {
    const countBits = spec.version <= 9 ? 8 : 16;
    const capacityBytes = Math.floor((spec.dataCodewords * 8 - 4 - countBits) / 8);
    if (byteLen <= capacityBytes) return spec;
  }
  throw new Error("QR payload exceeds version 10 capacity");
}

function buildCodewords(bytes: Uint8Array, spec: VersionSpec): Uint8Array {
  const bits: number[] = [];
  const pushBits = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1);
  };

  pushBits(0b0100, 4); // Byte mode indicator
  pushBits(bytes.length, spec.version <= 9 ? 8 : 16);
  for (const b of bytes) pushBits(b, 8);

  const totalBits = spec.dataCodewords * 8;
  const term = Math.min(4, totalBits - bits.length);
  pushBits(0, term);
  while (bits.length % 8 !== 0) bits.push(0);

  const data = new Uint8Array(spec.dataCodewords);
  let byteIdx = 0;
  for (let i = 0; i < bits.length; i += 8) {
    let v = 0;
    for (let j = 0; j < 8; j++) v = (v << 1) | bits[i + j];
    data[byteIdx++] = v;
  }
  const padBytes = [0xec, 0x11];
  for (let p = 0; byteIdx < spec.dataCodewords; p++) {
    data[byteIdx++] = padBytes[p & 1];
  }

  const dataBlocks: Uint8Array[] = [];
  const ecBlocks: Uint8Array[] = [];
  let offset = 0;
  for (const [count, words] of spec.blocks) {
    for (let i = 0; i < count; i++) {
      const slice = data.subarray(offset, offset + words);
      offset += words;
      dataBlocks.push(slice);
      ecBlocks.push(rsRemainder(slice, spec.ecPerBlock));
    }
  }

  const total = spec.dataCodewords + ecBlocks.length * spec.ecPerBlock;
  const out = new Uint8Array(total);
  let pos = 0;
  const maxDataLen = Math.max(...dataBlocks.map((b) => b.length));
  for (let i = 0; i < maxDataLen; i++) {
    for (const block of dataBlocks) {
      if (i < block.length) out[pos++] = block[i];
    }
  }
  for (let i = 0; i < spec.ecPerBlock; i++) {
    for (const ec of ecBlocks) out[pos++] = ec[i];
  }
  return out;
}

function formatBitsM(mask: number): number {
  const data = (0b00 << 3) | mask; // ECC level M = 00
  let rem = data << 10;
  for (let i = 4; i >= 0; i--) {
    if ((rem >>> (i + 10)) & 1) rem ^= 0x537 << i;
  }
  return ((data << 10) | rem) ^ 0x5412;
}

function versionBits(version: number): number {
  let rem = version << 12;
  for (let i = 5; i >= 0; i--) {
    if ((rem >>> (i + 12)) & 1) rem ^= 0x1f25 << i;
  }
  return (version << 12) | rem;
}

function maskMatches(mask: number, r: number, c: number): boolean {
  switch (mask) {
    case 0: return (r + c) % 2 === 0;
    case 1: return r % 2 === 0;
    case 2: return c % 3 === 0;
    case 3: return (r + c) % 3 === 0;
    case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
    case 5: return ((r * c) % 2) + ((r * c) % 3) === 0;
    case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
    default: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
  }
}

function penaltyScore(grid: boolean[][]): number {
  const n = grid.length;
  let score = 0;
  for (let r = 0; r < n; r++) {
    let runRow = 1;
    let runCol = 1;
    for (let c = 1; c < n; c++) {
      if (grid[r][c] === grid[r][c - 1]) {
        runRow++;
        if (runRow === 5) score += 3;
        else if (runRow > 5) score += 1;
      } else {
        runRow = 1;
      }
      if (grid[c][r] === grid[c - 1][r]) {
        runCol++;
        if (runCol === 5) score += 3;
        else if (runCol > 5) score += 1;
      } else {
        runCol = 1;
      }
    }
  }
  for (let r = 0; r < n - 1; r++) {
    for (let c = 0; c < n - 1; c++) {
      const v = grid[r][c];
      if (v === grid[r][c + 1] && v === grid[r + 1][c] && v === grid[r + 1][c + 1]) score += 3;
    }
  }
  return score;
}

export interface QRMatrix {
  version: number;
  size: number;
  modules: boolean[][];
}

export function encodeQR(text: string): QRMatrix {
  const bytes = new TextEncoder().encode(text);
  const spec = selectVersion(bytes.length);
  const codewords = buildCodewords(bytes, spec);
  const size = spec.version * 4 + 17;

  const isFunc: boolean[][] = Array.from({ length: size }, () => Array(size).fill(false));
  const base: boolean[][] = Array.from({ length: size }, () => Array(size).fill(false));

  const setFunc = (r: number, c: number, dark: boolean) => {
    if (r < 0 || c < 0 || r >= size || c >= size) return;
    isFunc[r][c] = true;
    base[r][c] = dark;
  };

  const drawFinder = (tr: number, tc: number) => {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const dist = Math.max(Math.abs(dr - 3), Math.abs(dc - 3));
        setFunc(tr + dr, tc + dc, dist !== 2 && dist !== 4);
      }
    }
  };
  drawFinder(0, 0);
  drawFinder(0, size - 7);
  drawFinder(size - 7, 0);

  for (let i = 8; i < size - 8; i++) {
    setFunc(6, i, i % 2 === 0);
    setFunc(i, 6, i % 2 === 0);
  }

  const firstAlign = spec.alignments[0];
  const lastAlign = spec.alignments[spec.alignments.length - 1];
  for (const r of spec.alignments) {
    for (const c of spec.alignments) {
      if (
        (r === firstAlign && c === firstAlign) ||
        (r === firstAlign && c === lastAlign) ||
        (r === lastAlign && c === firstAlign)
      ) continue;
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          setFunc(r + dr, c + dc, Math.max(Math.abs(dr), Math.abs(dc)) !== 1);
        }
      }
    }
  }

  // Reserve format info areas and fixed dark module.
  for (let i = 0; i <= 8; i++) {
    if (!isFunc[8][i]) setFunc(8, i, false);
    if (!isFunc[i][8]) setFunc(i, 8, false);
  }
  for (let i = size - 8; i < size; i++) {
    setFunc(8, i, false);
    setFunc(i, 8, false);
  }
  setFunc(spec.version * 4 + 9, 8, true);

  if (spec.version >= 7) {
    const vb = versionBits(spec.version);
    for (let i = 0; i < 18; i++) {
      const bit = ((vb >>> i) & 1) === 1;
      const a = Math.floor(i / 3);
      const b = size - 11 + (i % 3);
      setFunc(a, b, bit);
      setFunc(b, a, bit);
    }
  }

  // Place data bits in standard upward/downward two-column zigzag.
  let bitIdx = 0;
  const totalBits = codewords.length * 8;
  for (let right = size - 1; right >= 1; right -= 2) {
    // Skip vertical timing column 6 per ISO/IEC 18004.
    if (right === 6) right = 5;
    const upward = ((size - 1 - right) >> 1) % 2 === 0;
    for (let vert = 0; vert < size; vert++) {
      const r = upward ? size - 1 - vert : vert;
      for (let j = 0; j < 2; j++) {
        const c = right - j;
        if (isFunc[r][c]) continue;
        let dark = false;
        if (bitIdx < totalBits) {
          dark = ((codewords[bitIdx >>> 3] >>> (7 - (bitIdx & 7))) & 1) === 1;
          bitIdx++;
        }
        base[r][c] = dark;
      }
    }
  }

  const writeFormat = (grid: boolean[][], mask: number) => {
    const fb = formatBitsM(mask);
    for (let i = 0; i <= 5; i++) grid[8][i] = ((fb >>> (14 - i)) & 1) === 1;
    grid[8][7] = ((fb >>> 8) & 1) === 1;
    grid[8][8] = ((fb >>> 7) & 1) === 1;
    grid[7][8] = ((fb >>> 6) & 1) === 1;
    for (let i = 9; i < 15; i++) grid[14 - i][8] = ((fb >>> (14 - i)) & 1) === 1;

    for (let i = 0; i < 8; i++) grid[8][size - 1 - i] = ((fb >>> i) & 1) === 1;
    for (let i = 8; i < 15; i++) grid[size - 15 + i][8] = ((fb >>> i) & 1) === 1;
  };

  let bestGrid = base;
  let bestScore = Infinity;
  for (let mask = 0; mask < 8; mask++) {
    const candidate = base.map((row, r) =>
      row.map((val, c) => (isFunc[r][c] ? val : val !== maskMatches(mask, r, c))),
    );
    writeFormat(candidate, mask);
    const score = penaltyScore(candidate);
    if (score < bestScore) {
      bestScore = score;
      bestGrid = candidate;
    }
  }

  return { version: spec.version, size, modules: bestGrid };
}
