import { memo, useMemo } from "react";
import { ShieldAlert, Volume2, VolumeX, Zap } from "../../icons";
import { useLivePrice } from "../../live-price-store";
import type { Instrument } from "../../market-data";
import {
  baseTickerFromSymbol,
  formatSignedPct,
  type IntelEvent,
  type PredictionList,
  type PredictionMarket,
  type PulseSnapshot,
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
  pulseSnapshot?: PulseSnapshot | null;
  sentimentPulse: SentimentPulseSummary;
  squawkEnabled: boolean;
  onToggleSquawk: () => void;
  onSelectEvent?: (ev: IntelEvent) => void;
  onSelectWarning?: () => void;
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
  pulseSnapshot,
  sentimentPulse,
  squawkEnabled,
  onToggleSquawk,
  onSelectWarning,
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

  const bullPct = Math.round(sentimentPulse.bullPct);
  const bearPct = Math.round(sentimentPulse.bearPct);
  const neutralPct = Math.max(0, 100 - bullPct - bearPct);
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

  const warningState = useMemo(() => {
    const newestPub = events.reduce(
      (max, ev) => (ev.publishedAt > max ? ev.publishedAt : max),
      0,
    );
    const cutoff = newestPub > 0 ? newestPub - 1800 : 0;
    let urgentCount = 0;
    for (const ev of events) {
      if (ev.publishedAt > 0 && ev.publishedAt < cutoff) continue;
      if (
        ev.lane === "fast" ||
        ev.urgency >= 0.72 ||
        (ev.importance ?? 0) >= 75
      ) {
        urgentCount += 1;
      }
    }
    const velocityZ = pulseSnapshot?.sentiment4D?.velocityZScore ?? 0;
    const diverging = pulseSnapshot?.sentiment4D?.alignment === "diverging";

    let level: 1 | 2 | 3 | 4 = 1;
    let label = t("Calm");
    let tone: "is-calm" | "is-watch" | "is-warn" | "is-alert" = "is-calm";
    if (urgentCount >= 5 || velocityZ >= 6 || bearPct >= 45) {
      level = 4;
      label = t("Alert");
      tone = "is-alert";
    } else if (
      urgentCount >= 2 ||
      velocityZ >= 3 ||
      bearPct >= 30 ||
      diverging
    ) {
      level = 3;
      label = t("Elevated");
      tone = "is-warn";
    } else if (
      urgentCount >= 1 ||
      velocityZ >= 1.5 ||
      bullPct + bearPct >= 25
    ) {
      level = 2;
      label = t("Watch");
      tone = "is-watch";
    }
    return { level, label, tone, urgentCount, velocityZ, diverging };
  }, [events, pulseSnapshot, bullPct, bearPct, t]);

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
        <div
          className="nws-tape-mood is-expanded"
          data-testid="news-tape-mood"
          title={`${moodLabel} (${moodScore}/100) · ${bullPct}% ${t("Bullish")} · ${neutralPct}% ${t("Neutral")} · ${bearPct}% ${t("Bearish")}`}
        >
          <span className={`nws-status-dot ${moodTone}`} aria-hidden="true" />
          <span className="f-mono nws-tape-mood-val">{moodScore}</span>
          <span className="nws-tape-mood-bar" aria-hidden="true">
            <span
              className="nws-tape-mood-bull"
              style={{ width: `${bullPct}%` }}
            />
            <span
              className="nws-tape-mood-neu"
              style={{ width: `${neutralPct}%` }}
            />
            <span
              className="nws-tape-mood-bear"
              style={{ width: `${bearPct}%` }}
            />
          </span>
          <span className="f-mono nws-tape-mood-pcts">
            <span className="is-bull">{bullPct}%</span>
            <span className="nws-tape-mood-sep">/</span>
            <span className="is-bear">{bearPct}%</span>
          </span>
        </div>

        <button
          type="button"
          className={`nws-tape-warn ${warningState.tone}`}
          data-testid="news-tape-warning"
          title={`${t("Risk")}: ${warningState.label} · ${warningState.urgentCount} ${t("Fast")} · ${warningState.velocityZ.toFixed(1)}σ${warningState.diverging ? ` · ${t("Diverging")}` : ""}`}
          onClick={() => onSelectWarning?.()}
        >
          <ShieldAlert size={11} aria-hidden="true" />
          <span className="nws-tape-warn-pips" aria-hidden="true">
            {[1, 2, 3, 4].map((pip) => (
              <span
                key={pip}
                className={`nws-tape-warn-pip ${pip <= warningState.level ? "is-on" : ""}`}
              />
            ))}
          </span>
          <span className="nws-tape-warn-lbl">{warningState.label}</span>
          {warningState.urgentCount > 0 && (
            <span className="nws-tape-warn-cnt f-mono">
              <Zap size={9} aria-hidden="true" />
              {warningState.urgentCount}
            </span>
          )}
        </button>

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
