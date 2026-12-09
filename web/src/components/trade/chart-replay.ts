import type { Candle } from "../../market-data";
import type { ScriptPlotSeries, ScriptSignalMarker } from "../../quantlab-desk";

export type ReplaySpeed = 1 | 2 | 5 | 10;

export type ReplayOrderType = "market" | "limit" | "stop";

export type ReplayPosition = {
  side: "long" | "short";
  qty: number;
  entryPrice: number;
  entryTime: number;
  stopLoss?: number;
  takeProfit?: number;
};

export type ReplayPendingOrder = {
  id: string;
  side: "buy" | "sell";
  orderType: "limit" | "stop";
  price: number;
  qty: number;
  stopLoss?: number;
  takeProfit?: number;
  createdAt: number;
};

export type ReplayFill = {
  id: string;
  side: "long" | "short";
  qty: number;
  entryPrice: number;
  exitPrice: number;
  entryTime: number;
  exitTime: number;
  pnlUsd: number;
  pnlPct: number;
  reason?: string;
};

export type ReplaySimState = {
  startingEquityUsd: number;
  realizedPnlUsd: number;
  position: ReplayPosition | null;
  pendingOrders: ReplayPendingOrder[];
  trades: ReplayFill[];
};

export type ReplayStats = {
  unrealizedPnlUsd: number;
  totalPnlUsd: number;
  equityUsd: number;
  returnPct: number;
  tradeCount: number;
  wins: number;
  losses: number;
  winRatePct: number;
  pendingCount: number;
};

export function replayIntervalMs(speed: ReplaySpeed): number {
  if (speed === 10) return 100;
  if (speed === 5) return 150;
  if (speed === 2) return 375;
  return 750;
}

export function defaultReplayStartIndex(length: number): number {
  if (length <= 0) return 0;
  if (length >= 6) {
    return Math.max(0, Math.min(length - 1, Math.floor(length * 0.55)));
  }
  return Math.max(0, length - 2);
}

/**
 * Slices candles strictly causally up through cursorIndex (inclusive).
 */
export function sliceReplayCandles(
  candles: Candle[],
  cursorIndex: number,
): Candle[] {
  if (candles.length === 0) return [];
  const end = Math.max(
    1,
    Math.min(candles.length, Math.floor(cursorIndex) + 1),
  );
  return candles.slice(0, end);
}

/**
 * Slices candles strictly <= cutoffTime for synchronized multi-timeframe replay stepping.
 */
export function sliceReplayCandlesByTime(
  candles: Candle[],
  cutoffTime: number,
): Candle[] {
  if (candles.length === 0 || !Number.isFinite(cutoffTime)) return candles;
  const sliced = candles.filter((c) => c.time <= cutoffTime);
  return sliced.length > 0 ? sliced : candles.slice(0, 1);
}

/**
 * Slices FasedScript plot series and signals up through cutoffTime so no future bar data leaks into replay.
 */
export function sliceReplayScriptData(
  times: number[],
  plots: ScriptPlotSeries[],
  signals: ScriptSignalMarker[],
  cutoffTime: number,
): {
  times: number[];
  plots: ScriptPlotSeries[];
  signals: ScriptSignalMarker[];
} {
  if (times.length === 0 || !Number.isFinite(cutoffTime)) {
    return { times: [], plots: [], signals: [] };
  }
  let end = 0;
  for (let i = 0; i < times.length; i++) {
    if (times[i] <= cutoffTime) {
      end = i + 1;
    } else {
      break;
    }
  }
  if (end === 0) {
    return { times: [], plots: [], signals: [] };
  }
  return {
    times: times.slice(0, end),
    plots: plots.map((p) => ({
      ...p,
      values: p.values.slice(0, end),
    })),
    signals: signals.map((s) => ({
      ...s,
      bars: s.bars.slice(0, end),
    })),
  };
}

export function createReplaySimState(
  startingEquityUsd = 10000,
): ReplaySimState {
  const safeStart =
    Number.isFinite(startingEquityUsd) && startingEquityUsd > 0
      ? startingEquityUsd
      : 10000;
  return {
    startingEquityUsd: safeStart,
    realizedPnlUsd: 0,
    position: null,
    pendingOrders: [],
    trades: [],
  };
}

export function executeReplayTrade(
  state: ReplaySimState,
  side: "buy" | "sell",
  qty: number,
  price: number,
  time: number,
  opts?: { stopLoss?: number; takeProfit?: number; reason?: string },
): ReplaySimState {
  if (
    !Number.isFinite(qty) ||
    qty <= 0 ||
    !Number.isFinite(price) ||
    price <= 0
  ) {
    return state;
  }
  const cleanSL =
    opts?.stopLoss && Number.isFinite(opts.stopLoss) && opts.stopLoss > 0
      ? opts.stopLoss
      : undefined;
  const cleanTP =
    opts?.takeProfit && Number.isFinite(opts.takeProfit) && opts.takeProfit > 0
      ? opts.takeProfit
      : undefined;
  const orderSide: "long" | "short" = side === "buy" ? "long" : "short";
  const pos = state.position;
  if (!pos) {
    return {
      ...state,
      position: {
        side: orderSide,
        qty,
        entryPrice: price,
        entryTime: time,
        ...(cleanSL ? { stopLoss: cleanSL } : {}),
        ...(cleanTP ? { takeProfit: cleanTP } : {}),
      },
    };
  }
  if (pos.side === orderSide) {
    const nextQty = pos.qty + qty;
    const avgEntry = (pos.entryPrice * pos.qty + price * qty) / nextQty;
    return {
      ...state,
      position: {
        ...pos,
        qty: nextQty,
        entryPrice: avgEntry,
        stopLoss: cleanSL ?? pos.stopLoss,
        takeProfit: cleanTP ?? pos.takeProfit,
      },
    };
  }

  const closedQty = Math.min(pos.qty, qty);
  const pnlUsd =
    pos.side === "long"
      ? (price - pos.entryPrice) * closedQty
      : (pos.entryPrice - price) * closedQty;
  const notional = pos.entryPrice * closedQty;
  const pnlPct = notional > 0 ? (pnlUsd / notional) * 100 : 0;
  const fill: ReplayFill = {
    id: `rfill-${state.trades.length + 1}-${time}`,
    side: pos.side,
    qty: closedQty,
    entryPrice: pos.entryPrice,
    exitPrice: price,
    entryTime: pos.entryTime,
    exitTime: time,
    pnlUsd,
    pnlPct,
    ...(opts?.reason ? { reason: opts.reason } : {}),
  };

  const remainder = qty - closedQty;
  const nextPosition: ReplayPosition | null =
    remainder > 1e-12
      ? {
          side: orderSide,
          qty: remainder,
          entryPrice: price,
          entryTime: time,
          ...(cleanSL ? { stopLoss: cleanSL } : {}),
          ...(cleanTP ? { takeProfit: cleanTP } : {}),
        }
      : pos.qty - closedQty > 1e-12
        ? {
            ...pos,
            qty: pos.qty - closedQty,
          }
        : null;

  return {
    ...state,
    realizedPnlUsd: state.realizedPnlUsd + pnlUsd,
    position: nextPosition,
    trades: [...state.trades, fill],
  };
}

export function flattenReplayPosition(
  state: ReplaySimState,
  price: number,
  time: number,
  reason?: string,
): ReplaySimState {
  if (!state.position) return state;
  const closeSide = state.position.side === "long" ? "sell" : "buy";
  return executeReplayTrade(
    state,
    closeSide,
    state.position.qty,
    price,
    time,
    reason ? { reason } : undefined,
  );
}

export function placeReplayPendingOrder(
  state: ReplaySimState,
  input: {
    side: "buy" | "sell";
    orderType: "limit" | "stop";
    price: number;
    qty: number;
    stopLoss?: number;
    takeProfit?: number;
    time: number;
  },
): ReplaySimState {
  if (
    !Number.isFinite(input.price) ||
    input.price <= 0 ||
    !Number.isFinite(input.qty) ||
    input.qty <= 0
  ) {
    return state;
  }
  const nextOrder: ReplayPendingOrder = {
    id: `rord-${(state.pendingOrders?.length ?? 0) + 1}-${Date.now().toString(36)}`,
    side: input.side,
    orderType: input.orderType,
    price: input.price,
    qty: input.qty,
    ...(input.stopLoss && Number.isFinite(input.stopLoss) && input.stopLoss > 0
      ? { stopLoss: input.stopLoss }
      : {}),
    ...(input.takeProfit &&
    Number.isFinite(input.takeProfit) &&
    input.takeProfit > 0
      ? { takeProfit: input.takeProfit }
      : {}),
    createdAt: input.time,
  };
  return {
    ...state,
    pendingOrders: [...(state.pendingOrders ?? []), nextOrder].slice(-24),
  };
}

export function cancelReplayPendingOrder(
  state: ReplaySimState,
  id: string,
): ReplaySimState {
  return {
    ...state,
    pendingOrders: (state.pendingOrders ?? []).filter((o) => o.id !== id),
  };
}

/**
 * Advances replay simulation across one completed bar: triggers limit/stop orders
 * (with open-gap price improvement) and evaluates SL/TP brackets conservatively (SL-first).
 */
export function stepReplayBar(
  state: ReplaySimState,
  bar: Candle,
): ReplaySimState {
  let next = state;
  const remaining: ReplayPendingOrder[] = [];
  for (const ord of state.pendingOrders ?? []) {
    let triggered = false;
    let fillPrice = ord.price;
    if (ord.orderType === "limit") {
      if (ord.side === "buy" && bar.low <= ord.price) {
        triggered = true;
        fillPrice = bar.open < ord.price ? bar.open : ord.price;
      } else if (ord.side === "sell" && bar.high >= ord.price) {
        triggered = true;
        fillPrice = bar.open > ord.price ? bar.open : ord.price;
      }
    } else if (ord.orderType === "stop") {
      if (ord.side === "buy" && bar.high >= ord.price) {
        triggered = true;
        fillPrice = bar.open > ord.price ? bar.open : ord.price;
      } else if (ord.side === "sell" && bar.low <= ord.price) {
        triggered = true;
        fillPrice = bar.open < ord.price ? bar.open : ord.price;
      }
    }
    if (triggered) {
      next = executeReplayTrade(next, ord.side, ord.qty, fillPrice, bar.time, {
        stopLoss: ord.stopLoss,
        takeProfit: ord.takeProfit,
        reason: ord.orderType,
      });
    } else {
      remaining.push(ord);
    }
  }
  if (remaining.length !== (state.pendingOrders ?? []).length) {
    next = { ...next, pendingOrders: remaining };
  }

  const pos = next.position;
  if (pos) {
    if (pos.side === "long") {
      if (pos.stopLoss && bar.low <= pos.stopLoss) {
        const exitPx = bar.open < pos.stopLoss ? bar.open : pos.stopLoss;
        next = flattenReplayPosition(next, exitPx, bar.time, "stop_loss");
      } else if (pos.takeProfit && bar.high >= pos.takeProfit) {
        const exitPx = bar.open > pos.takeProfit ? bar.open : pos.takeProfit;
        next = flattenReplayPosition(next, exitPx, bar.time, "take_profit");
      }
    } else {
      if (pos.stopLoss && bar.high >= pos.stopLoss) {
        const exitPx = bar.open > pos.stopLoss ? bar.open : pos.stopLoss;
        next = flattenReplayPosition(next, exitPx, bar.time, "stop_loss");
      } else if (pos.takeProfit && bar.low <= pos.takeProfit) {
        const exitPx = bar.open < pos.takeProfit ? bar.open : pos.takeProfit;
        next = flattenReplayPosition(next, exitPx, bar.time, "take_profit");
      }
    }
  }
  return next;
}

export function stepReplayBars(
  state: ReplaySimState,
  bars: Candle[],
): ReplaySimState {
  let next = state;
  for (const bar of bars) {
    next = stepReplayBar(next, bar);
  }
  return next;
}

export function computeReplayStats(
  state: ReplaySimState,
  markPrice: number,
): ReplayStats {
  const pos = state.position;
  const unrealizedPnlUsd =
    pos && Number.isFinite(markPrice) && markPrice > 0
      ? pos.side === "long"
        ? (markPrice - pos.entryPrice) * pos.qty
        : (pos.entryPrice - markPrice) * pos.qty
      : 0;
  const totalPnlUsd = state.realizedPnlUsd + unrealizedPnlUsd;
  const equityUsd = state.startingEquityUsd + totalPnlUsd;
  const returnPct =
    state.startingEquityUsd > 0
      ? (totalPnlUsd / state.startingEquityUsd) * 100
      : 0;
  const wins = state.trades.filter((f) => f.pnlUsd > 0).length;
  const losses = state.trades.filter((f) => f.pnlUsd < 0).length;
  const tradeCount = state.trades.length;
  const winRatePct = tradeCount > 0 ? (wins / tradeCount) * 100 : 0;

  return {
    unrealizedPnlUsd,
    totalPnlUsd,
    equityUsd,
    returnPct,
    tradeCount,
    wins,
    losses,
    winRatePct,
    pendingCount: (state.pendingOrders ?? []).length,
  };
}
