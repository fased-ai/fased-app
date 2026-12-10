import { memo, useEffect, useState } from "react";
import { ArrowUpDown, RefreshCw, Zap } from "../../icons";
import { useUI } from "../../ui-preferences";
import { formatCurrencyUSD, formatPrice } from "../../quantlab-desk";
import { venueDisplayName } from "../../market-data";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import {
  strategyDisplayName,
  type OptimisticTradeOrder,
  type SolanaTrigger,
  type TradeOrderPlan,
  type TradePaperAccount,
  type TradePaperFill,
  type TradePaperFundingPayment,
  type TradePaperPosition,
  type TradePaperSpotBalance,
  type TradeSnapshot,
} from "../../trade-engine";
import type {
  HyperliquidSpotBalance,
  HyperliquidTwapSliceFill,
  HyperliquidTwapState,
  VenueAccountPublic,
  VenueOpenOrder,
  VenuePosition,
  VenueUserFill,
  VenueUserFunding,
  WalletBalanceResult,
  WalletSolanaPnLResponse,
} from "../../wallets";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { formatUsdValue } from "../wallets/wallet-helpers";
import { sortDockRows, type SortDir } from "./pr5c2-helpers";

export type BottomDockTab =
  | "positions"
  | "orders"
  | "triggers"
  | "twap"
  | "balances"
  | "fills"
  | "funding";

function formatShortTime(tsMsOrSec: number): string {
  if (!Number.isFinite(tsMsOrSec) || tsMsOrSec <= 0) return "—";
  const ms = tsMsOrSec > 1e12 ? tsMsOrSec : tsMsOrSec * 1000;
  const d = new Date(ms);
  const mm = String(d.getUTCMonth() + 1).padStart(2, "0");
  const dd = String(d.getUTCDate()).padStart(2, "0");
  const hh = String(d.getUTCHours()).padStart(2, "0");
  const mi = String(d.getUTCMinutes()).padStart(2, "0");
  return `${mm}-${dd} ${hh}:${mi}`;
}

function isHlTriggerOrder(o: VenueOpenOrder): boolean {
  if (o.isTrigger || o.isPositionTpsl) return true;
  const ot = (o.orderType || "").toLowerCase();
  return (
    ot.includes("stop") ||
    ot.includes("take profit") ||
    ot.includes("trigger") ||
    ot.includes("tpsl")
  );
}

function isPaperTriggerPlan(pl: TradeOrderPlan): boolean {
  return (
    pl.strategy === "stop_market" ||
    pl.strategy === "stop_limit" ||
    pl.strategy === "oco" ||
    pl.strategy === "scaled" ||
    pl.strategy === "trailing_pct" ||
    Boolean(pl.triggerPrice && pl.triggerPrice > 0)
  );
}

const LivePositionMarkCell = memo(function LivePositionMarkCell({
  venue,
  symbol,
  fallbackMark,
  hlNetwork,
}: {
  venue: string;
  symbol: string;
  fallbackMark: number;
  hlNetwork: "mainnet" | "testnet";
}) {
  const quote = useLivePrice(venue, symbol, {
    network:
      venue.trim().toLowerCase() === "hyperliquid" ? hlNetwork : undefined,
  });
  const mark = quote?.price ?? fallbackMark;
  return <td className="is-num mono">{mark > 0 ? formatPrice(mark) : "—"}</td>;
});

const LivePositionPnlCell = memo(function LivePositionPnlCell({
  venue,
  symbol,
  side,
  size,
  entry,
  fallbackPnl,
  hlNetwork,
}: {
  venue: string;
  symbol: string;
  side: "buy" | "sell";
  size: number;
  entry: number;
  fallbackPnl: number;
  hlNetwork: "mainnet" | "testnet";
}) {
  const quote = useLivePrice(venue, symbol, {
    network:
      venue.trim().toLowerCase() === "hyperliquid" ? hlNetwork : undefined,
  });
  const uPnl =
    quote?.price && entry > 0 && size > 0
      ? (side === "buy" ? quote.price - entry : entry - quote.price) * size
      : fallbackPnl;
  return (
    <td className={`is-num mono ${uPnl >= 0 ? "wt-pos" : "wt-neg"}`}>
      {formatCurrencyUSD(uPnl)}
    </td>
  );
});

export function PositionsWidget({
  trade,
  paperAccount = null,
  paperPositions = [],
  paperFills = [],
  paperSpotBalances = [],
  paperFunding = [],
  solanaTriggers = [],
  solanaBalance = null,
  solanaPnL = null,
  solanaFills = [],
  selectedVenueAccount = null,
  hlNetwork = "mainnet",
  optimisticOrders = [],
  pendingCancelIds,
  venuePositions = [],
  venueOrders = [],
  spotBalances = [],
  activeMarkPrice = 0,
  activeVenue = "",
  activeSymbol = "",
  venueFills = [],
  venueFunding = [],
  venueTwapFills = [],
  venueTwapStates = [],
  dmsExpiresAtMs = 0,
  tradeBusy,
  onOpenHlFunding,
  onActiveTabChange,
  onEvaluateTrades,
  onCancelTrade,
  onCancelVenueOrder,
  onModifyVenueOrder,
  onCancelAllOrders,
  onUpdateIsolatedMargin,
  onScheduleHyperliquidCancel,
  onEditPositionTPSL,
  onCancelTwapOrder,
  onToggleSolanaTrigger,
  onCancelSolanaTrigger,
  onDeleteSolanaTrigger,
  onQuickSellSolanaToken,
  onInstantSellSolanaToken,
  onSelectSolanaChartToken,
  onClosePaperPosition,
  onReversePaperPosition,
  onCloseVenuePosition,
  onReverseVenuePosition,
}: {
  trade: TradeSnapshot | null;
  paperAccount?: TradePaperAccount | null;
  paperPositions?: TradePaperPosition[];
  paperFills?: TradePaperFill[];
  paperSpotBalances?: TradePaperSpotBalance[];
  paperFunding?: TradePaperFundingPayment[];
  solanaTriggers?: SolanaTrigger[];
  solanaBalance?: WalletBalanceResult | null;
  solanaPnL?: WalletSolanaPnLResponse | null;
  solanaFills?: Array<{
    id: string;
    time: number;
    symbol: string;
    side: string;
    amountHuman: string;
    priceUsd?: number;
    feeUsd?: number;
    status: string;
    txSignature?: string;
  }>;
  selectedVenueAccount?: VenueAccountPublic | null;
  hlNetwork?: "mainnet" | "testnet";
  optimisticOrders?: OptimisticTradeOrder[];
  pendingCancelIds?: ReadonlySet<string>;
  venuePositions?: VenuePosition[];
  venueOrders?: VenueOpenOrder[];
  spotBalances?: HyperliquidSpotBalance[];
  activeMarkPrice?: number;
  activeVenue?: string;
  activeSymbol?: string;
  venueFills?: VenueUserFill[];
  venueFunding?: VenueUserFunding[];
  venueTwapFills?: HyperliquidTwapSliceFill[];
  venueTwapStates?: HyperliquidTwapState[];
  dmsExpiresAtMs?: number;
  tradeBusy: boolean;
  onOpenHlFunding?: (tab: "transfer" | "deposit" | "withdraw") => void;
  onActiveTabChange?: (tab: BottomDockTab) => void;
  onEvaluateTrades: () => void;
  onCancelTrade: (id: string) => void;
  onCancelVenueOrder?: (
    acctId: string,
    orderId: string,
    symbol: string,
  ) => void;
  onModifyVenueOrder?: (
    order: VenueOpenOrder,
    nextPrice: number,
    nextSize: number,
  ) => Promise<void> | void;
  onCancelAllOrders?: () => Promise<void> | void;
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
  onToggleSolanaTrigger?: (id: string, nextStatus: "active" | "paused") => void;
  onCancelSolanaTrigger?: (id: string) => void;
  onDeleteSolanaTrigger?: (id: string) => void;
  onQuickSellSolanaToken?: (mint: string, pct: number) => void;
  onInstantSellSolanaToken?: (
    mint: string,
    pct: number,
  ) => Promise<void> | void;
  onSelectSolanaChartToken?: (mint: string, symbol?: string) => void;
  onClosePaperPosition?: (id: string, quantity?: number) => void;
  onReversePaperPosition?: (id: string) => void;
  onCloseVenuePosition?: (
    pos: VenuePosition,
    quantity?: number,
  ) => Promise<void> | void;
  onReverseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
}) {
  const { t } = useUI();
  const [tab, setTab] = useState<BottomDockTab>("positions");
  const [sortCol, setSortCol] = useState<string>("default");
  const [sortDir, setSortDir] = useState<SortDir>("desc");

  const [reverseConfirmSym, setReverseConfirmSym] = useState<string | null>(
    null,
  );
  const [marginEditSym, setMarginEditSym] = useState<string | null>(null);
  const [marginDeltaInput, setMarginDeltaInput] = useState("25");
  const [partialCloseKey, setPartialCloseKey] = useState<string | null>(null);
  const [partialQtyInput, setPartialQtyInput] = useState("");
  const [tpslEditKey, setTpslEditKey] = useState<string | null>(null);
  const [tpInput, setTpInput] = useState("");
  const [slInput, setSlInput] = useState("");
  const [orderEditId, setOrderEditId] = useState<string | null>(null);
  const [orderEditPrice, setOrderEditPrice] = useState("");
  const [orderEditQty, setOrderEditQty] = useState("");
  const [dmsNowMs, setDmsNowMs] = useState(() => Date.now());
  const dmsRemainingSec =
    dmsExpiresAtMs > dmsNowMs
      ? Math.max(0, Math.ceil((dmsExpiresAtMs - dmsNowMs) / 1000))
      : 0;
  const dmsActive = dmsExpiresAtMs > 0;
  useEffect(() => {
    if (dmsExpiresAtMs <= 0) return;
    setDmsNowMs(Date.now());
    const id = window.setInterval(() => setDmsNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [dmsExpiresAtMs]);
  const [confirmCancelAll, setConfirmCancelAll] = useState(false);

  function selectTab(next: BottomDockTab) {
    setTab(next);
    setSortCol("default");
    setSortDir("desc");
    onActiveTabChange?.(next);
  }

  function toggleSort(col: string) {
    if (sortCol === col) {
      setSortDir((d) => (d === "desc" ? "asc" : "desc"));
    } else {
      setSortCol(col);
      setSortDir(col === "symbol" || col === "asset" ? "asc" : "desc");
    }
  }

  function SortHeader({
    col,
    label,
    align = "left",
  }: {
    col: string;
    label: string;
    align?: "left" | "right";
  }) {
    const active = sortCol === col;
    return (
      <th className={align === "right" ? "is-num" : undefined}>
        <button
          type="button"
          className={`trd-dock-sort-btn ${active ? "is-sorted" : ""}`}
          onClick={() => toggleSort(col)}
        >
          <span>{t(label)}</span>
          <ArrowUpDown size={10} aria-hidden="true" />
        </button>
      </th>
    );
  }

  const openPositions = paperPositions.filter(
    (p) => p.status === "open" && p.quantity > 0,
  );
  const allPlans = trade?.plans ?? [];
  const activePlans = allPlans.filter(
    (p) =>
      p.status === "active" || p.status === "pending" || p.status === "queued",
  );
  const restingVenueOrders = venueOrders.filter((o) => !isHlTriggerOrder(o));
  const hlTriggerOrders = venueOrders.filter((o) => isHlTriggerOrder(o));
  const activeTwapPlans = activePlans.filter((p) => p.strategy === "twap");
  const triggerPlans = activePlans.filter((p) => isPaperTriggerPlan(p));
  const standardOpenPlans = activePlans.filter(
    (p) => p.strategy !== "twap" && !isPaperTriggerPlan(p),
  );
  const activeSolTriggers = solanaTriggers.filter(
    (tr) =>
      tr.status === "active" ||
      tr.status === "waiting_entry" ||
      tr.status === "armed_exit" ||
      tr.status === "paused",
  );

  const openOrderCount = restingVenueOrders.length + standardOpenPlans.length;
  const triggerCount =
    hlTriggerOrders.length + activeSolTriggers.length + triggerPlans.length;
  const twapCount =
    venueTwapStates.length + activeTwapPlans.length + venueTwapFills.length;
  const balancesCount =
    (paperAccount ? 1 : 0) +
    paperSpotBalances.length +
    (selectedVenueAccount?.accountType === "hyperliquid_api" ? 1 : 0) +
    spotBalances.length +
    (solanaBalance ? 1 + (solanaBalance.tokens?.length ?? 0) : 0);
  const fillsCount = venueFills.length + paperFills.length + solanaFills.length;
  const fundingCount = venueFunding.length + paperFunding.length;

  type UnifiedPosRow =
    | {
        kind: "paper";
        key: string;
        venue: string;
        symbol: string;
        side: "buy" | "sell";
        size: number;
        entry: number;
        mark: number;
        liq: number;
        uPnl: number;
        leverage: number;
        marginMode: "isolated" | "cross";
        raw: TradePaperPosition;
      }
    | {
        kind: "venue";
        key: string;
        venue: string;
        symbol: string;
        side: "buy" | "sell";
        size: number;
        entry: number;
        mark: number;
        liq: number;
        uPnl: number;
        leverage: number;
        marginMode: "isolated" | "cross";
        raw: VenuePosition;
      };

  const posRows: UnifiedPosRow[] = [
    ...openPositions.map((p): UnifiedPosRow => ({
      kind: "paper",
      key: `paper-${p.id}`,
      venue: p.venue,
      symbol: p.symbol,
      side: p.side === "buy" ? "buy" : "sell",
      size: p.quantity,
      entry: p.entryPrice,
      mark: p.markPrice,
      liq: p.liquidationPrice,
      uPnl: p.unrealizedPnlUsd,
      leverage: p.leverage,
      marginMode: p.marginMode === "isolated" ? "isolated" : "cross",
      raw: p,
    })),
    ...venuePositions.map((vp, idx): UnifiedPosRow => ({
      kind: "venue",
      key: `venue-${vp.venue}-${vp.symbol}-${idx}`,
      venue: vp.venue,
      symbol: vp.symbol,
      side: vp.side === "long" ? "buy" : "sell",
      size: vp.quantity,
      entry: vp.entryPrice,
      mark: vp.markPrice ?? 0,
      liq: vp.liquidationPrice ?? 0,
      uPnl: vp.unrealizedPnl,
      leverage: vp.leverage ?? 1,
      marginMode: vp.marginMode === "isolated" ? "isolated" : "cross",
      raw: vp,
    })),
  ];

  const sortedPositions =
    sortCol === "default"
      ? posRows
      : sortDockRows(
          posRows,
          (r) => {
            if (sortCol === "symbol") return r.symbol;
            if (sortCol === "side") return r.side;
            if (sortCol === "size") return r.size;
            if (sortCol === "entry") return r.entry;
            if (sortCol === "mark") return r.mark;
            if (sortCol === "liq") return r.liq;
            return r.uPnl;
          },
          sortDir,
        );

  type UnifiedOrderRow =
    | {
        kind: "venue";
        key: string;
        venue: string;
        symbol: string;
        side: string;
        orderType: string;
        price: number;
        size: number;
        flags: string;
        raw: VenueOpenOrder;
      }
    | {
        kind: "paper";
        key: string;
        venue: string;
        symbol: string;
        side: string;
        orderType: string;
        price: number;
        size: number;
        flags: string;
        raw: TradeOrderPlan;
      };

  const orderRows: UnifiedOrderRow[] = [
    ...restingVenueOrders.map((vo) => ({
      kind: "venue" as const,
      key: `vo-${vo.orderId}`,
      venue: vo.venue,
      symbol: vo.symbol,
      side: vo.side,
      orderType: vo.orderType.toUpperCase(),
      price: vo.price,
      size: vo.quantity,
      flags: `${vo.timeInForce || "Gtc"}${vo.reduceOnly ? " · RO" : ""}`,
      raw: vo,
    })),
    ...standardOpenPlans.map((pl) => ({
      kind: "paper" as const,
      key: `pl-${pl.id}`,
      venue: pl.venue,
      symbol: pl.symbol,
      side: pl.side,
      orderType: t(strategyDisplayName(pl.strategy)),
      price: pl.entryPrice ?? 0,
      size: pl.quantity,
      flags: `${pl.simulated ? "Paper" : "Live"}${pl.reduceOnly ? " · RO" : ""}`,
      raw: pl,
    })),
  ];

  const sortedOrders =
    sortCol === "default"
      ? orderRows
      : sortDockRows(
          orderRows,
          (r) => {
            if (sortCol === "symbol") return r.symbol;
            if (sortCol === "side") return r.side;
            if (sortCol === "type") return r.orderType;
            if (sortCol === "price") return r.price;
            return r.size;
          },
          sortDir,
        );

  const sortedFills = useMemoFillRows(
    venueFills,
    paperFills,
    solanaFills,
    sortCol,
    sortDir,
  );
  const unifiedFunding = [
    ...venueFunding.map((fn, idx) => ({
      key: `fund-${fn.time}-${fn.coin}-${idx}`,
      time: fn.time,
      coin: fn.coin,
      szi: fn.szi,
      ratePct: (Number(fn.fundingRate) || 0) * 100,
      payment: Number(fn.usdc) || 0,
      source: "Hyperliquid",
    })),
    ...paperFunding.map((pf) => ({
      key: `pfund-${pf.id}`,
      time: pf.createdAt,
      coin: `${pf.symbol} (${t("Paper")})`,
      szi: `${pf.side === "buy" ? "+" : "-"}${formatCurrencyUSD(pf.notionalUsd)}`,
      ratePct: pf.rate8hBps / 100,
      payment: pf.paymentUsd,
      source: `Paper · ${venueDisplayName(pf.venue)}`,
    })),
  ];
  const sortedFunding =
    sortCol === "default"
      ? sortDockRows(unifiedFunding, (r) => r.time, "desc")
      : sortDockRows(
          unifiedFunding,
          (r) => {
            if (sortCol === "symbol") return r.coin;
            if (sortCol === "size") return r.szi;
            if (sortCol === "rate") return r.ratePct;
            if (sortCol === "payment") return r.payment;
            return r.time;
          },
          sortDir,
        );

  return (
    <div
      className="trade-positions-widget wt-dock"
      data-testid="trade-bottom-dock"
    >
      <div className="wt-dock-top trd-dock-head">
        <div className="wt-tabs-underline trd-tabs-flush" role="tablist">
          {(
            [
              {
                id: "positions",
                label: "Positions",
                count: openPositions.length + venuePositions.length,
              },
              { id: "orders", label: "Open Orders", count: openOrderCount },
              { id: "triggers", label: "Triggers", count: triggerCount },
              { id: "twap", label: "TWAP", count: twapCount },
              { id: "balances", label: "Balances", count: balancesCount },
              { id: "fills", label: "Fills", count: fillsCount },
              { id: "funding", label: "Funding", count: fundingCount },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              data-testid={`dock-tab-${item.id}`}
              aria-selected={tab === item.id}
              className={tab === item.id ? "is-selected" : ""}
              onClick={() => selectTab(item.id)}
            >
              <span>{t(item.label)}</span>
              {item.count > 0 && (
                <span className="f-tab-count mono">{item.count}</span>
              )}
            </button>
          ))}
        </div>

        <div className="trade-desk-actions">
          {selectedVenueAccount?.accountType === "hyperliquid_api" &&
            onScheduleHyperliquidCancel && (
              <button
                type="button"
                className={`trade-mini-btn ${dmsActive ? "is-selected" : ""}`}
                data-testid="trade-hl-dms-btn"
                disabled={tradeBusy}
                title={
                  dmsActive
                    ? t(
                        "Auto-renewing dead-man's switch active; click to clear",
                      )
                    : t("Arm 5m auto-renewing dead-man's switch")
                }
                onClick={() => {
                  void onScheduleHyperliquidCancel(dmsActive ? 0 : 300);
                }}
              >
                {dmsActive
                  ? `${t("DMS")} ${String(Math.floor(dmsRemainingSec / 60)).padStart(2, "0")}:${String(dmsRemainingSec % 60).padStart(2, "0")}`
                  : t("DMS 5m")}
              </button>
            )}
          {tab === "orders" &&
            openOrderCount > 0 &&
            onCancelAllOrders &&
            (confirmCancelAll ? (
              <div className="trd-dock-row-actions">
                <button
                  type="button"
                  className="trade-danger-btn"
                  data-testid="trade-cancel-all-confirm-btn"
                  disabled={tradeBusy}
                  onClick={() => {
                    setConfirmCancelAll(false);
                    void onCancelAllOrders();
                  }}
                >
                  {t("Confirm")}
                </button>
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={() => setConfirmCancelAll(false)}
                >
                  {t("Cancel")}
                </button>
              </div>
            ) : (
              <button
                type="button"
                className="trade-danger-btn"
                data-testid="trade-cancel-all-orders-btn"
                disabled={tradeBusy}
                onClick={() => setConfirmCancelAll(true)}
              >
                {t("Cancel All")}
              </button>
            ))}
          <button
            type="button"
            className="icon-button"
            aria-label={t("Refresh orders")}
            title={t("Refresh orders")}
            disabled={tradeBusy}
            onClick={onEvaluateTrades}
          >
            <RefreshCw size={14} aria-hidden="true" />
          </button>
        </div>
      </div>

      <div className="trd-dock-body">
        {tab === "positions" && (
          <table className="trd-dock-table">
            <thead>
              <tr>
                <SortHeader col="symbol" label="Symbol" />
                <SortHeader col="side" label="Side" />
                <SortHeader col="size" label="Size" align="right" />
                <SortHeader col="entry" label="Entry" align="right" />
                <SortHeader col="mark" label="Mark" align="right" />
                <SortHeader col="liq" label="Liq" align="right" />
                <SortHeader col="upnl" label="uPnL" align="right" />
                <th className="is-num">{t("Actions")}</th>
              </tr>
            </thead>
            <tbody>
              {sortedPositions.map((row) => (
                <tr key={row.key}>
                  <td className="mono">
                    <span className="trade-source-pill">
                      {row.kind === "paper"
                        ? t("Paper")
                        : venueDisplayName(row.venue)}
                    </span>{" "}
                    <strong>{row.symbol}</strong>{" "}
                    {row.leverage > 1 && (
                      <span className="subtle">
                        {row.leverage}x{" "}
                        {row.marginMode === "isolated" ? t("iso") : t("cross")}
                      </span>
                    )}
                  </td>
                  <td
                    className={
                      row.side === "buy" ? "wt-pos mono" : "wt-neg mono"
                    }
                  >
                    {row.side === "buy" ? t("Long") : t("Short")}
                  </td>
                  <td className="is-num mono">{row.size}</td>
                  <td className="is-num mono">
                    {row.entry > 0 ? formatPrice(row.entry) : "—"}
                  </td>
                  <LivePositionMarkCell
                    venue={row.venue}
                    symbol={row.symbol}
                    fallbackMark={row.mark}
                    hlNetwork={hlNetwork}
                  />
                  <td className="is-num mono subtle">
                    {row.liq > 0 ? formatPrice(row.liq) : "—"}
                  </td>
                  <LivePositionPnlCell
                    venue={row.venue}
                    symbol={row.symbol}
                    side={row.side}
                    size={row.size}
                    entry={row.entry}
                    fallbackPnl={row.uPnl}
                    hlNetwork={hlNetwork}
                  />
                  <td className="is-num">
                    <div className="trd-dock-row-actions">
                      {onEditPositionTPSL && (
                        <button
                          type="button"
                          className={`trade-mini-btn ${tpslEditKey === row.key ? "is-selected" : ""}`}
                          data-testid={`pos-tpsl-btn-${row.symbol}`}
                          disabled={tradeBusy}
                          onClick={() => {
                            setTpslEditKey((cur) =>
                              cur === row.key ? null : row.key,
                            );
                            setPartialCloseKey(null);
                          }}
                        >
                          TP/SL
                        </button>
                      )}
                      {tpslEditKey === row.key && onEditPositionTPSL && (
                        <span className="wt-chip-group trd-inline-popover">
                          <input
                            type="number"
                            step="any"
                            placeholder="TP"
                            aria-label={t("Take Profit")}
                            value={tpInput}
                            onChange={(e) => setTpInput(e.target.value)}
                          />
                          <input
                            type="number"
                            step="any"
                            placeholder="SL"
                            aria-label={t("Stop Loss")}
                            value={slInput}
                            onChange={(e) => setSlInput(e.target.value)}
                          />
                          <button
                            type="button"
                            className="trade-mini-btn"
                            onClick={() => {
                              const tp = Number(tpInput) || undefined;
                              const sl = Number(slInput) || undefined;
                              void onEditPositionTPSL({
                                source: row.kind,
                                positionId:
                                  row.kind === "paper" ? row.raw.id : undefined,
                                venue: row.venue,
                                symbol: row.symbol,
                                side: row.side,
                                quantity: row.size,
                                tpPrice: tp,
                                slPrice: sl,
                                leverage: row.leverage,
                                marginMode: row.marginMode,
                              });
                              setTpslEditKey(null);
                              setTpInput("");
                              setSlInput("");
                            }}
                          >
                            {t("Save")}
                          </button>
                        </span>
                      )}

                      {row.kind === "venue" &&
                        row.raw.marginMode === "isolated" &&
                        onUpdateIsolatedMargin && (
                          <>
                            <button
                              type="button"
                              className={`trade-mini-btn ${marginEditSym === row.symbol ? "is-selected" : ""}`}
                              data-testid={`trade-iso-margin-btn-${row.symbol}`}
                              disabled={tradeBusy}
                              onClick={() =>
                                setMarginEditSym((cur) =>
                                  cur === row.symbol ? null : row.symbol,
                                )
                              }
                            >
                              ± Margin
                            </button>
                            {marginEditSym === row.symbol && (
                              <span className="wt-chip-group trd-inline-popover">
                                <input
                                  type="number"
                                  min="1"
                                  step="5"
                                  aria-label={t("Margin delta USD")}
                                  value={marginDeltaInput}
                                  onChange={(e) =>
                                    setMarginDeltaInput(e.target.value)
                                  }
                                />
                                <button
                                  type="button"
                                  className="trade-mini-btn"
                                  onClick={() => {
                                    const d = Math.abs(
                                      Number(marginDeltaInput) || 0,
                                    );
                                    if (d > 0) {
                                      void onUpdateIsolatedMargin(row.raw, d);
                                      setMarginEditSym(null);
                                    }
                                  }}
                                >
                                  +
                                </button>
                                <button
                                  type="button"
                                  className="trade-mini-btn"
                                  onClick={() => {
                                    const d = Math.abs(
                                      Number(marginDeltaInput) || 0,
                                    );
                                    if (d > 0) {
                                      void onUpdateIsolatedMargin(row.raw, -d);
                                      setMarginEditSym(null);
                                    }
                                  }}
                                >
                                  -
                                </button>
                              </span>
                            )}
                          </>
                        )}

                      <button
                        type="button"
                        className={`trade-mini-btn ${partialCloseKey === row.key ? "is-selected" : ""}`}
                        data-testid={`pos-partial-btn-${row.symbol}`}
                        disabled={tradeBusy}
                        onClick={() => {
                          setPartialCloseKey((cur) =>
                            cur === row.key ? null : row.key,
                          );
                          setPartialQtyInput(String(row.size * 0.5));
                          setTpslEditKey(null);
                        }}
                      >
                        % Close
                      </button>
                      {partialCloseKey === row.key && (
                        <span className="wt-chip-group trd-inline-popover">
                          {[25, 50, 75].map((pct) => (
                            <button
                              key={pct}
                              type="button"
                              className="trade-mini-btn"
                              onClick={() => {
                                const q = Number(
                                  ((row.size * pct) / 100).toFixed(6),
                                );
                                setPartialCloseKey(null);
                                if (row.kind === "paper") {
                                  onClosePaperPosition?.(row.raw.id, q);
                                } else {
                                  void onCloseVenuePosition?.(row.raw, q);
                                }
                              }}
                            >
                              {pct}%
                            </button>
                          ))}
                          <input
                            type="number"
                            step="any"
                            min="0"
                            aria-label={t("Partial close quantity")}
                            value={partialQtyInput}
                            onChange={(e) => setPartialQtyInput(e.target.value)}
                          />
                          <button
                            type="button"
                            className="trade-mini-btn"
                            onClick={() => {
                              const q = Number(partialQtyInput) || 0;
                              if (q <= 0) return;
                              setPartialCloseKey(null);
                              if (row.kind === "paper") {
                                onClosePaperPosition?.(row.raw.id, q);
                              } else {
                                void onCloseVenuePosition?.(row.raw, q);
                              }
                            }}
                          >
                            {t("Go")}
                          </button>
                        </span>
                      )}

                      {((row.kind === "paper" && onReversePaperPosition) ||
                        (row.kind === "venue" && onReverseVenuePosition)) && (
                        <button
                          type="button"
                          className={`trade-mini-btn ${
                            reverseConfirmSym === row.key ? "is-selected" : ""
                          }`}
                          disabled={tradeBusy}
                          onClick={() => {
                            if (reverseConfirmSym === row.key) {
                              setReverseConfirmSym(null);
                              if (row.kind === "paper") {
                                onReversePaperPosition?.(row.raw.id);
                              } else {
                                void onReverseVenuePosition?.(row.raw);
                              }
                            } else {
                              setReverseConfirmSym(row.key);
                            }
                          }}
                        >
                          {reverseConfirmSym === row.key
                            ? t("Confirm")
                            : t("Reverse")}
                        </button>
                      )}

                      <button
                        type="button"
                        className="trade-danger-btn"
                        disabled={tradeBusy}
                        onClick={() => {
                          setReverseConfirmSym(null);
                          if (row.kind === "paper") {
                            onClosePaperPosition?.(row.raw.id);
                          } else {
                            void onCloseVenuePosition?.(row.raw);
                          }
                        }}
                      >
                        {t("Close")}
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {tab === "positions" && sortedPositions.length === 0 && (
          <p className="subtle trd-dock-empty">{t("No open positions")}</p>
        )}

        {tab === "orders" && (
          <table className="trd-dock-table">
            <thead>
              <tr>
                <SortHeader col="symbol" label="Symbol" />
                <SortHeader col="side" label="Side" />
                <SortHeader col="type" label="Type" />
                <SortHeader col="price" label="Price" align="right" />
                <SortHeader col="size" label="Qty" align="right" />
                <th>{t("Flags")}</th>
                <th className="is-num">{t("Actions")}</th>
              </tr>
            </thead>
            <tbody>
              {optimisticOrders.map((opt) => (
                <tr
                  key={opt.tempId}
                  className="is-optimistic"
                  data-testid={`optimistic-order-${opt.tempId}`}
                >
                  <td className="mono">
                    <span className="trade-source-pill">
                      {venueDisplayName(opt.venue)}
                    </span>{" "}
                    <strong>{opt.symbol}</strong>
                  </td>
                  <td
                    className={
                      opt.side === "buy" ? "wt-pos mono" : "wt-neg mono"
                    }
                  >
                    {t(opt.side === "buy" ? "Buy" : "Sell")}
                  </td>
                  <td className="mono">{opt.orderType}</td>
                  <td className="is-num mono">
                    {opt.price > 0 ? formatPrice(opt.price) : t("Market")}
                  </td>
                  <td className="is-num mono">{opt.size}</td>
                  <td className="mono subtle">{opt.flags}</td>
                  <td className="is-num">
                    <span className="trade-source-pill mono">
                      {t("Pending")}
                    </span>
                  </td>
                </tr>
              ))}
              {sortedOrders.map((row) => {
                const cancelKey =
                  row.kind === "venue" ? row.raw.orderId : row.raw.id;
                const isCancelling = Boolean(pendingCancelIds?.has(cancelKey));
                const rowVenueLow = row.venue.trim().toLowerCase();
                const rowMatchesActive =
                  rowVenueLow === activeVenue.trim().toLowerCase() &&
                  row.symbol.trim().toUpperCase() ===
                    activeSymbol.trim().toUpperCase();
                const chaseQuote = livePriceStore.getEntry(
                  row.venue,
                  row.symbol,
                  {
                    network:
                      rowVenueLow === "hyperliquid" ? hlNetwork : undefined,
                  },
                );
                // Strictly resolve price for row.symbol — NEVER fall back to activeMarkPrice of another symbol!
                const chaseBbo =
                  row.side === "buy"
                    ? (chaseQuote?.bid && chaseQuote.bid > 0
                        ? chaseQuote.bid
                        : 0) ||
                      (chaseQuote?.price && chaseQuote.price > 0
                        ? chaseQuote.price
                        : 0) ||
                      (rowMatchesActive ? activeMarkPrice : 0)
                    : (chaseQuote?.ask && chaseQuote.ask > 0
                        ? chaseQuote.ask
                        : 0) ||
                      (chaseQuote?.price && chaseQuote.price > 0
                        ? chaseQuote.price
                        : 0) ||
                      (rowMatchesActive ? activeMarkPrice : 0);
                return (
                  <tr key={row.key}>
                    <td className="mono">
                      <span className="trade-source-pill">
                        {venueDisplayName(row.venue)}
                      </span>{" "}
                      <strong>{row.symbol}</strong>
                    </td>
                    <td
                      className={
                        row.side === "buy" ? "wt-pos mono" : "wt-neg mono"
                      }
                    >
                      {t(row.side === "buy" ? "Buy" : "Sell")}
                    </td>
                    <td className="mono">{row.orderType}</td>
                    <td className="is-num mono">
                      {row.price > 0 ? formatPrice(row.price) : t("Market")}
                    </td>
                    <td className="is-num mono">{row.size}</td>
                    <td className="mono subtle">{row.flags}</td>
                    <td className="is-num">
                      <div className="trd-dock-row-actions">
                        {row.kind === "venue" &&
                          selectedVenueAccount &&
                          onModifyVenueOrder && (
                            <>
                              {chaseBbo > 0 && (
                                <button
                                  type="button"
                                  className="trade-mini-btn"
                                  data-testid={`order-chase-btn-${row.raw.orderId}`}
                                  disabled={tradeBusy || isCancelling}
                                  onClick={() => {
                                    const freshQuote = livePriceStore.getEntry(
                                      row.venue,
                                      row.symbol,
                                      {
                                        network:
                                          rowVenueLow === "hyperliquid"
                                            ? hlNetwork
                                            : undefined,
                                      },
                                    );
                                    let bboPx = 0;
                                    if (
                                      row.side === "buy" &&
                                      freshQuote?.bid &&
                                      freshQuote.bid > 0
                                    ) {
                                      bboPx = freshQuote.bid;
                                    } else if (
                                      row.side === "sell" &&
                                      freshQuote?.ask &&
                                      freshQuote.ask > 0
                                    ) {
                                      bboPx = freshQuote.ask;
                                    } else {
                                      const liveMark =
                                        freshQuote?.price || chaseBbo;
                                      const step = liveMark * 0.0001;
                                      bboPx =
                                        row.side === "buy"
                                          ? Math.max(step, liveMark - step)
                                          : liveMark + step;
                                    }
                                    const px = Number(bboPx.toPrecision(5));
                                    if (px > 0 && row.size > 0) {
                                      void onModifyVenueOrder(
                                        row.raw,
                                        px,
                                        row.size,
                                      );
                                    }
                                  }}
                                >
                                  Chase
                                </button>
                              )}
                              <button
                                type="button"
                                className={`trade-mini-btn ${orderEditId === row.raw.orderId ? "is-selected" : ""}`}
                                data-testid={`order-modify-btn-${row.raw.orderId}`}
                                disabled={tradeBusy || isCancelling}
                                onClick={() => {
                                  setOrderEditId((cur) =>
                                    cur === row.raw.orderId
                                      ? null
                                      : row.raw.orderId,
                                  );
                                  setOrderEditPrice(String(row.raw.price));
                                  setOrderEditQty(String(row.raw.quantity));
                                }}
                              >
                                {t("Modify")}
                              </button>
                              {orderEditId === row.raw.orderId && (
                                <span className="wt-chip-group trd-inline-popover">
                                  <input
                                    type="number"
                                    step="any"
                                    aria-label={t("Modify price")}
                                    value={orderEditPrice}
                                    onChange={(e) =>
                                      setOrderEditPrice(e.target.value)
                                    }
                                  />
                                  <input
                                    type="number"
                                    step="any"
                                    aria-label={t("Modify quantity")}
                                    value={orderEditQty}
                                    onChange={(e) =>
                                      setOrderEditQty(e.target.value)
                                    }
                                  />
                                  <button
                                    type="button"
                                    className="trade-mini-btn"
                                    onClick={() => {
                                      const px = Number(orderEditPrice) || 0;
                                      const sz = Number(orderEditQty) || 0;
                                      if (px > 0 && sz > 0) {
                                        setOrderEditId(null);
                                        void onModifyVenueOrder(
                                          row.raw,
                                          px,
                                          sz,
                                        );
                                      }
                                    }}
                                  >
                                    {t("Save")}
                                  </button>
                                </span>
                              )}
                            </>
                          )}
                        <button
                          type="button"
                          className="trade-mini-btn"
                          disabled={isCancelling}
                          onClick={() => {
                            if (row.kind === "venue" && selectedVenueAccount) {
                              onCancelVenueOrder?.(
                                selectedVenueAccount.id,
                                row.raw.orderId,
                                row.raw.symbol,
                              );
                            } else if (row.kind === "paper") {
                              onCancelTrade(row.raw.id);
                            }
                          }}
                        >
                          {isCancelling ? t("Cancelling…") : t("Cancel")}
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
        {tab === "orders" &&
          sortedOrders.length === 0 &&
          optimisticOrders.length === 0 && (
            <p className="subtle trd-dock-empty">{t("No active orders")}</p>
          )}

        {tab === "triggers" && (
          <table className="trd-dock-table">
            <thead>
              <tr>
                <th>{t("Venue")}</th>
                <th>{t("Symbol")}</th>
                <th>{t("Kind")}</th>
                <th className="is-num">{t("Trigger Px")}</th>
                <th className="is-num">{t("Size")}</th>
                <th>{t("Status")}</th>
                <th className="is-num">{t("Actions")}</th>
              </tr>
            </thead>
            <tbody>
              {hlTriggerOrders.map((vo) => (
                <tr key={`hlt-${vo.orderId}`}>
                  <td className="mono">Hyperliquid</td>
                  <td className="mono">
                    <strong>{vo.symbol}</strong>
                  </td>
                  <td className="mono">
                    {vo.isPositionTpsl ? t("Pos TP/SL") : vo.orderType}
                  </td>
                  <td className="is-num mono">
                    {vo.triggerPrice && vo.triggerPrice > 0
                      ? formatPrice(vo.triggerPrice)
                      : formatPrice(vo.price)}
                  </td>
                  <td className="is-num mono">{vo.quantity}</td>
                  <td className="mono subtle">
                    {vo.triggerCondition || "open"}
                  </td>
                  <td className="is-num">
                    {selectedVenueAccount && onCancelVenueOrder && (
                      <button
                        type="button"
                        className="trade-mini-btn"
                        disabled={tradeBusy}
                        onClick={() =>
                          onCancelVenueOrder(
                            selectedVenueAccount.id,
                            vo.orderId,
                            vo.symbol,
                          )
                        }
                      >
                        {t("Cancel")}
                      </button>
                    )}
                  </td>
                </tr>
              ))}
              {triggerPlans.map((pl) => (
                <tr key={`pt-${pl.id}`}>
                  <td className="mono">{venueDisplayName(pl.venue)}</td>
                  <td className="mono">
                    <strong>{pl.symbol}</strong>
                  </td>
                  <td className="mono">
                    {t(strategyDisplayName(pl.strategy))}
                  </td>
                  <td className="is-num mono">
                    {pl.triggerPrice
                      ? formatPrice(pl.triggerPrice)
                      : pl.stopPrice
                        ? formatPrice(pl.stopPrice)
                        : "—"}
                  </td>
                  <td className="is-num mono">{pl.quantity}</td>
                  <td className="mono subtle">{pl.status}</td>
                  <td className="is-num">
                    <button
                      type="button"
                      className="trade-mini-btn"
                      disabled={tradeBusy}
                      onClick={() => onCancelTrade(pl.id)}
                    >
                      {t("Cancel")}
                    </button>
                  </td>
                </tr>
              ))}
              {solanaTriggers.map((tr) => {
                const isOpen =
                  tr.status === "active" ||
                  tr.status === "waiting_entry" ||
                  tr.status === "armed_exit" ||
                  tr.status === "paused";
                const isOnChain =
                  tr.engine === "onchain_jupiter_v1" ||
                  tr.engine === "onchain_jupiter_recurring";
                const cadenceText =
                  (tr.kind === "dca" || tr.kind === "twap") &&
                  tr.intervalSeconds &&
                  tr.intervalSeconds > 0
                    ? ` · ${tr.intervalSeconds >= 3600 ? `${(tr.intervalSeconds / 3600).toFixed(1).replace(/\.0$/, "")}h` : tr.intervalSeconds >= 60 ? `${Math.round(tr.intervalSeconds / 60)}m` : `${tr.intervalSeconds}s`}${tr.nextRunAt && tr.nextRunAt > 0 ? ` (${t("Next")} ${formatShortTime(tr.nextRunAt)})` : ""}`
                    : "";
                const triggerSummary =
                  tr.kind === "limit"
                    ? tr.targetMode === "market_cap_usd"
                      ? `MCap ${formatCurrencyUSD(tr.targetMarketCapUsd || 0)}`
                      : formatPrice(tr.targetPriceUsd || 0)
                    : tr.kind === "trailing_stop"
                      ? `${((tr.trailBps || 0) / 100).toFixed(1)}%`
                      : tr.kind === "oco" || tr.kind === "otoco"
                        ? `${formatPrice(tr.takeProfitPriceUsd || 0)} / ${formatPrice(tr.stopLossPriceUsd || 0)}`
                        : `${tr.executedSlices || 0}/${tr.totalSlices || 0}${cadenceText}`;
                const clusterQ =
                  solanaBalance?.cluster === "devnet" ? "?cluster=devnet" : "";
                const solscanHref = tr.lastTxSignature
                  ? `https://solscan.io/tx/${encodeURIComponent(tr.lastTxSignature)}${clusterQ}`
                  : tr.onchainOrderPubkey
                    ? `https://solscan.io/account/${encodeURIComponent(tr.onchainOrderPubkey)}${clusterQ}`
                    : "";
                return (
                  <tr
                    key={`solt-${tr.id}`}
                    data-testid={`sol-trigger-row-${tr.id}`}
                  >
                    <td className="mono">
                      <span>Solana</span>{" "}
                      <span
                        className="trade-source-pill"
                        data-testid={`sol-trigger-engine-${tr.id}`}
                      >
                        {isOnChain ? t("On-Chain") : t("Local")}
                      </span>
                    </td>
                    <td className="mono">
                      <strong>
                        {tr.inputSymbol} → {tr.outputSymbol}
                      </strong>
                    </td>
                    <td className="mono">{tr.kind.toUpperCase()}</td>
                    <td className="is-num mono">{triggerSummary}</td>
                    <td className="is-num mono">{tr.amountHuman}</td>
                    <td className="mono subtle">
                      <span>{tr.status}</span>
                      {solscanHref && (
                        <>
                          {" · "}
                          <a
                            href={solscanHref}
                            target="_blank"
                            rel="noreferrer"
                            className="trd-link-btn mono"
                            data-testid={`sol-trigger-solscan-${tr.id}`}
                          >
                            Solscan
                          </a>
                        </>
                      )}
                    </td>
                    <td className="is-num">
                      <div className="trd-dock-row-actions">
                        {isOpen &&
                          tr.engine === "local_sovereign" &&
                          onToggleSolanaTrigger && (
                            <button
                              type="button"
                              className="trade-mini-btn"
                              disabled={tradeBusy}
                              onClick={() =>
                                onToggleSolanaTrigger(
                                  tr.id,
                                  tr.status === "paused" ? "active" : "paused",
                                )
                              }
                            >
                              {tr.status === "paused"
                                ? t("Resume")
                                : t("Pause")}
                            </button>
                          )}
                        {isOpen && onCancelSolanaTrigger && (
                          <button
                            type="button"
                            className="trade-mini-btn"
                            disabled={tradeBusy}
                            onClick={() => onCancelSolanaTrigger(tr.id)}
                          >
                            {t("Cancel")}
                          </button>
                        )}
                        {!isOpen && onDeleteSolanaTrigger && (
                          <button
                            type="button"
                            className="trade-mini-btn"
                            disabled={tradeBusy}
                            onClick={() => onDeleteSolanaTrigger(tr.id)}
                          >
                            {t("Remove")}
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
        {tab === "triggers" &&
          hlTriggerOrders.length === 0 &&
          triggerPlans.length === 0 &&
          solanaTriggers.length === 0 && (
            <p className="subtle trd-dock-empty">{t("No active triggers")}</p>
          )}

        {tab === "twap" && (
          <table className="trd-dock-table">
            <thead>
              <tr>
                <th>{t("Symbol")}</th>
                <th>{t("Side")}</th>
                <th className="is-num">{t("Size")}</th>
                <th className="is-num">{t("Price")}</th>
                <th className="is-num">{t("Fee")}</th>
                <th>{t("TWAP ID")}</th>
                <th>{t("Time")}</th>
                <th className="is-num">{t("Actions")}</th>
              </tr>
            </thead>
            <tbody>
              {venueTwapStates.map((ts) => {
                const isBuy =
                  ts.side === "B" || ts.side.toLowerCase() === "buy";
                const tot = Number(ts.size) || 0;
                const done = Number(ts.executedSize) || 0;
                const pct = tot > 0 ? Math.min(100, (done / tot) * 100) : 0;
                return (
                  <tr
                    key={`hl-active-twap-${ts.twapId}`}
                    data-testid={`hl-active-twap-${ts.twapId}`}
                  >
                    <td className="mono">
                      <strong>{ts.coin}</strong>{" "}
                      <span className="trade-source-pill">{t("Running")}</span>
                    </td>
                    <td className={isBuy ? "wt-pos mono" : "wt-neg mono"}>
                      {isBuy ? t("Buy") : t("Sell")}
                    </td>
                    <td className="is-num mono">
                      {`${ts.executedSize || "0"} / ${ts.size} (${pct.toFixed(0)}%)`}
                    </td>
                    <td className="is-num mono subtle">{`${ts.minutes}m`}</td>
                    <td className="is-num mono subtle">
                      {ts.randomize ? t("Rand") : "—"}
                    </td>
                    <td className="mono subtle">#{ts.twapId}</td>
                    <td className="mono subtle">
                      {formatShortTime(ts.timestamp)}
                    </td>
                    <td className="is-num">
                      {onCancelTwapOrder && (
                        <button
                          type="button"
                          className="trade-mini-btn"
                          data-testid={`hl-cancel-twap-btn-${ts.twapId}`}
                          disabled={tradeBusy}
                          onClick={() =>
                            void onCancelTwapOrder(ts.twapId, ts.coin)
                          }
                        >
                          {t("Cancel")}
                        </button>
                      )}
                    </td>
                  </tr>
                );
              })}
              {activeTwapPlans.map((pl) => (
                <tr key={`ptwap-${pl.id}`}>
                  <td className="mono">
                    <strong>{pl.symbol}</strong>
                  </td>
                  <td
                    className={
                      pl.side === "buy" ? "wt-pos mono" : "wt-neg mono"
                    }
                  >
                    {t(pl.side === "buy" ? "Buy" : "Sell")}
                  </td>
                  <td className="is-num mono">{pl.quantity}</td>
                  <td className="is-num mono">—</td>
                  <td className="is-num mono">—</td>
                  <td className="mono subtle">{pl.id.slice(0, 10)}</td>
                  <td className="mono subtle">{pl.status}</td>
                  <td className="is-num">
                    <button
                      type="button"
                      className="trade-mini-btn"
                      disabled={tradeBusy}
                      onClick={() => onCancelTrade(pl.id)}
                    >
                      {t("Cancel")}
                    </button>
                  </td>
                </tr>
              ))}
              {venueTwapFills.map((tf, idx) => (
                <tr key={`htwap-${tf.twapId}-${tf.fill.time}-${idx}`}>
                  <td className="mono">
                    <strong>{tf.fill.coin}</strong>
                  </td>
                  <td
                    className={
                      tf.fill.side === "B" || tf.fill.side === "buy"
                        ? "wt-pos mono"
                        : "wt-neg mono"
                    }
                  >
                    {tf.fill.side}
                  </td>
                  <td className="is-num mono">{tf.fill.sz}</td>
                  <td className="is-num mono">
                    {formatPrice(Number(tf.fill.px) || 0)}
                  </td>
                  <td className="is-num mono subtle">{tf.fill.fee}</td>
                  <td className="mono subtle">#{tf.twapId}</td>
                  <td className="mono subtle">
                    {formatShortTime(tf.fill.time)}
                  </td>
                  <td className="is-num">
                    {onCancelTwapOrder && (
                      <button
                        type="button"
                        className="trade-mini-btn"
                        disabled={tradeBusy}
                        onClick={() =>
                          void onCancelTwapOrder(tf.twapId, tf.fill.coin)
                        }
                      >
                        {t("Cancel")}
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {tab === "twap" &&
          venueTwapStates.length === 0 &&
          activeTwapPlans.length === 0 &&
          venueTwapFills.length === 0 && (
            <p className="subtle trd-dock-empty">{t("No TWAP activity")}</p>
          )}

        {tab === "balances" && (
          <div data-testid="trade-solana-dock">
            <table className="trd-dock-table">
              <thead>
                <tr>
                  <th>{t("Asset")}</th>
                  <th>{t("Venue")}</th>
                  <th className="is-num">{t("Total")}</th>
                  <th className="is-num">{t("Value / Cost")}</th>
                  <th className="is-num">{t("uPnL")}</th>
                  <th className="is-num">{t("Actions")}</th>
                </tr>
              </thead>
              <tbody>
                {paperAccount && (
                  <tr key="bal-paper-usd">
                    <td className="mono">
                      <strong>USDC</strong>
                    </td>
                    <td className="mono">{t("Paper")}</td>
                    <td className="is-num mono">
                      {formatCurrencyUSD(paperAccount.freeMarginUsd)}
                    </td>
                    <td className="is-num mono">
                      {formatCurrencyUSD(paperAccount.equityUsd)}
                    </td>
                    <td
                      className={`is-num mono ${
                        paperAccount.unrealizedPnlUsd >= 0 ? "wt-pos" : "wt-neg"
                      }`}
                    >
                      {formatCurrencyUSD(paperAccount.unrealizedPnlUsd)}
                    </td>
                    <td className="is-num subtle">—</td>
                  </tr>
                )}

                {paperSpotBalances.map((psb) => (
                  <tr
                    key={`paper-spot-${psb.venue}-${psb.symbol}`}
                    data-testid={`paper-spot-balance-${psb.symbol}`}
                  >
                    <td className="mono">
                      <strong>{psb.asset || psb.symbol}</strong>
                    </td>
                    <td className="mono">{`${t("Paper Spot")} · ${venueDisplayName(psb.venue)}`}</td>
                    <td className="is-num mono">
                      {psb.quantity.toFixed(6).replace(/\.?0+$/, "")}
                    </td>
                    <td className="is-num mono">
                      {`${formatCurrencyUSD(psb.marketValueUsd)} / ${formatCurrencyUSD(psb.costBasisUsd)}`}
                    </td>
                    <td
                      className={`is-num mono ${psb.unrealizedPnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
                    >
                      {formatCurrencyUSD(psb.unrealizedPnlUsd)}
                    </td>
                    <td className="is-num">
                      {onClosePaperPosition && (
                        <button
                          type="button"
                          className="trade-mini-btn"
                          disabled={tradeBusy}
                          onClick={() => onClosePaperPosition(psb.symbol)}
                        >
                          {t("Sell 100%")}
                        </button>
                      )}
                    </td>
                  </tr>
                ))}

                {selectedVenueAccount?.accountType === "hyperliquid_api" && (
                  <tr
                    key="hl-perp-usdc-balance"
                    data-testid="hl-perp-usdc-balance"
                  >
                    <td className="mono">
                      <strong>USDC</strong>
                    </td>
                    <td className="mono">
                      {selectedVenueAccount.network === "testnet"
                        ? "HL Perp (Testnet)"
                        : "HL Perp"}
                    </td>
                    <td className="is-num mono">
                      {formatCurrencyUSD(
                        selectedVenueAccount.accountValueUsd ?? 0,
                      )}
                    </td>
                    <td className="is-num mono subtle">
                      {`${t("Avail")} ${formatCurrencyUSD(selectedVenueAccount.withdrawableUsd ?? 0)}`}
                    </td>
                    <td className="is-num mono subtle">
                      {`${t("Margin")} ${formatCurrencyUSD(selectedVenueAccount.marginUsedUsd ?? 0)}`}
                    </td>
                    <td className="is-num">
                      {onOpenHlFunding && (
                        <div className="trd-dock-row-actions">
                          <button
                            type="button"
                            className="trade-mini-btn"
                            data-testid="dock-hl-transfer-btn"
                            onClick={() => onOpenHlFunding("transfer")}
                          >
                            {t("Transfer")}
                          </button>
                          <button
                            type="button"
                            className="trade-mini-btn"
                            data-testid="dock-hl-fund-btn"
                            onClick={() => onOpenHlFunding("deposit")}
                          >
                            {t("Deposit / Withdraw")}
                          </button>
                        </div>
                      )}
                    </td>
                  </tr>
                )}

                {spotBalances.map((sb) => (
                  <tr
                    key={`hl-spot-${sb.coin}`}
                    data-testid={`hl-spot-balance-${sb.coin}`}
                  >
                    <td className="mono">
                      <strong>{sb.coin}</strong>
                    </td>
                    <td className="mono">HL Spot</td>
                    <td className="is-num mono">{sb.total}</td>
                    <td className="is-num mono subtle">
                      {Number(sb.hold || "0") > 0
                        ? `${t("Hold")} ${sb.hold}`
                        : "—"}
                    </td>
                    <td className="is-num subtle">—</td>
                    <td className="is-num subtle">—</td>
                  </tr>
                ))}

                {solanaBalance &&
                  (() => {
                    const solMint =
                      "So11111111111111111111111111111111111111112";
                    const solPnl = solanaPnL?.byMint?.[solMint];
                    return (
                      <tr key="bal-sol-native">
                        <td className="mono">
                          <span className="wt-tok-left">
                            <TokenAvatar
                              mint={solMint}
                              symbol="SOL"
                              logoUri="/wen/sol-icon.svg"
                              size={20}
                            />
                            <strong>SOL</strong>
                          </span>
                        </td>
                        <td className="mono">Solana</td>
                        <td className="is-num mono">{solanaBalance.sol}</td>
                        <td className="is-num mono">
                          {solanaBalance.solValueUsd
                            ? formatUsdValue(solanaBalance.solValueUsd)
                            : "—"}
                        </td>
                        <td
                          className={`is-num mono ${
                            solPnl && solPnl.unrealizedPnlUsd >= 0
                              ? "wt-pos"
                              : "wt-neg"
                          }`}
                        >
                          {solPnl && solPnl.avgEntryUsd > 0 ? (
                            <span data-testid={`sol-pnl-${solMint}`}>
                              {formatCurrencyUSD(solPnl.unrealizedPnlUsd)}
                            </span>
                          ) : (
                            "—"
                          )}
                        </td>
                        <td className="is-num subtle">—</td>
                      </tr>
                    );
                  })()}

                {(solanaBalance?.tokens ?? []).map((tok) => {
                  const pnlRow = solanaPnL?.byMint?.[tok.mint];
                  const sellable = Number(tok.amountHuman || "0") > 0;
                  return (
                    <tr
                      key={`bal-sol-${tok.mint}`}
                      data-testid={`sol-holding-row-${tok.mint}`}
                    >
                      <td className="mono">
                        <span className="wt-tok-left">
                          <TokenAvatar
                            mint={tok.mint}
                            symbol={tok.symbol || tok.mint.slice(0, 4)}
                            logoUri={tok.logoUri}
                            size={20}
                          />
                          {onSelectSolanaChartToken ? (
                            <button
                              type="button"
                              className="trd-link-btn mono"
                              onClick={() =>
                                onSelectSolanaChartToken(tok.mint, tok.symbol)
                              }
                            >
                              {tok.symbol || tok.mint.slice(0, 6)}
                            </button>
                          ) : (
                            <strong>
                              {tok.symbol || tok.mint.slice(0, 6)}
                            </strong>
                          )}
                        </span>
                      </td>
                      <td className="mono">Solana</td>
                      <td className="is-num mono">{tok.amountHuman}</td>
                      <td className="is-num mono">
                        <div>
                          {tok.valueUsd ? formatUsdValue(tok.valueUsd) : "—"}
                        </div>
                        {pnlRow && pnlRow.avgEntryUsd > 0 && (
                          <div
                            className="subtle"
                            style={{ fontSize: 10 }}
                            data-testid={`sol-cost-basis-${tok.mint}`}
                          >
                            {`${t("Avg")} ${formatPrice(pnlRow.avgEntryUsd)} · ${t("Cost")} ${formatCurrencyUSD(pnlRow.costBasisUsd)}`}
                          </div>
                        )}
                      </td>
                      <td className="is-num mono">
                        {pnlRow && pnlRow.avgEntryUsd > 0 ? (
                          <span
                            className={
                              pnlRow.unrealizedPnlUsd >= 0 ? "wt-pos" : "wt-neg"
                            }
                            data-testid={`sol-pnl-${tok.mint}`}
                          >
                            {`${pnlRow.unrealizedPnlUsd >= 0 ? "+" : "-"}$${Math.abs(pnlRow.unrealizedPnlUsd).toFixed(2)} (${pnlRow.unrealizedPnlPct >= 0 ? "+" : ""}${pnlRow.unrealizedPnlPct.toFixed(1)}%)`}
                          </span>
                        ) : (
                          "—"
                        )}
                      </td>
                      <td className="is-num">
                        {sellable &&
                          (onInstantSellSolanaToken ||
                            onQuickSellSolanaToken) && (
                            <div className="trd-dock-row-actions">
                              {[25, 50, 100].map((pct) => (
                                <button
                                  key={pct}
                                  type="button"
                                  className="trade-mini-btn"
                                  data-testid={`sol-holding-sell-${pct}-${tok.mint}`}
                                  disabled={tradeBusy}
                                  onClick={() => {
                                    if (onQuickSellSolanaToken) {
                                      onQuickSellSolanaToken(tok.mint, pct);
                                    } else {
                                      void onInstantSellSolanaToken?.(
                                        tok.mint,
                                        pct,
                                      );
                                    }
                                  }}
                                >
                                  {`${t("Sell")} ${pct}%`}
                                </button>
                              ))}
                              {onInstantSellSolanaToken && (
                                <button
                                  type="button"
                                  className="trade-danger-btn"
                                  data-testid={`sol-holding-instant-sell-${tok.mint}`}
                                  disabled={tradeBusy}
                                  aria-label={t("Sell 100%")}
                                  title={t("Sell 100%")}
                                  onClick={() =>
                                    void onInstantSellSolanaToken(tok.mint, 100)
                                  }
                                >
                                  <Zap size={11} aria-hidden="true" />
                                </button>
                              )}
                            </div>
                          )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
            {balancesCount === 0 && (
              <p className="subtle trd-dock-empty">{t("No balances loaded")}</p>
            )}
          </div>
        )}

        {tab === "fills" && (
          <table className="trd-dock-table">
            <thead>
              <tr>
                <SortHeader col="time" label="Time" />
                <th>{t("Venue")}</th>
                <SortHeader col="symbol" label="Symbol" />
                <th>{t("Side")}</th>
                <SortHeader col="price" label="Price" align="right" />
                <SortHeader col="size" label="Size" align="right" />
                <SortHeader col="fee" label="Fee" align="right" />
                <SortHeader col="pnl" label="PnL" align="right" />
              </tr>
            </thead>
            <tbody>
              {sortedFills.map((f) => (
                <tr key={f.key}>
                  <td className="mono subtle">{formatShortTime(f.time)}</td>
                  <td className="mono">
                    {f.venueLabel}
                    {f.txHref && (
                      <>
                        {" · "}
                        <a
                          href={f.txHref}
                          target="_blank"
                          rel="noreferrer"
                          className="trd-link-btn mono"
                        >
                          Solscan
                        </a>
                      </>
                    )}
                  </td>
                  <td className="mono">
                    <strong>{f.symbol}</strong>
                  </td>
                  <td className="mono">{f.dir}</td>
                  <td className="is-num mono">
                    {f.price > 0 ? formatPrice(f.price) : "—"}
                  </td>
                  <td className="is-num mono">{f.sizeLabel ?? f.size}</td>
                  <td className="is-num mono subtle">
                    {formatCurrencyUSD(f.feeUsd)}
                  </td>
                  <td
                    className={`is-num mono ${f.pnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
                  >
                    {formatCurrencyUSD(f.pnlUsd)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {tab === "fills" && sortedFills.length === 0 && (
          <p className="subtle trd-dock-empty">{t("No recent fills")}</p>
        )}

        {tab === "funding" && (
          <table className="trd-dock-table">
            <thead>
              <tr>
                <SortHeader col="time" label="Time" />
                <SortHeader col="symbol" label="Symbol" />
                <SortHeader col="size" label="Position" align="right" />
                <SortHeader col="rate" label="Rate" align="right" />
                <SortHeader col="payment" label="Payment" align="right" />
              </tr>
            </thead>
            <tbody>
              {sortedFunding.map((fn) => (
                <tr key={fn.key}>
                  <td className="mono subtle">{formatShortTime(fn.time)}</td>
                  <td className="mono">
                    <strong>{fn.coin}</strong>
                  </td>
                  <td className="is-num mono">{fn.szi}</td>
                  <td className="is-num mono">{fn.ratePct.toFixed(4)}%</td>
                  <td
                    className={`is-num mono ${fn.payment >= 0 ? "wt-pos" : "wt-neg"}`}
                  >
                    {formatCurrencyUSD(fn.payment)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {tab === "funding" && sortedFunding.length === 0 && (
          <p className="subtle trd-dock-empty">{t("No funding payments")}</p>
        )}
      </div>
    </div>
  );
}

function useMemoFillRows(
  venueFills: readonly VenueUserFill[],
  paperFills: readonly TradePaperFill[],
  solanaFills: ReadonlyArray<{
    id: string;
    time: number;
    symbol: string;
    side: string;
    amountHuman: string;
    priceUsd?: number;
    feeUsd?: number;
    status: string;
    txSignature?: string;
  }>,
  sortCol: string,
  sortDir: SortDir,
) {
  const rows: Array<{
    key: string;
    time: number;
    venueLabel: string;
    symbol: string;
    dir: string;
    price: number;
    size: number;
    sizeLabel?: string;
    feeUsd: number;
    pnlUsd: number;
    txHref?: string;
  }> = [
    ...venueFills.map((f, idx) => ({
      key: `hf-${f.time}-${f.coin}-${idx}`,
      time: f.time,
      venueLabel: "Hyperliquid",
      symbol: f.coin,
      dir: f.dir || f.side,
      price: Number(f.px) || 0,
      size: Number(f.sz) || 0,
      feeUsd: Number(f.fee) || 0,
      pnlUsd: Number(f.closedPnl) || 0,
    })),
    ...paperFills.map((pf) => ({
      key: `pf-${pf.id}`,
      time: pf.createdAt,
      venueLabel: `Paper · ${venueDisplayName(pf.venue)}`,
      symbol: pf.symbol,
      dir: pf.side.toUpperCase(),
      price: pf.price,
      size: pf.quantity,
      feeUsd: pf.feeUsd,
      pnlUsd: pf.realizedPnlUsd,
    })),
    ...solanaFills.map((sf) => ({
      key: `sf-${sf.id}`,
      time: sf.time,
      venueLabel: `Solana (${sf.status})`,
      symbol: sf.symbol,
      dir: sf.side,
      price: sf.priceUsd ?? 0,
      size: Number(sf.amountHuman) || 0,
      sizeLabel: sf.amountHuman,
      feeUsd: sf.feeUsd ?? 0,
      pnlUsd: 0,
      txHref: sf.txSignature
        ? `https://solscan.io/tx/${encodeURIComponent(sf.txSignature)}`
        : undefined,
    })),
  ];
  if (sortCol === "default") {
    return sortDockRows(rows, (r) => r.time, "desc");
  }
  return sortDockRows(
    rows,
    (r) => {
      if (sortCol === "symbol") return r.symbol;
      if (sortCol === "price") return r.price;
      if (sortCol === "size") return r.size;
      if (sortCol === "fee") return r.feeUsd;
      if (sortCol === "pnl") return r.pnlUsd;
      return r.time;
    },
    sortDir,
  );
}
