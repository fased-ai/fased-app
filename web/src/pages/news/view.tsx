import {
  getActiveWorkspace,
  loadTradeWorkspaceStore,
} from "../../trade-workspaces";
import { baseTickerFromSymbol } from "../../news";
export type WireTab = "terminal" | "wire" | "calendar" | "predictions";

export const NEWS_LANG_FILTER_KEY = "fased.news.langFilter.v1";

export const NEWS_LANG_DISPLAY: Readonly<Record<string, string>> = {
  all: "All languages",
  en: "English",
  es: "Español",
  ru: "Русский",
  zh: "中文",
  tr: "Türkçe",
  ko: "한국어",
  de: "Deutsch",
  fr: "Français",
  pt: "Português",
  it: "Italiano",
  ar: "العربية",
  ja: "日本語",
  he: "עברית",
};

export function readNewsLangFilter(): string {
  try {
    const raw = (localStorage.getItem(NEWS_LANG_FILTER_KEY) || "")
      .trim()
      .toLowerCase();
    if (raw === "all" || /^[a-z]{2}$/.test(raw)) return raw;
    return "en";
  } catch {
    return "en";
  }
}

export function wireTabFromRoute(route: string): WireTab {
  if (route === "news/wire" || route === "news/macro") return "wire";
  if (route === "news/calendar" || route === "news/intel") return "calendar";
  if (route === "news/predictions") return "predictions";
  return "terminal";
}

export function readPortfolioTickers(): Set<string> {
  const out = new Set<string>(["BTC", "ETH", "SOL", "HYPE", "NVDA", "SPY"]);
  try {
    const parsed = getActiveWorkspace(loadTradeWorkspaceStore()).config;
    for (const tile of parsed.tiles ?? []) {
      const base = baseTickerFromSymbol(tile.symbol || "");
      if (base) out.add(base);
    }
  } catch {}
  return out;
}
