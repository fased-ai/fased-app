import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  type ReactNode,
} from "react";
import {
  DockviewReact,
  type DockviewApi,
  type DockviewReadyEvent,
  type DockviewTheme,
  type IDockviewHeaderActionsProps,
  type IDockviewPanelProps,
  type SerializedDockview,
} from "dockview-react";
import "dockview-react/dist/styles/dockview.css";
import { ExternalLink, Plus } from "../../icons";
import type { FreeformPaneId } from "../../market-data";
import { buildPopoutHash } from "../../trade-workspaces";
import "./TradeFreeformDock.css";

const FASED_DOCKVIEW_THEME: DockviewTheme = {
  name: "fased",
  className: "dockview-theme-fased",
};

type FreeformContextValue = {
  workspaceId: string;
  panes: Record<FreeformPaneId, ReactNode>;
  renderChartTile?: (tileId: string) => ReactNode;
  onAddChartTile?: () => string | null;
};

const EMPTY_PANES: Record<FreeformPaneId, ReactNode> = {
  chart: null,
  ticket: null,
  positions: null,
  orderflow: null,
  watchlist: null,
  alerts: null,
  copilot: null,
  intel: null,
  objects: null,
  studio: null,
};

const FreeformPaneContext = createContext<FreeformContextValue>({
  workspaceId: "default",
  panes: EMPTY_PANES,
});

function makeStaticPanel(id: FreeformPaneId, isChart = false) {
  return function StaticDockPanel(_props: IDockviewPanelProps) {
    const ctx = useContext(FreeformPaneContext);
    return (
      <div className={`trd-ff-pane-body ${isChart ? "is-chart" : ""}`}>
        {ctx.panes[id]}
      </div>
    );
  };
}

function ChartTileDockPanel(props: IDockviewPanelProps<{ tileId?: string }>) {
  const ctx = useContext(FreeformPaneContext);
  const tid = props.params?.tileId || "";
  return (
    <div className="trd-ff-pane-body is-chart">
      {tid && ctx.renderChartTile ? ctx.renderChartTile(tid) : ctx.panes.chart}
    </div>
  );
}

const PANEL_COMPONENTS: Record<
  string,
  React.FunctionComponent<IDockviewPanelProps<any>>
> = {
  chart: makeStaticPanel("chart", true),
  ticket: makeStaticPanel("ticket"),
  positions: makeStaticPanel("positions"),
  orderflow: makeStaticPanel("orderflow"),
  watchlist: makeStaticPanel("watchlist"),
  alerts: makeStaticPanel("alerts"),
  copilot: makeStaticPanel("copilot"),
  intel: makeStaticPanel("intel"),
  objects: makeStaticPanel("objects"),
  studio: makeStaticPanel("studio"),
  chart_tile: ChartTileDockPanel,
};

function FreeformGroupHeaderActions(props: IDockviewHeaderActionsProps) {
  const ctx = useContext(FreeformPaneContext);
  const active = props.activePanel;
  const activeComp = active?.api.component as string | undefined;
  const isChartGroup = activeComp === "chart" || activeComp === "chart_tile";

  const handleAddChart = () => {
    const newId = ctx.onAddChartTile?.();
    if (!newId) return;
    const refId = active?.id;
    const created = props.containerApi.addPanel({
      id: `chart-tile-${newId}`,
      component: "chart_tile",
      title: `Chart · ${newId}`,
      params: { tileId: newId },
      ...(refId
        ? { position: { referencePanel: refId, direction: "within" } }
        : {}),
    });
    created.api.setActive();
  };

  const handlePopout = () => {
    if (typeof window === "undefined" || !active) return;
    const rawComp = active.api.component;
    const paneId: FreeformPaneId =
      rawComp === "chart_tile" ? "chart" : (rawComp as FreeformPaneId);
    const tileId =
      rawComp === "chart_tile"
        ? String(
            (active.params as { tileId?: string } | undefined)?.tileId ?? "",
          )
        : undefined;
    const hash = buildPopoutHash(ctx.workspaceId, paneId, tileId || undefined);
    const url = `${window.location.pathname}${window.location.search}${hash}`;
    window.open(url, "_blank", "noopener");
  };

  return (
    <div className="trd-ff-group-actions">
      {isChartGroup && ctx.onAddChartTile && (
        <button
          type="button"
          className="icon-button"
          data-testid="trade-freeform-add-chart"
          aria-label="Add Chart"
          title="Add Chart"
          onClick={handleAddChart}
        >
          <Plus size={12} aria-hidden="true" />
        </button>
      )}
      {active && (
        <button
          type="button"
          className="icon-button"
          data-testid="trade-freeform-popout"
          aria-label="Pop out"
          title="Pop out"
          onClick={handlePopout}
        >
          <ExternalLink size={12} aria-hidden="true" />
        </button>
      )}
    </div>
  );
}

function buildDefaultFreeformLayout(
  api: DockviewApi,
  titles: Record<FreeformPaneId, string>,
  isCompact: boolean,
) {
  const totalW = Math.max(api.width || 1200, 720);
  const totalH = Math.max(api.height || 680, 520);

  if (isCompact) {
    api.addPanel({
      id: "chart",
      component: "chart",
      title: titles.chart,
    });
    for (const id of [
      "ticket",
      "positions",
      "orderflow",
      "watchlist",
    ] as const) {
      api.addPanel({
        id,
        component: id,
        title: titles[id],
        position: { referencePanel: "chart", direction: "within" },
      });
    }
    api.getPanel("chart")?.api.setActive();
    return;
  }

  const chartPanel = api.addPanel({
    id: "chart",
    component: "chart",
    title: titles.chart,
  });
  const positionsPanel = api.addPanel({
    id: "positions",
    component: "positions",
    title: titles.positions,
    position: { referencePanel: "chart", direction: "below" },
  });
  const orderflowPanel = api.addPanel({
    id: "orderflow",
    component: "orderflow",
    title: titles.orderflow,
    position: { referencePanel: "chart", direction: "right" },
  });
  api.addPanel({
    id: "watchlist",
    component: "watchlist",
    title: titles.watchlist,
    position: { referencePanel: "orderflow", direction: "within" },
  });
  const ticketPanel = api.addPanel({
    id: "ticket",
    component: "ticket",
    title: titles.ticket,
    position: { referencePanel: "orderflow", direction: "right" },
  });

  orderflowPanel.api.setActive();
  chartPanel.api.setActive();

  const chartW = Math.round(totalW * 0.54);
  const orderflowW = Math.round(totalW * 0.21);
  const ticketW = Math.max(260, totalW - chartW - orderflowW);
  const posH = Math.max(170, Math.round(totalH * 0.34));

  chartPanel.group?.api.setSize({ width: chartW });
  orderflowPanel.group?.api.setSize({ width: orderflowW });
  ticketPanel.group?.api.setSize({ width: ticketW });
  positionsPanel.group?.api.setSize({ height: posH });
}

export function TradeFreeformDock({
  workspaceId,
  titles,
  panes,
  savedLayout,
  resetNonce = 0,
  focusPaneReq = null,
  renderChartTile,
  onAddChartTile,
  onRemoveChartTile,
  onSaveLayout,
}: {
  workspaceId: string;
  titles: Record<FreeformPaneId, string>;
  panes: Record<FreeformPaneId, ReactNode>;
  savedLayout?: Record<string, unknown> | null;
  resetNonce?: number;
  focusPaneReq?: { id: FreeformPaneId; nonce: number } | null;
  renderChartTile?: (tileId: string) => ReactNode;
  onAddChartTile?: () => string | null;
  onRemoveChartTile?: (tileId: string) => void;
  onSaveLayout: (layout: Record<string, unknown>) => void;
}) {
  const apiRef = useRef<DockviewApi | null>(null);
  const saveTimerRef = useRef<number | null>(null);
  const restoreTimerRef = useRef<number | null>(null);
  const disposablesRef = useRef<Array<{ dispose: () => void }>>([]);
  const isRestoringRef = useRef(false);
  const onSaveRef = useRef(onSaveLayout);
  onSaveRef.current = onSaveLayout;
  const onRemoveChartTileRef = useRef(onRemoveChartTile);
  onRemoveChartTileRef.current = onRemoveChartTile;
  const titlesRef = useRef(titles);
  titlesRef.current = titles;
  const savedLayoutRef = useRef(savedLayout);
  savedLayoutRef.current = savedLayout;
  const handledResetNonceRef = useRef(resetNonce);

  const ctxValue = useMemo<FreeformContextValue>(
    () => ({
      workspaceId,
      panes,
      renderChartTile,
      onAddChartTile,
    }),
    [workspaceId, panes, renderChartTile, onAddChartTile],
  );

  useEffect(() => {
    return () => {
      if (saveTimerRef.current !== null) {
        window.clearTimeout(saveTimerRef.current);
      }
      if (restoreTimerRef.current !== null) {
        window.clearTimeout(restoreTimerRef.current);
      }
      for (const d of disposablesRef.current) {
        try {
          d.dispose();
        } catch {
          /* ignore */
        }
      }
      disposablesRef.current = [];
    };
  }, []);

  useEffect(() => {
    const api = apiRef.current;
    if (!api || resetNonce === handledResetNonceRef.current) return;
    handledResetNonceRef.current = resetNonce;
    const isCompact = typeof window !== "undefined" && window.innerWidth <= 768;
    api.clear();
    buildDefaultFreeformLayout(api, titlesRef.current, isCompact);
    try {
      onSaveRef.current(api.toJSON() as unknown as Record<string, unknown>);
    } catch {
      /* ignore serialization error */
    }
  }, [resetNonce]);

  useEffect(() => {
    const api = apiRef.current;
    if (!api || !focusPaneReq) return;
    const id = focusPaneReq.id;
    const existing = api.getPanel(id);
    if (existing) {
      existing.api.setActive();
      return;
    }
    const refPanel = api.getPanel("chart") ?? api.panels[0];
    const added = api.addPanel({
      id,
      component: id,
      title: titlesRef.current[id],
      ...(refPanel
        ? {
            position: {
              referencePanel: refPanel,
              direction: id === "positions" ? "below" : "right",
            },
          }
        : {}),
    });
    added.api.setActive();
  }, [focusPaneReq]);

  function handleReady(event: DockviewReadyEvent) {
    const api = event.api;
    apiRef.current = api;
    isRestoringRef.current = true;
    const isCompact = typeof window !== "undefined" && window.innerWidth <= 768;

    let restored = false;
    if (
      savedLayoutRef.current &&
      typeof savedLayoutRef.current === "object" &&
      !Array.isArray(savedLayoutRef.current)
    ) {
      try {
        api.fromJSON(savedLayoutRef.current as unknown as SerializedDockview);
        if (api.totalPanels > 0) {
          restored = true;
        }
      } catch {
        api.clear();
      }
    }

    if (!restored) {
      buildDefaultFreeformLayout(api, titlesRef.current, isCompact);
    }
    if (restoreTimerRef.current !== null) {
      window.clearTimeout(restoreTimerRef.current);
    }
    restoreTimerRef.current = window.setTimeout(() => {
      restoreTimerRef.current = null;
      if (apiRef.current === api) {
        isRestoringRef.current = false;
      }
    }, 0);

    const scheduleSave = () => {
      if (isRestoringRef.current) return;
      if (saveTimerRef.current !== null) {
        window.clearTimeout(saveTimerRef.current);
      }
      saveTimerRef.current = window.setTimeout(() => {
        saveTimerRef.current = null;
        if (apiRef.current !== api || isRestoringRef.current) return;
        try {
          onSaveRef.current(api.toJSON() as unknown as Record<string, unknown>);
        } catch {
          /* ignore transient serialize error */
        }
      }, 200);
    };

    for (const d of disposablesRef.current) {
      try {
        d.dispose();
      } catch {
        /* ignore */
      }
    }
    disposablesRef.current = [
      api.onDidLayoutChange(scheduleSave),
      api.onDidRemovePanel((panel) => {
        if (isRestoringRef.current) return;
        if (panel.api.component === "chart_tile") {
          const tid = String(
            (panel.params as { tileId?: string } | undefined)?.tileId ?? "",
          );
          if (tid) {
            onRemoveChartTileRef.current?.(tid);
          }
        }
      }),
    ];
  }

  return (
    <FreeformPaneContext.Provider value={ctxValue}>
      <div
        className="trd-freeform-host"
        data-testid="trade-freeform-dock"
        data-workspace-id={workspaceId}
      >
        <DockviewReact
          theme={FASED_DOCKVIEW_THEME}
          components={PANEL_COMPONENTS}
          rightHeaderActionsComponent={FreeformGroupHeaderActions}
          onReady={handleReady}
        />
      </div>
    </FreeformPaneContext.Provider>
  );
}

export default TradeFreeformDock;
