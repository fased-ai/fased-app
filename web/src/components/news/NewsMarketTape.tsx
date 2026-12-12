import { memo, useMemo } from "react";
import { Volume2, VolumeX, Zap } from "../../icons";
import { useLivePrice } from "../../live-price-store";
import type { Instrument } from "../../market-data";
import {
  baseTickerFromSymbol,
  displayEventTitle,
  formatRelativeTime,
  formatSignedPct,
  type IntelEvent,
  type PredictionList,
  type PredictionMarket,
} from "../../news";
import { cleanDisplayTicker } from "../../unified-markets";
import {
  getMarketTapeSymbolsForTopic,
  topicUsesPredictionTape,
  type NewsTopicKey,
} from "./news-desk-templates";
import type { SentimentPulseSummary } from "./NewsReaderPane";
import { AssetBadge } from "./NewsVisualAtoms";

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

const TAPE_SYMBOL_ALIASES: Readonly<Record<string, readonly string[]>> = {
  SP500: ["SP500", "SPX", "SPY", "ES", "US500"],
  NDQ100: ["NDQ100", "XYZ100", "QQQ", "NDX", "NQ", "US100"],
  XAU: ["XAU", "GOLD", "PAXG", "GLD"],
  XAG: ["XAG", "SILVER", "SLV"],
  OIL: ["OIL", "USOIL", "CL", "WTI", "USO", "BRENT"],
  NATGAS: ["NATGAS", "NG", "UNG"],
  COPPER: ["COPPER", "HG", "CPER"],
  DXY: ["DXY", "UUP", "DX"],
  TLT: ["TLT", "US10Y", "ZN"],
  EUR: ["EUR", "EURUSD", "FXE"],
};

function findTapeInstrument(
  symbol: string,
  instruments: Instrument[],
): Instrument | undefined {
  const aliases = TAPE_SYMBOL_ALIASES[symbol] ?? [symbol];
  for (const alias of aliases) {
    const found = instruments.find((inst) => {
      const clean = cleanDisplayTicker(inst.symbol).toUpperCase();
      const base = baseTickerFromSymbol(inst.symbol).toUpperCase();
      return clean === alias || base === alias;
    });
    if (found) return found;
  }
  return undefined;
}

function formatTapePrice(px?: number): string {
  if (typeof px !== "number" || !Number.isFinite(px) || px <= 0) return "";
  if (px >= 10000) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 0 })}`;
  }
  if (px >= 100) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 1 })}`;
  }
  if (px >= 1) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 2 })}`;
  }
  return `$${px.toPrecision(3)}`;
}

function cleanFlashHeadline(raw: string): string {
  return raw
    .replace(
      /^(?:JUST\s+IN|BREAKING(?:\s+NEWS)?|ALERT|FLASH|URGENT|UPDATE\s*\d*)\s*[:\-–—|]+\s*/i,
      "",
    )
    .trim();
}

function shortPredictionLabel(q: string): string {
  const cleaned = q
    .replace(/^Will\s+(the\s+)?/i, "")
    .replace(/\?+$/, "")
    .trim();
  return cleaned.length > 30 ? `${cleaned.slice(0, 29)}…` : cleaned;
}

const TapeTickerChip = memo(function TapeTickerChip({
  symbol,
  instrument,
  onQuickTrade,
}: {
  symbol: string;
  instrument?: Instrument;
  onQuickTrade?: (opts: {
    symbol: string;
    venue?: string;
    label?: string;
    markPrice?: number;
    change24hPct?: number;
  }) => void;
}) {
  const venue = instrument?.venue ?? "hyperliquid";
  const tradeSymbol = instrument?.symbol ?? symbol;
  const quote = useLivePrice(venue, tradeSymbol, {
    coinId: instrument?.coinId,
  });
  const price = quote?.price ?? instrument?.markPrice;
  const chg = quote?.change24hPct ?? instrument?.change24hPct;
  const tone =
    typeof chg === "number" && chg > 0.05
      ? "is-bull"
      : typeof chg === "number" && chg < -0.05
        ? "is-bear"
        : "is-flat";
  const priceStr = formatTapePrice(price);
  const chgStr =
    typeof chg === "number" && Number.isFinite(chg)
      ? formatSignedPct(chg)
      : "—";

  return (
    <button
      type="button"
      className={`nws-tape-chip ${tone}`}
      data-testid={`tape-ticker-${symbol}`}
      title={`${symbol}${priceStr ? ` ${priceStr}` : ""} (${chgStr})`}
      onClick={() =>
        onQuickTrade?.({
          symbol: tradeSymbol,
          venue,
          label: symbol,
          markPrice: price,
          change24hPct: chg,
        })
      }
    >
      <AssetBadge symbol={tradeSymbol} venue={venue} label={symbol} size="xs" />
      <span className="nws-tape-sym f-mono">{symbol}</span>
      {priceStr && <span className="nws-tape-px f-mono">{priceStr}</span>}
      <span className={`nws-tape-chg f-mono ${tone}`}>{chgStr}</span>
    </button>
  );
});

export interface NewsMarketTapeProps {
  t: (key: string) => string;
  topic: NewsTopicKey;
  instruments: Instrument[];
  events: IntelEvent[];
  predictions: PredictionList | null;
  sentimentPulse: SentimentPulseSummary;
  squawkEnabled: boolean;
  onToggleSquawk: () => void;
  onSelectEvent: (ev: IntelEvent) => void;
  onQuickTrade?: (opts: {
    symbol: string;
    venue?: string;
    label?: string;
    markPrice?: number;
    change24hPct?: number;
  }) => void;
  onTradeMarket?: (
    market: PredictionMarket,
    initialOutcome?: "YES" | "NO",
  ) => void;
}

export function NewsMarketTape({
  t,
  topic,
  instruments,
  events,
  predictions,
  sentimentPulse,
  squawkEnabled,
  onToggleSquawk,
  onSelectEvent,
  onQuickTrade,
  onTradeMarket,
}: NewsMarketTapeProps) {
  const symbols = useMemo(() => getMarketTapeSymbolsForTopic(topic), [topic]);
  const showPredChips = topicUsesPredictionTape(topic);

  const tapePredictions = useMemo(() => {
    if (!showPredChips || !predictions?.markets?.length) return [];
    return predictions.markets
      .filter(
        (m) => m.venue === "polymarket" && m.yesProb > 0.01 && m.yesProb < 0.99,
      )
      .slice(0, 5);
  }, [showPredChips, predictions]);

  const breakingFlash = useMemo(() => {
    if (!events.length) return null;
    const newestPub = events.reduce(
      (max, ev) => (ev.publishedAt > max ? ev.publishedAt : max),
      0,
    );
    const recentCutoff = newestPub > 0 ? newestPub - 3600 : 0;
    const pool = events.filter(
      (ev) => ev.publishedAt === 0 || ev.publishedAt >= recentCutoff,
    );
    const fast = pool.find(
      (ev) =>
        ev.lane === "fast" || ev.urgency >= 0.72 || (ev.importance ?? 0) >= 70,
    );
    return fast ?? null;
  }, [events]);

  const bullPct = Math.round(sentimentPulse.bullPct);
  const bearPct = Math.round(sentimentPulse.bearPct);
  const moodScore = Math.max(
    0,
    Math.min(100, Math.round(50 + (bullPct - bearPct) / 2)),
  );
  const moodTone =
    moodScore >= 58 ? "is-bull" : moodScore <= 42 ? "is-bear" : "is-flat";
  const moodLabel =
    moodScore >= 58
      ? t("Bullish")
      : moodScore <= 42
        ? t("Bearish")
        : t("Neutral");

  return (
    <div
      className="nws-market-tape"
      data-testid="news-market-tape"
      role="region"
      aria-label={t("Market Tape")}
    >
      <div className="nws-tape-track">
        {tapePredictions.map((m) => {
          const yesCents = Math.round(m.yesProb * 100);
          const delta = m.change24h;
          const dTone =
            typeof delta === "number" && delta > 0.005
              ? "is-bull"
              : typeof delta === "number" && delta < -0.005
                ? "is-bear"
                : "is-flat";
          return (
            <button
              key={m.id}
              type="button"
              className={`nws-tape-chip is-pred ${dTone}`}
              title={`${m.question} · YES ${yesCents}¢`}
              onClick={() => onTradeMarket?.(m, "YES")}
            >
              <span className={`nws-tape-dot ${dTone}`} aria-hidden="true" />
              <span className="nws-tape-pred-q">
                {shortPredictionLabel(m.question)}
              </span>
              <span className="nws-tape-chg f-mono is-accent">{yesCents}¢</span>
            </button>
          );
        })}

        {symbols.map((sym) => (
          <TapeTickerChip
            key={sym}
            symbol={sym}
            instrument={findTapeInstrument(sym, instruments)}
            onQuickTrade={onQuickTrade}
          />
        ))}
      </div>

      <div className="nws-tape-right">
        {breakingFlash && (
          <button
            type="button"
            className="nws-tape-flash"
            data-testid="news-tape-flash"
            title={`${breakingFlash.sourceName}: ${displayEventTitle(breakingFlash)}`}
            onClick={() => onSelectEvent(breakingFlash)}
          >
            <Zap size={10} className="nws-fast-ico" aria-hidden="true" />
            <span className="nws-tape-flash-txt">
              {cleanFlashHeadline(displayEventTitle(breakingFlash))}
            </span>
            {breakingFlash.publishedAt > 0 && (
              <span className="nws-tape-flash-age f-mono">
                {formatRelativeTime(breakingFlash.publishedAt)}
              </span>
            )}
          </button>
        )}

        <div
          className="nws-tape-mood"
          data-testid="news-tape-mood"
          title={`${moodLabel} · ${bullPct}% ${t("Bullish")} / ${bearPct}% ${t("Bearish")}`}
        >
          <span className={`nws-status-dot ${moodTone}`} aria-hidden="true" />
          <span className="f-mono nws-tape-mood-val">{moodScore}</span>
          <span className="nws-tape-mood-bar" aria-hidden="true">
            <span
              className="nws-tape-mood-bull"
              style={{ width: `${bullPct}%` }}
            />
            <span
              className="nws-tape-mood-bear"
              style={{ width: `${bearPct}%` }}
            />
          </span>
        </div>

        <button
          type="button"
          className={`nws-tape-squawk ${squawkEnabled ? "is-active" : ""}`}
          data-testid="news-squawk-toggle"
          aria-pressed={squawkEnabled}
          title={squawkEnabled ? t("Squawk on") : t("Squawk muted")}
          aria-label={t("Audio Squawk")}
          onClick={onToggleSquawk}
        >
          {squawkEnabled ? (
            <Volume2 size={12} aria-hidden="true" />
          ) : (
            <VolumeX size={12} aria-hidden="true" />
          )}
        </button>
      </div>
    </div>
  );
}
