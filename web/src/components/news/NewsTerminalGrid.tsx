import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { Maximize2, Minimize2, Pin, Plus, Settings2, X } from "../../icons";
import { NEWS_REGIONS } from "../../news";
import {
  getPaneCatalogEntry,
  getPaneTabs,
  GRID_COLS,
  GRID_VIEWPORT_ROWS,
  MIN_PANE_H,
  MIN_PANE_W,
  movePaneOnGrid,
  NEWS_PANE_CATALOG,
  NEWS_TOPIC_OPTIONS,
  resizePaneOnGrid,
  resolveActivePaneTab,
  topicLabelKey,
  type NewsDeskWorkspace,
  type NewsPaneInstance,
  type NewsPaneKind,
} from "./news-desk-templates";
import { PaneKindIcon } from "./NewsVisualAtoms";
import "./NewsTerminalGrid.css";

export type PaneDotTone = "bull" | "bear" | "accent" | "warn" | "muted";

const FLUSH_PANE_KINDS = new Set<NewsPaneKind>([
  "heatmap",
  "map",
  "scatter",
  "wire",
]);

const SELF_SCROLL_PANE_KINDS = new Set<NewsPaneKind>([
  "pulse",
  "livetv",
  "breadth",
  "defi",
  "seasonality",
  "study",
  "story",
]);

const SEAM_PX = 2;
/** Comfortable minimum grid row height (~744px for 24 rows) so smaller laptops scroll cleanly instead of crushing bottom panes. */
const MIN_ROW_PX = 31;

const TAB_ADD_GROUPS: ReadonlyArray<{
  id: "visuals" | "streams" | "markets" | "automation";
  label: string;
}> = [
  { id: "visuals", label: "Visuals" },
  { id: "streams", label: "News" },
  { id: "markets", label: "Markets" },
  { id: "automation", label: "Tasks" },
];

export interface NewsTerminalGridProps {
  t: (key: string) => string;
  desk: NewsDeskWorkspace;
  watchlistSections: string[];
  renderPaneBody: (pane: NewsPaneInstance) => ReactNode;
  renderPaneControls?: (pane: NewsPaneInstance) => ReactNode;
  getPaneDotTone?: (pane: NewsPaneInstance) => PaneDotTone;
  onUpdatePanes: (panes: NewsPaneInstance[]) => void;
  onUpdatePane: (instanceId: string, patch: Partial<NewsPaneInstance>) => void;
  onRemovePane: (instanceId: string) => void;
  onAddPaneTab?: (instanceId: string, kind: NewsPaneKind) => void;
  onSelectPaneTab?: (instanceId: string, tabId: string) => void;
  onRemovePaneTab?: (instanceId: string, tabId: string) => void;
}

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
  previewPanes: NewsPaneInstance[];
  swapTargetId: string;
  ghostX: number;
  ghostY: number;
  ghostW: number;
  ghostH: number;
}

export function NewsTerminalGrid({
  t,
  desk,
  watchlistSections,
  renderPaneBody,
  renderPaneControls,
  getPaneDotTone,
  onUpdatePanes,
  onUpdatePane,
  onRemovePane,
  onAddPaneTab,
  onSelectPaneTab,
  onRemovePaneTab,
}: NewsTerminalGridProps) {
  const viewportRef = useRef<HTMLDivElement | null>(null);
  const [viewportSize, setViewportSize] = useState({ w: 1280, h: 720 });
  const [maximizedId, setMaximizedId] = useState("");
  const [scopeState, setScopeState] = useState<{
    id: string;
    top: number;
    left: number;
  } | null>(null);
  const [addTabState, setAddTabState] = useState<{
    id: string;
    top: number;
    left: number;
  } | null>(null);
  const [interaction, setInteraction] = useState<DragInteraction | null>(null);
  const scopePopRef = useRef<HTMLDivElement | null>(null);
  const addTabPopRef = useRef<HTMLDivElement | null>(null);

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

  // Clear maximized or popover if desk changes or pane is removed.
  useEffect(() => {
    if (maximizedId && !desk.panes.some((p) => p.instanceId === maximizedId)) {
      setMaximizedId("");
    }
    if (scopeState && !desk.panes.some((p) => p.instanceId === scopeState.id)) {
      setScopeState(null);
    }
    if (
      addTabState &&
      !desk.panes.some((p) => p.instanceId === addTabState.id)
    ) {
      setAddTabState(null);
    }
  }, [desk.panes, maximizedId, scopeState, addTabState]);

  useEffect(() => {
    if (!maximizedId && !scopeState && !addTabState) return;
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") {
        if (addTabState) setAddTabState(null);
        else if (scopeState) setScopeState(null);
        else if (maximizedId) setMaximizedId("");
      }
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [maximizedId, scopeState, addTabState]);

  useEffect(() => {
    if (!scopeState && !addTabState) return;
    function onDocDown(e: MouseEvent) {
      const target = e.target as HTMLElement | null;
      if (scopeState) {
        if (
          !scopePopRef.current?.contains(target) &&
          !target?.closest('[data-testid^="grid-settings-btn-"]')
        ) {
          setScopeState(null);
        }
      }
      if (addTabState) {
        if (
          !addTabPopRef.current?.contains(target) &&
          !target?.closest('[data-testid^="grid-add-tab-btn-"]')
        ) {
          setAddTabState(null);
        }
      }
    }
    window.addEventListener("mousedown", onDocDown);
    return () => window.removeEventListener("mousedown", onDocDown);
  }, [scopeState, addTabState]);

  const activePanes = interaction ? interaction.previewPanes : desk.panes;
  const totalRows = useMemo(
    () =>
      Math.max(
        GRID_VIEWPORT_ROWS,
        activePanes.reduce((m, p) => Math.max(m, p.y + p.h), 0),
      ),
    [activePanes],
  );
  const colUnitPx = Math.max(20, viewportSize.w / GRID_COLS);
  const rowUnitPx = Math.max(MIN_ROW_PX, viewportSize.h / GRID_VIEWPORT_ROWS);
  const canvasHeightPx = Math.max(
    viewportSize.h,
    Math.round(totalRows * rowUnitPx),
  );
  const isSingleScreen = canvasHeightPx <= viewportSize.h + 1 && !interaction;

  function startInteraction(
    e: ReactPointerEvent<HTMLElement>,
    pane: NewsPaneInstance,
    mode: DragInteraction["mode"],
  ) {
    if (e.button !== 0 || maximizedId) return;
    if (typeof window !== "undefined" && window.innerWidth < 920) return;
    if (
      mode === "move" &&
      (e.target as HTMLElement | null)?.closest(
        "button, a, select, input, [role='group']",
      )
    ) {
      return;
    }

    e.preventDefault();
    e.stopPropagation();
    setScopeState(null);

    const hostRect = viewportRef.current?.getBoundingClientRect();
    const scrollTop0 = viewportRef.current?.scrollTop ?? 0;
    const colPx = Math.max(20, (hostRect?.width ?? viewportSize.w) / GRID_COLS);
    const rowPx = Math.max(
      MIN_ROW_PX,
      (hostRect?.height ?? viewportSize.h) / GRID_VIEWPORT_ROWS,
    );

    const startX = e.clientX;
    const startY = e.clientY;
    const basePanes = desk.panes;
    let latestPreview = basePanes;
    let moved = false;

    setInteraction({
      mode,
      id: pane.instanceId,
      startClientX: startX,
      startClientY: startY,
      dx: 0,
      dy: 0,
      origX: pane.x,
      origY: pane.y,
      origW: pane.w,
      origH: pane.h,
      previewPanes: basePanes,
      swapTargetId: "",
      ghostX: pane.x,
      ghostY: pane.y,
      ghostW: pane.w,
      ghostH: pane.h,
    });

    function onMove(ev: PointerEvent) {
      const dx = ev.clientX - startX;
      const dy =
        ev.clientY -
        startY +
        ((viewportRef.current?.scrollTop ?? scrollTop0) - scrollTop0);
      if (!moved && Math.hypot(dx, dy) < 3) return;
      moved = true;

      if (mode === "move") {
        // Check if cursor is directly inside another tile's center zone for instant effortless swap!
        let swapId = "";
        if (hostRect) {
          const ptrCol = (ev.clientX - hostRect.left) / colPx;
          const ptrRow =
            (ev.clientY -
              hostRect.top +
              (viewportRef.current?.scrollTop ?? 0)) /
            rowPx;
          for (const cand of basePanes) {
            if (cand.instanceId === pane.instanceId) continue;
            const padX = Math.min(1.2, cand.w * 0.18);
            const padY = Math.min(1.2, cand.h * 0.18);
            if (
              ptrCol >= cand.x + padX &&
              ptrCol <= cand.x + cand.w - padX &&
              ptrRow >= cand.y + padY &&
              ptrRow <= cand.y + cand.h - padY
            ) {
              swapId = cand.instanceId;
              break;
            }
          }
        }

        const nextX = Math.max(
          0,
          Math.min(GRID_COLS - pane.w, Math.round(pane.x + dx / colPx)),
        );
        const nextY = Math.max(0, Math.round(pane.y + dy / rowPx));
        latestPreview = movePaneOnGrid(
          basePanes,
          pane.instanceId,
          nextX,
          nextY,
          swapId || undefined,
        );
        const ghostPane =
          latestPreview.find((p) => p.instanceId === pane.instanceId) ?? pane;
        setInteraction({
          mode,
          id: pane.instanceId,
          startClientX: startX,
          startClientY: startY,
          dx,
          dy,
          origX: pane.x,
          origY: pane.y,
          origW: pane.w,
          origH: pane.h,
          previewPanes: latestPreview,
          swapTargetId: swapId,
          ghostX: ghostPane.x,
          ghostY: ghostPane.y,
          ghostW: ghostPane.w,
          ghostH: ghostPane.h,
        });
      } else {
        const nextW =
          mode === "resize-s"
            ? pane.w
            : Math.max(
                MIN_PANE_W,
                Math.min(GRID_COLS - pane.x, Math.round(pane.w + dx / colPx)),
              );
        const nextH =
          mode === "resize-e"
            ? pane.h
            : Math.max(
                MIN_PANE_H,
                Math.min(48, Math.round(pane.h + dy / rowPx)),
              );
        latestPreview = resizePaneOnGrid(
          basePanes,
          pane.instanceId,
          nextW,
          nextH,
        );
        const ghostPane =
          latestPreview.find((p) => p.instanceId === pane.instanceId) ?? pane;
        setInteraction({
          mode,
          id: pane.instanceId,
          startClientX: startX,
          startClientY: startY,
          dx,
          dy,
          origX: pane.x,
          origY: pane.y,
          origW: pane.w,
          origH: pane.h,
          previewPanes: latestPreview,
          swapTargetId: "",
          ghostX: ghostPane.x,
          ghostY: ghostPane.y,
          ghostW: ghostPane.w,
          ghostH: ghostPane.h,
        });
      }
    }

    function onUp() {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("pointercancel", onUp);
      setInteraction(null);
      if (moved) {
        onUpdatePanes(latestPreview);
      }
    }

    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onUp);
  }

  function openScopePopover(
    e: React.MouseEvent<HTMLButtonElement>,
    paneId: string,
  ) {
    e.stopPropagation();
    setAddTabState(null);
    if (scopeState?.id === paneId) {
      setScopeState(null);
      return;
    }
    const rect = e.currentTarget.getBoundingClientRect();
    const popW = 248;
    const left = Math.max(
      8,
      Math.min(window.innerWidth - popW - 8, rect.right - popW),
    );
    const top = Math.max(
      8,
      Math.min(window.innerHeight - 250, rect.bottom + 4),
    );
    setScopeState({ id: paneId, top, left });
  }

  function openAddTabPopover(
    e: React.MouseEvent<HTMLButtonElement>,
    paneId: string,
  ) {
    e.stopPropagation();
    setScopeState(null);
    if (addTabState?.id === paneId) {
      setAddTabState(null);
      return;
    }
    const rect = e.currentTarget.getBoundingClientRect();
    const popW = 292;
    const left = Math.max(8, Math.min(window.innerWidth - popW - 8, rect.left));
    const top = Math.max(
      8,
      Math.min(window.innerHeight - 310, rect.bottom + 4),
    );
    setAddTabState({ id: paneId, top, left });
  }

  const rawScopePane = scopeState
    ? desk.panes.find((p) => p.instanceId === scopeState.id)
    : undefined;
  const scopePane = rawScopePane
    ? resolveActivePaneTab(rawScopePane)
    : undefined;
  const scopeMeta = scopePane ? getPaneCatalogEntry(scopePane.kind) : null;
  const addTabPane = addTabState
    ? desk.panes.find((p) => p.instanceId === addTabState.id)
    : undefined;
  const hasDedicatedMap = desk.panes.some(
    (p) => resolveActivePaneTab(p).kind === "map",
  );

  return (
    <div
      ref={viewportRef}
      className={`nws-tgrid-viewport ${isSingleScreen ? "is-single-screen" : ""}`}
      data-testid="news-terminal-grid"
    >
      <div
        className="nws-tgrid-canvas"
        style={{ height: `${canvasHeightPx}px` }}
      >
        {interaction && (
          <div
            className="nws-grid-ghost"
            style={{
              left: `${(interaction.ghostX / GRID_COLS) * 100}%`,
              top: `${Math.round(interaction.ghostY * rowUnitPx)}px`,
              width: `calc(${(interaction.ghostW / GRID_COLS) * 100}% - ${SEAM_PX}px)`,
              height: `${Math.max(40, Math.round(interaction.ghostH * rowUnitPx) - SEAM_PX)}px`,
            }}
            aria-hidden="true"
          />
        )}

        {activePanes.map((pane) => {
          const isMaximized = maximizedId === pane.instanceId;
          if (maximizedId && !isMaximized) return null;

          const activeView = resolveActivePaneTab(pane);
          const tabs = getPaneTabs(pane);
          const hasMultipleTabs = tabs.length > 1;
          const activeTabId = pane.activeTabId ?? tabs[0]?.tabId ?? "";

          const swappedToMap =
            !hasDedicatedMap &&
            activeView.kind === "heatmap" &&
            activeView.scopeMode === "desk" &&
            (desk.topic === "geo" || desk.topic === "commodities");
          const displayKind: NewsPaneKind = swappedToMap
            ? "map"
            : activeView.kind;
          const meta = getPaneCatalogEntry(activeView.kind);
          const displayMeta = swappedToMap ? getPaneCatalogEntry("map") : meta;
          const title = activeView.title || t(displayMeta.shortLabel);
          const fullTitle = activeView.title || t(displayMeta.label);
          const isPinned = activeView.scopeMode === "pinned";

          const pinParts: string[] = [];
          if (isPinned) {
            if (
              meta.supportsWatchlistPin &&
              activeView.pinnedWatchlistSection
            ) {
              pinParts.push(t(activeView.pinnedWatchlistSection));
            } else if (activeView.pinnedTopic) {
              pinParts.push(t(topicLabelKey(activeView.pinnedTopic)));
            }
            if (activeView.pinnedRegion) {
              pinParts.push(activeView.pinnedRegion.toUpperCase());
            }
            if (activeView.pinnedLane === "fast") {
              pinParts.push(t("Fast"));
            }
          }
          const pinLabel = pinParts.join(" · ");
          const dotTone: PaneDotTone =
            getPaneDotTone?.(activeView) ?? (isPinned ? "accent" : "muted");

          const isDraggingThis =
            interaction?.mode === "move" && interaction.id === pane.instanceId;
          const isResizingThis =
            interaction != null &&
            interaction.mode !== "move" &&
            interaction.id === pane.instanceId;
          const isSwapTarget = interaction?.swapTargetId === pane.instanceId;

          const baseLeftPx = isDraggingThis
            ? interaction.origX * colUnitPx
            : (pane.x / GRID_COLS) * viewportSize.w;
          const baseTopPx = isDraggingThis
            ? Math.round(interaction.origY * rowUnitPx)
            : Math.round(pane.y * rowUnitPx);
          const tileWidthStyle = isDraggingThis
            ? `${Math.max(80, Math.round(interaction.origW * colUnitPx) - SEAM_PX)}px`
            : `calc(${(pane.w / GRID_COLS) * 100}% - ${SEAM_PX}px)`;
          const tileHeightPx = isDraggingThis
            ? Math.max(48, Math.round(interaction.origH * rowUnitPx) - SEAM_PX)
            : Math.max(48, Math.round(pane.h * rowUnitPx) - SEAM_PX);

          const canConfigureScope =
            meta.supportsTopicPin ||
            meta.supportsRegionPin ||
            meta.supportsLanePin ||
            meta.supportsWatchlistPin;
          const controls = renderPaneControls
            ? renderPaneControls(activeView)
            : null;
          const isFlush = FLUSH_PANE_KINDS.has(displayKind);
          const isSelfScroll = SELF_SCROLL_PANE_KINDS.has(displayKind);
          const isScopeOpen = scopeState?.id === pane.instanceId;
          const isAddTabOpen = addTabState?.id === pane.instanceId;
          const canClose = desk.panes.length > 1;

          return (
            <section
              key={pane.instanceId}
              className={`nws-grid-tile ${isDraggingThis ? "is-dragging" : ""} ${isResizingThis ? "is-resizing" : ""} ${isSwapTarget ? "is-swap-target" : ""} ${isMaximized ? "is-maximized" : ""}`}
              data-testid={`grid-tile-${pane.instanceId}`}
              data-pane-kind={displayKind}
              data-grid-w={pane.w}
              data-grid-h={pane.h}
              style={
                isMaximized
                  ? undefined
                  : {
                      left: isDraggingThis
                        ? `${Math.round(baseLeftPx)}px`
                        : `${(pane.x / GRID_COLS) * 100}%`,
                      top: `${baseTopPx}px`,
                      width: tileWidthStyle,
                      height: `${tileHeightPx}px`,
                      transform: isDraggingThis
                        ? `translate3d(${Math.round(interaction.dx)}px, ${Math.round(interaction.dy)}px, 0)`
                        : undefined,
                    }
              }
            >
              <header
                className="nws-grid-head"
                data-testid={`grid-head-${pane.instanceId}`}
                title={`${fullTitle} · ${t("Drag to reorder")}`}
                onPointerDown={(e) => startInteraction(e, pane, "move")}
              >
                <div className="nws-grid-head-left">
                  {hasMultipleTabs ? (
                    <div
                      className="nws-grid-tabstrip"
                      role="tablist"
                      aria-label={t("Pane tabs")}
                    >
                      {tabs.map((tb) => {
                        const isTabActive = tb.tabId === activeTabId;
                        const tbMeta = getPaneCatalogEntry(tb.kind);
                        const tbLabel = tb.title || t(tbMeta.shortLabel);
                        return (
                          <div
                            key={tb.tabId}
                            className={`nws-grid-tab ${isTabActive ? "is-active" : ""}`}
                          >
                            <button
                              type="button"
                              role="tab"
                              aria-selected={isTabActive}
                              className="nws-grid-tab-btn"
                              data-testid={`grid-tab-${pane.instanceId}-${tb.tabId}`}
                              title={tb.title || t(tbMeta.label)}
                              onClick={(e) => {
                                e.stopPropagation();
                                onSelectPaneTab?.(pane.instanceId, tb.tabId);
                              }}
                            >
                              {isTabActive && (
                                <span
                                  className={`nws-grid-dot is-${dotTone}`}
                                  aria-hidden="true"
                                />
                              )}
                              <span>{tbLabel}</span>
                            </button>
                            <button
                              type="button"
                              className="nws-grid-tab-x"
                              data-testid={`grid-tab-close-${pane.instanceId}-${tb.tabId}`}
                              title={t("Close tab")}
                              aria-label={`${t("Close")} ${tbLabel}`}
                              onClick={(e) => {
                                e.stopPropagation();
                                onRemovePaneTab?.(pane.instanceId, tb.tabId);
                              }}
                            >
                              <X size={9} aria-hidden="true" />
                            </button>
                          </div>
                        );
                      })}
                    </div>
                  ) : (
                    <>
                      <span
                        className={`nws-grid-dot is-${dotTone}`}
                        aria-hidden="true"
                      />
                      <span className="nws-grid-title">{title}</span>
                    </>
                  )}
                  {isPinned && (
                    <span
                      className="nws-grid-pin-chip"
                      data-testid={`grid-scope-chip-${pane.instanceId}`}
                    >
                      <Pin size={8} aria-hidden="true" />
                      {pinLabel || t("Pinned")}
                    </span>
                  )}
                  {onAddPaneTab && (
                    <button
                      type="button"
                      className={`nws-grid-add-tab-btn ${isAddTabOpen ? "is-active" : ""}`}
                      data-testid={`grid-add-tab-btn-${pane.instanceId}`}
                      title={t("Add tab to pane")}
                      aria-label={t("Add tab to pane")}
                      aria-expanded={isAddTabOpen}
                      onClick={(e) => openAddTabPopover(e, pane.instanceId)}
                    >
                      <Plus size={11} aria-hidden="true" />
                    </button>
                  )}
                </div>

                <div className="nws-grid-head-right">
                  {controls && (
                    <div className="nws-grid-pane-controls">{controls}</div>
                  )}
                  <div
                    className={`nws-grid-ghost-acts ${isScopeOpen || isMaximized ? "is-visible" : ""}`}
                  >
                    {canConfigureScope && (
                      <button
                        type="button"
                        className={`nws-grid-ico-btn ${isScopeOpen || isPinned ? "is-active" : ""}`}
                        data-testid={`grid-settings-btn-${pane.instanceId}`}
                        title={t("Pane settings")}
                        aria-label={t("Pane settings")}
                        aria-expanded={isScopeOpen}
                        onClick={(e) => openScopePopover(e, pane.instanceId)}
                      >
                        <Settings2 size={11} aria-hidden="true" />
                      </button>
                    )}
                    <button
                      type="button"
                      className={`nws-grid-ico-btn ${isMaximized ? "is-active" : ""}`}
                      data-testid={`grid-maximize-btn-${pane.instanceId}`}
                      title={isMaximized ? t("Restore") : t("Maximize")}
                      aria-label={isMaximized ? t("Restore") : t("Maximize")}
                      onClick={(e) => {
                        e.stopPropagation();
                        setMaximizedId((prev) =>
                          prev === pane.instanceId ? "" : pane.instanceId,
                        );
                      }}
                    >
                      {isMaximized ? (
                        <Minimize2 size={11} aria-hidden="true" />
                      ) : (
                        <Maximize2 size={11} aria-hidden="true" />
                      )}
                    </button>
                    {canClose && (
                      <button
                        type="button"
                        className="nws-grid-ico-btn"
                        data-testid={`grid-close-${pane.instanceId}`}
                        title={t("Close")}
                        aria-label={t("Close")}
                        onClick={(e) => {
                          e.stopPropagation();
                          onRemovePane(pane.instanceId);
                        }}
                      >
                        <X size={11} aria-hidden="true" />
                      </button>
                    )}
                  </div>
                </div>
              </header>

              <div
                className={`nws-grid-tile-body ${isFlush ? "is-flush" : ""} ${isSelfScroll ? "is-self-scroll" : ""}`}
                data-testid={`grid-body-${pane.instanceId}`}
              >
                {renderPaneBody(activeView)}
              </div>

              {!isMaximized && (
                <>
                  <div
                    className="nws-resize-edge-e"
                    aria-hidden="true"
                    onPointerDown={(e) => startInteraction(e, pane, "resize-e")}
                  />
                  <div
                    className="nws-resize-edge-s"
                    aria-hidden="true"
                    onPointerDown={(e) => startInteraction(e, pane, "resize-s")}
                  />
                  <div
                    className="nws-resize-corner-se"
                    data-testid={`grid-resize-${pane.instanceId}`}
                    aria-hidden="true"
                    onPointerDown={(e) =>
                      startInteraction(e, pane, "resize-se")
                    }
                  />
                </>
              )}
            </section>
          );
        })}
      </div>

      {scopeState &&
        scopePane &&
        scopeMeta &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            ref={scopePopRef}
            className="nws-grid-scope-pop"
            data-testid={`grid-settings-pop-${scopePane.instanceId}`}
            style={{ top: scopeState.top, left: scopeState.left }}
          >
            <div className="nws-grid-scope-head">
              <strong>{scopePane.title || t(scopeMeta.label)}</strong>
              <button
                type="button"
                className="nws-grid-ico-btn"
                aria-label={t("Close")}
                onClick={() => setScopeState(null)}
              >
                <X size={11} aria-hidden="true" />
              </button>
            </div>

            <div className="nws-bento-pop-sec">
              <span className="nws-bento-pop-lbl">{t("Scope")}</span>
              <div className="nws-reader-view-seg" role="group">
                <button
                  type="button"
                  data-testid="grid-scope-desk"
                  aria-pressed={scopePane.scopeMode !== "pinned"}
                  className={
                    scopePane.scopeMode !== "pinned" ? "is-active" : ""
                  }
                  onClick={() =>
                    onUpdatePane(scopePane.instanceId, { scopeMode: "desk" })
                  }
                >
                  {t("Follow Desk")}
                </button>
                <button
                  type="button"
                  data-testid="grid-scope-pinned"
                  aria-pressed={scopePane.scopeMode === "pinned"}
                  className={
                    scopePane.scopeMode === "pinned" ? "is-active" : ""
                  }
                  onClick={() =>
                    onUpdatePane(scopePane.instanceId, {
                      scopeMode: "pinned",
                      pinnedTopic: scopePane.pinnedTopic ?? desk.topic,
                    })
                  }
                >
                  {t("Pin Filter")}
                </button>
              </div>
            </div>

            {scopePane.scopeMode === "pinned" && scopeMeta.supportsTopicPin && (
              <div className="nws-bento-pop-sec">
                <span className="nws-bento-pop-lbl">{t("Topic")}</span>
                <div className="nws-bento-pop-pills">
                  {NEWS_TOPIC_OPTIONS.map((opt) => (
                    <button
                      key={opt.id}
                      type="button"
                      data-testid={`grid-pin-topic-${opt.id}`}
                      className={`nws-cat-pill ${(scopePane.pinnedTopic ?? desk.topic) === opt.id ? "is-active" : ""}`}
                      onClick={() =>
                        onUpdatePane(scopePane.instanceId, {
                          scopeMode: "pinned",
                          pinnedTopic: opt.id,
                        })
                      }
                    >
                      {t(opt.label)}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {scopePane.scopeMode === "pinned" &&
              scopeMeta.supportsRegionPin && (
                <div className="nws-bento-pop-sec">
                  <span className="nws-bento-pop-lbl">{t("Region")}</span>
                  <div className="nws-bento-pop-pills">
                    <button
                      type="button"
                      className={`nws-cat-pill ${!scopePane.pinnedRegion ? "is-active" : ""}`}
                      onClick={() =>
                        onUpdatePane(scopePane.instanceId, {
                          pinnedRegion: "",
                        })
                      }
                    >
                      {t("All")}
                    </button>
                    {NEWS_REGIONS.map((reg) => (
                      <button
                        key={reg.id}
                        type="button"
                        className={`nws-cat-pill ${scopePane.pinnedRegion === reg.id ? "is-active" : ""}`}
                        onClick={() =>
                          onUpdatePane(scopePane.instanceId, {
                            pinnedRegion: reg.id,
                          })
                        }
                      >
                        {t(reg.label)}
                      </button>
                    ))}
                  </div>
                </div>
              )}

            {scopePane.scopeMode === "pinned" && scopeMeta.supportsLanePin && (
              <div className="nws-bento-pop-sec">
                <span className="nws-bento-pop-lbl">{t("Lane")}</span>
                <div className="nws-reader-view-seg" role="group">
                  {(
                    [
                      ["", "All"],
                      ["fast", "Fast"],
                      ["broad", "Broad"],
                    ] as const
                  ).map(([val, lbl]) => (
                    <button
                      key={val || "all"}
                      type="button"
                      className={
                        (scopePane.pinnedLane ?? "") === val ? "is-active" : ""
                      }
                      onClick={() =>
                        onUpdatePane(scopePane.instanceId, { pinnedLane: val })
                      }
                    >
                      {t(lbl)}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {scopePane.scopeMode === "pinned" &&
              scopeMeta.supportsWatchlistPin && (
                <div className="nws-bento-pop-sec">
                  <span className="nws-bento-pop-lbl">{t("Section")}</span>
                  <div className="nws-bento-pop-pills">
                    {watchlistSections.map((sec) => (
                      <button
                        key={sec}
                        type="button"
                        className={`nws-cat-pill ${(scopePane.pinnedWatchlistSection ?? "All") === sec ? "is-active" : ""}`}
                        onClick={() =>
                          onUpdatePane(scopePane.instanceId, {
                            scopeMode: "pinned",
                            pinnedWatchlistSection: sec,
                          })
                        }
                      >
                        {t(sec)}
                      </button>
                    ))}
                  </div>
                </div>
              )}
          </div>,
          document.body,
        )}

      {addTabState &&
        addTabPane &&
        onAddPaneTab &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            ref={addTabPopRef}
            className="nws-grid-addtab-pop"
            data-testid={`grid-add-tab-pop-${addTabPane.instanceId}`}
            style={{ top: addTabState.top, left: addTabState.left }}
          >
            <div className="nws-grid-scope-head">
              <strong>{t("Add tab to pane")}</strong>
              <button
                type="button"
                className="nws-grid-ico-btn"
                aria-label={t("Close")}
                onClick={() => setAddTabState(null)}
              >
                <X size={11} aria-hidden="true" />
              </button>
            </div>
            <div className="nws-grid-addtab-groups">
              {TAB_ADD_GROUPS.map((grp) => (
                <div key={grp.id} className="nws-grid-addtab-grp">
                  <span className="nws-bento-pop-lbl">{t(grp.label)}</span>
                  <div className="nws-grid-addtab-grid">
                    {NEWS_PANE_CATALOG.filter((e) => e.group === grp.id).map(
                      (entry) => (
                        <button
                          key={entry.kind}
                          type="button"
                          className="nws-grid-addtab-item"
                          data-testid={`grid-add-tab-kind-${entry.kind}`}
                          onClick={() => {
                            onAddPaneTab(addTabPane.instanceId, entry.kind);
                            setAddTabState(null);
                          }}
                        >
                          <PaneKindIcon kind={entry.kind} size={11} />
                          <span>{t(entry.shortLabel)}</span>
                        </button>
                      ),
                    )}
                  </div>
                </div>
              ))}
            </div>
          </div>,
          document.body,
        )}
    </div>
  );
}

export default NewsTerminalGrid;
