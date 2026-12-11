import { baseTickerFromSymbol } from "../../news";

export interface AssetBadgeMeta {
  glyph: string;
  tone: string;
}

const KNOWN_ASSETS: Record<string, AssetBadgeMeta> = {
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
  SP500: { glyph: "SP", tone: "is-equity" },
  QQQ: { glyph: "QQ", tone: "is-equity" },
  NDQ100: { glyph: "NQ", tone: "is-equity" },
};

export function resolveAssetBadgeMeta(symbol: string): AssetBadgeMeta {
  const base = baseTickerFromSymbol(symbol) || (symbol || "").toUpperCase();
  const known = KNOWN_ASSETS[base];
  if (known) return known;
  const clean = base.replace(/[^A-Z0-9]/g, "");
  return {
    glyph: (clean.slice(0, 2) || "?").toUpperCase(),
    tone: "is-crypto",
  };
}
