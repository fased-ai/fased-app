export interface ApiProviderGuide {
  id: string;
  label: string;
  docsUrl: string;
  help: string;
  tier: "Free tier" | "Free" | "Paid";
}

export const API_PROVIDER_GUIDES: Record<string, ApiProviderGuide> = {
  x_list: {
    id: "x_list",
    label: "X (Twitter) List",
    docsUrl: "https://developer.x.com/en/portal/dashboard",
    help: "Polls one curated X List via X API v2 with strict daily/monthly spend caps and free $0 membership audits.",
    tier: "Paid",
  },
  finnhub: {
    id: "finnhub",
    label: "Finnhub Macro & News",
    docsUrl: "https://finnhub.io/register",
    help: "Real-time market headlines, company news, and earnings catalysts. Free tier includes 60 req/min.",
    tier: "Free tier",
  },
  cryptopanic: {
    id: "cryptopanic",
    label: "CryptoPanic Feed",
    docsUrl: "https://cryptopanic.com/developers/api/",
    help: "Aggregated crypto news wire with community bullish/bearish votes and token tags.",
    tier: "Free tier",
  },
  tradingeconomics: {
    id: "tradingeconomics",
    label: "TradingEconomics Calendar",
    docsUrl: "https://developer.tradingeconomics.com/",
    help: "Optional paid economic calendar feed supplementing the free built-in ForexFactory macro calendar.",
    tier: "Paid",
  },
  alpaca: {
    id: "alpaca",
    label: "Alpaca Markets News",
    docsUrl: "https://app.alpaca.markets/signup",
    help: "Real-time equities & crypto Benzinga news WebSocket and US stock market data. Free paper keys supported.",
    tier: "Free tier",
  },
  birdeye: {
    id: "birdeye",
    label: "Birdeye Solana OHLCV",
    docsUrl: "https://bds.birdeye.so/",
    help: "High-coverage Solana DEX candles and token analytics (billed in Compute Units). Optional upgrade over free GeckoTerminal.",
    tier: "Free tier",
  },
  coingecko_pro: {
    id: "coingecko_pro",
    label: "CoinGecko Pro On-Chain",
    docsUrl: "https://www.coingecko.com/en/api/pricing",
    help: "Higher-rate Solana on-chain OHLCV & pool metadata via CoinGecko Pro.",
    tier: "Paid",
  },
  mobula: {
    id: "mobula",
    label: "Mobula Solana Data",
    docsUrl: "https://admin.mobula.fi/",
    help: "Alternative Solana token candles and liquidity data provider.",
    tier: "Free tier",
  },
  goplus: {
    id: "goplus",
    label: "GoPlus Token Security",
    docsUrl: "https://gopluslabs.io/",
    help: "Additional token contract & honeypot risk checks supplementing built-in on-chain SPL/Token-2022 and RugCheck audits.",
    tier: "Free tier",
  },
  rugcheck: {
    id: "rugcheck",
    label: "RugCheck Solana Audit",
    docsUrl: "https://rugcheck.xyz/",
    help: "Free Solana token risk scoring and liquidity lock verification.",
    tier: "Free",
  },
};

export function getApiProviderGuide(id: string): ApiProviderGuide | undefined {
  const key = id.trim().toLowerCase();
  if (API_PROVIDER_GUIDES[key]) return API_PROVIDER_GUIDES[key];
  if (key === "finnhub-news") return API_PROVIDER_GUIDES.finnhub;
  if (key === "alpaca-news-ws") return API_PROVIDER_GUIDES.alpaca;
  return undefined;
}
