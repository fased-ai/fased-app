import {
  useEffect,
  useMemo,
  useState,
  useEffectEvent,
  type RefObject,
} from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { saveEventTrigger } from "../../automation";
import { getDrawingToolSpec, resolveDrawingShortcut } from "./drawing-catalog";
import { type MeasureDelta } from "./drawing-tools";
import {
  formatMarketPrice,
  type ChartDrawing,
  type ChartTileConfig,
  type DrawingToolMode,
} from "../../market-data";
import { type ChartAdapterHandle } from "./FasedChartAdapter";

export function useChartDrawing({
  tile,
  active,
  activeDrawings,
  chartHandleRef,
  effectiveDrawingsLocked,
  onUndoDrawing,
  onRedoDrawing,
  onDeleteDrawing,
  onChangeTile,
  onAddDrawing,
  onNotifyBanner,
  toUnitPrice,
  formatTileAxisVal,
  close,
}: {
  tile: ChartTileConfig;
  active: boolean;
  activeDrawings: ChartDrawing[];
  chartHandleRef: RefObject<ChartAdapterHandle | null>;
  effectiveDrawingsLocked: boolean;
  onUndoDrawing?: () => void;
  onRedoDrawing?: () => void;
  onDeleteDrawing?: (id: string) => void;
  onChangeTile: (tile: ChartTileConfig) => void;
  onAddDrawing?: (d: ChartDrawing) => void;
  onNotifyBanner?: (msg: string) => void;
  toUnitPrice: (v: number) => number;
  formatTileAxisVal: (v: number) => string;
  close?: number;
}) {
  const core = useCore();
  const { t } = useUI();
  const [tool, setTool] = useState<DrawingToolMode>("none");
  const [selectedDrawingId, setSelectedDrawingId] = useState<string | null>(
    null,
  );
  const [measureReadout, setMeasureReadout] = useState<MeasureDelta | null>(
    null,
  );
  const [drawingStage, setDrawingStage] = useState<number>(0);
  const selectedDrawing = useMemo(
    () =>
      selectedDrawingId
        ? (activeDrawings.find((d) => d.id === selectedDrawingId) ?? null)
        : null,
    [activeDrawings, selectedDrawingId],
  );
  useEffect(() => {
    if (selectedDrawingId && !selectedDrawing) {
      setSelectedDrawingId(null);
    }
  }, [selectedDrawingId, selectedDrawing]);

  const handleDeleteSingleDrawing = (drawingId: string) => {
    if (onDeleteDrawing) {
      onDeleteDrawing(drawingId);
    } else {
      onChangeTile({
        ...tile,
        drawings: tile.drawings.filter((d) => d.id !== drawingId),
      });
    }
    if (selectedDrawingId === drawingId) {
      setSelectedDrawingId(null);
    }
  };

  const onKey = useEffectEvent((e: KeyboardEvent) => {
    const target = e.target as HTMLElement | null;
    if (
      target &&
      (target.tagName === "INPUT" ||
        target.tagName === "TEXTAREA" ||
        target.tagName === "SELECT" ||
        target.isContentEditable)
    ) {
      return;
    }
    if (
      (e.key === "Delete" || e.key === "Backspace") &&
      selectedDrawingId &&
      !effectiveDrawingsLocked
    ) {
      e.preventDefault();
      handleDeleteSingleDrawing(selectedDrawingId);
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "z") {
      e.preventDefault();
      if (e.shiftKey) {
        onRedoDrawing?.();
      } else {
        onUndoDrawing?.();
      }
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "y") {
      e.preventDefault();
      onRedoDrawing?.();
      return;
    }
    if (e.key === "Enter" && tool !== "none") {
      if (chartHandleRef.current?.finishPendingDrawing?.()) {
        e.preventDefault();
        return;
      }
    }
    if (e.key === "Escape") {
      if (chartHandleRef.current?.cancelPendingDrawing?.()) {
        e.preventDefault();
        return;
      }
      if (selectedDrawingId || measureReadout || tool !== "none") {
        setSelectedDrawingId(null);
        setMeasureReadout(null);
        setTool("none");
      }
      return;
    }
    if (!effectiveDrawingsLocked) {
      const shortcutTool = resolveDrawingShortcut(e);
      if (shortcutTool) {
        e.preventDefault();
        setTool(shortcutTool);
        setMeasureReadout(null);
      }
    }
  });
  useEffect(() => {
    if (!active) return;
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [active]);
  const handleAddDrawingWithAlert = (d: ChartDrawing) => {
    const unitThreshold = toUnitPrice(d.p1.price);
    const enrichedDrawing: ChartDrawing =
      d.kind === "alert_line" && !d.label
        ? { ...d, label: `ALERT ${formatMarketPrice(unitThreshold)}` }
        : d;
    if (onAddDrawing) onAddDrawing(enrichedDrawing);
    else {
      onChangeTile({
        ...tile,
        drawings: [...tile.drawings, enrichedDrawing].slice(-32),
      });
    }
    if (enrichedDrawing.kind === "alert_line") {
      const isAbove =
        close != null && Number.isFinite(close)
          ? enrichedDrawing.p1.price >= close
          : true;
      if (core.mode === "ready") {
        void saveEventTrigger(core, {
          id: `alert-${enrichedDrawing.id}`.slice(0, 64),
          name: `${tile.symbol} @ ${formatMarketPrice(unitThreshold)}`.slice(
            0,
            64,
          ),
          kind: "price",
          enabled: true,
          cooldownSeconds: 60,
          condition: {
            venue: tile.venue,
            symbol: tile.symbol,
            interval: tile.interval,
            drawingId: enrichedDrawing.id,
            comparator: isAbove ? "cross_above" : "cross_below",
            threshold: unitThreshold,
          },
          action: {
            type: "notify",
            sendTelegram: true,
            severity: "warn",
          },
        })
          .then(() => {
            onNotifyBanner?.(
              `${t("Alert armed")}: ${tile.symbol} @ ${formatTileAxisVal(enrichedDrawing.p1.price)}`,
            );
          })
          .catch(() => {});
      } else {
        onNotifyBanner?.(
          `${t("Alert armed")}: ${tile.symbol} @ ${formatTileAxisVal(enrichedDrawing.p1.price)}`,
        );
      }
    }
  };
  const drawHintText = (() => {
    if (tool === "none") return "";
    if (tool === "zoom_box") return t("Drag area to zoom · Esc");
    if (effectiveDrawingsLocked && tool !== "measure") return "";
    if (tool === "measure") return t("Click or drag to measure · Esc");
    if (tool === "eraser") return t("Click any drawing to delete · Esc");
    const spec = getDrawingToolSpec(tool);
    if (spec.placement === "instant") {
      return t("Click chart to place · Esc");
    }
    if (spec.placement === "freehand") {
      return t("Hold & drag to draw · Esc");
    }
    if (spec.placement === "poly_path") {
      return drawingStage >= 2
        ? `${t("Click next point · Double-click or Enter to finish")} (${drawingStage})`
        : t("Click points to build path · Esc");
    }
    if (spec.placement === "multi_click") {
      return `${t("Click point")} ${Math.min(spec.maxPoints, drawingStage + 1)}/${spec.maxPoints} · Esc`;
    }
    if (spec.placement === "three_point") {
      if (drawingStage === 2) return t("Click third point · Esc");
      if (drawingStage === 1) return t("Click second point · Esc");
      return t("Click or drag baseline · Esc");
    }
    if (drawingStage === 1) return t("Click end point · Esc");
    return t("Click or drag start → end · Esc");
  })();

  return {
    tool,
    setTool,
    selectedDrawing,
    selectedDrawingId,
    setSelectedDrawingId,
    measureReadout,
    setMeasureReadout,
    setDrawingStage,
    drawHintText,
    handleAddDrawingWithAlert,
    handleDeleteSingleDrawing,
  };
}
