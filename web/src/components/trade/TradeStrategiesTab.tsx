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
  Pause,
  Play,
  Plus,
  Search,
  Shield,
  ShieldCheck,
  Trash2,
  Upload,
  Zap,
} from "../../icons";
import { Dialog } from "../shared";
import {
  buildEquityPolyline,
  deleteLabScript,
  formatScriptCategory,
  formatSignedPct,
  getLabRun,
  listLabRuns,
  listLabScripts,
  normalizeHistogramHeights,
  runLabBacktest,
  runLabValidation,
  saveLabScript,
  slugifyScriptId,
  type BacktestResult,
  type LabScript,
  type ValidationRunRecord,
  type ValidationRunSummary,
} from "../../quantlab-desk";
import { venueDisplayName } from "../../market-data";
import { TRIGGER_DRAFT_KEY, type TriggerDraftSeed } from "../../automation";
import {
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
import { HubRegistryBar } from "./HubRegistryControls";
import {
  buildStrategyWorkflowGraph,
  STRATEGY_WORKFLOW_TEMPLATES,
  TRADE_WORKFLOW_SEED_KEY,
} from "./strategy-workflow-templates";
import {
  buildStrategyTaskDraft,
  exportScriptToHub,
  exportTaskToHub,
  installHubPackage,
  isIndicatorScript,
  isStrategyHubPackage,
  listHubPackages,
  listHubSources,
  parseScriptBundle,
  serializeScriptBundle,
  type HubPackage,
  type HubSource,
} from "../../hub-library";

const SCRIPT_CATEGORIES = [
  "trend",
  "mean_reversion",
  "breakout",
  "volatility",
  "indicator",
] as const;

const STRATEGY_VENUES = ["hyperliquid", "solana"] as const;

const DEFAULT_SCRIPT_SOURCE =
  'const ef = ema(close, 8);\nconst es = ema(close, 21);\nplot("EF", ef, "accent", "overlay");\nstrategy({ long: crossover(ef, es), exitLong: crossunder(ef, es), stopLossPct: 2.0 });';

export function TradeStrategiesTab({
  defaultVenue,
  defaultSymbol,
  defaultInterval,
  onScriptsChanged,
  onPlotOnChart,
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

  const [backtest, setBacktest] = useState<BacktestResult | null>(null);
  const [validationRun, setValidationRun] =
    useState<ValidationRunRecord | null>(null);
  const [recentRuns, setRecentRuns] = useState<ValidationRunSummary[]>([]);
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
      const [scRes, runsRes, hubRes, srcRes, taskRes] = await Promise.all([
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
      ]);
      const list = scRes.scripts ?? [];
      setScripts(list);
      onScriptsChangedRef.current?.(list);
      setRecentRuns(runsRes.runs ?? []);
      setHubPackages(hubRes.packages ?? []);
      setHubSources(srcRes.sources ?? []);
      setTradingTasks(taskRes ?? []);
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
        scriptId?: string;
        scriptName?: string;
        lowerPrice?: number;
        upperPrice?: number;
        levels?: number;
      },
    ) => {
      if (coreRef.current.mode !== "ready") return;
      const tpl =
        STRATEGY_WORKFLOW_TEMPLATES.find((t) => t.id === templateId) ??
        STRATEGY_WORKFLOW_TEMPLATES[0];
      const useVenue = opts?.venue || venue || "hyperliquid";
      const useSymbol = (opts?.symbol || symbol || "BTC").toUpperCase();
      setBusy(true);
      setError("");
      setNotice("");
      try {
        const created = await createUniversalTask(coreRef.current, {
          name: opts?.scriptName
            ? `${opts.scriptName} · ${useSymbol}`
            : `${useSymbol} ${tpl.name}`,
          goalDomain: "trading",
          goalObjective: tpl.description,
          scheduleKind: tpl.scheduleKind,
          scheduleSpec:
            tpl.scheduleKind === "interval"
              ? { intervalSec: tpl.intervalSec }
              : { eventFilter: "world.urgent" },
          execMode: tpl.execMode,
          approvalPolicy: "semi_auto",
          executionBinding: { venue: useVenue, symbol: useSymbol },
          attachments: opts?.scriptId
            ? { scriptId: opts.scriptId, strategyId: opts.scriptId }
            : undefined,
          constraints: tpl.macroBlackoutMin
            ? { macroBlackoutMin: tpl.macroBlackoutMin, stopOnReversal: true }
            : { stopOnReversal: true },
          status: "draft",
          createdVia: "ui",
        });
        const graph = buildStrategyWorkflowGraph(tpl.id, {
          venue: useVenue,
          symbol: useSymbol,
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

  // Pick up Copilot "Grid workflow" handoff if present.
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
        void deployWorkflowTemplate(parsed.templateId, parsed);
      }
    } catch {
      /* ignore malformed seed */
    }
  }, [core.mode, deployWorkflowTemplate]);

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
  ) => {
    await saveTaskGraph(core, taskId, graph);
    await loadLab();
  };

  const handleRunWorkflowNow = async (task: UniversalTask) => {
    setBusy(true);
    try {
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

  const workflowOrderSummary = useMemo(() => {
    if (!workflowLatestRun?.resultJson) return null;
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
  }, [workflowLatestRun?.resultJson]);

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

  async function onRunBacktest() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const report = await runLabBacktest(core, {
        source: scriptSourceInput,
        config: {
          venue,
          symbol,
          interval,
          limit: 120,
          initialCapital: 10000,
          feeBps: 5,
          slippageBps: 5,
        },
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
    try {
      const rec = await runLabValidation(core, {
        scriptId: selectedScriptId || slugifyScriptId(scriptIdInput),
        source: scriptSourceInput,
        config: {
          venue,
          symbol,
          interval,
          limit: 120,
          initialCapital: 10000,
          feeBps: 5,
          slippageBps: 5,
        },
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

  async function onOpenRun(id: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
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

  async function onInstallHub(pkgId: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    setInstalledTaskNotice("");
    try {
      const pkg = await installHubPackage(core, pkgId);
      await loadLab();
      if (pkg.kind === "task_flow") {
        setInstalledTaskNotice(pkg.deployedSummary || pkg.name);
        setNotice(`${t("Installed")}: ${pkg.name}`);
      } else {
        setRailMode("library");
        setSelectedScriptId(pkg.id);
        setScriptIdInput(pkg.id);
        setScriptNameInput(pkg.name);
        setScriptCatInput(pkg.category || "trend");
        setScriptSourceInput(pkg.payload);
        setNotice(`${t("Installed")}: ${pkg.name}`);
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to install package"),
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
    if (!file) return;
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

  function handleCreateTrigger() {
    const activeScript =
      selectedScriptId || scriptIdInput.trim() || "ema-rsi-trend";
    const seed: TriggerDraftSeed = {
      kind: "fasedscript",
      name: `${scriptNameInput || activeScript} (${symbol})`.slice(0, 64),
      venue,
      symbol,
      interval,
      scriptId: activeScript,
    };
    try {
      sessionStorage.setItem(TRIGGER_DRAFT_KEY, JSON.stringify(seed));
    } catch {}
    onOpenTasksTrigger();
  }

  function handleAutomateInTasks() {
    const activeScript =
      selectedScriptId || slugifyScriptId(scriptIdInput || scriptNameInput);
    const seed = buildStrategyTaskDraft({
      scriptId: activeScript,
      scriptName: scriptNameInput,
      venue,
      symbol,
      interval,
    });
    try {
      sessionStorage.setItem("fased.task.draft.v1", JSON.stringify(seed));
    } catch {}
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
    await deployWorkflowTemplate("wf-fasedscript-live", {
      venue,
      symbol,
      scriptId: activeScript || "ema-rsi-trend",
      scriptName: scriptNameInput.trim() || activeScript || "FasedScript",
    });
  }

  const equityPolyline = buildEquityPolyline(backtest?.equity ?? [], 360, 84);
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
            </div>
            <div className="trd-scroll-list">
              {STRATEGY_WORKFLOW_TEMPLATES.map((tpl) => (
                <div key={tpl.id} className="trd-list-row">
                  <strong className="trd-row-title">{t(tpl.name)}</strong>
                  <div className="subtle">{tpl.description}</div>
                  <div className="trd-row-meta">
                    <span className="trade-source-pill">{tpl.execMode}</span>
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
                      {activeWorkflowTask.executionBinding?.accountId ||
                        activeWorkflowTask.executionBinding?.walletHandle ||
                        t("Paper")}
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
                      disabled={busy || activeWorkflowTask.status === "killed"}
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
                      <span className="trade-source-pill">
                        <ShieldCheck size={11} aria-hidden="true" />
                        {pkg.kind === "task_flow"
                          ? t("Workflow")
                          : pkg.trustTier === "builtin"
                            ? t("Built-in")
                            : pkg.verified4Gate
                              ? t("4-Gate · Signed")
                              : t("Self-signed")}
                      </span>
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

            <label className="wt-field trd-code-field">
              <span>{t("Source code")}</span>
              <textarea
                aria-label={t("Source code")}
                className="trd-code-editor"
                value={scriptSourceInput}
                onChange={(e) => {
                  userEditedScriptRef.current = true;
                  setScriptSourceInput(e.target.value);
                }}
              />
            </label>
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
            </div>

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
                className="trade-mini-btn"
                onClick={handleCreateTrigger}
              >
                <Zap size={13} aria-hidden="true" />
                <span>{t("Create trigger")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid="strat-deploy-workflow-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void handleDeployScriptWorkflow()}
              >
                <Zap size={13} aria-hidden="true" />
                <span>{t("Deploy as Task")}</span>
              </button>
              <button
                type="button"
                className="trade-mini-btn"
                data-testid="strat-automate-task-btn"
                onClick={handleAutomateInTasks}
              >
                <ExternalLink size={13} aria-hidden="true" />
                <span>{t("Automate in Tasks")}</span>
              </button>
            </div>

            {backtest && (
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
                {equityPolyline && (
                  <div className="trd-chart-frame">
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
              </div>
            )}

            {validationRun && (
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
                      <span
                        className={`mono ${validationRun.report.gate1.passed ? "wt-pos" : "wt-neg"}`}
                      >
                        {`${validationRun.report.gate1.passingCells}/${validationRun.report.gate1.testedCells}`}
                      </span>
                    </div>
                    <div className="trd-plateau-grid">
                      {validationRun.report.gate1.cells
                        .slice(0, 12)
                        .map((cell, i) => (
                          <span
                            key={i}
                            className={`trd-plateau-cell mono ${cell.passed ? "is-pass" : "is-fail"}`}
                          >
                            {cell.sharpe.toFixed(1)}
                          </span>
                        ))}
                    </div>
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
    </div>
  );
}
