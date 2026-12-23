import {
  formatCatalystLabel,
  formatCompactUSD,
  formatMarketEndDate,
  formatSignedDeltaPct,
  type IntelEvent,
} from "../../news";

import {
  resolveEffectiveTopic,
  type NewsPaneInstance,
  type NewsTopicKey,
} from "./news-desk-templates";

import { NewsRegimeGauge } from "./NewsRegimeGauge";

import type { NewsCommandTerminalProps } from "./NewsCommandTerminal";

type TopicPane = {
  isPrimary: boolean;
  pane: NewsPaneInstance;
  topic: NewsTopicKey;
};
export function PredictionsPane({
  t,
  pane,
  topic,
  isPrimary,
  predictions,
  onTradeMarket,
}: TopicPane &
  Pick<NewsCommandTerminalProps, "t" | "predictions" | "onTradeMarket">) {
  const effTopic = resolveEffectiveTopic(topic, pane);
  let list = (predictions?.markets ?? []).filter(
    (m) => m.venue.toLowerCase() === "polymarket",
  );
  if (
    effTopic !== "all" &&
    effTopic !== "markets" &&
    effTopic !== "predictions"
  ) {
    const matched = list.filter((m) => {
      const c = (m.category || "").toLowerCase();
      if (effTopic === "geo") {
        return c === "geopolitics" || c === "conflict" || c === "policy";
      }
      if (effTopic === "commodities") {
        return c === "energy" || c === "commodities" || c === "geopolitics";
      }
      return c === effTopic;
    });
    if (matched.length > 0) list = matched;
  }
  const visible = list.slice(0, 20);

  return (
    <article
      className="f-panel nws-cmd-card"
      data-testid={
        isPrimary
          ? "terminal-panel-predictions"
          : `terminal-pred-${pane.instanceId}`
      }
    >
      <div
        className="nws-cmd-pred-list"
        data-testid={isPrimary ? "intel-predictions-list" : undefined}
      >
        {visible.length === 0 ? (
          <p className="nws-empty-inline">
            {t("No active markets for this filter.")}
          </p>
        ) : (
          visible.map((mkt) => {
            const yesPct = Math.max(
              1,
              Math.min(99, Math.round(mkt.yesProb * 100)),
            );
            const noPct = 100 - yesPct;
            return (
              <div key={mkt.id} className="nws-cmd-pred-row">
                <div className="nws-cmd-pred-top">
                  <span className="nws-cmd-pred-q">
                    <span>{mkt.question}</span>
                  </span>
                  <div className="nws-cmd-pred-right">
                    <div className="nws-odds-pair">
                      <button
                        type="button"
                        className="nws-odds-btn is-yes f-mono"
                        title={t("Buy YES")}
                        onClick={() => onTradeMarket(mkt, "YES")}
                      >
                        {`YES ${yesPct}¢`}
                      </button>
                      <button
                        type="button"
                        className="nws-odds-btn is-no f-mono"
                        title={t("Buy NO")}
                        onClick={() => onTradeMarket(mkt, "NO")}
                      >
                        {`NO ${noPct}¢`}
                      </button>
                    </div>
                  </div>
                </div>
                <div className="nws-prob-split-bar" aria-hidden="true">
                  <div
                    className="nws-prob-yes"
                    style={{ width: `${yesPct}%` }}
                  />
                  <div className="nws-prob-no" style={{ width: `${noPct}%` }} />
                </div>
                {(mkt.volume24h > 0 || mkt.endDate) && (
                  <div className="nws-cmd-pred-foot f-mono">
                    {mkt.volume24h > 0 && (
                      <span>{`Vol ${formatCompactUSD(mkt.volume24h)}`}</span>
                    )}
                    {mkt.endDate && (
                      <span>{formatMarketEndDate(mkt.endDate)}</span>
                    )}
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>
    </article>
  );
}

export function PulsePane({
  t,
  pane,
  topic,
  isPrimary,
  pulseSnapshot,
  paneEvents,
  sentimentPulse,
}: TopicPane &
  Pick<NewsCommandTerminalProps, "t" | "pulseSnapshot" | "sentimentPulse"> & {
    paneEvents: IntelEvent[];
  }) {
  const sentiment4D = pulseSnapshot?.sentiment4D;
  let bull = 0;
  let bear = 0;
  let neut = 0;
  for (const ev of paneEvents) {
    if (ev.sentiment === "bullish") bull += 1;
    else if (ev.sentiment === "bearish") bear += 1;
    else neut += 1;
  }
  const tot = Math.max(1, paneEvents.length);
  const localPulse =
    paneEvents.length > 0
      ? {
          bullPct: Math.round((bull / tot) * 100),
          neutPct: Math.round((neut / tot) * 100),
          bearPct: Math.round((bear / tot) * 100),
        }
      : sentimentPulse;

  const score =
    sentiment4D && pane.scopeMode === "desk" && topic === "all"
      ? Math.max(
          0,
          Math.min(
            100,
            Math.round(
              50 +
                (sentiment4D.toneScore * 0.5 +
                  (sentiment4D.hasMarketData
                    ? sentiment4D.marketScore * 0.3
                    : 0) +
                  (sentiment4D.hasOddsData
                    ? sentiment4D.crowdOddsScore * 0.2
                    : 0)) *
                  50,
            ),
          ),
        )
      : Math.max(
          0,
          Math.min(
            100,
            Math.round(50 + (localPulse.bullPct - localPulse.bearPct) * 0.5),
          ),
        );

  const alignLabel = sentiment4D
    ? t(
        sentiment4D.alignment === "aligned"
          ? "Aligned"
          : sentiment4D.alignment === "diverging"
            ? "Diverging"
            : "Neutral",
      )
    : undefined;

  const fourDRows = sentiment4D
    ? [
        {
          label: t("Tone"),
          val: `${sentiment4D.toneScore >= 0 ? "+" : ""}${sentiment4D.toneScore.toFixed(2)}`,
          pct: Math.min(100, Math.round(Math.abs(sentiment4D.toneScore) * 100)),
          tone:
            sentiment4D.toneScore > 0.08
              ? "is-bull"
              : sentiment4D.toneScore < -0.08
                ? "is-bear"
                : "is-neutral",
        },
        {
          label: t("Market Reaction"),
          val: sentiment4D.hasMarketData
            ? formatSignedDeltaPct(sentiment4D.marketScore * 100)
            : "—",
          pct: sentiment4D.hasMarketData
            ? Math.min(100, Math.round(Math.abs(sentiment4D.marketScore) * 100))
            : 0,
          tone: !sentiment4D.hasMarketData
            ? "is-neutral"
            : sentiment4D.marketScore > 0.05
              ? "is-bull"
              : sentiment4D.marketScore < -0.05
                ? "is-bear"
                : "is-neutral",
        },
        {
          label: t("Crowd Odds"),
          val: sentiment4D.hasOddsData
            ? formatSignedDeltaPct(sentiment4D.crowdOddsScore * 100)
            : "—",
          pct: sentiment4D.hasOddsData
            ? Math.min(
                100,
                Math.round(Math.abs(sentiment4D.crowdOddsScore) * 100),
              )
            : 0,
          tone: !sentiment4D.hasOddsData
            ? "is-neutral"
            : sentiment4D.crowdOddsScore > 0.05
              ? "is-bull"
              : sentiment4D.crowdOddsScore < -0.05
                ? "is-bear"
                : "is-neutral",
        },
        {
          label: t("Velocity Z"),
          val: `${sentiment4D.velocityZScore.toFixed(1)}σ`,
          pct: Math.min(
            100,
            Math.round((Math.abs(sentiment4D.velocityZScore) / 3) * 100),
          ),
          tone:
            Math.abs(sentiment4D.velocityZScore) >= 1.5
              ? "is-accent"
              : "is-neutral",
        },
      ]
    : [];

  return (
    <article
      className="f-panel nws-cmd-card nws-pulse-compact"
      data-testid={
        isPrimary ? "news-sentiment-pulse" : `terminal-pulse-${pane.instanceId}`
      }
    >
      <NewsRegimeGauge score={score} t={t} alignmentLabel={alignLabel} />
      <div className="nws-cmd-pulse-bars">
        <div className="nws-pulse-bar" aria-hidden="true">
          <div
            className="nws-pulse-seg is-bull"
            style={{ width: `${localPulse.bullPct}%` }}
          />
          <div
            className="nws-pulse-seg is-neutral"
            style={{ width: `${localPulse.neutPct}%` }}
          />
          <div
            className="nws-pulse-seg is-bear"
            style={{ width: `${localPulse.bearPct}%` }}
          />
        </div>
        <div className="nws-cmd-pulse-nums f-mono">
          <span className="is-bull">{`${t("Bullish")} ${localPulse.bullPct}%`}</span>
          <span>{`${t("Neutral")} ${localPulse.neutPct}%`}</span>
          <span className="is-bear">{`${t("Bearish")} ${localPulse.bearPct}%`}</span>
        </div>
      </div>
      {fourDRows.length > 0 && (
        <div className="nws-4d-micro-list f-mono">
          {fourDRows.map((row) => (
            <div key={row.label} className="nws-4d-micro-row">
              <span className="nws-4d-micro-lbl">{row.label}</span>
              <span className="nws-4d-micro-track" aria-hidden="true">
                <span
                  className={`nws-4d-micro-fill ${row.tone}`}
                  style={{
                    width: `${Math.max(row.pct > 0 ? 8 : 0, row.pct)}%`,
                  }}
                />
              </span>
              <strong className={`nws-4d-micro-val ${row.tone}`}>
                {row.val}
              </strong>
            </div>
          ))}
        </div>
      )}
      {(pulseSnapshot?.catalystHeatmap?.length ?? 0) > 0 && (
        <div className="nws-cmd-catalyst-pills">
          {pulseSnapshot!.catalystHeatmap.slice(0, 5).map((c) => (
            <span key={c.catalyst} className="f-pill f-mono">
              {`${formatCatalystLabel(c.catalyst)} · ${c.count}`}
            </span>
          ))}
        </div>
      )}
    </article>
  );
}

export function BreadthPane({
  t,
  pulseSnapshot,
}: Pick<NewsCommandTerminalProps, "t" | "pulseSnapshot">) {
  const items = pulseSnapshot?.narrativeBreadth ?? [];
  return (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-breadth"
    >
      {items.length === 0 ? (
        <p className="nws-empty-inline">
          {t("No stories synced yet for this window.")}
        </p>
      ) : (
        <div className="nws-breadth-list">
          {items.slice(0, 7).map((row) => {
            const total = Math.max(1, row.storyCount);
            const bPct = Math.round((row.bullish / total) * 100);
            const nPct = Math.round((row.neutral / total) * 100);
            const rPct = Math.max(0, 100 - bPct - nPct);
            return (
              <div key={row.category} className="nws-breadth-row">
                <div className="nws-breadth-head f-mono">
                  <span className="nws-breadth-cat">{row.category}</span>
                  <span className="nws-pill-count">{`${row.storyCount} ${t("stories")}`}</span>
                </div>
                <div className="nws-pulse-bar" aria-hidden="true">
                  <div
                    className="nws-pulse-seg is-bull"
                    style={{ width: `${bPct}%` }}
                  />
                  <div
                    className="nws-pulse-seg is-neutral"
                    style={{ width: `${nPct}%` }}
                  />
                  <div
                    className="nws-pulse-seg is-bear"
                    style={{ width: `${rPct}%` }}
                  />
                </div>
              </div>
            );
          })}
        </div>
      )}
    </article>
  );
}
