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
  type IDockviewPanelProps,
  type SerializedDockview,
} from "dockview-react";
import "dockview-react/dist/styles/dockview.css";
import type { FreeformPaneId } from "../../market-data";
import "./TradeFreeformDock.css";

const FASED_DOCKVIEW_THEME: DockviewTheme = {
  name: "fased",
  className: "dockview-theme-fased",
};

const FreeformPaneContext = createContext<Record<FreeformPaneId, ReactNode>>({
  chart: null,
  ticket: null,
  positions: null,
  orderflow: null,
  watchlist: null,
});

function ChartDockPanel(_props: IDockviewPanelProps) {
  const panes = useContext(FreeformPaneContext);
  return <div className="trd-ff-pane-body is-chart">{panes.chart}</div>;
}

function TicketDockPanel(_props: IDockviewPanelProps) {
  const panes = useContext(FreeformPaneContext);
  return <div className="trd-ff-pane-body">{panes.ticket}</div>;
}

function PositionsDockPanel(_props: IDockviewPanelProps) {
  const panes = useContext(FreeformPaneContext);
  return <div className="trd-ff-pane-body">{panes.positions}</div>;
}

function OrderflowDockPanel(_props: IDockviewPanelProps) {
  const panes = useContext(FreeformPaneContext);
  return <div className="trd-ff-pane-body">{panes.orderflow}</div>;
}

function WatchlistDockPanel(_props: IDockviewPanelProps) {
  const panes = useContext(FreeformPaneContext);
  return <div className="trd-ff-pane-body">{panes.watchlist}</div>;
}

const PANEL_COMPONENTS: Record<
  FreeformPaneId,
  React.FunctionComponent<IDockviewPanelProps>
> = {
  chart: ChartDockPanel,
  ticket: TicketDockPanel,
  positions: PositionsDockPanel,
  orderflow: OrderflowDockPanel,
  watchlist: WatchlistDockPanel,
};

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
  onSaveLayout,
}: {
  workspaceId: string;
  titles: Record<FreeformPaneId, string>;
  panes: Record<FreeformPaneId, ReactNode>;
  savedLayout?: Record<string, unknown> | null;
  resetNonce?: number;
  focusPaneReq?: { id: FreeformPaneId; nonce: number } | null;
  onSaveLayout: (layout: Record<string, unknown>) => void;
}) {
  const apiRef = useRef<DockviewApi | null>(null);
  const saveTimerRef = useRef<number | null>(null);
  const isRestoringRef = useRef(false);
  const onSaveRef = useRef(onSaveLayout);
  onSaveRef.current = onSaveLayout;
  const titlesRef = useRef(titles);
  titlesRef.current = titles;
  const savedLayoutRef = useRef(savedLayout);
  savedLayoutRef.current = savedLayout;
  const handledResetNonceRef = useRef(resetNonce);

  const memoPanes = useMemo(
    () => ({
      chart: panes.chart,
      ticket: panes.ticket,
      positions: panes.positions,
      orderflow: panes.orderflow,
      watchlist: panes.watchlist,
    }),
    [
      panes.chart,
      panes.orderflow,
      panes.positions,
      panes.ticket,
      panes.watchlist,
    ],
  );

  useEffect(() => {
    return () => {
      if (saveTimerRef.current !== null) {
        window.clearTimeout(saveTimerRef.current);
      }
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
    window.setTimeout(() => {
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

    api.onDidLayoutChange(scheduleSave);
  }

  return (
    <FreeformPaneContext.Provider value={memoPanes}>
      <div
        className="trd-freeform-host"
        data-testid="trade-freeform-dock"
        data-workspace-id={workspaceId}
      >
        <DockviewReact
          theme={FASED_DOCKVIEW_THEME}
          components={PANEL_COMPONENTS}
          onReady={handleReady}
        />
      </div>
    </FreeformPaneContext.Provider>
  );
}

export default TradeFreeformDock;
