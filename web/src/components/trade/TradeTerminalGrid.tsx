import { lazy, Suspense, useEffect, useMemo, useRef, useState } from "react";
import { CandlestickChart, GripHorizontal, Play } from "../../icons";
import {
  symbolOverlayKey,
  type ChartDrawing,
  type ChartTileConfig,
  type CustomFeedSummary,
  type FreeformPaneId,
  type Instrument,
  type OrderflowTab,
  type PaperOrderPreview,
  type TradeWorkspaceConfig,
  type WatchlistItem,
} from "../../market-data";
import type { IntelEvent } from "../../news";
import type { LabScript } from "../../quantlab-desk";
import type { CrosshairBus, FasedStreamClient } from "../../stream-store";
import type { UniversalTask } from "../../tasks";
import type {
  CreateSolanaTriggerRequest,
  SolanaTrigger,
  TradeAccountOption,
  TradeBot,
  TradeOrderRequest,
  TradePaperAccount,
  TradePaperAccountUpdate,
  TradePaperPosition,
  TradeSnapshot,
} from "../../trade-engine";
import type {
  BatchSwapRequest,
  BatchSwapResponse,
  JupiterSwapQuoteRequest,
  JupiterSwapQuoteResponse,
  SolanaTokenMeta,
  VenueAccountPublic,
  VenueOpenOrder,
  VenuePosition,
  WalletBalanceResult,
  WalletPublic,
  WalletSolanaPnLResponse,
} from "../../wallets";
import { BotAgentWidget } from "./BotAgentWidget";
import { ChartTile } from "./ChartTile";
import type { ChartLineModifyRequest } from "./FasedChartAdapter";
import { OrderExecutionWidget } from "./OrderExecutionWidget";
import { OrderflowPane } from "./OrderflowPane";
import { PositionsWidget } from "./PositionsWidget";
import { WatchlistPanel } from "./WatchlistPanel";

export type ComposerTab = "manual" | "semi_auto" | "bot";

const TradeFreeformDock = lazy(() => import("./TradeFreeformDock"));

export function TradeTerminalGrid({
  t,
  config,
  layoutPreset,
  workspaceId = "default",
  freeform = false,
  freeformResetNonce = 0,
  freeformFocusPane = null,
  onSaveFreeformLayout,
  activeTile,
  visibleTiles,
  enabledExchanges,
  hlNetwork = "mainnet",
  hlInstruments = [],
  activeInstrument = null,
  activeSolanaMeta = null,
  customFeeds = [],
  activeByokProviders = [],
  activeSolanaWalletId = "all",
  swapMarkerRefreshNonce = 0,
  refreshNonce = 0,
  qtyInputRef,
  isZeroState,
  feedsChecking,
  feedsBusy,
  streamClient,
  crosshairBus,
  labScripts,
  paperAccount,
  openPaperPositions,
  trade,
  accounts,
  bots,
  solanaTriggers,
  tradingTasks = [],
  solanaBalance,
  solanaPnL = null,
  allSolanaWallets = [],
  quickSellPreset = null,
  selectedAccountId,
  selectedVenueAccount,
  subAccounts = [],
  selectedVaultAddress = "",
  venueAccounts = [],
  venuePositions,
  venueOrders,
  spotBalances = [],
  intelEvents,
  showEvents,
  onToggleEvents,
  initialSolanaMint,
  prefillPrice,
  prefillSide,
  prefillBracket,
  accountEquityUsd,
  composerTab,
  tradeBusy,
  tradeError,
  tradeNotice,
  agentProfiles,
  onSelectActiveTile,
  onUpdateTile,
  onAddDrawing,
  onUpdateDrawing,
  onUpdateDrawingFull,
  onDeleteDrawing,
  onApplyModifyLine,
  onAddPaperOrder,
  onClearOverlays,
  onLoadWatchlistItem,
  onOpenNewsEvent,
  onCreateTaskFromEvent,
  onToggleFeeds,
  onChangeOrderflowTab,
  onEvaluateTrades,
  onCancelTrade,
  onCancelVenueOrder,
  onCancelAllVenueOrders,
  onUpdateIsolatedMargin,
  onScheduleHyperliquidCancel,
  onCloseVenuePosition,
  onReverseVenuePosition,
  onChangeVaultAddress,
  onSubmitHyperliquidBatch,
  onSubmitHyperliquidTwap,
  onPickPrice,
  onQuickSide,
  onPrefillBracketOrder,
  onNotifyBanner,
  onSelectSolanaChartToken,
  onQuickSellSolanaToken,
  onToggleSolanaTrigger,
  onCancelSolanaTrigger,
  onDeleteSolanaTrigger,
  onClosePaperPosition,
  onReversePaperPosition,
  onUpdatePaperAccount,
  onResetPaperAccount,
  onBotAction,
  onDeleteBot,
  onChangeComposerTab,
  onOpenIndicators,
  onOpenCopilotChat,
  onOpenWorkflowGrid,
  onOpenUploadData,
  onCreateBot,
  onAccountChange,
  onManageWallets,
  onClearJupiterQuote,
  onSubmitTrade,
  onQuoteJupiterSwap,
  onExecuteJupiterSwap,
  onBatchSolanaSwap,
  onCreateSolanaTrigger,
  onUpdateHyperliquidLeverage,
}: {
  t: (key: string) => string;
  config: TradeWorkspaceConfig;
  layoutPreset: "default" | "flipped" | "pro";
  workspaceId?: string;
  freeform?: boolean;
  freeformResetNonce?: number;
  freeformFocusPane?: { id: FreeformPaneId; nonce: number } | null;
  onSaveFreeformLayout?: (layout: Record<string, unknown>) => void;
  activeTile: ChartTileConfig | undefined;
  visibleTiles: ChartTileConfig[];
  enabledExchanges: string[] | null;
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  customFeeds?: CustomFeedSummary[];
  activeByokProviders?: ("birdeye" | "coingecko_pro" | "mobula")[];
  activeSolanaWalletId?: string;
  swapMarkerRefreshNonce?: number;
  refreshNonce?: number;
  qtyInputRef?: React.RefObject<HTMLInputElement | null>;
  isZeroState: boolean;
  feedsChecking: boolean;
  feedsBusy: boolean;
  streamClient?: FasedStreamClient;
  crosshairBus?: CrosshairBus;
  labScripts: LabScript[];
  paperAccount: TradePaperAccount | null;
  openPaperPositions: TradePaperPosition[];
  trade: TradeSnapshot | null;
  accounts: TradeAccountOption[];
  bots: TradeBot[];
  solanaTriggers: SolanaTrigger[];
  tradingTasks?: UniversalTask[];
  solanaBalance: WalletBalanceResult | null;
  solanaPnL?: WalletSolanaPnLResponse | null;
  allSolanaWallets?: WalletPublic[];
  quickSellPreset?: { mint: string; pct: number; nonce: number } | null;
  selectedAccountId: string;
  selectedVenueAccount: VenueAccountPublic | null | undefined;
  subAccounts?: import("../../wallets").HyperliquidSubAccountSummary[];
  selectedVaultAddress?: string;
  venueAccounts?: VenueAccountPublic[];
  venuePositions: VenuePosition[];
  venueOrders: VenueOpenOrder[];
  spotBalances?: import("../../wallets").HyperliquidSpotBalance[];
  intelEvents: IntelEvent[];
  showEvents: boolean;
  onToggleEvents?: () => void;
  initialSolanaMint: string;
  prefillPrice: { price: number; side?: "buy" | "sell"; nonce: number } | null;
  prefillSide: { side: "buy" | "sell"; nonce: number } | null;
  prefillBracket?: {
    side: "buy" | "sell";
    entry: number;
    stop: number;
    target: number;
    quantity: number;
    nonce: number;
  } | null;
  accountEquityUsd?: number;
  composerTab: ComposerTab;
  tradeBusy: boolean;
  tradeError: string;
  tradeNotice: string;
  agentProfiles: { id: string; name: string }[];
  onSelectActiveTile: (tileId: string) => void;
  onUpdateTile: (next: ChartTileConfig) => void;
  onAddDrawing: (tile: ChartTileConfig, d: ChartDrawing) => void;
  onUpdateDrawing?: (
    tile: ChartTileConfig,
    drawingId: string,
    newPrice: number,
  ) => void;
  onUpdateDrawingFull?: (tile: ChartTileConfig, drawing: ChartDrawing) => void;
  onDeleteDrawing?: (tile: ChartTileConfig, drawingId: string) => void;
  onApplyModifyLine?: (req: ChartLineModifyRequest) => Promise<void> | void;
  onAddPaperOrder: (tile: ChartTileConfig, o: PaperOrderPreview) => void;
  onClearOverlays: (tile: ChartTileConfig) => void;
  onLoadWatchlistItem: (item: WatchlistItem) => void;
  onOpenNewsEvent: (eventId: string) => void;
  onCreateTaskFromEvent: (ev: IntelEvent) => void;
  onToggleFeeds: (enable: boolean) => void;
  onChangeOrderflowTab: (tab: OrderflowTab) => void;
  onEvaluateTrades: () => void;
  onCancelTrade: (plId: string) => void;
  onCancelVenueOrder: (acctId: string, ordId: string, sym: string) => void;
  onCancelAllVenueOrders?: () => Promise<void> | void;
  onUpdateIsolatedMargin?: (
    pos: VenuePosition,
    deltaUsd: number,
  ) => Promise<void> | void;
  onScheduleHyperliquidCancel?: (delaySec: number) => Promise<void> | void;
  onCloseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onReverseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onChangeVaultAddress?: (vaultAddress: string) => void;
  onSubmitHyperliquidBatch?: (req: {
    grouping?: "na" | "normalTpsl" | "positionTpsl";
    vaultAddress?: string;
    orders: Array<{
      symbol: string;
      side: "buy" | "sell";
      quantity: number;
      price?: number;
      orderType?: string;
      leverage?: number;
      marginMode?: "isolated" | "cross";
      reduceOnly?: boolean;
      timeInForce?: string;
    }>;
  }) => Promise<void> | void;
  onSubmitHyperliquidTwap?: (req: {
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    minutes: number;
    randomize?: boolean;
    reduceOnly?: boolean;
    leverage?: number;
    marginMode?: "isolated" | "cross";
    vaultAddress?: string;
  }) => Promise<void> | void;
  onPickPrice: (price: number, side?: "buy" | "sell") => void;
  onQuickSide?: (side: "buy" | "sell", price?: number) => void;
  onPrefillBracketOrder?: (req: {
    side: "buy" | "sell";
    entry: number;
    stop: number;
    target: number;
    quantity: number;
  }) => void;
  onNotifyBanner?: (msg: string) => void;
  onSelectSolanaChartToken?: (mint: string, symbol?: string) => void;
  onQuickSellSolanaToken?: (mint: string, pct: number) => void;
  onToggleSolanaTrigger: (id: string, status: "active" | "paused") => void;
  onCancelSolanaTrigger: (id: string) => void;
  onDeleteSolanaTrigger: (id: string) => void;
  onClosePaperPosition: (posId: string, quantity?: number) => void;
  onReversePaperPosition: (posId: string) => void;
  onUpdatePaperAccount?: (upd: TradePaperAccountUpdate) => Promise<void>;
  onResetPaperAccount?: (initialCapitalUsd?: number) => Promise<void>;
  onBotAction: (id: string, action: "start" | "pause" | "stop") => void;
  onDeleteBot: (id: string) => void;
  onChangeComposerTab: (tab: ComposerTab) => void;
  onOpenIndicators?: () => void;
  onOpenCopilotChat?: (title: string, prompt: string) => void;
  onOpenWorkflowGrid?: () => void;
  onOpenUploadData?: (target: {
    venue: string;
    symbol: string;
    interval: string;
  }) => void;
  onCreateBot: (req: {
    name: string;
    kind: "fasedscript" | "ai_agent";
    accountId: string;
    venue: string;
    symbol: string;
    interval: string;
    scriptId?: string;
    agentId?: string;
    maxNotionalUsd: number;
  }) => void;
  onAccountChange: (nextId: string) => void;
  onManageWallets: () => void;
  onClearJupiterQuote: () => void;
  onSubmitTrade: (req: TradeOrderRequest) => void;
  onQuoteJupiterSwap: (
    req: JupiterSwapQuoteRequest,
  ) => Promise<JupiterSwapQuoteResponse | null>;
  onExecuteJupiterSwap: (req: JupiterSwapQuoteRequest) => void;
  onBatchSolanaSwap?: (
    req: BatchSwapRequest,
  ) => Promise<BatchSwapResponse | null>;
  onCreateSolanaTrigger: (req: CreateSolanaTriggerRequest) => Promise<void>;
  onUpdateHyperliquidLeverage?: (req: {
    symbol: string;
    leverage: number;
    marginMode: "isolated" | "cross";
  }) => Promise<void>;
}) {
  const CHART_HEIGHT_STORAGE_KEY = "fased.trade.chartHeightPx.v1";

  function loadInitialChartHeight(): number | null {
    if (typeof window === "undefined") return null;
    try {
      const raw = window.localStorage.getItem(CHART_HEIGHT_STORAGE_KEY);
      if (!raw) return null;
      const n = Number(raw);
      return Number.isFinite(n) && n >= 220 && n <= 1200 ? n : null;
    } catch {
      return null;
    }
  }

  const [proRailTab, setProRailTab] = useState<"orderflow" | "watchlist">(
    "orderflow",
  );
  const [expandedTileId, setExpandedTileId] = useState<string | null>(null);
  const [chartHeightPx, setChartHeightPx] = useState<number | null>(() =>
    loadInitialChartHeight(),
  );
  const splitterRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (
      expandedTileId &&
      !visibleTiles.some((tItem) => tItem.id === expandedTileId)
    ) {
      setExpandedTileId(null);
    }
  }, [expandedTileId, visibleTiles]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (e.altKey && e.key === "Enter" && activeTile) {
        e.preventDefault();
        setExpandedTileId((cur) =>
          cur === activeTile.id ? null : activeTile.id,
        );
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [activeTile]);

  function startSplitterDrag(e: React.PointerEvent<HTMLDivElement>) {
    if (e.button !== 0 || typeof window === "undefined") return;
    const el = splitterRef.current;
    const gridEl = el?.previousElementSibling as HTMLElement | null;
    const startH =
      chartHeightPx ?? (gridEl ? gridEl.getBoundingClientRect().height : 360);
    const startY = e.clientY;
    const maxH = Math.max(760, window.innerHeight - 180);
    let latestH = startH;

    const onMove = (mv: PointerEvent) => {
      latestH = Math.round(
        Math.max(240, Math.min(maxH, startH + (mv.clientY - startY))),
      );
      setChartHeightPx(latestH);
    };
    const onUp = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("pointercancel", onUp);
      try {
        window.localStorage.setItem(CHART_HEIGHT_STORAGE_KEY, String(latestH));
      } catch {
        /* ignore */
      }
    };
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onUp);
    e.preventDefault();
  }

  const isMiniGrid = visibleTiles.length > 4;

  const chartTilesNode = (
    <div
      className={`trade-grid layout-${config.layout} ${expandedTileId ? "is-solo" : ""}`}
      data-testid="trade-chart-grid"
    >
      {visibleTiles.map((tile) => {
        const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
        const tileDrawings = config.drawingsBySymbol?.[ovKey] ?? tile.drawings;
        const tileOrders =
          config.paperOrdersBySymbol?.[ovKey] ?? tile.paperOrders;
        const tileExpanded = expandedTileId === tile.id;
        const tileSoloHidden = Boolean(
          expandedTileId && expandedTileId !== tile.id,
        );
        return (
          <ChartTile
            key={tile.id}
            tile={tile}
            active={tile.id === activeTile?.id}
            isExpanded={tileExpanded}
            isMini={isMiniGrid && !tileExpanded}
            isSoloHidden={tileSoloHidden}
            showSymbolPicker={config.layout !== "1x1"}
            enabledVenues={enabledExchanges ?? undefined}
            hlNetwork={hlNetwork}
            hlInstruments={hlInstruments}
            solanaBalance={solanaBalance}
            customFeeds={customFeeds}
            activeByokProviders={activeByokProviders}
            activeSolanaWalletId={activeSolanaWalletId}
            drawings={tileDrawings}
            paperOrders={tileOrders}
            streamClient={streamClient}
            crosshairBus={crosshairBus}
            syncCrosshair={config.syncCrosshair}
            labScripts={labScripts}
            paperPositions={openPaperPositions}
            tradePlans={trade?.plans ?? []}
            venuePositions={venuePositions}
            venueOrders={venueOrders}
            solanaTriggers={solanaTriggers}
            tradingTasks={tradingTasks}
            intelEvents={intelEvents}
            showEvents={showEvents}
            onToggleEvents={onToggleEvents}
            swapMarkerRefreshNonce={swapMarkerRefreshNonce}
            refreshNonce={refreshNonce}
            onSelect={() => onSelectActiveTile(tile.id)}
            onToggleExpand={() =>
              setExpandedTileId((cur) => (cur === tile.id ? null : tile.id))
            }
            onChangeTile={onUpdateTile}
            onAddDrawing={(d) => onAddDrawing(tile, d)}
            onUpdateDrawing={(dId, newPrice) =>
              onUpdateDrawing?.(tile, dId, newPrice)
            }
            onUpdateDrawingFull={(d) => onUpdateDrawingFull?.(tile, d)}
            onDeleteDrawing={(dId) => onDeleteDrawing?.(tile, dId)}
            onApplyModifyLine={onApplyModifyLine}
            onAddPaperOrder={(o) => onAddPaperOrder(tile, o)}
            onPickPrice={(p) => onPickPrice(p)}
            onQuickSide={onQuickSide}
            onPrefillBracketOrder={onPrefillBracketOrder}
            onNotifyBanner={onNotifyBanner}
            accountEquityUsd={accountEquityUsd}
            onCloseVenuePosition={onCloseVenuePosition}
            onReverseVenuePosition={onReverseVenuePosition}
            onClosePaperPosition={(posId) => onClosePaperPosition(posId)}
            onClearOverlays={() => onClearOverlays(tile)}
            onOpenIndicators={onOpenIndicators}
            onOpenCopilotChat={onOpenCopilotChat}
            onOpenNewsEvent={onOpenNewsEvent}
            onCreateTaskFromEvent={onCreateTaskFromEvent}
            onOpenWorkflowGrid={onOpenWorkflowGrid}
            onOpenUploadData={onOpenUploadData}
          />
        );
      })}
    </div>
  );

  const positionsNode = (
    <div className="trd-dock-card">
      <PositionsWidget
        venue={activeTile?.venue}
        symbol={activeTile?.symbol}
        interval={activeTile?.interval}
        trade={trade}
        paperPositions={openPaperPositions}
        bots={bots}
        solanaTriggers={solanaTriggers}
        solanaBalance={solanaBalance}
        solanaPnL={solanaPnL}
        selectedVenueAccount={selectedVenueAccount ?? undefined}
        venuePositions={venuePositions}
        venueOrders={venueOrders}
        spotBalances={spotBalances}
        orderflowTab={config.orderflowTab}
        enabledVenues={enabledExchanges ?? undefined}
        hlNetwork={hlNetwork}
        hlInstruments={hlInstruments}
        streamClient={streamClient}
        crosshairBus={crosshairBus}
        syncCrosshair={config.syncCrosshair}
        tradeBusy={tradeBusy}
        onChangeOrderflowTab={onChangeOrderflowTab}
        onSelectWatchlistItem={onLoadWatchlistItem}
        onEvaluateTrades={onEvaluateTrades}
        onCancelTrade={onCancelTrade}
        onCancelVenueOrder={onCancelVenueOrder}
        onCancelAllVenueOrders={onCancelAllVenueOrders}
        onUpdateIsolatedMargin={onUpdateIsolatedMargin}
        onScheduleHyperliquidCancel={onScheduleHyperliquidCancel}
        onPickPrice={onPickPrice}
        onToggleSolanaTrigger={onToggleSolanaTrigger}
        onCancelSolanaTrigger={onCancelSolanaTrigger}
        onDeleteSolanaTrigger={onDeleteSolanaTrigger}
        onQuickSellSolanaToken={onQuickSellSolanaToken}
        onSelectSolanaChartToken={onSelectSolanaChartToken}
        onClosePaperPosition={onClosePaperPosition}
        onReversePaperPosition={onReversePaperPosition}
        onCloseVenuePosition={onCloseVenuePosition}
        onReverseVenuePosition={onReverseVenuePosition}
        onBotAction={onBotAction}
        onDeleteBot={onDeleteBot}
        onOpenBotComposer={() => onChangeComposerTab("bot")}
      />
    </div>
  );

  const composerNode = activeTile ? (
    <div className="trd-composer-shell">
      <div className="trd-composer-tabs">
        <div className="wt-tabs-underline trd-tabs-flush" role="tablist">
          {(
            [
              { id: "manual", label: "Manual" },
              { id: "semi_auto", label: "Semi-Auto" },
              { id: "bot", label: "Bot" },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={composerTab === tab.id}
              className={composerTab === tab.id ? "is-selected" : ""}
              onClick={() => onChangeComposerTab(tab.id)}
            >
              {t(tab.label)}
            </button>
          ))}
        </div>
      </div>

      {composerTab === "bot" ? (
        <BotAgentWidget
          venue={activeTile.venue}
          symbol={activeTile.symbol}
          interval={activeTile.interval}
          scripts={labScripts}
          bots={bots}
          accounts={accounts}
          agentProfiles={agentProfiles}
          busy={tradeBusy}
          compactComposer={true}
          onCreateBot={onCreateBot}
        />
      ) : (
        <OrderExecutionWidget
          venue={activeTile.venue}
          symbol={activeTile.symbol}
          interval={activeTile.interval}
          activeInstrument={activeInstrument}
          activeSolanaMeta={activeSolanaMeta}
          hlInstruments={hlInstruments}
          trade={trade}
          paperAccount={paperAccount}
          accounts={accounts}
          selectedAccountId={selectedAccountId}
          selectedVenueAccount={selectedVenueAccount ?? undefined}
          subAccounts={subAccounts}
          selectedVaultAddress={selectedVaultAddress}
          onChangeVaultAddress={onChangeVaultAddress}
          venueAccounts={venueAccounts}
          solanaBalance={solanaBalance}
          allSolanaWallets={allSolanaWallets}
          quickSellPreset={quickSellPreset}
          initialSolanaMint={initialSolanaMint}
          prefillPrice={prefillPrice}
          prefillSide={prefillSide}
          prefillBracket={prefillBracket}
          qtyInputRef={qtyInputRef}
          onAccountChange={onAccountChange}
          onManageWallets={onManageWallets}
          onSelectSolanaChartToken={onSelectSolanaChartToken}
          busy={tradeBusy}
          error={tradeError}
          notice={tradeNotice}
          initialMode={composerTab}
          onClearJupiterQuote={onClearJupiterQuote}
          onSubmitTrade={onSubmitTrade}
          onQuoteJupiterSwap={onQuoteJupiterSwap}
          onExecuteJupiterSwap={onExecuteJupiterSwap}
          onBatchSolanaSwap={onBatchSolanaSwap}
          onCreateSolanaTrigger={onCreateSolanaTrigger}
          onUpdateHyperliquidLeverage={onUpdateHyperliquidLeverage}
          onSubmitHyperliquidBatch={onSubmitHyperliquidBatch}
          onSubmitHyperliquidTwap={onSubmitHyperliquidTwap}
          onUpdatePaperAccount={onUpdatePaperAccount}
          onResetPaperAccount={onResetPaperAccount}
        />
      )}
    </div>
  ) : null;

  const orderflowNode = activeTile ? (
    <OrderflowPane
      venue={activeTile.venue}
      hlNetwork={hlNetwork}
      symbol={activeTile.symbol}
      interval={activeTile.interval}
      tab={config.orderflowTab}
      streamClient={streamClient}
      crosshairBus={crosshairBus}
      syncCrosshair={config.syncCrosshair}
      onChangeTab={onChangeOrderflowTab}
      onPickPrice={onPickPrice}
      onSelectSymbol={(v, sym) =>
        onLoadWatchlistItem({ venue: v, symbol: sym })
      }
    />
  ) : null;

  const watchlistNode = activeTile ? (
    <WatchlistPanel
      activeVenue={activeTile.venue}
      activeSymbol={activeTile.symbol}
      enabledVenues={enabledExchanges ?? undefined}
      hlInstruments={hlInstruments}
      onSelectItem={onLoadWatchlistItem}
    />
  ) : null;

  const freeformTitles = useMemo<Record<FreeformPaneId, string>>(
    () => ({
      chart: activeTile ? `${t("Chart")} · ${activeTile.symbol}` : t("Chart"),
      ticket: t("Order Ticket"),
      positions: t("Positions"),
      orderflow: t("Book & Tape"),
      watchlist: t("Watchlist"),
    }),
    [activeTile, t],
  );

  if (freeform && !isZeroState && !feedsChecking) {
    return (
      <div className="trd-workspace-frame">
        <Suspense
          fallback={
            <div className="trd-zero-state">
              <span className="subtle">{t("Loading")}</span>
            </div>
          }
        >
          <TradeFreeformDock
            key={workspaceId}
            workspaceId={workspaceId}
            titles={freeformTitles}
            savedLayout={config.freeformLayout}
            resetNonce={freeformResetNonce}
            focusPaneReq={freeformFocusPane}
            onSaveLayout={(layout) => onSaveFreeformLayout?.(layout)}
            panes={{
              chart: chartTilesNode,
              ticket: composerNode,
              positions: positionsNode,
              orderflow: orderflowNode,
              watchlist: watchlistNode,
            }}
          />
        </Suspense>
      </div>
    );
  }

  return (
    <div className="trd-workspace-frame">
      <div className="trd-grid">
        <div
          className={`trd-center ${expandedTileId ? "is-chart-expanded" : ""}`}
          style={
            chartHeightPx && !expandedTileId
              ? { ["--trd-chart-height" as string]: `${chartHeightPx}px` }
              : undefined
          }
        >
          {isZeroState ? (
            <div className="trd-zero-state" data-testid="trade-zero-feeds">
              <CandlestickChart size={28} aria-hidden="true" />
              <h2>{t("No market data feeds enabled")}</h2>
              <button
                type="button"
                className="wt-btn-rose trd-zero-cta"
                data-testid="trade-zero-start-feeds"
                disabled={feedsBusy}
                onClick={() => onToggleFeeds(true)}
              >
                <Play size={14} aria-hidden="true" />
                <span>{t("Start Feeds")}</span>
              </button>
            </div>
          ) : feedsChecking ? (
            <div className="trd-zero-state">
              <span className="subtle">{t("Loading")}</span>
            </div>
          ) : (
            chartTilesNode
          )}

          {!isZeroState && !feedsChecking && !expandedTileId && (
            <div
              ref={splitterRef}
              className="trd-chart-splitter"
              role="separator"
              aria-orientation="horizontal"
              aria-label={t("Resize chart")}
              data-testid="trade-chart-splitter"
              onPointerDown={startSplitterDrag}
              onDoubleClick={() => {
                setChartHeightPx(null);
                try {
                  window.localStorage.removeItem(CHART_HEIGHT_STORAGE_KEY);
                } catch {
                  /* ignore */
                }
              }}
            >
              <GripHorizontal size={12} aria-hidden="true" />
            </div>
          )}

          {!expandedTileId && positionsNode}
        </div>

        {layoutPreset === "pro" && activeTile && (
          <aside
            className="trd-pro-rail"
            data-testid="trade-pro-rail"
            aria-label={t("Orderflow & Watchlist")}
          >
            <div className="trd-pro-rail-head">
              <div className="wt-tabs-underline trd-tabs-flush" role="tablist">
                <button
                  type="button"
                  role="tab"
                  aria-selected={proRailTab === "orderflow"}
                  className={proRailTab === "orderflow" ? "is-selected" : ""}
                  onClick={() => setProRailTab("orderflow")}
                >
                  {t("Book & Tape")}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={proRailTab === "watchlist"}
                  className={proRailTab === "watchlist" ? "is-selected" : ""}
                  onClick={() => setProRailTab("watchlist")}
                >
                  {t("Watchlist")}
                </button>
              </div>
            </div>
            <div className="trd-pro-rail-body">
              {proRailTab === "orderflow" ? orderflowNode : watchlistNode}
            </div>
          </aside>
        )}

        <aside className="trd-composer">{composerNode}</aside>
      </div>
    </div>
  );
}
