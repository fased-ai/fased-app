import {
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { ChartAiRangeSelection } from "./chart-drawings-primitive";
import type {
  ChartCopilotPendingQuery,
  ChartCopilotTelemetryPacket,
} from "./chart-copilot";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import { CandlestickChart, Play } from "../../icons";
import {
  symbolOverlayKey,
  type Candle,
  type ChartDrawing,
  type ChartTileConfig,
  type ChartTileOverlays,
  type CustomFeedSummary,
  type FreeformPaneId,
  type Instrument,
  type OrderflowTab,
  type PaperOrderPreview,
  type TradeLayoutMode,
  type TradeLinkGroup,
  type TradeTerminalTemplateId,
  type TradeWorkspaceConfig,
  type WatchlistItem,
} from "../../market-data";
import type { IntelEvent } from "../../news";
import type {
  JournalEntry,
  LabScript,
  ScriptSignalMarker,
} from "../../quantlab-desk";
import type { CrosshairBus, FasedStreamClient } from "../../stream-store";
import type { UniversalTask } from "../../tasks";
import type { TradeWorkspaceStore } from "../../trade-workspaces";
import type {
  CreateSolanaTriggerRequest,
  OptimisticTradeOrder,
  SolanaTrigger,
  TradeAccountOption,
  TradeOrderRequest,
  TradePaperAccount,
  TradePaperAccountUpdate,
  TradePaperPosition,
  TradeSnapshot,
} from "../../trade-engine";
import type {
  BatchSwapRequest,
  BatchSwapResponse,
  HyperliquidTwapSliceFill,
  JupiterSwapQuoteRequest,
  JupiterSwapQuoteResponse,
  SolanaTokenMeta,
  SolanaTokenSecurityAudit,
  VenueAccountPublic,
  VenueHistoricalOrder,
  VenueOpenOrder,
  VenuePosition,
  VenueUserFill,
  VenueUserFunding,
  WalletBalanceResult,
  WalletPublic,
  WalletSolanaPnLResponse,
} from "../../wallets";
import { ChartTile } from "./ChartTile";
import type {
  ChartLineModifyRequest,
  JournalReplayOverlayTrade,
} from "./FasedChartAdapter";
import type { AgentV2ImageAttachment } from "../../agents-v2";
import { OrderExecutionWidget } from "./OrderExecutionWidget";
import { OrderflowPane } from "./OrderflowPane";
import { PositionsWidget, type BottomDockTab } from "./PositionsWidget";
import { type RightDockTab } from "./pr5c2-helpers";
import { TradeRightDock } from "./TradeRightDock";
import {
  RightDockAlertsPanel,
  RightDockIntelPanel,
  RightDockObjectsPanel,
  RightDockStudioPreviewPanel,
} from "./TradeRightDockPanels";
import { WatchlistPanel } from "./WatchlistPanel";
import { TradeFreeformDock } from "./TradeFreeformDock";

const TradeNewsBridgePane = lazyWithRetry(() =>
  import("./TradeNewsBridgePane").then((m) => ({
    default: m.TradeNewsBridgePane,
  })),
);
const ChartCopilotPanel = lazyWithRetry(() =>
  import("./ChartCopilotPanel").then((m) => ({ default: m.ChartCopilotPanel })),
);

export function TradeTerminalGrid({
  t,
  config,
  layoutPreset,
  workspaceId = "default",
  freeform = false,
  terminalTemplate = "compact",
  freeformResetNonce = 0,
  freeformFocusPane = null,
  onSaveFreeformLayout,
  onAddFreeformChartTile,
  onRemoveFreeformChartTile,
  onOpenAddPane,
  onResetFreeform,
  onSelectTerminalTemplate,
  deribitEnabled = true,
  onEnableDeribit,
  onReplayJournalEntry,
  popoutPane = null,
  popoutTileId = null,
  activeTile,
  visibleTiles,
  enabledExchanges,
  hlNetwork = "mainnet",
  hlInstruments = [],
  activeInstrument = null,
  activeSolanaMeta = null,
  activeSolanaAudit = null,
  solanaAuditBusy = false,
  onRefreshSolanaAudit,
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
  solanaTriggers,
  tradingTasks = [],
  tasksPulseNonce = 0,
  pendingApprovalCount = 0,
  solanaBalance,
  solanaPnL = null,
  solanaFills = [],
  allSolanaWallets = [],
  quickSellPreset = null,
  selectedAccountId,
  selectedVenueAccount,
  subAccounts = [],
  selectedVaultAddress = "",
  venueAccounts = [],
  venuePositions,
  venueOrders,
  venueOrderHistory = [],
  spotBalances = [],
  venueFills = [],
  venueFunding = [],
  venueTwapFills = [],
  venueTwapStates = [],
  dmsExpiresAtMs = 0,
  onOpenHlFunding,
  intelEvents,
  showEvents,
  onToggleEvents,
  initialSolanaMint,
  prefillPrice,
  prefillSide,
  prefillBracket,
  accountEquityUsd,
  rightDockTab,
  rightDockOpen,
  wsStore,
  tradeBusy,
  submittingOrder = false,
  optimisticOrders = [],
  pendingCancelIds,
  onSelectActiveTile,
  onUpdateTile,
  onAddDrawing,
  onUpdateDrawing,
  onUpdateDrawingFull,
  onDeleteDrawing,
  onUndoDrawing,
  onRedoDrawing,
  drawingHistoryTick,
  canUndoDrawing,
  canRedoDrawing,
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
  onModifyVenueOrder,
  onCancelAllOrders,
  onCancelAllVenueOrders,
  onBottomDockTabChange,
  onUpdateIsolatedMargin,
  onScheduleHyperliquidCancel,
  onEditPositionTPSL,
  onCancelTwapOrder,
  onCloseVenuePosition,
  onReverseVenuePosition,
  onLimitPartialClose,
  onChangeVaultAddress,
  onSubmitHyperliquidBatch,
  onSubmitHyperliquidTwap,
  onPickPrice,
  onQuickSide,
  onPrefillBracketOrder,
  onNotifyBanner,
  backtestOverlay = null,
  onClearBacktestOverlay,
  journalReplayOverlay = null,
  onClearJournalReplayOverlay,
  onSelectSolanaChartToken,
  onQuickSellSolanaToken,
  onInstantSellSolanaToken,
  onToggleSolanaTrigger,
  onCancelSolanaTrigger,
  onDeleteSolanaTrigger,
  onReconcileSolanaTriggers,
  onClosePaperPosition,
  onReversePaperPosition,
  onUpdatePaperAccount,
  onResetPaperAccount,
  onBotAction,
  onDeleteBot,
  onSelectRightDockTab,
  onToggleRightDockOpen,
  onSetLayout,
  onSetLayoutPreset,
  onSetFreeform,
  onToggleCrosshair,
  onToggleSyncSymbol,
  onToggleSyncInterval,
  onSetLinkGroup,
  onApplyTemplate,
  onOpenDataApis,
  mainnetLiveEnabled = null,
  mainnetLiveForbidden = false,
  onEnableWalletLive,
  onRefreshTasks,
  onOpenTasksWorkspace,
  onOpenIndicators,
  onOpenStrategies,
  onOpenJournal,
  onOpenNews,
  onOpenCopilotChat,
  onAddOrFocusPane,
  onOpenWorkflowGrid,
  onOpenUploadData,
  onAccountChange,
  onManageWallets,
  onClearJupiterQuote,
  onSubmitTrade,
  onQuoteJupiterSwap,
  onExecuteJupiterSwap,
  onBatchSolanaSwap,
  onCreateSolanaTrigger,
  onUpdateHyperliquidLeverage,
  onApproveBuilderFee,
  onChangeLighterTier,
  onApproveLighterIntegrator,
}: {
  t: (key: string) => string;
  config: TradeWorkspaceConfig;
  layoutPreset: "default" | "flipped" | "pro";
  workspaceId?: string;
  freeform?: boolean;
  terminalTemplate?: TradeTerminalTemplateId;
  freeformResetNonce?: number;
  freeformFocusPane?: { id: FreeformPaneId; nonce: number } | null;
  onSaveFreeformLayout?: (layout: Record<string, unknown>) => void;
  onAddFreeformChartTile?: () => string | null;
  onRemoveFreeformChartTile?: (tileId: string) => void;
  onOpenAddPane?: () => void;
  onResetFreeform?: () => void;
  onSelectTerminalTemplate?: (tpl: TradeTerminalTemplateId) => void;
  deribitEnabled?: boolean;
  onEnableDeribit?: () => void;
  onReplayJournalEntry?: (entry: JournalEntry) => void;
  popoutPane?: FreeformPaneId | null;
  popoutTileId?: string | null;
  activeTile: ChartTileConfig | undefined;
  visibleTiles: ChartTileConfig[];
  enabledExchanges: string[] | null;
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  activeSolanaAudit?: SolanaTokenSecurityAudit | null;
  solanaAuditBusy?: boolean;
  onRefreshSolanaAudit?: () => Promise<void> | void;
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
  solanaTriggers: SolanaTrigger[];
  tradingTasks?: UniversalTask[];
  tasksPulseNonce?: number;
  pendingApprovalCount?: number;
  solanaBalance: WalletBalanceResult | null;
  solanaPnL?: WalletSolanaPnLResponse | null;
  solanaFills?: Array<{
    id: string;
    time: number;
    symbol: string;
    mint?: string;
    side: string;
    amountHuman: string;
    priceUsd?: number;
    feeUsd?: number;
    status: string;
    txSignature?: string;
  }>;
  allSolanaWallets?: WalletPublic[];
  quickSellPreset?: { mint: string; pct: number; nonce: number } | null;
  selectedAccountId: string;
  selectedVenueAccount: VenueAccountPublic | null | undefined;
  subAccounts?: import("../../wallets").HyperliquidSubAccountSummary[];
  selectedVaultAddress?: string;
  venueAccounts?: VenueAccountPublic[];
  venuePositions: VenuePosition[];
  venueOrders: VenueOpenOrder[];
  venueOrderHistory?: VenueHistoricalOrder[];
  spotBalances?: import("../../wallets").HyperliquidSpotBalance[];
  venueFills?: VenueUserFill[];
  venueFunding?: VenueUserFunding[];
  venueTwapFills?: HyperliquidTwapSliceFill[];
  venueTwapStates?: import("../../wallets").HyperliquidTwapState[];
  dmsExpiresAtMs?: number;
  onOpenHlFunding?: (tab: "transfer" | "deposit" | "withdraw") => void;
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
  rightDockTab: RightDockTab;
  rightDockOpen: boolean;
  wsStore: TradeWorkspaceStore;
  tradeBusy: boolean;
  submittingOrder?: boolean;
  optimisticOrders?: OptimisticTradeOrder[];
  pendingCancelIds?: ReadonlySet<string>;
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
  onUndoDrawing?: (tile: ChartTileConfig) => void;
  onRedoDrawing?: (tile: ChartTileConfig) => void;
  drawingHistoryTick?: number;
  canUndoDrawing?: (tile: ChartTileConfig) => boolean;
  canRedoDrawing?: (tile: ChartTileConfig) => boolean;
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
  onModifyVenueOrder?: (
    order: VenueOpenOrder,
    nextPrice: number,
    nextSize: number,
  ) => Promise<void> | void;
  onCancelAllOrders?: () => Promise<void> | void;
  onCancelAllVenueOrders?: () => Promise<void> | void;
  onBottomDockTabChange?: (tab: BottomDockTab) => void;
  onUpdateIsolatedMargin?: (
    pos: VenuePosition,
    deltaUsd: number,
  ) => Promise<void> | void;
  onScheduleHyperliquidCancel?: (delaySec: number) => Promise<void> | void;
  onEditPositionTPSL?: (pos: {
    source: "paper" | "venue";
    positionId?: string;
    venue: string;
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    tpPrice?: number;
    slPrice?: number;
    leverage?: number;
    marginMode?: "isolated" | "cross";
  }) => Promise<void> | void;
  onCancelTwapOrder?: (twapId: number, symbol: string) => Promise<void> | void;
  onCloseVenuePosition?: (
    pos: VenuePosition,
    quantity?: number,
  ) => Promise<void> | void;
  onReverseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onLimitPartialClose?: (pos: {
    source: "paper" | "venue";
    positionId?: string;
    venue: string;
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    limitPrice: number;
    leverage?: number;
    marginMode?: "isolated" | "cross";
  }) => Promise<void> | void;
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
  backtestOverlay?: {
    scriptId?: string;
    scriptName?: string;
    venue: string;
    symbol: string;
    interval: string;
    trades: import("../../quantlab-desk").TradeFill[];
  } | null;
  onClearBacktestOverlay?: () => void;
  journalReplayOverlay?: JournalReplayOverlayTrade | null;
  onClearJournalReplayOverlay?: () => void;
  onSelectSolanaChartToken?: (mint: string, symbol?: string) => void;
  onQuickSellSolanaToken?: (mint: string, pct: number) => void;
  onInstantSellSolanaToken?: (
    mint: string,
    pct: number,
  ) => Promise<void> | void;
  onToggleSolanaTrigger: (id: string, status: "active" | "paused") => void;
  onCancelSolanaTrigger: (id: string) => void;
  onDeleteSolanaTrigger: (id: string) => void;
  onReconcileSolanaTriggers?: () => Promise<void> | void;
  onClosePaperPosition: (posId: string, quantity?: number) => void;
  onReversePaperPosition: (posId: string) => void;
  onUpdatePaperAccount?: (upd: TradePaperAccountUpdate) => Promise<void>;
  onResetPaperAccount?: (initialCapitalUsd?: number) => Promise<void>;
  onBotAction: (id: string, action: "start" | "pause" | "stop") => void;
  onDeleteBot: (id: string) => void;
  onSelectRightDockTab: (tab: RightDockTab) => void;
  onToggleRightDockOpen: () => void;
  onSetLayout: (layout: TradeLayoutMode) => void;
  onSetLayoutPreset: (preset: "default" | "flipped" | "pro") => void;
  onSetFreeform: (enabled: boolean) => void;
  onToggleCrosshair: () => void;
  onToggleSyncSymbol: () => void;
  onToggleSyncInterval: () => void;
  onSetLinkGroup: (group: TradeLinkGroup) => void;
  onApplyTemplate: (templateId: string) => void;
  onOpenDataApis: () => void;
  mainnetLiveEnabled?: boolean | null;
  mainnetLiveForbidden?: boolean;
  onEnableWalletLive?: () => Promise<void> | void;
  onRefreshTasks: () => void;
  onOpenTasksWorkspace: () => void;
  onOpenIndicators?: () => void;
  onOpenStrategies: () => void;
  onOpenJournal: () => void;
  onOpenNews: () => void;
  onOpenCopilotChat?: (title: string, prompt: string) => void;
  onAddOrFocusPane?: (paneId: FreeformPaneId) => void;
  onOpenWorkflowGrid?: () => void;
  onOpenUploadData?: (target: {
    venue: string;
    symbol: string;
    interval: string;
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
  onApproveBuilderFee?: (acct: VenueAccountPublic) => Promise<void>;
  onChangeLighterTier?: (
    acct: VenueAccountPublic,
    tier: "plus" | "advanced",
  ) => Promise<void>;
  onApproveLighterIntegrator?: (acct: VenueAccountPublic) => Promise<void>;
}) {
  const [proRailTab, setProRailTab] = useState<"orderflow" | "watchlist">(
    "orderflow",
  );
  const [isMobileViewport, setIsMobileViewport] = useState<boolean>(() =>
    typeof window !== "undefined" ? window.innerWidth <= 768 : false,
  );
  useEffect(() => {
    if (typeof window === "undefined") return;
    const mq = window.matchMedia("(max-width: 768px)");
    const sync = () => setIsMobileViewport(mq.matches);
    sync();
    mq.addEventListener("change", sync);
    return () => mq.removeEventListener("change", sync);
  }, []);
  const [expandedTileId, setExpandedTileId] = useState<string | null>(null);
  const [drawingsLocked, setDrawingsLocked] = useState(false);
  const [drawingsHidden, setDrawingsHidden] = useState(false);
  const [replayCutoffTime, setReplayCutoffTime] = useState<number | null>(null);
  const [mobileView, setMobileView] = useState<
    "chart" | "ticket" | "positions" | "flow" | "more"
  >("chart");
  const [activeChartData, setActiveChartData] = useState<{
    tileId: string;
    candles: Candle[];
    signals: ScriptSignalMarker[];
    livePositionSummary?: string;
    replayActive: boolean;
    telemetry?: ChartCopilotTelemetryPacket;
    aiRange?: ChartAiRangeSelection | null;
    captureChartImage?: () => Promise<AgentV2ImageAttachment | null>;
  } | null>(null);
  const [dockedCopilotQuery, setDockedCopilotQuery] =
    useState<ChartCopilotPendingQuery | null>(null);
  const [aiRangeToggleNonce, setAiRangeToggleNonce] = useState(0);
  const activeTileIdRef = useRef(activeTile?.id);
  activeTileIdRef.current = activeTile?.id;
  const handleActiveChartDataChange = useCallback(
    (data: {
      tileId: string;
      candles: Candle[];
      signals: ScriptSignalMarker[];
      livePositionSummary?: string;
      replayActive: boolean;
      telemetry?: ChartCopilotTelemetryPacket;
      aiRange?: ChartAiRangeSelection | null;
      captureChartImage?: () => Promise<AgentV2ImageAttachment | null>;
    }) => {
      if (data.tileId !== activeTileIdRef.current) return;
      setActiveChartData((prev) =>
        prev &&
        prev.tileId === data.tileId &&
        prev.candles === data.candles &&
        prev.signals === data.signals &&
        prev.livePositionSummary === data.livePositionSummary &&
        prev.replayActive === data.replayActive &&
        prev.telemetry?.badgeLabel === data.telemetry?.badgeLabel &&
        prev.telemetry?.hiddenContext === data.telemetry?.hiddenContext &&
        prev.aiRange?.startTime === data.aiRange?.startTime &&
        prev.aiRange?.endTime === data.aiRange?.endTime
          ? prev
          : data,
      );
    },
    [],
  );
  void onBotAction;
  void onDeleteBot;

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

  const isMiniGrid = visibleTiles.length > 4;

  const isPaperAcct = selectedAccountId === "paper";
  const isSolAcct = selectedAccountId.startsWith("@wallet:");
  const isHlAcct = Boolean(selectedVenueAccount);

  const scopedTradePlans = useMemo(() => {
    const raw = trade?.plans ?? [];
    if (isPaperAcct) {
      return raw.filter(
        (pl) => pl.simulated || !pl.accountId || pl.accountId === "paper",
      );
    }
    if (isHlAcct && selectedVenueAccount) {
      const acctId = selectedVenueAccount.id;
      return raw.filter(
        (pl) =>
          !pl.simulated &&
          (!pl.accountId ||
            pl.accountId === selectedAccountId ||
            pl.accountId === `@venue:${acctId}` ||
            pl.accountId === acctId),
      );
    }
    if (isSolAcct) {
      return [];
    }
    return raw;
  }, [
    isHlAcct,
    isPaperAcct,
    isSolAcct,
    selectedAccountId,
    selectedVenueAccount,
    trade?.plans,
  ]);

  const scopedTrade = useMemo(
    () => (trade ? { ...trade, plans: scopedTradePlans } : trade),
    [scopedTradePlans, trade],
  );

  const scopedPaperPositions = isPaperAcct ? openPaperPositions : [];
  const scopedPaperFills = isPaperAcct ? (trade?.paperFills ?? []) : [];
  const scopedVenuePositions = isHlAcct ? venuePositions : [];
  const scopedVenueOrders = isHlAcct ? venueOrders : [];
  const scopedVenueFills = isHlAcct ? venueFills : [];
  const scopedSolanaTriggers = isSolAcct ? solanaTriggers : [];

  const renderSingleChartTile = (
    tile: ChartTileConfig,
    opts?: { mini?: boolean; soloHidden?: boolean; expanded?: boolean },
  ) => {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const tileDrawings = config.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    const tileOrders = config.paperOrdersBySymbol?.[ovKey] ?? tile.paperOrders;
    return (
      <ChartTile
        key={tile.id}
        tile={tile}
        active={tile.id === activeTile?.id}
        isExpanded={opts?.expanded ?? false}
        isMini={opts?.mini ?? false}
        isSoloHidden={opts?.soloHidden ?? false}
        showSymbolPicker={
          config.layout !== "1x1" || freeform || Boolean(popoutPane)
        }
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
        paperPositions={scopedPaperPositions}
        paperFills={scopedPaperFills}
        tradePlans={scopedTradePlans}
        venuePositions={scopedVenuePositions}
        venueOrders={scopedVenueOrders}
        venueFills={scopedVenueFills}
        deribitEnabled={deribitEnabled}
        onEnableDeribit={onEnableDeribit}
        solanaTriggers={scopedSolanaTriggers}
        tradingTasks={tradingTasks}
        intelEvents={intelEvents}
        showEvents={showEvents}
        onToggleEvents={onToggleEvents}
        swapMarkerRefreshNonce={swapMarkerRefreshNonce}
        refreshNonce={refreshNonce}
        onSelect={() => onSelectActiveTile(tile.id)}
        onToggleExpand={
          config.layout !== "1x1"
            ? () =>
                setExpandedTileId((cur) => (cur === tile.id ? null : tile.id))
            : undefined
        }
        onChangeTile={onUpdateTile}
        onAddDrawing={(d) => onAddDrawing(tile, d)}
        onUpdateDrawing={(dId, newPrice) =>
          onUpdateDrawing?.(tile, dId, newPrice)
        }
        onUpdateDrawingFull={(d) => onUpdateDrawingFull?.(tile, d)}
        onDeleteDrawing={(dId) => onDeleteDrawing?.(tile, dId)}
        canUndoDrawing={Boolean(
          (drawingHistoryTick ?? 0) >= 0 && canUndoDrawing?.(tile),
        )}
        canRedoDrawing={Boolean(
          (drawingHistoryTick ?? 0) >= 0 && canRedoDrawing?.(tile),
        )}
        onUndoDrawing={() => onUndoDrawing?.(tile)}
        onRedoDrawing={() => onRedoDrawing?.(tile)}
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
        onReversePaperPosition={(posId) => onReversePaperPosition?.(posId)}
        onEditPositionTPSL={onEditPositionTPSL}
        onCancelTradePlan={onCancelTrade}
        onCancelVenueOrder={
          selectedVenueAccount
            ? (ordId, sym) =>
                onCancelVenueOrder(selectedVenueAccount.id, ordId, sym)
            : undefined
        }
        onCancelSolanaTrigger={onCancelSolanaTrigger}
        onClearOverlays={() => onClearOverlays(tile)}
        onOpenIndicators={onOpenIndicators}
        onOpenCopilot={() => onSelectRightDockTab("copilot")}
        copilotOpenExternal={
          rightDockOpen &&
          rightDockTab === "copilot" &&
          tile.id === activeTile?.id
        }
        onSubmitCopilotQuery={(query) => {
          const dockedInCompact =
            !freeform && rightDockOpen && rightDockTab === "copilot";
          if (dockedInCompact) {
            setDockedCopilotQuery(query);
            return true;
          }
          return false;
        }}
        onDockCopilotToTrade={() => {
          if (freeform && onAddOrFocusPane) {
            onAddOrFocusPane("copilot");
          } else {
            if (!rightDockOpen) onToggleRightDockOpen();
            if (rightDockTab !== "copilot") onSelectRightDockTab("copilot");
          }
        }}
        aiRangeToggleNonce={aiRangeToggleNonce}
        drawingsLocked={drawingsLocked}
        drawingsHidden={drawingsHidden}
        onToggleDrawingsLocked={() => setDrawingsLocked((prev) => !prev)}
        onToggleDrawingsHidden={() => setDrawingsHidden((prev) => !prev)}
        onActiveDataChange={handleActiveChartDataChange}
        onOpenCopilotChat={onOpenCopilotChat}
        onOpenNewsEvent={onOpenNewsEvent}
        onCreateTaskFromEvent={onCreateTaskFromEvent}
        onOpenWorkflowGrid={onOpenWorkflowGrid}
        onOpenUploadData={onOpenUploadData}
        replayCutoffTime={replayCutoffTime}
        onReplayCutoffChange={setReplayCutoffTime}
        backtestOverlay={backtestOverlay}
        onClearBacktestOverlay={onClearBacktestOverlay}
        journalReplayOverlay={journalReplayOverlay}
        onClearJournalReplayOverlay={onClearJournalReplayOverlay}
      />
    );
  };

  const chartTilesNode = (
    <div
      className={`trade-grid layout-${config.layout} ${expandedTileId ? "is-solo" : ""}`}
      data-testid="trade-chart-grid"
    >
      {visibleTiles.map((tile) => {
        const tileExpanded = expandedTileId === tile.id;
        const tileSoloHidden = Boolean(
          expandedTileId && expandedTileId !== tile.id,
        );
        return renderSingleChartTile(tile, {
          expanded: tileExpanded,
          mini: isMiniGrid && !tileExpanded,
          soloHidden: tileSoloHidden,
        });
      })}
    </div>
  );

  const positionsNode = (
    <div className="trd-dock-card">
      <PositionsWidget
        trade={scopedTrade}
        paperAccount={isPaperAcct ? paperAccount : null}
        paperPositions={scopedPaperPositions}
        paperFills={scopedPaperFills}
        paperSpotBalances={isPaperAcct ? (trade?.paperSpotBalances ?? []) : []}
        paperFunding={isPaperAcct ? (trade?.paperFunding ?? []) : []}
        solanaTriggers={scopedSolanaTriggers}
        solanaBalance={isSolAcct ? solanaBalance : null}
        solanaPnL={isSolAcct ? solanaPnL : null}
        solanaFills={isSolAcct ? solanaFills : []}
        selectedVenueAccount={
          isHlAcct ? (selectedVenueAccount ?? undefined) : undefined
        }
        hlNetwork={hlNetwork}
        hlInstruments={hlInstruments}
        optimisticOrders={optimisticOrders}
        pendingCancelIds={pendingCancelIds}
        venuePositions={scopedVenuePositions}
        venueOrders={scopedVenueOrders}
        venueOrderHistory={isHlAcct ? venueOrderHistory : []}
        spotBalances={isHlAcct ? spotBalances : []}
        activeMarkPrice={activeInstrument?.markPrice ?? 0}
        activeVenue={activeTile?.venue}
        activeSymbol={activeTile?.symbol}
        venueFills={scopedVenueFills}
        venueFunding={isHlAcct ? venueFunding : []}
        venueTwapFills={isHlAcct ? venueTwapFills : []}
        venueTwapStates={isHlAcct ? venueTwapStates : []}
        dmsExpiresAtMs={dmsExpiresAtMs}
        onOpenHlFunding={onOpenHlFunding}
        tradeBusy={tradeBusy}
        onActiveTabChange={onBottomDockTabChange}
        onEvaluateTrades={onEvaluateTrades}
        onCancelTrade={onCancelTrade}
        onCancelVenueOrder={onCancelVenueOrder}
        onModifyVenueOrder={onModifyVenueOrder}
        onCancelAllOrders={onCancelAllOrders ?? onCancelAllVenueOrders}
        onUpdateIsolatedMargin={onUpdateIsolatedMargin}
        onScheduleHyperliquidCancel={onScheduleHyperliquidCancel}
        onEditPositionTPSL={onEditPositionTPSL}
        onCancelTwapOrder={onCancelTwapOrder}
        onToggleSolanaTrigger={onToggleSolanaTrigger}
        onCancelSolanaTrigger={onCancelSolanaTrigger}
        onDeleteSolanaTrigger={onDeleteSolanaTrigger}
        onReconcileSolanaTriggers={onReconcileSolanaTriggers}
        onQuickSellSolanaToken={onQuickSellSolanaToken}
        onInstantSellSolanaToken={onInstantSellSolanaToken}
        onSelectSolanaChartToken={onSelectSolanaChartToken}
        onClosePaperPosition={onClosePaperPosition}
        onReversePaperPosition={onReversePaperPosition}
        onCloseVenuePosition={onCloseVenuePosition}
        onReverseVenuePosition={onReverseVenuePosition}
        onLimitPartialClose={onLimitPartialClose}
        onSelectSymbol={(v, sym) =>
          onLoadWatchlistItem({ venue: v, symbol: sym })
        }
      />
    </div>
  );

  const composerNode = activeTile ? (
    <div className="trd-composer-shell">
      <OrderExecutionWidget
        venue={activeTile.venue}
        symbol={activeTile.symbol}
        interval={activeTile.interval}
        activeInstrument={activeInstrument}
        activeSolanaMeta={activeSolanaMeta}
        hlNetwork={hlNetwork}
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
        spotBalances={spotBalances}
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
        onOpenTasks={onOpenTasksWorkspace}
        onSelectSolanaChartToken={onSelectSolanaChartToken}
        busy={tradeBusy}
        submittingOrder={submittingOrder}
        onClearJupiterQuote={onClearJupiterQuote}
        onSubmitTrade={onSubmitTrade}
        onQuoteJupiterSwap={onQuoteJupiterSwap}
        onExecuteJupiterSwap={onExecuteJupiterSwap}
        onBatchSolanaSwap={onBatchSolanaSwap}
        onCreateSolanaTrigger={onCreateSolanaTrigger}
        onUpdateHyperliquidLeverage={onUpdateHyperliquidLeverage}
        onApproveBuilderFee={onApproveBuilderFee}
        onChangeLighterTier={onChangeLighterTier}
        onApproveLighterIntegrator={onApproveLighterIntegrator}
        mainnetLiveEnabled={mainnetLiveEnabled}
        mainnetLiveForbidden={mainnetLiveForbidden}
        onEnableWalletLive={onEnableWalletLive}
        onOpenHlFunding={onOpenHlFunding}
        onSubmitHyperliquidBatch={onSubmitHyperliquidBatch}
        onSubmitHyperliquidTwap={onSubmitHyperliquidTwap}
        onUpdatePaperAccount={onUpdatePaperAccount}
        onResetPaperAccount={onResetPaperAccount}
      />
    </div>
  ) : null;

  const isSolanaActive =
    (activeTile?.venue || "").trim().toLowerCase() === "solana";
  const handleSelectSolanaPool = useCallback(
    (poolAddress: string) => {
      if (!activeTile) return;
      onUpdateTile({ ...activeTile, pool: poolAddress });
    },
    [activeTile, onUpdateTile],
  );

  const orderflowNode = activeTile ? (
    <OrderflowPane
      venue={activeTile.venue}
      hlNetwork={hlNetwork}
      symbol={activeTile.symbol}
      interval={activeTile.interval}
      tab={config.orderflowTab}
      activeInstrument={activeInstrument}
      activeSolanaMeta={activeSolanaMeta}
      activeSolanaAudit={activeSolanaAudit}
      solanaAuditBusy={solanaAuditBusy}
      onRefreshSolanaAudit={onRefreshSolanaAudit}
      activePool={activeTile.pool}
      solanaCluster={solanaBalance?.cluster}
      onSelectPool={handleSelectSolanaPool}
      deribitEnabled={deribitEnabled}
      onEnableDeribit={onEnableDeribit}
      streamClient={streamClient}
      crosshairBus={crosshairBus}
      syncCrosshair={config.syncCrosshair}
      paperPositions={scopedPaperPositions}
      venuePositions={scopedVenuePositions}
      venueOrders={scopedVenueOrders}
      tradePlans={scopedTradePlans}
      pendingCancelIds={pendingCancelIds}
      onChangeTab={onChangeOrderflowTab}
      onPickPrice={onPickPrice}
      onCancelVenueOrder={
        selectedVenueAccount
          ? (ordId, sym) =>
              onCancelVenueOrder(selectedVenueAccount.id, ordId, sym)
          : undefined
      }
      onCancelTradePlan={onCancelTrade}
      onSelectSymbol={(v, sym) =>
        onLoadWatchlistItem({ venue: v, symbol: sym })
      }
    />
  ) : null;

  const makeSplitOrderflow = (
    lockedView: "dom" | "tape" | "composite" | "options",
  ) =>
    activeTile ? (
      <OrderflowPane
        venue={activeTile.venue}
        hlNetwork={hlNetwork}
        symbol={activeTile.symbol}
        interval={activeTile.interval}
        tab={lockedView}
        lockedView={lockedView}
        activeInstrument={activeInstrument}
        activeSolanaMeta={activeSolanaMeta}
        activeSolanaAudit={activeSolanaAudit}
        solanaAuditBusy={solanaAuditBusy}
        onRefreshSolanaAudit={onRefreshSolanaAudit}
        activePool={activeTile.pool}
        solanaCluster={solanaBalance?.cluster}
        onSelectPool={handleSelectSolanaPool}
        deribitEnabled={deribitEnabled}
        onEnableDeribit={onEnableDeribit}
        streamClient={streamClient}
        crosshairBus={crosshairBus}
        syncCrosshair={config.syncCrosshair}
        paperPositions={scopedPaperPositions}
        venuePositions={scopedVenuePositions}
        venueOrders={scopedVenueOrders}
        tradePlans={scopedTradePlans}
        pendingCancelIds={pendingCancelIds}
        onChangeTab={onChangeOrderflowTab}
        onPickPrice={onPickPrice}
        onCancelVenueOrder={
          selectedVenueAccount
            ? (ordId, sym) =>
                onCancelVenueOrder(selectedVenueAccount.id, ordId, sym)
            : undefined
        }
        onCancelTradePlan={onCancelTrade}
        onSelectSymbol={(v, sym) =>
          onLoadWatchlistItem({ venue: v, symbol: sym })
        }
      />
    ) : null;

  const makeNewsBridgePane = (
    kind:
      | "news_wire"
      | "calendar"
      | "news_heatmap"
      | "news_velocity"
      | "news_matrix"
      | "news_pulse"
      | "live_tv"
      | "news_map"
      | "predictions"
      | "journal"
      | "tasks",
  ) => (
    <Suspense
      fallback={<div className="subtle trd-rpanel-msg">{t("Loading")}</div>}
    >
      <TradeNewsBridgePane
        kind={kind}
        hlInstruments={hlInstruments}
        intelEvents={intelEvents}
        activeSymbol={activeTile?.symbol ?? "BTC"}
        onSelectSymbol={(v, sym) =>
          onLoadWatchlistItem({ venue: v, symbol: sym })
        }
        onReplayJournalEntry={onReplayJournalEntry}
      />
    </Suspense>
  );

  const watchlistNode = activeTile ? (
    <WatchlistPanel
      activeVenue={activeTile.venue}
      activeSymbol={activeTile.symbol}
      enabledVenues={enabledExchanges ?? undefined}
      hlNetwork={hlNetwork}
      hlInstruments={hlInstruments}
      onSelectItem={onLoadWatchlistItem}
    />
  ) : null;

  const freeformTitles = useMemo<Record<FreeformPaneId, string>>(
    () => ({
      chart: t("Chart"),
      ticket: t("Trade"),
      positions: t("Positions"),
      orderbook: isSolanaActive ? t("Audit") : t("Orderbook"),
      tape: isSolanaActive ? t("Swaps") : t("Tape"),
      orderflow: isSolanaActive ? t("Pools") : t("Market"),
      options: t("Options"),
      watchlist: t("Watchlist"),
      alerts: t("Alerts"),
      copilot: t("Copilot"),
      objects: t("Objects"),
      journal: t("Journal"),
      tasks: t("Tasks"),
      news_wire: t("Wire"),
      calendar: t("Calendar"),
      news_heatmap: t("Heatmap"),
      news_velocity: t("Velocity"),
      news_matrix: t("Matrix"),
      news_pulse: t("Pulse"),
      live_tv: t("TV"),
      news_map: t("Map"),
      predictions: t("Predictions"),
      intel: t("News"),
      studio: t("Studio"),
    }),
    [t, isSolanaActive],
  );

  const activeOverlayKey = activeTile
    ? symbolOverlayKey(activeTile.venue, activeTile.symbol)
    : "";
  const activeDrawings = activeTile
    ? (config.drawingsBySymbol?.[activeOverlayKey] ?? activeTile.drawings)
    : [];
  const activeIndicators = activeTile?.indicators ?? [];
  const activeScriptMeta = useMemo(
    () =>
      activeTile?.scriptId
        ? labScripts.find((s) => s.id === activeTile.scriptId)
        : undefined,
    [activeTile?.scriptId, labScripts],
  );

  const copilotNode = activeTile ? (
    <Suspense
      fallback={<div className="subtle trd-rpanel-msg">{t("Loading…")}</div>}
    >
      <ChartCopilotPanel
        tileId={activeTile.id}
        venue={activeTile.venue}
        symbol={activeTile.symbol}
        interval={activeTile.interval}
        candles={
          activeChartData?.tileId === activeTile.id
            ? activeChartData.candles
            : []
        }
        aiRange={
          activeChartData?.tileId === activeTile.id
            ? (activeChartData.aiRange ?? null)
            : null
        }
        activeContext={
          activeChartData?.tileId === activeTile.id
            ? (activeChartData.telemetry ?? null)
            : null
        }
        pendingQuery={dockedCopilotQuery}
        drawings={activeDrawings}
        scriptName={activeScriptMeta?.name}
        scriptSignals={
          activeChartData?.tileId === activeTile.id
            ? activeChartData.signals
            : []
        }
        replayActive={
          activeChartData?.tileId === activeTile.id
            ? activeChartData.replayActive
            : false
        }
        accountEquityUsd={accountEquityUsd}
        livePositionSummary={
          activeChartData?.tileId === activeTile.id
            ? activeChartData.livePositionSummary
            : undefined
        }
        onToggleRangeSelect={() => setAiRangeToggleNonce((n) => n + 1)}
        onClearRange={() => setAiRangeToggleNonce((n) => n + 1)}
        onClose={onToggleRightDockOpen}
        onPickPrice={onPickPrice}
        onPrefillBracketOrder={onPrefillBracketOrder}
        onOpenInChat={onOpenCopilotChat}
        onOpenWorkflowGrid={onOpenWorkflowGrid}
        onCaptureChartImage={
          activeChartData?.tileId === activeTile.id
            ? activeChartData.captureChartImage
            : undefined
        }
      />
    </Suspense>
  ) : null;

  const alertsNode = (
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
      onRefreshTasks={onRefreshTasks}
      onSelectTaskChart={(v, sym) =>
        onLoadWatchlistItem({ venue: v, symbol: sym })
      }
      onOpenTasksWorkspace={onOpenTasksWorkspace}
    />
  );

  const intelNode = (
    <RightDockIntelPanel
      venue={activeTile?.venue ?? "hyperliquid"}
      symbol={activeTile?.symbol ?? "BTC"}
      onSelectSymbol={(v, sym) =>
        onLoadWatchlistItem({ venue: v, symbol: sym })
      }
      onOpenNews={onOpenNews}
    />
  );

  const handleToggleActiveOverlay = useCallback(
    (key: keyof ChartTileOverlays) => {
      if (!activeTile) return;
      const cur = activeTile.overlays ?? {};
      if (key === "volumeProfile") {
        const nextVp =
          cur.volumeProfile && cur.volumeProfile !== "off" ? "off" : "visible";
        onUpdateTile({
          ...activeTile,
          overlays: { ...cur, volumeProfile: nextVp },
        });
        return;
      }
      const isDefaultTrue =
        key === "positions" ||
        key === "openOrders" ||
        key === "tpSl" ||
        key === "taskOverlays" ||
        key === "crossVenueOrders";
      onUpdateTile({
        ...activeTile,
        overlays: {
          ...cur,
          [key]: isDefaultTrue ? cur[key] === false : !cur[key],
        },
      });
    },
    [activeTile, onUpdateTile],
  );

  const handleUpdateActiveIndicatorParams = useCallback(
    (scriptId: string, params: Record<string, number>) => {
      if (!activeTile) return;
      const list = activeTile.indicators ?? [];
      const exists = list.some((ind) => ind.scriptId === scriptId);
      const next = exists
        ? list.map((ind) =>
            ind.scriptId === scriptId ? { ...ind, params } : ind,
          )
        : [...list, { scriptId, visible: true, params }];
      onUpdateTile({ ...activeTile, indicators: next });
    },
    [activeTile, onUpdateTile],
  );

  const objectsNode = (
    <RightDockObjectsPanel
      venue={activeTile?.venue}
      symbol={activeTile?.symbol}
      indicators={activeIndicators}
      drawings={activeDrawings}
      labScripts={labScripts}
      overlays={activeTile?.overlays}
      drawingsLocked={drawingsLocked}
      drawingsHidden={drawingsHidden}
      onToggleIndicator={(scriptId) => {
        if (!activeTile) return;
        const list = activeTile.indicators ?? [];
        const exists = list.find((ind) => ind.scriptId === scriptId);
        const next = exists
          ? list.map((ind) =>
              ind.scriptId === scriptId
                ? { ...ind, visible: ind.visible === false }
                : ind,
            )
          : [...list, { scriptId, visible: true }];
        onUpdateTile({ ...activeTile, indicators: next });
      }}
      onRemoveIndicator={(scriptId) => {
        if (!activeTile) return;
        onUpdateTile({
          ...activeTile,
          indicators: (activeTile.indicators ?? []).filter(
            (ind) => ind.scriptId !== scriptId,
          ),
          ...(activeTile.scriptId === scriptId ? { scriptId: undefined } : {}),
        });
      }}
      onClearIndicators={() => {
        if (!activeTile) return;
        onUpdateTile({ ...activeTile, indicators: [], scriptId: undefined });
      }}
      onUpdateIndicatorParams={handleUpdateActiveIndicatorParams}
      onToggleOverlay={handleToggleActiveOverlay}
      onToggleDrawingsLocked={() => setDrawingsLocked((prev) => !prev)}
      onToggleDrawingsHidden={() => setDrawingsHidden((prev) => !prev)}
      onDeleteDrawing={(drawingId) => {
        if (!activeTile) return;
        onDeleteDrawing?.(activeTile, drawingId);
      }}
      onClearDrawings={() => {
        if (!activeTile) return;
        onClearOverlays(activeTile);
      }}
      onOpenStudio={() => onOpenIndicators?.()}
    />
  );

  const studioNode = (
    <RightDockStudioPreviewPanel
      symbol={activeTile?.symbol ?? "BTC"}
      activeIndicators={activeIndicators}
      labScripts={labScripts}
      onToggleIndicator={(scriptId) => {
        if (!activeTile) return;
        const list = activeTile.indicators ?? [];
        const exists = list.find((ind) => ind.scriptId === scriptId);
        const next = exists
          ? list.map((ind) =>
              ind.scriptId === scriptId
                ? { ...ind, visible: ind.visible === false }
                : ind,
            )
          : [...list, { scriptId, visible: true }];
        onUpdateTile({ ...activeTile, indicators: next });
      }}
      onOpenStrategies={onOpenStrategies}
      onOpenJournal={onOpenJournal}
    />
  );

  const freeformPanes: Record<FreeformPaneId, React.ReactNode> = {
    chart: chartTilesNode,
    ticket: composerNode,
    positions: positionsNode,
    orderbook: makeSplitOrderflow("dom"),
    tape: makeSplitOrderflow("tape"),
    orderflow: makeSplitOrderflow("composite"),
    options: makeSplitOrderflow("options"),
    watchlist: watchlistNode,
    alerts: alertsNode,
    copilot: copilotNode,
    objects: objectsNode,
    journal: makeNewsBridgePane("journal"),
    tasks: makeNewsBridgePane("tasks"),
    news_wire: makeNewsBridgePane("news_wire"),
    calendar: makeNewsBridgePane("calendar"),
    news_heatmap: makeNewsBridgePane("news_heatmap"),
    news_velocity: makeNewsBridgePane("news_velocity"),
    news_matrix: makeNewsBridgePane("news_matrix"),
    news_pulse: makeNewsBridgePane("news_pulse"),
    live_tv: makeNewsBridgePane("live_tv"),
    news_map: makeNewsBridgePane("news_map"),
    predictions: makeNewsBridgePane("predictions"),
    intel: intelNode,
    studio: studioNode,
  };

  if (popoutPane) {
    const specificTile =
      popoutPane === "chart" && popoutTileId
        ? config.tiles.find((item) => item.id === popoutTileId)
        : undefined;
    const popoutBody = specificTile
      ? renderSingleChartTile(specificTile, { expanded: true })
      : freeformPanes[popoutPane];
    return (
      <div
        className="trd-popout-shell"
        data-testid={`trade-popout-${popoutPane}`}
      >
        {popoutBody}
      </div>
    );
  }

  if (freeform && !isZeroState && !feedsChecking) {
    return (
      <div className="trd-workspace-frame">
        <TradeFreeformDock
          key={workspaceId}
          workspaceId={workspaceId}
          templateId={terminalTemplate}
          mode="modular"
          t={t}
          titles={freeformTitles}
          savedLayout={config.freeformLayout}
          resetNonce={freeformResetNonce}
          focusPaneReq={freeformFocusPane}
          onSaveLayout={(layout) => onSaveFreeformLayout?.(layout)}
          onAddChartTile={onAddFreeformChartTile}
          onRemoveChartTile={onRemoveFreeformChartTile}
          onOpenAddPane={onOpenAddPane}
          onResetLayout={onResetFreeform}
          renderChartTile={(tid) => {
            const target = config.tiles.find((item) => item.id === tid);
            return target ? renderSingleChartTile(target) : chartTilesNode;
          }}
          panes={freeformPanes}
        />
      </div>
    );
  }

  const sharedRightDockProps = {
    activeTab: rightDockTab,
    open: rightDockOpen,
    activeTile,
    activeInstrument,
    activeSolanaMeta,
    enabledExchanges: enabledExchanges ?? undefined,
    hlNetwork,
    hlInstruments,
    labScripts,
    activeIndicators,
    activeDrawings,
    drawingsLocked,
    drawingsHidden,
    tradingTasks,
    tasksPulseNonce,
    pendingApprovalCount,
    wsStore,
    layout: config.layout,
    layoutPreset,
    freeform,
    terminalTemplate,
    syncCrosshair: Boolean(config.syncCrosshair),
    syncSymbol: Boolean(config.syncSymbol),
    syncInterval: Boolean(config.syncInterval),
    linkGroup: (config.linkGroup as TradeLinkGroup) ?? "none",
    composerNode,
    orderflowNode,
    copilotNode,
    onSelectTab: onSelectRightDockTab,
    onToggleOpen: onToggleRightDockOpen,
    onSelectWatchlistItem: onLoadWatchlistItem,
    onSelectSymbol: (v: string, sym: string) =>
      onLoadWatchlistItem({ venue: v, symbol: sym }),
    onRefreshTasks,
    onOpenTasksWorkspace,
    onToggleIndicator: (scriptId: string) => {
      if (!activeTile) return;
      const list = activeTile.indicators ?? [];
      const exists = list.find((ind) => ind.scriptId === scriptId);
      const next = exists
        ? list.map((ind) =>
            ind.scriptId === scriptId
              ? { ...ind, visible: ind.visible === false }
              : ind,
          )
        : [...list, { scriptId, visible: true }];
      onUpdateTile({ ...activeTile, indicators: next });
    },
    onRemoveIndicator: (scriptId: string) => {
      if (!activeTile) return;
      onUpdateTile({
        ...activeTile,
        indicators: (activeTile.indicators ?? []).filter(
          (ind) => ind.scriptId !== scriptId,
        ),
        ...(activeTile.scriptId === scriptId ? { scriptId: undefined } : {}),
      });
    },
    onClearIndicators: () => {
      if (!activeTile) return;
      onUpdateTile({
        ...activeTile,
        indicators: [],
        scriptId: undefined,
      });
    },
    onUpdateIndicatorParams: handleUpdateActiveIndicatorParams,
    onToggleOverlay: handleToggleActiveOverlay,
    onToggleDrawingsLocked: () => setDrawingsLocked((prev) => !prev),
    onToggleDrawingsHidden: () => setDrawingsHidden((prev) => !prev),
    onDeleteDrawing: (drawingId: string) => {
      if (!activeTile) return;
      onDeleteDrawing?.(activeTile, drawingId);
    },
    onClearDrawings: () => {
      if (!activeTile) return;
      onClearOverlays(activeTile);
    },
    onOpenStudio: (scriptId?: string) => {
      void scriptId;
      onOpenIndicators?.();
    },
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
  };

  if (!isMobileViewport && !isZeroState && !feedsChecking) {
    const compactRightTitle =
      rightDockTab === "trade"
        ? t("Trade")
        : rightDockTab === "orderflow"
          ? isSolanaActive
            ? t("Token")
            : t("Book")
          : rightDockTab === "intel"
            ? t("News")
            : rightDockTab === "watchlist"
              ? t("Watchlist")
              : rightDockTab === "alerts"
                ? t("Alerts")
                : rightDockTab === "copilot"
                  ? t("Copilot")
                  : rightDockTab === "objects"
                    ? t("Objects")
                    : t("Settings");
    return (
      <div className="trd-workspace-frame">
        <div className="trd-compact-fluid-shell">
          <TradeFreeformDock
            key={`${workspaceId}:compact`}
            workspaceId={workspaceId}
            templateId="compact"
            mode="compact"
            compactRightOpen={rightDockOpen}
            compactProRail={layoutPreset === "pro"}
            compactFlipped={layoutPreset === "flipped"}
            compactRightTitle={compactRightTitle}
            compactRightNode={
              <TradeRightDock {...sharedRightDockProps} panelOnly />
            }
            externalExpandedChart={expandedTileId !== null}
            onCollapseCompactRight={onToggleRightDockOpen}
            t={t}
            titles={freeformTitles}
            savedLayout={config.freeformLayout}
            resetNonce={freeformResetNonce}
            focusPaneReq={freeformFocusPane}
            onSaveLayout={(layout) => onSaveFreeformLayout?.(layout)}
            onAddChartTile={onAddFreeformChartTile}
            onRemoveChartTile={onRemoveFreeformChartTile}
            onOpenAddPane={onOpenAddPane}
            onResetLayout={onResetFreeform}
            renderChartTile={(tid) => {
              const target = config.tiles.find((item) => item.id === tid);
              return target ? renderSingleChartTile(target) : chartTilesNode;
            }}
            panes={freeformPanes}
          />
          <TradeRightDock {...sharedRightDockProps} stripOnly />
        </div>
      </div>
    );
  }

  return (
    <div className="trd-workspace-frame">
      <div
        className="trd-mobile-switcher"
        data-testid="trade-mobile-switcher"
        role="tablist"
        aria-label={t("Trade views")}
      >
        {(
          [
            { id: "chart", label: "Chart" },
            { id: "ticket", label: "Trade" },
            { id: "positions", label: "Positions" },
            { id: "flow", label: isSolanaActive ? "Token" : "Book" },
            { id: "more", label: "More" },
          ] as const
        ).map((item) => (
          <button
            key={item.id}
            type="button"
            role="tab"
            data-testid={`trade-mobile-tab-${item.id}`}
            aria-selected={mobileView === item.id}
            className={mobileView === item.id ? "is-selected" : ""}
            onClick={() => {
              setMobileView(item.id);
              if (item.id === "ticket") {
                if (rightDockTab !== "trade" || !rightDockOpen) {
                  onSelectRightDockTab("trade");
                }
              } else if (item.id === "flow") {
                if (rightDockTab !== "orderflow" || !rightDockOpen) {
                  onSelectRightDockTab("orderflow");
                }
              } else if (item.id === "more") {
                if (rightDockTab === "trade" || rightDockTab === "orderflow") {
                  onSelectRightDockTab("watchlist");
                } else if (!rightDockOpen) {
                  onToggleRightDockOpen();
                }
              }
            }}
          >
            {t(item.label)}
          </button>
        ))}
      </div>
      <div className="trd-grid" data-mobile-view={mobileView}>
        <div
          className={`trd-center ${expandedTileId ? "is-chart-expanded" : ""}`}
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
                  {isSolanaActive ? t("Token") : t("Book")}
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

        <TradeRightDock
          activeTab={rightDockTab}
          open={rightDockOpen}
          activeTile={activeTile}
          activeInstrument={activeInstrument}
          activeSolanaMeta={activeSolanaMeta}
          enabledExchanges={enabledExchanges ?? undefined}
          hlNetwork={hlNetwork}
          hlInstruments={hlInstruments}
          labScripts={labScripts}
          activeIndicators={activeIndicators}
          activeDrawings={activeDrawings}
          drawingsLocked={drawingsLocked}
          drawingsHidden={drawingsHidden}
          tradingTasks={tradingTasks}
          tasksPulseNonce={tasksPulseNonce}
          pendingApprovalCount={pendingApprovalCount}
          wsStore={wsStore}
          layout={config.layout}
          layoutPreset={layoutPreset}
          freeform={freeform}
          terminalTemplate={terminalTemplate}
          syncCrosshair={Boolean(config.syncCrosshair)}
          syncSymbol={Boolean(config.syncSymbol)}
          syncInterval={Boolean(config.syncInterval)}
          linkGroup={(config.linkGroup as TradeLinkGroup) ?? "none"}
          composerNode={composerNode}
          orderflowNode={orderflowNode}
          copilotNode={copilotNode}
          onSelectTab={onSelectRightDockTab}
          onToggleOpen={onToggleRightDockOpen}
          onSelectWatchlistItem={onLoadWatchlistItem}
          onSelectSymbol={(v, sym) =>
            onLoadWatchlistItem({ venue: v, symbol: sym })
          }
          onRefreshTasks={onRefreshTasks}
          onOpenTasksWorkspace={onOpenTasksWorkspace}
          onToggleIndicator={(scriptId) => {
            if (!activeTile) return;
            const list = activeTile.indicators ?? [];
            const exists = list.find((ind) => ind.scriptId === scriptId);
            const next = exists
              ? list.map((ind) =>
                  ind.scriptId === scriptId
                    ? { ...ind, visible: ind.visible === false }
                    : ind,
                )
              : [...list, { scriptId, visible: true }];
            onUpdateTile({ ...activeTile, indicators: next });
          }}
          onRemoveIndicator={(scriptId) => {
            if (!activeTile) return;
            onUpdateTile({
              ...activeTile,
              indicators: (activeTile.indicators ?? []).filter(
                (ind) => ind.scriptId !== scriptId,
              ),
              ...(activeTile.scriptId === scriptId
                ? { scriptId: undefined }
                : {}),
            });
          }}
          onClearIndicators={() => {
            if (!activeTile) return;
            onUpdateTile({
              ...activeTile,
              indicators: [],
              scriptId: undefined,
            });
          }}
          onUpdateIndicatorParams={handleUpdateActiveIndicatorParams}
          onToggleOverlay={handleToggleActiveOverlay}
          onToggleDrawingsLocked={() => setDrawingsLocked((prev) => !prev)}
          onToggleDrawingsHidden={() => setDrawingsHidden((prev) => !prev)}
          onDeleteDrawing={(drawingId) => {
            if (!activeTile) return;
            onDeleteDrawing?.(activeTile, drawingId);
          }}
          onClearDrawings={() => {
            if (!activeTile) return;
            onClearOverlays(activeTile);
          }}
          onOpenStudio={(scriptId) => {
            void scriptId;
            onOpenIndicators?.();
          }}
          onOpenStrategies={onOpenStrategies}
          onOpenJournal={onOpenJournal}
          onOpenNews={onOpenNews}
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
      </div>
    </div>
  );
}
