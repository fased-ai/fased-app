import { useMemo } from "react";
import { KeyRound, Layers, Plus, RefreshCw, Wallet } from "../../icons";
import {
  isWebAuthnAvailable,
  type SolanaWallet,
  type WalletBalanceResult,
  type WalletCluster,
  type WalletSecurityPosture,
} from "../../wallets";
import {
  dailyCapUsagePct,
  formatReadableAmount,
  formatUsdValue,
  normalizeClusterChoice,
  walletStatusBadge,
} from "./wallet-helpers";
import { WalletRoleIcon } from "./WalletRoleIcon";

export const ALL_WALLETS_ID = "__all__";
export const VENUES_VIEW_ID = "__venues__";

export function WalletSidebar({
  wallets,
  clusters = [],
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
  onDeriveClusterWallet,
  onOpenClusterBackup,
  onToggleClusterFreeze,
}: {
  wallets: SolanaWallet[];
  clusters?: WalletCluster[];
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
  onDeriveClusterWallet?: (cluster: WalletCluster) => void;
  onOpenClusterBackup?: (cluster: WalletCluster) => void;
  onToggleClusterFreeze?: (cluster: WalletCluster) => void;
}) {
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

  function renderWalletRow(w: SolanaWallet) {
    const bal = balances[w.id];
    const isSel = w.id === selectedId;
    const badge = walletStatusBadge(w, vaultLocked, { balance: bal });
    const capPct = dailyCapUsagePct(w);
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
            <span className="wt-wrow-name-label">{w.name}</span>
          </span>
          <WalletRoleIcon
            role={w.role}
            custody={w.custody}
            size={11}
            compact
            tooltipAlign="right"
            t={t}
          />
        </div>
        <div className="wt-wrow-meta">
          <span
            className="f-mono"
            data-tooltip={bal ? `${bal.sol} SOL` : undefined}
          >
            {bal
              ? bal.totalUsd
                ? `${formatUsdValue(bal.totalUsd)} · ${formatReadableAmount(bal.sol)} SOL`
                : `${formatReadableAmount(bal.sol)} SOL`
              : "—"}
          </span>
          <span
            className={`wt-wstatus-txt is-${badge.tone}`}
            data-tooltip={badge.reason ? t(badge.reason) : undefined}
            data-tooltip-align="right"
          >
            {capPct >= 80 && capPct < 100 && (
              <span
                className="wt-cap-dot"
                aria-hidden="true"
                style={{ marginRight: 4 }}
              />
            )}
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
            data-tooltip={t("Refresh balances")}
            disabled={busy}
            onClick={onRefreshAll}
          >
            <RefreshCw size={14} aria-hidden="true" />
          </button>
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
            {clusters.map((c) => {
              const clusterSel = selectedId === `cluster:${c.id}`;
              return (
                <div
                  key={c.id}
                  className={`wt-wcluster-chip${clusterSel ? " is-selected" : ""}`}
                >
                  <button
                    type="button"
                    className="wt-wcluster-select-btn"
                    aria-current={clusterSel ? "true" : undefined}
                    onClick={() => onSelect(`cluster:${c.id}`)}
                  >
                    {`${c.name} (${c.walletIds.length})`}
                  </button>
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
              );
            })}
          </div>
        )}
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
