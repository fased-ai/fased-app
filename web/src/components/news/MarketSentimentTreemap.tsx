import { memo, useMemo, useState } from "react";
import { LayoutGrid } from "../../icons";
import { useLivePrice } from "../../live-price-store";
import type { Instrument } from "../../market-data";
import {
  baseTickerFromSymbol,
  formatSignedPct,
  type IntelEvent,
  type TapeTickerPulse,
} from "../../news";
import { cleanDisplayTicker } from "../../unified-markets";
import { AssetBadge } from "./NewsVisualAtoms";

export interface TreemapAssetTile {
  symbol: string;
  label: string;
  venue: string;
  price?: number;
  change24hPct: number;
  volume24hUsd: number;
  storyCount: number;
  toneScore: number; // -1..+1
  weight: number;
}

export type TreemapColorMode = "price" | "sentiment";

export interface MarketSentimentTreemapProps {
  t: (key: string) => string;
  instruments: Instrument[];
  marketTape?: TapeTickerPulse[];
  events: IntelEvent[];
  filterSymbols?: Set<string>;
  colorMode?: TreemapColorMode;
  onColorModeChange?: (mode: TreemapColorMode) => void;
  hideHeader?: boolean;
  onQuickTrade: (opts: {
    symbol: string;
    venue?: string;
    sentiment?: string;
    label?: string;
    markPrice?: number;
    change24hPct?: number;
  }) => void;
  onSelectTicker?: (symbol: string, venue?: string) => void;
}

type ColorMode = TreemapColorMode;

interface LaidOutTile {
  tile: TreemapAssetTile;
  x: number;
  y: number;
  w: number;
  h: number;
}

// Binary partition treemap layout returning normalized 0..100 coordinates.
export function layoutTreemapTiles(tiles: TreemapAssetTile[]): LaidOutTile[] {
  if (tiles.length === 0) return [];
  const sorted = [...tiles].sort((a, b) => b.weight - a.weight);
  const out: LaidOutTile[] = [];

  function partition(
    items: TreemapAssetTile[],
    x: number,
    y: number,
    w: number,
    h: number,
  ) {
    if (items.length === 0 || w <= 0 || h <= 0) return;
    if (items.length === 1) {
      out.push({ tile: items[0], x, y, w, h });
      return;
    }
    const total = items.reduce((acc, it) => acc + Math.max(0.1, it.weight), 0);
    let running = 0;
    let split = 1;
    for (let i = 0; i < items.length - 1; i++) {
      running += Math.max(0.1, items[i].weight);
      split = i + 1;
      if (running >= total * 0.45) break;
    }
    const leftItems = items.slice(0, split);
    const rightItems = items.slice(split);
    const ratio = Math.max(
      0.18,
      Math.min(0.82, running / Math.max(0.1, total)),
    );

    if (w >= h * 1.15) {
      const lw = w * ratio;
      partition(leftItems, x, y, lw, h);
      partition(rightItems, x + lw, y, w - lw, h);
    } else {
      const lh = h * ratio;
      partition(leftItems, x, y, w, lh);
      partition(rightItems, x, y + lh, w, h - lh);
    }
  }

  partition(sorted, 0, 0, 100, 100);
  return out;
}

function tileToneClass(tile: TreemapAssetTile, mode: ColorMode): string {
  if (mode === "sentiment") {
    if (tile.toneScore >= 0.35) return "is-bull-strong";
    if (tile.toneScore > 0.08) return "is-bull";
    if (tile.toneScore <= -0.35) return "is-bear-strong";
    if (tile.toneScore < -0.08) return "is-bear";
    return "is-neutral";
  }
  if (tile.change24hPct >= 3) return "is-bull-strong";
  if (tile.change24hPct > 0.25) return "is-bull";
  if (tile.change24hPct <= -3) return "is-bear-strong";
  if (tile.change24hPct < -0.25) return "is-bear";
  return "is-neutral";
}

function formatPriceShort(px?: number): string {
  if (typeof px !== "number" || !Number.isFinite(px) || px <= 0) return "";
  if (px >= 1000) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 0 })}`;
  }
  if (px >= 1) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 2 })}`;
  }
  return `$${px.toPrecision(3)}`;
}

export function MarketSentimentTreemap({
  t,
  instruments,
  marketTape,
  events,
  filterSymbols,
  colorMode: controlledMode,
  onColorModeChange,
  hideHeader = false,
  onQuickTrade,
}: MarketSentimentTreemapProps) {
  const [localColorMode, setLocalColorMode] = useState<ColorMode>("price");
  const colorMode = controlledMode ?? localColorMode;
  const setColorMode = (next: ColorMode) => {
    setLocalColorMode(next);
    onColorModeChange?.(next);
  };

  const tiles = useMemo<TreemapAssetTile[]>(() => {
    const noisyStop = new Set([
      "THE",
      "AND",
      "FOR",
      "ALL",
      "ARE",
      "NOT",
      "YOU",
      "NEW",
      "NOW",
      "HAS",
      "WAS",
      "OUT",
      "BUY",
      "ITS",
      "ONE",
    ]);
    const storyStats = new Map<
      string,
      { count: number; bull: number; bear: number }
    >();
    for (const ev of events) {
      for (const rawTk of ev.tickers ?? []) {
        const sym = baseTickerFromSymbol(rawTk);
        if (!sym || noisyStop.has(sym)) continue;
        const cur = storyStats.get(sym) ?? { count: 0, bull: 0, bear: 0 };
        cur.count += 1;
        if (ev.sentiment === "bullish") cur.bull += 1;
        else if (ev.sentiment === "bearish") cur.bear += 1;
        storyStats.set(sym, cur);
      }
    }

    const tapeBySym = new Map<string, TapeTickerPulse>();
    for (const tp of marketTape ?? []) {
      const sym = baseTickerFromSymbol(tp.symbol);
      if (sym && !tapeBySym.has(sym)) tapeBySym.set(sym, tp);
    }

    const byBase = new Map<string, TreemapAssetTile>();
    for (const inst of instruments) {
      const base = cleanDisplayTicker(inst.symbol, inst.base);
      if (!base || noisyStop.has(base)) continue;
      if (filterSymbols && filterSymbols.size > 0 && !filterSymbols.has(base)) {
        continue;
      }
      const existing = byBase.get(base);
      const vol = Number.isFinite(inst.volume24hUsd) ? inst.volume24hUsd! : 0;
      if (existing && existing.volume24hUsd >= vol) continue;
      const st = storyStats.get(base);
      const tp = tapeBySym.get(base);
      const storyCount = Math.max(st?.count ?? 0, tp?.storyCount ?? 0);
      const toneScore =
        tp && tp.storyCount > 0
          ? tp.toneScore
          : st && st.count > 0
            ? (st.bull - st.bear) / st.count
            : 0;
      const weight =
        Math.log10(Math.max(10_000, vol)) * 1.4 + storyCount * 1.8 + 1;
      byBase.set(base, {
        symbol: inst.symbol,
        label: base,
        venue: inst.venue,
        price: inst.markPrice,
        change24hPct:
          typeof inst.change24hPct === "number" &&
          Number.isFinite(inst.change24hPct)
            ? inst.change24hPct
            : (tp?.change24hPct ?? 0),
        volume24hUsd: vol,
        storyCount,
        toneScore,
        weight,
      });
    }

    // Backfill news-mentioned tickers even if not in live instruments yet.
    for (const [sym, tp] of tapeBySym.entries()) {
      if (byBase.has(sym) || noisyStop.has(sym)) continue;
      if (filterSymbols && filterSymbols.size > 0 && !filterSymbols.has(sym)) {
        continue;
      }
      if (!tp.lastPrice && tp.storyCount === 0) continue;
      byBase.set(sym, {
        symbol: sym,
        label: sym,
        venue: "hyperliquid",
        price: tp.lastPrice,
        change24hPct: tp.change24hPct ?? 0,
        volume24hUsd: 0,
        storyCount: tp.storyCount,
        toneScore: tp.toneScore,
        weight: tp.storyCount * 2.5 + 1,
      });
    }

    // Backfill headline-mentioned tickers if neither live instruments nor marketTape supplied them.
    for (const [sym, st] of storyStats.entries()) {
      if (byBase.has(sym)) continue;
      if (filterSymbols && filterSymbols.size > 0 && !filterSymbols.has(sym)) {
        continue;
      }
      byBase.set(sym, {
        symbol: sym,
        label: sym,
        venue: "hyperliquid",
        change24hPct: 0,
        volume24hUsd: 0,
        storyCount: st.count,
        toneScore: st.count > 0 ? (st.bull - st.bear) / st.count : 0,
        weight: st.count * 2 + 1,
      });
    }

    return Array.from(byBase.values())
      .sort((a, b) => b.weight - a.weight)
      .slice(0, 14);
  }, [instruments, marketTape, events, filterSymbols]);

  const layout = useMemo(() => layoutTreemapTiles(tiles), [tiles]);

  const breadthStats = useMemo(() => {
    if (tiles.length === 0) return { bullPct: 0, neutPct: 100, bearPct: 0 };
    let bull = 0;
    let bear = 0;
    let neut = 0;
    for (const tile of tiles) {
      const val =
        colorMode === "sentiment" ? tile.toneScore : tile.change24hPct;
      const thr = colorMode === "sentiment" ? 0.1 : 0.15;
      if (val > thr) bull += 1;
      else if (val < -thr) bear += 1;
      else neut += 1;
    }
    const tot = tiles.length;
    return {
      bullPct: Math.round((bull / tot) * 100),
      neutPct: Math.round((neut / tot) * 100),
      bearPct: Math.round((bear / tot) * 100),
    };
  }, [tiles, colorMode]);

  return (
    <article
      className="f-panel nws-cmd-card nws-vis-card"
      data-testid="terminal-panel-heatmap"
    >
      {!hideHeader && (
        <div className="nws-cmd-card-head">
          <strong className="nws-cmd-card-title">
            <LayoutGrid size={13} aria-hidden="true" />
            <span>{t("Market & Sentiment Heatmap")}</span>
          </strong>
          <div
            className="nws-reader-view-seg"
            role="group"
            aria-label={t("Market & Sentiment Heatmap")}
          >
            <button
              type="button"
              data-testid="heatmap-mode-price"
              aria-pressed={colorMode === "price"}
              className={colorMode === "price" ? "is-active" : ""}
              onClick={() => setColorMode("price")}
            >
              {t("Price 24h")}
            </button>
            <button
              type="button"
              data-testid="heatmap-mode-sentiment"
              aria-pressed={colorMode === "sentiment"}
              className={colorMode === "sentiment" ? "is-active" : ""}
              onClick={() => setColorMode("sentiment")}
            >
              {t("Sentiment")}
            </button>
          </div>
        </div>
      )}

      {layout.length > 0 && (
        <div
          className="nws-sent-strip"
          data-testid="heatmap-breadth-strip"
          title={`${breadthStats.bullPct}% ${t("Bullish")} · ${breadthStats.neutPct}% ${t("Neutral")} · ${breadthStats.bearPct}% ${t("Bearish")}`}
        >
          <span
            className="nws-sent-strip-seg is-bull"
            style={{ width: `${breadthStats.bullPct}%` }}
          />
          <span
            className="nws-sent-strip-seg is-neutral"
            style={{ width: `${breadthStats.neutPct}%` }}
          />
          <span
            className="nws-sent-strip-seg is-bear"
            style={{ width: `${breadthStats.bearPct}%` }}
          />
        </div>
      )}

      {layout.length === 0 ? (
        <p className="nws-empty-inline">{t("No market data yet")}</p>
      ) : (
        <div className="nws-treemap-stage" data-testid="treemap-stage">
          {layout.map(({ tile, x, y, w, h }) => (
            <LiveTreemapTile
              key={`${tile.venue}-${tile.symbol}`}
              tile={tile}
              x={x}
              y={y}
              w={w}
              h={h}
              colorMode={colorMode}
              t={t}
              onQuickTrade={onQuickTrade}
            />
          ))}
        </div>
      )}
    </article>
  );
}

const LiveTreemapTile = memo(function LiveTreemapTile({
  tile,
  x,
  y,
  w,
  h,
  colorMode,
  t,
  onQuickTrade,
}: {
  tile: TreemapAssetTile;
  x: number;
  y: number;
  w: number;
  h: number;
  colorMode: ColorMode;
  t: (k: string) => string;
  onQuickTrade: MarketSentimentTreemapProps["onQuickTrade"];
}) {
  const live = useLivePrice(tile.venue, tile.symbol);
  const price = live?.price ?? tile.price;
  const change24hPct = live?.change24hPct ?? tile.change24hPct;
  const effectiveTile = { ...tile, price, change24hPct };
  const toneCls = tileToneClass(effectiveTile, colorMode);
  const compact = w < 18 || h < 22;
  const sentLabel =
    tile.toneScore > 0.1
      ? "bullish"
      : tile.toneScore < -0.1
        ? "bearish"
        : "neutral";
  return (
    <button
      type="button"
      data-testid={`treemap-tile-${tile.label}`}
      className={`nws-treemap-tile ${toneCls} ${compact ? "is-compact" : ""}`}
      style={{
        left: `${x}%`,
        top: `${y}%`,
        width: `${w}%`,
        height: `${h}%`,
      }}
      title={`${tile.label} ${formatPriceShort(price)} · ${formatSignedPct(change24hPct)} · ${tile.storyCount} ${t("stories")}`}
      onClick={() =>
        onQuickTrade({
          symbol: tile.symbol,
          venue: tile.venue,
          sentiment: sentLabel,
          label: tile.label,
          markPrice: price,
          change24hPct,
        })
      }
    >
      <span className="nws-treemap-top">
        <span className="nws-treemap-sym f-mono">
          {!compact && (
            <AssetBadge
              symbol={tile.symbol}
              venue={tile.venue}
              label={tile.label}
              size="xs"
            />
          )}
          <span>{tile.label}</span>
        </span>
        {tile.storyCount > 0 && (
          <span
            className={`nws-treemap-dot is-${sentLabel === "bullish" ? "bull" : sentLabel === "bearish" ? "bear" : "neutral"}`}
            aria-hidden="true"
          />
        )}
      </span>
      <span className="nws-treemap-val f-mono">
        {colorMode === "sentiment"
          ? `${tile.toneScore >= 0 ? "+" : ""}${Math.round(tile.toneScore * 100)}`
          : formatSignedPct(change24hPct)}
      </span>
      {!compact && (
        <span className="nws-treemap-sub f-mono">
          {[
            formatPriceShort(price),
            tile.storyCount > 0 ? `${tile.storyCount}n` : "",
          ]
            .filter(Boolean)
            .join(" · ")}
        </span>
      )}
    </button>
  );
});
