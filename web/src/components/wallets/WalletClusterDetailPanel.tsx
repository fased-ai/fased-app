import { useMemo, useState, type FormEvent } from "react";
import {
  ArrowDownLeft,
  ArrowUpRight,
  Check,
  Copy,
  Download,
  ExternalLink,
  Layers,
  LockKeyhole,
  Pencil,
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
import { TokenAvatar } from "./TokenAvatar";
import {
  DONUT_PALETTE,
  WalletDonutChart,
  type DonutSlice,
} from "./WalletDonutChart";
import { WalletRoleIcon } from "./WalletRoleIcon";
import {
  formatReadableAmount,
  formatUsdValue,
  shortAddress,
  solscanTokenUrl,
  walletStatusBadge,
} from "./wallet-helpers";

export type BatchModalTab = "disperse" | "consolidate" | "rent" | "evacuate";

const NATIVE_SOL_MINT = "So11111111111111111111111111111111111111112";

interface AggregatedClusterAsset {
  mint: string;
  symbol: string;
  name: string;
  logoUri?: string;
  amount: number;
  valueUsd: number;
}

export function WalletClusterDetailPanel({
  cluster,
  wallets,
  balances,
  vaultLocked = false,
  busy,
  t,
  onSelectWallet,
  onDeriveWallet,
  onRenameCluster,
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
  onRenameCluster?: (clusterId: string, name: string) => Promise<void>;
  onOpenBackup: () => void;
  onToggleFreeze: () => void;
  onOpenBatchTab: (tab: BatchModalTab) => void;
}) {
  const [renaming, setRenaming] = useState(false);
  const [renameDraft, setRenameDraft] = useState("");
  const [copiedMint, setCopiedMint] = useState("");

  const members = useMemo(
    () => wallets.filter((w) => cluster.walletIds.includes(w.id)),
    [wallets, cluster],
  );
  const rpcCluster = members[0]?.rpc.cluster || "mainnet-beta";

  const stats = useMemo(() => {
    let totalSol = 0;
    let totalUsd = 0;
    let dailySpentSol = 0;
    let activeCount = 0;
    const rawSlices: { label: string; value: number; display: string }[] = [];
    const assetMap = new Map<string, AggregatedClusterAsset>();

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
          display:
            usd > 0
              ? formatUsdValue(usd)
              : `${formatReadableAmount(String(sol))} SOL`,
        });
      }
      if (b && Number.isFinite(sol) && sol > 0) {
        const cur = assetMap.get(NATIVE_SOL_MINT) ?? {
          mint: NATIVE_SOL_MINT,
          symbol: "SOL",
          name: "Solana",
          logoUri: "/wen/sol-icon.svg",
          amount: 0,
          valueUsd: 0,
        };
        cur.amount += sol;
        cur.valueUsd += b.solValueUsd || 0;
        assetMap.set(NATIVE_SOL_MINT, cur);
      }
      for (const tok of b?.tokens ?? []) {
        const amt = Number(tok.amountHuman || "0");
        if (!Number.isFinite(amt) || amt <= 0) continue;
        const cur = assetMap.get(tok.mint) ?? {
          mint: tok.mint,
          symbol: tok.symbol || shortAddress(tok.mint, 4, 4),
          name: tok.name || tok.symbol || shortAddress(tok.mint, 4, 4),
          logoUri: tok.logoUri,
          amount: 0,
          valueUsd: 0,
        };
        cur.amount += amt;
        cur.valueUsd += tok.valueUsd || 0;
        assetMap.set(tok.mint, cur);
      }
    }
    const denom = rawSlices.reduce((s, r) => s + r.value, 0);
    let slices: DonutSlice[] =
      denom > 0
        ? rawSlices.map((r, i) => ({
            label: r.label,
            pct: Math.max(0.5, (r.value / denom) * 100),
            display: r.display,
            color: DONUT_PALETTE[i % DONUT_PALETTE.length],
          }))
        : [];
    if (slices.length === 0 && members.length > 0) {
      const equalPct = 100 / members.length;
      slices = members.slice(0, 5).map((m, i) => ({
        label: m.name,
        pct: equalPct,
        display: `${equalPct.toFixed(0)}%`,
        color: DONUT_PALETTE[i % DONUT_PALETTE.length],
      }));
    }
    const assets = Array.from(assetMap.values()).sort(
      (a, b) => b.valueUsd - a.valueUsd || b.amount - a.amount,
    );
    return {
      totalSol,
      totalUsd,
      dailySpentSol,
      activeCount,
      slices,
      assets,
    };
  }, [members, balances]);

  async function submitRename(e: FormEvent) {
    e.preventDefault();
    const next = renameDraft.trim();
    if (!next || next === cluster.name || !onRenameCluster) {
      setRenaming(false);
      return;
    }
    try {
      await onRenameCluster(cluster.id, next);
      setRenaming(false);
    } catch {
      // parent error state surfaces notice
    }
  }

  async function copyMint(mint: string) {
    try {
      await navigator.clipboard.writeText(mint);
      setCopiedMint(mint);
      window.setTimeout(() => setCopiedMint(""), 1400);
    } catch {
      // ignore clipboard restrictions
    }
  }

  return (
    <section className="wt-wmain" aria-label={t("Wallet Cluster")}>
      <div className="wt-wpanel wt-whero">
        <div className="wt-whero-top">
          <div className="wt-whero-id">
            <Layers size={16} aria-hidden="true" />
            {renaming ? (
              <form
                className="wt-rename-inline"
                onSubmit={(e) => void submitRename(e)}
              >
                <input
                  type="text"
                  className="wt-rename-input"
                  aria-label={t("Cluster name")}
                  value={renameDraft}
                  onChange={(e) => setRenameDraft(e.target.value)}
                  maxLength={64}
                  autoFocus
                  onKeyDown={(e) => {
                    if (e.key === "Escape") setRenaming(false);
                  }}
                />
                <button
                  type="submit"
                  className="f-icon-btn"
                  aria-label={t("Save")}
                  disabled={busy || !renameDraft.trim()}
                >
                  <Check size={13} aria-hidden="true" />
                </button>
              </form>
            ) : (
              <>
                <h2>{cluster.name}</h2>
                {onRenameCluster && (
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={t("Rename cluster")}
                    data-tooltip={t("Rename cluster")}
                    disabled={busy}
                    onClick={() => {
                      setRenameDraft(cluster.name);
                      setRenaming(true);
                    }}
                  >
                    <Pencil size={12} aria-hidden="true" />
                  </button>
                )}
              </>
            )}
            <WalletRoleIcon role={cluster.role} t={t} />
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
              <span>{t("Backup")}</span>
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
                  goalObjective: `Coordinate ${cluster.name} (${members.length} wallets) under cluster risk caps`,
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

        <div className="wt-summary-donut-row">
          <div className="wt-wkpibar">
            <div className="wt-wkpi">
              <span>{t("Total SOL")}</span>
              <strong
                className="f-mono"
                data-tooltip={`${stats.totalSol.toFixed(9)} SOL`}
              >
                {`${formatReadableAmount(String(stats.totalSol))} SOL`}
              </strong>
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
              <strong
                className="f-mono"
                data-tooltip={`${stats.dailySpentSol.toFixed(9)} SOL`}
              >
                {`${formatReadableAmount(String(stats.dailySpentSol))} SOL`}
              </strong>
            </div>
          </div>
          {stats.slices.length > 0 && (
            <WalletDonutChart
              slices={stats.slices}
              centerTop={
                stats.totalUsd > 0
                  ? formatUsdValue(stats.totalUsd)
                  : `${formatReadableAmount(String(stats.totalSol))} SOL`
              }
              centerSub={t("Swarm")}
              size={96}
            />
          )}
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

      {stats.assets.length > 0 && (
        <div className="wt-wpanel">
          <div className="wt-wcard-head">
            <h3>{t("Cluster Allocation")}</h3>
            <span className="f-pill f-mono">{`${stats.assets.length} ${t("assets")}`}</span>
          </div>
          <div className="wt-hairline-table">
            {stats.assets.map((a) => (
              <div key={a.mint} className="wt-hairline-row wt-tok-row">
                <div className="wt-tok-left">
                  <TokenAvatar
                    mint={a.mint}
                    symbol={a.symbol}
                    logoUri={a.logoUri}
                    size={28}
                  />
                  <div className="wt-tok-meta">
                    <div className="wt-tok-title">
                      <strong>{a.symbol}</strong>
                      <span className="wt-wmeta-note">{a.name}</span>
                    </div>
                    <div className="wt-tok-mint-row">
                      <button
                        type="button"
                        className="wt-tok-mint-btn"
                        data-tooltip={a.mint}
                        onClick={() => void copyMint(a.mint)}
                      >
                        <span>{shortAddress(a.mint, 4, 4)}</span>
                        {copiedMint === a.mint ? (
                          <Check size={10} aria-hidden="true" />
                        ) : (
                          <Copy size={10} aria-hidden="true" />
                        )}
                      </button>
                      <a
                        className="wt-tok-ext-link"
                        href={solscanTokenUrl(a.mint, rpcCluster)}
                        target="_blank"
                        rel="noopener noreferrer"
                        data-tooltip={t("View on Solscan")}
                        aria-label={t("View on Solscan")}
                      >
                        <ExternalLink size={10} aria-hidden="true" />
                      </a>
                    </div>
                  </div>
                </div>
                <div className="wt-tok-val f-mono">
                  <strong data-tooltip={`${a.amount} ${a.symbol}`}>
                    {`${formatReadableAmount(String(a.amount))} ${a.symbol}`}
                  </strong>
                  {a.valueUsd > 0 && (
                    <span className="wt-wmeta-note">
                      {formatUsdValue(a.valueUsd)}
                    </span>
                  )}
                </div>
              </div>
            ))}
          </div>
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
                  <td
                    className="f-mono"
                    data-tooltip={w.derivationPath || undefined}
                  >
                    {idx + 1}
                  </td>
                  <td>
                    <span className="wt-winline-badge">
                      <WalletRoleIcon
                        role={w.role}
                        custody={w.custody}
                        compact
                        t={t}
                      />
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
                    </span>
                  </td>
                  <td className="f-mono" data-tooltip={w.publicKey}>
                    {shortAddress(w.publicKey, 6, 4)}
                  </td>
                  <td
                    className="f-mono"
                    data-tooltip={b ? `${b.sol} SOL` : undefined}
                  >
                    {b
                      ? `${formatReadableAmount(b.sol)} SOL${b.totalUsd ? ` · ${formatUsdValue(b.totalUsd)}` : ""}`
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
