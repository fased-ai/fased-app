import { useEffect, useState } from "react";
import { CandlestickChart } from "../../icons";
import {
  fetchCandles,
  type Candle,
  type MarketRequestClient,
} from "../../market-data";
import { baseTickerFromSymbol, formatSignedDeltaPct } from "../../news";

export interface NewsReactionSparklineProps {
  core: MarketRequestClient;
  symbol: string;
  publishedAt: number;
  sentiment?: string;
  t: (key: string) => string;
  onOpenTickerChart: (symbol: string, sentiment?: string) => void;
}

const SKIP_SYMBOLS = new Set([
  "USD",
  "EUR",
  "GBP",
  "JPY",
  "CNY",
  "DXY",
  "FOMC",
  "CPI",
  "NFP",
  "GDP",
  "PCE",
  "SEC",
  "FED",
  "ECB",
  "BOJ",
]);

type CachedSeries = {
  fetchedAt: number;
  candles: Candle[];
};

const reactionCache = new Map<string, CachedSeries>();
const CACHE_TTL_MS = 60_000;

function formatCompactPrice(px: number): string {
  if (!Number.isFinite(px) || px <= 0) return "—";
  if (px >= 1000) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 1 })}`;
  }
  if (px >= 1) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 3 })}`;
  }
  return `$${px.toPrecision(4)}`;
}

export function NewsReactionSparkline({
  core,
  symbol,
  publishedAt,
  sentiment,
  t,
  onOpenTickerChart,
}: NewsReactionSparklineProps) {
  const cleanSym = baseTickerFromSymbol(symbol);
  const eligible =
    Boolean(cleanSym) &&
    cleanSym.length >= 2 &&
    cleanSym.length <= 12 &&
    !SKIP_SYMBOLS.has(cleanSym);

  const [candles, setCandles] = useState<Candle[]>([]);

  useEffect(() => {
    if (!eligible || core.mode !== "ready") {
      setCandles([]);
      return;
    }
    const cached = reactionCache.get(cleanSym);
    if (cached && Date.now() - cached.fetchedAt < CACHE_TTL_MS) {
      setCandles(cached.candles);
      return;
    }
    const controller = new AbortController();
    let active = true;
    void fetchCandles(
      core,
      "hyperliquid",
      cleanSym,
      "5m",
      "standard",
      48,
      controller.signal,
    )
      .then((series) => {
        if (!active) return;
        const rows = Array.isArray(series?.candles) ? series.candles : [];
        reactionCache.set(cleanSym, { fetchedAt: Date.now(), candles: rows });
        setCandles(rows);
      })
      .catch(() => {
        if (!active) return;
        setCandles([]);
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, [core, cleanSym, eligible]);

  if (!eligible || candles.length < 3) {
    return null;
  }

  const closes = candles.map((c) => c.close);
  let minPx = closes[0];
  let maxPx = closes[0];
  for (const px of closes) {
    if (px < minPx) minPx = px;
    if (px > maxPx) maxPx = px;
  }
  const span = Math.max(1e-9, maxPx - minPx);
  const firstT = candles[0].time;
  const lastT = candles[candles.length - 1].time;
  const lastClose = closes[closes.length - 1];

  // Find candle closest to publishedAt if within the loaded candle window.
  let newsIdx = -1;
  if (
    publishedAt > 0 &&
    publishedAt >= firstT - 300 &&
    publishedAt <= lastT + 300
  ) {
    let bestDist = Number.POSITIVE_INFINITY;
    for (let i = 0; i < candles.length; i++) {
      const dist = Math.abs(candles[i].time - publishedAt);
      if (dist < bestDist) {
        bestDist = dist;
        newsIdx = i;
      }
    }
  }

  const refClose = newsIdx >= 0 ? candles[newsIdx].close : candles[0].close;
  const deltaPct = refClose > 0 ? ((lastClose - refClose) / refClose) * 100 : 0;
  const isUp = deltaPct >= 0;

  const w = 320;
  const h = 58;
  const padX = 4;
  const padY = 6;
  const plotW = w - padX * 2;
  const plotH = h - padY * 2;

  const points = candles.map((c, i) => {
    const x = padX + (i / (candles.length - 1)) * plotW;
    const y = padY + (1 - (c.close - minPx) / span) * plotH;
    return { x, y };
  });

  const linePath = points
    .map((p, i) => `${i === 0 ? "M" : "L"}${p.x.toFixed(1)},${p.y.toFixed(1)}`)
    .join(" ");
  const areaPath = `${linePath} L${points[points.length - 1].x.toFixed(1)},${(h - 2).toFixed(1)} L${points[0].x.toFixed(1)},${(h - 2).toFixed(1)} Z`;

  const newsPt = newsIdx >= 0 ? points[newsIdx] : null;

  return (
    <div className="nws-reaction-card" data-testid="news-reaction-sparkline">
      <div className="nws-reaction-head">
        <div className="nws-reaction-left f-mono">
          <strong>{`${cleanSym} · 5m`}</strong>
          <span>{formatCompactPrice(lastClose)}</span>
          <span className={isUp ? "is-bull" : "is-bear"}>
            {formatSignedDeltaPct(deltaPct)}
          </span>
          {newsIdx >= 0 && (
            <span className="nws-reaction-since">{t("since headline")}</span>
          )}
        </div>
        <button
          type="button"
          className="nws-reaction-btn"
          onClick={() => onOpenTickerChart(cleanSym, sentiment)}
        >
          <CandlestickChart size={11} aria-hidden="true" />
          <span>{t("Open Chart")}</span>
        </button>
      </div>
      <svg
        viewBox={`0 0 ${w} ${h}`}
        className={`nws-reaction-svg ${isUp ? "is-bull" : "is-bear"}`}
        role="img"
        aria-label={`${cleanSym} 5m`}
      >
        <path d={areaPath} className="nws-reaction-area" />
        <path d={linePath} className="nws-reaction-line" />
        {newsPt && (
          <g>
            <line
              x1={newsPt.x}
              y1={2}
              x2={newsPt.x}
              y2={h - 2}
              className="nws-reaction-marker"
            />
            <circle
              cx={newsPt.x}
              cy={newsPt.y}
              r={3}
              className="nws-reaction-dot"
            />
          </g>
        )}
      </svg>
    </div>
  );
}
