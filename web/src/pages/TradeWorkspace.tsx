import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import {
  StepUpModal,
  type SummaryRow,
} from "../components/wallets/StepUpModal";
import {
  HyperliquidFundingModal,
  type HyperliquidFundingTab,
} from "../components/wallets/HyperliquidFundingModal";
import { useBrowserWalletPicker } from "../components/wallets/BrowserWalletPickerModal";
import {
  discoverBrowserEvmProviders,
  extractWalletErrorMessage,
  signEip712WithBrowserWallet,
  signPersonalMessageWithBrowserWallet,
} from "../components/wallets/browser-evm-signer";
import { SimulationDiffCard } from "../components/wallets/SimulationDiffCard";
import { VaultUnlockModal } from "../components/wallets/VaultUnlockModal";
import { useWalletStepUp } from "../components/wallets/useWalletStepUp";
import { X } from "../icons";
import {
  BASE58_MINT_RE,
  cancelHyperliquidOrdersBatch,
  cancelHyperliquidTwapOrder,
  cancelVenueAccountOrder,
  closeHyperliquidPosition,
  executeBatchSolanaSwap,
  executeNativeWalletReview,
  fetchSolanaTokenAudit,
  fetchVenueAccountBalance,
  fetchVenueAccountFills,
  fetchVenueAccountFunding,
  fetchVenueAccountOpenOrders,
  fetchVenueAccountOrderHistory,
  approveLighterIntegrator,
  approveVenueBuilderFee,
  changeLighterAccountTier,
  fetchVenueAccountPositions,
  fetchVenueAccountSpotBalances,
  fetchVenueAccountSubAccounts,
  fetchVenueAccountTwapSliceFills,
  fetchVenueAccountTwapStates,
  fetchWalletBalance,
  fetchWalletSolanaPnL,
  listVenueAccounts,
  listWalletActivity,
  listWalletClusters,
  listWallets,
  lookupSolanaTokenMeta,
  modifyHyperliquidOrder,
  quoteTradeJupiterSwap,
  reverseHyperliquidPosition,
  scheduleHyperliquidCancel,
  setVenueAccountLiveTrading,
  SOLANA_COMMON_TOKENS,
  submitHyperliquidBatchOrder,
  submitHyperliquidTwapOrder,
  updateHyperliquidIsolatedMargin,
  updateHyperliquidLeverage,
  updateMainnetLiveStatus,
  type BatchSwapRequest,
  type BatchSwapResponse,
  type HyperliquidSpotBalance,
  type HyperliquidSubAccountSummary,
  type HyperliquidTwapSliceFill,
  type HyperliquidTwapState,
  type JupiterSwapQuoteRequest,
  type JupiterSwapQuoteResponse,
  type SolanaTokenMeta,
  type SolanaTokenSecurityAudit,
  type SolanaWallet,
  type VenueAccountPublic,
  type VenueHistoricalOrder,
  type VenueOpenOrder,
  type VenuePosition,
  type VenueUserFill,
  type VenueUserFunding,
  type WalletBalanceResult,
  type WalletCluster,
  fetchMainnetLiveStatus,
  type WalletSolanaPnLResponse,
} from "../wallets";
import { listEVMWallets, type EVMWallet } from "../evm-wallets";
import {
  buildAllMidsTopic,
  buildHyperliquidUserTopic,
  buildLighterUserTopic,
  CrosshairBus,
} from "../stream-store";
import { livePriceStore } from "../live-price-store";
import { cleanDisplayTicker } from "../unified-markets";
import {
  consumeTradeNewsHandoff,
  fetchIntelEvents,
  setNewsFocusEvent,
  type IntelEvent,
} from "../news";
import {
  DATA_PLUGINS_CHANGED_EVENT,
  fetchDataPlugins,
  updateDataPlugin,
} from "../data-plugins";
import {
  consumeTradeChartHandoff,
  formatCurrencyUSD,
  listLabScripts,
  notifyPortfolioSummaryChanged,
  TRADE_CHART_HANDOFF_EVENT,
  type LabScript,
} from "../quantlab-desk";
import {
  deleteEventTrigger,
  saveEventTrigger,
  type EventTrigger,
} from "../automation";
import {
  ALL_CHART_VENUES,
  ALL_FEED_TOGGLE_VENUES,
  ACTIVE_TRADE_VENUES,
  backfillMarketCandles,
  candleSeriesCache,
  clearInstrumentsCache,
  DEFAULT_WATCHLIST_ITEMS,
  DEFAULT_WATCHLIST_SECTIONS,
  deleteDrawing,
  effectiveHyperliquidTileCoinId,
  ensureTilesForLayout,
  fetchAllMids,
  fetchCustomFeeds,
  fetchDrawings,
  fetchInstruments,
  fetchWatchlists,
  formatMarketPrice,
  inferWatchlistSection,
  isActiveTradeVenue,
  isReferenceOnlyVenue,
  layoutTileCount,
  matchInstrumentSymbol,
  mergePlotStrategyIndicators,
  pluginIdForMarketVenue,
  PRIMARY_CHART_INTERVALS,
  saveDrawing,
  saveWatchlist,
  SOL_NATIVE_MINT,
  startCoreMarketFeeds,
  symbolOverlayKey,
  venueDisplayName,
  type ChartDrawing,
  type ChartTileConfig,
  type CustomFeedSummary,
  type FreeformPaneId,
  type Instrument,
  type Interval,
  type OrderflowTab,
  type PaperOrderPreview,
  type TradeLayoutMode,
  type TradeLinkGroup,
  type TradeTerminalTemplateId,
  type TradeWorkspaceConfig,
  type Watchlist,
  type WatchlistItem,
} from "../market-data";
import {
  getTradeTerminalTemplate,
  MAX_TRADE_CHART_TILES,
} from "../components/trade/trade-terminal-templates";
import {
  cancelSolanaTrigger,
  cancelTradeOrder,
  closePaperPosition,
  consumeTradeSolanaHandoff,
  createSolanaTrigger,
  deleteSolanaTrigger,
  deleteTradeBot,
  evaluateSolanaTriggers,
  reconcileSolanaTriggers,
  evaluateTradeOrders,
  getTradeAccounts,
  getTradeState,
  listSolanaTriggers,
  listTradeBots,
  resetPaperAccount,
  reversePaperPosition,
  setGlobalKillSwitch,
  setTradeBotStatus,
  submitTradeOrder,
  updatePaperAccount,
  updatePaperPositionTPSL,
  updateSolanaTrigger,
  updateTradeOrderPrices,
  type CreateSolanaTriggerRequest,
  type OptimisticTradeOrder,
  type SolanaTrigger,
  type TradeAccountOption,
  type TradeBot,
  type TradeOrderRequest,
  type TradePaperAccountUpdate,
  type TradeSnapshot,
} from "../trade-engine";
import { listAgentApprovals } from "../agents-v2";
import {
  createTaskSwarm,
  createUniversalTask,
  listTaskLibraries,
  listUniversalTasks,
  saveTaskGraph,
  type SwarmRequest,
  type TaskLibraries,
  type UniversalTask,
} from "../tasks";
import type { TaskComposerDraftSeed } from "./TaskComposerModal";
import { StatusDotRail } from "../components/StatusDotRail";
import { TradeHeaderBar } from "../components/trade/TradeHeaderBar";
import { TradeTerminalGrid } from "../components/trade/TradeTerminalGrid";
import type { ChartLineModifyRequest } from "../components/trade/FasedChartAdapter";
import type { BottomDockTab } from "../components/trade/PositionsWidget";
import {
  loadRightDockState,
  saveRightDockState,
  type RightDockState,
  type RightDockTab,
} from "../components/trade/pr5c2-helpers";
import {
  createTradeBroadcastBus,
  type TradeBroadcastBus,
} from "../components/trade/trade-broadcast";
import {
  TradeWorkspaceCompactTabs,
  TradeWorkspaceMenu,
} from "../components/trade/TradeWorkspaceMenu";
import { HistoricalUploadModal } from "../components/trade/HistoricalUploadModal";
import {
  applyTemplateToActiveWorkspace,
  createTradeWorkspace,
  deleteTemplate,
  deleteTradeWorkspace,
  duplicateTradeWorkspace,
  getActiveWorkspace,
  importWorkspaceStoreJson,
  loadTradeWorkspaceStore,
  renameTradeWorkspace,
  resetAllWorkspaces,
  resolvePopoutFromHash,
  resolveWorkspaceFromHash,
  saveTradeWorkspaceStore,
  saveWorkspaceAsTemplate,
  selectTradeWorkspace,
  toggleCompactTabs,
  TRADE_WORKSPACES_STORAGE_KEY,
  updateActiveWorkspaceConfig,
  type TradeWorkspaceStore,
} from "../trade-workspaces";
import "./TradeWorkspace.css";

const TaskComposerModal = lazy(() =>
  import("./TaskComposerModal").then((m) => ({ default: m.TaskComposerModal })),
);

export function TradeWorkspace() {
  const { t, preferences, update } = useUI();
  const core = useCore();
  const {
    route,
    streamClient,
    agents,
    navigate,
    openSettingsModal,
    launchChatPrompt,
    pushNotification,
  } = useWorkspace();

  const [wsStore, setWsStore] = useState<TradeWorkspaceStore>(() =>
    loadTradeWorkspaceStore(
      typeof window !== "undefined" ? window.localStorage : null,
      typeof window !== "undefined" ? window.location.hash : "",
    ),
  );
  const activeWorkspace = getActiveWorkspace(wsStore);
  const config = activeWorkspace.config;
  const setConfig = useCallback(
    (
      updater:
        | TradeWorkspaceConfig
        | ((prev: TradeWorkspaceConfig) => TradeWorkspaceConfig),
    ) => {
      setWsStore((prev) => {
        const currentCfg = getActiveWorkspace(prev).config;
        const nextCfg =
          typeof updater === "function" ? updater(currentCfg) : updater;
        return updateActiveWorkspaceConfig(prev, nextCfg);
      });
    },
    [],
  );
  const [feedsBusy, setFeedsBusy] = useState(false);
  const [userToggledFeeds, setUserToggledFeeds] = useState(false);
  const skipNextWsSaveRef = useRef(false);
  const [showEvents, setShowEvents] = useState(true);
  const [enabledExchanges, setEnabledExchanges] = useState<string[] | null>(
    null,
  );
  const [deribitEnabled, setDeribitEnabled] = useState(false);
  const [intelEvents, setIntelEvents] = useState<IntelEvent[]>([]);
  const [labScripts, setLabScripts] = useState<LabScript[]>([]);
  const [trade, setTrade] = useState<TradeSnapshot | null>(null);
  const [accounts, setAccounts] = useState<TradeAccountOption[]>([]);
  const [accountsLoaded, setAccountsLoaded] = useState(false);
  const [selectedAccountId, setSelectedAccountId] = useState<string>(() => {
    try {
      const saved =
        typeof window !== "undefined"
          ? window.localStorage.getItem("fased.trade.selectedAccount.v1")
          : null;
      return saved && saved.trim() ? saved.trim() : "paper";
    } catch {
      return "paper";
    }
  });
  const [initialSolanaMint, setInitialSolanaMint] = useState("");
  const [solanaBalance, setSolanaBalance] =
    useState<WalletBalanceResult | null>(null);
  const [solanaPnL, setSolanaPnL] = useState<WalletSolanaPnLResponse | null>(
    null,
  );
  const [solanaFills, setSolanaFills] = useState<
    Array<{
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
    }>
  >([]);
  const [activeSolanaAudit, setActiveSolanaAudit] =
    useState<SolanaTokenSecurityAudit | null>(null);
  const [solanaAuditBusy, setSolanaAuditBusy] = useState(false);
  const [pendingSwapReview, setPendingSwapReview] = useState<{
    quote: JupiterSwapQuoteResponse;
    summary: SummaryRow[];
    technical: SummaryRow[];
  } | null>(null);
  const [quickSellPreset, setQuickSellPreset] = useState<{
    mint: string;
    pct: number;
    nonce: number;
  } | null>(null);
  const [solanaTriggers, setSolanaTriggers] = useState<SolanaTrigger[]>([]);
  const [bots, setBots] = useState<TradeBot[]>([]);
  const [tradingTasks, setTradingTasks] = useState<UniversalTask[]>([]);
  const [tasksPulseNonce, setTasksPulseNonce] = useState(0);
  const [pendingApprovalCount, setPendingApprovalCount] = useState(0);
  const [freeformResetNonce, setFreeformResetNonce] = useState(0);
  const [addPaneMenuNonce, setAddPaneMenuNonce] = useState(0);
  const [freeformFocusPane, setFreeformFocusPane] = useState<{
    id: FreeformPaneId;
    nonce: number;
  } | null>(null);
  const [tradeBusy, setTradeBusy] = useState(false);
  const setTradeError = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "trade",
        category: "reject",
        tone: "error",
        styleOverride: "toast",
        title: clean,
        dedupeKey: `trade-err:${clean}`,
        durationMs: 5500,
      });
    },
    [pushNotification],
  );
  const setTradeNotice = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "trade",
        category: "order",
        tone: "success",
        styleOverride: "toast",
        title: clean,
        dedupeKey: `trade-notice:${clean}`,
        durationMs: 3600,
      });
    },
    [pushNotification],
  );
  useEffect(() => {
    try {
      if (typeof window !== "undefined" && selectedAccountId) {
        window.localStorage.setItem(
          "fased.trade.selectedAccount.v1",
          selectedAccountId,
        );
      }
    } catch {
      // Ignore storage quota / privacy mode errors.
    }
  }, [selectedAccountId]);
  useEffect(() => {
    if (!accountsLoaded || selectedAccountId === "paper") return;
    if (!accounts.some((a) => a.id === selectedAccountId)) {
      setSelectedAccountId("paper");
    }
  }, [accountsLoaded, accounts, selectedAccountId]);
  const { resolveBrowserProvider, walletPickerModal } =
    useBrowserWalletPicker(t);
  const [passkeyEnabled, setPasskeyEnabled] = useState(false);
  const [mainnetLiveEnabled, setMainnetLiveEnabled] = useState<boolean | null>(
    null,
  );
  const [mainnetLiveForbidden, setMainnetLiveForbidden] = useState(false);
  const [solanaWallets, setSolanaWallets] = useState<SolanaWallet[]>([]);
  const [venueAccounts, setVenueAccounts] = useState<VenueAccountPublic[]>([]);
  const [venuePositions, setVenuePositions] = useState<VenuePosition[]>([]);
  const [venueOrders, setVenueOrders] = useState<VenueOpenOrder[]>([]);
  const [venueOrderHistory, setVenueOrderHistory] = useState<
    VenueHistoricalOrder[]
  >([]);
  const [hlSpotBalances, setHlSpotBalances] = useState<
    HyperliquidSpotBalance[]
  >([]);
  const [venueFills, setVenueFills] = useState<VenueUserFill[]>([]);
  const [venueFunding, setVenueFunding] = useState<VenueUserFunding[]>([]);
  const [venueTwapFills, setVenueTwapFills] = useState<
    HyperliquidTwapSliceFill[]
  >([]);
  const [venueTwapStates, setVenueTwapStates] = useState<
    HyperliquidTwapState[]
  >([]);
  const [hlDmsExpiresAtMs, setHlDmsExpiresAtMs] = useState(0);
  const [hlFundingModalTab, setHlFundingModalTab] =
    useState<HyperliquidFundingTab | null>(null);
  const [activeBottomDockTab, setActiveBottomDockTab] =
    useState<BottomDockTab>("positions");
  const [rightDock, setRightDock] = useState<RightDockState>(() =>
    loadRightDockState(),
  );
  const [hlSubAccounts, setHlSubAccounts] = useState<
    HyperliquidSubAccountSummary[]
  >([]);
  const [hashState, setHashState] = useState(() =>
    typeof window !== "undefined" ? window.location.hash : "",
  );
  const { popout: popoutPane, tileId: popoutTileId } = useMemo(
    () => resolvePopoutFromHash(hashState),
    [hashState],
  );
  const drawingHistoryRef = useRef<
    Record<string, { past: ChartDrawing[][]; future: ChartDrawing[][] }>
  >({});
  const [drawingHistoryTick, setDrawingHistoryTick] = useState(0);
  const [activeHlVault, setActiveHlVault] = useState("");
  const [hlInstruments, setHlInstruments] = useState<Instrument[]>([]);
  const [lighterInstruments, setLighterInstruments] = useState<Instrument[]>(
    [],
  );
  const [watchlists, setWatchlists] = useState<Watchlist[]>([]);
  const [watchlistBusy, setWatchlistBusy] = useState(false);
  const [customFeeds, setCustomFeeds] = useState<CustomFeedSummary[]>([]);
  const [solanaMetaByMint, setSolanaMetaByMint] = useState<
    Record<string, SolanaTokenMeta>
  >({});
  const [activeByokProviders, setActiveByokProviders] = useState<
    ("birdeye" | "coingecko_pro" | "mobula")[]
  >([]);
  const [swapMarkerRefreshNonce, setSwapMarkerRefreshNonce] = useState(0);
  const [refreshNonce, setRefreshNonce] = useState(0);
  const [submittingOrder, setSubmittingOrder] = useState(false);
  const [optimisticOrders, setOptimisticOrders] = useState<
    OptimisticTradeOrder[]
  >([]);
  const [pendingCancelIds, setPendingCancelIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [prefillPrice, setPrefillPrice] = useState<{
    price: number;
    side?: "buy" | "sell";
    nonce: number;
  } | null>(null);
  const [prefillSide, setPrefillSide] = useState<{
    side: "buy" | "sell";
    nonce: number;
  } | null>(null);
  const [prefillBracket, setPrefillBracket] = useState<{
    side: "buy" | "sell";
    entry: number;
    stop: number;
    target: number;
    quantity: number;
    nonce: number;
  } | null>(null);
  const [vaultUnlockModal, setVaultUnlockModal] = useState<{
    open: boolean;
    retry: (() => Promise<void>) | null;
  }>({ open: false, retry: null });
  const [uploadModalTarget, setUploadModalTarget] = useState<{
    venue: string;
    symbol: string;
    interval: string;
  } | null>(null);
  const [taskComposerDraft, setTaskComposerDraft] =
    useState<TaskComposerDraftSeed | null>(null);
  const [taskLibraries, setTaskLibraries] = useState<TaskLibraries | null>(
    null,
  );
  const [taskClusters, setTaskClusters] = useState<WalletCluster[]>([]);
  const [taskEvmWallets, setTaskEvmWallets] = useState<EVMWallet[]>([]);
  const [backtestOverlay, setBacktestOverlay] = useState<{
    scriptId?: string;
    scriptName?: string;
    venue: string;
    symbol: string;
    interval: string;
    trades: import("../quantlab-desk").TradeFill[];
  } | null>(null);
  const [journalReplayOverlay, setJournalReplayOverlay] = useState<
    | import("../components/trade/FasedChartAdapter").JournalReplayOverlayTrade
    | null
  >(null);
  const stepUp = useWalletStepUp({
    core,
    setBusy: setTradeBusy,
    setError: setTradeError,
    setNotice: setTradeNotice,
    onVaultLocked: (retry) => setVaultUnlockModal({ open: true, retry }),
    t,
  });

  const crosshairBusRef = useRef<CrosshairBus | null>(null);
  if (!crosshairBusRef.current) {
    crosshairBusRef.current = new CrosshairBus();
  }

  const mountedRef = useRef(true);
  const broadcastBusRef = useRef<TradeBroadcastBus | null>(null);
  const suppressBroadcastRef = useRef(false);
  const configRef = useRef(config);
  configRef.current = config;
  const pluginsReqRef = useRef(0);
  const tradeReqRef = useRef(0);
  const venueAcctReqRef = useRef(0);
  const quoteReqRef = useRef(0);
  const qtyInputRef = useRef<HTMLInputElement | null>(null);
  const intelDirtyRef = useRef(false);
  const hiddenAtRef = useRef<number | null>(null);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const selectedVenueAccount = useMemo(() => {
    if (!selectedAccountId.startsWith("venue:")) return null;
    const vid = selectedAccountId.slice("venue:".length);
    return venueAccounts.find((a) => a.id === vid) ?? null;
  }, [selectedAccountId, venueAccounts]);

  const hlNetwork = useMemo<"mainnet" | "testnet">(
    () =>
      selectedVenueAccount?.venue?.toLowerCase() === "hyperliquid" &&
      selectedVenueAccount.network?.toLowerCase() === "testnet"
        ? "testnet"
        : "mainnet",
    [selectedVenueAccount?.network, selectedVenueAccount?.venue],
  );

  const lighterNetwork = useMemo<"mainnet" | "testnet">(
    () =>
      selectedVenueAccount?.venue?.toLowerCase() === "lighter" &&
      selectedVenueAccount.network?.toLowerCase() === "testnet"
        ? "testnet"
        : "mainnet",
    [selectedVenueAccount?.network, selectedVenueAccount?.venue],
  );

  const isActiveVenueApi =
    selectedVenueAccount?.accountType === "hyperliquid_api" ||
    selectedVenueAccount?.accountType === "lighter_api";

  const activeVenueSignAction =
    selectedVenueAccount?.accountType === "lighter_api"
      ? "lighter-sign"
      : "hyperliquid-sign";

  const refreshHlCatalog = useCallback(
    async (force = false) => {
      if (core.mode !== "ready") {
        setHlInstruments([]);
        return;
      }
      try {
        const items = await fetchInstruments(core, "hyperliquid", undefined, {
          ...(force ? { force: true } : {}),
          network: hlNetwork,
        });
        if (mountedRef.current) setHlInstruments(items);
      } catch {
        /* keep cached catalog if temporarily unreachable */
      }
    },
    [core, hlNetwork],
  );

  const refreshLighterCatalog = useCallback(
    async (force = false) => {
      if (core.mode !== "ready") {
        setLighterInstruments([]);
        return;
      }
      try {
        const items = await fetchInstruments(core, "lighter", undefined, {
          ...(force ? { force: true } : {}),
          network: lighterNetwork,
        });
        if (mountedRef.current) setLighterInstruments(items);
      } catch {
        /* keep cached catalog if temporarily unreachable */
      }
    },
    [core, lighterNetwork],
  );

  const refreshPlugins = useCallback(async () => {
    const epoch = ++pluginsReqRef.current;
    if (core.mode !== "ready") {
      setEnabledExchanges(null);
      setDeribitEnabled(false);
      setActiveByokProviders([]);
      setHlInstruments([]);
      return;
    }
    try {
      const res = await fetchDataPlugins(core);
      if (!mountedRef.current || epoch !== pluginsReqRef.current) return;
      const plugins = res.plugins ?? [];
      const isDeribitOn = plugins.some(
        (p) =>
          p.id.trim().toLowerCase() === "deribit" &&
          p.enabled &&
          p.dataFeedEnabled,
      );
      const active = plugins
        .filter(
          (p) =>
            p.category === "exchanges" &&
            p.enabled &&
            p.dataFeedEnabled &&
            isActiveTradeVenue(p.id),
        )
        .map((p) => p.id);
      const byok = plugins
        .filter(
          (p) =>
            (p.id === "birdeye" ||
              p.id === "coingecko_pro" ||
              p.id === "mobula") &&
            p.enabled &&
            p.hasApiKey,
        )
        .map((p) => p.id as "birdeye" | "coingecko_pro" | "mobula");
      setDeribitEnabled(isDeribitOn);
      setEnabledExchanges(active);
      setActiveByokProviders(byok);
      if (active.includes("hyperliquid") || Boolean(core.aiFixture)) {
        void refreshHlCatalog();
      }
      if (active.length > 0) {
        const targetVenue = active[0];
        setConfig((prev) => ({
          ...prev,
          tiles: prev.tiles.map((tile) => {
            if (
              active.includes(tile.venue) ||
              isReferenceOnlyVenue(tile.venue) ||
              tile.venue === "custom"
            ) {
              return tile;
            }
            const upper = tile.symbol.trim().toUpperCase();
            const isStaleCex =
              upper === "BTCUSDT" ||
              upper === "ETHUSDT" ||
              upper === "XBTUSD" ||
              upper === "ETHUSD";
            if (targetVenue === "solana") {
              return {
                ...tile,
                venue: "solana",
                symbol: SOL_NATIVE_MINT,
                label: "SOL",
                coinId: undefined,
                pool: undefined,
              };
            }
            return {
              ...tile,
              venue: targetVenue,
              symbol: isStaleCex ? "BTC" : tile.symbol,
              coinId: isStaleCex ? "BTC" : tile.coinId,
              priceMode: undefined,
              pool: undefined,
            };
          }),
        }));
      }
    } catch {
      if (!mountedRef.current || epoch !== pluginsReqRef.current) return;
      setEnabledExchanges([]);
    }
  }, [core, refreshHlCatalog]);

  const refreshTradingTasks = useCallback(async () => {
    if (core.mode !== "ready") {
      setTradingTasks([]);
      setPendingApprovalCount(0);
      return;
    }
    try {
      const [items, approvals] = await Promise.all([
        listUniversalTasks(core, {
          goal: "trading",
          limit: 30,
        }),
        listAgentApprovals(core, "pending", 25).catch(() => []),
      ]);
      if (mountedRef.current) {
        setTradingTasks(items);
        setPendingApprovalCount(approvals.length);
        setTasksPulseNonce((n) => n + 1);
      }
    } catch {}
  }, [core]);

  const refreshTrade = useCallback(async () => {
    if (core.mode !== "ready") return;
    const epoch = ++tradeReqRef.current;
    try {
      const [snap, accs, bts, trigs] = await Promise.all([
        getTradeState(core),
        getTradeAccounts(core),
        listTradeBots(core),
        listSolanaTriggers(core),
      ]);
      if (!mountedRef.current || epoch !== tradeReqRef.current) return;
      const filteredAccounts = accs.filter(
        (a) =>
          a.id === "paper" ||
          a.kind === "paper" ||
          a.kind === "solana" ||
          a.kind === "hardware" ||
          a.id.startsWith("@wallet:") ||
          a.venue?.toLowerCase() === "hyperliquid" ||
          a.venue?.toLowerCase() === "lighter",
      );
      const visibleAccounts = filteredAccounts.some((a) => a.id === "paper")
        ? filteredAccounts
        : [
            {
              id: "paper",
              label: "Paper",
              kind: "paper" as const,
              executionMode: "paper" as const,
            },
            ...filteredAccounts,
          ];
      setTrade(snap);
      setAccounts(visibleAccounts);
      setAccountsLoaded(true);
      setBots(bts);
      setSolanaTriggers(trigs);
      if (epoch > 1) {
        notifyPortfolioSummaryChanged();
      }
    } catch {}
  }, [core.mode, core.request]);

  // Consume deep-link handoff from #strategies, #journal, #wallets, #news, or Agent Action Cards.
  useEffect(() => {
    const consumeHandoffs = () => {
      const chartHandoff = consumeTradeChartHandoff();
      if (chartHandoff) {
        if (chartHandoff.kind === "plot_script") {
          setConfig((prev) => ({
            ...prev,
            tiles: prev.tiles.map((tile) =>
              tile.id === prev.activeTileId
                ? {
                    ...tile,
                    venue: chartHandoff.venue,
                    symbol: chartHandoff.symbol,
                    coinId:
                      tile.venue === chartHandoff.venue &&
                      tile.symbol === chartHandoff.symbol
                        ? tile.coinId
                        : undefined,
                    interval: chartHandoff.interval as Interval,
                    scriptId: chartHandoff.scriptId,
                    indicators: mergePlotStrategyIndicators(
                      tile.indicators,
                      chartHandoff.scriptId,
                    ),
                  }
                : tile,
            ),
          }));
          return;
        }
        if (chartHandoff.kind === "plot_backtest") {
          setBacktestOverlay({
            scriptId: chartHandoff.scriptId || undefined,
            scriptName: chartHandoff.scriptName || undefined,
            venue: chartHandoff.venue,
            symbol: chartHandoff.symbol,
            interval: chartHandoff.interval,
            trades: chartHandoff.trades,
          });
          setConfig((prev) => ({
            ...prev,
            tiles: prev.tiles.map((tile) =>
              tile.id === prev.activeTileId
                ? {
                    ...tile,
                    venue: chartHandoff.venue,
                    symbol: chartHandoff.symbol,
                    coinId:
                      tile.venue === chartHandoff.venue &&
                      tile.symbol === chartHandoff.symbol
                        ? tile.coinId
                        : undefined,
                    interval: chartHandoff.interval as Interval,
                    ...(chartHandoff.scriptId
                      ? {
                          scriptId: chartHandoff.scriptId,
                          indicators: mergePlotStrategyIndicators(
                            tile.indicators,
                            chartHandoff.scriptId,
                          ),
                        }
                      : {}),
                  }
                : tile,
            ),
          }));
          return;
        }
        if (chartHandoff.kind === "replay_journal") {
          const entry = chartHandoff.entry;
          const rawSym = chartHandoff.symbol || entry?.symbol || "BTC";
          const isSolMint =
            /^[1-9A-HJ-NP-Za-km-z]{32,48}$/.test(rawSym.trim()) &&
            /[a-z]/.test(rawSym.trim());
          const rawVenue = (chartHandoff.venue || entry?.venue || "")
            .trim()
            .toLowerCase();
          const normVenue =
            rawVenue &&
            rawVenue !== "paper" &&
            rawVenue !== "csv" &&
            rawVenue !== "manual"
              ? rawVenue
              : isSolMint
                ? "solana"
                : "hyperliquid";
          if (entry) {
            setJournalReplayOverlay({
              id: entry.id,
              venue: normVenue,
              symbol: rawSym,
              side: entry.side,
              entryPrice: entry.entryPrice,
              exitPrice: entry.exitPrice,
              stopPrice: entry.stopPrice,
              targetPrice: entry.targetPrice,
              pnlUsd: entry.pnlUsd,
              pnlR: entry.pnlR,
              createdAt: entry.createdAt,
              closedAt: entry.closedAt,
            });
          }
          setConfig((prev) => ({
            ...prev,
            tiles: prev.tiles.map((tile) =>
              tile.id === prev.activeTileId
                ? {
                    ...tile,
                    venue: normVenue,
                    symbol: rawSym,
                    label:
                      tile.venue === normVenue && tile.symbol === rawSym
                        ? tile.label
                        : undefined,
                    pool:
                      tile.venue === normVenue && tile.symbol === rawSym
                        ? tile.pool
                        : undefined,
                    coinId:
                      tile.venue === normVenue && tile.symbol === rawSym
                        ? tile.coinId
                        : undefined,
                  }
                : tile,
            ),
          }));
          return;
        }
        if (chartHandoff.kind === "select_account") {
          setSelectedAccountId(chartHandoff.accountId);
          setActiveHlVault(chartHandoff.vaultAddress?.trim() || "");
          return;
        }
        if (chartHandoff.kind === "open_position") {
          const rawSym = chartHandoff.symbol.trim() || "BTC";
          const rawVenue =
            chartHandoff.venue.trim().toLowerCase() || "hyperliquid";
          if (chartHandoff.accountId) {
            setSelectedAccountId(chartHandoff.accountId);
          }
          setConfig((prev) => ({
            ...prev,
            tiles: prev.tiles.map((tile) =>
              tile.id === prev.activeTileId
                ? {
                    ...tile,
                    venue: rawVenue,
                    symbol: rawSym,
                    label:
                      tile.venue === rawVenue && tile.symbol === rawSym
                        ? tile.label
                        : undefined,
                    pool:
                      tile.venue === rawVenue && tile.symbol === rawSym
                        ? tile.pool
                        : undefined,
                    coinId:
                      tile.venue === rawVenue && tile.symbol === rawSym
                        ? tile.coinId
                        : undefined,
                  }
                : tile,
            ),
          }));
          return;
        }
        if (chartHandoff.kind === "prefill_idea") {
          const rawSym = chartHandoff.symbol.trim() || "BTC";
          const rawVenue =
            chartHandoff.venue.trim().toLowerCase() || "hyperliquid";
          const tf = chartHandoff.timeframe as Interval | undefined;
          setConfig((prev) => ({
            ...prev,
            tiles: prev.tiles.map((tile) =>
              tile.id === prev.activeTileId
                ? {
                    ...tile,
                    venue: rawVenue,
                    symbol: rawSym,
                    ...(tf ? { interval: tf } : {}),
                    label:
                      tile.venue === rawVenue && tile.symbol === rawSym
                        ? tile.label
                        : undefined,
                    pool:
                      tile.venue === rawVenue && tile.symbol === rawSym
                        ? tile.pool
                        : undefined,
                    coinId:
                      tile.venue === rawVenue && tile.symbol === rawSym
                        ? tile.coinId
                        : undefined,
                  }
                : tile,
            ),
          }));
          const nonce = Date.now();
          if (
            (chartHandoff.stopPrice && chartHandoff.stopPrice > 0) ||
            (chartHandoff.targetPrice && chartHandoff.targetPrice > 0)
          ) {
            setPrefillBracket({
              side: chartHandoff.side,
              entry: chartHandoff.entryPrice ?? 0,
              stop: chartHandoff.stopPrice ?? 0,
              target: chartHandoff.targetPrice ?? 0,
              quantity: 0,
              nonce,
            });
          } else if (chartHandoff.entryPrice && chartHandoff.entryPrice > 0) {
            setPrefillPrice({
              price: chartHandoff.entryPrice,
              side: chartHandoff.side,
              nonce,
            });
          } else {
            setPrefillSide({ side: chartHandoff.side, nonce });
          }
          return;
        }
      }
      try {
        const focusRaw = sessionStorage.getItem("fased.trade.focus.v1");
        if (focusRaw) {
          sessionStorage.removeItem("fased.trade.focus.v1");
          const parsed = JSON.parse(focusRaw) as {
            venue?: string;
            symbol?: string;
            interval?: string;
          };
          if (
            parsed &&
            typeof parsed === "object" &&
            (parsed.symbol || parsed.venue)
          ) {
            setConfig((prev) => ({
              ...prev,
              tiles: prev.tiles.map((tile) =>
                tile.id === prev.activeTileId
                  ? {
                      ...tile,
                      ...(parsed.venue ? { venue: parsed.venue } : {}),
                      ...(parsed.symbol ? { symbol: parsed.symbol } : {}),
                      coinId:
                        (parsed.venue || tile.venue) === tile.venue &&
                        (parsed.symbol || tile.symbol) === tile.symbol
                          ? tile.coinId
                          : undefined,
                      label:
                        (parsed.symbol || tile.symbol) === tile.symbol
                          ? tile.label
                          : undefined,
                      pool:
                        (parsed.venue || tile.venue) === tile.venue &&
                        (parsed.symbol || tile.symbol) === tile.symbol
                          ? tile.pool
                          : undefined,
                      ...(parsed.interval &&
                      PRIMARY_CHART_INTERVALS.includes(
                        parsed.interval as Interval,
                      )
                        ? { interval: parsed.interval as Interval }
                        : {}),
                    }
                  : tile,
              ),
            }));
          }
        }
      } catch {}
      try {
        const orderRaw = sessionStorage.getItem("fased.trade.order.draft.v1");
        if (orderRaw) {
          sessionStorage.removeItem("fased.trade.order.draft.v1");
          const parsed = JSON.parse(orderRaw) as {
            venue?: string;
            symbol?: string;
            side?: "buy" | "sell";
            price?: number;
            entry?: number;
            stop?: number;
            target?: number;
            quantity?: number;
          };
          if (parsed && typeof parsed === "object") {
            if (parsed.symbol || parsed.venue) {
              setConfig((prev) => ({
                ...prev,
                tiles: prev.tiles.map((tile) =>
                  tile.id === prev.activeTileId
                    ? {
                        ...tile,
                        ...(parsed.venue ? { venue: parsed.venue } : {}),
                        ...(parsed.symbol ? { symbol: parsed.symbol } : {}),
                        coinId:
                          (parsed.venue || tile.venue) === tile.venue &&
                          (parsed.symbol || tile.symbol) === tile.symbol
                            ? tile.coinId
                            : undefined,
                        label:
                          (parsed.symbol || tile.symbol) === tile.symbol
                            ? tile.label
                            : undefined,
                        pool:
                          (parsed.venue || tile.venue) === tile.venue &&
                          (parsed.symbol || tile.symbol) === tile.symbol
                            ? tile.pool
                            : undefined,
                      }
                    : tile,
                ),
              }));
            }
            const nonce = Date.now();
            if (
              typeof parsed.entry === "number" &&
              parsed.entry > 0 &&
              typeof parsed.stop === "number" &&
              parsed.stop > 0 &&
              typeof parsed.target === "number" &&
              parsed.target > 0
            ) {
              setPrefillBracket({
                side: parsed.side === "sell" ? "sell" : "buy",
                entry: parsed.entry,
                stop: parsed.stop,
                target: parsed.target,
                quantity:
                  typeof parsed.quantity === "number" && parsed.quantity > 0
                    ? parsed.quantity
                    : 0.1,
                nonce,
              });
            } else if (typeof parsed.price === "number" && parsed.price > 0) {
              setPrefillPrice({
                price: parsed.price,
                ...(parsed.side === "buy" || parsed.side === "sell"
                  ? { side: parsed.side }
                  : {}),
                nonce,
              });
            } else if (parsed.side === "buy" || parsed.side === "sell") {
              setPrefillSide({ side: parsed.side, nonce });
            }
          }
        }
      } catch {}
      const newsHandoff = consumeTradeNewsHandoff();
      if (newsHandoff) {
        setConfig((prev) => ({
          ...prev,
          tiles: prev.tiles.map((tile) =>
            tile.id === prev.activeTileId
              ? {
                  ...tile,
                  venue: newsHandoff.venue || tile.venue,
                  symbol: newsHandoff.symbol,
                  coinId: undefined,
                  label: undefined,
                  pool: undefined,
                }
              : tile,
          ),
        }));
        if (newsHandoff.side) {
          setPrefillSide({ side: newsHandoff.side, nonce: Date.now() });
        }
        return;
      }
      const handoff = consumeTradeSolanaHandoff();
      if (!handoff) return;
      if (handoff.walletHandle) {
        setSelectedAccountId(handoff.walletHandle);
      }
      if (handoff.mint) {
        setInitialSolanaMint(handoff.mint);
      }
      if (handoff.symbol) {
        setConfig((prev) => ({
          ...prev,
          tiles: prev.tiles.map((tile) =>
            tile.id === prev.activeTileId
              ? {
                  ...tile,
                  venue: "solana",
                  symbol: handoff.symbol || tile.symbol,
                  coinId: undefined,
                  label: undefined,
                  pool: undefined,
                }
              : tile,
          ),
        }));
      }
    };
    consumeHandoffs();
    window.addEventListener("hashchange", consumeHandoffs);
    window.addEventListener(TRADE_CHART_HANDOFF_EVENT, consumeHandoffs);
    return () => {
      window.removeEventListener("hashchange", consumeHandoffs);
      window.removeEventListener(TRADE_CHART_HANDOFF_EVENT, consumeHandoffs);
    };
  }, [route]);

  // Load live balance, confirmed cost basis PnL, and swap activity ledger when a Solana wallet is selected in #trade.
  useEffect(() => {
    if (core.mode !== "ready" || !selectedAccountId.startsWith("@wallet:")) {
      setSolanaBalance(null);
      setSolanaPnL(null);
      setSolanaFills([]);
      return;
    }
    const wid = selectedAccountId.slice("@wallet:".length);
    if (!wid || wid === "all") {
      setSolanaBalance(null);
      setSolanaPnL(null);
      setSolanaFills([]);
      return;
    }
    let cancelled = false;
    void Promise.allSettled([
      fetchWalletBalance(core, wid),
      fetchWalletSolanaPnL(core, wid),
      listWalletActivity(core, wid),
    ]).then(([balRes, pnlRes, actRes]) => {
      if (cancelled) return;
      const bal = balRes.status === "fulfilled" ? balRes.value : null;
      setSolanaBalance(bal);
      setSolanaPnL(pnlRes.status === "fulfilled" ? pnlRes.value : null);
      if (actRes.status === "fulfilled") {
        const reviewById = new Map(
          (actRes.value.reviews ?? []).map((r) => [r.id, r]),
        );
        const fills = (actRes.value.ledger ?? [])
          .filter(
            (e) =>
              e.operation.toLowerCase().includes("swap") &&
              (e.state === "confirmed" || e.state === "broadcast"),
          )
          .slice(0, 50)
          .map((e) => {
            const rev = reviewById.get(e.reviewId);
            const feeLamports = Number(rev?.estimatedFeeLamports || 0);
            const solPrice = Number(bal?.solPriceUsd || 0);
            const feeUsd =
              feeLamports > 0 && solPrice > 0
                ? (feeLamports / 1e9) * solPrice
                : 0;
            return {
              id: e.id,
              time: e.createdAt,
              symbol: rev?.symbol || e.asset || "SOL",
              mint:
                rev?.mint ||
                (BASE58_MINT_RE.test(e.asset) ? e.asset : undefined),
              side: "SWAP",
              amountHuman: rev?.amountHuman || e.amountRaw,
              feeUsd,
              status: e.state,
              txSignature: e.txSignature,
            };
          });
        setSolanaFills(fills);
      } else {
        setSolanaFills([]);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [core.mode, core.request, selectedAccountId, swapMarkerRefreshNonce]);

  const refreshVenueAccountState = useCallback(
    async (acctId: string, vaultOverride?: string) => {
      if (core.mode !== "ready" || !acctId) return;
      const epoch = ++venueAcctReqRef.current;
      const vault = vaultOverride !== undefined ? vaultOverride : activeHlVault;
      try {
        const [posRes, ordRes, spotRes, balRes] = await Promise.all([
          fetchVenueAccountPositions(core, acctId, vault || undefined),
          fetchVenueAccountOpenOrders(core, acctId, vault || undefined),
          fetchVenueAccountSpotBalances(core, acctId, vault || undefined).catch(
            () => ({ balances: [], count: 0 }),
          ),
          fetchVenueAccountBalance(core, acctId, vault || undefined).catch(
            () => null,
          ),
        ]);
        if (!mountedRef.current || epoch !== venueAcctReqRef.current) return;
        setVenuePositions(posRes.positions ?? []);
        setVenueOrders(ordRes.orders ?? []);
        setHlSpotBalances(spotRes.balances ?? []);
        if (balRes?.account) {
          setVenueAccounts((prev) =>
            prev.map((a) => (a.id === acctId ? balRes.account : a)),
          );
        }
      } catch {
        if (!mountedRef.current || epoch !== venueAcctReqRef.current) return;
        setVenuePositions([]);
        setVenueOrders([]);
        setHlSpotBalances([]);
      }
    },
    [core.mode, core.request, activeHlVault],
  );

  useEffect(() => {
    setActiveHlVault("");
    setHlSubAccounts([]);
    if (
      core.mode !== "ready" ||
      !selectedVenueAccount ||
      selectedVenueAccount.accountType !== "hyperliquid_api"
    ) {
      return;
    }
    let cancelled = false;
    void fetchVenueAccountSubAccounts(core, selectedVenueAccount.id)
      .then((res) => {
        if (!cancelled) setHlSubAccounts(res.subaccounts ?? []);
      })
      .catch(() => {
        if (!cancelled) setHlSubAccounts([]);
      });
    return () => {
      cancelled = true;
    };
  }, [core.mode, core.request, selectedVenueAccount?.id]);

  // Sync active chart venue and fetch live positions/orders when selecting a connected venue or Solana wallet.
  useEffect(() => {
    if (selectedAccountId.startsWith("@wallet:")) {
      setVenuePositions([]);
      setVenueOrders([]);
      setHlSpotBalances([]);
      setVenueFills([]);
      setVenueFunding([]);
      setVenueTwapFills([]);
      setConfig((prev) => ({
        ...prev,
        tiles: prev.tiles.map((tile) => {
          if (tile.id !== prev.activeTileId || tile.venue === "solana") {
            return tile;
          }
          const isValidSol =
            tile.symbol.trim().toUpperCase() === "SOL" ||
            BASE58_MINT_RE.test(tile.symbol.trim());
          return {
            ...tile,
            venue: "solana",
            symbol: isValidSol ? tile.symbol : SOL_NATIVE_MINT,
            label: isValidSol ? tile.label || tile.symbol : "SOL",
            coinId: undefined,
            pool: undefined,
          };
        }),
      }));
      return;
    }
    if (!selectedVenueAccount) {
      setVenuePositions([]);
      setVenueOrders([]);
      setVenueOrderHistory([]);
      setHlSpotBalances([]);
      setVenueFills([]);
      setVenueFunding([]);
      setVenueTwapFills([]);
      return;
    }
    const v = selectedVenueAccount.venue.toLowerCase();
    setConfig((prev) => ({
      ...prev,
      tiles: prev.tiles.map((tile) => {
        if (tile.id !== prev.activeTileId || tile.venue === v) return tile;
        const isBase58 = BASE58_MINT_RE.test(tile.symbol.trim());
        return {
          ...tile,
          venue: v,
          symbol: isBase58 ? "BTC" : tile.symbol,
          label: isBase58 ? "BTC" : tile.label,
          priceMode: undefined,
          pool: undefined,
        };
      }),
    }));
    void refreshVenueAccountState(selectedVenueAccount.id, activeHlVault);
  }, [
    selectedAccountId,
    selectedVenueAccount?.id,
    selectedVenueAccount?.venue,
    activeHlVault,
    refreshVenueAccountState,
  ]);

  // Venue-aware auto-account switch when the active chart tile's venue changes.
  const activeTileVenue = (
    config.tiles.find((t) => t.id === config.activeTileId)?.venue || ""
  )
    .trim()
    .toLowerCase();
  const prevChartVenueRef = useRef<string>("");
  useEffect(() => {
    const curVenue = activeTileVenue;
    if (!curVenue) return;
    const prevVenue = prevChartVenueRef.current;
    prevChartVenueRef.current = curVenue;
    if (!prevVenue || prevVenue === curVenue) return;

    if (curVenue === "solana" && selectedAccountId.startsWith("venue:")) {
      const firstSol = accounts.find(
        (a) => a.id.startsWith("@wallet:") && a.id !== "@wallet:all",
      );
      setSelectedAccountId(firstSol ? firstSol.id : "paper");
    } else if (
      (curVenue === "hyperliquid" || curVenue === "lighter") &&
      selectedAccountId.startsWith("@wallet:")
    ) {
      const firstVenueAcct = accounts.find(
        (a) =>
          a.id.startsWith("venue:") &&
          a.venue?.trim().toLowerCase() === curVenue,
      );
      setSelectedAccountId(firstVenueAcct ? firstVenueAcct.id : "paper");
    } else if (
      isReferenceOnlyVenue(curVenue) &&
      selectedAccountId !== "paper"
    ) {
      setSelectedAccountId("paper");
    }
  }, [activeTileVenue, accounts, selectedAccountId]);

  // When switching into a Hyperliquid Testnet or Lighter Testnet API wallet,
  // automatically align the active chart tile's venue so Testnet tickers & feeds match.
  const prevAccountIdForVenueRef = useRef<string>(selectedAccountId);
  useEffect(() => {
    const prevAcct = prevAccountIdForVenueRef.current;
    prevAccountIdForVenueRef.current = selectedAccountId;
    if (!prevAcct || prevAcct === selectedAccountId) return;
    if (
      !selectedVenueAccount ||
      selectedVenueAccount.network?.trim().toLowerCase() !== "testnet"
    ) {
      return;
    }
    const targetVenue = selectedVenueAccount.venue?.trim().toLowerCase();
    if (targetVenue !== "hyperliquid" && targetVenue !== "lighter") return;
    setConfig((prev) => {
      const tile =
        prev.tiles.find((tItem) => tItem.id === prev.activeTileId) ??
        prev.tiles[0];
      if (!tile || tile.venue.trim().toLowerCase() === targetVenue) return prev;
      const cleanSym =
        tile.venue.trim().toLowerCase() === "solana" ||
        tile.symbol.includes(":") ||
        tile.symbol.length > 16
          ? "BTC"
          : tile.symbol.replace(/-USD(C|T)?$/i, "").toUpperCase() || "BTC";
      return {
        ...prev,
        tiles: prev.tiles.map((tItem) =>
          tItem.id === tile.id
            ? {
                ...tItem,
                venue: targetVenue,
                symbol: cleanSym,
                coinId: undefined,
                label: cleanSym,
                pool: undefined,
                priceMode: undefined,
              }
            : tItem,
        ),
      };
    });
  }, [selectedAccountId, selectedVenueAccount]);

  useEffect(() => {
    saveRightDockState(rightDock);
  }, [rightDock]);

  useEffect(() => {
    if (route === "trade/intel") {
      setRightDock({ tab: "intel", open: true });
    }
  }, [route]);

  const openRightDockTab = useCallback((tab: RightDockTab) => {
    setRightDock({ tab, open: true });
  }, []);

  const toggleRightDockTab = useCallback((tab: RightDockTab) => {
    setRightDock((prev) =>
      prev.open && prev.tab === tab
        ? { ...prev, open: false }
        : { tab, open: true },
    );
  }, []);

  const refreshVenueHistoryTabs = useCallback(
    async (acctId: string, dockTab: BottomDockTab, vault?: string) => {
      if (core.mode !== "ready" || !acctId) return;
      try {
        if (dockTab === "history") {
          const res = await fetchVenueAccountOrderHistory(
            core,
            acctId,
            vault || undefined,
          );
          if (mountedRef.current) setVenueOrderHistory(res.orders ?? []);
        } else if (dockTab === "fills") {
          const res = await fetchVenueAccountFills(
            core,
            acctId,
            vault || undefined,
          );
          if (mountedRef.current) setVenueFills(res.fills ?? []);
        } else if (dockTab === "funding") {
          const res = await fetchVenueAccountFunding(
            core,
            acctId,
            vault || undefined,
          );
          if (mountedRef.current) setVenueFunding(res.funding ?? []);
        } else if (dockTab === "twap") {
          const [fillsRes, statesRes] = await Promise.all([
            fetchVenueAccountTwapSliceFills(core, acctId, vault || undefined),
            fetchVenueAccountTwapStates(core, acctId, vault || undefined).catch(
              () => ({ twaps: [] as HyperliquidTwapState[], count: 0 }),
            ),
          ]);
          if (mountedRef.current) {
            setVenueTwapFills(fillsRes.fills ?? []);
            if (statesRes.twaps.length > 0) {
              setVenueTwapStates(statesRes.twaps);
            }
          }
        }
      } catch {
        /* keep latest cached venue history if transient network error */
      }
    },
    [core],
  );

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !selectedVenueAccount ||
      (activeBottomDockTab !== "history" &&
        activeBottomDockTab !== "fills" &&
        activeBottomDockTab !== "funding" &&
        activeBottomDockTab !== "twap")
    ) {
      return;
    }
    void refreshVenueHistoryTabs(
      selectedVenueAccount.id,
      activeBottomDockTab,
      activeHlVault,
    );
  }, [
    core.mode,
    selectedVenueAccount?.id,
    activeHlVault,
    activeBottomDockTab,
    refreshVenueHistoryTabs,
  ]);

  useEffect(() => {
    if (core.mode === "ready") {
      void refreshHlCatalog();
    }
  }, [core.mode, hlNetwork, refreshHlCatalog]);

  // Seed Hyperliquid mids via REST + subscribe to live coalesced allMids WS stream
  // so Top Bar, Chart, Order Ticket, Positions, Watchlist, and Market Picker stay 100% synced.
  useEffect(() => {
    if (core.mode !== "ready") return;
    let alive = true;
    const ctrl = new AbortController();
    void fetchAllMids(
      core,
      {
        venue: "hyperliquid",
        network: hlNetwork,
      },
      ctrl.signal,
    )
      .then((res) => {
        if (!alive || !res?.mids) return;
        livePriceStore.applyAllMids(
          "hyperliquid",
          res.mids,
          res.timestamp,
          hlNetwork,
        );
      })
      .catch(() => {});

    if (!streamClient) {
      return () => {
        alive = false;
        ctrl.abort();
      };
    }
    const topic = buildAllMidsTopic(hlNetwork);
    const unsub = streamClient.subscribe(topic, (frame) => {
      const payload = frame.payload as
        { mids?: Record<string, number>; timestamp?: number } | undefined;
      if (payload?.mids) {
        livePriceStore.applyAllMids(
          "hyperliquid",
          payload.mids,
          payload.timestamp,
          hlNetwork,
        );
      }
    });
    return () => {
      alive = false;
      ctrl.abort();
      unsub();
    };
  }, [core.mode, core.request, hlNetwork, streamClient]);

  // Seed Lighter mids via REST + subscribe to live market_stats/all WS stream
  // whenever Lighter is enabled or active so Watchlist, Top Bar, Chart & Ticket stay synced.
  const lighterAllMidsWanted =
    Boolean(enabledExchanges?.includes("lighter")) ||
    selectedVenueAccount?.accountType === "lighter_api" ||
    config.tiles.some((t) => t.venue.trim().toLowerCase() === "lighter");
  useEffect(() => {
    if (core.mode === "ready" && lighterAllMidsWanted) {
      void refreshLighterCatalog();
    }
  }, [core.mode, lighterAllMidsWanted, lighterNetwork, refreshLighterCatalog]);
  useEffect(() => {
    if (core.mode !== "ready" || !lighterAllMidsWanted) return;
    let alive = true;
    const ctrl = new AbortController();
    void fetchAllMids(
      core,
      {
        venue: "lighter",
        network: lighterNetwork,
      },
      ctrl.signal,
    )
      .then((res) => {
        if (!alive || !res?.mids) return;
        livePriceStore.applyAllMids(
          "lighter",
          res.mids,
          res.timestamp,
          lighterNetwork,
        );
      })
      .catch(() => {});

    if (!streamClient) {
      return () => {
        alive = false;
        ctrl.abort();
      };
    }
    const topic = buildAllMidsTopic(lighterNetwork, "lighter");
    const unsub = streamClient.subscribe(topic, (frame) => {
      const payload = frame.payload as
        { mids?: Record<string, number>; timestamp?: number } | undefined;
      if (payload?.mids) {
        livePriceStore.applyAllMids(
          "lighter",
          payload.mids,
          payload.timestamp,
          lighterNetwork,
        );
      }
    });
    return () => {
      alive = false;
      ctrl.abort();
      unsub();
    };
  }, [
    core.mode,
    core.request,
    lighterAllMidsWanted,
    lighterNetwork,
    streamClient,
  ]);

  // Seed Binance mids via REST + subscribe to live !miniTicker@arr WS stream
  // whenever Binance is enabled or active so Binance Market Picker, Watchlist & Chart stay live.
  const binanceAllMidsWanted =
    Boolean(enabledExchanges?.includes("binance")) ||
    config.tiles.some((t) => t.venue.trim().toLowerCase() === "binance");
  useEffect(() => {
    if (core.mode !== "ready" || !binanceAllMidsWanted) return;
    let alive = true;
    const ctrl = new AbortController();
    void fetchAllMids(
      core,
      { venue: "binance", network: "mainnet" },
      ctrl.signal,
    )
      .then((res) => {
        if (!alive || !res?.mids) return;
        livePriceStore.applyAllMids("binance", res.mids, res.timestamp);
      })
      .catch(() => {});

    if (!streamClient) {
      return () => {
        alive = false;
        ctrl.abort();
      };
    }
    const unsub = streamClient.subscribe(
      buildAllMidsTopic("mainnet", "binance"),
      (frame) => {
        const payload = frame.payload as
          { mids?: Record<string, number>; timestamp?: number } | undefined;
        if (payload?.mids) {
          livePriceStore.applyAllMids(
            "binance",
            payload.mids,
            payload.timestamp,
          );
        }
      },
    );
    return () => {
      alive = false;
      ctrl.abort();
      unsub();
    };
  }, [core.mode, core.request, binanceAllMidsWanted, streamClient]);

  useEffect(() => {
    if (optimisticOrders.length === 0) return;
    const timer = window.setInterval(() => {
      const cutoff = Date.now() - 10_000;
      setOptimisticOrders((prev) => {
        const next = prev.filter((o) => o.createdAt > cutoff);
        return next.length === prev.length ? prev : next;
      });
    }, 2500);
    return () => window.clearInterval(timer);
  }, [optimisticOrders.length]);

  useEffect(() => {
    if (
      !streamClient ||
      core.mode !== "ready" ||
      !selectedVenueAccount ||
      selectedVenueAccount.accountType !== "hyperliquid_api"
    ) {
      return;
    }
    const acctId = selectedVenueAccount.id;
    const topic = buildHyperliquidUserTopic(acctId, activeHlVault || undefined);
    let fallbackTimer: number | undefined;
    const parseTwapPairs = (raw: unknown): HyperliquidTwapState[] | null => {
      const pairs = Array.isArray(raw)
        ? raw
        : raw &&
            typeof raw === "object" &&
            Array.isArray((raw as { states?: unknown }).states)
          ? (raw as { states: unknown[] }).states
          : null;
      if (!pairs) return null;
      const out: HyperliquidTwapState[] = [];
      for (const pair of pairs) {
        if (!Array.isArray(pair) || pair.length < 2) continue;
        const twapId = Number(pair[0]);
        const st = pair[1] as Record<string, unknown> | null;
        if (!Number.isFinite(twapId) || twapId <= 0 || !st) continue;
        const coin = String(st.coin ?? "").trim();
        if (!coin) continue;
        out.push({
          twapId,
          coin,
          user: st.user ? String(st.user) : undefined,
          side: String(st.side ?? ""),
          size: String(st.sz ?? st.size ?? "0"),
          executedSize: String(st.executedSz ?? st.executedSize ?? "0"),
          executedNtl: st.executedNtl ? String(st.executedNtl) : undefined,
          minutes: Number(st.minutes ?? 0),
          reduceOnly: Boolean(st.reduceOnly),
          randomize: Boolean(st.randomize),
          timestamp: Number(st.timestamp ?? Date.now()),
        });
      }
      return out;
    };

    const unsub = streamClient.subscribe(topic, (env) => {
      const envelope = env as {
        event?: string;
        payload?: { channel?: string; data?: unknown };
      };
      const ch = envelope?.event || envelope?.payload?.channel || "";
      const data = envelope?.payload?.data as
        Record<string, unknown> | undefined;

      // Consume webData2 & twapStates directly in RAM — zero REST storms!
      if (ch === "webData2" && data && typeof data === "object") {
        const chState = data.clearinghouseState as
          | {
              marginSummary?: {
                accountValue?: string;
                totalMarginUsed?: string;
                totalNtlPos?: string;
                totalRawUsd?: string;
              };
              crossMaintenanceMarginUsed?: string;
              withdrawable?: string;
              assetPositions?: Array<{
                position?: {
                  coin?: string;
                  szi?: string;
                  entryPx?: string;
                  positionValue?: string;
                  unrealizedPnl?: string;
                  returnOnEquity?: string;
                  liquidationPx?: string;
                  marginUsed?: string;
                  maxLeverage?: number;
                  leverage?: { type?: string; value?: number };
                  cumFunding?: { allTime?: string; sinceOpen?: string };
                };
              }>;
            }
          | undefined;
        if (chState) {
          const acctVal = Number(chState.marginSummary?.accountValue);
          const marginUsed = Number(chState.marginSummary?.totalMarginUsed);
          const withdrawable = Number(chState.withdrawable);
          const totalNtl = Number(chState.marginSummary?.totalNtlPos);
          const totalRaw = Number(chState.marginSummary?.totalRawUsd);
          const maintMargin = Number(chState.crossMaintenanceMarginUsed);
          if (Number.isFinite(acctVal)) {
            setVenueAccounts((prev) =>
              prev.map((a) =>
                a.id !== acctId
                  ? a
                  : {
                      ...a,
                      accountValueUsd: acctVal,
                      withdrawableUsd: Number.isFinite(withdrawable)
                        ? withdrawable
                        : a.withdrawableUsd,
                      marginUsedUsd: Number.isFinite(marginUsed)
                        ? marginUsed
                        : a.marginUsedUsd,
                      totalNtlPosUsd: Number.isFinite(totalNtl)
                        ? totalNtl
                        : a.totalNtlPosUsd,
                      totalRawUsd: Number.isFinite(totalRaw)
                        ? totalRaw
                        : a.totalRawUsd,
                      crossMaintenanceMarginUsedUsd: Number.isFinite(
                        maintMargin,
                      )
                        ? maintMargin
                        : a.crossMaintenanceMarginUsedUsd,
                    },
              ),
            );
          }
          if (Array.isArray(chState.assetPositions)) {
            const corePositions: VenuePosition[] = [];
            for (const ap of chState.assetPositions) {
              const p = ap?.position;
              if (!p?.coin) continue;
              const rawSz = Number(p.szi ?? 0);
              if (!Number.isFinite(rawSz) || rawSz === 0) continue;
              const sz = Math.abs(rawSz);
              const posVal = Number(p.positionValue ?? 0);
              corePositions.push({
                venue: "hyperliquid",
                symbol: p.coin,
                side: rawSz > 0 ? "long" : "short",
                quantity: sz,
                entryPrice: Number(p.entryPx ?? 0),
                markPrice: posVal > 0 && sz > 0 ? posVal / sz : 0,
                liquidationPrice: Number(p.liquidationPx ?? 0) || undefined,
                unrealizedPnl: Number(p.unrealizedPnl ?? 0),
                leverage: Number(p.leverage?.value ?? 0) || undefined,
                maxLeverage: Number(p.maxLeverage ?? 0) || undefined,
                marginMode: p.leverage?.type || undefined,
                marginUsed: Number(p.marginUsed ?? 0) || undefined,
                returnOnEquity: Number(p.returnOnEquity ?? 0) || undefined,
                cumFundingSinceOpen:
                  Number(p.cumFunding?.sinceOpen ?? 0) || undefined,
                cumFundingAllTime:
                  Number(p.cumFunding?.allTime ?? 0) || undefined,
              });
            }
            setVenuePositions((prev) => {
              const hip3Prev = prev.filter((p) => p.symbol.includes(":"));
              return [...corePositions, ...hip3Prev];
            });
          }
        }
        if (Array.isArray(data.openOrders)) {
          const coreOrders: VenueOpenOrder[] = (
            data.openOrders as Array<Record<string, unknown>>
          )
            .filter((o) => o && typeof o.coin === "string")
            .map((o) => ({
              venue: "hyperliquid",
              orderId: String(o.oid ?? ""),
              clientOrderId: o.cloid ? String(o.cloid) : undefined,
              symbol: String(o.coin ?? ""),
              side: String(o.side ?? "").toUpperCase() === "B" ? "buy" : "sell",
              orderType: String(o.orderType ?? "Limit"),
              timeInForce: o.tif ? String(o.tif) : undefined,
              reduceOnly: Boolean(o.reduceOnly),
              price: Number(o.limitPx ?? 0),
              quantity: Number(o.sz ?? 0),
              origSize: Number(o.origSz ?? o.sz ?? 0),
              isTrigger: Boolean(o.isTrigger),
              triggerPrice: Number(o.triggerPx ?? 0) || undefined,
              triggerCondition: o.triggerCondition
                ? String(o.triggerCondition)
                : undefined,
              isPositionTpsl: Boolean(o.isPositionTpsl),
              status: "open",
              createdAt: Number(o.timestamp ?? 0) || undefined,
            }));
          setVenueOrders((prev) => {
            const hip3Prev = prev.filter((o) => o.symbol.includes(":"));
            return [...coreOrders, ...hip3Prev];
          });
          setOptimisticOrders([]);
        }
        const spotState = data.spotState as
          { balances?: HyperliquidSpotBalance[] } | undefined;
        if (spotState && Array.isArray(spotState.balances)) {
          setHlSpotBalances(spotState.balances);
        }
        if (data.twapStates !== undefined) {
          const parsedTwaps = parseTwapPairs(data.twapStates);
          if (parsedTwaps) setVenueTwapStates(parsedTwaps);
        }
        return;
      }

      if (ch === "twapStates") {
        const parsedTwaps = parseTwapPairs(data);
        if (parsedTwaps) setVenueTwapStates(parsedTwaps);
        return;
      }

      if (ch === "orderUpdates" || ch === "userEvents") {
        setOptimisticOrders([]);
        if (fallbackTimer !== undefined) window.clearTimeout(fallbackTimer);
        fallbackTimer = window.setTimeout(() => {
          fallbackTimer = undefined;
          void refreshVenueAccountState(acctId, activeHlVault);
        }, 1500);
      }
    });
    return () => {
      if (fallbackTimer !== undefined) window.clearTimeout(fallbackTimer);
      unsub();
    };
  }, [
    streamClient,
    core.mode,
    selectedVenueAccount?.id,
    selectedVenueAccount?.accountType,
    activeHlVault,
    refreshVenueAccountState,
  ]);

  useEffect(() => {
    setHlDmsExpiresAtMs(0);
    setVenueTwapStates([]);
  }, [selectedVenueAccount?.id, activeHlVault]);

  useEffect(() => {
    if (
      !streamClient ||
      core.mode !== "ready" ||
      !selectedVenueAccount ||
      selectedVenueAccount.accountType !== "lighter_api"
    ) {
      return;
    }
    const acctId = selectedVenueAccount.id;
    const topic = buildLighterUserTopic(acctId);
    let syncTimer: number | undefined;
    const unsub = streamClient.subscribe(topic, (env) => {
      const payload = (
        env as {
          payload?: {
            kind?: string;
            collateral?: number;
            available?: number;
            positions?: Array<{
              symbol?: string;
              sign?: number;
              position?: number;
              avgEntryPrice?: number;
              positionValue?: number;
              unrealizedPnl?: number;
              liquidationPrice?: number;
              initialMarginFraction?: number;
              marginMode?: number;
              allocatedMargin?: number;
            }>;
          };
        }
      )?.payload;
      if (!payload) return;
      if (
        (payload.kind === "account" || payload.kind === "positions") &&
        Array.isArray(payload.positions)
      ) {
        const nextPos: VenuePosition[] = payload.positions
          .filter((p) => (p.position ?? 0) > 0 && Boolean(p.symbol))
          .map((p) => {
            const sz = Math.abs(p.position ?? 0);
            const posVal = Math.abs(p.positionValue ?? 0);
            const entry = p.avgEntryPrice ?? 0;
            const imf = p.initialMarginFraction ?? 0;
            const lev =
              imf > 100
                ? Math.max(1, Math.round(10000 / imf))
                : imf > 0
                  ? Math.max(1, Math.round(100 / imf))
                  : 1;
            const marginUsed =
              (p.allocatedMargin ?? 0) > 0
                ? p.allocatedMargin!
                : posVal > 0
                  ? posVal / lev
                  : 0;
            const uPnl = p.unrealizedPnl ?? 0;
            return {
              venue: "lighter",
              symbol: p.symbol!,
              side: (p.sign ?? 1) < 0 ? "short" : "long",
              quantity: sz,
              entryPrice: entry,
              markPrice: sz > 0 && posVal > 0 ? posVal / sz : entry,
              liquidationPrice: p.liquidationPrice ?? 0,
              unrealizedPnl: uPnl,
              leverage: lev,
              marginMode: p.marginMode === 1 ? "isolated" : "cross",
              marginUsed,
              returnOnEquity: marginUsed > 0 ? uPnl / marginUsed : 0,
            };
          });
        setVenuePositions(nextPos);
        if ((payload.collateral ?? 0) > 0 || (payload.available ?? 0) > 0) {
          setVenueAccounts((prev) =>
            prev.map((a) =>
              a.id === acctId
                ? {
                    ...a,
                    ...(payload.collateral && payload.collateral > 0
                      ? { accountValueUsd: payload.collateral }
                      : {}),
                    ...(payload.available && payload.available > 0
                      ? { withdrawableUsd: payload.available }
                      : {}),
                    openPositions: nextPos.length,
                  }
                : a,
            ),
          );
        }
      }
      if (payload.kind === "orders" || payload.kind === "trades") {
        if (syncTimer) window.clearTimeout(syncTimer);
        syncTimer = window.setTimeout(() => {
          void refreshVenueAccountState(acctId);
          void refreshVenueHistoryTabs(acctId, activeBottomDockTab);
        }, 350);
      }
    });
    return () => {
      if (syncTimer) window.clearTimeout(syncTimer);
      unsub();
    };
  }, [
    activeBottomDockTab,
    core.mode,
    refreshVenueAccountState,
    refreshVenueHistoryTabs,
    selectedVenueAccount?.accountType,
    selectedVenueAccount?.id,
    streamClient,
  ]);

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !selectedVenueAccount ||
      (selectedVenueAccount.accountType !== "hyperliquid_api" &&
        selectedVenueAccount.accountType !== "lighter_api") ||
      hlDmsExpiresAtMs <= 0
    ) {
      return;
    }
    const acctId = selectedVenueAccount.id;
    let renewing = false;
    const timer = window.setInterval(() => {
      if (renewing) return;
      const remaining = hlDmsExpiresAtMs - Date.now();
      if (remaining <= 60_000) {
        renewing = true;
        const nextExpiry = Date.now() + 300_000;
        void scheduleHyperliquidCancel(
          core,
          acctId,
          nextExpiry,
          activeHlVault || undefined,
        )
          .then(() => {
            if (mountedRef.current) setHlDmsExpiresAtMs(nextExpiry);
          })
          .catch(() => {
            /* retry on next heartbeat tick */
          })
          .finally(() => {
            renewing = false;
          });
      }
    }, 15_000);
    return () => window.clearInterval(timer);
  }, [
    core,
    selectedVenueAccount?.id,
    selectedVenueAccount?.accountType,
    activeHlVault,
    hlDmsExpiresAtMs,
  ]);

  useEffect(() => {
    void refreshPlugins();
    const onPluginsChanged = () => {
      void refreshPlugins();
      void refreshTrade();
    };
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    return () =>
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
  }, [refreshPlugins, refreshTrade]);

  useEffect(() => {
    if (core.mode !== "ready") {
      setLabScripts([]);
      setTrade(null);
      setCustomFeeds([]);
      return;
    }
    let cancelled = false;
    void listLabScripts(core)
      .then((res) => {
        if (cancelled) return;
        const nextScripts = res.scripts ?? [];
        setLabScripts(nextScripts);
        if (nextScripts.length === 0) return;
        const valid = new Set(nextScripts.map((s) => s.id));
        setConfig((prev) => {
          let changed = false;
          const nextTiles = prev.tiles.map((tile) => {
            const nextScriptId =
              tile.scriptId && !valid.has(tile.scriptId)
                ? undefined
                : tile.scriptId;
            const nextIndicators = tile.indicators?.filter((ind) =>
              valid.has(ind.scriptId),
            );
            const scriptRemoved = nextScriptId !== tile.scriptId;
            const indicatorsRemoved =
              nextIndicators && tile.indicators
                ? nextIndicators.length !== tile.indicators.length
                : false;
            if (!scriptRemoved && !indicatorsRemoved) return tile;
            changed = true;
            return {
              ...tile,
              scriptId: nextScriptId,
              indicators: nextIndicators,
            };
          });
          return changed ? { ...prev, tiles: nextTiles } : prev;
        });
        setBacktestOverlay((prev) =>
          prev?.scriptId && !valid.has(prev.scriptId) ? null : prev,
        );
      })
      .catch(() => {});
    void listWallets(core)
      .then((res) => {
        if (!cancelled) {
          setPasskeyEnabled(Boolean(res.security?.passkeyEnabled));
          setSolanaWallets(res.wallets ?? []);
        }
      })
      .catch(() => {});
    void listVenueAccounts(core)
      .then((res) => {
        if (!cancelled) {
          setVenueAccounts(
            (res.accounts ?? []).filter((a) => {
              const v = a.venue.toLowerCase();
              return v === "hyperliquid" || v === "lighter";
            }),
          );
        }
      })
      .catch(() => {});
    const loadMainnetStatus = () => {
      void fetchMainnetLiveStatus(core)
        .then((res) => {
          if (!cancelled) {
            setMainnetLiveEnabled(Boolean(res.mainnetLiveEnabled));
            setMainnetLiveForbidden(Boolean(res.mainnetLiveForbidden));
          }
        })
        .catch(() => {});
    };
    loadMainnetStatus();
    window.addEventListener("fased:mainnet-live-changed", loadMainnetStatus);
    void refreshTrade();
    void refreshTradingTasks();
    void fetchCustomFeeds(core)
      .then((feeds) => {
        if (!cancelled) setCustomFeeds(feeds ?? []);
      })
      .catch(() => {});
    void fetchDrawings(core)
      .then((serverDrawings) => {
        if (cancelled) return;
        setConfig((prev) => {
          const grouped: Record<string, ChartDrawing[]> = {};
          const serverIds = new Set<string>();
          for (const d of serverDrawings) {
            serverIds.add(d.id);
            const ovKey = symbolOverlayKey(
              d.venue || "hyperliquid",
              d.symbol || "BTC",
            );
            grouped[ovKey] = [...(grouped[ovKey] ?? []), d].slice(-32);
          }
          const merged: Record<string, ChartDrawing[]> = { ...grouped };
          for (const [k, list] of Object.entries(prev.drawingsBySymbol ?? {})) {
            const localOnly = list.filter(
              (d) => !serverIds.has(d.id) && d.venue === undefined,
            );
            if (localOnly.length > 0) {
              merged[k] = [...localOnly, ...(merged[k] ?? [])].slice(-32);
            }
          }
          return { ...prev, drawingsBySymbol: merged };
        });
      })
      .catch(() => {});
    return () => {
      cancelled = true;
      window.removeEventListener(
        "fased:mainnet-live-changed",
        loadMainnetStatus,
      );
    };
  }, [core.mode, core.request, refreshTrade, refreshNonce]);

  useEffect(() => {
    if (!streamClient || core.mode !== "ready") return;
    let timer: number | undefined;
    const triggerTradeRefresh = () => {
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        void refreshTrade();
        void refreshTradingTasks();
        if (selectedVenueAccount?.id) {
          void refreshVenueAccountState(selectedVenueAccount.id);
        }
      }, 150);
    };
    const unsubTasks = streamClient.subscribe("tasks", () => {
      void refreshTradingTasks();
    });
    const unsubAuto = streamClient.subscribe("automation", (msg) => {
      void refreshTradingTasks();
      const payload = msg.payload as
        { type?: string; trigger?: EventTrigger } | undefined;
      if (!payload?.trigger) return;
      const tr = payload.trigger;
      const linkedDrawId =
        tr.condition?.drawingId ||
        (tr.id.startsWith("alert-") ? tr.id.slice(6) : "");
      if (payload.type === "trigger_deleted") {
        if (!linkedDrawId) return;
        setConfig((prev) => {
          const curMap = prev.drawingsBySymbol ?? {};
          let changed = false;
          const nextMap: Record<string, ChartDrawing[]> = {};
          for (const [k, list] of Object.entries(curMap)) {
            const filtered = list.filter((d) => d.id !== linkedDrawId);
            if (filtered.length !== list.length) changed = true;
            if (filtered.length > 0) nextMap[k] = filtered;
          }
          if (!changed) return prev;
          return {
            ...prev,
            drawingsBySymbol: nextMap,
            tiles: prev.tiles.map((item) => ({
              ...item,
              drawings: item.drawings.filter((d) => d.id !== linkedDrawId),
            })),
          };
        });
        return;
      }
      if (
        (payload.type === "trigger_updated" ||
          payload.type === "trigger_fired") &&
        tr.kind === "price" &&
        linkedDrawId &&
        tr.condition?.venue &&
        tr.condition?.symbol &&
        typeof tr.condition.threshold === "number" &&
        tr.condition.threshold > 0
      ) {
        const ovKey = symbolOverlayKey(tr.condition.venue, tr.condition.symbol);
        const price = tr.condition.threshold;
        const label = tr.enabled
          ? `ALERT ${formatMarketPrice(price)}`
          : `FIRED ${formatMarketPrice(price)}`;
        setConfig((prev) => {
          const curMap = prev.drawingsBySymbol ?? {};
          const list = curMap[ovKey] ?? [];
          const exists = list.some((d) => d.id === linkedDrawId);
          const nextList = exists
            ? list.map((d) =>
                d.id === linkedDrawId
                  ? { ...d, p1: { ...d.p1, price }, label }
                  : d,
              )
            : [
                ...list,
                {
                  id: linkedDrawId,
                  venue: tr.condition.venue,
                  symbol: tr.condition.symbol,
                  interval: tr.condition.interval || "1h",
                  kind: "alert_line" as const,
                  p1: { time: Math.floor(Date.now() / 1000), price },
                  label,
                },
              ].slice(-32);
          return {
            ...prev,
            drawingsBySymbol: { ...curMap, [ovKey]: nextList },
          };
        });
      }
    });
    const onVis = () => {
      if (document.hidden) {
        hiddenAtRef.current = Date.now();
        return;
      }
      const wasHiddenLong =
        hiddenAtRef.current !== null &&
        Date.now() - hiddenAtRef.current > 30_000;
      hiddenAtRef.current = null;
      if (wasHiddenLong) {
        triggerTradeRefresh();
      }
    };
    document.addEventListener("visibilitychange", onVis);
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVis);
      unsubTasks();
      unsubAuto();
    };
  }, [
    streamClient,
    core.mode,
    refreshTrade,
    refreshTradingTasks,
    refreshVenueAccountState,
    selectedVenueAccount?.id,
  ]);

  useEffect(() => {
    if (core.mode !== "ready" || !showEvents) return;
    let cancelled = false;
    let intelEpoch = 0;
    const loadIntel = () => {
      const epoch = ++intelEpoch;
      void fetchIntelEvents(core, { limit: 40 })
        .then((res) => {
          if (!cancelled && epoch === intelEpoch) {
            setIntelEvents(res.events ?? []);
          }
        })
        .catch(() => {});
    };
    loadIntel();
    let timer: number | undefined;
    const unsub = streamClient?.subscribe("intel", (frame) => {
      if (typeof document !== "undefined" && document.hidden) {
        intelDirtyRef.current = true;
        return;
      }
      if (
        frame.event === "event" ||
        frame.event === "sync_complete" ||
        frame.event === "prediction"
      ) {
        if (timer !== undefined) window.clearTimeout(timer);
        timer = window.setTimeout(() => {
          timer = undefined;
          loadIntel();
        }, 400);
      }
    });
    const onVis = () => {
      if (!document.hidden && intelDirtyRef.current) {
        intelDirtyRef.current = false;
        loadIntel();
      }
    };
    document.addEventListener("visibilitychange", onVis);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVis);
      unsub?.();
    };
  }, [core.mode, core.request, showEvents, streamClient]);

  useEffect(() => {
    if (skipNextWsSaveRef.current) {
      skipNextWsSaveRef.current = false;
      return;
    }
    saveTradeWorkspaceStore(wsStore);
  }, [wsStore]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onHash = () => {
      setHashState(window.location.hash);
      const wsId = resolveWorkspaceFromHash(window.location.hash);
      if (wsId) {
        setWsStore((prev) => selectTradeWorkspace(prev, wsId));
      }
    };
    const onStorage = (e: StorageEvent) => {
      if (e.key === TRADE_WORKSPACES_STORAGE_KEY && e.newValue) {
        skipNextWsSaveRef.current = true;
        setWsStore((prev) => {
          const loaded = loadTradeWorkspaceStore(
            window.localStorage,
            window.location.hash,
          );
          const preserveActive = loaded.workspaces.some(
            (w) => w.id === prev.activeWorkspaceId,
          );
          return preserveActive
            ? { ...loaded, activeWorkspaceId: prev.activeWorkspaceId }
            : loaded;
        });
      }
    };
    window.addEventListener("hashchange", onHash);
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener("hashchange", onHash);
      window.removeEventListener("storage", onStorage);
    };
  }, []);

  useEffect(() => {
    const bus = createTradeBroadcastBus((msg) => {
      if (msg.type === "link_symbol") {
        const curGroup = configRef.current.linkGroup ?? "none";
        if (curGroup === "none" || curGroup !== msg.group) return;
        suppressBroadcastRef.current = true;
        setConfig((prev) => ({
          ...prev,
          tiles: prev.tiles.map((tile) => {
            const shouldUpdate =
              tile.id === prev.activeTileId || Boolean(prev.syncSymbol);
            if (!shouldUpdate) return tile;
            return {
              ...tile,
              venue: msg.venue,
              symbol: msg.symbol,
              coinId: msg.coinId,
              label: msg.label,
              ...(msg.interval &&
              (tile.id === prev.activeTileId || prev.syncInterval)
                ? { interval: msg.interval }
                : {}),
              ...(msg.venue !== "solana" ? { priceMode: undefined } : {}),
            };
          }),
        }));
        queueMicrotask(() => {
          suppressBroadcastRef.current = false;
        });
        return;
      }
      if (msg.type === "refresh_orders") {
        void refreshTrade();
        if (selectedVenueAccount?.id) {
          void refreshVenueAccountState(selectedVenueAccount.id);
        }
        return;
      }
      if (msg.type === "pick_price") {
        openRightDockTab("trade");
        setPrefillPrice({
          price: msg.price,
          side: msg.side,
          nonce: Date.now(),
        });
      }
    });
    broadcastBusRef.current = bus;
    return () => {
      broadcastBusRef.current = null;
      bus.close();
    };
  }, [
    refreshTrade,
    refreshVenueAccountState,
    selectedVenueAccount?.id,
    setConfig,
  ]);

  const visibleCount = layoutTileCount(config.layout);
  const visibleTiles = useMemo(
    () => config.tiles.slice(0, visibleCount),
    [config.tiles, visibleCount],
  );
  const activeTile = useMemo(
    () =>
      visibleTiles.find((item) => item.id === config.activeTileId) ??
      visibleTiles[0],
    [visibleTiles, config.activeTileId],
  );

  function setLayout(layout: TradeLayoutMode) {
    setConfig((prev) => {
      const nextTiles = ensureTilesForLayout(prev.tiles, layout);
      const count = layoutTileCount(layout);
      const activeStillVisible = nextTiles
        .slice(0, count)
        .some((x) => x.id === prev.activeTileId);
      return {
        ...prev,
        layout,
        tiles: nextTiles,
        activeTileId: activeStillVisible ? prev.activeTileId : nextTiles[0].id,
      };
    });
  }

  function updateTile(updated: ChartTileConfig) {
    const cur = configRef.current;
    const prevTile = cur.tiles.find((item) => item.id === updated.id);
    if (
      !suppressBroadcastRef.current &&
      cur.linkGroup &&
      cur.linkGroup !== "none" &&
      updated.id === cur.activeTileId &&
      prevTile &&
      (updated.venue !== prevTile.venue ||
        updated.symbol !== prevTile.symbol ||
        updated.interval !== prevTile.interval)
    ) {
      broadcastBusRef.current?.post({
        type: "link_symbol",
        group: cur.linkGroup,
        venue: updated.venue,
        symbol: updated.symbol,
        coinId: updated.coinId,
        label: updated.label,
        interval: updated.interval,
      });
    }
    setConfig((prev) => {
      const oldTile = prev.tiles.find((item) => item.id === updated.id);
      const symChanged = Boolean(
        prev.syncSymbol &&
        oldTile &&
        (updated.symbol !== oldTile.symbol || updated.venue !== oldTile.venue),
      );
      const ivChanged = Boolean(
        prev.syncInterval && oldTile && updated.interval !== oldTile.interval,
      );
      return {
        ...prev,
        tiles: prev.tiles.map((item) => {
          if (item.id === updated.id) return updated;
          if (!symChanged && !ivChanged) return item;
          return {
            ...item,
            ...(symChanged
              ? {
                  venue: updated.venue,
                  symbol: updated.symbol,
                  coinId: updated.coinId,
                  label: updated.label,
                  pool: updated.pool,
                  priceMode: updated.priceMode,
                }
              : {}),
            ...(ivChanged ? { interval: updated.interval } : {}),
          };
        }),
      };
    });
  }

  function pushDrawingHistory(ovKey: string, snapshot: ChartDrawing[]) {
    const rec = drawingHistoryRef.current[ovKey] ?? { past: [], future: [] };
    rec.past = [...rec.past.slice(-29), snapshot.map((d) => ({ ...d }))];
    rec.future = [];
    drawingHistoryRef.current[ovKey] = rec;
    setDrawingHistoryTick((n) => n + 1);
  }

  function applyDrawingSnapshot(
    tile: ChartTileConfig,
    nextList: ChartDrawing[],
    prevList: ChartDrawing[],
  ) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    setConfig((prev) => {
      const nextMap = { ...(prev.drawingsBySymbol ?? {}) };
      if (nextList.length > 0) nextMap[ovKey] = nextList;
      else delete nextMap[ovKey];
      return {
        ...prev,
        drawingsBySymbol: nextMap,
        tiles: prev.tiles.map((item) =>
          item.id === tile.id ? { ...item, drawings: nextList } : item,
        ),
      };
    });
    if (core.mode === "ready") {
      const nextIds = new Set(nextList.map((d) => d.id));
      for (const prevD of prevList) {
        if (!nextIds.has(prevD.id)) {
          void deleteDrawing(core, prevD.id).catch(() => {});
        }
      }
      for (const d of nextList) {
        void saveDrawing(core, {
          ...d,
          venue: tile.venue,
          symbol: tile.symbol,
          interval: tile.interval,
        }).catch(() => {});
      }
    }
  }

  function undoDrawings(tile: ChartTileConfig) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const rec = drawingHistoryRef.current[ovKey];
    if (!rec || rec.past.length === 0) return;
    const current =
      configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    const previous = rec.past.pop()!;
    rec.future = [...rec.future.slice(-29), current.map((d) => ({ ...d }))];
    setDrawingHistoryTick((n) => n + 1);
    applyDrawingSnapshot(tile, previous, current);
  }

  function redoDrawings(tile: ChartTileConfig) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const rec = drawingHistoryRef.current[ovKey];
    if (!rec || rec.future.length === 0) return;
    const current =
      configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    const nextList = rec.future.pop()!;
    rec.past = [...rec.past.slice(-29), current.map((d) => ({ ...d }))];
    setDrawingHistoryTick((n) => n + 1);
    applyDrawingSnapshot(tile, nextList, current);
  }

  function addDrawing(tile: ChartTileConfig, d: ChartDrawing) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const current =
      configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    pushDrawingHistory(ovKey, current);
    const enriched: ChartDrawing = {
      ...d,
      venue: tile.venue,
      symbol: tile.symbol,
      interval: tile.interval,
    };
    setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const nextList = [...(curMap[ovKey] ?? []), enriched].slice(-32);
      return { ...prev, drawingsBySymbol: { ...curMap, [ovKey]: nextList } };
    });
    if (core.mode === "ready") {
      void saveDrawing(core, enriched).catch(() => {});
    }
  }

  function syncAlertLineTrigger(tile: ChartTileConfig, drawing: ChartDrawing) {
    if (core.mode !== "ready" || drawing.kind !== "alert_line") return;
    const price = drawing.p1?.price;
    if (!Number.isFinite(price) || price <= 0) return;
    const refPx =
      tile.venue === "solana"
        ? activeSolanaMeta?.priceUsd
        : activeInstrument?.markPrice;
    const isAbove =
      typeof refPx === "number" && Number.isFinite(refPx) && refPx > 0
        ? price >= refPx
        : true;
    void saveEventTrigger(core, {
      id: `alert-${drawing.id}`.slice(0, 64),
      name: `${tile.symbol} @ ${formatMarketPrice(price)}`.slice(0, 64),
      kind: "price",
      enabled: true,
      cooldownSeconds: 60,
      condition: {
        venue: tile.venue,
        symbol: tile.symbol,
        interval: tile.interval,
        drawingId: drawing.id,
        comparator: isAbove ? "cross_above" : "cross_below",
        threshold: price,
      },
      action: {
        type: "notify",
        sendTelegram: true,
        severity: "warn",
      },
    }).catch(() => {});
  }

  function updateDrawingPrice(
    tile: ChartTileConfig,
    drawingId: string,
    newPrice: number,
  ) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const current = configRef.current.drawingsBySymbol?.[ovKey] ?? [];
    pushDrawingHistory(ovKey, current);
    const existing = current.find((d) => d.id === drawingId);
    const nextLabel =
      existing?.kind === "alert_line"
        ? `ALERT ${formatMarketPrice(newPrice)}`
        : existing?.label;
    const updatedDrawing: ChartDrawing | null = existing
      ? {
          ...existing,
          venue: tile.venue,
          symbol: tile.symbol,
          interval: tile.interval,
          p1: { ...existing.p1, price: newPrice },
          label: nextLabel,
        }
      : null;
    setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const list = curMap[ovKey] ?? [];
      const nextList = list.map((d) =>
        d.id === drawingId
          ? {
              ...d,
              p1: { ...d.p1, price: newPrice },
              label:
                d.kind === "alert_line"
                  ? `ALERT ${formatMarketPrice(newPrice)}`
                  : d.label,
            }
          : d,
      );
      return { ...prev, drawingsBySymbol: { ...curMap, [ovKey]: nextList } };
    });
    if (core.mode === "ready" && updatedDrawing) {
      void saveDrawing(core, updatedDrawing).catch(() => {});
      if (updatedDrawing.kind === "alert_line") {
        syncAlertLineTrigger(tile, updatedDrawing);
      }
    }
  }

  function updateDrawingFull(tile: ChartTileConfig, nextDrawing: ChartDrawing) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const current =
      configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    pushDrawingHistory(ovKey, current);
    const enriched: ChartDrawing = {
      ...nextDrawing,
      venue: tile.venue,
      symbol: tile.symbol,
      interval: tile.interval,
      label:
        nextDrawing.kind === "alert_line" &&
        Number.isFinite(nextDrawing.p1?.price) &&
        nextDrawing.p1.price > 0
          ? nextDrawing.label?.trim() ||
            `ALERT ${formatMarketPrice(nextDrawing.p1.price)}`
          : nextDrawing.label,
    };
    setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const list = curMap[ovKey] ?? [];
      const nextList = list.some((d) => d.id === enriched.id)
        ? list.map((d) => (d.id === enriched.id ? enriched : d))
        : [...list, enriched].slice(-32);
      return { ...prev, drawingsBySymbol: { ...curMap, [ovKey]: nextList } };
    });
    if (core.mode === "ready") {
      void saveDrawing(core, enriched).catch(() => {});
      if (enriched.kind === "alert_line") {
        syncAlertLineTrigger(tile, enriched);
      }
    }
  }

  function deleteSingleDrawing(tile: ChartTileConfig, drawingId: string) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const current =
      configRef.current.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    const removed = current.find((d) => d.id === drawingId);
    pushDrawingHistory(ovKey, current);
    setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const nextList = (curMap[ovKey] ?? []).filter((d) => d.id !== drawingId);
      const nextMap = { ...curMap };
      if (nextList.length > 0) nextMap[ovKey] = nextList;
      else delete nextMap[ovKey];
      return {
        ...prev,
        drawingsBySymbol: nextMap,
        tiles: prev.tiles.map((item) =>
          item.id === tile.id
            ? {
                ...item,
                drawings: item.drawings.filter((d) => d.id !== drawingId),
              }
            : item,
        ),
      };
    });
    if (core.mode === "ready") {
      void deleteDrawing(core, drawingId).catch(() => {});
      if (removed?.kind === "alert_line") {
        void deleteEventTrigger(core, `alert-${drawingId}`.slice(0, 64)).catch(
          () => {},
        );
      }
    }
  }

  function handleSelectSolanaChartToken(mint: string, sym?: string) {
    if (!activeTile || !mint) return;
    if (
      activeTile.venue.trim().toLowerCase() === "solana" &&
      activeTile.symbol === mint
    ) {
      return;
    }
    updateTile({
      ...activeTile,
      venue: "solana",
      symbol: mint,
      label: sym || activeTile.label,
      coinId: undefined,
      pool: undefined,
    });
  }

  async function handleCloseVenuePosition(
    pos: VenuePosition,
    quantity?: number,
  ) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    const isPartial =
      typeof quantity === "number" && quantity > 0 && quantity < pos.quantity;
    const summary: SummaryRow[] = [
      { label: t("Account"), value: selectedVenueAccount.name },
      { label: t("Symbol"), value: pos.symbol, mono: true },
      {
        label: t("Action"),
        value: `${t(isPartial ? "Partial close" : "Close")} ${pos.side.toUpperCase()} ${isPartial ? quantity : pos.quantity}`,
        mono: true,
      },
    ];
    try {
      await stepUp.runWithStepUp(
        activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          const out = await closeHyperliquidPosition(
            core,
            acctId,
            {
              symbol: pos.symbol,
              ...(isPartial ? { quantity } : {}),
              ...(activeHlVault ? { vaultAddress: activeHlVault } : {}),
            },
            stepUpToken,
          );
          setTradeNotice(
            `${t("Closed")} ${pos.symbol}${out.receipt?.VenueOrderID ? ` (${out.receipt.VenueOrderID})` : ""}`,
          );
          await refreshVenueAccountState(acctId);
          await refreshVenueHistoryTabs(
            acctId,
            activeBottomDockTab,
            activeHlVault,
          );
          await refreshTrade();
          broadcastBusRef.current?.post({
            type: "refresh_orders",
            reason: "order",
          });
        },
        undefined,
        undefined,
        summary,
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Close position failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleReverseVenuePosition(pos: VenuePosition) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    const summary: SummaryRow[] = [
      { label: t("Account"), value: selectedVenueAccount.name },
      { label: t("Symbol"), value: pos.symbol, mono: true },
      {
        label: t("Action"),
        value: `${t("Reverse")} ${pos.side.toUpperCase()} ${pos.quantity}`,
        mono: true,
      },
    ];
    try {
      await stepUp.runWithStepUp(
        activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          const out = await reverseHyperliquidPosition(
            core,
            acctId,
            {
              symbol: pos.symbol,
              ...(activeHlVault ? { vaultAddress: activeHlVault } : {}),
            },
            stepUpToken,
          );
          if (!out.reversed && out.nextStepUp) {
            const leg2 = out.nextStepUp;
            await refreshVenueAccountState(acctId);
            const openSummary: SummaryRow[] = [
              { label: t("Account"), value: selectedVenueAccount.name },
              { label: t("Symbol"), value: pos.symbol, mono: true },
              {
                label: t("Action"),
                value: t("Confirm opposite leg"),
                mono: true,
              },
            ];
            await stepUp.runWithStepUp(
              leg2.action || activeVenueSignAction,
              leg2.walletId || acctId,
              async (openTok) => {
                await reverseHyperliquidPosition(
                  core,
                  acctId,
                  {
                    symbol: pos.symbol,
                    prepareId: leg2.prepareId,
                    ...(activeHlVault ? { vaultAddress: activeHlVault } : {}),
                  },
                  openTok,
                );
                setTradeNotice(`${t("Reversed")} ${pos.symbol}`);
                await refreshVenueAccountState(acctId);
                await refreshTrade();
              },
              undefined,
              leg2.bindingDigest,
              openSummary,
            );
            return;
          }
          setTradeNotice(`${t("Reversed")} ${pos.symbol}`);
          await refreshVenueAccountState(acctId);
          await refreshTrade();
          broadcastBusRef.current?.post({
            type: "refresh_orders",
            reason: "order",
          });
        },
        undefined,
        undefined,
        summary,
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Reverse position failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleApproveBuilderFee(acct: VenueAccountPublic) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const browserProviders = await discoverBrowserEvmProviders();
      if (browserProviders.length > 0 && acct.mainAddress) {
        const picked = await resolveBrowserProvider(
          acct.mainAddress,
          browserProviders,
        );
        if (picked) {
          const prep = await approveVenueBuilderFee(core, acct.id, {});
          if (prep.typedData && prep.nonce) {
            const { r, s, v } = await signEip712WithBrowserWallet({
              expectedAddress: acct.mainAddress,
              network: acct.network,
              typedData: prep.typedData,
              provider: picked.provider,
              providerName: picked.name,
            });
            const sub = await approveVenueBuilderFee(core, acct.id, {
              nonce: prep.nonce,
              r,
              s,
              v,
            });
            setVenueAccounts((prev) =>
              prev.map((a) => (a.id === acct.id ? sub.account : a)),
            );
            setTradeNotice(sub.message || t("Builder fee approved"));
            return;
          }
        }
      }
      // Try 1-click local Custody V2 EVM wallet if mainAddress matches, else verify on-chain.
      try {
        let localRes: Awaited<
          ReturnType<typeof approveVenueBuilderFee>
        > | null = null;
        const ok = await stepUp.runWithStepUp(
          "evm-sign",
          acct.id,
          async (tok) => {
            localRes = await approveVenueBuilderFee(
              core,
              acct.id,
              { useLocalWallet: true },
              tok,
            );
          },
        );
        if (ok && localRes) {
          const confirmed = localRes as Awaited<
            ReturnType<typeof approveVenueBuilderFee>
          >;
          setVenueAccounts((prev) =>
            prev.map((a) => (a.id === acct.id ? confirmed.account : a)),
          );
          setTradeNotice(confirmed.message || t("Builder fee approved"));
          return;
        }
      } catch {
        // No matching local EVM wallet; fall through to live on-chain maxBuilderFee verification.
      }
      const res = await approveVenueBuilderFee(core, acct.id, {
        verifyOnchainOnly: true,
      });
      setVenueAccounts((prev) =>
        prev.map((a) => (a.id === acct.id ? res.account : a)),
      );
      setTradeNotice(res.message || t("Builder fee verified"));
    } catch (err) {
      setTradeError(
        extractWalletErrorMessage(err, t("Could not verify builder fee")),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleChangeLighterTier(
    acct: VenueAccountPublic,
    tier: "plus" | "advanced",
  ) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const res = await changeLighterAccountTier(core, acct.id, tier);
      setVenueAccounts((prev) =>
        prev.map((a) => (a.id === acct.id ? res.account : a)),
      );
      setTradeNotice(
        res.message ||
          `${t("Account tier")}: ${tier === "advanced" ? "Advanced" : "Plus"}`,
      );
    } catch (err) {
      setTradeError(
        extractWalletErrorMessage(err, t("Could not switch Lighter tier")),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleApproveLighterIntegrator(acct: VenueAccountPublic) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const browserProviders = await discoverBrowserEvmProviders();
      if (browserProviders.length > 0 && acct.mainAddress) {
        const picked = await resolveBrowserProvider(
          acct.mainAddress,
          browserProviders,
        );
        if (picked) {
          let approvedRes: Awaited<
            ReturnType<typeof approveLighterIntegrator>
          > | null = null;
          const ok = await stepUp.runWithStepUp(
            "lighter-sign",
            acct.id,
            async (tok) => {
              const prep = await approveLighterIntegrator(
                core,
                acct.id,
                { useLocalWallet: false },
                tok,
              );
              if (prep.submitted) {
                approvedRes = prep;
                return;
              }
              if (!prep.prepareId || !prep.messageToSign) {
                throw new Error(
                  t("Could not prepare Lighter integrator challenge"),
                );
              }
              const { signature: l1Sig } =
                await signPersonalMessageWithBrowserWallet({
                  expectedAddress: acct.mainAddress,
                  message: prep.messageToSign,
                  provider: picked.provider,
                  providerName: picked.name,
                });
              approvedRes = await approveLighterIntegrator(core, acct.id, {
                prepareId: prep.prepareId,
                l1Sig,
              });
            },
          );
          if (ok && approvedRes) {
            const done = approvedRes as Awaited<
              ReturnType<typeof approveLighterIntegrator>
            >;
            setVenueAccounts((prev) =>
              prev.map((a) => (a.id === acct.id ? done.account : a)),
            );
            setTradeNotice(done.message || t("Lighter integrator approved"));
            return;
          }
          return;
        }
      }
      // Fallback: 1-click local Custody V2 EVM wallet if mainAddress matches; otherwise open Wallets -> API Wallets.
      let localRes: Awaited<
        ReturnType<typeof approveLighterIntegrator>
      > | null = null;
      const ok = await stepUp.runWithStepUp(
        "lighter-sign",
        acct.id,
        async (tok) => {
          localRes = await approveLighterIntegrator(
            core,
            acct.id,
            { useLocalWallet: true },
            tok,
          );
        },
      );
      if (ok && localRes) {
        const done = localRes as Awaited<
          ReturnType<typeof approveLighterIntegrator>
        >;
        setVenueAccounts((prev) =>
          prev.map((a) => (a.id === acct.id ? done.account : a)),
        );
        setTradeNotice(done.message || t("Lighter integrator approved"));
      }
    } catch (err) {
      setTradeError(
        extractWalletErrorMessage(
          err,
          t("Could not approve Lighter integrator"),
        ),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleUpdateHyperliquidLeverage(req: {
    symbol: string;
    leverage: number;
    marginMode: "isolated" | "cross";
  }) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    const summary: SummaryRow[] = [
      { label: t("Account"), value: selectedVenueAccount.name },
      { label: t("Symbol"), value: req.symbol, mono: true },
      {
        label: t("Leverage"),
        value: `${req.leverage}x · ${req.marginMode}`,
        mono: true,
      },
    ];
    try {
      await stepUp.runWithStepUp(
        activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          await updateHyperliquidLeverage(
            core,
            acctId,
            {
              ...req,
              ...(activeHlVault ? { vaultAddress: activeHlVault } : {}),
            },
            stepUpToken,
          );
          setTradeNotice(
            `${t("Leverage updated")}: ${req.symbol} ${req.leverage}x (${req.marginMode})`,
          );
          await refreshVenueAccountState(acctId);
        },
        undefined,
        undefined,
        summary,
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Leverage update failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleSubmitHyperliquidBatch(req: {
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
      triggerPrice?: number;
      triggerIsMarket?: boolean;
      tpsl?: "tp" | "sl";
    }>;
  }) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    try {
      await stepUp.runWithStepUp(
        activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          await submitHyperliquidBatchOrder(core, acctId, req, stepUpToken);
          setTradeNotice(
            `${t("Batch order submitted")} (${req.orders.length})`,
          );
          await refreshVenueAccountState(acctId, activeHlVault);
        },
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Trade submission failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleSubmitHyperliquidTwap(req: {
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    minutes: number;
    randomize?: boolean;
    reduceOnly?: boolean;
    leverage?: number;
    marginMode?: "isolated" | "cross";
    vaultAddress?: string;
  }) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    try {
      await stepUp.runWithStepUp(
        activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          await submitHyperliquidTwapOrder(core, acctId, req, stepUpToken);
          setTradeNotice(
            `${t("TWAP order submitted")}: ${req.symbol} (${req.minutes}m)`,
          );
          await refreshVenueAccountState(acctId, activeHlVault);
        },
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Trade submission failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleCancelAllVenueOrders() {
    if (
      core.mode !== "ready" ||
      !selectedVenueAccount ||
      venueOrders.length === 0 ||
      tradeBusy
    ) {
      return;
    }
    const restingOrders = venueOrders.filter(
      (o) => !o.isTrigger && !o.isPositionTpsl,
    );
    if (restingOrders.length === 0) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await cancelHyperliquidOrdersBatch(core, selectedVenueAccount.id, {
        vaultAddress: activeHlVault || undefined,
        cancels: restingOrders
          .map((o) => ({
            symbol: o.symbol,
            orderId: Number.parseInt(o.orderId, 10) || 0,
          }))
          .filter((c) => c.orderId > 0),
      });
      setTradeNotice(t("Orders cancelled"));
      await Promise.all([
        refreshVenueAccountState(selectedVenueAccount.id, activeHlVault),
        refreshTrade(),
      ]);
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Cancel failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleUpdateIsolatedMargin(
    pos: VenuePosition,
    deltaUsd: number,
  ) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    try {
      await stepUp.runWithStepUp(
        activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          await updateHyperliquidIsolatedMargin(
            core,
            acctId,
            {
              symbol: pos.symbol,
              side: pos.side,
              deltaUsd,
              vaultAddress: activeHlVault || undefined,
            },
            stepUpToken,
          );
          setTradeNotice(
            `${t("Isolated margin updated")}: ${pos.symbol} (${deltaUsd > 0 ? "+" : ""}${deltaUsd} USDC)`,
          );
          await refreshVenueAccountState(acctId, activeHlVault);
        },
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Isolated margin update failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleScheduleHyperliquidCancel(delaySec: number) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const timeMs = delaySec > 0 ? Date.now() + delaySec * 1000 : 0;
      await scheduleHyperliquidCancel(
        core,
        selectedVenueAccount.id,
        timeMs,
        activeHlVault || undefined,
      );
      setHlDmsExpiresAtMs(timeMs > 0 ? timeMs : 0);
      setTradeNotice(
        timeMs > 0
          ? t("Dead-man's switch armed (auto-renewing)")
          : t("Dead-man's switch cleared"),
      );
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Action failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleApplyModifyLine(req: ChartLineModifyRequest) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      if (req.kind === "paper_position") {
        const orig = trade?.paperPositions?.find((p) => p.id === req.id);
        await updatePaperPositionTPSL(core, req.id, {
          ...(req.field === "stop"
            ? { stopPrice: req.newPrice }
            : orig?.stopPrice
              ? { stopPrice: orig.stopPrice }
              : {}),
          ...(req.field === "target"
            ? { targetPrice: req.newPrice }
            : orig?.targetPrice
              ? { targetPrice: orig.targetPrice }
              : {}),
        });
        setTradeNotice(`${t("TP/SL updated")}: ${req.symbol}`);
        await refreshTrade();
        return;
      }
      if (req.kind === "trade_plan") {
        const orig = trade?.plans.find((p) => p.id === req.id);
        if (!orig) throw new Error(t("Order plan not found"));
        const field = req.field ?? (req.isTrigger ? "trigger" : "entry");
        const patch: {
          entryPrice?: number;
          triggerPrice?: number;
          stopPrice?: number;
          targetPrice?: number;
          trailingStopPrice?: number;
          gridLower?: number;
          gridUpper?: number;
        } = {};
        if (field === "trigger" || (field === "entry" && req.isTrigger)) {
          patch.triggerPrice = req.newPrice;
        } else if (field === "entry") {
          patch.entryPrice = req.newPrice;
        } else if (field === "stop") {
          patch.stopPrice = req.newPrice;
        } else if (field === "target") {
          patch.targetPrice = req.newPrice;
        } else if (field === "trailingStop") {
          patch.trailingStopPrice = req.newPrice;
        } else if (field === "gridLower") {
          patch.gridLower = req.newPrice;
        } else if (field === "gridUpper") {
          patch.gridUpper = req.newPrice;
        }
        await updateTradeOrderPrices(core, req.id, patch);
        setTradeNotice(
          `${t("Order modified")}: ${req.symbol}${req.dragLabel ? ` ${req.dragLabel}` : ""}`,
        );
        await refreshTrade();
        return;
      }
      if (req.kind === "solana_trigger") {
        const orig = solanaTriggers.find((tr) => tr.id === req.id);
        if (!orig) throw new Error(t("Order plan not found"));
        const field = req.field ?? "entry";
        const supplyVal = req.supply ?? 0;
        const usdPx =
          req.priceMode === "mcap" && supplyVal > 0
            ? req.newPrice / supplyVal
            : req.newPrice;
        const patch: Partial<{
          targetPriceUsd: number;
          targetMarketCapUsd: number;
          takeProfitPriceUsd: number;
          stopLossPriceUsd: number;
        }> = {};
        if (field === "target") {
          patch.takeProfitPriceUsd = usdPx;
        } else if (field === "stop") {
          patch.stopLossPriceUsd = usdPx;
        } else if (orig.targetMode === "market_cap_usd") {
          if (req.priceMode === "mcap") {
            patch.targetMarketCapUsd = req.newPrice;
          } else if (supplyVal > 0) {
            patch.targetMarketCapUsd = req.newPrice * supplyVal;
          } else {
            patch.targetPriceUsd = req.newPrice;
          }
        } else {
          patch.targetPriceUsd = usdPx;
        }
        await updateSolanaTrigger(core, req.id, patch);
        setTradeNotice(
          `${t("Order modified")}: ${req.symbol}${req.dragLabel ? ` ${req.dragLabel}` : ""}`,
        );
        await refreshTrade();
        return;
      }
      if (req.kind === "venue_order" && selectedVenueAccount && req.orderId) {
        const acctId = selectedVenueAccount.id;
        const orderId = req.orderId;
        const summary: SummaryRow[] = [
          { label: t("Account"), value: selectedVenueAccount.name },
          { label: t("Symbol"), value: req.symbol, mono: true },
          {
            label: t("Move"),
            value: `${req.oldPrice} → ${req.newPrice}`,
            mono: true,
          },
        ];
        await stepUp.runWithStepUp(
          activeVenueSignAction,
          acctId,
          async (stepUpToken) => {
            const tifRaw = (req.timeInForce || "").trim().toLowerCase();
            const tif: "Gtc" | "Ioc" | "Alo" =
              tifRaw === "alo" ? "Alo" : tifRaw === "ioc" ? "Ioc" : "Gtc";
            await modifyHyperliquidOrder(
              core,
              acctId,
              orderId,
              {
                symbol: req.symbol,
                side: req.side || "buy",
                price: req.newPrice,
                size: req.quantity,
                timeInForce: tif,
                reduceOnly: req.reduceOnly,
                ...(req.isTrigger ? { triggerPrice: req.newPrice } : {}),
                ...(req.triggerIsMarket !== undefined
                  ? { triggerIsMarket: req.triggerIsMarket }
                  : {}),
                ...(req.tpsl ? { tpsl: req.tpsl } : {}),
                ...(activeHlVault ? { vaultAddress: activeHlVault } : {}),
              },
              stepUpToken,
            );
            setTradeNotice(`${t("Order modified")} #${orderId}`);
          },
          undefined,
          undefined,
          summary,
        );
        await refreshVenueAccountState(acctId);
        await refreshTrade();
      }
    } catch (err) {
      if (selectedVenueAccount) {
        void refreshVenueAccountState(selectedVenueAccount.id);
      }
      setTradeError(err instanceof Error ? err.message : t("Modify failed"));
      throw err;
    } finally {
      setTradeBusy(false);
    }
  }

  function addPaperOrder(tile: ChartTileConfig, ord: PaperOrderPreview) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    setConfig((prev) => {
      const curMap = prev.paperOrdersBySymbol ?? {};
      const nextList = [...(curMap[ovKey] ?? []), ord].slice(-16);
      return {
        ...prev,
        paperOrdersBySymbol: { ...curMap, [ovKey]: nextList },
      };
    });
  }

  function addFreeformChartTile(): string | null {
    const curTiles = configRef.current.tiles;
    if (curTiles.length >= MAX_TRADE_CHART_TILES) return null;
    const base = activeTile ?? curTiles[0];
    if (!base) return null;
    const nextId = `t${curTiles.length + 1}-${Date.now().toString(36).slice(-3)}`;
    setConfig((prev) => {
      if (prev.tiles.length >= MAX_TRADE_CHART_TILES) return prev;
      return {
        ...prev,
        activeTileId: nextId,
        tiles: [
          ...prev.tiles,
          {
            ...base,
            id: nextId,
            drawings: [],
            paperOrders: [],
          },
        ],
      };
    });
    return nextId;
  }

  function handleSelectTerminalTemplate(tplId: TradeTerminalTemplateId) {
    const spec = getTradeTerminalTemplate(tplId);
    if (!spec.modular) {
      setConfig((prev) => ({
        ...prev,
        freeform: false,
        terminalTemplate: "compact",
      }));
      return;
    }
    setConfig((prev) => ({
      ...prev,
      freeform: true,
      terminalTemplate: tplId,
      freeformLayout: undefined,
      tiles:
        tplId === "multi_chart" && prev.tiles.length < 4
          ? ensureTilesForLayout(prev.tiles, "2x2")
          : prev.tiles,
    }));
    setFreeformResetNonce((n) => n + 1);
  }

  function handleAddOrFocusPane(paneId: FreeformPaneId) {
    if (!configRef.current.freeform) {
      setConfig((prev) => ({
        ...prev,
        freeform: true,
        terminalTemplate:
          prev.terminalTemplate && prev.terminalTemplate !== "compact"
            ? prev.terminalTemplate
            : "scalper",
      }));
    }
    setFreeformFocusPane({ id: paneId, nonce: Date.now() });
  }

  async function handleEnableDeribit() {
    if (core.mode !== "ready") return;
    try {
      await updateDataPlugin(core, "deribit", {
        enabled: true,
        dataFeedEnabled: true,
      });
      setDeribitEnabled(true);
    } catch {
      /* ignore transient enable failure */
    }
  }

  function removeFreeformChartTile(tileId: string) {
    setConfig((prev) => {
      if (prev.tiles.length <= 1) return prev;
      const nextTiles = prev.tiles.filter((item) => item.id !== tileId);
      if (nextTiles.length === prev.tiles.length) return prev;
      const nextActive =
        prev.activeTileId === tileId ? nextTiles[0]?.id : prev.activeTileId;
      return {
        ...prev,
        activeTileId: nextActive,
        tiles: nextTiles,
      };
    });
  }

  function clearOverlays(tile: ChartTileConfig) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const existing = config.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    if (existing.length > 0) {
      pushDrawingHistory(ovKey, existing);
    }
    setConfig((prev) => {
      const nextDrawings = { ...(prev.drawingsBySymbol ?? {}) };
      delete nextDrawings[ovKey];
      const nextOrders = { ...(prev.paperOrdersBySymbol ?? {}) };
      delete nextOrders[ovKey];
      return {
        ...prev,
        drawingsBySymbol: nextDrawings,
        paperOrdersBySymbol: nextOrders,
        tiles: prev.tiles.map((item) =>
          item.id === tile.id
            ? { ...item, drawings: [], paperOrders: [] }
            : item,
        ),
      };
    });
    if (core.mode === "ready" && existing.length > 0) {
      void Promise.allSettled(
        existing.flatMap((d) => {
          const ops: Promise<unknown>[] = [deleteDrawing(core, d.id)];
          if (d.kind === "alert_line") {
            ops.push(deleteEventTrigger(core, `alert-${d.id}`.slice(0, 64)));
          }
          return ops;
        }),
      );
    }
  }

  const watchlistLoadSeqRef = useRef(0);
  async function loadWatchlistItem(item: WatchlistItem) {
    if (!activeTile) return;
    const reqSeq = ++watchlistLoadSeqRef.current;
    const tileSnapshot = activeTile;
    const vLow = item.venue.trim().toLowerCase();
    const isHl = vLow === "hyperliquid";
    const pluginId = pluginIdForMarketVenue(vLow);
    if (
      core.mode === "ready" &&
      vLow &&
      vLow !== "custom" &&
      (!enabledExchanges ||
        (!enabledExchanges.includes(vLow) &&
          !enabledExchanges.includes(pluginId)))
    ) {
      try {
        await updateDataPlugin(core, pluginId, {
          enabled: true,
          dataFeedEnabled: true,
        });
      } catch {
        // Proceed even if backend plugin toggle fails; tile displays honest upstream error.
      }
      if (watchlistLoadSeqRef.current !== reqSeq) return;
      setEnabledExchanges((prev) => {
        const base = prev ? [...prev] : [];
        if (!base.includes(vLow)) base.push(vLow);
        if (!base.includes(pluginId)) base.push(pluginId);
        return base;
      });
    }
    if (watchlistLoadSeqRef.current !== reqSeq) return;
    const matchedHl = isHl
      ? hlInstruments.find((it) =>
          matchInstrumentSymbol(
            "hyperliquid",
            item.symbol,
            it.symbol,
            undefined,
            it.coinId,
          ),
        )
      : undefined;
    updateTile({
      ...tileSnapshot,
      venue: item.venue,
      symbol: item.symbol,
      coinId: matchedHl?.coinId,
      label: item.label || undefined,
      pool: undefined,
      ...(vLow !== "solana" ? { priceMode: undefined } : {}),
      interval:
        (item.interval as ChartTileConfig["interval"]) || tileSnapshot.interval,
      style: (item.style as ChartTileConfig["style"]) || tileSnapshot.style,
    });
  }

  const paperAccount = trade?.paperAccount ?? null;
  const openPaperPositions = useMemo(
    () =>
      (trade?.paperPositions ?? []).filter(
        (p) => p.status === "open" && p.quantity > 0,
      ),
    [trade],
  );
  const activeOrdersCount = useMemo(
    () =>
      (trade?.plans ?? []).filter(
        (p) =>
          p.status === "active" ||
          p.status === "pending" ||
          p.status === "queued",
      ).length,
    [trade],
  );

  async function handleSubmitTrade(req: TradeOrderRequest) {
    if (core.mode !== "ready" || tradeBusy) return;
    if (
      req.executionMode === "live" &&
      isReferenceOnlyVenue(req.venue || activeTile?.venue || "")
    ) {
      setTradeError(t("Read-only reference feed"));
      return;
    }
    setTradeBusy(true);
    setSubmittingOrder(true);
    setTradeError("");
    setTradeNotice("");
    const acctLower = (req.accountId || "").trim().toLowerCase();
    const normReqVenue = req.venue.trim().toLowerCase();
    const isHlCustodyLive =
      req.executionMode === "live" &&
      normReqVenue === "hyperliquid" &&
      acctLower.startsWith("venue:");
    const isLighterCustodyLive =
      req.executionMode === "live" &&
      normReqVenue === "lighter" &&
      acctLower.startsWith("venue:");
    const stepAction = isLighterCustodyLive
      ? "lighter-sign"
      : isHlCustodyLive
        ? "hyperliquid-sign"
        : "execute";
    const stepTarget =
      isHlCustodyLive || isLighterCustodyLive
        ? (req.accountId || "").trim().slice("venue:".length)
        : req.accountId?.startsWith("@wallet:")
          ? req.accountId.slice("@wallet:".length)
          : `trade:${req.venue}`;
    const acctLabel =
      selectedVenueAccount?.name ||
      accounts.find((a) => a.id === req.accountId)?.label ||
      req.accountId ||
      t("Paper");
    const orderSummary: SummaryRow[] = [
      { label: t("Account"), value: acctLabel },
      { label: t("Venue"), value: venueDisplayName(req.venue) },
      { label: t("Symbol"), value: req.symbol, mono: true },
      {
        label: t("Order"),
        value: `${t(req.side === "buy" ? "Buy" : "Sell")} ${req.quantity} (${(req.strategy || "market").toUpperCase()})`,
        mono: true,
      },
      ...(req.entryPrice && req.entryPrice > 0
        ? [
            {
              label: t("Entry price"),
              value: String(req.entryPrice),
              mono: true,
            },
          ]
        : []),
    ];
    try {
      await stepUp.runWithStepUp(
        stepAction,
        stepTarget,
        async (stepUpToken) => {
          const payloadReq: TradeOrderRequest =
            isHlCustodyLive && activeHlVault && !req.vaultAddress
              ? { ...req, vaultAddress: activeHlVault }
              : req;
          const strat = payloadReq.strategy || "market";
          let tempId: string | null = null;
          if (strat !== "market") {
            tempId = `opt-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
            const optEntry: OptimisticTradeOrder = {
              tempId,
              venue: payloadReq.venue,
              symbol: payloadReq.symbol,
              side: payloadReq.side,
              orderType: strat.toUpperCase(),
              price: payloadReq.entryPrice || payloadReq.triggerPrice || 0,
              size: payloadReq.quantity,
              flags: [
                payloadReq.timeInForce || "",
                payloadReq.reduceOnly ? "RO" : "",
              ]
                .filter(Boolean)
                .join(" · "),
              createdAt: Date.now(),
            };
            setOptimisticOrders((prev) => [optEntry, ...prev]);
          }
          try {
            await submitTradeOrder(core, payloadReq, stepUpToken);
            await refreshTrade();
            if (selectedVenueAccount) {
              await refreshVenueAccountState(selectedVenueAccount.id);
            }
            broadcastBusRef.current?.post({
              type: "refresh_orders",
              reason: "order",
            });
          } finally {
            if (tempId) {
              setOptimisticOrders((prev) =>
                prev.filter((o) => o.tempId !== tempId),
              );
            }
          }
        },
        undefined,
        undefined,
        orderSummary,
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Trade submission failed"),
      );
    } finally {
      setSubmittingOrder(false);
      setTradeBusy(false);
    }
  }

  async function handleCancelVenueOrder(
    acctId: string,
    orderId: string,
    sym: string,
  ) {
    if (core.mode !== "ready" || pendingCancelIds.has(orderId)) return;
    setPendingCancelIds((prev) => {
      const next = new Set(prev);
      next.add(orderId);
      return next;
    });
    setTradeError("");
    try {
      await cancelVenueAccountOrder(
        core,
        acctId,
        orderId,
        sym,
        activeHlVault || undefined,
      );
      await Promise.all([refreshVenueAccountState(acctId), refreshTrade()]);
      broadcastBusRef.current?.post({
        type: "refresh_orders",
        reason: "order",
      });
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Cancel failed"));
    } finally {
      setPendingCancelIds((prev) => {
        if (!prev.has(orderId)) return prev;
        const next = new Set(prev);
        next.delete(orderId);
        return next;
      });
    }
  }

  async function handleModifyVenueOrder(
    order: VenueOpenOrder,
    nextPrice: number,
    nextSize: number,
  ) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    const summary: SummaryRow[] = [
      { label: t("Account"), value: selectedVenueAccount.name },
      { label: t("Symbol"), value: order.symbol, mono: true },
      {
        label: t("Modify"),
        value: `${nextSize} @ ${nextPrice}`,
        mono: true,
      },
    ];
    try {
      await stepUp.runWithStepUp(
        activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          const tifRaw = (order.timeInForce || "").trim().toLowerCase();
          const tif: "Gtc" | "Ioc" | "Alo" =
            tifRaw === "alo" ? "Alo" : tifRaw === "ioc" ? "Ioc" : "Gtc";
          await modifyHyperliquidOrder(
            core,
            acctId,
            order.orderId,
            {
              symbol: order.symbol,
              side: order.side === "sell" ? "sell" : "buy",
              price: nextPrice,
              size: nextSize,
              timeInForce: tif,
              reduceOnly: order.reduceOnly,
              ...(activeHlVault ? { vaultAddress: activeHlVault } : {}),
            },
            stepUpToken,
          );
          setTradeNotice(`${t("Modified")} ${order.symbol}`);
          await Promise.all([refreshVenueAccountState(acctId), refreshTrade()]);
          broadcastBusRef.current?.post({
            type: "refresh_orders",
            reason: "order",
          });
        },
        undefined,
        undefined,
        summary,
      );
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Modify failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleEditPositionTPSL(pos: {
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
  }) {
    if (core.mode !== "ready" || tradeBusy) return;
    const closeSide: "buy" | "sell" = pos.side === "buy" ? "sell" : "buy";
    if (pos.source === "venue" && selectedVenueAccount) {
      const existingPosTpsl = venueOrders.filter(
        (o) =>
          o.isPositionTpsl &&
          o.symbol.trim().toUpperCase() === pos.symbol.trim().toUpperCase(),
      );
      if (existingPosTpsl.length > 0) {
        const acctId = selectedVenueAccount.id;
        await cancelHyperliquidOrdersBatch(core, acctId, {
          cancels: existingPosTpsl
            .map((o) => ({
              symbol: o.symbol,
              orderId: Number(o.orderId),
            }))
            .filter((c) => Number.isFinite(c.orderId) && c.orderId > 0),
          ...(activeHlVault ? { vaultAddress: activeHlVault } : {}),
        });
      }
      const batchOrders: Array<{
        symbol: string;
        side: "buy" | "sell";
        quantity: number;
        price?: number;
        orderType?: string;
        leverage?: number;
        marginMode?: "isolated" | "cross";
        reduceOnly?: boolean;
        timeInForce?: string;
        triggerPrice?: number;
        triggerIsMarket?: boolean;
        tpsl?: "tp" | "sl";
      }> = [];
      if (pos.tpPrice && pos.tpPrice > 0) {
        batchOrders.push({
          symbol: pos.symbol,
          side: closeSide,
          quantity: pos.quantity,
          price: pos.tpPrice,
          orderType: "trigger",
          leverage: pos.leverage,
          marginMode: pos.marginMode,
          reduceOnly: true,
          timeInForce: "Gtc",
          triggerPrice: pos.tpPrice,
          triggerIsMarket: true,
          tpsl: "tp",
        });
      }
      if (pos.slPrice && pos.slPrice > 0) {
        batchOrders.push({
          symbol: pos.symbol,
          side: closeSide,
          quantity: pos.quantity,
          price: pos.slPrice,
          orderType: "trigger",
          leverage: pos.leverage,
          marginMode: pos.marginMode,
          reduceOnly: true,
          timeInForce: "Gtc",
          triggerPrice: pos.slPrice,
          triggerIsMarket: true,
          tpsl: "sl",
        });
      }
      if (batchOrders.length > 0) {
        await handleSubmitHyperliquidBatch({
          grouping: "positionTpsl",
          vaultAddress: activeHlVault || undefined,
          orders: batchOrders,
        });
      } else if (existingPosTpsl.length > 0) {
        setTradeNotice(`${t("TP/SL cleared")}: ${pos.symbol}`);
        await refreshVenueAccountState(selectedVenueAccount.id);
      }
      return;
    }

    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const targetId = pos.positionId || pos.symbol;
      await updatePaperPositionTPSL(core, targetId, {
        ...(pos.slPrice !== undefined ? { stopPrice: pos.slPrice } : {}),
        ...(pos.tpPrice !== undefined ? { targetPrice: pos.tpPrice } : {}),
      });
      setTradeNotice(`${t("TP/SL updated")}: ${pos.symbol}`);
      await refreshTrade();
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Failed to set TP/SL"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleCancelTwapOrder(twapId: number, symbol: string) {
    if (core.mode !== "ready" || !selectedVenueAccount || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    try {
      await stepUp.runWithStepUp(
        activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          void stepUpToken;
          await cancelHyperliquidTwapOrder(
            core,
            acctId,
            twapId,
            symbol,
            activeHlVault || undefined,
          );
          setTradeNotice(`${t("Cancelled TWAP")} #${twapId}`);
          await refreshVenueAccountState(acctId);
          await refreshVenueHistoryTabs(acctId, "twap", activeHlVault);
        },
        undefined,
        undefined,
        [
          { label: t("Account"), value: selectedVenueAccount.name },
          { label: t("TWAP ID"), value: String(twapId), mono: true },
          { label: t("Symbol"), value: symbol, mono: true },
        ],
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("TWAP cancel failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleCancelAllOrders() {
    if (core.mode !== "ready" || tradeBusy) return;
    if (selectedVenueAccount && venueOrders.length > 0) {
      await handleCancelAllVenueOrders();
      return;
    }
    // Cancel strictly resting limit orders in Open Orders; never silently wipe TP/SL triggers or active algos.
    const restingPaperLimits = (trade?.plans ?? []).filter(
      (pl) =>
        (pl.status === "active" ||
          pl.status === "pending" ||
          pl.status === "queued") &&
        pl.strategy === "limit" &&
        !(pl.triggerPrice && pl.triggerPrice > 0),
    );
    if (restingPaperLimits.length === 0) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await Promise.all(
        restingPaperLimits.map((pl) => cancelTradeOrder(core, pl.id)),
      );
      setTradeNotice(t("Cancelled open orders"));
      await refreshTrade();
      broadcastBusRef.current?.post({
        type: "refresh_orders",
        reason: "order",
      });
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Cancel all failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleInstantSellSolanaToken(mint: string, pct: number) {
    if (core.mode !== "ready" || tradeBusy) return;
    const tok = solanaBalance?.tokens?.find((tk) => tk.mint === mint);
    if (!tok || !tok.amountRaw) {
      setTradeError(t("No balance found for token"));
      return;
    }
    const walletId =
      activeSolanaWalletId && activeSolanaWalletId !== "all"
        ? activeSolanaWalletId
        : solanaWallets.find((w) => w.custody === "native_signer")?.id;
    if (!walletId) {
      setTradeError(t("Select a Solana wallet first"));
      return;
    }
    let rawAmt = 0n;
    try {
      const full = BigInt(tok.amountRaw);
      rawAmt = pct >= 100 ? full : (full * BigInt(Math.round(pct))) / 100n;
    } catch {
      rawAmt = 0n;
    }
    if (rawAmt <= 0n) {
      setTradeError(t("Sell amount is too small"));
      return;
    }
    const targetWallet = solanaWallets.find((w) => w.id === walletId);
    const maxPolicySlip = targetWallet?.policy?.maxSlippageBps;
    const instantSlip =
      typeof maxPolicySlip === "number" && maxPolicySlip > 0
        ? Math.min(maxPolicySlip, 100)
        : 100;
    await handleExecuteJupiterSwap({
      walletId,
      inputMint: mint,
      outputMint: SOL_NATIVE_MINT,
      amountRaw: rawAmt.toString(),
      inputDecimals: tok.decimals,
      slippageBps: instantSlip,
    });
  }

  function handleOpenNewsEvent(eventId: string) {
    setNewsFocusEvent(eventId);
    navigate(`news?event=${encodeURIComponent(eventId)}`);
  }

  function handleCreateTaskFromEvent(ev: IntelEvent) {
    try {
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: `${ev.tickers?.[0] || ev.category.toUpperCase()} Catalyst Watch`,
          goalDomain: "news",
          goalObjective: `React to ${ev.sentiment} ${ev.category} catalyst: ${ev.title.slice(0, 140)}`,
          scheduleKind: "event",
          eventFilter: "world.urgent",
          venue: activeTile?.venue || "hyperliquid",
          symbol: ev.tickers?.[0] || activeTile?.symbol || "BTC",
        }),
      );
    } catch {}
    navigate("tasks");
  }

  async function handleQuoteJupiterSwap(
    req: JupiterSwapQuoteRequest,
  ): Promise<JupiterSwapQuoteResponse | null> {
    if (core.mode !== "ready") return null;
    const epoch = ++quoteReqRef.current;
    setTradeError("");
    setTradeNotice("");
    try {
      const res = await quoteTradeJupiterSwap(core, {
        ...req,
        prepareReview: false,
      });
      if (!mountedRef.current || epoch !== quoteReqRef.current) return null;
      return res;
    } catch (err) {
      throw err;
    }
  }

  async function handleCreateSolanaTrigger(req: CreateSolanaTriggerRequest) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const submit = async (stepUp?: string) => {
        const created = await createSolanaTrigger(core, req, stepUp);
        setTradeNotice(
          `${t("Trigger armed")}: ${created.kind.toUpperCase()} (${created.inputSymbol} → ${created.outputSymbol})`,
        );
        await refreshTrade();
      };
      if (
        req.engine === "onchain_jupiter_v1" ||
        req.engine === "onchain_jupiter_recurring"
      ) {
        await stepUp.runWithStepUp(
          "trigger-order",
          req.walletId,
          submit,
          undefined,
          undefined,
          [
            {
              label: t("Action"),
              value: t("Order"),
            },
          ],
        );
      } else {
        await submit();
      }
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Failed to arm trigger"),
      );
      throw err;
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleToggleSolanaTrigger(
    id: string,
    nextStatus: "active" | "paused",
  ) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await updateSolanaTrigger(core, id, { status: nextStatus });
      await refreshTrade();
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Failed to update trigger"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleReconcileSolanaTriggers() {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      const res = await reconcileSolanaTriggers(core);
      setTradeNotice(
        res.updated > 0
          ? `${t("Synced")} ${res.updated}`
          : t("On-chain orders up to date"),
      );
      await refreshTrade();
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Failed to sync triggers"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleCancelSolanaTrigger(id: string) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      const target = solanaTriggers.find((tr) => tr.id === id);
      const submit = async (stepUp?: string) => {
        await cancelSolanaTrigger(core, id, stepUp);
        await refreshTrade();
      };
      if (
        (target?.engine === "onchain_jupiter_v1" ||
          target?.engine === "onchain_jupiter_recurring") &&
        target.walletId
      ) {
        await stepUp.runWithStepUp(
          "trigger-order",
          target.walletId,
          submit,
          undefined,
          undefined,
          [
            {
              label: t("Action"),
              value: t("Cancel"),
            },
          ],
        );
      } else {
        await submit();
      }
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Cancel failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleDeleteSolanaTrigger(id: string) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await deleteSolanaTrigger(core, id);
      await refreshTrade();
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Delete failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleExecuteJupiterSwap(req: JupiterSwapQuoteRequest) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const res = await quoteTradeJupiterSwap(core, {
        ...req,
        prepareReview: true,
      });
      const rev = res.review;
      if (!rev) {
        throw new Error(t("Signer review unavailable for swap"));
      }
      if (!rev.simulationOk) {
        throw new Error(
          rev.simulationError || t("Swap simulation failed; execution blocked"),
        );
      }
      const feeSol = (Number(rev.estimatedFeeLamports || 0) / 1e9).toFixed(6);
      const summary: SummaryRow[] = [
        { label: t("Wallet"), value: res.walletHandle, mono: true },
        {
          label: t("Swap"),
          value: `${res.amountHuman} ${res.inputSymbol} → ${res.outAmountHuman} ${res.outputSymbol}`,
          mono: true,
        },
        {
          label: t("Minimum received"),
          value: `${res.minOutAmountHuman} ${res.outputSymbol} (${(res.slippageBps / 100).toFixed(2)}%)`,
          mono: true,
        },
        {
          label: t("Network fee"),
          value: `${feeSol} SOL`,
          mono: true,
        },
      ];
      const technical: SummaryRow[] = [
        { label: "Input Mint", value: res.inputMint, mono: true },
        { label: "Output Mint", value: res.outputMint, mono: true },
        {
          label: "Estimated fee",
          value: `${rev.estimatedFeeLamports} lamports`,
          mono: true,
        },
        { label: "Tx Digest", value: rev.txDigest, mono: true },
      ];
      if (rev.simPreview) {
        setPendingSwapReview({ quote: res, summary, technical });
        return;
      }
      await stepUp.runWithStepUp(
        "execute",
        res.walletId,
        async (stepUpToken) => {
          const out = await executeNativeWalletReview(
            core,
            res.walletId,
            rev.id,
            stepUpToken,
          );
          setTradeNotice(`${t("Swap submitted")} (${out.entry.state})`);
          setSwapMarkerRefreshNonce((n) => n + 1);
          await refreshTrade();
        },
        undefined,
        rev.txDigest,
        summary,
        technical,
      );
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Swap failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleConfirmPendingSwapReview() {
    if (!pendingSwapReview || core.mode !== "ready" || tradeBusy) return;
    const { quote: res, summary, technical } = pendingSwapReview;
    const rev = res.review;
    setPendingSwapReview(null);
    if (!rev) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      await stepUp.runWithStepUp(
        "execute",
        res.walletId,
        async (stepUpToken) => {
          const out = await executeNativeWalletReview(
            core,
            res.walletId,
            rev.id,
            stepUpToken,
          );
          setTradeNotice(`${t("Swap submitted")} (${out.entry.state})`);
          setSwapMarkerRefreshNonce((n) => n + 1);
          await refreshTrade();
        },
        undefined,
        rev.txDigest,
        summary,
        technical,
      );
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Swap failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleBatchSolanaSwap(
    req: BatchSwapRequest,
  ): Promise<BatchSwapResponse | null> {
    if (core.mode !== "ready" || tradeBusy) return null;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      if (req.dryRun) {
        const res = await executeBatchSolanaSwap(core, req);
        setTradeNotice(
          `${t("Batch quote")}: ${res.quoted} ${t("quoted")}, ${res.skipped} ${t("skipped")}`,
        );
        return res;
      }
      let finalRes: BatchSwapResponse | null = null;
      const summary: SummaryRow[] = [
        {
          label: t("Wallets"),
          value: String(req.walletIds.length),
          mono: true,
        },
        {
          label: t("Swap"),
          value: `${req.amountMode === "percent" ? `${req.percent ?? 0}%` : req.amountHuman || "0"} · ${req.inputMint.slice(0, 6)} → ${req.outputMint.slice(0, 6)}`,
          mono: true,
        },
      ];
      await stepUp.runWithStepUp(
        "execute-batch",
        "*",
        async (stepUpToken) => {
          const out = await executeBatchSolanaSwap(core, req, stepUpToken);
          finalRes = out;
          setTradeNotice(
            `${t("Batch swap submitted")}: ${out.executed}/${req.walletIds.length} ${t("executed")}`,
          );
          setSwapMarkerRefreshNonce((n) => n + 1);
          await refreshTrade();
        },
        undefined,
        undefined,
        summary,
      );
      return finalRes;
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Batch swap failed"),
      );
      return null;
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleCancelTrade(id: string) {
    if (core.mode !== "ready" || pendingCancelIds.has(id)) return;
    setPendingCancelIds((prev) => {
      const next = new Set(prev);
      next.add(id);
      return next;
    });
    setTradeError("");
    try {
      await cancelTradeOrder(core, id);
      await Promise.all([
        refreshTrade(),
        selectedVenueAccount
          ? refreshVenueAccountState(selectedVenueAccount.id, activeHlVault)
          : Promise.resolve(),
      ]);
      broadcastBusRef.current?.post({
        type: "refresh_orders",
        reason: "order",
      });
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Cancel failed"));
    } finally {
      setPendingCancelIds((prev) => {
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    }
  }

  async function handleLimitPartialClose(pos: {
    source: "paper" | "venue";
    positionId?: string;
    venue: string;
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    limitPrice: number;
    leverage?: number;
    marginMode?: "isolated" | "cross";
  }) {
    if (core.mode !== "ready" || tradeBusy) return;
    if (!(pos.quantity > 0 && pos.limitPrice > 0)) return;
    const closeSide: "buy" | "sell" = pos.side === "buy" ? "sell" : "buy";
    await handleSubmitTrade({
      venue: pos.venue,
      symbol: pos.symbol,
      interval: activeTile?.interval ?? "1h",
      mode: "manual",
      strategy: "limit",
      side: closeSide,
      quantity: pos.quantity,
      entryPrice: pos.limitPrice,
      leverage: pos.leverage,
      marginMode: pos.marginMode,
      reduceOnly: true,
      timeInForce: "Gtc",
      accountId: selectedAccountId,
      executionMode: pos.source === "venue" ? "live" : "paper",
      ...(pos.source === "venue" && activeHlVault
        ? { vaultAddress: activeHlVault }
        : {}),
    });
  }

  async function handleEnableSelectedWalletLive() {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      if (selectedVenueAccount && selectedVenueAccount.network === "mainnet") {
        const acct = selectedVenueAccount;
        await stepUp.runWithStepUp(
          "custody-mainnet-toggle",
          "*",
          async (tok) => {
            const res = await setVenueAccountLiveTrading(
              core,
              acct.id,
              true,
              tok,
            );
            setMainnetLiveEnabled(Boolean(res.mainnetLiveEnabled));
            setMainnetLiveForbidden(Boolean(res.mainnetLiveForbidden));
            setVenueAccounts((prev) =>
              prev.map((a) => (a.id === res.account.id ? res.account : a)),
            );
            window.dispatchEvent(new Event("fased:mainnet-live-changed"));
            setTradeNotice(`${acct.name}: ${t("Live trading enabled")}`);
          },
          undefined,
          undefined,
          [
            { label: t("Wallet"), value: acct.name },
            { label: t("Network"), value: t("Mainnet") },
          ],
        );
      } else if (selectedAccountId.startsWith("@wallet:")) {
        const wid = selectedAccountId.slice("@wallet:".length);
        const solW = solanaWallets.find((w) => w.id === wid);
        await stepUp.runWithStepUp(
          "custody-mainnet-toggle",
          "*",
          async (tok) => {
            const next = await updateMainnetLiveStatus(core, true, tok);
            setMainnetLiveEnabled(Boolean(next.mainnetLiveEnabled));
            setMainnetLiveForbidden(Boolean(next.mainnetLiveForbidden));
            window.dispatchEvent(new Event("fased:mainnet-live-changed"));
            setTradeNotice(
              `${solW?.name || t("Solana")}: ${t("Live trading enabled")}`,
            );
          },
          undefined,
          undefined,
          [
            { label: t("Wallet"), value: solW?.name || t("Solana") },
            { label: t("Network"), value: t("Mainnet") },
          ],
        );
      }
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Update failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleEvaluateTrades() {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      const tasks: Array<Promise<unknown>> = [
        evaluateTradeOrders(core),
        evaluateSolanaTriggers(core).catch(() => null),
      ];
      if (selectedVenueAccount) {
        tasks.push(
          refreshVenueAccountState(selectedVenueAccount.id).catch(() => null),
          refreshVenueHistoryTabs(
            selectedVenueAccount.id,
            activeBottomDockTab,
            activeHlVault,
          ).catch(() => null),
        );
      }
      if (selectedAccountId.startsWith("@wallet:")) {
        setSwapMarkerRefreshNonce((n) => n + 1);
      }
      await Promise.all(tasks);
      await refreshTrade();
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Evaluation failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleToggleKill(active: boolean) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      if (active) {
        await setGlobalKillSwitch(core, true, "Owner halted trading in #trade");
        await refreshTrade();
        broadcastBusRef.current?.post({
          type: "refresh_orders",
          reason: "kill_switch",
        });
        setTradeNotice(t("Trading paused"));
        return;
      }
      const completed = await stepUp.runWithStepUp(
        "unfreeze",
        "global",
        async (stepUpToken) => {
          await setGlobalKillSwitch(
            core,
            false,
            "Owner resumed trading",
            stepUpToken,
          );
          await refreshTrade();
          broadcastBusRef.current?.post({
            type: "refresh_orders",
            reason: "kill_switch",
          });
          setTradeNotice(t("Trading resumed"));
        },
        undefined,
        undefined,
        [{ label: t("Action"), value: t("Resume trading") }],
      );
      if (!completed) return;
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Emergency stop failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleClosePaperPosition(idOrSym: string, quantity?: number) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await closePaperPosition(core, idOrSym, quantity);
      await refreshTrade();
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleReversePaperPosition(idOrSym: string) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await reversePaperPosition(core, idOrSym);
      await refreshTrade();
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleUpdatePaperAccount(upd: TradePaperAccountUpdate) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await updatePaperAccount(core, upd);
      await refreshTrade();
      setTradeNotice(t("Paper settings saved"));
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleResetPaperAccount(initialCapitalUsd?: number) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await resetPaperAccount(core, initialCapitalUsd);
      await refreshTrade();
      setTradeNotice(t("Paper account reset"));
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleBotAction(
    id: string,
    action: "start" | "pause" | "stop",
  ) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await setTradeBotStatus(core, id, action);
      await refreshTrade();
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleDeleteBot(id: string) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await deleteTradeBot(core, id);
      await refreshTrade();
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Delete failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  const isFixtureDemo = Boolean(core.aiFixture);
  const showFixtureDefault = isFixtureDemo && !userToggledFeeds;
  const feedsChecking =
    core.mode === "ready" && !showFixtureDefault && enabledExchanges === null;
  const isZeroState =
    core.mode === "ready" &&
    !showFixtureDefault &&
    enabledExchanges?.length === 0;
  const feedsActive = showFixtureDefault || (enabledExchanges?.length ?? 0) > 0;

  async function handleToggleFeeds(enable: boolean) {
    if (core.mode !== "ready") return;
    setFeedsBusy(true);
    setTradeError("");
    try {
      if (enable) {
        await startCoreMarketFeeds(core, { scope: "trading" });
      } else {
        await Promise.all(
          ALL_FEED_TOGGLE_VENUES.map((venueId) =>
            updateDataPlugin(core, pluginIdForMarketVenue(venueId), {
              enabled: false,
              dataFeedEnabled: false,
            }),
          ),
        );
        window.dispatchEvent(new Event(DATA_PLUGINS_CHANGED_EVENT));
      }
      setUserToggledFeeds(true);
      await refreshPlugins();
      setTradeNotice(enable ? t("Feeds started") : t("Feeds stopped"));
      if (enable) {
        void (async () => {
          const seen = new Set<string>();
          const targets: { venue: string; symbol: string }[] = [];
          const pushTarget = (venue?: string, symbol?: string) => {
            const v = (venue ?? "").trim().toLowerCase();
            const s = (symbol ?? "").trim();
            if (!v || !s) return;
            const k = `${v}|${s}`;
            if (seen.has(k) || targets.length >= 10) return;
            seen.add(k);
            targets.push({ venue: v, symbol: s });
          };
          if (activeTile) pushTarget(activeTile.venue, activeTile.symbol);
          for (const tile of visibleTiles) {
            pushTarget(tile.venue, tile.symbol);
          }
          try {
            const lists = await fetchWatchlists(core);
            for (const wl of lists) {
              for (const item of wl.items) {
                pushTarget(item.venue, item.symbol);
              }
            }
          } catch {
            // Best-effort watchlist lookup for historical warmup.
          }
          if (targets.length > 0) {
            await backfillMarketCandles(core, {
              targets,
              intervals: ["15m", "1h", "4h", "1d"],
              barsPerInterval: 300,
            }).catch(() => {});
          }
        })();
      }
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Failed to update feeds"),
      );
    } finally {
      setFeedsBusy(false);
    }
  }
  const activeExchangeChoices = (enabledExchanges ?? []).filter((v) =>
    isActiveTradeVenue(v),
  );
  const venueChoices =
    activeExchangeChoices.length > 0
      ? activeExchangeChoices
      : [...ACTIVE_TRADE_VENUES];
  void venueChoices;
  const chartVenueChoices = useMemo(() => {
    const enabled = (enabledExchanges ?? []).filter((v) =>
      (ALL_CHART_VENUES as readonly string[]).includes(v.trim().toLowerCase()),
    );
    return enabled.length > 0
      ? Array.from(new Set([...enabled, ...ALL_CHART_VENUES]))
      : [...ALL_CHART_VENUES];
  }, [enabledExchanges]);
  const hasLiveAccount = accounts.some((a) => a.executionMode === "live");
  const openPositionsTotal = selectedVenueAccount
    ? venuePositions.length
    : openPaperPositions.length;
  const openOrdersTotal = useMemo(() => {
    if (!selectedVenueAccount) return activeOrdersCount;
    const venueOrderIdSet = new Set(
      venueOrders.map((o) => String(o.orderId || "").trim()).filter(Boolean),
    );
    const unlinkedPlans = (trade?.plans ?? []).filter((p) => {
      if (
        p.status !== "active" &&
        p.status !== "pending" &&
        p.status !== "queued"
      ) {
        return false;
      }
      if (
        !p.simulated &&
        venueOrderIdSet.has(String(p.venueOrderId || "").trim())
      ) {
        return false;
      }
      return true;
    }).length;
    return venueOrders.length + unlinkedPlans;
  }, [selectedVenueAccount, venueOrders, trade?.plans, activeOrdersCount]);
  const activeBotsCount = bots.filter((b) => b.status === "running").length;
  const equityDisplay = selectedVenueAccount
    ? formatCurrencyUSD(selectedVenueAccount.accountValueUsd || 0)
    : paperAccount
      ? formatCurrencyUSD(paperAccount.equityUsd)
      : "—";
  const killActive = Boolean(trade?.killSwitchActive);
  const activeInstrument = useMemo(() => {
    if (!activeTile) return null;
    const vLow = activeTile.venue.trim().toLowerCase();
    if (vLow === "hyperliquid") {
      const safeActiveCoinId = effectiveHyperliquidTileCoinId(activeTile);
      return (
        hlInstruments.find((it) =>
          matchInstrumentSymbol(
            "hyperliquid",
            activeTile.symbol,
            it.symbol,
            safeActiveCoinId,
            it.coinId,
          ),
        ) ?? null
      );
    }
    if (vLow === "lighter") {
      return (
        lighterInstruments.find((it) =>
          matchInstrumentSymbol("lighter", activeTile.symbol, it.symbol),
        ) ?? null
      );
    }
    return null;
  }, [activeTile, hlInstruments, lighterInstruments]);

  const activeSolanaMint = useMemo(() => {
    if (!activeTile || activeTile.venue.trim().toLowerCase() !== "solana") {
      return "";
    }
    const clean = activeTile.symbol.trim();
    if (BASE58_MINT_RE.test(clean)) return clean;
    const base = clean.toUpperCase().replace(/[-/]?USD[TC]?$|[-/]?PERP$/i, "");
    return SOLANA_COMMON_TOKENS.find((tk) => tk.symbol === base)?.mint || "";
  }, [activeTile]);

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !activeSolanaMint ||
      solanaMetaByMint[activeSolanaMint]
    ) {
      return;
    }
    let alive = true;
    void lookupSolanaTokenMeta(core, [activeSolanaMint])
      .then((res) => {
        if (!alive) return;
        const hit = res.tokens?.[activeSolanaMint];
        if (hit) {
          setSolanaMetaByMint((prev) => ({
            ...prev,
            [activeSolanaMint]: hit,
          }));
          if (hit.priceUsd && hit.priceUsd > 0) {
            livePriceStore.updatePrice(
              "solana",
              activeSolanaMint,
              hit.priceUsd,
              {
                change24hPct: hit.change24hPct ?? undefined,
                source: "rest",
              },
            );
          }
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [activeSolanaMint, core, solanaMetaByMint]);

  const activeSolanaMeta: SolanaTokenMeta | null = useMemo(() => {
    if (!activeSolanaMint) return null;
    const cached = solanaMetaByMint[activeSolanaMint];
    const held = solanaBalance?.tokens?.find(
      (tk) => tk.mint === activeSolanaMint,
    );
    if (cached && held) {
      return {
        ...cached,
        logoUri: cached.logoUri || held.logoUri || "",
        priceUsd: cached.priceUsd ?? held.priceUsd,
        verified: cached.verified ?? held.verified,
        change24hPct: cached.change24hPct ?? held.change24hPct,
        freezeAuthorityDisabled:
          cached.freezeAuthorityDisabled ?? held.freezeAuthorityDisabled,
      };
    }
    if (cached) return cached;
    if (held) {
      return {
        mint: held.mint,
        symbol: held.symbol || "",
        name: held.name || held.symbol || "",
        decimals: held.decimals ?? 9,
        tokenProgram: "spl",
        logoUri: held.logoUri || "",
        priceUsd: held.priceUsd,
        change24hPct: held.change24hPct,
        verified: held.verified,
        freezeAuthorityDisabled: held.freezeAuthorityDisabled,
      };
    }
    return null;
  }, [activeSolanaMint, solanaBalance?.tokens, solanaMetaByMint]);

  const activeSolanaWalletId = selectedAccountId.startsWith("@wallet:")
    ? selectedAccountId.slice("@wallet:".length)
    : "all";

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !activeTile ||
      activeTile.venue.trim().toLowerCase() !== "solana" ||
      !activeSolanaMint
    ) {
      setActiveSolanaAudit(null);
      return;
    }
    let cancelled = false;
    const wid =
      activeSolanaWalletId && activeSolanaWalletId !== "all"
        ? activeSolanaWalletId
        : undefined;
    void fetchSolanaTokenAudit(core, activeSolanaMint, wid)
      .then((audit) => {
        if (!cancelled) setActiveSolanaAudit(audit);
      })
      .catch(() => {
        if (!cancelled) setActiveSolanaAudit(null);
      });
    return () => {
      cancelled = true;
    };
  }, [
    core.mode,
    core.request,
    activeTile?.venue,
    activeSolanaMint,
    activeSolanaWalletId,
  ]);

  const handleRefreshSolanaAudit = useCallback(async () => {
    if (core.mode !== "ready" || !activeSolanaMint) return;
    setSolanaAuditBusy(true);
    try {
      const wid =
        activeSolanaWalletId && activeSolanaWalletId !== "all"
          ? activeSolanaWalletId
          : undefined;
      const audit = await fetchSolanaTokenAudit(
        core,
        activeSolanaMint,
        wid,
        true,
      );
      setActiveSolanaAudit(audit);
    } catch {
      // non-fatal
    } finally {
      setSolanaAuditBusy(false);
    }
  }, [core.mode, core.request, activeSolanaMint, activeSolanaWalletId]);

  useEffect(() => {
    const onWorkspaceRefresh = () => {
      clearInstrumentsCache();
      if (activeTile) {
        candleSeriesCache.invalidatePrefix(
          `${activeTile.venue.trim().toLowerCase()}|`,
        );
      }
      setRefreshNonce((n) => n + 1);
      void refreshHlCatalog(true);
      void refreshTrade();
      if (selectedVenueAccount?.id) {
        void refreshVenueAccountState(selectedVenueAccount.id);
      }
    };
    window.addEventListener("fased:workspace-refresh", onWorkspaceRefresh);
    return () =>
      window.removeEventListener("fased:workspace-refresh", onWorkspaceRefresh);
  }, [
    activeTile,
    refreshHlCatalog,
    refreshTrade,
    refreshVenueAccountState,
    selectedVenueAccount?.id,
  ]);

  useEffect(() => {
    if (preferences.shortcuts.trade === false) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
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
      if (document.querySelector('[role="dialog"]')) return;
      const lower = e.key.toLowerCase();
      if (lower === "b" || lower === "s") {
        e.preventDefault();
        openRightDockTab("trade");
        setPrefillSide({
          side: lower === "b" ? "buy" : "sell",
          nonce: Date.now(),
        });
        qtyInputRef.current?.focus();
        return;
      }
      if (
        lower === "m" &&
        activeTile &&
        activeTile.venue.trim().toLowerCase() === "solana"
      ) {
        e.preventDefault();
        updateTile({
          ...activeTile,
          priceMode: activeTile.priceMode === "mcap" ? "price" : "mcap",
        });
        return;
      }
      if (/^[1-6]$/.test(e.key) && activeTile) {
        const iv = PRIMARY_CHART_INTERVALS[Number(e.key) - 1];
        if (iv) {
          e.preventDefault();
          updateTile({ ...activeTile, interval: iv });
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [activeTile, preferences.shortcuts.trade]);

  useEffect(() => {
    if (core.mode !== "ready") return;
    let active = true;
    const load = () => {
      fetchWatchlists(core)
        .then((res) => {
          if (active) setWatchlists(res);
        })
        .catch(() => {});
    };
    load();
    window.addEventListener("fased:watchlists-updated", load);
    return () => {
      active = false;
      window.removeEventListener("fased:watchlists-updated", load);
    };
  }, [core.mode, core.request]);

  if (core.mode !== "ready") {
    return (
      <section className="wt wt-pane-shell trd-shell" aria-label={t("Trade")}>
        <div className="trd-disconnected-card">
          <h1>{t("Trade")}</h1>
          <button
            type="button"
            className="primary"
            onClick={() => openSettingsModal("security")}
          >
            {t("Connect")}
          </button>
        </div>
      </section>
    );
  }

  const activeWatchlist = watchlists[0] ?? {
    id: "core-desk",
    name: "Core Desk",
    sections: [...DEFAULT_WATCHLIST_SECTIONS],
    items: DEFAULT_WATCHLIST_ITEMS.map((x) => ({ ...x })),
  };
  const isActiveWatchlisted = Boolean(
    activeTile &&
    activeWatchlist.items.some(
      (x) =>
        x.venue.toLowerCase() === activeTile.venue.toLowerCase() &&
        (activeTile.venue.toLowerCase() === "solana"
          ? x.symbol === activeTile.symbol
          : x.symbol.toLowerCase() === activeTile.symbol.toLowerCase()),
    ),
  );

  async function handleToggleWatchlist() {
    if (!activeTile || core.mode !== "ready" || watchlistBusy) return;
    setWatchlistBusy(true);
    try {
      const venueLow = activeTile.venue.toLowerCase();
      const sym = activeTile.symbol;
      const matches = (x: WatchlistItem) =>
        x.venue.toLowerCase() === venueLow &&
        (venueLow === "solana"
          ? x.symbol === sym
          : x.symbol.toLowerCase() === sym.toLowerCase());
      const nextItems = isActiveWatchlisted
        ? activeWatchlist.items.filter((x) => !matches(x))
        : [
            ...activeWatchlist.items.filter((x) => !matches(x)),
            {
              venue: activeTile.venue,
              symbol: sym,
              label:
                venueLow === "solana"
                  ? activeSolanaMeta?.symbol || activeTile.label
                  : activeTile.label,
              interval: activeTile.interval,
              style: activeTile.style,
              section: inferWatchlistSection(activeTile.venue, sym),
            },
          ];
      const saved = await saveWatchlist(core, {
        ...activeWatchlist,
        items: nextItems,
      });
      setWatchlists((prev) => [saved, ...prev.slice(1)]);
      window.dispatchEvent(new Event("fased:watchlists-updated"));
    } catch {
      /* ignore */
    } finally {
      setWatchlistBusy(false);
    }
  }

  return (
    <section className="wt wt-pane-shell trd-shell" aria-label={t("Trade")}>
      {!popoutPane && (
        <TradeHeaderBar
          t={t}
          activeTile={activeTile}
          activeInstrument={activeInstrument}
          activeSolanaMeta={activeSolanaMeta}
          enabledExchanges={chartVenueChoices}
          hlNetwork={hlNetwork}
          lighterNetwork={lighterNetwork}
          hlInstruments={hlInstruments}
          customFeeds={customFeeds}
          solanaBalance={solanaBalance}
          activeSolanaAudit={activeSolanaAudit}
          solanaAuditBusy={solanaAuditBusy}
          onRefreshSolanaAudit={handleRefreshSolanaAudit}
          showReferenceFeeds={Boolean(config.showReferenceFeeds)}
          onToggleReferenceFeeds={(show) =>
            setConfig((prev) => ({ ...prev, showReferenceFeeds: show }))
          }
          isWatchlisted={isActiveWatchlisted}
          onToggleWatchlist={() => void handleToggleWatchlist()}
          feedsActive={feedsActive}
          feedsBusy={feedsBusy}
          terminalTemplate={config.terminalTemplate ?? "compact"}
          freeform={Boolean(config.freeform)}
          customTemplates={wsStore.templates}
          onSelectTerminalTemplate={handleSelectTerminalTemplate}
          onResetLayout={() => {
            setConfig((prev) => ({
              ...prev,
              freeformLayout: undefined,
            }));
            if (!config.freeform) {
              update({ layoutPreset: "default" });
            }
            setFreeformResetNonce((n) => n + 1);
          }}
          onSaveCustomTemplate={(name) =>
            setWsStore((prev) => saveWorkspaceAsTemplate(prev, name))
          }
          onApplyCustomTemplate={(tplId) => {
            const target = wsStore.templates.find((item) => item.id === tplId);
            setWsStore((prev) => applyTemplateToActiveWorkspace(prev, tplId));
            if (target?.config.freeform) {
              setFreeformResetNonce((n) => n + 1);
            }
          }}
          onDeleteCustomTemplate={(tplId) =>
            setWsStore((prev) => deleteTemplate(prev, tplId))
          }
          onAddPane={handleAddOrFocusPane}
          addPaneMenuNonce={addPaneMenuNonce}
          workspaceBarOpen={wsStore.compactTabs}
          onToggleWorkspaceBar={() =>
            setWsStore((prev) => toggleCompactTabs(prev))
          }
          workspaceMenu={
            <TradeWorkspaceMenu
              store={wsStore}
              layout={config.layout}
              layoutPreset={preferences.layoutPreset}
              freeform={Boolean(config.freeform)}
              syncCrosshair={config.syncCrosshair}
              syncSymbol={Boolean(config.syncSymbol)}
              syncInterval={Boolean(config.syncInterval)}
              linkGroup={(config.linkGroup as TradeLinkGroup) ?? "none"}
              onSetLayout={setLayout}
              onSetLayoutPreset={(nextPreset) => {
                update({ layoutPreset: nextPreset });
                setConfig((prev) =>
                  prev.freeform ? { ...prev, freeform: false } : prev,
                );
              }}
              onToggleCrosshair={() =>
                setConfig((prev) => ({
                  ...prev,
                  syncCrosshair: !prev.syncCrosshair,
                }))
              }
              onToggleSyncSymbol={() =>
                setConfig((prev) => ({
                  ...prev,
                  syncSymbol: !prev.syncSymbol,
                }))
              }
              onToggleSyncInterval={() =>
                setConfig((prev) => ({
                  ...prev,
                  syncInterval: !prev.syncInterval,
                }))
              }
              onSetLinkGroup={(group) =>
                setConfig((prev) => ({
                  ...prev,
                  linkGroup: group,
                }))
              }
              onResetAllWorkspaces={() => {
                setWsStore((prev) => resetAllWorkspaces(prev));
                setFreeformResetNonce((n) => n + 1);
              }}
              onImportBackup={(raw) => {
                const res = importWorkspaceStoreJson(raw, wsStore);
                if (!res.ok) return { ok: false, error: res.error };
                setWsStore(res.store);
                return { ok: true };
              }}
            />
          }
          killSwitchActive={killActive}
          tradeBusy={tradeBusy}
          coreReady={core.mode === "ready"}
          onSelectMarket={async (sel) => {
            if (!activeTile) return;
            const vLow = sel.venue.trim().toLowerCase();
            const pluginId = pluginIdForMarketVenue(vLow);
            if (
              core.mode === "ready" &&
              vLow &&
              vLow !== "custom" &&
              (!enabledExchanges ||
                (!enabledExchanges.includes(vLow) &&
                  !enabledExchanges.includes(pluginId)))
            ) {
              await updateDataPlugin(core, pluginId, {
                enabled: true,
                dataFeedEnabled: true,
              }).catch(() => {});
              setEnabledExchanges((prev) => {
                const base = prev ? [...prev] : [];
                if (!base.includes(vLow)) base.push(vLow);
                if (!base.includes(pluginId)) base.push(pluginId);
                return base;
              });
            }
            updateTile({
              ...activeTile,
              venue: sel.venue,
              symbol: sel.symbol,
              coinId: sel.coinId,
              label: sel.label,
              pool: undefined,
              ...(sel.venue !== "solana" ? { priceMode: undefined } : {}),
            });
          }}
          onToggleFeeds={(enable) => void handleToggleFeeds(enable)}
          onToggleKill={(active) => void handleToggleKill(active)}
        />
      )}

      {!popoutPane && (
        <TradeWorkspaceCompactTabs
          store={wsStore}
          onSelect={(id) =>
            setWsStore((prev) => selectTradeWorkspace(prev, id))
          }
          onCreate={() =>
            setWsStore((prev) =>
              toggleCompactTabs(createTradeWorkspace(prev), true),
            )
          }
          onDuplicate={(id) =>
            setWsStore((prev) =>
              toggleCompactTabs(duplicateTradeWorkspace(prev, id), true),
            )
          }
          onRename={(id, name) =>
            setWsStore((prev) => renameTradeWorkspace(prev, id, name))
          }
          onDelete={(id) =>
            setWsStore((prev) => deleteTradeWorkspace(prev, id))
          }
          onHideBar={() => setWsStore((prev) => toggleCompactTabs(prev, false))}
        />
      )}

      <div className="trd-body">
        <TradeTerminalGrid
          t={t}
          config={config}
          layoutPreset={preferences.layoutPreset}
          workspaceId={activeWorkspace.id}
          freeform={Boolean(config.freeform)}
          terminalTemplate={config.terminalTemplate ?? "compact"}
          freeformResetNonce={freeformResetNonce}
          freeformFocusPane={freeformFocusPane}
          onSaveFreeformLayout={(nextLayout) =>
            setConfig((prev) => ({
              ...prev,
              freeformLayout: nextLayout,
            }))
          }
          onAddFreeformChartTile={addFreeformChartTile}
          onRemoveFreeformChartTile={removeFreeformChartTile}
          onOpenAddPane={() => setAddPaneMenuNonce((n) => n + 1)}
          onResetFreeform={() => {
            setConfig((prev) => ({
              ...prev,
              freeform: true,
              freeformLayout: undefined,
            }));
            setFreeformResetNonce((n) => n + 1);
          }}
          onSelectTerminalTemplate={handleSelectTerminalTemplate}
          deribitEnabled={deribitEnabled}
          onEnableDeribit={() => void handleEnableDeribit()}
          onReplayJournalEntry={(entry) => {
            const v =
              entry.venue && entry.venue !== "paper"
                ? entry.venue
                : activeTile?.venue || "hyperliquid";
            if (activeTile) {
              updateTile({
                ...activeTile,
                venue: v,
                symbol: entry.symbol,
                coinId: undefined,
                label: entry.symbol,
                pool: undefined,
              });
            }
            setJournalReplayOverlay({
              id: entry.id,
              venue: v,
              symbol: entry.symbol,
              side: entry.side,
              entryPrice: entry.entryPrice,
              exitPrice: entry.exitPrice,
              stopPrice: entry.stopPrice,
              targetPrice: entry.targetPrice,
              pnlUsd: entry.pnlUsd,
              pnlR: entry.pnlR ?? 0,
              createdAt: entry.createdAt,
              closedAt: entry.closedAt,
            });
          }}
          popoutPane={popoutPane}
          popoutTileId={popoutTileId}
          activeTile={activeTile}
          visibleTiles={visibleTiles}
          enabledExchanges={chartVenueChoices}
          hlNetwork={
            activeTile?.venue.trim().toLowerCase() === "lighter"
              ? lighterNetwork
              : hlNetwork
          }
          hlInstruments={hlInstruments}
          activeInstrument={activeInstrument}
          activeSolanaMeta={activeSolanaMeta}
          activeSolanaAudit={activeSolanaAudit}
          solanaAuditBusy={solanaAuditBusy}
          onRefreshSolanaAudit={handleRefreshSolanaAudit}
          customFeeds={customFeeds}
          activeByokProviders={activeByokProviders}
          activeSolanaWalletId={activeSolanaWalletId}
          swapMarkerRefreshNonce={swapMarkerRefreshNonce}
          refreshNonce={refreshNonce}
          qtyInputRef={qtyInputRef}
          isZeroState={isZeroState}
          feedsChecking={feedsChecking}
          feedsBusy={feedsBusy}
          streamClient={streamClient}
          crosshairBus={crosshairBusRef.current ?? undefined}
          labScripts={labScripts}
          paperAccount={selectedAccountId === "paper" ? paperAccount : null}
          openPaperPositions={
            selectedAccountId === "paper" ? openPaperPositions : []
          }
          trade={
            trade
              ? {
                  ...trade,
                  plans: selectedVenueAccount
                    ? trade.plans.filter((p) => !p.simulated)
                    : selectedAccountId === "paper"
                      ? trade.plans.filter((p) => p.simulated)
                      : [],
                  paperFills:
                    selectedAccountId === "paper" ? trade.paperFills : [],
                  paperSpotBalances:
                    selectedAccountId === "paper"
                      ? trade.paperSpotBalances
                      : [],
                  paperFunding:
                    selectedAccountId === "paper" ? trade.paperFunding : [],
                }
              : null
          }
          accounts={accounts}
          solanaTriggers={
            selectedAccountId.startsWith("@wallet:") ? solanaTriggers : []
          }
          tradingTasks={tradingTasks}
          tasksPulseNonce={tasksPulseNonce}
          pendingApprovalCount={pendingApprovalCount}
          solanaBalance={
            selectedAccountId.startsWith("@wallet:") ? solanaBalance : null
          }
          solanaPnL={
            selectedAccountId.startsWith("@wallet:") ? solanaPnL : null
          }
          solanaFills={
            selectedAccountId.startsWith("@wallet:") ? solanaFills : []
          }
          allSolanaWallets={solanaWallets}
          quickSellPreset={quickSellPreset}
          selectedAccountId={selectedAccountId}
          selectedVenueAccount={selectedVenueAccount}
          subAccounts={
            selectedVenueAccount?.accountType === "hyperliquid_api"
              ? hlSubAccounts
              : []
          }
          selectedVaultAddress={
            selectedVenueAccount?.accountType === "hyperliquid_api"
              ? activeHlVault
              : ""
          }
          onChangeVaultAddress={
            selectedVenueAccount?.accountType === "hyperliquid_api"
              ? setActiveHlVault
              : undefined
          }
          venueAccounts={venueAccounts}
          venuePositions={selectedVenueAccount ? venuePositions : []}
          venueOrders={selectedVenueAccount ? venueOrders : []}
          venueOrderHistory={selectedVenueAccount ? venueOrderHistory : []}
          spotBalances={hlSpotBalances}
          intelEvents={intelEvents}
          showEvents={showEvents}
          onToggleEvents={() => setShowEvents((v) => !v)}
          initialSolanaMint={initialSolanaMint}
          prefillPrice={prefillPrice}
          prefillSide={prefillSide}
          prefillBracket={prefillBracket}
          accountEquityUsd={
            selectedVenueAccount?.accountValueUsd ||
            paperAccount?.equityUsd ||
            10000
          }
          tradeBusy={tradeBusy}
          submittingOrder={submittingOrder}
          optimisticOrders={optimisticOrders}
          pendingCancelIds={pendingCancelIds}
          onSelectActiveTile={(tileId) =>
            setConfig((prev) =>
              prev.activeTileId === tileId
                ? prev
                : { ...prev, activeTileId: tileId },
            )
          }
          onUpdateTile={updateTile}
          onAddDrawing={addDrawing}
          onUpdateDrawing={updateDrawingPrice}
          onUpdateDrawingFull={updateDrawingFull}
          onDeleteDrawing={deleteSingleDrawing}
          onUndoDrawing={undoDrawings}
          onRedoDrawing={redoDrawings}
          drawingHistoryTick={drawingHistoryTick}
          canUndoDrawing={(tile) =>
            (drawingHistoryRef.current[
              symbolOverlayKey(tile.venue, tile.symbol)
            ]?.past.length ?? 0) > 0
          }
          canRedoDrawing={(tile) =>
            (drawingHistoryRef.current[
              symbolOverlayKey(tile.venue, tile.symbol)
            ]?.future.length ?? 0) > 0
          }
          onApplyModifyLine={handleApplyModifyLine}
          onAddPaperOrder={addPaperOrder}
          onClearOverlays={clearOverlays}
          onLoadWatchlistItem={(item) => void loadWatchlistItem(item)}
          onOpenNewsEvent={handleOpenNewsEvent}
          onCreateTaskFromEvent={handleCreateTaskFromEvent}
          onToggleFeeds={(enable) => void handleToggleFeeds(enable)}
          onChangeOrderflowTab={(nextTab: OrderflowTab) =>
            setConfig((prev) => ({ ...prev, orderflowTab: nextTab }))
          }
          onEvaluateTrades={() => void handleEvaluateTrades()}
          onCancelTrade={(plId) => void handleCancelTrade(plId)}
          onCancelVenueOrder={(acctId, ordId, sym) =>
            void handleCancelVenueOrder(acctId, ordId, sym)
          }
          onCancelAllVenueOrders={
            isActiveVenueApi ? handleCancelAllVenueOrders : undefined
          }
          onUpdateIsolatedMargin={
            isActiveVenueApi ? handleUpdateIsolatedMargin : undefined
          }
          onScheduleHyperliquidCancel={
            isActiveVenueApi ? handleScheduleHyperliquidCancel : undefined
          }
          onCloseVenuePosition={handleCloseVenuePosition}
          onReverseVenuePosition={handleReverseVenuePosition}
          onLimitPartialClose={handleLimitPartialClose}
          rightDockTab={rightDock.tab}
          rightDockOpen={rightDock.open}
          onSelectRightDockTab={toggleRightDockTab}
          onToggleRightDockOpen={() =>
            setRightDock((prev) => ({ ...prev, open: !prev.open }))
          }
          wsStore={wsStore}
          onSetLayout={setLayout}
          onSetLayoutPreset={(nextPreset) => {
            update({ layoutPreset: nextPreset });
            setConfig((prev) =>
              prev.freeform ? { ...prev, freeform: false } : prev,
            );
          }}
          onSetFreeform={(enabled) =>
            setConfig((prev) =>
              Boolean(prev.freeform) === enabled
                ? prev
                : { ...prev, freeform: enabled },
            )
          }
          onToggleCrosshair={() =>
            setConfig((prev) => ({
              ...prev,
              syncCrosshair: !prev.syncCrosshair,
            }))
          }
          onToggleSyncSymbol={() =>
            setConfig((prev) => ({
              ...prev,
              syncSymbol: !prev.syncSymbol,
            }))
          }
          onToggleSyncInterval={() =>
            setConfig((prev) => ({
              ...prev,
              syncInterval: !prev.syncInterval,
            }))
          }
          onSetLinkGroup={(group) =>
            setConfig((prev) => ({
              ...prev,
              linkGroup: group,
            }))
          }
          onApplyTemplate={(tplId) => {
            const target = wsStore.templates.find((item) => item.id === tplId);
            setWsStore((prev) => applyTemplateToActiveWorkspace(prev, tplId));
            if (target?.config.freeform) {
              setFreeformResetNonce((n) => n + 1);
            }
          }}
          onOpenDataApis={() => navigate("data/exchanges")}
          mainnetLiveEnabled={mainnetLiveEnabled}
          mainnetLiveForbidden={mainnetLiveForbidden}
          onEnableWalletLive={handleEnableSelectedWalletLive}
          onRefreshTasks={() => void refreshTradingTasks()}
          onOpenTasksWorkspace={() => {
            const tileSym = activeTile?.symbol || "BTC";
            const tileVenue = activeTile?.venue || "hyperliquid";
            let walletHandle = "paper";
            if (selectedVenueAccount) {
              walletHandle = `@venue:${selectedVenueAccount.id}`;
            } else if (selectedAccountId.startsWith("@wallet:")) {
              const wid = selectedAccountId.slice("@wallet:".length);
              const matchedSol = solanaWallets.find((w) => w.id === wid);
              walletHandle = matchedSol?.handle
                ? `@wallet:${matchedSol.handle}`
                : selectedAccountId;
            }
            setTaskComposerDraft({
              goalDomain: "trading",
              name: `${cleanDisplayTicker(tileSym)} Strategy`,
              venue: tileVenue,
              symbol: tileSym,
              walletHandle,
            });
            if (core.mode === "ready") {
              if (!taskLibraries) {
                void listTaskLibraries(core)
                  .then((libs) => {
                    if (mountedRef.current) setTaskLibraries(libs);
                  })
                  .catch(() => {});
              }
              void listWalletClusters(core)
                .then((res) => {
                  if (mountedRef.current) setTaskClusters(res.clusters ?? []);
                })
                .catch(() => {});
              void listEVMWallets(core)
                .then((res) => {
                  if (mountedRef.current) setTaskEvmWallets(res.wallets ?? []);
                })
                .catch(() => {});
            }
          }}
          onOpenStrategies={() => navigate("strategies")}
          onOpenJournal={() => navigate("journal")}
          onOpenNews={() => navigate("news/intel")}
          venueFills={venueFills}
          venueFunding={venueFunding}
          venueTwapFills={venueTwapFills}
          venueTwapStates={venueTwapStates}
          dmsExpiresAtMs={hlDmsExpiresAtMs}
          onOpenHlFunding={
            selectedVenueAccount?.accountType === "hyperliquid_api"
              ? (tab) => setHlFundingModalTab(tab)
              : undefined
          }
          onBottomDockTabChange={(tab) => setActiveBottomDockTab(tab)}
          onModifyVenueOrder={handleModifyVenueOrder}
          onCancelAllOrders={handleCancelAllOrders}
          onEditPositionTPSL={handleEditPositionTPSL}
          onCancelTwapOrder={handleCancelTwapOrder}
          onInstantSellSolanaToken={handleInstantSellSolanaToken}
          onPickPrice={(price, side) => {
            openRightDockTab("trade");
            setPrefillPrice({ price, side, nonce: Date.now() });
            broadcastBusRef.current?.post({
              type: "pick_price",
              price,
              side,
              venue: activeTile?.venue,
              symbol: activeTile?.symbol,
            });
          }}
          onQuickSide={(side, price) => {
            openRightDockTab("trade");
            if (price && price > 0) {
              setPrefillPrice({ price, side, nonce: Date.now() });
            } else {
              setPrefillSide({ side, nonce: Date.now() });
            }
            qtyInputRef.current?.focus();
          }}
          onPrefillBracketOrder={(plan) => {
            openRightDockTab("trade");
            setPrefillBracket({ ...plan, nonce: Date.now() });
            qtyInputRef.current?.focus();
          }}
          onNotifyBanner={(msg) => setTradeNotice(msg)}
          backtestOverlay={backtestOverlay}
          onClearBacktestOverlay={() => setBacktestOverlay(null)}
          journalReplayOverlay={journalReplayOverlay}
          onClearJournalReplayOverlay={() => setJournalReplayOverlay(null)}
          onSelectSolanaChartToken={handleSelectSolanaChartToken}
          onQuickSellSolanaToken={(mint, pct) => {
            openRightDockTab("trade");
            setQuickSellPreset({ mint, pct, nonce: Date.now() });
          }}
          onToggleSolanaTrigger={(id, st) =>
            void handleToggleSolanaTrigger(id, st)
          }
          onCancelSolanaTrigger={(id) => void handleCancelSolanaTrigger(id)}
          onDeleteSolanaTrigger={(id) => void handleDeleteSolanaTrigger(id)}
          onReconcileSolanaTriggers={() => void handleReconcileSolanaTriggers()}
          onClosePaperPosition={(posId, qty) =>
            void handleClosePaperPosition(posId, qty)
          }
          onReversePaperPosition={(posId) =>
            void handleReversePaperPosition(posId)
          }
          onUpdatePaperAccount={handleUpdatePaperAccount}
          onResetPaperAccount={handleResetPaperAccount}
          onBotAction={(bId, act) => void handleBotAction(bId, act)}
          onDeleteBot={(bId) => void handleDeleteBot(bId)}
          onOpenIndicators={() => navigate("strategies/indicators")}
          onOpenWorkflowGrid={() => navigate("strategies")}
          onOpenUploadData={(tgt) => setUploadModalTarget(tgt)}
          onOpenCopilotChat={(title, prompt) =>
            launchChatPrompt({
              profileId: agents.profileId || "trading-analyst",
              title,
              prompt,
            })
          }
          onAddOrFocusPane={handleAddOrFocusPane}
          onAccountChange={(nextId) => setSelectedAccountId(nextId)}
          onManageWallets={() =>
            navigate(
              selectedAccountId.startsWith("venue:") ||
                (!selectedAccountId.startsWith("@wallet:") &&
                  (activeTile?.venue === "hyperliquid" ||
                    activeTile?.venue === "lighter"))
                ? "wallets/api"
                : "wallets/solana",
            )
          }
          onClearJupiterQuote={() => {}}
          onSubmitTrade={(req) => void handleSubmitTrade(req)}
          onQuoteJupiterSwap={(req) => handleQuoteJupiterSwap(req)}
          onExecuteJupiterSwap={(req) => void handleExecuteJupiterSwap(req)}
          onBatchSolanaSwap={handleBatchSolanaSwap}
          onCreateSolanaTrigger={(req) => handleCreateSolanaTrigger(req)}
          onUpdateHyperliquidLeverage={
            isActiveVenueApi ? handleUpdateHyperliquidLeverage : undefined
          }
          onApproveBuilderFee={
            selectedVenueAccount?.accountType === "hyperliquid_api"
              ? handleApproveBuilderFee
              : undefined
          }
          onChangeLighterTier={
            selectedVenueAccount?.accountType === "lighter_api"
              ? handleChangeLighterTier
              : undefined
          }
          onApproveLighterIntegrator={
            selectedVenueAccount?.accountType === "lighter_api"
              ? handleApproveLighterIntegrator
              : undefined
          }
          onSubmitHyperliquidBatch={
            isActiveVenueApi ? handleSubmitHyperliquidBatch : undefined
          }
          onSubmitHyperliquidTwap={
            isActiveVenueApi ? handleSubmitHyperliquidTwap : undefined
          }
        />
      </div>

      <WorkspaceTelemetry
        left={
          <>
            <StatusDotRail
              items={[
                {
                  id: "trading",
                  label: t("Trading"),
                  tone: killActive ? "danger" : hasLiveAccount ? "ok" : "muted",
                  tooltip: `${t("Trading")} · ${
                    killActive
                      ? t("Kill switch")
                      : hasLiveAccount
                        ? t("Live execution")
                        : t("Paper mode")
                  }`,
                  alertText: killActive ? t("Kill switch") : undefined,
                  onClick: () => navigate("wallets/api"),
                },
              ]}
            />
            {activeTile && (
              <span className="wt-tbar-item f-mono">
                <b>
                  {activeTile.venue.trim().toLowerCase() === "solana" &&
                  activeSolanaMeta?.symbol
                    ? activeSolanaMeta.symbol
                    : cleanDisplayTicker(activeTile.symbol, activeTile.label)}
                </b>
                <span>{venueDisplayName(activeTile.venue)}</span>
              </span>
            )}
            <span className="wt-tbar-item f-mono">
              {t("Positions")} <b>{openPositionsTotal}</b>
            </span>
            <span className="wt-tbar-item f-mono">
              {t("Orders")} <b>{openOrdersTotal}</b>
            </span>
            <span className="wt-tbar-item f-mono">
              {t("Bots")} <b>{activeBotsCount}</b>
            </span>
          </>
        }
        right={
          <>
            <span className="wt-tbar-item f-mono">
              {t("Equity")} <b>{equityDisplay}</b>
            </span>
            {enabledExchanges !== null && (
              <button
                type="button"
                className="wt-tbar-btn f-mono"
                onClick={() => navigate("data/exchanges")}
              >
                {t("Feeds")} <b>{enabledExchanges.length}</b>
              </button>
            )}
            <LiveTerminalClock />
          </>
        }
      />

      {pendingSwapReview?.quote.review && (
        <div
          className="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label={t("Swap Simulation Preview")}
          data-testid="trade-swap-review-modal"
          onClick={() => setPendingSwapReview(null)}
        >
          <div
            className="modal-card trd-swap-review-card"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="modal-head">
              <h3>{t("Swap Simulation Preview")}</h3>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Close")}
                onClick={() => setPendingSwapReview(null)}
              >
                <X size={14} aria-hidden="true" />
              </button>
            </div>
            <div className="modal-body" style={{ display: "grid", gap: 10 }}>
              <SimulationDiffCard
                review={pendingSwapReview.quote.review}
                t={t}
              />
              <div className="wt-sim-deltas">
                {pendingSwapReview.summary.map((row) => (
                  <div key={row.label} className="wt-sim-delta-row">
                    <span className="wt-wmeta-note">{row.label}</span>
                    <strong className={row.mono ? "f-mono" : undefined}>
                      {row.value}
                    </strong>
                  </div>
                ))}
              </div>
            </div>
            <div className="modal-foot">
              <button
                type="button"
                className="secondary"
                onClick={() => setPendingSwapReview(null)}
              >
                {t("Cancel")}
              </button>
              <button
                type="button"
                className="primary"
                data-testid="trade-swap-review-confirm"
                disabled={tradeBusy}
                onClick={() => void handleConfirmPendingSwapReview()}
              >
                {t("Approve & Sign")}
              </button>
            </div>
          </div>
        </div>
      )}

      {hlFundingModalTab && selectedVenueAccount && (
        <HyperliquidFundingModal
          core={core}
          account={selectedVenueAccount}
          initialTab={hlFundingModalTab}
          runWithStepUp={async (action, walletId, summary, fn) => {
            let result: Awaited<ReturnType<typeof fn>> | null = null;
            const ok = await stepUp.runWithStepUp(
              action,
              walletId,
              async (tok) => {
                result = await fn(tok);
              },
              undefined,
              undefined,
              summary,
            );
            return ok ? result : null;
          }}
          onCompleted={(msg) => {
            setTradeNotice(msg);
            void refreshVenueAccountState(
              selectedVenueAccount.id,
              activeHlVault,
            );
          }}
          onClose={() => setHlFundingModalTab(null)}
        />
      )}

      <StepUpModal
        mode={stepUp.stepUpMode}
        summary={stepUp.stepUpSummary}
        technicalDetails={stepUp.stepUpTechDetails}
        technicalDetailsLabel={t("Technical details")}
        titleOverride={
          stepUp.stepUpMode === "step_up" ? t("Authorization") : undefined
        }
        passwordLabelOverride={
          stepUp.stepUpMode === "step_up"
            ? t("Confirm Owner Password")
            : undefined
        }
        submitLabelOverride={
          stepUp.stepUpMode === "step_up" ? t("Approve & Execute") : undefined
        }
        error={stepUp.stepUpError}
        password={stepUp.stepUpPassword}
        confirmPassword={stepUp.stepUpPasswordConfirm}
        securityPosture={null}
        passkeyEnabled={passkeyEnabled}
        busy={tradeBusy}
        t={t}
        onPasswordChange={(val) => {
          stepUp.setStepUpPassword(val);
          if (stepUp.stepUpError) stepUp.setStepUpError("");
        }}
        onConfirmPasswordChange={(val) => {
          stepUp.setStepUpPasswordConfirm(val);
          if (stepUp.stepUpError) stepUp.setStepUpError("");
        }}
        onSubmit={(e) => void stepUp.handleSubmitStepUp(e)}
        onSubmitPasskey={() => void stepUp.handleSubmitPasskeyStepUp()}
        onClose={stepUp.closeStepUpModal}
      />

      {vaultUnlockModal.open && (
        <VaultUnlockModal
          core={core}
          passkeyEnabled={passkeyEnabled}
          t={t}
          onClose={() => setVaultUnlockModal({ open: false, retry: null })}
          onUnlocked={async () => {
            const retry = vaultUnlockModal.retry;
            setVaultUnlockModal({ open: false, retry: null });
            setTradeError("");
            setTradeNotice(t("Signer vault unlocked."));
            if (retry) {
              await retry();
            }
          }}
        />
      )}
      {uploadModalTarget && (
        <HistoricalUploadModal
          initialVenue={uploadModalTarget.venue}
          initialSymbol={uploadModalTarget.symbol}
          initialInterval={uploadModalTarget.interval}
          onClose={() => setUploadModalTarget(null)}
          onUploaded={(res) => {
            candleSeriesCache.invalidatePrefix(`${res.venue}|`);
            setRefreshNonce((n) => n + 1);
            setUploadModalTarget(null);
            setTradeNotice(
              `${t("Imported")} ${res.barCount} ${res.venue.toUpperCase()} ${res.symbol} (${res.interval})`,
            );
          }}
        />
      )}
      {taskComposerDraft && (
        <Suspense fallback={null}>
          <TaskComposerModal
            initialMode="single"
            initialDraft={taskComposerDraft}
            libraries={taskLibraries}
            internalWallets={solanaWallets}
            walletClusters={taskClusters}
            evmWallets={taskEvmWallets}
            venueAccounts={venueAccounts}
            onClose={() => setTaskComposerDraft(null)}
            onCreateTask={async (input) => {
              const { workflowGraph, ...createPayload } = input;
              const created = await createUniversalTask(core, createPayload);
              if (workflowGraph && workflowGraph.nodes.length > 0) {
                await saveTaskGraph(core, created.id, workflowGraph);
              }
              setTaskComposerDraft(null);
              void refreshTradingTasks();
              setTradeNotice(`${t("Saved")}: ${created.name}`);
            }}
            onCreateWorkflow={async (req: SwarmRequest) => {
              const res = await createTaskSwarm(core, req);
              setTaskComposerDraft(null);
              void refreshTradingTasks();
              setTradeNotice(`${t("Saved")}: ${res.rootTask.name}`);
            }}
          />
        </Suspense>
      )}
      {walletPickerModal}
    </section>
  );
}

function LiveTerminalClock() {
  const [now, setNow] = useState<Date>(() => new Date());
  useEffect(() => {
    const id = window.setInterval(() => setNow(new Date()), 1000);
    return () => window.clearInterval(id);
  }, []);
  const pad = (n: number) => String(n).padStart(2, "0");
  const localStr = `${pad(now.getHours())}:${pad(now.getMinutes())}:${pad(now.getSeconds())}`;
  const utcStr = `${pad(now.getUTCHours())}:${pad(now.getUTCMinutes())}:${pad(now.getUTCSeconds())} UTC`;
  return (
    <span
      className="wt-tbar-item f-mono trd-live-clock"
      data-testid="trade-live-clock"
      title={utcStr}
    >
      {localStr}
    </span>
  );
}
