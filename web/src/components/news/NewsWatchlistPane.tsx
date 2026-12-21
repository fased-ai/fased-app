import { formatPriceSmart } from "../../unified-markets";
import { memo } from "react";
import { useLivePrice } from "../../live-price-store";
import {
  cleanDisplayTicker,
  writeNewsVenueScope,
  type NewsVenueScope,
} from "../../unified-markets";
import { CandlestickChart } from "../../icons";
import { type Instrument, type WatchlistItem } from "../../market-data";
import {
  baseTickerFromSymbol,
  formatSignedPct,
  venueDisplayName,
} from "../../news";
import {
  filterWatchlistForTopic,
  resolveEffectiveTopic,
  type NewsPaneInstance,
} from "./news-desk-templates";
import { AssetBadge } from "./NewsVisualAtoms";

import { useMarketPaneVisible } from "../../stream-store";
import type { NewsCommandTerminalProps } from "./NewsCommandTerminal";
import type { useNewsDesk } from "./useNewsDesk";
import type { useNewsMarkets } from "./useNewsMarkets";
export function NewsWatchlistPane({
  pane,
  isPrimary,
  t,
  onOpenTickerChart,
  desk,
  markets,
}: Pick<NewsCommandTerminalProps, "t" | "onOpenTickerChart"> & {
  pane: NewsPaneInstance;
  isPrimary: boolean;
  desk: Pick<
    ReturnType<typeof useNewsDesk>,
    "activeDesk" | "wlManualOverrides" | "setWlManualOverrides"
  >;
  markets: Pick<
    ReturnType<typeof useNewsMarkets>,
    | "wlSections"
    | "scopedWatchlistItems"
    | "venueScope"
    | "setVenueScope"
    | "findInstrument"
    | "handleTradeAsset"
  >;
}) {
  const { activeDesk, wlManualOverrides, setWlManualOverrides } = desk;
  const {
    wlSections,
    scopedWatchlistItems,
    venueScope,
    setVenueScope,
    findInstrument,
    handleTradeAsset,
  } = markets;
  const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);
  const manualSec = wlManualOverrides[pane.instanceId];
  const explicitSec =
    manualSec ??
    (pane.scopeMode === "pinned" ? pane.pinnedWatchlistSection : undefined);
  const activeSec =
    explicitSec ??
    (effTopic === "crypto"
      ? "Crypto"
      : effTopic === "commodities"
        ? "Commodities"
        : "All");
  const list = filterWatchlistForTopic(
    scopedWatchlistItems,
    effTopic,
    explicitSec,
  ).slice(0, 18);
  return (
    <article
      className="f-panel nws-cmd-card"
      data-testid={
        isPrimary
          ? "terminal-panel-watchlist"
          : `terminal-wl-${pane.instanceId}`
      }
    >
      <div className="nws-cmd-card-head nws-wl-head-strip">
        <div className="nws-cmd-pills-inline nws-wl-pills-row">
          {wlSections.slice(0, 5).map((sec) => (
            <button
              key={sec}
              type="button"
              className={`nws-cat-pill ${activeSec === sec ? "is-active" : ""}`}
              onClick={() =>
                setWlManualOverrides((prev) => ({
                  ...prev,
                  [pane.instanceId]: sec,
                }))
              }
            >
              {sec === "All" ? t("All") : t(sec)}
            </button>
          ))}
        </div>
        <select
          className="nws-cmd-mini-select nws-wl-venue-select"
          data-testid={isPrimary ? "wl-venue-scope-select" : undefined}
          aria-label={t("Venue")}
          title={t("Venue")}
          value={venueScope}
          onChange={(e) => {
            const next = e.target.value as NewsVenueScope;
            setVenueScope(next);
            writeNewsVenueScope(next);
          }}
        >
          <option value="all">{t("All")}</option>
          <option value="hyperliquid">Hyperliquid</option>
          <option value="lighter">Lighter</option>
          <option value="solana">Solana</option>
          <option value="paper">{t("Paper")}</option>
        </select>
      </div>
      <div className="nws-cmd-wl-list">
        {list.length === 0 ? (
          <p className="nws-empty-inline">{t("No market data yet")}</p>
        ) : (
          list.map((item) => {
            const cleanSym = cleanDisplayTicker(item.symbol, item.label);
            const base = baseTickerFromSymbol(item.symbol);
            const cached = findInstrument(item.symbol, item.venue, item.label);
            return (
              <LiveNewsWatchlistRow
                key={`${item.venue}-${item.symbol}`}
                item={item}
                displayTicker={cleanSym}
                base={base}
                fallbackInstrument={cached}
                isPrimary={isPrimary}
                t={t}
                onOpenTickerChart={onOpenTickerChart}
                onQuickTrade={handleTradeAsset}
              />
            );
          })
        )}
      </div>
    </article>
  );
}

const LiveNewsWatchlistRow = memo(function LiveNewsWatchlistRow({
  item,
  displayTicker,
  base,
  fallbackInstrument,
  isPrimary,
  t,
  onOpenTickerChart,
  onQuickTrade,
}: {
  item: WatchlistItem;
  displayTicker: string;
  base: string;
  fallbackInstrument?: Instrument;
  isPrimary: boolean;
  t: (k: string) => string;
  onOpenTickerChart: (
    symbol: string,
    sentiment?: string,
    venue?: string,
  ) => void;
  onQuickTrade: (
    symbol: string,
    venue?: string,
    sentiment?: string,
    label?: string,
    headline?: string,
    publishedAt?: number,
    markPrice?: number,
    change24hPct?: number,
  ) => void;
}) {
  const visible = useMarketPaneVisible();
  const quote = useLivePrice(visible ? item.venue : undefined, item.symbol, {
    coinId: fallbackInstrument?.coinId,
  });
  const markPrice = quote?.price ?? fallbackInstrument?.markPrice;
  const chg = quote?.change24hPct ?? fallbackInstrument?.change24hPct;
  const tone =
    typeof chg === "number" && chg > 0
      ? "is-bull"
      : typeof chg === "number" && chg < 0
        ? "is-bear"
        : "";
  const barPct =
    typeof chg === "number" && Number.isFinite(chg)
      ? Math.min(100, Math.round(Math.abs(chg) * 9))
      : 0;
  const venueLabel = venueDisplayName(item.venue);
  return (
    <div className="nws-cmd-wl-row">
      <button
        type="button"
        className="nws-cmd-wl-sym"
        title={`${displayTicker} · ${venueLabel}`}
        onClick={() => onOpenTickerChart(item.symbol, undefined, item.venue)}
      >
        <AssetBadge
          symbol={item.symbol}
          venue={item.venue}
          label={displayTicker}
          size="sm"
        />
        <strong>{displayTicker}</strong>
      </button>
      <span className="f-mono nws-cmd-wl-px">
        {formatPriceSmart(markPrice)}
      </span>
      <span className={`f-mono nws-cmd-wl-chg ${tone}`}>
        {barPct > 0 && (
          <span
            className="nws-chg-fill"
            style={{ width: `${barPct}%` }}
            aria-hidden="true"
          />
        )}
        <span className="nws-chg-val">
          {typeof chg === "number" && Number.isFinite(chg)
            ? formatSignedPct(chg)
            : "—"}
        </span>
      </span>
      <button
        type="button"
        className="f-icon-btn nws-row-trade-ico"
        data-testid={
          isPrimary ? `wl-quick-trade-${displayTicker || base}` : undefined
        }
        title={`${t("Trade")} ${displayTicker} (${venueLabel})`}
        aria-label={`${t("Trade")} ${displayTicker}`}
        onClick={() =>
          onQuickTrade(
            item.symbol,
            item.venue,
            undefined,
            displayTicker,
            undefined,
            undefined,
            markPrice,
            chg,
          )
        }
      >
        <CandlestickChart size={12} aria-hidden="true" />
      </button>
    </div>
  );
});
