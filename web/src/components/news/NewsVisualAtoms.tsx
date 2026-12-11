import {
  Activity,
  ArrowLeftRight,
  BarChart3,
  BookOpen,
  Calendar,
  Coins,
  Droplets,
  Flame,
  Globe2,
  Grid2x2,
  History,
  Landmark,
  LayoutGrid,
  Monitor,
  Newspaper,
  Radio,
  ShieldAlert,
  SlidersHorizontal,
  Star,
  TrendingUp,
  Zap,
} from "../../icons";
import { baseTickerFromSymbol } from "../../news";
import type { NewsPaneKind } from "./news-desk-templates";

const KNOWN_SOURCE_ABBREVS: ReadonlyArray<readonly [RegExp, string]> = [
  [/tree of alpha|news_of_alpha/i, "ToA"],
  [/decrypt/i, "DC"],
  [/coindesk/i, "CD"],
  [/cointelegraph/i, "CT"],
  [/the block/i, "TB"],
  [/blockworks/i, "BW"],
  [/dl\s*news/i, "DLN"],
  [/defi\s*llama/i, "DL"],
  [/wu\s*blockchain/i, "WU"],
  [/lookonchain/i, "LOC"],
  [/whale\s*alert/i, "WA"],
  [/rekt/i, "RK"],
  [/reuters/i, "RT"],
  [/bloomberg/i, "BBG"],
  [/financial\s*times/i, "FT"],
  [/wall\s*street\s*journal|\bwsj\b/i, "WSJ"],
  [/\bcnbc\b/i, "CNB"],
  [/marketwatch/i, "MW"],
  [/yahoo\s*finance/i, "YF"],
  [/barron/i, "BRN"],
  [/sec\s*edgar|\bsec\b/i, "SEC"],
  [/federal\s*reserve|\bfed\b/i, "FED"],
  [/\becb\b|european\s*central/i, "ECB"],
  [/bank\s*of\s*japan|\bboj\b/i, "BOJ"],
  [/telegram|t\.me/i, "TG"],
  [/polymarket/i, "PM"],
  [/kalshi/i, "KL"],
  [/al\s*jazeera/i, "AJ"],
  [/\bbbc\b/i, "BBC"],
  [/associated\s*press|\bap\s+news\b/i, "AP"],
  [/guardian/i, "GDN"],
  [/\bgdelt\b/i, "GD"],
  [/\busgs\b/i, "EQ"],
  [/binance/i, "BNB"],
  [/coinbase/i, "CB"],
  [/hyperliquid/i, "HL"],
  [/solana/i, "SOL"],
  [/bluesky|jetstream/i, "BSK"],
  [/alpaca/i, "ALP"],
  [/finnhub/i, "FH"],
  [/cryptopanic/i, "CP"],
  [/benzinga/i, "BZ"],
  [/forex\s*factory/i, "FF"],
  [/\beia\b/i, "EIA"],
  [/\bfred\b/i, "FRD"],
  [/x\s*list|twitter/i, "X"],
  [/fased/i, "FSD"],
];

const SOURCE_STOP_WORDS = new Set([
  "the",
  "of",
  "and",
  "for",
  "news",
  "wire",
  "breaking",
  "official",
  "feed",
  "rss",
  "ws",
  "live",
  "global",
  "press",
]);

export function abbreviateSourceName(rawName: string): string {
  const cleaned = (rawName || "").trim();
  if (!cleaned) return "NW";
  for (const [pattern, code] of KNOWN_SOURCE_ABBREVS) {
    if (pattern.test(cleaned)) return code;
  }
  const stripped = cleaned.replace(/\([^)]*\)/g, " ").trim();
  const words = stripped
    .split(/[\s/_-]+/)
    .map((w) => w.replace(/[^a-zA-Z0-9]/g, ""))
    .filter(Boolean);
  const meaningful = words.filter(
    (w) => !SOURCE_STOP_WORDS.has(w.toLowerCase()),
  );
  const pool = meaningful.length > 0 ? meaningful : words;
  if (pool.length === 0) return "NW";
  if (pool.length === 1) {
    return pool[0].slice(0, 3).toUpperCase();
  }
  return pool
    .slice(0, 3)
    .map((w) => w[0]?.toUpperCase() || "")
    .join("");
}

export function SourceMonogramBadge({
  sourceName,
  verified,
  className = "",
}: {
  sourceName: string;
  verified?: boolean;
  className?: string;
}) {
  const code = abbreviateSourceName(sourceName);
  return (
    <span
      className={`nws-src-mono f-mono ${verified ? "is-verified" : ""} ${className}`.trim()}
      title={sourceName}
      aria-label={sourceName}
    >
      {code}
    </span>
  );
}

const CATEGORY_LABELS: Record<string, string> = {
  crypto: "Crypto",
  macro: "Macro",
  policy: "Policy",
  equities: "Equities",
  earnings: "Earnings",
  energy: "Energy",
  commodities: "Commodities",
  geopolitics: "Geopolitics",
  conflict: "Conflict",
  seismic: "Seismic",
  exploit: "Exploit",
  defi: "DeFi",
  markets: "Markets",
};

export function NewsCategoryIcon({
  category,
  size = 11,
  t,
}: {
  category?: string;
  size?: number;
  t?: (k: string) => string;
}) {
  const c = (category || "markets").toLowerCase();
  const rawLabel = CATEGORY_LABELS[c] || "News";
  const label = t ? t(rawLabel) : rawLabel;

  let tone = "is-cat-default";
  let icon = <Newspaper size={size} aria-hidden="true" />;

  if (c === "crypto") {
    tone = "is-cat-crypto";
    icon = <Coins size={size} aria-hidden="true" />;
  } else if (c === "defi") {
    tone = "is-cat-crypto";
    icon = <Droplets size={size} aria-hidden="true" />;
  } else if (c === "macro" || c === "policy" || c === "rates") {
    tone = "is-cat-macro";
    icon = <Landmark size={size} aria-hidden="true" />;
  } else if (c === "equities" || c === "earnings" || c === "stocks") {
    tone = "is-cat-equities";
    icon = <TrendingUp size={size} aria-hidden="true" />;
  } else if (c === "energy" || c === "commodities") {
    tone = "is-cat-energy";
    icon = <Flame size={size} aria-hidden="true" />;
  } else if (c === "geopolitics" || c === "conflict" || c === "seismic") {
    tone = "is-cat-geo";
    icon = <Globe2 size={size} aria-hidden="true" />;
  } else if (c === "exploit" || c === "security" || c === "hack") {
    tone = "is-cat-exploit";
    icon = <ShieldAlert size={size} aria-hidden="true" />;
  }

  return (
    <span className={`nws-cat-ico ${tone}`} title={label} aria-hidden="true">
      {icon}
    </span>
  );
}

interface AssetMeta {
  glyph: string;
  tone: string;
}

const KNOWN_ASSETS: Record<string, AssetMeta> = {
  BTC: { glyph: "₿", tone: "is-btc" },
  WBTC: { glyph: "₿", tone: "is-btc" },
  ETH: { glyph: "Ξ", tone: "is-eth" },
  WETH: { glyph: "Ξ", tone: "is-eth" },
  SOL: { glyph: "◎", tone: "is-sol" },
  WSOL: { glyph: "◎", tone: "is-sol" },
  HYPE: { glyph: "H", tone: "is-hype" },
  WEN: { glyph: "W", tone: "is-hype" },
  SAT: { glyph: "S", tone: "is-btc" },
  XRP: { glyph: "X", tone: "is-crypto" },
  DOGE: { glyph: "Ð", tone: "is-btc" },
  LINK: { glyph: "⬡", tone: "is-eth" },
  AAVE: { glyph: "A", tone: "is-sol" },
  AVAX: { glyph: "A", tone: "is-bear" },
  SUI: { glyph: "S", tone: "is-eth" },
  ARB: { glyph: "A", tone: "is-eth" },
  OP: { glyph: "O", tone: "is-bear" },
  BNB: { glyph: "B", tone: "is-btc" },
  TRX: { glyph: "T", tone: "is-bear" },
  USDC: { glyph: "$", tone: "is-stable" },
  USDT: { glyph: "$", tone: "is-stable" },
  USD: { glyph: "$", tone: "is-macro" },
  DXY: { glyph: "$", tone: "is-macro" },
  EURUSD: { glyph: "€", tone: "is-macro" },
  EUR: { glyph: "€", tone: "is-macro" },
  JPY: { glyph: "¥", tone: "is-macro" },
  GBP: { glyph: "£", tone: "is-macro" },
  TLT: { glyph: "T", tone: "is-macro" },
  GOLD: { glyph: "Au", tone: "is-commodity" },
  XAU: { glyph: "Au", tone: "is-commodity" },
  SILVER: { glyph: "Ag", tone: "is-commodity" },
  XAG: { glyph: "Ag", tone: "is-commodity" },
  OIL: { glyph: "CL", tone: "is-commodity" },
  USOIL: { glyph: "CL", tone: "is-commodity" },
  WTI: { glyph: "CL", tone: "is-commodity" },
  BRENT: { glyph: "BR", tone: "is-commodity" },
  NG: { glyph: "NG", tone: "is-commodity" },
  NVDA: { glyph: "NV", tone: "is-equity" },
  AAPL: { glyph: "AA", tone: "is-equity" },
  MSFT: { glyph: "MS", tone: "is-equity" },
  GOOGL: { glyph: "GO", tone: "is-equity" },
  AMZN: { glyph: "AM", tone: "is-equity" },
  META: { glyph: "ME", tone: "is-equity" },
  TSLA: { glyph: "TS", tone: "is-equity" },
  COIN: { glyph: "CB", tone: "is-equity" },
  MSTR: { glyph: "MS", tone: "is-equity" },
  SPY: { glyph: "SP", tone: "is-equity" },
  QQQ: { glyph: "QQ", tone: "is-equity" },
};

export function resolveAssetBadgeMeta(symbol: string): AssetMeta {
  const base = baseTickerFromSymbol(symbol) || (symbol || "").toUpperCase();
  const known = KNOWN_ASSETS[base];
  if (known) return known;
  const clean = base.replace(/[^A-Z0-9]/g, "");
  return {
    glyph: (clean.slice(0, 2) || "?").toUpperCase(),
    tone: "is-crypto",
  };
}

export function AssetBadge({
  symbol,
  size = "sm",
}: {
  symbol: string;
  size?: "xs" | "sm" | "md";
}) {
  const meta = resolveAssetBadgeMeta(symbol);
  return (
    <span
      className={`nws-asset-badge f-mono ${meta.tone} is-sz-${size}`}
      aria-hidden="true"
    >
      {meta.glyph}
    </span>
  );
}

export function PaneKindIcon({
  kind,
  size = 12,
}: {
  kind: NewsPaneKind;
  size?: number;
}) {
  switch (kind) {
    case "heatmap":
      return <LayoutGrid size={size} aria-hidden="true" />;
    case "matrix":
      return <Grid2x2 size={size} aria-hidden="true" />;
    case "scatter":
      return <Activity size={size} aria-hidden="true" />;
    case "map":
      return <Globe2 size={size} aria-hidden="true" />;
    case "pulse":
      return <Radio size={size} aria-hidden="true" />;
    case "breadth":
      return <BarChart3 size={size} aria-hidden="true" />;
    case "wire":
      return <Newspaper size={size} aria-hidden="true" />;
    case "story":
      return <BookOpen size={size} aria-hidden="true" />;
    case "livetv":
      return <Monitor size={size} aria-hidden="true" />;
    case "study":
      return <History size={size} aria-hidden="true" />;
    case "watchlist":
      return <Star size={size} aria-hidden="true" />;
    case "predictions":
      return <TrendingUp size={size} aria-hidden="true" />;
    case "arbitrage":
      return <ArrowLeftRight size={size} aria-hidden="true" />;
    case "calendar":
    case "seasonality":
      return <Calendar size={size} aria-hidden="true" />;
    case "screener":
      return <SlidersHorizontal size={size} aria-hidden="true" />;
    case "defi":
      return <Droplets size={size} aria-hidden="true" />;
    case "workflows":
      return <Zap size={size} aria-hidden="true" />;
    default:
      return <LayoutGrid size={size} aria-hidden="true" />;
  }
}
