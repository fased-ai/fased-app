import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import type { TradeInstruments } from "./useTradeInstruments";
import { deleteEventTrigger, saveEventTrigger } from "../../automation";
import {
  deleteDrawing,
  formatMarketPrice,
  saveDrawing,
  symbolOverlayKey,
  type ChartDrawing,
  type ChartTileConfig,
} from "../../market-data";
export function useTradeDrawings(
  session: TradeSession,
  tradeLayout: TradeLayout,
  tradeInstruments: TradeInstruments,
) {
  function pushDrawingHistory(ovKey: string, snapshot: ChartDrawing[]) {
    const rec = session.drawingHistoryRef.current[ovKey] ?? {
      past: [],
      future: [],
    };
    rec.past = [...rec.past.slice(-29), snapshot.map((d) => ({ ...d }))];
    rec.future = [];
    session.drawingHistoryRef.current[ovKey] = rec;
    session.setDrawingHistoryTick((n) => n + 1);
  }

  function applyDrawingSnapshot(
    tile: ChartTileConfig,
    nextList: ChartDrawing[],
    prevList: ChartDrawing[],
  ) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    tradeLayout.setConfig((prev) => {
      const nextMap = { ...(prev.drawingsBySymbol ?? {}) };
      if (nextList.length > 0) nextMap[ovKey] = nextList;
      else delete nextMap[ovKey];
      return {
        ...prev,
        drawingsBySymbol: nextMap,
        tiles: prev.tiles.map((item) =>
          item.id === tile.id ? { ...item, drawings: nextList } : item,
        ),
      };
    });
    if (session.core.mode === "ready") {
      const nextIds = new Set(nextList.map((d) => d.id));
      for (const prevD of prevList) {
        if (!nextIds.has(prevD.id)) {
          void deleteDrawing(session.core, prevD.id).catch(() => {});
        }
      }
      for (const d of nextList) {
        void saveDrawing(session.core, {
          ...d,
          venue: tile.venue,
          symbol: tile.symbol,
          interval: tile.interval,
        }).catch(() => {});
      }
    }
  }

  function undoDrawings(tile: ChartTileConfig) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const rec = session.drawingHistoryRef.current[ovKey];
    if (!rec || rec.past.length === 0) return;
    const current =
      session.configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    const previous = rec.past.pop()!;
    rec.future = [...rec.future.slice(-29), current.map((d) => ({ ...d }))];
    session.setDrawingHistoryTick((n) => n + 1);
    applyDrawingSnapshot(tile, previous, current);
  }

  function redoDrawings(tile: ChartTileConfig) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const rec = session.drawingHistoryRef.current[ovKey];
    if (!rec || rec.future.length === 0) return;
    const current =
      session.configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    const nextList = rec.future.pop()!;
    rec.past = [...rec.past.slice(-29), current.map((d) => ({ ...d }))];
    session.setDrawingHistoryTick((n) => n + 1);
    applyDrawingSnapshot(tile, nextList, current);
  }

  function addDrawing(tile: ChartTileConfig, d: ChartDrawing) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const current =
      session.configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    pushDrawingHistory(ovKey, current);
    const enriched: ChartDrawing = {
      ...d,
      venue: tile.venue,
      symbol: tile.symbol,
      interval: tile.interval,
    };
    tradeLayout.setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const nextList = [...(curMap[ovKey] ?? []), enriched].slice(-32);
      return { ...prev, drawingsBySymbol: { ...curMap, [ovKey]: nextList } };
    });
    if (session.core.mode === "ready") {
      void saveDrawing(session.core, enriched).catch(() => {});
    }
  }

  function syncAlertLineTrigger(tile: ChartTileConfig, drawing: ChartDrawing) {
    if (session.core.mode !== "ready" || drawing.kind !== "alert_line") return;
    const price = drawing.p1?.price;
    if (!Number.isFinite(price) || price <= 0) return;
    const refPx =
      tile.venue === "solana"
        ? tradeInstruments.activeSolanaMeta?.priceUsd
        : tradeInstruments.activeInstrument?.markPrice;
    const isAbove =
      typeof refPx === "number" && Number.isFinite(refPx) && refPx > 0
        ? price >= refPx
        : true;
    void saveEventTrigger(session.core, {
      id: `alert-${drawing.id}`.slice(0, 64),
      name: `${tile.symbol} @ ${formatMarketPrice(price)}`.slice(0, 64),
      kind: "price",
      enabled: true,
      cooldownSeconds: 60,
      condition: {
        venue: tile.venue,
        symbol: tile.symbol,
        interval: tile.interval,
        drawingId: drawing.id,
        comparator: isAbove ? "cross_above" : "cross_below",
        threshold: price,
      },
      action: {
        type: "notify",
        sendTelegram: true,
        severity: "warn",
      },
    }).catch(() => {});
  }

  function updateDrawingPrice(
    tile: ChartTileConfig,
    drawingId: string,
    newPrice: number,
  ) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const current = session.configRef.current.drawingsBySymbol?.[ovKey] ?? [];
    pushDrawingHistory(ovKey, current);
    const existing = current.find((d) => d.id === drawingId);
    const nextLabel =
      existing?.kind === "alert_line"
        ? `ALERT ${formatMarketPrice(newPrice)}`
        : existing?.label;
    const updatedDrawing: ChartDrawing | null = existing
      ? {
          ...existing,
          venue: tile.venue,
          symbol: tile.symbol,
          interval: tile.interval,
          p1: { ...existing.p1, price: newPrice },
          label: nextLabel,
        }
      : null;
    tradeLayout.setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const list = curMap[ovKey] ?? [];
      const nextList = list.map((d) =>
        d.id === drawingId
          ? {
              ...d,
              p1: { ...d.p1, price: newPrice },
              label:
                d.kind === "alert_line"
                  ? `ALERT ${formatMarketPrice(newPrice)}`
                  : d.label,
            }
          : d,
      );
      return { ...prev, drawingsBySymbol: { ...curMap, [ovKey]: nextList } };
    });
    if (session.core.mode === "ready" && updatedDrawing) {
      void saveDrawing(session.core, updatedDrawing).catch(() => {});
      if (updatedDrawing.kind === "alert_line") {
        syncAlertLineTrigger(tile, updatedDrawing);
      }
    }
  }

  function updateDrawingFull(tile: ChartTileConfig, nextDrawing: ChartDrawing) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const current =
      session.configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    pushDrawingHistory(ovKey, current);
    const enriched: ChartDrawing = {
      ...nextDrawing,
      venue: tile.venue,
      symbol: tile.symbol,
      interval: tile.interval,
      label:
        nextDrawing.kind === "alert_line" &&
        Number.isFinite(nextDrawing.p1?.price) &&
        nextDrawing.p1.price > 0
          ? nextDrawing.label?.trim() ||
            `ALERT ${formatMarketPrice(nextDrawing.p1.price)}`
          : nextDrawing.label,
    };
    tradeLayout.setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const list = curMap[ovKey] ?? [];
      const nextList = list.some((d) => d.id === enriched.id)
        ? list.map((d) => (d.id === enriched.id ? enriched : d))
        : [...list, enriched].slice(-32);
      return { ...prev, drawingsBySymbol: { ...curMap, [ovKey]: nextList } };
    });
    if (session.core.mode === "ready") {
      void saveDrawing(session.core, enriched).catch(() => {});
      if (enriched.kind === "alert_line") {
        syncAlertLineTrigger(tile, enriched);
      }
    }
  }

  function deleteSingleDrawing(tile: ChartTileConfig, drawingId: string) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const current =
      session.configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    const removed = current.find((d) => d.id === drawingId);
    pushDrawingHistory(ovKey, current);
    tradeLayout.setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const nextList = (curMap[ovKey] ?? []).filter((d) => d.id !== drawingId);
      const nextMap = { ...curMap };
      if (nextList.length > 0) nextMap[ovKey] = nextList;
      else delete nextMap[ovKey];
      return {
        ...prev,
        drawingsBySymbol: nextMap,
        tiles: prev.tiles.map((item) =>
          item.id === tile.id
            ? {
                ...item,
                drawings: item.drawings.filter((d) => d.id !== drawingId),
              }
            : item,
        ),
      };
    });
    if (session.core.mode === "ready") {
      void deleteDrawing(session.core, drawingId).catch(() => {});
      if (removed?.kind === "alert_line") {
        void deleteEventTrigger(
          session.core,
          `alert-${drawingId}`.slice(0, 64),
        ).catch(() => {});
      }
    }
  }

  function clearOverlays(tile: ChartTileConfig) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const existing =
      tradeLayout.config.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    if (existing.length > 0) {
      pushDrawingHistory(ovKey, existing);
    }
    tradeLayout.setConfig((prev) => {
      const nextDrawings = { ...(prev.drawingsBySymbol ?? {}) };
      delete nextDrawings[ovKey];
      const nextOrders = { ...(prev.paperOrdersBySymbol ?? {}) };
      delete nextOrders[ovKey];
      return {
        ...prev,
        drawingsBySymbol: nextDrawings,
        paperOrdersBySymbol: nextOrders,
        tiles: prev.tiles.map((item) =>
          item.id === tile.id
            ? { ...item, drawings: [], paperOrders: [] }
            : item,
        ),
      };
    });
    if (session.core.mode === "ready" && existing.length > 0) {
      void Promise.allSettled(
        existing.flatMap((d) => {
          const ops: Promise<unknown>[] = [deleteDrawing(session.core, d.id)];
          if (d.kind === "alert_line") {
            ops.push(
              deleteEventTrigger(session.core, `alert-${d.id}`.slice(0, 64)),
            );
          }
          return ops;
        }),
      );
    }
  }

  return {
    undoDrawings,
    redoDrawings,
    addDrawing,
    updateDrawingPrice,
    updateDrawingFull,
    deleteSingleDrawing,
    clearOverlays,
  };
}
