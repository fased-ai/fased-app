import type {
  LeaderboardRound,
  PortfolioResponse,
  SessionRecord,
} from "../../wen-mining";
import type { AggregatedPastRound } from "./mine-round-history";
import { RANGE_LABELS } from "../MineAllocationCurve";

// Pure Trading Journal analytics & local round-notes store for Fased #mine/portfolio.

const NOTES_PREFIX = "wen-journal-notes-v1:";
const MAX_NOTES = 200;
const MAX_NOTE_LEN = 120;
const RANGE_LETTERS = ["A", "B", "C", "D", "E"] as const;

export interface JournalRoundInput {
  roundSlot: number | string;
  committedSol: number;
  returnedSol: number;
  exactStakeSol?: number;
  satAwarded: number;
  btcAwarded?: number;
  curveWeightsBps?: readonly number[] | null;
  startSec?: number | null;
  winningRange?: number | null;
  innerBps?: number | null;
  outerBps?: number | null;
}

export interface JournalSessionInput {
  id: string;
  name?: string;
  status: string;
  roundsPlayed: number;
  roundsCount: number;
  committedSol: number;
  returnedSol?: number;
  curveWeightsBps?: readonly number[] | null;
}

export interface JournalBucketStats {
  key: string;
  rounds: number;
  hits: number;
  committedSol: number;
  returnedSol: number;
  netSol: number;
  sat: number;
  hitPct: number;
  retentionPct: number;
}

export interface JournalAnalytics {
  roundsCount: number;
  totalCommitted: number;
  totalReturned: number;
  netSolTotal: number;
  totalSat: number;
  totalBtc: number;
  retentionPct: number | null;
  hitRatePct: number | null;
  exactCapitalHitPct: number | null;
  profitFactor: number | null;
  maxDrawdownSol: number;
  avgNetSol: number;
  satPer01Sol: number | null;
  currentStreak: number;
  bestWinStreak: number;
  hourly: Array<{
    hour: number;
    rounds: number;
    hits: number;
    committedSol: number;
    netSol: number;
    sat: number;
    hitPct: number;
  }>;
  daily: Array<{
    date: string;
    rounds: number;
    hits: number;
    committedSol: number;
    netSol: number;
    sat: number;
    hitPct: number;
  }>;
  byPreset: JournalBucketStats[];
  byRegime: JournalBucketStats[];
  byRange: JournalBucketStats[];
  rangeMatrix: Array<{
    range: number;
    letter: string;
    allocPct: number;
    actualHitPct: number;
    edgePct: number;
    hits: number;
  }>;
  hasActualOutcomes: boolean;
  sessions: Array<{
    id: string;
    name: string;
    status: string;
    completedRounds: number;
    totalRounds: number;
    committedSol: number;
    returnedSol: number;
    netSol: number;
    preset: string;
  }>;
}

function safeOwnerKey(owner: string | null | undefined): string {
  const clean = typeof owner === "string" ? owner.trim() : "";
  return /^[A-Za-z0-9_-]{3,64}$/.test(clean) ? clean : "default";
}

export function loadRoundNotes(
  owner: string | null | undefined,
  storage?: Storage | null,
): Record<string, string> {
  const store =
    storage === undefined
      ? typeof localStorage !== "undefined"
        ? localStorage
        : null
      : storage;
  try {
    const raw = store?.getItem(NOTES_PREFIX + safeOwnerKey(owner));
    if (!raw || raw.length > 65_536) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (!/^\d{1,12}$/.test(k) || typeof v !== "string") continue;
      const trimmed = v.trim().slice(0, MAX_NOTE_LEN);
      if (trimmed) out[k] = trimmed;
      if (Object.keys(out).length >= MAX_NOTES) break;
    }
    return out;
  } catch {
    return {};
  }
}

export function saveRoundNote(
  owner: string | null | undefined,
  roundSlot: number | string,
  note: string,
  storage?: Storage | null,
): Record<string, string> {
  const store =
    storage === undefined
      ? typeof localStorage !== "undefined"
        ? localStorage
        : null
      : storage;
  const slot = String(roundSlot ?? "");
  const cur = loadRoundNotes(owner, store);
  if (!/^\d{1,12}$/.test(slot)) return cur;
  const trimmed = String(note ?? "")
    .trim()
    .slice(0, MAX_NOTE_LEN);
  const next = { ...cur };
  if (!trimmed) {
    delete next[slot];
  } else {
    next[slot] = trimmed;
  }
  const keys = Object.keys(next);
  if (keys.length > MAX_NOTES) {
    keys.sort((a, b) => Number(a) - Number(b));
    for (let i = 0; i < keys.length - MAX_NOTES; i++) delete next[keys[i]];
  }
  try {
    store?.setItem(NOTES_PREFIX + safeOwnerKey(owner), JSON.stringify(next));
  } catch {
    // Ignore storage quota errors
  }
  return next;
}

export function classifyCurvePreset(
  weightsBps: readonly number[] | null | undefined,
): "wide" | "center" | "trendUp" | "trendDown" | "tails" | "custom" {
  if (!Array.isArray(weightsBps) || weightsBps.length !== 5) return "custom";
  const w = weightsBps.map((n) => Math.max(0, Number(n) || 0));
  const sum = w.reduce((a, b) => a + b, 0);
  if (sum <= 0) return "custom";
  const norm = w.map((v) => (v / sum) * 10_000);
  if (norm.every((v) => v >= 1300 && v <= 2700)) return "wide";
  if (norm[3] + norm[4] >= 6500) return "trendUp";
  if (norm[0] + norm[1] >= 6500) return "trendDown";
  if (norm[0] + norm[4] >= 5800 && norm[2] <= 2000) return "tails";
  if (norm[2] >= 3800 && norm[1] + norm[2] + norm[3] >= 7500) return "center";
  return "custom";
}

export function classifyJournalVolRegime(
  innerBps?: number | null,
  outerBps?: number | null,
): "calm" | "standard" | "elevated" | "high" {
  const inner = Number(innerBps);
  const outer = Number(outerBps);
  if (!Number.isFinite(inner) || inner <= 0) {
    if (Number.isFinite(outer) && outer > 0) {
      if (outer <= 18) return "calm";
      if (outer <= 24) return "standard";
      if (outer <= 36) return "elevated";
      return "high";
    }
    return "standard";
  }
  if (inner <= 4) return "calm";
  if (inner <= 6) return "standard";
  if (inner <= 10) return "elevated";
  return "high";
}

export function computeTradingJournal({
  rounds = [],
  epochSec = null,
  sessions = [],
}: {
  rounds?: readonly JournalRoundInput[];
  epochSec?: number | null;
  sessions?: readonly JournalSessionInput[];
}): JournalAnalytics {
  const asc = [...(Array.isArray(rounds) ? rounds : [])].sort(
    (a, b) => Number(a.roundSlot ?? 0) - Number(b.roundSlot ?? 0),
  );

  let totalCommitted = 0;
  let totalReturned = 0;
  let totalSat = 0;
  let totalBtc = 0;
  let hitRounds = 0;
  let exactStakeTotal = 0;
  let grossWinSol = 0;
  let grossLossSol = 0;
  let cumNetSol = 0;
  let peakCumNetSol = 0;
  let maxDrawdownSol = 0;
  let currentStreak = 0;
  let bestWinStreak = 0;

  const hourly = Array.from({ length: 24 }, (_, hour) => ({
    hour,
    rounds: 0,
    hits: 0,
    committedSol: 0,
    netSol: 0,
    sat: 0,
  }));
  const dailyMap = new Map<
    string,
    {
      date: string;
      rounds: number;
      hits: number;
      committedSol: number;
      netSol: number;
      sat: number;
    }
  >();
  const presetMap = new Map<
    string,
    {
      key: string;
      rounds: number;
      hits: number;
      committedSol: number;
      returnedSol: number;
      netSol: number;
      sat: number;
    }
  >();
  const regimeMap = new Map<
    string,
    {
      key: string;
      rounds: number;
      hits: number;
      committedSol: number;
      returnedSol: number;
      netSol: number;
      sat: number;
    }
  >();

  const rangeAllocSum = [0, 0, 0, 0, 0];
  let rangeAllocCount = 0;
  const rangeActualHits = [0, 0, 0, 0, 0];
  let rangeActualCount = 0;

  const rangeMap: typeof presetMap = new Map();
  const ensureBucket = (map: typeof presetMap, key: string) => {
    let b = map.get(key);
    if (!b) {
      b = {
        key,
        rounds: 0,
        hits: 0,
        committedSol: 0,
        returnedSol: 0,
        netSol: 0,
        sat: 0,
      };
      map.set(key, b);
    }
    return b;
  };

  const epochNum =
    epochSec != null && Number.isFinite(Number(epochSec))
      ? Number(epochSec)
      : null;

  for (const r of asc) {
    const slotNum = Number(r.roundSlot);
    const comm = Math.max(0, Number(r.committedSol) || 0);
    const ret = Math.max(0, Number(r.returnedSol) || 0);
    const exactStake = Math.max(0, Number(r.exactStakeSol) || 0);
    const sat = Math.max(0, Number(r.satAwarded) || 0);
    const btc = Math.max(0, Number(r.btcAwarded) || 0);
    const netSol = ret - comm;
    const isHit = comm > 0 && (exactStake > 0 || sat > 0);

    totalCommitted += comm;
    totalReturned += ret;
    totalSat += sat;
    totalBtc += btc;
    exactStakeTotal += exactStake;
    if (isHit) {
      hitRounds += 1;
      currentStreak += 1;
      if (currentStreak > bestWinStreak) bestWinStreak = currentStreak;
    } else {
      currentStreak = 0;
    }

    if (netSol > 0) grossWinSol += netSol;
    else if (netSol < 0) grossLossSol += -netSol;

    cumNetSol += netSol;
    if (cumNetSol > peakCumNetSol) peakCumNetSol = cumNetSol;
    const dd = peakCumNetSol - cumNetSol;
    if (dd > maxDrawdownSol) maxDrawdownSol = dd;

    const rawStart =
      r.startSec != null && Number.isFinite(Number(r.startSec))
        ? Number(r.startSec)
        : 0;
    const startSec =
      rawStart > 1_600_000_000
        ? rawStart
        : epochNum !== null && Number.isFinite(slotNum)
          ? epochNum + slotNum * 600
          : null;
    if (startSec !== null && startSec > 1_600_000_000) {
      const d = new Date(startSec * 1000);
      const hr = d.getHours();
      hourly[hr].rounds += 1;
      if (isHit) hourly[hr].hits += 1;
      hourly[hr].committedSol += comm;
      hourly[hr].netSol += netSol;
      hourly[hr].sat += sat;

      const dayKey = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
      const dayEntry = dailyMap.get(dayKey) ?? {
        date: dayKey,
        rounds: 0,
        hits: 0,
        committedSol: 0,
        netSol: 0,
        sat: 0,
      };
      dayEntry.rounds += 1;
      if (isHit) dayEntry.hits += 1;
      dayEntry.committedSol += comm;
      dayEntry.netSol += netSol;
      dayEntry.sat += sat;
      dailyMap.set(dayKey, dayEntry);
    }

    const preset = classifyCurvePreset(r.curveWeightsBps);
    const regime = classifyJournalVolRegime(r.innerBps, r.outerBps);
    const add = (bucket: ReturnType<typeof ensureBucket>) => {
      bucket.rounds++;
      if (isHit) bucket.hits++;
      bucket.committedSol += comm;
      bucket.returnedSol += ret;
      bucket.netSol += netSol;
      bucket.sat += sat;
    };
    add(ensureBucket(presetMap, preset));
    add(ensureBucket(regimeMap, regime));
    if (Array.isArray(r.curveWeightsBps) && r.curveWeightsBps.length === 5) {
      for (let i = 0; i < 5; i++) {
        rangeAllocSum[i] += Number(r.curveWeightsBps[i] || 0) / 100;
      }
      rangeAllocCount += 1;
    }
    const winRange = r.winningRange;
    if (
      typeof winRange === "number" &&
      Number.isInteger(winRange) &&
      winRange >= 0 &&
      winRange < 5
    ) {
      add(ensureBucket(rangeMap, "ABCDE"[winRange]));
      rangeActualHits[winRange] += 1;
      rangeActualCount += 1;
    }
  }

  const roundsCount = asc.length;
  const netSolTotal = totalReturned - totalCommitted;
  const retentionPct =
    totalCommitted > 0 ? (totalReturned / totalCommitted) * 100 : null;
  const hitRatePct = roundsCount > 0 ? (hitRounds / roundsCount) * 100 : null;
  const exactCapitalHitPct =
    totalCommitted > 0 ? (exactStakeTotal / totalCommitted) * 100 : null;
  const profitFactor =
    grossLossSol > 1e-9
      ? grossWinSol > 0
        ? grossWinSol / grossLossSol
        : 0
      : grossWinSol > 0
        ? Infinity
        : null;
  const avgNetSol = roundsCount > 0 ? netSolTotal / roundsCount : 0;
  const satPer01Sol =
    netSolTotal < -1e-9 ? totalSat / (-netSolTotal / 0.01) : null;

  const finalizeBuckets = (map: typeof presetMap): JournalBucketStats[] =>
    [...map.values()]
      .map((b) => ({
        ...b,
        hitPct: b.rounds > 0 ? (b.hits / b.rounds) * 100 : 0,
        retentionPct:
          b.committedSol > 0 ? (b.returnedSol / b.committedSol) * 100 : 0,
      }))
      .sort((a, b) => b.rounds - a.rounds);

  const rangeMatrix = RANGE_LETTERS.map((letter, idx) => {
    const allocPct =
      rangeAllocCount > 0 ? rangeAllocSum[idx] / rangeAllocCount : 0;
    const actualHitPct =
      rangeActualCount > 0
        ? (rangeActualHits[idx] / rangeActualCount) * 100
        : 0;
    return {
      range: idx,
      letter,
      allocPct: Math.round(allocPct * 10) / 10,
      actualHitPct: Math.round(actualHitPct * 10) / 10,
      edgePct: Math.round((actualHitPct - allocPct) * 10) / 10,
      hits: rangeActualHits[idx],
    };
  });

  const daily = [...dailyMap.values()]
    .map((d) => ({
      ...d,
      hitPct: d.rounds > 0 ? (d.hits / d.rounds) * 100 : 0,
    }))
    .sort((a, b) => a.date.localeCompare(b.date))
    .slice(-28);

  const hourlyOut = hourly.map((h) => ({
    ...h,
    hitPct: h.rounds > 0 ? (h.hits / h.rounds) * 100 : 0,
  }));

  const sessionRows = (Array.isArray(sessions) ? sessions : [])
    .map((s) => {
      const committedSol = Math.max(0, Number(s.committedSol) || 0);
      const returnedSol = Math.max(0, Number(s.returnedSol) || 0);
      return {
        id: String(s.id ?? ""),
        name: String(s.name || s.id || "").slice(0, 32),
        status: String(s.status || "active").toUpperCase(),
        completedRounds: Number(s.roundsPlayed || 0),
        totalRounds: Number(s.roundsCount || 0),
        committedSol,
        returnedSol,
        netSol: returnedSol - committedSol,
        preset: classifyCurvePreset(s.curveWeightsBps),
      };
    })
    .filter((s) => s.id)
    .slice(0, 12);

  return {
    roundsCount,
    totalCommitted,
    totalReturned,
    netSolTotal,
    totalSat,
    totalBtc,
    retentionPct,
    hitRatePct,
    exactCapitalHitPct,
    profitFactor,
    maxDrawdownSol,
    avgNetSol,
    satPer01Sol,
    currentStreak,
    bestWinStreak,
    hourly: hourlyOut,
    daily,
    byPreset: finalizeBuckets(presetMap),
    byRegime: finalizeBuckets(regimeMap),
    byRange: finalizeBuckets(rangeMap).sort((a, b) =>
      a.key.localeCompare(b.key),
    ),
    rangeMatrix,
    hasActualOutcomes: rangeActualCount > 0,
    sessions: sessionRows,
  };
}

export function journalMetadata(
  protocolRounds: readonly LeaderboardRound[],
  archived: PortfolioResponse["archivedRounds"],
) {
  const m = new Map<number, LeaderboardRound>();
  for (const ar of archived ?? []) {
    const slotKey = ar.roundSlot;
    if (m.has(slotKey)) continue;
    m.set(slotKey, {
      roundSlot: ar.roundSlot,
      start: ar.start,
      settledAt: ar.start > 0 ? ar.start + 600 : 0,
      winningRange: ar.winningRange,
      code:
        ar.winningLetter ??
        (typeof ar.winningRange === "number"
          ? (RANGE_LABELS[ar.winningRange] ?? "C")
          : "—"),
      moveBps: ar.moveBps,
      innerBps: ar.rangeInnerBps ?? 5,
      outerBps: ar.rangeOuterBps ?? 20,
      poolSol: 0,
      minerCount: 0,
      minerSat: 0,
      crowdShares: [],
      phase: ar.phase ?? "normal",
    });
  }
  for (const r of protocolRounds) m.set(r.roundSlot, r);
  return m;
}

export function journalRoundInputs(
  pastRounds: readonly AggregatedPastRound[],
  protoRoundBySlot: ReadonlyMap<number, LeaderboardRound>,
): JournalRoundInput[] {
  return pastRounds.map((r) => {
    const pr = protoRoundBySlot.get(r.roundSlot);
    return {
      roundSlot: r.roundSlot,
      committedSol: Number(r.committedLamports) / 1e9,
      returnedSol: Number(r.solReturnLamports) / 1e9,
      exactStakeSol: Number(r.exactStakeLamports) / 1e9,
      satAwarded: Number(r.satAwardedAtoms) / 1e9,
      btcAwarded: Number(r.btcAcquiredAtoms) / 1e8,
      curveWeightsBps: r.curveWeights,
      startSec: pr?.start ?? (pr?.settledAt ? pr.settledAt - 600 : null),
      winningRange: r.winningRange ?? pr?.winningRange ?? null,
      innerBps: pr?.innerBps ?? null,
      outerBps: pr?.outerBps ?? null,
    };
  });
}

export function journalSessionInputs(
  sessions: readonly SessionRecord[],
): JournalSessionInput[] {
  return sessions.map((s) => {
    const curveBps =
      Array.isArray(s.curve) && s.curve.length === 80
        ? [0, 1, 2, 3, 4].map((bi) => {
            let sum = 0;
            for (let k = bi * 16; k < (bi + 1) * 16; k++) {
              sum += s.curve[k] ?? 0;
            }
            return Math.round(sum * 10_000);
          })
        : null;
    return {
      id: s.id,
      name: s.strategyId || s.id,
      status: s.status,
      roundsPlayed: s.roundsPlayed ?? 0,
      roundsCount: s.roundsCount ?? 0,
      committedSol: s.totalCommittedSol ?? s.depositSol ?? 0,
      returnedSol: s.totalClaimedSol ?? 0,
      curveWeightsBps: curveBps,
    };
  });
}
