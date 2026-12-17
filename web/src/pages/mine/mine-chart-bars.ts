import { priceRange } from "../../vendor/wen-mining/retail-priced-round.mjs";
import type { CandleBar } from "../../wen-mining";
import type { Interval } from "../../market-data";
import type { ChartInterval } from "./MineMarketChart";

export function miningSourceInterval(iv: Interval): ChartInterval {
  switch (iv) {
    case "3m":
      return "1m";
    case "15m":
    case "30m":
      return "5m";
    case "2h":
    case "4h":
    case "8h":
    case "12h":
      return "1h";
    case "1w":
      return "1d";
    default:
      return iv;
  }
}
export function chartBarsForInterval(
  raw: readonly CandleBar[],
  iv: Interval,
): CandleBar[] {
  const clean = new Map<number, CandleBar>();
  for (const b of raw) {
    if (
      ![b.time, b.open, b.high, b.low, b.close].every(
        (n) => Number.isFinite(n) && n > 0,
      ) ||
      b.low > Math.min(b.open, b.close) ||
      b.high < Math.max(b.open, b.close)
    )
      continue;
    clean.set(b.time, b);
  }
  const bars = Array.from(clean.values()).sort((a, b) => a.time - b.time);
  if (miningSourceInterval(iv) === iv) return bars;
  const step =
    parseInt(iv, 10) *
    (iv.endsWith("m") ? 60 : iv.endsWith("h") ? 3600 : 604800);
  return aggregateBars(bars, step, iv === "1w" ? 345600 : 0);
}
export function aggregateTenMin(bars: readonly CandleBar[]): CandleBar[] {
  return aggregateBars(bars, 600, 0);
}
function aggregateBars(
  bars: readonly CandleBar[],
  step: number,
  offset: number,
): CandleBar[] {
  const buckets = new Map<number, CandleBar>();
  for (const b of bars) {
    const slot = Math.floor((b.time - offset) / step) * step + offset;
    const vol = Number.isFinite(b.volume) && b.volume > 0 ? b.volume : 0;
    const prev = buckets.get(slot);
    if (!prev) {
      buckets.set(slot, {
        time: slot,
        open: b.open,
        high: b.high,
        low: b.low,
        close: b.close,
        volume: vol,
      });
    } else {
      prev.high = Math.max(prev.high, b.high);
      prev.low = Math.min(prev.low, b.low);
      prev.close = b.close;
      prev.volume += vol;
    }
  }
  return [...buckets.values()].sort((a, b) => a.time - b.time);
}

/** Synthesize fixed 0.05% Renko bricks matching WEN's B/C/D range boundary step. */
export function buildRenkoBars(
  bars: readonly CandleBar[],
  brickPct = 0.0005,
): CandleBar[] {
  if (bars.length < 2) return [...bars];
  const out: CandleBar[] = [];
  let ref = bars[0].close;
  let brickSize = Math.max(1e-6, ref * brickPct);
  let lastTime = 0;
  let accVol = 0;

  for (const b of bars) {
    accVol += Number.isFinite(b.volume) && b.volume > 0 ? b.volume : 0;
    brickSize = Math.max(1e-6, ref * brickPct);
    let steps = 0;
    while (b.close >= ref + brickSize && steps < 12) {
      const open = ref;
      const close = ref + brickSize;
      const t = b.time > lastTime ? b.time : lastTime + 1;
      lastTime = t;
      out.push({
        time: t,
        open,
        high: close,
        low: open,
        close,
        volume: steps === 0 ? accVol : 0,
      });
      accVol = 0;
      ref = close;
      brickSize = Math.max(1e-6, ref * brickPct);
      steps++;
    }
    while (b.close <= ref - brickSize && steps < 12) {
      const open = ref;
      const close = ref - brickSize;
      const t = b.time > lastTime ? b.time : lastTime + 1;
      lastTime = t;
      out.push({
        time: t,
        open,
        high: open,
        low: close,
        close,
        volume: steps === 0 ? accVol : 0,
      });
      accVol = 0;
      ref = close;
      brickSize = Math.max(1e-6, ref * brickPct);
      steps++;
    }
  }
  return out.length >= 2 ? out : [...bars];
}

export function findBarTime(
  visibleTimes: readonly number[],
  targetSec: number,
  maxDriftSec: number,
): number | null {
  if (!visibleTimes.length) return null;
  let lo = 0;
  let hi = visibleTimes.length - 1;
  let best = 0;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (visibleTimes[mid] <= targetSec) {
      best = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }
  let candidate = visibleTimes[best];
  if (
    best + 1 < visibleTimes.length &&
    Math.abs(visibleTimes[best + 1] - targetSec) <
      Math.abs(candidate - targetSec)
  ) {
    candidate = visibleTimes[best + 1];
  }
  return Math.abs(candidate - targetSec) <= maxDriftSec ? candidate : null;
}

// Count complete ten-minute windows only. A gap in the feed must not turn a
// shorter or longer price move into an apparent ten-minute observation.
export function miningPulse(
  bars: readonly Pick<CandleBar, "time" | "close">[],
  outcomes: readonly { range: number }[],
  minutes: number,
  inner: number,
  outer: number,
) {
  const counts = [0, 0, 0, 0, 0];
  const closes = new Map<number, number>();
  const cutoff = (bars.at(-1)?.time ?? 0) - Math.max(15, minutes) * 60;
  for (const b of bars) {
    if (b.time >= cutoff - 600 && Number.isFinite(b.close) && b.close > 0)
      closes.set(b.time, b.close);
  }
  let sampleCount = 0;
  for (const [time, close] of closes) {
    const open = closes.get(time - 600);
    if (open === undefined) continue;
    const range = priceRange(open, close, inner, outer);
    if (range !== null) {
      counts[range]++;
      sampleCount++;
    }
  }
  if (sampleCount < 4 && outcomes.length >= 2) {
    counts.fill(0);
    sampleCount = 0;
    for (const { range } of outcomes.slice(
      -Math.max(2, Math.round(minutes / 10)),
    )) {
      if (Number.isInteger(range) && range >= 0 && range < 5) {
        counts[range]++;
        sampleCount++;
      }
    }
  }
  return {
    pcts: counts.map((n) =>
      sampleCount ? Math.round((n * 1000) / sampleCount) / 10 : 0,
    ),
    sampleCount,
  };
}
