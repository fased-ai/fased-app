import { newlyClaimedStake, units } from "./mine/mine-accounting";
import { MineReadiness } from "./mine/MineExecutionHistory";
import {
  GroupProgress,
  reviewTaskGroup,
  taskRoundProgress,
  TaskGroupFields,
  type GroupDraft,
} from "./mine/MineTaskGroup";
import { useFunding, fundingStatus, FundingLine } from "./mine/mine-funding";
import { MineWalletOverview } from "./mine/MineWalletOverview";
import { MineOracleHistory } from "./mine/MineOracleHistory";
import {
  checkWalletBatch,
  reviewedBatchWeights,
  MineWalletActivity,
  MineWalletBatch,
  remainingBatch,
  sessionPolicyHash,
  type BatchMember,
} from "./mine/MineWalletBatch";
import { miningClaimMode } from "./mine/mine-claim-state";
import { claimSummary, verifiedArchives } from "./mine/mine-round-history";
import { MineOutcome } from "./mine/MineOutcome";
import {
  commitReceipt,
  extractTxSignature,
  classifyReceiptErrorStatus,
  formatMineActionError,
  draftKey,
  UI_STORAGE_KEY,
  REVEAL_ALERT_KEY,
  formatRevealTime,
  shortAddr,
  parseSharedCurveFromHash,
  loadStoredDraft,
  loadStoredUi,
  formatRangeBoundLabels,
  humanizeExecMode,
  humanizeScheduleKind,
} from "./mine/mine-workspace-helpers";
import {
  Suspense,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { CoreError } from "../core";
import { MineWalletReplacement } from "./mine/MineWalletReplacement";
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
  ArrowLeftRight,
  ArrowUpRight,
  Check,
  ChevronDown,
  Clock3,
  ExternalLink,
  LayoutDashboard,
  Pause,
  Play,
  Plus,
  SlidersHorizontal,
  Square,
  Wallet,
  X,
  Zap,
} from "../icons";
import { TerminalTemplatesPopover } from "../components/terminal/TerminalTemplatesPopover";
import {
  activateUniversalTask,
  createUniversalTask,
  createMiningTaskGroup,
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
  walletSessions,
  preferredMiningWallet,
  miningTaskScope,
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
import { LAYOUT_RESET_EVENT, useUI } from "../ui-preferences";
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
  MineAllocationFit,
  draftAllocationPreset,
} from "./mine/MineAllocationFit";
import {
  classifyVolatilityRegime,
  computeMiningBudget,
  hasConsecutiveSlots,
  parseDecimalToLamports,
} from "./mine/mine-budget";
import {
  exactTip,
  formatBtcFloat,
  formatSatFloat,
  formatSolFloat,
  entryCountLabel,
  liveMiningPool,
  formatRetailAmount,
  liveMiningQuote,
  archivePosition,
  positionStage,
  miningTaskBudget,
  formatSolHuman,
  solToLamportsBig,
} from "./mine/mine-format";
import { MineComposer, type ComposerTab } from "./mine/MineComposer";
import { MineDepthRail } from "./mine/MineDepthRail";
import { LivePriceTick, MineLeftRail } from "./mine/MineLeftRail";
import {
  MineMarketChart,
  MineRoundHeaderPill,
  RANGE_SPECTRUM_COLORS,
  type ChartInterval,
  type FocusedMarketRound,
  type UserChartMarker,
} from "./mine/MineMarketChart";
import {
  computeRemainingSec,
  MineDocumentTitle,
  resolveEffectiveEndsAtSec,
  RoundCountdown,
  useRoundPhaseStage,
} from "./mine/RoundCountdown";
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
  loadMineDisplayPrefs,
  saveMineDisplayPrefs,
  type MineDisplayPrefs,
} from "./mine/mine-preferences";
import {
  addMinePane,
  addMinePaneTab,
  buildClassicPanesForPreset,
  buildMineTemplatePanes,
  loadMineTerminalState,
  MINE_PANE_CATALOG,
  MINE_PANE_GROUPS,
  MINE_TEMPLATES,
  removeMinePane,
  removeMinePaneTab,
  saveMineTerminalState,
  selectMinePaneTab,
  type MineCustomTemplate,
  type MineLayoutPresetHint,
  type MinePaneInstance,
  type MinePaneTab,
  type MineTerminalState,
} from "./mine/mine-terminal-templates";
import { MinePaneIcon, MineTerminalGrid } from "./mine/MineTerminalGrid";
import { MineJournalPane } from "./mine/MineJournalPane";
import {
  ThemedTooltipLayer,
  type AlertCategory,
  type TradingSoundKind,
} from "./mine/mine-trading-ux";
import {
  extractPipelineFromHash,
  type StrategyPipelineSpec,
} from "./mine/mine-strategy-pipeline";
import "../vendor/wen-mining/wen-retail-scoped.css";
import { lazyWithRetry } from "../lib/chunk-recovery";
import "./MineWorkspace.css";

const MineAssetsPage = lazyWithRetry(() =>
  import("./mine/MineAssetsPage").then((m) => ({ default: m.MineAssetsPage })),
);
const MinePortfolioPage = lazyWithRetry(() =>
  import("./mine/MinePortfolioPage").then((m) => ({
    default: m.MinePortfolioPage,
  })),
);
const MineStakePage = lazyWithRetry(() =>
  import("./mine/MineStakePage").then((m) => ({ default: m.MineStakePage })),
);
const MineStrategiesPage = lazyWithRetry(() =>
  import("./mine/MineStrategiesPage").then((m) => ({
    default: m.MineStrategiesPage,
  })),
);

import {
  type ClusterChoice,
  mainnetPins,
  verifiedMainnetSelection,
  networkWallets,
} from "./mine/mine-network";
type MineSubRoute = "mine" | "assets" | "strategies" | "portfolio" | "stake";

interface MineReceipt {
  id: number;
  status: "ok" | "warn" | "error" | "pending";
  title: string;
  detail?: string;
  txSignature?: string;
  showActivity?: boolean;
  roundSlot?: number;
  category?: AlertCategory;
  sound?: TradingSoundKind;
}

export function MineWorkspace() {
  const [selection, select] = useState<{ cluster: ClusterChoice; id: string }>({
    cluster: "devnet",
    id: "",
  });
  return (
    <MineNetworkWorkspace
      key={selection.cluster}
      cluster={selection.cluster}
      initialId={selection.id}
      switchWallet={select}
    />
  );
}
function MineNetworkWorkspace({
  cluster,
  initialId,
  switchWallet,
}: {
  cluster: ClusterChoice;
  initialId: string;
  switchWallet: (s: { cluster: ClusterChoice; id: string }) => void;
}) {
  const { t, preferences: uiPrefs, update: updateUiPrefs } = useUI();
  const {
    core,
    streamClient,
    navigate,
    tab,
    settingsModalTab,
    shortcutsOpen,
    pushNotification,
  } = useWorkspace();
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

  const [status, setStatus] = useState<MiningStatus | null>(null);
  const [protoStats, setProtoStats] = useState<ProtocolStats | null>(null);
  const [candles, setCandles] = useState<CandleBar[]>([]);
  const [tenMinCandles, setTenMinCandles] = useState<CandleBar[]>([]);
  const [candlesObservedAtMs, setCandlesObservedAtMs] = useState<number | null>(
    null,
  );
  const [candlesTimedOut, setCandlesTimedOut] = useState(false);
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
  const initialDraft = useMemo(() => loadStoredDraft(cluster), [cluster]);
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

  const [overviewOpen, setOverviewOpen] = useState<
    boolean | { label: string; rates: ReadonlyMap<number, number> }
  >(false);
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchResults, setBatchResults] = useState<Record<string, string>>({});
  const [continuation, setContinuation] =
    useState<ReturnType<typeof remainingBatch>>(null);
  const batchRunning = useRef(false);
  const [signerState, setSignerState] = useState("unknown");
  const [historyState, setHistoryState] = useState<
    "refreshing" | "ready" | "unavailable"
  >("refreshing");
  const [tasksOK, setTasksOK] = useState(false);
  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [selectedWalletId, setSelectedWalletId] = useState("");
  // An explicit selection belongs to this tab and network. Always validate it
  // against the current role list before using it in any wallet request.
  const selectionKey = "fased:mine:wallet:v1:" + cluster;
  const [otherWallets, setOtherWallets] = useState<SolanaWallet[]>([]);
  const otherCluster = cluster === "devnet" ? "mainnet-beta" : "devnet";
  const [preferredId] = useState(() => {
    if (initialId) return initialId;
    try {
      return sessionStorage.getItem(selectionKey) ?? "";
    } catch {
      return "";
    }
  });
  useEffect(() => {
    if (!selectedWalletId) return;
    try {
      sessionStorage.setItem(selectionKey, selectedWalletId);
    } catch {
      /* Storage may be disabled. */
    }
  }, [selectionKey, selectedWalletId]);
  const currentWallet = useMemo(
    () => wallets.find((w) => w.id === selectedWalletId) ?? null,
    [wallets, selectedWalletId],
  );
  const scopedSessions = useMemo(
    () => walletSessions(status?.sessions ?? [], cluster, selectedWalletId),
    [status?.sessions, cluster, selectedWalletId],
  );
  const [replacementSource, setReplacementSource] = useState("");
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

  // Sync per-wallet display prefs on wallet change
  useEffect(() => {
    setDisplayPrefs(loadMineDisplayPrefs(walletOwner));
  }, [walletOwner]);

  const mineLayoutHint: MineLayoutPresetHint =
    uiPrefs.layoutPreset === "flipped" || uiPrefs.layoutPreset === "pro"
      ? uiPrefs.layoutPreset
      : "default";

  const [mineTermState, setMineTermState] = useState<MineTerminalState>(() =>
    loadMineTerminalState(mineLayoutHint),
  );
  const [mineTemplatesOpen, setMineTemplatesOpen] = useState(false);
  const [mineAddPaneOpen, setMineAddPaneOpen] = useState(false);
  const mineTemplatesRef = useRef<HTMLDivElement | null>(null);
  const mineAddPaneRef = useRef<HTMLDivElement | null>(null);

  const updateMineTermState = useCallback(
    (updater: (prev: MineTerminalState) => MineTerminalState) => {
      setMineTermState((prev) => {
        const next = updater(prev);
        saveMineTerminalState(next);
        return next;
      });
    },
    [],
  );

  // Keep uncustomized Classic panes aligned with Settings -> General -> Default | Flipped | Pro.
  useEffect(() => {
    setMineTermState((prev) => {
      if (prev.activeTemplateId !== "classic" || prev.classicCustomized) {
        return prev;
      }
      const next: MineTerminalState = {
        ...prev,
        panesByTemplate: {
          ...prev.panesByTemplate,
          classic: buildClassicPanesForPreset(mineLayoutHint),
        },
      };
      saveMineTerminalState(next);
      return next;
    });
  }, [mineLayoutHint]);

  const activeMineTemplate = useMemo(
    () =>
      MINE_TEMPLATES.find((tpl) => tpl.id === mineTermState.activeTemplateId) ??
      MINE_TEMPLATES[0],
    [mineTermState.activeTemplateId],
  );

  const activeMinePanes = useMemo<MinePaneInstance[]>(
    () =>
      mineTermState.panesByTemplate[mineTermState.activeTemplateId] ??
      buildMineTemplatePanes(mineTermState.activeTemplateId, mineLayoutHint),
    [
      mineTermState.panesByTemplate,
      mineTermState.activeTemplateId,
      mineLayoutHint,
    ],
  );

  const hasMineStakePane = useMemo(
    () =>
      activeMinePanes.some(
        (p) =>
          p.kind === "stake" ||
          Boolean(p.tabs?.some((tb) => tb.kind === "stake")),
      ),
    [activeMinePanes],
  );

  const commitMinePanes = useCallback(
    (nextPanes: MinePaneInstance[]) => {
      updateMineTermState((prev) => ({
        ...prev,
        classicCustomized:
          prev.activeTemplateId === "classic" ? true : prev.classicCustomized,
        panesByTemplate: {
          ...prev.panesByTemplate,
          [prev.activeTemplateId]: nextPanes,
        },
      }));
    },
    [updateMineTermState],
  );

  const handleSelectMineTemplate = useCallback(
    (templateId: string) => {
      updateMineTermState((prev) => ({
        ...prev,
        activeTemplateId: templateId,
        panesByTemplate: prev.panesByTemplate[templateId]
          ? prev.panesByTemplate
          : {
              ...prev.panesByTemplate,
              [templateId]: buildMineTemplatePanes(templateId, mineLayoutHint),
            },
      }));
      setMineTemplatesOpen(false);
    },
    [mineLayoutHint, updateMineTermState],
  );

  const handleResetMineLayout = useCallback(() => {
    updateMineTermState((prev) => ({
      ...prev,
      classicCustomized:
        prev.activeTemplateId === "classic" ? false : prev.classicCustomized,
      panesByTemplate: {
        ...prev.panesByTemplate,
        [prev.activeTemplateId]: buildMineTemplatePanes(
          prev.activeTemplateId,
          mineLayoutHint,
        ),
      },
    }));
    setMineTemplatesOpen(false);
  }, [mineLayoutHint, updateMineTermState]);

  const handleSaveMineCustomTemplate = useCallback(
    (name: string) => {
      const clean = name.trim().slice(0, 48);
      if (!clean) return;
      const entry: MineCustomTemplate = {
        id: `mine-custom-${Date.now().toString(36)}`,
        name: clean,
        createdAt: Date.now(),
        panes: activeMinePanes.map((p) => ({
          ...p,
          ...(p.tabs ? { tabs: p.tabs.map((tb) => ({ ...tb })) } : {}),
        })),
      };
      updateMineTermState((prev) => ({
        ...prev,
        customTemplates: [entry, ...prev.customTemplates].slice(0, 16),
      }));
    },
    [activeMinePanes, updateMineTermState],
  );

  const handleApplyMineCustomTemplate = useCallback(
    (customId: string) => {
      updateMineTermState((prev) => {
        const found = prev.customTemplates.find((c) => c.id === customId);
        if (!found) return prev;
        return {
          ...prev,
          activeTemplateId: "custom",
          panesByTemplate: {
            ...prev.panesByTemplate,
            custom: found.panes.map((p) => ({
              ...p,
              ...(p.tabs ? { tabs: p.tabs.map((tb) => ({ ...tb })) } : {}),
            })),
          },
        };
      });
      setMineTemplatesOpen(false);
    },
    [updateMineTermState],
  );

  const handleDeleteMineCustomTemplate = useCallback(
    (customId: string) => {
      updateMineTermState((prev) => ({
        ...prev,
        customTemplates: prev.customTemplates.filter((c) => c.id !== customId),
      }));
    },
    [updateMineTermState],
  );

  useEffect(() => {
    if (!mineTemplatesOpen && !mineAddPaneOpen) return;
    const onDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (mineTemplatesRef.current?.contains(target)) return;
      if (mineAddPaneRef.current?.contains(target)) return;
      setMineTemplatesOpen(false);
      setMineAddPaneOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMineTemplatesOpen(false);
        setMineAddPaneOpen(false);
      }
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [mineTemplatesOpen, mineAddPaneOpen]);

  useEffect(() => {
    const onReset = () => {
      setDisplayPrefs((prev) => ({ ...prev, chartHeightPx: null }));
      updateMineTermState((prev) => ({
        ...prev,
        activeTemplateId: "classic",
        classicCustomized: false,
        panesByTemplate: {
          ...prev.panesByTemplate,
          classic: buildClassicPanesForPreset("default"),
        },
      }));
    };
    window.addEventListener(LAYOUT_RESET_EVENT, onReset);
    return () => window.removeEventListener(LAYOUT_RESET_EVENT, onReset);
  }, [updateMineTermState]);

  const updateDisplayPrefs = useCallback((patch: Partial<MineDisplayPrefs>) => {
    const next = saveMineDisplayPrefs(walletOwnerRef.current, patch);
    setDisplayPrefs(next);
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
      eventKey?: string;
    }) => {
      const eventKey =
        opts.eventKey ??
        (opts.category === "claim"
          ? "keeper"
          : opts.category === "fill"
            ? "fills"
            : opts.title.toLowerCase().includes("reveal")
              ? "reveal"
              : opts.title.toLowerCase().includes("won")
                ? "wins"
                : opts.title.toLowerCase().includes("session")
                  ? "sessions"
                  : opts.title.toLowerCase().includes("oracle")
                    ? "oracle"
                    : "fills");
      pushNotification({
        source: "mine",
        category: opts.category ?? "alert",
        eventKey,
        tone: opts.tone,
        severity:
          opts.tone === "error"
            ? "critical"
            : opts.tone === "warn"
              ? "warn"
              : "info",
        title: opts.title,
        detail: opts.detail,
        txSignature: opts.txSignature,
        roundSlot: opts.roundSlot,
        actionLabel: opts.actionLabel,
        actionRoute: "mine",
        onAction: opts.onAction,
        durationMs: opts.durationMs,
        sound: opts.sound,
        record: opts.record,
      });
    },
    [pushNotification],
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
  const emitReceipt = useCallback(
    (r: Omit<MineReceipt, "id">) => {
      const tone: "success" | "warn" | "error" | "info" =
        r.status === "pending"
          ? "info"
          : r.status === "ok"
            ? "success"
            : r.status === "warn"
              ? "warn"
              : "error";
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
    if (!walletMenuOpen) return;
    function onPointerDown(e: MouseEvent) {
      const node = e.target as Node;
      if (walletMenuRef.current && !walletMenuRef.current.contains(node)) {
        setWalletMenuOpen(false);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setWalletMenuOpen(false);
      }
    }
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [walletMenuOpen]);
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
  const [roundSyncedAtMs, setRoundSyncedAtMs] = useState<number>(() =>
    Date.now(),
  );
  const effectiveRoundEndsAtSec = useMemo(
    () =>
      resolveEffectiveEndsAtSec(
        status?.round?.endsAt,
        status?.round?.remainingSec,
        roundSyncedAtMs,
      ),
    [status?.round?.endsAt, status?.round?.remainingSec, roundSyncedAtMs],
  );
  const roundPhaseStage = useRoundPhaseStage(
    status?.round?.phase,
    effectiveRoundEndsAtSec,
  );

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
          draftKey(cluster),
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
  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [allocModalOpen, setAllocModalOpen] = useState(false);
  const [saveStratOpen, setSaveStratOpen] = useState(false);
  const [saveStratName, setSaveStratName] = useState("My Custom Curve");
  const [mainnetConsent, setMainnetConsent] = useState(false);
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
  const [reviewSweep, setReviewSweep] = useState(false);
  useEffect(
    () => setReviewSweep(false),
    [automationModalOpen, selectedWalletId, cluster],
  );
  const [saltBackupOpen, setSaltBackupOpen] = useState(false);
  const [saltBackupMode, setSaltBackupMode] = useState<"export" | "import">(
    "export",
  );
  const [saltBackupPass, setSaltBackupPass] = useState("");
  const [saltBackupJson, setSaltBackupJson] = useState("");
  const [saltBackupNotice, setSaltBackupNotice] = useState("");
  const [miningTasks, setMiningTasks] = useState<UniversalTask[]>([]);
  const [taskGroup, setTaskGroup] = useState<GroupDraft | null>(null);
  const [automateOpen, setAutomateOpen] = useState(false);
  const [autoName, setAutoName] = useState("Mining · Wide");
  const [autoBinding, setAutoBinding] = useState<{
    wallet: string;
    cluster: string;
    version?: number;
  }>();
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
    const pastCutoff = roundPhaseStage.pastCommitCutoff;
    const rolledLead =
      isScheduledOrMulti && roundPhaseStage.withinCommitLead30s;
    return pastCutoff || rolledLead ? cur + 1 : cur;
  }, [
    status?.round?.roundSlot,
    roundPhaseStage.pastCommitCutoff,
    roundPhaseStage.withinCommitLead30s,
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
  const batchKey = JSON.stringify([
    cluster,
    selectedWalletId,
    plannedSlots.length ? plannedSlots : [effectiveEntrySlot],
    weightsBps,
    presetId,
    amountStr,
    scheduleDraft,
  ]);
  const currentBatchKey = useRef(batchKey);
  currentBatchKey.current = batchKey;
  const reviewedBatchKey = useRef("");
  const subRouteRef = useRef(subRoute);
  subRouteRef.current = subRoute;
  const portfolioLoadedRef = useRef(false);
  portfolioLoadedRef.current = portfolio !== null;
  const historyRequest = useRef(0);
  const receiptsDirty = useRef(false);
  const previousRoute = useRef(subRoute);
  const historyReady =
    historyState === "ready" &&
    portfolio?.walletId === selectedWalletId &&
    portfolio?.cluster === cluster;
  const refreshHistory = useCallback(
    async (walletId: string) => {
      const request = ++historyRequest.current;
      const result = await fetchMiningPortfolio(core, cluster, walletId).catch(
        () => null,
      );
      if (
        request !== historyRequest.current ||
        selectedWalletIdRef.current !== walletId
      )
        return null;
      if (result?.walletId !== walletId || result.cluster !== cluster) {
        setHistoryState("unavailable");
        return null;
      }
      setHistoryState("ready");
      receiptsDirty.current = false;
      setPortfolio(result);
      return result;
    },
    [core, cluster],
  );

  useEffect(
    () => () => {
      historyRequest.current++;
    },
    [cluster, core],
  );
  // Recover missed events on return, including a socket gap during Strategies.
  useLayoutEffect(() => {
    const changed = previousRoute.current !== subRoute;
    previousRoute.current = subRoute;
    const id = selectedWalletIdRef.current;
    if (changed && id && core.mode === "ready" && subRoute !== "strategies") {
      setHistoryState("refreshing");
      void refreshHistory(id);
    }
  }, [subRoute, core.mode, refreshHistory]);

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
    setReplacementSource("");
    if (!nextId || nextId === selectedWalletIdRef.current) return;
    historyRequest.current++;
    selectedWalletIdRef.current = nextId;
    setHistoryState("refreshing");
    setStatus(null);
    setSelfKeeper(null);
    setLifecycle(null);
    setPortfolio(null);
    setStaking(null);
    setFcodState(null);
    setInspectedMarketRound(null);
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
        let mTasks: UniversalTask[] | null;
        const taskList = listUniversalTasks(core, { goal: "mining", limit: 30 })
          .then(async (recent) => {
            if (recent.length < 30) return recent;
            const active = await listUniversalTasks(core, {
              goal: "mining",
              status: "active",
              limit: 200,
            });
            const ids = new Set(active.map((t) => t.id));
            return [...active, ...recent.filter((t) => !ids.has(t.id))];
          })
          .catch(() => null);

        if (reqWalletId) {
          [st, walletsRes, ps, cd, cd10m, mTasks] = await Promise.all([
            fetchMiningStatus(core, cluster, reqWalletId),
            listWallets(core).catch(() => null),
            fetchMiningProtocolStats(core, cluster).catch(() => null),
            fetchMiningCandles(core, curInterval, 300).catch(() => null),
            curInterval === "10m"
              ? Promise.resolve(null)
              : fetchMiningCandles(core, "10m", 144).catch(() => null),
            taskList,
          ]);
        } else {
          [walletsRes, ps, cd, cd10m, mTasks] = await Promise.all([
            listWallets(core).catch(() => null),
            fetchMiningProtocolStats(core, cluster).catch(() => null),
            fetchMiningCandles(core, curInterval, 300).catch(() => null),
            curInterval === "10m"
              ? Promise.resolve(null)
              : fetchMiningCandles(core, "10m", 144).catch(() => null),
            taskList,
          ]);
          const initialId = preferredMiningWallet(
            networkWallets(walletsRes?.wallets ?? [], cluster),
            cluster,
            preferredId,
          );
          st = await fetchMiningStatus(core, cluster, initialId);
        }

        if (!walletsRes && reqWalletId)
          throw new Error("Unable to refresh mining wallets.");
        const miningWallets = networkWallets(
          walletsRes?.wallets ?? [],
          cluster,
        );
        const activeWalletId = preferredMiningWallet(
          miningWallets,
          cluster,
          reqWalletId || preferredId,
        );
        if (
          cluster === "mainnet-beta" &&
          (reqWalletId || preferredId) &&
          activeWalletId !== (reqWalletId || preferredId)
        ) {
          setStatus(null);
          setWallets([]);
          setOtherWallets(
            networkWallets(walletsRes?.wallets ?? [], otherCluster),
          );
          throw new Error("Selected Mainnet wallet is no longer available.");
        }
        if (reqWalletId && activeWalletId !== reqWalletId) {
          st = await fetchMiningStatus(core, cluster, activeWalletId);
        }
        if (selectedWalletIdRef.current !== reqWalletId) return null;
        setSignerState(
          !walletsRes?.socketReady
            ? "unavailable"
            : walletsRes.miningSignerCompatible
              ? "compatible"
              : "compatibility unverified",
        );
        setTasksOK(!!mTasks);
        const hasPasskey = Boolean(walletsRes?.security?.passkeyEnabled);
        setStatus(st);
        setRoundSyncedAtMs(Date.now());
        setWallets(miningWallets);
        setOtherWallets(
          networkWallets(walletsRes?.wallets ?? [], otherCluster),
        );
        setPasskeyEnabled(hasPasskey);
        if (mTasks) setMiningTasks(mTasks);
        if (ps) setProtoStats(ps);
        if (
          cd &&
          curInterval === candleIntervalRef.current &&
          cd.interval === curInterval
        ) {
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
          setHistoryState("refreshing");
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
          receiptsDirty.current ||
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
            ? refreshHistory(activeWalletId)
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
        if (stillSameWallet && wantStaking)
          setStaking(
            stk &&
              stk.cluster === cluster &&
              (stk.walletId ?? "") === activeWalletId
              ? stk
              : null,
          );
        if (lb) setLeaderboard(lb);
        setManifest(mf);
        if (stillSameWallet) setSelfKeeper(sk ?? null);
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
        if (selectedWalletIdRef.current !== reqWalletId) return null;
        setSignerState("unknown");
        setHistoryState("unavailable");
        setTasksOK(false);
        if (cluster === "mainnet-beta") setStatus(null);
        setError(
          err instanceof Error
            ? err.message
            : t("Failed to load mining status"),
        );
        return null;
      }
    },
    [core, cluster, t, preferredId, otherCluster, refreshHistory],
  );

  // Lightweight round-only refresh for phase boundaries (avoids hammering Portfolio/Leaderboard/Staking every 2s).
  const loadLiveRound = useCallback(async () => {
    if (core.mode !== "ready") return;
    if (typeof document !== "undefined" && document.hidden) return;
    try {
      const requestedWallet = selectedWalletIdRef.current;
      const st = await fetchMiningStatus(core, cluster, requestedWallet);
      if (requestedWallet !== selectedWalletIdRef.current) return;
      setStatus(st);
      setRoundSyncedAtMs(Date.now());
    } catch {
      if (cluster === "mainnet-beta") setStatus(null);
      // ignore transient boundary poll errors on Devnet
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
    setCandles([]);
    let cancelled = false;
    void fetchMiningCandles(core, candleInterval, 300)
      .then((cd) => {
        if (cancelled || !cd || cd.interval !== candleInterval) return;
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
      !(subRoute === "stake" || hasMineStakePane) ||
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
  }, [
    subRoute,
    hasMineStakePane,
    activeStakeAsset,
    core,
    cluster,
    selectedWalletId,
  ]);

  const reloadRef = useRef(loadState);
  reloadRef.current = loadState;

  const liveRoundReloadRef = useRef(loadLiveRound);
  liveRoundReloadRef.current = loadLiveRound;

  const activeRecorder = useRef(false);
  activeRecorder.current =
    !!lifecycle?.recorder?.running && !candleFeedMeta.fixture;
  const lastFeedObservation = useRef(candlesObservedAtMs);
  lastFeedObservation.current = candlesObservedAtMs;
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
      setCandlesTimedOut(false);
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

    const unsubMining = streamClient.subscribe("mining", (msg) => {
      if (msg.event === "receipt.updated") {
        const network = (msg.payload as { cluster?: string } | undefined)
          ?.cluster;
        if (network && network !== cluster) return;
        // A request started before this durable write can still resolve later.
        historyRequest.current++;
        receiptsDirty.current = true;
        setHistoryState("refreshing");
      }
      scheduleReload();
    });
    const unsubPrice = streamClient.subscribe("mining:price", onPriceTick);
    const unsubTasks = streamClient.subscribe("tasks", onTasksEvent);
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      unsubMining();
      unsubPrice();
      unsubTasks();
    };
  }, [streamClient, core.mode, cluster]);

  const roundEndsAtRef = useRef<number>(effectiveRoundEndsAtSec);
  roundEndsAtRef.current = effectiveRoundEndsAtSec;

  // Periodic protocol/round refresh (60s when WS/SSE live, 15s disconnected) + bounded candle fallback when quotes stall even if the stream is connected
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
      const feedActive =
        lastFeedObservation.current != null &&
        Date.now() - lastFeedObservation.current < 5000;
      if (
        hidden ||
        offline ||
        !activeRecorder.current ||
        (feedActive && (st === "ws" || st === "sse"))
      ) {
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
        if (!cancelled && cd && cd.interval === candleIntervalRef.current) {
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

  // Phase-boundary fast polling (self-scheduling with zero 1 Hz React state ticks; capped at 5 zero-countdown ticks per slot)
  const isLiveFeedRound = Boolean(
    status?.round &&
    status.round.source !== "simulation" &&
    status.round.source !== "fixture" &&
    status.round.source !== "gated" &&
    status.round.source !== "stopped",
  );
  const currentRoundSlotNum = status?.round?.roundSlot ?? 0;
  useEffect(() => {
    if (
      core.mode !== "ready" ||
      !isLiveFeedRound ||
      effectiveRoundEndsAtSec <= 0 ||
      (subRoute !== "mine" && subRoute !== "portfolio")
    )
      return;
    let cancelled = false;
    let errStreak = 0;
    let timerId: number | undefined;

    const nextWaitMs = (rem: number): number => {
      if (rem > 63) return Math.max(200, (rem - 63) * 1000 + 50);
      if (rem >= 55) return Math.min(15_000, 3_000 * Math.pow(2, errStreak));
      if (rem > 33) return Math.max(200, (rem - 33) * 1000 + 50);
      if (rem >= 25) return Math.min(15_000, 3_000 * Math.pow(2, errStreak));
      if (rem > 2) return Math.max(200, (rem - 2) * 1000 + 50);
      return Math.min(15_000, 3_000 * Math.pow(2, errStreak));
    };

    const inBoundaryWindow = (rem: number): boolean =>
      (rem <= 63 && rem >= 55) || (rem <= 33 && rem >= 25) || rem <= 2;

    const tickBoundary = async () => {
      if (cancelled) return;
      const hidden = typeof document !== "undefined" && document.hidden;
      const offline =
        typeof navigator !== "undefined" && navigator.onLine === false;
      const curCountdown = computeRemainingSec(roundEndsAtRef.current);
      if (!hidden && !offline && inBoundaryWindow(curCountdown)) {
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
        const latestRem = computeRemainingSec(roundEndsAtRef.current);
        timerId = window.setTimeout(
          () => void tickBoundary(),
          nextWaitMs(latestRem),
        );
      }
    };

    const initialRem = computeRemainingSec(effectiveRoundEndsAtSec);
    timerId = window.setTimeout(
      () => void tickBoundary(),
      inBoundaryWindow(initialRem) ? 3_000 : nextWaitMs(initialRem),
    );
    const onVis = () => {
      if (cancelled || (typeof document !== "undefined" && document.hidden)) {
        return;
      }
      if (timerId !== undefined) window.clearTimeout(timerId);
      const rem = computeRemainingSec(roundEndsAtRef.current);
      timerId = window.setTimeout(
        () => void tickBoundary(),
        inBoundaryWindow(rem) ? 250 : nextWaitMs(rem),
      );
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVis);
    }
    return () => {
      cancelled = true;
      if (timerId !== undefined) window.clearTimeout(timerId);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVis);
      }
    };
  }, [
    core.mode,
    isLiveFeedRound,
    effectiveRoundEndsAtSec,
    currentRoundSlotNum,
    subRoute,
  ]);

  const claimMode = miningClaimMode(
    portfolio?.history ?? [],
    selectedWalletId,
    cluster,
    !!currentWallet?.policy.mining?.autoClaim &&
      currentWallet.policy.mining.cluster === cluster &&
      !currentWallet.policy.frozen &&
      !currentWallet.policy.archived &&
      signerState === "compatible" &&
      portfolio?.walletId === selectedWalletId &&
      portfolio.cluster === cluster,
    selfKeeper,
    Math.floor(Date.now() / 1000),
  );

  // Detect newly settled rounds (1r and 2r+ sessions) and emit cascading win toast + sound + alert history.
  useEffect(() => {
    const items = portfolio?.claimItems;
    if (
      !items ||
      portfolio?.walletId !== selectedWalletId ||
      portfolio.cluster !== cluster
    )
      return;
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
      if (claimMode !== "manual" || !claimSummary(slotItems).count) continue;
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
        record: false,
        actionLabel: "Claim →",
        onAction: () => {
          navigate("mine");
          setComposerTab("claim");
        },
      });
    }
  }, [
    portfolio?.claimItems,
    portfolio?.walletId,
    portfolio?.cluster,
    selectedWalletId,
    cluster,
    claimMode,
    navigate,
    pushToast,
  ]);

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
        record: false,
        actionLabel: "Activate →",
        onAction: () => {
          navigate("mine/stake");
        },
      });
    } else if (!readyToActivate) {
      seenMaturedStakeRef.current = false;
    }
  }, [staking, navigate, pushToast]);

  const positionSol = (value: number) =>
    formatRetailAmount(solToLamportsBig(value), 9);
  const raceEnd = status?.round?.liveRaceEndSec || status?.round?.endsAt;
  const [expiredRace, setExpiredRace] = useState(0);
  useEffect(() => {
    if (!raceEnd) return;
    const onClose = () => {
      if (Date.now() >= raceEnd * 1000) setExpiredRace(raceEnd);
    };
    const timer = setTimeout(
      onClose,
      Math.max(0, raceEnd * 1000 - Date.now()) + 1,
    );
    document.addEventListener("visibilitychange", onClose);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", onClose);
    };
  }, [raceEnd]);
  const userChartMarkers = useMemo<UserChartMarker[]>(() => {
    const curSlot = status?.round?.roundSlot ?? 0;
    const liveRaceSlot =
      status?.round?.liveRaceSlot || Math.max(0, curSlot - 1);
    const curEndsAt = status?.round?.endsAt ?? 0;
    const nowSec = Math.max(
      Math.floor(Date.now() / 1000),
      expiredRace === raceEnd ? expiredRace : 0,
    );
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
      if (slot === liveRaceSlot && status?.round?.liveRaceStartSec)
        return status.round.liveRaceStartSec;
      if (curSlot > 0 && curEndsAt > 0) {
        // curEndsAt is the observation start of entry round curSlot (and end of live race curSlot - 1)
        return curEndsAt + (slot - curSlot) * 600;
      }
      return fallbackTs && fallbackTs > 0
        ? fallbackTs
        : Math.floor(Date.now() / 1000);
    };

    const claimBySlot = new Map<number, ClaimableRoundItem[]>();
    // Settled items include already claimed legs. Only claimItems can authorize an action.
    const claims = portfolio?.claimItems ?? [];
    const claimableSlots = new Set(claims.map((c) => c.roundSlot));
    const settled = portfolio?.settledItems ?? [];
    const settledSlots = new Set(settled.map((c) => c.roundSlot));
    for (const c of [
      ...settled,
      ...claims.filter((item) => !settledSlots.has(item.roundSlot)),
    ]) {
      const arr = claimBySlot.get(c.roundSlot) ?? [];
      arr.push(c);
      claimBySlot.set(c.roundSlot, arr);
    }

    for (const [slot, list] of claimBySlot.entries()) {
      const unclaimed =
        claimableSlots.has(slot) &&
        list.some(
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
        // An outstanding escape amount is not a paid fallback.
        totalSolRet += Number(c.solLamports) / 1e9;
        const awardedSatAtoms =
          Number(c.satAwardedAtoms ?? 0) > 0
            ? Number(c.satAwardedAtoms)
            : Number(c.satAtoms) + Number(c.satClaimedAtoms ?? 0) > 0
              ? Number(c.satAtoms) + Number(c.satClaimedAtoms ?? 0)
              : Number(c.vestedSatAtoms);
        totalSat += awardedSatAtoms / 1e9;
        totalBtc += Number(c.btcAwardedAtoms || c.btcAtoms) / 1e8;
        if (
          c.revealed !== false &&
          Number.isInteger(c.selection) &&
          c.selection >= 0 &&
          c.selection <= 4
        ) {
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
      const rangeSol = perRangeSol.map((v) => (v > 0 ? positionSol(v) : null));
      const stage =
        winningRange !== null || settledSlots.has(slot)
          ? "settled"
          : positionStage(slot, liveRaceSlot, raceEnd, nowSec);
      bySlot.set(slot, {
        time: slotToTime(slot),
        roundSlot: slot,
        kind: stage,
        settled: stage === "settled",
        hasUnclaimed: unclaimed,
        committedSol: totalCommitted > 0 ? positionSol(totalCommitted) : null,
        solReturned: totalSolRet > 0 ? positionSol(totalSolRet) : null,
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
        pricedEntries: { range: number; lamports: string }[] | undefined;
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
      if (
        h.status !== "confirmed" ||
        h.walletId !== selectedWalletId ||
        h.cluster !== cluster
      )
        continue;
      let acc = histBySlot.get(h.roundSlot);
      if (!acc) {
        acc = {
          pricedEntries: [],
          createdAt: h.createdAt,
          totalSol: 0,
          totalSat: 0,
          perRangeSol: [0, 0, 0, 0, 0],
          ranges: new Set<number>(),
        };
        histBySlot.set(h.roundSlot, acc);
      }
      const amt = Number(h.amountSol) || 0;
      // The local ledger stores SOL as a float. Require an unambiguous
      // lamport round trip for every confirmed leg, before display formatting.
      const raw = Math.round(amt * 1e9);
      if (
        h.selection == null ||
        !Number.isInteger(h.selection) ||
        h.selection < 0 ||
        h.selection > 4 ||
        raw <= 0 ||
        !Number.isSafeInteger(raw) ||
        raw / 1e9 !== amt
      ) {
        acc.pricedEntries = undefined;
      } else {
        acc.pricedEntries?.push({ range: h.selection, lamports: String(raw) });
      }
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
      const stage =
        meta?.closePriceUsd && meta.closePriceUsd > 0
          ? "settled"
          : positionStage(slot, liveRaceSlot, raceEnd, nowSec);
      if (stage === "settling" && slot < liveRaceSlot - 1) continue;
      const isLive = stage === "live";
      const ranges = acc.pricedEntries
        ? [...acc.ranges].sort((a, b) => a - b)
        : [];
      bySlot.set(slot, {
        time: slotToTime(slot, acc.createdAt),
        pricedEntries: isLive ? acc.pricedEntries : undefined,
        roundSlot: slot,
        kind: stage,
        settled: stage === "settled",
        committedSol: acc.totalSol > 0 ? positionSol(acc.totalSol) : null,
        satAwarded: acc.totalSat > 0 ? formatSatFloat(acc.totalSat) : null,
        ranges,
        rangeSol: !acc.pricedEntries
          ? undefined
          : acc.perRangeSol.map((v) => (v > 0 ? positionSol(v) : null)),
        openPrice: isLive
          ? (status?.round?.liveOracleOpenUsd ?? meta?.openPriceUsd ?? null)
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

    // Archive sync is opt-in. Only complete, balanced entries can replace partial page totals.
    for (const row of verifiedArchives(
      portfolio?.archivedRounds ?? [],
      liveRaceSlot,
    )) {
      const totals = archivePosition(row);
      if (!totals) continue;
      const prior = bySlot.get(row.roundSlot);
      if (
        prior?.committedSol &&
        Number(prior.committedSol.replace(/,/g, "")) > row.stakeSol
      )
        continue;
      const meta = roundMetaBySlot.get(row.roundSlot);
      bySlot.set(row.roundSlot, {
        ...prior,
        ...totals,
        roundSlot: row.roundSlot,
        time: slotToTime(row.roundSlot, row.start),
        kind: "settled",
        settled: true,
        hasUnclaimed: prior?.hasUnclaimed ?? false,
        openPrice: meta?.openPriceUsd ?? null,
        closePrice: meta?.closePriceUsd ?? null,
        winningRange: row.winningRange ?? meta?.winningRange ?? null,
        exactHit: row.exactHits > 0,
        innerBps: row.rangeInnerBps,
        outerBps: row.rangeOuterBps,
        satAwarded:
          row.satAwarded > 0
            ? formatSatFloat(row.satAwarded)
            : prior?.satAwarded,
        btcAwarded:
          row.btcAwarded > 0
            ? formatBtcFloat(row.btcAwarded)
            : prior?.btcAwarded,
      });
    }

    // Active sessions queued slots (future or current entry round)
    for (const s of scopedSessions) {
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
              rangeSol[idx] = positionSol((s.perRoundSol * v) / total);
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
          committedSol: s.perRoundSol > 0 ? positionSol(s.perRoundSol) : null,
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
    status?.round?.liveRaceSlot,
    status?.round?.liveRaceStartSec,
    status?.round?.liveOracleOpenUsd,
    status?.round?.openPriceUsd,
    status?.round?.liveRaceInnerBps,
    status?.round?.liveRaceOuterBps,
    status?.round?.innerBps,
    status?.round?.outerBps,
    status?.streak,
    scopedSessions,
    leaderboard?.rounds,
    leaderboard?.roundsArchive,
    portfolio?.claimItems,
    portfolio?.history,
    portfolio?.settledItems,
    portfolio?.archivedRounds,
    selectedWalletId,
    cluster,
    raceEnd,
    expiredRace,
    plannedSlots,
  ]);

  // Live race entry start + final-60s closing warning for user's live position
  useEffect(() => {
    const curSlot = status?.round?.roundSlot ?? 0;
    const liveSlot = status?.round?.liveRaceSlot || Math.max(0, curSlot - 1);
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
        record: false,
      });
    }
    const liveRemSec = computeRemainingSec(roundEndsAtRef.current);
    if (
      roundPhaseStage.withinClosing60s &&
      liveRemSec > 4 &&
      liveRemSec <= 60 &&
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
        record: false,
      });
    }
  }, [
    status?.round,
    candleFeedMeta.livePrice,
    candleFeedMeta.open10m,
    candleFeedMeta.moveBps10m,
    roundPhaseStage.withinClosing60s,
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

  async function scheduleBatch(
    members: BatchMember[],
    adjusted?: number[],
    index = 0,
    token?: string,
  ) {
    if (
      core.mode !== "ready" ||
      cluster !== "devnet" ||
      batchRunning.current ||
      selectedWalletIdRef.current !== selectedWalletId
    )
      return;
    batchRunning.current = true;
    setContinuation(null);
    setBusy(true);
    const slots = plannedSlots.length ? plannedSlots : [effectiveEntrySlot];
    const mark = (id: string, message: string) =>
      setBatchResults((old) => ({ ...old, [id]: message }));
    let target = members[index];
    let submitting = false;
    try {
      if (
        currentBatchKey.current !== reviewedBatchKey.current ||
        batchKey !== reviewedBatchKey.current ||
        !slots[0] ||
        members.length < 2 ||
        members.some((m) => m.error) ||
        !status?.round.programId
      )
        throw Error("Review the schedule and wallets again.");
      const batchWeights = reviewedBatchWeights(
        members,
        weightsBps,
        slots.length,
        adjusted,
      );
      const strategy = adjusted
        ? draftAllocationPreset(batchWeights, presets).id
        : presetId;
      const fresh = await checkWalletBatch(
        core,
        members.slice(index),
        slots,
        status.round,
        strategy,
        (member) => {
          target = member;
        },
        mark,
        batchWeights.filter((w) => w > 0).length,
      );
      for (let i = index; i < members.length; i++) {
        target = members[i];
        const w = fresh.find((x) => x.id === target.id)!;
        if (
          currentBatchKey.current !== batchKey ||
          selectedWalletIdRef.current !== selectedWalletId
        )
          throw Error("Wallet or round changed. Review again.");
        submitting = true;
        const created = await createMiningSession(
          core,
          {
            walletId: w.id,
            walletHandle: w.handle,
            sessionPolicyHash: sessionPolicyHash(w, cluster),
            cluster,
            mode: "auto",
            strategyId: strategy,
            strategyVersion: savedStrategies.find((v) => v.id === strategy)
              ?.updatedAt,
            scheduleMode: scheduleDraft.scheduleMode,
            startMode: scheduleDraft.startMode,
            selectedSlots: slots,
            roundsCount: slots.length,
            perRoundSol: Number(target.perRound) / 1e9,
            depositSol: Number(target.deposit) / 1e9,
            rollingBudget: scheduleDraft.rollingBudget,
            autoClaim: !!w.policy.mining?.autoClaim,
            curve: weightsBpsToCurve80(batchWeights),
          },
          i === index ? token : undefined,
        );
        if (created.walletId !== w.id || !created.id)
          throw Error("Check session history before retrying.");
        submitting = false;
        mark(w.id, "Scheduled · " + created.id.slice(-6));
        setStepUpPending(null);
        setStepUpPassword("");
        setStepUpPasswordConfirm("");
      }
      setRecordsTab("active");
      if (
        !members
          .slice(0, index)
          .some((m) => !batchResults[m.id]?.startsWith("Scheduled · "))
      )
        setBatchOpen(false);
      void loadState();
    } catch (err) {
      const at = members.indexOf(target);
      if (
        submitting &&
        maybeHandleStepUp(
          err,
          "mining-session",
          (tok) => scheduleBatch(members, adjusted, at, tok),
          at === index ? token : undefined,
          target.id,
        )
      ) {
        mark(target.id, "Awaiting approval");
      } else {
        mark(
          target.id,
          (submitting ? "Check Active before retrying. " : "") +
            (err instanceof Error ? err.message : String(err)),
        );
        for (const m of members.slice(at + 1)) mark(m.id, "Not started");
        if (submitting) setContinuation(remainingBatch(members, at, adjusted));
        setRecordsTab("active");
        void loadState();
        setStepUpPending(null);
      }
    } finally {
      batchRunning.current = false;
      setBusy(false);
    }
  }

  const fundingLegs = weightsBps.filter((w) => w > 0).length;
  const canQuoteFunding =
    isLiveFeedRound &&
    currentWallet?.policy.mining?.cluster === cluster &&
    !currentWallet.policy.frozen &&
    !currentWallet.policy.draining;
  const estimates = useFunding(
    core,
    cluster,
    core.mode === "ready" &&
      canQuoteFunding &&
      !batchOpen &&
      subRoute === "mine" &&
      composerTab === "mine"
      ? [selectedWalletId]
      : [],
    plannedSlots[0] ?? effectiveEntrySlot,
    fundingLegs,
    plannedSlots.length || Math.max(1, roundsCount),
  );
  const funding = fundingStatus(
    canQuoteFunding ? estimates[selectedWalletId] : "unavailable",
    parseDecimalToLamports(amountStr) ?? 0n,
  );

  async function runPrimaryAction(stepUpToken?: string) {
    if (core.mode !== "ready") return;
    if (selectedWalletIdRef.current !== selectedWalletId) return;
    if (
      selectedWalletId &&
      (!currentWallet || walletFrozen || walletDraining)
    ) {
      setError(t("Choose an active mining wallet."));
      return;
    }
    if (
      cluster === "mainnet-beta" &&
      !verifiedMainnetSelection(status, manifest, currentWallet)
    ) {
      setError(
        status?.mainnetGateNote || t("Mainnet mining is not enabled yet."),
      );
      return;
    }
    if (selectedWalletId && funding.blocked) {
      setError(funding.label);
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
      if (!selectedWalletId) {
        openAddMiningWallet();
        return;
      }
      if (!isScheduledOrMulti) {
        const activeBucketCount = weightsBps.filter((w) => w > 0).length;
        const res = await submitMiningCommit(
          core,
          {
            expectedRound: entrySlot,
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
          ...commitReceipt(res.ledger, entrySlot),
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
            sessionPolicyHash: sessionPolicyHash(wallet, cluster),
            cluster,
            strategyId: presetId,
            strategyVersion: savedStrategies.find((v) => v.id === presetId)
              ?.updatedAt,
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
        title: res.ledgers?.some(
          (l) => (l as { state?: string })?.state !== "confirmed",
        )
          ? "Claim submitted"
          : "Claim All confirmed",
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
    if (
      !selectedWalletId ||
      selectedWalletIdRef.current !== selectedWalletId ||
      portfolio?.walletId !== selectedWalletId ||
      portfolio.cluster !== cluster ||
      staking?.walletId !== selectedWalletId ||
      staking.cluster !== cluster
    )
      return;
    const expectedAtoms = units(portfolio.vestedSatAtoms) ?? 0n;
    if (
      !portfolio.balancesReady ||
      !portfolio.walletPublicKey ||
      portfolio.walletPublicKey !== currentWallet?.publicKey ||
      units(portfolio.satBalanceAtoms) === null
    ) {
      setError(
        "Wait for the selected wallet balance before claiming and staking.",
      );
      return;
    }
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
        title: "Claim confirmed",
        detail: `${res.count} claim ${res.count === 1 ? "tx" : "txs"} confirmed`,
        txSignature: confirmedSigs[0],
        category: "claim",
        sound: "win",
      });
      const loaded = await loadState();
      if (selectedWalletIdRef.current !== selectedWalletId) return;
      const fresh =
        loaded?.walletId === selectedWalletId && loaded.portfolio
          ? loaded.portfolio
          : await fetchMiningPortfolio(core, cluster, selectedWalletId).catch(
              () => null,
            );
      const stakeAtoms = newlyClaimedStake(portfolio, fresh, expectedAtoms);
      if (
        stakeAtoms < 1_000_000_000n ||
        selectedWalletIdRef.current !== selectedWalletId
      ) {
        setNotice(
          "Claim confirmed. Staking skipped because a new credit of at least 1 WENSAT could not be verified for this wallet.",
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
    setNotice("");
    try {
      const res = await fetchMiningWalletLedger(
        core,
        selectedWalletId,
        cluster,
        true,
        200,
      );
      if (selectedWalletIdRef.current !== selectedWalletId) return;
      await loadState();
      if (selectedWalletIdRef.current !== selectedWalletId) return;
      setNotice(
        `Archive checked. ${res.rounds?.length ?? 0} rounds in local history.`,
      );
    } catch (err) {
      if (selectedWalletIdRef.current !== selectedWalletId) return;
      // Background portfolio refreshes clear the shared form error.
      setNotice(err instanceof Error ? err.message : "Archive sync failed.");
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
    if (
      !selectedWalletId ||
      selectedWalletIdRef.current !== selectedWalletId ||
      staking?.walletId !== selectedWalletId ||
      staking.cluster !== cluster
    )
      return;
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
    if (
      selectedWalletIdRef.current !== selectedWalletId ||
      !scopedSessions.some((s) => s.id === id) ||
      (kind === "deposit" && !canStartTask)
    )
      return;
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
    setMainnetConsent(false);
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
    if (!keeperStatus || busy) return;
    if (!reviewSweep) {
      setReviewSweep(true);
      return;
    }
    setReviewSweep(false);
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
    const pins = cluster === "mainnet-beta" ? mainnetPins(manifest) : null;
    if (cluster === "mainnet-beta" && (!pins || !mainnetConsent)) return;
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
            allowPasswordlessSessions:
              cluster === "devnet" &&
              activeWallet?.policy.mining?.allowPasswordlessSessions,
            autoStakeWensat: Boolean(
              activeWallet?.policy.mining?.autoStakeWensat,
            ),
            allowFallbackCrank: Boolean(
              activeWallet?.policy.mining?.allowFallbackCrank,
            ),
            ...pins,
            allowMainnet: cluster === "mainnet-beta" && mainnetConsent,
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
    if (
      !activeWallet ||
      (cluster === "mainnet-beta" &&
        !verifiedMainnetSelection(status, manifest, activeWallet))
    )
      return;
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
            allowPasswordlessSessions:
              cluster === "devnet" && mp?.allowPasswordlessSessions,
            allowFallbackCrank: Boolean(mp?.allowFallbackCrank),
            ...(cluster === "mainnet-beta" ? mainnetPins(manifest) : null),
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
                stepUpPending.bindingDigest,
              )
            : await requestMiningStepUpToken(
                core,
                stepUpPassword,
                stepUpPending.action,
                stepUpPending.targetId ?? selectedWalletId,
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
      const wid = stepUpPending.targetId ?? selectedWalletId;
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

  function applyTechnicalWeights(rawWeights: number[], sourceLabel?: string) {
    applyPreset(draftAllocationPreset(rawWeights, presets));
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
    const result = found?.winningRange != null ? found : streakFound;
    if (
      result?.winningRange != null &&
      RANGE_LABELS[result.winningRange] &&
      result.openPriceUsd &&
      result.closePriceUsd
    ) {
      const start = result === found ? found.start : undefined;
      setInspectedMarketRound({
        roundSlot: slot,
        startSec: start,
        endSec: start ? start + 600 : undefined,
        openPriceUsd: result.openPriceUsd,
        closePriceUsd: result.closePriceUsd,
        moveBps: result.moveBps,
        winningRange: result.winningRange,
        code: result.code || RANGE_LABELS[result.winningRange],
      });
    } else {
      setInspectedMarketRound(null);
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
    if (
      portfolio?.walletId !== selectedWalletId ||
      portfolio.cluster !== cluster ||
      selectedWalletIdRef.current !== selectedWalletId
    ) {
      setError(t("Refresh the selected wallet before claiming."));
      return;
    }
    const slotItems = (portfolio.claimItems ?? []).filter(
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
          if (selectedWalletIdRef.current !== selectedWalletId)
            throw new Error("Wallet changed. Check remaining claims.");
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
    applyPreset(draftAllocationPreset(weights, presets));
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
    if (selectedWalletIdRef.current !== selectedWalletId) return;
    if (
      selectedWalletId &&
      (!currentWallet || walletFrozen || walletDraining)
    ) {
      setError(t("Choose an active mining wallet."));
      return;
    }
    if (
      cluster === "mainnet-beta" &&
      !verifiedMainnetSelection(status, manifest, currentWallet)
    ) {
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
    setTaskGroup(null);
    setAutoStrategyId(targetId);
    setAutoBinding({
      wallet: selectedWalletId,
      cluster,
      version: savedStrategies.find((s) => s.id === targetId)?.updatedAt,
    });
    setAutoBucketsBps(
      Array.isArray(bucketsBps) && bucketsBps.length === 5
        ? [...bucketsBps]
        : [...weightsBps],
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
    if (
      !canStartTask ||
      !autoPlanReady ||
      selectedWalletIdRef.current !== currentWallet?.id ||
      (!taskGroup && !taskBudget) ||
      !intervalValid
    )
      return;
    setBusy(true);
    setError("");
    setNotice("");
    const activeStrategyId = autoStrategyId || presetId;
    const curveHint = autoBucketsBps
      ? ` [${autoBucketsBps.map((w) => Math.round(w / 100)).join("/")}%]`
      : "";
    try {
      const ivSec = Number(autoIntervalSec);
      const scheduleSpec =
        autoSchedule === "interval"
          ? { intervalSec: ivSec }
          : autoSchedule === "continuous"
            ? { intervalSec: 60, eventFilter: autoEventFilter.trim() }
            : { eventFilter: autoEventFilter.trim() || "mining.round.opened" };
      const created =
        taskGroup && groupReview && cluster === "devnet"
          ? await createMiningTaskGroup(
              core,
              {
                requestId: taskGroup.requestId,
                name: autoName.trim() || "Mining · " + activeStrategyId,
                strategyId: activeStrategyId,
                version: autoBinding?.version,
                scheduleKind: autoSchedule,
                intervalSec: autoSchedule === "interval" ? ivSec : undefined,
                weightsBps: autoBucketsBps ?? [],
                totalLamports: Number(groupReview.total),
                maxRounds: groupReview.maxRounds,
                budgetLamports: Number(groupReview.budget),
                feeLimitLamports: groupReview.feeLimit ?? undefined,
                rentLimitLamports: groupReview.rentLimit ?? undefined,
                members: groupReview.members.map(
                  ({ walletId, publicKey, policyHash, lamports }) => ({
                    walletId,
                    publicKey,
                    policyHash,
                    lamports,
                  }),
                ),
              },
              stepUpToken,
            )
          : await createUniversalTask(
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
                    currentWallet?.handle ||
                    currentWallet?.id ||
                    selectedWalletId,
                  venue: "wen_mining",
                  cluster,
                },
                attachments: {
                  personaId:
                    autoExecMode === "standalone" ? undefined : "miner",
                  skillIds:
                    autoExecMode === "standalone"
                      ? []
                      : [
                          "wen-btc-10m-regime",
                          "wen-range-ev-calc",
                          "wen-onchain-pool-inspector",
                        ],
                  strategyId: activeStrategyId,
                  miningMode: autoBinding?.version ? "saved" : "fixed",
                  miningVersion: autoBinding?.version,
                  miningWeightsBps: autoBucketsBps ?? undefined,
                },
                constraints: {
                  stopOnReversal: false,
                  cooldownSec: 30,
                  maxSpendLamports: taskBudget ?? undefined,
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
      setNotice(
        Array.isArray(created)
          ? `Saved ${created.length} wallet tasks.`
          : `Created mining task: ${created.name}`,
      );
      setTaskGroup(null);
      await loadState();
      setAutomationModalOpen(true);
    } catch (err) {
      maybeHandleStepUp(
        err,
        "task-activate",
        (tok) => submitAutomateTask(tok),
        stepUpToken,
        taskGroup?.requestId ??
          (autoName.trim() || `Mining · ${activeStrategyId}`),
      );
    } finally {
      setBusy(false);
    }
  }

  async function pauseMiningMembers(group: string, member?: string) {
    if (
      busy ||
      core.mode !== "ready" ||
      cluster !== "devnet" ||
      !group.startsWith("mine_")
    )
      return;
    const rows = miningTasks.filter(
      (t) =>
        t.goalDomain === "mining" &&
        t.swarmGroupId === group &&
        t.executionBinding.cluster === cluster,
    );
    if (!rows.some(taskInScope)) return;
    const targets = rows.filter(
      (t) => t.status === "active" && (member === undefined || member === t.id),
    );
    if (!targets.length) return;
    setBusy(true);
    setError("");
    try {
      const active = await listUniversalTasks(core, {
        goal: "mining",
        status: "active",
        limit: 200,
      });
      const current = active.filter(
        (t) =>
          t.swarmGroupId === group &&
          t.executionBinding.cluster === cluster &&
          (member === undefined || member === t.id),
      );
      if (
        active.length >= 200 ||
        current.length !== targets.length ||
        !targets.every((t) =>
          current.some(
            (a) =>
              a.id === t.id &&
              a.executionBinding.walletHandle ===
                t.executionBinding.walletHandle,
          ),
        ) ||
        !rows.some(taskInScope)
      ) {
        await loadState();
        setError("The active task list changed. Review Tasks before pausing.");
        return;
      }
      const outcome = await Promise.allSettled(
        targets.map((t) =>
          pauseUniversalTask(core, t.id, "Paused from Mine Active"),
        ),
      );
      await loadState();
      const failed = targets.filter((task, i) => {
        const result = outcome[i];
        return (
          result.status === "rejected" ||
          result.value?.id !== task.id ||
          result.value.status !== "paused"
        );
      });
      if (failed.length)
        setError(
          "Could not confirm pause for " +
            failed.map((t) => t.name).join(", ") +
            ". Check Tasks.",
        );
      else
        setNotice(
          "Paused future entries. Funded rounds continue to settlement.",
        );
    } catch {
      setError("Could not verify active tasks. Check Tasks before retrying.");
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleMiningTask(
    task: UniversalTask,
    stepUpToken?: string,
  ) {
    if (core.mode !== "ready") return;
    if (!taskInScope(task) || (task.status !== "active" && !canStartTask))
      return;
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
    if (!taskInScope(task) || !canStartTask || task.status !== "active") return;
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
    pushToast({
      tone: "warn",
      title: `Round #${curSlot} Reveal Open`,
      detail: "Your committed entry is ready to reveal",
      roundSlot: curSlot,
      category: "alert",
      eventKey: "reveal",
      sound: "reveal",
      durationMs: 10_000,
      record: false,
    });
  }, [
    revealAlertEnabled,
    status?.round?.roundSlot,
    status?.round?.phase,
    hasUnrevealedDirect,
    pushToast,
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

  // Global power-user keyboard shortcuts (1–5 subroutes, / search focus, Esc closes modals)
  useEffect(() => {
    if (typeof window === "undefined") return;
    const anyModalOpen =
      marketsOpen ||
      rulesOpen ||
      curveInfoOpen ||
      shortcutsOpen ||
      Boolean(settingsModalTab) ||
      scheduleOpen ||
      !!replacementSource ||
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
        setMarketsOpen(false);
        setRulesOpen(false);
        setCurveInfoOpen(false);
        return;
      }
      if (anyModalOpen || !uiPrefs.shortcuts.mine) return;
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
        const nextLayout =
          uiPrefs.layoutPreset === "flipped" ? "default" : "flipped";
        updateUiPrefs({ layoutPreset: nextLayout });
        return;
      }
      if (
        subRoute === "mine" &&
        !e.shiftKey &&
        (e.key === "s" || e.key === "S")
      ) {
        e.preventDefault();
        setChartExpanded((v) => !v);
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
    uiPrefs.shortcuts.mine,
    uiPrefs.layoutPreset,
    updateUiPrefs,
    marketsOpen,
    rulesOpen,
    curveInfoOpen,
    shortcutsOpen,
    settingsModalTab,
    scheduleOpen,
    replacementSource,
    allocModalOpen,
    saveStratOpen,
    walletPolicyOpen,
    automationModalOpen,
    automateOpen,
    stepUpPending,
  ]);

  const mainnetLocked =
    cluster === "mainnet-beta" &&
    !verifiedMainnetSelection(status, manifest, currentWallet);
  const walletFrozen = Boolean(currentWallet?.policy.frozen);
  const walletDraining = Boolean(currentWallet?.policy?.draining);
  const taskBudget = miningTaskBudget(amountStr);
  const autoBudget = computeMiningBudget({
    depositInput: amountStr,
    roundsCount: 1,
    weightsBps: autoBucketsBps ?? [],
  });
  const autoSaved = savedStrategies.find((x) => x.id === autoStrategyId);
  const groupReview = taskGroup
    ? reviewTaskGroup(taskGroup, wallets, autoBucketsBps ?? [])
    : null;
  const autoPlanReady =
    autoBinding?.wallet === selectedWalletId &&
    autoBinding.cluster === cluster &&
    (taskGroup
      ? cluster === "devnet" &&
        groupReview?.valid &&
        !autoSaved?.rules?.length &&
        taskGroup.amounts[selectedWalletId] !== undefined
      : autoBudget.valid) &&
    autoBinding.version === autoSaved?.updatedAt &&
    !autoSaved?.pipeline &&
    !autoSaved?.schedule;
  const intervalValid =
    autoSchedule !== "interval" ||
    (Number.isSafeInteger(Number(autoIntervalSec)) &&
      Number(autoIntervalSec) >= 15 &&
      (!taskGroup || Number(autoIntervalSec) <= 86400));
  const canStartTask = Boolean(
    currentWallet && !walletDraining && !walletFrozen && !mainnetLocked,
  );
  function taskInScope(task: UniversalTask) {
    return (
      currentWallet &&
      selectedWalletIdRef.current === currentWallet.id &&
      miningTaskScope(
        task.executionBinding,
        cluster,
        currentWallet.id,
        currentWallet.handle,
      ) === "selected"
    );
  }
  const { scopedMiningTasks, unboundTasks } = useMemo(() => {
    const scopedMiningTasks: UniversalTask[] = [];
    let unboundTasks = 0;
    for (const task of miningTasks) {
      const scope = miningTaskScope(
        task.executionBinding,
        cluster,
        currentWallet?.id ?? "",
        currentWallet?.handle,
      );
      if (scope === "selected") scopedMiningTasks.push(task);
      if (scope === "unbound") unboundTasks++;
    }
    return { scopedMiningTasks, unboundTasks };
  }, [miningTasks, cluster, currentWallet?.id, currentWallet?.handle]);
  const keeperStatus = selfKeeper?.cluster === cluster ? selfKeeper : null;
  const activeMiningTaskCount = scopedMiningTasks.filter(
    (tk) => tk.status === "active",
  ).length;
  const activeSessionsCount = useMemo(
    () => scopedSessions.filter((s) => s.status === "active").length,
    [scopedSessions],
  );
  const feedLifetimeMs = candleFeedMeta.activeFeed.endsWith("-rest")
    ? 10000
    : 5000;
  useEffect(() => {
    if (candleFeedMeta.fixture || candlesObservedAtMs === null) {
      setCandlesTimedOut(false);
      return;
    }
    const thresholdMs = feedLifetimeMs;
    const elapsed = Date.now() - candlesObservedAtMs;
    if (elapsed > thresholdMs) {
      setCandlesTimedOut(true);
      return;
    }
    setCandlesTimedOut(false);
    const id = window.setTimeout(
      () => setCandlesTimedOut(true),
      thresholdMs - elapsed + 50,
    );
    return () => window.clearTimeout(id);
  }, [candlesObservedAtMs, feedLifetimeMs, candleFeedMeta.fixture]);

  const candlesAreStale = candleFeedMeta.fixture
    ? false
    : Boolean(candleFeedMeta.stale) ||
      Boolean(lifecycle?.recorder?.stale) ||
      candlesTimedOut;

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

  const revealUntilStr = formatRevealTime(keeperStatus?.nextRevealAt);

  // Distinct claimable rounds + staking BTC (accurate badge count matching WEN)
  const claimBadgeCount = useMemo(
    () =>
      claimMode === "manual"
        ? claimSummary(portfolio?.claimItems ?? [], staking?.claimableBtc).count
        : 0,
    [claimMode, portfolio?.claimItems, staking?.claimableBtc],
  );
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

  const mineStatusItems = useMemo<StatusDotItem[]>(() => {
    const oracleThreshold = round?.oracleQuorumThreshold ?? 2;
    const oracleOnlineCount = oracleStatus
      ? oracleStatus.online
      : Math.max(round?.oracleOpenVotes ?? 0, round?.oracleCloseVotes ?? 0);
    const oracleReading = oracleStatus
      ? `${oracleOnlineCount}/${oracleStatus.total} ${oracleStatus.quorumMet ? t("Online") : t("Degraded")}`
      : `${oracleOnlineCount} ${t("votes")} · ${oracleThreshold} ${t("required")}`;
    const oracleOk = oracleStatus
      ? oracleStatus.quorumMet
      : Boolean(round?.oracleHealthy);
    const offline = !telemetryOnline || core.mode === "error";
    const oracleTone: StatusDotItem["tone"] = offline
      ? "danger"
      : oracleStatus || (round?.oracleQuorumThreshold ?? 0) > 0
        ? oracleOk
          ? "ok"
          : "warn"
        : "muted";
    const oracleTooltip = offline
      ? `${t("Oracle")} · ${t("Offline")}`
      : oracleStatus || (round?.oracleQuorumThreshold ?? 0) > 0
        ? `${t("Oracle")} · ${oracleReading}`
        : `${t("Oracle")} · ${t("Reconnecting")}`;
    const oracleAlertText = offline
      ? t("Offline")
      : (oracleStatus || (round?.oracleQuorumThreshold ?? 0) > 0) && !oracleOk
        ? t("Oracle degraded")
        : undefined;
    const items: StatusDotItem[] = [
      {
        id: "oracle",
        label: t("Oracle"),
        tone: oracleTone,
        tooltip: oracleTooltip,
        alertText: oracleAlertText,
        onClick: () => {
          setOracleModalOpen(true);
          void refreshOracleStatus();
        },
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
    return items;
  }, [
    core.mode,
    lifecycle,
    oracleStatus,
    refreshOracleStatus,
    round?.oracleCloseVotes,
    round?.oracleHealthy,
    round?.oracleOpenVotes,
    round?.oracleQuorumThreshold,
    t,
    telemetryOnline,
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
    setPresetId("custom");
    setSelectedBucket(null);
    setWeightsBps([...smartMoneyWeightsBps.weights]);
    setNotice(
      smartMoneyWeightsBps.fromTop10
        ? "Loaded Top-10 ROI Smart Money A–E skew."
        : "Loaded recent hit-rate A–E skew.",
    );
  }, [smartMoneyWeightsBps]);

  const smartActive = smartMoneyWeightsBps.weights.every(
    (w, i) => weightsBps[i] === w,
  );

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
        funding.blocked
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
  const livePool = liveMiningPool(round);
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
    const baseRaceStartMs =
      round?.endsAt && round.endsAt > 0
        ? round.endsAt * 1000
        : Math.ceil(Date.now() / 600_000) * 600_000;
    const startHm = new Intl.DateTimeFormat(undefined, {
      hour: "2-digit",
      minute: "2-digit",
      hourCycle: "h23",
    }).format(baseRaceStartMs + offset * 600_000);
    return { heading, offset, startHm };
  }, [
    round?.roundSlot,
    round?.endsAt,
    scheduleDraft.startMode,
    plannedSlots,
    roundsCount,
  ]);
  const mobileDepositLamports = parseDecimalToLamports(amountStr);
  const mobileInsufficient = funding.short > 0n;
  const mobileNeedsWallet = !selectedWalletId;
  const mobileCtaDisabled =
    busy ||
    Boolean(protoStats?.paused) ||
    mainnetLocked ||
    (!mobileNeedsWallet &&
      (walletFrozen ||
        walletDraining ||
        !modalBudget.valid ||
        funding.blocked ||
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
          : walletFrozen
            ? "Wallet frozen"
            : walletDraining
              ? "Wallet Draining"
              : funding.blocked
                ? funding.label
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

  function renderMinePaneBody(_pane: MinePaneInstance, activeTab: MinePaneTab) {
    const kind = activeTab.kind;
    if (kind === "chart") {
      return (
        <div className="mine-chart-pane-host trd-ff-pane-body is-chart is-flush">
          <MineMarketChart
            tileId={activeTab.id}
            onChartNotice={setNotice}
            candles={candles}
            tenMinCandles={tenMinCandles}
            interval={candleInterval}
            onIntervalChange={setCandleInterval}
            round={round}
            endsAtSec={effectiveRoundEndsAtSec}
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
            onApplyPresetFromTechnicals={applyTechnicalWeights}
            onPulseHitRatesChange={setPulseHitRates}
            walletOwner={walletOwner}
            showPreviewBands={displayPrefs.showPreviewBands}
            onTogglePreviewBands={(next) =>
              updateDisplayPrefs({ showPreviewBands: next })
            }
            showHitBar={displayPrefs.showHitBar}
            onToggleHitBar={(next) => updateDisplayPrefs({ showHitBar: next })}
            chartHeightPx={null}
            onClaimUserRound={handleClaimUserRound}
            onInspectUserRound={handleInspectUserRound}
            onCloneUserRound={handleCloneUserRound}
            claimBusy={busy}
            onPriceAlertTriggered={handlePriceAlertTriggered}
          />
        </div>
      );
    }

    if (kind === "records") {
      return (
        <>
          {recordsTab !== "active" && !chartExpanded && (
            <MineActiveSessionsStrip
              sessions={scopedSessions}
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
            claimMode={claimMode}
            key={cluster + ":" + selectedWalletId}
            walletLabel={currentWallet?.name}
            historyReady={historyReady}
            walletStatus={
              <>
                {currentWallet && (
                  <MineReadiness
                    wallet={currentWallet}
                    portfolio={portfolio}
                    round={round}
                    lifecycle={lifecycle}
                    keeper={selfKeeper}
                    signer={signerState}
                    age={candlesObservedAtMs}
                    stale={candlesAreStale}
                    feed={candleFeedMeta.activeFeed}
                    quota={heliusQuota}
                    ends={effectiveRoundEndsAtSec ?? 0}
                    historyOK={
                      historyReady && currentWallet.id === selectedWalletId
                    }
                    refreshing={historyState === "refreshing"}
                    tasksOK={tasksOK}
                  />
                )}
                {cluster === "devnet" && (
                  <GroupProgress
                    compact
                    tasks={miningTasks}
                    wallets={wallets}
                    selected={selectedWalletId}
                    core={core}
                    select={selectMiningWallet}
                    busy={busy}
                    pause={pauseMiningMembers}
                  />
                )}
                {wallets.length > 1 ? (
                  <MineWalletActivity
                    key={cluster}
                    entrySlot={round?.roundSlot ?? 0}
                    core={core}
                    wallets={wallets}
                    selected={selectedWalletId}
                    cluster={cluster}
                    onSelect={selectMiningWallet}
                    refresh={JSON.stringify(batchResults)}
                  />
                ) : null}
              </>
            }
            onWalletOverview={
              wallets.length ? () => setOverviewOpen(true) : undefined
            }
            liveMarker={userChartMarkers.find(
              (m) =>
                m.roundSlot ===
                  (status?.round?.liveRaceSlot ||
                    (status?.round?.roundSlot ?? 0) - 1) &&
                (m.kind === "live" || m.kind === "settling"),
            )}
            liveQuote={liveMiningQuote(
              round,
              candlesObservedAtMs,
              !candlesAreStale && !candleFeedMeta.fixture,
            )}
            activeTab={recordsTab}
            onTabChange={setRecordsTab}
            round={round}
            stats={protoStats}
            staking={staking}
            leaderboard={leaderboard}
            sessions={scopedSessions}
            portfolio={portfolio}
            protocolRounds={leaderboard?.rounds ?? []}
            streak={status?.streak ?? []}
            userWeightsBps={weightsBps}
            cluster={cluster}
            selectedWalletId={selectedWalletId}
            walletOwner={walletOwner}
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
            onClaimAsset={(asset, item) => void handleClaimAsset(asset, item)}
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
              setNotice(`Loaded Range ${String.fromCharCode(65 + sel)} bias.`);
            }}
            onNavigateSub={(sub) => navigate(`mine/${sub}`)}
          />
        </>
      );
    }

    if (kind === "depth") {
      return (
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
      );
    }

    if (kind === "composer") {
      return (
        <MineComposer
          claimMode={claimMode}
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
          funding={funding}
          walletName={currentWallet?.name}
          onBatch={
            cluster === "devnet" && wallets.length > 1 && currentWallet
              ? () => {
                  reviewedBatchKey.current = batchKey;
                  setBatchResults({});
                  setContinuation(null);
                  setBatchOpen(true);
                }
              : undefined
          }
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
          roundEndsAtSec={effectiveRoundEndsAtSec}
          roundPhaseStage={roundPhaseStage}
          effectiveEntrySlot={effectiveEntrySlot}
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
          walletFrozen={walletFrozen}
          walletDraining={walletDraining}
        />
      );
    }

    if (kind === "stake") {
      return (
        <Suspense
          fallback={<div className="mine-subpage-loading">Loading…</div>}
        >
          <MineStakePage
            portfolio={portfolio}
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
                  if (
                    stk?.walletId === walletAtCall &&
                    stk.cluster === cluster &&
                    selectedWalletIdRef.current === walletAtCall
                  ) {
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
      );
    }

    if (kind === "portfolio") {
      return (
        <Suspense
          fallback={<div className="mine-subpage-loading">Loading…</div>}
        >
          <MinePortfolioPage
            claimMode={claimMode}
            portfolio={portfolio}
            staking={staking}
            stats={protoStats}
            leaderboard={leaderboard}
            sessions={scopedSessions}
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
            onOpenWallets={
              wallets.length ? () => setOverviewOpen(true) : undefined
            }
            onOpenPolicy={openWalletPolicyModal}
            onAddWallet={openAddMiningWallet}
            onRefresh={() => void loadState()}
            onNavigateMine={() => navigate("mine")}
            onNavigateStake={() => navigate("mine/stake")}
            onOpenRound={(slot) => {
              handleInspectUserRound(slot);
              setNotice(`Opened Round #${slot} in Mine.`);
            }}
            onReplayCurve={(weights) => {
              setPresetId("custom");
              setSelectedBucket(null);
              setWeightsBps(weights);
              setNotice("Loaded round allocation into Mine composer.");
            }}
          />
        </Suspense>
      );
    }

    if (kind === "assets") {
      return (
        <Suspense
          fallback={<div className="mine-subpage-loading">Loading…</div>}
        >
          <MineAssetsPage
            onOpenWallets={
              wallets.length ? () => setOverviewOpen(true) : undefined
            }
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
              setNotice("Loaded curve into Mine composer.");
            }}
          />
        </Suspense>
      );
    }

    // Standalone Journal pane
    return (
      <MineJournalPane
        key={JSON.stringify([cluster, selectedWalletId, walletOwner])}
        onWalletOverview={
          wallets.length ? () => setOverviewOpen(true) : undefined
        }
        selectedWalletId={selectedWalletId}
        walletOwner={walletOwner}
        portfolio={portfolio}
        round={round}
        stats={protoStats}
        protocolRounds={leaderboard?.rounds ?? []}
        sessions={scopedSessions}
        syncingArchive={syncingArchive}
        onSyncArchive={() => void handleSyncWalletArchive()}
        onPersistJournalNote={(slot, note, tags) =>
          void handlePersistJournalNote(slot, note, tags ?? [])
        }
        onOpenRound={(slot) => {
          handleInspectUserRound(slot);
          setNotice(`Opened Round #${slot} in Mine.`);
        }}
      />
    );
  }

  return (
    <section
      className="wrx fased-mine-root mine-shell is-mine-terminal"
      data-corners={uiPrefs.cornerStyle}
      data-font-scale={uiPrefs.fontScale}
      data-layout={uiPrefs.layoutPreset}
      data-contrast={uiPrefs.highContrast ? "high" : "normal"}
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
          {subRoute === "mine" && (
            <>
              <div ref={mineTemplatesRef} className="mine-tg-menu-wrap">
                <button
                  type="button"
                  className={`mine-icon-pill${mineTemplatesOpen ? " is-active" : ""}`}
                  data-testid="mine-templates-btn"
                  title={`${t("Templates")}: ${t(activeMineTemplate.name)}`}
                  aria-label={`${t("Templates")}: ${t(activeMineTemplate.name)}`}
                  aria-expanded={mineTemplatesOpen}
                  onClick={() => {
                    setMineTemplatesOpen((v) => !v);
                    setMineAddPaneOpen(false);
                  }}
                >
                  <LayoutDashboard size={14} aria-hidden="true" />
                </button>
                {mineTemplatesOpen && (
                  <TerminalTemplatesPopover
                    t={t}
                    menuTestId="mine-templates-menu"
                    resetTestId="mine-reset-layout-btn"
                    customListTestId="mine-custom-templates-list"
                    saveBtnTestId="mine-save-template-btn"
                    saveInputTestId="mine-save-template-input"
                    saveSubmitTestId="mine-save-template-submit"
                    defaultCustomName={`${t(activeMineTemplate.name)} Custom`}
                    builtIn={MINE_TEMPLATES.map((tpl) => ({
                      id: tpl.id,
                      label: t(tpl.name),
                      description: t(tpl.description),
                      active: mineTermState.activeTemplateId === tpl.id,
                      testId: `mine-template-${tpl.id}`,
                    }))}
                    customTemplates={mineTermState.customTemplates.map(
                      (tpl) => ({
                        id: tpl.id,
                        name: tpl.name,
                        meta: `${tpl.panes.length} ${t("panes")}`,
                        testId: `mine-custom-template-${tpl.id}`,
                        deleteTestId: `mine-delete-template-${tpl.id}`,
                      }),
                    )}
                    onSelectBuiltIn={handleSelectMineTemplate}
                    onResetLayout={handleResetMineLayout}
                    onApplyCustomTemplate={handleApplyMineCustomTemplate}
                    onDeleteCustomTemplate={handleDeleteMineCustomTemplate}
                    onSaveCustomTemplate={handleSaveMineCustomTemplate}
                  />
                )}
              </div>

              <div ref={mineAddPaneRef} className="mine-tg-menu-wrap">
                <button
                  type="button"
                  className={`mine-icon-pill${mineAddPaneOpen ? " is-active" : ""}`}
                  data-testid="mine-add-pane-btn"
                  title={t("Add Pane")}
                  aria-label={t("Add Pane")}
                  aria-expanded={mineAddPaneOpen}
                  onClick={() => {
                    setMineAddPaneOpen((v) => !v);
                    setMineTemplatesOpen(false);
                  }}
                >
                  <Plus size={14} aria-hidden="true" />
                </button>
                {mineAddPaneOpen && (
                  <div
                    className="mine-tg-addpane-drawer"
                    data-testid="mine-add-pane-drawer"
                  >
                    <div className="mine-tg-pop-head">
                      <strong>{t("Add Pane")}</strong>
                      <button
                        type="button"
                        className="fased-tg-ico-btn"
                        aria-label={t("Close")}
                        onClick={() => setMineAddPaneOpen(false)}
                      >
                        <X size={11} aria-hidden="true" />
                      </button>
                    </div>
                    <div className="mine-tg-addpane-groups">
                      {MINE_PANE_GROUPS.map((grp) => (
                        <div key={grp.id} className="mine-tg-addpane-grp">
                          <span className="mine-tg-addpane-lbl">
                            {t(grp.label)}
                          </span>
                          <div className="mine-tg-addpane-grid">
                            {MINE_PANE_CATALOG.filter(
                              (e) => e.group === grp.id,
                            ).map((entry) => (
                              <button
                                key={entry.kind}
                                type="button"
                                className="mine-tg-addpane-item"
                                data-testid={`mine-add-pane-${entry.kind}`}
                                onClick={() => {
                                  commitMinePanes(
                                    addMinePane(activeMinePanes, entry.kind),
                                  );
                                  setMineAddPaneOpen(false);
                                }}
                              >
                                <MinePaneIcon kind={entry.kind} size={12} />
                                <span>{t(entry.label)}</span>
                              </button>
                            ))}
                          </div>
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            </>
          )}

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

          {cluster === "mainnet-beta" && (
            <button
              type="button"
              className="mine-lifecycle-pill is-warn"
              disabled={busy}
              onClick={() =>
                currentWallet
                  ? openWalletPolicyModal()
                  : switchWallet({ cluster: "devnet", id: "" })
              }
            >
              {mainnetLocked ? "Mainnet · Locked" : "Mainnet · Real SOL"}
            </button>
          )}
          {!currentWallet && otherWallets.length > 0 && (
            <button
              type="button"
              className="mine-wallet-pill"
              disabled={
                busy ||
                (otherCluster === "mainnet-beta" && !mainnetPins(manifest))
              }
              onClick={() =>
                switchWallet({ cluster: otherCluster, id: otherWallets[0].id })
              }
            >
              {otherWallets[0].name} · {otherCluster}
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
                  {otherWallets.map((w) => (
                    <button
                      key={w.id}
                      role="menuitem"
                      type="button"
                      className="mine-wallet-menu-item"
                      disabled={
                        busy ||
                        !!stepUpPending ||
                        !!vaultUnlockPending ||
                        (otherCluster === "mainnet-beta" &&
                          !mainnetPins(manifest))
                      }
                      onClick={() =>
                        switchWallet({ cluster: otherCluster, id: w.id })
                      }
                    >
                      <strong>{w.name}</strong>
                      <code>
                        {otherCluster === "devnet"
                          ? "Devnet"
                          : mainnetPins(manifest)
                            ? "Mainnet · Real SOL"
                            : "Mainnet · Awaiting verified release"}
                      </code>
                    </button>
                  ))}

                  <div className="mine-wallet-menu-sep" />
                  {currentWallet && (
                    <button
                      type="button"
                      role="menuitem"
                      className="mine-wallet-menu-item"
                      disabled={busy}
                      onClick={() => {
                        setWalletMenuOpen(false);
                        setReplacementSource(currentWallet.id);
                      }}
                    >
                      <span className="mine-wallet-menu-action">
                        <ArrowLeftRight size={13} aria-hidden="true" />
                        <span>
                          {walletDraining
                            ? t("Exit progress")
                            : t("Replace wallet")}
                        </span>
                      </span>
                    </button>
                  )}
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
              endsAtSec={effectiveRoundEndsAtSec}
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
          <div className="mine-tg-stage">
            <MineLeftRail
              round={round}
              stats={protoStats}
              leaderboard={leaderboard}
              change24hPct={change24hPct}
              onOpenMarkets={() => setMarketsOpen(true)}
              onNavigateSub={(sub) => navigate(`mine/${sub}`)}
            />

            {(lifecycle?.stage === "pricing_only" ||
              (isBootstrap && protoStats)) && (
              <div className="mine-tg-banners">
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
                            {formatSatFloat(protoStats.lpSat, {
                              compact: true,
                            })}{" "}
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
              </div>
            )}

            <MineTerminalGrid
              t={t}
              panes={activeMinePanes}
              activeTemplateId={mineTermState.activeTemplateId}
              mobileView={mobileView}
              chartExpanded={chartExpanded}
              onChartExpandedChange={setChartExpanded}
              renderPaneBody={renderMinePaneBody}
              onCommitPanes={commitMinePanes}
              onRemovePane={(id) =>
                commitMinePanes(removeMinePane(activeMinePanes, id))
              }
              onAddPaneTab={(id, kind) =>
                commitMinePanes(addMinePaneTab(activeMinePanes, id, kind))
              }
              onSelectPaneTab={(id, tabId) =>
                commitMinePanes(selectMinePaneTab(activeMinePanes, id, tabId))
              }
              onRemovePaneTab={(id, tabId) =>
                commitMinePanes(removeMinePaneTab(activeMinePanes, id, tabId))
              }
            />
          </div>

          {mobileView === "mine" && composerTab === "mine" && (
            <div
              className="mine-mobile-action"
              role="region"
              aria-label="Round action bar"
            >
              <MineOutcome budget={modalBudget} round={round} />
              <span>
                <small>{mobileTargetInfo.heading}</small>
                {selectedWalletId && !mainnetLocked && (
                  <FundingLine status={funding} />
                )}
                <RoundCountdown
                  mode="mobile"
                  endsAtSec={effectiveRoundEndsAtSec}
                  rawPhase={round?.phase}
                  isLiveRound={isLiveFeedRound}
                  offset={mobileTargetInfo.offset}
                  startHm={mobileTargetInfo.startHm}
                />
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
              onOpenWallets={
                wallets.length ? () => setOverviewOpen(true) : undefined
              }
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
              onCompareExecution={
                wallets.length
                  ? (label, rates) => setOverviewOpen({ label, rates })
                  : undefined
              }
              strategyTasks={scopedMiningTasks}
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
              claimMode={claimMode}
              portfolio={portfolio}
              staking={staking}
              stats={protoStats}
              leaderboard={leaderboard}
              sessions={scopedSessions}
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
              onOpenWallets={
                wallets.length ? () => setOverviewOpen(true) : undefined
              }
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
              portfolio={portfolio}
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
                    if (
                      stk?.walletId === walletAtCall &&
                      stk.cluster === cluster &&
                      selectedWalletIdRef.current === walletAtCall
                    ) {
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
          <span
            className="wrx-tel-item"
            title={
              livePool
                ? `Round #${livePool.roundSlot} · Live SOL pool`
                : "Live pool unavailable"
            }
          >
            Pool{" "}
            {livePool
              ? `${formatSolFloat(livePool.poolSol, { compact: true })} SOL`
              : "—"}
          </span>
          <span className="wrx-tel-item wrx-tel-hide-md">
            {livePool ? entryCountLabel(livePool.entries) : "— entries"}
          </span>
          <span className="wrx-tel-group-right">
            {heliusQuota && (
              <button
                type="button"
                className={`wrx-tel-item wrx-tel-quota${heliusQuota.warning80Pct ? " is-warn" : ""}`}
                title={`Solana RPC credits today (${heliusQuota.creditsToday.toLocaleString()}${heliusQuota.dailyCreditBudget ? ` / ${heliusQuota.dailyCreditBudget.toLocaleString()}` : ""}) — open Quotas`}
                onClick={() => navigate("data/exchanges")}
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

      {notice && (
        <p className="wrx-toast mine-floating-toast" role="status">
          {notice}
        </p>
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

      {currentWallet && replacementSource === currentWallet.id && (
        <MineWalletReplacement
          core={core}
          source={currentWallet}
          cluster={cluster}
          isCurrent={() => selectedWalletIdRef.current === replacementSource}
          onClose={() => setReplacementSource("")}
          onAdd={() => {
            setReplacementSource("");
            openAddMiningWallet();
          }}
          onManage={() => {
            setReplacementSource("");
            navigate("wallets/accounts");
          }}
          onSwitch={(fresh, id) => {
            setWallets(fresh);
            selectMiningWallet(id);
          }}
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
              <MineAllocationFit
                error={modalBudget.error}
                weights={weightsBps}
                deposit={modalBudget.depositLamports}
                rounds={modalBudget.rounds}
                disabled={busy}
                onApply={(next) =>
                  applyPreset(draftAllocationPreset(next, presets))
                }
              />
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

            {cluster === "mainnet-beta" && (
              <label>
                <input
                  type="checkbox"
                  checked={mainnetConsent}
                  onChange={(e) => setMainnetConsent(e.target.checked)}
                />{" "}
                Allow Mainnet mining with real SOL under these limits, including
                automatic confirmations and claims. Signed release #
                {manifest?.sequence} · {manifest?.mainnetProgramId}
              </label>
            )}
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
                disabled={
                  busy ||
                  !selectedWalletId ||
                  (cluster === "mainnet-beta" &&
                    (!mainnetConsent || !mainnetPins(manifest)))
                }
                onClick={() => void savePolicy()}
              >
                Save Limits
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {overviewOpen && (
        <MineWalletOverview
          replay={typeof overviewOpen === "object" ? overviewOpen : undefined}
          beforeSlot={round?.liveRaceSlot || (round?.roundSlot ?? 1) - 1}
          key={JSON.stringify([
            cluster,
            ...wallets.map((w) => [w.id, w.publicKey]),
          ])}
          wallets={wallets}
          cluster={cluster}
          core={core}
          tasks={miningTasks}
          onSelect={(id) => {
            selectMiningWallet(id);
            setOverviewOpen(false);
          }}
          onClose={() => setOverviewOpen(false)}
        />
      )}
      {batchOpen && (
        <MineWalletBatch
          core={core}
          round={round}
          wallets={wallets}
          initial={selectedWalletId}
          amount={amountStr}
          weights={weightsBps}
          slots={plannedSlots.length ? plannedSlots : [effectiveEntrySlot]}
          consecutive={scheduleHasConsecutive}
          onClose={() => setBatchOpen(false)}
          continuation={continuation}
          onSchedule={(members, adjusted, index) =>
            void scheduleBatch(members, adjusted, index)
          }
          busy={busy}
          results={batchResults}
          reviewChanged={batchKey !== reviewedBatchKey.current}
        />
      )}
      {automationModalOpen && (
        <Dialog
          title={t("Mining Tasks")}
          className="mine-dialog"
          onClose={() => setAutomationModalOpen(false)}
        >
          <div className="mine-modal-form">
            <div className="mine-task-context">
              <label>
                <span>Mining wallet · {cluster}</span>
                {wallets.length > 0 ? (
                  <select
                    aria-label="Mining wallet"
                    disabled={busy}
                    value={currentWallet?.id ?? ""}
                    onChange={(e) => selectMiningWallet(e.currentTarget.value)}
                  >
                    {!currentWallet && (
                      <option value="" disabled>
                        Select wallet
                      </option>
                    )}
                    {wallets.map((w) => (
                      <option key={w.id} value={w.id}>
                        {w.name} · {shortAddr(w.publicKey)}
                        {w.policy?.draining ? " · Draining" : ""}
                      </option>
                    ))}
                  </select>
                ) : (
                  <span>No mining wallet connected</span>
                )}
              </label>
              <div>
                <span>Self-keeper</span>
                <strong>
                  {!keeperStatus
                    ? "Unknown"
                    : keeperStatus.lastError
                      ? "Check required"
                      : keeperStatus.running
                        ? "Running"
                        : "Stopped"}
                </strong>
                <small>
                  {keeperStatus?.lastSweepAt
                    ? "Last sweep " +
                      new Date(
                        keeperStatus.lastSweepAt * 1000,
                      ).toLocaleTimeString()
                    : "No sweep recorded"}
                </small>
              </div>
            </div>
            {cluster === "devnet" && (
              <GroupProgress
                tasks={miningTasks}
                wallets={wallets}
                selected={selectedWalletId}
                core={core}
                select={selectMiningWallet}
              />
            )}
            {unboundTasks > 0 && (
              <span className="mine-muted-note">
                {unboundTasks} without a complete wallet or network binding.
                Review in Tasks.
              </span>
            )}
            <div className="mine-tasks-drawer-head">
              <strong>
                Scheduled Mining Tasks ({activeMiningTaskCount}/
                {scopedMiningTasks.length} active)
              </strong>
              <div className="mine-task-actions">
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy || !canStartTask}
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
                No scheduled tasks for this wallet on {cluster}.
              </p>
            ) : (
              <div className="wt-hairline-table">
                {scopedMiningTasks.map((tk) => (
                  <div key={tk.id} className="wt-hairline-row mine-task-row">
                    <div className="mine-task-meta">
                      <span className="mine-task-title">{tk.name}</span>
                      <span className="mine-muted-note">
                        {humanizeExecMode(tk.execMode)} ·{" "}
                        {humanizeScheduleKind(tk.scheduleKind)} ·{" "}
                        {taskRoundProgress(tk) || tk.runCount + " runs"}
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
                        disabled={
                          busy ||
                          (tk.status === "completed" &&
                            !!tk.constraints.miningMaxRounds) ||
                          (tk.status !== "active" && !canStartTask)
                        }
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
                        disabled={
                          busy || !canStartTask || tk.status !== "active"
                        }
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
                  {keeperStatus
                    ? `${keeperStatus.activeRoundCommits} reveals · ${keeperStatus.pendingClaimsCount} claims`
                    : "Unavailable"}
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
                  {manifest?.sequence || keeperStatus?.manifestSequence
                    ? `v${manifest?.sequence || keeperStatus?.manifestSequence} · `
                    : ""}
                  {manifest?.status ||
                    keeperStatus?.manifestStatus ||
                    "Unknown"}
                </span>
              </div>
            </div>

            <div className="mine-muted-note" aria-live="polite">
              {reviewSweep ? (
                <>
                  This checks all eligible wallets on every enabled network,
                  including Mainnet if enabled. Wallet policies apply.{" "}
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => setReviewSweep(false)}
                  >
                    Cancel
                  </button>
                </>
              ) : (
                "Keeper sweeps cover all eligible wallets and enabled networks."
              )}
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
                disabled={busy || !keeperStatus}
                onClick={() => void handleTriggerSweep()}
              >
                {reviewSweep ? "Confirm sweep" : "Review sweep"}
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
            {cluster === "devnet" &&
              currentWallet &&
              (wallets.length > 1 || taskGroup) && (
                <label className="mine-batch-row">
                  <input
                    type="checkbox"
                    checked={!!taskGroup}
                    onChange={(e) =>
                      setTaskGroup(
                        e.target.checked
                          ? {
                              requestId: crypto
                                .randomUUID()
                                .replaceAll("-", ""),
                              amounts: { [currentWallet.id]: amountStr },
                              maxRounds: "2",
                            }
                          : null,
                      )
                    }
                  />
                  Multiple wallets
                </label>
              )}
            {taskGroup && !!autoSaved?.rules?.length && (
              <small role="alert">
                Choose a fixed allocation for multiple wallets.
              </small>
            )}
            {taskGroup && groupReview && (
              <TaskGroupFields
                core={core}
                weights={autoBucketsBps ?? []}
                round={round}
                draft={taskGroup}
                wallets={wallets}
                selected={selectedWalletId}
                amount={amountStr}
                review={groupReview}
                change={setTaskGroup}
              />
            )}
            <div className="mine-automate-grid">
              {!taskGroup && (
                <>
                  {" "}
                  <div className="mine-field">
                    <label htmlFor="mine-auto-mode">Engine Mode</label>
                    <select
                      id="mine-auto-mode"
                      className="mine-modal-input"
                      value={autoExecMode}
                      onChange={(e) =>
                        setAutoExecMode(e.target.value as ExecMode)
                      }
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
                      <option value="semi_auto">
                        Semi-Auto · evaluate only
                      </option>
                      <option value="manual">Manual</option>
                      <option value="auto">Autonomous</option>
                    </select>
                  </div>
                </>
              )}{" "}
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
                  {taskGroup &&
                    intervalValid &&
                    Number(autoIntervalSec) > 600 && (
                      <small>
                        Every {Math.ceil(Number(autoIntervalSec) / 600)} rounds,
                        rounded up to full 10-minute rounds.
                      </small>
                    )}
                </div>
              ) : (
                <div className="mine-field">
                  <label htmlFor="mine-auto-event">Round Trigger</label>
                  <select
                    id="mine-auto-event"
                    className="mine-modal-input"
                    disabled={!!taskGroup}
                    value={taskGroup ? "mining.round.opened" : autoEventFilter}
                    onChange={(e) => setAutoEventFilter(e.target.value)}
                  >
                    <option value="mining.round.opened">New round opens</option>
                    <option value="mining.round.settled">Round settles</option>
                  </select>
                </div>
              )}
            </div>
            <div className="mine-muted-note">
              {currentWallet ? (
                <>
                  {currentWallet.name} · {shortAddr(currentWallet.publicKey)} ·{" "}
                  {cluster}
                </>
              ) : (
                "Select a mining wallet"
              )}
              <br />
              {presets.find((p) => p.id === (autoStrategyId || presetId))
                ?.name ||
                autoStrategyId ||
                presetId ||
                "Custom"}{" "}
              ·{" "}
              {taskGroup
                ? "Per-wallet limits"
                : taskBudget
                  ? `Spend cap ${amountStr} SOL`
                  : "Enter at least 0.01 SOL with up to 9 decimal places in Mine."}
              {autoBucketsBps && (
                <div>
                  {autoBinding?.version
                    ? "Saved rules · version " + autoBinding.version
                    : "Fixed A–E"}{" "}
                  · {autoBucketsBps.map((b) => b / 100 + "%").join(" / ")}
                  {!autoPlanReady &&
                    (!taskGroup ||
                      (groupReview?.valid && !autoSaved?.rules?.length)) && (
                      <p role="alert">
                        {(!taskGroup && autoBudget.error) ||
                          (autoSaved?.pipeline || autoSaved?.schedule
                            ? "Use a session for scheduled strategies and pipelines."
                            : "Wallet or strategy changed. Reopen Automate.")}
                      </p>
                    )}
                </div>
              )}
              {!intervalValid && (
                <div>
                  {taskGroup
                    ? "Use 15–86,400 whole seconds."
                    : "Use a whole number of seconds, at least 15."}
                </div>
              )}
              {walletDraining && (
                <div>Draining wallets cannot start new tasks.</div>
              )}
              {mainnetLocked && <div>Mainnet is disabled.</div>}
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
                disabled={
                  busy ||
                  !canStartTask ||
                  !autoPlanReady ||
                  (!taskGroup && !taskBudget) ||
                  !intervalValid
                }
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
            if (batchOpen && stepUpPending.targetId) {
              const id = stepUpPending.targetId;
              setBatchResults((old) => ({
                ...old,
                [id]: "Approval cancelled · check Active",
              }));
            }
            setStepUpPending(null);
            setStepUpError("");
          }}
        >
          {taskGroup &&
            groupReview &&
            stepUpPending.action === "task-activate" && (
              <div className="mine-muted-note">
                Recurring Devnet mining ·{" "}
                {groupReview.members
                  .map(
                    (m) =>
                      (wallets.find((w) => w.id === m.walletId)?.name ??
                        "Unavailable") +
                      " " +
                      (m.lamports / 1e9).toFixed(9) +
                      " SOL",
                  )
                  .join(" · ")}{" "}
                per round · {groupReview.rounds} scheduled rounds per wallet ·{" "}
                {formatRetailAmount(groupReview.spend, 9)} SOL maximum across
                all wallets · {groupReview.feeInput} SOL fees and{" "}
                {groupReview.rentInput} SOL rent allowed per wallet per round
              </div>
            )}
          {batchOpen && stepUpPending.targetId && (
            <strong>
              {wallets.find((w) => w.id === stepUpPending.targetId)?.name} · …
              {wallets
                .find((w) => w.id === stepUpPending.targetId)
                ?.publicKey.slice(-5)}
            </strong>
          )}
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
                  if (batchOpen && stepUpPending.targetId) {
                    const id = stepUpPending.targetId;
                    setBatchResults((old) => ({
                      ...old,
                      [id]: "Approval cancelled · check Active",
                    }));
                  }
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
                  : `${round?.oracleHealthy ? t("Healthy") : t("Degraded")} (${Math.max(round?.oracleOpenVotes ?? 0, round?.oracleCloseVotes ?? 0)} ${t("votes")} · ${round?.oracleQuorumThreshold ?? 2} ${t("required")})`}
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

            <MineOracleHistory
              key={[cluster, round?.programId, round?.ledgerId].join(":")}
              cluster={cluster}
              latest={(round?.liveRaceSlot || (round?.roundSlot ?? 1) - 1) - 1}
            />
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
      <MineDocumentTitle
        round={round}
        endsAtSec={effectiveRoundEndsAtSec}
        hasUnrevealedDirect={hasUnrevealedDirect}
      />
    </section>
  );
}
