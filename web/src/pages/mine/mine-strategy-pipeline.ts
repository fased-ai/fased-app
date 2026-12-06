// Shared visual strategy pipeline (DAG) schema, live TA signal evaluator, and zero-lookahead indicator backtester.
// Schema: "wen-strategy-pipeline/1" — 1:1 portable with WEN web app and Fased Go backend dynamic session executor.

import {
  computeBbSqueeze,
  computeSupertrend,
  type OhlcBar,
} from "./mine-chart-pro-tools";

export const PIPELINE_SCHEMA = "wen-strategy-pipeline/1" as const;
const PIPELINES_PREFIX = "wen-strategy-pipelines-v1:";

export type CurvePresetKey =
  "wide" | "center" | "trendUp" | "trendDown" | "tails";
export type RuleBranchKey =
  "squeeze" | "highVol" | "bullish" | "bearish" | "neutral";
export type RulePresetOption = CurvePresetKey | "custom";
export type SessionWindowKey = "all" | "asia" | "london" | "ny";

export interface PipelineThresholds {
  combinator: "or" | "and";
  rsiHigh: number;
  rsiLow: number;
  atrHighBps: number;
}

export interface StrategyPipelineSpec {
  schema: typeof PIPELINE_SCHEMA;
  id: string;
  name: string;
  schedule: {
    durationHours: number;
    everyN: number;
    sessionWindow: SessionWindowKey;
  };
  indicators: {
    emaCross: boolean;
    rsi14: boolean;
    bbSqueeze: boolean;
    supertrend: boolean;
    atr10m: boolean;
    pulseSkew: boolean;
  };
  thresholds: PipelineThresholds;
  rules: Record<RuleBranchKey, RulePresetOption>;
  customWeights?: Partial<Record<RuleBranchKey, number[]>>;
  sizing: {
    perRoundSol: number;
    maxDrawdownSol: number | null;
  };
}

export interface PipelineIndicatorReadings {
  ready: boolean;
  emaTrend: "bull" | "bear" | "flat";
  emaGapBps: number;
  rsi: number;
  bbSqueeze: boolean;
  bbWidthBps: number;
  supertrendDir: -1 | 0 | 1;
  atr10mBps: number;
  pulseSkew: "bull" | "bear" | "balanced";
  isHighVol: boolean;
}

export interface PipelineLiveEval {
  activeBranch: RuleBranchKey;
  presetKey: RulePresetOption;
  recommendedWeights: number[];
  confidence: number;
  triggeredTags: string[];
  readings: PipelineIndicatorReadings;
}

export interface PipelineBacktestRoundInput {
  roundSlot: number | string;
  start?: number;
  openPriceUsd?: number;
  closePriceUsd?: number;
  winningRange?: number | null;
  innerBps?: number;
  outerBps?: number;
  minerSat?: number;
  poolSol?: number;
  exactWinStakeSol?: number;
  totalCreditWeight?: string;
}

export interface PipelineBacktestResult {
  roundsTested: number;
  skippedBySchedule: number;
  stoppedByDrawdown: boolean;
  exactHitPct: number;
  retainedPct: number;
  baselineWideRetainedPct: number;
  netSol: number;
  baselineWideNetSol: number;
  deltaVsWideSol: number;
  estSat: number;
  maxDrawdownSol: number;
  branchCounts: Record<RuleBranchKey, number>;
  equityPoints: Array<{
    slot: string;
    cumNetSol: number;
    wideCumNetSol: number;
    branch: RuleBranchKey;
  }>;
}

export const CURVE_PRESET_BPS: Record<CurvePresetKey, readonly number[]> = {
  wide: [2000, 2000, 2000, 2000, 2000],
  center: [500, 1500, 6000, 1500, 500],
  trendUp: [500, 1000, 1500, 4500, 2500],
  trendDown: [2500, 4500, 1500, 1000, 500],
  tails: [4000, 1000, 0, 1000, 4000],
};

export const RULE_BRANCHES: readonly RuleBranchKey[] = [
  "squeeze",
  "highVol",
  "bullish",
  "bearish",
  "neutral",
];

export const PRESET_KEYS: readonly CurvePresetKey[] = [
  "wide",
  "center",
  "trendUp",
  "trendDown",
  "tails",
];

export const RULE_PRESET_OPTIONS: readonly RulePresetOption[] = [
  ...PRESET_KEYS,
  "custom",
];

export const DEFAULT_THRESHOLDS: Readonly<PipelineThresholds> = Object.freeze({
  combinator: "or",
  rsiHigh: 58,
  rsiLow: 42,
  atrHighBps: 18,
});

export const DEFAULT_PIPELINES: readonly StrategyPipelineSpec[] = [
  {
    schema: PIPELINE_SCHEMA,
    id: "center-core-consensus",
    name: "Center Core Consensus",
    schedule: { durationHours: 4, everyN: 1, sessionWindow: "all" },
    indicators: {
      emaCross: true,
      rsi14: true,
      bbSqueeze: true,
      supertrend: true,
      atr10m: true,
      pulseSkew: false,
    },
    thresholds: { combinator: "and", rsiHigh: 65, rsiLow: 35, atrHighBps: 26 },
    rules: {
      squeeze: "center",
      highVol: "wide",
      bullish: "custom",
      bearish: "custom",
      neutral: "center",
    },
    customWeights: {
      bullish: [0, 1000, 4500, 3500, 1000],
      bearish: [1000, 3500, 4500, 1000, 0],
    },
    sizing: { perRoundSol: 0.2, maxDrawdownSol: null },
  },
  {
    schema: PIPELINE_SCHEMA,
    id: "asia-bb-squeeze-core",
    name: "Asia BB Squeeze Core",
    schedule: { durationHours: 6, everyN: 1, sessionWindow: "asia" },
    indicators: {
      emaCross: false,
      rsi14: true,
      bbSqueeze: true,
      supertrend: false,
      atr10m: true,
      pulseSkew: false,
    },
    thresholds: { combinator: "and", rsiHigh: 64, rsiLow: 36, atrHighBps: 20 },
    rules: {
      squeeze: "center",
      highVol: "wide",
      bullish: "center",
      bearish: "center",
      neutral: "center",
    },
    sizing: { perRoundSol: 0.15, maxDrawdownSol: 0.1 },
  },
  {
    schema: PIPELINE_SCHEMA,
    id: "ny-vol-harvester",
    name: "NY Vol Harvester",
    schedule: { durationHours: 4, everyN: 1, sessionWindow: "ny" },
    indicators: {
      emaCross: true,
      rsi14: true,
      bbSqueeze: true,
      supertrend: true,
      atr10m: true,
      pulseSkew: true,
    },
    thresholds: { combinator: "and", rsiHigh: 62, rsiLow: 38, atrHighBps: 22 },
    rules: {
      squeeze: "center",
      highVol: "wide",
      bullish: "custom",
      bearish: "custom",
      neutral: "center",
    },
    customWeights: {
      bullish: [0, 1500, 4000, 3500, 1000],
      bearish: [1000, 3500, 4000, 1500, 0],
    },
    sizing: { perRoundSol: 0.25, maxDrawdownSol: 0.25 },
  },
];

function safeOwnerKey(owner: string | null | undefined): string {
  const clean = typeof owner === "string" ? owner.trim() : "";
  return /^[A-Za-z0-9_-]{3,64}$/.test(clean) ? clean : "default";
}

function normalizeWeightsBps(
  raw: unknown,
  fallback: readonly number[] = CURVE_PRESET_BPS.wide,
): number[] {
  if (!Array.isArray(raw) || raw.length !== 5) return [...fallback];
  const nums = raw.map((v) =>
    Number.isFinite(Number(v)) ? Math.max(0, Math.round(Number(v))) : 0,
  );
  const sum = nums.reduce((a, b) => a + b, 0);
  if (sum <= 0) return [...fallback];
  const scaled = nums.map((n) => Math.round((n / sum) * 10_000));
  const diff = 10_000 - scaled.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    let maxIdx = 0;
    for (let i = 1; i < 5; i++) if (scaled[i] > scaled[maxIdx]) maxIdx = i;
    scaled[maxIdx] = Math.max(0, scaled[maxIdx] + diff);
  }
  return scaled;
}

export function resolveBranchWeights(
  pipeline: StrategyPipelineSpec,
  branch: RuleBranchKey,
): number[] {
  const safe = sanitizePipeline(pipeline);
  const preset = safe.rules[branch] ?? "wide";
  if (preset === "custom" && Array.isArray(safe.customWeights?.[branch])) {
    return [...safe.customWeights[branch]!];
  }
  if (preset !== "custom") {
    return [...(CURVE_PRESET_BPS[preset] ?? CURVE_PRESET_BPS.wide)];
  }
  return [...CURVE_PRESET_BPS.wide];
}

export function sanitizePipeline(raw: unknown): StrategyPipelineSpec {
  const base = DEFAULT_PIPELINES[0];
  if (!raw || typeof raw !== "object") {
    return structuredClone(base);
  }
  const r = raw as Record<string, unknown>;
  const sched = (r.schedule ?? {}) as Record<string, unknown>;
  const inds = (r.indicators ?? {}) as Record<string, unknown>;
  const rls = (r.rules ?? {}) as Record<string, unknown>;
  const sz = (r.sizing ?? {}) as Record<string, unknown>;
  const rawTh = (r.thresholds ?? {}) as Record<string, unknown>;

  const dur = Number(sched.durationHours);
  const everyN = Number(sched.everyN);
  const sw = sched.sessionWindow;
  const perRoundSol = Number(sz.perRoundSol);
  const maxDd = sz.maxDrawdownSol;

  const pickPreset = (v: unknown, fb: RulePresetOption): RulePresetOption =>
    typeof v === "string" && RULE_PRESET_OPTIONS.includes(v as RulePresetOption)
      ? (v as RulePresetOption)
      : fb;

  const rsiHighRaw = Number(rawTh.rsiHigh);
  const rsiLowRaw = Number(rawTh.rsiLow);
  const atrRaw = Number(rawTh.atrHighBps);
  const rsiHigh = Number.isFinite(rsiHighRaw)
    ? Math.max(51, Math.min(85, Math.round(rsiHighRaw)))
    : DEFAULT_THRESHOLDS.rsiHigh;
  const rsiLow = Number.isFinite(rsiLowRaw)
    ? Math.max(15, Math.min(49, Math.round(rsiLowRaw)))
    : DEFAULT_THRESHOLDS.rsiLow;
  const atrHighBps = Number.isFinite(atrRaw)
    ? Math.max(6, Math.min(60, Math.round(atrRaw)))
    : DEFAULT_THRESHOLDS.atrHighBps;
  const combinator: "or" | "and" = rawTh.combinator === "and" ? "and" : "or";

  const rules: Record<RuleBranchKey, RulePresetOption> = {
    squeeze: pickPreset(rls.squeeze, "center"),
    highVol: pickPreset(rls.highVol, "tails"),
    bullish: pickPreset(rls.bullish, "trendUp"),
    bearish: pickPreset(rls.bearish, "trendDown"),
    neutral: pickPreset(rls.neutral, "wide"),
  };

  const customWeights: Partial<Record<RuleBranchKey, number[]>> = {};
  const rawCustom =
    r.customWeights && typeof r.customWeights === "object"
      ? (r.customWeights as Record<string, unknown>)
      : {};
  for (const b of RULE_BRANCHES) {
    if (Array.isArray(rawCustom[b]) && rawCustom[b].length === 5) {
      customWeights[b] = normalizeWeightsBps(
        rawCustom[b],
        CURVE_PRESET_BPS.wide,
      );
    } else if (rules[b] === "custom") {
      customWeights[b] = [...CURVE_PRESET_BPS.wide];
    }
  }

  return {
    schema: PIPELINE_SCHEMA,
    id:
      typeof r.id === "string" && r.id.trim()
        ? r.id.trim().slice(0, 48)
        : `pipe-${Date.now().toString(36)}`,
    name:
      typeof r.name === "string" && r.name.trim()
        ? r.name.trim().slice(0, 48)
        : "Custom Pipeline",
    schedule: {
      durationHours: Number.isFinite(dur)
        ? Math.max(1, Math.min(24, Math.round(dur)))
        : base.schedule.durationHours,
      everyN: Number.isFinite(everyN)
        ? Math.max(1, Math.min(6, Math.round(everyN)))
        : base.schedule.everyN,
      sessionWindow: (["all", "asia", "london", "ny"] as const).includes(
        sw as SessionWindowKey,
      )
        ? (sw as SessionWindowKey)
        : "all",
    },
    indicators: {
      emaCross: inds.emaCross !== undefined ? Boolean(inds.emaCross) : true,
      rsi14: inds.rsi14 !== undefined ? Boolean(inds.rsi14) : true,
      bbSqueeze: inds.bbSqueeze !== undefined ? Boolean(inds.bbSqueeze) : true,
      supertrend:
        inds.supertrend !== undefined ? Boolean(inds.supertrend) : true,
      atr10m: inds.atr10m !== undefined ? Boolean(inds.atr10m) : true,
      pulseSkew: inds.pulseSkew !== undefined ? Boolean(inds.pulseSkew) : false,
    },
    thresholds: { combinator, rsiHigh, rsiLow, atrHighBps },
    rules,
    ...(Object.keys(customWeights).length > 0 ? { customWeights } : {}),
    sizing: {
      perRoundSol: Number.isFinite(perRoundSol)
        ? Math.max(0.05, Math.min(50, Math.round(perRoundSol * 100) / 100))
        : 0.2,
      maxDrawdownSol:
        maxDd === null || maxDd === 0 || maxDd === undefined
          ? null
          : Number.isFinite(Number(maxDd)) && Number(maxDd) > 0
            ? Math.min(20, Math.round(Number(maxDd) * 1000) / 1000)
            : null,
    },
  };
}

function toBase64Url(str: string): string {
  const bytes = new TextEncoder().encode(str);
  let bin = "";
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function fromBase64Url(token: string): string {
  const norm = token.replace(/-/g, "+").replace(/_/g, "/");
  const padded = norm + "=".repeat((4 - (norm.length % 4)) % 4);
  const bin = atob(padded);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
}

/** Encodes a wen-strategy-pipeline/1 spec into a WEN-compatible compact base64url query token. */
export function encodePipelineShareParam(
  pipeline: StrategyPipelineSpec,
): string {
  const s = sanitizePipeline(pipeline);
  const indMask =
    (s.indicators.emaCross ? 1 : 0) |
    (s.indicators.rsi14 ? 2 : 0) |
    (s.indicators.bbSqueeze ? 4 : 0) |
    (s.indicators.supertrend ? 8 : 0) |
    (s.indicators.atr10m ? 16 : 0) |
    (s.indicators.pulseSkew ? 32 : 0);
  const compact: Record<string, unknown> = {
    v: 1,
    n: s.name,
    s: [s.schedule.durationHours, s.schedule.everyN, s.schedule.sessionWindow],
    i: indMask,
    t: [
      s.thresholds.combinator === "and" ? 1 : 0,
      s.thresholds.rsiHigh,
      s.thresholds.rsiLow,
      s.thresholds.atrHighBps,
    ],
    r: RULE_BRANCHES.map((b) => s.rules[b]),
    z: [s.sizing.perRoundSol, s.sizing.maxDrawdownSol],
  };
  if (s.customWeights && Object.keys(s.customWeights).length > 0) {
    compact.cw = Object.fromEntries(
      Object.entries(s.customWeights).map(([k, w]) => [
        k,
        (w ?? []).map((v) => Math.round(v / 100)),
      ]),
    );
  }
  return toBase64Url(JSON.stringify(compact));
}

/** Decodes a WEN/Fased share token back into a sanitized StrategyPipelineSpec. */
export function decodePipelineShareParam(
  token: string | null | undefined,
): StrategyPipelineSpec | null {
  if (
    typeof token !== "string" ||
    token.length < 4 ||
    token.length > 2048 ||
    !/^[A-Za-z0-9_-]+$/.test(token)
  ) {
    return null;
  }
  try {
    const parsed = JSON.parse(fromBase64Url(token)) as Record<string, unknown>;
    if (!parsed || typeof parsed !== "object") return null;
    if (parsed.schema === PIPELINE_SCHEMA) return sanitizePipeline(parsed);
    if (
      parsed.v !== 1 ||
      !Array.isArray(parsed.s) ||
      !Array.isArray(parsed.r) ||
      parsed.r.length !== 5
    ) {
      return null;
    }
    const mask = Number(parsed.i);
    const rawRules = parsed.r as unknown[];
    const rules = Object.fromEntries(
      RULE_BRANCHES.map((b, idx) => [b, rawRules[idx]]),
    );
    const customWeights: Record<string, number[]> = {};
    if (parsed.cw && typeof parsed.cw === "object") {
      const cwMap = parsed.cw as Record<string, unknown>;
      for (const b of RULE_BRANCHES) {
        if (Array.isArray(cwMap[b]) && (cwMap[b] as unknown[]).length === 5) {
          customWeights[b] = (cwMap[b] as unknown[]).map((pct) =>
            Math.round(Number(pct) * 100),
          );
        }
      }
    }
    const tArr = Array.isArray(parsed.t) ? parsed.t : null;
    const zArr = Array.isArray(parsed.z) ? parsed.z : null;
    return sanitizePipeline({
      schema: PIPELINE_SCHEMA,
      id: `shared-${token.slice(0, 8)}`,
      name: typeof parsed.n === "string" ? parsed.n : "Shared Pipeline",
      schedule: {
        durationHours: parsed.s[0],
        everyN: parsed.s[1],
        sessionWindow: parsed.s[2],
      },
      indicators: {
        emaCross: Boolean(mask & 1),
        rsi14: Boolean(mask & 2),
        bbSqueeze: Boolean(mask & 4),
        supertrend: Boolean(mask & 8),
        atr10m: Boolean(mask & 16),
        pulseSkew: Boolean(mask & 32),
      },
      thresholds: tArr
        ? {
            combinator: tArr[0] === 1 ? "and" : "or",
            rsiHigh: tArr[1],
            rsiLow: tArr[2],
            atrHighBps: tArr[3],
          }
        : DEFAULT_THRESHOLDS,
      rules,
      customWeights,
      sizing: zArr
        ? { perRoundSol: zArr[0], maxDrawdownSol: zArr[1] }
        : undefined,
    });
  } catch {
    return null;
  }
}

/** Extracts an encoded ?pipeline=... payload from a hash route (#mine?pipeline=... or #mine/strategies?pipeline=...). */
export function extractPipelineFromHash(
  hash: string | null | undefined,
): StrategyPipelineSpec | null {
  if (typeof hash !== "string") return null;
  const qIdx = hash.indexOf("?");
  if (qIdx < 0) return null;
  const params = new URLSearchParams(hash.slice(qIdx + 1));
  const raw = params.get("pipeline");
  return raw ? decodePipelineShareParam(raw) : null;
}

export function loadSavedPipelines(
  owner: string | null | undefined,
  storage?: Storage | null,
): StrategyPipelineSpec[] {
  const store =
    storage === undefined
      ? typeof localStorage !== "undefined"
        ? localStorage
        : null
      : storage;
  try {
    const raw = store?.getItem(PIPELINES_PREFIX + safeOwnerKey(owner));
    if (!raw || raw.length > 65_536) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.slice(0, 20).map(sanitizePipeline);
  } catch {
    return [];
  }
}

export function savePipelines(
  owner: string | null | undefined,
  list: readonly StrategyPipelineSpec[],
  storage?: Storage | null,
): void {
  const store =
    storage === undefined
      ? typeof localStorage !== "undefined"
        ? localStorage
        : null
      : storage;
  try {
    const clean = (Array.isArray(list) ? list : [])
      .slice(0, 20)
      .map(sanitizePipeline);
    store?.setItem(
      PIPELINES_PREFIX + safeOwnerKey(owner),
      JSON.stringify(clean),
    );
  } catch {
    // Ignore storage quota
  }
}

export function isInSessionWindow(
  unixSec: number,
  sessionWindow: SessionWindowKey,
): boolean {
  if (!sessionWindow || sessionWindow === "all") return true;
  if (!Number.isFinite(unixSec) || unixSec <= 0) return true;
  const hr = new Date(unixSec * 1000).getUTCHours();
  if (sessionWindow === "asia") return hr >= 0 && hr < 8;
  if (sessionWindow === "london") return hr >= 7 && hr < 16;
  if (sessionWindow === "ny") return hr >= 13 && hr < 22;
  return true;
}

function calcEmaLast(bars: readonly OhlcBar[], period: number): number {
  if (!bars.length) return 0;
  const k = 2 / (period + 1);
  if (bars.length < period || period <= 0) {
    let ema = bars[0].close;
    for (let i = 1; i < bars.length; i++) {
      ema = bars[i].close * k + ema * (1 - k);
    }
    return ema;
  }
  let ema = 0;
  for (let i = 0; i < period; i++) {
    ema += bars[i].close;
  }
  ema /= period;
  for (let i = period; i < bars.length; i++) {
    ema = bars[i].close * k + ema * (1 - k);
  }
  return ema;
}

function calcRsiLast(bars: readonly OhlcBar[], period = 14): number {
  if (bars.length <= period) return 50;
  let gain = 0;
  let loss = 0;
  for (let i = 1; i <= period; i++) {
    const d = bars[i].close - bars[i - 1].close;
    if (d >= 0) gain += d;
    else loss -= d;
  }
  let avgG = gain / period;
  let avgL = loss / period;
  for (let i = period + 1; i < bars.length; i++) {
    const d = bars[i].close - bars[i - 1].close;
    avgG = (avgG * (period - 1) + (d > 0 ? d : 0)) / period;
    avgL = (avgL * (period - 1) + (d < 0 ? -d : 0)) / period;
  }
  if (avgL === 0) return avgG === 0 ? 50 : 100;
  return 100 - 100 / (1 + avgG / avgL);
}

export function evaluatePipelineIndicators(
  bars: readonly OhlcBar[],
  {
    innerBps = 5,
    outerBps = 20,
  }: { innerBps?: number; outerBps?: number } = {},
): PipelineIndicatorReadings {
  if (!Array.isArray(bars) || bars.length < 16) {
    return {
      ready: false,
      emaTrend: "flat",
      emaGapBps: 0,
      rsi: 50,
      bbSqueeze: false,
      bbWidthBps: 0,
      supertrendDir: 0,
      atr10mBps: 0,
      pulseSkew: "balanced",
      isHighVol: false,
    };
  }
  const slice = bars.slice(-96);
  const lastClose = slice[slice.length - 1].close;
  const ema9 = calcEmaLast(slice, 9);
  const ema21 = calcEmaLast(slice, 21);
  const emaGapBps = lastClose > 0 ? ((ema9 - ema21) / lastClose) * 10_000 : 0;
  const emaTrend =
    emaGapBps > 2.5 ? "bull" : emaGapBps < -2.5 ? "bear" : "flat";

  const rsi = Math.round(calcRsiLast(slice, 14) * 10) / 10;
  const sq = computeBbSqueeze(slice, 20, 2, 40);
  const st = computeSupertrend(slice, 10, 3);
  const supertrendDir: -1 | 0 | 1 = st.length ? st[st.length - 1].direction : 0;

  const recent12 = slice.slice(-12);
  let sumAbsMove = 0;
  let upBars = 0;
  let downBars = 0;
  for (const b of recent12) {
    if (b.open > 0) {
      const m = ((b.close - b.open) / b.open) * 10_000;
      sumAbsMove += Math.abs(m);
      if (m > innerBps * 0.6) upBars += 1;
      else if (m < -innerBps * 0.6) downBars += 1;
    }
  }
  const atr10mBps = recent12.length
    ? Math.round((sumAbsMove / recent12.length) * 10) / 10
    : 0;
  const isHighVol = atr10mBps >= outerBps * 0.92;
  const pulseSkew =
    upBars >= downBars + 3
      ? "bull"
      : downBars >= upBars + 3
        ? "bear"
        : "balanced";

  return {
    ready: true,
    emaTrend,
    emaGapBps: Math.round(emaGapBps * 10) / 10,
    rsi,
    bbSqueeze: Boolean(sq.ready && sq.isSqueeze),
    bbWidthBps: sq.widthBps,
    supertrendDir,
    atr10mBps,
    pulseSkew,
    isHighVol,
  };
}

export function evaluatePipelineLive(
  pipeline: StrategyPipelineSpec,
  bars: readonly OhlcBar[],
  opts: { innerBps?: number; outerBps?: number } = {},
): PipelineLiveEval {
  const safe = sanitizePipeline(pipeline);
  const th = safe.thresholds ?? DEFAULT_THRESHOLDS;
  const readings = evaluatePipelineIndicators(bars, opts);
  const ind = safe.indicators;

  let activeBranch: RuleBranchKey = "neutral";
  let bullVotes = 0;
  let bearVotes = 0;
  let activeVotes = 0;
  const triggeredTags: string[] = [];

  if (readings.ready) {
    if (ind.emaCross) {
      activeVotes += 1;
      if (readings.emaTrend === "bull") {
        bullVotes += 1;
        triggeredTags.push("EMA 9>21");
      } else if (readings.emaTrend === "bear") {
        bearVotes += 1;
        triggeredTags.push("EMA 9<21");
      }
    }
    if (ind.rsi14) {
      activeVotes += 1;
      if (readings.rsi >= th.rsiHigh) {
        bullVotes += 1;
        triggeredTags.push(`RSI ${readings.rsi}`);
      } else if (readings.rsi <= th.rsiLow) {
        bearVotes += 1;
        triggeredTags.push(`RSI ${readings.rsi}`);
      }
    }
    if (ind.supertrend) {
      activeVotes += 1;
      if (readings.supertrendDir === 1) {
        bullVotes += 1;
        triggeredTags.push("ST ↑");
      } else if (readings.supertrendDir === -1) {
        bearVotes += 1;
        triggeredTags.push("ST ↓");
      }
    }
    if (ind.pulseSkew) {
      activeVotes += 1;
      if (readings.pulseSkew === "bull") {
        bullVotes += 1;
        triggeredTags.push("Pulse ↑");
      } else if (readings.pulseSkew === "bear") {
        bearVotes += 1;
        triggeredTags.push("Pulse ↓");
      }
    }

    const atrThreshold = th.atrHighBps;
    const isHighVol = readings.atr10mBps >= atrThreshold;
    const isAnd = th.combinator === "and";
    const isBull = isAnd
      ? activeVotes > 0 && bullVotes === activeVotes
      : bullVotes > bearVotes && bullVotes >= 1;
    const isBear = isAnd
      ? activeVotes > 0 && bearVotes === activeVotes
      : bearVotes > bullVotes && bearVotes >= 1;

    if (ind.atr10m && isHighVol) {
      activeBranch = "highVol";
      triggeredTags.unshift(`ATR ${readings.atr10mBps}bps`);
    } else if (ind.bbSqueeze && readings.bbSqueeze) {
      activeBranch = "squeeze";
      triggeredTags.unshift(`BBW ${readings.bbWidthBps}bps`);
    } else if (isBull) {
      activeBranch = "bullish";
    } else if (isBear) {
      activeBranch = "bearish";
    } else {
      activeBranch = "neutral";
    }
  }

  const presetKey = safe.rules[activeBranch] ?? "wide";
  const recommendedWeights = resolveBranchWeights(safe, activeBranch);
  const margin = Math.abs(bullVotes - bearVotes);
  const confidence = !readings.ready
    ? 50
    : activeBranch === "highVol" || activeBranch === "squeeze"
      ? 78
      : activeBranch === "neutral"
        ? 55
        : Math.min(
            92,
            Math.round(58 + (margin / Math.max(1, activeVotes)) * 34),
          );

  return {
    activeBranch,
    presetKey,
    recommendedWeights,
    confidence,
    triggeredTags: triggeredTags.slice(0, 4),
    readings,
  };
}

function scoreRoundWeights(
  weightsBps: readonly number[],
  perRoundSol: number,
  r: PipelineBacktestRoundInput,
) {
  const weights = weightsBps.map((w) => w / 10_000);
  const open = Number(r.openPriceUsd ?? 0);
  const close = Number(r.closePriceUsd ?? 0);
  const inner = Math.max(4, Number(r.innerBps || 5));
  const outer = Math.max(inner * 2, Number(r.outerBps || 20));
  if (
    !Number.isFinite(open) ||
    open <= 0 ||
    !Number.isFinite(close) ||
    close <= 0 ||
    r.winningRange == null
  ) {
    return { ret: 1, exactWeight: 0, credit: 0, sat: 0, voided: true };
  }
  const openP2 = BigInt(Math.round(open * 100));
  const closeP2 = BigInt(Math.round(close * 100));
  const lhs = (closeP2 - openP2) * 10_000n;
  const innerT = BigInt(inner) * openP2;
  const outerT = BigInt(outer) * openP2;
  const win =
    lhs < -outerT
      ? 0
      : lhs < -innerT
        ? 1
        : lhs < innerT
          ? 2
          : lhs < outerT
            ? 3
            : 4;
  const moveBpsExact = Number(lhs) / Number(openP2);
  const bounds = [-outer, -inner, inner, outer];
  let roundRet = 0;
  let roundCredit = 0;
  for (let sel = 0; sel < 5; sel++) {
    const w = weights[sel];
    if (w <= 0) continue;
    const dist = Math.abs(sel - win);
    if (dist === 0) {
      roundRet += w * 0.995;
      roundCredit += w;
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
  let sat = 0;
  const perRoundLamports = BigInt(
    Math.max(10_000_000, Math.round(perRoundSol * 1e9)),
  );
  const myWeight =
    perRoundLamports * BigInt(Math.round(roundCredit * 1_000_000));
  let poolWeight =
    typeof r.totalCreditWeight === "string" &&
    /^[0-9]+$/.test(r.totalCreditWeight)
      ? BigInt(r.totalCreditWeight)
      : 0n;
  if (poolWeight === 0n && typeof r.poolSol === "number" && r.poolSol > 0) {
    const estPoolCredSol =
      typeof r.exactWinStakeSol === "number" && r.exactWinStakeSol > 0
        ? r.exactWinStakeSol
        : r.poolSol * 0.25;
    poolWeight =
      BigInt(Math.max(1, Math.round(estPoolCredSol * 1e9))) * 1_000_000n;
  }
  const denom = poolWeight + myWeight;
  if (myWeight > 0n && denom > 0n && (r.minerSat ?? 0) > 0) {
    const mSatAtoms = BigInt(Math.round((r.minerSat ?? 0) * 1e9));
    if (mSatAtoms > 0n) sat = Number((mSatAtoms * myWeight) / denom) / 1e9;
  }
  return {
    ret: roundRet,
    exactWeight: weights[win],
    credit: roundCredit,
    sat,
    voided: false,
  };
}

export function backtestPipeline({
  pipeline,
  rounds = [],
  tenMinBars = [],
}: {
  pipeline: StrategyPipelineSpec;
  rounds?: readonly PipelineBacktestRoundInput[];
  tenMinBars?: readonly OhlcBar[];
}): PipelineBacktestResult {
  const safe = sanitizePipeline(pipeline);
  const sortedRounds = [...(Array.isArray(rounds) ? rounds : [])].sort(
    (a, b) => Number(a.roundSlot ?? 0) - Number(b.roundSlot ?? 0),
  );
  const sortedBars = [...(Array.isArray(tenMinBars) ? tenMinBars : [])].sort(
    (a, b) => a.time - b.time,
  );

  const perRoundSol = safe.sizing.perRoundSol;
  const maxDd = safe.sizing.maxDrawdownSol;
  const everyN = safe.schedule.everyN;
  const sessionWindow = safe.schedule.sessionWindow;

  let barPtr = 0;
  let roundsTested = 0;
  let skippedBySchedule = 0;
  let stoppedByDrawdown = false;
  let totalCommitted = 0;
  let totalReturned = 0;
  let wideReturned = 0;
  let exactStakeSum = 0;
  let estSat = 0;
  let cumNetSol = 0;
  let wideCumNetSol = 0;
  let peakCum = 0;
  let maxDrawdownSol = 0;

  const branchCounts: Record<RuleBranchKey, number> = {
    squeeze: 0,
    highVol: 0,
    bullish: 0,
    bearish: 0,
    neutral: 0,
  };
  const equityPoints: PipelineBacktestResult["equityPoints"] = [];

  for (let idx = 0; idx < sortedRounds.length; idx++) {
    const r = sortedRounds[idx];
    const startSec = Number(
      r.start ?? (r.settledAt && r.settledAt > 600 ? r.settledAt - 600 : 0),
    );
    if (
      idx % everyN !== 0 ||
      (startSec > 0 && !isInSessionWindow(startSec, sessionWindow))
    ) {
      skippedBySchedule += 1;
      continue;
    }
    if (maxDd !== null && maxDrawdownSol >= maxDd) {
      stoppedByDrawdown = true;
      break;
    }

    // Advance pointer strictly BEFORE round start (10m bar close <= startSec, zero lookahead bias)
    let priorBars: OhlcBar[] = [];
    if (startSec > 0) {
      while (
        barPtr < sortedBars.length &&
        sortedBars[barPtr].time + 600 <= startSec
      ) {
        barPtr += 1;
      }
      priorBars = sortedBars.slice(Math.max(0, barPtr - 64), barPtr);
    }
    const evalRes = evaluatePipelineLive(safe, priorBars, {
      innerBps: Number(r.innerBps || 5),
      outerBps: Number(r.outerBps || 20),
    });

    const scored = scoreRoundWeights(
      evalRes.recommendedWeights,
      perRoundSol,
      r,
    );
    if (scored.voided) continue;
    const wideScored = scoreRoundWeights(CURVE_PRESET_BPS.wide, perRoundSol, r);

    roundsTested += 1;
    branchCounts[evalRes.activeBranch] =
      (branchCounts[evalRes.activeBranch] ?? 0) + 1;
    totalCommitted += perRoundSol;
    totalReturned += perRoundSol * scored.ret;
    wideReturned += perRoundSol * wideScored.ret;
    exactStakeSum += perRoundSol * scored.exactWeight;
    estSat += scored.sat;

    cumNetSol += perRoundSol * (scored.ret - 1);
    wideCumNetSol += perRoundSol * (wideScored.ret - 1);
    if (cumNetSol > peakCum) peakCum = cumNetSol;
    const dd = peakCum - cumNetSol;
    if (dd > maxDrawdownSol) maxDrawdownSol = dd;

    equityPoints.push({
      slot: String(r.roundSlot),
      cumNetSol,
      wideCumNetSol,
      branch: evalRes.activeBranch,
    });
  }

  return {
    roundsTested,
    skippedBySchedule,
    stoppedByDrawdown,
    exactHitPct:
      totalCommitted > 0 ? (exactStakeSum / totalCommitted) * 100 : 0,
    retainedPct:
      totalCommitted > 0 ? (totalReturned / totalCommitted) * 100 : 0,
    baselineWideRetainedPct:
      totalCommitted > 0 ? (wideReturned / totalCommitted) * 100 : 0,
    netSol: totalReturned - totalCommitted,
    baselineWideNetSol: wideReturned - totalCommitted,
    deltaVsWideSol: totalReturned - wideReturned,
    estSat,
    maxDrawdownSol,
    branchCounts,
    equityPoints,
  };
}
