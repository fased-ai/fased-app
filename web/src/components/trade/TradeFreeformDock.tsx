import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  DockviewReact,
  type DockviewApi,
  type DockviewReadyEvent,
  type DockviewTheme,
  type IDockviewHeaderActionsProps,
  type IDockviewPanelHeaderProps,
  type IDockviewPanelProps,
  type IWatermarkPanelProps,
  type SerializedDockview,
} from "dockview-react";
import "dockview-react/dist/styles/dockview.css";
import {
  ExternalLink,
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
  getTradeTerminalTemplate,
} from "./trade-terminal-templates";
import "./TradeFreeformDock.css";

const FASED_DOCKVIEW_THEME: DockviewTheme = {
  name: "fased",
  className: "dockview-theme-fased",
};

type FreeformContextValue = {
  workspaceId: string;
  t: (key: string) => string;
  panes: Record<FreeformPaneId, ReactNode>;
  renderChartTile?: (tileId: string) => ReactNode;
  onAddChartTile?: () => string | null;
  onOpenAddPane?: () => void;
  onResetLayout?: () => void;
};

const EMPTY_PANES: Record<FreeformPaneId, ReactNode> = {
  chart: null,
  ticket: null,
  positions: null,
  orderbook: null,
  tape: null,
  orderflow: null,
  options: null,
  watchlist: null,
  alerts: null,
  copilot: null,
  objects: null,
  journal: null,
  tasks: null,
  news_wire: null,
  calendar: null,
  news_heatmap: null,
  news_matrix: null,
  news_pulse: null,
  live_tv: null,
  news_map: null,
  predictions: null,
  intel: null,
  studio: null,
};

const FreeformPaneContext = createContext<FreeformContextValue>({
  workspaceId: "default",
  t: (k) => k,
  panes: EMPTY_PANES,
});

function makeStaticPanel(id: FreeformPaneId, isChart = false) {
  const entry = getTradePaneCatalogEntry(id);
  const isFlush = isChart || Boolean(entry?.flush);
  return function StaticDockPanel(_props: IDockviewPanelProps) {
    const ctx = useContext(FreeformPaneContext);
    return (
      <div
        className={`trd-ff-pane-body ${isChart ? "is-chart" : ""} ${isFlush ? "is-flush" : ""}`}
        data-testid={`trade-dock-pane-${id}`}
      >
        {ctx.panes[id]}
      </div>
    );
  };
}

function ChartTileDockPanel(props: IDockviewPanelProps<{ tileId?: string }>) {
  const ctx = useContext(FreeformPaneContext);
  const tid = props.params?.tileId || "";
  return (
    <div
      className="trd-ff-pane-body is-chart is-flush"
      data-testid={
        tid ? `trade-dock-pane-chart-${tid}` : "trade-dock-pane-chart"
      }
    >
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
  orderbook: makeStaticPanel("orderbook"),
  tape: makeStaticPanel("tape"),
  orderflow: makeStaticPanel("orderflow"),
  options: makeStaticPanel("options"),
  watchlist: makeStaticPanel("watchlist"),
  alerts: makeStaticPanel("alerts"),
  copilot: makeStaticPanel("copilot"),
  objects: makeStaticPanel("objects"),
  journal: makeStaticPanel("journal"),
  tasks: makeStaticPanel("tasks"),
  news_wire: makeStaticPanel("news_wire"),
  calendar: makeStaticPanel("calendar"),
  news_heatmap: makeStaticPanel("news_heatmap"),
  news_matrix: makeStaticPanel("news_matrix"),
  news_pulse: makeStaticPanel("news_pulse"),
  live_tv: makeStaticPanel("live_tv"),
  news_map: makeStaticPanel("news_map"),
  predictions: makeStaticPanel("predictions"),
  intel: makeStaticPanel("intel"),
  studio: makeStaticPanel("studio"),
  chart_tile: ChartTileDockPanel,
};

function TradeDockTabHeader(
  props: IDockviewPanelHeaderProps<{ tileId?: string }>,
) {
  const ctx = useContext(FreeformPaneContext);
  const title = props.api.title || props.api.id;
  const canClose = props.containerApi.totalPanels > 1;
  return (
    <div
      className="trd-ff-tab"
      data-testid={`trade-dock-tab-${props.api.id}`}
      title={title}
      onClick={() => props.api.setActive()}
    >
      <span className="trd-ff-tab-title">{title}</span>
      {canClose && (
        <button
          type="button"
          className="trd-ff-tab-close"
          data-testid={`trade-dock-close-${props.api.id}`}
          aria-label={ctx.t("Close")}
          title={ctx.t("Close")}
          onPointerDown={(e) => e.stopPropagation()}
          onClick={(e) => {
            e.stopPropagation();
            props.api.close();
          }}
        >
          <X size={10} aria-hidden="true" />
        </button>
      )}
    </div>
  );
}

function FreeformGroupHeaderActions(props: IDockviewHeaderActionsProps) {
  const ctx = useContext(FreeformPaneContext);
  const [isMaximized, setIsMaximized] = useState<boolean>(() =>
    props.group.api.isMaximized(),
  );
  const active = props.activePanel;
  const activeComp = active?.api.component as string | undefined;
  const isChartGroup = activeComp === "chart" || activeComp === "chart_tile";

  useEffect(() => {
    setIsMaximized(props.group.api.isMaximized());
    const d = props.containerApi.onDidMaximizedGroupChange(() => {
      setIsMaximized(props.group.api.isMaximized());
    });
    return () => d.dispose();
  }, [props.group, props.containerApi]);

  const handleAddChart = () => {
    const newId = ctx.onAddChartTile?.();
    if (!newId) return;
    const refId = active?.id;
    const created = props.containerApi.addPanel({
      id: `chart-tile-${newId}`,
      component: "chart_tile",
      title: `${ctx.t("Chart")} ${newId.replace(/^tile-/, "")}`,
      params: { tileId: newId },
      ...(refId
        ? { position: { referencePanel: refId, direction: "within" } }
        : {}),
    });
    created.api.setActive();
  };

  const handleToggleMaximize = () => {
    if (props.group.api.isMaximized()) {
      props.group.api.exitMaximized();
      setIsMaximized(false);
    } else {
      props.group.api.maximize();
      setIsMaximized(true);
    }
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
    <div className={`trd-ff-group-actions ${isMaximized ? "is-visible" : ""}`}>
      {isChartGroup && ctx.onAddChartTile && (
        <button
          type="button"
          className="trd-ff-ico-btn"
          data-testid="trade-freeform-add-chart"
          aria-label={ctx.t("Add Chart")}
          title={ctx.t("Add Chart")}
          onClick={handleAddChart}
        >
          <Plus size={11} aria-hidden="true" />
        </button>
      )}
      {active && (
        <button
          type="button"
          className={`trd-ff-ico-btn ${isMaximized ? "is-active" : ""}`}
          data-testid="trade-freeform-maximize"
          aria-label={isMaximized ? ctx.t("Restore") : ctx.t("Maximize")}
          title={isMaximized ? ctx.t("Restore") : ctx.t("Maximize")}
          onClick={handleToggleMaximize}
        >
          {isMaximized ? (
            <Minimize2 size={11} aria-hidden="true" />
          ) : (
            <Maximize2 size={11} aria-hidden="true" />
          )}
        </button>
      )}
      {active && (
        <button
          type="button"
          className="trd-ff-ico-btn"
          data-testid="trade-freeform-popout"
          aria-label={ctx.t("Pop out")}
          title={ctx.t("Pop out")}
          onClick={handlePopout}
        >
          <ExternalLink size={11} aria-hidden="true" />
        </button>
      )}
    </div>
  );
}

function TradeDockWatermark(_props: IWatermarkPanelProps) {
  const ctx = useContext(FreeformPaneContext);
  return (
    <div className="trd-ff-watermark" data-testid="trade-dock-watermark">
      <p className="subtle">{ctx.t("No panes open in this terminal")}</p>
      <div className="trd-ff-watermark-acts">
        {ctx.onOpenAddPane && (
          <button
            type="button"
            className="trd-primary-btn"
            onClick={ctx.onOpenAddPane}
          >
            <Plus size={12} aria-hidden="true" />
            <span>{ctx.t("Add pane")}</span>
          </button>
        )}
        {ctx.onResetLayout && (
          <button
            type="button"
            className="trd-secondary-btn"
            onClick={ctx.onResetLayout}
          >
            <RotateCcw size={12} aria-hidden="true" />
            <span>{ctx.t("Reset")}</span>
          </button>
        )}
      </div>
    </div>
  );
}

type ResolvedSlotItem =
  | { kind: "pane"; id: FreeformPaneId; title: string }
  | { kind: "chart_tile"; panelId: string; tileId: string; title: string };

function addSlotPanel(
  api: DockviewApi,
  item: ResolvedSlotItem,
  position?: {
    referencePanel: string;
    direction: "right" | "below" | "within";
  },
): string {
  if (item.kind === "chart_tile") {
    api.addPanel({
      id: item.panelId,
      component: "chart_tile",
      title: item.title,
      params: { tileId: item.tileId },
      ...(position ? { position } : {}),
    });
    return item.panelId;
  }
  api.addPanel({
    id: item.id,
    component: item.id,
    title: item.title,
    ...(position ? { position } : {}),
  });
  return item.id;
}

function buildTemplateFreeformLayout(
  api: DockviewApi,
  templateId: TradeTerminalTemplateId,
  titles: Record<FreeformPaneId, string>,
  isCompact: boolean,
  chartLabel: string,
) {
  const spec = getTradeTerminalTemplate(templateId);
  const totalW = Math.max(api.width || 1280, 900);
  const totalH = Math.max(api.height || 700, 480);

  // Collect ordered slot items per column & stack.
  const seenIds = new Set<string>();
  const resolvedCols: Array<{
    widthPct: number;
    stacks: Array<{ heightPct: number; items: ResolvedSlotItem[] }>;
  }> = [];

  for (const col of spec.columns) {
    const resolvedStacks: Array<{
      heightPct: number;
      items: ResolvedSlotItem[];
    }> = [];
    for (const stack of col.stacks) {
      const items: ResolvedSlotItem[] = [];
      for (const paneId of stack.panes) {
        if (seenIds.has(paneId)) continue;
        seenIds.add(paneId);
        items.push({
          kind: "pane",
          id: paneId,
          title: titles[paneId] ?? paneId,
        });
      }
      for (const tileId of stack.chartTileIds ?? []) {
        const panelId = `chart-tile-${tileId}`;
        if (seenIds.has(panelId)) continue;
        seenIds.add(panelId);
        items.push({
          kind: "chart_tile",
          panelId,
          tileId,
          title: `${chartLabel} ${tileId.replace(/^tile-/, "")}`,
        });
      }
      if (items.length > 0) {
        resolvedStacks.push({
          heightPct: stack.heightPct ?? Math.round(100 / col.stacks.length),
          items,
        });
      }
    }
    if (resolvedStacks.length > 0) {
      resolvedCols.push({ widthPct: col.widthPct, stacks: resolvedStacks });
    }
  }

  // On compact/mobile viewports (<= 920px), present a single tabbed stack with Chart active first.
  if (isCompact) {
    const flat: ResolvedSlotItem[] = [];
    for (const col of resolvedCols) {
      for (const stack of col.stacks) {
        flat.push(...stack.items);
      }
    }
    flat.sort((a, b) => {
      const aChart = a.kind === "pane" && a.id === "chart" ? 0 : 1;
      const bChart = b.kind === "pane" && b.id === "chart" ? 0 : 1;
      return aChart - bChart;
    });
    let firstId = "";
    for (const item of flat) {
      const panelId = addSlotPanel(
        api,
        item,
        firstId ? { referencePanel: firstId, direction: "within" } : undefined,
      );
      if (!firstId) firstId = panelId;
    }
    if (firstId) api.getPanel(firstId)?.api.setActive();
    return;
  }

  const colLeadIds: string[] = [];
  const stackLeadIds: string[][] = [];
  const primaryPerStack: string[] = [];

  // Pass 1: Create all top-level columns left-to-right first so vertical splits
  // stay cleanly scoped within each column.
  for (let c = 0; c < resolvedCols.length; c++) {
    const leadItem = resolvedCols[c].stacks[0].items[0];
    const leadId = addSlotPanel(
      api,
      leadItem,
      c > 0
        ? { referencePanel: colLeadIds[c - 1], direction: "right" }
        : undefined,
    );
    colLeadIds.push(leadId);
    stackLeadIds.push([leadId]);
    primaryPerStack.push(leadId);
  }

  // Pass 2: Split each column vertically for stacks 1..N.
  for (let c = 0; c < resolvedCols.length; c++) {
    const col = resolvedCols[c];
    for (let s = 1; s < col.stacks.length; s++) {
      const leadItem = col.stacks[s].items[0];
      const prevId = stackLeadIds[c][s - 1];
      const leadId = addSlotPanel(api, leadItem, {
        referencePanel: prevId,
        direction: "below",
      });
      stackLeadIds[c].push(leadId);
      primaryPerStack.push(leadId);
    }
  }

  // Pass 3: Add secondary tabs inside each stack ("within").
  for (let c = 0; c < resolvedCols.length; c++) {
    const col = resolvedCols[c];
    for (let s = 0; s < col.stacks.length; s++) {
      const leadId = stackLeadIds[c][s];
      const items = col.stacks[s].items;
      for (let i = 1; i < items.length; i++) {
        addSlotPanel(api, items[i], {
          referencePanel: leadId,
          direction: "within",
        });
      }
    }
  }

  // Pass 4: Apply proportional widths and stack heights cleanly.
  for (let c = 0; c < resolvedCols.length; c++) {
    const col = resolvedCols[c];
    const leadGroup = api.getPanel(colLeadIds[c])?.group;
    leadGroup?.api.setSize({
      width: Math.max(220, Math.round((totalW * col.widthPct) / 100)),
    });
    if (col.stacks.length > 1) {
      for (let s = 0; s < col.stacks.length; s++) {
        const g = api.getPanel(stackLeadIds[c][s])?.group;
        g?.api.setSize({
          height: Math.max(
            140,
            Math.round((totalH * col.stacks[s].heightPct) / 100),
          ),
        });
      }
    }
  }

  for (const leadId of primaryPerStack) {
    api.getPanel(leadId)?.api.setActive();
  }
  api.getPanel("chart")?.api.setActive();
}

export function TradeFreeformDock({
  workspaceId,
  templateId = "scalper",
  t = (k) => k,
  titles,
  panes,
  savedLayout,
  resetNonce = 0,
  focusPaneReq = null,
  renderChartTile,
  onAddChartTile,
  onRemoveChartTile,
  onOpenAddPane,
  onResetLayout,
  onSaveLayout,
}: {
  workspaceId: string;
  templateId?: TradeTerminalTemplateId;
  t?: (key: string) => string;
  titles: Record<FreeformPaneId, string>;
  panes: Record<FreeformPaneId, ReactNode>;
  savedLayout?: Record<string, unknown> | null;
  resetNonce?: number;
  focusPaneReq?: { id: FreeformPaneId; nonce: number } | null;
  renderChartTile?: (tileId: string) => ReactNode;
  onAddChartTile?: () => string | null;
  onRemoveChartTile?: (tileId: string) => void;
  onOpenAddPane?: () => void;
  onResetLayout?: () => void;
  onSaveLayout: (layout: Record<string, unknown>) => void;
}) {
  const apiRef = useRef<DockviewApi | null>(null);
  const saveTimerRef = useRef<number | null>(null);
  const restoreTimerRef = useRef<number | null>(null);
  const disposablesRef = useRef<Array<{ dispose: () => void }>>([]);
  const isRestoringRef = useRef(false);
  const isCompactRef = useRef(
    typeof window !== "undefined" && window.innerWidth <= 920,
  );
  const onSaveRef = useRef(onSaveLayout);
  onSaveRef.current = onSaveLayout;
  const onRemoveChartTileRef = useRef(onRemoveChartTile);
  onRemoveChartTileRef.current = onRemoveChartTile;
  const titlesRef = useRef(titles);
  titlesRef.current = titles;
  const tRef = useRef(t);
  tRef.current = t;
  const templateIdRef = useRef(templateId);
  templateIdRef.current = templateId;
  const savedLayoutRef = useRef(savedLayout);
  savedLayoutRef.current = savedLayout;
  const focusPaneReqRef = useRef(focusPaneReq);
  focusPaneReqRef.current = focusPaneReq;
  const handledFocusNonceRef = useRef<number>(0);
  const handledResetNonceRef = useRef(resetNonce);

  const ctxValue = useMemo<FreeformContextValue>(
    () => ({
      workspaceId,
      t,
      panes,
      renderChartTile,
      onAddChartTile,
      onOpenAddPane,
      onResetLayout,
    }),
    [
      workspaceId,
      t,
      panes,
      renderChartTile,
      onAddChartTile,
      onOpenAddPane,
      onResetLayout,
    ],
  );

  // Escape exits any maximized Dockview group cleanly.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (e.key !== "Escape") return;
      const api = apiRef.current;
      if (api && api.hasMaximizedGroup()) {
        api.exitMaximizedGroup();
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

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
    const isCompact = typeof window !== "undefined" && window.innerWidth <= 920;
    isCompactRef.current = isCompact;
    isRestoringRef.current = true;
    api.clear();
    buildTemplateFreeformLayout(
      api,
      templateIdRef.current,
      titlesRef.current,
      isCompact,
      tRef.current("Chart"),
    );
    window.setTimeout(() => {
      if (apiRef.current === api) {
        isRestoringRef.current = false;
      }
    }, 0);
    if (!isCompact) {
      try {
        onSaveRef.current(api.toJSON() as unknown as Record<string, unknown>);
      } catch {
        /* ignore serialization error */
      }
    }
  }, [resetNonce]);

  function focusOrAddPanel(api: DockviewApi, id: FreeformPaneId) {
    const existing = api.getPanel(id);
    if (existing) {
      existing.api.setActive();
      return;
    }
    const isCompact = typeof window !== "undefined" && window.innerWidth <= 920;
    const refChart = api.getPanel("chart") ?? api.panels[0];
    let position:
      | { referencePanel: string; direction: "right" | "below" | "within" }
      | undefined;
    if (refChart) {
      if (isCompact) {
        position = { referencePanel: refChart.id, direction: "within" };
      } else if (id === "positions") {
        position = { referencePanel: refChart.id, direction: "below" };
      } else {
        const nonChartPanels = api.panels.filter(
          (p) =>
            p.api.component !== "chart" &&
            p.api.component !== "chart_tile" &&
            p.id !== "positions",
        );
        if (api.groups.length >= 3 && nonChartPanels.length > 0) {
          position = {
            referencePanel: nonChartPanels[nonChartPanels.length - 1].id,
            direction: "within",
          };
        } else {
          position = { referencePanel: refChart.id, direction: "right" };
        }
      }
    }
    const added = api.addPanel({
      id,
      component: id,
      title: titlesRef.current[id] ?? id,
      ...(position ? { position } : {}),
    });
    added.api.setActive();
  }

  useEffect(() => {
    const api = apiRef.current;
    if (
      !api ||
      !focusPaneReq ||
      focusPaneReq.nonce === handledFocusNonceRef.current
    ) {
      return;
    }
    handledFocusNonceRef.current = focusPaneReq.nonce;
    focusOrAddPanel(api, focusPaneReq.id);
  }, [focusPaneReq]);

  function handleReady(event: DockviewReadyEvent) {
    const api = event.api;
    apiRef.current = api;
    isRestoringRef.current = true;
    const isCompact = typeof window !== "undefined" && window.innerWidth <= 920;
    isCompactRef.current = isCompact;

    let restored = false;
    if (
      !isCompact &&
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
      buildTemplateFreeformLayout(
        api,
        templateIdRef.current,
        titlesRef.current,
        isCompact,
        tRef.current("Chart"),
      );
    }
    const pendingFocus = focusPaneReqRef.current;
    if (pendingFocus && pendingFocus.nonce !== handledFocusNonceRef.current) {
      handledFocusNonceRef.current = pendingFocus.nonce;
      focusOrAddPanel(api, pendingFocus.id);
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
      if (isRestoringRef.current || isCompactRef.current) return;
      if (saveTimerRef.current !== null) {
        window.clearTimeout(saveTimerRef.current);
      }
      saveTimerRef.current = window.setTimeout(() => {
        saveTimerRef.current = null;
        if (
          apiRef.current !== api ||
          isRestoringRef.current ||
          isCompactRef.current
        ) {
          return;
        }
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
        data-template-id={templateId}
      >
        <DockviewReact
          theme={FASED_DOCKVIEW_THEME}
          components={PANEL_COMPONENTS}
          defaultTabComponent={TradeDockTabHeader}
          rightHeaderActionsComponent={FreeformGroupHeaderActions}
          watermarkComponent={TradeDockWatermark}
          onReady={handleReady}
        />
      </div>
    </FreeformPaneContext.Provider>
  );
}

export default TradeFreeformDock;
