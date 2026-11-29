import { useMemo, useState } from "react";
import { Check, Copy } from "../../icons";
import type {
  AuditEntry,
  LedgerEntry,
  SolanaWallet,
  WalletReview,
} from "../../wallets";
import {
  auditActionLabel,
  formatSolFromLamports,
  ledgerStateLabel,
  operationLabel,
  resolveRecipientLabel,
  reviewStatusLabel,
  shortAddress,
} from "./wallet-helpers";

type ActivityFilter = "all" | "pending" | "transfers" | "security";

export function WalletActivityTab({
  wallets,
  reviews,
  ledger,
  audit,
  busy,
  t,
  onExecuteReview,
  onCheckStatus,
}: {
  wallets: SolanaWallet[];
  reviews: WalletReview[];
  ledger: LedgerEntry[];
  audit: AuditEntry[];
  busy: boolean;
  t: (key: string) => string;
  onExecuteReview: (rev: WalletReview) => Promise<void>;
  onCheckStatus: (entry: LedgerEntry) => Promise<void>;
}) {
  const [filter, setFilter] = useState<ActivityFilter>("all");
  const [copiedSig, setCopiedSig] = useState("");

  const pendingReviews = useMemo(
    () => reviews.filter((r) => r.status === "prepared"),
    [reviews],
  );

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
    }
    if (filter === "all" || filter === "security") {
      for (const au of audit) {
        out.push({ kind: "audit", ts: au.timestamp, data: au });
      }
    }
    return out.sort((a, b) => b.ts - a.ts);
  }, [filter, reviews, pendingReviews, ledger, audit]);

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
      </div>

      {items.length === 0 ? (
        <div className="wt-wempty-inline">{t("No activity yet")}</div>
      ) : (
        <div className="wt-hairline-table">
          {items.map((item) => {
            const timeStr = new Date(item.ts * 1000).toLocaleTimeString([], {
              hour: "2-digit",
              minute: "2-digit",
            });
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
              return (
                <div className="wt-wact-row" key={`led-${le.id}`}>
                  <div className="wt-wact-main">
                    <strong>{operationLabel(le.operation)}</strong>
                    <span className="wt-wmeta-note">
                      {`${timeStr} · ${resolveRecipientLabel(le.destination, wallets)}`}
                    </span>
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
                    ) : null}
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
