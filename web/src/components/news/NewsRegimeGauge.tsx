export interface NewsRegimeGaugeProps {
  score: number; // 0..100 (0 = Bearish / Risk-Off, 50 = Neutral, 100 = Bullish / Risk-On)
  t: (key: string) => string;
  alignmentLabel?: string;
}

export function NewsRegimeGauge({
  score,
  t,
  alignmentLabel,
}: NewsRegimeGaugeProps) {
  const clamped = Math.max(0, Math.min(100, Math.round(score)));
  const label =
    clamped >= 60 ? t("Risk-On") : clamped <= 40 ? t("Risk-Off") : t("Neutral");
  const toneCls =
    clamped >= 60 ? "is-bull" : clamped <= 40 ? "is-bear" : "is-neutral";

  return (
    <div
      className="nws-regime-gauge is-compact-bar"
      data-testid="news-regime-gauge"
      role="img"
      aria-label={`${t("Regime")} ${clamped} ${label}`}
    >
      <div className="nws-regime-top">
        <span className="nws-regime-left f-mono">
          <span className={`nws-status-dot ${toneCls}`} aria-hidden="true" />
          <strong className={toneCls}>{clamped}</strong>
          <span className={`nws-regime-lbl ${toneCls}`}>{label}</span>
        </span>
        {alignmentLabel && (
          <span className="nws-regime-align f-mono">{alignmentLabel}</span>
        )}
      </div>
      <div className="nws-regime-bar-track" aria-hidden="true">
        <span className="nws-regime-zone is-bear" />
        <span className="nws-regime-zone is-neutral" />
        <span className="nws-regime-zone is-bull" />
        <span
          className={`nws-regime-marker ${toneCls}`}
          style={{ left: `${clamped}%` }}
        />
      </div>
    </div>
  );
}
