// Zero-dependency ISO/IEC 18004 QR Code SVG generator (Byte mode, ECC Level L, Versions 1..15).
// Used offline for shareable Strategy Pipeline links with strict CSP compliance.

export interface QrSvgResult {
  version: number;
  size: number;
  viewSize: number;
  path: string;
}

// Per-version ECC-L table: [totalCodewords, ecPerBlock, numBlocksG1, dataPerBlockG1, numBlocksG2, dataPerBlockG2]
const VER_L: readonly (
  readonly [number, number, number, number, number, number] | null
)[] = [
  null,
  [26, 7, 1, 19, 0, 0],
  [44, 10, 1, 34, 0, 0],
  [70, 15, 1, 55, 0, 0],
  [100, 20, 1, 80, 0, 0],
  [134, 26, 1, 108, 0, 0],
  [172, 18, 2, 68, 0, 0],
  [196, 20, 2, 78, 0, 0],
  [242, 24, 2, 97, 0, 0],
  [292, 30, 2, 116, 0, 0],
  [346, 18, 2, 68, 2, 69],
  [404, 20, 4, 81, 0, 0],
  [466, 24, 2, 92, 2, 93],
  [532, 26, 4, 107, 0, 0],
  [581, 30, 3, 115, 1, 116],
  [655, 22, 5, 87, 1, 88],
];

const ALIGN: readonly (readonly number[])[] = [
  [],
  [],
  [6, 18],
  [6, 22],
  [6, 26],
  [6, 30],
  [6, 34],
  [6, 22, 38],
  [6, 24, 42],
  [6, 26, 46],
  [6, 28, 50],
  [6, 30, 54],
  [6, 32, 58],
  [6, 34, 62],
  [6, 26, 46, 66],
  [6, 26, 48, 70],
];

const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
{
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255];
}
const gfMul = (a: number, b: number): number =>
  a === 0 || b === 0 ? 0 : GF_EXP[GF_LOG[a] + GF_LOG[b]];

function rsGenerator(degree: number): Uint8Array {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i++) {
    const next = new Uint8Array(poly.length + 1);
    const root = GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], root);
    }
    poly = next;
  }
  return poly;
}

function rsRemainder(data: Uint8Array, ecLen: number): Uint8Array {
  const gen = rsGenerator(ecLen);
  const rem = new Uint8Array(ecLen);
  for (let i = 0; i < data.length; i++) {
    const factor = data[i] ^ rem[0];
    rem.copyWithin(0, 1);
    rem[ecLen - 1] = 0;
    if (factor !== 0) {
      for (let j = 0; j < ecLen; j++) rem[j] ^= gfMul(gen[j + 1], factor);
    }
  }
  return rem;
}

function formatBits(mask: number): number {
  const data = (0b01 << 3) | mask;
  let rem = data << 10;
  for (let i = 14; i >= 10; i--) {
    if ((rem >> i) & 1) rem ^= 0x537 << (i - 10);
  }
  return ((data << 10) | rem) ^ 0x5412;
}

function versionBits(ver: number): number {
  let rem = ver << 12;
  for (let i = 17; i >= 12; i--) {
    if ((rem >> i) & 1) rem ^= 0x1f25 << (i - 12);
  }
  return (ver << 12) | rem;
}

function encodeCodewords(bytes: Uint8Array, ver: number): number[] {
  const spec = VER_L[ver];
  if (!spec) return [];
  const [, ecLen, b1, d1, b2, d2] = spec;
  const dataCap = b1 * d1 + b2 * d2;
  const bits: number[] = [];
  const pushBits = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >> i) & 1);
  };
  pushBits(0b0100, 4);
  pushBits(bytes.length, ver <= 9 ? 8 : 16);
  for (const b of bytes) pushBits(b, 8);
  const capBits = dataCap * 8;
  for (let i = 0; i < 4 && bits.length < capBits; i++) bits.push(0);
  while (bits.length % 8 !== 0) bits.push(0);
  const cw: number[] = [];
  for (let i = 0; i < bits.length; i += 8) {
    let v = 0;
    for (let j = 0; j < 8; j++) v = (v << 1) | bits[i + j];
    cw.push(v);
  }
  let pad = 0;
  while (cw.length < dataCap) {
    cw.push(pad % 2 === 0 ? 0xec : 0x11);
    pad++;
  }
  const blocks: Uint8Array[] = [];
  const ecs: Uint8Array[] = [];
  let offset = 0;
  for (let i = 0; i < b1 + b2; i++) {
    const len = i < b1 ? d1 : d2;
    const blk = Uint8Array.from(cw.slice(offset, offset + len));
    offset += len;
    blocks.push(blk);
    ecs.push(rsRemainder(blk, ecLen));
  }
  const out: number[] = [];
  const maxD = Math.max(d1, d2);
  for (let i = 0; i < maxD; i++) {
    for (const blk of blocks) if (i < blk.length) out.push(blk[i]);
  }
  for (let i = 0; i < ecLen; i++) {
    for (const ec of ecs) out.push(ec[i]);
  }
  return out;
}

function buildMatrix(
  ver: number,
  codewords: readonly number[],
): { size: number; modules: Uint8Array[] } {
  const size = ver * 4 + 17;
  const mod = Array.from({ length: size }, () => new Uint8Array(size));
  const fn = Array.from({ length: size }, () => new Uint8Array(size));
  const setFn = (r: number, c: number, dark: boolean) => {
    if (r < 0 || c < 0 || r >= size || c >= size) return;
    mod[r][c] = dark ? 1 : 0;
    fn[r][c] = 1;
  };
  const drawFinder = (tr: number, tc: number) => {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const inOuter = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
        const onBorder = dr === 0 || dr === 6 || dc === 0 || dc === 6;
        const inCore = dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4;
        setFn(tr + dr, tc + dc, inOuter && (onBorder || inCore));
      }
    }
  };
  drawFinder(0, 0);
  drawFinder(0, size - 7);
  drawFinder(size - 7, 0);
  for (let i = 8; i < size - 8; i++) {
    setFn(6, i, i % 2 === 0);
    setFn(i, 6, i % 2 === 0);
  }
  const centers = ALIGN[ver] ?? [];
  for (const r of centers) {
    for (const c of centers) {
      if (fn[r][c]) continue;
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          setFn(r + dr, c + dc, Math.max(Math.abs(dr), Math.abs(dc)) !== 1);
        }
      }
    }
  }
  for (let i = 0; i <= 8; i++) {
    if (!fn[8][i]) setFn(8, i, false);
    if (!fn[i][8]) setFn(i, 8, false);
  }
  for (let i = 0; i < 8; i++) {
    setFn(8, size - 1 - i, false);
    setFn(size - 1 - i, 8, false);
  }
  setFn(size - 8, 8, true);
  if (ver >= 7) {
    const vb = versionBits(ver);
    for (let i = 0; i < 18; i++) {
      const bit = Boolean((vb >> i) & 1);
      const a = Math.floor(i / 3);
      const b = size - 11 + (i % 3);
      setFn(a, b, bit);
      setFn(b, a, bit);
    }
  }

  let bitIdx = 0;
  const totalBits = codewords.length * 8;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    const upward = ((size - 1 - right) >> 1) % 2 === 0;
    for (let step = 0; step < size; step++) {
      const r = upward ? size - 1 - step : step;
      for (let j = 0; j < 2; j++) {
        const c = right - j;
        if (fn[r][c]) continue;
        let dark = 0;
        if (bitIdx < totalBits) {
          dark = (codewords[bitIdx >> 3] >> (7 - (bitIdx & 7))) & 1;
          bitIdx++;
        }
        mod[r][c] = dark;
      }
    }
  }

  const maskCond = (m: number, r: number, c: number): boolean =>
    m === 0
      ? (r + c) % 2 === 0
      : m === 1
        ? r % 2 === 0
        : m === 2
          ? c % 3 === 0
          : m === 3
            ? (r + c) % 3 === 0
            : m === 4
              ? (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0
              : m === 5
                ? ((r * c) % 2) + ((r * c) % 3) === 0
                : m === 6
                  ? (((r * c) % 2) + ((r * c) % 3)) % 2 === 0
                  : (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;

  const applyMask = (m: number): Uint8Array[] => {
    const grid = mod.map((row) => new Uint8Array(row));
    for (let r = 0; r < size; r++) {
      for (let c = 0; c < size; c++) {
        if (!fn[r][c] && maskCond(m, r, c)) grid[r][c] ^= 1;
      }
    }
    const fb = formatBits(m);
    for (let i = 0; i <= 5; i++) grid[8][i] = (fb >> (14 - i)) & 1;
    grid[8][7] = (fb >> 8) & 1;
    grid[8][8] = (fb >> 7) & 1;
    grid[7][8] = (fb >> 6) & 1;
    for (let i = 0; i <= 5; i++) grid[5 - i][8] = (fb >> (5 - i)) & 1;
    for (let i = 0; i < 8; i++) grid[8][size - 1 - i] = (fb >> i) & 1;
    for (let i = 0; i < 7; i++) grid[size - 7 + i][8] = (fb >> (14 - i)) & 1;
    return grid;
  };

  const penalty = (grid: Uint8Array[]): number => {
    let score = 0;
    for (let r = 0; r < size; r++) {
      let run = 1;
      for (let c = 1; c < size; c++) {
        if (grid[r][c] === grid[r][c - 1]) run++;
        else {
          if (run >= 5) score += 3 + (run - 5);
          run = 1;
        }
      }
      if (run >= 5) score += 3 + (run - 5);
    }
    for (let c = 0; c < size; c++) {
      let run = 1;
      for (let r = 1; r < size; r++) {
        if (grid[r][c] === grid[r - 1][c]) run++;
        else {
          if (run >= 5) score += 3 + (run - 5);
          run = 1;
        }
      }
      if (run >= 5) score += 3 + (run - 5);
    }
    for (let r = 0; r < size - 1; r++) {
      for (let c = 0; c < size - 1; c++) {
        const v = grid[r][c];
        if (
          v === grid[r][c + 1] &&
          v === grid[r + 1][c] &&
          v === grid[r + 1][c + 1]
        ) {
          score += 3;
        }
      }
    }
    let dark = 0;
    for (let r = 0; r < size; r++) {
      for (let c = 0; c < size; c++) {
        if (grid[r][c]) dark++;
      }
    }
    const pct = Math.abs((dark * 100) / (size * size) - 50);
    score += Math.floor(pct / 5) * 10;
    return score;
  };

  let bestGrid = applyMask(0);
  let bestScore = penalty(bestGrid);
  for (let m = 1; m < 8; m++) {
    const g = applyMask(m);
    const s = penalty(g);
    if (s < bestScore) {
      bestScore = s;
      bestGrid = g;
    }
  }
  return { size, modules: bestGrid };
}

export function encodeQrSvgPath(text: string): QrSvgResult | null {
  const bytes = new TextEncoder().encode(String(text ?? ""));
  let ver = 0;
  for (let v = 1; v < VER_L.length; v++) {
    const spec = VER_L[v];
    if (!spec) continue;
    const [, , b1, d1, b2, d2] = spec;
    const capBytes = b1 * d1 + b2 * d2 - (v <= 9 ? 2 : 3);
    if (bytes.length <= capBytes) {
      ver = v;
      break;
    }
  }
  if (!ver) return null;
  const cw = encodeCodewords(bytes, ver);
  const { size, modules } = buildMatrix(ver, cw);
  const quiet = 3;
  const viewSize = size + quiet * 2;
  const parts: string[] = [];
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; c++) {
      if (modules[r][c]) parts.push(`M${c + quiet},${r + quiet}h1v1h-1z`);
    }
  }
  return { version: ver, size, viewSize, path: parts.join("") };
}
