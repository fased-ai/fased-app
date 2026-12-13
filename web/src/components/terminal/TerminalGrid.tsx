import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import { GripHorizontal, Maximize2, Minimize2, Plus, X } from "../../icons";
import {
  moveGridPane,
  resizeGridPane,
  TERMINAL_GRID_COLS,
  TERMINAL_GRID_VIEWPORT_ROWS,
  TERMINAL_MAX_GRID_ROWS,
  TERMINAL_MIN_PANE_H,
  TERMINAL_MIN_PANE_W,
  type GridRect,
} from "./terminal-grid-math";
import "./TerminalGrid.css";

interface DragInteraction<T extends GridRect> {
  mode: "move" | "resize-e" | "resize-s" | "resize-se";
  id: string;
  startClientX: number;
  startClientY: number;
  dx: number;
  dy: number;
  origX: number;
  origY: number;
  origW: number;
  origH: number;
  previewPanes: T[];
  swapTargetId: string;
  ghostX: number;
  ghostY: number;
  ghostW: number;
  ghostH: number;
}

export interface TerminalGridProps<T extends GridRect, TTab> {
  panes: T[];
  t: (key: string) => string;
  /** Minimum row height in px (e.g. 18 on #trade, 29 on #news). */
  minRowPx?: number;
  seamPx?: number;
  minPaneW?: number;
  minPaneH?: number;
  maxGridRows?: number;
  /** Mobile vertical stack breakpoint ("768" or "900"). */
  mobileStackBreakpoint?: "768" | "900";
  /** Controlled or uncontrolled maximized instanceId. */
  maximizedId?: string;
  onMaximizedIdChange?: (nextId: string) => void;
  /** Optional external maximized tile override (e.g. chart solo expand). */
  externalMaximizedId?: string;
  viewportTestId?: string;
  viewportClassName?: string;
  emptyState?: ReactNode;
  getTabs: (pane: T) => TTab[];
  getTabId: (tab: TTab) => string;
  getActiveTab: (pane: T) => TTab;
  getTabLabel: (pane: T, tab: TTab) => string;
  getTabTitle?: (pane: T, tab: TTab) => string;
  getHeadTitle?: (pane: T, activeTab: TTab) => string;
  getTileTestId?: (pane: T, activeTab: TTab) => string;
  getTileClassName?: (pane: T, activeTab: TTab) => string;
  getTileDataAttrs?: (
    pane: T,
    activeTab: TTab,
  ) => Record<string, string | number | undefined>;
  getHeadTestId?: (pane: T) => string;
  getTitleTestId?: (pane: T, activeTab: TTab) => string;
  getTabTestId?: (pane: T, tab: TTab) => string;
  getTabCloseTestId?: (pane: T, tab: TTab) => string;
  getAddTabTestId?: (pane: T) => string;
  getMaximizeTestId?: (pane: T) => string;
  getCloseTestId?: (pane: T) => string;
  getBodyTestId?: (pane: T, activeTab: TTab) => string;
  getBodyClassName?: (pane: T, activeTab: TTab) => string;
  getResizeTestId?: (pane: T) => string;
  isPaneFlush?: (pane: T, activeTab: TTab) => boolean;
  /** True when the tile body itself should scroll vertically (`overflow-y: auto`). False when children manage their own internal scroll (default). */
  isPaneBodyScroll?: (pane: T, activeTab: TTab) => boolean;
  isPaneMenuOpen?: (pane: T) => boolean;
  canClosePane?: (pane: T, panesCount: number) => boolean;
  renderHeaderLeftExtras?: (pane: T, activeTab: TTab) => ReactNode;
  renderPaneControls?: (pane: T, activeTab: TTab) => ReactNode;
  renderHeaderRightExtras?: (pane: T, activeTab: TTab) => ReactNode;
  renderBody: (pane: T, activeTab: TTab) => ReactNode;
  renderOverlays?: () => ReactNode;
  onCommitPanes: (nextPanes: T[]) => void;
  onMovePane?: (
    panes: T[],
    instanceId: string,
    rawX: number,
    rawY: number,
    swapTargetId?: string,
  ) => T[];
  onResizePane?: (
    panes: T[],
    instanceId: string,
    rawW: number,
    rawH: number,
  ) => T[];
  onSelectTab?: (pane: T, tabId: string) => void;
  onRemoveTab?: (pane: T, tab: TTab) => void;
  onOpenAddTab?: (e: ReactMouseEvent<HTMLButtonElement>, pane: T) => void;
  onRemovePane?: (pane: T) => void;
}

export function TerminalGrid<T extends GridRect, TTab>({
  panes,
  t,
  minRowPx = 20,
  seamPx = 2,
  minPaneW = TERMINAL_MIN_PANE_W,
  minPaneH = TERMINAL_MIN_PANE_H,
  maxGridRows = TERMINAL_MAX_GRID_ROWS,
  mobileStackBreakpoint = "768",
  maximizedId: controlledMaxId,
  onMaximizedIdChange,
  externalMaximizedId = "",
  viewportTestId,
  viewportClassName = "",
  emptyState,
  getTabs,
  getTabId,
  getActiveTab,
  getTabLabel,
  getTabTitle,
  getHeadTitle,
  getTileTestId,
  getTileClassName,
  getTileDataAttrs,
  getHeadTestId,
  getTitleTestId,
  getTabTestId,
  getTabCloseTestId,
  getAddTabTestId,
  getMaximizeTestId,
  getCloseTestId,
  getBodyTestId,
  getBodyClassName,
  getResizeTestId,
  isPaneFlush,
  isPaneBodyScroll,
  isPaneMenuOpen,
  canClosePane,
  renderHeaderLeftExtras,
  renderPaneControls,
  renderHeaderRightExtras,
  renderBody,
  renderOverlays,
  onCommitPanes,
  onMovePane,
  onResizePane,
  onSelectTab,
  onRemoveTab,
  onOpenAddTab,
  onRemovePane,
}: TerminalGridProps<T, TTab>) {
  const viewportRef = useRef<HTMLDivElement | null>(null);
  const [viewportSize, setViewportSize] = useState({ w: 1200, h: 720 });
  const [internalMaxId, setInternalMaxId] = useState("");
  const [drag, setDrag] = useState<DragInteraction<T> | null>(null);

  const maximizedId =
    controlledMaxId !== undefined ? controlledMaxId : internalMaxId;
  const setMaximizedId = (next: string) => {
    if (onMaximizedIdChange) onMaximizedIdChange(next);
    if (controlledMaxId === undefined) setInternalMaxId(next);
  };

  useEffect(() => {
    const el = viewportRef.current;
    if (!el) return;
    const measure = () => {
      const rect = el.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setViewportSize((prev) =>
          Math.abs(prev.w - rect.width) > 1 ||
          Math.abs(prev.h - rect.height) > 1
            ? { w: rect.width, h: rect.height }
            : prev,
        );
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const obs = new ResizeObserver(measure);
    obs.observe(el);
    return () => obs.disconnect();
  }, []);

  useEffect(() => {
    if (maximizedId && !panes.some((p) => p.instanceId === maximizedId)) {
      setMaximizedId("");
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [maximizedId, panes]);

  useEffect(() => {
    if (!maximizedId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMaximizedId("");
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [maximizedId]);

  const effectiveMaxId = externalMaximizedId || maximizedId;
  const visiblePanes = drag ? drag.previewPanes : panes;

  const totalRows = useMemo(
    () =>
      Math.max(
        TERMINAL_GRID_VIEWPORT_ROWS,
        visiblePanes.reduce((m, p) => Math.max(m, p.y + p.h), 0),
      ),
    [visiblePanes],
  );

  const colW = Math.max(10, viewportSize.w / TERMINAL_GRID_COLS);
  const rowH = Math.max(minRowPx, viewportSize.h / TERMINAL_GRID_VIEWPORT_ROWS);
  const canvasHeightPx = Math.max(viewportSize.h, Math.round(totalRows * rowH));

  const boundsOpts = useMemo(
    () => ({
      cols: TERMINAL_GRID_COLS,
      minW: minPaneW,
      minH: minPaneH,
      maxRows: maxGridRows,
    }),
    [minPaneW, minPaneH, maxGridRows],
  );

  const runMove = (
    cur: T[],
    id: string,
    rawX: number,
    rawY: number,
    swapId?: string,
  ): T[] =>
    onMovePane
      ? onMovePane(cur, id, rawX, rawY, swapId)
      : moveGridPane(cur, id, rawX, rawY, swapId, boundsOpts);

  const runResize = (cur: T[], id: string, rawW: number, rawH: number): T[] =>
    onResizePane
      ? onResizePane(cur, id, rawW, rawH)
      : resizeGridPane(cur, id, rawW, rawH, boundsOpts);

  function beginInteraction(
    e: ReactPointerEvent,
    pane: T,
    mode: DragInteraction<T>["mode"],
  ) {
    if (e.button !== 0 || effectiveMaxId) return;
    const target = e.target as HTMLElement | null;
    if (
      mode === "move" &&
      target?.closest(
        "button, input, select, a, [role='tab'], .fased-tg-pane-controls",
      )
    ) {
      return;
    }
    e.preventDefault();
    e.stopPropagation();

    const startClientX = e.clientX;
    const startClientY = e.clientY;
    const origX = pane.x;
    const origY = pane.y;
    const origW = pane.w;
    const origH = pane.h;
    const initialPanes = panes;

    let latestPreview = initialPanes;
    let moved = false;

    const handleMove = (ev: PointerEvent) => {
      const dx = ev.clientX - startClientX;
      const dy = ev.clientY - startClientY;
      if (!moved && Math.hypot(dx, dy) < 4) return;
      moved = true;

      if (mode === "move") {
        const deltaCols = Math.round(dx / colW);
        const deltaRows = Math.round(dy / rowH);
        const targetX = Math.max(
          0,
          Math.min(TERMINAL_GRID_COLS - origW, origX + deltaCols),
        );
        const targetY = Math.max(0, origY + deltaRows);

        const vp = viewportRef.current;
        let swapTargetId = "";
        if (vp) {
          const vpRect = vp.getBoundingClientRect();
          const ptrCol = (ev.clientX - vpRect.left) / colW;
          const ptrRow = (ev.clientY - vpRect.top + vp.scrollTop) / rowH;
          const hit = initialPanes.find((other) => {
            if (other.instanceId === pane.instanceId) return false;
            const padX = Math.min(1.2, other.w * 0.22);
            const padY = Math.min(1.2, other.h * 0.22);
            return (
              ptrCol >= other.x + padX &&
              ptrCol <= other.x + other.w - padX &&
              ptrRow >= other.y + padY &&
              ptrRow <= other.y + other.h - padY
            );
          });
          if (hit) swapTargetId = hit.instanceId;
        }

        const preview = runMove(
          initialPanes,
          pane.instanceId,
          targetX,
          targetY,
          swapTargetId || undefined,
        );
        latestPreview = preview;
        const resolved =
          preview.find((p) => p.instanceId === pane.instanceId) ?? pane;
        setDrag({
          mode,
          id: pane.instanceId,
          startClientX,
          startClientY,
          dx,
          dy,
          origX,
          origY,
          origW,
          origH,
          previewPanes: preview,
          swapTargetId,
          ghostX: resolved.x,
          ghostY: resolved.y,
          ghostW: resolved.w,
          ghostH: resolved.h,
        });
      } else {
        const nextW =
          mode === "resize-e" || mode === "resize-se"
            ? origW + Math.round(dx / colW)
            : origW;
        const nextH =
          mode === "resize-s" || mode === "resize-se"
            ? origH + Math.round(dy / rowH)
            : origH;
        const preview = runResize(initialPanes, pane.instanceId, nextW, nextH);
        latestPreview = preview;
        const resolved =
          preview.find((p) => p.instanceId === pane.instanceId) ?? pane;
        setDrag({
          mode,
          id: pane.instanceId,
          startClientX,
          startClientY,
          dx,
          dy,
          origX,
          origY,
          origW,
          origH,
          previewPanes: preview,
          swapTargetId: "",
          ghostX: resolved.x,
          ghostY: resolved.y,
          ghostW: resolved.w,
          ghostH: resolved.h,
        });
      }
    };

    const handleUp = () => {
      window.removeEventListener("pointermove", handleMove);
      window.removeEventListener("pointerup", handleUp);
      window.removeEventListener("pointercancel", handleUp);
      document.body.style.userSelect = "";
      document.body.style.cursor = "";
      setDrag(null);
      if (moved) {
        onCommitPanes(latestPreview);
      }
    };

    document.body.style.userSelect = "none";
    document.body.style.cursor =
      mode === "move"
        ? "grabbing"
        : mode === "resize-e"
          ? "ew-resize"
          : mode === "resize-s"
            ? "ns-resize"
            : "nwse-resize";
    window.addEventListener("pointermove", handleMove);
    window.addEventListener("pointerup", handleUp);
    window.addEventListener("pointercancel", handleUp);
  }

  return (
    <div
      ref={viewportRef}
      className={`fased-tg-viewport is-stack-${mobileStackBreakpoint} ${effectiveMaxId ? "is-maximized" : ""} ${viewportClassName}`}
      data-testid={viewportTestId}
    >
      {visiblePanes.length === 0 && emptyState ? (
        emptyState
      ) : (
        <div
          className="fased-tg-canvas"
          style={{ height: effectiveMaxId ? "100%" : `${canvasHeightPx}px` }}
        >
          {drag && (
            <div
              className="fased-tg-ghost"
              style={{
                left: `${drag.ghostX * colW + seamPx / 2}px`,
                top: `${drag.ghostY * rowH + seamPx / 2}px`,
                width: `${Math.max(40, drag.ghostW * colW - seamPx)}px`,
                height: `${Math.max(40, drag.ghostH * rowH - seamPx)}px`,
              }}
            />
          )}

          {visiblePanes.map((pane) => {
            const isMax = effectiveMaxId === pane.instanceId;
            if (effectiveMaxId && !isMax) return null;

            const isMoving =
              drag?.id === pane.instanceId && drag.mode === "move";
            const isResizing =
              drag?.id === pane.instanceId && drag.mode !== "move";
            const isSwapTarget = drag?.swapTargetId === pane.instanceId;

            const tabs = getTabs(pane);
            const activeTab = getActiveTab(pane);
            const activeTabId = getTabId(activeTab);
            const isMultiTab = tabs.length > 1;
            const menuOpen = isPaneMenuOpen ? isPaneMenuOpen(pane) : false;
            const isFlush = isPaneFlush ? isPaneFlush(pane, activeTab) : false;
            const isBodyScroll = isPaneBodyScroll
              ? isPaneBodyScroll(pane, activeTab)
              : false;
            const showClose = canClosePane
              ? canClosePane(pane, panes.length)
              : panes.length > 1;

            const leftPx = isMoving
              ? drag.origX * colW + drag.dx + seamPx / 2
              : pane.x * colW + seamPx / 2;
            const topPx = isMoving
              ? drag.origY * rowH + drag.dy + seamPx / 2
              : pane.y * rowH + seamPx / 2;
            const widthPx = Math.max(60, pane.w * colW - seamPx);
            const heightPx = Math.max(48, pane.h * rowH - seamPx);

            const tileExtraClass = getTileClassName
              ? getTileClassName(pane, activeTab)
              : "";
            const bodyExtraClass = getBodyClassName
              ? getBodyClassName(pane, activeTab)
              : "";
            const extraDataAttrs = getTileDataAttrs
              ? getTileDataAttrs(pane, activeTab)
              : undefined;
            const controls = renderPaneControls
              ? renderPaneControls(pane, activeTab)
              : null;

            return (
              <section
                key={pane.instanceId}
                className={`fased-tg-tile ${tileExtraClass} ${isMoving ? "is-dragging" : ""} ${isResizing ? "is-resizing" : ""} ${isSwapTarget ? "is-swap-target" : ""} ${isMax ? "is-maximized" : ""} ${menuOpen ? "is-menu-open" : ""}`}
                data-pane-group={pane.instanceId}
                data-testid={
                  getTileTestId ? getTileTestId(pane, activeTab) : undefined
                }
                {...extraDataAttrs}
                style={
                  isMax
                    ? undefined
                    : {
                        left: `${leftPx}px`,
                        top: `${topPx}px`,
                        width: `${widthPx}px`,
                        height: `${heightPx}px`,
                      }
                }
              >
                <header
                  className="fased-tg-head"
                  data-testid={getHeadTestId ? getHeadTestId(pane) : undefined}
                  title={
                    getHeadTitle
                      ? getHeadTitle(pane, activeTab)
                      : t("Drag to reorder")
                  }
                  onPointerDown={(e) => beginInteraction(e, pane, "move")}
                >
                  <div className="fased-tg-head-left">
                    {isMultiTab ? (
                      <div
                        className="fased-tg-tabstrip"
                        role="tablist"
                        aria-label={t("Pane tabs")}
                      >
                        {tabs.map((tb) => {
                          const tbId = getTabId(tb);
                          const isTabActive = tbId === activeTabId;
                          const label = getTabLabel(pane, tb);
                          const tabTitle = getTabTitle
                            ? getTabTitle(pane, tb)
                            : label;
                          return (
                            <div
                              key={tbId}
                              className={`fased-tg-tab-item ${isTabActive ? "is-active" : ""}`}
                            >
                              <button
                                type="button"
                                role="tab"
                                aria-selected={isTabActive}
                                data-testid={
                                  getTabTestId
                                    ? getTabTestId(pane, tb)
                                    : undefined
                                }
                                title={tabTitle}
                                className={`fased-tg-tab-btn ${isTabActive ? "is-active" : ""}`}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  onSelectTab?.(pane, tbId);
                                }}
                              >
                                <span>{label}</span>
                              </button>
                              {onRemoveTab && (
                                <button
                                  type="button"
                                  className="fased-tg-tab-x"
                                  data-testid={
                                    getTabCloseTestId
                                      ? getTabCloseTestId(pane, tb)
                                      : undefined
                                  }
                                  title={t("Close tab")}
                                  aria-label={`${t("Close")} ${label}`}
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    onRemoveTab(pane, tb);
                                  }}
                                >
                                  <X size={10} aria-hidden="true" />
                                </button>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    ) : (
                      <span
                        className="fased-tg-title"
                        data-testid={
                          getTitleTestId
                            ? getTitleTestId(pane, activeTab)
                            : undefined
                        }
                      >
                        {getTabLabel(pane, activeTab)}
                      </span>
                    )}
                    {renderHeaderLeftExtras?.(pane, activeTab)}
                  </div>

                  <div
                    className="fased-tg-head-drag"
                    aria-hidden="true"
                    title={t("Drag to reorder")}
                  >
                    <GripHorizontal size={12} />
                  </div>

                  <div className="fased-tg-head-right">
                    {controls && (
                      <div className="fased-tg-pane-controls">{controls}</div>
                    )}
                    <div
                      className={`fased-tg-ghost-acts ${isMax || menuOpen ? "is-visible" : ""}`}
                    >
                      {onOpenAddTab && (
                        <button
                          type="button"
                          className={`fased-tg-ico-btn ${menuOpen ? "is-active" : ""}`}
                          data-testid={
                            getAddTabTestId ? getAddTabTestId(pane) : undefined
                          }
                          aria-label={t("Add tab to pane")}
                          title={t("Add tab to pane")}
                          onClick={(e) => onOpenAddTab(e, pane)}
                        >
                          <Plus size={12} aria-hidden="true" />
                        </button>
                      )}
                      {renderHeaderRightExtras?.(pane, activeTab)}
                      <button
                        type="button"
                        className={`fased-tg-ico-btn ${isMax ? "is-active" : ""}`}
                        data-testid={
                          getMaximizeTestId
                            ? getMaximizeTestId(pane)
                            : undefined
                        }
                        aria-label={isMax ? t("Restore") : t("Maximize")}
                        title={isMax ? t("Restore") : t("Maximize")}
                        onClick={(e) => {
                          e.stopPropagation();
                          setMaximizedId(isMax ? "" : pane.instanceId);
                        }}
                      >
                        {isMax ? (
                          <Minimize2 size={11} aria-hidden="true" />
                        ) : (
                          <Maximize2 size={11} aria-hidden="true" />
                        )}
                      </button>
                      {showClose && onRemovePane && (
                        <button
                          type="button"
                          className="fased-tg-ico-btn"
                          data-testid={
                            getCloseTestId ? getCloseTestId(pane) : undefined
                          }
                          aria-label={t("Close")}
                          title={t("Close")}
                          onClick={(e) => {
                            e.stopPropagation();
                            setMaximizedId("");
                            onRemovePane(pane);
                          }}
                        >
                          <X size={11} aria-hidden="true" />
                        </button>
                      )}
                    </div>
                  </div>
                </header>

                <div
                  className={`fased-tg-body ${bodyExtraClass} ${isFlush ? "is-flush" : ""} ${isBodyScroll ? "is-scroll" : "is-self-scroll"}`}
                  data-testid={
                    getBodyTestId ? getBodyTestId(pane, activeTab) : undefined
                  }
                >
                  {renderBody(pane, activeTab)}
                </div>

                {!isMax && (
                  <>
                    <div
                      className="fased-tg-resize-e"
                      aria-hidden="true"
                      onPointerDown={(e) =>
                        beginInteraction(e, pane, "resize-e")
                      }
                    />
                    <div
                      className="fased-tg-resize-s"
                      aria-hidden="true"
                      onPointerDown={(e) =>
                        beginInteraction(e, pane, "resize-s")
                      }
                    />
                    <div
                      className="fased-tg-resize-se"
                      data-testid={
                        getResizeTestId ? getResizeTestId(pane) : undefined
                      }
                      aria-hidden="true"
                      onPointerDown={(e) =>
                        beginInteraction(e, pane, "resize-se")
                      }
                    />
                  </>
                )}
              </section>
            );
          })}
        </div>
      )}

      {renderOverlays?.()}
    </div>
  );
}
