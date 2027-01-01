import { HistoricalReplay } from "./HistoricalReplay";
import { initialRuleSource as DEFAULT_SCRIPT_SOURCE } from "./strategy-rules";
import { StrategyRules } from "./StrategyRules";
import { StrategyStudies } from "./StrategyStudies";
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
  restoreScriptVersion,
  runLabBacktest,
  runLabValidation,
  saveLabScript,
  slugifyScriptId,
  type BacktestResult,
  type LabScript,
  type ScriptVersion,
  type TradeFill,
  type ValidationRunRecord,
  type ValidationRunSummary,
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
  handoffTaskDraftToTasks,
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
  buildStudioDraft,
  studioSaveRevision,
  applyStudioTask,
  studioPageSize,
  strategyTemplate,
  workflowSymbol,
  STRATEGY_WORKFLOW_TEMPLATES,
  TRADE_WORKFLOW_SEED_KEY,
} from "./strategy-workflow-templates";
import {
  installHubDeskBlueprintTemplate,
  TRADE_WORKSPACES_STORAGE_KEY,
} from "../../trade-workspaces";
import {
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
  downloadScriptBundle,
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
  const [lastRun, setWorkflowLatestRun] = useState<TaskRun | null>(null);
  const workflowLatestRun =
    lastRun?.taskId === selectedWorkflowId ? lastRun : null;
  const runRequest = useRef(0);
  const workflowIdRef = useRef(selectedWorkflowId);
  workflowIdRef.current = selectedWorkflowId;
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

  const [selectedScript, setSelectedScript] = useState<LabScript | null>(null);
  const selectedScriptId = selectedScript?.id ?? "";
  const [scriptIdInput, setScriptIdInput] = useState("custom-ema-rsi");
  const [scriptNameInput, setScriptNameInput] = useState("Custom Strategy");
  const [scriptCatInput, setScriptCatInput] = useState("trend");
  const [scriptSourceInput, setSource] = useState(DEFAULT_SCRIPT_SOURCE);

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
  // A draft replacement must not inherit another script's trial inputs.
  function setScriptSourceInput(source: string) {
    setParamOverrides({});
    setSource(source);
  }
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
  const [history, setHistory] = useState<{
    script: LabScript;
    versions: ScriptVersion[];
    failed?: boolean;
  } | null>(null);
  const currentHistory = history?.script === selectedScript ? history : null;
  const scriptVersions = currentHistory?.versions ?? [];
  const versionsLoading = versionsOpen && !currentHistory;

  const [backtest, setBacktest] = useState<BacktestResult | null>(null);
  const [validationRun, setValidationRun] =
    useState<ValidationRunRecord | null>(null);
  const [recentRuns, setRecentRuns] = useState<ValidationRunSummary[]>([]);
  const [valTab, setValTab] = useState<
    "backtest" | "four_gate" | "walk_forward" | "monte_carlo"
  >("backtest");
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
    setSelectedScript(s);
    setScriptIdInput(s.id);
    setScriptNameInput(s.name);
    setScriptCatInput(s.category || "trend");
    setSource(s.source);
    setParamOverrides({});
    setVersionsOpen(false);
  }, []);

  const coreRef = useRef(core);
  coreRef.current = core;
  const selectedScriptIdRef = useRef(selectedScriptId);
  selectedScriptIdRef.current = selectedScriptId;
  const onScriptsChangedRef = useRef(onScriptsChanged);
  onScriptsChangedRef.current = onScriptsChanged;

  const scriptRead = useRef(0);
  const refreshScriptLibrary = useCallback(async () => {
    const client = coreRef.current;
    const request = ++scriptRead.current;
    const { scripts } = await listLabScripts(client);
    if (
      client.request !== coreRef.current.request ||
      request !== scriptRead.current
    )
      return;
    const list = scripts ?? [];
    setScripts(list);
    onScriptsChangedRef.current?.(list);
    return list;
  }, []);
  const taskVersion = useRef(0);
  const applyWorkflow = useCallback((task: UniversalTask) => {
    ++taskVersion.current;
    setTradingTasks((rows) => applyStudioTask(rows, task));
  }, []);
  const loadLab = useCallback(async () => {
    const curCore = coreRef.current;
    const version = taskVersion.current;
    if (curCore.mode !== "ready") return;
    try {
      const [scRes, runsRes, hubRes, srcRes, pages, feedsRes, accRes] =
        await Promise.all([
          refreshScriptLibrary(),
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
          Promise.all(
            ["trading", "news", "research"].map((goal) =>
              listUniversalTasks(curCore, {
                goal,
                limit: studioPageSize,
              }).catch(() => [] as UniversalTask[]),
            ),
          ),
          fetchCustomFeeds(curCore).catch(() => [] as CustomFeedSummary[]),
          getTradeAccounts(curCore),
        ]);
      if (curCore.request !== coreRef.current.request) return;
      const list = scRes ?? [];
      setRecentRuns(runsRes.runs ?? []);
      setHubPackages(hubRes.packages ?? []);
      setHubSources(srcRes.sources ?? []);
      const loaded = Array.from(
        new Map(pages.flat().map((task) => [task.id, task])).values(),
      );
      const changed = version !== taskVersion.current;
      // A creation or pause may have committed while these pages were loading.
      setTradingTasks((current) =>
        changed ? current.reduceRight(applyStudioTask, loaded) : loaded,
      );
      setCustomFeeds(feedsRes ?? []);
      setTradeAccounts(accRes.accounts);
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
      return list;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load strategies"),
      );
    }
  }, [core.mode, core.request, refreshScriptLibrary, selectScriptRecord, t]);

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
        limit?: number;
        params?: Record<string, number>;
        lowerPrice?: number;
        upperPrice?: number;
        levels?: number;
        accountId?: string;
        walletHandle?: string;
        studio?: NonNullable<ReturnType<typeof buildStudioDraft>>;
        dailyLossCapUsd?: number;
      },
    ) => {
      if (coreRef.current.mode !== "ready") return;
      const studio = opts?.studio;
      const tpl = strategyTemplate(templateId);
      if (!tpl) {
        setError(t("Unavailable"));
        return;
      }
      const useVenue = opts?.venue || venue || "hyperliquid";
      const useSymbol = workflowSymbol(
        useVenue,
        opts?.symbol || symbol || "BTC",
      );
      const schedKind = studio?.scheduleKind ?? tpl.scheduleKind;
      const schedSpec =
        schedKind === "interval"
          ? { intervalSec: studio?.intervalSec ?? tpl.intervalSec }
          : {
              eventFilter:
                studio?.eventFilter ?? tpl.eventFilter ?? "world.urgent",
            };
      const lossCap = studio?.dailyLossCapUsd ?? opts?.dailyLossCapUsd;
      setBusy(true);
      setError("");
      setNotice("");
      try {
        const graph =
          studio?.workflowGraph ??
          buildStrategyWorkflowGraph(tpl.id, {
            venue: useVenue,
            symbol: useSymbol,
            interval: opts?.interval || interval,
            scriptId: opts?.scriptId,
            scriptName: opts?.scriptName,
            limit: opts?.limit,
            params: opts?.params,
            lowerPrice: opts?.lowerPrice,
            upperPrice: opts?.upperPrice,
            levels: opts?.levels,
          });
        const research = tpl.category === "research";
        const client = coreRef.current;
        const created = await createUniversalTask(client, {
          workflowGraph: graph,
          name:
            studio?.name ??
            (opts?.scriptName
              ? `${opts.scriptName} · ${useSymbol}`
              : `${useSymbol} ${tpl.name}`),
          goalDomain: research
            ? "research"
            : tpl.category === "news"
              ? "news"
              : "trading",
          goalObjective: studio?.goalObjective ?? tpl.description,
          scheduleKind: schedKind,
          scheduleSpec: schedSpec,
          execMode: tpl.execMode,
          approvalPolicy: research ? "manual" : "semi_auto",
          executionBinding: research
            ? { venue: useVenue, symbol: useSymbol }
            : {
                venue: useVenue,
                symbol: useSymbol,
                ...(opts?.accountId && opts.accountId !== "paper"
                  ? { accountId: opts.accountId }
                  : {}),
                ...(opts?.walletHandle
                  ? { walletHandle: opts.walletHandle }
                  : {}),
              },
          attachments: opts?.scriptId
            ? { scriptId: opts.scriptId, strategyId: opts.scriptId }
            : undefined,
          constraints: {
            ...(tpl.macroBlackoutMin
              ? { macroBlackoutMin: tpl.macroBlackoutMin }
              : {}),
            ...(lossCap && lossCap > 0 ? { dailyLossCapUsd: lossCap } : {}),
            stopOnReversal: true,
          },
          status: "draft",
          createdVia: "ui",
        });
        if (client.request !== coreRef.current.request) return;
        applyWorkflow(created);
        setDeployOpen(false);
        setStudioMode("workflow");
        setSelectedWorkflowId(created.id);
        setNotice(`${tpl.name} (${useSymbol})`);
      } catch (err) {
        setError(err instanceof Error ? err.message : t("Error"));
      } finally {
        setBusy(false);
      }
    },
    [venue, symbol, interval, applyWorkflow, t],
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
      const tpl = parsed.templateId && strategyTemplate(parsed.templateId);
      if (!tpl) {
        setPendingWorkflowSeed(null);
        setError(t("Unavailable"));
        return;
      }
      setPendingWorkflowSeed({
        templateId: tpl.id,
        venue: parsed.venue,
        symbol: parsed.symbol,
        lowerPrice: parsed.lowerPrice,
        upperPrice: parsed.upperPrice,
        levels: parsed.levels,
      });
    } catch {
      setPendingWorkflowSeed(null);
    }
  }, [core.mode, t]);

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
    const request = ++runRequest.current;
    const controller = new AbortController();
    setWorkflowLatestRun(null);
    coreRef.current
      .request<{ runs: TaskRun[] }>(
        `tasks/${encodeURIComponent(selectedWorkflowId)}/runs?limit=1`,
        "GET",
        undefined,
        controller.signal,
      )
      .then(({ runs }) => {
        if (request === runRequest.current && !controller.signal.aborted)
          setWorkflowLatestRun(runs?.[0] ?? null);
      })
      .catch(() => {
        if (request === runRequest.current && !controller.signal.aborted)
          setError(t("Unavailable"));
      });
    return () => controller.abort();
  }, [core.request, core.mode, studioMode, selectedWorkflowId, t]);

  const handleSaveWorkflowGraph = async (
    taskId: string,
    graph: WorkflowGraph,
    policyHash: string,
  ) => {
    const { task } = await saveTaskGraph(core, taskId, graph, policyHash);
    if (core.request === coreRef.current.request) applyWorkflow(task);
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
    const { accounts: fresh } = await getTradeAccounts(core);
    setTradeAccounts(fresh);
    if (workflowAccount(task, fresh).unavailable)
      throw new Error(t("Account unavailable. Select an account again."));
  }

  const handleRunWorkflowNow = async (task: UniversalTask) => {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await reviewWorkflowAccount(task);
      let run: TaskRun | undefined;
      try {
        run = await runUniversalTaskNow(core, task.id);
        if (run.status === "failed" || run.status === "uncertain") {
          setError(run.error || run.decisionSummary || t("Error"));
        } else {
          setNotice(
            run.decisionSummary ||
              (run.status === "completed" ? t("Run completed") : run.status),
          );
        }
      } finally {
        // A failed run can still commit a receipt and pause its task.
        const detail = await getTaskDetail(core, task.id).catch(() => null);
        if (core.request === coreRef.current.request) {
          if (detail) applyWorkflow(detail.task);
          else setError(t("Unavailable"));
          if (workflowIdRef.current === task.id) {
            ++runRequest.current;
            setWorkflowLatestRun(run ?? detail?.runs?.[0] ?? null);
          }
        }
      }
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
        const paused = await pauseUniversalTask(core, task.id);
        if (core.request !== coreRef.current.request) return;
        applyWorkflow(paused);
        setNotice(`${t("Paused")}: ${task.name}`);
      } else {
        return (onOpenTasks ?? onOpenTasksTrigger)();
      }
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

  async function saveCurrentScript(
    category = scriptCatInput === "indicator" ? "trend" : scriptCatInput,
  ): Promise<LabScript | null> {
    if (core.mode !== "ready") return null;
    const id = slugifyScriptId(scriptIdInput || scriptNameInput);
    const saved = await saveLabScript(core, {
      id,
      expectedRevision: studioSaveRevision(selectedScript, id),
      name: scriptNameInput.trim() || "Custom Strategy",
      category,
      source: scriptSourceInput,
    });
    if (core.request !== coreRef.current.request) return null;
    selectScriptRecord(saved);
    await refreshScriptLibrary().catch(() =>
      setError(t("Failed to load strategies")),
    );
    return saved;
  }

  useEffect(() => {
    if (!versionsOpen || !selectedScript || core.mode !== "ready") {
      setHistory(null);
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    setHistory(null);
    listScriptVersions(coreRef.current, selectedScript.id, 25, signal)
      .then(({ versions }) => {
        if (!signal.aborted)
          setHistory({
            script: selectedScript,
            versions: (versions ?? []).filter(
              (v) => v.scriptId === selectedScript.id,
            ),
          });
      })
      .catch(() => {
        if (!signal.aborted)
          setHistory({ script: selectedScript, versions: [], failed: true });
      });
    return () => controller.abort();
  }, [versionsOpen, selectedScript, core.request, core.mode]);

  async function onRestoreVersion(version: ScriptVersion) {
    if (
      core.mode !== "ready" ||
      !selectedScript?.revision ||
      !currentHistory ||
      version.scriptId !== selectedScript.id ||
      !scriptVersions.includes(version)
    )
      return;
    setBusy(true);
    setError("");
    try {
      const restored = await restoreScriptVersion(
        core,
        selectedScript.id,
        version.version,
        selectedScript.revision,
      );
      if (core.request !== coreRef.current.request) return;
      if (selectedScriptIdRef.current === restored.id)
        selectScriptRecord(restored);
      setNotice(`${t("Restored")} v${version.version}`);
      await refreshScriptLibrary().catch(() =>
        setError(t("Failed to load strategies")),
      );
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
      await saveCurrentScript(scriptCatInput);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to save script"));
    } finally {
      setBusy(false);
    }
  }

  async function onDeleteScript(row: LabScript) {
    // A refreshed library row may be newer than the open editor.
    const script = selectedScript?.id === row.id ? selectedScript : row;
    if (core.mode !== "ready" || !script.revision) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await deleteLabScript(core, script.id, script.revision);
      if (core.request !== coreRef.current.request) return;
      if (selectedScriptIdRef.current === script.id) {
        setSelectedScript(null);
        setVersionsOpen(false);
      }
      await refreshScriptLibrary().catch(() =>
        setError(t("Failed to load strategies")),
      );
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

  function handleApplyParams(params: Record<string, number>) {
    if (!params || Object.keys(params).length === 0) return;
    let next: string;
    try {
      next = applyParamsToScriptSource(scriptSourceInput, params);
    } catch {
      setNotice("");
      setError(t("Parameters do not match this script."));
      return;
    }
    setError("");
    userEditedScriptRef.current = true;
    setParamOverrides(params);
    setSource(next);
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
      const refreshed = await loadLab();
      if (pkg.kind === "task_flow") {
        setInstalledTaskNotice(pkg.deployedSummary || pkg.name);
        setNotice(`${t("Installed")}: ${pkg.name}`);
      } else if (pkg.kind === "fasedscript") {
        setRailMode("library");
        const scriptId = pkg.deployedId ?? pkg.id;
        const installed = refreshed?.find((s) => s.id === scriptId);
        if (installed) selectScriptRecord(installed);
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
    downloadScriptBundle({
      id: scriptIdInput || scriptNameInput,
      name: scriptNameInput,
      category: scriptCatInput,
      source: scriptSourceInput,
    });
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
      setSelectedScript(null);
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
    const { accounts: fresh } = await getTradeAccounts(coreRef.current);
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

  async function deployScript(destination: "composer" | "workflow") {
    if (core.mode !== "ready" || busy) return;
    setBusy(true);
    setError("");
    try {
      const fresh = await listLabScripts(core);
      const scriptId = slugifyScriptId(scriptIdInput || scriptNameInput);
      const scriptName = scriptNameInput.trim() || "Custom Strategy";
      let saved = fresh.scripts.find((s) => s.id === scriptId);
      const original = selectedScript;
      // Keep direct custom autosave, but never replace a different or newer record.
      if (
        destination === "workflow" &&
        ((!saved && !scripts.some((s) => s.id === scriptId)) ||
          (saved &&
            !saved.builtIn &&
            saved.id === original?.id &&
            saved.revision === original.revision &&
            saved.source === original.source &&
            saved.name === original.name &&
            (saved.source !== scriptSourceInput || saved.name !== scriptName)))
      ) {
        saved = (await saveCurrentScript()) ?? undefined;
        setParamOverrides(paramOverrides);
      }
      const studio = buildStudioDraft(saved, {
        scriptId,
        scriptName,
        source: scriptSourceInput,
        venue,
        symbol,
        interval,
        limit: barsLimit,
        params: paramOverrides,
        triggerMode: deployTrigger,
        dailyLossCapUsd: deployLossCap,
      });
      if (!studio) {
        setError(
          t(
            "Save the current script before creating a task. Use a new ID for an edited built-in script.",
          ),
        );
        return;
      }
      if (core.request !== coreRef.current.request) return;
      const account = await reviewDeployment();
      if (!account || core.request !== coreRef.current.request) return;
      const live = account.executionMode === "live";
      if (destination === "composer") {
        const walletHandle = live
          ? deployAccountId.startsWith("venue:")
            ? "@" + deployAccountId
            : deployAccountId
          : undefined;
        if (
          !handoffTaskDraftToTasks({ ...studio, walletHandle }, () => {
            setDeployOpen(false);
            (onOpenTasks ?? onOpenTasksTrigger)();
          })
        )
          setError(t("Unavailable"));
        return;
      }
      await deployWorkflowTemplate("wf-fasedscript-live", {
        studio,
        venue: studio.venue,
        symbol: studio.symbol,
        scriptId: studio.scriptId,
        accountId:
          live && account.kind !== "solana" ? deployAccountId : undefined,
        walletHandle:
          live && account.kind === "solana" ? deployAccountId : undefined,
      });
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message === "Invalid strategy settings"
            ? t("Invalid strategy settings")
            : err.message
          : t("Error"),
      );
    } finally {
      setBusy(false);
    }
  }

  const activeScriptSpec = selectedScript;
  const equityPolyline = buildEquityPolyline(backtest?.equity ?? [], 360, 84);
  return (
    <div className="trd-subview-wrap">
      {error && !deployOpen && (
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
                    setSelectedScript(null);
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
                          disabled={busy || !s.revision}
                          onClick={() => void onDeleteScript(s)}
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
                  onSourcesChanged={async () => {
                    await loadLab();
                  }}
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
                          setSelectedScript(null);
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
                  disabled={busy || core.mode !== "ready" || !selectedScript}
                  onClick={() => setVersionsOpen((open) => !open)}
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

            {versionsOpen && selectedScript && (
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
                {currentHistory?.failed ? (
                  <div role="alert">{t("Unavailable")}</div>
                ) : scriptVersions.length === 0 ? (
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
                          disabled={busy || !selectedScript.revision}
                          onClick={() => void onRestoreVersion(ver)}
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

            <HistoricalReplay
              source={scriptSourceInput}
              params={paramOverrides}
            />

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
              <StrategyRules
                source={scriptSourceInput}
                onChange={(next) => {
                  userEditedScriptRef.current = true;
                  setScriptSourceInput(next);
                }}
              >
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
              </StrategyRules>
            </div>
          </section>

          <section className="trd-pane-card trd-strat-validation">
            <div className="trd-pane-head">
              <h2>{t("Candle backtest")}</h2>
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

            <details className="study-costs">
              <summary>
                {t("Costs and risk")} · {initialCapital} USD · {leverage}× ·{" "}
                {t("Taker bps")} {takerFeeBps}
              </summary>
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
                    onChange={(e) =>
                      setFundingBps8h(Number(e.target.value) || 0)
                    }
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
                        Math.min(
                          35,
                          Math.max(10, Number(e.target.value) || 30),
                        ),
                      )
                    }
                  />
                </label>
              </div>
            </details>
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
                  {backtest.decisionTime && (
                    <span
                      title={[
                        backtest.assumptions,
                        backtest.datasetId,
                        backtest.strategyId,
                      ].join(" · ")}
                    >
                      {t("Signals")} {backtest.decisions?.length ?? 0} ·{" "}
                      {new Date(backtest.decisionTime * 1000)
                        .toISOString()
                        .slice(0, 16)
                        .replace("T", " ")}{" "}
                      UTC
                    </span>
                  )}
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

            <StrategyStudies
              valTab={valTab}
              validationRun={validationRun}
              busy={busy}
              setBusy={setBusy}
              setError={setError}
              request={() => ({
                scriptId: selectedScriptId || slugifyScriptId(scriptIdInput),
                source: scriptSourceInput,
                config: buildBacktestConfig(),
              })}
              initialCapital={initialCapital}
              handleApplyParams={handleApplyParams}
            />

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
            {error && <div role="alert">{error}</div>}
            <div className="trd-inline-actions">
              <button
                type="button"
                className="trade-mini-btn"
                data-testid="deploy-task-open-composer-btn"
                disabled={!deployAccount || busy}
                onClick={() => void deployScript("composer")}
              >
                <ExternalLink size={13} aria-hidden="true" />
                <span>{t("Open in Tasks Composer")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid="deploy-task-confirm-btn"
                disabled={!deployAccount || busy || core.mode !== "ready"}
                onClick={() => void deployScript("workflow")}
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
