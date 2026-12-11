import { Search, X } from "../../icons";
import { NEWS_CATEGORIES, NEWS_REGIONS } from "../../news";

export type TimeWindowHours = 1 | 6 | 24 | 72 | 168;
export type SortMode = "latest" | "priority";
export type DeskPreset =
  | "all"
  | "portfolio"
  | "macro"
  | "macro_sec"
  | "crypto"
  | "equities"
  | "geo"
  | "exploits";

export const DESK_PRESETS: readonly { id: DeskPreset; label: string }[] = [
  { id: "all", label: "All" },
  { id: "portfolio", label: "My Portfolio" },
  { id: "macro", label: "Macro" },
  { id: "macro_sec", label: "Macro & SEC" },
  { id: "crypto", label: "Crypto" },
  { id: "equities", label: "Equities" },
  { id: "geo", label: "Geo" },
  { id: "exploits", label: "Exploits" },
];

export interface NewsFilterRailProps {
  t: (key: string) => string;
  query: string;
  hours: TimeWindowHours;
  sortMode: SortMode;
  deskPreset: DeskPreset;
  categories: string[];
  region: string;
  catalyst: string;
  excludeNoise: boolean;
  rawEventsCount: number;
  regionCounts?: Record<string, number>;
  onChangeQuery: (value: string) => void;
  onClearQuery: () => void;
  onChangeHours: (value: TimeWindowHours) => void;
  onChangeSortMode: (value: SortMode) => void;
  onSelectDeskPreset: (preset: DeskPreset) => void;
  onToggleCategory: (categoryId: string) => void;
  onChangeRegion: (value: string) => void;
  onChangeCatalyst: (value: string) => void;
  onToggleExcludeNoise: (value: boolean) => void;
}

export function NewsFilterRail({
  t,
  query,
  hours,
  sortMode,
  deskPreset,
  categories,
  region,
  catalyst,
  excludeNoise,
  rawEventsCount,
  regionCounts,
  onChangeQuery,
  onClearQuery,
  onChangeHours,
  onChangeSortMode,
  onSelectDeskPreset,
  onToggleCategory,
  onChangeRegion,
  onChangeCatalyst,
  onToggleExcludeNoise,
}: NewsFilterRailProps) {
  return (
    <aside className="f-panel nws-left" aria-label={t("News filters")}>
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
          <span className="nws-rail-label">{t("Desk")}</span>
          <div
            className="f-chip-group"
            role="group"
            aria-label={t("Desk presets")}
          >
            {DESK_PRESETS.map((p) => (
              <button
                key={p.id}
                type="button"
                data-testid={`news-preset-${p.id}`}
                className={`nws-chip ${deskPreset === p.id ? "is-selected" : ""}`}
                aria-pressed={deskPreset === p.id}
                onClick={() => onSelectDeskPreset(p.id)}
              >
                {t(p.label)}
              </button>
            ))}
          </div>
        </div>

        <div className="nws-control-block">
          <span className="nws-rail-label">{t("Window")}</span>
          <div className="f-seg" role="group" aria-label={t("Time window")}>
            {(
              [
                [1, "1h"],
                [6, "6h"],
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
            {NEWS_CATEGORIES.map((c) => {
              const selected =
                c.id === ""
                  ? categories.length === 0
                  : categories.includes(c.id);
              return (
                <button
                  key={c.id || "all"}
                  type="button"
                  className={`nws-chip ${selected ? "is-selected" : ""}`}
                  aria-pressed={selected}
                  onClick={() => onToggleCategory(c.id)}
                >
                  {t(c.label)}
                </button>
              );
            })}
          </div>
        </div>

        <div className="nws-rail-section">
          <span className="nws-rail-label">{t("Catalyst")}</span>
          <div className="f-chip-group" role="group" aria-label={t("Catalyst")}>
            {(
              [
                ["", "All"],
                ["exploit", "Exploit"],
                ["central_bank", "Central Bank"],
                ["sec_8k", "SEC 8-K"],
                ["earnings", "Earnings"],
                ["listing", "Listing"],
                ["halt", "Halt"],
              ] as const
            ).map(([id, lbl]) => (
              <button
                key={id || "all-cat"}
                type="button"
                className={`nws-chip ${catalyst === id ? "is-selected" : ""}`}
                aria-pressed={catalyst === id}
                onClick={() => onChangeCatalyst(id)}
              >
                {t(lbl)}
              </button>
            ))}
          </div>
          <label className="nws-noise-toggle">
            <input
              type="checkbox"
              checked={excludeNoise}
              onChange={(e) => onToggleExcludeNoise(e.target.checked)}
            />
            <span>{t("Hide opinion & archive")}</span>
          </label>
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
