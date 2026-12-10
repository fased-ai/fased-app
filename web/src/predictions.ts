import type { AgentV2CoreClient } from "./agents-v2";

export type PolymarketMarketBook = {
  marketId: string;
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
  cloudSigningUrl?: string;
  attributionMode: "cloud_hmac" | "public_code" | "none" | string;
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
  limitPrice: number;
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
