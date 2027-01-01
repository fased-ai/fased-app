import { buildStrategyTaskDraft } from "../../hub-library";
import { isActiveTradeVenue } from "../../market-data";
import {
  researchLabels,
  type ExecMode,
  type ScheduleKind,
  type WorkflowGraph,
} from "../../tasks";
import type { IntelEvent, PredictionMarket } from "../../news";

export interface StrategyWorkflowTemplate {
  id: string;
  name: string;
  description: string;
  category?: "trading" | "news" | "research";
  eventFilter?: string;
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
      id: "wf-news-briefing",
      name: "Sourced news briefing",
      description:
        "Review recent headlines and prepare a cited report. Select a local model and use Run now.",
      category: "research",
      scheduleKind: "interval",
      intervalSec: 300,
      execMode: "ai",
    },
    {
      id: "wf-strategy-review",
      name: "Strategy review",
      description:
        "Challenge a closed-bar FasedScript signal and draft a review. Select a local model and use Run now.",
      category: "research",
      scheduleKind: "interval",
      intervalSec: 300,
      execMode: "ai",
    },
    {
      id: "wf-tv-webhook",
      name: "TradingView Webhook Runner",
      description:
        "Routes verified inbound TradingView alerts through AI risk gate into Paper or Live execution.",
      category: "trading",
      eventFilter: "webhook.tradingview",
      scheduleKind: "event",
      intervalSec: 300,
      execMode: "hybrid",
    },
    {
      id: "wf-news-macro-hl-poly-hedge",
      name: "Macro / Geo Lead-Lag (HL + Polymarket)",
      description:
        "Triggers on fast-lane macro/geopolitical catalysts, corroborates multi-wire clusters, runs AI thesis, and pairs a perp entry with a Polymarket hedge.",
      category: "news",
      eventFilter: "news.fast",
      scheduleKind: "event",
      intervalSec: 60,
      execMode: "hybrid",
    },
    {
      id: "wf-news-exploit-circuit-breaker",
      name: "Exploit / Depeg Circuit Breaker",
      description:
        "Zero-AI deterministic circuit breaker that checks portfolio exposure and flattens or pauses bots when verified exploit/depeg wires fire.",
      category: "news",
      eventFilter: "news.fast",
      scheduleKind: "event",
      intervalSec: 30,
      execMode: "standalone",
    },
    {
      id: "wf-news-poly-spread-guard",
      name: "Polymarket Rule-Audited Spread Guard",
      description:
        "Reacts to prediction odds shifts, hydrates verbatim resolution rules with a Skeptic auditor, and routes paper-first Polymarket limit orders.",
      category: "news",
      eventFilter: "prediction.odds_shift",
      scheduleKind: "event",
      intervalSec: 60,
      execMode: "hybrid",
    },
    {
      id: "wf-news-listing-orderflow",
      name: "Listing Momentum + Orderflow",
      description:
        "Guards against priced-in listing spikes, requires live CVD orderflow alignment, and limits entries to approved wallet routes under per-story risk caps.",
      category: "news",
      eventFilter: "news.fast",
      scheduleKind: "event",
      intervalSec: 60,
      execMode: "standalone",
    },
    {
      id: "wf-news-macro-blackout-sizer",
      name: "Macro Blackout Regime Sizer",
      description:
        "Tightens stops and scales down correlated portfolio exposure automatically when high-impact CPI/FOMC/central bank releases cluster.",
      category: "news",
      eventFilter: "world.urgent",
      scheduleKind: "event",
      intervalSec: 120,
      execMode: "standalone",
      macroBlackoutMin: 30,
    },
  ];

// Older saved handoffs reference these two approved News workflows by their former IDs.
export function strategyTemplate(id: string) {
  const current =
    id === "wf-news-poly-kalshi-spread-guard"
      ? "wf-news-poly-spread-guard"
      : id === "wf-news-cex-listing-orderflow"
        ? "wf-news-listing-orderflow"
        : id;
  return STRATEGY_WORKFLOW_TEMPLATES.find((t) => t.id === current);
}

export const studioPageSize = 15;

// Replace the affected workflow from the mutation response. Keep the other
// goal pages intact and bound each page like the initial list request.
export function applyStudioTask<
  T extends { id: string; goalDomain: string; updatedAt: number },
>(rows: T[], task: T): T[] {
  const current = rows.find((row) => row.id === task.id);
  if (current && current.updatedAt > task.updatedAt) return rows;
  if (current && current.goalDomain === task.goalDomain)
    return rows.map((row) => (row.id === task.id ? task : row));
  let count = 1;
  return [
    task,
    ...rows.filter(
      (row) =>
        row.id !== task.id &&
        (row.goalDomain !== task.goalDomain || ++count <= studioPageSize),
    ),
  ];
}

export function workflowSymbol(venue: string, symbol: string) {
  const raw = (symbol || "BTC").trim();
  if (venue.trim().toLowerCase() === "solana") return raw;
  if (!raw.includes(":")) return raw.toUpperCase();
  const [dex, coin] = raw.split(":", 2);
  return dex.toLowerCase() + ":" + coin.toUpperCase();
}

// Only the version opened in the editor authorizes replacing an existing ID.
// New, imported and renamed scripts must claim an unused destination.
export function studioSaveRevision(
  selected: { id: string; revision?: string } | null,
  id: string,
) {
  return selected?.id === id && selected.revision ? selected.revision : "0";
}

export function buildStudioDraft(
  saved:
    | { id: string; name: string; source: string; sourceDigest?: string }
    | undefined,
  opts: {
    scriptId: string;
    scriptName: string;
    source: string;
    venue: string;
    symbol: string;
    interval: string;
    triggerMode: "bar_close" | "webhook";
    limit: number;
    params: Record<string, number>;
    dailyLossCapUsd: number;
  },
) {
  if (
    !saved ||
    !saved.id ||
    !/^[a-f0-9]{64}$/.test(saved.sourceDigest ?? "") ||
    saved.id !== opts.scriptId ||
    saved.source !== opts.source ||
    saved.name !== opts.scriptName
  )
    return;
  const venue = opts.venue.trim().toLowerCase();
  const symbol = workflowSymbol(venue, opts.symbol);
  const interval = opts.interval.trim().toLowerCase();
  if (
    !venue ||
    !opts.symbol.trim() ||
    !/^(1m|5m|15m|30m|1h|4h|1d)$/.test(interval) ||
    !Number.isFinite(opts.dailyLossCapUsd) ||
    opts.dailyLossCapUsd < 0 ||
    Object.values(opts.params).some((value) => !Number.isFinite(value))
  )
    throw new Error("Invalid strategy settings");
  const seed = buildStrategyTaskDraft({
    scriptId: saved.id,
    scriptName: saved.name,
    venue,
    symbol,
    interval,
    description: `Run ${saved.name} (${saved.id}) on ${venue} ${symbol} ${interval} with bounded risk checks.`,
  });
  const webhook = opts.triggerMode === "webhook";
  return {
    ...seed,
    name: `${saved.name} · ${symbol}`.slice(0, 64),
    symbol,
    scheduleKind: webhook ? ("event" as const) : ("interval" as const),
    intervalSec: webhook ? undefined : seed.intervalSec,
    eventFilter: webhook ? "webhook.tradingview" : undefined,
    dailyLossCapUsd: opts.dailyLossCapUsd || undefined,
    workflowGraph: buildStrategyWorkflowGraph("wf-fasedscript-live", {
      ...opts,
      scriptDigest: saved.sourceDigest,
      venue,
      symbol,
      interval,
    }),
  };
}

export function buildStrategyWorkflowGraph(
  templateId: string,
  opts: {
    venue: string;
    symbol: string;
    interval?: string;
    triggerMode?: "bar_close" | "webhook";
    scriptId?: string;
    scriptDigest?: string;
    scriptName?: string;
    limit?: number;
    params?: Record<string, number>;
    lowerPrice?: number;
    upperPrice?: number;
    levels?: number;
  },
): WorkflowGraph {
  const cleanVenue = opts.venue.trim().toLowerCase() || "hyperliquid";
  const id = strategyTemplate(templateId)?.id;
  // Only these templates put the selected venue on an order node.
  // Reference feeds remain valid on data nodes.
  if (
    (id === "wf-news-listing-orderflow" ||
      id === "wf-news-macro-hl-poly-hedge") &&
    cleanVenue !== "paper" &&
    !isActiveTradeVenue(cleanVenue)
  )
    throw new Error("Unsupported execution venue");
  const cleanSym = workflowSymbol(cleanVenue, opts.symbol);
  const cleanInterval = opts.interval?.trim() || "15m";
  const cleanScriptId = opts.scriptId?.trim() || "ema-rsi-trend";
  const cleanScriptName = opts.scriptName?.trim() || cleanScriptId;

  switch (id) {
    case "wf-fasedscript-live":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            ...(opts.triggerMode === "webhook"
              ? {
                  subtype: "webhook",
                  label: "TradingView Webhook",
                  config: { eventFilter: "webhook.tradingview" },
                }
              : { subtype: "interval", label: `${cleanInterval} Signal Tick` }),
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
              ...(opts.scriptDigest ? { scriptDigest: opts.scriptDigest } : {}),
              ...(opts.limit !== undefined ? { limit: opts.limit } : {}),
              ...(opts.params ? { params: { ...opts.params } } : {}),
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

    case "wf-news-briefing":
    case "wf-strategy-review": {
      const news = id === "wf-news-briefing";
      const source = news
        ? { kind: "data" as const, subtype: "world_intel", label: "News" }
        : {
            kind: "condition" as const,
            subtype: "fasedscript",
            label: cleanScriptName,
            config: {
              scriptId: cleanScriptId,
              ...(opts.limit !== undefined ? { limit: opts.limit } : {}),
              ...(opts.params ? { params: { ...opts.params } } : {}),
              venue: cleanVenue,
              symbol: workflowSymbol(cleanVenue, opts.symbol),
              interval: opts.interval || "15m",
              evalMode: "bar_close",
            },
          };
      const nodes: WorkflowGraph["nodes"] = [
        { id: "read", x: 40, y: 80, ...source },
        ...(["analysis", "classification", "generation"] as const).map(
          (subtype, i) => ({
            id: subtype,
            kind: "ai_governor" as const,
            subtype,
            label: researchLabels[subtype],
            x: 280 + i * 240,
            y: 80,
            config: {
              provider: "auto",
              prompt: news
                ? "Explain the catalysts and cite the supplied news."
                : "Challenge the strategy signal and explain invalidation.",
            },
          }),
        ),
      ];
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes,
        edges: nodes.slice(1).map((node, i) => ({
          id: "e" + i,
          source: nodes[i].id,
          target: node.id,
          condition: i === 0 ? "always" : "on_success",
        })),
      };
    }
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

    case "wf-news-macro-hl-poly-hedge":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "news_event",
            label: "Fast Macro/Geo Wire",
            x: 40,
            y: 110,
            config: {
              lane: "fast",
              categories: ["macro", "geopolitics", "energy"],
              minImportance: 70,
            },
          },
          {
            id: "gate",
            kind: "condition",
            subtype: "news_gate",
            label: "Credibility & Age Gate",
            x: 260,
            y: 110,
            config: {
              minCredibility: 70,
              minPublishers: 2,
              maxAgeSec: 120,
              excludeNoise: true,
            },
          },
          {
            id: "cluster",
            kind: "data",
            subtype: "story_cluster",
            label: "Story Cluster & Book",
            x: 480,
            y: 110,
            config: { includePredictionBook: true },
          },
          {
            id: "thesis",
            kind: "ai_governor",
            subtype: "news_thesis",
            label: "News Sentinel Thesis",
            x: 700,
            y: 110,
            config: {
              persona: "news_sentinel",
              failClosed: true,
              minMateriality: 75,
              minSurprise: 60,
              prompt: `Evaluate macro/geopolitical shock impact on ${cleanSym} and correlated Polymarket hedge.`,
            },
          },
          {
            id: "perp",
            kind: "action",
            subtype: "trade_order",
            label: `${cleanSym} Perp Entry`,
            x: 940,
            y: 50,
            config: {
              venue: cleanVenue,
              symbol: cleanSym,
              orderType: "market",
              notionalUsd: 250,
            },
          },
          {
            id: "poly",
            kind: "action",
            subtype: "polymarket_order",
            label: "Polymarket Tail Hedge",
            x: 940,
            y: 170,
            config: {
              side: "buy",
              outcome: "YES",
              maxUsd: 100,
              paperOnly: true,
            },
          },
          {
            id: "eval",
            kind: "reflect",
            subtype: "news_outcome_eval",
            label: "Outcome & Brier Eval",
            x: 1180,
            y: 110,
            config: { horizons: ["15m", "4h", "24h"] },
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "gate", condition: "always" },
          {
            id: "e2",
            source: "gate",
            target: "cluster",
            condition: "on_signal",
            sourcePort: "true",
          },
          {
            id: "e3",
            source: "cluster",
            target: "thesis",
            condition: "on_success",
          },
          {
            id: "e4",
            source: "thesis",
            target: "perp",
            condition: "on_signal",
            sourcePort: "true",
          },
          {
            id: "e5",
            source: "thesis",
            target: "poly",
            condition: "on_signal",
            sourcePort: "true",
          },
          { id: "e6", source: "perp", target: "eval", condition: "on_success" },
          { id: "e7", source: "poly", target: "eval", condition: "on_success" },
        ],
      };

    case "wf-news-exploit-circuit-breaker":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "news_event",
            label: "Exploit / Depeg Alert",
            x: 40,
            y: 90,
            config: {
              lane: "fast",
              catalyst: "exploit",
              minImportance: 75,
            },
          },
          {
            id: "gate",
            kind: "condition",
            subtype: "news_gate",
            label: "Zero-AI Source Gate",
            x: 270,
            y: 90,
            config: {
              minCredibility: 75,
              maxAgeSec: 90,
              excludeNoise: true,
            },
          },
          {
            id: "exp",
            kind: "data",
            subtype: "portfolio_exposure",
            label: "Portfolio Exposure",
            x: 500,
            y: 90,
            config: { symbol: cleanSym },
          },
          {
            id: "risk",
            kind: "action",
            subtype: "risk_action",
            label: "Flatten & Pause Bots",
            x: 730,
            y: 90,
            config: {
              action: "flatten_symbol",
              pauseBots: true,
              reduceOnly: true,
            },
          },
          {
            id: "note",
            kind: "notify",
            subtype: "notify_alert",
            label: "Emergency Alert",
            x: 960,
            y: 90,
            config: { severity: "critical" },
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "gate", condition: "always" },
          {
            id: "e2",
            source: "gate",
            target: "exp",
            condition: "on_signal",
            sourcePort: "true",
          },
          { id: "e3", source: "exp", target: "risk", condition: "on_success" },
          { id: "e4", source: "risk", target: "note", condition: "always" },
        ],
      };

    case "wf-news-poly-spread-guard":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "prediction_shift",
            label: "Odds Shift >= 8%",
            x: 40,
            y: 90,
            config: { minDeltaPct: 8, windowMin: 15 },
          },
          {
            id: "book",
            kind: "data",
            subtype: "prediction_book",
            label: "Hydrate Book & Rules",
            x: 260,
            y: 90,
            config: { hydrateRules: true },
          },
          {
            id: "priced",
            kind: "condition",
            subtype: "priced_in_guard",
            label: "Priced-In Guard",
            x: 480,
            y: 90,
            config: { maxImpliedProb: 0.88, minSpreadEdgePct: 3 },
          },
          {
            id: "skeptic",
            kind: "ai_governor",
            subtype: "news_thesis",
            label: "Skeptic Rule Auditor",
            x: 700,
            y: 90,
            config: {
              persona: "skeptic",
              failClosed: true,
              auditResolutionRules: true,
              prompt:
                "Audit verbatim Polymarket resolution rules and veto ambiguous or UMA-disputed wording.",
            },
          },
          {
            id: "poly",
            kind: "action",
            subtype: "polymarket_order",
            label: "Polymarket Limit Order",
            x: 920,
            y: 90,
            config: { side: "buy", maxUsd: 100, paperOnly: true },
          },
          {
            id: "eval",
            kind: "reflect",
            subtype: "news_outcome_eval",
            label: "Brier Score Eval",
            x: 1140,
            y: 90,
            config: { trackBrier: true },
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "book", condition: "always" },
          {
            id: "e2",
            source: "book",
            target: "priced",
            condition: "on_success",
          },
          {
            id: "e3",
            source: "priced",
            target: "skeptic",
            condition: "on_signal",
            sourcePort: "true",
          },
          {
            id: "e4",
            source: "skeptic",
            target: "poly",
            condition: "on_signal",
            sourcePort: "true",
          },
          { id: "e5", source: "poly", target: "eval", condition: "on_success" },
        ],
      };

    case "wf-news-listing-orderflow":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "news_event",
            label: "Exchange Listing Wire",
            x: 40,
            y: 90,
            config: { lane: "fast", catalyst: "listing", minImportance: 70 },
          },
          {
            id: "gate",
            kind: "condition",
            subtype: "news_gate",
            label: "Official Wire Gate",
            x: 260,
            y: 90,
            config: { minCredibility: 75, maxAgeSec: 60 },
          },
          {
            id: "priced",
            kind: "condition",
            subtype: "priced_in_guard",
            label: "Anti-Chase ATR Guard",
            x: 480,
            y: 90,
            config: { maxAtrMove: 2.2 },
          },
          {
            id: "flow",
            kind: "condition",
            subtype: "orderflow_confirm",
            label: "Live CVD Confirm",
            x: 700,
            y: 90,
            config: { symbol: cleanSym, requireCvdAlignment: true },
          },
          {
            id: "act",
            kind: "action",
            subtype: "trade_order",
            label: `Fast ${cleanSym} Entry`,
            x: 920,
            y: 90,
            config: {
              venue: cleanVenue,
              symbol: cleanSym,
              orderType: "market",
              notionalUsd: 200,
            },
          },
          {
            id: "eval",
            kind: "reflect",
            subtype: "news_outcome_eval",
            label: "Listing Slippage Eval",
            x: 1140,
            y: 90,
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "gate", condition: "always" },
          {
            id: "e2",
            source: "gate",
            target: "priced",
            condition: "on_signal",
            sourcePort: "true",
          },
          {
            id: "e3",
            source: "priced",
            target: "flow",
            condition: "on_signal",
            sourcePort: "true",
          },
          {
            id: "e4",
            source: "flow",
            target: "act",
            condition: "on_signal",
            sourcePort: "true",
          },
          { id: "e5", source: "act", target: "eval", condition: "on_success" },
        ],
      };

    case "wf-news-macro-blackout-sizer":
      return {
        version: 1,
        viewport: { x: 0, y: 0, zoom: 1 },
        nodes: [
          {
            id: "trig",
            kind: "trigger",
            subtype: "news_event",
            label: "CPI / FOMC Cluster",
            x: 40,
            y: 90,
            config: {
              category: "macro",
              catalyst: "central_bank",
              minImportance: 70,
            },
          },
          {
            id: "cluster",
            kind: "data",
            subtype: "story_cluster",
            label: "Velocity & Phase",
            x: 280,
            y: 90,
          },
          {
            id: "exp",
            kind: "data",
            subtype: "portfolio_exposure",
            label: "Correlated Exposure",
            x: 520,
            y: 90,
          },
          {
            id: "risk",
            kind: "action",
            subtype: "risk_action",
            label: "Tighten Stops",
            x: 760,
            y: 90,
            config: { riskMode: "tighten_stops", blackoutMin: 30 },
          },
          {
            id: "note",
            kind: "notify",
            subtype: "notify_alert",
            label: "Regime Guard Notice",
            x: 1000,
            y: 90,
          },
        ],
        edges: [
          { id: "e1", source: "trig", target: "cluster", condition: "always" },
          {
            id: "e2",
            source: "cluster",
            target: "exp",
            condition: "on_success",
          },
          { id: "e3", source: "exp", target: "risk", condition: "on_success" },
          { id: "e4", source: "risk", target: "note", condition: "always" },
        ],
      };

    case "wf-grid-mm":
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
    default:
      throw new Error("Strategy template unavailable");
  }
}

export function buildNewsEventWorkflowGraph(
  ev: Pick<
    IntelEvent,
    | "id"
    | "storyId"
    | "category"
    | "catalyst"
    | "lane"
    | "title"
    | "sentiment"
    | "tickers"
  >,
  matchedMarket?: Pick<PredictionMarket, "id" | "slug" | "question"> | null,
): WorkflowGraph {
  const sym = (ev.tickers?.[0] || "BTC").toUpperCase();
  const isExploit = ev.catalyst === "exploit" || ev.catalyst === "depeg";
  const hasMarket = Boolean(matchedMarket?.id || matchedMarket?.slug);

  return {
    version: 1,
    viewport: { x: 0, y: 0, zoom: 1 },
    nodes: [
      {
        id: "trig",
        kind: "trigger",
        subtype: "news_event",
        label: `${sym} ${ev.category.toUpperCase()} Wire`,
        x: 40,
        y: 100,
        config: {
          lane: ev.lane || "fast",
          category: ev.category,
          ...(ev.catalyst ? { catalyst: ev.catalyst } : {}),
          ...(ev.storyId ? { storyId: ev.storyId } : {}),
          tickers: ev.tickers ?? [sym],
        },
      },
      {
        id: "gate",
        kind: "condition",
        subtype: "news_gate",
        label: "Credibility & Age Gate",
        x: 260,
        y: 100,
        config: {
          minCredibility: 70,
          maxAgeSec: 120,
          excludeNoise: true,
        },
      },
      {
        id: "ctx",
        kind: "data",
        subtype: hasMarket ? "prediction_book" : "story_cluster",
        label: hasMarket ? "Polymarket Book & Rules" : "Corroboration Cluster",
        x: 480,
        y: 100,
        config: hasMarket
          ? {
              marketId: matchedMarket!.id,
              slug: matchedMarket!.slug || "",
              hydrateRules: true,
            }
          : { storyId: ev.storyId || ev.id },
      },
      {
        id: "thesis",
        kind: "ai_governor",
        subtype: "news_thesis",
        label: isExploit ? "Risk Sentinel Gate" : "News Thesis Governor",
        x: 700,
        y: 100,
        config: {
          persona: hasMarket ? "skeptic" : "news_sentinel",
          failClosed: true,
          prompt: `Assess catalyst for ${sym}: ${ev.title.slice(0, 120)}`,
        },
      },
      {
        id: "act",
        kind: "action",
        subtype: isExploit
          ? "risk_action"
          : hasMarket
            ? "polymarket_order"
            : "trade_order",
        label: isExploit
          ? "Defensive Risk Guard"
          : hasMarket
            ? "Polymarket Rule-Audited Order"
            : `Route ${sym} Order`,
        x: 940,
        y: 100,
        config: isExploit
          ? { action: "flatten_symbol", reduceOnly: true, symbol: sym }
          : hasMarket
            ? {
                marketId: matchedMarket!.id,
                slug: matchedMarket!.slug || "",
                side: "buy",
                maxUsd: 100,
                paperOnly: true,
              }
            : {
                venue: "hyperliquid",
                symbol: sym,
                orderType: "market",
                notionalUsd: 200,
              },
      },
      {
        id: "eval",
        kind: "reflect",
        subtype: "news_outcome_eval",
        label: "Outcome Evaluation",
        x: 1180,
        y: 100,
        config: { horizons: ["15m", "4h", "24h"] },
      },
    ],
    edges: [
      { id: "e1", source: "trig", target: "gate", condition: "always" },
      {
        id: "e2",
        source: "gate",
        target: "ctx",
        condition: "on_signal",
        sourcePort: "true",
      },
      { id: "e3", source: "ctx", target: "thesis", condition: "on_success" },
      {
        id: "e4",
        source: "thesis",
        target: "act",
        condition: "on_signal",
        sourcePort: "true",
      },
      { id: "e5", source: "act", target: "eval", condition: "on_success" },
    ],
  };
}

export function buildPolymarketWorkflowGraph(
  mkt: Pick<PredictionMarket, "id" | "slug" | "question" | "yesProb">,
): WorkflowGraph {
  return {
    version: 1,
    viewport: { x: 0, y: 0, zoom: 1 },
    nodes: [
      {
        id: "trig",
        kind: "trigger",
        subtype: "prediction_shift",
        label: "Polymarket Odds Shift",
        x: 40,
        y: 100,
        config: {
          marketId: mkt.id,
          slug: mkt.slug || "",
          minDeltaPct: 5,
        },
      },
      {
        id: "book",
        kind: "data",
        subtype: "prediction_book",
        label: "Hydrate Book & Rules",
        x: 260,
        y: 100,
        config: {
          marketId: mkt.id,
          slug: mkt.slug || "",
          hydrateRules: true,
        },
      },
      {
        id: "priced",
        kind: "condition",
        subtype: "priced_in_guard",
        label: "Priced-In Guard",
        x: 480,
        y: 100,
        config: { maxImpliedProb: 0.9 },
      },
      {
        id: "skeptic",
        kind: "ai_governor",
        subtype: "news_thesis",
        label: "Skeptic Rule Auditor",
        x: 700,
        y: 100,
        config: {
          persona: "skeptic",
          failClosed: true,
          auditResolutionRules: true,
          prompt: `Audit verbatim resolution rules before routing order on: ${mkt.question.slice(0, 120)}`,
        },
      },
      {
        id: "poly",
        kind: "action",
        subtype: "polymarket_order",
        label: "Polymarket Limit Order",
        x: 920,
        y: 100,
        config: {
          marketId: mkt.id,
          slug: mkt.slug || "",
          side: "buy",
          outcome: "YES",
          maxUsd: 100,
          paperOnly: true,
        },
      },
      {
        id: "eval",
        kind: "reflect",
        subtype: "news_outcome_eval",
        label: "Brier Outcome Eval",
        x: 1140,
        y: 100,
        config: { trackBrier: true },
      },
    ],
    edges: [
      { id: "e1", source: "trig", target: "book", condition: "always" },
      { id: "e2", source: "book", target: "priced", condition: "on_success" },
      {
        id: "e3",
        source: "priced",
        target: "skeptic",
        condition: "on_signal",
        sourcePort: "true",
      },
      {
        id: "e4",
        source: "skeptic",
        target: "poly",
        condition: "on_signal",
        sourcePort: "true",
      },
      { id: "e5", source: "poly", target: "eval", condition: "on_success" },
    ],
  };
}
