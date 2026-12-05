import { useMemo, type CSSProperties } from "react";
import type { LeaderboardResponse, RoundTelemetry } from "../../wen-mining";
import { RANGE_LABELS } from "../MineAllocationCurve";
import { formatSolFloat } from "./mine-format";
import {
  RANGE_SPECTRUM_COLORS,
  type FocusedMarketRound,
} from "./MineMarketChart";

const RANGE_TEXT = [
  "var(--wt-range-a)",
  "var(--mine-range-b-text, var(--wt-range-b))",
  "var(--wt-text-2)",
  "var(--wt-range-d)",
  "var(--wt-range-e)",
] as const;

export function MineDepthRail({
  round,
  leaderboard,
  highlightRange,
  onToggleHighlightRange,
  inspectedRoundSlot,
  onInspectMarketRound,
}: {
  round?: RoundTelemetry;
  leaderboard: LeaderboardResponse | null;
  highlightRange: number | null;
  onToggleHighlightRange: (rangeIdx: number) => void;
  inspectedRoundSlot: number | null;
  onInspectMarketRound: (round: FocusedMarketRound | null) => void;
}) {
  const innerBps = round?.liveRaceInnerBps ?? round?.innerBps ?? 5;
  const outerBps = round?.liveRaceOuterBps ?? round?.outerBps ?? 20;
  const moveBps =
    round && Number.isFinite(round.markPriceUsd) && round.markPriceUsd > 0
      ? round.moveBps
      : null;
  const liveRange =
    moveBps === null
      ? null
      : moveBps < -outerBps
        ? 0
        : moveBps < -innerBps
          ? 1
          : moveBps < innerBps
            ? 2
            : moveBps < outerBps
              ? 3
              : 4;

  const compactBounds = useMemo(() => {
    const inner = (innerBps / 100).toFixed(2);
    const outer = (outerBps / 100).toFixed(2);
    return [
      `< −${outer}%`,
      `−${outer}..−${inner}%`,
      `±${inner}%`,
      `+${inner}..+${outer}%`,
      `≥ +${outer}%`,
    ];
  }, [innerBps, outerBps]);

  const { depthSource, rows } = useMemo(() => {
    const liveBuckets =
      round && !round.crowdHidden && Array.isArray(round.buckets)
        ? round.buckets.map((b) => Math.max(0, Number(b?.poolSol ?? 0)))
        : null;
    const liveTotal = liveBuckets ? liveBuckets.reduce((s, v) => s + v, 0) : 0;
    const crowd24h =
      leaderboard?.windows?.["24h"]?.crowdRangeStakeSol ??
      leaderboard?.crowdRangeStakeSol ??
      leaderboard?.windows?.all?.crowdRangeStakeSol ??
      null;
    const fallback =
      Array.isArray(crowd24h) && crowd24h.length === 5
        ? crowd24h.map((v) => Math.max(0, Number(v ?? 0)))
        : [0, 0, 0, 0, 0];
    const values = liveTotal > 0 && liveBuckets ? liveBuckets : fallback;
    const total = values.reduce((s, v) => s + v, 0);
    const depthSource: "Live" | "24h" = liveTotal > 0 ? "Live" : "24h";

    return {
      depthSource,
      rows: RANGE_LABELS.map((letter, idx) => {
        const stake = values[idx] ?? 0;
        const share = total > 0 ? stake / total : 0;
        const pct = Math.round(share * 1000) / 10;
        const mult =
          share > 0 ? `${Math.min(99.9, 1 / share).toFixed(1)}×` : "—";
        return { idx, letter, pct, mult };
      }),
    };
  }, [round, leaderboard]);

  const recentRounds = useMemo(() => {
    const raw = [
      ...(leaderboard?.roundsArchive ?? []),
      ...(leaderboard?.rounds ?? []),
    ];
    const bySlot = new Map<number, (typeof raw)[number]>();
    for (const r of raw) {
      if (r && Number.isFinite(r.roundSlot)) {
        bySlot.set(r.roundSlot, r);
      }
    }
    return [...bySlot.values()]
      .sort((a, b) => b.roundSlot - a.roundSlot)
      .slice(0, 20);
  }, [leaderboard]);

  return (
    <aside
      className="mine-depth-rail"
      aria-label="Market depth and recent rounds"
    >
      <section className="wrx-depth-section" aria-label="A–E crowd depth">
        <header className="wrx-depth-head">
          <span>A–E Depth</span>
          <em>{depthSource} · Implied</em>
        </header>
        <div className="wrx-depth-list">
          {rows.map((row) => {
            const isActive = liveRange === row.idx;
            const isSelected = highlightRange === row.idx;
            return (
              <button
                key={row.letter}
                type="button"
                className={`wrx-depth-row${isActive ? " is-live-range" : ""}`}
                aria-pressed={isSelected}
                style={
                  {
                    "--depth-pct": `${Math.min(100, row.pct)}%`,
                    "--depth-color": RANGE_SPECTRUM_COLORS[row.idx],
                  } as CSSProperties
                }
                onClick={() => onToggleHighlightRange(row.idx)}
              >
                <span className="wrx-depth-left">
                  <b style={{ color: RANGE_TEXT[row.idx] }}>{row.letter}</b>
                  {isActive && (
                    <i className="wrx-depth-dot" aria-hidden="true" />
                  )}
                  <small>{compactBounds[row.idx]}</small>
                </span>
                <span className="wrx-depth-right">
                  <b>{row.pct.toFixed(1)}%</b>
                  <span>{row.mult}</span>
                </span>
              </button>
            );
          })}
        </div>
      </section>

      <section className="wrx-tape-section" aria-label="Recent rounds">
        <header className="wrx-depth-head">
          <span>Recent Rounds</span>
          <em>{recentRounds.length}</em>
        </header>
        <div className="wrx-tape-cols" aria-hidden="true">
          <span>Round</span>
          <span>Hit</span>
          <span>Move</span>
          <span>Pool</span>
        </div>
        <div className="wrx-tape-list">
          {recentRounds.map((r) => {
            const winIdx =
              typeof r.winningRange === "number" &&
              r.winningRange >= 0 &&
              r.winningRange <= 4
                ? r.winningRange
                : 2;
            const letter = r.code || RANGE_LABELS[winIdx] || "C";
            const inspected = inspectedRoundSlot === r.roundSlot;
            const startSec =
              typeof r.start === "number" && r.start > 0
                ? r.start
                : r.settledAt > 600
                  ? r.settledAt - 600
                  : r.settledAt;
            return (
              <button
                key={r.roundSlot}
                type="button"
                className="wrx-tape-row"
                aria-pressed={inspected}
                onClick={() => {
                  if (inspected) {
                    onInspectMarketRound(null);
                    return;
                  }
                  onInspectMarketRound({
                    roundSlot: r.roundSlot,
                    startSec,
                    endSec: r.settledAt || startSec + 600,
                    openPriceUsd: r.openPriceUsd,
                    closePriceUsd: r.closePriceUsd,
                    moveBps: r.moveBps,
                    winningRange: winIdx,
                    code: letter,
                    settledAt: r.settledAt,
                  });
                }}
              >
                <span className="wrx-tape-slot">#{r.roundSlot}</span>
                <b style={{ color: RANGE_TEXT[winIdx] }}>{letter}</b>
                <span className={r.moveBps >= 0 ? "is-up" : "is-down"}>
                  {r.moveBps >= 0 ? "+" : ""}
                  {(r.moveBps / 100).toFixed(2)}%
                </span>
                <span className="wrx-tape-pool">
                  {r.poolSol > 0 ? `${formatSolFloat(r.poolSol)}` : "—"}
                </span>
              </button>
            );
          })}
        </div>
      </section>
    </aside>
  );
}
