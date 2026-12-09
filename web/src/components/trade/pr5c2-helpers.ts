export type RightDockTab =
  | "trade"
  | "watchlist"
  | "orderflow"
  | "alerts"
  | "copilot"
  | "objects"
  | "intel"
  | "studio"
  | "settings";

export interface RightDockState {
  tab: RightDockTab;
  open: boolean;
}

export const RIGHT_DOCK_STORAGE_KEY = "fased.trade.rightDock.v1";

export const DEFAULT_RIGHT_DOCK_STATE: RightDockState = {
  tab: "trade",
  open: true,
};

const VALID_RIGHT_DOCK_TABS = new Set<RightDockTab>([
  "trade",
  "watchlist",
  "orderflow",
  "alerts",
  "copilot",
  "objects",
  "intel",
  "studio",
  "settings",
]);

export function isValidRightDockTab(raw: string): raw is RightDockTab {
  return VALID_RIGHT_DOCK_TABS.has(raw as RightDockTab);
}

export function loadRightDockState(
  storage: Storage | null | undefined = typeof window !== "undefined"
    ? window.localStorage
    : null,
): RightDockState {
  if (!storage) return { ...DEFAULT_RIGHT_DOCK_STATE };
  try {
    const raw = storage.getItem(RIGHT_DOCK_STORAGE_KEY);
    if (!raw) return { ...DEFAULT_RIGHT_DOCK_STATE };
    const parsed = JSON.parse(raw) as Partial<RightDockState> | null;
    if (!parsed || typeof parsed !== "object") {
      return { ...DEFAULT_RIGHT_DOCK_STATE };
    }
    const tab =
      typeof parsed.tab === "string" && isValidRightDockTab(parsed.tab)
        ? parsed.tab
        : DEFAULT_RIGHT_DOCK_STATE.tab;
    const open =
      typeof parsed.open === "boolean"
        ? parsed.open
        : DEFAULT_RIGHT_DOCK_STATE.open;
    return { tab, open };
  } catch {
    return { ...DEFAULT_RIGHT_DOCK_STATE };
  }
}

export function saveRightDockState(
  state: RightDockState,
  storage: Storage | null | undefined = typeof window !== "undefined"
    ? window.localStorage
    : null,
): void {
  if (!storage) return;
  try {
    storage.setItem(RIGHT_DOCK_STORAGE_KEY, JSON.stringify(state));
  } catch {
    /* ignore storage quota failures */
  }
}

export interface FavoriteMarketItem {
  venue: string;
  symbol: string;
  label?: string;
  coinId?: string;
}

export const FAVORITE_MARKETS_STORAGE_KEY = "fased.trade.favoriteMarkets.v1";

export function favoriteMarketKey(venue: string, symbol: string): string {
  const v = venue.trim().toLowerCase();
  const s = v === "solana" ? symbol.trim() : symbol.trim().toUpperCase();
  return `${v}:${s}`;
}

export function loadFavoriteMarkets(
  storage: Storage | null | undefined = typeof window !== "undefined"
    ? window.localStorage
    : null,
): FavoriteMarketItem[] {
  if (!storage) return [];
  try {
    const raw = storage.getItem(FAVORITE_MARKETS_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    const out: FavoriteMarketItem[] = [];
    const seen = new Set<string>();
    for (const row of parsed) {
      if (!row || typeof row !== "object") continue;
      const venue = String((row as FavoriteMarketItem).venue || "")
        .trim()
        .toLowerCase();
      const symbol = String((row as FavoriteMarketItem).symbol || "").trim();
      if (!venue || !symbol) continue;
      const key = favoriteMarketKey(venue, symbol);
      if (seen.has(key)) continue;
      seen.add(key);
      out.push({
        venue,
        symbol,
        label:
          typeof (row as FavoriteMarketItem).label === "string"
            ? (row as FavoriteMarketItem).label
            : undefined,
        coinId:
          typeof (row as FavoriteMarketItem).coinId === "string"
            ? (row as FavoriteMarketItem).coinId
            : undefined,
      });
    }
    return out;
  } catch {
    return [];
  }
}

export function saveFavoriteMarkets(
  items: FavoriteMarketItem[],
  storage: Storage | null | undefined = typeof window !== "undefined"
    ? window.localStorage
    : null,
): void {
  if (!storage) return;
  try {
    storage.setItem(FAVORITE_MARKETS_STORAGE_KEY, JSON.stringify(items));
  } catch {
    /* ignore storage quota failures */
  }
}

export function isFavoriteMarket(
  items: readonly FavoriteMarketItem[],
  venue: string,
  symbol: string,
): boolean {
  const target = favoriteMarketKey(venue, symbol);
  return items.some((it) => favoriteMarketKey(it.venue, it.symbol) === target);
}

export function toggleFavoriteMarket(
  items: readonly FavoriteMarketItem[],
  entry: FavoriteMarketItem,
  storage: Storage | null | undefined = typeof window !== "undefined"
    ? window.localStorage
    : null,
): FavoriteMarketItem[] {
  const cleanVenue = entry.venue.trim().toLowerCase();
  const cleanSymbol = entry.symbol.trim();
  if (!cleanVenue || !cleanSymbol) return [...items];
  const target = favoriteMarketKey(cleanVenue, cleanSymbol);
  const exists = items.some(
    (it) => favoriteMarketKey(it.venue, it.symbol) === target,
  );
  const next = exists
    ? items.filter((it) => favoriteMarketKey(it.venue, it.symbol) !== target)
    : [
        {
          venue: cleanVenue,
          symbol: cleanSymbol,
          label: entry.label,
          coinId: entry.coinId,
        },
        ...items,
      ].slice(0, 48);
  saveFavoriteMarkets(next, storage);
  return next;
}

export interface TradFiIndexPreset {
  venue: "hyperliquid" | "fred";
  symbol: string;
  label: string;
  tag: string;
}

export const TRADFI_INDICES_PRESETS: readonly TradFiIndexPreset[] = [
  {
    venue: "hyperliquid",
    symbol: "xyz:XYZ100",
    label: "NDX 100",
    tag: "HIP-3",
  },
  { venue: "hyperliquid", symbol: "xyz:SP500", label: "S&P 500", tag: "HIP-3" },
  { venue: "hyperliquid", symbol: "xyz:NVDA", label: "NVDA", tag: "HIP-3" },
  { venue: "hyperliquid", symbol: "xyz:GOLD", label: "GOLD", tag: "HIP-3" },
  { venue: "fred", symbol: "DGS10", label: "US 10Y Yield", tag: "FRED" },
  { venue: "fred", symbol: "DTWEXBGS", label: "USD Index", tag: "FRED" },
  { venue: "fred", symbol: "FEDFUNDS", label: "Fed Funds", tag: "FRED" },
  { venue: "fred", symbol: "CPIAUCSL", label: "US CPI", tag: "FRED" },
  { venue: "fred", symbol: "UNRATE", label: "Unemployment", tag: "FRED" },
];

export type SortDir = "asc" | "desc";

export function sortDockRows<T>(
  rows: readonly T[],
  keyFn: (row: T) => string | number,
  dir: SortDir,
): T[] {
  const copy = [...rows];
  copy.sort((a, b) => {
    const ka = keyFn(a);
    const kb = keyFn(b);
    let cmp = 0;
    if (typeof ka === "number" && typeof kb === "number") {
      const na = Number.isFinite(ka) ? ka : 0;
      const nb = Number.isFinite(kb) ? kb : 0;
      cmp = na - nb;
    } else {
      cmp = String(ka).localeCompare(String(kb), undefined, {
        numeric: true,
        sensitivity: "base",
      });
    }
    return dir === "asc" ? cmp : -cmp;
  });
  return copy;
}
