import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { ExternalLink } from "../../icons";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import { buildAllMidsTopic } from "../../stream-store";
import {
  fetchAllMids,
  fetchCandles,
  fetchInstruments,
  formatMarketPrice,
  matchInstrumentSymbol,
  type Candle,
  type Instrument,
  type Interval,
} from "../../market-data";
import {
  cancelTradeOrder,
  closePaperPosition,
  evaluateTradeOrders,
  getTradeAccounts,
  getTradeState,
  resetPaperAccount,
  reversePaperPosition,
  submitTradeOrder,
  updatePaperAccount,
  type TradeAccountOption,
  type TradeOrderRequest,
  type TradePaperAccountUpdate,
  type TradeSide,
  type TradeSnapshot,
} from "../../trade-engine";
import {
  cancelVenueAccountOrder,
  fetchVenueAccountFills,
  fetchVenueAccountFunding,
  fetchVenueAccountOpenOrders,
  fetchVenueAccountOrderHistory,
  fetchVenueAccountPositions,
  fetchVenueAccountSpotBalances,
  listVenueAccounts,
  type HyperliquidSpotBalance,
  type VenueAccountPublic,
  type VenueHistoricalOrder,
  type VenueOpenOrder,
  type VenuePosition,
  type VenueUserFill,
  type VenueUserFunding,
} from "../../wallets";
import { listUniversalTasks, type UniversalTask } from "../../tasks";
import { StepUpModal } from "../wallets/StepUpModal";
import { useWalletStepUp } from "../wallets/useWalletStepUp";
import { FasedChartAdapter } from "../trade/FasedChartAdapter";
import { OrderExecutionWidget } from "../trade/OrderExecutionWidget";
import { PositionsWidget } from "../trade/PositionsWidget";
import { OrderflowPane } from "../trade/OrderflowPane";
import { RightDockAlertsPanel } from "../trade/TradeRightDockPanels";
import { ChartCopilotPanel } from "../trade/ChartCopilotPanel";
import { WatchlistPanel } from "../trade/WatchlistPanel";
import "../../pages/TradeWorkspace.css";
import "./NewsTradeBridgePane.css";

export type NewsTradeBridgeKind =
  | "trade_chart"
  | "trade_ticket"
  | "trade_positions"
  | "trade_watchlist"
  | "trade_orderbook"
  | "trade_tape"
  | "trade_alerts"
  | "trade_copilot";

const BRIDGE_INTERVALS: readonly Interval[] = ["5m", "15m", "1h", "4h", "1d"];
const QUICK_SYMBOLS = [
  "BTC",
  "ETH",
  "SOL",
  "HYPE",
  "XRP",
  "DOGE",
  "NVDA",
  "TSLA",
  "XAU",
  "SP500",
] as const;

interface NewsTradeBridgeContextValue {
  venue: string;
  symbol: string;
  interval: Interval;
  instruments: Instrument[];
  activeInstrument: Instrument | null;
  candles: Candle[];
  tradeSnap: TradeSnapshot | null;
  accounts: TradeAccountOption[];
  venueAccounts: VenueAccountPublic[];
  selectedAccountId: string;
  selectedVenueAccount: VenueAccountPublic | null;
  hlNetwork: "mainnet" | "testnet";
  venuePositions: VenuePosition[];
  venueOrders: VenueOpenOrder[];
  venueOrderHistory: VenueHistoricalOrder[];
  venueFills: VenueUserFill[];
  venueFunding: VenueUserFunding[];
  spotBalances: HyperliquidSpotBalance[];
  tradingTasks: UniversalTask[];
  prefillPrice: { price: number; side?: TradeSide; nonce: number } | null;
  prefillBracket: {
    side: TradeSide;
    entry: number;
    stop: number;
    target: number;
    quantity: number;
    nonce: number;
  } | null;
  tradeBusy: boolean;
  submitting: boolean;
  notice: string;
  error: string;
  setSymbol: (sym: string, venueHint?: string) => void;
  setInterval: (tf: Interval) => void;
  setSelectedAccountId: (id: string) => void;
  pickPrice: (price: number, side?: TradeSide) => void;
  prefillBracketOrder: (req: {
    side: TradeSide;
    entry: number;
    stop: number;
    target: number;
    quantity: number;
  }) => void;
  submitTrade: (req: TradeOrderRequest) => void;
  cancelTrade: (id: string) => void;
  evaluateTrades: () => void;
  closePaper: (id: string, qty?: number) => void;
  reversePaper: (id: string) => void;
  cancelVenueOrder: (acctId: string, orderId: string, sym: string) => void;
  updatePaper: (patch: TradePaperAccountUpdate) => Promise<void>;
  resetPaper: (initialCapitalUsd?: number) => Promise<void>;
  refreshTasks: () => void;
  openInTrade: (sym?: string, venueHint?: string) => void;
}

const NewsTradeBridgeContext =
  createContext<NewsTradeBridgeContextValue | null>(null);

export interface NewsTradeBridgeProviderProps {
  initialVenue?: string;
  initialSymbol?: string;
  externalSymbolRequest?: {
    venue?: string;
    symbol: string;
    nonce: number;
  } | null;
  instruments?: Instrument[];
  onOpenTickerChart?: (
    symbol: string,
    sentiment?: string,
    venue?: string,
  ) => void;
  children: ReactNode;
}

export function NewsTradeBridgeProvider({
  initialVenue = "hyperliquid",
  initialSymbol = "BTC",
  externalSymbolRequest = null,
  instruments: propInstruments = [],
  onOpenTickerChart,
  children,
}: NewsTradeBridgeProviderProps) {
  const core = useCore();
  const { t } = useUI();
  const { navigate, streamClient } = useWorkspace();

  const [venue, setVenue] = useState(initialVenue);
  const [symbol, setSymbolState] = useState(initialSymbol);
  const [interval, setIntervalState] = useState<Interval>("1h");
  const [fetchedInstruments, setFetchedInstruments] = useState<Instrument[]>(
    [],
  );
  const [candles, setCandles] = useState<Candle[]>([]);
  const [tradeSnap, setTradeSnap] = useState<TradeSnapshot | null>(null);
  const [accounts, setAccounts] = useState<TradeAccountOption[]>([]);
  const [venueAccounts, setVenueAccounts] = useState<VenueAccountPublic[]>([]);
  const [selectedAccountId, setSelectedAccountId] = useState("paper");
  const [venuePositions, setVenuePositions] = useState<VenuePosition[]>([]);
  const [venueOrders, setVenueOrders] = useState<VenueOpenOrder[]>([]);
  const [venueOrderHistory, setVenueOrderHistory] = useState<
    VenueHistoricalOrder[]
  >([]);
  const [venueFills, setVenueFills] = useState<VenueUserFill[]>([]);
  const [venueFunding, setVenueFunding] = useState<VenueUserFunding[]>([]);
  const [spotBalances, setSpotBalances] = useState<HyperliquidSpotBalance[]>(
    [],
  );
  const [tradingTasks, setTradingTasks] = useState<UniversalTask[]>([]);
  const [prefillPrice, setPrefillPrice] = useState<{
    price: number;
    side?: TradeSide;
    nonce: number;
  } | null>(null);
  const [prefillBracket, setPrefillBracket] = useState<{
    side: TradeSide;
    entry: number;
    stop: number;
    target: number;
    quantity: number;
    nonce: number;
  } | null>(null);
  const [tradeBusy, setTradeBusy] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  const lastExtNonceRef = useRef(0);
  useEffect(() => {
    if (
      externalSymbolRequest &&
      externalSymbolRequest.nonce !== lastExtNonceRef.current &&
      externalSymbolRequest.symbol.trim()
    ) {
      lastExtNonceRef.current = externalSymbolRequest.nonce;
      setSymbolState(externalSymbolRequest.symbol.trim());
      if (externalSymbolRequest.venue) {
        setVenue(externalSymbolRequest.venue);
      }
    }
  }, [externalSymbolRequest]);

  const instruments =
    propInstruments.length > 0 ? propInstruments : fetchedInstruments;

  const selectedVenueAccount = useMemo(
    () => venueAccounts.find((a) => a.id === selectedAccountId) ?? null,
    [venueAccounts, selectedAccountId],
  );

  const hlNetwork: "mainnet" | "testnet" =
    selectedVenueAccount?.venue === "hyperliquid" &&
    selectedVenueAccount.network === "testnet"
      ? "testnet"
      : "mainnet";

  const activeInstrument = useMemo(() => {
    if (instruments.length === 0) return null;
    return (
      instruments.find(
        (ins) =>
          ins.venue.toLowerCase() === venue.toLowerCase() &&
          matchInstrumentSymbol(ins.symbol, ins.base, symbol, ins.coinId),
      ) ??
      instruments.find((ins) =>
        matchInstrumentSymbol(ins.symbol, ins.base, symbol, ins.coinId),
      ) ??
      null
    );
  }, [instruments, venue, symbol]);

  const loadTradeBase = useCallback(async () => {
    if (core.mode !== "ready") return;
    try {
      const [snap, accts, venues, tasks] = await Promise.all([
        getTradeState(core).catch(() => null),
        getTradeAccounts(core).catch(() => []),
        listVenueAccounts(core).catch(() => []),
        listUniversalTasks(core, { goal: "trading", limit: 30 }).catch(
          () => [],
        ),
      ]);
      if (snap) setTradeSnap(snap);
      if (Array.isArray(accts)) setAccounts(accts);
      if (Array.isArray(venues)) setVenueAccounts(venues);
      if (Array.isArray(tasks)) setTradingTasks(tasks);
      if (propInstruments.length === 0) {
        const list = await fetchInstruments(core, venue).catch(() => []);
        if (list.length > 0) setFetchedInstruments(list);
      }
    } catch {
      /* keep bridge silent on transient errors */
    }
  }, [core, propInstruments.length, venue]);

  const loadVenueState = useCallback(async () => {
    if (core.mode !== "ready" || !selectedVenueAccount) {
      setVenuePositions([]);
      setVenueOrders([]);
      setVenueOrderHistory([]);
      setVenueFills([]);
      setVenueFunding([]);
      setSpotBalances([]);
      return;
    }
    const id = selectedVenueAccount.id;
    try {
      const [pos, ord, hist, fills, fund, spot] = await Promise.all([
        fetchVenueAccountPositions(core, id).catch(() => null),
        fetchVenueAccountOpenOrders(core, id).catch(() => null),
        fetchVenueAccountOrderHistory(core, id).catch(() => null),
        fetchVenueAccountFills(core, id).catch(() => null),
        fetchVenueAccountFunding(core, id).catch(() => null),
        fetchVenueAccountSpotBalances(core, id).catch(() => null),
      ]);
      setVenuePositions(pos?.positions ?? []);
      setVenueOrders(ord?.orders ?? []);
      setVenueOrderHistory(hist?.orders ?? []);
      setVenueFills(fills?.fills ?? []);
      setVenueFunding(fund?.funding ?? []);
      setSpotBalances(spot?.balances ?? []);
    } catch {
      /* ignore transient venue errors */
    }
  }, [core, selectedVenueAccount]);

  useEffect(() => {
    void loadTradeBase();
  }, [loadTradeBase]);

  useEffect(() => {
    void loadVenueState();
  }, [loadVenueState]);

  // Keep live prices synced across bridged Chart, Ticket, Positions, Watchlist & Orderflow.
  useEffect(() => {
    if (core.mode !== "ready") return;
    let alive = true;
    const ctrl = new AbortController();
    const targets: ReadonlyArray<{
      venue: "hyperliquid" | "lighter" | "binance";
      network: "mainnet" | "testnet";
    }> = [
      { venue: "hyperliquid", network: hlNetwork },
      { venue: "lighter", network: "mainnet" },
      { venue: "binance", network: "mainnet" },
    ];
    for (const item of targets) {
      void fetchAllMids(
        core,
        { venue: item.venue, network: item.network },
        ctrl.signal,
      )
        .then((res) => {
          if (!alive || !res?.mids) return;
          livePriceStore.applyAllMids(
            item.venue,
            res.mids,
            res.timestamp,
            item.network,
          );
        })
        .catch(() => {});
    }
    if (!streamClient) {
      return () => {
        alive = false;
        ctrl.abort();
      };
    }
    const unsubs = targets.map((item) =>
      streamClient.subscribe(
        buildAllMidsTopic(item.network, item.venue),
        (frame) => {
          const payload = frame.payload as
            { mids?: Record<string, number>; timestamp?: number } | undefined;
          if (payload?.mids) {
            livePriceStore.applyAllMids(
              item.venue,
              payload.mids,
              payload.timestamp,
              item.network,
            );
          }
        },
      ),
    );
    return () => {
      alive = false;
      ctrl.abort();
      for (const unsub of unsubs) unsub();
    };
  }, [core, streamClient, hlNetwork]);

  useEffect(() => {
    if (core.mode !== "ready" || !symbol) return;
    const ac = new AbortController();
    void fetchCandles(
      core,
      venue,
      symbol,
      interval,
      "standard",
      240,
      ac.signal,
      {
        network: venue === "hyperliquid" ? hlNetwork : undefined,
      },
    )
      .then((res) => {
        if (!ac.signal.aborted && Array.isArray(res.candles)) {
          setCandles(res.candles);
        }
      })
      .catch(() => {});
    return () => ac.abort();
  }, [core, venue, symbol, interval, hlNetwork]);

  // Subscribe to live candle updates when streamClient is active.
  useEffect(() => {
    if (!streamClient || core.mode !== "ready" || !symbol) return;
    const topicVenue =
      venue === "hyperliquid" && hlNetwork === "testnet"
        ? "hyperliquid_testnet"
        : venue;
    const topic = `candles:${topicVenue}:${symbol}:${interval}`;
    return streamClient.subscribe(topic, (msg) => {
      const p = msg.payload as { candle?: Candle } | Candle | undefined;
      const raw =
        p && "candle" in p && p.candle ? p.candle : (p as Candle | undefined);
      if (!raw || typeof raw.time !== "number") return;
      setCandles((prev) => {
        if (prev.length === 0) return [raw];
        const last = prev[prev.length - 1];
        if (last.time === raw.time) {
          const next = prev.slice();
          next[next.length - 1] = raw;
          return next;
        }
        if (raw.time > last.time) {
          return [...prev.slice(-299), raw];
        }
        return prev;
      });
    });
  }, [streamClient, core.mode, venue, hlNetwork, symbol, interval]);

  const stepUp = useWalletStepUp({
    core,
    setBusy: setTradeBusy,
    setError,
    setNotice,
    t,
  });

  const handleSubmitTrade = useCallback(
    (req: TradeOrderRequest) => {
      if (core.mode !== "ready" || submitting) return;
      setSubmitting(true);
      setError("");
      setNotice("");
      const payload: TradeOrderRequest = {
        ...req,
        accountId: selectedAccountId || "paper",
      };
      void stepUp
        .runWithStepUp(
          selectedVenueAccount?.venue === "lighter"
            ? "lighter-sign"
            : "hyperliquid-sign",
          selectedAccountId || "paper",
          async (token) => {
            await submitTradeOrder(core, payload, token);
            setNotice(t("Order submitted"));
            await Promise.all([loadTradeBase(), loadVenueState()]);
          },
          undefined,
          undefined,
          [
            {
              label: t("Order"),
              value: `${payload.side.toUpperCase()} ${payload.symbol}`,
            },
          ],
        )
        .catch((err) => {
          setError(err instanceof Error ? err.message : t("Order failed"));
        })
        .finally(() => setSubmitting(false));
    },
    [
      core,
      submitting,
      selectedAccountId,
      selectedVenueAccount?.venue,
      stepUp,
      t,
      loadTradeBase,
      loadVenueState,
    ],
  );

  const handleCancelTrade = useCallback(
    (id: string) => {
      if (core.mode !== "ready") return;
      setTradeBusy(true);
      void cancelTradeOrder(core, id)
        .then(() => loadTradeBase())
        .catch((err) =>
          setError(err instanceof Error ? err.message : t("Cancel failed")),
        )
        .finally(() => setTradeBusy(false));
    },
    [core, loadTradeBase, t],
  );

  const handleEvaluateTrades = useCallback(() => {
    if (core.mode !== "ready") return;
    setTradeBusy(true);
    void evaluateTradeOrders(core)
      .then(() => Promise.all([loadTradeBase(), loadVenueState()]))
      .finally(() => setTradeBusy(false));
  }, [core, loadTradeBase, loadVenueState]);

  const handleClosePaper = useCallback(
    (id: string, qty?: number) => {
      if (core.mode !== "ready") return;
      setTradeBusy(true);
      void closePaperPosition(core, id, qty)
        .then(() => loadTradeBase())
        .catch((err) =>
          setError(err instanceof Error ? err.message : t("Close failed")),
        )
        .finally(() => setTradeBusy(false));
    },
    [core, loadTradeBase, t],
  );

  const handleReversePaper = useCallback(
    (id: string) => {
      if (core.mode !== "ready") return;
      setTradeBusy(true);
      void reversePaperPosition(core, id)
        .then(() => loadTradeBase())
        .catch((err) =>
          setError(err instanceof Error ? err.message : t("Reverse failed")),
        )
        .finally(() => setTradeBusy(false));
    },
    [core, loadTradeBase, t],
  );

  const handleCancelVenueOrder = useCallback(
    (acctId: string, orderId: string, sym: string) => {
      if (core.mode !== "ready") return;
      setTradeBusy(true);
      void cancelVenueAccountOrder(core, acctId, orderId, sym)
        .then(() => loadVenueState())
        .catch((err) =>
          setError(err instanceof Error ? err.message : t("Cancel failed")),
        )
        .finally(() => setTradeBusy(false));
    },
    [core, loadVenueState, t],
  );

  const handleUpdatePaper = useCallback(
    async (patch: TradePaperAccountUpdate) => {
      if (core.mode !== "ready") return;
      await updatePaperAccount(core, patch);
      await loadTradeBase();
    },
    [core, loadTradeBase],
  );

  const handleResetPaper = useCallback(
    async (initialCapitalUsd?: number) => {
      if (core.mode !== "ready") return;
      await resetPaperAccount(core, initialCapitalUsd);
      await loadTradeBase();
    },
    [core, loadTradeBase],
  );

  const refreshTasks = useCallback(() => {
    if (core.mode !== "ready") return;
    void listUniversalTasks(core, { goal: "trading", limit: 30 })
      .then((res) => {
        if (Array.isArray(res)) setTradingTasks(res);
      })
      .catch(() => {});
  }, [core]);

  const setSymbol = useCallback((nextSym: string, venueHint?: string) => {
    const clean = nextSym.trim();
    if (!clean) return;
    setSymbolState(clean);
    if (venueHint) setVenue(venueHint);
  }, []);

  const openInTrade = useCallback(
    (sym?: string, venueHint?: string) => {
      const targetSym = sym || symbol;
      const targetVenue = venueHint || venue;
      if (onOpenTickerChart) {
        onOpenTickerChart(targetSym, undefined, targetVenue);
      } else {
        navigate("trade");
      }
    },
    [navigate, onOpenTickerChart, symbol, venue],
  );

  const value = useMemo<NewsTradeBridgeContextValue>(
    () => ({
      venue,
      symbol,
      interval,
      instruments,
      activeInstrument,
      candles,
      tradeSnap,
      accounts,
      venueAccounts,
      selectedAccountId,
      selectedVenueAccount,
      hlNetwork,
      venuePositions,
      venueOrders,
      venueOrderHistory,
      venueFills,
      venueFunding,
      spotBalances,
      tradingTasks,
      prefillPrice,
      prefillBracket,
      tradeBusy,
      submitting,
      notice,
      error,
      setSymbol,
      setInterval: setIntervalState,
      setSelectedAccountId,
      pickPrice: (price, side) =>
        setPrefillPrice({ price, side, nonce: Date.now() }),
      prefillBracketOrder: (req) =>
        setPrefillBracket({ ...req, nonce: Date.now() }),
      submitTrade: handleSubmitTrade,
      cancelTrade: handleCancelTrade,
      evaluateTrades: handleEvaluateTrades,
      closePaper: handleClosePaper,
      reversePaper: handleReversePaper,
      cancelVenueOrder: handleCancelVenueOrder,
      updatePaper: handleUpdatePaper,
      resetPaper: handleResetPaper,
      refreshTasks,
      openInTrade,
    }),
    [
      venue,
      symbol,
      interval,
      instruments,
      activeInstrument,
      candles,
      tradeSnap,
      accounts,
      venueAccounts,
      selectedAccountId,
      selectedVenueAccount,
      hlNetwork,
      venuePositions,
      venueOrders,
      venueOrderHistory,
      venueFills,
      venueFunding,
      spotBalances,
      tradingTasks,
      prefillPrice,
      prefillBracket,
      tradeBusy,
      submitting,
      notice,
      error,
      setSymbol,
      handleSubmitTrade,
      handleCancelTrade,
      handleEvaluateTrades,
      handleClosePaper,
      handleReversePaper,
      handleCancelVenueOrder,
      handleUpdatePaper,
      handleResetPaper,
      refreshTasks,
      openInTrade,
    ],
  );

  return (
    <NewsTradeBridgeContext.Provider value={value}>
      {children}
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
        passkeyEnabled={false}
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
    </NewsTradeBridgeContext.Provider>
  );
}

export function NewsTradeBridgePane({
  kind,
  instanceId,
}: {
  kind: NewsTradeBridgeKind;
  instanceId: string;
}) {
  const ctx = useContext(NewsTradeBridgeContext);
  const { t } = useUI();
  const { navigate, streamClient, launchChatPrompt } = useWorkspace();
  const liveQuote = useLivePrice(
    ctx?.venue ?? "hyperliquid",
    ctx?.symbol ?? "BTC",
    {
      coinId: ctx?.activeInstrument?.coinId,
      network: ctx?.venue === "hyperliquid" ? ctx.hlNetwork : undefined,
    },
  );

  const ctxSymbol = ctx?.symbol ?? "BTC";
  const ctxInstruments = ctx?.instruments;
  const symbolChoices = useMemo(() => {
    const out = new Set<string>(QUICK_SYMBOLS);
    if (ctxSymbol) out.add(ctxSymbol);
    for (const ins of (ctxInstruments ?? []).slice(0, 30)) {
      if (ins.symbol) out.add(ins.symbol);
    }
    return Array.from(out);
  }, [ctxInstruments, ctxSymbol]);

  if (!ctx) return null;

  const markPx =
    liveQuote && liveQuote.price > 0
      ? liveQuote.price
      : (ctx.activeInstrument?.markPrice ??
        ctx.candles[ctx.candles.length - 1]?.close ??
        0);

  if (kind === "trade_chart") {
    return (
      <div
        className="nws-trade-bridge-pane"
        data-testid="news-trade-bridge-chart"
      >
        <div className="nws-trade-bridge-bar">
          <div className="nws-trade-bridge-bar-left">
            <select
              className="nws-trade-bridge-sym-select f-mono"
              aria-label={t("Symbol")}
              value={ctx.symbol}
              onChange={(e) => ctx.setSymbol(e.target.value, "hyperliquid")}
            >
              {symbolChoices.map((sym) => (
                <option key={sym} value={sym}>
                  {sym}
                </option>
              ))}
            </select>
            <span className="nws-trade-bridge-px f-mono">
              {markPx > 0 ? formatMarketPrice(markPx) : "—"}
            </span>
          </div>
          <div className="nws-trade-bridge-bar-right">
            <div className="nws-trade-bridge-tf" role="group">
              {BRIDGE_INTERVALS.map((tf) => (
                <button
                  key={tf}
                  type="button"
                  className={`nws-trade-bridge-tf-btn f-mono ${ctx.interval === tf ? "is-active" : ""}`}
                  onClick={() => ctx.setInterval(tf)}
                >
                  {tf}
                </button>
              ))}
            </div>
            <button
              type="button"
              className="fased-tg-ico-btn"
              title={t("Trade")}
              aria-label={t("Trade")}
              onClick={() => ctx.openInTrade()}
            >
              <ExternalLink size={11} aria-hidden="true" />
            </button>
          </div>
        </div>
        <div className="nws-trade-bridge-chart-stage">
          <FasedChartAdapter
            tileId={`news-bridge-${instanceId}`}
            seriesKey={`news-bridge:${ctx.venue}:${ctx.symbol}:${ctx.interval}`}
            venue={ctx.venue}
            symbol={ctx.symbol}
            coinId={ctx.activeInstrument?.coinId}
            candles={ctx.candles}
            tool="none"
            drawings={[]}
            paperOrders={[]}
            paperPositions={ctx.tradeSnap?.paperPositions ?? []}
            tradePlans={ctx.tradeSnap?.plans ?? []}
            venuePositions={ctx.venuePositions}
            venueOrders={ctx.venueOrders}
            onClickPrice={(px) => ctx.pickPrice(px)}
            onAddDrawing={() => {}}
            onAddPaperOrder={() => {}}
          />
        </div>
      </div>
    );
  }

  if (kind === "trade_ticket") {
    return (
      <div
        className="nws-trade-bridge-pane"
        data-testid="news-trade-bridge-ticket"
      >
        {(ctx.error || ctx.notice) && (
          <div
            className={`nws-trade-bridge-notice ${ctx.error ? "is-err" : ""}`}
          >
            {ctx.error || ctx.notice}
          </div>
        )}
        <div className="nws-trade-bridge-body">
          <div className="trd-composer-shell">
            <OrderExecutionWidget
              venue={ctx.venue}
              symbol={ctx.symbol}
              interval={ctx.interval}
              activeInstrument={ctx.activeInstrument}
              hlNetwork={ctx.hlNetwork}
              hlInstruments={ctx.instruments}
              trade={ctx.tradeSnap}
              paperAccount={ctx.tradeSnap?.paperAccount ?? null}
              accounts={ctx.accounts}
              busy={ctx.tradeBusy}
              submittingOrder={ctx.submitting}
              selectedAccountId={ctx.selectedAccountId}
              selectedVenueAccount={ctx.selectedVenueAccount}
              venueAccounts={ctx.venueAccounts}
              spotBalances={ctx.spotBalances}
              prefillPrice={ctx.prefillPrice}
              prefillBracket={ctx.prefillBracket}
              onAccountChange={ctx.setSelectedAccountId}
              onManageWallets={() => navigate("wallets/api")}
              onOpenTasks={() => navigate("tasks")}
              onSubmitTrade={ctx.submitTrade}
              onUpdatePaperAccount={ctx.updatePaper}
              onResetPaperAccount={ctx.resetPaper}
            />
          </div>
        </div>
      </div>
    );
  }

  if (kind === "trade_positions") {
    return (
      <div
        className="nws-trade-bridge-pane"
        data-testid="news-trade-bridge-positions"
      >
        <div className="nws-trade-bridge-body">
          <div className="trd-dock-card">
            <PositionsWidget
              trade={ctx.tradeSnap}
              paperAccount={ctx.tradeSnap?.paperAccount ?? null}
              paperPositions={ctx.tradeSnap?.paperPositions ?? []}
              paperFills={ctx.tradeSnap?.paperFills ?? []}
              paperSpotBalances={ctx.tradeSnap?.paperSpotBalances ?? []}
              paperFunding={ctx.tradeSnap?.paperFunding ?? []}
              selectedVenueAccount={ctx.selectedVenueAccount}
              hlNetwork={ctx.hlNetwork}
              hlInstruments={ctx.instruments}
              venuePositions={ctx.venuePositions}
              venueOrders={ctx.venueOrders}
              venueOrderHistory={ctx.venueOrderHistory}
              spotBalances={ctx.spotBalances}
              activeMarkPrice={markPx}
              activeVenue={ctx.venue}
              activeSymbol={ctx.symbol}
              venueFills={ctx.venueFills}
              venueFunding={ctx.venueFunding}
              tradeBusy={ctx.tradeBusy}
              onEvaluateTrades={ctx.evaluateTrades}
              onCancelTrade={ctx.cancelTrade}
              onCancelVenueOrder={ctx.cancelVenueOrder}
              onClosePaperPosition={ctx.closePaper}
              onReversePaperPosition={ctx.reversePaper}
              onSelectSymbol={(v, sym) => ctx.setSymbol(sym, v)}
            />
          </div>
        </div>
      </div>
    );
  }

  if (kind === "trade_watchlist") {
    return (
      <div
        className="nws-trade-bridge-pane"
        data-testid="news-trade-bridge-watchlist"
      >
        <div className="nws-trade-bridge-body">
          <WatchlistPanel
            activeVenue={ctx.venue}
            activeSymbol={ctx.symbol}
            hlNetwork={ctx.hlNetwork}
            hlInstruments={ctx.instruments}
            onSelectItem={(item) => ctx.setSymbol(item.symbol, item.venue)}
          />
        </div>
      </div>
    );
  }

  if (kind === "trade_orderbook" || kind === "trade_tape") {
    return (
      <div
        className="nws-trade-bridge-pane"
        data-testid={
          kind === "trade_orderbook"
            ? "news-trade-bridge-orderbook"
            : "news-trade-bridge-tape"
        }
      >
        <div className="nws-trade-bridge-body">
          <OrderflowPane
            venue={ctx.venue}
            hlNetwork={ctx.hlNetwork}
            symbol={ctx.symbol}
            interval={ctx.interval}
            tab={kind === "trade_orderbook" ? "dom" : "tape"}
            lockedView={kind === "trade_orderbook" ? "dom" : "tape"}
            activeInstrument={ctx.activeInstrument}
            streamClient={streamClient ?? undefined}
            paperPositions={ctx.tradeSnap?.paperPositions ?? []}
            venuePositions={ctx.venuePositions}
            venueOrders={ctx.venueOrders}
            tradePlans={ctx.tradeSnap?.plans ?? []}
            onChangeTab={() => {}}
            onPickPrice={(px, side) => ctx.pickPrice(px, side)}
          />
        </div>
      </div>
    );
  }

  if (kind === "trade_alerts") {
    return (
      <div
        className="nws-trade-bridge-pane"
        data-testid="news-trade-bridge-alerts"
      >
        <RightDockAlertsPanel
          activeVenue={ctx.venue}
          activeSymbol={ctx.symbol}
          activeInterval={ctx.interval}
          currentPrice={markPx > 0 ? markPx : undefined}
          tradingTasks={ctx.tradingTasks}
          onRefreshTasks={ctx.refreshTasks}
          onSelectTaskChart={(v, sym) => ctx.setSymbol(sym, v)}
          onOpenTasksWorkspace={() => navigate("tasks")}
        />
      </div>
    );
  }

  // trade_copilot
  return (
    <div
      className="nws-trade-bridge-pane"
      data-testid="news-trade-bridge-copilot"
    >
      <ChartCopilotPanel
        tileId={`news-bridge-${instanceId}`}
        venue={ctx.venue}
        symbol={ctx.symbol}
        interval={ctx.interval}
        candles={ctx.candles}
        accountEquityUsd={ctx.tradeSnap?.paperAccount?.equityUsd ?? 10000}
        onClose={() => {}}
        onPickPrice={(px) => ctx.pickPrice(px)}
        onPrefillBracketOrder={ctx.prefillBracketOrder}
        onOpenInChat={(title, prompt) =>
          launchChatPrompt({
            profileId: "trading-analyst",
            title,
            prompt,
          })
        }
        onOpenWorkflowGrid={() => navigate("strategies")}
      />
    </div>
  );
}

export default NewsTradeBridgePane;
