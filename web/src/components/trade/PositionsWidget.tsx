import { memo, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowUpDown,
  ChevronDown,
  Download,
  RefreshCw,
  Zap,
} from "../../icons";
import { useUI } from "../../ui-preferences";
import { formatCurrencyUSD, formatPrice } from "../../quantlab-desk";
import { venueDisplayName, type Instrument } from "../../market-data";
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
  VenueHistoricalOrder,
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
import { canSnapToBreakeven } from "./trader-edge-helpers";

export type BottomDockTab =
  | "positions"
  | "orders"
  | "triggers"
  | "twap"
  | "balances"
  | "history"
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
    ot.includes("take-profit") ||
    ot.includes("take_profit") ||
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

function formatSizeWithDecimals(qty: number, szDecimals?: number): string {
  if (!Number.isFinite(qty)) return "0";
  const dec =
    typeof szDecimals === "number" && szDecimals >= 0
      ? Math.min(8, Math.floor(szDecimals))
      : qty >= 100
        ? 2
        : qty >= 1
          ? 4
          : 6;
  return qty.toFixed(dec).replace(/\.?0+$/, "") || "0";
}

function escapeCsvField(val: string | number | null | undefined): string {
  const s = val == null ? "" : String(val);
  if (/[",\n\r]/.test(s)) return `"${s.replace(/"/g, '""')}"`;
  return s;
}

function downloadDockCsv(
  filename: string,
  headers: readonly string[],
  rows: ReadonlyArray<ReadonlyArray<string | number | null | undefined>>,
): void {
  const lines = [
    headers.map(escapeCsvField).join(","),
    ...rows.map((r) => r.map(escapeCsvField).join(",")),
  ];
  const blob = new Blob([lines.join("\n") + "\n"], {
    type: "text/csv;charset=utf-8",
  });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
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
  const venueLow = venue.trim().toLowerCase();
  const quote = useLivePrice(venue, symbol, {
    network:
      venueLow === "hyperliquid" || venueLow === "lighter"
        ? hlNetwork
        : undefined,
  });
  const mark = quote?.price ?? fallbackMark;
  return <td className="is-num mono">{mark > 0 ? formatPrice(mark) : "—"}</td>;
});

const LivePositionBeButton = memo(function LivePositionBeButton({
  venue,
  symbol,
  side,
  entry,
  fallbackMark,
  slPrice,
  hlNetwork,
  busy,
  title,
  onClick,
}: {
  venue: string;
  symbol: string;
  side: "buy" | "sell";
  entry: number;
  fallbackMark: number;
  slPrice?: number;
  hlNetwork: "mainnet" | "testnet";
  busy: boolean;
  title: string;
  onClick: () => void;
}) {
  const venueLow = venue.trim().toLowerCase();
  const quote = useLivePrice(venue, symbol, {
    network:
      venueLow === "hyperliquid" || venueLow === "lighter"
        ? hlNetwork
        : undefined,
  });
  const liveMark = quote?.price && quote.price > 0 ? quote.price : fallbackMark;
  const eligible = canSnapToBreakeven(entry, slPrice, {
    side,
    markPrice: liveMark,
  });
  return (
    <button
      type="button"
      className="trade-mini-btn"
      data-testid={`pos-be-btn-${symbol}`}
      title={title}
      disabled={busy || !eligible}
      onClick={onClick}
    >
      BE
    </button>
  );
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
  const venueLow = venue.trim().toLowerCase();
  const quote = useLivePrice(venue, symbol, {
    network:
      venueLow === "hyperliquid" || venueLow === "lighter"
        ? hlNetwork
        : undefined,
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

const LivePositionRoeCell = memo(function LivePositionRoeCell({
  venue,
  symbol,
  side,
  size,
  entry,
  marginUsed,
  fallbackPnl,
  fallbackRoePct,
  hlNetwork,
}: {
  venue: string;
  symbol: string;
  side: "buy" | "sell";
  size: number;
  entry: number;
  marginUsed: number;
  fallbackPnl: number;
  fallbackRoePct?: number;
  hlNetwork: "mainnet" | "testnet";
}) {
  const venueLow = venue.trim().toLowerCase();
  const quote = useLivePrice(venue, symbol, {
    network:
      venueLow === "hyperliquid" || venueLow === "lighter"
        ? hlNetwork
        : undefined,
  });
  const uPnl =
    quote?.price && entry > 0 && size > 0
      ? (side === "buy" ? quote.price - entry : entry - quote.price) * size
      : fallbackPnl;
  const roePct =
    marginUsed > 0
      ? (uPnl / marginUsed) * 100
      : typeof fallbackRoePct === "number" && Number.isFinite(fallbackRoePct)
        ? fallbackRoePct
        : 0;
  return (
    <td className={`is-num mono ${roePct >= 0 ? "wt-pos" : "wt-neg"}`}>
      {`${roePct >= 0 ? "+" : ""}${roePct.toFixed(1)}%`}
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
  hlInstruments = [],
  optimisticOrders = [],
  pendingCancelIds,
  venuePositions = [],
  venueOrders = [],
  venueOrderHistory = [],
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
  onReconcileSolanaTriggers,
  onQuickSellSolanaToken,
  onInstantSellSolanaToken,
  onSelectSolanaChartToken,
  onClosePaperPosition,
  onReversePaperPosition,
  onCloseVenuePosition,
  onReverseVenuePosition,
  onLimitPartialClose,
  onSelectSymbol,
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
    mint?: string;
    side: string;
    amountHuman: string;
    priceUsd?: number;
    feeUsd?: number;
    status: string;
    txSignature?: string;
  }>;
  selectedVenueAccount?: VenueAccountPublic | null;
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: readonly Instrument[];
  optimisticOrders?: OptimisticTradeOrder[];
  pendingCancelIds?: ReadonlySet<string>;
  venuePositions?: VenuePosition[];
  venueOrders?: VenueOpenOrder[];
  venueOrderHistory?: VenueHistoricalOrder[];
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
  onReconcileSolanaTriggers?: () => Promise<void> | void;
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
  onSelectSymbol?: (venue: string, symbol: string) => void;
}) {
  const { t } = useUI();
  const [tab, setTab] = useState<BottomDockTab>("positions");
  const savedPerpTabRef = useRef<BottomDockTab>("positions");
  const prevPureSolanaRef = useRef(false);
  const [sortCol, setSortCol] = useState<string>("default");
  const [sortDir, setSortDir] = useState<SortDir>("desc");

  const [reverseConfirmSym, setReverseConfirmSym] = useState<string | null>(
    null,
  );
  const [marginEditSym, setMarginEditSym] = useState<string | null>(null);
  const [marginDeltaInput, setMarginDeltaInput] = useState("25");
  const [partialCloseKey, setPartialCloseKey] = useState<string | null>(null);
  const [partialQtyInput, setPartialQtyInput] = useState("");
  const [partialLimitInput, setPartialLimitInput] = useState("");
  const [tpslEditKey, setTpslEditKey] = useState<string | null>(null);
  const [tpInput, setTpInput] = useState("");
  const [slInput, setSlInput] = useState("");
  const [tpslNotice, setTpslNotice] = useState("");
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
  const [confirmCancelAllTriggers, setConfirmCancelAllTriggers] =
    useState(false);
  const dockRootRef = useRef<HTMLDivElement | null>(null);
  const dockTabsMenuRef = useRef<HTMLDivElement | null>(null);
  const [narrowDockTabs, setNarrowDockTabs] = useState(false);
  const [dockTabsMenuOpen, setDockTabsMenuOpen] = useState(false);

  useEffect(() => {
    const el = dockRootRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const sync = (w: number) => {
      const desktop =
        typeof window === "undefined" ? true : window.innerWidth > 768;
      const isNarrow = desktop && w > 0 && w < 480;
      setNarrowDockTabs((prev) => (prev === isNarrow ? prev : isNarrow));
      if (!isNarrow) setDockTabsMenuOpen(false);
    };
    sync(el.getBoundingClientRect().width);
    const ro = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width ?? 0;
      sync(width);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  useEffect(() => {
    if (!dockTabsMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (
        dockTabsMenuRef.current &&
        !dockTabsMenuRef.current.contains(e.target as Node)
      ) {
        setDockTabsMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDockTabsMenuOpen(false);
    };
    window.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [dockTabsMenuOpen]);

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
  const isSelectedVenueApi =
    selectedVenueAccount?.accountType === "hyperliquid_api" ||
    selectedVenueAccount?.accountType === "lighter_api";
  const selectedVenueId =
    selectedVenueAccount?.venue?.trim().toLowerCase() || "hyperliquid";
  const selectedVenueName = venueDisplayName(selectedVenueId);
  const selectedVenueShort = selectedVenueId === "lighter" ? "Lighter" : "HL";
  const venueOrderIds = new Set<string>();
  for (const o of venueOrders) {
    const oid = String(o.orderId || "").trim();
    const cid = String(o.clientOrderId || "").trim();
    if (oid) venueOrderIds.add(oid);
    if (cid) venueOrderIds.add(cid);
  }
  const linkedPlanByVenueOrderId = new Map<string, TradeOrderPlan>();
  for (const p of activePlans) {
    if (p.simulated) continue;
    const vid = String(p.venueOrderId || "").trim();
    if (vid && venueOrderIds.has(vid)) {
      linkedPlanByVenueOrderId.set(vid, p);
    }
  }
  const isAuthoritativeVenueSinglePlan = (p: TradeOrderPlan) => {
    if (!isSelectedVenueApi || p.simulated) return false;
    const pv = p.venue.trim().toLowerCase();
    if (pv !== "hyperliquid" && pv !== "lighter") return false;
    if (
      (p.strategy === "chase_limit" || p.strategy === "iceberg") &&
      venueOrderIds.has(String(p.venueOrderId || "").trim())
    ) {
      return true;
    }
    return (
      p.strategy === "market" ||
      p.strategy === "limit" ||
      p.strategy === "stop_market" ||
      p.strategy === "stop_limit" ||
      p.strategy === "bracket" ||
      p.strategy === "oco"
    );
  };
  const restingVenueOrders = venueOrders.filter((o) => !isHlTriggerOrder(o));
  const hlTriggerOrders = venueOrders.filter((o) => isHlTriggerOrder(o));
  const activeTwapPlans = activePlans.filter((p) => p.strategy === "twap");
  const triggerPlans = activePlans.filter(
    (p) => isPaperTriggerPlan(p) && !isAuthoritativeVenueSinglePlan(p),
  );
  const standardOpenPlans = activePlans.filter(
    (p) =>
      p.strategy !== "twap" &&
      !isPaperTriggerPlan(p) &&
      !isAuthoritativeVenueSinglePlan(p),
  );
  const activeSolTriggers = solanaTriggers.filter(
    (tr) =>
      tr.status === "active" ||
      tr.status === "waiting_entry" ||
      tr.status === "armed_exit" ||
      tr.status === "paused",
  );
  const activeSolTwaps = activeSolTriggers.filter((tr) => tr.kind === "twap");
  const hasOnchainSolTriggers = activeSolTriggers.some(
    (tr) =>
      tr.engine === "onchain_jupiter_v1" ||
      tr.engine === "onchain_jupiter_recurring",
  );

  const isPureSolanaSpot =
    Boolean(solanaBalance) &&
    !paperAccount &&
    !isSelectedVenueApi &&
    openPositions.length === 0 &&
    venuePositions.length === 0;

  useEffect(() => {
    const wasPureSol = prevPureSolanaRef.current;
    prevPureSolanaRef.current = isPureSolanaSpot;
    if (isPureSolanaSpot && !wasPureSol) {
      savedPerpTabRef.current = tab;
      if (tab === "positions" || tab === "orders" || tab === "funding") {
        setTab("balances");
      }
    } else if (!isPureSolanaSpot && wasPureSol) {
      if (tab === "balances" && savedPerpTabRef.current !== "balances") {
        setTab(savedPerpTabRef.current);
      }
    }
  }, [isPureSolanaSpot, tab]);

  const openOrderCount = restingVenueOrders.length + standardOpenPlans.length;
  const triggerCount =
    hlTriggerOrders.length + activeSolTriggers.length + triggerPlans.length;
  const twapCount =
    venueTwapStates.length +
    activeTwapPlans.length +
    activeSolTwaps.length +
    venueTwapFills.length;
  const balancesCount =
    (paperAccount ? 1 : 0) +
    paperSpotBalances.length +
    (isSelectedVenueApi ? 1 : 0) +
    spotBalances.length +
    (solanaBalance ? 1 + (solanaBalance.tokens?.length ?? 0) : 0);
  const fillsCount = venueFills.length + paperFills.length + solanaFills.length;
  const fundingCount = venueFunding.length + paperFunding.length;

  const szDecimalsBySymbol = useMemo(() => {
    const map = new Map<string, number>();
    for (const inst of hlInstruments) {
      if (typeof inst.szDecimals === "number" && inst.szDecimals >= 0) {
        map.set(inst.symbol.trim().toUpperCase(), inst.szDecimals);
      }
    }
    return map;
  }, [hlInstruments]);

  const hlPosTpslBySymbol = useMemo(() => {
    const map = new Map<string, { tp?: number; sl?: number }>();
    for (const o of hlTriggerOrders) {
      const sym = o.symbol.trim().toUpperCase();
      const px =
        o.triggerPrice && o.triggerPrice > 0 ? o.triggerPrice : o.price;
      if (px <= 0) continue;
      const ot = (o.orderType || "").toLowerCase();
      const entry = map.get(sym) ?? {};
      if (
        ot.includes("take profit") ||
        ot.includes("take-profit") ||
        ot.includes("take_profit") ||
        ot.includes("tp")
      ) {
        entry.tp = px;
      } else if (ot.includes("stop") || ot.includes("sl")) {
        entry.sl = px;
      }
      map.set(sym, entry);
    }
    return map;
  }, [hlTriggerOrders]);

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
        notional: number;
        marginUsed: number;
        roePct: number;
        fundingUsd: number;
        tpPrice?: number;
        slPrice?: number;
        szDecimals?: number;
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
        notional: number;
        marginUsed: number;
        roePct: number;
        fundingUsd: number;
        tpPrice?: number;
        slPrice?: number;
        szDecimals?: number;
        liq: number;
        uPnl: number;
        leverage: number;
        marginMode: "isolated" | "cross";
        raw: VenuePosition;
      };

  const posRows: UnifiedPosRow[] = [
    ...openPositions.map((p): UnifiedPosRow => {
      const refPx = p.markPrice > 0 ? p.markPrice : p.entryPrice;
      const notional = Math.abs(p.quantity * refPx);
      const lev = Math.max(1, p.leverage || 1);
      const marginUsed =
        p.marginMode === "isolated" && p.isolatedMarginUsd > 0
          ? p.isolatedMarginUsd
          : notional / lev;
      const roePct =
        marginUsed > 0 ? (p.unrealizedPnlUsd / marginUsed) * 100 : 0;
      return {
        kind: "paper",
        key: `paper-${p.id}`,
        venue: p.venue,
        symbol: p.symbol,
        side: p.side === "buy" ? "buy" : "sell",
        size: p.quantity,
        entry: p.entryPrice,
        mark: p.markPrice,
        notional,
        marginUsed,
        roePct,
        fundingUsd: p.fundingUsd ?? 0,
        tpPrice: p.targetPrice && p.targetPrice > 0 ? p.targetPrice : undefined,
        slPrice: p.stopPrice && p.stopPrice > 0 ? p.stopPrice : undefined,
        szDecimals: szDecimalsBySymbol.get(p.symbol.trim().toUpperCase()),
        liq: p.liquidationPrice,
        uPnl: p.unrealizedPnlUsd,
        leverage: p.leverage,
        marginMode: p.marginMode === "isolated" ? "isolated" : "cross",
        raw: p,
      };
    }),
    ...venuePositions.map((vp, idx): UnifiedPosRow => {
      const refPx =
        vp.markPrice && vp.markPrice > 0 ? vp.markPrice : vp.entryPrice;
      const notional = Math.abs(vp.quantity * refPx);
      const lev = Math.max(1, vp.leverage ?? 1);
      const marginUsed =
        vp.marginUsed && vp.marginUsed > 0 ? vp.marginUsed : notional / lev;
      const roePct =
        typeof vp.returnOnEquity === "number" &&
        Number.isFinite(vp.returnOnEquity)
          ? vp.returnOnEquity * 100
          : marginUsed > 0
            ? (vp.unrealizedPnl / marginUsed) * 100
            : 0;
      const tpsl = hlPosTpslBySymbol.get(vp.symbol.trim().toUpperCase());
      return {
        kind: "venue",
        key: `venue-${vp.venue}-${vp.symbol}-${idx}`,
        venue: vp.venue,
        symbol: vp.symbol,
        side: vp.side === "long" ? "buy" : "sell",
        size: vp.quantity,
        entry: vp.entryPrice,
        mark: vp.markPrice ?? 0,
        notional,
        marginUsed,
        roePct,
        fundingUsd: -(vp.cumFundingSinceOpen ?? 0),
        tpPrice: tpsl?.tp,
        slPrice: tpsl?.sl,
        szDecimals: szDecimalsBySymbol.get(vp.symbol.trim().toUpperCase()),
        liq: vp.liquidationPrice ?? 0,
        uPnl: vp.unrealizedPnl,
        leverage: vp.leverage ?? 1,
        marginMode: vp.marginMode === "isolated" ? "isolated" : "cross",
        raw: vp,
      };
    }),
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
            if (sortCol === "notional") return r.notional;
            if (sortCol === "entry") return r.entry;
            if (sortCol === "mark") return r.mark;
            if (sortCol === "margin") return r.marginUsed;
            if (sortCol === "roe") return r.roePct;
            if (sortCol === "funding") return r.fundingUsd;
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
    ...restingVenueOrders.map((vo) => {
      const linked =
        linkedPlanByVenueOrderId.get(String(vo.orderId || "").trim()) ??
        linkedPlanByVenueOrderId.get(String(vo.clientOrderId || "").trim());
      const linkedTag =
        linked?.strategy === "chase_limit"
          ? "CHASE"
          : linked?.strategy === "iceberg"
            ? linked.slices && linked.slices > 1
              ? `ICEBERG ${Math.min((linked.slicesFilled ?? 0) + 1, linked.slices)}/${linked.slices}`
              : "ICEBERG"
            : "";
      return {
        kind: "venue" as const,
        key: `vo-${vo.orderId}`,
        venue: vo.venue,
        symbol: vo.symbol,
        side: vo.side,
        orderType: linkedTag
          ? `${linkedTag} · ${vo.orderType.toUpperCase()}`
          : vo.orderType.toUpperCase(),
        price: vo.price,
        size: vo.quantity,
        flags: `${vo.timeInForce || "Gtc"}${vo.reduceOnly ? " · RO" : ""}`,
        raw: vo,
      };
    }),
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

  const sortedOrderHistory = useMemoOrderHistoryRows(
    venueOrderHistory,
    allPlans,
    solanaTriggers,
    sortCol,
    sortDir,
    isSelectedVenueApi,
    selectedVenueId,
    selectedVenueName,
    szDecimalsBySymbol,
  );
  const orderHistoryCount = sortedOrderHistory.length;
  const orderHistorySummary = useMemo(() => {
    let filled = 0;
    let cancelled = 0;
    let rejected = 0;
    for (const r of sortedOrderHistory) {
      if (r.statusTone === "pos") filled++;
      else if (r.statusTone === "neg") rejected++;
      else cancelled++;
    }
    return { count: sortedOrderHistory.length, filled, cancelled, rejected };
  }, [sortedOrderHistory]);

  const sortedFills = useMemoFillRows(
    venueFills,
    paperFills,
    solanaFills,
    sortCol,
    sortDir,
    selectedVenueId,
    selectedVenueName,
    solanaBalance?.cluster,
  );
  const unifiedFunding = [
    ...venueFunding.map((fn, idx) => ({
      key: `fund-${fn.time}-${fn.coin}-${idx}`,
      time: fn.time,
      coin: fn.coin,
      szi: fn.szi,
      ratePct: (Number(fn.fundingRate) || 0) * 100,
      payment: Number(fn.usdc) || 0,
      source: selectedVenueName,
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

  const fillsSummary = useMemo(() => {
    let volume = 0;
    let fees = 0;
    let pnl = 0;
    for (const f of sortedFills) {
      volume += Math.abs(f.price * f.size);
      fees += f.feeUsd;
      pnl += f.pnlUsd;
    }
    return { count: sortedFills.length, volume, fees, pnl };
  }, [sortedFills]);

  const fundingSummary = useMemo(() => {
    let net = 0;
    for (const fn of sortedFunding) {
      net += fn.payment;
    }
    return { count: sortedFunding.length, net };
  }, [sortedFunding]);

  const accountStats = useMemo(() => {
    const totalPosNotional = posRows.reduce((acc, r) => acc + r.notional, 0);
    const totalPosUpnl = posRows.reduce((acc, r) => acc + r.uPnl, 0);
    const totalPosMargin = posRows.reduce((acc, r) => acc + r.marginUsed, 0);
    if (isSelectedVenueApi && selectedVenueAccount) {
      const equity = selectedVenueAccount.accountValueUsd ?? 0;
      const marginUsed =
        selectedVenueAccount.marginUsedUsd &&
        selectedVenueAccount.marginUsedUsd > 0
          ? selectedVenueAccount.marginUsedUsd
          : totalPosMargin;
      const avail = selectedVenueAccount.withdrawableUsd ?? 0;
      const maint = selectedVenueAccount.crossMaintenanceMarginUsedUsd ?? 0;
      const ntl =
        selectedVenueAccount.totalNtlPosUsd &&
        selectedVenueAccount.totalNtlPosUsd > 0
          ? selectedVenueAccount.totalNtlPosUsd
          : totalPosNotional;
      const marginRatioPct = equity > 0 ? (maint / equity) * 100 : 0;
      const crossLev = equity > 0 ? ntl / equity : 0;
      return {
        mode: "venue" as const,
        equity,
        uPnl: totalPosUpnl,
        marginUsed,
        marginRatioPct,
        avail,
        crossLev,
        maint,
      };
    }
    if (paperAccount) {
      const equity = paperAccount.equityUsd;
      const marginUsed = paperAccount.usedMarginUsd;
      const avail = paperAccount.freeMarginUsd;
      const maint = openPositions.reduce(
        (acc, p) => acc + (p.maintenanceMarginUsd || 0),
        0,
      );
      const marginRatioPct = equity > 0 ? (maint / equity) * 100 : 0;
      const crossLev = equity > 0 ? totalPosNotional / equity : 0;
      return {
        mode: "paper" as const,
        equity,
        uPnl: paperAccount.unrealizedPnlUsd,
        marginUsed,
        marginRatioPct,
        avail,
        crossLev,
        maint,
      };
    }
    if (solanaBalance) {
      const solUsd = Number(solanaBalance.solValueUsd || "0") || 0;
      const tokUsd = (solanaBalance.tokens ?? []).reduce(
        (acc, tok) => acc + (Number(tok.valueUsd || "0") || 0),
        0,
      );
      const totalUpnl =
        solanaPnL && !solanaPnL.partial
          ? solanaPnL.unrealizedPnlUsd
          : undefined;
      return {
        mode: "solana" as const,
        equity: solUsd + tokUsd,
        uPnl: totalUpnl,
        marginUsed: 0,
        marginRatioPct: 0,
        avail: solUsd,
        crossLev: 1,
        maint: 0,
      };
    }
    return null;
  }, [
    openPositions,
    paperAccount,
    posRows,
    selectedVenueAccount,
    solanaBalance,
    solanaPnL,
  ]);

  function handleExportCsv() {
    const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, "-");
    if (tab === "positions") {
      downloadDockCsv(
        `fased-positions-${stamp}.csv`,
        [
          "Venue",
          "Symbol",
          "Side",
          "Size",
          "NotionalUSD",
          "Entry",
          "Mark",
          "Liq",
          "MarginUSD",
          "uPnLUSD",
          "ROEPct",
          "FundingUSD",
          "TP",
          "SL",
        ],
        sortedPositions.map((r) => [
          r.venue,
          r.symbol,
          r.side === "buy" ? "Long" : "Short",
          r.size,
          r.notional.toFixed(2),
          r.entry,
          r.mark,
          r.liq,
          r.marginUsed.toFixed(2),
          r.uPnl.toFixed(2),
          r.roePct.toFixed(2),
          r.fundingUsd.toFixed(4),
          r.tpPrice ?? "",
          r.slPrice ?? "",
        ]),
      );
      return;
    }
    if (tab === "orders") {
      downloadDockCsv(
        `fased-open-orders-${stamp}.csv`,
        ["Venue", "Symbol", "Side", "Type", "Price", "Size", "Flags"],
        sortedOrders.map((r) => [
          r.venue,
          r.symbol,
          r.side,
          r.orderType,
          r.price,
          r.size,
          r.flags,
        ]),
      );
      return;
    }
    if (tab === "triggers") {
      downloadDockCsv(
        `fased-triggers-${stamp}.csv`,
        ["Venue", "Symbol", "Side", "Kind", "Trigger", "Size", "Status"],
        [
          ...hlTriggerOrders.map((vo) => [
            venueDisplayName(vo.venue || selectedVenueId),
            vo.symbol,
            vo.side,
            vo.isPositionTpsl ? "Pos TP/SL" : vo.orderType,
            vo.triggerPrice || vo.price,
            vo.quantity,
            vo.triggerCondition || "open",
          ]),
          ...triggerPlans.map((pl) => [
            pl.venue,
            pl.symbol,
            pl.side,
            pl.strategy,
            pl.triggerPrice || pl.stopPrice || "",
            pl.quantity,
            pl.status,
          ]),
          ...activeSolTriggers.map((tr) => [
            "Solana",
            `${tr.inputSymbol}->${tr.outputSymbol}`,
            tr.kind,
            tr.engine,
            tr.targetPriceUsd || tr.targetMarketCapUsd || "",
            tr.amountHuman,
            tr.status,
          ]),
        ],
      );
      return;
    }
    if (tab === "twap") {
      downloadDockCsv(
        `fased-twap-${stamp}.csv`,
        ["Symbol", "Side", "Size", "PriceOrWindow", "Fee", "TwapId", "Time"],
        [
          ...venueTwapStates.map((ts) => [
            ts.coin,
            ts.side,
            `${ts.executedSize || "0"}/${ts.size}`,
            `${ts.minutes}m`,
            "",
            ts.twapId,
            formatShortTime(ts.timestamp),
          ]),
          ...activeTwapPlans.map((pl) => [
            pl.symbol,
            pl.side,
            pl.quantity,
            "",
            "",
            pl.id,
            pl.status,
          ]),
          ...activeSolTwaps.map((tr) => [
            `${tr.inputSymbol}->${tr.outputSymbol}`,
            "SWAP",
            `${tr.executedSlices || 0}/${tr.totalSlices || 0} (${tr.amountHuman})`,
            `${tr.intervalSeconds || 0}s`,
            "",
            tr.id,
            tr.status,
          ]),
          ...venueTwapFills.map((tf) => [
            tf.fill.coin,
            tf.fill.side,
            tf.fill.sz,
            tf.fill.px,
            tf.fill.fee,
            tf.twapId,
            formatShortTime(tf.fill.time),
          ]),
        ],
      );
      return;
    }
    if (tab === "balances") {
      const balRows: Array<Array<string | number>> = [];
      if (paperAccount) {
        balRows.push([
          "USDC",
          "Paper",
          paperAccount.freeMarginUsd,
          paperAccount.equityUsd,
          paperAccount.unrealizedPnlUsd,
        ]);
      }
      for (const psb of paperSpotBalances) {
        balRows.push([
          psb.asset || psb.symbol,
          `Paper Spot · ${psb.venue}`,
          psb.quantity,
          psb.marketValueUsd,
          psb.unrealizedPnlUsd,
        ]);
      }
      if (isSelectedVenueApi && selectedVenueAccount) {
        balRows.push([
          "USDC",
          selectedVenueAccount.network === "testnet"
            ? `${selectedVenueShort} Perp (Testnet)`
            : `${selectedVenueShort} Perp`,
          selectedVenueAccount.accountValueUsd ?? 0,
          selectedVenueAccount.withdrawableUsd ?? 0,
          0,
        ]);
      }
      for (const sb of spotBalances) {
        balRows.push([
          sb.coin,
          `${selectedVenueShort} Spot`,
          sb.total,
          sb.hold || "0",
          "",
        ]);
      }
      if (solanaBalance) {
        balRows.push([
          "SOL",
          "Solana",
          solanaBalance.sol,
          solanaBalance.solValueUsd || "",
          "",
        ]);
        for (const tok of solanaBalance.tokens ?? []) {
          balRows.push([
            tok.symbol || tok.mint,
            "Solana",
            tok.amountHuman,
            tok.valueUsd || "",
            solanaPnL?.byMint?.[tok.mint]?.priceState === "current"
              ? solanaPnL.byMint[tok.mint].unrealizedPnlUsd
              : "",
          ]);
        }
      }
      downloadDockCsv(
        `fased-balances-${stamp}.csv`,
        ["Asset", "Venue", "Total", "ValueOrAvail", "uPnL"],
        balRows,
      );
      return;
    }
    if (tab === "history") {
      downloadDockCsv(
        `fased-order-history-${stamp}.csv`,
        [
          "Time",
          "Venue",
          "Symbol",
          "Side",
          "Type",
          "Price",
          "Filled",
          "Size",
          "Status",
        ],
        sortedOrderHistory.map((h) => [
          formatShortTime(h.time),
          h.venueLabel,
          h.symbol,
          h.side.toUpperCase(),
          h.orderTypeLabel,
          h.price > 0 ? h.price : "",
          h.filledSize,
          h.origSize,
          h.statusLabel,
        ]),
      );
      return;
    }
    if (tab === "fills") {
      downloadDockCsv(
        `fased-fills-${stamp}.csv`,
        [
          "Time",
          "Venue",
          "Symbol",
          "Side",
          "Role",
          "Price",
          "Size",
          "FeeUSD",
          "PnLUSD",
        ],
        sortedFills.map((f) => [
          formatShortTime(f.time),
          f.venueLabel,
          f.symbol,
          f.dir,
          f.role ?? "",
          f.price,
          f.sizeLabel ?? f.size,
          f.feeUsd.toFixed(4),
          f.pnlUsd.toFixed(4),
        ]),
      );
      return;
    }
    downloadDockCsv(
      `fased-funding-${stamp}.csv`,
      ["Time", "Symbol", "Position", "RatePct", "PaymentUSD"],
      sortedFunding.map((fn) => [
        formatShortTime(fn.time),
        fn.coin,
        fn.szi,
        fn.ratePct.toFixed(6),
        fn.payment.toFixed(6),
      ]),
    );
  }

  const dockTabItems = [
    {
      id: "positions" as const,
      label: "Positions",
      count: openPositions.length + venuePositions.length,
    },
    { id: "orders" as const, label: "Orders", count: openOrderCount },
    { id: "triggers" as const, label: "Triggers", count: triggerCount },
    { id: "twap" as const, label: "TWAP", count: twapCount },
    { id: "balances" as const, label: "Balances", count: balancesCount },
    {
      id: "history" as const,
      label: "History",
      count: orderHistoryCount,
    },
    { id: "fills" as const, label: "Fills", count: fillsCount },
    ...(!isPureSolanaSpot || fundingCount > 0
      ? [{ id: "funding" as const, label: "Funding", count: fundingCount }]
      : []),
  ];
  const activeDockTabItem =
    dockTabItems.find((item) => item.id === tab) ?? dockTabItems[0];

  return (
    <div
      ref={dockRootRef}
      className="trade-positions-widget wt-dock"
      data-testid="trade-bottom-dock"
    >
      <div className="wt-dock-top trd-dock-head">
        {narrowDockTabs ? (
          <div className="trd-narrow-dd-anchor" ref={dockTabsMenuRef}>
            <button
              type="button"
              className={`trd-narrow-dd-trigger ${dockTabsMenuOpen ? "is-open" : ""}`}
              data-testid="dock-tabs-dropdown-trigger"
              aria-haspopup="menu"
              aria-expanded={dockTabsMenuOpen}
              onClick={() => setDockTabsMenuOpen((o) => !o)}
            >
              <span>{t(activeDockTabItem.label)}</span>
              {activeDockTabItem.count > 0 && (
                <span className="f-tab-count mono">
                  {activeDockTabItem.count}
                </span>
              )}
              <ChevronDown size={11} aria-hidden="true" />
            </button>
            {dockTabsMenuOpen && (
              <div
                className="trd-narrow-dd-menu"
                role="menu"
                data-testid="dock-tabs-dropdown-menu"
              >
                {dockTabItems.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    role="menuitemradio"
                    aria-checked={tab === item.id}
                    data-testid={`dock-tab-${item.id}`}
                    className={`trd-narrow-dd-item ${tab === item.id ? "is-selected" : ""}`}
                    onClick={() => {
                      selectTab(item.id);
                      setDockTabsMenuOpen(false);
                    }}
                  >
                    <span>{t(item.label)}</span>
                    {item.count > 0 && (
                      <span className="f-tab-count mono">{item.count}</span>
                    )}
                  </button>
                ))}
              </div>
            )}
          </div>
        ) : (
          <div className="wt-tabs-underline trd-tabs-flush" role="tablist">
            {dockTabItems.map((item) => (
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
        )}

        <div className="trade-desk-actions">
          {isSelectedVenueApi && onScheduleHyperliquidCancel && (
            <button
              type="button"
              className={`trade-mini-btn ${dmsActive ? "is-selected" : ""}`}
              data-testid="trade-hl-dms-btn"
              disabled={tradeBusy}
              title={
                dmsActive
                  ? t("Auto-renewing dead-man's switch active; click to clear")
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
          {tab === "triggers" &&
            hasOnchainSolTriggers &&
            onReconcileSolanaTriggers && (
              <button
                type="button"
                className="trade-mini-btn"
                data-testid="dock-sol-reconcile-btn"
                disabled={tradeBusy}
                onClick={() => void onReconcileSolanaTriggers()}
              >
                {t("Sync")}
              </button>
            )}
          {tab === "triggers" &&
            activeSolTriggers.length > 0 &&
            onCancelSolanaTrigger &&
            (confirmCancelAllTriggers ? (
              <div className="trd-dock-row-actions">
                <button
                  type="button"
                  className="trade-danger-btn"
                  data-testid="trade-cancel-all-triggers-confirm-btn"
                  disabled={tradeBusy}
                  onClick={() => {
                    setConfirmCancelAllTriggers(false);
                    for (const tr of activeSolTriggers) {
                      onCancelSolanaTrigger(tr.id);
                    }
                  }}
                >
                  {t("Confirm")}
                </button>
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={() => setConfirmCancelAllTriggers(false)}
                >
                  {t("Cancel")}
                </button>
              </div>
            ) : (
              <button
                type="button"
                className="trade-danger-btn"
                data-testid="trade-cancel-all-triggers-btn"
                disabled={tradeBusy}
                onClick={() => setConfirmCancelAllTriggers(true)}
              >
                {t("Cancel All")}
              </button>
            ))}
          <button
            type="button"
            className="icon-button"
            data-testid="dock-export-csv-btn"
            aria-label={t("Export CSV")}
            title={t("Export CSV")}
            onClick={handleExportCsv}
          >
            <Download size={13} aria-hidden="true" />
          </button>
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

      {accountStats && (
        <div
          className="trd-dock-account-stats"
          data-testid="dock-account-stats"
        >
          <span className="trd-dock-stat">
            <span className="subtle">{t("Equity")}</span>
            <strong className="mono">
              {formatCurrencyUSD(accountStats.equity)}
            </strong>
          </span>
          <span className="trd-dock-stat">
            <span className="subtle">{t("uPnL")}</span>
            <strong
              className={`mono ${accountStats.uPnl == null ? "subtle" : accountStats.uPnl >= 0 ? "wt-pos" : "wt-neg"}`}
            >
              {accountStats.uPnl == null
                ? "—"
                : formatCurrencyUSD(accountStats.uPnl)}
            </strong>
          </span>
          {accountStats.mode !== "solana" && (
            <>
              <span className="trd-dock-stat">
                <span className="subtle">{t("Margin Used")}</span>
                <strong className="mono">
                  {formatCurrencyUSD(accountStats.marginUsed)}
                </strong>
              </span>
              <span className="trd-dock-stat">
                <span className="subtle">{t("Margin Ratio")}</span>
                <strong
                  className={`mono ${
                    accountStats.marginRatioPct >= 80
                      ? "wt-neg"
                      : accountStats.marginRatioPct >= 50
                        ? "wt-warn"
                        : ""
                  }`}
                >
                  {accountStats.marginRatioPct.toFixed(1)}%
                </strong>
              </span>
            </>
          )}
          <span className="trd-dock-stat">
            <span className="subtle">
              {accountStats.mode === "solana" ? t("SOL Value") : t("Avail")}
            </span>
            <strong className="mono">
              {formatCurrencyUSD(accountStats.avail)}
            </strong>
          </span>
          {accountStats.mode !== "solana" && (
            <>
              <span className="trd-dock-stat">
                <span className="subtle">{t("Cross Lev")}</span>
                <strong className="mono">
                  {accountStats.crossLev.toFixed(2)}x
                </strong>
              </span>
              <span className="trd-dock-stat">
                <span className="subtle">{t("Maint. Margin")}</span>
                <strong className="mono">
                  {formatCurrencyUSD(accountStats.maint)}
                </strong>
              </span>
            </>
          )}
        </div>
      )}

      <div className="trd-dock-body">
        {tab === "positions" && (
          <table className="trd-dock-table">
            <thead>
              <tr>
                <SortHeader col="symbol" label="Symbol" />
                <SortHeader col="side" label="Side" />
                <SortHeader col="size" label="Size" align="right" />
                <SortHeader col="notional" label="Notional" align="right" />
                <SortHeader col="entry" label="Entry" align="right" />
                <SortHeader col="mark" label="Mark" align="right" />
                <SortHeader col="liq" label="Liq" align="right" />
                <SortHeader col="margin" label="Margin" align="right" />
                <SortHeader col="upnl" label="uPnL" align="right" />
                <SortHeader col="roe" label="ROE %" align="right" />
                <SortHeader col="funding" label="Funding" align="right" />
                <th className="is-num">TP/SL</th>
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
                    {onSelectSymbol ? (
                      <button
                        type="button"
                        className="trd-link-btn mono"
                        onClick={() => onSelectSymbol(row.venue, row.symbol)}
                      >
                        <strong>{row.symbol}</strong>
                      </button>
                    ) : (
                      <strong>{row.symbol}</strong>
                    )}{" "}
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
                  <td className="is-num mono">
                    {formatSizeWithDecimals(row.size, row.szDecimals)}
                  </td>
                  <td className="is-num mono">
                    {row.notional > 0 ? formatCurrencyUSD(row.notional) : "—"}
                  </td>
                  <td className="is-num mono">
                    {row.entry > 0 ? formatPrice(row.entry) : "—"}
                  </td>
                  <LivePositionMarkCell
                    venue={row.venue}
                    symbol={row.symbol}
                    fallbackMark={row.mark}
                    hlNetwork={hlNetwork}
                  />
                  <td
                    className="is-num mono subtle"
                    title={(() => {
                      const refPx = row.mark > 0 ? row.mark : row.entry;
                      if (row.liq > 0 && refPx > 0 && row.liq > refPx * 10) {
                        const compact =
                          row.liq >= 1e9
                            ? `$${(row.liq / 1e9).toFixed(2)}B`
                            : row.liq >= 1e6
                              ? `$${(row.liq / 1e6).toFixed(2)}M`
                              : `$${Math.round(row.liq).toLocaleString("en-US")}`;
                        return `Cross-margin buffer > 10× mark (${compact})`;
                      }
                      return undefined;
                    })()}
                  >
                    {(() => {
                      if (!(row.liq > 0)) return "—";
                      const refPx = row.mark > 0 ? row.mark : row.entry;
                      if (refPx > 0 && row.liq > refPx * 10) return "—";
                      if (row.liq >= 1000) {
                        return row.liq.toLocaleString("en-US", {
                          minimumFractionDigits: 2,
                          maximumFractionDigits: 2,
                        });
                      }
                      return formatPrice(row.liq);
                    })()}
                  </td>
                  <td className="is-num mono">
                    {row.marginUsed > 0
                      ? formatCurrencyUSD(row.marginUsed)
                      : "—"}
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
                  <LivePositionRoeCell
                    venue={row.venue}
                    symbol={row.symbol}
                    side={row.side}
                    size={row.size}
                    entry={row.entry}
                    marginUsed={row.marginUsed}
                    fallbackPnl={row.uPnl}
                    fallbackRoePct={row.roePct}
                    hlNetwork={hlNetwork}
                  />
                  <td
                    className={`is-num mono ${
                      row.fundingUsd > 0
                        ? "wt-pos"
                        : row.fundingUsd < 0
                          ? "wt-neg"
                          : "subtle"
                    }`}
                  >
                    {row.fundingUsd !== 0
                      ? formatCurrencyUSD(row.fundingUsd)
                      : "—"}
                  </td>
                  <td className="is-num mono subtle">
                    {row.tpPrice || row.slPrice
                      ? `${row.tpPrice ? formatPrice(row.tpPrice) : "—"} / ${row.slPrice ? formatPrice(row.slPrice) : "—"}`
                      : "—"}
                  </td>
                  <td className="is-num">
                    <div className="trd-dock-row-actions">
                      {onEditPositionTPSL && (
                        <button
                          type="button"
                          className={`trade-mini-btn ${tpslEditKey === row.key ? "is-selected" : ""}`}
                          data-testid={`pos-tpsl-btn-${row.symbol}`}
                          disabled={tradeBusy}
                          onClick={() => {
                            setTpslNotice("");
                            setTpslEditKey((cur) => {
                              if (cur === row.key) return null;
                              setTpInput(
                                row.tpPrice ? String(row.tpPrice) : "",
                              );
                              setSlInput(
                                row.slPrice ? String(row.slPrice) : "",
                              );
                              return row.key;
                            });
                            setPartialCloseKey(null);
                          }}
                        >
                          TP/SL
                        </button>
                      )}
                      {onEditPositionTPSL && row.entry > 0 && (
                        <LivePositionBeButton
                          venue={row.venue}
                          symbol={row.symbol}
                          side={row.side}
                          entry={row.entry}
                          fallbackMark={row.mark}
                          slPrice={row.slPrice}
                          hlNetwork={hlNetwork}
                          busy={tradeBusy}
                          title={t("Move SL to breakeven")}
                          onClick={() => {
                            setTpslEditKey(null);
                            setPartialCloseKey(null);
                            void onEditPositionTPSL({
                              source: row.kind,
                              positionId:
                                row.kind === "paper" ? row.raw.id : undefined,
                              venue: row.venue,
                              symbol: row.symbol,
                              side: row.side,
                              quantity: row.size,
                              ...(row.tpPrice && row.tpPrice > 0
                                ? { tpPrice: row.tpPrice }
                                : {}),
                              slPrice: row.entry,
                              leverage: row.leverage,
                              marginMode: row.marginMode,
                            });
                          }}
                        />
                      )}
                      {tpslEditKey === row.key && onEditPositionTPSL && (
                        <span className="wt-chip-group trd-inline-popover">
                          <input
                            type="number"
                            step="any"
                            placeholder="TP"
                            aria-label={t("Take Profit")}
                            value={tpInput}
                            onChange={(e) => {
                              setTpInput(e.target.value);
                              setTpslNotice("");
                            }}
                          />
                          <input
                            type="number"
                            step="any"
                            placeholder="SL"
                            aria-label={t("Stop Loss")}
                            value={slInput}
                            onChange={(e) => {
                              setSlInput(e.target.value);
                              setTpslNotice("");
                            }}
                          />
                          {tpslNotice && (
                            <span className="wt-neg" style={{ fontSize: 10 }}>
                              {tpslNotice}
                            </span>
                          )}
                          <button
                            type="button"
                            className="trade-mini-btn"
                            onClick={() => {
                              const tp = Number(tpInput) || 0;
                              const sl = Number(slInput) || 0;
                              if (tp <= 0 && sl <= 0) {
                                setTpslNotice(t("Enter TP or SL"));
                                return;
                              }
                              void onEditPositionTPSL({
                                source: row.kind,
                                positionId:
                                  row.kind === "paper" ? row.raw.id : undefined,
                                venue: row.venue,
                                symbol: row.symbol,
                                side: row.side,
                                quantity: row.size,
                                tpPrice: tp > 0 ? tp : undefined,
                                slPrice: sl > 0 ? sl : undefined,
                                leverage: row.leverage,
                                marginMode: row.marginMode,
                              });
                              setTpslEditKey(null);
                              setTpInput("");
                              setSlInput("");
                              setTpslNotice("");
                            }}
                          >
                            {t("Save")}
                          </button>
                          {(row.tpPrice || row.slPrice) && (
                            <button
                              type="button"
                              className="trade-mini-btn"
                              data-testid={`pos-tpsl-clear-${row.symbol}`}
                              onClick={() => {
                                void onEditPositionTPSL({
                                  source: row.kind,
                                  positionId:
                                    row.kind === "paper"
                                      ? row.raw.id
                                      : undefined,
                                  venue: row.venue,
                                  symbol: row.symbol,
                                  side: row.side,
                                  quantity: row.size,
                                  tpPrice: 0,
                                  slPrice: 0,
                                  leverage: row.leverage,
                                  marginMode: row.marginMode,
                                });
                                setTpslEditKey(null);
                                setTpInput("");
                                setSlInput("");
                                setTpslNotice("");
                              }}
                            >
                              {t("Clear")}
                            </button>
                          )}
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
                          setPartialQtyInput(
                            formatSizeWithDecimals(
                              row.size * 0.5,
                              row.szDecimals,
                            ),
                          );
                          setPartialLimitInput("");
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
                                const dec =
                                  typeof row.szDecimals === "number"
                                    ? row.szDecimals
                                    : 6;
                                const q = Number(
                                  ((row.size * pct) / 100).toFixed(dec),
                                );
                                const lmt = Number(partialLimitInput) || 0;
                                setPartialCloseKey(null);
                                if (lmt > 0 && onLimitPartialClose) {
                                  void onLimitPartialClose({
                                    source: row.kind,
                                    positionId:
                                      row.kind === "paper"
                                        ? row.raw.id
                                        : undefined,
                                    venue: row.venue,
                                    symbol: row.symbol,
                                    side: row.side,
                                    quantity: q,
                                    limitPrice: lmt,
                                    leverage: row.leverage,
                                    marginMode: row.marginMode,
                                  });
                                } else if (row.kind === "paper") {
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
                          {onLimitPartialClose && (
                            <input
                              type="number"
                              step="any"
                              min="0"
                              placeholder={t("Limit @")}
                              aria-label={t("Limit close price")}
                              value={partialLimitInput}
                              onChange={(e) =>
                                setPartialLimitInput(e.target.value)
                              }
                            />
                          )}
                          <button
                            type="button"
                            className="trade-mini-btn"
                            onClick={() => {
                              const q = Number(partialQtyInput) || 0;
                              if (q <= 0) return;
                              const lmt = Number(partialLimitInput) || 0;
                              setPartialCloseKey(null);
                              if (lmt > 0 && onLimitPartialClose) {
                                void onLimitPartialClose({
                                  source: row.kind,
                                  positionId:
                                    row.kind === "paper"
                                      ? row.raw.id
                                      : undefined,
                                  venue: row.venue,
                                  symbol: row.symbol,
                                  side: row.side,
                                  quantity: q,
                                  limitPrice: lmt,
                                  leverage: row.leverage,
                                  marginMode: row.marginMode,
                                });
                              } else if (row.kind === "paper") {
                                onClosePaperPosition?.(row.raw.id, q);
                              } else {
                                void onCloseVenuePosition?.(row.raw, q);
                              }
                            }}
                          >
                            {Number(partialLimitInput) > 0
                              ? t("Limit")
                              : t("Mkt")}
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
                      rowVenueLow === "hyperliquid" || rowVenueLow === "lighter"
                        ? hlNetwork
                        : undefined,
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
                      {onSelectSymbol ? (
                        <button
                          type="button"
                          className="trd-link-btn mono"
                          onClick={() => onSelectSymbol(row.venue, row.symbol)}
                        >
                          <strong>{row.symbol}</strong>
                        </button>
                      ) : (
                        <strong>{row.symbol}</strong>
                      )}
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
                                          rowVenueLow === "hyperliquid" ||
                                          rowVenueLow === "lighter"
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
                <th>{t("Side")}</th>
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
                  <td className="mono">
                    {venueDisplayName(vo.venue || selectedVenueId)}
                  </td>
                  <td className="mono">
                    {onSelectSymbol ? (
                      <button
                        type="button"
                        className="trd-link-btn mono"
                        onClick={() =>
                          onSelectSymbol(vo.venue || selectedVenueId, vo.symbol)
                        }
                      >
                        <strong>{vo.symbol}</strong>
                      </button>
                    ) : (
                      <strong>{vo.symbol}</strong>
                    )}
                  </td>
                  <td
                    className={
                      vo.side === "buy" ? "wt-pos mono" : "wt-neg mono"
                    }
                  >
                    {vo.side === "buy" ? t("Buy") : t("Sell")}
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
                    {onSelectSymbol ? (
                      <button
                        type="button"
                        className="trd-link-btn mono"
                        onClick={() => onSelectSymbol(pl.venue, pl.symbol)}
                      >
                        <strong>{pl.symbol}</strong>
                      </button>
                    ) : (
                      <strong>{pl.symbol}</strong>
                    )}
                  </td>
                  <td
                    className={
                      pl.side === "buy" ? "wt-pos mono" : "wt-neg mono"
                    }
                  >
                    {pl.side === "buy" ? t("Buy") : t("Sell")}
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
              {activeSolTriggers.map((tr) => {
                const isOpen = true;
                const isOnChain =
                  tr.engine === "onchain_jupiter_v1" ||
                  tr.engine === "onchain_jupiter_recurring";
                const cadenceText =
                  (tr.kind === "dca" || tr.kind === "twap") &&
                  tr.intervalSeconds &&
                  tr.intervalSeconds > 0
                    ? ` · ${tr.intervalSeconds >= 3600 ? `${(tr.intervalSeconds / 3600).toFixed(1).replace(/\.0$/, "")}h` : tr.intervalSeconds >= 60 ? `${Math.round(tr.intervalSeconds / 60)}m` : `${tr.intervalSeconds}s`}${tr.nextRunAt && tr.nextRunAt > 0 ? ` (${t("Next")} ${formatShortTime(tr.nextRunAt)})` : ""}`
                    : "";
                const ladderFilled = (tr.ladderRungs ?? []).filter(
                  (r) => r.filled,
                ).length;
                const triggerSummary =
                  tr.kind === "limit"
                    ? tr.targetMode === "market_cap_usd"
                      ? `MCap ${formatCurrencyUSD(tr.targetMarketCapUsd || 0)}`
                      : formatPrice(tr.targetPriceUsd || 0)
                    : tr.kind === "trailing_stop"
                      ? `${((tr.trailBps || 0) / 100).toFixed(1)}%${tr.peakPriceUsd && tr.peakPriceUsd > 0 ? ` (pk ${formatPrice(tr.peakPriceUsd)})` : ""}`
                      : tr.kind === "oco" || tr.kind === "otoco"
                        ? `${formatPrice(tr.takeProfitPriceUsd || 0)} / ${formatPrice(tr.stopLossPriceUsd || 0)}`
                        : tr.kind === "ladder"
                          ? `${ladderFilled}/${tr.ladderRungs?.length ?? 0} ${t("rungs")}`
                          : tr.kind === "grid"
                            ? `${tr.gridLevels || 0} lvls (${formatPrice(tr.gridLowerUsd || 0)}–${formatPrice(tr.gridUpperUsd || 0)})`
                            : tr.kind === "ratio_gate"
                              ? `${formatPrice(tr.targetPriceUsd || 0)} · ${tr.gateSymbol || "BTC"} ${tr.gateDirection === "below" ? "≤" : "≥"} ${formatPrice(tr.gatePriceUsd || 0)}`
                              : tr.kind === "ejector"
                                ? `LP -${tr.liquidityDropPct || 0}% · Dump -${((tr.flashDropBps || 0) / 100).toFixed(0)}%`
                                : `${tr.executedSlices || 0}/${tr.totalSlices || 0}${cadenceText}`;
                const clusterQ =
                  (tr.cluster || solanaBalance?.cluster) === "devnet"
                    ? "?cluster=devnet"
                    : "";
                const solscanHref = tr.lastTxSignature
                  ? `https://solscan.io/tx/${encodeURIComponent(tr.lastTxSignature)}${clusterQ}`
                  : tr.onchainOrderPubkey
                    ? `https://solscan.io/account/${encodeURIComponent(tr.onchainOrderPubkey)}${clusterQ}`
                    : "";
                const chartMint = tr.trackMint || tr.outputMint || tr.inputMint;
                const chartSym =
                  tr.trackSymbol || tr.outputSymbol || tr.inputSymbol;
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
                      {onSelectSolanaChartToken && chartMint ? (
                        <button
                          type="button"
                          className="trd-link-btn mono"
                          onClick={() =>
                            onSelectSolanaChartToken(chartMint, chartSym)
                          }
                        >
                          <strong>
                            {tr.inputSymbol} → {tr.outputSymbol}
                          </strong>
                        </button>
                      ) : (
                        <strong>
                          {tr.inputSymbol} → {tr.outputSymbol}
                        </strong>
                      )}
                    </td>
                    <td className="mono subtle">{t("Swap")}</td>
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
          activeSolTriggers.length === 0 && (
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
              {activeSolTwaps.map((tr) => (
                <tr key={`sol-twap-${tr.id}`}>
                  <td className="mono">
                    {onSelectSolanaChartToken ? (
                      <button
                        type="button"
                        className="trd-link-btn mono"
                        onClick={() =>
                          onSelectSolanaChartToken(
                            tr.trackMint || tr.outputMint || tr.inputMint,
                            tr.trackSymbol || tr.outputSymbol || tr.inputSymbol,
                          )
                        }
                      >
                        <strong>
                          {tr.inputSymbol} → {tr.outputSymbol}
                        </strong>
                      </button>
                    ) : (
                      <strong>
                        {tr.inputSymbol} → {tr.outputSymbol}
                      </strong>
                    )}{" "}
                    <span className="trade-source-pill">Solana</span>
                  </td>
                  <td className="mono subtle">{t("Swap")}</td>
                  <td className="is-num mono">
                    {`${tr.executedSlices || 0}/${tr.totalSlices || 0} (${tr.amountHuman})`}
                  </td>
                  <td className="is-num mono subtle">
                    {tr.intervalSeconds
                      ? tr.intervalSeconds >= 3600
                        ? `${(tr.intervalSeconds / 3600).toFixed(1).replace(/\.0$/, "")}h`
                        : tr.intervalSeconds >= 60
                          ? `${Math.round(tr.intervalSeconds / 60)}m`
                          : `${tr.intervalSeconds}s`
                      : "—"}
                  </td>
                  <td className="is-num mono subtle">
                    {tr.jitterPct ? `±${tr.jitterPct}%` : "—"}
                  </td>
                  <td className="mono subtle">{tr.id.slice(0, 10)}</td>
                  <td className="mono subtle">{tr.status}</td>
                  <td className="is-num">
                    {onCancelSolanaTrigger && (
                      <button
                        type="button"
                        className="trade-mini-btn"
                        disabled={tradeBusy}
                        onClick={() => onCancelSolanaTrigger(tr.id)}
                      >
                        {t("Cancel")}
                      </button>
                    )}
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
          activeSolTwaps.length === 0 &&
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

                {isSelectedVenueApi && selectedVenueAccount && (
                  <tr
                    key="hl-perp-usdc-balance"
                    data-testid="hl-perp-usdc-balance"
                  >
                    <td className="mono">
                      <strong>USDC</strong>
                    </td>
                    <td className="mono">
                      {selectedVenueAccount.network === "testnet"
                        ? `${selectedVenueShort} Perp (Testnet)`
                        : `${selectedVenueShort} Perp`}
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
                    <td className="mono">{`${selectedVenueShort} Spot`}</td>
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
                            solPnl &&
                            (solPnl.priceState === "current" ||
                              solanaPnL?.fixture) &&
                            solPnl.avgEntryUsd > 0
                              ? solPnl.unrealizedPnlUsd >= 0
                                ? "wt-pos"
                                : "wt-neg"
                              : "subtle"
                          }`}
                        >
                          {solPnl &&
                          (solPnl.priceState === "current" ||
                            solanaPnL?.fixture) &&
                          solPnl.avgEntryUsd > 0 ? (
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
                        {pnlRow &&
                        (pnlRow.priceState === "current" ||
                          solanaPnL?.fixture) &&
                        pnlRow.avgEntryUsd > 0 ? (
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
                                  aria-label={t("Instant sell 100%")}
                                  title={t("Instant sell 100%")}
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

        {tab === "history" && (
          <>
            {orderHistorySummary.count > 0 && (
              <div className="trd-dock-subsummary mono">
                <span>
                  {t("Orders")}: <strong>{orderHistorySummary.count}</strong>
                </span>
                <span>
                  {t("Filled")}:{" "}
                  <strong className="wt-pos">
                    {orderHistorySummary.filled}
                  </strong>
                </span>
                <span>
                  {t("Cancelled")}:{" "}
                  <strong>{orderHistorySummary.cancelled}</strong>
                </span>
                {orderHistorySummary.rejected > 0 && (
                  <span>
                    {t("Rejected")}:{" "}
                    <strong className="wt-neg">
                      {orderHistorySummary.rejected}
                    </strong>
                  </span>
                )}
              </div>
            )}
            <table
              className="trd-dock-table"
              data-testid="dock-order-history-table"
            >
              <thead>
                <tr>
                  <SortHeader col="time" label="Time" />
                  <th>{t("Venue")}</th>
                  <SortHeader col="symbol" label="Symbol" />
                  <SortHeader col="side" label="Side" />
                  <th>{t("Type")}</th>
                  <SortHeader col="price" label="Price" align="right" />
                  <SortHeader col="size" label="Filled / Size" align="right" />
                  <SortHeader col="status" label="Status" />
                </tr>
              </thead>
              <tbody>
                {sortedOrderHistory.map((row) => (
                  <tr key={row.key}>
                    <td className="mono subtle">{formatShortTime(row.time)}</td>
                    <td className="mono">{row.venueLabel}</td>
                    <td className="mono">
                      {row.venueId === "solana" &&
                      row.solMint &&
                      onSelectSolanaChartToken ? (
                        <button
                          type="button"
                          className="trd-link-btn mono"
                          onClick={() =>
                            onSelectSolanaChartToken(row.solMint!, row.symbol)
                          }
                        >
                          <strong>{row.symbol}</strong>
                        </button>
                      ) : onSelectSymbol &&
                        row.venueId &&
                        row.venueId !== "solana" ? (
                        <button
                          type="button"
                          className="trd-link-btn mono"
                          onClick={() =>
                            onSelectSymbol(row.venueId!, row.symbol)
                          }
                        >
                          <strong>{row.symbol}</strong>
                        </button>
                      ) : (
                        <strong>{row.symbol}</strong>
                      )}
                    </td>
                    <td
                      className={`mono ${row.side === "buy" ? "wt-pos" : "wt-neg"}`}
                    >
                      {row.side === "buy" ? t("Buy") : t("Sell")}
                    </td>
                    <td className="mono subtle">
                      {row.orderTypeLabel}
                      {row.reduceOnly ? ` · ${t("RO")}` : ""}
                    </td>
                    <td className="is-num mono">
                      {row.price > 0 ? formatPrice(row.price) : t("Market")}
                    </td>
                    <td className="is-num mono">{row.sizeDisplay}</td>
                    <td className="mono">
                      <span
                        className={`trade-source-pill ${row.statusTone === "pos" ? "wt-pos" : row.statusTone === "neg" ? "wt-neg" : "subtle"}`}
                      >
                        {t(row.statusLabel)}
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </>
        )}
        {tab === "history" && sortedOrderHistory.length === 0 && (
          <p className="subtle trd-dock-empty">{t("No order history yet")}</p>
        )}

        {tab === "fills" && (
          <>
            {fillsSummary.count > 0 && (
              <div className="trd-dock-subsummary mono">
                <span>
                  {t("Fills")}: <strong>{fillsSummary.count}</strong>
                </span>
                <span>
                  {t("Volume")}:{" "}
                  <strong>{formatCurrencyUSD(fillsSummary.volume)}</strong>
                </span>
                <span>
                  {t("Fees")}:{" "}
                  <strong>{formatCurrencyUSD(fillsSummary.fees)}</strong>
                </span>
                <span>
                  {t("Realized PnL")}:{" "}
                  <strong
                    className={fillsSummary.pnl >= 0 ? "wt-pos" : "wt-neg"}
                  >
                    {formatCurrencyUSD(fillsSummary.pnl)}
                  </strong>
                </span>
              </div>
            )}
            <table className="trd-dock-table">
              <thead>
                <tr>
                  <SortHeader col="time" label="Time" />
                  <th>{t("Venue")}</th>
                  <SortHeader col="symbol" label="Symbol" />
                  <th>{t("Side")}</th>
                  <th>{t("Role")}</th>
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
                      {f.venueId === "solana" &&
                      f.solMint &&
                      onSelectSolanaChartToken ? (
                        <button
                          type="button"
                          className="trd-link-btn mono"
                          onClick={() =>
                            onSelectSolanaChartToken(f.solMint!, f.symbol)
                          }
                        >
                          <strong>{f.symbol}</strong>
                        </button>
                      ) : onSelectSymbol &&
                        f.venueId &&
                        f.venueId !== "solana" ? (
                        <button
                          type="button"
                          className="trd-link-btn mono"
                          onClick={() => onSelectSymbol(f.venueId!, f.symbol)}
                        >
                          <strong>{f.symbol}</strong>
                        </button>
                      ) : (
                        <strong>{f.symbol}</strong>
                      )}
                    </td>
                    <td className="mono">{f.dir}</td>
                    <td className="mono">
                      {f.role ? (
                        <span className="trade-source-pill">{t(f.role)}</span>
                      ) : (
                        <span className="subtle">—</span>
                      )}
                    </td>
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
          </>
        )}
        {tab === "fills" && sortedFills.length === 0 && (
          <p className="subtle trd-dock-empty">{t("No recent fills")}</p>
        )}

        {tab === "funding" && (
          <>
            {fundingSummary.count > 0 && (
              <div className="trd-dock-subsummary mono">
                <span>
                  {t("Payments")}: <strong>{fundingSummary.count}</strong>
                </span>
                <span>
                  {t("Net Funding")}:{" "}
                  <strong
                    className={fundingSummary.net >= 0 ? "wt-pos" : "wt-neg"}
                  >
                    {formatCurrencyUSD(fundingSummary.net)}
                  </strong>
                </span>
              </div>
            )}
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
          </>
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
    mint?: string;
    side: string;
    amountHuman: string;
    priceUsd?: number;
    feeUsd?: number;
    status: string;
    txSignature?: string;
  }>,
  sortCol: string,
  sortDir: SortDir,
  venueId = "hyperliquid",
  venueLabel = "Hyperliquid",
  solanaCluster?: string,
) {
  const solClusterQ = solanaCluster === "devnet" ? "?cluster=devnet" : "";
  const rows: Array<{
    key: string;
    time: number;
    venueId?: string;
    venueLabel: string;
    symbol: string;
    solMint?: string;
    dir: string;
    role?: "Maker" | "Taker";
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
      venueId,
      venueLabel,
      symbol: f.coin,
      dir: f.dir || f.side,
      role:
        typeof f.crossed === "boolean"
          ? ((f.crossed ? "Taker" : "Maker") as "Maker" | "Taker")
          : undefined,
      price: Number(f.px) || 0,
      size: Number(f.sz) || 0,
      feeUsd: Number(f.fee) || 0,
      pnlUsd: Number(f.closedPnl) || 0,
    })),
    ...paperFills.map((pf) => ({
      key: `pf-${pf.id}`,
      time: pf.createdAt,
      venueId: pf.venue,
      venueLabel: `Paper · ${venueDisplayName(pf.venue)}`,
      symbol: pf.symbol,
      dir: pf.side.toUpperCase(),
      role: (pf.liquidity === "maker" ? "Maker" : "Taker") as "Maker" | "Taker",
      price: pf.price,
      size: pf.quantity,
      feeUsd: pf.feeUsd,
      pnlUsd: pf.realizedPnlUsd,
    })),
    ...solanaFills.map((sf) => ({
      key: `sf-${sf.id}`,
      time: sf.time,
      venueId: "solana",
      venueLabel: `Solana (${sf.status})`,
      symbol: sf.symbol,
      solMint: sf.mint,
      dir: sf.side,
      role: "Taker" as const,
      price: sf.priceUsd ?? 0,
      size: Number(sf.amountHuman) || 0,
      sizeLabel: sf.amountHuman,
      feeUsd: sf.feeUsd ?? 0,
      pnlUsd: 0,
      txHref: sf.txSignature
        ? `https://solscan.io/tx/${encodeURIComponent(sf.txSignature)}${solClusterQ}`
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

function classifyHistoricalOrderStatus(rawStatus: string): {
  label: string;
  tone: "pos" | "neg" | "muted";
} {
  const clean = (rawStatus || "").trim();
  const low = clean.toLowerCase();
  if (
    low === "filled" ||
    low === "executed" ||
    low === "completed" ||
    low === "triggered"
  ) {
    return {
      label: low === "triggered" ? "Triggered" : "Filled",
      tone: "pos",
    };
  }
  if (
    low.includes("reject") ||
    low === "failed" ||
    low === "killed" ||
    low === "margincanceled" ||
    low === "liquidatedcanceled"
  ) {
    return {
      label:
        low === "margincanceled"
          ? "Margin Cancel"
          : low === "killed"
            ? "Killed"
            : low === "failed"
              ? "Failed"
              : "Rejected",
      tone: "neg",
    };
  }
  if (low === "expired") {
    return { label: "Expired", tone: "muted" };
  }
  if (low.includes("cancel")) {
    return { label: "Cancelled", tone: "muted" };
  }
  return { label: clean || "Closed", tone: "muted" };
}

function useMemoOrderHistoryRows(
  venueOrderHistory: readonly VenueHistoricalOrder[],
  allPlans: readonly TradeOrderPlan[],
  solanaTriggers: readonly SolanaTrigger[],
  sortCol: string,
  sortDir: SortDir,
  isSelectedVenueApi: boolean,
  venueId: string,
  venueLabel: string,
  szDecimalsBySymbol: ReadonlyMap<string, number>,
) {
  return useMemo(() => {
    const rows: Array<{
      key: string;
      time: number;
      venueId?: string;
      venueLabel: string;
      symbol: string;
      solMint?: string;
      side: "buy" | "sell";
      orderTypeLabel: string;
      reduceOnly?: boolean;
      price: number;
      filledSize: number;
      origSize: number;
      sizeDisplay: string;
      statusLabel: string;
      statusTone: "pos" | "neg" | "muted";
    }> = [];

    for (let idx = 0; idx < venueOrderHistory.length; idx++) {
      const o = venueOrderHistory[idx];
      const st = classifyHistoricalOrderStatus(o.status);
      const origSz = Number(o.origSz || o.sz || 0) || 0;
      const remSz = Number(o.sz || 0) || 0;
      const filledSz =
        st.tone === "pos" && origSz > 0 ? origSz : Math.max(0, origSz - remSz);
      const szDec = szDecimalsBySymbol.get((o.coin || "").trim().toUpperCase());
      const side: "buy" | "sell" =
        (o.side || "").toUpperCase() === "B" ||
        (o.side || "").toLowerCase() === "buy"
          ? "buy"
          : "sell";
      const limitPx = Number(o.limitPx || 0) || 0;
      const trigPx = Number(o.triggerPx || 0) || 0;
      const effPx = limitPx > 0 ? limitPx : trigPx;
      const typeParts = [
        o.orderType || (o.isTrigger ? "Trigger" : "Limit"),
        o.tif || "",
      ].filter(Boolean);
      rows.push({
        key: `vh-${o.oid || idx}-${o.statusTimestamp || o.timestamp}-${idx}`,
        time: o.statusTimestamp || o.timestamp || 0,
        venueId,
        venueLabel,
        symbol: o.coin,
        side,
        orderTypeLabel: typeParts.join(" · "),
        reduceOnly: Boolean(o.reduceOnly),
        price: effPx,
        filledSize: filledSz,
        origSize: origSz,
        sizeDisplay:
          origSz > 0
            ? `${formatSizeWithDecimals(filledSz, szDec)} / ${formatSizeWithDecimals(origSz, szDec)}`
            : "—",
        statusLabel: st.label,
        statusTone: st.tone,
      });
    }

    const activeStatuses = new Set(["active", "pending", "queued", "running"]);
    if (!isSelectedVenueApi) {
      for (const pl of allPlans) {
        const stLow = (pl.status || "").trim().toLowerCase();
        if (activeStatuses.has(stLow)) continue;
        const st = classifyHistoricalOrderStatus(pl.status);
        const effPx =
          pl.avgFillPrice && pl.avgFillPrice > 0
            ? pl.avgFillPrice
            : pl.entryPrice && pl.entryPrice > 0
              ? pl.entryPrice
              : pl.triggerPrice || 0;
        const origSz = pl.quantity || 0;
        const filledSz =
          pl.filledQty && pl.filledQty > 0
            ? pl.filledQty
            : st.tone === "pos"
              ? origSz
              : 0;
        const szDec = szDecimalsBySymbol.get(
          (pl.symbol || "").trim().toUpperCase(),
        );
        rows.push({
          key: `pl-${pl.id}`,
          time: pl.updatedAt || pl.createdAt || 0,
          venueId: pl.venue,
          venueLabel: pl.simulated
            ? `Paper · ${venueDisplayName(pl.venue)}`
            : venueDisplayName(pl.venue),
          symbol: pl.symbol,
          side: pl.side === "sell" ? "sell" : "buy",
          orderTypeLabel: strategyDisplayName(pl.strategy),
          reduceOnly: Boolean(pl.reduceOnly),
          price: effPx,
          filledSize: filledSz,
          origSize: origSz,
          sizeDisplay:
            origSz > 0
              ? `${formatSizeWithDecimals(filledSz, szDec)} / ${formatSizeWithDecimals(origSz, szDec)}`
              : "—",
          statusLabel: st.label,
          statusTone: st.tone,
        });
      }
    }

    const activeSolStatuses = new Set([
      "active",
      "waiting_entry",
      "armed_exit",
      "paused",
    ]);
    for (const tr of solanaTriggers) {
      const stLow = (tr.status || "").trim().toLowerCase();
      if (activeSolStatuses.has(stLow)) continue;
      const st = classifyHistoricalOrderStatus(tr.status);
      const px = tr.lastPriceUsd || tr.entryPriceUsd || tr.targetPriceUsd || 0;
      const amt = tr.amountHuman || "";
      rows.push({
        key: `st-${tr.id}`,
        time: tr.updatedAt || tr.createdAt || 0,
        venueId: "solana",
        venueLabel: "Solana",
        symbol:
          tr.outputSymbol && tr.inputSymbol
            ? `${tr.inputSymbol}→${tr.outputSymbol}`
            : tr.outputSymbol || tr.inputSymbol || "SOL",
        solMint: tr.trackMint || tr.outputMint || tr.inputMint,
        side:
          tr.inputSymbol === "SOL" ||
          tr.inputSymbol === "USDC" ||
          tr.inputSymbol === "USDT"
            ? "buy"
            : "sell",
        orderTypeLabel: tr.kind.toUpperCase().replace(/_/g, " "),
        price: px,
        filledSize: st.tone === "pos" ? Number(amt) || 0 : 0,
        origSize: Number(amt) || 0,
        sizeDisplay: amt || "—",
        statusLabel: st.label,
        statusTone: st.tone,
      });
    }

    if (sortCol === "default") {
      return sortDockRows(rows, (r) => r.time, "desc");
    }
    return sortDockRows(
      rows,
      (r) => {
        if (sortCol === "symbol") return r.symbol;
        if (sortCol === "side") return r.side;
        if (sortCol === "price") return r.price;
        if (sortCol === "size") return r.origSize;
        if (sortCol === "status") return r.statusLabel;
        return r.time;
      },
      sortDir,
    );
  }, [
    venueOrderHistory,
    allPlans,
    solanaTriggers,
    sortCol,
    sortDir,
    isSelectedVenueApi,
    venueId,
    venueLabel,
    szDecimalsBySymbol,
  ]);
}
