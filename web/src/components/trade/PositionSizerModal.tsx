import { useEffect, useMemo, useRef, useState } from "react";
import { Calculator, X } from "../../icons";
import { useUI } from "../../ui-preferences";
import { formatMarketPrice } from "../../market-data";
import { formatCurrencyUSD } from "../../quantlab-desk";
import { computeRiskPositionSize } from "./position-sizer";

export interface PositionSizerApplyPayload {
  side: "buy" | "sell";
  quantity: number;
  entryPrice?: number;
  stopLossPrice: number;
  takeProfitPrice?: number;
}

export function PositionSizerModal({
  open,
  symbol,
  baseUnit,
  initialEquityUsd,
  initialSide,
  initialEntryPrice,
  initialStopLoss,
  initialTakeProfit,
  leverage,
  marginMode,
  szDecimals,
  maxOrderUsd,
  isSpot,
  onClose,
  onApply,
}: {
  open: boolean;
  symbol: string;
  baseUnit: string;
  initialEquityUsd: number;
  initialSide: "buy" | "sell";
  initialEntryPrice: number;
  initialStopLoss?: number;
  initialTakeProfit?: number;
  leverage: number;
  marginMode: "isolated" | "cross";
  szDecimals?: number;
  maxOrderUsd?: number;
  isSpot?: boolean;
  onClose: () => void;
  onApply: (payload: PositionSizerApplyPayload) => void;
}) {
  const { t } = useUI();
  const [side, setSide] = useState<"buy" | "sell">(initialSide);
  const [equityInput, setEquityInput] = useState("");
  const [riskMode, setRiskMode] = useState<"pct" | "usd">("pct");
  const [riskPctInput, setRiskPctInput] = useState("1");
  const [riskUsdInput, setRiskUsdInput] = useState("");
  const [entryInput, setEntryInput] = useState("");
  const [stopInput, setStopInput] = useState("");
  const [tpInput, setTpInput] = useState("");
  const wasOpenRef = useRef(false);

  useEffect(() => {
    if (!open) {
      wasOpenRef.current = false;
      return;
    }
    if (wasOpenRef.current) return;
    wasOpenRef.current = true;
    setSide(initialSide);
    const eq =
      Number.isFinite(initialEquityUsd) && initialEquityUsd > 0
        ? initialEquityUsd
        : 1000;
    setEquityInput(eq.toFixed(2));
    setRiskMode("pct");
    setRiskPctInput("1");
    setRiskUsdInput((eq * 0.01).toFixed(2));
    const entry =
      Number.isFinite(initialEntryPrice) && initialEntryPrice > 0
        ? initialEntryPrice
        : 0;
    setEntryInput(entry > 0 ? Number(entry.toPrecision(6)).toString() : "");
    if (initialStopLoss && initialStopLoss > 0) {
      setStopInput(Number(initialStopLoss.toPrecision(6)).toString());
    } else if (entry > 0) {
      const defSl = initialSide === "buy" ? entry * 0.98 : entry * 1.02;
      setStopInput(Number(defSl.toPrecision(6)).toString());
    } else {
      setStopInput("");
    }
    setTpInput(
      initialTakeProfit && initialTakeProfit > 0
        ? Number(initialTakeProfit.toPrecision(6)).toString()
        : "",
    );
  }, [
    open,
    initialEquityUsd,
    initialSide,
    initialEntryPrice,
    initialStopLoss,
    initialTakeProfit,
  ]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  const calc = useMemo(
    () =>
      computeRiskPositionSize({
        equityUsd: Number(equityInput),
        side,
        riskMode,
        riskPct: Number(riskPctInput),
        riskUsd: Number(riskUsdInput),
        entryPrice: Number(entryInput),
        stopLossPrice: Number(stopInput),
        takeProfitPrice: Number(tpInput) || undefined,
        leverage,
        marginMode,
        szDecimals,
        maxOrderUsd,
        isSpot,
      }),
    [
      equityInput,
      side,
      riskMode,
      riskPctInput,
      riskUsdInput,
      entryInput,
      stopInput,
      tpInput,
      leverage,
      marginMode,
      szDecimals,
      maxOrderUsd,
      isSpot,
    ],
  );

  if (!open) return null;

  const applyStopPct = (pct: number) => {
    const e = Number(entryInput);
    if (!Number.isFinite(e) || e <= 0) return;
    const sl = side === "buy" ? e * (1 - pct / 100) : e * (1 + pct / 100);
    setStopInput(Number(sl.toPrecision(6)).toString());
  };

  return (
    <div
      className="modal-backdrop"
      role="presentation"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        className="trd-sizer-modal"
        role="dialog"
        aria-modal="true"
        aria-label={t("Risk Position Sizer")}
        data-testid="risk-position-sizer-modal"
      >
        <div className="trd-sizer-head">
          <div className="trd-sizer-title">
            <Calculator size={15} aria-hidden="true" />
            <span>{`${t("Position Sizer")} · ${symbol}`}</span>
          </div>
          <button
            type="button"
            className="icon-button"
            aria-label={t("Close")}
            onClick={onClose}
          >
            <X size={14} aria-hidden="true" />
          </button>
        </div>

        <div className="trd-sizer-body">
          <div className="trd-sizer-side-row">
            <button
              type="button"
              className={`trd-side-btn${side === "buy" ? " is-buy" : ""}`}
              onClick={() => {
                setSide("buy");
                const e = Number(entryInput);
                const sl = Number(stopInput);
                if (e > 0 && sl >= e) {
                  setStopInput(Number((e * 0.98).toPrecision(6)).toString());
                }
              }}
            >
              {isSpot ? t("Buy") : t("Long")}
            </button>
            <button
              type="button"
              className={`trd-side-btn${side === "sell" ? " is-sell" : ""}`}
              onClick={() => {
                setSide("sell");
                const e = Number(entryInput);
                const sl = Number(stopInput);
                if (e > 0 && sl <= e) {
                  setStopInput(Number((e * 1.02).toPrecision(6)).toString());
                }
              }}
            >
              {isSpot ? t("Sell") : t("Short")}
            </button>
          </div>

          <div className="trade-ticket-pair">
            <label>
              <span>{t("Account Equity")}</span>
              <input
                aria-label={t("Account Equity")}
                data-testid="sizer-equity-input"
                type="number"
                step="any"
                min="0"
                className="mono"
                value={equityInput}
                onChange={(e) => setEquityInput(e.target.value)}
              />
            </label>
            <label>
              <span className="trd-sizer-label-row">
                <span>{riskMode === "pct" ? t("Risk %") : t("Risk ($)")}</span>
                <button
                  type="button"
                  className="trade-mini-btn"
                  data-testid="sizer-risk-mode-toggle"
                  onClick={() => {
                    const eq = Number(equityInput) || 0;
                    if (riskMode === "pct") {
                      const pct = Number(riskPctInput) || 0;
                      setRiskUsdInput(((eq * pct) / 100).toFixed(2));
                      setRiskMode("usd");
                    } else {
                      const usd = Number(riskUsdInput) || 0;
                      setRiskPctInput(
                        eq > 0 ? ((usd / eq) * 100).toFixed(2) : "1",
                      );
                      setRiskMode("pct");
                    }
                  }}
                >
                  {riskMode === "pct" ? "$" : "%"}
                </button>
              </span>
              {riskMode === "pct" ? (
                <input
                  aria-label={t("Risk %")}
                  data-testid="sizer-risk-pct-input"
                  type="number"
                  step="0.1"
                  min="0.05"
                  max="100"
                  className="mono"
                  value={riskPctInput}
                  onChange={(e) => setRiskPctInput(e.target.value)}
                />
              ) : (
                <input
                  aria-label={t("Risk ($)")}
                  data-testid="sizer-risk-usd-input"
                  type="number"
                  step="any"
                  min="0"
                  className="mono"
                  value={riskUsdInput}
                  onChange={(e) => setRiskUsdInput(e.target.value)}
                />
              )}
            </label>
          </div>

          <div className="wt-chip-group trd-sizer-pills">
            {[0.5, 1, 2, 5].map((pct) => (
              <button
                key={pct}
                type="button"
                className={`trade-mini-btn${riskMode === "pct" && Number(riskPctInput) === pct ? " is-selected" : ""}`}
                onClick={() => {
                  setRiskMode("pct");
                  setRiskPctInput(String(pct));
                }}
              >
                {`${pct}%`}
              </button>
            ))}
          </div>

          <div className="trade-ticket-pair">
            <label>
              <span>{t("Entry price")}</span>
              <input
                aria-label={t("Entry price")}
                data-testid="sizer-entry-input"
                type="number"
                step="any"
                min="0"
                className="mono"
                value={entryInput}
                onChange={(e) => setEntryInput(e.target.value)}
              />
            </label>
            <label>
              <span className="trd-sizer-label-row">
                <span>{t("Stop loss")}</span>
                <span className="wt-chip-group">
                  {[1, 2, 5].map((d) => (
                    <button
                      key={d}
                      type="button"
                      className="trade-mini-btn"
                      onClick={() => applyStopPct(d)}
                    >
                      {`${d}%`}
                    </button>
                  ))}
                </span>
              </span>
              <input
                aria-label={t("Stop loss")}
                data-testid="sizer-sl-input"
                type="number"
                step="any"
                min="0"
                className="mono"
                value={stopInput}
                onChange={(e) => setStopInput(e.target.value)}
              />
            </label>
          </div>

          <label className="trd-sizer-tp-field">
            <span>{`${t("Take profit")} (${t("Optional")})`}</span>
            <input
              aria-label={t("Take profit")}
              data-testid="sizer-tp-input"
              type="number"
              step="any"
              min="0"
              placeholder="—"
              className="mono"
              value={tpInput}
              onChange={(e) => setTpInput(e.target.value)}
            />
          </label>

          {calc.error ? (
            <div className="trd-sizer-error" data-testid="sizer-error">
              {t(calc.error)}
            </div>
          ) : (
            <div
              className="wt-kv-rows trd-sizer-output"
              data-testid="sizer-output"
            >
              <div>
                <span>{t("Position Size")}</span>
                <strong className="mono" data-testid="sizer-result-qty">
                  {`${calc.positionBaseQty} ${baseUnit || symbol} (${formatCurrencyUSD(calc.positionNotionalUsd)})`}
                </strong>
              </div>
              <div>
                <span>{t("Risk Amount")}</span>
                <strong className="mono wt-neg">
                  {`-${formatCurrencyUSD(calc.riskUsd)} (${calc.riskPct.toFixed(2)}% · ${calc.stopDistancePct.toFixed(2)}% SL)`}
                </strong>
              </div>
              <div>
                <span>{`${t("Est. Margin")} (${isSpot ? "1x" : `${leverage}x`})`}</span>
                <strong
                  className={`mono${calc.exceedsEquity ? " wt-neg" : ""}`}
                >
                  {formatCurrencyUSD(calc.requiredMarginUsd)}
                </strong>
              </div>
              {calc.estLiqPrice !== null && (
                <div>
                  <span>{t("Est. Liq Price")}</span>
                  <strong className="mono">
                    {calc.estLiqPrice <= 0
                      ? t("None")
                      : formatMarketPrice(calc.estLiqPrice)}
                  </strong>
                </div>
              )}
              {calc.rrRatio !== null && calc.rewardUsd !== null && (
                <div>
                  <span>{t("Reward / Risk")}</span>
                  <strong className="mono wt-pos">
                    {`${calc.rrRatio.toFixed(2)}R (+${formatCurrencyUSD(calc.rewardUsd)})`}
                  </strong>
                </div>
              )}
              {calc.exceedsMaxOrder && (
                <div className="trd-sizer-warn">
                  <span>{t("Exceeds wallet max order limit")}</span>
                </div>
              )}
              {calc.exceedsEquity && (
                <div className="trd-sizer-warn">
                  <span>{t("Required margin exceeds available equity")}</span>
                </div>
              )}
            </div>
          )}
        </div>

        <div className="trd-sizer-foot">
          <button type="button" className="trade-mini-btn" onClick={onClose}>
            {t("Cancel")}
          </button>
          <button
            type="button"
            className="trd-sizer-apply-btn"
            data-testid="sizer-apply-btn"
            disabled={!calc.valid}
            onClick={() => {
              if (!calc.valid) return;
              const ep = Number(entryInput);
              const sl = Number(stopInput);
              const tp = Number(tpInput);
              onApply({
                side,
                quantity: calc.positionBaseQty,
                entryPrice: Number.isFinite(ep) && ep > 0 ? ep : undefined,
                stopLossPrice: sl,
                takeProfitPrice: Number.isFinite(tp) && tp > 0 ? tp : undefined,
              });
              onClose();
            }}
          >
            {t("Apply to Ticket")}
          </button>
        </div>
      </div>
    </div>
  );
}
