import { Suspense, memo, useEffect, useMemo, useRef, useState } from "react";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import { useCore } from "../../core";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import { useUI } from "../../ui-preferences";
import {
  ArrowUp,
  BookOpen,
  Camera,
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
  Droplets,
  ExternalLink,
  Eye,
  EyeOff,
  History,
  Layers,
  MapPin,
  Maximize2,
  Minimize2,
  Pause,
  Pencil,
  Play,
  Plus,
  Radio,
  RotateCcw,
  Settings,
  Sparkles,
  Trash2,
  X,
  Zap,
} from "../../icons";
import { ChartBrand, ChartFooter } from "./ChartChrome";
import { useChartAppearance } from "./chart-appearance";
import {
  buildSnapshotFilename,
  canvasToBoundedJournalDataUrl,
  composeChartSnapshotCanvas,
  copyChartSnapshotToClipboard,
  downloadChartSnapshotPng,
  loadChartSnapshotPrefs,
  saveChartSnapshotPrefs,
  type ChartSnapshotPrefs,
} from "./chart-snapshot-composer";
import {
  buildRangeChartContext,
  type ChartCopilotPendingQuery,
  type ChartCopilotTelemetryPacket,
} from "./chart-copilot";
import type {
  ChartAiRangeSelection,
  ClosedTradeBadge,
} from "./chart-drawings-primitive";
import {
  ChartSettingsModal,
  type ChartSettingsTab,
} from "./ChartSettingsModal";
import { MineTechnicalsView } from "../../pages/mine/MineTechnicalsView";
import { TradeChartIcon, type TradeChartIconKind } from "./trade-chart-icons";
import {
  type CrosshairBus,
  type FasedStreamClient,
  useMarketPaneVisible,
} from "../../stream-store";
import {
  alignReferenceSeries,
  referenceOverlayPresetsFor,
} from "./reference-overlays";
import { saveEventTrigger } from "../../automation";
import { updateDataPlugin } from "../../data-plugins";
const ChartCopilotPanel = lazyWithRetry(() =>
  import("./ChartCopilotPanel").then((m) => ({ default: m.ChartCopilotPanel })),
);
const FootprintCanvas = lazyWithRetry(() =>
  import("./FootprintCanvas").then((m) => ({ default: m.FootprintCanvas })),
);
import { ChartDrawingFavoritesBar, ChartDrawingRail } from "./ChartDrawingRail";
import {
  TRADING_STAMPS,
  formatDrawingKindBadge,
  getDrawingToolSpec,
  loadDrawingFavoritesState,
  resolveDrawingShortcut,
  saveDrawingFavoritesState,
  toggleFavoriteDrawingTool,
  type DrawingBucketId,
  type DrawingFavoritesState,
  type TradingStampId,
} from "./drawing-catalog";
import {
  DRAWING_SWATCH_TOKENS,
  intervalSeconds,
  getDrawingStyle,
  setDrawingStyle,
} from "./drawing-styles";
import {
  getLayerStyle,
  LAYER_COLOR_SWATCHES,
  resetLayerStyle,
  setLayerStyle,
  type ChartLayerStyleId,
} from "./layer-styles";
import {
  buildChartOrderPillItems,
  canSnapToBreakeven,
  findVenuePositionTpSl,
  formatCompactOwnQty,
  layoutChartOrderPillTops,
} from "./trader-edge-helpers";
import {
  computeReplayStats,
  createReplaySimState,
  defaultReplayStartIndex,
  executeReplayTrade,
  flattenReplayPosition,
  placeReplayPendingOrder,
  replayIntervalMs,
  sliceReplayCandles,
  ReplayFreshness,
  pinReplayHistory,
  sliceReplayCandlesByTime,
  sliceReplayScriptData,
  stepReplayBar,
  stepReplayBars,
  type ReplayOrderType,
  type ReplaySimState,
  type ReplaySpeed,
} from "./chart-replay";
import {
  computeRiskRewardPlan,
  formatMeasureDuration,
  normalizeRiskRewardPoints,
  type MeasureDelta,
} from "./drawing-tools";
import {
  evaluateLabIndicator,
  saveDeskIdea,
  saveReplayToJournal,
  type LabScript,
  type ScriptPlotSeries,
  type ScriptSignalMarker,
} from "../../quantlab-desk";
import type { TradePaperPosition } from "../../trade-engine";
import { isIndicatorScript } from "../../hub-library";
import type { UniversalTask } from "../../tasks";
import { buildChartTaskOverlays } from "./task-chart-overlays";
import {
  ALL_CHART_VENUES,
  axisPriceToUnitPrice,
  baseAssetFromSymbol,
  CANDLE_STYLES,
  candleCacheKey,
  candleSeriesCache,
  CHART_INTERVALS,
  effectiveHyperliquidStreamVenue,
  fetchCandles,
  fetchCrossExchangeComposite,
  effectiveHyperliquidTileCoinId,
  fetchEconomicCalendar,
  fetchEstimatedLiqMap,
  fetchFootprint,
  fetchLiquidations,
  fetchOrderbookHeatmap,
  fetchRecorderStatus,
  fetchSolanaPools,
  fetchSolanaSwapMarkers,
  fetchTPOProfile,
  formatCompactMarketCap,
  formatCompactVolume,
  formatMarketPrice,
  isReferenceOnlyVenue,
  matchCrossVenueHyperliquidInstrument,
  matchInstrumentSymbol,
  mergeCandlesAscending,
  PERP_ONLY_CHART_OVERLAYS,
  pluginIdForMarketVenue,
  RECORDER_STATUS_CHANGED_EVENT,
  scaleCandleByFactor,
  SOL_NATIVE_MINT,
  updateRecorderConfig,
  venueDisplayName,
  type Candle,
  type CandleSeries,
  type CandleStyle,
  type ChartCompareOverlay,
  type ChartCursorStyle,
  type ChartDrawing,
  type ChartIndicatorEntry,
  type ChartSeriesStyle,
  type ChartTileCalendarImpact,
  type ChartTileConfig,
  type ChartTileNewsMode,
  type CompositePoint,
  type CrosshairSyncPoint,
  type CustomFeedSummary,
  type DrawingToolMode,
  type EconomicCalendarEvent,
  type EstimatedLiqMapSnapshot,
  type FootprintBar,
  type FootprintSeries,
  type Instrument,
  type LiquidationEvent,
  type MagnetMode,
  type OrderBookSnapshot,
  type OrderbookHeatmap,
  type PaperOrderPreview,
  type RecorderStatus,
  type SolanaOHLCVProviderId,
  type SolanaPoolInfo,
  type SolanaSwapMarkersResponse,
  type TPOSessionProfile,
} from "../../market-data";
import type {
  FootprintDisplayMode,
  FootprintTickMult,
} from "./footprint-analytics";
import type { VolumeProfileMode } from "./volume-profile";
import { mergeBookSnapshotIntoHeatmap } from "./orderflow-primitives";
import {
  buildChartEventPins,
  formatRelativeTime,
  type ChartEventPin,
  type IntelEvent,
} from "../../news";
import type {
  SolanaTrigger,
  TradeOrderPlan,
  TradePaperFill,
} from "../../trade-engine";
import {
  BASE58_MINT_RE,
  type VenueOpenOrder,
  type VenuePosition,
  type VenueUserFill,
  type WalletBalanceResult,
} from "../../wallets";
import {
  filterChartIntelEvents,
  filterEconomicCalendarEvents,
} from "./trade-terminal-templates";
import { shortAddress } from "../wallets/wallet-helpers";
import {
  FasedChartAdapter,
  type ChartAdapterHandle,
  type ChartLineModifyRequest,
  type JournalReplayOverlayTrade,
} from "./FasedChartAdapter";
import type { AgentV2ImageAttachment } from "../../agents-v2";
import { MarketPickerPopover } from "./MarketPickerPopover";

type TileMenu =
  | "symbol"
  | "intervals"
  | "pools"
  | "provider"
  | "style"
  | "layers"
  | "indicators"
  | "strategies"
  | "overlays"
  | "snapshot"
  | "moreTools"
  | null;

const BYOK_PROVIDER_LABELS: Record<SolanaOHLCVProviderId, string> = {
  auto: "Auto",
  jupiter: "Jupiter",
  geckoterminal: "GeckoTerminal",
  birdeye: "Birdeye",
  coingecko_pro: "CoinGecko Pro",
  mobula: "Mobula",
};

function setTextSafe(el: HTMLElement | null, value: string): void {
  if (!el) return;
  if (
    el.childNodes.length === 1 &&
    el.firstChild?.nodeType === Node.TEXT_NODE
  ) {
    el.firstChild.nodeValue = value;
  } else {
    el.textContent = value;
  }
}

export const ChartTile = memo(function ChartTile({
  tile,
  active,
  isExpanded = false,
  isMini = false,
  isSoloHidden = false,
  showSymbolPicker = true,
  marketSeries,
  enabledVenues,
  hlNetwork = "mainnet",
  hlInstruments = [],
  solanaBalance,
  customFeeds = [],
  activeByokProviders = [],
  activeSolanaWalletId = "all",
  drawings,
  paperOrders,
  streamClient,
  crosshairBus,
  syncCrosshair = true,
  labScripts = [],
  paperPositions = [],
  paperFills = [],
  tradePlans = [],
  venuePositions = [],
  venueOrders = [],
  venueFills = [],
  solanaTriggers = [],
  tradingTasks = [],
  intelEvents = [],
  showEvents = true,
  onToggleEvents,
  swapMarkerRefreshNonce = 0,
  refreshNonce = 0,
  onSelect,
  onToggleExpand,
  onChangeTile,
  onAddDrawing,
  onUpdateDrawing,
  onUpdateDrawingFull,
  onDeleteDrawing,
  canUndoDrawing = false,
  canRedoDrawing = false,
  onUndoDrawing,
  onRedoDrawing,
  onApplyModifyLine,
  onAddPaperOrder,
  onPickPrice,
  onQuickSide,
  onPrefillBracketOrder,
  onNotifyBanner,
  accountEquityUsd = 10000,
  onCloseVenuePosition,
  onReverseVenuePosition,
  onClosePaperPosition,
  onReversePaperPosition,
  onEditPositionTPSL,
  onCancelTradePlan,
  onCancelVenueOrder,
  onCancelSolanaTrigger,
  onClearOverlays,
  onOpenIndicators,
  onOpenCopilotChat,
  onOpenCopilot,
  copilotOpenExternal = false,
  onSubmitCopilotQuery,
  onDockCopilotToTrade,
  aiRangeToggleNonce = 0,
  drawingsLocked = false,
  drawingsHidden = false,
  onToggleDrawingsLocked,
  onToggleDrawingsHidden,
  onActiveDataChange,
  onOpenNewsEvent,
  onCreateTaskFromEvent,
  onOpenWorkflowGrid,
  onOpenUploadData,
  replayCutoffTime = null,
  onReplayCutoffChange,
  backtestOverlay = null,
  onClearBacktestOverlay,
  journalReplayOverlay = null,
  onClearJournalReplayOverlay,
}: {
  tile: ChartTileConfig;
  active: boolean;
  isExpanded?: boolean;
  isMini?: boolean;
  isSoloHidden?: boolean;
  showSymbolPicker?: boolean;
  marketSeries?: {
    miningModes?: {
      selected?: "pulse" | "rounds";
      choose: (mode: "candles" | "pulse" | "rounds") => void;
      pulse: import("react").ReactNode;
    };
    roundHeader?: import("react").ReactNode;
    candles: Candle[];
    source: string;
    stale: boolean;
    overlay: import("./chart-drawings-primitive").ChartMarketOverlay;
  };
  enabledVenues?: string[];
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  solanaBalance?: WalletBalanceResult | null;
  customFeeds?: CustomFeedSummary[];
  activeByokProviders?: ("birdeye" | "coingecko_pro" | "mobula")[];
  activeSolanaWalletId?: string;
  drawings?: ChartDrawing[];
  paperOrders?: PaperOrderPreview[];
  streamClient?: FasedStreamClient;
  crosshairBus?: CrosshairBus;
  syncCrosshair?: boolean;
  labScripts?: LabScript[];
  paperPositions?: TradePaperPosition[];
  paperFills?: TradePaperFill[];
  tradePlans?: TradeOrderPlan[];
  venuePositions?: VenuePosition[];
  venueOrders?: VenueOpenOrder[];
  venueFills?: VenueUserFill[];
  solanaTriggers?: SolanaTrigger[];
  tradingTasks?: UniversalTask[];
  intelEvents?: IntelEvent[];
  showEvents?: boolean;
  onToggleEvents?: () => void;
  swapMarkerRefreshNonce?: number;
  refreshNonce?: number;
  onSelect: () => void;
  onToggleExpand?: () => void;
  onChangeTile: (next: ChartTileConfig) => void;
  onAddDrawing?: (d: ChartDrawing) => void;
  onUpdateDrawing?: (drawingId: string, newPrice: number) => void;
  onUpdateDrawingFull?: (d: ChartDrawing) => void;
  onDeleteDrawing?: (drawingId: string) => void;
  canUndoDrawing?: boolean;
  canRedoDrawing?: boolean;
  onUndoDrawing?: () => void;
  onRedoDrawing?: () => void;
  onApplyModifyLine?: (req: ChartLineModifyRequest) => Promise<void> | void;
  onAddPaperOrder?: (o: PaperOrderPreview) => void;
  onPickPrice?: (price: number) => void;
  onQuickSide?: (side: "buy" | "sell", price?: number) => void;
  onPrefillBracketOrder?: (req: {
    side: "buy" | "sell";
    entry: number;
    stop: number;
    target: number;
    quantity: number;
  }) => void;
  onNotifyBanner?: (msg: string) => void;
  accountEquityUsd?: number;
  onCloseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onReverseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onClosePaperPosition?: (id: string) => void;
  onReversePaperPosition?: (id: string) => void;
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
  onCancelTradePlan?: (planId: string) => void;
  onCancelVenueOrder?: (orderId: string, symbol: string) => void;
  onCancelSolanaTrigger?: (id: string) => void;
  onClearOverlays?: () => void;
  onOpenIndicators?: () => void;
  onOpenCopilotChat?: (title: string, prompt: string) => void;
  onOpenCopilot?: () => void;
  copilotOpenExternal?: boolean;
  onSubmitCopilotQuery?: (query: ChartCopilotPendingQuery) => boolean;
  onDockCopilotToTrade?: (telemetry: ChartCopilotTelemetryPacket) => void;
  aiRangeToggleNonce?: number;
  drawingsLocked?: boolean;
  drawingsHidden?: boolean;
  onToggleDrawingsLocked?: () => void;
  onToggleDrawingsHidden?: () => void;
  onActiveDataChange?: (data: {
    tileId: string;
    candles: Candle[];
    signals: ScriptSignalMarker[];
    livePositionSummary?: string;
    replayActive: boolean;
    telemetry?: ChartCopilotTelemetryPacket;
    aiRange?: ChartAiRangeSelection | null;
    captureChartImage?: () => Promise<AgentV2ImageAttachment | null>;
  }) => void;
  onOpenNewsEvent?: (eventId: string) => void;
  onCreateTaskFromEvent?: (ev: IntelEvent) => void;
  onOpenWorkflowGrid?: () => void;
  onOpenUploadData?: (target: {
    venue: string;
    symbol: string;
    interval: string;
  }) => void;
  replayCutoffTime?: number | null;
  onReplayCutoffChange?: (owner: string, cutoffSec: number | null) => void;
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
}) {
  const { t } = useUI();
  const chartAppearance = useChartAppearance();
  const [chartSettingsOpen, setChartSettingsOpen] = useState(false);
  const [chartSettingsTab, setChartSettingsTab] =
    useState<ChartSettingsTab>("symbol");
  const axisPlusBtnRef = useRef<HTMLButtonElement | null>(null);
  const axisHoverPriceRef = useRef<number | null>(null);
  const [axisPlusMenu, setAxisPlusMenu] = useState<{
    price: number;
    y: number;
  } | null>(null);
  const countdownTextRef = useRef<HTMLSpanElement | null>(null);
  const core = useCore();
  const [venueCandles, setCandles] = useState<Candle[]>([]);
  const [pinnedHistory, setPinnedHistory] = useState<Candle[] | null>(null);
  const liveCandles = marketSeries?.candles ?? venueCandles;
  const candles = pinnedHistory ?? liveCandles;
  const barSeconds = intervalSeconds(tile.interval) ?? 0;
  const externalSeries = Boolean(marketSeries);
  const miningModes = marketSeries?.miningModes;
  const [seriesMeta, setSeriesMeta] = useState<Omit<
    CandleSeries,
    "candles"
  > | null>(null);
  const [footprint, setFootprint] = useState<FootprintSeries | null>(null);
  const [sourceLabel, setSourceLabel] = useState("loading");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [tool, setTool] = useState<DrawingToolMode>("none");
  const [cursorStyle, setCursorStyle] = useState<ChartCursorStyle>("crosshair");
  const [activeStamp, setActiveStamp] = useState<TradingStampId>("star");
  const [magnetMode, setMagnetMode] = useState<MagnetMode>("off");
  const lastActiveMagnetRef = useRef<"weak" | "strong">("weak");
  const [favoritesState, setFavoritesState] = useState<DrawingFavoritesState>(
    () => loadDrawingFavoritesState(),
  );
  const [positionsHiddenLocal, setPositionsHiddenLocal] = useState(false);
  const [stayInDrawingMode, setStayInDrawingMode] = useState(false);
  const [selectedDrawingId, setSelectedDrawingId] = useState<string | null>(
    null,
  );
  const [drawingLabelDraft, setDrawingLabelDraft] = useState("");
  const [drawingP1Draft, setDrawingP1Draft] = useState("");
  const [drawingP2Draft, setDrawingP2Draft] = useState("");
  const [drawingP3Draft, setDrawingP3Draft] = useState("");
  const [drawingStyleRev, setDrawingStyleRev] = useState(0);
  const [measureReadout, setMeasureReadout] = useState<MeasureDelta | null>(
    null,
  );
  const [inViewport, setInViewport] = useState(true);
  const [openMenu, setOpenMenu] = useState<TileMenu>(null);
  const [narrowChartTools, setNarrowChartTools] = useState(false);
  const [canvasCtxMenu, setCanvasCtxMenu] = useState<{
    x: number;
    y: number;
    price: number | null;
    time: number | null;
  } | null>(null);
  const [selectedPin, setSelectedPin] = useState<ChartEventPin | null>(null);
  const [evalByScript, setEvalByScript] = useState<
    Record<
      string,
      {
        times: number[];
        plots: ScriptPlotSeries[];
        signals: ScriptSignalMarker[];
      }
    >
  >({});
  const [heatmap, setHeatmap] = useState<OrderbookHeatmap | null>(null);
  const [tpoProfile, setTpoProfile] = useState<TPOSessionProfile | null>(null);
  const [liquidations, setLiquidations] = useState<LiquidationEvent[]>([]);
  const [compositeHistory, setCompositeHistory] = useState<CompositePoint[]>(
    [],
  );
  const [solanaPools, setSolanaPools] = useState<SolanaPoolInfo[]>([]);
  const [solanaMarkers, setSolanaMarkers] =
    useState<SolanaSwapMarkersResponse | null>(null);
  const [visibilityNonce, setVisibilityNonce] = useState(0);
  const [pendingModify, setPendingModify] =
    useState<ChartLineModifyRequest | null>(null);
  const [dragPillPreview, setDragPillPreview] = useState<{
    pillKey: string;
    price: number;
  } | null>(null);
  const [modifyBusy, setModifyBusy] = useState(false);
  const [rrRiskPct, setRrRiskPct] = useState(1);
  const [reverseConfirmKey, setReverseConfirmKey] = useState<string | null>(
    null,
  );
  const [fpTickMult, setFpTickMult] = useState<FootprintTickMult>(1);
  const [fpDisplayMode, setFpDisplayMode] =
    useState<FootprintDisplayMode>("bid_ask");
  const [recorder, setRecorder] = useState<RecorderStatus | null>(null);
  const [recorderBusy, setRecorderBusy] = useState(false);
  const [replayActive, setReplayActive] = useState(false);
  const [replayIndex, setReplayIndex] = useState(0);
  const [replayPlaying, setReplayPlaying] = useState(false);
  const [replaySpeed, setReplaySpeed] = useState<ReplaySpeed>(1);
  const [replayQty, setReplayQty] = useState("1");
  const [replayOrderType, setReplayOrderType] =
    useState<ReplayOrderType>("market");
  const [replayTriggerPrice, setReplayTriggerPrice] = useState("");
  const [replayStopLoss, setReplayStopLoss] = useState("");
  const [replayTakeProfit, setReplayTakeProfit] = useState("");
  const [replaySaveBusy, setReplaySaveBusy] = useState(false);
  const [replaySim, setReplaySim] = useState<ReplaySimState>(() =>
    createReplaySimState(accountEquityUsd),
  );
  const replayIndexRef = useRef(replayIndex);
  replayIndexRef.current = replayIndex;
  const [copilotOpen, setCopilotOpen] = useState(false);
  const [aiRange, setAiRange] = useState<ChartAiRangeSelection | null>(null);
  const [aiRangeQuestion, setAiRangeQuestion] = useState("");
  const [floatingCopilotQuery, setFloatingCopilotQuery] =
    useState<ChartCopilotPendingQuery | null>(null);
  const [hoveredTradeBadge, setHoveredTradeBadge] = useState<{
    badge: ClosedTradeBadge;
    x: number;
    y: number;
  } | null>(null);
  const [activeRangePreset, setActiveRangePreset] = useState<string>("");
  const [snapshotPrefs, setSnapshotPrefs] = useState<ChartSnapshotPrefs>(() =>
    loadChartSnapshotPrefs(),
  );
  const [snapshotBusy, setSnapshotBusy] = useState(false);
  const [snapshotHidePositions, setSnapshotHidePositions] = useState(false);

  const lastAiRangeToggleNonceRef = useRef<number>(aiRangeToggleNonce);
  const [editingIndId, setEditingIndId] = useState<string | null>(null);
  const [editingLayerStyleId, setEditingLayerStyleId] =
    useState<ChartLayerStyleId | null>(null);
  const [, setLayerStyleRev] = useState(0);
  const [indicatorsHidden, setIndicatorsHidden] = useState(false);
  const [indLegendCollapsed, setIndLegendCollapsed] = useState(false);
  const [chartOverlayCollapsed, setChartOverlayCollapsed] = useState(false);
  const [showTechnicals, setShowTechnicals] = useState(false);
  const [drawingStage, setDrawingStage] = useState<number>(0);
  const [isHoveringChart, setIsHoveringChart] = useState(false);
  const [drawSubMenu, setDrawSubMenu] = useState<"color" | "edit" | null>(null);
  const [inlinePosTick, setInlinePosTick] = useState(0);
  const [tpslEditOpen, setTpslEditOpen] = useState(false);
  const [tpDraft, setTpDraft] = useState("");
  const [slDraft, setSlDraft] = useState("");
  const inlinePosRafRef = useRef<number | null>(null);
  const tileCanvasRef = useRef<HTMLDivElement | null>(null);
  const hoveringBarTimeRef = useRef<number | null>(null);
  const latestBarTimeRef = useRef<number>(0);
  const [localDrawingsLocked, setLocalDrawingsLocked] = useState(false);
  const [localDrawingsHidden, setLocalDrawingsHidden] = useState(false);
  const effectiveDrawingsLocked = onToggleDrawingsLocked
    ? drawingsLocked
    : localDrawingsLocked;
  const effectiveDrawingsHidden = onToggleDrawingsHidden
    ? drawingsHidden
    : localDrawingsHidden;
  void copilotOpenExternal;
  void onOpenCopilot;
  const [compareCandles, setCompareCandles] = useState<Candle[]>([]);
  const [calendarEvents, setCalendarEvents] = useState<EconomicCalendarEvent[]>(
    [],
  );
  const [estimatedLiqMap, setEstimatedLiqMap] =
    useState<EstimatedLiqMapSnapshot | null>(null);

  const isSolanaVenue = tile.venue.trim().toLowerCase() === "solana";
  const isNativeSolMint =
    isSolanaVenue && tile.symbol.trim() === SOL_NATIVE_MINT;

  const showHeatmap =
    !isSolanaVenue && !miningModes && Boolean(tile.overlays?.heatmap);
  const showTPO = !isSolanaVenue && Boolean(tile.overlays?.tpo);
  const showLiquidations =
    !isSolanaVenue && !miningModes && Boolean(tile.overlays?.liquidations);
  const showCompositePane =
    !isSolanaVenue && !miningModes && Boolean(tile.overlays?.compositePane);
  const showOiFundingPane =
    !isSolanaVenue && !miningModes && Boolean(tile.overlays?.oiFundingPane);
  const showCrossVenueOrders =
    !miningModes && tile.overlays?.crossVenueOrders !== false;
  const showEconomicCalendar = Boolean(tile.overlays?.economicCalendar);
  const calendarImpact: ChartTileCalendarImpact =
    tile.overlays?.calendarImpact === "high" ? "high" : "all";
  const showEstimatedLiqMap =
    !isSolanaVenue && !miningModes && Boolean(tile.overlays?.estimatedLiqMap);
  const showOnCandleFootprint =
    !isSolanaVenue && !miningModes && Boolean(tile.overlays?.onCandleFootprint);
  const showTaskOverlays =
    !miningModes &&
    tile.overlays?.taskOverlays !== false &&
    chartAppearance.events.showBotPins;
  const hideTradingOverlays = positionsHiddenLocal || snapshotHidePositions;
  const showPositions =
    !hideTradingOverlays &&
    tile.overlays?.positions !== false &&
    (Boolean(miningModes) || chartAppearance.trading.showPositionsAndOrders);
  const showOrders =
    !hideTradingOverlays &&
    tile.overlays?.openOrders !== false &&
    (Boolean(miningModes) || chartAppearance.trading.showPositionsAndOrders);
  const showTpSl =
    !miningModes && !hideTradingOverlays && tile.overlays?.tpSl !== false;
  const showClosedTrades =
    !hideTradingOverlays &&
    tile.overlays?.closedTrades !== false &&
    (Boolean(miningModes) || chartAppearance.trading.showPositionsAndOrders);
  const showSmcStructure = Boolean(tile.overlays?.smcStructure);
  const showFvgZones = Boolean(tile.overlays?.fvgZones);
  const showSessionSweeps = Boolean(tile.overlays?.sessionSweeps);
  const newsMode: ChartTileNewsMode = !showEvents
    ? "off"
    : (tile.overlays?.newsMode ?? "symbol");
  const volumeProfileMode: VolumeProfileMode =
    tile.overlays?.volumeProfile === "visible" ||
    tile.overlays?.volumeProfile === "session"
      ? tile.overlays.volumeProfile
      : "off";
  const activeLayerCount =
    (showHeatmap ? 1 : 0) +
    (showTPO ? 1 : 0) +
    (showLiquidations ? 1 : 0) +
    (showCompositePane ? 1 : 0) +
    (showOiFundingPane ? 1 : 0) +
    (volumeProfileMode !== "off" ? 1 : 0) +
    (showEconomicCalendar ? 1 : 0) +
    (showEstimatedLiqMap ? 1 : 0) +
    (showOnCandleFootprint ? 1 : 0) +
    (showSmcStructure ? 1 : 0) +
    (showFvgZones ? 1 : 0) +
    (showSessionSweeps ? 1 : 0) +
    (newsMode !== "off" ? 1 : 0);
  const baseAsset = useMemo(
    () => (isNativeSolMint ? "SOL" : baseAssetFromSymbol(tile.symbol)),
    [isNativeSolMint, tile.symbol],
  );
  const priceMode: "price" | "mcap" = isSolanaVenue
    ? (tile.priceMode ?? "price")
    : "price";
  const showSwapMarkers = tile.showSwapMarkers !== false;
  const activeProvider: SolanaOHLCVProviderId = tile.provider ?? "auto";

  const tileRef = useRef<HTMLElement | null>(null);
  const headerRef = useRef<HTMLElement | null>(null);
  const chartHandleRef = useRef<ChartAdapterHandle | null>(null);
  const openTextRef = useRef<HTMLElement | null>(null);
  const highTextRef = useRef<HTMLElement | null>(null);
  const lowTextRef = useRef<HTMLElement | null>(null);
  const priceTextRef = useRef<HTMLElement | null>(null);
  const pctTextRef = useRef<HTMLElement | null>(null);
  const volTextRef = useRef<HTMLSpanElement | null>(null);
  const posPnlRef = useRef<HTMLElement | null>(null);
  const candlesRef = useRef<Candle[]>([]);
  candlesRef.current = candles;
  const replayActiveRef = useRef(replayActive);
  replayActiveRef.current = replayActive;
  const seriesMetaRef = useRef(seriesMeta);
  seriesMetaRef.current = seriesMeta;
  const accountEquityUsdRef = useRef(accountEquityUsd);
  accountEquityUsdRef.current = accountEquityUsd;
  const volLabelRef = useRef(t("Vol"));
  volLabelRef.current = t("Vol");
  const historyLoadingRef = useRef(false);
  const hasMoreHistoryRef = useRef(true);
  const historyEpochRef = useRef(0);
  const historyAbortRef = useRef<AbortController | null>(null);
  const hiddenAtRef = useRef<number | null>(null);
  const lastRefreshNonceRef = useRef(refreshNonce);
  const lastVisNonceRef = useRef(visibilityNonce);

  const allVenueSet = useMemo(
    () => new Set<string>([...ALL_CHART_VENUES, "kraken"]),
    [],
  );
  const filteredEnabled = (enabledVenues ?? []).filter((v) =>
    allVenueSet.has(v.trim().toLowerCase()),
  );
  const baseVenues =
    filteredEnabled.length > 0 ? filteredEnabled : [...ALL_CHART_VENUES];
  const venueList = baseVenues.includes(tile.venue)
    ? baseVenues
    : [tile.venue, ...baseVenues];
  const isReadOnlyVenue = isReferenceOnlyVenue(tile.venue);
  const isFootprint =
    !miningModes && !isSolanaVenue && tile.style === "footprint";
  const activeDrawings = drawings ?? tile.drawings;
  const activeOrders = paperOrders ?? tile.paperOrders;
  // A follower keeps the same observations even if its provider reconnects or revises history.
  useEffect(() => {
    if (replayActive) return;
    if (replayCutoffTime == null) {
      if (pinnedHistory) setPinnedHistory(null);
      return;
    }
    if (!pinnedHistory && liveCandles.length)
      setPinnedHistory(
        pinReplayHistory(
          liveCandles,
          Math.floor(Date.now() / 1000),
          barSeconds,
        ),
      );
  }, [replayActive, replayCutoffTime, liveCandles, pinnedHistory, barSeconds]);
  const displayCandles = useMemo(() => {
    if (replayActive) {
      return sliceReplayCandles(candles, replayIndex);
    }
    if (replayCutoffTime !== null && replayCutoffTime !== undefined) {
      return sliceReplayCandlesByTime(
        pinnedHistory ?? [],
        replayCutoffTime,
        barSeconds,
      );
    }
    return candles;
  }, [
    candles,
    pinnedHistory,
    barSeconds,
    replayActive,
    replayIndex,
    replayCutoffTime,
  ]);
  const effectiveReplayView = replayActive || replayCutoffTime != null;
  const decisionTime = replayActive
    ? (displayCandles.at(-1)?.time ?? 0) + barSeconds
    : replayCutoffTime;
  const visibleFootprint = useMemo(() => {
    const bars = footprint?.bars ?? [];
    return decisionTime == null
      ? bars
      : bars.filter(
          (b) =>
            b.time + barSeconds <= decisionTime &&
            b.sourceKind !== "ohlcv_estimated",
        );
  }, [footprint, decisionTime, barSeconds]);
  const visibleHeatmap =
    decisionTime == null
      ? heatmap
      : heatmap?.source === "recorder-sqlite" && heatmap.to === decisionTime
        ? heatmap
        : null;

  const activeIndicators: ChartIndicatorEntry[] = useMemo(() => {
    if (tile.indicators && tile.indicators.length > 0) {
      return tile.indicators.slice(0, 6);
    }
    if (tile.scriptId) {
      return [{ scriptId: tile.scriptId, visible: true }];
    }
    return [];
  }, [tile.indicators, tile.scriptId]);

  const activeScriptIdsKey = activeIndicators.map((i) => i.scriptId).join("|");
  const activeIndicatorsParamsKey = useMemo(
    () =>
      JSON.stringify(
        activeIndicators.map((i) => ({
          id: i.scriptId,
          p: i.params ?? null,
          c: i.color ?? null,
        })),
      ),
    [activeIndicators],
  );
  const activeIndicatorsCountRef = useRef(0);
  activeIndicatorsCountRef.current = activeIndicators.length;
  const lastLiveIndSyncAtRef = useRef(0);
  const lastScriptEvalAtRef = useRef(0);
  const lastScriptEvalCloseRef = useRef(0);
  const [intraBarEvalTick, setIntraBarEvalTick] = useState(0);
  // Key server-side /lab/eval strictly on bar count + latest bar open time (plus throttled major intra-bar delta),
  // avoiding a 1.5s full-2000-bar POST storm on every candle price tick.
  const candlesEvalKey = useMemo(() => {
    if (displayCandles.length === 0) return "0";
    const last = displayCandles[displayCandles.length - 1];
    return `${displayCandles.length}:${last.time}:${effectiveReplayView ? "replay" : intraBarEvalTick}`;
  }, [displayCandles, effectiveReplayView, intraBarEvalTick]);

  function setTileIndicators(
    next: ChartIndicatorEntry[],
    lastSelectedId?: string,
  ) {
    const clean = next.slice(0, 6);
    const nextPrimary =
      lastSelectedId && clean.some((i) => i.scriptId === lastSelectedId)
        ? lastSelectedId
        : clean[clean.length - 1]?.scriptId;
    onChangeTile({
      ...tile,
      indicators: clean.length > 0 ? clean : undefined,
      scriptId: nextPrimary,
    });
  }

  function toggleTileIndicator(scriptId: string) {
    const exists = activeIndicators.some((i) => i.scriptId === scriptId);
    if (exists) {
      setTileIndicators(
        activeIndicators.filter((i) => i.scriptId !== scriptId),
      );
    } else {
      setTileIndicators(
        [...activeIndicators, { scriptId, visible: true }].slice(-6),
        scriptId,
      );
    }
  }

  const { scriptTimes, scriptPlots, scriptSignals } = useMemo(() => {
    if (indicatorsHidden) {
      return {
        scriptTimes: [] as number[],
        scriptPlots: [] as ScriptPlotSeries[],
        scriptSignals: [] as ScriptSignalMarker[],
      };
    }
    let baseTimes: number[] = [];
    const mergedPlots: ScriptPlotSeries[] = [];
    const mergedSignals: ScriptSignalMarker[] = [];
    const mcapFactor =
      isSolanaVenue && priceMode === "mcap" && (seriesMeta?.supply ?? 0) > 0
        ? seriesMeta!.supply!
        : 1;
    for (const ind of activeIndicators) {
      if (!ind.visible) continue;
      const ev = evalByScript[ind.scriptId];
      if (!ev) continue;
      if (baseTimes.length === 0 && ev.times.length > 0) {
        baseTimes = ev.times;
      }
      for (const pl of ev.plots) {
        const isOsc = Boolean(pl.pane && pl.pane !== "overlay");
        const scaledValues =
          !isOsc && mcapFactor !== 1
            ? pl.values.map((v) =>
                typeof v === "number" && Number.isFinite(v)
                  ? v * mcapFactor
                  : v,
              )
            : pl.values;
        mergedPlots.push({
          ...pl,
          values: scaledValues,
          ...(isOsc ? { pane: `${ind.scriptId}:${pl.pane}` } : {}),
          ...(ind.color ? { color: ind.color } : {}),
        });
      }
      for (const sg of ev.signals) {
        mergedSignals.push(sg);
      }
    }
    return {
      scriptTimes: baseTimes,
      scriptPlots: mergedPlots,
      scriptSignals: mergedSignals,
    };
  }, [
    activeIndicators,
    evalByScript,
    indicatorsHidden,
    isSolanaVenue,
    priceMode,
    seriesMeta?.supply,
  ]);

  const displayScript = useMemo(() => {
    if (!effectiveReplayView) {
      return {
        times: scriptTimes,
        plots: scriptPlots,
        signals: scriptSignals,
      };
    }
    const cutoff = displayCandles.at(-1)?.time ?? Number.NEGATIVE_INFINITY;
    return sliceReplayScriptData(
      scriptTimes,
      scriptPlots,
      scriptSignals,
      cutoff,
    );
  }, [
    displayCandles,
    effectiveReplayView,
    isFootprint,
    replayActive,
    scriptPlots,
    scriptSignals,
    scriptTimes,
  ]);
  const displayOrders = useMemo(() => {
    if (!effectiveReplayView) return activeOrders;
    if (!replayActive || !replaySim.position) return [];
    const replayPreview: PaperOrderPreview = {
      id: `replay-pos-${tile.id}`,
      side: replaySim.position.side === "long" ? "buy" : "sell",
      price: replaySim.position.entryPrice,
      size: replaySim.position.qty,
      label: `REPLAY ${replaySim.position.side.toUpperCase()}`,
    };
    return [replayPreview];
  }, [
    activeOrders,
    effectiveReplayView,
    replayActive,
    replaySim.position,
    tile.id,
  ]);
  const safeCoinId = effectiveHyperliquidTileCoinId(tile);

  const tileLivePos = useMemo(() => {
    const vLow = tile.venue
      .trim()
      .toLowerCase()
      .replace(/_testnet$/, "");
    if (vLow !== "hyperliquid" && vLow !== "lighter") return null;
    return (
      venuePositions.find(
        (p) =>
          p.quantity > 0 &&
          (!p.venue ||
            p.venue
              .trim()
              .toLowerCase()
              .replace(/_testnet$/, "") === vLow) &&
          matchInstrumentSymbol(
            vLow,
            tile.symbol,
            p.symbol,
            vLow === "hyperliquid" ? safeCoinId : undefined,
          ),
      ) ?? null
    );
  }, [safeCoinId, tile.symbol, tile.venue, venuePositions]);

  const tilePaperPos = useMemo(() => {
    if (tileLivePos) return null;
    const vLow = tile.venue
      .trim()
      .toLowerCase()
      .replace(/_testnet$/, "");
    return (
      paperPositions.find(
        (p) =>
          p.status === "open" &&
          p.quantity > 0 &&
          p.venue
            .trim()
            .toLowerCase()
            .replace(/_testnet$/, "") === vLow &&
          matchInstrumentSymbol(vLow, tile.symbol, p.symbol, safeCoinId),
      ) ?? null
    );
  }, [paperPositions, safeCoinId, tile.symbol, tile.venue, tileLivePos]);
  const tileLivePosRef = useRef(tileLivePos);
  tileLivePosRef.current = tileLivePos;
  const tilePaperPosRef = useRef(tilePaperPos);
  tilePaperPosRef.current = tilePaperPos;

  const overlayCount = activeDrawings.length + activeOrders.length;
  const captureChartImageRef = useRef<
    () => Promise<AgentV2ImageAttachment | null>
  >(async () => null);
  captureChartImageRef.current = async () => {
    const srcCanvas = chartHandleRef.current?.takeScreenshot();
    if (!srcCanvas || srcCanvas.width <= 0 || srcCanvas.height <= 0) {
      return null;
    }
    const maxW = 1280;
    const scale = srcCanvas.width > maxW ? maxW / srcCanvas.width : 1;
    const w = Math.max(1, Math.round(srcCanvas.width * scale));
    const h = Math.max(1, Math.round(srcCanvas.height * scale));
    const outCanvas = document.createElement("canvas");
    outCanvas.width = w;
    outCanvas.height = h;
    const ctx2d = outCanvas.getContext("2d");
    if (!ctx2d) return null;
    ctx2d.drawImage(srcCanvas, 0, 0, w, h);
    let dataUri = outCanvas.toDataURL("image/jpeg", 0.84);
    let mediaType = "image/jpeg";
    if (dataUri.length > 1_200_000) {
      dataUri = outCanvas.toDataURL("image/jpeg", 0.65);
    }
    const commaIdx = dataUri.indexOf(",");
    const base64Data = commaIdx >= 0 ? dataUri.slice(commaIdx + 1) : dataUri;
    return {
      mediaType,
      data: base64Data,
      label: `${tile.symbol} ${tile.interval}`,
    };
  };
  const stableCaptureChartImage = useRef<
    () => Promise<AgentV2ImageAttachment | null>
  >(() => captureChartImageRef.current());
  const onActiveDataChangeRef = useRef(onActiveDataChange);
  onActiveDataChangeRef.current = onActiveDataChange;
  const focusedReplayIdRef = useRef<string>("");
  const replayBackfillIdRef = useRef<string>("");
  const journalOverlayMatch = useMemo(() => {
    if (!journalReplayOverlay) return null;
    if (
      journalReplayOverlay.venue &&
      journalReplayOverlay.venue !== "paper" &&
      journalReplayOverlay.venue !== tile.venue
    ) {
      return null;
    }
    if (
      journalReplayOverlay.symbol.toUpperCase() !== tile.symbol.toUpperCase()
    ) {
      return null;
    }
    return journalReplayOverlay;
  }, [journalReplayOverlay, tile.symbol, tile.venue]);
  useEffect(() => {
    if (!journalOverlayMatch) {
      focusedReplayIdRef.current = "";
      replayBackfillIdRef.current = "";
      return;
    }
    if (displayCandles.length === 0) return;
    const normSec = (v: number) =>
      v > 1_000_000_000_000 ? Math.floor(v / 1000) : Math.floor(v);
    const entrySec = normSec(journalOverlayMatch.createdAt || 0);
    const exitSec = normSec(
      journalOverlayMatch.closedAt || journalOverlayMatch.createdAt || 0,
    );
    const earliestLoaded = displayCandles[0]?.time ?? 0;

    // Auto-backfill historical candles when replayed trade precedes the currently loaded bar window.
    if (
      !externalSeries &&
      entrySec > 0 &&
      earliestLoaded > 0 &&
      entrySec < earliestLoaded &&
      replayBackfillIdRef.current !== journalOverlayMatch.id &&
      core.mode === "ready"
    ) {
      replayBackfillIdRef.current = journalOverlayMatch.id;
      const span = Math.max(3600, Math.abs(exitSec - entrySec));
      const pad = Math.max(span * 2, 14400);
      const fromSec = Math.max(1, entrySec - pad);
      const toSec = Math.max(exitSec + pad, earliestLoaded);
      const targetSymbol = safeCoinId || tile.symbol;
      const ac = new AbortController();
      void fetchCandles(
        core,
        tile.venue,
        targetSymbol,
        tile.interval,
        tile.style,
        500,
        ac.signal,
        {
          from: fromSec,
          to: toSec,
          pool: isSolanaVenue ? tile.pool : undefined,
          mode: isSolanaVenue ? priceMode : undefined,
          provider: isSolanaVenue ? activeProvider : undefined,
          network:
            tile.venue.trim().toLowerCase() === "hyperliquid" ||
            tile.venue.trim().toLowerCase() === "lighter"
              ? hlNetwork
              : undefined,
        },
      )
        .then((res) => {
          if (ac.signal.aborted || !res.candles.length) return;
          setCandles((prev) => mergeCandlesAscending(res.candles, prev, 2000));
          focusedReplayIdRef.current = "";
        })
        .catch(() => {});
      return () => ac.abort();
    }

    if (focusedReplayIdRef.current === journalOverlayMatch.id) return;
    focusedReplayIdRef.current = journalOverlayMatch.id;
    const timer = window.setTimeout(() => {
      chartHandleRef.current?.focusTimeRange(
        journalOverlayMatch.createdAt,
        journalOverlayMatch.closedAt || journalOverlayMatch.createdAt,
      );
    }, 60);
    return () => window.clearTimeout(timer);
  }, [
    activeProvider,
    core,
    displayCandles,
    hlNetwork,
    isSolanaVenue,
    journalOverlayMatch,
    priceMode,
    safeCoinId,
    tile.interval,
    tile.pool,
    tile.style,
    tile.symbol,
    tile.venue,
  ]);
  const selectedDrawing = useMemo(
    () =>
      selectedDrawingId
        ? (activeDrawings.find((d) => d.id === selectedDrawingId) ?? null)
        : null,
    [activeDrawings, selectedDrawingId],
  );
  useEffect(() => {
    setDrawingLabelDraft(selectedDrawing?.label ?? "");
    setDrawingP1Draft(selectedDrawing ? String(selectedDrawing.p1.price) : "");
    setDrawingP2Draft(
      selectedDrawing?.p2 ? String(selectedDrawing.p2.price) : "",
    );
    setDrawingP3Draft(
      selectedDrawing?.p3 ? String(selectedDrawing.p3.price) : "",
    );
  }, [
    selectedDrawing?.id,
    selectedDrawing?.label,
    selectedDrawing?.p1.price,
    selectedDrawing?.p2?.price,
    selectedDrawing?.p3?.price,
  ]);
  useEffect(() => {
    if (selectedDrawingId && !selectedDrawing) {
      setSelectedDrawingId(null);
    }
  }, [selectedDrawingId, selectedDrawing]);

  useEffect(() => {
    const el = tileRef.current;
    if (
      !isMini ||
      isExpanded ||
      typeof IntersectionObserver === "undefined" ||
      !el
    ) {
      setInViewport(true);
      return;
    }
    const io = new IntersectionObserver(
      (entries) => {
        if (entries[0]) {
          setInViewport(entries[0].isIntersecting);
        }
      },
      { rootMargin: "120px" },
    );
    io.observe(el);
    return () => io.disconnect();
  }, [isMini, isExpanded]);

  useEffect(() => {
    const el = tileRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const sync = (w: number) => {
      const desktop =
        typeof window === "undefined" ? true : window.innerWidth > 768;
      const isNarrow = desktop && w > 0 && w < 340;
      setNarrowChartTools((prev) => (prev === isNarrow ? prev : isNarrow));
      if (!isNarrow) {
        setOpenMenu((m) => (m === "moreTools" ? null : m));
      }
    };
    sync(el.getBoundingClientRect().width);
    const ro = new ResizeObserver((entries) => {
      sync(entries[0]?.contentRect.width ?? 0);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const effectiveActive =
    useMarketPaneVisible() &&
    !isSoloHidden &&
    (!isMini || inViewport || isExpanded);
  const liveActive = effectiveActive && !effectiveReplayView;

  const handleDeleteSingleDrawing = (drawingId: string) => {
    if (onDeleteDrawing) {
      onDeleteDrawing(drawingId);
    } else {
      onChangeTile({
        ...tile,
        drawings: tile.drawings.filter((d) => d.id !== drawingId),
      });
    }
    if (selectedDrawingId === drawingId) {
      setSelectedDrawingId(null);
    }
  };

  useEffect(() => {
    if (!active) return;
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
      if (
        (e.key === "Delete" || e.key === "Backspace") &&
        selectedDrawingId &&
        !effectiveDrawingsLocked
      ) {
        e.preventDefault();
        handleDeleteSingleDrawing(selectedDrawingId);
        return;
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "z") {
        e.preventDefault();
        if (e.shiftKey) {
          onRedoDrawing?.();
        } else {
          onUndoDrawing?.();
        }
        return;
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "y") {
        e.preventDefault();
        onRedoDrawing?.();
        return;
      }
      if (e.key === "Enter" && tool !== "none") {
        if (chartHandleRef.current?.finishPendingDrawing?.()) {
          e.preventDefault();
          return;
        }
      }
      if (e.key === "Escape") {
        if (chartHandleRef.current?.cancelPendingDrawing?.()) {
          e.preventDefault();
          return;
        }
        if (selectedDrawingId || measureReadout || tool !== "none") {
          setSelectedDrawingId(null);
          setMeasureReadout(null);
          setTool("none");
        }
        return;
      }
      if (!effectiveDrawingsLocked) {
        const shortcutTool = resolveDrawingShortcut(e);
        if (shortcutTool) {
          e.preventDefault();
          setTool(shortcutTool);
          setMeasureReadout(null);
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [
    active,
    effectiveDrawingsLocked,
    selectedDrawingId,
    measureReadout,
    tool,
  ]);

  const latestRR = useMemo(() => {
    for (let i = activeDrawings.length - 1; i >= 0; i--) {
      const d = activeDrawings[i];
      if ((d.kind === "long_rr" || d.kind === "short_rr") && d.p2) {
        const side: "buy" | "sell" = d.kind === "long_rr" ? "buy" : "sell";
        const pts = normalizeRiskRewardPoints(side, d.p1, d.p2, d.p3);
        const plan = computeRiskRewardPlan({
          side,
          entry: pts.entry,
          stop: pts.stop,
          target: pts.target,
          equityUsd: accountEquityUsd,
          riskPct: rrRiskPct,
        });
        return { drawing: d, side, pts, plan };
      }
    }
    return null;
  }, [activeDrawings, accountEquityUsd, rrRiskPct]);
  const seriesKey = `${tile.venue}:${hlNetwork}:${tile.symbol}:${safeCoinId ?? ""}:${tile.interval}:${tile.style}:${tile.pool ?? ""}:${priceMode}:${activeProvider}`;

  const matchedHlInstrument = useMemo(() => {
    if (tile.venue.trim().toLowerCase() !== "hyperliquid") return null;
    return (
      hlInstruments.find((it) =>
        matchInstrumentSymbol(
          "hyperliquid",
          tile.symbol,
          it.symbol,
          safeCoinId,
          it.coinId,
        ),
      ) ?? null
    );
  }, [hlInstruments, safeCoinId, tile.symbol, tile.venue]);

  const crossVenueHlMatch = useMemo(
    () =>
      matchCrossVenueHyperliquidInstrument(
        tile.venue,
        tile.symbol,
        hlInstruments,
      ),
    [hlInstruments, tile.symbol, tile.venue],
  );

  const formatTileAxisVal = (val: number) =>
    priceMode === "mcap" ? formatCompactMarketCap(val) : formatMarketPrice(val);

  const toUnitPrice = (axisVal: number) =>
    axisPriceToUnitPrice(
      axisVal,
      isSolanaVenue,
      priceMode,
      seriesMetaRef.current?.supply ?? 0,
    );

  const handleAddDrawingWithAlert = (d: ChartDrawing) => {
    const unitThreshold = toUnitPrice(d.p1.price);
    const enrichedDrawing: ChartDrawing =
      d.kind === "alert_line" && !d.label
        ? { ...d, label: `ALERT ${formatMarketPrice(unitThreshold)}` }
        : d;
    if (onAddDrawing) onAddDrawing(enrichedDrawing);
    else {
      onChangeTile({
        ...tile,
        drawings: [...tile.drawings, enrichedDrawing].slice(-32),
      });
    }
    if (enrichedDrawing.kind === "alert_line") {
      const isAbove =
        latest && Number.isFinite(latest.close)
          ? enrichedDrawing.p1.price >= latest.close
          : true;
      if (core.mode === "ready") {
        void saveEventTrigger(core, {
          id: `alert-${enrichedDrawing.id}`.slice(0, 64),
          name: `${tile.symbol} @ ${formatMarketPrice(unitThreshold)}`.slice(
            0,
            64,
          ),
          kind: "price",
          enabled: true,
          cooldownSeconds: 60,
          condition: {
            venue: tile.venue,
            symbol: tile.symbol,
            interval: tile.interval,
            drawingId: enrichedDrawing.id,
            comparator: isAbove ? "cross_above" : "cross_below",
            threshold: unitThreshold,
          },
          action: {
            type: "notify",
            sendTelegram: true,
            severity: "warn",
          },
        })
          .then(() => {
            onNotifyBanner?.(
              `${t("Alert armed")}: ${tile.symbol} @ ${formatTileAxisVal(enrichedDrawing.p1.price)}`,
            );
          })
          .catch(() => {});
      } else {
        onNotifyBanner?.(
          `${t("Alert armed")}: ${tile.symbol} @ ${formatTileAxisVal(enrichedDrawing.p1.price)}`,
        );
      }
    }
  };

  const activePool = useMemo(() => {
    if (!solanaPools.length) return null;
    if (tile.pool) {
      const hit = solanaPools.find((p) => p.address === tile.pool);
      if (hit) return hit;
    }
    return solanaPools[0];
  }, [solanaPools, tile.pool]);

  useEffect(() => {
    historyEpochRef.current += 1;
    historyAbortRef.current?.abort();
    historyAbortRef.current = null;
    setPendingModify((prev) => {
      prev?.revert();
      return null;
    });
    setReverseConfirmKey(null);
    hasMoreHistoryRef.current = true;
    historyLoadingRef.current = false;
  }, [seriesKey]);

  useEffect(
    () => () => {
      historyEpochRef.current += 1;
      historyAbortRef.current?.abort();
      historyAbortRef.current = null;
    },
    [],
  );

  useEffect(() => {
    const onVis = () => {
      if (document.hidden) {
        hiddenAtRef.current = Date.now();
        return;
      }
      if (hiddenAtRef.current && Date.now() - hiddenAtRef.current > 45_000) {
        setVisibilityNonce((n) => n + 1);
      }
      hiddenAtRef.current = null;
    };
    document.addEventListener("visibilitychange", onVis);
    return () => document.removeEventListener("visibilitychange", onVis);
  }, []);

  useEffect(() => {
    if (!pendingModify) return;
    const onEsc = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        pendingModify.revert();
        setPendingModify(null);
      }
    };
    document.addEventListener("keydown", onEsc);
    return () => document.removeEventListener("keydown", onEsc);
  }, [pendingModify]);

  useEffect(() => {
    if (!openMenu && !canvasCtxMenu) return;
    const onDocDown = (e: Event) => {
      if (
        canvasCtxMenu &&
        !(
          e.target instanceof Element &&
          e.target.closest(`[data-testid="chart-context-menu-${tile.id}"]`)
        )
      ) {
        setCanvasCtxMenu(null);
      }
      if (!openMenu) return;
      if (headerRef.current?.contains(e.target as Node)) return;
      if (
        e.target instanceof Element &&
        e.target.closest(
          ".trd-overlays-popover, [data-testid^='chart-overlays-btn-']",
        )
      ) {
        return;
      }
      setOpenMenu(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setOpenMenu(null);
        setCanvasCtxMenu(null);
      }
    };
    document.addEventListener("pointerdown", onDocDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDocDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [canvasCtxMenu, openMenu, tile.id]);

  useEffect(() => {
    if (core.mode !== "ready" || !isSolanaVenue || !tile.symbol.trim()) {
      setSolanaPools([]);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchSolanaPools(core, tile.symbol, controller.signal)
      .then((pools) => {
        if (mounted) setSolanaPools(pools);
      })
      .catch(() => {
        if (mounted) setSolanaPools([]);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core, core.mode, isSolanaVenue, tile.symbol]);

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !isSolanaVenue ||
      !showSwapMarkers ||
      !BASE58_MINT_RE.test(tile.symbol.trim())
    ) {
      setSolanaMarkers(null);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchSolanaSwapMarkers(
      core,
      activeSolanaWalletId || "all",
      tile.symbol,
      200,
      controller.signal,
    )
      .then((res) => {
        if (mounted) setSolanaMarkers(res);
      })
      .catch(() => {
        if (mounted) setSolanaMarkers(null);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [
    activeSolanaWalletId,
    core,
    core.mode,
    isSolanaVenue,
    showSwapMarkers,
    swapMarkerRefreshNonce,
    tile.symbol,
  ]);

  useEffect(() => {
    if (!effectiveActive) return;
    setFootprint(null);
    setError("");
    if (externalSeries && !isFootprint) {
      setLoading(false);
      setSeriesMeta(null);
      setSourceLabel("");
      return;
    }
    if (core.mode !== "ready") {
      setCandles([]);
      setSeriesMeta(null);
      setLoading(false);
      setSourceLabel("offline");
      return;
    }
    const controller = new AbortController();
    let mounted = true;

    const vTileLow = tile.venue.trim().toLowerCase();
    const isHlTile = vTileLow === "hyperliquid" || vTileLow === "lighter";
    if (isFootprint) {
      setCandles([]);
      setSeriesMeta(null);
      setLoading(true);
      setSourceLabel("loading");
      fetchFootprint(
        core,
        tile.venue,
        tile.symbol,
        tile.interval,
        24,
        controller.signal,
        { network: isHlTile ? hlNetwork : undefined },
      )
        .then((res) => {
          if (!mounted) return;
          setFootprint(res);
          setLoading(false);
          setSourceLabel(
            res.fixture ? t("Preview") : venueDisplayName(tile.venue),
          );
        })
        .catch((err) => {
          if (!mounted || controller.signal.aborted) return;
          setLoading(false);
          setError(
            err instanceof Error ? err.message : "Failed to load footprint",
          );
        });
    } else {
      const cOpts = {
        pool: isSolanaVenue ? tile.pool : undefined,
        mode: isSolanaVenue ? priceMode : undefined,
        provider: isSolanaVenue ? activeProvider : undefined,
        network: isHlTile ? hlNetwork : undefined,
      };
      const cKey = candleCacheKey(
        tile.venue,
        tile.symbol,
        tile.interval,
        tile.style,
        cOpts,
      );
      const forceRefresh = refreshNonce !== lastRefreshNonceRef.current;
      lastRefreshNonceRef.current = refreshNonce;
      const visCatchup = visibilityNonce !== lastVisNonceRef.current;
      lastVisNonceRef.current = visibilityNonce;
      const cached =
        !forceRefresh && !visCatchup ? candleSeriesCache.get(cKey) : null;
      if (cached && cached.series.candles.length > 0) {
        const { candles: cachedBars, ...restMeta } = cached.series;
        setCandles(cachedBars);
        setSeriesMeta(restMeta);
        setLoading(false);
        setSourceLabel(
          restMeta.fixture || restMeta.provider === "fixture"
            ? t("Preview")
            : restMeta.provider
              ? BYOK_PROVIDER_LABELS[
                  restMeta.provider as SolanaOHLCVProviderId
                ] || restMeta.provider
              : venueDisplayName(tile.venue),
        );
        if (cached.fresh) {
          return () => {
            mounted = false;
            controller.abort();
          };
        }
      } else {
        setCandles([]);
        setSeriesMeta(null);
        setLoading(true);
        setSourceLabel("loading");
      }

      const targetSymbol = safeCoinId || tile.symbol;

      fetchCandles(
        core,
        tile.venue,
        targetSymbol,
        tile.interval,
        tile.style,
        isMini && !isExpanded ? 160 : 500,
        controller.signal,
        cOpts,
      )
        .then((res) => {
          if (!mounted) return;
          const { candles: nextBars, ...restMeta } = res;
          candleSeriesCache.set(cKey, res);
          setCandles(nextBars);
          setSeriesMeta(restMeta);
          setLoading(false);
          setSourceLabel(
            restMeta.fixture || restMeta.provider === "fixture"
              ? t("Preview")
              : restMeta.provider
                ? BYOK_PROVIDER_LABELS[
                    restMeta.provider as SolanaOHLCVProviderId
                  ] || restMeta.provider
                : venueDisplayName(tile.venue),
          );
        })
        .catch((err) => {
          if (!mounted || controller.signal.aborted) return;
          setLoading(false);
          if (!cached) {
            setError(
              err instanceof Error ? err.message : "Failed to load candles",
            );
          }
        });
    }

    return () => {
      mounted = false;
      controller.abort();
    };
  }, [
    activeProvider,
    externalSeries,
    core,
    core.mode,
    core.request,
    hlNetwork,
    isFootprint,
    isSolanaVenue,
    priceMode,
    refreshNonce,
    safeCoinId,
    tile.interval,
    tile.pool,
    tile.style,
    tile.symbol,
    tile.venue,
    visibilityNonce,
    effectiveActive,
  ]);

  useEffect(() => {
    if (!streamClient || core.mode !== "ready" || !liveActive) return;
    const streamVenue = effectiveHyperliquidStreamVenue(tile.venue, hlNetwork);
    const streamSymbol = safeCoinId || tile.symbol;
    if (isFootprint) {
      return streamClient.subscribe(
        `footprint:${streamVenue}:${streamSymbol}:${tile.interval}`,
        (msg) => {
          const bar = msg.payload as FootprintBar | undefined;
          if (!bar || typeof bar.time !== "number") return;
          setFootprint((prev) => {
            if (!prev) return prev;
            const bars = [...prev.bars];
            const idx = bars.findIndex((b) => b.time === bar.time);
            if (idx >= 0) bars[idx] = bar;
            else bars.push(bar);
            return { ...prev, bars: bars.slice(-48) };
          });
        },
      );
    }
    if (externalSeries) return;
    const topic = `candle:${streamVenue}:${streamSymbol}:${tile.interval}:${tile.style}`;
    return streamClient.subscribe(topic, (msg) => {
      const payload = msg.payload as
        Candle | { candles?: Candle[] } | undefined;
      if (!payload) return;
      const sup = seriesMetaRef.current?.supply ?? 0;
      const scaleTick = (c: Candle): Candle =>
        isSolanaVenue && priceMode === "mcap" && sup > 0
          ? scaleCandleByFactor(c, sup)
          : c;
      if ("candles" in payload && Array.isArray(payload.candles)) {
        if (payload.candles.length > 0) {
          const incoming = payload.candles.map(scaleTick);
          setCandles((prev) => mergeCandlesAscending(prev, incoming, 2000));
        }
        return;
      }
      if ("close" in payload && typeof payload.close === "number") {
        if (replayActiveRef.current) return;
        // Always feed raw unit price (never MCap-scaled) into LivePriceStore so Top Bar,
        // Order Ticket, Positions, Watchlist, and inline pills stay 1:1 with the chart.
        if (payload.close > 0) {
          livePriceStore.updatePrice(tile.venue, tile.symbol, payload.close, {
            coinId: safeCoinId,
            network:
              tile.venue.trim().toLowerCase() === "hyperliquid" ||
              tile.venue.trim().toLowerCase() === "lighter"
                ? hlNetwork
                : undefined,
            source: "candle",
          });
        }
        const scaled = scaleTick(payload);
        const prevLast = candlesRef.current[candlesRef.current.length - 1];
        const isNewBar = Boolean(prevLast && scaled.time > prevLast.time);
        const nowMs = Date.now();
        if (candlesRef.current.length > 0) {
          chartHandleRef.current?.updateCandle(scaled);
        }
        if (
          isNewBar ||
          (activeIndicatorsCountRef.current > 0 &&
            nowMs - lastLiveIndSyncAtRef.current >= 5000)
        ) {
          lastLiveIndSyncAtRef.current = nowMs;
          setCandles((prev) => mergeCandlesAscending(prev, [scaled], 2000));
        }
        if (activeIndicatorsCountRef.current > 0 && scaled.close > 0) {
          const prevEvalClose = lastScriptEvalCloseRef.current;
          const relDelta =
            prevEvalClose > 0
              ? Math.abs(scaled.close - prevEvalClose) / prevEvalClose
              : 1;
          if (
            !isNewBar &&
            relDelta >= 0.0015 &&
            nowMs - lastScriptEvalAtRef.current >= 12_000
          ) {
            lastScriptEvalAtRef.current = nowMs;
            lastScriptEvalCloseRef.current = scaled.close;
            setIntraBarEvalTick((n) => n + 1);
          } else if (isNewBar) {
            lastScriptEvalAtRef.current = nowMs;
            lastScriptEvalCloseRef.current = scaled.close;
          }
        }
        const fmtVal = (v: number) =>
          priceMode === "mcap"
            ? formatCompactMarketCap(v)
            : formatMarketPrice(v);
        latestBarTimeRef.current = scaled.time;
        if (hoveringBarTimeRef.current === null) {
          setTextSafe(openTextRef.current, fmtVal(scaled.open));
          setTextSafe(highTextRef.current, fmtVal(scaled.high));
          setTextSafe(lowTextRef.current, fmtVal(scaled.low));
          setTextSafe(priceTextRef.current, fmtVal(scaled.close));
          if (pctTextRef.current) {
            const tickPct =
              scaled.open > 0
                ? ((scaled.close - scaled.open) / scaled.open) * 100
                : 0;
            setTextSafe(
              pctTextRef.current,
              `${tickPct >= 0 ? "+" : ""}${tickPct.toFixed(2)}%`,
            );
            pctTextRef.current.className = `mono ${tickPct >= 0 ? "wt-pos" : "wt-neg"}`;
          }
          setTextSafe(
            volTextRef.current,
            `${volLabelRef.current} ${formatCompactVolume(scaled.volume)}`,
          );
        }
        const livePos = tileLivePosRef.current;
        const paperPos = tilePaperPosRef.current;
        if (posPnlRef.current && (livePos || paperPos)) {
          const pnl = livePos
            ? (livePos.side.toLowerCase() === "long"
                ? scaled.close - livePos.entryPrice
                : livePos.entryPrice - scaled.close) * livePos.quantity
            : paperPos
              ? (paperPos.side === "buy"
                  ? scaled.close - paperPos.entryPrice
                  : paperPos.entryPrice - scaled.close) * paperPos.quantity
              : 0;
          setTextSafe(
            posPnlRef.current,
            `${pnl >= 0 ? "+" : "-"}$${Math.abs(pnl).toFixed(2)}`,
          );
          posPnlRef.current.className = `mono ${pnl >= 0 ? "wt-pos" : "wt-neg"}`;
        }
      }
    });
  }, [
    externalSeries,
    streamClient,
    core.mode,
    isSolanaVenue,
    hlNetwork,
    priceMode,
    safeCoinId,
    tile.venue,
    tile.symbol,
    tile.interval,
    tile.style,
    isFootprint,
    liveActive,
  ]);

  useEffect(() => {
    const ids = activeScriptIdsKey ? activeScriptIdsKey.split("|") : [];
    if (
      ids.length === 0 ||
      ((externalSeries || effectiveReplayView) && displayCandles.length < 30) ||
      core.mode !== "ready" ||
      isFootprint ||
      tile.venue.trim().toLowerCase() === "fred"
    ) {
      setEvalByScript({});
      return;
    }
    const controller = new AbortController();
    let cancelled = false;
    const evalLimit = Math.min(2000, Math.max(300, candlesRef.current.length));
    // Evaluate the recorder's own OHLCV sequence. Strip ledger metadata and never
    // fall back to the auxiliary venue behind order flow tools.
    const chartBars =
      externalSeries || effectiveReplayView
        ? displayCandles
            .slice(-300)
            .map(({ time, availableAt, open, high, low, close, volume }) => ({
              time,
              availableAt,
              open,
              high,
              low,
              close,
              volume,
            }))
        : undefined;
    const evalVenue = effectiveHyperliquidStreamVenue(tile.venue, hlNetwork);
    const evalSymbol = safeCoinId || tile.symbol;
    const timer = window.setTimeout(() => {
      void Promise.all(
        ids.map(async (sid) => {
          const entry = activeIndicators.find((i) => i.scriptId === sid);
          try {
            const res = await evaluateLabIndicator(
              core,
              {
                scriptId: sid,
                venue: evalVenue,
                symbol: evalSymbol,
                interval: tile.interval,
                limit: evalLimit,
                chartBars,
                params: entry?.params,
              },
              controller.signal,
            );
            return [
              sid,
              {
                times: res.times ?? [],
                plots: res.plots ?? [],
                signals: res.signals ?? [],
              },
            ] as const;
          } catch {
            return [sid, { times: [], plots: [], signals: [] }] as const;
          }
        }),
      ).then((entries) => {
        if (cancelled) return;
        setEvalByScript(Object.fromEntries(entries));
      });
    }, 220);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    activeScriptIdsKey,
    activeIndicatorsParamsKey,
    externalSeries,
    effectiveReplayView,
    candlesEvalKey,
    core.mode,
    core.request,
    hlNetwork,
    safeCoinId,
    tile.venue,
    tile.symbol,
    tile.interval,
    isFootprint,
  ]);

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !showHeatmap ||
      isFootprint ||
      !effectiveActive
    ) {
      setHeatmap(null);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    const vLow = tile.venue.trim().toLowerCase();
    const isHl = vLow === "hyperliquid" || vLow === "lighter";
    fetchOrderbookHeatmap(
      core,
      tile.venue,
      tile.symbol,
      48,
      controller.signal,
      {
        network: isHl ? hlNetwork : undefined,
        to: decisionTime ?? undefined,
      },
    )
      .then((res) => {
        if (mounted) setHeatmap(res);
      })
      .catch(() => {
        if (mounted) setHeatmap(null);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [
    core.mode,
    core.request,
    hlNetwork,
    showHeatmap,
    decisionTime,
    isFootprint,
    tile.venue,
    tile.symbol,
    effectiveActive,
  ]);

  useEffect(() => {
    if (
      effectiveReplayView ||
      !streamClient ||
      core.mode !== "ready" ||
      !showHeatmap ||
      isFootprint ||
      !effectiveActive
    ) {
      return;
    }
    const streamVenue = effectiveHyperliquidStreamVenue(tile.venue, hlNetwork);
    const streamSymbol = safeCoinId || tile.symbol;
    let lastHmWsAt = 0;
    return streamClient.subscribe(
      `heatmap:${streamVenue}:${streamSymbol}`,
      (msg) => {
        const snap = msg.payload as OrderBookSnapshot | undefined;
        if (snap?.source === "sequence-gap") {
          lastHmWsAt = 0;
          setHeatmap(
            mergeBookSnapshotIntoHeatmap(null, snap, tile.venue, tile.symbol),
          );
          return;
        }
        if (!snap || !Array.isArray(snap.bids) || !Array.isArray(snap.asks))
          return;
        const now = Date.now();
        if (now - lastHmWsAt < 1000) return;
        lastHmWsAt = now;
        setHeatmap((prev) =>
          mergeBookSnapshotIntoHeatmap(prev, snap, tile.venue, tile.symbol),
        );
      },
    );
  }, [
    streamClient,
    effectiveReplayView,
    core.mode,
    showHeatmap,
    isFootprint,
    effectiveActive,
    tile.venue,
    tile.symbol,
    safeCoinId,
    hlNetwork,
  ]);

  useEffect(() => {
    if (core.mode !== "ready" || !showTPO || isFootprint || !liveActive) {
      setTpoProfile(null);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchTPOProfile(
      core,
      tile.venue,
      safeCoinId || tile.symbol,
      "30m",
      48,
      controller.signal,
      tile.venue.trim().toLowerCase() === "hyperliquid" ||
        tile.venue.trim().toLowerCase() === "lighter"
        ? { network: hlNetwork }
        : undefined,
    )
      .then((res) => {
        if (mounted) setTpoProfile(res);
      })
      .catch(() => {
        if (mounted) setTpoProfile(null);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [
    core.mode,
    core.request,
    showTPO,
    isFootprint,
    liveActive,
    tile.venue,
    tile.symbol,
    safeCoinId,
    hlNetwork,
  ]);

  useEffect(() => {
    if (
      !showLiquidations ||
      isFootprint ||
      core.mode !== "ready" ||
      !liveActive
    ) {
      setLiquidations([]);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchLiquidations(core, baseAsset, "", 80, controller.signal)
      .then((rows) => {
        if (mounted) setLiquidations(rows);
      })
      .catch(() => {
        if (mounted) setLiquidations([]);
      });
    let unsub: (() => void) | undefined;
    if (streamClient && core.mode === "ready") {
      unsub = streamClient.subscribe(`liquidation:${baseAsset}`, (msg) => {
        const ev = msg.payload as LiquidationEvent | undefined;
        if (!ev || typeof ev.price !== "number") return;
        const evKey =
          ev.id ||
          `${ev.venue}|${ev.symbol}|${ev.side}|${ev.time}|${ev.price}|${ev.size}`;
        setLiquidations((prev) => {
          if (
            prev.some((row) => {
              const rowKey =
                row.id ||
                `${row.venue}|${row.symbol}|${row.side}|${row.time}|${row.price}|${row.size}`;
              return rowKey === evKey;
            })
          ) {
            return prev;
          }
          return [...prev.slice(-79), ev];
        });
      });
    }
    return () => {
      mounted = false;
      controller.abort();
      unsub?.();
    };
  }, [
    core.mode,
    core.request,
    streamClient,
    showLiquidations,
    isFootprint,
    liveActive,
    baseAsset,
  ]);

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !showEconomicCalendar ||
      isFootprint ||
      !liveActive
    ) {
      setCalendarEvents([]);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchEconomicCalendar(core, 14, controller.signal)
      .then((snap) => {
        if (mounted) setCalendarEvents(snap.events ?? []);
      })
      .catch(() => {
        if (mounted) setCalendarEvents([]);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core.mode, core.request, showEconomicCalendar, isFootprint, liveActive]);

  // Fetch & stream On-Candle Delta Footprint bars when overlay is enabled on the main candlestick chart.
  useEffect(() => {
    if (
      isFootprint ||
      !showOnCandleFootprint ||
      core.mode !== "ready" ||
      !effectiveActive
    ) {
      if (!isFootprint) setFootprint(null);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    const vLow = tile.venue.trim().toLowerCase();
    const isHlOrLt = vLow === "hyperliquid" || vLow === "lighter";
    fetchFootprint(
      core,
      tile.venue,
      safeCoinId || tile.symbol,
      tile.interval,
      36,
      controller.signal,
      { network: isHlOrLt ? hlNetwork : undefined },
    )
      .then((res) => {
        if (mounted) setFootprint(res);
      })
      .catch(() => {
        if (mounted) setFootprint(null);
      });
    let unsub: (() => void) | undefined;
    if (liveActive && streamClient && core.mode === "ready") {
      const streamVenue = effectiveHyperliquidStreamVenue(
        tile.venue,
        hlNetwork,
      );
      const streamSymbol = safeCoinId || tile.symbol;
      unsub = streamClient.subscribe(
        `footprint:${streamVenue}:${streamSymbol}:${tile.interval}`,
        (msg) => {
          const bar = msg.payload as FootprintBar | undefined;
          if (!bar || typeof bar.time !== "number") return;
          setFootprint((prev) => {
            if (!prev) {
              return {
                venue: tile.venue,
                symbol: tile.symbol,
                interval: tile.interval,
                stepSize: 0,
                source: "stream",
                updatedAt: Math.floor(Date.now() / 1000),
                bars: [bar],
              };
            }
            const bars = [...prev.bars];
            const idx = bars.findIndex((b) => b.time === bar.time);
            if (idx >= 0) bars[idx] = bar;
            else bars.push(bar);
            return { ...prev, bars: bars.slice(-48) };
          });
        },
      );
    }
    return () => {
      mounted = false;
      controller.abort();
      unsub?.();
    };
  }, [
    core,
    core.mode,
    core.request,
    streamClient,
    isFootprint,
    showOnCandleFootprint,
    liveActive,
    effectiveActive,
    tile.venue,
    tile.symbol,
    tile.interval,
    safeCoinId,
    hlNetwork,
  ]);

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !showEstimatedLiqMap ||
      isFootprint ||
      !liveActive
    ) {
      setEstimatedLiqMap(null);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    const loadLiqMap = () => {
      fetchEstimatedLiqMap(core, tile.venue, tile.symbol, controller.signal)
        .then((snap) => {
          if (mounted) setEstimatedLiqMap(snap);
        })
        .catch(() => {
          if (mounted) setEstimatedLiqMap(null);
        });
    };
    loadLiqMap();
    const timer = window.setInterval(() => {
      if (!document.hidden) loadLiqMap();
    }, 45_000);
    return () => {
      mounted = false;
      window.clearInterval(timer);
      controller.abort();
    };
  }, [
    core.mode,
    core.request,
    showEstimatedLiqMap,
    isFootprint,
    liveActive,
    tile.venue,
    tile.symbol,
  ]);

  useEffect(() => {
    if (core.mode !== "ready") {
      setRecorder(null);
      return;
    }
    let mounted = true;
    fetchRecorderStatus(core)
      .then((st) => {
        if (mounted) setRecorder(st);
      })
      .catch(() => {});
    const onRecorderChanged = (ev: Event) => {
      const detail = (ev as CustomEvent<RecorderStatus | undefined>).detail;
      if (detail) {
        if (mounted) setRecorder(detail);
        return;
      }
      fetchRecorderStatus(core)
        .then((st) => {
          if (mounted) setRecorder(st);
        })
        .catch(() => {});
    };
    window.addEventListener(RECORDER_STATUS_CHANGED_EVENT, onRecorderChanged);
    return () => {
      mounted = false;
      window.removeEventListener(
        RECORDER_STATUS_CHANGED_EVENT,
        onRecorderChanged,
      );
    };
  }, [core.mode, core.request, tile.venue, tile.symbol]);

  const matchRecordedTarget = (
    s: { venue: string; symbol: string },
    targetVenue: string,
    targetSymbol: string,
  ) =>
    s.venue.trim().toLowerCase() === targetVenue.trim().toLowerCase() &&
    (s.symbol.trim().toLowerCase() === targetSymbol.trim().toLowerCase() ||
      baseAssetFromSymbol(s.symbol) === baseAsset);

  const isTileRecorded = Boolean(
    recorder?.config.enabled &&
    recorder.config.symbols.some((s) =>
      matchRecordedTarget(s, tile.venue, tile.symbol),
    ),
  );

  async function toggleTileRecording() {
    if (core.mode !== "ready" || recorderBusy) return;
    setRecorderBusy(true);
    try {
      const current = recorder ?? (await fetchRecorderStatus(core));
      const v = tile.venue.trim().toLowerCase();
      const sym = tile.symbol.trim();
      const existing = current.config.symbols;
      const nextSymbols = isTileRecorded
        ? existing.filter((s) => !matchRecordedTarget(s, v, sym))
        : existing.some((s) => matchRecordedTarget(s, v, sym))
          ? existing
          : [...existing, { venue: v, symbol: sym, base: baseAsset }];
      const updated = await updateRecorderConfig(core, {
        ...current.config,
        enabled: nextSymbols.length > 0,
        symbols: nextSymbols,
      });
      setRecorder(updated);
    } catch {
      /* ignore transient recorder update failure */
    } finally {
      setRecorderBusy(false);
    }
  }

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      (!showCompositePane && !showOiFundingPane) ||
      isFootprint ||
      !liveActive
    ) {
      setCompositeHistory([]);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    const compositeWindowSec =
      tile.interval === "1m" || tile.interval === "3m" || tile.interval === "5m"
        ? 7200
        : tile.interval === "15m"
          ? 21600
          : tile.interval === "30m" || tile.interval === "1h"
            ? 345600
            : tile.interval === "2h" || tile.interval === "4h"
              ? 604800
              : 2592000;
    fetchCrossExchangeComposite(
      core,
      baseAsset,
      compositeWindowSec,
      controller.signal,
    )
      .then((snap) => {
        if (mounted) setCompositeHistory(snap.history ?? []);
      })
      .catch(() => {
        if (mounted) setCompositeHistory([]);
      });
    let unsub: (() => void) | undefined;
    if (streamClient && core.mode === "ready") {
      unsub = streamClient.subscribe(`composite:${baseAsset}`, (msg) => {
        const snap = msg.payload as { history?: CompositePoint[] } | undefined;
        if (snap && Array.isArray(snap.history) && snap.history.length > 0) {
          setCompositeHistory(snap.history);
        }
      });
    }
    return () => {
      mounted = false;
      controller.abort();
      unsub?.();
    };
  }, [
    core.mode,
    core.request,
    streamClient,
    showCompositePane,
    showOiFundingPane,
    isFootprint,
    liveActive,
    baseAsset,
    tile.interval,
  ]);

  useEffect(() => {
    const overlay = tile.compareOverlay;
    if (
      effectiveReplayView ||
      !overlay ||
      !overlay.venue ||
      !overlay.symbol ||
      isFootprint ||
      core.mode !== "ready"
    ) {
      setCompareCandles([]);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    const refInterval = overlay.venue === "fred" ? "1d" : tile.interval;
    fetchCandles(
      core,
      overlay.venue,
      overlay.symbol,
      refInterval,
      "standard",
      300,
      controller.signal,
    )
      .then((res) => {
        if (mounted) setCompareCandles(res.candles ?? []);
      })
      .catch(() => {
        if (mounted) setCompareCandles([]);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [
    core,
    core.mode,
    core.request,
    isFootprint,
    effectiveReplayView,
    tile.compareOverlay,
    tile.interval,
  ]);

  useEffect(() => {
    setPinnedHistory(null);
    setReplayActive(false);
    setReplayPlaying(false);
    setReplayIndex(0);
    setReplaySim(createReplaySimState(accountEquityUsdRef.current));
    if (replayActiveRef.current) onReplayCutoffChange?.(tile.id, null);
  }, [
    tile.venue,
    tile.symbol,
    tile.interval,
    tile.style,
    hlNetwork,
    isFootprint,
    onReplayCutoffChange,
  ]);

  useEffect(() => {
    if (
      !replayActive ||
      !replayPlaying ||
      isFootprint ||
      candles.length === 0
    ) {
      return;
    }
    const id = window.setInterval(() => {
      const cur = replayIndexRef.current;
      if (cur >= candles.length - 1) {
        setReplayPlaying(false);
        return;
      }
      const next = cur + 1;
      const nextBar = candles[next];
      replayIndexRef.current = next;
      setReplayIndex(next);
      if (nextBar) {
        setReplaySim((prev) => stepReplayBar(prev, nextBar));
        onReplayCutoffChange?.(tile.id, nextBar.time + barSeconds);
      }
    }, replayIntervalMs(replaySpeed));
    return () => window.clearInterval(id);
  }, [
    replayActive,
    replayPlaying,
    replaySpeed,
    barSeconds,
    isFootprint,
    candles,
    onReplayCutoffChange,
  ]);

  const tileLatestRef = useRef(tile);
  tileLatestRef.current = tile;

  function toggleOverlay(
    key:
      | "heatmap"
      | "tpo"
      | "liquidations"
      | "compositePane"
      | "oiFundingPane"
      | "economicCalendar"
      | "estimatedLiqMap"
      | "onCandleFootprint"
      | "smcStructure"
      | "fvgZones"
      | "sessionSweeps",
  ) {
    const latestTile = tileLatestRef.current;
    const cur = latestTile.overlays ?? {};
    const nextVal = !cur[key];
    onChangeTile({
      ...latestTile,
      overlays: {
        ...cur,
        [key]: nextVal,
      },
    });
  }

  function toggleDefaultTrueOverlay(
    key: "positions" | "openOrders" | "tpSl" | "taskOverlays" | "closedTrades",
  ) {
    const latestTile = tileLatestRef.current;
    const cur = latestTile.overlays ?? {};
    onChangeTile({
      ...latestTile,
      overlays: {
        ...cur,
        [key]: cur[key] === false,
      },
    });
  }

  function setNewsOverlayMode(nextMode: ChartTileNewsMode) {
    const latestTile = tileLatestRef.current;
    const cur = latestTile.overlays ?? {};
    onChangeTile({
      ...latestTile,
      overlays: {
        ...cur,
        newsMode: nextMode,
      },
    });
    if (onToggleEvents) {
      if (nextMode === "off" && showEvents) {
        onToggleEvents();
      } else if (nextMode !== "off" && !showEvents) {
        onToggleEvents();
      }
    }
  }

  function setVolumeProfileMode(mode: VolumeProfileMode) {
    const latestTile = tileLatestRef.current;
    const cur = latestTile.overlays ?? {};
    const curMode: VolumeProfileMode =
      cur.volumeProfile === "visible" || cur.volumeProfile === "session"
        ? cur.volumeProfile
        : "off";
    onChangeTile({
      ...latestTile,
      overlays: {
        ...cur,
        volumeProfile: curMode === mode ? "off" : mode,
      },
    });
  }

  function renderLayerStyleEditor(styleId: ChartLayerStyleId) {
    if (editingLayerStyleId !== styleId) return null;
    const st = getLayerStyle(styleId);
    return (
      <div
        className="trd-layer-style-box"
        data-testid={`layer-style-editor-${styleId}`}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="trd-layer-style-swatches">
          {LAYER_COLOR_SWATCHES.map((sw) => (
            <button
              key={sw || "auto"}
              type="button"
              className={`trd-layer-swatch ${st.color === sw ? "is-selected" : ""}`}
              title={sw || t("Auto")}
              aria-label={sw || t("Auto")}
              style={sw ? { background: sw } : undefined}
              onClick={() => {
                setLayerStyle(styleId, { color: sw });
                setLayerStyleRev((r) => r + 1);
              }}
            >
              {!sw ? "A" : null}
            </button>
          ))}
        </div>
        <div className="trd-layer-style-row">
          <span className="subtle">{t("Opacity")}</span>
          <input
            type="range"
            min={20}
            max={100}
            step={5}
            value={Math.round(st.opacity * 100)}
            aria-label={t("Opacity")}
            onChange={(e) => {
              setLayerStyle(styleId, {
                opacity: Number(e.target.value) / 100,
              });
              setLayerStyleRev((r) => r + 1);
            }}
          />
          <span className="mono">{Math.round(st.opacity * 100)}%</span>
        </div>
        <div className="trd-layer-style-row">
          <button
            type="button"
            className={`trade-mini-btn ${st.showLabels ? "is-selected" : ""}`}
            aria-pressed={st.showLabels}
            onClick={() => {
              setLayerStyle(styleId, { showLabels: !st.showLabels });
              setLayerStyleRev((r) => r + 1);
            }}
          >
            {t("Labels")}: {st.showLabels ? t("On") : t("Off")}
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            onClick={() => {
              resetLayerStyle(styleId);
              setLayerStyleRev((r) => r + 1);
            }}
          >
            {t("Reset")}
          </button>
        </div>
      </div>
    );
  }

  async function selectCompareOverlay(next: ChartCompareOverlay | null) {
    if (next && core.mode === "ready") {
      const vLow = next.venue.trim().toLowerCase();
      if (vLow && vLow !== "custom") {
        await updateDataPlugin(core, pluginIdForMarketVenue(vLow), {
          enabled: true,
          dataFeedEnabled: true,
        }).catch(() => {});
      }
    }
    onChangeTile({
      ...tile,
      compareOverlay: next,
    });
    setOpenMenu(null);
  }

  const latest = useMemo(() => {
    if (isFootprint) {
      const bar = visibleFootprint.at(-1);
      return bar
        ? {
            time: bar.time,
            open: bar.open,
            high: bar.high,
            low: bar.low,
            close: bar.close,
            volume: bar.volume,
          }
        : null;
    }
    return displayCandles[displayCandles.length - 1] ?? null;
  }, [displayCandles, visibleFootprint, isFootprint]);

  const replayMarkPrice = latest?.close ?? 0;
  const taskOverlays = useMemo(
    () =>
      showTaskOverlays
        ? buildChartTaskOverlays(
            tradingTasks,
            tile.venue,
            tile.symbol,
            replayMarkPrice,
          )
        : [],
    [replayMarkPrice, showTaskOverlays, tile.symbol, tile.venue, tradingTasks],
  );
  const replayStats = useMemo(
    () => computeReplayStats(replaySim, replayMarkPrice),
    [replayMarkPrice, replaySim],
  );
  const comparePresets = useMemo(
    () => referenceOverlayPresetsFor(tile.venue, tile.symbol),
    [tile.venue, tile.symbol],
  );
  const alignedCompare = useMemo(
    () =>
      tile.compareOverlay && !isFootprint && !effectiveReplayView
        ? alignReferenceSeries(
            displayCandles,
            compareCandles,
            tile.compareOverlay.venue,
            barSeconds,
          )
        : null,
    [
      barSeconds,
      compareCandles,
      displayCandles,
      effectiveReplayView,
      isFootprint,
      tile.compareOverlay,
    ],
  );

  function toggleReplayMode() {
    if (
      isFootprint ||
      candles.length === 0 ||
      (!replayActive && replayCutoffTime != null)
    )
      return;
    setOpenMenu(null);
    if (replayActive) {
      setReplayPlaying(false);
      setPinnedHistory(null);
      setReplayActive(false);
      onReplayCutoffChange?.(tile.id, null);
      return;
    }
    const history = pinReplayHistory(
      candles,
      Math.floor(Date.now() / 1000),
      barSeconds,
    );
    if (!history.length) {
      setError(
        "Replay needs continuous, closed bars available at each decision.",
      );
      return;
    }
    setError("");
    setPinnedHistory(history);
    const startIdx = defaultReplayStartIndex(history.length);
    setReplayPlaying(false);
    replayIndexRef.current = startIdx;
    setReplayIndex(startIdx);
    setReplaySim(createReplaySimState(accountEquityUsd));
    setReplayActive(true);
    if (history[startIdx]) {
      onReplayCutoffChange?.(tile.id, history[startIdx].time + barSeconds);
    }
  }

  function stepReplayForward(steps = 1) {
    if (candles.length === 0) return;
    setReplayPlaying(false);
    const cur = replayIndexRef.current;
    const next = Math.min(candles.length - 1, cur + steps);
    if (next <= cur) return;
    const steppedBars = candles.slice(cur + 1, next + 1);
    replayIndexRef.current = next;
    setReplayIndex(next);
    setReplaySim((prev) => stepReplayBars(prev, steppedBars));
    if (candles[next]) {
      onReplayCutoffChange?.(tile.id, candles[next].time + barSeconds);
    }
  }

  function resetReplayMode() {
    const startIdx = defaultReplayStartIndex(candles.length);
    setReplayPlaying(false);
    replayIndexRef.current = startIdx;
    setReplayIndex(startIdx);
    setReplaySim(createReplaySimState(accountEquityUsd));
    if (candles[startIdx]) {
      onReplayCutoffChange?.(tile.id, candles[startIdx].time + barSeconds);
    }
  }

  function placeReplayOrder(side: "buy" | "sell") {
    const bar = displayCandles[displayCandles.length - 1];
    const qty = Number(replayQty) > 0 ? Number(replayQty) : 1;
    if (!bar) return;
    const sl = Number(replayStopLoss);
    const tp = Number(replayTakeProfit);
    const bracketOpts = {
      ...(Number.isFinite(sl) && sl > 0 ? { stopLoss: sl } : {}),
      ...(Number.isFinite(tp) && tp > 0 ? { takeProfit: tp } : {}),
    };
    if (replayOrderType === "market") {
      setReplaySim((prev) =>
        executeReplayTrade(prev, side, qty, bar.close, bar.time, bracketOpts),
      );
      return;
    }
    const triggerPx = Number(replayTriggerPrice);
    if (!Number.isFinite(triggerPx) || triggerPx <= 0) return;
    setReplaySim((prev) =>
      placeReplayPendingOrder(prev, {
        side,
        orderType: replayOrderType,
        price: triggerPx,
        qty,
        ...bracketOpts,
        time: bar.time,
      }),
    );
  }

  function flattenReplay() {
    const bar = displayCandles[displayCandles.length - 1];
    if (!bar) return;
    setReplaySim((prev) => flattenReplayPosition(prev, bar.close, bar.time));
  }

  async function saveReplaySessionToJournal() {
    if (
      core.mode !== "ready" ||
      replaySim.trades.length === 0 ||
      replaySaveBusy
    ) {
      return;
    }
    setReplaySaveBusy(true);
    try {
      for (const fill of replaySim.trades) {
        const createdMs =
          fill.entryTime > 1_000_000_000_000
            ? fill.entryTime
            : fill.entryTime * 1000;
        const closedMs =
          fill.exitTime > 1_000_000_000_000
            ? fill.exitTime
            : fill.exitTime * 1000;
        await saveReplayToJournal(core, {
          id: `replay-${tile.id}-${fill.id}`
            .replace(/[^A-Za-z0-9._-]/g, "-")
            .slice(0, 64),
          source: "replay",
          venue: tile.venue,
          symbol: tile.symbol,
          side: fill.side,
          entryPrice: fill.entryPrice,
          exitPrice: fill.exitPrice,
          quantity: fill.qty,
          pnlUsd: fill.pnlUsd,
          setupTag: "bar-replay",
          reason: fill.reason || "Bar Replay session",
          notes: `${tile.symbol} ${tile.interval} Bar Replay`,
          createdAt: createdMs > 0 ? createdMs : undefined,
          closedAt: closedMs > 0 ? closedMs : undefined,
        });
      }
      onNotifyBanner?.(t("Saved to Journal"));
    } catch {
      onNotifyBanner?.(t("Failed to save replay"));
    } finally {
      setReplaySaveBusy(false);
    }
  }

  const matchedPins = useMemo(() => {
    if (
      newsMode === "off" ||
      !chartAppearance.events.showLatestNews ||
      intelEvents.length === 0
    ) {
      return [];
    }
    const baseEvents = filterChartIntelEvents(
      intelEvents,
      tile.symbol,
      newsMode,
    );
    const filtered = chartAppearance.events.newsBreakingOnly
      ? baseEvents.filter(
          (ev) => ev.lane === "fast" || (ev.importance ?? 0) >= 75,
        )
      : baseEvents;
    return buildChartEventPins(displayCandles, filtered);
  }, [
    chartAppearance.events.newsBreakingOnly,
    chartAppearance.events.showLatestNews,
    displayCandles,
    intelEvents,
    newsMode,
    tile.symbol,
  ]);
  const filteredCalendarEvents = useMemo(() => {
    if (!showEconomicCalendar || !chartAppearance.events.showEconomicEvents) {
      return [];
    }
    const list = filterEconomicCalendarEvents(calendarEvents, calendarImpact);
    if (!chartAppearance.events.onlyFutureEvents) return list;
    const nowSec = Math.floor(Date.now() / 1000);
    return list.filter((ev) => ev.time >= nowSec);
  }, [
    calendarEvents,
    calendarImpact,
    chartAppearance.events.onlyFutureEvents,
    chartAppearance.events.showEconomicEvents,
    showEconomicCalendar,
  ]);

  const activeIndicatorNames = useMemo(() => {
    const names: string[] = [];
    for (const ind of tile.indicators ?? []) {
      if (ind.visible === false) continue;
      const meta = labScripts.find((s) => s.id === ind.scriptId);
      names.push(meta?.name || ind.scriptId);
    }
    if (tile.scriptId) {
      const meta = labScripts.find((s) => s.id === tile.scriptId);
      if (meta?.name && !names.includes(meta.name)) names.push(meta.name);
    }
    return names;
  }, [tile.indicators, tile.scriptId, labScripts]);

  const tileOpenOrdersSummary = useMemo(() => {
    const parts: string[] = [];
    for (const vo of venueOrders ?? []) {
      if (
        !matchInstrumentSymbol(tile.venue, tile.symbol, vo.symbol, safeCoinId)
      )
        continue;
      parts.push(
        `${vo.side.toUpperCase()} ${vo.quantity} @ ${formatMarketPrice(vo.price)} (${vo.orderType})`,
      );
      if (parts.length >= 6) break;
    }
    for (const pl of tradePlans ?? []) {
      if (pl.status !== "active") continue;
      if (
        !matchInstrumentSymbol(tile.venue, tile.symbol, pl.symbol, safeCoinId)
      )
        continue;
      if ((pl.entryPrice ?? 0) > 0) {
        parts.push(
          `${pl.side.toUpperCase()} ${pl.quantity} @ ${formatMarketPrice(pl.entryPrice!)} (${pl.strategy})`,
        );
      }
      if (parts.length >= 6) break;
    }
    return parts.length > 0 ? parts.join(" | ") : undefined;
  }, [venueOrders, tradePlans, tile.venue, tile.symbol, safeCoinId]);

  const tilePositionSummary = useMemo(() => {
    if (tileLivePos) {
      const sign = tileLivePos.unrealizedPnl >= 0 ? "+" : "-";
      return `${tileLivePos.side.toUpperCase()} ${tileLivePos.quantity} @ ${formatMarketPrice(tileLivePos.entryPrice)} (uPnL ${sign}$${Math.abs(tileLivePos.unrealizedPnl).toFixed(2)})`;
    }
    if (tilePaperPos) {
      const sign = tilePaperPos.unrealizedPnlUsd >= 0 ? "+" : "-";
      return `PAPER ${tilePaperPos.side.toUpperCase()} ${tilePaperPos.quantity} @ ${formatMarketPrice(tilePaperPos.entryPrice)} (uPnL ${sign}$${Math.abs(tilePaperPos.unrealizedPnlUsd).toFixed(2)})`;
    }
    return undefined;
  }, [tileLivePos, tilePaperPos]);

  const latestMarkPrice =
    latest && latest.close > 0
      ? axisPriceToUnitPrice(
          latest.close,
          isSolanaVenue,
          priceMode,
          seriesMeta?.supply ?? 0,
        )
      : undefined;

  const copilotContextActive = Boolean(
    aiRange || copilotOpen || copilotOpenExternal,
  );

  const aiTelemetryPacket = useMemo<ChartCopilotTelemetryPacket | null>(() => {
    if (!copilotContextActive) return null;
    return buildRangeChartContext({
      venue: tile.venue,
      symbol: tile.symbol,
      interval: tile.interval,
      candles: displayCandles,
      aiRange,
      replayActive,
      markPrice: latestMarkPrice,
      scriptName: labScripts.find((s) => s.id === tile.scriptId)?.name,
      activeIndicatorNames,
      scriptTimes: displayScript.times,
      scriptPlots: displayScript.plots,
      scriptSignals: displayScript.signals,
      drawings: activeDrawings,
      eventPins: matchedPins,
      calendarEvents,
      volumeProfileMode,
      showSmcStructure,
      showFvgZones,
      showSessionSweeps,
      showHeatmap,
      showTPO,
      showOnCandleFootprint,
      showOiFundingPane,
      showCompositePane,
      compositeHistory,
      estimatedLiqMap: showEstimatedLiqMap ? estimatedLiqMap : null,
      livePositionSummary: tilePositionSummary,
      openOrdersSummary: tileOpenOrdersSummary,
      taskOverlays,
    });
  }, [
    copilotContextActive,
    tile.venue,
    tile.symbol,
    tile.interval,
    tile.scriptId,
    displayCandles,
    aiRange,
    replayActive,
    latestMarkPrice,
    labScripts,
    activeIndicatorNames,
    displayScript.times,
    displayScript.plots,
    displayScript.signals,
    activeDrawings,
    matchedPins,
    calendarEvents,
    volumeProfileMode,
    showSmcStructure,
    showFvgZones,
    showSessionSweeps,
    showHeatmap,
    showTPO,
    showOnCandleFootprint,
    showOiFundingPane,
    showCompositePane,
    compositeHistory,
    showEstimatedLiqMap,
    estimatedLiqMap,
    tilePositionSummary,
    tileOpenOrdersSummary,
    taskOverlays,
  ]);

  const toggleAiRangeMode = () => {
    if (aiRange) {
      setAiRange(null);
      setAiRangeQuestion("");
      return;
    }
    setTool("none");
    setOpenMenu(null);
    const list = displayCandles;
    if (list.length >= 2) {
      const spanBars = Math.max(
        6,
        Math.min(36, Math.round(list.length * 0.22)),
      );
      const endIdx = Math.max(1, list.length - 2);
      const startIdx = Math.max(0, endIdx - spanBars);
      setAiRange({
        startTime: list[startIdx].time,
        endTime: list[endIdx].time,
      });
    } else {
      const nowSec = Math.floor(Date.now() / 1000);
      setAiRange({ startTime: nowSec - 3600 * 6, endTime: nowSec });
    }
  };

  const updateSnapshotPref = (patch: Partial<ChartSnapshotPrefs>) => {
    setSnapshotPrefs((prev) => {
      const next = { ...prev, ...patch };
      saveChartSnapshotPrefs(next);
      return next;
    });
  };

  const captureComposedSnapshot = async (
    prefsOverride?: ChartSnapshotPrefs,
  ): Promise<HTMLCanvasElement | null> => {
    const prefs = prefsOverride ?? snapshotPrefs;
    const needsTempHide = prefs.hidePositions && !positionsHiddenLocal;
    if (needsTempHide) {
      setSnapshotHidePositions(true);
      await new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      );
    }
    try {
      const rawCanvas = isFootprint
        ? (tileCanvasRef.current?.querySelector("canvas") ?? null)
        : (chartHandleRef.current?.takeScreenshot() ?? null);
      if (!rawCanvas || rawCanvas.width === 0 || rawCanvas.height === 0) {
        return null;
      }
      const firstOpen = displayCandles[0]?.open ?? 0;
      const lastClose = latest?.close ?? 0;
      const changePct =
        firstOpen > 0 && lastClose > 0
          ? ((lastClose - firstOpen) / firstOpen) * 100
          : null;
      return composeChartSnapshotCanvas({
        sourceCanvas: rawCanvas,
        symbol: tile.symbol,
        venue: tile.venue,
        interval: tile.interval,
        price: latestMarkPrice,
        changePct,
        activeIndicators: activeIndicatorNames,
        timezone: chartAppearance.symbol.timezone,
        hidePositions: prefs.hidePositions,
        includeHeader: prefs.includeHeader,
        includeBrand: prefs.includeBrand,
        dpr: 2,
      });
    } finally {
      if (needsTempHide) {
        setSnapshotHidePositions(false);
      }
    }
  };

  const handleCopySnapshot = async () => {
    if (snapshotBusy) return;
    setOpenMenu(null);
    setSnapshotBusy(true);
    try {
      const composed = await captureComposedSnapshot();
      if (!composed) return;
      const filename = buildSnapshotFilename(tile.symbol, tile.interval);
      const outcome = await copyChartSnapshotToClipboard(composed, filename);
      onNotifyBanner?.(
        outcome === "copied"
          ? t("Chart snapshot copied")
          : t("Screenshot downloaded"),
      );
    } catch {
      onNotifyBanner?.(t("Unable to capture chart snapshot"));
    } finally {
      setSnapshotBusy(false);
    }
  };

  const handleDownloadSnapshot = async () => {
    if (snapshotBusy) return;
    setOpenMenu(null);
    setSnapshotBusy(true);
    try {
      const composed = await captureComposedSnapshot();
      if (!composed) return;
      const filename = buildSnapshotFilename(tile.symbol, tile.interval);
      downloadChartSnapshotPng(composed, filename);
      onNotifyBanner?.(t("Screenshot downloaded"));
    } catch {
      onNotifyBanner?.(t("Unable to capture chart snapshot"));
    } finally {
      setSnapshotBusy(false);
    }
  };

  const handleSaveSnapshotToJournalIdea = async () => {
    if (snapshotBusy) return;
    setOpenMenu(null);
    if (core.mode !== "ready") {
      onNotifyBanner?.(t("Core offline — cannot save Journal Idea"));
      return;
    }
    setSnapshotBusy(true);
    try {
      const composed = await captureComposedSnapshot();
      if (!composed) return;
      const dataUrl = canvasToBoundedJournalDataUrl(composed, 240_000);
      const firstOpen = displayCandles[0]?.open ?? 0;
      const lastClose = latest?.close ?? 0;
      const changePct =
        firstOpen > 0 && lastClose > 0
          ? ((lastClose - firstOpen) / firstOpen) * 100
          : 0;
      const indSummary =
        activeIndicatorNames.length > 0
          ? ` Indicators: ${activeIndicatorNames.slice(0, 6).join(", ")}.`
          : "";
      await saveDeskIdea(core, {
        venue: tile.venue,
        symbol: tile.symbol,
        bias: changePct >= 0 ? "long" : "short",
        status: "watching",
        title: `${tile.symbol} ${tile.interval} Snapshot`,
        thesis: `Captured ${tile.symbol} (${tile.interval}) at ${latestMarkPrice ? formatMarketPrice(latestMarkPrice) : "market"}.${indSummary}`,
        entryPrice:
          latestMarkPrice && latestMarkPrice > 0 ? latestMarkPrice : 0,
        timeframe: tile.interval,
        setupTag: "snapshot",
        tags: ["snapshot", tile.interval],
        screenshots: [dataUrl],
      });
      onNotifyBanner?.(t("Saved to Journal Ideas"));
    } catch {
      onNotifyBanner?.(t("Unable to save Journal Idea"));
    } finally {
      setSnapshotBusy(false);
    }
  };

  const submitAiRangePrompt = (rawQ: string) => {
    const q = rawQ.trim();
    if (!q) return;
    const packet =
      aiTelemetryPacket ??
      buildRangeChartContext({
        venue: tile.venue,
        symbol: tile.symbol,
        interval: tile.interval,
        candles: displayCandles,
        aiRange,
        replayActive,
        markPrice: latestMarkPrice,
        scriptName: labScripts.find((s) => s.id === tile.scriptId)?.name,
        activeIndicatorNames,
        scriptTimes: displayScript.times,
        scriptPlots: displayScript.plots,
        scriptSignals: displayScript.signals,
        drawings: activeDrawings,
        eventPins: matchedPins,
        calendarEvents,
        volumeProfileMode,
        showSmcStructure,
        showFvgZones,
        showSessionSweeps,
        showHeatmap,
        showTPO,
        showOnCandleFootprint,
        showOiFundingPane,
        showCompositePane,
        compositeHistory,
        estimatedLiqMap: showEstimatedLiqMap ? estimatedLiqMap : null,
        livePositionSummary: tilePositionSummary,
        openOrdersSummary: tileOpenOrdersSummary,
        taskOverlays,
      });
    const query: ChartCopilotPendingQuery = {
      id: `${tile.id}-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
      question: q,
      telemetry: packet,
    };
    setAiRangeQuestion("");
    const handledDocked = onSubmitCopilotQuery?.(query) ?? false;
    if (!handledDocked) {
      setFloatingCopilotQuery(query);
      setCopilotOpen(true);
    }
  };

  useEffect(() => {
    setAiRange(null);
    setAiRangeQuestion("");
    setHoveredTradeBadge(null);
    setActiveRangePreset("");
  }, [seriesKey]);

  useEffect(() => {
    if (aiRangeToggleNonce !== lastAiRangeToggleNonceRef.current) {
      lastAiRangeToggleNonceRef.current = aiRangeToggleNonce;
      if (active) {
        toggleAiRangeMode();
      }
    }
  }, [aiRangeToggleNonce, active]);

  useEffect(() => {
    if (!aiRange) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setAiRange(null);
        setAiRangeQuestion("");
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [aiRange]);

  useEffect(() => {
    if (!active || !onActiveDataChangeRef.current) return;
    onActiveDataChangeRef.current({
      tileId: tile.id,
      candles: displayCandles,
      signals: displayScript.signals,
      livePositionSummary: tilePositionSummary,
      replayActive,
      telemetry: aiTelemetryPacket ?? undefined,
      aiRange,
      captureChartImage: stableCaptureChartImage.current,
    });
  }, [
    active,
    tile.id,
    displayCandles,
    displayScript.signals,
    tilePositionSummary,
    replayActive,
    aiTelemetryPacket,
    aiRange,
  ]);

  useEffect(() => {
    if (!axisPlusMenu) return;
    const onDown = () => setAxisPlusMenu(null);
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setAxisPlusMenu(null);
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [axisPlusMenu]);

  const hasLatestBar = Boolean(latest);
  useEffect(() => {
    const el = countdownTextRef.current;
    if (
      !el ||
      !hasLatestBar ||
      effectiveReplayView ||
      !chartAppearance.scales.showCountdown ||
      isFootprint ||
      showTechnicals
    ) {
      return;
    }
    const iv = tile.interval;
    const stepSec =
      iv === "1m"
        ? 60
        : iv === "3m"
          ? 180
          : iv === "5m"
            ? 300
            : iv === "15m"
              ? 900
              : iv === "30m"
                ? 1800
                : iv === "1h"
                  ? 3600
                  : iv === "2h"
                    ? 7200
                    : iv === "4h"
                      ? 14400
                      : iv === "8h"
                        ? 28800
                        : iv === "12h"
                          ? 43200
                          : iv === "1d"
                            ? 86400
                            : iv === "1w"
                              ? 604800
                              : 3600;
    const renderTick = () => {
      const target = countdownTextRef.current;
      if (!target) return;
      const nowSec = Math.floor(Date.now() / 1000);
      let rem: number;
      if (stepSec === 604800) {
        // Align weekly bars to Monday 00:00 UTC (epoch Thursday 1970-01-01 + 4d = 345600s).
        const weekOffset = (nowSec - 345600) % 604800;
        rem = 604800 - (weekOffset < 0 ? weekOffset + 604800 : weekOffset);
      } else {
        rem = stepSec - (nowSec % stepSec);
      }
      if (rem >= 86400) {
        const d = Math.floor(rem / 86400);
        const h = Math.floor((rem % 86400) / 3600);
        target.textContent = `${d}d ${String(h).padStart(2, "0")}h`;
      } else if (rem >= 3600) {
        const h = Math.floor(rem / 3600);
        const m = Math.floor((rem % 3600) / 60);
        const s = rem % 60;
        target.textContent = `${h}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
      } else {
        const m = Math.floor(rem / 60);
        const s = rem % 60;
        target.textContent = `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
      }
    };
    renderTick();
    const timer = window.setInterval(renderTick, 1000);
    return () => window.clearInterval(timer);
  }, [
    chartAppearance.scales.showCountdown,
    effectiveReplayView,
    hasLatestBar,
    isFootprint,
    showTechnicals,
    tile.interval,
  ]);

  function handleLoadMoreHistory(earliestTimeSec: number) {
    if (externalSeries || effectiveReplayView) return;
    if (
      core.mode !== "ready" ||
      isFootprint ||
      historyLoadingRef.current ||
      !hasMoreHistoryRef.current
    ) {
      return;
    }
    if (candlesRef.current.length >= 2000) {
      hasMoreHistoryRef.current = false;
      return;
    }
    historyLoadingRef.current = true;
    const reqEpoch = historyEpochRef.current;
    historyAbortRef.current?.abort();
    const ac = new AbortController();
    historyAbortRef.current = ac;
    const targetSymbol = safeCoinId || tile.symbol;
    void fetchCandles(
      core,
      tile.venue,
      targetSymbol,
      tile.interval,
      tile.style,
      300,
      ac.signal,
      {
        to: earliestTimeSec - 1,
        pool: isSolanaVenue ? tile.pool : undefined,
        mode: isSolanaVenue ? priceMode : undefined,
        provider: isSolanaVenue ? activeProvider : undefined,
        network:
          tile.venue.trim().toLowerCase() === "hyperliquid" ||
          tile.venue.trim().toLowerCase() === "lighter"
            ? hlNetwork
            : undefined,
      },
    )
      .then((res) => {
        if (historyEpochRef.current !== reqEpoch || ac.signal.aborted) {
          return;
        }
        if (res.rateLimited) {
          return;
        }
        if (!res.candles.length) {
          hasMoreHistoryRef.current = false;
          return;
        }
        const older = res.candles.filter((b) => b.time < earliestTimeSec);
        if (older.length === 0) {
          hasMoreHistoryRef.current = false;
          return;
        }
        setCandles((prev) => mergeCandlesAscending(older, prev, 2000));
      })
      .catch(() => {})
      .finally(() => {
        if (historyEpochRef.current === reqEpoch) {
          historyLoadingRef.current = false;
          historyAbortRef.current = null;
        }
      });
  }

  function handleHoverCrosshair(pt: CrosshairSyncPoint) {
    if (!latest || !priceTextRef.current || !volTextRef.current) return;
    hoveringBarTimeRef.current = pt.time;
    let bar: {
      open: number;
      high: number;
      low: number;
      close: number;
      volume: number;
    } = latest;
    if (pt.time !== null && displayCandles.length > 0) {
      const found = displayCandles.find((b) => b.time === pt.time);
      if (found) bar = found;
    }
    const chgPct = bar.open > 0 ? ((bar.close - bar.open) / bar.open) * 100 : 0;
    setTextSafe(openTextRef.current, formatTileAxisVal(bar.open));
    setTextSafe(highTextRef.current, formatTileAxisVal(bar.high));
    setTextSafe(lowTextRef.current, formatTileAxisVal(bar.low));
    setTextSafe(priceTextRef.current, formatTileAxisVal(bar.close));
    if (pctTextRef.current) {
      setTextSafe(
        pctTextRef.current,
        `${chgPct >= 0 ? "+" : ""}${chgPct.toFixed(2)}%`,
      );
      pctTextRef.current.className = `mono ${chgPct >= 0 ? "wt-pos" : "wt-neg"}`;
    }
    setTextSafe(
      volTextRef.current,
      `${t("Vol")} ${formatCompactVolume(bar.volume)}`,
    );
  }

  useEffect(() => {
    if (!latest) return;
    if ("time" in latest && typeof latest.time === "number") {
      latestBarTimeRef.current = latest.time;
    }
    if (hoveringBarTimeRef.current !== null) return;
    const chgPct =
      latest.open > 0 ? ((latest.close - latest.open) / latest.open) * 100 : 0;
    setTextSafe(openTextRef.current, formatTileAxisVal(latest.open));
    setTextSafe(highTextRef.current, formatTileAxisVal(latest.high));
    setTextSafe(lowTextRef.current, formatTileAxisVal(latest.low));
    setTextSafe(priceTextRef.current, formatTileAxisVal(latest.close));
    if (pctTextRef.current) {
      setTextSafe(
        pctTextRef.current,
        `${chgPct >= 0 ? "+" : ""}${chgPct.toFixed(2)}%`,
      );
      pctTextRef.current.className = `mono ${chgPct >= 0 ? "wt-pos" : "wt-neg"}`;
    }
    setTextSafe(
      volTextRef.current,
      `${t("Vol")} ${formatCompactVolume(latest.volume)}`,
    );
  }, [latest, priceMode, t]);

  const symbolDisplay =
    tile.label ||
    (isSolanaVenue && BASE58_MINT_RE.test(tile.symbol)
      ? shortAddress(tile.symbol)
      : tile.symbol);
  const latestMovePct =
    latest && latest.open > 0
      ? ((latest.close - latest.open) / latest.open) * 100
      : 0;

  const crossHlLive = useLivePrice(
    !effectiveReplayView && isReadOnlyVenue && crossVenueHlMatch
      ? "hyperliquid"
      : undefined,
    crossVenueHlMatch?.symbol,
    { coinId: crossVenueHlMatch?.coinId, network: hlNetwork },
  );
  const crossHlMark =
    crossHlLive && crossHlLive.price > 0
      ? crossHlLive.price
      : (crossVenueHlMatch?.markPrice ?? 0);
  const crossBasisBps =
    !effectiveReplayView &&
    isReadOnlyVenue &&
    crossVenueHlMatch &&
    crossHlMark > 0 &&
    latest &&
    latest.close > 0
      ? ((crossHlMark - latest.close) / latest.close) * 10000
      : null;

  useEffect(() => {
    setDrawSubMenu(null);
  }, [selectedDrawingId]);

  useEffect(() => {
    if (isFootprint && showTechnicals) setShowTechnicals(false);
  }, [isFootprint, showTechnicals]);

  useEffect(() => {
    return () => {
      if (inlinePosRafRef.current !== null) {
        cancelAnimationFrame(inlinePosRafRef.current);
      }
    };
  }, []);

  const scheduleInlinePosSync = () => {
    if (inlinePosRafRef.current !== null) return;
    inlinePosRafRef.current = requestAnimationFrame(() => {
      inlinePosRafRef.current = null;
      setInlinePosTick((n) => (n + 1) % 100000);
    });
  };

  const activeChartIconKind: TradeChartIconKind = showTechnicals
    ? "technicals"
    : isFootprint
      ? "footprint"
      : tile.style === "renko"
        ? "renko"
        : ((tile.seriesStyle ?? "candles") as TradeChartIconKind);

  const drawHintText = (() => {
    if (tool === "none") return "";
    if (tool === "zoom_box") return t("Drag area to zoom · Esc");
    if (effectiveDrawingsLocked && tool !== "measure") return "";
    if (tool === "measure") return t("Click or drag to measure · Esc");
    if (tool === "eraser") return t("Click any drawing to delete · Esc");
    const spec = getDrawingToolSpec(tool);
    if (spec.placement === "instant") {
      return t("Click chart to place · Esc");
    }
    if (spec.placement === "freehand") {
      return t("Hold & drag to draw · Esc");
    }
    if (spec.placement === "poly_path") {
      return drawingStage >= 2
        ? `${t("Click next point · Double-click or Enter to finish")} (${drawingStage})`
        : t("Click points to build path · Esc");
    }
    if (spec.placement === "multi_click") {
      return `${t("Click point")} ${Math.min(spec.maxPoints, drawingStage + 1)}/${spec.maxPoints} · Esc`;
    }
    if (spec.placement === "three_point") {
      if (drawingStage === 2) return t("Click third point · Esc");
      if (drawingStage === 1) return t("Click second point · Esc");
      return t("Click or drag baseline · Esc");
    }
    if (drawingStage === 1) return t("Click end point · Esc");
    return t("Click or drag start → end · Esc");
  })();

  const indScripts = useMemo(
    () => labScripts.filter((sc) => isIndicatorScript(sc)),
    [labScripts],
  );
  const stratScripts = useMemo(
    () => labScripts.filter((sc) => !isIndicatorScript(sc)),
    [labScripts],
  );
  const activeIndCount = activeIndicators.filter((i) =>
    indScripts.some((s) => s.id === i.scriptId),
  ).length;
  const activeStratCount = activeIndicators.filter((i) =>
    stratScripts.some((s) => s.id === i.scriptId),
  ).length;

  return (
    <article
      ref={tileRef}
      className={`trade-tile ${active ? "is-active" : ""} ${isMini ? "is-mini" : ""} ${isExpanded ? "is-expanded" : ""} ${isSoloHidden ? "is-solo-hidden" : ""}`}
      data-testid={`chart-tile-${tile.id}`}
      onMouseDown={onSelect}
    >
      <header
        className="trade-tile-bar"
        ref={headerRef}
        onDoubleClick={(e) => {
          if (
            e.target instanceof Element &&
            e.target.closest("button, input, select")
          ) {
            return;
          }
          onToggleExpand?.();
        }}
      >
        {marketSeries?.roundHeader}
        {showSymbolPicker && (
          <div className="trade-tile-menu-anchor">
            <button
              type="button"
              className="trade-symbol-pill"
              data-symbol={tile.symbol}
              title={`${symbolDisplay} · ${venueDisplayName(tile.venue)}`}
              aria-expanded={openMenu === "symbol"}
              onClick={() =>
                setOpenMenu((m) => (m === "symbol" ? null : "symbol"))
              }
            >
              <strong>{symbolDisplay}</strong>
              {matchedHlInstrument?.isSpot && (
                <span className="trd-market-badge">{t("Spot")}</span>
              )}
              <ChevronDown size={11} aria-hidden="true" />
            </button>
            {openMenu === "symbol" && (
              <MarketPickerPopover
                venues={venueList}
                activeVenue={tile.venue}
                activeSymbol={tile.symbol}
                hlNetwork={hlNetwork}
                hlInstruments={hlInstruments}
                solanaBalance={solanaBalance}
                customFeeds={customFeeds}
                onSelect={async (sel) => {
                  const vLow = sel.venue.trim().toLowerCase();
                  if (core.mode === "ready" && vLow && vLow !== "custom") {
                    await updateDataPlugin(core, pluginIdForMarketVenue(vLow), {
                      enabled: true,
                      dataFeedEnabled: true,
                    }).catch(() => {});
                  }
                  onChangeTile({
                    ...tile,
                    venue: sel.venue,
                    symbol: sel.symbol,
                    coinId: sel.coinId,
                    label: sel.label,
                    pool: undefined,
                    ...(sel.venue !== "solana" ? { priceMode: undefined } : {}),
                  });
                }}
                onClose={() => setOpenMenu(null)}
              />
            )}
          </div>
        )}

        <div className="trade-tile-menu-anchor trd-interval-dropdown">
          <button
            type="button"
            className={`trd-bar-trigger trd-interval-btn mono ${openMenu === "intervals" ? "is-open" : ""}`}
            data-testid={`chart-interval-btn-${tile.id}`}
            aria-label={t("Interval")}
            aria-expanded={openMenu === "intervals"}
            onClick={() =>
              setOpenMenu((m) => (m === "intervals" ? null : "intervals"))
            }
          >
            <span>{tile.interval}</span>
            <ChevronDown size={11} aria-hidden="true" />
          </button>
          {openMenu === "intervals" && (
            <div
              className="trade-tile-popover trd-interval-grid"
              data-testid={`chart-intervals-menu-${tile.id}`}
              role="menu"
              aria-label={t("Interval")}
            >
              {CHART_INTERVALS.map((iv) => (
                <button
                  key={iv}
                  type="button"
                  role="menuitemradio"
                  aria-checked={tile.interval === iv}
                  className={tile.interval === iv ? "is-selected" : ""}
                  onClick={() => {
                    if (miningModes?.selected) miningModes.choose("candles");
                    onChangeTile({ ...tile, interval: iv });
                    setOpenMenu(null);
                  }}
                >
                  {iv}
                </button>
              ))}
            </div>
          )}
        </div>

        <div className="trade-tile-menu-anchor">
          <button
            type="button"
            className={`trd-bar-trigger ${openMenu === "style" || isFootprint || showTechnicals ? "is-open" : ""}`}
            data-testid={`chart-style-btn-${tile.id}`}
            aria-label={t("Style")}
            title={t("Style")}
            aria-expanded={openMenu === "style"}
            onClick={() => setOpenMenu((m) => (m === "style" ? null : "style"))}
          >
            <TradeChartIcon kind={activeChartIconKind} size={14} />
            <ChevronDown size={11} aria-hidden="true" />
          </button>
          {openMenu === "style" && (
            <div className="trade-tile-popover is-list">
              <span className="trade-menu-section-label">
                {t("Chart type")}
              </span>
              {(
                [
                  { id: "candles", label: "Candles" },
                  { id: "hollow", label: "Hollow" },
                  { id: "bars", label: "Bars" },
                  { id: "line", label: "Line" },
                  { id: "area", label: "Area" },
                ] as const
              ).map((ss) => (
                <button
                  key={ss.id}
                  type="button"
                  data-testid={`chart-series-style-${ss.id}-${tile.id}`}
                  className={
                    !miningModes?.selected &&
                    (tile.seriesStyle ?? "candles") === ss.id &&
                    !isFootprint &&
                    !showTechnicals
                      ? "is-selected"
                      : ""
                  }
                  onClick={() => {
                    setShowTechnicals(false);
                    miningModes?.choose("candles");
                    onChangeTile({
                      ...tile,
                      style:
                        tile.style === "footprint" ? "standard" : tile.style,
                      seriesStyle: ss.id as ChartSeriesStyle,
                    });
                    setOpenMenu(null);
                  }}
                >
                  <TradeChartIcon kind={ss.id} size={14} />
                  <span>{t(ss.label)}</span>
                </button>
              ))}
              {miningModes &&
                (["rounds", "pulse"] as const).map((mode) => (
                  <button
                    key={mode}
                    type="button"
                    className={
                      miningModes.selected === mode ? "is-selected" : ""
                    }
                    aria-pressed={miningModes.selected === mode}
                    onClick={() => {
                      setShowTechnicals(false);
                      if (mode === "rounds")
                        onChangeTile({
                          ...tile,
                          interval: "10m",
                          style: "standard",
                          seriesStyle: "candles",
                        });
                      miningModes.choose(mode);
                      setOpenMenu(null);
                    }}
                  >
                    {mode === "rounds" ? "WEN rounds · 10m" : "Pulse"}
                  </button>
                ))}
              {!miningModes && !isSolanaVenue && (
                <button
                  type="button"
                  data-testid={`chart-series-style-footprint-${tile.id}`}
                  className={
                    isFootprint && !showTechnicals ? "is-selected" : ""
                  }
                  onClick={() => {
                    setShowTechnicals(false);
                    onChangeTile({ ...tile, style: "footprint" });
                    setOpenMenu(null);
                  }}
                >
                  <TradeChartIcon kind="footprint" size={14} />
                  <span>{t("Footprint")}</span>
                </button>
              )}
              <button
                type="button"
                data-testid={`chart-series-style-technicals-${tile.id}`}
                className={showTechnicals ? "is-selected" : ""}
                onClick={() => {
                  miningModes?.choose("candles");
                  setShowTechnicals((v) => !v);
                  setOpenMenu(null);
                }}
              >
                <TradeChartIcon kind="technicals" size={14} />
                <span>{t("Technicals")}</span>
              </button>
              <span className="trade-menu-section-label">
                {t("Aggregation")}
              </span>
              {CANDLE_STYLES.filter((st) => st.id !== "footprint").map((st) => (
                <button
                  key={st.id}
                  type="button"
                  className={
                    tile.style === st.id && !showTechnicals ? "is-selected" : ""
                  }
                  onClick={() => {
                    setShowTechnicals(false);
                    miningModes?.choose("candles");
                    onChangeTile({ ...tile, style: st.id as CandleStyle });
                    setOpenMenu(null);
                  }}
                >
                  {t(st.label)}
                </button>
              ))}
            </div>
          )}
        </div>

        {indScripts.length > 0 && (
          <div className="trade-tile-menu-anchor trd-dd-wrap">
            <button
              type="button"
              className={`trd-bar-trigger trd-dd-trigger ${openMenu === "indicators" ? "is-open" : ""} ${activeIndCount > 0 ? "has-active" : ""}`}
              data-testid={`chart-indicators-btn-${tile.id}`}
              aria-label={t("Indicators")}
              title={t("Indicators")}
              aria-haspopup="menu"
              aria-expanded={openMenu === "indicators"}
              data-script-id={
                tile.scriptId ??
                activeIndicators[activeIndicators.length - 1]?.scriptId ??
                ""
              }
              onClick={() =>
                setOpenMenu((m) => (m === "indicators" ? null : "indicators"))
              }
            >
              <TradeChartIcon kind="fx" size={14} />
              {activeIndCount > 0 && (
                <em className="trd-dd-badge">{activeIndCount}</em>
              )}
              <ChevronDown size={11} aria-hidden="true" />
            </button>
            {openMenu === "indicators" && (
              <div
                className="trade-tile-popover trd-dd-menu"
                role="menu"
                data-testid={`chart-indicators-menu-${tile.id}`}
                aria-label={t("Indicators")}
              >
                {indScripts.map((sc) => {
                  const checked = activeIndicators.some(
                    (i) => i.scriptId === sc.id,
                  );
                  return (
                    <div className="trd-dd-row" key={sc.id}>
                      <button
                        type="button"
                        role="menuitemcheckbox"
                        aria-checked={checked}
                        className={`trd-dd-item ${checked ? "is-selected" : ""}`}
                        data-testid={`ind-check-${sc.id}`}
                        onClick={() => toggleTileIndicator(sc.id)}
                      >
                        <span className="trd-dd-check">
                          {checked ? "✓" : ""}
                        </span>
                        <span className="trd-dd-label">{sc.name}</span>
                      </button>
                      <button
                        type="button"
                        className={`icon-button trd-dd-gear ${editingIndId === sc.id ? "is-selected" : ""}`}
                        aria-label={t("Settings")}
                        onClick={(e) => {
                          e.stopPropagation();
                          if (!checked) toggleTileIndicator(sc.id);
                          setEditingIndId((prev) =>
                            prev === sc.id ? null : sc.id,
                          );
                          setOpenMenu(null);
                        }}
                      >
                        <Settings size={11} aria-hidden="true" />
                      </button>
                    </div>
                  );
                })}
                <div className="trd-dd-foot">
                  {activeIndCount > 0 && (
                    <button
                      type="button"
                      className="trade-mini-btn"
                      onClick={() =>
                        setTileIndicators(
                          activeIndicators.filter(
                            (i) => !indScripts.some((s) => s.id === i.scriptId),
                          ),
                        )
                      }
                    >
                      {t("Clear")}
                    </button>
                  )}
                  {onOpenIndicators && (
                    <button
                      type="button"
                      className="trade-menu-footer-link"
                      onClick={() => {
                        setOpenMenu(null);
                        onOpenIndicators();
                      }}
                    >
                      {t("Library")}
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>
        )}

        {activeIndicators.length > 0 && (
          <button
            type="button"
            className={`trd-bar-trigger trd-bar-icon ${indicatorsHidden ? "is-open" : ""}`}
            data-testid={`chart-hide-indicators-${tile.id}`}
            aria-label={`${t(indicatorsHidden ? "Show" : "Hide")} ${t("Indicators")}`}
            title={`${t(indicatorsHidden ? "Show" : "Hide")} ${t("Indicators")}`}
            aria-pressed={indicatorsHidden}
            onClick={() => setIndicatorsHidden((v) => !v)}
          >
            {indicatorsHidden ? (
              <EyeOff size={14} aria-hidden="true" />
            ) : (
              <Eye size={14} aria-hidden="true" />
            )}
          </button>
        )}

        {stratScripts.length > 0 && (
          <div className="trade-tile-menu-anchor trd-dd-wrap">
            <button
              type="button"
              className={`trd-bar-trigger trd-dd-trigger ${openMenu === "strategies" ? "is-open" : ""} ${activeStratCount > 0 ? "has-active" : ""}`}
              data-testid={`chart-strategies-btn-${tile.id}`}
              data-script-id={tile.scriptId ?? ""}
              aria-label={t("Strategies")}
              title={t("Strategies")}
              aria-haspopup="menu"
              aria-expanded={openMenu === "strategies"}
              onClick={() =>
                setOpenMenu((m) => (m === "strategies" ? null : "strategies"))
              }
            >
              <Zap size={13} aria-hidden="true" />
              {activeStratCount > 0 && (
                <em className="trd-dd-badge">{activeStratCount}</em>
              )}
              <ChevronDown size={11} aria-hidden="true" />
            </button>
            {openMenu === "strategies" && (
              <div
                className="trade-tile-popover trd-dd-menu"
                role="menu"
                data-testid={`chart-strategies-menu-${tile.id}`}
                aria-label={t("Strategies")}
              >
                {stratScripts.map((sc) => {
                  const checked = activeIndicators.some(
                    (i) => i.scriptId === sc.id,
                  );
                  return (
                    <div className="trd-dd-row" key={sc.id}>
                      <button
                        type="button"
                        role="menuitemcheckbox"
                        aria-checked={checked}
                        className={`trd-dd-item ${checked ? "is-selected" : ""}`}
                        data-testid={`strat-check-${sc.id}`}
                        onClick={() => toggleTileIndicator(sc.id)}
                      >
                        <span className="trd-dd-check">
                          {checked ? "✓" : ""}
                        </span>
                        <span className="trd-dd-label">{sc.name}</span>
                      </button>
                      {onOpenWorkflowGrid && (
                        <button
                          type="button"
                          className="icon-button trd-dd-gear"
                          aria-label={t("Edit")}
                          onClick={() => {
                            setOpenMenu(null);
                            onOpenWorkflowGrid();
                          }}
                        >
                          <Settings size={11} aria-hidden="true" />
                        </button>
                      )}
                    </div>
                  );
                })}
                <div className="trd-dd-foot">
                  {activeStratCount > 0 && (
                    <button
                      type="button"
                      className="trade-mini-btn"
                      onClick={() =>
                        setTileIndicators(
                          activeIndicators.filter(
                            (i) =>
                              !stratScripts.some((s) => s.id === i.scriptId),
                          ),
                        )
                      }
                    >
                      {t("Clear")}
                    </button>
                  )}
                  {onOpenWorkflowGrid && (
                    <button
                      type="button"
                      className="trade-menu-footer-link"
                      onClick={() => {
                        setOpenMenu(null);
                        onOpenWorkflowGrid();
                      }}
                    >
                      {t("Strategies")}
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>
        )}

        {!isFootprint && !showTechnicals && (
          <div className="trade-tile-menu-anchor trd-dd-wrap">
            <button
              type="button"
              className={`trd-bar-trigger trd-dd-trigger ${openMenu === "layers" ? "is-open" : ""} ${activeLayerCount > 0 ? "has-active" : ""}`}
              aria-label={t("Layers")}
              title={t("Layers")}
              aria-haspopup="menu"
              aria-expanded={openMenu === "layers"}
              data-testid={`chart-layers-btn-${tile.id}`}
              onClick={() => {
                setEditingLayerStyleId(null);
                setOpenMenu((m) => (m === "layers" ? null : "layers"));
              }}
            >
              <Layers size={13} aria-hidden="true" />
              {activeLayerCount > 0 && (
                <em className="trd-dd-badge">{activeLayerCount}</em>
              )}
              <ChevronDown size={11} aria-hidden="true" />
            </button>
            {openMenu === "layers" && (
              <div
                className="trade-tile-popover is-list trd-layers-popover"
                role="menu"
                aria-label={t("Layers")}
                data-testid={`chart-layers-menu-${tile.id}`}
              >
                <span className="trade-menu-section-label">
                  {miningModes ? "Mining" : t("Execution")}
                </span>
                {(
                  [
                    {
                      key: "positions",
                      label: miningModes
                        ? "Live positions & boundaries"
                        : "Positions",
                      active: showPositions,
                      tid: `chart-layers-positions-${tile.id}`,
                    },
                    {
                      key: "openOrders",
                      label: miningModes
                        ? "Queued rounds & allocation"
                        : "Orders",
                      active: showOrders,
                      tid: `chart-layers-orders-${tile.id}`,
                    },
                    {
                      key: "tpSl",
                      label: "TP / SL",
                      active: showTpSl,
                      tid: `chart-layers-tpsl-${tile.id}`,
                    },
                    {
                      key: "taskOverlays",
                      label: "Task pins & grids",
                      active: showTaskOverlays,
                      tid: `chart-layers-tasks-${tile.id}`,
                    },
                  ] as const
                )
                  .filter(
                    (item) =>
                      !miningModes ||
                      (item.key !== "tpSl" && item.key !== "taskOverlays"),
                  )
                  .map((item) => (
                    <button
                      key={item.key}
                      type="button"
                      role="menuitemcheckbox"
                      aria-checked={item.active}
                      aria-pressed={item.active}
                      data-testid={item.tid}
                      className={`trd-dd-item ${item.active ? "is-selected" : ""}`}
                      onClick={() => toggleDefaultTrueOverlay(item.key)}
                    >
                      <span className="trd-dd-check">
                        {item.active ? "✓" : ""}
                      </span>
                      <span className="trd-dd-label">{t(item.label)}</span>
                    </button>
                  ))}
                <button
                  type="button"
                  role="menuitemcheckbox"
                  aria-checked={showClosedTrades}
                  aria-pressed={showClosedTrades}
                  data-testid={`chart-layers-closed-${tile.id}`}
                  className={`trd-dd-item ${showClosedTrades ? "is-selected" : ""}`}
                  onClick={() => toggleDefaultTrueOverlay("closedTrades")}
                >
                  <span className="trd-dd-check">
                    {showClosedTrades ? "✓" : ""}
                  </span>
                  <span className="trd-dd-label">
                    {miningModes ? "Settled rounds" : t("Closed Trades")}
                  </span>
                </button>
                {!miningModes && isReadOnlyVenue && crossVenueHlMatch && (
                  <button
                    type="button"
                    role="menuitemcheckbox"
                    aria-checked={showCrossVenueOrders}
                    aria-pressed={showCrossVenueOrders}
                    className={`trd-dd-item ${showCrossVenueOrders ? "is-selected" : ""}`}
                    data-testid={`chart-layers-cross-orders-${tile.id}`}
                    onClick={() =>
                      onChangeTile({
                        ...tile,
                        overlays: {
                          ...(tile.overlays ?? {}),
                          crossVenueOrders: !showCrossVenueOrders,
                        },
                      })
                    }
                  >
                    <span className="trd-dd-check">
                      {showCrossVenueOrders ? "✓" : ""}
                    </span>
                    <span className="trd-dd-label">
                      {t("Cross-venue HL orders")}
                    </span>
                  </button>
                )}

                <span className="trade-menu-section-label">{t("Events")}</span>
                {onToggleEvents && (
                  <div className="trd-layers-inline-group">
                    <button
                      type="button"
                      role="menuitemcheckbox"
                      aria-checked={newsMode !== "off"}
                      className={`trd-dd-item ${newsMode !== "off" ? "is-selected" : ""}`}
                      aria-pressed={newsMode !== "off"}
                      data-testid={`chart-layers-events-${tile.id}`}
                      onClick={() =>
                        setNewsOverlayMode(
                          newsMode === "off" ? "symbol" : "off",
                        )
                      }
                    >
                      <span className="trd-dd-check">
                        {newsMode !== "off" ? "✓" : ""}
                      </span>
                      <span className="trd-dd-label">{t("Events")}</span>
                    </button>
                    <div
                      className="trd-layers-seg"
                      role="group"
                      aria-label={t("News filter")}
                    >
                      {(
                        [
                          { id: "off", label: "Off" },
                          { id: "symbol", label: "Symbol" },
                          { id: "breaking", label: "Breaking" },
                          { id: "all", label: "All" },
                        ] as const
                      ).map((m) => (
                        <button
                          key={m.id}
                          type="button"
                          data-testid={`chart-layers-news-${m.id}-${tile.id}`}
                          className={newsMode === m.id ? "is-selected" : ""}
                          onClick={() => setNewsOverlayMode(m.id)}
                        >
                          {t(m.label)}
                        </button>
                      ))}
                    </div>
                  </div>
                )}
                <div className="trd-layers-inline-group">
                  <button
                    type="button"
                    role="menuitemcheckbox"
                    aria-checked={showEconomicCalendar}
                    aria-pressed={showEconomicCalendar}
                    data-testid={`chart-layers-calendar-${tile.id}`}
                    className={`trd-dd-item ${showEconomicCalendar ? "is-selected" : ""}`}
                    onClick={() => toggleOverlay("economicCalendar")}
                  >
                    <span className="trd-dd-check">
                      {showEconomicCalendar ? "✓" : ""}
                    </span>
                    <span className="trd-dd-label">{t("Calendar")}</span>
                  </button>
                  {showEconomicCalendar && (
                    <div
                      className="trd-layers-seg"
                      role="group"
                      aria-label={t("Calendar impact")}
                    >
                      {(
                        [
                          { id: "all", label: "All" },
                          { id: "high", label: "High" },
                        ] as const
                      ).map((imp) => (
                        <button
                          key={imp.id}
                          type="button"
                          data-testid={`chart-layers-cal-${imp.id}-${tile.id}`}
                          className={
                            calendarImpact === imp.id ? "is-selected" : ""
                          }
                          onClick={() =>
                            onChangeTile({
                              ...tile,
                              overlays: {
                                ...(tile.overlays ?? {}),
                                calendarImpact: imp.id,
                              },
                            })
                          }
                        >
                          {t(imp.label)}
                        </button>
                      ))}
                    </div>
                  )}
                </div>

                <span className="trade-menu-section-label">
                  {t("Orderflow & Structure")}
                </span>
                <div className="trd-dd-row">
                  <button
                    type="button"
                    role="menuitemcheckbox"
                    aria-checked={volumeProfileMode === "visible"}
                    className={`trd-dd-item ${volumeProfileMode === "visible" ? "is-selected" : ""}`}
                    onClick={() => setVolumeProfileMode("visible")}
                  >
                    <span className="trd-dd-check">
                      {volumeProfileMode === "visible" ? "✓" : ""}
                    </span>
                    <span className="trd-dd-label">
                      {t("Visible Volume Profile")}
                    </span>
                  </button>
                  <button
                    type="button"
                    className={`icon-button trd-dd-gear ${editingLayerStyleId === "volumeProfile" ? "is-selected" : ""}`}
                    data-testid="layer-style-btn-volumeProfile"
                    aria-label={t("Style")}
                    onClick={(e) => {
                      e.stopPropagation();
                      setEditingLayerStyleId((prev) =>
                        prev === "volumeProfile" ? null : "volumeProfile",
                      );
                    }}
                  >
                    <Settings size={11} aria-hidden="true" />
                  </button>
                </div>
                <button
                  type="button"
                  role="menuitemcheckbox"
                  aria-checked={volumeProfileMode === "session"}
                  className={`trd-dd-item ${volumeProfileMode === "session" ? "is-selected" : ""}`}
                  onClick={() => setVolumeProfileMode("session")}
                >
                  <span className="trd-dd-check">
                    {volumeProfileMode === "session" ? "✓" : ""}
                  </span>
                  <span className="trd-dd-label">
                    {t("Session Volume Profile")}
                  </span>
                </button>
                {renderLayerStyleEditor("volumeProfile")}
                {(
                  [
                    {
                      key: "heatmap",
                      label: "Heatmap",
                      active: showHeatmap,
                      tid: `chart-layers-heatmap-${tile.id}`,
                      styleId: null as ChartLayerStyleId | null,
                    },
                    {
                      key: "liquidations",
                      label: "Liquidations",
                      active: showLiquidations,
                      tid: `chart-layers-liquidations-${tile.id}`,
                      styleId: "liquidations" as ChartLayerStyleId | null,
                    },
                    {
                      key: "estimatedLiqMap",
                      label: "Liq Heatmap",
                      active: showEstimatedLiqMap,
                      tid: `chart-layers-liqmap-${tile.id}`,
                      styleId: "estimatedLiqMap" as ChartLayerStyleId | null,
                    },
                    {
                      key: "onCandleFootprint",
                      label: "On-Candle Footprint",
                      active: showOnCandleFootprint,
                      tid: `chart-layers-footprint-${tile.id}`,
                      styleId: "onCandleFootprint" as ChartLayerStyleId | null,
                    },
                    {
                      key: "tpo",
                      label: "TPO Profile",
                      active: showTPO,
                      tid: `chart-layers-tpo-${tile.id}`,
                      styleId: null as ChartLayerStyleId | null,
                    },
                    {
                      key: "oiFundingPane",
                      label: "OI & Funding",
                      active: showOiFundingPane,
                      tid: `chart-layers-oifunding-${tile.id}`,
                      styleId: null as ChartLayerStyleId | null,
                    },
                    {
                      key: "compositePane",
                      label: "Composite Flow",
                      active: showCompositePane,
                      tid: `chart-layers-composite-${tile.id}`,
                      styleId: null as ChartLayerStyleId | null,
                    },
                    {
                      key: "smcStructure",
                      label: "Structure (SMC)",
                      active: showSmcStructure,
                      tid: `chart-layers-smc-${tile.id}`,
                      styleId: "smcStructure" as ChartLayerStyleId | null,
                    },
                    {
                      key: "fvgZones",
                      label: "Fair Value Gaps (FVG)",
                      active: showFvgZones,
                      tid: `chart-layers-fvg-${tile.id}`,
                      styleId: "fvgZones" as ChartLayerStyleId | null,
                    },
                    {
                      key: "sessionSweeps",
                      label: "Session Sweeps",
                      active: showSessionSweeps,
                      tid: `chart-layers-sessions-${tile.id}`,
                      styleId: "sessionSweeps" as ChartLayerStyleId | null,
                    },
                  ] as const
                )
                  .filter((item) =>
                    miningModes
                      ? [
                          "smcStructure",
                          "fvgZones",
                          "sessionSweeps",
                          "tpo",
                        ].includes(item.key)
                      : !isSolanaVenue ||
                        !PERP_ONLY_CHART_OVERLAYS.has(item.key),
                  )
                  .map((item) => (
                    <div key={item.key}>
                      <div className="trd-dd-row">
                        <button
                          type="button"
                          role="menuitemcheckbox"
                          aria-checked={item.active}
                          aria-pressed={item.active}
                          data-testid={item.tid}
                          className={`trd-dd-item ${item.active ? "is-selected" : ""}`}
                          onClick={() => toggleOverlay(item.key)}
                        >
                          <span className="trd-dd-check">
                            {item.active ? "✓" : ""}
                          </span>
                          <span className="trd-dd-label">{t(item.label)}</span>
                        </button>
                        {item.styleId && (
                          <button
                            type="button"
                            className={`icon-button trd-dd-gear ${editingLayerStyleId === item.styleId ? "is-selected" : ""}`}
                            data-testid={`layer-style-btn-${item.styleId}`}
                            aria-label={t("Style")}
                            onClick={(e) => {
                              e.stopPropagation();
                              setEditingLayerStyleId((prev) =>
                                prev === item.styleId ? null : item.styleId,
                              );
                            }}
                          >
                            <Settings size={11} aria-hidden="true" />
                          </button>
                        )}
                      </div>
                      {item.styleId
                        ? renderLayerStyleEditor(item.styleId)
                        : null}
                    </div>
                  ))}
                <span className="trade-menu-section-label">{t("Compare")}</span>
                <div
                  className="trd-layers-compare-list"
                  data-testid={`chart-compare-section-${tile.id}`}
                >
                  <button
                    type="button"
                    className={`trd-dd-item ${!tile.compareOverlay ? "is-selected" : ""}`}
                    onClick={() => selectCompareOverlay(null)}
                  >
                    <span className="trd-dd-check">
                      {!tile.compareOverlay ? "✓" : ""}
                    </span>
                    <span className="trd-dd-label">{t("None")}</span>
                  </button>
                  {comparePresets.map((preset) => {
                    const activeRef =
                      tile.compareOverlay?.venue === preset.venue &&
                      tile.compareOverlay?.symbol === preset.symbol;
                    return (
                      <button
                        key={`${preset.venue}:${preset.symbol}`}
                        type="button"
                        className={`trd-dd-item ${activeRef ? "is-selected" : ""}`}
                        onClick={() =>
                          selectCompareOverlay(activeRef ? null : preset)
                        }
                      >
                        <span className="trd-dd-check">
                          {activeRef ? "✓" : ""}
                        </span>
                        <span className="trd-dd-label">{preset.label}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        )}

        {isSolanaVenue && (
          <div className="trade-solana-tools">
            <div
              className="trade-mode-seg"
              role="group"
              aria-label={t("Chart price scale")}
            >
              <button
                type="button"
                className={`trade-mini-btn ${priceMode === "price" ? "is-selected" : ""}`}
                aria-pressed={priceMode === "price"}
                onClick={() => onChangeTile({ ...tile, priceMode: "price" })}
              >
                {t("Price")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn ${priceMode === "mcap" ? "is-selected" : ""}`}
                aria-pressed={priceMode === "mcap"}
                onClick={() => onChangeTile({ ...tile, priceMode: "mcap" })}
              >
                {t("MCap")}
              </button>
            </div>

            {solanaPools.length > 0 && activePool && (
              <div className="trade-tile-menu-anchor">
                <button
                  type="button"
                  className="trade-mini-btn trd-pool-btn"
                  data-testid={`chart-pool-btn-${tile.id}`}
                  aria-expanded={openMenu === "pools"}
                  onClick={() =>
                    setOpenMenu((m) => (m === "pools" ? null : "pools"))
                  }
                >
                  <Droplets size={11} aria-hidden="true" />
                  <span>
                    {activePool.dex} ·{" "}
                    {formatCompactMarketCap(activePool.liquidityUsd ?? 0)}
                  </span>
                  <ChevronDown size={11} aria-hidden="true" />
                </button>
                {openMenu === "pools" && (
                  <div
                    className="trade-tile-popover is-list trd-pool-popover"
                    data-testid={`chart-pool-menu-${tile.id}`}
                  >
                    {solanaPools.map((pl) => (
                      <button
                        key={pl.address}
                        type="button"
                        className={
                          pl.address === activePool.address ? "is-selected" : ""
                        }
                        onClick={() => {
                          onChangeTile({ ...tile, pool: pl.address });
                          setOpenMenu(null);
                        }}
                      >
                        <span>
                          {pl.dex} ({pl.baseSymbol || "?"}/
                          {pl.quoteSymbol || "USD"})
                        </span>
                        <span className="mono subtle">
                          {formatCompactMarketCap(pl.liquidityUsd ?? 0)}
                        </span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}

            <button
              type="button"
              className={`icon-button ${showSwapMarkers ? "is-selected" : ""}`}
              aria-label={t("Swap markers")}
              aria-pressed={showSwapMarkers}
              title={t("Swap markers")}
              onClick={() =>
                onChangeTile({ ...tile, showSwapMarkers: !showSwapMarkers })
              }
            >
              <MapPin size={13} aria-hidden="true" />
            </button>

            {activeByokProviders.length > 0 && (
              <div className="trade-tile-menu-anchor">
                <button
                  type="button"
                  className={`trade-mini-btn ${activeProvider !== "auto" ? "is-selected" : ""}`}
                  aria-label={t("Chart provider")}
                  aria-expanded={openMenu === "provider"}
                  onClick={() =>
                    setOpenMenu((m) => (m === "provider" ? null : "provider"))
                  }
                >
                  {BYOK_PROVIDER_LABELS[activeProvider]}
                </button>
                {openMenu === "provider" && (
                  <div className="trade-tile-popover is-list">
                    {(
                      [
                        "auto",
                        "jupiter",
                        "geckoterminal",
                        ...activeByokProviders,
                      ] as SolanaOHLCVProviderId[]
                    ).map((pid) => (
                      <button
                        key={pid}
                        type="button"
                        className={activeProvider === pid ? "is-selected" : ""}
                        onClick={() => {
                          onChangeTile({ ...tile, provider: pid });
                          setOpenMenu(null);
                        }}
                      >
                        {BYOK_PROVIDER_LABELS[pid]}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        )}

        <div className="trade-tile-icon-group">
          {narrowChartTools ? (
            <div className="trade-tile-menu-anchor trd-narrow-dd-anchor">
              <button
                type="button"
                className={`trd-bar-trigger trd-narrow-dd-trigger ${openMenu === "moreTools" ? "is-open" : ""}`}
                data-testid={`chart-tools-overflow-btn-${tile.id}`}
                aria-label={t("Tools")}
                title={t("Tools")}
                aria-haspopup="menu"
                aria-expanded={openMenu === "moreTools"}
                onClick={() =>
                  setOpenMenu((m) => (m === "moreTools" ? null : "moreTools"))
                }
              >
                <span>{t("Tools")}</span>
                <ChevronDown size={11} aria-hidden="true" />
              </button>
              {openMenu === "moreTools" && (
                <div
                  className="trade-tile-popover is-list trd-narrow-dd-menu trd-chart-tools-popover"
                  role="menu"
                  data-testid={`chart-tools-overflow-menu-${tile.id}`}
                >
                  {!isFootprint && !showTechnicals && (
                    <>
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`chart-ai-range-btn-${tile.id}`}
                        className={aiRange || copilotOpen ? "is-selected" : ""}
                        onClick={() => {
                          setOpenMenu(null);
                          toggleAiRangeMode();
                        }}
                      >
                        <Sparkles size={13} aria-hidden="true" />
                        <span>{t("AI Copilot")}</span>
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`chart-replay-btn-${tile.id}`}
                        className={replayActive ? "is-selected" : ""}
                        disabled={candles.length < 2}
                        onClick={() => {
                          setOpenMenu(null);
                          toggleReplayMode();
                        }}
                      >
                        <History size={13} aria-hidden="true" />
                        <span>{t("Bar Replay")}</span>
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`chart-snapshot-copy-${tile.id}`}
                        disabled={snapshotBusy}
                        onClick={() => void handleCopySnapshot()}
                      >
                        <Copy size={13} aria-hidden="true" />
                        <span>{t("Copy image")}</span>
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`chart-snapshot-download-${tile.id}`}
                        disabled={snapshotBusy}
                        onClick={() => void handleDownloadSnapshot()}
                      >
                        <Download size={13} aria-hidden="true" />
                        <span>{t("Download PNG")}</span>
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`chart-snapshot-journal-${tile.id}`}
                        disabled={snapshotBusy}
                        onClick={() => void handleSaveSnapshotToJournalIdea()}
                      >
                        <BookOpen size={13} aria-hidden="true" />
                        <span>{t("Save to Journal Idea")}</span>
                      </button>
                    </>
                  )}
                  <button
                    type="button"
                    role="menuitem"
                    data-testid={`chart-settings-btn-${tile.id}`}
                    onClick={() => {
                      setOpenMenu(null);
                      setChartSettingsTab("symbol");
                      setChartSettingsOpen(true);
                    }}
                  >
                    <Settings size={13} aria-hidden="true" />
                    <span>{t("Chart settings")}</span>
                  </button>
                </div>
              )}
            </div>
          ) : (
            <div className="trade-tile-extra-tools">
              {isTileRecorded && (
                <button
                  type="button"
                  className="trd-bar-trigger trd-bar-icon trd-rec-btn is-recording"
                  data-testid={`chart-recording-badge-${tile.id}`}
                  title={t("Recording 24/7 — open chart data settings")}
                  aria-label={t("Recording 24/7")}
                  onClick={() => {
                    setOpenMenu(null);
                    setChartSettingsTab("events");
                    setChartSettingsOpen(true);
                  }}
                >
                  <Radio size={13} aria-hidden="true" />
                </button>
              )}

              {!isFootprint && !showTechnicals && (
                <>
                  <button
                    type="button"
                    className={`trd-bar-trigger trd-bar-icon trd-ai-range-btn ${aiRange || copilotOpen ? "is-open" : ""}`}
                    data-testid={`chart-ai-range-btn-${tile.id}`}
                    aria-label={t("AI Copilot")}
                    aria-pressed={Boolean(aiRange || copilotOpen)}
                    title={t("AI Copilot — select chart range")}
                    onClick={toggleAiRangeMode}
                  >
                    <Sparkles size={14} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className={`trd-bar-trigger trd-bar-icon ${replayActive ? "is-open" : ""}`}
                    data-testid={`chart-replay-btn-${tile.id}`}
                    aria-label={t("Bar Replay")}
                    aria-pressed={replayActive}
                    title={t("Bar Replay")}
                    disabled={
                      candles.length < 2 ||
                      (!replayActive && replayCutoffTime != null)
                    }
                    onClick={toggleReplayMode}
                  >
                    <History size={14} aria-hidden="true" />
                  </button>
                </>
              )}

              {!showTechnicals && (
                <div className="trade-tile-menu-anchor trd-snapshot-anchor">
                  <button
                    type="button"
                    className={`trd-bar-trigger trd-snapshot-trigger ${openMenu === "snapshot" ? "is-open" : ""}`}
                    data-testid={`chart-screenshot-${tile.id}`}
                    aria-label={t("Snapshot & share")}
                    title={t("Snapshot & share")}
                    aria-haspopup="menu"
                    aria-expanded={openMenu === "snapshot"}
                    disabled={snapshotBusy}
                    onClick={() =>
                      setOpenMenu((m) => (m === "snapshot" ? null : "snapshot"))
                    }
                  >
                    <Camera size={14} aria-hidden="true" />
                    <ChevronDown size={10} aria-hidden="true" />
                  </button>
                  {openMenu === "snapshot" && (
                    <div
                      className="trade-tile-popover trd-snapshot-menu"
                      role="menu"
                      data-testid={`chart-snapshot-menu-${tile.id}`}
                      onClick={(e) => e.stopPropagation()}
                    >
                      <button
                        type="button"
                        role="menuitem"
                        className="trd-snapshot-item"
                        data-testid={`chart-snapshot-copy-${tile.id}`}
                        disabled={snapshotBusy}
                        onClick={() => void handleCopySnapshot()}
                      >
                        <Copy size={13} aria-hidden="true" />
                        <span>{t("Copy image")}</span>
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        className="trd-snapshot-item"
                        data-testid={`chart-snapshot-download-${tile.id}`}
                        disabled={snapshotBusy}
                        onClick={() => void handleDownloadSnapshot()}
                      >
                        <Download size={13} aria-hidden="true" />
                        <span>{t("Download PNG")}</span>
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        className="trd-snapshot-item"
                        data-testid={`chart-snapshot-journal-${tile.id}`}
                        disabled={snapshotBusy}
                        onClick={() => void handleSaveSnapshotToJournalIdea()}
                      >
                        <BookOpen size={13} aria-hidden="true" />
                        <span>{t("Save to Journal Idea")}</span>
                      </button>
                      <div className="trd-snapshot-sep" />
                      <label className="trd-snapshot-opt">
                        <input
                          type="checkbox"
                          data-testid={`chart-snapshot-hide-pnl-${tile.id}`}
                          checked={snapshotPrefs.hidePositions}
                          onChange={(e) =>
                            updateSnapshotPref({
                              hidePositions: e.target.checked,
                            })
                          }
                        />
                        <span>{t("Hide positions / PnL")}</span>
                      </label>
                      <label className="trd-snapshot-opt">
                        <input
                          type="checkbox"
                          data-testid={`chart-snapshot-brand-${tile.id}`}
                          checked={snapshotPrefs.includeBrand}
                          onChange={(e) =>
                            updateSnapshotPref({
                              includeBrand: e.target.checked,
                            })
                          }
                        />
                        <span>{t("Brand signature bar")}</span>
                      </label>
                      <label className="trd-snapshot-opt">
                        <input
                          type="checkbox"
                          data-testid={`chart-snapshot-header-${tile.id}`}
                          checked={snapshotPrefs.includeHeader}
                          onChange={(e) =>
                            updateSnapshotPref({
                              includeHeader: e.target.checked,
                            })
                          }
                        />
                        <span>{t("Show header strip")}</span>
                      </label>
                    </div>
                  )}
                </div>
              )}

              <button
                type="button"
                className={`trd-bar-trigger trd-bar-icon ${chartSettingsOpen ? "is-open" : ""}`}
                data-testid={`chart-settings-btn-${tile.id}`}
                aria-label={t("Chart settings")}
                title={t("Chart settings")}
                aria-expanded={chartSettingsOpen}
                onClick={() => {
                  setOpenMenu(null);
                  setChartSettingsTab("symbol");
                  setChartSettingsOpen(true);
                }}
              >
                <Settings size={14} aria-hidden="true" />
              </button>
            </div>
          )}

          {onToggleExpand && (
            <button
              type="button"
              className={`trd-bar-trigger trd-bar-icon ${isExpanded ? "is-open" : ""}`}
              data-testid={`chart-expand-btn-${tile.id}`}
              aria-label={isExpanded ? t("Restore chart") : t("Expand chart")}
              title={isExpanded ? t("Restore chart") : t("Expand chart")}
              aria-pressed={isExpanded}
              onClick={() => onToggleExpand()}
            >
              {isExpanded ? (
                <Minimize2 size={14} aria-hidden="true" />
              ) : (
                <Maximize2 size={14} aria-hidden="true" />
              )}
            </button>
          )}
        </div>
      </header>

      {!isFootprint && replayActive && candles.length > 0 && (
        <div
          className="trd-replay-bar"
          data-testid={`chart-replay-bar-${tile.id}`}
        >
          <div className="trd-replay-transport">
            <button
              type="button"
              className={`icon-button ${replayPlaying ? "is-selected" : ""}`}
              data-testid={`chart-replay-play-${tile.id}`}
              aria-label={replayPlaying ? t("Pause") : t("Play")}
              title={replayPlaying ? t("Pause") : t("Play")}
              onClick={() => setReplayPlaying((v) => !v)}
            >
              {replayPlaying ? (
                <Pause size={13} aria-hidden="true" />
              ) : (
                <Play size={13} aria-hidden="true" />
              )}
            </button>
            <button
              type="button"
              className="trade-mini-btn"
              data-testid={`chart-replay-step-${tile.id}`}
              aria-label={t("Step")}
              disabled={replayIndex >= candles.length - 1}
              onClick={() => stepReplayForward(1)}
            >
              <ChevronRight size={12} aria-hidden="true" />
              <span>+1</span>
            </button>
            <button
              type="button"
              className="trade-mini-btn"
              data-testid={`chart-replay-step5-${tile.id}`}
              aria-label={t("Step 5 bars")}
              disabled={replayIndex >= candles.length - 1}
              onClick={() => stepReplayForward(5)}
            >
              <span>+5</span>
            </button>
            <button
              type="button"
              className="icon-button"
              aria-label={t("Reset")}
              title={t("Reset")}
              onClick={resetReplayMode}
            >
              <RotateCcw size={13} aria-hidden="true" />
            </button>
            <div className="trd-fp-seg" role="group" aria-label={t("Speed")}>
              {([1, 2, 5, 10] as const).map((spd) => (
                <button
                  key={spd}
                  type="button"
                  className={replaySpeed === spd ? "is-selected" : ""}
                  onClick={() => setReplaySpeed(spd)}
                >
                  {spd}x
                </button>
              ))}
            </div>
          </div>

          <div className="trd-replay-scrub-wrap">
            <input
              type="range"
              className="trd-replay-scrubber"
              aria-label={t("Replay bar")}
              min={0}
              max={Math.max(0, candles.length - 1)}
              value={Math.min(replayIndex, Math.max(0, candles.length - 1))}
              onChange={(e) => {
                setReplayPlaying(false);
                const prevIdx = replayIndexRef.current;
                const next = Number(e.target.value) || 0;
                replayIndexRef.current = next;
                setReplayIndex(next);
                if (next < prevIdx) {
                  setReplaySim(
                    createReplaySimState(accountEquityUsdRef.current),
                  );
                } else if (next > prevIdx) {
                  setReplaySim((cur) => {
                    let st = cur;
                    for (
                      let i = prevIdx + 1;
                      i <= next && i < candles.length;
                      i++
                    ) {
                      st = stepReplayBar(st, candles[i]);
                    }
                    return st;
                  });
                }
                if (candles[next]) {
                  onReplayCutoffChange?.(
                    tile.id,
                    candles[next].time + barSeconds,
                  );
                }
              }}
            />
            <span className="subtle mono">{`${replayIndex + 1}/${candles.length}`}</span>
          </div>

          <div className="trd-replay-sim">
            <div
              className="trd-fp-seg"
              role="group"
              aria-label={t("Order type")}
            >
              {(
                [
                  { id: "market", label: "Mkt" },
                  { id: "limit", label: "Lmt" },
                  { id: "stop", label: "Stp" },
                ] as const
              ).map((ot) => (
                <button
                  key={ot.id}
                  type="button"
                  className={replayOrderType === ot.id ? "is-selected" : ""}
                  onClick={() => {
                    setReplayOrderType(ot.id);
                    if (ot.id !== "market" && !replayTriggerPrice && latest) {
                      setReplayTriggerPrice(String(latest.close));
                    }
                  }}
                >
                  {t(ot.label)}
                </button>
              ))}
            </div>
            {replayOrderType !== "market" && (
              <input
                type="number"
                step="any"
                className="trd-replay-price mono"
                data-testid={`chart-replay-price-${tile.id}`}
                aria-label={t("Trigger price")}
                placeholder={t("Price")}
                value={replayTriggerPrice}
                onChange={(e) => setReplayTriggerPrice(e.target.value)}
              />
            )}
            <input
              type="number"
              className="trd-replay-qty mono"
              aria-label={t("Quantity")}
              min="0.01"
              step="0.25"
              value={replayQty}
              onChange={(e) => setReplayQty(e.target.value)}
            />
            <input
              type="number"
              step="any"
              className="trd-replay-bracket mono"
              aria-label={t("Stop Loss")}
              placeholder="SL"
              value={replayStopLoss}
              onChange={(e) => setReplayStopLoss(e.target.value)}
            />
            <input
              type="number"
              step="any"
              className="trd-replay-bracket mono"
              aria-label={t("Take Profit")}
              placeholder="TP"
              value={replayTakeProfit}
              onChange={(e) => setReplayTakeProfit(e.target.value)}
            />
            <button
              type="button"
              className="trade-mini-btn"
              data-testid={`chart-replay-buy-${tile.id}`}
              onClick={() => placeReplayOrder("buy")}
            >
              {t("Buy")}
            </button>
            <button
              type="button"
              className="trade-mini-btn"
              data-testid={`chart-replay-sell-${tile.id}`}
              onClick={() => placeReplayOrder("sell")}
            >
              {t("Sell")}
            </button>
            {replayStats.pendingCount > 0 && (
              <button
                type="button"
                className="trade-mini-btn"
                title={t("Cancel pending replay orders")}
                onClick={() =>
                  setReplaySim((prev) => ({ ...prev, pendingOrders: [] }))
                }
              >
                {replayStats.pendingCount} {t("Pend")}
              </button>
            )}
            {replaySim.position && (
              <button
                type="button"
                className="trade-mini-btn"
                data-testid={`chart-replay-flat-${tile.id}`}
                onClick={flattenReplay}
              >
                {t("Flat")}
              </button>
            )}
            {replaySim.trades.length > 0 && core.mode === "ready" && (
              <button
                type="button"
                className="trade-mini-btn"
                data-testid={`replay-save-journal-${tile.id}`}
                disabled={replaySaveBusy}
                onClick={() => void saveReplaySessionToJournal()}
              >
                {t("Save to Journal")}
              </button>
            )}
            <span
              className={`mono trd-replay-stats ${replayStats.totalPnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
              title={t(
                "Bar replay assumes full fills with no fees, queue or latency. Stops take priority. Intrabar entries require a confirming close for profit targets.",
              )}
              data-testid={`chart-replay-stats-${tile.id}`}
            >
              {`${replayStats.totalPnlUsd >= 0 ? "+" : "-"}$${Math.abs(replayStats.totalPnlUsd).toFixed(2)} · ${replayStats.tradeCount}T`}
            </span>
            <button
              type="button"
              className="icon-button"
              data-testid={`chart-replay-exit-${tile.id}`}
              aria-label={t("Exit")}
              title={t("Exit")}
              onClick={toggleReplayMode}
            >
              <X size={13} aria-hidden="true" />
            </button>
          </div>
        </div>
      )}

      {!isFootprint && latestRR && (
        <div className="trd-rr-bar" data-testid={`chart-rr-bar-${tile.id}`}>
          <div className="trd-rr-metrics mono">
            <strong className={latestRR.side === "buy" ? "wt-pos" : "wt-neg"}>
              {latestRR.side === "buy" ? t("Long") : t("Short")}
            </strong>
            <span>{`R:R ${latestRR.plan.rrRatio.toFixed(2)}`}</span>
            <span>{`SL ${formatMarketPrice(latestRR.pts.stop)}`}</span>
            <span>{`TP ${formatMarketPrice(latestRR.pts.target)}`}</span>
            <span>{`Qty ${latestRR.plan.quantity >= 1 ? latestRR.plan.quantity.toFixed(3) : latestRR.plan.quantity.toPrecision(3)}`}</span>
          </div>
          <div className="trd-rr-actions">
            <select
              aria-label={t("Risk %")}
              value={rrRiskPct}
              onChange={(e) => setRrRiskPct(Number(e.target.value) || 1)}
            >
              <option value={0.5}>0.5%</option>
              <option value={1}>1%</option>
              <option value={2}>2%</option>
            </select>
            {onPrefillBracketOrder && (
              <button
                type="button"
                className="trade-mini-btn"
                data-testid={`chart-rr-apply-${tile.id}`}
                onClick={() =>
                  onPrefillBracketOrder({
                    side: latestRR.side,
                    entry: latestRR.pts.entry,
                    stop: latestRR.pts.stop,
                    target: latestRR.pts.target,
                    quantity: latestRR.plan.quantity,
                  })
                }
              >
                {t("Size to ticket")}
              </button>
            )}
          </div>
        </div>
      )}

      {pendingModify && (
        <div
          className="trade-drag-confirm"
          data-testid={`chart-drag-confirm-${tile.id}`}
        >
          <span className="mono">
            {t("Move")} {pendingModify.symbol}
            {pendingModify.dragLabel ? ` ${pendingModify.dragLabel}` : ""}{" "}
            {formatMarketPrice(pendingModify.oldPrice)} →{" "}
            {formatMarketPrice(pendingModify.newPrice)}
            {pendingModify.previewLabel
              ? ` (${pendingModify.previewLabel})`
              : ""}
          </span>
          <div className="trade-pos-strip-actions">
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={modifyBusy}
              onClick={() => {
                if (!onApplyModifyLine) {
                  pendingModify.revert();
                  setPendingModify(null);
                  return;
                }
                setModifyBusy(true);
                void Promise.resolve(onApplyModifyLine(pendingModify))
                  .then(() => {
                    setPendingModify(null);
                  })
                  .catch(() => {
                    pendingModify.revert();
                    setPendingModify(null);
                  })
                  .finally(() => setModifyBusy(false));
              }}
            >
              {modifyBusy ? t("Working") : t("Apply")}
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={modifyBusy}
              onClick={() => {
                pendingModify.revert();
                setPendingModify(null);
              }}
            >
              {t("Cancel")}
            </button>
          </div>
        </div>
      )}

      <div className="trade-tile-stage">
        {miningModes?.pulse}
        {marketSeries && (marketSeries.stale || isFootprint) && (
          <span className="trade-source-pill mine-chart-source" role="status">
            {isFootprint ? "BTC · " + tile.venue : "BTC/USD · stale"}
          </span>
        )}
        {!isFootprint && !showTechnicals && (!isMini || isExpanded) && (
          <ChartDrawingRail
            tileId={tile.id}
            tool={
              effectiveDrawingsLocked &&
              tool !== "measure" &&
              tool !== "zoom_box"
                ? "none"
                : tool
            }
            cursorStyle={cursorStyle}
            activeStamp={activeStamp}
            magnet={magnetMode !== "off"}
            magnetMode={magnetMode}
            stayInDrawingMode={stayInDrawingMode}
            drawingsLocked={effectiveDrawingsLocked}
            drawingsHidden={effectiveDrawingsHidden}
            indicatorsHidden={indicatorsHidden}
            positionsHidden={positionsHiddenLocal}
            canUndo={canUndoDrawing}
            canRedo={canRedoDrawing}
            overlayCount={overlayCount}
            indicatorCount={activeIndicators.length}
            favorites={favoritesState}
            t={t}
            onSelectTool={(nextTool, bucketId?: DrawingBucketId) => {
              setTool(nextTool);
              if (nextTool !== "measure") setMeasureReadout(null);
              if (bucketId) {
                setFavoritesState((prev) => {
                  if (prev.lastByBucket[bucketId] === nextTool) return prev;
                  const next = {
                    ...prev,
                    lastByBucket: {
                      ...prev.lastByBucket,
                      [bucketId]: nextTool,
                    },
                  };
                  saveDrawingFavoritesState(next);
                  return next;
                });
              }
            }}
            onSelectCursorStyle={setCursorStyle}
            onSelectStamp={setActiveStamp}
            onToggleMagnet={() =>
              setMagnetMode((cur) =>
                cur === "off" ? lastActiveMagnetRef.current : "off",
              )
            }
            onSelectMagnetMode={(mode) => {
              if (mode === "weak" || mode === "strong") {
                lastActiveMagnetRef.current = mode;
              }
              setMagnetMode(mode);
            }}
            onToggleStayInDrawingMode={() => setStayInDrawingMode((v) => !v)}
            onUndo={onUndoDrawing}
            onRedo={onRedoDrawing}
            onToggleLock={() =>
              onToggleDrawingsLocked
                ? onToggleDrawingsLocked()
                : setLocalDrawingsLocked((v) => !v)
            }
            onToggleHide={() =>
              onToggleDrawingsHidden
                ? onToggleDrawingsHidden()
                : setLocalDrawingsHidden((v) => !v)
            }
            onToggleHideIndicators={() => setIndicatorsHidden((v) => !v)}
            onToggleHidePositions={() => setPositionsHiddenLocal((v) => !v)}
            onToggleHideAll={() => {
              const anyHidden =
                effectiveDrawingsHidden ||
                indicatorsHidden ||
                positionsHiddenLocal;
              const targetHidden = !anyHidden;
              if (effectiveDrawingsHidden !== targetHidden) {
                if (onToggleDrawingsHidden) onToggleDrawingsHidden();
                else setLocalDrawingsHidden(targetHidden);
              }
              setIndicatorsHidden(targetHidden);
              setPositionsHiddenLocal(targetHidden);
            }}
            onToggleFavoriteTool={(toolId) => {
              setFavoritesState((prev) => {
                const next = toggleFavoriteDrawingTool(prev, toolId);
                saveDrawingFavoritesState(next);
                return next;
              });
            }}
            onToggleFavoritesBar={() => {
              setFavoritesState((prev) => {
                const next = { ...prev, visible: !prev.visible };
                saveDrawingFavoritesState(next);
                return next;
              });
            }}
            onClearAll={() => {
              setSelectedDrawingId(null);
              if (onClearOverlays) onClearOverlays();
              else onChangeTile({ ...tile, drawings: [], paperOrders: [] });
            }}
            onClearIndicators={() => setTileIndicators([])}
          />
        )}

        <div
          ref={tileCanvasRef}
          aria-label={
            marketSeries
              ? isFootprint
                ? "BTC footprint · " + tile.venue
                : "BTC/USD · " +
                  marketSeries.source +
                  (marketSeries.stale ? " · stale" : "")
              : undefined
          }
          className={`trade-tile-canvas ${isHoveringChart ? "is-hovering" : ""}`}
          onPointerEnter={() => setIsHoveringChart(true)}
          onPointerLeave={() => {
            hoveringBarTimeRef.current = null;
            setIsHoveringChart(false);
            if (latest) {
              const chgPct =
                latest.open > 0
                  ? ((latest.close - latest.open) / latest.open) * 100
                  : 0;
              setTextSafe(openTextRef.current, formatTileAxisVal(latest.open));
              setTextSafe(highTextRef.current, formatTileAxisVal(latest.high));
              setTextSafe(lowTextRef.current, formatTileAxisVal(latest.low));
              setTextSafe(
                priceTextRef.current,
                formatTileAxisVal(latest.close),
              );
              if (pctTextRef.current) {
                setTextSafe(
                  pctTextRef.current,
                  `${chgPct >= 0 ? "+" : ""}${chgPct.toFixed(2)}%`,
                );
                pctTextRef.current.className = `mono ${chgPct >= 0 ? "wt-pos" : "wt-neg"}`;
              }
              setTextSafe(
                volTextRef.current,
                `${t("Vol")} ${formatCompactVolume(latest.volume)}`,
              );
            }
          }}
        >
          {!isFootprint &&
            !showTechnicals &&
            selectedDrawing &&
            !isMini &&
            (() => {
              const curStyle =
                (void drawingStyleRev, getDrawingStyle(selectedDrawing.id));
              const commitPriceDraft = (
                field: "p1" | "p2" | "p3",
                raw: string,
              ) => {
                const parsed = Number(raw);
                if (!Number.isFinite(parsed) || parsed <= 0) return;
                if (field === "p1") {
                  onUpdateDrawingFull?.({
                    ...selectedDrawing,
                    p1: { ...selectedDrawing.p1, price: parsed },
                    updatedAt: Date.now(),
                  });
                } else if (field === "p2" && selectedDrawing.p2) {
                  onUpdateDrawingFull?.({
                    ...selectedDrawing,
                    p2: { ...selectedDrawing.p2, price: parsed },
                    updatedAt: Date.now(),
                  });
                } else if (field === "p3" && selectedDrawing.p3) {
                  onUpdateDrawingFull?.({
                    ...selectedDrawing,
                    p3: { ...selectedDrawing.p3, price: parsed },
                    updatedAt: Date.now(),
                  });
                }
              };
              const applyStylePatch = (
                patch: Parameters<typeof setDrawingStyle>[1],
              ) => {
                setDrawingStyle(selectedDrawing.id, patch);
                setDrawingStyleRev((n) => n + 1);
                onUpdateDrawingFull?.({
                  ...selectedDrawing,
                  updatedAt: Date.now(),
                });
              };
              return (
                <div
                  className="trd-draw-popover"
                  data-testid={`chart-selected-drawing-bar-${tile.id}`}
                >
                  <span className="trd-draw-kind-chip mono">
                    {formatDrawingKindBadge(selectedDrawing.kind)}
                  </span>
                  {selectedDrawing.kind === "stamp" && (
                    <div className="trd-draw-stamp-inline">
                      <select
                        className="trd-draw-stamp-select"
                        aria-label={t("Trading Stamp")}
                        value={
                          typeof selectedDrawing.meta?.stamp === "string"
                            ? selectedDrawing.meta.stamp
                            : "star"
                        }
                        onChange={(e) => {
                          const nextStamp = e.target.value as TradingStampId;
                          setActiveStamp(nextStamp);
                          onUpdateDrawingFull?.({
                            ...selectedDrawing,
                            meta: {
                              ...(selectedDrawing.meta ?? {}),
                              stamp: nextStamp,
                            },
                            updatedAt: Date.now(),
                          });
                        }}
                      >
                        {TRADING_STAMPS.map((st) => (
                          <option key={st.id} value={st.id}>
                            {t(st.label)}
                          </option>
                        ))}
                      </select>
                    </div>
                  )}
                  <div className="trd-draw-pop-anchor">
                    <button
                      type="button"
                      className={`trd-draw-color-trigger ${drawSubMenu === "color" ? "is-open" : ""}`}
                      aria-label={t("Color")}
                      title={t("Color")}
                      aria-expanded={drawSubMenu === "color"}
                      onClick={() =>
                        setDrawSubMenu((cur) =>
                          cur === "color" ? null : "color",
                        )
                      }
                    >
                      <span
                        className={`trd-draw-dot trd-swatch-${curStyle.color || "cyan"}`}
                      />
                    </button>
                    {drawSubMenu === "color" && (
                      <div
                        className="trade-tile-popover trd-draw-color-menu"
                        role="group"
                        aria-label={t("Color")}
                      >
                        {DRAWING_SWATCH_TOKENS.map((sw) => (
                          <button
                            key={sw.id}
                            type="button"
                            className={`trd-draw-swatch trd-swatch-${sw.id} ${curStyle.color === sw.id ? "is-selected" : ""}`}
                            title={sw.label}
                            aria-label={sw.label}
                            aria-pressed={curStyle.color === sw.id}
                            onClick={() => {
                              applyStylePatch({ color: sw.id });
                              setDrawSubMenu(null);
                            }}
                          />
                        ))}
                      </div>
                    )}
                  </div>
                  <div className="trd-draw-seg" role="group">
                    {([1, 2, 3] as const).map((lw) => (
                      <button
                        key={lw}
                        type="button"
                        className={`trd-draw-seg-btn ${
                          (curStyle.lineWidth ?? 1) === lw ? "is-selected" : ""
                        }`}
                        onClick={() => applyStylePatch({ lineWidth: lw })}
                      >
                        {`${lw}px`}
                      </button>
                    ))}
                  </div>
                  <button
                    type="button"
                    className={`trd-draw-seg-btn ${curStyle.lineStyle === "dashed" ? "is-selected" : ""}`}
                    onClick={() =>
                      applyStylePatch({
                        lineStyle:
                          curStyle.lineStyle === "dashed" ? "solid" : "dashed",
                      })
                    }
                  >
                    {curStyle.lineStyle === "dashed" ? t("Dashed") : t("Solid")}
                  </button>
                  <div className="trd-draw-pop-anchor">
                    <button
                      type="button"
                      className={`trd-draw-icon-btn ${drawSubMenu === "edit" ? "is-selected" : ""}`}
                      aria-label={t("Edit")}
                      title={t("Edit")}
                      aria-expanded={drawSubMenu === "edit"}
                      onClick={() =>
                        setDrawSubMenu((cur) =>
                          cur === "edit" ? null : "edit",
                        )
                      }
                    >
                      <Pencil size={12} aria-hidden="true" />
                    </button>
                    {drawSubMenu === "edit" && (
                      <div className="trade-tile-popover trd-draw-edit-menu">
                        <label className="trd-draw-edit-row">
                          <span className="subtle">P1</span>
                          <input
                            type="number"
                            step="any"
                            className="trd-selected-draw-price mono"
                            data-testid={`chart-drawing-p1-${tile.id}`}
                            value={drawingP1Draft}
                            onChange={(e) => setDrawingP1Draft(e.target.value)}
                            onBlur={() =>
                              commitPriceDraft("p1", drawingP1Draft)
                            }
                            onKeyDown={(e) => {
                              if (e.key === "Enter") {
                                commitPriceDraft("p1", drawingP1Draft);
                              }
                            }}
                          />
                        </label>
                        {selectedDrawing.p2 && (
                          <label className="trd-draw-edit-row">
                            <span className="subtle">P2</span>
                            <input
                              type="number"
                              step="any"
                              className="trd-selected-draw-price mono"
                              data-testid={`chart-drawing-p2-${tile.id}`}
                              value={drawingP2Draft}
                              onChange={(e) =>
                                setDrawingP2Draft(e.target.value)
                              }
                              onBlur={() =>
                                commitPriceDraft("p2", drawingP2Draft)
                              }
                              onKeyDown={(e) => {
                                if (e.key === "Enter") {
                                  commitPriceDraft("p2", drawingP2Draft);
                                }
                              }}
                            />
                          </label>
                        )}
                        {selectedDrawing.p3 && (
                          <label className="trd-draw-edit-row">
                            <span className="subtle">P3</span>
                            <input
                              type="number"
                              step="any"
                              className="trd-selected-draw-price mono"
                              data-testid={`chart-drawing-p3-${tile.id}`}
                              value={drawingP3Draft}
                              onChange={(e) =>
                                setDrawingP3Draft(e.target.value)
                              }
                              onBlur={() =>
                                commitPriceDraft("p3", drawingP3Draft)
                              }
                              onKeyDown={(e) => {
                                if (e.key === "Enter") {
                                  commitPriceDraft("p3", drawingP3Draft);
                                }
                              }}
                            />
                          </label>
                        )}
                        <label className="trd-draw-edit-row">
                          <span className="subtle">{t("Note")}</span>
                          <input
                            type="text"
                            className="trd-selected-draw-input"
                            aria-label={t("Label")}
                            maxLength={80}
                            value={drawingLabelDraft}
                            placeholder={t("Note")}
                            onChange={(e) =>
                              setDrawingLabelDraft(e.target.value)
                            }
                            onBlur={() => {
                              const trimmed = drawingLabelDraft.trim();
                              if (trimmed !== (selectedDrawing.label ?? "")) {
                                onUpdateDrawingFull?.({
                                  ...selectedDrawing,
                                  label: trimmed || undefined,
                                  updatedAt: Date.now(),
                                });
                              }
                            }}
                            onKeyDown={(e) => {
                              if (e.key === "Enter") {
                                (e.currentTarget as HTMLInputElement).blur();
                              }
                            }}
                          />
                        </label>
                      </div>
                    )}
                  </div>
                  <button
                    type="button"
                    className="trd-draw-icon-btn is-danger"
                    data-testid={`chart-drawing-delete-${tile.id}`}
                    aria-label={t("Delete drawing")}
                    title={t("Delete drawing")}
                    disabled={effectiveDrawingsLocked}
                    onClick={() =>
                      handleDeleteSingleDrawing(selectedDrawing.id)
                    }
                  >
                    <Trash2 size={12} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="trd-draw-icon-btn"
                    aria-label={t("Close")}
                    onClick={() => setSelectedDrawingId(null)}
                  >
                    <X size={12} aria-hidden="true" />
                  </button>
                </div>
              );
            })()}

          {!isFootprint &&
            !showTechnicals &&
            showPositions &&
            (tileLivePos || tilePaperPos) &&
            (() => {
              void inlinePosTick;
              const isLive = Boolean(tileLivePos);
              const entryPx = tileLivePos
                ? tileLivePos.entryPrice
                : tilePaperPos!.entryPrice;
              const sideLong = tileLivePos
                ? tileLivePos.side.toLowerCase() === "long" ||
                  tileLivePos.side.toLowerCase() === "buy"
                : tilePaperPos!.side === "buy";
              const qtyVal = tileLivePos
                ? tileLivePos.quantity
                : tilePaperPos!.quantity;
              const levVal = tilePaperPos ? tilePaperPos.leverage : 0;
              const tileVenueBase = tile.venue
                .trim()
                .toLowerCase()
                .replace(/_testnet$/, "");
              const liveStorePx = livePriceStore.getPrice(
                tile.venue,
                tile.symbol,
                {
                  coinId: safeCoinId,
                  network:
                    tileVenueBase === "hyperliquid" ||
                    tileVenueBase === "lighter"
                      ? hlNetwork
                      : undefined,
                },
              );
              const livePx =
                liveStorePx > 0
                  ? liveStorePx
                  : latest
                    ? toUnitPrice(latest.close)
                    : 0;
              const pnlVal =
                livePx > 0
                  ? (sideLong ? livePx - entryPx : entryPx - livePx) * qtyVal
                  : tileLivePos
                    ? tileLivePos.unrealizedPnl
                    : tilePaperPos!.unrealizedPnlUsd;
              const rawY = chartHandleRef.current?.priceToY(entryPx) ?? null;
              const hostH = tileCanvasRef.current?.clientHeight || 260;
              const pillTop =
                rawY !== null
                  ? Math.max(30, Math.min(hostH - 34, Math.round(rawY - 12)))
                  : 34;
              const posKey = tileLivePos
                ? tileLivePos.symbol
                : tilePaperPos!.id;
              const existingTpSl = isLive
                ? findVenuePositionTpSl(
                    venueOrders,
                    tileLivePos!.venue || tile.venue,
                    tileLivePos!.symbol,
                  )
                : {
                    tpPrice: tilePaperPos?.targetPrice,
                    slPrice: tilePaperPos?.stopPrice,
                  };
              const isEditingPos = tpslEditOpen || reverseConfirmKey === posKey;
              const qtyDisplay = formatCompactOwnQty(qtyVal) || String(qtyVal);
              return (
                <div
                  className={`trd-chart-pos-pill ${sideLong ? "is-long" : "is-short"}${isEditingPos ? " is-editing" : ""}`}
                  data-testid={`chart-inline-pos-${tile.id}`}
                  style={{ top: `${pillTop}px` }}
                  title={`${sideLong ? "LONG" : "SHORT"} ${qtyDisplay}${levVal > 1 ? ` · ${levVal}x` : ""} @ ${formatMarketPrice(entryPx)}`}
                >
                  <span className="trd-chart-pos-pnl-cell mono">
                    <span className="trd-chart-pos-pnl-tag">PNL</span>
                    <strong
                      ref={posPnlRef}
                      className={`mono ${pnlVal >= 0 ? "wt-pos" : "wt-neg"}`}
                    >
                      {(() => {
                        const mode = chartAppearance.trading.pnlDisplayMode;
                        if (mode === "pct" && entryPx > 0 && qtyVal > 0) {
                          const notional = entryPx * qtyVal;
                          const pct =
                            notional > 0 ? (pnlVal / notional) * 100 : 0;
                          return `${pct >= 0 ? "+" : ""}${pct.toFixed(2)}%`;
                        }
                        if (mode === "r") {
                          const stopPx = existingTpSl.slPrice ?? 0;
                          const riskUsd =
                            stopPx > 0 && qtyVal > 0
                              ? Math.abs(entryPx - stopPx) * qtyVal
                              : 0;
                          if (riskUsd > 0) {
                            const rMult = pnlVal / riskUsd;
                            return `${rMult >= 0 ? "+" : ""}${rMult.toFixed(2)}R`;
                          }
                        }
                        return `${pnlVal >= 0 ? "+" : "-"}$${Math.abs(pnlVal).toFixed(2)}`;
                      })()}
                    </strong>
                  </span>
                  <span className="trd-chart-pos-qty mono">{qtyDisplay}</span>
                  <span className="trd-chart-pos-actions">
                    {onEditPositionTPSL && (
                      <button
                        type="button"
                        className={`trd-chart-pos-btn ${tpslEditOpen ? "is-active" : ""}`}
                        onClick={() => {
                          setTpDraft(
                            existingTpSl.tpPrice
                              ? String(existingTpSl.tpPrice)
                              : "",
                          );
                          setSlDraft(
                            existingTpSl.slPrice
                              ? String(existingTpSl.slPrice)
                              : "",
                          );
                          setTpslEditOpen((v) => !v);
                        }}
                      >
                        TP/SL
                      </button>
                    )}
                    {onEditPositionTPSL && entryPx > 0 && (
                      <button
                        type="button"
                        className="trd-chart-pos-btn"
                        data-testid={`chart-pos-be-${tile.id}`}
                        title={t("Move SL to breakeven")}
                        disabled={
                          !canSnapToBreakeven(entryPx, existingTpSl.slPrice, {
                            side: sideLong ? "long" : "short",
                            markPrice: livePx,
                          })
                        }
                        onClick={() => {
                          setTpslEditOpen(false);
                          setReverseConfirmKey(null);
                          void onEditPositionTPSL({
                            source: isLive ? "venue" : "paper",
                            positionId: isLive ? undefined : tilePaperPos?.id,
                            venue: isLive
                              ? tileLivePos!.venue || tile.venue
                              : tilePaperPos!.venue,
                            symbol: isLive
                              ? tileLivePos!.symbol
                              : tilePaperPos!.symbol,
                            side: sideLong ? "buy" : "sell",
                            quantity: qtyVal,
                            ...(existingTpSl.tpPrice && existingTpSl.tpPrice > 0
                              ? { tpPrice: existingTpSl.tpPrice }
                              : {}),
                            slPrice: entryPx,
                            ...(levVal > 0 ? { leverage: levVal } : {}),
                          });
                        }}
                      >
                        BE
                      </button>
                    )}
                    {chartAppearance.trading.showReverseButton &&
                      (isLive
                        ? onReverseVenuePosition
                        : onReversePaperPosition) && (
                        <button
                          type="button"
                          className={`trd-chart-pos-btn ${reverseConfirmKey === posKey ? "is-active" : ""}`}
                          title={t("Reverse")}
                          onClick={() => {
                            if (reverseConfirmKey === posKey) {
                              setReverseConfirmKey(null);
                              if (tileLivePos) {
                                void onReverseVenuePosition?.(tileLivePos);
                              } else if (tilePaperPos) {
                                onReversePaperPosition?.(tilePaperPos.id);
                              }
                            } else {
                              setReverseConfirmKey(posKey);
                            }
                          }}
                        >
                          {reverseConfirmKey === posKey ? t("Confirm") : "Rev"}
                        </button>
                      )}
                    {(isLive ? onCloseVenuePosition : onClosePaperPosition) && (
                      <button
                        type="button"
                        className="trd-chart-pos-btn is-close"
                        aria-label={t("Close")}
                        title={t("Close")}
                        onClick={() => {
                          setReverseConfirmKey(null);
                          setTpslEditOpen(false);
                          if (tileLivePos) {
                            void onCloseVenuePosition?.(tileLivePos);
                          } else if (tilePaperPos) {
                            onClosePaperPosition?.(tilePaperPos.id);
                          }
                        }}
                      >
                        ×
                      </button>
                    )}
                  </span>
                  {tpslEditOpen && onEditPositionTPSL && (
                    <div className="trade-tile-popover trd-chart-tpsl-pop">
                      <label className="trd-draw-edit-row">
                        <span className="subtle">TP</span>
                        <input
                          type="number"
                          step="any"
                          className="trd-selected-draw-price mono"
                          value={tpDraft}
                          onChange={(e) => setTpDraft(e.target.value)}
                        />
                      </label>
                      <label className="trd-draw-edit-row">
                        <span className="subtle">SL</span>
                        <input
                          type="number"
                          step="any"
                          className="trd-selected-draw-price mono"
                          value={slDraft}
                          onChange={(e) => setSlDraft(e.target.value)}
                        />
                      </label>
                      <div className="trd-chart-tpsl-actions">
                        <button
                          type="button"
                          className="trade-mini-btn is-selected"
                          onClick={() => {
                            const tp = Number(tpDraft);
                            const sl = Number(slDraft);
                            void onEditPositionTPSL({
                              source: isLive ? "venue" : "paper",
                              positionId: isLive ? undefined : tilePaperPos?.id,
                              venue: isLive
                                ? tileLivePos!.venue || tile.venue
                                : tilePaperPos!.venue,
                              symbol: isLive
                                ? tileLivePos!.symbol
                                : tilePaperPos!.symbol,
                              side: sideLong ? "buy" : "sell",
                              quantity: qtyVal,
                              ...(Number.isFinite(tp) && tp > 0
                                ? { tpPrice: tp }
                                : {}),
                              ...(Number.isFinite(sl) && sl > 0
                                ? { slPrice: sl }
                                : {}),
                              ...(levVal > 0 ? { leverage: levVal } : {}),
                            });
                            setTpslEditOpen(false);
                          }}
                        >
                          {t("Apply")}
                        </button>
                        <button
                          type="button"
                          className="trade-mini-btn"
                          onClick={() => setTpslEditOpen(false)}
                        >
                          {t("Cancel")}
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              );
            })()}

          {!isFootprint &&
            !showTechnicals &&
            !isMini &&
            (showOrders || showTpSl) &&
            (() => {
              void inlinePosTick;
              const isSpotChart =
                isSolanaVenue ||
                tile.symbol.includes("/") ||
                tile.symbol.startsWith("@");
              const refPx = latest ? latest.close : 0;
              const pills = buildChartOrderPillItems({
                venue: tile.venue,
                symbol: tile.symbol,
                coinId: safeCoinId,
                isSpot: isSpotChart,
                showOrders,
                showTpSl,
                refPrice: refPx,
                paperPositions,
                venueOrders,
                tradePlans,
                solanaTriggers,
                priceMode,
                supply: seriesMeta?.supply ?? 0,
                maxPills: 10,
              });
              if (pills.length === 0) return null;
              const hostH = tileCanvasRef.current?.clientHeight || 260;
              const posEntryY =
                showPositions && (tileLivePos || tilePaperPos)
                  ? (chartHandleRef.current?.priceToY(
                      tileLivePos
                        ? tileLivePos.entryPrice
                        : tilePaperPos!.entryPrice,
                    ) ?? null)
                  : null;
              const anchorY =
                posEntryY !== null
                  ? Math.max(
                      30,
                      Math.min(hostH - 34, Math.round(posEntryY - 12)),
                    )
                  : null;
              const visibleEntries = pills
                .map((item) => {
                  const effPrice =
                    dragPillPreview?.pillKey === item.key
                      ? dragPillPreview.price
                      : pendingModify?.pillKey === item.key
                        ? pendingModify.newPrice
                        : item.price;
                  const rawY =
                    chartHandleRef.current?.priceToY(effPrice) ?? null;
                  if (rawY === null || rawY < 16 || rawY > hostH - 22) {
                    return null;
                  }
                  const isDragging = dragPillPreview?.pillKey === item.key;
                  return {
                    item,
                    rawY,
                    effPrice,
                    isDragging,
                  };
                })
                .filter(
                  (
                    entry,
                  ): entry is {
                    item: (typeof pills)[number];
                    rawY: number;
                    effPrice: number;
                    isDragging: boolean;
                  } => entry !== null,
                );
              if (visibleEntries.length === 0) return null;
              const topByKey = layoutChartOrderPillTops({
                entries: visibleEntries.map((e) => ({
                  key: e.item.key,
                  rawY: e.rawY,
                  isDragging: e.isDragging,
                })),
                anchorY,
                minTop: 28,
                maxTop: hostH - 32,
                gap: 22,
              });
              const placed = visibleEntries.map((e) => ({
                item: e.item,
                top:
                  topByKey.get(e.item.key) ??
                  Math.max(28, Math.min(hostH - 32, Math.round(e.rawY - 10))),
                effPrice: e.effPrice,
                isDragging: e.isDragging,
              }));
              return placed.map(({ item, top, effPrice, isDragging }) => {
                const canCancel =
                  item.cancellable &&
                  Boolean(item.cancelId) &&
                  (item.kind === "venue_order"
                    ? Boolean(onCancelVenueOrder)
                    : item.kind === "trade_plan"
                      ? Boolean(onCancelTradePlan)
                      : item.kind === "solana_trigger"
                        ? Boolean(onCancelSolanaTrigger)
                        : false);
                return (
                  <div
                    key={item.key}
                    className={`trd-chart-order-pill is-${item.tone}${item.draggable ? " is-draggable" : ""}${isDragging ? " is-dragging" : ""}`}
                    data-testid={`chart-order-pill-${tile.id}`}
                    data-pill-key={item.key}
                    style={{ top: `${top}px` }}
                    title={`${item.label} ${item.qtyText} @ ${formatMarketPrice(effPrice)}${item.draggable ? ` · ${t("Drag vertically to move")}` : ""}`}
                    onPointerDown={(e) => {
                      if (!item.draggable || e.button !== 0) return;
                      if (
                        e.target instanceof Element &&
                        e.target.closest("button, .trd-chart-order-actions")
                      ) {
                        return;
                      }
                      const started =
                        chartHandleRef.current?.startLineDragByKey?.(
                          item.key,
                          e.clientY,
                          e.pointerId,
                        );
                      if (started) {
                        e.preventDefault();
                        e.stopPropagation();
                      }
                    }}
                  >
                    <span className="trd-chart-order-tag mono">
                      {item.label}
                    </span>
                    {item.qtyText && (
                      <span className="trd-chart-order-qty mono">
                        {item.qtyText}
                      </span>
                    )}
                    {canCancel && (
                      <span className="trd-chart-order-actions">
                        <button
                          type="button"
                          className="trd-chart-pos-btn is-close"
                          data-testid={`chart-order-cancel-${tile.id}`}
                          aria-label={`${t("Cancel order")} ${item.label}`}
                          title={t("Cancel order")}
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!item.cancelId) return;
                            if (item.kind === "venue_order") {
                              onCancelVenueOrder?.(item.cancelId, item.symbol);
                            } else if (item.kind === "trade_plan") {
                              onCancelTradePlan?.(item.cancelId);
                            } else if (item.kind === "solana_trigger") {
                              onCancelSolanaTrigger?.(item.cancelId);
                            }
                          }}
                        >
                          ×
                        </button>
                      </span>
                    )}
                  </div>
                );
              });
            })()}

          {drawHintText && !isFootprint && !showTechnicals && (
            <div
              className="trd-draw-hint mono"
              data-testid={`chart-draw-hint-${tile.id}`}
            >
              {drawHintText}
            </div>
          )}

          <div
            className={`trade-ohlc-strip ${chartOverlayCollapsed ? "is-collapsed" : ""}`}
          >
            {latest && !isMini && (
              <button
                type="button"
                className="trd-chart-overlay-toggle"
                data-testid={`chart-overlay-toggle-${tile.id}`}
                aria-expanded={!chartOverlayCollapsed}
                aria-label={
                  chartOverlayCollapsed
                    ? t("Expand chart data")
                    : t("Collapse chart data")
                }
                title={
                  chartOverlayCollapsed
                    ? t("Expand chart data")
                    : t("Collapse chart data")
                }
                onClick={(e) => {
                  e.stopPropagation();
                  setChartOverlayCollapsed((v) => !v);
                }}
              >
                {chartOverlayCollapsed ? (
                  <ChevronRight size={11} aria-hidden="true" />
                ) : (
                  <ChevronDown size={11} aria-hidden="true" />
                )}
              </button>
            )}
            {latest ? (
              !chartOverlayCollapsed ? (
                <>
                  {chartAppearance.statusLine.ohlcMode !== "hidden" && (
                    <span
                      className={`trd-ohlc-vals ${
                        chartAppearance.statusLine.ohlcMode === "always" ||
                        isHoveringChart
                          ? "is-visible"
                          : ""
                      }`}
                    >
                      <span className="trade-ohlc-kv">
                        <span className="subtle">O</span>{" "}
                        <span ref={openTextRef} className="mono" />
                      </span>
                      <span className="trade-ohlc-kv">
                        <span className="subtle">H</span>{" "}
                        <span ref={highTextRef} className="mono" />
                      </span>
                      <span className="trade-ohlc-kv">
                        <span className="subtle">L</span>{" "}
                        <span ref={lowTextRef} className="mono" />
                      </span>
                      <span className="trade-ohlc-kv">
                        <span className="subtle">C</span>{" "}
                        <strong ref={priceTextRef} className="mono" />
                      </span>
                      <span
                        ref={pctTextRef}
                        className={`mono ${latestMovePct >= 0 ? "wt-pos" : "wt-neg"}`}
                        style={
                          chartAppearance.statusLine.showBarChange
                            ? undefined
                            : { display: "none" }
                        }
                      />
                      <span
                        ref={volTextRef}
                        className="mono"
                        style={
                          chartAppearance.statusLine.showVolume
                            ? undefined
                            : { display: "none" }
                        }
                      />
                    </span>
                  )}
                  {!miningModes && (
                    <span
                      className="trade-source-pill"
                      data-testid={`chart-coverage-${tile.id}`}
                    >
                      <ReplayFreshness
                        decisionTime={decisionTime}
                        barTime={latest?.time}
                        duration={barSeconds}
                      />
                      {error && <span role="status"> · {error}</span>}
                      {showHeatmap &&
                        (!visibleHeatmap?.slices.length
                          ? " · Missing depth"
                          : visibleHeatmap.source === "recorder-sqlite"
                            ? " · Sampled depth"
                            : " · Snapshot")}
                      {(showOnCandleFootprint || isFootprint) &&
                        visibleFootprint.some(
                          (b) => b.sourceKind === "ohlcv_estimated",
                        ) &&
                        " · Estimated volume"}
                      {(showOnCandleFootprint || isFootprint) &&
                        !visibleFootprint.length &&
                        " · Missing trades"}
                      {(showOnCandleFootprint || isFootprint) &&
                        visibleFootprint.some(
                          (b) => b.sourceKind === "partial_ticks",
                        ) &&
                        " · Partial trades"}
                      {recorder?.gaps?.some(
                        (g) =>
                          (!g.venue || g.venue === tile.venue) &&
                          (!g.symbol || g.symbol === tile.symbol),
                      ) && " · Recording gaps"}
                    </span>
                  )}
                  {(sourceLabel === "loading" || sourceLabel === "offline") && (
                    <span className="trade-source-pill">{sourceLabel}</span>
                  )}
                  {chartAppearance.statusLine.showMarketStatus &&
                    isReadOnlyVenue && (
                      <span
                        className="trade-source-pill is-readonly"
                        data-testid={`chart-readonly-pill-${tile.id}`}
                      >
                        {t("Read-only")}
                      </span>
                    )}
                  {chartAppearance.statusLine.showMarketStatus &&
                    crossBasisBps !== null && (
                      <span
                        className="trade-source-pill mono"
                        data-testid={`chart-hl-basis-${tile.id}`}
                      >
                        {`HL Δ ${crossBasisBps >= 0 ? "+" : ""}${crossBasisBps.toFixed(1)} bps`}
                      </span>
                    )}
                  {measureReadout && (
                    <span
                      className="trade-source-pill mono is-selected"
                      data-testid={`chart-measure-pill-${tile.id}`}
                    >
                      {`${measureReadout.priceDelta >= 0 ? "+" : ""}${measureReadout.pctDelta.toFixed(2)}% · ${measureReadout.barCount}b · ${formatMeasureDuration(measureReadout.durationSec)}`}
                    </span>
                  )}
                  {tile.compareOverlay && (
                    <button
                      type="button"
                      className="trade-source-pill is-clickable is-selected mono"
                      data-testid={`chart-compare-pill-${tile.id}`}
                      title={t("Clear")}
                      onClick={() => selectCompareOverlay(null)}
                    >
                      {`${t("Compare")} ${tile.compareOverlay.label}${
                        alignedCompare
                          ? alignedCompare.spreadPct !== null
                            ? ` · Δ ${alignedCompare.spreadPct >= 0 ? "+" : ""}${alignedCompare.spreadPct.toFixed(2)}%`
                            : ` · ${formatMarketPrice(alignedCompare.lastRefValue)}`
                          : ""
                      }${
                        alignedCompare?.correlation !== null &&
                        alignedCompare?.correlation !== undefined
                          ? ` · r ${alignedCompare.correlation.toFixed(2)}`
                          : ""
                      }`}
                    </button>
                  )}
                  {seriesMeta?.rateLimited && (
                    <span className="trade-source-pill is-warn">
                      {t("Rate limited")}
                    </span>
                  )}
                  {!seriesMeta?.rateLimited && seriesMeta?.warning && (
                    <span className="trade-source-pill is-warn">
                      {seriesMeta.warning}
                    </span>
                  )}
                  {isFootprint && (
                    <div className="trd-fp-inline-tools">
                      <span className="trade-source-pill">
                        {t("Footprint")}
                      </span>
                      <div
                        className="trd-fp-seg"
                        role="group"
                        aria-label={t("Tick aggregation")}
                      >
                        {([1, 2, 5, 10] as const).map((m) => (
                          <button
                            key={m}
                            type="button"
                            className={fpTickMult === m ? "is-selected" : ""}
                            onClick={() => setFpTickMult(m)}
                          >
                            {m}x
                          </button>
                        ))}
                      </div>
                      <div
                        className="trd-fp-seg"
                        role="group"
                        aria-label={t("Footprint mode")}
                      >
                        {(
                          [
                            { id: "bid_ask", label: "Bid×Ask" },
                            { id: "delta", label: "Delta" },
                            { id: "imbalance", label: "Imb" },
                          ] as const
                        ).map((mode) => (
                          <button
                            key={mode.id}
                            type="button"
                            className={
                              fpDisplayMode === mode.id ? "is-selected" : ""
                            }
                            onClick={() => setFpDisplayMode(mode.id)}
                          >
                            {t(mode.label)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
                  {volumeProfileMode !== "off" && (
                    <span className="trade-source-pill mono">
                      {volumeProfileMode === "session"
                        ? t("Session VP")
                        : t("VP")}
                    </span>
                  )}
                  {showOiFundingPane && (
                    <span className="trade-source-pill mono">
                      {t("OI & Funding")}
                    </span>
                  )}
                  {showTPO && tpoProfile && tpoProfile.poc > 0 && (
                    <span className="trade-source-pill mono">
                      POC {formatMarketPrice(tpoProfile.poc)}
                    </span>
                  )}
                  {showLiquidations && liquidations.length > 0 && (
                    <span className="trade-source-pill mono">
                      {t("Liquidations")} {liquidations.length}
                    </span>
                  )}
                  {overlayCount > 0 && (
                    <button
                      type="button"
                      className={`trade-source-pill is-clickable ${openMenu === "overlays" ? "is-selected" : ""}`}
                      data-testid={`chart-overlays-btn-${tile.id}`}
                      aria-expanded={openMenu === "overlays"}
                      onClick={(e) => {
                        e.stopPropagation();
                        setOpenMenu((m) =>
                          m === "overlays" ? null : "overlays",
                        );
                      }}
                    >
                      {overlayCount === 1
                        ? t("1 overlay")
                        : `${overlayCount} ${t("overlays")}`}
                    </button>
                  )}
                  {matchedPins.length > 0 && (
                    <button
                      type="button"
                      className={`trade-source-pill is-clickable ${selectedPin ? "is-selected" : ""}`}
                      data-testid={`chart-pins-${tile.id}`}
                      onClick={(e) => {
                        e.stopPropagation();
                        setSelectedPin((prev) =>
                          prev
                            ? null
                            : (matchedPins[matchedPins.length - 1] ?? null),
                        );
                      }}
                    >
                      {matchedPins.length} {t("pins")}
                    </button>
                  )}
                </>
              ) : null
            ) : (
              <span>
                {error
                  ? error
                  : loading
                    ? t("Loading")
                    : core.mode !== "ready"
                      ? t("Offline")
                      : t("Unavailable")}
              </span>
            )}
          </div>
          {!chartOverlayCollapsed && !isFootprint && journalOverlayMatch && (
            <div
              className="trd-ind-legend"
              data-testid={`chart-journal-replay-badge-${tile.id}`}
            >
              <div className="trd-ind-row">
                <span className="trd-ind-name">
                  {`${t("Replay")}: ${journalOverlayMatch.symbol} · ${journalOverlayMatch.side}`}
                </span>
                {onClearJournalReplayOverlay && (
                  <button
                    type="button"
                    className="trd-ind-btn"
                    aria-label={t("Clear")}
                    onClick={onClearJournalReplayOverlay}
                  >
                    <X size={12} aria-hidden="true" />
                  </button>
                )}
              </div>
            </div>
          )}
          {!chartOverlayCollapsed &&
            !isFootprint &&
            backtestOverlay &&
            backtestOverlay.venue === tile.venue &&
            backtestOverlay.symbol === tile.symbol &&
            backtestOverlay.trades.length > 0 && (
              <div
                className="trd-ind-legend"
                data-testid={`chart-backtest-badge-${tile.id}`}
              >
                <div className="trd-ind-row">
                  <span className="trd-ind-name">
                    {`${t("Backtest")}: ${backtestOverlay.trades.length} ${t("Trades")}`}
                  </span>
                  {onClearBacktestOverlay && (
                    <button
                      type="button"
                      className="trd-ind-btn"
                      aria-label={t("Clear")}
                      onClick={onClearBacktestOverlay}
                    >
                      <X size={12} aria-hidden="true" />
                    </button>
                  )}
                </div>
              </div>
            )}
          {!chartOverlayCollapsed &&
            !isFootprint &&
            !showTechnicals &&
            activeIndicators.length > 0 && (
              <div
                className={`trd-ind-legend ${indicatorsHidden ? "is-all-hidden" : ""} ${indLegendCollapsed ? "is-collapsed" : ""}`}
                data-testid={`chart-indicator-legend-${tile.id}`}
              >
                <button
                  type="button"
                  className="trd-ind-collapse-btn mono"
                  data-testid={`chart-ind-legend-toggle-${tile.id}`}
                  aria-expanded={!indLegendCollapsed}
                  aria-label={
                    indLegendCollapsed
                      ? t("Expand indicators")
                      : t("Collapse indicators")
                  }
                  title={
                    indLegendCollapsed
                      ? t("Expand indicators")
                      : t("Collapse indicators")
                  }
                  onClick={(e) => {
                    e.stopPropagation();
                    setIndLegendCollapsed((v) => !v);
                  }}
                >
                  {indLegendCollapsed ? (
                    <ChevronRight size={11} aria-hidden="true" />
                  ) : (
                    <ChevronDown size={11} aria-hidden="true" />
                  )}
                  <span>{activeIndicators.length}</span>
                </button>
                {!indLegendCollapsed &&
                  activeIndicators.map((ind) => {
                    const sc = labScripts.find((s) => s.id === ind.scriptId);
                    const ev = evalByScript[ind.scriptId];
                    const mcapScale =
                      isSolanaVenue &&
                      priceMode === "mcap" &&
                      (seriesMeta?.supply ?? 0) > 0
                        ? seriesMeta!.supply!
                        : 1;
                    const plotReadouts = (ev?.plots ?? [])
                      .slice(0, 4)
                      .map((pl) => {
                        const vals = pl.values;
                        if (!vals) return null;
                        for (let i = vals.length - 1; i >= 0; i--) {
                          const v = vals[i];
                          if (typeof v === "number" && Number.isFinite(v)) {
                            const isOsc = Boolean(
                              pl.pane && pl.pane !== "overlay",
                            );
                            const scaled =
                              !isOsc && mcapScale !== 1 ? v * mcapScale : v;
                            return {
                              name: pl.name,
                              value:
                                !isOsc && mcapScale !== 1
                                  ? formatCompactMarketCap(scaled)
                                  : formatMarketPrice(scaled),
                            };
                          }
                        }
                        return null;
                      })
                      .filter((x): x is { name: string; value: string } =>
                        Boolean(x),
                      );
                    return (
                      <div
                        key={ind.scriptId}
                        className={`trd-ind-row ${!ind.visible ? "is-hidden" : ""}`}
                      >
                        {chartAppearance.statusLine.showIndicatorTitles && (
                          <span className="trd-ind-name">
                            {sc?.name || ind.scriptId}
                          </span>
                        )}
                        {chartAppearance.statusLine.showIndicatorValues &&
                          plotReadouts.length > 0 && (
                            <span className="trd-ind-val mono">
                              {plotReadouts.length === 1
                                ? plotReadouts[0].value
                                : plotReadouts
                                    .map((pr) => `${pr.name} ${pr.value}`)
                                    .join(" · ")}
                            </span>
                          )}
                        <div className="trd-ind-actions">
                          <button
                            type="button"
                            className="trd-ind-btn"
                            data-testid={`ind-toggle-${ind.scriptId}`}
                            aria-label={
                              ind.visible
                                ? t("Hide indicator")
                                : t("Show indicator")
                            }
                            aria-pressed={!ind.visible}
                            onClick={(e) => {
                              e.stopPropagation();
                              setTileIndicators(
                                activeIndicators.map((item) =>
                                  item.scriptId === ind.scriptId
                                    ? { ...item, visible: !item.visible }
                                    : item,
                                ),
                              );
                            }}
                          >
                            {ind.visible ? (
                              <Eye size={12} aria-hidden="true" />
                            ) : (
                              <EyeOff size={12} aria-hidden="true" />
                            )}
                          </button>
                          <button
                            type="button"
                            className={`trd-ind-btn ${editingIndId === ind.scriptId ? "is-selected" : ""}`}
                            data-testid={`ind-edit-${ind.scriptId}`}
                            aria-label={t("Settings")}
                            onClick={(e) => {
                              e.stopPropagation();
                              setEditingIndId((prev) =>
                                prev === ind.scriptId ? null : ind.scriptId,
                              );
                            }}
                          >
                            <Settings size={12} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            className="trd-ind-btn"
                            data-testid={`ind-remove-${ind.scriptId}`}
                            aria-label={t("Remove indicator")}
                            onClick={(e) => {
                              e.stopPropagation();
                              setTileIndicators(
                                activeIndicators.filter(
                                  (item) => item.scriptId !== ind.scriptId,
                                ),
                              );
                            }}
                          >
                            <X size={12} aria-hidden="true" />
                          </button>
                        </div>
                      </div>
                    );
                  })}
                {editingIndId &&
                  (() => {
                    const indEntry = activeIndicators.find(
                      (i) => i.scriptId === editingIndId,
                    );
                    const sc = labScripts.find((s) => s.id === editingIndId);
                    if (!indEntry) return null;
                    const inputs = sc?.inputs ?? [];
                    return (
                      <div
                        className="trd-ind-settings-popover"
                        data-testid={`chart-ind-settings-${tile.id}`}
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div className="trd-ind-settings-head">
                          <strong>{sc?.name || editingIndId}</strong>
                          <button
                            type="button"
                            className="icon-button"
                            aria-label={t("Close")}
                            onClick={() => setEditingIndId(null)}
                          >
                            <X size={11} aria-hidden="true" />
                          </button>
                        </div>
                        {inputs.length > 0 ? (
                          <div className="trd-ind-settings-grid">
                            {inputs.map((spec) => {
                              const val =
                                indEntry.params?.[spec.name] ?? spec.default;
                              return (
                                <label
                                  key={spec.name}
                                  className="trd-ind-param-row"
                                >
                                  <span className="subtle mono">
                                    {spec.name}
                                  </span>
                                  <input
                                    type="number"
                                    min={spec.min}
                                    max={spec.max}
                                    step={spec.step}
                                    value={val}
                                    data-testid={`ind-param-${spec.name}`}
                                    onChange={(e) => {
                                      const num = Number(e.target.value);
                                      if (!Number.isFinite(num)) return;
                                      setTileIndicators(
                                        activeIndicators.map((item) =>
                                          item.scriptId === editingIndId
                                            ? {
                                                ...item,
                                                params: {
                                                  ...(item.params ?? {}),
                                                  [spec.name]: num,
                                                },
                                              }
                                            : item,
                                        ),
                                      );
                                    }}
                                  />
                                </label>
                              );
                            })}
                          </div>
                        ) : (
                          <span className="subtle">{t("No inputs")}</span>
                        )}
                        <div className="trd-ind-settings-foot">
                          <div className="trd-draw-swatches">
                            {DRAWING_SWATCH_TOKENS.map((sw) => (
                              <button
                                key={sw.id}
                                type="button"
                                className={`trd-draw-swatch trd-swatch-${sw.id} ${indEntry.color === sw.fallback ? "is-selected" : ""}`}
                                title={sw.label}
                                aria-label={sw.label}
                                onClick={() =>
                                  setTileIndicators(
                                    activeIndicators.map((item) =>
                                      item.scriptId === editingIndId
                                        ? { ...item, color: sw.fallback }
                                        : item,
                                    ),
                                  )
                                }
                              />
                            ))}
                          </div>
                          <div className="trd-ind-settings-actions">
                            <button
                              type="button"
                              className="trade-mini-btn"
                              onClick={() =>
                                setTileIndicators(
                                  activeIndicators.map((item) =>
                                    item.scriptId === editingIndId
                                      ? {
                                          ...item,
                                          params: undefined,
                                          color: undefined,
                                        }
                                      : item,
                                  ),
                                )
                              }
                            >
                              {t("Reset")}
                            </button>
                            {onOpenIndicators && (
                              <button
                                type="button"
                                className="trade-mini-btn"
                                onClick={() => {
                                  setEditingIndId(null);
                                  onOpenIndicators();
                                }}
                              >
                                {t("Edit code")}
                              </button>
                            )}
                          </div>
                        </div>
                      </div>
                    );
                  })()}
              </div>
            )}
          {!isFootprint && !showTechnicals && hoveredTradeBadge && (
            <div
              className="trd-fill-tooltip"
              data-testid={`chart-fill-tooltip-${tile.id}`}
              style={{
                left: `${Math.max(12, Math.min((tileCanvasRef.current?.clientWidth ?? 420) - 216, hoveredTradeBadge.x - 210 > 12 ? hoveredTradeBadge.x - 210 : hoveredTradeBadge.x + 14))}px`,
                top: `${Math.max(12, Math.min((tileCanvasRef.current?.clientHeight ?? 260) - 58, hoveredTradeBadge.y - 24))}px`,
              }}
            >
              <div className="trd-fill-tooltip-line mono">
                {`${hoveredTradeBadge.badge.actionLabel}: ${hoveredTradeBadge.badge.quantity} at ${formatMarketPrice(hoveredTradeBadge.badge.price)}`}
              </div>
              {hoveredTradeBadge.badge.pnlUsd !== undefined && (
                <div
                  className={`trd-fill-tooltip-pnl mono ${hoveredTradeBadge.badge.pnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
                >
                  {`PnL ${hoveredTradeBadge.badge.pnlUsd >= 0 ? "+" : "-"}$${Math.abs(hoveredTradeBadge.badge.pnlUsd).toFixed(2)}`}
                </div>
              )}
            </div>
          )}

          {!isFootprint &&
            !showTechnicals &&
            aiRange &&
            !copilotOpen &&
            (() => {
              void inlinePosTick;
              const hostW = tileCanvasRef.current?.clientWidth ?? 520;
              const rawLeftX =
                chartHandleRef.current?.timeToX?.(aiRange.startTime) ??
                hostW * 0.52;
              const menuW = 248;
              const preferredLeft =
                rawLeftX - menuW - 14 >= 12
                  ? rawLeftX - menuW - 14
                  : Math.min(hostW - menuW - 12, Math.max(12, rawLeftX + 14));
              const pctVal = aiTelemetryPacket?.pctChange ?? 0;
              const pctSign = pctVal >= 0 ? "+" : "";
              const barCnt = aiTelemetryPacket?.barCount ?? 0;
              return (
                <div
                  className="trd-ai-range-menu"
                  data-ai-range-ui="true"
                  data-testid={`chart-ai-range-menu-${tile.id}`}
                  style={{ left: `${Math.round(preferredLeft)}px` }}
                  onClick={(e) => e.stopPropagation()}
                >
                  <div className="trd-ai-range-menu-head">
                    <span className="mono subtle">
                      {`${barCnt} ${t("bars")} · ${pctSign}${pctVal.toFixed(2)}%`}
                    </span>
                    <button
                      type="button"
                      className="trd-ai-range-menu-close"
                      data-testid={`chart-ai-range-close-${tile.id}`}
                      aria-label={t("Close")}
                      onClick={() => {
                        setAiRange(null);
                        setAiRangeQuestion("");
                      }}
                    >
                      <X size={12} aria-hidden="true" />
                    </button>
                  </div>
                  <button
                    type="button"
                    className="trd-ai-range-action"
                    data-testid={`chart-ai-quick-explain-${tile.id}`}
                    onClick={() =>
                      submitAiRangePrompt(t("Explain this price move"))
                    }
                  >
                    <Sparkles size={13} aria-hidden="true" />
                    <span>{t("Explain this price move")}</span>
                  </button>
                  <button
                    type="button"
                    className="trd-ai-range-action"
                    data-testid={`chart-ai-quick-events-${tile.id}`}
                    onClick={() =>
                      submitAiRangePrompt(t("Find events behind this move"))
                    }
                  >
                    <Sparkles size={13} aria-hidden="true" />
                    <span>{t("Find events behind this move")}</span>
                  </button>
                  <button
                    type="button"
                    className="trd-ai-range-action"
                    data-testid={`chart-ai-quick-technicals-${tile.id}`}
                    onClick={() =>
                      submitAiRangePrompt(t("Analyze technicals in this area"))
                    }
                  >
                    <Sparkles size={13} aria-hidden="true" />
                    <span>{t("Analyze technicals in this area")}</span>
                  </button>
                  <form
                    className="trd-ai-range-input-row"
                    onSubmit={(e) => {
                      e.preventDefault();
                      submitAiRangePrompt(aiRangeQuestion);
                    }}
                  >
                    <input
                      type="text"
                      data-testid={`chart-ai-range-input-${tile.id}`}
                      placeholder={t("Ask about this range...")}
                      value={aiRangeQuestion}
                      onChange={(e) => setAiRangeQuestion(e.target.value)}
                    />
                    <button
                      type="submit"
                      className="trd-ai-range-send"
                      data-testid={`chart-ai-range-send-${tile.id}`}
                      aria-label={t("Send")}
                      disabled={!aiRangeQuestion.trim()}
                    >
                      <ArrowUp size={13} aria-hidden="true" />
                    </button>
                  </form>
                </div>
              );
            })()}

          {!isFootprint && copilotOpen && (
            <Suspense fallback={null}>
              <ChartCopilotPanel
                tileId={tile.id}
                venue={tile.venue}
                symbol={tile.symbol}
                interval={tile.interval}
                candles={displayCandles}
                aiRange={aiRange}
                activeContext={aiTelemetryPacket}
                pendingQuery={floatingCopilotQuery}
                floating={true}
                onClearRange={() => setAiRange(null)}
                onToggleRangeSelect={toggleAiRangeMode}
                onDockToTrade={
                  onDockCopilotToTrade
                    ? () => {
                        setCopilotOpen(false);
                        if (aiTelemetryPacket) {
                          onDockCopilotToTrade(aiTelemetryPacket);
                        } else {
                          onDockCopilotToTrade(
                            buildRangeChartContext({
                              venue: tile.venue,
                              symbol: tile.symbol,
                              interval: tile.interval,
                              candles: displayCandles,
                              aiRange,
                            }),
                          );
                        }
                      }
                    : undefined
                }
                onClose={() => setCopilotOpen(false)}
                onOpenInChat={onOpenCopilotChat}
                onCaptureChartImage={stableCaptureChartImage.current}
              />
            </Suspense>
          )}
          {selectedPin && (
            <div
              className="trade-catalyst-popover"
              data-testid={`chart-catalyst-popover-${tile.id}`}
              role="dialog"
              aria-label={t("Catalyst details")}
              onClick={(e) => e.stopPropagation()}
            >
              <div className="trade-catalyst-head">
                <div className="trade-catalyst-badges">
                  <span
                    className={`trade-source-pill ${
                      selectedPin.sentiment === "bullish"
                        ? "is-ok"
                        : selectedPin.sentiment === "bearish"
                          ? "is-danger"
                          : ""
                    }`}
                  >
                    {t(
                      selectedPin.sentiment === "bullish"
                        ? "Bullish"
                        : selectedPin.sentiment === "bearish"
                          ? "Bearish"
                          : "Neutral",
                    )}
                  </span>
                  <span className="trade-source-pill mono">
                    {`${Math.round(selectedPin.urgency * 100)}%`}
                  </span>
                  {typeof selectedPin.confidence === "number" &&
                    selectedPin.confidence > 0 && (
                      <span className="trade-source-pill mono">
                        {`${t("Confidence")} ${Math.round(selectedPin.confidence * 100)}%`}
                      </span>
                    )}
                  {selectedPin.sourceName && (
                    <span className="subtle">{selectedPin.sourceName}</span>
                  )}
                  {selectedPin.publishedAt ? (
                    <span className="subtle mono">
                      {formatRelativeTime(selectedPin.publishedAt)}
                    </span>
                  ) : null}
                </div>
                <button
                  type="button"
                  className="icon-button"
                  aria-label={t("Close")}
                  onClick={() => setSelectedPin(null)}
                >
                  <X size={13} aria-hidden="true" />
                </button>
              </div>
              <strong className="trade-catalyst-title">
                {selectedPin.title}
              </strong>
              {selectedPin.summary && (
                <p className="trade-catalyst-summary">{selectedPin.summary}</p>
              )}
              {matchedPins.length > 1 && (
                <div className="trade-catalyst-pills">
                  {matchedPins.slice(-5).map((p) => (
                    <button
                      key={p.eventId}
                      type="button"
                      className={`trade-mini-btn ${p.eventId === selectedPin.eventId ? "is-selected" : ""}`}
                      onClick={() => setSelectedPin(p)}
                    >
                      {p.label}
                    </button>
                  ))}
                </div>
              )}
              <div className="trade-catalyst-actions">
                {onOpenNewsEvent && (
                  <button
                    type="button"
                    className="trade-mini-btn is-selected"
                    onClick={() => {
                      onOpenNewsEvent(selectedPin.eventId);
                      setSelectedPin(null);
                    }}
                  >
                    <ExternalLink size={12} aria-hidden="true" />
                    <span>{t("Open in News")}</span>
                  </button>
                )}
                {onCreateTaskFromEvent && (
                  <button
                    type="button"
                    className="trade-mini-btn"
                    onClick={() => {
                      const matchedEvt = intelEvents.find(
                        (ev) => ev.id === selectedPin.eventId,
                      );
                      if (matchedEvt) {
                        onCreateTaskFromEvent(matchedEvt);
                        setSelectedPin(null);
                      }
                    }}
                  >
                    <Zap size={12} aria-hidden="true" />
                    <span>{t("Create Task")}</span>
                  </button>
                )}
              </div>
            </div>
          )}
          {openMenu === "overlays" && activeDrawings.length > 0 && (
            <div
              className="trade-catalyst-popover trd-overlays-popover"
              data-testid={`chart-overlays-popover-${tile.id}`}
              role="dialog"
              aria-label={t("Drawings")}
              onClick={(e) => e.stopPropagation()}
            >
              <div className="trade-catalyst-head">
                <strong>{t("Drawings")}</strong>
                <button
                  type="button"
                  className="icon-button"
                  aria-label={t("Close")}
                  onClick={() => setOpenMenu(null)}
                >
                  <X size={13} aria-hidden="true" />
                </button>
              </div>
              <div className="trd-overlays-list">
                {activeDrawings.map((d) => (
                  <div
                    key={d.id}
                    className={`trd-overlay-row ${d.id === selectedDrawingId ? "is-selected" : ""}`}
                  >
                    <button
                      type="button"
                      className="trd-overlay-pick mono"
                      onClick={() => {
                        setSelectedDrawingId(d.id);
                        setOpenMenu(null);
                      }}
                    >
                      <span>{d.kind.toUpperCase()}</span>
                      <span>{d.label || formatTileAxisVal(d.p1.price)}</span>
                    </button>
                    <button
                      type="button"
                      className="icon-button"
                      data-testid={`chart-overlay-delete-${d.id}`}
                      aria-label={t("Delete drawing")}
                      onClick={() => handleDeleteSingleDrawing(d.id)}
                    >
                      <Trash2 size={12} aria-hidden="true" />
                    </button>
                  </div>
                ))}
              </div>
            </div>
          )}
          {showTechnicals ? (
            <div
              className="trd-tech-host"
              data-testid={`chart-technicals-${tile.id}`}
            >
              <MineTechnicalsView
                bars={displayCandles}
                intervalLabel={tile.interval}
              />
            </div>
          ) : isFootprint ? (
            <Suspense fallback={<div className="trd-pane-loading" />}>
              <FootprintCanvas
                bars={visibleFootprint}
                stepSize={footprint?.stepSize}
                tickMult={fpTickMult}
                displayMode={fpDisplayMode}
                focusedTime={null}
                onPickPrice={onPickPrice}
              />
            </Suspense>
          ) : (
            <FasedChartAdapter
              tileId={tile.id}
              seriesKey={seriesKey}
              venue={tile.venue}
              symbol={tile.symbol}
              coinId={safeCoinId}
              priceMode={priceMode}
              supply={seriesMeta?.supply ?? 0}
              seriesStyle={tile.seriesStyle ?? "candles"}
              priceScaleMode={tile.priceScaleMode ?? "normal"}
              invertScale={Boolean(tile.invertScale)}
              appearance={chartAppearance}
              candles={displayCandles}
              tool={
                effectiveDrawingsLocked &&
                tool !== "measure" &&
                tool !== "zoom_box"
                  ? "none"
                  : tool
              }
              magnet={magnetMode !== "off"}
              magnetMode={magnetMode}
              cursorStyle={cursorStyle}
              activeStamp={activeStamp}
              drawingsLocked={effectiveDrawingsLocked}
              stayInDrawingMode={stayInDrawingMode}
              onCompleteDrawing={() => setTool("none")}
              onDrawingStageChange={setDrawingStage}
              onDeleteDrawing={handleDeleteSingleDrawing}
              onScaleLayoutChange={scheduleInlinePosSync}
              selectedDrawingId={selectedDrawingId}
              showCrossVenueOrders={
                showCrossVenueOrders && Boolean(crossVenueHlMatch)
              }
              showPositions={showPositions}
              showOrders={showOrders}
              showTpSl={showTpSl}
              showClosedTrades={showClosedTrades}
              showSmcStructure={showSmcStructure}
              showFvgZones={showFvgZones}
              showSessionSweeps={showSessionSweeps}
              showOnCandleFootprint={showOnCandleFootprint}
              footprintBars={visibleFootprint}
              drawings={effectiveDrawingsHidden ? [] : activeDrawings}
              paperOrders={displayOrders}
              scriptTimes={displayScript.times}
              scriptPlots={displayScript.plots}
              scriptSignals={displayScript.signals}
              backtestTrades={
                !effectiveReplayView &&
                backtestOverlay &&
                backtestOverlay.venue === tile.venue &&
                backtestOverlay.symbol === tile.symbol
                  ? backtestOverlay.trades
                  : []
              }
              journalReplayTrade={
                effectiveReplayView ? null : journalOverlayMatch
              }
              comparePoints={
                effectiveReplayView ? undefined : alignedCompare?.points
              }
              compareLabel={tile.compareOverlay?.label}
              paperPositions={effectiveReplayView ? [] : paperPositions}
              paperFills={effectiveReplayView ? [] : paperFills}
              tradePlans={effectiveReplayView ? [] : tradePlans}
              venuePositions={effectiveReplayView ? [] : venuePositions}
              venueOrders={effectiveReplayView ? [] : venueOrders}
              venueFills={effectiveReplayView ? [] : venueFills}
              solanaTriggers={effectiveReplayView ? [] : solanaTriggers}
              solanaMarkers={effectiveReplayView ? null : solanaMarkers}
              showSwapMarkers={showSwapMarkers}
              eventPins={effectiveReplayView ? [] : matchedPins}
              heatmap={visibleHeatmap}
              tpoProfile={effectiveReplayView ? null : tpoProfile}
              liquidations={effectiveReplayView ? [] : liquidations}
              compositeHistory={effectiveReplayView ? [] : compositeHistory}
              showHeatmap={showHeatmap}
              showTPO={showTPO}
              showLiquidations={showLiquidations}
              showCompositePane={showCompositePane}
              showOiFundingPane={showOiFundingPane}
              volumeProfileMode={volumeProfileMode}
              calendarEvents={effectiveReplayView ? [] : filteredCalendarEvents}
              estimatedLiqMap={
                !effectiveReplayView && showEstimatedLiqMap
                  ? estimatedLiqMap
                  : null
              }
              taskOverlays={effectiveReplayView ? [] : taskOverlays}
              marketLayer={
                marketSeries && !replayActive && replayCutoffTime == null
                  ? {
                      overlay: marketSeries.overlay,
                      positions: showPositions,
                      orders: showOrders,
                      closed: showClosedTrades,
                    }
                  : undefined
              }
              crosshairBus={crosshairBus}
              syncCrosshair={syncCrosshair}
              onSelectEventPin={(pin) => setSelectedPin(pin)}
              onCrosshairMove={handleHoverCrosshair}
              onClickPrice={onPickPrice}
              onLoadMoreHistory={handleLoadMoreHistory}
              onUpdateDrawing={onUpdateDrawing}
              onUpdateDrawingFull={onUpdateDrawingFull}
              onSelectDrawing={setSelectedDrawingId}
              aiRange={aiRange}
              onChangeAiRange={(next) => {
                setAiRange(next);
                scheduleInlinePosSync();
              }}
              onHoverTradeBadge={setHoveredTradeBadge}
              onMeasureChange={setMeasureReadout}
              onRequestModifyLine={(req) => {
                setDragPillPreview(null);
                if (
                  chartAppearance.trading.oneClickTrading &&
                  onApplyModifyLine
                ) {
                  void Promise.resolve(onApplyModifyLine(req)).catch(() => {
                    req.revert();
                  });
                  return;
                }
                setPendingModify((prev) => {
                  prev?.revert();
                  return req;
                });
              }}
              onDragPricePreview={setDragPillPreview}
              onHoverPriceY={(info) => {
                const btn = axisPlusBtnRef.current;
                if (!info || !chartAppearance.scales.showPlusButton) {
                  axisHoverPriceRef.current = null;
                  if (btn) btn.style.opacity = "0";
                  return;
                }
                axisHoverPriceRef.current = info.price;
                if (btn) {
                  const hostH = tileCanvasRef.current?.clientHeight || 260;
                  const clampedY = Math.max(
                    24,
                    Math.min(hostH - 42, Math.round(info.y - 10)),
                  );
                  btn.style.top = `${clampedY}px`;
                  btn.style.opacity = "1";
                }
              }}
              onReadyHandle={(handle) => {
                chartHandleRef.current = handle;
              }}
              onCanvasContextMenu={(ctx) => {
                setOpenMenu(null);
                setCanvasCtxMenu({
                  x: Math.max(
                    8,
                    Math.min(ctx.clientX, window.innerWidth - 220),
                  ),
                  y: Math.max(
                    8,
                    Math.min(ctx.clientY, window.innerHeight - 280),
                  ),
                  price: ctx.price,
                  time: ctx.time,
                });
              }}
              onAddDrawing={handleAddDrawingWithAlert}
              onAddPaperOrder={(o: PaperOrderPreview) => {
                if (onAddPaperOrder) onAddPaperOrder(o);
                else {
                  onChangeTile({
                    ...tile,
                    paperOrders: [...tile.paperOrders, o].slice(-16),
                  });
                }
              }}
            />
          )}
          {!isFootprint && !showTechnicals && (!isMini || isExpanded) && (
            <ChartDrawingFavoritesBar
              tileId={tile.id}
              tool={tool}
              favorites={favoritesState}
              containerRef={tileCanvasRef}
              t={t}
              onSelectTool={(nextTool) => {
                setTool(nextTool);
                if (nextTool !== "measure") setMeasureReadout(null);
              }}
              onMove={(x, y) => {
                setFavoritesState((prev) => {
                  const next = { ...prev, x, y };
                  saveDrawingFavoritesState(next);
                  return next;
                });
              }}
              onHide={() => {
                setFavoritesState((prev) => {
                  const next = { ...prev, visible: false };
                  saveDrawingFavoritesState(next);
                  return next;
                });
              }}
            />
          )}
          {canvasCtxMenu && (
            <div
              className="trd-ctx-menu"
              data-testid={`chart-context-menu-${tile.id}`}
              style={{ left: canvasCtxMenu.x, top: canvasCtxMenu.y }}
              role="menu"
              aria-label={t("Chart actions")}
              onClick={(e) => e.stopPropagation()}
            >
              <button
                type="button"
                className="trd-ctx-item"
                data-testid={`ctx-chart-settings-${tile.id}`}
                role="menuitem"
                onClick={() => {
                  setCanvasCtxMenu(null);
                  setChartSettingsTab("symbol");
                  setChartSettingsOpen(true);
                }}
              >
                {t("Chart settings…")}
              </button>
              <button
                type="button"
                className="trd-ctx-item"
                data-testid={`ctx-reset-view-${tile.id}`}
                role="menuitem"
                onClick={() => {
                  chartHandleRef.current?.resetView();
                  setCanvasCtxMenu(null);
                }}
              >
                {t("Reset chart view")}
              </button>
              {canvasCtxMenu.price !== null && (
                <>
                  <button
                    type="button"
                    className="trd-ctx-item mono"
                    data-testid={`ctx-copy-price-${tile.id}`}
                    role="menuitem"
                    onClick={() => {
                      const txt = formatTileAxisVal(canvasCtxMenu.price!);
                      void navigator.clipboard?.writeText(txt).catch(() => {});
                      onNotifyBanner?.(`${t("Copied")} ${txt}`);
                      setCanvasCtxMenu(null);
                    }}
                  >
                    {`${t("Copy price")} ${formatTileAxisVal(canvasCtxMenu.price)}`}
                  </button>
                  {onQuickSide && (
                    <>
                      <div className="trd-ctx-sep" />
                      <button
                        type="button"
                        className="trd-ctx-item wt-pos"
                        role="menuitem"
                        onClick={() => {
                          onQuickSide("buy", toUnitPrice(canvasCtxMenu.price!));
                          setCanvasCtxMenu(null);
                        }}
                      >
                        {`${t("Limit Buy")} @ ${formatTileAxisVal(canvasCtxMenu.price)}`}
                      </button>
                      <button
                        type="button"
                        className="trd-ctx-item wt-neg"
                        role="menuitem"
                        onClick={() => {
                          onQuickSide(
                            "sell",
                            toUnitPrice(canvasCtxMenu.price!),
                          );
                          setCanvasCtxMenu(null);
                        }}
                      >
                        {`${t("Limit Sell")} @ ${formatTileAxisVal(canvasCtxMenu.price)}`}
                      </button>
                    </>
                  )}
                  <div className="trd-ctx-sep" />
                  <button
                    type="button"
                    className="trd-ctx-item"
                    role="menuitem"
                    onClick={() => {
                      const lastBarTime =
                        displayCandles[displayCandles.length - 1]?.time;
                      const d: ChartDrawing = {
                        id: `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
                        kind: "alert_line",
                        p1: {
                          time:
                            canvasCtxMenu.time ??
                            lastBarTime ??
                            Math.floor(Date.now() / 1000),
                          price: canvasCtxMenu.price!,
                        },
                      };
                      handleAddDrawingWithAlert(d);
                      setCanvasCtxMenu(null);
                    }}
                  >
                    {`${t("Add price alert")} @ ${formatTileAxisVal(canvasCtxMenu.price)}`}
                  </button>
                  <button
                    type="button"
                    className="trd-ctx-item"
                    role="menuitem"
                    onClick={() => {
                      const lastBarTime =
                        displayCandles[displayCandles.length - 1]?.time;
                      const d: ChartDrawing = {
                        id: `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
                        kind: "hline",
                        p1: {
                          time:
                            canvasCtxMenu.time ??
                            lastBarTime ??
                            Math.floor(Date.now() / 1000),
                          price: canvasCtxMenu.price!,
                        },
                      };
                      handleAddDrawingWithAlert(d);
                      setCanvasCtxMenu(null);
                    }}
                  >
                    {t("Add horizontal line")}
                  </button>
                </>
              )}
              {overlayCount > 0 && (
                <button
                  type="button"
                  className="trd-ctx-item wt-neg"
                  role="menuitem"
                  onClick={() => {
                    if (onClearOverlays) onClearOverlays();
                    else
                      onChangeTile({ ...tile, drawings: [], paperOrders: [] });
                    setCanvasCtxMenu(null);
                  }}
                >
                  {t("Remove all drawings")}
                </button>
              )}
              {onOpenUploadData && (
                <>
                  <div className="trd-ctx-sep" />
                  <button
                    type="button"
                    className="trd-ctx-item"
                    data-testid={`ctx-upload-data-${tile.id}`}
                    role="menuitem"
                    onClick={() => {
                      onOpenUploadData({
                        venue: tile.venue,
                        symbol: tile.symbol,
                        interval: tile.interval,
                      });
                      setCanvasCtxMenu(null);
                    }}
                  >
                    {t("Upload historical data…")}
                  </button>
                </>
              )}
            </div>
          )}

          {!isFootprint && !showTechnicals && !isMini && (
            <>
              {/* Subtle monochrome live brand & symbol watermark (user-configurable in Chart Settings -> Canvas) */}
              {(chartAppearance.canvas.watermarkMode === "symbol" ||
                chartAppearance.canvas.watermarkMode === "both" ||
                (chartAppearance.canvas.watermarkMode === "replay" &&
                  replayActive)) && (
                <div
                  className="trd-chart-watermark-center mono"
                  data-testid={`chart-watermark-symbol-${tile.id}`}
                  aria-hidden="true"
                  style={{
                    opacity: Math.max(
                      0.03,
                      (chartAppearance.canvas.watermarkOpacity * 0.45) / 100,
                    ),
                  }}
                >
                  <span>{tile.symbol}</span>
                  <small>{tile.interval.toUpperCase()}</small>
                </div>
              )}
              {(chartAppearance.canvas.watermarkMode === "brand" ||
                chartAppearance.canvas.watermarkMode === "both" ||
                (chartAppearance.canvas.watermarkMode === "replay" &&
                  replayActive)) && (
                <ChartBrand
                  tileId={tile.id}
                  placement={chartAppearance.scales.placement}
                  opacity={chartAppearance.canvas.watermarkOpacity}
                />
              )}

              {/* Opt-in on-chart quick Buy / Sell buttons (Chart Settings -> Trading) */}
              {chartAppearance.trading.showBuySellButtons &&
                onQuickSide &&
                latest && (
                  <div
                    className="trd-chart-quick-trade"
                    data-testid={`chart-quick-trade-${tile.id}`}
                  >
                    <button
                      type="button"
                      className="trd-quick-btn is-sell mono"
                      data-testid={`chart-quick-sell-${tile.id}`}
                      onClick={() =>
                        onQuickSide("sell", toUnitPrice(latest.close))
                      }
                    >
                      <span>{t("Sell")}</span>
                      <strong>{formatTileAxisVal(latest.close)}</strong>
                    </button>
                    <button
                      type="button"
                      className="trd-quick-btn is-buy mono"
                      data-testid={`chart-quick-buy-${tile.id}`}
                      onClick={() =>
                        onQuickSide("buy", toUnitPrice(latest.close))
                      }
                    >
                      <span>{t("Buy")}</span>
                      <strong>{formatTileAxisVal(latest.close)}</strong>
                    </button>
                  </div>
                )}

              {/* Bar close countdown pill */}
              {!effectiveReplayView &&
                chartAppearance.scales.showCountdown &&
                latest && (
                  <span
                    ref={countdownTextRef}
                    className={`trd-bar-countdown mono ${
                      chartAppearance.scales.placement === "left"
                        ? "is-left"
                        : "is-right"
                    }`}
                    data-testid={`chart-bar-countdown-${tile.id}`}
                    title={t("Countdown to bar close")}
                  />
                )}

              {/* Price-axis hover '+' quick alert / order button */}
              {chartAppearance.scales.showPlusButton && (
                <button
                  ref={axisPlusBtnRef}
                  type="button"
                  className={`trd-axis-plus-btn ${
                    chartAppearance.scales.placement === "left"
                      ? "is-left"
                      : "is-right"
                  }`}
                  data-testid={`chart-axis-plus-${tile.id}`}
                  aria-label={
                    miningModes
                      ? t("Add alert")
                      : t("Quick alert or order at price")
                  }
                  title={
                    miningModes
                      ? t("Add alert")
                      : t("Quick alert or order at price")
                  }
                  style={{ opacity: 0 }}
                  onClick={(e) => {
                    e.stopPropagation();
                    const px = axisHoverPriceRef.current;
                    if (!px || !Number.isFinite(px)) return;
                    const topVal =
                      parseInt(e.currentTarget.style.top || "40", 10) || 40;
                    setAxisPlusMenu((cur) =>
                      cur ? null : { price: px, y: topVal },
                    );
                  }}
                >
                  <Plus size={11} aria-hidden="true" />
                </button>
              )}

              {axisPlusMenu && (
                <div
                  className={`trd-axis-plus-menu ${
                    chartAppearance.scales.placement === "left"
                      ? "is-left"
                      : "is-right"
                  }`}
                  data-testid={`chart-axis-plus-menu-${tile.id}`}
                  style={{ top: `${axisPlusMenu.y}px` }}
                  role="menu"
                  onClick={(e) => e.stopPropagation()}
                >
                  <button
                    type="button"
                    className="trd-ctx-item mono"
                    role="menuitem"
                    onClick={() => {
                      const lastBarTime =
                        displayCandles[displayCandles.length - 1]?.time;
                      handleAddDrawingWithAlert({
                        id: `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
                        kind: "alert_line",
                        p1: {
                          time: lastBarTime ?? Math.floor(Date.now() / 1000),
                          price: axisPlusMenu.price,
                        },
                      });
                      setAxisPlusMenu(null);
                    }}
                  >
                    {`${t("Add alert")} @ ${formatTileAxisVal(axisPlusMenu.price)}`}
                  </button>
                  {!miningModes && onQuickSide && (
                    <>
                      <button
                        type="button"
                        className="trd-ctx-item wt-pos mono"
                        role="menuitem"
                        onClick={() => {
                          onQuickSide("buy", toUnitPrice(axisPlusMenu.price));
                          setAxisPlusMenu(null);
                        }}
                      >
                        {`${t("Limit Buy")} @ ${formatTileAxisVal(axisPlusMenu.price)}`}
                      </button>
                      <button
                        type="button"
                        className="trd-ctx-item wt-neg mono"
                        role="menuitem"
                        onClick={() => {
                          onQuickSide("sell", toUnitPrice(axisPlusMenu.price));
                          setAxisPlusMenu(null);
                        }}
                      >
                        {`${t("Limit Sell")} @ ${formatTileAxisVal(axisPlusMenu.price)}`}
                      </button>
                    </>
                  )}
                </div>
              )}
            </>
          )}
        </div>
      </div>

      {!isFootprint && !showTechnicals && (
        <ChartFooter
          tile={tile}
          chartAppearance={chartAppearance}
          t={t}
          activeRangePreset={activeRangePreset}
          onChangeTile={(next) =>
            onChangeTile({
              ...tile,
              priceScaleMode: next.priceScaleMode,
              invertScale: next.invertScale,
            })
          }
          onRange={(preset) => {
            setActiveRangePreset(preset.id);
            chartHandleRef.current?.setRangeWindow?.(preset.spanSec);
            if (preset.spanSec > 0 && displayCandles.length > 0) {
              const earliest = displayCandles[0].time;
              const targetFrom =
                displayCandles[displayCandles.length - 1].time - preset.spanSec;
              if (earliest > targetFrom) {
                handleLoadMoreHistory(earliest);
              }
            }
          }}
          onSettings={() => {
            setChartSettingsTab("symbol");
            setChartSettingsOpen(true);
          }}
          onReset={() => {
            setActiveRangePreset("");
            chartHandleRef.current?.resetView();
          }}
        />
      )}

      {chartSettingsOpen && (
        <ChartSettingsModal
          tileId={tile.id}
          initialConfig={chartAppearance}
          mining={Boolean(miningModes)}
          initialTab={chartSettingsTab}
          isTileRecorded={isTileRecorded}
          recorderBusy={recorderBusy}
          t={t}
          onToggleRecording={() => void toggleTileRecording()}
          onOpenUploadData={
            onOpenUploadData
              ? () =>
                  onOpenUploadData({
                    venue: tile.venue,
                    symbol: tile.symbol,
                    interval: tile.interval,
                  })
              : undefined
          }
          onResetView={() => chartHandleRef.current?.resetView()}
          onClose={() => setChartSettingsOpen(false)}
        />
      )}
    </article>
  );
});
