import {
  formatMarketPrice,
  type Candle,
  type ChartDrawing,
} from "../../market-data";
import type { ScriptSignalMarker } from "../../quantlab-desk";
import { computeVolumeProfile } from "./volume-profile";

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
