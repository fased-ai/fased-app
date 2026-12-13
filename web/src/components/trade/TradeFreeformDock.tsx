import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import {
  ExternalLink,
  GripHorizontal,
  Maximize2,
  Minimize2,
  Plus,
  RotateCcw,
  X,
} from "../../icons";
import type {
  FreeformPaneId,
  TradeTerminalTemplateId,
} from "../../market-data";
import { buildPopoutHash } from "../../trade-workspaces";
import {
  getTradePaneCatalogEntry,
  TRADE_PANE_CATALOG,
} from "./trade-terminal-templates";
import {
  addTabToTradeGridPane,
  buildTradeGridFromTemplate,
  focusOrAddTradeGridPane,
  getTradePaneTabs,
  moveTradeGridPane,
  parseTradeFluidGridLayout,
  removeTradeGridPane,
  removeTradeGridPaneTab,
  resizeTradeGridPane,
  resolveActiveTradePaneTab,
  selectTradeGridPaneTab,
  serializeTradeFluidGridLayout,
  TRADE_GRID_COLS,
  TRADE_GRID_VIEWPORT_ROWS,
  TRADE_MAX_GRID_ROWS,
  TRADE_MIN_PANE_H,
  TRADE_MIN_PANE_W,
  type TradeGridPane,
} from "./trade-fluid-grid";
import "./TradeFreeformDock.css";

const SEAM_PX = 2;
/** Minimum row floor (~384px for 24 rows): keeps all panes and ticket buttons inside the desktop viewport with strict inner scroll. */
const MIN_ROW_PX = 16;

const SELF_SCROLL_PANES = new Set<FreeformPaneId>([
  "chart",
  "ticket",
  "positions",
  "orderbook",
  "tape",
  "orderflow",
  "options",
  "watchlist",
  "copilot",
  "news_wire",
  "calendar",
  "news_heatmap",
  "news_matrix",
  "news_pulse",
  "live_tv",
  "news_map",
  "predictions",
  "journal",
  "tasks",
]);

interface DragInteraction {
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
  previewPanes: TradeGridPane[];
  swapTargetId: string;
  ghostX: number;
  ghostY: number;
  ghostW: number;
  ghostH: number;
}

export interface TradeFreeformDockProps {
  workspaceId: string;
  templateId?: TradeTerminalTemplateId;
  mode?: "modular" | "compact";
  compactRightOpen?: boolean;
  compactProRail?: boolean;
  compactFlipped?: boolean;
  compactRightTitle?: string;
  compactRightNode?: ReactNode;
  externalExpandedChart?: boolean;
  onCollapseCompactRight?: () => void;
  t: (key: string) => string;
  titles: Record<FreeformPaneId, string>;
  savedLayout?: Record<string, unknown> | null;
  resetNonce: number;
  focusPaneReq?: { id: FreeformPaneId; nonce: number } | null;
  onSaveLayout: (layout: Record<string, unknown>) => void;
  onAddChartTile?: () => string | null;
  onRemoveChartTile?: (tileId: string) => void;
  onOpenAddPane?: () => void;
  onResetLayout?: () => void;
  renderChartTile?: (tileId: string) => ReactNode;
  panes: Record<FreeformPaneId, ReactNode>;
}

export function TradeFreeformDock({
  workspaceId,
  templateId = "scalper",
  mode = "modular",
  compactRightOpen = true,
  compactProRail = false,
  compactFlipped = false,
  compactRightTitle,
  compactRightNode,
  externalExpandedChart = false,
  onCollapseCompactRight,
  t,
  titles,
  savedLayout,
  resetNonce,
  focusPaneReq,
  onSaveLayout,
  onAddChartTile,
  onRemoveChartTile,
  onOpenAddPane,
  onResetLayout,
  renderChartTile,
  panes,
}: TradeFreeformDockProps) {
  const viewportRef = useRef<HTMLDivElement | null>(null);
  const [viewportSize, setViewportSize] = useState({ w: 1200, h: 720 });
  const [maximizedId, setMaximizedId] = useState("");
  const [drag, setDrag] = useState<DragInteraction | null>(null);
  const [addMenu, setAddMenu] = useState<{
    instanceId: string;
    top: number;
    left: number;
  } | null>(null);
  const [addGroupFilter, setAddGroupFilter] = useState<
    "all" | "trading" | "workflow" | "news"
  >("all");
  const addMenuRef = useRef<HTMLDivElement | null>(null);

  const buildDefaultPanes = useCallback(
    () =>
      buildTradeGridFromTemplate(
        mode === "compact" ? "compact" : templateId,
        mode === "compact"
          ? { compactRightOpen, compactProRail, compactFlipped }
          : undefined,
      ),
    [mode, templateId, compactRightOpen, compactProRail, compactFlipped],
  );

  const matchesCompactShape = useCallback(
    (panesList: TradeGridPane[]) => {
      if (mode !== "compact") return true;
      const hasPro = panesList.some((p) => p.instanceId === "tg-pro-rail");
      const hasTicket = panesList.some((p) => p.instanceId === "tg-ticket");
      return hasPro === compactProRail && hasTicket === compactRightOpen;
    },
    [mode, compactProRail, compactRightOpen],
  );

  const [gridPanes, setGridPanes] = useState<TradeGridPane[]>(() => {
    const parsed = parseTradeFluidGridLayout(savedLayout);
    if (parsed && matchesCompactShape(parsed)) return parsed;
    return buildDefaultPanes();
  });

  // Sync resetNonce & template switches cleanly
  const prevResetRef = useRef(resetNonce);
  const prevTemplateRef = useRef(templateId);
  const prevWsRef = useRef(workspaceId);
  const prevCompactKeyRef = useRef(
    `${mode}:${compactRightOpen}:${compactProRail}:${compactFlipped}`,
  );

  useEffect(() => {
    const compactKey = `${mode}:${compactRightOpen}:${compactProRail}:${compactFlipped}`;
    const resetChanged = resetNonce !== prevResetRef.current;
    const templateChanged = templateId !== prevTemplateRef.current;
    const wsChanged = workspaceId !== prevWsRef.current;
    const compactShapeChanged =
      mode === "compact" && compactKey !== prevCompactKeyRef.current;

    if (resetChanged || templateChanged || wsChanged || compactShapeChanged) {
      prevResetRef.current = resetNonce;
      prevTemplateRef.current = templateId;
      prevWsRef.current = workspaceId;
      prevCompactKeyRef.current = compactKey;
      setMaximizedId("");
      setAddMenu(null);
      if (resetChanged || compactShapeChanged) {
        const next = buildDefaultPanes();
        setGridPanes(next);
        if (mode === "modular") {
          onSaveLayout(
            serializeTradeFluidGridLayout(next) as unknown as Record<
              string,
              unknown
            >,
          );
        }
      } else {
        const parsed = parseTradeFluidGridLayout(savedLayout);
        setGridPanes(
          parsed && matchesCompactShape(parsed) ? parsed : buildDefaultPanes(),
        );
      }
    }
  }, [
    buildDefaultPanes,
    compactFlipped,
    compactProRail,
    compactRightOpen,
    matchesCompactShape,
    mode,
    onSaveLayout,
    resetNonce,
    savedLayout,
    templateId,
    workspaceId,
  ]);

  // Handle external focus/add pane requests from top bar `+` Add Pane button
  const lastFocusNonceRef = useRef(focusPaneReq?.nonce ?? 0);
  useEffect(() => {
    if (!focusPaneReq || focusPaneReq.nonce === lastFocusNonceRef.current) {
      return;
    }
    lastFocusNonceRef.current = focusPaneReq.nonce;
    setGridPanes((prev) => {
      const next = focusOrAddTradeGridPane(prev, focusPaneReq.id);
      onSaveLayout(
        serializeTradeFluidGridLayout(next) as unknown as Record<
          string,
          unknown
        >,
      );
      return next;
    });
  }, [focusPaneReq, onSaveLayout]);

  // Track viewport size for pixel-perfect 24x24 layout
  useEffect(() => {
    const el = viewportRef.current;
    if (!el) return;
    const measure = () => {
      const r = el.getBoundingClientRect();
      if (r.width > 120 && r.height > 120) {
        setViewportSize((prev) =>
          Math.abs(prev.w - r.width) < 1 && Math.abs(prev.h - r.height) < 1
            ? prev
            : { w: r.width, h: r.height },
        );
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  // Escape restores maximized pane & closes popovers
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        if (addMenu) setAddMenu(null);
        else if (maximizedId) setMaximizedId("");
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [addMenu, maximizedId]);

  // Click-outside closes Add-Tab menu
  useEffect(() => {
    if (!addMenu) return;
    const onDown = (e: MouseEvent) => {
      if (
        addMenuRef.current &&
        e.target instanceof Node &&
        addMenuRef.current.contains(e.target)
      ) {
        return;
      }
      setAddMenu(null);
    };
    window.addEventListener("mousedown", onDown);
    return () => window.removeEventListener("mousedown", onDown);
  }, [addMenu]);

  const commitPanes = useCallback(
    (next: TradeGridPane[]) => {
      setGridPanes(next);
      onSaveLayout(
        serializeTradeFluidGridLayout(next) as unknown as Record<
          string,
          unknown
        >,
      );
      window.requestAnimationFrame(() => {
        window.dispatchEvent(new Event("resize"));
      });
    },
    [onSaveLayout],
  );

  const visiblePanes = drag ? drag.previewPanes : gridPanes;
  const effectiveMaxId =
    maximizedId ||
    (externalExpandedChart
      ? (visiblePanes.find(
          (p) =>
            p.paneId === "chart" || p.tabs?.some((tb) => tb.paneId === "chart"),
        )?.instanceId ?? "")
      : "");
  const maxBottomRow = useMemo(
    () =>
      visiblePanes.reduce(
        (m, p) => Math.max(m, p.y + p.h),
        TRADE_GRID_VIEWPORT_ROWS,
      ),
    [visiblePanes],
  );
  const colW = viewportSize.w / TRADE_GRID_COLS;
  const rowH = Math.max(MIN_ROW_PX, viewportSize.h / TRADE_GRID_VIEWPORT_ROWS);
  const canvasHeightPx = Math.max(viewportSize.h, maxBottomRow * rowH);
  const isSingleScreen = canvasHeightPx <= viewportSize.h + 2;

  const findSwapTarget = useCallback(
    (
      clientX: number,
      clientY: number,
      dragId: string,
      basePanes: TradeGridPane[],
    ): string => {
      const el = viewportRef.current;
      if (!el) return "";
      const rect = el.getBoundingClientRect();
      const px = clientX - rect.left;
      const py = clientY - rect.top + el.scrollTop;
      for (const p of basePanes) {
        if (p.instanceId === dragId) continue;
        const left = p.x * colW;
        const top = p.y * rowH;
        const width = p.w * colW;
        const height = p.h * rowH;
        // Center 72% hit zone triggers clean 1:1 swap (never accidental tab merge)
        const padX = width * 0.14;
        const padY = height * 0.14;
        if (
          px >= left + padX &&
          px <= left + width - padX &&
          py >= top + padY &&
          py <= top + height - padY
        ) {
          return p.instanceId;
        }
      }
      return "";
    },
    [colW, rowH],
  );

  const beginInteraction = useCallback(
    (
      e: ReactPointerEvent<HTMLElement>,
      pane: TradeGridPane,
      interactionMode: DragInteraction["mode"],
    ) => {
      if (e.button !== 0 || maximizedId) return;
      if (
        interactionMode === "move" &&
        e.target instanceof Element &&
        e.target.closest("button, input, select, a")
      ) {
        return;
      }
      e.preventDefault();
      e.stopPropagation();
      const targetEl = e.currentTarget;
      try {
        targetEl.setPointerCapture(e.pointerId);
      } catch {
        /* ignore synthetic pointer events */
      }
      const initial: DragInteraction = {
        mode: interactionMode,
        id: pane.instanceId,
        startClientX: e.clientX,
        startClientY: e.clientY,
        dx: 0,
        dy: 0,
        origX: pane.x,
        origY: pane.y,
        origW: pane.w,
        origH: pane.h,
        previewPanes: gridPanes,
        swapTargetId: "",
        ghostX: pane.x,
        ghostY: pane.y,
        ghostW: pane.w,
        ghostH: pane.h,
      };
      setDrag(initial);

      const basePanes = gridPanes;
      let latest = initial;

      const onMove = (ev: PointerEvent) => {
        const dx = ev.clientX - initial.startClientX;
        const dy = ev.clientY - initial.startClientY;
        if (interactionMode === "move") {
          const swapTargetId = findSwapTarget(
            ev.clientX,
            ev.clientY,
            pane.instanceId,
            basePanes,
          );
          const rawX = Math.round(initial.origX + dx / Math.max(colW, 1));
          const rawY = Math.round(initial.origY + dy / Math.max(rowH, 1));
          const preview = moveTradeGridPane(
            basePanes,
            pane.instanceId,
            rawX,
            rawY,
            swapTargetId || undefined,
          );
          const placed = preview.find((p) => p.instanceId === pane.instanceId);
          latest = {
            ...initial,
            dx,
            dy,
            previewPanes: preview,
            swapTargetId,
            ghostX: placed?.x ?? initial.origX,
            ghostY: placed?.y ?? initial.origY,
            ghostW: placed?.w ?? initial.origW,
            ghostH: placed?.h ?? initial.origH,
          };
          setDrag(latest);
          return;
        }

        const deltaCols =
          interactionMode === "resize-e" || interactionMode === "resize-se"
            ? Math.round(dx / Math.max(colW, 1))
            : 0;
        const deltaRows =
          interactionMode === "resize-s" || interactionMode === "resize-se"
            ? Math.round(dy / Math.max(rowH, 1))
            : 0;
        const nextW = Math.max(
          TRADE_MIN_PANE_W,
          Math.min(TRADE_GRID_COLS - initial.origX, initial.origW + deltaCols),
        );
        const nextH = Math.max(
          TRADE_MIN_PANE_H,
          Math.min(TRADE_MAX_GRID_ROWS, initial.origH + deltaRows),
        );
        const preview = resizeTradeGridPane(
          basePanes,
          pane.instanceId,
          nextW,
          nextH,
        );
        const placed = preview.find((p) => p.instanceId === pane.instanceId);
        latest = {
          ...initial,
          dx,
          dy,
          previewPanes: preview,
          swapTargetId: "",
          ghostX: placed?.x ?? initial.origX,
          ghostY: placed?.y ?? initial.origY,
          ghostW: placed?.w ?? nextW,
          ghostH: placed?.h ?? nextH,
        };
        setDrag(latest);
      };

      const onUp = () => {
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", onUp);
        window.removeEventListener("pointercancel", onUp);
        setDrag(null);
        commitPanes(latest.previewPanes);
      };

      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", onUp);
      window.addEventListener("pointercancel", onUp);
    },
    [colW, commitPanes, findSwapTarget, gridPanes, maximizedId, rowH],
  );

  const resolveTabLabel = useCallback(
    (paneId: FreeformPaneId, chartTileId?: string, instanceId?: string) => {
      if (
        mode === "compact" &&
        instanceId === "tg-ticket" &&
        compactRightTitle
      ) {
        return compactRightTitle;
      }
      if (chartTileId) {
        const m = /(\d+)$/.exec(chartTileId);
        return `${t("Chart")} ${m ? m[1] : ""}`.trim();
      }
      return (
        titles[paneId] ||
        t(getTradePaneCatalogEntry(paneId)?.labelKey ?? paneId)
      );
    },
    [compactRightTitle, mode, t, titles],
  );

  const renderTabBody = useCallback(
    (pane: TradeGridPane) => {
      const active = resolveActiveTradePaneTab(pane);
      if (
        mode === "compact" &&
        pane.instanceId === "tg-ticket" &&
        (!pane.tabs || pane.tabs.length <= 1) &&
        compactRightNode
      ) {
        return compactRightNode;
      }
      if (active.paneId === "chart" && active.chartTileId && renderChartTile) {
        return renderChartTile(active.chartTileId);
      }
      return panes[active.paneId];
    },
    [compactRightNode, mode, panes, renderChartTile],
  );

  const openAddTabMenu = (
    e: React.MouseEvent<HTMLButtonElement>,
    instanceId: string,
  ) => {
    e.stopPropagation();
    const rect = e.currentTarget.getBoundingClientRect();
    const popW = 276;
    const left = Math.max(
      8,
      Math.min(window.innerWidth - popW - 8, rect.right - popW),
    );
    const top = Math.min(window.innerHeight - 280, rect.bottom + 4);
    setAddMenu((cur) =>
      cur?.instanceId === instanceId ? null : { instanceId, top, left },
    );
  };

  return (
    <div
      ref={viewportRef}
      className={`trd-fg-viewport ${isSingleScreen && !effectiveMaxId ? "is-single-screen" : ""}`}
      data-testid={
        mode === "modular" ? "trade-freeform-dock" : "trade-compact-grid"
      }
    >
      {visiblePanes.length === 0 ? (
        <div className="trd-ff-watermark">
          <span className="subtle">{t("No panes open in this terminal")}</span>
          <div className="trd-ff-watermark-acts">
            {onOpenAddPane && (
              <button
                type="button"
                className="trade-mini-btn is-selected"
                onClick={onOpenAddPane}
              >
                <Plus size={12} aria-hidden="true" />
                <span>{t("Add pane")}</span>
              </button>
            )}
            {onResetLayout && (
              <button
                type="button"
                className="trade-mini-btn"
                onClick={onResetLayout}
              >
                <RotateCcw size={12} aria-hidden="true" />
                <span>{t("Reset layout")}</span>
              </button>
            )}
          </div>
        </div>
      ) : (
        <div
          className="trd-fg-canvas"
          style={{ height: effectiveMaxId ? "100%" : `${canvasHeightPx}px` }}
        >
          {drag && (
            <div
              className="trd-fg-ghost"
              style={{
                left: `${drag.ghostX * colW + SEAM_PX / 2}px`,
                top: `${drag.ghostY * rowH + SEAM_PX / 2}px`,
                width: `${Math.max(40, drag.ghostW * colW - SEAM_PX)}px`,
                height: `${Math.max(40, drag.ghostH * rowH - SEAM_PX)}px`,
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
            const tabs = getTradePaneTabs(pane);
            const activeTab = resolveActiveTradePaneTab(pane);
            const isMultiTab = tabs.length > 1;
            const catalogMeta = getTradePaneCatalogEntry(activeTab.paneId);
            const isChart = activeTab.paneId === "chart";
            const isFlush = isChart || Boolean(catalogMeta?.flush);
            const isSelfScroll =
              SELF_SCROLL_PANES.has(activeTab.paneId) ||
              (mode === "compact" && pane.instanceId === "tg-ticket");
            const paneTestId = activeTab.chartTileId
              ? `trade-dock-pane-chart:${activeTab.chartTileId}`
              : `trade-dock-pane-${activeTab.paneId}`;

            const leftPx = isMoving
              ? drag.origX * colW + drag.dx + SEAM_PX / 2
              : pane.x * colW + SEAM_PX / 2;
            const topPx = isMoving
              ? drag.origY * rowH + drag.dy + SEAM_PX / 2
              : pane.y * rowH + SEAM_PX / 2;
            const widthPx = Math.max(60, pane.w * colW - SEAM_PX);
            const heightPx = Math.max(60, pane.h * rowH - SEAM_PX);

            return (
              <section
                key={pane.instanceId}
                className={`trd-fg-tile ${isMoving ? "is-dragging" : ""} ${isResizing ? "is-resizing" : ""} ${isSwapTarget ? "is-swap-target" : ""} ${isMax ? "is-maximized" : ""} ${addMenu?.instanceId === pane.instanceId ? "is-menu-open" : ""}`}
                data-pane-group={pane.instanceId}
                data-testid={
                  pane.instanceId === "tg-pro-rail"
                    ? "trade-pro-rail"
                    : `trade-grid-tile-${pane.instanceId}`
                }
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
                {/* Dedicated non-overlapping 24px header bar: left title/tabs, clear center drag zone, hover-only right actions */}
                <header
                  className="trd-fg-head"
                  data-testid={`trade-pane-head-${pane.instanceId}`}
                  onPointerDown={(e) => beginInteraction(e, pane, "move")}
                >
                  <div className="trd-fg-head-left">
                    {isMultiTab ? (
                      <div className="trd-fg-tabstrip" role="tablist">
                        {tabs.map((tb) => {
                          const isTabActive = tb.tabId === activeTab.tabId;
                          const label = resolveTabLabel(
                            tb.paneId,
                            tb.chartTileId,
                            pane.instanceId,
                          );
                          return (
                            <div
                              key={tb.tabId}
                              className={`trd-fg-tab-item ${isTabActive ? "is-active" : ""}`}
                            >
                              <button
                                type="button"
                                role="tab"
                                aria-selected={isTabActive}
                                data-testid={`trade-dock-tab-${tb.chartTileId ? `chart:${tb.chartTileId}` : tb.paneId}`}
                                className={`trd-fg-tab-btn ${isTabActive ? "is-active" : ""}`}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  commitPanes(
                                    selectTradeGridPaneTab(
                                      gridPanes,
                                      pane.instanceId,
                                      tb.tabId,
                                    ),
                                  );
                                }}
                              >
                                <span>{label}</span>
                              </button>
                              <button
                                type="button"
                                className="trd-fg-tab-x"
                                aria-label={`${t("Close")} ${label}`}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  if (tb.chartTileId) {
                                    onRemoveChartTile?.(tb.chartTileId);
                                  }
                                  commitPanes(
                                    removeTradeGridPaneTab(
                                      gridPanes,
                                      pane.instanceId,
                                      tb.tabId,
                                    ),
                                  );
                                }}
                              >
                                <X size={10} aria-hidden="true" />
                              </button>
                            </div>
                          );
                        })}
                      </div>
                    ) : (
                      <span
                        className="trd-fg-title"
                        data-testid={`trade-dock-tab-${activeTab.chartTileId ? `chart:${activeTab.chartTileId}` : activeTab.paneId}`}
                      >
                        {resolveTabLabel(
                          activeTab.paneId,
                          activeTab.chartTileId,
                          pane.instanceId,
                        )}
                      </span>
                    )}
                  </div>

                  {/* Center drag grip — strictly separated from buttons and tabs */}
                  <div
                    className="trd-fg-head-drag"
                    aria-hidden="true"
                    title={t("Drag to reorder")}
                  >
                    <GripHorizontal size={12} />
                  </div>

                  {/* Right pane controls — revealed cleanly on hover without overlapping content */}
                  <div
                    className={`trd-fg-head-actions ${isMax || addMenu?.instanceId === pane.instanceId ? "is-visible" : ""}`}
                  >
                    <button
                      type="button"
                      className="trd-ff-ico-btn"
                      data-testid="trade-freeform-add-tab"
                      aria-label={t("Add tab to pane")}
                      title={t("Add tab to pane")}
                      onClick={(e) => openAddTabMenu(e, pane.instanceId)}
                    >
                      <Plus size={12} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      className="trd-ff-ico-btn"
                      aria-label={t("Pop out")}
                      title={t("Pop out")}
                      onClick={(e) => {
                        e.stopPropagation();
                        const hash = buildPopoutHash(
                          workspaceId,
                          activeTab.paneId,
                          activeTab.chartTileId,
                        );
                        window.open(
                          `${window.location.origin}${window.location.pathname}${hash}`,
                          "_blank",
                          "noopener,noreferrer",
                        );
                      }}
                    >
                      <ExternalLink size={11} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      className={`trd-ff-ico-btn ${isMax ? "is-active" : ""}`}
                      aria-label={isMax ? t("Restore") : t("Maximize")}
                      title={isMax ? t("Restore") : t("Maximize")}
                      onClick={(e) => {
                        e.stopPropagation();
                        setMaximizedId((cur) =>
                          cur === pane.instanceId ? "" : pane.instanceId,
                        );
                      }}
                    >
                      {isMax ? (
                        <Minimize2 size={11} aria-hidden="true" />
                      ) : (
                        <Maximize2 size={11} aria-hidden="true" />
                      )}
                    </button>
                    {(gridPanes.length > 1 ||
                      (mode === "compact" &&
                        pane.instanceId === "tg-ticket")) && (
                      <button
                        type="button"
                        className="trd-ff-ico-btn"
                        aria-label={t("Close")}
                        title={t("Close")}
                        onClick={(e) => {
                          e.stopPropagation();
                          if (
                            mode === "compact" &&
                            pane.instanceId === "tg-ticket" &&
                            onCollapseCompactRight
                          ) {
                            onCollapseCompactRight();
                            return;
                          }
                          for (const tb of tabs) {
                            if (tb.chartTileId) {
                              onRemoveChartTile?.(tb.chartTileId);
                            }
                          }
                          setMaximizedId("");
                          commitPanes(
                            removeTradeGridPane(gridPanes, pane.instanceId),
                          );
                        }}
                      >
                        <X size={11} aria-hidden="true" />
                      </button>
                    )}
                  </div>
                </header>

                {/* Strictly bounded inner body — never stretches sibling panes */}
                <div
                  className={`trd-ff-pane-body ${isChart ? "is-chart" : ""} ${isFlush ? "is-flush" : ""} ${isSelfScroll ? "is-self-scroll" : "is-scroll"}`}
                  data-testid={paneTestId}
                >
                  {renderTabBody(pane)}
                </div>

                {/* Multi-edge resize handles (Right, Bottom, Bottom-Right corner) */}
                {!isMax && (
                  <>
                    <div
                      className="trd-fg-resize-e"
                      aria-hidden="true"
                      onPointerDown={(e) =>
                        beginInteraction(e, pane, "resize-e")
                      }
                    />
                    <div
                      className="trd-fg-resize-s"
                      aria-hidden="true"
                      onPointerDown={(e) =>
                        beginInteraction(e, pane, "resize-s")
                      }
                    />
                    <div
                      className="trd-fg-resize-se"
                      aria-label={t("Resize pane")}
                      title={t("Drag corner to resize")}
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

      {addMenu &&
        createPortal(
          <div
            ref={addMenuRef}
            className="trd-ff-add-tab-popover"
            data-testid="trade-freeform-add-tab-menu"
            style={{ top: `${addMenu.top}px`, left: `${addMenu.left}px` }}
            onClick={(e) => e.stopPropagation()}
          >
            {onAddChartTile && (
              <button
                type="button"
                className="trade-mini-btn trd-ff-add-chart-item"
                data-testid="trade-freeform-add-chart"
                onClick={() => {
                  const tid = onAddChartTile();
                  if (tid) {
                    commitPanes(
                      addTabToTradeGridPane(
                        gridPanes,
                        addMenu.instanceId,
                        "chart",
                        tid,
                      ),
                    );
                  }
                  setAddMenu(null);
                }}
              >
                <Plus size={12} aria-hidden="true" />
                <span>{t("Add Chart")}</span>
              </button>
            )}
            <div className="trd-pane-cat-row" role="tablist">
              {(
                [
                  { id: "all", label: "All" },
                  { id: "trading", label: "Trading" },
                  { id: "workflow", label: "Workflow" },
                  { id: "news", label: "News" },
                ] as const
              ).map((grp) => (
                <button
                  key={grp.id}
                  type="button"
                  role="tab"
                  aria-selected={addGroupFilter === grp.id}
                  className={`trade-mini-btn trd-pane-cat-btn ${addGroupFilter === grp.id ? "is-selected" : ""}`}
                  onClick={() => setAddGroupFilter(grp.id)}
                >
                  {t(grp.label)}
                </button>
              ))}
            </div>
            <div className="trd-pane-list">
              {TRADE_PANE_CATALOG.filter(
                (entry) =>
                  addGroupFilter === "all" || entry.group === addGroupFilter,
              ).map((entry) => (
                <button
                  key={entry.id}
                  type="button"
                  className="trd-pane-item"
                  data-testid={`trade-group-add-pane-${entry.id}`}
                  onClick={() => {
                    commitPanes(
                      addTabToTradeGridPane(
                        gridPanes,
                        addMenu.instanceId,
                        entry.id,
                      ),
                    );
                    setAddMenu(null);
                  }}
                >
                  <strong>{titles[entry.id] || t(entry.labelKey)}</strong>
                  <span className="subtle">{t(entry.descriptionKey)}</span>
                </button>
              ))}
            </div>
          </div>,
          document.body,
        )}
    </div>
  );
}

export default TradeFreeformDock;
