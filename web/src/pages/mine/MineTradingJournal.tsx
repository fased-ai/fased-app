import { useMemo, useState, type CSSProperties } from "react";
import { useUI } from "../../ui-preferences";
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
  tagsBySlot?: Record<string, string[]>;
  onSaveNote: (roundSlot: string, note: string, tags?: string[]) => void;
  onWalletOverview?: () => void;
  onSyncArchive?: () => void;
  syncingArchive?: boolean;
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
  tagsBySlot = {},
  onSaveNote,
  onWalletOverview,
  onSyncArchive,
  syncingArchive = false,
  onOpenRound,
}: MineTradingJournalProps) {
  const { t } = useUI();
  const [breakdownTab, setBreakdownTab] = useState<
    "preset" | "regime" | "range"
  >("preset");
  const [timeframe, setTimeframe] = useState<"7d" | "30d" | "all">("all");
  const [editingSlot, setEditingSlot] = useState<string | null>(null);
  const [draftNote, setDraftNote] = useState("");

  const localTzLabel = useMemo(() => {
    try {
      const parts = new Intl.DateTimeFormat(undefined, {
        timeZoneName: "short",
      }).formatToParts(new Date());
      return parts.find((p) => p.type === "timeZoneName")?.value || "Local";
    } catch {
      return "Local";
    }
  }, []);

  const filteredRounds = useMemo(() => {
    if (timeframe === "all") return rounds;
    const nowSec = Math.floor(Date.now() / 1000);
    const cutoff =
      timeframe === "7d"
        ? nowSec - 7 * 86400
        : timeframe === "30d"
          ? nowSec - 30 * 86400
          : 0;
    return rounds.filter((r) => {
      if (cutoff <= 0) return true;
      const ts =
        r.startSec && r.startSec > 0
          ? r.startSec
          : epochSec && epochSec > 0
            ? epochSec + Number(r.roundSlot) * 600
            : 0;
      return ts > 0 ? ts >= cutoff : true;
    });
  }, [rounds, timeframe, epochSec]);

  const analytics = useMemo(
    () => computeTradingJournal({ rounds: filteredRounds, epochSec, sessions }),
    [filteredRounds, epochSec, sessions],
  );

  const notedRounds = useMemo(() => {
    const out: Array<{ slot: string; note: string; tags: string[] }> = [];
    for (const r of filteredRounds) {
      const slot = String(r.roundSlot);
      const n = notes[slot] ?? "";
      const tagList = tagsBySlot[slot] ?? [];
      if (n || tagList.length > 0) out.push({ slot, note: n, tags: tagList });
    }
    return out;
  }, [filteredRounds, notes, tagsBySlot]);

  const hourlyBlocks = useMemo(() => {
    const blocks: Array<{
      startHour: number;
      label: string;
      rounds: number;
      hitPct: number;
      netSol: number;
      sat: number;
    }> = [];
    for (let b = 0; b < 12; b++) {
      const h1 = analytics.hourly[b * 2];
      const h2 = analytics.hourly[b * 2 + 1];
      const roundsSum = (h1?.rounds ?? 0) + (h2?.rounds ?? 0);
      const hitSum =
        (h1?.rounds ?? 0) * (h1?.hitPct ?? 0) +
        (h2?.rounds ?? 0) * (h2?.hitPct ?? 0);
      blocks.push({
        startHour: b * 2,
        label: `${String(b * 2).padStart(2, "0")}–${String(b * 2 + 2).padStart(2, "0")}`,
        rounds: roundsSum,
        hitPct: roundsSum > 0 ? hitSum / roundsSum : 0,
        netSol: (h1?.netSol ?? 0) + (h2?.netSol ?? 0),
        sat: (h1?.sat ?? 0) + (h2?.sat ?? 0),
      });
    }
    return blocks;
  }, [analytics.hourly]);

  const isFiltered = timeframe !== "all";

  const walletComparison = onWalletOverview && (
    <button
      type="button"
      className="wrx-tag-chip is-xs"
      onClick={onWalletOverview}
    >
      {t("All wallets")}
    </button>
  );
  if (rounds.length === 0) {
    return (
      <section
        className="wrx-journal wrx-journal-empty"
        aria-label="Trading Insights"
      >
        <p className="wrx-muted-line">
          Mine rounds to build your trading journal.
        </p>
        {walletComparison}
        {onSyncArchive && (
          <button
            type="button"
            className="wrx-tag-chip"
            disabled={syncingArchive}
            onClick={onSyncArchive}
          >
            {syncingArchive ? t("Syncing archive…") : t("Sync archived rounds")}
          </button>
        )}
      </section>
    );
  }
  const maxBlockRounds = Math.max(1, ...hourlyBlocks.map((h) => h.rounds));
  const maxDayRounds = Math.max(1, ...analytics.daily.map((d) => d.rounds));
  const activeBreakdown =
    breakdownTab === "preset"
      ? analytics.byPreset
      : breakdownTab === "range"
        ? analytics.byRange
        : analytics.byRegime;

  const commitNote = (slot: string) => {
    onSaveNote(slot, draftNote, tagsBySlot[slot] ?? []);
    setEditingSlot(null);
    setDraftNote("");
  };

  return (
    <section className="wrx-journal" aria-label="Trading Insights">
      <small className="wrx-muted-line">
        Strategy returns before network fees and rent
      </small>
      {/* 0. Timeframe (7d / 30d / All) + Archive Sync */}
      <div className="wrx-journal-filter-bar">
        <div
          className="wrx-proto-toggle wrx-side-mini-toggle"
          role="group"
          aria-label="Insights timeframe"
        >
          {(["7d", "30d", "all"] as const).map((tf) => (
            <button
              key={tf}
              type="button"
              aria-pressed={timeframe === tf}
              onClick={() => setTimeframe(tf)}
            >
              {tf === "all" ? t("All") : tf}
            </button>
          ))}
        </div>
        <div className="wrx-journal-filter-meta">
          <span>
            {isFiltered
              ? `${filteredRounds.length}/${rounds.length}r`
              : `${rounds.length}r`}
          </span>
          {isFiltered && (
            <button
              type="button"
              className="wrx-mini-link"
              onClick={() => setTimeframe("all")}
            >
              Reset
            </button>
          )}
          {walletComparison}
          {onSyncArchive && (
            <button
              type="button"
              className="wrx-tag-chip is-xs"
              disabled={syncingArchive}
              onClick={onSyncArchive}
              title="Sync archived historical wallet rounds into local SQLite"
            >
              {syncingArchive ? t("Syncing…") : t("Sync archive")}
            </button>
          )}
        </div>
      </div>

      {analytics.roundsCount === 0 ? (
        <div className="wrx-journal-card wrx-journal-filter-empty">
          <p className="wrx-muted-line">
            No settled rounds in the last {timeframe}.
          </p>
          <button
            type="button"
            className="wrx-tag-chip"
            onClick={() => setTimeframe("all")}
          >
            {t("Show all rounds")}
          </button>
        </div>
      ) : (
        <>
          {/* 1. Daily Calendar & 12x 2h Windows Heatmaps */}
          <div className="wrx-journal-grid">
            <div className="wrx-journal-card">
              <div className="wrx-journal-card-head">
                <h4
                  className="is-tip"
                  title="Daily mining activity and round hit rate across settled rounds"
                >
                  {t("Daily")}
                </h4>
                <div className="wrx-journal-heat-legend">
                  <span className="wrx-jh-dot is-low" title="Below 30% hit" />
                  <span className="wrx-jh-dot is-mid" title="30%–49% hit" />
                  <span className="wrx-jh-dot is-good" title="50%–69% hit" />
                  <span className="wrx-jh-dot is-strong" title="70%+ hit" />
                  <span className="wrx-proto-muted">
                    {analytics.daily.length}d
                  </span>
                </div>
              </div>
              {analytics.daily.length > 0 ? (
                <div className="wrx-journal-cal-grid" role="list">
                  {analytics.daily.map((d) => {
                    const intensity = Math.max(
                      0.42,
                      Math.min(1, 0.35 + (d.rounds / maxDayRounds) * 0.65),
                    );
                    const tone =
                      d.hitPct >= 70
                        ? "is-strong"
                        : d.hitPct >= 50
                          ? "is-good"
                          : d.hitPct >= 30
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
                        <b>{d.hitPct.toFixed(0)}%</b>
                        <span>{d.rounds}r</span>
                      </div>
                    );
                  })}
                </div>
              ) : (
                <p className="wrx-muted-line">{t("No dated rounds yet.")}</p>
              )}
            </div>

            <div className="wrx-journal-card">
              <div className="wrx-journal-card-head">
                <h4
                  className="is-tip"
                  title={`Hour-of-day round hit rate grouped into 12 × 2h windows (${localTzLabel})`}
                >
                  Hourly
                </h4>
                <span className="wrx-proto-muted">
                  12 × 2h · {localTzLabel}
                </span>
              </div>
              <div className="wrx-journal-hour-grid" role="list">
                {hourlyBlocks.map((h) => {
                  const intensity =
                    h.rounds > 0
                      ? Math.max(
                          0.42,
                          Math.min(
                            1,
                            0.35 + (h.rounds / maxBlockRounds) * 0.65,
                          ),
                        )
                      : 0;
                  const tone =
                    h.rounds === 0
                      ? "is-empty"
                      : h.hitPct >= 70
                        ? "is-strong"
                        : h.hitPct >= 50
                          ? "is-good"
                          : h.hitPct >= 30
                            ? "is-mid"
                            : "is-low";
                  return (
                    <div
                      key={h.startHour}
                      role="listitem"
                      className={`wrx-journal-hour-cell ${tone}`}
                      style={{ "--heat": intensity } as CSSProperties}
                      title={
                        h.rounds > 0
                          ? `${h.label} · ${h.rounds}r · Hit ${h.hitPct.toFixed(0)}% · ${fmtSol(h.netSol, true)} · +${fmtWensat(h.sat)} WENSAT`
                          : `${h.label} · 0r`
                      }
                    >
                      <small>{h.label}</small>
                      <b>{h.rounds > 0 ? `${h.hitPct.toFixed(0)}%` : "·"}</b>
                      <span>{h.rounds > 0 ? `${h.rounds}r` : ""}</span>
                    </div>
                  );
                })}
              </div>
            </div>
          </div>

          {/* 3. Accuracy (Curve vs Actual A..E Matrix) + Curve / Volatility Breakdown */}
          <div className="wrx-journal-grid">
            <div className="wrx-journal-card">
              <div className="wrx-journal-card-head">
                <h4
                  className="is-tip"
                  title="Curve vs. Actual Outcomes: actual winning range hits vs. your average A–E curve allocation and edge delta"
                >
                  Accuracy
                </h4>
                <span
                  className="wrx-proto-muted"
                  title="Actual winning range hit % vs. your average curve allocation %"
                >
                  Hit / Curve
                </span>
              </div>
              <div className="wrx-journal-matrix">
                {analytics.rangeMatrix.map((row) => {
                  const barColor = RANGE_SPECTRUM_COLORS[row.range];
                  const primaryPct = analytics.hasActualOutcomes
                    ? row.actualHitPct
                    : row.allocPct;
                  return (
                    <div key={row.letter} className="wrx-journal-matrix-row">
                      <span
                        className="wrx-journal-rng"
                        style={{ color: barColor }}
                      >
                        {row.letter}
                      </span>
                      <div
                        className="wrx-journal-matrix-bars"
                        title={`Actual Hit ${row.actualHitPct.toFixed(0)}% (${row.hits} hits) · Curve ${row.allocPct.toFixed(0)}%`}
                      >
                        <div className="wrx-journal-bar-track is-primary">
                          <i
                            className="is-hit-pill"
                            style={{
                              width: `${Math.max(primaryPct > 0 ? 4 : 0, Math.min(100, primaryPct))}%`,
                              background: barColor,
                            }}
                          />
                        </div>
                        {analytics.hasActualOutcomes && (
                          <div className="wrx-journal-bar-track is-sub">
                            <i
                              className="is-curve-ref"
                              style={{
                                width: `${Math.max(row.allocPct > 0 ? 3 : 0, Math.min(100, row.allocPct))}%`,
                              }}
                            />
                          </div>
                        )}
                      </div>
                      <span className="wrx-journal-matrix-nums">
                        <b>
                          {analytics.hasActualOutcomes
                            ? `${row.actualHitPct.toFixed(0)}%`
                            : `${row.allocPct.toFixed(0)}%`}
                        </b>
                        {analytics.hasActualOutcomes && (
                          <em>/ {row.allocPct.toFixed(0)}%</em>
                        )}
                      </span>
                      <span
                        className={`wrx-journal-edge ${row.edgePct > 4 ? "is-pos" : row.edgePct < -4 ? "is-neg" : ""}`}
                      >
                        {analytics.hasActualOutcomes
                          ? `${row.edgePct > 0 ? "+" : ""}${row.edgePct.toFixed(0)}%`
                          : "—"}
                      </span>
                    </div>
                  );
                })}
              </div>
            </div>

            <div className="wrx-journal-card">
              <div className="wrx-journal-card-head">
                <h4
                  className="is-tip"
                  title="Group whole-round outcomes by allocation, volatility or winning range"
                >
                  Breakdown
                </h4>
                <div
                  className="wrx-proto-toggle wrx-side-mini-toggle"
                  role="group"
                >
                  <button
                    type="button"
                    aria-pressed={breakdownTab === "preset"}
                    onClick={() => setBreakdownTab("preset")}
                  >
                    {t("Curve")}
                  </button>
                  <button
                    type="button"
                    aria-pressed={breakdownTab === "regime"}
                    onClick={() => setBreakdownTab("regime")}
                  >
                    {t("Volatility")}
                  </button>
                  <button
                    type="button"
                    aria-pressed={breakdownTab === "range"}
                    onClick={() => setBreakdownTab("range")}
                  >
                    Ranges
                  </button>
                </div>
              </div>
              <table className="wrx-entry-table wrx-journal-table">
                <thead>
                  <tr>
                    <th>
                      {breakdownTab === "preset"
                        ? t("Curve")
                        : breakdownTab === "range"
                          ? "Winner"
                          : t("Volatility")}
                    </th>
                    <th>{t("Rounds")}</th>
                    <th>{t("Hit %")}</th>
                    <th
                      className="is-tip"
                      title="Share of committed SOL retained after settlement"
                    >
                      SOL back %
                    </th>
                    <th>{t("WENSAT")}</th>
                  </tr>
                </thead>
                <tbody>
                  {activeBreakdown.map((b) => (
                    <tr key={b.key}>
                      <th scope="row">
                        {breakdownTab === "preset"
                          ? t(PRESET_LABELS[b.key] ?? b.key)
                          : t(REGIME_LABELS[b.key] ?? b.key)}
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

          {/* Round Notes (only when user has saved notes) */}
          {notedRounds.length > 0 && (
            <div className="wrx-journal-card">
              <div className="wrx-journal-card-head">
                <h4>{t("Round Notes")}</h4>
                <span className="wrx-proto-muted">{notedRounds.length}</span>
              </div>
              <div className="wrx-journal-notes-list">
                {notedRounds.map(({ slot, note, tags }) => (
                  <div key={slot} className="wrx-journal-note-item">
                    <button
                      type="button"
                      className="wrx-journal-slot-link"
                      onClick={() => onOpenRound?.(Number(slot))}
                    >
                      #{slot}
                    </button>
                    <div className="wrx-journal-note-body">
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
                            aria-label={`Round #${slot} note`}
                            value={draftNote}
                            autoFocus
                            onChange={(e) => setDraftNote(e.target.value)}
                            onBlur={() => commitNote(slot)}
                          />
                        </form>
                      ) : (
                        <button
                          type="button"
                          className="wrx-journal-note-text"
                          onClick={() => {
                            setEditingSlot(slot);
                            setDraftNote(note);
                          }}
                          title="Edit note"
                        >
                          {note || "Add note…"}
                        </button>
                      )}
                      {tags.length > 0 && (
                        <div className="wrx-journal-note-tags">
                          {tags.map((tag) => (
                            <span key={tag} className="wrx-journal-note-tag">
                              {tag}
                            </span>
                          ))}
                        </div>
                      )}
                    </div>
                    <button
                      type="button"
                      className="wrx-journal-note-del"
                      aria-label={`Delete note for #${slot}`}
                      onClick={() => onSaveNote(slot, "", [])}
                    >
                      ×
                    </button>
                  </div>
                ))}
              </div>
            </div>
          )}
        </>
      )}
    </section>
  );
}
export default MineTradingJournal;
