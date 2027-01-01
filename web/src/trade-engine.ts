import type { AgentV2CoreClient } from "./agents-v2";

type CoreRequestOnly = Pick<AgentV2CoreClient, "request"> & {
  instanceId?: string;
};

export type TradeMode = "manual" | "semi_auto" | "bot" | "ai_agent";

export type TradeStrategy =
  | "market"
  | "limit"
  | "bracket"
  | "trailing_atr"
  | "grid"
  | "dca"
  | "twap"
  | "stop_market"
  | "stop_limit"
  | "oco"
  | "scaled"
  | "trailing_pct"
  | "chase_limit"
  | "iceberg";

export type TradeSide = "buy" | "sell";

export interface TradeTakeProfitLeg {
  price: number;
  sizePct: number;
  triggered?: boolean;
  venueOrderId?: string;
}

export interface TradeFastLaneTelemetry {
  enabled: boolean;
  connected: boolean;
  lastTransport?: string;
  lastLatencyMs?: number;
  wsRequests?: number;
  restFallbacks?: number;
}

export interface TradeOrderRequest {
  intentId?: string;
  paperDelayMs?: number;
  paperAheadQty?: number;
  paperModel?: "standard" | "depth";
  venue: string;
  symbol: string;
  interval?: string;
  mode?: TradeMode;
  strategy?: TradeStrategy;
  side: TradeSide;
  quantity: number;
  accountId?: string;
  executionMode?: "paper" | "live";
  entryPrice?: number;
  stopPrice?: number;
  targetPrice?: number;
  takeProfitLegs?: TradeTakeProfitLeg[];
  breakevenOnTp1?: boolean;
  chaseOffsetBps?: number;
  chaseMaxPrice?: number;
  clipSize?: number;
  atrMultiplier?: number;
  trailPercent?: number;
  gridLower?: number;
  gridUpper?: number;
  gridLevels?: number;
  slices?: number;
  intervalSeconds?: number;
  leverage?: number;
  timeInForce?: "Gtc" | "Ioc" | "Fok" | "Alo";
  reduceOnly?: boolean;
  marginMode?: "isolated" | "cross";
  triggerPrice?: number;
  triggerIsMarket?: boolean;
  tpsl?: "tp" | "sl";
  grouping?: "na" | "normalTpsl" | "positionTpsl";
  vaultAddress?: string;
  prepareId?: string;
  agentNote?: string;
  fastSwap?: boolean;
}

export interface OptimisticTradeOrder {
  tempId: string;
  venue: string;
  symbol: string;
  side: TradeSide;
  orderType: string;
  price: number;
  size: number;
  flags: string;
  createdAt: number;
}

export function strategyDisplayName(strategy: string): string {
  switch (strategy.trim().toLowerCase()) {
    case "market":
      return "Market";
    case "limit":
      return "Limit";
    case "bracket":
      return "Bracket";
    case "trailing_atr":
      return "Trailing ATR";
    case "grid":
      return "Grid";
    case "dca":
      return "DCA";
    case "twap":
      return "TWAP";
    case "stop_market":
      return "Stop Market";
    case "stop_limit":
      return "Stop Limit";
    case "oco":
      return "OCO";
    case "scaled":
      return "Scaled";
    case "trailing_pct":
      return "Trailing %";
    case "chase_limit":
      return "Chase Limit";
    case "iceberg":
      return "Iceberg";
    default:
      return strategy;
  }
}

export interface TradeOrderPlan {
  intentId?: string;
  vaultAddress?: string;
  cancelRevision?: string;
  id: string;
  venue: string;
  symbol: string;
  interval: string;
  mode: TradeMode;
  strategy: TradeStrategy;
  side: TradeSide;
  status: string;
  simulated: boolean;
  accountId?: string;
  executionMode?: string;
  source?: string;
  botId?: string;
  agentId?: string;
  venueOrderId?: string;
  txSignature?: string;
  leverage?: number;
  marginMode?: "isolated" | "cross";
  timeInForce?: "Gtc" | "Ioc" | "Fok" | "Alo";
  reduceOnly?: boolean;
  triggerPrice?: number;
  triggerIsMarket?: boolean;
  tpsl?: "tp" | "sl";
  grouping?: string;
  quantity: number;
  filledQty: number;
  childFills?: Record<string, number>;
  avgFillPrice?: number;
  entryPrice?: number;
  stopPrice?: number;
  targetPrice?: number;
  takeProfitLegs?: TradeTakeProfitLeg[];
  breakevenOnTp1?: boolean;
  breakevenMoved?: boolean;
  stopOrderId?: string;
  chaseOffsetBps?: number;
  chaseMaxPrice?: number;
  chaseReprices?: number;
  clipSize?: number;
  clipsFilled?: number;
  activeClipQty?: number;
  execTransport?: string;
  execLatencyMs?: number;
  trailingStopPrice?: number;
  trailPercent?: number;
  trailPeakPrice?: number;
  stopTriggered?: boolean;
  atrMultiplier?: number;
  gridLower?: number;
  gridUpper?: number;
  gridLevels?: number;
  gridFills?: number;
  slices?: number;
  slicesFilled?: number;
  intervalSeconds?: number;
  markPrice?: number;
  feeUsd?: number;
  unrealizedPnlUsd: number;
  realizedPnlUsd: number;
  agentNote?: string;
  lastError?: string;
  createdAt: number;
  updatedAt: number;
  lastEvaluatedAt?: number;
}

export type DrawdownAction =
  | "pause_all"
  | "halve_sizing"
  | "flatten_paper_and_pause"
  | "flatten_all_reduce_only";

type SimulationNetwork =
  | "paper"
  | "hyperliquidTestnet"
  | "lighterTestnet"
  | "solanaDevnet"
  | "solanaTestnet"
  | "amoy";
type DailyRisk = {
  dailyLossUsd: number;
  dailyNotionalUsd?: number;
  carryE8?: number;
};
export function dailyRiskUsage(
  policy: Pick<TradeRiskPolicy, "dailyLossUsd" | "simulation"> | undefined,
  mode: string,
  venue: string,
  cluster: string | undefined,
  riskSync?: TradeSnapshot["hlRiskSync"],
): number | undefined {
  if (!policy) return;
  const scopes = policy.simulation;
  if (mode === "paper") return scopes?.paper?.dailyLossUsd;
  if (mode !== "live") return;
  if (
    (venue === "hyperliquid" || venue === "lighter") &&
    riskSync &&
    riskSync !== "ready"
  )
    return;
  switch (venue) {
    case "lighter":
    case "hyperliquid":
      if (cluster === "mainnet") return policy.dailyLossUsd;
      if (cluster === "testnet") {
        const usage =
          venue === "lighter"
            ? scopes?.lighterTestnet
            : scopes?.hyperliquidTestnet;
        if (!usage) return;
        return (
          (Math.round(usage.dailyLossUsd * 1e8) + (usage.carryE8 ?? 0)) / 1e8
        );
      }
      break;
    case "solana":
      if (cluster === "mainnet-beta") return policy.dailyLossUsd;
      if (cluster === "devnet") return scopes?.solanaDevnet?.dailyLossUsd;
      if (cluster === "testnet") return scopes?.solanaTestnet?.dailyLossUsd;
  }
}
export interface TradeRiskPolicy {
  simulation?: Partial<Record<SimulationNetwork, DailyRisk>>;
  maxOrderNotionalUsd: number;
  maxDailyNotionalUsd?: number;
  maxDailyLossUsd: number;
  maxOpenPlans: number;
  dailyNotionalUsd?: number;
  dailyLossUsd: number;
  dailyLossDay?: string;
  drawdownBreakerEnabled?: boolean;
  maxDailyDrawdownPct?: number;
  maxDailyDrawdownUsd?: number;
  drawdownAction?: DrawdownAction | string;
  drawdownIncludeUnrealized?: boolean;
  dailyPeakEquityUsd?: number;
  drawdownTripped?: boolean;
  drawdownTrippedAt?: number;
  drawdownTrippedReason?: string;
  drawdownSizingScale?: number;
}

export interface DrawdownVenueBreakdown {
  asOfMs?: number;
  venue: string;
  label: string;
  equityUsd: number;
  unrealizedUsd: number;
  mode: "paper" | "live" | "testnet" | string;
}

export interface PortfolioDrawdownStatus {
  enabled: boolean;
  tripped: boolean;
  trippedAt?: number;
  trippedReason?: string;
  action: DrawdownAction | string;
  includeUnrealized: boolean;
  maxDailyDrawdownPct: number;
  maxDailyDrawdownUsd: number;
  totalEquityUsd: number;
  dailyPeakEquityUsd: number;
  drawdownUsd: number;
  drawdownPct: number;
  dailyRealizedLossUsd: number;
  unrealizedPnlUsd: number;
  sizingScale: number;
  day: string;
  updatedAt: number;
  venues?: DrawdownVenueBreakdown[];
}

export interface TradeKillState {
  active: boolean;
  reason?: string;
  updatedBy?: string;
  updatedAt: number;
}

export interface TradePaperAccount {
  initialCapitalUsd: number;
  cashUsd: number;
  equityUsd: number;
  usedMarginUsd: number;
  freeMarginUsd: number;
  deficitUsd?: number;
  unrealizedPnlUsd: number;
  realizedPnlUsd: number;
  totalFeesUsd: number;
  totalFundingUsd: number;
  marginRatioPct: number;
  openPositionsCount: number;
  makerFeeBps: number;
  takerFeeBps: number;
  slippageBps: number;
  defaultLeverage: number;
  defaultMarginMode: "cross" | "isolated" | string;
  fundingRate8hBps: number;
  lastFundingAt: number;
  resetAt: number;
  updatedAt: number;
}

export interface TradePaperAccountUpdate {
  initialCapitalUsd?: number;
  makerFeeBps?: number;
  takerFeeBps?: number;
  slippageBps?: number;
  defaultLeverage?: number;
  defaultMarginMode?: "cross" | "isolated";
  fundingRate8hBps?: number;
}

export interface TradePaperPosition {
  id: string;
  taskId?: string;
  venue: string;
  symbol: string;
  side: TradeSide | string;
  status: "open" | "closed" | "liquidated" | string;
  marginMode: "cross" | "isolated" | string;
  leverage: number;
  quantity: number;
  entryPrice: number;
  markPrice: number;
  isolatedMarginUsd: number;
  maintenanceMarginUsd: number;
  liquidationPrice: number;
  unrealizedPnlUsd: number;
  realizedPnlUsd: number;
  feesUsd: number;
  fundingUsd: number;
  lastFundingAt?: number;
  stopPrice?: number;
  targetPrice?: number;
  takeProfitLegs?: TradeTakeProfitLeg[];
  breakevenOnTp1?: boolean;
  breakevenMoved?: boolean;
  trailPercent?: number;
  trailPeakPrice?: number;
  openedAt: number;
  closedAt?: number;
  updatedAt: number;
}

export interface TradePaperSpotBalance {
  venue: string;
  symbol: string;
  asset: string;
  quantity: number;
  avgEntryPrice: number;
  markPrice: number;
  costBasisUsd: number;
  marketValueUsd: number;
  unrealizedPnlUsd: number;
  realizedPnlUsd: number;
  feesUsd: number;
  updatedAt: number;
}

export interface TradePaperFundingPayment {
  id: string;
  positionId: string;
  venue: string;
  symbol: string;
  side: string;
  rate8hBps: number;
  notionalUsd: number;
  paymentUsd: number;
  elapsedSec: number;
  createdAt: number;
}

export interface TradePaperFill {
  id: string;
  planId?: string;
  positionId?: string;
  venue: string;
  symbol: string;
  side: string;
  strategy: string;
  liquidity: "maker" | "taker" | "liquidation" | string;
  quantity: number;
  price: number;
  notionalUsd: number;
  feeUsd: number;
  realizedPnlUsd: number;
  reduceOnly?: boolean;
  note?: string;
  createdAt: number;
}

export function stopNotice(snapshot?: Partial<TradeSnapshot> | null): string[] {
  if (!snapshot) return [];
  const messages: string[] = [];
  if (snapshot.verificationPending) messages.push("Pending verification");
  if (snapshot.killSwitchActive) messages.push("Trading stopped");
  if (snapshot.signerFreeze === "independent")
    messages.push("Signer frozen independently");
  if (snapshot.signerFreeze === "unavailable")
    messages.push("Signer unavailable");
  const { pending, inFlight } = snapshot.stop ?? {};
  if (pending?.length)
    messages.push("Pending cancellations: " + pending.length);
  if (inFlight) messages.push("In flight: " + inFlight);
  for (const p of snapshot.plans ?? []) {
    if (
      !p.simulated &&
      !p.reduceOnly &&
      p.filledQty > 0 &&
      (p.status === "cancelled" || p.status === "killed") &&
      (p.stopOrderId || p.stopPrice || p.takeProfitLegs?.length)
    ) {
      const closed = Object.values(p.childFills ?? {}).reduce(
        (a, b) => a + b,
        0,
      );
      const qty =
        closed === 0
          ? p.filledQty + " filled"
          : closed > p.filledQty
            ? "Check fills"
            : Number((p.filledQty - closed).toPrecision(12)) + " remaining";
      if (closed === p.filledQty) continue;
      messages.push(p.symbol + " · " + qty + " · Check protection at venue");
    }
  }
  return messages;
}

export interface TradeSnapshot {
  // Local view metadata. Never infer freshness from the saved policy.
  readEpoch?: number;
  verificationPending?: boolean;
  hlRiskSync?: "pending" | "ready" | "failed";
  executionProfile: string;
  simulated: boolean;
  signerFreeze?:
    "clear" | "independent" | "trade_stop" | "unavailable" | "not_configured";
  stop?: { pending?: { orderId: string }[]; inFlight?: number };
  killSwitchActive: boolean;
  killReason?: string;
  policy: TradeRiskPolicy;
  activeCount: number;
  plans: TradeOrderPlan[];
  paperAccount?: TradePaperAccount | null;
  paperPositions?: TradePaperPosition[];
  paperFills?: TradePaperFill[];
  paperSpotBalances?: TradePaperSpotBalance[];
  paperFunding?: TradePaperFundingPayment[];
  fastLane?: TradeFastLaneTelemetry | null;
}

export function updatePaperAccount(
  core: CoreRequestOnly,
  update: TradePaperAccountUpdate,
): Promise<TradePaperAccount> {
  return core.request<TradePaperAccount>("trade/paper/account", "PUT", update);
}

export function resetPaperAccount(
  core: CoreRequestOnly,
  initialCapitalUsd?: number,
): Promise<TradePaperAccount> {
  return core.request<TradePaperAccount>(
    "trade/paper/reset",
    "POST",
    initialCapitalUsd ? { initialCapitalUsd } : {},
  );
}

export function closePaperPosition(
  core: CoreRequestOnly,
  idOrSymbol: string,
  quantity?: number,
): Promise<TradePaperPosition> {
  return core.request<TradePaperPosition>(
    `trade/paper/positions/${encodeURIComponent(idOrSymbol)}/close`,
    "POST",
    quantity && quantity > 0 ? { quantity } : {},
  );
}

export function updatePaperPositionTPSL(
  core: CoreRequestOnly,
  idOrSymbol: string,
  update: { stopPrice?: number; targetPrice?: number },
): Promise<TradePaperPosition> {
  return core.request<TradePaperPosition>(
    `trade/paper/positions/${encodeURIComponent(idOrSymbol)}/tpsl`,
    "PATCH",
    update,
  );
}

export function reversePaperPosition(
  core: CoreRequestOnly,
  idOrSymbol: string,
): Promise<TradePaperPosition> {
  return core.request<TradePaperPosition>(
    `trade/paper/positions/${encodeURIComponent(idOrSymbol)}/reverse`,
    "POST",
    {},
  );
}

export interface TradeEvaluateSummary {
  evaluated: number;
  updated: number;
  triggered: number;
  completed: number;
  killed: number;
  halted?: boolean;
}

// Tab-local warning only. Store an opaque ticket and digest, never the
// order, credentials or a replayable request. SQLite remains authoritative.
const pendingKey = "fased.trade.unverified.v1";
const warningStores = new Map<string, ReturnType<typeof loadWarnings>>();
function warningsFor(core: CoreRequestOnly) {
  const key = core.instanceId ? pendingKey + "." + core.instanceId : pendingKey;
  let store = warningStores.get(key);
  if (!store) {
    store = loadWarnings(key);
    warningStores.set(key, store);
  }
  return store;
}
function loadWarnings(storageKey: string) {
  const pendingOrders = new Map<string, string>();
  try {
    const saved: unknown = JSON.parse(
      sessionStorage.getItem(storageKey) ?? "[]",
    );
    if (Array.isArray(saved))
      for (const pair of saved) {
        if (
          Array.isArray(pair) &&
          typeof pair[0] === "string" &&
          typeof pair[1] === "string"
        )
          pendingOrders.set(pair[0], pair[1]);
      }
  } catch {
    /* Storage may be disabled. Keep the in-memory warning. */
  }

  function saveWarnings() {
    try {
      // Persist browser UUIDs only, never a caller's arbitrary reference.
      const saved = [...pendingOrders].filter(([id]) =>
        /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(id),
      );
      if (saved.length)
        sessionStorage.setItem(storageKey, JSON.stringify(saved));
      else sessionStorage.removeItem(storageKey);
    } catch {
      /* A storage error must not change a submission outcome. */
    }
  }

  return { pendingOrders, saveWarnings };
}

async function receiptScope(p: TradeOrderRequest | TradeOrderPlan) {
  const terms = [
    p.intentId,
    p.accountId,
    p.venue,
    p.symbol,
    p.side,
    p.quantity,
    p.strategy || "market",
    p.interval,
    p.mode,
    // Market and chase prices are produced by the engine after review.
    p.strategy && p.strategy !== "market" && p.strategy !== "chase_limit"
      ? p.entryPrice
      : undefined,
    p.timeInForce?.toLowerCase(),
    p.leverage,
    p.marginMode,
    p.stopPrice,
    p.targetPrice,
    p.triggerPrice,
    !!p.triggerIsMarket,
    p.tpsl,
    p.grouping,
    p.takeProfitLegs?.map(({ price, sizePct }) => [price, sizePct]) ?? [],
    !!p.breakevenOnTp1,
    p.chaseOffsetBps ?? 0,
    p.chaseMaxPrice,
    p.clipSize,
    p.atrMultiplier,
    p.trailPercent,
    p.gridLower,
    p.gridUpper,
    p.gridLevels,
    p.slices,
    p.intervalSeconds,
    !!p.reduceOnly,
    p.vaultAddress?.trim().toLowerCase() || "",
  ];
  try {
    const digest = await crypto.subtle.digest(
      "SHA-256",
      new TextEncoder().encode(JSON.stringify(terms)),
    );
    return Array.from(new Uint8Array(digest), (b) =>
      b.toString(16).padStart(2, "0"),
    ).join("");
  } catch {
    return "";
  }
}

export async function getTradeState(
  core: CoreRequestOnly,
): Promise<TradeSnapshot> {
  const instanceId = core.instanceId;
  const { pendingOrders, saveWarnings } = warningsFor(core);
  const snapshot = await core.request<TradeSnapshot>("trade/state");
  if (!pendingOrders.size) return snapshot;
  if (!instanceId || instanceId !== core.instanceId)
    return { ...snapshot, verificationPending: true };
  const unique = new Map<string, TradeOrderPlan | null>();
  for (const plan of snapshot.plans ?? []) {
    const id = plan.intentId;
    if (id && pendingOrders.has(id))
      unique.set(id, unique.has(id) ? null : plan);
  }
  let changed = false;
  for (const [id, scope] of pendingOrders) {
    const p = unique.get(id);
    if (
      !scope ||
      !p?.id?.trim() ||
      ![
        "active",
        "filled",
        "triggered",
        "completed",
        "cancelled",
        "killed",
      ].includes(p.status) ||
      p.simulated !== false ||
      p.executionMode !== "live" ||
      !p.venueOrderId?.trim() ||
      p.venueOrderId.trim() === "0"
    )
      continue;
    if ((await receiptScope(p)) === scope && pendingOrders.get(id) === scope) {
      pendingOrders.delete(id);
      changed = true;
    }
  }
  if (changed) saveWarnings();
  return { ...snapshot, verificationPending: pendingOrders.size > 0 };
}

async function checkTradeBinding(
  core: CoreRequestOnly,
  req: Pick<TradeOrderRequest, "accountId" | "executionMode" | "venue">,
) {
  const selected = selectedTradeAccount(
    (await getTradeAccounts(core)).accounts,
    req.accountId ?? "",
    req.venue,
  );
  if (!selected || selected.executionMode !== req.executionMode)
    throw new Error("Account unavailable. Select an account again.");
}

// Step-up and transport retries share the ticket's identity. A fresh ticket
// can intentionally repeat identical terms. Never cache credentials.
const ticketIds = new WeakMap<TradeOrderRequest, string>();
export class PendingTradeSubmission extends Error {}
export async function submitTradeOrder(
  core: CoreRequestOnly,
  req: TradeOrderRequest,
  stepUpToken?: string,
): Promise<TradeOrderPlan> {
  await checkTradeBinding(core, req);
  const { pendingOrders, saveWarnings } = warningsFor(core);
  let warningId: string | undefined;
  if (
    req.executionMode === "live" &&
    ["hyperliquid", "lighter"].includes(req.venue)
  ) {
    const intentId = req.intentId ?? ticketIds.get(req) ?? crypto.randomUUID();
    ticketIds.set(req, intentId);
    req = { ...req, intentId };
    const scope = await receiptScope(req);
    if (pendingOrders.has(intentId))
      throw new PendingTradeSubmission("Pending verification");
    warningId = intentId;
    pendingOrders.set(intentId, scope);
    saveWarnings();
  }
  const clearAttempt = () => {
    if (warningId && pendingOrders.delete(warningId)) saveWarnings();
  };
  const plan = await core
    .request<TradeOrderPlan>(
      "trade/orders",
      "POST",
      req,
      undefined,
      stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
    )
    .catch((error: unknown) => {
      // Preserve explicit rejections and the owner's step-up challenge.
      const status =
        error && typeof error === "object" && "status" in error
          ? error.status
          : undefined;
      if (
        typeof status === "number" &&
        status >= 400 &&
        status < 500 &&
        status !== 408 &&
        !(
          status === 400 &&
          error instanceof Error &&
          error.message.includes("execution needs reconciliation")
        )
      ) {
        clearAttempt();
        throw error;
      }
      throw new PendingTradeSubmission("Pending verification", {
        cause: error,
      });
    });
  if (
    typeof plan?.id !== "string" ||
    !plan.id.trim() ||
    (warningId && plan.intentId && plan.intentId !== warningId)
  )
    throw new PendingTradeSubmission("Pending verification");
  clearAttempt();
  return plan;
}

export async function cancelTradeOrder(
  core: CoreRequestOnly,
  id: string,
  cancelRevision?: string,
): Promise<TradeOrderPlan> {
  return core.request<TradeOrderPlan>(
    `trade/orders/${encodeURIComponent(id)}/cancel`,
    "POST",
    cancelRevision === undefined ? {} : { cancelRevision },
  );
}

export interface TradeOrderPriceUpdate {
  entryPrice?: number;
  triggerPrice?: number;
  stopPrice?: number;
  targetPrice?: number;
  trailingStopPrice?: number;
  gridLower?: number;
  gridUpper?: number;
}

export async function updateTradeOrderPrices(
  core: CoreRequestOnly,
  id: string,
  update: TradeOrderPriceUpdate,
): Promise<TradeOrderPlan> {
  return core.request<TradeOrderPlan>(
    `trade/orders/${encodeURIComponent(id)}`,
    "PATCH",
    update,
  );
}

export async function evaluateTradeOrders(
  core: CoreRequestOnly,
): Promise<TradeEvaluateSummary> {
  return core.request<TradeEvaluateSummary>("trade/evaluate", "POST", {});
}

type PortfolioRequest = CoreRequestOnly["request"] & {
  sessionEpoch?: () => number;
};
const pendingPortfolio = new WeakMap<
  PortfolioRequest,
  {
    epoch: number;
    result: Promise<PortfolioDrawdownStatus>;
  }
>();

async function changePortfolio<T>(
  core: CoreRequestOnly,
  write: () => Promise<T>,
) {
  pendingPortfolio.delete(core.request);
  try {
    return await write();
  } finally {
    pendingPortfolio.delete(core.request);
  }
}

export function updateTradePolicy(
  core: CoreRequestOnly,
  policy: Partial<TradeRiskPolicy>,
): Promise<TradeRiskPolicy> {
  return changePortfolio(core, () =>
    core.request<TradeRiskPolicy>("trade/policy", "PUT", policy),
  );
}

// No settled equity snapshot is cached. Each new poll rechecks freshness.
export function fetchPortfolioDrawdown({
  request,
}: {
  request: PortfolioRequest;
}): Promise<PortfolioDrawdownStatus> {
  const epoch = request.sessionEpoch?.() ?? 0;
  const active = pendingPortfolio.get(request);
  if (active?.epoch === epoch) return active.result;
  const result = request<PortfolioDrawdownStatus>("trade/drawdown")
    .then((value) => {
      if ((request.sessionEpoch?.() ?? 0) !== epoch)
        throw new Error("Session changed");
      if (pendingPortfolio.get(request)?.result !== result)
        throw new Error("Portfolio read superseded");
      return value;
    })
    .finally(() => {
      if (pendingPortfolio.get(request)?.result === result)
        pendingPortfolio.delete(request);
    });
  pendingPortfolio.set(request, { epoch, result });
  return result;
}

export function resetPortfolioDrawdown(
  core: CoreRequestOnly,
): Promise<PortfolioDrawdownStatus> {
  return changePortfolio(core, () =>
    core.request<PortfolioDrawdownStatus>("trade/drawdown/reset", "POST", {}),
  );
}

export async function setGlobalKillSwitch(
  core: CoreRequestOnly,
  active: boolean,
  reason = "",
  stepUpToken?: string,
): Promise<TradeKillState> {
  return core.request<TradeKillState>(
    "trade/kill",
    "POST",
    {
      active,
      reason,
    },
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export interface TradeAccountOption {
  id: string;
  label: string;
  kind: "paper" | "solana" | "exchange" | string;
  executionMode: "paper" | "live";
  address?: string;
  venue?: string;
  role?: string;
  custody?: string;
  cluster?: string;
  builderFeeApproved?: boolean;
  builderFeeRatePct?: string;
  builderAddress?: string;
}

export function tradeExecutionLabel(id: string, network?: string) {
  if (id === "paper") return "Paper mode";
  switch (network?.trim().toLowerCase()) {
    case "devnet":
      return "Devnet";
    case "testnet":
      return "Testnet";
    case "mainnet":
    case "mainnet-beta":
      return "Live execution";
    default:
      return "Unavailable";
  }
}

// Retain a stale ID in the caller for display. Only explicit, matching routes can submit.
export function selectedTradeAccount(
  accounts: TradeAccountOption[],
  id: string,
  venue: string,
) {
  const account = accounts.find((a) => a.id === id);
  if (!account) return undefined;
  if (id === "paper")
    return account.executionMode === "paper" ? account : undefined;
  if (
    account.executionMode !== "live" ||
    !account.venue ||
    (!id.startsWith("venue:") && !id.startsWith("@wallet:"))
  )
    return undefined;
  return account.venue.toLowerCase() === venue.trim().toLowerCase()
    ? account
    : undefined;
}

export interface TradeBot {
  id: string;
  name: string;
  kind: "fasedscript" | "ai_agent";
  accountId: string;
  executionMode: "paper" | "live";
  venue: string;
  symbol: string;
  interval: string;
  scriptId?: string;
  agentId?: string;
  maxNotionalUsd: number;
  status: "running" | "paused" | "stopped";
  lastSignal?: string;
  lastError?: string;
  totalOrders: number;
  lastTickAt?: number;
  createdAt: number;
}

export async function getTradeAccounts(
  core: CoreRequestOnly,
): Promise<{ accounts: TradeAccountOption[]; incomplete: boolean }> {
  const paper: TradeAccountOption = {
    id: "paper",
    label: "Paper",
    kind: "paper",
    executionMode: "paper",
  };
  const result = await core
    .request<{
      accounts?: TradeAccountOption[];
      incomplete?: boolean;
    }>("trade/accounts")
    .catch(() => null);
  const rows = result?.accounts;
  if (!Array.isArray(rows) || !rows.length)
    return { accounts: [paper], incomplete: true };

  // A stale or ambiguous live selection must never resolve to another row.
  const seen = new Set<string>();
  const accounts = [paper];
  for (const row of rows) {
    if (typeof row?.id !== "string" || !row.id || seen.has(row.id))
      return { accounts: [paper], incomplete: true };
    seen.add(row.id);
    if (row.id === "paper") continue;
    if (typeof row.venue !== "string")
      return { accounts: [paper], incomplete: true };
    const venue = row.venue.toLowerCase();
    if (
      row.executionMode === "live" &&
      ((row.id.startsWith("@wallet:") && venue === "solana") ||
        (row.id.startsWith("venue:") &&
          (venue === "hyperliquid" || venue === "lighter")))
    )
      accounts.push(row);
  }
  return { accounts, incomplete: result?.incomplete === true };
}

export async function listTradeBots(
  core: CoreRequestOnly,
): Promise<TradeBot[]> {
  try {
    const res = await core.request<{ bots?: TradeBot[] }>("trade/bots");
    return res.bots ?? [];
  } catch {
    return [];
  }
}

export async function createTradeBot(
  core: CoreRequestOnly,
  req: Pick<
    TradeBot,
    | "name"
    | "kind"
    | "accountId"
    | "executionMode"
    | "venue"
    | "symbol"
    | "interval"
    | "scriptId"
    | "agentId"
    | "maxNotionalUsd"
  >,
): Promise<TradeBot> {
  await checkTradeBinding(core, req);
  return core.request<TradeBot>("trade/bots", "POST", req);
}

export async function setTradeBotStatus(
  core: CoreRequestOnly,
  id: string,
  action: "start" | "pause" | "stop",
): Promise<TradeBot> {
  return core.request<TradeBot>(
    `trade/bots/${encodeURIComponent(id)}/${action}`,
    "POST",
    {},
  );
}

export async function deleteTradeBot(
  core: CoreRequestOnly,
  id: string,
): Promise<void> {
  await core.request(`trade/bots/${encodeURIComponent(id)}`, "DELETE");
}

export type SolanaTriggerKind =
  | "limit"
  | "trailing_stop"
  | "oco"
  | "otoco"
  | "dca"
  | "ladder"
  | "twap"
  | "grid"
  | "ratio_gate"
  | "ejector"
  | "whale_copy";

export type SolanaTriggerEngine =
  "local_sovereign" | "onchain_jupiter_v1" | "onchain_jupiter_recurring";

export interface TriggerRung {
  targetPriceUsd?: number;
  targetMarketCapUsd?: number;
  allocationPct: number;
  filled?: boolean;
  txSignature?: string;
}

export interface SolanaTrigger {
  id: string;
  walletId: string;
  walletHandle: string;
  cluster?: string;
  kind: SolanaTriggerKind;
  engine: SolanaTriggerEngine;
  status:
    | "active"
    | "waiting_entry"
    | "armed_exit"
    | "paused"
    | "filled"
    | "cancelled"
    | "expired"
    | "failed"
    | string;
  inputMint: string;
  inputSymbol: string;
  inputDecimals: number;
  outputMint: string;
  outputSymbol: string;
  outputDecimals: number;
  trackMint: string;
  trackSymbol?: string;
  amountHuman: string;
  slippageBps: number;
  dynamicSlippage?: boolean;
  mevProtectMode?: "standard" | "jito_turbo" | "helius_sender" | string;
  mevTipLamports?: number;
  maxPriorityFeeLamports?: number;
  direction?: "below" | "above" | string;
  targetMode?: "price_usd" | "market_cap_usd" | string;
  targetPriceUsd?: number;
  minPriceUsd?: number;
  maxPriceUsd?: number;
  targetMarketCapUsd?: number;
  trailBps?: number;
  peakPriceUsd?: number;
  takeProfitPriceUsd?: number;
  stopLossPriceUsd?: number;
  entryPriceUsd?: number;
  moveStopToBreakeven?: boolean;
  ladderRungs?: TriggerRung[];
  totalSlices?: number;
  executedSlices?: number;
  intervalSeconds?: number;
  jitterPct?: number;
  maxPriceImpactBps?: number;
  gridLowerUsd?: number;
  gridUpperUsd?: number;
  gridLevels?: number;
  lastGridIndex?: number;
  gateMint?: string;
  gateSymbol?: string;
  gateDirection?: "above" | "below" | string;
  gatePriceUsd?: number;
  liquidityDropPct?: number;
  baselineLiquidityUsd?: number;
  flashDropBps?: number;
  ejectOnFreezeAuthority?: boolean;
  ejectOnSus?: boolean;
  whaleAddress?: string;
  whaleLabel?: string;
  minWhaleTradeUsd?: number;
  copyScalePct?: number;
  copyAction?: "mirror_swap" | "alert_only" | string;
  nextRunAt?: number;
  onchainOrderPubkey?: string;
  lastPriceUsd?: number;
  lastMarketCapUsd?: number;
  lastTxSignature?: string;
  triggeredLeg?: string;
  lastError?: string;
  expiresAt?: number;
  createdAt: number;
  updatedAt: number;
}

export interface CreateSolanaTriggerRequest {
  walletId: string;
  kind: SolanaTriggerKind;
  engine?: SolanaTriggerEngine;
  inputMint: string;
  inputDecimals?: number;
  outputMint: string;
  outputDecimals?: number;
  trackMint?: string;
  amountHuman: string;
  slippageBps?: number;
  dynamicSlippage?: boolean;
  mevProtectMode?: "standard" | "jito_turbo" | "helius_sender";
  mevTipLamports?: number;
  maxPriorityFeeLamports?: number;
  direction?: "below" | "above";
  targetMode?: "price_usd" | "market_cap_usd";
  targetPriceUsd?: number;
  minPriceUsd?: number;
  maxPriceUsd?: number;
  targetMarketCapUsd?: number;
  trailBps?: number;
  peakPriceUsd?: number;
  takeProfitPriceUsd?: number;
  stopLossPriceUsd?: number;
  entryPriceUsd?: number;
  moveStopToBreakeven?: boolean;
  ladderRungs?: TriggerRung[];
  totalSlices?: number;
  intervalSeconds?: number;
  jitterPct?: number;
  maxPriceImpactBps?: number;
  gridLowerUsd?: number;
  gridUpperUsd?: number;
  gridLevels?: number;
  gateMint?: string;
  gateSymbol?: string;
  gateDirection?: "above" | "below";
  gatePriceUsd?: number;
  liquidityDropPct?: number;
  flashDropBps?: number;
  ejectOnFreezeAuthority?: boolean;
  ejectOnSus?: boolean;
  whaleAddress?: string;
  whaleLabel?: string;
  minWhaleTradeUsd?: number;
  copyScalePct?: number;
  copyAction?: "mirror_swap" | "alert_only";
  expiresAt?: number;
}

export async function listSolanaTriggers(
  core: CoreRequestOnly,
  walletId?: string,
): Promise<SolanaTrigger[]> {
  try {
    const q = walletId ? `?walletId=${encodeURIComponent(walletId)}` : "";
    const res = await core.request<{ triggers?: SolanaTrigger[] }>(
      `trade/solana/triggers${q}`,
    );
    return res.triggers ?? [];
  } catch {
    return [];
  }
}

export async function createSolanaTrigger(
  core: CoreRequestOnly,
  req: CreateSolanaTriggerRequest,
  stepUpToken?: string,
): Promise<SolanaTrigger> {
  return core.request<SolanaTrigger>(
    "trade/solana/triggers",
    "POST",
    req,
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export async function updateSolanaTrigger(
  core: CoreRequestOnly,
  id: string,
  patch: Partial<{
    status: "active" | "paused";
    amountHuman: string;
    slippageBps: number;
    targetPriceUsd: number;
    targetMarketCapUsd: number;
    trailBps: number;
    takeProfitPriceUsd: number;
    stopLossPriceUsd: number;
  }>,
): Promise<SolanaTrigger> {
  return core.request<SolanaTrigger>(
    `trade/solana/triggers/${encodeURIComponent(id)}`,
    "PATCH",
    patch,
  );
}

export async function cancelSolanaTrigger(
  core: CoreRequestOnly,
  id: string,
  stepUpToken?: string,
): Promise<SolanaTrigger> {
  return core.request<SolanaTrigger>(
    `trade/solana/triggers/${encodeURIComponent(id)}/cancel`,
    "POST",
    {},
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export async function deleteSolanaTrigger(
  core: CoreRequestOnly,
  id: string,
): Promise<void> {
  await core.request(
    `trade/solana/triggers/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export async function evaluateSolanaTriggers(core: CoreRequestOnly): Promise<{
  evaluated: number;
  triggered: number;
  expired: number;
  failed: number;
  halted?: boolean;
}> {
  return core.request("trade/solana/triggers/evaluate", "POST", {});
}

export async function reconcileSolanaTriggers(core: CoreRequestOnly): Promise<{
  updated: number;
  triggers?: SolanaTrigger[];
}> {
  return core.request("trade/solana/triggers/reconcile", "POST", {});
}

export const TRADE_SOLANA_HANDOFF_KEY = "fased.trade.solana-handoff.v1";

export function setTradeSolanaHandoff(handoff: {
  walletId?: string;
  walletHandle?: string;
  mint: string;
  symbol?: string;
}): void {
  try {
    sessionStorage.setItem(TRADE_SOLANA_HANDOFF_KEY, JSON.stringify(handoff));
  } catch {}
}

export function consumeTradeSolanaHandoff(): {
  walletId?: string;
  walletHandle?: string;
  mint: string;
  symbol?: string;
} | null {
  try {
    const raw = sessionStorage.getItem(TRADE_SOLANA_HANDOFF_KEY);
    if (!raw) return null;
    sessionStorage.removeItem(TRADE_SOLANA_HANDOFF_KEY);
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed.mint === "string" && parsed.mint.length >= 32) {
      return parsed;
    }
  } catch {}
  return null;
}
