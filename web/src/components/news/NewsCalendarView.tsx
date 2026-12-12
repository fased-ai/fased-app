import { useEffect, useMemo, useState } from "react";
import {
  Calendar,
  ChevronLeft,
  ChevronRight,
  LayoutGrid,
  List,
  Maximize2,
  X,
  Zap,
} from "../../icons";
import {
  fetchEconomicCalendar,
  fetchMacroSeries,
  type EconomicCalendarEvent,
  type EconomicCalendarSnapshot,
  type MacroPoint,
  type MarketRequestClient,
} from "../../market-data";

export type CalendarViewMode = "grid" | "list";
export type CalendarImpactFilter = "all" | "high" | "medium" | "low";

const CAL_VIEW_STORAGE_KEY = "fased.news.calendar.view.v1";
const CAL_COMPACT_VIEW_STORAGE_KEY = "fased.news.calendar.compact.view.v1";

function readCalViewMode(compact: boolean): CalendarViewMode {
  try {
    const raw = localStorage.getItem(
      compact ? CAL_COMPACT_VIEW_STORAGE_KEY : CAL_VIEW_STORAGE_KEY,
    );
    if (compact) {
      return raw === "grid" ? "grid" : "list";
    }
    return raw === "list" ? "list" : "grid";
  } catch {
    return compact ? "list" : "grid";
  }
}

function writeCalViewMode(mode: CalendarViewMode, compact: boolean): void {
  try {
    localStorage.setItem(
      compact ? CAL_COMPACT_VIEW_STORAGE_KEY : CAL_VIEW_STORAGE_KEY,
      mode,
    );
  } catch {
    // ignore storage errors
  }
}

export interface CalendarDayBucket {
  dayKey: string; // YYYY-MM-DD (UTC)
  date: Date;
  isToday: boolean;
  isWeekend: boolean;
  events: EconomicCalendarEvent[];
}

export function utcDayKey(d: Date): string {
  const y = d.getUTCFullYear();
  const m = String(d.getUTCMonth() + 1).padStart(2, "0");
  const day = String(d.getUTCDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

export function startOfUTCWeekMonday(d: Date): Date {
  const base = new Date(
    Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()),
  );
  const dow = base.getUTCDay(); // 0=Sun..6=Sat
  const offset = dow === 0 ? -6 : 1 - dow;
  base.setUTCDate(base.getUTCDate() + offset);
  return base;
}

/**
 * Builds deterministic Mon..Sun calendar day buckets covering `weekCount` weeks
 * starting from `weekOffset` relative to the anchor week (the week containing the
 * earliest upcoming event or today).
 */
export function buildCalendarWeeks(
  events: readonly EconomicCalendarEvent[],
  weekOffset: number,
  weekCount: number,
  nowMs = Date.now(),
): CalendarDayBucket[][] {
  const today = new Date(nowMs);
  const todayKey = utcDayKey(today);

  // Anchor on current week (or earliest event's week if all events are in a future week).
  let anchorMonday = startOfUTCWeekMonday(today);
  const byDay = new Map<string, EconomicCalendarEvent[]>();
  for (const ev of events) {
    if (!ev.time) continue;
    const key = utcDayKey(new Date(ev.time * 1000));
    const list = byDay.get(key) ?? [];
    list.push(ev);
    byDay.set(key, list);
  }
  for (const list of byDay.values()) {
    list.sort((a, b) => a.time - b.time);
  }

  if (weekOffset === 0 && events.length > 0) {
    const startSec = Math.floor(anchorMonday.getTime() / 1000);
    const endSec = startSec + weekCount * 7 * 86400;
    const hasInWindow = events.some(
      (e) => e.time >= startSec && e.time < endSec,
    );
    if (!hasInWindow) {
      const sorted = [...events].sort((a, b) => a.time - b.time);
      anchorMonday = startOfUTCWeekMonday(new Date(sorted[0].time * 1000));
    }
  }

  const startMonday = new Date(anchorMonday.getTime());
  startMonday.setUTCDate(startMonday.getUTCDate() + weekOffset * 7);

  const weeks: CalendarDayBucket[][] = [];
  for (let w = 0; w < weekCount; w++) {
    const days: CalendarDayBucket[] = [];
    for (let d = 0; d < 7; d++) {
      const dt = new Date(startMonday.getTime());
      dt.setUTCDate(startMonday.getUTCDate() + w * 7 + d);
      const key = utcDayKey(dt);
      const dow = dt.getUTCDay();
      days.push({
        dayKey: key,
        date: dt,
        isToday: key === todayKey,
        isWeekend: dow === 0 || dow === 6,
        events: byDay.get(key) ?? [],
      });
    }
    weeks.push(days);
  }
  return weeks;
}

const FRED_KEY_SERIES: ReadonlyArray<{
  id: string;
  label: string;
  unit: string;
  decimals: number;
}> = [
  { id: "CPIAUCSL", label: "US CPI", unit: "", decimals: 1 },
  { id: "FEDFUNDS", label: "Fed Funds", unit: "%", decimals: 2 },
  { id: "DGS10", label: "US 10Y", unit: "%", decimals: 2 },
  { id: "UNRATE", label: "Unemployment", unit: "%", decimals: 1 },
  { id: "GDP", label: "US GDP", unit: "B", decimals: 0 },
];

function formatEventTimeShort(unixSec: number): string {
  if (!unixSec) return "";
  const d = new Date(unixSec * 1000);
  return d.toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function formatEventDateTime(unixSec: number): string {
  if (!unixSec) return "";
  const d = new Date(unixSec * 1000);
  return d.toLocaleString(undefined, {
    weekday: "short",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function formatDayHeading(d: Date): { weekday: string; dateNum: string } {
  return {
    weekday: d.toLocaleDateString(undefined, {
      weekday: "short",
      timeZone: "UTC",
    }),
    dateNum: d.toLocaleDateString(undefined, {
      month: "short",
      day: "numeric",
      timeZone: "UTC",
    }),
  };
}

function buildSparklinePath(points: readonly MacroPoint[]): string {
  if (points.length < 2) return "";
  const vals = points.map((p) => p.value);
  const minV = Math.min(...vals);
  const maxV = Math.max(...vals);
  const span = Math.max(1e-9, maxV - minV);
  return vals
    .map((v, i) => {
      const x = (i / (vals.length - 1)) * 56;
      const y = 18 - ((v - minV) / span) * 14;
      return `${i === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
}

export interface NewsCalendarViewProps {
  core: MarketRequestClient;
  t: (key: string) => string;
  compact?: boolean;
  hideCompactToolbar?: boolean;
  viewModeOverride?: CalendarViewMode;
  onViewModeChange?: (mode: CalendarViewMode) => void;
  impactOverride?: CalendarImpactFilter;
  onImpactChange?: (impact: CalendarImpactFilter) => void;
  calendarOverride?: EconomicCalendarSnapshot | null;
  onCreateMacroBlackout: (ev?: EconomicCalendarEvent) => void;
  onOpenFullCalendar?: () => void;
}

export function NewsCalendarView({
  core,
  t,
  compact = false,
  hideCompactToolbar = false,
  viewModeOverride,
  onViewModeChange,
  impactOverride,
  onImpactChange,
  calendarOverride,
  onCreateMacroBlackout,
  onOpenFullCalendar,
}: NewsCalendarViewProps) {
  const [localViewMode, setLocalViewMode] = useState<CalendarViewMode>(() =>
    readCalViewMode(compact),
  );
  const viewMode = viewModeOverride ?? localViewMode;
  const [localImpact, setLocalImpact] = useState<CalendarImpactFilter>("all");
  const impact = impactOverride ?? localImpact;
  const setImpact = (next: CalendarImpactFilter) => {
    setLocalImpact(next);
    onImpactChange?.(next);
  };
  const [category, setCategory] = useState("all");
  const [region, setRegion] = useState("all");
  const [weekOffset, setWeekOffset] = useState(0);
  const [selectedEventId, setSelectedEventId] = useState("");
  const [fetchedCal, setFetchedCal] = useState<EconomicCalendarSnapshot | null>(
    null,
  );
  const [fredMap, setFredMap] = useState<Record<string, MacroPoint[]>>({});
  const [loadingCal, setLoadingCal] = useState(false);

  const calendar = calendarOverride ?? fetchedCal;

  // Load calendar when no calendarOverride is supplied (both full #news/calendar
  // and standalone compact panes such as #trade Macro Calendar), plus FRED strip in full mode.
  useEffect(() => {
    if (core.mode !== "ready") return;
    if (compact && calendarOverride !== undefined) return;
    const ctrl = new AbortController();
    let active = true;
    setLoadingCal(true);
    const calPromise =
      calendarOverride !== undefined
        ? Promise.resolve(null)
        : fetchEconomicCalendar(core, compact ? 14 : 30, ctrl.signal).catch(
            () => null,
          );
    const fredPromises = compact
      ? []
      : FRED_KEY_SERIES.map((s) =>
          fetchMacroSeries(core, s.id, 12, ctrl.signal)
            .then((pts) => [s.id, pts] as const)
            .catch(() => [s.id, [] as MacroPoint[]] as const),
        );
    void Promise.all([calPromise, ...fredPromises]).then(
      ([calRes, ...seriesRes]) => {
        if (!active) return;
        if (calRes) setFetchedCal(calRes);
        if (!compact) {
          const nextFred: Record<string, MacroPoint[]> = {};
          for (const pair of seriesRes) {
            const [id, pts] = pair as readonly [string, MacroPoint[]];
            if (pts.length > 0) nextFred[id] = pts;
          }
          setFredMap(nextFred);
        }
        setLoadingCal(false);
      },
    );
    return () => {
      active = false;
      ctrl.abort();
    };
  }, [calendarOverride, compact, core]);

  function selectView(next: CalendarViewMode) {
    setLocalViewMode(next);
    writeCalViewMode(next, compact);
    onViewModeChange?.(next);
  }

  const allEvents = useMemo(() => calendar?.events ?? [], [calendar]);

  const categories = useMemo(() => {
    const set = new Set<string>();
    for (const ev of allEvents) {
      if (ev.category) set.add(ev.category);
    }
    return Array.from(set).sort();
  }, [allEvents]);

  const regions = useMemo(() => {
    const set = new Set<string>();
    for (const ev of allEvents) {
      const c = (ev.country || "").trim().toUpperCase();
      if (c) set.add(c);
    }
    return Array.from(set).sort();
  }, [allEvents]);

  const filteredEvents = useMemo(() => {
    return allEvents.filter((ev) => {
      if (impact !== "all" && ev.impact !== impact) return false;
      if (category !== "all" && ev.category !== category) return false;
      if (
        region !== "all" &&
        (ev.country || "").trim().toUpperCase() !== region
      ) {
        return false;
      }
      return true;
    });
  }, [allEvents, impact, category, region]);

  const nextHighImpact = useMemo(() => {
    const nowSec = Math.floor(Date.now() / 1000);
    const hit = allEvents.find(
      (ev) => ev.impact === "high" && ev.time >= nowSec,
    );
    if (!hit) return null;
    const diffMin = Math.max(1, Math.round((hit.time - nowSec) / 60));
    const countdown =
      diffMin < 60
        ? `${diffMin}m`
        : diffMin < 1440
          ? `${Math.floor(diffMin / 60)}h ${diffMin % 60}m`
          : `${Math.floor(diffMin / 1440)}d ${Math.floor((diffMin % 1440) / 60)}h`;
    return { label: hit.shortLabel || hit.title, countdown };
  }, [allEvents]);

  const weekCount = compact ? 1 : 2;
  const weeks = useMemo(
    () => buildCalendarWeeks(filteredEvents, weekOffset, weekCount),
    [filteredEvents, weekOffset, weekCount],
  );

  // Determine whether any weekend has events; if not, keep a crisp 5-column Mon–Fri grid.
  const includeWeekends = useMemo(
    () =>
      weeks.some((wk) => wk.some((d) => d.isWeekend && d.events.length > 0)),
    [weeks],
  );

  const visibleWeeks = useMemo(
    () =>
      includeWeekends
        ? weeks
        : weeks.map((wk) => wk.filter((d) => !d.isWeekend)),
    [weeks, includeWeekends],
  );

  const selectedEvent = useMemo(
    () => filteredEvents.find((e) => e.id === selectedEventId) ?? null,
    [filteredEvents, selectedEventId],
  );

  const listDays = useMemo(() => {
    const map = new Map<string, CalendarDayBucket>();
    const todayKey = utcDayKey(new Date());
    const sorted = [...filteredEvents].sort((a, b) => a.time - b.time);
    for (const ev of sorted) {
      if (!ev.time) continue;
      const dt = new Date(ev.time * 1000);
      const key = utcDayKey(dt);
      const bucket = map.get(key) ?? {
        dayKey: key,
        date: new Date(
          Date.UTC(dt.getUTCFullYear(), dt.getUTCMonth(), dt.getUTCDate()),
        ),
        isToday: key === todayKey,
        isWeekend: dt.getUTCDay() === 0 || dt.getUTCDay() === 6,
        events: [],
      };
      bucket.events.push(ev);
      map.set(key, bucket);
    }
    return Array.from(map.values());
  }, [filteredEvents]);

  const weekRangeLabel = useMemo(() => {
    const first = visibleWeeks[0]?.[0]?.date;
    const lastWeek = visibleWeeks[visibleWeeks.length - 1];
    const last = lastWeek?.[lastWeek.length - 1]?.date;
    if (!first || !last) return "";
    const fmt = (d: Date) =>
      d.toLocaleDateString(undefined, {
        month: "short",
        day: "numeric",
        timeZone: "UTC",
      });
    return `${fmt(first)} – ${fmt(last)}`;
  }, [visibleWeeks]);

  const nowSec = Math.floor(Date.now() / 1000) - 3600;

  return (
    <article
      className={`f-panel nws-cmd-card ${compact ? "nws-cal-compact" : "nws-cal-full"}`}
      data-testid={compact ? "terminal-panel-calendar" : "news-calendar-full"}
    >
      {!compact && Object.keys(fredMap).length > 0 && (
        <div
          className="nws-cal-fred-strip"
          data-testid="cal-fred-strip"
          aria-label={t("FRED Macro")}
        >
          {FRED_KEY_SERIES.map((series) => {
            const pts = fredMap[series.id] ?? [];
            if (pts.length === 0) return null;
            const latest = pts[pts.length - 1];
            const prev = pts.length > 1 ? pts[pts.length - 2] : null;
            const delta = prev ? latest.value - prev.value : 0;
            const sparkPath = buildSparklinePath(pts);
            return (
              <div
                key={series.id}
                className="nws-cal-fred-card"
                title={`${series.label} (${series.id}) · ${latest.date}`}
              >
                <div className="nws-cal-fred-top">
                  <span className="nws-cal-fred-lbl">{series.label}</span>
                  <span className="f-mono nws-cal-fred-date">
                    {latest.date.slice(0, 7)}
                  </span>
                </div>
                <div className="nws-cal-fred-bottom">
                  <div className="nws-cal-fred-nums f-mono">
                    <strong>
                      {`${latest.value.toFixed(series.decimals)}${series.unit}`}
                    </strong>
                    {prev && (
                      <span
                        className={
                          delta > 0
                            ? "is-bull"
                            : delta < 0
                              ? "is-bear"
                              : "nws-pill-count"
                        }
                      >
                        {`${delta >= 0 ? "+" : ""}${delta.toFixed(series.decimals)}${series.unit}`}
                      </span>
                    )}
                  </div>
                  {sparkPath && (
                    <svg
                      className="nws-cal-fred-spark"
                      viewBox="0 0 58 20"
                      aria-hidden="true"
                    >
                      <path d={sparkPath} fill="none" strokeWidth="1.5" />
                    </svg>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}

      {!(compact && hideCompactToolbar) && (
        <div className="nws-cmd-card-head nws-cal-toolbar">
          <div className="nws-cal-head-left">
            <div
              className="nws-reader-view-seg"
              role="group"
              aria-label={t("Calendar")}
            >
              <button
                type="button"
                data-testid={compact ? "cal-compact-grid" : "cal-view-grid"}
                aria-pressed={viewMode === "grid"}
                className={viewMode === "grid" ? "is-active" : ""}
                title={t("Grid")}
                onClick={() => selectView("grid")}
              >
                <LayoutGrid size={11} aria-hidden="true" />
                <span>{t("Grid")}</span>
              </button>
              <button
                type="button"
                data-testid={compact ? "cal-compact-list" : "cal-view-list"}
                aria-pressed={viewMode === "list"}
                className={viewMode === "list" ? "is-active" : ""}
                title={t("Agenda")}
                onClick={() => selectView("list")}
              >
                <List size={11} aria-hidden="true" />
                <span>{t("List")}</span>
              </button>
            </div>

            <div className="nws-cmd-pills-inline">
              {(
                [
                  ["all", "All"],
                  ["high", "High"],
                  ["medium", "Med"],
                  ["low", "Low"],
                ] as const
              ).map(([imp, lbl]) => (
                <button
                  key={imp}
                  type="button"
                  data-testid={
                    compact ? `cal-impact-${imp}` : `cal-full-impact-${imp}`
                  }
                  className={`nws-cat-pill ${impact === imp ? "is-active" : ""}`}
                  onClick={() => setImpact(imp)}
                >
                  {t(lbl)}
                </button>
              ))}
            </div>
          </div>

          <div className="nws-cal-controls">
            {viewMode === "grid" && (
              <div className="nws-cal-nav-group f-mono">
                <button
                  type="button"
                  className="f-icon-btn"
                  title={t("Previous")}
                  aria-label={t("Previous")}
                  onClick={() => setWeekOffset((w) => w - 1)}
                >
                  <ChevronLeft size={12} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="nws-cat-pill"
                  onClick={() => setWeekOffset(0)}
                >
                  {weekRangeLabel || t("Today")}
                </button>
                <button
                  type="button"
                  className="f-icon-btn"
                  title={t("Next")}
                  aria-label={t("Next")}
                  onClick={() => setWeekOffset((w) => w + 1)}
                >
                  <ChevronRight size={12} aria-hidden="true" />
                </button>
              </div>
            )}

            {categories.length > 1 && (
              <select
                className="nws-cmd-mini-select"
                data-testid={
                  compact ? "cal-category-select" : "cal-full-category-select"
                }
                aria-label={t("Category")}
                value={category}
                onChange={(e) => setCategory(e.target.value)}
              >
                <option value="all">{t("All")}</option>
                {categories.map((cat) => (
                  <option key={cat} value={cat}>
                    {cat}
                  </option>
                ))}
              </select>
            )}
            {regions.length > 1 && (
              <select
                className="nws-cmd-mini-select"
                data-testid={
                  compact ? "cal-region-select" : "cal-full-region-select"
                }
                aria-label={t("Region")}
                value={region}
                onChange={(e) => setRegion(e.target.value)}
              >
                <option value="all">{t("All")}</option>
                {regions.map((reg) => (
                  <option key={reg} value={reg}>
                    {reg}
                  </option>
                ))}
              </select>
            )}
            <button
              type="button"
              className="f-icon-btn"
              title={t("Macro Blackout")}
              aria-label={t("Macro Blackout")}
              onClick={() => onCreateMacroBlackout(selectedEvent ?? undefined)}
            >
              <Zap size={12} aria-hidden="true" />
            </button>
            {compact && onOpenFullCalendar && (
              <button
                type="button"
                className="f-icon-btn"
                title={t("Calendar")}
                aria-label={t("Calendar")}
                onClick={onOpenFullCalendar}
              >
                <Maximize2 size={11} aria-hidden="true" />
              </button>
            )}
          </div>
        </div>
      )}

      {nextHighImpact && (
        <div
          className="nws-cal-next f-mono"
          data-testid={compact ? "cal-next-high" : "cal-full-next-high"}
        >
          <Calendar size={11} aria-hidden="true" />
          <span>{`${nextHighImpact.label} · ${nextHighImpact.countdown}`}</span>
        </div>
      )}

      {selectedEvent && (
        <div className="nws-cal-detail-bar" data-testid="cal-event-detail">
          <div className="nws-cal-detail-main">
            <span
              className={`f-pill f-mono ${selectedEvent.impact === "high" ? "is-danger" : ""}`}
            >
              {selectedEvent.country || selectedEvent.impact.toUpperCase()}
            </span>
            <strong>{selectedEvent.title}</strong>
            <span className="f-mono nws-pill-count">
              {[
                formatEventDateTime(selectedEvent.time),
                selectedEvent.category,
                selectedEvent.forecast ? `Est ${selectedEvent.forecast}` : "",
                selectedEvent.previous ? `Prev ${selectedEvent.previous}` : "",
              ]
                .filter(Boolean)
                .join(" · ")}
            </span>
          </div>
          <div className="nws-cal-detail-actions">
            <button
              type="button"
              className="wt-btn-soft nws-cmd-mini-btn"
              onClick={() => onCreateMacroBlackout(selectedEvent)}
            >
              <Zap size={10} aria-hidden="true" />
              <span>{t("Macro Blackout")}</span>
            </button>
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Close")}
              onClick={() => setSelectedEventId("")}
            >
              <X size={11} aria-hidden="true" />
            </button>
          </div>
        </div>
      )}

      {loadingCal && allEvents.length === 0 ? (
        <p className="nws-empty-inline">{t("Loading…")}</p>
      ) : filteredEvents.length === 0 ? (
        <p className="nws-empty-inline">{t("No upcoming macro events")}</p>
      ) : viewMode === "grid" ? (
        <div
          className={`nws-cal-grid-wrap ${includeWeekends ? "is-7col" : "is-5col"}`}
          data-testid={compact ? "cal-compact-grid-view" : "cal-grid-view"}
        >
          {visibleWeeks.map((week, wIdx) => (
            <div key={`wk-${wIdx}`} className="nws-cal-week-row">
              {week.map((day) => {
                const { weekday, dateNum } = formatDayHeading(day.date);
                return (
                  <div
                    key={day.dayKey}
                    className={`nws-cal-day-cell ${day.isToday ? "is-today" : ""} ${day.events.length === 0 ? "is-empty" : ""}`}
                  >
                    <div className="nws-cal-day-head f-mono">
                      <span className="nws-cal-day-name">
                        <strong>{weekday}</strong>
                        <span>{dateNum}</span>
                      </span>
                      {day.isToday && (
                        <span className="nws-cal-today-dot">{t("Today")}</span>
                      )}
                      {day.events.length > 0 && (
                        <span className="nws-pill-count">
                          {day.events.length}
                        </span>
                      )}
                    </div>
                    <div className="nws-cal-day-events">
                      {day.events.length === 0 ? (
                        <span className="nws-cal-day-none">—</span>
                      ) : (
                        day.events.map((ev) => {
                          const isPast = ev.time > 0 && ev.time < nowSec;
                          const isSelected = selectedEventId === ev.id;
                          return (
                            <button
                              key={ev.id}
                              type="button"
                              className={`nws-cal-chip is-imp-${ev.impact || "low"} ${isPast ? "is-past" : ""} ${isSelected ? "is-selected" : ""}`}
                              title={`${ev.title}${ev.forecast ? ` · Est ${ev.forecast}` : ""}${ev.previous ? ` · Prev ${ev.previous}` : ""}`}
                              onClick={() =>
                                setSelectedEventId((prev) =>
                                  prev === ev.id ? "" : ev.id,
                                )
                              }
                            >
                              <span className="nws-cal-chip-meta f-mono">
                                <span>{formatEventTimeShort(ev.time)}</span>
                                <span>{ev.country || ""}</span>
                                {ev.forecast && (
                                  <span className="nws-cal-chip-est">
                                    {ev.forecast}
                                  </span>
                                )}
                              </span>
                              <span className="nws-cal-chip-title">
                                {ev.shortLabel || ev.title}
                              </span>
                            </button>
                          );
                        })
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          ))}
        </div>
      ) : (
        <div
          className="nws-cmd-cal-list"
          data-testid={compact ? "cal-compact-list-view" : "cal-list-view"}
        >
          {(() => {
            const tmr = new Date();
            tmr.setUTCDate(tmr.getUTCDate() + 1);
            const tomorrowKey = utcDayKey(tmr);
            return listDays.map((day) => {
              const { weekday, dateNum } = formatDayHeading(day.date);
              const isTomorrow = day.dayKey === tomorrowKey;
              return (
                <div key={day.dayKey} className="nws-cal-list-group">
                  <div className="nws-cal-list-day-hdr f-mono">
                    <strong>{`${weekday} · ${dateNum}`}</strong>
                    {day.isToday && (
                      <span className="nws-cal-today-dot">{t("Today")}</span>
                    )}
                    {!day.isToday && isTomorrow && (
                      <span className="nws-pill-count">{t("Tomorrow")}</span>
                    )}
                  </div>
                  {day.events.map((ev) => {
                    const isPast = ev.time > 0 && ev.time < nowSec;
                    const isSelected = selectedEventId === ev.id;
                    return (
                      <button
                        key={ev.id}
                        type="button"
                        className={`nws-cmd-cal-row is-imp-${ev.impact || "low"} ${isPast ? "is-past" : ""} ${isSelected ? "is-selected" : ""}`}
                        onClick={() =>
                          setSelectedEventId((prev) =>
                            prev === ev.id ? "" : ev.id,
                          )
                        }
                      >
                        <span
                          className={`nws-cal-imp-dot is-imp-${ev.impact || "low"}`}
                          title={ev.impact || "low"}
                          aria-hidden="true"
                        />
                        <span className="f-mono nws-cal-list-time">
                          {formatEventTimeShort(ev.time)}
                        </span>
                        <span className="f-mono nws-cal-ccy">
                          {ev.country || ev.impact.toUpperCase()}
                        </span>
                        <div className="nws-cmd-cal-info">
                          <strong>{ev.shortLabel || ev.title}</strong>
                          {(ev.forecast || ev.previous || !compact) && (
                            <span className="f-mono nws-pill-count">
                              {[
                                !compact ? ev.category : "",
                                ev.forecast ? `Est ${ev.forecast}` : "",
                                ev.previous ? `Prev ${ev.previous}` : "",
                              ]
                                .filter(Boolean)
                                .join(" · ")}
                            </span>
                          )}
                        </div>
                      </button>
                    );
                  })}
                </div>
              );
            });
          })()}
        </div>
      )}
    </article>
  );
}
