import { useEffect, useMemo, useReducer } from "react";
import { hyperliquidFunds, formatUSDC } from "../../wallets";
import type {
  ApprovalMode,
  CustodyMode,
  SolanaWallet,
  VenueAccountPublic,
  WalletBalanceResult,
  WalletConnections,
  WalletPolicy,
  WalletRole,
  WalletRemovalPreflight,
} from "../../wallets";
import type {
  ActionIconKind,
  ActionStatusTone,
} from "../../pages/mine/mine-trading-ux";

export const SYSTEM_PROGRAM_ID = "11111111111111111111111111111111";
export const COMPUTE_PROGRAM_ID = "ComputeBudget111111111111111111111111111111";
export const TOKEN_PROGRAM_ID = "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA";
export const TOKEN_2022_PROGRAM_ID =
  "TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb";
export const ATA_PROGRAM_ID = "ATokenGPvbdGVxr1b2hvZbsiqW5xWH25efTNsLJA8knL";
export const JUPITER_V6_PROGRAM_ID =
  "JUP6LkbZbjS1jKKwapdHNy74zcZ3tLUZoi5QNyVTaV4";
export const CORE_SOLANA_PROGRAMS = [
  SYSTEM_PROGRAM_ID,
  COMPUTE_PROGRAM_ID,
  TOKEN_PROGRAM_ID,
  TOKEN_2022_PROGRAM_ID,
  ATA_PROGRAM_ID,
] as const;

export const TRADING_DEFAULT_OPERATIONS = [
  "solana.nativeTransfer",
  "solana.splTransferChecked",
  "jupiter.swap",
  "jupiter.trigger",
  "jupiter.triggerV1",
  "jupiter.recurringV1",
  "trade.order",
] as const;

export const AGENT_DEFAULT_OPERATIONS = [
  "jupiter.swap",
  "jupiter.trigger",
  "jupiter.triggerV1",
  "jupiter.recurringV1",
  "trade.order",
] as const;

export const TRADING_DEFAULT_PROGRAMS = [
  ...CORE_SOLANA_PROGRAMS,
  JUPITER_V6_PROGRAM_ID,
] as const;

export const AGENT_DEFAULT_PROGRAMS = [
  ...CORE_SOLANA_PROGRAMS,
  JUPITER_V6_PROGRAM_ID,
] as const;

export function defaultLimitsForRole(role: WalletRole): {
  perTxSol: string;
  dailySol: string;
} {
  switch (role) {
    case "trading":
      return { perTxSol: "5", dailySol: "25" };
    case "agent":
      return { perTxSol: "0.25", dailySol: "1" };
    case "mining":
      return { perTxSol: "0.5", dailySol: "5" };
    default:
      return { perTxSol: "0", dailySol: "0" };
  }
}

export type RpcClusterChoice = "mainnet-beta" | "devnet";
export type RpcProviderChoice = "helius" | "public" | "custom";

export interface RpcFieldState {
  cluster: RpcClusterChoice;
  provider: RpcProviderChoice;
  heliusInput: string;
  customUrl: string;
  backupUrl?: string;
  removeBackup?: boolean;
}

export function defaultRpcState(
  cluster: RpcClusterChoice = "mainnet-beta",
  provider: RpcProviderChoice = "custom",
): RpcFieldState {
  return { cluster, provider, heliusInput: "", customUrl: "" };
}

export function clearRpcSecrets(state: RpcFieldState): RpcFieldState {
  return defaultRpcState(state.cluster, state.provider);
}

export function rpcBackupError(
  state: RpcFieldState,
  existing?: string,
  savedPrimary?: string,
): string | null {
  const backup = state.backupUrl?.trim();
  if (!backup)
    return existing && !state.removeBackup
      ? "Re-enter the backup URL or confirm removal."
      : null;
  const primary = resolveRpcUrl(state) || savedPrimary || "";
  try {
    const url = new URL(backup);
    if (
      !["http:", "https:"].includes(url.protocol) ||
      url.username ||
      url.password
    )
      return "Enter a valid backup RPC URL.";
    if (url.origin === new URL(primary).origin)
      return "Use a different host for the backup RPC.";
    const network = detectClusterFromUrl(new URL(primary).hostname);
    const other = detectClusterFromUrl(url.hostname);
    if (network && other && network !== other)
      return "Both RPCs must use the same network.";
  } catch {
    return "Check both RPC URLs.";
  }
  return null;
}

export function normalizeClusterChoice(cluster?: string): RpcClusterChoice {
  return (cluster ?? "").toLowerCase().trim() === "devnet"
    ? "devnet"
    : "mainnet-beta";
}

export function detectClusterFromUrl(url: string): RpcClusterChoice | null {
  const lower = url.trim().toLowerCase();
  if (!lower) return null;
  if (lower.includes("devnet")) {
    return "devnet";
  }
  if (lower.includes("mainnet")) {
    return "mainnet-beta";
  }
  return null;
}

export function resolveRpcUrl(state: RpcFieldState): string {
  if (state.provider === "public") {
    return state.cluster === "devnet"
      ? "https://api.devnet.solana.com"
      : "https://api.mainnet-beta.solana.com";
  }
  if (state.provider === "helius") {
    const raw = state.heliusInput.trim();
    if (!raw) return "";
    if (/^https?:\/\//i.test(raw)) {
      return raw;
    }
    const host =
      state.cluster === "devnet"
        ? "devnet.helius-rpc.com"
        : "mainnet.helius-rpc.com";
    return `https://${host}/?api-key=${encodeURIComponent(raw)}`;
  }
  return state.customUrl.trim();
}

export function validateRpcClusterMatch(
  url: string,
  expectedCluster: RpcClusterChoice,
): string | null {
  const detected = detectClusterFromUrl(url);
  if (!detected || detected === expectedCluster) return null;
  const expectedName =
    expectedCluster === "devnet" ? "Solana Devnet" : "Solana Mainnet";
  const gotName = detected === "devnet" ? "Devnet" : "Mainnet";
  return `This wallet uses ${expectedName}. Paste a ${expectedCluster === "devnet" ? "Devnet" : "Mainnet"} RPC URL or API key (detected ${gotName}).`;
}

export function formatSolFromLamports(raw?: string): string {
  const n = Number(raw || "0");
  if (!Number.isFinite(n) || n <= 0) return "0";
  return (n / 1e9).toFixed(4).replace(/\.?0+$/, "");
}

export function formatSignedSolFromLamports(raw?: string): string {
  const n = Number(raw || "0");
  if (!Number.isFinite(n) || n === 0) return "0 SOL";
  const sign = n > 0 ? "+" : "-";
  const abs = Math.abs(n) / 1e9;
  const formatted = abs >= 1 ? abs.toFixed(4) : abs.toFixed(6);
  return `${sign}${formatted.replace(/\.?0+$/, "")} SOL`;
}

// Missing settlement must not be presented as a break-even fill.
export function fillAmount(raw?: string): number {
  return raw && /^[+-]?(?:\d+\.?\d*|\.\d+)$/.test(raw.trim())
    ? Number(raw)
    : Number.NaN;
}

// Lighter can omit the realized amount on the opening side of a trade.
export function reportedFillTotal(values: readonly number[]): number {
  const reported = values.filter(Number.isFinite);
  return reported.length
    ? reported.reduce((total, value) => total + value, 0)
    : NaN;
}

const dollars = new Intl.NumberFormat("en-US", {
  minimumFractionDigits: 2,
  maximumFractionDigits: 8,
});
const fractionalDollars = new Intl.NumberFormat("en-US", {
  minimumFractionDigits: 6,
  maximumFractionDigits: 8,
});
export function formatFillUsd(value: number): string {
  if (!Number.isFinite(value)) return "—";
  const abs = Math.abs(value);
  if (abs === 0) return "$0.00";
  const amount = (abs < 1 ? fractionalDollars : dollars).format(abs);
  return (value < 0 ? "-$" : "$") + amount;
}

export function formatUsdValue(v?: number | null): string {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) return "";
  if (v >= 1000) {
    return `$${v.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
  }
  if (v >= 1) return `$${v.toFixed(2)}`;
  if (v >= 0.01) return `$${v.toFixed(3)}`;
  return `$${v.toFixed(4)}`;
}

export function formatCompactUsd(v?: number | null): string {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) return "";
  if (v >= 1_000_000_000) return `$${(v / 1_000_000_000).toFixed(2)}B`;
  if (v >= 1_000_000) return `$${(v / 1_000_000).toFixed(2)}M`;
  if (v >= 1_000) return `$${(v / 1_000).toFixed(1)}K`;
  return `$${v.toFixed(0)}`;
}

export function formatPctChange(v?: number | null): string {
  if (typeof v !== "number" || !Number.isFinite(v)) return "";
  const sign = v > 0 ? "+" : "";
  return `${sign}${v.toFixed(1)}%`;
}

export function formatReadableAmount(
  raw: string | number | undefined | null,
  maxDecimals = 3,
): string {
  if (raw === undefined || raw === null) return "0";
  const cleaned = typeof raw === "number" ? String(raw) : String(raw).trim();
  if (!cleaned) return "0";
  const n = Number(cleaned.replace(/,/g, ""));
  if (!Number.isFinite(n)) return cleaned;
  if (n === 0) return "0";
  const abs = Math.abs(n);
  let decimals = maxDecimals;
  if (abs >= 1000) decimals = Math.min(2, maxDecimals);
  else if (abs < 0.001 && abs > 0) decimals = Math.max(4, maxDecimals);
  const formatted = n.toLocaleString(undefined, {
    minimumFractionDigits: 0,
    maximumFractionDigits: decimals,
  });
  return formatted;
}

export function dailyCapUsagePct(w: SolanaWallet): number {
  const cap = Number(
    (w.role === "mining" && w.policy.mining?.maxDailySolLamports) ||
      w.policy.solCap.maxDailyRaw ||
      "0",
  );
  if (!Number.isFinite(cap) || cap <= 0) return 0;
  const spent = Number(w.dailySpentLamports || "0");
  if (!Number.isFinite(spent) || spent <= 0) return 0;
  return Math.min(100, (spent / cap) * 100);
}

function solanaLink(
  kind: "account" | "tx" | "token",
  value: string,
  cluster = "",
) {
  const network = cluster.toLowerCase();
  const id = encodeURIComponent(value);
  if (network === "testnet") {
    const path = kind === "tx" ? "tx" : "address";
    return `https://explorer.solana.com/${path}/${id}?cluster=testnet`;
  }
  return `https://solscan.io/${kind}/${id}${network === "devnet" ? "?cluster=devnet" : ""}`;
}

export function solscanTxUrl(signature: string, cluster?: string) {
  return solanaLink("tx", signature, cluster);
}

export function solscanTokenUrl(mint: string, cluster?: string) {
  return solanaLink("token", mint, cluster);
}

export function solscanAddressUrl(address: string, cluster?: string) {
  return solanaLink("account", address, cluster);
}

const explorers: Partial<Record<number, string>> = {
  1: "etherscan.io",
  42161: "arbiscan.io",
  8453: "basescan.org",
  10: "optimistic.etherscan.io",
  137: "polygonscan.com",
  80002: "amoy.polygonscan.com",
  11155111: "sepolia.etherscan.io",
  421614: "sepolia.arbiscan.io",
  84532: "sepolia.basescan.org",
};
export function evmExplorerUrl(
  chain: number,
  kind: "address" | "tx" | "token",
  value: string,
) {
  const host = explorers[chain];
  return host && value
    ? `https://${host}/${kind}/${encodeURIComponent(value)}`
    : undefined;
}

export function lighterExplorerUrl(address: string, network?: string) {
  // No verified public Testnet account deep link.
  if (network?.toLowerCase() === "mainnet" && address)
    return `https://app.lighter.xyz/explorer/accounts/${encodeURIComponent(address)}`;
}

export function formatLedgerAssetAmount(
  asset: string,
  amountRaw: string,
): string {
  const raw = Number(amountRaw || "0");
  if (!Number.isFinite(raw) || raw <= 0) return "";
  if (!asset || asset === "solana:native") {
    return `${formatSolFromLamports(amountRaw)} SOL`;
  }
  if (asset.startsWith("solana:spl:")) {
    const mint = asset.slice("solana:spl:".length);
    return `${shortAddress(mint, 4, 4)}`;
  }
  return asset;
}

export function solToLamportsString(solText: string): string {
  const n = Number(solText);
  if (!Number.isFinite(n) || n <= 0) return "0";
  return String(Math.round(n * 1e9));
}

export function shortAddress(pk: string, head = 6, tail = 6): string {
  if (!pk || pk.length <= head + tail + 3) return pk;
  return `${pk.slice(0, head)}…${pk.slice(-tail)}`;
}

export function roleLabel(role: WalletRole): string {
  switch (role) {
    case "mining":
      return "Mining";
    case "trading":
      return "Trading";
    case "agent":
      return "Automation";
    case "vault":
      return "Vault";
    case "watch":
      return "Watch";
    default:
      return role;
  }
}

export function rolePlaceholderName(role: WalletRole): string {
  switch (role) {
    case "mining":
      return "My Mining Wallet";
    case "trading":
      return "Main Trading Wallet";
    case "agent":
      return "AI Trading Wallet";
    case "vault":
      return "Cold Vault";
    case "watch":
      return "Watch Wallet";
  }
}

export function custodyLabel(custody: CustodyMode): string {
  switch (custody) {
    case "hardware_standard":
      return "Hardware wallet";
    case "watch_only":
      return "Watch only";
    default:
      return "Fased wallet";
  }
}

export function rpcProviderLabel(host?: string): string {
  const clean = (host ?? "").trim();
  if (!clean) return "Not configured";
  return clean.replace(/^https?:\/\//i, "").replace(/\/.*$/, "");
}

export function isPublicSolanaRpc(host?: string): boolean {
  const h = rpcProviderLabel(host).toLowerCase();
  return h === "api.mainnet-beta.solana.com" || h === "api.devnet.solana.com";
}

export function formatEndpointUrl(host?: string): string {
  const raw = (host ?? "").trim();
  if (!raw) return "—";
  if (/^https?:\/\//i.test(raw)) return raw;
  const isLoopback = /^(127\.0\.0\.1|localhost|\[::1\])(?::\d+)?(?:\/|$)/i.test(
    raw,
  );
  return `${isLoopback ? "http" : "https"}://${raw}`;
}

export function approvalModeLabel(
  mode: ApprovalMode,
  role?: WalletRole,
): string {
  switch (mode) {
    case "manual_review":
      return "Manual";
    case "semi_auto":
      return role === "mining" ? "Auto-claim" : "Hybrid";
    case "bounded_auto":
      return "Auto";
  }
}

export function reviewStatusLabel(
  status: string,
  simulationOk: boolean,
): string {
  if (!simulationOk) return "Simulation failed";
  switch (status.toLowerCase()) {
    case "prepared":
      return "Waiting for approval";
    case "executed":
      return "Approved";
    case "cancelled":
      return "Cancelled";
    case "expired":
      return "Expired";
    default:
      return status;
  }
}

export function ledgerStateLabel(state: string): string {
  switch (state.toLowerCase()) {
    case "reserved":
      return "Preparing";
    case "broadcast":
      return "Submitted";
    case "confirmed":
      return "Confirmed";
    case "failed":
      return "Failed";
    case "unknown":
      return "Pending check";
    default:
      return state;
  }
}

export function operationLabel(op: string): string {
  switch (op) {
    case "solana.nativeTransfer":
      return "Send SOL";
    case "solana.splTransferChecked":
      return "Send Token";
    case "jupiter.swap":
      return "Swap";
    case "jupiter.trigger":
    case "jupiter.triggerV1":
      return "Limit Order";
    case "jupiter.recurringV1":
      return "Recurring DCA";
    case "trade.order":
      return "Trade";
    case "mining.wen.commit":
      return "Mine Round";
    case "mining.wen.reveal":
      return "Reveal";
    case "mining.wen.claim":
    case "mining.wen.claim_sat":
    case "mining.wen.claim_sat_batch":
    case "mining.wen.claim_btc":
    case "mining.wen.claim_btc_batch":
      return "Claim Rewards";
    case "mining.wen.stake":
      return "Stake WENSAT";
    case "mining.wen.activate_stake":
      return "Activate Stake";
    case "mining.wen.unstake":
      return "Unstake";
    case "mining.wen.claim_staking":
      return "Claim Staking";
    case "mining.wen.session":
      return "Mining Session";
    default:
      return op;
  }
}

export function auditActionLabel(action: string): string {
  switch (action) {
    case "wallet_created":
      return "Wallet created";
    case "wallet_restored":
      return "Wallet restored";
    case "wallet_deleted":
      return "Wallet removed";
    case "wallet_frozen":
      return "Wallet frozen";
    case "wallet_unfrozen":
      return "Wallet unfrozen";
    case "policy_updated":
    case "policy_tightened":
      return "Limits updated";
    case "connections_updated":
      return "Connections updated";
    case "rpc_updated":
      return "RPC updated";
    case "backup_exported":
      return "Backup downloaded";
    case "review_executed":
      return "Transaction sent";
    default:
      return action.replace(/_/g, " ");
  }
}

export function miningSetupMessage(wallet: SolanaWallet): string {
  if (
    !wallet.rpc.configured ||
    !["devnet", "mainnet-beta"].includes(wallet.rpc.cluster ?? "") ||
    (wallet.policy.mining &&
      wallet.policy.mining.cluster !== wallet.rpc.cluster)
  )
    return "Choose a verified RPC matching the mining network";
  if (wallet.rpc.cluster === "mainnet-beta")
    return "Mainnet mining requires a verified deployment and owner approval";
  return "Configure Devnet mining permissions and limits";
}

export function isMiningWalletReady(wallet: SolanaWallet): boolean {
  if (wallet.role !== "mining") return false;
  const mp = wallet.policy.mining;
  return Boolean(
    wallet.custody === "native_signer" &&
    wallet.rpc.configured &&
    !wallet.policy.archived &&
    !wallet.policy.frozen &&
    !wallet.policy.draining &&
    mp &&
    mp.cluster === wallet.rpc.cluster &&
    (mp.cluster === "devnet" ||
      (mp.cluster === "mainnet-beta" &&
        mp.allowMainnet &&
        mp.programId &&
        mp.ledgerId &&
        mp.expectedElfSha256)) &&
    Number(mp.maxSolPerRoundLamports || "0") > 0 &&
    Number(mp.maxDailySolLamports || "0") > 0 &&
    wallet.policy.operations.includes("mining.wen.commit"),
  );
}

export function isTradingWalletReady(wallet: SolanaWallet): boolean {
  if (wallet.role !== "trading" && wallet.role !== "agent") return false;
  return (
    (wallet.connections.allowTradeManual ||
      wallet.connections.allowTradeBots) &&
    wallet.policy.operations.length > 0 &&
    Number(wallet.policy.solCap.maxDailyRaw || "0") > 0
  );
}

export function buildTradingActivationPolicy(
  wallet: SolanaWallet,
  perTxSol?: string,
  dailySol?: string,
): WalletPolicy {
  const defaults = defaultLimitsForRole(wallet.role);
  const effPerTx = perTxSol?.trim() || defaults.perTxSol || "5";
  const effDaily = dailySol?.trim() || defaults.dailySol || "25";
  const maxPerTxRaw = solToLamportsString(effPerTx);
  const maxDailyRaw = solToLamportsString(effDaily);
  const isHot = wallet.role !== "vault" && wallet.role !== "watch";
  const isAgent = wallet.role === "agent";
  return {
    ...wallet.policy,
    approvalMode: isHot ? "bounded_auto" : wallet.policy.approvalMode,
    autoApproveMaxUsd: 0,
    autoConfirmManual: isHot ? true : wallet.policy.autoConfirmManual,
    operations: isAgent
      ? [...AGENT_DEFAULT_OPERATIONS]
      : [...TRADING_DEFAULT_OPERATIONS],
    programs: isAgent
      ? [...AGENT_DEFAULT_PROGRAMS]
      : [...TRADING_DEFAULT_PROGRAMS],
    allowAnySwapToken: true,
    allowBridgeDeposits: isHot && !isAgent,
    allowOwnerAnyDestination: true,
    allowOwnerCapOverride: true,
    minReserveLamports: "0",
    maxDailyUsd: 0,
    maxWeeklyUsd: 0,
    dailyLossCapUsd: 0,
    maxSlippageBps: Math.max(2500, wallet.policy.maxSlippageBps || 0),
    blockFreezeAuthority: false,
    solCap: {
      ...wallet.policy.solCap,
      maxPerTxRaw,
      maxDailyRaw,
    },
  };
}

export function buildTradingActivationConnections(
  wallet: SolanaWallet,
): WalletConnections {
  return {
    ...wallet.connections,
    allowTradeManual: true,
    allowTradeBots:
      wallet.role === "agent" ? true : wallet.connections.allowTradeBots,
    allowedVenues: ["solana"],
  };
}

export function resolveRecipientLabel(
  dest: string,
  wallets: SolanaWallet[],
): string {
  if (!dest) return "";
  if (dest.startsWith("@wallet:")) {
    const match = wallets.find((w) => w.handle === dest);
    if (match) return match.name;
  }
  const byPk = wallets.find((w) => w.publicKey === dest);
  if (byPk) return byPk.name;
  return shortAddress(dest, 6, 6);
}

// ---------------------------------------------------------------------------
// Zero-dependency ISO/IEC 18004 QR Code encoder (Version 3-L / 4-L, Byte mode)
// Supports all Solana Base58 addresses (32..44 ASCII chars, capacity up to 78)
// ---------------------------------------------------------------------------

const QR_GF_EXP = new Uint8Array(512);
const QR_GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    QR_GF_EXP[i] = x;
    QR_GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) QR_GF_EXP[i] = QR_GF_EXP[i - 255];
})();

function qrGfMul(a: number, b: number): number {
  if (a === 0 || b === 0) return 0;
  return QR_GF_EXP[QR_GF_LOG[a] + QR_GF_LOG[b]];
}

function qrRsGenerator(ecLen: number): Uint8Array {
  let poly: number[] = [1];
  for (let i = 0; i < ecLen; i++) {
    const next = new Array<number>(poly.length + 1).fill(0);
    const factor = QR_GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= qrGfMul(poly[j], factor);
    }
    poly = next;
  }
  return Uint8Array.from(poly);
}

function qrRsRemainder(data: Uint8Array, ecLen: number): Uint8Array {
  const gen = qrRsGenerator(ecLen);
  const res = new Uint8Array(ecLen);
  for (const byte of data) {
    const factor = byte ^ res[0];
    res.copyWithin(0, 1);
    res[ecLen - 1] = 0;
    for (let j = 0; j < ecLen; j++) {
      res[j] ^= qrGfMul(gen[j + 1], factor);
    }
  }
  return res;
}

function qrPlaceFinder(
  grid: Int8Array,
  reserved: Uint8Array,
  size: number,
  top: number,
  left: number,
) {
  for (let dr = -1; dr <= 7; dr++) {
    for (let dc = -1; dc <= 7; dc++) {
      const r = top + dr;
      const c = left + dc;
      if (r < 0 || r >= size || c < 0 || c >= size) continue;
      const idx = r * size + c;
      reserved[idx] = 1;
      const inOuter =
        dr >= 0 &&
        dr <= 6 &&
        dc >= 0 &&
        dc <= 6 &&
        (dr === 0 || dr === 6 || dc === 0 || dc === 6);
      const inInner = dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4;
      grid[idx] = inOuter || inInner ? 1 : 0;
    }
  }
}

function qrPlaceAlignment(
  grid: Int8Array,
  reserved: Uint8Array,
  size: number,
  centerR: number,
  centerC: number,
) {
  for (let dr = -2; dr <= 2; dr++) {
    for (let dc = -2; dc <= 2; dc++) {
      const idx = (centerR + dr) * size + (centerC + dc);
      reserved[idx] = 1;
      const d = Math.max(Math.abs(dr), Math.abs(dc));
      grid[idx] = d === 2 || d === 0 ? 1 : 0;
    }
  }
}

export function encodeQrMatrix(text: string): {
  size: number;
  modules: boolean[];
} {
  const bytes = new TextEncoder().encode(text);
  // Version 3-L (size 29, 55 data codewords, 15 EC codewords, max 53 byte payload)
  // Version 4-L (size 33, 80 data codewords, 20 EC codewords, max 78 byte payload)
  const useV4 = bytes.length > 53;
  const size = useV4 ? 33 : 29;
  const dataCodewords = useV4 ? 80 : 55;
  const ecCodewords = useV4 ? 20 : 15;
  const alignPos = useV4 ? 26 : 22;

  // Build bit stream: Mode 0100 (Byte) + 8-bit length + payload + terminator + padding
  const bits: number[] = [];
  const pushBits = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1);
  };
  pushBits(0b0100, 4);
  pushBits(bytes.length, 8);
  for (const b of bytes) pushBits(b, 8);
  const maxBits = dataCodewords * 8;
  for (let i = 0; i < 4 && bits.length < maxBits; i++) bits.push(0);
  while (bits.length % 8 !== 0) bits.push(0);

  const data = new Uint8Array(dataCodewords);
  for (let i = 0; i < bits.length / 8 && i < dataCodewords; i++) {
    let v = 0;
    for (let j = 0; j < 8; j++) v = (v << 1) | bits[i * 8 + j];
    data[i] = v;
  }
  const padBytes = [0xec, 0x11];
  for (let i = bits.length / 8, p = 0; i < dataCodewords; i++, p ^= 1) {
    data[i] = padBytes[p];
  }

  const ec = qrRsRemainder(data, ecCodewords);
  const codewords = new Uint8Array(dataCodewords + ecCodewords);
  codewords.set(data, 0);
  codewords.set(ec, dataCodewords);

  const grid = new Int8Array(size * size);
  const reserved = new Uint8Array(size * size);

  qrPlaceFinder(grid, reserved, size, 0, 0);
  qrPlaceFinder(grid, reserved, size, 0, size - 7);
  qrPlaceFinder(grid, reserved, size, size - 7, 0);
  qrPlaceAlignment(grid, reserved, size, alignPos, alignPos);

  // Timing patterns
  for (let i = 8; i < size - 8; i++) {
    const bit = i % 2 === 0 ? 1 : 0;
    if (!reserved[6 * size + i]) {
      reserved[6 * size + i] = 1;
      grid[6 * size + i] = bit;
    }
    if (!reserved[i * size + 6]) {
      reserved[i * size + 6] = 1;
      grid[i * size + 6] = bit;
    }
  }

  // Dark module & format areas
  reserved[(size - 8) * size + 8] = 1;
  grid[(size - 8) * size + 8] = 1;
  for (let i = 0; i < 9; i++) {
    reserved[8 * size + i] = 1;
    reserved[i * size + 8] = 1;
  }
  for (let i = 0; i < 8; i++) {
    reserved[8 * size + (size - 1 - i)] = 1;
    reserved[(size - 1 - i) * size + 8] = 1;
  }

  // Place data bits with mask 0 ((row + col) % 2 === 0)
  let bitIdx = 0;
  const totalBits = codewords.length * 8;
  let upward = true;
  for (let col = size - 1; col >= 1; col -= 2) {
    if (col === 6) col--;
    for (let step = 0; step < size; step++) {
      const row = upward ? size - 1 - step : step;
      for (let dx = 0; dx < 2; dx++) {
        const c = col - dx;
        const idx = row * size + c;
        if (reserved[idx]) continue;
        let bit = 0;
        if (bitIdx < totalBits) {
          bit = (codewords[bitIdx >>> 3] >>> (7 - (bitIdx & 7))) & 1;
          bitIdx++;
        }
        if ((row + c) % 2 === 0) bit ^= 1;
        grid[idx] = bit;
      }
    }
    upward = !upward;
  }

  // Format string for EC level L (01) + Mask 0 (000) -> 0b111011111000100 (0x77c4)
  const formatBits = 0x77c4;
  const fmtBit = (pos: number) => (formatBits >>> pos) & 1;
  const topLeftCoords: [number, number][] = [
    [8, 0],
    [8, 1],
    [8, 2],
    [8, 3],
    [8, 4],
    [8, 5],
    [8, 7],
    [8, 8],
    [7, 8],
    [5, 8],
    [4, 8],
    [3, 8],
    [2, 8],
    [1, 8],
    [0, 8],
  ];
  for (let i = 0; i < 15; i++) {
    const bit = fmtBit(14 - i);
    const [r, c] = topLeftCoords[i];
    grid[r * size + c] = bit;
  }
  for (let i = 0; i < 7; i++) {
    grid[(size - 1 - i) * size + 8] = fmtBit(14 - i);
  }
  for (let i = 0; i < 8; i++) {
    grid[8 * size + (size - 8 + i)] = fmtBit(7 - i);
  }

  return {
    size,
    modules: Array.from(grid, (v) => v === 1),
  };
}

export interface WalletStatusBadgeInfo {
  label: string;
  tone: "ok" | "warn" | "danger" | "muted";
  reason?: string;
}

export function walletStatusBadge(
  w: SolanaWallet,
  vaultLocked = false,
  opts?: {
    balance?: { lamports?: string; solLamports?: string } | null;
    balanceError?: string | null;
  },
): WalletStatusBadgeInfo {
  if (w.policy.archived) {
    return {
      label: "Archived",
      tone: "muted",
      reason: "Wallet is archived and hidden from execution",
    };
  }
  if (w.policy.frozen) {
    return {
      label: "Frozen",
      tone: "danger",
      reason:
        w.policy.freezeReason?.trim() ||
        "Emergency freeze active — all transfers blocked",
    };
  }
  if (w.policy.draining) {
    return {
      label: "Draining",
      tone: "warn",
      reason: "Wallet is draining funds before retirement",
    };
  }
  if (w.custody === "watch_only") {
    return {
      label: "Read-Only",
      tone: "muted",
      reason: "Watch-only address — no private key stored",
    };
  }
  if (w.custody === "hardware_standard") {
    return {
      label: "Hardware",
      tone: "muted",
      reason: "External hardware / manual signature wallet",
    };
  }
  if (vaultLocked) {
    return {
      label: "Vault Locked",
      tone: "warn",
      reason: "Unlock local custody vault to sign transactions",
    };
  }
  const dailyCap = Number(
    (w.role === "mining" && w.policy.mining?.maxDailySolLamports) ||
      w.policy.solCap.maxDailyRaw ||
      "0",
  );
  const capPct = dailyCapUsagePct(w);
  if (dailyCap > 0 && capPct >= 100) {
    return {
      label: "Cap reached",
      tone: "warn",
      reason: "Daily spend cap reached (100%)",
    };
  }
  if (opts?.balanceError) {
    return { label: "RPC error", tone: "danger", reason: opts.balanceError };
  }
  if (w.role === "mining" && !isMiningWalletReady(w)) {
    return {
      label: "Setup needed",
      tone: "warn",
      reason: miningSetupMessage(w),
    };
  }
  if (w.role === "vault" || w.policy.approvalMode === "manual_review") {
    return {
      label: "Manual",
      tone: "muted",
      reason: "Cold storage — owner confirmation required for every send",
    };
  }
  return {
    label: "Active",
    tone: "ok",
    reason:
      capPct >= 80
        ? `Ready · ${capPct.toFixed(0)}% of daily spend cap used`
        : "Ready to use",
  };
}

export function walletActivityVisual(
  kind: "review" | "ledger" | "onchain" | "audit",
  opOrDir: string,
  status: string,
): { icon: ActionIconKind; tone: ActionStatusTone } {
  const st = status.toLowerCase();
  const op = opOrDir.toLowerCase();
  if (st === "failed" || st === "expired" || st === "false") {
    return { icon: "fail", tone: "fail" };
  }
  if (st === "cancelled" || op.includes("stop") || op.includes("frozen")) {
    return { icon: "session-stop", tone: "stop" };
  }
  if (kind === "audit") {
    return { icon: op.includes("freeze") ? "alert" : "ok", tone: "info" };
  }
  if (kind === "review" && st === "prepared") {
    return { icon: "scheduled", tone: "warn" };
  }
  if (op.includes("claim")) {
    return { icon: "claim", tone: "claim" };
  }
  if (op.includes("unstake")) {
    return { icon: "unstake", tone: "warn" };
  }
  if (op.includes("stake")) {
    return { icon: "stake", tone: "ok" };
  }
  if (op.includes("reveal")) {
    return { icon: "reveal", tone: "info" };
  }
  if (op.includes("commit")) {
    return { icon: "commit", tone: "info" };
  }
  if (op === "in" || op.includes("receive")) {
    return { icon: "claim", tone: "ok" };
  }
  if (op === "swap") {
    return { icon: "session-deposit", tone: "info" };
  }
  return {
    icon: "ok",
    tone: st === "confirmed" || st === "executed" ? "ok" : "info",
  };
}

export function canRemoveWallet(
  wallet: Pick<SolanaWallet, "id" | "custody">,
  check: Pick<
    WalletRemovalPreflight,
    | "walletId"
    | "canDelete"
    | "canArchive"
    | "balanceVerified"
    | "recoveryExported"
    | "removalDigest"
  > | null,
  ack: { backupConfirmed: boolean; ackFundedDelete: boolean },
): boolean {
  if (!check || check.walletId !== wallet.id || !check.canArchive) return false;
  if (wallet.custody !== "native_signer") return check.canDelete;
  return Boolean(
    check.balanceVerified &&
    check.recoveryExported &&
    check.removalDigest &&
    ack.backupConfirmed &&
    (check.canDelete || ack.ackFundedDelete),
  );
}

const balanceLifetime = 120_000;
export function balanceTimestamp(at?: number) {
  return at && Number.isFinite(at) && at > 0 ? (at < 1e12 ? at * 1000 : at) : 0;
}

// Invalidate memoized reads at the next expiry, even when a feed goes quiet.
// This clock never refreshes a receipt or initiates network work.
type TimedAccount = Pick<VenueAccountPublic, "balanceFetchedAt">;
type ClockInput = TimedAccount | TimedAccount[] | null | undefined;
export function nextBalanceExpiry(input: ClockInput, now: number) {
  let next = Infinity;
  for (const a of Array.isArray(input) ? input : input ? [input] : []) {
    const at = balanceTimestamp(a.balanceFetchedAt);
    if (at <= now && at + balanceLifetime >= now)
      next = Math.min(next, at + balanceLifetime + 1);
  }
  return next;
}
export function useVenueClock(input: ClockInput) {
  const [tick, expire] = useReducer((n: number) => n + 1, 0);
  const now = useMemo(() => Date.now(), [input, tick]);
  useEffect(() => {
    const next = nextBalanceExpiry(input, now);
    if (!Number.isFinite(next)) return;
    const timer = setTimeout(expire, Math.max(1, next - Date.now()));
    return () => clearTimeout(timer);
  }, [input, now]);
  return now;
}

// A shared USDC balance is a display unit, never additional NAV, order
// capacity or withdrawal authority. Missing and zero are distinct.
export function venueBalance(
  a: Pick<
    VenueAccountPublic,
    | "venue"
    | "accountMode"
    | "spotBalances"
    | "balanceFetchedAt"
    | "lastTestedAt"
    | "lastConnectionOk"
    | "accountValueUsd"
    | "withdrawableUsd"
    | "marginUsedUsd"
    | "crossMaintenanceMarginUsedUsd"
  >,
  now: number,
) {
  const at = balanceTimestamp(a.balanceFetchedAt);
  const ageMs = at ? now - at : undefined;
  const status =
    a.lastTestedAt && a.lastConnectionOk === false
      ? "failed"
      : ageMs === undefined || ageMs < 0
        ? "unknown"
        : ageMs > balanceLifetime
          ? "stale"
          : "current";
  const amount = (v?: number) =>
    status === "current" && Number.isFinite(v) ? v : undefined;
  const equity = amount(a.accountValueUsd),
    available = amount(a.withdrawableUsd);
  const funds =
    a.venue === "hyperliquid"
      ? hyperliquidFunds(
          status === "current" ? a : { accountMode: a.accountMode },
        )
      : null;
  const margin = amount(a.marginUsedUsd),
    maintenance = amount(a.crossMaintenanceMarginUsedUsd);
  return {
    source: a.venue,
    ageMs,
    status,
    equity,
    available,
    funds,
    margin,
    maintenance,
    marginLabel: formatFillUsd(margin ?? NaN),
    maintenanceLabel: formatFillUsd(maintenance ?? NaN),
    label: funds?.shared
      ? formatUSDC(funds.total)
      : formatFillUsd(equity ?? NaN),
    availableLabel: formatFillUsd(available ?? NaN),
  };
}

export function useVenueBalance(account?: VenueAccountPublic | null) {
  const now = useVenueClock(account);
  return useMemo(
    () => (account ? venueBalance(account, now) : null),
    [account, now],
  );
}

type HoldingAccount = Pick<
  VenueAccountPublic,
  | "id"
  | "network"
  | "venue"
  | "hasCredentials"
  | "vaultAddress"
  | "mainAddress"
  | "lighterAccountIndex"
  | "accountValueUsd"
  | "withdrawableUsd"
  | "openPositions"
  | "balanceFetchedAt"
  | "lastConnectionOk"
  | "lastTestedAt"
>;
type HoldingWallet = Pick<SolanaWallet, "id" | "publicKey"> & {
  role: string;
  rpc?: { cluster?: string };
  policy?: { archived?: boolean };
};
type HoldingBalance = Pick<
  WalletBalanceResult,
  | "walletId"
  | "publicKey"
  | "cluster"
  | "totalUsd"
  | "solValueUsd"
  | "solPriceUsd"
  | "lamports"
  | "tokens"
>;

export function portfolioAccounts<T extends HoldingAccount>(
  venues: T[],
  observe?: (a: T) => void,
) {
  const missing: string[] = [];
  const unique = new Map<string, T>();
  const ties = new Map<T, T[]>();
  for (const a of venues) {
    observe?.(a);
    if (
      !a.hasCredentials ||
      (a.network !== "mainnet" && a.network !== "testnet")
    )
      continue;
    const ref =
      a.venue === "hyperliquid"
        ? (a.vaultAddress || a.mainAddress)?.trim().toLowerCase()
        : a.venue === "lighter" &&
            Number.isSafeInteger(a.lighterAccountIndex) &&
            Number(a.lighterAccountIndex) > 0
          ? String(a.lighterAccountIndex)
          : undefined;
    if (!ref) {
      missing.push(a.network);
      continue;
    }
    const key = [a.venue, a.network, ref].join("|");
    const prev = unique.get(key);
    const at = balanceTimestamp(a.balanceFetchedAt);
    const latest = balanceTimestamp(prev?.balanceFetchedAt);
    if (!prev || at > latest) {
      if (prev) ties.delete(prev);
      unique.set(key, a);
    } else if (at === latest) {
      const aliases = ties.get(prev);
      if (aliases) aliases.push(a);
      else ties.set(prev, [a]);
    }
  }
  return { unique, missing, ties };
}

// Reporting identities never merge grants. Choose one observation per account
// and keep unknown valuations visible instead of presenting a partial NAV.
export function portfolioHoldings<T extends HoldingAccount>(
  venues: T[],
  wallets: HoldingWallet[],
  balances: Record<string, HoldingBalance | undefined>,
  now = Date.now(),
) {
  const live: number[] = [];
  const test: number[] = [];
  const accounts: T[] = [];
  const readings = new Map<T, ReturnType<typeof venueBalance>>();
  const { unique, missing, ties } = portfolioAccounts(venues, (a) =>
    readings.set(a, venueBalance(a, now)),
  );
  for (const network of missing)
    (network === "mainnet" ? live : test).push(NaN);
  let available = missing.includes("mainnet") ? NaN : 0,
    livePositions = 0;

  for (const a of unique.values()) {
    const view = readings.get(a)!;
    // Equal timestamps establish no precedence. Keep the original rows
    // visible and withhold only the totals that cannot be reconciled.
    let value = view.equity ?? NaN;
    let free = view.available ?? NaN;
    for (const alias of ties.get(a) ?? []) {
      const other = readings.get(alias)!;
      if (other.equity !== view.equity) value = NaN;
      if (other.available !== view.available) free = NaN;
    }
    if (a.network === "mainnet") {
      live.push(value);
      available += free;
      livePositions += a.openPositions ?? 0;
      accounts.push(a);
    } else test.push(value);
  }
  const native = new Map<string, number>();
  const sol = new Map<string, { live: boolean; value: number }>();
  for (const w of wallets) {
    const cluster = w.rpc?.cluster;
    if (
      w.policy?.archived ||
      w.role === "watch" ||
      !w.publicKey ||
      !cluster ||
      !["mainnet-beta", "devnet", "testnet"].includes(cluster)
    )
      continue;
    const key = cluster + "|" + w.publicKey;
    const b = balances[w.id];
    const matches =
      b &&
      b.cluster === cluster &&
      b.walletId === w.id &&
      b.publicKey === w.publicKey;
    if (cluster === "mainnet-beta") {
      const amount =
        matches && /^\d+$/.test(b.lamports) ? Number(b.lamports) / 1e9 : NaN;
      if (!native.has(key) || Number.isFinite(amount)) native.set(key, amount);
    }
    const priced =
      matches &&
      (!b.lamports || b.lamports === "0" || (b.solPriceUsd ?? 0) > 0) &&
      !b.tokens?.some(
        (tok) => Number(tok.amountHuman) > 0 && !(Number(tok.valueUsd) > 0),
      );
    const value = priced
      ? (b.totalUsd ??
        (b.solValueUsd ?? (b.lamports === "0" ? 0 : NaN)) +
          (b.tokens ?? []).reduce(
            (total, token) => total + (token.valueUsd ?? 0),
            0,
          ))
      : NaN;
    if (!sol.has(key) || Number.isFinite(value))
      sol.set(key, { live: cluster === "mainnet-beta", value });
  }
  for (const v of sol.values()) (v.live ? live : test).push(v.value);
  function sum(rows: number[]) {
    return rows.length && rows.every(Number.isFinite)
      ? rows.reduce((x, y) => x + y, 0)
      : undefined;
  }
  return {
    live: sum(live),
    readings,
    livePositions,
    liveAvailable:
      accounts.length && Number.isFinite(available) ? available : undefined,
    liveSol: sum([...native.values()]),
    liveWalletCount: native.size,
    test: sum(test),
    accounts,
    hasLive: live.length > 0,
    hasTest: test.length > 0,
  };
}
