import { useMemo, useRef, useState } from "react";
import { safeHttpsHref } from "../../agents-v2";
import {
  CandlestickChart,
  ExternalLink,
  Globe2,
  MessageSquare,
  RotateCcw,
  ShieldCheck,
  Zap,
} from "../../icons";
import {
  formatCatalystLabel,
  formatProbPct,
  formatRelativeTime,
  type CorrelatedCluster,
  type IntelEvent,
  type IntelMapSummary,
  type MatchedPredictionMarket,
  type PredictionMarket,
} from "../../news";
import {
  computeChokepointStatuses,
  corridorToPath,
  MAP_HEIGHT,
  MAP_REGIONS,
  MAP_WIDTH,
  MARITIME_CORRIDORS,
  projectLatLon,
  type ChokepointStatus,
} from "./world-map-geo";
import { WORLD_COUNTRIES } from "./world-map-countries";

export type MapLayerKey =
  "events" | "clusters" | "chokepoints" | "conflict" | "energy" | "seismic";

type Selection =
  | { kind: "event"; event: IntelEvent }
  | { kind: "cluster"; cluster: CorrelatedCluster }
  | { kind: "chokepoint"; status: ChokepointStatus }
  | null;

export interface NewsSituationMapProps {
  t: (key: string) => string;
  compact?: boolean;
  mapSummary: IntelMapSummary | null;
  events: IntelEvent[];
  predictions: PredictionMarket[];
  onOpenTickerChart: (symbol: string, sentiment?: string) => void;
  onTradeMarket: (market: PredictionMarket) => void;
  onAskAgent: (ev: IntelEvent) => void;
  onCreateAlertFromEvent: (ev: IntelEvent) => void;
  onSelectWireEvent: (eventId: string) => void;
}

function eventMarkerTone(ev: IntelEvent): "danger" | "warn" | "accent" | "ok" {
  if (
    ev.category === "conflict" ||
    ev.catalyst === "exploit" ||
    ev.urgency >= 0.78
  ) {
    return "danger";
  }
  if (
    ev.category === "energy" ||
    ev.category === "seismic" ||
    ev.urgency >= 0.55
  ) {
    return "warn";
  }
  if (ev.category === "crypto" || ev.sentiment === "bullish") {
    return "ok";
  }
  return "accent";
}

function quickMatchLocalMarkets(
  keywords: string[],
  tickers: string[],
  markets: PredictionMarket[],
): MatchedPredictionMarket[] {
  const poly = markets.filter((m) => m.venue.toLowerCase() === "polymarket");
  if (poly.length === 0) return [];
  const kws = keywords.map((k) => k.toLowerCase()).filter((k) => k.length >= 3);
  const tks = tickers.map((tk) => tk.toUpperCase());
  const scored: MatchedPredictionMarket[] = [];
  for (const m of poly) {
    const q = `${m.question} ${m.slug}`.toLowerCase();
    let score = 0;
    const reasons: string[] = [];
    for (const tk of tks) {
      if (q.includes(tk.toLowerCase())) {
        score += 3;
        reasons.push(tk);
      }
    }
    for (const kw of kws) {
      if (q.includes(kw)) {
        score += 2;
        if (reasons.length < 3) reasons.push(kw);
      }
    }
    if (score >= 2) {
      scored.push({ ...m, matchScore: score, matchReasons: reasons });
    }
  }
  scored.sort(
    (a, b) => b.matchScore - a.matchScore || b.volume24h - a.volume24h,
  );
  return scored.slice(0, 3);
}

export function NewsSituationMap({
  t,
  compact = false,
  mapSummary,
  events,
  predictions,
  onOpenTickerChart,
  onTradeMarket,
  onAskAgent,
  onCreateAlertFromEvent,
  onSelectWireEvent,
}: NewsSituationMapProps) {
  const [regionId, setRegionId] = useState("global");
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState<[number, number]>([0, 0]);
  const [dragging, setDragging] = useState(false);
  const dragOriginRef = useRef<{
    x: number;
    y: number;
    px: number;
    py: number;
  } | null>(null);
  const [selection, setSelection] = useState<Selection>(null);
  const [hoveredLabel, setHoveredLabel] = useState<string>("");
  const [layers, setLayers] = useState<Record<MapLayerKey, boolean>>({
    events: true,
    clusters: true,
    chokepoints: true,
    conflict: true,
    energy: true,
    seismic: true,
  });

  const clusters = mapSummary?.clusters ?? [];

  const geoEvents = useMemo(() => {
    return events.filter((ev) => {
      if (ev.lat === 0 && ev.lon === 0) return false;
      if (ev.category === "conflict" && !layers.conflict) return false;
      if (ev.category === "energy" && !layers.energy) return false;
      if (ev.category === "seismic" && !layers.seismic) return false;
      return true;
    });
  }, [events, layers.conflict, layers.energy, layers.seismic]);

  const chokepointStatuses = useMemo(
    () => computeChokepointStatuses(events, clusters),
    [events, clusters],
  );

  const elevatedChokepointCount = useMemo(
    () => chokepointStatuses.filter((c) => c.level !== "normal").length,
    [chokepointStatuses],
  );

  const regionPreset =
    MAP_REGIONS.find((r) => r.id === regionId) ?? MAP_REGIONS[0];

  const stageRef = useRef<HTMLDivElement | null>(null);
  const countryHeat = useMemo(() => {
    const map = new Map<string, { count: number; maxUrgency: number }>();
    for (const ev of geoEvents) {
      const cc = (ev.countryCode || "").trim().toUpperCase();
      if (!cc) continue;
      const cur = map.get(cc) ?? { count: 0, maxUrgency: 0 };
      cur.count += 1;
      if (ev.urgency > cur.maxUrgency) cur.maxUrgency = ev.urgency;
      map.set(cc, cur);
    }
    return map;
  }, [geoEvents]);

  const computedViewBox = useMemo(() => {
    const [bx, by, bw, bh] = regionPreset.viewBox;
    const w = bw / zoom;
    const h = bh / zoom;
    const cx = bx + bw / 2 + pan[0];
    const cy = by + bh / 2 + pan[1];
    const vx = Math.max(-120, Math.min(MAP_WIDTH - w + 120, cx - w / 2));
    const vy = Math.max(-50, Math.min(MAP_HEIGHT - h + 50, cy - h / 2));
    return `${vx.toFixed(1)} ${vy.toFixed(1)} ${w.toFixed(1)} ${h.toFixed(1)}`;
  }, [regionPreset, zoom, pan]);

  function selectRegion(id: string) {
    setRegionId(id);
    setZoom(1);
    setPan([0, 0]);
  }

  function focusLatLon(lat: number, lon: number, targetZoom = 2.2) {
    const [x, y] = projectLatLon(lat, lon);
    const [bx, by, bw, bh] = MAP_REGIONS[0].viewBox;
    setRegionId("global");
    setZoom(targetZoom);
    setPan([x - (bx + bw / 2), y - (by + bh / 2)]);
  }

  function toggleLayer(key: MapLayerKey) {
    setLayers((prev) => ({ ...prev, [key]: !prev[key] }));
  }

  const selectionMarkets = useMemo(() => {
    if (!selection) return [];
    if (selection.kind === "chokepoint") {
      return quickMatchLocalMarkets(
        selection.status.point.keywords,
        selection.status.point.tickers,
        predictions,
      );
    }
    if (selection.kind === "cluster") {
      return quickMatchLocalMarkets(
        selection.cluster.topic.split(/\s+/),
        selection.cluster.tickers ?? [],
        predictions,
      );
    }
    return quickMatchLocalMarkets(
      selection.event.title.split(/\s+/),
      selection.event.tickers ?? [],
      predictions,
    );
  }, [selection, predictions]);

  const clusterEvents = useMemo(() => {
    if (selection?.kind !== "cluster") return [];
    const idSet = new Set(selection.cluster.eventIds);
    return events.filter((ev) => idSet.has(ev.id)).slice(0, 8);
  }, [selection, events]);

  const corridorPaths = useMemo(
    () => MARITIME_CORRIDORS.map((c) => corridorToPath(c)),
    [],
  );

  return (
    <div className="nws-map-view" data-testid="news-situation-map">
      <div className="f-panel nws-map-hud">
        <div className="nws-map-hud-group">
          {!compact && (
            <span className="nws-map-hud-title">
              <Globe2 size={13} aria-hidden="true" />
              <span>{t("Situation Map")}</span>
            </span>
          )}
          <div className="f-seg" role="group" aria-label={t("Region")}>
            {MAP_REGIONS.map((r) => (
              <button
                key={r.id}
                type="button"
                aria-pressed={regionId === r.id}
                data-testid={`map-region-${r.id}`}
                onClick={() => selectRegion(r.id)}
              >
                {r.id === "global" ? t("Global") : r.label}
              </button>
            ))}
          </div>
        </div>

        <div className="nws-map-hud-group">
          {(
            [
              ["events", "Events"],
              ["clusters", "Clusters"],
              ["chokepoints", "Chokepoints"],
              ["conflict", "Conflict"],
              ["energy", "Energy"],
              ["seismic", "Seismic"],
            ] as const
          ).map(([key, label]) => (
            <button
              key={key}
              type="button"
              className={`nws-layer-pill ${layers[key] ? "is-on" : ""}`}
              aria-pressed={layers[key]}
              data-testid={`map-layer-${key}`}
              onClick={() => toggleLayer(key)}
            >
              {t(label)}
            </button>
          ))}
          <div className="nws-map-zoom">
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Zoom in")}
              onClick={() =>
                setZoom((z) => Math.min(5, +(z * 1.35).toFixed(2)))
              }
            >
              +
            </button>
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Zoom out")}
              onClick={() =>
                setZoom((z) => Math.max(1, +(z / 1.35).toFixed(2)))
              }
            >
              −
            </button>
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Reset view")}
              onClick={() => selectRegion("global")}
            >
              <RotateCcw size={12} aria-hidden="true" />
            </button>
          </div>
        </div>
      </div>

      <div className={`nws-map-grid ${compact ? "is-compact" : ""}`}>
        <div
          ref={stageRef}
          className={`f-panel nws-map-stage ${dragging ? "is-dragging" : ""}`}
          onDragStart={(e) => e.preventDefault()}
          onWheel={(e) => {
            if (!e.ctrlKey && !e.metaKey && zoom === 1 && e.deltaY > 0) return;
            e.preventDefault();
            const factor = e.deltaY < 0 ? 1.18 : 0.85;
            setZoom((z) => Math.max(1, Math.min(5, +(z * factor).toFixed(2))));
          }}
          onPointerDown={(e) => {
            if ((e.target as HTMLElement).closest("[data-map-interactive]")) {
              return;
            }
            e.stopPropagation();
            try {
              e.currentTarget.setPointerCapture(e.pointerId);
            } catch {}
            setDragging(true);
            dragOriginRef.current = {
              x: e.clientX,
              y: e.clientY,
              px: pan[0],
              py: pan[1],
            };
          }}
          onPointerMove={(e) => {
            if (!dragging || !dragOriginRef.current) return;
            const rect = stageRef.current?.getBoundingClientRect();
            const [, , bw, bh] = regionPreset.viewBox;
            const scaleX =
              rect && rect.width > 0 ? bw / zoom / rect.width : 1 / zoom;
            const scaleY =
              rect && rect.height > 0 ? bh / zoom / rect.height : 1 / zoom;
            const dx = (e.clientX - dragOriginRef.current.x) * scaleX;
            const dy = (e.clientY - dragOriginRef.current.y) * scaleY;
            setPan([
              dragOriginRef.current.px - dx,
              dragOriginRef.current.py - dy,
            ]);
          }}
          onPointerUp={(e) => {
            try {
              e.currentTarget.releasePointerCapture(e.pointerId);
            } catch {}
            setDragging(false);
            dragOriginRef.current = null;
          }}
          onPointerCancel={() => {
            setDragging(false);
            dragOriginRef.current = null;
          }}
        >
          <div className="nws-map-telemetry f-mono">
            <span>{`${geoEvents.length} ${t("Geo signals")}`}</span>
            <span>{`${clusters.length} ${t("Clusters")}`}</span>
            <span
              className={elevatedChokepointCount > 0 ? "nws-stat-warn" : ""}
            >
              {`${elevatedChokepointCount}/6 ${t("Chokepoints elevated")}`}
            </span>
            {hoveredLabel && (
              <span className="nws-map-hover-label">{hoveredLabel}</span>
            )}
          </div>

          <svg
            className="nws-map-svg"
            viewBox={computedViewBox}
            role="img"
            aria-label={t("Global Situation Map")}
          >
            {/* Tactical lat/lon graticule */}
            <g className="nws-map-graticule" aria-hidden="true">
              {[-60, -30, 0, 30, 60].map((lat) => {
                const [, y] = projectLatLon(lat, 0);
                return (
                  <line
                    key={`lat-${lat}`}
                    x1={0}
                    y1={y}
                    x2={MAP_WIDTH}
                    y2={y}
                    className={lat === 0 ? "is-equator" : ""}
                  />
                );
              })}
              {[-120, -60, 0, 60, 120].map((lon) => {
                const [x] = projectLatLon(0, lon);
                return (
                  <line
                    key={`lon-${lon}`}
                    x1={x}
                    y1={0}
                    x2={x}
                    y2={MAP_HEIGHT}
                  />
                );
              })}
            </g>

            {/* Natural Earth 110m real world country boundaries + live event heat shading */}
            <g className="nws-map-land">
              {WORLD_COUNTRIES.map((country) => {
                const heat = countryHeat.get(country.code);
                const heatCls = !heat
                  ? ""
                  : heat.maxUrgency >= 0.72 || heat.count >= 5
                    ? "is-heat-high"
                    : heat.maxUrgency >= 0.5 || heat.count >= 2
                      ? "is-heat-med"
                      : "is-heat-low";
                return (
                  <path
                    key={`${country.code}-${country.name}`}
                    d={country.d}
                    className={`nws-map-country ${heatCls}`}
                    onMouseEnter={() =>
                      setHoveredLabel(
                        heat ? `${country.name} · ${heat.count}` : country.name,
                      )
                    }
                    onMouseLeave={() => setHoveredLabel("")}
                  />
                );
              })}
            </g>

            {/* Maritime sea lanes */}
            {layers.chokepoints && (
              <g className="nws-map-corridors" aria-hidden="true">
                {corridorPaths.map((d, i) => (
                  <path key={i} d={d} />
                ))}
              </g>
            )}

            {/* Pulsing crisis clusters */}
            {layers.clusters &&
              clusters.map((cl) => {
                if (cl.lat === 0 && cl.lon === 0) return null;
                const [cx, cy] = projectLatLon(cl.lat, cl.lon);
                const r =
                  Math.min(20, 8 + cl.eventCount * 2.2) / Math.sqrt(zoom);
                const selected =
                  selection?.kind === "cluster" &&
                  selection.cluster.id === cl.id;
                return (
                  <g
                    key={cl.id}
                    data-map-interactive="1"
                    className={`nws-map-cluster ${cl.avgUrgency >= 0.7 ? "is-high" : ""} ${selected ? "is-selected" : ""}`}
                    onClick={() =>
                      setSelection({ kind: "cluster", cluster: cl })
                    }
                    onMouseEnter={() =>
                      setHoveredLabel(
                        `${cl.topic} (${cl.eventCount} · ${Math.round(cl.avgUrgency * 100)}%)`,
                      )
                    }
                    onMouseLeave={() => setHoveredLabel("")}
                  >
                    <circle
                      cx={cx}
                      cy={cy}
                      r={r * 1.45}
                      className="nws-map-pulse-ring"
                    />
                    <circle
                      cx={cx}
                      cy={cy}
                      r={r}
                      className="nws-map-cluster-core"
                    />
                  </g>
                );
              })}

            {/* Geo-pinned events */}
            {layers.events &&
              geoEvents.slice(0, 140).map((ev) => {
                const [cx, cy] = projectLatLon(ev.lat, ev.lon);
                const tone = eventMarkerTone(ev);
                const radius =
                  (ev.urgency >= 0.75 ? 4.4 : ev.urgency >= 0.5 ? 3.5 : 2.7) /
                  Math.sqrt(zoom);
                const selected =
                  selection?.kind === "event" && selection.event.id === ev.id;
                return (
                  <circle
                    key={ev.id}
                    data-map-interactive="1"
                    cx={cx}
                    cy={cy}
                    r={selected ? radius * 1.45 : radius}
                    className={`nws-map-pin is-${tone} ${selected ? "is-selected" : ""}`}
                    onClick={() => {
                      setSelection({ kind: "event", event: ev });
                      if (compact) onSelectWireEvent(ev.id);
                    }}
                    onMouseEnter={() => setHoveredLabel(ev.title.slice(0, 88))}
                    onMouseLeave={() => setHoveredLabel("")}
                  />
                );
              })}

            {/* Strategic maritime chokepoints */}
            {layers.chokepoints &&
              chokepointStatuses.map((st) => {
                const [cx, cy] = projectLatLon(st.point.lat, st.point.lon);
                const sz = 5.5 / Math.sqrt(zoom);
                const selected =
                  selection?.kind === "chokepoint" &&
                  selection.status.point.id === st.point.id;
                return (
                  <g
                    key={st.point.id}
                    data-map-interactive="1"
                    data-testid={`map-chokepoint-${st.point.id}`}
                    className={`nws-map-choke is-${st.level} ${selected ? "is-selected" : ""}`}
                    transform={`translate(${cx},${cy})`}
                    onClick={() =>
                      setSelection({ kind: "chokepoint", status: st })
                    }
                    onMouseEnter={() =>
                      setHoveredLabel(
                        `${st.point.name} · ${st.level.toUpperCase()} (${st.nearbyEvents.length})`,
                      )
                    }
                    onMouseLeave={() => setHoveredLabel("")}
                  >
                    {st.level === "critical" && (
                      <circle r={sz * 2.2} className="nws-map-pulse-ring" />
                    )}
                    <polygon
                      points={`0,${-sz} ${sz},0 0,${sz} ${-sz},0`}
                      className="nws-map-choke-diamond"
                    />
                    <text
                      x={sz + 3}
                      y={3 / Math.sqrt(zoom)}
                      className="nws-map-choke-label"
                      style={{ fontSize: `${8.5 / Math.sqrt(zoom)}px` }}
                    >
                      {st.point.shortName}
                    </text>
                  </g>
                );
              })}
          </svg>
          {compact && (
            <div className="nws-map-choke-strip">
              {chokepointStatuses.map((st) => {
                const isSel =
                  selection?.kind === "chokepoint" &&
                  selection.status.point.id === st.point.id;
                return (
                  <button
                    key={st.point.id}
                    type="button"
                    className={`nws-choke-chip f-mono is-${st.level} ${isSel ? "is-selected" : ""}`}
                    onClick={() => {
                      setSelection({ kind: "chokepoint", status: st });
                      focusLatLon(st.point.lat, st.point.lon, 2.4);
                    }}
                  >
                    <span>{st.point.shortName}</span>
                    {st.nearbyEvents.length > 0 && (
                      <span>{st.nearbyEvents.length}</span>
                    )}
                  </button>
                );
              })}
              {selection?.kind === "chokepoint" && (
                <div className="nws-map-choke-inline">
                  {selection.status.point.tickers.slice(0, 3).map((tk) => (
                    <button
                      key={tk}
                      type="button"
                      className="nws-ticker-chip f-mono"
                      onClick={() => onOpenTickerChart(tk)}
                    >
                      <CandlestickChart size={10} aria-hidden="true" />
                      <span>{tk}</span>
                    </button>
                  ))}
                  {selectionMarkets[0] && (
                    <button
                      type="button"
                      className="wt-btn-soft nws-poly-trade-btn"
                      onClick={() => onTradeMarket(selectionMarkets[0])}
                    >
                      {`YES ${formatProbPct(selectionMarkets[0].yesProb)} · ${t("Trade")}`}
                    </button>
                  )}
                </div>
              )}
            </div>
          )}
        </div>

        {!compact && (
          <aside
            className="f-panel nws-map-dossier"
            data-testid="map-tactical-dossier"
            aria-label={t("Tactical Dossier")}
          >
            {selection?.kind === "chokepoint" ? (
              <div className="nws-dossier-body">
                <div className="nws-dossier-head">
                  <div>
                    <span className="nws-related-label">
                      {t("Maritime Chokepoint")}
                    </span>
                    <h3>{selection.status.point.name}</h3>
                  </div>
                  <span
                    className={`f-pill f-mono ${selection.status.level === "critical" ? "is-danger" : selection.status.level === "elevated" ? "is-warn" : ""}`}
                  >
                    {selection.status.level.toUpperCase()}
                  </span>
                </div>
                <p className="nws-reader-summary">
                  {selection.status.point.note}
                </p>
                <div className="f-chip-group">
                  {selection.status.point.tickers.map((tk) => (
                    <button
                      key={tk}
                      type="button"
                      className="nws-ticker-chip f-mono"
                      onClick={() => onOpenTickerChart(tk)}
                    >
                      <CandlestickChart size={11} aria-hidden="true" />
                      <span>{tk}</span>
                    </button>
                  ))}
                </div>
                {selectionMarkets.length > 0 && (
                  <div className="nws-related-markets">
                    <span className="nws-related-label">
                      {t("Related Polymarket")}
                    </span>
                    {selectionMarkets.map((mkt) => (
                      <div key={mkt.id} className="nws-related-row">
                        <span className="nws-related-q">{mkt.question}</span>
                        <span className="f-pill f-mono">
                          {formatProbPct(mkt.yesProb)}
                        </span>
                        <button
                          type="button"
                          className="wt-btn-soft nws-poly-trade-btn"
                          onClick={() => onTradeMarket(mkt)}
                        >
                          {t("Trade")}
                        </button>
                      </div>
                    ))}
                  </div>
                )}
                <div className="nws-dossier-list">
                  <span className="nws-related-label">
                    {`${t("Nearby signals")} (${selection.status.nearbyEvents.length})`}
                  </span>
                  {selection.status.nearbyEvents.length === 0 ? (
                    <p className="nws-empty-inline">
                      {t("No active alerts near this chokepoint.")}
                    </p>
                  ) : (
                    selection.status.nearbyEvents.map((ev) => (
                      <button
                        key={ev.id}
                        type="button"
                        className="nws-dossier-item"
                        onClick={() => {
                          setSelection({ kind: "event", event: ev });
                          if (compact) onSelectWireEvent(ev.id);
                        }}
                      >
                        <span className="nws-dossier-item-title">
                          {ev.title}
                        </span>
                        <span className="nws-age f-mono">
                          {formatRelativeTime(ev.publishedAt)}
                        </span>
                      </button>
                    ))
                  )}
                </div>
              </div>
            ) : selection?.kind === "cluster" ? (
              <div className="nws-dossier-body">
                <div className="nws-dossier-head">
                  <div>
                    <span className="nws-related-label">
                      {t("Crisis Cluster")}
                    </span>
                    <h3>{selection.cluster.topic}</h3>
                  </div>
                  <span className="f-pill is-warn f-mono">
                    {`${selection.cluster.eventCount} ${t("signals")}`}
                  </span>
                </div>
                <div className="nws-reader-badges f-mono">
                  <span className="f-pill">
                    {selection.cluster.region.toUpperCase()}
                  </span>
                  <span className="f-pill">
                    {`${t("Urgency")} ${Math.round(selection.cluster.avgUrgency * 100)}%`}
                  </span>
                  <span className="f-pill">
                    {`${selection.cluster.sources.length} ${t("wires")}`}
                  </span>
                </div>
                {(selection.cluster.tickers?.length ?? 0) > 0 && (
                  <div className="f-chip-group">
                    {selection.cluster.tickers!.map((tk) => (
                      <button
                        key={tk}
                        type="button"
                        className="nws-ticker-chip f-mono"
                        onClick={() =>
                          onOpenTickerChart(tk, selection.cluster.sentiment)
                        }
                      >
                        <CandlestickChart size={11} aria-hidden="true" />
                        <span>{tk}</span>
                      </button>
                    ))}
                  </div>
                )}
                {selectionMarkets.length > 0 && (
                  <div className="nws-related-markets">
                    <span className="nws-related-label">
                      {t("Related Polymarket")}
                    </span>
                    {selectionMarkets.map((mkt) => (
                      <div key={mkt.id} className="nws-related-row">
                        <span className="nws-related-q">{mkt.question}</span>
                        <span className="f-pill f-mono">
                          {formatProbPct(mkt.yesProb)}
                        </span>
                        <button
                          type="button"
                          className="wt-btn-soft nws-poly-trade-btn"
                          onClick={() => onTradeMarket(mkt)}
                        >
                          {t("Trade")}
                        </button>
                      </div>
                    ))}
                  </div>
                )}
                <div className="nws-dossier-list">
                  {clusterEvents.map((ev) => (
                    <button
                      key={ev.id}
                      type="button"
                      className="nws-dossier-item"
                      onClick={() => {
                        setSelection({ kind: "event", event: ev });
                        if (compact) onSelectWireEvent(ev.id);
                      }}
                    >
                      <span className="nws-dossier-item-title">{ev.title}</span>
                      <span className="nws-age f-mono">{ev.sourceName}</span>
                    </button>
                  ))}
                </div>
              </div>
            ) : selection?.kind === "event" ? (
              <div className="nws-dossier-body">
                <div className="nws-reader-meta">
                  <span className="nws-reader-source">
                    {selection.event.verified && (
                      <ShieldCheck size={13} aria-hidden="true" />
                    )}
                    <span>{selection.event.sourceName}</span>
                  </span>
                  <span className="nws-age f-mono">
                    {formatRelativeTime(selection.event.publishedAt)}
                  </span>
                </div>
                <h3 className="nws-dossier-title">{selection.event.title}</h3>
                <div className="nws-reader-badges f-mono">
                  <span className="f-pill">
                    {selection.event.region.toUpperCase()}
                  </span>
                  {selection.event.catalyst &&
                    selection.event.catalyst !== "general" && (
                      <span className="f-pill">
                        {formatCatalystLabel(selection.event.catalyst)}
                      </span>
                    )}
                  <span className="f-pill">
                    {`${t("Urgency")} ${Math.round(selection.event.urgency * 100)}%`}
                  </span>
                </div>
                {selection.event.summary && (
                  <p className="nws-reader-summary">
                    {selection.event.summary}
                  </p>
                )}
                {(selection.event.tickers?.length ?? 0) > 0 && (
                  <div className="f-chip-group">
                    {selection.event.tickers!.map((tk) => (
                      <button
                        key={tk}
                        type="button"
                        className="nws-ticker-chip f-mono"
                        onClick={() =>
                          onOpenTickerChart(tk, selection.event.sentiment)
                        }
                      >
                        <CandlestickChart size={11} aria-hidden="true" />
                        <span>{tk}</span>
                      </button>
                    ))}
                  </div>
                )}
                {selectionMarkets.length > 0 && (
                  <div className="nws-related-markets">
                    <span className="nws-related-label">
                      {t("Related Polymarket")}
                    </span>
                    {selectionMarkets.map((mkt) => (
                      <div key={mkt.id} className="nws-related-row">
                        <span className="nws-related-q">{mkt.question}</span>
                        <span className="f-pill f-mono">
                          {formatProbPct(mkt.yesProb)}
                        </span>
                        <button
                          type="button"
                          className="wt-btn-soft nws-poly-trade-btn"
                          onClick={() => onTradeMarket(mkt)}
                        >
                          {t("Trade")}
                        </button>
                      </div>
                    ))}
                  </div>
                )}
                <div className="nws-reader-actions">
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    onClick={() => onAskAgent(selection.event)}
                  >
                    <MessageSquare size={12} aria-hidden="true" />
                    <span>{t("Ask in Chat")}</span>
                  </button>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => onCreateAlertFromEvent(selection.event)}
                  >
                    <Zap size={12} aria-hidden="true" />
                    <span>{t("Create Task")}</span>
                  </button>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => onSelectWireEvent(selection.event.id)}
                  >
                    <span>{t("Open in Wire")}</span>
                  </button>
                  {safeHttpsHref(selection.event.url) && (
                    <a
                      href={safeHttpsHref(selection.event.url)}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="f-icon-btn"
                      title={t("Open source")}
                      aria-label={t("Open source")}
                    >
                      <ExternalLink size={12} aria-hidden="true" />
                    </a>
                  )}
                </div>
              </div>
            ) : (
              <div className="nws-dossier-body">
                <div className="nws-dossier-head">
                  <h3 className="nws-card-heading">
                    {t("Global Flashpoints")}
                  </h3>
                  <span className="f-mono nws-pill-count">
                    {chokepointStatuses.length}
                  </span>
                </div>
                <div className="nws-dossier-list">
                  <span className="nws-related-label">
                    {t("Strategic Chokepoints")}
                  </span>
                  {chokepointStatuses.map((st) => (
                    <button
                      key={st.point.id}
                      type="button"
                      className="nws-dossier-item"
                      onClick={() => {
                        setSelection({ kind: "chokepoint", status: st });
                        focusLatLon(st.point.lat, st.point.lon, 2.4);
                      }}
                    >
                      <span className="nws-dossier-item-title">
                        {st.point.name}
                      </span>
                      <span
                        className={`f-pill f-mono ${st.level === "critical" ? "is-danger" : st.level === "elevated" ? "is-warn" : ""}`}
                      >
                        {st.level === "normal"
                          ? "OK"
                          : `${st.level.toUpperCase()} · ${st.nearbyEvents.length}`}
                      </span>
                    </button>
                  ))}
                </div>
                {clusters.length > 0 && (
                  <div className="nws-dossier-list">
                    <span className="nws-related-label">
                      {t("Active Clusters")}
                    </span>
                    {clusters.slice(0, 6).map((cl) => (
                      <button
                        key={cl.id}
                        type="button"
                        className="nws-dossier-item"
                        onClick={() => {
                          setSelection({ kind: "cluster", cluster: cl });
                          if (cl.lat !== 0 || cl.lon !== 0) {
                            focusLatLon(cl.lat, cl.lon, 2.4);
                          }
                        }}
                      >
                        <span className="nws-dossier-item-title">
                          {cl.topic}
                        </span>
                        <span className="nws-age f-mono">
                          {`${cl.eventCount} · ${cl.region.toUpperCase()}`}
                        </span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}
          </aside>
        )}
      </div>
    </div>
  );
}
