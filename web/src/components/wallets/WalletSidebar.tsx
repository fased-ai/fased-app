import { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowLeftRight,
  KeyRound,
  Layers,
  MoreHorizontal,
  Plus,
  RefreshCw,
  Wallet,
} from "../../icons";
import {
  isWebAuthnAvailable,
  type SolanaWallet,
  type WalletBalanceResult,
  type WalletCluster,
  type WalletSecurityPosture,
} from "../../wallets";
import {
  formatUsdValue,
  normalizeClusterChoice,
  roleLabel,
  walletStatusBadge,
} from "./wallet-helpers";

export const ALL_WALLETS_ID = "__all__";
export const VENUES_VIEW_ID = "__venues__";

export function WalletSidebar({
  wallets,
  clusters = [],
  venueCount = 0,
  selectedId,
  balances,
  vaultLocked = false,
  busy,
  securityPosture,
  ownerPasswordSet,
  t,
  onSelect,
  onOpenNew,
  onRefreshAll,
  onRegisterPasskey,
  onOpenPasswordSetup,
  onOpenAddressBook,
  onOpenBridge,
  onExportTaxCsv,
  onOpenPanicEvacuate,
  onOpenCreateCluster,
  onOpenImportCluster,
  onOpenBatchOps,
  onDeriveClusterWallet,
  onOpenClusterBackup,
  onToggleClusterFreeze,
}: {
  wallets: SolanaWallet[];
  clusters?: WalletCluster[];
  venueCount?: number;
  selectedId: string;
  balances: Record<string, WalletBalanceResult>;
  vaultLocked?: boolean;
  busy: boolean;
  securityPosture: WalletSecurityPosture | null;
  ownerPasswordSet: boolean;
  t: (key: string) => string;
  onSelect: (id: string) => void;
  onOpenNew: () => void;
  onRefreshAll: () => void;
  onRegisterPasskey: () => void;
  onOpenPasswordSetup: () => void;
  onOpenAddressBook?: () => void;
  onOpenBridge?: () => void;
  onExportTaxCsv?: (format: "standard" | "cointracker" | "koinly") => void;
  onOpenPanicEvacuate?: () => void;
  onOpenCreateCluster?: () => void;
  onOpenImportCluster?: () => void;
  onOpenBatchOps?: () => void;
  onDeriveClusterWallet?: (cluster: WalletCluster) => void;
  onOpenClusterBackup?: (cluster: WalletCluster) => void;
  onToggleClusterFreeze?: (cluster: WalletCluster) => void;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);

  const activeWallets = useMemo(
    () => wallets.filter((w) => !w.policy.archived),
    [wallets],
  );
  const archivedWallets = useMemo(
    () => wallets.filter((w) => Boolean(w.policy.archived)),
    [wallets],
  );

  const rollupSummary = useMemo(() => {
    const clusterSet = new Set<string>();
    let totalUsd = 0;
    let totalSol = 0;
    for (const w of activeWallets) {
      clusterSet.add(normalizeClusterChoice(w.rpc.cluster));
      const b = balances[w.id];
      if (!b) continue;
      totalUsd += b.totalUsd || 0;
      const s = Number(b.sol || "0");
      if (Number.isFinite(s)) totalSol += s;
    }
    return { mixed: clusterSet.size > 1, totalUsd, totalSol };
  }, [activeWallets, balances]);

  useEffect(() => {
    if (!menuOpen) return;
    const onDocClick = (e: MouseEvent) => {
      if (!menuRef.current?.contains(e.target as Node)) setMenuOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMenuOpen(false);
    };
    document.addEventListener("mousedown", onDocClick);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDocClick);
      document.removeEventListener("keydown", onKey);
    };
  }, [menuOpen]);

  function renderWalletRow(w: SolanaWallet) {
    const bal = balances[w.id];
    const isSel = w.id === selectedId;
    const badge = walletStatusBadge(w, vaultLocked);
    const dotCls =
      badge.tone === "danger"
        ? "is-danger"
        : badge.tone === "warn"
          ? "is-warn"
          : badge.tone === "muted"
            ? "is-off"
            : "";
    return (
      <button
        key={w.id}
        type="button"
        className={`wt-wrow${isSel ? " is-selected" : ""}`}
        aria-current={isSel ? "true" : undefined}
        onClick={() => onSelect(w.id)}
      >
        <div className="wt-wrow-top">
          <span className="wt-wrow-name">
            <span className={`wt-dot ${dotCls}`} aria-hidden="true" />
            <span>{w.name}</span>
          </span>
          <span
            className={`wt-role-pill${w.policy.frozen ? " is-frozen" : w.policy.draining ? " is-warn" : w.role === "vault" ? " is-vault" : w.role === "agent" ? " is-agent" : w.role === "mining" ? " is-mining" : ""}`}
          >
            {t(roleLabel(w.role))}
          </span>
        </div>
        <div className="wt-wrow-meta">
          <span className="f-mono">
            {bal
              ? bal.totalUsd
                ? `${formatUsdValue(bal.totalUsd)} · ${bal.sol} SOL`
                : `${bal.sol} SOL`
              : "—"}
          </span>
          <span className={`wt-wstatus-txt is-${badge.tone}`}>
            {t(badge.label)}
          </span>
        </div>
      </button>
    );
  }

  return (
    <aside className="wt-wpanel wt-wsiderail" aria-label={t("Wallets")}>
      <div className="wt-wsiderail-head">
        <h2 className="wt-wsiderail-title">{t("Wallets")}</h2>
        <div className="wt-wsiderail-tools">
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Refresh balances")}
            title={t("Refresh balances")}
            disabled={busy}
            onClick={onRefreshAll}
          >
            <RefreshCw size={14} aria-hidden="true" />
          </button>
          <div className="wt-wmenu-wrap" ref={menuRef}>
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("More wallet options")}
              title={t("More wallet options")}
              aria-expanded={menuOpen}
              onClick={() => setMenuOpen((v) => !v)}
            >
              <MoreHorizontal size={14} aria-hidden="true" />
            </button>
            {menuOpen && (
              <div className="wt-wmenu" role="menu">
                {onOpenCreateCluster && (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenCreateCluster();
                    }}
                  >
                    {t("Create Wallet Cluster")}
                  </button>
                )}
                {onOpenImportCluster && (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenImportCluster();
                    }}
                  >
                    {t("Import HD Cluster")}
                  </button>
                )}
                {onOpenBatchOps && (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenBatchOps();
                    }}
                  >
                    {t("Batch Ops & Rent Reclaim")}
                  </button>
                )}
                {onOpenAddressBook && (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenAddressBook();
                    }}
                  >
                    {t("Address Book")}
                  </button>
                )}
                {onOpenBridge && (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenBridge();
                    }}
                  >
                    {t("Bridge to Hyperliquid")}
                  </button>
                )}
                {onExportTaxCsv && (
                  <>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setMenuOpen(false);
                        onExportTaxCsv("standard");
                      }}
                    >
                      {t("Export Tax CSV")}
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setMenuOpen(false);
                        onExportTaxCsv("koinly");
                      }}
                    >
                      {t("Export Koinly CSV")}
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setMenuOpen(false);
                        onExportTaxCsv("cointracker");
                      }}
                    >
                      {t("Export CoinTracker CSV")}
                    </button>
                  </>
                )}
                {onOpenPanicEvacuate && (
                  <button
                    type="button"
                    role="menuitem"
                    className="is-danger"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenPanicEvacuate();
                    }}
                  >
                    {t("Evacuate to Vault")}
                  </button>
                )}
              </div>
            )}
          </div>
          <button
            type="button"
            className="wt-btn-rose-sm"
            disabled={busy}
            onClick={onOpenNew}
          >
            <Plus size={14} aria-hidden="true" />
            <span>{t("New")}</span>
          </button>
        </div>
      </div>

      <div className="wt-wlist">
        {wallets.length === 0 ? (
          <div className="wt-wlist-empty">
            <Wallet size={20} aria-hidden="true" />
            <span>{t("No wallets yet")}</span>
            <button
              type="button"
              className="wt-btn-rose-sm"
              onClick={onOpenNew}
            >
              <Plus size={13} aria-hidden="true" />
              <span>{t("Create Wallet")}</span>
            </button>
          </div>
        ) : (
          <>
            {activeWallets.length > 1 && (
              <button
                type="button"
                className={`wt-wrow wt-wrow-all${selectedId === ALL_WALLETS_ID ? " is-selected" : ""}`}
                aria-current={
                  selectedId === ALL_WALLETS_ID ? "true" : undefined
                }
                onClick={() => onSelect(ALL_WALLETS_ID)}
              >
                <div className="wt-wrow-top">
                  <span className="wt-wrow-name">
                    <Layers size={13} aria-hidden="true" />
                    <span>{t("All Wallets")}</span>
                  </span>
                  <span className="f-pill">{activeWallets.length}</span>
                </div>
                <div className="wt-wrow-meta">
                  <span className="f-mono">
                    {rollupSummary.mixed
                      ? t("Multiple networks")
                      : rollupSummary.totalUsd > 0
                        ? formatUsdValue(rollupSummary.totalUsd)
                        : `${rollupSummary.totalSol.toFixed(4).replace(/\.?0+$/, "")} SOL`}
                  </span>
                </div>
              </button>
            )}
            {activeWallets.map(renderWalletRow)}
            {archivedWallets.length > 0 && (
              <details className="wt-warchived-group">
                <summary>{`${t("Archived")} (${archivedWallets.length})`}</summary>
                <div className="wt-warchived-list">
                  {archivedWallets.map(renderWalletRow)}
                </div>
              </details>
            )}
          </>
        )}
        {clusters.length > 0 && (
          <div className="wt-wcluster-bar">
            {clusters.map((c) => (
              <div key={c.id} className="wt-wcluster-chip">
                <span>{`${c.name} (${c.walletIds.length})`}</span>
                {onDeriveClusterWallet && (
                  <button
                    type="button"
                    className="f-pill"
                    disabled={busy}
                    onClick={() => onDeriveClusterWallet(c)}
                  >
                    {t("Derive")}
                  </button>
                )}
                {onOpenClusterBackup && (
                  <button
                    type="button"
                    className="f-pill"
                    disabled={busy}
                    onClick={() => onOpenClusterBackup(c)}
                  >
                    {t("Backup")}
                  </button>
                )}
                {onToggleClusterFreeze && (
                  <button
                    type="button"
                    className={`f-pill${c.frozen ? " is-danger" : ""}`}
                    disabled={busy}
                    onClick={() => onToggleClusterFreeze(c)}
                  >
                    {c.frozen ? t("Frozen") : t("Freeze")}
                  </button>
                )}
              </div>
            ))}
          </div>
        )}
        <button
          type="button"
          className={`wt-wrow wt-wrow-all${selectedId === VENUES_VIEW_ID ? " is-selected" : ""}`}
          aria-current={selectedId === VENUES_VIEW_ID ? "true" : undefined}
          onClick={() => onSelect(VENUES_VIEW_ID)}
        >
          <div className="wt-wrow-top">
            <span className="wt-wrow-name">
              <ArrowLeftRight size={13} aria-hidden="true" />
              <span>{t("Hyperliquid & Exchanges")}</span>
            </span>
            <span className="f-pill">{venueCount}</span>
          </div>
        </button>
      </div>

      {(securityPosture?.passkeyEnabled ||
        isWebAuthnAvailable() ||
        !ownerPasswordSet) && (
        <div className="wt-wsiderail-foot">
          {securityPosture?.passkeyEnabled ? (
            <span className="wt-posture-pill is-ok">
              <KeyRound size={12} aria-hidden="true" />
              <span>{`${t("Passkey")} (${securityPosture.passkeyCount ?? 1})`}</span>
            </span>
          ) : (
            isWebAuthnAvailable() && (
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={onRegisterPasskey}
              >
                <KeyRound size={12} aria-hidden="true" />
                <span>{t("Add Passkey")}</span>
              </button>
            )
          )}
          {!ownerPasswordSet && (
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={onOpenPasswordSetup}
            >
              <span>{t("Set Password")}</span>
            </button>
          )}
        </div>
      )}
    </aside>
  );
}
