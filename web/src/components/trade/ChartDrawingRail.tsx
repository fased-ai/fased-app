import {
  AlignJustify,
  Anchor,
  ArrowDownRight,
  ArrowUpRight,
  Bell,
  Magnet,
  Minus,
  MousePointer2,
  Percent,
  Ruler,
  Trash2,
  TrendingUp,
  Type,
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
  overlayCount,
  t,
  onSelectTool,
  onToggleMagnet,
  onClearAll,
}: {
  tileId: string;
  tool: DrawingToolMode;
  magnet: boolean;
  overlayCount: number;
  t: (key: string) => string;
  onSelectTool: (next: DrawingToolMode) => void;
  onToggleMagnet: () => void;
  onClearAll: () => void;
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
            <Icon size={13} aria-hidden="true" />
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
        <Magnet size={13} aria-hidden="true" />
      </button>
      {overlayCount > 0 && (
        <button
          type="button"
          className="icon-button trd-draw-rail-btn"
          data-testid={`chart-clear-drawings-${tileId}`}
          aria-label={t("Clear drawings")}
          title={t("Clear drawings")}
          onClick={onClearAll}
        >
          <Trash2 size={13} aria-hidden="true" />
        </button>
      )}
    </nav>
  );
}
