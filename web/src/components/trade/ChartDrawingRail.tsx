import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  Activity,
  AlignJustify,
  Anchor,
  ArrowDown,
  ArrowDownRight,
  ArrowUp,
  ArrowUpRight,
  BarChart3,
  Bell,
  Brush,
  Check,
  ChevronRight,
  Circle,
  CircleDot,
  Columns3,
  Crosshair,
  Eraser,
  Eye,
  EyeOff,
  Flag,
  GitBranch,
  GripHorizontal,
  Highlighter,
  Info,
  LockKeyhole,
  Magnet,
  MapPin,
  MessageSquare,
  Minus,
  MousePointer2,
  MoveDiagonal,
  MoveHorizontal,
  MoveVertical,
  PenTool,
  Percent,
  Pin,
  Redo2,
  Ruler,
  Shapes,
  Slash,
  SlidersHorizontal,
  Spline,
  Square,
  Star,
  Sticker,
  Tag,
  Trash2,
  TrendingUp,
  Triangle,
  Type,
  Undo2,
  Waves,
  Waypoints,
  X,
  ZoomIn,
} from "../../icons";
import type {
  ChartCursorStyle,
  DrawingToolMode,
  MagnetMode,
} from "../../market-data";
import {
  DRAWING_BUCKETS,
  TRADING_STAMPS,
  getDrawingToolItem,
  type DrawingBucketId,
  type DrawingFavoritesState,
  type TradingStampId,
} from "./drawing-catalog";
import "./ChartDrawingRail.css";

type RailIconComponent = typeof MousePointer2;

export function getDrawingToolIcon(
  tool: DrawingToolMode,
  cursorStyle: ChartCursorStyle = "crosshair",
): RailIconComponent {
  switch (tool) {
    case "none":
      return cursorStyle === "arrow"
        ? MousePointer2
        : cursorStyle === "dot"
          ? CircleDot
          : Crosshair;
    case "eraser":
      return Eraser;
    case "trendline":
      return TrendingUp;
    case "ray":
      return MoveDiagonal;
    case "ext_line":
      return Slash;
    case "info_line":
      return Info;
    case "hline":
      return Minus;
    case "hray":
      return MoveHorizontal;
    case "vline":
      return MoveVertical;
    case "crossline":
      return Crosshair;
    case "channel":
      return AlignJustify;
    case "regression":
      return Activity;
    case "fib":
      return Percent;
    case "fib_ext":
      return SlidersHorizontal;
    case "fib_channel":
      return Columns3;
    case "fib_time":
      return BarChart3;
    case "pitchfork":
      return GitBranch;
    case "xabcd":
      return Waypoints;
    case "head_shoulders":
      return Spline;
    case "wave_impulse":
    case "wave_correction":
      return Waves;
    case "bars_pattern":
      return BarChart3;
    case "long_rr":
      return ArrowUpRight;
    case "short_rr":
      return ArrowDownRight;
    case "frvp":
      return BarChart3;
    case "avwap":
      return Anchor;
    case "alert_line":
      return Bell;
    case "brush":
      return Brush;
    case "highlighter":
      return Highlighter;
    case "arrow":
      return ArrowUpRight;
    case "arrow_up":
      return ArrowUp;
    case "arrow_down":
      return ArrowDown;
    case "rect":
      return Square;
    case "rot_rect":
      return Shapes;
    case "circle":
    case "ellipse":
      return Circle;
    case "triangle":
      return Triangle;
    case "path":
      return PenTool;
    case "text":
      return Type;
    case "callout":
      return MessageSquare;
    case "price_label":
      return Tag;
    case "pin_note":
      return MapPin;
    case "stamp":
      return Sticker;
    case "measure":
      return Ruler;
    case "zoom_box":
      return ZoomIn;
    default:
      return Flag;
  }
}

type OpenMenuState = {
  kind: "bucket" | "magnet" | "hide" | "clear";
  bucketId?: DrawingBucketId;
  top: number;
  left: number;
} | null;

export function ChartDrawingRail({
  tileId,
  tool,
  cursorStyle = "crosshair",
  activeStamp = "star",
  magnet = false,
  magnetMode,
  stayInDrawingMode = false,
  drawingsLocked = false,
  drawingsHidden = false,
  indicatorsHidden = false,
  positionsHidden = false,
  canUndo = false,
  canRedo = false,
  overlayCount,
  indicatorCount = 0,
  favorites,
  t,
  onSelectTool,
  onSelectCursorStyle,
  onSelectStamp,
  onToggleMagnet,
  onSelectMagnetMode,
  onToggleStayInDrawingMode,
  onToggleLock,
  onToggleHide,
  onToggleHideIndicators,
  onToggleHidePositions,
  onToggleHideAll,
  onToggleFavoriteTool,
  onToggleFavoritesBar,
  onUndo,
  onRedo,
  onClearAll,
  onClearIndicators,
}: {
  tileId: string;
  tool: DrawingToolMode;
  cursorStyle?: ChartCursorStyle;
  activeStamp?: TradingStampId;
  magnet?: boolean;
  magnetMode?: MagnetMode;
  stayInDrawingMode?: boolean;
  drawingsLocked?: boolean;
  drawingsHidden?: boolean;
  indicatorsHidden?: boolean;
  positionsHidden?: boolean;
  canUndo?: boolean;
  canRedo?: boolean;
  overlayCount: number;
  indicatorCount?: number;
  favorites?: DrawingFavoritesState;
  t: (key: string) => string;
  onSelectTool: (next: DrawingToolMode, bucketId?: DrawingBucketId) => void;
  onSelectCursorStyle?: (style: ChartCursorStyle) => void;
  onSelectStamp?: (stamp: TradingStampId) => void;
  onToggleMagnet: () => void;
  onSelectMagnetMode?: (mode: MagnetMode) => void;
  onToggleStayInDrawingMode?: () => void;
  onToggleLock?: () => void;
  onToggleHide?: () => void;
  onToggleHideIndicators?: () => void;
  onToggleHidePositions?: () => void;
  onToggleHideAll?: () => void;
  onToggleFavoriteTool?: (toolId: DrawingToolMode) => void;
  onToggleFavoritesBar?: () => void;
  onUndo?: () => void;
  onRedo?: () => void;
  onClearAll: () => void;
  onClearIndicators?: () => void;
}) {
  const [openMenu, setOpenMenu] = useState<OpenMenuState>(null);
  const flyoutRef = useRef<HTMLDivElement | null>(null);
  const railRef = useRef<HTMLElement | null>(null);

  const effectiveMagnet: MagnetMode = magnetMode ?? (magnet ? "strong" : "off");

  useEffect(() => {
    if (!openMenu) return;
    const onDocDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (
        (flyoutRef.current && target && flyoutRef.current.contains(target)) ||
        (railRef.current && target && railRef.current.contains(target))
      ) {
        return;
      }
      setOpenMenu(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpenMenu(null);
    };
    document.addEventListener("pointerdown", onDocDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDocDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [openMenu]);

  const openAnchoredMenu = (
    triggerEl: HTMLElement,
    next: Omit<NonNullable<OpenMenuState>, "top" | "left">,
  ) => {
    setOpenMenu((prev) => {
      if (prev && prev.kind === next.kind && prev.bucketId === next.bucketId) {
        return null;
      }
      const rect = triggerEl.getBoundingClientRect();
      const maxTop = Math.max(8, window.innerHeight - 360);
      return {
        ...next,
        top: Math.max(8, Math.min(rect.top, maxTop)),
        left: Math.min(window.innerWidth - 240, rect.right + 6),
      };
    });
  };

  const activeBucket = openMenu?.bucketId
    ? (DRAWING_BUCKETS.find((b) => b.id === openMenu.bucketId) ?? null)
    : null;

  const anyHidden = drawingsHidden || indicatorsHidden || positionsHidden;

  return (
    <>
      <nav
        ref={railRef}
        className="trd-draw-rail"
        aria-label={t("Drawing tool")}
        data-testid={`chart-draw-rail-${tileId}`}
      >
        {DRAWING_BUCKETS.map((bucket) => {
          const activeInBucket = bucket.tools.find((item) => item.id === tool);
          const remembered = favorites?.lastByBucket?.[bucket.id];
          const primaryTool: DrawingToolMode =
            activeInBucket?.id ?? remembered ?? bucket.defaultTool;
          const isSelected = Boolean(activeInBucket);
          const Icon = getDrawingToolIcon(primaryTool, cursorStyle);
          const primaryDef =
            bucket.tools.find((item) => item.id === primaryTool) ??
            bucket.tools[0];
          const isFlyoutOpen =
            openMenu?.kind === "bucket" && openMenu.bucketId === bucket.id;
          const primaryTestId =
            bucket.id === "cursor" && primaryTool === "none"
              ? `draw-tool-none-${tileId}`
              : `draw-bucket-${bucket.id}-${tileId}`;
          return (
            <div key={bucket.id} className="trd-draw-bucket-wrap">
              <button
                type="button"
                className={`icon-button trd-draw-rail-btn ${isSelected ? "is-selected" : ""}`}
                data-testid={primaryTestId}
                aria-label={t(primaryDef.label)}
                title={`${t(bucket.label)} · ${t(primaryDef.label)}${primaryDef.shortcut ? ` (${primaryDef.shortcut})` : ""}`}
                aria-pressed={isSelected}
                onClick={(e) => {
                  if (bucket.id === "cursor") {
                    onSelectTool(primaryTool, bucket.id);
                    setOpenMenu(null);
                    return;
                  }
                  if (isSelected) {
                    openAnchoredMenu(e.currentTarget, {
                      kind: "bucket",
                      bucketId: bucket.id,
                    });
                  } else {
                    onSelectTool(primaryTool, bucket.id);
                    setOpenMenu(null);
                  }
                }}
              >
                <Icon size={14} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="trd-draw-caret"
                data-testid={`draw-bucket-menu-${bucket.id}-${tileId}`}
                aria-label={`${t(bucket.label)} ${t("menu")}`}
                title={t(bucket.label)}
                aria-expanded={isFlyoutOpen}
                onClick={(e) => {
                  e.stopPropagation();
                  openAnchoredMenu(
                    e.currentTarget.parentElement ?? e.currentTarget,
                    {
                      kind: "bucket",
                      bucketId: bucket.id,
                    },
                  );
                }}
              >
                <ChevronRight size={9} aria-hidden="true" />
              </button>
            </div>
          );
        })}

        <span className="trd-draw-rail-div" aria-hidden="true" />

        <button
          type="button"
          className={`icon-button trd-draw-rail-btn ${tool === "measure" ? "is-selected" : ""}`}
          data-testid={`draw-tool-measure-${tileId}`}
          aria-label={t("Measure")}
          title={t("Measure")}
          aria-pressed={tool === "measure"}
          onClick={() => {
            setOpenMenu(null);
            onSelectTool(tool === "measure" ? "none" : "measure");
          }}
        >
          <Ruler size={14} aria-hidden="true" />
        </button>

        <button
          type="button"
          className={`icon-button trd-draw-rail-btn ${tool === "zoom_box" ? "is-selected" : ""}`}
          data-testid={`draw-tool-zoom_box-${tileId}`}
          aria-label={t("Zoom Box")}
          title={t("Zoom Box")}
          aria-pressed={tool === "zoom_box"}
          onClick={() => {
            setOpenMenu(null);
            onSelectTool(tool === "zoom_box" ? "none" : "zoom_box");
          }}
        >
          <ZoomIn size={14} aria-hidden="true" />
        </button>

        <span className="trd-draw-rail-div" aria-hidden="true" />

        <div className="trd-draw-bucket-wrap">
          <button
            type="button"
            className={`icon-button trd-draw-rail-btn ${effectiveMagnet !== "off" ? "is-selected" : ""} ${effectiveMagnet === "strong" ? "is-magnet-strong" : ""}`}
            data-testid={`draw-magnet-${tileId}`}
            aria-label={t("Magnet")}
            title={
              effectiveMagnet === "strong"
                ? t("Strong Magnet")
                : effectiveMagnet === "weak"
                  ? t("Weak Magnet")
                  : t("Magnet")
            }
            aria-pressed={effectiveMagnet !== "off"}
            onClick={() => {
              setOpenMenu(null);
              onToggleMagnet();
            }}
          >
            <Magnet size={14} aria-hidden="true" />
            {effectiveMagnet !== "off" && (
              <span className="trd-draw-magnet-badge" aria-hidden="true">
                {effectiveMagnet === "strong" ? "S" : "W"}
              </span>
            )}
          </button>
          {onSelectMagnetMode && (
            <button
              type="button"
              className="trd-draw-caret"
              data-testid={`draw-magnet-menu-${tileId}`}
              aria-label={t("Magnet mode")}
              title={t("Magnet mode")}
              aria-expanded={openMenu?.kind === "magnet"}
              onClick={(e) => {
                e.stopPropagation();
                openAnchoredMenu(
                  e.currentTarget.parentElement ?? e.currentTarget,
                  {
                    kind: "magnet",
                  },
                );
              }}
            >
              <ChevronRight size={9} aria-hidden="true" />
            </button>
          )}
        </div>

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
          <div className="trd-draw-bucket-wrap">
            <button
              type="button"
              className={`icon-button trd-draw-rail-btn ${anyHidden ? "is-selected" : ""}`}
              data-testid={`draw-hide-${tileId}`}
              aria-label={t("Hide drawings")}
              title={t("Hide drawings")}
              aria-pressed={drawingsHidden}
              onClick={() => {
                setOpenMenu(null);
                onToggleHide();
              }}
            >
              {anyHidden ? (
                <EyeOff size={14} aria-hidden="true" />
              ) : (
                <Eye size={14} aria-hidden="true" />
              )}
            </button>
            <button
              type="button"
              className="trd-draw-caret"
              data-testid={`draw-hide-menu-${tileId}`}
              aria-label={t("Hide options")}
              title={t("Hide options")}
              aria-expanded={openMenu?.kind === "hide"}
              onClick={(e) => {
                e.stopPropagation();
                openAnchoredMenu(
                  e.currentTarget.parentElement ?? e.currentTarget,
                  {
                    kind: "hide",
                  },
                );
              }}
            >
              <ChevronRight size={9} aria-hidden="true" />
            </button>
          </div>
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

        {(overlayCount > 0 || indicatorCount > 0) && (
          <div className="trd-draw-bucket-wrap">
            <button
              type="button"
              className="icon-button trd-draw-rail-btn"
              data-testid={`chart-clear-drawings-${tileId}`}
              aria-label={t("Clear drawings")}
              title={t("Clear drawings")}
              onClick={() => {
                setOpenMenu(null);
                onClearAll();
              }}
            >
              <Trash2 size={14} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="trd-draw-caret"
              data-testid={`draw-clear-menu-${tileId}`}
              aria-label={t("Clear options")}
              title={t("Clear options")}
              aria-expanded={openMenu?.kind === "clear"}
              onClick={(e) => {
                e.stopPropagation();
                openAnchoredMenu(
                  e.currentTarget.parentElement ?? e.currentTarget,
                  {
                    kind: "clear",
                  },
                );
              }}
            >
              <ChevronRight size={9} aria-hidden="true" />
            </button>
          </div>
        )}

        {onToggleFavoritesBar && (
          <>
            <span className="trd-draw-rail-div" aria-hidden="true" />
            <button
              type="button"
              className={`icon-button trd-draw-rail-btn ${favorites?.visible ? "is-selected" : ""}`}
              data-testid={`draw-favorites-toggle-${tileId}`}
              aria-label={t("Favorites toolbar")}
              title={t("Favorites toolbar")}
              aria-pressed={Boolean(favorites?.visible)}
              onClick={onToggleFavoritesBar}
            >
              <Star size={14} aria-hidden="true" />
            </button>
          </>
        )}
      </nav>

      {openMenu &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            ref={flyoutRef}
            className="trd-draw-flyout"
            data-testid={`draw-flyout-${openMenu.bucketId ?? openMenu.kind}-${tileId}`}
            style={{ top: openMenu.top, left: openMenu.left }}
            role="menu"
          >
            {openMenu.kind === "bucket" && activeBucket && (
              <>
                {activeBucket.id === "cursor" && onSelectCursorStyle && (
                  <>
                    <div className="trd-draw-flyout-sec">{t("Cursor")}</div>
                    {(
                      [
                        {
                          id: "crosshair",
                          label: "Crosshair",
                          Icon: Crosshair,
                        },
                        { id: "dot", label: "Dot", Icon: CircleDot },
                        { id: "arrow", label: "Arrow", Icon: MousePointer2 },
                      ] as const
                    ).map(({ id, label, Icon }) => (
                      <div key={id} className="trd-draw-flyout-row">
                        <button
                          type="button"
                          role="menuitem"
                          className={`trd-draw-flyout-item ${tool === "none" && cursorStyle === id ? "is-active" : ""}`}
                          data-testid={`draw-cursor-${id}-${tileId}`}
                          onClick={() => {
                            onSelectCursorStyle(id);
                            onSelectTool("none", "cursor");
                            setOpenMenu(null);
                          }}
                        >
                          <Icon size={14} aria-hidden="true" />
                          <span className="trd-draw-flyout-label">
                            {t(label)}
                          </span>
                        </button>
                      </div>
                    ))}
                  </>
                )}

                {activeBucket.tools.map((item, idx) => {
                  if (activeBucket.id === "cursor" && item.id === "none") {
                    return null;
                  }
                  const prevSection =
                    idx > 0 ? activeBucket.tools[idx - 1].section : undefined;
                  const showSection =
                    item.section && item.section !== prevSection;
                  const Icon = getDrawingToolIcon(item.id, cursorStyle);
                  const isFav = Boolean(favorites?.tools.includes(item.id));
                  const isActive = tool === item.id;
                  return (
                    <div key={item.id}>
                      {showSection && (
                        <div className="trd-draw-flyout-sec">
                          {t(item.section!)}
                        </div>
                      )}
                      <div className="trd-draw-flyout-row">
                        <button
                          type="button"
                          role="menuitem"
                          className={`trd-draw-flyout-item ${isActive ? "is-active" : ""}`}
                          data-testid={`draw-tool-${item.id}-${tileId}`}
                          onClick={() => {
                            onSelectTool(item.id, activeBucket.id);
                            setOpenMenu(null);
                          }}
                        >
                          <Icon size={14} aria-hidden="true" />
                          <span className="trd-draw-flyout-label">
                            {t(item.label)}
                          </span>
                          {item.shortcut && (
                            <span className="trd-draw-flyout-kbd mono">
                              {item.shortcut}
                            </span>
                          )}
                        </button>
                        {onToggleFavoriteTool &&
                          activeBucket.id !== "cursor" && (
                            <button
                              type="button"
                              className={`trd-draw-star-btn ${isFav ? "is-fav" : ""}`}
                              data-testid={`draw-fav-star-${item.id}-${tileId}`}
                              aria-label={
                                isFav
                                  ? t("Remove from favorites")
                                  : t("Add to favorites")
                              }
                              aria-pressed={isFav}
                              onClick={(e) => {
                                e.stopPropagation();
                                onToggleFavoriteTool(item.id);
                              }}
                            >
                              <Star
                                size={12}
                                fill={isFav ? "currentColor" : "none"}
                                aria-hidden="true"
                              />
                            </button>
                          )}
                      </div>
                    </div>
                  );
                })}

                {activeBucket.id === "annotations" && onSelectStamp && (
                  <div className="trd-draw-stamp-grid" role="group">
                    {TRADING_STAMPS.map((st) => (
                      <button
                        key={st.id}
                        type="button"
                        className={`trd-draw-stamp-btn ${tool === "stamp" && activeStamp === st.id ? "is-active" : ""}`}
                        data-testid={`draw-stamp-${st.id}-${tileId}`}
                        title={t(st.label)}
                        onClick={() => {
                          onSelectStamp(st.id);
                          onSelectTool("stamp", "annotations");
                          setOpenMenu(null);
                        }}
                      >
                        <span className="mono">{st.short}</span>
                      </button>
                    ))}
                  </div>
                )}
              </>
            )}

            {openMenu.kind === "magnet" && onSelectMagnetMode && (
              <>
                <div className="trd-draw-flyout-sec">{t("Magnet mode")}</div>
                {(
                  [
                    { id: "off", label: "Off" },
                    { id: "weak", label: "Weak Magnet" },
                    { id: "strong", label: "Strong Magnet" },
                  ] as const
                ).map((opt) => (
                  <div key={opt.id} className="trd-draw-flyout-row">
                    <button
                      type="button"
                      role="menuitemradio"
                      aria-checked={effectiveMagnet === opt.id}
                      className={`trd-draw-flyout-item ${effectiveMagnet === opt.id ? "is-active" : ""}`}
                      data-testid={`draw-magnet-${opt.id}-${tileId}`}
                      onClick={() => {
                        onSelectMagnetMode(opt.id);
                        setOpenMenu(null);
                      }}
                    >
                      <Magnet size={13} aria-hidden="true" />
                      <span className="trd-draw-flyout-label">
                        {t(opt.label)}
                      </span>
                      {effectiveMagnet === opt.id && (
                        <Check size={12} aria-hidden="true" />
                      )}
                    </button>
                  </div>
                ))}
              </>
            )}

            {openMenu.kind === "hide" && (
              <>
                <div className="trd-draw-flyout-sec">{t("Hide options")}</div>
                {onToggleHide && (
                  <div className="trd-draw-flyout-row">
                    <button
                      type="button"
                      role="menuitemcheckbox"
                      aria-checked={drawingsHidden}
                      className={`trd-draw-flyout-item ${drawingsHidden ? "is-active" : ""}`}
                      data-testid={`draw-hide-drawings-${tileId}`}
                      onClick={() => {
                        onToggleHide();
                        setOpenMenu(null);
                      }}
                    >
                      <EyeOff size={13} aria-hidden="true" />
                      <span className="trd-draw-flyout-label">
                        {t("Hide drawings")}
                      </span>
                      {drawingsHidden && <Check size={12} aria-hidden="true" />}
                    </button>
                  </div>
                )}
                {onToggleHideIndicators && (
                  <div className="trd-draw-flyout-row">
                    <button
                      type="button"
                      role="menuitemcheckbox"
                      aria-checked={indicatorsHidden}
                      className={`trd-draw-flyout-item ${indicatorsHidden ? "is-active" : ""}`}
                      data-testid={`draw-hide-indicators-${tileId}`}
                      onClick={() => {
                        onToggleHideIndicators();
                        setOpenMenu(null);
                      }}
                    >
                      <SlidersHorizontal size={13} aria-hidden="true" />
                      <span className="trd-draw-flyout-label">
                        {t("Hide indicators")}
                      </span>
                      {indicatorsHidden && (
                        <Check size={12} aria-hidden="true" />
                      )}
                    </button>
                  </div>
                )}
                {onToggleHidePositions && (
                  <div className="trd-draw-flyout-row">
                    <button
                      type="button"
                      role="menuitemcheckbox"
                      aria-checked={positionsHidden}
                      className={`trd-draw-flyout-item ${positionsHidden ? "is-active" : ""}`}
                      data-testid={`draw-hide-positions-${tileId}`}
                      onClick={() => {
                        onToggleHidePositions();
                        setOpenMenu(null);
                      }}
                    >
                      <Eye size={13} aria-hidden="true" />
                      <span className="trd-draw-flyout-label">
                        {t("Hide positions & orders")}
                      </span>
                      {positionsHidden && (
                        <Check size={12} aria-hidden="true" />
                      )}
                    </button>
                  </div>
                )}
                {onToggleHideAll && (
                  <div className="trd-draw-flyout-row">
                    <button
                      type="button"
                      role="menuitem"
                      className="trd-draw-flyout-item"
                      data-testid={`draw-hide-all-${tileId}`}
                      onClick={() => {
                        onToggleHideAll();
                        setOpenMenu(null);
                      }}
                    >
                      <EyeOff size={13} aria-hidden="true" />
                      <span className="trd-draw-flyout-label">
                        {anyHidden ? t("Show all") : t("Hide all")}
                      </span>
                    </button>
                  </div>
                )}
              </>
            )}

            {openMenu.kind === "clear" && (
              <>
                <div className="trd-draw-flyout-sec">{t("Clear options")}</div>
                <div className="trd-draw-flyout-row">
                  <button
                    type="button"
                    role="menuitem"
                    className="trd-draw-flyout-item is-danger"
                    disabled={overlayCount === 0}
                    data-testid={`draw-clear-only-drawings-${tileId}`}
                    onClick={() => {
                      onClearAll();
                      setOpenMenu(null);
                    }}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                    <span className="trd-draw-flyout-label">
                      {`${t("Remove drawings")} (${overlayCount})`}
                    </span>
                  </button>
                </div>
                {onClearIndicators && (
                  <div className="trd-draw-flyout-row">
                    <button
                      type="button"
                      role="menuitem"
                      className="trd-draw-flyout-item is-danger"
                      disabled={indicatorCount === 0}
                      data-testid={`chart-clear-indicators-${tileId}`}
                      onClick={() => {
                        onClearIndicators();
                        setOpenMenu(null);
                      }}
                    >
                      <SlidersHorizontal size={13} aria-hidden="true" />
                      <span className="trd-draw-flyout-label">
                        {`${t("Remove indicators")} (${indicatorCount})`}
                      </span>
                    </button>
                  </div>
                )}
                {onClearIndicators && (
                  <div className="trd-draw-flyout-row">
                    <button
                      type="button"
                      role="menuitem"
                      className="trd-draw-flyout-item is-danger"
                      disabled={overlayCount === 0 && indicatorCount === 0}
                      data-testid={`draw-clear-everything-${tileId}`}
                      onClick={() => {
                        onClearAll();
                        onClearIndicators();
                        setOpenMenu(null);
                      }}
                    >
                      <Trash2 size={13} aria-hidden="true" />
                      <span className="trd-draw-flyout-label">
                        {t("Remove drawings & indicators")}
                      </span>
                    </button>
                  </div>
                )}
              </>
            )}
          </div>,
          document.body,
        )}
    </>
  );
}

export function ChartDrawingFavoritesBar({
  tileId,
  tool,
  favorites,
  containerRef,
  t,
  onSelectTool,
  onMove,
  onHide,
}: {
  tileId: string;
  tool: DrawingToolMode;
  favorites: DrawingFavoritesState;
  containerRef: React.RefObject<HTMLDivElement | null>;
  t: (key: string) => string;
  onSelectTool: (next: DrawingToolMode) => void;
  onMove: (x: number, y: number) => void;
  onHide: () => void;
}) {
  const dragRef = useRef<{
    pointerId: number;
    startClientX: number;
    startClientY: number;
    origX: number;
    origY: number;
  } | null>(null);

  if (!favorites.visible || favorites.tools.length === 0) return null;

  return (
    <div
      className="trd-draw-fav-bar"
      data-testid={`draw-favorites-bar-${tileId}`}
      style={{ left: favorites.x, top: favorites.y }}
      role="toolbar"
      aria-label={t("Favorites toolbar")}
    >
      <button
        type="button"
        className="trd-draw-fav-grip"
        data-testid={`draw-favorites-drag-${tileId}`}
        aria-label={t("Move favorites toolbar")}
        title={t("Move favorites toolbar")}
        onPointerDown={(e) => {
          if (e.button !== 0) return;
          dragRef.current = {
            pointerId: e.pointerId,
            startClientX: e.clientX,
            startClientY: e.clientY,
            origX: favorites.x,
            origY: favorites.y,
          };
          try {
            e.currentTarget.setPointerCapture(e.pointerId);
          } catch {
            /* ignore */
          }
          e.preventDefault();
        }}
        onPointerMove={(e) => {
          const d = dragRef.current;
          if (!d) return;
          const host = containerRef.current;
          const maxX = Math.max(24, (host?.clientWidth ?? 480) - 180);
          const maxY = Math.max(24, (host?.clientHeight ?? 280) - 42);
          const nx = Math.max(
            8,
            Math.min(maxX, Math.round(d.origX + (e.clientX - d.startClientX))),
          );
          const ny = Math.max(
            8,
            Math.min(maxY, Math.round(d.origY + (e.clientY - d.startClientY))),
          );
          onMove(nx, ny);
        }}
        onPointerUp={(e) => {
          if (dragRef.current) {
            try {
              e.currentTarget.releasePointerCapture(dragRef.current.pointerId);
            } catch {
              /* ignore */
            }
            dragRef.current = null;
          }
        }}
        onPointerCancel={() => {
          dragRef.current = null;
        }}
      >
        <GripHorizontal size={12} aria-hidden="true" />
      </button>
      {favorites.tools.map((tid) => {
        const Icon = getDrawingToolIcon(tid);
        const itemDef = getDrawingToolItem(tid);
        const labelText = itemDef ? t(itemDef.label) : tid;
        const active = tool === tid;
        return (
          <button
            key={tid}
            type="button"
            className={`trd-draw-fav-btn ${active ? "is-selected" : ""}`}
            data-testid={`draw-fav-btn-${tid}-${tileId}`}
            aria-label={labelText}
            title={
              itemDef?.shortcut
                ? `${labelText} (${itemDef.shortcut})`
                : labelText
            }
            aria-pressed={active}
            onClick={() => onSelectTool(active ? "none" : tid)}
          >
            <Icon size={13} aria-hidden="true" />
          </button>
        );
      })}
      <button
        type="button"
        className="trd-draw-fav-btn"
        data-testid={`draw-favorites-close-${tileId}`}
        aria-label={t("Close")}
        title={t("Close")}
        onClick={onHide}
      >
        <X size={11} aria-hidden="true" />
      </button>
    </div>
  );
}
