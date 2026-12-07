import { useState } from "react";

export interface DonutSlice {
  label: string;
  pct: number;
  display?: string;
  color: string;
}

export const DONUT_PALETTE = [
  "var(--wt-range-c)",
  "var(--wt-coral)",
  "var(--wt-range-b)",
  "var(--wt-ok)",
  "var(--wt-muted)",
] as const;

export function WalletDonutChart({
  slices,
  centerTop,
  centerSub,
  title,
  size = 112,
}: {
  slices: DonutSlice[];
  centerTop: string;
  centerSub?: string;
  title?: string;
  size?: number;
}) {
  const [hoveredIdx, setHoveredIdx] = useState<number | null>(null);
  if (slices.length === 0) return null;

  const r = 40;
  const c = 2 * Math.PI * r;
  let offsetAcc = 0;

  const activeSlice =
    hoveredIdx !== null && slices[hoveredIdx] ? slices[hoveredIdx] : null;

  return (
    <div className="wt-donut-wrap" aria-label={title}>
      <div
        className="wt-donut-svg-wrap"
        style={{ width: `${size}px`, height: `${size}px` }}
      >
        <svg viewBox="0 0 100 100" className="wt-donut-svg" aria-hidden="true">
          <circle
            cx="50"
            cy="50"
            r={r}
            fill="none"
            stroke="var(--wt-raised-2)"
            strokeWidth="12"
          />
          {slices.map((s, idx) => {
            const frac = Math.max(0, Math.min(1, s.pct / 100));
            const segLen = Math.max(2, frac * c - 1.5);
            const dashOffset = -offsetAcc;
            offsetAcc += frac * c;
            const isHovered = hoveredIdx === idx;
            return (
              <circle
                key={`${s.label}-${idx}`}
                cx="50"
                cy="50"
                r={r}
                fill="none"
                stroke={s.color}
                strokeWidth={isHovered ? 14.5 : 12}
                strokeDasharray={`${segLen} ${c}`}
                strokeDashoffset={dashOffset}
                transform="rotate(-90 50 50)"
                className="wt-donut-seg"
                onMouseEnter={() => setHoveredIdx(idx)}
                onMouseLeave={() => setHoveredIdx(null)}
              />
            );
          })}
        </svg>
        <div className="wt-donut-center">
          <strong className="f-mono">
            {activeSlice ? `${Math.round(activeSlice.pct)}%` : centerTop}
          </strong>
          <span>{activeSlice ? activeSlice.label : (centerSub ?? "")}</span>
        </div>
      </div>

      <div className="wt-donut-legend">
        {slices.map((s, idx) => (
          <div
            key={`${s.label}-${idx}`}
            className={`wt-donut-legend-row${hoveredIdx === idx ? " is-active" : ""}`}
            onMouseEnter={() => setHoveredIdx(idx)}
            onMouseLeave={() => setHoveredIdx(null)}
          >
            <i style={{ background: s.color }} aria-hidden="true" />
            <span className="wt-donut-name">{s.label}</span>
            {s.display && (
              <span className="wt-donut-val f-mono">{s.display}</span>
            )}
            <b className="f-mono">{`${Math.round(s.pct)}%`}</b>
          </div>
        ))}
      </div>
    </div>
  );
}
