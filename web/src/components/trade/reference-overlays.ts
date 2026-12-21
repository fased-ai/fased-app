import {
  baseAssetFromSymbol,
  SOL_NATIVE_MINT,
  type Candle,
  type ChartCompareOverlay,
} from "../../market-data";

const BASE58_MINT_RE = /^[1-9A-HJ-NP-Za-km-z]{32,44}$/;

export type ReferencePreset = {
  symbol: string;
  label: string;
  subtitle?: string;
};

export const REFERENCE_SYMBOL_PRESETS: Record<
  string,
  readonly ReferencePreset[]
> = {
  lighter: [
    { symbol: "GBPUSD", label: "GBPUSD", subtitle: "Forex" },
    { symbol: "EURUSD", label: "EURUSD", subtitle: "Forex" },
    { symbol: "USDJPY", label: "USDJPY", subtitle: "Forex" },
    { symbol: "AUDUSD", label: "AUDUSD", subtitle: "Forex" },
    { symbol: "XAU", label: "XAU (Gold)", subtitle: "Commodities" },
    { symbol: "XAG", label: "XAG (Silver)", subtitle: "Commodities" },
    { symbol: "WTI", label: "WTI Crude", subtitle: "Commodities" },
    { symbol: "SPX", label: "SPX", subtitle: "Indices" },
    { symbol: "NDX", label: "NDX", subtitle: "Indices" },
    { symbol: "NVDA", label: "NVDA", subtitle: "Stocks" },
    { symbol: "AAPL", label: "AAPL", subtitle: "Stocks" },
    { symbol: "TSLA", label: "TSLA", subtitle: "Stocks" },
    { symbol: "BTC", label: "BTC", subtitle: "Crypto" },
    { symbol: "ETH", label: "ETH", subtitle: "Crypto" },
  ],
  yahoo: [
    { symbol: "SPX", label: "S&P 500 (SPX)", subtitle: "Cash Index" },
    { symbol: "NDQ", label: "Nasdaq 100 (NDQ)", subtitle: "Cash Index" },
    { symbol: "DJI", label: "Dow Jones (DJI)", subtitle: "Cash Index" },
    { symbol: "VIX", label: "CBOE VIX", subtitle: "Volatility" },
    { symbol: "DXY", label: "US Dollar (DXY)", subtitle: "Currency Index" },
    { symbol: "US10Y", label: "US 10Y Yield", subtitle: "Rates" },
  ],
  binance: [
    { symbol: "BTCUSDT", label: "BTCUSDT", subtitle: "Spot / Perp" },
    { symbol: "ETHUSDT", label: "ETHUSDT", subtitle: "Spot / Perp" },
    { symbol: "SOLUSDT", label: "SOLUSDT", subtitle: "Spot / Perp" },
  ],
  coinbase: [
    { symbol: "BTC-USD", label: "BTC-USD", subtitle: "USD Spot" },
    { symbol: "ETH-USD", label: "ETH-USD", subtitle: "USD Spot" },
    { symbol: "SOL-USD", label: "SOL-USD", subtitle: "USD Spot" },
  ],
  bybit: [
    { symbol: "BTCUSDT", label: "BTCUSDT", subtitle: "Linear Perp" },
    { symbol: "ETHUSDT", label: "ETHUSDT", subtitle: "Linear Perp" },
    { symbol: "SOLUSDT", label: "SOLUSDT", subtitle: "Linear Perp" },
  ],
  okx: [
    { symbol: "BTC-USDT", label: "BTC-USDT", subtitle: "Spot / Swap" },
    { symbol: "ETH-USDT", label: "ETH-USDT", subtitle: "Spot / Swap" },
    { symbol: "SOL-USDT", label: "SOL-USDT", subtitle: "Spot / Swap" },
  ],
  deribit: [
    {
      symbol: "BTC-PERPETUAL",
      label: "BTC-PERPETUAL",
      subtitle: "Deribit Perp",
    },
    {
      symbol: "ETH-PERPETUAL",
      label: "ETH-PERPETUAL",
      subtitle: "Deribit Perp",
    },
  ],
  fred: [
    { symbol: "DGS10", label: "US 10Y", subtitle: "Treasury Yield" },
    { symbol: "DTWEXBGS", label: "USD Index", subtitle: "Trade Weighted" },
    { symbol: "FEDFUNDS", label: "Fed Funds", subtitle: "Policy Rate" },
    { symbol: "CPIAUCSL", label: "US CPI", subtitle: "Headline" },
    { symbol: "T10Y2Y", label: "10Y-2Y", subtitle: "Yield Curve" },
    { symbol: "UNRATE", label: "Unemployment", subtitle: "Rate %" },
  ],
};

export function referenceOverlayPresetsFor(
  primaryVenue: string,
  primarySymbol: string,
): ChartCompareOverlay[] {
  const normVenue = primaryVenue.trim().toLowerCase();
  const cleanSymbol = primarySymbol.trim();
  const isNativeSolMint =
    normVenue === "solana" && cleanSymbol === SOL_NATIVE_MINT;
  const isArbitrarySolanaMint =
    normVenue === "solana" &&
    !isNativeSolMint &&
    BASE58_MINT_RE.test(cleanSymbol);
  const base = isNativeSolMint
    ? "SOL"
    : baseAssetFromSymbol(primarySymbol) || "BTC";
  const spotBase = base === "XBT" ? "BTC" : base;
  const presets: ChartCompareOverlay[] = [];

  // Cross-venue spot benchmark for the active crypto asset
  if (
    !isArbitrarySolanaMint &&
    normVenue !== "coinbase" &&
    ["BTC", "ETH", "SOL", "XRP", "DOGE", "AVAX", "LINK"].includes(spotBase)
  ) {
    presets.push({
      venue: "coinbase",
      symbol: `${spotBase}-USD`,
      label: `Coinbase ${spotBase}`,
    });
  }
  if (!isArbitrarySolanaMint && normVenue !== "binance") {
    presets.push({
      venue: "binance",
      symbol: `${spotBase}USDT`,
      label: `Binance ${spotBase}`,
    });
  }
  // Major cross-asset crypto benchmarks (always excluding active asset itself)
  if (spotBase !== "BTC") {
    presets.push({ venue: "hyperliquid", symbol: "BTC", label: "BTC" });
  }
  if (spotBase !== "ETH") {
    presets.push({ venue: "hyperliquid", symbol: "ETH", label: "ETH" });
  }
  if (spotBase !== "SOL") {
    presets.push({ venue: "hyperliquid", symbol: "SOL", label: "SOL" });
  }
  // Global macro & TradFi benchmarks (Indices, USD, Gold, Treasury Yield)
  if (normVenue !== "yahoo") {
    presets.push({ venue: "yahoo", symbol: "SPX", label: "S&P 500" });
    presets.push({ venue: "yahoo", symbol: "DXY", label: "DXY" });
  }
  if (spotBase !== "GOLD" && spotBase !== "XAU") {
    presets.push({ venue: "lighter", symbol: "XAU", label: "Gold" });
  }
  if (normVenue !== "fred") {
    presets.push({
      venue: "fred",
      symbol: "DGS10",
      label: "FRED US 10Y",
    });
  }
  return presets;
}

export type AlignedReferenceResult = {
  points: { time: number; value: number }[];
  lastRefValue: number;
  refChangePct: number;
  spreadPct: number | null;
  correlation: number | null;
};

/**
 * Aligns a causal carry-forward reference feed onto primary candles, rebased to the
 * primary chart's starting close so macro & cross-exchange trends compare cleanly.
 */
export function alignReferenceSeries(
  primary: readonly Candle[],
  reference: readonly Candle[],
  referenceVenue: string,
  barSeconds = 0,
): AlignedReferenceResult | null {
  if (primary.length === 0 || reference.length === 0) return null;
  const isFred = referenceVenue.trim().toLowerCase() === "fred";
  // A macro observation date alone does not imply intraday availability.
  const duration = isFred ? 86400 : barSeconds;
  const released = (c: Candle) => c.availableAt ?? c.time + duration;
  const sortedRef = reference
    .filter(
      (c) =>
        Number.isSafeInteger(c.time) &&
        Number.isSafeInteger(released(c)) &&
        released(c) >= c.time &&
        Number.isFinite(c.close) &&
        c.close !== 0,
    )
    .sort((a, b) => released(a) - released(b));
  const matched: { time: number; pClose: number; rClose: number }[] = [];
  let j = 0;
  let refBar: Candle | undefined;
  for (const p of primary) {
    if (!Number.isFinite(p.time) || !Number.isFinite(p.close) || p.close <= 0) {
      continue;
    }
    const cutoff = p.time + barSeconds;
    while (j < sortedRef.length && released(sortedRef[j]) <= cutoff) {
      const next = sortedRef[j++];
      // A delayed older observation cannot displace a newer one.
      if (!refBar || next.time >= refBar.time) refBar = next;
    }
    if (!refBar) continue;
    matched.push({ time: p.time, pClose: p.close, rClose: refBar.close });
  }

  if (matched.length === 0) return null;
  const firstPrimary = matched[0].pClose;
  const firstRef = matched[0].rClose;
  if (
    !Number.isFinite(firstPrimary) ||
    firstPrimary <= 0 ||
    !Number.isFinite(firstRef) ||
    firstRef === 0
  ) {
    return null;
  }

  const points = matched.map((m) => ({
    time: m.time,
    value: firstPrimary * (m.rClose / firstRef),
  }));

  const last = matched[matched.length - 1];
  const refChangePct = ((last.rClose - firstRef) / Math.abs(firstRef)) * 100;

  let spreadPct: number | null = null;
  if (!isFred && last.rClose > 0) {
    const ratio = last.pClose / last.rClose;
    if (ratio > 0.75 && ratio < 1.25) {
      spreadPct = ((last.pClose - last.rClose) / last.rClose) * 100;
    }
  }

  let correlation: number | null = null;
  if (matched.length >= 6) {
    const pxRet: number[] = [];
    const rxRet: number[] = [];
    for (let i = 1; i < matched.length; i++) {
      const prev = matched[i - 1];
      const cur = matched[i];
      if (prev.pClose > 0 && prev.rClose !== 0) {
        pxRet.push((cur.pClose - prev.pClose) / prev.pClose);
        rxRet.push((cur.rClose - prev.rClose) / Math.abs(prev.rClose));
      }
    }
    if (pxRet.length >= 5) {
      const n = pxRet.length;
      const meanX = pxRet.reduce((a, b) => a + b, 0) / n;
      const meanY = rxRet.reduce((a, b) => a + b, 0) / n;
      let cov = 0;
      let varX = 0;
      let varY = 0;
      for (let i = 0; i < n; i++) {
        const dx = pxRet[i] - meanX;
        const dy = rxRet[i] - meanY;
        cov += dx * dy;
        varX += dx * dx;
        varY += dy * dy;
      }
      const denom = Math.sqrt(varX * varY);
      if (denom > 1e-12) {
        correlation = Math.max(-1, Math.min(1, cov / denom));
      }
    }
  }

  return {
    points,
    lastRefValue: last.rClose,
    refChangePct,
    spreadPct,
    correlation,
  };
}
