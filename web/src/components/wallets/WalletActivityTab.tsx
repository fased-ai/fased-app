import { useMemo, useState } from "react";
import { Check, Copy, ExternalLink, RefreshCw } from "../../icons";
import { ActionGlyph } from "../../pages/mine/mine-trading-ux";
import type {
  AuditEntry,
  LedgerEntry,
  OnchainTxRecord,
  SolanaWallet,
  WalletReview,
} from "../../wallets";
import { TokenAvatar } from "./TokenAvatar";
import {
  auditActionLabel,
  formatLedgerAssetAmount,
  formatSignedSolFromLamports,
  formatSolFromLamports,
  ledgerStateLabel,
  operationLabel,
  resolveRecipientLabel,
  reviewStatusLabel,
  shortAddress,
  solscanTxUrl,
  walletActivityVisual,
} from "./wallet-helpers";

type ActivityFilter =
  "all" | "pending" | "swaps" | "mining" | "transfers" | "security";

const NOISY_AUDIT_ACTIONS = new Set([
  "wallet_created",
  "policy_updated",
  "rpc_updated",
  "wallet_renamed",
  "connections_updated",
]);

function formatDateTime(unixSec: number): string {
  if (!unixSec) return "—";
  return new Date(unixSec * 1000).toLocaleString([], {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function directionLabel(dir: string): string {
  switch (dir) {
    case "in":
      return "Received";
    case "out":
      return "Sent";
    case "swap":
      return "Swap";
    case "self":
      return "Self transfer";
    default:
      return "On-chain transaction";
  }
}

export function WalletActivityTab({
  wallets,
  cluster,
  reviews,
  ledger,
  audit,
  history = [],
  busy,
  t,
  onExecuteReview,
  onCheckStatus,
  onRefreshHistory,
}: {
  wallets: SolanaWallet[];
  cluster?: string;
  reviews: WalletReview[];
  ledger: LedgerEntry[];
  audit: AuditEntry[];
  history?: OnchainTxRecord[];
  busy: boolean;
  t: (key: string) => string;
  onExecuteReview: (rev: WalletReview) => Promise<void>;
  onCheckStatus: (entry: LedgerEntry) => Promise<void>;
  onRefreshHistory?: () => Promise<void>;
}) {
  const [filter, setFilter] = useState<ActivityFilter>("all");
  const [copiedSig, setCopiedSig] = useState("");

  const pendingReviews = useMemo(
    () => reviews.filter((r) => r.status === "prepared"),
    [reviews],
  );

  const historyBySig = useMemo(() => {
    const map = new Map<string, OnchainTxRecord>();
    for (const tx of history) {
      if (tx.signature) map.set(tx.signature, tx);
    }
    return map;
  }, [history]);

  const ledgerSigs = useMemo(() => {
    const set = new Set<string>();
    for (const le of ledger) {
      if (le.txSignature) set.add(le.txSignature);
    }
    return set;
  }, [ledger]);

  async function copySignature(sig: string) {
    try {
      await navigator.clipboard.writeText(sig);
      setCopiedSig(sig);
      window.setTimeout(() => setCopiedSig(""), 1400);
    } catch {
      // ignore clipboard errors
    }
  }

  type FeedItem =
    | { kind: "review"; ts: number; data: WalletReview }
    | { kind: "ledger"; ts: number; data: LedgerEntry }
    | { kind: "onchain"; ts: number; data: OnchainTxRecord }
    | { kind: "audit"; ts: number; data: AuditEntry };

  const items = useMemo<FeedItem[]>(() => {
    const out: FeedItem[] = [];
    if (filter === "all" || filter === "pending") {
      for (const rv of filter === "pending" ? pendingReviews : reviews) {
        out.push({ kind: "review", ts: rv.createdAt, data: rv });
      }
    }
    if (
      filter === "all" ||
      filter === "transfers" ||
      filter === "swaps" ||
      filter === "mining"
    ) {
      for (const le of ledger) {
        const op = (le.operation || "").toLowerCase();
        if (filter === "swaps" && !op.includes("swap")) continue;
        if (
          filter === "mining" &&
          !op.includes("wen.") &&
          !op.includes("commit") &&
          !op.includes("reveal") &&
          !op.includes("claim")
        ) {
          continue;
        }
        out.push({ kind: "ledger", ts: le.createdAt, data: le });
      }
      for (const tx of history) {
        if (!ledgerSigs.has(tx.signature)) {
          if (filter === "swaps" && tx.direction !== "swap") continue;
          if (filter === "mining") continue;
          out.push({ kind: "onchain", ts: tx.blockTime, data: tx });
        }
      }
    }
    if (filter === "all" || filter === "security") {
      for (const au of audit) {
        if (filter === "all" && NOISY_AUDIT_ACTIONS.has(au.action)) continue;
        out.push({ kind: "audit", ts: au.timestamp, data: au });
      }
    }
    return out.sort((a, b) => b.ts - a.ts);
  }, [filter, reviews, pendingReviews, ledger, history, ledgerSigs, audit]);

  const flowStats = useMemo(() => {
    let inLamports = 0;
    let outLamports = 0;
    let feesLamports = 0;
    let swapCount = 0;
    let mineCount = 0;
    for (const tx of history) {
      const delta = Number(tx.solDeltaLamports || 0);
      const fee = Number(tx.feeLamports || 0);
      if (delta > 0) inLamports += delta;
      if (delta < 0) outLamports += Math.abs(delta);
      if (Number.isFinite(fee) && fee > 0) feesLamports += fee;
      if (tx.direction === "swap") swapCount++;
    }
    for (const le of ledger) {
      const op = (le.operation || "").toLowerCase();
      if (op.includes("swap")) swapCount++;
      if (op.includes("wen.") || op.includes("commit") || op.includes("claim"))
        mineCount++;
    }
    const totalFlow = inLamports + outLamports;
    const inPct =
      totalFlow > 0 ? Math.round((inLamports / totalFlow) * 100) : 50;
    return {
      inSol: (inLamports / 1e9).toFixed(3),
      outSol: (outLamports / 1e9).toFixed(3),
      feeSol: (feesLamports / 1e9).toFixed(4),
      inPct,
      swapCount,
      mineCount,
    };
  }, [history, ledger]);

  return (
    <section className="wt-wcard" aria-label={t("Activity")}>
      {(history.length > 0 || ledger.length > 0) && (
        <div className="wt-act-flow" aria-label={t("Activity summary")}>
          <div className="wt-act-flow-kpis f-mono">
            <span>{`${t("Inflow")}: +${flowStats.inSol} SOL`}</span>
            <span>{`${t("Outflow")}: -${flowStats.outSol} SOL`}</span>
            <span>{`${t("Fees")}: ${flowStats.feeSol} SOL`}</span>
            {flowStats.swapCount > 0 && (
              <span>{`${t("Swaps")}: ${flowStats.swapCount}`}</span>
            )}
            {flowStats.mineCount > 0 && (
              <span>{`${t("Mining")}: ${flowStats.mineCount}`}</span>
            )}
          </div>
          <div className="wt-act-flow-bar" aria-hidden="true">
            <i className="is-in" style={{ width: `${flowStats.inPct}%` }} />
            <i
              className="is-out"
              style={{ width: `${Math.max(0, 100 - flowStats.inPct)}%` }}
            />
          </div>
        </div>
      )}
      <div className="wt-wcard-head">
        <div
          className="wt-preset-chips"
          role="tablist"
          aria-label={t("Filter activity")}
        >
          {(
            [
              { id: "all", label: t("All") },
              {
                id: "pending",
                label:
                  pendingReviews.length > 0
                    ? `${t("Pending")} (${pendingReviews.length})`
                    : t("Pending"),
              },
              { id: "swaps", label: t("Swaps") },
              { id: "mining", label: t("Mining") },
              { id: "transfers", label: t("Transfers") },
              { id: "security", label: t("Audit") },
            ] as const
          ).map((f) => (
            <button
              key={f.id}
              type="button"
              role="tab"
              aria-selected={filter === f.id}
              aria-pressed={filter === f.id}
              onClick={() => setFilter(f.id)}
            >
              {f.label}
            </button>
          ))}
        </div>
        {onRefreshHistory && (
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Refresh activity")}
            data-tooltip={t("Refresh activity")}
            data-tooltip-align="right"
            disabled={busy}
            onClick={() => void onRefreshHistory()}
          >
            <RefreshCw size={13} aria-hidden="true" />
          </button>
        )}
      </div>

      {items.length === 0 ? (
        <div className="wt-wempty-inline">{t("No activity yet")}</div>
      ) : (
        <div className="wt-act-table-scroll">
          <table className="wt-act-table" aria-label={t("Wallet activity")}>
            <thead>
              <tr>
                <th>{t("Action")}</th>
                <th>{t("Details")}</th>
                <th>{t("Amount")}</th>
                <th>{t("Status")}</th>
                <th>{t("Tx")}</th>
              </tr>
            </thead>
            <tbody>
              {items.map((item) => {
                const timeStr = formatDateTime(item.ts);
                if (item.kind === "review") {
                  const rv = item.data;
                  const vis = walletActivityVisual(
                    "review",
                    rv.operation,
                    rv.simulationOk ? rv.status : "failed",
                  );
                  const statusText = reviewStatusLabel(
                    rv.status,
                    rv.simulationOk,
                  );
                  return (
                    <tr key={`rev-${rv.id}`}>
                      <th scope="row">
                        <span className="wt-act-action">
                          <ActionGlyph
                            kind={vis.icon}
                            tone={vis.tone}
                            size={12}
                          />
                          <span>{operationLabel(rv.operation)}</span>
                        </span>
                      </th>
                      <td>
                        <div className="wt-act-detail">
                          <span>
                            {`${timeStr} · ${resolveRecipientLabel(rv.destination, wallets)} · ~${formatSolFromLamports(rv.estimatedFeeLamports)} SOL`}
                          </span>
                          {!rv.simulationOk && rv.simulationError && (
                            <span className="wt-wact-err">
                              {rv.simulationError}
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="f-mono">
                        {`${rv.amountHuman} ${rv.symbol || "SOL"}`}
                      </td>
                      <td>
                        <span
                          className={`f-pill${!rv.simulationOk ? " is-danger" : rv.status === "prepared" ? " is-warn" : " is-ok"}`}
                        >
                          {t(statusText)}
                        </span>
                      </td>
                      <td className="wt-act-tx-cell">
                        {rv.status === "prepared" ? (
                          <button
                            type="button"
                            className="wt-btn-rose-sm"
                            disabled={busy || !rv.simulationOk}
                            onClick={() => void onExecuteReview(rv)}
                          >
                            {t(
                              rv.custody === "hardware_standard"
                                ? "Sign on Hardware"
                                : "Approve & Send",
                            )}
                          </button>
                        ) : (
                          "—"
                        )}
                      </td>
                    </tr>
                  );
                }

                if (item.kind === "ledger") {
                  const le = item.data;
                  const vis = walletActivityVisual(
                    "ledger",
                    le.operation,
                    le.state,
                  );
                  const needsCheck =
                    le.state === "broadcast" || le.state === "unknown";
                  const amtLabel = formatLedgerAssetAmount(
                    le.asset,
                    le.amountRaw,
                  );
                  const matchedTx = le.txSignature
                    ? historyBySig.get(le.txSignature)
                    : undefined;
                  return (
                    <tr key={`led-${le.id}`}>
                      <th scope="row">
                        <span className="wt-act-action">
                          <ActionGlyph
                            kind={vis.icon}
                            tone={vis.tone}
                            size={12}
                          />
                          <span>{operationLabel(le.operation)}</span>
                        </span>
                      </th>
                      <td>
                        <div
                          className="wt-act-detail"
                          data-tooltip={[
                            timeStr,
                            le.destination,
                            le.txSignature || "",
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                        >
                          <span>
                            {le.destination
                              ? `${t("To")} ${resolveRecipientLabel(le.destination, wallets)}`
                              : operationLabel(le.operation)}
                          </span>
                          {matchedTx?.tokenDeltas &&
                            matchedTx.tokenDeltas.length > 0 && (
                              <div className="wt-wact-deltas">
                                {matchedTx.tokenDeltas.map((td) => (
                                  <span
                                    key={`${le.id}-${td.mint}`}
                                    className="wt-wact-delta f-mono"
                                  >
                                    <TokenAvatar
                                      mint={td.mint}
                                      symbol={td.symbol}
                                      logoUri={td.logoUri}
                                      size={20}
                                    />
                                    <span>
                                      {`${td.deltaHuman} ${td.symbol || shortAddress(td.mint, 3, 3)}`}
                                    </span>
                                  </span>
                                ))}
                              </div>
                            )}
                          {le.error && (
                            <span className="wt-wact-err">{le.error}</span>
                          )}
                        </div>
                      </td>
                      <td className="f-mono">{amtLabel || "—"}</td>
                      <td>
                        <span
                          className={`f-pill${le.state === "confirmed" ? " is-ok" : le.state === "failed" ? " is-danger" : " is-warn"}`}
                        >
                          {t(ledgerStateLabel(le.state))}
                        </span>
                      </td>
                      <td className="wt-act-tx-cell">
                        {needsCheck ? (
                          <button
                            type="button"
                            className="wt-btn-soft"
                            disabled={busy}
                            onClick={() => void onCheckStatus(le)}
                          >
                            {t("Check status")}
                          </button>
                        ) : le.txSignature ? (
                          <span className="wt-act-sig-wrap">
                            <button
                              type="button"
                              className="wt-btn-soft f-mono"
                              data-tooltip={le.txSignature}
                              onClick={() =>
                                void copySignature(le.txSignature!)
                              }
                            >
                              <span>{shortAddress(le.txSignature, 4, 4)}</span>
                              {copiedSig === le.txSignature ? (
                                <Check size={11} aria-hidden="true" />
                              ) : (
                                <Copy size={11} aria-hidden="true" />
                              )}
                            </button>
                            <a
                              className="f-icon-btn"
                              href={solscanTxUrl(le.txSignature, cluster)}
                              target="_blank"
                              rel="noopener noreferrer"
                              aria-label={t("View on Solscan")}
                              data-tooltip={t("View on Solscan")}
                              data-tooltip-align="right"
                            >
                              <ExternalLink size={12} aria-hidden="true" />
                            </a>
                          </span>
                        ) : (
                          "—"
                        )}
                      </td>
                    </tr>
                  );
                }

                if (item.kind === "onchain") {
                  const tx = item.data;
                  const vis = walletActivityVisual(
                    "onchain",
                    tx.direction,
                    tx.status,
                  );
                  const solNum = Number(tx.solDeltaLamports || "0");
                  const deltas = tx.tokenDeltas ?? [];
                  return (
                    <tr key={`tx-${tx.signature}`}>
                      <th scope="row">
                        <span className="wt-act-action">
                          <ActionGlyph
                            kind={vis.icon}
                            tone={vis.tone}
                            size={12}
                          />
                          <span>{t(directionLabel(tx.direction))}</span>
                        </span>
                      </th>
                      <td>
                        <div
                          className="wt-act-detail"
                          data-tooltip={[
                            timeStr,
                            tx.counterparty || "",
                            tx.feeLamports
                              ? `${t("Fee")}: ${formatSolFromLamports(tx.feeLamports)} SOL`
                              : "",
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                        >
                          <span>
                            {tx.counterparty
                              ? `${tx.direction === "in" ? t("From") : t("To")} ${resolveRecipientLabel(tx.counterparty, wallets)}`
                              : t(directionLabel(tx.direction))}
                          </span>
                          {deltas.length > 0 && (
                            <div className="wt-wact-deltas">
                              {deltas.map((td) => (
                                <span
                                  key={`${tx.signature}-${td.mint}`}
                                  className="wt-wact-delta f-mono"
                                >
                                  <TokenAvatar
                                    mint={td.mint}
                                    symbol={td.symbol}
                                    logoUri={td.logoUri}
                                    size={20}
                                  />
                                  <span>
                                    {`${td.deltaHuman} ${td.symbol || shortAddress(td.mint, 3, 3)}`}
                                  </span>
                                </span>
                              ))}
                            </div>
                          )}
                          {tx.error && (
                            <span className="wt-wact-err">{tx.error}</span>
                          )}
                        </div>
                      </td>
                      <td
                        className={`f-mono${solNum > 0 ? " wt-tok-chg is-up" : ""}`}
                      >
                        {solNum !== 0
                          ? formatSignedSolFromLamports(tx.solDeltaLamports)
                          : "—"}
                      </td>
                      <td>
                        <span
                          className={`f-pill${tx.status === "confirmed" ? " is-ok" : " is-danger"}`}
                        >
                          {t(
                            tx.status === "confirmed" ? "Confirmed" : "Failed",
                          )}
                        </span>
                      </td>
                      <td className="wt-act-tx-cell">
                        <span className="wt-act-sig-wrap">
                          <button
                            type="button"
                            className="wt-btn-soft f-mono"
                            data-tooltip={tx.signature}
                            onClick={() => void copySignature(tx.signature)}
                          >
                            <span>{shortAddress(tx.signature, 4, 4)}</span>
                            {copiedSig === tx.signature ? (
                              <Check size={11} aria-hidden="true" />
                            ) : (
                              <Copy size={11} aria-hidden="true" />
                            )}
                          </button>
                          <a
                            className="f-icon-btn"
                            href={solscanTxUrl(
                              tx.signature,
                              tx.cluster || cluster,
                            )}
                            target="_blank"
                            rel="noopener noreferrer"
                            aria-label={t("View on Solscan")}
                            data-tooltip={t("View on Solscan")}
                            data-tooltip-align="right"
                          >
                            <ExternalLink size={12} aria-hidden="true" />
                          </a>
                        </span>
                      </td>
                    </tr>
                  );
                }

                const au = item.data;
                const vis = walletActivityVisual("audit", au.action, "ok");
                return (
                  <tr key={`aud-${au.id}`}>
                    <th scope="row">
                      <span className="wt-act-action">
                        <ActionGlyph
                          kind={vis.icon}
                          tone={vis.tone}
                          size={12}
                        />
                        <span>{t(auditActionLabel(au.action))}</span>
                      </span>
                    </th>
                    <td>
                      <div className="wt-act-detail" data-tooltip={timeStr}>
                        <span>{au.summary}</span>
                      </div>
                    </td>
                    <td className="f-mono">—</td>
                    <td>
                      <span className="f-pill is-ok">{t("Audit")}</span>
                    </td>
                    <td className="wt-act-tx-cell">—</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
