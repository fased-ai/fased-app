// Exact 1:1 port of WEN retail-budget.mjs + shared curve parser & volatility regime classifier.

import { formatSolChip, parseDecimalToLamports } from "./mine-format";

export { parseDecimalToLamports };

export const MIN_RANGE_ENTRY_LAMPORTS = 10_000_000n; // 0.01 SOL

export interface MiningBudgetResult {
  valid: boolean;
  error: string | null;
  depositLamports: bigint;
  perRoundLamports: bigint;
  minPerRoundLamports: bigint;
  rounds: number;
  totalTurnoverLamports: bigint;
  splitFloored: boolean;
  concurrentFunded: number;
  hasConsecutive: boolean;
  consecutiveMinDepositLamports: bigint;
  fullUpfrontDepositLamports: bigint;
  consecutiveShortfall: boolean;
  allocationsLamports: bigint[] | null;
  returnToBudget: boolean;
}

export function hasConsecutiveSlots(offsets: readonly number[]): boolean {
  if (offsets.length < 2) return false;
  const sorted = [...offsets].sort((a, b) => a - b);
  for (let i = 1; i < sorted.length; i++) {
    if (sorted[i] - sorted[i - 1] === 1) return true;
  }
  return false;
}

export function allocateLamportsToRanges(
  perRoundLamports: bigint,
  weightsBps: readonly number[],
): bigint[] {
  const safe = [0, 1, 2, 3, 4].map((i) =>
    Math.max(0, Math.round(Number(weightsBps[i] ?? 0))),
  );
  const sum = safe.reduce((a, b) => a + b, 0);
  if (sum <= 0) return [0n, 0n, 0n, 0n, 0n];
  const raw = safe.map((w) => (perRoundLamports * BigInt(w)) / BigInt(sum));
  const rem = perRoundLamports - raw.reduce((a, b) => a + b, 0n);
  let best = 0;
  for (let i = 1; i < 5; i++) if (safe[i] > safe[best]) best = i;
  if (rem !== 0n && safe[best] > 0) {
    raw[best] += rem;
  }
  return raw;
}

export function computeMinPerRoundLamports(
  weightsBps: readonly number[],
): bigint {
  let min = 0n;
  for (let i = 0; i < 5; i++) {
    const w = Math.max(0, Math.round(Number(weightsBps[i] ?? 0)));
    if (w <= 0) continue;
    const req =
      (MIN_RANGE_ENTRY_LAMPORTS * 10_000n + BigInt(w) - 1n) / BigInt(w);
    if (req > min) min = req;
  }
  return min > 0n ? min : MIN_RANGE_ENTRY_LAMPORTS;
}

export function computeMiningBudget(opts: {
  depositInput: string;
  weightsBps: readonly number[];
  roundsCount: number;
  consecutive?: boolean;
}): MiningBudgetResult {
  const {
    depositInput,
    weightsBps,
    roundsCount: rounds,
    consecutive = rounds > 1,
  } = opts;
  const safeW = [0, 1, 2, 3, 4].map((i) =>
    Math.max(0, Math.round(Number(weightsBps[i] ?? 0))),
  );
  const minimum = computeMinPerRoundLamports(safeW);
  const consecutiveMinDeposit =
    rounds > 1 ? (minimum * 2005n + 999n) / 1000n : minimum;
  const fullUpfrontDeposit = minimum * BigInt(Math.max(1, rounds));

  const fail = (error: string): MiningBudgetResult => ({
    valid: false,
    error,
    depositLamports: 0n,
    perRoundLamports: 0n,
    minPerRoundLamports: minimum,
    rounds: Math.max(0, rounds),
    totalTurnoverLamports: 0n,
    splitFloored: false,
    concurrentFunded: 0,
    hasConsecutive: Boolean(rounds > 1 && consecutive),
    consecutiveMinDepositLamports: consecutiveMinDeposit,
    fullUpfrontDepositLamports: fullUpfrontDeposit,
    consecutiveShortfall: false,
    allocationsLamports: null,
    returnToBudget: rounds > 1,
  });

  const deposit = parseDecimalToLamports(depositInput);
  if (deposit === null || deposit <= 0n) {
    return fail("Enter a valid SOL deposit.");
  }
  if (!Number.isSafeInteger(rounds) || rounds < 1) {
    return fail("Choose at least one round.");
  }
  if (safeW.reduce((a, b) => a + b, 0) !== 10_000) {
    return fail("Allocation weights must total 100%.");
  }

  const split = deposit / BigInt(rounds);
  const perRound = rounds === 1 ? deposit : split > minimum ? split : minimum;
  const rangeAmounts = allocateLamportsToRanges(perRound, safeW);

  if (perRound > deposit) {
    return {
      ...fail(
        "Each selected range needs at least 0.01 SOL. Increase the deposit or reduce coverage.",
      ),
      depositLamports: deposit,
      perRoundLamports: deposit,
      allocationsLamports: allocateLamportsToRanges(deposit, safeW),
    };
  }

  for (let i = 0; i < 5; i++) {
    if (safeW[i] > 0 && rangeAmounts[i] < MIN_RANGE_ENTRY_LAMPORTS) {
      return {
        ...fail(
          "Each selected range needs at least 0.01 SOL. Increase the deposit or reduce coverage.",
        ),
        depositLamports: deposit,
        perRoundLamports: perRound,
        allocationsLamports: rangeAmounts,
      };
    }
  }

  const splitFloored = rounds > 1 && split < minimum;
  const totalTurnover = perRound * BigInt(rounds);
  const concurrentFunded = Number(deposit / perRound);
  const hasConsec = rounds > 1 && consecutive;
  const consecutiveShortfall = Boolean(
    rounds > 1 &&
    hasConsec &&
    deposit < totalTurnover &&
    deposit < (perRound * 2005n + 999n) / 1000n,
  );

  return {
    valid: true,
    error: null,
    depositLamports: deposit,
    perRoundLamports: perRound,
    minPerRoundLamports: minimum,
    rounds,
    totalTurnoverLamports: totalTurnover,
    splitFloored,
    concurrentFunded,
    hasConsecutive: hasConsec,
    consecutiveMinDepositLamports: consecutiveMinDeposit,
    fullUpfrontDepositLamports: fullUpfrontDeposit,
    consecutiveShortfall,
    allocationsLamports: rangeAmounts,
    returnToBudget: rounds > 1,
  };
}

function validWeights(weights: readonly number[]) {
  return (
    weights.length === 5 &&
    weights.every((w) => Number.isInteger(w) && w >= 0) &&
    weights.reduce((a, b) => a + b, 0) === 10000
  );
}

// Keep as many selected ranges as the signer's whole-basis-point minimum permits.
// Pin undersized ranges to the floor, then split the rest proportionally.
export function fitAllocationWeightsToBudget(
  weights: readonly number[],
  amount: bigint,
): number[] {
  if (
    !validWeights(weights) ||
    amount < MIN_RANGE_ENTRY_LAMPORTS ||
    amount >= computeMinPerRoundLamports(weights)
  )
    return [...weights];
  const floor = Number(
    (MIN_RANGE_ENTRY_LAMPORTS * 10000n + amount - 1n) / amount,
  );
  let active = weights
    .map((w, i) => ({ w, i }))
    .filter((r) => r.w > 0)
    .sort((a, b) => b.w - a.w || Math.abs(a.i - 2) - Math.abs(b.i - 2))
    .slice(0, Math.floor(10000 / floor));
  const next = [0, 0, 0, 0, 0];
  let available = 10000;
  while (active.length) {
    const sum = active.reduce((n, r) => n + r.w, 0);
    const small = active.filter((r) => r.w * available < floor * sum);
    if (small.length) {
      for (const r of small) next[r.i] = floor;
      available -= floor * small.length;
      active = active.filter((r) => next[r.i] === 0);
      continue;
    }
    let spare = available;
    for (const r of active) {
      next[r.i] = Math.floor((r.w * available) / sum);
      spare -= next[r.i];
    }
    active.sort(
      (a, b) => ((b.w * available) % sum) - ((a.w * available) % sum),
    );
    for (const r of active.slice(0, spare)) next[r.i]++;
    break;
  }
  return next;
}

// Preserve valid rolling schedules. Only suggest fully funded replacements.
export function suggestAllocation(
  weights: readonly number[],
  deposit: bigint,
  rounds: number,
) {
  if (
    !validWeights(weights) ||
    !Number.isSafeInteger(rounds) ||
    rounds < 1 ||
    deposit > BigInt(Number.MAX_SAFE_INTEGER) ||
    deposit >= computeMinPerRoundLamports(weights)
  )
    return null;
  const perRound = deposit / BigInt(rounds);
  if (perRound < MIN_RANGE_ENTRY_LAMPORTS) return null;
  const next = fitAllocationWeightsToBudget(weights, perRound);
  if (computeMinPerRoundLamports(next) > perRound) return null;
  const dropped = weights.flatMap((w, i) =>
    w > 0 && !next[i] ? ["ABCDE"[i]] : [],
  );
  return {
    weights: next,
    perRound,
    amounts: allocateLamportsToRanges(perRound, next),
    dropped,
  };
}

/** Exact WEN quick SOL chips: ['0.1', '0.5'] for 1r, clean presets >= consecutive min for >1r. */
export function computeQuickSolChips(
  weightsBps: readonly number[],
  rounds: number,
  consecutive = true,
): string[] {
  if (rounds <= 1) return ["0.1", "0.5"];
  const minPerRound = computeMinPerRoundLamports(weightsBps);
  const minLamports = consecutive
    ? (minPerRound * 2005n + 999n) / 1000n
    : minPerRound;
  const minSol = Number(minLamports) / 1e9;
  const cleanPresets = [0.1, 0.25, 0.5, 1, 2, 5, 10].filter(
    (v) => v >= Math.max(0.1, minSol),
  );
  if (cleanPresets.length >= 2) {
    return cleanPresets.slice(0, 2).map(String);
  }
  const low = minLamports > 100_000_000n ? minLamports : 100_000_000n;
  const high = low * 2n;
  const a = formatSolChip(low);
  const b = formatSolChip(high);
  return a === b ? [a] : [a, b];
}

/** Exact WEN ?curve= parser: accepts either raw "20,20,20,20,20" or full hash/query "?curve=...". */
export function parseSharedCurveParam(
  rawOrQuery: string | null | undefined,
): number[] | null {
  if (!rawOrQuery) return null;
  let raw = rawOrQuery.trim();
  const qIdx = raw.indexOf("?");
  if (qIdx >= 0) {
    const params = new URLSearchParams(raw.slice(qIdx + 1));
    raw = params.get("curve")?.trim() ?? "";
  }
  if (!raw || raw.length > 80) return null;
  const parts = raw.split(",");
  if (parts.length !== 5) return null;
  const nums: number[] = [];
  for (const p of parts) {
    const s = p.trim();
    if (!/^\d+(?:\.\d+)?$/.test(s)) return null;
    const n = Number(s);
    if (!Number.isFinite(n) || n < 0 || n > 1e9) return null;
    nums.push(n);
  }
  const sum = nums.reduce((a, b) => a + b, 0);
  if (sum <= 0) return null;
  const bps = nums.map((n) => Math.round((n / sum) * 10_000));
  const diff = 10_000 - bps.reduce((a, b) => a + b, 0);
  let maxIdx = 0;
  for (let i = 1; i < 5; i++) if (nums[i] > nums[maxIdx]) maxIdx = i;
  bps[maxIdx] = Math.max(0, bps[maxIdx] + diff);
  if (bps.reduce((a, b) => a + b, 0) !== 10_000) return null;
  return bps;
}

/** Exact WEN dynamic volatility regime classifier for Mining Rules modal. */
export function classifyVolatilityRegime(
  innerBps = 5,
  outerBps = 20,
): { label: string; boundsText: string } {
  const boundsText = `±${(innerBps / 100).toFixed(2)}% / ±${(outerBps / 100).toFixed(2)}%`;
  if (outerBps <= 16) return { label: "Calm", boundsText };
  if (outerBps <= 22) return { label: "Standard", boundsText };
  if (outerBps <= 36) return { label: "Elevated", boundsText };
  return { label: "High", boundsText };
}
