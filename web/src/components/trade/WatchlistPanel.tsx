import { memo, useEffect, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { Database, Plus, Trash2 } from "../../icons";
import { Dialog } from "../shared";
import { useLivePrice } from "../../live-price-store";
import {
  ACTIVE_CHART_VENUES,
  CHART_INTERVALS,
  fetchCustomFeeds,
  fetchWatchlists,
  formatMarketPrice,
  ingestCustomCandles,
  isActiveTradeVenue,
  matchInstrumentSymbol,
  saveWatchlist,
  venueDisplayName,
  type CustomFeedSummary,
  type Instrument,
  type Interval,
  type Venue,
  type Watchlist,
  type WatchlistItem,
} from "../../market-data";
import { BASE58_MINT_RE } from "../../wallets";
import { shortAddress } from "../wallets/wallet-helpers";

const FILTER_VENUES: readonly { id: "all" | Venue; label: string }[] = [
  { id: "all", label: "All" },
  { id: "hyperliquid", label: "Hyperliquid" },
  { id: "solana", label: "Solana" },
];

const WatchlistPriceBadge = memo(function WatchlistPriceBadge({
  venue,
  symbol,
  coinId,
  fallbackPrice,
  fallbackChangePct,
  hlNetwork,
}: {
  venue: string;
  symbol: string;
  coinId?: string;
  fallbackPrice?: number;
  fallbackChangePct?: number;
  hlNetwork: "mainnet" | "testnet";
}) {
  const quote = useLivePrice(venue, symbol, {
    coinId,
    network:
      venue.trim().toLowerCase() === "hyperliquid" ? hlNetwork : undefined,
  });
  const price = quote?.price ?? fallbackPrice ?? 0;
  if (!(price > 0)) return null;
  const chg = quote?.change24hPct ?? fallbackChangePct;
  const isSol = venue.trim().toLowerCase() === "solana";
  return (
    <>
      {" · "}
      <span className="mono">
        {isSol ? `$${formatMarketPrice(price)}` : formatMarketPrice(price)}
      </span>
      {typeof chg === "number" && Number.isFinite(chg) && (
        <>
          {" "}
          <span className={`mono ${chg >= 0 ? "wt-pos" : "wt-neg"}`}>
            {chg >= 0 ? "+" : ""}
            {chg.toFixed(1)}%
          </span>
        </>
      )}
    </>
  );
});

export function WatchlistPanel({
  activeVenue,
  activeSymbol,
  enabledVenues,
  hlNetwork = "mainnet",
  hlInstruments = [],
  onSelectItem,
}: {
  activeVenue: string;
  activeSymbol: string;
  enabledVenues?: string[];
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  onSelectItem: (item: WatchlistItem) => void;
}) {
  const filteredEnabled = (enabledVenues ?? []).filter(
    (v) => isActiveTradeVenue(v) || v.toLowerCase() === "custom",
  );
  const venueOptions =
    filteredEnabled.length > 0 ? filteredEnabled : [...ACTIVE_CHART_VENUES];
  const { t } = useUI();
  const core = useCore();
  const [lists, setLists] = useState<Watchlist[]>([]);
  const [addModalOpen, setAddModalOpen] = useState(false);
  const [csvModalOpen, setCsvModalOpen] = useState(false);
  const [venue, setVenue] = useState<Venue>("hyperliquid");
  const [symbol, setSymbol] = useState("");
  const [interval, setInterval] = useState<Interval>("1h");
  const [filterQuery, setFilterQuery] = useState("");
  const [venueFilter, setVenueFilter] = useState<"all" | Venue>("all");
  const [saving, setSaving] = useState(false);
  const [customFeeds, setCustomFeeds] = useState<CustomFeedSummary[]>([]);
  const [csvSymbol, setCsvSymbol] = useState("CUSTOM1");
  const [csvInterval, setCsvInterval] = useState("1h");
  const [csvText, setCsvText] = useState("");
  const [csvStatus, setCsvStatus] = useState("");
  const [error, setError] = useState("");
  const coreRef = useRef(core);
  coreRef.current = core;

  useEffect(() => {
    if (core.mode !== "ready") return;
    const controller = new AbortController();
    let mounted = true;
    const curCore = coreRef.current;
    const load = () => {
      fetchWatchlists(curCore, controller.signal)
        .then((res) => {
          if (mounted) setLists(res);
        })
        .catch(() => {});
      fetchCustomFeeds(curCore, controller.signal)
        .then((res) => {
          if (mounted) setCustomFeeds(res);
        })
        .catch(() => {});
    };
    load();
    const onUpdated = () => load();
    window.addEventListener("fased:watchlists-updated", onUpdated);
    return () => {
      mounted = false;
      window.removeEventListener("fased:watchlists-updated", onUpdated);
      controller.abort();
    };
  }, [core.mode, core.request]);

  const current: Watchlist = lists[0] ?? {
    id: "core-desk",
    name: "Core Desk",
    items: [],
  };

  const visibleItems = current.items.filter((item) => {
    if (venueFilter !== "all" && item.venue !== venueFilter) return false;
    const q = filterQuery.trim().toLowerCase();
    if (
      q &&
      !item.symbol.toLowerCase().includes(q) &&
      !item.venue.toLowerCase().includes(q) &&
      !venueDisplayName(item.venue).toLowerCase().includes(q)
    ) {
      return false;
    }
    return true;
  });

  async function addItem(e: React.FormEvent) {
    e.preventDefault();
    const rawSym = symbol.trim();
    if (!rawSym || saving) return;
    let sym = rawSym;
    if (venue === "solana") {
      sym = rawSym;
    } else if (venue === "hyperliquid") {
      const matched = hlInstruments.find(
        (it) =>
          it.symbol.toLowerCase() === rawSym.toLowerCase() ||
          (it.coinId && it.coinId.toLowerCase() === rawSym.toLowerCase()),
      );
      sym = matched
        ? matched.symbol
        : /^k[A-Za-z0-9]+$/.test(rawSym)
          ? `k${rawSym.slice(1).toUpperCase()}`
          : rawSym.toUpperCase();
    } else {
      sym = rawSym.toUpperCase();
    }
    setSaving(true);
    setError("");
    try {
      const next: Watchlist = {
        ...current,
        items: [
          ...current.items.filter(
            (x) => !(x.venue === venue && x.symbol === sym),
          ),
          { venue, symbol: sym, interval, style: "standard" },
        ],
      };
      const saved = await saveWatchlist(core, next);
      setLists([saved, ...lists.slice(1)]);
      window.dispatchEvent(new Event("fased:watchlists-updated"));
      setSymbol("");
      setAddModalOpen(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setSaving(false);
    }
  }

  async function removeItem(item: WatchlistItem) {
    if (saving) return;
    setSaving(true);
    setError("");
    try {
      const next: Watchlist = {
        ...current,
        items: current.items.filter(
          (x) => !(x.venue === item.venue && x.symbol === item.symbol),
        ),
      };
      const saved = await saveWatchlist(core, next);
      setLists([saved, ...lists.slice(1)]);
      window.dispatchEvent(new Event("fased:watchlists-updated"));
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setSaving(false);
    }
  }

  async function importCsvFeed(e: React.FormEvent) {
    e.preventDefault();
    const sym = csvSymbol.trim().toUpperCase();
    const raw = csvText.trim();
    if (!sym || !raw || saving) return;
    setSaving(true);
    setCsvStatus("");
    try {
      const summary = await ingestCustomCandles(core, {
        symbol: sym,
        interval: csvInterval,
        format: "csv",
        csv: raw,
      });
      const feeds = await fetchCustomFeeds(core);
      setCustomFeeds(feeds);
      setCsvText("");
      setCsvStatus(`${summary.symbol} (${summary.barCount})`);
      setCsvModalOpen(false);
      onSelectItem({
        venue: "custom",
        symbol: summary.symbol,
        interval: summary.interval,
        style: "standard",
      });
    } catch (err) {
      setCsvStatus(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setSaving(false);
    }
  }

  return (
    <aside className="trd-watchlist" aria-label={t("Watchlist")}>
      <div className="trd-pane-head">
        <div className="trd-pane-title-row">
          <h2>{t("Watchlist")}</h2>
          <span className="f-tab-count mono">{current.items.length}</span>
        </div>
        <div className="trd-pane-actions">
          <button
            type="button"
            className="icon-button"
            aria-label={t("Add to watchlist")}
            title={t("Add to watchlist")}
            onClick={() => setAddModalOpen(true)}
          >
            <Plus size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="icon-button"
            aria-label={t("Import CSV")}
            title={t("Import CSV")}
            onClick={() => {
              setCsvStatus("");
              setCsvModalOpen(true);
            }}
          >
            <Database size={14} aria-hidden="true" />
          </button>
        </div>
      </div>

      <div className="trd-watchlist-filter">
        <input
          type="search"
          aria-label={t("Filter markets")}
          placeholder={t("Search")}
          value={filterQuery}
          onChange={(e) => setFilterQuery(e.target.value)}
        />
        <div
          className="trd-chip-row"
          role="group"
          aria-label={t("Filter markets")}
        >
          {FILTER_VENUES.map((chip) => (
            <button
              key={chip.id}
              type="button"
              className={`trd-chip ${venueFilter === chip.id ? "is-selected" : ""}`}
              aria-pressed={venueFilter === chip.id}
              onClick={() => setVenueFilter(chip.id)}
            >
              {chip.id === "all" ? t("All") : chip.label}
            </button>
          ))}
        </div>
      </div>

      {error && (
        <div className="trd-banner-error" role="alert">
          {error}
        </div>
      )}

      <ul className="trd-watchlist-items">
        {visibleItems.map((item) => {
          const isActive =
            item.venue === activeVenue &&
            matchInstrumentSymbol(item.venue, item.symbol, activeSymbol);
          const hlMatch =
            item.venue === "hyperliquid"
              ? hlInstruments.find((it) =>
                  matchInstrumentSymbol(
                    "hyperliquid",
                    it.symbol,
                    item.symbol,
                    it.coinId,
                  ),
                )
              : undefined;
          const displayLabel =
            item.label ||
            (item.venue === "solana" && BASE58_MINT_RE.test(item.symbol)
              ? shortAddress(item.symbol)
              : item.symbol);
          return (
            <li
              key={`${item.venue}:${item.symbol}`}
              className={isActive ? "is-active" : ""}
            >
              <button
                type="button"
                className="trade-watchlist-pick"
                data-symbol={item.symbol}
                onClick={() => onSelectItem(item)}
              >
                <strong>{displayLabel}</strong>
                <span>
                  {venueDisplayName(item.venue)} · {item.interval || "1h"}
                  <WatchlistPriceBadge
                    venue={item.venue}
                    symbol={item.symbol}
                    coinId={hlMatch?.coinId}
                    fallbackPrice={hlMatch?.markPrice}
                    fallbackChangePct={hlMatch?.change24hPct}
                    hlNetwork={hlNetwork}
                  />
                </span>
              </button>
              <button
                type="button"
                className="icon-button trd-watch-del"
                aria-label={`${t("Remove")} ${displayLabel}`}
                onClick={() => void removeItem(item)}
              >
                <Trash2 size={13} aria-hidden="true" />
              </button>
            </li>
          );
        })}
        {visibleItems.length === 0 && (
          <li className="trd-watch-empty">
            <span className="subtle">{t("None")}</span>
          </li>
        )}
      </ul>

      {customFeeds.length > 0 && (
        <div className="trd-custom-feeds">
          <span className="trd-section-label">{t("Custom feeds")}</span>
          <ul className="trd-watchlist-items">
            {customFeeds.map((feed) => (
              <li key={`${feed.symbol}:${feed.interval}`}>
                <button
                  type="button"
                  className="trade-watchlist-pick"
                  onClick={() =>
                    onSelectItem({
                      venue: "custom",
                      symbol: feed.symbol,
                      interval: feed.interval,
                      style: "standard",
                    })
                  }
                >
                  <strong>{feed.symbol}</strong>
                  <span>
                    {t("Custom")} · {feed.interval} · {feed.barCount}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}

      {addModalOpen && (
        <Dialog
          title={t("Add to watchlist")}
          onClose={() => setAddModalOpen(false)}
        >
          <form className="wt-form-stack" onSubmit={(e) => void addItem(e)}>
            <div className="wt-field">
              <span>{t("Venue")}</span>
              <div
                className="trd-chip-row"
                role="group"
                aria-label={t("Watchlist venue")}
              >
                {venueOptions.map((v) => (
                  <button
                    key={v}
                    type="button"
                    className={`trd-chip ${venue === v ? "is-selected" : ""}`}
                    aria-pressed={venue === v}
                    onClick={() => setVenue(v as Venue)}
                  >
                    {venueDisplayName(v)}
                  </button>
                ))}
              </div>
            </div>
            <label className="wt-field">
              <span>{t("Symbol")}</span>
              <input
                aria-label={t("Add ticker")}
                placeholder="BTC"
                value={symbol}
                onChange={(e) => setSymbol(e.target.value)}
                autoFocus
                required
              />
            </label>
            <label className="wt-field">
              <span>{t("Interval")}</span>
              <select
                aria-label={t("Interval")}
                value={interval}
                onChange={(e) => setInterval(e.target.value as Interval)}
              >
                {CHART_INTERVALS.map((iv) => (
                  <option key={iv} value={iv}>
                    {iv}
                  </option>
                ))}
              </select>
            </label>
            <button
              type="submit"
              className="wt-btn-rose"
              disabled={saving || !symbol.trim()}
            >
              {t("Add")}
            </button>
          </form>
        </Dialog>
      )}

      {csvModalOpen && (
        <Dialog title={t("Import CSV")} onClose={() => setCsvModalOpen(false)}>
          <form
            className="wt-form-stack"
            onSubmit={(e) => void importCsvFeed(e)}
          >
            <div className="trade-ticket-pair">
              <label className="wt-field">
                <span>{t("Symbol")}</span>
                <input
                  aria-label={t("Symbol")}
                  value={csvSymbol}
                  onChange={(e) => setCsvSymbol(e.target.value)}
                  required
                />
              </label>
              <label className="wt-field">
                <span>{t("Interval")}</span>
                <input
                  aria-label={t("Interval")}
                  value={csvInterval}
                  onChange={(e) => setCsvInterval(e.target.value)}
                  required
                />
              </label>
            </div>
            <label className="wt-field">
              <span>{t("CSV OHLCV")}</span>
              <textarea
                aria-label={t("CSV OHLCV")}
                rows={5}
                placeholder="time,open,high,low,close,volume"
                value={csvText}
                onChange={(e) => setCsvText(e.target.value)}
                required
              />
            </label>
            {csvStatus && <span className="subtle">{csvStatus}</span>}
            <button
              type="submit"
              className="wt-btn-rose"
              disabled={saving || !csvText.trim()}
            >
              {t("Import")}
            </button>
          </form>
        </Dialog>
      )}
    </aside>
  );
}
