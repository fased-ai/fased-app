import { useCallback, useEffect, useState } from "react";
import { useCore } from "../../core";
import { RefreshCw, ShieldCheck, Wallet } from "../../icons";
import type { PredictionMarket } from "../../news";
import {
  fetchPolymarketPositions,
  redeemPolymarketPosition,
  syncPolymarketJournal,
  type PolymarketPosition,
  type PolymarketPositionsSummary,
} from "../../predictions";
import { useUI } from "../../ui-preferences";
import { StepUpModal } from "../wallets/StepUpModal";
import { useWalletStepUp } from "../wallets/useWalletStepUp";

export function PolymarketPositionsPanel({
  onTradePosition,
}: {
  onTradePosition: (mkt: PredictionMarket) => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const [summary, setSummary] = useState<PolymarketPositionsSummary | null>(
    null,
  );
  const [loading, setLoading] = useState(false);
  const [redeemingId, setRedeemingId] = useState("");
  const [syncingJournal, setSyncingJournal] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const stepUp = useWalletStepUp({
    core,
    setBusy: (b) => {
      if (!b) setRedeemingId("");
    },
    setError,
    t,
  });

  const load = useCallback(
    async (force = false) => {
      setLoading(true);
      try {
        const res = await fetchPolymarketPositions(core, undefined, force);
        setSummary(res.summary ?? null);
      } catch {
        // Non-fatal if user has no EVM wallets or upstream is offline.
      } finally {
        setLoading(false);
      }
    },
    [core],
  );

  useEffect(() => {
    void load(false);
  }, [load]);

  async function handleRedeem(pos: PolymarketPosition) {
    const walletId = pos.walletId;
    if (!walletId || !pos.conditionId) return;
    setRedeemingId(pos.conditionId);
    setError("");
    setNotice("");
    try {
      const position = pos.conditionId.length === 64;
      const units = Math.round(pos.currentSize * 1e6);
      if (
        position &&
        (!Number.isSafeInteger(units) ||
          units <= 0 ||
          units / 1e6 !== pos.currentSize ||
          ![0, 1].includes(pos.outcomeIndex))
      )
        throw new Error(t("Invalid amount"));
      const atoms = String(units);
      const isNo = pos.outcomeIndex === 1;
      await stepUp.runWithStepUp(
        "polymarket-redeem",
        walletId,
        async (tok) => {
          const res = await redeemPolymarketPosition(
            core,
            {
              walletId,
              network: "polygon",
              conditionId: pos.conditionId,
              negRisk: pos.negRisk,
              yesAmountAtoms: position && !isNo ? atoms : undefined,
              noAmountAtoms: position && isNo ? atoms : undefined,
            },
            tok,
          );
          setSummary(res.summary ?? null);
          setNotice(
            res.redeem.state === "confirmed"
              ? t("Position redeemed")
              : res.redeem.state,
          );
        },
        undefined,
        undefined,
        [
          {
            label: pos.conditionId,
            value: position
              ? pos.outcome + " × " + pos.currentSize
              : "YES + NO · 100%",
          },
        ],
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setRedeemingId("");
    }
  }

  async function handleSyncJournal() {
    setSyncingJournal(true);
    setError("");
    setNotice("");
    try {
      const res = await syncPolymarketJournal(core);
      setNotice(
        `${t("Journal synced")}: ${res.synced}` +
          (res.feesUnavailable ? ` · ${t("Fees")} — ${t("Unavailable")}` : ""),
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSyncingJournal(false);
    }
  }

  if (!summary || summary.positions.length === 0) return null;

  return (
    <section
      className="nws-poly-pos-wrap"
      data-testid="polymarket-positions-panel"
      aria-label={t("My Positions")}
    >
      <div className="nws-poly-pos-head">
        <div className="nws-poly-pos-stats f-mono">
          <Wallet size={13} aria-hidden="true" />
          <strong>{t("My Positions")}</strong>
          <span className="f-pill">${summary.totalValueUsd.toFixed(2)}</span>
          <span
            className={`f-pill ${summary.unrealizedPnlUsd >= 0 ? "is-ok" : "is-danger"}`}
          >
            {summary.unrealizedPnlUsd >= 0 ? "+" : "-"}$
            {Math.abs(summary.unrealizedPnlUsd).toFixed(2)}
          </span>
          {summary.redeemableCount > 0 && (
            <span className="f-pill is-warn">
              {t("Redeemable")}: {summary.redeemableCount} ($
              {summary.redeemableValueUsd.toFixed(2)})
            </span>
          )}
        </div>
        <div className="nws-poly-pos-actions">
          <button
            type="button"
            className="wt-btn-soft nws-poly-sync-btn"
            disabled={syncingJournal}
            onClick={() => void handleSyncJournal()}
          >
            {t("Sync Journal")}
          </button>
          <button
            type="button"
            className="f-icon-btn nws-poly-mini-refresh"
            aria-label={t("Refresh balances")}
            title={t("Refresh balances")}
            disabled={loading}
            onClick={() => void load(true)}
          >
            <RefreshCw size={11} aria-hidden="true" />
          </button>
        </div>
      </div>

      {error && <div className="nws-poly-error">{error}</div>}
      {notice && <div className="nws-poly-notice">{notice}</div>}

      <div className="nws-poly-pos-list">
        {summary.positions.map((pos) => (
          <div
            key={`${pos.walletId ?? ""}:${pos.tokenId || pos.conditionId}`}
            className="nws-poly-pos-row"
          >
            <div className="nws-poly-pos-title">
              <span
                className={`f-pill f-mono ${pos.outcome.toUpperCase() === "NO" ? "is-danger" : "is-ok"}`}
              >
                {pos.outcome}
              </span>
              <span className="nws-poly-pos-q">{pos.title || pos.slug}</span>
            </div>
            <div className="nws-poly-pos-metrics f-mono">
              <span>{pos.currentSize.toFixed(1)} sh</span>
              <span>
                {(pos.avgPrice * 100).toFixed(0)}¢ →{" "}
                {(pos.currentPrice * 100).toFixed(0)}¢
              </span>
              <span>${pos.currentValueUsd.toFixed(2)}</span>
              <span
                className={
                  pos.unrealizedPnlUsd >= 0
                    ? "nws-mkt-delta is-bull"
                    : "nws-mkt-delta is-bear"
                }
              >
                {pos.unrealizedPnlUsd >= 0 ? "+" : "-"}$
                {Math.abs(pos.unrealizedPnlUsd).toFixed(2)}
              </span>
              {pos.redeemable && pos.walletId ? (
                <button
                  type="button"
                  className="f-btn-primary nws-poly-redeem-btn"
                  disabled={redeemingId === pos.conditionId}
                  onClick={() => void handleRedeem(pos)}
                >
                  <ShieldCheck size={11} aria-hidden="true" />
                  <span>
                    {redeemingId === pos.conditionId
                      ? t("Redeeming…")
                      : t("Redeem")}
                  </span>
                </button>
              ) : (
                <button
                  type="button"
                  className="wt-btn-soft nws-poly-trade-btn"
                  onClick={() =>
                    onTradePosition({
                      id: pos.slug || pos.conditionId,
                      venue: "polymarket",
                      slug: pos.slug || pos.eventSlug || "",
                      question: pos.title || pos.slug || "Polymarket",
                      category: "macro",
                      yesProb:
                        pos.outcome.toUpperCase() === "NO"
                          ? Math.max(0.01, 1 - pos.currentPrice)
                          : pos.currentPrice,
                      noProb:
                        pos.outcome.toUpperCase() === "NO"
                          ? pos.currentPrice
                          : Math.max(0.01, 1 - pos.currentPrice),
                      volume24h: pos.currentValueUsd,
                      liquidity: pos.currentValueUsd,
                      change24h: 0,
                      endDate: pos.endDate,
                      url: pos.url || "",
                      region: "global",
                      lat: 0,
                      lon: 0,
                      updatedAt: pos.lastEventAt || 0,
                    })
                  }
                >
                  {t("Trade")}
                </button>
              )}
            </div>
          </div>
        ))}
      </div>

      <StepUpModal
        mode={stepUp.stepUpMode}
        busy={redeemingId !== ""}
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
    </section>
  );
}
