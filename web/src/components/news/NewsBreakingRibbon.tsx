import { Radio, Volume2, VolumeX, Zap } from "../../icons";
import {
  displayEventTitle,
  formatRelativeTime,
  type IntelEvent,
} from "../../news";
import { cleanDisplayTicker } from "../../unified-markets";
import {
  AssetBadge,
  NewsCategoryIcon,
  SourceMonogramBadge,
} from "./NewsVisualAtoms";

export const NEWS_SQUAWK_STORAGE_KEY = "fased.news.squawk.v1";

export function readSquawkEnabled(): boolean {
  try {
    return localStorage.getItem(NEWS_SQUAWK_STORAGE_KEY) === "1";
  } catch {
    return false;
  }
}

export function playSquawkChime(): void {
  try {
    const AudioCtx =
      typeof window !== "undefined"
        ? window.AudioContext ||
          (window as unknown as { webkitAudioContext?: typeof AudioContext })
            .webkitAudioContext
        : undefined;
    if (!AudioCtx) return;
    const ctx = new AudioCtx();
    const now = ctx.currentTime;
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();
    osc.type = "sine";
    osc.frequency.setValueAtTime(880, now);
    osc.frequency.setValueAtTime(1174.66, now + 0.08);
    gain.gain.setValueAtTime(0.05, now);
    gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.24);
    osc.connect(gain);
    gain.connect(ctx.destination);
    osc.start(now);
    osc.stop(now + 0.25);
    window.setTimeout(() => {
      void ctx.close().catch(() => {});
    }, 350);
  } catch {
    // ignore audio autoplay or headless errors
  }
}

export interface NewsBreakingRibbonProps {
  t: (key: string) => string;
  events: IntelEvent[];
  squawkEnabled: boolean;
  onToggleSquawk: () => void;
  onSelectEvent: (ev: IntelEvent) => void;
}

export function NewsBreakingRibbon({
  t,
  events,
  squawkEnabled,
  onToggleSquawk,
  onSelectEvent,
}: NewsBreakingRibbonProps) {
  // Exclude stale pinned/archived notices (e.g. years-old Telegram channel pins)
  // relative to the freshest headline in the feed so Breaking stays genuinely live.
  const newestPub = events.reduce(
    (max, ev) => (ev.publishedAt > max ? ev.publishedAt : max),
    0,
  );
  const freshCutoff = newestPub > 0 ? newestPub - 48 * 3600 : 0;
  const freshEvents =
    freshCutoff > 0
      ? events.filter(
          (ev) => ev.publishedAt === 0 || ev.publishedAt >= freshCutoff,
        )
      : events;
  const pool = freshEvents.length > 0 ? freshEvents : events;
  const highPriority = pool.filter(
    (ev) =>
      ev.lane === "fast" || ev.urgency >= 0.7 || (ev.importance ?? 0) >= 65,
  );
  const flashes = (highPriority.length > 0 ? highPriority : pool).slice(0, 6);

  if (flashes.length === 0) {
    return null;
  }

  return (
    <div
      className="nws-breaking-ribbon"
      data-testid="news-breaking-ribbon"
      role="region"
      aria-label={t("Breaking")}
    >
      <span
        className="nws-breaking-badge"
        title={t("Breaking")}
        aria-label={t("Breaking")}
      >
        <Radio size={12} aria-hidden="true" />
      </span>
      <div className="nws-breaking-track">
        {flashes.map((ev) => {
          const sentCls =
            ev.sentiment === "bullish"
              ? "is-sent-bull"
              : ev.sentiment === "bearish"
                ? "is-sent-bear"
                : "";
          return (
            <button
              key={ev.id}
              type="button"
              className={`nws-breaking-chip ${ev.lane === "fast" ? "is-fast" : ""} ${sentCls}`}
              onClick={() => onSelectEvent(ev)}
              title={`${ev.sourceName}: ${displayEventTitle(ev)}`}
            >
              <NewsCategoryIcon category={ev.category} size={11} t={t} />
              {ev.lane === "fast" && (
                <Zap size={10} className="nws-fast-ico" aria-hidden="true" />
              )}
              {ev.tickers?.[0] && (
                <span className="nws-breaking-tk f-mono">
                  <AssetBadge symbol={ev.tickers[0]} size="xs" />
                  <span>{cleanDisplayTicker(ev.tickers[0])}</span>
                </span>
              )}
              <span className="nws-breaking-text">{displayEventTitle(ev)}</span>
              <SourceMonogramBadge
                sourceName={ev.sourceName}
                verified={ev.verified}
              />
              {ev.publishedAt > 0 && (
                <span className="nws-breaking-age f-mono">
                  {formatRelativeTime(ev.publishedAt)}
                </span>
              )}
            </button>
          );
        })}
      </div>
      <button
        type="button"
        className={`f-icon-btn nws-squawk-btn ${squawkEnabled ? "is-active" : ""}`}
        data-testid="news-squawk-toggle"
        aria-pressed={squawkEnabled}
        title={squawkEnabled ? t("Squawk on") : t("Squawk muted")}
        aria-label={t("Audio Squawk")}
        onClick={onToggleSquawk}
      >
        {squawkEnabled ? (
          <Volume2 size={13} aria-hidden="true" />
        ) : (
          <VolumeX size={13} aria-hidden="true" />
        )}
      </button>
    </div>
  );
}
