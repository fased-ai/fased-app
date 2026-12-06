import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  AreaSeries,
  BarSeries,
  BaselineSeries,
  CandlestickSeries,
  ColorType,
  CrosshairMode,
  HistogramSeries,
  LineSeries,
  LineStyle,
  createChart,
  createSeriesMarkers,
  type AutoscaleInfoProvider,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type SeriesMarker,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";
import type { CandleBar, RoundTelemetry, StreakEntry } from "../../wen-mining";
import { useUI } from "../../ui-preferences";
import {
  distributionMicrobarHeights,
  formatBoundaryTicks,
  rangeMicrobarColor,
} from "../MineAllocationCurve";
import { MineTechnicalsView } from "./MineTechnicalsView";
import {
  computeBbSqueeze,
  computeMacd,
  computeRangeProbabilities,
  computeSupertrend,
  loadChartDrawings,
  saveChartDrawings,
  type ChartDrawingsState,
} from "./mine-chart-pro-tools";

export type ChartToolMode = "ruler" | "alert" | "trendline" | null;

export type ChartInterval = "10s" | "1m" | "5m" | "10m" | "1h" | "1d";
export type ChartStyleMode =
  | "candles"
  | "ha"
  | "hollow"
  | "rounds"
  | "baseline"
  | "bars"
  | "renko"
  | "line"
  | "pulse"
  | "technicals";

export interface FocusedMarketRound {
  roundSlot: number;
  startSec?: number;
  endSec?: number;
  openPriceUsd?: number;
  closePriceUsd?: number;
  moveBps: number;
  winningRange: number;
  code: string;
  settledAt?: number;
}

export interface UserChartMarker {
  time: number;
  roundSlot: number;
  kind: "live" | "queued" | "settled" | "active" | "planned";
  settled?: boolean;
  hasUnclaimed?: boolean;
  committedSol?: string | null;
  solReturned?: string | null;
  satAwarded?: string | null;
  btcAwarded?: string | null;
  ranges?: number[];
  rangeSol?: (string | null)[];
  openPrice?: number | null;
  closePrice?: number | null;
  winningRange?: number | null;
  exactHit?: boolean;
  innerBps?: number | null;
  outerBps?: number | null;
}

type TvCandleMode = "ohlc" | "ha" | "hollow" | "rounds" | "bars" | "renko";
type TvMainTab = "Candles" | "Line" | "Baseline";
type MainSeriesKind = "Candlestick" | "Bar" | "Area" | "Baseline";

interface TvHoverPoint {
  timeMs: number;
  open: number;
  high: number;
  low: number;
  close: number;
  rawOpen: number;
  rawHigh: number;
  rawLow: number;
  rawClose: number;
  volume?: number;
  rsi?: number;
  range?: number;
  letter?: string;
  moveBps?: number;
}

interface TenMinOutcome {
  roundSlot: number;
  startSec: number;
  endSec: number;
  startTime: number;
  endTime: number;
  open: number;
  close: number;
  moveBps: number;
  range: number;
  letter: string;
  userStaked?: boolean;
}

const CHART_PREFS_KEY = "fased:mine:chart-prefs-v1";

interface StoredChartPrefs {
  styleMode?: ChartStyleMode;
  lookback?: number;
  showRanges?: boolean;
  showOutcomes?: boolean;
  showVolume?: boolean;
  showEmaCross?: boolean;
  showBollinger?: boolean;
  showVwap?: boolean;
  showAtr?: boolean;
  showRsi?: boolean;
  showMacd?: boolean;
  showSupertrend?: boolean;
  showBbSqueeze?: boolean;
  showPrevRoundHL?: boolean;
  showRangeProb?: boolean;
}

function loadStoredChartPrefs(): StoredChartPrefs {
  try {
    const raw =
      typeof localStorage !== "undefined"
        ? localStorage.getItem(CHART_PREFS_KEY)
        : null;
    if (!raw) return {};
    const parsed = JSON.parse(raw) as StoredChartPrefs;
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
}

export interface MineMarketChartProps {
  candles: CandleBar[];
  tenMinCandles?: CandleBar[];
  interval: ChartInterval;
  onIntervalChange: (next: ChartInterval) => void;
  round?: RoundTelemetry;
  countdownSec?: number;
  roundHeader?: ReactNode;
  observedAtMs?: number | null;
  isStale?: boolean;
  source?: "live" | "fixture" | "unavailable";
  activeFeed?: string | null;
  tickerChange24hPct?: number | null;
  loading?: boolean;
  error?: string | null;
  streak: StreakEntry[];
  crowdWeights: number[];
  userWeightsBps?: number[];
  plannedSlots?: number[];
  userMarkers?: readonly UserChartMarker[];
  highlightRange?: number | null;
  onSelectHighlightRange?: (range: number | null) => void;
  expanded?: boolean;
  onToggleExpand?: () => void;
  externalFocusRound?: FocusedMarketRound | null;
  onClearExternalFocus?: () => void;
  onChange24hPct?: (pct: number | null) => void;
  onApplyPresetFromTechnicals?: (
    weightsBps: number[],
    sourceLabel?: string,
  ) => void;
  lookback?: number;
  onLookbackChange?: (minutes: number) => void;
  onPulseHitRatesChange?: (pcts: number[]) => void;
  walletOwner?: string | null;
  showPreviewBands?: boolean;
  onTogglePreviewBands?: (next: boolean) => void;
  chartHeightPx?: number | null;
  onClaimUserRound?: (roundSlot: number) => void;
  onInspectUserRound?: (roundSlot: number) => void;
  onCloneUserRound?: (marker: UserChartMarker) => void;
  claimBusy?: boolean;
  onPriceAlertTriggered?: (alert: {
    price: number;
    direction: "above" | "below";
  }) => void;
}

const INTERVALS: readonly [ChartInterval, string][] = [
  ["10s", "10s"],
  ["1m", "1m"],
  ["5m", "5m"],
  ["10m", "10m"],
  ["1h", "1h"],
  ["1d", "1D"],
];

const PULSE_LOOKBACKS: readonly [number, string][] = [
  [15, "15m"],
  [60, "1h"],
  [240, "4h"],
  [1440, "24h"],
];

const INTERVAL_SECONDS: Record<ChartInterval, number> = {
  "10s": 10,
  "1m": 60,
  "5m": 300,
  "10m": 600,
  "1h": 3600,
  "1d": 86400,
};

const CHART_MODES: readonly { id: ChartStyleMode; label: string }[] = [
  { id: "candles", label: "Candles" },
  { id: "ha", label: "Heikin Ashi" },
  { id: "hollow", label: "Hollow" },
  { id: "rounds", label: "10m Rounds" },
  { id: "baseline", label: "Baseline" },
  { id: "bars", label: "OHLC Bars" },
  { id: "renko", label: "Renko 0.05%" },
  { id: "line", label: "Line" },
  { id: "pulse", label: "Pulse" },
  { id: "technicals", label: "Technicals" },
];

export const RANGE_SPECTRUM_COLORS = [
  "#E0566F",
  "#D98466",
  "#6F7889",
  "#2FB88C",
  "#33A9B8",
] as const;

const RANGE_TEXT_COLORS = [
  "var(--wt-danger)",
  "var(--mine-range-b-text, var(--wt-range-b))",
  "var(--wt-text-2)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

const RANGE_LETTERS = ["A", "B", "C", "D", "E"] as const;

function classifyMoveBps(bps: number, innerBps = 5, outerBps = 20): number {
  return bps < -outerBps
    ? 0
    : bps < -innerBps
      ? 1
      : bps < innerBps
        ? 2
        : bps < outerBps
          ? 3
          : 4;
}

function formatRangePctLabels(innerBps = 5, outerBps = 20): readonly string[] {
  const inner = (innerBps / 100).toFixed(2);
  const outer = (outerBps / 100).toFixed(2);
  return [
    `< −${outer}%`,
    `−${outer}% to −${inner}%`,
    `−${inner}% to +${inner}%`,
    `+${inner}% to +${outer}%`,
    `≥ +${outer}%`,
  ];
}

function formatClockTime(ms: number): string {
  const hm = new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(ms);
  let tz = "";
  try {
    tz =
      new Intl.DateTimeFormat("en-US", { timeZoneName: "short" })
        .formatToParts(ms)
        .find((p) => p.type === "timeZoneName")?.value ?? "";
  } catch {
    tz = "";
  }
  return tz ? `${hm} ${tz}` : hm;
}

function formatHm(ms: number): string {
  return new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(ms);
}

function formatPriceUsd(v: number): string {
  return new Intl.NumberFormat("en-US", {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: 2,
    maximumFractionDigits: v < 1 ? 6 : 2,
  }).format(v);
}

function formatVol(v: number): string {
  if (!Number.isFinite(v) || v <= 0) return "0";
  if (v >= 1000) return `${(v / 1000).toFixed(2)}k`;
  if (v >= 10) return v.toFixed(2);
  if (v >= 1) return v.toFixed(3);
  return v.toFixed(4);
}

export function formatBarCountdown(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (h > 0) {
    return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}:${String(rem).padStart(2, "0")}`;
  }
  return `${String(m).padStart(2, "0")}:${String(rem).padStart(2, "0")}`;
}

export function formatRoundPhaseLabel(phase?: string | null): string {
  switch ((phase ?? "").toUpperCase()) {
    case "COMMIT":
      return "Entry";
    case "REVEAL":
      return "Reveal";
    case "LOCKED":
    case "OBSERVE":
      return "Observe";
    case "SETTLING":
      return "Settling";
    case "SETTLED":
      return "Claim";
    default:
      return "Entry";
  }
}

/**
 * Matches WEN Lean V1 round window cutoffs (start - 60s commit close, start - 30s reveal close):
 * - remainingSec > 60: Entry window counting down to commit close (remainingSec - 60)
 * - 30 < remainingSec <= 60: Reveal window counting down to reveal close (remainingSec - 30)
 * - remainingSec <= 30: Observe / settlement observation window counting down to round start
 */
export function resolveRoundPhaseCountdown(
  phase?: string | null,
  remainingSec = 0,
): { phase: string; label: string; phaseSec: number } {
  const raw = (phase ?? "COMMIT").toUpperCase();
  const rem = Math.max(0, Math.floor(remainingSec));
  if (raw === "SETTLED" || raw === "SETTLING" || raw === "OBSERVE") {
    return { phase: raw, label: formatRoundPhaseLabel(raw), phaseSec: rem };
  }
  if (rem > 60) {
    return { phase: "COMMIT", label: "Entry", phaseSec: rem - 60 };
  }
  if (rem > 30) {
    return { phase: "REVEAL", label: "Reveal", phaseSec: rem - 30 };
  }
  return { phase: "OBSERVE", label: "Observe", phaseSec: rem };
}

export function MineRoundHeaderPill({
  round,
  countdownSec = 0,
  compact = false,
  pinnedSlot = null,
  pinnedHasClaimables = false,
  onUnpin,
}: {
  round?: RoundTelemetry | null;
  countdownSec?: number;
  compact?: boolean;
  pinnedSlot?: number | null;
  pinnedHasClaimables?: boolean;
  onUnpin?: () => void;
}) {
  const entrySlot = round?.roundSlot;
  const liveRaceSlot =
    typeof round?.liveRaceSlot === "number" && round.liveRaceSlot > 0
      ? round.liveRaceSlot
      : entrySlot != null && entrySlot > 0
        ? entrySlot - 1
        : null;
  const {
    phase,
    label: phaseLabel,
    phaseSec,
  } = resolveRoundPhaseCountdown(round?.phase, countdownSec);

  const isOfflinePill =
    round?.source === "stopped" || round?.source === "gated";
  if (isOfflinePill) {
    const offLabel = round?.source === "gated" ? "Gated" : "Offline";
    return (
      <span className="wrx-chart-round-pill" aria-label={offLabel}>
        <span className="wrx-crp-round">{offLabel}</span>
      </span>
    );
  }

  const isLiveFeed = Boolean(
    round &&
    round.source !== "simulation" &&
    round.source !== "fixture" &&
    round.source !== "gated" &&
    round.source !== "stopped",
  );
  const rollingNow = isLiveFeed && countdownSec <= 0;
  const isPinned = pinnedSlot !== null && pinnedSlot !== entrySlot;

  if (isPinned && onUnpin) {
    const pinnedStatus = pinnedHasClaimables ? "Claim" : "Settled";
    return (
      <button
        type="button"
        className="wrx-chart-round-pill is-pinned"
        aria-label={`Round #${pinnedSlot} ${pinnedStatus} — return to live round`}
        title="Return to live round"
        onClick={onUnpin}
      >
        <span className="wrx-crp-round">
          {compact ? `#${pinnedSlot}` : `Round #${pinnedSlot}`}
        </span>
        <span className="wrx-crp-sep" aria-hidden="true">
          ·
        </span>
        <b className="wrx-crp-timer">{pinnedStatus} ↺</b>
      </button>
    );
  }

  const showReveal = phase === "REVEAL";
  const showLiveRace = !showReveal && liveRaceSlot !== null;
  const cd = rollingNow
    ? "Rolling…"
    : showLiveRace
      ? formatBarCountdown(countdownSec)
      : formatBarCountdown(phaseSec);
  const roundLabel = showReveal
    ? entrySlot != null
      ? compact
        ? `#${entrySlot}`
        : `Round #${entrySlot}`
      : "Reveal"
    : showLiveRace
      ? compact
        ? `#${liveRaceSlot}`
        : `Live #${liveRaceSlot}`
      : entrySlot != null
        ? compact
          ? `#${entrySlot}`
          : `Round #${entrySlot}`
        : "Next round";
  const timerText = compact || showLiveRace ? cd : `${phaseLabel} · ${cd}`;

  const innerBps = round?.liveRaceInnerBps || round?.innerBps || 5;
  const outerBps = round?.liveRaceOuterBps || round?.outerBps || 20;
  const liveOpen =
    round?.liveOracleOpenUsd && round.liveOracleOpenUsd > 0
      ? round.liveOracleOpenUsd
      : round?.openPriceUsd;
  const moveBps =
    typeof round?.moveBps === "number" && Number.isFinite(round.moveBps)
      ? round.moveBps
      : null;
  const hasLiveBucket =
    !compact &&
    moveBps !== null &&
    typeof liveOpen === "number" &&
    liveOpen > 0;
  const liveRange = hasLiveBucket
    ? classifyMoveBps(moveBps!, innerBps, outerBps)
    : null;
  const bucketLetter =
    liveRange !== null ? (RANGE_LETTERS[liveRange] ?? "C") : null;
  const bucketColor =
    liveRange !== null ? RANGE_TEXT_COLORS[liveRange] : undefined;

  return (
    <span
      className={`wrx-chart-round-pill${showReveal ? " is-reveal" : ""}${showLiveRace ? " is-live-race" : ""}`}
      aria-label={`${roundLabel} ${timerText}`}
      title={
        showLiveRace && entrySlot != null
          ? `Live 10m BTC race #${liveRaceSlot} (Entry open for #${entrySlot})`
          : undefined
      }
    >
      {showLiveRace && <i className="wrx-crp-live-dot" aria-hidden="true" />}
      <span className="wrx-crp-round">{roundLabel}</span>
      <span className="wrx-crp-sep" aria-hidden="true">
        ·
      </span>
      <b className="wrx-crp-timer">{timerText}</b>
      {hasLiveBucket && bucketLetter && (
        <em
          className="wrx-crp-bucket"
          style={{ color: bucketColor }}
          title={`10m move ${moveBps! >= 0 ? "+" : ""}${(moveBps! / 100).toFixed(2)}% (Range ${bucketLetter})`}
        >
          {bucketLetter} {moveBps! >= 0 ? "+" : ""}
          {(moveBps! / 100).toFixed(2)}%
        </em>
      )}
    </span>
  );
}

function ChartIcon({
  kind,
}: {
  kind: "fx" | "reset" | "expand" | "collapse" | ChartStyleMode;
}) {
  if (kind === "expand") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M9.5 2.5h4v4M13.5 2.5L9 7M6.5 13.5h-4v-4M2.5 13.5L7 9" />
      </svg>
    );
  }
  if (kind === "collapse") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M9 7h4V3M13.5 2.5L9 7M7 9H3v4M2.5 13.5L7 9" />
      </svg>
    );
  }
  if (kind === "fx") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M2.5 11.5L6 7.5l3 2.5 4.5-5.5" />
        <path d="M10.5 4.5h3v3" />
      </svg>
    );
  }
  if (kind === "reset") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M3 8a5 5 0 1 1 1.4 3.5" />
        <path d="M3 4.5V8h3.5" />
      </svg>
    );
  }
  if (kind === "line") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M2 11.5l3.5-4 3 2.5L14 4" />
      </svg>
    );
  }
  if (kind === "baseline") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <line
          x1="2"
          y1="8.5"
          x2="14"
          y2="8.5"
          stroke="currentColor"
          strokeDasharray="2 2"
          opacity="0.65"
        />
        <path d="M2 11l3-4 2.5 2L11 4.5 14 7" stroke="#2FB88C" />
      </svg>
    );
  }
  if (kind === "bars") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <path d="M5 3v10M3.2 6H5M5 10h1.8M11 2.5v11M9.2 9.5H11M11 5.5h1.8" />
      </svg>
    );
  }
  if (kind === "renko") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        strokeWidth="1.2"
        aria-hidden="true"
      >
        <rect x="2" y="9" width="3.5" height="3.5" rx="0.5" fill="#E0566F" />
        <rect x="6" y="6" width="3.5" height="3.5" rx="0.5" fill="#2FB88C" />
        <rect x="10" y="3" width="3.5" height="3.5" rx="0.5" fill="#33A9B8" />
      </svg>
    );
  }
  if (kind === "pulse") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <path d="M3 13V9M6.3 13V5.5M9.7 13V3.5M13 13V7.5" />
      </svg>
    );
  }
  if (kind === "technicals") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <path d="M2.5 11.5a5.5 5.5 0 0 1 11 0" />
        <path d="M8 11.5L10.8 7" />
        <circle cx="8" cy="11.5" r="1.1" fill="currentColor" stroke="none" />
      </svg>
    );
  }
  if (kind === "hollow") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <path d="M5 2.5v2M5 10.5v3M11 3.5v2M11 11.5v2" />
        <rect x="3.5" y="4.5" width="3" height="6" rx="0.5" />
        <rect
          x="9.5"
          y="5.5"
          width="3"
          height="6"
          rx="0.5"
          fill="currentColor"
        />
      </svg>
    );
  }
  if (kind === "rounds") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <rect
          x="2.5"
          y="4"
          width="3"
          height="8"
          rx="0.7"
          fill="#E0566F"
          stroke="#E0566F"
        />
        <rect
          x="6.5"
          y="6"
          width="3"
          height="5"
          rx="0.7"
          fill="#6F7889"
          stroke="#6F7889"
        />
        <rect
          x="10.5"
          y="3"
          width="3"
          height="9"
          rx="0.7"
          fill="#2FB88C"
          stroke="#2FB88C"
        />
      </svg>
    );
  }
  return (
    <svg
      className="rmc-ico"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.4"
      strokeLinecap="round"
      aria-hidden="true"
    >
      <path d="M5 2v2.5M5 10.5V14M11 3v2M11 11v3" />
      <rect x="3.5" y="4.5" width="3" height="6" rx="0.5" fill="currentColor" />
      <rect
        x="9.5"
        y="5.5"
        width="3"
        height="6"
        rx="0.5"
        fill={kind === "ha" ? "#2FB88C" : "none"}
      />
    </svg>
  );
}

function aggregateTenMin(bars: readonly CandleBar[]): CandleBar[] {
  const buckets = new Map<number, CandleBar>();
  for (const b of bars) {
    const slot = Math.floor(b.time / 600) * 600;
    const vol = Number.isFinite(b.volume) && b.volume > 0 ? b.volume : 0;
    const prev = buckets.get(slot);
    if (!prev) {
      buckets.set(slot, {
        time: slot,
        open: b.open,
        high: b.high,
        low: b.low,
        close: b.close,
        volume: vol,
      });
    } else {
      prev.high = Math.max(prev.high, b.high);
      prev.low = Math.min(prev.low, b.low);
      prev.close = b.close;
      prev.volume += vol;
    }
  }
  return [...buckets.values()].sort((a, b) => a.time - b.time);
}

/** Synthesize fixed 0.05% Renko bricks matching WEN's B/C/D range boundary step. */
function buildRenkoBars(
  bars: readonly CandleBar[],
  brickPct = 0.0005,
): CandleBar[] {
  if (bars.length < 2) return [...bars];
  const out: CandleBar[] = [];
  let ref = bars[0].close;
  let brickSize = Math.max(1e-6, ref * brickPct);
  let lastTime = 0;
  let accVol = 0;

  for (const b of bars) {
    accVol += Number.isFinite(b.volume) && b.volume > 0 ? b.volume : 0;
    brickSize = Math.max(1e-6, ref * brickPct);
    let steps = 0;
    while (b.close >= ref + brickSize && steps < 12) {
      const open = ref;
      const close = ref + brickSize;
      const t = b.time > lastTime ? b.time : lastTime + 1;
      lastTime = t;
      out.push({
        time: t,
        open,
        high: close,
        low: open,
        close,
        volume: steps === 0 ? accVol : 0,
      });
      accVol = 0;
      ref = close;
      brickSize = Math.max(1e-6, ref * brickPct);
      steps++;
    }
    while (b.close <= ref - brickSize && steps < 12) {
      const open = ref;
      const close = ref - brickSize;
      const t = b.time > lastTime ? b.time : lastTime + 1;
      lastTime = t;
      out.push({
        time: t,
        open,
        high: open,
        low: close,
        close,
        volume: steps === 0 ? accVol : 0,
      });
      accVol = 0;
      ref = close;
      brickSize = Math.max(1e-6, ref * brickPct);
      steps++;
    }
  }
  return out.length >= 2 ? out : [...bars];
}

function findBarTime(
  visibleTimes: readonly number[],
  targetSec: number,
  maxDriftSec: number,
): number | null {
  if (!visibleTimes.length) return null;
  let lo = 0;
  let hi = visibleTimes.length - 1;
  let best = 0;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (visibleTimes[mid] <= targetSec) {
      best = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }
  let candidate = visibleTimes[best];
  if (
    best + 1 < visibleTimes.length &&
    Math.abs(visibleTimes[best + 1] - targetSec) <
      Math.abs(candidate - targetSec)
  ) {
    candidate = visibleTimes[best + 1];
  }
  return Math.abs(candidate - targetSec) <= maxDriftSec ? candidate : null;
}

function computeEma(
  bars: readonly CandleBar[],
  period: number,
): Array<{ time: UTCTimestamp; value: number }> {
  if (bars.length < 2) return [];
  const k = 2 / (period + 1);
  let ema = bars[0].close;
  const out: Array<{ time: UTCTimestamp; value: number }> = [];
  for (let i = 0; i < bars.length; i++) {
    ema = i === 0 ? bars[i].close : bars[i].close * k + ema * (1 - k);
    out.push({ time: bars[i].time as UTCTimestamp, value: ema });
  }
  return out;
}

function computeBollinger(bars: readonly CandleBar[], period = 20, mult = 2) {
  const upper: Array<{ time: UTCTimestamp; value: number }> = [];
  const basis: Array<{ time: UTCTimestamp; value: number }> = [];
  const lower: Array<{ time: UTCTimestamp; value: number }> = [];
  if (bars.length < period) return { upper, basis, lower };
  for (let i = period - 1; i < bars.length; i++) {
    let sum = 0;
    for (let j = i - period + 1; j <= i; j++) sum += bars[j].close;
    const mean = sum / period;
    let sq = 0;
    for (let j = i - period + 1; j <= i; j++) {
      const d = bars[j].close - mean;
      sq += d * d;
    }
    const std = Math.sqrt(sq / period);
    const t = bars[i].time as UTCTimestamp;
    basis.push({ time: t, value: mean });
    upper.push({ time: t, value: mean + mult * std });
    lower.push({ time: t, value: mean - mult * std });
  }
  return { upper, basis, lower };
}

function computeVwap(
  bars: readonly CandleBar[],
): Array<{ time: UTCTimestamp; value: number }> {
  if (bars.length < 2) return [];
  let cumPV = 0;
  let cumV = 0;
  let currentDay = -1;
  const out: Array<{ time: UTCTimestamp; value: number }> = [];
  for (const b of bars) {
    const day = Math.floor(b.time / 86400);
    if (day !== currentDay) {
      currentDay = day;
      cumPV = 0;
      cumV = 0;
    }
    const typical = (b.high + b.low + b.close) / 3;
    const vol = Number.isFinite(b.volume) && b.volume > 0 ? b.volume : 1;
    cumPV += typical * vol;
    cumV += vol;
    out.push({
      time: b.time as UTCTimestamp,
      value: cumV > 0 ? cumPV / cumV : typical,
    });
  }
  return out;
}

function computeRsi(
  bars: readonly CandleBar[],
  period = 14,
): Array<{ time: UTCTimestamp; value: number }> {
  if (bars.length <= period) return [];
  let gainSum = 0;
  let lossSum = 0;
  for (let i = 1; i <= period; i++) {
    const diff = bars[i].close - bars[i - 1].close;
    if (diff >= 0) gainSum += diff;
    else lossSum -= diff;
  }
  let avgGain = gainSum / period;
  let avgLoss = lossSum / period;
  const out: Array<{ time: UTCTimestamp; value: number }> = [];
  const calc = (g: number, l: number) =>
    l === 0 ? (g === 0 ? 50 : 100) : 100 - 100 / (1 + g / l);
  out.push({
    time: bars[period].time as UTCTimestamp,
    value: calc(avgGain, avgLoss),
  });
  for (let i = period + 1; i < bars.length; i++) {
    const diff = bars[i].close - bars[i - 1].close;
    const g = diff > 0 ? diff : 0;
    const l = diff < 0 ? -diff : 0;
    avgGain = (avgGain * (period - 1) + g) / period;
    avgLoss = (avgLoss * (period - 1) + l) / period;
    out.push({
      time: bars[i].time as UTCTimestamp,
      value: calc(avgGain, avgLoss),
    });
  }
  return out;
}

function readChartTheme() {
  const isLight =
    typeof document !== "undefined" &&
    document.documentElement.getAttribute("data-theme") === "light";
  const css =
    typeof window !== "undefined"
      ? getComputedStyle(document.documentElement)
      : null;
  const v = (name: string, fallback: string) =>
    css?.getPropertyValue(name).trim() || fallback;
  return {
    bg: v("--wt-surface", isLight ? "#FFFFFF" : "#0F1218"),
    text: v("--wt-muted", isLight ? "#505A6B" : "#868FA2"),
    strong: v("--wt-text", isLight ? "#101828" : "#E6E9F0"),
    label: v("--wt-raised-2", isLight ? "#E6E9EE" : "#1D222C"),
    grid: isLight ? "rgba(16, 24, 40, 0.05)" : "rgba(148, 163, 184, 0.05)",
    cross: isLight ? "rgba(80, 90, 107, 0.45)" : "rgba(134, 143, 162, 0.45)",
    border: v(
      "--wt-border",
      isLight ? "rgba(16, 24, 40, 0.08)" : "rgba(255, 255, 255, 0.06)",
    ),
  };
}

function chartThemeOptions(theme: ReturnType<typeof readChartTheme>) {
  return {
    layout: {
      background: { type: ColorType.Solid, color: theme.bg },
      textColor: theme.text,
    },
    grid: {
      vertLines: { color: theme.grid },
      horzLines: { color: theme.grid },
    },
    crosshair: {
      vertLine: { color: theme.cross, labelBackgroundColor: theme.label },
      horzLine: { color: theme.cross, labelBackgroundColor: theme.label },
    },
    rightPriceScale: { borderColor: theme.border },
    timeScale: { borderColor: theme.border },
  };
}

function BarCountdown({ stepSec, tag }: { stepSec: number; tag: string }) {
  const [nowMs, setNowMs] = useState(Date.now);
  useEffect(() => {
    setNowMs(Date.now());
    const timer = window.setInterval(() => {
      if (typeof document === "undefined" || !document.hidden) {
        setNowMs(Date.now());
      }
    }, 1000);
    return () => window.clearInterval(timer);
  }, []);
  const nowSec = Math.floor(nowMs / 1000);
  const barSecLeft = stepSec - (nowSec % stepSec);
  return (
    <span className="rmc-tv-countdown" aria-label="Time left in current bar">
      <small>{tag}</small>
      <b>{formatBarCountdown(barSecLeft)}</b>
    </span>
  );
}

function pulseWeightsFromShares(shares: readonly number[]): number[] {
  const clean = shares.map((v) => (Number.isFinite(v) && v > 0 ? v : 0));
  const total = clean.reduce((s, v) => s + v, 0);
  if (total <= 0) return [2000, 2000, 2000, 2000, 2000];
  const raw = clean.map((v) => Math.round((v / total) * 100) * 100);
  let diff = 10000 - raw.reduce((s, v) => s + v, 0);
  let bestIdx = 0;
  for (let i = 1; i < raw.length; i++) {
    if (clean[i] > clean[bestIdx]) bestIdx = i;
  }
  raw[bestIdx] = Math.max(0, raw[bestIdx] + diff);
  diff = 10000 - raw.reduce((s, v) => s + v, 0);
  if (diff !== 0) raw[2] += diff;
  return raw;
}

function formatRangesShort(ranges?: readonly number[]): string {
  if (!ranges || ranges.length === 0) return "";
  if (ranges.length === 5) return "Wide";
  return ranges.map((r) => RANGE_LETTERS[r] ?? "").join("·");
}

function formatClockHHMM(sec: number): string {
  return new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(sec * 1000);
}

function formatUsdShort(p: number): string {
  if (!Number.isFinite(p) || p <= 0) return "—";
  return `$${p.toLocaleString(undefined, { maximumFractionDigits: 1 })}`;
}

function estimateLiveReturnSol(
  rangeSol: readonly (string | null)[] | undefined,
  winRange: number | null,
): { sol: string; pct: string } | null {
  if (!rangeSol || rangeSol.length !== 5 || winRange === null) return null;
  let total = 0;
  let est = 0;
  for (let i = 0; i < 5; i++) {
    const v = Number(String(rangeSol[i] ?? "0").replace(/,/g, ""));
    if (!Number.isFinite(v) || v <= 0) continue;
    total += v;
    const dist = Math.abs(i - winRange);
    est += v * (dist === 0 ? 0.995 : dist === 1 ? 0.925 : 0.9);
  }
  if (total <= 0) return null;
  return {
    sol: est >= 1 ? est.toFixed(3) : est.toFixed(4),
    pct: `${((est / total) * 100).toFixed(1)}%`,
  };
}

interface TradingViewCanvasProps {
  bars: readonly CandleBar[];
  tab: TvMainTab;
  candleMode: TvCandleMode;
  interval: ChartInterval;
  roundOpenPrice?: number | null;
  rangeInnerBps: number;
  rangeOuterBps: number;
  showRangeLines: boolean;
  showOutcomes: boolean;
  showVolume: boolean;
  showEmaCross: boolean;
  showBollinger: boolean;
  showVwap: boolean;
  showAtr10m: boolean;
  showRsi14: boolean;
  showMacd: boolean;
  showSupertrend: boolean;
  showPrevRoundHL: boolean;
  showRangeProb: boolean;
  avgMoveBps10m: number | null;
  resetSeq: number;
  roundOutcomes: readonly TenMinOutcome[];
  focusRange: {
    roundSlot: number;
    startSec: number;
    endSec: number;
    open: number;
    close?: number;
    moveBps: number;
    range: number;
    letter: string;
  } | null;
  highlightRange: number | null;
  onClearFocus?: () => void;
  userMarkers: readonly UserChartMarker[];
  allocationWeights?: readonly number[];
  showPreviewBands?: boolean;
  onDismissPreviewBands?: () => void;
  chartHeightPx?: number | null;
  walletOwner?: string | null;
  activeTool: ChartToolMode;
  stickyTool?: boolean;
  clearRulerSeq?: number;
  onHasRulerChange?: (has: boolean) => void;
  onClearTool?: () => void;
  drawings: ChartDrawingsState;
  onChangeDrawings: (next: ChartDrawingsState) => void;
  onPriceAlertTriggered?: (alert: {
    price: number;
    direction: "above" | "below";
  }) => void;
  onClaimUserRound?: (roundSlot: number) => void;
  onInspectUserRound?: (roundSlot: number) => void;
  onCloneUserRound?: (marker: UserChartMarker) => void;
  claimBusy?: boolean;
  topOverlay: ReactNode;
  onHover: (pt: TvHoverPoint | null) => void;
  onClickOutcomeTime?: (timeSec: number) => void;
}

function TradingViewCanvas({
  bars,
  tab,
  candleMode,
  interval,
  roundOpenPrice = null,
  rangeInnerBps,
  rangeOuterBps,
  showRangeLines,
  showOutcomes,
  showVolume,
  showEmaCross,
  showBollinger,
  showVwap,
  showAtr10m,
  showRsi14,
  showMacd,
  showSupertrend,
  showPrevRoundHL,
  showRangeProb,
  avgMoveBps10m,
  resetSeq,
  roundOutcomes,
  focusRange,
  highlightRange,
  onClearFocus,
  userMarkers,
  allocationWeights,
  showPreviewBands = true,
  onDismissPreviewBands,
  chartHeightPx = null,
  walletOwner = null,
  activeTool,
  stickyTool = true,
  clearRulerSeq = 0,
  onHasRulerChange,
  onClearTool,
  drawings,
  onChangeDrawings,
  onPriceAlertTriggered,
  onClaimUserRound,
  onInspectUserRound,
  onCloneUserRound,
  claimBusy = false,
  topOverlay,
  onHover,
  onClickOutcomeTime,
}: TradingViewCanvasProps) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const seriesRef = useRef<
    | ISeriesApi<"Candlestick">
    | ISeriesApi<"Bar">
    | ISeriesApi<"Area">
    | ISeriesApi<"Baseline">
    | null
  >(null);
  const volumeSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const emaFastRef = useRef<ISeriesApi<"Line"> | null>(null);
  const emaSlowRef = useRef<ISeriesApi<"Line"> | null>(null);
  const bbUpperRef = useRef<ISeriesApi<"Line"> | null>(null);
  const bbBasisRef = useRef<ISeriesApi<"Line"> | null>(null);
  const bbLowerRef = useRef<ISeriesApi<"Line"> | null>(null);
  const vwapSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const supertrendRef = useRef<ISeriesApi<"Line"> | null>(null);
  const rsiSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const macdLineRef = useRef<ISeriesApi<"Line"> | null>(null);
  const macdSigRef = useRef<ISeriesApi<"Line"> | null>(null);
  const macdHistRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const markersPluginRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const priceLinesRef = useRef<IPriceLine[]>([]);
  const autoscaleBoundsRef = useRef<{ min: number; max: number } | null>(null);
  const expandRangeAutoscale = useRef<AutoscaleInfoProvider>((original) => {
    const res = original();
    const b = autoscaleBoundsRef.current;
    if (res?.priceRange && b) {
      res.priceRange.minValue = Math.min(res.priceRange.minValue, b.min);
      res.priceRange.maxValue = Math.max(res.priceRange.maxValue, b.max);
    }
    return res;
  }).current;
  const seriesKindRef = useRef<MainSeriesKind | null>(null);
  const seriesSyncRef = useRef<{
    key: string;
    firstTime: number;
    lastTime: number;
    len: number;
    indSig: string;
  }>({ key: "", firstTime: 0, lastTime: 0, len: 0, indSig: "" });
  const fitKeyRef = useRef<string>("");
  const fitBarCountRef = useRef<number>(0);
  const lastFocusRef = useRef<number | null>(null);
  const lastResetRef = useRef<number>(0);
  const lookupRef = useRef<Map<number, TvHoverPoint>>(new Map());
  const onHoverRef = useRef(onHover);
  onHoverRef.current = onHover;
  const onClickOutcomeRef = useRef(onClickOutcomeTime);
  onClickOutcomeRef.current = onClickOutcomeTime;
  const activeToolRef = useRef(activeTool);
  activeToolRef.current = activeTool;
  const userMarkersRef = useRef(userMarkers);
  userMarkersRef.current = userMarkers;

  const [overlayTick, setOverlayTick] = useState(0);
  const [pinnedSlot, setPinnedSlot] = useState<number | null>(null);
  const [hoveredTagSlot, setHoveredTagSlot] = useState<number | null>(null);
  const [crosshairSlot, setCrosshairSlot] = useState<number | null>(null);
  const hoverGraceTimerRef = useRef<number | null>(null);
  const overlayRafRef = useRef<number | null>(null);
  const scheduleOverlaySync = useRef(() => {
    if (overlayRafRef.current !== null) return;
    overlayRafRef.current = window.requestAnimationFrame(() => {
      overlayRafRef.current = null;
      setOverlayTick((n) => (n + 1) % 1_000_000);
    });
  });
  const [rulerState, setRulerState] = useState<{
    x1: number;
    y1: number;
    x2: number;
    y2: number;
    p1: number;
    p2: number;
    t1: number | null;
    t2: number | null;
    mode: "drag" | "await2" | "pinned";
  } | null>(null);
  const [trendDraft, setTrendDraft] = useState<{
    t1: number;
    p1: number;
    x1: number;
    y1: number;
    x2: number;
    y2: number;
  } | null>(null);
  const [selectedDrawing, setSelectedDrawing] = useState<
    { kind: "trendline"; id: string } | { kind: "alert"; id: string } | null
  >(null);
  const [dragDrawing, setDragDrawing] = useState<
    | {
        kind: "trendline";
        id: string;
        mode: "p1" | "p2" | "body";
        startT1: number;
        startP1: number;
        startT2: number;
        startP2: number;
        origT: number;
        origP: number;
      }
    | { kind: "alert"; id: string }
    | null
  >(null);

  useEffect(() => {
    onHasRulerChange?.(Boolean(rulerState));
  }, [rulerState, onHasRulerChange]);

  useEffect(() => {
    if (clearRulerSeq > 0) {
      setRulerState(null);
      setTrendDraft(null);
      setSelectedDrawing(null);
    }
  }, [clearRulerSeq]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (e.key === "Escape") {
        if (trendDraft || activeTool || rulerState || selectedDrawing) {
          setTrendDraft(null);
          setRulerState(null);
          setSelectedDrawing(null);
          onClearTool?.();
        }
      } else if (
        (e.key === "Delete" || e.key === "Backspace") &&
        selectedDrawing
      ) {
        e.preventDefault();
        if (selectedDrawing.kind === "trendline") {
          const next: ChartDrawingsState = {
            ...drawings,
            trendlines: drawings.trendlines.filter(
              (t) => t.id !== selectedDrawing.id,
            ),
          };
          onChangeDrawings(next);
          saveChartDrawings(walletOwner, next);
        } else {
          const next: ChartDrawingsState = {
            ...drawings,
            alerts: drawings.alerts.filter((a) => a.id !== selectedDrawing.id),
          };
          onChangeDrawings(next);
          saveChartDrawings(walletOwner, next);
        }
        setSelectedDrawing(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    trendDraft,
    activeTool,
    rulerState,
    selectedDrawing,
    drawings,
    walletOwner,
    onChangeDrawings,
    onClearTool,
  ]);

  const enterHover = (slot: number) => {
    if (hoverGraceTimerRef.current !== null) {
      window.clearTimeout(hoverGraceTimerRef.current);
      hoverGraceTimerRef.current = null;
    }
    setHoveredTagSlot(slot);
  };
  const leaveHover = (slot: number) => {
    if (hoverGraceTimerRef.current !== null) {
      window.clearTimeout(hoverGraceTimerRef.current);
    }
    hoverGraceTimerRef.current = window.setTimeout(() => {
      hoverGraceTimerRef.current = null;
      setHoveredTagSlot((prev) => (prev === slot ? null : prev));
    }, 200);
  };
  useEffect(() => {
    return () => {
      if (hoverGraceTimerRef.current !== null) {
        window.clearTimeout(hoverGraceTimerRef.current);
      }
      if (overlayRafRef.current !== null) {
        window.cancelAnimationFrame(overlayRafRef.current);
      }
    };
  }, []);

  const prepared = useMemo(() => {
    const working =
      tab === "Candles" && candleMode === "rounds"
        ? aggregateTenMin(bars)
        : tab === "Candles" && candleMode === "renko"
          ? buildRenkoBars(bars, 0.0005)
          : bars;

    const lookup = new Map<number, TvHoverPoint>();
    const hasVolume = showVolume && working.some((b) => (b.volume ?? 0) > 0);
    const volumeData = hasVolume
      ? working.map((b) => {
          let color =
            b.close >= b.open
              ? "rgba(47, 184, 140, 0.30)"
              : "rgba(224, 86, 111, 0.30)";
          if (tab === "Candles" && candleMode === "rounds") {
            const bps = b.open > 0 ? ((b.close - b.open) / b.open) * 10_000 : 0;
            color = `${RANGE_SPECTRUM_COLORS[classifyMoveBps(bps, rangeInnerBps, rangeOuterBps)]}52`;
          }
          return {
            time: b.time as UTCTimestamp,
            value: b.volume ?? 0,
            color,
          };
        })
      : [];

    const emaFastData = showEmaCross ? computeEma(working, 9) : [];
    const emaSlowData = showEmaCross ? computeEma(working, 21) : [];
    const bb = showBollinger
      ? computeBollinger(working, 20, 2)
      : { upper: [], basis: [], lower: [] };
    const vwapData = showVwap ? computeVwap(working) : [];
    const rsiData = showRsi14 ? computeRsi(working, 14) : [];
    const rsiByTime = new Map<number, number>();
    for (const pt of rsiData) rsiByTime.set(Number(pt.time), pt.value);
    const supertrendData = showSupertrend
      ? computeSupertrend(working, 10, 3).map((pt) => ({
          time: pt.time as UTCTimestamp,
          value: pt.value,
          color: pt.color,
        }))
      : [];
    const macdRaw = showMacd
      ? computeMacd(working, 12, 26, 9)
      : { macd: [], signal: [], histogram: [] };
    const macdData = {
      macd: macdRaw.macd.map((p) => ({
        time: p.time as UTCTimestamp,
        value: p.value,
      })),
      signal: macdRaw.signal.map((p) => ({
        time: p.time as UTCTimestamp,
        value: p.value,
      })),
      histogram: macdRaw.histogram.map((p) => ({
        time: p.time as UTCTimestamp,
        value: p.value,
        color: p.color,
      })),
    };

    if (tab === "Line" || tab === "Baseline") {
      const lineData = working.map((b) => {
        lookup.set(b.time, {
          timeMs: b.time * 1000,
          open: b.open,
          high: b.high,
          low: b.low,
          close: b.close,
          rawOpen: b.open,
          rawHigh: b.high,
          rawLow: b.low,
          rawClose: b.close,
          volume: b.volume,
          rsi: rsiByTime.get(b.time),
        });
        return { time: b.time as UTCTimestamp, value: b.close };
      });
      return {
        lineData,
        candleData: [],
        volumeData,
        emaFastData,
        emaSlowData,
        bb,
        vwapData,
        rsiData,
        supertrendData,
        macdData,
        hasVolume,
        lookup,
        rawBars: bars,
      };
    }

    if (candleMode === "ha") {
      const candleData: Array<{
        time: UTCTimestamp;
        open: number;
        high: number;
        low: number;
        close: number;
      }> = [];
      let prevHaOpen = 0;
      let prevHaClose = 0;
      for (let i = 0; i < working.length; i++) {
        const b = working[i];
        const haClose = (b.open + b.high + b.low + b.close) / 4;
        const haOpen =
          i === 0 ? (b.open + b.close) / 2 : (prevHaOpen + prevHaClose) / 2;
        const haHigh = Math.max(b.high, haOpen, haClose);
        const haLow = Math.min(b.low, haOpen, haClose);
        prevHaOpen = haOpen;
        prevHaClose = haClose;
        lookup.set(b.time, {
          timeMs: b.time * 1000,
          open: haOpen,
          high: haHigh,
          low: haLow,
          close: haClose,
          rawOpen: b.open,
          rawHigh: b.high,
          rawLow: b.low,
          rawClose: b.close,
          volume: b.volume,
          rsi: rsiByTime.get(b.time),
        });
        candleData.push({
          time: b.time as UTCTimestamp,
          open: haOpen,
          high: haHigh,
          low: haLow,
          close: haClose,
        });
      }
      return {
        lineData: [],
        candleData,
        volumeData,
        emaFastData,
        emaSlowData,
        bb,
        vwapData,
        rsiData,
        supertrendData,
        macdData,
        hasVolume,
        lookup,
        rawBars: bars,
      };
    }

    if (candleMode === "hollow") {
      const candleData = working.map((b) => {
        const up = b.close >= b.open;
        lookup.set(b.time, {
          timeMs: b.time * 1000,
          open: b.open,
          high: b.high,
          low: b.low,
          close: b.close,
          rawOpen: b.open,
          rawHigh: b.high,
          rawLow: b.low,
          rawClose: b.close,
          volume: b.volume,
          rsi: rsiByTime.get(b.time),
        });
        return {
          time: b.time as UTCTimestamp,
          open: b.open,
          high: b.high,
          low: b.low,
          close: b.close,
          color: up ? "rgba(0, 0, 0, 0)" : "#E0566F",
          borderColor: up ? "#2FB88C" : "#E0566F",
          wickColor: up ? "#2FB88C" : "#E0566F",
        };
      });
      return {
        lineData: [],
        candleData,
        volumeData,
        emaFastData,
        emaSlowData,
        bb,
        vwapData,
        rsiData,
        supertrendData,
        macdData,
        hasVolume,
        lookup,
        rawBars: bars,
      };
    }

    if (candleMode === "rounds") {
      const candleData = working.map((b) => {
        const moveBps = b.open > 0 ? ((b.close - b.open) / b.open) * 10_000 : 0;
        const range = classifyMoveBps(moveBps, rangeInnerBps, rangeOuterBps);
        const color = RANGE_SPECTRUM_COLORS[range] ?? "#6F7889";
        lookup.set(b.time, {
          timeMs: b.time * 1000,
          open: b.open,
          high: b.high,
          low: b.low,
          close: b.close,
          rawOpen: b.open,
          rawHigh: b.high,
          rawLow: b.low,
          rawClose: b.close,
          volume: b.volume,
          rsi: rsiByTime.get(b.time),
          range,
          letter: RANGE_LETTERS[range] ?? "C",
          moveBps,
        });
        return {
          time: b.time as UTCTimestamp,
          open: b.open,
          high: b.high,
          low: b.low,
          close: b.close,
          color,
          borderColor: color,
          wickColor: color,
        };
      });
      return {
        lineData: [],
        candleData,
        volumeData,
        emaFastData,
        emaSlowData,
        bb,
        vwapData,
        rsiData,
        supertrendData,
        macdData,
        hasVolume,
        lookup,
        rawBars: bars,
      };
    }

    const candleData = working.map((b) => {
      lookup.set(b.time, {
        timeMs: b.time * 1000,
        open: b.open,
        high: b.high,
        low: b.low,
        close: b.close,
        rawOpen: b.open,
        rawHigh: b.high,
        rawLow: b.low,
        rawClose: b.close,
        volume: b.volume,
        rsi: rsiByTime.get(b.time),
      });
      return {
        time: b.time as UTCTimestamp,
        open: b.open,
        high: b.high,
        low: b.low,
        close: b.close,
      };
    });
    return {
      lineData: [],
      candleData,
      volumeData,
      emaFastData,
      emaSlowData,
      bb,
      vwapData,
      rsiData,
      supertrendData,
      macdData,
      hasVolume,
      lookup,
      rawBars: bars,
    };
  }, [
    bars,
    tab,
    candleMode,
    rangeInnerBps,
    rangeOuterBps,
    showVolume,
    showEmaCross,
    showBollinger,
    showVwap,
    showRsi14,
    showMacd,
    showSupertrend,
  ]);

  lookupRef.current = prepared.lookup;

  const anchorOpenPrice = useMemo(() => {
    if (
      typeof roundOpenPrice === "number" &&
      Number.isFinite(roundOpenPrice) &&
      roundOpenPrice > 0
    ) {
      return roundOpenPrice;
    }
    if (!prepared.rawBars.length) return null;
    const latest = prepared.rawBars[prepared.rawBars.length - 1];
    const currentSlot = Math.floor(latest.time / 600) * 600;
    const slotFirst = prepared.rawBars.find((b) => b.time >= currentSlot);
    return slotFirst?.open ?? latest.open ?? null;
  }, [prepared.rawBars, roundOpenPrice]);

  // Mount chart once per canvas mount
  useEffect(() => {
    const el = hostRef.current;
    if (!el) return;
    let chart: IChartApi;
    try {
      const theme0 = readChartTheme();
      chart = createChart(el, {
        autoSize: false,
        width: Math.max(260, el.clientWidth || 640),
        height: Math.max(240, el.clientHeight || 310),
        layout: {
          background: { type: ColorType.Solid, color: theme0.bg },
          textColor: theme0.text,
          fontFamily: "inherit",
          fontSize: 11,
          attributionLogo: false,
        },
        grid: {
          vertLines: { color: theme0.grid },
          horzLines: { color: theme0.grid },
        },
        crosshair: {
          mode: CrosshairMode.Normal,
          vertLine: {
            color: theme0.cross,
            style: LineStyle.Dashed,
            labelBackgroundColor: theme0.label,
          },
          horzLine: {
            color: theme0.cross,
            style: LineStyle.Dashed,
            labelBackgroundColor: theme0.label,
          },
        },
        rightPriceScale: {
          borderColor: theme0.border,
          scaleMargins: { top: 0.08, bottom: 0.22 },
        },
        localization: {
          timeFormatter: (t: Time) => {
            if (typeof t !== "number" || !Number.isFinite(t)) return String(t);
            const d = new Date(t * 1000);
            if (interval === "1d") {
              return new Intl.DateTimeFormat(undefined, {
                month: "short",
                day: "numeric",
              }).format(d);
            }
            return new Intl.DateTimeFormat(undefined, {
              hour: "2-digit",
              minute: "2-digit",
              ...(interval === "10s" ? { second: "2-digit" } : {}),
              hourCycle: "h23",
            }).format(d);
          },
        },
        timeScale: {
          borderColor: theme0.border,
          timeVisible: interval !== "1d",
          secondsVisible: interval === "10s",
          rightOffset: 6,
          barSpacing: 8,
          minBarSpacing: 3,
          tickMarkFormatter: (t: Time, tickMarkType: number) => {
            if (typeof t !== "number" || !Number.isFinite(t)) return "";
            const d = new Date(t * 1000);
            // DayOfMonth (2) or Month (1) or Year (0) -> show MMM DD in local timezone
            if (tickMarkType <= 2 || interval === "1d") {
              return new Intl.DateTimeFormat(undefined, {
                month: "short",
                day: "numeric",
              }).format(d);
            }
            return new Intl.DateTimeFormat(undefined, {
              hour: "2-digit",
              minute: "2-digit",
              ...(interval === "10s" ? { second: "2-digit" } : {}),
              hourCycle: "h23",
            }).format(d);
          },
        },
        handleScroll: {
          mouseWheel: true,
          pressedMouseMove: true,
          horzTouchDrag: true,
          vertTouchDrag: false,
        },
        handleScale: {
          axisPressedMouseMove: true,
          mouseWheel: true,
          pinch: true,
        },
      });
    } catch {
      return undefined;
    }

    const volSeries = chart.addSeries(HistogramSeries, {
      priceFormat: { type: "volume" },
      priceScaleId: "",
      lastValueVisible: false,
      priceLineVisible: false,
    });
    volSeries.priceScale().applyOptions({
      scaleMargins: { top: 0.8, bottom: 0 },
    });

    const bbUpper = chart.addSeries(LineSeries, {
      color: "rgba(139, 149, 168, 0.65)",
      lineWidth: 1,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });
    const bbBasis = chart.addSeries(LineSeries, {
      color: "rgba(139, 149, 168, 0.34)",
      lineWidth: 1,
      lineStyle: LineStyle.Dotted,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });
    const bbLower = chart.addSeries(LineSeries, {
      color: "rgba(139, 149, 168, 0.65)",
      lineWidth: 1,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });

    const emaFast = chart.addSeries(LineSeries, {
      color: "#2FB88C",
      lineWidth: 1,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });
    const emaSlow = chart.addSeries(LineSeries, {
      color: "#D98466",
      lineWidth: 2,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });

    const vwapSeries = chart.addSeries(LineSeries, {
      color: "#D4A24C",
      lineWidth: 1,
      lineStyle: LineStyle.Dashed,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });
    const stSeries = chart.addSeries(LineSeries, {
      color: "#2FB88C",
      lineWidth: 2,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });

    chartRef.current = chart;
    volumeSeriesRef.current = volSeries;
    bbUpperRef.current = bbUpper;
    bbBasisRef.current = bbBasis;
    bbLowerRef.current = bbLower;
    emaFastRef.current = emaFast;
    emaSlowRef.current = emaSlow;
    vwapSeriesRef.current = vwapSeries;
    supertrendRef.current = stSeries;

    const handleCrosshair = (param: {
      time?: Time;
      point?: { x: number; y: number };
    }) => {
      if (!param || param.time === undefined || !param.point) {
        onHoverRef.current?.(null);
        setCrosshairSlot(null);
        return;
      }
      const key =
        typeof param.time === "number" ? param.time : Number(param.time);
      onHoverRef.current?.(lookupRef.current.get(key) ?? null);
      const hit = userMarkersRef.current.find(
        (m) => key >= m.time && key < m.time + 600,
      );
      setCrosshairSlot(hit ? hit.roundSlot : null);
    };
    chart.subscribeCrosshairMove(handleCrosshair);

    let pointerDownPos: { x: number; y: number } | null = null;
    const handleHostPointerDown = (ev: PointerEvent) => {
      pointerDownPos = { x: ev.clientX, y: ev.clientY };
    };
    el.addEventListener("pointerdown", handleHostPointerDown, {
      passive: true,
    });
    const handleChartClick = (param: {
      time?: Time;
      point?: { x: number; y: number };
      sourceEvent?: { clientX?: number; clientY?: number };
    }) => {
      if (activeToolRef.current !== null) return;
      if (!param || param.time === undefined) return;
      if (
        pointerDownPos &&
        param.sourceEvent &&
        typeof param.sourceEvent.clientX === "number" &&
        typeof param.sourceEvent.clientY === "number"
      ) {
        const dist = Math.hypot(
          param.sourceEvent.clientX - pointerDownPos.x,
          param.sourceEvent.clientY - pointerDownPos.y,
        );
        if (dist > 4) return;
      }
      const key =
        typeof param.time === "number" ? param.time : Number(param.time);
      if (Number.isFinite(key) && key > 0) {
        onClickOutcomeRef.current?.(key);
      }
    };
    chart.subscribeClick(handleChartClick);

    const handleRangeSync = () => scheduleOverlaySync.current();
    chart.timeScale().subscribeVisibleLogicalRangeChange(handleRangeSync);

    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (rect && rect.width > 0 && rect.height > 0) {
        chart.applyOptions({
          width: Math.floor(rect.width),
          height: Math.floor(rect.height),
        });
        scheduleOverlaySync.current();
      }
    });
    ro.observe(el.parentElement ?? el);

    const themeObserver = new MutationObserver(() => {
      chart.applyOptions(chartThemeOptions(readChartTheme()));
    });
    themeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme"],
    });

    return () => {
      ro.disconnect();
      themeObserver.disconnect();
      try {
        chart.unsubscribeCrosshairMove(handleCrosshair);
      } catch {}
      try {
        chart.unsubscribeClick(handleChartClick);
      } catch {}
      el.removeEventListener("pointerdown", handleHostPointerDown);
      try {
        chart.timeScale().unsubscribeVisibleLogicalRangeChange(handleRangeSync);
      } catch {}
      try {
        markersPluginRef.current?.detach();
      } catch {}
      markersPluginRef.current = null;
      try {
        chart.remove();
      } catch {}
      chartRef.current = null;
      seriesRef.current = null;
      volumeSeriesRef.current = null;
      bbUpperRef.current = null;
      bbBasisRef.current = null;
      bbLowerRef.current = null;
      emaFastRef.current = null;
      emaSlowRef.current = null;
      vwapSeriesRef.current = null;
      supertrendRef.current = null;
      rsiSeriesRef.current = null;
      macdLineRef.current = null;
      macdSigRef.current = null;
      macdHistRef.current = null;
      seriesKindRef.current = null;
      seriesSyncRef.current = {
        key: "",
        firstTime: 0,
        lastTime: 0,
        len: 0,
        indSig: "",
      };
      fitKeyRef.current = "";
      fitBarCountRef.current = 0;
      priceLinesRef.current = [];
    };
  }, []);

  // Update time scale options on interval change without tearing down chart
  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    chart.timeScale().applyOptions({
      timeVisible: interval !== "1d",
      secondsVisible: interval === "10s",
    });
  }, [interval]);

  // Unified native Lightweight Charts v5 sub-pane lifecycle for RSI (14) + MACD (12, 26, 9)
  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    // Tear down any existing sub-pane series & extra panes cleanly so toggling RSI/MACD in any order never leaks panes
    for (const ref of [rsiSeriesRef, macdLineRef, macdSigRef, macdHistRef]) {
      if (ref.current) {
        try {
          chart.removeSeries(ref.current);
        } catch {}
        ref.current = null;
      }
    }
    try {
      while (chart.panes().length > 1) {
        chart.removePane(chart.panes().length - 1);
      }
    } catch {}

    let nextPane = 1;
    if (showRsi14) {
      try {
        const rsi = chart.addSeries(
          LineSeries,
          {
            color: "#33A9B8",
            lineWidth: 2,
            priceLineVisible: false,
            lastValueVisible: true,
            priceFormat: { type: "price", precision: 1, minMove: 0.1 },
            autoscaleInfoProvider: () => ({
              priceRange: { minValue: 10, maxValue: 90 },
            }),
          },
          nextPane,
        );
        rsi.createPriceLine({
          price: 70,
          color: "rgba(224, 86, 111, 0.50)",
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "70",
        });
        rsi.createPriceLine({
          price: 30,
          color: "rgba(47, 184, 140, 0.50)",
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "30",
        });
        rsiSeriesRef.current = rsi;
        nextPane += 1;
      } catch {}
    }

    if (showMacd) {
      try {
        const hist = chart.addSeries(
          HistogramSeries,
          {
            priceLineVisible: false,
            lastValueVisible: false,
            priceFormat: { type: "price", precision: 1, minMove: 0.1 },
          },
          nextPane,
        );
        const line = chart.addSeries(
          LineSeries,
          {
            color: "#33A9B8",
            lineWidth: 2,
            priceLineVisible: false,
            lastValueVisible: true,
            priceFormat: { type: "price", precision: 1, minMove: 0.1 },
          },
          nextPane,
        );
        const sig = chart.addSeries(
          LineSeries,
          {
            color: "#D98466",
            lineWidth: 1,
            priceLineVisible: false,
            lastValueVisible: false,
            priceFormat: { type: "price", precision: 1, minMove: 0.1 },
          },
          nextPane,
        );
        macdHistRef.current = hist;
        macdLineRef.current = line;
        macdSigRef.current = sig;
      } catch {}
    }

    try {
      const panes = chart.panes();
      if (panes.length === 2) {
        panes[0].setStretchFactor(3);
        panes[1].setStretchFactor(1);
      } else if (panes.length >= 3) {
        panes[0].setStretchFactor(3.2);
        panes[1].setStretchFactor(1);
        panes[2].setStretchFactor(1);
      }
    } catch {}
    scheduleOverlaySync.current();
  }, [showRsi14, showMacd]);

  useEffect(() => {
    if (showRsi14 && rsiSeriesRef.current) {
      rsiSeriesRef.current.setData(prepared.rsiData);
    }
  }, [showRsi14, prepared.rsiData]);

  useEffect(() => {
    if (showMacd) {
      macdHistRef.current?.setData(prepared.macdData.histogram);
      macdLineRef.current?.setData(prepared.macdData.macd);
      macdSigRef.current?.setData(prepared.macdData.signal);
    }
  }, [showMacd, prepared.macdData]);

  const bandRefPrice =
    anchorOpenPrice ??
    prepared.rawBars[prepared.rawBars.length - 1]?.close ??
    null;
  const computeRangeAutoscaleBounds = () => {
    if (
      interval !== "1d" &&
      (showRangeLines || showPreviewBands) &&
      bandRefPrice &&
      bandRefPrice > 0
    ) {
      const padRel = Math.max((rangeOuterBps / 10_000) * 1.55, 0.0028);
      return {
        min: bandRefPrice * (1 - padRel),
        max: bandRefPrice * (1 + padRel),
      };
    }
    return null;
  };
  autoscaleBoundsRef.current = computeRangeAutoscaleBounds();

  // Sync main series, volume, overlays, markers & viewport incrementally
  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    autoscaleBoundsRef.current = computeRangeAutoscaleBounds();

    const desiredKind: MainSeriesKind =
      tab === "Line"
        ? "Area"
        : tab === "Baseline"
          ? "Baseline"
          : candleMode === "bars"
            ? "Bar"
            : "Candlestick";

    let seriesRecreated = false;
    if (seriesKindRef.current !== desiredKind) {
      seriesRecreated = true;
      if (markersPluginRef.current) {
        try {
          markersPluginRef.current.detach();
        } catch {}
        markersPluginRef.current = null;
      }
      if (seriesRef.current) {
        try {
          chart.removeSeries(seriesRef.current);
        } catch {}
        seriesRef.current = null;
        priceLinesRef.current = [];
      }
      if (desiredKind === "Area") {
        seriesRef.current = chart.addSeries(AreaSeries, {
          lineColor: "#2FB88C",
          topColor: "rgba(47, 184, 140, 0.24)",
          bottomColor: "rgba(47, 184, 140, 0.0)",
          lineWidth: 2,
          priceLineColor: "#2FB88C",
          lastValueVisible: true,
          autoscaleInfoProvider: expandRangeAutoscale,
        });
      } else if (desiredKind === "Baseline") {
        const basePrice =
          focusRange?.open ??
          anchorOpenPrice ??
          prepared.rawBars[prepared.rawBars.length - 1]?.open ??
          60000;
        seriesRef.current = chart.addSeries(BaselineSeries, {
          baseValue: { type: "price", price: basePrice },
          topLineColor: "#2FB88C",
          topFillColor1: "rgba(47, 184, 140, 0.26)",
          topFillColor2: "rgba(47, 184, 140, 0.02)",
          bottomLineColor: "#E0566F",
          bottomFillColor1: "rgba(224, 86, 111, 0.02)",
          bottomFillColor2: "rgba(224, 86, 111, 0.26)",
          lineWidth: 2,
          lastValueVisible: true,
          autoscaleInfoProvider: expandRangeAutoscale,
        });
      } else if (desiredKind === "Bar") {
        seriesRef.current = chart.addSeries(BarSeries, {
          upColor: "#2FB88C",
          downColor: "#E0566F",
          thinBars: false,
          lastValueVisible: true,
          autoscaleInfoProvider: expandRangeAutoscale,
        });
      } else {
        seriesRef.current = chart.addSeries(CandlestickSeries, {
          upColor: "#2FB88C",
          downColor: "#E0566F",
          borderUpColor: "#2FB88C",
          borderDownColor: "#E0566F",
          wickUpColor: "#2FB88C",
          wickDownColor: "#E0566F",
          priceLineColor: "#2FB88C",
          lastValueVisible: true,
          autoscaleInfoProvider: expandRangeAutoscale,
        });
      }
      seriesKindRef.current = desiredKind;
      seriesSyncRef.current = {
        key: "",
        firstTime: 0,
        lastTime: 0,
        len: 0,
        indSig: "",
      };
      fitKeyRef.current = "";
      fitBarCountRef.current = 0;
    }

    const series = seriesRef.current;
    if (!series) return;

    chart.priceScale("right").applyOptions({
      scaleMargins: prepared.hasVolume
        ? { top: 0.08, bottom: 0.23 }
        : { top: 0.08, bottom: 0.12 },
    });

    const mainData: readonly any[] =
      desiredKind === "Area" || desiredKind === "Baseline"
        ? prepared.lineData
        : prepared.candleData;
    const seriesKey = `${desiredKind}:${tab}:${candleMode}:${interval}`;
    const indSig = `${prepared.hasVolume ? 1 : 0}:${showEmaCross ? 1 : 0}:${showBollinger ? 1 : 0}:${showVwap ? 1 : 0}:${showSupertrend ? 1 : 0}`;
    const firstT0 = mainData.length ? Number(mainData[0].time) : 0;
    const lastT0 = mainData.length
      ? Number(mainData[mainData.length - 1].time)
      : 0;
    const prevSync = seriesSyncRef.current;
    const canIncremental = Boolean(
      !seriesRecreated &&
      prevSync.len > 0 &&
      mainData.length > 0 &&
      prevSync.key === seriesKey &&
      prevSync.indSig === indSig &&
      prevSync.firstTime === firstT0 &&
      (mainData.length === prevSync.len ||
        mainData.length === prevSync.len + 1) &&
      lastT0 >= prevSync.lastTime &&
      desiredKind !== "Baseline" &&
      candleMode !== "renko" &&
      candleMode !== "ha",
    );

    if (canIncremental) {
      const lastPoint = mainData[mainData.length - 1];
      (series as any).update(lastPoint);
      if (prepared.volumeData.length) {
        volumeSeriesRef.current?.update(
          prepared.volumeData[prepared.volumeData.length - 1],
        );
      }
      if (prepared.bb.upper.length) {
        bbUpperRef.current?.update(
          prepared.bb.upper[prepared.bb.upper.length - 1],
        );
      }
      if (prepared.bb.basis.length) {
        bbBasisRef.current?.update(
          prepared.bb.basis[prepared.bb.basis.length - 1],
        );
      }
      if (prepared.bb.lower.length) {
        bbLowerRef.current?.update(
          prepared.bb.lower[prepared.bb.lower.length - 1],
        );
      }
      if (prepared.emaFastData.length) {
        emaFastRef.current?.update(
          prepared.emaFastData[prepared.emaFastData.length - 1],
        );
      }
      if (prepared.emaSlowData.length) {
        emaSlowRef.current?.update(
          prepared.emaSlowData[prepared.emaSlowData.length - 1],
        );
      }
      if (prepared.vwapData.length) {
        vwapSeriesRef.current?.update(
          prepared.vwapData[prepared.vwapData.length - 1],
        );
      }
      if (prepared.supertrendData.length) {
        supertrendRef.current?.update(
          prepared.supertrendData[prepared.supertrendData.length - 1],
        );
      }
    } else {
      if (desiredKind === "Area") {
        (series as ISeriesApi<"Area">).setData(prepared.lineData);
      } else if (desiredKind === "Baseline") {
        const basePrice =
          focusRange?.open ??
          anchorOpenPrice ??
          prepared.rawBars[prepared.rawBars.length - 1]?.open;
        if (basePrice && Number.isFinite(basePrice)) {
          (series as ISeriesApi<"Baseline">).applyOptions({
            baseValue: { type: "price", price: basePrice },
          });
        }
        (series as ISeriesApi<"Baseline">).setData(prepared.lineData);
      } else if (desiredKind === "Bar") {
        (series as ISeriesApi<"Bar">).setData(prepared.candleData);
      } else {
        (series as ISeriesApi<"Candlestick">).setData(prepared.candleData);
      }
      volumeSeriesRef.current?.setData(prepared.volumeData);
      bbUpperRef.current?.setData(prepared.bb.upper);
      bbBasisRef.current?.setData(prepared.bb.basis);
      bbLowerRef.current?.setData(prepared.bb.lower);
      emaFastRef.current?.setData(prepared.emaFastData);
      emaSlowRef.current?.setData(prepared.emaSlowData);
      vwapSeriesRef.current?.setData(prepared.vwapData);
      supertrendRef.current?.setData(prepared.supertrendData);
    }

    seriesSyncRef.current = {
      key: seriesKey,
      firstTime: firstT0,
      lastTime: lastT0,
      len: mainData.length,
      indSig,
    };

    // Combined markers: 10m Round Outcomes (aboveBar) + User rounds (belowBar)
    const visibleTimes = mainData.map((d) => Number(d.time));
    const stepSec =
      tab === "Candles" && candleMode === "rounds"
        ? 600
        : INTERVAL_SECONDS[interval];
    const mappedMarkers: SeriesMarker<Time>[] = [];

    if (visibleTimes.length > 0 && candleMode !== "renko") {
      const firstT = visibleTimes[0];
      const lastT = visibleTimes[visibleTimes.length - 1];

      if (
        showOutcomes &&
        interval !== "1h" &&
        interval !== "1d" &&
        roundOutcomes.length > 0
      ) {
        const seenOutcomeBars = new Set<number>();
        for (const r of roundOutcomes) {
          if (r.startSec < firstT - 600 || r.startSec > lastT + 600) continue;
          const barTime = findBarTime(
            visibleTimes,
            r.startSec,
            Math.max(stepSec, 300),
          );
          if (barTime === null || seenOutcomeBars.has(barTime)) continue;
          seenOutcomeBars.add(barTime);
          const isFocused = Boolean(
            focusRange && focusRange.startSec === r.startSec,
          );
          mappedMarkers.push({
            time: barTime as UTCTimestamp,
            position: "aboveBar",
            color: isFocused
              ? readChartTheme().strong
              : (RANGE_SPECTRUM_COLORS[r.range] ?? "#6F7889"),
            shape: isFocused ? "arrowDown" : "circle",
            text: isFocused
              ? `${r.letter} (${r.moveBps >= 0 ? "+" : ""}${(r.moveBps / 100).toFixed(2)}%)`
              : r.letter,
            size: isFocused ? 1 : 0.7,
          });
        }
      } else if (focusRange) {
        const barTime = findBarTime(
          visibleTimes,
          focusRange.startSec,
          Math.max(stepSec, 600),
        );
        if (barTime !== null) {
          mappedMarkers.push({
            time: barTime as UTCTimestamp,
            position: "aboveBar",
            color:
              RANGE_SPECTRUM_COLORS[focusRange.range] ??
              readChartTheme().strong,
            shape: "arrowDown",
            text: `${focusRange.letter} (${focusRange.moveBps >= 0 ? "+" : ""}${(focusRange.moveBps / 100).toFixed(2)}%)`,
            size: 1,
          });
        }
      }

      // User positions now render in coordinate-synced Perp-Order-Style `.rmc-pos-layer`
    }

    mappedMarkers.sort((a, b) => Number(a.time) - Number(b.time));
    try {
      if (!markersPluginRef.current) {
        markersPluginRef.current = createSeriesMarkers(series, mappedMarkers);
      } else {
        markersPluginRef.current.setMarkers(mappedMarkers);
      }
    } catch {}

    const fitKey = `${tab}:${candleMode}:${interval}`;
    const count = mainData.length;
    const upgradedFromPartial =
      fitKeyRef.current === fitKey &&
      ((fitBarCountRef.current <= 2 && count > 2) ||
        (fitBarCountRef.current < 80 && count >= 100));
    if ((fitKeyRef.current !== fitKey || upgradedFromPartial) && count > 0) {
      fitKeyRef.current = fitKey;
      fitBarCountRef.current = count;
      if (!focusRange) {
        const ts = chart.timeScale();
        if (count < 10) {
          ts.applyOptions({ barSpacing: 8, rightOffset: 6 });
          ts.scrollToRealTime();
        } else if (count > 140) {
          ts.setVisibleLogicalRange({ from: count - 120, to: count + 6 });
        } else {
          ts.fitContent();
        }
      }
    }
    scheduleOverlaySync.current();
  }, [
    prepared,
    tab,
    candleMode,
    interval,
    anchorOpenPrice,
    showOutcomes,
    showEmaCross,
    showBollinger,
    showVwap,
    showSupertrend,
    roundOutcomes,
    focusRange,
    userMarkers,
  ]);

  // Dedicated price-lines effect (zero flicker on 2s ticks)
  useEffect(() => {
    const series = seriesRef.current;
    if (!series) return;
    for (const line of priceLinesRef.current) {
      try {
        series.removePriceLine(line);
      } catch {}
    }
    priceLinesRef.current = [];

    const lineAnchor = focusRange ? focusRange.open : anchorOpenPrice;
    const activeHi =
      typeof highlightRange === "number" &&
      highlightRange >= 0 &&
      highlightRange <= 4
        ? highlightRange
        : null;

    if (
      (showRangeLines || focusRange || activeHi !== null) &&
      lineAnchor &&
      interval !== "1d"
    ) {
      const innerRel = rangeInnerBps / 10_000;
      const outerRel = rangeOuterBps / 10_000;
      const innerLbl = (rangeInnerBps / 100).toFixed(2);
      const outerLbl = (rangeOuterBps / 100).toFixed(2);
      const hiColor =
        activeHi !== null ? RANGE_SPECTRUM_COLORS[activeHi] : null;
      const hiLetter = activeHi !== null ? RANGE_LETTERS[activeHi] : null;
      const isHiLine = (
        edge: "posOuter" | "posInner" | "negInner" | "negOuter",
      ) =>
        activeHi !== null &&
        ((activeHi === 0 && edge === "negOuter") ||
          (activeHi === 1 && (edge === "negOuter" || edge === "negInner")) ||
          (activeHi === 2 && (edge === "negInner" || edge === "posInner")) ||
          (activeHi === 3 && (edge === "posInner" || edge === "posOuter")) ||
          (activeHi === 4 && edge === "posOuter"));

      const specs: Array<{
        price: number;
        color: string;
        style: LineStyle;
        title: string;
        axis: boolean;
        width: 1 | 2;
      }> = [
        {
          price: lineAnchor,
          color: focusRange
            ? (RANGE_SPECTRUM_COLORS[focusRange.range] ??
              readChartTheme().strong)
            : activeHi !== null
              ? "rgba(139, 149, 168, 0.36)"
              : "rgba(139, 149, 168, 0.72)",
          style: LineStyle.Dashed,
          title: focusRange ? `Round ${focusRange.letter} Open` : "Open",
          axis: true,
          width: 1,
        },
        {
          price: lineAnchor * (1 + innerRel),
          color: isHiLine("posInner")
            ? hiColor!
            : activeHi !== null
              ? "rgba(47, 184, 140, 0.22)"
              : "rgba(47, 184, 140, 0.52)",
          style: isHiLine("posInner") ? LineStyle.Solid : LineStyle.Dotted,
          title: isHiLine("posInner")
            ? `${hiLetter} +${innerLbl}%`
            : `+${innerLbl}%`,
          axis: isHiLine("posInner"),
          width: isHiLine("posInner") ? 2 : 1,
        },
        {
          price: lineAnchor * (1 - innerRel),
          color: isHiLine("negInner")
            ? hiColor!
            : activeHi !== null
              ? "rgba(217, 132, 102, 0.22)"
              : "rgba(217, 132, 102, 0.52)",
          style: isHiLine("negInner") ? LineStyle.Solid : LineStyle.Dotted,
          title: isHiLine("negInner")
            ? `${hiLetter} −${innerLbl}%`
            : `−${innerLbl}%`,
          axis: isHiLine("negInner"),
          width: isHiLine("negInner") ? 2 : 1,
        },
        {
          price: lineAnchor * (1 + outerRel),
          color: isHiLine("posOuter")
            ? hiColor!
            : activeHi !== null
              ? "rgba(51, 169, 184, 0.20)"
              : "rgba(51, 169, 184, 0.48)",
          style: isHiLine("posOuter") ? LineStyle.Solid : LineStyle.Dotted,
          title: isHiLine("posOuter")
            ? `${hiLetter} +${outerLbl}%`
            : `+${outerLbl}%`,
          axis: isHiLine("posOuter"),
          width: isHiLine("posOuter") ? 2 : 1,
        },
        {
          price: lineAnchor * (1 - outerRel),
          color: isHiLine("negOuter")
            ? hiColor!
            : activeHi !== null
              ? "rgba(224, 86, 111, 0.20)"
              : "rgba(224, 86, 111, 0.48)",
          style: isHiLine("negOuter") ? LineStyle.Solid : LineStyle.Dotted,
          title: isHiLine("negOuter")
            ? `${hiLetter} −${outerLbl}%`
            : `−${outerLbl}%`,
          axis: isHiLine("negOuter"),
          width: isHiLine("negOuter") ? 2 : 1,
        },
      ];

      if (focusRange?.close && Number.isFinite(focusRange.close)) {
        specs.push({
          price: focusRange.close,
          color: RANGE_SPECTRUM_COLORS[focusRange.range] ?? "#2FB88C",
          style: LineStyle.Solid,
          title: `#${focusRange.roundSlot} ${focusRange.letter}`,
          axis: true,
          width: 2,
        });
      }

      for (const spec of specs) {
        priceLinesRef.current.push(
          series.createPriceLine({
            price: spec.price,
            color: spec.color,
            lineWidth: spec.width,
            lineStyle: spec.style,
            axisLabelVisible: spec.axis,
            title: spec.title,
          }),
        );
      }
    }

    if (
      showAtr10m &&
      lineAnchor &&
      typeof avgMoveBps10m === "number" &&
      avgMoveBps10m > 0 &&
      interval !== "1d"
    ) {
      const rel = avgMoveBps10m / 10_000;
      const pctStr = (avgMoveBps10m / 100).toFixed(2);
      priceLinesRef.current.push(
        series.createPriceLine({
          price: lineAnchor * (1 + rel),
          color: "rgba(245, 183, 79, 0.65)",
          lineWidth: 1,
          lineStyle: LineStyle.LargeDashed,
          axisLabelVisible: false,
          title: `+Avg ${pctStr}%`,
        }),
        series.createPriceLine({
          price: lineAnchor * (1 - rel),
          color: "rgba(245, 183, 79, 0.65)",
          lineWidth: 1,
          lineStyle: LineStyle.LargeDashed,
          axisLabelVisible: false,
          title: `−Avg ${pctStr}%`,
        }),
      );
    }

    // Stage 2: Previous Round High / Low / Open (PRH / PRL / PRO)
    if (showPrevRoundHL && interval !== "1d" && prepared.rawBars.length >= 2) {
      const latestSec = prepared.rawBars[prepared.rawBars.length - 1].time;
      const prevStart = Math.floor(latestSec / 600) * 600 - 600;
      const prevEnd = prevStart + 600;
      const prevBars = prepared.rawBars.filter(
        (b) => b.time >= prevStart && b.time < prevEnd,
      );
      if (prevBars.length > 0) {
        const prOpen = prevBars[0].open;
        let prHigh = prevBars[0].high;
        let prLow = prevBars[0].low;
        for (const b of prevBars) {
          if (b.high > prHigh) prHigh = b.high;
          if (b.low < prLow) prLow = b.low;
        }
        priceLinesRef.current.push(
          series.createPriceLine({
            price: prHigh,
            color: "rgba(47, 184, 140, 0.58)",
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: "PRH",
          }),
          series.createPriceLine({
            price: prLow,
            color: "rgba(224, 86, 111, 0.58)",
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: "PRL",
          }),
          series.createPriceLine({
            price: prOpen,
            color: "rgba(139, 149, 168, 0.50)",
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: false,
            title: "PRO",
          }),
        );
      }
    }

    // Stage 2: User-placed Horizontal Price Alert Lines
    for (const al of drawings.alerts) {
      priceLinesRef.current.push(
        series.createPriceLine({
          price: al.price,
          color: al.triggered ? "rgba(139, 149, 168, 0.55)" : "#D4A24C",
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: al.triggered
            ? "Alert ✓"
            : al.direction === "below"
              ? "Alert ↓"
              : "Alert ↑",
        }),
      );
    }
  }, [
    tab,
    candleMode,
    interval,
    anchorOpenPrice,
    rangeInnerBps,
    rangeOuterBps,
    showRangeLines,
    showAtr10m,
    showPrevRoundHL,
    avgMoveBps10m,
    focusRange,
    highlightRange,
    prepared.rawBars,
    drawings.alerts,
  ]);

  // Reset chart view (zoom, pan, vertical auto-scale) without wiping style/indicators
  useEffect(() => {
    const chart = chartRef.current;
    if (!chart || resetSeq === lastResetRef.current) return;
    lastResetRef.current = resetSeq;
    try {
      chart.priceScale("right").applyOptions({ autoScale: true });
      const count =
        tab === "Line" || tab === "Baseline"
          ? prepared.lineData.length
          : prepared.candleData.length;
      if (count > 140) {
        chart
          .timeScale()
          .setVisibleLogicalRange({ from: count - 120, to: count + 6 });
      } else if (count >= 10) {
        chart.timeScale().fitContent();
      } else {
        chart.timeScale().applyOptions({ barSpacing: 8, rightOffset: 6 });
      }
      chart.timeScale().scrollToRealTime();
    } catch {}
  }, [resetSeq, tab, prepared.lineData.length, prepared.candleData.length]);

  // Pan & zoom chart smoothly to a focused 10m round
  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    const focusKey = focusRange ? focusRange.startSec : null;
    if (lastFocusRef.current === focusKey) return;
    lastFocusRef.current = focusKey;
    if (!focusRange) {
      try {
        chart.timeScale().scrollToRealTime();
      } catch {}
      return;
    }
    const stepSec =
      tab === "Candles" && candleMode === "rounds"
        ? 600
        : INTERVAL_SECONDS[interval];
    const pad = Math.max(stepSec * 12, 1800);
    const data =
      tab === "Line" || tab === "Baseline"
        ? prepared.lineData
        : prepared.candleData;
    if (!data.length) return;
    const minT = Number(data[0].time);
    const maxT = Number(data[data.length - 1].time);
    const from = Math.max(minT, focusRange.startSec - pad);
    const to = Math.min(maxT + stepSec * 4, focusRange.endSec + pad);
    if (to > from) {
      try {
        chart.timeScale().setVisibleRange({
          from: from as UTCTimestamp,
          to: to as UTCTimestamp,
        });
      } catch {}
    }
  }, [
    focusRange,
    interval,
    tab,
    candleMode,
    prepared.candleData,
    prepared.lineData,
  ]);

  const effectiveStepSec =
    tab === "Candles" && candleMode === "rounds"
      ? 600
      : INTERVAL_SECONDS[interval];
  const countdownTag =
    tab === "Candles" && candleMode === "rounds"
      ? "10m"
      : candleMode === "renko"
        ? "0.05%"
        : interval.toUpperCase();

  const lastBarSec = prepared.rawBars.length
    ? prepared.rawBars[prepared.rawBars.length - 1].time
    : Math.floor(Date.now() / 1000);
  const currentPrice = prepared.rawBars.length
    ? prepared.rawBars[prepared.rawBars.length - 1].close
    : null;

  // Trigger any crossed user horizontal price alert lines
  useEffect(() => {
    if (currentPrice === null || !Number.isFinite(currentPrice)) return;
    const crossed = drawings.alerts.filter(
      (al) =>
        !al.triggered &&
        ((al.direction === "above" && currentPrice >= al.price) ||
          (al.direction === "below" && currentPrice <= al.price)),
    );
    if (crossed.length === 0) return;
    const crossedIds = new Set(crossed.map((c) => c.id));
    const next: ChartDrawingsState = {
      ...drawings,
      alerts: drawings.alerts.map((al) =>
        crossedIds.has(al.id) ? { ...al, triggered: true } : al,
      ),
    };
    onChangeDrawings(next);
    saveChartDrawings(walletOwner, next);
    for (const al of crossed) {
      onPriceAlertTriggered?.({ price: al.price, direction: al.direction });
    }
  }, [
    currentPrice,
    drawings,
    walletOwner,
    onChangeDrawings,
    onPriceAlertTriggered,
  ]);

  const outcomeByStart = useMemo(() => {
    const map = new Map<number, TenMinOutcome>();
    for (const oc of roundOutcomes) map.set(oc.startSec, oc);
    return map;
  }, [roundOutcomes]);

  const rangeProbs = useMemo(() => {
    if (!showRangeProb) return null;
    const remSec = 600 - (Math.floor(Date.now() / 1000) % 600);
    return computeRangeProbabilities({
      openPrice: anchorOpenPrice,
      currentPrice,
      remainingSec: remSec,
      bars: prepared.rawBars,
      innerBps: rangeInnerBps,
      outerBps: rangeOuterBps,
    });
  }, [
    showRangeProb,
    anchorOpenPrice,
    currentPrice,
    prepared.rawBars,
    rangeInnerBps,
    rangeOuterBps,
  ]);

  const subpaneCount = (showRsi14 ? 1 : 0) + (showMacd ? 1 : 0);

  useEffect(() => {
    scheduleOverlaySync.current();
  }, [
    userMarkers,
    anchorOpenPrice,
    focusRange,
    showRsi14,
    showMacd,
    interval,
    tab,
    candleMode,
    allocationWeights,
    showPreviewBands,
    chartHeightPx,
    drawings.trendlines,
  ]);

  const activeInspectSlot = pinnedSlot ?? hoveredTagSlot ?? crosshairSlot;

  const overlayModel = useMemo(() => {
    const chart = chartRef.current;
    const series = seriesRef.current;
    const host = hostRef.current;
    const hasPreview = Boolean(
      showPreviewBands &&
      interval !== "1h" &&
      interval !== "1d" &&
      Array.isArray(allocationWeights) &&
      allocationWeights.length === 5,
    );
    const hasDrawings =
      drawings.trendlines.length > 0 ||
      drawings.alerts.length > 0 ||
      Boolean(rulerState) ||
      Boolean(trendDraft);
    if (
      !chart ||
      !series ||
      !host ||
      (!userMarkers.length && !hasPreview && !hasDrawings) ||
      !prepared.rawBars.length
    ) {
      return {
        plotW: 0,
        plotH: 0,
        priceScaleW: 66,
        liveTag: null as null | {
          marker: UserChartMarker;
          x1: number | null;
          x2: number | null;
          yOpen: number;
          openPrice: number;
          liveRange: number | null;
          liveMoveBps: number | null;
          inRange: boolean | null;
          rangesLabel: string;
        },
        settledBadges: [] as Array<{
          marker: UserChartMarker;
          x1: number;
          x2: number;
          y: number;
          compact: boolean;
          tone: "win" | "claim" | "miss";
        }>,
        queuedRail: [] as UserChartMarker[],
        extraQueued: 0,
        bands: [] as Array<{
          key: string;
          x: number;
          w: number;
          y: number;
          h: number;
          color: string;
          opacity: number;
          stroke?: string;
        }>,
        previewBands: [] as Array<{
          key: string;
          x: number;
          w: number;
          y: number;
          h: number;
          color: string;
          opacity: number;
          letter: string;
          pctLabel: string;
        }>,
        entryLines: [] as Array<{
          key: string;
          x1: number;
          x2: number | null;
          color: string;
          strong: boolean;
        }>,
        trendlineSegments: [] as Array<{
          id: string;
          x1: number;
          y1: number;
          x2: number;
          y2: number;
          p1: number;
          p2: number;
          t1: number;
          t2: number;
        }>,
        alertTags: [] as Array<{
          id: string;
          price: number;
          direction: "above" | "below";
          triggered: boolean;
          y: number;
        }>,
      };
    }

    const hostW = host.clientWidth || 640;
    const hostH = host.clientHeight || 310;
    let priceScaleW = 66;
    try {
      const w = chart.priceScale("right").width();
      if (Number.isFinite(w) && w > 24 && w < 140) priceScaleW = Math.round(w);
    } catch {}
    const plotW = Math.max(80, hostW - priceScaleW);
    const mainRatio = subpaneCount === 2 ? 0.56 : subpaneCount === 1 ? 0.72 : 1;
    const plotH = Math.max(80, Math.round(hostH * mainRatio) - 28);
    const mainData =
      tab === "Line" || tab === "Baseline"
        ? prepared.lineData
        : prepared.candleData;
    const visibleTimes = mainData.map((d) => Number(d.time));
    const stepSec = effectiveStepSec;
    const ts = chart.timeScale();
    const lastVisibleT = visibleTimes.length
      ? visibleTimes[visibleTimes.length - 1]
      : lastBarSec;
    const lastVisibleX = visibleTimes.length
      ? ts.timeToCoordinate(lastVisibleT as UTCTimestamp)
      : null;
    const prevVisibleT =
      visibleTimes.length >= 2 ? visibleTimes[visibleTimes.length - 2] : null;
    const prevVisibleX =
      prevVisibleT !== null
        ? ts.timeToCoordinate(prevVisibleT as UTCTimestamp)
        : null;
    const pxPerSec =
      lastVisibleX !== null &&
      prevVisibleX !== null &&
      lastVisibleT > (prevVisibleT ?? 0)
        ? (Number(lastVisibleX) - Number(prevVisibleX)) /
          (lastVisibleT - (prevVisibleT as number))
        : 8 / Math.max(10, stepSec);

    const projectTime = (sec: number): number | null => {
      try {
        const exact = ts.timeToCoordinate(sec as UTCTimestamp);
        if (exact !== null && Number.isFinite(Number(exact))) {
          return Number(exact);
        }
      } catch {}
      if (!visibleTimes.length) return null;
      if (sec > lastVisibleT && lastVisibleX !== null) {
        return Number(lastVisibleX) + (sec - lastVisibleT) * pxPerSec;
      }
      const snapped = findBarTime(visibleTimes, sec, Math.max(stepSec, 600));
      if (snapped !== null) {
        try {
          const coord = ts.timeToCoordinate(snapped as UTCTimestamp);
          if (coord !== null && Number.isFinite(Number(coord))) {
            return Number(coord) + (sec - snapped) * pxPerSec;
          }
        } catch {}
      }
      return null;
    };

    const projectPrice = (p: number): number | null => {
      try {
        const y = series.priceToCoordinate(p);
        return y !== null && Number.isFinite(Number(y)) ? Number(y) : null;
      } catch {
        return null;
      }
    };

    const resolveRoundPrices = (m: UserChartMarker) => {
      const oc = outcomeByStart.get(m.time);
      const isLive =
        m.kind === "live" ||
        (m.kind === "active" &&
          m.time <= lastBarSec &&
          m.time + 600 > lastBarSec);
      const barAtStart = prepared.rawBars.find(
        (b) => b.time >= m.time && b.time < m.time + 600,
      );
      const openP =
        m.openPrice ??
        (isLive ? anchorOpenPrice : null) ??
        oc?.open ??
        barAtStart?.open ??
        null;
      const closeP =
        m.closePrice ?? (isLive ? currentPrice : null) ?? oc?.close ?? null;
      const inBps = m.innerBps ?? rangeInnerBps;
      const outBps = m.outerBps ?? rangeOuterBps;
      const moveBps =
        openP && closeP && openP > 0
          ? Math.round(((closeP - openP) / openP) * 10_000)
          : (oc?.moveBps ?? null);
      const winRange =
        m.winningRange ??
        (moveBps !== null
          ? classifyMoveBps(moveBps, inBps, outBps)
          : (oc?.range ?? null));
      let minLow = barAtStart?.low ?? openP ?? null;
      for (const b of prepared.rawBars) {
        if (b.time >= m.time && b.time < m.time + 600) {
          if (minLow === null || b.low < minLow) minLow = b.low;
        }
      }
      return {
        openP,
        closeP,
        inBps,
        outBps,
        moveBps,
        winRange,
        minLow,
        isLive,
      };
    };

    const bands: Array<{
      key: string;
      x: number;
      w: number;
      y: number;
      h: number;
      color: string;
      opacity: number;
      stroke?: string;
    }> = [];
    const entryLines: Array<{
      key: string;
      x1: number;
      x2: number | null;
      color: string;
      strong: boolean;
    }> = [];

    const addBandsFor = (m: UserChartMarker, highlighted: boolean) => {
      const rp = resolveRoundPrices(m);
      if (!rp.openP || interval === "1d") return;
      const rawX1 = projectTime(m.time);
      const rawX2 = projectTime(m.time + 600);
      if (rawX1 === null && rawX2 === null) return;
      const x1 = rawX1 ?? rawX2! - 600 * pxPerSec;
      const x2 = rawX2 ?? x1 + 600 * pxPerSec;
      const bx1 = Math.max(0, Math.min(plotW, x1));
      const bx2 = Math.max(0, Math.min(plotW, Math.max(x2, x1 + 6)));
      const bw = bx2 - bx1;
      if (bw < 2) return;

      const isWide =
        !m.ranges || m.ranges.length === 0 || m.ranges.length === 5;
      const lineColor = rp.isLive
        ? rp.winRange !== null && m.ranges?.includes(rp.winRange)
          ? "#2FB88C"
          : "#D4A24C"
        : m.hasUnclaimed
          ? "#E5476A"
          : m.exactHit
            ? "#2FB88C"
            : "#8A93A5";
      if (x1 >= 0 && x1 <= plotW) {
        entryLines.push({
          key: `el-${m.roundSlot}`,
          x1,
          x2: x2 <= plotW ? x2 : null,
          color: lineColor,
          strong: highlighted || rp.isLive,
        });
      }

      const inRel = rp.inBps / 10_000;
      const outRel = rp.outBps / 10_000;
      const yTop = 28;
      const yBot = plotH;
      const clampY = (val: number | null, fb: number) =>
        val === null ? fb : Math.max(yTop, Math.min(yBot, val));
      const yPosOut = clampY(projectPrice(rp.openP * (1 + outRel)), yTop);
      const yPosIn = clampY(projectPrice(rp.openP * (1 + inRel)), yTop);
      const yNegIn = clampY(projectPrice(rp.openP * (1 - inRel)), yBot);
      const yNegOut = clampY(projectPrice(rp.openP * (1 - outRel)), yBot);

      const rangeInterval = (r: number): [number, number] => {
        if (r === 4) return [yTop, yPosOut];
        if (r === 3) return [yPosOut, yPosIn];
        if (r === 2) return [yPosIn, yNegIn];
        if (r === 1) return [yNegIn, yNegOut];
        return [yNegOut, yBot];
      };

      if (isWide) {
        bands.push({
          key: `win-${m.roundSlot}`,
          x: bx1,
          w: bw,
          y: yTop,
          h: Math.max(0, yBot - yTop),
          color: "#8B95A8",
          opacity: highlighted ? 0.09 : 0.045,
        });
        if (rp.winRange !== null) {
          const [ry1, ry2] = rangeInterval(rp.winRange);
          if (ry2 - ry1 >= 2) {
            bands.push({
              key: `wide-hit-${m.roundSlot}`,
              x: bx1,
              w: bw,
              y: ry1,
              h: ry2 - ry1,
              color: RANGE_SPECTRUM_COLORS[rp.winRange] ?? "#2FB88C",
              opacity: highlighted ? 0.16 : 0.09,
            });
          }
        }
      } else {
        for (const r of m.ranges!) {
          const [ry1, ry2] = rangeInterval(r);
          if (ry2 - ry1 < 2) continue;
          const c = RANGE_SPECTRUM_COLORS[r] ?? "#2FB88C";
          bands.push({
            key: `rng-${m.roundSlot}-${r}`,
            x: bx1,
            w: bw,
            y: ry1,
            h: ry2 - ry1,
            color: c,
            opacity: highlighted ? 0.17 : 0.1,
            stroke: c,
          });
        }
      }
    };

    let liveTag: {
      marker: UserChartMarker;
      x1: number | null;
      x2: number | null;
      yOpen: number;
      openPrice: number;
      liveRange: number | null;
      liveMoveBps: number | null;
      inRange: boolean | null;
      rangesLabel: string;
    } | null = null;
    const queuedAll: UserChartMarker[] = [];
    const settledRaw: Array<{
      marker: UserChartMarker;
      x1: number;
      x2: number;
      y: number;
      tone: "win" | "claim" | "miss";
    }> = [];

    for (const m of userMarkers) {
      if (!Number.isFinite(m.time)) continue;
      const isLive =
        m.kind === "live" ||
        (m.kind === "active" &&
          m.time <= lastBarSec &&
          m.time + 600 > lastBarSec);
      const isQueuedOrPlanned =
        m.kind === "queued" ||
        m.kind === "planned" ||
        (m.kind === "active" && m.time > lastBarSec);
      if (isLive) {
        const rp = resolveRoundPrices(m);
        if (rp.openP) {
          const yRaw = projectPrice(rp.openP);
          const yOpen =
            yRaw !== null
              ? Math.max(36, Math.min(plotH - 52, yRaw))
              : Math.round(plotH * 0.42);
          const x1 = projectTime(m.time);
          const x2 = projectTime(m.time + 600);
          const inRange =
            rp.winRange !== null && m.ranges && m.ranges.length > 0
              ? m.ranges.includes(rp.winRange)
              : null;
          liveTag = {
            marker: m,
            x1,
            x2,
            yOpen,
            openPrice: rp.openP,
            liveRange: rp.winRange,
            liveMoveBps: rp.moveBps,
            inRange,
            rangesLabel: formatRangesShort(m.ranges),
          };
          addBandsFor(m, activeInspectSlot === m.roundSlot);
        }
      } else if (isQueuedOrPlanned) {
        queuedAll.push(m);
      } else {
        const x1 = projectTime(m.time);
        if (x1 === null || x1 < -20 || x1 > plotW + 10) continue;
        const x2 = projectTime(m.time + 600) ?? x1 + 600 * pxPerSec;
        const rp = resolveRoundPrices(m);
        const yLow = rp.minLow !== null ? projectPrice(rp.minLow) : null;
        const y =
          yLow !== null
            ? Math.max(38, Math.min(plotH - 32, yLow + 10))
            : plotH - 38;
        const tone: "win" | "claim" | "miss" = m.hasUnclaimed
          ? "claim"
          : m.exactHit
            ? "win"
            : "miss";
        settledRaw.push({ marker: m, x1, x2, y, tone });
        if (activeInspectSlot === m.roundSlot) {
          addBandsFor(m, true);
        }
      }
    }

    const orderedSettled = [...settledRaw].sort((a, b) => a.x1 - b.x1);
    const hasTightPair = orderedSettled.some(
      (it, i) => i > 0 && Math.abs(it.x1 - orderedSettled[i - 1].x1) < 76,
    );
    const compactBadges = plotW < 460 || settledRaw.length > 6 || hasTightPair;
    const minGap = compactBadges ? 44 : 74;
    const settledBadges: Array<{
      marker: UserChartMarker;
      x1: number;
      x2: number;
      y: number;
      compact: boolean;
      tone: "win" | "claim" | "miss";
    }> = [];
    for (const item of orderedSettled) {
      const clampedX = Math.max(
        24,
        Math.min(plotW - (compactBadges ? 26 : 42), item.x1),
      );
      const isInspected = activeInspectSlot === item.marker.roundSlot;
      const prev = settledBadges[settledBadges.length - 1];
      if (prev && Math.abs(clampedX - prev.x1) < minGap) {
        if (
          Math.abs(clampedX - prev.x1) >= 22 &&
          Math.abs(item.y - prev.y) < 22
        ) {
          const staggeredY =
            prev.y > 64 ? prev.y - 23 : Math.min(plotH - 32, prev.y + 23);
          settledBadges.push({
            ...item,
            x1: clampedX,
            y: staggeredY,
            compact: compactBadges,
          });
          continue;
        }
        const prevPri =
          (activeInspectSlot === prev.marker.roundSlot ? 3 : 0) +
          (prev.tone === "claim" ? 2 : prev.tone === "win" ? 1 : 0);
        const curPri =
          (isInspected ? 3 : 0) +
          (item.tone === "claim" ? 2 : item.tone === "win" ? 1 : 0);
        if (curPri >= prevPri) {
          settledBadges[settledBadges.length - 1] = {
            ...item,
            x1: clampedX,
            compact: compactBadges,
          };
        }
        continue;
      }
      settledBadges.push({ ...item, x1: clampedX, compact: compactBadges });
    }

    const previewBands: Array<{
      key: string;
      x: number;
      w: number;
      y: number;
      h: number;
      color: string;
      opacity: number;
      letter: string;
      pctLabel: string;
    }> = [];
    if (hasPreview && allocationWeights) {
      const refP = currentPrice ?? anchorOpenPrice;
      if (refP && refP > 0) {
        const inRel = rangeInnerBps / 10_000;
        const outRel = rangeOuterBps / 10_000;
        const capRel = Math.max(outRel * 2.4, 0.0045);
        const yTop = 28;
        const yBot = plotH;
        const clampY = (val: number | null, fb: number) =>
          val === null ? fb : Math.max(yTop, Math.min(yBot, val));
        const yCapTop = clampY(projectPrice(refP * (1 + capRel)), yTop);
        const yPosOut = clampY(projectPrice(refP * (1 + outRel)), yCapTop);
        const yPosIn = clampY(projectPrice(refP * (1 + inRel)), yCapTop);
        const yNegIn = clampY(projectPrice(refP * (1 - inRel)), yBot);
        const yNegOut = clampY(projectPrice(refP * (1 - outRel)), yBot);
        const yCapBot = clampY(projectPrice(refP * (1 - capRel)), yBot);
        const segs: [number, number][] = [
          [yNegOut, yCapBot],
          [yNegIn, yNegOut],
          [yPosIn, yNegIn],
          [yPosOut, yPosIn],
          [yCapTop, yPosOut],
        ];
        const stripW = plotW < 420 ? 34 : 46;
        const stripX = Math.max(0, plotW - stripW);
        for (let r = 0; r < 5; r++) {
          const wBps = Number(allocationWeights[r] ?? 0);
          if (!Number.isFinite(wBps) || wBps <= 0) continue;
          const [ry1, ry2] = segs[r];
          const rh = ry2 - ry1;
          if (rh < 3) continue;
          const pct = Math.round(wBps / 100);
          const isHl = highlightRange === r;
          previewBands.push({
            key: `prev-${r}`,
            x: stripX,
            w: stripW,
            y: ry1,
            h: rh,
            color: RANGE_SPECTRUM_COLORS[r] ?? "#2FB88C",
            opacity: isHl
              ? 0.28
              : Math.min(0.24, 0.08 + (wBps / 10_000) * 0.22),
            letter: RANGE_LETTERS[r],
            pctLabel: `${pct}%`,
          });
        }
      }
    }

    const trendlineSegments: Array<{
      id: string;
      x1: number;
      y1: number;
      x2: number;
      y2: number;
      p1: number;
      p2: number;
      t1: number;
      t2: number;
    }> = [];
    for (const tl of drawings.trendlines) {
      const x1 = projectTime(tl.t1);
      const y1 = projectPrice(tl.p1);
      const x2 = projectTime(tl.t2);
      const y2 = projectPrice(tl.p2);
      if (x1 !== null && y1 !== null && x2 !== null && y2 !== null) {
        trendlineSegments.push({
          id: tl.id,
          x1,
          y1,
          x2,
          y2,
          p1: tl.p1,
          p2: tl.p2,
          t1: tl.t1,
          t2: tl.t2,
        });
      }
    }

    const alertTags: Array<{
      id: string;
      price: number;
      direction: "above" | "below";
      triggered: boolean;
      y: number;
    }> = [];
    for (const al of drawings.alerts) {
      const y = projectPrice(al.price);
      if (y !== null && y >= 16 && y <= plotH - 12) {
        alertTags.push({
          id: al.id,
          price: al.price,
          direction: al.direction,
          triggered: al.triggered,
          y,
        });
      }
    }

    const sortedQueued = queuedAll.sort((a, b) => a.time - b.time);
    return {
      plotW,
      plotH,
      priceScaleW,
      liveTag,
      settledBadges,
      queuedRail: sortedQueued.slice(0, 2),
      extraQueued: Math.max(0, sortedQueued.length - 2),
      bands,
      previewBands,
      entryLines,
      trendlineSegments,
      alertTags,
    };
  }, [
    overlayTick,
    userMarkers,
    prepared.rawBars,
    prepared.candleData,
    prepared.lineData,
    anchorOpenPrice,
    currentPrice,
    rangeInnerBps,
    rangeOuterBps,
    outcomeByStart,
    effectiveStepSec,
    interval,
    tab,
    subpaneCount,
    lastBarSec,
    activeInspectSlot,
    allocationWeights,
    showPreviewBands,
    highlightRange,
    chartHeightPx,
    drawings.trendlines,
    drawings.alerts,
    rulerState,
    trendDraft,
  ]);

  const inspectedMarker = useMemo(
    () =>
      activeInspectSlot !== null
        ? (userMarkers.find((m) => m.roundSlot === activeInspectSlot) ?? null)
        : null,
    [activeInspectSlot, userMarkers],
  );

  const inspectedDetails = useMemo(() => {
    if (!inspectedMarker) return null;
    const oc = outcomeByStart.get(inspectedMarker.time);
    const isLive =
      inspectedMarker.kind === "live" ||
      (inspectedMarker.kind === "active" &&
        inspectedMarker.time <= lastBarSec &&
        inspectedMarker.time + 600 > lastBarSec);
    const isQueued =
      inspectedMarker.kind === "queued" ||
      (inspectedMarker.kind === "active" && inspectedMarker.time > lastBarSec);
    const isPlanned = inspectedMarker.kind === "planned";
    const barAtStart = prepared.rawBars.find(
      (b) =>
        b.time >= inspectedMarker.time && b.time < inspectedMarker.time + 600,
    );
    const openP =
      inspectedMarker.openPrice ??
      (isLive ? anchorOpenPrice : null) ??
      oc?.open ??
      barAtStart?.open ??
      null;
    const closeP =
      inspectedMarker.closePrice ??
      (isLive ? currentPrice : null) ??
      oc?.close ??
      null;
    const inBps = inspectedMarker.innerBps ?? rangeInnerBps;
    const outBps = inspectedMarker.outerBps ?? rangeOuterBps;
    const moveBps =
      openP && closeP && openP > 0
        ? Math.round(((closeP - openP) / openP) * 10_000)
        : (oc?.moveBps ?? null);
    const winRange =
      inspectedMarker.winningRange ??
      (moveBps !== null
        ? classifyMoveBps(moveBps, inBps, outBps)
        : (oc?.range ?? null));
    const inRange =
      winRange !== null &&
      inspectedMarker.ranges &&
      inspectedMarker.ranges.length > 0
        ? inspectedMarker.ranges.includes(winRange)
        : null;
    const estLive = isLive
      ? estimateLiveReturnSol(inspectedMarker.rangeSol, winRange)
      : null;
    const retPct = (() => {
      if (!inspectedMarker.committedSol || !inspectedMarker.solReturned) {
        return null;
      }
      const c = Number(String(inspectedMarker.committedSol).replace(/,/g, ""));
      const r = Number(String(inspectedMarker.solReturned).replace(/,/g, ""));
      if (!Number.isFinite(c) || c <= 0 || !Number.isFinite(r)) return null;
      return `${((r / c) * 100).toFixed(1)}%`;
    })();
    return {
      isLive,
      isQueued,
      isPlanned,
      openP,
      closeP,
      moveBps,
      winRange,
      inRange,
      estLive,
      retPct,
    };
  }, [
    inspectedMarker,
    outcomeByStart,
    lastBarSec,
    prepared.rawBars,
    anchorOpenPrice,
    currentPrice,
    rangeInnerBps,
    rangeOuterBps,
  ]);

  const togglePin = (slot: number, e: React.MouseEvent) => {
    e.stopPropagation();
    setPinnedSlot((prev) => (prev === slot ? null : slot));
  };

  const coordToChartValues = (clientX: number, clientY: number) => {
    const host = hostRef.current;
    const chart = chartRef.current;
    const series = seriesRef.current;
    if (!host || !chart || !series) return null;
    const rect = host.getBoundingClientRect();
    const x = Math.max(0, Math.min(rect.width, clientX - rect.left));
    const y = Math.max(0, Math.min(rect.height, clientY - rect.top));
    let p: number | null = null;
    try {
      const rawP = series.coordinateToPrice(y);
      if (rawP !== null && Number.isFinite(Number(rawP)) && Number(rawP) > 0) {
        p = Number(rawP);
      }
    } catch {}
    let tSec: number | null = null;
    try {
      const rawT = chart.timeScale().coordinateToTime(x);
      if (typeof rawT === "number" && Number.isFinite(rawT)) tSec = rawT;
    } catch {}
    return { x, y, p, tSec };
  };

  const handleWrapPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    const target = e.target as Element | null;
    if (
      target?.closest(
        "button, .rmc-pos-card, .rmc-alert-tag, .rmc-draw-toolbar, .rmc-draw-hit, .rmc-draw-handle",
      )
    ) {
      return;
    }
    const wantRuler = activeTool === "ruler" || (e.shiftKey && !activeTool);
    if (!activeTool && !wantRuler) {
      if (rulerState) setRulerState(null);
      if (selectedDrawing) setSelectedDrawing(null);
      return;
    }
    const pt = coordToChartValues(e.clientX, e.clientY);
    if (!pt || pt.p === null) return;
    if (activeTool === "alert") {
      e.preventDefault();
      e.stopPropagation();
      const priceVal = Math.round(pt.p * 100) / 100;
      const direction: "above" | "below" =
        currentPrice !== null && priceVal < currentPrice ? "below" : "above";
      const id = `al-${Date.now().toString(36)}`;
      const next: ChartDrawingsState = {
        ...drawings,
        alerts: [
          {
            id,
            price: priceVal,
            direction,
            triggered: false,
          },
          ...drawings.alerts,
        ].slice(0, 12),
      };
      onChangeDrawings(next);
      saveChartDrawings(walletOwner, next);
      setSelectedDrawing({ kind: "alert", id });
      if (!stickyTool) onClearTool?.();
      return;
    }
    if (activeTool === "trendline") {
      e.preventDefault();
      e.stopPropagation();
      const tVal = pt.tSec ?? lastBarSec;
      if (!trendDraft) {
        setTrendDraft({
          t1: tVal,
          p1: pt.p,
          x1: pt.x,
          y1: pt.y,
          x2: pt.x,
          y2: pt.y,
        });
      } else {
        const id = `tl-${Date.now().toString(36)}`;
        const next: ChartDrawingsState = {
          ...drawings,
          trendlines: [
            {
              id,
              t1: trendDraft.t1,
              p1: trendDraft.p1,
              t2: tVal,
              p2: pt.p,
            },
            ...drawings.trendlines,
          ].slice(0, 16),
        };
        onChangeDrawings(next);
        saveChartDrawings(walletOwner, next);
        setTrendDraft(null);
        setSelectedDrawing({ kind: "trendline", id });
        if (!stickyTool) onClearTool?.();
      }
      return;
    }
    if (wantRuler) {
      e.preventDefault();
      e.stopPropagation();
      if (rulerState?.mode === "await2") {
        setRulerState((prev) =>
          prev
            ? {
                ...prev,
                x2: pt.x,
                y2: pt.y,
                p2: pt.p ?? prev.p2,
                t2: pt.tSec ?? prev.t2,
                mode: "pinned",
              }
            : null,
        );
        if (activeTool === "ruler" && !stickyTool) onClearTool?.();
        return;
      }
      setRulerState({
        x1: pt.x,
        y1: pt.y,
        x2: pt.x,
        y2: pt.y,
        p1: pt.p,
        p2: pt.p,
        t1: pt.tSec,
        t2: pt.tSec,
        mode: "drag",
      });
    }
  };

  const handleWrapPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (dragDrawing) {
      const pt = coordToChartValues(e.clientX, e.clientY);
      if (!pt || pt.p === null) return;
      if (dragDrawing.kind === "alert") {
        const nextPrice = Math.round(pt.p * 100) / 100;
        const nextDir: "above" | "below" =
          currentPrice !== null && nextPrice < currentPrice ? "below" : "above";
        const next: ChartDrawingsState = {
          ...drawings,
          alerts: drawings.alerts.map((a) =>
            a.id === dragDrawing.id
              ? { ...a, price: nextPrice, direction: nextDir, triggered: false }
              : a,
          ),
        };
        onChangeDrawings(next);
      } else {
        const curT = pt.tSec ?? dragDrawing.origT;
        const dt = curT - dragDrawing.origT;
        const dp = pt.p - dragDrawing.origP;
        const next: ChartDrawingsState = {
          ...drawings,
          trendlines: drawings.trendlines.map((tl) => {
            if (tl.id !== dragDrawing.id) return tl;
            if (dragDrawing.mode === "p1") {
              return { ...tl, t1: curT, p1: pt.p! };
            }
            if (dragDrawing.mode === "p2") {
              return { ...tl, t2: curT, p2: pt.p! };
            }
            return {
              ...tl,
              t1: dragDrawing.startT1 + dt,
              p1: Math.max(1, dragDrawing.startP1 + dp),
              t2: dragDrawing.startT2 + dt,
              p2: Math.max(1, dragDrawing.startP2 + dp),
            };
          }),
        };
        onChangeDrawings(next);
      }
      return;
    }
    if (rulerState && rulerState.mode !== "pinned") {
      const pt = coordToChartValues(e.clientX, e.clientY);
      if (!pt) return;
      setRulerState((prev) =>
        prev
          ? {
              ...prev,
              x2: pt.x,
              y2: pt.y,
              p2: pt.p ?? prev.p2,
              t2: pt.tSec ?? prev.t2,
            }
          : null,
      );
    } else if (trendDraft) {
      const pt = coordToChartValues(e.clientX, e.clientY);
      if (!pt) return;
      setTrendDraft((prev) => (prev ? { ...prev, x2: pt.x, y2: pt.y } : null));
    }
  };

  const handleWrapPointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (dragDrawing) {
      saveChartDrawings(walletOwner, drawings);
      setDragDrawing(null);
      return;
    }
    if (trendDraft) {
      const pt = coordToChartValues(e.clientX, e.clientY);
      if (pt && pt.p !== null) {
        const dist = Math.hypot(pt.x - trendDraft.x1, pt.y - trendDraft.y1);
        if (dist >= 14) {
          const id = `tl-${Date.now().toString(36)}`;
          const next: ChartDrawingsState = {
            ...drawings,
            trendlines: [
              {
                id,
                t1: trendDraft.t1,
                p1: trendDraft.p1,
                t2: pt.tSec ?? lastBarSec,
                p2: pt.p,
              },
              ...drawings.trendlines,
            ].slice(0, 16),
          };
          onChangeDrawings(next);
          saveChartDrawings(walletOwner, next);
          setTrendDraft(null);
          setSelectedDrawing({ kind: "trendline", id });
          if (!stickyTool) onClearTool?.();
        }
      }
      return;
    }
    if (rulerState?.mode === "drag") {
      const dist = Math.hypot(
        rulerState.x2 - rulerState.x1,
        rulerState.y2 - rulerState.y1,
      );
      if (dist < 10) {
        setRulerState((prev) => (prev ? { ...prev, mode: "await2" } : null));
      } else {
        setRulerState((prev) => (prev ? { ...prev, mode: "pinned" } : null));
        if (activeTool === "ruler" && !stickyTool) onClearTool?.();
      }
    }
  };

  const rulerMetrics = useMemo(() => {
    if (!rulerState || !Number.isFinite(rulerState.p1) || rulerState.p1 <= 0) {
      return null;
    }
    const delta = rulerState.p2 - rulerState.p1;
    const pct = (delta / rulerState.p1) * 100;
    const bps = pct * 100;
    const rangeIdx = classifyMoveBps(bps, rangeInnerBps, rangeOuterBps);
    const durSec =
      rulerState.t1 !== null && rulerState.t2 !== null
        ? Math.abs(rulerState.t2 - rulerState.t1)
        : null;
    const durLabel =
      durSec !== null && durSec > 0
        ? durSec >= 3600
          ? `${(durSec / 3600).toFixed(1)}h`
          : durSec >= 60
            ? `${Math.round(durSec / 60)}m`
            : `${Math.round(durSec)}s`
        : null;
    return {
      delta,
      pct,
      bps,
      rangeIdx,
      letter: RANGE_LETTERS[rangeIdx],
      durLabel,
    };
  }, [rulerState, rangeInnerBps, rangeOuterBps]);

  const activeToolHint =
    activeTool === "ruler"
      ? "Drag on chart to measure price move & WEN range (or hold Shift+Drag)"
      : activeTool === "alert"
        ? "Click chart at any price level to drop a crossing alert line"
        : activeTool === "trendline"
          ? trendDraft
            ? "Click second point to place trendline"
            : "Click start point to draw trendline"
          : null;

  const needsDrawCapture = Boolean(
    activeTool || trendDraft || (rulerState && rulerState.mode !== "pinned"),
  );

  return (
    <div
      className={`rmc-tv-wrap${subpaneCount === 2 ? " has-two-subpanes" : subpaneCount === 1 ? " has-subpane" : ""}${activeTool ? " is-tool-active" : ""}`}
      style={
        chartHeightPx
          ? { height: chartHeightPx + subpaneCount * 72 }
          : undefined
      }
      onPointerDownCapture={handleWrapPointerDown}
      onPointerMove={handleWrapPointerMove}
      onPointerUp={handleWrapPointerUp}
      onContextMenu={(e) => {
        if (activeTool || trendDraft || rulerState) {
          e.preventDefault();
          setTrendDraft(null);
          setRulerState(null);
          onClearTool?.();
        }
      }}
      onClick={() => {
        if (pinnedSlot !== null) setPinnedSlot(null);
      }}
    >
      {topOverlay}
      {needsDrawCapture && (
        <div
          className="rmc-draw-capture"
          aria-hidden="true"
          onMouseDown={(e) => {
            e.preventDefault();
            e.stopPropagation();
          }}
        />
      )}
      {activeToolHint && (
        <div className="rmc-tool-hint" role="status">
          <span>{activeToolHint}</span>
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              setTrendDraft(null);
              setRulerState(null);
              onClearTool?.();
            }}
          >
            ×
          </button>
        </div>
      )}
      {rangeProbs && (
        <div className="rmc-prob-bar" aria-label="Live Range Odds">
          <small>Odds</small>
          {RANGE_LETTERS.map((ltr, idx) => (
            <span key={ltr}>
              <b style={{ color: RANGE_SPECTRUM_COLORS[idx] }}>{ltr}</b>
              <em>{rangeProbs[idx]}%</em>
            </span>
          ))}
        </div>
      )}
      <div
        ref={hostRef}
        className="rmc-tv-canvas"
        role="img"
        aria-label={`BTC/USD ${interval} interactive chart`}
      />
      {overlayModel.plotW > 0 && (
        <div
          className="rmc-pos-layer"
          style={{ width: overlayModel.plotW, height: overlayModel.plotH }}
          aria-label="Mining round positions"
        >
          {(overlayModel.bands.length > 0 ||
            overlayModel.previewBands.length > 0 ||
            overlayModel.entryLines.length > 0 ||
            overlayModel.liveTag ||
            overlayModel.trendlineSegments.length > 0 ||
            Boolean(trendDraft) ||
            Boolean(rulerState)) && (
            <svg
              className="rmc-pos-svg"
              width={overlayModel.plotW}
              height={overlayModel.plotH}
              style={{ width: overlayModel.plotW, height: overlayModel.plotH }}
              aria-hidden="true"
            >
              {overlayModel.previewBands.map((pb) => (
                <g key={pb.key}>
                  <rect
                    x={pb.x}
                    y={pb.y}
                    width={pb.w}
                    height={pb.h}
                    fill={pb.color}
                    fillOpacity={pb.opacity}
                  />
                  <line
                    x1={pb.x}
                    x2={pb.x}
                    y1={pb.y}
                    y2={pb.y + pb.h}
                    stroke={pb.color}
                    strokeOpacity={0.55}
                    strokeWidth={1.5}
                  />
                  {pb.h >= 13 && (
                    <>
                      <rect
                        x={pb.x + 2}
                        y={pb.y + pb.h / 2 - 6.5}
                        width={pb.w - 4}
                        height={13}
                        rx={3}
                        fill="var(--wt-surface)"
                        fillOpacity={0.9}
                      />
                      <text
                        x={pb.x + pb.w - 4}
                        y={pb.y + pb.h / 2 + 3.5}
                        textAnchor="end"
                        fill={pb.color}
                        fillOpacity={0.95}
                        fontSize="9.5"
                        fontWeight="700"
                      >
                        {pb.letter} {pb.pctLabel}
                      </text>
                    </>
                  )}
                </g>
              ))}
              {overlayModel.bands.map((b) => (
                <g key={b.key}>
                  <rect
                    x={b.x}
                    y={b.y}
                    width={b.w}
                    height={b.h}
                    fill={b.color}
                    fillOpacity={b.opacity}
                  />
                  {b.stroke && (
                    <>
                      <line
                        x1={b.x}
                        x2={b.x + b.w}
                        y1={b.y}
                        y2={b.y}
                        stroke={b.stroke}
                        strokeOpacity={0.35}
                        strokeWidth={1}
                      />
                      <line
                        x1={b.x}
                        x2={b.x + b.w}
                        y1={b.y + b.h}
                        y2={b.y + b.h}
                        stroke={b.stroke}
                        strokeOpacity={0.35}
                        strokeWidth={1}
                      />
                    </>
                  )}
                </g>
              ))}
              {overlayModel.entryLines.map((l) => (
                <g key={l.key}>
                  <line
                    x1={l.x1}
                    x2={l.x1}
                    y1={28}
                    y2={overlayModel.plotH}
                    stroke={l.color}
                    strokeOpacity={l.strong ? 0.55 : 0.3}
                    strokeWidth={l.strong ? 1.5 : 1}
                    strokeDasharray="3 3"
                  />
                  {l.x2 !== null && (
                    <line
                      x1={l.x2}
                      x2={l.x2}
                      y1={28}
                      y2={overlayModel.plotH}
                      stroke={l.color}
                      strokeOpacity={0.22}
                      strokeWidth={1}
                      strokeDasharray="2 4"
                    />
                  )}
                </g>
              ))}
              {overlayModel.liveTag &&
                overlayModel.liveTag.x1 !== null &&
                overlayModel.liveTag.x1 > 120 &&
                overlayModel.liveTag.x1 <= overlayModel.plotW && (
                  <line
                    x1={10}
                    x2={overlayModel.liveTag.x1}
                    y1={overlayModel.liveTag.yOpen}
                    y2={overlayModel.liveTag.yOpen}
                    stroke={
                      overlayModel.liveTag.inRange === true
                        ? "#2FB88C"
                        : overlayModel.liveTag.inRange === false
                          ? "#E0566F"
                          : "#D4A24C"
                    }
                    strokeOpacity={0.55}
                    strokeWidth={1}
                    strokeDasharray="3 3"
                  />
                )}
              {overlayModel.trendlineSegments.map((tl) => {
                const isSel =
                  selectedDrawing?.kind === "trendline" &&
                  selectedDrawing.id === tl.id;
                return (
                  <g key={tl.id}>
                    <line
                      className="rmc-draw-hit"
                      x1={tl.x1}
                      y1={tl.y1}
                      x2={tl.x2}
                      y2={tl.y2}
                      stroke="transparent"
                      strokeWidth={18}
                      onMouseDown={(e) => {
                        e.preventDefault();
                        e.stopPropagation();
                      }}
                      onPointerDown={(e) => {
                        if (e.button !== 0 || activeTool) return;
                        e.preventDefault();
                        e.stopPropagation();
                        (e.currentTarget as Element).setPointerCapture?.(
                          e.pointerId,
                        );
                        setSelectedDrawing({ kind: "trendline", id: tl.id });
                        const pt = coordToChartValues(e.clientX, e.clientY);
                        if (pt && pt.p !== null) {
                          setDragDrawing({
                            kind: "trendline",
                            id: tl.id,
                            mode: "body",
                            startT1: tl.t1,
                            startP1: tl.p1,
                            startT2: tl.t2,
                            startP2: tl.p2,
                            origT: pt.tSec ?? tl.t1,
                            origP: pt.p,
                          });
                        }
                      }}
                    />
                    <line
                      x1={tl.x1}
                      y1={tl.y1}
                      x2={tl.x2}
                      y2={tl.y2}
                      stroke="#E5476A"
                      strokeWidth={isSel ? 2.2 : 1.6}
                      strokeOpacity={isSel ? 1 : 0.85}
                    />
                    {(
                      [
                        ["p1", tl.x1, tl.y1],
                        ["p2", tl.x2, tl.y2],
                      ] as const
                    ).map(([endKey, cx, cy]) => (
                      <circle
                        key={endKey}
                        className={`rmc-draw-handle${isSel ? " is-selected" : ""}`}
                        cx={cx}
                        cy={cy}
                        r={isSel ? 5.5 : 3.5}
                        fill={isSel ? "#FFFFFF" : "#E5476A"}
                        stroke="#E5476A"
                        strokeWidth={isSel ? 2 : 1}
                        onMouseDown={(e) => {
                          e.preventDefault();
                          e.stopPropagation();
                        }}
                        onPointerDown={(e) => {
                          if (e.button !== 0 || activeTool) return;
                          e.preventDefault();
                          e.stopPropagation();
                          (e.currentTarget as Element).setPointerCapture?.(
                            e.pointerId,
                          );
                          setSelectedDrawing({ kind: "trendline", id: tl.id });
                          const pt = coordToChartValues(e.clientX, e.clientY);
                          if (pt && pt.p !== null) {
                            setDragDrawing({
                              kind: "trendline",
                              id: tl.id,
                              mode: endKey,
                              startT1: tl.t1,
                              startP1: tl.p1,
                              startT2: tl.t2,
                              startP2: tl.p2,
                              origT: pt.tSec ?? tl.t1,
                              origP: pt.p,
                            });
                          }
                        }}
                      />
                    ))}
                  </g>
                );
              })}
              {trendDraft && (
                <g>
                  <line
                    x1={trendDraft.x1}
                    y1={trendDraft.y1}
                    x2={trendDraft.x2}
                    y2={trendDraft.y2}
                    stroke="#E5476A"
                    strokeWidth={1.5}
                    strokeDasharray="4 3"
                  />
                  <circle
                    cx={trendDraft.x1}
                    cy={trendDraft.y1}
                    r={3.5}
                    fill="#E5476A"
                  />
                </g>
              )}
              {rulerState && rulerMetrics && (
                <g>
                  <rect
                    x={Math.min(rulerState.x1, rulerState.x2)}
                    y={Math.min(rulerState.y1, rulerState.y2)}
                    width={Math.max(2, Math.abs(rulerState.x2 - rulerState.x1))}
                    height={Math.max(
                      2,
                      Math.abs(rulerState.y2 - rulerState.y1),
                    )}
                    fill={
                      RANGE_SPECTRUM_COLORS[rulerMetrics.rangeIdx] ?? "#2FB88C"
                    }
                    fillOpacity={0.14}
                    stroke={
                      RANGE_SPECTRUM_COLORS[rulerMetrics.rangeIdx] ?? "#2FB88C"
                    }
                    strokeOpacity={0.7}
                    strokeWidth={1}
                    strokeDasharray="3 3"
                  />
                  <line
                    x1={rulerState.x1}
                    y1={rulerState.y1}
                    x2={rulerState.x2}
                    y2={rulerState.y2}
                    stroke={
                      RANGE_SPECTRUM_COLORS[rulerMetrics.rangeIdx] ?? "#2FB88C"
                    }
                    strokeWidth={1.5}
                  />
                </g>
              )}
            </svg>
          )}
          {overlayModel.previewBands.length > 0 && onDismissPreviewBands && (
            <button
              type="button"
              className="rmc-preview-dismiss"
              style={{
                left: Math.max(4, overlayModel.plotW - 50),
                top: Math.max(
                  30,
                  Math.min(...overlayModel.previewBands.map((b) => b.y)) - 20,
                ),
              }}
              title="Hide curve preview bands (re-enable in fx Indicators)"
              aria-label="Hide curve preview bands"
              onClick={(e) => {
                e.stopPropagation();
                onDismissPreviewBands();
              }}
            >
              Curve ×
            </button>
          )}
          {selectedDrawing?.kind === "trendline" &&
            (() => {
              const sel = overlayModel.trendlineSegments.find(
                (t) => t.id === selectedDrawing.id,
              );
              if (!sel || sel.p1 <= 0) return null;
              const pct = ((sel.p2 - sel.p1) / sel.p1) * 100;
              const bps = pct * 100;
              const rIdx = classifyMoveBps(bps, rangeInnerBps, rangeOuterBps);
              const mx = Math.max(
                10,
                Math.min(overlayModel.plotW - 190, (sel.x1 + sel.x2) / 2 - 75),
              );
              const my = Math.max(32, Math.min(sel.y1, sel.y2) - 34);
              return (
                <div
                  className="rmc-draw-toolbar"
                  style={{ left: mx, top: my }}
                  onMouseDown={(e) => e.stopPropagation()}
                  onClick={(e) => e.stopPropagation()}
                >
                  <b style={{ color: RANGE_SPECTRUM_COLORS[rIdx] }}>
                    Range {RANGE_LETTERS[rIdx]}
                  </b>
                  <span>
                    {pct >= 0 ? "+" : ""}
                    {pct.toFixed(2)}%
                  </span>
                  <small>
                    {bps >= 0 ? "+" : ""}
                    {Math.round(bps)}bps
                  </small>
                  <button
                    type="button"
                    aria-label="Delete trendline"
                    title="Delete trendline (Delete)"
                    onClick={() => {
                      const next: ChartDrawingsState = {
                        ...drawings,
                        trendlines: drawings.trendlines.filter(
                          (t) => t.id !== sel.id,
                        ),
                      };
                      onChangeDrawings(next);
                      saveChartDrawings(walletOwner, next);
                      setSelectedDrawing(null);
                    }}
                  >
                    ×
                  </button>
                </div>
              );
            })()}
          {overlayModel.alertTags.map((al) => {
            const isSel =
              selectedDrawing?.kind === "alert" && selectedDrawing.id === al.id;
            return (
              <div
                key={al.id}
                className={`rmc-alert-tag${al.triggered ? " is-triggered" : ""}${isSel ? " is-selected" : ""}`}
                style={{ top: al.y }}
                title="Drag vertically to move alert price"
                onMouseDown={(e) => {
                  e.preventDefault();
                  e.stopPropagation();
                }}
                onPointerDown={(e) => {
                  if ((e.target as Element)?.closest("button")) return;
                  if (e.button !== 0 || activeTool) return;
                  e.preventDefault();
                  e.stopPropagation();
                  (e.currentTarget as Element).setPointerCapture?.(e.pointerId);
                  setSelectedDrawing({ kind: "alert", id: al.id });
                  setDragDrawing({ kind: "alert", id: al.id });
                }}
              >
                <span className="rmc-alert-dir" aria-hidden="true">
                  {al.triggered ? "✓" : al.direction === "above" ? "▲" : "▼"}
                </span>
                <b>${al.price.toFixed(2)}</b>
                {al.triggered && (
                  <button
                    type="button"
                    aria-label="Re-arm price alert"
                    title="Re-arm alert"
                    onClick={(e) => {
                      e.stopPropagation();
                      const next: ChartDrawingsState = {
                        ...drawings,
                        alerts: drawings.alerts.map((x) =>
                          x.id === al.id ? { ...x, triggered: false } : x,
                        ),
                      };
                      onChangeDrawings(next);
                      saveChartDrawings(walletOwner, next);
                    }}
                  >
                    ↻
                  </button>
                )}
                <button
                  type="button"
                  aria-label="Remove price alert"
                  title="Remove price alert"
                  onClick={(e) => {
                    e.stopPropagation();
                    const next: ChartDrawingsState = {
                      ...drawings,
                      alerts: drawings.alerts.filter((x) => x.id !== al.id),
                    };
                    onChangeDrawings(next);
                    saveChartDrawings(walletOwner, next);
                    if (isSel) setSelectedDrawing(null);
                  }}
                >
                  ×
                </button>
              </div>
            );
          })}
          {rulerState && rulerMetrics && (
            <div
              className="rmc-ruler-box"
              style={{
                left: Math.max(
                  8,
                  Math.min(
                    Math.max(8, overlayModel.plotW - 196),
                    Math.max(rulerState.x1, rulerState.x2) + 8,
                  ),
                ),
                top: Math.max(
                  36,
                  Math.min(
                    Math.max(36, overlayModel.plotH - 64),
                    Math.min(rulerState.y1, rulerState.y2),
                  ),
                ),
              }}
              onClick={(e) => {
                e.stopPropagation();
                setRulerState(null);
              }}
            >
              <strong
                style={{ color: RANGE_SPECTRUM_COLORS[rulerMetrics.rangeIdx] }}
              >
                Range {rulerMetrics.letter}
              </strong>
              <span>
                {rulerMetrics.delta >= 0 ? "+" : "−"}$
                {Math.abs(rulerMetrics.delta).toFixed(2)} (
                {rulerMetrics.pct >= 0 ? "+" : ""}
                {rulerMetrics.pct.toFixed(2)}%)
              </span>
              <small>
                {rulerMetrics.bps >= 0 ? "+" : ""}
                {rulerMetrics.bps.toFixed(1)} bps
                {rulerMetrics.durLabel ? ` · ${rulerMetrics.durLabel}` : ""}
              </small>
            </div>
          )}

          {/* Hyperliquid-style Live Position Perp Tag anchored at Open price */}
          {overlayModel.liveTag &&
            (() => {
              const lt = overlayModel.liveTag;
              const tone =
                lt.inRange === true
                  ? "is-win"
                  : lt.inRange === false
                    ? "is-miss"
                    : "is-queued";
              const isActive = activeInspectSlot === lt.marker.roundSlot;
              return (
                <button
                  type="button"
                  className={`rmc-pos-live-tag ${tone}${isActive ? " is-selected" : ""}`}
                  style={{ top: lt.yOpen }}
                  onMouseEnter={() => enterHover(lt.marker.roundSlot)}
                  onMouseLeave={() => leaveHover(lt.marker.roundSlot)}
                  onClick={(e) => togglePin(lt.marker.roundSlot, e)}
                >
                  <i className="rmc-pos-dot" aria-hidden="true" />
                  <b>#{lt.marker.roundSlot}</b>
                  {lt.marker.committedSol && (
                    <span className="rmc-pos-size">
                      {lt.marker.committedSol} SOL
                    </span>
                  )}
                  {lt.rangesLabel && (
                    <span className="rmc-pos-rng">{lt.rangesLabel}</span>
                  )}
                  {lt.liveRange !== null && (
                    <em
                      className={`rmc-pos-live-state ${lt.inRange === false ? "is-out" : "is-in"}`}
                    >
                      {RANGE_LETTERS[lt.liveRange]}
                      {lt.liveMoveBps !== null
                        ? ` ${lt.liveMoveBps >= 0 ? "+" : ""}${(lt.liveMoveBps / 100).toFixed(2)}%`
                        : ""}
                    </em>
                  )}
                </button>
              );
            })()}

          {/* Historical Settled Perp Execution Badges */}
          {overlayModel.settledBadges.map((b) => {
            const isActive = activeInspectSlot === b.marker.roundSlot;
            return (
              <button
                key={b.marker.roundSlot}
                type="button"
                className={`rmc-pos-badge is-${b.tone}${isActive ? " is-selected" : ""}`}
                style={{ left: b.x1, top: b.y }}
                onMouseEnter={() => enterHover(b.marker.roundSlot)}
                onMouseLeave={() => leaveHover(b.marker.roundSlot)}
                onClick={(e) => togglePin(b.marker.roundSlot, e)}
                aria-label={`Round #${b.marker.roundSlot}${b.marker.committedSol ? ` ${b.marker.committedSol} SOL` : ""}`}
              >
                {b.tone === "claim" && (
                  <i className="rmc-pos-claim-dot" aria-hidden="true" />
                )}
                <b>#{b.marker.roundSlot}</b>
                {!b.compact && b.marker.committedSol && (
                  <span>{b.marker.committedSol}</span>
                )}
              </button>
            );
          })}

          {/* Queued / Scheduled Pending Order Strip */}
          {overlayModel.queuedRail.length > 0 && (
            <div
              className={`rmc-pos-queued-rail${focusRange && onClearFocus ? " has-live-snap" : ""}`}
            >
              {overlayModel.queuedRail.map((m) => {
                const isQueued = m.kind === "queued" || m.kind === "active";
                const isActive = activeInspectSlot === m.roundSlot;
                return (
                  <button
                    key={m.roundSlot}
                    type="button"
                    className={`rmc-pos-queued-chip${isQueued ? " is-queued" : " is-planned"}${isActive ? " is-selected" : ""}`}
                    title={
                      isQueued
                        ? `Queued round #${m.roundSlot}`
                        : `Draft preview · Round #${m.roundSlot} (not committed yet)`
                    }
                    onMouseEnter={() => enterHover(m.roundSlot)}
                    onMouseLeave={() => leaveHover(m.roundSlot)}
                    onClick={(e) => togglePin(m.roundSlot, e)}
                  >
                    {isQueued ? (
                      <i className="rmc-pos-dot" aria-hidden="true" />
                    ) : (
                      <em className="rmc-pos-plan-tag">Next</em>
                    )}
                    <b>#{m.roundSlot}</b>
                    {m.committedSol && <span>{m.committedSol} SOL</span>}
                    <small>{formatClockHHMM(m.time)}</small>
                  </button>
                );
              })}
              {overlayModel.extraQueued > 0 && (
                <span className="rmc-pos-queued-more">
                  +{overlayModel.extraQueued}
                </span>
              )}
            </div>
          )}

          {/* Rich Perp Position Hover / Tap Detail Card */}
          {inspectedMarker && inspectedDetails && (
            <div
              className={`rmc-pos-card${pinnedSlot === inspectedMarker.roundSlot || hoveredTagSlot === inspectedMarker.roundSlot ? " is-interactive" : ""}`}
              onMouseEnter={() => enterHover(inspectedMarker.roundSlot)}
              onMouseLeave={() => leaveHover(inspectedMarker.roundSlot)}
              onClick={(e) => e.stopPropagation()}
            >
              <div className="rmc-pos-card-head">
                <span className="rmc-pos-card-title">
                  <i
                    className={`rmc-pos-dot ${
                      inspectedDetails.isLive
                        ? inspectedDetails.inRange === false
                          ? "is-miss"
                          : "is-win"
                        : inspectedDetails.isQueued ||
                            inspectedDetails.isPlanned
                          ? "is-queued"
                          : inspectedMarker.hasUnclaimed
                            ? "is-claim"
                            : inspectedMarker.exactHit
                              ? "is-win"
                              : "is-miss"
                    }`}
                    aria-hidden="true"
                  />
                  <b>#{inspectedMarker.roundSlot}</b>
                  <span className="rmc-pos-card-status">
                    {inspectedDetails.isLive
                      ? "Live"
                      : inspectedDetails.isQueued
                        ? "Queued"
                        : inspectedDetails.isPlanned
                          ? "Scheduled"
                          : inspectedMarker.hasUnclaimed
                            ? "Unclaimed"
                            : inspectedMarker.exactHit
                              ? "Won"
                              : "Settled"}
                  </span>
                </span>
                <span className="rmc-pos-card-clock">
                  {formatClockHHMM(inspectedMarker.time)} →{" "}
                  {formatClockHHMM(inspectedMarker.time + 600)}
                </span>
                {pinnedSlot === inspectedMarker.roundSlot && (
                  <button
                    type="button"
                    className="rmc-pos-card-x"
                    aria-label="Close position card"
                    onClick={() => setPinnedSlot(null)}
                  >
                    ×
                  </button>
                )}
              </div>

              {inspectedDetails.openP !== null && (
                <div className="rmc-pos-card-price">
                  <span>{formatUsdShort(inspectedDetails.openP)}</span>
                  {inspectedDetails.closeP !== null && (
                    <>
                      <small>→</small>
                      <span>{formatUsdShort(inspectedDetails.closeP)}</span>
                    </>
                  )}
                  {inspectedDetails.winRange !== null &&
                    inspectedDetails.moveBps !== null && (
                      <b
                        style={{
                          color:
                            RANGE_SPECTRUM_COLORS[inspectedDetails.winRange],
                        }}
                      >
                        {RANGE_LETTERS[inspectedDetails.winRange]}{" "}
                        {inspectedDetails.moveBps >= 0 ? "+" : ""}
                        {(inspectedDetails.moveBps / 100).toFixed(2)}%
                      </b>
                    )}
                </div>
              )}

              {(inspectedMarker.committedSol || inspectedMarker.rangeSol) && (
                <div className="rmc-pos-card-size">
                  <div className="rmc-pos-card-row">
                    <small>Size</small>
                    <b>
                      {inspectedMarker.committedSol
                        ? `${inspectedMarker.committedSol} SOL`
                        : "—"}
                    </b>
                  </div>
                  {inspectedMarker.rangeSol && (
                    <div className="rmc-pos-card-ranges">
                      {RANGE_LETTERS.map((ltr, idx) => {
                        const val = inspectedMarker.rangeSol?.[idx];
                        if (!val) return null;
                        const isQueuedChip = inspectedMarker.kind === "queued";
                        const isLiveChip = inspectedDetails.estLive;
                        const hasOutcome =
                          !isQueuedChip && inspectedDetails.winRange !== null;
                        const isWin =
                          hasOutcome && inspectedDetails.winRange === idx;
                        const isLoss =
                          hasOutcome && inspectedDetails.winRange !== idx;
                        const winIdx = inspectedDetails.winRange;
                        const chipTitle = !hasOutcome
                          ? isQueuedChip
                            ? `Range ${ltr} (queued)`
                            : `Range ${ltr}`
                          : isLiveChip
                            ? isWin
                              ? `Range ${ltr} in range (winning)`
                              : `Range ${ltr} out of range (currently Range ${RANGE_LETTERS[winIdx!]})`
                            : isWin
                              ? `Range ${ltr} won`
                              : `Range ${ltr} lost (Range ${RANGE_LETTERS[winIdx!]} won)`;
                        return (
                          <span
                            key={ltr}
                            className={`rmc-pos-rng-chip${isWin ? " is-win" : isLoss ? " is-loss" : ""}`}
                            title={chipTitle}
                            aria-label={chipTitle}
                          >
                            <i
                              style={{
                                background: isWin
                                  ? "var(--wt-ok)"
                                  : isLoss
                                    ? "var(--wt-danger)"
                                    : RANGE_SPECTRUM_COLORS[idx],
                              }}
                              aria-hidden="true"
                            />
                            <b>{ltr}</b>
                            <span>{val}</span>
                          </span>
                        );
                      })}
                    </div>
                  )}
                </div>
              )}

              {(inspectedMarker.solReturned ||
                inspectedMarker.satAwarded ||
                inspectedMarker.btcAwarded ||
                inspectedDetails.estLive) && (
                <div className="rmc-pos-card-pnl">
                  {inspectedMarker.solReturned ? (
                    <div className="rmc-pos-card-row">
                      <small>Returned</small>
                      <b>
                        {inspectedMarker.solReturned} SOL
                        {inspectedDetails.retPct ? (
                          <em> ({inspectedDetails.retPct})</em>
                        ) : null}
                      </b>
                    </div>
                  ) : inspectedDetails.estLive ? (
                    <div className="rmc-pos-card-row">
                      <small>Est. return</small>
                      <b>
                        ~{inspectedDetails.estLive.sol} SOL{" "}
                        <em>({inspectedDetails.estLive.pct})</em>
                      </b>
                    </div>
                  ) : null}
                  {(inspectedMarker.satAwarded ||
                    inspectedMarker.btcAwarded) && (
                    <div className="rmc-pos-card-rewards">
                      {inspectedMarker.satAwarded && (
                        <span className="is-sat">
                          +{inspectedMarker.satAwarded} WENSAT
                        </span>
                      )}
                      {inspectedMarker.btcAwarded && (
                        <span className="is-btc">
                          +{inspectedMarker.btcAwarded} BTC
                        </span>
                      )}
                    </div>
                  )}
                </div>
              )}

              {(pinnedSlot === inspectedMarker.roundSlot ||
                hoveredTagSlot === inspectedMarker.roundSlot) &&
                (inspectedMarker.hasUnclaimed ||
                  (!inspectedDetails.isPlanned && onInspectUserRound) ||
                  (inspectedMarker.rangeSol && onCloneUserRound)) && (
                  <div className="rmc-pos-card-actions">
                    {inspectedMarker.hasUnclaimed && onClaimUserRound && (
                      <button
                        type="button"
                        className="rmc-pos-btn-claim"
                        disabled={Boolean(claimBusy)}
                        onClick={() => {
                          setPinnedSlot(null);
                          setHoveredTagSlot(null);
                          onClaimUserRound(inspectedMarker.roundSlot);
                        }}
                      >
                        Claim →
                      </button>
                    )}
                    {!inspectedDetails.isPlanned && onInspectUserRound && (
                      <button
                        type="button"
                        className="rmc-pos-btn-inspect"
                        onClick={() => {
                          setPinnedSlot(null);
                          setHoveredTagSlot(null);
                          onInspectUserRound(inspectedMarker.roundSlot);
                        }}
                      >
                        Inspect
                      </button>
                    )}
                    {inspectedMarker.rangeSol && onCloneUserRound && (
                      <button
                        type="button"
                        className="rmc-pos-btn-clone"
                        onClick={() => {
                          setPinnedSlot(null);
                          setHoveredTagSlot(null);
                          onCloneUserRound(inspectedMarker);
                        }}
                      >
                        ↺ Mine again
                      </button>
                    )}
                  </div>
                )}
            </div>
          )}
        </div>
      )}
      {focusRange && onClearFocus && (
        <div className="rmc-tv-bottom-pills">
          <button
            type="button"
            className="rmc-live-snap"
            onClick={onClearFocus}
          >
            Live ↦
          </button>
        </div>
      )}
      <BarCountdown stepSec={effectiveStepSec} tag={countdownTag} />
    </div>
  );
}

export function MineMarketChart({
  candles,
  tenMinCandles = [],
  interval,
  onIntervalChange,
  round,
  countdownSec = 0,
  roundHeader = null,
  observedAtMs = null,
  isStale = false,
  source,
  activeFeed: _activeFeed = null,
  tickerChange24hPct = null,
  loading = false,
  error = null,
  streak,
  crowdWeights: _crowdWeights,
  userWeightsBps,
  plannedSlots = [],
  userMarkers = [],
  highlightRange = null,
  onSelectHighlightRange,
  expanded = false,
  onToggleExpand,
  externalFocusRound = null,
  onClearExternalFocus,
  onChange24hPct,
  onApplyPresetFromTechnicals,
  lookback: controlledLookback,
  onLookbackChange,
  onPulseHitRatesChange,
  walletOwner = null,
  showPreviewBands = true,
  onTogglePreviewBands,
  chartHeightPx = null,
  onClaimUserRound,
  onInspectUserRound,
  onCloneUserRound,
  claimBusy = false,
  onPriceAlertTriggered,
}: MineMarketChartProps) {
  const { t } = useUI();
  const topbarRef = useRef<HTMLDivElement | null>(null);
  const streakStripRef = useRef<HTMLDivElement | null>(null);
  const initialPrefs = useMemo(() => loadStoredChartPrefs(), []);

  const [styleMode, setStyleMode] = useState<ChartStyleMode>(
    () => initialPrefs.styleMode ?? "candles",
  );
  const [localLookback, setLocalLookback] = useState<number>(
    () => initialPrefs.lookback ?? 60,
  );
  const [openMenu, setOpenMenu] = useState<
    "interval" | "style" | "indicators" | "tools" | null
  >(null);
  const [showRanges, setShowRanges] = useState(
    () => initialPrefs.showRanges ?? true,
  );
  const [showOutcomes, setShowOutcomes] = useState(
    () => initialPrefs.showOutcomes ?? true,
  );
  const [showVolume, setShowVolume] = useState(
    () => initialPrefs.showVolume ?? true,
  );
  const [showEmaCross, setShowEmaCross] = useState(
    () => initialPrefs.showEmaCross ?? false,
  );
  const [showBollinger, setShowBollinger] = useState(
    () => initialPrefs.showBollinger ?? false,
  );
  const [showVwap, setShowVwap] = useState(
    () => initialPrefs.showVwap ?? false,
  );
  const [showAtr, setShowAtr] = useState(() => initialPrefs.showAtr ?? false);
  const [showRsi, setShowRsi] = useState(() => initialPrefs.showRsi ?? false);
  const [showMacd, setShowMacd] = useState(
    () => initialPrefs.showMacd ?? false,
  );
  const [showSupertrend, setShowSupertrend] = useState(
    () => initialPrefs.showSupertrend ?? false,
  );
  const [showBbSqueeze, setShowBbSqueeze] = useState(
    () => initialPrefs.showBbSqueeze ?? false,
  );
  const [showPrevRoundHL, setShowPrevRoundHL] = useState(
    () => initialPrefs.showPrevRoundHL ?? false,
  );
  const [showRangeProb, setShowRangeProb] = useState(
    () => initialPrefs.showRangeProb ?? false,
  );
  const [activeTool, setActiveTool] = useState<ChartToolMode>(null);
  const [lastTool, setLastTool] = useState<"ruler" | "alert" | "trendline">(
    () => {
      try {
        const v = localStorage.getItem("fased:mine:last-chart-tool");
        if (v === "ruler" || v === "alert" || v === "trendline") return v;
      } catch {}
      return "trendline";
    },
  );
  const [stickyTool, setStickyTool] = useState<boolean>(() => {
    try {
      const v = localStorage.getItem("fased:mine:sticky-chart-tool");
      return v === null ? true : v === "1";
    } catch {
      return true;
    }
  });
  const [hasRuler, setHasRuler] = useState(false);
  const [clearRulerSeq, setClearRulerSeq] = useState(0);
  const [localShowPreview, setLocalShowPreview] = useState<boolean>(
    () => showPreviewBands,
  );
  useEffect(() => {
    setLocalShowPreview(showPreviewBands);
  }, [showPreviewBands]);
  useEffect(() => {
    try {
      localStorage.setItem("fased:mine:last-chart-tool", lastTool);
    } catch {}
  }, [lastTool]);
  useEffect(() => {
    try {
      localStorage.setItem(
        "fased:mine:sticky-chart-tool",
        stickyTool ? "1" : "0",
      );
    } catch {}
  }, [stickyTool]);
  const [drawings, setDrawings] = useState<ChartDrawingsState>(() =>
    loadChartDrawings(walletOwner),
  );
  useEffect(() => {
    setDrawings(loadChartDrawings(walletOwner));
  }, [walletOwner]);
  const [resetSeq, setResetSeq] = useState(0);
  const [tvHover, setTvHover] = useState<TvHoverPoint | null>(null);
  const [inspectedOutcomeTime, setInspectedOutcomeTime] = useState<
    number | null
  >(null);
  const [selectedStreakStartSec, setSelectedStreakStartSec] = useState<
    number | null
  >(null);
  const [localHighlightRange, setLocalHighlightRange] = useState<number | null>(
    null,
  );
  const [streakTip, setStreakTip] = useState<{
    outcome: TenMinOutcome;
    x: number;
  } | null>(null);

  const lookback = controlledLookback ?? localLookback;
  const setLookback = (mins: number) => {
    setLocalLookback(mins);
    onLookbackChange?.(mins);
  };

  useEffect(() => {
    try {
      if (typeof localStorage !== "undefined") {
        localStorage.setItem(
          CHART_PREFS_KEY,
          JSON.stringify({
            styleMode,
            lookback,
            showRanges,
            showOutcomes,
            showVolume,
            showEmaCross,
            showBollinger,
            showVwap,
            showAtr,
            showRsi,
            showMacd,
            showSupertrend,
            showBbSqueeze,
            showPrevRoundHL,
            showRangeProb,
          }),
        );
      }
    } catch {}
  }, [
    styleMode,
    lookback,
    showRanges,
    showOutcomes,
    showVolume,
    showEmaCross,
    showBollinger,
    showVwap,
    showAtr,
    showRsi,
    showMacd,
    showSupertrend,
    showBbSqueeze,
    showPrevRoundHL,
    showRangeProb,
  ]);

  useEffect(() => {
    if (!openMenu) return;
    const onDown = (e: MouseEvent) => {
      if (topbarRef.current && !topbarRef.current.contains(e.target as Node)) {
        setOpenMenu(null);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpenMenu(null);
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [openMenu]);

  const effectiveBarInterval: ChartInterval =
    styleMode === "rounds" ? "10m" : interval;

  const activeHighlightRange =
    onSelectHighlightRange !== undefined ? highlightRange : localHighlightRange;
  const toggleHighlightRange = (rIdx: number) => {
    const next = activeHighlightRange === rIdx ? null : rIdx;
    if (onSelectHighlightRange) onSelectHighlightRange(next);
    else setLocalHighlightRange(next);
  };

  const innerBps = round?.liveRaceInnerBps || round?.innerBps || 5;
  const outerBps = round?.liveRaceOuterBps || round?.outerBps || 20;

  const dedupBars = (raw: readonly CandleBar[]): CandleBar[] => {
    const sorted = [...raw]
      .filter(
        (c) =>
          c &&
          Number.isFinite(c.time) &&
          Number.isFinite(c.open) &&
          Number.isFinite(c.high) &&
          Number.isFinite(c.low) &&
          Number.isFinite(c.close) &&
          c.open > 0 &&
          c.high > 0 &&
          c.low > 0 &&
          c.close > 0,
      )
      .sort((a, b) => a.time - b.time);
    const out: CandleBar[] = [];
    for (const c of sorted) {
      const sec = Math.floor(c.time > 1e12 ? c.time / 1000 : c.time);
      const item: CandleBar = {
        ...c,
        time: sec,
        high: Math.max(c.open, c.high, c.close),
        low: Math.min(c.open, c.low, c.close),
        volume: Number.isFinite(c.volume) && c.volume >= 0 ? c.volume : 0,
      };
      if (out.length === 0 || out[out.length - 1].time !== sec) {
        out.push(item);
      } else {
        out[out.length - 1] = item;
      }
    }
    return out;
  };

  const prepared = useMemo(() => {
    const base =
      styleMode === "rounds" && tenMinCandles.length > 0
        ? dedupBars(tenMinCandles)
        : dedupBars(candles);
    if (!base.length) return [];
    if (isStale || source === "unavailable") return base;
    const livePx = round?.markPriceUsd;
    if (!livePx || !Number.isFinite(livePx) || livePx <= 0) return base;
    const stepSec = INTERVAL_SECONDS[effectiveBarInterval] ?? 60;
    const copy = base.slice();
    const last = copy[copy.length - 1];
    const obsSec =
      typeof observedAtMs === "number" && Number.isFinite(observedAtMs)
        ? Math.floor(observedAtMs / 1000)
        : null;
    const liveSlotSec =
      obsSec !== null ? Math.floor(obsSec / stepSec) * stepSec : last.time;
    if (liveSlotSec > last.time) {
      copy.push({
        time: liveSlotSec,
        open: livePx,
        high: livePx,
        low: livePx,
        close: livePx,
        volume: 0,
      });
      return copy.slice(-720);
    }
    copy[copy.length - 1] = {
      ...last,
      close: livePx,
      high: Math.max(last.high, livePx),
      low: Math.min(last.low, livePx),
    };
    return copy;
  }, [
    candles,
    tenMinCandles,
    styleMode,
    isStale,
    source,
    round?.markPriceUsd,
    observedAtMs,
    effectiveBarInterval,
  ]);

  const preparedTenMin = useMemo(
    () => dedupBars(tenMinCandles),
    [tenMinCandles],
  );

  // True 24h % change: prefer live exchange ticker change_pct, else 24h 10m bars
  useEffect(() => {
    if (!onChange24hPct) return;
    if (
      typeof tickerChange24hPct === "number" &&
      Number.isFinite(tickerChange24hPct)
    ) {
      onChange24hPct(tickerChange24hPct);
      return;
    }
    const src = preparedTenMin.length >= 2 ? preparedTenMin : prepared;
    if (src.length < 2) {
      onChange24hPct(null);
      return;
    }
    const latest = src[src.length - 1];
    const liveClose =
      !isStale &&
      typeof round?.markPriceUsd === "number" &&
      round.markPriceUsd > 0
        ? round.markPriceUsd
        : latest.close;
    const cutoff = latest.time - 86400;
    let refBar = src[0];
    for (let i = src.length - 2; i >= 0; i--) {
      if (src[i].time <= cutoff) {
        refBar = src[i];
        break;
      }
    }
    if (refBar.open > 0) {
      onChange24hPct(((liveClose - refBar.open) / refBar.open) * 100);
    } else {
      onChange24hPct(null);
    }
  }, [
    tickerChange24hPct,
    preparedTenMin,
    prepared,
    isStale,
    round?.markPriceUsd,
    onChange24hPct,
  ]);

  // All closed 10m round outcomes (up to 144 = 24h) for chart markers & Pulse
  const chartRoundOutcomes = useMemo<TenMinOutcome[]>(() => {
    if (preparedTenMin.length >= 2) {
      return preparedTenMin.slice(-144).map((b) => {
        const moveBps = b.open > 0 ? ((b.close - b.open) / b.open) * 10_000 : 0;
        const range = classifyMoveBps(moveBps, innerBps, outerBps);
        const slot =
          typeof b.roundSlot === "number" && b.roundSlot > 0
            ? b.roundSlot
            : Math.floor(b.time / 600);
        return {
          roundSlot: slot,
          startSec: b.time,
          endSec: b.time + 600,
          startTime: b.time * 1000,
          endTime: (b.time + 600) * 1000,
          open: b.open,
          close: b.close,
          moveBps,
          range,
          letter: RANGE_LETTERS[range] ?? "C",
        };
      });
    }
    if (streak.length > 0) {
      return [...streak].reverse().map((s) => {
        const endSec = s.settledAt > 0 ? s.settledAt : s.roundSlot * 600 + 600;
        const startSec = endSec - 600;
        const range =
          s.winningRange >= 0 && s.winningRange <= 4
            ? s.winningRange
            : classifyMoveBps(s.moveBps, innerBps, outerBps);
        return {
          roundSlot: s.roundSlot,
          startSec,
          endSec,
          startTime: startSec * 1000,
          endTime: endSec * 1000,
          open: s.openPriceUsd || round?.openPriceUsd || 0,
          close: s.closePriceUsd || 0,
          moveBps: s.moveBps,
          range,
          letter: s.code || RANGE_LETTERS[range] || "C",
          userStaked: s.userStaked,
        };
      });
    }
    if (prepared.length >= 2) {
      return aggregateTenMin(prepared)
        .slice(-24)
        .map((b) => {
          const moveBps =
            b.open > 0 ? ((b.close - b.open) / b.open) * 10_000 : 0;
          const range = classifyMoveBps(moveBps, innerBps, outerBps);
          return {
            roundSlot: Math.floor(b.time / 600),
            startSec: b.time,
            endSec: b.time + 600,
            startTime: b.time * 1000,
            endTime: (b.time + 600) * 1000,
            open: b.open,
            close: b.close,
            moveBps,
            range,
            letter: RANGE_LETTERS[range] ?? "C",
          };
        });
    }
    return [];
  }, [
    preparedTenMin,
    streak,
    prepared,
    innerBps,
    outerBps,
    round?.openPriceUsd,
  ]);

  const outcomeStrip = useMemo(
    () => chartRoundOutcomes.slice(-24),
    [chartRoundOutcomes],
  );

  // True 10-minute rolling Avg Move (average |10m moveBps|), independent of active interval!
  const avgMoveBps10m = useMemo(() => {
    if (outcomeStrip.length < 2) return null;
    const sumAbs = outcomeStrip.reduce((s, r) => s + Math.abs(r.moveBps), 0);
    return sumAbs / outcomeStrip.length;
  }, [outcomeStrip]);

  // Canonical WEN rolling 10-minute return distribution (retailRangePulse parity from wen/retail-chart.mjs)
  const pulseRolling = useMemo(() => {
    const windowMs = 600_000;
    const lookbackMs = Math.max(15, lookback) * 60_000;
    const useMainSub10mBars =
      (effectiveBarInterval === "1m" || effectiveBarInterval === "5m") &&
      prepared.length >= 4;
    const barsSource = useMainSub10mBars ? prepared : preparedTenMin;
    if (barsSource.length >= 4) {
      const latestMs = barsSource[barsSource.length - 1].time * 1000;
      const cutoffMs = latestMs - lookbackMs - windowMs;
      const pts = barsSource
        .filter(
          (b) =>
            b.time * 1000 >= cutoffMs &&
            Number.isFinite(b.close) &&
            b.close > 0,
        )
        .map((b) => ({ time: b.time * 1000, value: b.close }));
      if (pts.length >= 2) {
        const spanMs = pts[pts.length - 1].time - pts[0].time;
        const effWin =
          spanMs >= windowMs
            ? windowMs
            : Math.max(60_000, Math.floor(spanMs / 2));
        const counts = [0, 0, 0, 0, 0];
        let left = 0;
        let sampleCount = 0;
        const evalCutoff = latestMs - lookbackMs;
        for (let right = 1; right < pts.length; right++) {
          const target = pts[right].time - effWin;
          while (left + 1 < right && pts[left + 1].time <= target) left++;
          if (pts[right].time < evalCutoff) continue;
          if (pts[right].time - pts[left].time < Math.min(effWin * 0.6, 60_000))
            continue;
          const bps =
            ((pts[right].value - pts[left].value) / pts[left].value) * 10_000;
          counts[classifyMoveBps(bps, innerBps, outerBps)]++;
          sampleCount++;
        }
        if (sampleCount >= 4) {
          return {
            pcts: counts.map((c) => Math.round((c / sampleCount) * 1000) / 10),
            sampleCount,
          };
        }
      }
    }
    const targetRounds = Math.max(2, Math.round(lookback / 10));
    const sample =
      chartRoundOutcomes.length >= 2
        ? chartRoundOutcomes.slice(-targetRounds)
        : [];
    if (sample.length >= 2) {
      const counts = [0, 0, 0, 0, 0];
      for (const s of sample) {
        if (s.range >= 0 && s.range < 5) counts[s.range]++;
      }
      const total = counts.reduce((a, b) => a + b, 0);
      if (total > 0) {
        return {
          pcts: counts.map((c) => Math.round((c / total) * 1000) / 10),
          sampleCount: total,
        };
      }
    }
    return { pcts: [20, 20, 20, 20, 20], sampleCount: 0 };
  }, [
    effectiveBarInterval,
    prepared,
    preparedTenMin,
    chartRoundOutcomes,
    lookback,
    innerBps,
    outerBps,
  ]);

  const pulseBucketPcts = pulseRolling.pcts;
  const pulseSampleCount = pulseRolling.sampleCount;

  useEffect(() => {
    onPulseHitRatesChange?.(pulseSampleCount > 0 ? pulseBucketPcts : []);
  }, [pulseSampleCount, pulseBucketPcts, onPulseHitRatesChange]);

  // Merge explicit userMarkers with plannedSlots fallback if plannedSlots passed separately
  const effectiveUserMarkers = useMemo<readonly UserChartMarker[]>(() => {
    if (userMarkers.length > 0 || plannedSlots.length === 0) return userMarkers;
    const nowSlot = round?.roundSlot ?? Math.floor(Date.now() / 600_000);
    const baseSec = prepared.length
      ? prepared[prepared.length - 1].time
      : Math.floor(Date.now() / 1000);
    return plannedSlots
      .filter((slot) => slot > nowSlot)
      .map((slot) => ({
        time: baseSec + (slot - nowSlot) * 600,
        roundSlot: slot,
        kind: "planned" as const,
      }));
  }, [userMarkers, plannedSlots, round?.roundSlot, prepared]);

  // Auto-switch interval when inspecting an external round out of 10s/1d bounds
  useEffect(() => {
    if (!externalFocusRound) return;
    setSelectedStreakStartSec(null);
    if (styleMode === "pulse" || styleMode === "technicals") {
      setStyleMode("candles");
    }
    const targetSec =
      externalFocusRound.startSec ??
      (externalFocusRound.settledAt
        ? externalFocusRound.settledAt - 600
        : externalFocusRound.roundSlot * 600);
    const firstVisibleSec = prepared.length ? prepared[0].time : 0;
    if (effectiveBarInterval === "10s" && targetSec < firstVisibleSec) {
      onIntervalChange("1m");
    } else if (effectiveBarInterval === "1d") {
      onIntervalChange("10m");
    }
  }, [externalFocusRound?.roundSlot]);

  const activeFocusRange = useMemo(() => {
    if (externalFocusRound) {
      const startSec =
        externalFocusRound.startSec ??
        (externalFocusRound.settledAt
          ? externalFocusRound.settledAt - 600
          : externalFocusRound.roundSlot * 600);
      const endSec = externalFocusRound.endSec ?? startSec + 600;
      const open =
        externalFocusRound.openPriceUsd ||
        round?.openPriceUsd ||
        prepared[prepared.length - 1]?.open ||
        0;
      return {
        roundSlot: externalFocusRound.roundSlot,
        startSec,
        endSec,
        open,
        close: externalFocusRound.closePriceUsd,
        moveBps: externalFocusRound.moveBps,
        range: externalFocusRound.winningRange,
        letter:
          externalFocusRound.code ||
          RANGE_LETTERS[externalFocusRound.winningRange] ||
          "C",
      };
    }
    if (selectedStreakStartSec === null) return null;
    const found = outcomeStrip.find(
      (r) => r.startSec === selectedStreakStartSec,
    );
    if (!found) return null;
    return {
      roundSlot: found.roundSlot,
      startSec: found.startSec,
      endSec: found.endSec,
      open: found.open,
      close: found.close,
      moveBps: found.moveBps,
      range: found.range,
      letter: found.letter,
    };
  }, [
    externalFocusRound,
    selectedStreakStartSec,
    outcomeStrip,
    round?.openPriceUsd,
    prepared,
  ]);

  const clearFocusAll = () => {
    setSelectedStreakStartSec(null);
    onClearExternalFocus?.();
  };

  const handleSelectOutcome = (r: TenMinOutcome) => {
    onClearExternalFocus?.();
    if (selectedStreakStartSec === r.startSec) {
      setSelectedStreakStartSec(null);
      return;
    }
    if (styleMode === "pulse" || styleMode === "technicals") {
      setStyleMode("candles");
    }
    const firstVisibleSec = prepared.length ? prepared[0].time : 0;
    if (effectiveBarInterval === "10s" && r.startSec < firstVisibleSec) {
      onIntervalChange("1m");
    } else if (effectiveBarInterval === "1d") {
      onIntervalChange("10m");
    }
    setSelectedStreakStartSec(r.startSec);
  };

  const handleResetView = () => {
    setSelectedStreakStartSec(null);
    onClearExternalFocus?.();
    if (activeHighlightRange !== null) {
      setLocalHighlightRange(null);
      onSelectHighlightRange?.(null);
    }
    setOpenMenu(null);
    setResetSeq((n) => n + 1);
  };

  const tvMainTab: TvMainTab =
    styleMode === "line"
      ? "Line"
      : styleMode === "baseline"
        ? "Baseline"
        : "Candles";
  const candleMode: TvCandleMode =
    styleMode === "ha"
      ? "ha"
      : styleMode === "hollow"
        ? "hollow"
        : styleMode === "rounds"
          ? "rounds"
          : styleMode === "bars"
            ? "bars"
            : styleMode === "renko"
              ? "renko"
              : "ohlc";

  const activeStyleLabel =
    CHART_MODES.find((m) => m.id === styleMode)?.label ?? "Candles";
  const activeTimeLabel =
    styleMode === "pulse"
      ? (PULSE_LOOKBACKS.find(([v]) => v === lookback)?.[1] ?? `${lookback}m`)
      : (INTERVALS.find(([k]) => k === effectiveBarInterval)?.[1] ??
        effectiveBarInterval);

  const indicatorList = [
    {
      key: "ranges",
      label: "Ranges",
      color: "#2FB88C",
      active: showRanges,
      toggle: () => setShowRanges((v) => !v),
    },
    {
      key: "curvepreview",
      label: "Curve preview bands",
      color: "#33A9B8",
      active: localShowPreview,
      toggle: () =>
        setLocalShowPreview((v) => {
          const next = !v;
          onTogglePreviewBands?.(next);
          return next;
        }),
    },
    {
      key: "outcomes",
      label: "Outcomes",
      color: "#D98466",
      active: showOutcomes,
      toggle: () => setShowOutcomes((v) => !v),
    },
    {
      key: "volume",
      label: "Volume",
      color: "#33A9B8",
      active: showVolume,
      toggle: () => setShowVolume((v) => !v),
    },
    {
      key: "ema",
      label: "EMA 9 / 21",
      color: "#2FB88C",
      active: showEmaCross,
      toggle: () => setShowEmaCross((v) => !v),
    },
    {
      key: "supertrend",
      label: "SuperTrend",
      color: "#2FB88C",
      active: showSupertrend,
      toggle: () => setShowSupertrend((v) => !v),
    },
    {
      key: "bb",
      label: "Bollinger (20, 2σ)",
      color: "#6F7889",
      active: showBollinger,
      toggle: () => setShowBollinger((v) => !v),
    },
    {
      key: "bbsqueeze",
      label: "BB Squeeze",
      color: "#D4A24C",
      active: showBbSqueeze,
      toggle: () => setShowBbSqueeze((v) => !v),
    },
    {
      key: "vwap",
      label: "VWAP",
      color: "#D4A24C",
      active: showVwap,
      toggle: () => setShowVwap((v) => !v),
    },
    {
      key: "prevhl",
      label: "Prev Round H/L",
      color: "#868FA2",
      active: showPrevRoundHL,
      toggle: () => setShowPrevRoundHL((v) => !v),
    },
    {
      key: "atr",
      label: "10m Avg Move",
      color: "#D4A24C",
      active: showAtr,
      toggle: () => setShowAtr((v) => !v),
    },
    {
      key: "rangeprob",
      label: "Live Range Odds",
      color: "#E5476A",
      active: showRangeProb,
      toggle: () => setShowRangeProb((v) => !v),
    },
    {
      key: "rsi",
      label: "RSI (14)",
      color: "#33A9B8",
      active: showRsi,
      toggle: () => setShowRsi((v) => !v),
    },
    {
      key: "macd",
      label: "MACD (12, 26, 9)",
      color: "#8B5CF6",
      active: showMacd,
      toggle: () => setShowMacd((v) => !v),
    },
  ];
  const activeIndicatorCount = indicatorList.filter((i) => i.active).length;
  const drawingsCount =
    drawings.alerts.length + drawings.trendlines.length + (hasRuler ? 1 : 0);
  const bbSqueeze = useMemo(
    () => (showBbSqueeze ? computeBbSqueeze(prepared, 20, 2, 40) : null),
    [showBbSqueeze, prepared],
  );

  const lastBar = prepared[prepared.length - 1] ?? null;
  const legendBar: TvHoverPoint | null =
    tvHover ??
    (lastBar
      ? {
          timeMs: lastBar.time * 1000,
          open: lastBar.open,
          high: lastBar.high,
          low: lastBar.low,
          close: lastBar.close,
          rawOpen: lastBar.open,
          rawHigh: lastBar.high,
          rawLow: lastBar.low,
          rawClose: lastBar.close,
          volume: lastBar.volume,
        }
      : null);

  const hoveredMarker = useMemo(() => {
    if (!tvHover || !effectiveUserMarkers.length) return null;
    const hoverSec = Math.floor(tvHover.timeMs / 1000);
    return (
      effectiveUserMarkers.find(
        (m) => hoverSec >= m.time && hoverSec < m.time + 600,
      ) ?? null
    );
  }, [tvHover, effectiveUserMarkers]);

  const hoveredRoundSlotMs = useMemo(() => {
    if (!tvHover) return null;
    return Math.floor(tvHover.timeMs / 600_000) * 600_000;
  }, [tvHover]);

  const atrRangeHint =
    avgMoveBps10m !== null
      ? avgMoveBps10m < innerBps
        ? "C"
        : avgMoveBps10m < outerBps
          ? "B/C/D"
          : "A/E"
      : null;

  const moveBps = round?.moveBps ?? 0;
  const hasLiveMove =
    typeof round?.openPriceUsd === "number" && round.openPriceUsd > 0;
  const winIdx = classifyMoveBps(moveBps, innerBps, outerBps);
  const gaugeSpan = Math.max(35, Math.round(outerBps * 1.75));
  const clampedMoveBps = Math.max(-gaugeSpan, Math.min(gaugeSpan, moveBps));
  const pulseNeedlePct =
    Math.round(((clampedMoveBps + gaugeSpan) / (gaugeSpan * 2)) * 1000) / 10;

  const validCurve =
    Array.isArray(userWeightsBps) &&
    userWeightsBps.length === 5 &&
    userWeightsBps.every((w) => Number.isFinite(w) && w >= 0)
      ? userWeightsBps.map((w) => Math.round((w / 100) * 10) / 10)
      : null;

  const maxPulseShare = useMemo(
    () => Math.max(25, ...pulseBucketPcts, ...(validCurve ?? [])),
    [pulseBucketPcts, validCurve],
  );
  const pulseHitBars = useMemo(
    () => distributionMicrobarHeights(pulseBucketPcts, 16, maxPulseShare),
    [pulseBucketPcts, maxPulseShare],
  );
  const pulseCurveBars = useMemo(
    () =>
      validCurve
        ? distributionMicrobarHeights(validCurve, 16, maxPulseShare)
        : null,
    [validCurve, maxPulseShare],
  );
  const inlinePulseBars = useMemo(
    () => distributionMicrobarHeights(pulseBucketPcts, 6),
    [pulseBucketPcts],
  );
  const boundaryTicks = useMemo(
    () => formatBoundaryTicks(innerBps, outerBps),
    [innerBps, outerBps],
  );
  const rangePctLabels = useMemo(
    () => formatRangePctLabels(innerBps, outerBps),
    [innerBps, outerBps],
  );

  const pulseSkew = useMemo(() => {
    const bull = pulseBucketPcts[3] + pulseBucketPcts[4];
    const bear = pulseBucketPcts[0] + pulseBucketPcts[1];
    if (bull - bear >= 14) return "Bullish";
    if (bear - bull >= 14) return "Bearish";
    return "Balanced";
  }, [pulseBucketPcts]);

  // Real feed freshness timestamp (from observedAtMs or latest candle, never Date.now()!)
  const effectiveObservedMs = useMemo(() => {
    if (
      typeof observedAtMs === "number" &&
      Number.isFinite(observedAtMs) &&
      observedAtMs > 0
    ) {
      return observedAtMs;
    }
    if (lastBar) return lastBar.time * 1000;
    return null;
  }, [observedAtMs, lastBar]);
  const observedLabel =
    effectiveObservedMs !== null ? formatClockTime(effectiveObservedMs) : null;
  const resolvedSource =
    source ?? (prepared.length > 0 ? "live" : "unavailable");

  const showTip = (outcome: TenMinOutcome, el: HTMLElement) => {
    const strip = streakStripRef.current;
    if (!strip) return;
    const sRect = strip.getBoundingClientRect();
    const cRect = el.getBoundingClientRect();
    const rawX = cRect.left - sRect.left + cRect.width / 2;
    const x = Math.max(76, Math.min(Math.max(76, sRect.width - 76), rawX));
    setStreakTip({ outcome, x });
  };

  const inspectedOutcome = useMemo(() => {
    if (inspectedOutcomeTime === null) return null;
    const t = inspectedOutcomeTime;
    const outcome = chartRoundOutcomes.find(
      (o) => t >= o.startSec && t < o.endSec,
    );
    if (!outcome) return null;
    const matchedMarker =
      effectiveUserMarkers.find(
        (m) =>
          (m.roundSlot > 0 && m.roundSlot === outcome.roundSlot) ||
          (t >= m.time && t < m.time + 600),
      ) ?? null;
    return { outcome, matchedMarker };
  }, [inspectedOutcomeTime, chartRoundOutcomes, effectiveUserMarkers]);

  const hoverLegend = legendBar ? (
    <div className={`rmc-tv-ohlc${tvHover ? " is-hovering" : ""}`}>
      <div style={{ display: "contents" }} aria-hidden="true">
        {tvMainTab === "Candles" ? (
          <>
            {legendBar.letter &&
              legendBar.range !== undefined &&
              legendBar.moveBps !== undefined && (
                <b
                  style={{
                    color:
                      RANGE_SPECTRUM_COLORS[legendBar.range] ??
                      "var(--wt-muted)",
                  }}
                >
                  {legendBar.letter} ({legendBar.moveBps >= 0 ? "+" : ""}
                  {(legendBar.moveBps / 100).toFixed(2)}%)
                </b>
              )}
            <span>
              O <em>{formatPriceUsd(legendBar.rawOpen)}</em>
            </span>
            <span>
              H <em>{formatPriceUsd(legendBar.rawHigh)}</em>
            </span>
            <span>
              L <em>{formatPriceUsd(legendBar.rawLow)}</em>
            </span>
            <span>
              C <em>{formatPriceUsd(legendBar.rawClose)}</em>
            </span>
            {showVolume &&
              typeof legendBar.volume === "number" &&
              legendBar.volume > 0 && (
                <span className="rmc-vol-stat">
                  Vol <em>{formatVol(legendBar.volume)} BTC</em>
                </span>
              )}
            {showEmaCross && (
              <span className="rmc-ind-tag" style={{ color: "#2FB88C" }}>
                EMA 9/21
              </span>
            )}
            {showSupertrend && (
              <span className="rmc-ind-tag" style={{ color: "#2FB88C" }}>
                ST
              </span>
            )}
            {showBollinger && (
              <span
                className="rmc-ind-tag"
                style={{ color: "var(--wt-text-2)" }}
              >
                BB
              </span>
            )}
            {showBbSqueeze && bbSqueeze?.ready && (
              <span
                className={`rmc-squeeze-pill${bbSqueeze.isSqueeze ? " is-squeeze" : ""}`}
                title={`BB Width ${bbSqueeze.widthBps}bps`}
              >
                {bbSqueeze.isSqueeze ? "BB Squeeze" : "BBW"}{" "}
                {bbSqueeze.widthBps}bps
              </span>
            )}
            {showVwap && (
              <span className="rmc-ind-tag" style={{ color: "#D4A24C" }}>
                VWAP
              </span>
            )}
            {showPrevRoundHL && (
              <span className="rmc-ind-tag" style={{ color: "#868FA2" }}>
                PR H/L
              </span>
            )}
            {showAtr && avgMoveBps10m !== null && (
              <span className="rmc-ind-tag" style={{ color: "#D4A24C" }}>
                Avg 10m ±{(avgMoveBps10m / 100).toFixed(2)}%
                {atrRangeHint ? ` (${atrRangeHint})` : ""}
              </span>
            )}
            {showRsi && (
              <span
                className="rmc-ind-tag"
                style={{ color: "var(--wt-cyan-text)" }}
              >
                RSI
                {typeof legendBar.rsi === "number"
                  ? ` ${legendBar.rsi.toFixed(1)}`
                  : " 14"}
              </span>
            )}
            {showMacd && (
              <span className="rmc-ind-tag" style={{ color: "#8B5CF6" }}>
                MACD
              </span>
            )}
            {tvHover && (
              <span className="rmc-muted">
                {formatClockTime(legendBar.timeMs)}
              </span>
            )}
          </>
        ) : (
          <>
            <span>{formatPriceUsd(legendBar.rawClose)}</span>
            {showVolume &&
              typeof legendBar.volume === "number" &&
              legendBar.volume > 0 && (
                <span className="rmc-vol-stat">
                  Vol <em>{formatVol(legendBar.volume)} BTC</em>
                </span>
              )}
            {showAtr && avgMoveBps10m !== null && (
              <span className="rmc-ind-tag" style={{ color: "#D4A24C" }}>
                Avg 10m ±{(avgMoveBps10m / 100).toFixed(2)}%
              </span>
            )}
            {showRsi && typeof legendBar.rsi === "number" && (
              <span
                className="rmc-ind-tag"
                style={{ color: "var(--wt-cyan-text)" }}
              >
                RSI {legendBar.rsi.toFixed(1)}
              </span>
            )}
            {tvHover && (
              <span className="rmc-muted">
                {formatClockTime(legendBar.timeMs)}
              </span>
            )}
          </>
        )}
        {hoveredMarker && (
          <span
            className={`rmc-user-badge${hoveredMarker.hasUnclaimed ? " is-claim" : hoveredMarker.kind === "planned" ? " is-planned" : ""}`}
          >
            {hoveredMarker.hasUnclaimed
              ? "★ "
              : hoveredMarker.kind === "planned"
                ? "→ "
                : "● "}
            {hoveredMarker.kind === "planned"
              ? `Planned #${hoveredMarker.roundSlot}`
              : `Mined #${hoveredMarker.roundSlot}`}
            {hoveredMarker.committedSol
              ? ` · ${hoveredMarker.committedSol} SOL`
              : ""}
            {hoveredMarker.satAwarded
              ? ` · +${hoveredMarker.satAwarded} WENSAT`
              : ""}
          </span>
        )}
      </div>
      {inspectedOutcome && (
        <div className="rmc-outcome-inspect-row">
          <div
            className="rmc-outcome-inspect"
            role="status"
            aria-label={`Settled round #${inspectedOutcome.outcome.roundSlot}`}
          >
            <span
              className="rmc-oi-pill"
              style={{
                color:
                  RANGE_SPECTRUM_COLORS[inspectedOutcome.outcome.range] ??
                  "var(--wt-text)",
              }}
            >
              {inspectedOutcome.outcome.letter} (
              {inspectedOutcome.outcome.moveBps >= 0 ? "+" : ""}
              {(inspectedOutcome.outcome.moveBps / 100).toFixed(2)}%)
            </span>
            <span className="rmc-oi-meta">
              #{inspectedOutcome.outcome.roundSlot} ·{" "}
              {formatPriceUsd(inspectedOutcome.outcome.open)} →{" "}
              {formatPriceUsd(inspectedOutcome.outcome.close)}
            </span>
            {inspectedOutcome.matchedMarker && (
              <span
                className={`rmc-oi-user ${inspectedOutcome.matchedMarker.exactHit === true ? "is-win" : "is-miss"}`}
              >
                {inspectedOutcome.matchedMarker.exactHit === true
                  ? "Hit ✓"
                  : inspectedOutcome.matchedMarker.settled
                    ? "Near / Miss"
                    : "Active"}
                {inspectedOutcome.matchedMarker.committedSol
                  ? ` · ${inspectedOutcome.matchedMarker.committedSol} SOL`
                  : ""}
              </span>
            )}
            {inspectedOutcome.matchedMarker?.hasUnclaimed &&
              onClaimUserRound && (
                <button
                  type="button"
                  className="rmc-oi-btn is-claim"
                  disabled={Boolean(claimBusy)}
                  onClick={() => {
                    onClaimUserRound(inspectedOutcome.outcome.roundSlot);
                    setInspectedOutcomeTime(null);
                  }}
                >
                  Claim
                </button>
              )}
            {inspectedOutcome.matchedMarker?.rangeSol && onCloneUserRound && (
              <button
                type="button"
                className="rmc-oi-btn"
                onClick={() => {
                  onCloneUserRound(inspectedOutcome.matchedMarker!);
                  setInspectedOutcomeTime(null);
                }}
              >
                Clone
              </button>
            )}
            <button
              type="button"
              className="rmc-oi-close"
              aria-label="Close round inspector"
              onClick={() => setInspectedOutcomeTime(null)}
            >
              ×
            </button>
          </div>
        </div>
      )}
    </div>
  ) : null;

  return (
    <section
      className="retail-market-chart mine-chart-card"
      aria-label="BTC/USD chart"
      aria-busy={loading}
      data-source={resolvedSource}
    >
      <div className="rmc-tv-topbar" ref={topbarRef}>
        <div
          className="rmc-tv-tools"
          role="toolbar"
          aria-label="Chart controls"
        >
          {/* 1. Borderless timeframe selector (switches to Pulse lookbacks in Pulse view) */}
          <div className="rmc-dd-wrap">
            <button
              type="button"
              className={`rmc-dd-trigger rmc-dd-tf${openMenu === "interval" ? " is-open" : ""}`}
              aria-label={`${activeTimeLabel} — ${t("Timeframe")}`}
              title={t("Timeframe")}
              aria-haspopup="menu"
              aria-expanded={openMenu === "interval"}
              onClick={() =>
                setOpenMenu((v) => (v === "interval" ? null : "interval"))
              }
            >
              <span>{activeTimeLabel}</span>
              <i className="rmc-dd-caret" aria-hidden="true">
                ▾
              </i>
            </button>
            {openMenu === "interval" && (
              <div
                className="rmc-dd-menu rmc-dd-time"
                role="menu"
                aria-label={t("Select timeframe")}
              >
                {styleMode !== "pulse"
                  ? INTERVALS.map(([iv, lbl]) => (
                      <button
                        key={iv}
                        type="button"
                        role="menuitemradio"
                        aria-checked={effectiveBarInterval === iv}
                        className={
                          effectiveBarInterval === iv ? "is-selected" : ""
                        }
                        onClick={() => {
                          onIntervalChange(iv);
                          if (styleMode === "rounds" && iv !== "10m") {
                            setStyleMode("candles");
                          }
                          setOpenMenu(null);
                        }}
                      >
                        {lbl}
                      </button>
                    ))
                  : PULSE_LOOKBACKS.map(([val, lbl]) => (
                      <button
                        key={val}
                        type="button"
                        role="menuitemradio"
                        aria-checked={lookback === val}
                        className={lookback === val ? "is-selected" : ""}
                        onClick={() => {
                          setLookback(val);
                          setOpenMenu(null);
                        }}
                      >
                        {lbl}
                      </button>
                    ))}
              </div>
            )}
          </div>

          {/* 2. Borderless icon-only chart/candle style selector */}
          <div className="rmc-dd-wrap">
            <button
              type="button"
              className={`rmc-dd-trigger rmc-dd-icon${openMenu === "style" ? " is-open" : ""}`}
              aria-label={t("Chart type")}
              title={`${t("Chart type")}: ${t(activeStyleLabel)}`}
              aria-haspopup="menu"
              aria-expanded={openMenu === "style"}
              onClick={() =>
                setOpenMenu((v) => (v === "style" ? null : "style"))
              }
            >
              <ChartIcon kind={styleMode} />
              <i className="rmc-dd-caret" aria-hidden="true">
                ▾
              </i>
            </button>
            {openMenu === "style" && (
              <div
                className="rmc-dd-menu"
                role="menu"
                aria-label={t("Select chart style")}
              >
                {CHART_MODES.map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    role="menuitemradio"
                    aria-checked={styleMode === m.id}
                    className={`rmc-dd-item${styleMode === m.id ? " is-selected" : ""}`}
                    onClick={() => {
                      setStyleMode(m.id);
                      setTvHover(null);
                      setOpenMenu(null);
                    }}
                  >
                    <ChartIcon kind={m.id} />
                    <span className="rmc-dd-label">{t(m.label)}</span>
                  </button>
                ))}
              </div>
            )}
          </div>

          {/* 3. Borderless icon + count indicators selector */}
          {styleMode !== "pulse" && styleMode !== "technicals" && (
            <div className="rmc-dd-wrap">
              <button
                type="button"
                className={`rmc-dd-trigger rmc-dd-icon${openMenu === "indicators" ? " is-open" : ""}${activeIndicatorCount > 0 ? " has-active" : ""}`}
                aria-label={
                  activeIndicatorCount > 0
                    ? `${activeIndicatorCount} ${t("Indicators")}`
                    : t("Indicators")
                }
                title={t("Indicators")}
                aria-haspopup="menu"
                aria-expanded={openMenu === "indicators"}
                onClick={() =>
                  setOpenMenu((v) => (v === "indicators" ? null : "indicators"))
                }
              >
                <ChartIcon kind="fx" />
                {activeIndicatorCount > 0 && (
                  <em className="rmc-dd-badge">{activeIndicatorCount}</em>
                )}
                <i className="rmc-dd-caret" aria-hidden="true">
                  ▾
                </i>
              </button>
              {openMenu === "indicators" && (
                <div
                  className="rmc-dd-menu"
                  role="menu"
                  aria-label={t("Toggle chart indicators")}
                >
                  {indicatorList.map((ind) => (
                    <button
                      key={ind.key}
                      type="button"
                      role="menuitemcheckbox"
                      aria-checked={ind.active}
                      className={`rmc-dd-item${ind.active ? " is-selected" : ""}`}
                      onClick={ind.toggle}
                    >
                      <span
                        className="rmc-dd-check"
                        style={{
                          borderColor: ind.active ? ind.color : undefined,
                          background: ind.active ? `${ind.color}28` : undefined,
                          color: ind.color,
                        }}
                      >
                        {ind.active ? "✓" : ""}
                      </span>
                      <span className="rmc-dd-label">{t(ind.label)}</span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          {/* 3b. TradingView Split Sticky Drawing Tools + dedicated Clear All Trash */}
          {styleMode !== "pulse" && styleMode !== "technicals" && (
            <div className="rmc-dd-wrap rmc-tool-group">
              <div
                className={`rmc-tool-split${activeTool ? " is-active" : ""}`}
              >
                <button
                  type="button"
                  className="rmc-tool-split-main"
                  aria-pressed={Boolean(activeTool)}
                  aria-label={`Drawing tool: ${activeTool ?? lastTool}`}
                  title={
                    activeTool
                      ? `Active tool: ${activeTool} (click to cancel, Esc or right-click)`
                      : `Activate ${lastTool === "ruler" ? "Range Ruler" : lastTool === "alert" ? "Price Alert" : "Trendline"}`
                  }
                  onClick={() =>
                    setActiveTool((cur) => (cur ? null : lastTool))
                  }
                >
                  {(activeTool ?? lastTool) === "ruler" ? (
                    <svg
                      viewBox="0 0 24 24"
                      width="14"
                      height="14"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="1.9"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      aria-hidden="true"
                    >
                      <path d="M21 7 7 21 3 17 17 3z" />
                      <path d="m14 6 2 2M10 10l2 2M6 14l2 2" />
                    </svg>
                  ) : (activeTool ?? lastTool) === "alert" ? (
                    <svg
                      viewBox="0 0 24 24"
                      width="14"
                      height="14"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="1.9"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      aria-hidden="true"
                    >
                      <path d="M18 8A6 6 0 0 0 6 8c0 7-3 9-3 9h18s-3-2-3-9" />
                      <path d="M13.73 21a2 2 0 0 1-3.46 0" />
                    </svg>
                  ) : (
                    <svg
                      viewBox="0 0 24 24"
                      width="14"
                      height="14"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="1.9"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      aria-hidden="true"
                    >
                      <circle cx="5" cy="19" r="2" />
                      <circle cx="19" cy="5" r="2" />
                      <path d="M6.5 17.5 17.5 6.5" />
                    </svg>
                  )}
                </button>
                <button
                  type="button"
                  className={`rmc-tool-split-caret${openMenu === "tools" ? " is-open" : ""}`}
                  aria-label={
                    drawingsCount > 0
                      ? `${drawingsCount} Chart drawing tools`
                      : "Chart drawing tools"
                  }
                  title="Choose drawing tool or toggle sticky mode"
                  aria-haspopup="menu"
                  aria-expanded={openMenu === "tools"}
                  onClick={() =>
                    setOpenMenu((v) => (v === "tools" ? null : "tools"))
                  }
                >
                  <i className="rmc-dd-caret" aria-hidden="true">
                    ▾
                  </i>
                </button>
              </div>
              {drawingsCount > 0 && (
                <button
                  type="button"
                  className="rmc-dd-trigger rmc-dd-icon rmc-clear-draw-btn"
                  aria-label={`Clear drawings (${drawingsCount})`}
                  title={`Clear drawings (${drawingsCount})`}
                  onClick={() => {
                    const empty = { alerts: [], trendlines: [] };
                    setDrawings(empty);
                    saveChartDrawings(walletOwner, empty);
                    setClearRulerSeq((n) => n + 1);
                    setActiveTool(null);
                  }}
                >
                  <svg
                    viewBox="0 0 24 24"
                    width="13"
                    height="13"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.9"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    aria-hidden="true"
                  >
                    <path d="M3 6h18" />
                    <path d="M8 6V4h8v2" />
                    <path d="M6 6l1 14h10l1-14" />
                  </svg>
                  <em className="rmc-dd-badge">{drawingsCount}</em>
                </button>
              )}
              {openMenu === "tools" && (
                <div
                  className="rmc-dd-menu"
                  role="menu"
                  aria-label="Chart drawing tools"
                >
                  {(
                    [
                      ["ruler", "Range Ruler"],
                      ["alert", "Price Alert Line"],
                      ["trendline", "Trendline"],
                    ] as const
                  ).map(([toolKey, label]) => (
                    <button
                      key={toolKey}
                      type="button"
                      role="menuitemradio"
                      aria-checked={activeTool === toolKey}
                      className={`rmc-dd-item${activeTool === toolKey ? " is-selected" : ""}`}
                      onClick={() => {
                        setLastTool(toolKey);
                        setActiveTool((cur) =>
                          cur === toolKey ? null : toolKey,
                        );
                        setOpenMenu(null);
                      }}
                    >
                      <span className="rmc-dd-label">{label}</span>
                    </button>
                  ))}
                  <button
                    type="button"
                    role="menuitemcheckbox"
                    aria-checked={stickyTool}
                    className={`rmc-dd-item rmc-dd-sep${stickyTool ? " is-selected" : ""}`}
                    onClick={() => setStickyTool((v) => !v)}
                  >
                    <span className="rmc-dd-check">
                      {stickyTool ? "✓" : ""}
                    </span>
                    <span className="rmc-dd-label">Keep drawing active</span>
                  </button>
                  {drawingsCount > 0 && (
                    <button
                      type="button"
                      role="menuitem"
                      className="rmc-dd-item rmc-dd-danger"
                      onClick={() => {
                        const empty = { alerts: [], trendlines: [] };
                        setDrawings(empty);
                        saveChartDrawings(walletOwner, empty);
                        setClearRulerSeq((n) => n + 1);
                        setActiveTool(null);
                        setOpenMenu(null);
                      }}
                    >
                      <span className="rmc-dd-label">
                        Clear drawings ({drawingsCount})
                      </span>
                    </button>
                  )}
                </div>
              )}
            </div>
          )}

          {/* 4. Reset zoom/scale (preserves style & indicators) + Expand across ALL views */}
          {styleMode !== "pulse" && styleMode !== "technicals" && (
            <button
              type="button"
              className="rmc-dd-trigger rmc-reset-btn"
              aria-label="Reset chart view"
              title="Reset chart zoom and price scale"
              onClick={handleResetView}
            >
              <ChartIcon kind="reset" />
            </button>
          )}
          {onToggleExpand && (
            <button
              type="button"
              className={`rmc-dd-trigger rmc-reset-btn rmc-expand-btn${expanded ? " is-open" : ""}`}
              aria-label={expanded ? "Collapse chart" : "Expand chart"}
              aria-pressed={expanded}
              title={expanded ? "Collapse chart" : "Expand chart"}
              onClick={onToggleExpand}
            >
              <ChartIcon kind={expanded ? "collapse" : "expand"} />
            </button>
          )}
        </div>

        <div className="rmc-tv-head-right">
          {(roundHeader || round) && (
            <div className="rmc-tv-round-slot">
              {roundHeader ?? (
                <MineRoundHeaderPill
                  round={round}
                  countdownSec={countdownSec}
                  pinnedSlot={externalFocusRound?.roundSlot ?? null}
                  pinnedHasClaimables={Boolean(
                    externalFocusRound &&
                    effectiveUserMarkers.some(
                      (m) =>
                        m.roundSlot === externalFocusRound.roundSlot &&
                        m.hasUnclaimed,
                    ),
                  )}
                  onUnpin={onClearExternalFocus}
                />
              )}
            </div>
          )}
          <div className="rmc-meta">
            {resolvedSource === "fixture" && (
              <span className="rmc-source rmc-fixture">Fixture data</span>
            )}
            {isStale ? (
              <span className="rmc-stale">
                {observedLabel ? `Stale · ${observedLabel}` : "Stale"}
              </span>
            ) : (
              observedLabel && (
                <span className="rmc-live">
                  <i aria-hidden="true" />
                  {observedLabel}
                </span>
              )
            )}
          </div>
        </div>
      </div>

      {styleMode === "pulse" ? (
        <div
          className="rmc-pulse"
          aria-label={t("10m range sentiment and hit-rate distribution")}
        >
          <div className="rmc-pulse-head">
            <div className="rmc-pulse-badges">
              <span className={`rmc-regime is-${pulseSkew.toLowerCase()}`}>
                {t(pulseSkew)}
              </span>
              {pulseSampleCount > 0 && (
                <span
                  className="rmc-pulse-samples"
                  title={`${pulseSampleCount} rolling 10m samples across ${activeTimeLabel}`}
                >
                  {pulseSampleCount} samples
                </span>
              )}
              {validCurve && (
                <span className="rmc-edge-legend">
                  <i className="is-hit" aria-hidden="true" />
                  {t("Hit rate")}
                  <i className="is-curve" aria-hidden="true" />
                  {t("Your curve")}
                </span>
              )}
            </div>
            <div className="rmc-pulse-actions">
              <span className="rmc-muted">
                {t("10m move")}{" "}
                <b
                  style={{
                    color: hasLiveMove ? RANGE_TEXT_COLORS[winIdx] : undefined,
                  }}
                >
                  {hasLiveMove
                    ? `${moveBps >= 0 ? "+" : ""}${(moveBps / 100).toFixed(2)}% · ${RANGE_LETTERS[winIdx]}`
                    : "—"}
                </b>
              </span>
              {onApplyPresetFromTechnicals && (
                <button
                  type="button"
                  className="rmc-apply-pulse rmc-pulse-apply"
                  onClick={() =>
                    onApplyPresetFromTechnicals(
                      pulseWeightsFromShares(pulseBucketPcts),
                      "Pulse",
                    )
                  }
                >
                  {t("Apply")}
                </button>
              )}
            </div>
          </div>

          <div className="rmc-meter-stage">
            <div className="rmc-meter-grid" aria-hidden="true">
              <span />
              <span />
              <span />
            </div>
            <div className="rmc-meter-bounds" aria-hidden="true">
              <i style={{ left: "20%" }}>
                <span>{boundaryTicks[0]}</span>
              </i>
              <i style={{ left: "40%" }}>
                <span>{boundaryTicks[1]}</span>
              </i>
              <i style={{ left: "60%" }}>
                <span>{boundaryTicks[2]}</span>
              </i>
              <i style={{ left: "80%" }}>
                <span>{boundaryTicks[3]}</span>
              </i>
            </div>
            <div
              className="rmc-meter-bars"
              role="img"
              aria-label={`10m range hit rates: ${RANGE_LETTERS.map(
                (l, i) => `${l} ${Math.round(pulseBucketPcts[i] ?? 0)}%`,
              ).join(", ")}`}
            >
              {RANGE_LETTERS.map((code, rIdx) => {
                const hitPct = pulseBucketPcts[rIdx] ?? 20;
                const curvePct = validCurve ? validCurve[rIdx] : null;
                const isCurrent = hasLiveMove && rIdx === winIdx;
                return (
                  <div
                    key={code}
                    className={`rmc-meter-group${isCurrent ? " is-current" : ""}`}
                    title={
                      curvePct !== null
                        ? `Range ${code} (${rangePctLabels[rIdx]}): Hit rate ${hitPct.toFixed(1)}% · Your curve ${curvePct.toFixed(1)}%`
                        : `Range ${code} (${rangePctLabels[rIdx]}): Hit rate ${hitPct.toFixed(1)}%`
                    }
                  >
                    {pulseHitBars[rIdx].map((hitH, sIdx) => {
                      const curveH = pulseCurveBars
                        ? pulseCurveBars[rIdx][sIdx]
                        : 0;
                      return (
                        <div key={sIdx} className="rmc-meter-slot">
                          {curveH > 0 && (
                            <span
                              className="rmc-meter-ghost"
                              style={{ height: `${Math.max(3, curveH)}%` }}
                            />
                          )}
                          <i
                            className={`rmc-meter-fill${hitH > 0 ? " has-fill" : ""}`}
                            style={{
                              height: `${Math.max(hitH > 0 ? 4 : 0, hitH)}%`,
                              background: rangeMicrobarColor(rIdx, sIdx, 16),
                            }}
                          />
                        </div>
                      );
                    })}
                  </div>
                );
              })}
            </div>
            <div
              className={`rmc-meter-marker${pulseNeedlePct < 14 ? " is-edge-left" : pulseNeedlePct > 86 ? " is-edge-right" : ""}`}
              style={{ left: `${Math.max(3, Math.min(97, pulseNeedlePct))}%` }}
              aria-hidden="true"
            >
              <span className="rmc-meter-tag">
                {hasLiveMove
                  ? `${moveBps >= 0 ? "+" : ""}${(moveBps / 100).toFixed(2)}% · ${RANGE_LETTERS[winIdx]}`
                  : "—"}
              </span>
              <i className="rmc-meter-line" />
            </div>
          </div>

          <div
            className="rmc-meter-axis"
            role="group"
            aria-label="Pulse range focus"
          >
            {RANGE_LETTERS.map((code, idx) => {
              const hitPct = pulseBucketPcts[idx] ?? 20;
              const curvePct = validCurve ? validCurve[idx] : null;
              const delta =
                curvePct !== null ? Math.round(hitPct - curvePct) : null;
              const isCurrent = hasLiveMove && idx === winIdx;
              const isSelected = activeHighlightRange === idx;
              return (
                <button
                  key={code}
                  type="button"
                  aria-pressed={isSelected}
                  className={`rmc-meter-col${isCurrent ? " is-current" : ""}${isSelected ? " is-selected" : ""}`}
                  onClick={() => {
                    const next = isSelected ? null : idx;
                    setLocalHighlightRange(next);
                    onSelectHighlightRange?.(next);
                  }}
                >
                  <div className="rmc-meter-col-top">
                    <strong style={{ color: RANGE_TEXT_COLORS[idx] }}>
                      {code}
                    </strong>
                    <span className="rmc-pulse-pct">
                      <b>{hitPct.toFixed(0)}%</b>
                      {delta !== null && (
                        <em
                          className={
                            delta > 3 ? "is-pos" : delta < -3 ? "is-neg" : ""
                          }
                          title={`Hit rate vs your curve (${curvePct?.toFixed(0)}%)`}
                        >
                          {delta > 0 ? `+${delta}` : `${delta}`}
                        </em>
                      )}
                    </span>
                  </div>
                  <small>{rangePctLabels[idx]}</small>
                </button>
              );
            })}
          </div>

          {outcomeStrip.length > 1 && (
            <div className="rmc-pulse-history" ref={streakStripRef}>
              <div className="rmc-pulse-history-head">
                <span className="rmc-pulse-history-label">
                  Last {outcomeStrip.length} rounds
                </span>
                {streakTip ? (
                  <span className="rmc-pulse-history-readout">
                    <span>
                      {formatHm(streakTip.outcome.startTime)}–
                      {formatHm(streakTip.outcome.endTime)}
                    </span>
                    <b
                      style={{
                        color:
                          RANGE_TEXT_COLORS[streakTip.outcome.range] ??
                          "var(--wt-muted)",
                      }}
                    >
                      {streakTip.outcome.letter} (
                      {streakTip.outcome.moveBps >= 0 ? "+" : ""}
                      {(streakTip.outcome.moveBps / 100).toFixed(2)}%)
                    </b>
                  </span>
                ) : (
                  <span className="rmc-pulse-history-hint">
                    Oldest → Latest
                  </span>
                )}
                {selectedStreakStartSec !== null && (
                  <button
                    type="button"
                    className="rmc-streak-clear"
                    onClick={clearFocusAll}
                  >
                    Live
                  </button>
                )}
              </div>
              <div
                className="rmc-streak-cells"
                role="group"
                aria-label="Jump chart to recent 10m round"
              >
                {outcomeStrip.map((r, idx) => {
                  const isSelected = selectedStreakStartSec === r.startSec;
                  const isLatest = idx === outcomeStrip.length - 1;
                  const isChartHover = hoveredRoundSlotMs === r.startTime;
                  const userParticipated =
                    Boolean(r.userStaked) ||
                    effectiveUserMarkers.some(
                      (m) => m.time >= r.startSec - 60 && m.time < r.endSec,
                    );
                  const accent = RANGE_SPECTRUM_COLORS[r.range] ?? "#6F7889";
                  const textColor =
                    RANGE_TEXT_COLORS[r.range] ?? "var(--wt-text-2)";
                  return (
                    <button
                      key={r.startSec}
                      type="button"
                      className={`rmc-streak-cell${isSelected ? " is-selected" : ""}${isLatest ? " is-latest" : ""}${isChartHover ? " is-chart-hover" : ""}${userParticipated ? " is-user" : ""}`}
                      aria-pressed={isSelected}
                      style={{
                        borderColor:
                          isSelected || isChartHover
                            ? "var(--wt-text)"
                            : `${accent}66`,
                        color: textColor,
                        background: isSelected
                          ? `${accent}38`
                          : isChartHover
                            ? `${accent}26`
                            : `${accent}14`,
                      }}
                      aria-label={`Jump chart to ${formatHm(r.startTime)}–${formatHm(r.endTime)} · Range ${r.letter} (${r.moveBps >= 0 ? "+" : ""}${(r.moveBps / 100).toFixed(2)}%)${userParticipated ? " · You mined this round" : ""}`}
                      onMouseEnter={(e) => showTip(r, e.currentTarget)}
                      onFocus={(e) => showTip(r, e.currentTarget)}
                      onMouseLeave={() => setStreakTip(null)}
                      onBlur={() => setStreakTip(null)}
                      onClick={() => handleSelectOutcome(r)}
                    >
                      {r.letter}
                    </button>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      ) : styleMode === "technicals" ? (
        <MineTechnicalsView
          bars={prepared}
          intervalLabel={activeTimeLabel}
          onApplyCurve={
            onApplyPresetFromTechnicals
              ? (weights) => onApplyPresetFromTechnicals(weights, "Technicals")
              : undefined
          }
        />
      ) : prepared.length > 0 ? (
        <TradingViewCanvas
          bars={prepared}
          tab={tvMainTab}
          candleMode={candleMode}
          interval={effectiveBarInterval}
          roundOpenPrice={
            round?.liveOracleOpenUsd && round.liveOracleOpenUsd > 0
              ? round.liveOracleOpenUsd
              : (round?.openPriceUsd ?? null)
          }
          rangeInnerBps={innerBps}
          rangeOuterBps={outerBps}
          showRangeLines={showRanges}
          showOutcomes={showOutcomes}
          showVolume={showVolume}
          showEmaCross={showEmaCross}
          showBollinger={showBollinger}
          showVwap={showVwap}
          showAtr10m={showAtr}
          showRsi14={showRsi}
          showMacd={showMacd}
          showSupertrend={showSupertrend}
          showPrevRoundHL={showPrevRoundHL}
          showRangeProb={showRangeProb}
          avgMoveBps10m={avgMoveBps10m}
          resetSeq={resetSeq}
          roundOutcomes={chartRoundOutcomes}
          focusRange={activeFocusRange}
          highlightRange={activeHighlightRange}
          onClearFocus={clearFocusAll}
          userMarkers={effectiveUserMarkers}
          allocationWeights={userWeightsBps}
          showPreviewBands={localShowPreview}
          onDismissPreviewBands={() => {
            setLocalShowPreview(false);
            onTogglePreviewBands?.(false);
          }}
          chartHeightPx={chartHeightPx}
          walletOwner={walletOwner}
          activeTool={activeTool}
          stickyTool={stickyTool}
          clearRulerSeq={clearRulerSeq}
          onHasRulerChange={setHasRuler}
          onClearTool={() => setActiveTool(null)}
          drawings={drawings}
          onChangeDrawings={setDrawings}
          onPriceAlertTriggered={onPriceAlertTriggered}
          onClaimUserRound={onClaimUserRound}
          onInspectUserRound={onInspectUserRound}
          onCloneUserRound={onCloneUserRound}
          claimBusy={claimBusy}
          topOverlay={hoverLegend}
          onHover={setTvHover}
          onClickOutcomeTime={(sec) =>
            setInspectedOutcomeTime((prev) => (prev === sec ? null : sec))
          }
        />
      ) : (
        <div className="rmc-unavailable" role="status">
          <svg viewBox="0 0 64 40" aria-hidden="true">
            <path
              d="M2 30h60M6 24l12-8 11 4 12-12 16 5"
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
            />
          </svg>
          <strong>
            {loading
              ? "Loading market data…"
              : error?.slice(0, 180) || "BTC price unavailable"}
          </strong>
        </div>
      )}

      {styleMode !== "pulse" &&
        styleMode !== "technicals" &&
        pulseSampleCount > 0 && (
          <div
            className="rmc-sentiment-footer rmc-hitbar"
            aria-label="Recent 10-minute round outcomes"
          >
            <span
              className={`rmc-regime rmc-hitbar-trend is-${pulseSkew.toLowerCase()}`}
              title="1h rolling 10m skew (D+E % vs A+B %) · White needle = live round"
            >
              {pulseSkew}
            </span>
            <div
              className="rmc-inline-meter rmc-hitbar-histo"
              role="img"
              aria-label={`10m distribution: ${RANGE_LETTERS.map(
                (l, i) => `${l} ${Math.round(pulseBucketPcts[i] ?? 0)}%`,
              ).join(", ")}`}
            >
              <div className="rmc-inline-bars">
                {RANGE_LETTERS.map((letter, rIdx) => {
                  const pct = pulseBucketPcts[rIdx] ?? 0;
                  return (
                    <div
                      key={letter}
                      className={`rmc-inline-group${hasLiveMove && winIdx === rIdx ? " is-current" : ""}`}
                      title={`Range ${letter} (${rangePctLabels[rIdx]}): ${pct.toFixed(1)}%`}
                    >
                      {inlinePulseBars[rIdx].map((h, bIdx) => (
                        <i
                          key={bIdx}
                          style={{
                            height: `${Math.max(h > 0 ? 10 : 0, h)}%`,
                            background: rangeMicrobarColor(rIdx, bIdx, 6),
                          }}
                        />
                      ))}
                    </div>
                  );
                })}
              </div>
              <i
                className="rmc-inline-needle"
                style={{
                  left: `${Math.max(2, Math.min(98, pulseNeedlePct))}%`,
                }}
                aria-hidden="true"
              />
            </div>
            <div
              className="rmc-hitbar-stats"
              role="group"
              aria-label="Range distribution"
            >
              {RANGE_LETTERS.map((letter, rIdx) => {
                const pct = pulseBucketPcts[rIdx] ?? 0;
                const isHi = activeHighlightRange === rIdx;
                return (
                  <button
                    key={letter}
                    type="button"
                    className={`rmc-hitbar-range-btn${hasLiveMove && winIdx === rIdx ? " is-current" : ""}${isHi ? " is-selected" : ""}`}
                    aria-pressed={isHi}
                    title={`Range ${letter} (${rangePctLabels[rIdx]}): ${pct.toFixed(1)}% · Click to highlight range`}
                    onClick={() => toggleHighlightRange(rIdx)}
                  >
                    <b style={{ color: RANGE_TEXT_COLORS[rIdx] }}>{letter}</b>
                    <em>{Math.round(pct)}%</em>
                  </button>
                );
              })}
            </div>
            {avgMoveBps10m !== null && (
              <span
                className="rmc-hitbar-avg"
                title={`Avg 10m ±${(avgMoveBps10m / 100).toFixed(2)}%`}
              >
                Avg <b>±{(avgMoveBps10m / 100).toFixed(2)}%</b>
              </span>
            )}
            {activeFocusRange && (
              <button
                type="button"
                className="rmc-streak-clear"
                onClick={clearFocusAll}
              >
                Live
              </button>
            )}
            {onApplyPresetFromTechnicals && (
              <button
                type="button"
                className="rmc-sentiment-apply"
                title="Mirror 10m range distribution into your allocation curve"
                onClick={() =>
                  onApplyPresetFromTechnicals(
                    pulseWeightsFromShares(pulseBucketPcts),
                    "Pulse",
                  )
                }
              >
                Apply
              </button>
            )}
          </div>
        )}
    </section>
  );
}
