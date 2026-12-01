import { useMemo, useState, type CSSProperties } from "react";
import { RANGE_SPECTRUM_COLORS } from "./MineMarketChart";
import {
  computeTradingJournal,
  type JournalRoundInput,
  type JournalSessionInput,
} from "./mine-journal-analytics";

export interface MineTradingJournalProps {
  rounds: readonly JournalRoundInput[];
  epochSec?: number | null;
  sessions?: readonly JournalSessionInput[];
  notes: Record<string, string>;
  onSaveNote: (roundSlot: string, note: string) => void;
  onOpenRound?: (roundSlot: number) => void;
}

function fmtSol(v: number, signed = false): string {
  if (!Number.isFinite(v)) return "—";
  const abs = Math.abs(v);
  const s =
    abs >= 10 ? abs.toFixed(2) : abs >= 1 ? abs.toFixed(3) : abs.toFixed(4);
  if (!signed) return `${s} SOL`;
  if (abs < 1e-6) return "0 SOL";
  return `${v > 0 ? "+" : "−"}${s} SOL`;
}

function fmtWensat(v: number): string {
  if (!Number.isFinite(v) || v <= 0) return "0";
  if (v >= 1000) return `${(v / 1000).toFixed(2)}k`;
  return v >= 10 ? v.toFixed(1) : v.toFixed(2);
}

const PRESET_LABELS: Record<string, string> = {
  wide: "Wide",
  center: "Center",
  trendUp: "Trend ↑",
  trendDown: "Trend ↓",
  tails: "Tails",
  custom: "Custom",
};

const REGIME_LABELS: Record<string, string> = {
  calm: "Calm",
  standard: "Standard",
  elevated: "Elevated",
  high: "High Vol",
};

export function MineTradingJournal({
  rounds,
  epochSec = null,
  sessions = [],
  notes,
  onSaveNote,
  onOpenRound,
}: MineTradingJournalProps) {
  const [breakdownTab, setBreakdownTab] = useState<"preset" | "regime">(
    "preset",
  );
  const [editingSlot, setEditingSlot] = useState<string | null>(null);
  const [draftNote, setDraftNote] = useState("");

  const analytics = useMemo(
    () => computeTradingJournal({ rounds, epochSec, sessions }),
    [rounds, epochSec, sessions],
  );

  const notedRounds = useMemo(() => {
    const out: Array<{ slot: string; note: string }> = [];
    for (const r of rounds) {
      const slot = String(r.roundSlot);
      if (notes[slot]) out.push({ slot, note: notes[slot] });
    }
    return out;
  }, [rounds, notes]);

  if (analytics.roundsCount === 0) {
    return (
      <section
        className="wrx-journal wrx-journal-empty"
        aria-label="Trading Journal"
      >
        <p className="wrx-muted-line">
          Complete at least one settled round to unlock Trading Journal KPIs,
          heatmaps, and edge breakdown.
        </p>
      </section>
    );
  }

  const maxHourRounds = Math.max(1, ...analytics.hourly.map((h) => h.rounds));
  const maxDayRounds = Math.max(1, ...analytics.daily.map((d) => d.rounds));
  const activeBreakdown =
    breakdownTab === "preset" ? analytics.byPreset : analytics.byRegime;

  const commitNote = (slot: string) => {
    onSaveNote(slot, draftNote);
    setEditingSlot(null);
    setDraftNote("");
  };

  return (
    <section className="wrx-journal" aria-label="Trading Journal">
      {/* 1. Pro Trading Journal KPIs */}
      <div className="wrx-journal-kpis">
        <div
          className="wrx-journal-kpi"
          title="Percentage of committed SOL returned across settled rounds"
        >
          <small>SOL Retention</small>
          <strong
            className={
              analytics.retentionPct !== null && analytics.retentionPct >= 95
                ? "wrx-lb-pos"
                : ""
            }
          >
            {analytics.retentionPct !== null
              ? `${analytics.retentionPct.toFixed(1)}%`
              : "—"}
          </strong>
          <span>
            {analytics.profitFactor !== null &&
            Number.isFinite(analytics.profitFactor)
              ? `PF ${analytics.profitFactor.toFixed(2)}`
              : `${analytics.roundsCount}r`}
          </span>
        </div>

        <div
          className="wrx-journal-kpi"
          title="Peak-to-trough cumulative SOL drawdown across settled rounds"
        >
          <small>Max Drawdown</small>
          <strong className={analytics.maxDrawdownSol > 0 ? "wrx-lb-neg" : ""}>
            {analytics.maxDrawdownSol > 0
              ? `−${fmtSol(analytics.maxDrawdownSol)}`
              : "0 SOL"}
          </strong>
          <span>Avg {fmtSol(analytics.avgNetSol, true)}</span>
        </div>

        <div
          className="wrx-journal-kpi"
          title="WENSAT mined per 0.01 SOL of net SOL spent"
        >
          <small>WENSAT Yield</small>
          <strong className="wrx-lb-pos">
            {analytics.satPer01Sol !== null
              ? `${fmtWensat(analytics.satPer01Sol)} WENSAT`
              : `${fmtWensat(analytics.totalSat)} WENSAT`}
          </strong>
          <span>per 0.01 SOL net</span>
        </div>

        <div
          className="wrx-journal-kpi"
          title="Share of settled rounds with a winning range hit"
        >
          <small>Round Hit %</small>
          <strong>
            {analytics.hitRatePct !== null
              ? `${analytics.hitRatePct.toFixed(1)}%`
              : "—"}
          </strong>
          <span>
            {analytics.exactCapitalHitPct !== null
              ? `${analytics.exactCapitalHitPct.toFixed(1)}% exact capital`
              : "—"}
          </span>
        </div>

        <div
          className="wrx-journal-kpi"
          title="Longest and current consecutive winning-round streaks"
        >
          <small>Best Streak</small>
          <strong>{analytics.bestWinStreak}</strong>
          <span>Current {analytics.currentStreak}</span>
        </div>
      </div>

      {/* 2. Daily Calendar & 24h Hour-of-Day Heatmaps */}
      <div className="wrx-journal-grid">
        <div className="wrx-journal-card">
          <div className="wrx-journal-card-head">
            <h4>Daily Activity</h4>
            <span className="wrx-proto-muted">{analytics.daily.length}d</span>
          </div>
          {analytics.daily.length > 0 ? (
            <div className="wrx-journal-cal-grid" role="list">
              {analytics.daily.map((d) => {
                const intensity = Math.max(
                  0.18,
                  Math.min(1, d.rounds / maxDayRounds),
                );
                const tone =
                  d.hitPct >= 60
                    ? "is-good"
                    : d.hitPct >= 35
                      ? "is-mid"
                      : "is-low";
                return (
                  <div
                    key={d.date}
                    role="listitem"
                    className={`wrx-journal-heat-cell ${tone}`}
                    style={{ "--heat": intensity } as CSSProperties}
                    title={`${d.date} · ${d.rounds}r · Hit ${d.hitPct.toFixed(0)}% · ${fmtSol(d.netSol, true)} · +${fmtWensat(d.sat)} WENSAT`}
                  >
                    <small>{d.date.slice(5)}</small>
                    <b>{d.rounds}r</b>
                    <span>{d.hitPct.toFixed(0)}%</span>
                  </div>
                );
              })}
            </div>
          ) : (
            <p className="wrx-muted-line">No dated rounds yet.</p>
          )}
        </div>

        <div className="wrx-journal-card">
          <div className="wrx-journal-card-head">
            <h4>Hour of Day</h4>
            <span className="wrx-proto-muted">00–23</span>
          </div>
          <div className="wrx-journal-hour-grid" role="list">
            {analytics.hourly.map((h) => {
              const intensity =
                h.rounds > 0
                  ? Math.max(0.2, Math.min(1, h.rounds / maxHourRounds))
                  : 0;
              const tone =
                h.rounds === 0
                  ? "is-empty"
                  : h.hitPct >= 60
                    ? "is-good"
                    : h.hitPct >= 35
                      ? "is-mid"
                      : "is-low";
              return (
                <div
                  key={h.hour}
                  role="listitem"
                  className={`wrx-journal-hour-cell ${tone}`}
                  style={{ "--heat": intensity } as CSSProperties}
                  title={
                    h.rounds > 0
                      ? `${String(h.hour).padStart(2, "0")}:00 · ${h.rounds}r · Hit ${h.hitPct.toFixed(0)}% · ${fmtSol(h.netSol, true)} · +${fmtWensat(h.sat)} WENSAT`
                      : `${String(h.hour).padStart(2, "0")}:00 · 0r`
                  }
                >
                  <small>{String(h.hour).padStart(2, "0")}</small>
                  <b>{h.rounds > 0 ? `${h.hitPct.toFixed(0)}%` : "·"}</b>
                </div>
              );
            })}
          </div>
        </div>
      </div>

      {/* 3. Predicted vs Actual A..E Matrix + Curve Shape / Vol Regime Breakdown */}
      <div className="wrx-journal-grid">
        <div className="wrx-journal-card">
          <div className="wrx-journal-card-head">
            <h4>Predicted vs Actual</h4>
            <span className="wrx-proto-muted">Curve % / Actual %</span>
          </div>
          <div className="wrx-journal-matrix">
            {analytics.rangeMatrix.map((row) => (
              <div key={row.letter} className="wrx-journal-matrix-row">
                <span
                  className="wrx-journal-rng"
                  style={{ color: RANGE_SPECTRUM_COLORS[row.range] }}
                >
                  {row.letter}
                </span>
                <div
                  className="wrx-journal-matrix-bars"
                  title={`Curve ${row.allocPct}% vs Actual ${row.actualHitPct}% (${row.hits} hits)`}
                >
                  <div className="wrx-journal-bar-track">
                    <i
                      className="is-alloc"
                      style={{
                        width: `${Math.min(100, row.allocPct)}%`,
                        background: RANGE_SPECTRUM_COLORS[row.range],
                      }}
                    />
                  </div>
                  <div className="wrx-journal-bar-track">
                    <i
                      className="is-actual"
                      style={{ width: `${Math.min(100, row.actualHitPct)}%` }}
                    />
                  </div>
                </div>
                <span className="wrx-journal-matrix-nums">
                  <em>{row.allocPct.toFixed(0)}%</em>
                  <small>/</small>
                  <b>
                    {analytics.hasActualOutcomes
                      ? `${row.actualHitPct.toFixed(0)}%`
                      : "—"}
                  </b>
                </span>
                <span
                  className={`wrx-journal-edge ${row.edgePct > 4 ? "is-pos" : row.edgePct < -4 ? "is-neg" : ""}`}
                >
                  {analytics.hasActualOutcomes
                    ? `${row.edgePct > 0 ? "+" : ""}${row.edgePct.toFixed(0)}%`
                    : "—"}
                </span>
              </div>
            ))}
          </div>
        </div>

        <div className="wrx-journal-card">
          <div className="wrx-journal-card-head">
            <h4>Performance Breakdown</h4>
            <div className="wrx-proto-toggle wrx-side-mini-toggle" role="group">
              <button
                type="button"
                aria-pressed={breakdownTab === "preset"}
                onClick={() => setBreakdownTab("preset")}
              >
                Curve Shape
              </button>
              <button
                type="button"
                aria-pressed={breakdownTab === "regime"}
                onClick={() => setBreakdownTab("regime")}
              >
                Vol Regime
              </button>
            </div>
          </div>
          <table className="wrx-entry-table wrx-journal-table">
            <thead>
              <tr>
                <th>
                  {breakdownTab === "preset" ? "Curve Shape" : "Vol Regime"}
                </th>
                <th>Rounds</th>
                <th>Hit %</th>
                <th>Retained</th>
                <th>WENSAT</th>
              </tr>
            </thead>
            <tbody>
              {activeBreakdown.map((b) => (
                <tr key={b.key}>
                  <th scope="row">
                    {breakdownTab === "preset"
                      ? (PRESET_LABELS[b.key] ?? b.key)
                      : (REGIME_LABELS[b.key] ?? b.key)}
                  </th>
                  <td>{b.rounds}</td>
                  <td>{b.hitPct.toFixed(0)}%</td>
                  <td>{b.retentionPct.toFixed(1)}%</td>
                  <td>{fmtWensat(b.sat)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      {/* 4. Multi-Round Session Rollups */}
      {analytics.sessions.length > 0 && (
        <div className="wrx-journal-card">
          <div className="wrx-journal-card-head">
            <h4>Session Rollups</h4>
            <span className="wrx-proto-muted">{analytics.sessions.length}</span>
          </div>
          <div className="wrx-entry-table-scroll">
            <table className="wrx-entry-table wrx-journal-table">
              <thead>
                <tr>
                  <th>Session</th>
                  <th>Curve</th>
                  <th>Rounds</th>
                  <th>Committed</th>
                  <th>Status</th>
                </tr>
              </thead>
              <tbody>
                {analytics.sessions.map((s) => (
                  <tr key={s.id}>
                    <th scope="row">{s.name || `${s.id.slice(0, 8)}…`}</th>
                    <td>{PRESET_LABELS[s.preset] ?? s.preset}</td>
                    <td>
                      {s.completedRounds}/{s.totalRounds || "—"}
                    </td>
                    <td>{fmtSol(s.committedSol)}</td>
                    <td>{s.status}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* 5. Round Notes */}
      <div className="wrx-journal-card">
        <div className="wrx-journal-card-head">
          <h4>Round Notes</h4>
          <span className="wrx-proto-muted">{notedRounds.length}</span>
        </div>
        {notedRounds.length > 0 ? (
          <div className="wrx-journal-notes-list">
            {notedRounds.map(({ slot, note }) => (
              <div key={slot} className="wrx-journal-note-item">
                <button
                  type="button"
                  className="wrx-journal-slot-link"
                  onClick={() => onOpenRound?.(Number(slot))}
                >
                  #{slot}
                </button>
                {editingSlot === slot ? (
                  <form
                    className="wrx-journal-note-form"
                    onSubmit={(e) => {
                      e.preventDefault();
                      commitNote(slot);
                    }}
                  >
                    <input
                      type="text"
                      maxLength={120}
                      value={draftNote}
                      autoFocus
                      onChange={(e) => setDraftNote(e.target.value)}
                      onBlur={() => commitNote(slot)}
                    />
                  </form>
                ) : (
                  <span
                    className="wrx-journal-note-text"
                    onClick={() => {
                      setEditingSlot(slot);
                      setDraftNote(note);
                    }}
                    title="Click to edit note"
                  >
                    {note}
                  </span>
                )}
                <button
                  type="button"
                  className="wrx-journal-note-del"
                  aria-label={`Delete note for #${slot}`}
                  onClick={() => onSaveNote(slot, "")}
                >
                  ×
                </button>
              </div>
            ))}
          </div>
        ) : (
          <p className="wrx-muted-line">
            Expand any row in History to add local round notes or strategy tags.
          </p>
        )}
      </div>
    </section>
  );
}
export default MineTradingJournal;
