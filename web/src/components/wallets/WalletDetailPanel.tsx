import { useEffect, useRef, useState } from "react";
import {
  ArrowDownLeft,
  ArrowLeftRight,
  ArrowUpRight,
  Check,
  Copy,
  Download,
  ExternalLink,
  Globe2,
  KeyRound,
  LockKeyhole,
  Pencil,
  RefreshCw,
  X,
  Zap,
} from "../../icons";
import { handoffTaskDraftToTasks } from "../../tasks";
import type {
  AuditEntry,
  JupiterSwapQuoteResponse,
  LedgerEntry,
  MainnetLiveStatus,
  OnchainTxRecord,
  SolanaWallet,
  SweepPlan,
  WalletBalanceResult,
  WalletConnections,
  WalletPolicy,
  WalletRemovalPreflight,
  WalletReview,
  WalletRPCStatus,
} from "../../wallets";
import { SimulationDiffCard } from "./SimulationDiffCard";
import { SolanaSwapComposer } from "./SolanaSwapComposer";
import type { SendSwapMode } from "./SendSwapModal";
import type { WalletDetailTab } from "./useWalletActions";
import { WalletActivityTab } from "./WalletActivityTab";
import { WalletLimitsTab } from "./WalletLimitsTab";
import { WalletOverviewTab, type MiningDraft } from "./WalletOverviewTab";
import { WalletPortfolioTab } from "./WalletPortfolioTab";
import {
  custodyLabel,
  defaultLimitsForRole,
  formatReadableAmount,
  formatSolFromLamports,
  formatUsdValue,
  isMiningWalletReady,
  isPublicSolanaRpc,
  isTradingWalletReady,
  rpcProviderLabel,
  shortAddress,
  solscanAddressUrl,
  walletStatusBadge,
} from "./wallet-helpers";
import { WalletRoleIcon } from "./WalletRoleIcon";

export function WalletDetailPanel({
  selected,
  wallets,
  defaultRpc,
  selBalance,
  activeTab,
  setActiveTab,
  reviews,
  ledger,
  audit,
  history,
  agents,
  rawKeyExportAllowed,
  mainnetLive = null,
  vaultLocked = false,
  busy,
  copiedAddress,
  t,
  onEnableMainnetLive,
  onCopyAddress,
  onRefreshBalance,
  onRefreshHistory,
  onToggleFreeze,
  onOpenBackup,
  onOpenExportKey,
  onOpenReceive,
  onOpenSendModal,
  onOpenGlobalRpc,
  onSaveMining,
  onActivateMining,
  onActivateTrading,
  onSaveConnections,
  onSavePolicy,
  onSaveRpc,
  onResetToDefaultRpc,
  onPlanSweep,
  onPrepareSweep,
  onFetchRemovalPreflight,
  onDrainWallet,
  onArchiveWallet,
  onUnarchiveWallet,
  onDeleteWallet,
  onExecuteReview,
  onFetchSwapQuote,
  onPrepareSwap,
  onCheckStatus,
  onRenameWallet,
  onNavigate,
  onHandoffTradeToken,
  onInspectTokenMint,
  externalSwapOutputMint,
  onReclaimRent,
}: {
  selected: SolanaWallet;
  wallets: SolanaWallet[];
  defaultRpc: WalletRPCStatus | null;
  selBalance?: WalletBalanceResult;
  activeTab: WalletDetailTab;
  setActiveTab: (tab: WalletDetailTab) => void;
  reviews: WalletReview[];
  ledger: LedgerEntry[];
  audit: AuditEntry[];
  history: OnchainTxRecord[];
  agents: { id: string; name: string }[];
  rawKeyExportAllowed: boolean;
  mainnetLive?: MainnetLiveStatus | null;
  vaultLocked?: boolean;
  busy: boolean;
  copiedAddress: boolean;
  t: (key: string) => string;
  onEnableMainnetLive?: () => Promise<void>;
  onCopyAddress: () => Promise<void>;
  onRefreshBalance: (w: SolanaWallet) => Promise<void>;
  onRefreshHistory: (walletId: string) => Promise<void>;
  onToggleFreeze: () => Promise<void>;
  onOpenBackup: () => void;
  onOpenExportKey: () => void;
  onOpenReceive: () => void;
  onOpenSendModal: (mode: SendSwapMode, mint: string, decimals: string) => void;
  onOpenGlobalRpc: () => void;
  onSaveMining: (draft: MiningDraft) => Promise<void>;
  onActivateMining: () => Promise<void>;
  onActivateTrading: (perTx?: string, daily?: string) => Promise<void>;
  onSaveConnections: (next: WalletConnections) => Promise<void>;
  onSavePolicy: (pol: WalletPolicy) => Promise<void>;
  onSaveRpc: (primaryUrl: string, fallbackUrl: string) => Promise<boolean>;
  onResetToDefaultRpc: () => Promise<boolean>;
  onPlanSweep: () => Promise<SweepPlan | null>;
  onPrepareSweep: () => Promise<void>;
  onFetchRemovalPreflight?: (
    walletId: string,
  ) => Promise<WalletRemovalPreflight | null>;
  onDrainWallet?: (
    target: SolanaWallet,
  ) => Promise<WalletRemovalPreflight | null>;
  onArchiveWallet?: (target: SolanaWallet) => Promise<boolean>;
  onUnarchiveWallet?: (target: SolanaWallet) => Promise<boolean>;
  onDeleteWallet: (ackFundedDelete?: boolean) => Promise<void>;
  onExecuteReview: (rv: WalletReview) => Promise<boolean>;
  onFetchSwapQuote?: (req: {
    inputMint: string;
    outputMint: string;
    amountHuman: string;
    slippageBps: number;
    dynamicSlippage?: boolean;
    mevProtectMode?: "standard" | "jito_turbo" | "helius_sender";
    mevTipLamports?: number;
    maxPriorityFeeLamports?: string;
    fastSwap?: boolean;
    inputDecimals?: number;
    outputDecimals?: number;
  }) => Promise<JupiterSwapQuoteResponse | null>;
  onPrepareSwap?: (req: {
    inputMint: string;
    outputMint: string;
    amountHuman: string;
    slippageBps: number;
    dynamicSlippage?: boolean;
    mevProtectMode?: "standard" | "jito_turbo" | "helius_sender";
    mevTipLamports?: number;
    maxPriorityFeeLamports?: string;
    fastSwap?: boolean;
    inputDecimals?: number;
    outputDecimals?: number;
  }) => Promise<JupiterSwapQuoteResponse | null>;
  onCheckStatus: (entry: LedgerEntry) => Promise<void>;
  onRenameWallet?: (id: string, name: string) => Promise<void>;
  onNavigate: (dest: "mine" | "trade") => void;
  onHandoffTradeToken: (mint: string, symbol: string) => void;
  onInspectTokenMint?: (mint: string) => void;
  externalSwapOutputMint?: string;
  onReclaimRent?: () => Promise<void>;
}) {
  const inspectorRef = useRef<HTMLElement>(null);
  const [swapSeedMint, setSwapSeedMint] = useState("");
  const [swapReview, setSwapReview] = useState<WalletReview | null>(null);
  const [swapError, setSwapError] = useState("");
  const [editingName, setEditingName] = useState(false);
  const [nameDraft, setNameDraft] = useState(selected.name);
  const [renaming, setRenaming] = useState(false);
  const [copiedHandle, setCopiedHandle] = useState(false);
  const [isWideDesktop, setIsWideDesktop] = useState(() =>
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia("(min-width: 1200px)").matches
      : true,
  );

  useEffect(() => {
    setSwapReview(null);
    setSwapError("");
    setSwapSeedMint("");
    setEditingName(false);
    setNameDraft(selected.name);
    setCopiedHandle(false);
  }, [selected.id, selected.name]);

  async function handleCopyHandle() {
    try {
      await navigator.clipboard.writeText(selected.handle);
      setCopiedHandle(true);
      window.setTimeout(() => setCopiedHandle(false), 1400);
    } catch {
      // ignore clipboard errors
    }
  }

  useEffect(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return;
    }
    const mql = window.matchMedia("(min-width: 1200px)");
    const sync = () => setIsWideDesktop(mql.matches);
    sync();
    mql.addEventListener("change", sync);
    return () => mql.removeEventListener("change", sync);
  }, []);

  const pendingCount = reviews.filter((r) => r.status === "prepared").length;
  const dailyUsedSol = Number(selected.dailySpentLamports || "0") / 1e9;
  const dailyCapSol =
    Number(
      (selected.role === "mining" &&
        selected.policy.mining?.maxDailySolLamports) ||
        selected.policy.solCap.maxDailyRaw ||
        "0",
    ) / 1e9;
  const dailyPct =
    dailyCapSol > 0 ? Math.min(100, (dailyUsedSol / dailyCapSol) * 100) : 0;
  const canSendOrSwap =
    selected.role !== "watch" &&
    !selected.policy.frozen &&
    !selected.policy.archived;
  const canSwapOrBridge =
    canSendOrSwap && selected.role !== "mining" && selected.role !== "vault";
  const hasSolBalance = Number(selBalance?.sol || "0") > 0;
  const needsMiningActivate =
    selected.role === "mining" &&
    !selected.policy.frozen &&
    !selected.policy.archived &&
    !isMiningWalletReady(selected);
  const needsTradingActivate =
    (selected.role === "trading" || selected.role === "agent") &&
    !selected.policy.frozen &&
    !selected.policy.archived &&
    !isTradingWalletReady(selected);

  useEffect(() => {
    if (activeTab === "swap" && !canSwapOrBridge) {
      setActiveTab("tokens");
    }
  }, [activeTab, canSwapOrBridge, setActiveTab]);
  const statusBadge = walletStatusBadge(selected, vaultLocked, {
    balance: selBalance,
  });
  const isPublicRpc = isPublicSolanaRpc(selected.rpc.host);
  const rpcHoverTitle = `${rpcProviderLabel(selected.rpc.host)} · ${selected.rpc.cluster}${selBalance?.latencyMs ? ` · ${selBalance.latencyMs}ms` : ""}${isPublicRpc ? ` · ${t("Public RPC (rate-limited)")}` : ""}`;

  async function handleSaveRename() {
    if (!onRenameWallet) {
      setEditingName(false);
      return;
    }
    const clean = nameDraft.trim();
    if (!clean || clean === selected.name) {
      setNameDraft(selected.name);
      setEditingName(false);
      return;
    }
    setRenaming(true);
    try {
      await onRenameWallet(selected.id, clean);
      setEditingName(false);
    } catch {
      // error banner already shown by workspace
    } finally {
      setRenaming(false);
    }
  }

  function focusInspectorOrSafety() {
    if (isWideDesktop) {
      inspectorRef.current?.scrollIntoView({
        behavior: "smooth",
        block: "start",
      });
      return;
    }
    setActiveTab("safety");
  }

  const limitsElement = (
    <WalletLimitsTab
      wallet={selected}
      wallets={wallets}
      defaultRpc={defaultRpc}
      balance={selBalance}
      rawKeyExportAllowed={rawKeyExportAllowed}
      mainnetLive={mainnetLive}
      busy={busy}
      t={t}
      onEnableMainnetLive={onEnableMainnetLive}
      onSavePolicy={onSavePolicy}
      onSaveMining={onSaveMining}
      onSaveRpc={onSaveRpc}
      onResetToDefaultRpc={onResetToDefaultRpc}
      onOpenGlobalRpc={onOpenGlobalRpc}
      onTestConnection={() => onRefreshBalance(selected)}
      onPlanSweep={onPlanSweep}
      onPrepareSweep={onPrepareSweep}
      onToggleFreeze={onToggleFreeze}
      onOpenBackup={onOpenBackup}
      onOpenExportKey={onOpenExportKey}
      onFetchRemovalPreflight={onFetchRemovalPreflight}
      onDrainWallet={onDrainWallet}
      onArchiveWallet={onArchiveWallet}
      onUnarchiveWallet={onUnarchiveWallet}
      onDeleteWallet={onDeleteWallet}
    />
  );

  const detailTabs: { id: WalletDetailTab; label: string }[] = [
    { id: "tokens", label: t("Assets") },
    ...(canSwapOrBridge && onFetchSwapQuote && onPrepareSwap
      ? [{ id: "swap" as const, label: t("Swap") }]
      : []),
    { id: "portfolio", label: t("Portfolio") },
    {
      id: "activity",
      label:
        pendingCount > 0 ? `${t("Activity")} (${pendingCount})` : t("Activity"),
    },
    ...(isWideDesktop
      ? []
      : [{ id: "safety" as const, label: t("Limits & Safety") }]),
  ];

  return (
    <>
      <section className="wt-wmain" aria-label={t("Selected wallet")}>
        <div className="wt-wpanel wt-whero">
          <div className="wt-whero-top">
            <div className="wt-whero-id">
              {editingName ? (
                <div className="wt-rename-inline">
                  <input
                    className="wt-rename-input"
                    aria-label={t("Wallet name")}
                    value={nameDraft}
                    disabled={renaming}
                    autoFocus
                    maxLength={64}
                    onChange={(e) => setNameDraft(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        void handleSaveRename();
                      } else if (e.key === "Escape") {
                        setNameDraft(selected.name);
                        setEditingName(false);
                      }
                    }}
                  />
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={t("Save name")}
                    data-tooltip={t("Save")}
                    disabled={renaming || !nameDraft.trim()}
                    onClick={() => void handleSaveRename()}
                  >
                    <Check size={13} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={t("Cancel")}
                    data-tooltip={t("Cancel")}
                    disabled={renaming}
                    onClick={() => {
                      setNameDraft(selected.name);
                      setEditingName(false);
                    }}
                  >
                    <X size={13} aria-hidden="true" />
                  </button>
                </div>
              ) : (
                <>
                  <h2>{selected.name}</h2>
                  {onRenameWallet && (
                    <button
                      type="button"
                      className="f-icon-btn"
                      aria-label={t("Rename wallet")}
                      data-tooltip={t("Rename wallet")}
                      disabled={busy}
                      onClick={() => {
                        setNameDraft(selected.name);
                        setEditingName(true);
                      }}
                    >
                      <Pencil size={12} aria-hidden="true" />
                    </button>
                  )}
                </>
              )}
              <WalletRoleIcon
                role={selected.role}
                custody={selected.custody}
                t={t}
              />
              <span
                className={`wt-wstatus-pill is-${statusBadge.tone}`}
                data-tooltip={
                  statusBadge.reason ? t(statusBadge.reason) : undefined
                }
              >
                {t(statusBadge.label)}
              </span>
              {selected.custody !== "native_signer" && (
                <span className="f-pill">
                  {t(custodyLabel(selected.custody))}
                </span>
              )}
            </div>

            <div className="wt-whero-actions">
              <button
                type="button"
                className="f-icon-btn wt-rpc-icon-btn"
                aria-label={`${t("RPC")}: ${rpcProviderLabel(selected.rpc.host)}`}
                data-tooltip={rpcHoverTitle}
                onClick={focusInspectorOrSafety}
              >
                <Globe2 size={14} aria-hidden="true" />
                <span
                  className={`wt-rpc-dot ${!selected.rpc.configured ? "is-danger" : isPublicRpc ? "is-warn" : "is-ok"}`}
                  aria-hidden="true"
                />
              </button>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Refresh balance")}
                data-tooltip={t("Refresh balance")}
                disabled={busy}
                onClick={() => void onRefreshBalance(selected)}
              >
                <RefreshCw size={14} aria-hidden="true" />
              </button>
              {selected.role !== "watch" && !selected.policy.frozen && (
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={t("Automate in Tasks")}
                  data-tooltip={t("Automate in Tasks")}
                  onClick={() =>
                    handoffTaskDraftToTasks({
                      name: `${selected.name} ${selected.role === "mining" ? t("Mining") : t("Strategy")}`,
                      goalDomain:
                        selected.role === "mining"
                          ? "mining"
                          : selected.role === "vault"
                            ? "portfolio"
                            : "trading",
                      goalObjective: `Run automated ${selected.role} task on wallet ${selected.name}`,
                      scheduleKind:
                        selected.role === "mining" ? "event" : "interval",
                      eventFilter:
                        selected.role === "mining"
                          ? "mining.round.opened"
                          : undefined,
                      intervalSec: selected.role === "mining" ? undefined : 60,
                      walletHandle: selected.handle,
                    })
                  }
                >
                  <Zap size={14} aria-hidden="true" />
                </button>
              )}
              {selected.custody === "native_signer" && (
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={t("Encrypted backup")}
                  data-tooltip={t("Encrypted backup")}
                  disabled={busy}
                  onClick={onOpenBackup}
                >
                  <Download size={14} aria-hidden="true" />
                </button>
              )}
              {rawKeyExportAllowed && selected.custody === "native_signer" && (
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={t("Export Private Key")}
                  data-tooltip={t("Export Private Key")}
                  disabled={busy}
                  onClick={onOpenExportKey}
                >
                  <KeyRound size={14} aria-hidden="true" />
                </button>
              )}
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t(
                  selected.policy.frozen ? "Unfreeze wallet" : "Freeze wallet",
                )}
                data-tooltip={t(
                  selected.policy.frozen ? "Unfreeze wallet" : "Freeze wallet",
                )}
                data-tooltip-align="right"
                disabled={busy}
                onClick={() => void onToggleFreeze()}
              >
                <LockKeyhole size={14} aria-hidden="true" />
              </button>
            </div>
          </div>

          <div className="wt-whero-mid">
            <div className="wt-whero-bal">
              <div className="wt-whero-bal-line">
                <strong
                  className="f-mono"
                  data-tooltip={
                    selBalance ? `${selBalance.sol} SOL` : undefined
                  }
                >
                  {selBalance
                    ? `${formatReadableAmount(selBalance.sol)} SOL`
                    : "— SOL"}
                </strong>
                {selBalance?.totalUsd ? (
                  <span className="wt-whero-usd f-mono">
                    {formatUsdValue(selBalance.totalUsd)}
                  </span>
                ) : null}
              </div>
              <div className="wt-whero-addr-row">
                <button
                  type="button"
                  className="wt-waddr-btn f-mono"
                  data-tooltip={selected.publicKey}
                  onClick={() => void onCopyAddress()}
                >
                  <span>{shortAddress(selected.publicKey, 8, 8)}</span>
                  {copiedAddress ? (
                    <Check size={12} aria-hidden="true" />
                  ) : (
                    <Copy size={12} aria-hidden="true" />
                  )}
                </button>
                <button
                  type="button"
                  className="wt-waddr-btn f-mono"
                  data-tooltip={t("Copy wallet handle")}
                  onClick={() => void handleCopyHandle()}
                >
                  <span>{selected.handle}</span>
                  {copiedHandle ? (
                    <Check size={11} aria-hidden="true" />
                  ) : (
                    <Copy size={11} aria-hidden="true" />
                  )}
                </button>
                <a
                  className="wt-tok-ext-link"
                  href={solscanAddressUrl(
                    selected.publicKey,
                    selected.rpc.cluster,
                  )}
                  target="_blank"
                  rel="noopener noreferrer"
                  data-tooltip={t("View on Solscan")}
                  aria-label={t("View on Solscan")}
                >
                  <ExternalLink size={12} aria-hidden="true" />
                </a>
              </div>
            </div>

            <div className="wt-whero-cta">
              <button
                type="button"
                className={
                  !hasSolBalance || !canSwapOrBridge
                    ? "wt-btn-rose-sm"
                    : "wt-btn-soft"
                }
                onClick={onOpenReceive}
              >
                <ArrowDownLeft size={14} aria-hidden="true" />
                <span>{t("Receive")}</span>
              </button>
              {canSendOrSwap && (
                <>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => onOpenSendModal("send", "", "9")}
                  >
                    <ArrowUpRight size={14} aria-hidden="true" />
                    <span>{t("Send")}</span>
                  </button>
                  {canSwapOrBridge && (
                    <>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        onClick={() => onOpenSendModal("bridge", "", "9")}
                      >
                        <Globe2 size={14} aria-hidden="true" />
                        <span>{t("Bridge")}</span>
                      </button>
                      <button
                        type="button"
                        className={
                          hasSolBalance ? "wt-btn-rose-sm" : "wt-btn-soft"
                        }
                        onClick={() => onOpenSendModal("swap", "", "6")}
                      >
                        <ArrowLeftRight size={14} aria-hidden="true" />
                        <span>{t("Swap")}</span>
                      </button>
                    </>
                  )}
                </>
              )}
            </div>
          </div>

          {(needsMiningActivate || needsTradingActivate) &&
            (() => {
              const roleLimits = defaultLimitsForRole(selected.role);
              return (
                <div className="wt-wactivate-bar">
                  <div className="wt-wactivate-summary">
                    <strong>
                      {needsMiningActivate
                        ? t("Activate for WEN Mining")
                        : selected.role === "agent"
                          ? t("Activate for AI & Bots")
                          : t("Activate for Trading & Swaps")}
                    </strong>
                    <span>
                      {needsMiningActivate
                        ? `${roleLimits.perTxSol} SOL / round · ${roleLimits.dailySol} SOL / day`
                        : selected.role === "agent"
                          ? `${roleLimits.perTxSol} SOL / trade · ${roleLimits.dailySol} SOL / day · ${t("Swaps & orders only")}`
                          : `${roleLimits.perTxSol} SOL / trade · ${roleLimits.dailySol} SOL / day · ${t("Swaps, DeFi & transfers")}`}
                    </span>
                  </div>
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    disabled={busy}
                    onClick={() =>
                      needsMiningActivate
                        ? void onActivateMining()
                        : void onActivateTrading(
                            roleLimits.perTxSol,
                            roleLimits.dailySol,
                          )
                    }
                  >
                    {t("Activate")}
                  </button>
                </div>
              );
            })()}

          {dailyCapSol > 0 && (
            <div className="wt-wusage">
              <div className="wt-wusage-labels">
                <span>{t("Daily usage")}</span>
                <span className="f-mono">
                  {`${formatSolFromLamports(selected.dailySpentLamports)} / ${dailyCapSol.toFixed(2).replace(/\.?0+$/, "")} SOL`}
                </span>
              </div>
              <div className="wt-wusage-track" aria-hidden="true">
                <div
                  className="wt-wusage-fill"
                  style={{ width: `${dailyPct}%` }}
                />
              </div>
            </div>
          )}

          <div className="wt-tabs-underline wt-whero-tabs" role="tablist">
            {detailTabs.map((item) => (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={
                  isWideDesktop && activeTab === "safety"
                    ? item.id === "tokens"
                    : activeTab === item.id
                }
                onClick={() => {
                  setActiveTab(item.id);
                  if (item.id === "activity") {
                    void onRefreshHistory(selected.id);
                  }
                }}
              >
                {item.label}
              </button>
            ))}
          </div>
        </div>

        {!isWideDesktop && activeTab === "safety" ? (
          limitsElement
        ) : activeTab === "swap" &&
          canSendOrSwap &&
          onFetchSwapQuote &&
          onPrepareSwap ? (
          <section className="wt-wcard" aria-label={t("Swap")}>
            <div className="wt-wcard-head">
              <div className="wt-wcard-title">
                <ArrowLeftRight size={15} aria-hidden="true" />
                <h3>{t("Swap")}</h3>
              </div>
              <span
                className="f-pill f-mono"
                data-tooltip={t("Swap fee")}
                data-tooltip-align="right"
              >
                {selected.rpc.cluster === "devnet" ? "0%" : "0.50%"}
              </span>
            </div>
            {swapError && <div className="wt-notice-err">{swapError}</div>}
            <SolanaSwapComposer
              walletId={selected.id}
              cluster={selected.rpc.cluster}
              balance={selBalance}
              minReserveLamports={selected.policy.minReserveLamports}
              initialInputMint={
                swapSeedMint ||
                (externalSwapOutputMint ===
                "So11111111111111111111111111111111111111112"
                  ? "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
                  : "So11111111111111111111111111111111111111112")
              }
              initialOutputMint={
                swapSeedMint
                  ? swapSeedMint ===
                    "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
                    ? "So11111111111111111111111111111111111111112"
                    : "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
                  : externalSwapOutputMint ||
                    "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
              }
              busy={busy}
              submitLabel={
                selected.custody === "native_signer" &&
                selected.policy.approvalMode !== "manual_review"
                  ? undefined
                  : t("Review swap")
              }
              onFetchQuote={(req) =>
                onFetchSwapQuote({
                  inputMint: req.inputMint,
                  outputMint: req.outputMint,
                  amountHuman: req.amountHuman || "",
                  slippageBps: req.slippageBps || 50,
                  dynamicSlippage: req.dynamicSlippage,
                  mevProtectMode: req.mevProtectMode,
                  mevTipLamports: req.mevTipLamports,
                  maxPriorityFeeLamports: req.maxPriorityFeeLamports,
                  fastSwap: req.fastSwap,
                  inputDecimals: req.inputDecimals,
                  outputDecimals: req.outputDecimals,
                })
              }
              onSubmitSwap={async (req) => {
                setSwapError("");
                setSwapReview(null);
                const oneClick =
                  selected.custody === "native_signer" &&
                  selected.policy.approvalMode !== "manual_review";
                try {
                  const res = await onPrepareSwap({
                    inputMint: req.inputMint,
                    outputMint: req.outputMint,
                    amountHuman: req.amountHuman || "",
                    slippageBps: req.slippageBps || 50,
                    dynamicSlippage: req.dynamicSlippage,
                    mevProtectMode: req.mevProtectMode,
                    mevTipLamports: req.mevTipLamports,
                    maxPriorityFeeLamports: req.maxPriorityFeeLamports,
                    fastSwap: req.fastSwap,
                    inputDecimals: req.inputDecimals,
                    outputDecimals: req.outputDecimals,
                  });
                  if (res?.review) {
                    if (oneClick && res.review.simulationOk) {
                      const ok = await onExecuteReview(res.review);
                      if (!ok) setSwapReview(res.review);
                    } else {
                      setSwapReview(res.review);
                    }
                  }
                } catch (err) {
                  setSwapError(
                    err instanceof Error
                      ? err.message
                      : t("Could not prepare swap"),
                  );
                }
              }}
            />
            {swapReview && (
              <div className="wt-review-box">
                <SimulationDiffCard review={swapReview} t={t} />
                {swapReview.simulationError && !swapReview.simPreview && (
                  <div className="wt-notice-err">
                    {swapReview.simulationError}
                  </div>
                )}
                <button
                  type="button"
                  className="wt-btn-rose"
                  disabled={busy || !swapReview.simulationOk}
                  onClick={async () => {
                    const ok = await onExecuteReview(swapReview);
                    if (ok) setSwapReview(null);
                  }}
                >
                  {t(
                    swapReview.custody === "hardware_standard"
                      ? "Sign on Hardware"
                      : "Approve & Send",
                  )}
                </button>
              </div>
            )}
          </section>
        ) : activeTab === "portfolio" ? (
          <WalletPortfolioTab
            wallet={selected}
            balance={selBalance}
            ledger={ledger}
            history={history}
            t={t}
            onOpenSwap={canSendOrSwap ? () => setActiveTab("swap") : undefined}
            onNavigate={onNavigate}
          />
        ) : activeTab === "activity" ? (
          <WalletActivityTab
            wallets={wallets}
            cluster={selected.rpc.cluster}
            reviews={reviews}
            ledger={ledger}
            audit={audit}
            history={history}
            busy={busy}
            t={t}
            onExecuteReview={async (rv) => {
              await onExecuteReview(rv);
            }}
            onCheckStatus={onCheckStatus}
            onRefreshHistory={() => onRefreshHistory(selected.id)}
          />
        ) : (
          <WalletOverviewTab
            wallet={selected}
            balance={selBalance}
            agents={agents}
            busy={busy}
            t={t}
            onSaveMining={onSaveMining}
            onActivateMining={onActivateMining}
            onActivateTrading={onActivateTrading}
            onSaveConnections={onSaveConnections}
            onOpenMine={() => onNavigate("mine")}
            onOpenTrade={() => onNavigate("trade")}
            onOpenSafety={focusInspectorOrSafety}
            onQuickSendToken={(mint, decimals) =>
              onOpenSendModal("send", mint, String(decimals))
            }
            onQuickSwapToken={(mint) => {
              setSwapSeedMint(mint);
              setActiveTab("swap");
            }}
            onQuickTradeToken={onHandoffTradeToken}
            onInspectTokenMint={onInspectTokenMint}
            onReclaimRent={onReclaimRent}
          />
        )}
      </section>

      {isWideDesktop && (
        <aside
          ref={inspectorRef}
          className="wt-winspector"
          aria-label={t("Wallet Controls")}
        >
          {limitsElement}
        </aside>
      )}
    </>
  );
}
