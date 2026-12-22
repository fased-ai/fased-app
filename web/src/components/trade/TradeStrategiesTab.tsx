import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
} from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  CandlestickChart,
  Check,
  Download,
  ExternalLink,
  Eye,
  History,
  Pause,
  Play,
  Plus,
  RotateCcw,
  Search,
  Shield,
  Trash2,
  Upload,
  Zap,
} from "../../icons";
import { Dialog } from "../shared";
import {
  applyParamsToScriptSource,
  buildEquityPolyline,
  deleteLabScript,
  formatScriptCategory,
  formatSignedPct,
  getLabRun,
  listLabRuns,
  listLabScripts,
  listScriptVersions,
  normalizeHistogramHeights,
  restoreScriptVersion,
  runLabBacktest,
  runLabMonteCarlo,
  runLabValidation,
  runLabWalkForward,
  saveLabScript,
  slugifyScriptId,
  type BacktestResult,
  type LabScript,
  type MonteCarloFanPoint,
  type MonteCarloMethod,
  type MonteCarloResult,
  type ScriptVersion,
  type TradeFill,
  type ValidationRunRecord,
  type ValidationRunSummary,
  type WalkForwardMode,
  type WalkForwardObjective,
  type WalkForwardResult,
} from "../../quantlab-desk";
import {
  fetchCustomFeeds,
  venueDisplayName,
  type CustomFeedSummary,
} from "../../market-data";
import { FasedScriptEditor } from "./FasedScriptEditor";
import {
  getTradeAccounts,
  selectedTradeAccount,
  type TradeAccountOption,
} from "../../trade-engine";
import {
  saveTaskDraft,
  activateUniversalTask,
  createUniversalTask,
  getTaskDetail,
  listUniversalTasks,
  pauseUniversalTask,
  runUniversalTaskNow,
  saveTaskGraph,
  taskStatusLabel,
  type TaskRun,
  type UniversalTask,
  type WorkflowGraph,
} from "../../tasks";
import { VisualFlowCanvas } from "../tasks/VisualFlowCanvas";
import {
  HubCapabilityBadges,
  HubInspectModal,
  HubRegistryBar,
  HubTrustPill,
} from "./HubRegistryControls";
import {
  buildStrategyWorkflowGraph,
  STRATEGY_WORKFLOW_TEMPLATES,
  TRADE_WORKFLOW_SEED_KEY,
} from "./strategy-workflow-templates";
import {
  installHubDeskBlueprintTemplate,
  TRADE_WORKSPACES_STORAGE_KEY,
} from "../../trade-workspaces";
import {
  buildStrategyTaskDraft,
  exportScriptToHub,
  exportTaskToHub,
  forkHubPackage,
  installHubPackage,
  isIndicatorScript,
  isLocalCollisionError,
  isStrategyHubPackage,
  listHubPackages,
  listHubSources,
  MAX_SCRIPT_IMPORT_BYTES,
  parseScriptBundle,
  serializeScriptBundle,
  type HubInstallPin,
  type HubPackage,
  type HubSource,
  type InstallBindings,
} from "../../hub-library";

const SCRIPT_CATEGORIES = [
  "trend",
  "mean_reversion",
  "breakout",
  "volatility",
  "indicator",
] as const;

const STRATEGY_VENUES = [
  "hyperliquid",
  "lighter",
  "solana",
  "binance",
  "dex",
  "yahoo",
  "bybit",
  "okx",
  "coinbase",
  "deribit",
  "fred",
  "custom",
] as const;

function parseDateBoundSec(raw: string, endOfDay: boolean): number | undefined {
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  const ms = Date.parse(`${trimmed}T${endOfDay ? "23:59:59Z" : "00:00:00Z"}`);
  if (!Number.isFinite(ms) || ms <= 0) return undefined;
  return Math.floor(ms / 1000);
}

function formatTsShort(sec: number): string {
  if (!Number.isFinite(sec) || sec <= 0) return "—";
  return new Date(sec * 1000).toISOString().slice(0, 16).replace("T", " ");
}

function formatDateShort(sec: number): string {
  if (!Number.isFinite(sec) || sec <= 0) return "—";
  return new Date(sec * 1000).toISOString().slice(5, 10);
}

type MonteCarloFanGeometry = {
  outerBand: string;
  innerBand: string;
  medianLine: string;
  actualLine: string;
  capitalY: number;
  ruinY: number;
  minEq: number;
  maxEq: number;
};

function buildMonteCarloFanGeometry(
  bands: MonteCarloFanPoint[],
  initialCapital: number,
  ruinThresholdPct: number,
  width = 360,
  height = 124,
): MonteCarloFanGeometry | null {
  if (!bands || bands.length < 2) return null;
  const padX = 6;
  const padY = 8;
  const ruinEq = initialCapital * Math.max(0, 1 - ruinThresholdPct / 100);
  let minEq = initialCapital;
  let maxEq = initialCapital;
  for (const pt of bands) {
    for (const v of [pt.p5, pt.p25, pt.p50, pt.p75, pt.p95, pt.actual]) {
      if (Number.isFinite(v)) {
        if (v < minEq) minEq = v;
        if (v > maxEq) maxEq = v;
      }
    }
  }
  const padVal = Math.max(initialCapital * 0.005, (maxEq - minEq) * 0.08);
  minEq -= padVal;
  maxEq += padVal;
  const span = Math.max(1e-6, maxEq - minEq);
  const toX = (idx: number) =>
    padX + (idx / Math.max(1, bands.length - 1)) * (width - padX * 2);
  const toY = (val: number) =>
    padY + (1 - (val - minEq) / span) * (height - padY * 2);

  const outerTop = bands.map(
    (pt, i) => `${toX(i).toFixed(1)},${toY(pt.p95).toFixed(1)}`,
  );
  const outerBot = [...bands].reverse().map((pt, revIdx) => {
    const i = bands.length - 1 - revIdx;
    return `${toX(i).toFixed(1)},${toY(pt.p5).toFixed(1)}`;
  });
  const innerTop = bands.map(
    (pt, i) => `${toX(i).toFixed(1)},${toY(pt.p75).toFixed(1)}`,
  );
  const innerBot = [...bands].reverse().map((pt, revIdx) => {
    const i = bands.length - 1 - revIdx;
    return `${toX(i).toFixed(1)},${toY(pt.p25).toFixed(1)}`;
  });

  return {
    outerBand: [...outerTop, ...outerBot].join(" "),
    innerBand: [...innerTop, ...innerBot].join(" "),
    medianLine: bands
      .map((pt, i) => `${toX(i).toFixed(1)},${toY(pt.p50).toFixed(1)}`)
      .join(" "),
    actualLine: bands
      .map((pt, i) => `${toX(i).toFixed(1)},${toY(pt.actual).toFixed(1)}`)
      .join(" "),
    capitalY: toY(initialCapital),
    ruinY: ruinEq >= minEq ? toY(ruinEq) : -1,
    minEq,
    maxEq,
  };
}

const DEFAULT_SCRIPT_SOURCE =
  'const ef = ema(close, 8);\nconst es = ema(close, 21);\nplot("EF", ef, "accent", "overlay");\nstrategy({ long: crossover(ef, es), exitLong: crossunder(ef, es), stopLossPct: 2.0 });';

export function TradeStrategiesTab({
  defaultVenue,
  defaultSymbol,
  defaultInterval,
  onScriptsChanged,
  onPlotOnChart,
  onPlotBacktestOnChart,
  onOpenTasksTrigger,
  onOpenTasks,
}: {
  defaultVenue: string;
  defaultSymbol: string;
  defaultInterval: string;
  onScriptsChanged?: (scripts: LabScript[]) => void;
  onPlotOnChart: (
    venue: string,
    symbol: string,
    interval: string,
    scriptId: string,
  ) => void;
  onPlotBacktestOnChart?: (
    venue: string,
    symbol: string,
    interval: string,
    scriptId: string,
    scriptName: string,
    trades: TradeFill[],
  ) => void;
  onOpenTasksTrigger: () => void;
  onOpenTasks?: () => void;
}) {
  const core = useCore();
  const { t } = useUI();

  const [railMode, setRailMode] = useState<"library" | "hub">("library");
  const [studioMode, setStudioMode] = useState<"script" | "workflow">("script");
  const [selectedWorkflowId, setSelectedWorkflowId] = useState("");
  const [workflowLatestRun, setWorkflowLatestRun] = useState<TaskRun | null>(
    null,
  );
  const [searchQuery, setSearchQuery] = useState("");
  const [scripts, setScripts] = useState<LabScript[]>([]);
  const [hubPackages, setHubPackages] = useState<HubPackage[]>([]);
  const [hubSources, setHubSources] = useState<HubSource[]>([]);
  const [lastPublishedPkg, setLastPublishedPkg] = useState<HubPackage | null>(
    null,
  );
  const [inspectHubPkg, setInspectHubPkg] = useState<HubPackage | null>(null);
  const [pendingWorkflowSeed, setPendingWorkflowSeed] = useState<{
    templateId: string;
    venue?: string;
    symbol?: string;
    lowerPrice?: number;
    upperPrice?: number;
    levels?: number;
  } | null>(null);
  const [tradingTasks, setTradingTasks] = useState<UniversalTask[]>([]);
  const [installedTaskNotice, setInstalledTaskNotice] = useState("");

  const [selectedScriptId, setSelectedScriptId] = useState("");
  const [scriptIdInput, setScriptIdInput] = useState("custom-ema-rsi");
  const [scriptNameInput, setScriptNameInput] = useState("Custom Strategy");
  const [scriptCatInput, setScriptCatInput] = useState("trend");
  const [scriptSourceInput, setScriptSourceInput] = useState(
    DEFAULT_SCRIPT_SOURCE,
  );

  const [venue, setVenue] = useState(defaultVenue || "hyperliquid");
  const [symbol, setSymbol] = useState(defaultSymbol || "BTC");
  const [interval, setInterval] = useState(defaultInterval || "1h");
  const [barsLimit, setBarsLimit] = useState(500);
  const [fromDate, setFromDate] = useState("");
  const [toDate, setToDate] = useState("");
  const [initialCapital, setInitialCapital] = useState(10000);
  const [makerFeeBps, setMakerFeeBps] = useState(2);
  const [takerFeeBps, setTakerFeeBps] = useState(5);
  const [slippageBps, setSlippageBps] = useState(5);
  const [fundingBps8h, setFundingBps8h] = useState(1);
  const [leverage, setLeverage] = useState(1);
  const [pyramiding, setPyramiding] = useState(1);
  const [holdoutPct, setHoldoutPct] = useState(30);
  const [paramOverrides, setParamOverrides] = useState<Record<string, number>>(
    {},
  );
  const [customFeeds, setCustomFeeds] = useState<CustomFeedSummary[]>([]);
  const [tradeAccounts, setTradeAccounts] = useState<TradeAccountOption[]>([
    { id: "paper", label: "Paper", kind: "paper", executionMode: "paper" },
  ]);
  const [deployOpen, setDeployOpen] = useState(false);
  const [deployAccountId, setDeployAccountId] = useState("paper");
  const [deployTrigger, setDeployTrigger] = useState<"bar_close" | "webhook">(
    "bar_close",
  );
  const [deployLossCap, setDeployLossCap] = useState(100);

  const [versionsOpen, setVersionsOpen] = useState(false);
  const [scriptVersions, setScriptVersions] = useState<ScriptVersion[]>([]);
  const [versionsLoading, setVersionsLoading] = useState(false);

  const [backtest, setBacktest] = useState<BacktestResult | null>(null);
  const [validationRun, setValidationRun] =
    useState<ValidationRunRecord | null>(null);
  const [recentRuns, setRecentRuns] = useState<ValidationRunSummary[]>([]);
  const [valTab, setValTab] = useState<
    "backtest" | "four_gate" | "walk_forward" | "monte_carlo"
  >("backtest");
  const [wfFolds, setWfFolds] = useState(5);
  const [wfTrainRatio, setWfTrainRatio] = useState(70);
  const [wfMode, setWfMode] = useState<WalkForwardMode>("expanding");
  const [wfObjective, setWfObjective] =
    useState<WalkForwardObjective>("sharpe");
  const [wfResult, setWfResult] = useState<WalkForwardResult | null>(null);
  const [mcIters, setMcIters] = useState(1000);
  const [mcMethod, setMcMethod] = useState<MonteCarloMethod>("iid_bootstrap");
  const [mcBlockSize, setMcBlockSize] = useState(4);
  const [mcRuinPct, setMcRuinPct] = useState(50);
  const [mcSeed, setMcSeed] = useState(42);
  const [mcResult, setMcResult] = useState<MonteCarloResult | null>(null);
  const [wfCatFilter, setWfCatFilter] = useState<"all" | "trading" | "news">(
    "all",
  );
  const [importOpen, setImportOpen] = useState(false);
  const [importRaw, setImportRaw] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const userEditedScriptRef = useRef(false);

  const selectScriptRecord = useCallback((s: LabScript) => {
    userEditedScriptRef.current = false;
    setSelectedScriptId(s.id);
    setScriptIdInput(s.id);
    setScriptNameInput(s.name);
    setScriptCatInput(s.category || "trend");
    setScriptSourceInput(s.source);
    setParamOverrides({});
    setVersionsOpen(false);
  }, []);

  const coreRef = useRef(core);
  coreRef.current = core;
  const selectedScriptIdRef = useRef(selectedScriptId);
  selectedScriptIdRef.current = selectedScriptId;
  const onScriptsChangedRef = useRef(onScriptsChanged);
  onScriptsChangedRef.current = onScriptsChanged;

  const loadLab = useCallback(async () => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready") return;
    try {
      const [
        scRes,
        runsRes,
        hubRes,
        srcRes,
        taskRes,
        newsTaskRes,
        feedsRes,
        accRes,
      ] = await Promise.all([
        listLabScripts(curCore),
        listLabRuns(curCore, 12),
        listHubPackages(curCore).catch(() => ({
          wenHeld: true,
          satStatus: "deferred_wen_hold",
          packages: [] as HubPackage[],
          fixtureMode: false,
        })),
        listHubSources(curCore).catch(() => ({
          sources: [] as HubSource[],
          count: 0,
        })),
        listUniversalTasks(curCore, { goal: "trading", limit: 15 }).catch(
          () => [] as UniversalTask[],
        ),
        listUniversalTasks(curCore, { goal: "news", limit: 15 }).catch(
          () => [] as UniversalTask[],
        ),
        fetchCustomFeeds(curCore).catch(() => [] as CustomFeedSummary[]),
        getTradeAccounts(curCore).catch(
          () =>
            [
              {
                id: "paper",
                label: "Paper",
                kind: "paper",
                executionMode: "paper",
              },
            ] as TradeAccountOption[],
        ),
      ]);
      const list = scRes.scripts ?? [];
      setScripts(list);
      onScriptsChangedRef.current?.(list);
      setRecentRuns(runsRes.runs ?? []);
      setHubPackages(hubRes.packages ?? []);
      setHubSources(srcRes.sources ?? []);
      const mergedTasksMap = new Map<string, UniversalTask>();
      for (const tk of [...(taskRes ?? []), ...(newsTaskRes ?? [])]) {
        mergedTasksMap.set(tk.id, tk);
      }
      setTradingTasks(Array.from(mergedTasksMap.values()));
      setCustomFeeds(feedsRes ?? []);
      setTradeAccounts(
        accRes.length > 0
          ? accRes
          : [
              {
                id: "paper",
                label: "Paper",
                kind: "paper",
                executionMode: "paper",
              },
            ],
      );
      const strategies = list.filter((s) => !isIndicatorScript(s));
      if (
        strategies.length > 0 &&
        !selectedScriptIdRef.current &&
        !userEditedScriptRef.current
      ) {
        selectScriptRecord(
          strategies.find((s) => s.id === "ema-rsi-trend") ?? strategies[0],
        );
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load strategies"),
      );
    }
  }, [core.mode, core.request, selectScriptRecord, t]);

  useEffect(() => {
    void loadLab();
  }, [loadLab]);

  const deployWorkflowTemplate = useCallback(
    async (
      templateId: string,
      opts?: {
        venue?: string;
        symbol?: string;
        interval?: string;
        scriptId?: string;
        scriptName?: string;
        lowerPrice?: number;
        upperPrice?: number;
        levels?: number;
        accountId?: string;
        walletHandle?: string;
        triggerMode?: "bar_close" | "webhook";
        dailyLossCapUsd?: number;
      },
    ) => {
      if (coreRef.current.mode !== "ready") return;
      const effectiveTplId =
        opts?.triggerMode === "webhook" ? "wf-tv-webhook" : templateId;
      const tpl =
        STRATEGY_WORKFLOW_TEMPLATES.find((t) => t.id === effectiveTplId) ??
        STRATEGY_WORKFLOW_TEMPLATES[0];
      const useVenue = opts?.venue || venue || "hyperliquid";
      const rawUseSym = (opts?.symbol || symbol || "BTC").trim();
      const useSymbol =
        useVenue.trim().toLowerCase() === "solana"
          ? rawUseSym
          : rawUseSym.includes(":")
            ? (() => {
                const [dex, coin] = rawUseSym.split(":", 2);
                return `${dex.toLowerCase()}:${(coin || "").toUpperCase()}`;
              })()
            : rawUseSym.toUpperCase();
      const schedKind =
        opts?.triggerMode === "webhook" ? "event" : tpl.scheduleKind;
      const schedSpec =
        schedKind === "interval"
          ? { intervalSec: tpl.intervalSec }
          : {
              eventFilter:
                opts?.triggerMode === "webhook"
                  ? "webhook.tradingview"
                  : tpl.eventFilter || "world.urgent",
            };
      const lossCap =
        opts?.dailyLossCapUsd && opts.dailyLossCapUsd > 0
          ? opts.dailyLossCapUsd
          : undefined;
      setBusy(true);
      setError("");
      setNotice("");
      try {
        const created = await createUniversalTask(coreRef.current, {
          name: opts?.scriptName
            ? `${opts.scriptName} · ${useSymbol}`
            : `${useSymbol} ${tpl.name}`,
          goalDomain: tpl.category === "news" ? "news" : "trading",
          goalObjective: tpl.description,
          scheduleKind: schedKind,
          scheduleSpec: schedSpec,
          execMode: tpl.execMode,
          approvalPolicy: "semi_auto",
          executionBinding: {
            venue: useVenue,
            symbol: useSymbol,
            ...(opts?.accountId && opts.accountId !== "paper"
              ? { accountId: opts.accountId }
              : {}),
            ...(opts?.walletHandle ? { walletHandle: opts.walletHandle } : {}),
          },
          attachments: opts?.scriptId
            ? { scriptId: opts.scriptId, strategyId: opts.scriptId }
            : undefined,
          constraints: {
            ...(tpl.macroBlackoutMin
              ? { macroBlackoutMin: tpl.macroBlackoutMin }
              : {}),
            ...(lossCap ? { dailyLossCapUsd: lossCap } : {}),
            stopOnReversal: true,
          },
          status: "draft",
          createdVia: "ui",
        });
        const graph = buildStrategyWorkflowGraph(effectiveTplId, {
          venue: useVenue,
          symbol: useSymbol,
          interval: opts?.interval || interval,
          scriptId: opts?.scriptId,
          scriptName: opts?.scriptName,
          lowerPrice: opts?.lowerPrice,
          upperPrice: opts?.upperPrice,
          levels: opts?.levels,
        });
        const withGraph = await saveTaskGraph(
          coreRef.current,
          created.id,
          graph,
        );
        await loadLab();
        setDeployOpen(false);
        setStudioMode("workflow");
        setSelectedWorkflowId(withGraph.task.id);
        setNotice(`${tpl.name} (${useSymbol})`);
      } catch (err) {
        setError(err instanceof Error ? err.message : t("Error"));
      } finally {
        setBusy(false);
      }
    },
    [venue, symbol, loadLab, t],
  );

  // Pick up Copilot or visual action workflow handoff and require explicit confirmation
  // before creating any task (never auto-create tasks on navigation).
  useEffect(() => {
    if (core.mode !== "ready") return;
    try {
      const raw = sessionStorage.getItem(TRADE_WORKFLOW_SEED_KEY);
      if (!raw) return;
      sessionStorage.removeItem(TRADE_WORKFLOW_SEED_KEY);
      const parsed = JSON.parse(raw) as {
        templateId?: string;
        venue?: string;
        symbol?: string;
        lowerPrice?: number;
        upperPrice?: number;
        levels?: number;
      };
      setStudioMode("workflow");
      if (parsed.templateId) {
        setPendingWorkflowSeed({
          templateId: parsed.templateId,
          venue: parsed.venue,
          symbol: parsed.symbol,
          lowerPrice: parsed.lowerPrice,
          upperPrice: parsed.upperPrice,
          levels: parsed.levels,
        });
      }
    } catch {
      /* ignore malformed seed */
    }
  }, [core.mode]);

  useEffect(() => {
    if (studioMode !== "workflow" || tradingTasks.length === 0) return;
    if (
      !selectedWorkflowId ||
      !tradingTasks.some((tk) => tk.id === selectedWorkflowId)
    ) {
      setSelectedWorkflowId(tradingTasks[0].id);
    }
  }, [studioMode, tradingTasks, selectedWorkflowId]);

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      studioMode !== "workflow" ||
      !selectedWorkflowId
    ) {
      setWorkflowLatestRun(null);
      return;
    }
    let mounted = true;
    getTaskDetail(core, selectedWorkflowId)
      .then((det) => {
        if (mounted) setWorkflowLatestRun(det.runs[0] ?? null);
      })
      .catch(() => {
        if (mounted) setWorkflowLatestRun(null);
      });
    return () => {
      mounted = false;
    };
  }, [core, core.mode, studioMode, selectedWorkflowId]);

  const handleSaveWorkflowGraph = async (
    taskId: string,
    graph: WorkflowGraph,
    policyHash: string,
  ) => {
    await saveTaskGraph(core, taskId, graph, policyHash);
    await loadLab();
  };

  function workflowAccount(task: UniversalTask, options: TradeAccountOption[]) {
    const binding = task.executionBinding;
    const id = binding?.accountId || binding?.walletHandle || "paper";
    const selected = selectedTradeAccount(
      options,
      id.startsWith("@venue:") ? id.slice(1) : id,
      binding?.venue || "",
    );
    return { id, unavailable: id !== "paper" && !selected };
  }

  async function reviewWorkflowAccount(task: UniversalTask) {
    const fresh = await getTradeAccounts(core);
    setTradeAccounts(fresh);
    if (workflowAccount(task, fresh).unavailable)
      throw new Error(t("Account unavailable. Select an account again."));
  }

  const handleRunWorkflowNow = async (task: UniversalTask) => {
    setBusy(true);
    try {
      await reviewWorkflowAccount(task);
      const run = await runUniversalTaskNow(core, task.id);
      setWorkflowLatestRun(run);
      await loadLab();
      setNotice(run.decisionSummary || t("Run completed"));
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Error"));
    } finally {
      setBusy(false);
    }
  };

  const handleToggleWorkflowTaskStatus = async (task: UniversalTask) => {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      if (task.status === "active") {
        await pauseUniversalTask(core, task.id);
        setNotice(`${t("Paused")}: ${task.name}`);
      } else {
        await reviewWorkflowAccount(task);
        await activateUniversalTask(core, task.id);
        setNotice(`${t("Active")}: ${task.name}`);
      }
      await loadLab();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Error"));
    } finally {
      setBusy(false);
    }
  };

  const activeWorkflowTask = useMemo(
    () => tradingTasks.find((tk) => tk.id === selectedWorkflowId) ?? null,
    [tradingTasks, selectedWorkflowId],
  );

  const activeBinding = activeWorkflowTask
    ? workflowAccount(activeWorkflowTask, tradeAccounts)
    : null;
  const workflowOrderSummary = useMemo(() => {
    if (!workflowLatestRun) return null;
    if (workflowLatestRun.status === "pending_approval") {
      return `${t("Pending")} · ${workflowLatestRun.decisionSummary || workflowLatestRun.actionTaken || t("Approval required")}`;
    }
    if (!workflowLatestRun.resultJson) return null;
    try {
      const parsed = JSON.parse(workflowLatestRun.resultJson) as {
        context?: {
          orderPlanId?: string;
          orderStatus?: string;
          executionMode?: string;
        };
      };
      const ctx = parsed?.context;
      if (!ctx?.orderPlanId) return null;
      return `${ctx.executionMode || "paper"} · ${ctx.orderStatus || "active"} (${ctx.orderPlanId})`;
    } catch {
      return null;
    }
  }, [workflowLatestRun, t]);

  const strategyScripts = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return scripts
      .filter((s) => !isIndicatorScript(s))
      .filter(
        (s) =>
          !q ||
          s.name.toLowerCase().includes(q) ||
          s.id.toLowerCase().includes(q),
      );
  }, [scripts, searchQuery]);

  const strategyHubPackages = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return hubPackages
      .filter(isStrategyHubPackage)
      .filter(
        (p) =>
          !q ||
          p.name.toLowerCase().includes(q) ||
          p.id.toLowerCase().includes(q) ||
          (p.description || "").toLowerCase().includes(q),
      );
  }, [hubPackages, searchQuery]);

  const orderedTasks = useMemo(() => {
    const activeId = selectedScriptId || scriptIdInput.trim();
    return [...tradingTasks].sort((a, b) => {
      const aMatch =
        a.attachments?.scriptId === activeId ||
        a.attachments?.strategyId === activeId
          ? 1
          : 0;
      const bMatch =
        b.attachments?.scriptId === activeId ||
        b.attachments?.strategyId === activeId
          ? 1
          : 0;
      return bMatch - aMatch;
    });
  }, [tradingTasks, selectedScriptId, scriptIdInput]);

  async function saveCurrentScript(): Promise<LabScript | null> {
    if (core.mode !== "ready") return null;
    const saved = await saveLabScript(core, {
      id: slugifyScriptId(scriptIdInput || scriptNameInput),
      name: scriptNameInput.trim() || "Custom Strategy",
      category: scriptCatInput === "indicator" ? "trend" : scriptCatInput,
      source: scriptSourceInput,
    });
    await loadLab();
    selectScriptRecord(saved);
    return saved;
  }

  async function refreshVersions(targetId: string) {
    if (core.mode !== "ready" || !targetId) {
      setScriptVersions([]);
      return;
    }
    setVersionsLoading(true);
    try {
      const res = await listScriptVersions(core, targetId, 25);
      setScriptVersions(res.versions ?? []);
    } catch {
      setScriptVersions([]);
    } finally {
      setVersionsLoading(false);
    }
  }

  async function onToggleVersions() {
    const nextOpen = !versionsOpen;
    setVersionsOpen(nextOpen);
    if (nextOpen) {
      const targetId =
        selectedScriptId || slugifyScriptId(scriptIdInput || scriptNameInput);
      await refreshVersions(targetId);
    }
  }

  async function onRestoreVersion(version: number) {
    if (core.mode !== "ready") return;
    const targetId =
      selectedScriptId || slugifyScriptId(scriptIdInput || scriptNameInput);
    if (!targetId) return;
    setBusy(true);
    setError("");
    try {
      const restored = await restoreScriptVersion(core, targetId, version);
      await loadLab();
      selectScriptRecord(restored);
      setNotice(`${t("Restored")} v${version}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to restore version"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onSaveScript() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const saved = await saveLabScript(core, {
        id: slugifyScriptId(scriptIdInput || scriptNameInput),
        name: scriptNameInput.trim() || "Custom Strategy",
        category: scriptCatInput,
        source: scriptSourceInput,
      });
      await loadLab();
      selectScriptRecord(saved);
      if (versionsOpen) {
        await refreshVersions(saved.id);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to save script"));
    } finally {
      setBusy(false);
    }
  }

  async function onDeleteScript(id: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await deleteLabScript(core, id);
      if (selectedScriptId === id) setSelectedScriptId("");
      await loadLab();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to delete script"),
      );
    } finally {
      setBusy(false);
    }
  }

  function buildBacktestConfig() {
    const cleanParams = Object.keys(paramOverrides).length
      ? paramOverrides
      : undefined;
    return {
      venue,
      symbol,
      interval,
      limit: barsLimit,
      fromSec: parseDateBoundSec(fromDate, false),
      toSec: parseDateBoundSec(toDate, true),
      initialCapital,
      feeBps: takerFeeBps,
      makerFeeBps,
      takerFeeBps,
      slippageBps,
      fundingBps8h,
      leverage,
      pyramiding,
      holdoutPct: holdoutPct / 100,
      params: cleanParams,
    };
  }

  async function onRunBacktest() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setValTab("backtest");
    try {
      const report = await runLabBacktest(core, {
        source: scriptSourceInput,
        config: buildBacktestConfig(),
      });
      setBacktest(report);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Backtest failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onRunValidation() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setValTab("four_gate");
    try {
      const rec = await runLabValidation(core, {
        scriptId: selectedScriptId || slugifyScriptId(scriptIdInput),
        source: scriptSourceInput,
        config: buildBacktestConfig(),
      });
      setValidationRun(rec);
      const runsRes = await listLabRuns(core, 12);
      setRecentRuns(runsRes.runs ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Validation failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onRunWalkForward() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setValTab("walk_forward");
    try {
      const res = await runLabWalkForward(core, {
        scriptId: selectedScriptId || slugifyScriptId(scriptIdInput),
        source: scriptSourceInput,
        config: buildBacktestConfig(),
        folds: wfFolds,
        trainRatio: wfTrainRatio / 100,
        mode: wfMode,
        objective: wfObjective,
      });
      setWfResult(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Walk-forward study failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onRunMonteCarlo() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setValTab("monte_carlo");
    try {
      const res = await runLabMonteCarlo(core, {
        scriptId: selectedScriptId || slugifyScriptId(scriptIdInput),
        source: scriptSourceInput,
        config: buildBacktestConfig(),
        iterations: mcIters,
        method: mcMethod,
        blockSize: mcBlockSize,
        ruinThresholdPct: mcRuinPct,
        seed: mcSeed,
      });
      setMcResult(res);
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Monte Carlo stress test failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  function handleApplyParams(params: Record<string, number>) {
    if (!params || Object.keys(params).length === 0) return;
    userEditedScriptRef.current = true;
    setParamOverrides(params);
    setScriptSourceInput((prev) => applyParamsToScriptSource(prev, params));
    const summary = Object.entries(params)
      .map(([k, v]) => `${k}=${v}`)
      .join(", ");
    setNotice(`${t("Applied")}: ${summary}`);
  }

  async function onOpenRun(id: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setValTab("four_gate");
    try {
      const rec = await getLabRun(core, id);
      setValidationRun(rec);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to open run"));
    } finally {
      setBusy(false);
    }
  }

  async function onPublishHub() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      let targetId = selectedScriptId;
      const currentRec = scripts.find((s) => s.id === selectedScriptId);
      const dirtyCustom =
        !currentRec ||
        (!currentRec.builtIn &&
          (currentRec.source !== scriptSourceInput ||
            currentRec.name !== scriptNameInput));
      if (!targetId || dirtyCustom) {
        const saved = await saveCurrentScript();
        if (saved) targetId = saved.id;
      }
      if (!targetId) throw new Error(t("Save script"));
      const pkg = await exportScriptToHub(core, {
        scriptId: targetId,
        category: scriptCatInput,
      });
      setLastPublishedPkg(pkg);
      await loadLab();
      setNotice(`${t("Published to Hub")}: ${pkg.id}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to publish to Hub"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onInstallHub(
    pkgId: string,
    bindings?: InstallBindings,
    pin?: HubInstallPin,
  ) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    setInstalledTaskNotice("");
    const matched = hubPackages.find((p) => p.id === pkgId) ?? null;
    try {
      const pkg = await installHubPackage(core, pkgId, {
        bindings,
        version: pin?.version ?? matched?.version,
        payloadSha256: pin?.payloadSha256 ?? matched?.payloadSha256,
        overwriteConfirm: pin?.overwriteConfirm,
        installAsCopy: pin?.installAsCopy,
      });
      await loadLab();
      if (pkg.kind === "task_flow") {
        setInstalledTaskNotice(pkg.deployedSummary || pkg.name);
        setNotice(`${t("Installed")}: ${pkg.name}`);
      } else if (pkg.kind === "fasedscript") {
        setRailMode("library");
        const scriptId = pkg.deployedId ?? pkg.id;
        setSelectedScriptId(scriptId);
        setScriptIdInput(scriptId);
        setScriptNameInput(pkg.name);
        setScriptCatInput(pkg.category || "trend");
        setScriptSourceInput(pkg.payload);
        setNotice(`${t("Installed")}: ${pkg.name}`);
      } else if (pkg.kind === "desk_blueprint") {
        const save = () => installHubDeskBlueprintTemplate(pkg);
        const tpl = navigator.locks
          ? await navigator.locks.request(TRADE_WORKSPACES_STORAGE_KEY, save)
          : save();
        if (tpl)
          setNotice(`${t("Installed")}: ${pkg.name} (${t("Templates")})`);
        else setError(`${t("Templates")}: ${t("Error")} — ${pkg.name}`);
      } else {
        setNotice(pkg.deployedSummary || `${t("Installed")}: ${pkg.name}`);
      }
    } catch (err) {
      if (isLocalCollisionError(err) && matched && !inspectHubPkg) {
        setInspectHubPkg(matched);
      }
      setError(
        err instanceof Error ? err.message : t("Failed to install package"),
      );
      if (inspectHubPkg) {
        throw err;
      }
    } finally {
      setBusy(false);
    }
  }

  async function onForkHub(pkgId: string, bindings?: InstallBindings) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    setInstalledTaskNotice("");
    try {
      const res = await forkHubPackage(core, {
        packageId: pkgId,
        bindings,
      });
      await loadLab();
      setInstalledTaskNotice(res.task?.name || res.package?.name || pkgId);
      setNotice(`${t("Forked")}: ${res.package?.name || pkgId}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to fork package"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onShareTaskToHub(taskId: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const pkg = await exportTaskToHub(core, { taskId });
      setLastPublishedPkg(pkg);
      await loadLab();
      setNotice(`${t("Published to Hub")}: ${pkg.id}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to publish to Hub"),
      );
    } finally {
      setBusy(false);
    }
  }

  function handleExportJson() {
    const content = serializeScriptBundle({
      id: scriptIdInput || scriptNameInput,
      name: scriptNameInput,
      category: scriptCatInput,
      source: scriptSourceInput,
    });
    const blob = new Blob([content], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${slugifyScriptId(scriptIdInput || scriptNameInput)}.fasedscript.json`;
    a.click();
    URL.revokeObjectURL(url);
  }

  function handleImportFile(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    if (file.size > MAX_SCRIPT_IMPORT_BYTES) {
      setError("Script bundle exceeds 64 KiB limit");
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") setImportRaw(reader.result);
    };
    reader.readAsText(file);
  }

  function applyImport() {
    setError("");
    try {
      const parsed = parseScriptBundle(importRaw);
      setSelectedScriptId("");
      setScriptIdInput(parsed.id);
      setScriptNameInput(parsed.name);
      setScriptCatInput(
        SCRIPT_CATEGORIES.includes(
          parsed.category as (typeof SCRIPT_CATEGORIES)[number],
        )
          ? parsed.category
          : "trend",
      );
      setScriptSourceInput(parsed.source);
      setImportOpen(false);
      setImportRaw("");
      setNotice(`${t("Imported")}: ${parsed.name}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Invalid JSON bundle"));
    }
  }

  function handlePlot() {
    const activeScript =
      selectedScriptId || scriptIdInput.trim() || "ema-rsi-trend";
    onPlotOnChart(venue, symbol, interval, activeScript);
  }

  const deployAccount = selectedTradeAccount(
    tradeAccounts,
    deployAccountId,
    venue,
  );
  async function reviewDeployment() {
    const fresh = await getTradeAccounts(coreRef.current);
    setTradeAccounts(fresh);
    const selected = selectedTradeAccount(fresh, deployAccountId, venue);
    if (
      !selected ||
      !deployAccount ||
      selected.executionMode !== deployAccount.executionMode
    ) {
      setError(t("Account unavailable. Select an account again."));
      return;
    }
    return selected;
  }

  async function handleAutomateInTasks() {
    const activeScript =
      selectedScriptId || slugifyScriptId(scriptIdInput || scriptNameInput);
    const seed = buildStrategyTaskDraft({
      scriptId: activeScript,
      scriptName: scriptNameInput,
      venue,
      symbol,
      interval,
    });
    const wfGraph = buildStrategyWorkflowGraph("wf-fasedscript-live", {
      venue,
      symbol,
      interval,
      scriptId: activeScript || "ema-rsi-trend",
      scriptName: scriptNameInput.trim() || activeScript || "FasedScript",
    });
    const selAcc = await reviewDeployment();
    if (!selAcc) return;
    const isLiveAcc = selAcc.executionMode === "live";
    const enrichedSeed = {
      ...seed,
      walletHandle: isLiveAcc
        ? deployAccountId.startsWith("venue:")
          ? "@" + deployAccountId
          : deployAccountId
        : undefined,
      workflowGraph: wfGraph,
    };
    try {
      saveTaskDraft(enrichedSeed);
    } catch {}
    setDeployOpen(false);
    if (onOpenTasks) onOpenTasks();
    else onOpenTasksTrigger();
  }

  async function handleDeployScriptWorkflow() {
    if (core.mode !== "ready") return;
    let activeScript = selectedScriptId;
    const currentRec = scripts.find((s) => s.id === selectedScriptId);
    const dirtyCustom =
      !currentRec ||
      (!currentRec.builtIn &&
        (currentRec.source !== scriptSourceInput ||
          currentRec.name !== scriptNameInput));
    if (!activeScript || dirtyCustom) {
      setBusy(true);
      setError("");
      try {
        const saved = await saveCurrentScript();
        if (saved) activeScript = saved.id;
      } catch (err) {
        setError(
          err instanceof Error ? err.message : t("Failed to save script"),
        );
        setBusy(false);
        return;
      }
    }
    const selAcc = await reviewDeployment();
    if (!selAcc) return;
    const isLiveAcc = selAcc.executionMode === "live";
    await deployWorkflowTemplate("wf-fasedscript-live", {
      venue,
      symbol,
      interval,
      scriptId: activeScript || "ema-rsi-trend",
      scriptName: scriptNameInput.trim() || activeScript || "FasedScript",
      accountId:
        isLiveAcc && selAcc?.kind !== "solana" ? deployAccountId : undefined,
      walletHandle:
        isLiveAcc && selAcc?.kind === "solana" ? deployAccountId : undefined,
      triggerMode: deployTrigger,
      dailyLossCapUsd: deployLossCap,
    });
  }

  const activeScriptSpec = useMemo(
    () => scripts.find((s) => s.id === selectedScriptId) ?? null,
    [scripts, selectedScriptId],
  );
  const equityPolyline = buildEquityPolyline(backtest?.equity ?? [], 360, 84);
  const wfEquityPolyline = buildEquityPolyline(
    wfResult?.stitchedEquity ?? [],
    360,
    84,
  );
  const mcFan = useMemo(
    () =>
      mcResult
        ? buildMonteCarloFanGeometry(
            mcResult.equityBands ?? [],
            mcResult.initialCapital || initialCapital,
            mcResult.ruinThresholdPct || mcRuinPct,
            360,
            124,
          )
        : null,
    [mcResult, initialCapital, mcRuinPct],
  );
  const mcHistHeights = normalizeHistogramHeights(
    mcResult?.returnHistogram ?? [],
  );
  const g2Heights = normalizeHistogramHeights(
    validationRun?.report.gate2.histogram ?? [],
  );
  const g4Heights = normalizeHistogramHeights(
    validationRun?.report.gate4.histogram ?? [],
  );

  return (
    <div className="trd-subview-wrap">
      {error && (
        <div className="trd-banner-error" role="alert">
          {error}
        </div>
      )}
      {notice && !error && (
        <div className="trd-banner-notice" role="status">
          {notice}
        </div>
      )}

      <div className="trd-subview-bar">
        <div
          className="trd-seg-tabs"
          role="tablist"
          aria-label={t("Strategies")}
        >
          <button
            type="button"
            role="tab"
            data-testid="strat-mode-script"
            aria-selected={studioMode === "script"}
            className={studioMode === "script" ? "is-selected" : ""}
            onClick={() => setStudioMode("script")}
          >
            {t("Script")}
          </button>
          <button
            type="button"
            role="tab"
            data-testid="strat-mode-workflow"
            aria-selected={studioMode === "workflow"}
            className={studioMode === "workflow" ? "is-selected" : ""}
            onClick={() => setStudioMode("workflow")}
          >
            {t("Workflow")}
          </button>
        </div>
      </div>

      {studioMode === "workflow" ? (
        <div
          className="trd-workflow-studio"
          data-testid="strat-workflow-studio"
        >
          <aside className="trd-pane-card trd-strat-rail">
            <div className="trd-pane-head">
              <h2>{t("Templates")}</h2>
              <div
                className="trd-inline-actions"
                data-testid="strat-wf-cat-filter"
              >
                {(["all", "trading", "news"] as const).map((cat) => (
                  <button
                    key={cat}
                    type="button"
                    data-testid={`strat-wf-cat-${cat}`}
                    className={`trade-mini-btn ${wfCatFilter === cat ? "is-active" : ""}`}
                    onClick={() => setWfCatFilter(cat)}
                  >
                    {cat === "all"
                      ? t("All")
                      : cat === "trading"
                        ? t("Trading")
                        : t("News")}
                  </button>
                ))}
              </div>
            </div>
            <div className="trd-scroll-list">
              {STRATEGY_WORKFLOW_TEMPLATES.filter(
                (tpl) =>
                  wfCatFilter === "all" ||
                  (tpl.category ?? "trading") === wfCatFilter,
              ).map((tpl) => (
                <div key={tpl.id} className="trd-list-row">
                  <strong className="trd-row-title">{t(tpl.name)}</strong>
                  <div className="subtle">{tpl.description}</div>
                  <div className="trd-row-meta">
                    <span className="trade-source-pill">
                      {tpl.category === "news" ? t("News") : tpl.execMode}
                    </span>
                    {tpl.category === "news" && (
                      <button
                        type="button"
                        className="trade-mini-btn"
                        data-testid={`event-study-${tpl.id}`}
                        onClick={() => {
                          window.location.hash = "#news/study";
                        }}
                      >
                        {t("Event Study")}
                      </button>
                    )}
                    <button
                      type="button"
                      className="wt-btn-rose-sm"
                      data-testid={`deploy-wf-${tpl.id}`}
                      disabled={busy || core.mode !== "ready"}
                      onClick={() => void deployWorkflowTemplate(tpl.id)}
                    >
                      <Play size={11} aria-hidden="true" />
                      <span>{t("Deploy")}</span>
                    </button>
                  </div>
                </div>
              ))}
            </div>
            <div className="trd-pane-head">
              <h2>{t("Workflows")}</h2>
              <span className="f-tab-count mono">{tradingTasks.length}</span>
            </div>
            <div className="trd-scroll-list">
              {tradingTasks.map((tk) => (
                <button
                  key={tk.id}
                  type="button"
                  data-testid={`strat-wf-task-${tk.id}`}
                  className={`trd-list-row ${selectedWorkflowId === tk.id ? "is-selected" : ""}`}
                  onClick={() => setSelectedWorkflowId(tk.id)}
                >
                  <strong className="trd-row-title">{tk.name}</strong>
                  <span className="subtle mono">{`${tk.status} · ${tk.executionBinding?.symbol || "BTC"}`}</span>
                </button>
              ))}
            </div>
          </aside>
          <section className="trd-pane-card trd-workflow-canvas-host">
            {pendingWorkflowSeed && (
              <div
                className="trd-wf-head-bar"
                data-testid="strat-wf-seed-confirm"
                role="region"
                aria-label={t("Confirm")}
              >
                <div className="trd-pane-title-row">
                  <strong className="mono">
                    {`${pendingWorkflowSeed.templateId} · ${pendingWorkflowSeed.venue || venue} ${pendingWorkflowSeed.symbol || symbol}`}
                  </strong>
                </div>
                <div className="trd-inline-actions">
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    data-testid="strat-wf-seed-deploy-btn"
                    disabled={busy || core.mode !== "ready"}
                    onClick={() => {
                      const seed = pendingWorkflowSeed;
                      setPendingWorkflowSeed(null);
                      void deployWorkflowTemplate(seed.templateId, seed);
                    }}
                  >
                    <Play size={11} aria-hidden="true" />
                    <span>{t("Deploy")}</span>
                  </button>
                  <button
                    type="button"
                    className="trade-mini-btn"
                    data-testid="strat-wf-seed-cancel-btn"
                    onClick={() => setPendingWorkflowSeed(null)}
                  >
                    {t("Cancel")}
                  </button>
                </div>
              </div>
            )}
            {activeWorkflowTask ? (
              <>
                <div
                  className="trd-wf-head-bar"
                  data-testid="strat-wf-head-bar"
                >
                  <div className="trd-pane-title-row">
                    <strong>{activeWorkflowTask.name}</strong>
                    <span className="trade-source-pill mono">
                      {t(taskStatusLabel(activeWorkflowTask.status))}
                    </span>
                    <span className="trade-source-pill mono">
                      {activeBinding?.unavailable && t("Unavailable") + " · "}
                      {activeBinding?.id === "paper"
                        ? t("Paper")
                        : activeBinding?.id}
                    </span>
                    {workflowOrderSummary && (
                      <span
                        className="subtle mono"
                        data-testid="strat-wf-run-status"
                      >
                        {workflowOrderSummary}
                      </span>
                    )}
                  </div>
                  <div className="trd-inline-actions">
                    <button
                      type="button"
                      className="trade-mini-btn"
                      data-testid="strat-wf-toggle-btn"
                      disabled={
                        busy ||
                        activeWorkflowTask.status === "killed" ||
                        (activeWorkflowTask.status !== "active" &&
                          activeBinding?.unavailable)
                      }
                      onClick={() =>
                        void handleToggleWorkflowTaskStatus(activeWorkflowTask)
                      }
                    >
                      {activeWorkflowTask.status === "active" ? (
                        <Pause size={12} aria-hidden="true" />
                      ) : (
                        <Play size={12} aria-hidden="true" />
                      )}
                      <span>
                        {t(
                          activeWorkflowTask.status === "active"
                            ? "Pause"
                            : "Activate",
                        )}
                      </span>
                    </button>
                    <button
                      type="button"
                      className="trade-mini-btn"
                      disabled={busy}
                      onClick={() =>
                        void onShareTaskToHub(activeWorkflowTask.id)
                      }
                    >
                      <Upload size={12} aria-hidden="true" />
                      <span>{t("Share")}</span>
                    </button>
                    <button
                      type="button"
                      className="trade-mini-btn"
                      onClick={() => (onOpenTasks ?? onOpenTasksTrigger)()}
                    >
                      <ExternalLink size={12} aria-hidden="true" />
                      <span>{t("Tasks")}</span>
                    </button>
                  </div>
                </div>
                <VisualFlowCanvas
                  task={activeWorkflowTask}
                  latestRun={workflowLatestRun}
                  busy={busy}
                  onSaveGraph={handleSaveWorkflowGraph}
                  onRunNow={handleRunWorkflowNow}
                />
              </>
            ) : (
              <div className="trade-pane-empty">
                {t("Deploy a workflow template to start building.")}
              </div>
            )}
          </section>
        </div>
      ) : (
        <div className="trd-strat-shell">
          <aside className="trd-pane-card trd-strat-rail">
            <div className="trd-pane-head">
              <div className="trd-pane-title-row">
                <h2>{t("Strategies")}</h2>
                <span className="f-tab-count mono">
                  {railMode === "library"
                    ? strategyScripts.length
                    : strategyHubPackages.length}
                </span>
              </div>
              <div className="trd-inline-actions">
                <button
                  type="button"
                  className="icon-button"
                  aria-label={t("Import JSON")}
                  title={t("Import JSON")}
                  onClick={() => setImportOpen(true)}
                >
                  <Upload size={14} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="icon-button"
                  aria-label={t("New script")}
                  title={t("New script")}
                  disabled={busy}
                  onClick={() => {
                    userEditedScriptRef.current = true;
                    setRailMode("library");
                    setSelectedScriptId("");
                    setScriptIdInput("custom-script");
                    setScriptNameInput("Custom Strategy");
                    setScriptCatInput("trend");
                    setScriptSourceInput(DEFAULT_SCRIPT_SOURCE);
                  }}
                >
                  <Plus size={14} aria-hidden="true" />
                </button>
              </div>
            </div>

            <div
              className="trd-seg-tabs"
              role="group"
              aria-label={t("Strategies")}
            >
              <button
                type="button"
                data-testid="strat-mode-library"
                aria-pressed={railMode === "library"}
                className={railMode === "library" ? "is-selected" : ""}
                onClick={() => setRailMode("library")}
              >
                {t("Library")}
              </button>
              <button
                type="button"
                data-testid="strat-mode-hub"
                aria-pressed={railMode === "hub"}
                className={railMode === "hub" ? "is-selected" : ""}
                onClick={() => setRailMode("hub")}
              >
                {t("Hub")}
              </button>
            </div>

            <div className="trd-search-row">
              <Search size={13} aria-hidden="true" className="subtle" />
              <input
                type="search"
                aria-label={t("Search strategies")}
                placeholder={t("Search strategies")}
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
              />
            </div>

            {railMode === "library" ? (
              <div className="trd-scroll-list">
                {strategyScripts.map((s) => (
                  <div
                    key={s.id}
                    className={`trd-list-row ${selectedScriptId === s.id ? "is-selected" : ""}`}
                  >
                    <button
                      type="button"
                      className="trd-row-title lab-row-title"
                      title={s.description || s.name}
                      onClick={() => selectScriptRecord(s)}
                    >
                      {s.name}
                    </button>
                    <div className="trd-row-meta">
                      <span className="trade-source-pill">
                        {s.builtIn
                          ? t("Built-in")
                          : t(formatScriptCategory(s.category))}
                      </span>
                      {!s.builtIn && (
                        <button
                          type="button"
                          className="icon-button"
                          aria-label={`${t("Delete")} ${s.name}`}
                          disabled={busy}
                          onClick={() => void onDeleteScript(s.id)}
                        >
                          <Trash2 size={13} aria-hidden="true" />
                        </button>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            ) : (
              <div className="trd-scroll-list">
                <HubRegistryBar
                  core={core}
                  count={strategyHubPackages.length}
                  sources={hubSources}
                  busy={busy}
                  lastPublished={lastPublishedPkg}
                  onSyncComplete={(pkgs) => setHubPackages(pkgs)}
                  onSourcesChanged={loadLab}
                  onBusy={setBusy}
                  onError={setError}
                  onNotice={setNotice}
                />
                {installedTaskNotice && (
                  <div className="trd-list-row is-selected">
                    <span className="subtle">{installedTaskNotice}</span>
                    <button
                      type="button"
                      className="wt-btn-rose-sm"
                      onClick={() => (onOpenTasks ?? onOpenTasksTrigger)()}
                    >
                      <ExternalLink size={12} aria-hidden="true" />
                      <span>{t("Open in Tasks")}</span>
                    </button>
                  </div>
                )}
                {strategyHubPackages.map((pkg) => (
                  <div key={pkg.id} className="trd-list-row">
                    <button
                      type="button"
                      className="trd-row-title"
                      title={pkg.description || pkg.name}
                      onClick={() => {
                        if (pkg.kind === "fasedscript") {
                          setSelectedScriptId("");
                          setScriptIdInput(pkg.id);
                          setScriptNameInput(pkg.name);
                          setScriptCatInput(pkg.category || "trend");
                          setScriptSourceInput(pkg.payload);
                        }
                      }}
                    >
                      {pkg.name}
                    </button>
                    <div className="subtle mono trd-pkg-sub">
                      {`${pkg.authorName || pkg.id} · v${pkg.version} · ${pkg.authorPubKeyHex.slice(0, 8)}`}
                    </div>
                    <div className="trd-row-meta">
                      <div className="trd-inline-actions">
                        <HubTrustPill pkg={pkg} />
                        {pkg.kind === "task_flow" && (
                          <span className="trade-source-pill">
                            {t("Workflow")}
                          </span>
                        )}
                        <HubCapabilityBadges pkg={pkg} compact />
                      </div>
                      <div className="trd-inline-actions">
                        <button
                          type="button"
                          className="icon-button"
                          data-testid={`hub-inspect-btn-${pkg.id}`}
                          title={t("Inspect")}
                          aria-label={`${t("Inspect")} ${pkg.name}`}
                          disabled={busy || core.mode !== "ready"}
                          onClick={() => setInspectHubPkg(pkg)}
                        >
                          <Eye size={13} aria-hidden="true" />
                        </button>
                        <button
                          type="button"
                          className={
                            pkg.installed ? "trade-mini-btn" : "wt-btn-rose-sm"
                          }
                          disabled={busy || core.mode !== "ready"}
                          onClick={() => void onInstallHub(pkg.id)}
                        >
                          {pkg.installed ? (
                            <>
                              <Check size={12} aria-hidden="true" />
                              <span>{t("Installed")}</span>
                            </>
                          ) : (
                            <span>{t("Install")}</span>
                          )}
                        </button>
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </aside>

          <section className="trd-pane-card trd-strat-editor">
            <div className="trd-pane-head">
              <h2>{t("Script editor")}</h2>
              <div className="trd-inline-actions">
                <button
                  type="button"
                  className={`trade-mini-btn ${versionsOpen ? "is-active" : ""}`}
                  data-testid="lab-versions-btn"
                  disabled={busy || core.mode !== "ready"}
                  onClick={() => void onToggleVersions()}
                >
                  <History size={13} aria-hidden="true" />
                  <span>{t("Versions")}</span>
                </button>
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={handleExportJson}
                >
                  <Download size={13} aria-hidden="true" />
                  <span>{t("Export JSON")}</span>
                </button>
                <button
                  type="button"
                  className="trade-mini-btn"
                  data-testid="strat-publish-hub-btn"
                  disabled={busy || core.mode !== "ready"}
                  onClick={() => void onPublishHub()}
                >
                  <Upload size={13} aria-hidden="true" />
                  <span>{t("Publish to Hub")}</span>
                </button>
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  disabled={busy || core.mode !== "ready"}
                  onClick={() => void onSaveScript()}
                >
                  {t("Save script")}
                </button>
              </div>
            </div>

            {versionsOpen && (
              <div
                className="trd-version-drawer"
                data-testid="lab-version-history"
              >
                <div className="trd-pane-head">
                  <span className="trd-section-label">
                    {t("Version history")}
                  </span>
                  <span className="subtle mono">
                    {versionsLoading
                      ? t("Loading...")
                      : `${scriptVersions.length}`}
                  </span>
                </div>
                {scriptVersions.length === 0 ? (
                  <div className="subtle">
                    {versionsLoading
                      ? t("Loading versions...")
                      : t(
                          "No saved versions yet. Save script to record a snapshot.",
                        )}
                  </div>
                ) : (
                  <div className="trd-version-list">
                    {scriptVersions.map((ver) => (
                      <div key={ver.id} className="trd-version-row">
                        <div className="trd-version-meta">
                          <strong className="mono">{`v${ver.version}`}</strong>
                          <span className="subtle mono">
                            {formatTsShort(ver.createdAt)}
                          </span>
                          {ver.note && (
                            <span className="subtle">{ver.note}</span>
                          )}
                        </div>
                        <button
                          type="button"
                          className="trade-mini-btn"
                          data-testid={`lab-restore-ver-${ver.version}`}
                          disabled={busy}
                          onClick={() => void onRestoreVersion(ver.version)}
                        >
                          <RotateCcw size={12} aria-hidden="true" />
                          <span>{t("Restore")}</span>
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}

            <div className="trd-field-grid">
              <label className="wt-field">
                <span>{t("Script ID")}</span>
                <input
                  aria-label={t("Script ID")}
                  value={scriptIdInput}
                  onChange={(e) => {
                    userEditedScriptRef.current = true;
                    setScriptIdInput(e.target.value);
                  }}
                />
              </label>
              <label className="wt-field">
                <span>{t("Name")}</span>
                <input
                  aria-label={t("Name")}
                  value={scriptNameInput}
                  onChange={(e) => {
                    userEditedScriptRef.current = true;
                    setScriptNameInput(e.target.value);
                  }}
                />
              </label>
              <label className="wt-field">
                <span>{t("Category")}</span>
                <select
                  aria-label={t("Category")}
                  value={scriptCatInput}
                  onChange={(e) => {
                    userEditedScriptRef.current = true;
                    setScriptCatInput(e.target.value);
                  }}
                >
                  {SCRIPT_CATEGORIES.map((cat) => (
                    <option key={cat} value={cat}>
                      {t(formatScriptCategory(cat))}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <div className="wt-field trd-code-field">
              <span>{t("Source code")}</span>
              <FasedScriptEditor
                value={scriptSourceInput}
                onChange={(next) => {
                  userEditedScriptRef.current = true;
                  setScriptSourceInput(next);
                }}
                ariaLabel={t("Source code")}
                errorMessage={error}
                testId="strat-fasedscript-editor"
                minHeightPx={260}
              />
            </div>
          </section>

          <section className="trd-pane-card trd-strat-validation">
            <div className="trd-pane-head">
              <h2>{t("Validation")}</h2>
              <div className="trd-inline-actions">
                <button
                  type="button"
                  className="trade-mini-btn"
                  disabled={busy || core.mode !== "ready"}
                  onClick={() => void onRunBacktest()}
                >
                  <Play size={13} aria-hidden="true" />
                  <span>{t("Run backtest")}</span>
                </button>
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  disabled={busy || core.mode !== "ready"}
                  onClick={() => void onRunValidation()}
                >
                  <Shield size={13} aria-hidden="true" />
                  <span>{t("Validate strategy")}</span>
                </button>
              </div>
            </div>

            <div className="trd-field-grid">
              <label className="wt-field">
                <span>{t("Venue")}</span>
                <select
                  aria-label={t("Venue")}
                  value={venue}
                  onChange={(e) => setVenue(e.target.value)}
                >
                  {STRATEGY_VENUES.map((v) => (
                    <option key={v} value={v}>
                      {venueDisplayName(v)}
                    </option>
                  ))}
                </select>
              </label>
              <label className="wt-field">
                <span>{t("Symbol")}</span>
                <input
                  aria-label={t("Symbol")}
                  value={symbol}
                  onChange={(e) => setSymbol(e.target.value.toUpperCase())}
                />
              </label>
              <label className="wt-field">
                <span>{t("Interval")}</span>
                <select
                  aria-label={t("Interval")}
                  value={interval}
                  onChange={(e) => setInterval(e.target.value)}
                >
                  {["1m", "5m", "15m", "1h", "4h", "1d"].map((iv) => (
                    <option key={iv} value={iv}>
                      {iv}
                    </option>
                  ))}
                </select>
              </label>
              <label className="wt-field">
                <span>{t("Bars")}</span>
                <select
                  aria-label={t("Bars")}
                  data-testid="strat-bars-select"
                  value={barsLimit}
                  onChange={(e) => setBarsLimit(Number(e.target.value) || 500)}
                >
                  {[200, 500, 1000, 2000, 5000].map((n) => (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <div className="trd-field-grid">
              {customFeeds.length > 0 && (
                <label className="wt-field">
                  <span>{t("Custom dataset")}</span>
                  <select
                    aria-label={t("Custom dataset")}
                    data-testid="strat-custom-feed-select"
                    value=""
                    onChange={(e) => {
                      const idx = Number(e.target.value);
                      const feed = customFeeds[idx];
                      if (!feed) return;
                      setVenue(feed.venue || "custom");
                      setSymbol(feed.symbol);
                      setInterval(feed.interval || "1h");
                    }}
                  >
                    <option value="">{t("Choose uploaded CSV...")}</option>
                    {customFeeds.map((f, idx) => (
                      <option
                        key={`${f.venue}-${f.symbol}-${f.interval}`}
                        value={idx}
                      >
                        {`${f.venue || "custom"} · ${f.symbol} · ${f.interval} (${f.barCount} bars)`}
                      </option>
                    ))}
                  </select>
                </label>
              )}
              <label className="wt-field">
                <span>{t("From date")}</span>
                <input
                  type="date"
                  aria-label={t("From date")}
                  value={fromDate}
                  onChange={(e) => setFromDate(e.target.value)}
                />
              </label>
              <label className="wt-field">
                <span>{t("To date")}</span>
                <input
                  type="date"
                  aria-label={t("To date")}
                  value={toDate}
                  onChange={(e) => setToDate(e.target.value)}
                />
              </label>
            </div>

            <div className="trd-config-grid">
              <label className="wt-field">
                <span>{t("Initial capital")}</span>
                <input
                  type="number"
                  min={100}
                  step={500}
                  aria-label={t("Initial capital")}
                  data-testid="strat-capital-input"
                  value={initialCapital}
                  onChange={(e) =>
                    setInitialCapital(
                      Math.max(100, Number(e.target.value) || 10000),
                    )
                  }
                />
              </label>
              <label className="wt-field">
                <span>{t("Maker bps")}</span>
                <input
                  type="number"
                  min={0}
                  max={100}
                  step={0.5}
                  aria-label={t("Maker bps")}
                  value={makerFeeBps}
                  onChange={(e) =>
                    setMakerFeeBps(Math.max(0, Number(e.target.value) || 0))
                  }
                />
              </label>
              <label className="wt-field">
                <span>{t("Taker bps")}</span>
                <input
                  type="number"
                  min={0}
                  max={100}
                  step={0.5}
                  aria-label={t("Taker bps")}
                  value={takerFeeBps}
                  onChange={(e) =>
                    setTakerFeeBps(Math.max(0, Number(e.target.value) || 0))
                  }
                />
              </label>
              <label className="wt-field">
                <span>{t("Slippage bps")}</span>
                <input
                  type="number"
                  min={0}
                  max={200}
                  step={1}
                  aria-label={t("Slippage bps")}
                  value={slippageBps}
                  onChange={(e) =>
                    setSlippageBps(Math.max(0, Number(e.target.value) || 0))
                  }
                />
              </label>
              <label className="wt-field">
                <span>{t("Funding bps/8h")}</span>
                <input
                  type="number"
                  min={-50}
                  max={50}
                  step={0.5}
                  aria-label={t("Funding bps/8h")}
                  value={fundingBps8h}
                  onChange={(e) => setFundingBps8h(Number(e.target.value) || 0)}
                />
              </label>
              <label className="wt-field">
                <span>{t("Leverage")}</span>
                <input
                  type="number"
                  min={1}
                  max={50}
                  step={1}
                  aria-label={t("Leverage")}
                  data-testid="strat-leverage-input"
                  value={leverage}
                  onChange={(e) =>
                    setLeverage(
                      Math.min(50, Math.max(1, Number(e.target.value) || 1)),
                    )
                  }
                />
              </label>
              <label className="wt-field">
                <span>{t("Pyramiding")}</span>
                <input
                  type="number"
                  min={1}
                  max={10}
                  step={1}
                  aria-label={t("Pyramiding")}
                  value={pyramiding}
                  onChange={(e) =>
                    setPyramiding(
                      Math.min(10, Math.max(1, Number(e.target.value) || 1)),
                    )
                  }
                />
              </label>
              <label className="wt-field">
                <span>{t("Holdout %")}</span>
                <input
                  type="number"
                  min={10}
                  max={35}
                  step={5}
                  aria-label={t("Holdout %")}
                  value={holdoutPct}
                  onChange={(e) =>
                    setHoldoutPct(
                      Math.min(35, Math.max(10, Number(e.target.value) || 30)),
                    )
                  }
                />
              </label>
            </div>

            {activeScriptSpec &&
              activeScriptSpec.inputs &&
              activeScriptSpec.inputs.length > 0 && (
                <div className="trd-results-block">
                  <span className="trd-section-label">{t("Parameters")}</span>
                  <div className="trd-config-grid">
                    {activeScriptSpec.inputs.map((spec) => (
                      <label key={spec.name} className="wt-field">
                        <span>{spec.name}</span>
                        <input
                          type="number"
                          aria-label={spec.name}
                          min={spec.min}
                          max={spec.max}
                          step={spec.step}
                          value={paramOverrides[spec.name] ?? spec.default}
                          onChange={(e) => {
                            const val = Number(e.target.value);
                            setParamOverrides((prev) => ({
                              ...prev,
                              [spec.name]: Number.isFinite(val)
                                ? val
                                : spec.default,
                            }));
                          }}
                        />
                      </label>
                    ))}
                  </div>
                </div>
              )}

            <div className="trd-inline-actions">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={handlePlot}
              >
                <CandlestickChart size={13} aria-hidden="true" />
                <span>{t("Plot on chart")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid="strat-deploy-task-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => setDeployOpen(true)}
              >
                <Zap size={13} aria-hidden="true" />
                <span>{t("Deploy to Tasks")}</span>
              </button>
            </div>

            <div
              className="trd-val-tabs"
              role="tablist"
              aria-label={t("Validation")}
            >
              {(
                [
                  ["backtest", t("Backtest")],
                  ["four_gate", t("4-Gate")],
                  ["walk_forward", t("Walk-Forward")],
                  ["monte_carlo", t("Monte Carlo")],
                ] as const
              ).map(([tabKey, label]) => (
                <button
                  key={tabKey}
                  type="button"
                  role="tab"
                  data-testid={`strat-val-tab-${tabKey}`}
                  aria-selected={valTab === tabKey}
                  className={`trd-val-tab ${valTab === tabKey ? "is-selected" : ""}`}
                  onClick={() => setValTab(tabKey)}
                >
                  {label}
                </button>
              ))}
            </div>

            {valTab === "backtest" && backtest && (
              <div
                className="trd-results-block"
                data-testid="lab-backtest-metrics"
              >
                <div className="trd-kpi-grid">
                  <div className="trd-kpi-tile">
                    <span>{t("Return")}</span>
                    <strong
                      className={`mono ${backtest.metrics.totalReturnPct >= 0 ? "wt-pos" : "wt-neg"}`}
                    >
                      {formatSignedPct(backtest.metrics.totalReturnPct)}
                    </strong>
                  </div>
                  <div className="trd-kpi-tile">
                    <span>{t("Sharpe")}</span>
                    <strong className="mono">
                      {backtest.metrics.annualizedSharpe.toFixed(2)}
                    </strong>
                  </div>
                  <div className="trd-kpi-tile">
                    <span>{t("Max DD")}</span>
                    <strong className="mono">
                      {backtest.metrics.maxDrawdownPct.toFixed(2)}%
                    </strong>
                  </div>
                  <div className="trd-kpi-tile">
                    <span>{t("Win rate")}</span>
                    <strong className="mono">
                      {backtest.metrics.winRatePct.toFixed(1)}%
                    </strong>
                  </div>
                  <div className="trd-kpi-tile">
                    <span>{t("Trades")}</span>
                    <strong className="mono">
                      {backtest.metrics.tradeCount}
                    </strong>
                  </div>
                  <div className="trd-kpi-tile">
                    <span>{t("Profit factor")}</span>
                    <strong className="mono">
                      {backtest.metrics.profitFactor.toFixed(2)}
                    </strong>
                  </div>
                </div>
                <div className="trd-kpi-subrow mono">
                  <span>{`${t("Expectancy")}: $${backtest.metrics.expectancyUsd.toFixed(2)}`}</span>
                  <span>{`${t("Fees")}: $${backtest.metrics.totalFeesUsd.toFixed(2)}`}</span>
                  <span>{`${t("Funding")}: $${(backtest.metrics.totalFundingUsd ?? 0).toFixed(2)}`}</span>
                  <span>{`${t("Avg MAE")}: ${(backtest.metrics.avgMaePct ?? 0).toFixed(2)}%`}</span>
                  <span>{`${t("Avg MFE")}: ${(backtest.metrics.avgMfePct ?? 0).toFixed(2)}%`}</span>
                  <span>{`${t("L / S")}: ${backtest.metrics.longTrades ?? 0} / ${backtest.metrics.shortTrades ?? 0}`}</span>
                  {(backtest.metrics.liquidations ?? 0) > 0 && (
                    <span className="wt-neg">{`${t("Liq")}: ${backtest.metrics.liquidations}`}</span>
                  )}
                </div>
                {equityPolyline && (
                  <div className="trd-chart-frame">
                    <div className="trd-pane-head">
                      <span className="subtle mono">{`${backtest.barCount} ${t("Bars")}`}</span>
                      {backtest.trades.length > 0 && onPlotBacktestOnChart && (
                        <button
                          type="button"
                          className="trade-mini-btn"
                          data-testid="lab-plot-trades-btn"
                          onClick={() =>
                            onPlotBacktestOnChart(
                              venue,
                              symbol,
                              interval,
                              selectedScriptId ||
                                slugifyScriptId(
                                  scriptIdInput || scriptNameInput,
                                ) ||
                                "strategy",
                              scriptNameInput || selectedScriptId || "Strategy",
                              backtest.trades,
                            )
                          }
                        >
                          <CandlestickChart size={13} aria-hidden="true" />
                          <span>{t("Plot trades on chart")}</span>
                        </button>
                      )}
                    </div>
                    <svg
                      className="trd-equity-svg"
                      viewBox="0 0 360 84"
                      role="img"
                      aria-label={t("Equity curve")}
                    >
                      <polyline
                        className="lab-equity-line trd-equity-line"
                        points={equityPolyline}
                      />
                    </svg>
                  </div>
                )}
                {backtest.trades.length > 0 && (
                  <div
                    className="trd-trades-wrap"
                    data-testid="lab-trades-table"
                  >
                    <table className="trd-trades-table">
                      <thead>
                        <tr>
                          <th>{t("Side")}</th>
                          <th>{t("Entry")}</th>
                          <th>{t("Exit")}</th>
                          <th>{t("Net PnL")}</th>
                          <th>{t("MAE / MFE")}</th>
                          <th>{t("Bars")}</th>
                          <th>{t("Reason")}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {backtest.trades.slice(0, 250).map((tr, idx) => (
                          <tr key={`${tr.entryTime}-${tr.exitTime}-${idx}`}>
                            <td
                              className={`mono ${tr.side === "long" ? "wt-pos" : "wt-neg"}`}
                            >
                              {tr.side.toUpperCase()}
                            </td>
                            <td className="mono">{tr.entryPrice.toFixed(2)}</td>
                            <td className="mono">{tr.exitPrice.toFixed(2)}</td>
                            <td
                              className={`mono ${tr.pnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
                            >
                              {`${tr.pnlUsd >= 0 ? "+" : ""}$${tr.pnlUsd.toFixed(2)} (${formatSignedPct(tr.pnlPct)})`}
                            </td>
                            <td className="mono">
                              {`${(tr.maePct ?? 0).toFixed(2)}% / +${(tr.mfePct ?? 0).toFixed(2)}%`}
                            </td>
                            <td className="mono">{tr.barsHeld ?? 0}</td>
                            <td className="mono">{tr.exitReason}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>
            )}

            {valTab === "four_gate" && validationRun && (
              <div className="trd-results-block" data-testid="lab-four-gate">
                <div className="trd-pane-head">
                  <strong>
                    {`${t("Grade")} ${validationRun.report.grade} (${validationRun.report.gatesPassed}/4)`}
                  </strong>
                  <span
                    className={`trd-status-text ${validationRun.report.promotionReady ? "wt-pos" : "subtle"}`}
                  >
                    {validationRun.report.promotionReady
                      ? t("Paper ready")
                      : t("Needs review")}
                  </span>
                </div>

                <div className="trd-gates-grid">
                  <div className="trd-gate-card">
                    <div className="trd-pane-head">
                      <strong>{t("Gate 1: Plateau")}</strong>
                      <div className="trd-inline-actions">
                        <span
                          className={`mono ${validationRun.report.gate1.passed ? "wt-pos" : "wt-neg"}`}
                        >
                          {`${validationRun.report.gate1.passingCells}/${validationRun.report.gate1.testedCells}`}
                        </span>
                        {Object.keys(
                          validationRun.report.gate1.bestParams ?? {},
                        ).length > 0 && (
                          <button
                            type="button"
                            className="trade-mini-btn"
                            data-testid="lab-apply-best-params"
                            onClick={() =>
                              handleApplyParams(
                                validationRun.report.gate1.bestParams,
                              )
                            }
                          >
                            {t("Apply best params")}
                          </button>
                        )}
                      </div>
                    </div>
                    {validationRun.report.gate1.axisX &&
                    validationRun.report.gate1.axisY &&
                    validationRun.report.gate1.xValues &&
                    validationRun.report.gate1.yValues ? (
                      <div
                        className="trd-heatmap-wrap"
                        data-testid="lab-gate1-heatmap"
                      >
                        <table className="trd-heatmap-table">
                          <thead>
                            <tr>
                              <th className="mono">{`${validationRun.report.gate1.axisY}\\${validationRun.report.gate1.axisX}`}</th>
                              {validationRun.report.gate1.xValues.map((x) => (
                                <th key={x} className="mono">
                                  {x}
                                </th>
                              ))}
                            </tr>
                          </thead>
                          <tbody>
                            {validationRun.report.gate1.yValues.map((y) => (
                              <tr key={y}>
                                <th className="mono">{y}</th>
                                {validationRun.report.gate1.xValues!.map(
                                  (x) => {
                                    const ax =
                                      validationRun.report.gate1.axisX!;
                                    const ay =
                                      validationRun.report.gate1.axisY!;
                                    const cell =
                                      validationRun.report.gate1.cells.find(
                                        (c) =>
                                          c.params[ax] === x &&
                                          c.params[ay] === y,
                                      );
                                    if (!cell) {
                                      return (
                                        <td key={x} className="mono subtle">
                                          —
                                        </td>
                                      );
                                    }
                                    return (
                                      <td key={x}>
                                        <button
                                          type="button"
                                          className={`trd-plateau-cell trd-heatmap-btn mono ${cell.passed ? "is-pass" : "is-fail"}`}
                                          title={Object.entries(cell.params)
                                            .map(([k, v]) => `${k}=${v}`)
                                            .join(", ")}
                                          onClick={() =>
                                            handleApplyParams(cell.params)
                                          }
                                        >
                                          {cell.sharpe.toFixed(1)}
                                        </button>
                                      </td>
                                    );
                                  },
                                )}
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    ) : (
                      <div
                        className="trd-plateau-grid"
                        data-testid="lab-gate1-heatmap"
                      >
                        {validationRun.report.gate1.cells.map((cell, i) => (
                          <button
                            key={i}
                            type="button"
                            className={`trd-plateau-cell trd-heatmap-btn mono ${cell.passed ? "is-pass" : "is-fail"}`}
                            title={Object.entries(cell.params)
                              .map(([k, v]) => `${k}=${v}`)
                              .join(", ")}
                            onClick={() => handleApplyParams(cell.params)}
                          >
                            {cell.sharpe.toFixed(1)}
                          </button>
                        ))}
                      </div>
                    )}
                  </div>

                  <div className="trd-gate-card">
                    <div className="trd-pane-head">
                      <strong>{t("Gate 2: Permutation")}</strong>
                      <span
                        className={`mono ${validationRun.report.gate2.passed ? "wt-pos" : "wt-neg"}`}
                      >
                        {`p=${validationRun.report.gate2.pValue.toFixed(3)}`}
                      </span>
                    </div>
                    <div className="subtle mono">
                      {`${validationRun.report.gate2.iterations}x · beat=${validationRun.report.gate2.beatCount}`}
                    </div>
                    <div className="lab-histogram trd-histogram">
                      {g2Heights.map((h, i) => (
                        <div
                          key={i}
                          className="trd-hist-bar"
                          style={{ height: `${Math.max(4, h)}%` }}
                        />
                      ))}
                    </div>
                  </div>

                  <div className="trd-gate-card">
                    <div className="trd-pane-head">
                      <strong>{t("Gate 3: Walk-Forward")}</strong>
                      <span
                        className={`mono ${validationRun.report.gate3.passed ? "wt-pos" : "wt-neg"}`}
                      >
                        {`OOS ${validationRun.report.gate3.oosSharpe.toFixed(2)}`}
                      </span>
                    </div>
                    <div className="subtle mono">
                      {`Holdout ${validationRun.report.gate3.holdoutSharpe.toFixed(2)} · ${validationRun.report.gate3.holdoutTrades} ${t("Trades")}`}
                    </div>
                  </div>

                  <div className="trd-gate-card">
                    <div className="trd-pane-head">
                      <strong>{t("Gate 4: WF Permutation")}</strong>
                      <span
                        className={`mono ${validationRun.report.gate4.passed ? "wt-pos" : "wt-neg"}`}
                      >
                        {`p=${validationRun.report.gate4.pValue.toFixed(3)}`}
                      </span>
                    </div>
                    <div className="subtle mono">
                      {`${validationRun.report.gate4.iterations}x · beat=${validationRun.report.gate4.beatCount}`}
                    </div>
                    <div className="lab-histogram trd-histogram">
                      {g4Heights.map((h, i) => (
                        <div
                          key={i}
                          className="trd-hist-bar"
                          style={{ height: `${Math.max(4, h)}%` }}
                        />
                      ))}
                    </div>
                  </div>
                </div>
              </div>
            )}

            {valTab === "walk_forward" && (
              <div
                className="trd-results-block"
                data-testid="lab-walk-forward-pane"
              >
                <div className="trd-config-grid">
                  <label className="wt-field">
                    <span>{t("Folds")}</span>
                    <input
                      type="number"
                      min={2}
                      max={12}
                      step={1}
                      aria-label={t("Folds")}
                      data-testid="wf-folds-input"
                      value={wfFolds}
                      onChange={(e) =>
                        setWfFolds(
                          Math.min(
                            12,
                            Math.max(2, Number(e.target.value) || 5),
                          ),
                        )
                      }
                    />
                  </label>
                  <label className="wt-field">
                    <span>{t("Train %")}</span>
                    <input
                      type="number"
                      min={40}
                      max={85}
                      step={5}
                      aria-label={t("Train %")}
                      data-testid="wf-train-ratio-input"
                      value={wfTrainRatio}
                      onChange={(e) =>
                        setWfTrainRatio(
                          Math.min(
                            85,
                            Math.max(40, Number(e.target.value) || 70),
                          ),
                        )
                      }
                    />
                  </label>
                  <label className="wt-field">
                    <span>{t("Window")}</span>
                    <select
                      aria-label={t("Window")}
                      data-testid="wf-mode-select"
                      value={wfMode}
                      onChange={(e) =>
                        setWfMode(e.target.value as WalkForwardMode)
                      }
                    >
                      <option value="expanding">{t("Expanding")}</option>
                      <option value="rolling">{t("Rolling")}</option>
                    </select>
                  </label>
                  <label className="wt-field">
                    <span>{t("Objective")}</span>
                    <select
                      aria-label={t("Objective")}
                      data-testid="wf-objective-select"
                      value={wfObjective}
                      onChange={(e) =>
                        setWfObjective(e.target.value as WalkForwardObjective)
                      }
                    >
                      <option value="sharpe">{t("Sharpe")}</option>
                      <option value="return">{t("Return")}</option>
                      <option value="profit_factor">
                        {t("Profit factor")}
                      </option>
                      <option value="calmar">{t("Calmar")}</option>
                    </select>
                  </label>
                </div>

                <div className="trd-inline-actions">
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    data-testid="wf-run-btn"
                    disabled={busy || core.mode !== "ready"}
                    onClick={() => void onRunWalkForward()}
                  >
                    <Play size={13} aria-hidden="true" />
                    <span>{t("Run Walk-Forward")}</span>
                  </button>
                  {wfResult &&
                    Object.keys(wfResult.recommendedParams ?? {}).length >
                      0 && (
                      <button
                        type="button"
                        className="trade-mini-btn"
                        data-testid="wf-apply-params-btn"
                        onClick={() =>
                          handleApplyParams(wfResult.recommendedParams)
                        }
                      >
                        <Check size={13} aria-hidden="true" />
                        <span>{t("Apply params")}</span>
                      </button>
                    )}
                </div>

                {wfResult && (
                  <div
                    className="trd-results-block"
                    data-testid="lab-walk-forward-results"
                  >
                    <div className="trd-pane-head">
                      <strong
                        className={
                          wfResult.verdict === "ROBUST"
                            ? "wt-pos"
                            : wfResult.verdict === "OVERFIT"
                              ? "wt-neg"
                              : ""
                        }
                      >
                        {`${t("Verdict")}: ${wfResult.verdict}`}
                      </strong>
                      <span className="subtle mono">
                        {`${wfResult.foldsCount} ${t("Folds")} · ${wfResult.durationMs}ms`}
                      </span>
                    </div>

                    <div className="trd-kpi-grid">
                      <div className="trd-kpi-tile">
                        <span>{t("Stability")}</span>
                        <strong className="mono">
                          {`${wfResult.stabilityScore.toFixed(0)}/100`}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("OOS Efficiency")}</span>
                        <strong className="mono">
                          {`${(wfResult.oosEfficiencyRatio * 100).toFixed(0)}%`}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("Positive folds")}</span>
                        <strong className="mono">
                          {`${wfResult.positiveFoldsPct.toFixed(0)}%`}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("Stitched return")}</span>
                        <strong
                          className={`mono ${wfResult.stitchedMetrics.totalReturnPct >= 0 ? "wt-pos" : "wt-neg"}`}
                        >
                          {formatSignedPct(
                            wfResult.stitchedMetrics.totalReturnPct,
                          )}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("OOS Sharpe")}</span>
                        <strong className="mono">
                          {wfResult.stitchedMetrics.annualizedSharpe.toFixed(2)}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("Max DD")}</span>
                        <strong className="mono">
                          {`${wfResult.stitchedMetrics.maxDrawdownPct.toFixed(2)}%`}
                        </strong>
                      </div>
                    </div>

                    {wfEquityPolyline && (
                      <div className="trd-chart-frame">
                        <div className="trd-pane-head">
                          <span className="subtle mono">
                            {`${t("Stitched OOS equity")} · IS ${wfResult.avgIsSharpe.toFixed(2)} → OOS ${wfResult.avgOosSharpe.toFixed(2)}`}
                          </span>
                        </div>
                        <svg
                          className="trd-equity-svg"
                          viewBox="0 0 360 84"
                          role="img"
                          aria-label={t("Stitched OOS equity")}
                        >
                          <polyline
                            className="lab-equity-line trd-equity-line"
                            points={wfEquityPolyline}
                          />
                        </svg>
                      </div>
                    )}

                    {wfResult.warnings && wfResult.warnings.length > 0 && (
                      <div className="trd-stress-warnings subtle">
                        {wfResult.warnings.map((w, i) => (
                          <div key={i}>{w}</div>
                        ))}
                      </div>
                    )}

                    {wfResult.folds.length > 0 && (
                      <div
                        className="trd-trades-wrap"
                        data-testid="lab-wf-folds-table"
                      >
                        <table className="trd-trades-table">
                          <thead>
                            <tr>
                              <th>{t("Fold")}</th>
                              <th>{t("OOS window")}</th>
                              <th>{t("IS Sharpe")}</th>
                              <th>{t("OOS Sharpe")}</th>
                              <th>{t("OOS Return")}</th>
                              <th>{t("Max DD")}</th>
                              <th>{t("Trades")}</th>
                              <th>{t("Params")}</th>
                            </tr>
                          </thead>
                          <tbody>
                            {wfResult.folds.map((f) => {
                              const paramText = Object.entries(
                                f.bestParams ?? {},
                              )
                                .map(([k, v]) => `${k}=${v}`)
                                .join(" ");
                              return (
                                <tr key={f.fold}>
                                  <td className="mono">{`#${f.fold}`}</td>
                                  <td className="mono">
                                    {`${formatDateShort(f.testStartSec)}–${formatDateShort(f.testEndSec)}`}
                                  </td>
                                  <td className="mono">
                                    {f.trainMetrics.annualizedSharpe.toFixed(2)}
                                  </td>
                                  <td
                                    className={`mono ${f.oosSharpe >= 0 ? "wt-pos" : "wt-neg"}`}
                                  >
                                    {f.oosSharpe.toFixed(2)}
                                  </td>
                                  <td
                                    className={`mono ${f.oosReturnPct >= 0 ? "wt-pos" : "wt-neg"}`}
                                  >
                                    {formatSignedPct(f.oosReturnPct)}
                                  </td>
                                  <td className="mono">
                                    {`${f.oosMaxDrawdownPct.toFixed(1)}%`}
                                  </td>
                                  <td className="mono">{f.oosTrades}</td>
                                  <td className="mono">{paramText || "—"}</td>
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                    )}
                  </div>
                )}
              </div>
            )}

            {valTab === "monte_carlo" && (
              <div
                className="trd-results-block"
                data-testid="lab-monte-carlo-pane"
              >
                <div className="trd-config-grid">
                  <label className="wt-field">
                    <span>{t("Iterations")}</span>
                    <select
                      aria-label={t("Iterations")}
                      data-testid="mc-iters-select"
                      value={mcIters}
                      onChange={(e) =>
                        setMcIters(Number(e.target.value) || 1000)
                      }
                    >
                      {[250, 500, 1000, 2000, 5000].map((n) => (
                        <option key={n} value={n}>
                          {n}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="wt-field">
                    <span>{t("Resampling")}</span>
                    <select
                      aria-label={t("Resampling")}
                      data-testid="mc-method-select"
                      value={mcMethod}
                      onChange={(e) =>
                        setMcMethod(e.target.value as MonteCarloMethod)
                      }
                    >
                      <option value="iid_bootstrap">
                        {t("IID Bootstrap")}
                      </option>
                      <option value="block_bootstrap">
                        {t("Block Bootstrap")}
                      </option>
                      <option value="shuffle">{t("Trade Shuffle")}</option>
                    </select>
                  </label>
                  {mcMethod === "block_bootstrap" && (
                    <label className="wt-field">
                      <span>{t("Block size")}</span>
                      <input
                        type="number"
                        min={2}
                        max={20}
                        step={1}
                        aria-label={t("Block size")}
                        value={mcBlockSize}
                        onChange={(e) =>
                          setMcBlockSize(
                            Math.min(
                              20,
                              Math.max(2, Number(e.target.value) || 4),
                            ),
                          )
                        }
                      />
                    </label>
                  )}
                  <label className="wt-field">
                    <span>{t("Ruin DD %")}</span>
                    <input
                      type="number"
                      min={10}
                      max={95}
                      step={5}
                      aria-label={t("Ruin DD %")}
                      data-testid="mc-ruin-input"
                      value={mcRuinPct}
                      onChange={(e) =>
                        setMcRuinPct(
                          Math.min(
                            95,
                            Math.max(10, Number(e.target.value) || 50),
                          ),
                        )
                      }
                    />
                  </label>
                  <label className="wt-field">
                    <span>{t("Seed")}</span>
                    <input
                      type="number"
                      min={1}
                      step={1}
                      aria-label={t("Seed")}
                      value={mcSeed}
                      onChange={(e) =>
                        setMcSeed(Math.max(1, Number(e.target.value) || 42))
                      }
                    />
                  </label>
                </div>

                <div className="trd-inline-actions">
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    data-testid="mc-run-btn"
                    disabled={busy || core.mode !== "ready"}
                    onClick={() => void onRunMonteCarlo()}
                  >
                    <Play size={13} aria-hidden="true" />
                    <span>{t("Run Monte Carlo")}</span>
                  </button>
                </div>

                {mcResult && (
                  <div
                    className="trd-results-block"
                    data-testid="lab-monte-carlo-results"
                  >
                    <div className="trd-pane-head">
                      <strong
                        className={
                          mcResult.verdict === "RESILIENT"
                            ? "wt-pos"
                            : mcResult.verdict === "FRAGILE"
                              ? "wt-neg"
                              : ""
                        }
                      >
                        {`${t("Verdict")}: ${mcResult.verdict}`}
                      </strong>
                      <span className="subtle mono">
                        {`${mcResult.iterations}x · ${mcResult.tradeCount} ${t("Trades")} · ${mcResult.durationMs}ms`}
                      </span>
                    </div>

                    <div className="trd-kpi-grid">
                      <div className="trd-kpi-tile">
                        <span>{t("Median return")}</span>
                        <strong
                          className={`mono ${mcResult.totalReturnPct.p50 >= 0 ? "wt-pos" : "wt-neg"}`}
                        >
                          {formatSignedPct(mcResult.totalReturnPct.p50)}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("P5 tail")}</span>
                        <strong
                          className={`mono ${mcResult.totalReturnPct.p5 >= 0 ? "wt-pos" : "wt-neg"}`}
                        >
                          {formatSignedPct(mcResult.totalReturnPct.p5)}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("Median DD")}</span>
                        <strong className="mono">
                          {`${mcResult.maxDrawdownPct.p50.toFixed(1)}%`}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("P95 DD")}</span>
                        <strong className="mono wt-neg">
                          {`${mcResult.maxDrawdownPct.p95.toFixed(1)}%`}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("Profitable paths")}</span>
                        <strong className="mono">
                          {`${mcResult.profitablePathsPct.toFixed(1)}%`}
                        </strong>
                      </div>
                      <div className="trd-kpi-tile">
                        <span>{t("Prob. of ruin")}</span>
                        <strong
                          className={`mono ${mcResult.probabilityOfRuinPct >= 10 ? "wt-neg" : "wt-pos"}`}
                        >
                          {`${mcResult.probabilityOfRuinPct.toFixed(1)}%`}
                        </strong>
                      </div>
                    </div>

                    {mcFan && (
                      <div className="trd-chart-frame">
                        <div className="trd-pane-head">
                          <span className="subtle mono">
                            {t("Equity fan chart (P5–P95 / P25–P75 / P50)")}
                          </span>
                          <span className="subtle mono">
                            {`$${Math.round(mcResult.finalEquity.p5).toLocaleString()} – $${Math.round(mcResult.finalEquity.p95).toLocaleString()}`}
                          </span>
                        </div>
                        <svg
                          className="trd-mc-fan-svg"
                          viewBox="0 0 360 124"
                          preserveAspectRatio="none"
                          role="img"
                          aria-label={t("Monte Carlo equity fan")}
                          data-testid="lab-mc-fan-svg"
                        >
                          <line
                            x1="6"
                            x2="354"
                            y1={mcFan.capitalY}
                            y2={mcFan.capitalY}
                            className="trd-mc-ref-line"
                          />
                          {mcFan.ruinY >= 0 && (
                            <line
                              x1="6"
                              x2="354"
                              y1={mcFan.ruinY}
                              y2={mcFan.ruinY}
                              className="trd-mc-ruin-line"
                            />
                          )}
                          <polygon
                            points={mcFan.outerBand}
                            className="trd-mc-band-outer"
                          />
                          <polygon
                            points={mcFan.innerBand}
                            className="trd-mc-band-inner"
                          />
                          <polyline
                            points={mcFan.medianLine}
                            className="trd-mc-median-line"
                          />
                          <polyline
                            points={mcFan.actualLine}
                            className="trd-mc-actual-line"
                          />
                        </svg>
                      </div>
                    )}

                    {mcResult.warnings && mcResult.warnings.length > 0 && (
                      <div className="trd-stress-warnings subtle">
                        {mcResult.warnings.map((w, i) => (
                          <div key={i}>{w}</div>
                        ))}
                      </div>
                    )}

                    <div className="trd-gates-grid">
                      {mcResult.drawdownBreaches &&
                        mcResult.drawdownBreaches.length > 0 && (
                          <div className="trd-gate-card">
                            <div className="trd-pane-head">
                              <strong>{t("Drawdown breach odds")}</strong>
                            </div>
                            <div
                              className="trd-dd-breach-list"
                              data-testid="lab-mc-dd-breaches"
                            >
                              {mcResult.drawdownBreaches.map((b) => (
                                <div
                                  key={b.thresholdPct}
                                  className="trd-dd-breach-row"
                                >
                                  <span className="mono">
                                    {`>= ${b.thresholdPct.toFixed(0)}%`}
                                  </span>
                                  <div className="trd-dd-breach-track">
                                    <div
                                      className="trd-dd-breach-bar"
                                      style={{
                                        width: `${Math.min(100, Math.max(0, b.probabilityPct))}%`,
                                      }}
                                    />
                                  </div>
                                  <span className="mono">
                                    {`${b.probabilityPct.toFixed(1)}%`}
                                  </span>
                                </div>
                              ))}
                            </div>
                          </div>
                        )}

                      {mcHistHeights.length > 0 && (
                        <div className="trd-gate-card">
                          <div className="trd-pane-head">
                            <strong>{t("Return distribution")}</strong>
                            <span className="subtle mono">
                              {`P95 ${formatSignedPct(mcResult.totalReturnPct.p95)}`}
                            </span>
                          </div>
                          <div className="lab-histogram trd-histogram">
                            {mcHistHeights.map((h, i) => (
                              <div
                                key={i}
                                className="trd-hist-bar"
                                style={{ height: `${Math.max(4, h)}%` }}
                              />
                            ))}
                          </div>
                        </div>
                      )}
                    </div>
                  </div>
                )}
              </div>
            )}

            {orderedTasks.length > 0 && (
              <div className="trd-results-block">
                <span className="trd-section-label">
                  {t("Automated tasks")}
                </span>
                <div className="wt-hairline-table">
                  {orderedTasks.slice(0, 4).map((task) => (
                    <div key={task.id} className="wt-hairline-row trd-task-row">
                      <div className="trd-task-meta">
                        <strong>{task.name}</strong>
                        <span className="subtle mono">
                          {`${task.status} · ${task.executionBinding?.symbol || "BTC"}`}
                        </span>
                      </div>
                      <div className="trd-inline-actions">
                        <button
                          type="button"
                          className="trade-mini-btn"
                          disabled={busy || core.mode !== "ready"}
                          onClick={() => void onShareTaskToHub(task.id)}
                        >
                          <span>{t("Share")}</span>
                        </button>
                        <button
                          type="button"
                          className="trade-mini-btn"
                          onClick={() => (onOpenTasks ?? onOpenTasksTrigger)()}
                        >
                          <span>{t("Open")}</span>
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {recentRuns.length > 0 && (
              <div className="trd-results-block">
                <span className="trd-section-label">{t("Recent runs")}</span>
                <div className="wt-hairline-table">
                  {recentRuns.slice(0, 5).map((r) => (
                    <button
                      key={r.id}
                      type="button"
                      className="wt-hairline-row trd-run-btn"
                      onClick={() => void onOpenRun(r.id)}
                    >
                      <strong>{`${r.scriptName} · ${r.symbol} ${r.interval}`}</strong>
                      <span className="trade-source-pill mono">
                        {`${r.grade} (${r.gatesPassed}/4)`}
                      </span>
                    </button>
                  ))}
                </div>
              </div>
            )}
          </section>
        </div>
      )}

      {deployOpen && (
        <Dialog
          title={t("Deploy to Tasks")}
          onClose={() => setDeployOpen(false)}
        >
          <div className="trd-import-modal" data-testid="deploy-task-modal">
            <label className="wt-field">
              <span>{t("Execution mode")}</span>
              <select
                aria-label={t("Execution mode")}
                value={deployAccountId}
                onChange={(e) => setDeployAccountId(e.target.value)}
              >
                {!deployAccount && (
                  <option disabled value={deployAccountId}>
                    {t("Unavailable")} · {deployAccountId}
                  </option>
                )}
                {tradeAccounts
                  .filter((acc) =>
                    selectedTradeAccount(tradeAccounts, acc.id, venue),
                  )
                  .map((acc) => (
                    <option key={acc.id} value={acc.id}>
                      {acc.label}
                      {acc.executionMode === "live" ? ` (${t("Live")})` : ""}
                    </option>
                  ))}
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Trigger")}</span>
              <select
                aria-label={t("Trigger")}
                value={deployTrigger}
                onChange={(e) =>
                  setDeployTrigger(e.target.value as "bar_close" | "webhook")
                }
              >
                <option value="bar_close">
                  {t("Bar close (non-repainting)")}
                </option>
                <option value="webhook">{t("TradingView Webhook")}</option>
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Daily loss cap ($)")}</span>
              <input
                type="number"
                min="0"
                step="10"
                value={deployLossCap}
                onChange={(e) =>
                  setDeployLossCap(Math.max(0, Number(e.target.value) || 0))
                }
              />
            </label>
            <div className="trd-inline-actions">
              <button
                type="button"
                className="trade-mini-btn"
                data-testid="deploy-task-open-composer-btn"
                disabled={!deployAccount || busy}
                onClick={handleAutomateInTasks}
              >
                <ExternalLink size={13} aria-hidden="true" />
                <span>{t("Open in Tasks Composer")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid="deploy-task-confirm-btn"
                disabled={!deployAccount || busy || core.mode !== "ready"}
                onClick={() => void handleDeployScriptWorkflow()}
              >
                <Zap size={13} aria-hidden="true" />
                <span>{t("Deploy workflow")}</span>
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {importOpen && (
        <Dialog title={t("Import JSON")} onClose={() => setImportOpen(false)}>
          <div className="trd-import-modal">
            <label className="wt-field">
              <span>{t("JSON file")}</span>
              <input
                type="file"
                accept="application/json,.json"
                onChange={handleImportFile}
              />
            </label>
            <label className="wt-field">
              <span>{t("Bundle JSON")}</span>
              <textarea
                aria-label={t("Bundle JSON")}
                className="trd-code-editor"
                value={importRaw}
                onChange={(e) => setImportRaw(e.target.value)}
              />
            </label>
            <div className="trd-inline-actions">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => setImportOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                onClick={applyImport}
              >
                {t("Import")}
              </button>
            </div>
          </div>
        </Dialog>
      )}

      <HubInspectModal
        pkg={inspectHubPkg}
        core={core}
        busy={busy}
        onInstall={async (id, bindings, pin) => {
          await onInstallHub(id, bindings, pin);
          setInspectHubPkg(null);
        }}
        onFork={async (id, bindings) => {
          await onForkHub(id, bindings);
          setInspectHubPkg(null);
        }}
        onNotice={setNotice}
        onClose={() => setInspectHubPkg(null)}
      />
    </div>
  );
}
