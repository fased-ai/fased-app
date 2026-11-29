// Exact 1:1 port of WEN retail-amount.mjs formatting for Fased #mine.
// Preserves full precision via BigInt where raw atoms/lamports are available,
// with safe float adapters for numeric telemetry fields.

const SUB_DIGITS = ["₀", "₁", "₂", "₃", "₄", "₅", "₆", "₇", "₈", "₉"] as const;

function toSubscript(n: number): string {
  return String(n)
    .split("")
    .map((ch) => SUB_DIGITS[Number(ch)] ?? ch)
    .join("");
}

export function formatRetailAmount(
  raw: string | bigint | number | null | undefined,
  decimals: number,
): string | null {
  if (raw === null || raw === undefined) return null;
  const s = String(raw).trim();
  if (
    !/^\d+$/.test(s) ||
    !Number.isInteger(decimals) ||
    decimals < 0 ||
    decimals > 18
  ) {
    return null;
  }
  const digits = BigInt(s)
    .toString()
    .padStart(decimals + 1, "0");
  const whole = (decimals ? digits.slice(0, -decimals) : digits).replace(
    /\B(?=(\d{3})+(?!\d))/g,
    ",",
  );
  const fraction = decimals ? digits.slice(-decimals).replace(/0+$/, "") : "";
  return whole + (fraction ? `.${fraction}` : "");
}

function formatFixedHuman(
  raw: string,
  decimals: number,
  maxDp: number,
): string | null {
  const exact = formatRetailAmount(raw, decimals);
  if (exact === null) return null;
  const dot = exact.indexOf(".");
  if (dot < 0 || maxDp >= decimals) return exact;
  const frac = exact.slice(dot + 1);
  if (frac.length <= maxDp) return exact;
  const scale = 10n ** BigInt(decimals - maxDp);
  const rounded = (BigInt(raw) + scale / 2n) / scale;
  if (rounded === 0n) return exact;
  const digits = rounded.toString().padStart(maxDp + 1, "0");
  const rWhole = (maxDp ? digits.slice(0, -maxDp) : digits).replace(
    /\B(?=(\d{3})+(?!\d))/g,
    ",",
  );
  const rFrac = maxDp ? digits.slice(-maxDp).replace(/0+$/, "") : "";
  return rWhole + (rFrac ? `.${rFrac}` : "");
}

function formatSubscriptSmall(
  abs: bigint,
  decimals: number,
  sigFigs = 2,
): string | null {
  const padded = abs.toString().padStart(decimals + 1, "0");
  const frac = padded.slice(-decimals);
  let zeros = 0;
  while (zeros < frac.length && frac[zeros] === "0") zeros++;
  if (zeros < 3) return null;
  const sigRaw = frac.slice(zeros);
  if (!sigRaw) return "0";
  let lead = sigRaw.slice(0, sigFigs);
  const nextDigit = sigRaw[sigFigs];
  if (nextDigit && Number(nextDigit) >= 5) {
    const bumped = String(Number(lead) + 1);
    if (bumped.length > lead.length) {
      zeros -= 1;
      lead = bumped.slice(0, sigFigs);
      if (zeros < 3) return null;
    } else {
      lead = bumped.padStart(lead.length, "0");
    }
  }
  const trimmed = lead.replace(/0+$/, "") || "1";
  return `0.0${toSubscript(zeros)}${trimmed}`;
}

function formatCompactSuffix(abs: bigint, decimals: number): string | null {
  const whole = Number(abs) / 10 ** decimals;
  if (whole >= 1_000_000) {
    return `${(whole / 1_000_000).toFixed(1).replace(/\.?0+$/, "")}M`;
  }
  if (whole >= 1_000) {
    return `${(whole / 1_000).toFixed(1).replace(/\.?0+$/, "")}k`;
  }
  return null;
}

export function solToLamportsBig(
  sol: number | string | null | undefined,
): bigint {
  if (sol === null || sol === undefined) return 0n;
  if (typeof sol === "number") {
    if (!Number.isFinite(sol) || sol === 0) return 0n;
    return BigInt(Math.round(sol * 1e9));
  }
  const s = sol.trim();
  if (!s) return 0n;
  if (/^-?\d+$/.test(s) && s.length >= 7) {
    // Callers passing decimal SOL strings like "0.1" won't hit this; only integer strings
    return BigInt(s) * 1_000_000_000n;
  }
  const m = s.match(/^(-?)(\d*)(?:\.(\d*))?$/);
  if (!m) return 0n;
  const neg = m[1] === "-";
  const whole = m[2] || "0";
  const frac = (m[3] || "").slice(0, 9).padEnd(9, "0");
  const val = BigInt(whole) * 1_000_000_000n + BigInt(frac);
  return neg ? -val : val;
}

export function parseDecimalToLamports(raw: string): bigint | null {
  const s = raw.trim();
  if (!s || !/^\d*(?:\.\d*)?$/.test(s) || s === ".") return null;
  const [wPart = "0", fPart = ""] = s.split(".");
  if (fPart.length > 9) return null;
  const whole = BigInt(wPart || "0");
  const frac = BigInt(fPart.padEnd(9, "0") || "0");
  const total = whole * 1_000_000_000n + frac;
  if (total <= 0n || total >= 1n << 64n) return null;
  return total;
}

export function formatSolHuman(
  lamports: string | bigint | null | undefined,
  opts: { compact?: boolean } = {},
): string {
  if (lamports === null || lamports === undefined) return "0";
  const s = String(lamports).trim();
  if (!/^-?\d+$/.test(s)) return "0";
  const v = BigInt(s);
  if (v === 0n) return "0";
  const neg = v < 0n;
  const abs = neg ? -v : v;
  const sign = neg ? "−" : "";
  if (opts.compact) {
    const suff = formatCompactSuffix(abs, 9);
    if (suff) return sign + suff;
  }
  if (abs < 1_000_000n) {
    const sub = formatSubscriptSmall(abs, 9, 2);
    if (sub) return sign + sub;
  }
  const dp = abs >= 1_000_000_000n ? 1 : abs >= 10_000_000n ? 2 : 3;
  return sign + (formatFixedHuman(abs.toString(), 9, dp) ?? "0");
}

export function formatSolFloat(
  sol: number | null | undefined,
  opts: { compact?: boolean } = {},
): string {
  if (typeof sol !== "number" || !Number.isFinite(sol) || sol === 0) return "0";
  return formatSolHuman(BigInt(Math.round(sol * 1e9)), opts);
}

export function formatSatHuman(
  atoms: string | bigint | null | undefined,
  opts: { compact?: boolean } = {},
): string {
  if (atoms === null || atoms === undefined) return "0";
  const s = String(atoms).trim();
  if (!/^-?\d+$/.test(s)) return "0";
  const v = BigInt(s);
  if (v === 0n) return "0";
  const neg = v < 0n;
  const abs = neg ? -v : v;
  const sign = neg ? "−" : "";
  if (opts.compact) {
    const suff = formatCompactSuffix(abs, 9);
    if (suff) return sign + suff;
  }
  if (abs < 1_000_000n) {
    const sub = formatSubscriptSmall(abs, 9, 2);
    if (sub) return sign + sub;
  }
  const dp = abs >= 1_000_000_000n ? 1 : abs >= 10_000_000n ? 2 : 3;
  return sign + (formatFixedHuman(abs.toString(), 9, dp) ?? "0");
}

export function formatSatFloat(
  sat: number | null | undefined,
  opts: { compact?: boolean } = {},
): string {
  if (typeof sat !== "number" || !Number.isFinite(sat) || sat === 0) return "0";
  return formatSatHuman(BigInt(Math.round(sat * 1e9)), opts);
}

export function formatBtcHuman(
  atoms: string | bigint | null | undefined,
): string {
  if (atoms === null || atoms === undefined) return "0";
  const s = String(atoms).trim();
  if (!/^-?\d+$/.test(s)) return "0";
  const v = BigInt(s);
  if (v === 0n) return "0";
  const neg = v < 0n;
  const abs = neg ? -v : v;
  const sign = neg ? "−" : "";
  if (abs < 100_000n) {
    const sub = formatSubscriptSmall(abs, 8, 2);
    if (sub) return sign + sub;
  }
  const dp = abs >= 100_000_000n ? 2 : abs >= 1_000_000n ? 3 : 4;
  return sign + (formatFixedHuman(abs.toString(), 8, dp) ?? "0");
}

export function formatBtcFloat(btc: number | null | undefined): string {
  if (typeof btc !== "number" || !Number.isFinite(btc) || btc === 0) return "0";
  return formatBtcHuman(BigInt(Math.round(btc * 1e8)));
}

export function exactTip(
  raw: string | bigint | null | undefined,
  decimals: number,
  unit: string,
): string | undefined {
  if (raw === null || raw === undefined) return undefined;
  const s = String(raw).trim();
  if (!/^-?\d+$/.test(s)) return undefined;
  const neg = s.startsWith("-");
  const exact = formatRetailAmount(neg ? s.slice(1) : s, decimals);
  return exact ? `${neg ? "−" : ""}${exact} ${unit}` : undefined;
}

export function exactFloatTip(
  val: number | null | undefined,
  decimals: number,
  unit: string,
): string | undefined {
  if (typeof val !== "number" || !Number.isFinite(val)) return undefined;
  const scaled = BigInt(Math.round(val * 10 ** decimals));
  return exactTip(scaled, decimals, unit);
}

export function formatSolChip(lamports: bigint): string {
  const exact = formatRetailAmount(lamports.toString(), 9) ?? "0";
  const num = Number(lamports) / 1e9;
  if (num >= 10) return num.toFixed(1).replace(/\.?0+$/, "");
  if (num >= 1) return num.toFixed(2).replace(/\.?0+$/, "");
  if (num >= 0.01) return num.toFixed(3).replace(/\.?0+$/, "");
  return exact;
}
