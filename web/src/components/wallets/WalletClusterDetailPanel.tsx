import { useMemo } from "react";
import {
  ArrowDownLeft,
  ArrowUpRight,
  Download,
  Layers,
  LockKeyhole,
  Plus,
  ShieldAlert,
  Trash2,
  Zap,
} from "../../icons";
import { handoffTaskDraftToTasks } from "../../tasks";
import type {
  SolanaWallet,
  WalletBalanceResult,
  WalletCluster,
} from "../../wallets";
import {
  DONUT_PALETTE,
  WalletDonutChart,
  type DonutSlice,
} from "./WalletDonutChart";
import {
  formatUsdValue,
  roleLabel,
  shortAddress,
  walletStatusBadge,
} from "./wallet-helpers";

export type BatchModalTab = "disperse" | "consolidate" | "rent" | "evacuate";

export function WalletClusterDetailPanel({
  cluster,
  wallets,
  balances,
  vaultLocked = false,
  busy,
  t,
  onSelectWallet,
  onDeriveWallet,
  onOpenBackup,
  onToggleFreeze,
  onOpenBatchTab,
}: {
  cluster: WalletCluster;
  wallets: SolanaWallet[];
  balances: Record<string, WalletBalanceResult>;
  vaultLocked?: boolean;
  busy: boolean;
  t: (key: string) => string;
  onSelectWallet: (walletId: string) => void;
  onDeriveWallet: () => void;
  onOpenBackup: () => void;
  onToggleFreeze: () => void;
  onOpenBatchTab: (tab: BatchModalTab) => void;
}) {
  const members = useMemo(
    () => wallets.filter((w) => cluster.walletIds.includes(w.id)),
    [wallets, cluster],
  );

  const stats = useMemo(() => {
    let totalSol = 0;
    let totalUsd = 0;
    let dailySpentSol = 0;
    let activeCount = 0;
    const rawSlices: { label: string; value: number; display: string }[] = [];

    for (const w of members) {
      if (!w.policy.frozen && !w.policy.archived) activeCount++;
      dailySpentSol += Number(w.dailySpentLamports || "0") / 1e9;
      const b = balances[w.id];
      const sol = b ? Number(b.sol || "0") : 0;
      const usd = b?.totalUsd || 0;
      if (Number.isFinite(sol) && sol > 0) totalSol += sol;
      if (usd > 0) totalUsd += usd;
      const val = usd > 0 ? usd : Number.isFinite(sol) ? sol : 0;
      if (val > 0) {
        rawSlices.push({
          label: w.name,
          value: val,
          display: usd > 0 ? formatUsdValue(usd) : `${sol.toFixed(2)} SOL`,
        });
      }
    }
    const denom = rawSlices.reduce((s, r) => s + r.value, 0);
    const slices: DonutSlice[] =
      denom > 0
        ? rawSlices.map((r, i) => ({
            label: r.label,
            pct: Math.max(0.5, (r.value / denom) * 100),
            display: r.display,
            color: DONUT_PALETTE[i % DONUT_PALETTE.length],
          }))
        : [];
    return {
      totalSol,
      totalUsd,
      dailySpentSol,
      activeCount,
      slices,
    };
  }, [members, balances]);

  return (
    <section className="wt-wmain" aria-label={t("Wallet Cluster")}>
      <div className="wt-wpanel wt-whero">
        <div className="wt-whero-top">
          <div className="wt-whero-id">
            <Layers size={16} aria-hidden="true" />
            <h2>{cluster.name}</h2>
            <span className="wt-role-pill">{t(roleLabel(cluster.role))}</span>
            <span className="f-pill f-mono">{`${members.length} ${t("wallets")}`}</span>
            {cluster.frozen && (
              <span className="wt-wstatus-pill is-danger">{t("Frozen")}</span>
            )}
          </div>

          <div className="wt-whero-actions">
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={onDeriveWallet}
            >
              <Plus size={12} aria-hidden="true" />
              <span>{t("Derive")}</span>
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={onOpenBackup}
            >
              <Download size={12} aria-hidden="true" />
              <span>{t("Backup HD")}</span>
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() =>
                handoffTaskDraftToTasks({
                  name: `${cluster.name} ${cluster.role === "mining" ? t("Mining") : t("Automation")}`,
                  goalDomain:
                    cluster.role === "mining"
                      ? "mining"
                      : cluster.role === "vault"
                        ? "portfolio"
                        : "trading",
                  goalObjective: `Coordinate ${cluster.name} (${members.length} HD wallets) under cluster risk caps`,
                  scheduleKind:
                    cluster.role === "mining" ? "event" : "interval",
                  eventFilter:
                    cluster.role === "mining"
                      ? "mining.round.opened"
                      : undefined,
                  intervalSec: cluster.role === "mining" ? undefined : 60,
                  walletHandle: `@cluster:${cluster.id}`,
                })
              }
            >
              <Zap size={12} aria-hidden="true" />
              <span>{t("Automate")}</span>
            </button>
            <button
              type="button"
              className={`f-icon-btn${cluster.frozen ? "" : " is-danger"}`}
              aria-label={cluster.frozen ? t("Unfreeze") : t("Freeze")}
              data-tooltip={cluster.frozen ? t("Unfreeze") : t("Freeze")}
              data-tooltip-align="right"
              disabled={busy}
              onClick={onToggleFreeze}
            >
              <LockKeyhole size={14} aria-hidden="true" />
            </button>
          </div>
        </div>

        <div className="wt-wkpibar">
          <div className="wt-wkpi">
            <span>{t("Total SOL")}</span>
            <strong className="f-mono">{`${stats.totalSol.toFixed(4)} SOL`}</strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("Total Value")}</span>
            <strong className="f-mono">
              {stats.totalUsd > 0 ? formatUsdValue(stats.totalUsd) : "—"}
            </strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("Active")}</span>
            <strong className="f-mono">{`${stats.activeCount} / ${members.length}`}</strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("Daily spent")}</span>
            <strong className="f-mono">{`${stats.dailySpentSol.toFixed(4)} SOL`}</strong>
          </div>
        </div>

        <div className="wt-cluster-batch-bar">
          <span className="wt-wmeta-note">{t("Batch Operations")}</span>
          <div className="wt-whero-actions">
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy || cluster.frozen}
              onClick={() => onOpenBatchTab("disperse")}
            >
              <ArrowUpRight size={13} aria-hidden="true" />
              <span>{t("Distribute SOL")}</span>
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={() => onOpenBatchTab("consolidate")}
            >
              <ArrowDownLeft size={13} aria-hidden="true" />
              <span>{t("Consolidate to Vault")}</span>
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={() => onOpenBatchTab("rent")}
            >
              <Trash2 size={13} aria-hidden="true" />
              <span>{t("Reclaim Rent")}</span>
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={() => onOpenBatchTab("evacuate")}
            >
              <ShieldAlert size={13} aria-hidden="true" />
              <span>{t("Evacuate")}</span>
            </button>
          </div>
        </div>
      </div>

      {stats.slices.length > 0 && (
        <div className="wt-wpanel">
          <div className="wt-wcard-head">
            <h3>{t("Cluster Allocation")}</h3>
          </div>
          <WalletDonutChart
            slices={stats.slices}
            centerTop={
              stats.totalUsd > 0
                ? formatUsdValue(stats.totalUsd)
                : `${stats.totalSol.toFixed(2)} SOL`
            }
            centerSub={t("Cluster")}
          />
        </div>
      )}

      <div className="wt-wpanel">
        <div className="wt-wcard-head">
          <h3>{t("Cluster Wallets")}</h3>
          <span className="f-pill f-mono">{members.length}</span>
        </div>
        <table className="wt-wtable">
          <thead>
            <tr>
              <th>#</th>
              <th>{t("Wallet")}</th>
              <th>{t("Address")}</th>
              <th>{t("Balance")}</th>
              <th>{t("Status")}</th>
            </tr>
          </thead>
          <tbody>
            {members.map((w, idx) => {
              const b = balances[w.id];
              const badge = walletStatusBadge(w, vaultLocked);
              return (
                <tr
                  key={w.id}
                  className="wt-wrow-clickable"
                  onClick={() => onSelectWallet(w.id)}
                >
                  <td className="f-mono">{w.derivationPath || `#${idx}`}</td>
                  <td>
                    <button
                      type="button"
                      className="wt-wlink-btn"
                      onClick={(e) => {
                        e.stopPropagation();
                        onSelectWallet(w.id);
                      }}
                    >
                      {w.name}
                    </button>
                  </td>
                  <td className="f-mono">{shortAddress(w.publicKey, 6, 4)}</td>
                  <td className="f-mono">
                    {b
                      ? `${b.sol} SOL${b.totalUsd ? ` · ${formatUsdValue(b.totalUsd)}` : ""}`
                      : "—"}
                  </td>
                  <td>
                    <span className={`wt-wstatus-pill is-${badge.tone}`}>
                      {t(badge.label)}
                    </span>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </section>
  );
}
