import { matchInstrumentSymbol } from "../../market-data";
import type {
  SolanaTrigger,
  TradeOrderPlan,
  TradePaperPosition,
} from "../../trade-engine";
import type { VenueOpenOrder, VenuePosition } from "../../wallets";

function venueOrderIds(venueOrders: readonly VenueOpenOrder[]) {
  const liveVenueOrderIds = new Set<string>();
  for (const vo of venueOrders) {
    const oid = String(vo.orderId || "").trim();
    const cid = String(vo.clientOrderId || "").trim();
    if (oid) liveVenueOrderIds.add(oid);
    if (cid) liveVenueOrderIds.add(cid);
  }
  return liveVenueOrderIds;
}

export function countVenueOrders(
  accountId: string,
  orders: readonly VenueOpenOrder[],
  plans: readonly TradeOrderPlan[],
) {
  const linked = venueOrderIds(orders);
  return (
    orders.length +
    plans.filter(
      (plan) =>
        plan.accountId === accountId &&
        !plan.simulated &&
        ["active", "pending", "queued"].includes(plan.status) &&
        !linked.has(plan.venueOrderId?.trim() ?? ""),
    ).length
  );
}

function normalizeVenueBase(v?: string): string {
  return (v ?? "")
    .trim()
    .toLowerCase()
    .replace(/_testnet$/, "");
}

export interface OrderbookOwnOrderItem {
  id: string;
  kind: "venue_order" | "trade_plan" | "paper_tpsl" | "position";
  tag: "LMT" | "TP" | "SL" | "STOP" | "POS";
  side: "buy" | "sell";
  price: number;
  quantity: number;
  symbol: string;
  orderId?: string;
  cancellable: boolean;
}

export interface OrderbookRowOwnMatch {
  primary: OrderbookOwnOrderItem;
  cancellableOrder: OrderbookOwnOrderItem | null;
  totalOrderQty: number;
  orderCount: number;
  hasRestingOrder: boolean;
  isBuy: boolean;
  badgeLabel: string;
}

export function formatCompactOwnQty(qty: number): string {
  if (!Number.isFinite(qty) || qty <= 0) return "";
  const abs = Math.abs(qty);
  if (abs >= 1_000_000) return `${(abs / 1_000_000).toFixed(1)}M`;
  if (abs >= 10_000) return `${(abs / 1_000).toFixed(1)}K`;
  if (abs >= 100) return abs.toFixed(1).replace(/\.0$/, "");
  if (abs >= 1) return abs.toFixed(2).replace(/\.?0+$/, "");
  if (abs >= 0.01) return abs.toFixed(3).replace(/\.?0+$/, "");
  if (abs >= 0.0001) return abs.toFixed(5).replace(/\.?0+$/, "");
  return abs.toFixed(6).replace(/\.?0+$/, "");
}

function classifyVenueOrderTag(
  vo: VenueOpenOrder,
): "LMT" | "TP" | "SL" | "STOP" {
  const otLow = (vo.orderType || "").toLowerCase();
  const isTakeProfit =
    otLow.includes("take profit") ||
    otLow.includes("take-profit") ||
    otLow.includes("take_profit") ||
    otLow === "tp" ||
    otLow.includes(" tp");
  const isStopLoss =
    otLow.includes("stop-loss") ||
    otLow.includes("stop_loss") ||
    otLow.includes("stop loss") ||
    otLow.includes("stop") ||
    otLow === "sl" ||
    otLow.includes(" sl");
  const isTrigger = Boolean(
    vo.isTrigger ||
    vo.isPositionTpsl ||
    isTakeProfit ||
    isStopLoss ||
    otLow.includes("trigger") ||
    otLow.includes("tpsl"),
  );
  if (!isTrigger) return "LMT";
  if (isTakeProfit) return "TP";
  if (isStopLoss) return "SL";
  return "STOP";
}

export function collectOrderbookOwnItems(params: {
  venue: string;
  symbol: string;
  paperPositions: readonly TradePaperPosition[];
  venuePositions: readonly VenuePosition[];
  venueOrders: readonly VenueOpenOrder[];
  tradePlans: readonly TradeOrderPlan[];
  pendingCancelIds?: ReadonlySet<string>;
}): OrderbookOwnOrderItem[] {
  const {
    venue,
    symbol,
    paperPositions,
    venuePositions,
    venueOrders,
    tradePlans,
    pendingCancelIds,
  } = params;
  const venueBase = normalizeVenueBase(venue);
  const symMatch = (targetSym: string) =>
    matchInstrumentSymbol(venueBase, symbol, targetSym);
  const items: OrderbookOwnOrderItem[] = [];
  const liveVenueOrderIds = venueOrderIds(venueOrders);

  for (const vo of venueOrders) {
    const oid = String(vo.orderId || "").trim();
    const tag = classifyVenueOrderTag(vo);
    const px =
      tag !== "LMT" && vo.triggerPrice && vo.triggerPrice > 0
        ? vo.triggerPrice
        : vo.price;
    if (!(px > 0) || !symMatch(vo.symbol) || pendingCancelIds?.has(oid)) {
      continue;
    }
    items.push({
      id: `vo:${oid}`,
      kind: "venue_order",
      tag,
      side: vo.side.toLowerCase() === "buy" ? "buy" : "sell",
      price: px,
      quantity: vo.quantity,
      symbol: vo.symbol,
      orderId: oid,
      cancellable: oid !== "",
    });
  }

  for (const pl of tradePlans) {
    const isOpenPlan =
      pl.status === "active" ||
      pl.status === "pending" ||
      pl.status === "queued";
    if (!isOpenPlan || !symMatch(pl.symbol) || pendingCancelIds?.has(pl.id)) {
      continue;
    }
    const vid = String(pl.venueOrderId || "").trim();
    if (!pl.simulated && vid && liveVenueOrderIds.has(vid)) {
      continue;
    }
    const entryPx = pl.entryPrice ?? pl.triggerPrice ?? 0;
    const isBuy = pl.side === "buy";
    if (entryPx > 0) {
      items.push({
        id: `pl:${pl.id}:entry`,
        kind: "trade_plan",
        tag: "LMT",
        side: isBuy ? "buy" : "sell",
        price: entryPx,
        quantity: pl.quantity,
        symbol: pl.symbol,
        orderId: pl.id,
        cancellable: true,
      });
    }
    if ((pl.targetPrice ?? 0) > 0) {
      items.push({
        id: `pl:${pl.id}:tp`,
        kind: "trade_plan",
        tag: "TP",
        side: isBuy ? "sell" : "buy",
        price: pl.targetPrice!,
        quantity: pl.quantity,
        symbol: pl.symbol,
        orderId: pl.id,
        cancellable: true,
      });
    }
    if ((pl.stopPrice ?? 0) > 0) {
      items.push({
        id: `pl:${pl.id}:sl`,
        kind: "trade_plan",
        tag: "SL",
        side: isBuy ? "sell" : "buy",
        price: pl.stopPrice!,
        quantity: pl.quantity,
        symbol: pl.symbol,
        orderId: pl.id,
        cancellable: true,
      });
    }
  }

  for (const p of paperPositions) {
    if (p.status !== "open" || !(p.quantity > 0) || !symMatch(p.symbol)) {
      continue;
    }
    const isBuy = p.side === "buy";
    if (p.entryPrice > 0) {
      items.push({
        id: `pp:${p.id}:entry`,
        kind: "position",
        tag: "POS",
        side: isBuy ? "buy" : "sell",
        price: p.entryPrice,
        quantity: p.quantity,
        symbol: p.symbol,
        cancellable: false,
      });
    }
    if ((p.targetPrice ?? 0) > 0) {
      items.push({
        id: `pp:${p.id}:tp`,
        kind: "paper_tpsl",
        tag: "TP",
        side: isBuy ? "sell" : "buy",
        price: p.targetPrice!,
        quantity: p.quantity,
        symbol: p.symbol,
        cancellable: false,
      });
    }
    if ((p.stopPrice ?? 0) > 0) {
      items.push({
        id: `pp:${p.id}:sl`,
        kind: "paper_tpsl",
        tag: "SL",
        side: isBuy ? "sell" : "buy",
        price: p.stopPrice!,
        quantity: p.quantity,
        symbol: p.symbol,
        cancellable: false,
      });
    }
  }

  for (const vp of venuePositions) {
    if (!(vp.quantity > 0) || !symMatch(vp.symbol) || !(vp.entryPrice > 0)) {
      continue;
    }
    const isBuy =
      vp.side.toLowerCase() === "long" || vp.side.toLowerCase() === "buy";
    items.push({
      id: `vp:${vp.symbol}`,
      kind: "position",
      tag: "POS",
      side: isBuy ? "buy" : "sell",
      price: vp.entryPrice,
      quantity: vp.quantity,
      symbol: vp.symbol,
      cancellable: false,
    });
  }

  return items;
}

const ITEM_PRIORITY: Record<OrderbookOwnOrderItem["kind"], number> = {
  venue_order: 4,
  trade_plan: 3,
  paper_tpsl: 2,
  position: 1,
};

export function matchOrderbookRowOwnOrders(
  levelPrice: number,
  halfBand: number,
  items: readonly OrderbookOwnOrderItem[],
  rowSide?: "bid" | "ask",
): OrderbookRowOwnMatch | null {
  const matched: OrderbookOwnOrderItem[] = [];
  for (const item of items) {
    if (Math.abs(item.price - levelPrice) <= halfBand) {
      matched.push(item);
    }
  }
  if (matched.length === 0) return null;

  matched.sort((a, b) => {
    // Prefer items matching the side of the ladder row when bids/asks are close,
    // then higher priority kind (cancellable resting orders before position markers).
    if (rowSide) {
      const aMatch =
        (rowSide === "bid" && a.side === "buy") ||
        (rowSide === "ask" && a.side === "sell");
      const bMatch =
        (rowSide === "bid" && b.side === "buy") ||
        (rowSide === "ask" && b.side === "sell");
      if (aMatch !== bMatch) return aMatch ? -1 : 1;
    }
    const pDiff = ITEM_PRIORITY[b.kind] - ITEM_PRIORITY[a.kind];
    if (pDiff !== 0) return pDiff;
    return Math.abs(a.price - levelPrice) - Math.abs(b.price - levelPrice);
  });

  const primary = matched[0];
  const restingOrders = matched.filter((m) => m.kind !== "position");
  const cancellableOrder = matched.find((m) => m.cancellable) ?? null;
  const totalOrderQty = restingOrders.reduce((acc, m) => acc + m.quantity, 0);
  const qtyText = formatCompactOwnQty(
    restingOrders.length > 0 ? totalOrderQty : primary.quantity,
  );
  const extraCount =
    restingOrders.length > 1 ? ` +${restingOrders.length - 1}` : "";
  const badgeLabel =
    primary.tag === "POS"
      ? `POS ${primary.side === "buy" ? "L" : "S"}${qtyText ? ` ${qtyText}` : ""}`
      : `${primary.tag}${qtyText ? ` ${qtyText}` : ""}${extraCount}`;

  return {
    primary,
    cancellableOrder,
    totalOrderQty,
    orderCount: restingOrders.length,
    hasRestingOrder: restingOrders.length > 0,
    isBuy: primary.side === "buy",
    badgeLabel,
  };
}

export function canSnapToBreakeven(
  entryPrice: number,
  currentSlPrice?: number,
  opts?: { side?: "buy" | "sell" | "long" | "short"; markPrice?: number },
): boolean {
  if (!Number.isFinite(entryPrice) || entryPrice <= 0) return false;
  const tol = Math.max(entryPrice * 1e-6, 1e-8);
  if (
    typeof currentSlPrice === "number" &&
    Number.isFinite(currentSlPrice) &&
    currentSlPrice > 0
  ) {
    if (Math.abs(currentSlPrice - entryPrice) <= tol) {
      return false;
    }
  }
  if (
    opts?.side &&
    typeof opts.markPrice === "number" &&
    Number.isFinite(opts.markPrice) &&
    opts.markPrice > 0
  ) {
    const isLong = opts.side === "buy" || opts.side === "long";
    if (isLong && opts.markPrice <= entryPrice + tol) {
      return false;
    }
    if (!isLong && opts.markPrice >= entryPrice - tol) {
      return false;
    }
  }
  return true;
}

export function findVenuePositionTpSl(
  venueOrders: readonly VenueOpenOrder[],
  venue: string,
  symbol: string,
): { tpPrice?: number; slPrice?: number } {
  const venueBase = normalizeVenueBase(venue);
  let tpPrice: number | undefined;
  let slPrice: number | undefined;
  for (const vo of venueOrders) {
    if (!matchInstrumentSymbol(venueBase, symbol, vo.symbol)) continue;
    const tag = classifyVenueOrderTag(vo);
    const px =
      vo.triggerPrice && vo.triggerPrice > 0 ? vo.triggerPrice : vo.price;
    if (!(px > 0)) continue;
    if (tag === "TP" && tpPrice === undefined) {
      tpPrice = px;
    } else if (tag === "SL" && slPrice === undefined) {
      slPrice = px;
    }
  }
  return { tpPrice, slPrice };
}

export function formatDragTpSlTitle(params: {
  kind: "tp" | "sl";
  dragPrice: number;
  entryPrice: number;
  quantity: number;
  positionSide: "long" | "short";
  oppositeBoundPrice?: number;
}): string {
  const {
    kind,
    dragPrice,
    entryPrice,
    quantity,
    positionSide,
    oppositeBoundPrice,
  } = params;
  const tag = kind === "tp" ? "TP" : "SL";
  if (
    !Number.isFinite(dragPrice) ||
    dragPrice <= 0 ||
    !Number.isFinite(entryPrice) ||
    entryPrice <= 0 ||
    !Number.isFinite(quantity) ||
    quantity <= 0
  ) {
    return tag;
  }

  const pnl =
    (positionSide === "long"
      ? dragPrice - entryPrice
      : entryPrice - dragPrice) * quantity;
  const absPnl = Math.abs(pnl);
  const sign = pnl >= 0 ? "+" : "-";
  const pnlStr =
    absPnl >= 1000
      ? `${sign}$${absPnl.toLocaleString("en-US", { maximumFractionDigits: 0 })}`
      : `${sign}$${absPnl.toFixed(2)}`;

  let rrSuffix = "";
  if (
    typeof oppositeBoundPrice === "number" &&
    Number.isFinite(oppositeBoundPrice) &&
    oppositeBoundPrice > 0
  ) {
    if (kind === "tp") {
      const riskPerUnit =
        positionSide === "long"
          ? entryPrice - oppositeBoundPrice
          : oppositeBoundPrice - entryPrice;
      const rewardPerUnit =
        positionSide === "long"
          ? dragPrice - entryPrice
          : entryPrice - dragPrice;
      if (riskPerUnit > 0 && rewardPerUnit > 0) {
        rrSuffix = ` (${(rewardPerUnit / riskPerUnit).toFixed(2)}R)`;
      }
    } else {
      const riskPerUnit =
        positionSide === "long"
          ? entryPrice - dragPrice
          : dragPrice - entryPrice;
      const rewardPerUnit =
        positionSide === "long"
          ? oppositeBoundPrice - entryPrice
          : entryPrice - oppositeBoundPrice;
      if (riskPerUnit > 0 && rewardPerUnit > 0) {
        rrSuffix = ` (${(rewardPerUnit / riskPerUnit).toFixed(2)}R)`;
      }
    }
  }

  return `${tag} ${pnlStr}${rrSuffix}`;
}

export interface ChartOrderPillItem {
  key: string;
  kind: "venue_order" | "trade_plan" | "paper_tpsl" | "solana_trigger";
  price: number;
  label: string;
  qtyText: string;
  tone: "long" | "short" | "tp" | "sl" | "neutral";
  draggable?: boolean;
  cancellable: boolean;
  cancelId?: string;
  symbol: string;
}

export function formatSolanaTriggerPillLabel(trig: SolanaTrigger): {
  label: string;
  tone: ChartOrderPillItem["tone"];
} {
  const k = (trig.kind || "").trim().toLowerCase();
  const dir = (trig.direction || "").trim().toLowerCase();
  if (k === "take_profit") return { label: "TP", tone: "tp" };
  if (k === "stop_loss") return { label: "SL", tone: "sl" };
  if (k === "trailing_stop") return { label: "TRAIL", tone: "sl" };
  if (k === "dca") return { label: "DCA", tone: "long" };
  if (k === "grid") return { label: "GRID", tone: "neutral" };
  if (k === "ladder") return { label: "SCALE", tone: "long" };
  if (k === "otoco") {
    return {
      label: dir === "above" ? "BRK S" : "BRK B",
      tone: dir === "above" ? "short" : "long",
    };
  }
  if (k === "limit") {
    return {
      label: dir === "above" ? "LMT S" : "LMT B",
      tone: dir === "above" ? "short" : "long",
    };
  }
  return { label: "TRIG", tone: dir === "above" ? "short" : "long" };
}

export function formatPlanPillLabel(
  strategy: string,
  isBuy: boolean,
  isSpot: boolean,
): string {
  const dirShort = isSpot ? (isBuy ? "B" : "S") : isBuy ? "L" : "S";
  switch (strategy.trim().toLowerCase()) {
    case "limit":
      return `LMT ${dirShort}`;
    case "bracket":
      return `BRK ${dirShort}`;
    case "stop_market":
      return `STOP ${dirShort}`;
    case "stop_limit":
      return "STP LMT";
    case "chase_limit":
      return `CHASE ${dirShort}`;
    case "iceberg":
      return `ICE ${dirShort}`;
    case "trailing_pct":
    case "trailing_atr":
      return `TRAIL ${dirShort}`;
    case "oco":
      return `OCO ${dirShort}`;
    case "dca":
      return `DCA ${dirShort}`;
    case "twap":
      return `TWAP ${dirShort}`;
    case "scaled":
      return `SCALE ${dirShort}`;
    case "grid":
      return `GRID ${dirShort}`;
    default:
      return `ORD ${dirShort}`;
  }
}

export function buildChartOrderPillItems(params: {
  venue: string;
  symbol: string;
  coinId?: string;
  isSpot: boolean;
  showOrders: boolean;
  showTpSl: boolean;
  refPrice: number;
  paperPositions: readonly TradePaperPosition[];
  venueOrders: readonly VenueOpenOrder[];
  tradePlans: readonly TradeOrderPlan[];
  solanaTriggers?: readonly SolanaTrigger[];
  priceMode?: "price" | "mcap";
  supply?: number;
  maxPills?: number;
}): ChartOrderPillItem[] {
  const {
    venue,
    symbol,
    coinId,
    isSpot,
    showOrders,
    showTpSl,
    refPrice,
    paperPositions,
    venueOrders,
    tradePlans,
    solanaTriggers = [],
    priceMode = "price",
    supply = 0,
    maxPills = 10,
  } = params;
  const venueBase = normalizeVenueBase(venue);
  const symMatch = (targetSym?: string, targetVenue?: string) => {
    if (!targetSym || !symbol) return false;
    const tv = normalizeVenueBase(targetVenue);
    if (tv && tv !== venueBase) return false;
    return matchInstrumentSymbol(venueBase, symbol, targetSym, coinId);
  };

  const out: ChartOrderPillItem[] = [];
  const liveVenueOrderIds = venueOrderIds(venueOrders);
  const linkedPlanByVenueId = new Map<string, TradeOrderPlan>();

  for (const pl of tradePlans) {
    if (pl.status !== "active" || pl.simulated) continue;
    const vid = String(pl.venueOrderId || "").trim();
    if (vid && liveVenueOrderIds.has(vid)) {
      linkedPlanByVenueId.set(vid, pl);
    }
  }

  for (const vo of venueOrders) {
    const tag = classifyVenueOrderTag(vo);
    const isTrigger = tag !== "LMT";
    if (isTrigger && !showTpSl) continue;
    if (!isTrigger && !showOrders) continue;
    const px =
      isTrigger && vo.triggerPrice && vo.triggerPrice > 0
        ? vo.triggerPrice
        : vo.price;
    const ordVenue = normalizeVenueBase(vo.venue || "hyperliquid");
    if (!(px > 0) || !symMatch(vo.symbol, ordVenue)) continue;
    const isBuy = vo.side.toLowerCase() === "buy";
    const linked =
      linkedPlanByVenueId.get(String(vo.orderId || "").trim()) ??
      linkedPlanByVenueId.get(String(vo.clientOrderId || "").trim());
    const label = isTrigger
      ? tag === "TP"
        ? "TP"
        : tag === "SL"
          ? "SL"
          : `STOP ${isSpot ? (isBuy ? "B" : "S") : isBuy ? "L" : "S"}`
      : formatPlanPillLabel(linked?.strategy || "limit", isBuy, isSpot);
    const tone: ChartOrderPillItem["tone"] = isTrigger
      ? tag === "TP"
        ? "tp"
        : "sl"
      : isBuy
        ? "long"
        : "short";
    out.push({
      key: `vo:${vo.orderId}`,
      kind: "venue_order",
      price: px,
      label,
      qtyText: formatCompactOwnQty(vo.quantity),
      tone,
      draggable: true,
      cancellable: Boolean(String(vo.orderId || "").trim()),
      cancelId: String(vo.orderId || "").trim() || undefined,
      symbol: vo.symbol,
    });
  }

  for (const pl of tradePlans) {
    if (pl.status !== "active" || !symMatch(pl.symbol, pl.venue)) continue;
    if (
      !pl.simulated &&
      liveVenueOrderIds.has(String(pl.venueOrderId || "").trim())
    ) {
      continue;
    }
    const isBuy = pl.side === "buy";
    const strat = (pl.strategy || "limit").trim().toLowerCase();
    const canDragPlan = Boolean(pl.simulated);
    const qtyText = formatCompactOwnQty(pl.quantity);
    const hasGridBounds =
      (strat === "grid" || strat === "scaled") &&
      (pl.gridLower ?? 0) > 0 &&
      (pl.gridUpper ?? 0) > 0;

    if (hasGridBounds && showOrders) {
      const lo = Math.min(pl.gridLower!, pl.gridUpper!);
      const hi = Math.max(pl.gridLower!, pl.gridUpper!);
      const prefix = strat === "grid" ? "GRID" : "SCALE";
      out.push({
        key: `pl:${pl.id}:gridUpper`,
        kind: "trade_plan",
        price: hi,
        label: `${prefix} HI`,
        qtyText,
        tone: "short",
        draggable: canDragPlan,
        cancellable: true,
        cancelId: pl.id,
        symbol: pl.symbol,
      });
      out.push({
        key: `pl:${pl.id}:gridLower`,
        kind: "trade_plan",
        price: lo,
        label: `${prefix} LO`,
        qtyText,
        tone: "long",
        draggable: canDragPlan,
        cancellable: true,
        cancelId: pl.id,
        symbol: pl.symbol,
      });
    } else if (strat === "stop_limit") {
      const entryPx = pl.entryPrice ?? 0;
      const trigPx = pl.triggerPrice ?? 0;
      if (showOrders && entryPx > 0) {
        out.push({
          key: `pl:${pl.id}:entry`,
          kind: "trade_plan",
          price: entryPx,
          label: "STP LMT",
          qtyText,
          tone: isBuy ? "long" : "short",
          draggable: canDragPlan,
          cancellable: true,
          cancelId: pl.id,
          symbol: pl.symbol,
        });
      }
      if (
        (showOrders || showTpSl) &&
        trigPx > 0 &&
        Math.abs(trigPx - entryPx) > 1e-9
      ) {
        out.push({
          key: `pl:${pl.id}:trigger`,
          kind: "trade_plan",
          price: trigPx,
          label: "TRIG",
          qtyText,
          tone: isBuy ? "long" : "short",
          draggable: canDragPlan,
          cancellable: true,
          cancelId: pl.id,
          symbol: pl.symbol,
        });
      }
    } else if (strat === "trailing_pct" || strat === "trailing_atr") {
      if (showTpSl && (pl.trailingStopPrice ?? 0) > 0) {
        out.push({
          key: `pl:${pl.id}:trailingStop`,
          kind: "trade_plan",
          price: pl.trailingStopPrice!,
          label: "TRAIL",
          qtyText,
          tone: "sl",
          draggable: canDragPlan,
          cancellable: true,
          cancelId: pl.id,
          symbol: pl.symbol,
        });
      } else if ((showOrders || showTpSl) && (pl.triggerPrice ?? 0) > 0) {
        out.push({
          key: `pl:${pl.id}:trigger`,
          kind: "trade_plan",
          price: pl.triggerPrice!,
          label: formatPlanPillLabel(pl.strategy, isBuy, isSpot),
          qtyText,
          tone: isBuy ? "long" : "short",
          draggable: canDragPlan,
          cancellable: true,
          cancelId: pl.id,
          symbol: pl.symbol,
        });
      }
    } else {
      const entryPx = pl.entryPrice ?? 0;
      const trigPx = pl.triggerPrice ?? 0;
      const primaryPx = entryPx > 0 ? entryPx : trigPx > 0 ? trigPx : 0;
      const isTriggerOnly = !(entryPx > 0) && trigPx > 0;
      const entryAlreadyFilled =
        !isTriggerOnly &&
        (pl.filledQty ?? 0) > 0 &&
        (strat === "bracket" || strat === "dca" || strat === "twap");
      if (
        primaryPx > 0 &&
        (isTriggerOnly ? showOrders || showTpSl : showOrders)
      ) {
        out.push({
          key: isTriggerOnly ? `pl:${pl.id}:trigger` : `pl:${pl.id}:entry`,
          kind: "trade_plan",
          price: primaryPx,
          label: formatPlanPillLabel(pl.strategy, isBuy, isSpot),
          qtyText,
          tone: isBuy ? "long" : "short",
          draggable: canDragPlan && !entryAlreadyFilled,
          cancellable: true,
          cancelId: pl.id,
          symbol: pl.symbol,
        });
      }
    }
    if (showTpSl && (pl.targetPrice ?? 0) > 0) {
      out.push({
        key: `pl:${pl.id}:tp`,
        kind: "trade_plan",
        price: pl.targetPrice!,
        label: "TP",
        qtyText,
        tone: "tp",
        draggable: canDragPlan,
        cancellable: true,
        cancelId: pl.id,
        symbol: pl.symbol,
      });
    }
    if (showTpSl && (pl.stopPrice ?? 0) > 0) {
      out.push({
        key: `pl:${pl.id}:sl`,
        kind: "trade_plan",
        price: pl.stopPrice!,
        label: "SL",
        qtyText,
        tone: "sl",
        draggable: canDragPlan,
        cancellable: true,
        cancelId: pl.id,
        symbol: pl.symbol,
      });
    }
  }

  if (showTpSl) {
    for (const pos of paperPositions) {
      if (pos.status !== "open" || !(pos.quantity > 0)) continue;
      if (!symMatch(pos.symbol, pos.venue)) continue;
      if ((pos.targetPrice ?? 0) > 0) {
        out.push({
          key: `pp:${pos.id}:tp`,
          kind: "paper_tpsl",
          price: pos.targetPrice!,
          label: "TP",
          qtyText: formatCompactOwnQty(pos.quantity),
          tone: "tp",
          draggable: true,
          cancellable: false,
          symbol: pos.symbol,
        });
      }
      if ((pos.stopPrice ?? 0) > 0) {
        out.push({
          key: `pp:${pos.id}:sl`,
          kind: "paper_tpsl",
          price: pos.stopPrice!,
          label: "SL",
          qtyText: formatCompactOwnQty(pos.quantity),
          tone: "sl",
          draggable: true,
          cancellable: false,
          symbol: pos.symbol,
        });
      }
    }
  }

  if (venueBase === "solana" && solanaTriggers.length > 0) {
    const mcapMult = priceMode === "mcap" && supply > 0 ? supply : 1;
    for (const trig of solanaTriggers) {
      if (
        trig.status !== "active" &&
        trig.status !== "waiting_entry" &&
        trig.status !== "armed_exit"
      ) {
        continue;
      }
      const matched =
        matchInstrumentSymbol("solana", symbol, trig.trackMint) ||
        matchInstrumentSymbol("solana", symbol, trig.outputMint) ||
        matchInstrumentSymbol("solana", symbol, trig.inputMint);
      if (!matched) continue;
      const canDragTrig = trig.engine === "local_sovereign";
      const parsedQty = Number(trig.amountHuman);
      const qtyText =
        Number.isFinite(parsedQty) && parsedQty > 0
          ? formatCompactOwnQty(parsedQty)
          : (trig.amountHuman || "").trim();
      const primaryTarget =
        priceMode === "mcap" && (trig.targetMarketCapUsd ?? 0) > 0
          ? trig.targetMarketCapUsd!
          : (trig.targetPriceUsd ?? 0) > 0
            ? trig.targetPriceUsd! * mcapMult
            : priceMode === "price" &&
                (trig.targetMarketCapUsd ?? 0) > 0 &&
                supply > 0
              ? trig.targetMarketCapUsd! / supply
              : 0;
      const primaryMeta = formatSolanaTriggerPillLabel(trig);
      if (showOrders && primaryTarget > 0) {
        out.push({
          key: `st:${trig.id}:entry`,
          kind: "solana_trigger",
          price: primaryTarget,
          label: primaryMeta.label,
          qtyText,
          tone: primaryMeta.tone,
          draggable: canDragTrig,
          cancellable: true,
          cancelId: trig.id,
          symbol: trig.trackSymbol || symbol,
        });
      }
      if (showTpSl && (trig.takeProfitPriceUsd ?? 0) > 0) {
        out.push({
          key: `st:${trig.id}:tp`,
          kind: "solana_trigger",
          price: trig.takeProfitPriceUsd! * mcapMult,
          label: "TP",
          qtyText,
          tone: "tp",
          draggable: canDragTrig,
          cancellable: true,
          cancelId: trig.id,
          symbol: trig.trackSymbol || symbol,
        });
      }
      if (showTpSl && (trig.stopLossPriceUsd ?? 0) > 0) {
        out.push({
          key: `st:${trig.id}:sl`,
          kind: "solana_trigger",
          price: trig.stopLossPriceUsd! * mcapMult,
          label: "SL",
          qtyText,
          tone: "sl",
          draggable: canDragTrig,
          cancellable: true,
          cancelId: trig.id,
          symbol: trig.trackSymbol || symbol,
        });
      }
    }
  }

  if (out.length <= maxPills) return out;
  const anchor = refPrice > 0 ? refPrice : out[0].price;
  return [...out]
    .sort((a, b) => Math.abs(a.price - anchor) - Math.abs(b.price - anchor))
    .slice(0, maxPills);
}

export function layoutChartOrderPillTops(params: {
  entries: readonly { key: string; rawY: number; isDragging: boolean }[];
  anchorY: number | null;
  minTop: number;
  maxTop: number;
  gap?: number;
}): Map<string, number> {
  const { entries, anchorY, minTop, maxTop, gap = 22 } = params;
  const clamp = (v: number) => Math.max(minTop, Math.min(maxTop, v));
  const result = new Map<string, number>();

  const above: { key: string; rawTop: number }[] = [];
  const below: { key: string; rawTop: number }[] = [];

  for (const e of entries) {
    const rawTop = clamp(Math.round(e.rawY - 10));
    if (e.isDragging) {
      result.set(e.key, rawTop);
      continue;
    }
    if (anchorY !== null && rawTop < anchorY) {
      above.push({ key: e.key, rawTop });
    } else {
      below.push({ key: e.key, rawTop });
    }
  }

  // Stack pills above the anchor upward so higher prices (e.g. TP) never get pushed below entry.
  above.sort((a, b) => b.rawTop - a.rawTop);
  let ceiling = anchorY !== null ? anchorY - gap : maxTop;
  for (const item of above) {
    const top = clamp(Math.min(item.rawTop, ceiling));
    result.set(item.key, top);
    ceiling = top - gap;
  }

  // Stack pills at or below the anchor downward in ascending Y order (highest price first).
  below.sort((a, b) => a.rawTop - b.rawTop);
  let floor = anchorY !== null ? anchorY + gap : minTop;
  for (const item of below) {
    const top = clamp(Math.max(item.rawTop, floor));
    result.set(item.key, top);
    floor = top + gap;
  }

  return result;
}
