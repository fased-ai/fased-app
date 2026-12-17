import type { UTCTimestamp } from "lightweight-charts";
import type { CandleBar, RoundTelemetry } from "../../wen-mining";
import type { ScriptPlotSeries } from "../../quantlab-desk";
import { computeMacd, computeSupertrend } from "./mine-chart-pro-tools";

export function computeEma(
  bars: readonly CandleBar[],
  period: number,
): Array<{ time: UTCTimestamp; value: number }> {
  if (bars.length < 2) return [];
  const k = 2 / (period + 1);
  let ema = bars[0].close;
  const out: Array<{ time: UTCTimestamp; value: number }> = [];
  for (let i = 0; i < bars.length; i++) {
    ema = i === 0 ? bars[i].close : bars[i].close * k + ema * (1 - k);
    out.push({ time: bars[i].time as UTCTimestamp, value: ema });
  }
  return out;
}

export function computeBollinger(
  bars: readonly CandleBar[],
  period = 20,
  mult = 2,
) {
  const upper: Array<{ time: UTCTimestamp; value: number }> = [];
  const basis: Array<{ time: UTCTimestamp; value: number }> = [];
  const lower: Array<{ time: UTCTimestamp; value: number }> = [];
  if (bars.length < period) return { upper, basis, lower };
  for (let i = period - 1; i < bars.length; i++) {
    let sum = 0;
    for (let j = i - period + 1; j <= i; j++) sum += bars[j].close;
    const mean = sum / period;
    let sq = 0;
    for (let j = i - period + 1; j <= i; j++) {
      const d = bars[j].close - mean;
      sq += d * d;
    }
    const std = Math.sqrt(sq / period);
    const t = bars[i].time as UTCTimestamp;
    basis.push({ time: t, value: mean });
    upper.push({ time: t, value: mean + mult * std });
    lower.push({ time: t, value: mean - mult * std });
  }
  return { upper, basis, lower };
}

export function computeVwap(
  bars: readonly CandleBar[],
): Array<{ time: UTCTimestamp; value: number }> {
  if (bars.length < 2) return [];
  let cumPV = 0;
  let cumV = 0;
  let currentDay = -1;
  const out: Array<{ time: UTCTimestamp; value: number }> = [];
  for (const b of bars) {
    const day = Math.floor(b.time / 86400);
    if (day !== currentDay) {
      currentDay = day;
      cumPV = 0;
      cumV = 0;
    }
    const typical = (b.high + b.low + b.close) / 3;
    const vol = Number.isFinite(b.volume) && b.volume > 0 ? b.volume : 1;
    cumPV += typical * vol;
    cumV += vol;
    out.push({
      time: b.time as UTCTimestamp,
      value: cumV > 0 ? cumPV / cumV : typical,
    });
  }
  return out;
}

export function computeRsi(
  bars: readonly CandleBar[],
  period = 14,
): Array<{ time: UTCTimestamp; value: number }> {
  if (bars.length <= period) return [];
  let gainSum = 0;
  let lossSum = 0;
  for (let i = 1; i <= period; i++) {
    const diff = bars[i].close - bars[i - 1].close;
    if (diff >= 0) gainSum += diff;
    else lossSum -= diff;
  }
  let avgGain = gainSum / period;
  let avgLoss = lossSum / period;
  const out: Array<{ time: UTCTimestamp; value: number }> = [];
  const calc = (g: number, l: number) =>
    l === 0 ? (g === 0 ? 50 : 100) : 100 - 100 / (1 + g / l);
  out.push({
    time: bars[period].time as UTCTimestamp,
    value: calc(avgGain, avgLoss),
  });
  for (let i = period + 1; i < bars.length; i++) {
    const diff = bars[i].close - bars[i - 1].close;
    const g = diff > 0 ? diff : 0;
    const l = diff < 0 ? -diff : 0;
    avgGain = (avgGain * (period - 1) + g) / period;
    avgLoss = (avgLoss * (period - 1) + l) / period;
    out.push({
      time: bars[i].time as UTCTimestamp,
      value: calc(avgGain, avgLoss),
    });
  }
  return out;
}

export const STUDIES = [
  "Ranges",
  "EMA 9/21",
  "Bollinger",
  "VWAP",
  "Supertrend",
  "RSI",
  "MACD",
] as const;
export type Study = (typeof STUDIES)[number];
type Window = Pick<
  RoundTelemetry,
  | "liveRaceStartSec"
  | "liveRaceEndSec"
  | "liveOracleOpenUsd"
  | "liveRaceInnerBps"
  | "liveRaceOuterBps"
>;

export function studioPlots(
  bars: CandleBar[],
  enabled: readonly Study[],
  round?: Window,
) {
  const plots: ScriptPlotSeries[] = [];
  const line = (
    name: string,
    color: string,
    points: { time: number; value: number }[],
    pane = "overlay",
    tone = "line",
  ) => {
    const lookup = new Map(points.map((v) => [v.time, v.value]));
    plots.push({
      name,
      color,
      pane,
      tone,
      values: bars.map((b) => lookup.get(b.time) ?? null),
    });
  };
  if (enabled.includes("Ranges") && round) {
    const {
      liveRaceStartSec: start,
      liveRaceEndSec: end,
      liveOracleOpenUsd: open,
      liveRaceInnerBps: inner = 5,
      liveRaceOuterBps: outer = 20,
    } = round;
    if (
      start &&
      end &&
      end > start &&
      open &&
      open > 0 &&
      inner > 0 &&
      outer > inner
    ) {
      const basis = [-outer, -inner, 0, inner, outer];
      const colors = ["#e85a7b", "#ea996f", "#8995ac", "#38bfa1", "#43bcd4"];
      basis.forEach((bps, i) =>
        plots.push({
          name: bps === 0 ? "BTC open" : bps + " bp",
          tone: "line",
          color: colors[i],
          pane: "overlay",
          values: bars.map((b) =>
            b.time >= start && b.time < end ? open * (1 + bps / 10000) : null,
          ),
        }),
      );
    }
  }
  if (enabled.includes("EMA 9/21")) {
    line("EMA 9", "#60b3ef", computeEma(bars, 9));
    line("EMA 21", "#f1ad64", computeEma(bars, 21));
  }
  if (enabled.includes("Bollinger")) {
    const bands = computeBollinger(bars);
    line("Upper", "#9f92ee", bands.upper);
    line("Basis", "#8a90a9", bands.basis);
    line("Lower", "#9f92ee", bands.lower);
  }
  if (enabled.includes("VWAP")) line("VWAP", "#eeb54f", computeVwap(bars));
  if (enabled.includes("Supertrend"))
    line("Supertrend", "#48c9a4", computeSupertrend(bars));
  if (enabled.includes("RSI"))
    line("RSI 14", "#ac8feb", computeRsi(bars), "RSI");
  if (enabled.includes("MACD")) {
    const m = computeMacd(bars);
    line("Histogram", "#38bd94", m.histogram, "MACD", "hist");
    line("MACD", "#60b3ef", m.macd, "MACD");
    line("Signal", "#efac68", m.signal, "MACD");
  }
  return plots;
}
