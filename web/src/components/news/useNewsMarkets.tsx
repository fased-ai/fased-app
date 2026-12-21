import { useEffect, useMemo, useState } from "react";
import { DATA_PLUGINS_CHANGED_EVENT } from "../../data-plugins";
import {
  cleanDisplayTicker,
  loadSharedWatchlistItems,
  loadUnifiedMarketSnapshot,
  readNewsVenueScope,
  venueMatchesScope,
  type NewsVenueScope,
} from "../../unified-markets";
import {
  fetchDeFiLlamaIntel,
  fetchEconomicCalendar,
  fetchPerpsMatrix,
  fetchScreenerHeatmap,
  fetchSeasonality,
  type DeFiLlamaIntelSnapshot,
  type EconomicCalendarSnapshot,
  type Instrument,
  type PerpsMatrixSnapshot,
  type ScreenerHeatmapSnapshot,
  type SeasonalitySnapshot,
  type WatchlistItem,
} from "../../market-data";
import { BASE58_MINT_RE, lookupSolanaTokenMeta } from "../../wallets";
import { baseTickerFromSymbol } from "../../news";
import {
  listUniversalTasks,
  runUniversalTaskNow,
  type UniversalTask,
} from "../../tasks";

import { watchlistKey, defaultWatchlistItems } from "../../unified-markets";
import { observeVisiblePane } from "../../stream-store";
import type { NewsCommandTerminalProps } from "./NewsCommandTerminal";
export function useNewsMarkets(
  {
    core,
    onInstrumentsLoaded,
    onQuickTrade,
    onOpenTickerChart,
  }: Pick<
    NewsCommandTerminalProps,
    "core" | "onInstrumentsLoaded" | "onQuickTrade" | "onOpenTickerChart"
  >,
  hasTradeBridgePane: boolean,
) {
  const [tradeBridgeSymReq, setTradeBridgeSymReq] = useState<{
    venue?: string;
    symbol: string;
    nonce: number;
  } | null>(null);
  const [seasonSymbol, setSeasonSymbol] = useState<"BTC" | "ETH" | "SOL">(
    "BTC",
  );

  const [watchlistItems, setWatchlistItems] = useState<WatchlistItem[]>(
    defaultWatchlistItems,
  );
  const [instruments, setInstruments] = useState<Instrument[]>([]);
  const [venueScope, setVenueScope] = useState<NewsVenueScope>(() =>
    readNewsVenueScope(),
  );
  const [marketRefreshNonce, setMarketRefreshNonce] = useState(0);
  const [calendar, setCalendar] = useState<EconomicCalendarSnapshot | null>(
    null,
  );
  const [screener, setScreener] = useState<ScreenerHeatmapSnapshot | null>(
    null,
  );
  const [perpsMatrix, setPerpsMatrix] = useState<PerpsMatrixSnapshot | null>(
    null,
  );
  const [seasonality, setSeasonality] = useState<SeasonalitySnapshot | null>(
    null,
  );
  const [defiIntel, setDefiIntel] = useState<DeFiLlamaIntelSnapshot | null>(
    null,
  );
  const [newsTasks, setNewsTasks] = useState<UniversalTask[]>([]);
  const [runningTaskId, setRunningTaskId] = useState("");

  useEffect(() => {
    if (instruments.length > 0) {
      onInstrumentsLoaded?.(instruments);
    }
  }, [instruments, onInstrumentsLoaded]);

  // Refresh unified markets & watchlist when #trade or #data mutates them.
  useEffect(() => {
    const bump = () => setMarketRefreshNonce((n) => n + 1);
    window.addEventListener("fased:watchlists-updated", bump);
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, bump);
    return () => {
      window.removeEventListener("fased:watchlists-updated", bump);
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, bump);
    };
  }, []);

  // Hydrate unified multi-asset quotes (shared with #trade), macro calendar, screener/funding, seasonality, DeFi, and news workflows.
  useEffect(() => {
    if (core.mode !== "ready") return;
    return observeVisiblePane(() => {
      const controller = new AbortController();

      void Promise.all([
        loadUnifiedMarketSnapshot(core, { signal: controller.signal }).catch(
          () => null,
        ),
        loadSharedWatchlistItems(core, { signal: controller.signal }).catch(
          () => null,
        ),
        fetchEconomicCalendar(core, 30, controller.signal).catch(() => null),
        fetchScreenerHeatmap(core, controller.signal).catch(() => null),
        fetchPerpsMatrix(core, 12, controller.signal).catch(() => null),
        fetchSeasonality(
          core,
          "hyperliquid",
          seasonSymbol,
          controller.signal,
        ).catch(() => null),
        fetchDeFiLlamaIntel(core, controller.signal).catch(() => null),
        listUniversalTasks(
          core,
          { goal: "news", limit: 8 },
          controller.signal,
        ).catch(() => []),
      ]).then(([marketSnap, wlSnap, cal, scr, perps, seas, defi, tasks]) => {
        if (controller.signal.aborted) return;
        if (marketSnap) setInstruments(marketSnap.instruments);
        if (wlSnap) {
          setWatchlistItems(wlSnap.items);
          const solMints = Array.from(
            new Set(
              wlSnap.items
                .filter(
                  (it) =>
                    it.venue.toLowerCase() === "solana" &&
                    BASE58_MINT_RE.test(it.symbol.trim()),
                )
                .map((it) => it.symbol.trim()),
            ),
          ).slice(0, 30);
          if (solMints.length > 0) {
            void lookupSolanaTokenMeta(
              core,
              solMints,
              undefined,
              controller.signal,
            )
              .then((metaRes) => {
                if (controller.signal.aborted || !metaRes?.tokens) return;
                const solInstruments: Instrument[] = [];
                for (const [mint, meta] of Object.entries(metaRes.tokens)) {
                  if (!meta) continue;
                  solInstruments.push({
                    venue: "solana",
                    symbol: mint,
                    base: meta.symbol || mint.slice(0, 6),
                    quote: "USD",
                    assetClass: "solana_spl",
                    markPrice: meta.priceUsd ?? 0,
                    change24hPct: meta.change24hPct ?? undefined,
                    volume24hUsd: meta.volume24hUsd,
                    updatedAt: Math.floor(Date.now() / 1000),
                  });
                }
                if (solInstruments.length > 0) {
                  setInstruments((prev) => {
                    const existing = new Set(prev.map(watchlistKey));
                    const merged = [...prev];
                    for (const si of solInstruments) {
                      const k = watchlistKey(si);
                      if (!existing.has(k)) merged.push(si);
                    }
                    return merged;
                  });
                }
              })
              .catch(() => {});
          }
        }
        if (cal) setCalendar(cal);
        if (scr) setScreener(scr);
        if (perps) setPerpsMatrix(perps);
        if (seas) setSeasonality(seas);
        if (defi) setDefiIntel(defi);
        setNewsTasks(tasks);
      });
      return () => {
        controller.abort();
      };
    });
  }, [core, seasonSymbol, marketRefreshNonce]);

  const scopedInstruments = useMemo(() => {
    if (venueScope === "all") return instruments;
    return instruments.filter((inst) =>
      venueMatchesScope(inst.venue, venueScope),
    );
  }, [instruments, venueScope]);

  const scopedWatchlistItems = useMemo(() => {
    if (venueScope === "all") return watchlistItems;
    return watchlistItems.filter((item) =>
      venueMatchesScope(item.venue, venueScope),
    );
  }, [watchlistItems, venueScope]);

  const wlSections = useMemo(() => {
    const set = new Set<string>(["All"]);
    for (const item of scopedWatchlistItems) {
      if (item.section) set.add(item.section);
    }
    return Array.from(set);
  }, [scopedWatchlistItems]);

  const instLookup = useMemo(() => {
    const map = new Map<string, Instrument>();
    for (const inst of instruments) {
      map.set(watchlistKey(inst), inst);
      if (inst.venue.toLowerCase() === "solana") continue;
      const clean = cleanDisplayTicker(inst.symbol, inst.base);
      if (clean && !map.has(`*:${clean}`)) {
        map.set(`*:${clean}`, inst);
      }
      const base = baseTickerFromSymbol(inst.base || inst.symbol);
      if (base && !map.has(`*:${base}`)) {
        map.set(`*:${base}`, inst);
      }
    }
    return map;
  }, [instruments]);

  function findInstrument(symbol: string, venue?: string, label?: string) {
    const exact = venue
      ? instLookup.get(watchlistKey({ venue, symbol }))
      : undefined;
    if (exact || venue?.toLowerCase() === "solana") return exact;
    return (
      instLookup.get("*:" + cleanDisplayTicker(symbol, label)) ??
      instLookup.get("*:" + baseTickerFromSymbol(symbol))
    );
  }
  function handleTradeAsset(
    symbol: string,
    venue?: string,
    sentiment?: string,
    label?: string,
    headline?: string,
    publishedAt?: number,
    markPrice?: number,
    change24hPct?: number,
  ) {
    if (hasTradeBridgePane) {
      setTradeBridgeSymReq({
        symbol,
        venue: venue || "hyperliquid",
        nonce: Date.now(),
      });
    }
    if (onQuickTrade) {
      const cached = findInstrument(symbol, venue);
      onQuickTrade({
        symbol,
        venue,
        sentiment,
        label,
        headline,
        publishedAt,
        markPrice: markPrice ?? cached?.markPrice,
        change24hPct: change24hPct ?? cached?.change24hPct,
      });
      return;
    }
    onOpenTickerChart(symbol, sentiment, venue);
  }
  async function handleRunTask(taskId: string) {
    if (runningTaskId || core.mode !== "ready") return;
    setRunningTaskId(taskId);
    try {
      await runUniversalTaskNow(core, taskId);
      const refreshed = await listUniversalTasks(core, {
        goal: "news",
        limit: 8,
      }).catch(() => newsTasks);
      setNewsTasks(refreshed);
    } finally {
      setRunningTaskId("");
    }
  }

  return {
    instruments,
    watchlistItems,
    venueScope,
    setVenueScope,
    scopedInstruments,
    scopedWatchlistItems,
    wlSections,
    tradeBridgeSymReq,
    handleTradeAsset,
    findInstrument,
    calendar,
    screener,
    perpsMatrix,
    seasonality,
    defiIntel,
    seasonSymbol,
    setSeasonSymbol,
    newsTasks,
    runningTaskId,
    handleRunTask,
  };
}
