import {
  stepUpHeaders,
  type CoreRequestOnly,
  type OwnerPasskey,
  type PasskeyAssertOptions,
  type PasskeyRegisterOptions,
  deleteOwnerPasskey,
  isWebAuthnAvailable,
  listOwnerPasskeys,
  registerOwnerPasskey,
  requestPasskeyStepUpToken,
  requestStepUpToken,
} from "./auth-passkeys";

export {
  deleteOwnerPasskey,
  isWebAuthnAvailable,
  listOwnerPasskeys,
  registerOwnerPasskey,
  requestPasskeyStepUpToken,
  requestStepUpToken,
};
export type {
  CoreRequestOnly,
  OwnerPasskey,
  PasskeyAssertOptions,
  PasskeyRegisterOptions,
};

export const BASE58_MINT_RE = /^[1-9A-HJ-NP-Za-km-z]{32,44}$/;

export type CustodyMode = "native_signer" | "hardware_standard" | "watch_only";
export type WalletRole = "vault" | "trading" | "agent" | "mining" | "watch";
export type ApprovalMode = "manual_review" | "semi_auto" | "bounded_auto";

export interface AssetCap {
  asset: string;
  mint?: string;
  symbol?: string;
  decimals: number;
  maxPerTxRaw: string;
  maxDailyRaw: string;
}

export interface SkillGrant {
  skillId: string;
  actions: string[];
  allowedMints?: string[];
  maxPerTxUsd?: number;
  maxSlippageBps?: number;
  scheduledAllowed: boolean;
}

export interface WalletMiningPolicy {
  cluster: string;
  programId?: string;
  ledgerId?: string;
  expectedElfSha256?: string;
  maxSolPerRoundLamports: string;
  maxDailySolLamports: string;
  allowedStrategies: string[];
  autoClaim: boolean;
  autoStakeWensat?: boolean;
  allowPasswordlessSessions?: boolean;
  allowFallbackCrank?: boolean;
  allowMainnet?: boolean;
}

export interface SweepPolicy {
  enabled: boolean;
  destination?: string;
  triggerAboveLamports?: string;
  keepReserveLamports?: string;
  sweepPercent?: number;
  sweepTokens?: boolean;
  sweepTokenMints?: string[];
}

export interface RawKeyExport {
  walletId: string;
  publicKey: string;
  base58PrivateKey: string;
  solanaCliJson: number[];
}

export interface SweepTokenItem {
  mint: string;
  tokenProgram?: string;
  symbol?: string;
  decimals: number;
  amountRaw: string;
  amountHuman: string;
}

export interface SweepPlan {
  walletId: string;
  enabled: boolean;
  eligible: boolean;
  reason?: string;
  destination?: string;
  destinationLabel?: string;
  currentLamports: string;
  reserveLamports: string;
  sweepLamports: string;
  sweepSol: string;
  tokenSweeps?: SweepTokenItem[];
}

export interface WalletPolicy {
  version: number;
  policyHash: string;
  role: WalletRole;
  frozen: boolean;
  draining?: boolean;
  archived?: boolean;
  freezeReason?: string;
  approvalMode: ApprovalMode;
  autoApproveMaxUsd?: number;
  autoConfirmManual?: boolean;
  operations: string[];
  programs: string[];
  destinations: string[];
  solCap: AssetCap;
  tokenCaps: AssetCap[];
  minReserveLamports?: string;
  minPerTxLamports?: string;
  maxDailyUsd?: number;
  maxWeeklyUsd?: number;
  maxTxPerHour?: number;
  maxTxPerDay?: number;
  maxSlippageBps: number;
  dailyLossCapUsd?: number;
  blockFreezeAuthority?: boolean;
  minOrganicScore?: number;
  allowAnySwapToken?: boolean;
  allowBridgeDeposits?: boolean;
  allowOwnerAnyDestination?: boolean;
  allowOwnerCapOverride?: boolean;
  expiresAt?: number;
  mining?: WalletMiningPolicy;
  sweep?: SweepPolicy;
}

export interface WalletConnections {
  agentIds: string[];
  defaultAgentWallet: boolean;
  allowTradeManual: boolean;
  allowTradeBots: boolean;
  allowedVenues: string[];
  skillGrants: SkillGrant[];
  sweepToWalletId?: string;
}

export interface WalletRPCStatus {
  configured: boolean;
  usingDefaultRpc?: boolean;
  host?: string;
  cluster?: string;
  genesisHash?: string;
  witnessHost?: string;
  witnessStatus?: string;
  fallbackHost?: string;
  latencyMs?: number;
  version: number;
}

export interface SolanaWallet {
  id: string;
  handle: string;
  name: string;
  custody: CustodyMode;
  role: WalletRole;
  capabilities?: string[];
  publicKey: string;
  hdRootId?: string;
  derivationPath?: string;
  policy: WalletPolicy;
  policyAcknowledged: boolean;
  connections: WalletConnections;
  rpc: WalletRPCStatus;
  dailySpentLamports: string;
  dailyReservedLamports: string;
  dayUtc?: string;
  createdAt: number;
  updatedAt: number;
}

export type WalletPublic = SolanaWallet;

export interface WalletTokenBalance {
  mint: string;
  tokenProgram?: "spl" | "token-2022" | string;
  amountRaw: string;
  decimals: number;
  amountHuman: string;
  symbol?: string;
  name?: string;
  logoUri?: string;
  priceUsd?: number;
  valueUsd?: number;
  change24hPct?: number | null;
  verified?: boolean | null;
  organicScore?: number | null;
  mintAuthorityDisabled?: boolean | null;
  freezeAuthorityDisabled?: boolean | null;
}

export interface WalletBalanceResult {
  walletId: string;
  publicKey: string;
  cluster: string;
  rpcHost: string;
  lamports: string;
  sol: string;
  solPriceUsd?: number;
  solValueUsd?: number;
  solChange24hPct?: number | null;
  totalUsd?: number;
  dasUsed?: boolean;
  tokens?: WalletTokenBalance[];
  latencyMs: number;
}

export interface SolanaTokenMeta {
  mint: string;
  symbol: string;
  name: string;
  decimals: number;
  tokenProgram: "native" | "spl" | "token-2022" | string;
  logoUri: string;
  priceUsd?: number;
  change24hPct?: number | null;
  liquidityUsd?: number;
  marketCapUsd?: number;
  volume24hUsd?: number;
  netVolume24hUsd?: number;
  createdAtSec?: number;
  verified?: boolean | null;
  organicScore?: number | null;
  organicLabel?: string;
  isSus?: boolean;
  mintAuthorityDisabled?: boolean | null;
  freezeAuthorityDisabled?: boolean | null;
  tags?: string[];
  source?: string;
}

export interface SolanaTokenPrice {
  mint: string;
  usdPrice: number;
  change24hPct?: number | null;
  liquidityUsd?: number;
  updatedAt: number;
}

export interface OnchainTokenDelta {
  mint: string;
  decimals: number;
  deltaHuman: string;
  symbol?: string;
  logoUri?: string;
}

export interface OnchainTxRecord {
  signature: string;
  slot: number;
  blockTime: number;
  status: "confirmed" | "failed" | string;
  error?: string;
  feeLamports: string;
  direction: "in" | "out" | "swap" | "self" | "contract" | string;
  solDeltaLamports: string;
  tokenDeltas?: OnchainTokenDelta[];
  counterparty?: string;
  cluster?: string;
}

export interface SimBalanceDelta {
  direction: "out" | "in" | "fee" | string;
  symbol: string;
  mint?: string;
  amountHuman: string;
  usd?: number;
}

export interface SimPreview {
  summary: string;
  feeLamports: string;
  feeSol: string;
  computeUnits?: number;
  programs?: string[];
  deltas?: SimBalanceDelta[];
  warnings?: string[];
}

export interface WalletReview {
  id: string;
  walletId: string;
  role: WalletRole;
  custody: CustodyMode;
  operation: string;
  programs: string[];
  destination: string;
  mint?: string;
  symbol: string;
  amountRaw: string;
  amountHuman: string;
  estimatedFeeLamports: string;
  policyVersion: number;
  policyHash: string;
  txDigest: string;
  unsignedTxBase64: string;
  unsignedMsgBase64: string;
  simulationOk: boolean;
  simulationError?: string;
  simPreview?: SimPreview;
  expiresAt: number;
  status: string;
  createdAt: number;
}

export interface LedgerEntry {
  id: string;
  reviewId: string;
  walletId: string;
  operation: string;
  destination: string;
  asset: string;
  amountRaw: string;
  state: "reserved" | "broadcast" | "confirmed" | "failed" | "unknown";
  txSignature?: string;
  policyHash: string;
  error?: string;
  createdAt: number;
  updatedAt: number;
}

export interface AuditEntry {
  id: string;
  walletId: string;
  action: string;
  actor: string;
  summary: string;
  policyHash?: string;
  timestamp: number;
}

export interface WalletSecurityPosture {
  processIsolated: boolean;
  kekProtection: string;
  ownerAuthEnforced?: boolean;
  passkeyCount?: number;
  passkeyEnabled?: boolean;
  socketPath?: string;
  allowedPeerUid?: number;
}

export interface VaultLockStatus {
  locked: boolean;
  idleLockMinutes: number;
  lastActivityAt?: number;
  lockedAt?: number;
  lockedReason?: string;
}

export function isVaultLockedError(err: unknown): boolean {
  if (!err || typeof err !== "object") return false;
  const rec = err as { status?: unknown; code?: unknown; message?: unknown };
  if (rec.status === 423 || rec.code === "vault_locked") {
    return true;
  }
  return (
    typeof rec.message === "string" &&
    rec.message.toLowerCase().includes("vault_locked")
  );
}

export async function fetchVaultLockStatus(
  core: CoreRequestOnly,
): Promise<VaultLockStatus> {
  const res = await core.request<{ vaultLock: VaultLockStatus }>(
    "wallets/vault/lock",
    "GET",
  );
  return res.vaultLock;
}

export async function lockSignerVault(
  core: CoreRequestOnly,
  reason = "manual",
): Promise<VaultLockStatus> {
  const res = await core.request<{ vaultLock: VaultLockStatus }>(
    "wallets/vault/lock",
    "POST",
    { reason },
  );
  return res.vaultLock;
}

export async function unlockSignerVault(
  core: CoreRequestOnly,
  password: string,
  stepUpToken?: string,
): Promise<VaultLockStatus> {
  const res = await core.request<{ vaultLock: VaultLockStatus }>(
    "wallets/vault/unlock",
    "POST",
    { password },
    undefined,
    stepUpHeaders(stepUpToken),
  );
  return res.vaultLock;
}

export async function setVaultIdleLock(
  core: CoreRequestOnly,
  idleLockMinutes: number,
  stepUpToken?: string,
): Promise<VaultLockStatus> {
  const res = await core.request<{ vaultLock: VaultLockStatus }>(
    "wallets/vault/idle-lock",
    "PUT",
    { idleLockMinutes },
    undefined,
    stepUpHeaders(stepUpToken),
  );
  return res.vaultLock;
}

export interface WalletsListResponse {
  wallets: SolanaWallet[];
  count: number;
  defaultRpc?: WalletRPCStatus;
  socketReady?: boolean;
  signerPresent?: boolean;
  miningSignerCompatible?: boolean;
  security?: WalletSecurityPosture;
  auditChainCount?: number;
  auditChainVerified?: boolean;
  ownerPasswordSet?: boolean;
  rawKeyExportAllowed?: boolean;
}

export async function setLocalOwnerPassword(
  core: CoreRequestOnly,
  password: string,
): Promise<{ ok: boolean; hasPassword: boolean }> {
  return core.request("auth/password", "POST", { password });
}

export interface JupiterSwapQuoteRequest {
  walletId?: string;
  inputMint: string;
  outputMint: string;
  amountHuman?: string;
  amountRaw?: string;
  inputDecimals?: number;
  outputDecimals?: number;
  slippageBps?: number;
  dynamicSlippage?: boolean;
  feeTier?: string;
  mevProtectMode?: "standard" | "jito_turbo" | "helius_sender";
  mevTipLamports?: number;
  maxPriorityFeeLamports?: string;
  prepareReview?: boolean;
  fastSwap?: boolean;
}

export interface JupiterSwapQuoteResponse {
  walletId: string;
  walletHandle: string;
  cluster: string;
  swapEngine?: string;
  inputMint: string;
  outputMint: string;
  inputSymbol: string;
  outputSymbol: string;
  inputName?: string;
  outputName?: string;
  inputLogoUri?: string;
  outputLogoUri?: string;
  inputTokenProgram?: string;
  outputTokenProgram?: string;
  inputDecimals: number;
  outputDecimals: number;
  inputPriceUsd?: number;
  outputPriceUsd?: number;
  inputValueUsd?: number;
  outputValueUsd?: number;
  outputVerified?: boolean | null;
  outputFreezeAuthority?: boolean;
  outputOrganicScore?: number | null;
  outputIsSus?: boolean;
  amountRaw: string;
  amountHuman: string;
  outAmountRaw: string;
  outAmountHuman: string;
  minOutAmountRaw: string;
  minOutAmountHuman: string;
  priceImpactPct: string;
  slippageBps: number;
  platformFeeBps?: number;
  platformFeeHuman?: string;
  platformFeeSymbol?: string;
  platformFeeUsd?: number;
  feeTier?: string;
  mevProtectMode?: string;
  routeHops: string[];
  review?: WalletReview;
}

export const SOLANA_COMMON_TOKENS: readonly {
  symbol: string;
  mint: string;
  decimals: number;
}[] = [
  {
    symbol: "SOL",
    mint: "So11111111111111111111111111111111111111112",
    decimals: 9,
  },
  {
    symbol: "USDC",
    mint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
    decimals: 6,
  },
  {
    symbol: "USDT",
    mint: "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB",
    decimals: 6,
  },
  {
    symbol: "JUP",
    mint: "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN",
    decimals: 6,
  },
  {
    symbol: "WBTC",
    mint: "3NZ9JMVBmGAqocybic2c7LQCJScmgsAZ6vQqTDzcqmJh",
    decimals: 8,
  },
  {
    symbol: "WETH",
    mint: "7vfCXTUXx5WJV5JADk17DUJ4ksgau7utNKj4b963voxs",
    decimals: 8,
  },
  {
    symbol: "BONK",
    mint: "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263",
    decimals: 5,
  },
];

export async function quoteWalletJupiterSwap(
  core: CoreRequestOnly,
  walletId: string,
  req: JupiterSwapQuoteRequest,
): Promise<JupiterSwapQuoteResponse> {
  return core.request<JupiterSwapQuoteResponse>(
    `wallets/${encodeURIComponent(walletId)}/jupiter/quote`,
    "POST",
    req,
  );
}

export async function quoteTradeJupiterSwap(
  core: CoreRequestOnly,
  req: JupiterSwapQuoteRequest,
): Promise<JupiterSwapQuoteResponse> {
  return core.request<JupiterSwapQuoteResponse>(
    "trade/jupiter/quote",
    "POST",
    req,
  );
}

export async function listWallets(
  core: CoreRequestOnly,
): Promise<WalletsListResponse> {
  return core.request<WalletsListResponse>("wallets");
}

export interface WalletRemovalPreflight {
  removalDigest?: string;
  recoveryExported?: boolean;
  walletId: string;
  draining: boolean;
  archived: boolean;
  activeSessions: number;
  unrevealedCommits: number;
  inFlightRounds: number;
  claimableRounds: number;
  openNonces: number;
  wensatWarmingAtoms: string;
  wensatActiveAtoms: string;
  wensatPendingRewardBtcAtoms: string;
  fcodDepositedAtoms: string;
  fcodXfcodAtoms: string;
  hasStaking: boolean;
  activeTasks: number;
  solLamports: string;
  tokenCount: number;
  canArchive: boolean;
  balanceVerified?: boolean;
  canDelete: boolean;
  blockingReasons: string[];
  deleteBlockingReasons: string[];
}

export async function createNativeWallet(
  core: CoreRequestOnly,
  req: {
    name: string;
    role: WalletRole;
    rpcUrl: string;
    readyDefaults?: boolean;
    maxPerTxLamports?: number;
    maxDailyLamports?: number;
  },
  stepUpToken?: string,
): Promise<{ wallet: SolanaWallet; miningActivationPending?: boolean }> {
  return core.request<{
    wallet: SolanaWallet;
    miningActivationPending?: boolean;
  }>("wallets/create", "POST", req, undefined, stepUpHeaders(stepUpToken));
}

export async function attachExternalWallet(
  core: CoreRequestOnly,
  req: {
    custody: "hardware_standard" | "watch_only";
    name: string;
    role: WalletRole;
    publicKey: string;
    rpcUrl: string;
  },
): Promise<{ wallet: SolanaWallet; miningActivationPending?: boolean }> {
  return core.request<{
    wallet: SolanaWallet;
    miningActivationPending?: boolean;
  }>("wallets/attach", "POST", req);
}

export async function updateWalletPolicy(
  core: CoreRequestOnly,
  walletId: string,
  req: {
    policy: WalletPolicy;
    connections?: WalletConnections;
    confirmLoosen?: boolean;
    expectedPolicyHash?: string;
  },
  stepUpToken?: string,
): Promise<{ wallet: SolanaWallet }> {
  return core.request<{ wallet: SolanaWallet }>(
    `wallets/${encodeURIComponent(walletId)}/policy`,
    "PUT",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function renameWallet(
  core: CoreRequestOnly,
  walletId: string,
  name: string,
): Promise<{ wallet: SolanaWallet }> {
  return core.request<{ wallet: SolanaWallet }>(
    `wallets/${encodeURIComponent(walletId)}`,
    "PATCH",
    { name },
  );
}

export async function setWalletFreeze(
  core: CoreRequestOnly,
  walletId: string,
  frozen: boolean,
  reason = "",
  stepUpToken?: string,
): Promise<{ wallet: SolanaWallet }> {
  return core.request<{ wallet: SolanaWallet }>(
    `wallets/${encodeURIComponent(walletId)}/freeze`,
    "POST",
    { frozen, reason },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function updateWalletConnections(
  core: CoreRequestOnly,
  walletId: string,
  connections: WalletConnections,
  stepUpToken?: string,
): Promise<{ wallet: SolanaWallet }> {
  return core.request<{ wallet: SolanaWallet }>(
    `wallets/${encodeURIComponent(walletId)}/connections`,
    "PUT",
    connections,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function updateDefaultSolanaRPC(
  core: CoreRequestOnly,
  primaryRpcUrl: string,
  fallbackRpcUrl = "",
  stepUpToken?: string,
): Promise<{ defaultRpc: WalletRPCStatus }> {
  return core.request<{ defaultRpc: WalletRPCStatus }>(
    "wallets/rpc/default",
    "PUT",
    { primaryRpcUrl, fallbackRpcUrl },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function updateWalletRPC(
  core: CoreRequestOnly,
  walletId: string,
  primaryRpcUrl: string,
  fallbackRpcUrl = "",
  stepUpToken?: string,
): Promise<{ wallet: SolanaWallet }> {
  return core.request<{ wallet: SolanaWallet }>(
    `wallets/${encodeURIComponent(walletId)}/rpc`,
    "PUT",
    { primaryRpcUrl, fallbackRpcUrl },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function fetchWalletBalance(
  core: CoreRequestOnly,
  walletId: string,
  force = false,
): Promise<WalletBalanceResult> {
  const qs = force ? "?force=1" : "";
  return core.request<WalletBalanceResult>(
    `wallets/${encodeURIComponent(walletId)}/balance${qs}`,
    "POST",
    {},
  );
}

export async function fetchWalletBalancesSummary(
  core: CoreRequestOnly,
  force = false,
): Promise<Record<string, WalletBalanceResult>> {
  const qs = force ? "?force=1" : "";
  const res = await core.request<{
    balances?: Record<string, WalletBalanceResult>;
  }>(`wallets/balances/summary${qs}`, "GET");
  return res.balances ?? {};
}

export async function exportEncryptedBackup(
  core: CoreRequestOnly,
  walletId: string,
  passphrase: string,
  stepUpToken?: string,
): Promise<{ archive: unknown; fingerprint: string; filename: string }> {
  return core.request<{
    archive: unknown;
    fingerprint: string;
    filename: string;
  }>(
    `wallets/${encodeURIComponent(walletId)}/backup`,
    "POST",
    { passphrase },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function restoreEncryptedBackup(
  core: CoreRequestOnly,
  req: {
    archive: unknown;
    passphrase: string;
    name?: string;
    role?: WalletRole;
    rpcUrl: string;
  },
  stepUpToken?: string,
): Promise<{ wallet: SolanaWallet }> {
  return core.request<{ wallet: SolanaWallet }>(
    "wallets/restore",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function listWalletActivity(
  core: CoreRequestOnly,
  walletId: string,
): Promise<{
  reviews: WalletReview[];
  ledger: LedgerEntry[];
  audit: AuditEntry[];
}> {
  return core.request(`wallets/${encodeURIComponent(walletId)}/activity`);
}

export async function prepareWalletReview(
  core: CoreRequestOnly,
  walletId: string,
  req: {
    operation: string;
    destination: string;
    amountHuman: string;
    mint?: string;
    tokenProgram?: string;
    decimals?: number;
    createDestAta?: boolean;
    isBotOrAuto?: boolean;
  },
): Promise<{ review: WalletReview }> {
  return core.request<{ review: WalletReview }>(
    `wallets/${encodeURIComponent(walletId)}/reviews`,
    "POST",
    req,
  );
}

export async function executeNativeWalletReview(
  core: CoreRequestOnly,
  walletId: string,
  reviewId: string,
  stepUpToken?: string,
): Promise<{ entry: LedgerEntry; error?: string }> {
  return core.request(
    `wallets/${encodeURIComponent(walletId)}/reviews/${encodeURIComponent(reviewId)}/execute`,
    "POST",
    {},
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitHardwareSignedReview(
  core: CoreRequestOnly,
  walletId: string,
  reviewId: string,
  signedTxBase64: string,
): Promise<{ entry: LedgerEntry; error?: string }> {
  return core.request(
    `wallets/${encodeURIComponent(walletId)}/reviews/${encodeURIComponent(reviewId)}/submit-signed`,
    "POST",
    { signedTxBase64 },
  );
}

export async function reconcileWalletLedger(
  core: CoreRequestOnly,
  walletId: string,
  entryId: string,
): Promise<{ entry: LedgerEntry }> {
  return core.request(
    `wallets/${encodeURIComponent(walletId)}/ledger/${encodeURIComponent(entryId)}/reconcile`,
    "POST",
    {},
  );
}

export async function fetchWalletRemovalPreflight(
  core: CoreRequestOnly,
  walletId: string,
): Promise<{ preflight: WalletRemovalPreflight }> {
  return core.request<{ preflight: WalletRemovalPreflight }>(
    `wallets/${encodeURIComponent(walletId)}/removal-preflight`,
    "GET",
  );
}

export async function drainWallet(
  core: CoreRequestOnly,
  walletId: string,
): Promise<{
  wallet: SolanaWallet;
  stoppedSessions: number;
  pausedTasks: number;
  preflight: WalletRemovalPreflight;
}> {
  return core.request<{
    wallet: SolanaWallet;
    stoppedSessions: number;
    pausedTasks: number;
    preflight: WalletRemovalPreflight;
  }>(`wallets/${encodeURIComponent(walletId)}/drain`, "POST", {});
}

export async function archiveWallet(
  core: CoreRequestOnly,
  walletId: string,
): Promise<{ wallet: SolanaWallet; preflight: WalletRemovalPreflight }> {
  return core.request<{
    wallet: SolanaWallet;
    preflight: WalletRemovalPreflight;
  }>(`wallets/${encodeURIComponent(walletId)}/archive`, "POST", {});
}

export async function unarchiveWallet(
  core: CoreRequestOnly,
  walletId: string,
  stepUpToken?: string,
): Promise<{ wallet: SolanaWallet }> {
  return core.request<{ wallet: SolanaWallet }>(
    `wallets/${encodeURIComponent(walletId)}/unarchive`,
    "POST",
    {},
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function deleteWallet(
  core: CoreRequestOnly,
  walletId: string,
  stepUpToken?: string,
  ackFundedDelete = false,
): Promise<{ deleted: boolean; id: string }> {
  const qs = ackFundedDelete ? "?ackFundedDelete=true" : "";
  return core.request<{ deleted: boolean; id: string }>(
    `wallets/${encodeURIComponent(walletId)}${qs}`,
    "DELETE",
    undefined,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function fetchWalletHistory(
  core: CoreRequestOnly,
  walletId: string,
  limit = 15,
): Promise<{ transactions: OnchainTxRecord[] }> {
  return core.request<{ transactions: OnchainTxRecord[] }>(
    `wallets/${encodeURIComponent(walletId)}/history?limit=${encodeURIComponent(String(limit))}`,
    "GET",
  );
}

export type SolanaDiscoverCategory =
  | "all"
  | "stocks"
  | "etfs"
  | "commodities"
  | "defi"
  | "bridged"
  | "rwa"
  | "toptraded"
  | "trending"
  | "memes"
  | "verified";

export async function discoverSolanaTokens(
  core: CoreRequestOnly,
  category: SolanaDiscoverCategory = "all",
  limit = 25,
): Promise<{ tokens: SolanaTokenMeta[]; category: string }> {
  return core.request<{ tokens: SolanaTokenMeta[]; category: string }>(
    `solana/tokens/discover?category=${encodeURIComponent(category)}&limit=${encodeURIComponent(String(limit))}`,
    "GET",
  );
}

export async function searchSolanaTokens(
  core: CoreRequestOnly,
  query: string,
  limit = 20,
): Promise<{ tokens: SolanaTokenMeta[] }> {
  return core.request<{ tokens: SolanaTokenMeta[] }>(
    `solana/tokens/search?q=${encodeURIComponent(query)}&limit=${encodeURIComponent(String(limit))}`,
    "GET",
  );
}

export async function lookupSolanaTokenMeta(
  core: CoreRequestOnly,
  mints: string[],
  walletId?: string,
): Promise<{ tokens: Record<string, SolanaTokenMeta> }> {
  if (mints.length === 0) return { tokens: {} };
  const params = new URLSearchParams({ mints: mints.join(",") });
  if (walletId) params.set("walletId", walletId);
  return core.request<{ tokens: Record<string, SolanaTokenMeta> }>(
    `solana/tokens/meta?${params.toString()}`,
    "GET",
  );
}

export async function fetchSolanaTokenIconsBatch(
  core: CoreRequestOnly,
  mints: string[],
): Promise<{ icons: Record<string, string> }> {
  const cleaned = Array.from(
    new Set(mints.map((m) => m.trim()).filter(Boolean)),
  ).slice(0, 36);
  if (cleaned.length === 0) return { icons: {} };
  return core.request<{ icons: Record<string, string> }>(
    `solana/token-icons?mints=${encodeURIComponent(cleaned.join(","))}`,
    "GET",
  );
}

export async function fetchSolanaPrices(
  core: CoreRequestOnly,
  mints: string[],
): Promise<{ prices: Record<string, SolanaTokenPrice> }> {
  if (mints.length === 0) return { prices: {} };
  return core.request<{ prices: Record<string, SolanaTokenPrice> }>(
    `solana/prices?mints=${encodeURIComponent(mints.join(","))}`,
    "GET",
  );
}

export async function exportRawPrivateKey(
  core: CoreRequestOnly,
  walletId: string,
  acknowledgeRisk: boolean,
  stepUpToken?: string,
): Promise<RawKeyExport> {
  return core.request<RawKeyExport>(
    `wallets/${encodeURIComponent(walletId)}/export-key`,
    "POST",
    { acknowledgeRisk },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function planWalletSweep(
  core: CoreRequestOnly,
  walletId: string,
): Promise<SweepPlan> {
  return core.request<SweepPlan>(
    `wallets/${encodeURIComponent(walletId)}/sweep/plan`,
    "POST",
    {},
  );
}

export async function prepareWalletSweep(
  core: CoreRequestOnly,
  walletId: string,
): Promise<{ plan: SweepPlan; reviews: WalletReview[] }> {
  return core.request<{ plan: SweepPlan; reviews: WalletReview[] }>(
    `wallets/${encodeURIComponent(walletId)}/sweep/prepare`,
    "POST",
    {},
  );
}

// ---- Wave 7: Address Book, Multi-Venue Accounts, Hyperliquid Bridge, Service Quotas, Tax CSV & Panic Evacuate ----

export interface AddressBookEntry {
  id: string;
  label: string;
  address: string;
  chain: "solana" | "evm" | "hyperliquid";
  category: "vault" | "exchange" | "whale" | "contact";
  verified: boolean;
  notes?: string;
  createdAt: number;
}

export interface AddressPoisoningCheck {
  address: string;
  known: boolean;
  knownLabel?: string;
  firstTimeExternal: boolean;
  isSpoof: boolean;
  spoofMatchedLabel?: string;
  spoofMatchedAddress?: string;
  warning?: string;
}

export interface VenueAccountPolicy {
  approvalMode: "manual_review" | "semi_auto" | "bounded_auto";
  maxOrderUsd: number;
  maxDailyVolumeUsd: number;
  maxDailyLossUsd: number;
  maxLeverage?: number;
  marginMode?: "isolated" | "cross";
  spotOnly?: boolean;
  allowedPairs?: string[];
  allowTasks: boolean;
  allowAgents: boolean;
  frozen: boolean;
  liveTradingEnabled?: boolean;
}

export interface HyperliquidSpotBalance {
  coin: string;
  token?: number;
  total: string;
  hold: string;
  entryNtl?: string;
}

export interface HyperliquidSubAccountSummary {
  name: string;
  subAccountUser: string;
  master?: string;
  accountValue?: string;
  withdrawable?: string;
}

export interface HyperliquidTwapSliceFill {
  fill: VenueUserFill;
  twapId: number;
}

export interface HyperliquidTwapState {
  twapId: number;
  coin: string;
  user?: string;
  side: string;
  size: string;
  executedSize: string;
  executedNtl?: string;
  minutes: number;
  reduceOnly?: boolean;
  randomize?: boolean;
  timestamp: number;
}

export interface LighterSubAccountSummary {
  index: number;
  accountType: number;
  l1Address?: string;
  collateralUsd: number;
  availableBalanceUsd: number;
  pendingOrderCount?: number;
  status: number;
  accountTradingMode?: number;
}

export interface LighterL1LookupResult {
  network: string;
  chainId: number;
  l1Address: string;
  subAccounts: LighterSubAccountSummary[];
}

export interface LighterApiKeyInfo {
  accountIndex: number;
  apiKeyIndex: number;
  nonce: number;
  publicKey: string;
  keyType: number;
}

export interface LighterNonceStatus {
  network: string;
  accountIndex: number;
  apiKeyIndex: number;
  nextNonce: number;
  localPublicKeyHex?: string;
  registeredOnchain: boolean;
  registeredPublicKey?: string;
  apiKeys?: LighterApiKeyInfo[];
}

export interface LighterRegisterKeyRequest {
  useLocalWallet?: boolean;
  evmWalletId?: string;
  accountIndex?: number;
  apiKeyIndex?: number;
  nonce?: number;
  expiredAt?: number;
  prepareId?: string;
  l1Sig?: string;
}

export interface LighterRegisterKeyResponse {
  account: VenueAccountPublic;
  submitted: boolean;
  registered: boolean;
  prepareId?: string;
  txHash?: string;
  txType?: number;
  messageToSign?: string;
  nonce: number;
  expiredAt?: number;
  message?: string;
}

export interface LighterApproveIntegratorRequest {
  useLocalWallet?: boolean;
  evmWalletId?: string;
  integratorAccountIndex?: number;
  maxPerpsTakerFee?: number;
  maxPerpsMakerFee?: number;
  maxSpotTakerFee?: number;
  maxSpotMakerFee?: number;
  approvalExpiry?: number;
  nonce?: number;
  expiredAt?: number;
  prepareId?: string;
  l1Sig?: string;
}

export interface LighterApproveIntegratorResponse {
  account: VenueAccountPublic;
  approved: boolean;
  submitted: boolean;
  prepareId?: string;
  txHash?: string;
  txType?: number;
  messageToSign?: string;
  nonce: number;
  expiredAt?: number;
  integratorAccountIndex?: number;
  takerFeeRatePct?: string;
  makerFeeRatePct?: string;
  message?: string;
}

export interface LighterAuthTokenResult {
  accountId: string;
  network: string;
  l2AccountIndex: number;
  apiKeyIndex: number;
  token: string;
  deadlineUnixSec: number;
}

export interface VenueAccountPublic {
  id: string;
  name: string;
  accountType: "hyperliquid_api" | "lighter_api" | "cex_api";
  venue: string;
  network?: string;
  mainAddress?: string;
  agentAddress?: string;
  agentApproved?: boolean;
  vaultAddress?: string;
  lighterAccountIndex?: number;
  lighterApiKeyIndex?: number;
  lighterPublicKeyHex?: string;
  lighterKeyRegistered?: boolean;
  lighterNextNonce?: number;
  lighterUserTier?: string;
  lighterUserTierName?: string;
  lighterSubAccounts?: LighterSubAccountSummary[];
  spotBalances?: HyperliquidSpotBalance[];
  maskedKey?: string;
  hasCredentials: boolean;
  custodyV2Managed?: boolean;
  withdrawalsEnabled: boolean;
  builderFeeApproved?: boolean;
  builderFeeRatePct?: string;
  builderAddress?: string;
  approvedBuilderFeeTenthsBps?: number;
  integratorAccountIndex?: number;
  integratorTakerFee?: number;
  integratorMakerFee?: number;
  integratorFeeApproved?: boolean;
  integratorFeeRatePct?: string;
  integratorMakerFeeRatePct?: string;
  accountValueUsd?: number;
  withdrawableUsd?: number;
  marginUsedUsd?: number;
  totalNtlPosUsd?: number;
  totalRawUsd?: number;
  crossMaintenanceMarginUsedUsd?: number;
  openPositions?: number;
  openOrders?: number;
  balanceFetchedAt?: number;
  brokerTagEnabled?: boolean;
  brokerRebateNote?: string;
  lastConnectionOk?: boolean;
  lastConnectionNote?: string;
  lastTestedAt?: number;
  policy: VenueAccountPolicy;
  createdAt: number;
  updatedAt: number;
}

export interface VenuePosition {
  venue: string;
  symbol: string;
  side: "long" | "short" | string;
  quantity: number;
  entryPrice: number;
  markPrice?: number;
  liquidationPrice?: number;
  unrealizedPnl: number;
  leverage?: number;
  maxLeverage?: number;
  marginMode?: string;
  marginUsed?: number;
  returnOnEquity?: number;
  cumFundingSinceOpen?: number;
  cumFundingAllTime?: number;
}

export interface LiveExecReceipt {
  VenueOrderID: string;
  TxSignature?: string;
  FilledPrice?: number;
  Immediate?: boolean;
}

export interface VenueOpenOrder {
  venue: string;
  orderId: string;
  clientOrderId?: string;
  symbol: string;
  side: "buy" | "sell" | string;
  orderType: string;
  timeInForce?: "Gtc" | "Ioc" | "Alo" | string;
  reduceOnly?: boolean;
  price: number;
  quantity: number;
  origSize?: number;
  filled?: number;
  isTrigger?: boolean;
  triggerPrice?: number;
  triggerCondition?: string;
  isPositionTpsl?: boolean;
  dex?: string;
  status: string;
  createdAt?: number;
}

export interface ConnectionProbeResult {
  ok: boolean;
  venue: string;
  environment: string;
  latencyMs: number;
  equityUsd: number;
  availableUsd: number;
  withdrawalsDetected: boolean;
  brokerTagEnabled: boolean;
  brokerTag?: string;
  message: string;
}

export interface VenueBuilderFeeApproveResponse {
  account: VenueAccountPublic;
  approved: boolean;
  submitted?: boolean;
  onchainApprovedTenthsBps?: number;
  nonce?: number;
  builderAddress?: string;
  maxFeeRatePct?: string;
  typedData?: Record<string, unknown>;
  actionPayload?: Record<string, unknown>;
  message?: string;
}

export interface CreateVenueAccountRequest {
  name: string;
  accountType: "hyperliquid_api" | "lighter_api" | "cex_api";
  venue: string;
  network?: string;
  mainAddress?: string;
  agentAddress?: string;
  vaultAddress?: string;
  lighterAccountIndex?: number;
  lighterApiKeyIndex?: number;
  lighterPrivateKey?: string;
  apiKey?: string;
  apiSecret?: string;
  passphrase?: string;
  agentPrivateKey?: string;
  generateAgentKey?: boolean;
  withdrawalsEnabled?: boolean;
  builderFeeApproved?: boolean;
  policy: VenueAccountPolicy;
}

export interface HyperliquidBridgeQuoteRequest {
  sourceWalletId?: string;
  sourceAsset: "USDC" | "SOL";
  amountHuman: string;
  destination: "hypercore" | "hyperevm";
  destinationAddress: string;
  provider?: "relay";
}

export interface HyperliquidBridgeQuoteResponse {
  provider: string;
  sourceChain: string;
  sourceAsset: string;
  amountHuman: string;
  destination: string;
  destinationAddress: string;
  depositAddress?: string;
  depositReady?: boolean;
  receiveUsdc: string;
  bridgeFeeUsd: number;
  gasFeeUsd: number;
  minDepositUsdc: number;
  etaSeconds: number;
  routeSummary: string;
  builderFeeRatePct?: string;
  fixture?: boolean;
}

export interface ServiceQuotaRule {
  serviceId: string;
  category: "ai_provider" | "data_api";
  label: string;
  unit?: "usd" | "credits" | "cu" | "requests";
  freePublic?: boolean;
  maxDailyUsd?: number;
  maxMonthlyUsd?: number;
  maxRequestsPerMin?: number;
  dailyCreditBudget?: number;
  readOnly?: boolean;
  failoverService?: string;
  failClosed: boolean;
  paused: boolean;
  engineLimits?: Record<string, number>;
  pausedEngines?: string[];
  allowedTasks?: string[];
  spentTodayUsd: number;
  spentMonthUsd: number;
  requestsToday: number;
  creditsToday: number;
  hourlyCredits?: number[];
  bySource?: Record<string, number>;
  byHost?: Record<string, number>;
  dayUtc: string;
  monthUtc: string;
  warning80Pct: boolean;
  updatedAt: number;
}

export interface PanicEvacuateWalletResult {
  walletId: string;
  walletName: string;
  role: string;
  sweepLamports: string;
  sweepSol: string;
  tokenCount: number;
  status: "planned" | "executed" | "skipped" | "failed";
  txSignature?: string;
  message?: string;
}

export interface PanicEvacuateResponse {
  dryRun: boolean;
  destinationAddress: string;
  globalKillActive: boolean;
  pausedTriggers: number;
  frozenVenues: number;
  evacuatedWallets: number;
  wallets: PanicEvacuateWalletResult[];
}

export async function listAddressBook(
  core: CoreRequestOnly,
): Promise<{ entries: AddressBookEntry[]; count: number }> {
  return core.request("wallets/address-book", "GET");
}

export async function upsertAddressBookEntry(
  core: CoreRequestOnly,
  entry: Partial<AddressBookEntry> & { label: string; address: string },
): Promise<{ entry: AddressBookEntry }> {
  return core.request("wallets/address-book", "POST", entry);
}

export async function deleteAddressBookEntry(
  core: CoreRequestOnly,
  id: string,
): Promise<{ deleted: boolean; id: string }> {
  return core.request(
    `wallets/address-book/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export async function checkAddressPoisoning(
  core: CoreRequestOnly,
  address: string,
): Promise<AddressPoisoningCheck> {
  return core.request("wallets/address-book/check", "POST", { address });
}

export async function listVenueAccounts(
  core: CoreRequestOnly,
): Promise<{ accounts: VenueAccountPublic[]; count: number }> {
  return core.request("wallets/venues", "GET");
}

export async function createVenueAccount(
  core: CoreRequestOnly,
  req: CreateVenueAccountRequest,
  stepUpToken?: string,
): Promise<{
  account: VenueAccountPublic;
  approveBuilderFeePayload?: Record<string, unknown> | null;
}> {
  return core.request(
    "wallets/venues",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function updateVenueAccountPolicy(
  core: CoreRequestOnly,
  id: string,
  policy: VenueAccountPolicy,
  builderFeeApproved?: boolean,
  stepUpToken?: string,
): Promise<{ account: VenueAccountPublic }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}`,
    "PATCH",
    {
      policy,
      ...(builderFeeApproved !== undefined ? { builderFeeApproved } : {}),
    },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function renameVenueAccount(
  core: CoreRequestOnly,
  id: string,
  name: string,
): Promise<{ account: VenueAccountPublic }> {
  return core.request(`wallets/venues/${encodeURIComponent(id)}`, "PATCH", {
    name: name.trim(),
  });
}

export async function deleteVenueAccount(
  core: CoreRequestOnly,
  id: string,
  stepUpToken?: string,
): Promise<{ deleted: boolean; id: string }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}`,
    "DELETE",
    undefined,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function fetchVenueAccountBalance(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ account: VenueAccountPublic }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/balance${q}`,
    "GET",
  );
}

export async function testVenueAccountConnection(
  core: CoreRequestOnly,
  id: string,
): Promise<{ probe: ConnectionProbeResult; account: VenueAccountPublic }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/test`,
    "POST",
    {},
  );
}

export interface VenueUserFill {
  coin: string;
  px: string;
  sz: string;
  side: string;
  time: number;
  dir: string;
  closedPnl: string;
  fee: string;
  feeToken?: string;
  hash?: string;
  oid?: number;
  crossed?: boolean;
}

export interface VenueHistoricalOrder {
  oid: number;
  cloid?: string;
  coin: string;
  side: string;
  limitPx: string;
  sz: string;
  origSz: string;
  timestamp: number;
  statusTimestamp: number;
  status: string;
  orderType?: string;
  tif?: string;
  reduceOnly?: boolean;
  isTrigger?: boolean;
  triggerPx?: string;
  triggerCondition?: string;
  isPositionTpsl?: boolean;
}

export interface VenueUserFunding {
  time: number;
  hash?: string;
  coin: string;
  usdc: string;
  szi: string;
  fundingRate: string;
}

export interface VenuePortfolioPoint {
  ts: number;
  value: number;
}

export interface VenuePortfolioPeriod {
  period: string;
  accountValueHistory: VenuePortfolioPoint[];
  pnlHistory: VenuePortfolioPoint[];
  vlm: string;
}

export async function fetchVenueAccountPositions(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ positions: VenuePosition[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/positions${q}`,
    "GET",
  );
}

export async function fetchVenueAccountOpenOrders(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ orders: VenueOpenOrder[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/orders${q}`,
    "GET",
  );
}

export async function fetchVenueAccountOrderHistory(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ orders: VenueHistoricalOrder[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/order-history${q}`,
    "GET",
  );
}

export async function fetchVenueAccountFills(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ fills: VenueUserFill[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/fills${q}`,
    "GET",
  );
}

export async function fetchVenueAccountFunding(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ funding: VenueUserFunding[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/funding${q}`,
    "GET",
  );
}

export async function fetchVenueAccountPortfolio(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ periods: VenuePortfolioPeriod[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/portfolio${q}`,
    "GET",
  );
}

export async function fetchVenueAccountSpotBalances(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ balances: HyperliquidSpotBalance[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/spot-balances${q}`,
    "GET",
  );
}

export async function fetchVenueAccountSubAccounts(
  core: CoreRequestOnly,
  id: string,
): Promise<{ subaccounts: HyperliquidSubAccountSummary[]; count: number }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/subaccounts`,
    "GET",
  );
}

export async function fetchVenueAccountTwapSliceFills(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ fills: HyperliquidTwapSliceFill[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/twap/fills${q}`,
    "GET",
  );
}

export async function fetchVenueAccountTwapStates(
  core: CoreRequestOnly,
  id: string,
  vaultAddress?: string,
): Promise<{ twaps: HyperliquidTwapState[]; count: number }> {
  const q = vaultAddress?.trim()
    ? `?vaultAddress=${encodeURIComponent(vaultAddress.trim())}`
    : "";
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/twap/states${q}`,
    "GET",
  );
}

export async function submitHyperliquidBatchOrder(
  core: CoreRequestOnly,
  id: string,
  req: {
    grouping?: "na" | "normalTpsl" | "positionTpsl";
    vaultAddress?: string;
    orders: Array<{
      symbol: string;
      side: "buy" | "sell";
      quantity: number;
      price?: number;
      orderType?: string;
      leverage?: number;
      marginMode?: "isolated" | "cross";
      reduceOnly?: boolean;
      timeInForce?: string;
      triggerPrice?: number;
      triggerIsMarket?: boolean;
      tpsl?: "tp" | "sl";
    }>;
    prepare?: boolean;
    prepareId?: string;
  },
  stepUpToken?: string,
): Promise<Record<string, unknown>> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/orders/batch`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitHyperliquidBatchModify(
  core: CoreRequestOnly,
  id: string,
  req: {
    vaultAddress?: string;
    modifies: Array<{
      orderId: number;
      order: {
        symbol: string;
        side: "buy" | "sell";
        price: number;
        size: number;
        reduceOnly?: boolean;
        timeInForce?: string;
        leverage?: number;
        triggerPrice?: number;
        triggerIsMarket?: boolean;
        tpsl?: "tp" | "sl";
      };
    }>;
    prepare?: boolean;
    prepareId?: string;
  },
  stepUpToken?: string,
): Promise<Record<string, unknown>> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/orders/batch-modify`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function cancelHyperliquidOrdersBatch(
  core: CoreRequestOnly,
  id: string,
  req: {
    vaultAddress?: string;
    cancels: Array<{ symbol: string; orderId: number }>;
  },
): Promise<{ cancelled: boolean; result: unknown }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/orders/batch-cancel`,
    "POST",
    req,
  );
}

export async function updateHyperliquidIsolatedMargin(
  core: CoreRequestOnly,
  id: string,
  req: {
    symbol: string;
    side?: "long" | "short" | "buy" | "sell" | string;
    deltaUsd: number;
    vaultAddress?: string;
    prepare?: boolean;
    prepareId?: string;
  },
  stepUpToken?: string,
): Promise<Record<string, unknown>> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/isolated-margin`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitHyperliquidTwapOrder(
  core: CoreRequestOnly,
  id: string,
  req: {
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    minutes: number;
    randomize?: boolean;
    reduceOnly?: boolean;
    leverage?: number;
    marginMode?: "isolated" | "cross";
    vaultAddress?: string;
    prepare?: boolean;
    prepareId?: string;
  },
  stepUpToken?: string,
): Promise<Record<string, unknown>> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/twap`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function cancelHyperliquidTwapOrder(
  core: CoreRequestOnly,
  id: string,
  twapId: number,
  symbol: string,
  vaultAddress?: string,
): Promise<{ cancelled: boolean; twapId: number; result: unknown }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/twap/${encodeURIComponent(String(twapId))}/cancel`,
    "POST",
    { symbol, vaultAddress },
  );
}

export async function scheduleHyperliquidCancel(
  core: CoreRequestOnly,
  id: string,
  timeMs: number,
  vaultAddress?: string,
): Promise<{ scheduled: boolean; timeMs: number; result: unknown }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/schedule-cancel`,
    "POST",
    { timeMs, vaultAddress },
  );
}

export async function executeHyperliquidUsdClassTransfer(
  core: CoreRequestOnly,
  id: string,
  req: {
    amount: string;
    toPerp: boolean;
    useLocalWallet?: boolean;
    evmWalletId?: string;
    nonce?: number;
    r?: string;
    s?: string;
    v?: number;
  },
  stepUpToken?: string,
): Promise<{
  submitted: boolean;
  nonce?: number;
  amount: string;
  toPerp: boolean;
  typedData?: Record<string, unknown>;
  actionPayload?: Record<string, unknown>;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/usd-class-transfer`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function executeHyperliquidApproveAgent(
  core: CoreRequestOnly,
  id: string,
  req: {
    agentAddress?: string;
    agentName?: string;
    useLocalWallet?: boolean;
    evmWalletId?: string;
    nonce?: number;
    r?: string;
    s?: string;
    v?: number;
  },
  stepUpToken?: string,
): Promise<{
  submitted: boolean;
  nonce?: number;
  agentAddress: string;
  agentName: string;
  typedData?: Record<string, unknown>;
  actionPayload?: Record<string, unknown>;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/approve-agent`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function generateVenueAccountAgentKey(
  core: CoreRequestOnly,
  id: string,
  stepUpToken?: string,
): Promise<{
  account: VenueAccountPublic;
  agentAddress?: string;
  lighterPublicKeyHex?: string;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/generate-agent`,
    "POST",
    {},
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function lookupLighterAccountsByL1(
  core: CoreRequestOnly,
  l1Address: string,
  network: "mainnet" | "testnet" = "mainnet",
): Promise<LighterL1LookupResult> {
  const qs = new URLSearchParams({
    l1Address: l1Address.trim(),
    network,
  }).toString();
  return core.request(`wallets/venues/lighter/lookup?${qs}`, "GET");
}

export async function fetchLighterNonceStatus(
  core: CoreRequestOnly,
  id: string,
): Promise<LighterNonceStatus> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/lighter/nonce`,
    "GET",
  );
}

export async function registerLighterAccountKey(
  core: CoreRequestOnly,
  id: string,
  req: LighterRegisterKeyRequest,
  stepUpToken?: string,
): Promise<LighterRegisterKeyResponse> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/lighter/register-key`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function approveLighterIntegrator(
  core: CoreRequestOnly,
  id: string,
  req: LighterApproveIntegratorRequest,
  stepUpToken?: string,
): Promise<LighterApproveIntegratorResponse> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/lighter/approve-integrator`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export interface LighterAccountLimits {
  userTier: string;
  userTierName: string;
  currentMakerFeeTick: number;
  currentTakerFeeTick: number;
  userTierLastUpdate?: number;
}

export interface LighterAccountLimitsResponse {
  account: VenueAccountPublic;
  limits: LighterAccountLimits;
}

export interface LighterChangeTierResponse {
  account: VenueAccountPublic;
  userTier: string;
  userTierName?: string;
  message?: string;
}

export function normalizeLighterUserTier(raw?: string | null): string {
  const s = (raw || "").trim().toLowerCase();
  if (s === "standard") return "standard";
  if (s === "plus" || s.startsWith("plus_")) return "plus";
  if (
    s === "advanced" ||
    s.startsWith("advanced_") ||
    s === "premium" ||
    s.startsWith("premium_")
  ) {
    return "advanced";
  }
  return "";
}

export function isLighterIntegratorTierEligible(raw?: string | null): boolean {
  const tier = normalizeLighterUserTier(raw);
  return tier === "plus" || tier === "advanced";
}

export async function fetchLighterAccountLimits(
  core: CoreRequestOnly,
  id: string,
): Promise<LighterAccountLimitsResponse> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/lighter/account-limits`,
    "GET",
  );
}

export async function changeLighterAccountTier(
  core: CoreRequestOnly,
  id: string,
  tier: "plus" | "advanced" | "standard",
): Promise<LighterChangeTierResponse> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/lighter/account-tier`,
    "POST",
    { tier },
  );
}

export async function mintLighterAuthToken(
  core: CoreRequestOnly,
  id: string,
  deadlineUnixSec?: number,
): Promise<LighterAuthTokenResult> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/lighter/auth-token`,
    "POST",
    deadlineUnixSec ? { deadlineUnixSec } : {},
  );
}

export async function executeHyperliquidWithdraw(
  core: CoreRequestOnly,
  id: string,
  req: {
    amount: string;
    destination?: string;
    allowCustomDestination?: boolean;
    useLocalWallet?: boolean;
    evmWalletId?: string;
    timeMs?: number;
    r?: string;
    s?: string;
    v?: number;
  },
  stepUpToken?: string,
): Promise<{
  submitted: boolean;
  timeMs?: number;
  amount: string;
  destination: string;
  mainAddress?: string;
  network?: string;
  typedData?: Record<string, unknown>;
  actionPayload?: Record<string, unknown>;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/withdraw`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function executeHyperliquidArbitrumDeposit(
  core: CoreRequestOnly,
  id: string,
  req: {
    amount: string;
    useLocalWallet?: boolean;
    evmWalletId?: string;
    dryRun?: boolean;
  },
  stepUpToken?: string,
): Promise<{
  submitted: boolean;
  dryRun?: boolean;
  chainId: number;
  chainHex?: string;
  chainName: string;
  usdcContract: string;
  bridgeContract: string;
  amountUsdc: string;
  amountAtomic: string;
  calldata?: string;
  senderExpected?: string;
  minUsdc?: number;
  txHash?: string;
  status?: string;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/deposit`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function cancelVenueAccountOrder(
  core: CoreRequestOnly,
  id: string,
  orderId: string,
  symbol: string,
  vaultAddress?: string,
): Promise<{ cancelled?: boolean; canceled?: boolean; orderId: string }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/orders/${encodeURIComponent(orderId)}/cancel`,
    "POST",
    vaultAddress ? { symbol, vaultAddress } : { symbol },
  );
}

export interface HyperliquidStepUpPrompt {
  action: string;
  walletId: string;
  bindingDigest: string;
  prepareId: string;
  expiresAt: number;
}

export async function updateHyperliquidLeverage(
  core: CoreRequestOnly,
  id: string,
  req: {
    symbol: string;
    leverage: number;
    marginMode: "isolated" | "cross";
    vaultAddress?: string;
    prepare?: boolean;
    prepareId?: string;
  },
  stepUpToken?: string,
): Promise<{
  updated?: boolean;
  prepareId?: string;
  bindingDigest?: string;
  requiresStepUp?: boolean;
  expiresAt?: number;
  symbol?: string;
  leverage?: number;
  isCross?: boolean;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/leverage`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function prepareHyperliquidOrder(
  core: CoreRequestOnly,
  id: string,
  req: {
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    price?: number;
    orderType?: "limit" | "market" | "trigger";
    leverage?: number;
    marginMode?: "isolated" | "cross";
    reduceOnly?: boolean;
    timeInForce?: "Gtc" | "Ioc" | "Alo";
    triggerPrice?: number;
    triggerIsMarket?: boolean;
    tpsl?: "tp" | "sl";
    grouping?: "na" | "normalTpsl" | "positionTpsl";
    vaultAddress?: string;
  },
): Promise<{
  prepareId: string;
  bindingDigest: string;
  requiresStepUp: boolean;
  expiresAt: number;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/orders/prepare`,
    "POST",
    req,
  );
}

export async function confirmHyperliquidOrder(
  core: CoreRequestOnly,
  id: string,
  prepareId: string,
  stepUpToken?: string,
): Promise<{ submitted: boolean; receipt: LiveExecReceipt }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/orders/confirm`,
    "POST",
    { prepareId },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function modifyHyperliquidOrder(
  core: CoreRequestOnly,
  id: string,
  orderId: string,
  req: {
    symbol: string;
    side: "buy" | "sell";
    price: number;
    size: number;
    reduceOnly?: boolean;
    timeInForce?: "Gtc" | "Ioc" | "Alo";
    leverage?: number;
    triggerPrice?: number;
    triggerIsMarket?: boolean;
    tpsl?: "tp" | "sl";
    vaultAddress?: string;
    clientOrderId?: string;
    prepare?: boolean;
    prepareId?: string;
  },
  stepUpToken?: string,
): Promise<{
  modified?: boolean;
  orderId?: string;
  prepareId?: string;
  bindingDigest?: string;
  requiresStepUp?: boolean;
  expiresAt?: number;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/orders/${encodeURIComponent(orderId)}/modify`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function closeHyperliquidPosition(
  core: CoreRequestOnly,
  id: string,
  req: {
    symbol: string;
    quantity?: number;
    slippageBps?: number;
    vaultAddress?: string;
    prepare?: boolean;
    prepareId?: string;
  },
  stepUpToken?: string,
): Promise<{ closed: boolean; receipt: LiveExecReceipt }> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/positions/close`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function reverseHyperliquidPosition(
  core: CoreRequestOnly,
  id: string,
  req: {
    symbol: string;
    quantity?: number;
    slippageBps?: number;
    vaultAddress?: string;
    prepare?: boolean;
    prepareId?: string;
  },
  stepUpToken?: string,
): Promise<{
  reversed: boolean;
  closed?: boolean;
  closeReceipt?: LiveExecReceipt;
  openReceipt?: LiveExecReceipt;
  nextStepUp?: HyperliquidStepUpPrompt;
}> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/positions/reverse`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export type MainnetLiveStatus = {
  mainnetLiveEnabled: boolean;
  mainnetLiveSource: "cli" | "vault" | "disabled" | "forbidden" | string;
  mainnetLiveForbidden: boolean;
};

export async function fetchMainnetLiveStatus(
  core: CoreRequestOnly,
): Promise<MainnetLiveStatus> {
  return core.request("security/mainnet-live", "GET");
}

export async function updateMainnetLiveStatus(
  core: CoreRequestOnly,
  enabled: boolean,
  stepUpToken?: string,
): Promise<MainnetLiveStatus> {
  return core.request(
    "security/mainnet-live",
    "PUT",
    { enabled },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function setVenueAccountLiveTrading(
  core: CoreRequestOnly,
  id: string,
  enabled: boolean,
  stepUpToken?: string,
): Promise<
  MainnetLiveStatus & {
    account: VenueAccountPublic;
  }
> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/live-trading`,
    "PUT",
    { enabled },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function approveVenueBuilderFee(
  core: CoreRequestOnly,
  id: string,
  req: {
    verifyOnchainOnly?: boolean;
    useLocalWallet?: boolean;
    evmWalletId?: string;
    nonce?: number;
    r?: string;
    s?: string;
    v?: number;
  } = {},
  stepUpToken?: string,
): Promise<VenueBuilderFeeApproveResponse> {
  return core.request(
    `wallets/venues/${encodeURIComponent(id)}/approve-builder-fee`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function quoteHyperliquidBridge(
  core: CoreRequestOnly,
  req: HyperliquidBridgeQuoteRequest,
): Promise<HyperliquidBridgeQuoteResponse> {
  return core.request("wallets/bridge/hyperliquid/quote", "POST", req);
}

export async function prepareHyperliquidBridgeDeposit(
  core: CoreRequestOnly,
  req: {
    sourceWalletId: string;
    sourceAsset: "USDC" | "SOL";
    amountHuman: string;
    destination: "hypercore" | "hyperevm";
    destinationAddress: string;
    depositAddress: string;
    provider?: "relay";
  },
): Promise<{ review: WalletReview }> {
  return core.request("wallets/bridge/hyperliquid/prepare", "POST", req);
}

export async function listServiceQuotas(
  core: CoreRequestOnly,
): Promise<{ quotas: ServiceQuotaRule[]; count: number }> {
  return core.request("settings/service-quotas", "GET");
}

export async function upsertServiceQuota(
  core: CoreRequestOnly,
  rule: Partial<ServiceQuotaRule> & { serviceId: string },
): Promise<{ quota: ServiceQuotaRule }> {
  return core.request("settings/service-quotas", "PUT", rule);
}

export async function exportTaxCSV(
  core: CoreRequestOnly,
  format: "standard" | "cointracker" | "koinly",
): Promise<{ filename: string; csv: string }> {
  return core.request(
    `wallets/export/tax-csv?format=${encodeURIComponent(format)}&envelope=json`,
    "GET",
  );
}

export async function runPanicEvacuate(
  core: CoreRequestOnly,
  req: { destinationVault: string; dryRun: boolean; reason?: string },
  stepUpToken?: string,
): Promise<PanicEvacuateResponse> {
  return core.request(
    "wallets/panic-evacuate",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

// ---- Wave 8: HD Wallet Clusters / Swarms, Batch Disperse/Consolidate & Rent Reclaim ----

export interface WalletCluster {
  id: string;
  hdRootId?: string;
  name: string;
  role: WalletRole;
  derivationPathBase: string;
  walletIds: string[];
  frozen: boolean;
  maxPerTxSol?: string;
  maxDailySol?: string;
  approvalMode?: ApprovalMode;
  createdAt: number;
  updatedAt: number;
}

export interface BatchTransferItem {
  walletId: string;
  walletName: string;
  address: string;
  currentSol?: string;
  amountLamports: string;
  amountSol: string;
  status: "planned" | "executed" | "skipped" | "failed";
  txSignature?: string;
  message?: string;
}

export interface BatchDisperseResponse {
  dryRun: boolean;
  mode: "equal" | "custom" | "smart_top_up";
  sourceWalletId: string;
  sourceBalanceSol: string;
  totalLamports: string;
  totalSol: string;
  sufficientBalance: boolean;
  executedCount: number;
  items: BatchTransferItem[];
}

export interface BatchConsolidateResponse {
  dryRun: boolean;
  destinationAddress: string;
  totalLamports: string;
  totalSol: string;
  executedCount: number;
  items: BatchTransferItem[];
}

export interface RentReclaimAccountItem {
  walletId: string;
  walletName: string;
  mint: string;
  symbol: string;
  tokenProgram: string;
  balanceHuman: string;
  kind: "empty_ata" | "dust_token";
  rentLamports: string;
  rentSol: string;
  status?: "planned" | "executed" | "skipped" | "failed";
  txSignature?: string;
  message?: string;
}

export interface RentReclaimResponse {
  executed?: boolean;
  scannedWallets: number;
  reclaimableAccounts: number;
  closedCount?: number;
  totalRentLamports: string;
  totalRentSol: string;
  destinationAddress?: string;
  items: RentReclaimAccountItem[];
}

export async function listWalletClusters(
  core: CoreRequestOnly,
): Promise<{ clusters: WalletCluster[]; count: number }> {
  return core.request("wallets/clusters", "GET");
}

export async function createWalletCluster(
  core: CoreRequestOnly,
  req: {
    name: string;
    count: number;
    role: WalletRole;
    rpcUrl?: string;
    maxPerTxSol?: string;
    maxDailySol?: string;
    approvalMode?: ApprovalMode;
  },
  stepUpToken?: string,
): Promise<{ cluster: WalletCluster; wallets: SolanaWallet[] }> {
  return core.request(
    "wallets/clusters/create",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function deriveClusterWallet(
  core: CoreRequestOnly,
  clusterId: string,
  req: { name?: string; rpcUrl?: string } = {},
  stepUpToken?: string,
): Promise<{ cluster: WalletCluster; wallet: SolanaWallet }> {
  return core.request(
    `wallets/clusters/${encodeURIComponent(clusterId)}/derive`,
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function exportClusterRecovery(
  core: CoreRequestOnly,
  clusterId: string,
  passphrase: string,
  stepUpToken?: string,
): Promise<{ archive: unknown; fingerprint: string }> {
  return core.request(
    `wallets/clusters/${encodeURIComponent(clusterId)}/export-recovery`,
    "POST",
    { passphrase },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function importClusterRecovery(
  core: CoreRequestOnly,
  req: {
    archive: unknown;
    passphrase: string;
    name?: string;
    count?: number;
    role?: WalletRole;
    rpcUrl?: string;
  },
  stepUpToken?: string,
): Promise<{ cluster: WalletCluster; wallets: SolanaWallet[] }> {
  return core.request(
    "wallets/clusters/import-recovery",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function setWalletClusterFreeze(
  core: CoreRequestOnly,
  clusterId: string,
  frozen: boolean,
  reason?: string,
  stepUpToken?: string,
): Promise<{ cluster: WalletCluster; updatedWallets: number }> {
  return core.request(
    `wallets/clusters/${encodeURIComponent(clusterId)}/freeze`,
    "POST",
    { frozen, reason },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function renameWalletCluster(
  core: CoreRequestOnly,
  clusterId: string,
  name: string,
): Promise<{ cluster: WalletCluster }> {
  return core.request(
    `wallets/clusters/${encodeURIComponent(clusterId)}`,
    "PATCH",
    { name },
  );
}

export async function deleteWalletCluster(
  core: CoreRequestOnly,
  clusterId: string,
): Promise<{ deleted: boolean; id: string }> {
  return core.request(
    `wallets/clusters/${encodeURIComponent(clusterId)}`,
    "DELETE",
  );
}

export async function runBatchDisperse(
  core: CoreRequestOnly,
  req: {
    sourceWalletId: string;
    clusterId?: string;
    targetWalletIds?: string[];
    mode: "equal" | "custom" | "smart_top_up";
    totalSol?: string;
    targetBalanceSol?: string;
    customAmountsSol?: Record<string, string>;
    dryRun: boolean;
  },
  stepUpToken?: string,
): Promise<BatchDisperseResponse> {
  return core.request(
    "wallets/batch/disperse",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function runBatchConsolidate(
  core: CoreRequestOnly,
  req: {
    clusterId?: string;
    sourceWalletIds?: string[];
    destinationVault: string;
    keepReserveSol?: string;
    includeTokens?: boolean;
    tokenMint?: string;
    dryRun: boolean;
  },
  stepUpToken?: string,
): Promise<BatchConsolidateResponse> {
  return core.request(
    "wallets/batch/consolidate",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function scanReclaimRent(
  core: CoreRequestOnly,
  req: {
    clusterId?: string;
    walletIds?: string[];
    includeDust?: boolean;
    destinationVault?: string;
    execute?: boolean;
  },
  stepUpToken?: string,
): Promise<RentReclaimResponse> {
  return core.request(
    "wallets/batch/reclaim-rent",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

// ---- Wave 10: Solana DeFi & Pools Hub + Yield Autopilot ----

export interface SolanaDeFiPool {
  id: string;
  name: string;
  protocol: string;
  category:
    "wen_fcode" | "meteora" | "raydium" | "orca" | "kamino" | "lst" | string;
  kind:
    "dlmm_lp" | "damm_lp" | "clmm_lp" | "lending_rwa" | "lst_stake" | string;
  programId: string;
  poolAddress?: string;
  tokenAMint: string;
  tokenASymbol: string;
  tokenBMint?: string;
  tokenBSymbol?: string;
  apy: number;
  tvlUsd: number;
  volume24hUsd: number;
  feeTierPct: string;
  supportsRange: boolean;
  autopilotModes: string[];
  highlight?: string;
  liveEnriched?: boolean;
  previewOnly?: boolean;
}

export interface SolanaDeFiTaskDraft {
  title: string;
  strategy: string;
  cron: string;
  description: string;
}

export interface SolanaDeFiActionPreview {
  walletId: string;
  walletName: string;
  pool: SolanaDeFiPool;
  action: string;
  amountHuman: string;
  estimatedUsd: number;
  estDailyYieldUsd: number;
  estAnnualYieldUsd: number;
  rangeSummary?: string;
  estimatedFeeSol: string;
  routeSummary: string;
  autopilotDraft?: SolanaDeFiTaskDraft;
  ready: boolean;
}

export interface WalletDeFiPosition {
  poolId: string;
  poolName: string;
  protocol: string;
  kind: string;
  mint: string;
  symbol: string;
  amountHuman: string;
  valueUsd: number;
  estApy: number;
}

export async function listSolanaDeFiPools(
  core: CoreRequestOnly,
  category = "",
  query = "",
): Promise<{ pools: SolanaDeFiPool[]; count: number }> {
  const params = new URLSearchParams();
  if (category && category !== "all") params.set("category", category);
  if (query.trim()) params.set("q", query.trim());
  const qs = params.toString();
  return core.request(`solana/defi/pools${qs ? `?${qs}` : ""}`, "GET");
}

export interface SolanaDeFiActionPrepareResponse {
  preview: SolanaDeFiActionPreview;
  review: WalletReview;
  executionPath:
    "direct_defi_tx" | "jupiter_lst_swap" | "devnet_rehearsal_intent" | string;
}

export async function previewSolanaDeFiAction(
  core: CoreRequestOnly,
  req: {
    walletId: string;
    poolId: string;
    action?: string;
    amountHuman: string;
    rangeWidthPct?: number;
    autopilotStrategy?: string;
  },
): Promise<SolanaDeFiActionPreview> {
  return core.request("solana/defi/action/preview", "POST", req);
}

export async function prepareSolanaDeFiAction(
  core: CoreRequestOnly,
  req: {
    walletId: string;
    poolId: string;
    action?: string;
    amountHuman: string;
    rangeWidthPct?: number;
    autopilotStrategy?: string;
    slippageBps?: number;
    rawUnsignedTxBase64?: string;
  },
): Promise<SolanaDeFiActionPrepareResponse> {
  return core.request("solana/defi/action/prepare", "POST", req);
}

export async function listWalletDeFiPositions(
  core: CoreRequestOnly,
  walletId: string,
): Promise<{ positions: WalletDeFiPosition[]; count: number }> {
  return core.request(
    `wallets/${encodeURIComponent(walletId)}/defi/positions`,
    "GET",
  );
}

export interface HeliusProjectUsageReport {
  id: string;
  label: string;
  projectIdMasked?: string;
  creditsRemaining: number;
  creditsUsed: number;
  prepaidCreditsRemaining?: number;
  prepaidCreditsUsed?: number;
  creditsLimit?: number;
  pctRemaining?: number;
  lowAlert?: boolean;
  lowCreditPct?: number;
  plan?: string;
  cycleStart?: string;
  cycleEnd?: string;
  breakdown?: Record<string, number>;
  fetchedAt?: number;
  error?: string;
}

export interface HeliusUsageReport {
  configured: boolean;
  projectIdMasked?: string;
  creditsRemaining?: number;
  creditsUsed?: number;
  prepaidCreditsRemaining?: number;
  prepaidCreditsUsed?: number;
  creditsLimit?: number;
  pctRemaining?: number;
  lowAlert?: boolean;
  lowCreditPct?: number;
  plan?: string;
  cycleStart?: string;
  cycleEnd?: string;
  breakdown?: Record<string, number>;
  projects?: HeliusProjectUsageReport[];
  fetchedAt?: number;
  error?: string;
}

export async function fetchHeliusAdminUsage(
  core: CoreRequestOnly,
): Promise<HeliusUsageReport> {
  return core.request("wallets/rpc/helius-usage", "GET");
}

export async function saveHeliusAdminCredentials(
  core: CoreRequestOnly,
  projectId: string,
  apiKey: string,
  stepUpToken?: string,
  opts?: {
    action?: "upsert" | "delete" | "clear";
    id?: string;
    label?: string;
    lowCreditPct?: number;
  },
): Promise<HeliusUsageReport> {
  return core.request(
    "wallets/rpc/helius-usage",
    "PUT",
    {
      action: opts?.action,
      id: opts?.id,
      label: opts?.label,
      projectId,
      apiKey,
      lowCreditPct: opts?.lowCreditPct,
    },
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export type SolanaBridgeChain =
  | "arbitrum"
  | "base"
  | "ethereum"
  | "optimism"
  | "polygon"
  | "hypercore"
  | "hyperevm"
  | "zcash"
  | "bitcoin";

export interface SolanaBridgeQuoteResponse {
  provider: string;
  sourceChain: string;
  sourceAsset: string;
  amountHuman: string;
  destinationChain: SolanaBridgeChain | string;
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
  estimated?: boolean;
  fixture?: boolean;
  warning?: string;
}

export async function quoteSolanaBridge(
  core: CoreRequestOnly,
  req: {
    sourceWalletId?: string;
    sourceAsset: "SOL" | "USDC";
    amountHuman: string;
    destinationChain: SolanaBridgeChain;
    destinationAddress: string;
    provider?: "near_intents" | "relay";
  },
): Promise<SolanaBridgeQuoteResponse> {
  return core.request("wallets/bridge/quote", "POST", req);
}

export async function prepareSolanaBridge(
  core: CoreRequestOnly,
  req: {
    sourceWalletId: string;
    sourceAsset: "SOL" | "USDC";
    amountHuman: string;
    destinationChain: SolanaBridgeChain;
    destinationAddress: string;
    depositAddress: string;
    provider?: string;
  },
): Promise<{ review: WalletReview }> {
  return core.request("wallets/bridge/prepare", "POST", req);
}

export interface PrivateSendQuoteResponse {
  provider: string;
  layer: string;
  asset: string;
  amountHuman: string;
  recipientAddress: string;
  depositAddress?: string;
  depositReady: boolean;
  receiveAmount: string;
  providerFeeUsd: number;
  networkFeeUsd: number;
  platformFeeBps: number;
  etaSeconds: number;
  routeSummary: string;
  privacyDisclosure: string;
  needsApiKey?: boolean;
  estimated?: boolean;
  fixture?: boolean;
  warning?: string;
}

export async function quotePrivateSend(
  core: CoreRequestOnly,
  req: {
    sourceWalletId?: string;
    asset: "SOL" | "USDC";
    amountHuman: string;
    recipientAddress: string;
    provider?: "near_intents" | "rocketx" | "houdini";
  },
): Promise<PrivateSendQuoteResponse> {
  return core.request("wallets/private-send/quote", "POST", req);
}

export type PrivateDepositChain =
  | "solana"
  | "arbitrum"
  | "base"
  | "ethereum"
  | "optimism"
  | "polygon"
  | "zcash"
  | "bitcoin";

export interface PrivateDepositQuoteRequest {
  targetChain:
    "solana" | "arbitrum" | "base" | "ethereum" | "optimism" | "polygon";
  targetAsset: "SOL" | "USDC" | "ETH";
  targetAddress: string;
  sourceChain: PrivateDepositChain;
  sourceAsset: "ZEC" | "BTC" | "SOL" | "USDC" | "ETH";
  amountHuman: string;
  refundAddress?: string;
}

export interface PrivateDepositQuoteResponse {
  provider: string;
  sourceChain: string;
  sourceAsset: string;
  targetChain: string;
  targetAsset: string;
  targetAddress: string;
  depositAddress: string;
  depositMemo?: string;
  amountInFormatted: string;
  amountOutEstimate: string;
  amountInUsd?: number;
  amountOutUsd?: number;
  platformFeeBps: number;
  etaSeconds: number;
  deadline?: string;
  routeSummary: string;
  privacyDisclosure: string;
  fixture?: boolean;
}

export interface NearIntentsStatusResponse {
  provider: string;
  depositAddress: string;
  status:
    | "PENDING_DEPOSIT"
    | "KNOWN_DEPOSIT_TX"
    | "PROCESSING"
    | "SUCCESS"
    | "REFUNDED"
    | "FAILED"
    | string;
  amountInFormatted?: string;
  amountOutFormatted?: string;
  originTxHashes?: string[];
  destinationTxHashes?: string[];
  updatedAt?: string;
  fixture?: boolean;
}

export async function quotePrivateDeposit(
  core: CoreRequestOnly,
  req: PrivateDepositQuoteRequest,
): Promise<PrivateDepositQuoteResponse> {
  return core.request("wallets/private-deposit/quote", "POST", req);
}

export async function fetchPrivateDepositStatus(
  core: CoreRequestOnly,
  depositAddress: string,
): Promise<NearIntentsStatusResponse> {
  return core.request(
    `wallets/private-deposit/status?depositAddress=${encodeURIComponent(depositAddress)}`,
    "GET",
  );
}

export async function preparePrivateSend(
  core: CoreRequestOnly,
  req: {
    sourceWalletId: string;
    asset: "SOL" | "USDC";
    amountHuman: string;
    recipientAddress: string;
    depositAddress: string;
    provider?: string;
  },
): Promise<{ review: WalletReview }> {
  return core.request("wallets/private-send/prepare", "POST", req);
}

export interface PrivateSendConfig {
  hasApiKey: boolean;
  source: "partner" | "user" | "env" | "none";
  maskedApiKey?: string;
  updatedAt?: number;
}

export async function fetchPrivateSendConfig(
  core: CoreRequestOnly,
): Promise<PrivateSendConfig> {
  return core.request("wallets/private-send/config", "GET");
}

export async function savePrivateSendConfig(
  core: CoreRequestOnly,
  apiKey: string,
  stepUpToken?: string,
): Promise<PrivateSendConfig> {
  return core.request(
    "wallets/private-send/config",
    "PUT",
    { apiKey },
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export interface JupiterConfig {
  hasApiKey: boolean;
  source: "user" | "plugin" | "none";
  maskedApiKey?: string;
  updatedAt?: number;
}

export async function fetchJupiterConfig(
  core: CoreRequestOnly,
): Promise<JupiterConfig> {
  return core.request("wallets/jupiter/config", "GET");
}

export async function saveJupiterConfig(
  core: CoreRequestOnly,
  apiKey: string,
): Promise<JupiterConfig> {
  return core.request("wallets/jupiter/config", "PUT", { apiKey });
}

export interface WatchedWallet {
  id: string;
  chain: "solana" | "evm" | "hyperliquid";
  kind?: "wallet" | "token";
  symbol?: string;
  name?: string;
  chainId?: number;
  address: string;
  label: string;
  tags?: string[];
  verified?: boolean;
  isSus?: boolean;
  priceUsd?: number;
  change24hPct?: number | null;
  liquidityUsd?: number;
  marketCapUsd?: number;
  watchAssets: boolean;
  watchActivity: boolean;
  watchSend: boolean;
  watchReceive: boolean;
  minDeltaUsd?: number;
  alertsEnabled: boolean;
  lastBalanceNative?: string;
  lastBalanceUsd?: number;
  lastTxHash?: string;
  lastCheckedAt?: number;
  lastEventSummary?: string;
  createdAt: number;
}

export interface WatchedWalletBatchResult {
  added: number;
  skipped: number;
  errors?: string[];
  items: WatchedWallet[];
}

export interface WatchedWalletCheckEvent {
  walletId: string;
  chain: "solana" | "evm";
  address: string;
  label: string;
  direction: string;
  summary: string;
  txHash?: string;
  checkedAt: number;
}

export interface WatchedWalletCheckResult {
  checked: number;
  events: WatchedWalletCheckEvent[];
  items: WatchedWallet[];
}

export async function listWatchedWallets(
  core: CoreRequestOnly,
): Promise<{ items: WatchedWallet[]; count: number }> {
  return core.request("wallets/watch", "GET");
}

export async function addWatchedWallet(
  core: CoreRequestOnly,
  req: {
    chain?: "solana" | "evm" | "hyperliquid" | "";
    kind?: "wallet" | "token";
    symbol?: string;
    chainId?: number;
    address: string;
    label?: string;
    tags?: string[];
    watchAssets?: boolean;
    watchActivity?: boolean;
    watchSend?: boolean;
    watchReceive?: boolean;
    minDeltaUsd?: number;
    alertsEnabled?: boolean;
  },
): Promise<{ item: WatchedWallet }> {
  return core.request("wallets/watch", "POST", req);
}

export async function batchImportWatchedWallets(
  core: CoreRequestOnly,
  req: {
    rawText: string;
    defaultChain?: "solana" | "evm" | "hyperliquid" | "";
    tags?: string[];
    watchAssets?: boolean;
    watchActivity?: boolean;
    watchSend?: boolean;
    watchReceive?: boolean;
    minDeltaUsd?: number;
    alertsEnabled?: boolean;
  },
): Promise<WatchedWalletBatchResult> {
  return core.request("wallets/watch/batch", "POST", req);
}

export async function updateWatchedWallet(
  core: CoreRequestOnly,
  id: string,
  patch: {
    kind?: "wallet" | "token";
    symbol?: string;
    label?: string;
    tags?: string[];
    watchAssets?: boolean;
    watchActivity?: boolean;
    watchSend?: boolean;
    watchReceive?: boolean;
    minDeltaUsd?: number;
    alertsEnabled?: boolean;
  },
): Promise<{ item: WatchedWallet }> {
  return core.request(
    `wallets/watch/${encodeURIComponent(id)}`,
    "PATCH",
    patch,
  );
}

export async function deleteWatchedWallet(
  core: CoreRequestOnly,
  id: string,
): Promise<{ removed: boolean }> {
  return core.request(`wallets/watch/${encodeURIComponent(id)}`, "DELETE");
}

export async function checkWatchedWallets(
  core: CoreRequestOnly,
  ids?: string[],
): Promise<WatchedWalletCheckResult> {
  return core.request(
    "wallets/watch/check",
    "POST",
    ids && ids.length > 0 ? { ids } : {},
  );
}

// ---- Wave 6: On-Chain OSINT Sleuth & Token Holder Bubble Map ----

export type OsintNodeCategory =
  | "center"
  | "funder"
  | "inflow"
  | "outflow"
  | "entity"
  | "holder"
  | "lp"
  | "cex"
  | "burn";

export interface OsintNode {
  id: string;
  address: string;
  label: string;
  tags?: string[];
  category: OsintNodeCategory;
  clusterId?: string;
  volumeSol?: number;
  volumeUsd?: number;
  pctSupply?: number;
  txCount?: number;
  balanceHuman?: string;
  entityType?: string;
  fundedBy?: string;
}

export interface OsintEdge {
  id: string;
  source: string;
  target: string;
  direction: "in" | "out" | "both" | "cluster";
  edgeType:
    | "transfer"
    | "funding"
    | "same_funder"
    | "direct_transfer"
    | "same_block_bundle";
  amountSol?: number;
  amountUsd?: number;
  txCount?: number;
  symbol?: string;
  label?: string;
  sampleSig?: string;
}

export interface OsintActivityItem {
  signature: string;
  timestamp: number;
  kind:
    | "transfer_in"
    | "transfer_out"
    | "swap"
    | "funding"
    | "perp_fill"
    | "deposit"
    | "withdraw"
    | "tx";
  summary: string;
  amountHuman?: string;
  symbol?: string;
  counterparty?: string;
  counterpartyLabel?: string;
  feeSol?: number;
  status: "ok" | "failed";
}

export interface OsintFunderInfo {
  address: string;
  label?: string;
  category?: string;
  amountSol?: number;
  timestamp?: number;
  signature?: string;
}

export interface WalletSleuthResponse {
  address: string;
  chain: "solana" | "evm" | "hyperliquid";
  cluster?: string;
  label?: string;
  entityType?: string;
  balanceNative: string;
  balanceSymbol: string;
  balanceUsd?: number;
  funder?: OsintFunderInfo;
  nodes: OsintNode[];
  edges: OsintEdge[];
  activities: OsintActivityItem[];
  totalInSol: number;
  totalOutSol: number;
  txCount: number;
  creditsUsed: number;
  cached?: boolean;
  limitedByPlan?: boolean;
  note?: string;
  fetchedAt: number;
}

export interface TokenClusterGroup {
  id: string;
  label: string;
  colorIndex: number;
  totalPct: number;
  holderCount: number;
  reason: string;
  sharedFunder?: string;
  members: string[];
}

export interface TokenBubbleMapResponse {
  mint: string;
  cluster: string;
  symbol: string;
  name: string;
  logoUri?: string;
  decimals: number;
  totalSupplyHuman: string;
  mintAuthorityActive: boolean;
  freezeAuthorityActive: boolean;
  top10Pct: number;
  connectedPct: number;
  largestClusterPct: number;
  lpBurnPct: number;
  holderCount: number;
  nodes: OsintNode[];
  edges: OsintEdge[];
  clusters: TokenClusterGroup[];
  depth: "fast" | "deep";
  creditsUsed: number;
  estimatedDeepCredits: number;
  cached?: boolean;
  limitedByPlan?: boolean;
  note?: string;
  fetchedAt: number;
}

export interface OsintDetectResponse {
  address: string;
  kind: "solana_wallet" | "solana_mint" | "evm_wallet" | "unknown";
  cluster?: string;
}

export async function sleuthWallet(
  core: CoreRequestOnly,
  req: {
    address: string;
    chain?: "solana" | "evm" | "hyperliquid";
    cluster?: "mainnet-beta" | "devnet";
    hop?: number;
    force?: boolean;
  },
): Promise<WalletSleuthResponse> {
  return core.request("wallets/osint/sleuth", "POST", req);
}

export async function fetchTokenBubbleMap(
  core: CoreRequestOnly,
  req: {
    mint: string;
    cluster?: "mainnet-beta" | "devnet";
    depth?: "fast" | "deep";
    force?: boolean;
  },
): Promise<TokenBubbleMapResponse> {
  return core.request("wallets/osint/token-map", "POST", req);
}

export async function detectOsintTarget(
  core: CoreRequestOnly,
  address: string,
  cluster?: string,
): Promise<OsintDetectResponse> {
  return core.request("wallets/osint/detect", "POST", { address, cluster });
}

export interface SolanaTokenSecurityRisk {
  name: string;
  level: "info" | "warn" | "danger" | string;
  description?: string;
  value?: string;
  score?: number;
  source?: string;
}

export interface SolanaTokenSecurityAudit {
  mint: string;
  symbol?: string;
  name?: string;
  checkedAt: number;
  cacheTtlSec: number;
  riskLevel: "safe" | "caution" | "danger" | string;
  riskScore: number;
  verified?: boolean | null;
  isSus?: boolean;
  organicScore?: number | null;
  organicLabel?: string;
  mintAuthorityDisabled?: boolean | null;
  freezeAuthorityDisabled?: boolean | null;
  isToken2022?: boolean;
  transferFeeBps?: number;
  permanentDelegate?: boolean;
  nonTransferable?: boolean;
  defaultAccountFrozen?: boolean;
  transferHook?: boolean;
  extensions?: string[];
  lpLockedPct?: number | null;
  top10HoldersPct?: number | null;
  devHoldingsPct?: number | null;
  bundledDetected?: boolean;
  sources: string[];
  risks: SolanaTokenSecurityRisk[];
  fixture?: boolean;
}

export async function fetchSolanaTokenAudit(
  core: CoreRequestOnly,
  mint: string,
  walletId?: string,
  fresh = false,
): Promise<SolanaTokenSecurityAudit> {
  const qs = new URLSearchParams({ mint: mint.trim() });
  if (walletId?.trim()) qs.set("walletId", walletId.trim());
  if (fresh) qs.set("fresh", "1");
  return core.request<SolanaTokenSecurityAudit>(
    `solana/tokens/audit?${qs.toString()}`,
  );
}

export interface SolanaHoldingPnL {
  mint: string;
  symbol?: string;
  avgEntryUsd: number;
  costBasisUsd: number;
  totalBought: number;
  totalSold: number;
  netPosition: number;
  currentPriceUsd: number;
  currentValueUsd: number;
  unrealizedPnlUsd: number;
  unrealizedPnlPct: number;
  realizedPnlUsd: number;
  confirmedTrades: number;
  source: string;
}

export interface WalletSolanaPnLResponse {
  walletId: string;
  holdings: SolanaHoldingPnL[];
  byMint: Record<string, SolanaHoldingPnL>;
  totalCostUsd: number;
  totalValueUsd: number;
  unrealizedPnlUsd: number;
  realizedPnlUsd: number;
  fixture?: boolean;
}

export async function fetchWalletSolanaPnL(
  core: CoreRequestOnly,
  walletId: string,
): Promise<WalletSolanaPnLResponse> {
  return core.request<WalletSolanaPnLResponse>(
    `wallets/${encodeURIComponent(walletId)}/pnl`,
  );
}

export interface BatchSwapRequest {
  walletIds: string[];
  inputMint: string;
  outputMint: string;
  amountMode?: "fixed" | "percent";
  amountHuman?: string;
  percent?: number;
  slippageBps?: number;
  dynamicSlippage?: boolean;
  mevProtectMode?: "standard" | "jito_turbo" | "helius_sender";
  mevTipLamports?: number;
  maxPriorityFeeLamports?: number;
  dryRun: boolean;
}

export interface BatchSwapWalletResult {
  walletId: string;
  walletName?: string;
  publicKey?: string;
  status: "quoted" | "skipped" | "executed" | "failed" | string;
  amountHuman?: string;
  outAmountHuman?: string;
  reviewId?: string;
  txSignature?: string;
  error?: string;
}

export interface BatchSwapResponse {
  dryRun: boolean;
  inputMint: string;
  outputMint: string;
  amountMode: string;
  results: BatchSwapWalletResult[];
  quoted: number;
  executed: number;
  skipped: number;
  failed: number;
}

export async function executeBatchSolanaSwap(
  core: CoreRequestOnly,
  req: BatchSwapRequest,
  stepUpToken?: string,
): Promise<BatchSwapResponse> {
  return core.request<BatchSwapResponse>(
    "wallets/batch/swap",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}
