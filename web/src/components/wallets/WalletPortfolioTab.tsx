import { useMemo } from "react";
import { ArrowLeftRight, Pickaxe, TrendingUp } from "../../icons";
import type {
  LedgerEntry,
  OnchainTxRecord,
  SolanaWallet,
  WalletBalanceResult,
} from "../../wallets";
import { DONUT_PALETTE, WalletDonutChart } from "./WalletDonutChart";
import {
  formatLedgerAssetAmount,
  formatUsdValue,
  operationLabel,
  shortAddress,
} from "./wallet-helpers";

export function WalletPortfolioTab({
  wallet,
  balance,
  ledger,
  history,
  t,
  onOpenSwap,
  onNavigate,
}: {
  wallet: SolanaWallet;
  balance?: WalletBalanceResult;
  ledger: LedgerEntry[];
  history: OnchainTxRecord[];
  t: (key: string) => string;
  onOpenSwap?: () => void;
  onNavigate: (dest: "mine" | "trade") => void;
}) {
  const analytics = useMemo(() => {
    let inflowLamports = 0;
    let outflowLamports = 0;
    let feesLamports = 0;
    let swapsCount = 0;
    let miningCount = 0;
    let claimCount = 0;
    const points: { ts: number; cumulativeSol: number }[] = [];

    const chronological = [...history].sort(
      (a, b) => a.blockTime - b.blockTime,
    );
    let runningSol = 0;
    for (const tx of chronological) {
      const delta = Number(tx.solDeltaLamports || 0);
      const fee = Number(tx.feeLamports || 0);
      if (delta > 0) inflowLamports += delta;
      if (delta < 0) outflowLamports += Math.abs(delta);
      if (Number.isFinite(fee) && fee > 0) feesLamports += fee;
      if (tx.direction === "swap") swapsCount++;
      runningSol += delta / 1e9;
      points.push({ ts: tx.blockTime, cumulativeSol: runningSol });
    }
    for (const le of ledger) {
      const op = (le.operation || "").toLowerCase();
      if (op.includes("swap")) swapsCount++;
      if (op.includes("wen.") || op.includes("commit") || op.includes("reveal"))
        miningCount++;
      if (op.includes("claim")) claimCount++;
      if (le.asset === "SOL") {
        const amt = Number(le.amountRaw || "0");
        if (
          Number.isFinite(amt) &&
          amt > 0 &&
          !history.some((h) => h.signature === le.txSignature)
        ) {
          outflowLamports += amt;
        }
      }
    }
    const netLamports = inflowLamports - outflowLamports;
    return {
      inflowSol: inflowLamports / 1e9,
      outflowSol: outflowLamports / 1e9,
      netSol: netLamports / 1e9,
      feesSol: feesLamports / 1e9,
      swapsCount,
      miningCount,
      claimCount,
      txCount: Math.max(history.length, ledger.length),
      points,
    };
  }, [ledger, history]);

  const donutSlices = useMemo(() => {
    if (!balance?.totalUsd || balance.totalUsd <= 0) return [];
    const slices: {
      label: string;
      pct: number;
      display: string;
      color: string;
    }[] = [];
    if (balance.solValueUsd && balance.solValueUsd > 0) {
      slices.push({
        label: "SOL",
        pct: (balance.solValueUsd / balance.totalUsd) * 100,
        display: formatUsdValue(balance.solValueUsd),
        color: DONUT_PALETTE[0],
      });
    }
    const sorted = [...(balance.tokens ?? [])]
      .filter((tok) => typeof tok.valueUsd === "number" && tok.valueUsd > 0)
      .sort((a, b) => (b.valueUsd ?? 0) - (a.valueUsd ?? 0));
    sorted.slice(0, 3).forEach((tok, idx) => {
      const sym = tok.symbol || shortAddress(tok.mint, 3, 3);
      const usd = tok.valueUsd ?? 0;
      slices.push({
        label: sym,
        pct: (usd / balance.totalUsd!) * 100,
        display: formatUsdValue(usd),
        color: DONUT_PALETTE[(idx + 1) % DONUT_PALETTE.length],
      });
    });
    const usedPct = slices.reduce((acc, s) => acc + s.pct, 0);
    if (usedPct < 98.5 && sorted.length > 3) {
      const remPct = Math.max(0, 100 - usedPct);
      slices.push({
        label: t("Other"),
        pct: remPct,
        display: formatUsdValue((balance.totalUsd * remPct) / 100),
        color: DONUT_PALETTE[4],
      });
    }
    return slices;
  }, [balance, t]);

  const flowPath = useMemo(() => {
    const pts = analytics.points;
    if (pts.length < 2) return null;
    const minY = Math.min(...pts.map((p) => p.cumulativeSol));
    const maxY = Math.max(...pts.map((p) => p.cumulativeSol));
    const span = maxY - minY || 1;
    const coords = pts.map((p, idx) => {
      const x = (idx / (pts.length - 1)) * 280;
      const y = 62 - ((p.cumulativeSol - minY) / span) * 52;
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    });
    return {
      line: coords.join(" "),
      positive: pts[pts.length - 1].cumulativeSol >= 0,
    };
  }, [analytics.points]);

  const pnl24h = useMemo(() => {
    if (!balance?.totalUsd || balance.totalUsd <= 0) {
      return { usdDelta: 0, pctDelta: null as number | null };
    }
    let delta = 0;
    if (balance.solValueUsd && typeof balance.solChange24hPct === "number") {
      const prev = balance.solValueUsd / (1 + balance.solChange24hPct / 100);
      if (Number.isFinite(prev)) delta += balance.solValueUsd - prev;
    }
    for (const tok of balance.tokens ?? []) {
      if (tok.valueUsd && typeof tok.change24hPct === "number") {
        const prev = tok.valueUsd / (1 + tok.change24hPct / 100);
        if (Number.isFinite(prev)) delta += tok.valueUsd - prev;
      }
    }
    const base = balance.totalUsd - delta;
    const pctDelta = base > 0 ? (delta / base) * 100 : null;
    return { usdDelta: delta, pctDelta };
  }, [balance]);

  const journalRows = useMemo(() => {
    return ledger.slice(0, 8).map((le) => ({
      id: le.id,
      ts: le.createdAt,
      action: operationLabel(le.operation),
      amount: formatLedgerAssetAmount(le.asset, le.amountRaw) || "—",
      state: le.state,
    }));
  }, [ledger]);

  const isMining = wallet.role === "mining";
  const isVault = wallet.role === "vault";

  return (
    <div className="wt-wtab-stack">
      <section className="wt-wcard" aria-label={t("Portfolio")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            {isMining ? (
              <Pickaxe size={15} aria-hidden="true" />
            ) : (
              <TrendingUp size={15} aria-hidden="true" />
            )}
            <h3>
              {isMining
                ? t("Mining Performance")
                : isVault
                  ? t("Vault Treasury")
                  : t("Trading Portfolio")}
            </h3>
          </div>
          <div className="wt-rail-btns">
            {onOpenSwap && (
              <button
                type="button"
                className="wt-btn-soft"
                onClick={onOpenSwap}
              >
                <ArrowLeftRight size={12} aria-hidden="true" />
                <span>{t("Swap")}</span>
              </button>
            )}
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => onNavigate(isMining ? "mine" : "trade")}
            >
              <span>{t(isMining ? "Open Mine" : "Open Trade")}</span>
            </button>
          </div>
        </div>

        <div className="wt-woverview-kpis">
          <div className="wt-wkpi">
            <span>{t("Total Value")}</span>
            <strong className="f-mono">
              {balance?.totalUsd ? formatUsdValue(balance.totalUsd) : "—"}
            </strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("Net SOL flow")}</span>
            <strong
              className={`f-mono ${analytics.netSol >= 0 ? "is-up" : "is-down"}`}
            >
              {`${analytics.netSol >= 0 ? "+" : ""}${analytics.netSol.toFixed(4)} SOL`}
            </strong>
          </div>
          <div className="wt-wkpi">
            <span>{isMining ? t("Claims / Rounds") : t("Swaps / Fees")}</span>
            <strong className="f-mono">
              {isMining
                ? `${analytics.claimCount} / ${analytics.miningCount}`
                : `${analytics.swapsCount} / ${analytics.feesSol.toFixed(4)} SOL`}
            </strong>
          </div>
        </div>

        <div className="wt-wkpibar">
          <div className="wt-wkpi">
            <span>{t("24h Change")}</span>
            <strong
              className={`f-mono ${pnl24h.usdDelta >= 0 ? "is-up" : "is-down"}`}
            >
              {pnl24h.pctDelta !== null
                ? `${pnl24h.usdDelta >= 0 ? "+" : ""}${formatUsdValue(pnl24h.usdDelta)} (${pnl24h.pctDelta >= 0 ? "+" : ""}${pnl24h.pctDelta.toFixed(1)}%)`
                : "—"}
            </strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("Inflow")}</span>
            <strong className="f-mono">{`+${analytics.inflowSol.toFixed(4)} SOL`}</strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("Outflow")}</span>
            <strong className="f-mono">{`-${analytics.outflowSol.toFixed(4)} SOL`}</strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("Holdings")}</span>
            <strong className="f-mono">
              {String((balance?.tokens?.length ?? 0) + 1)}
            </strong>
          </div>
        </div>

        {flowPath && (
          <div className="wt-port-chart-box">
            <span className="wt-wmeta-note">{t("Cumulative SOL flow")}</span>
            <svg
              viewBox="0 0 280 70"
              className="wt-port-spark"
              aria-label={t("Cumulative SOL flow")}
            >
              <polyline
                fill="none"
                stroke={flowPath.positive ? "var(--wt-ok)" : "var(--wt-danger)"}
                strokeWidth="2"
                points={flowPath.line}
              />
            </svg>
          </div>
        )}

        {donutSlices.length > 0 && (
          <WalletDonutChart
            slices={donutSlices}
            centerTop={
              balance?.totalUsd ? formatUsdValue(balance.totalUsd) : "—"
            }
            centerSub={t("Total")}
            title={t("Asset allocation")}
          />
        )}
      </section>

      <section className="wt-wcard" aria-label={t("Journal")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <h3>{t("Journal")}</h3>
            <span className="f-pill">{journalRows.length}</span>
          </div>
        </div>
        {journalRows.length === 0 ? (
          <div className="wt-wempty-inline">{t("No activity yet")}</div>
        ) : (
          <div className="wt-act-table-scroll">
            <table className="wt-act-table">
              <thead>
                <tr>
                  <th>{t("Action")}</th>
                  <th>{t("Amount")}</th>
                  <th>{t("Status")}</th>
                </tr>
              </thead>
              <tbody>
                {journalRows.map((row) => (
                  <tr key={row.id}>
                    <th scope="row">{row.action}</th>
                    <td className="f-mono">{row.amount}</td>
                    <td>
                      <span
                        className={`f-pill${row.state === "confirmed" ? " is-ok" : row.state === "failed" ? " is-danger" : " is-warn"}`}
                      >
                        {row.state}
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}
