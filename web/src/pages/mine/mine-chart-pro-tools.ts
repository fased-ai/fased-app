// Pure indicator math & persisted chart drawing/alert helpers shared by Chart Pro Tools and Strategy Pipeline.

export interface OhlcBar {
  time: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume?: number;
}

export interface MacdSeries {
  macd: Array<{ time: number; value: number }>;
  signal: Array<{ time: number; value: number }>;
  histogram: Array<{ time: number; value: number; color: string }>;
}

export interface SupertrendPoint {
  time: number;
  value: number;
  direction: 1 | -1;
  color: string;
}

export interface BbSqueezeReading {
  ready: boolean;
  isSqueeze: boolean;
  widthBps: number;
  percentile: number;
}

export interface ChartPriceAlert {
  id: string;
  price: number;
  direction: "above" | "below";
  triggered: boolean;
}

export interface ChartTrendline {
  id: string;
  t1: number;
  p1: number;
  t2: number;
  p2: number;
}

export interface ChartDrawingsState {
  alerts: ChartPriceAlert[];
  trendlines: ChartTrendline[];
}

const DRAWINGS_PREFIX = "wen-chart-drawings-v1:";

function safeOwnerKey(owner: string | null | undefined): string {
  const clean = typeof owner === "string" ? owner.trim() : "";
  return /^[A-Za-z0-9_-]{3,64}$/.test(clean) ? clean : "default";
}

export function computeMacd(
  bars: readonly OhlcBar[],
  fast = 12,
  slow = 26,
  signalPeriod = 9,
): MacdSeries {
  const macd: Array<{ time: number; value: number }> = [];
  const signal: Array<{ time: number; value: number }> = [];
  const histogram: Array<{ time: number; value: number; color: string }> = [];
  if (
    !Array.isArray(bars) ||
    bars.length < slow + 2 ||
    fast <= 0 ||
    slow <= fast
  ) {
    return { macd, signal, histogram };
  }

  const kFast = 2 / (fast + 1);
  const kSlow = 2 / (slow + 1);
  const kSig = 2 / (signalPeriod + 1);

  // SMA-seed both fast & slow EMAs matching wen/src/features/mining/chart-pro-tools.mjs.
  let emaFast = 0;
  for (let i = 0; i < fast; i++) emaFast += bars[i].close;
  emaFast /= fast;
  for (let i = fast; i < slow; i++) {
    emaFast = bars[i].close * kFast + emaFast * (1 - kFast);
  }

  let emaSlow = 0;
  for (let i = 0; i < slow; i++) emaSlow += bars[i].close;
  emaSlow /= slow;

  const rawMacd: Array<{ time: number; value: number }> = [
    { time: bars[slow - 1].time, value: emaFast - emaSlow },
  ];
  for (let i = slow; i < bars.length; i++) {
    const c = bars[i].close;
    emaFast = c * kFast + emaFast * (1 - kFast);
    emaSlow = c * kSlow + emaSlow * (1 - kSlow);
    rawMacd.push({ time: bars[i].time, value: emaFast - emaSlow });
  }

  let emaSig = 0;
  if (rawMacd.length >= signalPeriod && signalPeriod > 0) {
    for (let i = 0; i < signalPeriod; i++) emaSig += rawMacd[i].value;
    emaSig /= signalPeriod;
    for (let i = signalPeriod - 1; i < rawMacd.length; i++) {
      const mVal = rawMacd[i].value;
      if (i > signalPeriod - 1) emaSig = mVal * kSig + emaSig * (1 - kSig);
      const hist = mVal - emaSig;
      const t = rawMacd[i].time;
      macd.push({ time: t, value: mVal });
      signal.push({ time: t, value: emaSig });
      histogram.push({
        time: t,
        value: hist,
        color:
          hist >= 0 ? "rgba(47, 184, 140, 0.55)" : "rgba(224, 86, 111, 0.55)",
      });
    }
  } else {
    emaSig = rawMacd[0].value;
    for (let i = 0; i < rawMacd.length; i++) {
      const mVal = rawMacd[i].value;
      if (i > 0) emaSig = mVal * kSig + emaSig * (1 - kSig);
      const hist = mVal - emaSig;
      const t = rawMacd[i].time;
      macd.push({ time: t, value: mVal });
      signal.push({ time: t, value: emaSig });
      histogram.push({
        time: t,
        value: hist,
        color:
          hist >= 0 ? "rgba(47, 184, 140, 0.55)" : "rgba(224, 86, 111, 0.55)",
      });
    }
  }
  return { macd, signal, histogram };
}

export function computeSupertrend(
  bars: readonly OhlcBar[],
  period = 10,
  mult = 3,
): SupertrendPoint[] {
  const out: SupertrendPoint[] = [];
  if (!Array.isArray(bars) || bars.length <= period + 1) return out;

  const tr = new Array<number>(bars.length).fill(0);
  tr[0] = bars[0].high - bars[0].low;
  for (let i = 1; i < bars.length; i++) {
    const h = bars[i].high;
    const l = bars[i].low;
    const pc = bars[i - 1].close;
    tr[i] = Math.max(h - l, Math.abs(h - pc), Math.abs(l - pc));
  }

  let atrSum = 0;
  for (let i = 0; i < period; i++) atrSum += tr[i];
  let atr = atrSum / period;

  let finalUpper = 0;
  let finalLower = 0;
  let dir: 1 | -1 = 1;

  for (let i = period; i < bars.length; i++) {
    atr = (atr * (period - 1) + tr[i]) / period;
    const hl2 = (bars[i].high + bars[i].low) / 2;
    const basicUpper = hl2 + mult * atr;
    const basicLower = hl2 - mult * atr;
    const prevClose = bars[i - 1].close;

    if (i === period) {
      finalUpper = basicUpper;
      finalLower = basicLower;
      dir = bars[i].close >= hl2 ? 1 : -1;
    } else {
      finalUpper =
        basicUpper < finalUpper || prevClose > finalUpper
          ? basicUpper
          : finalUpper;
      finalLower =
        basicLower > finalLower || prevClose < finalLower
          ? basicLower
          : finalLower;
      if (dir === 1 && bars[i].close < finalLower) dir = -1;
      else if (dir === -1 && bars[i].close > finalUpper) dir = 1;
    }

    out.push({
      time: bars[i].time,
      value: dir === 1 ? finalLower : finalUpper,
      direction: dir,
      color: dir === 1 ? "#2FB88C" : "#E0566F",
    });
  }
  return out;
}

export function computeBbSqueeze(
  bars: readonly OhlcBar[],
  period = 20,
  mult = 2,
  lookback = 40,
): BbSqueezeReading {
  if (!Array.isArray(bars) || bars.length < period + 5) {
    return { ready: false, isSqueeze: false, widthBps: 0, percentile: 50 };
  }
  const widths: number[] = [];
  for (let i = period - 1; i < bars.length; i++) {
    let sum = 0;
    for (let j = i - period + 1; j <= i; j++) sum += bars[j].close;
    const mean = sum / period;
    if (mean <= 0) continue;
    let sq = 0;
    for (let j = i - period + 1; j <= i; j++) {
      const d = bars[j].close - mean;
      sq += d * d;
    }
    const std = Math.sqrt(sq / period);
    widths.push(((2 * mult * std) / mean) * 10_000);
  }
  if (widths.length < 5) {
    return { ready: false, isSqueeze: false, widthBps: 0, percentile: 50 };
  }
  const windowWidths = widths.slice(-Math.min(lookback, widths.length));
  const latest = windowWidths[windowWidths.length - 1];
  const below = windowWidths.filter((w) => w <= latest).length;
  const percentile = Math.round((below / windowWidths.length) * 100);
  return {
    ready: true,
    isSqueeze: percentile <= 22,
    widthBps: Math.round(latest * 10) / 10,
    percentile,
  };
}

function normalCdf(z: number): number {
  const t = 1 / (1 + 0.2316419 * Math.abs(z));
  const d = 0.3989422804014327 * Math.exp((-z * z) / 2);
  const p =
    d *
    t *
    (0.31938153 +
      t *
        (-0.356563782 +
          t * (1.781477937 + t * (-1.821255978 + t * 1.330274429))));
  return z >= 0 ? 1 - p : p;
}

/**
 * Estimates implied end-of-round probability across A..E given current BTC move,
 * remaining round seconds, and realized per-bar return volatility.
 */
export function computeRangeProbabilities({
  openPrice,
  currentPrice,
  remainingSec,
  bars,
  innerBps = 5,
  outerBps = 20,
}: {
  openPrice: number | null;
  currentPrice: number | null;
  remainingSec: number;
  bars: readonly OhlcBar[];
  innerBps?: number;
  outerBps?: number;
}): number[] | null {
  if (
    openPrice === null ||
    currentPrice === null ||
    !Number.isFinite(openPrice) ||
    openPrice <= 0 ||
    !Number.isFinite(currentPrice) ||
    currentPrice <= 0
  ) {
    return null;
  }
  const curMoveBps = ((currentPrice - openPrice) / openPrice) * 10_000;
  const rem = Math.max(0, Math.min(600, Number(remainingSec) || 0));

  let sigmaPerMinBps = 6.5;
  if (Array.isArray(bars) && bars.length >= 8) {
    const recent = bars.slice(-30);
    const stepSec = Math.max(
      10,
      (recent[recent.length - 1].time - recent[0].time) /
        Math.max(1, recent.length - 1),
    );
    const rets: number[] = [];
    for (let i = 1; i < recent.length; i++) {
      if (recent[i - 1].close > 0 && recent[i].close > 0) {
        rets.push(
          ((recent[i].close - recent[i - 1].close) / recent[i - 1].close) *
            10_000,
        );
      }
    }
    if (rets.length >= 4) {
      const mean = rets.reduce((a, b) => a + b, 0) / rets.length;
      const variance =
        rets.reduce((a, b) => a + (b - mean) ** 2, 0) / rets.length;
      const stepSigma = Math.sqrt(variance);
      const scaled = stepSigma * Math.sqrt(60 / stepSec);
      if (Number.isFinite(scaled) && scaled > 0.5) {
        sigmaPerMinBps = Math.max(1.5, Math.min(45, scaled));
      }
    }
  }

  const sigmaRem = Math.max(0.4, sigmaPerMinBps * Math.sqrt(rem / 60));
  const cuts = [-outerBps, -innerBps, innerBps, outerBps];
  const cdfs = cuts.map((cut) => normalCdf((cut - curMoveBps) / sigmaRem));
  const raw = [
    cdfs[0],
    Math.max(0, cdfs[1] - cdfs[0]),
    Math.max(0, cdfs[2] - cdfs[1]),
    Math.max(0, cdfs[3] - cdfs[2]),
    Math.max(0, 1 - cdfs[3]),
  ];
  const pcts = raw.map((p) => Math.round(p * 100));
  const diff = 100 - pcts.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    let maxI = 0;
    for (let i = 1; i < 5; i++) if (raw[i] > raw[maxI]) maxI = i;
    pcts[maxI] = Math.max(0, pcts[maxI] + diff);
  }
  return pcts;
}

export function loadChartDrawings(
  owner: string | null | undefined,
  storage?: Storage | null,
): ChartDrawingsState {
  const store =
    storage === undefined
      ? typeof localStorage !== "undefined"
        ? localStorage
        : null
      : storage;
  const empty: ChartDrawingsState = { alerts: [], trendlines: [] };
  try {
    const raw = store?.getItem(DRAWINGS_PREFIX + safeOwnerKey(owner));
    if (!raw || raw.length > 32_768) return empty;
    const parsed = JSON.parse(raw);
    const alerts: ChartPriceAlert[] = Array.isArray(parsed?.alerts)
      ? parsed.alerts
          .filter(
            (a: Record<string, unknown>) =>
              a &&
              typeof a.id === "string" &&
              Number.isFinite(Number(a.price)) &&
              Number(a.price) > 0,
          )
          .slice(0, 12)
          .map((a: Record<string, unknown>) => ({
            id: String(a.id),
            price: Math.round(Number(a.price) * 100) / 100,
            direction: a.direction === "below" ? "below" : "above",
            triggered: Boolean(a.triggered),
          }))
      : [];
    const trendlines: ChartTrendline[] = Array.isArray(parsed?.trendlines)
      ? parsed.trendlines
          .filter(
            (l: Record<string, unknown>) =>
              l &&
              typeof l.id === "string" &&
              [l.t1, l.p1, l.t2, l.p2].every((n) => Number.isFinite(Number(n))),
          )
          .slice(0, 16)
          .map((l: Record<string, unknown>) => ({
            id: String(l.id),
            t1: Number(l.t1),
            p1: Number(l.p1),
            t2: Number(l.t2),
            p2: Number(l.p2),
          }))
      : [];
    return { alerts, trendlines };
  } catch {
    return empty;
  }
}

export function saveChartDrawings(
  owner: string | null | undefined,
  state: ChartDrawingsState,
  storage?: Storage | null,
): void {
  const store =
    storage === undefined
      ? typeof localStorage !== "undefined"
        ? localStorage
        : null
      : storage;
  try {
    const clean: ChartDrawingsState = {
      alerts: Array.isArray(state?.alerts) ? state.alerts.slice(0, 12) : [],
      trendlines: Array.isArray(state?.trendlines)
        ? state.trendlines.slice(0, 16)
        : [],
    };
    store?.setItem(
      DRAWINGS_PREFIX + safeOwnerKey(owner),
      JSON.stringify(clean),
    );
  } catch {
    // Ignore storage errors
  }
}
