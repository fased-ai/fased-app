import { useEffect, useMemo, useState } from "react";

export interface SegmentedSliderProps {
  value: number;
  min: number;
  max: number;
  step?: number;
  stops?: number[];
  suffix: string;
  ariaLabel: string;
  inputAriaLabel?: string;
  testId?: string;
  inputTestId?: string;
  disabled?: boolean;
  onChange: (next: number) => void;
}

function buildDefaultStops(min: number, max: number): number[] {
  if (max <= min) return [min];
  const span = max - min;
  if (span <= 4) {
    const out: number[] = [];
    for (let v = min; v <= max; v++) out.push(v);
    return out;
  }
  const raw = [
    min,
    Math.round(min + span * 0.25),
    Math.round(min + span * 0.5),
    Math.round(min + span * 0.75),
    max,
  ];
  return Array.from(new Set(raw)).sort((a, b) => a - b);
}

/**
 * Compact 5-dot segmented slider paired with an editable numeric suffix input box
 * (used for Size % and Leverage x controls across Hyperliquid, Lighter, and Paper).
 */
export function SegmentedSlider({
  value,
  min,
  max,
  step = 1,
  stops,
  suffix,
  ariaLabel,
  inputAriaLabel,
  testId,
  inputTestId,
  disabled = false,
  onChange,
}: SegmentedSliderProps) {
  const safeMax = Math.max(min, max);
  const clamped = Number.isFinite(value)
    ? Math.min(safeMax, Math.max(min, value))
    : min;
  const [draft, setDraft] = useState<string | null>(null);
  const [focused, setFocused] = useState(false);

  useEffect(() => {
    if (!focused) {
      setDraft(null);
    }
  }, [clamped, min, safeMax, focused]);

  const milestones = useMemo(
    () =>
      stops && stops.length >= 2 ? stops : buildDefaultStops(min, safeMax),
    [min, safeMax, stops],
  );

  const ratio = safeMax > min ? ((clamped - min) / (safeMax - min)) * 100 : 0;

  const commitNumber = (raw: number) => {
    if (!Number.isFinite(raw)) return;
    const bounded = Math.min(safeMax, Math.max(min, raw));
    const snapped =
      step >= 1
        ? Math.round(bounded / step) * step
        : Number(bounded.toFixed(2));
    onChange(Math.min(safeMax, Math.max(min, snapped)));
  };

  return (
    <div
      className={`trd-seg-slider${disabled ? " is-disabled" : ""}`}
      data-testid={testId ? `${testId}-wrap` : undefined}
    >
      <div className="trd-seg-slider-track-wrap">
        <div className="trd-seg-slider-rail" aria-hidden="true">
          <div
            className="trd-seg-slider-fill"
            style={{ width: `${Math.max(0, Math.min(100, ratio))}%` }}
          />
        </div>
        <div className="trd-seg-slider-dots" aria-hidden="true">
          {milestones.map((mark) => {
            const pct =
              safeMax > min ? ((mark - min) / (safeMax - min)) * 100 : 0;
            const reached = clamped >= mark - 1e-6;
            return (
              <span
                key={mark}
                className={`trd-seg-slider-dot${reached ? " is-reached" : ""}`}
                style={{ left: `${pct}%` }}
              />
            );
          })}
        </div>
        <div
          className="trd-seg-slider-thumb"
          style={{ left: `${Math.max(0, Math.min(100, ratio))}%` }}
          aria-hidden="true"
        />
        <input
          type="range"
          min={min}
          max={safeMax}
          step={step}
          value={clamped}
          disabled={disabled}
          aria-label={ariaLabel}
          data-testid={testId}
          className="trd-seg-slider-native"
          onChange={(e) => {
            setDraft(null);
            commitNumber(Number(e.target.value));
          }}
        />
        <div className="trd-seg-slider-stops">
          {milestones.map((mark) => {
            const pct =
              safeMax > min ? ((mark - min) / (safeMax - min)) * 100 : 0;
            return (
              <button
                key={mark}
                type="button"
                tabIndex={-1}
                disabled={disabled}
                className="trd-seg-slider-stop-hit"
                style={{ left: `${pct}%` }}
                aria-label={`${mark}${suffix}`}
                onClick={() => {
                  setDraft(null);
                  commitNumber(mark);
                }}
              />
            );
          })}
        </div>
      </div>
      <label className="trd-seg-slider-box">
        <input
          type="number"
          min={min}
          max={safeMax}
          step={step}
          disabled={disabled}
          aria-label={inputAriaLabel || ariaLabel}
          data-testid={inputTestId}
          className="mono"
          value={
            draft !== null ? draft : String(Math.round(clamped * 100) / 100)
          }
          onFocus={() => setFocused(true)}
          onChange={(e) => {
            const next = e.target.value;
            setDraft(next);
            const parsed = Number(next);
            if (next.trim() !== "" && Number.isFinite(parsed)) {
              commitNumber(parsed);
            }
          }}
          onBlur={() => {
            setFocused(false);
            setDraft(null);
          }}
        />
        <span className="trd-seg-slider-suffix mono">{suffix}</span>
      </label>
    </div>
  );
}
