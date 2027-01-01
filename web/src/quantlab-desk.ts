import type { AgentV2CoreClient } from "./agents-v2";

export type ScriptInputSpec = {
  name: string;
  default: number;
  min: number;
  max: number;
  step: number;
};

export type LabScript = {
  revision?: string;
  sourceDigest?: string;
  id: string;
  name: string;
  category: string;
  description?: string;
  source: string;
  builtIn: boolean;
  inputs?: ScriptInputSpec[];
  createdAt: number;
  updatedAt: number;
};

export type LabScriptInput = {
  expectedRevision?: string;
  id: string;
  name: string;
  category?: string;
  description?: string;
  source: string;
  note?: string;
};

export type ScriptVersion = {
  id: number;
  scriptId: string;
  version: number;
  name: string;
  category: string;
  description?: string;
  source: string;
  inputs?: ScriptInputSpec[];
  note?: string;
  createdAt: number;
};

export type ScriptPlotSeries = {
  name: string;
  tone: string;
  pane: string;
  color?: string;
  values: (number | null)[];
};

export type ScriptSignalMarker = {
  kind: string;
  bars: boolean[];
};

export type EvalIndicatorRequest = {
  chartBars?: import("./market-data").Candle[];
  scriptId?: string;
  source?: string;
  venue?: string;
  symbol?: string;
  interval?: string;
  limit?: number;
  fromSec?: number;
  toSec?: number;
  params?: Record<string, number>;
};

export type StrategyDecision = {
  at: number;
  signal: "long" | "short" | "exit_long" | "exit_short";
};
export type EvalIndicatorResult = {
  decisions?: StrategyDecision[];
  scriptId?: string;
  venue: string;
  symbol: string;
  interval: string;
  times: number[];
  inputs: ScriptInputSpec[];
  params: Record<string, number>;
  plots: ScriptPlotSeries[];
  signals?: ScriptSignalMarker[];
  barCount: number;
};

export type BacktestConfig = {
  venue?: string;
  symbol?: string;
  interval?: string;
  limit?: number;
  fromSec?: number;
  toSec?: number;
  initialCapital?: number;
  feeBps?: number;
  makerFeeBps?: number;
  takerFeeBps?: number;
  slippageBps?: number;
  fundingBps8h?: number;
  leverage?: number;
  pyramiding?: number;
  params?: Record<string, number>;
  seed?: number;
  permutations?: number;
  wfPermutations?: number;
  holdoutPct?: number;
};

export type BacktestMetrics = {
  totalReturnPct: number;
  annualizedSharpe: number;
  profitFactor: number;
  winRatePct: number;
  maxDrawdownPct: number;
  tradeCount: number;
  avgTradePct: number;
  totalFeesUsd: number;
  totalFundingUsd?: number;
  finalEquity: number;
  expectancyUsd: number;
  avgMaePct?: number;
  avgMfePct?: number;
  maxConsecutiveLosses?: number;
  longTrades?: number;
  shortTrades?: number;
  liquidations?: number;
};

export type EquityPoint = {
  time: number;
  equity: number;
  drawdownPct: number;
};

export type TradeFill = {
  side: string;
  entryTime: number;
  exitTime: number;
  entryPrice: number;
  exitPrice: number;
  qty?: number;
  notionalUsd?: number;
  pnlPct: number;
  pnlUsd: number;
  feeUsd: number;
  fundingUsd?: number;
  maePct?: number;
  mfePct?: number;
  barsHeld?: number;
  legIndex?: number;
  exitReason: string;
};

export type BacktestResult = {
  decisions?: StrategyDecision[];
  datasetId?: string;
  strategyId?: string;
  decisionTime?: number;
  assumptions?: string;
  scriptId?: string;
  config: BacktestConfig;
  metrics: BacktestMetrics;
  trades: TradeFill[];
  equity: EquityPoint[];
  params: Record<string, number>;
  barCount: number;
};

export type HistogramBucket = {
  from: number;
  to: number;
  count: number;
};

export type PlateauCell = {
  params: Record<string, number>;
  sharpe: number;
  returnPct: number;
  trades: number;
  passed: boolean;
};

export type WalkForwardFold = {
  fold: number;
  trainBars: number;
  testBars: number;
  chosenParams: Record<string, number>;
  trainSharpe: number;
  oosSharpe: number;
  oosReturnPct: number;
  oosTrades: number;
};

export type FourGateReport = {
  grade: string;
  gatesPassed: number;
  promotionReady: boolean;
  executionPolicy: string;
  warnings?: string[];
  gate1: {
    passed: boolean;
    testedCells: number;
    passingCells: number;
    plateauRatio: number;
    bestSharpe: number;
    bestParams: Record<string, number>;
    axisX?: string;
    axisY?: string;
    xValues?: number[];
    yValues?: number[];
    cells: PlateauCell[];
  };
  gate2: {
    passed: boolean;
    iterations: number;
    realSharpe: number;
    meanPerm: number;
    p95Perm: number;
    pValue: number;
    beatCount: number;
    histogram: HistogramBucket[];
  };
  gate3: {
    passed: boolean;
    folds: WalkForwardFold[];
    oosSharpe: number;
    oosReturnPct: number;
    holdoutBars: number;
    holdoutSharpe: number;
    holdoutReturnPct: number;
    holdoutTrades: number;
    frozenParams: Record<string, number>;
  };
  gate4: {
    passed: boolean;
    iterations: number;
    realSharpe: number;
    meanPerm: number;
    p90Perm: number;
    pValue: number;
    beatCount: number;
    histogram: HistogramBucket[];
  };
  baselineMetrics: BacktestMetrics;
  equity: EquityPoint[];
  trades: TradeFill[];
};

export type ValidationRunRecord = {
  id: string;
  scriptId: string;
  scriptName: string;
  config: BacktestConfig;
  report: FourGateReport;
  durationMs: number;
  createdAt: number;
};

export type ValidationRunSummary = {
  id: string;
  scriptId: string;
  scriptName: string;
  venue: string;
  symbol: string;
  interval: string;
  grade: string;
  gatesPassed: number;
  promotionReady: boolean;
  totalReturnPct: number;
  sharpe: number;
  durationMs: number;
  createdAt: number;
};

export type WalkForwardMode = "expanding" | "rolling";
export type WalkForwardObjective =
  "sharpe" | "return" | "profit_factor" | "calmar";

export type WalkForwardRequest = {
  scriptId?: string;
  source?: string;
  config: BacktestConfig;
  folds?: number;
  trainRatio?: number;
  mode?: WalkForwardMode;
  objective?: WalkForwardObjective;
};

export type WalkForwardStudyFold = {
  fold: number;
  trainStartSec: number;
  trainEndSec: number;
  testStartSec: number;
  testEndSec: number;
  trainBars: number;
  testBars: number;
  bestParams: Record<string, number>;
  trainMetrics: BacktestMetrics;
  testMetrics: BacktestMetrics;
  oosReturnPct: number;
  oosSharpe: number;
  oosMaxDrawdownPct: number;
  oosTrades: number;
};

export type WalkForwardResult = {
  scriptId?: string;
  scriptName?: string;
  venue: string;
  symbol: string;
  interval: string;
  mode: WalkForwardMode;
  objective: WalkForwardObjective;
  foldsCount: number;
  trainRatio: number;
  folds: WalkForwardStudyFold[];
  stitchedEquity: EquityPoint[];
  stitchedMetrics: BacktestMetrics;
  avgIsSharpe: number;
  avgOosSharpe: number;
  oosEfficiencyRatio: number;
  positiveFoldsPct: number;
  stabilityScore: number;
  recommendedParams: Record<string, number>;
  verdict: "ROBUST" | "MODERATE" | "OVERFIT" | string;
  warnings?: string[];
  barCount: number;
  durationMs: number;
  generatedAt: number;
};

export type MonteCarloMethod = "iid_bootstrap" | "block_bootstrap" | "shuffle";

export type MonteCarloRequest = {
  scriptId?: string;
  source?: string;
  config: BacktestConfig;
  iterations?: number;
  method?: MonteCarloMethod;
  blockSize?: number;
  ruinThresholdPct?: number;
  seed?: number;
};

export type PercentileBand = {
  p5: number;
  p25: number;
  p50: number;
  p75: number;
  p95: number;
  mean: number;
  actual: number;
};

export type MonteCarloFanPoint = {
  tradeStep: number;
  p5: number;
  p25: number;
  p50: number;
  p75: number;
  p95: number;
  actual: number;
};

export type DrawdownBreachStat = {
  thresholdPct: number;
  probabilityPct: number;
};

export type MonteCarloResult = {
  scriptId?: string;
  scriptName?: string;
  venue: string;
  symbol: string;
  interval: string;
  method: MonteCarloMethod;
  iterations: number;
  blockSize?: number;
  tradeCount: number;
  initialCapital: number;
  seed: number;
  ruinThresholdPct: number;
  finalEquity: PercentileBand;
  totalReturnPct: PercentileBand;
  maxDrawdownPct: PercentileBand;
  profitablePathsPct: number;
  probabilityOfRuinPct: number;
  drawdownBreaches: DrawdownBreachStat[];
  equityBands: MonteCarloFanPoint[];
  returnHistogram: HistogramBucket[];
  verdict: "RESILIENT" | "MODERATE" | "FRAGILE" | string;
  warnings?: string[];
  durationMs: number;
  generatedAt: number;
};

export type JournalEntry = {
  id: string;
  cycleId: string;
  ticketId?: string;
  seat: string;
  source?: string;
  venue: string;
  symbol: string;
  scriptId: string;
  side: string;
  mode: string;
  outcome: string;
  score: number;
  entryPrice: number;
  stopPrice: number;
  targetPrice: number;
  exitPrice?: number;
  quantity: number;
  initialRiskUsd?: number;
  riskUsd: number;
  feeUsd?: number;
  pnlUsd: number;
  pnlR: number;
  expectedAvgR: number;
  riskCheck: string;
  skepticVerdict: string;
  setupTag?: string;
  tags?: string[];
  reason?: string;
  notes?: string;
  lesson?: string;
  maeUsd?: number;
  mfeUsd?: number;
  screenshots?: string[];
  createdAt: number;
  closedAt?: number;
  updatedAt: number;
};

export type JournalImportResponse = {
  imported: number;
  skipped: number;
  warnings?: string[];
  entries: JournalEntry[];
};

export type JournalSyncResponse = {
  walletHistoryPartial?: boolean;
  predictionHistoryPartial?: boolean;
  predictionFeesUnavailable?: boolean;
  synced: number;
  skipped: number;
  total: number;
  journal: JournalEntry[];
};

export type LessonRecord = {
  id: string;
  category: string;
  symbol?: string;
  rule: string;
  sourceTradeId?: string;
  active: boolean;
  createdAt: number;
  updatedAt: number;
};

export type IdeaBias = "long" | "short" | "neutral";
export type IdeaStatus = "watching" | "active" | "played_out" | "invalidated";

export type IdeaRecord = {
  id: string;
  venue: string;
  symbol: string;
  bias: IdeaBias;
  status: IdeaStatus;
  title: string;
  thesis?: string;
  entryPrice?: number;
  targetPrice?: number;
  invalidationPrice?: number;
  timeframe?: string;
  setupTag?: string;
  tags?: string[];
  screenshots?: string[];
  createdAt: number;
  updatedAt: number;
};

export type IdeaInput = {
  id?: string;
  venue?: string;
  symbol: string;
  bias?: IdeaBias;
  status?: IdeaStatus;
  title: string;
  thesis?: string;
  entryPrice?: number;
  targetPrice?: number;
  invalidationPrice?: number;
  timeframe?: string;
  setupTag?: string;
  tags?: string[];
  screenshots?: string[];
};

export type LessonInput = {
  id?: string;
  category?: string;
  symbol?: string;
  rule: string;
  sourceTradeId?: string;
  active?: boolean;
};

type CoreRequestOnly = Pick<AgentV2CoreClient, "request">;

export function slugifyScriptId(name: string): string {
  const slug = name
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9._-]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 48);
  return slug || "custom-script";
}

export function formatCurrencyUSD(val: number): string {
  if (!Number.isFinite(val)) return "$0.00";
  const sign = val < 0 ? "-" : "";
  return `${sign}$${Math.abs(val).toLocaleString("en-US", {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function formatSignedPct(val: number): string {
  if (!Number.isFinite(val)) return "0.00%";
  const sign = val > 0 ? "+" : "";
  return `${sign}${val.toFixed(2)}%`;
}

export function formatPrice(val: number): string {
  if (!Number.isFinite(val) || val === 0) return "0.00";
  const abs = Math.abs(val);
  if (abs >= 100) return val.toFixed(2);
  if (abs >= 1) return val.toFixed(4);
  if (abs >= 0.01) return val.toFixed(6);
  return val.toPrecision(4);
}

export function formatRMultiple(val: number): string {
  if (!Number.isFinite(val)) return "0.00R";
  const sign = val > 0 ? "+" : "";
  return `${sign}${val.toFixed(2)}R`;
}

export function formatScriptCategory(category?: string): string {
  switch ((category || "").trim().toLowerCase()) {
    case "trend":
      return "Trend";
    case "mean_reversion":
      return "Mean reversion";
    case "breakout":
      return "Breakout";
    case "volatility":
      return "Volatility";
    case "indicator":
      return "Indicator";
    default:
      return category
        ? category.charAt(0).toUpperCase() + category.slice(1)
        : "Strategy";
  }
}

export function formatLessonCategory(category?: string): string {
  switch ((category || "").trim().toLowerCase()) {
    case "risk":
      return "Risk";
    case "entry":
      return "Entry";
    case "exit":
      return "Exit";
    case "skeptic":
      return "Risk review";
    case "quant":
      return "Strategy";
    case "macro":
      return "Macro";
    default:
      return category
        ? category.charAt(0).toUpperCase() + category.slice(1)
        : "Risk";
  }
}

export function normalizeHistogramHeights(
  buckets: HistogramBucket[],
): number[] {
  if (!buckets.length) return [];
  const max = Math.max(...buckets.map((b) => Math.max(0, b.count)), 0);
  if (max <= 0) return buckets.map(() => 0);
  return buckets.map(
    (b) => Math.round((Math.max(0, b.count) / max) * 1000) / 10,
  );
}

export function buildEquityPolyline(
  points: EquityPoint[],
  width = 360,
  height = 84,
): string {
  if (!points.length) return "";
  const valid = points.filter((p) => Number.isFinite(p.equity));
  if (!valid.length) return "";
  if (valid.length === 1) {
    const midY = (height / 2).toFixed(1);
    return `0,${midY} ${width},${midY}`;
  }
  const vals = valid.map((p) => p.equity);
  const min = Math.min(...vals);
  const max = Math.max(...vals);
  const span = max - min;
  const pad = 6;
  const innerH = Math.max(1, height - pad * 2);
  return valid
    .map((p, idx) => {
      const x = ((idx / (valid.length - 1)) * width).toFixed(1);
      const norm = span > 0 ? (p.equity - min) / span : 0.5;
      const y = (height - pad - norm * innerH).toFixed(1);
      return `${x},${y}`;
    })
    .join(" ");
}

export function listLabScripts(core: CoreRequestOnly) {
  return core.request<{ scripts: LabScript[]; count: number }>("lab/scripts");
}

export function saveLabScript(core: CoreRequestOnly, input: LabScriptInput) {
  return core.request<LabScript>("lab/scripts", "PUT", input);
}

function scriptRevisionQuery(revision?: string) {
  return revision === undefined
    ? ""
    : `?expectedRevision=${encodeURIComponent(revision)}`;
}

export function deleteLabScript(
  core: CoreRequestOnly,
  id: string,
  expectedRevision?: string,
) {
  return core.request<{ deleted: boolean; id: string }>(
    `lab/scripts/${encodeURIComponent(id)}${scriptRevisionQuery(expectedRevision)}`,
    "DELETE",
  );
}

export function listScriptVersions(
  core: CoreRequestOnly,
  scriptId: string,
  limit = 20,
  signal?: AbortSignal,
) {
  return core.request<{ versions: ScriptVersion[]; count: number }>(
    `lab/scripts/${encodeURIComponent(scriptId)}/versions?limit=${encodeURIComponent(String(limit))}`,
    "GET",
    undefined,
    signal,
  );
}

export function restoreScriptVersion(
  core: CoreRequestOnly,
  scriptId: string,
  version: number,
  expectedRevision?: string,
) {
  return core.request<LabScript>(
    `lab/scripts/${encodeURIComponent(scriptId)}/versions/${encodeURIComponent(String(version))}/restore${scriptRevisionQuery(expectedRevision)}`,
    "POST",
    {},
  );
}

export function applyParamsToScriptSource(
  source: string,
  params: Record<string, number>,
): string {
  // Consume comments and quoted text before looking for input calls. Never
  // rewrite just the leading digits of an expression or grouped number.
  const token =
    /\/\/[^\n]*|\/\*[\s\S]*?(?:\*\/|$)|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|(\binput\s*\(\s*(["'])([^"'\\\n]+)\2\s*,\s*)-?\d[\d_]*(?:\.\d[\d_]*)?(?=\s*[,)])/g;
  const remaining = new Map(Object.entries(params));
  const mismatch = "Parameters do not match this script.";
  const result = source.replace(token, (text, prefix, _quote, name) => {
    if (!prefix || !Object.prototype.hasOwnProperty.call(params, name))
      return text;
    const value = remaining.get(name);
    if (
      value === undefined ||
      !Number.isFinite(value) ||
      /e/i.test(String(value))
    )
      throw new Error(mismatch);
    remaining.delete(name);
    return prefix + String(value);
  });
  if (remaining.size) throw new Error(mismatch);
  return result;
}

export function evaluateLabIndicator(
  core: CoreRequestOnly,
  payload: EvalIndicatorRequest,
  signal?: AbortSignal,
) {
  return core.request<EvalIndicatorResult>(
    "lab/evaluate",
    "POST",
    payload,
    signal,
  );
}

export function runLabBacktest(
  core: CoreRequestOnly,
  payload: { scriptId?: string; source?: string; config: BacktestConfig },
) {
  return core.request<BacktestResult>("lab/backtest", "POST", payload);
}

export function runLabValidation(
  core: CoreRequestOnly,
  payload: { scriptId?: string; source?: string; config: BacktestConfig },
) {
  return core.request<ValidationRunRecord>("lab/validate", "POST", payload);
}

export function runLabWalkForward(
  core: CoreRequestOnly,
  payload: WalkForwardRequest,
) {
  return core.request<WalkForwardResult>("lab/walk-forward", "POST", payload);
}

export function runLabMonteCarlo(
  core: CoreRequestOnly,
  payload: MonteCarloRequest,
) {
  return core.request<MonteCarloResult>("lab/monte-carlo", "POST", payload);
}

export function listLabRuns(core: CoreRequestOnly, limit = 15) {
  return core.request<{ runs: ValidationRunSummary[]; count: number }>(
    `lab/runs?limit=${encodeURIComponent(String(limit))}`,
  );
}

export function getLabRun(core: CoreRequestOnly, id: string) {
  return core.request<ValidationRunRecord>(
    `lab/runs/${encodeURIComponent(id)}`,
  );
}

export function listDeskJournal(
  core: CoreRequestOnly,
  params: {
    symbol?: string;
    outcome?: string;
    source?: string;
    tag?: string;
    mode?: string;
    limit?: number;
  } = {},
  signal?: AbortSignal,
) {
  const q = new URLSearchParams();
  if (params.symbol) q.set("symbol", params.symbol);
  if (params.outcome) q.set("outcome", params.outcome);
  if (params.source) q.set("source", params.source);
  if (params.mode && params.mode !== "all") q.set("mode", params.mode);
  if (params.tag) q.set("tag", params.tag);
  q.set("limit", String(params.limit ?? 2500));
  return core.request<{ journal: JournalEntry[]; count: number }>(
    `desk/journal?${q.toString()}`,
    "GET",
    undefined,
    signal,
  );
}

export type JournalAnnotateInput = {
  setupTag?: string;
  tags?: string[];
  notes?: string;
  lesson?: string;
  entryPrice?: number;
  exitPrice?: number;
  stopPrice?: number;
  targetPrice?: number;
  quantity?: number;
  initialRiskUsd?: number;
  riskUsd?: number;
  feeUsd?: number;
  pnlUsd?: number;
  pnlR?: number;
  maeUsd?: number;
  mfeUsd?: number;
  outcome?: string;
  closedAt?: number;
  screenshots?: string[];
};

export function annotateDeskJournal(
  core: CoreRequestOnly,
  id: string,
  payload: JournalAnnotateInput,
) {
  return core.request<JournalEntry>(
    `desk/journal/${encodeURIComponent(id)}`,
    "PATCH",
    payload,
  );
}

export function deleteDeskJournalEntry(core: CoreRequestOnly, id: string) {
  return core.request<{ deleted: boolean; id: string }>(
    `desk/journal/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export function importDeskJournalCSV(
  core: CoreRequestOnly,
  payload: { csv: string; venue?: string; setupTag?: string; tags?: string[] },
) {
  return core.request<JournalImportResponse>(
    "desk/journal/import",
    "POST",
    payload,
  );
}

export function syncDeskJournal(core: CoreRequestOnly) {
  return core.request<JournalSyncResponse>("desk/journal/sync", "POST");
}

export type CreateReplayJournalInput = {
  id?: string;
  source?: string;
  venue?: string;
  mode?: string;
  symbol: string;
  side: "long" | "short" | "buy" | "sell";
  entryPrice: number;
  exitPrice?: number;
  stopPrice?: number;
  targetPrice?: number;
  quantity: number;
  initialRiskUsd?: number;
  riskUsd?: number;
  feeUsd?: number;
  pnlUsd: number;
  pnlR?: number;
  maeUsd?: number;
  mfeUsd?: number;
  outcome?: string;
  setupTag?: string;
  tags?: string[];
  reason?: string;
  notes?: string;
  lesson?: string;
  createdAt?: number;
  closedAt?: number;
  screenshots?: string[];
};

export function saveReplayToJournal(
  core: CoreRequestOnly,
  payload: CreateReplayJournalInput,
) {
  return core.request<{ entry: JournalEntry }>("desk/journal", "POST", payload);
}

export const createDeskJournalEntry = saveReplayToJournal;

export function listDeskLessons(core: CoreRequestOnly, limit = 50) {
  return core.request<{ lessons: LessonRecord[]; count: number }>(
    `desk/lessons?limit=${encodeURIComponent(String(limit))}`,
  );
}

export function saveDeskLesson(core: CoreRequestOnly, input: LessonInput) {
  return core.request<LessonRecord>("desk/lessons", "PUT", input);
}

export function deleteDeskLesson(core: CoreRequestOnly, id: string) {
  return core.request<{ deleted: boolean; id: string }>(
    `desk/lessons/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export function listDeskIdeas(
  core: CoreRequestOnly,
  opts?: { status?: string; symbol?: string; limit?: number },
) {
  const q = new URLSearchParams();
  if (opts?.status && opts.status !== "all") q.set("status", opts.status);
  if (opts?.symbol?.trim()) q.set("symbol", opts.symbol.trim());
  q.set("limit", String(opts?.limit ?? 100));
  return core.request<{ ideas: IdeaRecord[]; count: number }>(
    `desk/ideas?${q.toString()}`,
  );
}

export function saveDeskIdea(core: CoreRequestOnly, input: IdeaInput) {
  return core.request<IdeaRecord>("desk/ideas", "PUT", input);
}

export function deleteDeskIdea(core: CoreRequestOnly, id: string) {
  return core.request<{ deleted: boolean; id: string }>(
    `desk/ideas/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export const TRADE_CHART_HANDOFF_KEY = "fased.trade.chart.handoff.v1";

export type TradeChartHandoff =
  | { kind: "focus_chart"; venue?: string; symbol?: string; interval?: string }
  | {
      kind: "plot_script";
      venue: string;
      symbol: string;
      interval: string;
      scriptId: string;
    }
  | {
      kind: "plot_backtest";
      venue: string;
      symbol: string;
      interval: string;
      scriptId: string;
      scriptName?: string;
      trades: TradeFill[];
    }
  | {
      kind: "replay_journal";
      venue: string;
      symbol: string;
      entry?: JournalEntry;
    }
  | {
      kind: "open_position";
      accountId?: string;
      venue: string;
      symbol: string;
    }
  | {
      kind: "prefill_idea";
      venue: string;
      symbol: string;
      side: "buy" | "sell";
      entryPrice?: number;
      stopPrice?: number;
      targetPrice?: number;
      timeframe?: string;
      title?: string;
    };

export const TRADE_CHART_HANDOFF_EVENT = "fased:trade-chart-handoff";
export const PORTFOLIO_SUMMARY_CHANGED_EVENT = "fased:portfolio-changed";

export function notifyPortfolioSummaryChanged(): void {
  if (typeof window === "undefined") return;
  try {
    window.dispatchEvent(new Event(PORTFOLIO_SUMMARY_CHANGED_EVENT));
  } catch {
    // Ignore non-browser environments.
  }
}

export function stageTradeChartHandoff(
  handoff: TradeChartHandoff,
  storage?: Pick<Storage, "setItem"> | null,
): void {
  const target =
    storage ?? (typeof window !== "undefined" ? window.sessionStorage : null);
  if (!target) return;
  try {
    target.setItem(TRADE_CHART_HANDOFF_KEY, JSON.stringify(handoff));
    if (
      typeof window !== "undefined" &&
      (!storage || storage === window.sessionStorage)
    ) {
      window.dispatchEvent(new Event(TRADE_CHART_HANDOFF_EVENT));
    }
  } catch {
    // Ignore storage quota or privacy-mode errors.
  }
}

export function consumeTradeChartHandoff(
  storage?: Pick<Storage, "getItem" | "removeItem"> | null,
): TradeChartHandoff | null {
  const target =
    storage ?? (typeof window !== "undefined" ? window.sessionStorage : null);
  if (!target) return null;
  try {
    const raw = target.getItem(TRADE_CHART_HANDOFF_KEY);
    if (!raw) return null;
    target.removeItem(TRADE_CHART_HANDOFF_KEY);
    const parsed = JSON.parse(raw) as Partial<TradeChartHandoff> | null;
    if (!parsed || typeof parsed !== "object") return null;
    if (parsed.kind === "focus_chart") {
      const { venue, symbol, interval } = parsed;
      if (
        (!venue && !symbol) ||
        [venue, symbol, interval].some(
          (v) =>
            v !== undefined &&
            (typeof v !== "string" ||
              !v.trim() ||
              v.length > 128 ||
              /[\x00-\x1f\x7f]/.test(v)),
        )
      )
        return null;
      return {
        kind: "focus_chart",
        venue: venue?.trim(),
        symbol: symbol?.trim(),
        interval: interval?.trim(),
      };
    }
    if (
      parsed.kind === "plot_script" &&
      typeof parsed.venue === "string" &&
      typeof parsed.symbol === "string" &&
      typeof parsed.interval === "string" &&
      typeof parsed.scriptId === "string" &&
      parsed.scriptId.trim() !== ""
    ) {
      return {
        kind: "plot_script",
        venue: parsed.venue,
        symbol: parsed.symbol,
        interval: parsed.interval,
        scriptId: parsed.scriptId,
      };
    }
    if (
      parsed.kind === "plot_backtest" &&
      typeof parsed.venue === "string" &&
      typeof parsed.symbol === "string" &&
      typeof parsed.interval === "string" &&
      typeof parsed.scriptId === "string" &&
      Array.isArray(parsed.trades)
    ) {
      return {
        kind: "plot_backtest",
        venue: parsed.venue,
        symbol: parsed.symbol,
        interval: parsed.interval,
        scriptId: parsed.scriptId,
        scriptName:
          typeof parsed.scriptName === "string" ? parsed.scriptName : undefined,
        trades: parsed.trades,
      };
    }
    if (
      parsed.kind === "replay_journal" &&
      typeof parsed.venue === "string" &&
      typeof parsed.symbol === "string"
    ) {
      return {
        kind: "replay_journal",
        venue: parsed.venue,
        symbol: parsed.symbol,
        entry: parsed.entry,
      };
    }
    if (
      parsed.kind === "open_position" &&
      typeof parsed.venue === "string" &&
      typeof parsed.symbol === "string"
    ) {
      return {
        kind: "open_position",
        accountId:
          typeof parsed.accountId === "string" && parsed.accountId.trim()
            ? parsed.accountId.trim()
            : undefined,
        venue: parsed.venue,
        symbol: parsed.symbol,
      };
    }
    if (
      parsed.kind === "prefill_idea" &&
      typeof parsed.venue === "string" &&
      typeof parsed.symbol === "string"
    ) {
      return {
        kind: "prefill_idea",
        venue: parsed.venue,
        symbol: parsed.symbol,
        side: parsed.side === "sell" ? "sell" : "buy",
        entryPrice:
          typeof parsed.entryPrice === "number" &&
          Number.isFinite(parsed.entryPrice) &&
          parsed.entryPrice > 0
            ? parsed.entryPrice
            : undefined,
        stopPrice:
          typeof parsed.stopPrice === "number" &&
          Number.isFinite(parsed.stopPrice) &&
          parsed.stopPrice > 0
            ? parsed.stopPrice
            : undefined,
        targetPrice:
          typeof parsed.targetPrice === "number" &&
          Number.isFinite(parsed.targetPrice) &&
          parsed.targetPrice > 0
            ? parsed.targetPrice
            : undefined,
        timeframe:
          typeof parsed.timeframe === "string" && parsed.timeframe.trim()
            ? parsed.timeframe.trim()
            : undefined,
        title:
          typeof parsed.title === "string" && parsed.title.trim()
            ? parsed.title.trim()
            : undefined,
      };
    }
    return null;
  } catch {
    return null;
  }
}
