import { stepUpHeaders, type CoreRequestOnly } from "./auth-passkeys";

export type EVMWalletRole = "trading" | "vault" | "watch";
export type EVMApprovalMode = "manual_review" | "semi_auto" | "bounded_auto";

export interface EVMPolicy {
  approvalMode: EVMApprovalMode;
  maxPerTxWei: string;
  maxDailyWei: string;
  minReserveWei: string;
  allowAgents: boolean;
  allowedRecipients?: string[];
  frozen: boolean;
  archived?: boolean;
  sweepDestination?: string;
  sweepTriggerWei?: string;
  sweepKeepReserveWei?: string;
}

export interface EVMRPCStatus {
  configured: boolean;
  usingDefaultRpc: boolean;
  host: string;
  chainId: number;
  networkName: string;
  latencyMs?: number;
  lastCheckedAt?: number;
  lastError?: string;
}

export interface EVMWallet {
  id: string;
  handle: string;
  name: string;
  custody: "native_signer" | "watch_only";
  role: EVMWalletRole;
  address: string;
  policy: EVMPolicy;
  rpc: EVMRPCStatus;
  dayUtc?: string;
  dailySpentWei?: string;
  dailyTxCount?: number;
  createdAt: number;
  updatedAt: number;
}

export interface EVMTokenBalance {
  contract: string;
  symbol: string;
  decimals: number;
  raw: string;
  ui: string;
}

export interface EVMBalanceResult {
  walletId: string;
  address: string;
  chainId: number;
  networkName: string;
  balanceWei: string;
  balanceEth: string;
  tokens: EVMTokenBalance[];
  latencyMs: number;
  fetchedAt: number;
}

export interface EVMLedgerEntry {
  id: string;
  walletId: string;
  chainId: number;
  txHash: string;
  toAddress: string;
  assetSymbol: string;
  amountRaw: string;
  kind: string;
  state: string;
  errorMsg?: string;
  createdAt: number;
}

export interface EVMRawKeyExport {
  walletId: string;
  address: string;
  privateKeyHex: string;
}

export async function listEVMWallets(core: CoreRequestOnly): Promise<{
  wallets: EVMWallet[];
  defaultRpc?: EVMRPCStatus;
  rawKeyExportAllowed?: boolean;
}> {
  return core.request("evm/wallets");
}

export async function getDefaultEVMRPC(
  core: CoreRequestOnly,
): Promise<{ defaultRpc: EVMRPCStatus }> {
  return core.request("evm/rpc/default");
}

export async function setDefaultEVMRPC(
  core: CoreRequestOnly,
  primaryUrl: string,
  fallbackUrl: string,
  stepUpToken?: string,
): Promise<{ defaultRpc: EVMRPCStatus }> {
  return core.request(
    "evm/rpc/default",
    "PUT",
    { primaryUrl, fallbackUrl },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function createEVMWallet(
  core: CoreRequestOnly,
  req: {
    mode?: "create" | "watch" | "restore";
    name?: string;
    role?: EVMWalletRole;
    address?: string;
    primaryRpcUrl?: string;
    allowAgents?: boolean;
    archive?: unknown;
    passphrase?: string;
  },
  stepUpToken?: string,
): Promise<{ wallet: EVMWallet }> {
  return core.request(
    "evm/wallets",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function fetchEVMBalance(
  core: CoreRequestOnly,
  walletId: string,
  tokens: string[] = [],
): Promise<EVMBalanceResult> {
  const q =
    tokens.length > 0 ? `?tokens=${encodeURIComponent(tokens.join(","))}` : "";
  return core.request(
    `evm/wallets/${encodeURIComponent(walletId)}/balance${q}`,
  );
}

export async function updateEVMPolicy(
  core: CoreRequestOnly,
  walletId: string,
  policy: EVMPolicy,
  confirmLoosen: boolean,
  stepUpToken?: string,
): Promise<{ wallet: EVMWallet }> {
  return core.request(
    `evm/wallets/${encodeURIComponent(walletId)}/policy`,
    "PUT",
    { policy, confirmLoosen },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function renameEVMWallet(
  core: CoreRequestOnly,
  walletId: string,
  name: string,
): Promise<{ wallet: EVMWallet }> {
  return core.request(`evm/wallets/${encodeURIComponent(walletId)}`, "PATCH", {
    name,
  });
}

export async function setEVMFreeze(
  core: CoreRequestOnly,
  walletId: string,
  frozen: boolean,
  stepUpToken?: string,
): Promise<{ wallet: EVMWallet }> {
  return core.request(
    `evm/wallets/${encodeURIComponent(walletId)}/freeze`,
    "POST",
    { frozen },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function setEVMWalletRPC(
  core: CoreRequestOnly,
  walletId: string,
  primaryRpcUrl: string,
  fallbackRpcUrl: string,
  stepUpToken?: string,
): Promise<{ wallet: EVMWallet }> {
  return core.request(
    `evm/wallets/${encodeURIComponent(walletId)}/rpc`,
    "PUT",
    { primaryRpcUrl, fallbackRpcUrl },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function sendEVMTransfer(
  core: CoreRequestOnly,
  walletId: string,
  req: {
    chainId?: number;
    to: string;
    amountEth?: string;
    tokenContract?: string;
    tokenSymbol?: string;
    decimals?: number;
    dryRun?: boolean;
  },
  stepUpToken?: string,
): Promise<{ entry: EVMLedgerEntry }> {
  return core.request(
    `evm/wallets/${encodeURIComponent(walletId)}/send`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function listEVMLedger(
  core: CoreRequestOnly,
  walletId: string,
): Promise<{ entries: EVMLedgerEntry[] }> {
  return core.request(`evm/wallets/${encodeURIComponent(walletId)}/ledger`);
}

export async function backupEVMWallet(
  core: CoreRequestOnly,
  walletId: string,
  passphrase: string,
  stepUpToken?: string,
): Promise<{ archive: unknown; fingerprint: string; filename: string }> {
  return core.request(
    `evm/wallets/${encodeURIComponent(walletId)}/backup`,
    "POST",
    { passphrase },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function exportEVMRawKey(
  core: CoreRequestOnly,
  walletId: string,
  acknowledgeRisk: boolean,
  stepUpToken?: string,
): Promise<EVMRawKeyExport> {
  return core.request(
    `evm/wallets/${encodeURIComponent(walletId)}/export-key`,
    "POST",
    { acknowledgeRisk },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function deleteEVMWallet(
  core: CoreRequestOnly,
  walletId: string,
  stepUpToken?: string,
): Promise<{ deleted: boolean; id: string }> {
  return core.request(
    `evm/wallets/${encodeURIComponent(walletId)}`,
    "DELETE",
    undefined,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export function formatEthFromWei(weiStr?: string): string {
  const clean = (weiStr || "0").trim();
  if (!/^\d+$/.test(clean) || clean === "0") return "0";
  const padded = clean.padStart(19, "0");
  const whole = padded.slice(0, padded.length - 18).replace(/^0+/, "") || "0";
  const frac = padded.slice(padded.length - 18).replace(/0+$/, "");
  return frac ? `${whole}.${frac}` : whole;
}

export function ethToWeiString(ethRaw: string): string {
  const clean = ethRaw.trim();
  if (!clean) return "0";
  if (!/^\d+(\.\d+)?$/.test(clean)) return "0";
  const [whole, frac = ""] = clean.split(".");
  const normFrac = frac.slice(0, 18).padEnd(18, "0");
  const combined = `${whole}${normFrac}`.replace(/^0+/, "") || "0";
  return combined;
}

export type EVMNearIntentsChain =
  "ethereum" | "arbitrum" | "base" | "optimism" | "polygon";

export type EVMBridgeDestChain =
  | "solana"
  | "arbitrum"
  | "base"
  | "ethereum"
  | "optimism"
  | "polygon"
  | "hypercore"
  | "zcash"
  | "bitcoin";

export interface EVMBridgeQuoteResponse {
  provider: string;
  sourceChain: string;
  sourceChainId: number;
  sourceAsset: string;
  tokenContract?: string;
  tokenDecimals: number;
  amountHuman: string;
  destinationChain: string;
  destinationAsset: string;
  destinationAddress: string;
  depositAddress?: string;
  depositReady: boolean;
  receiveAmount: string;
  receiveSymbol: string;
  bridgeFeeUsd: number;
  gasFeeUsd: number;
  platformFeeBps: number;
  platformFeePct: string;
  etaSeconds: number;
  routeSummary: string;
  privacyDisclosure?: string;
  estimated?: boolean;
  fixture?: boolean;
  warning?: string;
}

export interface EVMPrivateSendQuoteResponse {
  provider: string;
  layer: string;
  chain: string;
  chainId: number;
  asset: string;
  tokenContract?: string;
  tokenDecimals: number;
  amountHuman: string;
  recipientAddress: string;
  depositAddress?: string;
  depositReady: boolean;
  receiveAmount: string;
  providerFeeUsd: number;
  networkFeeUsd: number;
  platformFeeBps: number;
  platformFeePct: string;
  etaSeconds: number;
  routeSummary: string;
  privacyDisclosure: string;
  estimated?: boolean;
  fixture?: boolean;
  warning?: string;
}

export async function quoteEVMBridge(
  core: CoreRequestOnly,
  req: {
    sourceWalletId: string;
    sourceChain?: EVMNearIntentsChain;
    sourceChainId?: number;
    sourceAsset: "ETH" | "USDC";
    amountHuman: string;
    destinationChain: EVMBridgeDestChain;
    destinationAsset?: "SOL" | "USDC" | "ETH" | "ZEC" | "BTC";
    destinationAddress: string;
  },
): Promise<EVMBridgeQuoteResponse> {
  return core.request("evm/bridge/quote", "POST", req);
}

export async function sendEVMBridge(
  core: CoreRequestOnly,
  req: {
    sourceWalletId: string;
    sourceChain?: EVMNearIntentsChain;
    sourceChainId?: number;
    sourceAsset: "ETH" | "USDC";
    amountHuman: string;
    destinationChain: EVMBridgeDestChain;
    destinationAsset?: string;
    destinationAddress: string;
    depositAddress: string;
    dryRun?: boolean;
  },
  stepUpToken?: string,
): Promise<{ entry: EVMLedgerEntry }> {
  return core.request(
    "evm/bridge/send",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function quoteEVMPrivateSend(
  core: CoreRequestOnly,
  req: {
    sourceWalletId: string;
    chain?: EVMNearIntentsChain;
    chainId?: number;
    asset: "ETH" | "USDC";
    amountHuman: string;
    recipientAddress: string;
  },
): Promise<EVMPrivateSendQuoteResponse> {
  return core.request("evm/private-send/quote", "POST", req);
}

export async function sendEVMPrivateSend(
  core: CoreRequestOnly,
  req: {
    sourceWalletId: string;
    chain?: EVMNearIntentsChain;
    chainId?: number;
    asset: "ETH" | "USDC";
    amountHuman: string;
    recipientAddress: string;
    depositAddress: string;
    dryRun?: boolean;
  },
  stepUpToken?: string,
): Promise<{ entry: EVMLedgerEntry }> {
  return core.request(
    "evm/private-send/send",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}
