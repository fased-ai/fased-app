import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Dialog } from "../../components/shared";
import { ShellFooterVersion } from "../../components/ShellFooterVersion";
import {
  Check,
  Download,
  Pencil,
  Radio,
  RefreshCw,
  Trash2,
  Zap,
} from "../../icons";
import { useUI } from "../../ui-preferences";
import type {
  CandleBar,
  LeaderboardResponse,
  LeaderboardRound,
  SavedStrategy,
  StrategyCondition,
  StrategyPreset,
  StrategyRule,
  StrategySchedule,
  StrategyUTCWindow,
} from "../../wen-mining";
import {
  distributionMicrobarHeights,
  RANGE_LABELS,
  rangeMicrobarColor,
  rebalanceBucketsBps,
} from "../MineAllocationCurve";
import { ShareNetworkIcon } from "./MineShareCardModal";
import { MineStrategyPipeline } from "./MineStrategyPipeline";
import {
  evaluatePipelineIndicators,
  type StrategyPipelineSpec,
} from "./mine-strategy-pipeline";
import { formatBtcHuman, formatSatHuman } from "./mine-format";

const RANGE_TEXT_COLORS = [
  "var(--wt-danger)",
  "var(--mine-range-b-text, var(--wt-range-b))",
  "var(--wt-text-2)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

type StratTab = "builtin" | "saved" | "pipeline";
type SortKey = "default" | "retained" | "eff" | "hit";
type ReplayWindow = "24h" | "7d" | "all";
export function replayWindowRounds(
  rounds: LeaderboardRound[],
  window: ReplayWindow,
  nowSec: number,
) {
  const cutoff =
    window === "all" ? 0 : nowSec - (window === "24h" ? 86400 : 7 * 86400);
  return rounds.filter((r) => {
    const start = r.start || (r.settledAt > 0 ? r.settledAt - 600 : 0);
    if (start <= 0) return window === "all" && !r.settledAt;
    return start >= cutoff && start <= nowSec && !(r.settledAt > nowSec);
  });
}
type LabTab = "curve" | "rules";
type ReplayChartMode = "edge" | "sat" | "net";

export type CurveMorphMode = "center" | "bull" | "bear" | "widen" | "flat";

const REPLAY_SOL_CHIPS = [0.1, 0.2, 0.5, 1] as const;
const ROUNDS_CHIPS = [1, 2, 6, 12, 24] as const;
const CADENCE_CHIPS = [1, 2, 3, 6] as const;
const HOURS_CHIPS = [1, 4, 12, 24, 168] as const;
const DAILY_CAP_CHIPS = [6, 12, 24, 48, 144] as const;
const COOLDOWN_CHIPS = [0, 1, 2, 3] as const;

const UTC_SESSION_PRESETS = [
  { key: "asia", label: "Asia 00–08", startMinute: 0, endMinute: 480 },
  { key: "london", label: "London 08–13", startMinute: 480, endMinute: 780 },
  { key: "ny", label: "NY 13–21", startMinute: 780, endMinute: 1260 },
  { key: "late", label: "Late 21–24", startMinute: 1260, endMinute: 1440 },
] as const;

const RULE_QUICK_PRESETS: readonly {
  label: string;
  when: StrategyCondition[];
  weightsBps: number[];
}[] = [
  {
    label: "+ Calm → Center",
    when: [
      {
        metric: "realizedVolBps",
        lookbackMinutes: 60,
        operator: "lte",
        valueBps: 8,
      },
    ],
    weightsBps: [500, 1500, 6000, 1500, 500],
  },
  {
    label: "+ High Vol → Tails",
    when: [
      {
        metric: "realizedVolBps",
        lookbackMinutes: 60,
        operator: "gte",
        valueBps: 18,
      },
    ],
    weightsBps: [4000, 1000, 0, 1000, 4000],
  },
  {
    label: "+ Uptrend → Bull",
    when: [
      {
        metric: "returnBps",
        lookbackMinutes: 60,
        operator: "gte",
        valueBps: 15,
      },
    ],
    weightsBps: [500, 1000, 1500, 4500, 2500],
  },
  {
    label: "+ Downtrend → Bear",
    when: [
      {
        metric: "returnBps",
        lookbackMinutes: 60,
        operator: "lte",
        valueBps: -15,
      },
    ],
    weightsBps: [2500, 4500, 1500, 1000, 500],
  },
];

const FILTER_QUICK_PRESETS: readonly {
  label: string;
  condition: StrategyCondition;
}[] = [
  {
    label: "Skip Extreme Vol ≤25",
    condition: {
      metric: "realizedVolBps",
      lookbackMinutes: 60,
      operator: "lte",
      valueBps: 25,
    },
  },
  {
    label: "Min Vol ≥6",
    condition: {
      metric: "realizedVolBps",
      lookbackMinutes: 60,
      operator: "gte",
      valueBps: 6,
    },
  },
  {
    label: "Uptrend Only ≥0",
    condition: {
      metric: "returnBps",
      lookbackMinutes: 60,
      operator: "gte",
      valueBps: 0,
    },
  },
];

const RULE_TARGET_CURVES: readonly {
  label: string;
  weightsBps: readonly number[];
}[] = [
  { label: "Center", weightsBps: [500, 1500, 6000, 1500, 500] },
  { label: "Wide", weightsBps: [2000, 2000, 2000, 2000, 2000] },
  { label: "Bull ↑", weightsBps: [500, 1000, 1500, 4500, 2500] },
  { label: "Bear ↓", weightsBps: [2500, 4500, 1500, 1000, 500] },
  { label: "Tails", weightsBps: [4000, 1000, 0, 1000, 4000] },
];

const OVERLAY_COLORS = [
  "var(--wt-ok)",
  "var(--wt-range-e)",
  "var(--wt-range-b)",
  "var(--wt-coral)",
] as const;

const MORPH_TARGETS: Record<
  Exclude<CurveMorphMode, "flat">,
  readonly number[]
> = {
  center: [0, 1500, 7000, 1500, 0],
  bull: [0, 500, 3000, 4500, 2000],
  bear: [2000, 4500, 3000, 500, 0],
  widen: [3000, 1500, 1000, 1500, 3000],
};

const CURATED_TEMPLATES: readonly {
  id: string;
  name: string;
  weights: readonly number[];
  desc: string;
  badge: string;
}[] = [
  {
    id: "center",
    name: "Center Shield",
    weights: [0, 2000, 6000, 2000, 0],
    badge: "Low Vol",
    desc: "Max SOL retention in calm BTC",
  },
  {
    id: "wide",
    name: "Balanced Wide",
    weights: [2000, 2000, 2000, 2000, 2000],
    badge: "All-Weather",
    desc: "Even 20% across all 5 ranges",
  },
  {
    id: "trend_up",
    name: "Bull Tilt",
    weights: [0, 1000, 3500, 4000, 1500],
    badge: "Uptrend",
    desc: "Captures upward moves + center",
  },
  {
    id: "trend_down",
    name: "Bear Tilt",
    weights: [1500, 4000, 3500, 1000, 0],
    badge: "Downtrend",
    desc: "Captures pullbacks + center",
  },
  {
    id: "tails",
    name: "Breakout Tails",
    weights: [3500, 1500, 0, 1500, 3500],
    badge: "High Vol",
    desc: "Targets big ±0.20%+ swings",
  },
];

export interface StrategySimOutcome {
  slot: string;
  win: number | null;
  kind: "exact" | "near" | "miss" | "void";
  retPct: number;
  netSol: number;
  satRound?: number;
}

export interface StrategySimulationResult {
  rounds: number;
  skippedRounds?: number;
  exactHitPct: number;
  avgCreditPct: number;
  retainedPct: number;
  satPer001Sol?: number | null;
  netSolLamports: string;
  estSatAtoms: string;
  estBtcAtoms: string;
  totalCommitted: number;
  outcomes: StrategySimOutcome[];
  cumSeries: Array<{ slot: string; cumNetSol: number; cumSat?: number }>;
}

export interface StrategyBacktestConfig {
  utcWindows?: readonly StrategyUTCWindow[];
  conditions?: readonly StrategyCondition[];
  rules?: readonly StrategyRule[];
  cadence?: number;
  cooldownRounds?: number;
  maxRoundsPerUtcDay?: number;
}

interface StratItem {
  id: string;
  shortTag: string;
  name: string;
  subtitle: string;
  buckets: number[];
  isSaved: boolean;
  isAutoFit?: boolean;
  createdAt?: number;
  utcWindows: StrategyUTCWindow[];
  conditions: StrategyCondition[];
  rules: StrategyRule[];
  schedule: StrategySchedule;
  perRoundSol?: number;
}

function fmtUtcMin(min: number): string {
  const h = Math.floor(Math.max(0, Math.min(1440, min)) / 60);
  const m = Math.max(0, Math.min(1440, min)) % 60;
  return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}`;
}

function formatUtcWindowsSummary(
  windows: readonly StrategyUTCWindow[],
): string {
  if (!windows.length) return "All 24h";
  return windows
    .map((w) => {
      const matched = UTC_SESSION_PRESETS.find(
        (p) => p.startMinute === w.startMinute && p.endMinute === w.endMinute,
      );
      return matched
        ? matched.label
        : `${fmtUtcMin(w.startMinute)}–${fmtUtcMin(w.endMinute)}`;
    })
    .join(", ");
}

function formatConditionShort(c: StrategyCondition): string {
  const metric = c.metric === "realizedVolBps" ? "Vol" : "Ret";
  const lb =
    c.lookbackMinutes >= 60
      ? `${c.lookbackMinutes / 60}h`
      : `${c.lookbackMinutes}m`;
  const op = c.operator === "lte" ? "≤" : "≥";
  return `${metric}(${lb}) ${op} ${c.valueBps}bps`;
}

function sameCondition(a: StrategyCondition, b: StrategyCondition): boolean {
  return (
    a.metric === b.metric &&
    a.lookbackMinutes === b.lookbackMinutes &&
    a.operator === b.operator &&
    Number(a.valueBps) === Number(b.valueBps)
  );
}

function stableShortTag(id: string, weightsBps: readonly number[]): string {
  const seed = `${id}:${weightsBps.join(",")}`;
  let h = 0x811c9dc5;
  for (let i = 0; i < seed.length; i++) {
    h ^= seed.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return (h >>> 0).toString(16).padStart(8, "0").slice(0, 8);
}

/** Smoothly morphs a 5-bucket allocation curve toward a target shape, summing strictly to 10,000 bps. */
export function morphCurveWeights(
  current: readonly number[],
  mode: CurveMorphMode,
): number[] {
  if (mode === "flat") return [2000, 2000, 2000, 2000, 2000];
  const target = MORPH_TARGETS[mode];
  const blended = [0, 1, 2, 3, 4].map((i) =>
    Math.max(
      0,
      Math.round(((current[i] ?? 2000) * 0.6 + target[i] * 0.4) / 100) * 100,
    ),
  );
  const diff = 10000 - blended.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    let maxI = 0;
    for (let i = 1; i < 5; i++) {
      if (blended[i] > blended[maxI]) maxI = i;
    }
    blended[maxI] = Math.max(0, blended[maxI] + diff);
  }
  return blended;
}

export function buildWenStrategyExportJson(
  item: {
    name: string;
    subtitle?: string;
    buckets: readonly number[];
    utcWindows?: readonly StrategyUTCWindow[];
    conditions?: readonly StrategyCondition[];
    rules?: readonly StrategyRule[];
    schedule?: StrategySchedule;
  },
  perRoundSol: number,
  nowMs = Date.now(),
): string {
  const hours = Math.max(1, Math.round(item.schedule?.hours ?? 4));
  const rounds = Math.max(1, Math.round(item.schedule?.rounds ?? 8));
  const cadence = Math.max(1, Math.round(item.schedule?.cadence ?? 1));
  const maxDay = Math.max(
    1,
    Math.round(item.schedule?.maxRoundsPerUtcDay ?? 24),
  );
  const cooldown = Math.max(0, Math.round(item.schedule?.cooldownRounds ?? 0));
  const safePerRound = Math.max(0.01, Number(perRoundSol) || 0.05);
  const perRoundLamports = String(Math.round(safePerRound * 1e9));
  const startsAt = new Date(nowMs).toISOString();
  const expiresAt = new Date(nowMs + hours * 3_600_000).toISOString();
  const conds = (item.conditions ?? []).map((c) => ({
    metric: c.metric,
    lookbackMinutes: c.lookbackMinutes,
    operator: c.operator,
    valueBps: String(c.valueBps),
  }));
  const rules = (item.rules ?? []).map((r) => ({
    when: (r.when ?? []).map((c) => ({
      metric: c.metric,
      lookbackMinutes: c.lookbackMinutes,
      operator: c.operator,
      valueBps: String(c.valueBps),
    })),
    preset: r.preset ?? "custom",
    weightsBps: [...r.weightsBps],
  }));
  return JSON.stringify(
    {
      schema: "wen-strategy/1",
      name: item.name,
      description: item.subtitle ?? summarizeStrategyWeights(item.buckets),
      research: {
        thesis: item.subtitle ?? summarizeStrategyWeights(item.buckets),
        horizonMinutes: hours * 60,
        conditions: conds,
        outlook: null,
      },
      allocation: {
        preset: "custom",
        weightsBps: [...item.buckets],
        mode: rules.length > 0 ? "conditional" : "fixed",
        rules,
        amountSol: safePerRound,
      },
      schedule: {
        startsAt,
        expiresAt,
        everyNthRound: cadence,
        anchorRound: "0",
        utcWindows: [...(item.utcWindows ?? [])],
        selectedRoundIds: [],
        skipRoundIds: [],
        maxRoundsTotal: rounds,
        maxRoundsPerUtcDay: maxDay,
        cooldownRounds: cooldown,
        randomSelection: null,
        perRoundSol: safePerRound,
      },
      limits: {
        perRoundLamports,
      },
    },
    null,
    2,
  );
}

export function summarizeStrategyWeights(
  weightsBps: readonly number[],
): string {
  if (
    weightsBps.length === 5 &&
    weightsBps.every((w) => Math.round(w) === 2000)
  ) {
    return "Even · 20% each";
  }
  return weightsBps
    .map((w, i) => ({
      letter: RANGE_LABELS[i] ?? "C",
      pct: Math.round(w / 100),
    }))
    .filter((x) => x.pct > 0)
    .sort((a, b) => b.pct - a.pct)
    .slice(0, 3)
    .map((x) => `${x.letter} ${x.pct}%`)
    .join(" · ");
}

/**
 * Parses a WEN `?curve=a,b,c,d,e` URL or 5 comma-separated weights into 10,000-bps weights.
 */
export interface ParsedStrategyImportPayload {
  name?: string;
  bucketsBps?: number[];
  perRoundSol?: number;
  allocation?: {
    weightsBps?: number[];
    rules?: StrategyRule[];
    amountSol?: number;
  };
  utcWindows?: StrategyUTCWindow[];
  conditions?: StrategyCondition[];
  rules?: StrategyRule[];
  research?: { conditions?: StrategyCondition[] };
  schedule?: StrategySchedule & {
    utcWindows?: StrategyUTCWindow[];
    everyNthRound?: number;
  };
  limits?: {
    perRoundLamports?: string;
  };
}

export function normalizeStrategyImportObject(
  parsedObj: ParsedStrategyImportPayload | null,
): {
  utcWindows?: StrategyUTCWindow[];
  conditions?: StrategyCondition[];
  rules?: StrategyRule[];
  schedule?: StrategySchedule;
} {
  const normalizeCond = (c: StrategyCondition): StrategyCondition => ({
    metric: c.metric,
    lookbackMinutes: Number(c.lookbackMinutes) || 60,
    operator: c.operator,
    valueBps: Number(c.valueBps),
  });
  const utcWindows = parsedObj?.utcWindows ?? parsedObj?.schedule?.utcWindows;
  const rawConds = parsedObj?.conditions ?? parsedObj?.research?.conditions;
  const conditions = Array.isArray(rawConds)
    ? rawConds.map(normalizeCond).filter((c) => Number.isFinite(c.valueBps))
    : undefined;
  const rawRules = parsedObj?.rules ?? parsedObj?.allocation?.rules;
  const rules = Array.isArray(rawRules)
    ? rawRules.map((rule) => ({
        ...rule,
        when: Array.isArray(rule.when)
          ? rule.when
              .map(normalizeCond)
              .filter((c) => Number.isFinite(c.valueBps))
          : [],
      }))
    : undefined;
  const lamportsRaw = parsedObj?.limits?.perRoundLamports;
  const lamportsSol =
    typeof lamportsRaw === "string" && /^[1-9][0-9]*$/.test(lamportsRaw)
      ? Number(lamportsRaw) / 1e9
      : undefined;
  const mergedSol =
    parsedObj?.perRoundSol ??
    parsedObj?.schedule?.perRoundSol ??
    parsedObj?.allocation?.amountSol ??
    lamportsSol;
  const rawSched = parsedObj?.schedule;
  const schedule: StrategySchedule | undefined = rawSched
    ? {
        ...rawSched,
        ...(typeof rawSched.everyNthRound === "number" &&
        rawSched.everyNthRound >= 1
          ? { cadence: rawSched.everyNthRound }
          : {}),
        ...(typeof mergedSol === "number" && mergedSol >= 0.01
          ? { perRoundSol: mergedSol }
          : {}),
      }
    : typeof mergedSol === "number" && mergedSol >= 0.01
      ? { perRoundSol: mergedSol }
      : undefined;
  return {
    utcWindows,
    conditions,
    rules,
    schedule,
  };
}

export function parseCurveUrlOrCsv(input: string): number[] | null {
  const s = input.trim();
  if (!s) return null;
  let raw = s;
  const qIdx = s.indexOf("curve=");
  if (qIdx >= 0) {
    raw = s.slice(qIdx + 6).split(/[&#\s]/)[0] ?? "";
  } else if (!/^[\d.,\s]+$/.test(s)) {
    return null;
  }
  const tokens = raw
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean);
  if (
    tokens.length !== 5 ||
    tokens.some((t) => !/^(?:\d+(?:\.\d+)?)$/.test(t))
  ) {
    return null;
  }
  const nums = tokens.map(Number);
  const sum = nums.reduce((a, b) => a + b, 0);
  if (!Number.isFinite(sum) || sum <= 0) return null;
  const bps = nums.map((n) => Math.round((n / sum) * 10000));
  const diff = 10000 - bps.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    let maxI = 0;
    for (let i = 1; i < 5; i++) {
      if (bps[i] > bps[maxI]) maxI = i;
    }
    bps[maxI] = Math.max(0, bps[maxI] + diff);
  }
  return bps.reduce((a, b) => a + b, 0) === 10000 ? bps : null;
}

function normalizeCountsToBps(
  counts: readonly number[],
  minNonZeroBps = 500,
): number[] | null {
  const filtered = [0, 1, 2, 3, 4].map((i) => Math.max(0, counts[i] ?? 0));
  const total = filtered.reduce((a, b) => a + b, 0);
  if (total <= 0) return null;
  const thresholdFiltered = filtered.map((c) => (c / total >= 0.05 ? c : 0));
  const fTotal = thresholdFiltered.reduce((a, b) => a + b, 0);
  if (fTotal <= 0) return null;
  const bps = thresholdFiltered.map((c) =>
    c > 0 ? Math.max(minNonZeroBps, Math.round((c / fTotal) * 10000)) : 0,
  );
  const diff = 10000 - bps.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    let maxI = 0;
    for (let i = 1; i < 5; i++) {
      if (bps[i] > bps[maxI]) maxI = i;
    }
    bps[maxI] = Math.max(minNonZeroBps, bps[maxI] + diff);
  }
  return bps.reduce((a, b) => a + b, 0) === 10000 ? bps : null;
}

/**
 * Builds WEN's empirical "Auto-Fit" from settled rounds, dropping <5% tail bins
 * so 0.2 SOL/round always clears the 0.01 SOL/range minimum floor.
 */
export function buildHitCurveWeights(
  rounds: readonly LeaderboardRound[],
): number[] | null {
  const counts = [0, 0, 0, 0, 0];
  let total = 0;
  for (const r of rounds) {
    const idx = r.winningRange;
    if (
      typeof idx === "number" &&
      Number.isInteger(idx) &&
      idx >= 0 &&
      idx < 5
    ) {
      counts[idx] += 1;
      total += 1;
    }
  }
  if (total < 3) return null;
  return normalizeCountsToBps(counts, 500);
}

/**
 * Capital-weighted A–E allocation mirrored from top 10 ROI miners on the
 * leaderboard (`rangeStakeSol` preferred, fallback to `rounds` & `favoriteRange`).
 */
export function buildTop10RoiWeights(
  leaderboard: LeaderboardResponse | null | undefined,
): number[] | null {
  if (!leaderboard) return null;
  const winners =
    leaderboard.windows?.all?.winners ??
    leaderboard.winners ??
    leaderboard.miners ??
    [];
  const top10 = winners.slice(0, 10);
  if (top10.length === 0) return null;
  const recentRounds = leaderboard.rounds ?? [];
  const bins = [0, 0, 0, 0, 0];
  for (const m of top10) {
    if (
      Array.isArray(m.rangeStakeSol) &&
      m.rangeStakeSol.length === 5 &&
      m.rangeStakeSol.some((v) => v > 0)
    ) {
      for (let i = 0; i < 5; i++) {
        bins[i] += Math.max(0, Number(m.rangeStakeSol[i]) || 0);
      }
      continue;
    }
    const addr = m.address.toLowerCase();
    let matched = false;
    if (addr) {
      for (const r of recentRounds) {
        const winR = r.winningRange;
        if (
          typeof winR !== "number" ||
          !Number.isInteger(winR) ||
          winR < 0 ||
          winR >= 5
        ) {
          continue;
        }
        const hit = r.miners?.find((mw) => mw.address.toLowerCase() === addr);
        if (hit) {
          bins[winR] += Math.max(0.01, hit.committedSol || 0);
          matched = true;
        }
      }
    }
    if (
      !matched &&
      typeof m.favoriteRange === "number" &&
      m.favoriteRange >= 0 &&
      m.favoriteRange < 5
    ) {
      bins[m.favoriteRange] += Math.max(0.01, m.committedSol || 0);
    }
  }
  return normalizeCountsToBps(bins, 500);
}

function trailingStatsFromPrior(
  priorRounds: readonly LeaderboardRound[],
  lookbackMinutes: number,
): { returnBps: number; realizedVolBps: number } {
  const n = Math.max(1, Math.round(lookbackMinutes / 10));
  const slice = priorRounds.slice(-n);
  if (!slice.length) return { returnBps: 0, realizedVolBps: 0 };
  let volSum = 0;
  let validVol = 0;
  let signedSum = 0;
  for (const r of slice) {
    const mv = Number(r.moveBps);
    if (Number.isFinite(mv)) {
      volSum += Math.abs(mv);
      signedSum += mv;
      validVol += 1;
    }
  }
  const firstOpen = Number(slice[0]?.openPriceUsd ?? 0);
  const lastClose = Number(slice[slice.length - 1]?.closePriceUsd ?? 0);
  const returnBps =
    firstOpen > 0 && lastClose > 0
      ? Math.round(((lastClose - firstOpen) / firstOpen) * 10_000)
      : Math.round(signedSum);
  return {
    returnBps,
    realizedVolBps: validVol > 0 ? Math.round(volSum / validVol) : 0,
  };
}

function matchesConditions(
  priorRounds: readonly LeaderboardRound[],
  conditions: readonly StrategyCondition[],
): boolean {
  for (const cond of conditions) {
    const stats = trailingStatsFromPrior(priorRounds, cond.lookbackMinutes);
    const val =
      cond.metric === "realizedVolBps" ? stats.realizedVolBps : stats.returnBps;
    const threshold = Number(cond.valueBps);
    if (!Number.isFinite(threshold)) continue;
    if (cond.operator === "gte" ? !(val >= threshold) : !(val <= threshold)) {
      return false;
    }
  }
  return true;
}

/**
 * Exact on-chain WEN near-miss scoring simulation across settled rounds
 * with zero-lookahead UTC window, entry condition, and conditional rule evaluation.
 */
export function simulateStrategyOnRounds(
  weightsBps: readonly number[],
  perRoundSol: number,
  rounds: readonly LeaderboardRound[],
  config?: StrategyBacktestConfig,
): StrategySimulationResult {
  const perRoundLamports = BigInt(
    Math.max(10_000_000, Math.round(perRoundSol * 1e9)),
  );
  const utcWindows = config?.utcWindows ?? [];
  const entryConditions = config?.conditions ?? [];
  const rules = config?.rules ?? [];
  const cadence = Math.max(1, Math.round(config?.cadence ?? 1));
  const cooldownRounds = Math.max(0, Math.round(config?.cooldownRounds ?? 0));
  const maxDay = Math.max(0, Math.round(config?.maxRoundsPerUtcDay ?? 0));
  const dayCounts = new Map<string, number>();
  let cooldownLeft = 0;

  // Process chronologically so prior slice has zero lookahead.
  const chronoRounds = [...rounds].sort((a, b) => a.roundSlot - b.roundSlot);
  let totalCommitted = 0;
  let nonVoidCommitted = 0;
  let totalReturned = 0;
  let exactStakeSum = 0;
  let creditSum = 0;
  let nonVoidCount = 0;
  let skippedRounds = 0;
  let estSatAtoms = 0n;
  let estBtcAtoms = 0n;
  const chronoOutcomes: StrategySimOutcome[] = [];
  let runningNet = 0;
  let runningSat = 0;
  const cumSeries: Array<{ slot: string; cumNetSol: number; cumSat: number }> =
    [];

  for (let i = 0; i < chronoRounds.length; i++) {
    const r = chronoRounds[i];
    const prior = chronoRounds.slice(0, i);
    const tsSec = r.start ?? (r.settledAt > 0 ? r.settledAt - 600 : 0);

    if (cadence > 1 && i % cadence !== 0) {
      skippedRounds += 1;
      continue;
    }

    if (cooldownLeft > 0) {
      cooldownLeft -= 1;
      skippedRounds += 1;
      continue;
    }

    if (utcWindows.length > 0) {
      if (tsSec > 0) {
        const dt = new Date(tsSec * 1000);
        const minOfDay = dt.getUTCHours() * 60 + dt.getUTCMinutes();
        if (
          !utcWindows.some(
            (w) => minOfDay >= w.startMinute && minOfDay < w.endMinute,
          )
        ) {
          skippedRounds += 1;
          continue;
        }
      }
    }

    let dayKey = "";
    if (maxDay > 0 && tsSec > 0) {
      dayKey = new Date(tsSec * 1000).toISOString().slice(0, 10);
      if ((dayCounts.get(dayKey) ?? 0) >= maxDay) {
        skippedRounds += 1;
        continue;
      }
    }

    if (
      entryConditions.length > 0 &&
      !matchesConditions(prior, entryConditions)
    ) {
      skippedRounds += 1;
      continue;
    }

    const matchedRule = rules.find(
      (rule) =>
        Array.isArray(rule.when) &&
        rule.when.length > 0 &&
        matchesConditions(prior, rule.when),
    );
    const activeBps = matchedRule ? matchedRule.weightsBps : weightsBps;
    const weights = [0, 1, 2, 3, 4].map((k) =>
      Math.max(0, Number(activeBps[k] ?? 0) / 10000),
    );

    const openP2 =
      typeof r.openPriceUsd === "number" && r.openPriceUsd > 0
        ? BigInt(Math.round(r.openPriceUsd * 100))
        : 0n;
    const closeP2 =
      typeof r.closePriceUsd === "number" && r.closePriceUsd > 0
        ? BigInt(Math.round(r.closePriceUsd * 100))
        : 0n;
    const inner = Math.max(4, Number(r.innerBps || 5));
    const outer = Math.max(inner * 2, Number(r.outerBps || 20));
    const hasWinningRange =
      typeof r.winningRange === "number" &&
      Number.isInteger(r.winningRange) &&
      r.winningRange >= 0 &&
      r.winningRange < 5;
    const isVoid =
      r.phase === "void" ||
      (!hasWinningRange && (openP2 === 0n || closeP2 === 0n));

    if (isVoid) {
      chronoOutcomes.push({
        slot: String(r.roundSlot),
        win: null,
        kind: "void",
        retPct: 100,
        netSol: 0,
        satRound: 0,
      });
      cumSeries.push({
        slot: String(r.roundSlot),
        cumNetSol: runningNet,
        cumSat: runningSat,
      });
      continue;
    }

    nonVoidCount += 1;
    let win: number;
    let moveBpsExact: number;
    if (openP2 > 0n && closeP2 > 0n) {
      const lhs = (closeP2 - openP2) * 10_000n;
      const innerT = BigInt(inner) * openP2;
      const outerT = BigInt(outer) * openP2;
      win =
        lhs < -outerT
          ? 0
          : lhs < -innerT
            ? 1
            : lhs < innerT
              ? 2
              : lhs < outerT
                ? 3
                : 4;
      moveBpsExact = Number(lhs) / Number(openP2);
    } else {
      win = r.winningRange!;
      moveBpsExact = Number(r.moveBps ?? 0);
    }

    const bounds = [-outer, -inner, inner, outer];
    let roundRet = 0;
    let roundCredit = 0;

    for (let sel = 0; sel < 5; sel++) {
      const w = weights[sel];
      if (w <= 0) continue;
      const dist = Math.abs(sel - win);
      if (dist === 0) {
        roundRet += w * 0.995;
        roundCredit += w * 1.0;
      } else if (dist === 1) {
        const edge = sel < win ? bounds[sel] : bounds[sel - 1];
        const width = Math.max(1, Math.min(2 * inner, outer - inner));
        const prox = Math.max(
          0,
          Math.min(1, 1 - Math.abs(moveBpsExact - edge) / width),
        );
        roundRet += w * (0.9 + 0.05 * prox);
        roundCredit += w * prox;
      } else {
        roundRet += w * 0.9;
      }
    }

    const exactWeight = weights[win];
    const adjWeight =
      (win > 0 ? weights[win - 1] : 0) + (win < 4 ? weights[win + 1] : 0);
    const kind: "exact" | "near" | "miss" =
      exactWeight >= 0.2
        ? "exact"
        : exactWeight > 0 || adjWeight >= 0.2
          ? "near"
          : "miss";

    exactStakeSum += perRoundSol * exactWeight;
    totalCommitted += perRoundSol;
    nonVoidCommitted += perRoundSol;
    totalReturned += perRoundSol * roundRet;
    creditSum += roundCredit;

    let satRound = 0;
    const myWeight =
      perRoundLamports * BigInt(Math.round(roundCredit * 1_000_000));
    let poolWeight =
      typeof r.totalCreditWeight === "string" &&
      /^[0-9]+$/.test(r.totalCreditWeight)
        ? BigInt(r.totalCreditWeight)
        : 0n;
    if (poolWeight === 0n && r.poolSol > 0) {
      const estPoolCredSol =
        typeof r.exactWinStakeSol === "number" && r.exactWinStakeSol > 0
          ? r.exactWinStakeSol
          : r.poolSol * 0.25;
      poolWeight =
        BigInt(Math.max(1, Math.round(estPoolCredSol * 1e9))) * 1_000_000n;
    }
    const denomWeight = poolWeight + myWeight;
    if (myWeight > 0n && denomWeight > 0n) {
      const mSat = BigInt(Math.max(0, Math.round((r.minerSat ?? 0) * 1e9)));
      const mBtc = BigInt(
        Math.max(0, Math.round((r.minerBtcTotal ?? 0) * 1e8)),
      );
      if (mSat > 0n) {
        const deltaSat = (mSat * myWeight) / denomWeight;
        estSatAtoms += deltaSat;
        satRound = Number(deltaSat) / 1e9;
      }
      if (mBtc > 0n) estBtcAtoms += (mBtc * myWeight) / denomWeight;
    }

    const netSol = perRoundSol * (roundRet - 1);
    runningNet += netSol;
    runningSat += satRound;
    if (dayKey) {
      dayCounts.set(dayKey, (dayCounts.get(dayKey) ?? 0) + 1);
    }
    if (cooldownRounds > 0) {
      cooldownLeft = cooldownRounds;
    }
    chronoOutcomes.push({
      slot: String(r.roundSlot),
      win,
      kind,
      retPct: roundRet * 100,
      netSol,
      satRound,
    });
    cumSeries.push({
      slot: String(r.roundSlot),
      cumNetSol: runningNet,
      cumSat: runningSat,
    });
  }

  const netSpendSol = Math.max(0, totalCommitted - totalReturned);
  const satNum = Number(estSatAtoms) / 1e9;
  const satPer001Sol =
    satNum > 0 && netSpendSol > 1e-6 ? satNum / (netSpendSol / 0.01) : null;

  return {
    rounds: chronoOutcomes.length,
    skippedRounds,
    exactHitPct:
      nonVoidCommitted > 0 ? (exactStakeSum / nonVoidCommitted) * 100 : 0,
    avgCreditPct: nonVoidCount > 0 ? (creditSum / nonVoidCount) * 100 : 0,
    retainedPct:
      totalCommitted > 0 ? (totalReturned / totalCommitted) * 100 : 0,
    satPer001Sol,
    netSolLamports: String(Math.round((totalReturned - totalCommitted) * 1e9)),
    estSatAtoms: estSatAtoms.toString(),
    estBtcAtoms: estBtcAtoms.toString(),
    totalCommitted,
    outcomes: chronoOutcomes.reverse(),
    cumSeries,
  };
}

function StrategyMicrobars({
  weightsBps,
  interactive = false,
  onChangeWeights,
}: {
  weightsBps: readonly number[];
  interactive?: boolean;
  onChangeWeights?: (nextBps: number[]) => void;
}) {
  const [draggingIdx, setDraggingIdx] = useState<number | null>(null);
  const shares = [0, 1, 2, 3, 4].map((i) =>
    Math.max(0, (weightsBps[i] ?? 0) / 100),
  );
  const bars = distributionMicrobarHeights(shares, 8);

  const applyClientY = (idx: number, clientY: number, el: HTMLElement) => {
    if (!interactive || !onChangeWeights) return;
    const rect = el.getBoundingClientRect();
    if (!rect.height) return;
    const frac = 1 - (clientY - rect.top) / rect.height;
    const pct = Math.max(0, Math.min(100, Math.round(frac * 100)));
    onChangeWeights(rebalanceBucketsBps(weightsBps, idx, pct * 100));
  };

  return (
    <div className={`wrx-strat-chart${interactive ? " is-draggable" : ""}`}>
      <div className="wrx-strat-bars" aria-hidden={!interactive}>
        {RANGE_LABELS.map((letter, rIdx) => {
          const pct = Math.round(shares[rIdx]);
          const isDrag = draggingIdx === rIdx;
          return (
            <div
              key={letter}
              className={`wrx-strat-bar-group${interactive ? " is-interactive" : ""}${isDrag ? " is-dragging" : ""}`}
              role={interactive ? "slider" : undefined}
              tabIndex={interactive ? 0 : undefined}
              aria-label={
                interactive
                  ? `Drag Range ${letter} weight (${pct}%)`
                  : undefined
              }
              aria-valuemin={interactive ? 0 : undefined}
              aria-valuemax={interactive ? 100 : undefined}
              aria-valuenow={interactive ? pct : undefined}
              title={
                interactive
                  ? `Drag vertically to adjust Range ${letter} (${pct}%)`
                  : undefined
              }
              onPointerDown={
                interactive
                  ? (e) => {
                      e.preventDefault();
                      e.currentTarget.setPointerCapture?.(e.pointerId);
                      setDraggingIdx(rIdx);
                      applyClientY(rIdx, e.clientY, e.currentTarget);
                    }
                  : undefined
              }
              onPointerMove={
                interactive
                  ? (e) => {
                      if (draggingIdx !== rIdx) return;
                      applyClientY(rIdx, e.clientY, e.currentTarget);
                    }
                  : undefined
              }
              onPointerUp={
                interactive
                  ? (e) => {
                      if (e.currentTarget.hasPointerCapture?.(e.pointerId)) {
                        e.currentTarget.releasePointerCapture(e.pointerId);
                      }
                      setDraggingIdx(null);
                    }
                  : undefined
              }
              onPointerCancel={
                interactive ? () => setDraggingIdx(null) : undefined
              }
              onKeyDown={
                interactive && onChangeWeights
                  ? (e) => {
                      const step = e.shiftKey ? 1 : 5;
                      if (e.key === "ArrowUp" || e.key === "ArrowRight") {
                        e.preventDefault();
                        const nextPct = Math.min(100, pct + step);
                        onChangeWeights(
                          rebalanceBucketsBps(weightsBps, rIdx, nextPct * 100),
                        );
                      } else if (
                        e.key === "ArrowDown" ||
                        e.key === "ArrowLeft"
                      ) {
                        e.preventDefault();
                        const nextPct = Math.max(0, pct - step);
                        onChangeWeights(
                          rebalanceBucketsBps(weightsBps, rIdx, nextPct * 100),
                        );
                      }
                    }
                  : undefined
              }
            >
              {bars[rIdx].map((h, bIdx) => (
                <i
                  key={bIdx}
                  style={{
                    height: `${Math.max(h > 0 ? 6 : 0, h)}%`,
                    background: rangeMicrobarColor(rIdx, bIdx, 8),
                  }}
                />
              ))}
            </div>
          );
        })}
      </div>
      <div className="wrx-strat-axis">
        {RANGE_LABELS.map((letter, i) => (
          <div
            key={letter}
            className={draggingIdx === i ? "is-dragging" : undefined}
          >
            <b style={{ color: RANGE_TEXT_COLORS[i] }}>{letter}</b>
            {interactive && onChangeWeights ? (
              <label
                className="wrx-strat-pct-edit"
                title={`Range ${letter} weight %`}
              >
                <input
                  type="number"
                  min={0}
                  max={100}
                  step={1}
                  aria-label={`Range ${letter} weight`}
                  value={Math.round(shares[i])}
                  onChange={(ev) => {
                    const num = Number(ev.target.value);
                    if (Number.isFinite(num)) {
                      const clamped = Math.max(
                        0,
                        Math.min(100, Math.round(num)),
                      );
                      onChangeWeights(
                        rebalanceBucketsBps(weightsBps, i, clamped * 100),
                      );
                    }
                  }}
                />
                <em>%</em>
              </label>
            ) : (
              <span>{Math.round(shares[i])}%</span>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}

function ImportIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.9"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M12 15V3" />
      <path d="m7 10 5 5 5-5" />
      <path d="M4 17v4h16v-4" />
    </svg>
  );
}

export interface MineStrategiesPageProps {
  onCompareExecution?: (
    label: string,
    rates: ReadonlyMap<number, number>,
  ) => void;
  presets: StrategyPreset[];
  savedStrategies: SavedStrategy[];
  currentWeightsBps?: number[];
  leaderboard?: LeaderboardResponse | null;
  rounds?: LeaderboardRound[];
  tenMinCandles?: CandleBar[];
  walletOwner?: string | null;
  initialPipeline?: StrategyPipelineSpec | null;
  onConsumeInitialPipeline?: () => void;
  crowdWinPct?: number | null;
  online?: boolean;
  statusRail?: ReactNode;
  onSaveStrategy: (
    input: Partial<SavedStrategy> & {
      name: string;
      description: string;
      bucketsBps: number[];
    },
  ) => Promise<void>;
  onDeleteStrategy: (id: string) => Promise<void>;
  onUseInMine: (
    id: string,
    weightsBps: number[],
    opts?: {
      amount?: string;
      rounds?: number;
      cadence?: number;
      hours?: number;
    },
  ) => void;
  onApplyPipelineSignal?: (payload: {
    weightsBps: number[];
    amount: string;
    hours: number;
    cadence: number;
    rounds?: number;
    sourceLabel: string;
  }) => void;
  onLaunchDynamicPipeline?: (
    pipeline: StrategyPipelineSpec,
    liveWeightsBps: number[],
  ) => Promise<void> | void;
  strategyTasks?: import("../../tasks").UniversalTask[];
  onLaunchTask: (id: string, weightsBps: number[]) => void;
  onNavigateMine?: () => void;
  onRefresh?: () => void;
}

export function MineStrategiesPage({
  onCompareExecution,
  presets,
  savedStrategies,
  currentWeightsBps = [2000, 2000, 2000, 2000, 2000],
  leaderboard = null,
  rounds = [],
  tenMinCandles = [],
  walletOwner = null,
  initialPipeline = null,
  onConsumeInitialPipeline,
  crowdWinPct = null,
  online = true,
  statusRail,
  onSaveStrategy,
  onDeleteStrategy,
  onUseInMine,
  onApplyPipelineSignal,
  onLaunchDynamicPipeline,
  strategyTasks = [],
  onLaunchTask,
  onNavigateMine,
  onRefresh,
}: MineStrategiesPageProps) {
  const { t } = useUI();
  const [tab, setTab] = useState<StratTab>(() =>
    initialPipeline ? "pipeline" : "builtin",
  );
  useEffect(() => {
    if (initialPipeline) setTab("pipeline");
  }, [initialPipeline]);

  const [compareOpen, setCompareOpen] = useState(false);
  const [sortBy, setSortBy] = useState<SortKey>("default");
  const [query, setQuery] = useState("");
  const [replayWindow, setReplayWindow] = useState<ReplayWindow>("all");
  const [replaySol, setReplaySol] = useState<number>(0.2);
  const [draftSolInput, setDraftSolInput] = useState("0.2");
  const [labTab, setLabTab] = useState<LabTab>("curve");
  const [chartMode, setChartMode] = useState<ReplayChartMode>("edge");
  const [mobileTab, setMobileTab] = useState<"library" | "builder">("library");
  const [sigToggles, setSigToggles] = useState({
    vol: true,
    mom: true,
    hits: true,
  });

  const [focusedId, setFocusedId] = useState<string | null>(null);
  const [customNew, setCustomNew] = useState(false);
  const [editingSavedId, setEditingSavedId] = useState<string | null>(null);
  const [draftName, setDraftName] = useState<string | null>(null);
  const [tweakedWeights, setTweakedWeights] = useState<number[] | null>(null);
  const [draftRounds, setDraftRounds] = useState<number | null>(null);
  const [draftCadence, setDraftCadence] = useState<number | null>(null);
  const [draftHours, setDraftHours] = useState<number | null>(null);
  const [draftDailyMax, setDraftDailyMax] = useState<number | null>(null);
  const [draftCooldown, setDraftCooldown] = useState<number | null>(null);
  const [draftUtcWindows, setDraftUtcWindows] = useState<
    StrategyUTCWindow[] | null
  >(null);
  const [draftConditions, setDraftConditions] = useState<
    StrategyCondition[] | null
  >(null);
  const [draftRules, setDraftRules] = useState<StrategyRule[] | null>(null);

  const [hoverReplayIdx, setHoverReplayIdx] = useState<number | null>(null);
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [showImportModal, setShowImportModal] = useState(false);
  const [showAssetModal, setShowAssetModal] = useState(false);
  const [importName, setImportName] = useState("");
  const [importInput, setImportInput] = useState("");
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const nameInputRef = useRef<HTMLInputElement | null>(null);
  const importFileRef = useRef<HTMLInputElement | null>(null);

  const replayRounds = useMemo(
    () =>
      replayWindowRounds(rounds, replayWindow, Math.floor(Date.now() / 1000)),
    [rounds, replayWindow],
  );

  const autoHitWeights = useMemo(() => buildHitCurveWeights(rounds), [rounds]);
  const top10RoiWeights = useMemo(
    () => buildTop10RoiWeights(leaderboard),
    [leaderboard],
  );

  const builtinItems = useMemo<StratItem[]>(() => {
    const out: StratItem[] = [];
    const seenIds = new Set<string>();
    const normId = (id: string) => id.replace(/-/g, "_").toLowerCase();
    const defaultSchedule: StrategySchedule = {
      rounds: 8,
      cadence: 1,
      cooldownRounds: 0,
      maxRoundsPerUtcDay: 24,
    };
    if (autoHitWeights) {
      seenIds.add(normId("auto-fit"));
      out.push({
        id: "auto-fit",
        shortTag: stableShortTag("auto-fit", autoHitWeights),
        name: "Auto-Fit",
        subtitle: "Adaptive · Matches recent winning ranges",
        buckets: autoHitWeights,
        isSaved: false,
        isAutoFit: true,
        utcWindows: [],
        conditions: [],
        rules: [],
        schedule: defaultSchedule,
      });
    }
    if (top10RoiWeights) {
      seenIds.add(normId("top10-roi-live"));
      out.push({
        id: "top10-roi-live",
        shortTag: stableShortTag("top10-roi-live", top10RoiWeights),
        name: "Top 10 ROI (Live)",
        subtitle: "Smart Money · Mirrors top 10 ROI miners on-chain",
        buckets: top10RoiWeights,
        isSaved: false,
        isAutoFit: true,
        utcWindows: [],
        conditions: [],
        rules: [],
        schedule: defaultSchedule,
      });
    }
    for (const tmpl of CURATED_TEMPLATES) {
      const weights = [...tmpl.weights];
      seenIds.add(normId(tmpl.id));
      out.push({
        id: tmpl.id,
        shortTag: stableShortTag(tmpl.id, weights),
        name: tmpl.name,
        subtitle: `${tmpl.badge} · ${tmpl.desc}`,
        buckets: weights,
        isSaved: false,
        utcWindows: [],
        conditions: [],
        rules: [],
        schedule: defaultSchedule,
      });
    }
    for (const p of presets) {
      if (p.id === "custom" || seenIds.has(normId(p.id))) continue;
      seenIds.add(normId(p.id));
      out.push({
        id: p.id,
        shortTag: stableShortTag(p.id, p.bucketsBps),
        name: p.name,
        subtitle: summarizeStrategyWeights(p.bucketsBps) || "built-in template",
        buckets: [...p.bucketsBps],
        isSaved: false,
        utcWindows: [],
        conditions: [],
        rules: [],
        schedule: defaultSchedule,
      });
    }
    return out;
  }, [presets, autoHitWeights, top10RoiWeights]);

  const savedItems = useMemo<StratItem[]>(
    () =>
      savedStrategies.map((s) => {
        const rules = Array.isArray(s.rules) ? s.rules : [];
        const conditions = Array.isArray(s.conditions) ? s.conditions : [];
        const utcWindows = Array.isArray(s.utcWindows) ? s.utcWindows : [];
        const schedule: StrategySchedule = s.schedule ?? {
          rounds: 8,
          cadence: 1,
          cooldownRounds: 0,
          maxRoundsPerUtcDay: 24,
        };
        const hasRules =
          rules.length > 0 || conditions.length > 0 || utcWindows.length > 0;
        const sizePrefix =
          typeof schedule.perRoundSol === "number" && schedule.perRoundSol > 0
            ? `${Number(schedule.perRoundSol.toFixed(4))} SOL × ${schedule.rounds ?? 8}r`
            : "";
        const ruleSummary = [
          sizePrefix,
          hasRules
            ? [
                utcWindows.length ? `${utcWindows.length} UTC` : "",
                rules.length
                  ? `${rules.length} rule${rules.length > 1 ? "s" : ""}`
                  : "",
                conditions.length
                  ? `${conditions.length} filter${conditions.length > 1 ? "s" : ""}`
                  : "",
              ]
                .filter(Boolean)
                .join(" · ")
            : summarizeStrategyWeights(s.bucketsBps) || "saved",
        ]
          .filter(Boolean)
          .join(" · ");
        return {
          id: s.id,
          shortTag: stableShortTag(s.id, s.bucketsBps),
          name: s.name,
          subtitle: ruleSummary,
          buckets: [...s.bucketsBps],
          isSaved: true,
          createdAt: s.createdAt,
          utcWindows,
          conditions,
          rules,
          schedule,
        };
      }),
    [savedStrategies],
  );

  const allItems = useMemo(
    () => [...builtinItems, ...savedItems],
    [builtinItems, savedItems],
  );

  const filteredEntries = useMemo(() => {
    const base = tab === "saved" ? savedItems : builtinItems;
    const q = query.trim().toLowerCase();
    if (!q) return base;
    return base.filter(
      (item) =>
        item.name.toLowerCase().includes(q) ||
        item.subtitle.toLowerCase().includes(q) ||
        item.shortTag.toLowerCase().includes(q),
    );
  }, [tab, savedItems, builtinItems, query]);

  const signalBars = useMemo(() => {
    if (tenMinCandles.length >= 16) {
      return tenMinCandles.map((c) => ({
        time: c.time,
        open: c.open,
        high: c.high,
        low: c.low,
        close: c.close,
      }));
    }
    const synth: Array<{
      time: number;
      open: number;
      high: number;
      low: number;
      close: number;
    }> = [];
    const asc = [...rounds]
      .sort((a, b) => a.roundSlot - b.roundSlot)
      .slice(-96);
    for (const r of asc) {
      const open = Number(r.openPriceUsd ?? 0);
      const close = Number(r.closePriceUsd ?? 0);
      if (open > 0 && close > 0) {
        const time =
          r.start ?? (r.settledAt > 0 ? r.settledAt - 600 : r.roundSlot * 600);
        synth.push({
          time,
          open,
          high: Math.max(open, close),
          low: Math.min(open, close),
          close,
        });
      }
    }
    return synth;
  }, [tenMinCandles, rounds]);

  // Calibrated 3-Signal Market Advisor (bound-relative volatility + RSI/EMA + recent A–E hits)
  const marketSignal = useMemo(() => {
    const readings = evaluatePipelineIndicators(signalBars);
    const outerBps = Math.max(10, Number(rounds[0]?.outerBps || 20));
    const recent12 = rounds.slice(0, 12);
    const avgMoveBps =
      recent12.length > 0
        ? recent12.reduce(
            (acc, r) => acc + Math.abs(Number(r.moveBps ?? 0)),
            0,
          ) / recent12.length
        : readings.atr10mBps;

    const volState: "Calm" | "Normal" | "High Vol" =
      avgMoveBps < outerBps * 0.55
        ? "Calm"
        : avgMoveBps >= outerBps * 1.15
          ? "High Vol"
          : "Normal";

    const momState: "Bullish" | "Bearish" | "Neutral" = readings.ready
      ? readings.rsi >= 57 ||
        (readings.emaTrend === "bull" && readings.rsi >= 50)
        ? "Bullish"
        : readings.rsi <= 43 ||
            (readings.emaTrend === "bear" && readings.rsi <= 50)
          ? "Bearish"
          : "Neutral"
      : "Neutral";

    const counts = [0, 0, 0, 0, 0];
    let hitTotal = 0;
    for (const r of replayRounds) {
      const wr = r.winningRange;
      if (typeof wr === "number" && Number.isInteger(wr) && wr >= 0 && wr < 5) {
        counts[wr] += 1;
        hitTotal += 1;
      }
    }
    const tailPct =
      hitTotal > 0
        ? Math.round(((counts[0] + counts[4]) / hitTotal) * 100)
        : 40;
    const centerPct =
      hitTotal > 0
        ? Math.round(((counts[1] + counts[2] + counts[3]) / hitTotal) * 100)
        : 60;
    const hitLabel =
      hitTotal > 0
        ? tailPct >= 48
          ? `Tails ${tailPct}%`
          : `Center ${centerPct}%`
        : "No hits yet";

    let pickName = "Balanced Wide";
    let pickId = "wide";
    let weights: number[] = [2000, 2000, 2000, 2000, 2000];
    let reason = "Neutral conditions";

    if (
      (sigToggles.vol && volState === "High Vol") ||
      (sigToggles.hits &&
        tailPct >= 52 &&
        (!sigToggles.vol || volState !== "Calm"))
    ) {
      pickName = "Breakout Tails";
      pickId = "tails";
      weights = [3500, 1500, 0, 1500, 3500];
      reason =
        sigToggles.vol && volState === "High Vol"
          ? `Avg ±${(avgMoveBps / 100).toFixed(2)}% exceeds ±${(outerBps / 100).toFixed(2)}% bound`
          : `${tailPct}% of recent hits landed in A/E tails`;
    } else if (sigToggles.vol && volState === "Calm") {
      pickName = "Center Shield";
      pickId = "center";
      weights = [0, 2000, 6000, 2000, 0];
      reason = `Calm ±${(avgMoveBps / 100).toFixed(2)}% avg moves favor B–D retention`;
    } else if (sigToggles.mom && momState === "Bullish") {
      pickName = "Bull Tilt";
      pickId = "trend_up";
      weights = [0, 1000, 3500, 4000, 1500];
      reason = `Upward momentum (RSI ${Math.round(readings.rsi)})`;
    } else if (sigToggles.mom && momState === "Bearish") {
      pickName = "Bear Tilt";
      pickId = "trend_down";
      weights = [1500, 4000, 3500, 1000, 0];
      reason = `Downward pressure (RSI ${Math.round(readings.rsi)})`;
    } else if (sigToggles.hits && autoHitWeights) {
      pickName = "Auto-Fit";
      pickId = "auto-fit";
      weights = [...autoHitWeights];
      reason = `Matched to recent ${hitLabel.toLowerCase()} distribution`;
    }

    return {
      volState,
      volDetail: `±${(avgMoveBps / 100).toFixed(2)}% avg`,
      momState,
      momDetail: readings.ready
        ? `${momState} · RSI ${Math.round(readings.rsi)}`
        : "Neutral",
      hitLabel,
      pickName,
      pickId,
      weights,
      reason,
      regime: sigToggles.vol
        ? volState
        : sigToggles.mom
          ? momState
          : "Balanced",
    };
  }, [signalBars, rounds, replayRounds, sigToggles, autoHitWeights]);

  const liveSignalSim = useMemo(() => {
    if (!replayRounds.length) return null;
    return simulateStrategyOnRounds(
      marketSignal.weights,
      replaySol,
      replayRounds,
    );
  }, [marketSignal.weights, replaySol, replayRounds]);

  const wideBaselineSim = useMemo(() => {
    if (!replayRounds.length) return null;
    return simulateStrategyOnRounds(
      [2000, 2000, 2000, 2000, 2000],
      replaySol,
      replayRounds,
    );
  }, [replaySol, replayRounds]);

  const cardSims = useMemo(() => {
    const map = new Map<string, StrategySimulationResult>();
    if (!replayRounds.length) return map;
    for (const item of allItems) {
      map.set(
        item.id,
        simulateStrategyOnRounds(item.buckets, replaySol, replayRounds, {
          utcWindows: item.utcWindows,
          conditions: item.conditions,
          rules: item.rules,
          cadence: item.schedule.cadence,
          cooldownRounds: item.schedule.cooldownRounds,
          maxRoundsPerUtcDay: item.schedule.maxRoundsPerUtcDay,
        }),
      );
    }
    return map;
  }, [allItems, replaySol, replayRounds]);

  // Out-of-sample forward live tracking for saved strategies
  const forwardSims = useMemo(() => {
    const map = new Map<
      string,
      {
        rounds: number;
        exactHitPct: number;
        netSol: number;
        savedLabel: string;
      }
    >();
    if (!savedItems.length) return map;
    for (const item of savedItems) {
      const rawCreated = item.createdAt ?? 0;
      const createdSec =
        rawCreated > 1e12 ? Math.floor(rawCreated / 1000) : rawCreated;
      const savedLabel =
        createdSec > 0
          ? new Date(createdSec * 1000).toLocaleDateString([], {
              month: "short",
              day: "numeric",
            })
          : "Saved";
      const postRounds =
        createdSec > 0
          ? rounds.filter((r) => {
              const startSec =
                r.start ?? (r.settledAt > 0 ? r.settledAt - 600 : 0);
              return startSec > 0 && startSec > createdSec;
            })
          : [];
      if (!postRounds.length) {
        map.set(item.id, {
          rounds: 0,
          exactHitPct: 0,
          netSol: 0,
          savedLabel,
        });
        continue;
      }
      const sim = simulateStrategyOnRounds(
        item.buckets,
        replaySol,
        postRounds,
        {
          utcWindows: item.utcWindows,
          conditions: item.conditions,
          rules: item.rules,
        },
      );
      map.set(item.id, {
        rounds: sim.rounds,
        exactHitPct: sim.exactHitPct,
        netSol: Number(BigInt(sim.netSolLamports)) / 1e9,
        savedLabel,
      });
    }
    return map;
  }, [savedItems, rounds, replaySol]);

  const sortedEntries = useMemo(() => {
    if (sortBy === "default" || !replayRounds.length) return filteredEntries;
    return [...filteredEntries].sort((a, b) => {
      const sa = cardSims.get(a.id);
      const sb = cardSims.get(b.id);
      if (!sa || !sb) return 0;
      if (sortBy === "retained") return sb.retainedPct - sa.retainedPct;
      if (sortBy === "eff")
        return (sb.satPer001Sol ?? 0) - (sa.satPer001Sol ?? 0);
      return sb.exactHitPct - sa.exactHitPct;
    });
  }, [filteredEntries, sortBy, cardSims, replayRounds.length]);

  const focusedItem = useMemo(() => {
    if (focusedId) {
      const found = allItems.find((i) => i.id === focusedId);
      if (found) return found;
    }
    return sortedEntries[0] ?? builtinItems[0] ?? savedItems[0] ?? null;
  }, [focusedId, allItems, sortedEntries, builtinItems, savedItems]);

  const chosenItems = useMemo(
    () =>
      selectedIds
        .map((id) => allItems.find((x) => x.id === id))
        .filter((x): x is StratItem => Boolean(x)),
    [selectedIds, allItems],
  );

  useEffect(() => {
    if (chosenItems.length < 2 && compareOpen) setCompareOpen(false);
  }, [chosenItems.length, compareOpen]);

  const clearRuleDrafts = () => {
    setDraftRounds(null);
    setDraftCadence(null);
    setDraftHours(null);
    setDraftDailyMax(null);
    setDraftCooldown(null);
    setDraftUtcWindows(null);
    setDraftConditions(null);
    setDraftRules(null);
  };

  const selectCardForBuilder = (item: StratItem, focusName = false) => {
    setFocusedId(item.id);
    setCustomNew(false);
    setDraftName(null);
    setTweakedWeights(null);
    clearRuleDrafts();
    if (
      typeof item.schedule.perRoundSol === "number" &&
      Number.isFinite(item.schedule.perRoundSol) &&
      item.schedule.perRoundSol >= 0.01
    ) {
      setReplaySol(item.schedule.perRoundSol);
      setDraftSolInput(String(Number(item.schedule.perRoundSol.toFixed(6))));
    }
    setEditingSavedId(item.isSaved ? item.id : null);
    setHoverReplayIdx(null);
    if (focusName) {
      setMobileTab("builder");
      window.setTimeout(() => nameInputRef.current?.focus(), 0);
    }
  };

  const startNewInBuilder = () => {
    if (tab === "pipeline") setTab("builtin");
    setCustomNew(true);
    setDraftName("Custom Strategy");
    setTweakedWeights([2000, 2000, 2000, 2000, 2000]);
    setDraftRounds(6);
    setDraftCadence(1);
    setDraftHours(4);
    setDraftDailyMax(24);
    setDraftCooldown(0);
    setDraftUtcWindows([]);
    setDraftConditions([]);
    setDraftRules([]);
    setEditingSavedId(null);
    setHoverReplayIdx(null);
    setMobileTab("builder");
    window.setTimeout(() => nameInputRef.current?.focus(), 0);
  };

  const resetBuilder = () => {
    setCustomNew(false);
    setDraftName(null);
    setTweakedWeights(null);
    clearRuleDrafts();
    setHoverReplayIdx(null);
  };

  const activeLabWeights = tweakedWeights ??
    focusedItem?.buckets ?? [2000, 2000, 2000, 2000, 2000];
  const builderName = draftName ?? focusedItem?.name ?? "Custom Strategy";
  const activeRounds = draftRounds ?? focusedItem?.schedule.rounds ?? 8;
  const activeCadence = draftCadence ?? focusedItem?.schedule.cadence ?? 1;
  const minWindowHours = Math.max(
    1,
    Math.ceil((activeRounds * activeCadence) / 6),
  );
  const activeHours = Math.max(
    minWindowHours,
    draftHours ?? focusedItem?.schedule.hours ?? 4,
  );
  const activeDailyMax =
    draftDailyMax ??
    focusedItem?.schedule.maxRoundsPerUtcDay ??
    Math.min(144, Math.max(1, activeRounds * 3));
  const activeCooldown =
    draftCooldown ?? focusedItem?.schedule.cooldownRounds ?? 0;
  const activeUtcWindows = draftUtcWindows ?? focusedItem?.utcWindows ?? [];
  const activeConditions = draftConditions ?? focusedItem?.conditions ?? [];
  const activeRules = draftRules ?? focusedItem?.rules ?? [];
  const activeRuleCount =
    activeUtcWindows.length +
    activeConditions.length +
    activeRules.length +
    (activeCooldown > 0 ? 1 : 0);

  const isBuilderModified =
    customNew ||
    Boolean(tweakedWeights) ||
    (draftName !== null &&
      focusedItem !== null &&
      draftName.trim() !== focusedItem.name) ||
    draftRounds !== null ||
    draftCadence !== null ||
    draftHours !== null ||
    draftDailyMax !== null ||
    draftCooldown !== null ||
    draftUtcWindows !== null ||
    draftConditions !== null ||
    draftRules !== null;

  const focusedSim = useMemo(() => {
    if (!replayRounds.length) return null;
    return simulateStrategyOnRounds(activeLabWeights, replaySol, replayRounds, {
      utcWindows: activeUtcWindows,
      conditions: activeConditions,
      rules: activeRules,
      cadence: activeCadence,
      cooldownRounds: activeCooldown,
      maxRoundsPerUtcDay: activeDailyMax,
    });
  }, [
    activeLabWeights,
    replaySol,
    replayRounds,
    activeUtcWindows,
    activeConditions,
    activeRules,
    activeCadence,
    activeCooldown,
    activeDailyMax,
  ]);

  const wideActiveSim = useMemo(() => {
    if (!replayRounds.length) return null;
    return simulateStrategyOnRounds(
      [2000, 2000, 2000, 2000, 2000],
      replaySol,
      replayRounds,
      {
        utcWindows: activeUtcWindows,
        conditions: activeConditions,
        cadence: activeCadence,
        cooldownRounds: activeCooldown,
        maxRoundsPerUtcDay: activeDailyMax,
      },
    );
  }, [
    replaySol,
    replayRounds,
    activeUtcWindows,
    activeConditions,
    activeCadence,
    activeCooldown,
    activeDailyMax,
  ]);

  const overlaySims = useMemo(() => {
    if (chosenItems.length < 2 || !replayRounds.length) return [];
    return chosenItems.map((item, idx) => ({
      id: item.id,
      name: item.name,
      color: OVERLAY_COLORS[idx % OVERLAY_COLORS.length],
      sim:
        cardSims.get(item.id) ??
        simulateStrategyOnRounds(item.buckets, replaySol, replayRounds, {
          utcWindows: item.utcWindows,
          conditions: item.conditions,
          rules: item.rules,
          cadence: item.schedule.cadence,
          cooldownRounds: item.schedule.cooldownRounds,
          maxRoundsPerUtcDay: item.schedule.maxRoundsPerUtcDay,
        }),
    }));
  }, [chosenItems, replayRounds, cardSims, replaySol]);

  const toggleCompare = (id: string) => {
    setSelectedIds((prev) => {
      if (prev.includes(id)) return prev.filter((x) => x !== id);
      if (prev.length >= 4) {
        setNotice("Compare up to 4 strategies at once.");
        return prev;
      }
      return [...prev, id];
    });
  };

  const applyStrategyToMine = (
    id: string,
    weights: readonly number[],
    hours = activeHours,
    cadence = activeCadence,
    roundsCnt = activeRounds,
    sourceLabel = builderName,
  ) => {
    if (onApplyPipelineSignal) {
      const totalRounds = Math.max(1, Math.round(roundsCnt));
      const computedHours = Math.max(
        hours,
        Math.ceil((totalRounds * Math.max(1, cadence)) / 6),
      );
      onApplyPipelineSignal({
        weightsBps: [...weights],
        amount: String(Math.max(0.01, Number(replaySol.toFixed(6)))),
        hours: computedHours,
        cadence: Math.max(1, cadence),
        rounds: totalRounds,
        sourceLabel,
      });
      return;
    }
    onUseInMine(id, [...weights]);
  };

  const shareCurve = (weightsBps: readonly number[], label = "strategy") => {
    const url = `${window.location.origin}${window.location.pathname}#mine?curve=${weightsBps.map((w) => +(w / 100).toFixed(2)).join(",")}`;
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard
        .writeText(url)
        .then(() => {
          setCopiedId(label);
          setNotice("Curve link copied.");
          window.setTimeout(
            () => setCopiedId((prev) => (prev === label ? null : prev)),
            1500,
          );
        })
        .catch(() => setNotice(url));
    } else {
      setNotice(url);
    }
  };

  const downloadStrategyJson = (item: StratItem) => {
    const payload = buildWenStrategyExportJson(item, replaySol);
    const blob = new Blob([payload], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `wen-strategy-${item.shortTag}.json`;
    a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const saveFromBuilder = async () => {
    setBusy(true);
    setError("");
    try {
      const cleanName = (builderName || "").trim() || "Custom Strategy";
      const safeMax = Math.max(1, Math.min(4320, Math.round(activeRounds)));
      const safeDaily = Math.max(1, Math.min(144, Math.round(activeDailyMax)));
      const safePerRound = Math.max(
        0.05,
        Number((Number.isFinite(replaySol) ? replaySol : 0.2).toFixed(6)),
      );
      await onSaveStrategy({
        ...(editingSavedId ? { id: editingSavedId } : {}),
        name: cleanName,
        description: summarizeStrategyWeights(activeLabWeights),
        bucketsBps: [...activeLabWeights],
        utcWindows: activeUtcWindows.map((w) => ({ ...w })),
        conditions: activeConditions.map((c) => ({ ...c })),
        rules: activeRules.map((r) => ({
          ...r,
          when: (r.when ?? []).map((c) => ({ ...c })),
          weightsBps: [...r.weightsBps],
        })),
        schedule: {
          rounds: safeMax,
          cadence: activeCadence,
          cooldownRounds: activeCooldown,
          maxRoundsPerUtcDay: safeDaily,
          hours: activeHours,
          perRoundSol: safePerRound,
        },
      });
      setCustomNew(false);
      setTweakedWeights(null);
      setDraftName(null);
      setEditingSavedId(null);
      clearRuleDrafts();
      setNotice(
        editingSavedId ? `Updated "${cleanName}".` : `Saved "${cleanName}".`,
      );
      setTab("saved");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save strategy");
    } finally {
      setBusy(false);
    }
  };

  const saveCurrentMineCurve = async () => {
    const weights =
      currentWeightsBps.length === 5 &&
      currentWeightsBps.reduce((a, b) => a + b, 0) === 10000
        ? [...currentWeightsBps]
        : [2000, 2000, 2000, 2000, 2000];
    setBusy(true);
    setError("");
    try {
      const title =
        summarizeStrategyWeights(weights) || `Mine #${savedItems.length + 1}`;
      await onSaveStrategy({
        name: title,
        description: summarizeStrategyWeights(weights),
        bucketsBps: weights,
        schedule: {
          rounds: 6,
          cadence: 1,
          cooldownRounds: 0,
          maxRoundsPerUtcDay: 24,
          hours: 4,
          perRoundSol: Math.max(0.05, Number(replaySol.toFixed(6))),
        },
      });
      setNotice(`Saved "${title}".`);
      setTab("saved");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save strategy");
    } finally {
      setBusy(false);
    }
  };

  const handleImportFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    if (file.size > 65536) {
      setError("Import file exceeds 64 KB limit.");
      return;
    }
    try {
      const text = await file.text();
      setImportInput(text);
      setError("");
    } catch {
      setError("Could not read selected file.");
    }
  };

  const handleImport = async () => {
    setError("");
    const raw = importInput.trim();
    if (!raw) {
      setError(
        "Paste a ?curve=a,b,c,d,e URL, 5 comma-separated weights, or strategy JSON.",
      );
      return;
    }
    if (new TextEncoder().encode(raw).length > 65536) {
      setError("Import payload exceeds 64 KB limit.");
      return;
    }
    let buckets = parseCurveUrlOrCsv(raw);
    let parsedName = importName.trim();
    let parsedObj: ParsedStrategyImportPayload | null = null;
    if (!buckets && raw.startsWith("{")) {
      try {
        parsedObj = JSON.parse(raw);
        const arr = parsedObj?.bucketsBps ?? parsedObj?.allocation?.weightsBps;
        if (Array.isArray(arr) && arr.length === 5) {
          buckets = parseCurveUrlOrCsv(arr.join(","));
          if (!parsedName && typeof parsedObj?.name === "string") {
            parsedName = parsedObj.name.trim();
          }
        }
      } catch {
        // fall through to validation error
      }
    }
    if (!buckets) {
      setError(
        "Enter a valid ?curve=10,20,40,20,10 link, 5 numbers, or strategy JSON.",
      );
      return;
    }
    const {
      utcWindows: mergedUtc,
      conditions: mergedConds,
      rules: mergedRules,
      schedule: mergedSchedule,
    } = normalizeStrategyImportObject(parsedObj);
    setBusy(true);
    try {
      await onSaveStrategy({
        name: parsedName || "Imported curve",
        description: summarizeStrategyWeights(buckets),
        bucketsBps: buckets,
        ...(Array.isArray(mergedUtc) && mergedUtc.length > 0
          ? { utcWindows: mergedUtc }
          : {}),
        ...(Array.isArray(mergedConds) && mergedConds.length > 0
          ? { conditions: mergedConds }
          : {}),
        ...(Array.isArray(mergedRules) && mergedRules.length > 0
          ? { rules: mergedRules }
          : {}),
        ...(mergedSchedule ? { schedule: mergedSchedule } : {}),
      });
      setImportInput("");
      setImportName("");
      setShowImportModal(false);
      setTab("saved");
      setNotice("Imported strategy curve.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Import failed");
    } finally {
      setBusy(false);
    }
  };

  const pipelineFallbackItem = useMemo(() => {
    const weights =
      currentWeightsBps.length === 5 &&
      currentWeightsBps.reduce((a, b) => a + b, 0) === 10000
        ? currentWeightsBps
        : [2000, 2000, 2000, 2000, 2000];
    return {
      name: "Current Mine",
      bucketsBps: weights,
    };
  }, [currentWeightsBps]);

  return (
    <section
      className="wrx-page wrx-strat-page mine-strat-terminal"
      aria-busy={busy}
      aria-label="Strategies"
    >
      {/* 1. Slim Sticky Multi-Asset Top Bar */}
      <div className="wrx-portfolio-topbar wrx-strat-topbar">
        <div className="wrx-portfolio-topbar-left">
          <button
            type="button"
            className="wrx-asset-select wrx-assets-picker-btn"
            aria-label="Satcoin — Select strategy asset"
            aria-haspopup="dialog"
            onClick={() => setShowAssetModal(true)}
          >
            <img
              className="wrx-asset-logo"
              src="/wen/sat-icon-small.svg"
              alt=""
              width={20}
              height={20}
            />
            <span>Satcoin</span>
            <span className="wrx-caret" aria-hidden="true">
              ▾
            </span>
          </button>

          <div
            className="wrx-strat-topbar-signals"
            role="group"
            aria-label="Toggle market signal inputs"
          >
            {(
              [
                {
                  key: "vol" as const,
                  label: "Vol",
                  val: marketSignal.volDetail,
                  title: `Volatility: ${marketSignal.volState} (${marketSignal.volDetail})`,
                },
                {
                  key: "mom" as const,
                  label: "Mom",
                  val: marketSignal.momDetail,
                  title: `Momentum: ${marketSignal.momDetail}`,
                },
                {
                  key: "hits" as const,
                  label: "Hits",
                  val: marketSignal.hitLabel,
                  title: `Recent Hits: ${marketSignal.hitLabel}`,
                },
              ] as const
            ).map((pill) => {
              const on = sigToggles[pill.key];
              return (
                <button
                  key={pill.key}
                  type="button"
                  className="wrx-signal-pill"
                  aria-pressed={on}
                  title={pill.title}
                  onClick={() =>
                    setSigToggles((prev) => ({
                      ...prev,
                      [pill.key]: !prev[pill.key],
                    }))
                  }
                >
                  <span>{pill.label}</span>
                  <b>{on ? pill.val : "Off"}</b>
                </button>
              );
            })}
          </div>
        </div>

        <div className="wrx-portfolio-topbar-right">
          <button
            type="button"
            className="wrx-mini-cta"
            onClick={startNewInBuilder}
            title="Start a blank strategy in the Builder"
          >
            + New
          </button>
          <button
            type="button"
            className="wrx-icon-btn wrx-topbar-ico-btn"
            disabled={busy}
            aria-label="Import strategy"
            title="Import strategy"
            onClick={() => {
              setError("");
              setShowImportModal(true);
            }}
          >
            <ImportIcon />
          </button>
          <button
            type="button"
            className="wrx-mini-cta"
            disabled={busy}
            onClick={() => void saveCurrentMineCurve()}
            title="Save current Mine curve"
          >
            {t("Save")}
          </button>
          {onRefresh && (
            <button
              type="button"
              className="wrx-icon-btn wrx-topbar-ico-btn"
              disabled={busy}
              aria-label="Reload strategies"
              title="Reload"
              onClick={onRefresh}
            >
              <RefreshCw size={14} aria-hidden="true" />
            </button>
          )}
          {onNavigateMine && (
            <button
              type="button"
              className="wrx-primary wrx-asset-mine-cta"
              onClick={onNavigateMine}
            >
              Mine →
            </button>
          )}
        </div>
      </div>

      {/* 2. Mobile Section Switcher + 2-Column Independently Scrollable Studio Deck */}
      {tab !== "pipeline" && (
        <div className="wrx-strat-mobile-tabs-bar">
          <div
            className="wrx-proto-toggle wrx-strat-mobile-tabs"
            role="tablist"
            aria-label="Strategies mobile view"
          >
            <button
              type="button"
              role="tab"
              aria-selected={mobileTab === "library"}
              onClick={() => setMobileTab("library")}
            >
              Library
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={mobileTab === "builder"}
              onClick={() => setMobileTab("builder")}
            >
              Builder
            </button>
          </div>
        </div>
      )}

      <div
        className={`wrx-strat-deck mine-strat-deck${tab === "pipeline" ? " is-pipeline" : ""}`}
        data-mobile-tab={mobileTab}
      >
        {/* LEFT COLUMN: Single-Row Calibrated Advisor + Tabs + Strategy Cards / Compare / Pipeline */}
        <div className="wrx-strat-left mine-strat-left">
          {tab !== "pipeline" && (
            <div
              className="wrx-live-signal-bar"
              role="region"
              aria-label="Live BTC market advisor"
            >
              <div className="wrx-live-signal-top">
                <div className="wrx-live-signal-info">
                  <span className="wrx-live-signal-tag">
                    <i className="wrx-tel-dot is-ok" aria-hidden="true" />
                    Suggested
                  </span>
                  <span className="wrx-live-signal-regime">
                    {marketSignal.regime}
                  </span>
                  <span
                    className="wrx-live-signal-pick"
                    title={marketSignal.reason}
                  >
                    → <b>{marketSignal.pickName}</b>
                    {liveSignalSim && liveSignalSim.rounds > 0
                      ? ` · ${liveSignalSim.retainedPct.toFixed(1)}% SOL`
                      : ""}
                  </span>
                </div>
                <div className="wrx-live-signal-actions">
                  <button
                    type="button"
                    className="wrx-mini-link"
                    aria-label="Edit in Builder"
                    title="Open suggested curve in the Builder"
                    onClick={() => {
                      setCustomNew(true);
                      setDraftName(marketSignal.pickName);
                      setTweakedWeights([...marketSignal.weights]);
                      clearRuleDrafts();
                      setEditingSavedId(null);
                      setMobileTab("builder");
                    }}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="wrx-primary wrx-live-signal-cta"
                    onClick={() =>
                      applyStrategyToMine(
                        marketSignal.pickId,
                        marketSignal.weights,
                        4,
                        1,
                        24,
                        marketSignal.pickName,
                      )
                    }
                  >
                    Apply in Mine
                  </button>
                </div>
              </div>
            </div>
          )}

          <div className="wrx-portfolio-mid-head">
            <div className="wrx-strat-tabs-row">
              <div
                className="wrx-proto-toggle wrx-assets-tabs"
                role="group"
                aria-label="Strategy collections"
              >
                <button
                  type="button"
                  aria-pressed={!compareOpen && tab === "builtin"}
                  onClick={() => {
                    setCompareOpen(false);
                    setTab("builtin");
                  }}
                >
                  {t("Templates")}
                </button>
                <button
                  type="button"
                  aria-pressed={!compareOpen && tab === "saved"}
                  onClick={() => {
                    setCompareOpen(false);
                    setTab("saved");
                  }}
                >
                  {t("Saved")} ({savedItems.length})
                </button>
                <button
                  type="button"
                  aria-pressed={!compareOpen && tab === "pipeline"}
                  onClick={() => {
                    setCompareOpen(false);
                    setTab("pipeline");
                  }}
                >
                  {t("Pipeline")}
                </button>
              </div>
              {tab !== "pipeline" && selectedIds.length >= 1 && (
                <div className="wrx-strat-compare-ctrl">
                  <button
                    type="button"
                    className="wrx-strat-compare-pill"
                    aria-pressed={compareOpen}
                    disabled={chosenItems.length < 2}
                    title={
                      chosenItems.length < 2
                        ? "Check 1 more card to compare"
                        : "Compare selected strategies side by side"
                    }
                    onClick={() => setCompareOpen((v) => !v)}
                  >
                    {t("Compare")} ({selectedIds.length})
                  </button>
                  <button
                    type="button"
                    className="wrx-mini-link"
                    onClick={() => {
                      setSelectedIds([]);
                      setCompareOpen(false);
                    }}
                  >
                    Clear
                  </button>
                </div>
              )}
            </div>

            {tab !== "pipeline" && (
              <div className="wrx-strat-toolbar-r">
                <div
                  className="wrx-proto-toggle wrx-side-mini-toggle"
                  role="group"
                  aria-label="Replay timeframe"
                >
                  {(["24h", "7d", "all"] as const).map((w) => (
                    <button
                      key={w}
                      type="button"
                      aria-pressed={replayWindow === w}
                      onClick={() => setReplayWindow(w)}
                    >
                      {w === "all" ? t("All") : w}
                    </button>
                  ))}
                </div>
                {!compareOpen && replayRounds.length > 0 && (
                  <div
                    className="wrx-proto-toggle wrx-side-mini-toggle"
                    role="group"
                    aria-label="Sort strategies by backtest"
                  >
                    {(
                      [
                        ["default", "Order"],
                        ["retained", "SOL %"],
                        ["eff", "WENSAT"],
                        ["hit", "Hit %"],
                      ] as const
                    ).map(([k, lbl]) => (
                      <button
                        key={k}
                        type="button"
                        aria-pressed={sortBy === k}
                        onClick={() => setSortBy(k)}
                      >
                        {t(lbl)}
                      </button>
                    ))}
                  </div>
                )}
                {!compareOpen && (
                  <input
                    type="search"
                    name="strategy-search"
                    className="wrx-lb-search"
                    aria-label="Filter strategies"
                    placeholder={t("Filter…")}
                    value={query}
                    maxLength={160}
                    onChange={(e) => setQuery(e.target.value)}
                  />
                )}
              </div>
            )}
          </div>

          {tab === "pipeline" ? (
            <MineStrategyPipeline
              walletOwner={walletOwner}
              settledRounds={rounds}
              tenMinBars={tenMinCandles}
              initialPipeline={initialPipeline}
              onConsumeInitialPipeline={onConsumeInitialPipeline}
              onApplyLiveSignal={(payload) => {
                if (onApplyPipelineSignal) {
                  onApplyPipelineSignal(payload);
                } else {
                  onUseInMine("pipeline", payload.weightsBps);
                }
              }}
              onLaunchDynamicSession={
                onLaunchDynamicPipeline
                  ? (spec, liveWeights) =>
                      onLaunchDynamicPipeline(spec, liveWeights)
                  : undefined
              }
              busy={busy}
            />
          ) : !compareOpen ? (
            sortedEntries.length === 0 ? (
              <div className="wrx-card wrx-portfolio-records">
                <p className="wrx-muted-line">
                  {busy
                    ? t("Loading strategies…")
                    : tab === "saved"
                      ? "No saved strategies yet — tweak any template in the Builder on the right and click Save."
                      : t("No matching strategies.")}
                </p>
              </div>
            ) : (
              <div
                className="wrx-strat-grid"
                role="region"
                aria-label="Strategy cards"
              >
                {sortedEntries.map((item) => {
                  const isSelected = selectedIds.includes(item.id);
                  const isFocused = !customNew && focusedItem?.id === item.id;
                  const sim = cardSims.get(item.id);
                  const fwd = item.isSaved ? forwardSims.get(item.id) : null;
                  const retDelta =
                    sim && wideBaselineSim && wideBaselineSim.rounds > 0
                      ? sim.retainedPct - wideBaselineSim.retainedPct
                      : null;
                  return (
                    <article
                      key={item.id}
                      tabIndex={0}
                      className={`wrx-card wrx-strat-card${isSelected ? " is-selected" : ""}${isFocused ? " is-focused" : ""}`}
                      onClick={() => selectCardForBuilder(item)}
                      onKeyDown={(ev) => {
                        if (ev.key === "Enter" || ev.key === " ") {
                          ev.preventDefault();
                          selectCardForBuilder(item);
                        }
                      }}
                    >
                      <header className="wrx-strat-card-head">
                        <div className="wrx-strat-card-title">
                          <input
                            type="checkbox"
                            aria-label={`Compare ${item.name}`}
                            checked={isSelected}
                            onClick={(ev) => ev.stopPropagation()}
                            onChange={() => toggleCompare(item.id)}
                          />
                          <div>
                            <b>{item.name}</b>
                            <small title={item.subtitle}>{item.subtitle}</small>
                            {strategyTasks
                              .filter(
                                (t) => t.attachments?.strategyId === item.id,
                              )
                              .map((t) => (
                                <small key={t.id} title={t.lastError}>
                                  {t.status} · {t.approvalPolicy} · {t.runCount}{" "}
                                  runs · {t.errorCount} errors
                                </small>
                              ))}
                          </div>
                        </div>
                        {retDelta !== null ? (
                          <span
                            className={`wrx-strat-edge-pill${retDelta > 0.05 ? " is-pos" : retDelta < -0.05 ? " is-neg" : ""}`}
                            title={`SOL retention vs Balanced Wide baseline across ${sim?.rounds ?? 0} rounds (${retDelta >= 0 ? "+" : "−"}${Math.abs(retDelta).toFixed(2)}%)`}
                          >
                            {retDelta >= 0 ? "+" : "−"}
                            {Math.abs(retDelta).toFixed(1)}%
                          </span>
                        ) : (
                          <code>{item.shortTag}</code>
                        )}
                      </header>

                      <StrategyMicrobars weightsBps={item.buckets} />

                      {sim && sim.rounds > 0 && (
                        <div className="wrx-strat-sim-strip">
                          <span title="Share of committed SOL returned after settlement (90% miss floor)">
                            <em>SOL</em>
                            <b>{sim.retainedPct.toFixed(1)}%</b>
                          </span>
                          <span title="Mining efficiency: WENSAT earned per 0.01 net SOL spent">
                            <em>WENSAT</em>
                            <b className="wrx-lb-pos">
                              {sim.satPer001Sol != null
                                ? `${sim.satPer001Sol.toFixed(1)}/0.01`
                                : formatSatHuman(sim.estSatAtoms)}
                            </b>
                          </span>
                          <span title="Exact winning range hit rate across simulated rounds">
                            <em>Hit</em>
                            <b>{sim.exactHitPct.toFixed(1)}%</b>
                          </span>
                        </div>
                      )}

                      {fwd && (
                        <div
                          className={`wrx-forward-badge${fwd.rounds > 0 ? (fwd.netSol >= 0 ? " is-pos" : " is-live") : ""}`}
                          title={
                            fwd.rounds > 0
                              ? `Forward live tracking across ${fwd.rounds} rounds since ${fwd.savedLabel}: ${fwd.exactHitPct.toFixed(1)}% exact hit · ${fwd.netSol >= 0 ? "+" : "−"}${Math.abs(fwd.netSol).toFixed(4)} SOL`
                              : `Saved ${fwd.savedLabel} — tracking new settled rounds live`
                          }
                        >
                          <i className="wrx-forward-dot" aria-hidden="true" />
                          {fwd.rounds > 0 ? (
                            <>
                              <span>Live +{fwd.rounds}r</span>
                              <b>{fwd.exactHitPct.toFixed(0)}% hit</b>
                              <em>
                                {fwd.netSol >= 0 ? "+" : "−"}
                                {Math.abs(fwd.netSol).toFixed(3)} SOL
                              </em>
                            </>
                          ) : (
                            <span>Saved {fwd.savedLabel} · live tracking</span>
                          )}
                        </div>
                      )}

                      <div
                        className="wrx-strat-card-foot"
                        onClick={(ev) => ev.stopPropagation()}
                      >
                        <button
                          type="button"
                          className="wrx-primary wrx-strat-apply"
                          onClick={() =>
                            applyStrategyToMine(
                              item.id,
                              item.buckets,
                              item.schedule.hours ?? 4,
                              item.schedule.cadence ?? 1,
                              item.schedule.rounds ?? 8,
                              item.name,
                            )
                          }
                        >
                          Apply in Mine
                        </button>
                        <div className="wrx-strat-icons">
                          <button
                            type="button"
                            className="wrx-icon-btn"
                            aria-label={`Share ${item.name}`}
                            title="Share curve link"
                            onClick={() => shareCurve(item.buckets, item.id)}
                          >
                            {copiedId === item.id ? (
                              <Check size={14} aria-hidden="true" />
                            ) : (
                              <ShareNetworkIcon />
                            )}
                          </button>
                          <button
                            type="button"
                            className="wrx-icon-btn"
                            disabled={busy}
                            aria-label={`Edit ${item.name} in Builder`}
                            title="Edit in Builder"
                            onClick={() => selectCardForBuilder(item, true)}
                          >
                            <Pencil size={13} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            className="wrx-icon-btn"
                            aria-label={`Automate ${item.name}`}
                            title="Launch mining task"
                            onClick={() => onLaunchTask(item.id, item.buckets)}
                          >
                            <Zap size={14} aria-hidden="true" />
                          </button>
                          {item.isSaved && (
                            <button
                              type="button"
                              className="wrx-icon-btn"
                              aria-label={`Delete ${item.name}`}
                              title={`Delete ${item.name}`}
                              disabled={busy}
                              onClick={() => void onDeleteStrategy(item.id)}
                            >
                              <Trash2 size={14} aria-hidden="true" />
                            </button>
                          )}
                          <button
                            type="button"
                            className="wrx-icon-btn"
                            aria-label={`Export ${item.name}`}
                            title="Export JSON"
                            onClick={() => downloadStrategyJson(item)}
                          >
                            <Download size={14} aria-hidden="true" />
                          </button>
                        </div>
                      </div>
                    </article>
                  );
                })}
              </div>
            )
          ) : (
            <div className="wrx-card wrx-portfolio-records wrx-compare-wrap">
              <div className="wrx-strat-compare-head">
                <button
                  type="button"
                  className="wrx-mini-link"
                  onClick={() => setCompareOpen(false)}
                >
                  ← Back to strategies
                </button>
                <span className="wrx-proto-muted">
                  {chosenItems.length} selected
                </span>
              </div>

              {chosenItems.length >= 2 &&
                !chosenItems.every(
                  (x) =>
                    JSON.stringify({
                      utc: x.utcWindows,
                      cond: x.conditions,
                    }) ===
                    JSON.stringify({
                      utc: chosenItems[0].utcWindows,
                      cond: chosenItems[0].conditions,
                    }),
                ) && (
                  <p role="status" className="wrx-note">
                    Strategies with UTC windows or entry filters simulate only
                    matching rounds; unfiltered baselines may cover different
                    round counts.
                  </p>
                )}

              {overlaySims.length >= 2 &&
                (() => {
                  const bestHit = Math.max(
                    ...overlaySims.map((o) => o.sim.exactHitPct),
                  );
                  const bestRet = Math.max(
                    ...overlaySims.map((o) => o.sim.retainedPct),
                  );
                  const bestEff = Math.max(
                    ...overlaySims.map((o) => o.sim.satPer001Sol ?? 0),
                  );
                  const bestNet = Math.max(
                    ...overlaySims.map(
                      (o) => Number(BigInt(o.sim.netSolLamports)) / 1e9,
                    ),
                  );
                  return (
                    <div
                      className="wrx-compare-winners"
                      role="region"
                      aria-label="Side-by-side simulation winners"
                    >
                      <div className="wrx-compare-winners-head">
                        <h4>Comparison Winner Matrix</h4>
                        <span className="wrx-proto-muted">
                          {overlaySims[0].sim.rounds}r · {replaySol} SOL/r
                        </span>
                      </div>
                      <div className="wrx-entry-table-scroll">
                        <table
                          className="wrx-entry-table wrx-compare-table"
                          aria-label="Strategy comparison"
                        >
                          <thead>
                            <tr>
                              <th>Strategy</th>
                              <th title="Share of committed SOL retained after settlement">
                                SOL %
                              </th>
                              <th title="WENSAT mined per 0.01 net SOL spent">
                                WENSAT/0.01
                              </th>
                              <th title="Exact winning range hit rate">
                                Hit %
                              </th>
                              <th title="Cumulative net SOL across simulated rounds">
                                Net SOL
                              </th>
                            </tr>
                          </thead>
                          <tbody>
                            {overlaySims.map((o) => {
                              const netSol =
                                Number(BigInt(o.sim.netSolLamports)) / 1e9;
                              const eff = o.sim.satPer001Sol ?? 0;
                              const winRet =
                                Math.abs(o.sim.retainedPct - bestRet) < 1e-6;
                              const winEff =
                                bestEff > 0 && Math.abs(eff - bestEff) < 1e-6;
                              const winHit =
                                Math.abs(o.sim.exactHitPct - bestHit) < 1e-6;
                              const winNet = Math.abs(netSol - bestNet) < 1e-6;
                              return (
                                <tr key={o.id}>
                                  <th scope="row">
                                    <span className="wrx-compare-strat-name">
                                      <i
                                        style={{ background: o.color }}
                                        aria-hidden="true"
                                      />
                                      {o.name}
                                    </span>
                                  </th>
                                  <td
                                    className={winRet ? "is-winner" : undefined}
                                  >
                                    {o.sim.retainedPct.toFixed(1)}%
                                  </td>
                                  <td
                                    className={winEff ? "is-winner" : undefined}
                                  >
                                    {o.sim.satPer001Sol != null
                                      ? o.sim.satPer001Sol.toFixed(1)
                                      : formatSatHuman(o.sim.estSatAtoms)}
                                  </td>
                                  <td
                                    className={winHit ? "is-winner" : undefined}
                                  >
                                    {o.sim.exactHitPct.toFixed(1)}%
                                  </td>
                                  <td
                                    className={winNet ? "is-winner" : undefined}
                                    title={`${netSol >= 0 ? "+" : "−"}${Math.abs(netSol).toFixed(4)} SOL`}
                                  >
                                    {netSol >= 0 ? "+" : "−"}
                                    {Math.abs(netSol).toFixed(3)}
                                  </td>
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                    </div>
                  );
                })()}

              <div
                className="wrx-compare-diff"
                role="region"
                aria-label="Strategy settings comparison"
              >
                <div className="wrx-compare-cards-row">
                  {chosenItems.map((item, idx) => (
                    <div key={item.id} className="wrx-compare-mini-card">
                      <div className="wrx-compare-mini-head">
                        <span className="wrx-compare-strat-name">
                          <i
                            style={{
                              background:
                                OVERLAY_COLORS[idx % OVERLAY_COLORS.length],
                            }}
                            aria-hidden="true"
                          />
                          <b>{item.name}</b>
                        </span>
                        <button
                          type="button"
                          className="wrx-mini-link"
                          onClick={() =>
                            applyStrategyToMine(
                              item.id,
                              item.buckets,
                              item.schedule.hours ?? 4,
                              item.schedule.cadence ?? 1,
                              item.schedule.rounds ?? 8,
                              item.name,
                            )
                          }
                        >
                          {t("Apply →")}
                        </button>
                      </div>
                      <StrategyMicrobars weightsBps={item.buckets} />
                    </div>
                  ))}
                </div>

                {(() => {
                  const hasUtc = chosenItems.some(
                    (x) => x.utcWindows.length > 0,
                  );
                  const hasCond = chosenItems.some(
                    (x) => x.conditions.length > 0,
                  );
                  const hasRules = chosenItems.some((x) => x.rules.length > 0);
                  const hasCooldown = chosenItems.some(
                    (x) => (x.schedule.cooldownRounds ?? 0) > 0,
                  );
                  return (
                    <div className="wrx-entry-table-scroll">
                      <table className="wrx-entry-table wrx-compare-table wrx-compare-diff-table">
                        <thead>
                          <tr>
                            <th>{t("Setting")}</th>
                            {chosenItems.map((x) => (
                              <th key={x.id}>{x.name}</th>
                            ))}
                          </tr>
                        </thead>
                        <tbody>
                          <tr>
                            <th scope="row">{t("SOL / round")}</th>
                            {chosenItems.map((x) => (
                              <td key={x.id}>
                                {x.schedule.perRoundSol ?? replaySol} SOL
                              </td>
                            ))}
                          </tr>
                          <tr>
                            <th scope="row">{t("Schedule")}</th>
                            {chosenItems.map((x) => (
                              <td key={x.id}>
                                {x.schedule.rounds ?? 8}r /{" "}
                                {x.schedule.hours ?? 4}h · every{" "}
                                {x.schedule.cadence ?? 1}r
                              </td>
                            ))}
                          </tr>
                          <tr>
                            <th scope="row">{t("Daily cap")}</th>
                            {chosenItems.map((x) => (
                              <td key={x.id}>
                                {x.schedule.maxRoundsPerUtcDay ?? 24}r / UTC day
                              </td>
                            ))}
                          </tr>
                          {hasUtc && (
                            <tr>
                              <th scope="row">UTC sessions</th>
                              {chosenItems.map((x) => (
                                <td key={x.id}>
                                  {formatUtcWindowsSummary(x.utcWindows)}
                                </td>
                              ))}
                            </tr>
                          )}
                          {hasRules && (
                            <tr>
                              <th scope="row">Curve rules</th>
                              {chosenItems.map((x) => (
                                <td key={x.id}>
                                  {x.rules.length
                                    ? x.rules
                                        .map((r) =>
                                          (r.when ?? [])
                                            .map(formatConditionShort)
                                            .join(" & "),
                                        )
                                        .join(" · ")
                                    : "Fixed curve"}
                                </td>
                              ))}
                            </tr>
                          )}
                          {hasCond && (
                            <tr>
                              <th scope="row">Entry filters</th>
                              {chosenItems.map((x) => (
                                <td key={x.id}>
                                  {x.conditions.length
                                    ? x.conditions
                                        .map(formatConditionShort)
                                        .join(" & ")
                                    : "None"}
                                </td>
                              ))}
                            </tr>
                          )}
                          {hasCooldown && (
                            <tr>
                              <th scope="row">Cooldown</th>
                              {chosenItems.map((x) => (
                                <td key={x.id}>
                                  {(x.schedule.cooldownRounds ?? 0) > 0
                                    ? `${x.schedule.cooldownRounds}r`
                                    : "None"}
                                </td>
                              ))}
                            </tr>
                          )}
                        </tbody>
                      </table>
                    </div>
                  );
                })()}

                <details className="wrx-compare-json">
                  <summary>Inspect raw JSON</summary>
                  <div className="wrx-compare-json-grid">
                    {chosenItems.map((item) => (
                      <pre key={item.id} aria-label={`${item.name} JSON`}>
                        {JSON.stringify(
                          {
                            name: item.name,
                            bucketsBps: item.buckets,
                            schedule: item.schedule,
                            utcWindows: item.utcWindows,
                            conditions: item.conditions,
                            rules: item.rules,
                          },
                          null,
                          2,
                        )}
                      </pre>
                    ))}
                  </div>
                </details>
              </div>
            </div>
          )}

          {error && (
            <p role="alert" className="wrx-error">
              {error}
            </p>
          )}
          {notice && (
            <p role="status" className="wrx-toast">
              {notice}
            </p>
          )}
        </div>

        {/* RIGHT COLUMN: Visual Strategy Builder & Rule-Aware Backtest Lab */}
        {tab !== "pipeline" && (
          <aside
            className="wrx-card wrx-strat-right mine-strat-right"
            aria-label="Interactive Strategy Builder"
          >
            <header className="wrx-strat-lab-head">
              <div className="wrx-strat-lab-title">
                <input
                  ref={nameInputRef}
                  type="text"
                  className="wrx-builder-name-input"
                  aria-label="Strategy name"
                  maxLength={60}
                  value={builderName}
                  onChange={(e) => setDraftName(e.target.value)}
                  placeholder="Strategy name"
                />
                {isBuilderModified && (
                  <button
                    type="button"
                    className="wrx-mini-link"
                    onClick={resetBuilder}
                  >
                    Reset
                  </button>
                )}
              </div>
            </header>

            <div className="wrx-strat-lab-body">
              <div
                className="wrx-strat-builder-tabs"
                role="tablist"
                aria-label="Builder mode"
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={labTab === "curve"}
                  onClick={() => setLabTab("curve")}
                >
                  Curve
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={labTab === "rules"}
                  title="Backtested live here & saved for 24/7 automation · Apply loads curve & schedule to /mine"
                  onClick={() => setLabTab("rules")}
                >
                  Rules{activeRuleCount > 0 ? ` (${activeRuleCount})` : ""}
                </button>
                <span
                  className="wrx-strat-sched-pill"
                  title={`${activeRounds} rounds · every ${activeCadence}r · ${activeHours}h window`}
                >
                  {activeRounds}r ·{" "}
                  {activeCadence > 1 ? `every ${activeCadence}r · ` : ""}
                  {(Math.max(0.05, replaySol) * activeRounds).toFixed(2)} SOL
                </span>
              </div>

              {labTab === "curve" ? (
                <>
                  <div
                    className="wrx-strat-morph-bar"
                    role="group"
                    aria-label="Quick curve shapes"
                  >
                    {(
                      [
                        ["center", "Center+"],
                        ["bull", "Bull ↑"],
                        ["bear", "Bear ↓"],
                        ["widen", "Widen"],
                        ["flat", "Flat"],
                      ] as const
                    ).map(([morphMode, label]) => (
                      <button
                        key={morphMode}
                        type="button"
                        className="wrx-strat-morph-chip"
                        onClick={() =>
                          setTweakedWeights((prev) =>
                            morphCurveWeights(
                              prev ?? activeLabWeights,
                              morphMode,
                            ),
                          )
                        }
                      >
                        {label}
                      </button>
                    ))}
                  </div>

                  <StrategyMicrobars
                    weightsBps={activeLabWeights}
                    interactive={true}
                    onChangeWeights={(next) => setTweakedWeights(next)}
                  />

                  <div className="wrx-strat-sol-bar">
                    <span>SOL / round</span>
                    <div className="wrx-strat-sol-controls">
                      <div
                        className="wrx-proto-toggle wrx-side-mini-toggle"
                        role="group"
                        aria-label="Simulated SOL per round"
                      >
                        {REPLAY_SOL_CHIPS.map((v) => (
                          <button
                            key={v}
                            type="button"
                            aria-pressed={Math.abs(replaySol - v) < 1e-6}
                            onClick={() => {
                              setReplaySol(v);
                              setDraftSolInput(String(v));
                              setHoverReplayIdx(null);
                            }}
                          >
                            {v}
                          </button>
                        ))}
                      </div>
                      <input
                        type="number"
                        min={0.05}
                        max={1000}
                        step={0.05}
                        className="wrx-builder-num-input"
                        aria-label="Custom SOL per round"
                        value={draftSolInput}
                        onChange={(ev) => {
                          const rawVal = ev.target.value;
                          setDraftSolInput(rawVal);
                          const parsed = Number(rawVal);
                          if (
                            Number.isFinite(parsed) &&
                            parsed >= 0.05 &&
                            parsed <= 1000
                          ) {
                            setReplaySol(parsed);
                          }
                        }}
                        onBlur={() =>
                          setDraftSolInput(
                            String(
                              Number(Math.max(0.05, replaySol).toFixed(4)),
                            ),
                          )
                        }
                      />
                    </div>
                  </div>

                  <div className="wrx-strat-sched-strip">
                    <div className="wrx-strat-sol-bar">
                      <span>Rounds</span>
                      <div
                        className="wrx-proto-toggle wrx-side-mini-toggle"
                        role="group"
                        aria-label="Rounds count"
                      >
                        {ROUNDS_CHIPS.map((r) => (
                          <button
                            key={r}
                            type="button"
                            aria-pressed={activeRounds === r}
                            onClick={() => setDraftRounds(r)}
                          >
                            {r}r
                          </button>
                        ))}
                      </div>
                    </div>
                    <div className="wrx-strat-sol-bar">
                      <span>Every</span>
                      <div
                        className="wrx-proto-toggle wrx-side-mini-toggle"
                        role="group"
                        aria-label="Round cadence"
                      >
                        {CADENCE_CHIPS.map((c) => (
                          <button
                            key={c}
                            type="button"
                            aria-pressed={activeCadence === c}
                            onClick={() => setDraftCadence(c)}
                          >
                            {c}r
                          </button>
                        ))}
                      </div>
                    </div>
                  </div>
                </>
              ) : (
                <div className="wrx-strat-rules-pane">
                  <div className="wrx-rule-scope-note">
                    Backtested live &amp; saved for 24/7 automation · Apply
                    loads base curve &amp; schedule to /mine.
                  </div>
                  <div className="wrx-rule-section">
                    <div className="wrx-rule-sec-head">
                      <span>UTC Sessions</span>
                      <em>{formatUtcWindowsSummary(activeUtcWindows)}</em>
                    </div>
                    <div
                      className="wrx-rule-chip-row"
                      role="group"
                      aria-label="UTC trading sessions"
                    >
                      <button
                        type="button"
                        className="wrx-rule-chip"
                        aria-pressed={activeUtcWindows.length === 0}
                        onClick={() => setDraftUtcWindows([])}
                      >
                        All 24h
                      </button>
                      {UTC_SESSION_PRESETS.map((sess) => {
                        const on = activeUtcWindows.some(
                          (w) =>
                            w.startMinute === sess.startMinute &&
                            w.endMinute === sess.endMinute,
                        );
                        return (
                          <button
                            key={sess.key}
                            type="button"
                            className="wrx-rule-chip"
                            aria-pressed={on}
                            onClick={() => {
                              const next = on
                                ? activeUtcWindows.filter(
                                    (w) =>
                                      !(
                                        w.startMinute === sess.startMinute &&
                                        w.endMinute === sess.endMinute
                                      ),
                                  )
                                : [
                                    ...activeUtcWindows,
                                    {
                                      startMinute: sess.startMinute,
                                      endMinute: sess.endMinute,
                                    },
                                  ].sort(
                                    (a, b) => a.startMinute - b.startMinute,
                                  );
                              setDraftUtcWindows(next);
                            }}
                          >
                            {sess.label}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  <div className="wrx-rule-section">
                    <div className="wrx-rule-sec-head">
                      <span>Conditional Switching</span>
                      <em>{activeRules.length}/4 rules</em>
                    </div>
                    <div className="wrx-rule-chip-row">
                      {RULE_QUICK_PRESETS.map((p) => (
                        <button
                          key={p.label}
                          type="button"
                          className="wrx-rule-chip"
                          disabled={activeRules.length >= 4}
                          onClick={() =>
                            setDraftRules([
                              ...activeRules,
                              {
                                when: p.when.map((c) => ({ ...c })),
                                weightsBps: [...p.weightsBps],
                              },
                            ])
                          }
                        >
                          {p.label}
                        </button>
                      ))}
                    </div>
                    {activeRules.length > 0 && (
                      <div className="wrx-rule-list">
                        {activeRules.map((rule, rIdx) => {
                          const cond: StrategyCondition = rule.when?.[0] ?? {
                            metric: "realizedVolBps",
                            lookbackMinutes: 60,
                            operator: "lte",
                            valueBps: 10,
                          };
                          const curCurveIdx = RULE_TARGET_CURVES.findIndex(
                            (c) =>
                              c.weightsBps.every(
                                (v, k) => v === rule.weightsBps[k],
                              ),
                          );
                          const updateCond = (
                            patch: Partial<StrategyCondition>,
                          ) => {
                            const next = activeRules.map((item, idx) =>
                              idx === rIdx
                                ? { ...item, when: [{ ...cond, ...patch }] }
                                : item,
                            );
                            setDraftRules(next);
                          };
                          return (
                            <div key={rIdx} className="wrx-rule-row">
                              <select
                                aria-label={`Rule ${rIdx + 1} metric`}
                                value={cond.metric}
                                onChange={(e) =>
                                  updateCond({
                                    metric: e.target.value,
                                    valueBps:
                                      e.target.value === "realizedVolBps" &&
                                      Number(cond.valueBps) < 0
                                        ? 8
                                        : cond.valueBps,
                                  })
                                }
                              >
                                <option value="realizedVolBps">Vol</option>
                                <option value="returnBps">Ret</option>
                              </select>
                              <select
                                aria-label={`Rule ${rIdx + 1} lookback`}
                                value={cond.lookbackMinutes}
                                onChange={(e) =>
                                  updateCond({
                                    lookbackMinutes: Number(e.target.value),
                                  })
                                }
                              >
                                {[30, 60, 240, 720, 1440].map((m) => (
                                  <option key={m} value={m}>
                                    {m < 60 ? `${m}m` : `${m / 60}h`}
                                  </option>
                                ))}
                              </select>
                              <select
                                aria-label={`Rule ${rIdx + 1} operator`}
                                value={cond.operator}
                                onChange={(e) =>
                                  updateCond({ operator: e.target.value })
                                }
                              >
                                <option value="lte">≤</option>
                                <option value="gte">≥</option>
                              </select>
                              <input
                                type="number"
                                aria-label={`Rule ${rIdx + 1} threshold bps`}
                                className="wrx-builder-num-input"
                                value={cond.valueBps}
                                onChange={(e) => {
                                  const n = Math.trunc(
                                    Number(e.target.value || "0"),
                                  );
                                  if (Number.isFinite(n)) {
                                    updateCond({
                                      valueBps:
                                        cond.metric === "realizedVolBps"
                                          ? Math.max(0, n)
                                          : n,
                                    });
                                  }
                                }}
                              />
                              <select
                                aria-label={`Rule ${rIdx + 1} target curve`}
                                value={
                                  curCurveIdx >= 0
                                    ? String(curCurveIdx)
                                    : "custom"
                                }
                                onChange={(e) => {
                                  const idxNum = Number(e.target.value);
                                  const nextW =
                                    Number.isInteger(idxNum) &&
                                    RULE_TARGET_CURVES[idxNum]
                                      ? [
                                          ...RULE_TARGET_CURVES[idxNum]
                                            .weightsBps,
                                        ]
                                      : [...activeLabWeights];
                                  setDraftRules(
                                    activeRules.map((item, idx) =>
                                      idx === rIdx
                                        ? { ...item, weightsBps: nextW }
                                        : item,
                                    ),
                                  );
                                }}
                              >
                                {RULE_TARGET_CURVES.map((c, idx) => (
                                  <option key={c.label} value={String(idx)}>
                                    → {c.label}
                                  </option>
                                ))}
                                {curCurveIdx < 0 && (
                                  <option value="custom">→ Custom</option>
                                )}
                              </select>
                              <button
                                type="button"
                                className="wrx-rule-rm"
                                aria-label={`Remove rule ${rIdx + 1}`}
                                onClick={() =>
                                  setDraftRules(
                                    activeRules.filter(
                                      (_, idx) => idx !== rIdx,
                                    ),
                                  )
                                }
                              >
                                ×
                              </button>
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>

                  <div className="wrx-rule-section">
                    <div className="wrx-rule-sec-head">
                      <span>Entry Filters</span>
                      <em>
                        {activeConditions.length
                          ? `${activeConditions.length} active`
                          : "All rounds"}
                      </em>
                    </div>
                    <div className="wrx-rule-chip-row">
                      {FILTER_QUICK_PRESETS.map((f) => {
                        const on = activeConditions.some((c) =>
                          sameCondition(c, f.condition),
                        );
                        return (
                          <button
                            key={f.label}
                            type="button"
                            className="wrx-rule-chip"
                            aria-pressed={on}
                            onClick={() => {
                              const next = on
                                ? activeConditions.filter(
                                    (c) => !sameCondition(c, f.condition),
                                  )
                                : [...activeConditions, { ...f.condition }];
                              setDraftConditions(next);
                            }}
                          >
                            {f.label}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  <div className="wrx-rule-section">
                    <div className="wrx-rule-sec-head">
                      <span>Schedule &amp; Caps</span>
                      <em>
                        Max{" "}
                        {(Math.max(0.05, replaySol) * activeRounds).toFixed(2)}{" "}
                        SOL
                      </em>
                    </div>
                    <div className="wrx-rule-caps-grid">
                      <label>
                        <span>Max rounds</span>
                        <input
                          type="number"
                          min={1}
                          max={4320}
                          value={activeRounds}
                          onChange={(e) => {
                            const n = Math.max(
                              1,
                              Math.min(
                                4320,
                                Math.round(Number(e.target.value || "1")),
                              ),
                            );
                            if (Number.isFinite(n)) setDraftRounds(n);
                          }}
                        />
                      </label>
                      <label>
                        <span>Window</span>
                        <select
                          value={activeHours}
                          onChange={(e) =>
                            setDraftHours(Number(e.target.value))
                          }
                        >
                          {Array.from(new Set([...HOURS_CHIPS, activeHours]))
                            .sort((a, b) => a - b)
                            .map((hrs) => (
                              <option key={hrs} value={hrs}>
                                {hrs >= 24
                                  ? `${Math.round(hrs / 24)}d`
                                  : `${hrs}h`}
                              </option>
                            ))}
                        </select>
                      </label>
                      <label>
                        <span>Daily cap</span>
                        <select
                          value={activeDailyMax}
                          onChange={(e) =>
                            setDraftDailyMax(Number(e.target.value))
                          }
                        >
                          {Array.from(
                            new Set([...DAILY_CAP_CHIPS, activeDailyMax]),
                          )
                            .sort((a, b) => a - b)
                            .map((cap) => (
                              <option key={cap} value={cap}>
                                {cap}r/d
                              </option>
                            ))}
                        </select>
                      </label>
                      <label>
                        <span>Cooldown</span>
                        <select
                          value={activeCooldown}
                          onChange={(e) =>
                            setDraftCooldown(Number(e.target.value))
                          }
                        >
                          {COOLDOWN_CHIPS.map((cd) => (
                            <option key={cd} value={cd}>
                              {cd === 0 ? "None" : `${cd}r`}
                            </option>
                          ))}
                        </select>
                      </label>
                    </div>
                  </div>
                </div>
              )}

              {!focusedSim || focusedSim.rounds === 0 ? (
                <p className="wrx-muted-line">
                  {activeUtcWindows.length > 0 || activeConditions.length > 0
                    ? "No settled rounds match your active UTC / Entry filters."
                    : "Settled rounds required to simulate this strategy."}
                </p>
              ) : (
                <>
                  {onCompareExecution && (
                    <button
                      type="button"
                      className="wrx-tag-chip is-xs"
                      onClick={() =>
                        onCompareExecution(
                          builderName +
                            " · " +
                            (replayWindow === "all"
                              ? "All history"
                              : replayWindow),
                          new Map(
                            focusedSim.outcomes.map((o) => [
                              Number(o.slot),
                              o.retPct,
                            ]),
                          ),
                        )
                      }
                    >
                      Compare with wallet results
                    </button>
                  )}
                  {(() => {
                    const wideRet =
                      wideActiveSim && wideActiveSim.rounds > 0
                        ? wideActiveSim.retainedPct
                        : null;
                    const edgePct =
                      wideRet !== null
                        ? focusedSim.retainedPct - wideRet
                        : null;
                    return (
                      <div className="wrx-strat-lab-kpis">
                        <div
                          className="wrx-proto-kpi"
                          title="Share of committed SOL returned after settlement (90% miss floor)"
                        >
                          <span>SOL ret.</span>
                          <b>{focusedSim.retainedPct.toFixed(1)}%</b>
                        </div>
                        <div
                          className="wrx-proto-kpi"
                          title="WENSAT mined per 0.01 net SOL spent"
                        >
                          <span>WENSAT</span>
                          <b className="wrx-lb-pos">
                            {focusedSim.satPer001Sol != null
                              ? focusedSim.satPer001Sol.toFixed(1)
                              : formatSatHuman(focusedSim.estSatAtoms)}
                          </b>
                        </div>
                        <div
                          className="wrx-proto-kpi"
                          title={`Exact winning range hit rate${(focusedSim.skippedRounds ?? 0) > 0 ? ` (${focusedSim.rounds} matching rounds)` : ""}`}
                        >
                          <span>Hit %</span>
                          <b>{focusedSim.exactHitPct.toFixed(1)}%</b>
                        </div>
                        <div
                          className="wrx-proto-kpi"
                          title="SOL retention edge compared to Balanced Wide (20% each)"
                        >
                          <span>vs Wide</span>
                          <b
                            className={
                              edgePct !== null && edgePct >= 0.05
                                ? "wrx-lb-pos"
                                : edgePct !== null && edgePct <= -0.05
                                  ? "wrx-lb-neg"
                                  : undefined
                            }
                          >
                            {edgePct !== null
                              ? `${edgePct >= 0 ? "+" : "−"}${Math.abs(edgePct).toFixed(2)}%`
                              : "—"}
                          </b>
                        </div>
                      </div>
                    );
                  })()}

                  {focusedSim.cumSeries.length > 1 &&
                    (() => {
                      const pts = focusedSim.cumSeries;
                      const base = wideActiveSim?.cumSeries ?? [];
                      const isOverlay = overlaySims.length >= 2;
                      const getYVal = (
                        idx: number,
                        seriesPts: typeof pts,
                        basePts: typeof pts,
                      ) => {
                        const p = seriesPts[idx];
                        if (!p) return 0;
                        if (chartMode === "sat") return p.cumSat ?? 0;
                        if (chartMode === "edge") {
                          const bm =
                            basePts.find((b) => b.slot === p.slot) ??
                            basePts[idx];
                          return bm ? p.cumNetSol - bm.cumNetSol : p.cumNetSol;
                        }
                        return p.cumNetSol;
                      };
                      const yVals = pts.map((_, i) => getYVal(i, pts, base));
                      const baseYVals =
                        base.length === pts.length
                          ? pts.map((_, i) =>
                              chartMode === "sat"
                                ? (base[i].cumSat ?? 0)
                                : chartMode === "edge"
                                  ? 0
                                  : base[i].cumNetSol,
                            )
                          : [];
                      const overlayYVals = isOverlay
                        ? overlaySims.flatMap((o) =>
                            o.sim.cumSeries.map((_, i) =>
                              getYVal(i, o.sim.cumSeries, base),
                            ),
                          )
                        : [];
                      const allVals = [
                        0,
                        ...yVals,
                        ...baseYVals,
                        ...overlayYVals,
                      ];
                      const minV = Math.min(...allVals);
                      const maxV = Math.max(...allVals);
                      const span = Math.max(0.0001, maxV - minV);
                      const W = 330;
                      const H = 86;
                      const padL = 6;
                      const padR = 6;
                      const padT = 8;
                      const padB = 16;
                      const plotW = W - padL - padR;
                      const plotH = H - padT - padB;
                      const stepX = plotW / (pts.length - 1);
                      const toY = (v: number) =>
                        padT + plotH - ((v - minV) / span) * plotH;
                      const zeroY = toY(0);
                      const stratCoords = pts.map((p, i) => ({
                        x: padL + i * stepX,
                        y: toY(yVals[i]),
                        v: yVals[i],
                        slot: p.slot,
                      }));
                      const baseCoords = baseYVals.map((v, i) => ({
                        x: padL + i * stepX,
                        y: toY(v),
                        v,
                      }));
                      const stratPath = stratCoords
                        .map(
                          (c, i) =>
                            `${i === 0 ? "M" : "L"}${c.x.toFixed(1)},${c.y.toFixed(1)}`,
                        )
                        .join(" ");
                      const refY = chartMode === "edge" ? zeroY : padT + plotH;
                      const stratAreaPath = `${stratPath} L${stratCoords[stratCoords.length - 1].x.toFixed(1)},${refY.toFixed(1)} L${stratCoords[0].x.toFixed(1)},${refY.toFixed(1)} Z`;
                      const baseLine = baseCoords
                        .map((c) => `${c.x.toFixed(1)},${c.y.toFixed(1)}`)
                        .join(" ");
                      const lastVal = yVals[yVals.length - 1] ?? 0;
                      const isPosOutcome = chartMode === "sat" || lastVal >= 0;
                      const activeIdx =
                        hoverReplayIdx !== null &&
                        hoverReplayIdx >= 0 &&
                        hoverReplayIdx < pts.length
                          ? hoverReplayIdx
                          : null;
                      const hoveredPt =
                        activeIdx !== null ? stratCoords[activeIdx] : null;
                      const fmtChartVal = (v: number) =>
                        chartMode === "sat"
                          ? `${v.toFixed(1)} WENSAT`
                          : `${v >= 0 ? "+" : "−"}${Math.abs(v).toFixed(3)} SOL`;

                      return (
                        <div className="wrx-strat-replay-chart">
                          <div className="wrx-strat-replay-legend">
                            <div
                              className="wrx-proto-toggle wrx-side-mini-toggle"
                              role="group"
                              aria-label="Backtest chart view"
                            >
                              {(
                                [
                                  ["edge", "Edge"],
                                  ["sat", "WENSAT"],
                                  ["net", "Net SOL"],
                                ] as const
                              ).map(([m, lbl]) => (
                                <button
                                  key={m}
                                  type="button"
                                  aria-pressed={chartMode === m}
                                  onClick={() => setChartMode(m)}
                                >
                                  {lbl}
                                </button>
                              ))}
                            </div>
                            <span className="wrx-strat-replay-readout">
                              {hoveredPt && (
                                <span className="wrx-strat-replay-slot">
                                  #{hoveredPt.slot}
                                </span>
                              )}
                              <b
                                className={
                                  hoveredPt
                                    ? chartMode === "sat" || hoveredPt.v >= 0
                                      ? "wrx-lb-pos"
                                      : "wrx-lb-neg"
                                    : isPosOutcome
                                      ? "wrx-lb-pos"
                                      : "wrx-lb-neg"
                                }
                              >
                                {fmtChartVal(hoveredPt ? hoveredPt.v : lastVal)}
                              </b>
                            </span>
                          </div>
                          <svg
                            className="wrx-asset-svg wrx-interactive-svg"
                            viewBox={`0 0 ${W} ${H}`}
                            role="img"
                            aria-label="Strategy backtest chart"
                            onMouseLeave={() => setHoverReplayIdx(null)}
                            onMouseMove={(ev) => {
                              const rect =
                                ev.currentTarget.getBoundingClientRect();
                              const frac = Math.max(
                                0,
                                Math.min(
                                  1,
                                  (ev.clientX - rect.left) /
                                    Math.max(1, rect.width),
                                ),
                              );
                              setHoverReplayIdx(
                                Math.round(frac * (pts.length - 1)),
                              );
                            }}
                          >
                            <defs>
                              <linearGradient
                                id="wrxStratSimStroke"
                                x1="0%"
                                y1="0%"
                                x2="100%"
                                y2="0%"
                              >
                                <stop
                                  offset="0%"
                                  stopColor="var(--mine-w2-violet)"
                                />
                                <stop
                                  offset="50%"
                                  stopColor="var(--mine-w2-sky)"
                                />
                                <stop
                                  offset="100%"
                                  stopColor={
                                    isPosOutcome
                                      ? "var(--wt-ok)"
                                      : "var(--wt-coral)"
                                  }
                                />
                              </linearGradient>
                              <linearGradient
                                id="wrxStratSimArea"
                                x1="0%"
                                y1="0%"
                                x2="0%"
                                y2="100%"
                              >
                                <stop
                                  offset="0%"
                                  stopColor={
                                    isPosOutcome
                                      ? "var(--wt-ok)"
                                      : "var(--wt-coral)"
                                  }
                                  stopOpacity="0.22"
                                />
                                <stop
                                  offset="100%"
                                  stopColor="var(--mine-w2-sky)"
                                  stopOpacity="0"
                                />
                              </linearGradient>
                            </defs>
                            {chartMode !== "sat" && (
                              <line
                                x1={padL}
                                y1={zeroY}
                                x2={W - padR}
                                y2={zeroY}
                                stroke="var(--wt-muted)"
                                strokeWidth="1"
                                strokeDasharray="3 3"
                                opacity="0.45"
                              />
                            )}
                            {!isOverlay && (
                              <path
                                d={stratAreaPath}
                                fill="url(#wrxStratSimArea)"
                              />
                            )}
                            {chartMode !== "edge" && baseLine && (
                              <polyline
                                fill="none"
                                stroke="var(--wt-muted)"
                                strokeWidth="1.2"
                                strokeDasharray="4 3"
                                opacity="0.55"
                                points={baseLine}
                              />
                            )}
                            {isOverlay ? (
                              overlaySims
                                .filter((o) => o.sim.cumSeries.length >= 2)
                                .map((o) => {
                                  const oStepX =
                                    plotW /
                                    Math.max(1, o.sim.cumSeries.length - 1);
                                  return (
                                    <polyline
                                      key={o.id}
                                      fill="none"
                                      stroke={o.color}
                                      strokeWidth="1.9"
                                      strokeLinecap="round"
                                      strokeLinejoin="round"
                                      points={o.sim.cumSeries
                                        .map(
                                          (_, i) =>
                                            `${(padL + i * oStepX).toFixed(1)},${toY(getYVal(i, o.sim.cumSeries, base)).toFixed(1)}`,
                                        )
                                        .join(" ")}
                                    />
                                  );
                                })
                            ) : (
                              <path
                                d={stratPath}
                                fill="none"
                                stroke="url(#wrxStratSimStroke)"
                                strokeWidth="2.1"
                                strokeLinecap="round"
                                strokeLinejoin="round"
                              />
                            )}
                            {hoveredPt && (
                              <>
                                <line
                                  x1={hoveredPt.x}
                                  y1={padT}
                                  x2={hoveredPt.x}
                                  y2={padT + plotH}
                                  stroke="var(--wt-text)"
                                  strokeWidth="1"
                                  strokeDasharray="2 2"
                                  opacity="0.45"
                                />
                                <circle
                                  cx={hoveredPt.x}
                                  cy={hoveredPt.y}
                                  r="3.4"
                                  fill={
                                    isPosOutcome
                                      ? "var(--wt-ok)"
                                      : "var(--wt-coral)"
                                  }
                                  stroke="var(--wt-surface)"
                                  strokeWidth="1"
                                />
                              </>
                            )}
                            <line
                              x1={padL}
                              y1={padT + plotH}
                              x2={W - padR}
                              y2={padT + plotH}
                              stroke="var(--wt-border)"
                              strokeWidth="1"
                            />
                            <text
                              x={padL}
                              y={H - 3}
                              fill="var(--wt-muted)"
                              fontSize="9"
                            >
                              #{pts[0].slot}
                            </text>
                            <text
                              x={W - padR}
                              y={H - 3}
                              textAnchor="end"
                              fill="var(--wt-muted)"
                              fontSize="9"
                            >
                              #{pts[pts.length - 1].slot}
                            </text>
                          </svg>
                          {isOverlay && (
                            <div className="wrx-overlay-legend">
                              {overlaySims.map((o) => (
                                <span key={o.id}>
                                  <i style={{ background: o.color }} />
                                  {o.name}
                                </span>
                              ))}
                            </div>
                          )}
                        </div>
                      );
                    })()}

                  <div className="wrx-strat-lab-meta">
                    <span>
                      <em>Avg credit</em>
                      <b>{focusedSim.avgCreditPct.toFixed(1)}%</b>
                    </span>
                    <span>
                      <em>Earned</em>
                      <b className="wrx-kpi-btc">
                        {formatBtcHuman(focusedSim.estBtcAtoms)} BTC
                      </b>
                    </span>
                  </div>

                  <div
                    className="wrx-sim-dots"
                    aria-label="Recent round outcomes"
                  >
                    {focusedSim.outcomes.slice(0, 32).map((o) => (
                      <span
                        key={o.slot}
                        className={`wrx-sim-dot is-${o.kind}`}
                        title={`#${o.slot} · ${o.win === null ? "Void" : `Win ${RANGE_LABELS[o.win]}`} · ${o.retPct.toFixed(1)}% SOL back`}
                      >
                        {o.win === null ? "—" : RANGE_LABELS[o.win]}
                      </span>
                    ))}
                  </div>
                </>
              )}
            </div>

            <div className="wrx-composer-foot wrx-strat-lab-foot">
              <button
                type="button"
                className="wrx-primary wrx-desktop-review"
                onClick={() =>
                  applyStrategyToMine(
                    customNew || tweakedWeights
                      ? "custom"
                      : (focusedItem?.id ?? "custom"),
                    activeLabWeights,
                    activeHours,
                    activeCadence,
                    activeRounds,
                    builderName,
                  )
                }
              >
                {t("Apply in Mine")}
              </button>
              <button
                type="button"
                className="wrx-strat-copy-btn"
                disabled={busy}
                onClick={() => void saveFromBuilder()}
              >
                {editingSavedId ? t("Update") : t("Save")}
              </button>
            </div>
          </aside>
        )}
      </div>

      {/* 3. Pinned Bottom Telemetry Bar */}
      <footer
        className="wrx-telemetry-bar wrx-assets-telemetry wrx-strat-telemetry"
        role="region"
        aria-label="Strategies status bar"
      >
        {statusRail ?? (
          <span
            className="wt-status-dot-item"
            title={online ? t("Connected") : t("Offline")}
          >
            <Radio
              size={12}
              strokeWidth={2}
              className={`wt-status-icon ${online ? "is-ok" : "is-warn"}`}
              aria-hidden="true"
            />
            {!online ? (
              <span className="wt-status-dot-alert">{t("Offline")}</span>
            ) : null}
          </span>
        )}
        <span className="wrx-tel-item">{savedItems.length} saved</span>
        <span className="wrx-tel-group-right">
          <span className="wrx-tel-item wrx-tel-hide-md">
            Backtest {rounds.length} rounds
          </span>
          {crowdWinPct !== null && Number.isFinite(crowdWinPct) && (
            <span className="wrx-tel-item">
              Crowd win {crowdWinPct.toFixed(1)}%
            </span>
          )}
          <ShellFooterVersion />
        </span>
      </footer>

      {/* Asset Scope Modal */}
      {showAssetModal && (
        <Dialog
          title={t("Mining markets")}
          className="mine-dialog"
          onClose={() => setShowAssetModal(false)}
        >
          <section
            className="wrx-markets-drawer wrx-assets-modal-drawer"
            aria-label="Select strategy asset"
          >
            <button
              type="button"
              className="wrx-market-row is-active"
              onClick={() => setShowAssetModal(false)}
            >
              <span className="wrx-market-id">
                <img
                  src="/wen/sat-icon-small.svg"
                  width={22}
                  height={22}
                  alt=""
                />
                <span>
                  <b>Satcoin</b>
                  <small>WENSAT · BTC / USD · 10m</small>
                </span>
              </span>
              <span className="wrx-market-price">
                <b>{rounds.length} rounds</b>
                <small>{builtinItems.length} templates</small>
              </span>
            </button>
          </section>
        </Dialog>
      )}

      {/* Import Strategy Modal */}
      {showImportModal && (
        <Dialog
          title={t("Import strategy")}
          className="mine-dialog"
          onClose={() => setShowImportModal(false)}
        >
          <div className="mine-modal-form">
            <div className="mine-field">
              <label htmlFor="mine-strat-import-name">{t("Name")}</label>
              <input
                id="mine-strat-import-name"
                type="text"
                className="mine-modal-input"
                placeholder="Imported curve"
                maxLength={80}
                value={importName}
                onChange={(e) => setImportName(e.target.value)}
              />
            </div>
            <div className="mine-field">
              <div className="wrx-strat-import-head-row">
                <label htmlFor="mine-strat-import-val">
                  Curve link, 5 weights, or JSON
                </label>
                <button
                  type="button"
                  className="wrx-mini-link"
                  onClick={() => importFileRef.current?.click()}
                >
                  Choose JSON file
                </button>
                <input
                  ref={importFileRef}
                  type="file"
                  accept="application/json,.json"
                  hidden
                  onChange={(e) => void handleImportFile(e)}
                />
              </div>
              <textarea
                id="mine-strat-import-val"
                className="mine-modal-input wrx-strat-import-area"
                placeholder="Paste ?curve=10,20,40,20,10, 5 weights, or strategy JSON"
                rows={4}
                value={importInput}
                onChange={(e) => setImportInput(e.target.value)}
              />
            </div>
            {error && (
              <p role="alert" className="wrx-error">
                {error}
              </p>
            )}
            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setShowImportModal(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={busy}
                onClick={() => void handleImport()}
              >
                {t("Import")}
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {/* Suppress unused warnings when optional props are passed solely for Pipeline parity */}
      {walletOwner === "__never__" ? pipelineFallbackItem.name : null}
    </section>
  );
}
export default MineStrategiesPage;
