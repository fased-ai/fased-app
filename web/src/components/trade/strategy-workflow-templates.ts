import type { ExecMode, ScheduleKind, WorkflowGraph } from "../../tasks";

export interface StrategyWorkflowTemplate {
  id: string;
  name: string;
  description: string;
  scheduleKind: ScheduleKind;
  intervalSec: number;
  execMode: ExecMode;
  macroBlackoutMin?: number;
}

export const TRADE_WORKFLOW_SEED_KEY = "fased.trade.workflow.seed.v1";

export const STRATEGY_WORKFLOW_TEMPLATES: readonly StrategyWorkflowTemplate[] =
  [
    {
      id: "wf-grid-mm",
      name: "Grid Range Market-Maker",
      description:
        "Maintains a neutral 6-level bid/ask grid ladder bounded by live candles.",
      scheduleKind: "interval",
      intervalSec: 300,
      execMode: "standalone",
    },
    {
      id: "wf-smart-dca",
      name: "Smart DCA Accumulator",
      description:
        "Scales into dips when candle drawdown hits target threshold and notifies on fill.",
      scheduleKind: "interval",
      intervalSec: 900,
      execMode: "standalone",
    },
    {
      id: "wf-twap-macro",
      name: "TWAP + Macro Guard",
      description:
        "Slices institutional orders over time with automatic 30m CPI/FOMC risk blackout.",
      scheduleKind: "interval",
      intervalSec: 300,
      execMode: "standalone",
      macroBlackoutMin: 30,
    },
    {
      id: "wf-fasedscript-live",
      name: "FasedScript Signal Bot",
      description:
        "Evaluates FasedScript long/short signals with optional AI risk gate and real Paper/Live routing.",
      scheduleKind: "interval",
      intervalSec: 300,
      execMode: "hybrid",
    },
    {
      id: "wf-grok-breakout",
      name: "Grok / LLM Sentiment Breakout",
      description:
        "Evaluates WorldIntel & orderflow via Grok / LLM governor before routing execution.",
      scheduleKind: "event",
      intervalSec: 300,
      execMode: "hybrid",
    },
    {
      id: "wf-tv-webhook",
      name: "TradingView Webhook Runner",
      description:
        "Routes verified inbound TradingView alerts through AI risk gate into Paper or Live execution.",
      scheduleKind: "event",
      intervalSec: 300,
      execMode: "hybrid",
    },
  ];

export function buildStrategyWorkflowGraph(
  templateId: string,
  opts: {
    venue: string;
    symbol: string;
    interval?: string;
    scriptId?: string;
    scriptName?: string;
    lowerPrice?: number;
    upperPrice?: number;
    levels?: number;
  },
): WorkflowGraph {
  const cleanVenue = opts.venue || "hyperliquid";
  const rawSym = (opts.symbol || "BTC").trim();
  const cleanSym =
    cleanVenue.trim().toLowerCase() === "solana"
      ? rawSym
      : rawSym.includes(":")
        ? (() => {
            const [dex, coin] = rawSym.split(":", 2);
            return `${dex.toLowerCase()}:${(coin || "").toUpperCase()}`;
          })()
        : rawSym.toUpperCase();
  const cleanInterval = opts.interval?.trim() || "15m";
  const cleanScriptId = opts.scriptId?.trim() || "ema-rsi-trend";
  const cleanScriptName = opts.scriptName?.trim() || cleanScriptId;

  switch (templateId) {
    case "wf-fasedscript-live":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "interval",
            label: "5m Signal Tick",
            x: 40,
            y: 80,
          },
          {
            id: "feed",
            kind: "data",
            subtype: "market_candle",
            label: `${cleanSym} Candles`,
            x: 280,
            y: 80,
            config: {
              venue: cleanVenue,
              symbol: cleanSym,
              interval: cleanInterval,
            },
          },
          {
            id: "cond",
            kind: "condition",
            subtype: "fasedscript",
            label: cleanScriptName.slice(0, 32),
            x: 520,
            y: 80,
            config: {
              scriptId: cleanScriptId,
              venue: cleanVenue,
              symbol: cleanSym,
              interval: cleanInterval,
              evalMode: "bar_close",
            },
          },
          {
            id: "gov",
            kind: "ai_governor",
            subtype: "llm_eval",
            label: "AI Risk Gate",
            x: 760,
            y: 80,
            config: {
              provider: "auto",
              failClosed: true,
              prompt: `Validate ${cleanSym} signal regime before routing.`,
            },
          },
          {
            id: "act",
            kind: "action",
            subtype: "trade_order",
            label: "Route Order",
            x: 1000,
            y: 80,
            config: { orderType: "market", notionalUsd: 250 },
          },
          {
            id: "ref",
            kind: "reflect",
            subtype: "reflect_4gate",
            label: "Self-Learn",
            x: 1240,
            y: 80,
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "feed", condition: "always" },
          { id: "e2", source: "feed", target: "cond", condition: "on_success" },
          { id: "e3", source: "cond", target: "gov", condition: "on_signal" },
          { id: "e4", source: "gov", target: "act", condition: "on_signal" },
          { id: "e5", source: "act", target: "ref", condition: "on_success" },
        ],
      };

    case "wf-smart-dca":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "interval",
            label: "15m DCA Check",
            x: 40,
            y: 80,
          },
          {
            id: "feed",
            kind: "data",
            subtype: "market_candle",
            label: `${cleanSym} Candles`,
            x: 280,
            y: 80,
            config: { venue: cleanVenue, symbol: cleanSym },
          },
          {
            id: "cond",
            kind: "condition",
            subtype: "dip_filter",
            label: "Dip Filter",
            x: 520,
            y: 80,
            config: { dipPct: 2.0 },
          },
          {
            id: "dca",
            kind: "action",
            subtype: "dca_buy",
            label: "DCA Accumulate",
            x: 760,
            y: 80,
            config: { amountUsd: 100, dipPct: 2.0, maxOrders: 5 },
          },
          {
            id: "note",
            kind: "notify",
            subtype: "notify_alert",
            label: "DCA Alert",
            x: 1000,
            y: 80,
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "feed", condition: "always" },
          { id: "e2", source: "feed", target: "cond", condition: "on_success" },
          { id: "e3", source: "cond", target: "dca", condition: "on_signal" },
          { id: "e4", source: "dca", target: "note", condition: "on_success" },
        ],
      };

    case "wf-twap-macro":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "interval",
            label: "5m TWAP Slice",
            x: 40,
            y: 80,
          },
          {
            id: "candle",
            kind: "data",
            subtype: "market_candle",
            label: `${cleanSym} 15m Price`,
            x: 240,
            y: 80,
            config: { venue: cleanVenue, symbol: cleanSym, interval: "15m" },
          },
          {
            id: "flow",
            kind: "data",
            subtype: "orderflow_composite",
            label: `${cleanSym} Composite`,
            x: 460,
            y: 80,
            config: { base: cleanSym, windowSec: 3600 },
          },
          {
            id: "twap",
            kind: "action",
            subtype: "twap_order",
            label: "TWAP Execution",
            x: 680,
            y: 80,
            config: {
              side: "buy",
              totalUsd: 600,
              slices: 6,
              durationMin: 30,
            },
          },
          {
            id: "note",
            kind: "notify",
            subtype: "notify_alert",
            label: "Slice Summary",
            x: 900,
            y: 80,
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "candle", condition: "always" },
          {
            id: "e2",
            source: "candle",
            target: "flow",
            condition: "on_success",
          },
          { id: "e3", source: "flow", target: "twap", condition: "on_success" },
          { id: "e4", source: "twap", target: "note", condition: "on_success" },
        ],
      };

    case "wf-grok-breakout":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "event",
            label: "Catalyst Event",
            x: 40,
            y: 80,
          },
          {
            id: "news",
            kind: "data",
            subtype: "world_intel",
            label: "WorldIntel Feed",
            x: 280,
            y: 80,
          },
          {
            id: "grok",
            kind: "ai_governor",
            subtype: "grok_sentiment",
            label: "Grok / LLM Signal",
            x: 520,
            y: 80,
            config: {
              provider: "xai",
              model: "grok-3",
              failClosed: true,
              prompt: `Assess ${cleanSym} breakout momentum, funding, and event risk.`,
            },
          },
          {
            id: "act",
            kind: "action",
            subtype: "trade_order",
            label: "Route Signal",
            x: 760,
            y: 80,
          },
          {
            id: "ref",
            kind: "reflect",
            subtype: "reflect_4gate",
            label: "Self-Learn",
            x: 1000,
            y: 80,
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "news", condition: "always" },
          { id: "e2", source: "news", target: "grok", condition: "on_success" },
          { id: "e3", source: "grok", target: "act", condition: "on_signal" },
          { id: "e4", source: "act", target: "ref", condition: "on_success" },
        ],
      };

    case "wf-tv-webhook":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "webhook",
            label: "TradingView Webhook",
            x: 40,
            y: 80,
            config: { eventFilter: "webhook.tradingview" },
          },
          {
            id: "gov",
            kind: "ai_governor",
            subtype: "llm_eval",
            label: "AI Risk Gate",
            x: 280,
            y: 80,
            config: {
              provider: "auto",
              failClosed: true,
              prompt: `Verify inbound ${cleanSym} TradingView signal against exposure & volatility.`,
            },
          },
          {
            id: "act",
            kind: "action",
            subtype: "trade_order",
            label: "Route Order",
            x: 520,
            y: 80,
            config: { orderType: "market", notionalUsd: 250 },
          },
          {
            id: "note",
            kind: "notify",
            subtype: "notify_alert",
            label: "Alert Dispatch",
            x: 760,
            y: 80,
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "gov", condition: "always" },
          {
            id: "e2",
            source: "gov",
            target: "act",
            condition: "on_signal",
            sourcePort: "true",
          },
          {
            id: "e3",
            source: "act",
            target: "note",
            condition: "on_success",
          },
        ],
      };

    default:
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "interval",
            label: "5m Grid Tick",
            x: 40,
            y: 80,
          },
          {
            id: "feed",
            kind: "data",
            subtype: "market_candle",
            label: `${cleanSym} Candles`,
            x: 280,
            y: 80,
            config: { venue: cleanVenue, symbol: cleanSym },
          },
          {
            id: "grid",
            kind: "action",
            subtype: "grid_ladder",
            label: "Grid Ladder",
            x: 520,
            y: 80,
            config: {
              lowerPrice: opts.lowerPrice ?? 0,
              upperPrice: opts.upperPrice ?? 0,
              levels: opts.levels ?? 6,
              totalUsd: 1000,
              side: "neutral",
            },
          },
          {
            id: "ref",
            kind: "reflect",
            subtype: "reflect_4gate",
            label: "Self-Learn",
            x: 760,
            y: 80,
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "feed", condition: "always" },
          { id: "e2", source: "feed", target: "grid", condition: "on_success" },
          { id: "e3", source: "grid", target: "ref", condition: "on_success" },
        ],
      };
  }
}
