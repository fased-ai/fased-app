import { useMemo, useState } from "react";
import { Activity } from "../../icons";
import type { Instrument } from "../../market-data";
import {
  baseTickerFromSymbol,
  formatSignedPct,
  type IntelEvent,
  type TapeTickerPulse,
} from "../../news";

interface ScatterPoint {
  symbol: string;
  label: string;
  venue: string;
  velocity: number;
  reactionPct: number;
  toneScore: number;
  price?: number;
}

export interface NarrativeVelocityScatterProps {
  t: (key: string) => string;
  instruments: Instrument[];
  marketTape?: TapeTickerPulse[];
  events: IntelEvent[];
  filterSymbols?: Set<string>;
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
  onQuickTrade,
}: NarrativeVelocityScatterProps) {
  const [hovered, setHovered] = useState<ScatterPoint | null>(null);

  const points = useMemo<ScatterPoint[]>(() => {
    const instByBase = new Map<string, Instrument>();
    for (const inst of instruments) {
      const base = baseTickerFromSymbol(inst.base || inst.symbol);
      if (base && !instByBase.has(base)) instByBase.set(base, inst);
    }

    const byBase = new Map<string, ScatterPoint>();
    for (const tp of marketTape ?? []) {
      const base = baseTickerFromSymbol(tp.symbol);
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

  const maxVel = Math.max(4, ...points.map((p) => p.velocity));
  const maxAbsY = Math.max(4, ...points.map((p) => Math.abs(p.reactionPct)));

  const W = 420;
  const H = 190;
  const padL = 36;
  const padR = 30;
  const padT = 20;
  const padB = 26;
  const innerW = W - padL - padR;
  const innerH = H - padT - padB;
  const midY = padT + innerH / 2;
  const midX = padL + innerW / 2;

  return (
    <article
      className="f-panel nws-cmd-card nws-vis-card"
      data-testid="terminal-panel-scatter"
    >
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <Activity size={13} aria-hidden="true" />
          <span>{t("Narrative Velocity")}</span>
        </strong>
        {hovered && (
          <span className="f-mono nws-pill-count">
            {`${hovered.label} · ${formatSignedPct(hovered.reactionPct)} · ${hovered.velocity}x`}
          </span>
        )}
      </div>

      {points.length === 0 ? (
        <p className="nws-empty-inline">{t("No market data yet")}</p>
      ) : (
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
            x={W - padR - 4}
            y={padT + 10}
            textAnchor="end"
            className="nws-scatter-q"
          >
            {t("Breakout")}
          </text>
          <text
            x={W - padR - 4}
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
            x={padL - 4}
            y={padT + 4}
            textAnchor="end"
            className="nws-scatter-tick"
          >
            {`+${maxAbsY.toFixed(0)}%`}
          </text>
          <text
            x={padL - 4}
            y={midY + 3}
            textAnchor="end"
            className="nws-scatter-tick"
          >
            0%
          </text>
          <text
            x={padL - 4}
            y={H - padB}
            textAnchor="end"
            className="nws-scatter-tick"
          >
            {`-${maxAbsY.toFixed(0)}%`}
          </text>

          {/* Bubbles */}
          {points.map((pt) => {
            const r = Math.min(12, 5 + Math.sqrt(pt.velocity) * 2.0);
            const rawX = padL + (pt.velocity / maxVel) * innerW;
            const rawY = midY - (pt.reactionPct / maxAbsY) * (innerH / 2);
            const x = Math.max(padL + r + 2, Math.min(W - padR - r - 2, rawX));
            const y = Math.max(padT + r + 12, Math.min(H - padB - r - 2, rawY));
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
            return (
              <g
                key={pt.label}
                role="button"
                tabIndex={0}
                aria-label={`${pt.label} ${formatSignedPct(pt.reactionPct)}`}
                className={`nws-scatter-pt ${cls}`}
                onMouseEnter={() => setHovered(pt)}
                onMouseLeave={() => setHovered(null)}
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
                <text
                  x={x}
                  y={y - r - 3}
                  textAnchor="middle"
                  className="nws-scatter-lbl"
                >
                  {pt.label}
                </text>
              </g>
            );
          })}
        </svg>
      )}
    </article>
  );
}
