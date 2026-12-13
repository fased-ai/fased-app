import {
  useEffect,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import {
  Activity,
  BarChart3,
  Bell,
  BookOpen,
  Bot,
  Calendar,
  CandlestickChart,
  Clock3,
  Coins,
  Globe2,
  Grid2x2,
  Layers,
  List,
  Monitor,
  Newspaper,
  Pickaxe,
  Radio,
  Sparkles,
  Star,
  TrendingUp,
  Wallet,
  X,
  Zap,
} from "../../icons";
import { TerminalGrid } from "../terminal/TerminalGrid";
import {
  getOverviewCatalogEntry,
  getOverviewPaneTabs,
  isOverviewMineBridgeKind,
  isOverviewTradeBridgeKind,
  moveOverviewPane,
  OVERVIEW_PANE_CATALOG,
  OVERVIEW_PANE_GROUPS,
  resizeOverviewPane,
  resolveOverviewActiveTab,
  toTradeNewsBridgeKind,
  type OverviewPaneInstance,
  type OverviewPaneKind,
  type OverviewPaneTab,
} from "./overview-templates";
import "./OverviewTerminalGrid.css";

export function OverviewPaneIcon({
  kind,
  size = 12,
}: {
  kind: OverviewPaneKind;
  size?: number;
}) {
  switch (kind) {
    case "wallets":
    case "mine_portfolio":
      return <Wallet size={size} aria-hidden="true" />;
    case "mining":
    case "mine_composer":
      return <Pickaxe size={size} aria-hidden="true" />;
    case "mine_stake":
      return <Coins size={size} aria-hidden="true" />;
    case "trading":
      return <TrendingUp size={size} aria-hidden="true" />;
    case "tasks":
      return <Clock3 size={size} aria-hidden="true" />;
    case "news":
    case "news_wire":
      return <Newspaper size={size} aria-hidden="true" />;
    case "journal":
    case "mine_journal":
      return <BookOpen size={size} aria-hidden="true" />;
    case "trade_chart":
    case "mine_chart":
      return <CandlestickChart size={size} aria-hidden="true" />;
    case "trade_ticket":
      return <Zap size={size} aria-hidden="true" />;
    case "trade_positions":
      return <List size={size} aria-hidden="true" />;
    case "trade_watchlist":
      return <Star size={size} aria-hidden="true" />;
    case "trade_orderbook":
    case "mine_depth":
      return <Layers size={size} aria-hidden="true" />;
    case "trade_tape":
      return <Activity size={size} aria-hidden="true" />;
    case "trade_alerts":
      return <Bell size={size} aria-hidden="true" />;
    case "trade_copilot":
      return <Bot size={size} aria-hidden="true" />;
    case "news_heatmap":
      return <Grid2x2 size={size} aria-hidden="true" />;
    case "news_calendar":
      return <Calendar size={size} aria-hidden="true" />;
    case "live_tv":
      return <Monitor size={size} aria-hidden="true" />;
    case "news_velocity":
      return <BarChart3 size={size} aria-hidden="true" />;
    case "news_pulse":
      return <Radio size={size} aria-hidden="true" />;
    case "news_map":
      return <Globe2 size={size} aria-hidden="true" />;
    case "predictions":
      return <Sparkles size={size} aria-hidden="true" />;
  }
}

export interface OverviewTerminalGridProps {
  t: (key: string) => string;
  panes: OverviewPaneInstance[];
  renderPaneBody: (
    pane: OverviewPaneInstance,
    activeTab: OverviewPaneTab,
  ) => ReactNode;
  renderPaneControls?: (
    pane: OverviewPaneInstance,
    activeTab: OverviewPaneTab,
  ) => ReactNode;
  onCommitPanes: (panes: OverviewPaneInstance[]) => void;
  onRemovePane: (instanceId: string) => void;
  onAddPaneTab: (instanceId: string, kind: OverviewPaneKind) => void;
  onSelectPaneTab: (instanceId: string, tabId: string) => void;
  onRemovePaneTab: (instanceId: string, tabId: string) => void;
}

function coreTileTestId(kind: OverviewPaneKind): string | undefined {
  if (kind === "trading") return "overview-trade-widget";
  if (kind === "tasks") return "overview-alerts-widget";
  return undefined;
}

function coreTileSection(kind: OverviewPaneKind): string | undefined {
  if (
    kind === "wallets" ||
    kind === "mining" ||
    kind === "trading" ||
    kind === "tasks" ||
    kind === "news"
  ) {
    return kind;
  }
  return undefined;
}

export function OverviewTerminalGrid({
  t,
  panes,
  renderPaneBody,
  renderPaneControls,
  onCommitPanes,
  onRemovePane,
  onAddPaneTab,
  onSelectPaneTab,
  onRemovePaneTab,
}: OverviewTerminalGridProps) {
  const [maximizedId, setMaximizedId] = useState("");
  const [addTabState, setAddTabState] = useState<{
    id: string;
    top: number;
    left: number;
  } | null>(null);
  const addTabPopRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (addTabState && !panes.some((p) => p.instanceId === addTabState.id)) {
      setAddTabState(null);
    }
  }, [panes, addTabState]);

  useEffect(() => {
    if (!addTabState) return;
    const onDown = (e: MouseEvent) => {
      if (addTabPopRef.current?.contains(e.target as Node)) return;
      setAddTabState(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setAddTabState(null);
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [addTabState]);

  function openAddTabPopover(
    e: ReactMouseEvent<HTMLButtonElement>,
    paneId: string,
  ) {
    e.stopPropagation();
    if (addTabState?.id === paneId) {
      setAddTabState(null);
      return;
    }
    const rect = e.currentTarget.getBoundingClientRect();
    const popW = 336;
    const left = Math.max(
      8,
      Math.min(window.innerWidth - popW - 8, rect.right - popW),
    );
    const top = Math.max(
      8,
      Math.min(window.innerHeight - 360, rect.bottom + 4),
    );
    setAddTabState({ id: paneId, top, left });
  }

  return (
    <TerminalGrid<OverviewPaneInstance, OverviewPaneTab>
      panes={panes}
      t={t}
      minRowPx={24}
      seamPx={2}
      mobileStackBreakpoint="768"
      maximizedId={maximizedId}
      onMaximizedIdChange={setMaximizedId}
      viewportTestId="overview-terminal-grid"
      viewportClassName="ov-tgrid-viewport"
      getTabs={getOverviewPaneTabs}
      getTabId={(tab) => tab.id}
      getActiveTab={resolveOverviewActiveTab}
      getTabLabel={(_pane, tab) =>
        t(getOverviewCatalogEntry(tab.kind).shortLabel)
      }
      getTabTitle={(_pane, tab) => t(getOverviewCatalogEntry(tab.kind).label)}
      getHeadTitle={(_pane, activeTab) =>
        t(getOverviewCatalogEntry(activeTab.kind).label)
      }
      getTileTestId={(pane, activeTab) =>
        coreTileTestId(activeTab.kind) ?? `overview-pane-${pane.instanceId}`
      }
      getTileDataAttrs={(_pane, activeTab) => {
        const sec = coreTileSection(activeTab.kind);
        return {
          "data-pane-kind": activeTab.kind,
          ...(sec ? { "data-section": sec } : {}),
        };
      }}
      getHeadTestId={(pane) => `overview-pane-head-${pane.instanceId}`}
      getTabTestId={(_pane, tab) => `overview-tab-${tab.id}`}
      getTabCloseTestId={(_pane, tab) => `overview-tab-close-${tab.id}`}
      getAddTabTestId={(pane) => `overview-add-tab-${pane.instanceId}`}
      getMaximizeTestId={(pane) => `overview-max-${pane.instanceId}`}
      getCloseTestId={(pane) => `overview-close-${pane.instanceId}`}
      getResizeTestId={(pane) => `overview-resize-${pane.instanceId}`}
      isPaneFlush={(_pane, activeTab) =>
        Boolean(getOverviewCatalogEntry(activeTab.kind).flush)
      }
      isPaneBodyScroll={(_pane, activeTab) =>
        Boolean(getOverviewCatalogEntry(activeTab.kind).bodyScroll)
      }
      isPaneMenuOpen={(pane) => addTabState?.id === pane.instanceId}
      canClosePane={(_pane, count) => count > 1}
      getBodyClassName={(_pane, activeTab) => {
        const cls: string[] = ["ov-grid-tile-body"];
        if (isOverviewMineBridgeKind(activeTab.kind)) {
          cls.push("is-mine-bridge");
        } else if (isOverviewTradeBridgeKind(activeTab.kind)) {
          cls.push("is-trade-bridge");
        } else if (toTradeNewsBridgeKind(activeTab.kind)) {
          cls.push("is-news-bridge");
        }
        return cls.join(" ");
      }}
      renderPaneControls={renderPaneControls}
      renderBody={(pane, activeTab) => renderPaneBody(pane, activeTab)}
      onCommitPanes={onCommitPanes}
      onMovePane={moveOverviewPane}
      onResizePane={resizeOverviewPane}
      onSelectTab={(pane, tabId) => onSelectPaneTab(pane.instanceId, tabId)}
      onRemoveTab={(pane, tab) => onRemovePaneTab(pane.instanceId, tab.id)}
      onOpenAddTab={(e, pane) => openAddTabPopover(e, pane.instanceId)}
      onRemovePane={(pane) => {
        if (maximizedId === pane.instanceId) setMaximizedId("");
        onRemovePane(pane.instanceId);
      }}
      renderOverlays={() =>
        addTabState &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            ref={addTabPopRef}
            className="ov-addtab-pop"
            data-testid={`overview-addtab-pop-${addTabState.id}`}
            style={{ top: addTabState.top, left: addTabState.left }}
          >
            <div className="ov-pop-head">
              <strong>{t("Add tab to pane")}</strong>
              <button
                type="button"
                className="fased-tg-ico-btn"
                aria-label={t("Close")}
                onClick={() => setAddTabState(null)}
              >
                <X size={11} aria-hidden="true" />
              </button>
            </div>
            <div className="ov-addpane-groups">
              {OVERVIEW_PANE_GROUPS.map((grp) => (
                <div key={grp.id} className="ov-addpane-grp">
                  <span className="ov-addpane-lbl">{t(grp.label)}</span>
                  <div className="ov-addpane-grid">
                    {OVERVIEW_PANE_CATALOG.filter(
                      (e) => e.group === grp.id,
                    ).map((entry) => (
                      <button
                        key={entry.kind}
                        type="button"
                        className="ov-addpane-item"
                        data-testid={`overview-addtab-kind-${entry.kind}`}
                        onClick={() => {
                          onAddPaneTab(addTabState.id, entry.kind);
                          setAddTabState(null);
                        }}
                      >
                        <OverviewPaneIcon kind={entry.kind} size={12} />
                        <span>{t(entry.label)}</span>
                      </button>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          </div>,
          document.body,
        )
      }
    />
  );
}
