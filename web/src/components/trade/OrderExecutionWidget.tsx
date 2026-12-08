import { useEffect, useRef, useState } from "react";
import { ChevronDown, Shield } from "../../icons";
import { useUI } from "../../ui-preferences";
import { formatCurrencyUSD } from "../../quantlab-desk";
import {
  isReferenceOnlyVenue,
  matchCrossVenueHyperliquidInstrument,
  type Instrument,
  type Interval,
} from "../../market-data";
import {
  BASE58_MINT_RE,
  SOLANA_COMMON_TOKENS,
  type JupiterSwapQuoteRequest,
  type JupiterSwapQuoteResponse,
  type VenueAccountPublic,
  type WalletBalanceResult,
} from "../../wallets";
import type {
  CreateSolanaTriggerRequest,
  TradeAccountOption,
  TradeMode,
  TradeOrderRequest,
  TradeSide,
  TradeSnapshot,
  TradeStrategy,
} from "../../trade-engine";
import { SolanaSwapComposer } from "../wallets/SolanaSwapComposer";
import { SolanaTriggersComposer } from "./SolanaTriggersComposer";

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
  { id: "trailing_atr", label: "Trailing ATR" },
  { id: "grid", label: "Grid" },
  { id: "dca", label: "DCA" },
  { id: "twap", label: "TWAP" },
];

const LEVERAGE_PRESETS = [1, 2, 5, 10] as const;

export function OrderExecutionWidget({
  venue,
  symbol,
  interval,
  activeInstrument = null,
  hlInstruments = [],
  trade,
  accounts = [],
  busy = false,
  error = "",
  notice = "",
  initialMode = "manual",
  selectedAccountId,
  selectedVenueAccount = null,
  venueAccounts = [],
  solanaBalance = null,
  initialSolanaMint = "",
  prefillPrice = null,
  prefillSide = null,
  prefillBracket = null,
  qtyInputRef,
  onAccountChange,
  onManageWallets,
  onSelectSolanaChartToken,
  onClearJupiterQuote,
  onSubmitTrade,
  onQuoteJupiterSwap,
  onExecuteJupiterSwap,
  onCreateSolanaTrigger,
  onUpdateHyperliquidLeverage,
}: {
  venue: string;
  symbol: string;
  interval: Interval;
  activeInstrument?: Instrument | null;
  hlInstruments?: Instrument[];
  trade: TradeSnapshot | null;
  accounts?: TradeAccountOption[];
  busy?: boolean;
  error?: string;
  notice?: string;
  initialMode?: TradeMode;
  selectedAccountId?: string;
  selectedVenueAccount?: VenueAccountPublic | null;
  venueAccounts?: VenueAccountPublic[];
  solanaBalance?: WalletBalanceResult | null;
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
  onSelectSolanaChartToken?: (mint: string, symbol?: string) => void;
  onClearJupiterQuote?: () => void;
  onSubmitTrade: (req: TradeOrderRequest) => void;
  onQuoteJupiterSwap?: (
    req: JupiterSwapQuoteRequest,
  ) => Promise<JupiterSwapQuoteResponse | null> | void;
  onExecuteJupiterSwap?: (req: JupiterSwapQuoteRequest) => Promise<void> | void;
  onCreateSolanaTrigger?: (
    req: CreateSolanaTriggerRequest,
  ) => Promise<void> | void;
  onUpdateHyperliquidLeverage?: (req: {
    symbol: string;
    leverage: number;
    marginMode: "isolated" | "cross";
  }) => Promise<void> | void;
}) {
  const { t } = useUI();
  const [accountId, setAccountId] = useState(selectedAccountId || "paper");
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [mode, setMode] = useState<TradeMode>(initialMode);
  const [solanaTab, setSolanaTab] = useState<
    | "swap"
    | "limit"
    | "ladder"
    | "trailing_stop"
    | "oco"
    | "dca"
    | "twap"
    | "grid"
    | "ratio_gate"
    | "ejector"
    | "whale_copy"
  >("swap");
  const [strategy, setStrategy] = useState<TradeStrategy>("market");
  const [side, setSide] = useState<TradeSide>("buy");
  const [qty, setQty] = useState("1");
  const [swapInMint, setSwapInMint] = useState(SOLANA_COMMON_TOKENS[1].mint);
  const [swapOutMint, setSwapOutMint] = useState(SOLANA_COMMON_TOKENS[0].mint);
  const [entryPrice, setEntryPrice] = useState("");
  const [stopPrice, setStopPrice] = useState("");
  const [targetPrice, setTargetPrice] = useState("");
  const [atrMult, setAtrMult] = useState("1.5");
  const [gridLower, setGridLower] = useState("");
  const [gridUpper, setGridUpper] = useState("");
  const [gridLevels, setGridLevels] = useState("4");
  const [slices, setSlices] = useState("4");
  const [cadence, setCadence] = useState("60");
  const [marginMode, setMarginMode] = useState<"isolated" | "cross">(
    "isolated",
  );
  const [leverage, setLeverage] = useState("1");
  const [timeInForce, setTimeInForce] = useState<"Gtc" | "Ioc" | "Alo">("Gtc");
  const [reduceOnly, setReduceOnly] = useState(false);
  const [stratMenuOpen, setStratMenuOpen] = useState(false);
  const [routeViaHl, setRouteViaHl] = useState(false);

  const accountMenuRef = useRef<HTMLDivElement | null>(null);
  const stratMenuRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    setMode(initialMode);
  }, [initialMode]);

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
    if (!accountMenuOpen && !stratMenuOpen) return;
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
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setAccountMenuOpen(false);
        setStratMenuOpen(false);
      }
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [accountMenuOpen, stratMenuOpen]);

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

  useEffect(() => {
    if (!accountOptions.some((a) => a.id === accountId)) {
      const next = accountOptions[0].id;
      setAccountId(next);
      onAccountChange?.(next);
    }
  }, [accountOptions, accountId]);

  const selectedAccount =
    accountOptions.find((a) => a.id === accountId) ?? accountOptions[0];
  const normVenue = venue.toLowerCase();
  const isRefOnly = isReferenceOnlyVenue(normVenue);
  const crossHlMatch = isRefOnly
    ? matchCrossVenueHyperliquidInstrument(normVenue, symbol, hlInstruments)
    : null;
  const activeRouteHl = Boolean(isRefOnly && crossHlMatch && routeViaHl);
  const effectiveVenue =
    activeRouteHl && crossHlMatch ? "hyperliquid" : normVenue;
  const effectiveSymbol =
    activeRouteHl && crossHlMatch ? crossHlMatch.symbol : symbol;
  const effectiveInstrument =
    activeRouteHl && crossHlMatch ? crossHlMatch : activeInstrument;

  useEffect(() => {
    if (!isRefOnly || !crossHlMatch) {
      setRouteViaHl(false);
    }
  }, [isRefOnly, crossHlMatch?.symbol]);

  const execMode =
    (!isRefOnly || activeRouteHl) && selectedAccount?.executionMode === "live"
      ? "live"
      : "paper";
  const isSolanaWallet =
    (!isRefOnly || activeRouteHl) &&
    (selectedAccount?.id.startsWith("@wallet:") ||
      selectedAccount?.kind === "solana" ||
      selectedAccount?.kind === "hardware");
  const isHlSpot =
    effectiveVenue === "hyperliquid" && Boolean(effectiveInstrument?.isSpot);
  const onlyIsolated = Boolean(effectiveInstrument?.onlyIsolated);
  const effectiveMaxLeverage = (() => {
    const acctMax = selectedVenueAccount?.policy.maxLeverage || 0;
    const instMax = effectiveInstrument?.maxLeverage || 0;
    if (acctMax > 0 && instMax > 0) return Math.min(acctMax, instMax);
    return acctMax || instMax || 50;
  })();
  const isPerpVenue =
    !isSolanaWallet &&
    execMode === "live" &&
    !selectedVenueAccount?.policy.spotOnly &&
    !isHlSpot &&
    effectiveVenue === "hyperliquid";
  const isLiveVenue =
    !isSolanaWallet && execMode === "live" && effectiveVenue === "hyperliquid";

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
    if (initialSolanaMint && initialSolanaMint.length >= 32) {
      const quoteMint =
        initialSolanaMint === SOLANA_COMMON_TOKENS[1].mint
          ? SOLANA_COMMON_TOKENS[0].mint
          : SOLANA_COMMON_TOKENS[1].mint;
      setSwapInMint(quoteMint);
      setSwapOutMint(initialSolanaMint);
      return;
    }
    const cleanSym = symbol.trim();
    if (BASE58_MINT_RE.test(cleanSym)) {
      const quoteMint =
        cleanSym === SOLANA_COMMON_TOKENS[1].mint
          ? SOLANA_COMMON_TOKENS[0].mint
          : SOLANA_COMMON_TOKENS[1].mint;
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
    const quoteMint =
      targetMint === SOLANA_COMMON_TOKENS[1].mint
        ? SOLANA_COMMON_TOKENS[0].mint
        : SOLANA_COMMON_TOKENS[1].mint;
    setSwapInMint(quoteMint);
    setSwapOutMint(targetMint);
    onClearJupiterQuote?.();
  }, [symbol, initialSolanaMint]);

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (isSolanaWallet) {
      return;
    }
    const q = Number(qty);
    const req: TradeOrderRequest = {
      venue: activeRouteHl && crossHlMatch ? "hyperliquid" : venue,
      symbol: effectiveSymbol,
      interval,
      mode,
      strategy,
      side,
      quantity: Number.isFinite(q) ? q : 0,
      accountId,
      executionMode: execMode,
    };
    const ep = Number(entryPrice);
    if (Number.isFinite(ep) && ep > 0) req.entryPrice = ep;
    if (strategy === "bracket") {
      const sp = Number(stopPrice);
      const tp = Number(targetPrice);
      if (Number.isFinite(sp) && sp > 0) req.stopPrice = sp;
      if (Number.isFinite(tp) && tp > 0) req.targetPrice = tp;
    } else if (strategy === "trailing_atr") {
      const m = Number(atrMult);
      if (Number.isFinite(m) && m > 0) req.atrMultiplier = m;
    } else if (strategy === "grid") {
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
    if (isLiveVenue) {
      req.timeInForce = strategy === "market" ? "Ioc" : timeInForce;
    }
    if (isHlSpot && isLiveVenue) {
      req.leverage = 1;
      req.reduceOnly = false;
    } else if (isPerpVenue) {
      const lev = Number.parseInt(leverage, 10);
      if (Number.isFinite(lev) && lev > 0) req.leverage = lev;
      req.marginMode = marginMode;
      req.reduceOnly = reduceOnly;
    }
    onSubmitTrade(req);
  }

  return (
    <form
      className="trd-composer-form"
      data-testid="trade-ticket-pane"
      onSubmit={handleSubmit}
    >
      <div className="trd-composer-body">
        <div className="wt-field-row">
          <span className="wt-field-label">{t("Account")}</span>
          <div className="trade-tile-menu-anchor" ref={accountMenuRef}>
            <button
              type="button"
              className="wt-pill-btn"
              aria-label={t("Account")}
              aria-expanded={accountMenuOpen}
              onClick={() => setAccountMenuOpen((o) => !o)}
            >
              <span>
                {selectedAccount.id === "paper"
                  ? t("Paper")
                  : selectedAccount.label}
              </span>
              {selectedAccount.role && (
                <span className="wt-role-chip">{selectedAccount.role}</span>
              )}
              <ChevronDown size={13} aria-hidden="true" />
            </button>
            {accountMenuOpen && (
              <div className="trade-tile-popover is-list wt-account-popover">
                {accountOptions.map((a) => {
                  const isActiveSol =
                    a.id === selectedAccount.id &&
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
          {isRefOnly && crossHlMatch ? (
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
            </div>
          ) : isRefOnly ? (
            <span className="wt-role-chip" data-testid="trade-readonly-badge">
              {t("Read-only · Paper")}
            </span>
          ) : null}
        </div>

        {selectedVenueAccount && (
          <div className="trd-acct-strip" data-testid="trade-acct-summary">
            <div className="trd-acct-chips">
              <span className="wt-role-chip">{t("Trade only")}</span>
              {selectedVenueAccount.network === "testnet" && (
                <span className="wt-role-chip">{t("Testnet")}</span>
              )}
              {selectedVenueAccount.brokerTagEnabled && (
                <span className="wt-role-chip">{t("Partner")}</span>
              )}
              {selectedVenueAccount.policy.frozen && (
                <span className="wt-role-chip is-danger">{t("Frozen")}</span>
              )}
            </div>
            <div className="trd-acct-metrics mono">
              <span>{`${t("Equity")} ${formatCurrencyUSD(selectedVenueAccount.accountValueUsd || 0)}`}</span>
              <span>{`${t("Max lev")} ${selectedVenueAccount.policy.maxLeverage || 1}x`}</span>
            </div>
          </div>
        )}

        {isSolanaWallet && (
          <div className="trd-acct-strip" data-testid="trade-acct-summary">
            <div className="trd-acct-chips">
              <span className="wt-role-chip">Solana</span>
              {selectedAccount.role && (
                <span className="wt-role-chip">{selectedAccount.role}</span>
              )}
            </div>
            <div className="trd-acct-metrics mono">
              <span>
                {solanaBalance
                  ? `${Number(solanaBalance.sol || 0).toFixed(3)} SOL${typeof solanaBalance.totalUsd === "number" && solanaBalance.totalUsd > 0 ? ` · ${formatCurrencyUSD(solanaBalance.totalUsd)}` : ""}`
                  : "—"}
              </span>
            </div>
          </div>
        )}

        {isSolanaWallet ? (
          <div className="trd-swap-stack" data-testid="trade-jupiter-swap">
            <div
              className="wt-chip-group trd-sol-modes"
              role="tablist"
              aria-label={t("Solana order mode")}
            >
              {(
                [
                  { id: "swap", label: "Swap" },
                  { id: "limit", label: "Limit" },
                  { id: "ladder", label: "Ladder" },
                  { id: "trailing_stop", label: "Trailing" },
                  { id: "oco", label: "OCO" },
                  { id: "dca", label: "DCA" },
                  { id: "twap", label: "TWAP" },
                  { id: "grid", label: "Grid" },
                  { id: "ratio_gate", label: "BTC-Gate" },
                  { id: "ejector", label: "Ejector" },
                  { id: "whale_copy", label: "Whale" },
                ] as const
              ).map((m) => (
                <button
                  key={m.id}
                  type="button"
                  role="tab"
                  aria-selected={solanaTab === m.id}
                  className={`trade-mini-btn${solanaTab === m.id ? " is-selected" : ""}`}
                  onClick={() => setSolanaTab(m.id)}
                >
                  {t(m.label)}
                </button>
              ))}
            </div>

            {solanaTab === "swap" ? (
              <SolanaSwapComposer
                walletId={selectedAccount.id}
                balance={solanaBalance}
                initialInputMint={swapInMint}
                initialOutputMint={swapOutMint}
                busy={busy || Boolean(trade?.killSwitchActive)}
                compact
                onOutputMintChange={onSelectSolanaChartToken}
                onFetchQuote={async (req) => {
                  if (!onQuoteJupiterSwap) return null;
                  const r = await onQuoteJupiterSwap(req);
                  return r ?? null;
                }}
                onSubmitSwap={(req) => onExecuteJupiterSwap?.(req)}
              />
            ) : (
              <SolanaTriggersComposer
                walletId={selectedAccount.id}
                mode={solanaTab}
                balance={solanaBalance}
                initialInputMint={swapInMint}
                initialOutputMint={swapOutMint}
                busy={busy || Boolean(trade?.killSwitchActive)}
                onCreateTrigger={(req) => onCreateSolanaTrigger?.(req)}
              />
            )}
          </div>
        ) : (
          <>
            <div
              className="wt-seg-bar"
              role="group"
              aria-label={t("Order side")}
            >
              <button
                type="button"
                className={side === "buy" ? "is-buy" : ""}
                aria-pressed={side === "buy"}
                onClick={() => setSide("buy")}
              >
                {t("Buy")}
              </button>
              <button
                type="button"
                className={side === "sell" ? "is-sell" : ""}
                aria-pressed={side === "sell"}
                onClick={() => setSide("sell")}
              >
                {t("Sell")}
              </button>
            </div>

            <div className="wt-strat-head">
              <span className="wt-field-label">{t("Order type")}</span>
            </div>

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
                  const activeAdvanced = ADVANCED_STRATEGIES.find(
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
                    {ADVANCED_STRATEGIES.map((st) => (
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

            <div className="wt-amount-card">
              <div className="wt-amount-top">
                <span className="wt-field-label">{t("Quantity")}</span>
                <div className="wt-chip-group">
                  {["0.25", "0.5", "1", "5"].map((preset) => (
                    <button
                      key={preset}
                      type="button"
                      className={`trade-mini-btn ${qty === preset ? "is-selected" : ""}`}
                      onClick={() => setQty(preset)}
                    >
                      {preset}
                    </button>
                  ))}
                </div>
              </div>
              <div className="wt-amount-input-row">
                <input
                  ref={qtyInputRef}
                  aria-label={t("Quantity")}
                  type="number"
                  step="any"
                  min="0"
                  className="wt-hero-input mono"
                  value={qty}
                  onChange={(e) => setQty(e.target.value)}
                />
                <span className="wt-unit-badge mono">{symbol}</span>
              </div>
            </div>

            {strategy !== "market" && (
              <div className="wt-inline-fields">
                <label>
                  <span>{t("Entry price")}</span>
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

            {strategy === "bracket" && (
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

            {strategy === "grid" && (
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

            {(strategy === "dca" || strategy === "twap") && (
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
            )}

            {isLiveVenue && (
              <div className="trd-perp-box" data-testid="trade-perp-controls">
                {isPerpVenue && (
                  <div className="wt-amount-top">
                    <span className="wt-field-label">{t("Perp settings")}</span>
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
                  </div>
                )}
                <div className="trade-ticket-pair">
                  {isPerpVenue && (
                    <label>
                      <span>{t("Leverage")}</span>
                      <div className="wt-chip-group">
                        <input
                          aria-label={t("Leverage")}
                          type="number"
                          min="1"
                          max={effectiveMaxLeverage}
                          value={leverage}
                          onChange={(e) => setLeverage(e.target.value)}
                        />
                        {onUpdateHyperliquidLeverage && (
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
                    </label>
                  )}
                  <label>
                    <span>{t("Time in force")}</span>
                    <select
                      aria-label={t("Time in force")}
                      value={strategy === "market" ? "Ioc" : timeInForce}
                      disabled={strategy === "market"}
                      onChange={(e) =>
                        setTimeInForce(e.target.value as "Gtc" | "Ioc" | "Alo")
                      }
                    >
                      <option value="Gtc">GTC</option>
                      <option value="Ioc">IOC</option>
                      <option value="Alo">{t("Post-only")}</option>
                    </select>
                  </label>
                </div>
                {isPerpVenue && (
                  <div className="wt-amount-top">
                    <div className="wt-chip-group">
                      {LEVERAGE_PRESETS.filter(
                        (lv) => lv <= effectiveMaxLeverage,
                      ).map((lv) => (
                        <button
                          key={lv}
                          type="button"
                          className={`trade-mini-btn ${leverage === String(lv) ? "is-selected" : ""}`}
                          onClick={() => setLeverage(String(lv))}
                        >
                          {`${lv}x`}
                        </button>
                      ))}
                    </div>
                    <label className="trd-checkbox-inline">
                      <input
                        type="checkbox"
                        checked={reduceOnly}
                        onChange={(e) => setReduceOnly(e.target.checked)}
                      />
                      <span>{t("Reduce-only")}</span>
                    </label>
                  </div>
                )}
              </div>
            )}

            <div className="wt-kv-rows">
              {selectedVenueAccount && (
                <div>
                  <span>{t("Available")}</span>
                  <strong className="mono">
                    {formatCurrencyUSD(
                      selectedVenueAccount.withdrawableUsd ||
                        selectedVenueAccount.accountValueUsd ||
                        0,
                    )}
                    {selectedVenueAccount.brokerTagEnabled
                      ? ` · ${t("Partner")}`
                      : ""}
                  </strong>
                </div>
              )}
              <div>
                <span>{t("Max order")}</span>
                <strong className="mono">
                  {formatCurrencyUSD(
                    selectedVenueAccount?.policy.maxOrderUsd ??
                      trade?.policy.maxOrderNotionalUsd ??
                      25000,
                  )}
                </strong>
              </div>
              <div>
                <span>{t("Daily loss")}</span>
                <strong className="mono">
                  {`${formatCurrencyUSD(trade?.policy.dailyLossUsd ?? 0)} / ${formatCurrencyUSD(selectedVenueAccount?.policy.maxDailyLossUsd ?? trade?.policy.maxDailyLossUsd ?? 2000)}`}
                </strong>
              </div>
            </div>
          </>
        )}
      </div>

      <div className="trd-composer-foot">
        {error && <p className="trade-pane-error">{error}</p>}
        {notice && <p className="wt-notice-ok">{notice}</p>}
        {!isSolanaWallet && (
          <button
            type="submit"
            className="wt-btn-rose"
            disabled={
              busy ||
              Boolean(trade?.killSwitchActive) ||
              Boolean(selectedVenueAccount?.policy.frozen)
            }
          >
            {trade?.killSwitchActive ? (
              <>
                <Shield size={15} aria-hidden="true" />
                <span>{t("Emergency stop")}</span>
              </>
            ) : (
              <span>
                {activeRouteHl && crossHlMatch
                  ? `${t(side === "buy" ? "Buy" : "Sell")} ${crossHlMatch.symbol} (HL) · ${t("Submit order")}`
                  : `${t(side === "buy" ? "Buy" : "Sell")} ${symbol} · ${t("Submit order")}`}
              </span>
            )}
          </button>
        )}
      </div>
    </form>
  );
}
