import { useEffect, useMemo, useState } from "react";
import { useCore } from "../../core";
import { CandlestickChart, X, Zap } from "../../icons";
import { fetchInstruments, type Instrument } from "../../market-data";
import { baseTickerFromSymbol, formatSignedDeltaPct } from "../../news";
import {
  getTradeAccounts,
  submitTradeOrder,
  selectedTradeAccount,
  type TradeAccountOption,
  type TradeOrderPlan,
  type TradeOrderRequest,
} from "../../trade-engine";
import { useUI } from "../../ui-preferences";
import { StepUpModal, type SummaryRow } from "../wallets/StepUpModal";
import { useWalletStepUp } from "../wallets/useWalletStepUp";
import { NewsReactionSparkline } from "./NewsReactionSparkline";

export interface NewsQuickTradeTarget {
  symbol: string;
  venue?: string;
  sentiment?: string;
  label?: string;
  headline?: string;
  publishedAt?: number;
  markPrice?: number;
  change24hPct?: number;
}

export interface NewsQuickTradeDrawerProps {
  target: NewsQuickTradeTarget | null;
  onClose: () => void;
  onOpenFullChart: (symbol: string, sentiment?: string, venue?: string) => void;
  onAutomateSymbol?: (target: NewsQuickTradeTarget) => void;
}

const SIZE_PRESETS = [50, 100, 250, 500] as const;
const LEVERAGE_PRESETS = [1, 2, 5, 10] as const;

function normalizeVenue(raw?: string): "hyperliquid" | "lighter" | "solana" {
  const v = (raw || "").trim().toLowerCase();
  if (v === "lighter") return "lighter";
  if (v === "solana") return "solana";
  return "hyperliquid";
}

function formatPriceSmart(px?: number): string {
  if (typeof px !== "number" || !Number.isFinite(px) || px <= 0) return "—";
  if (px >= 1000) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 2 })}`;
  }
  if (px >= 1) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 4 })}`;
  }
  return `$${px.toPrecision(4)}`;
}

export function NewsQuickTradeDrawer({
  target,
  onClose,
  onOpenFullChart,
  onAutomateSymbol,
}: NewsQuickTradeDrawerProps) {
  const core = useCore();
  const { t } = useUI();

  const [venue, setVenue] = useState<"hyperliquid" | "lighter" | "solana">(
    "hyperliquid",
  );
  const [accounts, setAccounts] = useState<TradeAccountOption[]>([]);
  const [accountId, setAccountId] = useState("paper");
  const [instruments, setInstruments] = useState<Instrument[]>([]);
  const [side, setSide] = useState<"buy" | "sell">("buy");
  const [orderType, setOrderType] = useState<"market" | "limit">("market");
  const [usdSize, setUsdSize] = useState("100");
  const [limitPrice, setLimitPrice] = useState("");
  const [stopPrice, setStopPrice] = useState("");
  const [targetPrice, setTargetPrice] = useState("");
  const [leverage, setLeverage] = useState(2);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const [submittedPlan, setSubmittedPlan] = useState<TradeOrderPlan | null>(
    null,
  );

  const stepUp = useWalletStepUp({
    core,
    setBusy: setSubmitting,
    setError,
    t,
  });

  // Reset ticket cleanly whenever target changes.
  useEffect(() => {
    if (!target) return;
    setVenue(normalizeVenue(target.venue));
    setSide(target.sentiment === "bearish" ? "sell" : "buy");
    setOrderType("market");
    setUsdSize("100");
    setLimitPrice("");
    setStopPrice("");
    setTargetPrice("");
    setLeverage(2);
    setError("");
    setSubmittedPlan(null);
  }, [target]);

  // Escape to close (unless step-up dialog is active).
  useEffect(() => {
    if (!target) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !stepUp.stepUpMode) {
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [target, onClose, stepUp.stepUpMode]);

  // Hydrate available accounts + venue instruments.
  useEffect(() => {
    if (!target || core.mode !== "ready") return;
    const controller = new AbortController();
    let active = true;
    void Promise.all([
      getTradeAccounts(core),
      fetchInstruments(core, venue, controller.signal).catch(() => []),
    ]).then(([accts, insts]) => {
      if (!active) return;
      const list =
        accts.length > 0
          ? accts
          : [
              {
                id: "paper",
                label: "Paper",
                kind: "paper",
                executionMode: "paper" as const,
              },
            ];
      setAccounts(list);
      setInstruments(insts);
    });
    return () => {
      active = false;
      controller.abort();
    };
  }, [target, core, venue]);

  const resolvedInstrument = useMemo(() => {
    if (!target) return null;
    const rawUpper = target.symbol.trim().toUpperCase();
    const base = baseTickerFromSymbol(rawUpper);
    return (
      instruments.find((i) => i.symbol.toUpperCase() === rawUpper) ??
      instruments.find(
        (i) => baseTickerFromSymbol(i.base || i.symbol) === base,
      ) ??
      null
    );
  }, [instruments, target]);

  const effectiveSymbol = resolvedInstrument?.symbol || target?.symbol || "";
  const livePrice =
    (resolvedInstrument?.markPrice && resolvedInstrument.markPrice > 0
      ? resolvedInstrument.markPrice
      : undefined) ??
    (target?.markPrice && target.markPrice > 0 ? target.markPrice : 0);
  const chg24h = resolvedInstrument?.change24hPct ?? target?.change24hPct;

  useEffect(() => {
    if (orderType === "limit" && !limitPrice && livePrice > 0) {
      setLimitPrice(String(Number(livePrice.toPrecision(6))));
    }
  }, [orderType, limitPrice, livePrice]);

  const filteredAccounts = useMemo(() => {
    return accounts.filter((a) => {
      if (a.executionMode === "paper" || a.id === "paper") return true;
      if (venue === "solana")
        return a.kind === "solana" || a.venue === "solana";
      if (!a.venue) return true;
      return a.venue.toLowerCase() === venue;
    });
  }, [accounts, venue]);

  const selectedAccount = selectedTradeAccount(
    filteredAccounts,
    accountId,
    venue,
  );

  if (!target) return null;

  const isLive = selectedAccount?.executionMode === "live";
  const parsedUsd = Number.parseFloat(usdSize);
  const parsedLimit = Number.parseFloat(limitPrice);
  const parsedStop = Number.parseFloat(stopPrice);
  const parsedTarget = Number.parseFloat(targetPrice);
  const refPrice =
    orderType === "limit" && Number.isFinite(parsedLimit) && parsedLimit > 0
      ? parsedLimit
      : livePrice;
  const estQty =
    Number.isFinite(parsedUsd) && parsedUsd > 0 && refPrice > 0
      ? Number((parsedUsd / refPrice).toPrecision(5))
      : 0;

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!target || !selectedAccount || submitting || core.mode !== "ready")
      return;
    if (!Number.isFinite(parsedUsd) || parsedUsd <= 0 || estQty <= 0) {
      setError(t("Enter a valid USD size"));
      return;
    }
    setError("");
    setSubmittedPlan(null);

    const hasBracket =
      (Number.isFinite(parsedStop) && parsedStop > 0) ||
      (Number.isFinite(parsedTarget) && parsedTarget > 0);
    const req: TradeOrderRequest = {
      venue,
      symbol: effectiveSymbol,
      interval: "5m",
      mode: "manual",
      strategy: hasBracket ? "bracket" : orderType,
      side,
      quantity: estQty,
      accountId: selectedAccount.id,
      executionMode: isLive ? "live" : "paper",
      ...(orderType === "limit" &&
      Number.isFinite(parsedLimit) &&
      parsedLimit > 0
        ? { entryPrice: parsedLimit, timeInForce: "Gtc" as const }
        : refPrice > 0
          ? { entryPrice: refPrice }
          : {}),
      ...(Number.isFinite(parsedStop) && parsedStop > 0
        ? { stopPrice: parsedStop }
        : {}),
      ...(Number.isFinite(parsedTarget) && parsedTarget > 0
        ? { targetPrice: parsedTarget }
        : {}),
      ...(venue !== "solana"
        ? { leverage, marginMode: "isolated" as const }
        : {}),
      ...(target.headline ? { agentNote: target.headline.slice(0, 140) } : {}),
    };

    if (!isLive) {
      setSubmitting(true);
      try {
        const plan = await submitTradeOrder(core, req);
        setSubmittedPlan(plan);
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      } finally {
        setSubmitting(false);
      }
      return;
    }

    const acctLower = selectedAccount.id.trim().toLowerCase();
    const isHlLive = venue === "hyperliquid" && acctLower.startsWith("venue:");
    const isLighterLive = venue === "lighter" && acctLower.startsWith("venue:");
    const stepAction = isLighterLive
      ? "lighter-sign"
      : isHlLive
        ? "hyperliquid-sign"
        : "execute";
    const stepTarget =
      isHlLive || isLighterLive
        ? selectedAccount.id.trim().slice("venue:".length)
        : selectedAccount.id.startsWith("@wallet:")
          ? selectedAccount.id.slice("@wallet:".length)
          : `trade:${venue}`;

    const summary: SummaryRow[] = [
      { label: t("Account"), value: selectedAccount.label },
      { label: t("Venue"), value: venue.toUpperCase() },
      { label: t("Symbol"), value: effectiveSymbol, mono: true },
      {
        label: t("Order"),
        value: `${t(side === "buy" ? "Buy" : "Sell")} ${estQty} (~$${parsedUsd})`,
        mono: true,
      },
    ];

    try {
      await stepUp.runWithStepUp(
        stepAction,
        stepTarget,
        async (stepUpToken) => {
          const plan = await submitTradeOrder(core, req, stepUpToken);
          setSubmittedPlan(plan);
        },
        undefined,
        undefined,
        summary,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  return (
    <>
      <div
        className="nws-drawer-backdrop"
        onClick={(e) => {
          if (e.target === e.currentTarget) onClose();
        }}
      >
        <aside
          className="nws-qt-drawer"
          role="dialog"
          aria-modal="true"
          aria-label={t("Quick Trade")}
          data-testid="news-quick-trade-drawer"
        >
          <header className="nws-qt-head">
            <div className="nws-qt-title-block">
              <div className="nws-qt-sym-row">
                <strong>{target.label || effectiveSymbol}</strong>
                <span className="f-pill f-mono">{venue.toUpperCase()}</span>
                <span className={`f-pill f-mono ${isLive ? "is-danger" : ""}`}>
                  {!selectedAccount
                    ? t("Unavailable")
                    : isLive
                      ? t("Live")
                      : t("Paper")}
                </span>
              </div>
              <div className="nws-qt-px-row f-mono">
                <span>{formatPriceSmart(livePrice)}</span>
                {typeof chg24h === "number" && Number.isFinite(chg24h) && (
                  <span className={chg24h >= 0 ? "is-bull" : "is-bear"}>
                    {formatSignedDeltaPct(chg24h)}
                  </span>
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
          </header>

          {target.headline && (
            <div className="nws-qt-catalyst">
              <span className="nws-qt-lbl">{t("News catalyst")}</span>
              <p>{target.headline}</p>
            </div>
          )}

          {venue === "hyperliquid" && (
            <NewsReactionSparkline
              core={core}
              symbol={effectiveSymbol}
              publishedAt={
                target.publishedAt ?? Math.floor(Date.now() / 1000) - 900
              }
              sentiment={target.sentiment}
              t={t}
              onOpenTickerChart={(sym, sent) => {
                onClose();
                onOpenFullChart(sym, sent, venue);
              }}
            />
          )}

          <form className="nws-qt-form" onSubmit={(e) => void handleSubmit(e)}>
            <div className="nws-qt-row-2">
              <label className="nws-qt-field">
                <span>{t("Venue")}</span>
                <select
                  value={venue}
                  data-testid="quick-trade-venue"
                  onChange={(e) => {
                    const next = normalizeVenue(e.target.value);
                    setVenue(next);
                  }}
                >
                  <option value="hyperliquid">Hyperliquid</option>
                  <option value="lighter">Lighter</option>
                  <option value="solana">Solana</option>
                </select>
              </label>

              <label className="nws-qt-field">
                <span>{t("Account")}</span>
                <select
                  value={accountId}
                  data-testid="quick-trade-account"
                  onChange={(e) => setAccountId(e.target.value)}
                >
                  {!selectedAccount && (
                    <option value={accountId} disabled>
                      {t("Unavailable")} · {accountId}
                    </option>
                  )}
                  {filteredAccounts.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.executionMode === "paper"
                        ? a.label.toLowerCase().includes("paper")
                          ? t("Paper")
                          : `${a.label} (${t("Paper")})`
                        : `${a.label} (${t("Live")})`}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <div
              className="nws-qt-side-seg"
              role="group"
              aria-label={t("Side")}
            >
              <button
                type="button"
                data-testid="quick-trade-side-buy"
                aria-pressed={side === "buy"}
                className={`nws-qt-side-btn is-buy ${side === "buy" ? "is-active" : ""}`}
                onClick={() => setSide("buy")}
              >
                {t("Buy / Long")}
              </button>
              <button
                type="button"
                data-testid="quick-trade-side-sell"
                aria-pressed={side === "sell"}
                className={`nws-qt-side-btn is-sell ${side === "sell" ? "is-active" : ""}`}
                onClick={() => setSide("sell")}
              >
                {t("Sell / Short")}
              </button>
            </div>

            <div className="nws-qt-type-row">
              <div className="f-seg" role="group" aria-label={t("Order type")}>
                <button
                  type="button"
                  aria-pressed={orderType === "market"}
                  onClick={() => setOrderType("market")}
                >
                  {t("Market")}
                </button>
                <button
                  type="button"
                  aria-pressed={orderType === "limit"}
                  onClick={() => setOrderType("limit")}
                >
                  {t("Limit")}
                </button>
              </div>
              {venue !== "solana" && (
                <div
                  className="nws-qt-lev-group"
                  role="group"
                  aria-label={t("Leverage")}
                >
                  {LEVERAGE_PRESETS.map((lv) => (
                    <button
                      key={lv}
                      type="button"
                      className={`nws-cat-pill f-mono ${leverage === lv ? "is-active" : ""}`}
                      onClick={() => setLeverage(lv)}
                    >
                      {`${lv}x`}
                    </button>
                  ))}
                </div>
              )}
            </div>

            <div className="nws-qt-field">
              <div className="nws-qt-field-head">
                <span>{t("Order size (USD)")}</span>
                <span className="f-mono nws-pill-count">
                  {`${t("Est. quantity")}: ${estQty > 0 ? estQty : "—"} ${baseTickerFromSymbol(effectiveSymbol)}`}
                </span>
              </div>
              <input
                type="number"
                min="1"
                step="any"
                data-testid="quick-trade-usd-input"
                value={usdSize}
                onChange={(e) => setUsdSize(e.target.value)}
              />
              <div className="nws-qt-presets">
                {SIZE_PRESETS.map((amt) => (
                  <button
                    key={amt}
                    type="button"
                    className={`nws-cat-pill f-mono ${Number(usdSize) === amt ? "is-active" : ""}`}
                    onClick={() => setUsdSize(String(amt))}
                  >
                    {`$${amt}`}
                  </button>
                ))}
              </div>
            </div>

            {orderType === "limit" && (
              <label className="nws-qt-field">
                <span>{t("Limit price")}</span>
                <input
                  type="number"
                  step="any"
                  data-testid="quick-trade-limit-input"
                  value={limitPrice}
                  onChange={(e) => setLimitPrice(e.target.value)}
                />
              </label>
            )}

            <div className="nws-qt-row-2">
              <label className="nws-qt-field">
                <span>{t("Stop loss (optional)")}</span>
                <input
                  type="number"
                  step="any"
                  placeholder="—"
                  value={stopPrice}
                  onChange={(e) => setStopPrice(e.target.value)}
                />
              </label>
              <label className="nws-qt-field">
                <span>{t("Take profit (optional)")}</span>
                <input
                  type="number"
                  step="any"
                  placeholder="—"
                  value={targetPrice}
                  onChange={(e) => setTargetPrice(e.target.value)}
                />
              </label>
            </div>

            {error && (
              <div className="nws-poly-error" role="alert">
                {error}
              </div>
            )}

            {submittedPlan && (
              <div
                className="nws-poly-notice f-mono"
                data-testid="quick-trade-success"
                role="status"
              >
                {`${t("Order submitted")} · ${submittedPlan.symbol} ${submittedPlan.side.toUpperCase()} (${submittedPlan.status})`}
              </div>
            )}

            <div className="nws-qt-actions">
              <button
                type="submit"
                className="primary nws-qt-submit"
                data-testid="quick-trade-submit-btn"
                disabled={
                  !selectedAccount ||
                  submitting ||
                  core.mode !== "ready" ||
                  estQty <= 0
                }
              >
                {!selectedAccount
                  ? t("Select an account")
                  : submitting
                    ? t("Submitting…")
                    : refPrice <= 0
                      ? t("Loading…")
                      : `${t(side === "buy" ? "Buy / Long" : "Sell / Short")} ${baseTickerFromSymbol(effectiveSymbol)} · ${!selectedAccount ? t("Unavailable") : isLive ? t("Live") : t("Paper")}`}
              </button>

              <div className="nws-qt-foot-links">
                <button
                  type="button"
                  className="wt-btn-soft"
                  data-testid="quick-trade-open-chart-btn"
                  onClick={() => {
                    onClose();
                    onOpenFullChart(effectiveSymbol, target.sentiment, venue);
                  }}
                >
                  <CandlestickChart size={12} aria-hidden="true" />
                  <span>{t("Open Full Chart")}</span>
                </button>
                {onAutomateSymbol && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => {
                      onClose();
                      onAutomateSymbol({
                        ...target,
                        symbol: effectiveSymbol,
                        venue,
                      });
                    }}
                  >
                    <Zap size={12} aria-hidden="true" />
                    <span>{t("Create Task")}</span>
                  </button>
                )}
              </div>
            </div>
          </form>
        </aside>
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
    </>
  );
}
