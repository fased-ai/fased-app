import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { ExternalLink, Plus, RotateCcw } from "../../icons";
import type {
  FreeformPaneId,
  TradeTerminalTemplateId,
} from "../../market-data";
import { buildPopoutHash } from "../../trade-workspaces";
import { TerminalGrid } from "../terminal/TerminalGrid";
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
  TRADE_MAX_GRID_ROWS,
  TRADE_MIN_PANE_H,
  TRADE_MIN_PANE_W,
  type TradeGridPane,
  type TradeGridTab,
} from "./trade-fluid-grid";
import "./TradeFreeformDock.css";

const SEAM_PX = 2;
/** Compact 24-row floor (~432px) so standard templates fit 100% inside both desktop monitors and laptops (keeping Ticket CTA always on-screen) while scrolling cleanly if extra rows are added. */
const MIN_ROW_PX = 18;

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
  "news_velocity",
  "news_matrix",
  "news_pulse",
  "live_tv",
  "news_map",
  "predictions",
  "journal",
  "tasks",
]);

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
  const [maximizedId, setMaximizedId] = useState("");
  const [addMenu, setAddMenu] = useState<{
    instanceId: string;
    top: number;
    left: number;
  } | null>(null);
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

  useEffect(() => {
    if (!addMenu) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setAddMenu(null);
    };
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
    window.addEventListener("keydown", onKey);
    window.addEventListener("mousedown", onDown);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("mousedown", onDown);
    };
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

  const externalChartMaxId = externalExpandedChart
    ? (gridPanes.find(
        (p) =>
          p.paneId === "chart" || p.tabs?.some((tb) => tb.paneId === "chart"),
      )?.instanceId ?? "")
    : "";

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
    (pane: TradeGridPane, active: TradeGridTab) => {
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
    e: ReactMouseEvent<HTMLButtonElement>,
    pane: TradeGridPane,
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
      cur?.instanceId === pane.instanceId
        ? null
        : { instanceId: pane.instanceId, top, left },
    );
  };

  return (
    <TerminalGrid<TradeGridPane, TradeGridTab>
      panes={gridPanes}
      t={t}
      minRowPx={MIN_ROW_PX}
      seamPx={SEAM_PX}
      minPaneW={TRADE_MIN_PANE_W}
      minPaneH={TRADE_MIN_PANE_H}
      maxGridRows={TRADE_MAX_GRID_ROWS}
      mobileStackBreakpoint="768"
      maximizedId={maximizedId}
      onMaximizedIdChange={setMaximizedId}
      externalMaximizedId={externalChartMaxId}
      viewportClassName="trd-fg-viewport"
      viewportTestId={
        mode === "modular" ? "trade-freeform-dock" : "trade-compact-grid"
      }
      getTabs={getTradePaneTabs}
      getTabId={(tb) => tb.tabId}
      getActiveTab={resolveActiveTradePaneTab}
      getTabLabel={(pane, tb) =>
        resolveTabLabel(tb.paneId, tb.chartTileId, pane.instanceId)
      }
      getTileClassName={() => "trd-fg-tile"}
      getTileTestId={(pane) =>
        pane.instanceId === "tg-pro-rail"
          ? "trade-pro-rail"
          : `trade-grid-tile-${pane.instanceId}`
      }
      getHeadTestId={(pane) => `trade-pane-head-${pane.instanceId}`}
      getTitleTestId={(_, active) =>
        `trade-dock-tab-${active.chartTileId ? `chart:${active.chartTileId}` : active.paneId}`
      }
      getTabTestId={(_, tb) =>
        `trade-dock-tab-${tb.chartTileId ? `chart:${tb.chartTileId}` : tb.paneId}`
      }
      getAddTabTestId={() => "trade-freeform-add-tab"}
      getBodyTestId={(_, active) =>
        active.chartTileId
          ? `trade-dock-pane-chart:${active.chartTileId}`
          : `trade-dock-pane-${active.paneId}`
      }
      getBodyClassName={(_, active) =>
        `trd-ff-pane-body ${active.paneId === "chart" ? "is-chart" : ""}`
      }
      isPaneFlush={(_, active) =>
        active.paneId === "chart" ||
        Boolean(getTradePaneCatalogEntry(active.paneId)?.flush)
      }
      isPaneBodyScroll={(pane, active) =>
        !SELF_SCROLL_PANES.has(active.paneId) &&
        !(mode === "compact" && pane.instanceId === "tg-ticket")
      }
      isPaneMenuOpen={(pane) => addMenu?.instanceId === pane.instanceId}
      canClosePane={(pane, count) =>
        count > 1 || (mode === "compact" && pane.instanceId === "tg-ticket")
      }
      renderHeaderRightExtras={(_, active) => (
        <button
          type="button"
          className="fased-tg-ico-btn"
          aria-label={t("Pop out")}
          title={t("Pop out")}
          onClick={(e) => {
            e.stopPropagation();
            const hash = buildPopoutHash(
              workspaceId,
              active.paneId,
              active.chartTileId,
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
      )}
      renderBody={renderTabBody}
      onCommitPanes={commitPanes}
      onMovePane={moveTradeGridPane}
      onResizePane={resizeTradeGridPane}
      onSelectTab={(pane, tabId) =>
        commitPanes(selectTradeGridPaneTab(gridPanes, pane.instanceId, tabId))
      }
      onRemoveTab={(pane, tb) => {
        if (tb.chartTileId) onRemoveChartTile?.(tb.chartTileId);
        commitPanes(
          removeTradeGridPaneTab(gridPanes, pane.instanceId, tb.tabId),
        );
      }}
      onOpenAddTab={openAddTabMenu}
      onRemovePane={(pane) => {
        if (
          mode === "compact" &&
          pane.instanceId === "tg-ticket" &&
          onCollapseCompactRight
        ) {
          onCollapseCompactRight();
          return;
        }
        for (const tb of getTradePaneTabs(pane)) {
          if (tb.chartTileId) onRemoveChartTile?.(tb.chartTileId);
        }
        commitPanes(removeTradeGridPane(gridPanes, pane.instanceId));
      }}
      emptyState={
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
      }
      renderOverlays={() =>
        addMenu && typeof document !== "undefined"
          ? createPortal(
              <div
                ref={addMenuRef}
                className="trd-ff-add-tab-popover"
                data-testid="trade-freeform-add-tab-menu"
                style={{ top: `${addMenu.top}px`, left: `${addMenu.left}px` }}
                onClick={(e) => e.stopPropagation()}
              >
                <div className="trd-pop-head">
                  <strong>{t("Add tab to pane")}</strong>
                  {onAddChartTile && (
                    <button
                      type="button"
                      className="trd-ff-add-chart-chip"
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
                      <Plus size={11} aria-hidden="true" />
                      <span>{t("Add Chart")}</span>
                    </button>
                  )}
                </div>
                <div className="trd-ff-add-groups">
                  {(
                    [
                      { id: "trading", label: "Trading" },
                      { id: "workflow", label: "Workflow" },
                      { id: "news", label: "News" },
                    ] as const
                  ).map((grp) => (
                    <div key={grp.id} className="trd-ff-add-grp">
                      <span className="trd-ws-section-label">
                        {t(grp.label)}
                      </span>
                      <div className="trd-ff-add-grid">
                        {TRADE_PANE_CATALOG.filter(
                          (e) => e.group === grp.id,
                        ).map((entry) => (
                          <button
                            key={entry.id}
                            type="button"
                            className="trd-ff-add-tile"
                            data-testid={`trade-group-add-pane-${entry.id}`}
                            title={t(entry.descriptionKey)}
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
                            <span>{titles[entry.id] || t(entry.labelKey)}</span>
                          </button>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              </div>,
              document.body,
            )
          : null
      }
    />
  );
}

export default TradeFreeformDock;
