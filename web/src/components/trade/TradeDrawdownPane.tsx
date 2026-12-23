import { useEffect, useState } from "react";

import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { formatCurrencyUSD } from "../../quantlab-desk";

import {
  fetchPortfolioDrawdown,
  resetPortfolioDrawdown,
  updateTradePolicy,
  type DrawdownAction,
  type PortfolioDrawdownStatus,
  type TradeSnapshot,
} from "../../trade-engine";

export function TradeDrawdownPane({
  close,
  trade,
  drawdownStatus,
  setDrawdownStatus,
}: {
  close: () => void;
  trade: TradeSnapshot | null;
  drawdownStatus: PortfolioDrawdownStatus | null;
  setDrawdownStatus: (value: PortfolioDrawdownStatus | null) => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const [ddEnabledDraft, setDdEnabledDraft] = useState(false);
  const [ddMaxPctDraft, setDdMaxPctDraft] = useState("5");
  const [ddMaxUsdDraft, setDdMaxUsdDraft] = useState("0");
  const [ddMaxLossDraft, setDdMaxLossDraft] = useState("2000");
  const [ddActionDraft, setDdActionDraft] =
    useState<DrawdownAction>("pause_all");
  const [ddIncUnrealizedDraft, setDdIncUnrealizedDraft] = useState(true);
  const [ddBusy, setDdBusy] = useState(false);
  const [ddNotice, setDdNotice] = useState("");
  useEffect(() => {
    if (core.mode !== "ready") return;
    let active = true;
    const pol = trade?.policy;
    if (pol) {
      setDdEnabledDraft(Boolean(pol.drawdownBreakerEnabled));
      setDdMaxPctDraft(String(pol.maxDailyDrawdownPct ?? 5));
      setDdMaxUsdDraft(String(pol.maxDailyDrawdownUsd ?? 0));
      setDdMaxLossDraft(String(pol.maxDailyLossUsd ?? 2000));
      setDdActionDraft((pol.drawdownAction as DrawdownAction) || "pause_all");
      setDdIncUnrealizedDraft(pol.drawdownIncludeUnrealized !== false);
    }
    setDdNotice("");
    fetchPortfolioDrawdown(core)
      .then((st) => {
        if (!active) return;
        setDrawdownStatus(st);
        setDdEnabledDraft(st.enabled);
        setDdMaxPctDraft(String(st.maxDailyDrawdownPct || 5));
        setDdMaxUsdDraft(String(st.maxDailyDrawdownUsd || 0));
        setDdActionDraft((st.action as DrawdownAction) || "pause_all");
        setDdIncUnrealizedDraft(st.includeUnrealized);
      })
      .catch((err: unknown) => {
        if (!active) return;
        setDrawdownStatus(null);
        setDdNotice(
          err instanceof Error ? err.message : t("Live equity unavailable"),
        );
      });
    return () => {
      active = false;
    };
  }, [core, trade?.policy]);

  async function handleSaveDrawdownPolicy() {
    if (core.mode !== "ready") return;
    setDdBusy(true);
    setDdNotice("");
    try {
      const cur = trade?.policy;
      await updateTradePolicy(core, {
        maxOrderNotionalUsd: cur?.maxOrderNotionalUsd ?? 25000,
        maxDailyNotionalUsd: cur?.maxDailyNotionalUsd ?? 100000,
        maxDailyLossUsd: Math.max(10, Number(ddMaxLossDraft) || 2000),
        maxOpenPlans: cur?.maxOpenPlans ?? 25,
        drawdownBreakerEnabled: ddEnabledDraft,
        maxDailyDrawdownPct: Math.min(
          95,
          Math.max(0, Number(ddMaxPctDraft) || 0),
        ),
        maxDailyDrawdownUsd: Math.max(0, Number(ddMaxUsdDraft) || 0),
        drawdownAction: ddActionDraft,
        drawdownIncludeUnrealized: ddIncUnrealizedDraft,
      });
      const fresh = await fetchPortfolioDrawdown(core);
      setDrawdownStatus(fresh);
      setDdNotice(t("Saved"));
    } catch (err) {
      setDdNotice(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setDdBusy(false);
    }
  }

  async function handleResetDrawdownBreaker() {
    if (core.mode !== "ready") return;
    setDdBusy(true);
    setDdNotice("");
    try {
      const fresh = await resetPortfolioDrawdown(core);
      setDrawdownStatus(fresh);
      setDdNotice(t("Breaker reset"));
    } catch (err) {
      setDdNotice(err instanceof Error ? err.message : t("Reset failed"));
    } finally {
      setDdBusy(false);
    }
  }

  return (
    <>
      <div className="trd-dd-breaker-box" data-testid="trade-drawdown-breaker">
        <div className="trd-dd-breaker-head">
          <strong>{t("Live drawdown circuit breaker")}</strong>
          <span
            className={`mono ${drawdownStatus?.tripped ? "wt-neg" : drawdownStatus?.enabled ? "wt-pos" : "subtle"}`}
          >
            {!drawdownStatus
              ? t("Unavailable")
              : drawdownStatus.tripped
                ? t("Tripped")
                : drawdownStatus?.enabled
                  ? `-${drawdownStatus.drawdownPct.toFixed(2)}%`
                  : t("Off")}
          </span>
        </div>
        {drawdownStatus && (
          <div className="trd-dd-meter-meta mono subtle">
            <span>
              {`${t("Eq")} ${formatCurrencyUSD(drawdownStatus.totalEquityUsd)} · ${t("Peak")} ${formatCurrencyUSD(drawdownStatus.dailyPeakEquityUsd)}`}
            </span>
            <span>{`-${formatCurrencyUSD(drawdownStatus.drawdownUsd)}`}</span>
          </div>
        )}
        {drawdownStatus?.tripped ||
        (!drawdownStatus && trade?.policy.dailyPeakEquityUsd) ? (
          <div className="trd-dd-tripped-bar">
            <span className="wt-neg">
              {drawdownStatus?.trippedReason ||
                (drawdownStatus
                  ? t("Drawdown breaker tripped")
                  : t(
                      "Review connected accounts before resetting the live peak.",
                    ))}
            </span>
            <button
              type="button"
              className="trade-mini-btn"
              data-testid="trade-drawdown-reset-btn"
              disabled={ddBusy}
              onClick={() => void handleResetDrawdownBreaker()}
            >
              {t("Reset")}
            </button>
          </div>
        ) : null}
        <label className="trd-dd-breaker-toggle">
          <input
            type="checkbox"
            data-testid="trade-drawdown-enable-toggle"
            checked={ddEnabledDraft}
            onChange={(e) => setDdEnabledDraft(e.target.checked)}
          />
          <span>{t("Enable daily drawdown breaker")}</span>
        </label>
        <div className="trd-dd-breaker-grid">
          <label>
            <span className="subtle">{t("Max DD %")}</span>
            <input
              type="number"
              min={0}
              max={95}
              step={0.5}
              data-testid="trade-drawdown-pct-input"
              value={ddMaxPctDraft}
              onChange={(e) => setDdMaxPctDraft(e.target.value)}
            />
          </label>
          <label>
            <span className="subtle">{t("Max DD $")}</span>
            <input
              type="number"
              min={0}
              step={50}
              data-testid="trade-drawdown-usd-input"
              value={ddMaxUsdDraft}
              onChange={(e) => setDdMaxUsdDraft(e.target.value)}
            />
          </label>
          <label>
            <span className="subtle">{t("Daily loss $")}</span>
            <input
              type="number"
              min={10}
              step={50}
              value={ddMaxLossDraft}
              onChange={(e) => setDdMaxLossDraft(e.target.value)}
            />
          </label>
        </div>
        <label className="trd-dd-breaker-select">
          <span className="subtle">{t("On breach")}</span>
          <select
            data-testid="trade-drawdown-action-select"
            value={ddActionDraft}
            onChange={(e) => setDdActionDraft(e.target.value as DrawdownAction)}
          >
            <option value="pause_all">{t("Pause all tasks")}</option>
            <option value="halve_sizing">{t("Halve sizing (0.5x)")}</option>
            <option value="flatten_paper_and_pause">
              {t("Flatten paper & pause")}
            </option>
            <option value="flatten_all_reduce_only">
              {t("Flatten all (reduce-only)")}
            </option>
          </select>
        </label>
        <label className="trd-dd-breaker-toggle">
          <input
            type="checkbox"
            checked={ddIncUnrealizedDraft}
            onChange={(e) => setDdIncUnrealizedDraft(e.target.checked)}
          />
          <span>{t("Include unrealized PnL")}</span>
        </label>
      </div>

      <div className="trd-limits-footer">
        <span className="subtle">{ddNotice}</span>
        <div className="trd-limits-footer-actions">
          <button type="button" className="btn-secondary" onClick={close}>
            {t("Close")}
          </button>
          <button
            type="button"
            className="wt-btn-rose-sm"
            data-testid="trade-drawdown-save-btn"
            disabled={ddBusy || core.mode !== "ready"}
            onClick={() => void handleSaveDrawdownPolicy()}
          >
            {t("Save")}
          </button>
        </div>
      </div>
    </>
  );
}
