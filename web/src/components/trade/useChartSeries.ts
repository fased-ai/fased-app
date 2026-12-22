import {
  useEffect,
  useMemo,
  useRef,
  useState,
  useEffectEvent,
  useCallback,
  type RefObject,
} from "react";
import { useCore } from "../../core";
import { livePriceStore } from "../../live-price-store";
import { useUI } from "../../ui-preferences";
import { type FasedStreamClient } from "../../stream-store";
import { intervalSeconds } from "./drawing-styles";
import {
  candleCacheKey,
  candleSeriesCache,
  effectiveHyperliquidStreamVenue,
  fetchCandles,
  effectiveHyperliquidTileCoinId,
  mergeCandlesAscending,
  scaleCandleByFactor,
  venueDisplayName,
  type Candle,
  type CandleSeries,
  type ChartTileConfig,
  type SolanaOHLCVProviderId,
} from "../../market-data";
import {
  type ChartAdapterHandle,
  type JournalReplayOverlayTrade,
} from "./FasedChartAdapter";

import { useChartReplay } from "./useChartReplay";
export const BYOK_PROVIDER_LABELS: Record<SolanaOHLCVProviderId, string> = {
  auto: "Auto",
  jupiter: "Jupiter",
  geckoterminal: "GeckoTerminal",
  birdeye: "Birdeye",
  coingecko_pro: "CoinGecko Pro",
  mobula: "Mobula",
};

export function useChartSeries({
  tile,
  hlNetwork,
  externalCandles,
  streamClient,
  effectiveActive,
  isFootprint,
  compact,
  refreshNonce,
  chartHandleRef,
  indicatorCount,
  onPrice,
  accountEquityUsd,
  replayCutoffTime,
  onReplayCutoffChange,
  journalOverlayMatch,
}: {
  tile: ChartTileConfig;
  hlNetwork: "mainnet" | "testnet";
  externalCandles?: Candle[];
  streamClient?: FasedStreamClient;
  effectiveActive: boolean;
  isFootprint: boolean;
  compact: boolean;
  refreshNonce: number;
  chartHandleRef: RefObject<ChartAdapterHandle | null>;
  indicatorCount: number;
  onPrice: (bar: Candle) => void;
  accountEquityUsd: number;
  replayCutoffTime: number | null;
  onReplayCutoffChange?: (owner: string, time: number | null) => void;
  journalOverlayMatch: JournalReplayOverlayTrade | null;
}) {
  const core = useCore();
  const { t } = useUI();
  const { venue, symbol, interval, style, pool, provider } = tile;
  const safeCoinId = effectiveHyperliquidTileCoinId(tile);
  const streamSymbol = safeCoinId || symbol;
  const streamVenue = effectiveHyperliquidStreamVenue(venue, hlNetwork);
  const v = venue.trim().toLowerCase();
  const isSolanaVenue = v === "solana";
  const priceMode = isSolanaVenue ? (tile.priceMode ?? "price") : "price";
  const network =
    v === "hyperliquid" || v === "lighter" ? hlNetwork : undefined;
  const options = useMemo(
    () =>
      isSolanaVenue
        ? { pool, mode: priceMode, provider: provider ?? "auto" }
        : { network },
    [pool, isSolanaVenue, priceMode, provider, network],
  );
  const seriesKey = candleCacheKey(
    venue,
    streamSymbol,
    interval,
    style,
    options,
  );
  const externalSeries = externalCandles != null;
  const [series, setSeries] = useState<{
    key: string;
    bars: Candle[];
    meta: Omit<CandleSeries, "candles"> | null;
  }>();
  const seriesMeta = series?.key === seriesKey ? series.meta : null;
  const liveCandles =
    externalCandles ?? (series?.key === seriesKey ? series.bars : emptyBars);
  const merge = (incoming: Candle[], older = false) =>
    setSeries((prev) => {
      if (prev?.key !== seriesKey) return prev;
      const bars = older
        ? mergeCandlesAscending(incoming, prev.bars)
        : mergeCandlesAscending(prev.bars, incoming);
      return { ...prev, bars };
    });
  const barSeconds = intervalSeconds(tile.interval) ?? 0;
  const [sourceLabel, setSourceLabel] = useState("loading");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [visibilityNonce, setVisibilityNonce] = useState(0);
  const hiddenAtRef = useRef<number | null>(null);
  const lastRefreshNonceRef = useRef(refreshNonce);
  const lastVisNonceRef = useRef(visibilityNonce);
  useEffect(() => {
    const onVis = () => {
      if (document.hidden) {
        hiddenAtRef.current = Date.now();
        return;
      }
      if (hiddenAtRef.current && Date.now() - hiddenAtRef.current > 45_000) {
        setVisibilityNonce((n) => n + 1);
      }
      hiddenAtRef.current = null;
    };
    document.addEventListener("visibilitychange", onVis);
    return () => document.removeEventListener("visibilitychange", onVis);
  }, []);

  const replay = useChartReplay({
    tileId: tile.id,
    seriesKey,
    liveCandles,
    barSeconds,
    accountEquityUsd,
    replayCutoffTime,
    onReplayCutoffChange,
    effectiveActive,
    isFootprint,
    setError,
  });
  const { displayCandles, effectiveReplayView } = replay;
  const liveActive = effectiveActive && !effectiveReplayView;
  // A follower may need one initial history request. Never replace a pinned session.
  const loadHistory =
    effectiveActive && (!effectiveReplayView || liveCandles.length === 0);
  const label = useEffectEvent((meta: Omit<CandleSeries, "candles">) =>
    meta.fixture || meta.provider === "fixture"
      ? t("Preview")
      : meta.provider
        ? BYOK_PROVIDER_LABELS[meta.provider as SolanaOHLCVProviderId] ||
          meta.provider
        : venueDisplayName(venue),
  );
  const read = useCallback(
    (
      limit: number,
      signal: AbortSignal,
      window?: { from?: number; to: number },
    ) =>
      fetchCandles(core, venue, streamSymbol, interval, style, limit, signal, {
        ...options,
        ...window,
      }),
    [core.mode, core.request, venue, streamSymbol, interval, style, options],
  );
  useEffect(() => {
    if (!loadHistory) return;
    setError("");
    if (externalSeries || isFootprint || core.mode !== "ready") {
      setSeries(undefined);
      setLoading(false);
      setSourceLabel(externalSeries ? "" : "offline");
      return;
    }
    const ac = new AbortController();
    function accept({ candles, ...meta }: CandleSeries) {
      if (ac.signal.aborted) return;
      setSeries({ key: seriesKey, bars: candles, meta });
      setLoading(false);
      setSourceLabel(label(meta));
    }
    const refresh =
      refreshNonce !== lastRefreshNonceRef.current ||
      visibilityNonce !== lastVisNonceRef.current;
    lastRefreshNonceRef.current = refreshNonce;
    lastVisNonceRef.current = visibilityNonce;
    const cached = refresh ? null : candleSeriesCache.get(seriesKey);
    if (cached?.series.candles.length) {
      accept(cached.series);
      if (cached.fresh) return;
    } else {
      setSeries(undefined);
      setLoading(true);
      setSourceLabel("loading");
    }
    void read(compact ? 160 : 500, ac.signal)
      .then((res) => {
        if (ac.signal.aborted) return;
        candleSeriesCache.set(seriesKey, res);
        accept(res);
      })
      .catch((err) => {
        if (ac.signal.aborted) return;
        setLoading(false);
        if (!cached)
          setError(
            err instanceof Error ? err.message : "Failed to load candles",
          );
      });
    return () => ac.abort();
  }, [
    loadHistory,
    read,
    core.mode,
    compact,
    externalSeries,
    isFootprint,
    seriesKey,
    refreshNonce,
    visibilityNonce,
  ]);

  const backfill = useRef<AbortController | null>(null);
  const exhausted = useRef(false);
  useEffect(() => {
    exhausted.current = false;
  }, [seriesKey, refreshNonce]);
  useEffect(
    () => () => {
      backfill.current?.abort();
      backfill.current = null;
    },
    [read, liveActive, externalSeries, refreshNonce],
  );
  function handleLoadMoreHistory(earliest: number) {
    if (
      !liveActive ||
      externalSeries ||
      isFootprint ||
      core.mode !== "ready" ||
      earliest <= 1 ||
      backfill.current ||
      exhausted.current ||
      liveCandles.length >= 2000
    )
      return;
    const ac = new AbortController();
    backfill.current = ac;
    void read(300, ac.signal, { to: earliest - 1 })
      .then((res) => {
        if (ac.signal.aborted || res.rateLimited) return;
        const older = res.candles.filter((b) => b.time < earliest);
        if (!older.length) exhausted.current = true;
        else merge(older, true);
      })
      .catch(() => {})
      .finally(() => {
        if (backfill.current === ac) backfill.current = null;
      });
  }
  const earliestLoaded = displayCandles[0]?.time ?? 0;
  const focusedReplayIdRef = useRef<string>("");
  const replayBackfillIdRef = useRef<string>("");
  useEffect(() => {
    focusedReplayIdRef.current = "";
    replayBackfillIdRef.current = "";
  }, [seriesKey]);
  useEffect(() => {
    if (!journalOverlayMatch) {
      focusedReplayIdRef.current = "";
      replayBackfillIdRef.current = "";
      return;
    }
    if (!liveActive || !earliestLoaded) return;
    const normSec = (v: number) =>
      v > 1_000_000_000_000 ? Math.floor(v / 1000) : Math.floor(v);
    const entrySec = normSec(journalOverlayMatch.createdAt || 0);
    const exitSec = normSec(
      journalOverlayMatch.closedAt || journalOverlayMatch.createdAt || 0,
    );

    // Auto-backfill historical candles when replayed trade precedes the currently loaded bar window.
    if (
      !externalSeries &&
      entrySec > 0 &&
      earliestLoaded > 0 &&
      entrySec < earliestLoaded &&
      replayBackfillIdRef.current !== journalOverlayMatch.id &&
      core.mode === "ready"
    ) {
      replayBackfillIdRef.current = journalOverlayMatch.id;
      const span = Math.max(3600, Math.abs(exitSec - entrySec));
      const pad = Math.max(span * 2, 14400);
      const fromSec = Math.max(1, entrySec - pad);
      const toSec = Math.max(exitSec + pad, earliestLoaded);

      const ac = new AbortController();
      void read(500, ac.signal, { from: fromSec, to: toSec })
        .then((res) => {
          if (ac.signal.aborted || !res.candles.length) return;
          merge(res.candles, true);
          focusedReplayIdRef.current = "";
        })
        .catch(() => {});
      return () => {
        if (!ac.signal.aborted) ac.abort();
        replayBackfillIdRef.current = "";
      };
    }
    if (focusedReplayIdRef.current === journalOverlayMatch.id) return;

    const timer = window.setTimeout(() => {
      focusedReplayIdRef.current = journalOverlayMatch.id;
      chartHandleRef.current?.focusTimeRange(
        journalOverlayMatch.createdAt,
        journalOverlayMatch.closedAt || journalOverlayMatch.createdAt,
      );
    }, 60);
    return () => window.clearTimeout(timer);
  }, [
    read,
    liveActive,
    earliestLoaded,
    externalSeries,
    journalOverlayMatch,
    chartHandleRef,
    core.mode,
  ]);
  const [intraBarEvalTick, setIntraBarEvalTick] = useState(0);

  const onMessage = useEffectEvent(
    (
      payload: Candle | { candles?: Candle[] },
      timing: { sync: number; evalAt: number; close: number },
    ) => {
      if (!liveActive || !payload) return;
      const supply = seriesMeta?.supply ?? 0;
      const scale = (c: Candle) =>
        isSolanaVenue && priceMode === "mcap" && supply > 0
          ? scaleCandleByFactor(c, supply)
          : c;
      if ("candles" in payload && Array.isArray(payload.candles)) {
        if (payload.candles.length) merge(payload.candles.map(scale));
        return;
      }
      if (!("close" in payload) || typeof payload.close !== "number") return;
      if (payload.close > 0)
        livePriceStore.updatePrice(venue, symbol, payload.close, {
          coinId: safeCoinId,
          network,
          source: "candle",
        });
      const bar = scale(payload);
      const last = liveCandles.at(-1);
      if (!last || bar.time < last.time) return;
      chartHandleRef.current?.updateCandle(bar);
      const now = Date.now();
      const fresh = bar.time > last.time;
      if (fresh || (indicatorCount > 0 && now - timing.sync >= 5000)) {
        timing.sync = now;
        merge([bar]);
      }
      if (indicatorCount > 0 && bar.close > 0) {
        const delta =
          timing.close > 0
            ? Math.abs(bar.close - timing.close) / timing.close
            : 1;
        if (fresh || (delta >= 0.0015 && now - timing.evalAt >= 12000)) {
          timing.evalAt = now;
          timing.close = bar.close;
          if (!fresh) setIntraBarEvalTick((n) => n + 1);
        }
      }
      onPrice(bar);
    },
  );
  const topic =
    liveActive && core.mode === "ready" && !isFootprint && !externalSeries
      ? `candle:${streamVenue}:${streamSymbol}:${interval}:${style}`
      : null;
  useEffect(() => {
    if (!topic || !streamClient) return;
    const timing = { sync: 0, evalAt: 0, close: 0 };
    return streamClient.subscribe(topic, (msg) =>
      onMessage(msg.payload as Candle | { candles?: Candle[] }, timing),
    );
  }, [topic, streamClient, seriesKey]);
  return {
    replay,
    barSeconds,
    seriesMeta,
    seriesKey,
    visibilityNonce,
    network,
    streamVenue,
    streamSymbol,
    liveActive,
    sourceLabel,
    loading,
    error,
    intraBarEvalTick,
    handleLoadMoreHistory,
  };
}
const emptyBars: Candle[] = [];

// Optional display reads have a shorter lifetime than the pane. A disabled
// layer or a different query must never expose the last result.
export function useChartOverlay<T>(
  key: string | null,
  load: (signal: AbortSignal) => Promise<T>,
  refreshMs = 0,
) {
  const { mode, request } = useCore();
  const read = useEffectEvent(load);
  const [value, setValue] = useState<{ key: string; data: T } | null>(null);
  useEffect(() => {
    setValue(null);
    if (!key || mode !== "ready") return;
    const ac = new AbortController();
    let timer: number | undefined;
    async function refresh() {
      try {
        const data = await read(ac.signal);
        if (!ac.signal.aborted) setValue({ key: key!, data });
      } catch {
        if (!ac.signal.aborted) setValue(null);
      }
      if (refreshMs && !ac.signal.aborted)
        timer = window.setTimeout(refresh, refreshMs);
    }
    void refresh();
    return () => {
      ac.abort();
      window.clearTimeout(timer);
    };
  }, [mode, request, key, refreshMs]);
  return mode === "ready" && value?.key === key ? value.data : null;
}
