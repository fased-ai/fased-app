import type { AgentV2CoreClient } from "./agents-v2";

export type PolymarketBookLevel = {
  price: number;
  size: number;
};

export type PolymarketMarketBook = {
  version?: "v1" | "v2";
  fees?: { r: number; e: number; to: boolean };
  marketId: string;
  conditionId?: string;
  slug?: string;
  question: string;
  rulesPrimary: string;
  resolutionSource?: string;
  endDateIso?: string;
  acceptingOrders: boolean;
  closed: boolean;
  negRisk: boolean;
  umaStatus?: string;
  tickSize: number;
  minOrderSize: number;
  yesTokenId?: string;
  noTokenId?: string;
  yesBestBid: number;
  yesBestAsk: number;
  yesMid: number;
  noBestBid: number;
  noBestAsk: number;
  noMid: number;
  yesBids?: PolymarketBookLevel[];
  yesAsks?: PolymarketBookLevel[];
  noBids?: PolymarketBookLevel[];
  noAsks?: PolymarketBookLevel[];
  spreadPct: number;
  liquidityUsd: number;
  volume24hUsd: number;
  url?: string;
  fixture?: boolean;
  fetchedAt: number;
};

export type PolymarketRuleAudit = {
  passed: boolean;
  verdict: "pass" | "veto" | string;
  code?: string;
  reasons?: string[];
  summary: string;
  riskLevel: "low" | "medium" | "high" | string;
  auditedAt: number;
};

export type PolymarketBuilderSchedule = {
  enabled: boolean;
  builderCode?: string;
  attributionMode: "public_code" | "none" | string;
};

export type PolymarketSignerWallet = {
  id: string;
  name: string;
  address: string;
  role: string;
  frozen: boolean;
};

export type PolymarketBookResponse = {
  book: PolymarketMarketBook;
  ruleAudit: PolymarketRuleAudit;
  builder: PolymarketBuilderSchedule;
  evmWallets?: PolymarketSignerWallet[];
};

export type PolymarketOrderRequest = {
  paperIntentId?: string;
  expectedAsset?: string;
  expectedVersion?: string;
  expectedSpend?: string;
  marketId: string;
  slug?: string;
  question?: string;
  outcome: "YES" | "NO";
  side: "buy" | "sell";
  notionalUsd: number;
  limitPrice?: number;
  executionMode: "paper" | "live";
  walletId?: string;
  network?: "polygon" | "amoy";
  signatureType?: 0 | 1 | 2;
  funderAddress?: string;
  storyId?: string;
  clusterKey?: string;
};

export type PolymarketOrderRecord = {
  id: string;
  marketId: string;
  slug?: string;
  question: string;
  outcome: "YES" | "NO" | string;
  tokenId?: string;
  side: "buy" | "sell" | string;
  executionMode: "paper" | "live" | string;
  network: string;
  status: string;
  matchedShares?: string;
  limitPrice: number;
  fillPrice?: number;
  shares: number;
  notionalUsd: number;
  feeUsd: number;
  builderCode?: string;
  builderHeaderMode?: string;
  walletId?: string;
  signerAddress?: string;
  orderHash?: string;
  venueOrderId?: string;
  ruleAudit: PolymarketRuleAudit;
  createdAt: number;
};

export async function fetchPolymarketBook(
  core: AgentV2CoreClient,
  marketId: string,
  slug?: string,
): Promise<PolymarketBookResponse> {
  const qs = new URLSearchParams();
  if (marketId) qs.set("marketId", marketId);
  if (slug) qs.set("slug", slug);
  return core.request<PolymarketBookResponse>(
    `predictions/polymarket/book?${qs.toString()}`,
    "GET",
  );
}

export async function fetchPolymarketOrders(
  core: AgentV2CoreClient,
  marketId?: string,
  limit = 20,
): Promise<{ orders: PolymarketOrderRecord[]; count: number }> {
  const qs = new URLSearchParams({ limit: String(limit) });
  if (marketId) qs.set("marketId", marketId);
  return core.request<{ orders: PolymarketOrderRecord[]; count: number }>(
    `predictions/polymarket/orders?${qs.toString()}`,
    "GET",
  );
}

export type PolymarketL2Status = {
  walletId: string;
  address?: string;
  network: string;
  chainId: number;
  derived: boolean;
  apiKeyMasked?: string;
  derivedAt?: number;
};

export type PolymarketLiveOpenOrder = {
  id: string;
  status: string;
  market?: string;
  asset_id?: string;
  side?: string;
  price?: string;
  original_size?: string;
  size_matched?: string;
};

export type PolymarketOrderSyncResult = {
  walletId: string;
  network: string;
  chainId: number;
  openCount: number;
  updatedCount: number;
  openOrders: PolymarketLiveOpenOrder[];
  orders: PolymarketOrderRecord[];
};

export type PolymarketPolygonReadiness = {
  walletId: string;
  address: string;
  funderAddress?: string;
  network: string;
  chainId: number;
  polBalance: number;
  polWei: string;
  collateralBalance: number;
  collateralRaw: string;
  nativeUsdcBalance?: number;
  hasGas: boolean;
  allowanceCtf: number;
  positionAllowance: number;
  positionApproved: boolean;
  allowanceNegRisk: number;
  allowanceAdapter: number;
  usdcApproved: boolean;
  ctfApproved: boolean;
  ctfExchangeApproved: boolean;
  negRiskExchangeApproved: boolean;
  negRiskAdapterApproved: boolean;
  negRiskReady: boolean;
  ready: boolean;
  missingApprovals: number;
  rpcHost?: string;
  fixture?: boolean;
  checkedAt: number;
};

export type PolymarketApprovalTx = {
  kind: string;
  contract: string;
  spender: string;
  label: string;
  txHash?: string;
  state: string;
  error?: string;
};

export type PolymarketApprovalResult = {
  walletId: string;
  address: string;
  network: string;
  chainId: number;
  submitted: number;
  skipped: number;
  results: PolymarketApprovalTx[];
};

export type PolymarketApproveRequest = {
  version?: "v1" | "v2";
  walletId: string;
  network?: "polygon" | "amoy";
  includeNegRisk?: boolean;
  maxApprovalUsd: number;
  dryRun?: boolean;
};

export async function fetchPolymarketReadiness(
  core: AgentV2CoreClient,
  walletId: string,
  network: "polygon" | "amoy" = "polygon",
  negRisk = false,
  force = false,
): Promise<{ readiness: PolymarketPolygonReadiness }> {
  const qs = new URLSearchParams({ walletId, network });
  if (negRisk) qs.set("negRisk", "1");
  if (force) qs.set("force", "1");
  return core.request<{ readiness: PolymarketPolygonReadiness }>(
    `predictions/polymarket/readiness?${qs.toString()}`,
    "GET",
  );
}

export function validApprovalLimit(raw: string) {
  return (
    /^\d+(?:\.\d{1,6})?$/.test(raw) && Number(raw) > 0 && Number(raw) < 2 ** 32
  );
}

export async function approvePolymarketContracts(
  core: AgentV2CoreClient,
  req: PolymarketApproveRequest,
  stepUpToken?: string,
): Promise<{
  approval: PolymarketApprovalResult;
  readiness: PolymarketPolygonReadiness;
}> {
  if (!validApprovalLimit(String(req.maxApprovalUsd)))
    throw new Error("Invalid approval limit");
  if (
    req.network !== "amoy" &&
    (req.network !== "polygon" ||
      typeof req.includeNegRisk !== "boolean" ||
      (req.version === "v2" && req.includeNegRisk))
  )
    throw new Error("Explicit Polygon spending scope required");
  return core.request<{
    approval: PolymarketApprovalResult;
    readiness: PolymarketPolygonReadiness;
  }>(
    "predictions/polymarket/approve",
    "POST",
    {
      walletId: req.walletId,
      network: req.network ?? "polygon",
      ...(req.network === "polygon"
        ? { scope: req.version === "v2" ? "exchange-v3-pusd" : "ctf-v2-pusd" }
        : {}),
      includeNegRisk: req.includeNegRisk,
      maxApprovalUsd: req.maxApprovalUsd,
      dryRun: req.dryRun,
    },
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

async function paperDigest(value: string) {
  const bytes = await crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(value),
  );
  return Array.from(new Uint8Array(bytes), (b) =>
    b.toString(16).padStart(2, "0"),
  ).join("");
}

// Keep only opaque retry identities in this tab. The Core ledger is authoritative.
// Never send a new order if we cannot save the identity before dispatch.
export async function submitPaperOrder(
  core: AgentV2CoreClient,
  req: PolymarketOrderRequest,
) {
  if (req.executionMode !== "paper" || !core.instanceId)
    throw new Error("Expected a Paper order");
  const payload = { ...req, paperIntentId: undefined };
  const terms = JSON.stringify(payload, Object.keys(payload).sort());
  const key =
    "fased.paper.pm.v1." +
    (await paperDigest(JSON.stringify([core.instanceId, terms])));
  const saved = sessionStorage.getItem(key);
  const id = saved ?? crypto.randomUUID();
  if (
    !/^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/.test(
      id,
    )
  )
    throw new Error("Invalid Paper retry identity");
  if (saved === null) sessionStorage.setItem(key, id);
  const result = await submitPolymarketOrder(core, {
    ...payload,
    paperIntentId: id,
  });
  const order = result?.order;
  if (
    order?.id !== "pm_" + (await paperDigest(id)) ||
    order.executionMode !== "paper" ||
    order.status !== "filled_paper" ||
    order.side !== payload.side ||
    order.outcome !== payload.outcome ||
    !Number.isFinite(order.notionalUsd) ||
    order.notionalUsd <= 0
  )
    throw new Error("Missing Paper order receipt");
  // A delayed response for a previous ID must not retire a newer ticket.
  if (sessionStorage.getItem(key) === id) sessionStorage.removeItem(key);
  return result;
}

export async function submitPolymarketOrder(
  core: AgentV2CoreClient,
  req: PolymarketOrderRequest,
  stepUpToken?: string,
): Promise<{ order: PolymarketOrderRecord }> {
  return core.request<{ order: PolymarketOrderRecord }>(
    "predictions/polymarket/order",
    "POST",
    req,
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export async function fetchPolymarketL2Status(
  core: AgentV2CoreClient,
  walletId: string,
  network: "polygon" | "amoy" = "polygon",
): Promise<{ status: PolymarketL2Status }> {
  const qs = new URLSearchParams({ walletId, network });
  return core.request<{ status: PolymarketL2Status }>(
    `predictions/polymarket/l2-status?${qs.toString()}`,
    "GET",
  );
}

export async function derivePolymarketL2Creds(
  core: AgentV2CoreClient,
  walletId: string,
  network: "polygon" | "amoy" = "polygon",
  stepUpToken?: string,
): Promise<{ status: PolymarketL2Status }> {
  return core.request<{ status: PolymarketL2Status }>(
    "predictions/polymarket/l2-derive",
    "POST",
    { walletId, network },
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export function canCancelPolymarketOrder(
  order: Pick<
    PolymarketOrderRecord,
    "executionMode" | "status" | "walletId" | "venueOrderId" | "network"
  >,
  wallet: string,
) {
  return (
    order.executionMode === "live" &&
    order.status === "submitted_live" &&
    !!wallet &&
    order.walletId === wallet &&
    !!order.venueOrderId?.trim() &&
    (order.network === "polygon" || order.network === "mainnet")
  );
}

export async function cancelPolymarketOrder(
  core: AgentV2CoreClient,
  orderId: string,
  stepUpToken?: string,
): Promise<{ order: PolymarketOrderRecord }> {
  return core.request<{ order: PolymarketOrderRecord }>(
    "predictions/polymarket/orders/cancel",
    "POST",
    { orderId },
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export async function syncPolymarketOrders(
  core: AgentV2CoreClient,
  walletId: string,
  network: "polygon" | "amoy" = "polygon",
): Promise<{
  sync: PolymarketOrderSyncResult;
  orders: PolymarketOrderRecord[];
}> {
  return core.request<{
    sync: PolymarketOrderSyncResult;
    orders: PolymarketOrderRecord[];
  }>("predictions/polymarket/orders/sync", "POST", { walletId, network });
}

export type PolymarketPosition = {
  walletId?: string;
  proxyWallet?: string;
  tokenId: string;
  conditionId: string;
  title: string;
  slug?: string;
  eventSlug?: string;
  outcome: string;
  outcomeIndex: number;
  currentSize: number;
  avgPrice: number;
  currentPrice: number;
  entryCostUsd: number;
  entryFeesUsd: number;
  currentValueUsd: number;
  unrealizedPnlUsd: number;
  realizedPnlUsd: number;
  totalPnlUsd: number;
  percentPnl: number;
  status: string;
  redeemable: boolean;
  mergeable?: boolean;
  negRisk: boolean;
  endDate?: string;
  firstEntryAt?: number;
  lastEventAt?: number;
  url?: string;
};

export type PolymarketPositionsSummary = {
  walletId?: string;
  address?: string;
  funderAddress?: string;
  totalValueUsd: number;
  totalCostUsd: number;
  unrealizedPnlUsd: number;
  realizedPnlUsd: number;
  redeemableCount: number;
  redeemableValueUsd: number;
  positions: PolymarketPosition[];
  fixture?: boolean;
  checkedAt: number;
};

export type PolymarketSearchMarket = {
  id: string;
  conditionId?: string;
  venue: string;
  slug?: string;
  question: string;
  category?: string;
  yesProb: number;
  noProb: number;
  volumeUsd: number;
  liquidityUsd: number;
  negRisk: boolean;
  endDateIso?: string;
  url?: string;
  fixture?: boolean;
};

export type PolymarketWalletConfig = {
  walletId: string;
  signatureType: 0 | 1 | 2;
  funderAddress?: string;
  updatedAt?: number;
};

export type PolymarketRedeemRequest = {
  walletId: string;
  network?: "polygon" | "amoy";
  conditionId: string;
  negRisk?: boolean;
  yesAmountAtoms?: string;
  noAmountAtoms?: string;
  dryRun?: boolean;
};

export type PolymarketRedeemResult = {
  walletId: string;
  address: string;
  network: string;
  chainId: number;
  contract: string;
  conditionId: string;
  negRisk: boolean;
  txHash?: string;
  state: string;
  error?: string;
};

export async function fetchPolymarketPositions(
  core: AgentV2CoreClient,
  walletId?: string,
  force = false,
): Promise<{ summary: PolymarketPositionsSummary }> {
  const qs = new URLSearchParams();
  if (walletId) qs.set("walletId", walletId);
  if (force) qs.set("force", "1");
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return core.request<{ summary: PolymarketPositionsSummary }>(
    `predictions/polymarket/positions${suffix}`,
    "GET",
  );
}

export async function searchPolymarketMarkets(
  core: AgentV2CoreClient,
  q: string,
  limit = 20,
): Promise<{ markets: PolymarketSearchMarket[]; count: number }> {
  const qs = new URLSearchParams({ q, limit: String(limit) });
  return core.request<{ markets: PolymarketSearchMarket[]; count: number }>(
    `predictions/polymarket/search?${qs.toString()}`,
    "GET",
  );
}

export async function fetchPolymarketWalletConfig(
  core: AgentV2CoreClient,
  walletId: string,
): Promise<{ config: PolymarketWalletConfig }> {
  const qs = new URLSearchParams({ walletId });
  return core.request<{ config: PolymarketWalletConfig }>(
    `predictions/polymarket/wallet-config?${qs.toString()}`,
    "GET",
  );
}

export async function savePolymarketWalletConfig(
  core: AgentV2CoreClient,
  config: PolymarketWalletConfig,
): Promise<{ config: PolymarketWalletConfig }> {
  return core.request<{ config: PolymarketWalletConfig }>(
    "predictions/polymarket/wallet-config",
    "PUT",
    config,
  );
}

export async function redeemPolymarketPosition(
  core: AgentV2CoreClient,
  req: PolymarketRedeemRequest,
  stepUpToken?: string,
): Promise<{
  redeem: PolymarketRedeemResult;
  summary: PolymarketPositionsSummary;
}> {
  return core.request<{
    redeem: PolymarketRedeemResult;
    summary: PolymarketPositionsSummary;
  }>(
    "predictions/polymarket/redeem",
    "POST",
    {
      walletId: req.walletId,
      network: req.network ?? "polygon",
      conditionId: req.conditionId,
      negRisk: req.negRisk,
      yesAmountAtoms: req.yesAmountAtoms,
      noAmountAtoms: req.noAmountAtoms,
      dryRun: req.dryRun,
    },
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export async function syncPolymarketJournal(core: AgentV2CoreClient): Promise<{
  synced: number;
  skipped: number;
  feesUnavailable: boolean;
}> {
  return core.request<{
    synced: number;
    skipped: number;
    feesUnavailable: boolean;
  }>("predictions/polymarket/journal/sync", "POST", {});
}

export const maxPolymarketOrderUSD = 250_000;

// Whole hundredths of shares, four price decimals and six collateral decimals.
export function polymarketQuote(
  book:
    | Pick<
        PolymarketMarketBook,
        "version" | "fees" | "tickSize" | "minOrderSize"
      >
    | undefined,
  amount: string,
  price: number,
) {
  if (
    !book?.fees ||
    !["v1", "v2"].includes(book.version ?? "") ||
    !validApprovalLimit(amount) ||
    Number(amount) > maxPolymarketOrderUSD
  )
    return null;
  const px = Math.round(price * 10000),
    tick = Math.round(book.tickSize * 10000);
  if (
    px / 10000 !== price ||
    px <= 0 ||
    px >= 10000 ||
    tick < 1 ||
    tick / 10000 !== book.tickSize ||
    px % tick !== 0
  )
    return null;
  const lots = Math.floor(Math.round(Number(amount) * 1e6) / px);
  const shares = lots / 100;
  if (lots < 1 || shares < book.minOrderSize) return null;
  const feeAtoms =
    Math.round(
      shares * book.fees.r * (price * (1 - price)) ** book.fees.e * 1e5,
    ) * 10;
  const totalAtoms = lots * px + feeAtoms;
  if (
    !Number.isSafeInteger(totalAtoms) ||
    feeAtoms < 0 ||
    !validApprovalLimit(String(totalAtoms / 1e6))
  )
    return null;
  return { shares, fee: feeAtoms / 1e6, totalAtoms };
}
