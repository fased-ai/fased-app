import { useEffect, useRef, useState } from "react";
import {
  ArrowDownLeft,
  ArrowLeftRight,
  ArrowUpRight,
  Check,
  Copy,
  Globe2,
  MoreHorizontal,
  RefreshCw,
} from "../../icons";
import type {
  AuditEntry,
  LedgerEntry,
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
import type { SendSwapMode } from "./SendSwapModal";
import type { WalletDetailTab } from "./useWalletActions";
import { WalletActivityTab } from "./WalletActivityTab";
import { WalletLimitsTab } from "./WalletLimitsTab";
import { WalletOverviewTab, type MiningDraft } from "./WalletOverviewTab";
import {
  custodyLabel,
  formatSolFromLamports,
  formatUsdValue,
  roleLabel,
  rpcProviderLabel,
  shortAddress,
  walletStatusBadge,
} from "./wallet-helpers";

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
  vaultLocked = false,
  busy,
  copiedAddress,
  t,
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
  onCheckStatus,
  onNavigate,
  onHandoffTradeToken,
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
  vaultLocked?: boolean;
  busy: boolean;
  copiedAddress: boolean;
  t: (key: string) => string;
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
  onCheckStatus: (entry: LedgerEntry) => Promise<void>;
  onNavigate: (dest: "mine" | "trade") => void;
  onHandoffTradeToken: (mint: string, symbol: string) => void;
}) {
  const [heroMenuOpen, setHeroMenuOpen] = useState(false);
  const heroMenuRef = useRef<HTMLDivElement>(null);
  const inspectorRef = useRef<HTMLElement>(null);
  const [isWideDesktop, setIsWideDesktop] = useState(() =>
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia("(min-width: 1200px)").matches
      : true,
  );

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

  useEffect(() => {
    if (!heroMenuOpen) return;
    const onDocClick = (e: MouseEvent) => {
      if (!heroMenuRef.current?.contains(e.target as Node)) {
        setHeroMenuOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setHeroMenuOpen(false);
    };
    document.addEventListener("mousedown", onDocClick);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDocClick);
      document.removeEventListener("keydown", onKey);
    };
  }, [heroMenuOpen]);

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
  const statusBadge = walletStatusBadge(selected, vaultLocked);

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
      busy={busy}
      t={t}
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
              <h2>{selected.name}</h2>
              <span
                className={`wt-role-pill${selected.policy.frozen ? " is-frozen" : selected.role === "vault" ? " is-vault" : selected.role === "agent" ? " is-agent" : selected.role === "mining" ? " is-mining" : ""}`}
              >
                {t(roleLabel(selected.role))}
              </span>
              <span className={`wt-wstatus-pill is-${statusBadge.tone}`}>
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
                className="wt-btn-soft wt-wrpc-chip"
                title={selected.rpc.host || t("Change RPC")}
                onClick={focusInspectorOrSafety}
              >
                <Globe2 size={12} aria-hidden="true" />
                <span>{rpcProviderLabel(selected.rpc.host)}</span>
                {selBalance?.latencyMs ? (
                  <span className="f-mono">{`${selBalance.latencyMs}ms`}</span>
                ) : null}
              </button>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Refresh balance")}
                title={t("Refresh balance")}
                disabled={busy}
                onClick={() => void onRefreshBalance(selected)}
              >
                <RefreshCw size={14} aria-hidden="true" />
              </button>
              <div className="wt-wmenu-wrap" ref={heroMenuRef}>
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={t("Wallet actions")}
                  title={t("Wallet actions")}
                  aria-haspopup="menu"
                  aria-expanded={heroMenuOpen}
                  disabled={busy}
                  onClick={() => setHeroMenuOpen((v) => !v)}
                >
                  <MoreHorizontal size={14} aria-hidden="true" />
                </button>
                {heroMenuOpen && (
                  <div className="wt-wmenu" role="menu">
                    {selected.custody === "native_signer" && (
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => {
                          setHeroMenuOpen(false);
                          onOpenBackup();
                        }}
                      >
                        {t("Encrypted backup")}
                      </button>
                    )}
                    {rawKeyExportAllowed &&
                      selected.custody === "native_signer" && (
                        <button
                          type="button"
                          role="menuitem"
                          onClick={() => {
                            setHeroMenuOpen(false);
                            onOpenExportKey();
                          }}
                        >
                          {t("Export Private Key")}
                        </button>
                      )}
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setHeroMenuOpen(false);
                        focusInspectorOrSafety();
                      }}
                    >
                      {t("RPC & Permissions")}
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setHeroMenuOpen(false);
                        void onToggleFreeze();
                      }}
                    >
                      {t(
                        selected.policy.frozen
                          ? "Unfreeze wallet"
                          : "Freeze wallet",
                      )}
                    </button>
                  </div>
                )}
              </div>
            </div>
          </div>

          <div className="wt-whero-mid">
            <div className="wt-whero-bal">
              <div className="wt-whero-bal-line">
                <strong className="f-mono">
                  {selBalance ? `${selBalance.sol} SOL` : "— SOL"}
                </strong>
                {selBalance?.totalUsd ? (
                  <span className="wt-whero-usd f-mono">
                    {formatUsdValue(selBalance.totalUsd)}
                  </span>
                ) : null}
              </div>
              <button
                type="button"
                className="wt-waddr-btn f-mono"
                title={selected.publicKey}
                onClick={() => void onCopyAddress()}
              >
                <span>{shortAddress(selected.publicKey, 8, 8)}</span>
                {copiedAddress ? (
                  <Check size={12} aria-hidden="true" />
                ) : (
                  <Copy size={12} aria-hidden="true" />
                )}
              </button>
            </div>

            <div className="wt-whero-cta">
              <button
                type="button"
                className="wt-btn-soft"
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
                  {selected.role !== "mining" && (
                    <button
                      type="button"
                      className="wt-btn-soft"
                      onClick={() => onOpenSendModal("swap", "", "6")}
                    >
                      <ArrowLeftRight size={14} aria-hidden="true" />
                      <span>{t("Swap")}</span>
                    </button>
                  )}
                </>
              )}
            </div>
          </div>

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
            onQuickSwapToken={(mint) => onOpenSendModal("swap", mint, "6")}
            onQuickTradeToken={onHandoffTradeToken}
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
