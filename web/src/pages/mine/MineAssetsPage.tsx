import { memo, useEffect, useMemo, useState } from "react";
import { Check, Copy, ExternalLink } from "lucide-react";
import { Dialog } from "../../components/shared";
import { ShellFooterVersion } from "../../components/ShellFooterVersion";
import { useUI } from "../../ui-preferences";
import type {
  LeaderboardMiner,
  LeaderboardResponse,
  LeaderboardRound,
  LeaderboardSeriesPoint,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  StakingOverviewResponse,
} from "../../wen-mining";
import { RANGE_LABELS, RANGE_SPECTRUM_COLORS } from "../MineAllocationCurve";
import {
  exactFloatTip,
  formatBtcFloat,
  formatSatFloat,
  formatSolFloat,
} from "./mine-format";
import {
  computeLiveBtcApyPct,
  formatApyPct,
  MineShareCardModal,
  ShareNetworkIcon,
  type ShareCardPayload,
} from "./MineShareCardModal";

const RANGE_TEXT_COLORS = [
  "var(--wt-range-a)",
  "var(--mine-range-b-text, var(--wt-range-b))",
  "var(--wt-text-2)",
  "var(--wt-range-d)",
  "var(--wt-range-e)",
] as const;

type AssetSubTab = "overview" | "token" | "miners" | "rounds" | "addresses";
type MinerListMode = "winners" | "active" | "missed";
type WindowChoice = "24h" | "7d" | "30d" | "all";
type PhaseTone = "graduated" | "bootstrap" | "paused";
type StrategyArchetypeId =
  "center" | "wide" | "trend-up" | "trend-down" | "tails" | "custom";

const PRESET_ARCHETYPES: readonly Exclude<StrategyArchetypeId, "custom">[] = [
  "center",
  "wide",
  "trend-up",
  "trend-down",
  "tails",
];

const ARCHETYPE_META: Record<
  StrategyArchetypeId,
  {
    label: string;
    color: string;
    curve: readonly [number, number, number, number, number];
  }
> = {
  center: {
    label: "Center",
    color: "var(--wt-range-c, var(--wt-muted))",
    curve: [5, 15, 60, 15, 5],
  },
  wide: {
    label: "Wide",
    color: "var(--wt-range-e)",
    curve: [20, 20, 20, 20, 20],
  },
  "trend-up": {
    label: "Trend ↑",
    color: "var(--wt-ok)",
    curve: [5, 10, 15, 45, 25],
  },
  "trend-down": {
    label: "Trend ↓",
    color: "var(--wt-danger)",
    curve: [25, 45, 15, 10, 5],
  },
  tails: {
    label: "Tails",
    color: "var(--wt-range-b)",
    curve: [40, 10, 0, 10, 40],
  },
  custom: {
    label: "Custom",
    color: "var(--wt-coral)",
    curve: [20, 20, 20, 20, 20],
  },
};

function normalize5Pcts(
  weights: readonly number[],
): [number, number, number, number, number] | null {
  const nums = [0, 1, 2, 3, 4].map((i) => Math.max(0, Number(weights[i] ?? 0)));
  const sum = nums.reduce((a, b) => a + b, 0);
  if (sum <= 0) return null;
  const pcts = nums.map((n) => (n / sum) * 100);
  const ints = pcts.map((v) => Math.floor(v));
  const rem = 100 - ints.reduce((a, b) => a + b, 0);
  const order = pcts
    .map((v, i) => ({ i, frac: v - Math.floor(v) }))
    .sort((a, b) => b.frac - a.frac);
  for (let k = 0; k < rem; k++) ints[order[k % 5].i] += 1;
  return [ints[0], ints[1], ints[2], ints[3], ints[4]];
}

function pctsToWeightsBps(pcts: readonly number[]): number[] {
  const norm = normalize5Pcts(pcts) ?? [20, 20, 20, 20, 20];
  return norm.map((p) => p * 100);
}

function classifyCurveArchetype(pcts: readonly number[]): StrategyArchetypeId {
  let best: StrategyArchetypeId = "custom";
  let bestDist = Infinity;
  for (const id of PRESET_ARCHETYPES) {
    const ref = ARCHETYPE_META[id].curve;
    const dist = ref.reduce((s, v, i) => s + Math.abs(v - (pcts[i] ?? 0)), 0);
    if (dist < bestDist) {
      bestDist = dist;
      best = id;
    }
  }
  if (bestDist <= 68) return best;
  const [a, b, c, d, e] = pcts;
  if (c >= 60) return "center";
  if (d + e >= 70) return "trend-up";
  if (a + b >= 70) return "trend-down";
  if (a + e >= 65) return "tails";
  return "custom";
}

function computeSkewTriplet(
  weights: readonly number[],
): { bearPct: number; centerPct: number; bullPct: number } | null {
  const pcts = normalize5Pcts(weights);
  if (!pcts) return null;
  const bearPct = pcts[0] + pcts[1];
  const centerPct = pcts[2];
  const bullPct = Math.max(0, 100 - bearPct - centerPct);
  return { bearPct, centerPct, bullPct };
}

function MinerMiniFingerprint({
  pcts,
  archetype,
}: {
  pcts: readonly number[] | null;
  archetype: StrategyArchetypeId | null;
}) {
  if (!pcts) return <span className="wrx-lb-muted">—</span>;
  const peak = Math.max(25, ...pcts);
  const tip = `${archetype ? `${ARCHETYPE_META[archetype].label} · ` : ""}${RANGE_LABELS.map((l, i) => `${l} ${pcts[i]}%`).join(" · ")}`;
  return (
    <span className="wrx-miner-fp" title={tip}>
      <span className="wrx-miner-fp-bars" aria-hidden="true">
        {pcts.map((v, i) => (
          <i
            key={i}
            style={{
              height: `${Math.max(v > 0 ? 18 : 6, Math.round((v / peak) * 100))}%`,
              background: RANGE_SPECTRUM_COLORS[i],
              opacity: v > 0 ? 0.95 : 0.2,
            }}
          />
        ))}
      </span>
      {archetype && (
        <small className="wrx-miner-fp-tag">
          {ARCHETYPE_META[archetype].label}
        </small>
      )}
    </span>
  );
}

function MinerFormDots({
  form,
  maxDots = 10,
}: {
  form: readonly ("win" | "near" | "loss")[];
  maxDots?: number;
}) {
  if (!form.length) return <span className="wrx-lb-muted">—</span>;
  const shown = form.slice(0, maxDots);
  const wins = shown.filter((f) => f === "win").length;
  const near = shown.filter((f) => f === "near").length;
  return (
    <span
      className="wrx-miner-form"
      role="img"
      aria-label={`${wins} wins in last ${shown.length} rounds`}
      title={`Newest ${shown.length}r form: ${wins} exact${near > 0 ? ` · ${near} near` : ""} · ${shown.length - wins - near} miss`}
    >
      {shown.map((f, i) => (
        <i key={i} className={`is-${f}`} aria-hidden="true" />
      ))}
    </span>
  );
}

/** Smooth Catmull-Rom cubic Bezier SVG path through (x, y) control points. */
function smoothSvgPath(pts: readonly { x: number; y: number }[]): string {
  if (pts.length === 0) return "";
  if (pts.length === 1)
    return `M ${pts[0].x.toFixed(1)} ${pts[0].y.toFixed(1)}`;
  let d = `M ${pts[0].x.toFixed(1)} ${pts[0].y.toFixed(1)}`;
  for (let i = 0; i < pts.length - 1; i++) {
    const p0 = pts[Math.max(0, i - 1)];
    const p1 = pts[i];
    const p2 = pts[i + 1];
    const p3 = pts[Math.min(pts.length - 1, i + 2)];
    const c1x = p1.x + (p2.x - p0.x) / 6;
    const c1y = p1.y + (p2.y - p0.y) / 6;
    const c2x = p2.x - (p3.x - p1.x) / 6;
    const c2y = p2.y - (p3.y - p1.y) / 6;
    d += ` C ${c1x.toFixed(1)} ${c1y.toFixed(1)}, ${c2x.toFixed(1)} ${c2y.toFixed(1)}, ${p2.x.toFixed(1)} ${p2.y.toFixed(1)}`;
  }
  return d;
}

const SUPPLY_DECAY_YEARS = Array.from({ length: 12 }, (_, y) => {
  const annualM = 1.5 * Math.pow(0.95, y);
  const cumM = 30 * (1 - Math.pow(0.95, y + 1));
  const palette = [
    "#F59E0B",
    "#F5A61C",
    "#F2B22E",
    "#EBB93F",
    "#DFBC54",
    "#D1BE69",
    "#C3BF7D",
    "#B6BF8F",
    "#ABBFA0",
    "#A2BCAC",
    "#9AB7B4",
    "#94A3B8",
  ];
  return {
    year: y,
    annualM,
    cumM,
    heightPct: Math.max(22, (annualM / 1.5) * 100),
    color: palette[y],
  };
});

/** 12-step annual WENSAT issuance decay mini-chart (−5%/yr toward 30M hard cap). */
function SupplyDecayMiniChart({ mintedPct }: { mintedPct: number }) {
  const safeMintedPct = Number.isFinite(mintedPct) ? Math.max(0, mintedPct) : 0;
  const activeIdx = SUPPLY_DECAY_YEARS.findIndex(
    (s) => (s.cumM / 30) * 100 >= safeMintedPct,
  );
  const currentYear =
    safeMintedPct > 0
      ? activeIdx >= 0
        ? SUPPLY_DECAY_YEARS[activeIdx].year
        : SUPPLY_DECAY_YEARS[SUPPLY_DECAY_YEARS.length - 1].year
      : 0;
  return (
    <div
      className="wrx-supply-decay"
      title="12-year Satcoin issuance schedule: 1.5M Yr 0 decaying −5%/yr toward 30M hard cap (0% pre-mine)"
    >
      <div className="wrx-supply-decay-head">
        <span>Issuance · −5%/yr</span>
        <b>30M CAP</b>
      </div>
      <div
        className="wrx-supply-decay-bars"
        role="img"
        aria-label="12-step annual WENSAT issuance decay toward 30M cap"
      >
        <i className="wrx-supply-cap-line" aria-hidden="true" />
        {SUPPLY_DECAY_YEARS.map((step) => (
          <div
            key={step.year}
            className="wrx-supply-decay-col"
            title={`Year ${step.year}: ~${step.annualM.toFixed(2)}M WENSAT/yr · ${step.cumM.toFixed(1)}M cumulative (${((step.cumM / 30) * 100).toFixed(0)}% of 30M cap)`}
          >
            <span
              className={
                step.year === currentYear && safeMintedPct >= 0
                  ? "is-current"
                  : undefined
              }
              style={{
                height: `${step.heightPct.toFixed(1)}%`,
                background: `linear-gradient(180deg, ${step.color}, color-mix(in srgb, ${step.color} 42%, transparent))`,
              }}
            />
          </div>
        ))}
      </div>
      <div className="wrx-supply-decay-foot">
        <span>Y0 · 1.5M</span>
        <span>0% pre-mine</span>
        <span>Y11</span>
      </div>
    </div>
  );
}

/** 120x66 180-degree Volatility Arc Gauge calibrated directly to liveOuterBps (matching Market Regime badge). */
function VolatilityArcGauge({
  avgAbsBps,
  outerBps,
  label,
}: {
  avgAbsBps: number | null;
  outerBps: number;
  label: "Calm" | "Normal" | "Volatile" | "—";
}) {
  const safeOuter = Math.max(10, outerBps);
  const maxScale = safeOuter * 1.4;
  const frac =
    avgAbsBps !== null ? Math.max(0, Math.min(1, avgAbsBps / maxScale)) : 0;
  const r = 46;
  const cx = 60;
  const cy = 56;
  const halfCirc = Math.PI * r;
  const dash = halfCirc * frac;
  const strokeCol =
    label === "—"
      ? "var(--wt-muted)"
      : label === "Calm"
        ? "var(--mine-w2-sky)"
        : label === "Volatile"
          ? "var(--mine-w2-neg)"
          : "var(--mine-w2-pos)";
  return (
    <div
      className="wrx-vol-gauge"
      title={
        avgAbsBps !== null
          ? `Avg |10m move|: ${(avgAbsBps / 100).toFixed(2)}% vs outer bound ±${(safeOuter / 100).toFixed(2)}% (${label})`
          : `Waiting for settled rounds · outer bound ±${(safeOuter / 100).toFixed(2)}%`
      }
    >
      <svg
        viewBox="0 0 120 66"
        role="img"
        aria-label={
          avgAbsBps !== null
            ? `10m volatility ${(avgAbsBps / 100).toFixed(2)}%, ${label} regime`
            : "10m volatility unavailable"
        }
      >
        <path
          d={`M ${cx - r} ${cy} A ${r} ${r} 0 0 1 ${cx + r} ${cy}`}
          fill="none"
          stroke="var(--wt-raised-2)"
          strokeWidth="9"
          strokeLinecap="round"
        />
        <path
          d={`M ${cx - r} ${cy} A ${r} ${r} 0 0 1 ${cx + r} ${cy}`}
          fill="none"
          stroke={strokeCol}
          strokeWidth="9"
          strokeLinecap="round"
          strokeDasharray={`${dash.toFixed(2)} ${halfCirc.toFixed(2)}`}
        />
      </svg>
      <div className="wrx-vol-gauge-val">
        <b>{avgAbsBps !== null ? `${(avgAbsBps / 100).toFixed(2)}%` : "—"}</b>
        <span>{label}</span>
      </div>
    </div>
  );
}

/** 124x124 Segmented Radial Yield Flow Donut (90/10 Bootstrap or 72/13/10/5 Graduated). */
function YieldFlowDonut({
  segments,
  totalSol,
  btcTotal,
  hasFlow,
  fallbackSplitLabel,
  hoveredKey,
  onHover,
}: {
  segments: readonly {
    key: string;
    label: string;
    pct: number;
    sol: string;
    color: string;
  }[];
  totalSol: string;
  btcTotal: number;
  hasFlow: boolean;
  fallbackSplitLabel: string;
  hoveredKey: string | null;
  onHover: (k: string | null) => void;
}) {
  const r = 46;
  const circ = 2 * Math.PI * r;
  const gap = 3;
  let offset = 0;
  const activeSeg = segments.find((s) => s.key === hoveredKey) ?? null;
  const ariaSplit = segments.map((s) => `${s.pct}% ${s.label}`).join(", ");
  return (
    <div className="wrx-yield-donut-ring">
      <svg viewBox="0 0 124 124" role="img" aria-label={ariaSplit}>
        <circle
          cx="62"
          cy="62"
          r={r}
          fill="none"
          stroke="var(--wt-raised)"
          strokeWidth="12"
        />
        {segments.map((seg) => {
          const segLen = Math.max(2, (seg.pct / 100) * circ - gap);
          const curOff = offset;
          offset += (seg.pct / 100) * circ;
          const isHov = hoveredKey === seg.key;
          return (
            <circle
              key={seg.key}
              cx="62"
              cy="62"
              r={r}
              fill="none"
              stroke={seg.color}
              strokeWidth={isHov ? 14 : 11.5}
              strokeDasharray={`${segLen.toFixed(2)} ${(circ - segLen).toFixed(2)}`}
              strokeDashoffset={(-curOff).toFixed(2)}
              transform="rotate(-90 62 62)"
              style={{
                cursor: "pointer",
                transition: "stroke-width 140ms ease",
              }}
              onMouseEnter={() => onHover(seg.key)}
              onMouseLeave={() => onHover(null)}
            >
              <title>{`${seg.label}: ${seg.pct}%${hasFlow ? ` (${seg.sol} SOL)` : ""}`}</title>
            </circle>
          );
        })}
      </svg>
      <div className="wrx-yield-donut-center">
        <strong>
          {activeSeg
            ? `${activeSeg.pct}%`
            : hasFlow
              ? `${totalSol} SOL`
              : fallbackSplitLabel}
        </strong>
        <span>
          {activeSeg
            ? activeSeg.label
            : btcTotal > 0
              ? `${formatBtcFloat(btcTotal)} BTC`
              : hasFlow
                ? "routed"
                : segments.length === 2
                  ? "LP / Ops split"
                  : "10 / 5 split"}
        </span>
      </div>
    </div>
  );
}

interface ContractItem {
  label: string;
  address: string;
  revoked?: boolean;
  kind?: "account" | "token";
}

interface ContractGroup {
  title: string;
  items: ContractItem[];
}

export function formatSignedSol(v: number): string {
  if (!Number.isFinite(v) || Math.abs(v) < 1e-9) return "0 SOL";
  const sign = v < 0 ? "−" : "+";
  return `${sign}${formatSolFloat(Math.abs(v), { compact: true })} SOL`;
}

export function formatUsdValue(
  v: number | null | undefined,
  maxFrac = 2,
): string {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) return "—";
  if (v >= 1_000_000) return `$${(v / 1_000_000).toFixed(2)}M`;
  if (v >= 1_000) return `$${(v / 1_000).toFixed(1)}k`;
  if (v >= 1) {
    return `$${v.toLocaleString("en-US", {
      minimumFractionDigits: Math.min(2, maxFrac),
      maximumFractionDigits: Math.min(2, maxFrac),
    })}`;
  }
  return `$${v.toFixed(Math.max(2, maxFrac)).replace(/0+$/, "").replace(/\.$/, "")}`;
}

export function formatCountdownSec(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const m = Math.floor(s / 60);
  const r = s % 60;
  return `${String(m).padStart(2, "0")}:${String(r).padStart(2, "0")}`;
}

const LiveRoundCountdown = memo(function LiveRoundCountdown({
  endsAt,
  fallbackSec,
}: {
  endsAt?: number;
  fallbackSec?: number;
}) {
  const [sec, setSec] = useState<number>(() =>
    endsAt && endsAt > 0
      ? Math.max(0, Math.round(endsAt - Date.now() / 1000))
      : Math.max(0, Math.round(fallbackSec ?? 0)),
  );
  useEffect(() => {
    const compute = () =>
      endsAt && endsAt > 0
        ? Math.max(0, Math.round(endsAt - Date.now() / 1000))
        : Math.max(0, Math.round(fallbackSec ?? 0));
    setSec(compute());
    if (!endsAt || endsAt <= 0) return;
    const t = window.setInterval(() => setSec(compute()), 1000);
    return () => window.clearInterval(t);
  }, [endsAt, fallbackSec]);
  return <>{formatCountdownSec(sec)}</>;
});

function formatRoundTimestamp(sec: number | undefined): string {
  if (!sec || !Number.isFinite(sec) || sec <= 0) return "—";
  const d = new Date(sec * 1000);
  return d.toLocaleString("en-US", {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr || "—";
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

/**
 * Largest-remainder integer normalization summing strictly to 10,000 bps (100%),
 * matching WEN's buildNormalizedCurveParam in RetailLeaderboardPage.tsx.
 */
export function normalizeLargestRemainderBps(counts: number[]): number[] {
  const clean = Array.from({ length: 5 }, (_, i) =>
    Math.max(0, Number(counts[i] ?? 0) || 0),
  );
  const sum = clean.reduce((a, b) => a + b, 0);
  if (sum <= 0) return [2000, 2000, 2000, 2000, 2000];
  // Work in integer percentage points (0..100), then scale to bps (*100) matching WEN 1% steps.
  const exact = clean.map((c) => (c / sum) * 100);
  const floored = exact.map((v) => Math.floor(v));
  let rem = 100 - floored.reduce((a, b) => a + b, 0);
  const order = exact
    .map((v, i) => ({ i, frac: v - floored[i] }))
    .sort((a, b) => b.frac - a.frac || a.i - b.i);
  for (let k = 0; k < rem && k < order.length; k++) {
    floored[order[k].i] += 1;
  }
  return floored.map((pct) => pct * 100);
}

/**
 * Computes a miner's actual observed A–E allocation curve from their settled round entries,
 * matching WEN RetailLeaderboardPage.tsx:722-742.
 */
export function computeObservedMinerCurveBps(
  address: string,
  rounds: LeaderboardRound[],
  fallbackFavorite?: number,
  fallbackRangeStakeSol?: readonly number[],
): number[] {
  const rangeStake = [0, 0, 0, 0, 0];
  let total = 0;
  for (const r of rounds) {
    const entry = r.miners?.find((m) => m.address === address);
    if (!entry) continue;
    const hasRangeSol =
      Array.isArray(entry.rangeStakeSol) &&
      entry.rangeStakeSol.length === 5 &&
      entry.rangeStakeSol.some((v) => v > 0);
    if (hasRangeSol && entry.rangeStakeSol) {
      for (let i = 0; i < 5; i++) {
        const w = Math.max(0, Number(entry.rangeStakeSol[i] || 0));
        rangeStake[i] += w;
        total += w;
      }
      continue;
    }
    const fav = entry.favoriteRange;
    if (typeof fav === "number" && fav >= 0 && fav < 5) {
      const wt = entry.committedSol > 0 ? entry.committedSol : 1;
      rangeStake[fav] += wt;
      total += wt;
    }
  }
  if (total > 0) {
    return normalizeLargestRemainderBps(rangeStake);
  }
  if (
    Array.isArray(fallbackRangeStakeSol) &&
    fallbackRangeStakeSol.length === 5 &&
    fallbackRangeStakeSol.some((v) => v > 0)
  ) {
    return normalizeLargestRemainderBps(
      fallbackRangeStakeSol.map((v) => Math.max(0, Number(v || 0))),
    );
  }
  if (
    typeof fallbackFavorite === "number" &&
    fallbackFavorite >= 0 &&
    fallbackFavorite < 5
  ) {
    const out = [0, 0, 0, 0, 0];
    out[fallbackFavorite] = 10000;
    return out;
  }
  return [2000, 2000, 2000, 2000, 2000];
}

/**
 * Exports all 12 canonical WEN settled-round CSV columns.
 */
export function buildRoundsCsv(rounds: LeaderboardRound[]): string {
  const header =
    "round,start_utc,winning_range,move_bps,inner_bps,outer_bps,pool_sol,miners,win_rate_pct,reward_pool_sol,wensat_issued,btc_won";
  const rows = rounds.map((r) => {
    const startSec = r.start && r.start > 0 ? r.start : r.settledAt - 600;
    const startIso =
      startSec > 0 ? new Date(startSec * 1000).toISOString() : "";
    const winCode =
      r.code ||
      (typeof r.winningRange === "number"
        ? (RANGE_LABELS[r.winningRange] ?? "")
        : "");
    const inner = r.innerBps ?? 5;
    const outer = r.outerBps ?? 20;
    const winPct =
      typeof r.exactWinRateBps === "number"
        ? (r.exactWinRateBps / 100).toFixed(2)
        : "0.00";
    const forf = (r.forfeituresSol ?? 0).toFixed(6);
    const sat = (r.minerSat ?? 0).toFixed(4);
    const btc = (r.minerBtcTotal ?? 0).toFixed(8);
    return [
      r.roundSlot,
      startIso,
      winCode,
      r.moveBps,
      inner,
      outer,
      r.poolSol.toFixed(6),
      r.minerCount,
      winPct,
      forf,
      sat,
      btc,
    ].join(",");
  });
  return [header, ...rows].join("\n");
}

function parseAssetsHashParams(): {
  tab?: AssetSubTab;
  roundSlot?: number;
} {
  if (typeof window === "undefined") return {};
  const raw = window.location.hash || "";
  const qIdx = raw.indexOf("?");
  if (qIdx < 0) return {};
  const sp = new URLSearchParams(raw.slice(qIdx + 1));
  const rawTab = sp.get("tab")?.toLowerCase();
  const tab: AssetSubTab | undefined =
    rawTab === "overview" ||
    rawTab === "miners" ||
    rawTab === "rounds" ||
    rawTab === "addresses"
      ? rawTab
      : undefined;
  const rawRound = Number(sp.get("round"));
  const roundSlot =
    Number.isFinite(rawRound) && rawRound > 0
      ? Math.floor(rawRound)
      : undefined;
  return { tab, roundSlot };
}

function AssetPhaseIcon({ tone, title }: { tone: PhaseTone; title: string }) {
  const path =
    tone === "graduated"
      ? "M9 12l2 2 4-4 M12 3l7 4v5c0 4.5-3 7.5-7 9-4-1.5-7-4.5-7-9V7l7-4z"
      : tone === "bootstrap"
        ? "M13 2L4 14h7l-1 8 9-12h-7l1-8z"
        : "M8 5v14 M16 5v14";
  return (
    <span
      className={`wrx-rail-head-ico mine-assets-phase-ico is-${tone}`}
      role="img"
      title={title}
      aria-label={title}
    >
      <svg
        viewBox="0 0 24 24"
        width="14"
        height="14"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.65"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d={path} />
      </svg>
    </span>
  );
}

function RangeLetter({
  index,
  code,
}: {
  index: number | null | undefined;
  code?: string;
}) {
  if (typeof index !== "number" || index < 0 || index > 4) {
    return <span className="wrx-lb-muted">—</span>;
  }
  const letter = code || RANGE_LABELS[index] || "C";
  return (
    <span
      className="wrx-lb-range-pill"
      style={{ color: RANGE_TEXT_COLORS[index] }}
    >
      {letter}
    </span>
  );
}

interface MineAssetsPageProps {
  leaderboard: LeaderboardResponse | null;
  stats: ProtocolStats | null;
  staking: StakingOverviewResponse | null;
  portfolio: PortfolioResponse | null;
  round?: RoundTelemetry;
  cluster: "devnet" | "mainnet-beta";
  online?: boolean;
  loading?: boolean;
  windowChoice: WindowChoice;
  onWindowChange: (w: WindowChoice) => void;
  onNavigateMine: () => void;
  onNavigateStake: () => void;
  onUseCurve: (weightsBps: number[]) => void;
}

export function MineAssetsPage({
  leaderboard,
  stats,
  staking,
  portfolio,
  round,
  cluster,
  online = true,
  loading = false,
  windowChoice,
  onWindowChange,
  onNavigateMine,
  onNavigateStake,
  onUseCurve,
}: MineAssetsPageProps) {
  const { t } = useUI();
  const initialHash = useMemo(() => parseAssetsHashParams(), []);
  const [subTab, setSubTab] = useState<AssetSubTab>(
    () => initialHash.tab ?? "overview",
  );
  const [minerMode, setMinerMode] = useState<MinerListMode>("winners");
  const [sideMinersMode, setSideMinersMode] = useState<"win" | "vol">("win");
  const [walletFilter, setWalletFilter] = useState("");
  const [rangeFilter, setRangeFilter] = useState<number | null>(null);
  const [selectedRoundSlot, setSelectedRoundSlot] = useState<number | null>(
    () => initialHash.roundSlot ?? null,
  );
  const [selectedAssetId, setSelectedAssetId] = useState("satcoin");
  const [assetModalOpen, setAssetModalOpen] = useState(false);
  const [assetQuery, setAssetQuery] = useState("");
  const [contractsModalOpen, setContractsModalOpen] = useState(false);
  const [inspectedWallet, setInspectedWallet] = useState<string | null>(null);
  const [sharePayload, setSharePayload] = useState<ShareCardPayload | null>(
    null,
  );
  const [copiedAddr, setCopiedAddr] = useState("");
  const [hoveredSeriesIdx, setHoveredSeriesIdx] = useState<number | null>(null);
  const [hoveredRangeIdx, setHoveredRangeIdx] = useState<number | null>(null);
  const [hoveredYieldSeg, setHoveredYieldSeg] = useState<string | null>(null);
  const [utcBlockFilter, setUtcBlockFilter] = useState<number | null>(null);
  const [showAdvancedAnalytics, setShowAdvancedAnalytics] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    const id = window.setInterval(() => setNowMs(Date.now()), 60_000);
    return () => window.clearInterval(id);
  }, []);

  useEffect(() => {
    const onHashChange = () => {
      const parsed = parseAssetsHashParams();
      if (parsed.tab) setSubTab(parsed.tab);
      if (parsed.roundSlot) {
        setSelectedRoundSlot(parsed.roundSlot);
        if (!parsed.tab) setSubTab("rounds");
      }
    };
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, []);

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const myAddress = portfolio?.walletPublicKey ?? "";

  // 0ms client-side window slice from leaderboard.windows (falls back to flat response fields).
  const activeWin = useMemo(() => {
    if (leaderboard?.windows && leaderboard.windows[windowChoice]) {
      return leaderboard.windows[windowChoice];
    }
    if (!leaderboard) return null;
    return {
      window: leaderboard.window,
      volumeSol: leaderboard.volumeSol,
      roundsCount: leaderboard.roundsCount,
      entriesCount: leaderboard.entriesCount ?? 0,
      minersCount: leaderboard.minersCount,
      satAwarded: leaderboard.satAwarded,
      forfeituresSol: leaderboard.forfeituresSol ?? 0,
      winnerFeesSol: 0,
      exactWinStakeSol: 0,
      avgWinRateBps: leaderboard.avgWinRateBps ?? 0,
      rewardRatioBps: leaderboard.rewardRatioBps ?? 0,
      avgPoolSol: leaderboard.avgPoolSol ?? 0,
      avgMinersPerRound: 0,
      minerBtcTotal: leaderboard.minerBtcTotal ?? 0,
      winningRangeCounts: leaderboard.winningRangeCounts ?? [0, 0, 0, 0, 0],
      crowdRangeStakeSol: leaderboard.crowdRangeStakeSol ?? [0, 0, 0, 0, 0],
      series: leaderboard.series ?? [],
      winners: leaderboard.winners ?? leaderboard.miners ?? [],
      active: leaderboard.active ?? leaderboard.miners ?? [],
      missed: leaderboard.missed ?? [],
    };
  }, [leaderboard, windowChoice]);

  const recentRounds = useMemo(() => leaderboard?.rounds ?? [], [leaderboard]);
  const archiveRounds = useMemo(
    () =>
      leaderboard?.roundsArchive && leaderboard.roundsArchive.length > 0
        ? leaderboard.roundsArchive
        : recentRounds,
    [leaderboard, recentRounds],
  );

  // Lifecycle phase (exact 3-tone WEN handling across all 4 phases + paused/offline)
  const phaseNum = stats?.phase ?? 0;
  const isOffline =
    stats?.source === "stopped" ||
    stats?.source === "gated" ||
    phaseNum === 255;
  const isPaused = Boolean(
    stats?.paused || stats?.bootstrapWinddown || phaseNum === 3,
  );
  const isDraining = phaseNum === 2;
  const isBootstrap = !isOffline && phaseNum === 0;
  const isPreGraduation = isBootstrap || isDraining;
  const phaseTone: PhaseTone =
    isPaused || isDraining || isOffline
      ? "paused"
      : isBootstrap
        ? "bootstrap"
        : "graduated";
  const phaseTitle = isOffline
    ? stats?.source === "gated"
      ? "Gated"
      : "Offline"
    : stats?.paused
      ? "Paused"
      : phaseNum === 3 || stats?.bootstrapWinddown
        ? "Wind-down"
        : isDraining
          ? "Draining"
          : isBootstrap
            ? "Bootstrap"
            : `${stats?.phaseName || "Graduated"} · LP Live`;

  // BTC spot with settled-round fallback
  const btcSpotUsd = useMemo(() => {
    if (
      typeof round?.markPriceUsd === "number" &&
      Number.isFinite(round.markPriceUsd) &&
      round.markPriceUsd > 0
    ) {
      return round.markPriceUsd;
    }
    const latestClose = recentRounds[0]?.closePriceUsd;
    if (
      typeof latestClose === "number" &&
      Number.isFinite(latestClose) &&
      latestClose > 0
    ) {
      return latestClose;
    }
    return null;
  }, [round?.markPriceUsd, recentRounds]);

  // Supply & Staking math (1:1 WEN)
  const maxSupplySat = stats?.maxSupplySat ?? 30_000_000;
  const mintedSat = stats?.mintedSat ?? 0;
  const circulatingSupplySat =
    stats?.circulatingSupplySat && stats.circulatingSupplySat > 0
      ? stats.circulatingSupplySat
      : mintedSat;
  const mintedPct =
    maxSupplySat > 0 ? Math.min(100, (mintedSat / maxSupplySat) * 100) : 0;
  const remainingSat = Math.max(0, maxSupplySat - mintedSat);
  const totalStakedSat =
    (staking?.totalActiveSat ?? 0) + (staking?.totalPendingSat ?? 0) ||
    (stats?.totalStakedSat ?? 0);
  const stakedPctOfSupply =
    circulatingSupplySat > 0
      ? Math.min(100, (totalStakedSat / circulatingSupplySat) * 100)
      : (stats?.stakedPct ?? 0);

  // Exact WEN BTC APY calculation (streamEndTs-aware + trailing 24h fallback + live lpMarket.priceUsd)
  const liveApyPct = useMemo(() => {
    const streamRem = staking?.streamRemainingBtc ?? 0;
    const activeSat = staking?.totalActiveSat ?? 0;
    const wensatUsd = stats?.lpMarket?.priceUsd ?? 0;
    if (activeSat <= 0 || !btcSpotUsd || wensatUsd <= 0) {
      return null;
    }
    const nowSec = Math.floor(Date.now() / 1000);
    const obsSec =
      typeof staking?.observedAt === "number" && staking.observedAt > 0
        ? staking.observedAt > 1e12
          ? Math.floor(staking.observedAt / 1000)
          : staking.observedAt
        : nowSec;
    let dailyPoolBtc: number | null = null;
    if (streamRem > 0 && (staking?.streamEndTs ?? 0) > nowSec) {
      const snapRemSec =
        (staking?.streamEndTs ?? 0) > obsSec
          ? (staking?.streamEndTs ?? 0) - obsSec
          : (staking?.streamEndTs ?? 0) - nowSec;
      if (snapRemSec >= 60) dailyPoolBtc = (streamRem * 86_400) / snapRemSec;
    }
    if (dailyPoolBtc === null && archiveRounds.length > 0) {
      let sumBtc = 0;
      for (const r of archiveRounds) {
        const startTs = Number(r.start ?? 0);
        if (startTs <= 0 || nowSec - startTs > 86_400) continue;
        const stSol = r.stakingSolSol ?? 0;
        const mSol = r.minerBtcSolSol ?? 0;
        const mBtc = r.minerBtcTotal ?? 0;
        if (stSol > 0 && mSol > 0 && mBtc > 0) {
          sumBtc += (stSol * mBtc) / mSol;
        }
      }
      if (sumBtc > 0) dailyPoolBtc = sumBtc;
    }
    return computeLiveBtcApyPct({
      dailyPoolBtc,
      activeWensat: activeSat,
      btcUsd: btcSpotUsd,
      wensatUsd,
    });
  }, [
    staking?.streamRemainingBtc,
    staking?.streamEndTs,
    staking?.observedAt,
    staking?.totalActiveSat,
    stats?.lpMarket?.priceUsd,
    btcSpotUsd,
    archiveRounds,
  ]);

  const paidBtc = staking?.totalBtcDistributed ?? 0;
  const stream24hBtc = staking?.streamRemainingBtc ?? 0;
  const queuedStakingSol = staking?.pendingSolForBtc ?? 0;
  const lpBurnedLp =
    staking?.treasuryLpBurned ?? stats?.lpBurnedLp ?? stats?.lpBurnedSol ?? 0;

  // KPI metrics (1:1 WEN)
  const windowVolumeSol = activeWin?.volumeSol ?? 0;
  const crowdWinRatePct = (activeWin?.avgWinRateBps ?? 0) / 100;
  const rewardPoolSol = activeWin?.forfeituresSol ?? 0;
  const rewardRatioPct = (activeWin?.rewardRatioBps ?? 0) / 100;
  const avgPoolSol = activeWin?.avgPoolSol ?? 0;
  const issuedWensat = activeWin?.satAwarded ?? 0;
  const distributedBtc =
    windowChoice === "all"
      ? (activeWin?.minerBtcTotal ?? 0) + paidBtc
      : (activeWin?.minerBtcTotal ?? 0);
  const settledRoundsCount =
    activeWin?.roundsCount ??
    leaderboard?.totalRoundCount ??
    archiveRounds.length;

  // Dynamic bounds label (including historical outer min–max range when varying)
  const dynamicBoundsLabel = useMemo(() => {
    const curInner = round?.innerBps ?? 5;
    const curOuter = round?.outerBps ?? 20;
    const base = `±${(curInner / 100).toFixed(2)}% / ±${(curOuter / 100).toFixed(2)}%`;
    let minOut = Infinity;
    let maxOut = 0;
    for (const r of archiveRounds) {
      const o = r.outerBps ?? 0;
      if (o > 0) {
        if (o < minOut) minOut = o;
        if (o > maxOut) maxOut = o;
      }
    }
    if (Number.isFinite(minOut) && maxOut > 0 && minOut !== maxOut) {
      return `${base} (${(minOut / 100).toFixed(2)}–${(maxOut / 100).toFixed(2)}%)`;
    }
    return base;
  }, [round?.innerBps, round?.outerBps, archiveRounds]);

  // Actual hits vs. crowd stake (exact WEN logic — NO fake 20/20 empty bars!)
  const rangeCompare = useMemo(() => {
    const counts = activeWin?.winningRangeCounts ?? [0, 0, 0, 0, 0];
    const stakes = activeWin?.crowdRangeStakeSol ?? [0, 0, 0, 0, 0];
    const hitSum = counts.reduce((a, b) => a + b, 0);
    const stakeSum = stakes.reduce((a, b) => a + b, 0);
    const hitPcts = counts.map((c) => (hitSum > 0 ? (c / hitSum) * 100 : 0));
    const crowdPcts = stakes.map((s) =>
      stakeSum > 0 ? (s / stakeSum) * 100 : 0,
    );
    const edges = hitPcts.map((h, i) => Math.round(h - crowdPcts[i]));
    const maxPct = Math.max(10, ...hitPcts, ...crowdPcts);
    const hitWeightsBps = normalizeLargestRemainderBps(counts);
    return {
      counts,
      hitSum,
      stakeSum,
      hitPcts,
      crowdPcts,
      edges,
      maxPct,
      hitWeightsBps,
    };
  }, [activeWin]);

  // Volume & Hit Rate 36-bucket series (windowed!)
  const chartSeries = useMemo<LeaderboardSeriesPoint[]>(() => {
    if (activeWin?.series && activeWin.series.length > 0) {
      return activeWin.series;
    }
    return recentRounds
      .slice(0, 36)
      .reverse()
      .map((r) => ({
        startSlot: r.roundSlot,
        endSlot: r.roundSlot,
        startSec: r.start ?? r.settledAt - 600,
        rounds: 1,
        stakeSol: r.poolSol,
        forfeituresSol: r.forfeituresSol ?? 0,
        avgWinRateBps: r.exactWinRateBps ?? 0,
        avgMiners: r.minerCount,
        minerSat: r.minerSat,
        minerBtc: r.minerBtcTotal ?? 0,
      }));
  }, [activeWin?.series, recentRounds]);

  const volChart = useMemo(() => {
    const W = 540;
    const H = 148;
    const padL = 8;
    const padR = 8;
    const padT = 16;
    const padB = 20;
    const plotW = W - padL - padR;
    const plotH = H - padT - padB;
    const n = chartSeries.length;
    const perRoundSol = chartSeries.map((pt) =>
      pt.rounds > 0 ? pt.stakeSol / pt.rounds : pt.stakeSol,
    );
    const maxVol = Math.max(5.5, ...perRoundSol);
    const gateY = padT + plotH * (1 - 5 / maxVol);
    const step = n > 0 ? plotW / n : plotW;
    const barW = Math.max(4, Math.min(18, step * 0.62));
    const bars = chartSeries.map((pt, i) => {
      const solR = perRoundSol[i];
      const cx = padL + i * step + step / 2;
      const barH = solR > 0 ? Math.max(2, (solR / maxVol) * plotH) : 0;
      const y = padT + plotH - barH;
      const winPct = Math.min(100, Math.max(0, pt.avgWinRateBps / 100));
      const winY = padT + plotH * (1 - winPct / 100);
      return {
        pt,
        solR,
        cx,
        x: cx - barW / 2,
        y,
        w: barW,
        h: barH,
        winPct,
        winY,
      };
    });
    const polyline = bars
      .map((b) => `${b.cx.toFixed(1)},${b.winY.toFixed(1)}`)
      .join(" ");
    const avgVol =
      n > 0 ? perRoundSol.reduce((s, v) => s + v, 0) / n : avgPoolSol;
    return {
      W,
      H,
      padL,
      padR,
      padT,
      padB,
      plotH,
      gateY,
      bars,
      polyline,
      avgVol,
    };
  }, [chartSeries, avgPoolSol]);

  // Market Regime over active timeframe sample (exact WEN formula)
  const marketRegime = useMemo(() => {
    const windowCutoffSec =
      windowChoice === "24h"
        ? Math.floor(nowMs / 1000) - 86400
        : windowChoice === "7d"
          ? Math.floor(nowMs / 1000) - 7 * 86400
          : windowChoice === "30d"
            ? Math.floor(nowMs / 1000) - 30 * 86400
            : 0;
    const inWindow =
      windowCutoffSec > 0
        ? archiveRounds.filter((r) => {
            const ts = r.start ?? r.settledAt ?? 0;
            return ts > 0 && ts >= windowCutoffSec;
          })
        : archiveRounds;
    const sample = (windowChoice === "all" ? archiveRounds : inWindow).slice(
      0,
      144,
    );
    const n = sample.length;
    if (n === 0) {
      return {
        n: 0,
        avgAbsBps: null as number | null,
        avgAbsMovePct: null as number | null,
        outerBps: Math.max(10, round?.outerBps ?? 20),
        tailPct: null as number | null,
        gateHits: 0,
        label: "—" as "Calm" | "Normal" | "Volatile" | "—",
        cls: "is-normal",
      };
    }
    const avgAbsBps = sample.reduce((s, r) => s + Math.abs(r.moveBps), 0) / n;
    const winCounts = activeWin?.winningRangeCounts ?? [0, 0, 0, 0, 0];
    const winTotal = winCounts.reduce((a, b) => a + (b || 0), 0);
    const tailPct =
      winTotal > 0
        ? Math.round(((winCounts[0] + winCounts[4]) / winTotal) * 100)
        : Math.round(
            (sample.filter((r) => r.winningRange === 0 || r.winningRange === 4)
              .length /
              n) *
              100,
          );
    const gateHits = sample.filter((r) => r.poolSol >= 5).length;
    const outerBps = Math.max(10, round?.outerBps ?? 20);
    const ratio = avgAbsBps / outerBps;
    const label: "Calm" | "Normal" | "Volatile" =
      ratio < 0.35 ? "Calm" : ratio > 0.85 ? "Volatile" : "Normal";
    const cls =
      label === "Calm"
        ? "is-calm"
        : label === "Volatile"
          ? "is-volatile"
          : "is-normal";
    return {
      n,
      avgAbsBps,
      avgAbsMovePct: avgAbsBps / 100,
      outerBps,
      tailPct,
      gateHits,
      label,
      cls,
    };
  }, [
    archiveRounds,
    activeWin?.winningRangeCounts,
    round?.outerBps,
    windowChoice,
    nowMs,
  ]);

  // 3 ranked global miner lists
  const winnersList = useMemo(
    () => activeWin?.winners ?? [],
    [activeWin?.winners],
  );
  const activeList = useMemo(
    () => activeWin?.active ?? [],
    [activeWin?.active],
  );
  const missedList = useMemo(
    () => activeWin?.missed ?? [],
    [activeWin?.missed],
  );

  // Per-miner curve fingerprint & 10-round form derived purely from already-fetched rounds & leaderboard (0 extra RPC)
  const minerIntelByWallet = useMemo(() => {
    const map = new Map<
      string,
      {
        weights: [number, number, number, number, number];
        pcts: [number, number, number, number, number] | null;
        archetype: StrategyArchetypeId | null;
        form: ("win" | "near" | "loss")[];
      }
    >();
    const ensureRec = (addr: string) => {
      let rec = map.get(addr);
      if (!rec) {
        rec = {
          weights: [0, 0, 0, 0, 0],
          pcts: null,
          archetype: null,
          form: [],
        };
        map.set(addr, rec);
      }
      return rec;
    };
    for (const r of recentRounds) {
      const winRange = typeof r.winningRange === "number" ? r.winningRange : -1;
      for (const rm of r.miners ?? []) {
        if (!rm.address) continue;
        const rec = ensureRec(rm.address);
        const hasRangeSol =
          Array.isArray(rm.rangeStakeSol) &&
          rm.rangeStakeSol.length === 5 &&
          rm.rangeStakeSol.some((v) => v > 0);
        const sel =
          typeof rm.favoriteRange === "number" ? rm.favoriteRange : -1;
        if (hasRangeSol && rm.rangeStakeSol) {
          for (let i = 0; i < 5; i++) {
            rec.weights[i] += Math.max(0, Number(rm.rangeStakeSol[i] || 0));
          }
        } else if (sel >= 0 && sel < 5) {
          rec.weights[sel] += Math.max(0.01, rm.committedSol || 0);
        }
        if (rec.form.length < 10) {
          if (rm.exactHits > 0 || (winRange >= 0 && sel === winRange)) {
            rec.form.push("win");
          } else if (
            winRange >= 0 &&
            sel >= 0 &&
            Math.abs(sel - winRange) === 1
          ) {
            rec.form.push("near");
          } else {
            rec.form.push("loss");
          }
        }
      }
    }
    for (const row of [...winnersList, ...activeList, ...missedList]) {
      if (!row.address) continue;
      const rec = ensureRec(row.address);
      if (rec.weights.reduce((a, b) => a + b, 0) === 0) {
        const hasRowSol =
          Array.isArray(row.rangeStakeSol) &&
          row.rangeStakeSol.length === 5 &&
          row.rangeStakeSol.some((v) => v > 0);
        if (hasRowSol && row.rangeStakeSol) {
          for (let i = 0; i < 5; i++) {
            rec.weights[i] = Math.max(0, Number(row.rangeStakeSol[i] || 0));
          }
        } else {
          const fav =
            typeof row.favoriteRange === "number" ? row.favoriteRange : -1;
          if (fav >= 0 && fav < 5) rec.weights[fav] = 1;
        }
      }
      if (rec.form.length === 0) {
        const w = Math.max(0, row.wins || 0);
        const l = Math.max(0, row.lossRounds ?? Math.max(0, row.rounds - w));
        const tot = w + l;
        if (tot > 0) {
          const slots = Math.min(10, tot);
          const wDots = Math.round((w / tot) * slots);
          const curStreak = Math.min(
            wDots,
            Math.max(0, row.currentStreak ?? 0),
          );
          const restW = Math.max(0, wDots - curStreak);
          const restL = Math.max(0, slots - wDots);
          const built: ("win" | "near" | "loss")[] = [];
          for (let i = 0; i < curStreak; i++) built.push("win");
          for (let i = 0; i < restL; i++) built.push("loss");
          for (let i = 0; i < restW; i++) built.push("win");
          rec.form = built.slice(0, 10);
        }
      }
      rec.pcts = normalize5Pcts(rec.weights);
      rec.archetype = rec.pcts ? classifyCurveArchetype(rec.pcts) : null;
    }
    for (const rec of map.values()) {
      if (!rec.pcts) rec.pcts = normalize5Pcts(rec.weights);
      if (!rec.archetype && rec.pcts) {
        rec.archetype = classifyCurveArchetype(rec.pcts);
      }
    }
    return map;
  }, [recentRounds, winnersList, activeList, missedList]);

  // 1. Crowd Pool vs. Top 10 ROI Smart Money (5-Range A–E Breakdown + Directional Signal)
  const sentimentCompare = useMemo(() => {
    const crowdRaw = activeWin?.crowdRangeStakeSol ?? [0, 0, 0, 0, 0];
    const crowdPcts = normalize5Pcts(crowdRaw);
    const crowdSkew = computeSkewTriplet(crowdRaw);
    const smartWeights = [0, 0, 0, 0, 0];
    let smartCount = 0;
    for (const m of winnersList.slice(0, 10)) {
      const intel = minerIntelByWallet.get(m.address);
      const pcts =
        intel?.pcts ??
        (typeof m.favoriteRange === "number" &&
        m.favoriteRange >= 0 &&
        m.favoriteRange < 5
          ? [0, 1, 2, 3, 4].map((i) => (i === m.favoriteRange ? 100 : 0))
          : null);
      if (!pcts) continue;
      const wSol = Math.max(0.05, m.committedSol || 0);
      for (let i = 0; i < 5; i++) smartWeights[i] += (pcts[i] / 100) * wSol;
      smartCount += 1;
    }
    const smartPcts = normalize5Pcts(smartWeights);
    const smartSkew = computeSkewTriplet(smartWeights);
    const smartWeightsBps =
      smartCount > 0 ? pctsToWeightsBps(smartWeights) : null;

    let signalLabel = "Balanced";
    let signalTone = "is-normal";
    if (crowdSkew && smartSkew) {
      const dCenter = smartSkew.centerPct - crowdSkew.centerPct;
      const dBull = smartSkew.bullPct - crowdSkew.bullPct;
      const dBear = smartSkew.bearPct - crowdSkew.bearPct;
      const maxAbs = Math.max(
        Math.abs(dCenter),
        Math.abs(dBull),
        Math.abs(dBear),
      );
      if (maxAbs < 8) {
        signalLabel =
          smartSkew.bullPct >= smartSkew.bearPct + 12
            ? "Consensus Bullish"
            : smartSkew.bearPct >= smartSkew.bullPct + 12
              ? "Consensus Bearish"
              : "Consensus Balanced";
        signalTone = "is-calm";
      } else if (
        Math.abs(dCenter) >= Math.abs(dBull) &&
        Math.abs(dCenter) >= Math.abs(dBear)
      ) {
        signalLabel = `Smart Money ${dCenter > 0 ? "+" : ""}${dCenter}% Center`;
        signalTone = "is-normal";
      } else if (Math.abs(dBull) >= Math.abs(dBear)) {
        signalLabel = `Smart Money ${dBull > 0 ? "+" : ""}${dBull}% Bullish`;
        signalTone = dBull > 0 ? "is-calm" : "is-volatile";
      } else {
        signalLabel = `Smart Money ${dBear > 0 ? "+" : ""}${dBear}% Bearish`;
        signalTone = dBear > 0 ? "is-volatile" : "is-calm";
      }
    }
    return {
      crowdPcts,
      smartPcts,
      crowdSkew,
      smartSkew,
      smartCount,
      smartWeightsBps,
      signalLabel,
      signalTone,
    };
  }, [activeWin?.crowdRangeStakeSol, winnersList, minerIntelByWallet]);

  // 2. Strategies Used Breakdown
  const strategyBreakdown = useMemo(() => {
    const poolRows = activeList.length > 0 ? activeList : winnersList;
    const buckets = new Map<
      StrategyArchetypeId,
      {
        id: StrategyArchetypeId;
        sol: number;
        miners: number;
        weightedHit: number;
        weightedRoi: number;
        sumCurve: [number, number, number, number, number];
      }
    >();
    let totalSol = 0;
    for (const m of poolRows) {
      const intel = minerIntelByWallet.get(m.address);
      const arch: StrategyArchetypeId = intel?.archetype ?? "wide";
      const sol = Math.max(0.01, m.committedSol || 0);
      const hitPct =
        typeof m.hitRateBps === "number"
          ? m.hitRateBps / 100
          : m.rounds > 0
            ? (m.wins / m.rounds) * 100
            : 0;
      const roiPct =
        typeof m.roiBps === "number"
          ? m.roiBps / 100
          : m.committedSol > 0
            ? (m.netSol / m.committedSol) * 100
            : 0;
      const pcts = intel?.pcts ?? ARCHETYPE_META[arch].curve;
      let b = buckets.get(arch);
      if (!b) {
        b = {
          id: arch,
          sol: 0,
          miners: 0,
          weightedHit: 0,
          weightedRoi: 0,
          sumCurve: [0, 0, 0, 0, 0],
        };
        buckets.set(arch, b);
      }
      b.sol += sol;
      b.miners += 1;
      b.weightedHit += hitPct * sol;
      b.weightedRoi += roiPct * sol;
      for (let i = 0; i < 5; i++) b.sumCurve[i] += (pcts[i] ?? 20) * sol;
      totalSol += sol;
    }
    const items = [...buckets.values()]
      .map((b) => ({
        id: b.id,
        label: ARCHETYPE_META[b.id].label,
        color: ARCHETYPE_META[b.id].color,
        sol: b.sol,
        sharePct: totalSol > 0 ? (b.sol / totalSol) * 100 : 0,
        miners: b.miners,
        avgHitPct: b.sol > 0 ? b.weightedHit / b.sol : 0,
        avgRoiPct: b.sol > 0 ? b.weightedRoi / b.sol : 0,
        weightsBps: pctsToWeightsBps(b.sumCurve),
      }))
      .sort((a, b) => b.sharePct - a.sharePct);
    const bestPerforming =
      [...items].sort(
        (a, b) => b.avgRoiPct - a.avgRoiPct || b.avgHitPct - a.avgHitPct,
      )[0] ?? null;
    return { items, totalSol, bestPerforming };
  }, [activeList, winnersList, minerIntelByWallet]);

  // 3. 24h UTC Volatility & Range Heatmap
  const hourlyHeatmap = useMemo(() => {
    const hours = Array.from({ length: 24 }, (_, h) => ({
      hour: h,
      rounds: 0,
      rangeCounts: [0, 0, 0, 0, 0],
      absMoveSum: 0,
      gateHits: 0,
      stakeSolSum: 0,
    }));
    for (const r of archiveRounds) {
      const startSec = Number(
        r.start && r.start > 0
          ? r.start
          : r.settledAt && r.settledAt > 600
            ? r.settledAt - 600
            : 0,
      );
      if (!Number.isFinite(startSec) || startSec <= 0) continue;
      const h = new Date(startSec * 1000).getUTCHours();
      const slot = hours[h];
      slot.rounds += 1;
      if (
        typeof r.winningRange === "number" &&
        r.winningRange >= 0 &&
        r.winningRange <= 4
      ) {
        slot.rangeCounts[r.winningRange] += 1;
      }
      slot.absMoveSum += Math.abs(r.moveBps || 0);
      if ((r.poolSol || 0) >= 5) slot.gateHits += 1;
      slot.stakeSolSum += r.poolSol || 0;
    }
    const cells = hours.map((h) => {
      let domRange = -1;
      let maxCnt = 0;
      for (let i = 0; i < 5; i++) {
        if (h.rangeCounts[i] > maxCnt) {
          maxCnt = h.rangeCounts[i];
          domRange = i;
        }
      }
      const avgMoveBps = h.rounds > 0 ? h.absMoveSum / h.rounds : 0;
      const calmPct =
        h.rounds > 0 ? Math.round((h.rangeCounts[2] / h.rounds) * 100) : 0;
      const tailPct =
        h.rounds > 0
          ? Math.round(((h.rangeCounts[0] + h.rangeCounts[4]) / h.rounds) * 100)
          : 0;
      const gatePct =
        h.rounds > 0 ? Math.round((h.gateHits / h.rounds) * 100) : 0;
      return { ...h, domRange, avgMoveBps, calmPct, tailPct, gatePct };
    });
    const sessions = [
      { key: "asia", label: "Asia (00–07)", slice: cells.slice(0, 8) },
      { key: "london", label: "London (08–15)", slice: cells.slice(8, 16) },
      { key: "ny", label: "NY (16–23)", slice: cells.slice(16, 24) },
    ].map((s) => {
      const rounds = s.slice.reduce((a, c) => a + c.rounds, 0);
      const absMove = s.slice.reduce((a, c) => a + c.absMoveSum, 0);
      const tails = s.slice.reduce(
        (a, c) => a + c.rangeCounts[0] + c.rangeCounts[4],
        0,
      );
      const gates = s.slice.reduce((a, c) => a + c.gateHits, 0);
      return {
        key: s.key,
        label: s.label,
        rounds,
        avgMovePct: rounds > 0 ? (absMove / rounds / 100).toFixed(2) : "0.00",
        tailPct: rounds > 0 ? Math.round((tails / rounds) * 100) : 0,
        gatePct: rounds > 0 ? Math.round((gates / rounds) * 100) : 0,
      };
    });
    const blocks = Array.from({ length: 12 }, (_, b) => {
      const c0 = cells[b * 2];
      const c1 = cells[b * 2 + 1];
      const rounds = c0.rounds + c1.rounds;
      const rangeCounts = [0, 1, 2, 3, 4].map(
        (r) => c0.rangeCounts[r] + c1.rangeCounts[r],
      );
      const absMoveSum = c0.absMoveSum + c1.absMoveSum;
      const gateHits = c0.gateHits + c1.gateHits;
      const avgMoveBps = rounds > 0 ? absMoveSum / rounds : 0;
      const gatePct = rounds > 0 ? Math.round((gateHits / rounds) * 100) : 0;
      const maxRangeCnt = Math.max(1, ...rangeCounts);
      return {
        block: b,
        startHour: b * 2,
        endHour: b * 2 + 2,
        label: `${String(b * 2).padStart(2, "0")}–${String(b * 2 + 2).padStart(2, "0")} UTC`,
        rounds,
        rangeCounts,
        maxRangeCnt,
        avgMoveBps,
        gatePct,
        session: b < 4 ? "asia" : b < 8 ? "london" : "ny",
      };
    });
    const totalRounds = cells.reduce((a, c) => a + c.rounds, 0);
    return { cells, blocks, sessions, totalRounds };
  }, [archiveRounds]);

  // 4. Forfeiture Yield Flow (90/10 Bootstrap/Draining or 72/13/10/5 Graduated)
  const yieldFlow = useMemo(() => {
    const fSol = Math.max(0, activeWin?.forfeituresSol ?? 0);
    const partSol = (pct: number) =>
      formatSolFloat((fSol * pct) / 100, { compact: true });
    if (isPreGraduation) {
      return {
        totalSol: formatSolFloat(fSol, { compact: true }),
        btcTotal: 0,
        hasFlow: fSol > 0,
        splitHeader: "90 / 10",
        splitCenter: "90/10",
        segments: [
          {
            key: "lp-bootstrap",
            label: "LP Bootstrap",
            pct: 90,
            sol: partSol(90),
            color: "var(--wt-range-e)",
          },
          {
            key: "ops",
            label: "Ops",
            pct: 10,
            sol: partSol(10),
            color: "var(--wt-muted)",
          },
        ],
      };
    }
    return {
      totalSol: formatSolFloat(fSol, { compact: true }),
      btcTotal: activeWin?.minerBtcTotal ?? 0,
      hasFlow: fSol > 0,
      splitHeader: "72 / 13 / 10 / 5",
      splitCenter: "72/13/10/5",
      segments: [
        {
          key: "miners",
          label: "Miner BTC",
          pct: 72,
          sol: partSol(72),
          color: "var(--wt-range-e)",
        },
        {
          key: "stakers",
          label: "Staker BTC",
          pct: 13,
          sol: partSol(13),
          color: "var(--wt-ok)",
        },
        {
          key: "ops",
          label: "Ops",
          pct: 10,
          sol: partSol(10),
          color: "var(--wt-muted)",
        },
        {
          key: "lp",
          label: "LP Burn",
          pct: 5,
          sol: partSol(5),
          color: "var(--wt-coral)",
        },
      ],
    };
  }, [activeWin?.forfeituresSol, activeWin?.minerBtcTotal, isPreGraduation]);

  const visibleMiners = useMemo(() => {
    const base =
      minerMode === "winners"
        ? winnersList
        : minerMode === "active"
          ? activeList
          : missedList;
    const ranked = base.map((m, i) => ({ ...m, __globalRank: i + 1 }));
    const q = walletFilter.trim().toLowerCase();
    if (!q) return ranked;
    return ranked.filter(
      (m) =>
        m.address.toLowerCase().includes(q) ||
        m.shortAddress.toLowerCase().includes(q),
    );
  }, [minerMode, winnersList, activeList, missedList, walletFilter]);

  const sideMiners = useMemo(
    () => (sideMinersMode === "win" ? winnersList : activeList).slice(0, 10),
    [sideMinersMode, winnersList, activeList],
  );

  // User rank strip (checks winners -> #rank, else active -> —)
  const userRankInfo = useMemo(() => {
    if (!myAddress) return null;
    const wIdx = winnersList.findIndex((m) => m.address === myAddress);
    if (wIdx >= 0) {
      return { rank: wIdx + 1, miner: winnersList[wIdx] };
    }
    const aIdx = activeList.findIndex((m) => m.address === myAddress);
    if (aIdx >= 0) {
      return { rank: null as number | null, miner: activeList[aIdx] };
    }
    return null;
  }, [myAddress, winnersList, activeList]);

  // Historical Contrarian Radar (honest window edge, scaled cleanly by maxPct — never saturating!)
  const contrarianRadar = useMemo(() => {
    const maxPct = Math.max(
      1,
      ...rangeCompare.hitPcts,
      ...rangeCompare.crowdPcts,
    );
    const items = RANGE_LABELS.map((code, i) => ({
      idx: i,
      code,
      hitPct: rangeCompare.hitPcts[i] ?? 0,
      crowdPct: rangeCompare.crowdPcts[i] ?? 0,
      edge: rangeCompare.edges[i] ?? 0,
    }));
    const best = [...items].sort((a, b) => b.edge - a.edge)[0] ?? items[2];
    const contrarianRaw = items.map((it) =>
      Math.max(0, it.hitPct + Math.max(0, it.edge) * 1.4),
    );
    const contrarianWeightsBps = normalizeLargestRemainderBps(contrarianRaw);
    return {
      items,
      maxPct,
      topIdx: best.idx,
      contrarianWeightsBps,
      hasData: rangeCompare.hitSum >= 3,
    };
  }, [rangeCompare]);

  // Settled rounds filtering (supports both winning range + 2h UTC block over full archiveRounds!)
  const filteredRounds = useMemo(() => {
    const base = utcBlockFilter !== null ? archiveRounds : recentRounds;
    return base.filter((r) => {
      if (rangeFilter !== null && r.winningRange !== rangeFilter) return false;
      if (utcBlockFilter !== null) {
        const ts = r.start && r.start > 0 ? r.start : r.settledAt;
        if (!ts || ts <= 0) return false;
        const block = Math.min(
          11,
          Math.max(0, Math.floor(new Date(ts * 1000).getUTCHours() / 2)),
        );
        if (block !== utcBlockFilter) return false;
      }
      return true;
    });
  }, [recentRounds, archiveRounds, rangeFilter, utcBlockFilter]);

  const activeRound = useMemo(() => {
    if (selectedRoundSlot !== null) {
      const exact =
        recentRounds.find((r) => r.roundSlot === selectedRoundSlot) ??
        archiveRounds.find((r) => r.roundSlot === selectedRoundSlot);
      if (exact) return exact;
    }
    return filteredRounds[0] ?? recentRounds[0] ?? null;
  }, [selectedRoundSlot, recentRounds, archiveRounds, filteredRounds]);

  // Inspected miner across all pools + real observed A–E curve + recent rounds
  const inspectedMiner = useMemo<LeaderboardMiner | null>(() => {
    if (!inspectedWallet) return null;
    const allPools = [...winnersList, ...activeList, ...missedList];
    const found = allPools.find((m) => m.address === inspectedWallet);
    if (found) return found;
    // Construct summary from round miners if clicked from a round detail row outside top 100
    let roundsCnt = 0;
    let entriesCnt = 0;
    let exactHits = 0;
    let wins = 0;
    let losses = 0;
    let committed = 0;
    let returned = 0;
    let sat = 0;
    let btc = 0;
    let fav: number | undefined;
    for (const r of recentRounds) {
      const rm = r.miners?.find((x) => x.address === inspectedWallet);
      if (!rm) continue;
      roundsCnt++;
      entriesCnt += rm.entries;
      exactHits += rm.exactHits;
      if (rm.exactHits > 0) wins++;
      else losses++;
      committed += rm.committedSol;
      returned += rm.returnedSol;
      sat += rm.earnedSat;
      btc += rm.earnedBtc;
      if (fav === undefined && rm.favoriteRange !== undefined) {
        fav = rm.favoriteRange;
      }
    }
    return {
      address: inspectedWallet,
      shortAddress: shortAddr(inspectedWallet),
      status: wins > 0 ? "winner" : "active",
      rounds: roundsCnt,
      entries: entriesCnt,
      wins,
      lossRounds: losses,
      exactHits,
      hitRateBps:
        entriesCnt > 0 ? Math.round((exactHits / entriesCnt) * 10000) : 0,
      committedSol: committed,
      returnedSol: returned,
      netSol: returned - committed,
      roiBps:
        committed > 0
          ? Math.round(((returned - committed) / committed) * 10000)
          : 0,
      earnedSat: sat,
      earnedBtc: btc,
      favoriteRange: fav,
      lastRoundSlot: recentRounds[0]?.roundSlot ?? 0,
    };
  }, [inspectedWallet, winnersList, activeList, missedList, recentRounds]);

  const inspectedMinerRank = useMemo(() => {
    if (!inspectedWallet) return null;
    const idx = winnersList.findIndex((m) => m.address === inspectedWallet);
    return idx >= 0 ? idx + 1 : null;
  }, [inspectedWallet, winnersList]);

  const inspectedCurveWeights = useMemo(
    () =>
      inspectedWallet
        ? computeObservedMinerCurveBps(
            inspectedWallet,
            recentRounds,
            inspectedMiner?.favoriteRange,
            inspectedMiner?.rangeStakeSol,
          )
        : [2000, 2000, 2000, 2000, 2000],
    [
      inspectedWallet,
      recentRounds,
      inspectedMiner?.favoriteRange,
      inspectedMiner?.rangeStakeSol,
    ],
  );

  const inspectedRecentRounds = useMemo(() => {
    if (!inspectedWallet) return [];
    const list: Array<{
      round: LeaderboardRound;
      entry: NonNullable<LeaderboardRound["miners"]>[number];
    }> = [];
    for (const r of recentRounds) {
      const entry = r.miners?.find((m) => m.address === inspectedWallet);
      if (entry) {
        list.push({ round: r, entry });
        if (list.length >= 20) break;
      }
    }
    return list;
  }, [inspectedWallet, recentRounds]);

  // All 15 Verified Contracts across 3 WEN groups
  const contractGroups = useMemo<ContractGroup[]>(() => {
    const authAddr = stats?.upgradeAuthority ?? "";
    const authRevoked = Boolean(stats?.upgradeAuthorityKnown && !authAddr);
    return [
      {
        title: "Core Program & State",
        items: [
          { label: "Mining Program", address: stats?.programId ?? "" },
          { label: "Ledger Account", address: stats?.ledgerId ?? "" },
          { label: "Runtime State", address: stats?.runtimeAddress ?? "" },
          { label: "Issuance State", address: stats?.issuanceAddress ?? "" },
          {
            label: "Upgrade Authority",
            address: authAddr,
            revoked: authRevoked,
          },
        ],
      },
      {
        title: "Tokens & Liquidity",
        items: [
          {
            label: "WENSAT Mint",
            address: stats?.mintAddress ?? "",
            kind: "token",
          },
          {
            label: "BTC Mint",
            address: stats?.btcMintAddress ?? "",
            kind: "token",
          },
          { label: "WENSAT / SOL LP", address: stats?.poolAddress ?? "" },
          {
            label: "LP SOL Reserve Vault",
            address: stats?.lpSolVaultAddress ?? "",
          },
          {
            label: "LP WENSAT Reserve Vault",
            address: stats?.lpSatVaultAddress ?? "",
          },
        ],
      },
      {
        title: "Treasury & Staking Vaults",
        items: [
          {
            label: "BTC Treasury State",
            address: stats?.treasuryAddress ?? "",
          },
          {
            label: "Miner BTC Payout Vault",
            address: stats?.minerBtcVaultAddress ?? "",
          },
          { label: "Staking State", address: stats?.stakingAddress ?? "" },
          {
            label: "Staking WENSAT Vault",
            address: stats?.stakingVaultAddress ?? "",
          },
          {
            label: "Staking BTC Vault",
            address: stats?.stakingBtcVaultAddress ?? "",
          },
        ],
      },
    ];
  }, [stats]);

  const totalContractsCount = useMemo(
    () => contractGroups.reduce((s, g) => s + g.items.length, 0),
    [contractGroups],
  );

  const quickContracts = useMemo<ContractItem[]>(
    () => [
      { label: "Program", address: stats?.programId ?? "" },
      {
        label: "WENSAT Mint",
        address: stats?.mintAddress ?? "",
        kind: "token",
      },
      { label: "LP", address: stats?.poolAddress ?? "" },
      { label: "Treasury", address: stats?.treasuryAddress ?? "" },
    ],
    [stats],
  );

  // Market list for searchable Markets modal (Satcoin live only — no fake upcoming placeholders!)
  const liveAssets = useMemo(
    () => [
      {
        id: "satcoin",
        name: "Satcoin",
        subtitle: "BTC / USD · 10m",
        ticker: "WENSAT",
        priceText:
          btcSpotUsd !== null
            ? `$${Math.round(btcSpotUsd).toLocaleString("en-US")}`
            : "—",
        volText: `${formatSolFloat(windowVolumeSol, { compact: true })} SOL`,
        winText:
          settledRoundsCount > 0 ? `${crowdWinRatePct.toFixed(1)}%` : "—",
      },
    ],
    [btcSpotUsd, windowVolumeSol, crowdWinRatePct, settledRoundsCount],
  );

  const filteredAssets = useMemo(() => {
    const q = assetQuery.trim().toLowerCase();
    if (!q) return liveAssets;
    return liveAssets.filter(
      (a) =>
        a.name.toLowerCase().includes(q) ||
        a.ticker.toLowerCase().includes(q) ||
        a.subtitle.toLowerCase().includes(q),
    );
  }, [liveAssets, assetQuery]);

  const copyAddress = (addr: string) => {
    if (!addr) return;
    void navigator.clipboard?.writeText(addr);
    setCopiedAddr(addr);
    window.setTimeout(
      () => setCopiedAddr((cur) => (cur === addr ? "" : cur)),
      1800,
    );
  };

  const exportRoundsCsv = () => {
    const csv = buildRoundsCsv(filteredRounds);
    const today = new Date().toISOString().slice(0, 10);
    const blob = new Blob([csv], { type: "text/csv;charset=utf-8;" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `fased-satcoin-rounds-${windowChoice}-${today}.csv`;
    a.click();
    URL.revokeObjectURL(url);
  };

  const jumpToRound = (slot: number) => {
    setSelectedRoundSlot(slot);
    setSubTab("rounds");
    setInspectedWallet(null);
  };

  const openShareCard = (miner: LeaderboardMiner, rank: number | null) => {
    const hitPctVal =
      typeof miner.hitRateBps === "number"
        ? (miner.hitRateBps / 100).toFixed(1)
        : miner.rounds > 0
          ? ((miner.wins / miner.rounds) * 100).toFixed(1)
          : "0.0";
    let cumSat = 0;
    const curvePoints = [...recentRounds]
      .sort((a, b) => Number(a.roundSlot ?? 0) - Number(b.roundSlot ?? 0))
      .flatMap((r) => {
        const m = Array.isArray(r.miners)
          ? r.miners.find((entry) => entry.address === miner.address)
          : null;
        if (!m) return [];
        const sat = Number(m.earnedSat ?? 0);
        cumSat += sat;
        const isHit =
          Number(m.exactHits ?? 0) > 0 || Number(m.exactStakeSol ?? 0) > 0;
        return [{ value: cumSat, isHit }];
      });
    setSharePayload({
      title: "Fased · Satcoin",
      walletShort: miner.shortAddress || shortAddr(miner.address),
      rank,
      rounds: miner.rounds,
      hitPct: `${hitPctVal}%`,
      netSolLabel: formatSignedSol(miner.netSol),
      satLabel: formatSatFloat(miner.earnedSat, { compact: true }),
      btcLabel: `${formatBtcFloat(miner.earnedBtc)} BTC`,
      bestStreak: miner.bestStreak ?? 0,
      clusterLabel: "Solana",
      curvePoints: curvePoints.length >= 2 ? curvePoints : undefined,
    });
  };

  const renderContractRow = (c: ContractItem) => {
    const isCopied = Boolean(c.address) && copiedAddr === c.address;
    const solscanHref = c.address
      ? `https://solscan.io/${c.kind === "token" ? "token" : "account"}/${encodeURIComponent(c.address)}${solscanCluster}`
      : "";
    return (
      <div key={c.label} className="wrx-addr-row">
        <span className="wrx-addr-label">{c.label}</span>
        {c.revoked ? (
          <span className="wrx-addr-revoked">Revoked (immutable)</span>
        ) : c.address ? (
          <div className="wrx-addr-actions">
            <code className="wrx-addr-code mono" title={c.address}>
              {shortAddr(c.address)}
            </code>
            <button
              type="button"
              className={`wrx-icon-btn-sm${isCopied ? " is-copied" : ""}`}
              aria-label={isCopied ? "Copied" : `Copy ${c.label}`}
              title={isCopied ? "Copied" : `Copy ${c.label}`}
              onClick={() => copyAddress(c.address)}
            >
              {isCopied ? (
                <Check size={12} aria-hidden="true" />
              ) : (
                <Copy size={12} aria-hidden="true" />
              )}
            </button>
            <a
              className="wrx-icon-btn-sm"
              href={solscanHref}
              target="_blank"
              rel="noreferrer"
              aria-label={`View ${c.label} on Solscan`}
              title="Solscan"
            >
              <ExternalLink size={12} aria-hidden="true" />
            </a>
          </div>
        ) : (
          <span className="wrx-lb-muted">—</span>
        )}
      </div>
    );
  };

  const hoveredBar =
    hoveredSeriesIdx !== null
      ? (volChart.bars[hoveredSeriesIdx] ?? null)
      : null;

  return (
    <div className="mine-assets-terminal wrx-assets-terminal">
      {/* 1. Compact Asset Topbar (1:1 WEN) */}
      <header className="mine-sub-topbar wrx-assets-topbar">
        <div className="mine-sub-topbar-left">
          <button
            type="button"
            className="mine-asset-picker-btn wrx-assets-picker-btn"
            onClick={() => setAssetModalOpen(true)}
            aria-label="Satcoin — Select asset"
          >
            <img
              src="/wen/sat-icon-small.svg"
              alt=""
              width={22}
              height={22}
              aria-hidden="true"
            />
            <strong>Satcoin</strong>
            <span className="mine-rail-caret" aria-hidden="true">
              ▾
            </span>
          </button>
          <AssetPhaseIcon tone={phaseTone} title={phaseTitle} />
          {btcSpotUsd !== null && (
            <span className="wrx-assets-price-inline" title="Oracle BTC / USD">
              <small className="wrx-proto-muted">BTC</small>
              <b className="mono">
                ${Math.round(btcSpotUsd).toLocaleString("en-US")}
              </b>
            </span>
          )}
        </div>

        <div
          className="wrx-assets-topbar-kpis"
          aria-label="Timeframe economic KPIs"
        >
          <span className="wrx-assets-kpi-item">
            <em>Volume</em>
            <b
              className="mono"
              title={exactFloatTip(windowVolumeSol, 9, "SOL")}
            >
              {formatSolFloat(windowVolumeSol, { compact: true })} SOL
            </b>
          </span>
          <span className="wrx-assets-kpi-item">
            <em>Win rate</em>
            <b className="mono wrx-lb-pos">
              {settledRoundsCount > 0 ? `${crowdWinRatePct.toFixed(1)}%` : "—"}
            </b>
          </span>
          <span className="wrx-assets-kpi-item">
            <em>Reward pool</em>
            <b
              className="mono wrx-kpi-reward"
              title={exactFloatTip(rewardPoolSol, 9, "SOL")}
            >
              {formatSolFloat(rewardPoolSol, { compact: true })} SOL
            </b>
          </span>
          <span className="wrx-assets-kpi-item">
            <em>Distributed</em>
            <b
              className="mono wrx-kpi-btc"
              title={exactFloatTip(distributedBtc, 8, "BTC")}
            >
              {formatBtcFloat(distributedBtc)} BTC
            </b>
          </span>
        </div>

        <div className="mine-sub-topbar-right wrx-assets-topbar-right">
          <div
            className="wrx-proto-toggle"
            role="group"
            aria-label="Timeframe window"
          >
            {(["24h", "7d", "30d", "all"] as const).map((w) => (
              <button
                key={w}
                type="button"
                aria-pressed={windowChoice === w}
                onClick={() => onWindowChange(w)}
              >
                {w === "all" ? t("All") : w}
              </button>
            ))}
          </div>
          <button
            type="button"
            className="wrx-primary wrx-asset-mine-cta"
            onClick={onNavigateMine}
          >
            {t("Mine →")}
          </button>
        </div>
      </header>

      {/* 2. 3-Column Independently Scrollable Terminal Deck (1:1 WEN) */}
      <div
        className="mine-assets-deck mine-assets-deck-3col wrx-assets-deck"
        data-mobile-tab={subTab}
      >
        {/* LEFT COLUMN: Supply | Staking | LP | Contracts + Trust Strip */}
        <aside
          className="mine-assets-left wrx-assets-left"
          aria-label="Asset metrics"
        >
          {/* Supply Card */}
          <article className="wrx-card wrx-asset-left-card">
            <div className="wrx-card-head">
              <h3>{t("Supply")}</h3>
              <span
                className="wrx-lb-muted mono"
                title={`${mintedPct.toFixed(4)}% of 30M cap`}
              >
                {mintedPct > 0 && mintedPct < 0.01
                  ? "<0.01%"
                  : `${mintedPct.toFixed(2)}%`}
              </span>
            </div>
            <div className="wrx-asset-block">
              <div className="wrx-asset-row">
                <span>{t("Minted")}</span>
                <b
                  className="mono"
                  title={exactFloatTip(mintedSat, 9, "WENSAT")}
                >
                  {formatSatFloat(mintedSat, { compact: true })} /{" "}
                  {formatSatFloat(maxSupplySat, { compact: true })} WENSAT
                </b>
              </div>
              <div
                className="wrx-asset-meter-track"
                role="progressbar"
                aria-label="Supply minted percentage"
                aria-valuenow={Number(mintedPct.toFixed(2))}
                aria-valuemin={0}
                aria-valuemax={100}
              >
                <i
                  className="is-minted"
                  style={{
                    width: `${Math.max(mintedSat > 0 ? 1.5 : 0, mintedPct)}%`,
                  }}
                />
                {stakedPctOfSupply > 0 && mintedPct > 0 && (
                  <i
                    className="is-staked"
                    style={{
                      width: `${Math.min(mintedPct, (mintedPct * stakedPctOfSupply) / 100)}%`,
                    }}
                  />
                )}
              </div>
              <div className="wrx-asset-row">
                <span>Remaining</span>
                <b
                  className="mono"
                  title={exactFloatTip(remainingSat, 9, "WENSAT")}
                >
                  {formatSatFloat(remainingSat, { compact: true })} WENSAT
                </b>
              </div>
              <SupplyDecayMiniChart mintedPct={mintedPct} />
            </div>
          </article>

          {/* Staking Card */}
          <article className="wrx-card wrx-asset-left-card">
            <div className="wrx-card-head">
              <h3>Staking</h3>
              <button
                type="button"
                className="wrx-mini-link"
                onClick={onNavigateStake}
              >
                Stake →
              </button>
            </div>
            <div className="wrx-asset-block">
              <dl className="wrx-asset-dl">
                <div>
                  <dt>BTC APY</dt>
                  <dd
                    className={`mono${liveApyPct !== null ? " wrx-lb-pos" : ""}`}
                  >
                    {formatApyPct(liveApyPct)}
                  </dd>
                </div>
                <div>
                  <dt>Staked</dt>
                  <dd
                    className="mono"
                    title={exactFloatTip(totalStakedSat, 9, "WENSAT")}
                  >
                    {formatSatFloat(totalStakedSat, { compact: true })} WENSAT (
                    {stakedPctOfSupply.toFixed(1)}%)
                  </dd>
                </div>
                <div>
                  <dt>Paid</dt>
                  <dd
                    className={`mono${paidBtc > 0 ? " wrx-lb-pos" : ""}`}
                    title={exactFloatTip(paidBtc, 8, "BTC")}
                  >
                    {formatBtcFloat(paidBtc)} BTC
                  </dd>
                </div>
                <div>
                  <dt>24h stream</dt>
                  <dd
                    className="mono"
                    title={exactFloatTip(stream24hBtc, 8, "BTC")}
                  >
                    {formatBtcFloat(stream24hBtc)} BTC
                  </dd>
                </div>
                <div>
                  <dt>Queued</dt>
                  <dd
                    className="mono"
                    title={exactFloatTip(queuedStakingSol, 9, "SOL")}
                  >
                    {formatSolFloat(queuedStakingSol, { compact: true })} SOL
                  </dd>
                </div>
              </dl>
            </div>
          </article>

          {/* LP Card */}
          <article className="wrx-card wrx-asset-left-card">
            <div className="wrx-card-head">
              <h3>LP</h3>
              <div className="wrx-card-head-tools">
                {isPreGraduation && (
                  <span className="wrx-lb-muted">
                    {isDraining ? "Draining" : "Bootstrap"}
                  </span>
                )}
                {stats?.poolAddress && (
                  <a
                    className="wrx-icon-btn-sm"
                    href={`https://solscan.io/account/${encodeURIComponent(stats.poolAddress)}${solscanCluster}`}
                    target="_blank"
                    rel="noreferrer"
                    aria-label="View LP on Solscan"
                    title="View LP on Solscan"
                  >
                    <ExternalLink size={12} aria-hidden="true" />
                  </a>
                )}
              </div>
            </div>
            <div className="wrx-asset-block">
              {stats?.lpMarket?.priceUsd ||
              stats?.lpMarket?.tvlUsd ||
              stats?.lpMarket?.volume24hUsd ? (
                <dl className="wrx-asset-dl wrx-asset-dl-2col">
                  <div>
                    <dt>Price</dt>
                    <dd className="mono">
                      {formatUsdValue(stats?.lpMarket?.priceUsd, 4)}
                    </dd>
                  </div>
                  <div>
                    <dt>TVL</dt>
                    <dd className="mono">
                      {formatUsdValue(stats?.lpMarket?.tvlUsd, 0)}
                    </dd>
                  </div>
                  <div>
                    <dt>24h Vol</dt>
                    <dd className="mono">
                      {formatUsdValue(stats?.lpMarket?.volume24hUsd, 0)}
                    </dd>
                  </div>
                  <div>
                    <dt>Deepened</dt>
                    <dd
                      className="mono"
                      title={exactFloatTip(lpBurnedLp, 9, "LP")}
                    >
                      {formatSolFloat(lpBurnedLp, { compact: true })} LP
                    </dd>
                  </div>
                </dl>
              ) : (
                <dl className="wrx-asset-dl">
                  <div>
                    <dt>Deepened</dt>
                    <dd
                      className="mono"
                      title={exactFloatTip(lpBurnedLp, 9, "LP")}
                    >
                      {formatSolFloat(lpBurnedLp, { compact: true })} LP
                    </dd>
                  </div>
                </dl>
              )}
            </div>
          </article>

          {/* Contracts Card + Trust Strip */}
          <article className="wrx-card wrx-asset-left-card">
            <div className="wrx-card-head">
              <h3>Contracts</h3>
              <button
                type="button"
                className="wrx-mini-link"
                onClick={() => setContractsModalOpen(true)}
              >
                All {totalContractsCount} →
              </button>
            </div>
            <div className="wrx-addr-list">
              {quickContracts.map(renderContractRow)}
            </div>
            <div className="wrx-trust-strip" aria-label="Verification links">
              {stats?.programId && (
                <a
                  href={`https://solscan.io/account/${encodeURIComponent(stats.programId)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  Program ↗
                </a>
              )}
              {stats?.poolAddress && (
                <a
                  href={`https://solscan.io/account/${encodeURIComponent(stats.poolAddress)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  LP ↗
                </a>
              )}
              <a
                href="https://docs.wen.network/security"
                target="_blank"
                rel="noreferrer"
              >
                Security ↗
              </a>
            </div>
          </article>
        </aside>

        {/* CENTER COLUMN: Sticky Sub-Tabs + Analytics / Miners / Rounds / Addresses */}
        <section
          className="mine-assets-mid wrx-assets-mid"
          aria-label="Asset analytics"
        >
          <div className="mine-assets-mid-head wrx-assets-mid-head">
            <div
              className="wrx-proto-toggle wrx-assets-tabs"
              role="tablist"
              aria-label="Asset views"
            >
              <button
                type="button"
                role="tab"
                aria-selected={subTab === "overview"}
                aria-pressed={subTab === "overview"}
                onClick={() => setSubTab("overview")}
              >
                {t("Analytics")}
              </button>
              <button
                type="button"
                role="tab"
                className="wrx-assets-mobile-only-tab"
                aria-selected={subTab === "token"}
                aria-pressed={subTab === "token"}
                onClick={() => setSubTab("token")}
              >
                {t("Token")}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={subTab === "miners"}
                aria-pressed={subTab === "miners"}
                onClick={() => setSubTab("miners")}
              >
                {t("Miners")}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={subTab === "rounds"}
                aria-pressed={subTab === "rounds"}
                onClick={() => setSubTab("rounds")}
              >
                {t("Rounds")}
              </button>
              {subTab === "addresses" && (
                <button
                  type="button"
                  role="tab"
                  aria-selected={true}
                  aria-pressed={true}
                  onClick={() => setSubTab("addresses")}
                >
                  {t("Addresses")}
                </button>
              )}
            </div>

            {subTab === "miners" && (
              <div className="wrx-assets-mid-tools">
                <div
                  className="wrx-proto-toggle"
                  role="group"
                  aria-label="Miner ranking mode"
                >
                  {(
                    [
                      ["winners", "Winners"],
                      ["active", "Active"],
                      ["missed", "Top missed"],
                    ] as const
                  ).map(([id, label]) => (
                    <button
                      key={id}
                      type="button"
                      aria-pressed={minerMode === id}
                      onClick={() => setMinerMode(id)}
                    >
                      {t(label)}
                    </button>
                  ))}
                </div>
                <input
                  type="search"
                  name="wallet-filter"
                  className="wrx-lb-search"
                  placeholder="Filter wallet…"
                  aria-label="Filter wallet address"
                  value={walletFilter}
                  onChange={(e) => setWalletFilter(e.target.value)}
                />
              </div>
            )}

            {subTab === "rounds" && (
              <div className="wrx-assets-mid-tools">
                <button
                  type="button"
                  className="wrx-mini-link"
                  disabled={filteredRounds.length === 0}
                  onClick={exportRoundsCsv}
                >
                  CSV ↓
                </button>
              </div>
            )}
          </div>

          {/* ANALYTICS TAB */}
          {(subTab === "overview" || subTab === "token") && (
            <div className="wrx-assets-overview">
              {/* Actual hits vs. crowd stake */}
              <article className="wrx-card wrx-assets-chart-card">
                <div className="wrx-card-head">
                  <h3>Actual hits vs. crowd stake</h3>
                  {hoveredRangeIdx !== null ? (
                    <span className="wrx-chart-hover-chip">
                      {RANGE_LABELS[hoveredRangeIdx]} ·{" "}
                      {(rangeCompare.hitPcts[hoveredRangeIdx] ?? 0).toFixed(1)}%
                      ({rangeCompare.counts[hoveredRangeIdx] ?? 0}) vs{" "}
                      {(rangeCompare.crowdPcts[hoveredRangeIdx] ?? 0).toFixed(
                        1,
                      )}
                      % ·{" "}
                      {(rangeCompare.edges[hoveredRangeIdx] ?? 0) >= 0
                        ? "+"
                        : ""}
                      {rangeCompare.edges[hoveredRangeIdx] ?? 0}%
                    </span>
                  ) : rangeCompare.hitSum > 0 ? (
                    <div className="wrx-intel-head-actions">
                      {contrarianRadar.hasData && rangeCompare.stakeSum > 0 && (
                        <button
                          type="button"
                          className="wrx-mini-link"
                          title="Load contrarian positive-edge A–E curve into Mine"
                          onClick={() =>
                            onUseCurve(contrarianRadar.contrarianWeightsBps)
                          }
                        >
                          Mine edge →
                        </button>
                      )}
                      <button
                        type="button"
                        className="wrx-mini-link"
                        onClick={() => onUseCurve(rangeCompare.hitWeightsBps)}
                      >
                        Mine hit curve →
                      </button>
                    </div>
                  ) : (
                    <span
                      className="wrx-lb-muted mono"
                      title="Live dynamic A–E range bounds"
                    >
                      {dynamicBoundsLabel}
                    </span>
                  )}
                </div>

                {rangeCompare.hitSum <= 0 && rangeCompare.stakeSum <= 0 ? (
                  <p className="wrx-muted-line">
                    No settled rounds in this timeframe yet.
                  </p>
                ) : (
                  <>
                    <div className="wrx-rc-legend">
                      <span className="wrx-rc-leg-item">
                        <i
                          style={{ background: "var(--wt-range-d)" }}
                          aria-hidden="true"
                        />
                        Actual hits
                      </span>
                      <span className="wrx-rc-leg-item">
                        <i
                          style={{
                            background:
                              "color-mix(in srgb, var(--wt-range-d) 42%, transparent)",
                          }}
                          aria-hidden="true"
                        />
                        Crowd SOL
                      </span>
                      {rangeCompare.stakeSum > 0 && (
                        <span className="wrx-rc-leg-edge">
                          Edge = Hits − Crowd
                        </span>
                      )}
                    </div>

                    <div
                      className="wrx-rc-grid"
                      onMouseLeave={() => setHoveredRangeIdx(null)}
                    >
                      {RANGE_LABELS.map((code, idx) => {
                        const hitPct = rangeCompare.hitPcts[idx];
                        const crowdPct = rangeCompare.crowdPcts[idx];
                        const edge = rangeCompare.edges[idx];
                        const hitH =
                          hitPct > 0
                            ? Math.max(4, (hitPct / rangeCompare.maxPct) * 100)
                            : 0;
                        const crowdH =
                          crowdPct > 0
                            ? Math.max(
                                4,
                                (crowdPct / rangeCompare.maxPct) * 100,
                              )
                            : 0;
                        const barColor =
                          RANGE_SPECTRUM_COLORS[idx] ?? "#6F7889";
                        const isHov = hoveredRangeIdx === idx;
                        const isDim =
                          hoveredRangeIdx !== null && hoveredRangeIdx !== idx;
                        return (
                          <div
                            key={code}
                            className={`wrx-rc-col is-v2${isHov ? " is-hovered" : ""}${isDim ? " is-dim" : ""}`}
                            onMouseEnter={() => setHoveredRangeIdx(idx)}
                          >
                            {rangeCompare.stakeSum > 0 && (
                              <span
                                className={`wrx-rc-edge-pill${edge > 0 ? " is-pos" : edge < 0 ? " is-neg" : ""}`}
                              >
                                {edge > 0
                                  ? `+${edge}%`
                                  : edge < 0
                                    ? `−${Math.abs(edge)}%`
                                    : "0%"}
                              </span>
                            )}
                            <div className="wrx-rc-pair">
                              <div className="wrx-rc-track">
                                {hitH > 0 && (
                                  <i
                                    className="is-hit-bar"
                                    style={{
                                      height: `${hitH.toFixed(1)}%`,
                                      background: `linear-gradient(180deg, ${barColor} 0%, color-mix(in srgb, ${barColor} 68%, transparent) 100%)`,
                                    }}
                                    title={`${code} actual hits: ${hitPct.toFixed(1)}%`}
                                  />
                                )}
                              </div>
                              <div className="wrx-rc-track">
                                {crowdH > 0 && (
                                  <i
                                    className="is-crowd-bar"
                                    style={{
                                      height: `${crowdH.toFixed(1)}%`,
                                      background: `color-mix(in srgb, ${barColor} 40%, transparent)`,
                                    }}
                                    title={`${code} crowd SOL: ${crowdPct.toFixed(1)}%`}
                                  />
                                )}
                              </div>
                            </div>
                            <b
                              className="wrx-rc-letter"
                              style={{ color: RANGE_TEXT_COLORS[idx] }}
                            >
                              {code}
                            </b>
                            <span className="wrx-rc-sub mono">
                              {Math.round(hitPct)}% / {Math.round(crowdPct)}%
                            </span>
                          </div>
                        );
                      })}
                    </div>
                  </>
                )}
              </article>

              {/* Volume & Hit Rate (36-bucket smooth Catmull-Rom + gradient bars + hover chip) */}
              <article className="wrx-card wrx-assets-chart-card">
                <div className="wrx-card-head">
                  <h3>Volume &amp; Hit Rate</h3>
                  {hoveredBar ? (
                    <span className="wrx-chart-hover-chip">
                      #{hoveredBar.pt.startSlot}
                      {hoveredBar.pt.endSlot > hoveredBar.pt.startSlot
                        ? `–#${hoveredBar.pt.endSlot}`
                        : ""}{" "}
                      · {formatSolFloat(hoveredBar.solR)} SOL/r · Hit{" "}
                      {hoveredBar.winPct.toFixed(0)}%
                    </span>
                  ) : (
                    <span className="wrx-lb-muted mono">
                      avg {formatSolFloat(volChart.avgVol)} SOL/r
                    </span>
                  )}
                </div>

                {volChart.bars.length === 0 ? (
                  <p className="wrx-muted-line">
                    No volume history in this timeframe yet.
                  </p>
                ) : (
                  <>
                    <div className="wrx-rc-legend">
                      <span className="wrx-rc-leg-item">
                        <i
                          style={{ background: "var(--wt-range-e)" }}
                          aria-hidden="true"
                        />
                        SOL / round
                      </span>
                      <span className="wrx-rc-leg-item">
                        <i
                          style={{ background: "var(--wt-range-d)" }}
                          aria-hidden="true"
                        />
                        Win rate
                      </span>
                      <span className="wrx-rc-leg-item">
                        <i
                          style={{ background: "var(--wt-range-b)" }}
                          aria-hidden="true"
                        />
                        5 SOL gate
                      </span>
                    </div>

                    <svg
                      viewBox={`0 0 ${volChart.W} ${volChart.H}`}
                      className="wrx-asset-svg wrx-volhit-svg"
                      role="img"
                      aria-label="Volume and hit rate history"
                      onMouseLeave={() => setHoveredSeriesIdx(null)}
                    >
                      <defs>
                        <linearGradient
                          id="wrx-vol-bar-grad"
                          x1="0"
                          y1="0"
                          x2="0"
                          y2="1"
                        >
                          <stop
                            offset="0%"
                            stopColor="var(--wt-range-e)"
                            stopOpacity="0.88"
                          />
                          <stop
                            offset="100%"
                            stopColor="var(--wt-range-e)"
                            stopOpacity="0.22"
                          />
                        </linearGradient>
                      </defs>
                      {/* 5 SOL issuance gate dashed line + inline terracotta label */}
                      <line
                        x1={volChart.padL}
                        x2={volChart.W - volChart.padR}
                        y1={volChart.gateY}
                        y2={volChart.gateY}
                        stroke="var(--wt-range-b)"
                        strokeWidth={1}
                        strokeDasharray="3 3"
                        opacity={0.75}
                      />
                      <text
                        x={volChart.W - volChart.padR}
                        y={Math.max(11, volChart.gateY - 4)}
                        textAnchor="end"
                        fill="var(--mine-range-b-text, var(--wt-range-b))"
                        fontSize="9.5"
                        fontWeight="600"
                      >
                        5 SOL gate
                      </text>

                      {/* Baseline axis */}
                      <line
                        x1={volChart.padL}
                        x2={volChart.W - volChart.padR}
                        y1={volChart.padT + volChart.plotH}
                        y2={volChart.padT + volChart.plotH}
                        stroke="var(--wt-border)"
                        strokeWidth={1}
                      />

                      {/* Hover crosshair */}
                      {hoveredBar && (
                        <line
                          x1={hoveredBar.cx}
                          x2={hoveredBar.cx}
                          y1={volChart.padT}
                          y2={volChart.padT + volChart.plotH}
                          stroke="var(--wt-border-strong)"
                          strokeWidth={1}
                          strokeDasharray="2 2"
                        />
                      )}

                      {/* Vertical gradient volume bars */}
                      {volChart.bars.map((b, i) => {
                        const isHov = hoveredSeriesIdx === i;
                        return (
                          <g
                            key={`${b.pt.startSlot}-${b.pt.endSlot}`}
                            onMouseEnter={() => setHoveredSeriesIdx(i)}
                            onClick={() => jumpToRound(b.pt.endSlot)}
                            style={{ cursor: "pointer" }}
                          >
                            <rect
                              x={b.x}
                              y={volChart.padT}
                              width={b.w}
                              height={volChart.plotH}
                              fill="transparent"
                            />
                            {b.h > 0 && (
                              <rect
                                x={b.x}
                                y={b.y}
                                width={b.w}
                                height={b.h}
                                rx={2.5}
                                fill="url(#wrx-vol-bar-grad)"
                                opacity={isHov ? 1 : 0.72}
                              />
                            )}
                            <title>
                              {`#${b.pt.startSlot}${b.pt.endSlot > b.pt.startSlot ? `–#${b.pt.endSlot}` : ""} · ${formatSolFloat(b.solR)} SOL/r · Total ${formatSolFloat(b.pt.stakeSol)} SOL · Hit ${b.winPct.toFixed(1)}% · ${b.pt.avgMiners.toFixed(1)} miners`}
                            </title>
                          </g>
                        );
                      })}

                      {/* Smooth Catmull-Rom win-rate spline + glowing hover halo */}
                      {volChart.bars.length > 1 && (
                        <path
                          d={smoothSvgPath(
                            volChart.bars.map((b) => ({ x: b.cx, y: b.winY })),
                          )}
                          fill="none"
                          stroke="var(--wt-range-d)"
                          strokeWidth={2}
                          strokeLinejoin="round"
                          strokeLinecap="round"
                        />
                      )}
                      {volChart.bars.map((b, i) => (
                        <circle
                          key={`dot-${b.pt.startSlot}-${b.pt.endSlot}`}
                          cx={b.cx}
                          cy={b.winY}
                          r={hoveredSeriesIdx === i ? 4.2 : 2.5}
                          fill="var(--wt-range-d)"
                          stroke={
                            hoveredSeriesIdx === i
                              ? "var(--wt-surface)"
                              : "none"
                          }
                          strokeWidth={1.5}
                          pointerEvents="none"
                        />
                      ))}

                      {/* Edge slot labels */}
                      <text
                        x={volChart.padL}
                        y={volChart.H - 4}
                        fill="var(--wt-muted)"
                        fontSize="10"
                      >
                        #{volChart.bars[0].pt.startSlot}
                      </text>
                      <text
                        x={volChart.W - volChart.padR}
                        y={volChart.H - 4}
                        textAnchor="end"
                        fill="var(--wt-muted)"
                        fontSize="10"
                      >
                        #{volChart.bars[volChart.bars.length - 1].pt.endSlot}
                      </text>
                    </svg>
                  </>
                )}
              </article>

              {/* Market Regime Card + 120×66 Volatility Arc Gauge */}
              <article className="wrx-card wrx-assets-chart-card">
                <div className="wrx-card-head">
                  <h3>Market Regime</h3>
                  <span className={`wrx-regime-tag ${marketRegime.cls}`}>
                    {marketRegime.label}
                  </span>
                </div>
                <div className="wrx-regime-body">
                  <VolatilityArcGauge
                    avgAbsBps={marketRegime.avgAbsBps}
                    outerBps={marketRegime.outerBps}
                    label={marketRegime.label}
                  />
                  <div className="wrx-regime-stats">
                    <div>
                      <span>Avg |10m move|</span>
                      <b className="mono">
                        {marketRegime.avgAbsMovePct !== null
                          ? `${marketRegime.avgAbsMovePct.toFixed(2)}%`
                          : "—"}
                      </b>
                    </div>
                    <div>
                      <span>Tail rate (A+E)</span>
                      <b className="mono">
                        {marketRegime.tailPct !== null
                          ? `${marketRegime.tailPct}%`
                          : "—"}
                      </b>
                    </div>
                    <div>
                      <span>5 SOL gate</span>
                      <b className="mono">
                        {marketRegime.gateHits} / {marketRegime.n}
                      </b>
                    </div>
                    <div>
                      <span>Issued</span>
                      <b
                        className="mono"
                        title={exactFloatTip(issuedWensat, 9, "WENSAT")}
                      >
                        {formatSatFloat(issuedWensat, { compact: true })} WENSAT
                      </b>
                    </div>
                  </div>
                </div>
                {recentRounds.length > 0 && (
                  <div
                    className="wrx-outcome-ribbon"
                    role="group"
                    aria-label="Recent round outcome chips"
                  >
                    {recentRounds.slice(0, 24).map((r) => {
                      const hasRange =
                        typeof r.winningRange === "number" &&
                        r.winningRange >= 0 &&
                        r.winningRange <= 4;
                      const idx = hasRange ? r.winningRange! : null;
                      const accent =
                        idx !== null ? RANGE_SPECTRUM_COLORS[idx] : undefined;
                      const textCol =
                        idx !== null
                          ? RANGE_TEXT_COLORS[idx]
                          : "var(--wt-muted)";
                      return (
                        <button
                          key={r.roundSlot}
                          type="button"
                          className="wrx-outcome-chip"
                          style={
                            accent
                              ? {
                                  color: textCol,
                                  background: `color-mix(in srgb, ${accent} 16%, transparent)`,
                                }
                              : undefined
                          }
                          title={`Round #${r.roundSlot} · ${idx !== null ? RANGE_LABELS[idx] : "—"} (${r.moveBps >= 0 ? "+" : ""}${(r.moveBps / 100).toFixed(2)}%)`}
                          onClick={() => jumpToRound(r.roundSlot)}
                        >
                          {idx !== null ? r.code || RANGE_LABELS[idx] : "—"}
                        </button>
                      );
                    })}
                  </div>
                )}
              </article>

              {/* Crowd Pool vs. Top 10 ROI (+ Strategies Used behind Advanced toggle) */}
              <div
                className={
                  showAdvancedAnalytics ? "wrx-assets-intel-grid" : undefined
                }
              >
                <article
                  className="wrx-card wrx-assets-chart-card wrx-sentiment-card"
                  aria-label="Crowd Pool vs Top 10 ROI"
                >
                  <div className="wrx-card-head">
                    <h3>
                      Crowd vs. Top{" "}
                      {sentimentCompare.smartCount > 0
                        ? sentimentCompare.smartCount
                        : 10}{" "}
                      ROI
                    </h3>
                    <div className="wrx-intel-head-actions">
                      {sentimentCompare.smartWeightsBps && onUseCurve && (
                        <button
                          type="button"
                          className="wrx-mini-link"
                          title="Load Top ROI miners' weighted A–E curve into Mine"
                          onClick={() =>
                            onUseCurve(sentimentCompare.smartWeightsBps!)
                          }
                        >
                          Mine Top{" "}
                          {sentimentCompare.smartCount > 0
                            ? sentimentCompare.smartCount
                            : 10}{" "}
                          →
                        </button>
                      )}
                    </div>
                  </div>
                  {sentimentCompare.crowdPcts ? (
                    (() => {
                      const crowd = sentimentCompare.crowdPcts;
                      const smart = sentimentCompare.smartPcts;
                      const maxVal = Math.max(35, ...crowd, ...(smart ?? [0]));
                      return (
                        <div className="wrx-crowd-roi-wrap">
                          <div className="wrx-crowd-roi-legend">
                            <span
                              className={`wrx-regime-tag ${sentimentCompare.signalTone} wrx-crowd-roi-sig`}
                            >
                              {sentimentCompare.signalLabel}
                            </span>
                            <span>
                              <i className="is-crowd" />
                              Crowd
                            </span>
                            {smart && (
                              <span>
                                <i className="is-smart" />
                                Top {sentimentCompare.smartCount}
                              </span>
                            )}
                          </div>
                          <div className="wrx-crowd-roi-rows">
                            {RANGE_LABELS.map((letter, i) => {
                              const cPct = crowd[i] ?? 0;
                              const sPct = smart ? (smart[i] ?? 0) : null;
                              const delta = sPct !== null ? sPct - cPct : 0;
                              const smartHighlight =
                                sPct !== null && sPct > cPct + 3;
                              const tip =
                                sPct !== null
                                  ? `Range ${letter}: Top ${sentimentCompare.smartCount} ROI ${sPct}% vs Crowd ${cPct}% (${delta >= 0 ? "+" : ""}${delta}% skew)`
                                  : `Range ${letter}: Crowd Pool ${cPct}%`;
                              return (
                                <div
                                  key={letter}
                                  className="wrx-crowd-roi-row"
                                  title={tip}
                                >
                                  <span
                                    className="wrx-crowd-roi-rng"
                                    style={{ color: RANGE_TEXT_COLORS[i] }}
                                  >
                                    {letter}
                                  </span>
                                  <div className="wrx-crowd-roi-tracks">
                                    <div
                                      className="wrx-crowd-roi-bar is-crowd"
                                      style={{
                                        width: `${Math.max(cPct > 0 ? 4 : 0, (cPct / maxVal) * 100)}%`,
                                      }}
                                    />
                                    {sPct !== null && (
                                      <div
                                        className={`wrx-crowd-roi-bar is-smart ${i >= 3 ? "is-bull" : "is-cool"}`}
                                        style={{
                                          width: `${Math.max(sPct > 0 ? 4 : 0, (sPct / maxVal) * 100)}%`,
                                        }}
                                      />
                                    )}
                                  </div>
                                  <span
                                    className={`wrx-crowd-roi-pct${smartHighlight ? " is-smart-hi" : ""}`}
                                  >
                                    {sPct !== null ? `${sPct}%` : `${cPct}%`}
                                  </span>
                                </div>
                              );
                            })}
                          </div>
                        </div>
                      );
                    })()
                  ) : windowChoice !== "all" &&
                    (leaderboard?.totalRoundCount ?? archiveRounds.length) >
                      0 ? (
                    <div
                      className="wrx-muted-line"
                      style={{
                        display: "flex",
                        alignItems: "center",
                        justifyContent: "space-between",
                        gap: 10,
                        flexWrap: "wrap",
                      }}
                    >
                      <span>No miner entries in this timeframe.</span>
                      <button
                        type="button"
                        className="wrx-mini-link"
                        onClick={() =>
                          onWindowChange(
                            (leaderboard?.windows?.["7d"]?.entriesCount ?? 0) >
                              0
                              ? "7d"
                              : "all",
                          )
                        }
                      >
                        Switch to{" "}
                        {(leaderboard?.windows?.["7d"]?.entriesCount ?? 0) > 0
                          ? "7d"
                          : "All"}{" "}
                        →
                      </button>
                    </div>
                  ) : (
                    <p className="wrx-muted-line">
                      Waiting for settled rounds to compute sentiment.
                    </p>
                  )}
                </article>

                {showAdvancedAnalytics && (
                  <article
                    className="wrx-card wrx-assets-chart-card wrx-strat-mix-card"
                    aria-label="Strategies Used Breakdown"
                  >
                    <div className="wrx-card-head">
                      <h3>Strategies Used</h3>
                      {strategyBreakdown.bestPerforming && onUseCurve && (
                        <button
                          type="button"
                          className="wrx-mini-link"
                          title={`Load top-performing ${strategyBreakdown.bestPerforming.label} curve (${strategyBreakdown.bestPerforming.avgRoiPct >= 0 ? "+" : ""}${strategyBreakdown.bestPerforming.avgRoiPct.toFixed(1)}% ROI)`}
                          onClick={() =>
                            onUseCurve(
                              strategyBreakdown.bestPerforming!.weightsBps,
                            )
                          }
                        >
                          Load {strategyBreakdown.bestPerforming.label} →
                        </button>
                      )}
                    </div>
                    {strategyBreakdown.items.length > 0 ? (
                      <>
                        <div
                          className="wrx-stacked-bar is-lg"
                          role="img"
                          aria-label="Observed strategy share by SOL"
                        >
                          {strategyBreakdown.items.map((it) => (
                            <span
                              key={it.id}
                              style={{
                                width: `${Math.max(2, it.sharePct)}%`,
                                background: it.color,
                              }}
                              title={`${it.label}: ${it.sharePct.toFixed(1)}% SOL · ${it.miners} miners · ${it.avgHitPct.toFixed(1)}% hit`}
                            />
                          ))}
                        </div>
                        <div className="wrx-strat-mix-list">
                          {strategyBreakdown.items.map((it) => (
                            <div key={it.id} className="wrx-strat-mix-row">
                              <span className="wrx-strat-mix-name">
                                <i
                                  style={{ background: it.color }}
                                  aria-hidden="true"
                                />
                                <b>{it.label}</b>
                                <small>{it.miners}</small>
                              </span>
                              <span className="wrx-strat-mix-share mono">
                                {it.sharePct.toFixed(0)}% SOL
                              </span>
                              <span className="wrx-strat-mix-hit mono">
                                {it.avgHitPct.toFixed(1)}% hit
                              </span>
                              <span
                                className={`mono ${it.avgRoiPct >= 0 ? "wrx-lb-pos" : "wrx-lb-neg"}`}
                              >
                                {it.avgRoiPct >= 0 ? "+" : ""}
                                {it.avgRoiPct.toFixed(1)}%
                              </span>
                              {onUseCurve && (
                                <button
                                  type="button"
                                  className="wrx-strat-mix-go"
                                  title={`Load ${it.label} curve in Mine`}
                                  onClick={() => onUseCurve(it.weightsBps)}
                                >
                                  Mine →
                                </button>
                              )}
                            </div>
                          ))}
                        </div>
                      </>
                    ) : (
                      <p className="wrx-muted-line">
                        No observed strategy distribution yet.
                      </p>
                    )}
                  </article>
                )}
              </div>

              <div className="wrx-assets-advanced-bar">
                <button
                  type="button"
                  className="wrx-mini-link"
                  aria-expanded={showAdvancedAnalytics}
                  onClick={() => setShowAdvancedAnalytics((v) => !v)}
                >
                  {showAdvancedAnalytics
                    ? "Hide Strategies Used"
                    : "Show Strategies Used"}
                </button>
              </div>

              {/* Yield Flow (124×124 Radial Donut 72 / 13 / 10 / 5) */}
              <article
                className="wrx-card wrx-assets-chart-card wrx-yield-flow-card"
                aria-label="Protocol Yield Flow"
              >
                <div className="wrx-card-head">
                  <h3>Yield Flow</h3>
                  <span className="mono wrx-lb-muted">
                    {yieldFlow.hasFlow
                      ? `${yieldFlow.totalSol} SOL`
                      : yieldFlow.splitHeader}
                    {yieldFlow.btcTotal > 0
                      ? ` · ${formatBtcFloat(yieldFlow.btcTotal)} BTC`
                      : ""}
                  </span>
                </div>
                <div className="wrx-yield-donut-layout">
                  <YieldFlowDonut
                    segments={yieldFlow.segments}
                    totalSol={yieldFlow.totalSol}
                    btcTotal={yieldFlow.btcTotal}
                    hasFlow={yieldFlow.hasFlow}
                    fallbackSplitLabel={yieldFlow.splitCenter}
                    hoveredKey={hoveredYieldSeg}
                    onHover={setHoveredYieldSeg}
                  />
                  <div className="wrx-yield-flow-legend is-donut">
                    {yieldFlow.segments.map((seg) => (
                      <div
                        key={seg.key}
                        className={`wrx-yield-flow-item${hoveredYieldSeg === seg.key ? " is-active" : ""}`}
                        onMouseEnter={() => setHoveredYieldSeg(seg.key)}
                        onMouseLeave={() => setHoveredYieldSeg(null)}
                      >
                        <span>
                          <i
                            style={{ background: seg.color }}
                            aria-hidden="true"
                          />
                          {seg.label}
                        </span>
                        <b className="mono">
                          {seg.pct}%
                          {yieldFlow.hasFlow ? (
                            <small> · {seg.sol} SOL</small>
                          ) : null}
                        </b>
                      </div>
                    ))}
                  </div>
                </div>
              </article>

              {/* Vivid 5×12 (2h UTC) Volatility & Range Heatmap -> Filters Rounds Archive */}
              {hourlyHeatmap.totalRounds > 0 && (
                <article
                  className="wrx-card wrx-assets-chart-card wrx-proto-heatmap-card"
                  aria-label="24h UTC Volatility and Range Heatmap"
                >
                  <div className="wrx-card-head">
                    <h3>24h UTC Volatility Heatmap</h3>
                    <span
                      className="mono wrx-lb-muted"
                      title="Settled rounds across the recent round archive grouped by UTC hour"
                    >
                      last {hourlyHeatmap.totalRounds} rounds
                    </span>
                  </div>
                  {(() => {
                    const utcNow = new Date(nowMs);
                    const utcSweepPct =
                      ((utcNow.getUTCHours() + utcNow.getUTCMinutes() / 60) /
                        24) *
                      100;
                    const rowOrder = [4, 3, 2, 1, 0]; // E down to A
                    const tileColor = (session: string, rangeIdx: number) => {
                      if (session === "ny") {
                        if (rangeIdx === 4) return "#38BDF8";
                        if (rangeIdx === 0) return "#E5476A";
                        if (rangeIdx === 3 || rangeIdx === 1) return "#E8A849";
                        return "#8B7CF6";
                      }
                      if (session === "london") {
                        if (rangeIdx === 3 || rangeIdx === 1) return "#2FB88C";
                        if (rangeIdx === 2) return "#38BDF8";
                        return "#6C8CFF";
                      }
                      if (rangeIdx === 2) return "#8B7CF6";
                      if (rangeIdx === 3 || rangeIdx === 1) return "#6C8CFF";
                      return "#5E677A";
                    };
                    return (
                      <div className="wrx-hm2-wrap">
                        <div className="wrx-hm2-matrix">
                          <div className="wrx-hm2-labels" aria-hidden="true">
                            {rowOrder.map((ri) => (
                              <span
                                key={ri}
                                style={{ color: RANGE_TEXT_COLORS[ri] }}
                              >
                                {RANGE_LABELS[ri]}
                              </span>
                            ))}
                          </div>
                          <div className="wrx-hm2-grid-box">
                            <div
                              className="wrx-hm2-grid"
                              role="group"
                              aria-label="24-hour UTC range hit heatmap across 12 two-hour windows"
                            >
                              {rowOrder.map((ri) =>
                                hourlyHeatmap.blocks.map((blk) => {
                                  const cnt = blk.rangeCounts[ri] ?? 0;
                                  const share =
                                    blk.rounds > 0 ? cnt / blk.rounds : 0;
                                  const rel =
                                    blk.rounds > 0 ? cnt / blk.maxRangeCnt : 0;
                                  const alpha =
                                    blk.rounds === 0
                                      ? 0.08
                                      : cnt === 0
                                        ? 0.14
                                        : Math.max(
                                            0.28,
                                            Math.min(0.95, 0.24 + rel * 0.7),
                                          );
                                  const col = tileColor(blk.session, ri);
                                  const tip =
                                    blk.rounds > 0
                                      ? `${blk.label} · Range ${RANGE_LABELS[ri]}: ${cnt}/${blk.rounds} rounds (${Math.round(share * 100)}%) · Avg ±${(blk.avgMoveBps / 100).toFixed(2)}% · Gate ${blk.gatePct}%`
                                      : `${blk.label} · No settled rounds yet`;
                                  const isFiltered =
                                    utcBlockFilter === blk.block &&
                                    (rangeFilter === null ||
                                      rangeFilter === ri);
                                  return (
                                    <button
                                      key={`${ri}-${blk.block}`}
                                      type="button"
                                      disabled={blk.rounds === 0}
                                      className={`wrx-hm2-cell${cnt > 0 ? " has-hit" : ""}${isFiltered ? " is-filtered" : ""}`}
                                      style={
                                        {
                                          "--hm-col": col,
                                          "--hm-op": alpha,
                                        } as React.CSSProperties
                                      }
                                      aria-label={tip}
                                      title={tip}
                                      onClick={() => {
                                        if (blk.rounds <= 0) return;
                                        setUtcBlockFilter(blk.block);
                                        setRangeFilter(cnt > 0 ? ri : null);
                                        setSubTab("rounds");
                                      }}
                                    />
                                  );
                                }),
                              )}
                            </div>
                            <div
                              className="wrx-hm2-sweep"
                              style={{ left: `${utcSweepPct.toFixed(2)}%` }}
                              aria-hidden="true"
                            />
                          </div>
                        </div>
                        <div className="wrx-hm2-axis" aria-hidden="true">
                          <span>00h ASIA</span>
                          <span>08h LONDON</span>
                          <span>16h NEW YORK · 24h UTC</span>
                        </div>
                      </div>
                    );
                  })()}
                  <div className="wrx-proto-hm-sessions">
                    {hourlyHeatmap.sessions.map((s) => (
                      <div key={s.key} className="wrx-proto-hm-sess">
                        <b>{s.label}</b>
                        <span className="mono">
                          Avg ±{s.avgMovePct}% · Tails {s.tailPct}% · Gate{" "}
                          {s.gatePct}%
                        </span>
                      </div>
                    ))}
                  </div>
                </article>
              )}
            </div>
          )}

          {/* MINERS TAB */}
          {subTab === "miners" && (
            <div className="wrx-assets-miners-tab">
              {userRankInfo && (
                <div className="wrx-user-rank-strip">
                  <div className="wrx-user-rank-left">
                    <b className="mono">
                      {userRankInfo.rank !== null
                        ? `#${userRankInfo.rank}`
                        : "—"}
                    </b>
                    <span className="wrx-tab-count">You</span>
                    <button
                      type="button"
                      className="wrx-wallet-link mono"
                      onClick={() =>
                        setInspectedWallet(userRankInfo.miner.address)
                      }
                    >
                      {userRankInfo.miner.shortAddress}
                    </button>
                  </div>
                  <div className="wrx-user-rank-metrics mono">
                    <span>
                      {(
                        (userRankInfo.miner.hitRateBps ??
                          (userRankInfo.miner.rounds > 0
                            ? (userRankInfo.miner.wins /
                                userRankInfo.miner.rounds) *
                              10000
                            : 0)) / 100
                      ).toFixed(1)}
                      % hit
                    </span>
                    <span>
                      {userRankInfo.miner.wins}W/
                      {userRankInfo.miner.lossRounds ??
                        Math.max(
                          0,
                          userRankInfo.miner.rounds - userRankInfo.miner.wins,
                        )}
                      L
                    </span>
                    {(() => {
                      const uStake = userRankInfo.miner.committedSol;
                      const uNet = userRankInfo.miner.netSol;
                      const uRetPct =
                        uStake > 0
                          ? Math.max(
                              0,
                              Math.min(100, ((uStake + uNet) / uStake) * 100),
                            )
                          : null;
                      return uRetPct !== null ? (
                        <span
                          className={uRetPct >= 95 ? "wrx-lb-pos" : undefined}
                          title={`${formatSignedSol(uNet)} net SOL`}
                        >
                          {uRetPct.toFixed(1)}% SOL
                        </span>
                      ) : (
                        <span
                          className={
                            uNet > 0
                              ? "wrx-lb-pos"
                              : uNet < 0
                                ? "wrx-lb-neg"
                                : ""
                          }
                        >
                          {formatSignedSol(uNet)}
                        </span>
                      );
                    })()}
                    <span>
                      {formatSatFloat(userRankInfo.miner.earnedSat, {
                        compact: true,
                      })}{" "}
                      WENSAT
                    </span>
                    <span>
                      {formatBtcFloat(userRankInfo.miner.earnedBtc)} BTC
                    </span>
                    <button
                      type="button"
                      className="wrx-share-trigger-btn"
                      aria-label="Share performance card"
                      title="Share performance card"
                      onClick={() =>
                        openShareCard(userRankInfo.miner, userRankInfo.rank)
                      }
                    >
                      <ShareNetworkIcon />
                    </button>
                  </div>
                </div>
              )}

              <article className="wrx-card wrx-table-card">
                <div className="mine-table-scroll">
                  <table
                    className="mine-table wrx-lb-table"
                    aria-label="Miners leaderboard"
                  >
                    <thead>
                      <tr>
                        <th>#</th>
                        <th>{t("Miner")}</th>
                        <th>{t("Focus")}</th>
                        <th>{t("Hit %")}</th>
                        <th>
                          {minerMode === "missed"
                            ? t("Miss Streak")
                            : t("Best Streak")}
                        </th>
                        <th
                          title={
                            minerMode === "missed"
                              ? undefined
                              : "Share of committed SOL retained after settlement (miss fees fund WENSAT + BTC rewards)"
                          }
                        >
                          {minerMode === "missed"
                            ? t("Deduction")
                            : t("SOL Ret.")}
                        </th>
                        <th>{t("WENSAT")}</th>
                        <th>{t("BTC won")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {loading ? (
                        <tr>
                          <td colSpan={8} className="wrx-table-empty">
                            {t("Loading miner rankings…")}
                          </td>
                        </tr>
                      ) : !leaderboard ? (
                        <tr>
                          <td colSpan={8} className="wrx-table-empty">
                            {t("Protocol leaderboard feed unavailable.")}
                          </td>
                        </tr>
                      ) : visibleMiners.length === 0 ? (
                        <tr>
                          <td colSpan={8} className="wrx-table-empty">
                            {walletFilter.trim()
                              ? t("No wallets match that filter.")
                              : t(
                                  "No settled miner stats in this timeframe yet.",
                                )}
                          </td>
                        </tr>
                      ) : (
                        visibleMiners.map((m, idx) => {
                          const isYou = Boolean(
                            myAddress && m.address === myAddress,
                          );
                          const hitPct =
                            typeof m.hitRateBps === "number"
                              ? m.hitRateBps / 100
                              : m.rounds > 0
                                ? (m.wins / m.rounds) * 100
                                : 0;
                          const roiPct =
                            typeof m.roiBps === "number"
                              ? m.roiBps / 100
                              : m.committedSol > 0
                                ? (m.netSol / m.committedSol) * 100
                                : 0;
                          const retPct =
                            m.committedSol > 0
                              ? Math.max(
                                  0,
                                  Math.min(
                                    100,
                                    ((m.committedSol + m.netSol) /
                                      m.committedSol) *
                                      100,
                                  ),
                                )
                              : null;
                          const intel = minerIntelByWallet.get(m.address);
                          return (
                            <tr
                              key={m.address}
                              className={isYou ? "is-selected" : undefined}
                            >
                              <th scope="row" className="mono">
                                {m.__globalRank ?? idx + 1}
                              </th>
                              <td>
                                <span className="wrx-miner-cell">
                                  <button
                                    type="button"
                                    className="wrx-wallet-link mono"
                                    onClick={() =>
                                      setInspectedWallet(m.address)
                                    }
                                  >
                                    {m.shortAddress || shortAddr(m.address)}
                                  </button>
                                  {isYou && (
                                    <span className="wrx-tab-count">You</span>
                                  )}
                                </span>
                              </td>
                              <td>
                                {intel?.pcts ? (
                                  <MinerMiniFingerprint
                                    pcts={intel.pcts}
                                    archetype={intel.archetype}
                                  />
                                ) : (
                                  <RangeLetter index={m.favoriteRange} />
                                )}
                              </td>
                              <td
                                className={`mono${hitPct >= 35 ? " wrx-lb-pos" : ""}`}
                                title={`${m.rounds} rounds · ${m.entries ?? 0} entries`}
                              >
                                {hitPct.toFixed(1)}%{" "}
                                <small className="wrx-proto-muted">
                                  {m.rounds}r
                                </small>
                              </td>
                              <td className="mono">
                                <div className="wrx-miner-streak-cell">
                                  <span>
                                    {minerMode === "missed"
                                      ? `${m.worstLossStreak ?? m.lossRounds ?? 0} missed`
                                      : `${m.currentStreak ?? 0} (best ${m.bestStreak ?? 0})`}
                                  </span>
                                  {intel && intel.form.length > 0 && (
                                    <MinerFormDots form={intel.form} />
                                  )}
                                </div>
                              </td>
                              {minerMode === "missed" ? (
                                <td
                                  className="mono wrx-lb-neg"
                                  title={exactFloatTip(
                                    m.committedSol,
                                    9,
                                    "SOL",
                                  )}
                                >
                                  −
                                  {formatSolFloat(
                                    m.forfeitedSol ?? Math.abs(m.netSol),
                                    { compact: true },
                                  )}{" "}
                                  SOL{" "}
                                  <small className="wrx-proto-muted">
                                    {roiPct >= 0 ? "+" : ""}
                                    {roiPct.toFixed(1)}%
                                  </small>
                                </td>
                              ) : (
                                <td
                                  className={`mono${retPct !== null && retPct >= 95 ? " wrx-lb-pos" : ""}`}
                                  title={`${formatSolFloat(m.committedSol, { compact: true })} SOL committed · ${formatSignedSol(m.netSol)} net SOL`}
                                >
                                  {retPct !== null
                                    ? `${retPct.toFixed(1)}%`
                                    : formatSignedSol(m.netSol)}{" "}
                                  <small className="wrx-proto-muted">
                                    {formatSolFloat(m.committedSol, {
                                      compact: true,
                                    })}{" "}
                                    SOL
                                  </small>
                                </td>
                              )}
                              <td
                                className="mono"
                                title={exactFloatTip(m.earnedSat, 9, "WENSAT")}
                              >
                                {formatSatFloat(m.earnedSat, { compact: true })}
                              </td>
                              <td
                                className="mono"
                                title={exactFloatTip(m.earnedBtc, 8, "BTC")}
                              >
                                {formatBtcFloat(m.earnedBtc)}
                              </td>
                            </tr>
                          );
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              </article>
            </div>
          )}

          {/* ROUNDS TAB */}
          {subTab === "rounds" && (
            <div className="wrx-assets-rounds-tab">
              {/* Active Round Detail Card */}
              {activeRound && (
                <article className="wrx-card wrx-round-detail-card">
                  <div className="wrx-card-head">
                    <div>
                      <h3>Round #{activeRound.roundSlot}</h3>
                      <span className="wrx-lb-muted mono">
                        {formatRoundTimestamp(
                          activeRound.start ?? activeRound.settledAt - 600,
                        )}{" "}
                        · Range{" "}
                        {activeRound.code ||
                          (typeof activeRound.winningRange === "number"
                            ? RANGE_LABELS[activeRound.winningRange]
                            : "—")}{" "}
                        ({activeRound.moveBps >= 0 ? "+" : "−"}
                        {(Math.abs(activeRound.moveBps) / 100).toFixed(2)}%) · ±
                        {((activeRound.innerBps ?? 5) / 100).toFixed(2)}% / ±
                        {((activeRound.outerBps ?? 20) / 100).toFixed(2)}%
                      </span>
                    </div>
                    {(() => {
                      const shares = activeRound.crowdShares ?? [];
                      const sum = shares.reduce((a, b) => a + b, 0);
                      if (sum <= 0) {
                        return <span className="wrx-lb-muted">—</span>;
                      }
                      return (
                        <div
                          className="wrx-crowd-microbar"
                          title={RANGE_LABELS.map(
                            (l, i) =>
                              `${l}: ${Math.round(((shares[i] ?? 0) / sum) * 100)}%`,
                          ).join(" · ")}
                        >
                          {shares.map((sh, i) => {
                            const pct = (sh / sum) * 100;
                            if (pct <= 0) return null;
                            return (
                              <i
                                key={RANGE_LABELS[i]}
                                style={{
                                  width: `${pct.toFixed(1)}%`,
                                  background: RANGE_SPECTRUM_COLORS[i],
                                }}
                              />
                            );
                          })}
                        </div>
                      );
                    })()}
                  </div>

                  {/* Unified 4-column inset strip (1:1 WEN) */}
                  <div className="wrx-round-detail-strip">
                    <div>
                      <span>Pool</span>
                      <b
                        className="mono"
                        title={exactFloatTip(activeRound.poolSol, 9, "SOL")}
                      >
                        {formatSolFloat(activeRound.poolSol, { compact: true })}{" "}
                        SOL
                      </b>
                    </div>
                    <div>
                      <span>Reward pool</span>
                      <b
                        className="mono"
                        title={exactFloatTip(
                          activeRound.forfeituresSol ?? 0,
                          9,
                          "SOL",
                        )}
                      >
                        {formatSolFloat(activeRound.forfeituresSol ?? 0, {
                          compact: true,
                        })}{" "}
                        SOL
                      </b>
                    </div>
                    <div>
                      <span>Mined</span>
                      <b
                        className="mono"
                        title={exactFloatTip(activeRound.minerSat, 9, "WENSAT")}
                      >
                        {formatSatFloat(activeRound.minerSat, {
                          compact: true,
                        })}{" "}
                        WENSAT
                      </b>
                    </div>
                    <div>
                      <span>Earned</span>
                      <b
                        className="mono"
                        title={exactFloatTip(
                          activeRound.minerBtcTotal ?? 0,
                          8,
                          "BTC",
                        )}
                      >
                        {formatBtcFloat(activeRound.minerBtcTotal ?? 0)} BTC
                      </b>
                    </div>
                  </div>

                  {/* Participating Miners Table (1:1 WEN) */}
                  {activeRound.miners && activeRound.miners.length > 0 ? (
                    <div className="mine-table-scroll">
                      <table
                        className="mine-table wrx-lb-table"
                        aria-label={`Round ${activeRound.roundSlot} miners`}
                      >
                        <thead>
                          <tr>
                            <th>#</th>
                            <th>Miner</th>
                            <th>Focus</th>
                            <th>Exact</th>
                            <th>Net</th>
                            <th>WENSAT</th>
                            <th>BTC</th>
                          </tr>
                        </thead>
                        <tbody>
                          {activeRound.miners.map((rm, idx) => {
                            const isYou = Boolean(
                              myAddress && rm.address === myAddress,
                            );
                            const roiPct = rm.roiBps / 100;
                            return (
                              <tr
                                key={rm.address}
                                className={isYou ? "is-selected" : undefined}
                              >
                                <th scope="row" className="mono">
                                  {idx + 1}
                                </th>
                                <td>
                                  <span className="wrx-miner-cell">
                                    <button
                                      type="button"
                                      className="wrx-wallet-link mono"
                                      onClick={() =>
                                        setInspectedWallet(rm.address)
                                      }
                                    >
                                      {rm.shortAddress || shortAddr(rm.address)}
                                    </button>
                                    {isYou && (
                                      <span className="wrx-tab-count">You</span>
                                    )}
                                  </span>
                                </td>
                                <td>
                                  <RangeLetter index={rm.favoriteRange} />
                                </td>
                                <td
                                  className="mono"
                                  style={{
                                    color:
                                      rm.exactHits > 0
                                        ? "var(--wt-range-d)"
                                        : "var(--wt-muted)",
                                  }}
                                >
                                  {rm.exactHits}/{rm.entries}
                                </td>
                                <td
                                  className={`mono${rm.netSol > 0 ? " wrx-lb-pos" : rm.netSol < 0 ? " wrx-lb-neg" : ""}`}
                                  title={`${formatSolFloat(rm.committedSol, { compact: true })} SOL committed · ${roiPct >= 0 ? "+" : ""}${roiPct.toFixed(2)}% ROI`}
                                >
                                  {formatSignedSol(rm.netSol)}{" "}
                                  <small className="wrx-proto-muted">
                                    {roiPct >= 0 ? "+" : ""}
                                    {roiPct.toFixed(1)}%
                                  </small>
                                </td>
                                <td className="mono">
                                  {formatSatFloat(rm.earnedSat, {
                                    compact: true,
                                  })}
                                </td>
                                <td className="mono">
                                  {formatBtcFloat(rm.earnedBtc)}
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  ) : (
                    <p className="wrx-muted-line">
                      No miner entries recorded for this round.
                    </p>
                  )}
                </article>
              )}

              {/* Settled Rounds Archive Table */}
              <article className="wrx-card wrx-table-card">
                <div className="wrx-card-head">
                  <h3>
                    {t("Settled rounds")}{" "}
                    <span className="wrx-lb-muted mono">
                      ({filteredRounds.length})
                    </span>
                  </h3>
                  <div
                    className="wrx-proto-toggle wrx-range-filter-pills"
                    role="group"
                    aria-label="Filter rounds by winning range"
                  >
                    {utcBlockFilter !== null && (
                      <button
                        type="button"
                        className="wrx-utc-filter-pill"
                        onClick={() => setUtcBlockFilter(null)}
                        title="Clear 2h UTC block filter"
                      >
                        UTC {String(utcBlockFilter * 2).padStart(2, "0")}–
                        {String((utcBlockFilter + 1) * 2).padStart(2, "0")} ×
                      </button>
                    )}
                    <button
                      type="button"
                      aria-pressed={rangeFilter === null}
                      onClick={() => setRangeFilter(null)}
                    >
                      {t("All")}
                    </button>
                    {RANGE_LABELS.map((code, idx) => (
                      <button
                        key={code}
                        type="button"
                        aria-pressed={rangeFilter === idx}
                        onClick={() =>
                          setRangeFilter((cur) => (cur === idx ? null : idx))
                        }
                      >
                        {code}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="mine-table-scroll">
                  <table
                    className="mine-table wrx-lb-table"
                    aria-label="Settled rounds"
                  >
                    <thead>
                      <tr>
                        <th>{t("Round")}</th>
                        <th>{t("Win")}</th>
                        <th>{t("Move")}</th>
                        <th>{t("Pool")}</th>
                        <th>{t("Miners")}</th>
                        <th>{t("Win %")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {round &&
                        round.roundSlot > 0 &&
                        rangeFilter === null &&
                        utcBlockFilter === null && (
                          <tr
                            className="wrx-live-round-row"
                            onClick={onNavigateMine}
                          >
                            <th scope="row" className="mono">
                              #{round.roundSlot}
                            </th>
                            <td>
                              <span className="wrx-live-dot-badge">
                                <i aria-hidden="true" />
                                Live
                              </span>
                            </td>
                            <td className="mono wrx-lb-muted">
                              <LiveRoundCountdown
                                endsAt={round.endsAt}
                                fallbackSec={round.remainingSec}
                              />
                            </td>
                            <td
                              className="mono"
                              title={exactFloatTip(
                                round.totalPoolSol ?? 0,
                                9,
                                "SOL",
                              )}
                            >
                              {formatSolFloat(round.totalPoolSol ?? 0, {
                                compact: true,
                              })}{" "}
                              SOL
                            </td>
                            <td className="mono">{round.minerCount ?? 0}</td>
                            <td className="mono wrx-lb-muted">—</td>
                          </tr>
                        )}
                      {filteredRounds.length === 0 ? (
                        <tr>
                          <td colSpan={6} className="wrx-table-empty">
                            No settled rounds match this filter.
                          </td>
                        </tr>
                      ) : (
                        filteredRounds.map((r) => {
                          const isSelected =
                            activeRound?.roundSlot === r.roundSlot;
                          const winPct =
                            typeof r.exactWinRateBps === "number"
                              ? Math.round(r.exactWinRateBps / 100)
                              : 0;
                          return (
                            <tr
                              key={r.roundSlot}
                              className={`wrx-lb-round-row${isSelected ? " is-selected" : ""}`}
                              onClick={() => setSelectedRoundSlot(r.roundSlot)}
                            >
                              <th scope="row" className="mono">
                                #{r.roundSlot}
                              </th>
                              <td>
                                <RangeLetter
                                  index={r.winningRange}
                                  code={r.code}
                                />
                              </td>
                              <td
                                className={`mono${r.moveBps > 0 ? " wrx-lb-pos" : r.moveBps < 0 ? " wrx-lb-neg" : ""}`}
                              >
                                {r.moveBps > 0
                                  ? `+${(r.moveBps / 100).toFixed(2)}%`
                                  : r.moveBps < 0
                                    ? `−${(Math.abs(r.moveBps) / 100).toFixed(2)}%`
                                    : "+0.00%"}
                              </td>
                              <td
                                className="mono"
                                title={exactFloatTip(r.poolSol, 9, "SOL")}
                              >
                                {formatSolFloat(r.poolSol, { compact: true })}{" "}
                                SOL
                              </td>
                              <td className="mono">{r.minerCount}</td>
                              <td className="mono">{winPct}%</td>
                            </tr>
                          );
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              </article>
            </div>
          )}

          {/* INLINE ADDRESSES TAB (deep-link #mine/assets?tab=addresses) */}
          {subTab === "addresses" && (
            <div className="wrx-addresses-grid">
              {contractGroups.map((g) => (
                <article key={g.title} className="wrx-card wrx-addr-card">
                  <h3>{g.title}</h3>
                  <div className="wrx-addr-list">
                    {g.items.map(renderContractRow)}
                  </div>
                </article>
              ))}
            </div>
          )}
        </section>

        {/* RIGHT COLUMN: Top Miners + Recent Rounds */}
        <aside
          className="mine-assets-right wrx-assets-right"
          aria-label="Live leaders and rounds"
        >
          {/* Top Miners Card */}
          <article className="wrx-card wrx-side-card">
            <div className="wrx-card-head">
              <h3>
                Top Miners{" "}
                <span className="wrx-lb-muted mono">
                  {activeWin?.minersCount ?? winnersList.length}
                </span>
              </h3>
              <div className="wrx-card-head-tools">
                <div
                  className="wrx-proto-toggle wrx-side-mini-toggle"
                  role="group"
                  aria-label="Top miners sort"
                >
                  <button
                    type="button"
                    aria-pressed={sideMinersMode === "win"}
                    onClick={() => setSideMinersMode("win")}
                  >
                    Win
                  </button>
                  <button
                    type="button"
                    aria-pressed={sideMinersMode === "vol"}
                    onClick={() => setSideMinersMode("vol")}
                  >
                    Vol
                  </button>
                </div>
                <button
                  type="button"
                  className="wrx-mini-link"
                  onClick={() => setSubTab("miners")}
                >
                  All →
                </button>
              </div>
            </div>

            {sideMiners.length === 0 ? (
              <p className="wrx-muted-line">
                No settled miner stats in this timeframe yet.
              </p>
            ) : (
              <div className="wrx-side-list">
                {sideMiners.map((m, idx) => {
                  const isYou = Boolean(myAddress && m.address === myAddress);
                  const hitPct =
                    typeof m.hitRateBps === "number"
                      ? Math.round(m.hitRateBps / 100)
                      : m.rounds > 0
                        ? Math.round((m.wins / m.rounds) * 100)
                        : 0;
                  return (
                    <button
                      key={m.address}
                      type="button"
                      className={`wrx-side-miner-btn${isYou ? " is-you" : ""}`}
                      onClick={() => setInspectedWallet(m.address)}
                    >
                      <span className="wrx-side-rank mono">#{idx + 1}</span>
                      <span className="wrx-side-wallet-stack">
                        <span className="wrx-side-wallet-line mono">
                          {m.shortAddress || shortAddr(m.address)}
                          {isYou && <em className="wrx-tab-count">You</em>}
                        </span>
                        {(() => {
                          const intel = minerIntelByWallet.get(m.address);
                          return intel && intel.form.length > 0 ? (
                            <MinerFormDots form={intel.form} maxDots={5} />
                          ) : null;
                        })()}
                      </span>
                      <span className="wrx-side-stat mono">
                        {sideMinersMode === "win"
                          ? `${hitPct}%`
                          : `${m.rounds}r`}
                      </span>
                      <span
                        className="wrx-side-val mono"
                        title={
                          sideMinersMode === "win"
                            ? `Net ${formatSignedSol(m.netSol)} · ${formatSatFloat(m.earnedSat, { compact: true })} WENSAT`
                            : undefined
                        }
                      >
                        {sideMinersMode === "win" ? (
                          <>
                            {formatSatFloat(m.earnedSat, { compact: true })}{" "}
                            <small className="wrx-proto-muted">WENSAT</small>
                          </>
                        ) : (
                          `${formatSolFloat(m.committedSol, { compact: true })} SOL`
                        )}
                      </span>
                    </button>
                  );
                })}
              </div>
            )}
          </article>

          {/* Recent Rounds Card */}
          <article className="wrx-card wrx-side-card">
            <div className="wrx-card-head">
              <h3>{t("Recent Rounds")}</h3>
              <button
                type="button"
                className="wrx-mini-link"
                onClick={() => setSubTab("rounds")}
              >
                {t("All")} →
              </button>
            </div>

            {loading && recentRounds.length === 0 ? (
              <p className="wrx-muted-line">{t("Loading settled rounds…")}</p>
            ) : (
              <div className="wrx-side-list">
                {round && round.roundSlot > 0 && (
                  <button
                    type="button"
                    className="wrx-side-round-btn is-live"
                    onClick={onNavigateMine}
                  >
                    <span className="mono">#{round.roundSlot}</span>
                    <span className="wrx-live-dot-badge">
                      <i aria-hidden="true" />
                      Live
                    </span>
                    <span className="wrx-lb-muted mono">
                      <LiveRoundCountdown
                        endsAt={round.endsAt}
                        fallbackSec={round.remainingSec}
                      />
                    </span>
                    <span className="mono">
                      {formatSolFloat(round.totalPoolSol ?? 0, {
                        compact: true,
                      })}{" "}
                      SOL
                    </span>
                  </button>
                )}
                {recentRounds.slice(0, 15).map((r) => (
                  <button
                    key={r.roundSlot}
                    type="button"
                    className={`wrx-side-round-btn${activeRound?.roundSlot === r.roundSlot && subTab === "rounds" ? " is-selected" : ""}`}
                    onClick={() => jumpToRound(r.roundSlot)}
                  >
                    <span className="mono">#{r.roundSlot}</span>
                    <RangeLetter index={r.winningRange} code={r.code} />
                    <span
                      className={`mono${r.moveBps > 0 ? " wrx-lb-pos" : r.moveBps < 0 ? " wrx-lb-neg" : ""}`}
                    >
                      {r.moveBps > 0
                        ? `+${(r.moveBps / 100).toFixed(2)}%`
                        : r.moveBps < 0
                          ? `−${(Math.abs(r.moveBps) / 100).toFixed(2)}%`
                          : "+0.00%"}
                    </span>
                    <span className="mono">
                      {formatSolFloat(r.poolSol, { compact: true })} SOL
                    </span>
                  </button>
                ))}
              </div>
            )}
          </article>
        </aside>
      </div>

      {/* 3. Pinned Bottom Telemetry Bar (1:1 WEN, hidden <=768px) */}
      <footer
        className="wrx-telemetry-bar wrx-assets-telemetry"
        role="region"
        aria-label="Assets status bar"
      >
        <span className="wrx-tel-item">
          <i className={`wrx-tel-dot ${online ? "is-ok" : "is-warn"}`} />
          {online ? t("Live") : t("Offline")}
        </span>
        <span className="wrx-tel-item">{settledRoundsCount} rounds</span>
        <span className="wrx-tel-item wrx-tel-hide-md">
          Avg pool {avgPoolSol > 0 ? formatSolFloat(avgPoolSol) : "0"} / 5 SOL
        </span>
        <span
          className="wrx-tel-item wrx-tel-hide-lg"
          title="Live dynamic A–E range bounds"
        >
          Bounds {dynamicBoundsLabel}
        </span>
        <span className="wrx-tel-group-right">
          <span className="wrx-tel-item wrx-tel-hide-lg">
            Reward / Vol{" "}
            {settledRoundsCount > 0 ? `${rewardRatioPct.toFixed(1)}%` : "—"}
          </span>
          <span className="wrx-tel-item wrx-tel-hide-md">
            Issued {formatSatFloat(issuedWensat, { compact: true })} WENSAT
          </span>
          <span className="wrx-tel-item">
            Staked {stakedPctOfSupply.toFixed(1)}%
          </span>
          <ShellFooterVersion />
        </span>
      </footer>

      {/* Modal 1: Searchable Markets Selector (1:1 WEN) */}
      {assetModalOpen && (
        <Dialog
          onClose={() => setAssetModalOpen(false)}
          title={t("Markets")}
          className="mine-dialog"
        >
          <section
            className="wrx-markets-drawer wrx-assets-modal-drawer"
            aria-label="Select asset"
          >
            <div className="wrx-assets-modal-search-row">
              <input
                type="search"
                name="asset-filter"
                className="wrx-lb-search wrx-assets-modal-search"
                aria-label="Filter assets"
                placeholder={t("Filter assets…")}
                value={assetQuery}
                onChange={(e) => setAssetQuery(e.target.value)}
              />
              <span className="wrx-assets-live-count">
                {liveAssets.length} live
              </span>
            </div>

            {filteredAssets.length === 0 ? (
              <p className="wrx-muted-line">{t("No matching assets.")}</p>
            ) : (
              <div className="wrx-assets-modal-list">
                {filteredAssets.map((a) => (
                  <button
                    key={a.id}
                    type="button"
                    className={`wrx-market-row${selectedAssetId === a.id ? " is-active" : ""}`}
                    onClick={() => {
                      setSelectedAssetId(a.id);
                      setAssetModalOpen(false);
                    }}
                  >
                    <span className="wrx-market-id">
                      <img
                        src="/wen/sat-icon-small.svg"
                        alt=""
                        width={22}
                        height={22}
                        aria-hidden="true"
                      />
                      <span>
                        <strong>{a.name}</strong>
                        <small>{a.subtitle}</small>
                      </span>
                    </span>
                    <span className="wrx-market-price mono">
                      <strong>{a.priceText}</strong>
                      <small className="wrx-lb-pos">
                        {a.volText} · {a.winText}
                      </small>
                    </span>
                    <AssetPhaseIcon tone={phaseTone} title={phaseTitle} />
                  </button>
                ))}
              </div>
            )}
          </section>
        </Dialog>
      )}

      {/* Modal 2: All 15 Verified Contracts (1:1 WEN) */}
      {contractsModalOpen && (
        <Dialog
          onClose={() => setContractsModalOpen(false)}
          title={`Verified Contracts (${totalContractsCount})`}
          className="mine-dialog"
        >
          <div className="wrx-contracts-dialog-body">
            <div className="wrx-addresses-grid">
              {contractGroups.map((g) => (
                <article key={g.title} className="wrx-card wrx-addr-card">
                  <h3>{g.title}</h3>
                  <div className="wrx-addr-list">
                    {g.items.map(renderContractRow)}
                  </div>
                </article>
              ))}
            </div>
          </div>
        </Dialog>
      )}

      {/* Modal 3: Miner Details Inspector (8 KPIs + Real Observed A–E Curve + 20 Recent Rounds) */}
      {inspectedMiner && (
        <Dialog
          onClose={() => setInspectedWallet(null)}
          title="Miner details"
          wide={true}
          className="mine-dialog"
        >
          <div className="wrx-miner-inspector">
            <div className="wrx-inspector-head">
              <div className="wrx-inspector-id">
                <strong className="mono" title={inspectedMiner.address}>
                  {inspectedMiner.shortAddress ||
                    shortAddr(inspectedMiner.address)}
                </strong>
                {myAddress && inspectedMiner.address === myAddress && (
                  <span className="wrx-tab-count">You</span>
                )}
                {inspectedMinerRank !== null && (
                  <span className="wrx-pill mono">#{inspectedMinerRank}</span>
                )}
              </div>
              <div className="wrx-inspector-tools">
                <button
                  type="button"
                  className={`wrx-icon-btn-sm${copiedAddr === inspectedMiner.address ? " is-copied" : ""}`}
                  aria-label={
                    copiedAddr === inspectedMiner.address
                      ? "Copied"
                      : "Copy wallet address"
                  }
                  title={
                    copiedAddr === inspectedMiner.address
                      ? "Copied"
                      : "Copy wallet address"
                  }
                  onClick={() => copyAddress(inspectedMiner.address)}
                >
                  {copiedAddr === inspectedMiner.address ? (
                    <Check size={13} aria-hidden="true" />
                  ) : (
                    <Copy size={13} aria-hidden="true" />
                  )}
                </button>
                <a
                  className="wrx-icon-btn-sm"
                  href={`https://solscan.io/account/${encodeURIComponent(inspectedMiner.address)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                  aria-label="View wallet on Solscan"
                  title="Solscan"
                >
                  <ExternalLink size={13} aria-hidden="true" />
                </a>
              </div>
            </div>

            {/* 8 KPIs (4×2) */}
            {(() => {
              const hitPct =
                typeof inspectedMiner.hitRateBps === "number"
                  ? inspectedMiner.hitRateBps / 100
                  : inspectedMiner.rounds > 0
                    ? (inspectedMiner.wins / inspectedMiner.rounds) * 100
                    : 0;
              const losses =
                inspectedMiner.lossRounds ??
                Math.max(0, inspectedMiner.rounds - inspectedMiner.wins);
              return (
                <div className="wrx-inspector-kpis">
                  <div>
                    <span>Hit %</span>
                    <b
                      className={`mono${hitPct > 0 && hitPct >= crowdWinRatePct ? " wrx-lb-pos" : ""}`}
                    >
                      {hitPct.toFixed(1)}%
                    </b>
                  </div>
                  <div>
                    <span>Net</span>
                    <b
                      className={`mono${inspectedMiner.netSol > 0 ? " wrx-lb-pos" : inspectedMiner.netSol < 0 ? " wrx-lb-neg" : ""}`}
                    >
                      {formatSignedSol(inspectedMiner.netSol)}
                    </b>
                  </div>
                  <div>
                    <span>Mined</span>
                    <b className="mono">
                      {formatSatFloat(inspectedMiner.earnedSat, {
                        compact: true,
                      })}{" "}
                      WENSAT
                    </b>
                  </div>
                  <div>
                    <span>Earned</span>
                    <b className="mono">
                      {formatBtcFloat(inspectedMiner.earnedBtc)} BTC
                    </b>
                  </div>
                  <div>
                    <span>Focus</span>
                    <b>
                      <RangeLetter index={inspectedMiner.favoriteRange} />
                    </b>
                  </div>
                  <div>
                    <span>Win / Miss</span>
                    <b className="mono">
                      {inspectedMiner.wins}W / {losses}L
                    </b>
                  </div>
                  <div>
                    <span>Best Streak</span>
                    <b className="mono">{inspectedMiner.bestStreak ?? 0}</b>
                  </div>
                  <div>
                    <span>Committed</span>
                    <b className="mono">
                      {formatSolFloat(inspectedMiner.committedSol, {
                        compact: true,
                      })}{" "}
                      SOL
                    </b>
                  </div>
                </div>
              );
            })()}

            {/* Observed A–E Curve (above Miner vs. You, 1:1 WEN) */}
            <div className="wrx-inspector-curve">
              <div className="wrx-card-head">
                <h4>Observed A–E curve</h4>
                <button
                  type="button"
                  className="wrx-primary wrx-inspector-copy-curve-btn"
                  onClick={() => {
                    onUseCurve(inspectedCurveWeights);
                    setInspectedWallet(null);
                  }}
                >
                  Copy curve → Mine
                </button>
              </div>
              <div
                className="wrx-inspector-curve-strip"
                aria-label="Observed miner allocation A through E"
              >
                {RANGE_LABELS.map((code, i) => {
                  const pct = Math.round((inspectedCurveWeights[i] ?? 0) / 100);
                  return (
                    <div
                      key={code}
                      className="wrx-inspector-curve-cell"
                      title={`${code}: ${pct}%`}
                    >
                      <span style={{ color: RANGE_TEXT_COLORS[i] }}>
                        {code}
                      </span>
                      <div className="wrx-inspector-curve-bar">
                        {pct > 0 && (
                          <i
                            style={{
                              width: `${Math.max(6, pct)}%`,
                              background: RANGE_SPECTRUM_COLORS[i],
                            }}
                          />
                        )}
                      </div>
                      <b className="mono">{pct}%</b>
                    </div>
                  );
                })}
              </div>
            </div>

            {/* Miner vs. You Side-by-Side Comparator (Hit %, Best streak, Net SOL + dual A–E bars) */}
            {userRankInfo &&
              inspectedMiner.address !== myAddress &&
              (() => {
                const you = userRankInfo.miner;
                const minerHit =
                  typeof inspectedMiner.hitRateBps === "number"
                    ? inspectedMiner.hitRateBps / 100
                    : inspectedMiner.rounds > 0
                      ? (inspectedMiner.wins / inspectedMiner.rounds) * 100
                      : 0;
                const youHit =
                  typeof you.hitRateBps === "number"
                    ? you.hitRateBps / 100
                    : you.rounds > 0
                      ? (you.wins / you.rounds) * 100
                      : 0;
                const minerStreak = inspectedMiner.bestStreak ?? 0;
                const youStreak = you.bestStreak ?? 0;
                const youCurve = computeObservedMinerCurveBps(
                  myAddress,
                  recentRounds,
                  you.favoriteRange,
                );
                return (
                  <div className="wrx-inspector-vs">
                    <div className="wrx-inspector-vs-head">
                      <h4>Miner vs. You</h4>
                      <span className="wrx-lb-muted mono">
                        {windowChoice.toUpperCase()} window
                      </span>
                    </div>
                    <div className="wrx-inspector-vs-grid">
                      <div>
                        <span>Hit %</span>
                        <b className="mono">
                          <span
                            className={minerHit >= youHit ? "wrx-lb-pos" : ""}
                          >
                            {minerHit.toFixed(1)}%
                          </span>{" "}
                          <em>vs</em>{" "}
                          <span
                            className={youHit > minerHit ? "wrx-lb-pos" : ""}
                          >
                            {youHit.toFixed(1)}%
                          </span>
                        </b>
                      </div>
                      <div>
                        <span>Best streak</span>
                        <b className="mono">
                          <span
                            className={
                              minerStreak >= youStreak ? "wrx-lb-pos" : ""
                            }
                          >
                            {minerStreak}
                          </span>{" "}
                          <em>vs</em>{" "}
                          <span
                            className={
                              youStreak > minerStreak ? "wrx-lb-pos" : ""
                            }
                          >
                            {youStreak}
                          </span>
                        </b>
                      </div>
                      <div>
                        <span>Net SOL</span>
                        <b className="mono">
                          <span
                            className={
                              inspectedMiner.netSol > 0
                                ? "wrx-lb-pos"
                                : inspectedMiner.netSol < 0
                                  ? "wrx-lb-neg"
                                  : ""
                            }
                          >
                            {formatSignedSol(inspectedMiner.netSol)}
                          </span>{" "}
                          <em>vs</em>{" "}
                          <span
                            className={
                              you.netSol > 0
                                ? "wrx-lb-pos"
                                : you.netSol < 0
                                  ? "wrx-lb-neg"
                                  : ""
                            }
                          >
                            {formatSignedSol(you.netSol)}
                          </span>
                        </b>
                      </div>
                    </div>
                    <div className="wrx-inspector-vs-bars">
                      {RANGE_LABELS.map((code, i) => {
                        const mPct = Math.round(
                          (inspectedCurveWeights[i] ?? 0) / 100,
                        );
                        const yPct = Math.round((youCurve[i] ?? 0) / 100);
                        return (
                          <div key={code} className="wrx-vs-bar-row">
                            <span style={{ color: RANGE_TEXT_COLORS[i] }}>
                              {code}
                            </span>
                            <div className="wrx-vs-bar-tracks">
                              <i
                                style={{
                                  width: `${Math.max(mPct > 0 ? 4 : 0, mPct)}%`,
                                  background: RANGE_SPECTRUM_COLORS[i],
                                }}
                                title={`Miner ${code}: ${mPct}%`}
                              />
                              <i
                                className="is-you"
                                style={{
                                  width: `${Math.max(yPct > 0 ? 4 : 0, yPct)}%`,
                                }}
                                title={`You ${code}: ${yPct}%`}
                              />
                            </div>
                            <small>
                              {mPct}% / {yPct}%
                            </small>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                );
              })()}

            {/* Miner's Recent Settled Rounds (up to 20) */}
            <div className="wrx-inspector-rounds">
              <h4>Recent rounds ({inspectedRecentRounds.length})</h4>
              {inspectedRecentRounds.length === 0 ? (
                <p className="wrx-muted-line">
                  No recent settled rounds indexed for this wallet.
                </p>
              ) : (
                <div className="mine-table-scroll">
                  <table className="mine-table wrx-lb-table">
                    <thead>
                      <tr>
                        <th>Round</th>
                        <th>Win</th>
                        <th>Focus</th>
                        <th>Net</th>
                        <th>WENSAT</th>
                        <th>BTC</th>
                      </tr>
                    </thead>
                    <tbody>
                      {inspectedRecentRounds.map(({ round: r, entry }) => (
                        <tr
                          key={r.roundSlot}
                          className="wrx-lb-round-row"
                          onClick={() => jumpToRound(r.roundSlot)}
                        >
                          <th scope="row" className="mono">
                            #{r.roundSlot}
                          </th>
                          <td>
                            <RangeLetter index={r.winningRange} code={r.code} />
                          </td>
                          <td>
                            <RangeLetter index={entry.favoriteRange} />
                          </td>
                          <td
                            className={`mono${entry.netSol > 0 ? " wrx-lb-pos" : entry.netSol < 0 ? " wrx-lb-neg" : ""}`}
                          >
                            {formatSignedSol(entry.netSol)}
                          </td>
                          <td className="mono">
                            {formatSatFloat(entry.earnedSat, { compact: true })}
                          </td>
                          <td className="mono">
                            {formatBtcFloat(entry.earnedBtc)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          </div>
        </Dialog>
      )}

      {/* Modal 4: Share Performance Card (1:1 WEN) */}
      {sharePayload && (
        <MineShareCardModal
          payload={sharePayload}
          onClose={() => setSharePayload(null)}
        />
      )}
    </div>
  );
}
