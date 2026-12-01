import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { CoreError } from "../core";
import { Dialog } from "../components/shared";
import { ShellFooterVersion } from "../components/ShellFooterVersion";
import {
  listWallets,
  requestPasskeyStepUpToken,
  setLocalOwnerPassword,
} from "../wallets";
import {
  ArrowUpRight,
  Check,
  ChevronDown,
  Clock3,
  Pause,
  Play,
  Plus,
  RefreshCw,
  SlidersHorizontal,
  Wallet,
  Zap,
} from "../icons";
import {
  activateUniversalTask,
  createUniversalTask,
  listUniversalTasks,
  pauseUniversalTask,
  requestTaskStepUpToken,
  runUniversalTaskNow,
  statusPillTone,
  type ApprovalPolicy,
  type ExecMode,
  type ScheduleKind,
  type UniversalTask,
} from "../tasks";
import {
  closeMiningSession,
  createMiningSession,
  DEFAULT_PRESETS,
  deleteMiningStrategy,
  depositMiningSession,
  exportMiningSaltBackup,
  fetchMiningCandles,
  fetchMiningLeaderboard,
  fetchMiningManifest,
  fetchMiningPortfolio,
  fetchMiningProtocolStats,
  fetchMiningStaking,
  fetchMiningStatus,
  fetchSelfKeeperStatus,
  importMiningSaltBackup,
  listRoleMiningWallets,
  listSavedMiningStrategies,
  requestMiningStepUpToken,
  saveMiningStrategy,
  stopMiningSession,
  submitMiningActivateStake,
  submitMiningClaim,
  submitMiningClaimAll,
  submitMiningClaimStaking,
  submitMiningCloseNonce,
  submitMiningCommit,
  submitMiningStake,
  submitMiningUnstake,
  syncMiningManifest,
  triggerSelfKeeperSweep,
  updateMiningPolicy,
  type CandleBar,
  type ClaimableRoundItem,
  type LeaderboardResponse,
  type ManifestStatus,
  type MiningPriceTick,
  type MiningStatus,
  type PortfolioResponse,
  type ProtocolStats,
  type SavedStrategy,
  type SelfKeeperStatus,
  type StakingOverviewResponse,
  type StrategyPreset,
} from "../wen-mining";
import { useUI } from "../ui-preferences";
import type { SolanaWallet } from "../wallets";
import { useWorkspace } from "../workspace";
import {
  MineAllocationCurve,
  RANGE_LABELS,
  RANGE_NAMES,
  rebalanceBucketsBps,
  weightsBpsToCurve80,
} from "./MineAllocationCurve";
import { MineAssetsPage } from "./mine/MineAssetsPage";
import {
  classifyVolatilityRegime,
  computeMiningBudget,
  fitAllocationWeightsToBudget,
  hasConsecutiveSlots,
  parseDecimalToLamports,
  parseSharedCurveParam,
} from "./mine/mine-budget";
import {
  exactTip,
  formatSatFloat,
  formatSolFloat,
  formatSolHuman,
  solToLamportsBig,
} from "./mine/mine-format";
import { MineComposer, type ComposerTab } from "./mine/MineComposer";
import { LivePriceTick, MineLeftRail } from "./mine/MineLeftRail";
import {
  formatBarCountdown,
  MineMarketChart,
  MineRoundHeaderPill,
  RANGE_SPECTRUM_COLORS,
  resolveRoundPhaseCountdown,
  type ChartInterval,
  type FocusedMarketRound,
  type UserChartMarker,
} from "./mine/MineMarketChart";
import { MinePortfolioPage } from "./mine/MinePortfolioPage";
import {
  MineActiveSessionsStrip,
  MineRecordsPanel,
  type RecordsTab,
} from "./mine/MineRecordsPanel";
import {
  computeScheduledOffsets,
  computeScheduledSlots,
  createRandomSeed,
  describeSchedulePattern,
  MineScheduleGrid,
  type ScheduleDraft,
} from "./mine/MineScheduleGrid";
import { MineStakePage } from "./mine/MineStakePage";
import { MineStrategiesPage } from "./mine/MineStrategiesPage";
import "../vendor/wen-mining/wen-retail-scoped.css";
import "./MineWorkspace.css";

type ClusterChoice = "devnet" | "mainnet-beta";
type MineSubRoute = "mine" | "assets" | "strategies" | "portfolio" | "stake";

interface MineReceipt {
  id: number;
  status: "ok" | "warn" | "error";
  title: string;
  detail?: string;
  txSignature?: string;
  showActivity?: boolean;
}

function extractTxSignature(res: unknown): string | undefined {
  if (!res || typeof res !== "object") return undefined;
  const r = res as Record<string, unknown>;
  const ledger =
    r.ledger && typeof r.ledger === "object"
      ? (r.ledger as Record<string, unknown>)
      : null;
  const sig =
    (typeof ledger?.txSignature === "string" && ledger.txSignature) ||
    (typeof ledger?.signature === "string" && ledger.signature) ||
    (typeof r.txSignature === "string" && r.txSignature) ||
    (typeof r.signature === "string" && r.signature) ||
    "";
  return sig.trim() || undefined;
}

function classifyReceiptErrorStatus(msg: string): "warn" | "error" {
  const low = msg.toLowerCase();
  if (
    low.includes("not included") ||
    low.includes("expired") ||
    low.includes("timed out") ||
    low.includes("timeout")
  ) {
    return "warn";
  }
  return "error";
}

const DRAFT_STORAGE_KEY = "fased:mine:draft-v1";
const UI_STORAGE_KEY = "fased:mine:ui-v1";
const REVEAL_ALERT_KEY = "fased:mine:reveal-alert-v1";

function formatRevealTime(unixSec?: number): string {
  if (!unixSec || unixSec <= 0) return "";
  const d = new Date(unixSec * 1000);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr;
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

function parseSharedCurveFromHash(): number[] | null {
  try {
    const hash = window.location.hash || "";
    const qIdx = hash.indexOf("?");
    if (qIdx < 0) return null;
    const raw = new URLSearchParams(hash.slice(qIdx + 1)).get("curve");
    return parseSharedCurveParam(raw);
  } catch {
    return null;
  }
}

function loadStoredDraft(): {
  weightsBps?: number[];
  amountStr?: string;
  roundsCount?: number;
} {
  try {
    const raw =
      typeof localStorage !== "undefined"
        ? localStorage.getItem(DRAFT_STORAGE_KEY)
        : null;
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
}

function loadStoredUi(): {
  composerTab?: ComposerTab;
  recordsTab?: RecordsTab;
  mobileView?: "mine" | "chart" | "activity";
} {
  try {
    const raw =
      typeof localStorage !== "undefined"
        ? localStorage.getItem(UI_STORAGE_KEY)
        : null;
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
}

function playRevealChime() {
  try {
    const Ctx =
      window.AudioContext ||
      (window as unknown as { webkitAudioContext?: typeof AudioContext })
        .webkitAudioContext;
    if (!Ctx) return;
    const ctx = new Ctx();
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();
    osc.type = "sine";
    osc.frequency.setValueAtTime(660, ctx.currentTime);
    gain.gain.setValueAtTime(0.08, ctx.currentTime);
    gain.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.35);
    osc.connect(gain);
    gain.connect(ctx.destination);
    osc.start();
    osc.stop(ctx.currentTime + 0.36);
    window.setTimeout(() => {
      void ctx.close().catch(() => {});
    }, 450);
  } catch {}
}

function formatRangeBoundLabels(
  innerBps = 5,
  outerBps = 20,
): readonly string[] {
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

function humanizeExecMode(mode: string): string {
  if (mode === "standalone") return "Standalone";
  if (mode === "hybrid") return "Hybrid";
  if (mode === "ai") return "AI Strategist";
  return mode;
}

function humanizeScheduleKind(kind: string): string {
  if (kind === "interval") return "Interval";
  if (kind === "continuous") return "Continuous";
  if (kind === "event") return "Round event";
  return kind;
}

export function MineWorkspace() {
  const { t } = useUI();
  const { core, streamClient, navigate, tab } = useWorkspace();

  const subRoute: MineSubRoute =
    tab === "assets" ||
    tab === "strategies" ||
    tab === "portfolio" ||
    tab === "stake"
      ? tab
      : "mine";

  const [cluster] = useState<ClusterChoice>("devnet");
  const [status, setStatus] = useState<MiningStatus | null>(null);
  const [protoStats, setProtoStats] = useState<ProtocolStats | null>(null);
  const [candles, setCandles] = useState<CandleBar[]>([]);
  const [tenMinCandles, setTenMinCandles] = useState<CandleBar[]>([]);
  const [candlesObservedAtMs, setCandlesObservedAtMs] = useState<number | null>(
    null,
  );
  const [feedClockMs, setFeedClockMs] = useState<number>(() => Date.now());
  const [candleFeedMeta, setCandleFeedMeta] = useState<{
    activeFeed: string;
    source: string;
    connection: string;
    stale: boolean;
    fixture: boolean;
    livePrice: number;
    open10m: number;
    moveBps10m: number;
    change24hPct: number | null;
    volume24h: number | null;
    high24h: number | null;
    low24h: number | null;
  }>({
    activeFeed: "",
    source: "",
    connection: "disconnected",
    stale: false,
    fixture: false,
    livePrice: 0,
    open10m: 0,
    moveBps10m: 0,
    change24hPct: null,
    volume24h: null,
    high24h: null,
    low24h: null,
  });
  const [candleInterval, setCandleInterval] = useState<ChartInterval>(() => {
    try {
      const saved =
        typeof localStorage !== "undefined"
          ? localStorage.getItem("fased:mine:chart-interval-v1")
          : null;
      if (
        saved === "10s" ||
        saved === "1m" ||
        saved === "5m" ||
        saved === "10m" ||
        saved === "1h" ||
        saved === "1d"
      ) {
        return saved;
      }
    } catch {}
    return "1m";
  });
  useEffect(() => {
    try {
      if (typeof localStorage !== "undefined") {
        localStorage.setItem("fased:mine:chart-interval-v1", candleInterval);
      }
    } catch {}
  }, [candleInterval]);

  const initialSharedCurve = useMemo(() => parseSharedCurveFromHash(), []);
  const initialDraft = useMemo(() => loadStoredDraft(), []);
  const initialUi = useMemo(() => loadStoredUi(), []);

  const [settledToast, setSettledToast] = useState<{
    roundSlot: number;
    sol: number;
    sat: number;
  } | null>(null);
  const [lastReceipt, setLastReceipt] = useState<MineReceipt | null>(null);
  const receiptSeqRef = useRef(0);
  const emitReceipt = useCallback((r: Omit<MineReceipt, "id">) => {
    receiptSeqRef.current += 1;
    setLastReceipt({ ...r, id: receiptSeqRef.current });
  }, []);
  const clearLastReceipt = useCallback(() => setLastReceipt(null), []);
  const [pulseHitRates, setPulseHitRates] = useState<number[]>([]);
  const seenClaimSlotsRef = useRef<Set<number> | null>(null);
  const [leaderboard, setLeaderboard] = useState<LeaderboardResponse | null>(
    null,
  );
  const [lbWindow, setLbWindow] = useState<"24h" | "7d" | "30d" | "all">("24h");
  const [portfolio, setPortfolio] = useState<PortfolioResponse | null>(null);
  const [staking, setStaking] = useState<StakingOverviewResponse | null>(null);
  const [savedStrategies, setSavedStrategies] = useState<SavedStrategy[]>([]);

  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [selectedWalletId, setSelectedWalletId] = useState("");
  const [walletMenuOpen, setWalletMenuOpen] = useState(false);
  const walletMenuRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!walletMenuOpen) return;
    function onPointerDown(e: MouseEvent) {
      if (
        walletMenuRef.current &&
        !walletMenuRef.current.contains(e.target as Node)
      ) {
        setWalletMenuOpen(false);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") setWalletMenuOpen(false);
    }
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [walletMenuOpen]);
  const [composerTab, setComposerTab] = useState<ComposerTab>(
    () => initialUi.composerTab ?? "mine",
  );
  const [recordsTab, setRecordsTab] = useState<RecordsTab>(
    () => initialUi.recordsTab ?? "active",
  );
  const [mobileView, setMobileView] = useState<"mine" | "chart" | "activity">(
    () => initialUi.mobileView ?? "mine",
  );
  const [revealAlertEnabled, setRevealAlertEnabled] = useState<boolean>(() => {
    try {
      return (
        typeof localStorage !== "undefined" &&
        localStorage.getItem(REVEAL_ALERT_KEY) === "1"
      );
    } catch {
      return false;
    }
  });
  const lastAlertedRevealSlotRef = useRef<number | null>(null);
  const [highlightRange, setHighlightRange] = useState<number | null>(null);
  const [chartExpanded, setChartExpanded] = useState(false);
  const [inspectedMarketRound, setInspectedMarketRound] =
    useState<FocusedMarketRound | null>(null);
  const [change24hPct, setChange24hPct] = useState<number | null>(null);
  const [weightsBps, setWeightsBps] = useState<number[]>(() => {
    if (initialSharedCurve) return initialSharedCurve;
    if (
      Array.isArray(initialDraft.weightsBps) &&
      initialDraft.weightsBps.length === 5 &&
      initialDraft.weightsBps.reduce((a, b) => a + b, 0) === 10000
    ) {
      return initialDraft.weightsBps;
    }
    return [2000, 2000, 2000, 2000, 2000];
  });
  const [presetId, setPresetId] = useState<string>(() => {
    const startW = initialSharedCurve ?? initialDraft.weightsBps;
    if (!startW || startW.length !== 5) return "wide";
    const match = DEFAULT_PRESETS.find(
      (p) =>
        p.id !== "custom" && p.bucketsBps.every((v, idx) => v === startW[idx]),
    );
    return match ? match.id : "custom";
  });
  const [selectedBucket, setSelectedBucket] = useState<number | null>(null);
  const [amountStr, setAmountStr] = useState(
    () => initialDraft.amountStr || "0.1",
  );
  const [roundsCount, setRoundsCount] = useState(() =>
    typeof initialDraft.roundsCount === "number" &&
    initialDraft.roundsCount >= 1
      ? initialDraft.roundsCount
      : 1,
  );
  const [scheduleDraft, setScheduleDraft] = useState<ScheduleDraft>(() => ({
    horizonLabel: "4h",
    scheduleMode: "every",
    startMode: "now",
    selectedOffsets: [0, 1, 2, 3],
    everyN: 1,
    cycleOn: 3,
    cycleOff: 1,
    randomCount: 6,
    randomSeed: createRandomSeed(),
    maxRounds:
      typeof initialDraft.roundsCount === "number" &&
      initialDraft.roundsCount >= 1
        ? initialDraft.roundsCount
        : 1,
    rollingBudget: true,
  }));
  const [countdownSec, setCountdownSec] = useState(0);

  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState(() =>
    initialSharedCurve ? "Loaded shared allocation curve." : "",
  );
  const [error, setError] = useState("");

  // Persist composer draft & tab prefs
  useEffect(() => {
    try {
      if (typeof localStorage !== "undefined") {
        localStorage.setItem(
          DRAFT_STORAGE_KEY,
          JSON.stringify({ weightsBps, amountStr, roundsCount }),
        );
      }
    } catch {}
  }, [weightsBps, amountStr, roundsCount]);

  useEffect(() => {
    try {
      if (typeof localStorage !== "undefined") {
        localStorage.setItem(
          UI_STORAGE_KEY,
          JSON.stringify({ composerTab, recordsTab, mobileView }),
        );
      }
    } catch {}
  }, [composerTab, recordsTab, mobileView]);

  // Auto-dismiss floating action toast after 3.5s (1:1 with WEN)
  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => setNotice(""), 3500);
    return () => window.clearTimeout(timer);
  }, [notice]);

  // Guaranteed monotonic receipt auto-dismiss (10s success, 14s warn/error; never cleared by loadState)
  useEffect(() => {
    if (!lastReceipt) return;
    const ms = lastReceipt.status === "ok" ? 10_000 : 14_000;
    const timer = window.setTimeout(() => setLastReceipt(null), ms);
    return () => window.clearTimeout(timer);
  }, [lastReceipt]);

  // Auto-dismiss async settlement toast after 12s
  useEffect(() => {
    if (!settledToast) return;
    const timer = window.setTimeout(() => setSettledToast(null), 12_000);
    return () => window.clearTimeout(timer);
  }, [settledToast]);

  // Clear receipt only on explicit wallet switch
  const prevWalletIdRef = useRef<string>("");
  useEffect(() => {
    if (
      prevWalletIdRef.current &&
      selectedWalletId &&
      prevWalletIdRef.current !== selectedWalletId
    ) {
      setLastReceipt(null);
    }
    prevWalletIdRef.current = selectedWalletId;
  }, [selectedWalletId]);

  const handleComposerTabChange = useCallback((next: ComposerTab) => {
    setComposerTab(next);
    if (next === "mine") {
      setInspectedMarketRound(null);
    }
  }, []);

  // Modals
  const [marketsOpen, setMarketsOpen] = useState(false);
  const [rulesOpen, setRulesOpen] = useState(false);
  const [curveInfoOpen, setCurveInfoOpen] = useState(false);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [allocModalOpen, setAllocModalOpen] = useState(false);
  const [saveStratOpen, setSaveStratOpen] = useState(false);
  const [saveStratName, setSaveStratName] = useState("My Custom Curve");
  const [walletPolicyOpen, setWalletPolicyOpen] = useState(false);
  const [policyMaxRoundSol, setPolicyMaxRoundSol] = useState("0.5");
  const [policyMaxDailySol, setPolicyMaxDailySol] = useState("5");
  const [policyAutoClaim, setPolicyAutoClaim] = useState(true);
  const [policyAutoStakeWensat, setPolicyAutoStakeWensat] = useState(false);
  const [policyAllowFallbackCrank, setPolicyAllowFallbackCrank] =
    useState(false);
  const [policyAllowMainnet, setPolicyAllowMainnet] = useState(false);
  const [manifest, setManifest] = useState<ManifestStatus | null>(null);
  const [selfKeeper, setSelfKeeper] = useState<SelfKeeperStatus | null>(null);
  const [automationModalOpen, setAutomationModalOpen] = useState(false);
  const [saltBackupOpen, setSaltBackupOpen] = useState(false);
  const [saltBackupMode, setSaltBackupMode] = useState<"export" | "import">(
    "export",
  );
  const [saltBackupPass, setSaltBackupPass] = useState("");
  const [saltBackupJson, setSaltBackupJson] = useState("");
  const [saltBackupNotice, setSaltBackupNotice] = useState("");
  const [miningTasks, setMiningTasks] = useState<UniversalTask[]>([]);
  const [automateOpen, setAutomateOpen] = useState(false);
  const [autoName, setAutoName] = useState("Mining · Wide");
  const [autoExecMode, setAutoExecMode] = useState<ExecMode>("hybrid");
  const [autoApproval, setAutoApproval] = useState<ApprovalPolicy>("semi_auto");
  const [autoSchedule, setAutoSchedule] = useState<ScheduleKind>("interval");
  const [autoIntervalSec, setAutoIntervalSec] = useState("300");
  const [autoEventFilter, setAutoEventFilter] = useState("mining.round.opened");

  const [passkeyEnabled, setPasskeyEnabled] = useState(false);
  const [stepUpPending, setStepUpPending] = useState<{
    action:
      "policy" | "execute" | "mining-session" | "wallet" | "task-activate";
    mode: "step_up" | "password_setup";
    bindingDigest?: string;
    targetId?: string;
    retry: (token?: string) => Promise<void>;
  } | null>(null);
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpPasswordConfirm, setStepUpPasswordConfirm] = useState("");
  const [stepUpError, setStepUpError] = useState("");

  const presets: StrategyPreset[] = useMemo(
    () =>
      status?.presets && status.presets.length >= 6
        ? status.presets
        : DEFAULT_PRESETS,
    [status],
  );

  const parsedAmount = useMemo(() => {
    const n = Number(amountStr);
    return Number.isFinite(n) && n > 0 ? n : 0;
  }, [amountStr]);

  const crowdWeightsBps = useMemo(() => {
    const b = status?.round?.buckets;
    if (b && b.length === 5 && !status?.round?.crowdHidden) {
      const raw = b.map((x) =>
        Math.max(0, Math.round(x.crowdShare * 50) * 200),
      );
      const sum = raw.reduce((acc, v) => acc + v, 0);
      if (sum > 0) {
        if (sum !== 10000) raw[2] = Math.max(0, raw[2] + (10000 - sum));
        return raw;
      }
    }
    const hist = leaderboard?.crowdRangeStakeSol;
    if (Array.isArray(hist) && hist.length === 5) {
      const total = hist.reduce(
        (acc, v) => acc + Math.max(0, Number(v) || 0),
        0,
      );
      if (total > 0) {
        const raw = hist.map((v) =>
          Math.max(
            0,
            Math.round((Math.max(0, Number(v) || 0) / total) * 50) * 200,
          ),
        );
        const sum = raw.reduce((acc, v) => acc + v, 0);
        if (sum !== 10000) raw[2] = Math.max(0, raw[2] + (10000 - sum));
        return raw;
      }
    }
    return [2000, 2000, 2000, 2000, 2000];
  }, [status, leaderboard?.crowdRangeStakeSol]);

  const selectedSlotOffsets = useMemo(
    () => computeScheduledOffsets(scheduleDraft),
    [scheduleDraft],
  );

  const plannedSlots = useMemo(() => {
    const cur = status?.round?.roundSlot ?? 0;
    if (cur <= 0) return [];
    const offset =
      scheduleDraft.startMode === "now"
        ? 0
        : scheduleDraft.startMode === "next"
          ? 1
          : 2;
    if (roundsCount <= 1) {
      return offset > 0 ? [cur + offset] : [];
    }
    return computeScheduledSlots(scheduleDraft, cur);
  }, [status?.round?.roundSlot, scheduleDraft, roundsCount]);

  const selectedWalletIdRef = useRef(selectedWalletId);
  selectedWalletIdRef.current = selectedWalletId;
  const lastLoadedWalletIdRef = useRef<string | null>(null);
  const dirtyWhileHiddenRef = useRef(false);
  const boundaryZeroTicksRef = useRef<{ slot: number; count: number }>({
    slot: 0,
    count: 0,
  });

  const loadState = useCallback(
    async (explicitWalletId?: string) => {
      if (core.mode !== "ready") return;
      setError("");
      const reqWalletId = explicitWalletId ?? selectedWalletIdRef.current;
      try {
        const [st, miningWallets, hasPasskey, ps, cd, cd10m, mTasks] =
          await Promise.all([
            fetchMiningStatus(core, cluster, reqWalletId),
            listRoleMiningWallets(core, cluster).catch(
              () => [] as SolanaWallet[],
            ),
            listWallets(core)
              .then((r) => Boolean(r.security?.passkeyEnabled))
              .catch(() => false),
            fetchMiningProtocolStats(core, cluster).catch(() => null),
            fetchMiningCandles(core, candleInterval, 300).catch(() => null),
            candleInterval === "10m"
              ? Promise.resolve(null)
              : fetchMiningCandles(core, "10m", 144).catch(() => null),
            listUniversalTasks(core, { goal: "mining", limit: 30 }).catch(
              () => [] as UniversalTask[],
            ),
          ]);
        setStatus(st);
        setCountdownSec(st.round.remainingSec);
        setWallets(miningWallets);
        setPasskeyEnabled(hasPasskey);
        setMiningTasks(mTasks);
        if (ps) setProtoStats(ps);
        if (cd) {
          if (Array.isArray(cd.candles)) {
            setCandles(cd.candles);
            if (candleInterval === "10m") {
              setTenMinCandles(cd.candles);
            }
          }
          const obsMs =
            typeof cd.observedAtMs === "number" && cd.observedAtMs > 0
              ? cd.observedAtMs
              : cd.stale
                ? null
                : Date.now();
          if (obsMs !== null) {
            setCandlesObservedAtMs(obsMs);
          }
          setCandleFeedMeta((prev) => ({
            activeFeed: cd.activeFeed ?? cd.source ?? prev.activeFeed,
            source: cd.source ?? prev.source,
            connection:
              cd.connection ?? (cd.stale ? "disconnected" : "connected"),
            stale: Boolean(cd.stale),
            fixture: Boolean(cd.fixture || cd.source === "fixture"),
            livePrice:
              typeof cd.livePrice === "number" && cd.livePrice > 0
                ? cd.livePrice
                : prev.livePrice,
            open10m: prev.open10m,
            moveBps10m: prev.moveBps10m,
            change24hPct:
              typeof cd.change24hPct === "number" &&
              Number.isFinite(cd.change24hPct)
                ? cd.change24hPct
                : prev.change24hPct,
            volume24h:
              typeof cd.volume24h === "number" && Number.isFinite(cd.volume24h)
                ? cd.volume24h
                : prev.volume24h,
            high24h:
              typeof cd.high24h === "number" && Number.isFinite(cd.high24h)
                ? cd.high24h
                : prev.high24h,
            low24h:
              typeof cd.low24h === "number" && Number.isFinite(cd.low24h)
                ? cd.low24h
                : prev.low24h,
          }));
        }
        if (cd10m?.candles) {
          setTenMinCandles(cd10m.candles);
        }
        if (st.savedStrategies) setSavedStrategies(st.savedStrategies);

        const activeWalletId =
          reqWalletId && miningWallets.some((w) => w.id === reqWalletId)
            ? reqWalletId
            : (miningWallets[0]?.id ?? "");
        const prevWalletId = selectedWalletIdRef.current;
        lastLoadedWalletIdRef.current = activeWalletId;
        selectedWalletIdRef.current = activeWalletId;
        if (activeWalletId !== prevWalletId) {
          setSelectedWalletId(activeWalletId);
        }

        const [pf, stk, lb, ss, mf, sk] = await Promise.all([
          fetchMiningPortfolio(core, cluster, activeWalletId).catch(() => null),
          fetchMiningStaking(core, cluster, activeWalletId).catch(() => null),
          fetchMiningLeaderboard(core, cluster, "all").catch(() => null),
          listSavedMiningStrategies(core).catch(() => null),
          fetchMiningManifest(core).catch(() => null),
          fetchSelfKeeperStatus(core).catch(() => null),
        ]);
        if (pf) setPortfolio(pf);
        if (stk) setStaking(stk);
        if (lb) setLeaderboard(lb);
        if (ss?.strategies) setSavedStrategies(ss.strategies);
        if (mf) setManifest(mf);
        if (sk) setSelfKeeper(sk);
      } catch (err) {
        setError(
          err instanceof Error
            ? err.message
            : t("Failed to load mining status"),
        );
      }
    },
    [core, cluster, candleInterval, t],
  );

  // Lightweight round-only refresh for phase boundaries (avoids hammering Portfolio/Leaderboard/Staking every 2s).
  const loadLiveRound = useCallback(async () => {
    if (core.mode !== "ready") return;
    if (typeof document !== "undefined" && document.hidden) return;
    try {
      const st = await fetchMiningStatus(
        core,
        cluster,
        selectedWalletIdRef.current,
      );
      setStatus(st);
      setCountdownSec(st.round.remainingSec);
    } catch {
      // ignore transient boundary poll errors
    }
  }, [core, cluster]);

  useEffect(() => {
    void loadState();
  }, [loadState]);

  useEffect(() => {
    if (
      selectedWalletId &&
      lastLoadedWalletIdRef.current !== null &&
      selectedWalletId !== lastLoadedWalletIdRef.current
    ) {
      void loadState(selectedWalletId);
    }
  }, [selectedWalletId, loadState]);

  const reloadRef = useRef(loadState);
  reloadRef.current = loadState;

  const liveRoundReloadRef = useRef(loadLiveRound);
  liveRoundReloadRef.current = loadLiveRound;

  const candleIntervalRef = useRef(candleInterval);
  candleIntervalRef.current = candleInterval;

  useEffect(() => {
    if (!streamClient || core.mode !== "ready") return;
    let timer: number | undefined;
    const scheduleReload = () => {
      if (typeof document !== "undefined" && document.hidden) {
        dirtyWhileHiddenRef.current = true;
        return;
      }
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        if (typeof document !== "undefined" && document.hidden) {
          dirtyWhileHiddenRef.current = true;
          return;
        }
        void reloadRef.current();
      }, 250);
    };
    const onVisibilityChange = () => {
      if (
        typeof document !== "undefined" &&
        !document.hidden &&
        dirtyWhileHiddenRef.current
      ) {
        dirtyWhileHiddenRef.current = false;
        scheduleReload();
      }
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    const patchTipBar = (
      prev: CandleBar[],
      stepSec: number,
      tick: MiningPriceTick,
    ): CandleBar[] => {
      if (!Number.isFinite(tick.quote) || tick.quote <= 0) return prev;
      const tsSec = Math.floor(
        (tick.quoteAtMs > 0 ? tick.quoteAtMs : Date.now()) / 1000,
      );
      const slotSec = Math.floor(tsSec / stepSec) * stepSec;
      const incoming10s =
        stepSec === 10 && tick.bar10s && tick.bar10s.time > 0
          ? tick.bar10s
          : null;
      if (prev.length === 0) {
        if (incoming10s) return [incoming10s];
        return [
          {
            time: slotSec,
            open: tick.quote,
            high: tick.quote,
            low: tick.quote,
            close: tick.quote,
            volume: 0,
            roundSlot: Math.floor(slotSec / 600),
          },
        ];
      }
      const next = prev.slice();
      const last = next[next.length - 1];
      if (incoming10s && incoming10s.time === last.time) {
        next[next.length - 1] = {
          ...last,
          ...incoming10s,
          roundSlot: Math.floor(incoming10s.time / 600),
        };
        return next;
      }
      if (incoming10s && incoming10s.time > last.time) {
        next.push({
          ...incoming10s,
          roundSlot: Math.floor(incoming10s.time / 600),
        });
        return next.length > 720 ? next.slice(-720) : next;
      }
      if (slotSec > last.time) {
        next.push({
          time: slotSec,
          open: tick.quote,
          high: tick.quote,
          low: tick.quote,
          close: tick.quote,
          volume: 0,
          roundSlot: Math.floor(slotSec / 600),
        });
        return next.length > 720 ? next.slice(-720) : next;
      }
      if (slotSec === last.time) {
        next[next.length - 1] = {
          ...last,
          high: Math.max(last.high, tick.quote),
          low: Math.min(last.low, tick.quote),
          close: tick.quote,
        };
        return next;
      }
      return prev;
    };

    const stepByInterval: Record<ChartInterval, number> = {
      "10s": 10,
      "1m": 60,
      "5m": 300,
      "10m": 600,
      "1h": 3600,
      "1d": 86400,
    };

    const onPriceTick = (frame: { payload?: unknown }) => {
      const tick = frame.payload as MiningPriceTick | undefined;
      if (!tick || typeof tick.quote !== "number" || tick.quote <= 0) return;
      const obsMs = tick.quoteAtMs > 0 ? tick.quoteAtMs : Date.now();
      setCandlesObservedAtMs(obsMs);
      setFeedClockMs(Date.now());
      setCandleFeedMeta((prev) => ({
        activeFeed: tick.activeFeed || prev.activeFeed,
        source: tick.activeFeed || prev.source,
        connection: tick.connection || "connected",
        stale: Boolean(tick.stale),
        fixture: false,
        livePrice: tick.quote,
        open10m:
          typeof tick.open10m === "number" && tick.open10m > 0
            ? tick.open10m
            : prev.open10m,
        moveBps10m:
          typeof tick.moveBps10m === "number"
            ? tick.moveBps10m
            : prev.moveBps10m,
        change24hPct:
          typeof tick.change24hPct === "number" &&
          Number.isFinite(tick.change24hPct)
            ? tick.change24hPct
            : prev.change24hPct,
        volume24h:
          typeof tick.volume24h === "number" && Number.isFinite(tick.volume24h)
            ? tick.volume24h
            : prev.volume24h,
        high24h:
          typeof tick.high24h === "number" && Number.isFinite(tick.high24h)
            ? tick.high24h
            : prev.high24h,
        low24h:
          typeof tick.low24h === "number" && Number.isFinite(tick.low24h)
            ? tick.low24h
            : prev.low24h,
      }));
      if (!tick.stale) {
        const activeStep = stepByInterval[candleIntervalRef.current] ?? 60;
        setCandles((prev) => patchTipBar(prev, activeStep, tick));
        setTenMinCandles((prev) => patchTipBar(prev, 600, tick));
      }
    };

    const onTasksEvent = (msg: { event?: string; payload?: unknown }) => {
      if (msg?.event === "task.log") return;
      const p = msg?.payload as
        { task?: { goalDomain?: string }; goalDomain?: string } | undefined;
      const domain = (p?.task?.goalDomain ?? p?.goalDomain ?? "").toLowerCase();
      if (domain !== "mining") return;
      scheduleReload();
    };

    const unsubMining = streamClient.subscribe("mining", scheduleReload);
    const unsubPrice = streamClient.subscribe("mining:price", onPriceTick);
    const unsubTasks = streamClient.subscribe("tasks", onTasksEvent);
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
      unsubMining();
      unsubPrice();
      unsubTasks();
    };
  }, [streamClient, core.mode]);

  const roundEndsAtRef = useRef<number>(0);
  useEffect(() => {
    roundEndsAtRef.current = status?.round?.endsAt ?? 0;
  }, [status?.round?.endsAt]);

  useEffect(() => {
    const id = window.setInterval(() => {
      const nowMs = Date.now();
      const endsAt = roundEndsAtRef.current;
      if (endsAt > 0) {
        setCountdownSec(Math.max(0, Math.floor(endsAt - nowMs / 1000)));
      } else {
        setCountdownSec((prev) => (prev > 0 ? prev - 1 : 0));
      }
      setFeedClockMs(nowMs);
    }, 1000);
    return () => window.clearInterval(id);
  }, []);

  // Periodic protocol/round refresh + 3s candle HTTP fallback ONLY when stream is disconnected
  useEffect(() => {
    if (core.mode !== "ready") return;
    const id = window.setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      void reloadRef.current();
    }, 15_000);
    const fallbackId = window.setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      const st = streamClient?.getStatus?.();
      if (st === "ws" || st === "sse") return;
      void fetchMiningCandles(core, candleIntervalRef.current, 300)
        .then((cd) => {
          if (!cd) return;
          if (Array.isArray(cd.candles)) {
            setCandles(cd.candles);
            if (candleIntervalRef.current === "10m") {
              setTenMinCandles(cd.candles);
            }
          }
          if (typeof cd.observedAtMs === "number" && cd.observedAtMs > 0) {
            setCandlesObservedAtMs(cd.observedAtMs);
          }
          setCandleFeedMeta((prev) => ({
            ...prev,
            activeFeed: cd.activeFeed ?? cd.source ?? prev.activeFeed,
            source: cd.source ?? prev.source,
            connection:
              cd.connection ?? (cd.stale ? "disconnected" : "connected"),
            stale: Boolean(cd.stale),
            fixture: Boolean(cd.fixture || cd.source === "fixture"),
            livePrice:
              typeof cd.livePrice === "number" && cd.livePrice > 0
                ? cd.livePrice
                : prev.livePrice,
          }));
        })
        .catch(() => {});
    }, 3_000);
    return () => {
      window.clearInterval(id);
      window.clearInterval(fallbackId);
    };
  }, [core, streamClient]);

  // Phase-boundary fast polling (lightweight status-only, capped at 5 zero-countdown ticks per slot)
  const isLiveFeedRound = Boolean(
    status?.round &&
    status.round.source !== "simulation" &&
    status.round.source !== "fixture" &&
    status.round.source !== "gated",
  );
  const currentRoundSlotNum = status?.round?.roundSlot ?? 0;
  const nearPhaseBoundary =
    isLiveFeedRound &&
    ((countdownSec <= 63 && countdownSec >= 55) ||
      (countdownSec <= 33 && countdownSec >= 25) ||
      countdownSec <= 2);
  useEffect(() => {
    if (core.mode !== "ready" || !nearPhaseBoundary) return;
    const id = window.setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      if (countdownSec <= 2) {
        const tracker = boundaryZeroTicksRef.current;
        if (tracker.slot !== currentRoundSlotNum) {
          tracker.slot = currentRoundSlotNum;
          tracker.count = 0;
        }
        tracker.count += 1;
        if (tracker.count > 5) return;
      }
      void liveRoundReloadRef.current();
    }, 3_000);
    return () => window.clearInterval(id);
  }, [core.mode, nearPhaseBoundary, countdownSec, currentRoundSlotNum]);

  // Detect newly settled rounds in portfolio claims and show a toast banner.
  useEffect(() => {
    const items = portfolio?.claimItems;
    if (!items) return;
    if (seenClaimSlotsRef.current === null) {
      seenClaimSlotsRef.current = new Set(items.map((c) => c.roundSlot));
      return;
    }
    const seen = seenClaimSlotsRef.current;
    const newlySettled = items.find((c) => !seen.has(c.roundSlot));
    for (const c of items) seen.add(c.roundSlot);
    if (newlySettled) {
      const slotItems = items.filter(
        (c) => c.roundSlot === newlySettled.roundSlot,
      );
      const totalSol = slotItems.reduce(
        (acc, c) => acc + Number(c.solLamports) / 1e9,
        0,
      );
      const totalSat = slotItems.reduce(
        (acc, c) => acc + Number(c.vestedSatAtoms) / 1e9,
        0,
      );
      setSettledToast({
        roundSlot: newlySettled.roundSlot,
        sol: totalSol,
        sat: totalSat,
      });
    }
  }, [portfolio?.claimItems]);

  const userChartMarkers = useMemo<UserChartMarker[]>(() => {
    const curSlot = status?.round?.roundSlot ?? 0;
    const curEndsAt = status?.round?.endsAt ?? Math.floor(Date.now() / 1000);
    const bySlot = new Map<number, UserChartMarker>();
    const slotToTime = (slot: number, fallbackTs?: number) => {
      if (fallbackTs && fallbackTs > 0) return fallbackTs;
      if (curSlot > 0 && curEndsAt > 0) {
        // curEndsAt is the observation start of entry round curSlot (and end of live race curSlot - 1)
        return curEndsAt + (slot - curSlot) * 600;
      }
      return Math.floor(Date.now() / 1000);
    };
    const claimBySlot = new Map<number, ClaimableRoundItem[]>();
    for (const c of portfolio?.claimItems ?? []) {
      const arr = claimBySlot.get(c.roundSlot) ?? [];
      arr.push(c);
      claimBySlot.set(c.roundSlot, arr);
    }
    for (const [slot, list] of claimBySlot.entries()) {
      const unclaimed = list.some(
        (c) =>
          (!c.solClaimed && Number(c.solLamports) > 0) ||
          Number(c.vestedSatAtoms) > 0 ||
          (!c.btcClaimed && Number(c.btcAtoms) > 0),
      );
      const totalCommitted = list.reduce((s, c) => s + (c.stakedSol || 0), 0);
      const totalSat = list.reduce(
        (s, c) => s + Number(c.satAtoms || c.vestedSatAtoms) / 1e9,
        0,
      );
      bySlot.set(slot, {
        time: slotToTime(slot),
        roundSlot: slot,
        kind: "settled",
        settled: true,
        hasUnclaimed: unclaimed,
        committedSol:
          totalCommitted > 0 ? formatSolFloat(totalCommitted) : null,
        satAwarded: totalSat > 0 ? formatSatFloat(totalSat) : null,
      });
    }
    for (const h of portfolio?.history ?? []) {
      if (h.roundSlot <= 0 || bySlot.has(h.roundSlot)) continue;
      bySlot.set(h.roundSlot, {
        time: slotToTime(h.roundSlot, h.createdAt),
        roundSlot: h.roundSlot,
        kind: h.roundSlot === curSlot ? "active" : "settled",
        settled: h.roundSlot !== curSlot,
        committedSol: h.amountSol ? formatSolFloat(h.amountSol) : null,
        satAwarded: h.amountSat ? formatSatFloat(h.amountSat) : null,
      });
    }
    for (const slot of plannedSlots) {
      if (slot > curSlot && !bySlot.has(slot)) {
        bySlot.set(slot, {
          time: slotToTime(slot),
          roundSlot: slot,
          kind: "planned",
        });
      }
    }
    return [...bySlot.values()].sort((a, b) => a.time - b.time);
  }, [
    status?.round?.roundSlot,
    status?.round?.endsAt,
    portfolio?.claimItems,
    portfolio?.history,
    plannedSlots,
  ]);

  function applyPreset(p: StrategyPreset) {
    setPresetId(p.id);
    setSelectedBucket(null);
    if (p.bucketsBps.length === 5) {
      setWeightsBps([...p.bucketsBps]);
    }
  }

  function handleCurveRebalance(rangeIndex: number, nextBps: number) {
    setPresetId("custom");
    setSelectedBucket(null);
    setWeightsBps((prev) => rebalanceBucketsBps(prev, rangeIndex, nextBps));
  }

  function dominantBucketFromWeights(bps: number[]): number {
    let best = 2;
    let bestVal = -1;
    for (let i = 0; i < bps.length; i++) {
      if ((bps[i] ?? 0) > bestVal) {
        bestVal = bps[i] ?? 0;
        best = i;
      }
    }
    return best;
  }

  function maybeHandleStepUp(
    err: unknown,
    action:
      "policy" | "execute" | "mining-session" | "wallet" | "task-activate",
    retry: (tok?: string) => Promise<void>,
    existingToken?: string,
    targetId?: string,
  ): boolean {
    const code = err instanceof CoreError ? err.code : undefined;
    const bindingDigest =
      err instanceof CoreError ? err.bindingDigest : undefined;
    const msg = err instanceof Error ? err.message : String(err);
    if (code === "owner_password_required") {
      setStepUpError("");
      setStepUpPending({
        action,
        mode: "password_setup",
        bindingDigest,
        targetId,
        retry,
      });
      return true;
    }
    if (
      !existingToken &&
      (code === "step_up_required" ||
        msg.toLowerCase().includes("step-up") ||
        msg.toLowerCase().includes("step_up"))
    ) {
      setStepUpError("");
      setStepUpPending({
        action,
        mode: "step_up",
        bindingDigest,
        targetId,
        retry,
      });
      return true;
    }
    if (existingToken) {
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setStepUpError("");
    }
    setError(msg);
    return false;
  }

  async function runPrimaryAction(stepUpToken?: string) {
    if (core.mode !== "ready") return;
    if (cluster === "mainnet-beta" && !status?.mainnetEnabled) {
      setError(
        status?.mainnetGateNote || t("Mainnet mining is not enabled yet."),
      );
      return;
    }
    if (parsedAmount <= 0) {
      setError(t("Enter a valid SOL amount."));
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    const isScheduledOrMulti =
      roundsCount > 1 || scheduleDraft.startMode !== "now";
    const entrySlot = status?.round.roundSlot ?? 0;
    try {
      if (!isScheduledOrMulti) {
        if (!selectedWalletId) {
          setError(t("Create a Mining wallet in Wallets first."));
          return;
        }
        const activeBucketCount = weightsBps.filter((w) => w > 0).length;
        const res = await submitMiningCommit(
          core,
          {
            walletId: selectedWalletId,
            cluster,
            amountSol: parsedAmount,
            ...(activeBucketCount <= 1 || selectedBucket !== null
              ? {
                  selection:
                    selectedBucket ?? dominantBucketFromWeights(weightsBps),
                }
              : {}),
            strategyId: presetId,
            bucketWeightsBps: weightsBps,
            curve: weightsBpsToCurve80(weightsBps),
          },
          stepUpToken,
        );
        emitReceipt({
          status: "ok",
          title:
            entrySlot > 0 ? `Entered Round #${entrySlot}` : "Round entered",
          detail: `${formatSolFloat(parsedAmount)} SOL`,
          txSignature: extractTxSignature(res),
          showActivity: true,
        });
      } else {
        const wallet = wallets.find((w) => w.id === selectedWalletId);
        const perRound = parsedAmount / Math.max(1, roundsCount);
        const startOffset =
          scheduleDraft.startMode === "now"
            ? 0
            : scheduleDraft.startMode === "next"
              ? 1
              : 2;
        const slotsToSchedule =
          plannedSlots.length > 0
            ? plannedSlots
            : entrySlot > 0
              ? [entrySlot + startOffset]
              : [];
        const created = await createMiningSession(
          core,
          {
            walletId: selectedWalletId,
            walletHandle: wallet?.handle ?? "",
            cluster,
            strategyId: presetId,
            mode: "semi_auto",
            scheduleMode: scheduleDraft.scheduleMode,
            horizonLabel: scheduleDraft.horizonLabel,
            startMode: scheduleDraft.startMode,
            selectedSlots: slotsToSchedule,
            roundsCount,
            perRoundSol: perRound,
            depositSol: parsedAmount,
            rollingBudget: scheduleDraft.rollingBudget,
            autoClaim: policyAutoClaim,
            stopOnReversal: false,
            curve: weightsBpsToCurve80(weightsBps),
          },
          stepUpToken,
        );
        if (scheduleDraft.startMode === "now") {
          await triggerSelfKeeperSweep(core).catch(() => null);
        }
        const firstSlot = slotsToSchedule[0] ?? entrySlot + startOffset;
        const lastSlot =
          slotsToSchedule[slotsToSchedule.length - 1] ??
          firstSlot + Math.max(0, roundsCount - 1);
        const title =
          roundsCount > 1 && firstSlot > 0 && lastSlot > firstSlot
            ? `Entered Rounds #${firstSlot}–#${lastSlot}`
            : firstSlot > 0
              ? scheduleDraft.startMode === "now"
                ? `Entered Round #${firstSlot}`
                : `Scheduled Round #${firstSlot}`
              : `Started ${created.roundsCount || roundsCount}r session`;
        emitReceipt({
          status: "ok",
          title,
          detail: `${formatSolFloat(parsedAmount)} SOL`,
          showActivity: true,
        });
        setRecordsTab("active");
      }
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        isScheduledOrMulti ? "mining-session" : "execute",
        (tok) => runPrimaryAction(tok),
        stepUpToken,
      );
      if (!handled) {
        const msg = err instanceof Error ? err.message : String(err);
        const st = classifyReceiptErrorStatus(msg);
        emitReceipt({
          status: st,
          title:
            st === "warn" ? "Mining entry not included" : "Mining entry failed",
          detail:
            st === "warn"
              ? `${entrySlot > 0 ? `#${entrySlot} · ` : ""}No funds moved. Try again.`
              : msg,
        });
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleClaimAsset(
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
    stepUpToken?: string,
  ) {
    if (!selectedWalletId) {
      setError(t("Attach a Mining wallet first."));
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    const slot =
      item?.roundSlot ??
      portfolio?.claimItems?.[0]?.roundSlot ??
      status?.streak?.[0]?.roundSlot ??
      status?.round.roundSlot ??
      0;
    try {
      const res = await submitMiningClaim(
        core,
        {
          walletId: selectedWalletId,
          cluster,
          asset,
          roundSlot: slot,
          shardId: item?.shardId ?? 0,
          page: item?.page ?? 0,
          entryRow: item?.entryRow ?? 0,
          createAta: asset !== "sol",
        },
        stepUpToken,
      );
      const assetLabel = asset === "sat" ? "WENSAT" : asset.toUpperCase();
      emitReceipt({
        status: "ok",
        title: `${assetLabel} claim confirmed`,
        detail: slot > 0 ? `#${slot}` : undefined,
        txSignature: extractTxSignature(res),
      });
      setInspectedMarketRound(null);
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "execute",
        (tok) => handleClaimAsset(asset, item, tok),
        stepUpToken,
      );
      if (!handled) {
        const msg = err instanceof Error ? err.message : String(err);
        const st = classifyReceiptErrorStatus(msg);
        emitReceipt({
          status: st,
          title: st === "warn" ? "Claim not included" : "Claim failed",
          detail: msg,
        });
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleClaimAll() {
    if (!selectedWalletId) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await submitMiningClaimAll(core, selectedWalletId, cluster);
      const firstSig =
        Array.isArray(res.ledgers) && res.ledgers.length > 0
          ? extractTxSignature({ ledger: res.ledgers[0] })
          : undefined;
      emitReceipt({
        status: "ok",
        title: "Claim All confirmed",
        detail: `${res.count} ${res.count === 1 ? "transaction" : "transactions"}`,
        txSignature: firstSig,
      });
      setInspectedMarketRound(null);
      await loadState();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Claim All failed";
      setError(msg);
      emitReceipt({
        status: classifyReceiptErrorStatus(msg),
        title: "Claim All failed",
        detail: msg,
      });
    } finally {
      setBusy(false);
    }
  }

  async function handleStakeAction(
    kind: "stake" | "unstake" | "activate" | "claim_btc",
    amountSat = 0,
    stepUpToken?: string,
  ) {
    if (!selectedWalletId) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      let res: { review: unknown; ledger: unknown };
      let title = "Staking confirmed";
      let detail: string | undefined;
      if (kind === "stake") {
        res = await submitMiningStake(
          core,
          { walletId: selectedWalletId, cluster, amountSat },
          stepUpToken,
        );
        title = "Stake confirmed";
        detail = `${formatSatFloat(amountSat)} WENSAT`;
      } else if (kind === "unstake") {
        res = await submitMiningUnstake(
          core,
          { walletId: selectedWalletId, cluster, amountSat, createAta: true },
          stepUpToken,
        );
        title = "Unstake confirmed";
        detail = `${formatSatFloat(amountSat)} WENSAT`;
      } else if (kind === "activate") {
        res = await submitMiningActivateStake(
          core,
          { walletId: selectedWalletId, cluster },
          stepUpToken,
        );
        title = "Stake activated";
      } else {
        res = await submitMiningClaimStaking(
          core,
          { walletId: selectedWalletId, cluster, createAta: true },
          stepUpToken,
        );
        title = "BTC rewards claimed";
      }
      emitReceipt({
        status: "ok",
        title,
        detail,
        txSignature: extractTxSignature(res),
      });
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "execute",
        (tok) => handleStakeAction(kind, amountSat, tok),
        stepUpToken,
      );
      if (!handled) {
        const msg = err instanceof Error ? err.message : String(err);
        const st = classifyReceiptErrorStatus(msg);
        emitReceipt({
          status: st,
          title: st === "warn" ? "Staking not included" : "Staking failed",
          detail: msg,
        });
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleSessionAction(
    kind: "deposit" | "stop" | "close",
    id: string,
    sol?: number,
  ) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      if (kind === "deposit") {
        await depositMiningSession(core, id, sol ?? 0.1);
        emitReceipt({
          status: "ok",
          title: "Session deposit confirmed",
          detail: `+${formatSolFloat(sol ?? 0.1)} SOL`,
          showActivity: true,
        });
      } else if (kind === "stop") {
        await stopMiningSession(core, id);
        emitReceipt({
          status: "ok",
          title: "Session stopped",
          showActivity: true,
        });
      } else {
        await closeMiningSession(core, id);
        emitReceipt({
          status: "ok",
          title: "Session closed",
          showActivity: true,
        });
      }
      await loadState();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(msg);
      emitReceipt({
        status: classifyReceiptErrorStatus(msg),
        title: `Session ${kind} failed`,
        detail: msg,
      });
    } finally {
      setBusy(false);
    }
  }

  function openWalletPolicyModal() {
    const mp = currentWallet?.policy.mining;
    if (mp) {
      setPolicyMaxRoundSol(
        (Math.max(1e7, Number(mp.maxSolPerRoundLamports) || 5e8) / 1e9).toFixed(
          2,
        ),
      );
      setPolicyMaxDailySol(
        (Math.max(5e7, Number(mp.maxDailySolLamports) || 5e9) / 1e9).toFixed(2),
      );
      setPolicyAutoClaim(mp.autoClaim ?? true);
      setPolicyAutoStakeWensat(mp.autoStakeWensat ?? false);
      setPolicyAllowFallbackCrank(mp.allowFallbackCrank ?? false);
      setPolicyAllowMainnet(mp.allowMainnet ?? false);
    }
    setWalletPolicyOpen(true);
  }

  async function handleCloseNonce(
    item: ClaimableRoundItem,
    stepUpToken?: string,
  ) {
    if (!selectedWalletId) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await submitMiningCloseNonce(
        core,
        {
          walletId: selectedWalletId,
          cluster,
          roundSlot: item.roundSlot,
          nonce: item.nonce,
        },
        stepUpToken,
      );
      emitReceipt({
        status: "ok",
        title: "Rent reclaimed",
        detail: `#${item.roundSlot}`,
        txSignature: extractTxSignature(res),
      });
      setStepUpPending(null);
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "execute",
        (tok) => handleCloseNonce(item, tok),
        stepUpToken,
      );
      if (!handled) {
        const msg = err instanceof Error ? err.message : String(err);
        emitReceipt({
          status: classifyReceiptErrorStatus(msg),
          title: "Rent reclaim failed",
          detail: msg,
        });
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleTriggerSweep() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const sk = await triggerSelfKeeperSweep(core);
      setSelfKeeper(sk);
      setNotice(
        sk.lastSweepSummary || "Completed background mining task sweep.",
      );
      await loadState();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Task sweep failed");
    } finally {
      setBusy(false);
    }
  }

  async function handleSyncManifest() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const res = await syncMiningManifest(core);
      setManifest(res.manifest);
      setNotice(
        res.synced
          ? `Protocol settings updated (v${res.manifest.sequence}).`
          : res.error || "Protocol settings are up to date.",
      );
      await loadState();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Update check failed");
    } finally {
      setBusy(false);
    }
  }

  async function savePolicy(stepUpToken?: string) {
    if (!selectedWalletId) return;
    setBusy(true);
    setError("");
    try {
      const perRoundLamports = String(
        Math.round(Math.max(0.01, Number(policyMaxRoundSol) || 0.5) * 1e9),
      );
      const dailyLamports = String(
        Math.round(Math.max(0.05, Number(policyMaxDailySol) || 5) * 1e9),
      );
      const activeWallet = wallets.find((w) => w.id === selectedWalletId);
      await updateMiningPolicy(
        core,
        {
          walletId: selectedWalletId,
          maxPerTxLamports: perRoundLamports,
          maxDailyLamports: dailyLamports,
          confirmLoosen: true,
          expectedPolicyHash: activeWallet?.policy.policyHash,
          mining: {
            cluster: policyAllowMainnet ? "mainnet-beta" : cluster,
            maxSolPerRoundLamports: perRoundLamports,
            maxDailySolLamports: dailyLamports,
            allowedStrategies: presets.map((p) => p.id),
            autoClaim: policyAutoClaim,
            autoStakeWensat: policyAutoStakeWensat,
            allowFallbackCrank: policyAllowFallbackCrank,
            allowMainnet: policyAllowMainnet,
          },
        },
        stepUpToken,
      );
      setWalletPolicyOpen(false);
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setNotice(t("Updated Mining wallet policy."));
      await loadState();
    } catch (err) {
      maybeHandleStepUp(err, "policy", (tok) => savePolicy(tok), stepUpToken);
    } finally {
      setBusy(false);
    }
  }

  async function submitStepUp() {
    if (!stepUpPending || !stepUpPassword.trim()) {
      setStepUpError(t("Owner password is required."));
      return;
    }
    if (
      stepUpPending.mode === "password_setup" &&
      stepUpPassword !== stepUpPasswordConfirm
    ) {
      setStepUpError(t("Passwords do not match."));
      return;
    }
    setStepUpError("");
    try {
      if (stepUpPending.mode === "password_setup") {
        await setLocalOwnerPassword(core, stepUpPassword);
      }
      if (
        stepUpPending.bindingDigest !== undefined ||
        stepUpPending.mode === "step_up"
      ) {
        const token =
          stepUpPending.action === "task-activate"
            ? await requestTaskStepUpToken(
                core,
                stepUpPassword,
                stepUpPending.targetId ?? selectedWalletId,
              )
            : await requestMiningStepUpToken(
                core,
                stepUpPassword,
                stepUpPending.action,
                selectedWalletId,
                stepUpPending.bindingDigest ?? "",
              );
        await stepUpPending.retry(token);
      } else {
        await stepUpPending.retry(undefined);
      }
    } catch (err) {
      setStepUpError(
        err instanceof Error ? err.message : t("Step-up verification failed"),
      );
    }
  }

  async function submitStepUpPasskey() {
    if (!stepUpPending) return;
    setStepUpError("");
    try {
      const wid =
        stepUpPending.action === "task-activate"
          ? (stepUpPending.targetId ?? selectedWalletId)
          : selectedWalletId;
      const res = await requestPasskeyStepUpToken(
        core,
        stepUpPending.action,
        wid,
        stepUpPending.bindingDigest ?? "",
      );
      await stepUpPending.retry(res.stepUpToken);
    } catch (err) {
      setStepUpError(
        err instanceof Error ? err.message : t("Passkey verification failed"),
      );
    }
  }

  function handleShareCurve() {
    const pcts = weightsBps.map((w) => +(w / 100).toFixed(2)).join(",");
    const link = `${window.location.origin}${window.location.pathname}#mine?curve=${pcts}`;
    if (!navigator.clipboard?.writeText) {
      setNotice(link);
      return;
    }
    void navigator.clipboard
      .writeText(link)
      .then(() => setNotice("Share curve link copied."))
      .catch(() => setNotice("Copy failed — copy the URL from the bar."));
  }

  function applyFittedWeights(rawWeights: number[], sourceLabel?: string) {
    const depLamports = parseDecimalToLamports(amountStr);
    const budgetLamports =
      depLamports && depLamports > 0n
        ? depLamports / BigInt(Math.max(1, roundsCount))
        : 0n;
    const fitted =
      budgetLamports > 0n
        ? fitAllocationWeightsToBudget(rawWeights, budgetLamports)
        : rawWeights;
    const matched = presets.find(
      (p) => p.id !== "custom" && p.bucketsBps.every((v, i) => v === fitted[i]),
    );
    setPresetId(matched ? matched.id : "custom");
    setSelectedBucket(null);
    setWeightsBps(fitted);
    setMobileView("mine");
    setComposerTab("mine");
    setInspectedMarketRound(null);
    setNotice(
      sourceLabel
        ? `Applied ${sourceLabel} curve.`
        : "Applied distribution curve.",
    );
  }

  function toggleRevealAlert() {
    setRevealAlertEnabled((prev) => {
      const next = !prev;
      try {
        if (typeof localStorage !== "undefined") {
          localStorage.setItem(REVEAL_ALERT_KEY, next ? "1" : "0");
        }
      } catch {}
      if (
        next &&
        typeof Notification !== "undefined" &&
        Notification.permission === "default"
      ) {
        void Notification.requestPermission().catch(() => {});
      }
      setNotice(next ? "Reveal alert enabled." : "Reveal alert muted.");
      return next;
    });
  }

  async function handleSaveCurrentStrategy() {
    setBusy(true);
    try {
      await saveMiningStrategy(core, {
        name: saveStratName.trim() || "Custom Strategy",
        description: `${presetId} curve saved from #mine`,
        bucketsBps: weightsBps,
      });
      setSaveStratOpen(false);
      setNotice("Saved strategy to library.");
      await loadState();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save strategy");
    } finally {
      setBusy(false);
    }
  }

  function openAutomateDialog() {
    const presetLabel =
      presets.find((p) => p.id === presetId)?.name ?? presetId;
    setAutoName(`Mining · ${presetLabel}`);
    setAutoExecMode("hybrid");
    setAutoApproval("semi_auto");
    setAutoSchedule("interval");
    setAutoIntervalSec("300");
    setAutoEventFilter("mining.round.opened");
    setAutomateOpen(true);
  }

  async function submitAutomateTask(stepUpToken?: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const ivSec = Math.max(15, Math.round(Number(autoIntervalSec) || 300));
      const scheduleSpec =
        autoSchedule === "interval"
          ? { intervalSec: ivSec }
          : autoSchedule === "continuous"
            ? { intervalSec: 60, eventFilter: autoEventFilter.trim() }
            : { eventFilter: autoEventFilter.trim() || "mining.round.opened" };
      const created = await createUniversalTask(
        core,
        {
          name: autoName.trim() || `Mining · ${presetId}`,
          goalDomain: "mining",
          goalObjective: `Automate ${presetId} mining (${amountStr} SOL)`,
          scheduleKind: autoSchedule,
          scheduleSpec,
          execMode: autoExecMode,
          approvalPolicy: autoApproval,
          executionBinding: {
            walletHandle:
              currentWallet?.handle || currentWallet?.id || selectedWalletId,
            venue: "wen_mining",
            cluster,
          },
          attachments: {
            personaId:
              autoExecMode === "standalone" ? undefined : "mining_strategist",
            skillIds:
              autoExecMode === "standalone"
                ? []
                : ["sk-mining-trend", "sk-mining-claim"],
            strategyId: presetId,
          },
          constraints: {
            stopOnReversal: false,
            cooldownSec: 30,
          },
          status: "active",
          createdVia: "ui",
        },
        stepUpToken,
      );
      setAutomateOpen(false);
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setNotice(`Created mining task: ${created.name}`);
      await loadState();
      setAutomationModalOpen(true);
    } catch (err) {
      maybeHandleStepUp(
        err,
        "task-activate",
        (tok) => submitAutomateTask(tok),
        stepUpToken,
        currentWallet?.id || selectedWalletId || "mining",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleMiningTask(
    task: UniversalTask,
    stepUpToken?: string,
  ) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      if (task.status === "active") {
        await pauseUniversalTask(core, task.id, "Paused from #mine");
        setNotice(`Paused task: ${task.name}`);
      } else {
        await activateUniversalTask(core, task.id, stepUpToken);
        setNotice(`Activated task: ${task.name}`);
      }
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      await loadState();
    } catch (err) {
      maybeHandleStepUp(
        err,
        "task-activate",
        (tok) => handleToggleMiningTask(task, tok),
        stepUpToken,
        task.id,
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleRunMiningTask(task: UniversalTask) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const run = await runUniversalTaskNow(core, task.id);
      setNotice(
        `${task.name}: ${run.decisionSummary || run.actionTaken || run.status}`,
      );
      await loadState();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to execute task"),
      );
    } finally {
      setBusy(false);
    }
  }

  // Sync ?curve=... query params on hash navigation (e.g. from Assets / Portfolio / Strategies)
  useEffect(() => {
    const applyFromHash = () => {
      const parsed = parseSharedCurveFromHash();
      if (parsed) {
        const matched = presets.find(
          (p) =>
            p.id !== "custom" && p.bucketsBps.every((v, i) => v === parsed[i]),
        );
        setPresetId(matched ? matched.id : "custom");
        setSelectedBucket(null);
        setWeightsBps(parsed);
        setNotice("Loaded shared allocation curve.");
      }
    };
    window.addEventListener("hashchange", applyFromHash);
    return () => window.removeEventListener("hashchange", applyFromHash);
  }, [presets]);

  // Accurate check for whether the user actually has unrevealed direct entries in the current round
  const hasUnrevealedDirect = useMemo(() => {
    const curSlot = status?.round?.roundSlot ?? 0;
    if (!curSlot) return false;
    const hist = portfolio?.history ?? [];
    const hasCommit = hist.some(
      (h) => h.roundSlot === curSlot && h.kind.toLowerCase().includes("commit"),
    );
    if (!hasCommit) return false;
    const hasReveal = hist.some(
      (h) => h.roundSlot === curSlot && h.kind.toLowerCase().includes("reveal"),
    );
    return !hasReveal;
  }, [status?.round?.roundSlot, portfolio?.history]);

  // Trigger optional 660Hz chime + Desktop notification when entering REVEAL with unrevealed entries
  useEffect(() => {
    const curSlot = status?.round?.roundSlot ?? 0;
    const isReveal = (status?.round?.phase ?? "").toUpperCase() === "REVEAL";
    if (
      !revealAlertEnabled ||
      !isReveal ||
      !hasUnrevealedDirect ||
      curSlot <= 0 ||
      lastAlertedRevealSlotRef.current === curSlot
    ) {
      return;
    }
    lastAlertedRevealSlotRef.current = curSlot;
    playRevealChime();
    try {
      if (
        typeof Notification !== "undefined" &&
        Notification.permission === "granted"
      ) {
        new Notification(`Round #${curSlot} Reveal Open`, {
          body: "Your committed mining entry is ready to reveal.",
        });
      }
    } catch {}
  }, [
    revealAlertEnabled,
    status?.round?.roundSlot,
    status?.round?.phase,
    hasUnrevealedDirect,
  ]);

  // Global power-user keyboard shortcuts (1–5 subroutes, / search focus, ? shortcuts modal, Esc closes modals)
  useEffect(() => {
    if (typeof window === "undefined") return;
    const anyModalOpen =
      marketsOpen ||
      rulesOpen ||
      curveInfoOpen ||
      shortcutsOpen ||
      scheduleOpen ||
      allocModalOpen ||
      saveStratOpen ||
      walletPolicyOpen ||
      automationModalOpen ||
      automateOpen ||
      Boolean(stepUpPending);
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      const target = e.target as HTMLElement | null;
      const tag = target?.tagName;
      if (
        tag === "INPUT" ||
        tag === "TEXTAREA" ||
        tag === "SELECT" ||
        target?.isContentEditable
      ) {
        return;
      }
      if (e.key === "Escape") {
        setShortcutsOpen(false);
        setMarketsOpen(false);
        setRulesOpen(false);
        setCurveInfoOpen(false);
        return;
      }
      if (anyModalOpen) return;
      if (e.key === "1") {
        navigate("mine");
        return;
      }
      if (e.key === "2") {
        navigate("mine/assets");
        return;
      }
      if (e.key === "3") {
        navigate("mine/portfolio");
        return;
      }
      if (e.key === "4") {
        navigate("mine/stake");
        return;
      }
      if (e.key === "5") {
        navigate("mine/strategies");
        return;
      }
      if (e.key === "?") {
        e.preventDefault();
        setShortcutsOpen(true);
        return;
      }
      if (e.key === "/") {
        const searchEl = document.querySelector<HTMLInputElement>(
          '.fased-mine-root input[type="search"]',
        );
        if (searchEl) {
          e.preventDefault();
          searchEl.focus();
          searchEl.select();
        }
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    navigate,
    marketsOpen,
    rulesOpen,
    curveInfoOpen,
    shortcutsOpen,
    scheduleOpen,
    allocModalOpen,
    saveStratOpen,
    walletPolicyOpen,
    automationModalOpen,
    automateOpen,
    stepUpPending,
  ]);

  const mainnetLocked =
    cluster === "mainnet-beta" && !(status?.mainnetEnabled ?? false);
  const activeMiningTaskCount = miningTasks.filter(
    (tk) => tk.status === "active",
  ).length;
  const activeSessionsCount = useMemo(
    () => (status?.sessions ?? []).filter((s) => s.status === "active").length,
    [status?.sessions],
  );
  const candlesAreStale = candleFeedMeta.fixture
    ? false
    : Boolean(candleFeedMeta.stale) ||
      (candlesObservedAtMs !== null &&
        feedClockMs - candlesObservedAtMs > 12_000);

  const round = useMemo(() => {
    const base = status?.round;
    if (!base) return undefined;
    if (candleFeedMeta.fixture) return base;
    if (candlesAreStale) {
      return {
        ...base,
        markPriceUsd: 0,
      };
    }
    if (candleFeedMeta.livePrice > 0) {
      const openP =
        typeof base.liveOracleOpenUsd === "number" && base.liveOracleOpenUsd > 0
          ? base.liveOracleOpenUsd
          : candleFeedMeta.open10m > 0
            ? candleFeedMeta.open10m
            : base.openPriceUsd > 0
              ? base.openPriceUsd
              : candleFeedMeta.livePrice;
      const moveBps =
        openP > 0
          ? Math.round(((candleFeedMeta.livePrice - openP) / openP) * 10_000)
          : candleFeedMeta.moveBps10m;
      return {
        ...base,
        openPriceUsd: openP,
        markPriceUsd: candleFeedMeta.livePrice,
        moveBps,
      };
    }
    return base;
  }, [status?.round, candleFeedMeta, candlesAreStale]);

  // Live browser tab countdown timer aligned to live observing race ("04:12 · C · Fased" or "[00:24 REVEAL] Fased")
  useEffect(() => {
    if (typeof document === "undefined") return;
    const baseTitle = "Fased";
    const r = round;
    if (!r || !r.roundSlot) {
      if (document.title !== baseTitle) document.title = baseTitle;
      return;
    }
    const { phase: livePhase, phaseSec } = resolveRoundPhaseCountdown(
      r.phase,
      countdownSec,
    );
    const isReveal = livePhase === "REVEAL";
    const showSec = isReveal ? phaseSec : countdownSec;
    const cd = formatBarCountdown(showSec);
    const liveOpen =
      typeof r.liveOracleOpenUsd === "number" && r.liveOracleOpenUsd > 0
        ? r.liveOracleOpenUsd
        : r.openPriceUsd;
    const mv =
      liveOpen > 0 && r.markPriceUsd > 0
        ? ((r.markPriceUsd - liveOpen) / liveOpen) * 10_000
        : (r.moveBps ?? 0);
    const inBps = r.liveRaceInnerBps || r.innerBps || 5;
    const outBps = r.liveRaceOuterBps || r.outerBps || 20;
    const rIdx =
      mv < -outBps ? 0 : mv < -inBps ? 1 : mv < inBps ? 2 : mv < outBps ? 3 : 4;
    const rangeLetter = String.fromCharCode(65 + rIdx);
    const next =
      isReveal && hasUnrevealedDirect
        ? `[${cd} REVEAL] Fased`
        : `${cd} · ${rangeLetter} · Fased`;
    if (document.title !== next) document.title = next;
    return () => {
      document.title = baseTitle;
    };
  }, [round, countdownSec, hasUnrevealedDirect]);
  const currentWallet = wallets.find((w) => w.id === selectedWalletId) ?? null;
  const revealUntilStr = formatRevealTime(selfKeeper?.nextRevealAt);
  const stakedSat =
    (staking?.userActiveSat ?? 0) + (staking?.userPendingSat ?? 0);

  // Distinct claimable rounds + staking BTC (accurate badge count matching WEN)
  const claimBadgeCount = useMemo(() => {
    const slots = new Set<number>();
    for (const c of portfolio?.claimItems ?? []) {
      if (
        (!c.solClaimed && Number(c.solLamports) > 0) ||
        Number(c.vestedSatAtoms) > 0 ||
        (!c.btcClaimed && Number(c.btcAtoms) > 0)
      ) {
        slots.add(c.roundSlot);
      }
    }
    return slots.size + ((staking?.claimableBtc ?? 0) > 0 ? 1 : 0);
  }, [portfolio?.claimItems, staking?.claimableBtc]);

  const isCustomSchedule =
    scheduleDraft.scheduleMode !== "every" ||
    scheduleDraft.everyN > 1 ||
    ![1, 2, 6, 12].includes(roundsCount);
  const schedulePatternLabel = describeSchedulePattern(
    scheduleDraft,
    roundsCount,
  );
  const scheduleHasConsecutive = useMemo(
    () =>
      roundsCount > 1 &&
      (selectedSlotOffsets.length > 1
        ? hasConsecutiveSlots(selectedSlotOffsets)
        : scheduleDraft.scheduleMode === "every" && scheduleDraft.everyN === 1),
    [roundsCount, selectedSlotOffsets, scheduleDraft],
  );

  // Live telemetry bar calculations (1:1 with WEN)
  const telemetryOnline = core.mode === "ready" && Boolean(round);
  const poolSol = round?.totalPoolSol ?? 0;
  const liveMiners = round?.minerCount ?? 0;
  const activeInnerBps = round?.innerBps ?? 5;
  const activeOuterBps = round?.outerBps ?? 20;
  const win24hPct = useMemo(() => {
    const list = leaderboard?.rounds ?? [];
    if (list.length === 0) return null;
    const avg =
      list.reduce(
        (s, r) => s + (r.crowdShares?.[r.winningRange ?? 2] ?? 0.2) * 100,
        0,
      ) / list.length;
    return avg;
  }, [leaderboard?.rounds]);
  const liveBoostMult =
    protoStats &&
    protoStats.phase === 0 &&
    protoStats.boostMultiplier > 1 &&
    protoStats.boostAwardedSat < protoStats.boostBudgetSat
      ? protoStats.boostMultiplier
      : 1;
  const liveEstSatPerRound =
    poolSol > 0
      ? 28.5 * liveBoostMult * Math.min(1, poolSol / 5)
      : 28.5 * liveBoostMult;

  const openAddMiningWallet = () => {
    try {
      sessionStorage.setItem("fased:wallets:presetRole", "mining");
    } catch {}
    navigate("wallets/accounts");
  };

  // Reordered 1:1 with WEN so keyboard shortcuts 1–5 align left-to-right!
  const navSubTabs: Array<{ id: MineSubRoute; label: string }> = [
    { id: "mine", label: "Mine" },
    { id: "assets", label: "Assets" },
    { id: "portfolio", label: "Portfolio" },
    { id: "stake", label: "Stake" },
    { id: "strategies", label: "Strategies" },
  ];

  // Shared modal budget preview for Allocation & Save Strategy modals
  const modalBudget = useMemo(
    () =>
      computeMiningBudget({
        depositInput: amountStr,
        weightsBps,
        roundsCount: Math.max(1, roundsCount),
        consecutive: scheduleHasConsecutive,
      }),
    [amountStr, weightsBps, roundsCount, scheduleHasConsecutive],
  );
  const mobileTargetInfo = useMemo(() => {
    const curSlot = round?.roundSlot ?? 0;
    const offset =
      scheduleDraft.startMode === "now"
        ? 0
        : scheduleDraft.startMode === "next"
          ? 1
          : 2;
    const firstSlot = curSlot > 0 ? curSlot + offset : 0;
    const lastSlot =
      plannedSlots.length > 0
        ? plannedSlots[plannedSlots.length - 1]
        : firstSlot + Math.max(0, roundsCount - 1);
    const heading =
      firstSlot > 0
        ? roundsCount > 1 && lastSlot > firstSlot
          ? `#${firstSlot}–#${lastSlot}`
          : `#${firstSlot} · Entry`
        : roundsCount > 1
          ? `${roundsCount} rounds`
          : "Next round";
    const { phaseSec } = resolveRoundPhaseCountdown(round?.phase, countdownSec);
    const isRolling = isLiveFeedRound && countdownSec <= 0;
    const baseRaceStartMs =
      round?.endsAt && round.endsAt > 0
        ? round.endsAt * 1000
        : Math.ceil(Date.now() / 600_000) * 600_000;
    const startHm = new Intl.DateTimeFormat(undefined, {
      hour: "2-digit",
      minute: "2-digit",
      hourCycle: "h23",
    }).format(baseRaceStartMs + offset * 600_000);
    const timer =
      offset > 0
        ? `Start · ${startHm}`
        : isRolling
          ? "Rolling…"
          : formatBarCountdown(phaseSec);
    return { heading, timer };
  }, [
    round?.roundSlot,
    round?.phase,
    round?.endsAt,
    scheduleDraft.startMode,
    plannedSlots,
    roundsCount,
    countdownSec,
    isLiveFeedRound,
  ]);
  const mobileBalanceLamports = solToLamportsBig(portfolio?.solBalanceSol ?? 0);
  const mobileDepositLamports = parseDecimalToLamports(amountStr);
  const mobileInsufficient =
    Boolean(selectedWalletId) &&
    mobileDepositLamports !== null &&
    mobileDepositLamports > 0n &&
    mobileDepositLamports + 10_000_000n > mobileBalanceLamports;
  const mobileNeedsWallet = !selectedWalletId && roundsCount <= 1;
  const mobileCtaDisabled =
    busy ||
    Boolean(protoStats?.paused) ||
    mainnetLocked ||
    (!mobileNeedsWallet &&
      (!modalBudget.valid ||
        mobileInsufficient ||
        !mobileDepositLamports ||
        mobileDepositLamports <= 0n));
  const mobileCtaLabel = busy
    ? "Confirming…"
    : protoStats?.paused
      ? "Protocol paused"
      : mainnetLocked
        ? "Mainnet Gated"
        : mobileNeedsWallet
          ? "+ Add Wallet"
          : mobileInsufficient
            ? "Insufficient SOL"
            : `Mine · ${mobileDepositLamports ? formatSolHuman(mobileDepositLamports.toString()) : amountStr} SOL →`;

  const isBootstrap = protoStats?.phase === 0;
  const bootstrapSolPct =
    protoStats && protoStats.lpSolMin > 0
      ? Math.min(100, (protoStats.lpSol / protoStats.lpSolMin) * 100)
      : 0;
  const bootstrapSatPct =
    protoStats && protoStats.lpSatMin > 0
      ? Math.min(100, (protoStats.lpSat / protoStats.lpSatMin) * 100)
      : 0;

  return (
    <section
      className="wrx fased-mine-root mine-shell is-mine-terminal"
      aria-label={t("Mine")}
    >
      <h1 className="sr-only">{t("Mine")}</h1>

      <header className="mine-topbar">
        <div className="mine-title-row">
          <nav className="mine-subnav" aria-label="Mining workspace tabs">
            {navSubTabs.map((item) => (
              <button
                key={item.id}
                type="button"
                className={`mine-subnav-tab${subRoute === item.id ? " is-active" : ""}`}
                aria-current={subRoute === item.id ? "page" : undefined}
                onClick={() =>
                  navigate(item.id === "mine" ? "mine" : `mine/${item.id}`)
                }
              >
                {item.label}
              </button>
            ))}
          </nav>
        </div>

        <div className="mine-top-actions">
          {revealUntilStr && (
            <span
              className="mine-awake-pill"
              title="Keep app open until Auto-Reveal window closes"
            >
              <Clock3 size={12} aria-hidden="true" />
              <span>Keep awake until {revealUntilStr}</span>
            </span>
          )}

          <button
            type="button"
            className={`mine-icon-pill${selfKeeper?.running || activeMiningTaskCount > 0 ? " is-active" : ""}`}
            aria-label="Mining tasks and automation"
            title="Mining Tasks & Automation"
            onClick={() => setAutomationModalOpen(true)}
          >
            <Zap size={14} aria-hidden="true" />
            {(selfKeeper?.running || activeMiningTaskCount > 0) && (
              <i className="mine-icon-dot" aria-hidden="true" />
            )}
            {activeMiningTaskCount > 0 && (
              <em className="mine-icon-count">{activeMiningTaskCount}</em>
            )}
          </button>

          {currentWallet ? (
            <div className="mine-wallet-anchor" ref={walletMenuRef}>
              <button
                type="button"
                className="mine-wallet-pill"
                aria-label="Mining wallet"
                aria-expanded={wallets.length > 1 ? walletMenuOpen : undefined}
                title={
                  wallets.length > 1
                    ? `${currentWallet.name} (${shortAddr(currentWallet.publicKey)}) · Switch wallet or limits`
                    : `Mining wallet ${shortAddr(currentWallet.publicKey)} · Limits`
                }
                onClick={() => {
                  if (wallets.length > 1) {
                    setWalletMenuOpen((v) => !v);
                  } else {
                    openWalletPolicyModal();
                  }
                }}
              >
                <Wallet size={13} aria-hidden="true" />
                <span className="mine-wallet-addr">
                  {wallets.length > 1
                    ? currentWallet.name
                    : shortAddr(currentWallet.publicKey)}
                </span>
                <span className="mine-wallet-bal">
                  {(portfolio?.solBalanceSol ?? 0).toFixed(2)} SOL
                </span>
                {wallets.length > 1 && (
                  <ChevronDown size={12} aria-hidden="true" />
                )}
              </button>
              {walletMenuOpen && wallets.length > 1 && (
                <div
                  className="mine-wallet-menu"
                  role="menu"
                  aria-label="Switch mining wallet"
                >
                  {wallets.map((w) => {
                    const active = w.id === selectedWalletId;
                    return (
                      <button
                        key={w.id}
                        type="button"
                        role="menuitemradio"
                        aria-checked={active}
                        className={`mine-wallet-menu-item${active ? " is-active" : ""}`}
                        onClick={() => {
                          setSelectedWalletId(w.id);
                          setWalletMenuOpen(false);
                        }}
                      >
                        <span className="mine-wallet-menu-name">
                          <strong>{w.name}</strong>
                          <code>{shortAddr(w.publicKey)}</code>
                        </span>
                        {active && <Check size={13} aria-hidden="true" />}
                      </button>
                    );
                  })}
                  <div className="mine-wallet-menu-sep" />
                  <button
                    type="button"
                    role="menuitem"
                    className="mine-wallet-menu-item"
                    onClick={() => {
                      setWalletMenuOpen(false);
                      openWalletPolicyModal();
                    }}
                  >
                    <span className="mine-wallet-menu-action">
                      <SlidersHorizontal size={13} aria-hidden="true" />
                      <span>Limits &amp; policy</span>
                    </span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="mine-wallet-menu-item"
                    onClick={() => {
                      setWalletMenuOpen(false);
                      try {
                        sessionStorage.setItem(
                          "fased:wallets:presetRole",
                          "mining",
                        );
                      } catch {}
                      navigate("wallets/accounts");
                    }}
                  >
                    <span className="mine-wallet-menu-action">
                      <Plus size={13} aria-hidden="true" />
                      <span>Add Mining Wallet</span>
                    </span>
                  </button>
                </div>
              )}
            </div>
          ) : (
            <button
              type="button"
              className="mine-add-wallet-btn"
              aria-label="Add mining wallet"
              title="Create a Mining wallet in Wallets"
              onClick={() => {
                try {
                  sessionStorage.setItem("fased:wallets:presetRole", "mining");
                } catch {}
                navigate("wallets/accounts");
              }}
            >
              <Plus size={13} aria-hidden="true" />
              <span>Add Wallet</span>
            </button>
          )}

          <button
            type="button"
            className="icon-btn"
            aria-label="Keyboard shortcuts"
            title="Shortcuts (?)"
            onClick={() => setShortcutsOpen(true)}
          >
            <span className="mine-shortcut-glyph" aria-hidden="true">
              ?
            </span>
          </button>

          <button
            type="button"
            className="icon-btn"
            aria-label="Refresh round telemetry"
            title="Refresh"
            onClick={() => void loadState()}
          >
            <RefreshCw size={14} aria-hidden="true" />
          </button>
        </div>
      </header>

      {subRoute === "mine" && (
        <>
          <div className="mine-mobile-market-strip">
            <button
              type="button"
              className="mine-rail-asset-select"
              onClick={() => setMarketsOpen(true)}
            >
              <img
                src="/wen/sat-icon-small.svg"
                alt=""
                width={20}
                height={20}
                className="mine-rail-asset-logo"
                aria-hidden="true"
              />
              <span>Satcoin</span>
              <span className="mine-rail-caret" aria-hidden="true">
                ▾
              </span>
            </button>
            <strong>
              <LivePriceTick value={round?.markPriceUsd} />
            </strong>
            {change24hPct !== null && Number.isFinite(change24hPct) && (
              <span
                className={`mine-price-chg24 ${change24hPct >= 0 ? "is-up" : "is-down"}`}
              >
                {change24hPct >= 0 ? "+" : ""}
                {change24hPct.toFixed(2)}%
              </span>
            )}
            <MineRoundHeaderPill
              round={round}
              countdownSec={countdownSec}
              compact={true}
              pinnedSlot={inspectedMarketRound?.roundSlot ?? null}
              onUnpin={() => setInspectedMarketRound(null)}
            />
            <button
              type="button"
              className={`mine-mobile-swap-btn${mobileView === "mine" && composerTab === "swap" ? " is-active" : ""}`}
              aria-label="Swap WENSAT"
              title="Swap WENSAT"
              aria-pressed={mobileView === "mine" && composerTab === "swap"}
              onClick={() => {
                if (mobileView === "mine" && composerTab === "swap") {
                  handleComposerTabChange("mine");
                } else {
                  setMobileView("mine");
                  handleComposerTabChange("swap");
                }
              }}
            >
              <svg
                width="14"
                height="14"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
              >
                <path d="M7 16V4M7 4L3 8M7 4l4 4" />
                <path d="M17 8v12m0 0 4-4m-4 4-4-4" />
              </svg>
            </button>
          </div>
          <div
            className="mine-mobile-views"
            role="group"
            aria-label="Mobile terminal view"
          >
            <button
              type="button"
              aria-pressed={mobileView === "mine" && composerTab === "mine"}
              onClick={() => {
                setMobileView("mine");
                handleComposerTabChange("mine");
              }}
            >
              Mine
            </button>
            <button
              type="button"
              aria-pressed={mobileView === "chart"}
              onClick={() => setMobileView("chart")}
            >
              Chart
            </button>
            <button
              type="button"
              aria-pressed={mobileView === "mine" && composerTab === "claim"}
              onClick={() => {
                setMobileView("mine");
                handleComposerTabChange("claim");
              }}
            >
              <span>Claim</span>
              {claimBadgeCount > 0 && (
                <em className="mine-tab-badge is-alert">{claimBadgeCount}</em>
              )}
            </button>
            <button
              type="button"
              aria-pressed={mobileView === "activity"}
              onClick={() => setMobileView("activity")}
            >
              <span>Activity</span>
              {activeSessionsCount > 0 && (
                <em className="wrx-tab-count is-live">{activeSessionsCount}</em>
              )}
            </button>
          </div>
          <div className={`mine-grid-3col mine-mobile-${mobileView}`}>
            <MineLeftRail
              round={round}
              stats={protoStats}
              staking={staking}
              portfolio={portfolio}
              stakedSat={stakedSat}
              userPoolSharePct={staking?.sharePct ?? null}
              change24hPct={change24hPct}
              claimBadgeCount={claimBadgeCount}
              selectedWalletId={selectedWalletId}
              onOpenMarkets={() => setMarketsOpen(true)}
              onOpenRules={() => setRulesOpen(true)}
              onOpenClaim={() => {
                setComposerTab("claim");
                setRecordsTab("claims");
              }}
              onNavigateSub={(sub) => navigate(`mine/${sub}`)}
            />

            <div
              className={`mine-center-col${chartExpanded ? " is-chart-expanded" : ""}`}
            >
              {isBootstrap && protoStats && (
                <div
                  className="wrx-bootstrap-banner"
                  role="status"
                  aria-label="LP bootstrap progress"
                >
                  <div className="wrx-bootstrap-banner-copy">
                    <strong>LP Bootstrap</strong>
                    <span>
                      SOL{" "}
                      <b>
                        {formatSolFloat(protoStats.lpSol)} /{" "}
                        {formatSolFloat(protoStats.lpSolMin)}
                      </b>{" "}
                      ({bootstrapSolPct.toFixed(0)}%) · WENSAT{" "}
                      <b>
                        {formatSatFloat(protoStats.lpSat, { compact: true })} /{" "}
                        {formatSatFloat(protoStats.lpSatMin, { compact: true })}
                      </b>{" "}
                      ({bootstrapSatPct.toFixed(0)}%)
                    </span>
                  </div>
                  <button
                    type="button"
                    className="mine-link-btn"
                    onClick={() => setRulesOpen(true)}
                  >
                    Rules
                  </button>
                </div>
              )}

              <MineMarketChart
                candles={candles}
                tenMinCandles={tenMinCandles}
                interval={candleInterval}
                onIntervalChange={setCandleInterval}
                round={round}
                countdownSec={countdownSec}
                observedAtMs={candlesObservedAtMs}
                isStale={candlesAreStale}
                source={
                  candleFeedMeta.fixture
                    ? "fixture"
                    : candlesAreStale
                      ? "unavailable"
                      : "live"
                }
                activeFeed={candleFeedMeta.activeFeed}
                tickerChange24hPct={candleFeedMeta.change24hPct}
                streak={status?.streak ?? []}
                crowdWeights={crowdWeightsBps}
                userWeightsBps={weightsBps}
                plannedSlots={plannedSlots}
                userMarkers={userChartMarkers}
                highlightRange={highlightRange}
                onSelectHighlightRange={setHighlightRange}
                expanded={chartExpanded}
                onToggleExpand={() => setChartExpanded((v) => !v)}
                externalFocusRound={inspectedMarketRound}
                onClearExternalFocus={() => setInspectedMarketRound(null)}
                onChange24hPct={setChange24hPct}
                onApplyPresetFromTechnicals={applyFittedWeights}
                onPulseHitRatesChange={setPulseHitRates}
              />

              {recordsTab !== "active" && !chartExpanded && (
                <MineActiveSessionsStrip
                  sessions={status?.sessions ?? []}
                  currentSlot={round?.roundSlot ?? 0}
                  busy={busy}
                  onDepositSession={(id, sol) =>
                    void handleSessionAction("deposit", id, sol)
                  }
                  onStopSession={(id) => void handleSessionAction("stop", id)}
                  onCloseSession={(id) => void handleSessionAction("close", id)}
                  onOpenActive={() => setRecordsTab("active")}
                />
              )}

              <MineRecordsPanel
                activeTab={recordsTab}
                onTabChange={setRecordsTab}
                round={round}
                stats={protoStats}
                staking={staking}
                sessions={status?.sessions ?? []}
                portfolio={portfolio}
                protocolRounds={leaderboard?.rounds ?? []}
                streak={status?.streak ?? []}
                userWeightsBps={weightsBps}
                cluster={cluster}
                selectedWalletId={selectedWalletId}
                busy={busy}
                error={error}
                inspectedRoundSlot={inspectedMarketRound?.roundSlot ?? null}
                revealAlertEnabled={revealAlertEnabled}
                onToggleRevealAlert={toggleRevealAlert}
                onRevealRound={() => void handleTriggerSweep()}
                onRefresh={() => void loadState()}
                onAddWallet={openAddMiningWallet}
                onInspectMarketRound={setInspectedMarketRound}
                onDepositSession={(id, sol) =>
                  void handleSessionAction("deposit", id, sol)
                }
                onStopSession={(id) => void handleSessionAction("stop", id)}
                onCloseSession={(id) => void handleSessionAction("close", id)}
                onClaimAsset={(asset, item) =>
                  void handleClaimAsset(asset, item)
                }
                onClaimAll={() => void handleClaimAll()}
                onClaimStakingBtc={() => void handleStakeAction("claim_btc")}
                onCloseNonce={(it) => void handleCloseNonce(it)}
                onLoadCurveWeights={(weights) => {
                  const matched = presets.find(
                    (p) =>
                      p.id !== "custom" &&
                      p.bucketsBps.every((v, i) => v === weights[i]),
                  );
                  setPresetId(matched ? matched.id : "custom");
                  setSelectedBucket(null);
                  setWeightsBps(weights);
                  setMobileView("mine");
                  handleComposerTabChange("mine");
                  setNotice("Loaded round allocation into Mine.");
                }}
                onLoadCurveFromSlot={(sel) => {
                  const next = [500, 500, 500, 500, 500];
                  next[Math.max(0, Math.min(4, sel))] = 8000;
                  setPresetId("custom");
                  setSelectedBucket(null);
                  setWeightsBps(next);
                  setMobileView("mine");
                  handleComposerTabChange("mine");
                  setNotice(
                    `Loaded Range ${String.fromCharCode(65 + sel)} bias.`,
                  );
                }}
                onNavigateSub={(sub) => navigate(`mine/${sub}`)}
              />
            </div>

            <MineComposer
              composerTab={composerTab}
              onComposerTabChange={handleComposerTabChange}
              presets={presets}
              presetId={presetId}
              weightsBps={weightsBps}
              selectedBucket={selectedBucket}
              highlightRange={highlightRange}
              round={round}
              stats={protoStats}
              roundsCount={roundsCount}
              schedulePatternLabel={schedulePatternLabel}
              isCustomSchedule={isCustomSchedule}
              selectedSlotOffsets={selectedSlotOffsets}
              startMode={scheduleDraft.startMode}
              onStartModeChange={(m) =>
                setScheduleDraft((d) => ({ ...d, startMode: m }))
              }
              onQuickRounds={(n) => {
                setRoundsCount(n);
                setScheduleDraft((d) => ({
                  ...d,
                  scheduleMode: "every",
                  everyN: 1,
                  maxRounds: n,
                }));
              }}
              onOpenScheduleGrid={() => setScheduleOpen(true)}
              amountStr={amountStr}
              onAmountChange={setAmountStr}
              walletSolBalance={portfolio?.solBalanceSol ?? 0}
              selectedWalletId={selectedWalletId}
              onSelectPreset={applyPreset}
              onCurveRebalance={handleCurveRebalance}
              onOpenAllocationModal={(idx) => {
                if (typeof idx === "number") setSelectedBucket(idx);
                setAllocModalOpen(true);
              }}
              onShareCurve={handleShareCurve}
              onOpenSaveStrategy={() => setSaveStratOpen(true)}
              onOpenStrategies={() => navigate("mine/strategies")}
              onOpenCurveInfo={() => setCurveInfoOpen(true)}
              onOpenRules={() => setRulesOpen(true)}
              onPrimarySubmit={() => void runPrimaryAction()}
              onAddWallet={openAddMiningWallet}
              hasUnrevealedEntries={hasUnrevealedDirect}
              onRevealRound={() => void handleTriggerSweep()}
              onClaimAsset={(asset, item) => void handleClaimAsset(asset, item)}
              onClaimAll={() => void handleClaimAll()}
              onClaimStakingBtc={() => void handleStakeAction("claim_btc")}
              onCloseNonce={(it) => void handleCloseNonce(it)}
              onCopyAddress={(label, addr) => {
                void navigator.clipboard?.writeText(addr);
                setNotice(`Copied ${label} address.`);
              }}
              onOpenJupiter={() => navigate("terminals/jupiter")}
              portfolio={portfolio}
              staking={staking}
              claimBadgeCount={claimBadgeCount}
              countdownSec={countdownSec}
              cluster={cluster}
              mainnetLocked={mainnetLocked}
              mainnetGateNote={status?.mainnetGateNote}
              mintAddress={protoStats?.mintAddress ?? ""}
              poolAddress={protoStats?.poolAddress ?? ""}
              lpSol={protoStats?.lpSol ?? 0}
              lpSat={protoStats?.lpSat ?? 0}
              busy={busy}
              notice={notice}
              error={error}
              pulseHitRates={pulseHitRates}
              pinnedRoundSlot={inspectedMarketRound?.roundSlot ?? null}
              onReturnLive={() => setInspectedMarketRound(null)}
              activeSessionsCount={activeSessionsCount}
              onOpenMobileActivity={() => {
                setMobileView("activity");
                setRecordsTab("active");
              }}
            />
          </div>

          {composerTab === "mine" && (
            <div
              className="mine-mobile-action"
              role="region"
              aria-label="Round action bar"
            >
              <span>
                <small>{mobileTargetInfo.heading}</small>
                <b className="mono">{mobileTargetInfo.timer}</b>
                {(error || mobileInsufficient) && (
                  <em className="mine-mobile-action-err" role="alert">
                    {error || "Insufficient SOL balance"}
                  </em>
                )}
              </span>
              <button
                type="button"
                className="wrx-primary"
                disabled={mobileCtaDisabled}
                onClick={() => {
                  if (mobileNeedsWallet) openAddMiningWallet();
                  else void runPrimaryAction();
                }}
              >
                {mobileCtaLabel}
              </button>
            </div>
          )}
        </>
      )}

      {subRoute === "assets" && (
        <div className="mine-subpage-terminal">
          <MineAssetsPage
            leaderboard={leaderboard}
            stats={protoStats}
            staking={staking}
            portfolio={portfolio}
            round={round}
            countdownSec={countdownSec}
            cluster={cluster}
            online={telemetryOnline}
            loading={!leaderboard && core.mode === "ready"}
            windowChoice={lbWindow}
            onWindowChange={setLbWindow}
            onNavigateMine={() => navigate("mine")}
            onNavigateStake={() => navigate("mine/stake")}
            onUseCurve={(weights) => {
              setPresetId("custom");
              setSelectedBucket(null);
              setWeightsBps(weights);
              navigate("mine");
              setNotice("Loaded curve into Mine composer.");
            }}
          />
        </div>
      )}

      {subRoute === "strategies" && (
        <div className="mine-subpage-terminal">
          <MineStrategiesPage
            presets={presets}
            savedStrategies={savedStrategies}
            currentWeightsBps={weightsBps}
            rounds={
              leaderboard?.roundsArchive?.length
                ? leaderboard.roundsArchive
                : (leaderboard?.rounds ?? [])
            }
            crowdWinPct={
              leaderboard?.windows?.all?.avgWinRateBps != null
                ? leaderboard.windows.all.avgWinRateBps / 100
                : leaderboard?.avgWinRateBps != null
                  ? leaderboard.avgWinRateBps / 100
                  : null
            }
            online={telemetryOnline}
            onSaveStrategy={async (inp) => {
              await saveMiningStrategy(core, inp);
              await loadState();
            }}
            onDeleteStrategy={async (id) => {
              await deleteMiningStrategy(core, id);
              await loadState();
            }}
            onUseInMine={(id, weights) => {
              const matched = presets.some((p) => p.id === id);
              setPresetId(matched ? id : "custom");
              setSelectedBucket(null);
              setWeightsBps([...weights]);
              navigate("mine");
              setNotice("Applied strategy to Mine composer.");
            }}
            onLaunchTask={openAutomateDialog}
            onNavigateMine={() => navigate("mine")}
            onRefresh={() => void loadState()}
          />
        </div>
      )}

      {subRoute === "portfolio" && (
        <div className="mine-subpage-terminal">
          <MinePortfolioPage
            portfolio={portfolio}
            staking={staking}
            stats={protoStats}
            leaderboard={leaderboard}
            sessions={status?.sessions ?? []}
            round={round}
            wallet={currentWallet ?? undefined}
            cluster={cluster}
            online={telemetryOnline}
            busy={busy}
            onClaimAsset={(asset, item) => void handleClaimAsset(asset, item)}
            onClaimAll={() => void handleClaimAll()}
            onClaimStakingBtc={() => void handleStakeAction("claim_btc")}
            onCloseNonce={(it) => void handleCloseNonce(it)}
            onDepositSession={(id, sol) =>
              void handleSessionAction("deposit", id, sol)
            }
            onStopSession={(id) => void handleSessionAction("stop", id)}
            onCloseSession={(id) => void handleSessionAction("close", id)}
            onOpenPolicy={openWalletPolicyModal}
            onAddWallet={openAddMiningWallet}
            onRefresh={() => void loadState()}
            onNavigateMine={() => navigate("mine")}
            onNavigateStake={() => navigate("mine/stake")}
            onOpenRound={(slot) => {
              setRecordsTab("rounds");
              navigate("mine");
              setNotice(`Opened Round #${slot} in Mine.`);
            }}
            onReplayCurve={(weights) => {
              setPresetId("custom");
              setSelectedBucket(null);
              setWeightsBps(weights);
              navigate("mine");
              setNotice("Loaded round allocation into Mine composer.");
            }}
          />
        </div>
      )}

      {subRoute === "stake" && (
        <div className="mine-subpage-terminal">
          <MineStakePage
            staking={staking}
            stats={protoStats}
            rounds={
              leaderboard?.roundsArchive?.length
                ? leaderboard.roundsArchive
                : (leaderboard?.rounds ?? [])
            }
            btcUsd={round?.markPriceUsd ?? null}
            cluster={cluster}
            selectedWalletId={selectedWalletId}
            online={telemetryOnline}
            mainnetLocked={mainnetLocked}
            busy={busy}
            onStake={(sat) => void handleStakeAction("stake", sat)}
            onUnstake={(sat) => void handleStakeAction("unstake", sat)}
            onActivate={() => void handleStakeAction("activate")}
            onClaimBtc={() => void handleStakeAction("claim_btc")}
            onAddWallet={openAddMiningWallet}
            onNavigateMine={() => navigate("mine")}
          />
        </div>
      )}

      {subRoute === "mine" && (
        <footer
          className="mine-telemetry-bar wrx-telemetry-bar"
          role="region"
          aria-label="Mining status bar"
        >
          <span className="wrx-tel-item">
            <i
              className={`wrx-tel-dot ${telemetryOnline ? "is-ok" : "is-warn"}`}
              aria-hidden="true"
            />
            {telemetryOnline ? "Live" : "Offline"}
          </span>
          <span
            className="wrx-tel-item"
            title="Live round SOL pool vs. 5 SOL full-issuance gate"
          >
            Pool {formatSolFloat(poolSol, { compact: true })} / 5 SOL
          </span>
          <span className="wrx-tel-item wrx-tel-hide-md">
            {liveMiners} {liveMiners === 1 ? "miner" : "miners"}
          </span>
          <span
            className="wrx-tel-item wrx-tel-hide-lg"
            title="Live dynamic A–E range bounds"
          >
            Bounds ±{(activeInnerBps / 100).toFixed(2)}% / ±
            {(activeOuterBps / 100).toFixed(2)}%
          </span>
          <span className="wrx-tel-group-right">
            {win24hPct !== null && (
              <span
                className="wrx-tel-item wrx-tel-hide-lg"
                title="24h global crowd win rate"
              >
                24h Win {win24hPct.toFixed(1)}%
              </span>
            )}
            <span
              className="wrx-tel-item wrx-tel-hide-md"
              title="Current round WENSAT issuance rate"
            >
              ~{formatSatFloat(liveEstSatPerRound, { compact: true })} WENSAT/r
            </span>
            {selectedWalletId && claimBadgeCount > 0 && (
              <button
                type="button"
                className="wrx-tel-action mine-tel-action"
                onClick={() => {
                  setComposerTab("claim");
                  setRecordsTab("claims");
                }}
              >
                Unclaimed {claimBadgeCount}
              </button>
            )}
            <ShellFooterVersion />
          </span>
        </footer>
      )}

      {notice && !lastReceipt && (
        <p className="wrx-toast mine-floating-toast" role="status">
          {notice}
        </p>
      )}

      {lastReceipt && (
        <div
          className={`wrx-receipt-toast is-${lastReceipt.status}`}
          role={lastReceipt.status === "error" ? "alert" : "status"}
          aria-live="polite"
        >
          <i
            className={`wrx-toast-dot is-${lastReceipt.status}`}
            aria-hidden="true"
          />
          <div className="wrx-toast-copy">
            <strong>{lastReceipt.title}</strong>
            {(lastReceipt.detail || lastReceipt.txSignature) && (
              <span className="wrx-toast-meta">
                {lastReceipt.detail && <span>{lastReceipt.detail}</span>}
                {lastReceipt.txSignature && (
                  <a
                    href={`https://solscan.io/tx/${encodeURIComponent(lastReceipt.txSignature)}${cluster === "devnet" ? "?cluster=devnet" : ""}`}
                    target="_blank"
                    rel="noreferrer"
                    className="wrx-toast-link"
                  >
                    Tx ↗
                  </a>
                )}
              </span>
            )}
          </div>
          {lastReceipt.showActivity && (
            <button
              type="button"
              className="wrx-primary wrx-toast-cta"
              onClick={() => {
                navigate("mine");
                setRecordsTab("active");
                setMobileView("activity");
                clearLastReceipt();
              }}
            >
              Activity →
            </button>
          )}
          <button
            type="button"
            className="wrx-icon wrx-toast-close"
            aria-label="Dismiss confirmation"
            onClick={clearLastReceipt}
          >
            ×
          </button>
        </div>
      )}

      {settledToast && !lastReceipt && (
        <div
          className="wrx-settled-toast mine-settled-toast-fixed"
          role="status"
        >
          <span>
            <b>Round #{settledToast.roundSlot} settled</b> · +
            {formatSolFloat(settledToast.sol)} SOL · +
            {formatSatFloat(settledToast.sat)} WENSAT
          </span>
          <button
            type="button"
            className="wrx-primary"
            onClick={() => {
              navigate("mine");
              setRecordsTab("claims");
              setComposerTab("claim");
              setSettledToast(null);
            }}
          >
            Claim →
          </button>
          <button
            type="button"
            className="wrx-icon"
            aria-label="Dismiss settlement notice"
            onClick={() => setSettledToast(null)}
          >
            ×
          </button>
        </div>
      )}

      {scheduleOpen && (
        <MineScheduleGrid
          draft={scheduleDraft}
          currentSlot={round?.roundSlot ?? 0}
          amountStr={amountStr}
          weightsBps={weightsBps}
          onChange={(next) => {
            setScheduleDraft(next);
            const cnt = computeScheduledOffsets(next).length;
            setRoundsCount(cnt);
          }}
          onClose={() => setScheduleOpen(false)}
        />
      )}

      {allocModalOpen && (
        <Dialog
          title="Allocation"
          className="mine-dialog"
          onClose={() => setAllocModalOpen(false)}
        >
          <div className="wrx-custom-allocation">
            <div className="wrx-modal-distribution">
              <MineAllocationCurve
                weightsBps={weightsBps}
                innerBps={activeInnerBps}
                outerBps={activeOuterBps}
                onRebalance={handleCurveRebalance}
              />
            </div>
            {RANGE_LABELS.map((code, idx) => {
              const pctVal = (weightsBps[idx] ?? 0) / 100;
              const boundsLabels = formatRangeBoundLabels(
                activeInnerBps,
                activeOuterBps,
              );
              const bucketLamports = modalBudget.allocationsLamports
                ? modalBudget.allocationsLamports[idx]
                : null;
              return (
                <label
                  key={code}
                  className="wrx-allocation-row"
                  style={
                    {
                      "--range-color": RANGE_SPECTRUM_COLORS[idx],
                    } as React.CSSProperties
                  }
                >
                  <div className="wrx-range-heading">
                    <span className="wrx-range-letter">{code}</span>
                    <span className="wrx-range-copy">
                      <b>{RANGE_NAMES[idx]}</b>
                      <small>{boundsLabels[idx]}</small>
                    </span>
                    <span className="wrx-range-value">
                      <b>{Number(pctVal.toFixed(2))}%</b>
                      <small
                        title={
                          bucketLamports !== null
                            ? exactTip(bucketLamports.toString(), 9, "SOL")
                            : "Unavailable"
                        }
                      >
                        {bucketLamports !== null
                          ? formatSolHuman(bucketLamports.toString())
                          : "—"}{" "}
                        <img
                          src="/wen/sol-icon.svg"
                          alt="SOL"
                          width={12}
                          height={12}
                        />
                      </small>
                    </span>
                  </div>
                  <input
                    type="range"
                    min={0}
                    max={10000}
                    step={1}
                    aria-label={`${RANGE_NAMES[idx]} weight`}
                    aria-valuetext={`${Number(pctVal.toFixed(2))}%`}
                    value={weightsBps[idx] ?? 0}
                    onChange={(e) =>
                      handleCurveRebalance(idx, Number(e.target.value))
                    }
                  />
                </label>
              );
            })}
            {modalBudget.error && (
              <p className="mine-error" role="alert">
                {modalBudget.error}
              </p>
            )}
            <footer className="wrx-allocation-footer">
              <span>
                Total:{" "}
                {Number(
                  (weightsBps.reduce((s, w) => s + w, 0) / 100).toFixed(2),
                )}
                %
              </span>
              <div className="mine-modal-actions">
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => applyPreset(presets[0])}
                >
                  Reset Wide
                </button>
                <button
                  type="button"
                  className="wrx-primary wrx-dialog-done-sm"
                  onClick={() => setAllocModalOpen(false)}
                >
                  Done
                </button>
              </div>
            </footer>
          </div>
        </Dialog>
      )}

      {marketsOpen && (
        <Dialog
          title="Mining markets"
          className="mine-dialog"
          onClose={() => setMarketsOpen(false)}
        >
          <section
            className="wrx-markets-drawer"
            aria-label="Available mining markets"
          >
            <button
              type="button"
              className="wrx-market-row is-active"
              onClick={() => {
                setMobileView("mine");
                setMarketsOpen(false);
              }}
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
                <b>
                  {round?.markPriceUsd
                    ? new Intl.NumberFormat("en-US", {
                        style: "currency",
                        currency: "USD",
                        maximumFractionDigits: 2,
                      }).format(round.markPriceUsd)
                    : "—"}
                </b>
                <small
                  className={
                    typeof round?.moveBps === "number"
                      ? round.moveBps >= 0
                        ? "is-up"
                        : "is-down"
                      : ""
                  }
                >
                  {typeof round?.moveBps === "number" &&
                  (round?.openPriceUsd ?? 0) > 0
                    ? `${round.moveBps >= 0 ? "+" : ""}${(round.moveBps / 100).toFixed(2)}%`
                    : isBootstrap
                      ? "Bootstrap"
                      : "Live"}
                </small>
              </span>
              <span className="wrx-market-badge is-live">
                {protoStats?.paused
                  ? "Paused"
                  : isBootstrap
                    ? "Bootstrap"
                    : "Live"}
              </span>
            </button>
            {(
              [
                ["Solana", "SOL / USD · 10m"],
                ["Ethereum", "ETH / USD · 10m"],
                ["Gold", "XAU / USD · 10m"],
              ] as const
            ).map(([name, sub]) => (
              <div
                key={sub}
                className="wrx-market-row is-upcoming"
                aria-disabled="true"
              >
                <span className="wrx-market-id">
                  <span className="wrx-market-monogram">
                    {name.slice(0, 1)}
                  </span>
                  <span>
                    <b>{name}</b>
                    <small>{sub}</small>
                  </span>
                </span>
                <span className="wrx-market-price">
                  <b>—</b>
                  <small>Isolated pool</small>
                </span>
                <span className="wrx-market-badge">Upcoming</span>
              </div>
            ))}
          </section>
        </Dialog>
      )}

      {shortcutsOpen && (
        <Dialog
          title="Keyboard shortcuts"
          className="mine-dialog"
          onClose={() => setShortcutsOpen(false)}
        >
          <dl className="wrx-shortcuts-dl mine-shortcuts-dl">
            <div>
              <dt>Mine</dt>
              <dd>
                <kbd>1</kbd>
              </dd>
            </div>
            <div>
              <dt>Assets</dt>
              <dd>
                <kbd>2</kbd>
              </dd>
            </div>
            <div>
              <dt>Portfolio</dt>
              <dd>
                <kbd>3</kbd>
              </dd>
            </div>
            <div>
              <dt>Stake</dt>
              <dd>
                <kbd>4</kbd>
              </dd>
            </div>
            <div>
              <dt>Strategies</dt>
              <dd>
                <kbd>5</kbd>
              </dd>
            </div>
            <div>
              <dt>Focus search filter</dt>
              <dd>
                <kbd>/</kbd>
              </dd>
            </div>
            <div>
              <dt>Shortcuts</dt>
              <dd>
                <kbd>?</kbd>
              </dd>
            </div>
            <div>
              <dt>Close modal / menu</dt>
              <dd>
                <kbd>Esc</kbd>
              </dd>
            </div>
          </dl>
        </Dialog>
      )}

      {curveInfoOpen && (
        <Dialog
          title="Curve strategies"
          className="mine-dialog"
          onClose={() => setCurveInfoOpen(false)}
        >
          <div className="wrx-info-dialog">
            <p>
              Curve presets distribute your per-round SOL across BTC&apos;s five
              10-minute move ranges (A–E). Drag any bar directly or open
              Allocation to fine-tune weights to 0.01%.
            </p>
            <dl className="wrx-info-dl">
              <div>
                <dt>Wide</dt>
                <dd>
                  Even 20% split across all five ranges for steady returns.
                </dd>
              </div>
              <div>
                <dt>Tight</dt>
                <dd>
                  Concentrates weight in Center (C) and adjacent B/D bands.
                </dd>
              </div>
              <div>
                <dt>Trend ↑ / ↓</dt>
                <dd>
                  Skews exposure toward bullish (D–E) or bearish (A–B) moves.
                </dd>
              </div>
              <div>
                <dt>Tails</dt>
                <dd>
                  Targets high-volatility breakouts in outer A and E ranges.
                </dd>
              </div>
              <div>
                <dt>Custom</dt>
                <dd>Any user-tuned weight profile summing strictly to 100%.</dd>
              </div>
            </dl>
            <p className="mine-muted-note">
              Every active range with weight above 0% must receive at least 0.01
              SOL per round.
            </p>
          </div>
        </Dialog>
      )}

      {rulesOpen && (
        <Dialog
          title="Mining rules"
          className="mine-dialog"
          onClose={() => setRulesOpen(false)}
        >
          <div className="wrx-info-dialog">
            {(() => {
              const reg = classifyVolatilityRegime(
                activeInnerBps,
                activeOuterBps,
              );
              return (
                <dl className="wrx-info-dl">
                  <div>
                    <dt>Volatility Regime</dt>
                    <dd>
                      <strong>{reg.label}</strong> ({reg.boundsText})
                    </dd>
                  </div>
                  <div>
                    <dt>Dynamic Tiers</dt>
                    <dd>
                      Calm ±0.04/0.15% · Std ±0.05/0.20% · Elev ±0.08/0.30% ·
                      High ±0.12/0.45%
                    </dd>
                  </div>
                  <div>
                    <dt>Cadence</dt>
                    <dd>
                      10-minute UTC rounds (8m Entry · 30s Reveal · Settle)
                    </dd>
                  </div>
                  <div>
                    <dt>Exact hit</dt>
                    <dd>Retains 99.5% SOL + full WENSAT &amp; BTC weight</dd>
                  </div>
                  <div>
                    <dt>Incorrect range</dt>
                    <dd>
                      Adjacent near-miss keeps pro-rata credit; miss retains 90%
                      SOL
                    </dd>
                  </div>
                  <div>
                    <dt>Reward weight</dt>
                    <dd>Proportional to stake and range accuracy</dd>
                  </div>
                  <div>
                    <dt>Minimum entry</dt>
                    <dd>0.01 SOL per active range</dd>
                  </div>
                  <div>
                    <dt>LP</dt>
                    <dd>Protocol-owned SOL / WENSAT liquidity pool</dd>
                  </div>
                </dl>
              );
            })()}
            <p>
              Each 10-minute round settles the BTC/USD price move into five
              ranges (A–E). Range boundaries automatically adapt across
              volatility regimes before every round opens.
            </p>
            <p>
              Full round WENSAT issuance scales linearly up to the 5 SOL round
              pool gate. Claim SOL returns, WENSAT emissions, and BTC rewards
              anytime after settlement.
            </p>
            <a
              className="mine-link-btn"
              href="https://docs.wen.network/mining"
              target="_blank"
              rel="noreferrer"
            >
              Read full mining documentation ↗
            </a>
          </div>
        </Dialog>
      )}

      {saveStratOpen && (
        <Dialog
          title="Save allocation"
          className="mine-dialog"
          onClose={() => setSaveStratOpen(false)}
        >
          <div className="mine-modal-form">
            <div className="mine-field">
              <label htmlFor="save-strat-name">Strategy name</label>
              <input
                id="save-strat-name"
                className="mine-modal-input"
                maxLength={60}
                value={saveStratName}
                onChange={(e) => setSaveStratName(e.target.value)}
              />
            </div>
            {modalBudget.allocationsLamports && (
              <div className="wrx-review-amounts">
                {modalBudget.allocationsLamports.map((lamports, i) => (
                  <div key={RANGE_LABELS[i]}>
                    <b style={{ color: RANGE_SPECTRUM_COLORS[i] }}>
                      {RANGE_LABELS[i]}
                    </b>
                    <span>{formatSolHuman(lamports.toString())} SOL</span>
                  </div>
                ))}
              </div>
            )}
            <p className="mine-muted-note">
              Saves your 5-range allocation curve to your Strategies library so
              you can replay or simulate it anytime.
            </p>
            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setSaveStratOpen(false)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={busy}
                onClick={() => void handleSaveCurrentStrategy()}
              >
                Save Strategy
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {walletPolicyOpen && (
        <Dialog
          title="Mining Wallet & Policy"
          className="mine-dialog"
          onClose={() => setWalletPolicyOpen(false)}
        >
          <div className="mine-modal-form">
            {currentWallet && (
              <div className="wt-hairline-table">
                <div className="wt-hairline-row">
                  <span>Wallet</span>
                  <span className="f-mono">
                    {shortAddr(currentWallet.publicKey)}
                  </span>
                </div>
                <div className="wt-hairline-row">
                  <span>Balance</span>
                  <span>
                    {formatSolFloat(portfolio?.solBalanceSol ?? 0)} SOL
                  </span>
                </div>
              </div>
            )}

            {wallets.length > 1 && (
              <div className="mine-field">
                <label htmlFor="mine-attached-wallet-sel">
                  Active Mining Wallet
                </label>
                <select
                  id="mine-attached-wallet-sel"
                  className="mine-modal-input"
                  value={selectedWalletId}
                  onChange={(e) => setSelectedWalletId(e.target.value)}
                >
                  {wallets.map((w) => (
                    <option key={w.id} value={w.id}>
                      {shortAddr(w.publicKey)}
                    </option>
                  ))}
                </select>
              </div>
            )}

            <div className="mine-automate-grid">
              <div className="mine-field">
                <label htmlFor="pol-round-cap">Max SOL Per Round</label>
                <input
                  id="pol-round-cap"
                  className="mine-modal-input"
                  value={policyMaxRoundSol}
                  onChange={(e) => setPolicyMaxRoundSol(e.target.value)}
                />
              </div>
              <div className="mine-field">
                <label htmlFor="pol-daily-cap">Max Daily Mining SOL</label>
                <input
                  id="pol-daily-cap"
                  className="mine-modal-input"
                  value={policyMaxDailySol}
                  onChange={(e) => setPolicyMaxDailySol(e.target.value)}
                />
              </div>
            </div>

            <label className="mine-toggle-row">
              <input
                type="checkbox"
                checked={policyAutoClaim}
                onChange={(e) => setPolicyAutoClaim(e.target.checked)}
              />
              <span>Auto-claim settled rewards (auto-reveal is always on)</span>
            </label>
            <label className="mine-toggle-row">
              <input
                type="checkbox"
                checked={policyAutoStakeWensat}
                onChange={(e) => setPolicyAutoStakeWensat(e.target.checked)}
              />
              <span>
                Auto-stake newly claimed WENSAT (&ge; 1 WENSAT; unstake stays
                manual-only)
              </span>
            </label>
            <label className="mine-toggle-row">
              <input
                type="checkbox"
                checked={policyAllowFallbackCrank}
                onChange={(e) => setPolicyAllowFallbackCrank(e.target.checked)}
              />
              <span>
                Backup round settlement (if stalled &gt;3m, max 0.005 SOL/day)
              </span>
            </label>
            <label className="mine-toggle-row">
              <input
                type="checkbox"
                checked={policyAllowMainnet}
                onChange={(e) => setPolicyAllowMainnet(e.target.checked)}
              />
              <span>Enable Mainnet mining</span>
            </label>

            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => {
                  setWalletPolicyOpen(false);
                  navigate("wallets/accounts");
                }}
              >
                Manage Wallets
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={busy || !selectedWalletId}
                onClick={() => void savePolicy()}
              >
                Save Policy
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {automationModalOpen && (
        <Dialog
          title="Mining Tasks & Automation"
          className="mine-dialog"
          onClose={() => setAutomationModalOpen(false)}
        >
          <div className="mine-modal-form">
            <div className="wt-hairline-table">
              <div className="wt-hairline-row">
                <span>Background Automation</span>
                <strong>
                  {selfKeeper?.running ? "Running" : "Standby"}
                  {(selfKeeper?.sweptWallets ?? 0) > 1
                    ? ` · ${selfKeeper?.sweptWallets} wallets`
                    : ""}
                </strong>
              </div>
              <div className="wt-hairline-row">
                <span>Pending Reveal / Claims</span>
                <span>
                  {selfKeeper?.activeRoundCommits ?? 0} reveals ·{" "}
                  {selfKeeper?.pendingClaimsCount ?? 0} claims
                </span>
              </div>
              <div className="wt-hairline-row">
                <span>Next Auto-Reveal</span>
                <span>
                  {revealUntilStr
                    ? `Until ${revealUntilStr} (Keep machine awake)`
                    : "No open reveal"}
                </span>
              </div>
              <div className="wt-hairline-row">
                <span>Protocol Config</span>
                <span>
                  v{manifest?.sequence ?? selfKeeper?.manifestSequence ?? 0} ·{" "}
                  {manifest?.status || selfKeeper?.manifestStatus || "ready"}
                </span>
              </div>
              <div className="wt-hairline-row">
                <span>Last Run</span>
                <span>{selfKeeper?.lastSweepSummary || "—"}</span>
              </div>
            </div>

            <div className="mine-tasks-drawer-head">
              <strong>
                Scheduled Mining Tasks ({activeMiningTaskCount}/
                {miningTasks.length} active)
              </strong>
              <div className="mine-task-actions">
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => {
                    setAutomationModalOpen(false);
                    openAutomateDialog();
                  }}
                >
                  + New Task
                </button>
                <button
                  type="button"
                  className="icon-btn"
                  aria-label="Open Tasks workspace"
                  title="Open Tasks"
                  onClick={() => {
                    setAutomationModalOpen(false);
                    navigate("tasks");
                  }}
                >
                  <ArrowUpRight size={14} aria-hidden="true" />
                </button>
              </div>
            </div>

            {miningTasks.length === 0 ? (
              <p className="mine-muted-note">
                No scheduled mining tasks yet. Create one from your active
                curve.
              </p>
            ) : (
              <div className="wt-hairline-table">
                {miningTasks.map((tk) => (
                  <div key={tk.id} className="wt-hairline-row mine-task-row">
                    <div className="mine-task-meta">
                      <span className="mine-task-title">{tk.name}</span>
                      <span className="mine-muted-note">
                        {humanizeExecMode(tk.execMode)} ·{" "}
                        {humanizeScheduleKind(tk.scheduleKind)} · {tk.runCount}{" "}
                        runs
                      </span>
                    </div>
                    <div className="mine-task-actions">
                      <span className={`wt-pill ${statusPillTone(tk.status)}`}>
                        {tk.status}
                      </span>
                      <button
                        type="button"
                        className="icon-btn"
                        aria-label={
                          tk.status === "active"
                            ? `Pause task ${tk.name}`
                            : `Activate task ${tk.name}`
                        }
                        title={tk.status === "active" ? "Pause" : "Activate"}
                        disabled={busy}
                        onClick={() => void handleToggleMiningTask(tk)}
                      >
                        {tk.status === "active" ? (
                          <Pause size={13} aria-hidden="true" />
                        ) : (
                          <Play size={13} aria-hidden="true" />
                        )}
                      </button>
                      <button
                        type="button"
                        className="icon-btn"
                        aria-label={`Run task ${tk.name}`}
                        title="Run once"
                        disabled={busy}
                        onClick={() => void handleRunMiningTask(tk)}
                      >
                        <Zap size={13} aria-hidden="true" />
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}

            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy || !selectedWalletId}
                onClick={() => {
                  setSaltBackupMode("export");
                  setSaltBackupPass("");
                  setSaltBackupJson("");
                  setSaltBackupNotice("");
                  setAutomationModalOpen(false);
                  setSaltBackupOpen(true);
                }}
              >
                Reveal Backup
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => void handleSyncManifest()}
              >
                Check Updates
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={busy}
                onClick={() => void handleTriggerSweep()}
              >
                Run Now
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {saltBackupOpen && (
        <Dialog
          title="Encrypted Reveal Backup"
          className="mine-dialog"
          onClose={() => setSaltBackupOpen(false)}
        >
          <div className="mine-modal-form">
            <div className="wrx-proto-toggle wrx-assets-tabs" role="group">
              <button
                type="button"
                aria-pressed={saltBackupMode === "export"}
                onClick={() => {
                  setSaltBackupMode("export");
                  setSaltBackupNotice("");
                }}
              >
                Export
              </button>
              <button
                type="button"
                aria-pressed={saltBackupMode === "import"}
                onClick={() => {
                  setSaltBackupMode("import");
                  setSaltBackupNotice("");
                }}
              >
                Import
              </button>
            </div>
            <div className="mine-field">
              <label htmlFor="mine-salt-pass">
                Backup Passphrase (8+ chars)
              </label>
              <input
                id="mine-salt-pass"
                type="password"
                className="mine-modal-input"
                value={saltBackupPass}
                onChange={(e) => setSaltBackupPass(e.target.value)}
                autoComplete="new-password"
              />
            </div>
            <div className="mine-field">
              <label htmlFor="mine-salt-json">
                {saltBackupMode === "export"
                  ? "Encrypted Backup JSON"
                  : "Paste Backup JSON"}
              </label>
              <textarea
                id="mine-salt-json"
                className="mine-modal-input wrx-strat-import-area"
                rows={4}
                readOnly={saltBackupMode === "export"}
                value={saltBackupJson}
                onChange={(e) => setSaltBackupJson(e.target.value)}
              />
            </div>
            {saltBackupNotice && (
              <p role="status" className="mine-muted-note">
                {saltBackupNotice}
              </p>
            )}
            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setSaltBackupOpen(false)}
              >
                Close
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={
                  busy || saltBackupPass.length < 8 || !selectedWalletId
                }
                onClick={() => {
                  if (saltBackupMode === "export") {
                    const runExport = async (stepUp?: string) => {
                      setBusy(true);
                      setSaltBackupNotice("");
                      try {
                        const res = await exportMiningSaltBackup(
                          core,
                          {
                            walletId: selectedWalletId,
                            cluster,
                            passphrase: saltBackupPass,
                          },
                          stepUp,
                        );
                        const pretty = JSON.stringify(res.bundle, null, 2);
                        setSaltBackupJson(pretty);
                        setSaltBackupNotice(
                          `Exported ${res.bundle.entryCount} encrypted reveal entries.`,
                        );
                        setStepUpPending(null);
                        setStepUpPassword("");
                        setStepUpPasswordConfirm("");
                      } catch (err) {
                        if (
                          !maybeHandleStepUp(
                            err,
                            "execute",
                            runExport,
                            stepUp,
                            selectedWalletId,
                          )
                        ) {
                          setSaltBackupNotice(
                            err instanceof Error
                              ? err.message
                              : "Export failed",
                          );
                        }
                      } finally {
                        setBusy(false);
                      }
                    };
                    void runExport();
                  } else {
                    void (async () => {
                      setBusy(true);
                      setSaltBackupNotice("");
                      try {
                        const parsed = JSON.parse(saltBackupJson);
                        const res = await importMiningSaltBackup(core, {
                          walletId: selectedWalletId,
                          cluster,
                          passphrase: saltBackupPass,
                          bundle: parsed,
                        });
                        setSaltBackupNotice(
                          `Restored ${res.imported} entries (${res.skipped} already present).`,
                        );
                        void loadState();
                      } catch (err) {
                        setSaltBackupNotice(
                          err instanceof Error ? err.message : "Import failed",
                        );
                      } finally {
                        setBusy(false);
                      }
                    })();
                  }
                }}
              >
                {saltBackupMode === "export" ? "Export" : "Import"}
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {automateOpen && (
        <Dialog
          title="New Mining Task"
          className="mine-dialog"
          onClose={() => setAutomateOpen(false)}
        >
          <div className="mine-modal-form">
            <div className="mine-field">
              <label htmlFor="mine-auto-name">Task Name</label>
              <input
                id="mine-auto-name"
                className="mine-modal-input"
                value={autoName}
                onChange={(e) => setAutoName(e.target.value)}
              />
            </div>
            <div className="mine-automate-grid">
              <div className="mine-field">
                <label htmlFor="mine-auto-mode">Engine Mode</label>
                <select
                  id="mine-auto-mode"
                  className="mine-modal-input"
                  value={autoExecMode}
                  onChange={(e) => setAutoExecMode(e.target.value as ExecMode)}
                >
                  <option value="standalone">Standalone (No AI)</option>
                  <option value="hybrid">Hybrid (Algo + AI Check)</option>
                  <option value="ai">AI Strategist</option>
                </select>
              </div>
              <div className="mine-field">
                <label htmlFor="mine-auto-approval">Approval</label>
                <select
                  id="mine-auto-approval"
                  className="mine-modal-input"
                  value={autoApproval}
                  onChange={(e) =>
                    setAutoApproval(e.target.value as ApprovalPolicy)
                  }
                >
                  <option value="semi_auto">Semi-Auto</option>
                  <option value="manual">Manual</option>
                  <option value="auto">Autonomous</option>
                </select>
              </div>
              <div className="mine-field">
                <label htmlFor="mine-auto-schedule">Trigger</label>
                <select
                  id="mine-auto-schedule"
                  className="mine-modal-input"
                  value={autoSchedule}
                  onChange={(e) =>
                    setAutoSchedule(e.target.value as ScheduleKind)
                  }
                >
                  <option value="interval">Interval</option>
                  <option value="continuous">Continuous + Event</option>
                  <option value="event">Round Event</option>
                </select>
              </div>
              {autoSchedule === "interval" ? (
                <div className="mine-field">
                  <label htmlFor="mine-auto-interval">Interval (sec)</label>
                  <input
                    id="mine-auto-interval"
                    type="number"
                    min={15}
                    className="mine-modal-input"
                    value={autoIntervalSec}
                    onChange={(e) => setAutoIntervalSec(e.target.value)}
                  />
                </div>
              ) : (
                <div className="mine-field">
                  <label htmlFor="mine-auto-event">Round Trigger</label>
                  <select
                    id="mine-auto-event"
                    className="mine-modal-input"
                    value={autoEventFilter}
                    onChange={(e) => setAutoEventFilter(e.target.value)}
                  >
                    <option value="mining.round.opened">New round opens</option>
                    <option value="mining.round.settled">Round settles</option>
                  </select>
                </div>
              )}
            </div>
            <div className="mine-muted-note">
              Wallet:{" "}
              {currentWallet
                ? shortAddr(currentWallet.publicKey)
                : "Default mining"}{" "}
              · {presets.find((p) => p.id === presetId)?.name ?? "Custom"} (
              {amountStr} SOL)
            </div>
            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setAutomateOpen(false)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={busy}
                onClick={() => void submitAutomateTask()}
              >
                Create &amp; Activate
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {stepUpPending && (
        <Dialog
          title={
            stepUpPending.mode === "password_setup"
              ? "Set Owner Password"
              : "Confirm with Password"
          }
          className="mine-dialog"
          onClose={() => {
            setStepUpPending(null);
            setStepUpError("");
          }}
        >
          <form
            className="mine-modal-form"
            onSubmit={(e) => {
              e.preventDefault();
              void submitStepUp();
            }}
          >
            {stepUpPending.bindingDigest && (
              <div className="mine-field">
                <span>Verification ID</span>
                <code className="mine-mono">
                  {stepUpPending.bindingDigest.slice(0, 12)}…
                </code>
              </div>
            )}
            {stepUpError && (
              <div className="wt-notice-err" role="alert">
                {stepUpError}
              </div>
            )}
            <div className="mine-field">
              <label htmlFor="mine-stepup-pass">Owner Password</label>
              <input
                id="mine-stepup-pass"
                type="password"
                minLength={6}
                autoFocus
                autoComplete={
                  stepUpPending.mode === "password_setup"
                    ? "new-password"
                    : "current-password"
                }
                className="mine-modal-input"
                value={stepUpPassword}
                onChange={(e) => {
                  setStepUpPassword(e.target.value);
                  if (stepUpError) setStepUpError("");
                }}
              />
            </div>
            {stepUpPending.mode === "password_setup" && (
              <div className="mine-field">
                <label htmlFor="mine-stepup-pass-confirm">
                  Confirm Password
                </label>
                <input
                  id="mine-stepup-pass-confirm"
                  type="password"
                  minLength={6}
                  autoComplete="new-password"
                  className="mine-modal-input"
                  value={stepUpPasswordConfirm}
                  onChange={(e) => {
                    setStepUpPasswordConfirm(e.target.value);
                    if (stepUpError) setStepUpError("");
                  }}
                />
              </div>
            )}
            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => {
                  setStepUpPending(null);
                  setStepUpError("");
                }}
              >
                Cancel
              </button>
              {passkeyEnabled && stepUpPending.mode === "step_up" && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() => void submitStepUpPasskey()}
                >
                  {t("Confirm with Passkey")}
                </button>
              )}
              <button
                type="submit"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={busy}
              >
                Verify &amp; Execute
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </section>
  );
}
