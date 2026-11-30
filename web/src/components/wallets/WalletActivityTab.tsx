import { useMemo, useState } from "react";
import {
  ArrowDownLeft,
  ArrowLeftRight,
  ArrowUpRight,
  Check,
  Copy,
  ExternalLink,
  RefreshCw,
} from "../../icons";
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
} from "./wallet-helpers";

type ActivityFilter = "all" | "pending" | "transfers" | "security";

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
    if (filter === "all" || filter === "transfers") {
      for (const le of ledger) {
        out.push({ kind: "ledger", ts: le.createdAt, data: le });
      }
      for (const tx of history) {
        if (!ledgerSigs.has(tx.signature)) {
          out.push({ kind: "onchain", ts: tx.blockTime, data: tx });
        }
      }
    }
    if (filter === "all" || filter === "security") {
      for (const au of audit) {
        out.push({ kind: "audit", ts: au.timestamp, data: au });
      }
    }
    return out.sort((a, b) => b.ts - a.ts);
  }, [filter, reviews, pendingReviews, ledger, history, ledgerSigs, audit]);

  return (
    <section className="wt-wcard" aria-label={t("Activity")}>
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
              { id: "transfers", label: t("Transfers") },
              { id: "security", label: t("Security") },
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
            title={t("Refresh activity")}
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
        <div className="wt-hairline-table">
          {items.map((item) => {
            const timeStr = formatDateTime(item.ts);
            if (item.kind === "review") {
              const rv = item.data;
              const statusText = reviewStatusLabel(rv.status, rv.simulationOk);
              return (
                <div className="wt-wact-row" key={`rev-${rv.id}`}>
                  <div className="wt-wact-main">
                    <strong>
                      {`${operationLabel(rv.operation)} · ${rv.amountHuman} ${rv.symbol || "SOL"}`}
                    </strong>
                    <span className="wt-wmeta-note">
                      {`${timeStr} · ${resolveRecipientLabel(rv.destination, wallets)} · ~${formatSolFromLamports(rv.estimatedFeeLamports)} SOL fee`}
                    </span>
                    {!rv.simulationOk && rv.simulationError && (
                      <span className="wt-wact-err">{rv.simulationError}</span>
                    )}
                  </div>
                  <div className="wt-wact-right">
                    <span
                      className={`f-pill${!rv.simulationOk ? " is-danger" : rv.status === "prepared" ? " is-warn" : " is-ok"}`}
                    >
                      {t(statusText)}
                    </span>
                    {rv.status === "prepared" && (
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
                    )}
                  </div>
                </div>
              );
            }

            if (item.kind === "ledger") {
              const le = item.data;
              const needsCheck =
                le.state === "broadcast" || le.state === "unknown";
              const amtLabel = formatLedgerAssetAmount(le.asset, le.amountRaw);
              const matchedTx = le.txSignature
                ? historyBySig.get(le.txSignature)
                : undefined;
              return (
                <div className="wt-wact-row" key={`led-${le.id}`}>
                  <div className="wt-wact-main">
                    <strong>
                      {amtLabel
                        ? `${operationLabel(le.operation)} · ${amtLabel}`
                        : operationLabel(le.operation)}
                    </strong>
                    <span className="wt-wmeta-note">
                      {`${timeStr} · ${resolveRecipientLabel(le.destination, wallets)}`}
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
                  <div className="wt-wact-right">
                    <span
                      className={`f-pill${le.state === "confirmed" ? " is-ok" : le.state === "failed" ? " is-danger" : " is-warn"}`}
                    >
                      {t(ledgerStateLabel(le.state))}
                    </span>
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
                      <>
                        <button
                          type="button"
                          className="wt-btn-soft f-mono"
                          title={le.txSignature}
                          onClick={() => void copySignature(le.txSignature!)}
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
                          title={t("View on Solscan")}
                        >
                          <ExternalLink size={12} aria-hidden="true" />
                        </a>
                      </>
                    ) : null}
                  </div>
                </div>
              );
            }

            if (item.kind === "onchain") {
              const tx = item.data;
              const solNum = Number(tx.solDeltaLamports || "0");
              const deltas = tx.tokenDeltas ?? [];
              const DirIcon =
                tx.direction === "in"
                  ? ArrowDownLeft
                  : tx.direction === "swap"
                    ? ArrowLeftRight
                    : ArrowUpRight;
              return (
                <div className="wt-wact-row" key={`tx-${tx.signature}`}>
                  <div className="wt-wact-main">
                    <strong className="wt-wact-title">
                      <DirIcon size={13} aria-hidden="true" />
                      <span>{t(directionLabel(tx.direction))}</span>
                      {solNum !== 0 && (
                        <span
                          className={`f-mono${solNum > 0 ? " wt-tok-chg is-up" : ""}`}
                        >
                          {formatSignedSolFromLamports(tx.solDeltaLamports)}
                        </span>
                      )}
                    </strong>
                    <span className="wt-wmeta-note">
                      {tx.counterparty
                        ? `${timeStr} · ${resolveRecipientLabel(tx.counterparty, wallets)}`
                        : timeStr}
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
                  <div className="wt-wact-right">
                    <span
                      className={`f-pill${tx.status === "confirmed" ? " is-ok" : " is-danger"}`}
                    >
                      {t(tx.status === "confirmed" ? "Confirmed" : "Failed")}
                    </span>
                    <button
                      type="button"
                      className="wt-btn-soft f-mono"
                      title={tx.signature}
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
                      href={solscanTxUrl(tx.signature, tx.cluster || cluster)}
                      target="_blank"
                      rel="noopener noreferrer"
                      aria-label={t("View on Solscan")}
                      title={t("View on Solscan")}
                    >
                      <ExternalLink size={12} aria-hidden="true" />
                    </a>
                  </div>
                </div>
              );
            }

            const au = item.data;
            return (
              <div className="wt-wact-row" key={`aud-${au.id}`}>
                <div className="wt-wact-main">
                  <strong>{t(auditActionLabel(au.action))}</strong>
                  <span className="wt-wmeta-note">{`${timeStr} · ${au.summary}`}</span>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
