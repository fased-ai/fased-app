import {
  AlignJustify,
  Anchor,
  ArrowDownRight,
  ArrowUpRight,
  BarChart3,
  Bell,
  Eye,
  EyeOff,
  LockKeyhole,
  Magnet,
  Minus,
  MousePointer2,
  Percent,
  Pin,
  Redo2,
  Ruler,
  SlidersHorizontal,
  Square,
  Trash2,
  TrendingUp,
  Type,
  Undo2,
} from "../../icons";
import type { DrawingToolMode } from "../../market-data";

const RAIL_TOOLS: readonly {
  id: DrawingToolMode;
  label: string;
  Icon: typeof MousePointer2;
}[] = [
  { id: "none", label: "Cursor", Icon: MousePointer2 },
  { id: "hline", label: "H-Line", Icon: Minus },
  { id: "trendline", label: "Trendline", Icon: TrendingUp },
  { id: "channel", label: "Channel", Icon: AlignJustify },
  { id: "fib", label: "Fibonacci", Icon: Percent },
  { id: "rect", label: "Rectangle", Icon: Square },
  { id: "frvp", label: "Fixed-Range VP", Icon: BarChart3 },
  { id: "avwap", label: "Anchored VWAP", Icon: Anchor },
  { id: "long_rr", label: "Long R:R", Icon: ArrowUpRight },
  { id: "short_rr", label: "Short R:R", Icon: ArrowDownRight },
  { id: "alert_line", label: "Price Alert", Icon: Bell },
  { id: "text", label: "Text", Icon: Type },
  { id: "measure", label: "Measure", Icon: Ruler },
];

export function ChartDrawingRail({
  tileId,
  tool,
  magnet,
  stayInDrawingMode = false,
  drawingsLocked = false,
  drawingsHidden = false,
  canUndo = false,
  canRedo = false,
  overlayCount,
  indicatorCount = 0,
  t,
  onSelectTool,
  onToggleMagnet,
  onToggleStayInDrawingMode,
  onToggleLock,
  onToggleHide,
  onUndo,
  onRedo,
  onClearAll,
  onClearIndicators,
}: {
  tileId: string;
  tool: DrawingToolMode;
  magnet: boolean;
  stayInDrawingMode?: boolean;
  drawingsLocked?: boolean;
  drawingsHidden?: boolean;
  canUndo?: boolean;
  canRedo?: boolean;
  overlayCount: number;
  indicatorCount?: number;
  t: (key: string) => string;
  onSelectTool: (next: DrawingToolMode) => void;
  onToggleMagnet: () => void;
  onToggleStayInDrawingMode?: () => void;
  onToggleLock?: () => void;
  onToggleHide?: () => void;
  onUndo?: () => void;
  onRedo?: () => void;
  onClearAll: () => void;
  onClearIndicators?: () => void;
}) {
  return (
    <nav
      className="trd-draw-rail"
      aria-label={t("Drawing tool")}
      data-testid={`chart-draw-rail-${tileId}`}
    >
      {RAIL_TOOLS.map(({ id, label, Icon }) => {
        const active = tool === id;
        return (
          <button
            key={id}
            type="button"
            className={`icon-button trd-draw-rail-btn ${active ? "is-selected" : ""}`}
            data-testid={`draw-tool-${id}-${tileId}`}
            aria-label={t(label)}
            title={t(label)}
            aria-pressed={active}
            onClick={() =>
              onSelectTool(id === tool && id !== "none" ? "none" : id)
            }
          >
            <Icon size={14} aria-hidden="true" />
          </button>
        );
      })}
      <span className="trd-draw-rail-div" aria-hidden="true" />
      <button
        type="button"
        className={`icon-button trd-draw-rail-btn ${magnet ? "is-selected" : ""}`}
        data-testid={`draw-magnet-${tileId}`}
        aria-label={t("Magnet")}
        title={t("Magnet")}
        aria-pressed={magnet}
        onClick={onToggleMagnet}
      >
        <Magnet size={14} aria-hidden="true" />
      </button>
      {onToggleStayInDrawingMode && (
        <button
          type="button"
          className={`icon-button trd-draw-rail-btn ${stayInDrawingMode ? "is-selected" : ""}`}
          data-testid={`draw-stay-${tileId}`}
          aria-label={t("Stay in drawing mode")}
          title={t("Stay in drawing mode")}
          aria-pressed={stayInDrawingMode}
          onClick={onToggleStayInDrawingMode}
        >
          <Pin size={14} aria-hidden="true" />
        </button>
      )}
      {onToggleLock && (
        <button
          type="button"
          className={`icon-button trd-draw-rail-btn ${drawingsLocked ? "is-selected" : ""}`}
          data-testid={`draw-lock-${tileId}`}
          aria-label={t("Lock drawings")}
          title={t("Lock drawings")}
          aria-pressed={drawingsLocked}
          onClick={onToggleLock}
        >
          <LockKeyhole size={14} aria-hidden="true" />
        </button>
      )}
      {onToggleHide && (
        <button
          type="button"
          className={`icon-button trd-draw-rail-btn ${drawingsHidden ? "is-selected" : ""}`}
          data-testid={`draw-hide-${tileId}`}
          aria-label={t("Hide drawings")}
          title={t("Hide drawings")}
          aria-pressed={drawingsHidden}
          onClick={onToggleHide}
        >
          {drawingsHidden ? (
            <EyeOff size={14} aria-hidden="true" />
          ) : (
            <Eye size={14} aria-hidden="true" />
          )}
        </button>
      )}
      {(onUndo || onRedo) && (
        <>
          {onUndo && (
            <button
              type="button"
              className="icon-button trd-draw-rail-btn"
              data-testid={`draw-undo-${tileId}`}
              aria-label={t("Undo drawing")}
              title={t("Undo drawing")}
              disabled={!canUndo}
              onClick={onUndo}
            >
              <Undo2 size={14} aria-hidden="true" />
            </button>
          )}
          {onRedo && (
            <button
              type="button"
              className="icon-button trd-draw-rail-btn"
              data-testid={`draw-redo-${tileId}`}
              aria-label={t("Redo drawing")}
              title={t("Redo drawing")}
              disabled={!canRedo}
              onClick={onRedo}
            >
              <Redo2 size={14} aria-hidden="true" />
            </button>
          )}
        </>
      )}
      {overlayCount > 0 && (
        <button
          type="button"
          className="icon-button trd-draw-rail-btn"
          data-testid={`chart-clear-drawings-${tileId}`}
          aria-label={t("Clear drawings")}
          title={t("Clear drawings")}
          onClick={onClearAll}
        >
          <Trash2 size={14} aria-hidden="true" />
        </button>
      )}
      {indicatorCount > 0 && onClearIndicators && (
        <button
          type="button"
          className="icon-button trd-draw-rail-btn"
          data-testid={`chart-clear-indicators-${tileId}`}
          aria-label={t("Clear all indicators")}
          title={t("Clear all indicators")}
          onClick={onClearIndicators}
        >
          <SlidersHorizontal size={14} aria-hidden="true" />
        </button>
      )}
    </nav>
  );
}
