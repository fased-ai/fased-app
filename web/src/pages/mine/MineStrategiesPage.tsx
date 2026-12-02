import { useEffect, useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import { ShellFooterVersion } from "../../components/ShellFooterVersion";
import { Check, Download, RefreshCw, Trash2, Zap } from "../../icons";
import type {
  CandleBar,
  LeaderboardRound,
  SavedStrategy,
  StrategyPreset,
} from "../../wen-mining";
import {
  distributionMicrobarHeights,
  RANGE_LABELS,
  rangeMicrobarColor,
  rebalanceBucketsBps,
} from "../MineAllocationCurve";
import { ShareNetworkIcon } from "./MineShareCardModal";
import { MineStrategyPipeline } from "./MineStrategyPipeline";
import type { StrategyPipelineSpec } from "./mine-strategy-pipeline";
import { formatBtcHuman, formatSatHuman, formatSolHuman } from "./mine-format";

const RANGE_TEXT_COLORS = [
  "var(--wt-danger)",
  "var(--mine-range-b-text, var(--wt-range-b))",
  "var(--wt-text-2)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

type StratTab = "builtin" | "saved" | "compare" | "pipeline";
type SortKey = "default" | "net" | "hit" | "retained" | "mined";
type ReplayWindow = "24h" | "7d" | "all";

const REPLAY_SOL_CHIPS = [0.1, 0.2, 0.5, 1] as const;
const OVERLAY_COLORS = [
  "var(--wt-ok)",
  "var(--wt-range-e)",
  "var(--wt-range-b)",
  "var(--wt-coral)",
] as const;

export interface StrategySimOutcome {
  slot: string;
  win: number | null;
  kind: "exact" | "near" | "miss" | "void";
  retPct: number;
  netSol: number;
}

export interface StrategySimulationResult {
  rounds: number;
  exactHitPct: number;
  avgCreditPct: number;
  retainedPct: number;
  netSolLamports: string;
  estSatAtoms: string;
  estBtcAtoms: string;
  totalCommitted: number;
  outcomes: StrategySimOutcome[];
  cumSeries: Array<{ slot: string; cumNetSol: number }>;
}

interface StratItem {
  id: string;
  shortTag: string;
  name: string;
  subtitle: string;
  buckets: number[];
  isSaved: boolean;
  isAutoFit?: boolean;
  createdAt?: number;
}

function smoothEquityPath(
  pts: readonly { x: number; y: number }[],
  minY: number,
  maxY: number,
): string {
  if (!pts.length) return "";
  let d = `M${pts[0].x.toFixed(1)},${pts[0].y.toFixed(1)}`;
  const clampY = (y: number) => Math.max(minY, Math.min(maxY, y));
  for (let i = 0; i < pts.length - 1; i++) {
    const p0 = pts[Math.max(0, i - 1)];
    const p1 = pts[i];
    const p2 = pts[i + 1];
    const p3 = pts[Math.min(pts.length - 1, i + 2)];
    d += ` C${(p1.x + (p2.x - p0.x) / 6).toFixed(1)},${clampY(p1.y + (p2.y - p0.y) / 6).toFixed(1)} ${(p2.x - (p3.x - p1.x) / 6).toFixed(1)},${clampY(p2.y - (p3.y - p1.y) / 6).toFixed(1)} ${p2.x.toFixed(1)},${p2.y.toFixed(1)}`;
  }
  return d;
}

function isWideAllocation(weightsBps: readonly number[]): boolean {
  return (
    weightsBps.length === 5 && weightsBps.every((w) => Math.round(w) === 2000)
  );
}

function stableShortTag(id: string, weightsBps: readonly number[]): string {
  const seed = `${id}:${weightsBps.join(",")}`;
  let h = 0x811c9dc5;
  for (let i = 0; i < seed.length; i++) {
    h ^= seed.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return (h >>> 0).toString(16).padStart(8, "0").slice(0, 8);
}

export function summarizeStrategyWeights(
  weightsBps: readonly number[],
): string {
  return weightsBps
    .map((w, i) => ({
      letter: RANGE_LABELS[i] ?? "C",
      pct: Math.round(w / 100),
    }))
    .filter((x) => x.pct > 0)
    .sort((a, b) => b.pct - a.pct)
    .slice(0, 2)
    .map((x) => `${x.letter} ${x.pct}%`)
    .join(" · ");
}

/**
 * Parses a WEN `?curve=a,b,c,d,e` URL or 5 comma-separated weights into 10,000-bps weights.
 */
export function parseCurveUrlOrCsv(input: string): number[] | null {
  const s = input.trim();
  if (!s) return null;
  let raw = s;
  const qIdx = s.indexOf("curve=");
  if (qIdx >= 0) {
    raw = s.slice(qIdx + 6).split(/[&#\s]/)[0] ?? "";
  } else if (!/^[\d.,\s]+$/.test(s)) {
    return null;
  }
  const tokens = raw
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean);
  if (
    tokens.length !== 5 ||
    tokens.some((t) => !/^(?:\d+(?:\.\d+)?)$/.test(t))
  ) {
    return null;
  }
  const nums = tokens.map(Number);
  const sum = nums.reduce((a, b) => a + b, 0);
  if (!Number.isFinite(sum) || sum <= 0) return null;
  const bps = nums.map((n) => Math.round((n / sum) * 10000));
  const diff = 10000 - bps.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    let maxI = 0;
    for (let i = 1; i < 5; i++) {
      if (bps[i] > bps[maxI]) maxI = i;
    }
    bps[maxI] = Math.max(0, bps[maxI] + diff);
  }
  return bps.reduce((a, b) => a + b, 0) === 10000 ? bps : null;
}

/**
 * Builds WEN's empirical "Hit Curve (Auto)" from settled rounds, dropping <5% tail bins
 * so 0.2 SOL/round always clears the 0.01 SOL/range minimum floor.
 */
export function buildHitCurveWeights(
  rounds: readonly LeaderboardRound[],
): number[] | null {
  const counts = [0, 0, 0, 0, 0];
  let total = 0;
  for (const r of rounds) {
    const idx = r.winningRange;
    if (
      typeof idx === "number" &&
      Number.isInteger(idx) &&
      idx >= 0 &&
      idx < 5
    ) {
      counts[idx] += 1;
      total += 1;
    }
  }
  if (total < 3) return null;
  const filtered = counts.map((c) => (c / total >= 0.05 ? c : 0));
  const fTotal = filtered.reduce((a, b) => a + b, 0);
  if (fTotal <= 0) return null;
  const bps = filtered.map((c) =>
    c > 0 ? Math.max(500, Math.round((c / fTotal) * 10000)) : 0,
  );
  const diff = 10000 - bps.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    let maxI = 0;
    for (let i = 1; i < 5; i++) {
      if (bps[i] > bps[maxI]) maxI = i;
    }
    bps[maxI] = Math.max(500, bps[maxI] + diff);
  }
  return bps.reduce((a, b) => a + b, 0) === 10000 ? bps : null;
}

/**
 * Exact on-chain WEN near-miss scoring simulation across settled rounds
 * (matching WEN RetailStrategyLibrary.simulateStrategyOnRounds 1:1).
 */
export function simulateStrategyOnRounds(
  weightsBps: readonly number[],
  perRoundSol: number,
  rounds: readonly LeaderboardRound[],
): StrategySimulationResult {
  const weights = [0, 1, 2, 3, 4].map((i) =>
    Math.max(0, Number(weightsBps[i] ?? 0) / 10000),
  );
  const perRoundLamports = BigInt(
    Math.max(10_000_000, Math.round(perRoundSol * 1e9)),
  );
  let totalCommitted = 0;
  let totalReturned = 0;
  let exactStakeSum = 0;
  let creditSum = 0;
  let estSatAtoms = 0n;
  let estBtcAtoms = 0n;
  const outcomes: StrategySimOutcome[] = [];

  for (const r of rounds) {
    const openP2 =
      typeof r.openPriceUsd === "number" && r.openPriceUsd > 0
        ? BigInt(Math.round(r.openPriceUsd * 100))
        : 0n;
    const closeP2 =
      typeof r.closePriceUsd === "number" && r.closePriceUsd > 0
        ? BigInt(Math.round(r.closePriceUsd * 100))
        : 0n;
    const inner = Math.max(4, Number(r.innerBps || 5));
    const outer = Math.max(inner * 2, Number(r.outerBps || 20));
    const hasWinningRange =
      typeof r.winningRange === "number" &&
      Number.isInteger(r.winningRange) &&
      r.winningRange >= 0 &&
      r.winningRange < 5;
    const isVoid = !hasWinningRange && (openP2 === 0n || closeP2 === 0n);

    if (isVoid) {
      totalCommitted += perRoundSol;
      totalReturned += perRoundSol;
      outcomes.push({
        slot: String(r.roundSlot),
        win: null,
        kind: "void",
        retPct: 100,
        netSol: 0,
      });
      continue;
    }

    let win: number;
    let moveBpsExact: number;
    if (openP2 > 0n && closeP2 > 0n) {
      const lhs = (closeP2 - openP2) * 10_000n;
      const innerT = BigInt(inner) * openP2;
      const outerT = BigInt(outer) * openP2;
      win =
        lhs < -outerT
          ? 0
          : lhs < -innerT
            ? 1
            : lhs < innerT
              ? 2
              : lhs < outerT
                ? 3
                : 4;
      moveBpsExact = Number(lhs) / Number(openP2);
    } else {
      win = r.winningRange!;
      moveBpsExact = Number(r.moveBps ?? 0);
    }

    const bounds = [-outer, -inner, inner, outer];
    let roundRet = 0;
    let roundCredit = 0;

    for (let sel = 0; sel < 5; sel++) {
      const w = weights[sel];
      if (w <= 0) continue;
      const dist = Math.abs(sel - win);
      if (dist === 0) {
        roundRet += w * 0.995;
        roundCredit += w * 1.0;
      } else if (dist === 1) {
        const edge = sel < win ? bounds[sel] : bounds[sel - 1];
        const width = Math.max(1, Math.min(2 * inner, outer - inner));
        const prox = Math.max(
          0,
          Math.min(1, 1 - Math.abs(moveBpsExact - edge) / width),
        );
        roundRet += w * (0.9 + 0.05 * prox);
        roundCredit += w * prox;
      } else {
        roundRet += w * 0.9;
      }
    }

    const exactWeight = weights[win];
    const adjWeight =
      (win > 0 ? weights[win - 1] : 0) + (win < 4 ? weights[win + 1] : 0);
    const kind: "exact" | "near" | "miss" =
      exactWeight >= 0.2
        ? "exact"
        : exactWeight > 0 || adjWeight >= 0.2
          ? "near"
          : "miss";

    exactStakeSum += perRoundSol * exactWeight;
    totalCommitted += perRoundSol;
    totalReturned += perRoundSol * roundRet;
    creditSum += roundCredit;

    // Pro-rata WENSAT & BTC share using real totalCreditWeight (fallback to exactWinStakeSol/poolSol)
    const myWeight =
      perRoundLamports * BigInt(Math.round(roundCredit * 1_000_000));
    let poolWeight =
      typeof r.totalCreditWeight === "string" &&
      /^[0-9]+$/.test(r.totalCreditWeight)
        ? BigInt(r.totalCreditWeight)
        : 0n;
    if (poolWeight === 0n && r.poolSol > 0) {
      const estPoolCredSol =
        typeof r.exactWinStakeSol === "number" && r.exactWinStakeSol > 0
          ? r.exactWinStakeSol
          : r.poolSol * 0.25;
      poolWeight =
        BigInt(Math.max(1, Math.round(estPoolCredSol * 1e9))) * 1_000_000n;
    }
    const denomWeight = poolWeight + myWeight;
    if (myWeight > 0n && denomWeight > 0n) {
      const mSat = BigInt(Math.max(0, Math.round((r.minerSat ?? 0) * 1e9)));
      const mBtc = BigInt(
        Math.max(0, Math.round((r.minerBtcTotal ?? 0) * 1e8)),
      );
      if (mSat > 0n) estSatAtoms += (mSat * myWeight) / denomWeight;
      if (mBtc > 0n) estBtcAtoms += (mBtc * myWeight) / denomWeight;
    }

    outcomes.push({
      slot: String(r.roundSlot),
      win,
      kind,
      retPct: roundRet * 100,
      netSol: perRoundSol * (roundRet - 1),
    });
  }

  const n = outcomes.length;
  let running = 0;
  const cumSeries = [...outcomes].reverse().map((o) => {
    running += o.netSol;
    return { slot: o.slot, cumNetSol: running };
  });

  return {
    rounds: n,
    exactHitPct:
      totalCommitted > 0 ? (exactStakeSum / totalCommitted) * 100 : 0,
    avgCreditPct: n > 0 ? (creditSum / n) * 100 : 0,
    retainedPct:
      totalCommitted > 0 ? (totalReturned / totalCommitted) * 100 : 0,
    netSolLamports: String(Math.round((totalReturned - totalCommitted) * 1e9)),
    estSatAtoms: estSatAtoms.toString(),
    estBtcAtoms: estBtcAtoms.toString(),
    totalCommitted,
    outcomes: outcomes.slice(0, 32),
    cumSeries,
  };
}

function formatNetSolFromLamports(lamportsStr: string): {
  text: string;
  isPos: boolean;
} {
  const big = /^-?[0-9]+$/.test(lamportsStr) ? BigInt(lamportsStr) : 0n;
  const isPos = big >= 0n;
  const abs = big < 0n ? -big : big;
  return {
    text: `${isPos ? "+" : "−"}${formatSolHuman(abs.toString())} SOL`,
    isPos,
  };
}

function StrategyMicrobars({
  weightsBps,
  interactive = false,
  onChangeWeights,
}: {
  weightsBps: readonly number[];
  interactive?: boolean;
  onChangeWeights?: (nextBps: number[]) => void;
}) {
  const [draggingIdx, setDraggingIdx] = useState<number | null>(null);
  const shares = [0, 1, 2, 3, 4].map((i) =>
    Math.max(0, (weightsBps[i] ?? 0) / 100),
  );
  const bars = distributionMicrobarHeights(shares, 8);

  const applyClientY = (idx: number, clientY: number, el: HTMLElement) => {
    if (!interactive || !onChangeWeights) return;
    const rect = el.getBoundingClientRect();
    if (!rect.height) return;
    const frac = 1 - (clientY - rect.top) / rect.height;
    const pct = Math.max(0, Math.min(100, Math.round(frac * 100)));
    onChangeWeights(rebalanceBucketsBps(weightsBps, idx, pct * 100));
  };

  return (
    <div className={`wrx-strat-chart${interactive ? " is-draggable" : ""}`}>
      <div className="wrx-strat-bars" aria-hidden={!interactive}>
        {RANGE_LABELS.map((letter, rIdx) => {
          const pct = Math.round(shares[rIdx]);
          const isDrag = draggingIdx === rIdx;
          return (
            <div
              key={letter}
              className={`wrx-strat-bar-group${interactive ? " is-interactive" : ""}${isDrag ? " is-dragging" : ""}`}
              role={interactive ? "slider" : undefined}
              tabIndex={interactive ? 0 : undefined}
              aria-label={
                interactive ? `Range ${letter} allocation` : undefined
              }
              aria-valuemin={interactive ? 0 : undefined}
              aria-valuemax={interactive ? 100 : undefined}
              aria-valuenow={interactive ? pct : undefined}
              onPointerDown={
                interactive
                  ? (e) => {
                      e.currentTarget.setPointerCapture(e.pointerId);
                      setDraggingIdx(rIdx);
                      applyClientY(rIdx, e.clientY, e.currentTarget);
                    }
                  : undefined
              }
              onPointerMove={
                interactive
                  ? (e) => {
                      if (draggingIdx !== rIdx) return;
                      applyClientY(rIdx, e.clientY, e.currentTarget);
                    }
                  : undefined
              }
              onPointerUp={
                interactive
                  ? (e) => {
                      if (e.currentTarget.hasPointerCapture(e.pointerId)) {
                        e.currentTarget.releasePointerCapture(e.pointerId);
                      }
                      setDraggingIdx(null);
                    }
                  : undefined
              }
              onPointerCancel={
                interactive ? () => setDraggingIdx(null) : undefined
              }
              onKeyDown={
                interactive && onChangeWeights
                  ? (e) => {
                      const step = e.shiftKey ? 1 : 5;
                      if (e.key === "ArrowUp" || e.key === "ArrowRight") {
                        e.preventDefault();
                        const nextPct = Math.min(100, pct + step);
                        onChangeWeights(
                          rebalanceBucketsBps(weightsBps, rIdx, nextPct * 100),
                        );
                      } else if (
                        e.key === "ArrowDown" ||
                        e.key === "ArrowLeft"
                      ) {
                        e.preventDefault();
                        const nextPct = Math.max(0, pct - step);
                        onChangeWeights(
                          rebalanceBucketsBps(weightsBps, rIdx, nextPct * 100),
                        );
                      }
                    }
                  : undefined
              }
            >
              {bars[rIdx].map((h, bIdx) => (
                <i
                  key={bIdx}
                  style={{
                    height: `${Math.max(h > 0 ? 6 : 0, h)}%`,
                    background: rangeMicrobarColor(rIdx, bIdx, 8),
                  }}
                />
              ))}
            </div>
          );
        })}
      </div>
      <div className="wrx-strat-axis">
        {RANGE_LABELS.map((letter, i) => (
          <div key={letter}>
            <b style={{ color: RANGE_TEXT_COLORS[i] }}>{letter}</b>
            <span>{Math.round(shares[i])}%</span>
          </div>
        ))}
      </div>
    </div>
  );
}

function ImportIcon() {
  return (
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
      <path d="M12 15V3" />
      <path d="m7 10 5 5 5-5" />
      <path d="M4 17v4h16v-4" />
    </svg>
  );
}

export interface MineStrategiesPageProps {
  presets: StrategyPreset[];
  savedStrategies: SavedStrategy[];
  currentWeightsBps?: number[];
  rounds?: LeaderboardRound[];
  tenMinCandles?: CandleBar[];
  walletOwner?: string | null;
  initialPipeline?: StrategyPipelineSpec | null;
  onConsumeInitialPipeline?: () => void;
  crowdWinPct?: number | null;
  online?: boolean;
  onSaveStrategy: (input: {
    name: string;
    description: string;
    bucketsBps: number[];
  }) => Promise<void>;
  onDeleteStrategy: (id: string) => Promise<void>;
  onUseInMine: (id: string, weightsBps: number[]) => void;
  onApplyPipelineSignal?: (payload: {
    weightsBps: number[];
    amount: string;
    hours: number;
    cadence: number;
    sourceLabel: string;
  }) => void;
  onLaunchDynamicPipeline?: (
    pipeline: StrategyPipelineSpec,
    liveWeightsBps: number[],
  ) => Promise<void> | void;
  onLaunchTask: (id: string, weightsBps: number[]) => void;
  onNavigateMine?: () => void;
  onRefresh?: () => void;
}

export function MineStrategiesPage({
  presets,
  savedStrategies,
  currentWeightsBps = [2000, 2000, 2000, 2000, 2000],
  rounds = [],
  tenMinCandles = [],
  walletOwner = null,
  initialPipeline = null,
  onConsumeInitialPipeline,
  crowdWinPct = null,
  online = true,
  onSaveStrategy,
  onDeleteStrategy,
  onUseInMine,
  onApplyPipelineSignal,
  onLaunchDynamicPipeline,
  onLaunchTask,
  onNavigateMine,
  onRefresh,
}: MineStrategiesPageProps) {
  const [tab, setTab] = useState<StratTab>(() =>
    initialPipeline
      ? "pipeline"
      : savedStrategies.length > 0
        ? "saved"
        : "builtin",
  );
  useEffect(() => {
    if (initialPipeline) setTab("pipeline");
  }, [initialPipeline]);
  const [sortBy, setSortBy] = useState<SortKey>("default");
  const [query, setQuery] = useState("");
  const [replayWindow, setReplayWindow] = useState<ReplayWindow>("all");
  const [replaySol, setReplaySol] = useState<number>(0.2);
  const [focusedId, setFocusedId] = useState<string | null>(null);
  const [tweakOpen, setTweakOpen] = useState(false);
  const [tweakedWeights, setTweakedWeights] = useState<number[] | null>(null);
  const [hoverReplayIdx, setHoverReplayIdx] = useState<number | null>(null);
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [showImportModal, setShowImportModal] = useState(false);
  const [showAssetModal, setShowAssetModal] = useState(false);
  const [importName, setImportName] = useState("");
  const [importInput, setImportInput] = useState("");
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);

  const replayRounds = useMemo(() => {
    if (replayWindow === "all") return rounds;
    const maxAge = replayWindow === "24h" ? 86400 : 7 * 86400;
    const nowSec = Math.floor(Date.now() / 1000);
    const filtered = rounds.filter((r) => {
      const ts = r.start ?? (r.settledAt > 0 ? r.settledAt - 600 : 0);
      return ts <= 0 || nowSec - ts <= maxAge;
    });
    return filtered.length > 0 ? filtered : rounds;
  }, [rounds, replayWindow]);

  const autoHitWeights = useMemo(() => buildHitCurveWeights(rounds), [rounds]);

  const builtinItems = useMemo<StratItem[]>(() => {
    const out: StratItem[] = [];
    if (autoHitWeights) {
      out.push({
        id: "hit-curve",
        shortTag: stableShortTag("hit-curve", autoHitWeights),
        name: "Hit Curve (Auto)",
        subtitle: "Live fit",
        buckets: autoHitWeights,
        isSaved: false,
        isAutoFit: true,
      });
    }
    const basePresets = presets.filter((p) => p.id !== "custom");
    for (const p of basePresets) {
      out.push({
        id: p.id,
        shortTag: stableShortTag(p.id, p.bucketsBps),
        name: p.name,
        subtitle: "built-in template",
        buckets: [...p.bucketsBps],
        isSaved: false,
      });
    }
    out.push({
      id: "custom",
      shortTag: stableShortTag("custom", [2000, 2000, 2000, 2000, 2000]),
      name: "Custom",
      subtitle: "built-in template",
      buckets: [2000, 2000, 2000, 2000, 2000],
      isSaved: false,
    });
    return out;
  }, [presets, autoHitWeights]);

  const savedItems = useMemo<StratItem[]>(
    () =>
      savedStrategies.map((s) => ({
        id: s.id,
        shortTag: stableShortTag(s.id, s.bucketsBps),
        name: s.name,
        subtitle: summarizeStrategyWeights(s.bucketsBps) || "saved",
        buckets: [...s.bucketsBps],
        isSaved: true,
        createdAt: s.createdAt,
      })),
    [savedStrategies],
  );

  const allItems = useMemo(
    () => [...builtinItems, ...savedItems],
    [builtinItems, savedItems],
  );

  const filteredEntries = useMemo(() => {
    const base = tab === "saved" ? savedItems : builtinItems;
    const q = query.trim().toLowerCase();
    if (!q) return base;
    return base.filter(
      (item) =>
        item.name.toLowerCase().includes(q) ||
        item.subtitle.toLowerCase().includes(q) ||
        item.shortTag.toLowerCase().includes(q),
    );
  }, [tab, savedItems, builtinItems, query]);

  const cardSims = useMemo(() => {
    const map = new Map<string, StrategySimulationResult>();
    if (!replayRounds.length) return map;
    for (const item of allItems) {
      map.set(
        item.id,
        simulateStrategyOnRounds(item.buckets, replaySol, replayRounds),
      );
    }
    return map;
  }, [allItems, replaySol, replayRounds]);

  const sortedEntries = useMemo(() => {
    if (sortBy === "default" || !replayRounds.length) return filteredEntries;
    return [...filteredEntries].sort((a, b) => {
      const sa = cardSims.get(a.id);
      const sb = cardSims.get(b.id);
      if (!sa || !sb) return 0;
      if (sortBy === "net") {
        return Number(BigInt(sb.netSolLamports) - BigInt(sa.netSolLamports));
      }
      if (sortBy === "hit") return sb.exactHitPct - sa.exactHitPct;
      if (sortBy === "retained") return sb.retainedPct - sa.retainedPct;
      return Number(BigInt(sb.estSatAtoms) - BigInt(sa.estSatAtoms));
    });
  }, [filteredEntries, sortBy, cardSims, replayRounds.length]);

  const focusedItem = useMemo(() => {
    if (focusedId) {
      const found = allItems.find((i) => i.id === focusedId);
      if (found) return found;
    }
    return sortedEntries[0] ?? builtinItems[0] ?? savedItems[0] ?? null;
  }, [focusedId, allItems, sortedEntries, builtinItems, savedItems]);

  useEffect(() => {
    setTweakedWeights(null);
    setHoverReplayIdx(null);
  }, [focusedItem?.id]);

  const activeLabWeights = tweakedWeights ??
    focusedItem?.buckets ?? [2000, 2000, 2000, 2000, 2000];

  const focusedSim = useMemo(() => {
    if (!replayRounds.length) return null;
    return simulateStrategyOnRounds(activeLabWeights, replaySol, replayRounds);
  }, [activeLabWeights, replaySol, replayRounds]);

  // Out-of-sample forward paper-track simulation for saved strategies (strictly rounds settled AFTER createdAt)
  const forwardSims = useMemo(() => {
    const map = new Map<string, StrategySimulationResult>();
    if (!rounds.length || !savedItems.length) return map;
    for (const item of savedItems) {
      if (!item.createdAt || item.createdAt <= 0) continue;
      const createdSec =
        item.createdAt > 1e12
          ? Math.floor(item.createdAt / 1000)
          : item.createdAt;
      const postRounds = rounds.filter((r) => {
        const ts = r.settledAt > 0 ? r.settledAt : (r.start ?? 0);
        return ts > createdSec;
      });
      if (postRounds.length > 0) {
        map.set(
          item.id,
          simulateStrategyOnRounds(item.buckets, replaySol, postRounds),
        );
      }
    }
    return map;
  }, [savedItems, rounds, replaySol]);

  const wideBaselineSim = useMemo(() => {
    if (!replayRounds.length) return null;
    return simulateStrategyOnRounds(
      [2000, 2000, 2000, 2000, 2000],
      replaySol,
      replayRounds,
    );
  }, [replaySol, replayRounds]);

  const chosenItems = useMemo(
    () =>
      selectedIds
        .map((id) => allItems.find((x) => x.id === id))
        .filter((x): x is StratItem => Boolean(x)),
    [selectedIds, allItems],
  );

  const overlaySims = useMemo(() => {
    if (chosenItems.length < 2 || !replayRounds.length) return [];
    return chosenItems.map((item, idx) => ({
      id: item.id,
      name: item.name,
      color: OVERLAY_COLORS[idx % OVERLAY_COLORS.length],
      sim:
        cardSims.get(item.id) ??
        simulateStrategyOnRounds(item.buckets, replaySol, replayRounds),
    }));
  }, [chosenItems, replayRounds, cardSims, replaySol]);

  const toggleCompare = (id: string) => {
    setSelectedIds((prev) => {
      if (prev.includes(id)) return prev.filter((x) => x !== id);
      if (prev.length >= 4) {
        setNotice("Compare up to 4 strategies at once.");
        return prev;
      }
      return [...prev, id];
    });
  };

  const shareCurve = (item: StratItem) => {
    const url = `${window.location.origin}${window.location.pathname}#mine?curve=${item.buckets.map((w) => +(w / 100).toFixed(2)).join(",")}`;
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard
        .writeText(url)
        .then(() => {
          setCopiedId(item.id);
          setNotice("Curve link copied.");
          window.setTimeout(
            () => setCopiedId((prev) => (prev === item.id ? null : prev)),
            1500,
          );
        })
        .catch(() => setNotice(url));
    } else {
      setNotice(url);
    }
  };

  const downloadStrategyJson = (item: StratItem) => {
    const payload = JSON.stringify(
      {
        schema: "fased-strategy/1",
        name: item.name,
        bucketsBps: item.buckets,
        perRoundSol: replaySol,
      },
      null,
      2,
    );
    const blob = new Blob([payload], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `wen-strategy-${item.shortTag}.json`;
    a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const handleSaveCurrent = async () => {
    setBusy(true);
    setError("");
    try {
      await onSaveStrategy({
        name: "My strategy",
        description: summarizeStrategyWeights(currentWeightsBps),
        bucketsBps: [...currentWeightsBps],
      });
      setNotice("Saved current allocation.");
      setTab("saved");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save strategy");
    } finally {
      setBusy(false);
    }
  };

  const handleSaveFocusedCopy = async () => {
    if (!focusedItem) return;
    setBusy(true);
    setError("");
    try {
      const label = `${focusedItem.name} (${tweakedWeights ? "Tweaked" : "Copy"})`;
      await onSaveStrategy({
        name: label,
        description: summarizeStrategyWeights(activeLabWeights),
        bucketsBps: [...activeLabWeights],
      });
      setTweakedWeights(null);
      setNotice(`Saved ${label}.`);
      setTab("saved");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save copy");
    } finally {
      setBusy(false);
    }
  };

  const handleImport = async () => {
    setError("");
    const raw = importInput.trim();
    if (!raw) {
      setError(
        "Paste a ?curve=a,b,c,d,e URL, 5 comma-separated weights, or strategy JSON.",
      );
      return;
    }
    let buckets = parseCurveUrlOrCsv(raw);
    let parsedName = importName.trim();
    if (!buckets && raw.startsWith("{")) {
      try {
        const obj = JSON.parse(raw) as {
          name?: string;
          bucketsBps?: number[];
          allocation?: { weightsBps?: number[] };
        };
        const arr = obj.bucketsBps ?? obj.allocation?.weightsBps;
        if (Array.isArray(arr) && arr.length === 5) {
          buckets = parseCurveUrlOrCsv(arr.join(","));
          if (!parsedName && typeof obj.name === "string") {
            parsedName = obj.name.trim();
          }
        }
      } catch {
        // fall through to validation error
      }
    }
    if (!buckets) {
      setError(
        "Enter a valid ?curve=10,20,40,20,10 link, 5 numbers, or strategy JSON.",
      );
      return;
    }
    setBusy(true);
    try {
      await onSaveStrategy({
        name: parsedName || "Imported curve",
        description: summarizeStrategyWeights(buckets),
        bucketsBps: buckets,
      });
      setImportInput("");
      setImportName("");
      setShowImportModal(false);
      setTab("saved");
      setNotice("Imported strategy curve.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Import failed");
    } finally {
      setBusy(false);
    }
  };

  return (
    <section
      className="wrx-page wrx-strat-page mine-strat-terminal"
      aria-busy={busy}
      aria-label="Strategies"
    >
      {/* 1. Slim Sticky Multi-Asset Top Bar */}
      <div className="wrx-portfolio-topbar wrx-strat-topbar">
        <div className="wrx-portfolio-topbar-left">
          <button
            type="button"
            className="wrx-asset-select wrx-assets-picker-btn"
            aria-label="Satcoin — Select strategy asset"
            aria-haspopup="dialog"
            onClick={() => setShowAssetModal(true)}
          >
            <img
              className="wrx-asset-logo"
              src="/wen/sat-icon-small.svg"
              alt=""
              width={20}
              height={20}
            />
            <span>Satcoin</span>
            <span className="wrx-caret" aria-hidden="true">
              ▾
            </span>
          </button>

          <div
            className="wrx-assets-topbar-stats"
            aria-label="Strategy library summary"
          >
            <span className="wrx-ticker-pair">
              <b>{builtinItems.length} built-in</b>
            </span>
            <span className="wrx-ticker-pair wrx-assets-stat-hide-md">
              <b>{savedItems.length} saved</b>
            </span>
            <span className="wrx-ticker-pair wrx-assets-stat-hide-lg">
              <b>{rounds.length} rounds</b>
            </span>
          </div>
        </div>

        <div className="wrx-portfolio-topbar-right">
          <button
            type="button"
            className="wrx-icon-btn wrx-topbar-ico-btn"
            disabled={busy}
            aria-label="Import strategy"
            title="Import strategy"
            onClick={() => {
              setError("");
              setShowImportModal(true);
            }}
          >
            <ImportIcon />
          </button>
          {onRefresh && (
            <button
              type="button"
              className="wrx-icon-btn wrx-topbar-ico-btn"
              disabled={busy}
              aria-label="Reload strategies"
              title="Reload"
              onClick={onRefresh}
            >
              <RefreshCw size={14} aria-hidden="true" />
            </button>
          )}
          <button
            type="button"
            className="wrx-mini-cta"
            disabled={busy}
            onClick={() => void handleSaveCurrent()}
          >
            Save current allocation
          </button>
          {onNavigateMine && (
            <button
              type="button"
              className="wrx-primary wrx-asset-mine-cta"
              onClick={onNavigateMine}
            >
              Mine →
            </button>
          )}
        </div>
      </div>

      {/* 2. 2-Column Independently Scrollable Backtest & Replay Lab Deck */}
      <div
        className={`wrx-strat-deck mine-strat-deck${tab === "pipeline" ? " is-pipeline" : ""}`}
      >
        {/* LEFT COLUMN: Sticky Tabs + Sort/Search + Smooth Microbar Cards / Compare / Pipeline */}
        <div className="wrx-strat-left mine-strat-left">
          <div className="wrx-portfolio-mid-head">
            <div
              className="wrx-proto-toggle wrx-assets-tabs"
              role="group"
              aria-label="Strategy collections"
            >
              <button
                type="button"
                aria-pressed={tab === "builtin"}
                onClick={() => setTab("builtin")}
              >
                Built-in
              </button>
              <button
                type="button"
                aria-pressed={tab === "saved"}
                onClick={() => setTab("saved")}
              >
                Saved{savedItems.length > 0 ? ` (${savedItems.length})` : ""}
              </button>
              <button
                type="button"
                aria-pressed={tab === "compare"}
                onClick={() => setTab("compare")}
              >
                Compare ({selectedIds.length})
              </button>
              <button
                type="button"
                aria-pressed={tab === "pipeline"}
                onClick={() => setTab("pipeline")}
              >
                Pipeline
              </button>
            </div>

            {tab !== "pipeline" && (
              <div className="wrx-strat-toolbar-r">
                {tab !== "compare" && replayRounds.length > 0 && (
                  <div
                    className="wrx-proto-toggle wrx-side-mini-toggle"
                    role="group"
                    aria-label="Sort strategies by backtest"
                  >
                    {(
                      [
                        ["default", "Preset"],
                        ["net", "Net"],
                        ["hit", "Hit %"],
                        ["retained", "Retained"],
                        ["mined", "Mined"],
                      ] as const
                    ).map(([k, lbl]) => (
                      <button
                        key={k}
                        type="button"
                        aria-pressed={sortBy === k}
                        onClick={() => setSortBy(k)}
                      >
                        {lbl}
                      </button>
                    ))}
                  </div>
                )}
                <input
                  type="search"
                  name="strategy-search"
                  className="wrx-lb-search"
                  aria-label="Filter strategies"
                  placeholder="Filter strategies…"
                  value={query}
                  maxLength={160}
                  onChange={(e) => setQuery(e.target.value)}
                />
              </div>
            )}
          </div>

          {tab === "pipeline" ? (
            <MineStrategyPipeline
              walletOwner={walletOwner}
              settledRounds={rounds}
              tenMinBars={tenMinCandles}
              initialPipeline={initialPipeline}
              onConsumeInitialPipeline={onConsumeInitialPipeline}
              busy={busy}
              onApplyLiveSignal={(payload) => {
                if (onApplyPipelineSignal) {
                  onApplyPipelineSignal(payload);
                } else {
                  onUseInMine("custom", payload.weightsBps);
                }
              }}
              onLaunchDynamicSession={onLaunchDynamicPipeline}
            />
          ) : tab !== "compare" ? (
            sortedEntries.length === 0 ? (
              <div className="wrx-card wrx-portfolio-records">
                <p className="wrx-muted-line">
                  {tab === "saved"
                    ? "No saved strategies yet. Save your current allocation or import a curve above."
                    : "No strategies match your filter."}
                </p>
              </div>
            ) : (
              <div
                className="wrx-strat-grid"
                role="region"
                aria-label="Strategy cards"
              >
                {sortedEntries.map((item) => {
                  const isSelected = selectedIds.includes(item.id);
                  const isFocused = focusedItem?.id === item.id;
                  const sim = cardSims.get(item.id);
                  const netFmt = sim
                    ? formatNetSolFromLamports(sim.netSolLamports)
                    : null;
                  const edgeVsWideSol =
                    sim && wideBaselineSim && !isWideAllocation(item.buckets)
                      ? Number(
                          BigInt(sim.netSolLamports) -
                            BigInt(wideBaselineSim.netSolLamports),
                        ) / 1e9
                      : null;
                  const showEdgePill =
                    edgeVsWideSol !== null && Math.abs(edgeVsWideSol) >= 0.0005;
                  const fwdSim = item.isSaved ? forwardSims.get(item.id) : null;
                  const fwdNet = fwdSim
                    ? formatNetSolFromLamports(fwdSim.netSolLamports)
                    : null;
                  return (
                    <article
                      key={item.id}
                      className={`wrx-card wrx-strat-card${isSelected ? " is-selected" : ""}${isFocused ? " is-focused" : ""}`}
                      onClick={() => setFocusedId(item.id)}
                    >
                      <header className="wrx-strat-card-head">
                        <div className="wrx-strat-card-title">
                          <input
                            type="checkbox"
                            aria-label={`Compare ${item.name}`}
                            checked={isSelected}
                            onClick={(ev) => ev.stopPropagation()}
                            onChange={() => toggleCompare(item.id)}
                          />
                          <div>
                            <b>{item.name}</b>
                            <small>{item.subtitle}</small>
                          </div>
                        </div>
                        <div className="wrx-strat-card-badges">
                          {showEdgePill && edgeVsWideSol !== null && (
                            <span
                              className={`wrx-strat-edge-pill ${edgeVsWideSol >= 0 ? "is-pos" : "is-neg"}`}
                              title={`Simulated Net SOL delta vs Wide over ${sim?.rounds ?? 0} rounds`}
                            >
                              {edgeVsWideSol >= 0 ? "+" : "−"}
                              {Math.abs(edgeVsWideSol).toFixed(3)} vs Wide
                            </span>
                          )}
                          <code>{item.shortTag}</code>
                        </div>
                      </header>

                      <StrategyMicrobars weightsBps={item.buckets} />

                      {item.isSaved &&
                        (fwdSim && fwdNet ? (
                          <div
                            className={`wrx-forward-badge is-live${fwdNet.isPos ? " is-pos" : ""}`}
                            title="Out-of-sample forward paper-track across rounds settled after this strategy was saved"
                          >
                            <i className="wrx-forward-dot" aria-hidden="true" />
                            <span>Live</span>
                            <b>+{fwdSim.rounds}r</b>
                            <em>{fwdSim.exactHitPct.toFixed(0)}% hit</em>
                            <em>{fwdNet.text}</em>
                          </div>
                        ) : (
                          <div
                            className="wrx-forward-badge"
                            title="Out-of-sample paper-track starts automatically on the next settled round"
                          >
                            <i className="wrx-forward-dot" aria-hidden="true" />
                            <span>Forward paper-track · 0r post-save</span>
                          </div>
                        ))}

                      {sim && sim.rounds > 0 && netFmt && (
                        <div className="wrx-strat-sim-strip">
                          <span>
                            <em>Hit</em>
                            <b>{sim.exactHitPct.toFixed(1)}%</b>
                          </span>
                          <span>
                            <em>Retained</em>
                            <b>{sim.retainedPct.toFixed(1)}%</b>
                          </span>
                          <span>
                            <em>Net</em>
                            <b
                              className={
                                netFmt.isPos ? "wrx-lb-pos" : "wrx-lb-neg"
                              }
                            >
                              {netFmt.text}
                            </b>
                          </span>
                        </div>
                      )}

                      <div
                        className="wrx-strat-card-foot"
                        onClick={(ev) => ev.stopPropagation()}
                      >
                        <button
                          type="button"
                          className="wrx-primary wrx-strat-apply"
                          onClick={() => onUseInMine(item.id, item.buckets)}
                        >
                          Apply →
                        </button>
                        <div className="wrx-strat-icons">
                          <button
                            type="button"
                            className="wrx-icon-btn"
                            aria-label={`Share ${item.name}`}
                            title="Share curve link"
                            onClick={() => shareCurve(item)}
                          >
                            {copiedId === item.id ? (
                              <Check size={14} aria-hidden="true" />
                            ) : (
                              <ShareNetworkIcon />
                            )}
                          </button>
                          <button
                            type="button"
                            className="wrx-icon-btn"
                            aria-label={`Automate ${item.name}`}
                            title="Launch mining task"
                            onClick={() => onLaunchTask(item.id, item.buckets)}
                          >
                            <Zap size={14} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            className="wrx-icon-btn"
                            aria-label={`Export ${item.name}`}
                            title="Export JSON"
                            onClick={() => downloadStrategyJson(item)}
                          >
                            <Download size={14} aria-hidden="true" />
                          </button>
                          {item.isSaved && (
                            <button
                              type="button"
                              className="wrx-icon-btn"
                              aria-label={`Delete ${item.name}`}
                              title="Delete strategy"
                              disabled={busy}
                              onClick={() => void onDeleteStrategy(item.id)}
                            >
                              <Trash2 size={14} aria-hidden="true" />
                            </button>
                          )}
                        </div>
                      </div>
                    </article>
                  );
                })}
              </div>
            )
          ) : (
            <div className="wrx-card wrx-portfolio-records">
              <div className="wrx-compare-head">
                <h2>Compare strategies</h2>
                {chosenItems.length > 0 && (
                  <button
                    type="button"
                    className="wrx-mini-link"
                    onClick={() => setSelectedIds([])}
                  >
                    Clear
                  </button>
                )}
              </div>
              {chosenItems.length < 2 ? (
                <p className="wrx-muted-line">
                  Select 2 to 4 strategies using the checkboxes to compare
                  metrics and overlay curves in the Replay Lab.
                </p>
              ) : (
                (() => {
                  const rows = chosenItems.map((item, idx) => ({
                    item,
                    idx,
                    sim: cardSims.get(item.id) ?? null,
                  }));
                  const withSim = rows.filter((r) => r.sim !== null);
                  const bestHit = withSim.length
                    ? Math.max(...withSim.map((r) => r.sim!.exactHitPct))
                    : null;
                  const bestRet = withSim.length
                    ? Math.max(...withSim.map((r) => r.sim!.retainedPct))
                    : null;
                  const bestCred = withSim.length
                    ? Math.max(...withSim.map((r) => r.sim!.avgCreditPct))
                    : null;
                  const bestNet = withSim.length
                    ? withSim.reduce((a, b) =>
                        BigInt(b.sim!.netSolLamports) >
                        BigInt(a.sim!.netSolLamports)
                          ? b
                          : a,
                      )
                    : null;
                  const bestSat = withSim.length
                    ? withSim.reduce((a, b) =>
                        BigInt(b.sim!.estSatAtoms) > BigInt(a.sim!.estSatAtoms)
                          ? b
                          : a,
                      )
                    : null;
                  const bestBtc = withSim.length
                    ? withSim.reduce((a, b) =>
                        BigInt(b.sim!.estBtcAtoms) > BigInt(a.sim!.estBtcAtoms)
                          ? b
                          : a,
                      )
                    : null;
                  const bestHitRow = withSim.length
                    ? withSim.reduce((a, b) =>
                        b.sim!.exactHitPct > a.sim!.exactHitPct ? b : a,
                      )
                    : null;

                  return (
                    <>
                      {bestNet && bestHitRow && (
                        <div className="wrx-compare-winners">
                          <div className="wrx-compare-winners-head">
                            <h4>Simulated Winner Matrix</h4>
                            <span className="wrx-proto-muted">
                              {replayRounds.length}r · {replaySol} SOL/r
                            </span>
                          </div>
                          <div className="wrx-portfolio-econ-strip">
                            <span>
                              <em>Top Net SOL</em>
                              <b className="wrx-lb-pos">
                                {bestNet.item.name} (
                                {
                                  formatNetSolFromLamports(
                                    bestNet.sim!.netSolLamports,
                                  ).text
                                }
                                )
                              </b>
                            </span>
                            <span>
                              <em>Top Hit %</em>
                              <b className="wrx-lb-pos">
                                {bestHitRow.item.name} (
                                {bestHitRow.sim!.exactHitPct.toFixed(1)}%)
                              </b>
                            </span>
                            {bestSat && (
                              <span>
                                <em>Top Mined</em>
                                <b>
                                  {bestSat.item.name} (
                                  {formatSatHuman(bestSat.sim!.estSatAtoms)}{" "}
                                  WENSAT)
                                </b>
                              </span>
                            )}
                          </div>
                        </div>
                      )}
                      <div className="wrx-entry-table-scroll">
                        <table
                          className="wrx-entry-table wrx-proto-table wrx-compare-table"
                          aria-label="Strategy comparison"
                        >
                          <thead>
                            <tr>
                              <th>Strategy</th>
                              <th>A–E Split</th>
                              <th>Hit %</th>
                              <th>Retained</th>
                              <th>Credit</th>
                              <th>Net SOL</th>
                              <th>Mined</th>
                              <th>Earned</th>
                              <th />
                            </tr>
                          </thead>
                          <tbody>
                            {rows.map(({ item, idx, sim }) => {
                              const netFmt = sim
                                ? formatNetSolFromLamports(sim.netSolLamports)
                                : null;
                              const winHit =
                                sim !== null &&
                                bestHit !== null &&
                                sim.exactHitPct >= bestHit - 1e-6;
                              const winRet =
                                sim !== null &&
                                bestRet !== null &&
                                sim.retainedPct >= bestRet - 1e-6;
                              const winCred =
                                sim !== null &&
                                bestCred !== null &&
                                sim.avgCreditPct >= bestCred - 1e-6;
                              const winNet =
                                sim !== null &&
                                bestNet !== null &&
                                BigInt(sim.netSolLamports) ===
                                  BigInt(bestNet.sim!.netSolLamports);
                              const winSat =
                                sim !== null &&
                                bestSat !== null &&
                                BigInt(sim.estSatAtoms) ===
                                  BigInt(bestSat.sim!.estSatAtoms);
                              const winBtc =
                                sim !== null &&
                                bestBtc !== null &&
                                BigInt(sim.estBtcAtoms) ===
                                  BigInt(bestBtc.sim!.estBtcAtoms);
                              return (
                                <tr key={item.id}>
                                  <th scope="row">
                                    <span className="wrx-compare-strat-name">
                                      <i
                                        style={{
                                          background:
                                            OVERLAY_COLORS[
                                              idx % OVERLAY_COLORS.length
                                            ],
                                        }}
                                      />
                                      <span>{item.name}</span>
                                    </span>
                                  </th>
                                  <td>
                                    {item.buckets
                                      .map((w) => Math.round(w / 100))
                                      .join("/")}
                                  </td>
                                  <td
                                    className={
                                      winHit ? "is-winner" : "wrx-lb-pos"
                                    }
                                  >
                                    {sim
                                      ? `${sim.exactHitPct.toFixed(1)}%`
                                      : "—"}
                                  </td>
                                  <td
                                    className={winRet ? "is-winner" : undefined}
                                  >
                                    {sim
                                      ? `${sim.retainedPct.toFixed(1)}%`
                                      : "—"}
                                  </td>
                                  <td
                                    className={
                                      winCred ? "is-winner" : undefined
                                    }
                                  >
                                    {sim
                                      ? `${sim.avgCreditPct.toFixed(1)}%`
                                      : "—"}
                                  </td>
                                  <td
                                    className={
                                      winNet
                                        ? "is-winner"
                                        : netFmt
                                          ? netFmt.isPos
                                            ? "wrx-lb-pos"
                                            : "wrx-lb-neg"
                                          : undefined
                                    }
                                  >
                                    {netFmt ? netFmt.text : "—"}
                                  </td>
                                  <td
                                    className={winSat ? "is-winner" : undefined}
                                  >
                                    {sim
                                      ? `${formatSatHuman(sim.estSatAtoms)} WENSAT`
                                      : "—"}
                                  </td>
                                  <td
                                    className={
                                      winBtc ? "is-winner" : "wrx-kpi-btc"
                                    }
                                  >
                                    {sim
                                      ? `${formatBtcHuman(sim.estBtcAtoms)} BTC`
                                      : "—"}
                                  </td>
                                  <td>
                                    <button
                                      type="button"
                                      className="wrx-primary wrx-table-apply"
                                      onClick={() =>
                                        onUseInMine(item.id, item.buckets)
                                      }
                                    >
                                      Apply →
                                    </button>
                                  </td>
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                    </>
                  );
                })()
              )}
            </div>
          )}

          {error && (
            <p role="alert" className="wrx-error">
              {error}
            </p>
          )}
          {notice && (
            <p role="status" className="wrx-toast-inline">
              {notice}
            </p>
          )}
        </div>

        {/* RIGHT COLUMN: Pinned Live Historical Replay Lab (hidden in full-width Pipeline tab) */}
        {tab !== "pipeline" && (
          <aside
            className="wrx-card wrx-strat-right mine-strat-right"
            aria-label="Live Historical Replay Lab"
          >
            <header className="wrx-strat-lab-head">
              <div className="wrx-strat-lab-title">
                <h2>
                  {focusedItem?.name ?? "Replay Lab"}
                  {tweakedWeights ? " *" : ""}
                </h2>
                <div className="wrx-strat-lab-head-controls">
                  <button
                    type="button"
                    className={`wrx-mini-link${tweakOpen ? " is-active" : ""}`}
                    aria-pressed={tweakOpen}
                    onClick={() => setTweakOpen((v) => !v)}
                    title="Live tweak A–E weights and re-simulate"
                  >
                    Tweak
                  </button>
                  <div
                    className="wrx-proto-toggle wrx-side-mini-toggle"
                    role="group"
                    aria-label="Replay timeframe"
                  >
                    {(["24h", "7d", "all"] as const).map((w) => (
                      <button
                        key={w}
                        type="button"
                        aria-pressed={replayWindow === w}
                        onClick={() => setReplayWindow(w)}
                      >
                        {w === "all" ? "All" : w}
                      </button>
                    ))}
                  </div>
                </div>
              </div>
            </header>

            <div className="wrx-strat-lab-body mine-strat-lab-body">
              <div className="wrx-strat-drag-hint">
                <span>Drag A–E bars to shape</span>
                {tweakedWeights && (
                  <button
                    type="button"
                    className="wrx-mini-link"
                    onClick={() => setTweakedWeights(null)}
                  >
                    Reset
                  </button>
                )}
              </div>
              <StrategyMicrobars
                weightsBps={activeLabWeights}
                interactive={true}
                onChangeWeights={(next) => setTweakedWeights(next)}
              />

              {tweakOpen && (
                <div
                  className="wrx-strat-tweaker"
                  aria-label="Live curve weight sliders"
                >
                  {RANGE_LABELS.map((letter, i) => (
                    <label key={letter} className="wrx-strat-tweak-row">
                      <span style={{ color: RANGE_TEXT_COLORS[i] }}>
                        {letter}
                      </span>
                      <input
                        type="range"
                        min={0}
                        max={100}
                        step={1}
                        name={`tweak-${letter}`}
                        aria-label={`Range ${letter} weight`}
                        value={Math.round((activeLabWeights[i] ?? 0) / 100)}
                        onChange={(e) =>
                          setTweakedWeights(
                            rebalanceBucketsBps(
                              activeLabWeights,
                              i,
                              Number(e.target.value) * 100,
                            ),
                          )
                        }
                      />
                      <b>{Math.round((activeLabWeights[i] ?? 0) / 100)}%</b>
                    </label>
                  ))}
                  {tweakedWeights && (
                    <button
                      type="button"
                      className="wrx-mini-link"
                      onClick={() => setTweakedWeights(null)}
                    >
                      Reset curve
                    </button>
                  )}
                </div>
              )}

              <div className="wrx-strat-sol-bar">
                <span>SOL / round</span>
                <div
                  className="wrx-proto-toggle wrx-side-mini-toggle"
                  role="group"
                  aria-label="Simulated SOL per round"
                >
                  {REPLAY_SOL_CHIPS.map((v) => (
                    <button
                      key={v}
                      type="button"
                      aria-pressed={replaySol === v}
                      onClick={() => setReplaySol(v)}
                    >
                      {v}
                    </button>
                  ))}
                </div>
              </div>

              {!focusedSim || focusedSim.rounds === 0 ? (
                <p className="wrx-muted-line">
                  Settled rounds will appear here for live replay backtesting.
                </p>
              ) : (
                <>
                  <div className="wrx-strat-lab-kpis">
                    <div className="wrx-proto-kpi">
                      <span>Hit %</span>
                      <b className="wrx-lb-pos">
                        {focusedSim.exactHitPct.toFixed(1)}%
                      </b>
                    </div>
                    <div className="wrx-proto-kpi">
                      <span>SOL retained</span>
                      <b>{focusedSim.retainedPct.toFixed(1)}%</b>
                    </div>
                    <div className="wrx-proto-kpi">
                      <span>Net</span>
                      {(() => {
                        const nf = formatNetSolFromLamports(
                          focusedSim.netSolLamports,
                        );
                        return (
                          <b className={nf.isPos ? "wrx-lb-pos" : "wrx-lb-neg"}>
                            {nf.text}
                          </b>
                        );
                      })()}
                    </div>
                    <div className="wrx-proto-kpi">
                      <span>Mined</span>
                      <b>{formatSatHuman(focusedSim.estSatAtoms)} WENSAT</b>
                    </div>
                  </div>

                  {/* Cumulative Net SOL vs Wide Baseline (or Multi-Curve Overlay) + Instant Crosshair */}
                  {focusedSim.cumSeries.length > 1 &&
                    (() => {
                      const pts = focusedSim.cumSeries;
                      const base = wideBaselineSim?.cumSeries ?? [];
                      const isOverlay = overlaySims.length >= 2;
                      const allVals = [
                        0,
                        ...pts.map((p) => p.cumNetSol),
                        ...base.map((p) => p.cumNetSol),
                        ...(isOverlay
                          ? overlaySims.flatMap((o) =>
                              o.sim.cumSeries.map((p) => p.cumNetSol),
                            )
                          : []),
                      ];
                      const minV = Math.min(...allVals);
                      const maxV = Math.max(...allVals);
                      const span = Math.max(0.0001, maxV - minV);
                      const W = 330;
                      const H = 108;
                      const padL = 6;
                      const padR = 6;
                      const padT = 10;
                      const padB = 18;
                      const plotW = W - padL - padR;
                      const plotH = H - padT - padB;
                      const stepX = plotW / (pts.length - 1);
                      const toY = (v: number) =>
                        padT + plotH - ((v - minV) / span) * plotH;
                      const zeroY = toY(0);
                      const stratCoords = pts.map((p, i) => ({
                        x: padL + i * stepX,
                        y: toY(p.cumNetSol),
                      }));
                      const baseCoords =
                        base.length === pts.length
                          ? base.map((p, i) => ({
                              x: padL + i * stepX,
                              y: toY(p.cumNetSol),
                            }))
                          : [];
                      const stratCurveD = smoothEquityPath(
                        stratCoords,
                        padT,
                        padT + plotH,
                      );
                      const stratAreaD =
                        stratCoords.length > 1
                          ? `${stratCurveD} L${stratCoords[stratCoords.length - 1].x.toFixed(1)},${(padT + plotH).toFixed(1)} L${stratCoords[0].x.toFixed(1)},${(padT + plotH).toFixed(1)} Z`
                          : "";
                      const baseCurveD =
                        baseCoords.length > 1
                          ? smoothEquityPath(baseCoords, padT, padT + plotH)
                          : "";
                      const divPolyPoints =
                        !isOverlay && baseCoords.length === stratCoords.length
                          ? [
                              ...stratCoords.map(
                                (p) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`,
                              ),
                              ...[...baseCoords]
                                .reverse()
                                .map(
                                  (p) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`,
                                ),
                            ].join(" ")
                          : "";
                      const lastPt = stratCoords[stratCoords.length - 1];
                      const lastNet = pts[pts.length - 1].cumNetSol;
                      const baseLast = base.length
                        ? base[base.length - 1].cumNetSol
                        : 0;
                      const vsWide = lastNet - baseLast;
                      const activeIdx =
                        hoverReplayIdx !== null &&
                        hoverReplayIdx >= 0 &&
                        hoverReplayIdx < pts.length
                          ? hoverReplayIdx
                          : null;
                      const hoveredPt =
                        activeIdx !== null ? pts[activeIdx] : null;
                      const hx =
                        activeIdx !== null ? padL + activeIdx * stepX : null;
                      const hy = hoveredPt ? toY(hoveredPt.cumNetSol) : null;

                      return (
                        <div className="wrx-strat-replay-chart">
                          <div className="wrx-strat-replay-legend">
                            {hoveredPt ? (
                              <>
                                <span>#{hoveredPt.slot}</span>
                                <b
                                  className={
                                    hoveredPt.cumNetSol >= 0
                                      ? "wrx-lb-pos"
                                      : "wrx-lb-neg"
                                  }
                                >
                                  {hoveredPt.cumNetSol >= 0 ? "+" : "−"}
                                  {Math.abs(hoveredPt.cumNetSol).toFixed(3)} SOL
                                </b>
                              </>
                            ) : isOverlay ? (
                              <span>
                                Overlay ({overlaySims.length} curves ·{" "}
                                {pts.length}r)
                              </span>
                            ) : (
                              <>
                                <span>vs Wide ({pts.length}r)</span>
                                <b
                                  className={
                                    vsWide >= 0 ? "wrx-lb-pos" : "wrx-lb-neg"
                                  }
                                >
                                  {vsWide >= 0 ? "+" : "−"}
                                  {Math.abs(vsWide).toFixed(3)} SOL
                                </b>
                              </>
                            )}
                          </div>
                          <svg
                            className="wrx-asset-svg wrx-interactive-svg"
                            viewBox={`0 0 ${W} ${H}`}
                            role="img"
                            aria-label="Cumulative simulated Net SOL vs Wide baseline"
                            onMouseLeave={() => setHoverReplayIdx(null)}
                            onMouseMove={(ev) => {
                              const rect =
                                ev.currentTarget.getBoundingClientRect();
                              const frac = Math.max(
                                0,
                                Math.min(
                                  1,
                                  (ev.clientX - rect.left) /
                                    Math.max(1, rect.width),
                                ),
                              );
                              setHoverReplayIdx(
                                Math.round(frac * (pts.length - 1)),
                              );
                            }}
                          >
                            <defs>
                              <linearGradient
                                id="wrxReplayAreaGrad"
                                x1="0%"
                                y1="0%"
                                x2="0%"
                                y2="100%"
                              >
                                <stop
                                  offset="0%"
                                  stopColor={
                                    vsWide >= 0
                                      ? "var(--mine-w2-pos)"
                                      : "var(--mine-w2-neg)"
                                  }
                                  stopOpacity="0.22"
                                />
                                <stop
                                  offset="100%"
                                  stopColor={
                                    vsWide >= 0
                                      ? "var(--mine-w2-pos)"
                                      : "var(--mine-w2-neg)"
                                  }
                                  stopOpacity="0"
                                />
                              </linearGradient>
                            </defs>
                            <line
                              x1={padL}
                              y1={zeroY}
                              x2={W - padR}
                              y2={zeroY}
                              stroke="var(--wt-muted)"
                              strokeWidth="1"
                              strokeDasharray="2 3"
                              opacity="0.4"
                            />
                            {divPolyPoints && (
                              <polygon
                                points={divPolyPoints}
                                fill={
                                  vsWide >= 0
                                    ? "var(--mine-w2-pos)"
                                    : "var(--mine-w2-neg)"
                                }
                                opacity="0.14"
                              />
                            )}
                            {!isOverlay && stratAreaD && (
                              <path
                                d={stratAreaD}
                                fill="url(#wrxReplayAreaGrad)"
                              />
                            )}
                            {baseCurveD && (
                              <path
                                fill="none"
                                stroke="var(--wt-muted)"
                                strokeWidth="1.3"
                                strokeDasharray="4 3"
                                opacity="0.6"
                                d={baseCurveD}
                              />
                            )}
                            {isOverlay ? (
                              overlaySims.map((o) => (
                                <path
                                  key={o.id}
                                  fill="none"
                                  stroke={o.color}
                                  strokeWidth="1.9"
                                  strokeLinecap="round"
                                  strokeLinejoin="round"
                                  d={smoothEquityPath(
                                    o.sim.cumSeries.map((p, i) => ({
                                      x: padL + i * stepX,
                                      y: toY(p.cumNetSol),
                                    })),
                                    padT,
                                    padT + plotH,
                                  )}
                                />
                              ))
                            ) : (
                              <>
                                <path
                                  fill="none"
                                  stroke={
                                    vsWide >= 0
                                      ? "var(--mine-w2-pos)"
                                      : "var(--mine-w2-neg)"
                                  }
                                  strokeWidth="2.1"
                                  strokeLinecap="round"
                                  strokeLinejoin="round"
                                  d={stratCurveD}
                                />
                                {lastPt && (
                                  <g>
                                    <circle
                                      cx={lastPt.x}
                                      cy={lastPt.y}
                                      r="6.5"
                                      fill={
                                        vsWide >= 0
                                          ? "var(--mine-w2-pos)"
                                          : "var(--mine-w2-neg)"
                                      }
                                      opacity="0.24"
                                    />
                                    <circle
                                      cx={lastPt.x}
                                      cy={lastPt.y}
                                      r="3.2"
                                      fill={
                                        vsWide >= 0
                                          ? "var(--mine-w2-pos)"
                                          : "var(--mine-w2-neg)"
                                      }
                                      stroke="var(--wt-surface)"
                                      strokeWidth="1"
                                    />
                                  </g>
                                )}
                              </>
                            )}
                            {hx !== null && hy !== null && (
                              <>
                                <line
                                  x1={hx}
                                  y1={padT}
                                  x2={hx}
                                  y2={padT + plotH}
                                  stroke="var(--wt-text)"
                                  strokeWidth="1"
                                  strokeDasharray="2 2"
                                  opacity="0.45"
                                />
                                {!isOverlay && (
                                  <circle
                                    cx={hx}
                                    cy={hy}
                                    r="3.6"
                                    fill={
                                      vsWide >= 0
                                        ? "var(--mine-w2-pos)"
                                        : "var(--mine-w2-neg)"
                                    }
                                    stroke="var(--wt-surface)"
                                    strokeWidth="1"
                                  />
                                )}
                              </>
                            )}
                            <line
                              x1={padL}
                              y1={padT + plotH}
                              x2={W - padR}
                              y2={padT + plotH}
                              stroke="var(--wt-border)"
                              strokeWidth="1"
                            />
                            <text
                              x={padL}
                              y={H - 3}
                              fill="var(--wt-muted)"
                              fontSize="9"
                            >
                              #{pts[0].slot}
                            </text>
                            <text
                              x={W - padR}
                              y={H - 3}
                              textAnchor="end"
                              fill="var(--wt-muted)"
                              fontSize="9"
                            >
                              #{pts[pts.length - 1].slot}
                            </text>
                          </svg>
                          {isOverlay && (
                            <div className="wrx-overlay-legend">
                              {overlaySims.map((o) => (
                                <span key={o.id}>
                                  <i style={{ background: o.color }} />
                                  {o.name}
                                </span>
                              ))}
                            </div>
                          )}
                        </div>
                      );
                    })()}

                  <div className="wrx-strat-lab-meta">
                    <span>
                      <em>Avg credit</em>
                      <b>{focusedSim.avgCreditPct.toFixed(1)}%</b>
                    </span>
                    <span>
                      <em>Earned</em>
                      <b className="wrx-kpi-btc">
                        {formatBtcHuman(focusedSim.estBtcAtoms)} BTC
                      </b>
                    </span>
                  </div>

                  <div
                    className="wrx-sim-dots"
                    aria-label="Recent round outcomes"
                  >
                    {focusedSim.outcomes.map((o) => (
                      <span
                        key={o.slot}
                        className={`wrx-sim-dot is-${o.kind}`}
                        title={`#${o.slot} · ${o.win === null ? "Void" : `Win ${RANGE_LABELS[o.win]}`} · ${o.retPct.toFixed(1)}% SOL back`}
                      >
                        {o.win === null ? "—" : RANGE_LABELS[o.win]}
                      </span>
                    ))}
                  </div>
                </>
              )}
            </div>

            {focusedItem && (
              <div className="wrx-composer-foot wrx-strat-lab-foot">
                <button
                  type="button"
                  className="wrx-primary wrx-desktop-review"
                  onClick={() =>
                    onUseInMine(
                      tweakedWeights ? "custom" : focusedItem.id,
                      activeLabWeights,
                    )
                  }
                >
                  Apply →
                </button>
                <button
                  type="button"
                  className="wrx-strat-copy-btn"
                  disabled={busy}
                  onClick={() => void handleSaveFocusedCopy()}
                >
                  {tweakedWeights ? "Save tweaked" : "Save copy"}
                </button>
              </div>
            )}
          </aside>
        )}
      </div>

      {/* 3. Pinned Bottom Telemetry Bar */}
      <footer
        className="wrx-telemetry-bar wrx-assets-telemetry wrx-strat-telemetry"
        role="region"
        aria-label="Strategies status bar"
      >
        <span className="wrx-tel-item">
          <i className={`wrx-tel-dot ${online ? "is-ok" : "is-warn"}`} />
          {online ? "Live" : "Offline"}
        </span>
        <span className="wrx-tel-item">{builtinItems.length} built-in</span>
        <span className="wrx-tel-item wrx-tel-hide-md">
          {savedItems.length} saved
        </span>
        <span className="wrx-tel-group-right">
          <span className="wrx-tel-item wrx-tel-hide-md">
            Backtest {rounds.length} rounds
          </span>
          {crowdWinPct !== null && Number.isFinite(crowdWinPct) && (
            <span className="wrx-tel-item">
              Crowd win {crowdWinPct.toFixed(1)}%
            </span>
          )}
          <ShellFooterVersion />
        </span>
      </footer>

      {/* Asset Scope Modal */}
      {showAssetModal && (
        <Dialog
          title="Mining markets"
          className="mine-dialog"
          onClose={() => setShowAssetModal(false)}
        >
          <section
            className="wrx-markets-drawer wrx-assets-modal-drawer"
            aria-label="Select strategy asset"
          >
            <button
              type="button"
              className="wrx-market-row is-active"
              onClick={() => setShowAssetModal(false)}
            >
              <span className="wrx-market-id">
                <img
                  src="/wen/sat-icon-small.svg"
                  width={22}
                  height={22}
                  alt=""
                />
                <span>
                  <b>Satcoin</b>
                  <small>WENSAT · BTC / USD · 10m</small>
                </span>
              </span>
              <span className="wrx-market-price">
                <b>{rounds.length} rounds</b>
                <small>{builtinItems.length} built-in</small>
              </span>
            </button>
          </section>
        </Dialog>
      )}

      {/* Import Strategy Modal */}
      {showImportModal && (
        <Dialog
          title="Import strategy"
          className="mine-dialog"
          onClose={() => setShowImportModal(false)}
        >
          <div className="mine-modal-form">
            <div className="mine-field">
              <label htmlFor="mine-strat-import-name">Name</label>
              <input
                id="mine-strat-import-name"
                type="text"
                className="mine-modal-input"
                placeholder="Imported curve"
                maxLength={80}
                value={importName}
                onChange={(e) => setImportName(e.target.value)}
              />
            </div>
            <div className="mine-field">
              <label htmlFor="mine-strat-import-val">
                Curve link, 5 weights, or JSON
              </label>
              <textarea
                id="mine-strat-import-val"
                className="mine-modal-input wrx-strat-import-area"
                placeholder="Paste ?curve=10,20,40,20,10, 5 weights, or strategy JSON"
                rows={4}
                value={importInput}
                onChange={(e) => setImportInput(e.target.value)}
              />
            </div>
            {error && (
              <p role="alert" className="wrx-error">
                {error}
              </p>
            )}
            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setShowImportModal(false)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={busy}
                onClick={() => void handleImport()}
              >
                Import
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </section>
  );
}
