import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { CoreError } from "../core";
import { Dialog } from "../components/shared";
import { ShellFooterVersion } from "../components/ShellFooterVersion";
import { StatusDotRail, type StatusDotItem } from "../components/StatusDotRail";
import {
  isVaultLockedError,
  listServiceQuotas,
  listWallets,
  requestPasskeyStepUpToken,
  setLocalOwnerPassword,
  type ServiceQuotaRule,
  type VaultLockStatus,
} from "../wallets";
import { VaultUnlockModal } from "../components/wallets/VaultUnlockModal";
import {
  ArrowUpRight,
  Bell,
  Check,
  ChevronDown,
  Clock3,
  ExternalLink,
  Monitor,
  Pause,
  Play,
  Plus,
  RefreshCw,
  SlidersHorizontal,
  Square,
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
  activateMining,
  closeMiningSession,
  createMiningSession,
  deactivateMining,
  DEFAULT_PRESETS,
  deleteMiningStrategy,
  depositMiningSession,
  exportMiningSaltBackup,
  fetchFcodStakingState,
  fetchMiningCandles,
  fetchMiningLeaderboard,
  fetchMiningLifecycle,
  fetchMiningManifest,
  fetchMiningOracleStatus,
  fetchMiningPortfolio,
  fetchMiningProtocolStats,
  fetchMiningStaking,
  fetchMiningStatus,
  fetchMiningStopPreflight,
  fetchMiningWalletLedger,
  fetchSelfKeeperStatus,
  filterRoleMiningWallets,
  importMiningSaltBackup,
  reconcileMiningForStop,
  requestMiningStepUpToken,
  resumeMining,
  saveMiningStrategy,
  stopMiningSession,
  submitFcodStakeDeposit,
  submitFcodStakeRedeem,
  submitMiningActivateStake,
  submitMiningClaim,
  submitMiningClaimAll,
  submitMiningClaimStaking,
  submitMiningCloseNonce,
  submitMiningCommit,
  submitMiningReclaimLp,
  submitMiningReveal,
  submitMiningStake,
  submitMiningUnstake,
  syncMiningManifest,
  triggerSelfKeeperSweep,
  updateMiningPolicy,
  upsertMiningJournalNote,
  type CandleBar,
  type ClaimableRoundItem,
  type FcodStakingState,
  type LeaderboardResponse,
  type ManifestStatus,
  type OracleClusterStatus,
  type MiningLifecycleStatus,
  type MiningPriceTick,
  type MiningStatus,
  type PortfolioResponse,
  type ProtocolStats,
  type ReconcileStopResult,
  type SavedStrategy,
  type SelfKeeperStatus,
  type StakingOverviewResponse,
  type StopPreflightStatus,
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
  formatBtcFloat,
  formatSatFloat,
  formatSolChip,
  formatSolFloat,
  formatSolHuman,
  solToLamportsBig,
} from "./mine/mine-format";
import { MineComposer, type ComposerTab } from "./mine/MineComposer";
import { MineDepthRail } from "./mine/MineDepthRail";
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
import {
  DEFAULT_MINE_DISPLAY_PREFS,
  loadMineDisplayPrefs,
  saveMineDisplayPrefs,
  type CornerStylePref,
  type FontScalePref,
  type LayoutPresetPref,
  type MineDisplayPrefs,
} from "./mine/mine-preferences";
import {
  ActionGlyph,
  formatAlertAge,
  loadAlertHistory,
  playTradingSound,
  resolveAlertVisualMeta,
  saveAlertHistory,
  ThemedTooltipLayer,
  type AlertCategory,
  type AlertHistoryEntry,
  type SoundMode,
  type TradingSoundKind,
} from "./mine/mine-trading-ux";
import {
  extractPipelineFromHash,
  type StrategyPipelineSpec,
} from "./mine/mine-strategy-pipeline";
import "../vendor/wen-mining/wen-retail-scoped.css";
import "./MineWorkspace.css";

const MineAssetsPage = lazy(() =>
  import("./mine/MineAssetsPage").then((m) => ({ default: m.MineAssetsPage })),
);
const MinePortfolioPage = lazy(() =>
  import("./mine/MinePortfolioPage").then((m) => ({
    default: m.MinePortfolioPage,
  })),
);
const MineStakePage = lazy(() =>
  import("./mine/MineStakePage").then((m) => ({ default: m.MineStakePage })),
);
const MineStrategiesPage = lazy(() =>
  import("./mine/MineStrategiesPage").then((m) => ({
    default: m.MineStrategiesPage,
  })),
);

type ClusterChoice = "devnet" | "mainnet-beta";
type MineSubRoute = "mine" | "assets" | "strategies" | "portfolio" | "stake";

interface MineReceipt {
  id: number;
  status: "ok" | "warn" | "error";
  title: string;
  detail?: string;
  txSignature?: string;
  showActivity?: boolean;
  roundSlot?: number;
  category?: AlertCategory;
  sound?: TradingSoundKind;
}

interface MineToastItem {
  id: number;
  tone: "success" | "warn" | "error" | "info";
  title: string;
  detail?: string;
  txSignature?: string;
  roundSlot?: number;
  actionLabel?: string;
  onAction?: () => void;
  durationMs: number;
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
    low.includes("timeout") ||
    low.includes("quote_unknown") ||
    low.includes("recovery_window_exceeded") ||
    low.includes("recovery window") ||
    low.includes("no claimable btc")
  ) {
    return "warn";
  }
  return "error";
}

function formatMineActionError(raw: string): string {
  const msg = String(raw || "").trim();
  if (/QUOTE_UNKNOWN|Unknown quote/i.test(msg)) {
    return "Quote expired — click again to refresh.";
  }
  if (
    /RECOVERY_WINDOW_EXCEEDED|History outside bounded recovery window/i.test(
      msg,
    )
  ) {
    return "Saved action is past the recovery window — refresh and try Recover again.";
  }
  if (/No claimable BTC/i.test(msg)) {
    return "BTC payout already settled — refreshed.";
  }
  return msg;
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
    if (!parsed || typeof parsed !== "object") return {};
    const out = { ...parsed } as {
      composerTab?: ComposerTab;
      recordsTab?: RecordsTab | string;
      mobileView?: "mine" | "chart" | "activity";
    };
    if (out.recordsTab === "claims") {
      out.recordsTab = "active";
    }
    return out as {
      composerTab?: ComposerTab;
      recordsTab?: RecordsTab;
      mobileView?: "mine" | "chart" | "activity";
    };
  } catch {
    return {};
  }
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
  const { core, streamClient, navigate, tab, openSettingsModal } =
    useWorkspace();
  const [importedPipeline, setImportedPipeline] =
    useState<StrategyPipelineSpec | null>(() =>
      typeof window !== "undefined"
        ? extractPipelineFromHash(window.location.hash)
        : null,
    );
  const [heliusQuota, setHeliusQuota] = useState<ServiceQuotaRule | null>(null);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const checkHashPipeline = () => {
      const parsed = extractPipelineFromHash(window.location.hash);
      if (parsed) {
        setImportedPipeline(parsed);
        if (tab !== "strategies") navigate("mine/strategies");
      }
    };
    checkHashPipeline();
    window.addEventListener("hashchange", checkHashPipeline);
    return () => window.removeEventListener("hashchange", checkHashPipeline);
  }, [navigate, tab]);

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

  const [pulseHitRates, setPulseHitRates] = useState<number[]>([]);
  const seenClaimSlotsRef = useRef<Set<number> | null>(null);
  const warnedClosingSlotRef = useRef<number | null>(null);
  const seenLiveRaceSlotRef = useRef<number | null>(null);
  const seenMaturedStakeRef = useRef<boolean>(false);
  const [leaderboard, setLeaderboard] = useState<LeaderboardResponse | null>(
    null,
  );
  const [lbWindow, setLbWindow] = useState<"24h" | "7d" | "30d" | "all">("24h");
  const [portfolio, setPortfolio] = useState<PortfolioResponse | null>(null);
  const [staking, setStaking] = useState<StakingOverviewResponse | null>(null);
  const [fcodState, setFcodState] = useState<FcodStakingState | null>(null);
  const [activeStakeAsset, setActiveStakeAsset] = useState<"wensat" | "fcod">(
    () => {
      if (typeof window === "undefined") return "wensat";
      const q = window.location.hash.split("?")[1] ?? "";
      return new URLSearchParams(q).get("asset")?.toLowerCase() === "fcod"
        ? "fcod"
        : "wensat";
    },
  );
  useEffect(() => {
    if (typeof window === "undefined") return;
    const syncStakeAssetFromHash = () => {
      const q = window.location.hash.split("?")[1] ?? "";
      setActiveStakeAsset(
        new URLSearchParams(q).get("asset")?.toLowerCase() === "fcod"
          ? "fcod"
          : "wensat",
      );
    };
    window.addEventListener("hashchange", syncStakeAssetFromHash);
    return () =>
      window.removeEventListener("hashchange", syncStakeAssetFromHash);
  }, []);
  const [syncingArchive, setSyncingArchive] = useState(false);
  const [savedStrategies, setSavedStrategies] = useState<SavedStrategy[]>([]);

  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [selectedWalletId, setSelectedWalletId] = useState("");
  const currentWallet = useMemo(
    () => wallets.find((w) => w.id === selectedWalletId) ?? null,
    [wallets, selectedWalletId],
  );
  const walletOwner = currentWallet?.publicKey ?? null;
  const walletOwnerRef = useRef<string | null>(walletOwner);
  walletOwnerRef.current = walletOwner;

  const [walletMenuOpen, setWalletMenuOpen] = useState(false);
  const walletMenuRef = useRef<HTMLDivElement>(null);

  const [displayPrefs, setDisplayPrefs] = useState<MineDisplayPrefs>(() =>
    loadMineDisplayPrefs(null),
  );
  const displayPrefsRef = useRef<MineDisplayPrefs>(displayPrefs);
  displayPrefsRef.current = displayPrefs;
  const [displayOpen, setDisplayOpen] = useState(false);
  const displayMenuRef = useRef<HTMLDivElement>(null);

  const [alertsOpen, setAlertsOpen] = useState(false);
  const [alertsFilter, setAlertsFilter] = useState<"all" | AlertCategory>(
    "all",
  );
  const alertsMenuRef = useRef<HTMLDivElement>(null);
  const [alertHistory, setAlertHistory] = useState<AlertHistoryEntry[]>(() =>
    loadAlertHistory(null),
  );
  const unreadAlertCount = useMemo(
    () => alertHistory.filter((item) => !item.read).length,
    [alertHistory],
  );

  // Sync per-wallet display prefs & alert history on wallet change
  useEffect(() => {
    setDisplayPrefs(loadMineDisplayPrefs(walletOwner));
    setAlertHistory(loadAlertHistory(walletOwner));
  }, [walletOwner]);

  const updateDisplayPrefs = useCallback((patch: Partial<MineDisplayPrefs>) => {
    const next = saveMineDisplayPrefs(walletOwnerRef.current, patch);
    setDisplayPrefs(next);
  }, []);

  // Mark alerts read when opening the Alerts popover
  useEffect(() => {
    if (!alertsOpen) return;
    setAlertHistory((prev) => {
      if (!prev.some((x) => !x.read)) return prev;
      const next = prev.map((x) => (x.read ? x : { ...x, read: true }));
      saveAlertHistory(walletOwnerRef.current, next);
      return next;
    });
  }, [alertsOpen]);

  const [toastStack, setToastStack] = useState<MineToastItem[]>([]);
  const toastSeqRef = useRef(0);
  const toastTimersRef = useRef<Map<number, number>>(new Map());

  const dismissToast = useCallback((id: number) => {
    const timer = toastTimersRef.current.get(id);
    if (timer !== undefined) {
      window.clearTimeout(timer);
      toastTimersRef.current.delete(id);
    }
    setToastStack((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const scheduleToastDismiss = useCallback((id: number, ms: number) => {
    const existing = toastTimersRef.current.get(id);
    if (existing !== undefined) window.clearTimeout(existing);
    const timer = window.setTimeout(() => {
      toastTimersRef.current.delete(id);
      setToastStack((prev) => prev.filter((item) => item.id !== id));
    }, ms);
    toastTimersRef.current.set(id, timer);
  }, []);

  const pauseToast = useCallback((id: number) => {
    const existing = toastTimersRef.current.get(id);
    if (existing !== undefined) {
      window.clearTimeout(existing);
      toastTimersRef.current.delete(id);
    }
  }, []);

  const resumeToast = useCallback(
    (id: number, durationMs: number) => {
      scheduleToastDismiss(id, Math.min(4500, Math.max(2500, durationMs / 2)));
    },
    [scheduleToastDismiss],
  );

  useEffect(() => {
    const timers = toastTimersRef.current;
    return () => {
      for (const timer of timers.values()) window.clearTimeout(timer);
      timers.clear();
    };
  }, []);

  const pushToast = useCallback(
    (opts: {
      tone: "success" | "warn" | "error" | "info";
      title: string;
      detail?: string;
      txSignature?: string;
      roundSlot?: number;
      actionLabel?: string;
      onAction?: () => void;
      durationMs?: number;
      category?: AlertCategory;
      sound?: TradingSoundKind;
      record?: boolean;
    }) => {
      toastSeqRef.current += 1;
      const id = toastSeqRef.current;
      const durationMs =
        opts.durationMs ??
        (opts.tone === "error" || opts.tone === "warn" ? 12_000 : 8_000);
      const nextItem: MineToastItem = {
        id,
        tone: opts.tone,
        title: opts.title,
        detail: opts.detail,
        txSignature: opts.txSignature,
        roundSlot: opts.roundSlot,
        actionLabel: opts.actionLabel,
        onAction: opts.onAction,
        durationMs,
      };
      setToastStack((prev) => [...prev.slice(-3), nextItem]);
      scheduleToastDismiss(id, durationMs);
      if (opts.sound) {
        playTradingSound(opts.sound, displayPrefsRef.current.soundMode);
      }
      if (opts.record !== false) {
        const entry: AlertHistoryEntry = {
          id: `al-${Date.now()}-${id}`,
          at: Date.now(),
          category: opts.category ?? "alert",
          tone: opts.tone,
          title: opts.title,
          detail: opts.detail,
          txSig: opts.txSignature ?? null,
          roundSlot:
            typeof opts.roundSlot === "number" && opts.roundSlot > 0
              ? String(opts.roundSlot)
              : null,
          read: false,
        };
        setAlertHistory((prev) => {
          const next = [entry, ...prev].slice(0, 40);
          saveAlertHistory(walletOwnerRef.current, next);
          return next;
        });
      }
    },
    [scheduleToastDismiss],
  );

  const [composerTab, setComposerTab] = useState<ComposerTab>(
    () => initialUi.composerTab ?? "mine",
  );
  const [recordsTab, setRecordsTab] = useState<RecordsTab>(
    () => initialUi.recordsTab ?? "active",
  );
  const [mobileView, setMobileView] = useState<"mine" | "chart" | "activity">(
    () => initialUi.mobileView ?? "mine",
  );
  const [highlightedSlot, setHighlightedSlot] = useState<number | null>(null);
  const highlightTimerRef = useRef<number | null>(null);
  const highlightSlotTemporarily = useCallback((slot: number) => {
    setHighlightedSlot(slot);
    if (highlightTimerRef.current !== null) {
      window.clearTimeout(highlightTimerRef.current);
    }
    highlightTimerRef.current = window.setTimeout(() => {
      setHighlightedSlot(null);
      highlightTimerRef.current = null;
    }, 2600);
  }, []);
  useEffect(() => {
    return () => {
      if (highlightTimerRef.current !== null) {
        window.clearTimeout(highlightTimerRef.current);
      }
    };
  }, []);

  const [recordsResetSeq, setRecordsResetSeq] = useState(0);
  const [draggingSplit, setDraggingSplit] = useState(false);
  const chartPaneHostRef = useRef<HTMLDivElement>(null);

  const emitReceipt = useCallback(
    (r: Omit<MineReceipt, "id">) => {
      const tone: MineToastItem["tone"] =
        r.status === "ok" ? "success" : r.status === "warn" ? "warn" : "error";
      const lowTitle = r.title.toLowerCase();
      const inferredCategory: AlertCategory =
        r.category ??
        (lowTitle.includes("claim") ||
        lowTitle.includes("rent") ||
        lowTitle.includes("stake")
          ? "claim"
          : lowTitle.includes("enter") ||
              lowTitle.includes("schedul") ||
              lowTitle.includes("session") ||
              lowTitle.includes("pipeline")
            ? "fill"
            : "alert");
      const inferredSound: TradingSoundKind =
        r.sound ??
        (r.status === "error" || r.status === "warn"
          ? "error"
          : lowTitle.includes("claim")
            ? "win"
            : lowTitle.includes("sweep") || lowTitle.includes("rent")
              ? "sweep"
              : "fill");
      pushToast({
        tone,
        title: r.title,
        detail: r.detail,
        txSignature: r.txSignature,
        roundSlot: r.roundSlot,
        category: inferredCategory,
        sound: inferredSound,
        durationMs: r.status === "ok" ? 9_000 : 13_000,
        actionLabel: r.showActivity ? "Activity →" : undefined,
        onAction: r.showActivity
          ? () => {
              navigate("mine");
              setRecordsTab("active");
              setMobileView("activity");
            }
          : undefined,
      });
    },
    [navigate, pushToast],
  );

  useEffect(() => {
    if (!walletMenuOpen && !displayOpen && !alertsOpen) return;
    function onPointerDown(e: MouseEvent) {
      const node = e.target as Node;
      if (
        walletMenuOpen &&
        walletMenuRef.current &&
        !walletMenuRef.current.contains(node)
      ) {
        setWalletMenuOpen(false);
      }
      if (
        displayOpen &&
        displayMenuRef.current &&
        !displayMenuRef.current.contains(node)
      ) {
        setDisplayOpen(false);
      }
      if (
        alertsOpen &&
        alertsMenuRef.current &&
        !alertsMenuRef.current.contains(node)
      ) {
        setAlertsOpen(false);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setWalletMenuOpen(false);
        setDisplayOpen(false);
        setAlertsOpen(false);
      }
    }
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [walletMenuOpen, displayOpen, alertsOpen]);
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

  // Clear toasts & reset watcher baselines on explicit wallet switch
  const prevWalletIdRef = useRef<string>("");
  useEffect(() => {
    if (
      prevWalletIdRef.current &&
      selectedWalletId &&
      prevWalletIdRef.current !== selectedWalletId
    ) {
      setToastStack([]);
      seenClaimSlotsRef.current = null;
      seenMaturedStakeRef.current = false;
    }
    prevWalletIdRef.current = selectedWalletId;
  }, [selectedWalletId]);

  const handleComposerTabChange = useCallback((next: ComposerTab) => {
    setComposerTab(next);
    if (next === "mine") {
      setInspectedMarketRound(null);
      setRecordsResetSeq((n) => n + 1);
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
  const [manifest, setManifest] = useState<ManifestStatus | null>(null);
  const [oracleModalOpen, setOracleModalOpen] = useState(false);
  const [oracleStatus, setOracleStatus] = useState<OracleClusterStatus | null>(
    null,
  );
  const [oracleLoading, setOracleLoading] = useState(false);
  const [oracleError, setOracleError] = useState("");
  const [selfKeeper, setSelfKeeper] = useState<SelfKeeperStatus | null>(null);
  const [lifecycle, setLifecycle] = useState<MiningLifecycleStatus | null>(
    null,
  );
  const [stopModalOpen, setStopModalOpen] = useState(false);
  const [stopPreflight, setStopPreflight] =
    useState<StopPreflightStatus | null>(null);
  const [stopIncludeStaking, setStopIncludeStaking] = useState(false);
  const [stopAckForfeit, setStopAckForfeit] = useState(false);
  const [stopReconcileResult, setStopReconcileResult] =
    useState<ReconcileStopResult | null>(null);
  const [stopError, setStopError] = useState("");
  const [claimProgress, setClaimProgress] = useState<{
    current: number;
    total: number;
  } | null>(null);
  const [stakeUncertain, setStakeUncertain] = useState(false);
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
  const [autoStrategyId, setAutoStrategyId] = useState<string | null>(null);
  const [autoBucketsBps, setAutoBucketsBps] = useState<number[] | null>(null);
  const [autoExecMode, setAutoExecMode] = useState<ExecMode>("hybrid");
  const [autoApproval, setAutoApproval] = useState<ApprovalPolicy>("semi_auto");
  const [autoSchedule, setAutoSchedule] = useState<ScheduleKind>("interval");
  const [autoIntervalSec, setAutoIntervalSec] = useState("300");
  const [autoEventFilter, setAutoEventFilter] = useState("mining.round.opened");

  const [passkeyEnabled, setPasskeyEnabled] = useState(false);
  const [stepUpPending, setStepUpPending] = useState<{
    action:
      | "policy"
      | "execute"
      | "mining-session"
      | "mining-claim-all"
      | "wallet"
      | "task-activate";
    mode: "step_up" | "password_setup";
    bindingDigest?: string;
    targetId?: string;
    retry: (token?: string) => Promise<void>;
  } | null>(null);
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpPasswordConfirm, setStepUpPasswordConfirm] = useState("");
  const [stepUpError, setStepUpError] = useState("");
  const [vaultUnlockPending, setVaultUnlockPending] = useState<{
    open: boolean;
    status: VaultLockStatus | null;
    retry: (() => Promise<void>) | null;
  }>({ open: false, status: null, retry: null });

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

  const hasChooseOffset =
    scheduleDraft.scheduleMode === "choose" &&
    selectedSlotOffsets.some((o) => o > 0);
  const isScheduledOrMulti =
    roundsCount > 1 || scheduleDraft.startMode !== "now" || hasChooseOffset;
  const effectiveEntrySlot = useMemo(() => {
    const cur = status?.round?.roundSlot ?? 0;
    if (cur <= 0) return 0;
    const { phase: livePhase, phaseSec } = resolveRoundPhaseCountdown(
      status?.round?.phase,
      countdownSec,
    );
    const pastCutoff = livePhase !== "COMMIT";
    const rolledLead =
      isScheduledOrMulti && livePhase === "COMMIT" && phaseSec <= 30;
    return pastCutoff || rolledLead ? cur + 1 : cur;
  }, [
    status?.round?.roundSlot,
    status?.round?.phase,
    countdownSec,
    isScheduledOrMulti,
  ]);

  const plannedSlots = useMemo(() => {
    if (effectiveEntrySlot <= 0) return [];
    const offset =
      scheduleDraft.startMode === "now"
        ? 0
        : scheduleDraft.startMode === "next"
          ? 1
          : 2;
    if (
      scheduleDraft.scheduleMode === "choose" &&
      selectedSlotOffsets.length > 0
    ) {
      return computeScheduledSlots(scheduleDraft, effectiveEntrySlot);
    }
    if (roundsCount <= 1) {
      return offset > 0 ? [effectiveEntrySlot + offset] : [];
    }
    return computeScheduledSlots(scheduleDraft, effectiveEntrySlot);
  }, [
    effectiveEntrySlot,
    scheduleDraft,
    roundsCount,
    selectedSlotOffsets.length,
  ]);

  const selectedWalletIdRef = useRef(selectedWalletId);
  selectedWalletIdRef.current = selectedWalletId;
  const subRouteRef = useRef(subRoute);
  subRouteRef.current = subRoute;
  const portfolioLoadedRef = useRef(false);
  portfolioLoadedRef.current = portfolio !== null;
  const stakingLoadedRef = useRef(false);
  stakingLoadedRef.current = staking !== null;
  const leaderboardLoadedRef = useRef(false);
  leaderboardLoadedRef.current = leaderboard !== null;
  const lastLoadedWalletIdRef = useRef<string | null>(null);
  const dirtyWhileHiddenRef = useRef(false);
  const boundaryZeroTicksRef = useRef<{ slot: number; count: number }>({
    slot: 0,
    count: 0,
  });

  const selectMiningWallet = useCallback((nextId: string) => {
    setWalletMenuOpen(false);
    if (!nextId || nextId === selectedWalletIdRef.current) return;
    setPortfolio(null);
    setStaking(null);
    setFcodState(null);
    setSelectedWalletId(nextId);
  }, []);

  const loadState = useCallback(
    async (
      explicitWalletId?: string,
    ): Promise<{
      portfolio: PortfolioResponse | null;
      walletId: string;
    } | null> => {
      if (core.mode !== "ready") return null;
      setError("");
      const reqWalletId = explicitWalletId ?? selectedWalletIdRef.current;
      const curInterval = candleIntervalRef.current;
      try {
        let st: MiningStatus;
        let walletsRes: Awaited<ReturnType<typeof listWallets>> | null;
        let ps: ProtocolStats | null;
        let cd: Awaited<ReturnType<typeof fetchMiningCandles>> | null;
        let cd10m: Awaited<ReturnType<typeof fetchMiningCandles>> | null;
        let mTasks: UniversalTask[];

        if (reqWalletId) {
          [st, walletsRes, ps, cd, cd10m, mTasks] = await Promise.all([
            fetchMiningStatus(core, cluster, reqWalletId),
            listWallets(core).catch(() => null),
            fetchMiningProtocolStats(core, cluster).catch(() => null),
            fetchMiningCandles(core, curInterval, 300).catch(() => null),
            curInterval === "10m"
              ? Promise.resolve(null)
              : fetchMiningCandles(core, "10m", 144).catch(() => null),
            listUniversalTasks(core, { goal: "mining", limit: 30 }).catch(
              () => [] as UniversalTask[],
            ),
          ]);
        } else {
          [walletsRes, ps, cd, cd10m, mTasks] = await Promise.all([
            listWallets(core).catch(() => null),
            fetchMiningProtocolStats(core, cluster).catch(() => null),
            fetchMiningCandles(core, curInterval, 300).catch(() => null),
            curInterval === "10m"
              ? Promise.resolve(null)
              : fetchMiningCandles(core, "10m", 144).catch(() => null),
            listUniversalTasks(core, { goal: "mining", limit: 30 }).catch(
              () => [] as UniversalTask[],
            ),
          ]);
          const initialMining = filterRoleMiningWallets(
            walletsRes?.wallets ?? [],
            cluster,
          );
          const initialId = initialMining[0]?.id ?? "";
          st = await fetchMiningStatus(core, cluster, initialId);
        }

        const miningWallets = filterRoleMiningWallets(
          walletsRes?.wallets ?? [],
          cluster,
        );
        const activeWalletId =
          reqWalletId && miningWallets.some((w) => w.id === reqWalletId)
            ? reqWalletId
            : (miningWallets[0]?.id ?? "");
        if (reqWalletId && activeWalletId !== reqWalletId) {
          st = await fetchMiningStatus(core, cluster, activeWalletId);
        }
        const hasPasskey = Boolean(walletsRes?.security?.passkeyEnabled);
        setStatus(st);
        setCountdownSec(st.round.remainingSec);
        setWallets(miningWallets);
        setPasskeyEnabled(hasPasskey);
        setMiningTasks(mTasks);
        if (ps) setProtoStats(ps);
        if (cd) {
          if (Array.isArray(cd.candles)) {
            setCandles(cd.candles);
            if (curInterval === "10m") {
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
        if (st.lifecycle) setLifecycle(st.lifecycle);

        const prevWalletId = selectedWalletIdRef.current;
        const walletChanged = activeWalletId !== prevWalletId;
        lastLoadedWalletIdRef.current = activeWalletId;
        selectedWalletIdRef.current = activeWalletId;
        if (walletChanged) {
          setPortfolio(null);
          setStaking(null);
          setFcodState(null);
          setSelectedWalletId(activeWalletId);
        }

        const activeSub = subRouteRef.current;
        const wantPortfolio =
          activeSub === "mine" ||
          activeSub === "portfolio" ||
          walletChanged ||
          !portfolioLoadedRef.current;
        const wantStaking =
          activeSub === "mine" ||
          activeSub === "stake" ||
          walletChanged ||
          !stakingLoadedRef.current;
        const wantLeaderboard =
          activeSub === "mine" ||
          activeSub === "assets" ||
          activeSub === "strategies" ||
          !leaderboardLoadedRef.current;

        const [pf, stk, lb, mf, sk, sq, lc] = await Promise.all([
          wantPortfolio
            ? fetchMiningPortfolio(core, cluster, activeWalletId).catch(
                () => null,
              )
            : Promise.resolve(null),
          wantStaking
            ? fetchMiningStaking(core, cluster, activeWalletId).catch(
                () => null,
              )
            : Promise.resolve(null),
          wantLeaderboard
            ? fetchMiningLeaderboard(core, cluster, "all").catch(() => null)
            : Promise.resolve(null),
          fetchMiningManifest(core).catch(() => null),
          st.lifecycle?.selfKeeper
            ? Promise.resolve(st.lifecycle.selfKeeper)
            : fetchSelfKeeperStatus(core).catch(() => null),
          listServiceQuotas(core).catch(() => null),
          st.lifecycle
            ? Promise.resolve(st.lifecycle)
            : fetchMiningLifecycle(core, cluster, activeWalletId).catch(
                () => null,
              ),
        ]);
        const stillSameWallet = selectedWalletIdRef.current === activeWalletId;
        if (pf && stillSameWallet) setPortfolio(pf);
        if (stk && stillSameWallet) setStaking(stk);
        if (lb) setLeaderboard(lb);
        if (mf) setManifest(mf);
        if (sk) setSelfKeeper(sk);
        if (lc && stillSameWallet) {
          setLifecycle(lc);
        }
        if (sq?.quotas) {
          const hel =
            sq.quotas.find((q) =>
              q.serviceId.toLowerCase().includes("helius"),
            ) ?? null;
          setHeliusQuota(hel);
        }
        return {
          portfolio: stillSameWallet ? pf : null,
          walletId: activeWalletId,
        };
      } catch (err) {
        setError(
          err instanceof Error
            ? err.message
            : t("Failed to load mining status"),
        );
        return null;
      }
    },
    [core, cluster, t],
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

  const prevCandleIntervalRef = useRef<ChartInterval | null>(null);
  useEffect(() => {
    if (core.mode !== "ready") return;
    if (prevCandleIntervalRef.current === null) {
      prevCandleIntervalRef.current = candleInterval;
      return;
    }
    if (prevCandleIntervalRef.current === candleInterval) return;
    prevCandleIntervalRef.current = candleInterval;
    let cancelled = false;
    void fetchMiningCandles(core, candleInterval, 300)
      .then((cd) => {
        if (cancelled || !cd) return;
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
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [core, candleInterval]);

  useEffect(() => {
    if (
      subRoute !== "stake" ||
      activeStakeAsset !== "fcod" ||
      core.mode !== "ready"
    )
      return;
    let cancelled = false;
    let timerId: number | undefined;
    let errStreak = 0;
    const schedule = (ms: number) => {
      if (cancelled) return;
      if (timerId !== undefined) window.clearTimeout(timerId);
      timerId = window.setTimeout(() => {
        void pullFcod();
      }, ms);
    };
    const pullFcod = async () => {
      if (cancelled) return;
      if (
        (typeof document !== "undefined" && document.hidden) ||
        (typeof navigator !== "undefined" && navigator.onLine === false)
      ) {
        schedule(60_000);
        return;
      }
      try {
        const st = await fetchFcodStakingState(core, cluster, selectedWalletId);
        if (!cancelled && selectedWalletIdRef.current === selectedWalletId) {
          setFcodState(st);
          errStreak = 0;
        }
        schedule(60_000);
      } catch {
        errStreak = Math.min(errStreak + 1, 3);
        schedule(Math.min(240_000, 60_000 * Math.pow(2, errStreak - 1)));
      }
    };
    void pullFcod();
    const onOnline = () => {
      errStreak = 0;
      void pullFcod();
    };
    if (typeof window !== "undefined") {
      window.addEventListener("online", onOnline);
    }
    return () => {
      cancelled = true;
      if (timerId !== undefined) window.clearTimeout(timerId);
      if (typeof window !== "undefined") {
        window.removeEventListener("online", onOnline);
      }
    };
  }, [subRoute, activeStakeAsset, core, cluster, selectedWalletId]);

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
    const syncClock = () => {
      if (typeof document !== "undefined" && document.hidden) return;
      const nowMs = Date.now();
      const endsAt = roundEndsAtRef.current;
      if (endsAt > 0) {
        setCountdownSec(Math.max(0, Math.floor(endsAt - nowMs / 1000)));
      } else {
        setCountdownSec((prev) => (prev > 0 ? prev - 1 : 0));
      }
      setFeedClockMs(nowMs);
    };
    const id = window.setInterval(syncClock, 1000);
    const onVis = () => {
      if (typeof document !== "undefined" && !document.hidden) {
        syncClock();
      }
    };
    document.addEventListener("visibilitychange", onVis);
    return () => {
      window.clearInterval(id);
      document.removeEventListener("visibilitychange", onVis);
    };
  }, []);

  const countdownSecRef = useRef(countdownSec);
  countdownSecRef.current = countdownSec;

  // Periodic protocol/round refresh (60s when WS/SSE live, 15s disconnected) + adaptive candle HTTP fallback ONLY when stream is disconnected
  useEffect(() => {
    if (core.mode !== "ready") return;
    let cancelled = false;
    let lastFullSyncAt = Date.now();
    let lastVisibilityWakeAt = 0;
    let syncErrStreak = 0;
    let candleErrStreak = 0;
    let syncTimer: number | undefined;
    let candleTimer: number | undefined;

    const runSyncTick = async () => {
      if (cancelled) return;
      const hidden = typeof document !== "undefined" && document.hidden;
      const offline =
        typeof navigator !== "undefined" && navigator.onLine === false;
      const st = streamClient?.getStatus?.();
      const connected = st === "ws" || st === "sse";
      const baseMs = connected ? 60_000 : 15_000;
      if (hidden || offline) {
        syncTimer = window.setTimeout(() => void runSyncTick(), 15_000);
        return;
      }
      const nowMs = Date.now();
      if (nowMs - lastFullSyncAt >= baseMs) {
        lastFullSyncAt = nowMs;
        try {
          await reloadRef.current();
          syncErrStreak = 0;
        } catch {
          syncErrStreak = Math.min(syncErrStreak + 1, 4);
        }
      }
      const nextMs =
        syncErrStreak > 0
          ? Math.min(120_000, 15_000 * Math.pow(2, syncErrStreak - 1))
          : 15_000;
      if (!cancelled) {
        syncTimer = window.setTimeout(() => void runSyncTick(), nextMs);
      }
    };

    const runCandleFallback = async () => {
      if (cancelled) return;
      const hidden = typeof document !== "undefined" && document.hidden;
      const offline =
        typeof navigator !== "undefined" && navigator.onLine === false;
      const st = streamClient?.getStatus?.();
      if (hidden || offline || st === "ws" || st === "sse") {
        candleErrStreak = 0;
        candleTimer = window.setTimeout(() => void runCandleFallback(), 3_000);
        return;
      }
      try {
        const cd = await fetchMiningCandles(
          core,
          candleIntervalRef.current,
          300,
        );
        candleErrStreak = 0;
        if (!cancelled && cd) {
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
        }
      } catch {
        candleErrStreak = Math.min(candleErrStreak + 1, 4);
      }
      const nextMs =
        candleErrStreak > 0
          ? Math.min(30_000, 3_000 * Math.pow(2, candleErrStreak - 1))
          : 3_000;
      if (!cancelled) {
        candleTimer = window.setTimeout(() => void runCandleFallback(), nextMs);
      }
    };

    const onVisibilityWake = () => {
      if (cancelled) return;
      if (typeof document !== "undefined" && document.hidden) return;
      if (typeof navigator !== "undefined" && navigator.onLine === false)
        return;
      const nowMs = Date.now();
      const wasDirty = dirtyWhileHiddenRef.current;
      if (!wasDirty && nowMs - lastFullSyncAt < 15_000) return;
      if (nowMs - lastVisibilityWakeAt < 3_000) return;
      dirtyWhileHiddenRef.current = false;
      lastVisibilityWakeAt = nowMs;
      syncErrStreak = 0;
      candleErrStreak = 0;
      lastFullSyncAt = nowMs;
      void reloadRef.current();
    };
    const onOnlineWake = () => {
      if (cancelled) return;
      if (typeof document !== "undefined" && document.hidden) return;
      const nowMs = Date.now();
      if (nowMs - lastVisibilityWakeAt < 3_000) return;
      dirtyWhileHiddenRef.current = false;
      lastVisibilityWakeAt = nowMs;
      syncErrStreak = 0;
      candleErrStreak = 0;
      lastFullSyncAt = nowMs;
      void reloadRef.current();
    };

    syncTimer = window.setTimeout(() => void runSyncTick(), 15_000);
    candleTimer = window.setTimeout(() => void runCandleFallback(), 3_000);
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityWake);
    }
    if (typeof window !== "undefined") {
      window.addEventListener("online", onOnlineWake);
    }
    return () => {
      cancelled = true;
      if (syncTimer !== undefined) window.clearTimeout(syncTimer);
      if (candleTimer !== undefined) window.clearTimeout(candleTimer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityWake);
      }
      if (typeof window !== "undefined") {
        window.removeEventListener("online", onOnlineWake);
      }
    };
  }, [core, streamClient]);

  // Phase-boundary fast polling (lightweight status-only, capped at 5 zero-countdown ticks per slot)
  // NOTE: Keep countdownSec OUT of the effect deps (use countdownSecRef) so the 3s timer isn't reset every 1s!
  const isLiveFeedRound = Boolean(
    status?.round &&
    status.round.source !== "simulation" &&
    status.round.source !== "fixture" &&
    status.round.source !== "gated" &&
    status.round.source !== "stopped",
  );
  const currentRoundSlotNum = status?.round?.roundSlot ?? 0;
  const nearPhaseBoundary =
    isLiveFeedRound &&
    ((countdownSec <= 63 && countdownSec >= 55) ||
      (countdownSec <= 33 && countdownSec >= 25) ||
      countdownSec <= 2);
  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !nearPhaseBoundary ||
      (subRoute !== "mine" && subRoute !== "portfolio")
    )
      return;
    let cancelled = false;
    let errStreak = 0;
    let timerId: number | undefined;
    const tickBoundary = async () => {
      if (cancelled) return;
      const hidden = typeof document !== "undefined" && document.hidden;
      const offline =
        typeof navigator !== "undefined" && navigator.onLine === false;
      if (!hidden && !offline) {
        const curCountdown = countdownSecRef.current;
        let skip = false;
        if (curCountdown <= 2) {
          const tracker = boundaryZeroTicksRef.current;
          if (tracker.slot !== currentRoundSlotNum) {
            tracker.slot = currentRoundSlotNum;
            tracker.count = 0;
          }
          tracker.count += 1;
          if (tracker.count > 5) skip = true;
        }
        if (!skip) {
          try {
            await liveRoundReloadRef.current();
            errStreak = 0;
          } catch {
            errStreak = Math.min(errStreak + 1, 3);
          }
        }
      }
      if (!cancelled) {
        const nextMs = Math.min(15_000, 3_000 * Math.pow(2, errStreak));
        timerId = window.setTimeout(() => void tickBoundary(), nextMs);
      }
    };
    timerId = window.setTimeout(() => void tickBoundary(), 3_000);
    return () => {
      cancelled = true;
      if (timerId !== undefined) window.clearTimeout(timerId);
    };
  }, [core.mode, nearPhaseBoundary, currentRoundSlotNum, subRoute]);

  // Detect newly settled rounds (1r and 2r+ sessions) and emit cascading win toast + sound + alert history.
  useEffect(() => {
    const items = portfolio?.claimItems;
    if (!items) return;
    if (seenClaimSlotsRef.current === null) {
      seenClaimSlotsRef.current = new Set(items.map((c) => c.roundSlot));
      return;
    }
    const seen = seenClaimSlotsRef.current;
    const newlySettledSlots: number[] = [];
    for (const c of items) {
      if (!seen.has(c.roundSlot)) {
        seen.add(c.roundSlot);
        newlySettledSlots.push(c.roundSlot);
      }
    }
    for (const slot of newlySettledSlots.slice(0, 3)) {
      const slotItems = items.filter((c) => c.roundSlot === slot);
      const totalSol = slotItems.reduce(
        (acc, c) => acc + Number(c.solLamports) / 1e9,
        0,
      );
      const totalSat = slotItems.reduce(
        (acc, c) => acc + Number(c.vestedSatAtoms || c.satAtoms) / 1e9,
        0,
      );
      pushToast({
        tone: "success",
        title: `Round #${slot} settled`,
        detail: `+${formatSolFloat(totalSol)} SOL · +${formatSatFloat(totalSat)} WENSAT`,
        roundSlot: slot,
        category: "claim",
        sound: "win",
        durationMs: 12_000,
        actionLabel: "Claim →",
        onAction: () => {
          navigate("mine");
          setComposerTab("claim");
        },
      });
    }
  }, [portfolio?.claimItems, navigate, pushToast]);

  // Detect matured pending WENSAT stake ready to activate.
  useEffect(() => {
    const readyToActivate = Boolean(
      staking && staking.userPendingSat > 0 && staking.canActivate,
    );
    if (readyToActivate && !seenMaturedStakeRef.current) {
      seenMaturedStakeRef.current = true;
      pushToast({
        tone: "success",
        title: "Stake ready to activate",
        detail: `${formatSatFloat(staking!.userPendingSat)} WENSAT matured`,
        category: "claim",
        sound: "win",
        durationMs: 12_000,
        actionLabel: "Activate →",
        onAction: () => {
          navigate("mine/stake");
        },
      });
    } else if (!readyToActivate) {
      seenMaturedStakeRef.current = false;
    }
  }, [staking, navigate, pushToast]);

  const userChartMarkers = useMemo<UserChartMarker[]>(() => {
    const curSlot = status?.round?.roundSlot ?? 0;
    const liveRaceSlot = curSlot > 1 ? curSlot - 1 : 0;
    const curEndsAt = status?.round?.endsAt ?? Math.floor(Date.now() / 1000);
    const bySlot = new Map<number, UserChartMarker>();

    const roundMetaBySlot = new Map<
      number,
      {
        start?: number;
        openPriceUsd?: number;
        closePriceUsd?: number;
        winningRange?: number;
        innerBps?: number;
        outerBps?: number;
      }
    >();
    for (const r of [
      ...(leaderboard?.roundsArchive ?? []),
      ...(leaderboard?.rounds ?? []),
    ]) {
      if (r.roundSlot > 0) {
        roundMetaBySlot.set(r.roundSlot, {
          start: r.start,
          openPriceUsd: r.openPriceUsd,
          closePriceUsd: r.closePriceUsd,
          winningRange: r.winningRange,
          innerBps: r.innerBps,
          outerBps: r.outerBps,
        });
      }
    }
    for (const s of status?.streak ?? []) {
      if (s.roundSlot > 0 && !roundMetaBySlot.has(s.roundSlot)) {
        roundMetaBySlot.set(s.roundSlot, {
          openPriceUsd: s.openPriceUsd,
          closePriceUsd: s.closePriceUsd,
          winningRange: s.winningRange,
          innerBps: s.innerBps,
          outerBps: s.outerBps,
        });
      }
    }

    const slotToTime = (slot: number, fallbackTs?: number) => {
      const meta = roundMetaBySlot.get(slot);
      if (meta?.start && meta.start > 0) return meta.start;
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
          (!c.btcClaimed &&
            (Number(c.btcAtoms) > 0 || Number(c.escapeSolLamports ?? 0) > 0)),
      );
      const perRangeSol = [0, 0, 0, 0, 0];
      const rangeSet = new Set<number>();
      let totalCommitted = 0;
      let totalSolRet = 0;
      let totalSat = 0;
      let totalBtc = 0;
      let exactFlag = false;
      let winFromItem: number | null = null;
      for (const c of list) {
        const staked = Number(c.stakedSol) || 0;
        totalCommitted += staked;
        totalSolRet +=
          (Number(c.solLamports) + Number(c.escapeSolLamports ?? 0)) / 1e9;
        const awardedSatAtoms =
          Number(c.satAwardedAtoms ?? 0) > 0
            ? Number(c.satAwardedAtoms)
            : Number(c.satAtoms) + Number(c.satClaimedAtoms ?? 0) > 0
              ? Number(c.satAtoms) + Number(c.satClaimedAtoms ?? 0)
              : Number(c.vestedSatAtoms);
        totalSat += awardedSatAtoms / 1e9;
        totalBtc += Number(c.btcAwardedAtoms || c.btcAtoms) / 1e8;
        if (c.selection >= 0 && c.selection <= 4) {
          rangeSet.add(c.selection);
          perRangeSol[c.selection] += staked;
        }
        if (c.exact) exactFlag = true;
        if (typeof c.winningRange === "number" && c.winningRange >= 0) {
          winFromItem = c.winningRange;
        }
      }
      const meta = roundMetaBySlot.get(slot);
      const winningRange =
        meta?.winningRange !== undefined ? meta.winningRange : winFromItem;
      const ranges = [...rangeSet].sort((a, b) => a - b);
      const rangeSol = perRangeSol.map((v) =>
        v > 0 ? formatSolFloat(v) : null,
      );
      const isLive = slot === liveRaceSlot && winningRange === null;
      const isQueued = slot >= curSlot;
      bySlot.set(slot, {
        time: slotToTime(slot),
        roundSlot: slot,
        kind: isLive ? "live" : isQueued ? "queued" : "settled",
        settled: !isLive && !isQueued,
        hasUnclaimed: unclaimed,
        committedSol:
          totalCommitted > 0 ? formatSolFloat(totalCommitted) : null,
        solReturned: totalSolRet > 0 ? formatSolFloat(totalSolRet) : null,
        satAwarded: totalSat > 0 ? formatSatFloat(totalSat) : null,
        btcAwarded: totalBtc > 0 ? formatBtcFloat(totalBtc) : null,
        ranges,
        rangeSol,
        openPrice: meta?.openPriceUsd ?? null,
        closePrice: meta?.closePriceUsd ?? null,
        winningRange,
        exactHit:
          exactFlag || (winningRange !== null && ranges.includes(winningRange)),
        innerBps: meta?.innerBps ?? status?.round?.innerBps ?? 5,
        outerBps: meta?.outerBps ?? status?.round?.outerBps ?? 20,
      });
    }

    // Group recent commits from history (captures LIVE race & queued entries before settlement)
    const histBySlot = new Map<
      number,
      {
        createdAt: number;
        totalSol: number;
        totalSat: number;
        perRangeSol: number[];
        ranges: Set<number>;
      }
    >();
    for (const h of portfolio?.history ?? []) {
      if (h.roundSlot <= 0 || bySlot.has(h.roundSlot)) continue;
      const k = h.kind.toLowerCase();
      if (
        !k.includes("commit") &&
        !k.includes("mine") &&
        !k.includes("enter")
      ) {
        continue;
      }
      let acc = histBySlot.get(h.roundSlot);
      if (!acc) {
        acc = {
          createdAt: h.createdAt,
          totalSol: 0,
          totalSat: 0,
          perRangeSol: [0, 0, 0, 0, 0],
          ranges: new Set<number>(),
        };
        histBySlot.set(h.roundSlot, acc);
      }
      const amt = Number(h.amountSol) || 0;
      acc.totalSol += amt;
      acc.totalSat += Number(h.amountSat) || 0;
      if (
        typeof h.selection === "number" &&
        h.selection >= 0 &&
        h.selection <= 4
      ) {
        acc.ranges.add(h.selection);
        acc.perRangeSol[h.selection] += amt;
      }
    }
    for (const [slot, acc] of histBySlot.entries()) {
      const meta = roundMetaBySlot.get(slot);
      const isLive = slot === liveRaceSlot;
      const isQueued = slot >= curSlot;
      const ranges = [...acc.ranges].sort((a, b) => a - b);
      bySlot.set(slot, {
        time: slotToTime(slot, acc.createdAt),
        roundSlot: slot,
        kind: isLive ? "live" : isQueued ? "queued" : "settled",
        settled: !isLive && !isQueued,
        committedSol: acc.totalSol > 0 ? formatSolFloat(acc.totalSol) : null,
        satAwarded: acc.totalSat > 0 ? formatSatFloat(acc.totalSat) : null,
        ranges,
        rangeSol: acc.perRangeSol.map((v) =>
          v > 0 ? formatSolFloat(v) : null,
        ),
        openPrice: isLive
          ? (status?.round?.liveOracleOpenUsd ??
            status?.round?.openPriceUsd ??
            meta?.openPriceUsd ??
            null)
          : (meta?.openPriceUsd ?? null),
        closePrice: meta?.closePriceUsd ?? null,
        winningRange: meta?.winningRange ?? null,
        innerBps: isLive
          ? (status?.round?.liveRaceInnerBps ?? status?.round?.innerBps ?? 5)
          : (meta?.innerBps ?? status?.round?.innerBps ?? 5),
        outerBps: isLive
          ? (status?.round?.liveRaceOuterBps ?? status?.round?.outerBps ?? 20)
          : (meta?.outerBps ?? status?.round?.outerBps ?? 20),
      });
    }

    // Active sessions queued slots (future or current entry round)
    for (const s of status?.sessions ?? []) {
      if (s.status !== "active") continue;
      const targetSlots =
        Array.isArray(s.selectedSlots) && s.selectedSlots.length > 0
          ? s.selectedSlots.filter((sl) => sl >= curSlot).slice(0, 6)
          : curSlot > 0
            ? [curSlot]
            : [];
      // Derive active ranges from session 80-bar curve if present
      const activeRanges: number[] = [];
      const rangeSol: (string | null)[] = [null, null, null, null, null];
      if (Array.isArray(s.curve) && s.curve.length >= 5) {
        const chunk = Math.floor(s.curve.length / 5);
        const rawSums = [0, 1, 2, 3, 4].map((idx) =>
          s.curve
            .slice(idx * chunk, (idx + 1) * chunk)
            .reduce((sum, v) => sum + Math.max(0, v), 0),
        );
        const total = rawSums.reduce((a, b) => a + b, 0);
        if (total > 0) {
          rawSums.forEach((v, idx) => {
            if (v > 0) {
              activeRanges.push(idx);
              rangeSol[idx] = formatSolFloat((s.perRoundSol * v) / total);
            }
          });
        }
      }
      for (const slot of targetSlots) {
        if (bySlot.has(slot)) continue;
        bySlot.set(slot, {
          time: slotToTime(slot),
          roundSlot: slot,
          kind: "queued",
          settled: false,
          committedSol:
            s.perRoundSol > 0 ? formatSolFloat(s.perRoundSol) : null,
          ranges: activeRanges,
          rangeSol,
          innerBps: status?.round?.innerBps ?? 5,
          outerBps: status?.round?.outerBps ?? 20,
        });
      }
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
    status?.round?.liveOracleOpenUsd,
    status?.round?.openPriceUsd,
    status?.round?.liveRaceInnerBps,
    status?.round?.liveRaceOuterBps,
    status?.round?.innerBps,
    status?.round?.outerBps,
    status?.streak,
    status?.sessions,
    leaderboard?.rounds,
    leaderboard?.roundsArchive,
    portfolio?.claimItems,
    portfolio?.history,
    plannedSlots,
  ]);

  // Live race entry start + final-60s closing warning for user's live position
  useEffect(() => {
    const curSlot = status?.round?.roundSlot ?? 0;
    const liveSlot = curSlot > 1 ? curSlot - 1 : 0;
    if (liveSlot <= 0) return;
    const liveMarker = userChartMarkers.find(
      (m) => m.roundSlot === liveSlot && m.kind === "live",
    );
    if (!liveMarker) return;
    const liveRanges = liveMarker.ranges ?? [];
    const rangeCodes = liveRanges.map((r) => RANGE_LABELS[r] || "?");
    const rangeStr = rangeCodes.length > 0 ? rangeCodes.join("/") : "active";
    const solLabel = liveMarker.committedSol ?? "0";
    if (seenLiveRaceSlotRef.current === null) {
      seenLiveRaceSlotRef.current = liveSlot;
    } else if (seenLiveRaceSlotRef.current !== liveSlot) {
      seenLiveRaceSlotRef.current = liveSlot;
      pushToast({
        tone: "info",
        title: `Position live · Round #${liveSlot}`,
        detail: `${solLabel} SOL active in ${rangeStr}`,
        roundSlot: liveSlot,
        actionLabel: "Focus",
        onAction: () => handleInspectUserRound(liveSlot),
        category: "alert",
        sound: "live",
        durationMs: 7_000,
      });
    }
    if (
      countdownSec > 4 &&
      countdownSec <= 60 &&
      warnedClosingSlotRef.current !== liveSlot
    ) {
      warnedClosingSlotRef.current = liveSlot;
      const liveRound = status?.round;
      const openP =
        typeof liveRound?.liveOracleOpenUsd === "number" &&
        liveRound.liveOracleOpenUsd > 0
          ? liveRound.liveOracleOpenUsd
          : candleFeedMeta.open10m > 0
            ? candleFeedMeta.open10m
            : (liveRound?.openPriceUsd ?? 0);
      const moveBps =
        candleFeedMeta.livePrice > 0 && openP > 0
          ? Math.round(((candleFeedMeta.livePrice - openP) / openP) * 10_000)
          : (liveRound?.moveBps ?? candleFeedMeta.moveBps10m ?? 0);
      const inner = liveRound?.liveRaceInnerBps ?? liveRound?.innerBps ?? 5;
      const outer = liveRound?.liveRaceOuterBps ?? liveRound?.outerBps ?? 20;
      const liveRangeIdx =
        moveBps < -outer
          ? 0
          : moveBps < -inner
            ? 1
            : moveBps <= inner
              ? 2
              : moveBps <= outer
                ? 3
                : 4;
      const liveLetter = RANGE_LABELS[liveRangeIdx] || "C";
      const inRange = liveRanges.includes(liveRangeIdx);
      pushToast({
        tone: inRange ? "success" : "warn",
        title: `Round #${liveSlot} closing in 60s`,
        detail: inRange
          ? `In range ${liveLetter} · ${solLabel} SOL`
          : `Out of range (${liveLetter}) · ${solLabel} SOL`,
        roundSlot: liveSlot,
        actionLabel: "Focus",
        onAction: () => handleInspectUserRound(liveSlot),
        category: "alert",
        sound: "closing",
        durationMs: 7_000,
      });
    }
  }, [
    status?.round,
    candleFeedMeta.livePrice,
    candleFeedMeta.open10m,
    candleFeedMeta.moveBps10m,
    countdownSec,
    userChartMarkers,
    pushToast,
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
      | "policy"
      | "execute"
      | "mining-session"
      | "mining-claim-all"
      | "wallet"
      | "task-activate",
    retry: (tok?: string) => Promise<void>,
    existingToken?: string,
    targetId?: string,
  ): boolean {
    const code = err instanceof CoreError ? err.code : undefined;
    const bindingDigest =
      err instanceof CoreError ? err.bindingDigest : undefined;
    const msg = err instanceof Error ? err.message : String(err);
    if (isVaultLockedError(err)) {
      setStepUpPending(null);
      setStepUpError("");
      setVaultUnlockPending({
        open: true,
        status: null,
        retry: async () => {
          await retry(existingToken);
        },
      });
      return true;
    }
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
    const entrySlot =
      effectiveEntrySlot > 0
        ? effectiveEntrySlot
        : (status?.round.roundSlot ?? 0);
    try {
      if (!selectedWalletId && (!isScheduledOrMulti || isLiveFeedRound)) {
        openAddMiningWallet();
        return;
      }
      if (!isScheduledOrMulti) {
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
        const sessionBudget = computeMiningBudget({
          depositInput: amountStr,
          weightsBps,
          roundsCount: Math.max(1, roundsCount),
          consecutive: hasConsecutiveSlots(selectedSlotOffsets),
        });
        const perRound =
          sessionBudget.perRoundLamports > 0n
            ? Number(sessionBudget.perRoundLamports) / 1e9
            : parsedAmount / Math.max(1, roundsCount);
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
            mode: "auto",
            scheduleMode: scheduleDraft.scheduleMode,
            horizonLabel: scheduleDraft.horizonLabel,
            startMode: scheduleDraft.startMode,
            selectedSlots: slotsToSchedule,
            roundsCount,
            perRoundSol: perRound,
            depositSol: parsedAmount,
            rollingBudget: scheduleDraft.rollingBudget,
            autoClaim: true,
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
      const isBtcSolEscape = asset === "btc" && Boolean(item?.solEscape);
      const isBtcPartialDualEscape =
        asset === "btc" && Boolean(item?.partialDualEscape);
      const res = await submitMiningClaim(
        core,
        {
          walletId: selectedWalletId,
          cluster,
          asset,
          roundSlot: slot,
          shardId: item?.shardId !== undefined ? item.shardId : 255,
          page: item?.page ?? 0,
          entryRow: item?.entryRow ?? 0,
          solEscape: isBtcSolEscape,
          partialDualEscape: isBtcPartialDualEscape,
          createAta:
            asset === "sat" ||
            (asset === "btc" && (!isBtcSolEscape || isBtcPartialDualEscape)),
        },
        stepUpToken,
      );
      const assetLabel = asset === "sat" ? "WENSAT" : asset.toUpperCase();
      emitReceipt({
        status: "ok",
        title: `${assetLabel} claim confirmed`,
        detail: slot > 0 ? `#${slot}` : undefined,
        txSignature: extractTxSignature(res),
        roundSlot: slot > 0 ? slot : undefined,
        category: "claim",
        sound: "win",
      });
      setInspectedMarketRound(null);
      setRecordsResetSeq((n) => n + 1);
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
        const rawMsg = err instanceof Error ? err.message : String(err);
        const msg = formatMineActionError(rawMsg);
        const st = classifyReceiptErrorStatus(rawMsg);
        emitReceipt({
          status: st,
          title: st === "warn" ? "Claim not included" : "Claim failed",
          detail: msg,
        });
        if (/No claimable BTC|Already claimed/i.test(rawMsg)) {
          void loadState();
        }
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleClaimAll(
    stepUpToken?: string,
    options?: { roundSlot?: number; includeStaking?: boolean },
  ) {
    if (!selectedWalletId) return;
    const items = portfolio?.claimItems ?? [];
    const targetItems =
      options?.roundSlot && options.roundSlot > 0
        ? items.filter((it) => it.roundSlot === options.roundSlot)
        : items;
    const totalCount = Math.max(1, targetItems.length);
    const includeStaking =
      options?.includeStaking ??
      (!options?.roundSlot && Boolean((staking?.claimableBtc ?? 0) > 0));
    setBusy(true);
    setError("");
    setNotice("");
    setClaimProgress({ current: 1, total: totalCount });
    try {
      const res = await submitMiningClaimAll(
        core,
        selectedWalletId,
        cluster,
        ["sol", "sat", "btc"],
        stepUpToken,
        {
          roundSlot: options?.roundSlot,
          includeStaking,
        },
      );
      setClaimProgress({
        current: Math.max(1, res.count),
        total: Math.max(totalCount, res.count),
      });
      const firstSig =
        Array.isArray(res.ledgers) && res.ledgers.length > 0
          ? extractTxSignature({ ledger: res.ledgers[0] })
          : undefined;
      emitReceipt({
        status: "ok",
        title: "Claim All confirmed",
        detail: `${res.count} ${res.count === 1 ? "transaction" : "transactions"}`,
        txSignature: firstSig,
        category: "claim",
        sound: "win",
      });
      setInspectedMarketRound(null);
      setRecordsResetSeq((n) => n + 1);
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "mining-claim-all",
        (tok) => handleClaimAll(tok, options),
        stepUpToken,
      );
      if (!handled) {
        const rawMsg = err instanceof Error ? err.message : "Claim All failed";
        const msg = formatMineActionError(rawMsg);
        setError(msg);
        emitReceipt({
          status: classifyReceiptErrorStatus(rawMsg),
          title: "Claim All failed",
          detail: msg,
        });
        if (/No claimable BTC|Already claimed/i.test(rawMsg)) {
          void loadState();
        }
      }
    } finally {
      setClaimProgress(null);
      setBusy(false);
    }
  }

  // Safe 1-click Claim & Stake: requires explicit non-empty confirmed tx signature from Claim
  // before firing Stake, preventing accidental staking when Claim fails, cancels, or no-ops.
  async function handleClaimAndStake(stepUpToken?: string) {
    if (!selectedWalletId) return;
    const parseAtoms = (raw: string | undefined, fallbackFloat: number) => {
      if (raw && /^[0-9]+$/.test(raw.trim())) return BigInt(raw.trim());
      return BigInt(Math.max(0, Math.round(fallbackFloat * 1e9)));
    };
    const expectedAtoms =
      parseAtoms(portfolio?.vestedSatAtoms, portfolio?.vestedSat ?? 0) > 0n
        ? parseAtoms(portfolio?.vestedSatAtoms, portfolio?.vestedSat ?? 0)
        : parseAtoms(
            portfolio?.claimableSatAtoms,
            portfolio?.claimableSat ?? 0,
          );
    if (expectedAtoms < 1_000_000_000n) {
      setError("At least 1 vested WENSAT is required to Claim & Stake.");
      return;
    }
    const items = portfolio?.claimItems ?? [];
    const totalCount = Math.max(1, items.length);
    setBusy(true);
    setError("");
    setNotice("");
    setClaimProgress({ current: 1, total: totalCount });
    try {
      const res = await submitMiningClaimAll(
        core,
        selectedWalletId,
        cluster,
        ["sat"],
        stepUpToken,
      );
      setClaimProgress({
        current: Math.max(1, res.count),
        total: Math.max(totalCount, res.count),
      });
      const confirmedSigs = (Array.isArray(res.ledgers) ? res.ledgers : [])
        .map((led) => extractTxSignature({ ledger: led }))
        .filter((sig): sig is string => Boolean(sig && sig.trim().length > 0));
      if (!res.count || confirmedSigs.length === 0) {
        setError("Claim did not confirm any transactions; Stake skipped.");
        return;
      }
      emitReceipt({
        status: "ok",
        title: "Claim confirmed — staking WENSAT",
        detail: `${res.count} claim ${res.count === 1 ? "tx" : "txs"} confirmed`,
        txSignature: confirmedSigs[0],
        category: "claim",
        sound: "win",
      });
      const loaded = await loadState();
      let stakeAtoms = expectedAtoms;
      try {
        const freshPf =
          loaded?.walletId === selectedWalletId && loaded.portfolio
            ? loaded.portfolio
            : await fetchMiningPortfolio(core, cluster, selectedWalletId);
        if (freshPf) {
          const walletAtoms = parseAtoms(
            freshPf.satBalanceAtoms,
            freshPf.satBalance ?? 0,
          );
          if (walletAtoms >= 1_000_000_000n) {
            stakeAtoms =
              expectedAtoms <= walletAtoms ? expectedAtoms : walletAtoms;
          } else {
            stakeAtoms = 0n;
          }
        }
      } catch {
        // Fallback to expectedAtoms if fresh portfolio read fails transiently
      }
      if (stakeAtoms < 1_000_000_000n) {
        setError(
          "Claim confirmed, but available wallet WENSAT is below 1 WENSAT; Stake skipped.",
        );
        return;
      }
      await handleStakeAction(
        "stake",
        Number(stakeAtoms) / 1e9,
        stakeAtoms.toString(),
      );
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "mining-claim-all",
        (tok) => handleClaimAndStake(tok),
        stepUpToken,
      );
      if (!handled) {
        const rawMsg =
          err instanceof Error ? err.message : "Claim & Stake failed";
        const msg = formatMineActionError(rawMsg);
        setError(msg);
        emitReceipt({
          status: classifyReceiptErrorStatus(rawMsg),
          title: "Claim & Stake failed",
          detail: msg,
        });
        if (/No claimable BTC|Already claimed/i.test(rawMsg)) {
          void loadState();
        }
      }
    } finally {
      setClaimProgress(null);
      setBusy(false);
    }
  }

  async function handleSyncWalletArchive() {
    if (!selectedWalletId || syncingArchive) return;
    setSyncingArchive(true);
    try {
      const res = await fetchMiningWalletLedger(
        core,
        selectedWalletId,
        cluster,
        true,
        200,
      );
      await loadState();
      setNotice(
        `Synced ${res.rounds?.length ?? 0} archived wallet rounds into SQLite.`,
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Failed to sync wallet archive",
      );
    } finally {
      setSyncingArchive(false);
    }
  }

  async function handlePersistJournalNote(
    roundSlot: number,
    note: string,
    tags: string[],
  ) {
    if (!selectedWalletId) return;
    try {
      await upsertMiningJournalNote(core, {
        cluster,
        walletId: selectedWalletId,
        roundSlot,
        note,
        tags,
      });
    } catch {}
  }

  async function handleFcodStakeAction(
    kind: "deposit" | "redeem",
    amount: number,
    amountAtoms?: string,
    stepUpToken?: string,
  ) {
    if (!selectedWalletId) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res =
        kind === "deposit"
          ? await submitFcodStakeDeposit(
              core,
              { walletId: selectedWalletId, cluster, amount, amountAtoms },
              stepUpToken,
            )
          : await submitFcodStakeRedeem(
              core,
              { walletId: selectedWalletId, cluster, amount, amountAtoms },
              stepUpToken,
            );
      emitReceipt({
        status: "ok",
        title:
          kind === "deposit"
            ? "FCOD staked for xFCOD"
            : "xFCOD redeemed for FCOD",
        detail: `${amount} ${kind === "deposit" ? "FCOD" : "xFCOD"}`,
        txSignature: extractTxSignature(res),
        category: "fill",
        sound: "fill",
      });
      const freshFcod = await fetchFcodStakingState(
        core,
        cluster,
        selectedWalletId,
      ).catch(() => null);
      if (freshFcod) setFcodState(freshFcod);
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "execute",
        (tok) => handleFcodStakeAction(kind, amount, amountAtoms, tok),
        stepUpToken,
      );
      if (!handled) {
        const msg =
          err instanceof Error ? err.message : "FCOD vault action failed";
        setError(msg);
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleStakeAction(
    kind: "stake" | "unstake" | "activate" | "claim_btc",
    amountSat = 0,
    amountAtoms?: string,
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
          { walletId: selectedWalletId, cluster, amountSat, amountAtoms },
          stepUpToken,
        );
        title = "Stake confirmed";
        detail = `${formatSatFloat(amountSat)} WENSAT`;
      } else if (kind === "unstake") {
        res = await submitMiningUnstake(
          core,
          {
            walletId: selectedWalletId,
            cluster,
            amountSat,
            amountAtoms,
            createAta: true,
          },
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
      setStakeUncertain(false);
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "execute",
        (tok) => handleStakeAction(kind, amountSat, amountAtoms, tok),
        stepUpToken,
      );
      if (!handled) {
        const rawMsg = err instanceof Error ? err.message : String(err);
        const msg = formatMineActionError(rawMsg);
        const st = classifyReceiptErrorStatus(rawMsg);
        if (st === "warn") {
          setStakeUncertain(true);
        }
        emitReceipt({
          status: st,
          title: st === "warn" ? "Staking not included" : "Staking failed",
          detail: msg,
        });
        if (/No claimable BTC|Already claimed/i.test(rawMsg)) {
          void loadState();
        }
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleStakeRecover() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      await loadState();
      setStakeUncertain(false);
      setNotice("Staking state refreshed.");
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
    setWalletMenuOpen(false);
    const mp = currentWallet?.policy.mining;
    setPolicyMaxRoundSol(
      (Math.max(1e7, Number(mp?.maxSolPerRoundLamports) || 5e8) / 1e9).toFixed(
        2,
      ),
    );
    setPolicyMaxDailySol(
      (Math.max(5e7, Number(mp?.maxDailySolLamports) || 5e9) / 1e9).toFixed(2),
    );
    setWalletPolicyOpen(true);
  }

  async function handleActivateMining() {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const lc = await activateMining(core, cluster, selectedWalletId);
      setLifecycle(lc);
      setNotice(t("Mining price feed activated."));
      await loadState();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to activate mining"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleResumeMining() {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const lc = await resumeMining(core, cluster, selectedWalletId);
      setLifecycle(lc);
      setStopModalOpen(false);
      setNotice(t("Mining resumed."));
      await loadState();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to resume mining"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function openStopMiningModal() {
    setStopError("");
    setStopAckForfeit(false);
    setStopReconcileResult(null);
    setStopModalOpen(true);
    try {
      const pf = await fetchMiningStopPreflight(core, cluster, "");
      setStopPreflight(pf);
    } catch (err) {
      setStopError(
        err instanceof Error ? err.message : t("Failed to inspect positions"),
      );
    }
  }

  async function handleReconcileForStop(stepUpToken?: string) {
    setBusy(true);
    setStopError("");
    try {
      const res = await reconcileMiningForStop(
        core,
        {
          walletId: "",
          cluster,
          includeStaking: stopIncludeStaking,
        },
        stepUpToken,
      );
      setStopReconcileResult(res);
      setStopPreflight(res.preflight);
      setStepUpPending(null);
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "mining-claim-all",
        (tok) => handleReconcileForStop(tok),
        stepUpToken,
      );
      if (!handled) {
        setStopError(
          err instanceof Error
            ? err.message
            : t("Failed to reconcile positions"),
        );
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleConfirmStopMining() {
    setBusy(true);
    setStopError("");
    try {
      const res = await deactivateMining(core, {
        walletId: "",
        cluster,
        force: stopAckForfeit,
        acknowledgeForfeit: stopAckForfeit,
      });
      setLifecycle(res.lifecycle);
      setStopPreflight(res.preflight);
      setStopModalOpen(false);
      setNotice(t("Mining stopped completely."));
      await loadState();
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : t("Unable to stop mining yet");
      setStopError(msg);
      const pf = await fetchMiningStopPreflight(core, cluster, "").catch(
        () => null,
      );
      if (pf) setStopPreflight(pf);
    } finally {
      setBusy(false);
    }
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

  async function handleReclaimLp(
    item: ClaimableRoundItem,
    stepUpToken?: string,
  ) {
    if (!selectedWalletId) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await submitMiningReclaimLp(
        core,
        {
          walletId: selectedWalletId,
          cluster,
          roundSlot: item.roundSlot,
          shardId: item.shardId,
          page: item.page,
          entryRow: item.entryRow,
          createAta: true,
        },
        stepUpToken,
      );
      emitReceipt({
        status: "ok",
        title: "LP reclaimed",
        detail: `#${item.roundSlot}`,
        txSignature: extractTxSignature(res),
      });
      setStepUpPending(null);
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "execute",
        (tok) => handleReclaimLp(item, tok),
        stepUpToken,
      );
      if (!handled) {
        const msg = err instanceof Error ? err.message : String(err);
        emitReceipt({
          status: classifyReceiptErrorStatus(msg),
          title: "LP reclaim failed",
          detail: msg,
        });
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleManualReveal(stepUpToken?: string) {
    if (core.mode !== "ready" || !selectedWalletId || !round?.roundSlot) {
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await submitMiningReveal(
        core,
        {
          walletId: selectedWalletId,
          cluster,
          roundSlot: round.roundSlot,
        },
        stepUpToken,
      );
      emitReceipt({
        status: "ok",
        title: `Revealed round #${round.roundSlot}`,
        txSignature: extractTxSignature(res),
      });
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "execute",
        (tok) => handleManualReveal(tok),
        stepUpToken,
      );
      if (!handled) {
        const rawMsg =
          err instanceof Error ? err.message : "Reveal submission failed";
        const msg = formatMineActionError(rawMsg);
        setError(msg);
        emitReceipt({
          status: classifyReceiptErrorStatus(rawMsg),
          title: "Reveal failed",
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
      const activeWallet = wallets.find((w) => w.id === selectedWalletId);
      const roundSolNum = Math.max(0.01, Number(policyMaxRoundSol) || 0.5);
      const perRoundLamports = String(Math.round(roundSolNum * 1e9));
      const dailyLamports = String(
        Math.round(Math.max(0.05, Number(policyMaxDailySol) || 5) * 1e9),
      );
      await updateMiningPolicy(
        core,
        {
          walletId: selectedWalletId,
          approvalMode: "bounded_auto",
          autoApproveMaxUsd: Math.max(250, Math.round(roundSolNum * 1000)),
          autoConfirmManual: true,
          maxPerTxLamports: perRoundLamports,
          maxDailyLamports: dailyLamports,
          confirmLoosen: true,
          expectedPolicyHash: activeWallet?.policy.policyHash,
          mining: {
            cluster,
            maxSolPerRoundLamports: perRoundLamports,
            maxDailySolLamports: dailyLamports,
            allowedStrategies: presets.map((p) => p.id),
            autoClaim: true,
            autoStakeWensat: Boolean(
              activeWallet?.policy.mining?.autoStakeWensat,
            ),
            allowFallbackCrank: Boolean(
              activeWallet?.policy.mining?.allowFallbackCrank,
            ),
            allowMainnet:
              cluster === "mainnet-beta" && Boolean(status?.mainnetEnabled),
          },
        },
        stepUpToken,
      );
      setWalletPolicyOpen(false);
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setNotice(t("Updated Mining wallet limits."));
      await loadState();
    } catch (err) {
      maybeHandleStepUp(err, "policy", (tok) => savePolicy(tok), stepUpToken);
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleAutoStakeWensat(
    next: boolean,
    stepUpToken?: string,
  ) {
    if (!selectedWalletId) return;
    const activeWallet = wallets.find((w) => w.id === selectedWalletId);
    if (!activeWallet) return;
    setBusy(true);
    setError("");
    try {
      const mp = activeWallet.policy.mining;
      const perRoundLamports = String(
        Math.max(10_000_000, Number(mp?.maxSolPerRoundLamports) || 500_000_000),
      );
      const dailyLamports = String(
        Math.max(50_000_000, Number(mp?.maxDailySolLamports) || 5_000_000_000),
      );
      const roundSolNum = Number(perRoundLamports) / 1e9;
      await updateMiningPolicy(
        core,
        {
          walletId: selectedWalletId,
          approvalMode: "bounded_auto",
          autoApproveMaxUsd: Math.max(250, Math.round(roundSolNum * 1000)),
          autoConfirmManual: true,
          maxPerTxLamports: perRoundLamports,
          maxDailyLamports: dailyLamports,
          confirmLoosen: true,
          expectedPolicyHash: activeWallet.policy.policyHash,
          mining: {
            cluster,
            maxSolPerRoundLamports: perRoundLamports,
            maxDailySolLamports: dailyLamports,
            allowedStrategies: mp?.allowedStrategies?.length
              ? mp.allowedStrategies
              : presets.map((p) => p.id),
            autoClaim: true,
            autoStakeWensat: next,
            allowFallbackCrank: Boolean(mp?.allowFallbackCrank),
            allowMainnet:
              cluster === "mainnet-beta" && Boolean(status?.mainnetEnabled),
          },
        },
        stepUpToken,
      );
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setNotice(
        next
          ? t("Auto-stake claimed WENSAT enabled.")
          : t("Auto-stake claimed WENSAT disabled."),
      );
      await loadState();
    } catch (err) {
      maybeHandleStepUp(
        err,
        "policy",
        (tok) => handleToggleAutoStakeWensat(next, tok),
        stepUpToken,
      );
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

  function handleInspectUserRound(slot: number) {
    if (slot <= 0) return;
    const allRounds = [
      ...(leaderboard?.roundsArchive ?? []),
      ...(leaderboard?.rounds ?? []),
    ];
    const found = allRounds.find((r) => r.roundSlot === slot);
    const streakFound = (status?.streak ?? []).find(
      (s) => s.roundSlot === slot,
    );
    if (found) {
      setInspectedMarketRound({
        roundSlot: found.roundSlot,
        startSec: found.start,
        endSec: found.start ? found.start + 600 : undefined,
        openPriceUsd: found.openPriceUsd,
        closePriceUsd: found.closePriceUsd,
        moveBps: found.moveBps,
        winningRange: found.winningRange ?? 2,
        code: found.code || RANGE_LABELS[found.winningRange ?? 2] || "C",
      });
    } else if (streakFound) {
      setInspectedMarketRound({
        roundSlot: streakFound.roundSlot,
        openPriceUsd: streakFound.openPriceUsd,
        closePriceUsd: streakFound.closePriceUsd,
        moveBps: streakFound.moveBps,
        winningRange: streakFound.winningRange ?? 2,
        code:
          streakFound.code ||
          RANGE_LABELS[streakFound.winningRange ?? 2] ||
          "C",
      });
    }
    const isLiveOrQueued =
      slot >= Math.max(0, (status?.round?.roundSlot ?? 0) - 1) ||
      (portfolio?.claimItems ?? []).some(
        (c) =>
          c.roundSlot === slot &&
          ((!c.solClaimed && Number(c.solLamports) > 0) ||
            Number(c.vestedSatAtoms) > 0 ||
            (!c.btcClaimed && Number(c.btcAtoms) > 0)),
      );
    setRecordsTab(isLiveOrQueued ? "active" : "rounds");
    setMobileView("activity");
    highlightSlotTemporarily(slot);
  }

  async function handleClaimUserRound(slot: number, stepUpToken?: string) {
    if (slot <= 0) return;
    if (!selectedWalletId) {
      setError(t("Attach a Mining wallet first."));
      return;
    }
    const slotItems = (portfolio?.claimItems ?? []).filter(
      (c) => c.roundSlot === slot,
    );
    const tasks: { asset: "sol" | "sat" | "btc"; item: ClaimableRoundItem }[] =
      [];
    for (const item of slotItems) {
      if (!item.solClaimed && Number(item.solLamports) > 0) {
        tasks.push({ asset: "sol", item });
      }
      if (Number(item.vestedSatAtoms) > 0) {
        tasks.push({ asset: "sat", item });
      }
      if (
        !item.btcClaimed &&
        (Number(item.btcAtoms) > 0 || Number(item.escapeSolLamports ?? 0) > 0)
      ) {
        tasks.push({ asset: "btc", item });
      }
    }
    if (tasks.length === 1) {
      void handleClaimAsset(tasks[0].asset, tasks[0].item, stepUpToken);
      return;
    }
    if (tasks.length > 1) {
      setBusy(true);
      setError("");
      setNotice("");
      setClaimProgress({ current: 0, total: tasks.length });
      let completed = 0;
      let lastSig: string | undefined;
      try {
        for (let idx = 0; idx < tasks.length; idx++) {
          const task = tasks[idx];
          setClaimProgress({ current: idx + 1, total: tasks.length });
          const isBtcSolEscape =
            task.asset === "btc" && Boolean(task.item.solEscape);
          const isBtcPartialDualEscape =
            task.asset === "btc" && Boolean(task.item.partialDualEscape);
          const res = await submitMiningClaim(
            core,
            {
              walletId: selectedWalletId,
              cluster,
              asset: task.asset,
              roundSlot: task.item.roundSlot,
              shardId:
                task.item.shardId !== undefined ? task.item.shardId : 255,
              page: task.item.page ?? 0,
              entryRow: task.item.entryRow ?? 0,
              solEscape: isBtcSolEscape,
              partialDualEscape: isBtcPartialDualEscape,
              createAta:
                task.asset === "sat" ||
                (task.asset === "btc" &&
                  (!isBtcSolEscape || isBtcPartialDualEscape)),
            },
            idx === 0 ? stepUpToken : undefined,
          );
          completed++;
          lastSig = extractTxSignature(res) ?? lastSig;
        }
        emitReceipt({
          status: "ok",
          title: `Round #${slot} claims confirmed`,
          detail: `${completed}/${tasks.length} assets claimed`,
          txSignature: lastSig,
          roundSlot: slot,
          category: "claim",
          sound: "win",
        });
        setInspectedMarketRound(null);
        setRecordsResetSeq((n) => n + 1);
        await loadState();
      } catch (err) {
        const handled =
          completed === 0 &&
          maybeHandleStepUp(
            err,
            "execute",
            (tok) => handleClaimUserRound(slot, tok),
            stepUpToken,
          );
        if (!handled) {
          const rawMsg = err instanceof Error ? err.message : String(err);
          const msg = formatMineActionError(rawMsg);
          const st = classifyReceiptErrorStatus(rawMsg);
          emitReceipt({
            status: st,
            title:
              completed > 0
                ? `Round #${slot}: ${completed}/${tasks.length} claimed`
                : st === "warn"
                  ? "Claim not included"
                  : "Claim failed",
            detail: msg,
            roundSlot: slot,
          });
          await loadState();
        }
      } finally {
        setClaimProgress(null);
        setBusy(false);
      }
      return;
    }
    setComposerTab("claim");
    setMobileView("mine");
    highlightSlotTemporarily(slot);
  }

  function handleClonePosition(weights: number[], amountSol?: string) {
    if (amountSol && Number(amountSol) > 0) {
      setAmountStr(amountSol);
    }
    const depLamports = parseDecimalToLamports(amountSol || amountStr);
    const fitted =
      depLamports && depLamports > 0n
        ? fitAllocationWeightsToBudget(weights, depLamports)
        : weights;
    const matched = presets.find(
      (p) => p.id !== "custom" && p.bucketsBps.every((v, i) => v === fitted[i]),
    );
    setPresetId(matched ? matched.id : "custom");
    setSelectedBucket(null);
    setWeightsBps(fitted);
    setMobileView("mine");
    setComposerTab("mine");
    setInspectedMarketRound(null);
    pushToast({
      tone: "info",
      title: "Cloned position into Mine",
      detail: amountSol ? `${amountSol} SOL` : undefined,
      category: "alert",
      durationMs: 4500,
      record: false,
    });
  }

  function handleCloneUserRound(marker: UserChartMarker) {
    let rawWeights = [2000, 2000, 2000, 2000, 2000];
    if (Array.isArray(marker.rangeSol) && marker.rangeSol.length === 5) {
      const nums = marker.rangeSol.map((s) => Math.max(0, Number(s) || 0));
      const sum = nums.reduce((a, b) => a + b, 0);
      if (sum > 0) {
        const bps = nums.map((v) => Math.round((v / sum) * 10000));
        const bSum = bps.reduce((a, b) => a + b, 0);
        if (bSum !== 10000) {
          const maxIdx = bps.indexOf(Math.max(...bps));
          bps[maxIdx] = Math.max(0, bps[maxIdx] + (10000 - bSum));
        }
        rawWeights = bps;
      }
    } else if (Array.isArray(marker.ranges) && marker.ranges.length > 0) {
      const bps = [0, 0, 0, 0, 0];
      const share = Math.floor(10000 / marker.ranges.length);
      for (const r of marker.ranges) {
        if (r >= 0 && r <= 4) bps[r] = share;
      }
      const rem = 10000 - bps.reduce((a, b) => a + b, 0);
      if (rem !== 0) bps[marker.ranges[0]] += rem;
      rawWeights = bps;
    }
    handleClonePosition(rawWeights, marker.committedSol ?? undefined);
  }

  function handlePriceAlertTriggered(alert: {
    price: number;
    direction: "above" | "below";
  }) {
    pushToast({
      tone: "warn",
      title: `BTC crossed ${alert.direction === "above" ? "above" : "below"} $${Math.round(alert.price).toLocaleString()}`,
      detail: "Chart price alert triggered",
      category: "alert",
      sound: "closing",
      durationMs: 10_000,
    });
  }

  function handleApplyPipelineSignal(payload: {
    weightsBps: number[];
    amount: string;
    hours: number;
    cadence: number;
    rounds?: number;
    sourceLabel: string;
  }) {
    const cleanCadence = Math.max(1, Math.min(6, Math.round(payload.cadence)));
    const rawHours = Math.max(1, Math.round(payload.hours || 4));
    const explicitRounds =
      typeof payload.rounds === "number" &&
      Number.isFinite(payload.rounds) &&
      payload.rounds >= 1
        ? Math.round(payload.rounds)
        : null;
    const minHoursForRounds = explicitRounds
      ? Math.ceil((explicitRounds * cleanCadence) / 6)
      : rawHours;
    const clampedHours = Math.max(
      1,
      Math.min(720, Math.max(rawHours, minHoursForRounds)),
    );
    const totalRounds =
      explicitRounds !== null
        ? Math.max(
            1,
            Math.min(
              explicitRounds,
              Math.ceil((clampedHours * 6) / cleanCadence),
            ),
          )
        : Math.max(1, Math.round((clampedHours * 6) / cleanCadence));
    const totalDeposit = +(
      Math.max(0.01, Number(payload.amount) || 0.1) * totalRounds
    ).toFixed(4);
    const matched = presets.find(
      (p) =>
        p.id !== "custom" &&
        p.bucketsBps.every((v, i) => v === payload.weightsBps[i]),
    );
    setPresetId(matched ? matched.id : "custom");
    setSelectedBucket(null);
    setWeightsBps([...payload.weightsBps]);
    setAmountStr(String(totalDeposit));
    setRoundsCount(totalRounds);
    const horizonChoice: ScheduleDraft["horizonLabel"] =
      clampedHours <= 4
        ? "4h"
        : clampedHours <= 12
          ? "12h"
          : clampedHours <= 24
            ? "24h"
            : clampedHours <= 168
              ? "7d"
              : "30d";
    setScheduleDraft((d) => ({
      ...d,
      horizonLabel: horizonChoice,
      scheduleMode: "every",
      everyN: cleanCadence,
      maxRounds: totalRounds,
    }));
    navigate("mine");
    setMobileView("mine");
    setComposerTab("mine");
    pushToast({
      tone: "info",
      title: `Loaded ${payload.sourceLabel}`,
      detail: `${totalRounds}r · ${totalDeposit} SOL`,
      category: "alert",
      durationMs: 6000,
    });
  }

  async function handleLaunchDynamicPipeline(
    pipeline: StrategyPipelineSpec,
    liveWeightsBps: number[],
    stepUpToken?: string,
  ) {
    if (core.mode !== "ready") return;
    if (cluster === "mainnet-beta" && !status?.mainnetEnabled) {
      setError(
        status?.mainnetGateNote || t("Mainnet mining is not enabled yet."),
      );
      return;
    }
    if (!selectedWalletId) {
      setError(t("Create a Mining wallet in Wallets first."));
      navigate("wallets/accounts");
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const everyN = Math.max(1, Math.min(6, pipeline.schedule.everyN || 1));
      const durationHours = Math.max(1, pipeline.schedule.durationHours || 4);
      const count = Math.max(1, Math.round((durationHours * 6) / everyN));
      const perRound = Math.max(0.01, pipeline.sizing.perRoundSol || 0.05);
      const depositSol = +(perRound * count).toFixed(4);
      const wallet = wallets.find((w) => w.id === selectedWalletId);
      const created = await createMiningSession(
        core,
        {
          walletId: selectedWalletId,
          walletHandle: wallet?.handle ?? "",
          cluster,
          strategyId: `pipeline:${pipeline.id}`,
          mode: "auto",
          scheduleMode: "every",
          horizonLabel: `${durationHours}h`,
          startMode: "now",
          roundsCount: count,
          perRoundSol: perRound,
          depositSol,
          rollingBudget: true,
          autoClaim: true,
          stopOnReversal: false,
          curve: weightsBpsToCurve80(liveWeightsBps),
          pipeline: pipeline as unknown as Record<string, unknown>,
        },
        stepUpToken,
      );
      await triggerSelfKeeperSweep(core).catch(() => null);
      emitReceipt({
        status: "ok",
        title: `Dynamic pipeline active: ${pipeline.name}`,
        detail: `${created.roundsCount || count}r · ${formatSolFloat(perRound)} SOL/r`,
        showActivity: true,
        category: "fill",
        sound: "fill",
      });
      setStepUpPending(null);
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      navigate("mine");
      setRecordsTab("active");
      await loadState();
    } catch (err) {
      const handled = maybeHandleStepUp(
        err,
        "mining-session",
        (tok) => handleLaunchDynamicPipeline(pipeline, liveWeightsBps, tok),
        stepUpToken,
      );
      if (!handled) {
        const msg = err instanceof Error ? err.message : String(err);
        emitReceipt({
          status: classifyReceiptErrorStatus(msg),
          title: "Dynamic pipeline failed",
          detail: msg,
        });
      }
    } finally {
      setBusy(false);
    }
  }

  function handleSplitPointerDown(e: React.PointerEvent<HTMLDivElement>) {
    if (chartExpanded) return;
    e.preventDefault();
    const host = chartPaneHostRef.current;
    const startY = e.clientY;
    const startHeight =
      displayPrefs.chartHeightPx ??
      (host ? Math.round(host.getBoundingClientRect().height) : 340);
    setDraggingSplit(true);
    let latestH = startHeight;
    const onMove = (ev: PointerEvent) => {
      latestH = Math.max(
        220,
        Math.min(560, Math.round(startHeight + (ev.clientY - startY))),
      );
      setDisplayPrefs((prev) => ({ ...prev, chartHeightPx: latestH }));
    };
    const onUp = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("pointercancel", onUp);
      setDraggingSplit(false);
      updateDisplayPrefs({ chartHeightPx: latestH });
    };
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onUp);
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

  function openAutomateDialog(strategyId?: string, bucketsBps?: number[]) {
    const targetId = strategyId?.trim() || presetId;
    const curatedNames: Record<string, string> = {
      center: "Center Shield",
      wide: "Balanced Wide",
      trend_up: "Bull Tilt",
      trend_down: "Bear Tilt",
      tails: "Breakout Tails",
      "auto-fit": "Auto-Fit",
      "top10-roi-live": "Top 10 ROI (Live)",
    };
    const presetLabel =
      savedStrategies.find((s) => s.id === targetId)?.name ??
      presets.find((p) => p.id === targetId)?.name ??
      curatedNames[targetId] ??
      targetId;
    setAutoStrategyId(strategyId?.trim() || null);
    setAutoBucketsBps(
      Array.isArray(bucketsBps) && bucketsBps.length === 5
        ? [...bucketsBps]
        : null,
    );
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
    const activeStrategyId = autoStrategyId || presetId;
    const curveHint = autoBucketsBps
      ? ` [${autoBucketsBps.map((w) => Math.round(w / 100)).join("/")}%]`
      : "";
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
          name: autoName.trim() || `Mining · ${activeStrategyId}`,
          goalDomain: "mining",
          goalObjective: `Automate ${activeStrategyId}${curveHint} mining (${amountStr} SOL)`,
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
            personaId: autoExecMode === "standalone" ? undefined : "miner",
            skillIds:
              autoExecMode === "standalone"
                ? []
                : [
                    "wen-btc-10m-regime",
                    "wen-range-ev-calc",
                    "wen-onchain-pool-inspector",
                  ],
            strategyId: activeStrategyId,
          },
          constraints: {
            stopOnReversal: false,
            cooldownSec: 30,
            maxSpendLamports:
              parsedAmount > 0
                ? Math.max(10_000_000, Math.round(parsedAmount * 1e9))
                : undefined,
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
    playTradingSound("reveal", displayPrefsRef.current.soundMode);
    pushToast({
      tone: "warn",
      title: `Round #${curSlot} Reveal Open`,
      detail: "Your committed entry is ready to reveal",
      roundSlot: curSlot,
      category: "alert",
      durationMs: 10_000,
    });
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

  const shortcutActionsRef = useRef<{
    applySmart: () => void;
    submitPrimary: () => void;
    revealOrClaim: () => void;
  }>({
    applySmart: () => {},
    submitPrimary: () => {},
    revealOrClaim: () => {},
  });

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
        setDisplayOpen(false);
        setAlertsOpen(false);
        return;
      }
      if (anyModalOpen) return;
      // Shift+1..5 switches curve preset directly on #mine (e.code first for non-US keyboard layouts)
      if (e.shiftKey && subRoute === "mine") {
        const codeIdx = [
          "Digit1",
          "Digit2",
          "Digit3",
          "Digit4",
          "Digit5",
        ].indexOf(e.code);
        const shiftIdx = ["!", "@", "#", "$", "%"].indexOf(e.key);
        const digitIdx = ["1", "2", "3", "4", "5"].indexOf(e.key);
        const idx =
          codeIdx >= 0 ? codeIdx : shiftIdx >= 0 ? shiftIdx : digitIdx;
        if (idx >= 0 && presets[idx]) {
          e.preventDefault();
          applyPreset(presets[idx]);
          setNotice(`Curve: ${presets[idx].name}`);
          return;
        }
      }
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
      if (
        subRoute === "mine" &&
        e.shiftKey &&
        (e.key === "s" || e.key === "S")
      ) {
        e.preventDefault();
        shortcutActionsRef.current.applySmart();
        return;
      }
      if (
        subRoute === "mine" &&
        e.shiftKey &&
        (e.key === "m" || e.key === "M")
      ) {
        e.preventDefault();
        shortcutActionsRef.current.submitPrimary();
        return;
      }
      if (
        subRoute === "mine" &&
        !e.shiftKey &&
        (e.key === "r" || e.key === "R")
      ) {
        e.preventDefault();
        shortcutActionsRef.current.revealOrClaim();
        return;
      }
      if (
        subRoute === "mine" &&
        !e.shiftKey &&
        (e.key === "m" || e.key === "M")
      ) {
        e.preventDefault();
        setMobileView("mine");
        handleComposerTabChange("mine");
        requestAnimationFrame(() => {
          const amtInput = document.querySelector<HTMLInputElement>(
            ".fased-mine-root .mine-amount-input, .fased-mine-root .wrx-amount-input",
          );
          if (amtInput) {
            amtInput.focus();
            amtInput.select();
          }
        });
        return;
      }
      if (subRoute === "mine" && (e.key === "c" || e.key === "C")) {
        e.preventDefault();
        setMobileView("mine");
        handleComposerTabChange("claim");
        return;
      }
      if (subRoute === "mine" && (e.key === "f" || e.key === "F")) {
        e.preventDefault();
        setChartExpanded((v) => !v);
        return;
      }
      if (!e.shiftKey && (e.key === "s" || e.key === "S")) {
        e.preventDefault();
        const order: SoundMode[] = ["all", "important", "muted"];
        const curIdx = order.indexOf(displayPrefsRef.current.soundMode);
        const nextMode = order[(curIdx + 1) % order.length];
        updateDisplayPrefs({ soundMode: nextMode });
        if (nextMode !== "muted") {
          playTradingSound("fill", nextMode, { force: true });
        }
        setNotice(
          `Sound: ${nextMode === "all" ? "All cues" : nextMode === "important" ? "Key alerts only" : "Muted"}`,
        );
        return;
      }
      if (e.key === "?") {
        e.preventDefault();
        setDisplayOpen(false);
        setAlertsOpen(false);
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
    subRoute,
    presets,
    handleComposerTabChange,
    updateDisplayPrefs,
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
  const walletDraining = Boolean(currentWallet?.policy?.draining);
  const scopedMiningTasks = useMemo(() => {
    if (!selectedWalletId) return miningTasks;
    const handle = currentWallet?.handle?.trim();
    return miningTasks.filter((tk) => {
      const bound = tk.executionBinding?.walletHandle?.trim();
      if (!bound) return true;
      return (
        bound === selectedWalletId || (Boolean(handle) && bound === handle)
      );
    });
  }, [miningTasks, selectedWalletId, currentWallet?.handle]);
  const activeMiningTaskCount = scopedMiningTasks.filter(
    (tk) => tk.status === "active",
  ).length;
  const activeSessionsCount = useMemo(
    () => (status?.sessions ?? []).filter((s) => s.status === "active").length,
    [status?.sessions],
  );
  const recorderHealthy =
    Boolean(lifecycle?.recorder?.running) && !lifecycle?.recorder?.stale;
  const candlesAreStale = candleFeedMeta.fixture
    ? false
    : Boolean(candleFeedMeta.stale) ||
      Boolean(lifecycle?.recorder?.stale) ||
      (candlesObservedAtMs !== null &&
        feedClockMs - candlesObservedAtMs >
          (recorderHealthy ? 35_000 : 12_000));

  const round = useMemo(() => {
    const base = status?.round;
    if (!base) return undefined;
    if (candleFeedMeta.fixture) return base;
    if (candlesAreStale) {
      if (
        base.markPriceUsd > 0 &&
        !lifecycle?.recorder?.stale &&
        !candleFeedMeta.stale
      ) {
        return base;
      }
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
  }, [
    status?.round,
    candleFeedMeta,
    candlesAreStale,
    lifecycle?.recorder?.stale,
  ]);

  const refreshOracleStatus = useCallback(async () => {
    setOracleLoading(true);
    setOracleError("");
    try {
      const next = await fetchMiningOracleStatus(core, cluster);
      setOracleStatus(next);
    } catch (err) {
      setOracleError(err instanceof Error ? err.message : String(err));
    } finally {
      setOracleLoading(false);
    }
  }, [core, cluster]);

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
  const revealUntilStr = formatRevealTime(selfKeeper?.nextRevealAt);

  // Distinct claimable rounds + staking BTC (accurate badge count matching WEN)
  const claimBadgeCount = useMemo(() => {
    const slots = new Set<number>();
    for (const c of portfolio?.claimItems ?? []) {
      if (
        (!c.solClaimed && Number(c.solLamports) > 0) ||
        Number(c.vestedSatAtoms) > 0 ||
        (!c.btcClaimed &&
          (Number(c.btcAtoms) > 0 || Number(c.escapeSolLamports ?? 0) > 0))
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
  const telemetryStale =
    telemetryOnline && (candlesAreStale || Boolean(lifecycle?.recorder?.stale));

  const mineStatusItems = useMemo<StatusDotItem[]>(() => {
    const coreBase =
      lifecycle?.stage === "inactive"
        ? `${t("Core")} · ${t("Paused")}`
        : !telemetryOnline
          ? `${t("Core")} · ${t("Offline")}`
          : telemetryStale
            ? `${t("Core")} · ${t("Reconnecting")}`
            : `${t("Core")} · ${t(core.connection?.location === "remote" ? "Remote" : "Local")} ${t("Connected")}`;
    const coreTooltip = lifecycle
      ? `${coreBase} · Price feed: ${lifecycle.recorder?.running ? (lifecycle.recorder?.stale ? "Stale" : "On") : "Off"} (${lifecycle.recorder?.activeFeed || "idle"}, ${lifecycle.recorder?.barsStored ?? 0} bars)`
      : coreBase;
    const items: StatusDotItem[] = [
      {
        id: "core",
        label: t("Core"),
        tone:
          core.mode === "error"
            ? "danger"
            : lifecycle?.stage === "inactive" ||
                !telemetryOnline ||
                telemetryStale
              ? "warn"
              : "ok",
        tooltip: coreTooltip,
        alertText:
          lifecycle?.stage === "inactive"
            ? t("Paused")
            : !telemetryOnline
              ? t("Offline")
              : telemetryStale
                ? t("Reconnecting")
                : undefined,
        onClick: () => openSettingsModal("instance"),
      },
    ];
    if (
      lifecycle &&
      (!lifecycle.recorder?.running || lifecycle.recorder?.stale)
    ) {
      items.push({
        id: "price-feed",
        label: t("Price feed off"),
        tone: "warn",
        tooltip: `Price recorder: ${lifecycle.recorder?.activeFeed || "idle"} (${lifecycle.recorder?.barsStored ?? 0} bars)`,
        alertText: lifecycle.recorder?.running
          ? t("Price feed stale")
          : t("Price feed off"),
      });
    }
    if (oracleStatus || (round?.oracleQuorumThreshold ?? 0) > 0) {
      const oracleThreshold = round?.oracleQuorumThreshold ?? 2;
      const oracleOnlineCount = oracleStatus
        ? oracleStatus.online
        : Math.max(round?.oracleOpenVotes ?? 0, round?.oracleCloseVotes ?? 0);
      const oracleTotalCount = oracleStatus?.total ?? oracleThreshold;
      const oracleOk = oracleStatus
        ? oracleStatus.quorumMet
        : Boolean(round?.oracleHealthy);
      items.push({
        id: "oracle",
        label: t("Oracle"),
        tone: oracleOk ? "ok" : "warn",
        tooltip: `${t("Oracle")} · ${oracleOnlineCount}/${oracleTotalCount} ${oracleOk ? t("Online") : t("Degraded")}`,
        alertText: oracleOk ? undefined : t("Oracle degraded"),
        onClick: () => {
          setOracleModalOpen(true);
          void refreshOracleStatus();
        },
      });
    }
    return items;
  }, [
    core.connection?.location,
    core.mode,
    lifecycle,
    openSettingsModal,
    oracleStatus,
    refreshOracleStatus,
    round?.oracleCloseVotes,
    round?.oracleHealthy,
    round?.oracleOpenVotes,
    round?.oracleQuorumThreshold,
    t,
    telemetryOnline,
    telemetryStale,
  ]);
  const mineStatusRail = useMemo(
    () => <StatusDotRail items={mineStatusItems} />,
    [mineStatusItems],
  );

  // Real Top-10 ROI Smart Money A–E skew from leaderboardAllTime/leaderboard24h (never silently reading missing keys!)
  const smartMoneyWeightsBps = useMemo(() => {
    const raw = [0, 0, 0, 0, 0];
    const topPool =
      leaderboard?.windows?.all?.winners ??
      leaderboard?.winners ??
      leaderboard?.windows?.["24h"]?.winners ??
      [];
    const top10 = [...topPool]
      .sort(
        (a, b) =>
          (b.roiBps ?? -Infinity) - (a.roiBps ?? -Infinity) ||
          b.earnedSat - a.earnedSat,
      )
      .slice(0, 10);
    const topSet = new Set(top10.map((m) => m.address));
    const allRounds = [
      ...(leaderboard?.rounds ?? []),
      ...(leaderboard?.roundsArchive ?? []),
    ];
    for (const r of allRounds) {
      for (const m of r.miners ?? []) {
        if (!topSet.has(m.address)) continue;
        if (m.rangeStakeSol && m.rangeStakeSol.length === 5) {
          for (let b = 0; b < 5; b++) {
            raw[b] += Math.max(0, Number(m.rangeStakeSol[b] ?? 0));
          }
        } else if (
          typeof m.favoriteRange === "number" &&
          m.favoriteRange >= 0 &&
          m.favoriteRange <= 4
        ) {
          raw[m.favoriteRange] += Math.max(0.01, m.committedSol);
        }
      }
    }
    if (raw.reduce((a, b) => a + b, 0) <= 0) {
      for (const m of top10) {
        if (m.rangeStakeSol && m.rangeStakeSol.length === 5) {
          for (let b = 0; b < 5; b++) {
            raw[b] += Math.max(0, Number(m.rangeStakeSol[b] ?? 0));
          }
        } else if (
          typeof m.favoriteRange === "number" &&
          m.favoriteRange >= 0 &&
          m.favoriteRange <= 4
        ) {
          raw[m.favoriteRange] += Math.max(1, m.rounds);
        }
      }
    }
    const sourceIsTop10 = raw.reduce((a, b) => a + b, 0) > 0;
    if (!sourceIsTop10) {
      if (pulseHitRates.length === 5 && pulseHitRates.some((v) => v > 0)) {
        for (let i = 0; i < 5; i++) {
          raw[i] = Math.max(0, Number(pulseHitRates[i] ?? 0));
        }
      } else {
        const winCounts =
          leaderboard?.windows?.["24h"]?.winningRangeCounts ??
          leaderboard?.winningRangeCounts ??
          [];
        for (let i = 0; i < 5; i++) {
          raw[i] = Math.max(0, Number(winCounts[i] ?? 0));
        }
      }
    }
    const rawSum = raw.reduce((a, b) => a + b, 0);
    if (rawSum > 0) {
      const hasMajor = raw.some((v) => v / rawSum >= 0.05);
      if (hasMajor) {
        for (let i = 0; i < 5; i++) {
          if (raw[i] > 0 && raw[i] / rawSum < 0.05) raw[i] = 0;
        }
      }
    }
    const sum = raw.reduce((a, b) => a + b, 0);
    if (sum <= 0) {
      return {
        weights: [1000, 2000, 4000, 2000, 1000],
        fromTop10: false,
      };
    }
    const activeIdx = [0, 1, 2, 3, 4].filter((i) => raw[i] > 0);
    const floorPerActive = activeIdx.length <= 1 ? 0 : 500;
    const distributable = 10000 - activeIdx.length * floorPerActive;
    const exact = raw.map((v) =>
      v > 0 ? floorPerActive + (v / sum) * distributable : 0,
    );
    const floors = exact.map((v) => Math.floor(v));
    let rem = 10000 - floors.reduce((a, b) => a + b, 0);
    const order = [...activeIdx].sort(
      (a, b) => exact[b] - floors[b] - (exact[a] - floors[a]),
    );
    for (let k = 0; k < order.length && rem > 0; k++) {
      floors[order[k]] += 1;
      rem--;
    }
    return { weights: floors, fromTop10: sourceIsTop10 };
  }, [leaderboard, pulseHitRates]);

  const handleApplySmartCurve = useCallback(() => {
    const nRounds = Math.max(1, roundsCount);
    const depLamports = parseDecimalToLamports(amountStr);
    const perRoundLamports =
      depLamports !== null && depLamports > 0n
        ? depLamports / BigInt(nRounds)
        : null;
    const fitted =
      perRoundLamports !== null && perRoundLamports >= 10_000_000n
        ? fitAllocationWeightsToBudget(
            smartMoneyWeightsBps.weights,
            perRoundLamports,
          )
        : fitAllocationWeightsToBudget(
            smartMoneyWeightsBps.weights,
            10_000_000n,
          );
    if (
      depLamports !== null &&
      depLamports > 0n &&
      perRoundLamports !== null &&
      perRoundLamports < 10_000_000n
    ) {
      setAmountStr(formatSolChip(10_000_000n * BigInt(nRounds)));
    }
    setPresetId("custom");
    setSelectedBucket(null);
    setWeightsBps(fitted);
    setNotice(
      smartMoneyWeightsBps.fromTop10
        ? "Loaded Top-10 ROI Smart Money A–E skew."
        : "Loaded recent hit-rate A–E skew.",
    );
  }, [amountStr, roundsCount, smartMoneyWeightsBps]);

  const smartActive = useMemo(() => {
    const nRounds = Math.max(1, roundsCount);
    const depLamports = parseDecimalToLamports(amountStr);
    const perRoundLamports =
      depLamports !== null && depLamports > 0n
        ? depLamports / BigInt(nRounds)
        : null;
    const target =
      perRoundLamports !== null && perRoundLamports >= 10_000_000n
        ? fitAllocationWeightsToBudget(
            smartMoneyWeightsBps.weights,
            perRoundLamports,
          )
        : smartMoneyWeightsBps.weights;
    return target.every((w, i) => Math.abs((weightsBps[i] ?? 0) - w) <= 50);
  }, [amountStr, roundsCount, smartMoneyWeightsBps.weights, weightsBps]);

  const hoveredEdgeStats = useMemo(() => {
    const winCounts =
      leaderboard?.windows?.["24h"]?.winningRangeCounts ??
      leaderboard?.winningRangeCounts ??
      [];
    const winTotal = winCounts.reduce((a, b) => a + b, 0);
    const hasPulse =
      pulseHitRates.length === 5 &&
      pulseHitRates.some((v) => typeof v === "number" && v > 0);
    const hitPcts = [0, 1, 2, 3, 4].map((i) =>
      hasPulse &&
      typeof pulseHitRates[i] === "number" &&
      Number.isFinite(pulseHitRates[i])
        ? pulseHitRates[i]
        : winTotal > 0
          ? ((winCounts[i] ?? 0) / winTotal) * 100
          : 20,
    );
    return [0, 1, 2, 3, 4].map((i) => {
      const rawShare = Number(round?.buckets?.[i]?.crowdShare ?? 0.2);
      const poolSharePct = rawShare <= 1 ? rawShare * 100 : rawShare;
      const hitPct = hitPcts[i];
      let expectedRetX = 0;
      for (let w = 0; w < 5; w++) {
        const dist = Math.abs(w - i);
        const factor = dist === 0 ? 0.995 : dist === 1 ? 0.925 : 0.9;
        expectedRetX += (hitPcts[w] / 100) * factor;
      }
      return {
        poolSharePct,
        hitPct,
        edgePct: hitPct - poolSharePct,
        expectedRetX,
      };
    });
  }, [round?.buckets, pulseHitRates, leaderboard]);

  shortcutActionsRef.current = {
    applySmart: handleApplySmartCurve,
    submitPrimary: () => {
      const budgetCheck = computeMiningBudget({
        depositInput: amountStr,
        weightsBps,
        roundsCount: Math.max(1, roundsCount),
        consecutive: scheduleHasConsecutive,
      });
      const balLamports = solToLamportsBig(portfolio?.solBalanceSol ?? 0);
      const livePhaseUpper = String(round?.phase || "COMMIT").toUpperCase();
      const singleCutoffClosed =
        !isScheduledOrMulti &&
        scheduleDraft.startMode === "now" &&
        livePhaseUpper !== "COMMIT";
      if (
        busy ||
        !selectedWalletId ||
        mainnetLocked ||
        Boolean(protoStats?.paused) ||
        singleCutoffClosed ||
        !budgetCheck.valid ||
        budgetCheck.depositLamports > balLamports
      ) {
        return;
      }
      setMobileView("mine");
      handleComposerTabChange("mine");
      void runPrimaryAction();
    },
    revealOrClaim: () => {
      if (busy) return;
      if (selectedWalletId && hasUnrevealedDirect) {
        void handleManualReveal();
        return;
      }
      setMobileView("mine");
      handleComposerTabChange("claim");
    },
  };
  const poolSol = round?.totalPoolSol ?? 0;
  const liveMiners = round?.minerCount ?? 0;
  const activeInnerBps = round?.liveRaceInnerBps || round?.innerBps || 5;
  const activeOuterBps = round?.liveRaceOuterBps || round?.outerBps || 20;

  const openAddMiningWallet = () => {
    try {
      sessionStorage.setItem("fased:wallets:presetRole", "mining");
      sessionStorage.setItem("fased:wallets:presetCluster", cluster);
    } catch {}
    navigate("wallets/accounts");
  };

  // Reordered 1:1 with WEN so keyboard shortcuts 1–5 align left-to-right!
  const navSubTabs: Array<{ id: MineSubRoute; label: string }> = [
    { id: "mine", label: t("Mine") },
    { id: "assets", label: t("Assets") },
    { id: "portfolio", label: t("Portfolio") },
    { id: "stake", label: t("Stake") },
    { id: "strategies", label: t("Strategies") },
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
    const { phase: livePhase, phaseSec } = resolveRoundPhaseCountdown(
      round?.phase,
      countdownSec,
    );
    const isRevealNow = offset === 0 && livePhase === "REVEAL";
    const firstSlot = curSlot > 0 ? curSlot + offset : 0;
    const lastSlot =
      plannedSlots.length > 0
        ? plannedSlots[plannedSlots.length - 1]
        : firstSlot + Math.max(0, roundsCount - 1);
    const heading =
      firstSlot > 0
        ? roundsCount > 1 && lastSlot > firstSlot
          ? `#${firstSlot}–#${lastSlot}`
          : `Round #${firstSlot}`
        : roundsCount > 1
          ? `${roundsCount} rounds`
          : "Next round";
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
          : isRevealNow
            ? `Reveal · ${formatBarCountdown(phaseSec)}`
            : `Cutoff · ${formatBarCountdown(phaseSec)}`;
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
  const mobileNeedsWallet =
    !selectedWalletId && (isLiveFeedRound || roundsCount <= 1);
  const mobileCtaDisabled =
    busy ||
    Boolean(protoStats?.paused) ||
    mainnetLocked ||
    (!mobileNeedsWallet &&
      (walletDraining ||
        !modalBudget.valid ||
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
          : walletDraining
            ? "Wallet Draining"
            : mobileInsufficient
              ? "Insufficient SOL"
              : `Mine · ${mobileDepositLamports ? formatSolHuman(mobileDepositLamports.toString()) : amountStr} SOL →`;

  const isBootstrap =
    protoStats?.phase === 0 &&
    protoStats.source !== "stopped" &&
    protoStats.source !== "gated" &&
    lifecycle?.stage !== "inactive";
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
      className={`wrx fased-mine-root mine-shell is-mine-terminal${draggingSplit ? " is-dragging-split" : ""}`}
      data-corners={displayPrefs.cornerStyle}
      data-font-scale={displayPrefs.fontScale}
      data-layout={displayPrefs.layoutPreset}
      data-contrast={displayPrefs.highContrast ? "high" : "normal"}
      aria-label={t("Mine")}
    >
      <ThemedTooltipLayer />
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
          {lifecycle?.stage === "inactive" ? (
            <button
              type="button"
              className="mine-lifecycle-pill is-primary"
              disabled={busy}
              onClick={() => void handleActivateMining()}
            >
              <Play size={12} aria-hidden="true" />
              <span>{t("Activate Mining")}</span>
            </button>
          ) : lifecycle?.stage === "stopping" ? (
            <>
              <button
                type="button"
                className="mine-lifecycle-pill is-warn"
                disabled={busy}
                onClick={() => void openStopMiningModal()}
              >
                <Square size={11} aria-hidden="true" />
                <span>{t("Draining")}…</span>
              </button>
              <button
                type="button"
                className="mine-lifecycle-pill"
                disabled={busy}
                onClick={() => void handleResumeMining()}
              >
                <Play size={12} aria-hidden="true" />
                <span>{t("Resume")}</span>
              </button>
            </>
          ) : (
            lifecycle && (
              <button
                type="button"
                className="mine-lifecycle-pill"
                disabled={busy}
                title="Reconcile positions and stop mining"
                onClick={() => void openStopMiningModal()}
              >
                <Square size={11} aria-hidden="true" />
                <span>{t("Stop Mining")}</span>
              </button>
            )
          )}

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
            className={`mine-icon-pill${activeMiningTaskCount > 0 ? " is-active" : ""}`}
            aria-label="Mining tasks"
            title="Mining Tasks"
            onClick={() => setAutomationModalOpen(true)}
          >
            <Zap size={14} aria-hidden="true" />
            {activeMiningTaskCount > 0 && (
              <>
                <i className="mine-icon-dot" aria-hidden="true" />
                <em className="mine-icon-count">{activeMiningTaskCount}</em>
              </>
            )}
          </button>

          {lifecycle?.walletBound &&
            lifecycle?.usingPublicFallback &&
            !lifecycle?.rpcVerified && (
              <button
                type="button"
                className="mine-lifecycle-pill is-warn"
                title="Set a dedicated Solana RPC endpoint in Wallets"
                onClick={() => navigate("wallets/accounts")}
              >
                <span>{t("RPC: Public · Set in Wallets →")}</span>
              </button>
            )}

          {currentWallet ? (
            <div className="mine-wallet-anchor" ref={walletMenuRef}>
              <button
                type="button"
                className="mine-wallet-pill"
                aria-label="Mining wallet"
                aria-expanded={walletMenuOpen}
                title={`${currentWallet.name} (${shortAddr(currentWallet.publicKey)})`}
                onClick={() => {
                  setWalletMenuOpen((v) => !v);
                  setDisplayOpen(false);
                  setAlertsOpen(false);
                }}
              >
                <Wallet size={13} aria-hidden="true" />
                <span className="mine-wallet-addr">
                  {currentWallet.name || shortAddr(currentWallet.publicKey)}
                </span>
                <span className="mine-wallet-bal">
                  {(portfolio?.solBalanceSol ?? 0).toFixed(2)} SOL
                </span>
                {walletDraining && (
                  <span className="mine-wallet-draining-chip">Draining</span>
                )}
                <ChevronDown size={12} aria-hidden="true" />
              </button>
              {walletMenuOpen && (
                <div
                  className="mine-wallet-menu"
                  role="menu"
                  aria-label="Mining wallets"
                >
                  {wallets.map((w) => {
                    const active = w.id === selectedWalletId;
                    const satBal =
                      staking?.walletSatBalance ?? portfolio?.satBalance ?? 0;
                    return (
                      <button
                        key={w.id}
                        type="button"
                        role="menuitemradio"
                        aria-checked={active}
                        className={`mine-wallet-menu-item${active ? " is-active" : ""}`}
                        onClick={() => selectMiningWallet(w.id)}
                      >
                        <span className="mine-wallet-menu-name">
                          <strong>
                            {w.name}
                            {w.policy?.draining && (
                              <em className="mine-wallet-draining-chip">
                                Draining
                              </em>
                            )}
                          </strong>
                          <code>
                            {shortAddr(w.publicKey)}
                            {active && portfolio
                              ? ` · ${portfolio.solBalanceSol.toFixed(2)} SOL${
                                  satBal > 0
                                    ? ` · ${formatSatFloat(satBal, { compact: true })} WENSAT`
                                    : ""
                                }`
                              : ""}
                          </code>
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
                      <span>{t("Limits")}</span>
                    </span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="mine-wallet-menu-item"
                    onClick={() => {
                      setWalletMenuOpen(false);
                      openAddMiningWallet();
                    }}
                  >
                    <span className="mine-wallet-menu-action">
                      <Plus size={13} aria-hidden="true" />
                      <span>{t("+ Add Mining Wallet")}</span>
                    </span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="mine-wallet-menu-item"
                    onClick={() => {
                      setWalletMenuOpen(false);
                      navigate("wallets/accounts");
                    }}
                  >
                    <span className="mine-wallet-menu-action">
                      <ExternalLink size={13} aria-hidden="true" />
                      <span>{t("Open in Wallets")}</span>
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

          <div className="wrx-alerts-wrap" ref={alertsMenuRef}>
            <button
              type="button"
              className={`icon-btn wrx-alerts-btn${alertsOpen ? " is-active" : ""}`}
              aria-label="Mining alerts history"
              aria-expanded={alertsOpen}
              title="Alerts & trade history"
              onClick={() => {
                setAlertsOpen((v) => !v);
                setDisplayOpen(false);
                setWalletMenuOpen(false);
              }}
            >
              <Bell size={14} aria-hidden="true" />
              {unreadAlertCount > 0 && (
                <i className="wrx-unread-dot" aria-hidden="true" />
              )}
            </button>
            {alertsOpen && (
              <div
                className="wrx-alerts-popover"
                role="dialog"
                aria-label="Mining alerts history"
              >
                <div className="wrx-ap-head">
                  <strong>Alerts</strong>
                  <div className="wrx-ap-tabs" role="tablist">
                    {(
                      [
                        ["all", "All"],
                        ["fill", "Fills"],
                        ["claim", "Claims"],
                        ["alert", "Signals"],
                      ] as const
                    ).map(([cat, label]) => (
                      <button
                        key={cat}
                        type="button"
                        role="tab"
                        aria-selected={alertsFilter === cat}
                        className={alertsFilter === cat ? "is-active" : ""}
                        onClick={() => setAlertsFilter(cat)}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                  {alertHistory.length > 0 && (
                    <button
                      type="button"
                      className="wrx-ap-clear"
                      onClick={() => {
                        setAlertHistory([]);
                        saveAlertHistory(walletOwner, []);
                      }}
                    >
                      Clear
                    </button>
                  )}
                </div>
                <div className="wrx-ap-list">
                  {(() => {
                    const filtered =
                      alertsFilter === "all"
                        ? alertHistory
                        : alertHistory.filter(
                            (x) => x.category === alertsFilter,
                          );
                    if (filtered.length === 0) {
                      return (
                        <p className="wrx-ap-empty">No recent mining alerts.</p>
                      );
                    }
                    return filtered.map((entry) => {
                      const vis = resolveAlertVisualMeta(entry);
                      return (
                        <div
                          key={entry.id}
                          className={`wrx-ap-item is-${entry.tone}`}
                        >
                          <ActionGlyph
                            kind={vis.icon}
                            tone={vis.tone}
                            size={12}
                          />
                          <div className="wrx-ap-copy">
                            <div className="wrx-ap-row">
                              <b>{entry.title}</b>
                              <span className="wrx-ap-age">
                                {formatAlertAge(entry.at)}
                              </span>
                            </div>
                            {entry.detail && (
                              <span className="wrx-ap-detail">
                                {entry.detail}
                              </span>
                            )}
                            {(entry.roundSlot || entry.txSig) && (
                              <div className="wrx-ap-links">
                                {entry.roundSlot && (
                                  <button
                                    type="button"
                                    className="wrx-ap-link"
                                    onClick={() => {
                                      setAlertsOpen(false);
                                      navigate("mine");
                                      if (entry.category === "claim") {
                                        setMobileView("mine");
                                        handleComposerTabChange("claim");
                                      } else {
                                        handleInspectUserRound(
                                          Number(entry.roundSlot),
                                        );
                                      }
                                    }}
                                  >
                                    #{entry.roundSlot} →
                                  </button>
                                )}
                                {entry.txSig && (
                                  <a
                                    className="wrx-ap-link"
                                    href={`https://solscan.io/tx/${encodeURIComponent(entry.txSig)}${cluster === "devnet" ? "?cluster=devnet" : ""}`}
                                    target="_blank"
                                    rel="noreferrer"
                                  >
                                    Tx ↗
                                  </a>
                                )}
                              </div>
                            )}
                          </div>
                        </div>
                      );
                    });
                  })()}
                </div>
              </div>
            )}
          </div>

          <div className="wrx-display-wrap" ref={displayMenuRef}>
            <button
              type="button"
              className={`icon-btn wrx-display-btn${displayOpen ? " is-active" : ""}`}
              aria-label="Terminal display settings"
              aria-expanded={displayOpen}
              title="Display & layout"
              onClick={() => {
                setDisplayOpen((v) => !v);
                setAlertsOpen(false);
                setWalletMenuOpen(false);
              }}
            >
              <Monitor size={14} aria-hidden="true" />
            </button>
            {displayOpen && (
              <div
                className="wrx-display-popover"
                role="dialog"
                aria-label="Terminal display settings"
              >
                <div className="wrx-dp-head">
                  <strong>Display</strong>
                  <button
                    type="button"
                    className="wrx-dp-reset"
                    onClick={() => {
                      updateDisplayPrefs({
                        ...DEFAULT_MINE_DISPLAY_PREFS,
                        soundMode: displayPrefs.soundMode,
                      });
                      setDisplayOpen(false);
                      pushToast({
                        tone: "info",
                        title: "Layout reset to Standard",
                        record: false,
                        durationMs: 2500,
                      });
                    }}
                  >
                    Reset layout
                  </button>
                </div>

                <div className="wrx-dp-row">
                  <span>Text size</span>
                  <div className="wrx-dp-seg" role="group">
                    {(
                      [
                        ["compact", "90%"],
                        ["default", "100%"],
                        ["large", "112%"],
                      ] as [FontScalePref, string][]
                    ).map(([val, label]) => (
                      <button
                        key={val}
                        type="button"
                        aria-pressed={displayPrefs.fontScale === val}
                        onClick={() => updateDisplayPrefs({ fontScale: val })}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="wrx-dp-row">
                  <span>Corners</span>
                  <div className="wrx-dp-seg" role="group">
                    {(
                      [
                        ["sharp", "Sharp"],
                        ["soft", "Soft"],
                      ] as [CornerStylePref, string][]
                    ).map(([val, label]) => (
                      <button
                        key={val}
                        type="button"
                        aria-pressed={displayPrefs.cornerStyle === val}
                        onClick={() => updateDisplayPrefs({ cornerStyle: val })}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="wrx-dp-row">
                  <span>Layout</span>
                  <div className="wrx-dp-seg" role="group">
                    {(
                      [
                        ["default", "Default"],
                        ["flipped", "Flipped"],
                        ["pro", "Pro"],
                      ] as [LayoutPresetPref, string][]
                    ).map(([val, label]) => (
                      <button
                        key={val}
                        type="button"
                        aria-pressed={displayPrefs.layoutPreset === val}
                        onClick={() =>
                          updateDisplayPrefs({ layoutPreset: val })
                        }
                      >
                        {t(label)}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="wrx-dp-row">
                  <span>Sound</span>
                  <div className="wrx-dp-seg" role="group">
                    {(
                      [
                        ["all", "All"],
                        ["important", "Key"],
                        ["muted", "Muted"],
                      ] as [SoundMode, string][]
                    ).map(([val, label]) => (
                      <button
                        key={val}
                        type="button"
                        aria-pressed={displayPrefs.soundMode === val}
                        onClick={() => {
                          updateDisplayPrefs({ soundMode: val });
                          if (val !== "muted") {
                            playTradingSound("fill", val, { force: true });
                          }
                        }}
                      >
                        {label}
                      </button>
                    ))}
                    <button
                      type="button"
                      className="wrx-dp-mini-btn"
                      title="Play test sound"
                      onClick={() => {
                        playTradingSound(
                          "win",
                          displayPrefs.soundMode === "muted"
                            ? "all"
                            : displayPrefs.soundMode,
                          { force: true },
                        );
                        pushToast({
                          tone: "info",
                          title: "Test",
                          record: false,
                          durationMs: 2200,
                        });
                      }}
                    >
                      Test
                    </button>
                  </div>
                </div>

                <div className="wrx-dp-toggles">
                  <button
                    type="button"
                    className="wrx-dp-toggle-row"
                    role="switch"
                    aria-checked={displayPrefs.showPreviewBands}
                    onClick={() =>
                      updateDisplayPrefs({
                        showPreviewBands: !displayPrefs.showPreviewBands,
                      })
                    }
                  >
                    <span>{t("Curve preview bands")}</span>
                    <span
                      className={`wrx-dp-switch${displayPrefs.showPreviewBands ? " is-on" : ""}`}
                      aria-hidden="true"
                    />
                  </button>

                  <button
                    type="button"
                    className="wrx-dp-toggle-row"
                    role="switch"
                    aria-checked={displayPrefs.showHitBar}
                    onClick={() =>
                      updateDisplayPrefs({
                        showHitBar: !displayPrefs.showHitBar,
                      })
                    }
                  >
                    <span>{t("10m hit bar")}</span>
                    <span
                      className={`wrx-dp-switch${displayPrefs.showHitBar ? " is-on" : ""}`}
                      aria-hidden="true"
                    />
                  </button>

                  <button
                    type="button"
                    className="wrx-dp-toggle-row"
                    role="switch"
                    aria-checked={displayPrefs.highContrast}
                    onClick={() =>
                      updateDisplayPrefs({
                        highContrast: !displayPrefs.highContrast,
                      })
                    }
                  >
                    <span>High contrast</span>
                    <span
                      className={`wrx-dp-switch${displayPrefs.highContrast ? " is-on" : ""}`}
                      aria-hidden="true"
                    />
                  </button>
                </div>
              </div>
            )}
          </div>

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
              aria-label="Satcoin — Select asset"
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
          {(() => {
            const w24 = leaderboard?.windows?.["24h"] ?? null;
            const vol24h =
              typeof w24?.volumeSol === "number" &&
              Number.isFinite(w24.volumeSol)
                ? w24.volumeSol
                : typeof protoStats?.volume24hSol === "number" &&
                    Number.isFinite(protoStats.volume24hSol)
                  ? protoStats.volume24hSol
                  : null;
            const win24hBps =
              typeof w24?.avgWinRateBps === "number" &&
              (w24?.roundsCount ?? 0) > 0
                ? w24.avgWinRateBps
                : typeof leaderboard?.avgWinRateBps === "number" &&
                    (leaderboard?.roundsCount ?? 0) > 0
                  ? leaderboard.avgWinRateBps
                  : null;
            const innerBps = round?.liveRaceInnerBps || round?.innerBps || 5;
            const outerBps = round?.liveRaceOuterBps || round?.outerBps || 20;
            return (
              <div className="mine-mobile-stats-strip" aria-label={t("Assets")}>
                <button
                  type="button"
                  className="mine-mobile-stat"
                  onClick={() => navigate("mine/assets")}
                >
                  <span>Pool</span>
                  <b>
                    {round ? `${formatSolFloat(round.totalPoolSol)} SOL` : "—"}
                  </b>
                </button>
                <button
                  type="button"
                  className="mine-mobile-stat"
                  onClick={() => navigate("mine/assets")}
                >
                  <span>24h Vol</span>
                  <b>
                    {vol24h !== null ? `${formatSolFloat(vol24h)} SOL` : "—"}
                  </b>
                </button>
                <button
                  type="button"
                  className="mine-mobile-stat"
                  onClick={() => navigate("mine/assets")}
                >
                  <span>24h Win</span>
                  <b>
                    {win24hBps !== null
                      ? `${(win24hBps / 100).toFixed(1)}%`
                      : "—"}
                  </b>
                </button>
                <button
                  type="button"
                  className="mine-mobile-stat"
                  onClick={() => navigate("mine/assets")}
                >
                  <span>Bounds</span>
                  <b>
                    ±{(innerBps / 100).toFixed(2)}% / ±
                    {(outerBps / 100).toFixed(2)}%
                  </b>
                </button>
              </div>
            );
          })()}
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
              leaderboard={leaderboard}
              change24hPct={change24hPct}
              onOpenMarkets={() => setMarketsOpen(true)}
              onNavigateSub={(sub) => navigate(`mine/${sub}`)}
            />

            <div
              className={`mine-center-col${chartExpanded ? " is-chart-expanded" : ""}`}
            >
              {lifecycle?.stage === "pricing_only" && (
                <section
                  className="mine-stage-banner is-pricing"
                  aria-label="Connect mining wallet and RPC"
                >
                  <div className="mine-stage-copy">
                    <strong>Price Feed Active</strong>
                    <span>
                      Attach a Mining wallet &amp; dedicated Solana RPC to
                      submit rounds.
                    </span>
                  </div>
                  <div className="mine-stage-actions">
                    <button
                      type="button"
                      className="wt-btn-soft mine-stage-btn"
                      onClick={() => navigate("wallets/accounts")}
                    >
                      {t("Open in Wallets")}
                    </button>
                    <button
                      type="button"
                      className="wrx-primary mine-stage-cta"
                      onClick={() => openAddMiningWallet()}
                    >
                      <Plus size={13} aria-hidden="true" />
                      <span>Add Mining Wallet</span>
                    </button>
                  </div>
                </section>
              )}
              {status?.newsShock?.active && (
                <section
                  className={`mine-stage-banner is-news-shock${status.newsShock.severity === "critical" ? " is-critical" : ""}`}
                  role="status"
                  aria-label={t("News shock guard")}
                >
                  <div className="mine-stage-copy">
                    <strong>
                      {t("News shock guard")} ·{" "}
                      {status.newsShock.action === "wide"
                        ? t("Wide defensive mode")
                        : t("Auto-mining paused")}
                    </strong>
                    <span>
                      {status.newsShock.headline}
                      {status.newsShock.source
                        ? ` · ${status.newsShock.source}`
                        : ""}
                      {status.newsShock.expiresAt > 0
                        ? ` · ${new Date(
                            status.newsShock.expiresAt * 1000,
                          ).toLocaleTimeString([], {
                            hour: "2-digit",
                            minute: "2-digit",
                          })}`
                        : ""}
                    </span>
                  </div>
                </section>
              )}
              {isBootstrap && protoStats && (
                <section
                  className="wrx-bootstrap-banner"
                  aria-label="LP bootstrap progress"
                >
                  <div className="wrx-bootstrap-banner-head">
                    <strong>LP Bootstrap</strong>
                    <div className="wrx-bootstrap-banner-pills">
                      {(protoStats.boostBudgetSat ?? 0) > 0 && (
                        <span>
                          {protoStats.boostMultiplier ?? 24}× Boost{" "}
                          <b>
                            {(() => {
                              const budget = protoStats.boostBudgetSat ?? 0;
                              const rem = Math.max(
                                0,
                                budget - (protoStats.boostAwardedSat ?? 0),
                              );
                              const retired = Boolean(
                                (protoStats as { boostRetired?: boolean })
                                  .boostRetired,
                              );
                              return retired || rem <= 0
                                ? "Retired"
                                : `${formatSatFloat(rem, { compact: true })} WENSAT left`;
                            })()}
                          </b>
                        </span>
                      )}
                      <span>
                        Vesting{" "}
                        <b>
                          {Math.round((protoStats.tgeBps ?? 1000) / 100)}% +{" "}
                          {(() => {
                            const vSec =
                              protoStats.vestingDurationSec ?? 2592000;
                            if (vSec >= 86400) {
                              return `${Math.round(vSec / 86400)}d`;
                            }
                            if (vSec >= 3600) {
                              return `${Math.round(vSec / 3600)}h`;
                            }
                            return `${Math.max(1, Math.round(vSec / 60))}m`;
                          })()}
                        </b>
                      </span>
                    </div>
                  </div>
                  <div className="wrx-bootstrap-banner-bars">
                    <label>
                      <span>
                        SOL{" "}
                        <b>
                          {formatSolFloat(protoStats.lpSol)} /{" "}
                          {formatSolFloat(protoStats.lpSolMin)} SOL
                        </b>
                      </span>
                      <progress
                        max={10000}
                        value={Math.round(bootstrapSolPct * 100)}
                        aria-label="Bootstrap SOL target progress"
                      />
                    </label>
                    <label>
                      <span>
                        WENSAT{" "}
                        <b>
                          {formatSatFloat(protoStats.lpSat, { compact: true })}{" "}
                          /{" "}
                          {formatSatFloat(protoStats.lpSatMin, {
                            compact: true,
                          })}
                        </b>
                      </span>
                      <progress
                        max={10000}
                        value={Math.round(bootstrapSatPct * 100)}
                        aria-label="Bootstrap WENSAT target progress"
                      />
                    </label>
                  </div>
                </section>
              )}

              <div ref={chartPaneHostRef} className="mine-chart-pane-host">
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
                  walletOwner={walletOwner}
                  showPreviewBands={displayPrefs.showPreviewBands}
                  onTogglePreviewBands={(next) =>
                    updateDisplayPrefs({ showPreviewBands: next })
                  }
                  showHitBar={displayPrefs.showHitBar}
                  chartHeightPx={
                    chartExpanded ? null : displayPrefs.chartHeightPx
                  }
                  onClaimUserRound={handleClaimUserRound}
                  onInspectUserRound={handleInspectUserRound}
                  onCloneUserRound={handleCloneUserRound}
                  claimBusy={busy}
                  onPriceAlertTriggered={handlePriceAlertTriggered}
                />
              </div>

              {!chartExpanded && (
                <div
                  className={`wrx-split-handle${draggingSplit ? " is-dragging" : ""}`}
                  role="separator"
                  aria-orientation="horizontal"
                  aria-label="Resize chart and positions panes"
                  title="Drag to resize chart · Double-click to reset"
                  onPointerDown={handleSplitPointerDown}
                  onDoubleClick={() =>
                    updateDisplayPrefs({ chartHeightPx: null })
                  }
                >
                  <i aria-hidden="true" />
                </div>
              )}

              {recordsTab !== "active" && !chartExpanded && (
                <MineActiveSessionsStrip
                  sessions={status?.sessions ?? []}
                  currentSlot={round?.roundSlot ?? 0}
                  busy={busy}
                  depositBlocked={Boolean(
                    protoStats?.paused ||
                    protoStats?.bootstrapWinddown ||
                    protoStats?.phase === 2 ||
                    protoStats?.phase === 3,
                  )}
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
                leaderboard={leaderboard}
                sessions={status?.sessions ?? []}
                portfolio={portfolio}
                protocolRounds={leaderboard?.rounds ?? []}
                streak={status?.streak ?? []}
                userWeightsBps={weightsBps}
                cluster={cluster}
                selectedWalletId={selectedWalletId}
                walletOwner={walletOwner}
                onOpenClaim={() => handleComposerTabChange("claim")}
                onSyncArchive={() => void handleSyncWalletArchive()}
                syncingArchive={syncingArchive}
                onPersistJournalNote={(slot, note, tags) =>
                  void handlePersistJournalNote(slot, note, tags)
                }
                busy={busy}
                error={error}
                inspectedRoundSlot={inspectedMarketRound?.roundSlot ?? null}
                highlightedSlot={highlightedSlot}
                resetFocusSeq={recordsResetSeq}
                revealAlertEnabled={revealAlertEnabled}
                onToggleRevealAlert={toggleRevealAlert}
                onRevealRound={() => void handleManualReveal()}
                onRefresh={() => void loadState()}
                onAddWallet={openAddMiningWallet}
                onInspectMarketRound={setInspectedMarketRound}
                onInspectUserRound={handleInspectUserRound}
                onDepositSession={(id, sol) =>
                  void handleSessionAction("deposit", id, sol)
                }
                onStopSession={(id) => void handleSessionAction("stop", id)}
                onCloseSession={(id) => void handleSessionAction("close", id)}
                onClaimAsset={(asset, item) =>
                  void handleClaimAsset(asset, item)
                }
                onClaimAll={(slot?: number, includeStaking?: boolean) =>
                  void handleClaimAll(undefined, {
                    roundSlot: slot,
                    includeStaking,
                  })
                }
                onClaimWinRound={handleClaimUserRound}
                onClonePosition={handleClonePosition}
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

            {displayPrefs.layoutPreset === "pro" && (
              <MineDepthRail
                round={round}
                leaderboard={leaderboard}
                highlightRange={highlightRange}
                onToggleHighlightRange={(idx) =>
                  setHighlightRange((prev) => (prev === idx ? null : idx))
                }
                inspectedRoundSlot={inspectedMarketRound?.roundSlot ?? null}
                onInspectMarketRound={setInspectedMarketRound}
              />
            )}

            <MineComposer
              composerTab={composerTab}
              onComposerTabChange={handleComposerTabChange}
              claimProgress={claimProgress}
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
              smartActive={smartActive}
              smartTooltip={`${smartMoneyWeightsBps.fromTop10 ? "Top 10 ROI" : "Hit History"}: ${smartMoneyWeightsBps.weights.map((w, i) => `${RANGE_LABELS[i]} ${Math.round(w / 100)}%`).join(" · ")} (Shift+S)`}
              onApplySmart={handleApplySmartCurve}
              hoveredEdgeStats={hoveredEdgeStats}
              onPrimarySubmit={() => void runPrimaryAction()}
              onAddWallet={openAddMiningWallet}
              hasUnrevealedEntries={hasUnrevealedDirect}
              onRevealRound={() => void handleManualReveal()}
              onClaimAsset={(asset, item) => void handleClaimAsset(asset, item)}
              onClaimAll={(slot?: number, includeStaking?: boolean) =>
                void handleClaimAll(undefined, {
                  roundSlot: slot,
                  includeStaking,
                })
              }
              onClaimAndStake={() => void handleClaimAndStake()}
              onClaimStakingBtc={() => void handleStakeAction("claim_btc")}
              onCloseNonce={(it) => void handleCloseNonce(it)}
              onReclaimLp={(it) => void handleReclaimLp(it)}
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
              lpPriceNative={protoStats?.lpMarket?.priceNative ?? null}
              lpPriceUsd={protoStats?.lpMarket?.priceUsd ?? null}
              lpTvlUsd={protoStats?.lpMarket?.tvlUsd ?? null}
              lpSol={protoStats?.lpSol ?? 0}
              lpSat={protoStats?.lpSat ?? 0}
              busy={busy}
              notice={notice}
              error={error}
              pulseHitRates={pulseHitRates}
              pinnedRoundSlot={inspectedMarketRound?.roundSlot ?? null}
              onReturnLive={() => setInspectedMarketRound(null)}
              onSelectRound={(slot) => {
                if (slot === null) {
                  setInspectedMarketRound(null);
                  return;
                }
                const r = (leaderboard?.rounds ?? []).find(
                  (x) => x.roundSlot === slot,
                );
                if (r) {
                  setInspectedMarketRound({
                    roundSlot: r.roundSlot,
                    startSec: (r.start ?? 0) > 0 ? r.start : undefined,
                    moveBps: r.moveBps,
                    winningRange: r.winningRange ?? 2,
                    code: r.code,
                    settledAt: (r.settledAt ?? 0) > 0 ? r.settledAt : undefined,
                  });
                } else {
                  setInspectedMarketRound({
                    roundSlot: slot,
                    moveBps: 0,
                    winningRange: 2,
                    code: "C",
                  });
                }
              }}
              onOpenLookup={() => {
                setRecordsTab("rounds");
                setMobileView("activity");
              }}
              onClaimWinRound={handleClaimUserRound}
              activeSessionsCount={activeSessionsCount}
              onOpenMobileActivity={() => {
                setMobileView("activity");
                setRecordsTab("active");
              }}
              walletDraining={walletDraining}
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
                    {!error && mobileInsufficient && (
                      <>
                        {" "}
                        <a
                          className="wrx-inline-swap-link"
                          href="https://jup.ag/swap/USDC-SOL"
                          target="_blank"
                          rel="noreferrer"
                        >
                          Swap USDC → SOL ↗
                        </a>
                      </>
                    )}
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
          <Suspense
            fallback={<div className="mine-subpage-loading">Loading…</div>}
          >
            <MineAssetsPage
              leaderboard={leaderboard}
              stats={protoStats}
              staking={staking}
              portfolio={portfolio}
              round={round}
              cluster={cluster}
              online={telemetryOnline}
              statusRail={mineStatusRail}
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
          </Suspense>
        </div>
      )}

      {subRoute === "strategies" && (
        <div className="mine-subpage-terminal">
          <Suspense
            fallback={<div className="mine-subpage-loading">Loading…</div>}
          >
            <MineStrategiesPage
              presets={presets}
              savedStrategies={savedStrategies}
              currentWeightsBps={weightsBps}
              leaderboard={leaderboard}
              rounds={
                leaderboard?.roundsArchive?.length
                  ? leaderboard.roundsArchive
                  : (leaderboard?.rounds ?? [])
              }
              tenMinCandles={tenMinCandles}
              walletOwner={walletOwner}
              initialPipeline={importedPipeline}
              onConsumeInitialPipeline={() => setImportedPipeline(null)}
              crowdWinPct={
                (leaderboard?.roundsArchive?.length ||
                  leaderboard?.rounds?.length ||
                  leaderboard?.windows?.all?.roundsCount ||
                  0) === 0
                  ? null
                  : leaderboard?.windows?.all?.avgWinRateBps != null
                    ? leaderboard.windows.all.avgWinRateBps / 100
                    : leaderboard?.avgWinRateBps != null
                      ? leaderboard.avgWinRateBps / 100
                      : null
              }
              online={telemetryOnline}
              statusRail={mineStatusRail}
              onSaveStrategy={async (inp) => {
                await saveMiningStrategy(core, inp);
                await loadState();
              }}
              onDeleteStrategy={async (id) => {
                await deleteMiningStrategy(core, id);
                await loadState();
              }}
              onUseInMine={(id, weights, opts) => {
                if (opts) {
                  handleApplyPipelineSignal({
                    weightsBps: [...weights],
                    amount: String(
                      Math.max(0.01, Number(opts.amount ?? "0.1") || 0.1),
                    ),
                    hours: opts.hours ?? 4,
                    cadence: opts.cadence ?? 1,
                    rounds: opts.rounds,
                    sourceLabel: id,
                  });
                  return;
                }
                const matched = presets.some((p) => p.id === id);
                setPresetId(matched ? id : "custom");
                setSelectedBucket(null);
                setWeightsBps([...weights]);
                navigate("mine");
                setNotice("Applied strategy to Mine composer.");
              }}
              onApplyPipelineSignal={handleApplyPipelineSignal}
              onLaunchDynamicPipeline={(pipeline, liveWeights) =>
                handleLaunchDynamicPipeline(pipeline, liveWeights)
              }
              onLaunchTask={(strategyId, bucketsBps) =>
                openAutomateDialog(strategyId, bucketsBps)
              }
              onNavigateMine={() => navigate("mine")}
              onRefresh={() => void loadState()}
            />
          </Suspense>
        </div>
      )}

      {subRoute === "portfolio" && (
        <div className="mine-subpage-terminal">
          <Suspense
            fallback={<div className="mine-subpage-loading">Loading…</div>}
          >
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
              statusRail={mineStatusRail}
              busy={busy}
              claimProgress={claimProgress}
              onClaimAsset={(asset, item) => void handleClaimAsset(asset, item)}
              onClaimAll={(slot?: number, includeStaking?: boolean) =>
                void handleClaimAll(undefined, {
                  roundSlot: slot,
                  includeStaking,
                })
              }
              onClaimAndStake={() => void handleClaimAndStake()}
              onSyncArchive={() => void handleSyncWalletArchive()}
              syncingArchive={syncingArchive}
              onPersistJournalNote={(slot, note, tags) =>
                void handlePersistJournalNote(slot, note, tags)
              }
              onClaimStakingBtc={() => void handleStakeAction("claim_btc")}
              onCloseNonce={(it) => void handleCloseNonce(it)}
              onReclaimLp={(it) => void handleReclaimLp(it)}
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
                handleInspectUserRound(slot);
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
          </Suspense>
        </div>
      )}

      {subRoute === "stake" && (
        <div className="mine-subpage-terminal">
          <Suspense
            fallback={<div className="mine-subpage-loading">Loading…</div>}
          >
            <MineStakePage
              staking={staking}
              fcodState={fcodState}
              activeAsset={activeStakeAsset}
              onAssetChange={setActiveStakeAsset}
              stats={protoStats}
              rounds={
                leaderboard?.roundsArchive?.length
                  ? leaderboard.roundsArchive
                  : (leaderboard?.rounds ?? [])
              }
              btcUsd={
                candleFeedMeta.livePrice > 0
                  ? candleFeedMeta.livePrice
                  : (round?.markPriceUsd ?? null)
              }
              cluster={cluster}
              selectedWalletId={selectedWalletId}
              online={telemetryOnline}
              statusRail={mineStatusRail}
              mainnetLocked={mainnetLocked}
              busy={busy}
              error={error}
              unclaimedSatAtoms={(portfolio?.claimItems ?? []).reduce(
                (acc, c) =>
                  acc +
                  (typeof c.vestedSatAtoms === "string" &&
                  /^[0-9]+$/.test(c.vestedSatAtoms)
                    ? BigInt(c.vestedSatAtoms)
                    : 0n),
                0n,
              )}
              onClaimAndStake={() => void handleClaimAndStake()}
              onStake={(sat, atoms) =>
                void handleStakeAction("stake", sat, atoms)
              }
              onUnstake={(sat, atoms) =>
                void handleStakeAction("unstake", sat, atoms)
              }
              onActivate={() => void handleStakeAction("activate")}
              onClaimBtc={() => void handleStakeAction("claim_btc")}
              uncertain={stakeUncertain}
              onRecover={() => void handleStakeRecover()}
              onFcodDeposit={(amt, atoms) =>
                void handleFcodStakeAction("deposit", amt, atoms)
              }
              onFcodRedeem={(amt, atoms) =>
                void handleFcodStakeAction("redeem", amt, atoms)
              }
              onRefreshStaking={() => {
                const walletAtCall = selectedWalletId;
                if (!walletAtCall) return;
                void fetchMiningStaking(core, cluster, walletAtCall)
                  .then((stk) => {
                    if (stk && selectedWalletIdRef.current === walletAtCall) {
                      setStaking(stk);
                    }
                  })
                  .catch(() => {});
              }}
              onAddWallet={openAddMiningWallet}
              onNavigateMine={() => navigate("mine")}
              autoStakeWensat={Boolean(
                currentWallet?.policy.mining?.autoStakeWensat,
              )}
              onToggleAutoStakeWensat={(next) =>
                void handleToggleAutoStakeWensat(next)
              }
            />
          </Suspense>
        </div>
      )}

      {subRoute === "mine" && (
        <footer
          className="mine-telemetry-bar wrx-telemetry-bar"
          role="region"
          aria-label="Mining status bar"
        >
          {mineStatusRail}
          <span className="wrx-tel-item" title="Live round SOL pool">
            Pool {formatSolFloat(poolSol, { compact: true })} SOL
          </span>
          <span className="wrx-tel-item wrx-tel-hide-md">
            {liveMiners} {liveMiners === 1 ? "miner" : "miners"}
          </span>
          <span className="wrx-tel-group-right">
            {heliusQuota && (
              <button
                type="button"
                className={`wrx-tel-item wrx-tel-quota${heliusQuota.warning80Pct ? " is-warn" : ""}`}
                title={`Solana RPC credits today (${heliusQuota.creditsToday.toLocaleString()}${heliusQuota.dailyCreditBudget ? ` / ${heliusQuota.dailyCreditBudget.toLocaleString()}` : ""}) — open Quotas`}
                onClick={() => openSettingsModal("data")}
              >
                RPC{" "}
                {heliusQuota.creditsToday >= 1000
                  ? `${(heliusQuota.creditsToday / 1000).toFixed(1)}k`
                  : heliusQuota.creditsToday}
                {heliusQuota.dailyCreditBudget
                  ? `/${Math.round(heliusQuota.dailyCreditBudget / 1000)}k`
                  : ""}{" "}
                cr
              </button>
            )}
            {selectedWalletId && claimBadgeCount > 0 && (
              <button
                type="button"
                className="wrx-tel-action mine-tel-action"
                onClick={() => {
                  setComposerTab("claim");
                }}
              >
                Unclaimed {claimBadgeCount}
              </button>
            )}
            <ShellFooterVersion />
          </span>
        </footer>
      )}

      {notice && toastStack.length === 0 && (
        <p className="wrx-toast mine-floating-toast" role="status">
          {notice}
        </p>
      )}

      {toastStack.length > 0 && (
        <div
          className="wrx-toast-stack"
          aria-live="polite"
          aria-label="Mining notifications"
        >
          {toastStack.map((item) => {
            const vis = resolveAlertVisualMeta({
              tone: item.tone,
              title: item.title,
            });
            return (
              <div
                key={item.id}
                className={`wrx-settled-toast wrx-stack-toast is-${item.tone}`}
                role={item.tone === "error" ? "alert" : "status"}
                onMouseEnter={() => pauseToast(item.id)}
                onMouseLeave={() => resumeToast(item.id, item.durationMs)}
              >
                <ActionGlyph kind={vis.icon} tone={vis.tone} size={12} />
                <div className="wrx-toast-copy">
                  <strong>{item.title}</strong>
                  {(item.detail || item.txSignature) && (
                    <span className="wrx-toast-meta">
                      {item.detail && <span>{item.detail}</span>}
                      {item.txSignature && (
                        <a
                          href={`https://solscan.io/tx/${encodeURIComponent(item.txSignature)}${cluster === "devnet" ? "?cluster=devnet" : ""}`}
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
                {item.actionLabel && item.onAction && (
                  <button
                    type="button"
                    className="wrx-primary wrx-toast-cta"
                    onClick={() => {
                      item.onAction?.();
                      dismissToast(item.id);
                    }}
                  >
                    {item.actionLabel}
                  </button>
                )}
                <button
                  type="button"
                  className="wrx-icon wrx-toast-close"
                  aria-label="Dismiss notification"
                  onClick={() => dismissToast(item.id)}
                >
                  ×
                </button>
                <span
                  className="wrx-toast-progress"
                  style={{ animationDuration: `${item.durationMs}ms` }}
                  aria-hidden="true"
                />
              </div>
            );
          })}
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
          title={t("Allocation")}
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
          title={t("Mining markets")}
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
              {(() => {
                const badgeLabel = protoStats?.paused
                  ? "Paused"
                  : protoStats?.phase === 3
                    ? "Wind down"
                    : protoStats?.phase === 2 || round?.phase === "draining"
                      ? "Draining"
                      : isBootstrap
                        ? "Bootstrap"
                        : "Live";
                const isLiveTone =
                  badgeLabel === "Live" || badgeLabel === "Bootstrap";
                return (
                  <span
                    className={`wrx-market-badge ${isLiveTone ? "is-live" : "is-warn"}`}
                  >
                    {badgeLabel}
                  </span>
                );
              })()}
            </button>
          </section>
        </Dialog>
      )}

      {shortcutsOpen && (
        <Dialog
          title={t("Keyboard shortcuts")}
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
              <dt>Switch curve preset (1–5)</dt>
              <dd>
                <kbd>Shift</kbd>+<kbd>1–5</kbd>
              </dd>
            </div>
            <div>
              <dt>Focus Mine composer</dt>
              <dd>
                <kbd>M</kbd>
              </dd>
            </div>
            <div>
              <dt>Submit Mine entry</dt>
              <dd>
                <kbd>Shift</kbd>+<kbd>M</kbd>
              </dd>
            </div>
            <div>
              <dt>Load Smart Money skew</dt>
              <dd>
                <kbd>Shift</kbd>+<kbd>S</kbd>
              </dd>
            </div>
            <div>
              <dt>Reveal / open Claims</dt>
              <dd>
                <kbd>R</kbd>
              </dd>
            </div>
            <div>
              <dt>Open Claims</dt>
              <dd>
                <kbd>C</kbd>
              </dd>
            </div>
            <div>
              <dt>Expand / collapse chart</dt>
              <dd>
                <kbd>F</kbd>
              </dd>
            </div>
            <div>
              <dt>Cycle sound alerts</dt>
              <dd>
                <kbd>S</kbd>
              </dd>
            </div>
            <div>
              <dt>Measure WEN range</dt>
              <dd>
                <kbd>Shift</kbd>+Drag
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
          title={t("Curve strategies")}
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
                <dt>Center</dt>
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
          title={t("Mining rules")}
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
                    <dd>10m · 5 ranges (60s commit cutoff)</dd>
                  </div>
                  <div>
                    <dt>Exact hit</dt>
                    <dd>0.5% fee · full WENSAT &amp; BTC weight</dd>
                  </div>
                  <div>
                    <dt>Incorrect range</dt>
                    <dd>
                      5%–10% deduction (adjacent near-miss keeps pro-rata
                      credit; miss retains 90% SOL)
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
              volatility regimes before every round opens, and commitments are
              non-cancellable once submitted while range crowding stays hidden
              until reveal.
            </p>
            <p>
              During LP Bootstrap, 90% of fees and 50% of minted WENSAT build
              the SOL/WENSAT liquidity pool with no ordinary BTC rewards until
              graduation. Full round WENSAT issuance scales linearly up to the 5
              SOL round pool gate.
            </p>
            <a
              className="mine-link-btn"
              href="https://docs.wen.network/mining"
              target="_blank"
              rel="noreferrer"
            >
              Full settlement rules ↗
            </a>
          </div>
        </Dialog>
      )}

      {saveStratOpen && (
        <Dialog
          title={t("Save allocation")}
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
          title={t("Mining Wallet Limits")}
          className="mine-dialog"
          onClose={() => setWalletPolicyOpen(false)}
        >
          <div className="mine-modal-form">
            {currentWallet && (
              <div className="wt-hairline-table">
                <div className="wt-hairline-row">
                  <span>Wallet</span>
                  <span className="f-mono">
                    {currentWallet.name} ({shortAddr(currentWallet.publicKey)})
                    {walletDraining ? " · Draining" : ""}
                  </span>
                </div>
                <div className="wt-hairline-row">
                  <span>Balance</span>
                  <span>
                    {formatSolFloat(portfolio?.solBalanceSol ?? 0)} SOL
                    {(staking?.walletSatBalance ?? portfolio?.satBalance ?? 0) >
                    0
                      ? ` · ${formatSatFloat(
                          staking?.walletSatBalance ??
                            portfolio?.satBalance ??
                            0,
                          { compact: true },
                        )} WENSAT`
                      : ""}
                  </span>
                </div>
              </div>
            )}

            <div className="mine-automate-grid">
              <div className="mine-field">
                <label htmlFor="pol-round-cap">Max SOL / Round</label>
                <input
                  id="pol-round-cap"
                  className="mine-modal-input"
                  value={policyMaxRoundSol}
                  onChange={(e) => setPolicyMaxRoundSol(e.target.value)}
                />
              </div>
              <div className="mine-field">
                <label htmlFor="pol-daily-cap">Max SOL / Day</label>
                <input
                  id="pol-daily-cap"
                  className="mine-modal-input"
                  value={policyMaxDailySol}
                  onChange={(e) => setPolicyMaxDailySol(e.target.value)}
                />
              </div>
            </div>

            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => {
                  setWalletPolicyOpen(false);
                  navigate("wallets/accounts");
                }}
              >
                Open in Wallets
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                disabled={busy || !selectedWalletId}
                onClick={() => void savePolicy()}
              >
                Save Limits
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {automationModalOpen && (
        <Dialog
          title={t("Mining Tasks")}
          className="mine-dialog"
          onClose={() => setAutomationModalOpen(false)}
        >
          <div className="mine-modal-form">
            <div className="mine-tasks-drawer-head">
              <strong>
                Scheduled Mining Tasks ({activeMiningTaskCount}/
                {scopedMiningTasks.length} active)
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

            {scopedMiningTasks.length === 0 ? (
              <p className="mine-muted-note">
                No scheduled mining tasks yet. Create one from your active
                curve.
              </p>
            ) : (
              <div className="wt-hairline-table">
                {scopedMiningTasks.map((tk) => (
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

            <div className="wt-hairline-table">
              <div className="wt-hairline-row">
                <span>
                  {wallets.length > 1
                    ? "Pending Reveal / Claims (All Wallets)"
                    : "Pending Reveal / Claims"}
                </span>
                <span>
                  {selfKeeper?.activeRoundCommits ?? 0} reveals ·{" "}
                  {selfKeeper?.pendingClaimsCount ?? 0} claims
                </span>
              </div>
              {revealUntilStr && (
                <div className="wt-hairline-row">
                  <span>Next Auto-Reveal</span>
                  <span>Until {revealUntilStr} (Keep machine awake)</span>
                </div>
              )}
              <div className="wt-hairline-row">
                <span>Protocol Config</span>
                <span>
                  v{manifest?.sequence ?? selfKeeper?.manifestSequence ?? 0} ·{" "}
                  {manifest?.status || selfKeeper?.manifestStatus || "ready"}
                </span>
              </div>
            </div>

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
                Sync Now
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {saltBackupOpen && (
        <Dialog
          title={t("Encrypted Reveal Backup")}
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
          title={t("New Mining Task")}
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
              ? t("Set Owner Password")
              : t("Confirm with Password")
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

      {vaultUnlockPending.open && (
        <VaultUnlockModal
          core={core}
          status={vaultUnlockPending.status}
          passkeyEnabled={passkeyEnabled}
          t={t}
          onClose={() =>
            setVaultUnlockPending({ open: false, status: null, retry: null })
          }
          onUnlocked={async () => {
            const retry = vaultUnlockPending.retry;
            setVaultUnlockPending({ open: false, status: null, retry: null });
            setError("");
            setNotice(t("Signer vault unlocked."));
            await loadState();
            if (retry) {
              await retry();
            }
          }}
        />
      )}

      {stopModalOpen && (
        <Dialog
          title={t("Stop Mining & Reconcile")}
          className="mine-dialog"
          onClose={() => setStopModalOpen(false)}
        >
          <div className="mine-modal-form">
            {stopPreflight ? (
              <div className="wt-hairline-table">
                <div className="wt-hairline-row">
                  <span>Active Sessions</span>
                  <strong>{stopPreflight.activeSessions}</strong>
                </div>
                <div className="wt-hairline-row">
                  <span>Unrevealed Commits</span>
                  <strong>{stopPreflight.unrevealedCommits}</strong>
                </div>
                <div className="wt-hairline-row">
                  <span>In-Flight Rounds</span>
                  <strong>{stopPreflight.inFlightRounds}</strong>
                </div>
                <div className="wt-hairline-row">
                  <span>Unclaimed Rewards</span>
                  <strong>
                    {stopPreflight.claimableRounds} (
                    {formatSolFloat(
                      Number(stopPreflight.claimableSolLamports || "0") / 1e9,
                    )}{" "}
                    SOL ·{" "}
                    {formatSatFloat(
                      Number(stopPreflight.claimableSatAtoms || "0") / 1e9,
                      {
                        compact: true,
                      },
                    )}{" "}
                    WENSAT)
                  </strong>
                </div>
                <div className="wt-hairline-row">
                  <span>Open Nonces</span>
                  <strong>{stopPreflight.openNonces}</strong>
                </div>
              </div>
            ) : (
              <p className="mine-muted-note">Inspecting open positions…</p>
            )}

            {stopPreflight &&
              (stopPreflight.hasStaking ||
                Number(stopPreflight.wensatActiveAtoms || "0") > 0 ||
                Number(stopPreflight.wensatWarmingAtoms || "0") > 0 ||
                Number(stopPreflight.fcodXfcodAtoms || "0") > 0) && (
                <p className="mine-muted-note">
                  {t(
                    "Staked WENSAT / xFCOD stays staked on-chain and does not block stopping.",
                  )}
                </p>
              )}

            <label className="mine-toggle-row">
              <input
                type="checkbox"
                checked={stopIncludeStaking}
                onChange={(e) => setStopIncludeStaking(e.target.checked)}
              />
              <span>
                Also request WENSAT unstake / FCOD redeem during reconcile
              </span>
            </label>

            {stopPreflight &&
              (stopPreflight.blockingReasons?.length ?? 0) > 0 && (
                <div className="mine-stop-blockers">
                  {(stopPreflight.blockingReasons ?? []).map((b, i) => (
                    <p key={i} className="mine-stop-blocker-line">
                      • {b}
                    </p>
                  ))}
                </div>
              )}

            {stopReconcileResult &&
              (stopReconcileResult.actions?.length ?? 0) > 0 && (
                <div className="wt-hairline-table">
                  {(stopReconcileResult.actions ?? []).map((a, i) => (
                    <div key={i} className="wt-hairline-row">
                      <span>
                        {a.step}: {a.detail}
                      </span>
                      <strong>{a.status}</strong>
                    </div>
                  ))}
                </div>
              )}

            {stopPreflight && !stopPreflight.canStopCompletely && (
              <label className="mine-toggle-row">
                <input
                  type="checkbox"
                  checked={stopAckForfeit}
                  onChange={(e) => setStopAckForfeit(e.target.checked)}
                />
                <span>
                  Force stop now and handle remaining open positions manually
                  later
                </span>
              </label>
            )}

            {stopError && <p className="mine-stop-err">{stopError}</p>}

            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setStopModalOpen(false)}
              >
                Cancel
              </button>
              <button
                type="button"
                className={
                  stopPreflight && !stopPreflight.canStopCompletely
                    ? "wrx-primary wrx-dialog-done-sm"
                    : "wt-btn-soft"
                }
                disabled={busy}
                onClick={() => void handleReconcileForStop()}
              >
                {stopPreflight && !stopPreflight.canStopCompletely
                  ? "Drain & Auto-Stop"
                  : "Reconcile & Claim All"}
              </button>
              <button
                type="button"
                className={
                  stopPreflight && !stopPreflight.canStopCompletely
                    ? "wt-btn-soft"
                    : "wrx-primary wrx-dialog-done-sm"
                }
                disabled={
                  busy ||
                  (stopPreflight
                    ? !stopPreflight.canStopCompletely && !stopAckForfeit
                    : false)
                }
                onClick={() => void handleConfirmStopMining()}
              >
                Stop Mining Completely
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {oracleModalOpen && (
        <Dialog
          title={t("Oracle")}
          className="mine-dialog"
          onClose={() => setOracleModalOpen(false)}
        >
          <div className="mine-modal-form">
            <div className="wt-hairline-row">
              <span>{t("Status")}</span>
              <strong>
                {oracleStatus
                  ? `${oracleStatus.quorumMet ? t("Healthy") : t("Degraded")} (${oracleStatus.online}/${oracleStatus.total})`
                  : `${round?.oracleHealthy ? t("Healthy") : t("Degraded")} (${Math.max(round?.oracleOpenVotes ?? 0, round?.oracleCloseVotes ?? 0)}/${round?.oracleQuorumThreshold ?? 2})`}
              </strong>
            </div>

            <div className="mine-list-panel">
              {(oracleStatus?.nodes && oracleStatus.nodes.length > 0
                ? oracleStatus.nodes
                : (oracleStatus?.endpoints ?? []).map((endpoint, idx) => ({
                    endpoint,
                    recorderIndex: idx,
                    recorderPubkey: undefined,
                    expectedPubkey: undefined,
                    pubkeyVerified: false,
                    clockSynced: undefined,
                    clockBoundUs: undefined,
                    healthy: false,
                    latestWindowSlot: undefined,
                    latencyMs: undefined,
                    error: undefined,
                  }))
              ).map((node) => {
                let hostLabel = node.endpoint;
                try {
                  hostLabel = new URL(node.endpoint).host || node.endpoint;
                } catch {}
                const shortPk = node.recorderPubkey
                  ? `${node.recorderPubkey.slice(0, 4)}…${node.recorderPubkey.slice(-4)}`
                  : "";
                const boundLabel =
                  typeof node.clockBoundUs === "number" && node.clockBoundUs > 0
                    ? node.clockBoundUs >= 1000
                      ? `±${(node.clockBoundUs / 1000).toFixed(1)}ms`
                      : `±${node.clockBoundUs}µs`
                    : "";
                const showMeta =
                  !node.healthy ||
                  Boolean(node.expectedPubkey && !node.pubkeyVerified) ||
                  node.clockSynced === false ||
                  Boolean(node.error);
                return (
                  <div
                    key={`${node.recorderIndex}-${node.endpoint}`}
                    className="wt-hairline-row mine-oracle-node-row"
                  >
                    <div className="mine-oracle-node-main">
                      <span>
                        <i
                          className={`wrx-tel-dot ${node.healthy ? "is-ok" : "is-warn"}`}
                          aria-hidden="true"
                          style={{
                            display: "inline-block",
                            marginRight: 6,
                          }}
                        />
                        {hostLabel}
                      </span>
                      <strong>
                        {node.healthy
                          ? `${t("Online")}${node.latencyMs ? ` · ${node.latencyMs}ms` : ""}`
                          : t("Offline")}
                      </strong>
                    </div>
                    {showMeta &&
                      (shortPk ||
                        node.clockSynced !== undefined ||
                        boundLabel ||
                        node.error) && (
                        <div className="mine-oracle-node-meta">
                          {shortPk && (
                            <span
                              className="wt-mono"
                              title={node.recorderPubkey}
                            >
                              {shortPk}
                              {node.pubkeyVerified
                                ? ` · ${t("Key verified")}`
                                : node.expectedPubkey
                                  ? ` · ${t("Key mismatch")}`
                                  : ""}
                            </span>
                          )}
                          {node.clockSynced !== undefined && (
                            <span>
                              {node.clockSynced
                                ? t("Clock synced")
                                : t("Clock unsynced")}
                              {boundLabel ? ` (${boundLabel})` : ""}
                            </span>
                          )}
                          {!node.healthy && node.error && (
                            <span className="mine-oracle-node-err">
                              {node.error}
                            </span>
                          )}
                        </div>
                      )}
                  </div>
                );
              })}
            </div>

            {oracleError && (
              <p role="alert" className="wrx-error">
                {oracleError}
              </p>
            )}

            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                disabled={oracleLoading}
                onClick={() => void refreshOracleStatus()}
              >
                {t("Refresh")}
              </button>
              <button
                type="button"
                className="wrx-primary wrx-dialog-done-sm"
                onClick={() => setOracleModalOpen(false)}
              >
                {t("Close")}
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </section>
  );
}
