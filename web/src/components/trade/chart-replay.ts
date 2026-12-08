import type { Candle } from "../../market-data";
import type { ScriptPlotSeries, ScriptSignalMarker } from "../../quantlab-desk";

export type ReplaySpeed = 1 | 2 | 5;

export type ReplayPosition = {
  side: "long" | "short";
  qty: number;
  entryPrice: number;
  entryTime: number;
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
};

export type ReplaySimState = {
  startingEquityUsd: number;
  realizedPnlUsd: number;
  position: ReplayPosition | null;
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
};

export function replayIntervalMs(speed: ReplaySpeed): number {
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
    trades: [],
  };
}

export function executeReplayTrade(
  state: ReplaySimState,
  side: "buy" | "sell",
  qty: number,
  price: number,
  time: number,
): ReplaySimState {
  if (
    !Number.isFinite(qty) ||
    qty <= 0 ||
    !Number.isFinite(price) ||
    price <= 0
  ) {
    return state;
  }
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
  };

  const remainder = qty - closedQty;
  const nextPosition: ReplayPosition | null =
    remainder > 1e-12
      ? {
          side: orderSide,
          qty: remainder,
          entryPrice: price,
          entryTime: time,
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
): ReplaySimState {
  if (!state.position) return state;
  const closeSide = state.position.side === "long" ? "sell" : "buy";
  return executeReplayTrade(state, closeSide, state.position.qty, price, time);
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
  };
}
