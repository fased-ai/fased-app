import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import type { ChartTiles } from "./useChartTiles";
import {
  ensureTilesForLayout,
  type FreeformPaneId,
  type TradeTerminalTemplateId,
} from "../../market-data";
import {
  getTradeTerminalTemplate,
  MAX_TRADE_CHART_TILES,
} from "../../components/trade/trade-terminal-templates";
export function useTerminalLayout(
  session: TradeSession,
  tradeLayout: TradeLayout,
  chartTiles: ChartTiles,
) {
  function addFreeformChartTile(): string | null {
    const curTiles = session.configRef.current.tiles;
    if (curTiles.length >= MAX_TRADE_CHART_TILES) return null;
    const base = chartTiles.activeTile ?? curTiles[0];
    if (!base) return null;
    const nextId = `t${curTiles.length + 1}-${Date.now().toString(36).slice(-3)}`;
    tradeLayout.setConfig((prev) => {
      if (prev.tiles.length >= MAX_TRADE_CHART_TILES) return prev;
      return {
        ...prev,
        activeTileId: nextId,
        tiles: [
          ...prev.tiles,
          {
            ...base,
            id: nextId,
            drawings: [],
            paperOrders: [],
          },
        ],
      };
    });
    return nextId;
  }

  function handleSelectTerminalTemplate(tplId: TradeTerminalTemplateId) {
    const spec = getTradeTerminalTemplate(tplId);
    if (!spec.modular) {
      tradeLayout.setConfig((prev) => ({
        ...prev,
        freeform: false,
        terminalTemplate: "compact",
      }));
      return;
    }
    tradeLayout.setConfig((prev) => ({
      ...prev,
      freeform: true,
      terminalTemplate: tplId,
      freeformLayout: undefined,
      tiles:
        tplId === "multi_chart" && prev.tiles.length < 4
          ? ensureTilesForLayout(prev.tiles, "2x2")
          : prev.tiles,
    }));
    session.setFreeformResetNonce((n) => n + 1);
  }

  function handleAddOrFocusPane(paneId: FreeformPaneId) {
    if (!session.configRef.current.freeform) {
      tradeLayout.setConfig((prev) => ({
        ...prev,
        freeform: true,
        terminalTemplate:
          prev.terminalTemplate && prev.terminalTemplate !== "compact"
            ? prev.terminalTemplate
            : "scalper",
      }));
    }
    session.setFreeformFocusPane({ id: paneId, nonce: Date.now() });
  }

  function removeFreeformChartTile(tileId: string) {
    tradeLayout.setConfig((prev) => {
      if (prev.tiles.length <= 1) return prev;
      const nextTiles = prev.tiles.filter((item) => item.id !== tileId);
      if (nextTiles.length === prev.tiles.length) return prev;
      const nextActive =
        prev.activeTileId === tileId ? nextTiles[0]?.id : prev.activeTileId;
      return {
        ...prev,
        activeTileId: nextActive,
        tiles: nextTiles,
      };
    });
  }

  return {
    addFreeformChartTile,
    handleSelectTerminalTemplate,
    handleAddOrFocusPane,
    removeFreeformChartTile,
  };
}
export type TerminalLayout = ReturnType<typeof useTerminalLayout>;
