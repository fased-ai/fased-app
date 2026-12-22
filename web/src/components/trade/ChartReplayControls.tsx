import { useMemo, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { ChevronRight, Pause, Play, RotateCcw, X } from "../../icons";
import {
  computeReplayStats,
  executeReplayTrade,
  flattenReplayPosition,
  placeReplayPendingOrder,
  type ReplayOrderType,
} from "./chart-replay";
import { saveReplayToJournal } from "../../quantlab-desk";
import { type ChartTileConfig } from "../../market-data";

import type { useChartReplay } from "./useChartReplay";
export function ChartReplayControls({
  replay,
  tile,
  onNotifyBanner,
  onExit,
}: {
  replay: ReturnType<typeof useChartReplay>;
  tile: ChartTileConfig;
  onNotifyBanner?: (message: string) => void;
  onExit: () => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const {
    candles,
    displayCandles,
    replayIndex,
    replaySim,
    setReplaySim,
    replayPlaying,
    setReplayPlaying,
    replaySpeed,
    setReplaySpeed,
    stepReplayForward,
    resetReplayMode,
    scrubReplay,
  } = replay;
  const latest = displayCandles.at(-1);
  const [replayQty, setReplayQty] = useState("1");
  const [replayOrderType, setReplayOrderType] =
    useState<ReplayOrderType>("market");
  const [replayTriggerPrice, setReplayTriggerPrice] = useState("");
  const [replayStopLoss, setReplayStopLoss] = useState("");
  const [replayTakeProfit, setReplayTakeProfit] = useState("");
  const [replaySaveBusy, setReplaySaveBusy] = useState(false);
  const replayMarkPrice = latest?.close ?? 0;
  const replayStats = useMemo(
    () => computeReplayStats(replaySim, replayMarkPrice),
    [replayMarkPrice, replaySim],
  );
  function placeReplayOrder(side: "buy" | "sell") {
    const bar = displayCandles[displayCandles.length - 1];
    const qty = Number(replayQty) > 0 ? Number(replayQty) : 1;
    if (!bar) return;
    const sl = Number(replayStopLoss);
    const tp = Number(replayTakeProfit);
    const bracketOpts = {
      ...(Number.isFinite(sl) && sl > 0 ? { stopLoss: sl } : {}),
      ...(Number.isFinite(tp) && tp > 0 ? { takeProfit: tp } : {}),
    };
    if (replayOrderType === "market") {
      setReplaySim((prev) =>
        executeReplayTrade(prev, side, qty, bar.close, bar.time, bracketOpts),
      );
      return;
    }
    const triggerPx = Number(replayTriggerPrice);
    if (!Number.isFinite(triggerPx) || triggerPx <= 0) return;
    setReplaySim((prev) =>
      placeReplayPendingOrder(prev, {
        side,
        orderType: replayOrderType,
        price: triggerPx,
        qty,
        ...bracketOpts,
        time: bar.time,
      }),
    );
  }

  function flattenReplay() {
    const bar = displayCandles[displayCandles.length - 1];
    if (!bar) return;
    setReplaySim((prev) => flattenReplayPosition(prev, bar.close, bar.time));
  }

  async function saveReplaySessionToJournal() {
    if (
      core.mode !== "ready" ||
      replaySim.trades.length === 0 ||
      replaySaveBusy
    ) {
      return;
    }
    setReplaySaveBusy(true);
    try {
      for (const fill of replaySim.trades) {
        const createdMs =
          fill.entryTime > 1_000_000_000_000
            ? fill.entryTime
            : fill.entryTime * 1000;
        const closedMs =
          fill.exitTime > 1_000_000_000_000
            ? fill.exitTime
            : fill.exitTime * 1000;
        await saveReplayToJournal(core, {
          id: `replay-${tile.id}-${fill.id}`
            .replace(/[^A-Za-z0-9._-]/g, "-")
            .slice(0, 64),
          source: "replay",
          venue: tile.venue,
          symbol: tile.symbol,
          side: fill.side,
          entryPrice: fill.entryPrice,
          exitPrice: fill.exitPrice,
          quantity: fill.qty,
          pnlUsd: fill.pnlUsd,
          setupTag: "bar-replay",
          reason: fill.reason || "Bar Replay session",
          notes: `${tile.symbol} ${tile.interval} Bar Replay`,
          createdAt: createdMs > 0 ? createdMs : undefined,
          closedAt: closedMs > 0 ? closedMs : undefined,
        });
      }
      onNotifyBanner?.(t("Saved to Journal"));
    } catch {
      onNotifyBanner?.(t("Failed to save replay"));
    } finally {
      setReplaySaveBusy(false);
    }
  }

  if (!replay.replayActive || !candles.length) return null;
  return (
    <div className="trd-replay-bar" data-testid={`chart-replay-bar-${tile.id}`}>
      <div className="trd-replay-transport">
        <button
          type="button"
          className={`icon-button ${replayPlaying ? "is-selected" : ""}`}
          data-testid={`chart-replay-play-${tile.id}`}
          aria-label={replayPlaying ? t("Pause") : t("Play")}
          title={replayPlaying ? t("Pause") : t("Play")}
          onClick={() => setReplayPlaying((v) => !v)}
        >
          {replayPlaying ? (
            <Pause size={13} aria-hidden="true" />
          ) : (
            <Play size={13} aria-hidden="true" />
          )}
        </button>
        <button
          type="button"
          className="trade-mini-btn"
          data-testid={`chart-replay-step-${tile.id}`}
          aria-label={t("Step")}
          disabled={replayIndex >= candles.length - 1}
          onClick={() => stepReplayForward(1)}
        >
          <ChevronRight size={12} aria-hidden="true" />
          <span>+1</span>
        </button>
        <button
          type="button"
          className="trade-mini-btn"
          data-testid={`chart-replay-step5-${tile.id}`}
          aria-label={t("Step 5 bars")}
          disabled={replayIndex >= candles.length - 1}
          onClick={() => stepReplayForward(5)}
        >
          <span>+5</span>
        </button>
        <button
          type="button"
          className="icon-button"
          aria-label={t("Reset")}
          title={t("Reset")}
          onClick={resetReplayMode}
        >
          <RotateCcw size={13} aria-hidden="true" />
        </button>
        <div className="trd-fp-seg" role="group" aria-label={t("Speed")}>
          {([1, 2, 5, 10] as const).map((spd) => (
            <button
              key={spd}
              type="button"
              className={replaySpeed === spd ? "is-selected" : ""}
              onClick={() => setReplaySpeed(spd)}
            >
              {spd}x
            </button>
          ))}
        </div>
      </div>

      <div className="trd-replay-scrub-wrap">
        <input
          type="range"
          className="trd-replay-scrubber"
          aria-label={t("Replay bar")}
          min={0}
          max={Math.max(0, candles.length - 1)}
          value={Math.min(replayIndex, Math.max(0, candles.length - 1))}
          onChange={(e) => scrubReplay(e.target.valueAsNumber)}
        />
        <span className="subtle mono">{`${replayIndex + 1}/${candles.length}`}</span>
      </div>

      <div className="trd-replay-sim">
        <div className="trd-fp-seg" role="group" aria-label={t("Order type")}>
          {(
            [
              { id: "market", label: "Mkt" },
              { id: "limit", label: "Lmt" },
              { id: "stop", label: "Stp" },
            ] as const
          ).map((ot) => (
            <button
              key={ot.id}
              type="button"
              className={replayOrderType === ot.id ? "is-selected" : ""}
              onClick={() => {
                setReplayOrderType(ot.id);
                if (ot.id !== "market" && !replayTriggerPrice && latest) {
                  setReplayTriggerPrice(String(latest.close));
                }
              }}
            >
              {t(ot.label)}
            </button>
          ))}
        </div>
        {replayOrderType !== "market" && (
          <input
            type="number"
            step="any"
            className="trd-replay-price mono"
            data-testid={`chart-replay-price-${tile.id}`}
            aria-label={t("Trigger price")}
            placeholder={t("Price")}
            value={replayTriggerPrice}
            onChange={(e) => setReplayTriggerPrice(e.target.value)}
          />
        )}
        <input
          type="number"
          className="trd-replay-qty mono"
          aria-label={t("Quantity")}
          min="0.01"
          step="0.25"
          value={replayQty}
          onChange={(e) => setReplayQty(e.target.value)}
        />
        <input
          type="number"
          step="any"
          className="trd-replay-bracket mono"
          aria-label={t("Stop Loss")}
          placeholder="SL"
          value={replayStopLoss}
          onChange={(e) => setReplayStopLoss(e.target.value)}
        />
        <input
          type="number"
          step="any"
          className="trd-replay-bracket mono"
          aria-label={t("Take Profit")}
          placeholder="TP"
          value={replayTakeProfit}
          onChange={(e) => setReplayTakeProfit(e.target.value)}
        />
        <button
          type="button"
          className="trade-mini-btn"
          data-testid={`chart-replay-buy-${tile.id}`}
          onClick={() => placeReplayOrder("buy")}
        >
          {t("Buy")}
        </button>
        <button
          type="button"
          className="trade-mini-btn"
          data-testid={`chart-replay-sell-${tile.id}`}
          onClick={() => placeReplayOrder("sell")}
        >
          {t("Sell")}
        </button>
        {replayStats.pendingCount > 0 && (
          <button
            type="button"
            className="trade-mini-btn"
            title={t("Cancel pending replay orders")}
            onClick={() =>
              setReplaySim((prev) => ({ ...prev, pendingOrders: [] }))
            }
          >
            {replayStats.pendingCount} {t("Pend")}
          </button>
        )}
        {replaySim.position && (
          <button
            type="button"
            className="trade-mini-btn"
            data-testid={`chart-replay-flat-${tile.id}`}
            onClick={flattenReplay}
          >
            {t("Flat")}
          </button>
        )}
        {replaySim.trades.length > 0 && core.mode === "ready" && (
          <button
            type="button"
            className="trade-mini-btn"
            data-testid={`replay-save-journal-${tile.id}`}
            disabled={replaySaveBusy}
            onClick={() => void saveReplaySessionToJournal()}
          >
            {t("Save to Journal")}
          </button>
        )}
        <span
          className={`mono trd-replay-stats ${replayStats.totalPnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
          title={t(
            "Bar replay assumes full fills with no fees, queue or latency. Stops take priority. Intrabar entries require a confirming close for profit targets.",
          )}
          data-testid={`chart-replay-stats-${tile.id}`}
        >
          {`${replayStats.totalPnlUsd >= 0 ? "+" : "-"}$${Math.abs(replayStats.totalPnlUsd).toFixed(2)} · ${replayStats.tradeCount}T`}
        </span>
        <button
          type="button"
          className="icon-button"
          data-testid={`chart-replay-exit-${tile.id}`}
          aria-label={t("Exit")}
          title={t("Exit")}
          onClick={onExit}
        >
          <X size={13} aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}
