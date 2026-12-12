import { useEffect, useMemo, useRef, useState } from "react";
import { Activity } from "../../icons";
import type { Instrument } from "../../market-data";
import {
  baseTickerFromSymbol,
  formatSignedPct,
  type IntelEvent,
  type TapeTickerPulse,
} from "../../news";
import { cleanDisplayTicker } from "../../unified-markets";
import { AssetBadge } from "./NewsVisualAtoms";

export interface ScatterPoint {
  symbol: string;
  label: string;
  venue: string;
  velocity: number;
  reactionPct: number;
  toneScore: number;
  price?: number;
}

export interface LaidOutScatterPoint {
  point: ScatterPoint;
  x: number;
  y: number;
  r: number;
  labelX: number;
  labelY: number;
  labelAnchor: "start" | "middle" | "end";
  showLabel: boolean;
}

interface Box2D {
  x1: number;
  y1: number;
  x2: number;
  y2: number;
}

function boxesOverlap(a: Box2D, b: Box2D): boolean {
  return a.x1 < b.x2 && a.x2 > b.x1 && a.y1 < b.y2 && a.y2 > b.y1;
}

function circleOverlapsBox(
  cx: number,
  cy: number,
  r: number,
  b: Box2D,
): boolean {
  const nearestX = Math.max(b.x1, Math.min(cx, b.x2));
  const nearestY = Math.max(b.y1, Math.min(cy, b.y2));
  const dx = cx - nearestX;
  const dy = cy - nearestY;
  return dx * dx + dy * dy < (r + 1.5) * (r + 1.5);
}

/**
 * Deterministic log-scaled X & symlog Y scatter layout with 2D bubble separation
 * and collision-free label placement so high-velocity leaders (e.g. BTC) never crush
 * smaller assets into an unreadable left-side clump.
 */
export function layoutVelocityScatterPoints(
  points: readonly ScatterPoint[],
  dims = { W: 440, H: 196, padL: 38, padR: 26, padT: 18, padB: 22 },
): { items: LaidOutScatterPoint[]; maxVel: number; maxAbsY: number } {
  const { W, H, padL, padR, padT, padB } = dims;
  const innerW = W - padL - padR;
  const innerH = H - padT - padB;
  const midY = padT + innerH / 2;

  const maxVel = Math.max(4, ...points.map((p) => p.velocity));
  const maxAbsY = Math.max(4, ...points.map((p) => Math.abs(p.reactionPct)));
  const logMaxVel = Math.log1p(maxVel);
  const logMaxY = Math.log1p(maxAbsY);

  const nodes = points.map((pt, idx) => {
    const r = Math.min(11, Math.max(5.5, 4.5 + Math.log1p(pt.velocity) * 2.1));
    const normX =
      logMaxVel > 0 ? Math.log1p(Math.max(0, pt.velocity)) / logMaxVel : 0.5;
    const normY =
      logMaxY > 0
        ? (Math.sign(pt.reactionPct) * Math.log1p(Math.abs(pt.reactionPct))) /
          logMaxY
        : 0;
    const targetX = padL + 16 + normX * (innerW - 32);
    const targetY = midY - normY * (innerH / 2 - 14);
    // Tiny deterministic seed jitter prevents exact zero-vector ties.
    const seedAngle = (idx * 2.39996) % (Math.PI * 2);
    return {
      point: pt,
      r,
      targetX,
      targetY,
      x: targetX + Math.cos(seedAngle) * 0.5,
      y: targetY + Math.sin(seedAngle) * 0.5,
    };
  });

  // 28 deterministic repulsion + gentle tether passes keep quadrants faithful without stacking.
  for (let iter = 0; iter < 28; iter++) {
    for (let i = 0; i < nodes.length; i++) {
      for (let j = i + 1; j < nodes.length; j++) {
        const a = nodes[i];
        const b = nodes[j];
        const dx = b.x - a.x;
        const dy = b.y - a.y;
        const dist = Math.hypot(dx, dy) || 0.01;
        const minDist = a.r + b.r + 7;
        if (dist < minDist) {
          const push = (minDist - dist) * 0.52;
          const ux = dx / dist;
          const uy = dy / dist;
          a.x -= ux * push;
          a.y -= uy * push;
          b.x += ux * push;
          b.y += uy * push;
        }
      }
    }
    for (const n of nodes) {
      n.x += (n.targetX - n.x) * 0.08;
      n.y += (n.targetY - n.y) * 0.1;
      n.x = Math.max(padL + n.r + 6, Math.min(W - padR - n.r - 6, n.x));
      n.y = Math.max(padT + n.r + 12, Math.min(H - padB - n.r - 6, n.y));
    }
  }

  // Assign each label the highest-clarity non-overlapping side (top, bottom, right, left).
  const placedBoxes: Box2D[] = [];
  const items: LaidOutScatterPoint[] = nodes.map((n, idx) => {
    const lblW = Math.max(20, n.point.label.length * 5.6 + 4);
    const lblH = 10;
    const candidates: Array<{
      x: number;
      y: number;
      anchor: "start" | "middle" | "end";
      box: Box2D;
    }> = [
      {
        x: n.x,
        y: n.y - n.r - 4,
        anchor: "middle",
        box: {
          x1: n.x - lblW / 2,
          y1: n.y - n.r - 4 - lblH,
          x2: n.x + lblW / 2,
          y2: n.y - n.r - 3,
        },
      },
      {
        x: n.x,
        y: n.y + n.r + 10,
        anchor: "middle",
        box: {
          x1: n.x - lblW / 2,
          y1: n.y + n.r + 1,
          x2: n.x + lblW / 2,
          y2: n.y + n.r + 11,
        },
      },
      {
        x: n.x + n.r + 4,
        y: n.y + 3,
        anchor: "start",
        box: {
          x1: n.x + n.r + 3,
          y1: n.y - 6,
          x2: n.x + n.r + 3 + lblW,
          y2: n.y + 4,
        },
      },
      {
        x: n.x - n.r - 4,
        y: n.y + 3,
        anchor: "end",
        box: {
          x1: n.x - n.r - 3 - lblW,
          y1: n.y - 6,
          x2: n.x - n.r - 3,
          y2: n.y + 4,
        },
      },
    ];

    let best = candidates[0];
    let bestPenalty = Number.POSITIVE_INFINITY;
    for (let ci = 0; ci < candidates.length; ci++) {
      const c = candidates[ci];
      let penalty = ci * 0.25;
      if (
        c.box.x1 < padL + 2 ||
        c.box.x2 > W - padR - 2 ||
        c.box.y1 < padT + 1 ||
        c.box.y2 > H - padB - 1
      ) {
        penalty += 40;
      }
      for (const other of nodes) {
        if (other === n) continue;
        if (circleOverlapsBox(other.x, other.y, other.r, c.box)) {
          penalty += 18;
        }
      }
      for (const prev of placedBoxes) {
        if (boxesOverlap(prev, c.box)) {
          penalty += 25;
        }
      }
      if (penalty < bestPenalty) {
        bestPenalty = penalty;
        best = c;
      }
    }
    const showLabel = idx < 4 || bestPenalty < 18;
    if (showLabel) {
      placedBoxes.push(best.box);
    }
    return {
      point: n.point,
      x: Number(n.x.toFixed(1)),
      y: Number(n.y.toFixed(1)),
      r: Number(n.r.toFixed(1)),
      labelX: Number(best.x.toFixed(1)),
      labelY: Number(best.y.toFixed(1)),
      labelAnchor: best.anchor,
      showLabel,
    };
  });

  return { items, maxVel, maxAbsY };
}

export interface NarrativeVelocityScatterProps {
  t: (key: string) => string;
  instruments: Instrument[];
  marketTape?: TapeTickerPulse[];
  events: IntelEvent[];
  filterSymbols?: Set<string>;
  viewMode?: "bars" | "plot";
  hideHeader?: boolean;
  onQuickTrade: (opts: {
    symbol: string;
    venue?: string;
    sentiment?: string;
    label?: string;
    markPrice?: number;
    change24hPct?: number;
  }) => void;
}

export function NarrativeVelocityScatter({
  t,
  instruments,
  marketTape,
  events,
  filterSymbols,
  viewMode = "bars",
  hideHeader = false,
  onQuickTrade,
}: NarrativeVelocityScatterProps) {
  const [hovered, setHovered] = useState<ScatterPoint | null>(null);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const [stageSize, setStageSize] = useState({ w: 460, h: 170 });

  useEffect(() => {
    if (viewMode !== "plot") return;
    const el = stageRef.current;
    if (!el) return;
    const measure = () => {
      const r = el.getBoundingClientRect();
      if (r.width > 40 && r.height > 40) {
        setStageSize((prev) =>
          Math.abs(prev.w - r.width) > 4 || Math.abs(prev.h - r.height) > 4
            ? { w: Math.round(r.width), h: Math.round(r.height) }
            : prev,
        );
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const obs = new ResizeObserver(measure);
    obs.observe(el);
    return () => obs.disconnect();
  }, [viewMode]);

  const points = useMemo<ScatterPoint[]>(() => {
    const instByBase = new Map<string, Instrument>();
    for (const inst of instruments) {
      const base = cleanDisplayTicker(inst.symbol, inst.base);
      if (base && !instByBase.has(base)) instByBase.set(base, inst);
    }

    const byBase = new Map<string, ScatterPoint>();
    for (const tp of marketTape ?? []) {
      const base = cleanDisplayTicker(tp.symbol);
      if (!base) continue;
      if (filterSymbols && filterSymbols.size > 0 && !filterSymbols.has(base)) {
        continue;
      }
      const inst = instByBase.get(base);
      byBase.set(base, {
        symbol: inst?.symbol || base,
        label: base,
        venue: inst?.venue || "hyperliquid",
        velocity: Math.max(1, tp.storyCount + tp.fastCount * 2),
        reactionPct:
          typeof inst?.change24hPct === "number" &&
          Number.isFinite(inst.change24hPct)
            ? inst.change24hPct
            : (tp.change24hPct ?? 0),
        toneScore: tp.toneScore,
        price: inst?.markPrice ?? tp.lastPrice,
      });
    }

    // Add headline-derived points when marketTape is sparse.
    const counts = new Map<string, { n: number; bull: number; bear: number }>();
    for (const ev of events) {
      for (const raw of ev.tickers ?? []) {
        const base = baseTickerFromSymbol(raw);
        if (!base || byBase.has(base)) continue;
        if (
          filterSymbols &&
          filterSymbols.size > 0 &&
          !filterSymbols.has(base)
        ) {
          continue;
        }
        const cur = counts.get(base) ?? { n: 0, bull: 0, bear: 0 };
        cur.n += ev.lane === "fast" ? 2 : 1;
        if (ev.sentiment === "bullish") cur.bull += 1;
        else if (ev.sentiment === "bearish") cur.bear += 1;
        counts.set(base, cur);
      }
    }
    for (const [base, c] of counts.entries()) {
      const inst = instByBase.get(base);
      byBase.set(base, {
        symbol: inst?.symbol || base,
        label: base,
        venue: inst?.venue || "hyperliquid",
        velocity: c.n,
        reactionPct:
          typeof inst?.change24hPct === "number" &&
          Number.isFinite(inst.change24hPct)
            ? inst.change24hPct
            : 0,
        toneScore: c.n > 0 ? (c.bull - c.bear) / c.n : 0,
        price: inst?.markPrice,
      });
    }

    return Array.from(byBase.values())
      .sort((a, b) => b.velocity - a.velocity)
      .slice(0, 14);
  }, [instruments, marketTape, events, filterSymbols]);

  const W = Math.max(280, stageSize.w);
  const H = Math.max(132, stageSize.h);
  const padL = 36;
  const padR = 24;
  const padT = 16;
  const padB = 18;
  const innerW = W - padL - padR;
  const innerH = H - padT - padB;
  const midY = padT + innerH / 2;
  const midX = padL + innerW / 2;

  const plotPoints = useMemo(
    () => (H < 230 ? points.slice(0, 8) : points),
    [points, H],
  );

  const {
    items: laidOut,
    maxVel,
    maxAbsY,
  } = useMemo(
    () =>
      layoutVelocityScatterPoints(plotPoints, { W, H, padL, padR, padT, padB }),
    [plotPoints, W, H, padL, padR, padT, padB],
  );

  const barsMaxVel = Math.max(2, ...points.map((p) => p.velocity));
  const barsMaxAbsY = Math.max(
    2,
    ...points.map((p) => Math.abs(p.reactionPct)),
  );
  const medianVel =
    points.length > 0
      ? points[Math.min(points.length - 1, Math.floor(points.length / 2))]
          .velocity
      : 1;

  return (
    <article
      className="f-panel nws-cmd-card nws-vis-card nws-scatter-card"
      data-testid="terminal-panel-scatter"
      data-velocity-mode={viewMode}
    >
      {!hideHeader && (
        <div className="nws-cmd-card-head">
          <strong className="nws-cmd-card-title">
            <Activity size={13} aria-hidden="true" />
            <span>{t("Narrative Velocity")}</span>
          </strong>
        </div>
      )}

      {points.length === 0 ? (
        <p className="nws-empty-inline">{t("No market data yet")}</p>
      ) : viewMode === "bars" ? (
        <div
          className="nws-vel-list"
          data-testid="velocity-bars-list"
          role="list"
          aria-label={t("Narrative Velocity")}
        >
          {points.map((pt) => {
            const sent =
              pt.toneScore > 0.1
                ? "bullish"
                : pt.toneScore < -0.1
                  ? "bearish"
                  : "neutral";
            const velPct = Math.max(
              10,
              Math.round(
                (Math.log1p(pt.velocity) / Math.log1p(barsMaxVel)) * 100,
              ),
            );
            const movePctWidth = Math.min(
              50,
              Math.round((Math.abs(pt.reactionPct) / barsMaxAbsY) * 50),
            );
            const isPos = pt.reactionPct > 0.05;
            const isNeg = pt.reactionPct < -0.05;
            const moveTone = isPos ? "is-bull" : isNeg ? "is-bear" : "is-flat";
            const regime =
              pt.velocity >= medianVel && pt.reactionPct >= 0.5
                ? { lbl: t("Breakout"), cls: "is-bull" }
                : pt.reactionPct <= -0.5
                  ? { lbl: t("Reversal"), cls: "is-bear" }
                  : pt.velocity >= medianVel && Math.abs(pt.reactionPct) < 1.2
                    ? { lbl: t("Under"), cls: "is-accent" }
                    : { lbl: t("Quiet"), cls: "is-muted" };
            return (
              <button
                key={pt.label}
                type="button"
                role="listitem"
                className="nws-vel-row"
                data-testid={`velocity-bar-row-${pt.label}`}
                title={`${pt.label} · ${pt.velocity}x ${t("Mentions")} · ${formatSignedPct(pt.reactionPct)} · ${regime.lbl}`}
                onClick={() =>
                  onQuickTrade({
                    symbol: pt.symbol,
                    venue: pt.venue,
                    sentiment: sent,
                    label: pt.label,
                    markPrice: pt.price,
                    change24hPct: pt.reactionPct,
                  })
                }
              >
                <span className="nws-vel-asset">
                  <AssetBadge
                    symbol={pt.symbol}
                    venue={pt.venue}
                    label={pt.label}
                    size="xs"
                  />
                  <span className="nws-vel-sym f-mono">{pt.label}</span>
                </span>

                <span className="nws-vel-meter">
                  <span className="nws-vel-track" aria-hidden="true">
                    <span
                      className={`nws-vel-fill ${sent === "bullish" ? "is-bull" : sent === "bearish" ? "is-bear" : "is-accent"}`}
                      style={{ width: `${velPct}%` }}
                    />
                  </span>
                  <span className="nws-vel-cnt f-mono">{`${pt.velocity}x`}</span>
                </span>

                <span className="nws-vel-move">
                  <span className="nws-vel-div-track" aria-hidden="true">
                    <span className="nws-vel-div-zero" />
                    {isPos && (
                      <span
                        className="nws-vel-div-bar is-bull"
                        style={{
                          left: "50%",
                          width: `${Math.max(4, movePctWidth)}%`,
                        }}
                      />
                    )}
                    {isNeg && (
                      <span
                        className="nws-vel-div-bar is-bear"
                        style={{
                          right: "50%",
                          width: `${Math.max(4, movePctWidth)}%`,
                        }}
                      />
                    )}
                  </span>
                  <span className={`nws-vel-chg f-mono ${moveTone}`}>
                    {formatSignedPct(pt.reactionPct)}
                  </span>
                </span>

                <span className={`nws-vel-regime ${regime.cls}`}>
                  {regime.lbl}
                </span>
              </button>
            );
          })}
        </div>
      ) : (
        <>
          <div ref={stageRef} className="nws-scatter-stage">
            <svg
              className="nws-scatter-svg"
              viewBox={`0 0 ${W} ${H}`}
              role="img"
              aria-label={t("Narrative Velocity")}
            >
              {/* Axes & quadrant dividers */}
              <line
                x1={padL}
                y1={midY}
                x2={W - padR}
                y2={midY}
                className="nws-scatter-axis"
              />
              <line
                x1={midX}
                y1={padT}
                x2={midX}
                y2={H - padB}
                className="nws-scatter-axis is-dashed"
              />

              {/* Quadrant labels */}
              <text
                x={W - padR - 2}
                y={padT + 9}
                textAnchor="end"
                className="nws-scatter-q"
              >
                {t("Breakout")}
              </text>
              <text
                x={W - padR - 2}
                y={H - padB - 4}
                textAnchor="end"
                className="nws-scatter-q"
              >
                {t("Under-Reacted")}
              </text>
              <text x={padL + 4} y={H - padB - 4} className="nws-scatter-q">
                {t("Reversal")}
              </text>

              {/* Y ticks */}
              <text
                x={padL - 5}
                y={padT + 5}
                textAnchor="end"
                className="nws-scatter-tick"
              >
                {`+${maxAbsY.toFixed(0)}%`}
              </text>
              <text
                x={padL - 5}
                y={midY + 3}
                textAnchor="end"
                className="nws-scatter-tick"
              >
                0%
              </text>
              <text
                x={padL - 5}
                y={H - padB}
                textAnchor="end"
                className="nws-scatter-tick"
              >
                {`-${maxAbsY.toFixed(0)}%`}
              </text>

              {/* Bubbles with collision-free layout */}
              {laidOut.map(
                ({
                  point: pt,
                  x,
                  y,
                  r,
                  labelX,
                  labelY,
                  labelAnchor,
                  showLabel,
                }) => {
                  const cls =
                    pt.toneScore > 0.1
                      ? "is-bull"
                      : pt.toneScore < -0.1
                        ? "is-bear"
                        : "is-neutral";
                  const sent =
                    pt.toneScore > 0.1
                      ? "bullish"
                      : pt.toneScore < -0.1
                        ? "bearish"
                        : "neutral";
                  const isActive = hovered?.label === pt.label;
                  return (
                    <g
                      key={pt.label}
                      role="button"
                      tabIndex={0}
                      aria-label={`${pt.label} ${formatSignedPct(pt.reactionPct)}`}
                      className={`nws-scatter-pt ${cls} ${isActive ? "is-hovered" : ""}`}
                      onMouseEnter={() => setHovered(pt)}
                      onMouseLeave={() =>
                        setHovered((cur) =>
                          cur?.label === pt.label ? null : cur,
                        )
                      }
                      onFocus={() => setHovered(pt)}
                      onBlur={() =>
                        setHovered((cur) =>
                          cur?.label === pt.label ? null : cur,
                        )
                      }
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          onQuickTrade({
                            symbol: pt.symbol,
                            venue: pt.venue,
                            sentiment: sent,
                            label: pt.label,
                            markPrice: pt.price,
                            change24hPct: pt.reactionPct,
                          });
                        }
                      }}
                      onClick={() =>
                        onQuickTrade({
                          symbol: pt.symbol,
                          venue: pt.venue,
                          sentiment: sent,
                          label: pt.label,
                          markPrice: pt.price,
                          change24hPct: pt.reactionPct,
                        })
                      }
                    >
                      <circle cx={x} cy={y} r={r} className="nws-scatter-dot" />
                      {(showLabel || isActive) && (
                        <text
                          x={labelX}
                          y={labelY}
                          textAnchor={labelAnchor}
                          className="nws-scatter-lbl"
                        >
                          {pt.label}
                        </text>
                      )}
                    </g>
                  );
                },
              )}
            </svg>
          </div>
          {/* Fixed-height status readout prevents vertical layout jerk on hover */}
          <div
            className="nws-scatter-footer f-mono"
            data-testid="scatter-status-bar"
          >
            {hovered ? (
              <span className="nws-scatter-readout">
                <strong>{hovered.label}</strong>
                <span
                  className={
                    hovered.reactionPct > 0
                      ? "is-bull"
                      : hovered.reactionPct < 0
                        ? "is-bear"
                        : ""
                  }
                >
                  {formatSignedPct(hovered.reactionPct)}
                </span>
                <span>{`${hovered.velocity}x`}</span>
              </span>
            ) : (
              <span className="nws-scatter-hint">
                {`${t("Top")} ${plotPoints.length} · ${maxVel}x max · ${t("Click bubble to trade")}`}
              </span>
            )}
          </div>
        </>
      )}
    </article>
  );
}
