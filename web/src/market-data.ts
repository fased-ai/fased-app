import {
  DATA_PLUGINS_CHANGED_EVENT,
  notifyDataPluginsChanged,
} from "./data-plugins";
import type { SSEFrame } from "./lib/sse";
import { BASE58_MINT_RE } from "./wallets";

export type Venue =
  | "hyperliquid"
  | "binance"
  | "bybit"
  | "okx"
  | "coinbase"
  | "kraken"
  | "deribit"
  | "solana"
  | "dex"
  | "bitstamp"
  | "gemini"
  | "alpaca"
  | "fred"
  | "sec"
  | "lighter"
  | "yahoo"
  | "custom";

export type Interval =
  | "10s"
  | "1m"
  | "3m"
  | "5m"
  | "10m"
  | "15m"
  | "30m"
  | "1h"
  | "2h"
  | "4h"
  | "8h"
  | "12h"
  | "1d"
  | "1w";

export type CandleStyle =
  | "standard"
  | "heikin_ashi"
  | "renko"
  | "footprint"
  | "range"
  | "kagi"
  | "point_figure"
  | "three_line_break"
  | "tick"
  | "volume";

export type Instrument = {
  venue: Venue | string;
  symbol: string;
  coinId?: string;
  base: string;
  quote: string;
  assetClass: string;
  tickSize?: number;
  lotSize?: number;
  maxLeverage?: number;
  markPrice?: number;
  oraclePrice?: number;
  prevDayPrice?: number;
  change24hPct?: number;
  volume24hUsd?: number;
  fundingRate?: number;
  openInterestUsd?: number;
  szDecimals?: number;
  assetIndex?: number;
  isSpot?: boolean;
  onlyIsolated?: boolean;
  dex?: string;
  category?: string;
  isHip3?: boolean;
  strict?: boolean;
  funding8hRate?: number;
  updatedAt: number;
};

export type Candle = {
  time: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
  buyVolume?: number;
  sellVolume?: number;
  trades?: number;
};

export type CandleSeries = {
  venue: Venue | string;
  symbol: string;
  interval: Interval | string;
  style: CandleStyle | string;
  candles: Candle[];
  source: string;
  pool?: string;
  poolDex?: string;
  poolLiquidityUsd?: number;
  mode?: "price" | "mcap" | string;
  supply?: number;
  marketCapUsd?: number;
  provider?: string;
  rateLimited?: boolean;
  warning?: string;
  fixture?: boolean;
  updatedAt: number;
};

export type SolanaPoolInfo = {
  address: string;
  dex: string;
  labels?: string[];
  baseMint?: string;
  baseSymbol?: string;
  quoteMint?: string;
  quoteSymbol?: string;
  priceUsd?: number;
  liquidityUsd?: number;
  volume1hUsd?: number;
  volume24hUsd?: number;
  priceChange1hPct?: number;
  priceChange24hPct?: number;
  txns1hBuys?: number;
  txns1hSells?: number;
  txns24hBuys?: number;
  txns24hSells?: number;
  fdvUsd?: number;
  marketCapUsd?: number;
  pairCreatedAt?: number;
  tokenSide?: "base" | "quote" | string;
};

export type SolanaSwapMarker = {
  time: number;
  side: "buy" | "sell" | string;
  category?: "user" | "watchlist" | "whale" | "dev" | string;
  label?: string;
  priceUsd: number;
  amountToken: number;
  valueUsd: number;
  txSignature?: string;
  walletId?: string;
  source?: string;
};

export type SolanaSwapMarkersResponse = {
  mint: string;
  walletId?: string;
  markers: SolanaSwapMarker[];
  count: number;
  costBasisUsd: number;
  avgEntryUsd?: number;
  totalBought: number;
  totalSold: number;
  netPosition: number;
  currentPriceUsd?: number;
  currentValueUsd?: number;
  unrealizedPnlUsd?: number;
  unrealizedPnlPct?: number;
  realizedPnlUsd: number;
  confirmedOnly?: boolean;
};

export type SolanaOHLCVProviderId =
  "auto" | "jupiter" | "geckoterminal" | "birdeye" | "coingecko_pro" | "mobula";

export type CandleFetchOptions = {
  from?: number;
  to?: number;
  pool?: string;
  mode?: "price" | "mcap";
  provider?: SolanaOHLCVProviderId | string;
  network?: "mainnet" | "testnet";
};

export function effectiveHyperliquidStreamVenue(
  venue: string,
  hlNetwork?: "mainnet" | "testnet",
): string {
  const v = venue.trim().toLowerCase();
  if (v === "hyperliquid" && hlNetwork === "testnet") {
    return "hyperliquid_testnet";
  }
  if (v === "lighter" && hlNetwork === "testnet") {
    return "lighter_testnet";
  }
  return v;
}

export type TradeTick = {
  id: string;
  time: number;
  price: number;
  size: number;
  side: "buy" | "sell";
  txHash?: string;
  maker?: string;
  valueUsd?: number;
  poolAddress?: string;
};

export type OrderBookLevel = {
  price: number;
  size: number;
  total: number;
};

export type OrderBookSnapshot = {
  venue: string;
  symbol: string;
  time: number;
  bids: OrderBookLevel[];
  asks: OrderBookLevel[];
  spread: number;
  midPrice: number;
  source: string;
  fixture?: boolean;
};

export type FootprintLevel = {
  price: number;
  bidVol: number;
  askVol: number;
  delta: number;
  totalVol: number;
  buyImbalance?: boolean;
  sellImbalance?: boolean;
};

export type StackedImbalanceZone = {
  side: "buy" | "sell" | string;
  startPrice: number;
  endPrice: number;
  count: number;
};

export type FootprintBar = {
  time: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
  candleVolume?: number;
  delta: number;
  maxDelta?: number;
  minDelta?: number;
  cvd: number;
  vpoc: number;
  vah: number;
  val: number;
  unfinishedHigh?: boolean;
  unfinishedLow?: boolean;
  stackedImbalances?: StackedImbalanceZone[];
  sourceKind?: "ticks" | "partial_ticks" | "ohlcv_estimated";
  tickCoverage?: number;
  levels: FootprintLevel[];
};

export type FootprintSeries = {
  venue: string;
  symbol: string;
  interval: string;
  stepSize: number;
  bars: FootprintBar[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type MacroPoint = {
  seriesId: string;
  date: string;
  value: number;
  source: string;
  updatedAt: number;
};

export type SECFiling = {
  cik: string;
  company: string;
  form: string;
  filingDate: string;
  accessionNumber: string;
  primaryDocument: string;
  url: string;
  description?: string;
};

export type CohortEntry = {
  address: string;
  displayName?: string;
  accountValue: number;
  dayRoi: number;
  weekRoi: number;
  monthRoi: number;
  allTimeRoi: number;
  rank: number;
};

export type CohortSnapshot = {
  venue: string;
  window: string;
  updatedAt: number;
  entries: CohortEntry[];
  source: string;
  fixture?: boolean;
};

export type WatchlistItem = {
  venue: Venue | string;
  symbol: string;
  label?: string;
  interval?: Interval | string;
  style?: CandleStyle | string;
  section?: string;
};

export type Watchlist = {
  id: string;
  name: string;
  sections?: string[];
  items: WatchlistItem[];
  createdAt?: number;
  updatedAt?: number;
};

export const DEFAULT_WATCHLIST_SECTIONS: readonly string[] = [
  "Crypto",
  "Indices",
  "Stocks",
  "Commodities",
  "Forex",
];

export const DEFAULT_WATCHLIST_ITEMS: readonly WatchlistItem[] = [
  {
    venue: "hyperliquid",
    symbol: "BTC",
    label: "BTC",
    interval: "1h",
    style: "standard",
    section: "Crypto",
  },
  {
    venue: "hyperliquid",
    symbol: "ETH",
    label: "ETH",
    interval: "1h",
    style: "standard",
    section: "Crypto",
  },
  {
    venue: "hyperliquid",
    symbol: "SOL",
    label: "SOL",
    interval: "15m",
    style: "standard",
    section: "Crypto",
  },
  {
    venue: "hyperliquid",
    symbol: "ZEC",
    label: "ZEC",
    interval: "1h",
    style: "standard",
    section: "Crypto",
  },
  {
    venue: "hyperliquid",
    symbol: "HYPE",
    label: "HYPE",
    interval: "1h",
    style: "standard",
    section: "Crypto",
  },
  {
    venue: "hyperliquid",
    symbol: "XRP",
    label: "XRP",
    interval: "1h",
    style: "standard",
    section: "Crypto",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:SP500",
    label: "SP500",
    interval: "1h",
    style: "standard",
    section: "Indices",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:XYZ100",
    label: "NDX 100",
    interval: "1h",
    style: "standard",
    section: "Indices",
  },
  {
    venue: "yahoo",
    symbol: "DJI",
    label: "DJI",
    interval: "1h",
    style: "standard",
    section: "Indices",
  },
  {
    venue: "yahoo",
    symbol: "VIX",
    label: "VIX",
    interval: "1h",
    style: "standard",
    section: "Indices",
  },
  {
    venue: "yahoo",
    symbol: "DXY",
    label: "DXY",
    interval: "1h",
    style: "standard",
    section: "Indices",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:NVDA",
    label: "NVDA",
    interval: "1h",
    style: "standard",
    section: "Stocks",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:AAPL",
    label: "AAPL",
    interval: "1h",
    style: "standard",
    section: "Stocks",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:TSLA",
    label: "TSLA",
    interval: "1h",
    style: "standard",
    section: "Stocks",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:MSFT",
    label: "MSFT",
    interval: "1h",
    style: "standard",
    section: "Stocks",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:GOOGL",
    label: "GOOGL",
    interval: "1h",
    style: "standard",
    section: "Stocks",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:GOLD",
    label: "GOLD",
    interval: "1h",
    style: "standard",
    section: "Commodities",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:SILVER",
    label: "SILVER",
    interval: "1h",
    style: "standard",
    section: "Commodities",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:CL",
    label: "USOIL",
    interval: "1h",
    style: "standard",
    section: "Commodities",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:EUR",
    label: "EURUSD",
    interval: "1h",
    style: "standard",
    section: "Forex",
  },
  {
    venue: "lighter",
    symbol: "GBPUSD",
    label: "GBPUSD",
    interval: "1h",
    style: "standard",
    section: "Forex",
  },
  {
    venue: "hyperliquid",
    symbol: "xyz:JPY",
    label: "USDJPY",
    interval: "1h",
    style: "standard",
    section: "Forex",
  },
];

const WL_INDEX_SYMS = new Set([
  "SP500",
  "XYZ100",
  "US500",
  "SPX",
  "NDX",
  "NDQ",
  "QQQ",
  "DJI",
  "VIX",
  "DXY",
  "US10Y",
  "EWY",
  "SOXL",
  "SOXS",
]);
const WL_COMMODITY_SYMS = new Set([
  "GOLD",
  "SILVER",
  "XAU",
  "XAG",
  "CL",
  "WTI",
  "USOIL",
  "BRENTOIL",
  "NATGAS",
  "COPPER",
  "PLATINUM",
  "PALLADIUM",
  "URANIUM",
  "ALUMINIUM",
]);
const WL_FOREX_SYMS = new Set([
  "EUR",
  "JPY",
  "GBP",
  "CHF",
  "AUD",
  "CAD",
  "NZD",
  "EURUSD",
  "GBPUSD",
  "USDJPY",
  "USDCHF",
  "AUDUSD",
  "USDCAD",
  "NZDUSD",
]);

export function inferWatchlistSection(
  venue: string,
  symbol: string,
  explicitSection?: string,
): string {
  const trimmed = (explicitSection ?? "").trim();
  if (trimmed) return trimmed;
  const v = venue.trim().toLowerCase();
  if (v === "fred") return "Indices";
  if (v === "solana") return "Crypto";
  const raw = symbol.trim();
  const hasDex = raw.includes(":");
  const base = (hasDex ? raw.split(":", 2)[1] : raw)
    .toUpperCase()
    .replace(/[-/](USDC|USDT|USD|PERP)$/i, "");
  if (WL_INDEX_SYMS.has(base)) return "Indices";
  if (WL_COMMODITY_SYMS.has(base)) return "Commodities";
  if (WL_FOREX_SYMS.has(base)) return "Forex";
  if (hasDex && raw.toLowerCase().startsWith("xyz:")) return "Stocks";
  return "Crypto";
}

export type TradeLayoutMode =
  "1x1" | "1x2" | "2x1" | "2x2" | "3x3" | "4x4" | "6x3";
export type TradeTerminalTemplateId =
  "compact" | "scalper" | "macro" | "multi_chart" | "ai_bots";
export type ChartTileNewsMode = "off" | "symbol" | "breaking" | "all";
export type ChartTileCalendarImpact = "all" | "high";
export type OrderflowTab =
  | "ticket"
  | "footprint"
  | "dom"
  | "tape"
  | "heatmap"
  | "composite"
  | "options"
  | "intel"
  | "desk";
export type TradeLinkGroup = "none" | "red" | "blue" | "green";
export type ChartCursorStyle = "crosshair" | "dot" | "arrow";
export type MagnetMode = "off" | "weak" | "strong";

export type ChartDrawingKind =
  | "hline"
  | "trendline"
  | "channel"
  | "fib"
  | "rect"
  | "frvp"
  | "avwap"
  | "long_rr"
  | "short_rr"
  | "alert_line"
  | "text"
  | "ray"
  | "ext_line"
  | "info_line"
  | "hray"
  | "vline"
  | "crossline"
  | "regression"
  | "pitchfork"
  | "fib_ext"
  | "fib_channel"
  | "fib_time"
  | "xabcd"
  | "head_shoulders"
  | "wave_impulse"
  | "wave_correction"
  | "bars_pattern"
  | "brush"
  | "highlighter"
  | "arrow"
  | "arrow_up"
  | "arrow_down"
  | "rot_rect"
  | "circle"
  | "ellipse"
  | "triangle"
  | "path"
  | "callout"
  | "price_label"
  | "pin_note"
  | "stamp";

export type DrawingToolMode =
  | "none"
  | "eraser"
  | "measure"
  | "zoom_box"
  | "paper_buy"
  | "paper_sell"
  | ChartDrawingKind;

export type ChartDrawing = {
  id: string;
  kind: ChartDrawingKind;
  p1: { time: number; price: number };
  p2?: { time: number; price: number };
  p3?: { time: number; price: number };
  points?: Array<{ time: number; price: number }>;
  meta?: Record<string, unknown>;
  label?: string;
  venue?: string;
  symbol?: string;
  interval?: string;
  createdAt?: number;
  updatedAt?: number;
};

export function mergePlotStrategyIndicators(
  existing: ChartIndicatorEntry[] | undefined,
  scriptId: string,
): ChartIndicatorEntry[] {
  const clean = (existing ?? []).filter((entry) => entry.scriptId !== scriptId);
  return [...clean, { scriptId, visible: true }].slice(-6);
}

export function axisPriceToUnitPrice(
  axisVal: number,
  isSolana: boolean,
  priceMode: "price" | "mcap",
  supply: number,
): number {
  if (
    isSolana &&
    priceMode === "mcap" &&
    supply > 0 &&
    Number.isFinite(axisVal)
  ) {
    return axisVal / supply;
  }
  return axisVal;
}

export type PaperOrderPreview = {
  id: string;
  side: "buy" | "sell";
  price: number;
  size: number;
  label: string;
};

export type ChartTaskGridLevel = {
  price: number;
  side: "buy" | "sell";
};

export type ChartTaskOverlay = {
  taskId: string;
  name: string;
  status: string;
  symbol: string;
  lastRunAt?: number;
  decisionSummary?: string;
  gridLevels?: ChartTaskGridLevel[];
};

export type ChartTileOverlays = {
  positions?: boolean;
  openOrders?: boolean;
  tpSl?: boolean;
  closedTrades?: boolean;
  heatmap?: boolean;
  tpo?: boolean;
  liquidations?: boolean;
  compositePane?: boolean;
  optionsGex?: boolean;
  volumeProfile?: "off" | "visible" | "session";
  oiFundingPane?: boolean;
  crossVenueOrders?: boolean;
  newsMode?: ChartTileNewsMode;
  economicCalendar?: boolean;
  calendarImpact?: ChartTileCalendarImpact;
  estimatedLiqMap?: boolean;
  onCandleFootprint?: boolean;
  taskOverlays?: boolean;
  smcStructure?: boolean;
  fvgZones?: boolean;
  sessionSweeps?: boolean;
};

/** Perp/orderbook-only chart overlays suppressed non-destructively when viewing Solana spot tokens. */
export const PERP_ONLY_CHART_OVERLAYS: ReadonlySet<keyof ChartTileOverlays> =
  new Set<keyof ChartTileOverlays>([
    "heatmap",
    "tpo",
    "liquidations",
    "compositePane",
    "oiFundingPane",
    "estimatedLiqMap",
    "onCandleFootprint",
  ]);

export type HyperliquidVaultEntry = {
  name: string;
  vaultAddress: string;
  leader?: string;
  tvlUsd: number;
  aprPct: number;
  pnl30dUsd: number;
  followers?: number;
  isHlp?: boolean;
};

export type HyperliquidIntelSnapshot = {
  window: string;
  cohorts: CohortSnapshot;
  vaults: HyperliquidVaultEntry[];
  totalTvlUsd: number;
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type DeFiChainEntry = {
  name: string;
  tokenSymbol?: string;
  tvlUsd: number;
  sharePct: number;
};

export type DeFiProtocolEntry = {
  name: string;
  symbol?: string;
  category?: string;
  chain?: string;
  tvlUsd: number;
  change1dPct: number;
  change7dPct: number;
};

export type DeFiStablecoinEntry = {
  name: string;
  symbol: string;
  pegType?: string;
  supplyUsd: number;
  change7dPct: number;
};

export type DeFiDexVolumeEntry = {
  name: string;
  volume24hUsd: number;
  volume7dUsd: number;
  change1dPct: number;
};

export type DeFiFeeProtocolEntry = {
  name: string;
  category?: string;
  fees24hUsd: number;
  fees7dUsd: number;
  change1dPct: number;
};

export type DeFiStablecoinPoint = {
  time: number;
  supplyUsd: number;
};

export type DeFiLlamaIntelSnapshot = {
  totalTvlUsd: number;
  totalStableUsd: number;
  dexVolume24hUsd?: number;
  dexVolume7dUsd?: number;
  fees24hUsd?: number;
  chains: DeFiChainEntry[];
  protocols: DeFiProtocolEntry[];
  stablecoins: DeFiStablecoinEntry[];
  topDexes?: DeFiDexVolumeEntry[];
  topFeeProtocols?: DeFiFeeProtocolEntry[];
  stablecoinHistory?: DeFiStablecoinPoint[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type MultiChainDEXPool = {
  chain: string;
  poolAddress: string;
  symbol: string;
  name: string;
  dex?: string;
  priceUsd?: number;
  change24hPct?: number;
  volume24hUsd?: number;
  liquidityUsd?: number;
  fdvUsd?: number;
};

export type CFTCCOTContract = {
  code: string;
  symbol: string;
  name: string;
  category: string;
  reportDate: string;
  openInterest: number;
  longContracts: number;
  shortContracts: number;
  netContracts: number;
  weeklyNetChange: number;
  netPctOi: number;
};

export type CFTCCOTSnapshot = {
  contracts: CFTCCOTContract[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type TreasuryYieldPoint = {
  date: string;
  y1m?: number;
  y3m?: number;
  y6m?: number;
  y1y?: number;
  y2y?: number;
  y3y?: number;
  y5y?: number;
  y7y?: number;
  y10y?: number;
  y20y?: number;
  y30y?: number;
  spread2s10s?: number;
  spread3m10s?: number;
  spread2s10sBps?: number;
  spread3m10sBps?: number;
};

export type TreasuryYieldCurveSnapshot = {
  latest: TreasuryYieldPoint;
  history: TreasuryYieldPoint[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type ETFFlowDay = {
  date: string;
  totalFlowM: number;
  byIssuerM?: Record<string, number>;
};

export type SpotETFFlowSeries = {
  asset: string;
  issuers: string[];
  latestDate: string;
  latestTotalM: number;
  flow5dM: number;
  cumulativeFlowM: number;
  days: ETFFlowDay[];
};

export type SpotETFTickerQuote = {
  symbol: string;
  asset: string;
  price: number;
  changePct: number;
  volumeUsd: number;
  date?: string;
};

export type SpotETFFlowsSnapshot = {
  btc?: SpotETFFlowSeries;
  eth?: SpotETFFlowSeries;
  tickers?: SpotETFTickerQuote[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type BTCOnchainStatsSnapshot = {
  fastestFeeSatVb: number;
  halfHourFeeSatVb: number;
  hourFeeSatVb: number;
  economyFeeSatVb: number;
  mempoolTxCount: number;
  mempoolVsizeMb: number;
  hashrateEh: number;
  difficultyProgressPct: number;
  difficultyChangePct: number;
  remainingBlocks: number;
  nextRetargetDate?: string;
  txCount24h?: number;
  marketPriceUsd?: number;
  minersRevenueUsd?: number;
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type EconomicCalendarEvent = {
  id: string;
  time: number;
  shortLabel: string;
  title: string;
  country: string;
  category: string;
  impact: "high" | "medium" | "low";
  forecast?: string;
  previous?: string;
};

export type EconomicCalendarSnapshot = {
  events: EconomicCalendarEvent[];
  days: number;
  source: string;
  updatedAt: number;
};

export type PerpsMatrixRow = {
  venue: string;
  symbol: string;
  base: string;
  markPrice: number;
  oraclePrice: number;
  change24hPct: number;
  fundingRate8h: number;
  fundingAprPct: number;
  openInterestUsd: number;
  volume24hUsd: number;
  basisBps: number;
  oiToVolRatio: number;
};

export type PerpsMatrixSnapshot = {
  rows: PerpsMatrixRow[];
  totalOiUsd: number;
  totalVolumeUsd: number;
  avgFundingApr: number;
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type ScreenerAsset = {
  symbol: string;
  name: string;
  sector: string;
  price: number;
  change24hPct: number;
  volumeUsd: number;
  weight: number;
  venue?: string;
  chartSymbol?: string;
};

export type ScreenerSectorSummary = {
  sector: string;
  avgChangePct: number;
  volumeUsd: number;
  count: number;
};

export type ScreenerHeatmapSnapshot = {
  sectors: ScreenerSectorSummary[];
  assets: ScreenerAsset[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type LiqMapBucket = {
  price: number;
  longLiqUsd: number;
  shortLiqUsd: number;
  realizedLongLiqUsd?: number;
  realizedShortLiqUsd?: number;
  realizedCount?: number;
  tierLabel?: string;
  swept?: boolean;
  intensity?: number;
};

export type EstimatedLiqMapSnapshot = {
  venue: string;
  symbol: string;
  markPrice: number;
  openInterestUsd: number;
  activeVenues?: number;
  fundingWeighted?: number;
  longBiasPct?: number;
  totalLongLiqUsd: number;
  totalShortLiqUsd: number;
  realizedLiqUsd?: number;
  realizedCount?: number;
  maxBucketUsd: number;
  bucketStep?: number;
  buckets: LiqMapBucket[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type SeasonalityHourCell = {
  weekday: number;
  dayLabel: string;
  blockStart: number;
  blockLabel: string;
  avgRetBps: number;
  winRatePct: number;
  samples: number;
};

export type SeasonalityMonthCell = {
  month: number;
  label: string;
  avgRetPct: number;
  winRatePct: number;
  samples: number;
};

export type SeasonalitySnapshot = {
  venue: string;
  symbol: string;
  hourly: SeasonalityHourCell[];
  monthly: SeasonalityMonthCell[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type OptionsGEXStrike = {
  strike: number;
  callGexUsd: number;
  putGexUsd: number;
  netGexUsd: number;
  cumulativeGexUsd: number;
  callOi: number;
  putOi: number;
  callIv: number;
  putIv: number;
  volumeUsd: number;
};

export type OptionsExpirySummary = {
  expiry: string;
  expiryTime: number;
  dte: number;
  atmIv: number;
  skew25d: number;
  expectedMovePct: number;
  totalCallOi: number;
  totalPutOi: number;
  putCallRatio: number;
  netGexUsd: number;
  maxPain: number;
};

export type OptionsGEXSnapshot = {
  base: string;
  venue: string;
  supported: boolean;
  message?: string;
  expiryFilter: string;
  spot: number;
  callWall: number;
  putWall: number;
  gammaFlip: number;
  maxPain: number;
  totalNetGexUsd: number;
  totalCallGexUsd: number;
  totalPutGexUsd: number;
  totalCallOi: number;
  totalPutOi: number;
  putCallRatio: number;
  atmIv: number;
  skew25d: number;
  expectedMove1dPct: number;
  expectedMove7dPct: number;
  contractCount: number;
  expiries: string[];
  strikes: OptionsGEXStrike[];
  termStructure: OptionsExpirySummary[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type ChartCompareOverlay = {
  venue: string;
  symbol: string;
  label: string;
};

export type ChartSeriesStyle = "candles" | "hollow" | "bars" | "line" | "area";

export type ChartPriceScaleMode = "normal" | "log" | "pct";

export type ChartIndicatorEntry = {
  scriptId: string;
  visible: boolean;
  color?: string;
  params?: Record<string, number>;
};

export type ChartTileConfig = {
  id: string;
  venue: Venue | string;
  symbol: string;
  label?: string;
  coinId?: string;
  pool?: string;
  priceMode?: "price" | "mcap";
  provider?: SolanaOHLCVProviderId;
  showSwapMarkers?: boolean;
  interval: Interval;
  style: CandleStyle;
  seriesStyle?: ChartSeriesStyle;
  priceScaleMode?: ChartPriceScaleMode;
  invertScale?: boolean;
  scriptId?: string;
  indicators?: ChartIndicatorEntry[];
  compareOverlay?: ChartCompareOverlay | null;
  overlays?: ChartTileOverlays;
  drawings: ChartDrawing[];
  paperOrders: PaperOrderPreview[];
};

export type FreeformPaneId =
  | "chart"
  | "ticket"
  | "positions"
  | "orderbook"
  | "tape"
  | "orderflow"
  | "options"
  | "watchlist"
  | "alerts"
  | "copilot"
  | "objects"
  | "journal"
  | "tasks"
  | "news_wire"
  | "calendar"
  | "news_heatmap"
  | "news_velocity"
  | "news_matrix"
  | "news_pulse"
  | "live_tv"
  | "news_map"
  | "predictions"
  | "intel"
  | "studio";

export type TradeWorkspaceConfig = {
  version: 1;
  layout: TradeLayoutMode;
  terminalTemplate?: TradeTerminalTemplateId;
  syncCrosshair: boolean;
  syncSymbol?: boolean;
  syncInterval?: boolean;
  linkGroup?: TradeLinkGroup;
  activeTileId: string;
  showWatchlist: boolean;
  showOrderflow: boolean;
  orderflowTab: OrderflowTab;
  showReferenceFeeds?: boolean;
  freeform?: boolean;
  freeformLayout?: Record<string, unknown> | null;
  tiles: ChartTileConfig[];
  drawingsBySymbol?: Record<string, ChartDrawing[]>;
  paperOrdersBySymbol?: Record<string, PaperOrderPreview[]>;
};

export type CrosshairSyncPoint = {
  sourceId: string;
  time: number | null;
  price: number | null;
};

export const TRADE_STORAGE_KEY = "fased.trade.workspace.v1";

export const CHART_VENUES: readonly Venue[] = [
  "hyperliquid",
  "lighter",
  "yahoo",
  "binance",
  "bybit",
  "okx",
  "coinbase",
  "kraken",
  "deribit",
  "solana",
  "bitstamp",
  "gemini",
  "alpaca",
  "custom",
];

export const ACTIVE_TRADE_VENUES: readonly Venue[] = [
  "hyperliquid",
  "lighter",
  "solana",
];
export const ACTIVE_CHART_VENUES: readonly Venue[] = [
  "hyperliquid",
  "lighter",
  "solana",
  "custom",
];
export const REFERENCE_FEED_VENUES: readonly Venue[] = [
  "yahoo",
  "binance",
  "coinbase",
  "bybit",
  "okx",
  "kraken",
  "deribit",
  "fred",
];
export const ALL_FEED_TOGGLE_VENUES: readonly Venue[] = [
  ...ACTIVE_TRADE_VENUES,
  ...REFERENCE_FEED_VENUES,
];
export const ALL_CHART_VENUES: readonly Venue[] = [
  ...ACTIVE_TRADE_VENUES,
  ...REFERENCE_FEED_VENUES,
  "custom",
];

const REFERENCE_ONLY_VENUE_SET = new Set<string>([
  "yahoo",
  "binance",
  "coinbase",
  "bybit",
  "okx",
  "kraken",
  "deribit",
  "dex",
  "fred",
  "bitstamp",
  "gemini",
  "alpaca",
  "sec",
]);

export function pluginIdForMarketVenue(venue: string): string {
  const v = venue.trim().toLowerCase();
  if (v === "hyperliquid_testnet") return "hyperliquid";
  if (v === "lighter_testnet") return "lighter";
  if (v === "dex") return "geckoterminal_dex";
  if (v === "sec") return "sec_edgar";
  return v;
}

export function isReferenceOnlyVenue(venue: string): boolean {
  return REFERENCE_ONLY_VENUE_SET.has(venue.trim().toLowerCase());
}

export function isActiveTradeVenue(venue: string): boolean {
  const norm = venue.trim().toLowerCase();
  return (
    norm === "hyperliquid" ||
    norm === "hyperliquid_testnet" ||
    norm === "lighter" ||
    norm === "lighter_testnet" ||
    norm === "solana"
  );
}

export const DOM_SUPPORTED_VENUES = new Set([
  "hyperliquid",
  "lighter",
  "binance",
  "bybit",
  "okx",
  "coinbase",
  "deribit",
  "kraken",
]);
export const TAPE_SUPPORTED_VENUES = new Set([
  "hyperliquid",
  "lighter",
  "solana",
  "binance",
  "bybit",
  "okx",
  "coinbase",
  "deribit",
  "kraken",
]);

export function symbolOverlayKey(venue: string, symbol: string): string {
  const v = venue.trim().toLowerCase();
  const raw = symbol.trim();
  if (v === "solana" && (BASE58_MINT_RE.test(raw) || raw.length >= 32)) {
    return `${v}:${raw}`;
  }
  return `${v}:${raw.toUpperCase()}`;
}

export const PRIMARY_CHART_INTERVALS: readonly Interval[] = [
  "1m",
  "5m",
  "15m",
  "1h",
  "4h",
  "1d",
];

export const EXTRA_CHART_INTERVALS: readonly Interval[] = [
  "10s",
  "3m",
  "10m",
  "30m",
  "2h",
  "8h",
  "12h",
  "1w",
];

export const CHART_INTERVALS: readonly Interval[] = [
  "10s",
  "1m",
  "3m",
  "5m",
  "10m",
  "15m",
  "30m",
  "1h",
  "2h",
  "4h",
  "8h",
  "12h",
  "1d",
  "1w",
];

export const CANDLE_STYLES: readonly { id: CandleStyle; label: string }[] = [
  { id: "standard", label: "Standard" },
  { id: "heikin_ashi", label: "Heikin Ashi" },
  { id: "renko", label: "Renko" },
  { id: "footprint", label: "Footprint (Orderflow)" },
  { id: "range", label: "Range" },
  { id: "kagi", label: "Kagi" },
  { id: "point_figure", label: "Point & Figure" },
  { id: "three_line_break", label: "3-Line Break" },
  { id: "tick", label: "Tick" },
  { id: "volume", label: "Volume" },
];

export const FIB_RATIOS = [0, 0.236, 0.382, 0.5, 0.618, 0.786, 1] as const;

export function layoutTileCount(layout: TradeLayoutMode): number {
  switch (layout) {
    case "1x1":
      return 1;
    case "1x2":
    case "2x1":
      return 2;
    case "2x2":
      return 4;
    case "3x3":
      return 9;
    case "4x4":
      return 16;
    case "6x3":
      return 18;
  }
}

const DEFAULT_SEEDS: {
  venue: Venue;
  symbol: string;
  interval: Interval;
  style: CandleStyle;
}[] = [
  { venue: "hyperliquid", symbol: "BTC", interval: "1h", style: "standard" },
  { venue: "hyperliquid", symbol: "ETH", interval: "1h", style: "standard" },
  {
    venue: "hyperliquid",
    symbol: "SOL",
    interval: "15m",
    style: "heikin_ashi",
  },
  { venue: "hyperliquid", symbol: "HYPE", interval: "15m", style: "standard" },
  { venue: "hyperliquid", symbol: "kPEPE", interval: "15m", style: "standard" },
  { venue: "hyperliquid", symbol: "DOGE", interval: "1h", style: "standard" },
  { venue: "hyperliquid", symbol: "SUI", interval: "15m", style: "renko" },
  { venue: "hyperliquid", symbol: "ARB", interval: "5m", style: "standard" },
  { venue: "hyperliquid", symbol: "AVAX", interval: "1h", style: "standard" },
  { venue: "hyperliquid", symbol: "BNB", interval: "1h", style: "standard" },
  { venue: "hyperliquid", symbol: "APT", interval: "1h", style: "standard" },
  { venue: "hyperliquid", symbol: "ADA", interval: "1h", style: "standard" },
  { venue: "hyperliquid", symbol: "OP", interval: "15m", style: "standard" },
  { venue: "hyperliquid", symbol: "TIA", interval: "15m", style: "standard" },
  { venue: "hyperliquid", symbol: "WIF", interval: "15m", style: "standard" },
  { venue: "hyperliquid", symbol: "AAVE", interval: "1h", style: "standard" },
  { venue: "hyperliquid", symbol: "ATOM", interval: "1h", style: "standard" },
  { venue: "hyperliquid", symbol: "NEAR", interval: "1h", style: "standard" },
];

export function createTile(index: number): ChartTileConfig {
  const seed = DEFAULT_SEEDS[index % DEFAULT_SEEDS.length];
  return {
    id: `tile-${index + 1}`,
    venue: seed.venue,
    symbol: seed.symbol,
    interval: seed.interval,
    style: seed.style,
    drawings: [],
    paperOrders: [],
  };
}

export function ensureTilesForLayout(
  tiles: ChartTileConfig[],
  layout: TradeLayoutMode,
): ChartTileConfig[] {
  const target = layoutTileCount(layout);
  const next = tiles.slice(0, 18);
  while (next.length < Math.max(target, 4)) {
    next.push(createTile(next.length));
  }
  return next;
}

export function venueDisplayName(venue: string): string {
  switch (venue.trim().toLowerCase()) {
    case "hyperliquid":
      return "Hyperliquid";
    case "binance":
      return "Binance";
    case "coinbase":
      return "Coinbase";
    case "kraken":
      return "Kraken";
    case "bybit":
      return "Bybit";
    case "okx":
      return "OKX";
    case "deribit":
      return "Deribit";
    case "bitstamp":
      return "Bitstamp";
    case "gemini":
      return "Gemini";
    case "alpaca":
      return "Alpaca";
    case "solana":
      return "Solana";
    case "dex":
      return "Multi-Chain DEX";
    case "fred":
      return "FRED";
    case "lighter":
    case "lighter_testnet":
      return "Lighter";
    case "yahoo":
      return "Indices";
    case "equities":
      return "Stocks";
    case "custom":
      return "Custom";
    default:
      return venue ? venue.charAt(0).toUpperCase() + venue.slice(1) : "Market";
  }
}

export function formatHyperliquidDisplayPair(
  instOrSymbol: Instrument | string,
): string {
  if (typeof instOrSymbol !== "string") {
    if (instOrSymbol.isSpot) {
      return instOrSymbol.symbol.includes("/")
        ? instOrSymbol.symbol
        : `${instOrSymbol.base}/${instOrSymbol.quote || "USDC"}`;
    }
    const rawBase =
      instOrSymbol.base ||
      (instOrSymbol.symbol.includes(":")
        ? instOrSymbol.symbol.split(":", 2)[1]
        : instOrSymbol.symbol);
    return `${rawBase}-${instOrSymbol.quote || "USDC"}`;
  }
  const clean = instOrSymbol.trim();
  if (!clean) return "BTC-USDC";
  if (clean.includes("/") || clean.endsWith("-USDC")) {
    return clean;
  }
  const base = clean.includes(":")
    ? clean.split(":", 2)[1]
    : clean.replace(/-PERP$/i, "");
  return `${base}-USDC`;
}

export function formatHyperliquidFunding8h(
  inst: Instrument | null | undefined,
): string {
  if (!inst || inst.isSpot) return "—";
  const rate8h =
    typeof inst.funding8hRate === "number" &&
    Number.isFinite(inst.funding8hRate)
      ? inst.funding8hRate
      : typeof inst.fundingRate === "number" &&
          Number.isFinite(inst.fundingRate)
        ? inst.fundingRate * 8
        : null;
  if (rate8h === null) return "—";
  return `${(rate8h * 100).toFixed(4)}%`;
}

const SUBSCRIPT_DIGITS = ["₀", "₁", "₂", "₃", "₄", "₅", "₆", "₇", "₈", "₉"];

function toSubscriptDigits(n: number): string {
  return String(n)
    .split("")
    .map((ch) => SUBSCRIPT_DIGITS[Number(ch)] ?? ch)
    .join("");
}

/**
 * Formats USD token prices compactly, compressing >=3 leading fractional zeros
 * using Unicode subscripts (e.g. 0.000582 -> "$0.0₃582", 0.0000314 -> "$0.0₄314").
 */
export function formatSubscriptUsdPrice(price: number): string {
  if (!Number.isFinite(price) || price <= 0) return "—";
  if (price >= 0.001) return `$${formatMarketPrice(price)}`;
  const exp = price.toExponential(3);
  const m = /^(\d)\.?(\d*)e-(\d+)$/i.exec(exp);
  if (!m) return `$${formatMarketPrice(price)}`;
  const expPow = Number(m[3]);
  const zeroCount = expPow - 1;
  if (zeroCount < 3) return `$${formatMarketPrice(price)}`;
  const sig = `${m[1]}${m[2]}`.replace(/0+$/, "").slice(0, 4) || m[1];
  return `$0.0${toSubscriptDigits(zeroCount)}${sig}`;
}

export function formatCompactTokenAge(
  createdAtSec?: number,
  nowSec = Math.floor(Date.now() / 1000),
): string {
  if (!createdAtSec || createdAtSec <= 0 || createdAtSec > nowSec + 300) {
    return "";
  }
  const diff = Math.max(0, nowSec - createdAtSec);
  if (diff < 3600) return `${Math.max(1, Math.floor(diff / 60))}m`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h`;
  if (diff < 86400 * 60) return `${Math.floor(diff / 86400)}d`;
  if (diff < 86400 * 365) return `${Math.floor(diff / (86400 * 30))}mo`;
  return `${Math.floor(diff / (86400 * 365))}y`;
}

export type HyperliquidAssetCategory =
  "crypto" | "stocks" | "forex" | "commodities" | "indices";

const HL_INDEX_BASES = new Set([
  "SP500",
  "SPX",
  "XYZ100",
  "NDX",
  "NDQ",
  "NAS100",
  "DJI",
  "US500",
  "US30",
  "JP225",
  "NIKKEI",
  "DE40",
  "DAX",
  "UK100",
  "FTSE",
  "RUSSELL",
  "VIX",
  "DXY",
  "HK50",
  "CN50",
  "EU50",
  "KR200",
  "SEMI",
  "MAG7",
  "BIOTECH",
  "DEFENSE",
  "NUCLEAR",
  "ENERGY",
  "INFOTECH",
  "ROBOT",
  "AI",
  "USBOND",
  "US10Y",
  "US2Y",
]);

const HL_COMMODITY_BASES = new Set([
  "GOLD",
  "XAU",
  "SILVER",
  "XAG",
  "CL",
  "WTI",
  "USOIL",
  "BRENT",
  "BRENTOIL",
  "ALUMINIUM",
  "NG",
  "NATGAS",
  "NGAS",
  "COPPER",
  "HG",
  "XCU",
  "PLATINUM",
  "XPT",
  "PALLADIUM",
  "XPD",
  "URANIUM",
  "PAXG",
  "COFFEE",
  "SUGAR",
  "CORN",
  "WHEAT",
  "SOY",
]);

const HL_FOREX_BASES = new Set([
  "EUR",
  "EURUSD",
  "JPY",
  "USDJPY",
  "GBP",
  "GBPUSD",
  "AUD",
  "AUDUSD",
  "CHF",
  "USDCHF",
  "CAD",
  "USDCAD",
  "NZD",
  "NZDUSD",
  "KRW",
  "USDKRW",
  "CNH",
  "USDCNH",
  "MXN",
  "BRL",
  "SGD",
  "HKD",
  "SEK",
  "NOK",
  "TRY",
  "ZAR",
  "EURGBP",
  "EURJPY",
  "GBPJPY",
]);

export function classifyHyperliquidMarketCategory(
  inst: Pick<
    Instrument,
    "symbol" | "base" | "category" | "isHip3" | "assetClass"
  >,
): HyperliquidAssetCategory {
  const isTradfi =
    inst.category === "tradfi" ||
    Boolean(inst.isHip3) ||
    inst.symbol.includes(":");
  const rawBase = (
    inst.base ||
    (inst.symbol.includes(":") ? inst.symbol.split(":", 2)[1] : inst.symbol)
  )
    .toUpperCase()
    .replace(/-(USDC|PERP|USD)$/i, "");
  if (HL_INDEX_BASES.has(rawBase) || inst.assetClass === "index") {
    return "indices";
  }
  if (HL_COMMODITY_BASES.has(rawBase) || inst.assetClass === "commodity") {
    return "commodities";
  }
  if (HL_FOREX_BASES.has(rawBase) || inst.assetClass === "forex") {
    return "forex";
  }
  if (isTradfi || inst.assetClass === "equity") {
    return "stocks";
  }
  return "crypto";
}

export function defaultTradeWorkspaceConfig(): TradeWorkspaceConfig {
  return {
    version: 1,
    layout: "1x1",
    syncCrosshair: true,
    linkGroup: "none",
    activeTileId: "tile-1",
    showWatchlist: true,
    showOrderflow: true,
    orderflowTab: "footprint",
    showReferenceFeeds: false,
    tiles: [0, 1, 2, 3].map(createTile),
    drawingsBySymbol: {},
    paperOrdersBySymbol: {},
  };
}

export function parseTradeWorkspaceConfig(
  raw: string | null,
): TradeWorkspaceConfig {
  const def = defaultTradeWorkspaceConfig();
  if (!raw) return def;
  try {
    const v = JSON.parse(raw) as Partial<TradeWorkspaceConfig>;
    if (!v || v.version !== 1) return def;
    const layout: TradeLayoutMode = (
      ["1x1", "1x2", "2x1", "2x2", "3x3", "4x4", "6x3"] as const
    ).includes(v.layout as TradeLayoutMode)
      ? (v.layout as TradeLayoutMode)
      : def.layout;
    const terminalTemplate: TradeTerminalTemplateId | undefined = (
      ["compact", "scalper", "macro", "multi_chart", "ai_bots"] as const
    ).includes(v.terminalTemplate as TradeTerminalTemplateId)
      ? (v.terminalTemplate as TradeTerminalTemplateId)
      : undefined;
    const orderflowTab: OrderflowTab = (
      [
        "ticket",
        "footprint",
        "dom",
        "tape",
        "heatmap",
        "composite",
        "options",
        "intel",
        "desk",
      ] as const
    ).includes(v.orderflowTab as OrderflowTab)
      ? (v.orderflowTab as OrderflowTab)
      : def.orderflowTab;
    const drawingsBySymbol: Record<string, ChartDrawing[]> = {};
    if (v.drawingsBySymbol && typeof v.drawingsBySymbol === "object") {
      for (const [k, list] of Object.entries(v.drawingsBySymbol).slice(0, 64)) {
        if (Array.isArray(list) && list.length > 0) {
          drawingsBySymbol[k] = list.slice(-32);
        }
      }
    }
    const paperOrdersBySymbol: Record<string, PaperOrderPreview[]> = {};
    if (v.paperOrdersBySymbol && typeof v.paperOrdersBySymbol === "object") {
      for (const [k, list] of Object.entries(v.paperOrdersBySymbol).slice(
        0,
        64,
      )) {
        if (Array.isArray(list) && list.length > 0) {
          paperOrdersBySymbol[k] = list.slice(-16);
        }
      }
    }
    const rawTiles = Array.isArray(v.tiles) ? v.tiles : [];
    const tiles: ChartTileConfig[] = rawTiles.slice(0, 18).map((item, idx) => {
      const rawVenue =
        typeof item?.venue === "string" && item.venue.trim()
          ? item.venue.trim().toLowerCase()
          : createTile(idx).venue;
      const allowedVenues = new Set<string>([
        ...ACTIVE_CHART_VENUES,
        ...REFERENCE_FEED_VENUES,
        "kraken",
      ]);
      const venue = allowedVenues.has(rawVenue) ? rawVenue : "hyperliquid";
      const symbol =
        typeof item?.symbol === "string" && item.symbol.trim()
          ? item.symbol
          : createTile(idx).symbol;
      const ovKey = symbolOverlayKey(venue, symbol);
      const legacyDrawings = Array.isArray(item?.drawings)
        ? item.drawings.slice(-32)
        : [];
      if (legacyDrawings.length > 0 && !drawingsBySymbol[ovKey]?.length) {
        drawingsBySymbol[ovKey] = legacyDrawings;
      }
      const legacyOrders = Array.isArray(item?.paperOrders)
        ? item.paperOrders.slice(-16)
        : [];
      if (legacyOrders.length > 0 && !paperOrdersBySymbol[ovKey]?.length) {
        paperOrdersBySymbol[ovKey] = legacyOrders;
      }
      const priceMode =
        item?.priceMode === "mcap" || item?.priceMode === "price"
          ? item.priceMode
          : undefined;
      const validProviders = new Set<SolanaOHLCVProviderId>([
        "auto",
        "geckoterminal",
        "birdeye",
        "coingecko_pro",
        "mobula",
      ]);
      const provider =
        typeof item?.provider === "string" &&
        validProviders.has(item.provider as SolanaOHLCVProviderId)
          ? (item.provider as SolanaOHLCVProviderId)
          : undefined;
      const validSeriesStyles = new Set<ChartSeriesStyle>([
        "candles",
        "hollow",
        "bars",
        "line",
        "area",
      ]);
      const seriesStyle =
        typeof item?.seriesStyle === "string" &&
        validSeriesStyles.has(item.seriesStyle as ChartSeriesStyle)
          ? (item.seriesStyle as ChartSeriesStyle)
          : undefined;
      const validPriceScales = new Set<ChartPriceScaleMode>([
        "normal",
        "log",
        "pct",
      ]);
      const priceScaleMode =
        typeof item?.priceScaleMode === "string" &&
        validPriceScales.has(item.priceScaleMode as ChartPriceScaleMode)
          ? (item.priceScaleMode as ChartPriceScaleMode)
          : undefined;
      return {
        id:
          typeof item?.id === "string" && item.id.trim()
            ? item.id
            : `tile-${idx + 1}`,
        venue,
        symbol,
        ...(typeof item?.label === "string" && item.label.trim()
          ? { label: item.label.trim() }
          : {}),
        ...(typeof item?.coinId === "string" && item.coinId.trim()
          ? { coinId: item.coinId.trim() }
          : {}),
        ...(typeof item?.pool === "string" && item.pool.trim()
          ? { pool: item.pool.trim() }
          : {}),
        ...(priceMode ? { priceMode } : {}),
        ...(provider ? { provider } : {}),
        ...(typeof item?.showSwapMarkers === "boolean"
          ? { showSwapMarkers: item.showSwapMarkers }
          : {}),
        interval: CHART_INTERVALS.includes(item?.interval as Interval)
          ? (item.interval as Interval)
          : "1h",
        style: CANDLE_STYLES.some((s) => s.id === item?.style)
          ? (item.style as CandleStyle)
          : "standard",
        ...(seriesStyle ? { seriesStyle } : {}),
        ...(priceScaleMode ? { priceScaleMode } : {}),
        ...(item?.invertScale === true ? { invertScale: true } : {}),
        ...(typeof item?.scriptId === "string" && item.scriptId.trim()
          ? { scriptId: item.scriptId.trim() }
          : {}),
        ...(Array.isArray(item?.indicators) && item.indicators.length > 0
          ? {
              indicators: item.indicators
                .filter(
                  (ind): ind is ChartIndicatorEntry =>
                    Boolean(ind) &&
                    typeof ind.scriptId === "string" &&
                    ind.scriptId.trim().length > 0,
                )
                .slice(0, 6)
                .map((ind) => {
                  const params: Record<string, number> = {};
                  if (ind.params && typeof ind.params === "object") {
                    for (const [k, val] of Object.entries(ind.params)) {
                      if (typeof val === "number" && Number.isFinite(val)) {
                        params[k] = val;
                      }
                    }
                  }
                  return {
                    scriptId: ind.scriptId.trim(),
                    visible: ind.visible !== false,
                    ...(typeof ind.color === "string" && ind.color.trim()
                      ? { color: ind.color.trim() }
                      : {}),
                    ...(Object.keys(params).length > 0 ? { params } : {}),
                  };
                }),
            }
          : typeof item?.scriptId === "string" && item.scriptId.trim()
            ? {
                indicators: [{ scriptId: item.scriptId.trim(), visible: true }],
              }
            : {}),
        ...(item?.compareOverlay &&
        typeof item.compareOverlay === "object" &&
        typeof item.compareOverlay.venue === "string" &&
        typeof item.compareOverlay.symbol === "string" &&
        item.compareOverlay.venue.trim() &&
        item.compareOverlay.symbol.trim()
          ? {
              compareOverlay: {
                venue: item.compareOverlay.venue.trim().toLowerCase(),
                symbol: item.compareOverlay.symbol.trim(),
                label:
                  typeof item.compareOverlay.label === "string" &&
                  item.compareOverlay.label.trim()
                    ? item.compareOverlay.label.trim()
                    : item.compareOverlay.symbol.trim(),
              },
            }
          : {}),
        ...(item?.overlays && typeof item.overlays === "object"
          ? {
              overlays: {
                ...(typeof item.overlays.positions === "boolean"
                  ? { positions: item.overlays.positions }
                  : {}),
                ...(typeof item.overlays.openOrders === "boolean"
                  ? { openOrders: item.overlays.openOrders }
                  : {}),
                ...(typeof item.overlays.tpSl === "boolean"
                  ? { tpSl: item.overlays.tpSl }
                  : {}),
                closedTrades: Boolean(item.overlays.closedTrades),
                heatmap: Boolean(item.overlays.heatmap),
                tpo: Boolean(item.overlays.tpo),
                liquidations: Boolean(item.overlays.liquidations),
                compositePane: Boolean(item.overlays.compositePane),
                optionsGex: Boolean(item.overlays.optionsGex),
                ...(item.overlays.volumeProfile === "visible" ||
                item.overlays.volumeProfile === "session" ||
                item.overlays.volumeProfile === "off"
                  ? { volumeProfile: item.overlays.volumeProfile }
                  : {}),
                oiFundingPane: Boolean(item.overlays.oiFundingPane),
                ...(typeof item.overlays.crossVenueOrders === "boolean"
                  ? { crossVenueOrders: item.overlays.crossVenueOrders }
                  : {}),
                ...(item.overlays.newsMode === "off" ||
                item.overlays.newsMode === "symbol" ||
                item.overlays.newsMode === "breaking" ||
                item.overlays.newsMode === "all"
                  ? { newsMode: item.overlays.newsMode }
                  : {}),
                economicCalendar: Boolean(item.overlays.economicCalendar),
                ...(item.overlays.calendarImpact === "all" ||
                item.overlays.calendarImpact === "high"
                  ? { calendarImpact: item.overlays.calendarImpact }
                  : {}),
                estimatedLiqMap: Boolean(item.overlays.estimatedLiqMap),
                onCandleFootprint: Boolean(item.overlays.onCandleFootprint),
                ...(typeof item.overlays.taskOverlays === "boolean"
                  ? { taskOverlays: item.overlays.taskOverlays }
                  : {}),
                smcStructure: Boolean(item.overlays.smcStructure),
                fvgZones: Boolean(item.overlays.fvgZones),
                sessionSweeps: Boolean(item.overlays.sessionSweeps),
              },
            }
          : {}),
        drawings: [],
        paperOrders: [],
      };
    });
    const padded = ensureTilesForLayout(tiles, layout);
    const activeTileId =
      typeof v.activeTileId === "string" &&
      padded.some((t) => t.id === v.activeTileId)
        ? v.activeTileId
        : padded[0].id;
    const linkGroup: TradeLinkGroup = (
      ["none", "red", "blue", "green"] as const
    ).includes(v.linkGroup as TradeLinkGroup)
      ? (v.linkGroup as TradeLinkGroup)
      : "none";
    let freeformLayout: Record<string, unknown> | undefined;
    if (
      v.freeformLayout &&
      typeof v.freeformLayout === "object" &&
      !Array.isArray(v.freeformLayout)
    ) {
      try {
        if (JSON.stringify(v.freeformLayout).length <= 65536) {
          freeformLayout = v.freeformLayout as Record<string, unknown>;
        }
      } catch {
        /* ignore oversized or non-serializable layout */
      }
    }
    return {
      version: 1,
      layout,
      ...(terminalTemplate ? { terminalTemplate } : {}),
      syncCrosshair: v.syncCrosshair !== false,
      syncSymbol: Boolean(v.syncSymbol),
      syncInterval: Boolean(v.syncInterval),
      linkGroup,
      activeTileId,
      showWatchlist: v.showWatchlist !== false,
      showOrderflow: v.showOrderflow !== false,
      orderflowTab,
      showReferenceFeeds: Boolean(v.showReferenceFeeds),
      ...(v.freeform ? { freeform: true } : {}),
      ...(freeformLayout ? { freeformLayout } : {}),
      tiles: padded,
      drawingsBySymbol,
      paperOrdersBySymbol,
    };
  } catch {
    return def;
  }
}

export function computeFibLevels(
  p1Price: number,
  p2Price: number,
): { ratio: number; price: number; label: string }[] {
  if (!Number.isFinite(p1Price) || !Number.isFinite(p2Price)) return [];
  const high = Math.max(p1Price, p2Price);
  const low = Math.min(p1Price, p2Price);
  const span = high - low;
  const digits = Math.max(Math.abs(p1Price), Math.abs(p2Price)) < 0.01 ? 8 : 4;
  return FIB_RATIOS.map((ratio) => ({
    ratio,
    price: Number((high - span * ratio).toFixed(digits)),
    label: `${(ratio * 100).toFixed(1)}%`,
  }));
}

export function formatMarketPrice(price: number): string {
  if (!Number.isFinite(price)) return "—";
  const abs = Math.abs(price);
  if (abs === 0) return "0.00";
  if (abs >= 1000) return price.toFixed(2);
  if (abs >= 1) return price.toFixed(3);
  if (abs >= 0.01) return price.toFixed(5);
  const decimals = Math.min(10, Math.max(6, -Math.floor(Math.log10(abs)) + 4));
  return price.toFixed(decimals).replace(/0+$/, "").replace(/\.$/, "");
}

export function formatCompactVolume(vol: number): string {
  if (!Number.isFinite(vol)) return "0";
  const abs = Math.abs(vol);
  if (abs >= 1e9) return `${(vol / 1e9).toFixed(2)}B`;
  if (abs >= 1e6) return `${(vol / 1e6).toFixed(2)}M`;
  if (abs >= 1e3) return `${(vol / 1e3).toFixed(1)}K`;
  return vol.toFixed(2);
}

export type MarketRequestClient = {
  mode: string;
  request: <T>(
    route: string,
    method?: string,
    body?: unknown,
    signal?: AbortSignal,
  ) => Promise<T>;
  rawFetch?: (route: string, init?: RequestInit) => Promise<Response>;
  streamGet: (
    route: string,
    options: {
      signal?: AbortSignal;
      onEvent: (frame: SSEFrame) => void;
    },
  ) => Promise<void>;
};

export async function fetchCandles(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  interval: Interval,
  style: CandleStyle,
  limit = 160,
  signal?: AbortSignal,
  opts?: CandleFetchOptions,
): Promise<CandleSeries> {
  if (client.mode !== "ready") {
    return {
      venue,
      symbol,
      interval,
      style,
      candles: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  const q = new URLSearchParams({
    venue,
    symbol,
    interval,
    style,
    limit: String(limit),
  });
  if (typeof opts?.from === "number" && opts.from > 0) {
    q.set("from", String(Math.floor(opts.from)));
  }
  if (typeof opts?.to === "number" && opts.to > 0) {
    q.set("to", String(Math.floor(opts.to)));
  }
  if (opts?.pool?.trim()) {
    q.set("pool", opts.pool.trim());
  }
  if (opts?.mode && opts.mode !== "price") {
    q.set("mode", opts.mode);
  }
  if (opts?.provider && opts.provider !== "auto") {
    q.set("provider", opts.provider);
  }
  if (opts?.network === "testnet") {
    q.set("network", "testnet");
  }
  return client.request<CandleSeries>(
    `market/candles?${q.toString()}`,
    "GET",
    undefined,
    signal,
  );
}

const INSTRUMENTS_CACHE_TTL_MS = 15_000;
import { livePriceStore } from "./live-price-store";

const SHORT_TTL_CACHE_MAX = 96;
const shortTTLCache = new Map<string, { value: unknown; fetchedAt: number }>();
const shortTTLInflight = new Map<string, Promise<unknown>>();

export function clearShortTTLCaches(): void {
  shortTTLCache.clear();
  shortTTLInflight.clear();
}

function raceWithSignal<T>(
  promise: Promise<T>,
  signal?: AbortSignal,
): Promise<T> {
  if (!signal) return promise;
  if (signal.aborted) {
    return Promise.reject(
      signal.reason ?? new DOMException("Aborted", "AbortError"),
    );
  }
  return new Promise<T>((resolve, reject) => {
    const onAbort = () =>
      reject(signal.reason ?? new DOMException("Aborted", "AbortError"));
    signal.addEventListener("abort", onAbort, { once: true });
    promise.then(
      (v) => {
        signal.removeEventListener("abort", onAbort);
        resolve(v);
      },
      (err) => {
        signal.removeEventListener("abort", onAbort);
        reject(err);
      },
    );
  });
}

function cachedShortTTL<T>(
  key: string,
  ttlMs: number,
  fetcher: () => Promise<T>,
  signal?: AbortSignal,
  force?: boolean,
): Promise<T> {
  if (!force) {
    const hit = shortTTLCache.get(key);
    if (hit && Date.now() - hit.fetchedAt < ttlMs) {
      shortTTLCache.delete(key);
      shortTTLCache.set(key, hit);
      return Promise.resolve(hit.value as T);
    }
    const inflight = shortTTLInflight.get(key) as Promise<T> | undefined;
    if (inflight) {
      return raceWithSignal(inflight, signal);
    }
  }
  const p = fetcher()
    .then((val) => {
      shortTTLCache.delete(key);
      shortTTLCache.set(key, { value: val, fetchedAt: Date.now() });
      while (shortTTLCache.size > SHORT_TTL_CACHE_MAX) {
        const oldest = shortTTLCache.keys().next().value;
        if (oldest !== undefined) shortTTLCache.delete(oldest);
        else break;
      }
      return val;
    })
    .finally(() => {
      shortTTLInflight.delete(key);
    });
  shortTTLInflight.set(key, p);
  return raceWithSignal(p, signal);
}

const instrumentsCache = new Map<
  string,
  { items: Instrument[]; fetchedAt: number }
>();
const instrumentsInflight = new Map<string, Promise<Instrument[]>>();

export function clearInstrumentsCache() {
  instrumentsCache.clear();
  clearShortTTLCaches();
}

if (typeof window !== "undefined") {
  window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, () => {
    clearInstrumentsCache();
  });
}

export interface BootstrapMarketFeedsResult {
  scope?: string;
  enabled: string[];
  skippedUserDisabled?: string[];
  count: number;
}

export async function startCoreMarketFeeds(
  client: MarketRequestClient,
  opts?: { scope?: "trading" | "news"; forceReset?: boolean },
): Promise<BootstrapMarketFeedsResult> {
  if (client.mode !== "ready") return { enabled: [], count: 0 };
  const body =
    opts && (opts.scope || opts.forceReset)
      ? { scope: opts.scope, forceReset: Boolean(opts.forceReset) }
      : undefined;
  const res = await client.request<BootstrapMarketFeedsResult>(
    body ? "market/feeds/bootstrap" : "market/core-feeds/start",
    "POST",
    body,
  );
  clearInstrumentsCache();
  notifyDataPluginsChanged();
  return {
    scope: res?.scope,
    enabled: res?.enabled ?? [],
    skippedUserDisabled: res?.skippedUserDisabled ?? [],
    count: res?.count ?? 0,
  };
}

export interface AllMidsSnapshot {
  venue: string;
  full?: boolean;
  mids: Record<string, number>;
  timestamp: number;
}

export async function fetchAllMids(
  client: MarketRequestClient,
  opts?: { venue?: string; network?: "mainnet" | "testnet"; force?: boolean },
  signal?: AbortSignal,
): Promise<AllMidsSnapshot> {
  const venue = effectiveHyperliquidStreamVenue(
    opts?.venue ?? "hyperliquid",
    opts?.network,
  );
  if (client.mode !== "ready") {
    return { venue, full: true, mids: {}, timestamp: 0 };
  }
  const q = new URLSearchParams({ venue });
  if (opts?.network === "testnet") q.set("network", "testnet");
  return cachedShortTTL(
    `mids:${q.toString()}`,
    2500,
    async () => {
      const snap = await client.request<AllMidsSnapshot>(
        `market/mids?${q.toString()}`,
        "GET",
      );
      if (snap?.mids) {
        livePriceStore.applyAllMids(
          snap.venue || venue,
          snap.mids,
          snap.timestamp,
          opts?.network,
        );
      }
      return snap ?? { venue, full: true, mids: {}, timestamp: 0 };
    },
    signal,
    opts?.force,
  );
}

export async function fetchInstruments(
  client: MarketRequestClient,
  venue?: string,
  signal?: AbortSignal,
  opts?: { force?: boolean; network?: "mainnet" | "testnet" },
): Promise<Instrument[]> {
  if (client.mode !== "ready") return [];
  const baseKey = (venue ?? "").trim().toLowerCase() || "__all__";
  const netKey = opts?.network === "testnet" ? "testnet" : "";
  const key = netKey ? `${baseKey}:${netKey}` : baseKey;
  if (!opts?.force) {
    const cached = instrumentsCache.get(key);
    if (cached && Date.now() - cached.fetchedAt < INSTRUMENTS_CACHE_TTL_MS) {
      return cached.items;
    }
    const pending = instrumentsInflight.get(key);
    if (pending) return pending;
  }
  const q = new URLSearchParams();
  if (baseKey !== "__all__") q.set("venue", baseKey);
  if (netKey) q.set("network", netKey);
  const route = q.toString()
    ? `market/instruments?${q.toString()}`
    : "market/instruments";
  const p = client
    .request<{ instruments?: Instrument[]; disabled?: boolean }>(
      route,
      "GET",
      undefined,
      signal,
    )
    .then((res) => {
      const items = res.instruments ?? [];
      if (!res.disabled && items.length > 0) {
        instrumentsCache.set(key, { items, fetchedAt: Date.now() });
        livePriceStore.seedInstruments(items, opts?.network);
      }
      return items;
    })
    .finally(() => {
      instrumentsInflight.delete(key);
    });
  instrumentsInflight.set(key, p);
  return p;
}

const SOLANA_POOLS_CACHE_TTL_MS = 5 * 60_000;
const SOLANA_POOLS_CACHE_MAX = 64;
const solanaPoolsCache = new Map<
  string,
  { pools: SolanaPoolInfo[]; fetchedAt: number }
>();

export function clearSolanaPoolsCache() {
  solanaPoolsCache.clear();
}

export async function fetchSolanaPools(
  client: MarketRequestClient,
  mint: string,
  signal?: AbortSignal,
  opts?: { force?: boolean },
): Promise<SolanaPoolInfo[]> {
  const clean = mint.trim();
  if (client.mode !== "ready" || !clean) return [];
  if (!opts?.force) {
    const cached = solanaPoolsCache.get(clean);
    if (cached && Date.now() - cached.fetchedAt < SOLANA_POOLS_CACHE_TTL_MS) {
      return cached.pools;
    }
  }
  const q = new URLSearchParams({ mint: clean });
  if (opts?.force) q.set("fresh", "1");
  const res = await client.request<{ pools?: SolanaPoolInfo[] }>(
    `market/solana/pools?${q.toString()}`,
    "GET",
    undefined,
    signal,
  );
  const pools = res.pools ?? [];
  if (solanaPoolsCache.size >= SOLANA_POOLS_CACHE_MAX) {
    const oldest = solanaPoolsCache.keys().next().value;
    if (oldest !== undefined) solanaPoolsCache.delete(oldest);
  }
  solanaPoolsCache.set(clean, { pools, fetchedAt: Date.now() });
  return pools;
}

export async function fetchSolanaSwapMarkers(
  client: MarketRequestClient,
  walletId: string,
  mint: string,
  limit = 200,
  signal?: AbortSignal,
): Promise<SolanaSwapMarkersResponse> {
  const cleanMint = mint.trim();
  const empty: SolanaSwapMarkersResponse = {
    mint: cleanMint,
    walletId,
    markers: [],
    count: 0,
    costBasisUsd: 0,
    totalBought: 0,
    totalSold: 0,
    netPosition: 0,
    realizedPnlUsd: 0,
  };
  if (client.mode !== "ready" || !cleanMint) return empty;
  const q = new URLSearchParams({
    mint: cleanMint,
    limit: String(limit),
  });
  if (walletId.trim()) q.set("walletId", walletId.trim());
  return client.request<SolanaSwapMarkersResponse>(
    `market/solana/markers?${q.toString()}`,
    "GET",
    undefined,
    signal,
  );
}

export const SOL_NATIVE_MINT = "So11111111111111111111111111111111111111112";

function stripHyperliquidSuffix(raw: string): string {
  const trimmed = raw.trim();
  for (const suf of ["-PERP", "-perp", "-USDC", "-usdc", "-USD", "-usd"]) {
    if (trimmed.length > suf.length && trimmed.endsWith(suf)) {
      return trimmed.slice(0, -suf.length);
    }
  }
  return trimmed;
}

export function effectiveHyperliquidTileCoinId(
  tile: Pick<ChartTileConfig, "venue" | "symbol" | "coinId">,
): string | undefined {
  if (tile.venue.trim().toLowerCase() !== "hyperliquid") return undefined;
  const cid = tile.coinId?.trim();
  if (!cid) return undefined;
  if (cid.startsWith("@")) return cid;
  const symBase = stripHyperliquidSuffix(tile.symbol).toUpperCase();
  const cidBase = stripHyperliquidSuffix(cid).toUpperCase();
  return symBase && cidBase === symBase ? cid : undefined;
}

export function matchInstrumentSymbol(
  venue: string,
  tileSymbol: string,
  targetSymbol: string,
  tileCoinId?: string,
  targetCoinId?: string,
): boolean {
  const v = venue.trim().toLowerCase();
  const a = tileSymbol.trim();
  const b = targetSymbol.trim();
  if (!a || !b) return false;
  if (v === "solana") {
    const normSol = (s: string) =>
      s.toUpperCase() === "SOL" ? SOL_NATIVE_MINT : s;
    return normSol(a) === normSol(b);
  }
  const aBase = stripHyperliquidSuffix(a).toUpperCase();
  const bBase = stripHyperliquidSuffix(b).toUpperCase();
  if (aBase === bBase) return true;
  const cid = tileCoinId
    ? stripHyperliquidSuffix(tileCoinId).toUpperCase()
    : "";
  const tcid = targetCoinId
    ? stripHyperliquidSuffix(targetCoinId).toUpperCase()
    : "";
  if (cid && (cid === bBase || (tcid && cid === tcid))) return true;
  if (tcid && aBase === tcid) return true;
  return false;
}

export function scaleCandleByFactor(c: Candle, factor: number): Candle {
  if (!Number.isFinite(factor) || factor <= 0 || factor === 1) return c;
  return {
    ...c,
    open: c.open * factor,
    high: c.high * factor,
    low: c.low * factor,
    close: c.close * factor,
  };
}

export function formatCompactMarketCap(val: number): string {
  if (!Number.isFinite(val)) return "—";
  const abs = Math.abs(val);
  const sign = val < 0 ? "-" : "";
  if (abs >= 1e9) return `${sign}$${(abs / 1e9).toFixed(2)}B`;
  if (abs >= 1e6) return `${sign}$${(abs / 1e6).toFixed(2)}M`;
  if (abs >= 1e3) return `${sign}$${(abs / 1e3).toFixed(1)}K`;
  if (abs >= 1) return `${sign}$${abs.toFixed(0)}`;
  return `${sign}$${abs.toFixed(2)}`;
}

export function mergeCandlesAscending(
  older: Candle[],
  newer: Candle[],
  maxBars = 2000,
): Candle[] {
  const byTime = new Map<number, Candle>();
  for (const bar of older) {
    if (Number.isFinite(bar.time)) byTime.set(bar.time, bar);
  }
  for (const bar of newer) {
    if (Number.isFinite(bar.time)) byTime.set(bar.time, bar);
  }
  const merged = Array.from(byTime.values()).sort((a, b) => a.time - b.time);
  return merged.length > maxBars ? merged.slice(-maxBars) : merged;
}

export function candleCacheKey(
  venue: string,
  symbol: string,
  interval: string,
  style: string,
  opts?: CandleFetchOptions,
): string {
  const v = venue.trim().toLowerCase();
  const s = v === "solana" ? symbol.trim() : symbol.trim().toUpperCase();
  return [
    v,
    s,
    interval,
    style,
    opts?.pool?.trim() || "",
    opts?.mode || "price",
    opts?.provider || "auto",
    opts?.network || "mainnet",
  ].join("|");
}

export class CandleSeriesCache {
  private entries = new Map<
    string,
    { series: CandleSeries; cachedAt: number }
  >();
  constructor(
    private maxEntries = 32,
    private softTtlMs = 15_000,
    private staleTtlMs = 300_000,
  ) {}

  get(
    key: string,
    nowMs = Date.now(),
  ): { series: CandleSeries; fresh: boolean } | null {
    const entry = this.entries.get(key);
    if (!entry) return null;
    const age = nowMs - entry.cachedAt;
    if (age > this.staleTtlMs) {
      this.entries.delete(key);
      return null;
    }
    this.entries.delete(key);
    this.entries.set(key, entry);
    return { series: entry.series, fresh: age < this.softTtlMs };
  }

  set(key: string, series: CandleSeries, nowMs = Date.now()): void {
    this.entries.delete(key);
    if (this.entries.size >= this.maxEntries) {
      const oldest = this.entries.keys().next().value;
      if (oldest !== undefined) this.entries.delete(oldest);
    }
    this.entries.set(key, { series, cachedAt: nowMs });
  }

  invalidatePrefix(prefix: string): void {
    for (const k of this.entries.keys()) {
      if (k.startsWith(prefix)) this.entries.delete(k);
    }
  }

  clear(): void {
    this.entries.clear();
  }
}

export const candleSeriesCache = new CandleSeriesCache();

export async function fetchOrderBook(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  limit = 14,
  signal?: AbortSignal,
  opts?: { network?: "mainnet" | "testnet"; force?: boolean },
): Promise<OrderBookSnapshot> {
  if (client.mode !== "ready") {
    return {
      venue,
      symbol,
      time: 0,
      bids: [],
      asks: [],
      spread: 0,
      midPrice: 0,
      source: "offline",
    };
  }
  const q = new URLSearchParams({ venue, symbol, limit: String(limit) });
  if (opts?.network === "testnet") q.set("network", "testnet");
  const route = `market/orderbook?${q.toString()}`;
  return cachedShortTTL(
    route,
    2500,
    () => client.request<OrderBookSnapshot>(route, "GET"),
    signal,
    opts?.force,
  );
}

export async function fetchTrades(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  limit = 40,
  signal?: AbortSignal,
  opts?: { network?: "mainnet" | "testnet"; pool?: string; force?: boolean },
): Promise<TradeTick[]> {
  if (client.mode !== "ready") return [];
  const q = new URLSearchParams({ venue, symbol, limit: String(limit) });
  if (opts?.network === "testnet") q.set("network", "testnet");
  if (opts?.pool?.trim()) q.set("pool", opts.pool.trim());
  const route = `market/trades?${q.toString()}`;
  return cachedShortTTL(
    route,
    3000,
    async () => {
      const res = await client.request<{ trades: TradeTick[] }>(route, "GET");
      return res.trades ?? [];
    },
    signal,
    opts?.force,
  );
}

export async function fetchFootprint(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  interval: Interval,
  limit = 24,
  signal?: AbortSignal,
  opts?: {
    stepSize?: number;
    tickMult?: number;
    network?: "mainnet" | "testnet";
    force?: boolean;
  },
): Promise<FootprintSeries> {
  if (client.mode !== "ready") {
    return {
      venue,
      symbol,
      interval,
      stepSize: 0,
      bars: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  const q = new URLSearchParams({
    venue,
    symbol,
    interval,
    limit: String(limit),
  });
  if (opts?.stepSize && opts.stepSize > 0) {
    q.set("stepSize", String(opts.stepSize));
  }
  if (opts?.tickMult && opts.tickMult > 1) {
    q.set("tickMult", String(Math.round(opts.tickMult)));
  }
  if (opts?.network === "testnet") {
    q.set("network", "testnet");
  }
  const route = `market/footprint?${q.toString()}`;
  return cachedShortTTL(
    route,
    6000,
    () => client.request<FootprintSeries>(route, "GET"),
    signal,
    opts?.force,
  );
}

export async function fetchWatchlists(
  client: MarketRequestClient,
  signal?: AbortSignal,
): Promise<Watchlist[]> {
  if (client.mode !== "ready") return [];
  const res = await client.request<{ watchlists: Watchlist[] }>(
    "market/watchlists",
    "GET",
    undefined,
    signal,
  );
  return res.watchlists ?? [];
}

export async function saveWatchlist(
  client: MarketRequestClient,
  watchlist: Watchlist,
): Promise<Watchlist> {
  if (client.mode !== "ready") return watchlist;
  return client.request<Watchlist>("market/watchlists", "PUT", watchlist);
}

export async function deleteWatchlist(
  client: MarketRequestClient,
  id: string,
): Promise<void> {
  if (client.mode !== "ready") return;
  await client.request(`market/watchlists/${encodeURIComponent(id)}`, "DELETE");
}

export async function fetchDrawings(
  client: MarketRequestClient,
  opts?: { venue?: string; symbol?: string; interval?: string },
  signal?: AbortSignal,
): Promise<ChartDrawing[]> {
  if (client.mode !== "ready") {
    return [];
  }
  const params = new URLSearchParams();
  if (opts?.venue) params.set("venue", opts.venue);
  if (opts?.symbol) params.set("symbol", opts.symbol);
  if (opts?.interval) params.set("interval", opts.interval);
  const qs = params.toString();
  const res = await client.request<{ drawings?: ChartDrawing[] }>(
    qs ? `market/drawings?${qs}` : "market/drawings",
    "GET",
    undefined,
    signal,
  );
  return res.drawings ?? [];
}

export async function saveDrawing(
  client: MarketRequestClient,
  drawing: ChartDrawing,
): Promise<ChartDrawing> {
  if (client.mode !== "ready") return drawing;
  return client.request<ChartDrawing>("market/drawings", "PUT", drawing);
}

export async function deleteDrawing(
  client: MarketRequestClient,
  id: string,
): Promise<void> {
  if (client.mode !== "ready") return;
  await client.request(`market/drawings/${encodeURIComponent(id)}`, "DELETE");
}

export type CustomFeedSummary = {
  venue?: string;
  symbol: string;
  interval: string;
  barCount: number;
  lastTime: number;
  updatedAt: number;
};

export async function fetchCustomFeeds(
  client: MarketRequestClient,
  signal?: AbortSignal,
): Promise<CustomFeedSummary[]> {
  if (client.mode !== "ready") return [];
  const res = await client.request<{ feeds?: CustomFeedSummary[] }>(
    "market/custom-feeds",
    "GET",
    undefined,
    signal,
  );
  return res.feeds ?? [];
}

export async function ingestCustomCandles(
  client: MarketRequestClient,
  req: {
    venue?: string;
    symbol: string;
    interval?: string;
    format?: "csv" | "json" | "ndjson";
    mergeMode?: "fill_missing" | "overwrite";
    csv?: string;
    ndjson?: string;
    candles?: Candle[];
  },
): Promise<CustomFeedSummary> {
  if (client.mode !== "ready") {
    throw new Error("Connect Core before importing historical data.");
  }
  return client.request<CustomFeedSummary>("market/ingest", "POST", req);
}

export interface StoredSeriesSummary {
  venue: string;
  symbol: string;
  interval: string;
  barCount: number;
  firstTime: number;
  lastTime: number;
  isCustom?: boolean;
}

export interface VenueStorageSummary {
  venue: string;
  symbolCount: number;
  seriesCount: number;
  totalBars: number;
  firstTime?: number;
  lastTime?: number;
  diskBytesEstimate: number;
}

export interface StorageInventory {
  totalDiskBytes: number;
  partitionCount: number;
  totalBars: number;
  totalSeries: number;
  byVenue: VenueStorageSummary[];
  series: StoredSeriesSummary[];
  updatedAt: number;
}

export interface GapWindow {
  startSec: number;
  endSec: number;
  missingBars: number;
  kind: "interior" | "tail";
}

export interface SeriesGapReport {
  venue: string;
  symbol: string;
  interval: string;
  barCount: number;
  firstTime: number;
  lastTime: number;
  missingBars: number;
  gaps: GapWindow[];
}

export interface GapScanResult {
  scannedSeries: number;
  seriesWithGap: number;
  totalGaps: number;
  totalMissingBars: number;
  reports: SeriesGapReport[];
  scannedAt: number;
}

export interface GapRepairResult {
  scannedSeries: number;
  repairedSeries: number;
  gapsFound: number;
  gapsFilled: number;
  barsInserted: number;
  errors?: string[];
}

export interface MarketSyncStatus {
  running: boolean;
  queuedCount: number;
  activeVenue?: string;
  activeSymbol?: string;
  activeInterval?: string;
  completedJobs: number;
  barsSynced: number;
  gapsRepaired: number;
  lastSyncAt?: number;
  lastError?: string;
  include1m: boolean;
  recentCompleted?: string[];
}

export async function fetchStorageInventory(
  client: MarketRequestClient,
  venue?: string,
): Promise<StorageInventory> {
  if (client.mode !== "ready") {
    return {
      totalDiskBytes: 0,
      partitionCount: 0,
      totalBars: 0,
      totalSeries: 0,
      byVenue: [],
      series: [],
      updatedAt: 0,
    };
  }
  const q = venue?.trim() ? `?venue=${encodeURIComponent(venue.trim())}` : "";
  return client.request<StorageInventory>(
    `market/storage/inventory${q}`,
    "GET",
  );
}

export async function scanStorageGaps(
  client: MarketRequestClient,
  req: { venue?: string; symbol?: string; interval?: string } = {},
): Promise<GapScanResult> {
  return client.request<GapScanResult>("market/storage/scan-gaps", "POST", req);
}

export async function repairStorageGaps(
  client: MarketRequestClient,
  req: {
    venue?: string;
    symbol?: string;
    interval?: string;
    overwrite?: boolean;
  } = {},
): Promise<GapRepairResult> {
  return client.request<GapRepairResult>(
    "market/storage/repair-gaps",
    "POST",
    req,
  );
}

export async function deleteStoredSeries(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  interval: string,
): Promise<{ deleted: boolean; barsDeleted: number }> {
  const q = new URLSearchParams({ venue, symbol, interval });
  return client.request<{ deleted: boolean; barsDeleted: number }>(
    `market/storage/series?${q.toString()}`,
    "DELETE",
  );
}

export async function downloadStorageExport(
  client: MarketRequestClient,
  params: {
    venue: string;
    symbol?: string;
    interval?: string;
    format?: "csv" | "json" | "zip";
  },
): Promise<{ filename: string; bytes: number }> {
  const q = new URLSearchParams({ venue: params.venue });
  if (params.symbol) q.set("symbol", params.symbol);
  if (params.interval) q.set("interval", params.interval);
  if (params.format) q.set("format", params.format);
  const route = `market/storage/export?${q.toString()}`;
  const fetcher =
    client.rawFetch ??
    ((r: string, init?: RequestInit) => fetch(`/api/v1/${r}`, init));
  const resp = await fetcher(route, { method: "GET" });
  if (!resp.ok) {
    const txt = await resp.text().catch(() => "");
    throw new Error(txt || `Export failed (HTTP ${resp.status})`);
  }
  const blob = await resp.blob();
  const disp = resp.headers.get("Content-Disposition") ?? "";
  const match = disp.match(/filename="?([^";]+)"?/i);
  const ext = params.format ?? (params.symbol ? "csv" : "zip");
  const filename =
    match?.[1] ||
    `fased-${params.venue}${params.symbol ? `-${params.symbol}` : ""}${params.interval ? `-${params.interval}` : ""}.${ext}`;
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 1500);
  return { filename, bytes: blob.size };
}

export async function fetchMarketSyncStatus(
  client: MarketRequestClient,
): Promise<MarketSyncStatus> {
  if (client.mode !== "ready") {
    return {
      running: false,
      queuedCount: 0,
      completedJobs: 0,
      barsSynced: 0,
      gapsRepaired: 0,
      include1m: false,
    };
  }
  return client.request<MarketSyncStatus>("market/sync/status", "GET");
}

export async function triggerMarketSync(
  client: MarketRequestClient,
  req: {
    mode?: "watchlist" | "deep" | "repair";
    venue?: string;
    symbol?: string;
    intervals?: string[];
    deepDays?: number;
    include1m?: boolean;
  } = {},
): Promise<{ status: MarketSyncStatus; queued: number }> {
  return client.request<{ status: MarketSyncStatus; queued: number }>(
    "market/sync/trigger",
    "POST",
    req,
  );
}

export const ingestMarketCandles = ingestCustomCandles;

export async function backfillMarketCandles(
  client: MarketRequestClient,
  req: {
    targets: { venue: string; symbol: string }[];
    intervals?: string[];
    barsPerInterval?: number;
  },
): Promise<{ warmed: number; skipped: number; errors?: string[] }> {
  if (client.mode !== "ready" || req.targets.length === 0) {
    return { warmed: 0, skipped: 0 };
  }
  return client.request<{ warmed: number; skipped: number; errors?: string[] }>(
    "market/backfill",
    "POST",
    req,
  );
}

export async function fetchCohorts(
  client: MarketRequestClient,
  window = "week",
  signal?: AbortSignal,
): Promise<CohortSnapshot> {
  if (client.mode !== "ready") {
    return {
      venue: "hyperliquid",
      window,
      updatedAt: 0,
      source: "offline",
      entries: [],
    };
  }
  return client.request<CohortSnapshot>(
    `market/cohorts?window=${encodeURIComponent(window)}`,
    "GET",
    undefined,
    signal,
  );
}

export async function fetchMacroSeries(
  client: MarketRequestClient,
  seriesId = "CPIAUCSL",
  limit = 16,
  signal?: AbortSignal,
): Promise<MacroPoint[]> {
  if (client.mode !== "ready") return [];
  const res = await client.request<{ points: MacroPoint[] }>(
    `market/macro?seriesId=${encodeURIComponent(seriesId)}&limit=${limit}`,
    "GET",
    undefined,
    signal,
  );
  return res.points ?? [];
}

export async function fetchSECFilings(
  client: MarketRequestClient,
  cik = "0000320193",
  limit = 8,
  signal?: AbortSignal,
): Promise<SECFiling[]> {
  if (client.mode !== "ready") return [];
  const res = await client.request<{ filings: SECFiling[] }>(
    `market/sec?cik=${encodeURIComponent(cik)}&limit=${limit}`,
    "GET",
    undefined,
    signal,
  );
  return res.filings ?? [];
}

export type RecorderTarget = {
  venue: string;
  symbol: string;
  base?: string;
};

export type RecorderConfig = {
  enabled: boolean;
  symbols: RecorderTarget[];
  snapshotIntervalSec: number;
  retentionDays: number;
  maxDiskMb: number;
  recordTrades: boolean;
  recordOrderbook: boolean;
  recordDerivatives: boolean;
  recordLiquidations: boolean;
  updatedAt?: number;
};

export type RecorderStatus = {
  enabled: boolean;
  running: boolean;
  startedAt?: number;
  trackedSymbols: number;
  partitionsCount: number;
  diskUsageBytes: number;
  totalTrades: number;
  totalSnapshots: number;
  totalDerivatives: number;
  totalLiquidations: number;
  lastFlushAt?: number;
  lastPruneAt?: number;
  config: RecorderConfig;
};

export type VenueCompositeLeg = {
  venue: string;
  symbol: string;
  marketType?: "perp" | "spot" | string;
  status: "ok" | "geoblocked" | "unavailable" | string;
  markPrice: number;
  indexPrice?: number;
  basisBps?: number;
  fundingRate: number;
  openInterestUsd: number;
  volume24hUsd: number;
  buyUsd: number;
  sellUsd: number;
  cvdUsd: number;
  longLiqUsd: number;
  shortLiqUsd: number;
  updatedAt: number;
};

export type CompositePoint = {
  time: number;
  cvdUsd: number;
  spotCvdUsd?: number;
  perpCvdUsd?: number;
  spotPerpDivergenceUsd?: number;
  deltaUsd: number;
  openInterestUsd: number;
  oiDeltaUsd?: number;
  oiDeltaPct?: number;
  fundingRate: number;
  basisBps?: number;
  annualizedBasisPct?: number;
  longLiqUsd: number;
  shortLiqUsd: number;
};

export type CompositeSnapshot = {
  base: string;
  windowSec: number;
  updatedAt: number;
  venues: VenueCompositeLeg[];
  activeVenues: number;
  totalBuyUsd: number;
  totalSellUsd: number;
  compositeCvdUsd: number;
  spotCvdUsd: number;
  perpCvdUsd: number;
  spotPerpDivergenceUsd: number;
  fundingWeighted: number;
  spotReferencePrice?: number;
  perpReferencePrice?: number;
  basisBps?: number;
  annualizedBasisPct?: number;
  totalOiUsd: number;
  oiDeltaUsd?: number;
  oiDeltaPct?: number;
  longLiqUsd: number;
  shortLiqUsd: number;
  totalLiqUsd: number;
  history: CompositePoint[];
  source: string;
  fixture?: boolean;
};

export type HeatmapLevel = {
  price: number;
  bidUsd: number;
  askUsd: number;
  notionalUsd: number;
  side: "bid" | "ask" | string;
};

export type HeatmapSlice = {
  time: number;
  mid: number;
  levels: HeatmapLevel[];
};

export type OrderbookHeatmap = {
  venue: string;
  symbol: string;
  from: number;
  to: number;
  stepSize: number;
  maxNotionalUsd: number;
  slices: HeatmapSlice[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type TPOBracket = {
  price: number;
  letters: string;
  count: number;
  volume: number;
  inValueArea: boolean;
  isPoc: boolean;
  isSinglePrint: boolean;
  periods?: string[];
};

export type TPOSessionProfile = {
  venue: string;
  symbol: string;
  interval: string;
  startTime: number;
  endTime: number;
  stepSize: number;
  poc: number;
  vah: number;
  val: number;
  ibh: number;
  ibl: number;
  totalTpos: number;
  singlePrints: number[];
  rows: TPOBracket[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export type LiquidationEvent = {
  id: string;
  venue: string;
  symbol: string;
  base: string;
  time: number;
  side: "long" | "short" | string;
  price: number;
  size: number;
  notionalUsd: number;
};

export type MarketPoint = {
  time: number;
  dataset: string;
  venue: string;
  symbol: string;
  price?: number;
  value?: number;
  secondary?: number;
  side?: string;
  meta?: Record<string, unknown>;
};

export type MarketPointsResponse = {
  dataset: string;
  venue?: string;
  symbol?: string;
  base?: string;
  interval?: string;
  count: number;
  points: MarketPoint[];
  source: string;
  fixture?: boolean;
  updatedAt: number;
};

export function baseAssetFromSymbol(raw: string): string {
  let s = raw.trim().toUpperCase();
  if (!s) return "BTC";
  for (const sep of ["-", "/", "_"]) {
    const idx = s.indexOf(sep);
    if (idx > 0) {
      s = s.slice(0, idx);
      break;
    }
  }
  for (const suf of ["USDT", "USDC", "USD", "PERP"]) {
    if (s.length > suf.length && s.endsWith(suf)) {
      s = s.slice(0, -suf.length);
      break;
    }
  }
  if (s === "XBT") return "BTC";
  return s.slice(0, 12);
}

const HL_SCALE_ALIAS: Record<string, string> = {
  "1000PEPE": "KPEPE",
  "1000BONK": "KBONK",
  "1000SHIB": "KSHIB",
  "1000FLOKI": "KFLOKI",
  "1000LUNC": "KLUNC",
};

export function normalizeCrossVenueBase(raw: string): string {
  const clean = baseAssetFromSymbol(raw).toUpperCase();
  if (HL_SCALE_ALIAS[clean]) return HL_SCALE_ALIAS[clean];
  return clean;
}

/**
 * Matches a reference-only CEX/external chart symbol against a tradeable Hyperliquid instrument.
 * Non-crypto macro feeds (e.g. FRED DGS10) return null so execution remains fail-closed paper-only.
 */
export function matchCrossVenueHyperliquidInstrument(
  venue: string,
  symbol: string,
  hlInstruments: Instrument[],
): Instrument | null {
  if (!isReferenceOnlyVenue(venue)) return null;
  const vNorm = venue.trim().toLowerCase();
  if (vNorm === "fred" || vNorm === "sec") return null;
  const targetBase = normalizeCrossVenueBase(symbol);
  if (!targetBase) return null;
  const matches = hlInstruments.filter((it) => {
    const itBase = normalizeCrossVenueBase(it.base || it.symbol);
    return itBase === targetBase;
  });
  if (matches.length === 0) return null;
  return matches.find((it) => !it.isSpot) ?? matches[0];
}

export async function fetchCrossExchangeComposite(
  client: MarketRequestClient,
  base = "BTC",
  windowSec = 3600,
  signal?: AbortSignal,
): Promise<CompositeSnapshot> {
  const cleanBase = baseAssetFromSymbol(base);
  if (client.mode !== "ready") {
    return {
      base: cleanBase,
      windowSec,
      updatedAt: 0,
      activeVenues: 0,
      totalBuyUsd: 0,
      totalSellUsd: 0,
      compositeCvdUsd: 0,
      spotCvdUsd: 0,
      perpCvdUsd: 0,
      spotPerpDivergenceUsd: 0,
      fundingWeighted: 0,
      totalOiUsd: 0,
      longLiqUsd: 0,
      shortLiqUsd: 0,
      totalLiqUsd: 0,
      source: "offline",
      venues: [],
      history: [],
    };
  }
  const route = `market/composite?base=${encodeURIComponent(cleanBase)}&windowSec=${windowSec}`;
  return cachedShortTTL(
    route,
    10_000,
    () => client.request<CompositeSnapshot>(route, "GET"),
    signal,
  );
}

export async function fetchOrderbookHeatmap(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  limit = 48,
  signal?: AbortSignal,
  opts?: { network?: "mainnet" | "testnet"; force?: boolean },
): Promise<OrderbookHeatmap> {
  if (client.mode !== "ready") {
    return {
      venue,
      symbol,
      from: 0,
      to: 0,
      stepSize: 0,
      maxNotionalUsd: 0,
      slices: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  const q = new URLSearchParams({ venue, symbol, limit: String(limit) });
  if (opts?.network === "testnet") q.set("network", "testnet");
  const route = `market/heatmap?${q.toString()}`;
  return cachedShortTTL(
    route,
    6000,
    () => client.request<OrderbookHeatmap>(route, "GET"),
    signal,
    opts?.force,
  );
}

export async function fetchTPOProfile(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  interval = "30m",
  limit = 48,
  signal?: AbortSignal,
  opts?: { network?: "mainnet" | "testnet"; force?: boolean },
): Promise<TPOSessionProfile> {
  if (client.mode !== "ready") {
    return {
      venue,
      symbol,
      interval,
      startTime: 0,
      endTime: 0,
      stepSize: 0,
      poc: 0,
      vah: 0,
      val: 0,
      ibh: 0,
      ibl: 0,
      totalTpos: 0,
      singlePrints: [],
      rows: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  const q = new URLSearchParams({
    venue,
    symbol,
    interval,
    limit: String(limit),
  });
  if (opts?.network === "testnet") q.set("network", "testnet");
  const route = `market/tpo?${q.toString()}`;
  return cachedShortTTL(
    route,
    20_000,
    () => client.request<TPOSessionProfile>(route, "GET"),
    signal,
    opts?.force,
  );
}

export async function fetchLiquidations(
  client: MarketRequestClient,
  base = "BTC",
  venue = "",
  limit = 80,
  signal?: AbortSignal,
): Promise<LiquidationEvent[]> {
  if (client.mode !== "ready") return [];
  const cleanBase = baseAssetFromSymbol(base);
  const qs = new URLSearchParams({ base: cleanBase, limit: String(limit) });
  if (venue) qs.set("venue", venue);
  const route = `market/liquidations?${qs.toString()}`;
  return cachedShortTTL(
    route,
    10_000,
    async () => {
      const res = await client.request<{ liquidations?: LiquidationEvent[] }>(
        route,
        "GET",
      );
      return res.liquidations ?? [];
    },
    signal,
  );
}

export async function fetchOptionsGEX(
  client: MarketRequestClient,
  base = "BTC",
  expiry = "all",
  signal?: AbortSignal,
): Promise<OptionsGEXSnapshot> {
  const cleanBase = baseAssetFromSymbol(base);
  const cleanExp = expiry.trim() || "all";
  if (client.mode !== "ready") {
    return {
      base: cleanBase,
      venue: "deribit",
      supported: false,
      expiryFilter: cleanExp,
      spot: 0,
      callWall: 0,
      putWall: 0,
      gammaFlip: 0,
      maxPain: 0,
      totalNetGexUsd: 0,
      totalCallGexUsd: 0,
      totalPutGexUsd: 0,
      totalCallOi: 0,
      totalPutOi: 0,
      putCallRatio: 0,
      atmIv: 0,
      skew25d: 0,
      expectedMove1dPct: 0,
      expectedMove7dPct: 0,
      contractCount: 0,
      expiries: [],
      strikes: [],
      termStructure: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  const qs = new URLSearchParams({ base: cleanBase, expiry: cleanExp });
  const route = `market/options/gex?${qs.toString()}`;
  return cachedShortTTL(
    route,
    45_000,
    () => client.request<OptionsGEXSnapshot>(route, "GET"),
    signal,
  );
}

export async function fetchMarketPoints(
  client: MarketRequestClient,
  params: {
    dataset: string;
    venue?: string;
    symbol?: string;
    base?: string;
    interval?: string;
    limit?: number;
  },
  signal?: AbortSignal,
): Promise<MarketPointsResponse> {
  const qs = new URLSearchParams({ dataset: params.dataset });
  if (params.venue) qs.set("venue", params.venue);
  if (params.symbol) qs.set("symbol", params.symbol);
  if (params.base) qs.set("base", params.base);
  if (params.interval) qs.set("interval", params.interval);
  if (params.limit) qs.set("limit", String(params.limit));
  return client.request<MarketPointsResponse>(
    `market/points?${qs.toString()}`,
    "GET",
    undefined,
    signal,
  );
}

let recorderStatusCache: { value: RecorderStatus; expiresAt: number } | null =
  null;
let recorderStatusInflight: Promise<RecorderStatus> | null = null;
const RECORDER_STATUS_TTL_MS = 10_000;

export async function fetchRecorderStatus(
  client: MarketRequestClient,
  signal?: AbortSignal,
): Promise<RecorderStatus> {
  if (client.mode !== "ready") {
    return {
      enabled: false,
      running: false,
      trackedSymbols: 0,
      partitionsCount: 0,
      diskUsageBytes: 0,
      totalTrades: 0,
      totalSnapshots: 0,
      totalDerivatives: 0,
      totalLiquidations: 0,
      config: {
        enabled: false,
        symbols: [],
        snapshotIntervalSec: 5,
        retentionDays: 14,
        maxDiskMb: 512,
        recordTrades: true,
        recordOrderbook: true,
        recordDerivatives: true,
        recordLiquidations: true,
      },
    };
  }
  if (signal?.aborted) {
    throw new DOMException("Aborted", "AbortError");
  }
  const now = Date.now();
  if (recorderStatusCache && now < recorderStatusCache.expiresAt) {
    return recorderStatusCache.value;
  }
  if (!recorderStatusInflight) {
    recorderStatusInflight = client
      .request<RecorderStatus>("market/recorder/status", "GET")
      .then((res) => {
        recorderStatusCache = {
          value: res,
          expiresAt: Date.now() + RECORDER_STATUS_TTL_MS,
        };
        return res;
      })
      .finally(() => {
        recorderStatusInflight = null;
      });
  }
  return recorderStatusInflight;
}

export const RECORDER_STATUS_CHANGED_EVENT = "fased:recorder-status-changed";

export function notifyRecorderStatusChanged(status?: RecorderStatus): void {
  if (typeof window === "undefined") return;
  window.dispatchEvent(
    new CustomEvent<RecorderStatus | undefined>(RECORDER_STATUS_CHANGED_EVENT, {
      detail: status,
    }),
  );
}

export async function updateRecorderConfig(
  client: MarketRequestClient,
  cfg: RecorderConfig,
): Promise<RecorderStatus> {
  const res = await client.request<RecorderStatus>(
    "market/recorder/config",
    "PUT",
    cfg,
  );
  recorderStatusCache = {
    value: res,
    expiresAt: Date.now() + RECORDER_STATUS_TTL_MS,
  };
  notifyRecorderStatusChanged(res);
  return res;
}

export async function pruneRecorder(
  client: MarketRequestClient,
): Promise<{ removed: number; status: RecorderStatus }> {
  const res = await client.request<{ removed: number; status: RecorderStatus }>(
    "market/recorder/prune",
    "POST",
    {},
  );
  if (res.status) {
    recorderStatusCache = {
      value: res.status,
      expiresAt: Date.now() + RECORDER_STATUS_TTL_MS,
    };
    notifyRecorderStatusChanged(res.status);
  }
  return res;
}

export async function fetchHyperliquidIntel(
  client: MarketRequestClient,
  window: "day" | "week" | "month" | "allTime" = "week",
  signal?: AbortSignal,
): Promise<HyperliquidIntelSnapshot> {
  if (client.mode !== "ready") {
    return {
      window,
      cohorts: {
        venue: "hyperliquid",
        window,
        updatedAt: 0,
        entries: [],
        source: "offline",
      },
      vaults: [],
      totalTvlUsd: 0,
      source: "offline",
      updatedAt: 0,
    };
  }
  const qs = new URLSearchParams({ window });
  const route = `market/intel/hyperliquid?${qs.toString()}`;
  return cachedShortTTL(
    route,
    45_000,
    () => client.request<HyperliquidIntelSnapshot>(route, "GET"),
    signal,
  );
}

export async function fetchDeFiLlamaIntel(
  client: MarketRequestClient,
  signal?: AbortSignal,
): Promise<DeFiLlamaIntelSnapshot> {
  if (client.mode !== "ready") {
    return {
      totalTvlUsd: 0,
      totalStableUsd: 0,
      chains: [],
      protocols: [],
      stablecoins: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  return cachedShortTTL(
    "market/intel/defillama",
    60_000,
    () =>
      client.request<DeFiLlamaIntelSnapshot>("market/intel/defillama", "GET"),
    signal,
  );
}

export async function fetchEconomicCalendar(
  client: MarketRequestClient,
  days = 14,
  signal?: AbortSignal,
): Promise<EconomicCalendarSnapshot> {
  if (client.mode !== "ready") {
    return { events: [], days, source: "offline", updatedAt: 0 };
  }
  const qs = new URLSearchParams({ days: String(days) });
  const route = `market/intel/calendar?${qs.toString()}`;
  return cachedShortTTL(
    route,
    90_000,
    () => client.request<EconomicCalendarSnapshot>(route, "GET"),
    signal,
  );
}

export async function fetchPerpsMatrix(
  client: MarketRequestClient,
  limit = 25,
  signal?: AbortSignal,
): Promise<PerpsMatrixSnapshot> {
  if (client.mode !== "ready") {
    return {
      rows: [],
      totalOiUsd: 0,
      totalVolumeUsd: 0,
      avgFundingApr: 0,
      source: "offline",
      updatedAt: 0,
    };
  }
  const qs = new URLSearchParams({ limit: String(limit) });
  const route = `market/intel/perps-matrix?${qs.toString()}`;
  return cachedShortTTL(
    route,
    20_000,
    () => client.request<PerpsMatrixSnapshot>(route, "GET"),
    signal,
  );
}

export async function fetchScreenerHeatmap(
  client: MarketRequestClient,
  signal?: AbortSignal,
): Promise<ScreenerHeatmapSnapshot> {
  if (client.mode !== "ready") {
    return {
      sectors: [],
      assets: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  return cachedShortTTL(
    "market/intel/screener",
    20_000,
    () =>
      client.request<ScreenerHeatmapSnapshot>("market/intel/screener", "GET"),
    signal,
  );
}

export async function fetchEstimatedLiqMap(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  signal?: AbortSignal,
): Promise<EstimatedLiqMapSnapshot> {
  if (client.mode !== "ready") {
    return {
      venue,
      symbol,
      markPrice: 0,
      openInterestUsd: 0,
      totalLongLiqUsd: 0,
      totalShortLiqUsd: 0,
      maxBucketUsd: 0,
      buckets: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  const qs = new URLSearchParams({ venue, symbol });
  const route = `market/intel/liqmap?${qs.toString()}`;
  return cachedShortTTL(
    route,
    20_000,
    () => client.request<EstimatedLiqMapSnapshot>(route, "GET"),
    signal,
  );
}

export async function fetchSeasonality(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  signal?: AbortSignal,
): Promise<SeasonalitySnapshot> {
  if (client.mode !== "ready") {
    return {
      venue,
      symbol,
      hourly: [],
      monthly: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  const qs = new URLSearchParams({ venue, symbol });
  const route = `market/intel/seasonality?${qs.toString()}`;
  return cachedShortTTL(
    route,
    120_000,
    () => client.request<SeasonalitySnapshot>(route, "GET"),
    signal,
  );
}

export async function deleteCustomMarketFeed(
  client: MarketRequestClient,
  venue: string,
  symbol: string,
  interval: string,
): Promise<{ deleted: boolean }> {
  const qs = new URLSearchParams({
    venue: venue.trim() || "custom",
    symbol: symbol.trim(),
    interval: interval.trim(),
  });
  return client.request<{ deleted: boolean }>(
    `market/custom-feeds?${qs.toString()}`,
    "DELETE",
  );
}

export async function fetchMultiChainDEXPools(
  client: MarketRequestClient,
  chain = "base",
  q = "",
  signal?: AbortSignal,
): Promise<MultiChainDEXPool[]> {
  if (client.mode !== "ready") return [];
  const qs = new URLSearchParams({ chain: chain.trim() || "base" });
  if (q.trim()) qs.set("q", q.trim());
  const route = `market/dex/pools?${qs.toString()}`;
  return cachedShortTTL(
    route,
    60_000,
    async () => {
      const res = await client.request<{ pools?: MultiChainDEXPool[] }>(
        route,
        "GET",
      );
      return res?.pools ?? [];
    },
    signal,
  );
}

export async function fetchCFTCCOT(
  client: MarketRequestClient,
  signal?: AbortSignal,
): Promise<CFTCCOTSnapshot> {
  if (client.mode !== "ready") {
    return { contracts: [], source: "offline", updatedAt: 0 };
  }
  return cachedShortTTL(
    "market/intel/cot",
    180_000,
    () => client.request<CFTCCOTSnapshot>("market/intel/cot", "GET"),
    signal,
  );
}

export async function fetchTreasuryYieldCurve(
  client: MarketRequestClient,
  days = 30,
  signal?: AbortSignal,
): Promise<TreasuryYieldCurveSnapshot> {
  if (client.mode !== "ready") {
    return {
      latest: { date: "" },
      history: [],
      source: "offline",
      updatedAt: 0,
    };
  }
  const route = `market/intel/treasury-yields?days=${encodeURIComponent(String(days))}`;
  return cachedShortTTL(
    route,
    180_000,
    () => client.request<TreasuryYieldCurveSnapshot>(route, "GET"),
    signal,
  );
}

export async function fetchSpotETFFlows(
  client: MarketRequestClient,
  signal?: AbortSignal,
): Promise<SpotETFFlowsSnapshot> {
  if (client.mode !== "ready") {
    return { source: "offline", updatedAt: 0 };
  }
  return cachedShortTTL(
    "market/intel/etf-flows",
    120_000,
    () => client.request<SpotETFFlowsSnapshot>("market/intel/etf-flows", "GET"),
    signal,
  );
}

export async function fetchBTCOnchainStats(
  client: MarketRequestClient,
  signal?: AbortSignal,
): Promise<BTCOnchainStatsSnapshot> {
  if (client.mode !== "ready") {
    return {
      fastestFeeSatVb: 0,
      halfHourFeeSatVb: 0,
      hourFeeSatVb: 0,
      economyFeeSatVb: 0,
      mempoolTxCount: 0,
      mempoolVsizeMb: 0,
      hashrateEh: 0,
      difficultyProgressPct: 0,
      difficultyChangePct: 0,
      remainingBlocks: 0,
      source: "offline",
      updatedAt: 0,
    };
  }
  return cachedShortTTL(
    "market/intel/btc-onchain",
    60_000,
    () =>
      client.request<BTCOnchainStatsSnapshot>(
        "market/intel/btc-onchain",
        "GET",
      ),
    signal,
  );
}
