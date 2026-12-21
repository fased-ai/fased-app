import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import { useEffect } from "react";
import { consumeTradeNewsHandoff } from "../../news";
import {
  consumeTradeChartHandoff,
  TRADE_CHART_HANDOFF_EVENT,
} from "../../quantlab-desk";
import {
  mergePlotStrategyIndicators,
  PRIMARY_CHART_INTERVALS,
  type Interval,
} from "../../market-data";
import { consumeTradeSolanaHandoff } from "../../trade-engine";
export function useTradeHandoffs(
  session: TradeSession,
  tradeLayout: TradeLayout,
) {
  // Consume deep-link handoff from #strategies, #journal, #wallets, #news, or Agent Action Cards.
  useEffect(() => {
    function focus(
      venue?: string,
      symbol?: string,
      interval?: Interval,
      scriptId?: string,
    ) {
      tradeLayout.setConfig((prev) => ({
        ...prev,
        tiles: prev.tiles.map((tile) => {
          if (tile.id !== prev.activeTileId) return tile;
          const changed =
            (venue && venue !== tile.venue) ||
            (symbol && symbol !== tile.symbol);
          return {
            ...tile,
            venue: venue || tile.venue,
            symbol: symbol || tile.symbol,
            ...(changed
              ? { label: undefined, pool: undefined, coinId: undefined }
              : {}),
            ...(interval ? { interval } : {}),
            ...(scriptId
              ? {
                  scriptId,
                  indicators: mergePlotStrategyIndicators(
                    tile.indicators,
                    scriptId,
                  ),
                }
              : {}),
          };
        }),
      }));
    }
    const consumeHandoffs = () => {
      const chartHandoff = consumeTradeChartHandoff();
      if (chartHandoff) {
        if (chartHandoff.kind === "plot_script") {
          focus(
            chartHandoff.venue,
            chartHandoff.symbol,
            chartHandoff.interval as Interval,
            chartHandoff.scriptId,
          );
          return;
        }
        if (chartHandoff.kind === "plot_backtest") {
          session.setBacktestOverlay({
            scriptId: chartHandoff.scriptId || undefined,
            scriptName: chartHandoff.scriptName || undefined,
            venue: chartHandoff.venue,
            symbol: chartHandoff.symbol,
            interval: chartHandoff.interval,
            trades: chartHandoff.trades,
          });
          focus(
            chartHandoff.venue,
            chartHandoff.symbol,
            chartHandoff.interval as Interval,
            chartHandoff.scriptId,
          );
          return;
        }
        if (chartHandoff.kind === "replay_journal") {
          const entry = chartHandoff.entry;
          const rawSym = chartHandoff.symbol || entry?.symbol || "BTC";
          const isSolMint =
            /^[1-9A-HJ-NP-Za-km-z]{32,48}$/.test(rawSym.trim()) &&
            /[a-z]/.test(rawSym.trim());
          const rawVenue = (chartHandoff.venue || entry?.venue || "")
            .trim()
            .toLowerCase();
          const normVenue =
            rawVenue &&
            rawVenue !== "paper" &&
            rawVenue !== "csv" &&
            rawVenue !== "manual"
              ? rawVenue
              : isSolMint
                ? "solana"
                : "hyperliquid";
          if (entry) {
            session.setJournalReplayOverlay({
              id: entry.id,
              venue: normVenue,
              symbol: rawSym,
              side: entry.side,
              entryPrice: entry.entryPrice,
              exitPrice: entry.exitPrice,
              stopPrice: entry.stopPrice,
              targetPrice: entry.targetPrice,
              pnlUsd: entry.pnlUsd,
              pnlR: entry.pnlR,
              createdAt: entry.createdAt,
              closedAt: entry.closedAt,
            });
          }
          focus(normVenue, rawSym);
          return;
        }
        if (chartHandoff.kind === "open_position") {
          const rawSym = chartHandoff.symbol.trim() || "BTC";
          const rawVenue =
            chartHandoff.venue.trim().toLowerCase() || "hyperliquid";
          focus(rawVenue, rawSym);
          return;
        }
        if (chartHandoff.kind === "prefill_idea") {
          const rawSym = chartHandoff.symbol.trim() || "BTC";
          const rawVenue =
            chartHandoff.venue.trim().toLowerCase() || "hyperliquid";
          const tf = chartHandoff.timeframe as Interval | undefined;
          focus(rawVenue, rawSym, tf);
          const nonce = Date.now();
          if (
            (chartHandoff.stopPrice && chartHandoff.stopPrice > 0) ||
            (chartHandoff.targetPrice && chartHandoff.targetPrice > 0)
          ) {
            session.setPrefillBracket({
              side: chartHandoff.side,
              entry: chartHandoff.entryPrice ?? 0,
              stop: chartHandoff.stopPrice ?? 0,
              target: chartHandoff.targetPrice ?? 0,
              quantity: 0,
              nonce,
            });
          } else if (chartHandoff.entryPrice && chartHandoff.entryPrice > 0) {
            session.setPrefillPrice({
              price: chartHandoff.entryPrice,
              side: chartHandoff.side,
              nonce,
            });
          } else {
            session.setPrefillSide({ side: chartHandoff.side, nonce });
          }
          return;
        }
      }
      try {
        const focusRaw = sessionStorage.getItem("fased.trade.focus.v1");
        if (focusRaw) {
          sessionStorage.removeItem("fased.trade.focus.v1");
          const parsed = JSON.parse(focusRaw) as {
            venue?: string;
            symbol?: string;
            interval?: string;
          };
          if (
            parsed &&
            typeof parsed === "object" &&
            (parsed.symbol || parsed.venue)
          ) {
            focus(
              parsed.venue,
              parsed.symbol,
              PRIMARY_CHART_INTERVALS.includes(parsed.interval as Interval)
                ? (parsed.interval as Interval)
                : undefined,
            );
          }
        }
      } catch {}
      try {
        const orderRaw = sessionStorage.getItem("fased.trade.order.draft.v1");
        if (orderRaw) {
          sessionStorage.removeItem("fased.trade.order.draft.v1");
          const parsed = JSON.parse(orderRaw) as {
            venue?: string;
            symbol?: string;
            side?: "buy" | "sell";
            price?: number;
            entry?: number;
            stop?: number;
            target?: number;
            quantity?: number;
          };
          if (parsed && typeof parsed === "object") {
            if (parsed.symbol || parsed.venue) {
              focus(parsed.venue, parsed.symbol);
            }
            const nonce = Date.now();
            if (
              typeof parsed.entry === "number" &&
              parsed.entry > 0 &&
              typeof parsed.stop === "number" &&
              parsed.stop > 0 &&
              typeof parsed.target === "number" &&
              parsed.target > 0
            ) {
              session.setPrefillBracket({
                side: parsed.side === "sell" ? "sell" : "buy",
                entry: parsed.entry,
                stop: parsed.stop,
                target: parsed.target,
                quantity:
                  typeof parsed.quantity === "number" && parsed.quantity > 0
                    ? parsed.quantity
                    : 0.1,
                nonce,
              });
            } else if (typeof parsed.price === "number" && parsed.price > 0) {
              session.setPrefillPrice({
                price: parsed.price,
                ...(parsed.side === "buy" || parsed.side === "sell"
                  ? { side: parsed.side }
                  : {}),
                nonce,
              });
            } else if (parsed.side === "buy" || parsed.side === "sell") {
              session.setPrefillSide({ side: parsed.side, nonce });
            }
          }
        }
      } catch {}
      const newsHandoff = consumeTradeNewsHandoff();
      if (newsHandoff) {
        focus(newsHandoff.venue, newsHandoff.symbol);
        if (newsHandoff.side) {
          session.setPrefillSide({
            side: newsHandoff.side,
            nonce: Date.now(),
          });
        }
        return;
      }
      const handoff = consumeTradeSolanaHandoff();
      if (!handoff) return;
      if (handoff.mint) {
        session.setInitialSolanaMint(handoff.mint);
      }
      if (handoff.symbol) {
        focus("solana", handoff.symbol);
      }
    };
    consumeHandoffs();
    window.addEventListener("hashchange", consumeHandoffs);
    window.addEventListener(TRADE_CHART_HANDOFF_EVENT, consumeHandoffs);
    return () => {
      window.removeEventListener("hashchange", consumeHandoffs);
      window.removeEventListener(TRADE_CHART_HANDOFF_EVENT, consumeHandoffs);
    };
  }, [session.route]);
}
