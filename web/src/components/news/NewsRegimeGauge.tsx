export interface NewsRegimeGaugeProps {
  score: number; // 0..100 (0 = Bearish / Risk-Off, 50 = Neutral, 100 = Bullish / Risk-On)
  t: (key: string) => string;
}

export function NewsRegimeGauge({ score, t }: NewsRegimeGaugeProps) {
  const clamped = Math.max(0, Math.min(100, Math.round(score)));
  const angleDeg = -90 + (clamped / 100) * 180;
  const rad = ((angleDeg - 90) * Math.PI) / 180;
  const cx = 80;
  const cy = 66;
  const r = 46;
  const nx = cx + Math.cos(rad) * (r - 6);
  const ny = cy + Math.sin(rad) * (r - 6);

  const label =
    clamped >= 60 ? t("Risk-On") : clamped <= 40 ? t("Risk-Off") : t("Neutral");
  const toneCls =
    clamped >= 60 ? "is-bull" : clamped <= 40 ? "is-bear" : "is-neutral";

  return (
    <div className="nws-regime-gauge" data-testid="news-regime-gauge">
      <svg
        viewBox="0 0 160 80"
        className="nws-regime-svg"
        role="img"
        aria-label={`${t("Regime")} ${clamped} ${label}`}
      >
        {/* Background track semicircle */}
        <path d="M 34 66 A 46 46 0 0 1 126 66" className="nws-regime-track" />
        {/* Bearish left third */}
        <path
          d="M 34 66 A 46 46 0 0 1 57 26.2"
          className="nws-regime-arc is-bear"
        />
        {/* Neutral middle third */}
        <path
          d="M 57 26.2 A 46 46 0 0 1 103 26.2"
          className="nws-regime-arc is-neutral"
        />
        {/* Bullish right third */}
        <path
          d="M 103 26.2 A 46 46 0 0 1 126 66"
          className="nws-regime-arc is-bull"
        />
        {/* Needle */}
        <line
          x1={cx}
          y1={cy}
          x2={nx}
          y2={ny}
          className={`nws-regime-needle ${toneCls}`}
        />
        <circle cx={cx} cy={cy} r={3.5} className="nws-regime-hub" />
      </svg>
      <div className="nws-regime-readout f-mono">
        <strong className={toneCls}>{clamped}</strong>
        <span className={toneCls}>{label}</span>
      </div>
    </div>
  );
}
