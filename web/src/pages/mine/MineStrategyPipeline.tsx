import {
  type CSSProperties,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { CandleBar, LeaderboardRound } from "../../wen-mining";
import { RANGE_SPECTRUM_COLORS } from "./MineMarketChart";
import { useUI } from "../../ui-preferences";
import { encodeQrSvgPath } from "./mine-qr-svg";
import {
  CURVE_PRESET_BPS,
  DEFAULT_PIPELINES,
  DEFAULT_THRESHOLDS,
  PIPELINE_SCHEMA,
  RULE_BRANCHES,
  RULE_PRESET_OPTIONS,
  backtestPipeline,
  encodePipelineShareParam,
  evaluatePipelineLive,
  loadSavedPipelines,
  resolveBranchWeights,
  sanitizePipeline,
  savePipelines,
  type RuleBranchKey,
  type RulePresetOption,
  type SessionWindowKey,
  type StrategyPipelineSpec,
} from "./mine-strategy-pipeline";

export interface MineStrategyPipelineProps {
  walletOwner?: string | null;
  settledRounds: readonly LeaderboardRound[];
  tenMinBars: readonly CandleBar[];
  initialPipeline?: StrategyPipelineSpec | null;
  onConsumeInitialPipeline?: () => void;
  onApplyLiveSignal: (payload: {
    weightsBps: number[];
    amount: string;
    hours: number;
    cadence: number;
    sourceLabel: string;
  }) => void;
  onLaunchDynamicSession?: (
    pipeline: StrategyPipelineSpec,
    liveWeightsBps: number[],
  ) => Promise<void> | void;
  busy?: boolean;
}

const DURATION_OPTS = [1, 2, 4, 6, 8, 24] as const;
const CADENCE_OPTS = [1, 2, 3, 6] as const;
const SESSION_OPTS: readonly SessionWindowKey[] = [
  "all",
  "asia",
  "london",
  "ny",
];
const SOL_OPTS = [0.05, 0.1, 0.15, 0.2, 0.25, 0.5, 1] as const;
const DD_OPTS: readonly (number | null)[] = [0.05, 0.1, 0.25, null];
const RANGE_LETTERS = ["A", "B", "C", "D", "E"] as const;

const BRANCH_LABELS: Record<RuleBranchKey, string> = {
  squeeze: "BB Squeeze",
  highVol: "High Vol",
  bullish: "Bullish",
  bearish: "Bearish",
  neutral: "Neutral",
};

const BRANCH_SIGNAL_COLORS: Record<RuleBranchKey, string> = {
  squeeze: "var(--mine-w2-violet)",
  highVol: "var(--mine-w2-amber)",
  bullish: "var(--mine-w2-pos)",
  bearish: "var(--mine-w2-neg)",
  neutral: "var(--mine-w2-sky)",
};

function PipeSignalEdge({ color }: { color: string }) {
  return (
    <div
      className="wrx-pipe-edge is-live"
      style={{ "--sig-color": color } as CSSProperties}
      aria-hidden="true"
    >
      <svg viewBox="0 0 34 40" width={34} height={40}>
        <path
          d="M2 20h26"
          fill="none"
          stroke="var(--wt-border-strong)"
          strokeWidth="2"
          strokeLinecap="round"
        />
        <path
          className="wrx-pipe-edge-pulse"
          d="M2 20h26"
          fill="none"
          stroke="currentColor"
          strokeWidth="2.2"
          strokeDasharray="6 6"
          strokeLinecap="round"
        />
        <path
          d="M22 14l6 6-6 6"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    </div>
  );
}

const PRESET_LABELS: Record<RulePresetOption, string> = {
  wide: "Wide",
  center: "Center",
  trendUp: "Trend ↑",
  trendDown: "Trend ↓",
  tails: "Tails",
  custom: "Custom",
};

const SESSION_LABELS: Record<SessionWindowKey, string> = {
  all: "All",
  asia: "Asia",
  london: "London",
  ny: "NY",
};

function rebalanceBranchWeights(
  prev: readonly number[],
  index: number,
  targetPct: number,
): number[] {
  const clampedBps = Math.max(0, Math.min(10_000, Math.round(targetPct * 100)));
  const remaining = 10_000 - clampedBps;
  const others = [0, 1, 2, 3, 4].filter((i) => i !== index);
  const otherSum = others.reduce((acc, i) => acc + (prev[i] ?? 0), 0);
  const next = [...prev];
  next[index] = clampedBps;
  if (otherSum <= 0) {
    const share = Math.floor(remaining / 4);
    for (const i of others) next[i] = share;
  } else {
    for (const i of others) {
      next[i] = Math.round(((prev[i] ?? 0) / otherSum) * remaining);
    }
  }
  const diff = 10_000 - next.reduce((a, b) => a + b, 0);
  if (diff !== 0) {
    const adjustIdx = others.find((i) => next[i] + diff >= 0) ?? others[0];
    next[adjustIdx] = Math.max(0, next[adjustIdx] + diff);
  }
  return next;
}

function MiniCurvePreview({ weights }: { weights: readonly number[] }) {
  const safe = weights.length === 5 ? weights : CURVE_PRESET_BPS.wide;
  const maxW = Math.max(2000, ...safe);
  return (
    <span className="wrx-pipe-mini-bars" aria-hidden="true">
      {safe.map((w, i) => (
        <i
          key={i}
          style={{
            height: `${Math.max(12, Math.round((w / maxW) * 100))}%`,
            background: RANGE_SPECTRUM_COLORS[i],
            opacity: w > 0 ? 0.92 : 0.18,
          }}
        />
      ))}
    </span>
  );
}

function fmtSignedSol(v: number): string {
  if (!Number.isFinite(v)) return "—";
  const abs = Math.abs(v);
  if (abs < 1e-6) return "0 SOL";
  return `${v > 0 ? "+" : "−"}${abs >= 1 ? abs.toFixed(3) : abs.toFixed(4)} SOL`;
}

export function MineStrategyPipeline({
  walletOwner = null,
  settledRounds,
  tenMinBars,
  initialPipeline = null,
  onConsumeInitialPipeline,
  onApplyLiveSignal,
  onLaunchDynamicSession,
  busy = false,
}: MineStrategyPipelineProps) {
  const { t } = useUI();
  const [savedList, setSavedList] = useState<StrategyPipelineSpec[]>(() =>
    loadSavedPipelines(walletOwner),
  );
  const [pipeline, setPipeline] = useState<StrategyPipelineSpec>(() =>
    sanitizePipeline(initialPipeline ?? DEFAULT_PIPELINES[0]),
  );
  const [notice, setNotice] = useState("");
  const [shareOpen, setShareOpen] = useState(false);
  const [shareCopied, setShareCopied] = useState(false);
  const [hoverBtIdx, setHoverBtIdx] = useState<number | null>(null);
  const [thDraft, setThDraft] = useState<
    Partial<Record<"rsiLow" | "rsiHigh" | "atrHighBps", string>>
  >({});
  const importInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    setSavedList(loadSavedPipelines(walletOwner));
  }, [walletOwner]);

  useEffect(() => {
    if (!initialPipeline) return;
    setPipeline(sanitizePipeline(initialPipeline));
    setNotice(`Imported shared pipeline "${initialPipeline.name}".`);
    onConsumeInitialPipeline?.();
  }, [initialPipeline, onConsumeInitialPipeline]);

  useEffect(() => {
    if (!shareOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setShareOpen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [shareOpen]);

  const shareUrl = useMemo(() => {
    if (!shareOpen || typeof window === "undefined") return "";
    const token = encodePipelineShareParam(pipeline);
    const base = `${window.location.origin}${window.location.pathname}`;
    return `${base}#mine/strategies?pipeline=${token}`;
  }, [shareOpen, pipeline]);

  const shareQr = useMemo(
    () => (shareUrl ? encodeQrSvgPath(shareUrl) : null),
    [shareUrl],
  );

  const handleCopyShareLink = async () => {
    if (!shareUrl) return;
    try {
      await navigator.clipboard.writeText(shareUrl);
      setShareCopied(true);
      window.setTimeout(() => setShareCopied(false), 2000);
    } catch {
      flashNotice("Copy link from the box below.");
    }
  };

  const flashNotice = (msg: string) => {
    setNotice(msg);
    window.setTimeout(
      () => setNotice((prev) => (prev === msg ? "" : prev)),
      3000,
    );
  };

  const liveEval = useMemo(
    () => evaluatePipelineLive(pipeline, tenMinBars),
    [pipeline, tenMinBars],
  );

  const backtest = useMemo(
    () =>
      backtestPipeline({
        pipeline,
        rounds: settledRounds,
        tenMinBars,
      }),
    [pipeline, settledRounds, tenMinBars],
  );

  const handleSave = () => {
    const clean = sanitizePipeline({
      ...pipeline,
      id: pipeline.id || `pipe-${Date.now().toString(36)}`,
    });
    const next = [clean, ...savedList.filter((p) => p.id !== clean.id)].slice(
      0,
      20,
    );
    setSavedList(next);
    savePipelines(walletOwner, next);
    flashNotice("Pipeline saved locally.");
  };

  const handleExport = () => {
    const clean = sanitizePipeline(pipeline);
    const json = JSON.stringify(clean, null, 2);
    const url = URL.createObjectURL(
      new Blob([json], { type: "application/json" }),
    );
    const a = document.createElement("a");
    a.href = url;
    a.download = `wen-pipeline-${clean.id}.json`;
    a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    flashNotice("Exported wen-strategy-pipeline/1 JSON.");
  };

  const handleImport = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    try {
      const text = await file.text();
      const parsed = JSON.parse(text);
      if (parsed?.schema !== PIPELINE_SCHEMA) {
        flashNotice(
          "Invalid pipeline schema (expected wen-strategy-pipeline/1).",
        );
        return;
      }
      setPipeline(sanitizePipeline(parsed));
      flashNotice("Imported pipeline JSON.");
    } catch {
      flashNotice("Could not read pipeline JSON.");
    }
  };

  const handleApply = () => {
    onApplyLiveSignal({
      weightsBps: liveEval.recommendedWeights,
      amount: String(pipeline.sizing.perRoundSol),
      hours: pipeline.schedule.durationHours,
      cadence: pipeline.schedule.everyN,
      sourceLabel: `${pipeline.name} (${BRANCH_LABELS[liveEval.activeBranch]})`,
    });
  };

  const handleLaunchDynamic = async () => {
    if (!onLaunchDynamicSession) return;
    await onLaunchDynamicSession(
      sanitizePipeline(pipeline),
      liveEval.recommendedWeights,
    );
    flashNotice("Dynamic pipeline session launched.");
  };

  const totalEstRounds = Math.max(
    1,
    Math.floor(
      (pipeline.schedule.durationHours * 6) / pipeline.schedule.everyN,
    ),
  );
  const readings = liveEval.readings;

  const activeSignalColor =
    BRANCH_SIGNAL_COLORS[liveEval.activeBranch] ?? "var(--mine-w2-pos)";

  const equitySvg = useMemo(() => {
    const pts = backtest.equityPoints;
    if (pts.length < 2) return null;
    const W = 560;
    const H = 108;
    const padL = 8;
    const padR = 8;
    const padT = 10;
    const padB = 14;
    const plotW = W - padL - padR;
    const plotH = H - padT - padB;
    const vals = pts.flatMap((p) => [p.cumNetSol, p.wideCumNetSol]);
    const minV = Math.min(0, ...vals);
    const maxV = Math.max(0, ...vals);
    const span = Math.max(1e-5, maxV - minV);
    const mapX = (i: number) => padL + (i / (pts.length - 1)) * plotW;
    const mapY = (v: number) => padT + ((maxV - v) / span) * plotH;
    const pipeCoords = pts.map((p, i) => ({
      x: mapX(i),
      y: mapY(p.cumNetSol),
      wy: mapY(p.wideCumNetSol),
      pt: p,
    }));
    const pipePath = pipeCoords
      .map(
        (p, i) => `${i === 0 ? "M" : "L"}${p.x.toFixed(1)},${p.y.toFixed(1)}`,
      )
      .join(" ");
    const widePath = pipeCoords
      .map(
        (p, i) => `${i === 0 ? "M" : "L"}${p.x.toFixed(1)},${p.wy.toFixed(1)}`,
      )
      .join(" ");
    const pipeAreaPath = `${pipePath} L${pipeCoords[pipeCoords.length - 1].x.toFixed(1)},${(padT + plotH).toFixed(1)} L${pipeCoords[0].x.toFixed(1)},${(padT + plotH).toFixed(1)} Z`;
    const divPolys: { key: number; d: string; positive: boolean }[] = [];
    for (let i = 0; i < pipeCoords.length - 1; i++) {
      const a = pipeCoords[i];
      const b = pipeCoords[i + 1];
      const diffA = a.pt.cumNetSol - a.pt.wideCumNetSol;
      const diffB = b.pt.cumNetSol - b.pt.wideCumNetSol;
      divPolys.push({
        key: i,
        d: `M${a.x.toFixed(1)},${a.y.toFixed(1)} L${b.x.toFixed(1)},${b.y.toFixed(1)} L${b.x.toFixed(1)},${b.wy.toFixed(1)} L${a.x.toFixed(1)},${a.wy.toFixed(1)} Z`,
        positive: diffA + diffB >= 0,
      });
    }
    const zeroY = mapY(0);
    const lastPipe = pipeCoords[pipeCoords.length - 1];
    return {
      W,
      H,
      padL,
      padR,
      padT,
      plotW,
      plotH,
      pipePath,
      widePath,
      pipeAreaPath,
      divPolys,
      zeroY,
      pipeCoords,
      lastPipe,
      beatingWide: backtest.deltaVsWideSol >= 0,
    };
  }, [backtest.equityPoints, backtest.deltaVsWideSol]);

  const hoveredBtPt =
    equitySvg &&
    hoverBtIdx !== null &&
    hoverBtIdx >= 0 &&
    hoverBtIdx < equitySvg.pipeCoords.length
      ? equitySvg.pipeCoords[hoverBtIdx]
      : null;

  const th = pipeline.thresholds ?? DEFAULT_THRESHOLDS;
  const updateTh = (patch: Partial<StrategyPipelineSpec["thresholds"]>) =>
    setPipeline((p) =>
      sanitizePipeline({
        ...p,
        thresholds: { ...(p.thresholds ?? DEFAULT_THRESHOLDS), ...patch },
      }),
    );
  const commitThDraft = (field: "rsiLow" | "rsiHigh" | "atrHighBps") => {
    const raw = thDraft[field];
    setThDraft((d) => {
      const next = { ...d };
      delete next[field];
      return next;
    });
    if (raw === undefined || raw.trim() === "") return;
    const num = Number(raw);
    if (Number.isFinite(num)) updateTh({ [field]: num });
  };
  const onThDraftChange = (
    field: "rsiLow" | "rsiHigh" | "atrHighBps",
    val: string,
    min: number,
    max: number,
  ) => {
    setThDraft((d) => ({ ...d, [field]: val }));
    const num = Number(val);
    if (val.trim() !== "" && Number.isFinite(num) && num >= min && num <= max) {
      updateTh({ [field]: num });
    }
  };

  return (
    <section className="wrx-pipe" aria-label="Visual Strategy Pipeline">
      {/* 1. Template / Saved Switcher + Schema Actions */}
      <div className="wrx-pipe-bar">
        <div
          className="wrx-pipe-presets"
          role="group"
          aria-label="Pipeline templates"
        >
          {[
            ...DEFAULT_PIPELINES,
            ...savedList.filter(
              (s) => !DEFAULT_PIPELINES.some((d) => d.id === s.id),
            ),
          ].map((tpl) => (
            <button
              key={tpl.id}
              type="button"
              className={`wrx-pipe-chip${pipeline.id === tpl.id ? " is-active" : ""}`}
              onClick={() => {
                setThDraft({});
                setPipeline(sanitizePipeline(tpl));
              }}
            >
              {tpl.name}
            </button>
          ))}
        </div>
        <div className="wrx-pipe-actions">
          <input
            type="text"
            className="wrx-pipe-name"
            maxLength={48}
            value={pipeline.name}
            aria-label="Pipeline name"
            onChange={(e) =>
              setPipeline((prev) => ({ ...prev, name: e.target.value }))
            }
          />
          <button type="button" className="wrx-mini-cta" onClick={handleSave}>
            {t("Save")}
          </button>
          <button
            type="button"
            className="wrx-mini-cta"
            onClick={() => {
              setShareOpen(true);
              if (typeof window !== "undefined") {
                const token = encodePipelineShareParam(pipeline);
                const url = `${window.location.origin}${window.location.pathname}#mine/strategies?pipeline=${token}`;
                if (navigator.clipboard?.writeText) {
                  void navigator.clipboard
                    .writeText(url)
                    .then(() => {
                      setShareCopied(true);
                      window.setTimeout(() => setShareCopied(false), 2000);
                    })
                    .catch(() => {});
                }
              }
            }}
            title="Share compact pipeline link or offline QR code (WEN-compatible)"
          >
            {t("Share / QR")}
          </button>
          <button
            type="button"
            className="wrx-mini-cta"
            onClick={handleExport}
            title={`${PIPELINE_SCHEMA} JSON`}
          >
            {t("Export JSON")}
          </button>
          <button
            type="button"
            className="wrx-mini-cta"
            onClick={() => importInputRef.current?.click()}
          >
            {t("Import")}
          </button>
          <input
            ref={importInputRef}
            type="file"
            accept="application/json,.json"
            hidden
            onChange={handleImport}
          />
        </div>
      </div>

      {notice && (
        <p role="status" className="wrx-pipe-notice">
          {notice}
        </p>
      )}

      {/* 2. Live TA Recommendation Banner */}
      <div className="wrx-pipe-live-banner">
        <div className="wrx-pipe-live-left">
          <span className="wrx-pipe-live-dot" aria-hidden="true" />
          <div className="wrx-pipe-live-text">
            <small>{t("Live Signal")}</small>
            <strong>
              {BRANCH_LABELS[liveEval.activeBranch]} →{" "}
              {t(PRESET_LABELS[liveEval.presetKey])}
            </strong>
          </div>
          <span className="wrx-pipe-conf">{liveEval.confidence}%</span>
          {liveEval.triggeredTags.length > 0 && (
            <div className="wrx-pipe-tags">
              {liveEval.triggeredTags.map((tag) => (
                <span key={tag}>{tag}</span>
              ))}
            </div>
          )}
        </div>
        <div className="wrx-pipe-live-right">
          <MiniCurvePreview weights={liveEval.recommendedWeights} />
          <button type="button" className="wrx-mini-cta" onClick={handleApply}>
            {t("Apply to Mine →")}
          </button>
          {onLaunchDynamicSession && (
            <button
              type="button"
              className="wrx-primary wrx-pipe-apply-btn"
              disabled={busy}
              onClick={() => void handleLaunchDynamic()}
              title="Run autonomously in Fased: re-evaluates BTC indicators before every round cutoff"
            >
              {t("Run Dynamic Session")}
            </button>
          )}
        </div>
      </div>

      {/* 3. Visual 4-Stage DAG Pipeline Canvas */}
      <div
        className="wrx-pipe-dag"
        role="region"
        aria-label="4-stage strategy pipeline"
      >
        {/* Node 1: Market & Schedule */}
        <article className="wrx-pipe-node">
          <header className="wrx-pipe-node-head">
            <span className="wrx-pipe-step">1</span>
            <h3>{t("Schedule")}</h3>
            <small>{totalEstRounds}r</small>
          </header>
          <div className="wrx-pipe-field">
            <label>{t("Duration")}</label>
            <div className="wrx-pipe-seg">
              {DURATION_OPTS.map((h) => (
                <button
                  key={h}
                  type="button"
                  aria-pressed={pipeline.schedule.durationHours === h}
                  onClick={() =>
                    setPipeline((p) => ({
                      ...p,
                      schedule: { ...p.schedule, durationHours: h },
                    }))
                  }
                >
                  {h}h
                </button>
              ))}
            </div>
          </div>
          <div className="wrx-pipe-field">
            <label>{t("Cadence")}</label>
            <div className="wrx-pipe-seg">
              {CADENCE_OPTS.map((n) => (
                <button
                  key={n}
                  type="button"
                  aria-pressed={pipeline.schedule.everyN === n}
                  onClick={() =>
                    setPipeline((p) => ({
                      ...p,
                      schedule: { ...p.schedule, everyN: n },
                    }))
                  }
                >
                  {n === 1 ? "1r" : `÷${n}`}
                </button>
              ))}
            </div>
          </div>
          <div className="wrx-pipe-field">
            <label>{t("Session Window (UTC)")}</label>
            <div className="wrx-pipe-seg">
              {SESSION_OPTS.map((s) => (
                <button
                  key={s}
                  type="button"
                  aria-pressed={pipeline.schedule.sessionWindow === s}
                  onClick={() =>
                    setPipeline((p) => ({
                      ...p,
                      schedule: { ...p.schedule, sessionWindow: s },
                    }))
                  }
                >
                  {SESSION_LABELS[s]}
                </button>
              ))}
            </div>
          </div>
        </article>

        <PipeSignalEdge color={activeSignalColor} />

        {/* Node 2: Indicator Triggers */}
        <article className="wrx-pipe-node">
          <header className="wrx-pipe-node-head">
            <span className="wrx-pipe-step">2</span>
            <h3>{t("Indicators")}</h3>
            <small>{tenMinBars.length}b</small>
          </header>
          <div className="wrx-pipe-ind-list">
            {(
              [
                [
                  "emaCross",
                  "EMA 9 / 21",
                  readings.ready
                    ? readings.emaTrend === "bull"
                      ? "↑ Bull"
                      : readings.emaTrend === "bear"
                        ? "↓ Bear"
                        : "Flat"
                    : "—",
                ],
                [
                  "rsi14",
                  "RSI (14)",
                  readings.ready ? String(readings.rsi) : "—",
                ],
                [
                  "bbSqueeze",
                  "BB Squeeze",
                  readings.ready
                    ? readings.bbSqueeze
                      ? "Squeeze"
                      : `${readings.bbWidthBps}bps`
                    : "—",
                ],
                [
                  "supertrend",
                  "SuperTrend",
                  readings.ready
                    ? readings.supertrendDir > 0
                      ? "↑ Up"
                      : "↓ Down"
                    : "—",
                ],
                [
                  "atr10m",
                  "10m ATR",
                  readings.ready ? `${readings.atr10mBps}bps` : "—",
                ],
                [
                  "pulseSkew",
                  "Pulse Skew",
                  readings.ready ? readings.pulseSkew : "—",
                ],
              ] as const
            ).map(([key, label, reading]) => {
              const active = Boolean(pipeline.indicators[key]);
              return (
                <button
                  key={key}
                  type="button"
                  role="switch"
                  aria-checked={active}
                  className={`wrx-pipe-ind-row${active ? " is-on" : ""}`}
                  onClick={() =>
                    setPipeline((p) => ({
                      ...p,
                      indicators: {
                        ...p.indicators,
                        [key]: !p.indicators[key],
                      },
                    }))
                  }
                >
                  <span className="wrx-pipe-ind-dot" aria-hidden="true" />
                  <b>{label}</b>
                  <em>{reading}</em>
                </button>
              );
            })}
          </div>
          <div className="wrx-pipe-thresholds">
            <div className="wrx-pipe-th-row">
              <span>Logic</span>
              <div className="wrx-pipe-seg">
                <button
                  type="button"
                  aria-pressed={th.combinator === "or"}
                  onClick={() => updateTh({ combinator: "or" })}
                >
                  Any (OR)
                </button>
                <button
                  type="button"
                  aria-pressed={th.combinator === "and"}
                  onClick={() => updateTh({ combinator: "and" })}
                >
                  All (AND)
                </button>
              </div>
            </div>
            <div className="wrx-pipe-th-inputs">
              <label>
                <span>RSI &lt;</span>
                <input
                  type="number"
                  min={15}
                  max={49}
                  value={thDraft.rsiLow ?? String(th.rsiLow)}
                  aria-label="RSI low threshold"
                  onChange={(e) =>
                    onThDraftChange("rsiLow", e.target.value, 15, 49)
                  }
                  onBlur={() => commitThDraft("rsiLow")}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") commitThDraft("rsiLow");
                  }}
                />
              </label>
              <label>
                <span>&gt;</span>
                <input
                  type="number"
                  min={51}
                  max={85}
                  value={thDraft.rsiHigh ?? String(th.rsiHigh)}
                  aria-label="RSI high threshold"
                  onChange={(e) =>
                    onThDraftChange("rsiHigh", e.target.value, 51, 85)
                  }
                  onBlur={() => commitThDraft("rsiHigh")}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") commitThDraft("rsiHigh");
                  }}
                />
              </label>
              <label>
                <span>ATR</span>
                <input
                  type="number"
                  min={6}
                  max={60}
                  value={thDraft.atrHighBps ?? String(th.atrHighBps)}
                  aria-label="ATR bps threshold"
                  onChange={(e) =>
                    onThDraftChange("atrHighBps", e.target.value, 6, 60)
                  }
                  onBlur={() => commitThDraft("atrHighBps")}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") commitThDraft("atrHighBps");
                  }}
                />
              </label>
            </div>
          </div>
        </article>

        <PipeSignalEdge color={activeSignalColor} />

        {/* Node 3: Dynamic Curve Mapping Rules */}
        <article className="wrx-pipe-node">
          <header className="wrx-pipe-node-head">
            <span className="wrx-pipe-step">3</span>
            <h3>{t("Curve Rules")}</h3>
            <small>A–E</small>
          </header>
          <div className="wrx-pipe-rules-list">
            {RULE_BRANCHES.map((branch) => {
              const isFiring = liveEval.activeBranch === branch;
              const selectedPreset = pipeline.rules[branch] ?? "wide";
              const branchWeights = resolveBranchWeights(pipeline, branch);
              return (
                <div
                  key={branch}
                  className={`wrx-pipe-rule-wrap${isFiring ? " is-firing" : ""}`}
                  style={
                    isFiring
                      ? ({
                          "--sig-color": BRANCH_SIGNAL_COLORS[branch],
                        } as CSSProperties)
                      : undefined
                  }
                >
                  <div
                    className={`wrx-pipe-rule-row${isFiring ? " is-firing" : ""}`}
                  >
                    <span className="wrx-pipe-rule-cond">
                      {isFiring && (
                        <i className="wrx-pipe-fire-dot" aria-hidden="true" />
                      )}
                      {BRANCH_LABELS[branch]}
                    </span>
                    <MiniCurvePreview weights={branchWeights} />
                    <select
                      aria-label={BRANCH_LABELS[branch]}
                      value={selectedPreset}
                      onChange={(e) => {
                        const nextVal = e.target.value as RulePresetOption;
                        setPipeline((p) => {
                          const existing = resolveBranchWeights(p, branch);
                          const customWeights = { ...(p.customWeights ?? {}) };
                          if (
                            nextVal === "custom" &&
                            !Array.isArray(customWeights[branch])
                          ) {
                            customWeights[branch] = existing;
                          }
                          return sanitizePipeline({
                            ...p,
                            rules: { ...p.rules, [branch]: nextVal },
                            customWeights,
                          });
                        });
                      }}
                    >
                      {RULE_PRESET_OPTIONS.map((pk) => (
                        <option key={pk} value={pk}>
                          {PRESET_LABELS[pk]}
                        </option>
                      ))}
                    </select>
                  </div>
                  {selectedPreset === "custom" && (
                    <div
                      className="wrx-pipe-custom-weights"
                      role="group"
                      aria-label={`${BRANCH_LABELS[branch]} A–E weights`}
                    >
                      {RANGE_LETTERS.map((letter, idx) => (
                        <label key={letter}>
                          <b style={{ color: RANGE_SPECTRUM_COLORS[idx] }}>
                            {letter}
                          </b>
                          <input
                            type="number"
                            min={0}
                            max={100}
                            step={5}
                            aria-label={`${BRANCH_LABELS[branch]} ${letter}%`}
                            value={Math.round((branchWeights[idx] ?? 0) / 100)}
                            onChange={(e) => {
                              const pct = Math.max(
                                0,
                                Math.min(100, Number(e.target.value) || 0),
                              );
                              setPipeline((p) => {
                                const cur = resolveBranchWeights(p, branch);
                                const rebalanced = rebalanceBranchWeights(
                                  cur,
                                  idx,
                                  pct,
                                );
                                return sanitizePipeline({
                                  ...p,
                                  customWeights: {
                                    ...(p.customWeights ?? {}),
                                    [branch]: rebalanced,
                                  },
                                });
                              });
                            }}
                          />
                        </label>
                      ))}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </article>

        <PipeSignalEdge color={activeSignalColor} />

        {/* Node 4: Sizing & Risk Guards */}
        <article className="wrx-pipe-node">
          <header className="wrx-pipe-node-head">
            <span className="wrx-pipe-step">4</span>
            <h3>{t("Sizing & Risk")}</h3>
            <small>v1</small>
          </header>
          <div className="wrx-pipe-field">
            <label>{t("SOL / Round")}</label>
            <div className="wrx-pipe-seg">
              {SOL_OPTS.map((s) => (
                <button
                  key={s}
                  type="button"
                  aria-pressed={pipeline.sizing.perRoundSol === s}
                  onClick={() =>
                    setPipeline((p) => ({
                      ...p,
                      sizing: { ...p.sizing, perRoundSol: s },
                    }))
                  }
                >
                  {s}
                </button>
              ))}
            </div>
          </div>
          <div className="wrx-pipe-field">
            <label>{t("Max Drawdown Stop (SOL)")}</label>
            <div className="wrx-pipe-seg">
              {DD_OPTS.map((dd) => (
                <button
                  key={String(dd)}
                  type="button"
                  aria-pressed={pipeline.sizing.maxDrawdownSol === dd}
                  onClick={() =>
                    setPipeline((p) => ({
                      ...p,
                      sizing: { ...p.sizing, maxDrawdownSol: dd },
                    }))
                  }
                >
                  {dd === null ? "Off" : `${dd}`}
                </button>
              ))}
            </div>
          </div>
          <div className="wrx-pipe-schema-foot">
            <code>{PIPELINE_SCHEMA}</code>
            <span>{t("Dynamic local runner")}</span>
          </div>
        </article>
      </div>

      {/* 4. Zero-Lookahead Historical Indicator Backtester */}
      <div className="wrx-pipe-backtest">
        <div className="wrx-pipe-bt-head">
          <h4>{t("Historical Indicator Backtest")}</h4>
          {hoveredBtPt ? (
            <span className="wrx-chart-hover-chip">
              #{hoveredBtPt.pt.slot} · {BRANCH_LABELS[hoveredBtPt.pt.branch]} ·{" "}
              {fmtSignedSol(hoveredBtPt.pt.cumNetSol)} (Wide{" "}
              {fmtSignedSol(hoveredBtPt.pt.wideCumNetSol)})
            </span>
          ) : (
            <span className="wrx-proto-muted">
              {backtest.roundsTested}r tested
              {backtest.skippedBySchedule > 0
                ? ` · ${backtest.skippedBySchedule} filtered`
                : ""}
              {backtest.stoppedByDrawdown ? " · DD stop hit" : ""}
            </span>
          )}
        </div>
        {backtest.roundsTested > 0 ? (
          <>
            <div className="wrx-pipe-bt-kpis">
              <div
                className="is-tip"
                title={`Exact winning range hit rate across ${backtest.roundsTested} simulated rounds`}
              >
                <small>Hit %</small>
                <strong>{backtest.exactHitPct.toFixed(1)}%</strong>
              </div>
              <div
                className="is-tip"
                title="Share of committed SOL retained after settlement"
              >
                <small>{t("SOL")}</small>
                <strong>{backtest.retainedPct.toFixed(1)}%</strong>
              </div>
              <div
                className="is-tip"
                title={`Cumulative simulated net SOL: ${fmtSignedSol(backtest.netSol)}`}
              >
                <small>Net</small>
                <strong
                  className={backtest.netSol >= 0 ? "wrx-lb-pos" : "wrx-lb-neg"}
                >
                  {fmtSignedSol(backtest.netSol)}
                </strong>
              </div>
              <div
                className="is-tip"
                title={`SOL edge compared to equal-weight Wide baseline: ${fmtSignedSol(backtest.deltaVsWideSol)}`}
              >
                <small>vs Wide</small>
                <strong
                  className={
                    backtest.deltaVsWideSol >= 0 ? "wrx-lb-pos" : "wrx-lb-neg"
                  }
                >
                  {fmtSignedSol(backtest.deltaVsWideSol)}
                </strong>
              </div>
              <div
                className="is-tip"
                title={`Estimated WENSAT earned across ${backtest.roundsTested} simulated rounds`}
              >
                <small>WENSAT</small>
                <strong className="wrx-lb-pos">
                  +
                  {backtest.estSat >= 100
                    ? backtest.estSat.toFixed(0)
                    : backtest.estSat.toFixed(1)}
                </strong>
              </div>
              <div
                className="is-tip"
                title={`Max peak-to-trough cumulative SOL drawdown across ${backtest.roundsTested} simulated rounds: −${backtest.maxDrawdownSol.toFixed(4)} SOL`}
              >
                <small>Max DD</small>
                <strong>
                  {backtest.maxDrawdownSol > 0
                    ? `−${backtest.maxDrawdownSol.toFixed(4)} SOL`
                    : "0 SOL"}
                </strong>
              </div>
            </div>

            {equitySvg && (
              <div className="wrx-pipe-bt-chart">
                <svg
                  className="wrx-interactive-svg"
                  viewBox={`0 0 ${equitySvg.W} ${equitySvg.H}`}
                  role="img"
                  aria-label="Pipeline vs Wide equity curve"
                  onMouseLeave={() => setHoverBtIdx(null)}
                  onMouseMove={(e) => {
                    const rect = e.currentTarget.getBoundingClientRect();
                    if (!rect.width) return;
                    const frac = Math.max(
                      0,
                      Math.min(1, (e.clientX - rect.left) / rect.width),
                    );
                    setHoverBtIdx(
                      Math.round(frac * (equitySvg.pipeCoords.length - 1)),
                    );
                  }}
                >
                  <defs>
                    <linearGradient
                      id="wrxPipeAreaGrad"
                      x1="0%"
                      y1="0%"
                      x2="0%"
                      y2="100%"
                    >
                      <stop
                        offset="0%"
                        stopColor={
                          equitySvg.beatingWide
                            ? "var(--mine-w2-pos)"
                            : "var(--mine-w2-neg)"
                        }
                        stopOpacity="0.22"
                      />
                      <stop
                        offset="100%"
                        stopColor={
                          equitySvg.beatingWide
                            ? "var(--mine-w2-pos)"
                            : "var(--mine-w2-neg)"
                        }
                        stopOpacity="0"
                      />
                    </linearGradient>
                  </defs>
                  <line
                    x1={equitySvg.padL}
                    x2={equitySvg.W - equitySvg.padR}
                    y1={equitySvg.zeroY}
                    y2={equitySvg.zeroY}
                    stroke="var(--wt-border-strong)"
                    strokeDasharray="3 4"
                  />
                  {equitySvg.divPolys.map((seg) => (
                    <path
                      key={seg.key}
                      d={seg.d}
                      fill={
                        seg.positive
                          ? "var(--mine-w2-pos)"
                          : "var(--mine-w2-neg)"
                      }
                      opacity={seg.positive ? "0.16" : "0.15"}
                    />
                  ))}
                  <path
                    d={equitySvg.pipeAreaPath}
                    fill="url(#wrxPipeAreaGrad)"
                  />
                  <path
                    d={equitySvg.widePath}
                    fill="none"
                    stroke="var(--wt-muted)"
                    strokeWidth="1.5"
                    strokeDasharray="4 3"
                    opacity="0.7"
                  />
                  <path
                    d={equitySvg.pipePath}
                    fill="none"
                    stroke={
                      equitySvg.beatingWide
                        ? "var(--mine-w2-pos)"
                        : "var(--mine-w2-neg)"
                    }
                    strokeWidth="2.1"
                  />
                  {equitySvg.lastPipe && (
                    <g>
                      <circle
                        cx={equitySvg.lastPipe.x}
                        cy={equitySvg.lastPipe.y}
                        r="6"
                        fill={
                          equitySvg.beatingWide
                            ? "var(--mine-w2-pos)"
                            : "var(--mine-w2-neg)"
                        }
                        opacity="0.24"
                      />
                      <circle
                        cx={equitySvg.lastPipe.x}
                        cy={equitySvg.lastPipe.y}
                        r="3"
                        fill={
                          equitySvg.beatingWide
                            ? "var(--mine-w2-pos)"
                            : "var(--mine-w2-neg)"
                        }
                        stroke="var(--wt-surface)"
                        strokeWidth="1"
                      />
                    </g>
                  )}
                  {hoveredBtPt && (
                    <>
                      <line
                        x1={hoveredBtPt.x}
                        y1={equitySvg.padT}
                        x2={hoveredBtPt.x}
                        y2={equitySvg.padT + equitySvg.plotH}
                        stroke="var(--wt-text)"
                        strokeWidth="1"
                        strokeDasharray="2 2"
                        opacity="0.45"
                      />
                      <circle
                        cx={hoveredBtPt.x}
                        cy={hoveredBtPt.y}
                        r="3.6"
                        fill={
                          equitySvg.beatingWide
                            ? "var(--mine-w2-pos)"
                            : "var(--mine-w2-neg)"
                        }
                        stroke="var(--wt-surface)"
                        strokeWidth="1"
                      />
                    </>
                  )}
                </svg>
                <div className="wrx-pipe-bt-legend">
                  <span>
                    <i
                      className={`is-pipe${equitySvg.beatingWide ? "" : " is-neg"}`}
                    />
                    {pipeline.name}
                  </span>
                  <span>
                    <i className="is-dashed" />
                    Wide
                  </span>
                  <span className="wrx-pipe-bt-div-key">
                    <i className="is-div-pos" />
                    +edge
                    <i className="is-div-neg" />
                    −edge
                  </span>
                </div>
              </div>
            )}

            <div className="wrx-pipe-bt-branches">
              {RULE_BRANCHES.map((b) => {
                const count = backtest.branchCounts[b] ?? 0;
                if (count <= 0) return null;
                return (
                  <span
                    key={b}
                    className={`wrx-pipe-bt-pill${liveEval.activeBranch === b ? " is-active" : ""}`}
                  >
                    {BRANCH_LABELS[b]} <b>{count}r</b>
                  </span>
                );
              })}
            </div>
          </>
        ) : (
          <p className="wrx-muted-line">
            Waiting for settled rounds to run historical backtest.
          </p>
        )}
      </div>

      {shareOpen && (
        <div
          className="wrx-pipe-qr-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label="Share strategy pipeline"
          onClick={(e) => {
            if (e.target === e.currentTarget) setShareOpen(false);
          }}
        >
          <div className="wrx-pipe-qr-card">
            <header className="wrx-pipe-qr-head">
              <strong>Share “{pipeline.name}”</strong>
              <button
                type="button"
                className="wrx-icon"
                aria-label="Close share dialog"
                onClick={() => setShareOpen(false)}
              >
                ×
              </button>
            </header>
            {shareQr && (
              <div className="wrx-pipe-qr-box">
                <svg
                  viewBox={`0 0 ${shareQr.viewSize} ${shareQr.viewSize}`}
                  width="188"
                  height="188"
                  role="img"
                  aria-label="Strategy pipeline QR code"
                >
                  <rect
                    width={shareQr.viewSize}
                    height={shareQr.viewSize}
                    fill="var(--mine-qr-bg)"
                  />
                  <path d={shareQr.path} fill="var(--mine-qr-fg)" />
                </svg>
              </div>
            )}
            <div className="wrx-pipe-qr-url-row">
              <input
                type="text"
                readOnly
                value={shareUrl}
                aria-label="Shareable pipeline URL"
                onFocus={(e) => e.currentTarget.select()}
              />
              <button
                type="button"
                className="wrx-primary"
                onClick={() => void handleCopyShareLink()}
              >
                {shareCopied ? "Copied" : "Copy link"}
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
export default MineStrategyPipeline;
