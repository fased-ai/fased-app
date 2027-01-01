export interface RiskPositionSizeInput {
  equityUsd: number;
  side: "buy" | "sell";
  riskMode: "pct" | "usd";
  riskPct: number;
  riskUsd: number;
  entryPrice: number;
  stopLossPrice: number;
  takeProfitPrice?: number;
  leverage: number;
  marginMode: "isolated" | "cross";
  szDecimals?: number;
  maxOrderUsd?: number;
  isSpot?: boolean;
}

export interface RiskPositionSizeResult {
  valid: boolean;
  error?: string;
  riskUsd: number;
  riskPct: number;
  stopDistancePrice: number;
  stopDistancePct: number;
  positionBaseQty: number;
  positionNotionalUsd: number;
  requiredMarginUsd: number;
  estLiqPrice: number | null;
  rewardUsd: number | null;
  rrRatio: number | null;
  exceedsEquity: boolean;
  exceedsMaxOrder: boolean;
}

/**
 * Pure deterministic risk-based position sizer:
 *   size = riskUsd / |entry - stopLoss|
 * rounded down cleanly to szDecimals so realized stop loss never exceeds target risk.
 */
export function computeRiskPositionSize(
  input: RiskPositionSizeInput,
): RiskPositionSizeResult {
  const empty: RiskPositionSizeResult = {
    valid: false,
    riskUsd: 0,
    riskPct: 0,
    stopDistancePrice: 0,
    stopDistancePct: 0,
    positionBaseQty: 0,
    positionNotionalUsd: 0,
    requiredMarginUsd: 0,
    estLiqPrice: null,
    rewardUsd: null,
    rrRatio: null,
    exceedsEquity: false,
    exceedsMaxOrder: false,
  };

  const equity = Number.isFinite(input.equityUsd)
    ? Math.max(0, input.equityUsd)
    : 0;
  const entry = Number.isFinite(input.entryPrice) ? input.entryPrice : 0;
  const stop = Number.isFinite(input.stopLossPrice) ? input.stopLossPrice : 0;
  const lev = input.isSpot
    ? 1
    : Math.max(1, Math.min(100, Math.round(input.leverage || 1)));

  if (entry <= 0) {
    return { ...empty, error: "Entry price must be positive" };
  }
  if (stop <= 0) {
    return { ...empty, error: "Stop loss price must be positive" };
  }

  const stopDist = input.side === "buy" ? entry - stop : stop - entry;
  if (stopDist <= 0) {
    return {
      ...empty,
      error:
        input.side === "buy"
          ? "Long stop loss must be below entry price"
          : "Short stop loss must be above entry price",
    };
  }

  const riskUsd =
    input.riskMode === "usd"
      ? Math.max(0, Number.isFinite(input.riskUsd) ? input.riskUsd : 0)
      : equity *
        (Math.max(0, Number.isFinite(input.riskPct) ? input.riskPct : 0) / 100);

  if (riskUsd <= 0) {
    return { ...empty, error: "Risk amount must be positive" };
  }

  const riskPct = equity > 0 ? (riskUsd / equity) * 100 : 0;
  const rawQty = riskUsd / stopDist;
  const dec = Math.min(
    Math.max(typeof input.szDecimals === "number" ? input.szDecimals : 4, 0),
    6,
  );
  const factor = Math.pow(10, dec);
  const positionBaseQty = Math.floor(rawQty * factor) / factor;
  if (positionBaseQty <= 0) {
    return {
      ...empty,
      riskUsd,
      riskPct,
      stopDistancePrice: stopDist,
      stopDistancePct: (stopDist / entry) * 100,
      error: "Computed size rounds below minimum lot precision",
    };
  }

  const positionNotionalUsd = positionBaseQty * entry;
  const requiredMarginUsd = positionNotionalUsd / lev;

  let estLiqPrice: number | null = null;
  if (!input.isSpot) {
    const mmr =
      lev <= 1
        ? input.side === "sell"
          ? 0.05
          : 0
        : Math.min(0.05, Math.max(0.005, 0.5 / lev));
    if (mmr > 0) {
      if (input.marginMode === "isolated") {
        const deltaRatio = Math.max(0, 1 / lev - mmr);
        estLiqPrice =
          input.side === "buy"
            ? Math.max(0, entry * (1 - deltaRatio))
            : entry * (1 + deltaRatio);
      } else {
        const collat = Math.max(requiredMarginUsd, equity);
        const buffer = Math.max(0, collat - positionNotionalUsd * mmr);
        const deltaPx = buffer / positionBaseQty;
        estLiqPrice =
          input.side === "buy" ? Math.max(0, entry - deltaPx) : entry + deltaPx;
      }
    }
  }

  let rewardUsd: number | null = null;
  let rrRatio: number | null = null;
  const tp = Number(input.takeProfitPrice ?? 0);
  if (Number.isFinite(tp) && tp > 0) {
    const tpDist = input.side === "buy" ? tp - entry : entry - tp;
    if (tpDist > 0) {
      rewardUsd = tpDist * positionBaseQty;
      rrRatio = tpDist / stopDist;
    }
  }

  const maxOrd = Number(input.maxOrderUsd ?? 0);
  return {
    valid: true,
    riskUsd: positionBaseQty * stopDist,
    riskPct,
    stopDistancePrice: stopDist,
    stopDistancePct: (stopDist / entry) * 100,
    positionBaseQty,
    positionNotionalUsd,
    requiredMarginUsd,
    estLiqPrice,
    rewardUsd,
    rrRatio,
    exceedsEquity: equity > 0 && requiredMarginUsd > equity,
    exceedsMaxOrder: maxOrd > 0 && positionNotionalUsd > maxOrd,
  };
}

// Keep the entered decimal exact until the quantity is an integer lot count.
// The venue validates the same allocation against its own market metadata.
export function scaledOrderLots(
  raw: string,
  levels: number,
  market?: { szDecimals?: number; lotSize?: number },
) {
  const d = market?.szDecimals ?? (market?.lotSize === 1 ? 0 : -1);
  if (
    !Number.isInteger(levels) ||
    levels < 2 ||
    levels > 20 ||
    !Number.isInteger(d) ||
    d < 0 ||
    d > 12 ||
    raw.length > 48 ||
    !/^\d*\.?\d+$/.test(raw)
  )
    return null;
  const factor = 10 ** d;
  if (market?.lotSize !== undefined && market.lotSize !== 1 / factor)
    return null;
  const [whole, tail = ""] = raw.split(".");
  const fraction = tail.replace(/0+$/, "");
  if (fraction.length > d || whole.length > 18) return null;
  const count = Number(whole + fraction.padEnd(d, "0"));
  if (!Number.isSafeInteger(count) || count < levels) return null;
  const extra = count % levels;
  const each = (count - extra) / levels;
  const quantities = Array.from(
    { length: levels },
    (_, i) => (each + Number(i < extra)) / factor,
  );
  return {
    scaledQuantity: (whole || "0") + (fraction ? "." + fraction : ""),
    quantities,
  };
}
