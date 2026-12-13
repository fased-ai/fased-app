import { matchInstrumentSymbol } from "../../market-data";
import type { TradeOrderPlan, TradePaperPosition } from "../../trade-engine";
import type { VenueOpenOrder, VenuePosition } from "../../wallets";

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
  return abs.toFixed(4).replace(/\.?0+$/, "");
}

function classifyVenueOrderTag(
  vo: VenueOpenOrder,
): "LMT" | "TP" | "SL" | "STOP" {
  const otLow = (vo.orderType || "").toLowerCase();
  const isTrigger = Boolean(
    vo.isTrigger ||
    vo.isPositionTpsl ||
    otLow.includes("stop") ||
    otLow.includes("take profit") ||
    otLow.includes("trigger") ||
    otLow.includes("tpsl"),
  );
  if (!isTrigger) return "LMT";
  if (otLow.includes("take profit") || otLow.includes("tp")) return "TP";
  if (otLow.includes("stop") || otLow.includes("sl")) return "SL";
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
  const symMatch = (targetSym: string) =>
    matchInstrumentSymbol(venue, symbol, targetSym);
  const items: OrderbookOwnOrderItem[] = [];
  const liveVenueOrderIds = new Set<string>();

  for (const vo of venueOrders) {
    const oid = String(vo.orderId || "").trim();
    if (oid) liveVenueOrderIds.add(oid);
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
  let tpPrice: number | undefined;
  let slPrice: number | undefined;
  for (const vo of venueOrders) {
    if (!matchInstrumentSymbol(venue, symbol, vo.symbol)) continue;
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
