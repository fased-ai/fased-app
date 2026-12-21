import type { TradeLayout } from "./useTradeLayout";
import type { TradeSession } from "./useTradeSession";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeAccountData } from "./useTradeAccountData";
import { useEffect } from "react";
import { createTradeBroadcastBus } from "../../components/trade/trade-broadcast";
export function useLinkedCharts(
  tradeLayout: TradeLayout,
  session: TradeSession,
  catalogs: TradeCatalogs,
  tradeAccountData: TradeAccountData,
) {
  useEffect(() => {
    const bus = createTradeBroadcastBus((msg) => {
      if (msg.type === "link_symbol") {
        const curGroup = session.configRef.current.linkGroup ?? "none";
        if (curGroup === "none" || curGroup !== msg.group) return;
        session.suppressBroadcastRef.current = true;
        tradeLayout.setConfig((prev) => ({
          ...prev,
          tiles: prev.tiles.map((tile) => {
            const shouldUpdate =
              tile.id === prev.activeTileId || Boolean(prev.syncSymbol);
            if (!shouldUpdate) return tile;
            return {
              ...tile,
              venue: msg.venue,
              symbol: msg.symbol,
              coinId: msg.coinId,
              label: msg.label,
              ...(msg.interval &&
              (tile.id === prev.activeTileId || prev.syncInterval)
                ? { interval: msg.interval }
                : {}),
              ...(msg.venue !== "solana" ? { priceMode: undefined } : {}),
            };
          }),
        }));
        queueMicrotask(() => {
          session.suppressBroadcastRef.current = false;
        });
        return;
      }
      if (msg.type === "refresh_orders") {
        void catalogs.refreshTrade();
        if (session.selectedVenueAccount?.id) {
          void tradeAccountData.refreshVenueAccountState(
            session.selectedVenueAccount.id,
          );
        }
        return;
      }
      if (msg.type === "pick_price") {
        tradeAccountData.openRightDockTab("trade");
        session.setPrefillPrice({
          price: msg.price,
          side: msg.side,
          nonce: Date.now(),
        });
      }
    });
    session.broadcastBusRef.current = bus;
    return () => {
      session.broadcastBusRef.current = null;
      bus.close();
    };
  }, [
    catalogs.refreshTrade,
    tradeAccountData.refreshVenueAccountState,
    session.selectedVenueAccount?.id,
    tradeLayout.setConfig,
  ]);
}
