import { useEffect, useState } from "react";
import { useCore } from "../../core";
import {
  Check,
  ExternalLink,
  KeyRound,
  RefreshCw,
  Shield,
  X,
  Zap,
} from "../../icons";
import type { PredictionMarket } from "../../news";
import {
  cancelPolymarketOrder,
  derivePolymarketL2Creds,
  fetchPolymarketBook,
  fetchPolymarketL2Status,
  fetchPolymarketOrders,
  submitPolymarketOrder,
  syncPolymarketOrders,
  type PolymarketBookResponse,
  type PolymarketL2Status,
  type PolymarketOrderRecord,
} from "../../predictions";
import { useUI } from "../../ui-preferences";
import { StepUpModal } from "../wallets/StepUpModal";
import { useWalletStepUp } from "../wallets/useWalletStepUp";

export function PolymarketTradeModal({
  market,
  onClose,
  onAutomate,
}: {
  market: PredictionMarket | null;
  onClose: () => void;
  onAutomate?: (market: PredictionMarket) => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const [loading, setLoading] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [data, setData] = useState<PolymarketBookResponse | null>(null);
  const [orders, setOrders] = useState<PolymarketOrderRecord[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const stepUp = useWalletStepUp({
    core,
    setBusy: setSubmitting,
    setError,
    t,
  });

  const [execMode, setExecMode] = useState<"paper" | "live">("paper");
  const [outcome, setOutcome] = useState<"YES" | "NO">("YES");
  const [side, setSide] = useState<"buy" | "sell">("buy");
  const [notionalUsd, setNotionalUsd] = useState("50");
  const [limitPrice, setLimitPrice] = useState("");
  const [walletId, setWalletId] = useState("");
  const [l2Status, setL2Status] = useState<PolymarketL2Status | null>(null);
  const [derivingL2, setDerivingL2] = useState(false);
  const [syncingOrders, setSyncingOrders] = useState(false);
  const [cancellingId, setCancellingId] = useState("");

  useEffect(() => {
    if (!market) return;
    let cancelled = false;
    setLoading(true);
    setError("");
    setNotice("");
    setExecMode("paper");
    setOutcome("YES");
    setSide("buy");
    setNotionalUsd("50");
    setLimitPrice("");

    Promise.all([
      fetchPolymarketBook(core, market.id, market.slug),
      fetchPolymarketOrders(core, market.id, 10),
    ])
      .then(([bookRes, ordRes]) => {
        if (cancelled) return;
        setData(bookRes);
        setOrders(ordRes.orders ?? []);
        const firstWallet = bookRes.evmWallets?.find((w) => !w.frozen);
        setWalletId(firstWallet?.id ?? "");
      })
      .catch((err) => {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : String(err));
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [core, market]);

  useEffect(() => {
    if (!market || execMode !== "live" || !walletId) {
      setL2Status(null);
      return;
    }
    let cancelled = false;
    fetchPolymarketL2Status(core, walletId, "polygon")
      .then((res) => {
        if (!cancelled) setL2Status(res.status ?? null);
      })
      .catch(() => {
        if (!cancelled) setL2Status(null);
      });
    return () => {
      cancelled = true;
    };
  }, [core, execMode, market, walletId]);

  if (!market) return null;

  const book = data?.book;
  const audit = data?.ruleAudit;
  const wallets = data?.evmWallets ?? [];

  const defaultPx =
    outcome === "YES"
      ? side === "buy"
        ? (book?.yesBestAsk ?? market.yesProb)
        : (book?.yesBestBid ?? market.yesProb)
      : side === "buy"
        ? (book?.noBestAsk ?? market.noProb)
        : (book?.noBestBid ?? market.noProb);

  async function handleDeriveL2() {
    if (!walletId) {
      setError(t("Select an EVM trading wallet for live execution."));
      return;
    }
    setDerivingL2(true);
    setError("");
    setNotice("");
    try {
      await stepUp.runWithStepUp(
        "polymarket-order",
        walletId,
        async (token) => {
          const res = await derivePolymarketL2Creds(
            core,
            walletId,
            "polygon",
            token,
          );
          setL2Status(res.status);
          setNotice(t("CLOB Key Ready"));
        },
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setDerivingL2(false);
    }
  }

  async function handleSyncOrders() {
    if (!walletId) return;
    setSyncingOrders(true);
    setError("");
    try {
      const res = await syncPolymarketOrders(core, walletId, "polygon");
      const targetId = book?.marketId || market?.id;
      const filtered = targetId
        ? (res.orders ?? []).filter((o) => o.marketId === targetId)
        : (res.orders ?? []);
      setOrders(filtered);
      setNotice(
        `${t("Open orders synced")}: ${res.sync.openCount} (${res.sync.updatedCount})`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSyncingOrders(false);
    }
  }

  async function handleCancelOrder(ord: PolymarketOrderRecord) {
    setCancellingId(ord.id);
    setError("");
    setNotice("");
    try {
      const applyCancel = (updated: PolymarketOrderRecord) => {
        setOrders((prev) =>
          prev.map((item) => (item.id === updated.id ? updated : item)),
        );
        setNotice(t("Order cancelled"));
      };
      if (ord.executionMode === "live") {
        await stepUp.runWithStepUp(
          "polymarket-order",
          ord.walletId || walletId || "*",
          async (token) => {
            const res = await cancelPolymarketOrder(core, ord.id, token);
            applyCancel(res.order);
          },
        );
      } else {
        const res = await cancelPolymarketOrder(core, ord.id);
        applyCancel(res.order);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setCancellingId("");
    }
  }

  async function handleSubmit() {
    if (!market) return;
    const amt = Number(notionalUsd);
    if (!Number.isFinite(amt) || amt <= 0) {
      setError(t("Enter a positive USD amount."));
      return;
    }
    const px = limitPrice.trim() ? Number(limitPrice) : undefined;
    setSubmitting(true);
    setError("");
    setNotice("");
    try {
      const payload = {
        marketId: book?.marketId || market.id,
        slug: book?.slug || market.slug,
        question: book?.question || market.question,
        outcome,
        side,
        notionalUsd: amt,
        limitPrice: px,
        executionMode: execMode,
        walletId: execMode === "live" ? walletId : undefined,
        network: "polygon" as const,
      };
      if (execMode === "live") {
        if (!walletId) {
          setError(t("Select an EVM trading wallet for live execution."));
          return;
        }
        await stepUp.runWithStepUp(
          "polymarket-order",
          walletId,
          async (token) => {
            const res = await submitPolymarketOrder(core, payload, token);
            setNotice(
              `${res.order.side.toUpperCase()} ${res.order.outcome} $${res.order.notionalUsd.toFixed(2)} @ ${res.order.limitPrice.toFixed(2)} (${res.order.status})`,
            );
            const refreshed = await fetchPolymarketOrders(
              core,
              payload.marketId,
              10,
            );
            setOrders(refreshed.orders ?? []);
          },
        );
      } else {
        const res = await submitPolymarketOrder(core, payload);
        setNotice(
          `${res.order.side.toUpperCase()} ${res.order.outcome} $${res.order.notionalUsd.toFixed(2)} @ ${res.order.limitPrice.toFixed(2)} (${res.order.status})`,
        );
        const refreshed = await fetchPolymarketOrders(
          core,
          payload.marketId,
          10,
        );
        setOrders(refreshed.orders ?? []);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      className="nws-modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={t("Polymarket CLOB Order")}
      onClick={onClose}
    >
      <div
        className="f-panel nws-poly-modal"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="nws-poly-head">
          <div className="nws-poly-title-col">
            <strong>{book?.question || market.question}</strong>
            <div className="nws-poly-sub f-mono">
              <span>Polymarket CLOB V2</span>
              {book && (
                <>
                  <span>
                    YES {(book.yesBestBid * 100).toFixed(0)}¢ /{" "}
                    {(book.yesBestAsk * 100).toFixed(0)}¢
                  </span>
                  <span>
                    {t("Spread")} {book.spreadPct.toFixed(1)}%
                  </span>
                </>
              )}
              {book?.url && (
                <a
                  href={book.url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="nws-poly-ext"
                >
                  <ExternalLink size={11} aria-hidden="true" />
                </a>
              )}
            </div>
          </div>
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Close")}
            onClick={onClose}
          >
            <X size={14} aria-hidden="true" />
          </button>
        </div>

        {loading ? (
          <div className="nws-poly-loading">{t("Hydrating CLOB & rules…")}</div>
        ) : (
          <div className="nws-poly-body">
            {audit && (
              <div
                className={`nws-poly-audit ${audit.passed ? "is-pass" : "is-veto"}`}
              >
                <div className="nws-poly-audit-head">
                  <Shield size={13} aria-hidden="true" />
                  <span
                    className={`f-pill ${audit.passed ? "is-ok" : "is-danger"}`}
                  >
                    {audit.passed
                      ? t("Rule audit passed")
                      : t("Rule audit veto")}
                  </span>
                  {audit.code && (
                    <span className="f-pill f-mono">{audit.code}</span>
                  )}
                </div>
                <p className="nws-poly-audit-summary">{audit.summary}</p>
              </div>
            )}

            {book?.rulesPrimary && (
              <details className="nws-poly-rules">
                <summary>{t("Resolution rules")}</summary>
                <p>{book.rulesPrimary}</p>
                {book.resolutionSource && (
                  <span className="f-mono nws-poly-source">
                    {t("Source")}: {book.resolutionSource}
                  </span>
                )}
              </details>
            )}

            <div className="nws-poly-controls">
              <div className="f-seg" role="group" aria-label={t("Execution")}>
                <button
                  type="button"
                  aria-pressed={execMode === "paper"}
                  onClick={() => setExecMode("paper")}
                >
                  {t("Paper")}
                </button>
                <button
                  type="button"
                  aria-pressed={execMode === "live"}
                  onClick={() => setExecMode("live")}
                >
                  {t("Live")}
                </button>
              </div>

              <div className="f-seg" role="group" aria-label={t("Outcome")}>
                <button
                  type="button"
                  aria-pressed={outcome === "YES"}
                  onClick={() => setOutcome("YES")}
                >
                  YES {((book?.yesBestAsk ?? market.yesProb) * 100).toFixed(0)}¢
                </button>
                <button
                  type="button"
                  aria-pressed={outcome === "NO"}
                  onClick={() => setOutcome("NO")}
                >
                  NO {((book?.noBestAsk ?? market.noProb) * 100).toFixed(0)}¢
                </button>
              </div>

              <div className="f-seg" role="group" aria-label={t("Side")}>
                <button
                  type="button"
                  aria-pressed={side === "buy"}
                  onClick={() => setSide("buy")}
                >
                  {t("Buy")}
                </button>
                <button
                  type="button"
                  aria-pressed={side === "sell"}
                  onClick={() => setSide("sell")}
                >
                  {t("Sell")}
                </button>
              </div>
            </div>

            <div className="nws-poly-fields">
              <label className="nws-poly-field">
                <span>{t("Notional USD")}</span>
                <input
                  type="number"
                  min="1"
                  step="5"
                  value={notionalUsd}
                  onChange={(e) => setNotionalUsd(e.target.value)}
                />
              </label>
              <label className="nws-poly-field">
                <span>{t("Limit Price")}</span>
                <input
                  type="number"
                  min="0.01"
                  max="0.99"
                  step="0.01"
                  placeholder={defaultPx.toFixed(2)}
                  value={limitPrice}
                  onChange={(e) => setLimitPrice(e.target.value)}
                />
              </label>
              {execMode === "live" && (
                <>
                  <label className="nws-poly-field nws-poly-field-wide">
                    <span>{t("EVM Signing Wallet")}</span>
                    <select
                      value={walletId}
                      onChange={(e) => setWalletId(e.target.value)}
                    >
                      {wallets.length === 0 ? (
                        <option value="">{t("No EVM trading wallet")}</option>
                      ) : (
                        wallets.map((w) => (
                          <option key={w.id} value={w.id} disabled={w.frozen}>
                            {w.name} ({w.address.slice(0, 6)}…
                            {w.address.slice(-4)})
                          </option>
                        ))
                      )}
                    </select>
                  </label>
                  {walletId && (
                    <div className="nws-poly-l2-row nws-poly-field-wide">
                      {l2Status?.derived ? (
                        <>
                          <span className="f-pill is-ok">
                            <Check size={11} aria-hidden="true" />
                            <span>{t("CLOB Key Ready")}</span>
                          </span>
                          {l2Status.apiKeyMasked && (
                            <span className="f-mono nws-poly-l2-mask">
                              {l2Status.apiKeyMasked}
                            </span>
                          )}
                        </>
                      ) : (
                        <>
                          <span className="nws-poly-l2-hint">
                            {t("CLOB L2 API key required")}
                          </span>
                          <button
                            type="button"
                            className="wt-btn-soft"
                            disabled={derivingL2 || submitting}
                            onClick={() => void handleDeriveL2()}
                          >
                            <KeyRound size={12} aria-hidden="true" />
                            <span>
                              {derivingL2
                                ? t("Deriving…")
                                : t("Derive CLOB Key")}
                            </span>
                          </button>
                        </>
                      )}
                    </div>
                  )}
                </>
              )}
            </div>

            {error && <div className="nws-poly-error">{error}</div>}
            {notice && <div className="nws-poly-notice">{notice}</div>}

            <div className="nws-poly-actions">
              <button
                type="button"
                className="f-btn-primary"
                disabled={
                  submitting ||
                  derivingL2 ||
                  (audit != null && !audit.passed) ||
                  (execMode === "live" && (!walletId || !l2Status?.derived))
                }
                onClick={() => void handleSubmit()}
              >
                {submitting
                  ? t("Submitting…")
                  : `${side === "buy" ? t("Buy") : t("Sell")} ${outcome} (${execMode === "paper" ? t("Paper") : t("Live")})`}
              </button>
              {onAutomate && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => {
                    onAutomate(market);
                    onClose();
                  }}
                >
                  <Zap size={12} aria-hidden="true" />
                  <span>{t("Automate")}</span>
                </button>
              )}
            </div>

            {orders.length > 0 && (
              <div className="nws-poly-orders">
                <div className="nws-poly-orders-head">
                  <span className="nws-poly-orders-title">
                    {t("Recent Orders")}
                  </span>
                  {execMode === "live" && walletId && l2Status?.derived && (
                    <button
                      type="button"
                      className="wt-btn-soft nws-poly-sync-btn"
                      title={t("Sync open orders")}
                      disabled={syncingOrders}
                      onClick={() => void handleSyncOrders()}
                    >
                      <RefreshCw size={11} aria-hidden="true" />
                      <span>{t("Sync")}</span>
                    </button>
                  )}
                </div>
                {orders.slice(0, 5).map((ord) => {
                  const cancellable =
                    ord.status !== "cancelled" &&
                    ord.status !== "closed_live" &&
                    ord.status !== "filled_live";
                  return (
                    <div key={ord.id} className="nws-poly-order-row f-mono">
                      <span
                        className={`f-pill ${ord.executionMode === "live" ? "is-warn" : "is-ok"}`}
                      >
                        {ord.executionMode}
                      </span>
                      <span>
                        {ord.side.toUpperCase()} {ord.outcome} $
                        {ord.notionalUsd.toFixed(2)} @{" "}
                        {ord.limitPrice.toFixed(2)}
                      </span>
                      <span>{ord.shares.toFixed(1)} sh</span>
                      {cancellable ? (
                        <button
                          type="button"
                          className="wt-btn-soft nws-poly-order-cancel"
                          disabled={cancellingId === ord.id}
                          onClick={() => void handleCancelOrder(ord)}
                        >
                          {t("Cancel")}
                        </button>
                      ) : (
                        <span className="f-pill nws-poly-order-status">
                          {ord.status}
                        </span>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </div>

      <StepUpModal
        mode={stepUp.stepUpMode}
        busy={submitting}
        passkeyEnabled={false}
        securityPosture={null}
        password={stepUp.stepUpPassword}
        confirmPassword={stepUp.stepUpPasswordConfirm}
        error={stepUp.stepUpError}
        summary={stepUp.stepUpSummary}
        technicalDetails={stepUp.stepUpTechDetails}
        onPasswordChange={stepUp.setStepUpPassword}
        onConfirmPasswordChange={stepUp.setStepUpPasswordConfirm}
        onSubmit={stepUp.handleSubmitStepUp}
        onSubmitPasskey={() => void stepUp.handleSubmitPasskeyStepUp()}
        onClose={stepUp.closeStepUpModal}
        t={t}
      />
    </div>
  );
}
