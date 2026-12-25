import {
  formatMarketPrice,
  type Candle,
  type ChartDrawing,
  type ChartTaskOverlay,
  type CompositePoint,
  type EconomicCalendarEvent,
  type EstimatedLiqMapSnapshot,
} from "../../market-data";
import type { ChartEventPin } from "../../news";
import type { ScriptPlotSeries, ScriptSignalMarker } from "../../quantlab-desk";
import type { ChartAiRangeSelection } from "./chart-drawings-primitive";
import { computeMarketStructure } from "./market-structure";
import { computeVolumeProfile, type VolumeProfileMode } from "./volume-profile";

export type CopilotBias = "bullish" | "bearish" | "neutral";

export type CopilotKeyLevel = {
  label: string;
  price: number;
  kind: "vp" | "swing" | "drawing";
};

export type CopilotBracketPlan = {
  side: "buy" | "sell";
  entry: number;
  stop: number;
  target: number;
  rrRatio: number;
};

export type ChartCopilotContext = {
  venue: string;
  symbol: string;
  interval: string;
  barCount: number;
  replayActive: boolean;
  bias: CopilotBias;
  lastClose: number;
  changePct: number;
  emaFast: number;
  emaSlow: number;
  rsi14: number;
  atr14: number;
  atrPct: number;
  swingHigh: number;
  swingLow: number;
  vp: { poc: number; vah: number; val: number } | null;
  levels: CopilotKeyLevel[];
  latestSignal: { kind: string; barsAgo: number } | null;
  suggestedPlan: CopilotBracketPlan | null;
};

function computeEMA(values: readonly number[], period: number): number {
  if (values.length === 0) return 0;
  const k = 2 / (Math.max(1, period) + 1);
  let ema = values[0];
  for (let i = 1; i < values.length; i++) {
    ema = values[i] * k + ema * (1 - k);
  }
  return ema;
}

function computeRSI(closes: readonly number[], period = 14): number {
  if (closes.length < 2) return 50;
  const lookback = Math.min(period, closes.length - 1);
  let gains = 0;
  let losses = 0;
  for (let i = closes.length - lookback; i < closes.length; i++) {
    const delta = closes[i] - closes[i - 1];
    if (delta > 0) gains += delta;
    else if (delta < 0) losses += -delta;
  }
  if (losses === 0) return gains > 0 ? 100 : 50;
  const rs = gains / losses;
  return 100 - 100 / (1 + rs);
}

function computeATR(candles: readonly Candle[], period = 14): number {
  if (candles.length === 0) return 0;
  const start = Math.max(0, candles.length - period);
  let trSum = 0;
  let count = 0;
  for (let i = start; i < candles.length; i++) {
    const c = candles[i];
    const prevClose = i > 0 ? candles[i - 1].close : c.open;
    const tr = Math.max(
      c.high - c.low,
      Math.abs(c.high - prevClose),
      Math.abs(c.low - prevClose),
    );
    if (Number.isFinite(tr) && tr >= 0) {
      trSum += tr;
      count += 1;
    }
  }
  return count > 0 ? trSum / count : 0;
}

export function analyzeChartContext(input: {
  venue: string;
  symbol: string;
  interval: string;
  candles: readonly Candle[];
  drawings?: readonly ChartDrawing[];
  scriptSignals?: readonly ScriptSignalMarker[];
  replayActive?: boolean;
}): ChartCopilotContext {
  const { venue, symbol, interval, candles } = input;
  const barCount = candles.length;
  if (barCount === 0) {
    return {
      venue,
      symbol,
      interval,
      barCount: 0,
      replayActive: Boolean(input.replayActive),
      bias: "neutral",
      lastClose: 0,
      changePct: 0,
      emaFast: 0,
      emaSlow: 0,
      rsi14: 50,
      atr14: 0,
      atrPct: 0,
      swingHigh: 0,
      swingLow: 0,
      vp: null,
      levels: [],
      latestSignal: null,
      suggestedPlan: null,
    };
  }

  const first = candles[0];
  const last = candles[barCount - 1];
  const lastClose = last.close;
  const changePct =
    first.open > 0 ? ((lastClose - first.open) / first.open) * 100 : 0;

  const closes = candles.map((c) => c.close);
  const emaFast = computeEMA(closes, 9);
  const emaSlow = computeEMA(closes, 21);
  const rsi14 = computeRSI(closes, 14);
  const atr14 = computeATR(candles, 14);
  const atrPct = lastClose > 0 ? (atr14 / lastClose) * 100 : 0;

  const recentBars = candles.slice(-Math.min(24, barCount));
  let swingHigh = -Infinity;
  let swingLow = Infinity;
  for (const b of recentBars) {
    if (Number.isFinite(b.high)) swingHigh = Math.max(swingHigh, b.high);
    if (Number.isFinite(b.low) && b.low > 0)
      swingLow = Math.min(swingLow, b.low);
  }
  if (!Number.isFinite(swingHigh)) swingHigh = lastClose;
  if (!Number.isFinite(swingLow)) swingLow = lastClose;

  const vpRes = computeVolumeProfile(candles, "visible", 24);
  const vp = vpRes ? { poc: vpRes.poc, vah: vpRes.vah, val: vpRes.val } : null;

  let bias: CopilotBias = "neutral";
  if (
    lastClose > emaFast &&
    (emaFast > emaSlow * 1.0002 || rsi14 >= 55 || changePct >= 0.4)
  ) {
    bias = "bullish";
  } else if (
    lastClose < emaFast &&
    (emaFast < emaSlow * 0.9998 || rsi14 <= 45 || changePct <= -0.4)
  ) {
    bias = "bearish";
  }

  const candidateLevels: CopilotKeyLevel[] = [];
  if (vp) {
    candidateLevels.push({ label: "VAH", price: vp.vah, kind: "vp" });
    candidateLevels.push({ label: "POC", price: vp.poc, kind: "vp" });
    candidateLevels.push({ label: "VAL", price: vp.val, kind: "vp" });
  }
  candidateLevels.push({ label: "High", price: swingHigh, kind: "swing" });
  candidateLevels.push({ label: "Low", price: swingLow, kind: "swing" });

  let userLevelCount = 0;
  for (let i = (input.drawings?.length ?? 0) - 1; i >= 0; i--) {
    if (userLevelCount >= 2) break;
    const d = input.drawings![i];
    if ((d.kind === "hline" || d.kind === "alert_line") && d.p1.price > 0) {
      candidateLevels.push({
        label: d.kind === "alert_line" ? "Alert" : "Level",
        price: d.p1.price,
        kind: "drawing",
      });
      userLevelCount += 1;
    }
  }

  const deduped: CopilotKeyLevel[] = [];
  for (const item of candidateLevels) {
    if (!Number.isFinite(item.price) || item.price <= 0) continue;
    const dup = deduped.some(
      (existing) =>
        Math.abs(existing.price - item.price) <=
        Math.max(item.price * 0.0005, 1e-9),
    );
    if (!dup) deduped.push(item);
  }
  deduped.sort((a, b) => b.price - a.price);
  const levels = deduped.slice(0, 6);

  let latestSignal: { kind: string; barsAgo: number } | null = null;
  for (const sig of input.scriptSignals ?? []) {
    const n = Math.min(sig.bars.length, barCount);
    for (let idx = n - 1; idx >= 0; idx--) {
      if (sig.bars[idx]) {
        const barsAgo = n - 1 - idx;
        if (!latestSignal || barsAgo < latestSignal.barsAgo) {
          latestSignal = { kind: sig.kind, barsAgo };
        }
        break;
      }
    }
  }

  let suggestedPlan: CopilotBracketPlan | null = null;
  if (lastClose > 0) {
    const side: "buy" | "sell" = bias === "bearish" ? "sell" : "buy";
    const stopDist = Math.max(atr14 * 1.25, lastClose * 0.004);
    const targetDist = stopDist * 2;
    const rawStop =
      side === "buy"
        ? Math.max(lastClose * 0.01, lastClose - stopDist)
        : lastClose + stopDist;
    const rawTarget =
      side === "buy"
        ? lastClose + targetDist
        : Math.max(lastClose * 0.01, lastClose - targetDist);
    const actualRisk = Math.abs(lastClose - rawStop);
    const actualReward = Math.abs(rawTarget - lastClose);
    suggestedPlan = {
      side,
      entry:
        Number(formatMarketPrice(lastClose).replace(/,/g, "")) || lastClose,
      stop: Number(formatMarketPrice(rawStop).replace(/,/g, "")) || rawStop,
      target:
        Number(formatMarketPrice(rawTarget).replace(/,/g, "")) || rawTarget,
      rrRatio: actualRisk > 0 ? actualReward / actualRisk : 2,
    };
  }

  return {
    venue,
    symbol,
    interval,
    barCount,
    replayActive: Boolean(input.replayActive),
    bias,
    lastClose,
    changePct,
    emaFast,
    emaSlow,
    rsi14,
    atr14,
    atrPct,
    swingHigh,
    swingLow,
    vp,
    levels,
    latestSignal,
    suggestedPlan,
  };
}

export function buildChartCopilotPrompt(
  ctx: ChartCopilotContext,
  question?: string,
  opts?: { scriptName?: string; livePositionSummary?: string },
): string {
  const lines: string[] = [
    `Chart Copilot Context — ${ctx.symbol} (${ctx.venue}) · ${ctx.interval} · ${ctx.barCount} visible bars${ctx.replayActive ? " [REPLAY MODE]" : ""}`,
    `Bias: ${ctx.bias.toUpperCase()} | Last Close: ${formatMarketPrice(ctx.lastClose)} (${ctx.changePct >= 0 ? "+" : ""}${ctx.changePct.toFixed(2)}%)`,
    `Indicators: EMA9 ${formatMarketPrice(ctx.emaFast)}, EMA21 ${formatMarketPrice(ctx.emaSlow)}, RSI14 ${ctx.rsi14.toFixed(1)}, ATR14 ${formatMarketPrice(ctx.atr14)} (${ctx.atrPct.toFixed(2)}%)`,
    `Range: High ${formatMarketPrice(ctx.swingHigh)}, Low ${formatMarketPrice(ctx.swingLow)}`,
  ];
  if (ctx.vp) {
    lines.push(
      `Volume Profile: POC ${formatMarketPrice(ctx.vp.poc)} | VAH ${formatMarketPrice(ctx.vp.vah)} | VAL ${formatMarketPrice(ctx.vp.val)}`,
    );
  }
  if (ctx.levels.length > 0) {
    lines.push(
      `Key Levels: ${ctx.levels.map((l) => `${l.label} ${formatMarketPrice(l.price)}`).join(" · ")}`,
    );
  }
  if (ctx.latestSignal) {
    lines.push(
      `Script Signal${opts?.scriptName ? ` (${opts.scriptName})` : ""}: ${ctx.latestSignal.kind.toUpperCase()} (${ctx.latestSignal.barsAgo} bars ago)`,
    );
  }
  if (opts?.livePositionSummary) {
    lines.push(`Open Position: ${opts.livePositionSummary}`);
  }
  if (ctx.suggestedPlan) {
    lines.push(
      `2R Reference Plan: ${ctx.suggestedPlan.side.toUpperCase()} entry ${formatMarketPrice(ctx.suggestedPlan.entry)} | SL ${formatMarketPrice(ctx.suggestedPlan.stop)} | TP ${formatMarketPrice(ctx.suggestedPlan.target)}`,
    );
  }
  const q = question?.trim();
  if (q) {
    lines.push("", `Question: ${q}`);
  } else {
    lines.push(
      "",
      "Give a concise technical read of market structure, invalidation level, and risk plan without inventing unavailable data.",
    );
  }
  return lines.join("\n");
}

export interface ChartCopilotTelemetryPacket {
  badgeLabel: string;
  chartOnly?: string;
  hiddenContext: string;
  hasRange: boolean;
  startTime?: number;
  endTime?: number;
  barCount: number;
  pctChange: number;
  indicatorCount: number;
  layerCount: number;
  eventCount: number;
}

export interface ChartCopilotPendingQuery {
  id: string;
  question: string;
  telemetry: ChartCopilotTelemetryPacket;
  attachChart?: boolean;
}

export interface ChartRangeContextInput {
  venue: string;
  symbol: string;
  interval: string;
  candles: readonly Candle[];
  aiRange?: ChartAiRangeSelection | null;
  replayActive?: boolean;
  markPrice?: number;
  scriptName?: string;
  activeIndicatorNames?: readonly string[];
  scriptTimes?: readonly number[];
  scriptPlots?: readonly ScriptPlotSeries[];
  scriptSignals?: readonly ScriptSignalMarker[];
  drawings?: readonly ChartDrawing[];
  eventPins?: readonly ChartEventPin[];
  calendarEvents?: readonly EconomicCalendarEvent[];
  volumeProfileMode?: VolumeProfileMode;
  showSmcStructure?: boolean;
  showFvgZones?: boolean;
  showSessionSweeps?: boolean;
  showHeatmap?: boolean;
  showTPO?: boolean;
  showOnCandleFootprint?: boolean;
  showOiFundingPane?: boolean;
  showCompositePane?: boolean;
  compositeHistory?: readonly CompositePoint[];
  estimatedLiqMap?: EstimatedLiqMapSnapshot | null;
  livePositionSummary?: string;
  openOrdersSummary?: string;
  taskOverlays?: readonly ChartTaskOverlay[];
}

function fmtShortRangeTime(unixSec: number): string {
  const d = new Date(unixSec * 1000);
  const mon = [
    "Jan",
    "Feb",
    "Mar",
    "Apr",
    "May",
    "Jun",
    "Jul",
    "Aug",
    "Sep",
    "Oct",
    "Nov",
    "Dec",
  ][d.getMonth()];
  const dd = String(d.getDate()).padStart(2, "0");
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  return `${mon} ${dd} ${hh}:${mm}`;
}

function fmtIsoMinute(unixSec: number): string {
  try {
    return new Date(unixSec * 1000).toISOString().slice(0, 16) + "Z";
  } catch {
    return String(unixSec);
  }
}

function normSec(ts: number): number {
  return ts > 1_000_000_000_000 ? Math.floor(ts / 1000) : Math.floor(ts);
}

export function buildRangeChartContext(
  input: ChartRangeContextInput,
): ChartCopilotTelemetryPacket {
  const { venue, symbol, interval, candles, aiRange } = input;
  const hasRange = Boolean(
    aiRange &&
    Number.isFinite(aiRange.startTime) &&
    Number.isFinite(aiRange.endTime),
  );
  const startSec = hasRange
    ? Math.min(aiRange!.startTime, aiRange!.endTime)
    : candles.length > 0
      ? candles[0].time
      : 0;
  const endSec = hasRange
    ? Math.max(aiRange!.startTime, aiRange!.endTime)
    : candles.length > 0
      ? candles[candles.length - 1].time
      : 0;

  let sliceStartIdx = 0;
  let sliceEndIdx = candles.length - 1;
  let rangeBars: readonly Candle[] = candles;
  if (hasRange && candles.length > 0) {
    const filtered: Candle[] = [];
    let firstIdx = -1;
    let lastIdx = -1;
    for (let i = 0; i < candles.length; i++) {
      const t = candles[i].time;
      if (t >= startSec && t <= endSec) {
        if (firstIdx < 0) firstIdx = i;
        lastIdx = i;
        filtered.push(candles[i]);
      }
    }
    if (filtered.length > 0) {
      rangeBars = filtered;
      sliceStartIdx = firstIdx;
      sliceEndIdx = lastIdx;
    } else {
      // Fallback to nearest bars bracketing the selected timestamps
      let lo = 0;
      for (let i = 0; i < candles.length; i++) {
        if (candles[i].time <= startSec) lo = i;
      }
      let hi = Math.min(candles.length - 1, lo + 1);
      for (let i = lo; i < candles.length; i++) {
        hi = i;
        if (candles[i].time >= endSec) break;
      }
      sliceStartIdx = lo;
      sliceEndIdx = hi;
      rangeBars = candles.slice(lo, hi + 1);
    }
  }

  const barCount = rangeBars.length;
  let openPx = 0;
  let closePx = input.markPrice && input.markPrice > 0 ? input.markPrice : 0;
  let highPx = -Infinity;
  let lowPx = Infinity;
  let highTime = 0;
  let lowTime = 0;
  let totalVol = 0;
  for (const b of rangeBars) {
    if (openPx === 0) openPx = b.open;
    closePx = b.close;
    if (b.high > highPx) {
      highPx = b.high;
      highTime = b.time;
    }
    if (b.low < lowPx) {
      lowPx = b.low;
      lowTime = b.time;
    }
    totalVol += Math.max(0, b.volume || 0);
  }
  if (!Number.isFinite(highPx)) highPx = closePx;
  if (!Number.isFinite(lowPx)) lowPx = closePx;
  const pctChange = openPx > 0 ? ((closePx - openPx) / openPx) * 100 : 0;

  // Compare range average bar volume vs prior window average
  let volRatioStr = "";
  if (barCount > 0 && sliceStartIdx > 0) {
    const priorStart = Math.max(0, sliceStartIdx - Math.max(barCount, 20));
    const priorBars = candles.slice(priorStart, sliceStartIdx);
    if (priorBars.length > 0) {
      const priorAvg =
        priorBars.reduce((acc, b) => acc + Math.max(0, b.volume || 0), 0) /
        priorBars.length;
      const curAvg = totalVol / barCount;
      if (priorAvg > 0) {
        volRatioStr = ` (${(curAvg / priorAvg).toFixed(2)}x prior avg/bar)`;
      }
    }
  }

  const lines: string[] = [
    `Active Chart Telemetry — ${symbol} (${venue}) · Timeframe ${interval}${input.replayActive ? " [REPLAY]" : ""}`,
  ];
  if (input.markPrice && input.markPrice > 0) {
    lines.push(`Current Live Mark: ${formatMarketPrice(input.markPrice)}`);
  }

  if (barCount > 0) {
    const scopeLabel = hasRange
      ? `Selected Range: ${fmtIsoMinute(startSec)} -> ${fmtIsoMinute(endSec)} (${barCount} bars)`
      : `Visible Chart Window: ${fmtIsoMinute(rangeBars[0].time)} -> ${fmtIsoMinute(rangeBars[barCount - 1].time)} (${barCount} bars)`;
    lines.push(scopeLabel);
    lines.push(
      `Price Action: Open ${formatMarketPrice(openPx)} -> Close ${formatMarketPrice(closePx)} (${pctChange >= 0 ? "+" : ""}${pctChange.toFixed(2)}%) | High ${formatMarketPrice(highPx)} (${fmtIsoMinute(highTime)}) | Low ${formatMarketPrice(lowPx)} (${fmtIsoMinute(lowTime)}) | Total Vol ${totalVol.toFixed(2)}${volRatioStr}`,
    );

    // Compact sampled OHLCV sequence inside the selected range (max 10 points)
    const sampleStep = Math.max(1, Math.ceil(barCount / 10));
    const samples: string[] = [];
    for (let i = 0; i < barCount; i += sampleStep) {
      const b = rangeBars[i];
      samples.push(
        `${fmtIsoMinute(b.time)} O:${formatMarketPrice(b.open)} H:${formatMarketPrice(b.high)} L:${formatMarketPrice(b.low)} C:${formatMarketPrice(b.close)} V:${b.volume.toFixed(1)}`,
      );
    }
    const lastBar = rangeBars[barCount - 1];
    if (barCount > 1 && (barCount - 1) % sampleStep !== 0) {
      samples.push(
        `${fmtIsoMinute(lastBar.time)} O:${formatMarketPrice(lastBar.open)} H:${formatMarketPrice(lastBar.high)} L:${formatMarketPrice(lastBar.low)} C:${formatMarketPrice(lastBar.close)} V:${lastBar.volume.toFixed(1)}`,
      );
    }
    lines.push(`Sampled Bars (${samples.length}):\n  ${samples.join("\n  ")}`);
  }

  const chartOnly = [
    lines[0],
    ...lines.slice(1).filter((line) => !line.startsWith("Current Live Mark:")),
  ].join("\n");
  // Active Indicators & Plotted Strategy Series
  const indicatorNames = new Set<string>();
  for (const name of input.activeIndicatorNames ?? []) {
    const clean = name.trim();
    if (clean) indicatorNames.add(clean);
  }
  if (input.scriptName?.trim()) {
    indicatorNames.add(input.scriptName.trim());
  }

  const plotSummaries: string[] = [];
  const plotTimes = input.scriptTimes ?? [];
  for (const plot of (input.scriptPlots ?? []).slice(0, 16)) {
    const label = (plot.name || "Plot").trim();
    indicatorNames.add(label);
    const vals = plot.values ?? [];
    if (vals.length === 0) continue;
    let pStart: number | null = null;
    let pEnd: number | null = null;
    let pMin = Infinity;
    let pMax = -Infinity;
    const len =
      plotTimes.length > 0
        ? Math.min(plotTimes.length, vals.length)
        : vals.length;
    for (let i = 0; i < len; i++) {
      const v = vals[i];
      if (v === null || v === undefined || !Number.isFinite(v)) continue;
      if (hasRange && plotTimes.length === len) {
        const t = plotTimes[i];
        if (t < startSec || t > endSec) continue;
      } else if (!hasRange && i < Math.max(0, len - 24)) {
        continue;
      }
      if (pStart === null) pStart = v;
      pEnd = v;
      if (v < pMin) pMin = v;
      if (v > pMax) pMax = v;
    }
    if (pStart !== null && pEnd !== null) {
      plotSummaries.push(
        `${label}: start=${formatMarketPrice(pStart)}, end=${formatMarketPrice(pEnd)}, min=${formatMarketPrice(pMin)}, max=${formatMarketPrice(pMax)}`,
      );
    }
  }
  if (indicatorNames.size > 0 || plotSummaries.length > 0) {
    lines.push(
      `Active Indicators & Strategies (${indicatorNames.size}): ${Array.from(indicatorNames).slice(0, 16).join(", ")}`,
    );
    if (plotSummaries.length > 0) {
      lines.push(`Indicator Values in Scope:\n  ${plotSummaries.join("\n  ")}`);
    }
  }

  // Strategy Signals in scope
  const signalHits: string[] = [];
  for (const sig of input.scriptSignals ?? []) {
    const bars = sig.bars ?? [];
    const len = Math.min(bars.length, candles.length);
    for (let i = sliceStartIdx; i <= Math.min(sliceEndIdx, len - 1); i++) {
      if (bars[i]) {
        const c = candles[i];
        signalHits.push(
          `${sig.kind.toUpperCase()} @ ${fmtIsoMinute(c.time)} (${formatMarketPrice(c.close)})`,
        );
      }
    }
  }
  if (signalHits.length > 0) {
    lines.push(
      `Strategy Signals in Scope: ${signalHits.slice(-10).join(" | ")}`,
    );
  }

  // Active Chart Layers
  const activeLayers: string[] = [];
  if (input.volumeProfileMode && input.volumeProfileMode !== "off") {
    activeLayers.push(`Volume Profile (${input.volumeProfileMode})`);
    const vp = computeVolumeProfile(
      rangeBars.length >= 2 ? rangeBars : candles,
      "visible",
      24,
    );
    if (vp) {
      lines.push(
        `Layer [Volume Profile]: POC ${formatMarketPrice(vp.poc)} | VAH ${formatMarketPrice(vp.vah)} | VAL ${formatMarketPrice(vp.val)}`,
      );
    }
  }
  if (input.showSmcStructure || input.showFvgZones || input.showSessionSweeps) {
    const smcFlags: string[] = [];
    if (input.showSmcStructure) smcFlags.push("BOS/CHoCH");
    if (input.showFvgZones) smcFlags.push("FVG");
    if (input.showSessionSweeps) smcFlags.push("Session Sweeps");
    activeLayers.push(`Market Structure (${smcFlags.join("+")})`);
    const smc = computeMarketStructure(candles);
    const parts: string[] = [];
    const breaks = smc.breaks
      .filter(
        (b) => !hasRange || (b.breakTime >= startSec && b.breakTime <= endSec),
      )
      .slice(-4);
    if (breaks.length > 0) {
      parts.push(
        `Breaks: ${breaks.map((b) => `${b.kind} ${b.direction} @ ${formatMarketPrice(b.price)}`).join(", ")}`,
      );
    }
    const fvgs = smc.fvgs
      .filter(
        (f) =>
          !f.mitigated &&
          (!hasRange || (f.startTime >= startSec && f.startTime <= endSec)),
      )
      .slice(-4);
    if (fvgs.length > 0) {
      parts.push(
        `Unfilled FVGs: ${fvgs.map((f) => `${f.direction} ${formatMarketPrice(f.bottom)}-${formatMarketPrice(f.top)}`).join(", ")}`,
      );
    }
    const sweeps = smc.sweeps
      .filter(
        (s) => !hasRange || (s.sweepTime >= startSec && s.sweepTime <= endSec),
      )
      .slice(-4);
    if (sweeps.length > 0) {
      parts.push(
        `Sweeps: ${sweeps.map((s) => `${s.label} ${s.side} @ ${formatMarketPrice(s.levelPrice)}`).join(", ")}`,
      );
    }
    if (parts.length > 0) {
      lines.push(`Layer [Market Structure]: ${parts.join(" | ")}`);
    }
  }
  if (input.showOiFundingPane || input.showCompositePane) {
    if (input.showOiFundingPane) activeLayers.push("OI & Funding");
    if (input.showCompositePane) activeLayers.push("CVD Flow");
    const hist = input.compositeHistory ?? [];
    const scoped = hasRange
      ? hist.filter((pt) => {
          const ts = normSec(pt.time);
          return ts >= startSec && ts <= endSec;
        })
      : hist.slice(-16);
    const tail =
      scoped.length > 0 ? scoped[scoped.length - 1] : hist[hist.length - 1];
    const head = scoped.length > 0 ? scoped[0] : tail;
    if (tail) {
      const oiDelta =
        head && tail ? tail.openInterestUsd - head.openInterestUsd : 0;
      const tailCvd = tail.perpCvdUsd ?? tail.cvdUsd ?? 0;
      const headCvd = head ? (head.perpCvdUsd ?? head.cvdUsd ?? 0) : tailCvd;
      const cvdDelta = tailCvd - headCvd;
      const basisVal = tail.basisBps ?? 0;
      lines.push(
        `Layer [Derivatives/Flow]: OI $${(tail.openInterestUsd / 1e6).toFixed(2)}M (Δ ${oiDelta >= 0 ? "+" : ""}$${(oiDelta / 1e6).toFixed(2)}M) | Funding ${(tail.fundingRate * 100).toFixed(4)}% | Basis ${basisVal.toFixed(1)} bps | Perp CVD Δ ${cvdDelta >= 0 ? "+" : ""}${(cvdDelta / 1e6).toFixed(2)}M`,
      );
    }
  }
  if (input.estimatedLiqMap && input.estimatedLiqMap.buckets?.length > 0) {
    activeLayers.push("Liq Map");
    const topClusters = [...input.estimatedLiqMap.buckets]
      .sort(
        (a, b) => b.longLiqUsd + b.shortLiqUsd - (a.longLiqUsd + a.shortLiqUsd),
      )
      .slice(0, 4)
      .map(
        (lv) =>
          `${formatMarketPrice(lv.price)} (L:$${(lv.longLiqUsd / 1e6).toFixed(1)}M / S:$${(lv.shortLiqUsd / 1e6).toFixed(1)}M)`,
      );
    lines.push(`Layer [Liquidation Clusters]: ${topClusters.join(" | ")}`);
  }
  if (input.showHeatmap) activeLayers.push("Orderbook Heatmap");
  if (input.showTPO) activeLayers.push("TPO Profile");
  if (input.showOnCandleFootprint) activeLayers.push("Candle Footprint");
  if (activeLayers.length > 0) {
    lines.push(
      `Enabled Layers (${activeLayers.length}): ${activeLayers.join(", ")}`,
    );
  }

  // Drawings in or near scope
  const drawingNotes: string[] = [];
  for (const d of (input.drawings ?? []).slice(-12)) {
    const p1 = d.p1?.price ? formatMarketPrice(d.p1.price) : "";
    const p2 = d.p2?.price ? ` -> ${formatMarketPrice(d.p2.price)}` : "";
    const txt = d.label?.trim() ? ` "${d.label.trim().slice(0, 40)}"` : "";
    drawingNotes.push(`${d.kind}(${p1}${p2}${txt})`);
  }
  if (drawingNotes.length > 0) {
    lines.push(
      `Chart Drawings (${drawingNotes.length}): ${drawingNotes.join(", ")}`,
    );
  }

  // News & Macro Calendar Events around the range (±12h buffer when range selected)
  const eventBuf = hasRange ? 12 * 3600 : 72 * 3600;
  const evMin = startSec - eventBuf;
  const evMax = endSec + eventBuf;
  const matchedNews: string[] = [];
  for (const pin of input.eventPins ?? []) {
    const t = normSec(pin.time || 0);
    if (t >= evMin && t <= evMax) {
      matchedNews.push(
        `[${fmtIsoMinute(t)}] (${pin.sentiment || "neutral"} · ${pin.sourceName || "news"}) ${pin.title.slice(0, 110)}`,
      );
    }
    if (matchedNews.length >= 8) break;
  }
  const matchedMacro: string[] = [];
  for (const ev of input.calendarEvents ?? []) {
    const t = normSec(ev.time || 0);
    if (t >= evMin && t <= evMax) {
      const vals = [
        ev.forecast ? `fcst=${ev.forecast}` : "",
        ev.previous ? `prev=${ev.previous}` : "",
      ]
        .filter(Boolean)
        .join(" ");
      matchedMacro.push(
        `[${fmtIsoMinute(t)}] (${ev.impact}/${ev.country}) ${ev.title}${vals ? ` [${vals}]` : ""}`,
      );
    }
    if (matchedMacro.length >= 8) break;
  }
  if (matchedNews.length > 0) {
    lines.push(`News Events Near Range:\n  ${matchedNews.join("\n  ")}`);
  }
  if (matchedMacro.length > 0) {
    lines.push(`Economic Calendar Near Range:\n  ${matchedMacro.join("\n  ")}`);
  }

  // Open positions, orders & running tasks on this chart
  if (input.livePositionSummary?.trim()) {
    lines.push(`Open Position: ${input.livePositionSummary.trim()}`);
  }
  if (input.openOrdersSummary?.trim()) {
    lines.push(`Open Orders: ${input.openOrdersSummary.trim()}`);
  }
  if (input.taskOverlays && input.taskOverlays.length > 0) {
    const tStr = input.taskOverlays
      .slice(0, 6)
      .map((tk) => `${tk.name} (${tk.status})`)
      .join(", ");
    lines.push(`Active Automated Tasks on Chart: ${tStr}`);
  }

  let hiddenContext = lines.join("\n");
  if (hiddenContext.length > 10_000) {
    hiddenContext =
      hiddenContext.slice(0, 9_960) + "\n...[telemetry truncated]";
  }

  const pctTag = `${pctChange >= 0 ? "+" : ""}${pctChange.toFixed(2)}%`;
  const badgeLabel = hasRange
    ? `${symbol} ${interval} · ${fmtShortRangeTime(startSec)} → ${fmtShortRangeTime(endSec)} (${pctTag})`
    : `${symbol} ${interval} · ${barCount} bars (${pctTag})`;

  return {
    badgeLabel,
    chartOnly,
    hiddenContext,
    hasRange,
    startTime: hasRange ? startSec : undefined,
    endTime: hasRange ? endSec : undefined,
    barCount,
    pctChange,
    indicatorCount: indicatorNames.size,
    layerCount: activeLayers.length,
    eventCount: matchedNews.length + matchedMacro.length,
  };
}
