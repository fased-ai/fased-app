import { RefreshCw, Search, Settings, X } from "../../icons";
import { NEWS_CATEGORIES, NEWS_REGIONS } from "../../news";

export type TimeWindowHours = 24 | 72 | 168;
export type SortMode = "latest" | "priority";

export interface NewsFilterRailProps {
  t: (key: string) => string;
  busy: boolean;
  coreReady: boolean;
  filteredEventsCount: number;
  marketsCount: number;
  activeFeedCount: number;
  regionsCount: number;
  query: string;
  hours: TimeWindowHours;
  sortMode: SortMode;
  category: string;
  region: string;
  rawEventsCount: number;
  regionCounts?: Record<string, number>;
  onSync: () => void;
  onOpenDataSettings: () => void;
  onChangeQuery: (value: string) => void;
  onClearQuery: () => void;
  onChangeHours: (value: TimeWindowHours) => void;
  onChangeSortMode: (value: SortMode) => void;
  onChangeCategory: (value: string) => void;
  onChangeRegion: (value: string) => void;
}

export function NewsFilterRail({
  t,
  busy,
  coreReady,
  filteredEventsCount,
  marketsCount,
  activeFeedCount,
  regionsCount,
  query,
  hours,
  sortMode,
  category,
  region,
  rawEventsCount,
  regionCounts,
  onSync,
  onOpenDataSettings,
  onChangeQuery,
  onClearQuery,
  onChangeHours,
  onChangeSortMode,
  onChangeCategory,
  onChangeRegion,
}: NewsFilterRailProps) {
  return (
    <aside className="f-panel nws-left" aria-label={t("News filters")}>
      <div className="nws-rail-head">
        <h1>{t("News")}</h1>
        <div className="nws-rail-actions">
          <button
            type="button"
            className="f-icon-btn"
            title={t("Sync")}
            aria-label={t("Sync")}
            disabled={busy || !coreReady}
            onClick={onSync}
          >
            <RefreshCw
              size={14}
              className={busy ? "spin" : ""}
              aria-hidden="true"
            />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            title={t("Data & Feeds")}
            aria-label={t("Data & Feeds")}
            onClick={onOpenDataSettings}
          >
            <Settings size={14} aria-hidden="true" />
          </button>
        </div>
      </div>

      <div className="f-kpi-grid nws-kpi-block">
        <div className="f-kpi-tile">
          <span>{t("Headlines")}</span>
          <strong className="f-mono">{filteredEventsCount}</strong>
        </div>
        <div className="f-kpi-tile">
          <span>{t("Markets")}</span>
          <strong className="f-mono">{marketsCount}</strong>
        </div>
        <div className="f-kpi-tile">
          <span>{t("Feeds")}</span>
          <strong className="f-mono">{activeFeedCount}</strong>
        </div>
        <div className="f-kpi-tile">
          <span>{t("Regions")}</span>
          <strong className="f-mono">{regionsCount}</strong>
        </div>
      </div>

      <div className="nws-search-wrap">
        <Search size={13} aria-hidden="true" />
        <input
          type="search"
          className="nws-search-input"
          aria-label={t("Search")}
          placeholder={t("Search")}
          value={query}
          onChange={(e) => onChangeQuery(e.target.value)}
        />
        {query && (
          <button
            type="button"
            className="nws-search-clear"
            aria-label={t("Clear search")}
            onClick={onClearQuery}
          >
            <X size={12} aria-hidden="true" />
          </button>
        )}
      </div>

      <div className="nws-rail-scroll">
        <div className="nws-control-block">
          <span className="nws-rail-label">{t("Window")}</span>
          <div className="f-seg" role="group" aria-label={t("Time window")}>
            {(
              [
                [24, "24h"],
                [72, "72h"],
                [168, "7d"],
              ] as const
            ).map(([h, lbl]) => (
              <button
                key={h}
                type="button"
                aria-pressed={hours === h}
                onClick={() => onChangeHours(h)}
              >
                {lbl}
              </button>
            ))}
          </div>
        </div>

        <div className="nws-control-block">
          <span className="nws-rail-label">{t("Sort")}</span>
          <div className="f-seg" role="group" aria-label={t("Sort order")}>
            <button
              type="button"
              aria-pressed={sortMode === "latest"}
              onClick={() => onChangeSortMode("latest")}
            >
              {t("Latest")}
            </button>
            <button
              type="button"
              aria-pressed={sortMode === "priority"}
              onClick={() => onChangeSortMode("priority")}
            >
              {t("Priority")}
            </button>
          </div>
        </div>

        <div className="nws-rail-section">
          <span className="nws-rail-label">{t("Category")}</span>
          <div className="f-chip-group" role="group" aria-label={t("Category")}>
            {NEWS_CATEGORIES.map((c) => (
              <button
                key={c.id || "all"}
                type="button"
                className={`nws-chip ${category === c.id ? "is-selected" : ""}`}
                aria-pressed={category === c.id}
                onClick={() => onChangeCategory(c.id)}
              >
                {t(c.label)}
              </button>
            ))}
          </div>
        </div>

        <div className="nws-rail-section">
          <span className="nws-rail-label">{t("Regions")}</span>
          <div className="f-chip-group" role="group" aria-label={t("Regions")}>
            {NEWS_REGIONS.map((r) => {
              const count =
                r.id === "" ? rawEventsCount : (regionCounts?.[r.id] ?? 0);
              return (
                <button
                  key={r.id || "all-regions"}
                  type="button"
                  className={`nws-chip ${region === r.id ? "is-selected" : ""}`}
                  aria-pressed={region === r.id}
                  onClick={() => onChangeRegion(r.id)}
                >
                  <span>{r.id === "" ? t(r.label) : r.label}</span>
                  {count > 0 && (
                    <span className="nws-pill-count f-mono">{count}</span>
                  )}
                </button>
              );
            })}
          </div>
        </div>
      </div>
    </aside>
  );
}
