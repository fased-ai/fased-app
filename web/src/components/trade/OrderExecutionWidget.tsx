import { memo, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowLeftRight,
  Calculator,
  ChevronDown,
  Plus,
  RotateCcw,
  Settings,
  Shield,
  ShieldCheck,
  Trash2,
  Zap,
} from "../../icons";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { formatCurrencyUSD } from "../../quantlab-desk";
import {
  formatHyperliquidFunding8h,
  formatMarketPrice,
  isReferenceOnlyVenue,
  matchCrossVenueHyperliquidInstrument,
  venueDisplayName,
  type Instrument,
  type Interval,
} from "../../market-data";
import {
  BASE58_MINT_RE,
  SOLANA_COMMON_TOKENS,
  type BatchSwapRequest,
  type BatchSwapResponse,
  type HyperliquidSubAccountSummary,
  type JupiterSwapQuoteRequest,
  type JupiterSwapQuoteResponse,
  type SolanaTokenMeta,
  type VenueAccountPublic,
  type WalletBalanceResult,
  type WalletPublic,
  isLighterIntegratorTierEligible,
  normalizeLighterUserTier,
} from "../../wallets";
import {
  dailyRiskUsage,
  fetchPortfolioDrawdown,
  resetPortfolioDrawdown,
  updateTradePolicy,
  type CreateSolanaTriggerRequest,
  type DrawdownAction,
  type PortfolioDrawdownStatus,
  selectedTradeAccount,
  type TradeAccountOption,
  type TradeOrderRequest,
  type TradePaperAccount,
  type TradePaperAccountUpdate,
  type TradeSide,
  type TradeSnapshot,
  type TradeStrategy,
  type TradeTakeProfitLeg,
} from "../../trade-engine";
import { Dialog } from "../shared";
import { SolanaSwapComposer } from "../wallets/SolanaSwapComposer";
import { shortAddress } from "../wallets/wallet-helpers";
import { SolanaTriggersComposer } from "./SolanaTriggersComposer";
import { SegmentedSlider } from "./SegmentedSlider";
import { PositionSizerModal } from "./PositionSizerModal";
import { useLivePrice } from "../../live-price-store";

const PRIMARY_STRATEGIES: readonly {
  id: TradeStrategy;
  label: string;
}[] = [
  { id: "market", label: "Market" },
  { id: "limit", label: "Limit" },
  { id: "bracket", label: "Bracket" },
];

const ADVANCED_STRATEGIES: readonly {
  id: TradeStrategy;
  label: string;
}[] = [
  { id: "chase_limit", label: "Chase Limit" },
  { id: "iceberg", label: "Iceberg" },
  { id: "stop_market", label: "Stop Market" },
  { id: "stop_limit", label: "Stop Limit" },
  { id: "oco", label: "OCO" },
  { id: "scaled", label: "Scaled" },
  { id: "trailing_pct", label: "Trailing %" },
  { id: "trailing_atr", label: "Trailing ATR" },
  { id: "grid", label: "Grid" },
  { id: "dca", label: "DCA" },
  { id: "twap", label: "TWAP" },
];

type SolanaOrderMode =
  | "swap"
  | "limit"
  | "ladder"
  | "trailing_stop"
  | "oco"
  | "dca"
  | "twap"
  | "grid"
  | "ratio_gate"
  | "ejector";

const SOLANA_PRIMARY_MODES: readonly { id: SolanaOrderMode; label: string }[] =
  [
    { id: "swap", label: "Swap" },
    { id: "limit", label: "Limit" },
    { id: "dca", label: "DCA" },
  ];

const SOLANA_ADVANCED_MODES: readonly { id: SolanaOrderMode; label: string }[] =
  [
    { id: "trailing_stop", label: "Trailing" },
    { id: "oco", label: "OCO" },
    { id: "ladder", label: "Ladder" },
    { id: "twap", label: "TWAP" },
    { id: "grid", label: "Grid" },
    { id: "ratio_gate", label: "BTC-Gate" },
    { id: "ejector", label: "Ejector" },
  ];

function formatFundingCountdown(): string {
  const nowSec = Math.floor(Date.now() / 1000);
  const rem = 3600 - (nowSec % 3600);
  const mins = Math.floor(rem / 60);
  const secs = rem % 60;
  return `${String(mins).padStart(2, "0")}:${String(secs).padStart(2, "0")}`;
}

export const OrderExecutionWidget = memo(function OrderExecutionWidget({
  venue,
  symbol,
  interval,
  activeInstrument = null,
  activeSolanaMeta = null,
  hlNetwork = "mainnet",
  hlInstruments = [],
  trade,
  paperAccount = null,
  accounts = [],
  busy = false,
  submittingOrder = false,
  selectedAccountId,
  selectedVenueAccount = null,
  subAccounts = [],
  selectedVaultAddress = "",
  onChangeVaultAddress,
  venueAccounts = [],
  spotBalances = [],
  solanaBalance = null,
  allSolanaWallets = [],
  quickSellPreset = null,
  initialSolanaMint = "",
  prefillPrice = null,
  prefillSide = null,
  prefillBracket = null,
  qtyInputRef,
  onAccountChange,
  onManageWallets,
  onOpenTasks,
  onSelectSolanaChartToken,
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
  mainnetLiveEnabled = null,
  mainnetLiveForbidden = false,
  onEnableWalletLive,
  onOpenHlFunding,
  onSubmitHyperliquidBatch,
  onSubmitHyperliquidTwap,
  onUpdatePaperAccount,
  onResetPaperAccount,
}: {
  venue: string;
  symbol: string;
  interval: Interval;
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  trade: TradeSnapshot | null;
  paperAccount?: TradePaperAccount | null;
  accounts?: TradeAccountOption[];
  busy?: boolean;
  submittingOrder?: boolean;
  selectedAccountId?: string;
  selectedVenueAccount?: VenueAccountPublic | null;
  subAccounts?: HyperliquidSubAccountSummary[];
  selectedVaultAddress?: string;
  onChangeVaultAddress?: (vaultAddr: string) => void;
  venueAccounts?: VenueAccountPublic[];
  spotBalances?: import("../../wallets").HyperliquidSpotBalance[];
  solanaBalance?: WalletBalanceResult | null;
  allSolanaWallets?: WalletPublic[];
  quickSellPreset?: { mint: string; pct: number; nonce: number } | null;
  initialSolanaMint?: string;
  prefillPrice?: { price: number; side?: TradeSide; nonce: number } | null;
  prefillSide?: { side: TradeSide; nonce: number } | null;
  prefillBracket?: {
    side: TradeSide;
    entry: number;
    stop: number;
    target: number;
    quantity: number;
    nonce: number;
  } | null;
  qtyInputRef?: React.RefObject<HTMLInputElement | null>;
  onAccountChange?: (id: string) => void;
  onManageWallets?: () => void;
  onOpenTasks?: () => void;
  onSelectSolanaChartToken?: (mint: string, symbol?: string) => void;
  onClearJupiterQuote?: () => void;
  onSubmitTrade: (req: TradeOrderRequest) => void;
  onQuoteJupiterSwap?: (
    req: JupiterSwapQuoteRequest,
  ) => Promise<JupiterSwapQuoteResponse | null> | void;
  onExecuteJupiterSwap?: (req: JupiterSwapQuoteRequest) => Promise<void> | void;
  onBatchSolanaSwap?: (
    req: BatchSwapRequest,
  ) => Promise<BatchSwapResponse | null>;
  onCreateSolanaTrigger?: (
    req: CreateSolanaTriggerRequest,
  ) => Promise<void> | void;
  onUpdateHyperliquidLeverage?: (req: {
    symbol: string;
    leverage: number;
    marginMode: "isolated" | "cross";
  }) => Promise<void> | void;
  onApproveBuilderFee?: (acct: VenueAccountPublic) => Promise<void> | void;
  onChangeLighterTier?: (
    acct: VenueAccountPublic,
    tier: "plus" | "advanced",
  ) => Promise<void> | void;
  onApproveLighterIntegrator?: (
    acct: VenueAccountPublic,
  ) => Promise<void> | void;
  mainnetLiveEnabled?: boolean | null;
  mainnetLiveForbidden?: boolean;
  onEnableWalletLive?: () => Promise<void> | void;
  onOpenHlFunding?: (tab: "transfer" | "deposit" | "withdraw") => void;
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
  onUpdatePaperAccount?: (upd: TradePaperAccountUpdate) => Promise<void>;
  onResetPaperAccount?: (initialCapitalUsd?: number) => Promise<void>;
}) {
  const { t } = useUI();
  const core = useCore();
  const [accountId, setAccountId] = useState(selectedAccountId || "paper");
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [customVaultOpen, setCustomVaultOpen] = useState(false);
  const [customVaultDraft, setCustomVaultDraft] = useState("");
  const [solanaTab, setSolanaTab] = useState<SolanaOrderMode>("swap");
  const [solModeMenuOpen, setSolModeMenuOpen] = useState(false);
  const [strategy, setStrategy] = useState<TradeStrategy>("market");
  const [paperModel, setPaperModel] = useState<"standard" | "depth">(
    "standard",
  );
  const [depthTif, setDepthTif] = useState<"ioc" | "fok">("ioc");
  const [side, setSide] = useState<TradeSide>("buy");
  const [qty, setQty] = useState("1");
  const [swapInMint, setSwapInMint] = useState(SOLANA_COMMON_TOKENS[0].mint);
  const [swapOutMint, setSwapOutMint] = useState(SOLANA_COMMON_TOKENS[1].mint);
  const [entryPrice, setEntryPrice] = useState("");
  const [triggerPrice, setTriggerPrice] = useState("");
  const [stopPrice, setStopPrice] = useState("");
  const [targetPrice, setTargetPrice] = useState("");
  const [atrMult, setAtrMult] = useState("1.5");
  const [trailPct, setTrailPct] = useState("2.0");
  const [gridLower, setGridLower] = useState("");
  const [gridUpper, setGridUpper] = useState("");
  const [gridLevels, setGridLevels] = useState("4");
  const [slices, setSlices] = useState("4");
  const [cadence, setCadence] = useState("60");
  const [twapMinutes, setTwapMinutes] = useState("30");
  const [twapRandomize, setTwapRandomize] = useState(true);
  const [marginMode, setMarginMode] = useState<"isolated" | "cross">("cross");
  const [leverage, setLeverage] = useState("5");
  const [timeInForce, setTimeInForce] = useState<"Gtc" | "Ioc" | "Fok" | "Alo">(
    "Gtc",
  );
  const [reduceOnly, setReduceOnly] = useState(false);
  const [paperSettingsOpen, setPaperSettingsOpen] = useState(false);
  const [paperCapInput, setPaperCapInput] = useState("100000");
  const [paperMakerInput, setPaperMakerInput] = useState("2");
  const [paperTakerInput, setPaperTakerInput] = useState("5");
  const [paperSlipInput, setPaperSlipInput] = useState("5");
  const [stratMenuOpen, setStratMenuOpen] = useState(false);
  const [limitsOpen, setLimitsOpen] = useState(false);
  const [drawdownStatus, setDrawdownStatus] =
    useState<PortfolioDrawdownStatus | null>(null);
  const [ddEnabledDraft, setDdEnabledDraft] = useState(false);
  const [ddMaxPctDraft, setDdMaxPctDraft] = useState("5");
  const [ddMaxUsdDraft, setDdMaxUsdDraft] = useState("0");
  const [ddMaxLossDraft, setDdMaxLossDraft] = useState("2000");
  const [ddActionDraft, setDdActionDraft] =
    useState<DrawdownAction>("pause_all");
  const [ddIncUnrealizedDraft, setDdIncUnrealizedDraft] = useState(true);
  const [ddBusy, setDdBusy] = useState(false);
  const [ddNotice, setDdNotice] = useState("");
  const [showTpSl, setShowTpSl] = useState(false);
  const [routeViaHl, setRouteViaHl] = useState(false);
  const [refExpanded, setRefExpanded] = useState(false);
  const [usdcDraft, setUsdcDraft] = useState<string | null>(null);
  const [tpPrice, setTpPrice] = useState("");
  const [slPrice, setSlPrice] = useState("");
  const [tpLegs, setTpLegs] = useState<
    Array<{ price: string; sizePct: string }>
  >([]);
  const [breakevenOnTp1, setBreakevenOnTp1] = useState(false);
  const [inlineTrailPct, setInlineTrailPct] = useState("");
  const [chaseOffsetBps, setChaseOffsetBps] = useState("1");
  const [chaseMaxPrice, setChaseMaxPrice] = useState("");
  const [icebergSlices, setIcebergSlices] = useState("5");
  const [icebergClipSize, setIcebergClipSize] = useState("");
  const [sizerOpen, setSizerOpen] = useState(false);
  const [fundingCountdown, setFundingCountdown] = useState(
    formatFundingCountdown,
  );

  const accountMenuRef = useRef<HTMLDivElement | null>(null);
  const stratMenuRef = useRef<HTMLDivElement | null>(null);
  const solModeMenuRef = useRef<HTMLDivElement | null>(null);
  const userEditedQtyRef = useRef(false);
  const autoSizedKeyRef = useRef("");

  useEffect(() => {
    if (!quickSellPreset?.mint) return;
    setSolanaTab("swap");
  }, [quickSellPreset?.nonce]);

  useEffect(() => {
    if (!prefillPrice || !Number.isFinite(prefillPrice.price)) return;
    setStrategy("limit");
    setEntryPrice(String(prefillPrice.price));
    if (prefillPrice.side) setSide(prefillPrice.side);
  }, [prefillPrice?.nonce]);

  useEffect(() => {
    if (!prefillSide?.side) return;
    setSide(prefillSide.side);
  }, [prefillSide?.nonce]);

  useEffect(() => {
    if (!prefillBracket) return;
    setStrategy("bracket");
    setSide(prefillBracket.side);
    if (Number.isFinite(prefillBracket.entry) && prefillBracket.entry > 0) {
      setEntryPrice(String(prefillBracket.entry));
    }
    if (Number.isFinite(prefillBracket.stop) && prefillBracket.stop > 0) {
      setStopPrice(String(prefillBracket.stop));
    }
    if (Number.isFinite(prefillBracket.target) && prefillBracket.target > 0) {
      setTargetPrice(String(prefillBracket.target));
    }
    if (
      Number.isFinite(prefillBracket.quantity) &&
      prefillBracket.quantity > 0
    ) {
      const q =
        prefillBracket.quantity >= 1
          ? prefillBracket.quantity.toFixed(4).replace(/\.?0+$/, "")
          : prefillBracket.quantity.toPrecision(4);
      setQty(q);
    }
  }, [prefillBracket?.nonce]);

  useEffect(() => {
    if (!limitsOpen || core.mode !== "ready") return;
    let active = true;
    const pol = trade?.policy;
    if (pol) {
      setDdEnabledDraft(Boolean(pol.drawdownBreakerEnabled));
      setDdMaxPctDraft(String(pol.maxDailyDrawdownPct ?? 5));
      setDdMaxUsdDraft(String(pol.maxDailyDrawdownUsd ?? 0));
      setDdMaxLossDraft(String(pol.maxDailyLossUsd ?? 2000));
      setDdActionDraft((pol.drawdownAction as DrawdownAction) || "pause_all");
      setDdIncUnrealizedDraft(pol.drawdownIncludeUnrealized !== false);
    }
    setDdNotice("");
    fetchPortfolioDrawdown(core)
      .then((st) => {
        if (!active) return;
        setDrawdownStatus(st);
        setDdEnabledDraft(st.enabled);
        setDdMaxPctDraft(String(st.maxDailyDrawdownPct || 5));
        setDdMaxUsdDraft(String(st.maxDailyDrawdownUsd || 0));
        setDdActionDraft((st.action as DrawdownAction) || "pause_all");
        setDdIncUnrealizedDraft(st.includeUnrealized);
      })
      .catch((err: unknown) => {
        if (!active) return;
        setDrawdownStatus(null);
        setDdNotice(
          err instanceof Error ? err.message : t("Live equity unavailable"),
        );
      });
    return () => {
      active = false;
    };
  }, [limitsOpen, core, trade?.policy]);

  async function handleSaveDrawdownPolicy() {
    if (core.mode !== "ready") return;
    setDdBusy(true);
    setDdNotice("");
    try {
      const cur = trade?.policy;
      await updateTradePolicy(core, {
        maxOrderNotionalUsd: cur?.maxOrderNotionalUsd ?? 25000,
        maxDailyNotionalUsd: cur?.maxDailyNotionalUsd ?? 100000,
        maxDailyLossUsd: Math.max(10, Number(ddMaxLossDraft) || 2000),
        maxOpenPlans: cur?.maxOpenPlans ?? 25,
        drawdownBreakerEnabled: ddEnabledDraft,
        maxDailyDrawdownPct: Math.min(
          95,
          Math.max(0, Number(ddMaxPctDraft) || 0),
        ),
        maxDailyDrawdownUsd: Math.max(0, Number(ddMaxUsdDraft) || 0),
        drawdownAction: ddActionDraft,
        drawdownIncludeUnrealized: ddIncUnrealizedDraft,
      });
      const fresh = await fetchPortfolioDrawdown(core);
      setDrawdownStatus(fresh);
      setDdNotice(t("Saved"));
    } catch (err) {
      setDdNotice(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setDdBusy(false);
    }
  }

  async function handleResetDrawdownBreaker() {
    if (core.mode !== "ready") return;
    setDdBusy(true);
    setDdNotice("");
    try {
      const fresh = await resetPortfolioDrawdown(core);
      setDrawdownStatus(fresh);
      setDdNotice(t("Breaker reset"));
    } catch (err) {
      setDdNotice(err instanceof Error ? err.message : t("Reset failed"));
    } finally {
      setDdBusy(false);
    }
  }

  useEffect(() => {
    if (!accountMenuOpen && !stratMenuOpen && !solModeMenuOpen) return;
    const onDown = (e: Event) => {
      if (
        accountMenuOpen &&
        !accountMenuRef.current?.contains(e.target as Node)
      ) {
        setAccountMenuOpen(false);
      }
      if (stratMenuOpen && !stratMenuRef.current?.contains(e.target as Node)) {
        setStratMenuOpen(false);
      }
      if (
        solModeMenuOpen &&
        !solModeMenuRef.current?.contains(e.target as Node)
      ) {
        setSolModeMenuOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setAccountMenuOpen(false);
        setStratMenuOpen(false);
        setSolModeMenuOpen(false);
      }
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [accountMenuOpen, stratMenuOpen, solModeMenuOpen]);

  const accountOptions: TradeAccountOption[] =
    accounts.length > 0
      ? accounts
      : [
          {
            id: "paper",
            label: "Paper",
            kind: "paper",
            executionMode: "paper",
          },
        ];

  useEffect(() => {
    if (selectedAccountId && selectedAccountId !== accountId) {
      setAccountId(selectedAccountId);
    }
  }, [selectedAccountId]);

  const normVenue = venue.toLowerCase();
  const isRefOnly = isReferenceOnlyVenue(normVenue);
  const crossHlMatch = isRefOnly
    ? matchCrossVenueHyperliquidInstrument(normVenue, symbol, hlInstruments)
    : null;
  const activeRouteHl = Boolean(isRefOnly && crossHlMatch && routeViaHl);
  const effectiveVenue =
    activeRouteHl && crossHlMatch ? "hyperliquid" : normVenue;
  const selectedAccount = selectedTradeAccount(
    accountOptions,
    selectedAccountId ?? accountId,
    effectiveVenue,
  );
  const unavailable =
    !selectedAccount ||
    selectedAccount.id !== accountId ||
    (isRefOnly && !activeRouteHl && selectedAccount.executionMode === "live");
  const effectiveSymbol =
    activeRouteHl && crossHlMatch ? crossHlMatch.symbol : symbol;
  const effectiveInstrument =
    activeRouteHl && crossHlMatch ? crossHlMatch : activeInstrument;

  useEffect(() => {
    if (!isRefOnly || !crossHlMatch) {
      setRouteViaHl(false);
    }
  }, [isRefOnly, crossHlMatch?.symbol]);

  useEffect(() => {
    setRefExpanded(false);
  }, [isRefOnly, normVenue, symbol]);

  const execMode =
    (!isRefOnly || activeRouteHl) && selectedAccount?.executionMode === "live"
      ? "live"
      : "paper";
  const dailyLoss = unavailable
    ? undefined
    : dailyRiskUsage(
        trade?.policy,
        execMode,
        effectiveVenue,
        selectedAccount?.cluster,
      );
  const isSolanaWallet =
    (!isRefOnly || activeRouteHl) &&
    (selectedAccount?.id.startsWith("@wallet:") ||
      selectedAccount?.kind === "solana" ||
      selectedAccount?.kind === "hardware");
  const isHlVenue =
    effectiveVenue === "hyperliquid" || effectiveVenue === "lighter";
  const isLighterVenue = effectiveVenue === "lighter";
  const isHlSpot =
    isHlVenue &&
    (Boolean(effectiveInstrument?.isSpot) ||
      (isLighterVenue && effectiveSymbol.includes("/")));
  const onlyIsolated = Boolean(effectiveInstrument?.onlyIsolated);
  const effectiveMaxLeverage = (() => {
    const acctMax = selectedVenueAccount?.policy.maxLeverage || 0;
    const instMax = effectiveInstrument?.maxLeverage || 0;
    if (acctMax > 0 && instMax > 0) return Math.min(50, acctMax, instMax);
    return Math.min(50, acctMax || instMax || 50);
  })();
  const isHlPerpTicket = !isSolanaWallet && isHlVenue && !isHlSpot;
  const canSimulateDepth =
    !unavailable &&
    execMode === "paper" &&
    isHlVenue &&
    !isSolanaWallet &&
    (strategy === "market" || strategy === "limit");
  const isPaperPerpTicket =
    execMode === "paper" &&
    !isSolanaWallet &&
    effectiveVenue.trim().toLowerCase() !== "fred" &&
    effectiveVenue.trim().toLowerCase() !== "solana" &&
    !isHlSpot;
  const showPerpControls = isHlPerpTicket || isPaperPerpTicket;
  const isPerpVenue =
    !isSolanaWallet &&
    execMode === "live" &&
    !selectedVenueAccount?.policy.spotOnly &&
    !isHlSpot &&
    isHlVenue;
  const isLiveVenue = !isSolanaWallet && execMode === "live" && isHlVenue;

  useEffect(() => {
    if (!paperAccount) return;
    setPaperCapInput(String(paperAccount.initialCapitalUsd || 100000));
    setPaperMakerInput(String(paperAccount.makerFeeBps ?? 2));
    setPaperTakerInput(String(paperAccount.takerFeeBps ?? 5));
    setPaperSlipInput(String(paperAccount.slippageBps ?? 5));
  }, [
    paperAccount?.initialCapitalUsd,
    paperAccount?.makerFeeBps,
    paperAccount?.takerFeeBps,
    paperAccount?.slippageBps,
  ]);

  useEffect(() => {
    if (!showPerpControls) return;
    setFundingCountdown(formatFundingCountdown());
    const id = window.setInterval(() => {
      setFundingCountdown(formatFundingCountdown());
    }, 1000);
    return () => window.clearInterval(id);
  }, [showPerpControls]);

  const visibleAdvancedStrategies = useMemo(() => {
    if (!isLiveVenue) return ADVANCED_STRATEGIES;
    return ADVANCED_STRATEGIES.filter((st) => {
      if (st.id === "oco" || st.id === "trailing_pct") return false;
      if (st.id === "scaled" && !onSubmitHyperliquidBatch) return false;
      return true;
    });
  }, [isLiveVenue, onSubmitHyperliquidBatch]);

  useEffect(() => {
    if (
      isLiveVenue &&
      (strategy === "oco" ||
        strategy === "trailing_pct" ||
        (strategy === "scaled" && !onSubmitHyperliquidBatch))
    ) {
      setStrategy("market");
    }
  }, [isLiveVenue, onSubmitHyperliquidBatch, strategy]);

  useEffect(() => {
    setUsdcDraft(null);
    userEditedQtyRef.current = false;
    autoSizedKeyRef.current = "";
  }, [effectiveVenue, effectiveSymbol, accountId]);

  const matchedSolWallet = useMemo(() => {
    if (!isSolanaWallet || !selectedAccount?.id) return undefined;
    const rawId = selectedAccount.id.replace(/^@wallet:/, "");
    return allSolanaWallets.find((w) => w.id === rawId);
  }, [isSolanaWallet, selectedAccount?.id, allSolanaWallets]);

  const hlBaseUnit = useMemo(() => {
    if (effectiveVenue === "solana" && activeSolanaMeta?.symbol) {
      return activeSolanaMeta.symbol;
    }
    if (effectiveInstrument?.base) {
      return effectiveInstrument.base;
    }
    const raw = effectiveSymbol.trim();
    if (raw.includes(":")) return raw.split(":", 2)[1];
    return raw.replace(/-USDC$/i, "").replace(/-PERP$/i, "") || raw;
  }, [
    effectiveVenue,
    activeSolanaMeta?.symbol,
    effectiveInstrument?.base,
    effectiveSymbol,
  ]);

  const liveQuote = useLivePrice(effectiveVenue, effectiveSymbol, {
    coinId: effectiveInstrument?.coinId,
    network: isHlVenue || isLighterVenue ? hlNetwork : undefined,
  });
  const liveMarkPrice =
    liveQuote?.price ??
    effectiveInstrument?.markPrice ??
    (effectiveVenue === "solana" ? (activeSolanaMeta?.priceUsd ?? 0) : 0);

  // Auto-size untouched default quantity to a safe order notional (~$25 on live venue accounts,
  // ~$100 on paper) so high-priced assets like BTC never default to "1 BTC" ($46,000+).
  useEffect(() => {
    if (isSolanaWallet || userEditedQtyRef.current) return;
    if (!Number.isFinite(liveMarkPrice) || liveMarkPrice <= 0) return;
    const sizeKey = `${effectiveVenue}:${effectiveSymbol}:${accountId}`;
    if (autoSizedKeyRef.current === sizeKey) return;
    const targetUsd =
      execMode === "live" && selectedVenueAccount
        ? Math.max(
            12,
            Math.min(
              25,
              selectedVenueAccount.policy.maxOrderUsd > 0
                ? selectedVenueAccount.policy.maxOrderUsd * 0.5
                : 25,
            ),
          )
        : 100;
    const dec =
      typeof effectiveInstrument?.szDecimals === "number" &&
      effectiveInstrument.szDecimals >= 0
        ? Math.min(effectiveInstrument.szDecimals, 6)
        : liveMarkPrice >= 1000
          ? 5
          : liveMarkPrice >= 10
            ? 3
            : 2;
    const step = Math.pow(10, -dec);
    const rawQty = targetUsd / liveMarkPrice;
    const rounded = Math.ceil(rawQty / step) * step;
    if (Number.isFinite(rounded) && rounded > 0) {
      autoSizedKeyRef.current = sizeKey;
      setQty(Number(rounded.toFixed(dec)).toString());
    }
  }, [
    accountId,
    effectiveInstrument?.szDecimals,
    effectiveSymbol,
    effectiveVenue,
    execMode,
    isSolanaWallet,
    liveMarkPrice,
    selectedVenueAccount,
  ]);

  // Pre-fill blank Limit/Bracket/Stop-Limit/Iceberg entry price with live mark price when switching strategy.
  useEffect(() => {
    if (
      (strategy === "limit" ||
        strategy === "bracket" ||
        strategy === "stop_limit" ||
        strategy === "iceberg") &&
      !entryPrice.trim() &&
      Number.isFinite(liveMarkPrice) &&
      liveMarkPrice > 0
    ) {
      const decimals =
        liveMarkPrice >= 1000
          ? 1
          : liveMarkPrice >= 10
            ? 2
            : liveMarkPrice >= 0.1
              ? 4
              : 6;
      setEntryPrice(Number(liveMarkPrice.toFixed(decimals)).toString());
    }
  }, [strategy, liveMarkPrice]);

  const refMarkPrice = (() => {
    const ep = Number(entryPrice);
    if (strategy !== "market" && Number.isFinite(ep) && ep > 0) return ep;
    return liveMarkPrice;
  })();
  const clampedLev = Math.min(
    Math.max(1, Number.parseInt(leverage, 10) || 1),
    effectiveMaxLeverage,
  );
  const enteredQty = Number(qty);
  const computedBaseQty = Number.isFinite(enteredQty) ? enteredQty : 0;
  const computedNotionalUsdc =
    usdcDraft !== null && Number.isFinite(Number(usdcDraft))
      ? Number(usdcDraft)
      : computedBaseQty * refMarkPrice;
  const displayUsdcInput =
    usdcDraft !== null
      ? usdcDraft
      : refMarkPrice > 0 && computedBaseQty > 0
        ? computedNotionalUsdc.toFixed(2)
        : "";
  const spotQuoteAvailUsdc = useMemo(() => {
    if (!isHlSpot || !selectedVenueAccount) return null;
    const row = spotBalances.find(
      (b) => b.coin.trim().toUpperCase() === "USDC",
    );
    if (!row) return 0;
    return Math.max(0, (Number(row.total) || 0) - (Number(row.hold) || 0));
  }, [isHlSpot, selectedVenueAccount, spotBalances]);

  const spotBaseAvail = useMemo(() => {
    if (!isHlSpot || !selectedVenueAccount) return null;
    const want = hlBaseUnit.trim().toUpperCase();
    const row = spotBalances.find((b) => b.coin.trim().toUpperCase() === want);
    if (!row) return 0;
    return Math.max(0, (Number(row.total) || 0) - (Number(row.hold) || 0));
  }, [hlBaseUnit, isHlSpot, selectedVenueAccount, spotBalances]);

  const marketKind = showPerpControls ? "perp" : "spot";

  const paperSpotBaseAvail = useMemo(() => {
    if (execMode !== "paper" || marketKind !== "spot") return null;
    const rows = trade?.paperSpotBalances ?? [];
    const wantVenue = effectiveVenue.trim().toLowerCase();
    const wantSym = effectiveSymbol.trim().toUpperCase();
    const wantBase = hlBaseUnit.trim().toUpperCase();
    const match = rows.find(
      (b) =>
        b.venue.trim().toLowerCase() === wantVenue &&
        (b.symbol.trim().toUpperCase() === wantSym ||
          b.asset.trim().toUpperCase() === wantBase),
    );
    return match ? Math.max(0, match.quantity) : 0;
  }, [
    effectiveSymbol,
    effectiveVenue,
    execMode,
    hlBaseUnit,
    marketKind,
    trade?.paperSpotBalances,
  ]);

  const effectiveSpotBaseAvail =
    isHlSpot && selectedVenueAccount ? spotBaseAvail : paperSpotBaseAvail;

  const availableUsdc =
    isHlSpot && selectedVenueAccount
      ? (spotQuoteAvailUsdc ?? 0)
      : selectedVenueAccount
        ? typeof selectedVenueAccount.withdrawableUsd === "number" &&
          Number.isFinite(selectedVenueAccount.withdrawableUsd)
          ? selectedVenueAccount.withdrawableUsd
          : (selectedVenueAccount.accountValueUsd ?? 0)
        : execMode === "paper" && paperAccount
          ? paperAccount.freeMarginUsd
          : (trade?.policy.maxOrderNotionalUsd ?? 10000);
  const useSpotBaseSizing =
    marketKind === "spot" && side === "sell" && effectiveSpotBaseAvail !== null;
  const estMarginUsdc =
    marketKind === "spot"
      ? computedNotionalUsdc
      : computedNotionalUsdc / clampedLev;

  const isMakerEst =
    strategy !== "market" &&
    strategy !== "stop_market" &&
    strategy !== "dca" &&
    strategy !== "twap" &&
    (timeInForce === "Alo" || timeInForce === "Gtc");

  const estFeeBps = useMemo(() => {
    if (execMode === "paper" && paperAccount) {
      return isMakerEst ? paperAccount.makerFeeBps : paperAccount.takerFeeBps;
    }
    const baseBps = isHlSpot
      ? isMakerEst
        ? 2.0
        : 7.0
      : isMakerEst
        ? 1.5
        : 4.5;
    const builderBps =
      selectedVenueAccount &&
      selectedVenueAccount.network !== "testnet" &&
      selectedVenueAccount.builderFeeApproved
        ? (selectedVenueAccount.approvedBuilderFeeTenthsBps ?? 30) / 10
        : 0;
    return baseBps + builderBps;
  }, [execMode, isHlSpot, isMakerEst, paperAccount, selectedVenueAccount]);

  const estSlippageBps = useMemo(() => {
    if (isMakerEst) return 0;
    if (execMode === "paper" && paperAccount) {
      return paperAccount.slippageBps;
    }
    if (
      liveQuote?.bid &&
      liveQuote?.ask &&
      liveQuote.bid > 0 &&
      liveQuote.ask > liveQuote.bid
    ) {
      const mid = (liveQuote.bid + liveQuote.ask) / 2;
      return (
        Math.round(((liveQuote.ask - liveQuote.bid) / (2 * mid)) * 100000) / 10
      );
    }
    return 2.0;
  }, [execMode, isMakerEst, liveQuote?.ask, liveQuote?.bid, paperAccount]);

  const estFeeUsd =
    computedNotionalUsdc > 0 ? (computedNotionalUsdc * estFeeBps) / 10000 : 0;

  const estLiqPrice = useMemo(() => {
    if (!showPerpControls || refMarkPrice <= 0) return null;
    const mmr =
      clampedLev <= 1
        ? side === "sell"
          ? 0.05
          : 0
        : Math.min(0.05, Math.max(0.005, 0.5 / clampedLev));
    if (mmr <= 0) return null;
    if (marginMode === "isolated") {
      const deltaRatio = Math.max(0, 1 / clampedLev - mmr);
      return side === "buy"
        ? Math.max(0, refMarkPrice * (1 - deltaRatio))
        : refMarkPrice * (1 + deltaRatio);
    }
    const notional =
      computedNotionalUsdc > 0 ? computedNotionalUsdc : refMarkPrice;
    const qtyEff = notional / refMarkPrice;
    const crossCollat = Math.max(notional / clampedLev, availableUsdc);
    const buffer = Math.max(0, crossCollat - notional * mmr);
    const deltaPx = qtyEff > 0 ? buffer / qtyEff : 0;
    const raw =
      side === "buy"
        ? Math.max(0, refMarkPrice - deltaPx)
        : refMarkPrice + deltaPx;
    if (!(raw > 0) || !Number.isFinite(raw) || raw > refMarkPrice * 5) {
      return null;
    }
    return raw;
  }, [
    availableUsdc,
    clampedLev,
    computedNotionalUsdc,
    marginMode,
    refMarkPrice,
    showPerpControls,
    side,
  ]);

  useEffect(() => {
    if (
      (strategy !== "grid" && strategy !== "scaled") ||
      !(liveMarkPrice > 0) ||
      !Number.isFinite(liveMarkPrice)
    ) {
      return;
    }
    if (!gridLower.trim()) {
      setGridLower(Number((liveMarkPrice * 0.98).toPrecision(5)).toString());
    }
    if (!gridUpper.trim()) {
      setGridUpper(Number((liveMarkPrice * 1.02).toPrecision(5)).toString());
    }
  }, [strategy, liveMarkPrice, gridLower, gridUpper]);

  const szDecClamped = Math.min(
    Math.max(effectiveInstrument?.szDecimals ?? 4, 0),
    6,
  );

  const maxSizeBase = useMemo(() => {
    if (useSpotBaseSizing) {
      return Math.max(0, effectiveSpotBaseAvail ?? 0);
    }
    if (refMarkPrice <= 0 || availableUsdc <= 0) return 0;
    const feeSlipBuf = 1 + (estFeeBps + estSlippageBps + 5) / 10000;
    const maxNotional =
      (availableUsdc * (showPerpControls ? clampedLev : 1)) / feeSlipBuf;
    return maxNotional > 0 ? maxNotional / refMarkPrice : 0;
  }, [
    availableUsdc,
    clampedLev,
    effectiveSpotBaseAvail,
    estFeeBps,
    estSlippageBps,
    refMarkPrice,
    showPerpControls,
    useSpotBaseSizing,
  ]);

  const currentSizePct = useMemo(() => {
    if (maxSizeBase <= 0 || computedBaseQty <= 0) return 0;
    return Math.min(
      100,
      Math.max(0, Math.round((computedBaseQty / maxSizeBase) * 100)),
    );
  }, [computedBaseQty, maxSizeBase]);

  const applySizePercent = (pctInt: number) => {
    const pct = Math.min(100, Math.max(0, pctInt)) / 100;
    const factor = Math.pow(10, szDecClamped);
    const floorDec = (val: number) =>
      Number(
        (Math.floor(Math.max(0, val) * factor) / factor).toFixed(szDecClamped),
      ).toString();
    setUsdcDraft(null);
    userEditedQtyRef.current = true;
    if (pct <= 0) {
      setQty("0");
      return;
    }
    if (useSpotBaseSizing) {
      setQty(floorDec((effectiveSpotBaseAvail ?? 0) * pct));
      return;
    }
    if (refMarkPrice <= 0 || availableUsdc <= 0) return;
    const feeSlipBuf =
      pct >= 1 ? 1 + (estFeeBps + estSlippageBps + 5) / 10000 : 1;
    const targetNotional =
      (availableUsdc * pct * (showPerpControls ? clampedLev : 1)) / feeSlipBuf;
    setQty(floorDec(targetNotional / refMarkPrice));
  };

  const sizerEquityUsd = useMemo(() => {
    if (
      selectedVenueAccount &&
      (selectedVenueAccount.accountValueUsd ?? 0) > 0
    ) {
      return selectedVenueAccount.accountValueUsd ?? 0;
    }
    if (execMode === "paper" && paperAccount && paperAccount.equityUsd > 0) {
      return paperAccount.equityUsd;
    }
    return availableUsdc > 0 ? availableUsdc : 1000;
  }, [availableUsdc, execMode, paperAccount, selectedVenueAccount]);

  useEffect(() => {
    if (onlyIsolated && marginMode !== "isolated") {
      setMarginMode("isolated");
    }
  }, [marginMode, onlyIsolated]);

  useEffect(() => {
    const curLev = Number.parseInt(leverage, 10);
    if (Number.isFinite(curLev) && curLev > effectiveMaxLeverage) {
      setLeverage(String(effectiveMaxLeverage));
    }
  }, [effectiveMaxLeverage, leverage]);

  useEffect(() => {
    const solMint = SOLANA_COMMON_TOKENS[0].mint;
    const usdcMint = SOLANA_COMMON_TOKENS[1].mint;
    if (initialSolanaMint && initialSolanaMint.length >= 32) {
      const quoteMint = initialSolanaMint === solMint ? usdcMint : solMint;
      setSwapInMint(quoteMint);
      setSwapOutMint(initialSolanaMint);
      return;
    }
    const cleanSym = symbol.trim();
    if (BASE58_MINT_RE.test(cleanSym)) {
      const quoteMint = cleanSym === solMint ? usdcMint : solMint;
      setSwapInMint(quoteMint);
      setSwapOutMint(cleanSym);
      onClearJupiterQuote?.();
      return;
    }
    const base = cleanSym
      .toUpperCase()
      .replace(/[-/]?USD[TC]?$|[-/]?PERP$/i, "");
    const matched = SOLANA_COMMON_TOKENS.find((tok) => tok.symbol === base);
    if (!matched) {
      onClearJupiterQuote?.();
      return;
    }
    const targetMint = matched.mint;
    const quoteMint = targetMint === solMint ? usdcMint : solMint;
    setSwapInMint(quoteMint);
    setSwapOutMint(targetMint);
    onClearJupiterQuote?.();
  }, [symbol, initialSolanaMint]);

  function submitOrderForSide(targetSide: TradeSide) {
    if (unavailable) return;
    setSide(targetSide);
    if (isSolanaWallet || (isRefOnly && !refExpanded)) {
      return;
    }
    const q = Number(qty);
    const szDec = effectiveInstrument?.szDecimals ?? 4;
    const normQty = Number.isFinite(q) && q > 0 ? q : 0;
    if (isLiveVenue && strategy === "scaled" && onSubmitHyperliquidBatch) {
      const lo = Number(gridLower);
      const hi = Number(gridUpper);
      const levels = Math.max(
        2,
        Math.min(20, Number.parseInt(gridLevels, 10) || 4),
      );
      if (
        !Number.isFinite(lo) ||
        !Number.isFinite(hi) ||
        lo <= 0 ||
        hi <= lo ||
        normQty <= 0
      ) {
        return;
      }
      const perLeg = Number(
        (normQty / levels).toFixed(Math.min(Math.max(szDec, 0), 6)),
      );
      const orders = Array.from({ length: levels }, (_, i) => {
        const px = lo + ((hi - lo) * i) / (levels - 1);
        return {
          symbol: effectiveSymbol,
          side: targetSide,
          quantity: perLeg,
          price: Number(px.toPrecision(5)),
          orderType: "limit",
          leverage: isHlSpot ? 1 : clampedLev,
          marginMode: onlyIsolated ? "isolated" : marginMode,
          reduceOnly,
          timeInForce: timeInForce === "Alo" ? "Alo" : "Gtc",
        };
      });
      void onSubmitHyperliquidBatch({
        grouping: "na",
        vaultAddress: selectedVaultAddress || undefined,
        orders,
      });
      return;
    }
    if (isLiveVenue && strategy === "twap" && onSubmitHyperliquidTwap) {
      const mins = Math.max(
        5,
        Math.min(1440, Number.parseInt(twapMinutes, 10) || 30),
      );
      if (normQty <= 0) return;
      void onSubmitHyperliquidTwap({
        symbol: effectiveSymbol,
        side: targetSide,
        quantity: normQty,
        minutes: mins,
        randomize: twapRandomize,
        reduceOnly: isHlSpot ? false : reduceOnly,
        leverage: isHlSpot ? 1 : clampedLev,
        marginMode: onlyIsolated ? "isolated" : marginMode,
        vaultAddress: selectedVaultAddress || undefined,
      });
      return;
    }
    const req: TradeOrderRequest = {
      venue: activeRouteHl && crossHlMatch ? "hyperliquid" : venue,
      symbol: effectiveSymbol,
      interval,
      mode: "manual",
      strategy,
      side: targetSide,
      quantity: normQty,
      accountId,
      executionMode: execMode,
    };
    const ep = Number(entryPrice);
    if (
      strategy !== "market" &&
      strategy !== "chase_limit" &&
      Number.isFinite(ep) &&
      ep > 0
    ) {
      req.entryPrice = ep;
    }
    const parsedTpLegs: TradeTakeProfitLeg[] = tpLegs
      .map((l) => ({
        price: Number(l.price),
        sizePct: Number(l.sizePct),
      }))
      .filter(
        (l) =>
          Number.isFinite(l.price) &&
          l.price > 0 &&
          Number.isFinite(l.sizePct) &&
          l.sizePct > 0,
      );
    if (strategy === "bracket" || strategy === "oco") {
      const sp = Number(stopPrice);
      const tp = Number(targetPrice);
      if (Number.isFinite(sp) && sp > 0) req.stopPrice = sp;
      if (parsedTpLegs.length > 0 && strategy === "bracket") {
        req.takeProfitLegs = parsedTpLegs;
        if (breakevenOnTp1) req.breakevenOnTp1 = true;
      } else if (Number.isFinite(tp) && tp > 0) {
        req.targetPrice = tp;
      }
    } else if (
      showPerpControls &&
      (tpPrice.trim() ||
        slPrice.trim() ||
        parsedTpLegs.length > 0 ||
        inlineTrailPct.trim())
    ) {
      const sp = Number(slPrice);
      const tp = Number(tpPrice);
      if (Number.isFinite(sp) && sp > 0) req.stopPrice = sp;
      if (parsedTpLegs.length > 0) {
        req.takeProfitLegs = parsedTpLegs;
        if (breakevenOnTp1) req.breakevenOnTp1 = true;
      } else if (Number.isFinite(tp) && tp > 0) {
        req.targetPrice = tp;
      }
      const trPct = Number(inlineTrailPct);
      if (Number.isFinite(trPct) && trPct >= 0.1 && trPct <= 50) {
        req.trailPercent = trPct;
      }
    }
    if (strategy === "chase_limit") {
      const off = Number(chaseOffsetBps);
      if (Number.isFinite(off) && off >= 0) req.chaseOffsetBps = off;
      const cap = Number(chaseMaxPrice);
      if (Number.isFinite(cap) && cap > 0) req.chaseMaxPrice = cap;
      req.timeInForce = "Alo";
    }
    if (strategy === "iceberg") {
      const clip = Number(icebergClipSize);
      const sl = Number.parseInt(icebergSlices, 10);
      if (Number.isFinite(clip) && clip > 0 && clip < normQty) {
        req.clipSize = clip;
      } else if (Number.isFinite(sl) && sl >= 2 && sl <= 50) {
        req.slices = sl;
      }
    }
    if (
      strategy === "stop_market" ||
      strategy === "stop_limit" ||
      strategy === "trailing_pct"
    ) {
      const tr = Number(triggerPrice);
      if (Number.isFinite(tr) && tr > 0) req.triggerPrice = tr;
    }
    if (strategy === "trailing_pct") {
      const pct = Number(trailPct);
      if (Number.isFinite(pct) && pct > 0) req.trailPercent = pct;
    }
    if (strategy === "trailing_atr") {
      const m = Number(atrMult);
      if (Number.isFinite(m) && m > 0) req.atrMultiplier = m;
    } else if (strategy === "grid" || strategy === "scaled") {
      const lo = Number(gridLower);
      const hi = Number(gridUpper);
      const lv = Number.parseInt(gridLevels, 10);
      if (Number.isFinite(lo) && lo > 0) req.gridLower = lo;
      if (Number.isFinite(hi) && hi > 0) req.gridUpper = hi;
      if (Number.isFinite(lv) && lv > 0) req.gridLevels = lv;
    } else if (strategy === "dca" || strategy === "twap") {
      const sl = Number.parseInt(slices, 10);
      const cad = Number.parseInt(cadence, 10);
      if (Number.isFinite(sl) && sl > 0) req.slices = sl;
      if (Number.isFinite(cad) && cad > 0) req.intervalSeconds = cad;
    }
    if (strategy !== "chase_limit") {
      if (isLiveVenue) {
        req.timeInForce =
          strategy === "market"
            ? "Ioc"
            : timeInForce === "Fok"
              ? "Ioc"
              : timeInForce;
      } else if (execMode === "paper") {
        req.timeInForce = strategy === "market" ? "Ioc" : timeInForce;
      }
    }
    if (isHlSpot && isLiveVenue) {
      req.leverage = 1;
      req.reduceOnly = false;
    } else if (isPerpVenue || isPaperPerpTicket) {
      const lev = Number.parseInt(leverage, 10);
      if (Number.isFinite(lev) && lev > 0) req.leverage = lev;
      req.marginMode = marginMode;
      req.reduceOnly = reduceOnly;
    } else if (isHlPerpTicket) {
      req.leverage = clampedLev;
      req.marginMode = marginMode;
    }
    if (canSimulateDepth) {
      req.paperModel = paperModel;
      if (paperModel === "depth") {
        req.venue =
          hlNetwork === "testnet"
            ? `${effectiveVenue}_testnet`
            : effectiveVenue;
        req.timeInForce = depthTif === "fok" ? "Fok" : "Ioc";
      }
    }
    onSubmitTrade(req);
  }

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    submitOrderForSide(side);
  }

  const buyLabel = showPerpControls ? t("Long") : t("Buy");
  const sellLabel = showPerpControls ? t("Short") : t("Sell");

  return (
    <form
      className="trd-composer-form"
      data-testid="trade-ticket-pane"
      onSubmit={handleSubmit}
    >
      <div className="trd-ticket-head">
        <div
          className="trd-ticket-head-left"
          data-testid="trade-market-kind-chip"
          data-market-kind={marketKind}
        >
          <div className="trade-tile-menu-anchor" ref={accountMenuRef}>
            <button
              type="button"
              className="wt-pill-btn trd-acct-trigger"
              aria-label={t("Account")}
              aria-expanded={accountMenuOpen}
              onClick={() => setAccountMenuOpen((o) => !o)}
            >
              <span className="trd-acct-trigger-name">
                {unavailable
                  ? t("Unavailable") + " · " + (selectedAccountId ?? accountId)
                  : selectedAccount.id === "paper"
                    ? t("Paper")
                    : selectedAccount.label
                        .replace(
                          /\s*[·(]\s*(testnet|mainnet|hyperliquid|lighter|perp|spot)\)?/gi,
                          "",
                        )
                        .replace(/\s+(testnet|mainnet)$/i, "")
                        .trim() || selectedAccount.label}
              </span>
              {selectedVenueAccount?.policy.frozen && (
                <span className="wt-role-chip is-danger trd-acct-mini-tag">
                  {t("Frozen")}
                </span>
              )}
              <ChevronDown size={12} aria-hidden="true" />
            </button>
            {accountMenuOpen && (
              <div className="trade-tile-popover is-list wt-account-popover">
                {accountOptions.map((a) => {
                  const isActiveSol =
                    a.id === selectedAccount?.id &&
                    a.id.startsWith("@wallet:") &&
                    solanaBalance;
                  const vAcct = a.id.startsWith("venue:")
                    ? venueAccounts.find(
                        (va) => va.id === a.id.slice("venue:".length),
                      )
                    : undefined;
                  return (
                    <button
                      key={a.id}
                      type="button"
                      className={accountId === a.id ? "is-selected" : ""}
                      onClick={() => {
                        setAccountId(a.id);
                        onAccountChange?.(a.id);
                        setAccountMenuOpen(false);
                      }}
                    >
                      <span>{a.id === "paper" ? t("Paper") : a.label}</span>
                      <span className="mono wt-muted-mini">
                        {isActiveSol
                          ? `${Number(solanaBalance.sol || 0).toFixed(2)} SOL${typeof solanaBalance.totalUsd === "number" && solanaBalance.totalUsd > 0 ? ` · ${formatCurrencyUSD(solanaBalance.totalUsd)}` : ""}`
                          : vAcct
                            ? `${formatCurrencyUSD(vAcct.accountValueUsd || 0)}${vAcct.network === "testnet" ? ` · ${t("Testnet")}` : ""}`
                            : a.id === "paper"
                              ? t("Sim")
                              : a.role || a.executionMode}
                      </span>
                    </button>
                  );
                })}
                {selectedVenueAccount && onChangeVaultAddress && (
                  <div className="trd-acct-subacct-block">
                    <span className="wt-field-label">
                      {t("Subaccount / Vault")}
                    </span>
                    <select
                      aria-label={t("Subaccount / Vault")}
                      data-testid="trade-hl-subaccount-select"
                      value={
                        subAccounts.some(
                          (sa) => sa.subAccountUser === selectedVaultAddress,
                        ) || selectedVaultAddress === ""
                          ? selectedVaultAddress
                          : "__custom__"
                      }
                      onChange={(e) => {
                        if (e.target.value === "__custom__") {
                          setCustomVaultDraft(selectedVaultAddress);
                          setCustomVaultOpen(true);
                        } else {
                          setCustomVaultOpen(false);
                          onChangeVaultAddress(e.target.value);
                        }
                      }}
                    >
                      <option value="">{t("Master account")}</option>
                      {subAccounts.map((sa) => (
                        <option
                          key={sa.subAccountUser}
                          value={sa.subAccountUser}
                        >
                          {`${sa.name} (${shortAddress(sa.subAccountUser)})`}
                        </option>
                      ))}
                      <option value="__custom__">
                        {selectedVaultAddress &&
                        !subAccounts.some(
                          (sa) => sa.subAccountUser === selectedVaultAddress,
                        )
                          ? `${t("Vault")}: ${shortAddress(selectedVaultAddress)}`
                          : t("External Vault 0x…")}
                      </option>
                    </select>
                    {customVaultOpen && (
                      <div className="trd-dock-row-actions">
                        <input
                          type="text"
                          value={customVaultDraft}
                          placeholder="0x..."
                          data-testid="trade-hl-custom-vault-input"
                          onChange={(e) => setCustomVaultDraft(e.target.value)}
                          style={{ flex: 1, minWidth: 0 }}
                        />
                        <button
                          type="button"
                          className="trade-mini-btn"
                          data-testid="trade-hl-custom-vault-apply"
                          onClick={() => {
                            const trimmed = customVaultDraft.trim();
                            if (/^0x[0-9a-fA-F]{40}$/.test(trimmed)) {
                              onChangeVaultAddress(trimmed);
                              setCustomVaultOpen(false);
                            } else if (trimmed === "") {
                              onChangeVaultAddress("");
                              setCustomVaultOpen(false);
                            }
                          }}
                        >
                          {t("Apply")}
                        </button>
                      </div>
                    )}
                  </div>
                )}
                {onManageWallets && (
                  <button
                    type="button"
                    className="wt-account-manage-btn"
                    onClick={() => {
                      setAccountMenuOpen(false);
                      onManageWallets();
                    }}
                  >
                    <span>{t("Manage wallets")}</span>
                    <span className="mono wt-muted-mini">→</span>
                  </button>
                )}
              </div>
            )}
          </div>
        </div>

        <div className="trd-ticket-head-actions">
          {!isSolanaWallet && (
            <button
              type="button"
              className="icon-button"
              data-testid="trade-risk-calc-btn"
              aria-label={t("Position Sizer")}
              title={t("Position Sizer")}
              onClick={() => setSizerOpen(true)}
            >
              <Calculator size={13} aria-hidden="true" />
            </button>
          )}
          {selectedVenueAccount && onOpenHlFunding && (
            <button
              type="button"
              className="icon-button"
              data-testid="ticket-hl-fund-btn"
              aria-label={t("Deposit / Withdraw")}
              title={`${t("Perp ↔ Spot")} · ${t("Deposit / Withdraw")}`}
              onClick={() => onOpenHlFunding("transfer")}
            >
              <ArrowLeftRight size={13} aria-hidden="true" />
            </button>
          )}
          {execMode === "paper" && !isSolanaWallet && paperAccount && (
            <button
              type="button"
              className={`icon-button ${paperSettingsOpen ? "is-selected" : ""}`}
              data-testid="paper-settings-btn"
              aria-label={t("Paper settings")}
              title={t("Paper settings")}
              onClick={() => setPaperSettingsOpen((v) => !v)}
            >
              <Settings size={13} aria-hidden="true" />
            </button>
          )}
          <button
            type="button"
            className={`icon-button ${limitsOpen ? "is-selected" : ""} ${trade?.policy.drawdownTripped || drawdownStatus?.tripped ? "is-danger-dot" : ""}`}
            data-testid="trade-limits-btn"
            aria-label={t("Limits")}
            aria-haspopup="dialog"
            aria-expanded={limitsOpen}
            title={
              trade?.policy.drawdownTripped || drawdownStatus?.tripped
                ? t("Drawdown breaker tripped")
                : t("Limits")
            }
            onClick={() => setLimitsOpen(true)}
          >
            <Shield size={13} aria-hidden="true" />
          </button>
          {onOpenTasks && (
            <button
              type="button"
              className="icon-button"
              data-testid="trade-ticket-automate-btn"
              aria-label={t("Automate")}
              title={`${t("Automate")} · ${t("Tasks")}`}
              onClick={onOpenTasks}
            >
              <Zap size={13} aria-hidden="true" />
            </button>
          )}
        </div>
      </div>

      {!(isRefOnly && !refExpanded) && (
        <div className="trd-composer-tabs-pin">
          {isSolanaWallet ? (
            <div
              className="wt-strat-row"
              role="tablist"
              aria-label={t("Solana order mode")}
              ref={solModeMenuRef}
            >
              {SOLANA_PRIMARY_MODES.map((m) => (
                <button
                  key={m.id}
                  type="button"
                  role="tab"
                  aria-selected={solanaTab === m.id}
                  className={`wt-strat-btn${solanaTab === m.id ? " is-selected" : ""}`}
                  onClick={() => {
                    setSolanaTab(m.id);
                    setSolModeMenuOpen(false);
                  }}
                >
                  {t(m.label)}
                </button>
              ))}
              <div className="trade-tile-menu-anchor wt-strat-more-anchor">
                {(() => {
                  const activeAdvanced = SOLANA_ADVANCED_MODES.find(
                    (m) => m.id === solanaTab,
                  );
                  return (
                    <button
                      type="button"
                      className={`wt-strat-btn wt-strat-more-btn${activeAdvanced ? " is-selected" : ""}`}
                      aria-haspopup="menu"
                      aria-expanded={solModeMenuOpen}
                      data-testid="sol-mode-more-btn"
                      onClick={() => setSolModeMenuOpen((v) => !v)}
                    >
                      <span>{t(activeAdvanced?.label ?? "More")}</span>
                      <ChevronDown size={11} aria-hidden="true" />
                    </button>
                  );
                })()}
                {solModeMenuOpen && (
                  <div
                    className="trade-tile-popover is-list wt-strat-more-menu"
                    role="menu"
                    data-testid="sol-mode-more-menu"
                  >
                    {SOLANA_ADVANCED_MODES.map((m) => (
                      <button
                        key={m.id}
                        type="button"
                        role="menuitem"
                        data-testid={`sol-mode-opt-${m.id}`}
                        className={solanaTab === m.id ? "is-selected" : ""}
                        onClick={() => {
                          setSolanaTab(m.id);
                          setSolModeMenuOpen(false);
                        }}
                      >
                        {t(m.label)}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            </div>
          ) : (
            <div
              className="wt-strat-row"
              role="group"
              aria-label={t("Strategy")}
              ref={stratMenuRef}
            >
              {PRIMARY_STRATEGIES.map((st) => (
                <button
                  key={st.id}
                  type="button"
                  className={`wt-strat-btn ${strategy === st.id ? "is-selected" : ""}`}
                  aria-pressed={strategy === st.id}
                  onClick={() => {
                    setStrategy(st.id);
                    setStratMenuOpen(false);
                  }}
                >
                  {t(st.label)}
                </button>
              ))}
              <div className="trade-tile-menu-anchor wt-strat-more-anchor">
                {(() => {
                  const activeAdvanced = visibleAdvancedStrategies.find(
                    (st) => st.id === strategy,
                  );
                  return (
                    <button
                      type="button"
                      className={`wt-strat-btn wt-strat-more-btn ${activeAdvanced ? "is-selected" : ""}`}
                      aria-haspopup="menu"
                      aria-expanded={stratMenuOpen}
                      data-testid="order-type-more-btn"
                      onClick={() => setStratMenuOpen((v) => !v)}
                    >
                      <span>{t(activeAdvanced?.label ?? "More")}</span>
                      <ChevronDown size={11} aria-hidden="true" />
                    </button>
                  );
                })()}
                {stratMenuOpen && (
                  <div
                    className="trade-tile-popover is-list wt-strat-more-menu"
                    role="menu"
                    data-testid="order-type-more-menu"
                  >
                    {visibleAdvancedStrategies.map((st) => (
                      <button
                        key={st.id}
                        type="button"
                        role="menuitem"
                        className={strategy === st.id ? "is-selected" : ""}
                        onClick={() => {
                          setStrategy(st.id);
                          setStratMenuOpen(false);
                        }}
                      >
                        {t(st.label)}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      )}

      <div className="trd-composer-body">
        {canSimulateDepth && (
          <>
            <div className="wt-field-row">
              <label>
                {t("Paper fills")}
                <select
                  data-testid="paper-model"
                  value={paperModel}
                  onChange={(e) =>
                    setPaperModel(
                      e.target.value === "depth" ? "depth" : "standard",
                    )
                  }
                >
                  <option value="standard">{t("Standard")}</option>
                  <option value="depth">{t("Book depth")}</option>
                </select>
              </label>
              {paperModel === "depth" && (
                <label>
                  {t("Fill policy")}
                  <select
                    aria-label={t("Fill policy")}
                    value={depthTif}
                    onChange={(e) =>
                      setDepthTif(e.target.value === "fok" ? "fok" : "ioc")
                    }
                  >
                    <option value="ioc">{t("IOC · Allow partial")}</option>
                    <option value="fok">{t("FOK · Full size only")}</option>
                  </select>
                </label>
              )}
            </div>
            {paperModel === "depth" && (
              <p className="subtle">
                {t(
                  "One fresh snapshot per order, up to 25 levels. Immediate taker fee, no extra slippage, latency or queue. Unfilled size is cancelled.",
                )}
              </p>
            )}
          </>
        )}
        {isRefOnly && refExpanded && (
          <div className="wt-field-row">
            {crossHlMatch ? (
              <div
                className="trd-exec-route-seg"
                role="group"
                aria-label={t("Exec via HL")}
                data-testid="trade-exec-route-toggle"
              >
                <button
                  type="button"
                  className={`trade-mini-btn ${!routeViaHl ? "is-selected" : ""}`}
                  aria-pressed={!routeViaHl}
                  onClick={() => setRouteViaHl(false)}
                >
                  {t("Paper")}
                </button>
                <button
                  type="button"
                  className={`trade-mini-btn ${routeViaHl ? "is-selected" : ""}`}
                  data-testid="trade-exec-via-hl-btn"
                  aria-pressed={routeViaHl}
                  onClick={() => setRouteViaHl(true)}
                >
                  {t("Exec via HL")}
                </button>
                <button
                  type="button"
                  className="trade-mini-btn"
                  aria-label={t("Collapse")}
                  onClick={() => setRefExpanded(false)}
                >
                  ×
                </button>
              </div>
            ) : (
              <div className="trd-exec-route-seg">
                <span
                  className="wt-role-chip"
                  data-testid="trade-readonly-badge"
                >
                  {t("Read-only · Paper")}
                </span>
                <button
                  type="button"
                  className="trade-mini-btn"
                  aria-label={t("Collapse")}
                  onClick={() => setRefExpanded(false)}
                >
                  ×
                </button>
              </div>
            )}
          </div>
        )}

        {isRefOnly && !refExpanded ? (
          <div
            className="trd-ref-collapsed-card"
            data-testid="trade-ref-collapsed-card"
          >
            <div className="trd-ref-collapsed-head">
              <strong>{t("Reference Chart")}</strong>
              <span className="wt-venue-tag">
                {venueDisplayName(normVenue)} · {symbol}
              </span>
            </div>
            <div className="trd-ref-collapsed-actions">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => {
                  setRouteViaHl(false);
                  setRefExpanded(true);
                }}
              >
                {t("Paper")}
              </button>
              {crossHlMatch ? (
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  data-testid="trade-exec-via-hl-btn"
                  onClick={() => {
                    setRouteViaHl(true);
                    setRefExpanded(true);
                  }}
                >
                  {t("Exec via HL")}
                </button>
              ) : (
                <span
                  className="wt-role-chip"
                  data-testid="trade-readonly-badge"
                >
                  {t("Read-only · Paper")}
                </span>
              )}
            </div>
          </div>
        ) : (
          <>
            {execMode === "live" &&
              (((isHlVenue || isLighterVenue) &&
                selectedVenueAccount?.network === "mainnet" &&
                (mainnetLiveForbidden ||
                  mainnetLiveEnabled === false ||
                  selectedVenueAccount.policy.liveTradingEnabled !== true)) ||
                (isSolanaWallet &&
                  matchedSolWallet &&
                  (() => {
                    const cl = (
                      matchedSolWallet.rpc?.cluster || ""
                    ).toLowerCase();
                    return (
                      cl !== "devnet" &&
                      cl !== "testnet" &&
                      (mainnetLiveForbidden || mainnetLiveEnabled === false)
                    );
                  })())) && (
                <div
                  className="trd-builder-fee-bar"
                  data-testid="trade-enable-wallet-live-bar"
                >
                  <span className="trd-builder-fee-label">
                    <ShieldCheck size={13} aria-hidden="true" />
                    <span>
                      {mainnetLiveForbidden
                        ? t("Locked by CLI")
                        : t("Live Trading")}
                    </span>
                  </span>
                  {!mainnetLiveForbidden && onEnableWalletLive && (
                    <button
                      type="button"
                      className="trade-mini-btn is-selected"
                      data-testid="trade-enable-wallet-live-btn"
                      disabled={busy}
                      onClick={() => void onEnableWalletLive()}
                    >
                      {t("Enable Live")}
                    </button>
                  )}
                </div>
              )}

            {isLighterVenue &&
              execMode === "live" &&
              selectedVenueAccount?.accountType === "lighter_api" &&
              !selectedVenueAccount.lighterKeyRegistered &&
              onManageWallets && (
                <div
                  className="trd-builder-fee-bar"
                  data-testid="trade-lighter-register-bar"
                >
                  <span className="trd-builder-fee-label">
                    <ShieldCheck size={13} aria-hidden="true" />
                    <span>{t("Lighter L2 key unregistered")}</span>
                  </span>
                  <button
                    type="button"
                    className="trade-mini-btn is-selected"
                    data-testid="trade-lighter-register-btn"
                    onClick={onManageWallets}
                  >
                    {t("Register")}
                  </button>
                </div>
              )}

            {isLighterVenue &&
              execMode === "live" &&
              selectedVenueAccount?.accountType === "lighter_api" &&
              selectedVenueAccount.network === "mainnet" &&
              selectedVenueAccount.lighterKeyRegistered &&
              (selectedVenueAccount.integratorAccountIndex ?? 0) > 0 &&
              !isLighterIntegratorTierEligible(
                selectedVenueAccount.lighterUserTier,
              ) &&
              onChangeLighterTier && (
                <div
                  className="trd-builder-fee-bar"
                  data-testid="trade-lighter-tier-bar"
                  title={t(
                    "Lighter Plus tier (0.004% maker / 0.01% taker, 4,000 tx/min) is required for Fased integrator fees",
                  )}
                >
                  <span className="trd-builder-fee-label">
                    <ShieldCheck size={13} aria-hidden="true" />
                    <span>{t("Lighter Plus tier required")}</span>
                  </span>
                  <button
                    type="button"
                    className="trade-mini-btn is-selected"
                    data-testid="trade-lighter-switch-plus-btn"
                    disabled={busy}
                    onClick={() =>
                      void onChangeLighterTier(selectedVenueAccount, "plus")
                    }
                  >
                    {t("Switch to Plus")}
                  </button>
                </div>
              )}

            {isLighterVenue &&
              execMode === "live" &&
              selectedVenueAccount?.accountType === "lighter_api" &&
              selectedVenueAccount.network === "mainnet" &&
              selectedVenueAccount.lighterKeyRegistered &&
              (selectedVenueAccount.integratorAccountIndex ?? 0) > 0 &&
              isLighterIntegratorTierEligible(
                selectedVenueAccount.lighterUserTier,
              ) &&
              !selectedVenueAccount.integratorFeeApproved &&
              onApproveLighterIntegrator && (
                <div
                  className="trd-builder-fee-bar"
                  data-testid="trade-approve-integrator-bar"
                  title={`#${selectedVenueAccount.integratorAccountIndex} · ${t("Taker")} ${selectedVenueAccount.integratorFeeRatePct || "0.03%"} · ${t("Maker")} ${selectedVenueAccount.integratorMakerFeeRatePct || "0.01%"}`}
                >
                  <span className="trd-builder-fee-label">
                    <ShieldCheck size={13} aria-hidden="true" />
                    <span>{`${t("Integrator fee")} (${selectedVenueAccount.integratorFeeRatePct || "0.03%"} / ${selectedVenueAccount.integratorMakerFeeRatePct || "0.01%"})`}</span>
                  </span>
                  <button
                    type="button"
                    className="trade-mini-btn is-selected"
                    data-testid="trade-approve-integrator-btn"
                    disabled={busy}
                    onClick={() =>
                      void onApproveLighterIntegrator(selectedVenueAccount)
                    }
                  >
                    {t("Approve")}
                  </button>
                </div>
              )}

            {isHlVenue &&
              execMode === "live" &&
              selectedVenueAccount?.network === "mainnet" &&
              selectedVenueAccount.builderAddress &&
              !selectedVenueAccount.builderFeeApproved &&
              onApproveBuilderFee && (
                <div
                  className="trd-builder-fee-bar"
                  data-testid="trade-approve-builder-fee-bar"
                  title={t(
                    "Covers native Perps, Spot & all HIP-3 (xyz) markets",
                  )}
                >
                  <span className="trd-builder-fee-label">
                    <ShieldCheck size={13} aria-hidden="true" />
                    <span>{`${t("Builder fee")} (${selectedVenueAccount.builderFeeRatePct || "0.03%"})`}</span>
                  </span>
                  <button
                    type="button"
                    className="trade-mini-btn is-selected"
                    data-testid="trade-approve-builder-fee-btn"
                    disabled={busy}
                    onClick={() =>
                      void onApproveBuilderFee(selectedVenueAccount)
                    }
                  >
                    {t("Approve")}
                  </button>
                </div>
              )}

            {execMode === "paper" &&
              !isSolanaWallet &&
              paperAccount &&
              paperSettingsOpen && (
                <div className="trd-paper-strip">
                  <div
                    className="trd-paper-settings is-standalone"
                    data-testid="paper-settings-drawer"
                  >
                    <div className="trade-ticket-pair">
                      <label>
                        <span>{t("Starting capital")}</span>
                        <input
                          aria-label={t("Starting capital")}
                          type="number"
                          min="100"
                          step="100"
                          value={paperCapInput}
                          onChange={(e) => setPaperCapInput(e.target.value)}
                        />
                      </label>
                      <label>
                        <span>{t("Slippage (bps)")}</span>
                        <input
                          aria-label={t("Slippage (bps)")}
                          type="number"
                          min="0"
                          max="500"
                          step="1"
                          value={paperSlipInput}
                          onChange={(e) => setPaperSlipInput(e.target.value)}
                        />
                      </label>
                    </div>
                    <div className="trade-ticket-pair">
                      <label>
                        <span>{t("Maker (bps)")}</span>
                        <input
                          aria-label={t("Maker (bps)")}
                          type="number"
                          min="0"
                          max="500"
                          step="0.5"
                          value={paperMakerInput}
                          onChange={(e) => setPaperMakerInput(e.target.value)}
                        />
                      </label>
                      <label>
                        <span>{t("Taker (bps)")}</span>
                        <input
                          aria-label={t("Taker (bps)")}
                          type="number"
                          min="0"
                          max="500"
                          step="0.5"
                          value={paperTakerInput}
                          onChange={(e) => setPaperTakerInput(e.target.value)}
                        />
                      </label>
                    </div>
                    <div className="trd-paper-settings-actions">
                      {onUpdatePaperAccount && (
                        <button
                          type="button"
                          className="trade-mini-btn is-selected"
                          disabled={busy}
                          onClick={() => {
                            const cap = Number(paperCapInput);
                            const mk = Number(paperMakerInput);
                            const tk = Number(paperTakerInput);
                            const sl = Number(paperSlipInput);
                            void onUpdatePaperAccount({
                              ...(Number.isFinite(cap) && cap >= 100
                                ? { initialCapitalUsd: cap }
                                : {}),
                              ...(Number.isFinite(mk) && mk >= 0
                                ? { makerFeeBps: mk }
                                : {}),
                              ...(Number.isFinite(tk) && tk >= 0
                                ? { takerFeeBps: tk }
                                : {}),
                              ...(Number.isFinite(sl) && sl >= 0
                                ? { slippageBps: sl }
                                : {}),
                            });
                          }}
                        >
                          {t("Save")}
                        </button>
                      )}
                      {onResetPaperAccount && (
                        <button
                          type="button"
                          className="trade-danger-btn"
                          data-testid="paper-reset-btn"
                          disabled={busy}
                          onClick={() => {
                            const cap = Number(paperCapInput);
                            void onResetPaperAccount(
                              Number.isFinite(cap) && cap >= 100
                                ? cap
                                : undefined,
                            );
                          }}
                        >
                          <RotateCcw size={12} aria-hidden="true" />
                          <span>{t("Reset")}</span>
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              )}

            {isSolanaWallet ? (
              <div className="trd-swap-stack" data-testid="trade-jupiter-swap">
                {solanaTab === "swap" ? (
                  (() => {
                    const effectiveCluster =
                      solanaBalance?.cluster ||
                      matchedSolWallet?.rpc?.cluster ||
                      undefined;
                    const effectiveMinReserve =
                      matchedSolWallet?.policy?.minReserveLamports;
                    const effectiveMaxSlippage =
                      matchedSolWallet?.policy?.maxSlippageBps;
                    return (
                      <SolanaSwapComposer
                        walletId={accountId}
                        cluster={effectiveCluster}
                        minReserveLamports={effectiveMinReserve}
                        maxSlippageBps={effectiveMaxSlippage}
                        balance={solanaBalance}
                        initialInputMint={swapInMint}
                        initialOutputMint={swapOutMint}
                        quickSellPreset={quickSellPreset}
                        allSolanaWallets={allSolanaWallets}
                        busy={busy || Boolean(trade?.killSwitchActive)}
                        compact
                        onOutputMintChange={onSelectSolanaChartToken}
                        onFetchQuote={async (req) => {
                          if (!onQuoteJupiterSwap) return null;
                          const r = await onQuoteJupiterSwap(req);
                          return r ?? null;
                        }}
                        onSubmitSwap={(req) => onExecuteJupiterSwap?.(req)}
                        onBatchSwap={onBatchSolanaSwap}
                      />
                    );
                  })()
                ) : (
                  <SolanaTriggersComposer
                    walletId={accountId}
                    mode={solanaTab}
                    balance={solanaBalance}
                    minReserveLamports={
                      matchedSolWallet?.policy?.minReserveLamports
                    }
                    maxSlippageBps={matchedSolWallet?.policy?.maxSlippageBps}
                    initialInputMint={swapInMint}
                    initialOutputMint={swapOutMint}
                    busy={busy || Boolean(trade?.killSwitchActive)}
                    onCreateTrigger={(req) => onCreateSolanaTrigger?.(req)}
                  />
                )}
              </div>
            ) : (
              <>
                <div className="wt-amount-card">
                  <div className="wt-amount-top">
                    <div className="trd-size-head-left">
                      <span className="wt-field-label">{t("Size")}</span>
                      {marketKind === "spot" &&
                        effectiveSpotBaseAvail !== null && (
                          <span
                            className="trd-spot-side-pills"
                            role="group"
                            aria-label={t("Sizing side")}
                          >
                            <button
                              type="button"
                              data-testid="spot-size-side-buy"
                              className={`trade-mini-btn${side === "buy" ? " is-selected" : ""}`}
                              aria-pressed={side === "buy"}
                              onClick={() => setSide("buy")}
                            >
                              {t("Buy")}
                            </button>
                            <button
                              type="button"
                              data-testid="spot-size-side-sell"
                              className={`trade-mini-btn${side === "sell" ? " is-selected" : ""}`}
                              aria-pressed={side === "sell"}
                              onClick={() => setSide("sell")}
                            >
                              {t("Sell")}
                            </button>
                          </span>
                        )}
                    </div>
                    {maxSizeBase <= 0 && (
                      <div className="wt-chip-group">
                        {["0.25", "0.5", "1", "5"].map((preset) => (
                          <button
                            key={preset}
                            type="button"
                            className={`trade-mini-btn ${qty === preset ? "is-selected" : ""}`}
                            onClick={() => {
                              setUsdcDraft(null);
                              userEditedQtyRef.current = true;
                              setQty(preset);
                            }}
                          >
                            {preset}
                          </button>
                        ))}
                      </div>
                    )}
                  </div>
                  <div className="trd-dual-size">
                    <div className="trd-dual-size-field">
                      <input
                        ref={qtyInputRef}
                        aria-label={t("Quantity")}
                        data-testid="trade-qty-base-input"
                        type="number"
                        step="any"
                        min="0"
                        className="wt-hero-input mono"
                        value={qty}
                        onChange={(e) => {
                          setUsdcDraft(null);
                          userEditedQtyRef.current = true;
                          setQty(e.target.value);
                        }}
                      />
                      <span className="trd-dual-unit mono">
                        {hlBaseUnit || symbol}
                      </span>
                    </div>
                    {(isHlVenue || refMarkPrice > 0) && (
                      <div className="trd-dual-size-field">
                        <input
                          aria-label="USDC"
                          data-testid="trade-qty-usdc-input"
                          type="number"
                          step="any"
                          min="0"
                          placeholder="0.00"
                          className="wt-hero-input mono"
                          value={displayUsdcInput}
                          onChange={(e) => {
                            const next = e.target.value;
                            userEditedQtyRef.current = true;
                            setUsdcDraft(next);
                            const n = Number(next);
                            if (
                              refMarkPrice > 0 &&
                              Number.isFinite(n) &&
                              n >= 0
                            ) {
                              const baseVal = n / refMarkPrice;
                              setQty(
                                baseVal > 0
                                  ? Number(
                                      baseVal.toFixed(szDecClamped),
                                    ).toString()
                                  : "0",
                              );
                            }
                          }}
                          onBlur={() => setUsdcDraft(null)}
                        />
                        <span className="trd-dual-unit mono">USDC</span>
                      </div>
                    )}
                  </div>
                  {maxSizeBase > 0 && (
                    <SegmentedSlider
                      value={currentSizePct}
                      min={0}
                      max={100}
                      step={1}
                      stops={[0, 25, 50, 75, 100]}
                      suffix="%"
                      ariaLabel={t("Size slider")}
                      inputAriaLabel={t("Size %")}
                      testId="trade-size-slider"
                      inputTestId="trade-size-pct-input"
                      onChange={applySizePercent}
                    />
                  )}
                </div>

                {(strategy === "limit" ||
                  strategy === "bracket" ||
                  strategy === "stop_limit" ||
                  strategy === "iceberg" ||
                  strategy === "trailing_atr" ||
                  strategy === "grid" ||
                  strategy === "dca" ||
                  strategy === "twap") && (
                  <div className="wt-inline-fields">
                    <label>
                      <span className="wt-amount-top">
                        <span>{t("Entry price")}</span>
                        {liveMarkPrice > 0 && (
                          <span className="wt-chip-group">
                            <button
                              type="button"
                              className="trade-mini-btn"
                              data-testid="trade-bbo-btn"
                              onClick={() => {
                                const px = liveMarkPrice;
                                const step =
                                  effectiveInstrument?.tickSize &&
                                  effectiveInstrument.tickSize > 0
                                    ? effectiveInstrument.tickSize
                                    : px * 0.0001;
                                const bboPx =
                                  side === "buy"
                                    ? Math.max(step, px - step)
                                    : px + step;
                                setEntryPrice(
                                  Number(bboPx.toPrecision(5)).toString(),
                                );
                                if (strategy === "limit") {
                                  setTimeInForce("Alo");
                                }
                              }}
                            >
                              BBO
                            </button>
                            <button
                              type="button"
                              className="trade-mini-btn"
                              data-testid="trade-mid-btn"
                              onClick={() =>
                                setEntryPrice(
                                  Number(
                                    liveMarkPrice.toPrecision(5),
                                  ).toString(),
                                )
                              }
                            >
                              Mid
                            </button>
                          </span>
                        )}
                      </span>
                      <input
                        aria-label={t("Entry price")}
                        type="number"
                        step="any"
                        min="0"
                        placeholder="0.00"
                        value={entryPrice}
                        onChange={(e) => setEntryPrice(e.target.value)}
                      />
                    </label>
                  </div>
                )}

                {(strategy === "stop_market" ||
                  strategy === "stop_limit" ||
                  strategy === "trailing_pct") && (
                  <div className="wt-inline-fields">
                    <label>
                      <span>{t("Trigger price")}</span>
                      <input
                        aria-label={t("Trigger price")}
                        type="number"
                        step="any"
                        min="0"
                        placeholder={
                          strategy === "trailing_pct" ? t("Optional") : "0.00"
                        }
                        value={triggerPrice}
                        onChange={(e) => setTriggerPrice(e.target.value)}
                      />
                    </label>
                  </div>
                )}

                {strategy === "trailing_pct" && (
                  <div className="wt-inline-fields">
                    <label>
                      <span>{t("Trail %")}</span>
                      <input
                        aria-label={t("Trail %")}
                        type="number"
                        step="0.1"
                        min="0.1"
                        max="50"
                        value={trailPct}
                        onChange={(e) => setTrailPct(e.target.value)}
                      />
                    </label>
                  </div>
                )}

                {(strategy === "bracket" || strategy === "oco") && (
                  <div className="trade-ticket-pair">
                    <label>
                      <span>{t("Stop price")}</span>
                      <input
                        aria-label={t("Stop price")}
                        type="number"
                        step="any"
                        min="0"
                        value={stopPrice}
                        onChange={(e) => setStopPrice(e.target.value)}
                      />
                    </label>
                    <label>
                      <span>{t("Target price")}</span>
                      <input
                        aria-label={t("Target price")}
                        type="number"
                        step="any"
                        min="0"
                        value={targetPrice}
                        onChange={(e) => setTargetPrice(e.target.value)}
                      />
                    </label>
                  </div>
                )}

                {strategy === "trailing_atr" && (
                  <div className="wt-inline-fields">
                    <label>
                      <span>{t("ATR multiplier")}</span>
                      <input
                        aria-label={t("ATR multiplier")}
                        type="number"
                        step="0.1"
                        min="0.1"
                        value={atrMult}
                        onChange={(e) => setAtrMult(e.target.value)}
                      />
                    </label>
                  </div>
                )}

                {(strategy === "grid" || strategy === "scaled") && (
                  <div className="wt-inline-fields">
                    <div className="trade-ticket-pair">
                      <label>
                        <span>{t("Grid lower")}</span>
                        <input
                          aria-label={t("Grid lower")}
                          type="number"
                          step="any"
                          min="0"
                          value={gridLower}
                          onChange={(e) => setGridLower(e.target.value)}
                        />
                      </label>
                      <label>
                        <span>{t("Grid upper")}</span>
                        <input
                          aria-label={t("Grid upper")}
                          type="number"
                          step="any"
                          min="0"
                          value={gridUpper}
                          onChange={(e) => setGridUpper(e.target.value)}
                        />
                      </label>
                    </div>
                    <label>
                      <span>{t("Grid levels")}</span>
                      <input
                        aria-label={t("Grid levels")}
                        type="number"
                        min="2"
                        max="20"
                        value={gridLevels}
                        onChange={(e) => setGridLevels(e.target.value)}
                      />
                    </label>
                  </div>
                )}

                {(strategy === "dca" || strategy === "twap") &&
                  (isLiveVenue &&
                  strategy === "twap" &&
                  onSubmitHyperliquidTwap ? (
                    <div className="trade-ticket-pair">
                      <label>
                        <span>{t("Duration (min)")}</span>
                        <input
                          aria-label={t("Duration (min)")}
                          data-testid="trade-hl-twap-minutes"
                          type="number"
                          min="5"
                          max="1440"
                          value={twapMinutes}
                          onChange={(e) => setTwapMinutes(e.target.value)}
                        />
                      </label>
                      <label className="trd-check-row">
                        <input
                          type="checkbox"
                          checked={twapRandomize}
                          onChange={(e) => setTwapRandomize(e.target.checked)}
                        />
                        <span>{t("Randomize slices")}</span>
                      </label>
                    </div>
                  ) : (
                    <div className="trade-ticket-pair">
                      <label>
                        <span>{t("Slices")}</span>
                        <input
                          aria-label={t("Slices")}
                          type="number"
                          min="2"
                          max="50"
                          value={slices}
                          onChange={(e) => setSlices(e.target.value)}
                        />
                      </label>
                      <label>
                        <span>{t("Cadence (sec)")}</span>
                        <input
                          aria-label={t("Cadence (sec)")}
                          type="number"
                          min="5"
                          max="86400"
                          value={cadence}
                          onChange={(e) => setCadence(e.target.value)}
                        />
                      </label>
                    </div>
                  ))}

                {strategy === "chase_limit" && (
                  <div
                    className="trade-ticket-pair"
                    data-testid="trade-chase-fields"
                  >
                    <label>
                      <span>{t("BBO Offset (bps)")}</span>
                      <input
                        aria-label={t("BBO Offset (bps)")}
                        data-testid="trade-chase-offset-input"
                        type="number"
                        step="0.5"
                        min="0"
                        max="200"
                        value={chaseOffsetBps}
                        onChange={(e) => setChaseOffsetBps(e.target.value)}
                      />
                    </label>
                    <label>
                      <span>{t("Price Cap")}</span>
                      <input
                        aria-label={t("Price Cap")}
                        data-testid="trade-chase-cap-input"
                        type="number"
                        step="any"
                        min="0"
                        placeholder={t("Optional")}
                        value={chaseMaxPrice}
                        onChange={(e) => setChaseMaxPrice(e.target.value)}
                      />
                    </label>
                  </div>
                )}

                {strategy === "iceberg" && (
                  <div
                    className="trade-ticket-pair"
                    data-testid="trade-iceberg-fields"
                  >
                    <label>
                      <span>{t("Clips")}</span>
                      <input
                        aria-label={t("Clips")}
                        data-testid="trade-iceberg-slices-input"
                        type="number"
                        min="2"
                        max="50"
                        value={icebergSlices}
                        onChange={(e) => {
                          setIcebergSlices(e.target.value);
                          setIcebergClipSize("");
                        }}
                      />
                    </label>
                    <label>
                      <span>{`${t("Visible Clip")} (${hlBaseUnit || symbol})`}</span>
                      <input
                        aria-label={t("Visible Clip")}
                        data-testid="trade-iceberg-clip-input"
                        type="number"
                        step="any"
                        min="0"
                        placeholder={
                          computedBaseQty > 0 &&
                          Number.parseInt(icebergSlices, 10) >= 2
                            ? Number(
                                (
                                  computedBaseQty /
                                  Number.parseInt(icebergSlices, 10)
                                ).toFixed(szDecClamped),
                              ).toString()
                            : "0.00"
                        }
                        value={icebergClipSize}
                        onChange={(e) => setIcebergClipSize(e.target.value)}
                      />
                    </label>
                  </div>
                )}

                {showPerpControls && (
                  <div
                    className="trd-perp-box"
                    data-testid="trade-perp-controls"
                  >
                    <div className="wt-amount-top">
                      <div
                        className="wt-chip-group"
                        role="group"
                        aria-label={t("Margin mode")}
                      >
                        <button
                          type="button"
                          className={`trade-mini-btn ${marginMode === "isolated" ? "is-selected" : ""}`}
                          aria-pressed={marginMode === "isolated"}
                          onClick={() => setMarginMode("isolated")}
                        >
                          {t("Isolated")}
                        </button>
                        <button
                          type="button"
                          className={`trade-mini-btn ${marginMode === "cross" ? "is-selected" : ""}`}
                          aria-pressed={marginMode === "cross"}
                          disabled={onlyIsolated}
                          onClick={() => setMarginMode("cross")}
                        >
                          {t("Cross")}
                        </button>
                      </div>
                      <div className="wt-chip-group">
                        <span className="mono trd-lev-max-hint">{`${t("Max")} ${effectiveMaxLeverage}x`}</span>
                        {isPerpVenue && onUpdateHyperliquidLeverage && (
                          <button
                            type="button"
                            className="trade-mini-btn"
                            data-testid="trade-apply-leverage-btn"
                            disabled={busy}
                            onClick={() => {
                              const lev = Number.parseInt(leverage, 10);
                              if (!Number.isFinite(lev) || lev < 1) return;
                              void onUpdateHyperliquidLeverage({
                                symbol: effectiveSymbol,
                                leverage: Math.min(lev, effectiveMaxLeverage),
                                marginMode: onlyIsolated
                                  ? "isolated"
                                  : marginMode,
                              });
                            }}
                          >
                            {t("Apply")}
                          </button>
                        )}
                      </div>
                    </div>
                    <SegmentedSlider
                      value={clampedLev}
                      min={1}
                      max={effectiveMaxLeverage}
                      step={1}
                      suffix="x"
                      ariaLabel={t("Leverage slider")}
                      inputAriaLabel={t("Leverage")}
                      testId="trade-leverage-slider"
                      inputTestId="trade-leverage-input"
                      onChange={(nextLev) =>
                        setLeverage(String(Math.max(1, Math.round(nextLev))))
                      }
                    />
                  </div>
                )}

                {(isLiveVenue || execMode === "paper") && (
                  <div className="trd-opt-row">
                    <button
                      type="button"
                      className={`trd-opt-chip ${strategy === "chase_limit" || (strategy !== "market" && timeInForce === "Alo") ? "is-active" : ""}`}
                      data-testid="trade-opt-post"
                      aria-pressed={
                        strategy === "chase_limit" ||
                        (strategy !== "market" && timeInForce === "Alo")
                      }
                      disabled={
                        strategy === "market" || strategy === "chase_limit"
                      }
                      onClick={() =>
                        setTimeInForce((cur) => (cur === "Alo" ? "Gtc" : "Alo"))
                      }
                    >
                      {t("Post-only")}
                    </button>
                    {showPerpControls && (
                      <button
                        type="button"
                        className={`trd-opt-chip ${reduceOnly ? "is-active" : ""}`}
                        data-testid="trade-opt-reduce"
                        aria-pressed={reduceOnly}
                        onClick={() => setReduceOnly((v) => !v)}
                      >
                        {t("Reduce-only")}
                      </button>
                    )}
                    {showPerpControls &&
                      (strategy === "market" ||
                        strategy === "limit" ||
                        strategy === "chase_limit" ||
                        strategy === "iceberg") && (
                        <button
                          type="button"
                          className={`trd-opt-chip ${showTpSl || tpPrice.trim() || slPrice.trim() || tpLegs.length > 0 || inlineTrailPct.trim() ? "is-active" : ""}`}
                          data-testid="trade-opt-tpsl"
                          aria-pressed={
                            showTpSl ||
                            Boolean(
                              tpPrice.trim() ||
                              slPrice.trim() ||
                              tpLegs.length > 0 ||
                              inlineTrailPct.trim(),
                            )
                          }
                          onClick={() => setShowTpSl((v) => !v)}
                        >
                          TP/SL
                        </button>
                      )}
                    <select
                      className="trd-tif-inline"
                      aria-label={t("Time in force")}
                      value={
                        strategy === "market"
                          ? "Ioc"
                          : strategy === "chase_limit"
                            ? "Alo"
                            : timeInForce
                      }
                      disabled={
                        strategy === "market" || strategy === "chase_limit"
                      }
                      onChange={(e) =>
                        setTimeInForce(
                          e.target.value as "Gtc" | "Ioc" | "Fok" | "Alo",
                        )
                      }
                    >
                      <option value="Gtc">GTC</option>
                      <option value="Ioc">IOC</option>
                      {execMode === "paper" && <option value="Fok">FOK</option>}
                      <option value="Alo">ALO</option>
                    </select>
                  </div>
                )}

                {showPerpControls &&
                  (strategy === "market" ||
                    strategy === "limit" ||
                    strategy === "chase_limit" ||
                    strategy === "iceberg") &&
                  (showTpSl ||
                    tpPrice.trim() ||
                    slPrice.trim() ||
                    tpLegs.length > 0 ||
                    inlineTrailPct.trim()) && (
                    <div
                      className="trd-tpsl-box"
                      data-testid="trade-tpsl-drawer"
                    >
                      {tpLegs.length === 0 ? (
                        <div className="trade-ticket-pair trd-tpsl-inline">
                          <label>
                            <span className="trd-sizer-label-row">
                              <span>{t("TP (USDC)")}</span>
                              <button
                                type="button"
                                className="trade-mini-btn"
                                data-testid="trade-add-multi-tp-btn"
                                onClick={() => {
                                  const baseTp = tpPrice.trim();
                                  setTpPrice("");
                                  setTpLegs([
                                    { price: baseTp, sizePct: "50" },
                                    { price: "", sizePct: "50" },
                                  ]);
                                }}
                              >
                                <Plus size={10} aria-hidden="true" />
                                <span>{t("Multi-TP")}</span>
                              </button>
                            </span>
                            <input
                              aria-label={t("Take profit")}
                              data-testid="trade-tp-input"
                              type="number"
                              step="any"
                              min="0"
                              placeholder="—"
                              value={tpPrice}
                              onChange={(e) => setTpPrice(e.target.value)}
                            />
                          </label>
                          <label>
                            <span>{t("SL (USDC)")}</span>
                            <input
                              aria-label={t("Stop loss")}
                              data-testid="trade-sl-input"
                              type="number"
                              step="any"
                              min="0"
                              placeholder="—"
                              value={slPrice}
                              onChange={(e) => setSlPrice(e.target.value)}
                            />
                          </label>
                        </div>
                      ) : (
                        <div
                          className="trd-multitp-stack"
                          data-testid="trade-multitp-list"
                        >
                          <div className="wt-amount-top">
                            <span className="wt-field-label">
                              {t("Take Profit Targets")}
                            </span>
                            {tpLegs.length < 4 && (
                              <button
                                type="button"
                                className="trade-mini-btn"
                                data-testid="trade-add-tp-leg-btn"
                                onClick={() => {
                                  const nextLen = tpLegs.length + 1;
                                  const eqPct = Math.floor(100 / nextLen);
                                  const rem = 100 - eqPct * (nextLen - 1);
                                  setTpLegs([
                                    ...tpLegs.map((l) => ({
                                      ...l,
                                      sizePct: String(eqPct),
                                    })),
                                    { price: "", sizePct: String(rem) },
                                  ]);
                                }}
                              >
                                <Plus size={10} aria-hidden="true" />
                                <span>{`TP${tpLegs.length + 1}`}</span>
                              </button>
                            )}
                          </div>
                          {tpLegs.map((leg, idx) => (
                            <div
                              key={idx}
                              className="trd-multitp-row"
                              data-testid={`trade-tp-leg-${idx + 1}`}
                            >
                              <span className="mono trd-multitp-tag">{`TP${idx + 1}`}</span>
                              <input
                                type="number"
                                step="any"
                                min="0"
                                placeholder={t("Price")}
                                aria-label={`TP${idx + 1} ${t("Price")}`}
                                data-testid={`trade-tp-leg-price-${idx + 1}`}
                                className="mono"
                                value={leg.price}
                                onChange={(e) => {
                                  const v = e.target.value;
                                  setTpLegs((cur) =>
                                    cur.map((item, i) =>
                                      i === idx ? { ...item, price: v } : item,
                                    ),
                                  );
                                }}
                              />
                              <div className="trd-multitp-pct">
                                <input
                                  type="number"
                                  step="1"
                                  min="1"
                                  max="100"
                                  aria-label={`TP${idx + 1} %`}
                                  data-testid={`trade-tp-leg-pct-${idx + 1}`}
                                  className="mono"
                                  value={leg.sizePct}
                                  onChange={(e) => {
                                    const v = e.target.value;
                                    setTpLegs((cur) =>
                                      cur.map((item, i) =>
                                        i === idx
                                          ? { ...item, sizePct: v }
                                          : item,
                                      ),
                                    );
                                  }}
                                />
                                <span className="mono">%</span>
                              </div>
                              <button
                                type="button"
                                className="icon-button trd-multitp-del"
                                aria-label={t("Remove")}
                                onClick={() => {
                                  setTpLegs((cur) => {
                                    const next = cur.filter(
                                      (_, i) => i !== idx,
                                    );
                                    if (next.length <= 1) {
                                      if (next[0]?.price) {
                                        setTpPrice(next[0].price);
                                      }
                                      setBreakevenOnTp1(false);
                                      return [];
                                    }
                                    return next;
                                  });
                                }}
                              >
                                <Trash2 size={11} aria-hidden="true" />
                              </button>
                            </div>
                          ))}
                          <div className="trade-ticket-pair">
                            <label>
                              <span>{t("SL (USDC)")}</span>
                              <input
                                aria-label={t("Stop loss")}
                                data-testid="trade-sl-input"
                                type="number"
                                step="any"
                                min="0"
                                placeholder="—"
                                value={slPrice}
                                onChange={(e) => setSlPrice(e.target.value)}
                              />
                            </label>
                            {execMode === "paper" && (
                              <label>
                                <span>{t("Trail %")}</span>
                                <input
                                  aria-label={t("Trail %")}
                                  data-testid="trade-inline-trail-pct"
                                  type="number"
                                  step="0.1"
                                  min="0.1"
                                  max="50"
                                  placeholder="—"
                                  value={inlineTrailPct}
                                  onChange={(e) =>
                                    setInlineTrailPct(e.target.value)
                                  }
                                />
                              </label>
                            )}
                          </div>
                          <label className="trd-check-row trd-be-toggle">
                            <input
                              type="checkbox"
                              data-testid="trade-breakeven-tp1-toggle"
                              checked={breakevenOnTp1}
                              onChange={(e) =>
                                setBreakevenOnTp1(e.target.checked)
                              }
                            />
                            <span>{t("Move SL to breakeven on TP1")}</span>
                          </label>
                        </div>
                      )}
                      {tpLegs.length === 0 && execMode === "paper" && (
                        <div className="trd-inline-trail-row">
                          <label>
                            <span>{`${t("Trail %")} (${t("Optional")})`}</span>
                            <input
                              aria-label={t("Trail %")}
                              data-testid="trade-inline-trail-pct"
                              type="number"
                              step="0.1"
                              min="0.1"
                              max="50"
                              placeholder="—"
                              value={inlineTrailPct}
                              onChange={(e) =>
                                setInlineTrailPct(e.target.value)
                              }
                            />
                          </label>
                        </div>
                      )}
                    </div>
                  )}

                {showPerpControls &&
                  (strategy === "market" || strategy === "limit") &&
                  refMarkPrice > 0 &&
                  computedBaseQty > 0 &&
                  (Number(tpPrice) > 0 || Number(slPrice) > 0) && (
                    <div className="trd-tpsl-preview mono">
                      {Number(tpPrice) > 0 &&
                        (() => {
                          const tpPnl =
                            (side === "buy"
                              ? Number(tpPrice) - refMarkPrice
                              : refMarkPrice - Number(tpPrice)) *
                            computedBaseQty;
                          const roe =
                            estMarginUsdc > 0
                              ? (tpPnl / estMarginUsdc) * 100
                              : 0;
                          return (
                            <span className={tpPnl >= 0 ? "wt-pos" : "wt-neg"}>
                              {`TP ${tpPnl >= 0 ? "+" : ""}${tpPnl.toFixed(2)} USDC (${roe >= 0 ? "+" : ""}${roe.toFixed(1)}%)`}
                            </span>
                          );
                        })()}
                      {Number(slPrice) > 0 &&
                        (() => {
                          const slPnl =
                            (side === "buy"
                              ? Number(slPrice) - refMarkPrice
                              : refMarkPrice - Number(slPrice)) *
                            computedBaseQty;
                          const roe =
                            estMarginUsdc > 0
                              ? (slPnl / estMarginUsdc) * 100
                              : 0;
                          return (
                            <span className={slPnl >= 0 ? "wt-pos" : "wt-neg"}>
                              {`SL ${slPnl >= 0 ? "+" : ""}${slPnl.toFixed(2)} USDC (${roe >= 0 ? "+" : ""}${roe.toFixed(1)}%)`}
                            </span>
                          );
                        })()}
                    </div>
                  )}

                <div
                  className="wt-kv-rows trd-ticket-kv"
                  data-testid="trade-ticket-summary"
                >
                  {!(execMode === "paper" && paperAccount) && (
                    <div>
                      <span>{t("Available")}</span>
                      <strong className="mono">
                        {useSpotBaseSizing
                          ? `${(effectiveSpotBaseAvail ?? 0).toLocaleString("en-US", { maximumFractionDigits: 6 })} ${hlBaseUnit}`
                          : isHlVenue
                            ? `${availableUsdc.toLocaleString("en-US", { maximumFractionDigits: 2 })} USDC`
                            : formatCurrencyUSD(availableUsdc)}
                      </strong>
                    </div>
                  )}
                  {computedNotionalUsdc > 0 && (
                    <div>
                      <span>{t("Order Value")}</span>
                      <strong className="mono">
                        {isHlVenue
                          ? `${computedNotionalUsdc.toFixed(2)} USDC`
                          : formatCurrencyUSD(computedNotionalUsdc)}
                      </strong>
                    </div>
                  )}
                  {showPerpControls && estMarginUsdc > 0 && (
                    <div>
                      <span>{t("Est. Margin")}</span>
                      <strong className="mono">
                        {isHlVenue
                          ? `${estMarginUsdc.toFixed(2)} USDC`
                          : formatCurrencyUSD(estMarginUsdc)}
                      </strong>
                    </div>
                  )}
                  {computedNotionalUsdc > 0 && (
                    <div>
                      <span>{t("Est. Fee / Slip")}</span>
                      <strong className="mono" data-testid="ticket-est-fee">
                        {`${isHlVenue ? `${estFeeUsd.toFixed(2)} USDC` : formatCurrencyUSD(estFeeUsd)} (${estFeeBps.toFixed(1)}bp${estSlippageBps > 0 ? ` · ~${estSlippageBps.toFixed(1)}bp` : ""})`}
                      </strong>
                    </div>
                  )}
                  {estLiqPrice !== null && (
                    <div>
                      <span>{`${t("Est. Liq Price")} (${marginMode === "isolated" ? t("Iso") : t("Cross")})`}</span>
                      <strong className="mono" data-testid="ticket-est-liq">
                        {estLiqPrice <= 0
                          ? t("None")
                          : isHlVenue
                            ? `${formatMarketPrice(estLiqPrice)} USDC`
                            : `$${formatMarketPrice(estLiqPrice)}`}
                      </strong>
                    </div>
                  )}
                  {showPerpControls && (
                    <div>
                      <span>{t("Next Funding")}</span>
                      <strong
                        className="mono"
                        data-testid="ticket-next-funding"
                      >
                        {`${
                          isHlPerpTicket
                            ? formatHyperliquidFunding8h(effectiveInstrument)
                            : `${((paperAccount?.fundingRate8hBps ?? 1) / 100).toFixed(4)}%`
                        }${fundingCountdown ? ` · ${fundingCountdown}` : ""}`}
                      </strong>
                    </div>
                  )}
                  {execMode === "paper" && paperAccount && (
                    <div
                      className="trd-paper-summary-rows"
                      data-testid="trade-paper-summary"
                    >
                      <div className="trd-paper-summary-row">
                        <span>{t("Equity")}</span>
                        <strong className="mono">
                          {formatCurrencyUSD(paperAccount.equityUsd)}
                        </strong>
                      </div>
                      <div className="trd-paper-summary-row">
                        <span>{t("Free margin")}</span>
                        <strong className="mono">
                          {formatCurrencyUSD(paperAccount.freeMarginUsd)}
                        </strong>
                      </div>
                      <div className="trd-paper-summary-row">
                        <span>{t("uPnL")}</span>
                        <strong
                          className={`mono ${
                            paperAccount.unrealizedPnlUsd >= 0
                              ? "wt-pos"
                              : "wt-neg"
                          }`}
                        >
                          {`${paperAccount.unrealizedPnlUsd >= 0 ? "+" : "-"}$${Math.abs(paperAccount.unrealizedPnlUsd).toFixed(2)}`}
                        </strong>
                      </div>
                    </div>
                  )}
                  {isHlVenue &&
                    !isLighterVenue &&
                    execMode === "live" &&
                    trade?.fastLane?.enabled && (
                      <div>
                        <span>{t("Fast-Lane")}</span>
                        <strong
                          className={`mono ${trade.fastLane.lastTransport === "rest" ? "" : "wt-pos"}`}
                          data-testid="ticket-fast-lane"
                        >
                          {trade.fastLane.lastTransport === "ws" &&
                          (trade.fastLane.lastLatencyMs ?? 0) > 0
                            ? `WS · ${trade.fastLane.lastLatencyMs}ms`
                            : trade.fastLane.lastTransport === "rest"
                              ? `REST · ${trade.fastLane.lastLatencyMs ?? 0}ms`
                              : trade.fastLane.connected
                                ? "WS live"
                                : "WS ready"}
                        </strong>
                      </div>
                    )}
                </div>
              </>
            )}
          </>
        )}
      </div>

      {!isSolanaWallet && !(isRefOnly && !refExpanded) && (
        <div className="trd-composer-foot">
          {trade?.killSwitchActive ? (
            <button
              type="button"
              data-testid="trade-submit-btn"
              className="trd-submit-btn is-sell"
              disabled
            >
              <Shield size={15} aria-hidden="true" />
              <span>{t("Emergency stop")}</span>
            </button>
          ) : (
            <>
              {activeRouteHl && crossHlMatch && (
                <div
                  className="trd-hl-route-note mono subtle"
                  data-testid="trade-hl-route-pill"
                >
                  {`${crossHlMatch.symbol} (HL)`}
                </div>
              )}
              <div
                className="trd-split-submit"
                role="group"
                aria-label={t("Order side")}
                data-testid="trade-side-toggle"
                data-market-kind={marketKind}
              >
                <button
                  type="button"
                  data-testid="trade-submit-buy-btn"
                  className="trd-submit-btn is-buy"
                  disabled={
                    busy ||
                    submittingOrder ||
                    unavailable ||
                    Boolean(selectedVenueAccount?.policy.frozen)
                  }
                  onMouseEnter={() => setSide("buy")}
                  onFocus={() => setSide("buy")}
                  onClick={() => submitOrderForSide("buy")}
                >
                  <span>
                    {submittingOrder && side === "buy"
                      ? t("Submitting…")
                      : buyLabel}
                  </span>
                </button>
                <button
                  type="button"
                  data-testid="trade-submit-sell-btn"
                  className="trd-submit-btn is-sell"
                  disabled={
                    busy ||
                    submittingOrder ||
                    unavailable ||
                    Boolean(selectedVenueAccount?.policy.frozen)
                  }
                  onMouseEnter={() => setSide("sell")}
                  onFocus={() => setSide("sell")}
                  onClick={() => submitOrderForSide("sell")}
                >
                  <span>
                    {submittingOrder && side === "sell"
                      ? t("Submitting…")
                      : sellLabel}
                  </span>
                </button>
              </div>
            </>
          )}
        </div>
      )}
      <PositionSizerModal
        open={sizerOpen}
        symbol={effectiveSymbol}
        baseUnit={hlBaseUnit || effectiveSymbol}
        initialEquityUsd={sizerEquityUsd}
        initialSide={side}
        initialEntryPrice={refMarkPrice}
        initialStopLoss={Number(slPrice) || Number(stopPrice) || undefined}
        initialTakeProfit={Number(tpPrice) || Number(targetPrice) || undefined}
        leverage={clampedLev}
        marginMode={marginMode}
        szDecimals={szDecClamped}
        maxOrderUsd={
          selectedVenueAccount?.policy.maxOrderUsd ??
          trade?.policy.maxOrderNotionalUsd
        }
        isSpot={marketKind === "spot"}
        onClose={() => setSizerOpen(false)}
        onApply={(payload) => {
          setSide(payload.side);
          setUsdcDraft(null);
          userEditedQtyRef.current = true;
          setQty(String(payload.quantity));
          if (payload.entryPrice && strategy !== "market") {
            setEntryPrice(String(payload.entryPrice));
          }
          if (strategy === "bracket" || strategy === "oco") {
            setStopPrice(String(payload.stopLossPrice));
            if (payload.takeProfitPrice) {
              setTargetPrice(String(payload.takeProfitPrice));
            }
          } else {
            setShowTpSl(true);
            setSlPrice(String(payload.stopLossPrice));
            if (payload.takeProfitPrice) {
              setTpLegs([]);
              setTpPrice(String(payload.takeProfitPrice));
            }
          }
        }}
      />
      {limitsOpen && (
        <Dialog
          title={`${t("Limits")} · ${selectedVenueAccount?.name || matchedSolWallet?.name || t("Paper")}`}
          onClose={() => setLimitsOpen(false)}
          className="wt-modal-compact trd-limits-dialog"
        >
          <div
            className="trd-limits-content"
            data-testid="trade-limits-popover"
          >
            <div className="trd-limits-summary-card">
              <div className="wt-kv-rows">
                {isSolanaWallet && matchedSolWallet && (
                  <>
                    {solanaBalance && (
                      <div>
                        <span>{t("Balance")}</span>
                        <strong className="mono">
                          {`${Number(solanaBalance.sol || 0).toFixed(3)} SOL${typeof solanaBalance.totalUsd === "number" && solanaBalance.totalUsd > 0 ? ` · ${formatCurrencyUSD(solanaBalance.totalUsd)}` : ""}`}
                        </strong>
                      </div>
                    )}
                    {matchedSolWallet.policy?.solCap?.maxPerTxRaw && (
                      <div>
                        <span>{t("Max per tx")}</span>
                        <strong className="mono">
                          {`${(Number(matchedSolWallet.policy.solCap.maxPerTxRaw) / 1e9).toFixed(3).replace(/\.?0+$/, "")} SOL`}
                        </strong>
                      </div>
                    )}
                    {typeof matchedSolWallet.policy?.maxDailyUsd === "number" &&
                      matchedSolWallet.policy.maxDailyUsd > 0 && (
                        <div>
                          <span>{t("Daily cap")}</span>
                          <strong className="mono">
                            {formatCurrencyUSD(
                              matchedSolWallet.policy.maxDailyUsd,
                            )}
                          </strong>
                        </div>
                      )}
                    {typeof matchedSolWallet.policy?.maxSlippageBps ===
                      "number" &&
                      matchedSolWallet.policy.maxSlippageBps > 0 && (
                        <div>
                          <span>{t("Max slippage")}</span>
                          <strong className="mono">
                            {`${(matchedSolWallet.policy.maxSlippageBps / 100).toFixed(2)}%`}
                          </strong>
                        </div>
                      )}
                    {matchedSolWallet.policy?.minReserveLamports && (
                      <div>
                        <span>{t("Min SOL reserve")}</span>
                        <strong className="mono">
                          {`${(Number(matchedSolWallet.policy.minReserveLamports) / 1e9).toFixed(4).replace(/\.?0+$/, "")} SOL`}
                        </strong>
                      </div>
                    )}
                  </>
                )}
                {selectedVenueAccount && (
                  <>
                    <div>
                      <span>{t("Equity")}</span>
                      <strong className="mono">
                        {formatCurrencyUSD(
                          selectedVenueAccount.accountValueUsd || 0,
                        )}
                      </strong>
                    </div>
                    <div>
                      <span>{t("Max lev")}</span>
                      <strong className="mono">
                        {`${selectedVenueAccount.policy.maxLeverage || effectiveMaxLeverage}x · ${t("Trade only")}`}
                      </strong>
                    </div>
                  </>
                )}
                <div>
                  <span>{t("Max order")}</span>
                  <strong className="mono">
                    {isHlVenue
                      ? `${(selectedVenueAccount?.policy.maxOrderUsd ?? trade?.policy.maxOrderNotionalUsd ?? 25000).toLocaleString("en-US", { maximumFractionDigits: 0 })} USDC`
                      : formatCurrencyUSD(
                          selectedVenueAccount?.policy.maxOrderUsd ??
                            trade?.policy.maxOrderNotionalUsd ??
                            25000,
                        )}
                  </strong>
                </div>
                <div>
                  <span>{t("Daily loss")}</span>
                  <strong className="mono">
                    {`${dailyLoss === undefined ? "—" : formatCurrencyUSD(dailyLoss)} / ${formatCurrencyUSD(trade?.policy.maxDailyLossUsd ?? 2000)}`}
                  </strong>
                </div>
                {isHlPerpTicket && (
                  <div>
                    <span>{t("Next Funding")}</span>
                    <strong className="mono">
                      {`${fundingCountdown} · ${formatHyperliquidFunding8h(effectiveInstrument)}`}
                    </strong>
                  </div>
                )}
                {isHlVenue &&
                  !isLighterVenue &&
                  execMode === "live" &&
                  trade?.fastLane?.enabled && (
                    <div>
                      <span>{t("Fast-Lane")}</span>
                      <strong
                        className={`mono ${trade.fastLane.lastTransport === "rest" ? "" : "wt-pos"}`}
                      >
                        {trade.fastLane.lastTransport === "ws" &&
                        (trade.fastLane.lastLatencyMs ?? 0) > 0
                          ? `WS · ${trade.fastLane.lastLatencyMs}ms`
                          : trade.fastLane.lastTransport === "rest"
                            ? `REST · ${trade.fastLane.lastLatencyMs ?? 0}ms`
                            : trade.fastLane.connected
                              ? "WS live"
                              : "WS ready"}
                      </strong>
                    </div>
                  )}
                {isHlVenue &&
                  execMode === "live" &&
                  selectedVenueAccount?.network === "mainnet" &&
                  selectedVenueAccount.builderAddress && (
                    <div>
                      <span
                        title={t(
                          "Covers native Perps, Spot & all HIP-3 (xyz) markets",
                        )}
                      >
                        {t("Builder fee")}
                      </span>
                      {selectedVenueAccount.builderFeeApproved ? (
                        <strong className="mono wt-pos">
                          {`${selectedVenueAccount.builderFeeRatePct || "0.03%"} ✓`}
                        </strong>
                      ) : (
                        <button
                          type="button"
                          className="trade-mini-btn"
                          disabled={busy}
                          onClick={() =>
                            void onApproveBuilderFee?.(selectedVenueAccount)
                          }
                        >
                          {t("Approve")}
                        </button>
                      )}
                    </div>
                  )}
                {isLighterVenue &&
                  execMode === "live" &&
                  selectedVenueAccount?.accountType === "lighter_api" &&
                  selectedVenueAccount.network === "mainnet" &&
                  (selectedVenueAccount.integratorAccountIndex ?? 0) > 0 && (
                    <>
                      <div>
                        <span>{t("Account tier")}</span>
                        {isLighterIntegratorTierEligible(
                          selectedVenueAccount.lighterUserTier,
                        ) ? (
                          <strong className="mono wt-pos">
                            {`${normalizeLighterUserTier(selectedVenueAccount.lighterUserTier) === "advanced" ? "Advanced" : "Plus"} ✓`}
                          </strong>
                        ) : (
                          <button
                            type="button"
                            className="trade-mini-btn"
                            disabled={busy || !onChangeLighterTier}
                            onClick={() =>
                              void onChangeLighterTier?.(
                                selectedVenueAccount,
                                "plus",
                              )
                            }
                          >
                            {t("Switch to Plus")}
                          </button>
                        )}
                      </div>
                      <div>
                        <span>{t("Integrator fee")}</span>
                        {selectedVenueAccount.integratorFeeApproved ? (
                          <strong className="mono wt-pos">
                            {`${selectedVenueAccount.integratorFeeRatePct || "0.03%"} / ${selectedVenueAccount.integratorMakerFeeRatePct || "0.01%"} ✓`}
                          </strong>
                        ) : (
                          <button
                            type="button"
                            className="trade-mini-btn"
                            disabled={busy || !onApproveLighterIntegrator}
                            onClick={() =>
                              void onApproveLighterIntegrator?.(
                                selectedVenueAccount,
                              )
                            }
                          >
                            {t("Approve")}
                          </button>
                        )}
                      </div>
                    </>
                  )}
              </div>
            </div>

            <div
              className="trd-dd-breaker-box"
              data-testid="trade-drawdown-breaker"
            >
              <div className="trd-dd-breaker-head">
                <strong>{t("Live drawdown circuit breaker")}</strong>
                <span
                  className={`mono ${drawdownStatus?.tripped ? "wt-neg" : drawdownStatus?.enabled ? "wt-pos" : "subtle"}`}
                >
                  {!drawdownStatus
                    ? t("Unavailable")
                    : drawdownStatus.tripped
                      ? t("Tripped")
                      : drawdownStatus?.enabled
                        ? `-${drawdownStatus.drawdownPct.toFixed(2)}%`
                        : t("Off")}
                </span>
              </div>
              {drawdownStatus && (
                <div className="trd-dd-meter-meta mono subtle">
                  <span>
                    {`${t("Eq")} ${formatCurrencyUSD(drawdownStatus.totalEquityUsd)} · ${t("Peak")} ${formatCurrencyUSD(drawdownStatus.dailyPeakEquityUsd)}`}
                  </span>
                  <span>{`-${formatCurrencyUSD(drawdownStatus.drawdownUsd)}`}</span>
                </div>
              )}
              {drawdownStatus?.tripped ||
              (!drawdownStatus && trade?.policy.dailyPeakEquityUsd) ? (
                <div className="trd-dd-tripped-bar">
                  <span className="wt-neg">
                    {drawdownStatus?.trippedReason ||
                      (drawdownStatus
                        ? t("Drawdown breaker tripped")
                        : t(
                            "Review connected accounts before resetting the live peak.",
                          ))}
                  </span>
                  <button
                    type="button"
                    className="trade-mini-btn"
                    data-testid="trade-drawdown-reset-btn"
                    disabled={ddBusy}
                    onClick={() => void handleResetDrawdownBreaker()}
                  >
                    {t("Reset")}
                  </button>
                </div>
              ) : null}
              <label className="trd-dd-breaker-toggle">
                <input
                  type="checkbox"
                  data-testid="trade-drawdown-enable-toggle"
                  checked={ddEnabledDraft}
                  onChange={(e) => setDdEnabledDraft(e.target.checked)}
                />
                <span>{t("Enable daily drawdown breaker")}</span>
              </label>
              <div className="trd-dd-breaker-grid">
                <label>
                  <span className="subtle">{t("Max DD %")}</span>
                  <input
                    type="number"
                    min={0}
                    max={95}
                    step={0.5}
                    data-testid="trade-drawdown-pct-input"
                    value={ddMaxPctDraft}
                    onChange={(e) => setDdMaxPctDraft(e.target.value)}
                  />
                </label>
                <label>
                  <span className="subtle">{t("Max DD $")}</span>
                  <input
                    type="number"
                    min={0}
                    step={50}
                    data-testid="trade-drawdown-usd-input"
                    value={ddMaxUsdDraft}
                    onChange={(e) => setDdMaxUsdDraft(e.target.value)}
                  />
                </label>
                <label>
                  <span className="subtle">{t("Daily loss $")}</span>
                  <input
                    type="number"
                    min={10}
                    step={50}
                    value={ddMaxLossDraft}
                    onChange={(e) => setDdMaxLossDraft(e.target.value)}
                  />
                </label>
              </div>
              <label className="trd-dd-breaker-select">
                <span className="subtle">{t("On breach")}</span>
                <select
                  data-testid="trade-drawdown-action-select"
                  value={ddActionDraft}
                  onChange={(e) =>
                    setDdActionDraft(e.target.value as DrawdownAction)
                  }
                >
                  <option value="pause_all">{t("Pause all tasks")}</option>
                  <option value="halve_sizing">
                    {t("Halve sizing (0.5x)")}
                  </option>
                  <option value="flatten_paper_and_pause">
                    {t("Flatten paper & pause")}
                  </option>
                  <option value="flatten_all_reduce_only">
                    {t("Flatten all (reduce-only)")}
                  </option>
                </select>
              </label>
              <label className="trd-dd-breaker-toggle">
                <input
                  type="checkbox"
                  checked={ddIncUnrealizedDraft}
                  onChange={(e) => setDdIncUnrealizedDraft(e.target.checked)}
                />
                <span>{t("Include unrealized PnL")}</span>
              </label>
            </div>

            <div className="trd-limits-footer">
              <span className="subtle">{ddNotice}</span>
              <div className="trd-limits-footer-actions">
                <button
                  type="button"
                  className="btn-secondary"
                  onClick={() => setLimitsOpen(false)}
                >
                  {t("Close")}
                </button>
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  data-testid="trade-drawdown-save-btn"
                  disabled={ddBusy || core.mode !== "ready"}
                  onClick={() => void handleSaveDrawdownPolicy()}
                >
                  {t("Save")}
                </button>
              </div>
            </div>
          </div>
        </Dialog>
      )}
    </form>
  );
});
