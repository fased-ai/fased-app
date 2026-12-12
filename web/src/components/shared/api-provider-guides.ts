export interface ApiProviderGuide {
  id: string;
  label: string;
  docsUrl: string;
  help: string;
  tier: "Free tier" | "Free" | "Paid";
  capabilities?: string[];
}

export const API_PROVIDER_GUIDES: Record<string, ApiProviderGuide> = {
  x_list: {
    id: "x_list",
    label: "X (Twitter) List",
    docsUrl: "https://developer.x.com/en/portal/dashboard",
    help: "Polls one curated X List via X API v2 with strict daily/monthly spend caps and free $0 membership audits.",
    tier: "Paid",
    capabilities: ["News", "Social"],
  },
  finnhub: {
    id: "finnhub",
    label: "Finnhub Macro & News",
    docsUrl: "https://finnhub.io/register",
    help: "Real-time market headlines, US stock & company news, earnings catalysts, and macro events. Free tier includes 60 req/min.",
    tier: "Free tier",
    capabilities: ["News", "Stocks", "Earnings"],
  },
  marketaux: {
    id: "marketaux",
    label: "Marketaux Global News",
    docsUrl: "https://www.marketaux.com/register",
    help: "Global multi-language financial news API with pre-tagged stock, ETF, forex, and crypto entities plus built-in sentiment.",
    tier: "Free tier",
    capabilities: ["News", "Stocks", "Crypto"],
  },
  fmp: {
    id: "fmp",
    label: "Financial Modeling Prep",
    docsUrl: "https://site.financialmodelingprep.com/register",
    help: "Global equities news, earnings calendar, analyst upgrades/downgrades, and stock fundamentals across US & international markets.",
    tier: "Free tier",
    capabilities: ["News", "Stocks", "Earnings"],
  },
  twelvedata: {
    id: "twelvedata",
    label: "Twelve Data Markets",
    docsUrl: "https://twelvedata.com/register",
    help: "Global stock, ETF, FX, and commodities quotes and candles covering international exchanges alongside US tickers.",
    tier: "Free tier",
    capabilities: ["Stocks", "FX & Metals"],
  },
  massive: {
    id: "massive",
    label: "Massive (Polygon.io)",
    docsUrl: "https://massive.com/dashboard/signup",
    help: "Institutional US stocks, options, indices, and Benzinga/publisher reference news API (formerly Polygon.io).",
    tier: "Free tier",
    capabilities: ["News", "Stocks", "Options"],
  },
  cryptopanic: {
    id: "cryptopanic",
    label: "CryptoPanic Feed",
    docsUrl: "https://cryptopanic.com/developers/api/",
    help: "Aggregated crypto news wire with community bullish/bearish votes and token tags.",
    tier: "Free tier",
    capabilities: ["News", "Crypto"],
  },
  tradingeconomics: {
    id: "tradingeconomics",
    label: "TradingEconomics Calendar",
    docsUrl: "https://developer.tradingeconomics.com/",
    help: "Optional paid economic calendar feed supplementing the free built-in ForexFactory macro calendar.",
    tier: "Paid",
    capabilities: ["Calendar", "Macro"],
  },
  alpaca: {
    id: "alpaca",
    label: "Alpaca Markets News",
    docsUrl: "https://app.alpaca.markets/signup",
    help: "Real-time Benzinga breaking news WebSocket and US stock market data. Free paper API keys supported.",
    tier: "Free tier",
    capabilities: ["News", "Stocks"],
  },
  birdeye: {
    id: "birdeye",
    label: "Birdeye Solana OHLCV",
    docsUrl: "https://bds.birdeye.so/",
    help: "High-coverage Solana DEX candles and token analytics (billed in Compute Units). Optional upgrade over free GeckoTerminal.",
    tier: "Free tier",
    capabilities: ["Solana OHLCV"],
  },
  coingecko_pro: {
    id: "coingecko_pro",
    label: "CoinGecko Pro On-Chain",
    docsUrl: "https://www.coingecko.com/en/api/pricing",
    help: "Higher-rate Solana on-chain OHLCV & pool metadata via CoinGecko Pro.",
    tier: "Paid",
    capabilities: ["Solana OHLCV"],
  },
  mobula: {
    id: "mobula",
    label: "Mobula Solana Data",
    docsUrl: "https://admin.mobula.fi/",
    help: "Alternative Solana token candles and liquidity data provider.",
    tier: "Free tier",
    capabilities: ["Solana OHLCV"],
  },
  goplus: {
    id: "goplus",
    label: "GoPlus Token Security",
    docsUrl: "https://gopluslabs.io/",
    help: "Additional token contract & honeypot risk checks supplementing built-in on-chain SPL/Token-2022 and RugCheck audits.",
    tier: "Free tier",
    capabilities: ["Security"],
  },
  rugcheck: {
    id: "rugcheck",
    label: "RugCheck Solana Audit",
    docsUrl: "https://rugcheck.xyz/",
    help: "Free Solana token risk scoring and liquidity lock verification.",
    tier: "Free",
    capabilities: ["Security"],
  },
};

export function getApiProviderGuide(id: string): ApiProviderGuide | undefined {
  const key = id.trim().toLowerCase();
  if (API_PROVIDER_GUIDES[key]) return API_PROVIDER_GUIDES[key];
  if (key === "finnhub-news") return API_PROVIDER_GUIDES.finnhub;
  if (key === "alpaca-news-ws") return API_PROVIDER_GUIDES.alpaca;
  if (key === "marketaux-news") return API_PROVIDER_GUIDES.marketaux;
  return undefined;
}
