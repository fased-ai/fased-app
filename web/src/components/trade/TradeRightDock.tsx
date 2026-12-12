import type { ReactNode } from "react";
import { useUI } from "../../ui-preferences";
import {
  BarChart3,
  Bell,
  CandlestickChart,
  Globe2,
  Layers,
  List,
  PanelRightClose,
  PanelRightOpen,
  Settings2,
  Sparkles,
  Zap,
} from "../../icons";
import type {
  ChartDrawing,
  ChartIndicatorEntry,
  ChartTileConfig,
  ChartTileOverlays,
  Instrument,
  TradeLayoutMode,
  TradeLinkGroup,
  TradeTerminalTemplateId,
  WatchlistItem,
} from "../../market-data";
import type { SolanaTokenMeta } from "../../wallets";
import type { LabScript } from "../../quantlab-desk";
import type { UniversalTask } from "../../tasks";
import type { TradeWorkspaceStore } from "../../trade-workspaces";
import type { RightDockTab } from "./pr5c2-helpers";
import {
  RightDockAlertsPanel,
  RightDockIntelPanel,
  RightDockObjectsPanel,
  RightDockSettingsPanel,
  RightDockStudioPreviewPanel,
  RightDockWatchlistPanel,
} from "./TradeRightDockPanels";

const RIGHT_STRIP_ITEMS: readonly {
  id: RightDockTab;
  label: string;
  Icon: typeof CandlestickChart;
}[] = [
  { id: "trade", label: "Trade", Icon: CandlestickChart },
  { id: "watchlist", label: "Watchlist", Icon: List },
  { id: "orderflow", label: "Book", Icon: BarChart3 },
  { id: "alerts", label: "Alerts", Icon: Bell },
  { id: "copilot", label: "Copilot", Icon: Sparkles },
  { id: "objects", label: "Objects", Icon: Layers },
  { id: "intel", label: "News", Icon: Globe2 },
  { id: "studio", label: "Studio", Icon: Zap },
  { id: "settings", label: "Settings", Icon: Settings2 },
];

export function TradeRightDock({
  activeTab,
  open,
  activeTile,
  activeInstrument,
  activeSolanaMeta,
  enabledExchanges,
  hlNetwork = "mainnet",
  hlInstruments,
  labScripts,
  activeIndicators,
  activeDrawings,
  drawingsLocked,
  drawingsHidden,
  tradingTasks,
  tasksPulseNonce = 0,
  pendingApprovalCount = 0,
  wsStore,
  layout,
  layoutPreset,
  freeform,
  terminalTemplate = "compact",
  syncCrosshair,
  syncSymbol,
  syncInterval,
  linkGroup,
  composerNode,
  orderflowNode,
  copilotNode,
  onSelectTab,
  onToggleOpen,
  onSelectWatchlistItem,
  onSelectSymbol,
  onRefreshTasks,
  onOpenTasksWorkspace,
  onToggleIndicator,
  onRemoveIndicator,
  onClearIndicators,
  onUpdateIndicatorParams,
  onToggleOverlay,
  onToggleDrawingsLocked,
  onToggleDrawingsHidden,
  onDeleteDrawing,
  onClearDrawings,
  onOpenStudio,
  onOpenStrategies,
  onOpenJournal,
  onOpenNews,
  onSetLayout,
  onSetLayoutPreset,
  onSetFreeform,
  onSelectTerminalTemplate,
  onToggleCrosshair,
  onToggleSyncSymbol,
  onToggleSyncInterval,
  onSetLinkGroup,
  onApplyTemplate,
  onOpenDataApis,
}: {
  activeTab: RightDockTab;
  open: boolean;
  activeTile?: ChartTileConfig;
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  enabledExchanges?: string[];
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  labScripts: readonly LabScript[];
  activeIndicators: readonly ChartIndicatorEntry[];
  activeDrawings: readonly ChartDrawing[];
  drawingsLocked: boolean;
  drawingsHidden: boolean;
  tradingTasks: UniversalTask[];
  tasksPulseNonce?: number;
  pendingApprovalCount?: number;
  wsStore: TradeWorkspaceStore;
  layout: TradeLayoutMode;
  layoutPreset: "default" | "flipped" | "pro";
  freeform: boolean;
  terminalTemplate?: TradeTerminalTemplateId;
  syncCrosshair: boolean;
  syncSymbol: boolean;
  syncInterval: boolean;
  linkGroup: TradeLinkGroup;
  composerNode: ReactNode;
  orderflowNode: ReactNode;
  copilotNode: ReactNode;
  onSelectTab: (tab: RightDockTab) => void;
  onToggleOpen: () => void;
  onSelectWatchlistItem: (item: WatchlistItem) => void;
  onSelectSymbol: (venue: string, symbol: string) => void;
  onRefreshTasks: () => void;
  onOpenTasksWorkspace: () => void;
  onToggleIndicator: (scriptId: string) => void;
  onRemoveIndicator: (scriptId: string) => void;
  onClearIndicators: () => void;
  onUpdateIndicatorParams?: (
    scriptId: string,
    params: Record<string, number>,
  ) => void;
  onToggleOverlay?: (key: keyof ChartTileOverlays) => void;
  onToggleDrawingsLocked: () => void;
  onToggleDrawingsHidden: () => void;
  onDeleteDrawing: (drawingId: string) => void;
  onClearDrawings: () => void;
  onOpenStudio: (scriptId?: string) => void;
  onOpenStrategies: () => void;
  onOpenJournal: () => void;
  onOpenNews: () => void;
  onSetLayout: (layout: TradeLayoutMode) => void;
  onSetLayoutPreset: (preset: "default" | "flipped" | "pro") => void;
  onSetFreeform?: (enabled: boolean) => void;
  onSelectTerminalTemplate?: (tpl: TradeTerminalTemplateId) => void;
  onToggleCrosshair: () => void;
  onToggleSyncSymbol: () => void;
  onToggleSyncInterval: () => void;
  onSetLinkGroup: (group: TradeLinkGroup) => void;
  onApplyTemplate: (templateId: string) => void;
  onOpenDataApis?: () => void;
}) {
  const { t } = useUI();
  const isSolanaActive =
    (activeTile?.venue || "").trim().toLowerCase() === "solana";
  const labelForStrip = (id: RightDockTab, fallback: string) =>
    id === "orderflow" && isSolanaActive ? "Token" : fallback;
  const activeTaskCount = tradingTasks.filter(
    (tk) => tk.status === "active",
  ).length;
  const activeMeta = RIGHT_STRIP_ITEMS.find((i) => i.id === activeTab);

  return (
    <aside
      className={`trd-right-dock ${open ? "is-open" : "is-collapsed"}`}
      data-testid="trade-right-dock"
      aria-label={t("Right panel")}
    >
      {open && (
        <div
          className="trd-right-panel"
          data-testid={`trade-right-panel-${activeTab}`}
        >
          {activeTab !== "trade" &&
            activeTab !== "copilot" &&
            activeTab !== "watchlist" && (
              <div className="trd-right-panel-head">
                <strong>
                  {activeMeta
                    ? t(labelForStrip(activeMeta.id, activeMeta.label))
                    : t("Right panel")}
                </strong>
                <button
                  type="button"
                  className="icon-button"
                  aria-label={t("Collapse panel")}
                  onClick={onToggleOpen}
                >
                  <PanelRightClose size={13} aria-hidden="true" />
                </button>
              </div>
            )}

          <div className="trd-right-panel-body">
            {activeTab === "trade" && composerNode}

            {activeTab === "watchlist" && (
              <RightDockWatchlistPanel
                activeTile={activeTile}
                activeInstrument={activeInstrument}
                activeSolanaMeta={activeSolanaMeta}
                enabledExchanges={enabledExchanges}
                hlNetwork={hlNetwork}
                hlInstruments={hlInstruments}
                onSelectItem={onSelectWatchlistItem}
                onSwitchToTrade={() => onSelectTab("trade")}
                onCollapse={onToggleOpen}
              />
            )}

            {activeTab === "orderflow" && (
              <div className="trd-rpanel-scroll trd-rpanel-orderflow">
                {orderflowNode}
              </div>
            )}

            {activeTab === "alerts" && (
              <RightDockAlertsPanel
                activeVenue={activeTile?.venue ?? "hyperliquid"}
                activeSymbol={activeTile?.symbol ?? "BTC"}
                activeInterval={activeTile?.interval ?? "1h"}
                currentPrice={
                  activeTile?.venue === "solana"
                    ? activeSolanaMeta?.priceUsd
                    : activeInstrument?.markPrice
                }
                tradingTasks={tradingTasks}
                pulseNonce={tasksPulseNonce}
                onRefreshTasks={onRefreshTasks}
                onSelectTaskChart={onSelectSymbol}
                onOpenTasksWorkspace={onOpenTasksWorkspace}
              />
            )}

            {activeTab === "copilot" && (
              <div className="trd-rpanel-scroll">{copilotNode}</div>
            )}

            {activeTab === "objects" && (
              <RightDockObjectsPanel
                venue={activeTile?.venue}
                symbol={activeTile?.symbol}
                indicators={activeIndicators}
                drawings={activeDrawings}
                labScripts={labScripts}
                overlays={activeTile?.overlays}
                drawingsLocked={drawingsLocked}
                drawingsHidden={drawingsHidden}
                onToggleIndicator={onToggleIndicator}
                onRemoveIndicator={onRemoveIndicator}
                onClearIndicators={onClearIndicators}
                onUpdateIndicatorParams={onUpdateIndicatorParams}
                onToggleOverlay={onToggleOverlay}
                onToggleDrawingsLocked={onToggleDrawingsLocked}
                onToggleDrawingsHidden={onToggleDrawingsHidden}
                onDeleteDrawing={onDeleteDrawing}
                onClearDrawings={onClearDrawings}
                onOpenStudio={onOpenStudio}
              />
            )}

            {activeTab === "intel" && (
              <RightDockIntelPanel
                venue={activeTile?.venue ?? "hyperliquid"}
                symbol={activeTile?.symbol ?? "BTC"}
                onSelectSymbol={onSelectSymbol}
                onOpenNews={onOpenNews}
              />
            )}

            {activeTab === "studio" && (
              <RightDockStudioPreviewPanel
                symbol={activeTile?.symbol ?? "BTC"}
                activeIndicators={activeIndicators}
                labScripts={labScripts}
                onToggleIndicator={onToggleIndicator}
                onOpenStrategies={onOpenStrategies}
                onOpenJournal={onOpenJournal}
              />
            )}

            {activeTab === "settings" && (
              <RightDockSettingsPanel
                wsStore={wsStore}
                layout={layout}
                layoutPreset={layoutPreset}
                freeform={freeform}
                terminalTemplate={terminalTemplate}
                syncCrosshair={syncCrosshair}
                syncSymbol={syncSymbol}
                syncInterval={syncInterval}
                linkGroup={linkGroup}
                onSetLayout={onSetLayout}
                onSetLayoutPreset={onSetLayoutPreset}
                onSetFreeform={onSetFreeform}
                onSelectTerminalTemplate={onSelectTerminalTemplate}
                onToggleCrosshair={onToggleCrosshair}
                onToggleSyncSymbol={onToggleSyncSymbol}
                onToggleSyncInterval={onToggleSyncInterval}
                onSetLinkGroup={onSetLinkGroup}
                onApplyTemplate={onApplyTemplate}
                onOpenDataApis={onOpenDataApis}
              />
            )}
          </div>
        </div>
      )}

      <nav
        className="trd-right-strip"
        data-testid="trade-right-strip"
        aria-label={t("Right toolbar")}
      >
        <button
          type="button"
          className="icon-button trd-right-strip-btn"
          data-testid="right-dock-collapse-btn"
          aria-label={
            open ? t("Collapse right panel") : t("Expand right panel")
          }
          aria-expanded={open}
          title={open ? t("Collapse right panel") : t("Expand right panel")}
          onClick={onToggleOpen}
        >
          {open ? (
            <PanelRightClose size={15} aria-hidden="true" />
          ) : (
            <PanelRightOpen size={15} aria-hidden="true" />
          )}
        </button>
        <span className="trd-right-strip-sep" aria-hidden="true" />
        {RIGHT_STRIP_ITEMS.map(({ id, label, Icon }) => {
          const isSelected = open && activeTab === id;
          const displayLabel = t(labelForStrip(id, label));
          return (
            <button
              key={id}
              type="button"
              className={`icon-button trd-right-strip-btn ${isSelected ? "is-selected" : ""}`}
              data-testid={`right-dock-tab-${id}`}
              aria-label={displayLabel}
              aria-pressed={isSelected}
              title={displayLabel}
              onClick={() => onSelectTab(id)}
            >
              <Icon size={15} aria-hidden="true" />
              {id === "alerts" && pendingApprovalCount > 0 ? (
                <span
                  className="trd-right-badge-count"
                  data-testid="right-alerts-pending-badge"
                  aria-hidden="true"
                >
                  {pendingApprovalCount > 9 ? "9+" : pendingApprovalCount}
                </span>
              ) : id === "alerts" && activeTaskCount > 0 ? (
                <span className="trd-right-badge-dot" aria-hidden="true" />
              ) : null}
            </button>
          );
        })}
      </nav>
    </aside>
  );
}
