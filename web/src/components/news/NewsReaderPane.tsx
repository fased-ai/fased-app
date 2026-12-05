import { safeHttpsHref } from "../../agents-v2";
import {
  CandlestickChart,
  ExternalLink,
  MessageSquare,
  ShieldCheck,
  Zap,
} from "../../icons";
import {
  formatCompactUSD,
  formatMarketEndDate,
  formatProbPct,
  formatRelativeTime,
  formatSignedDeltaPct,
  newsPriorityLabel,
  venueDisplayName,
  type IntelEvent,
  type PredictionArbitrage,
  type PredictionList,
  type PredictionMarket,
} from "../../news";

export type PredictionVenueFilter = "" | "polymarket" | "kalshi";

export interface SentimentPulseSummary {
  bullish: number;
  neutral: number;
  bearish: number;
  bullPct: number;
  neutPct: number;
  bearPct: number;
}

export interface NewsReaderPaneProps {
  t: (key: string) => string;
  selectedEvent: IntelEvent | null;
  sentimentPulse: SentimentPulseSummary;
  predictions: PredictionList | null;
  visibleMarkets: PredictionMarket[];
  predVenue: PredictionVenueFilter;
  sentimentText: (sentiment: string) => string;
  sentimentTone: (sentiment: string) => string;
  onSelectPredVenue: (venue: PredictionVenueFilter) => void;
  onOpenTickerChart: (symbol: string, sentiment?: string) => void;
  onAskAgent: (ev: IntelEvent) => void;
  onCreateAlertFromEvent: (ev: IntelEvent) => void;
  onCreateTaskFromArbitrage: (arb: PredictionArbitrage) => void;
}

export function NewsReaderPane({
  t,
  selectedEvent,
  sentimentPulse,
  predictions,
  visibleMarkets,
  predVenue,
  sentimentText,
  sentimentTone,
  onSelectPredVenue,
  onOpenTickerChart,
  onAskAgent,
  onCreateAlertFromEvent,
  onCreateTaskFromArbitrage,
}: NewsReaderPaneProps) {
  return (
    <aside className="nws-right" aria-label={t("Reader and markets")}>
      <article className="f-panel nws-reader" data-testid="intel-inspector">
        {selectedEvent ? (
          <>
            <div className="nws-reader-meta">
              <span className="nws-reader-source">
                {selectedEvent.verified && (
                  <ShieldCheck size={13} aria-hidden="true" />
                )}
                <span>{selectedEvent.sourceName}</span>
              </span>
              {selectedEvent.publishedAt > 0 && (
                <span className="nws-age f-mono">
                  {formatRelativeTime(selectedEvent.publishedAt)}
                </span>
              )}
            </div>

            <h2 className="nws-reader-title">{selectedEvent.title}</h2>

            <div className="nws-reader-badges">
              {newsPriorityLabel(selectedEvent.urgency) && (
                <span
                  className={`f-pill ${newsPriorityLabel(selectedEvent.urgency) === "High" ? "is-danger" : ""}`}
                >
                  {t(newsPriorityLabel(selectedEvent.urgency))}
                </span>
              )}
              <span className="f-pill f-mono">
                {`${t("Urgency")} ${Math.round(selectedEvent.urgency * 100)}%`}
              </span>
              {selectedEvent.confidence > 0 && (
                <span className="f-pill f-mono">
                  {`${t("Confidence")} ${Math.round(selectedEvent.confidence * 100)}%`}
                </span>
              )}
              <span
                className={`nws-sentiment-text ${sentimentTone(selectedEvent.sentiment)}`}
              >
                {sentimentText(selectedEvent.sentiment)}
              </span>
              {selectedEvent.region && (
                <span className="f-pill f-mono">
                  {selectedEvent.region.toUpperCase()}
                </span>
              )}
              {selectedEvent.scoreProvider &&
                !selectedEvent.scoreProvider
                  .toLowerCase()
                  .startsWith("deterministic") && (
                  <span className="f-pill f-mono">
                    {selectedEvent.scoreProvider}
                  </span>
                )}
            </div>

            {selectedEvent.summary && (
              <p className="nws-reader-summary">{selectedEvent.summary}</p>
            )}

            {(selectedEvent.tickers?.length ?? 0) > 0 && (
              <div className="f-chip-group">
                {selectedEvent.tickers!.map((tk) => (
                  <button
                    key={tk}
                    type="button"
                    className="nws-ticker-chip f-mono"
                    onClick={() =>
                      onOpenTickerChart(tk, selectedEvent.sentiment)
                    }
                  >
                    <CandlestickChart size={11} aria-hidden="true" />
                    <span>{tk}</span>
                  </button>
                ))}
              </div>
            )}

            <div className="nws-reader-actions">
              <button
                type="button"
                className="wt-btn-rose-sm"
                onClick={() => onAskAgent(selectedEvent)}
              >
                <MessageSquare size={13} aria-hidden="true" />
                <span>{t("Ask in Chat")}</span>
              </button>
              {selectedEvent.tickers?.[0] && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() =>
                    onOpenTickerChart(
                      selectedEvent.tickers![0],
                      selectedEvent.sentiment,
                    )
                  }
                >
                  <CandlestickChart size={13} aria-hidden="true" />
                  <span>{`${t("Trade")} ${selectedEvent.tickers[0]}`}</span>
                </button>
              )}
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => onCreateAlertFromEvent(selectedEvent)}
              >
                <Zap size={13} aria-hidden="true" />
                <span>{t("Create Task")}</span>
              </button>
              {safeHttpsHref(selectedEvent.url) && (
                <a
                  href={safeHttpsHref(selectedEvent.url)}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="f-icon-btn"
                  title={t("Open source")}
                  aria-label={t("Open source")}
                >
                  <ExternalLink size={13} aria-hidden="true" />
                </a>
              )}
            </div>
          </>
        ) : (
          <p className="nws-empty-inline">
            {t("Select a headline to inspect details.")}
          </p>
        )}
      </article>

      <div className="f-panel nws-pulse" data-testid="news-sentiment-pulse">
        <h2 className="nws-card-heading">{t("Sentiment Pulse")}</h2>
        <div className="nws-sentiment-bars">
          <div className="nws-sentiment-row">
            <span className="nws-sentiment-text is-bull">{t("Bullish")}</span>
            <div className="nws-prob-bar">
              <div
                className="nws-prob-fill is-bull"
                style={{ width: `${sentimentPulse.bullPct}%` }}
              />
            </div>
            <strong className="f-mono">{sentimentPulse.bullish}</strong>
          </div>
          <div className="nws-sentiment-row">
            <span className="nws-sentiment-text is-neutral">
              {t("Neutral")}
            </span>
            <div className="nws-prob-bar">
              <div
                className="nws-prob-fill is-neutral"
                style={{ width: `${sentimentPulse.neutPct}%` }}
              />
            </div>
            <strong className="f-mono">{sentimentPulse.neutral}</strong>
          </div>
          <div className="nws-sentiment-row">
            <span className="nws-sentiment-text is-bear">{t("Bearish")}</span>
            <div className="nws-prob-bar">
              <div
                className="nws-prob-fill is-bear"
                style={{ width: `${sentimentPulse.bearPct}%` }}
              />
            </div>
            <strong className="f-mono">{sentimentPulse.bearish}</strong>
          </div>
        </div>
      </div>

      <div className="f-panel nws-markets">
        <div className="nws-markets-head">
          <h2 className="nws-card-heading">{t("Prediction Markets")}</h2>
          <div
            className="f-seg nws-venue-seg"
            role="group"
            aria-label={t("Prediction venue")}
          >
            {(
              [
                ["", "All"],
                ["polymarket", "Polymarket"],
                ["kalshi", "Kalshi"],
              ] as const
            ).map(([v, lbl]) => (
              <button
                key={v || "all"}
                type="button"
                aria-pressed={predVenue === v}
                onClick={() => onSelectPredVenue(v)}
              >
                {v === "" ? t(lbl) : lbl}
              </button>
            ))}
          </div>
        </div>

        <div className="nws-markets-list" data-testid="intel-predictions-list">
          {(predictions?.arbitrage ?? []).map((arb) => (
            <article className="nws-arb-card" key={arb.id}>
              <div className="nws-mkt-top">
                <strong>{arb.topic}</strong>
                <span className="f-pill is-warn f-mono">
                  {t("Spread")} {arb.spreadPct.toFixed(1)}%
                </span>
              </div>
              <div className="nws-mkt-meta f-mono">
                <span className="f-pill">
                  Polymarket {formatProbPct(arb.polymarketProb)}
                </span>
                <span className="f-pill">
                  Kalshi {formatProbPct(arb.kalshiProb)}
                </span>
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => onCreateTaskFromArbitrage(arb)}
                >
                  <Zap size={11} aria-hidden="true" />
                  <span>{t("Create Task")}</span>
                </button>
              </div>
            </article>
          ))}

          {visibleMarkets.map((mkt) => {
            const delta = formatSignedDeltaPct(mkt.change24h);
            const end = formatMarketEndDate(mkt.endDate);
            const href = safeHttpsHref(mkt.url);
            return (
              <article className="nws-mkt-card" key={mkt.id}>
                <div className="nws-mkt-top">
                  {href ? (
                    <a
                      href={href}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="nws-mkt-link"
                    >
                      {mkt.question}
                    </a>
                  ) : (
                    <strong>{mkt.question}</strong>
                  )}
                  <span className="f-pill f-mono">
                    {formatProbPct(mkt.yesProb)}
                  </span>
                </div>
                <div className="nws-prob-bar">
                  <div
                    className={`nws-prob-fill ${mkt.venue.toLowerCase() === "kalshi" ? "is-kalshi" : "is-poly"}`}
                    style={{
                      width: `${Math.max(4, Math.min(100, mkt.yesProb * 100))}%`,
                    }}
                  />
                </div>
                <div className="nws-mkt-meta">
                  <span className="f-pill">{venueDisplayName(mkt.venue)}</span>
                  <span className="f-mono nws-mkt-stat">
                    {formatCompactUSD(mkt.volume24h)}
                  </span>
                  {delta && (
                    <span
                      className={`f-mono nws-mkt-delta ${delta.startsWith("+") ? "is-bull" : "is-bear"}`}
                    >
                      {delta}
                    </span>
                  )}
                  {end && <span className="f-mono nws-mkt-stat">{end}</span>}
                </div>
              </article>
            );
          })}

          {visibleMarkets.length === 0 &&
            (predictions?.arbitrage?.length ?? 0) === 0 && (
              <p className="nws-empty-inline">
                {t("No active markets for this filter.")}
              </p>
            )}
        </div>
      </div>
    </aside>
  );
}
