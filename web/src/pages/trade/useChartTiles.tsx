import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import { useMemo, useRef } from "react";
import { updateDataPlugin } from "../../data-plugins";
import {
  ensureTilesForLayout,
  layoutTileCount,
  matchInstrumentSymbol,
  pluginIdForMarketVenue,
  type ChartTileConfig,
  type TradeLayoutMode,
  type WatchlistItem,
} from "../../market-data";
export function useChartTiles(session: TradeSession, tradeLayout: TradeLayout) {
  const visibleCount = layoutTileCount(tradeLayout.config.layout);
  const visibleTiles = useMemo(
    () => tradeLayout.config.tiles.slice(0, visibleCount),
    [tradeLayout.config.tiles, visibleCount],
  );
  const activeTile = useMemo(
    () =>
      visibleTiles.find(
        (item) => item.id === tradeLayout.config.activeTileId,
      ) ?? visibleTiles[0],
    [visibleTiles, tradeLayout.config.activeTileId],
  );

  function setLayout(layout: TradeLayoutMode) {
    tradeLayout.setConfig((prev) => {
      const nextTiles = ensureTilesForLayout(prev.tiles, layout);
      const count = layoutTileCount(layout);
      const activeStillVisible = nextTiles
        .slice(0, count)
        .some((x) => x.id === prev.activeTileId);
      return {
        ...prev,
        layout,
        tiles: nextTiles,
        activeTileId: activeStillVisible ? prev.activeTileId : nextTiles[0].id,
      };
    });
  }

  function updateTile(updated: ChartTileConfig) {
    const cur = session.configRef.current;
    const prevTile = cur.tiles.find((item) => item.id === updated.id);
    if (
      !session.suppressBroadcastRef.current &&
      cur.linkGroup &&
      cur.linkGroup !== "none" &&
      updated.id === cur.activeTileId &&
      prevTile &&
      (updated.venue !== prevTile.venue ||
        updated.symbol !== prevTile.symbol ||
        updated.interval !== prevTile.interval)
    ) {
      session.broadcastBusRef.current?.post({
        type: "link_symbol",
        group: cur.linkGroup,
        venue: updated.venue,
        symbol: updated.symbol,
        coinId: updated.coinId,
        label: updated.label,
        interval: updated.interval,
      });
    }
    tradeLayout.setConfig((prev) => {
      const oldTile = prev.tiles.find((item) => item.id === updated.id);
      const symChanged = Boolean(
        prev.syncSymbol &&
        oldTile &&
        (updated.symbol !== oldTile.symbol || updated.venue !== oldTile.venue),
      );
      const ivChanged = Boolean(
        prev.syncInterval && oldTile && updated.interval !== oldTile.interval,
      );
      return {
        ...prev,
        tiles: prev.tiles.map((item) => {
          if (item.id === updated.id) return updated;
          if (!symChanged && !ivChanged) return item;
          return {
            ...item,
            ...(symChanged
              ? {
                  venue: updated.venue,
                  symbol: updated.symbol,
                  coinId: updated.coinId,
                  label: updated.label,
                  pool: updated.pool,
                  priceMode: updated.priceMode,
                }
              : {}),
            ...(ivChanged ? { interval: updated.interval } : {}),
          };
        }),
      };
    });
  }

  function handleSelectSolanaChartToken(mint: string, sym?: string) {
    if (!activeTile || !mint) return;
    if (
      activeTile.venue.trim().toLowerCase() === "solana" &&
      activeTile.symbol === mint
    ) {
      return;
    }
    updateTile({
      ...activeTile,
      venue: "solana",
      symbol: mint,
      label: sym || activeTile.label,
      coinId: undefined,
      pool: undefined,
    });
  }

  const watchlistLoadSeqRef = useRef(0);
  async function loadWatchlistItem(item: WatchlistItem) {
    if (!activeTile) return;
    const reqSeq = ++watchlistLoadSeqRef.current;
    const tileSnapshot = activeTile;
    const vLow = item.venue.trim().toLowerCase();
    const isHl = vLow === "hyperliquid";
    const pluginId = pluginIdForMarketVenue(vLow);
    if (
      session.core.mode === "ready" &&
      vLow &&
      vLow !== "custom" &&
      (!session.enabledExchanges ||
        (!session.enabledExchanges.includes(vLow) &&
          !session.enabledExchanges.includes(pluginId)))
    ) {
      try {
        await updateDataPlugin(session.core, pluginId, {
          enabled: true,
          dataFeedEnabled: true,
        });
      } catch {
        // Proceed even if backend plugin toggle fails; tile displays honest upstream error.
      }
      if (watchlistLoadSeqRef.current !== reqSeq) return;
      session.setEnabledExchanges((prev) => {
        const base = prev ? [...prev] : [];
        if (!base.includes(vLow)) base.push(vLow);
        if (!base.includes(pluginId)) base.push(pluginId);
        return base;
      });
    }
    if (watchlistLoadSeqRef.current !== reqSeq) return;
    const matchedHl = isHl
      ? session.hlInstruments.find((it) =>
          matchInstrumentSymbol(
            "hyperliquid",
            item.symbol,
            it.symbol,
            undefined,
            it.coinId,
          ),
        )
      : undefined;
    updateTile({
      ...tileSnapshot,
      venue: item.venue,
      symbol: item.symbol,
      coinId: matchedHl?.coinId,
      label: item.label || undefined,
      pool: undefined,
      ...(vLow !== "solana" ? { priceMode: undefined } : {}),
      interval:
        (item.interval as ChartTileConfig["interval"]) || tileSnapshot.interval,
      style: (item.style as ChartTileConfig["style"]) || tileSnapshot.style,
    });
  }

  return {
    setLayout,
    updateTile,
    handleSelectSolanaChartToken,
    loadWatchlistItem,
    visibleTiles,
    activeTile,
  };
}
export type ChartTiles = ReturnType<typeof useChartTiles>;
