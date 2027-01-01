import type { TradeLayout } from "./useTradeLayout";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { type SummaryRow } from "../../components/wallets/StepUpModal";
import { type HyperliquidFundingTab } from "../../components/wallets/HyperliquidFundingModal";
import { useBrowserWalletPicker } from "../../components/wallets/BrowserWalletPickerModal";
import { useWalletStepUp } from "../../components/wallets/useWalletStepUp";
import {
  type HyperliquidSpotBalance,
  type HyperliquidSubAccountSummary,
  type HyperliquidTwapSliceFill,
  type HyperliquidTwapState,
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
  type WalletSolanaPnLResponse,
} from "../../wallets";
import { type EVMWallet } from "../../evm-wallets";
import { CrosshairBus } from "../../stream-store";
import { type IntelEvent } from "../../news";
import { type LabScript } from "../../quantlab-desk";
import {
  type ChartDrawing,
  type CustomFeedSummary,
  type FreeformPaneId,
  type Instrument,
  type Watchlist,
} from "../../market-data";
import {
  type OptimisticTradeOrder,
  type SolanaTrigger,
  type TradeAccountOption,
  type TradeBot,
  type TradeSnapshot,
} from "../../trade-engine";
import { type TaskLibraries, type UniversalTask } from "../../tasks";
import type { TaskComposerDraftSeed } from "../TaskComposerModal";
import type { BottomDockTab } from "../../components/trade/PositionsWidget";
import {
  loadRightDockState,
  type RightDockState,
} from "../../components/trade/pr5c2-helpers";
import { type TradeBroadcastBus } from "../../components/trade/trade-broadcast";
export function useTradeSession(tradeLayout: TradeLayout) {
  const { t, preferences, update } = useUI();
  const core = useCore();
  const {
    route,
    tradeSelection,
    streamClient,
    agents,
    navigate,
    openSettingsModal,
    launchChatPrompt,
    pushNotification,
  } = useWorkspace();

  const [feedsBusy, setFeedsBusy] = useState(false);
  const [userToggledFeeds, setUserToggledFeeds] = useState(false);

  const [showEvents, setShowEvents] = useState(true);
  const [enabledExchanges, setEnabledExchanges] = useState<string[] | null>(
    null,
  );
  const [intelEvents, setIntelEvents] = useState<IntelEvent[]>([]);
  const [labScripts, setLabScripts] = useState<LabScript[]>([]);
  const [trade, setTrade] = useState<TradeSnapshot | null>(null);
  const [accounts, setAccounts] = useState<TradeAccountOption[]>([]);
  const {
    selectedAccountId,
    activeHlVault,
    selectAccount: setSelectedAccountId,
    setActiveHlVault,
  } = tradeSelection;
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

  const drawingHistoryRef = useRef<
    Record<string, { past: ChartDrawing[][]; future: ChartDrawing[][] }>
  >({});
  const [drawingHistoryTick, setDrawingHistoryTick] = useState(0);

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
    trades: import("../../quantlab-desk").TradeFill[];
  } | null>(null);
  const [journalReplayOverlay, setJournalReplayOverlay] = useState<
    | import("../../components/trade/FasedChartAdapter").JournalReplayOverlayTrade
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
  const configRef = useRef(tradeLayout.config);
  configRef.current = tradeLayout.config;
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

  return {
    t,
    preferences,
    update,
    core,
    route,
    streamClient,
    agents,
    navigate,
    openSettingsModal,
    launchChatPrompt,
    feedsBusy,
    setFeedsBusy,
    userToggledFeeds,
    setUserToggledFeeds,
    showEvents,
    setShowEvents,
    enabledExchanges,
    setEnabledExchanges,
    intelEvents,
    setIntelEvents,
    labScripts,
    setLabScripts,
    trade,
    setTrade,
    accounts,
    setAccounts,
    selectedAccountId,
    setSelectedAccountId,
    initialSolanaMint,
    setInitialSolanaMint,
    solanaBalance,
    setSolanaBalance,
    solanaPnL,
    setSolanaPnL,
    solanaFills,
    setSolanaFills,
    activeSolanaAudit,
    setActiveSolanaAudit,
    solanaAuditBusy,
    setSolanaAuditBusy,
    pendingSwapReview,
    setPendingSwapReview,
    quickSellPreset,
    setQuickSellPreset,
    solanaTriggers,
    setSolanaTriggers,
    bots,
    setBots,
    tradingTasks,
    setTradingTasks,
    tasksPulseNonce,
    setTasksPulseNonce,
    pendingApprovalCount,
    setPendingApprovalCount,
    freeformResetNonce,
    setFreeformResetNonce,
    addPaneMenuNonce,
    setAddPaneMenuNonce,
    freeformFocusPane,
    setFreeformFocusPane,
    tradeBusy,
    setTradeBusy,
    setTradeError,
    setTradeNotice,
    pushNotification,
    resolveBrowserProvider,
    walletPickerModal,
    passkeyEnabled,
    setPasskeyEnabled,
    mainnetLiveEnabled,
    setMainnetLiveEnabled,
    mainnetLiveForbidden,
    setMainnetLiveForbidden,
    solanaWallets,
    setSolanaWallets,
    venueAccounts,
    setVenueAccounts,
    venuePositions,
    setVenuePositions,
    venueOrders,
    setVenueOrders,
    venueOrderHistory,
    setVenueOrderHistory,
    hlSpotBalances,
    setHlSpotBalances,
    venueFills,
    setVenueFills,
    venueFunding,
    setVenueFunding,
    venueTwapFills,
    setVenueTwapFills,
    venueTwapStates,
    setVenueTwapStates,
    hlDmsExpiresAtMs,
    setHlDmsExpiresAtMs,
    hlFundingModalTab,
    setHlFundingModalTab,
    activeBottomDockTab,
    setActiveBottomDockTab,
    rightDock,
    setRightDock,
    hlSubAccounts,
    setHlSubAccounts,
    drawingHistoryRef,
    drawingHistoryTick,
    setDrawingHistoryTick,
    activeHlVault,
    setActiveHlVault,
    hlInstruments,
    setHlInstruments,
    lighterInstruments,
    setLighterInstruments,
    watchlists,
    setWatchlists,
    watchlistBusy,
    setWatchlistBusy,
    customFeeds,
    setCustomFeeds,
    solanaMetaByMint,
    setSolanaMetaByMint,
    activeByokProviders,
    setActiveByokProviders,
    swapMarkerRefreshNonce,
    setSwapMarkerRefreshNonce,
    refreshNonce,
    setRefreshNonce,
    submittingOrder,
    setSubmittingOrder,
    optimisticOrders,
    setOptimisticOrders,
    pendingCancelIds,
    setPendingCancelIds,
    prefillPrice,
    setPrefillPrice,
    prefillSide,
    setPrefillSide,
    prefillBracket,
    setPrefillBracket,
    vaultUnlockModal,
    setVaultUnlockModal,
    uploadModalTarget,
    setUploadModalTarget,
    taskComposerDraft,
    setTaskComposerDraft,
    taskLibraries,
    setTaskLibraries,
    taskClusters,
    setTaskClusters,
    taskEvmWallets,
    setTaskEvmWallets,
    backtestOverlay,
    setBacktestOverlay,
    journalReplayOverlay,
    setJournalReplayOverlay,
    stepUp,
    crosshairBusRef,
    mountedRef,
    broadcastBusRef,
    suppressBroadcastRef,
    configRef,
    pluginsReqRef,
    tradeReqRef,
    venueAcctReqRef,
    quoteReqRef,
    qtyInputRef,
    intelDirtyRef,
    hiddenAtRef,
    selectedVenueAccount,
    hlNetwork,
    lighterNetwork,
    isActiveVenueApi,
    activeVenueSignAction,
  };
}
export type TradeSession = ReturnType<typeof useTradeSession>;
