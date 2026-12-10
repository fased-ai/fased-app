import {
  Activity,
  CandlestickChart,
  Sparkles,
  TrendingUp,
  Zap,
} from "../../icons";
import {
  formatCatalystLabel,
  formatCompactUSD,
  formatProbPct,
  formatSignedDeltaPct,
  venueDisplayName,
  type PredictionArbitrage,
  type PulseSnapshot,
} from "../../news";

export interface NewsPulseBoardProps {
  t: (key: string) => string;
  pulse: PulseSnapshot | null;
  busy: boolean;
  onSelectTicker: (symbol: string, tone?: string) => void;
  onSelectCatalyst: (catalyst: string) => void;
  onSelectStory: (storyId: string) => void;
  onAnalyzeStory: (storyId: string) => void;
  onCreateTaskFromArbitrage: (arb: PredictionArbitrage) => void;
}

function alignmentLabel(alignment: string, t: (key: string) => string): string {
  if (alignment === "aligned") return t("Aligned");
  if (alignment === "diverging") return t("Diverging");
  return t("Unverified");
}

function alignmentTone(alignment: string): string {
  if (alignment === "aligned") return "is-bull";
  if (alignment === "diverging") return "is-bear";
  return "is-neutral";
}

function signedScore(v: number): string {
  if (!Number.isFinite(v) || Math.abs(v) < 0.005) return "0.00";
  return `${v > 0 ? "+" : ""}${v.toFixed(2)}`;
}

function formatTapePrice(price?: number): string {
  if (!price || !Number.isFinite(price)) return "—";
  if (price >= 1000)
    return `$${price.toLocaleString(undefined, { maximumFractionDigits: 0 })}`;
  if (price >= 1) return `$${price.toFixed(2)}`;
  return `$${price.toFixed(4)}`;
}

export function NewsPulseBoard({
  t,
  pulse,
  busy,
  onSelectTicker,
  onSelectCatalyst,
  onSelectStory,
  onAnalyzeStory,
  onCreateTaskFromArbitrage,
}: NewsPulseBoardProps) {
  if (!pulse) {
    return (
      <div className="f-panel nws-pulse-loading" data-testid="news-pulse-board">
        <p>
          {busy ? t("Loading…") : t("No stories synced yet for this window.")}
        </p>
      </div>
    );
  }

  const s4 = pulse.sentiment4D;

  return (
    <div className="nws-pulse-view" data-testid="news-pulse-board">
      <section className="f-panel nws-4d-strip" aria-label={t("4D Sentiment")}>
        <div className="nws-4d-cell">
          <span className="nws-rail-label">{t("Tone")}</span>
          <strong
            className={`f-mono nws-4d-val ${s4.toneScore > 0.1 ? "is-bull" : s4.toneScore < -0.1 ? "is-bear" : "is-neutral"}`}
          >
            {signedScore(s4.toneScore)}
          </strong>
        </div>
        <div className="nws-4d-cell">
          <span className="nws-rail-label">{t("Market Reaction")}</span>
          <strong
            className={`f-mono nws-4d-val ${!s4.hasMarketData ? "is-neutral" : s4.marketScore > 0.05 ? "is-bull" : s4.marketScore < -0.05 ? "is-bear" : "is-neutral"}`}
          >
            {s4.hasMarketData ? signedScore(s4.marketScore) : "—"}
          </strong>
        </div>
        <div className="nws-4d-cell">
          <span className="nws-rail-label">{t("Crowd Odds")}</span>
          <strong
            className={`f-mono nws-4d-val ${!s4.hasOddsData ? "is-neutral" : s4.crowdOddsScore > 0.05 ? "is-bull" : s4.crowdOddsScore < -0.05 ? "is-bear" : "is-neutral"}`}
          >
            {s4.hasOddsData ? signedScore(s4.crowdOddsScore) : "—"}
          </strong>
        </div>
        <div className="nws-4d-cell">
          <span className="nws-rail-label">{t("Velocity Z")}</span>
          <strong className="f-mono nws-4d-val">
            {`${s4.velocityZScore.toFixed(1)}σ`}
          </strong>
        </div>
        <div className="nws-4d-cell">
          <span className="nws-rail-label">{t("Alignment")}</span>
          <strong
            className={`nws-sentiment-text ${alignmentTone(s4.alignment)}`}
            data-testid="news-4d-alignment"
          >
            {alignmentLabel(s4.alignment, t)}
          </strong>
        </div>
        <div className="nws-4d-cell nws-4d-split">
          <span className="nws-rail-label">{t("Wires vs Social")}</span>
          <div className="nws-4d-split-nums f-mono">
            <span>
              {t("Wires")} <b>{s4.verifiedWireBullPct}%</b> (
              {s4.verifiedWireCount})
            </span>
            <span>
              {t("Social")} <b>{s4.socialBullPct}%</b> ({s4.socialCount})
            </span>
          </div>
        </div>
      </section>

      <div className="nws-pulse-grid">
        {/* 1. Market Tape */}
        <section className="f-panel nws-board" data-testid="pulse-market-tape">
          <header className="nws-board-head">
            <h2 className="nws-card-heading">
              <TrendingUp size={13} aria-hidden="true" />
              <span>{t("Market Tape")}</span>
            </h2>
            <span className="f-mono nws-pill-count">
              {pulse.marketTape.length}
            </span>
          </header>
          <div className="nws-board-scroll f-table">
            {pulse.marketTape.map((tk) => (
              <div key={tk.symbol} className="f-row nws-board-row">
                <button
                  type="button"
                  className="nws-ticker-chip f-mono"
                  onClick={() => onSelectTicker(tk.symbol, tk.tone)}
                >
                  <CandlestickChart size={11} aria-hidden="true" />
                  <span>{tk.symbol}</span>
                </button>
                <span className="f-mono nws-board-price">
                  {formatTapePrice(tk.lastPrice)}
                </span>
                <span
                  className={`f-mono nws-board-chg ${!tk.hasMarketData ? "is-neutral" : (tk.change24hPct ?? 0) >= 0 ? "is-bull" : "is-bear"}`}
                >
                  {tk.hasMarketData
                    ? `${(tk.change24hPct ?? 0) >= 0 ? "+" : ""}${(tk.change24hPct ?? 0).toFixed(2)}%`
                    : "—"}
                </span>
                <span
                  className={`nws-sentiment-text ${alignmentTone(tk.alignment)}`}
                >
                  {alignmentLabel(tk.alignment, t)}
                </span>
                <span className="f-mono nws-pill-count">
                  {tk.storyCount}
                  {tk.fastCount > 0 ? ` · ${tk.fastCount}F` : ""}
                </span>
              </div>
            ))}
            {pulse.marketTape.length === 0 && (
              <p className="nws-empty-inline">
                {t("No tickers mentioned yet.")}
              </p>
            )}
          </div>
        </section>

        {/* 2. Catalyst Heatmap */}
        <section
          className="f-panel nws-board"
          data-testid="pulse-catalyst-heatmap"
        >
          <header className="nws-board-head">
            <h2 className="nws-card-heading">
              <Activity size={13} aria-hidden="true" />
              <span>{t("Catalyst Heatmap")}</span>
            </h2>
            <span className="f-mono nws-pill-count">
              {pulse.catalystHeatmap.length}
            </span>
          </header>
          <div className="nws-board-scroll f-table">
            {pulse.catalystHeatmap.map((cell) => {
              const total = Math.max(1, cell.count);
              const bullW = Math.round((cell.bullish / total) * 100);
              const bearW = Math.round((cell.bearish / total) * 100);
              return (
                <button
                  key={cell.catalyst}
                  type="button"
                  className="f-row nws-board-row nws-heat-btn"
                  onClick={() => onSelectCatalyst(cell.catalyst)}
                >
                  <span className="nws-heat-name">
                    {formatCatalystLabel(cell.catalyst)}
                  </span>
                  <div className="nws-heat-bar" aria-hidden="true">
                    <span
                      className="nws-heat-bull"
                      style={{ width: `${bullW}%` }}
                    />
                    <span
                      className="nws-heat-bear"
                      style={{ width: `${bearW}%` }}
                    />
                  </div>
                  <span className="f-mono nws-pill-count">
                    {`Imp ${cell.avgImportance}`}
                  </span>
                  <strong className="f-mono">{cell.count}</strong>
                </button>
              );
            })}
            {pulse.catalystHeatmap.length === 0 && (
              <p className="nws-empty-inline">{t("No active catalysts.")}</p>
            )}
          </div>
        </section>

        {/* 3. Story Velocity Matrix */}
        <section
          className="f-panel nws-board nws-board-wide"
          data-testid="pulse-velocity-matrix"
        >
          <header className="nws-board-head">
            <h2 className="nws-card-heading">
              <Zap size={13} aria-hidden="true" />
              <span>{t("Story Velocity Matrix")}</span>
            </h2>
            <span className="f-mono nws-pill-count">
              {pulse.velocityMatrix.length}
            </span>
          </header>
          <div className="nws-board-scroll f-table">
            {pulse.velocityMatrix.map((pt) => (
              <div key={pt.storyId} className="f-row nws-vel-row">
                <button
                  type="button"
                  className="nws-vel-title"
                  onClick={() => onSelectStory(pt.storyId)}
                >
                  {pt.title}
                </button>
                <span className="f-pill f-mono">
                  {formatCatalystLabel(pt.catalyst)}
                </span>
                <span className="f-mono nws-vel-stat">{`Imp ${pt.importance}`}</span>
                <span className="f-mono nws-vel-stat">{`Cred ${pt.credibility}`}</span>
                <span className="f-mono nws-vel-stat">{`${pt.velocity.toFixed(1)}/h`}</span>
                <span className="f-mono nws-pill-count">{pt.phase}</span>
                <button
                  type="button"
                  className="f-icon-btn"
                  title={t("Analyze Story")}
                  aria-label={t("Analyze Story")}
                  onClick={() => onAnalyzeStory(pt.storyId)}
                >
                  <Sparkles size={13} aria-hidden="true" />
                </button>
              </div>
            ))}
            {pulse.velocityMatrix.length === 0 && (
              <p className="nws-empty-inline">
                {t("No clustered stories yet.")}
              </p>
            )}
          </div>
        </section>

        {/* 4. Prediction Delta Rail */}
        <section
          className="f-panel nws-board"
          data-testid="pulse-prediction-deltas"
        >
          <header className="nws-board-head">
            <h2 className="nws-card-heading">{t("Prediction Delta Rail")}</h2>
            <span className="f-mono nws-pill-count">
              {pulse.predictionDeltas.length}
            </span>
          </header>
          <div className="nws-board-scroll f-table">
            {(pulse.arbitrage ?? []).slice(0, 3).map((arb) => (
              <div key={arb.id} className="f-row nws-board-row">
                <span className="nws-vel-title">{arb.topic}</span>
                <span className="f-pill is-warn f-mono">
                  {`${arb.spreadPct.toFixed(1)}%`}
                </span>
                <button
                  type="button"
                  className="f-icon-btn"
                  title={t("Create Task")}
                  aria-label={t("Create Task")}
                  onClick={() => onCreateTaskFromArbitrage(arb)}
                >
                  <Zap size={12} aria-hidden="true" />
                </button>
              </div>
            ))}
            {pulse.predictionDeltas.map((m) => {
              const delta = formatSignedDeltaPct(m.change24h);
              return (
                <div key={m.id} className="f-row nws-board-row">
                  <span className="nws-vel-title">{m.question}</span>
                  <span className="f-pill">{venueDisplayName(m.venue)}</span>
                  <strong className="f-mono">{formatProbPct(m.yesProb)}</strong>
                  {delta && (
                    <span
                      className={`f-mono ${delta.startsWith("+") ? "is-bull" : "is-bear"}`}
                    >
                      {delta}
                    </span>
                  )}
                  <span className="f-mono nws-pill-count">
                    {formatCompactUSD(m.volume24h)}
                  </span>
                </div>
              );
            })}
            {pulse.predictionDeltas.length === 0 && (
              <p className="nws-empty-inline">
                {t("No prediction deltas yet.")}
              </p>
            )}
          </div>
        </section>

        {/* 5. Narrative Breadth */}
        <section
          className="f-panel nws-board"
          data-testid="pulse-narrative-breadth"
        >
          <header className="nws-board-head">
            <h2 className="nws-card-heading">{t("Narrative Breadth")}</h2>
            <span className="f-mono nws-pill-count">
              {pulse.narrativeBreadth.length}
            </span>
          </header>
          <div className="nws-board-scroll f-table">
            {pulse.narrativeBreadth.map((b) => (
              <div key={b.category} className="f-row nws-board-row">
                <span className="nws-heat-name">
                  {b.category.toUpperCase()}
                </span>
                <span className="f-mono nws-sentiment-text is-bull">
                  {`+${b.bullish}`}
                </span>
                <span className="f-mono nws-sentiment-text is-bear">
                  {`-${b.bearish}`}
                </span>
                <span className="f-mono nws-pill-count">
                  {`W:${b.verifiedCount} S:${b.socialCount}`}
                </span>
                <strong className="f-mono">{b.storyCount}</strong>
              </div>
            ))}
            {pulse.narrativeBreadth.length === 0 && (
              <p className="nws-empty-inline">{t("No breadth data yet.")}</p>
            )}
          </div>
        </section>
      </div>
    </div>
  );
}
