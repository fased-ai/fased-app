import type { AgentV2CoreClient } from "./agents-v2";

export type CloudTier =
  "free" | "wensat_staker" | "pro" | "business" | "enterprise";

export type CloudPaymentRail =
  "none" | "stripe_card" | "usdc_solana" | "usdc_base" | "fcod" | "xfcod_stake";

export type CloudFeatureFlags = {
  zeroPlatformFees: boolean;
  halfPlatformFees: boolean;
  unlimitedTasks: boolean;
  cloudRunner: boolean;
  managedFastRpc: boolean;
  managedNewsStream: boolean;
  hostedMcpApi: boolean;
  hubPublishing: boolean;
};

export type CloudEntitlement = {
  tokenId: string;
  subject: string;
  tier: CloudTier | string;
  paymentRail: CloudPaymentRail | string;
  features: CloudFeatureFlags;
  maxActiveTasks: number;
  apiCallsPerMonth: number;
  cloudRunnerSlots: number;
  issuedAt: number;
  expiresAt: number;
  issuerPubKeyHex?: string;
  signatureHex?: string;
  verified: boolean;
};

export type CloudServiceConfig = {
  apiBaseUrl: string;
  rpcBaseUrl: string;
  cloudRunnerEnabled: boolean;
  managedRpcEnabled: boolean;
  managedNewsEnabled: boolean;
  hostedMcpEnabled: boolean;
  mevRelayMode: "standard" | "jito_turbo" | "helius_sender" | string;
  cloudRunnerRegion: "us-east" | "eu-central" | "ap-northeast" | string;
  updatedAt?: number;
};

export type CloudRunnerTaskSnapshot = {
  taskId: string;
  name: string;
  goalDomain: string;
  scheduleKind: string;
  intervalSec?: number;
  cronExpr?: string;
  execMode: string;
  approvalPolicy: string;
  venue?: string;
  symbol?: string;
  cluster?: string;
  policyHash: string;
  activeRevision: number;
  graphNodes: number;
  graphEdges: number;
  updatedAt: number;
};

export type CloudRunnerSyncReceipt = {
  syncedAt: number;
  region: string;
  endpoint: string;
  mode: "local_staged" | "remote_synced" | string;
  taskCount: number;
  zeroSecretsOnly: boolean;
  remoteStatus?: string;
  tasks: CloudRunnerTaskSnapshot[];
};

export type CloudAPIKey = {
  id: string;
  label: string;
  scopes: string[];
  tier?: string;
  monthlyLimit?: number;
  callsMonth?: number;
  monthUtc?: string;
  createdAt: number;
  expiresAt: number;
};

export type CloudStatusView = {
  entitlement: CloudEntitlement;
  feeTier: string;
  solanaFeeBps: number;
  hyperliquidFeeTenthsBps: number;
  wenMiningFeeBps: number;
  config: CloudServiceConfig;
  lastSync?: CloudRunnerSyncReceipt | null;
  apiKeys: CloudAPIKey[];
  verifierConfigured: boolean;
  releaseBuild: boolean;
  paymentRails: string[];
};

export type HubPackageKind =
  | "fasedscript"
  | "desk_blueprint"
  | "skill"
  | "watchlist_pack"
  | "task_flow"
  | "wen_curve"
  | string;

export type HubPackage = {
  id: string;
  name: string;
  kind: HubPackageKind;
  version: string;
  authorPubKeyHex: string;
  authorName?: string;
  description?: string;
  category?: string;
  priceMonthlyUsd?: number;
  priceMonthlyFcod?: number;
  platformFeePct?: number;
  verified4Gate?: boolean;
  payload: string;
  payloadSha256: string;
  signatureHex: string;
  verified: boolean;
  installed: boolean;
  deployedTarget?: string;
  deployedSummary?: string;
  createdAt: number;
};

export type HubListView = {
  wenHeld: boolean;
  satStatus: string;
  packages: HubPackage[];
  fixtureMode: boolean;
};

export function cloudTierLabel(tier: string): string {
  switch ((tier || "").toLowerCase().trim()) {
    case "wensat_staker":
      return "WENSAT Staker";
    case "pro":
      return "Pro";
    case "business":
      return "Business";
    case "enterprise":
      return "Enterprise";
    default:
      return "Free Self-Hosted";
  }
}

export function formatFeeRateBps(bps: number): string {
  if (!bps || bps <= 0) return "0%";
  return `${(bps / 100).toFixed(2)}%`;
}

export function formatHyperliquidTenthsBps(tenthsBps: number): string {
  if (!tenthsBps || tenthsBps <= 0) return "0%";
  return `${(tenthsBps / 1000).toFixed(3).replace(/0$/, "")}%`;
}

export function hubKindLabel(kind: HubPackageKind): string {
  switch ((kind || "").toLowerCase().trim()) {
    case "task_flow":
      return "Visual Flow";
    case "wen_curve":
      return "WEN Curve";
    case "fasedscript":
      return "FasedScript";
    case "watchlist_pack":
      return "Watchlist";
    case "desk_blueprint":
      return "Blueprint";
    case "skill":
      return "Skill";
    default:
      return kind;
  }
}

export function formatHubPrice(
  pkg: Pick<HubPackage, "priceMonthlyUsd" | "priceMonthlyFcod">,
): string {
  const usd = pkg.priceMonthlyUsd ?? 0;
  const fcod = pkg.priceMonthlyFcod ?? 0;
  if (usd <= 0 && fcod <= 0) return "Free";
  const parts: string[] = [];
  if (usd > 0) parts.push(`$${usd.toFixed(0)}/mo`);
  if (fcod > 0) parts.push(`${fcod.toFixed(0)} FCOD`);
  return parts.join(" · ");
}

export async function getCloudStatus(
  core: AgentV2CoreClient,
): Promise<CloudStatusView> {
  return core.request<CloudStatusView>("cloud/status", "GET");
}

export async function updateCloudConfig(
  core: AgentV2CoreClient,
  config: CloudServiceConfig,
): Promise<{ config: CloudServiceConfig }> {
  return core.request<{ config: CloudServiceConfig }>(
    "cloud/config",
    "PUT",
    config,
  );
}

export async function activateCloudEntitlement(
  core: AgentV2CoreClient,
  claims: Record<string, unknown>,
): Promise<{ entitlement: CloudEntitlement; status: CloudStatusView }> {
  return core.request<{
    entitlement: CloudEntitlement;
    status: CloudStatusView;
  }>("cloud/entitlement", "POST", claims);
}

export async function clearCloudEntitlement(
  core: AgentV2CoreClient,
): Promise<CloudStatusView> {
  return core.request<CloudStatusView>("cloud/entitlement", "DELETE");
}

export async function syncCloudRunner(
  core: AgentV2CoreClient,
  req: { taskIds?: string[]; pushRemote?: boolean } = {},
): Promise<{ receipt: CloudRunnerSyncReceipt }> {
  return core.request<{ receipt: CloudRunnerSyncReceipt }>(
    "cloud/runner/sync",
    "POST",
    req,
  );
}

export async function createCloudApiKey(
  core: AgentV2CoreClient,
  req: {
    label: string;
    scopes: string[];
    monthlyLimit?: number;
  },
): Promise<{ token: string; apiKey: CloudAPIKey }> {
  return core.request<{ token: string; apiKey: CloudAPIKey }>(
    "cloud/api-keys",
    "POST",
    req,
  );
}

export async function revokeCloudApiKey(
  core: AgentV2CoreClient,
  id: string,
): Promise<{ revoked: boolean; id: string }> {
  return core.request<{ revoked: boolean; id: string }>(
    `cloud/api-keys/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export async function listHubPackages(
  core: AgentV2CoreClient,
): Promise<HubListView> {
  return core.request<HubListView>("hub/packages", "GET");
}

export async function installHubPackage(
  core: AgentV2CoreClient,
  id: string,
  pin?: {
    version?: string;
    payloadSha256?: string;
    overwriteConfirm?: boolean;
    installAsCopy?: boolean;
  },
): Promise<HubPackage> {
  return core.request<HubPackage>("hub/install", "POST", {
    id,
    ...(pin?.version?.trim() ? { version: pin.version.trim() } : {}),
    ...(pin?.payloadSha256?.trim()
      ? { payloadSha256: pin.payloadSha256.trim() }
      : {}),
    ...(pin?.overwriteConfirm ? { overwriteConfirm: true } : {}),
    ...(pin?.installAsCopy ? { installAsCopy: true } : {}),
  });
}

export type RunnerAlertTarget = {
  targetId: string;
  subjectKey?: string;
  channel: "webhook" | "telegram" | string;
  webhookUrl?: string;
  telegramChatId?: string;
  minNewsUrgency: number;
  enabled: boolean;
  createdAt?: number;
  updatedAt?: number;
};

export type RunnerAlertDelivery = {
  deliveryId: string;
  targetId: string;
  kind: string;
  taskId?: string;
  statusCode: number;
  delivered: boolean;
  summary: string;
  createdAt: number;
};

export type RunnerAlertsView = {
  subjectKey: string;
  issuerPubKeyHex?: string;
  telegramReady: boolean;
  mode?: string;
  targets: RunnerAlertTarget[];
  deliveries: RunnerAlertDelivery[];
};

export type RunnerTickRecord = {
  tickAt: number;
  region: string;
  dueTasks: number;
  dispatchedTasks: number;
  newsRefreshed: number;
  durationMs: number;
  summary: string;
};

export type RunnerRemoteStatus = {
  status: string;
  totalSyncedTasks: number;
  activeWorkspaces: number;
  regions: string[];
  recentTicks: RunnerTickRecord[];
};

export type HubSyncResult = {
  endpoint: string;
  mode: string;
  total: number;
  synced: number;
  skipped: number;
  rejected: number;
  packages: HubPackage[];
};

export async function getRunnerAlerts(
  core: AgentV2CoreClient,
): Promise<RunnerAlertsView> {
  return core.request<RunnerAlertsView>("cloud/runner/alerts", "GET");
}

export async function saveRunnerAlert(
  core: AgentV2CoreClient,
  req: {
    targetId?: string;
    channel: "webhook" | "telegram";
    webhookUrl?: string;
    telegramChatId?: string;
    minNewsUrgency?: number;
    enabled?: boolean;
    delete?: boolean;
  },
): Promise<Record<string, unknown>> {
  return core.request<Record<string, unknown>>(
    "cloud/runner/alerts",
    "POST",
    req,
  );
}

export async function testRunnerAlert(
  core: AgentV2CoreClient,
  targetId = "",
): Promise<{
  delivered: boolean;
  statusCode: number;
  deliveryId: string;
  summary: string;
}> {
  return core.request("cloud/runner/alerts/test", "POST", { targetId });
}

export async function getRunnerStatus(
  core: AgentV2CoreClient,
): Promise<RunnerRemoteStatus> {
  return core.request<RunnerRemoteStatus>("cloud/runner/status", "GET");
}

export type CloudRemoteHealth = {
  service: string;
  status: string;
  env: string;
  issuer: string;
  rpcEndpoint: string;
  issuerPubKeyHex: string;
  issuerSigningReady: boolean;
  stripeReady: boolean;
  cryptoTreasuryReady: boolean;
  edgeColo: string;
  regions: string[];
};

export type CloudPricingTier = {
  tier: string;
  name: string;
  monthlyUsd: number;
  monthlyFcodUsdEquivalent: number;
  solanaSwapFeeBps: number;
  hyperliquidFeeTenthsBps: number;
  wenMiningFeeBps: number;
  apiCallsPerMonth: number;
  cloudRunnerSlots: number;
};

export type CloudPricingCatalog = {
  issuer: string;
  currency: string;
  fcodDiscountPct: number;
  stripeLiveConfigured: boolean;
  cryptoTreasuryConfigured: boolean;
  paymentRails: string[];
  tiers: CloudPricingTier[];
};

export type CloudRemoteStatus = {
  reachable: boolean;
  endpoint: string;
  health?: CloudRemoteHealth;
  pricing?: CloudPricingCatalog;
  runner?: RunnerRemoteStatus;
  error?: string;
};

export async function getCloudRemoteStatus(
  core: AgentV2CoreClient,
): Promise<CloudRemoteStatus> {
  return core.request<CloudRemoteStatus>("cloud/remote-status", "GET");
}

export async function claimCloudWalletTier(
  core: AgentV2CoreClient,
  req: { walletId: string; tier: "wensat_staker" | "pro" },
): Promise<{
  claim: { verified: boolean; message?: string; tier?: string };
  status: CloudStatusView;
}> {
  return core.request("cloud/claim/wallet", "POST", req);
}

export async function startCloudStripeCheckout(
  core: AgentV2CoreClient,
  req: { tier: "pro" | "business"; subject?: string },
): Promise<{ checkoutUrl?: string; checkoutSessionId?: string }> {
  return core.request("cloud/checkout/stripe", "POST", req);
}

export async function claimCloudCryptoPayment(
  core: AgentV2CoreClient,
  req: {
    rail: "usdc_solana" | "fcod" | "usdc_base";
    tier: "pro" | "business";
    txSignature: string;
    walletAddress?: string;
  },
): Promise<{
  claim: { verified: boolean; message?: string };
  status: CloudStatusView;
}> {
  return core.request("cloud/claim/crypto", "POST", req);
}

export async function syncLiveHub(
  core: AgentV2CoreClient,
): Promise<HubSyncResult> {
  return core.request<HubSyncResult>("hub/sync", "POST", {});
}

export async function exportTaskToHub(
  core: AgentV2CoreClient,
  req: {
    taskId: string;
    authorName?: string;
    description?: string;
    priceMonthlyUsd?: number;
    priceMonthlyFcod?: number;
    publishRemote?: boolean;
  },
): Promise<HubPackage> {
  return core.request<HubPackage>("hub/export-task", "POST", req);
}
