import { useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import {
  Check,
  Copy,
  Download,
  Play,
  Plus,
  RefreshCw,
  Trash2,
  Zap,
} from "../../icons";
import type {
  LeaderboardRound,
  SavedStrategy,
  SimulateResponse,
  StrategyPreset,
} from "../../mining-lv1x";
import {
  distributionMicrobarHeights,
  RANGE_LABELS,
  RANGE_SPECTRUM_COLORS,
  rangeMicrobarColor,
  rebalanceBucketsBps,
} from "../MineAllocationCurve";

type StratTab = "builtin" | "saved" | "compare";
type SortKey = "preset" | "net" | "hit" | "retained" | "sat";
type ReplayWindow = "24h" | "7d" | "all";

const COMPARE_COLORS = [
  "var(--wt-ok-fill)",
  "var(--wt-cyan)",
  "var(--wt-warn)",
  "var(--wt-accent)",
] as const;

interface StratItem {
  id: string;
  name: string;
  description: string;
  buckets: number[];
  isSaved: boolean;
}

interface LocalBacktestResult {
  rounds: number;
  exactHits: number;
  exactHitPct: number;
  retainedPct: number;
  netSol: number;
  estSat: number;
  pts: Array<{
    slot: number;
    cumNetSol: number;
    roundNetSol: number;
    kind: "exact" | "near" | "miss";
    winCode: string;
  }>;
}

function replayCurveAgainstRounds(
  bucketsBps: readonly number[],
  rounds: readonly LeaderboardRound[],
  perRoundSol: number,
): LocalBacktestResult {
  const weights = [0, 1, 2, 3, 4].map((i) =>
    Math.max(0, Number(bucketsBps[i] ?? 0) / 10000),
  );
  const wSum = weights.reduce((a, b) => a + b, 0) || 1;
  const norm = weights.map((w) => w / wSum);
  const ordered = [...rounds].reverse();
  let cumNetSol = 0;
  let totalCommitted = 0;
  let totalReturned = 0;
  let exactHits = 0;
  let estSat = 0;
  const pts: LocalBacktestResult["pts"] = [];

  for (const r of ordered) {
    const win = Math.max(0, Math.min(4, r.winningRange ?? 2));
    const exactW = norm[win];
    const nearW = (win > 0 ? norm[win - 1] : 0) + (win < 4 ? norm[win + 1] : 0);
    const farW = Math.max(0, 1 - exactW - nearW);
    const returned =
      perRoundSol * (exactW * 0.995 + nearW * 0.99 + farW * 0.97);
    const roundNetSol = returned - perRoundSol;
    totalCommitted += perRoundSol;
    totalReturned += returned;
    cumNetSol += roundNetSol;
    if (exactW >= 0.2) exactHits += 1;
    const creditShare = exactW * 1 + nearW * 0.35;
    const poolRatio = perRoundSol / Math.max(perRoundSol, r.poolSol || 1);
    estSat += Math.max(0, (r.minerSat || 10) * poolRatio * creditShare);
    pts.push({
      slot: r.roundSlot,
      cumNetSol,
      roundNetSol,
      kind: exactW >= 0.2 ? "exact" : nearW >= 0.2 ? "near" : "miss",
      winCode: r.code || RANGE_LABELS[win],
    });
  }

  return {
    rounds: ordered.length,
    exactHits,
    exactHitPct: ordered.length > 0 ? (exactHits / ordered.length) * 100 : 0,
    retainedPct:
      totalCommitted > 0 ? (totalReturned / totalCommitted) * 100 : 100,
    netSol: cumNetSol,
    estSat,
    pts,
  };
}

function parseCurveInput(raw: string): number[] | null {
  const s = raw.trim();
  if (!s) return null;
  let listRaw = s;
  const idx = s.indexOf("curve=");
  if (idx >= 0) {
    listRaw = s.slice(idx + 6).split(/[&#\s]/)[0] ?? "";
  }
  const parts = listRaw.split(",").map((x) => Number(x.trim()));
  if (parts.length !== 5 || parts.some((n) => !Number.isFinite(n) || n < 0)) {
    return null;
  }
  const sum = parts.reduce((a, b) => a + b, 0);
  if (sum <= 0) return null;
  const bps = parts.map((n) => Math.round((n / sum) * 10000));
  const diff = 10000 - bps.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    bps[2] = Math.max(0, bps[2] + diff);
  }
  return bps;
}

function SmoothMicrobars({
  bucketsBps,
  height = 56,
}: {
  bucketsBps: readonly number[];
  height?: number;
}) {
  const pcts = [0, 1, 2, 3, 4].map((i) =>
    Math.max(0, (bucketsBps[i] ?? 0) / 100),
  );
  const bars = distributionMicrobarHeights(pcts, 8);
  return (
    <div className="mine-strat-chart">
      <div className="mine-strat-microbars" style={{ height }}>
        {RANGE_LABELS.map((code, rIdx) => (
          <div
            key={code}
            className="mine-strat-bar-group"
            title={`${code}: ${pcts[rIdx].toFixed(0)}%`}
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
        ))}
      </div>
      <div className="mine-strat-axis">
        {RANGE_LABELS.map((code, i) => (
          <div key={code}>
            <b style={{ color: RANGE_SPECTRUM_COLORS[i] }}>{code}</b>
            <span>{Math.round(pcts[i])}%</span>
          </div>
        ))}
      </div>
    </div>
  );
}

interface MineStrategiesPageProps {
  presets: StrategyPreset[];
  savedStrategies: SavedStrategy[];
  currentWeightsBps?: number[];
  rounds?: LeaderboardRound[];
  onSaveStrategy: (input: {
    name: string;
    description: string;
    bucketsBps: number[];
  }) => Promise<void>;
  onDeleteStrategy: (id: string) => Promise<void>;
  onSimulate: (
    bucketsBps: number[],
    perRoundSol: number,
  ) => Promise<SimulateResponse>;
  onUseInMine: (id: string, weightsBps: number[]) => void;
  onLaunchTask: (id: string, weightsBps: number[]) => void;
  onNavigateMine?: () => void;
  onRefresh?: () => void;
}

export function MineStrategiesPage({
  presets,
  savedStrategies,
  currentWeightsBps = [2000, 2000, 2000, 2000, 2000],
  rounds = [],
  onSaveStrategy,
  onDeleteStrategy,
  onSimulate,
  onUseInMine,
  onLaunchTask,
  onNavigateMine,
  onRefresh,
}: MineStrategiesPageProps) {
  const [tab, setTab] = useState<StratTab>("builtin");
  const [sortBy, setSortBy] = useState<SortKey>("preset");
  const [search, setSearch] = useState("");
  const [replayWin, setReplayWin] = useState<ReplayWindow>("all");
  const [perRoundSol, setPerRoundSol] = useState(0.1);
  const [focusedId, setFocusedId] = useState<string>("wide");
  const [tweakOpen, setTweakOpen] = useState(false);
  const [tweakWeights, setTweakWeights] = useState<number[] | null>(null);
  const [hoveredReplayIdx, setHoveredReplayIdx] = useState<number | null>(null);
  const [compareIds, setCompareIds] = useState<string[]>([]);
  const [showImportModal, setShowImportModal] = useState(false);
  const [showAssetModal, setShowAssetModal] = useState(false);
  const [importText, setImportText] = useState("");
  const [importName, setImportName] = useState("Imported Curve");
  const [copiedId, setCopiedId] = useState("");
  const [simResult, setSimResult] = useState<{
    name: string;
    buckets: number[];
    res: SimulateResponse;
  } | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  // Dynamic "Auto Hit Curve" derived from recent settled rounds (1:1 WEN)
  const autoHitCurveBps = useMemo(() => {
    if (rounds.length < 3) return null;
    const counts = [0, 0, 0, 0, 0];
    for (const r of rounds.slice(0, 48)) {
      const w = r.winningRange;
      if (typeof w === "number" && w >= 0 && w < 5) counts[w]++;
    }
    const sum = counts.reduce((a, b) => a + b, 0);
    if (sum <= 0) return null;
    const raw = counts.map((c) => Math.round((c / sum) * 100) * 100);
    const diff = 10000 - raw.reduce((a, b) => a + b, 0);
    raw[2] = Math.max(0, raw[2] + diff);
    return raw;
  }, [rounds]);

  const builtinItems: StratItem[] = useMemo(() => {
    const base = presets
      .filter((p) => p.id !== "custom")
      .map((p) => ({
        id: p.id,
        name: p.name,
        description: p.description,
        buckets: p.bucketsBps,
        isSaved: false,
      }));
    if (autoHitCurveBps) {
      base.push({
        id: "auto-hit-curve",
        name: "Auto Hit Curve",
        description: "Empirical A–E distribution from recent rounds",
        buckets: autoHitCurveBps,
        isSaved: false,
      });
    }
    return base;
  }, [presets, autoHitCurveBps]);

  const savedItems: StratItem[] = useMemo(
    () =>
      savedStrategies.map((s) => ({
        id: s.id,
        name: s.name,
        description: s.description || "Custom saved strategy",
        buckets: s.bucketsBps,
        isSaved: true,
      })),
    [savedStrategies],
  );

  const allItems = useMemo(
    () => [...builtinItems, ...savedItems],
    [builtinItems, savedItems],
  );

  const replayRounds = useMemo(() => {
    if (replayWin === "24h") return rounds.slice(0, 144);
    if (replayWin === "7d") return rounds.slice(0, 500);
    return rounds;
  }, [rounds, replayWin]);

  const backtestById = useMemo(() => {
    const map = new Map<string, LocalBacktestResult>();
    for (const item of allItems) {
      map.set(
        item.id,
        replayCurveAgainstRounds(item.buckets, replayRounds, perRoundSol),
      );
    }
    return map;
  }, [allItems, replayRounds, perRoundSol]);

  const wideBaseline = useMemo(
    () =>
      replayCurveAgainstRounds(
        [2000, 2000, 2000, 2000, 2000],
        replayRounds,
        perRoundSol,
      ),
    [replayRounds, perRoundSol],
  );

  const visibleItems = useMemo(() => {
    const base = tab === "saved" ? savedItems : builtinItems;
    const q = search.trim().toLowerCase();
    const filtered = q
      ? base.filter(
          (i) =>
            i.name.toLowerCase().includes(q) ||
            i.description.toLowerCase().includes(q),
        )
      : [...base];
    if (sortBy === "preset") return filtered;
    return filtered.sort((a, b) => {
      const ba = backtestById.get(a.id);
      const bb = backtestById.get(b.id);
      if (!ba || !bb) return 0;
      if (sortBy === "net") return bb.netSol - ba.netSol;
      if (sortBy === "hit") return bb.exactHitPct - ba.exactHitPct;
      if (sortBy === "retained") return bb.retainedPct - ba.retainedPct;
      return bb.estSat - ba.estSat;
    });
  }, [tab, builtinItems, savedItems, search, sortBy, backtestById]);

  const focusedItem =
    allItems.find((i) => i.id === focusedId) ?? allItems[0] ?? null;

  const activeLabWeights = tweakWeights ??
    focusedItem?.buckets ?? [2000, 2000, 2000, 2000, 2000];

  const activeLabBacktest = useMemo(
    () => replayCurveAgainstRounds(activeLabWeights, replayRounds, perRoundSol),
    [activeLabWeights, replayRounds, perRoundSol],
  );

  const comparedItems = useMemo(
    () =>
      compareIds
        .map((id) => allItems.find((x) => x.id === id))
        .filter(Boolean) as StratItem[],
    [compareIds, allItems],
  );

  function selectStrategy(item: StratItem) {
    setFocusedId(item.id);
    setTweakWeights(null);
  }

  function toggleCompare(id: string) {
    setCompareIds((prev) => {
      if (prev.includes(id)) return prev.filter((x) => x !== id);
      if (prev.length >= 4) return [...prev.slice(1), id];
      return [...prev, id];
    });
  }

  function copyShareLink(item: StratItem) {
    const pcts = item.buckets.map((w) => Math.round(w / 100)).join(",");
    const link = `${window.location.origin}/#mine?curve=${pcts}`;
    void navigator.clipboard?.writeText(link);
    setCopiedId(item.id);
    window.setTimeout(() => setCopiedId((c) => (c === item.id ? "" : c)), 1400);
  }

  async function handleSimulate(item: StratItem) {
    selectStrategy(item);
    setBusy(true);
    setError("");
    try {
      const res = await onSimulate(
        item.buckets,
        Math.max(0.01, perRoundSol || 0.1),
      );
      setSimResult({ name: item.name, buckets: item.buckets, res });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Simulation failed");
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveCopy(name: string, buckets: number[]) {
    setBusy(true);
    setError("");
    try {
      await onSaveStrategy({
        name,
        description: "Saved from Replay Lab",
        bucketsBps: buckets,
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save strategy");
    } finally {
      setBusy(false);
    }
  }

  async function handleImport() {
    setError("");
    const parsed = parseCurveInput(importText);
    if (!parsed) {
      setError(
        "Paste a ?curve=a,b,c,d,e URL or 5 comma-separated weights (e.g. 10,20,40,20,10).",
      );
      return;
    }
    setBusy(true);
    try {
      await onSaveStrategy({
        name: importName.trim() || "Imported Curve",
        description: "Imported WEN curve",
        bucketsBps: parsed,
      });
      setImportText("");
      setShowImportModal(false);
      setTab("saved");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Import failed");
    } finally {
      setBusy(false);
    }
  }

  function exportJson() {
    const payload = JSON.stringify(allItems, null, 2);
    const blob = new Blob([payload], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "fased-mining-strategies.json";
    a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  const netVsWide = activeLabBacktest.netSol - wideBaseline.netSol;

  return (
    <div
      className="mine-strat-terminal"
      aria-label="Mining Strategy Library and Backtester"
    >
      {/* 1. Slim Sticky Topbar (1:1 WEN) */}
      <div className="mine-sub-topbar">
        <div className="mine-sub-topbar-left">
          <button
            type="button"
            className="mine-asset-picker-btn"
            aria-label="Select strategy asset"
            aria-haspopup="dialog"
            onClick={() => setShowAssetModal(true)}
          >
            <img
              src="/wen/sat-icon-small.svg"
              alt=""
              width={20}
              height={20}
              aria-hidden="true"
            />
            <span>Satcoin</span>
            <span className="mine-rail-caret" aria-hidden="true">
              ▾
            </span>
          </button>
          <div className="mine-sub-topbar-stats">
            <span>
              <b>{builtinItems.length} built-in</b>
            </span>
            <span className="mine-hide-md">
              <b>{savedItems.length} saved</b>
            </span>
            <span className="mine-hide-lg">
              <b>{rounds.length} rounds</b>
            </span>
          </div>
        </div>

        <div className="mine-sub-topbar-right">
          <button
            type="button"
            className="icon-btn"
            aria-label="Import strategy curve"
            title="Import curve"
            onClick={() => setShowImportModal(true)}
          >
            <Plus size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="icon-btn"
            aria-label="Export strategies JSON"
            title="Export JSON"
            onClick={exportJson}
          >
            <Download size={14} aria-hidden="true" />
          </button>
          {onRefresh && (
            <button
              type="button"
              className="icon-btn"
              aria-label="Reload strategies"
              title="Reload"
              onClick={onRefresh}
            >
              <RefreshCw size={14} aria-hidden="true" />
            </button>
          )}
          <button
            type="button"
            className="wt-btn-soft mine-hide-sm"
            disabled={busy}
            onClick={() =>
              void handleSaveCopy("Current Mine Curve", currentWeightsBps)
            }
          >
            Save Current
          </button>
          {onNavigateMine && (
            <button
              type="button"
              className="wt-btn-rose-sm"
              onClick={onNavigateMine}
            >
              Mine →
            </button>
          )}
        </div>
      </div>

      {/* 2. 2-Column Independently Scrollable Replay Lab Deck */}
      <div className="mine-strat-deck">
        {/* LEFT COLUMN: Tabs + Sort + Search + Smooth Microbar Strategy Cards */}
        <div className="mine-strat-left">
          <div className="mine-assets-mid-head">
            <div className="wt-seg" role="tablist" aria-label="Strategy views">
              <button
                type="button"
                role="tab"
                aria-selected={tab === "builtin"}
                aria-pressed={tab === "builtin"}
                onClick={() => setTab("builtin")}
              >
                Built-in{" "}
                <span className="mine-tab-badge">{builtinItems.length}</span>
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "saved"}
                aria-pressed={tab === "saved"}
                onClick={() => setTab("saved")}
              >
                Saved{" "}
                {savedItems.length > 0 && (
                  <span className="mine-tab-badge">{savedItems.length}</span>
                )}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "compare"}
                aria-pressed={tab === "compare"}
                onClick={() => setTab("compare")}
              >
                Compare{" "}
                {comparedItems.length > 0 && (
                  <span className="mine-tab-badge">{comparedItems.length}</span>
                )}
              </button>
            </div>

            {tab !== "compare" && (
              <div className="mine-strat-toolbar-r">
                <div
                  className="wt-seg mine-seg-mini"
                  role="group"
                  aria-label="Sort strategies by backtest"
                >
                  {(
                    [
                      ["preset", "Preset"],
                      ["net", "Net"],
                      ["hit", "Hit %"],
                      ["retained", "Retained"],
                      ["sat", "Mined"],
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
                <input
                  type="search"
                  className="mine-assets-filter-input mine-strat-search"
                  aria-label="Search strategies"
                  placeholder="Search…"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                />
              </div>
            )}
          </div>

          {error && <p className="mine-error">{error}</p>}

          {tab === "compare" ? (
            <div className="wt-wpanel mine-subpanel">
              <div className="mine-section-head">
                <h2>Side-by-Side Comparison</h2>
                {comparedItems.length > 0 && (
                  <button
                    type="button"
                    className="mine-link-btn"
                    onClick={() => setCompareIds([])}
                  >
                    Clear
                  </button>
                )}
              </div>
              {comparedItems.length < 2 ? (
                <p className="mine-muted-note">
                  Select 2 to 4 strategies using the Compare checkboxes to
                  overlay their backtest curves.
                </p>
              ) : (
                <div className="mine-table-scroll">
                  <table
                    className="mine-table"
                    aria-label="Strategy comparison"
                  >
                    <thead>
                      <tr>
                        <th>Strategy</th>
                        <th>A–E Split</th>
                        <th>Hit %</th>
                        <th>Retained</th>
                        <th>Net SOL</th>
                        <th>Est. WENSAT</th>
                        <th />
                      </tr>
                    </thead>
                    <tbody>
                      {comparedItems.map((it, idx) => {
                        const bt = backtestById.get(it.id);
                        return (
                          <tr key={it.id}>
                            <td>
                              <span className="mine-compare-dot-label">
                                <i
                                  style={{
                                    background:
                                      COMPARE_COLORS[
                                        idx % COMPARE_COLORS.length
                                      ],
                                  }}
                                />
                                <b>{it.name}</b>
                              </span>
                            </td>
                            <td className="f-mono">
                              {it.buckets
                                .map((w) => Math.round(w / 100))
                                .join("/")}
                            </td>
                            <td>
                              {bt ? `${bt.exactHitPct.toFixed(1)}%` : "—"}
                            </td>
                            <td>
                              {bt ? `${bt.retainedPct.toFixed(1)}%` : "—"}
                            </td>
                            <td
                              className={
                                (bt?.netSol ?? 0) >= 0
                                  ? "mine-pnl-pos"
                                  : "mine-pnl-neg"
                              }
                            >
                              {bt
                                ? `${bt.netSol >= 0 ? "+" : "−"}${Math.abs(bt.netSol).toFixed(4)} SOL`
                                : "—"}
                            </td>
                            <td>{bt ? bt.estSat.toFixed(1) : "—"}</td>
                            <td>
                              <button
                                type="button"
                                className="wt-btn-rose-sm"
                                onClick={() => onUseInMine(it.id, it.buckets)}
                              >
                                Apply
                              </button>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          ) : visibleItems.length === 0 ? (
            <div className="wt-wpanel mine-subpanel">
              <p className="mine-muted-note">
                {tab === "saved"
                  ? "No saved strategies yet. Save your current curve or import one above."
                  : "No strategies match your search."}
              </p>
            </div>
          ) : (
            <div className="mine-strat-grid">
              {visibleItems.map((item) => {
                const isFocused = focusedItem?.id === item.id;
                const isChecked = compareIds.includes(item.id);
                const bt = backtestById.get(item.id);
                return (
                  <article
                    key={item.id}
                    className={`wt-wpanel mine-strat-card${isFocused ? " is-focused" : ""}${isChecked ? " is-selected" : ""}`}
                    onClick={() => selectStrategy(item)}
                  >
                    <div className="mine-strat-card-head">
                      <label
                        className="mine-strat-card-title"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <input
                          type="checkbox"
                          checked={isChecked}
                          aria-label={`Compare ${item.name}`}
                          onChange={() => toggleCompare(item.id)}
                        />
                        <span>
                          <b>{item.name}</b>
                          <small>{item.description}</small>
                        </span>
                      </label>
                    </div>

                    <SmoothMicrobars bucketsBps={item.buckets} height={54} />

                    {bt && bt.rounds > 0 && (
                      <div className="mine-strat-sim-strip">
                        <span>
                          <em>Hit</em>
                          <b>{bt.exactHitPct.toFixed(0)}%</b>
                        </span>
                        <span>
                          <em>Retained</em>
                          <b>{bt.retainedPct.toFixed(1)}%</b>
                        </span>
                        <span>
                          <em>Net</em>
                          <b
                            className={
                              bt.netSol >= 0 ? "mine-pnl-pos" : "mine-pnl-neg"
                            }
                          >
                            {bt.netSol >= 0 ? "+" : "−"}
                            {Math.abs(bt.netSol).toFixed(3)}
                          </b>
                        </span>
                      </div>
                    )}

                    <div
                      className="mine-strat-card-foot"
                      onClick={(e) => e.stopPropagation()}
                    >
                      <button
                        type="button"
                        className="wt-btn-rose-sm"
                        onClick={() => onUseInMine(item.id, item.buckets)}
                      >
                        Apply
                      </button>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy}
                        onClick={() => void handleSimulate(item)}
                      >
                        <Play size={12} aria-hidden="true" />
                        <span>Simulate</span>
                      </button>
                      <div className="mine-strat-icons">
                        <button
                          type="button"
                          className="icon-btn"
                          aria-label={`Automate ${item.name}`}
                          title="Launch Mining Task"
                          onClick={() => onLaunchTask(item.id, item.buckets)}
                        >
                          <Zap size={13} aria-hidden="true" />
                        </button>
                        <button
                          type="button"
                          className="icon-btn"
                          aria-label={`Copy ${item.name} share link`}
                          title="Copy curve link"
                          onClick={() => copyShareLink(item)}
                        >
                          {copiedId === item.id ? (
                            <Check size={13} aria-hidden="true" />
                          ) : (
                            <Copy size={13} aria-hidden="true" />
                          )}
                        </button>
                        {item.isSaved && (
                          <button
                            type="button"
                            className="icon-btn"
                            aria-label={`Delete ${item.name}`}
                            title="Delete strategy"
                            onClick={() => void onDeleteStrategy(item.id)}
                          >
                            <Trash2 size={13} aria-hidden="true" />
                          </button>
                        )}
                      </div>
                    </div>
                  </article>
                );
              })}
            </div>
          )}
        </div>

        {/* RIGHT COLUMN: Pinned Live Historical Replay Lab (1:1 WEN) */}
        <aside
          className="wt-wpanel mine-strat-right"
          aria-label="Live Historical Replay Lab"
        >
          <div className="mine-strat-lab-head">
            <div className="mine-strat-lab-title">
              <h2>
                {simResult && simResult.name === focusedItem?.name
                  ? `Simulation Report: ${simResult.name}`
                  : (focusedItem?.name ?? "Replay Lab")}
              </h2>
              <div className="mine-strat-lab-head-controls">
                <button
                  type="button"
                  className={`mine-link-btn${tweakOpen ? " is-active" : ""}`}
                  aria-pressed={tweakOpen}
                  onClick={() => {
                    if (!tweakOpen && !tweakWeights) {
                      setTweakWeights([...activeLabWeights]);
                    }
                    setTweakOpen((v) => !v);
                  }}
                >
                  Tweak
                </button>
                <div
                  className="wt-seg mine-seg-mini"
                  role="group"
                  aria-label="Replay window"
                >
                  {(["24h", "7d", "all"] as const).map((w) => (
                    <button
                      key={w}
                      type="button"
                      aria-pressed={replayWin === w}
                      onClick={() => setReplayWin(w)}
                    >
                      {w === "all" ? "All" : w}
                    </button>
                  ))}
                </div>
              </div>
            </div>
          </div>

          <div className="mine-strat-lab-body">
            <SmoothMicrobars bucketsBps={activeLabWeights} height={60} />

            {tweakOpen && (
              <div
                className="mine-strat-tweaker"
                aria-label="Live curve weight sliders"
              >
                {RANGE_LABELS.map((code, idx) => {
                  const pct = Math.round((activeLabWeights[idx] ?? 0) / 100);
                  return (
                    <label key={code} className="mine-strat-tweak-row">
                      <span style={{ color: RANGE_SPECTRUM_COLORS[idx] }}>
                        {code}
                      </span>
                      <input
                        type="range"
                        min={0}
                        max={100}
                        step={2}
                        aria-label={`Tweak range ${code} percent`}
                        value={pct}
                        onChange={(e) =>
                          setTweakWeights(
                            rebalanceBucketsBps(
                              activeLabWeights,
                              idx,
                              Number(e.target.value) * 100,
                            ),
                          )
                        }
                      />
                      <b>{pct}%</b>
                    </label>
                  );
                })}
              </div>
            )}

            <div className="mine-strat-sol-bar">
              <span>SOL / round</span>
              <div className="mine-quick-chips">
                {[0.05, 0.1, 0.25, 0.5, 1].map((v) => (
                  <button
                    key={v}
                    type="button"
                    className={`mine-chip${Math.abs(perRoundSol - v) < 1e-6 ? " is-active" : ""}`}
                    onClick={() => setPerRoundSol(v)}
                  >
                    {v}
                  </button>
                ))}
              </div>
            </div>

            <div className="mine-strat-lab-kpis">
              <div className="wt-kpi-box">
                <span>Exact Hit %</span>
                <strong>
                  {simResult && simResult.name === focusedItem?.name
                    ? `${simResult.res.exactHitPct.toFixed(1)}%`
                    : `${activeLabBacktest.exactHitPct.toFixed(1)}%`}
                </strong>
              </div>
              <div className="wt-kpi-box">
                <span>SOL Retained</span>
                <strong>
                  {simResult && simResult.name === focusedItem?.name
                    ? `${simResult.res.retainedPct.toFixed(2)}%`
                    : `${activeLabBacktest.retainedPct.toFixed(2)}%`}
                </strong>
              </div>
              <div className="wt-kpi-box">
                <span>Net SOL</span>
                <strong
                  className={
                    activeLabBacktest.netSol >= 0
                      ? "mine-pnl-pos"
                      : "mine-pnl-neg"
                  }
                >
                  {activeLabBacktest.netSol >= 0 ? "+" : "−"}
                  {Math.abs(activeLabBacktest.netSol).toFixed(4)}
                  {Math.abs(netVsWide) >= 0.0001 && (
                    <small
                      className={`mine-kpi-delta ${netVsWide >= 0 ? "mine-pnl-pos" : "mine-pnl-neg"}`}
                      title="Difference vs. Wide baseline"
                    >
                      {netVsWide >= 0 ? "+" : "−"}
                      {Math.abs(netVsWide).toFixed(3)}
                    </small>
                  )}
                </strong>
              </div>
              <div className="wt-kpi-box">
                <span>Est. Earned</span>
                <strong className="mine-pnl-pos">
                  {(simResult && simResult.name === focusedItem?.name
                    ? simResult.res.estSat
                    : activeLabBacktest.estSat
                  ).toFixed(1)}{" "}
                  WENSAT
                </strong>
              </div>
            </div>

            {activeLabBacktest.pts.length > 0 &&
              (() => {
                const pts = activeLabBacktest.pts;
                const basePts = wideBaseline.pts;
                const overlayMode = comparedItems.length >= 2;
                const overlayCurves = overlayMode
                  ? comparedItems.map((it, idx) => ({
                      id: it.id,
                      name: it.name,
                      color: COMPARE_COLORS[idx % COMPARE_COLORS.length],
                      pts: backtestById.get(it.id)?.pts ?? [],
                    }))
                  : [];
                const allVals = overlayMode
                  ? [
                      0,
                      ...overlayCurves.flatMap((c) =>
                        c.pts.map((p) => p.cumNetSol),
                      ),
                    ]
                  : [
                      0,
                      ...pts.map((p) => p.cumNetSol),
                      ...basePts.map((p) => p.cumNetSol),
                    ];
                const minV = Math.min(...allVals);
                const maxV = Math.max(0.001, ...allVals);
                const span = Math.max(0.0005, maxV - minV);
                const W = 320;
                const H = 112;
                const padL = 6;
                const padR = 6;
                const padT = 10;
                const padB = 18;
                const plotW = W - padL - padR;
                const plotH = H - padT - padB;
                const stepX = pts.length > 1 ? plotW / (pts.length - 1) : 0;
                const toY = (v: number) =>
                  padT + plotH - ((v - minV) / span) * plotH;
                const zeroY = toY(0);
                const hoveredPt =
                  hoveredReplayIdx !== null && pts[hoveredReplayIdx]
                    ? pts[hoveredReplayIdx]
                    : null;
                const hoveredX =
                  hoveredReplayIdx !== null
                    ? padL +
                      (pts.length > 1 ? hoveredReplayIdx * stepX : plotW / 2)
                    : null;

                return (
                  <div className="mine-strat-replay-chart">
                    <div className="mine-strat-replay-legend">
                      <span>
                        {hoveredPt
                          ? `#${hoveredPt.slot} · ${hoveredPt.winCode} · ${hoveredPt.cumNetSol >= 0 ? "+" : "−"}${Math.abs(hoveredPt.cumNetSol).toFixed(4)} SOL`
                          : overlayMode
                            ? `${overlayCurves.length} curves · ${pts.length}r`
                            : `Cumulative Net SOL (${pts.length}r)`}
                      </span>
                      {!overlayMode && <span>vs. Wide</span>}
                    </div>
                    <svg
                      className="mine-vol-svg mine-interactive-svg"
                      viewBox={`0 0 ${W} ${H}`}
                      role="img"
                      aria-label="Strategy replay cumulative net SOL"
                      onMouseMove={(e) => {
                        const rect = e.currentTarget.getBoundingClientRect();
                        if (!rect.width) return;
                        const svgX = ((e.clientX - rect.left) / rect.width) * W;
                        const idx =
                          pts.length > 1
                            ? Math.max(
                                0,
                                Math.min(
                                  pts.length - 1,
                                  Math.round((svgX - padL) / stepX),
                                ),
                              )
                            : 0;
                        setHoveredReplayIdx(idx);
                      }}
                      onMouseLeave={() => setHoveredReplayIdx(null)}
                    >
                      <line
                        x1={padL}
                        y1={zeroY}
                        x2={W - padR}
                        y2={zeroY}
                        stroke="var(--wt-muted)"
                        strokeWidth="1"
                        strokeDasharray="3 3"
                        opacity="0.45"
                      />
                      {hoveredX !== null && (
                        <line
                          x1={hoveredX}
                          y1={padT}
                          x2={hoveredX}
                          y2={padT + plotH}
                          stroke="var(--wt-text)"
                          strokeWidth="1"
                          strokeDasharray="2 2"
                          opacity="0.4"
                        />
                      )}
                      {overlayMode ? (
                        overlayCurves.map((c) => {
                          const line = c.pts
                            .map(
                              (p, i) =>
                                `${(padL + (c.pts.length > 1 ? i * stepX : plotW / 2)).toFixed(1)},${toY(p.cumNetSol).toFixed(1)}`,
                            )
                            .join(" ");
                          return (
                            <polyline
                              key={c.id}
                              fill="none"
                              stroke={c.color}
                              strokeWidth="2"
                              strokeLinecap="round"
                              strokeLinejoin="round"
                              points={line}
                            />
                          );
                        })
                      ) : (
                        <>
                          {basePts.length > 1 && (
                            <polyline
                              fill="none"
                              stroke="var(--wt-muted)"
                              strokeWidth="1.2"
                              strokeDasharray="3 3"
                              opacity="0.7"
                              points={basePts
                                .map(
                                  (p, i) =>
                                    `${(padL + i * stepX).toFixed(1)},${toY(p.cumNetSol).toFixed(1)}`,
                                )
                                .join(" ")}
                            />
                          )}
                          {pts.length > 1 && (
                            <polyline
                              fill="none"
                              stroke={
                                activeLabBacktest.netSol >= 0
                                  ? "var(--wt-ok-fill)"
                                  : "var(--wt-danger)"
                              }
                              strokeWidth="2"
                              strokeLinecap="round"
                              strokeLinejoin="round"
                              points={pts
                                .map(
                                  (p, i) =>
                                    `${(padL + i * stepX).toFixed(1)},${toY(p.cumNetSol).toFixed(1)}`,
                                )
                                .join(" ")}
                            />
                          )}
                        </>
                      )}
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
                    {overlayMode && (
                      <div className="mine-overlay-legend">
                        {overlayCurves.map((c) => (
                          <span key={c.id}>
                            <i style={{ background: c.color }} />
                            {c.name}
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                );
              })()}

            {((simResult && simResult.res.outcomes.length > 0) ||
              activeLabBacktest.pts.length > 0) && (
              <div
                className="mine-sim-dots"
                role="list"
                aria-label="Replay round outcomes"
              >
                {simResult && simResult.name === focusedItem?.name
                  ? simResult.res.outcomes.slice(-24).map((o) => (
                      <span
                        key={o.roundSlot}
                        role="listitem"
                        className={`mine-sim-dot is-${o.kind}`}
                        title={`#${o.roundSlot} · ${o.kind} (${o.returnPct.toFixed(1)}%)`}
                      >
                        {o.kind[0].toUpperCase()}
                      </span>
                    ))
                  : activeLabBacktest.pts.slice(-24).map((p) => (
                      <span
                        key={p.slot}
                        role="listitem"
                        className={`mine-sim-dot is-${p.kind}`}
                        title={`#${p.slot} · ${p.winCode} · ${p.kind}`}
                      >
                        {p.winCode}
                      </span>
                    ))}
              </div>
            )}
          </div>

          <div className="mine-strat-lab-foot">
            <button
              type="button"
              className="wt-btn-rose"
              onClick={() =>
                onUseInMine(
                  tweakWeights ? "custom" : (focusedItem?.id ?? "custom"),
                  activeLabWeights,
                )
              }
            >
              Apply
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={() =>
                void handleSaveCopy(
                  `${focusedItem?.name ?? "Custom"} Copy`,
                  activeLabWeights,
                )
              }
            >
              Save copy
            </button>
          </div>
        </aside>
      </div>

      {/* Import Curve Modal */}
      {showImportModal && (
        <Dialog
          title="Import Strategy Curve"
          onClose={() => setShowImportModal(false)}
        >
          <div className="mine-modal-form">
            <label className="mine-field">
              <span>Name</span>
              <input
                type="text"
                className="mine-modal-input"
                placeholder="e.g. Chop Shield"
                value={importName}
                onChange={(e) => setImportName(e.target.value)}
                autoFocus
              />
            </label>
            <label className="mine-field">
              <span>Curve URL or 5 Weights</span>
              <input
                type="text"
                className="mine-modal-input"
                placeholder="Paste ?curve=10,20,40,20,10 or 5 numbers"
                value={importText}
                onChange={(e) => setImportText(e.target.value)}
              />
            </label>
            {error && <p className="mine-error">{error}</p>}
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
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => void handleImport()}
              >
                Import Curve
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {/* Asset Picker Modal */}
      {showAssetModal && (
        <Dialog title="Strategy Asset" onClose={() => setShowAssetModal(false)}>
          <div className="mine-side-list">
            <button
              type="button"
              className="mine-asset-modal-row is-selected"
              onClick={() => setShowAssetModal(false)}
            >
              <span className="mine-asset-cell">
                <img
                  src="/wen/sat-icon-small.svg"
                  alt=""
                  width={20}
                  height={20}
                  aria-hidden="true"
                />
                <span>
                  <b>Satcoin</b>
                  <small className="mine-muted-note">
                    {" "}
                    WENSAT · BTC / USD · 10m
                  </small>
                </span>
              </span>
              <span className="mine-asset-modal-vals">
                <b>{builtinItems.length + savedItems.length} curves</b>
                <small className="mine-muted-note">
                  {rounds.length} rounds
                </small>
              </span>
            </button>
          </div>
        </Dialog>
      )}
    </div>
  );
}
