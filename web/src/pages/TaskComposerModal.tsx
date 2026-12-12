import { useState, type FormEvent } from "react";
import { Dialog } from "../components/shared";
import { Plus, Trash2 } from "../icons";
import {
  defaultDefaultsForDomain,
  TASK_CRON_PRESETS,
  TASK_EVENT_TOPICS,
  type ApprovalPolicy,
  type EdgeCondition,
  type ExecMode,
  type GoalDomain,
  type MacroGuardAction,
  type MacroGuardConfig,
  type ScheduleKind,
  type SwarmChildSpec,
  type SwarmRequest,
  type TaskLibraries,
  type UniversalTask,
  type WorkflowGraph,
} from "../tasks";
import { useUI } from "../ui-preferences";
import type { EVMWallet } from "../evm-wallets";
import type {
  SolanaWallet,
  VenueAccountPublic,
  WalletBalanceResult,
  WalletCluster,
} from "../wallets";

export type ComposerMode = "single" | "workflow";

export type TaskComposerDraftSeed = {
  name?: string;
  goalDomain?: GoalDomain;
  goalObjective?: string;
  intervalSec?: number;
  scheduleKind?: ScheduleKind;
  cronExpr?: string;
  eventFilter?: string;
  walletHandle?: string;
  venue?: string;
  symbol?: string;
  scriptId?: string;
  strategyId?: string;
  execMode?: ExecMode;
  approvalPolicy?: ApprovalPolicy;
  macroBlackoutMin?: number;
  macroGuard?: MacroGuardConfig;
  dailyLossCapUsd?: number;
  workflowGraph?: WorkflowGraph;
};

type IntervalUnit = "sec" | "min" | "hr";

function splitInterval(totalSec?: number): {
  value: string;
  unit: IntervalUnit;
} {
  const s = Math.max(5, totalSec || 60);
  if (s >= 3600 && s % 3600 === 0)
    return { value: String(s / 3600), unit: "hr" };
  if (s >= 60 && s % 60 === 0) return { value: String(s / 60), unit: "min" };
  return { value: String(s), unit: "sec" };
}

function toIntervalSeconds(value: string, unit: IntervalUnit): number {
  const raw = Math.max(1, Number(value) || 1);
  if (unit === "hr") return Math.max(5, Math.round(raw * 3600));
  if (unit === "min") return Math.max(5, Math.round(raw * 60));
  return Math.max(5, Math.round(raw));
}

function normalizeEventTopic(raw?: string): string {
  const clean = (raw || "").trim();
  if (
    !clean ||
    clean === "news:catalyst" ||
    clean === "intel:event" ||
    clean === "intel:macro"
  ) {
    return "world.urgent";
  }
  if (clean === "candle:close") return "market.tick";
  return clean;
}

export function TaskComposerModal({
  initialMode = "single",
  initialTask = null,
  initialDraft = null,
  libraries,
  internalWallets = [],
  walletClusters = [],
  evmWallets = [],
  venueAccounts = [],
  walletBalances = {},
  onClose,
  onCreateTask,
  onUpdateTask,
  onCreateWorkflow,
}: {
  initialMode?: ComposerMode;
  initialTask?: UniversalTask | null;
  initialDraft?: TaskComposerDraftSeed | null;
  libraries: TaskLibraries | null;
  internalWallets?: SolanaWallet[];
  walletClusters?: WalletCluster[];
  evmWallets?: EVMWallet[];
  venueAccounts?: VenueAccountPublic[];
  walletBalances?: Record<string, WalletBalanceResult>;
  onClose: () => void;
  onCreateTask: (input: Partial<UniversalTask>) => Promise<void>;
  onUpdateTask?: (id: string, input: Partial<UniversalTask>) => Promise<void>;
  onCreateWorkflow: (input: SwarmRequest) => Promise<void>;
}) {
  const { t } = useUI();
  const isEdit = Boolean(initialTask);

  const initialGoalDomain: GoalDomain =
    initialTask?.goalDomain ?? initialDraft?.goalDomain ?? "mining";
  const initialDefaults = defaultDefaultsForDomain(initialGoalDomain);

  const initialInterval = splitInterval(
    initialTask?.scheduleSpec?.intervalSec ?? initialDraft?.intervalSec ?? 60,
  );
  const initialCron =
    initialTask?.scheduleSpec?.cronExpr ||
    initialDraft?.cronExpr ||
    "0 */4 * * *";
  const initialCronPreset = TASK_CRON_PRESETS.some(
    (p) => p.value === initialCron,
  )
    ? initialCron
    : "__custom__";

  const [composerMode, setComposerMode] = useState<ComposerMode>(
    isEdit ? "single" : initialMode,
  );
  const [name, setName] = useState(
    initialTask?.name ?? initialDraft?.name ?? "",
  );
  const [goalDomain, setGoalDomain] = useState<GoalDomain>(initialGoalDomain);
  const [goalObjective, setGoalObjective] = useState(
    initialTask?.goalObjective ?? initialDraft?.goalObjective ?? "",
  );
  const [scheduleKind, setScheduleKind] = useState<ScheduleKind>(
    initialTask?.scheduleKind ?? initialDraft?.scheduleKind ?? "interval",
  );
  const [intervalVal, setIntervalVal] = useState(initialInterval.value);
  const [intervalUnit, setIntervalUnit] = useState<IntervalUnit>(
    initialInterval.unit,
  );
  const [cronPreset, setCronPreset] = useState(initialCronPreset);
  const [cronExpr, setCronExpr] = useState(initialCron);
  const [eventFilter, setEventFilter] = useState(
    normalizeEventTopic(
      initialTask?.scheduleSpec?.eventFilter ?? initialDraft?.eventFilter,
    ),
  );
  const [execMode, setExecMode] = useState<ExecMode>(
    initialTask?.execMode ?? initialDraft?.execMode ?? "hybrid",
  );
  const [approvalPolicy, setApprovalPolicy] = useState<ApprovalPolicy>(
    initialTask?.approvalPolicy ?? initialDraft?.approvalPolicy ?? "semi_auto",
  );
  const [personaId, setPersonaId] = useState(
    initialTask?.attachments?.personaId ?? initialDefaults.personaId,
  );
  const [personaTouched, setPersonaTouched] = useState(Boolean(initialTask));
  const [skillIds, setSkillIds] = useState<string[]>(
    initialTask?.attachments?.skillIds ?? [],
  );
  const [strategyId, setStrategyId] = useState(
    initialTask?.attachments?.strategyId ??
      initialDraft?.strategyId ??
      (initialTask ? "" : initialDefaults.strategyId),
  );
  const [scriptId, setScriptId] = useState(
    initialTask?.attachments?.scriptId ?? initialDraft?.scriptId ?? "",
  );
  const [strategyTouched, setStrategyTouched] = useState(
    Boolean(initialTask || initialDraft?.strategyId),
  );
  const [walletHandle, setWalletHandle] = useState(
    initialTask?.executionBinding?.walletHandle ??
      initialDraft?.walletHandle ??
      "",
  );
  const [venue, setVenue] = useState(
    initialTask?.executionBinding?.venue ?? initialDraft?.venue ?? "",
  );
  const [symbol, setSymbol] = useState(
    initialTask?.executionBinding?.symbol ?? initialDraft?.symbol ?? "",
  );
  const [maxRuns, setMaxRuns] = useState(
    initialTask?.constraints?.maxRuns
      ? String(initialTask.constraints.maxRuns)
      : "",
  );
  const [maxSpendUsd, setMaxSpendUsd] = useState(
    initialTask?.constraints?.maxSpendUsd
      ? String(initialTask.constraints.maxSpendUsd)
      : "",
  );
  const [stopOnReversal, setStopOnReversal] = useState(
    initialTask?.constraints?.stopOnReversal ?? true,
  );
  const [macroBlackoutMin, setMacroBlackoutMin] = useState(
    initialTask?.constraints?.macroBlackoutMin
      ? String(initialTask.constraints.macroBlackoutMin)
      : initialDraft?.macroBlackoutMin
        ? String(initialDraft.macroBlackoutMin)
        : "",
  );
  const initMg =
    initialTask?.constraints?.macroGuard ?? initialDraft?.macroGuard;
  const [macroGuardEnabled, setMacroGuardEnabled] = useState(
    Boolean(
      initMg?.enabled ||
      (initialTask?.constraints?.macroBlackoutMin ?? 0) > 0 ||
      (initialDraft?.macroBlackoutMin ?? 0) > 0,
    ),
  );
  const [macroPreMin, setMacroPreMin] = useState(
    String(
      initMg?.preEventMin ??
        initialTask?.constraints?.macroBlackoutMin ??
        initialDraft?.macroBlackoutMin ??
        15,
    ),
  );
  const [macroPostMin, setMacroPostMin] = useState(
    String(initMg?.postEventMin ?? 15),
  );
  const [macroImpacts, setMacroImpacts] = useState<"high" | "high_medium">(
    initMg?.impacts?.includes("medium") ? "high_medium" : "high",
  );
  const [macroAction, setMacroAction] = useState<MacroGuardAction>(
    (initMg?.action as MacroGuardAction) || "pause",
  );
  const [macroRegimeTarget, setMacroRegimeTarget] = useState(
    initMg?.regimeTarget || "trend",
  );
  const [dailyLossCapUsd, setDailyLossCapUsd] = useState(
    initialTask?.constraints?.dailyLossCapUsd
      ? String(initialTask.constraints.dailyLossCapUsd)
      : initialDraft?.dailyLossCapUsd
        ? String(initialDraft.dailyLossCapUsd)
        : "",
  );
  const [activateNow, setActivateNow] = useState(false);

  const [children, setChildren] = useState<SwarmChildSpec[]>([
    {
      name: "Risk Breaker",
      goalDomain: "monitoring",
      execMode: "standalone",
      personaId: "risk_officer",
      condition: "on_signal",
      objective: "Pause downstream execution if drawdown limit is reached",
    },
  ]);

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  const hasAdvancedValues = Boolean(
    initialDraft?.venue ||
    initialDraft?.symbol ||
    initialDraft?.scriptId ||
    initialDraft?.macroBlackoutMin ||
    (initialTask &&
      (initialTask.executionBinding?.walletHandle ||
        initialTask.executionBinding?.venue ||
        initialTask.executionBinding?.symbol ||
        initialTask.attachments?.scriptId ||
        initialTask.constraints?.maxRuns ||
        initialTask.constraints?.maxSpendUsd ||
        (initialTask.attachments?.skillIds?.length ?? 0) > 0)),
  );

  const availableSkills = (libraries?.skills ?? []).filter(
    (sk) => sk.goalDomain === goalDomain || sk.goalDomain === "monitoring",
  );

  function eligibleWalletsFor(domain: GoalDomain): SolanaWallet[] {
    if (domain === "mining") {
      return internalWallets.filter((w) => w.role === "mining");
    }
    if (domain === "portfolio") {
      return internalWallets;
    }
    return internalWallets.filter(
      (w) => w.role === "trading" || w.role === "agent",
    );
  }

  function formatWalletOption(w: SolanaWallet): string {
    const bal = walletBalances[w.id];
    if (bal) {
      const sol = Number(bal.sol);
      const solStr = Number.isFinite(sol)
        ? `${sol.toFixed(2)} SOL`
        : `${bal.sol} SOL`;
      const usdStr =
        typeof bal.totalUsd === "number" && bal.totalUsd > 0
          ? ` · $${bal.totalUsd.toFixed(0)}`
          : "";
      return `${w.name} · ${solStr}${usdStr}`;
    }
    return `${w.name} (${w.role})`;
  }

  function handleGoalChange(nextGoal: GoalDomain) {
    setGoalDomain(nextGoal);
    const defaults = defaultDefaultsForDomain(nextGoal);
    if (!personaTouched) setPersonaId(defaults.personaId);
    if (!strategyTouched) setStrategyId(defaults.strategyId);
    if (
      walletHandle &&
      !walletHandle.startsWith("@cluster:") &&
      !walletHandle.startsWith("@evm:") &&
      !walletHandle.startsWith("@venue:")
    ) {
      const nextEligible = eligibleWalletsFor(nextGoal);
      const nextPool = nextEligible.length > 0 ? nextEligible : internalWallets;
      if (!nextPool.some((w) => w.handle === walletHandle)) {
        setWalletHandle("");
      }
    }
  }

  function toggleSkill(id: string) {
    setSkillIds((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id],
    );
  }

  function addChild() {
    if (children.length >= 6) return;
    setChildren((prev) => [
      ...prev,
      {
        name: `Step ${prev.length + 2}`,
        goalDomain: "notifications",
        execMode: "standalone",
        condition: "on_signal",
        objective: "",
      },
    ]);
  }

  function updateChild(index: number, patch: Partial<SwarmChildSpec>) {
    setChildren((prev) =>
      prev.map((item, i) => (i === index ? { ...item, ...patch } : item)),
    );
  }

  function removeChild(index: number) {
    setChildren((prev) => prev.filter((_, i) => i !== index));
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setError("");
    const trimmedName = name.trim();
    if (!trimmedName) {
      setError(t("Task name is required."));
      return;
    }

    const scheduleSpec =
      scheduleKind === "interval" || scheduleKind === "continuous"
        ? { intervalSec: toIntervalSeconds(intervalVal, intervalUnit) }
        : scheduleKind === "cron"
          ? {
              cronExpr:
                (cronPreset === "__custom__" ? cronExpr : cronPreset).trim() ||
                "0 */4 * * *",
            }
          : scheduleKind === "event"
            ? { eventFilter: eventFilter.trim() || "world.urgent" }
            : {};

    setSubmitting(true);
    try {
      const rawSym = symbol.trim();
      const normSym =
        venue.trim().toLowerCase() === "solana"
          ? rawSym
          : rawSym.includes(":")
            ? (() => {
                const [dex, coin] = rawSym.split(":", 2);
                return `${dex.toLowerCase()}:${(coin || "").toUpperCase()}`;
              })()
            : rawSym.toUpperCase();
      const executionBinding = {
        ...(walletHandle.trim() ? { walletHandle: walletHandle.trim() } : {}),
        ...(venue.trim() ? { venue: venue.trim() } : {}),
        ...(normSym ? { symbol: normSym } : {}),
      };
      const mgPre = Math.min(
        240,
        Math.max(0, Math.round(Number(macroPreMin) || 0)),
      );
      const mgPost = Math.min(
        240,
        Math.max(0, Math.round(Number(macroPostMin) || 0)),
      );
      const legacyBlackout = Math.min(
        240,
        Math.max(0, Math.round(Number(macroBlackoutMin) || 0)),
      );
      const supportsMacroGuard =
        goalDomain === "trading" || goalDomain === "news";
      const constraints = {
        ...(Number(maxRuns) > 0 ? { maxRuns: Number(maxRuns) } : {}),
        ...(Number(maxSpendUsd) > 0
          ? { maxSpendUsd: Number(maxSpendUsd) }
          : {}),
        ...(Number(dailyLossCapUsd) > 0
          ? { dailyLossCapUsd: Number(dailyLossCapUsd) }
          : {}),
        ...(supportsMacroGuard && macroGuardEnabled
          ? {
              macroBlackoutMin: mgPre > 0 ? mgPre : legacyBlackout || 15,
              macroGuard: {
                enabled: true,
                preEventMin: mgPre > 0 ? mgPre : 15,
                postEventMin: mgPost,
                impacts:
                  macroImpacts === "high_medium"
                    ? ["high", "medium"]
                    : ["high"],
                action: macroAction,
                ...(macroAction === "reduce_size"
                  ? { sizeMultiplier: 0.5 }
                  : {}),
                ...(macroAction === "switch_regime"
                  ? { regimeTarget: macroRegimeTarget }
                  : {}),
              },
            }
          : supportsMacroGuard && legacyBlackout > 0
            ? { macroBlackoutMin: legacyBlackout }
            : {}),
        stopOnReversal,
      };
      const attachments = {
        ...(personaId ? { personaId } : {}),
        ...(skillIds.length ? { skillIds } : {}),
        ...(strategyId.trim() ? { strategyId: strategyId.trim() } : {}),
        ...(scriptId.trim() ? { scriptId: scriptId.trim() } : {}),
      };

      if (isEdit && initialTask && onUpdateTask) {
        await onUpdateTask(initialTask.id, {
          name: trimmedName,
          goalDomain,
          goalObjective: goalObjective.trim(),
          scheduleKind,
          scheduleSpec,
          execMode,
          approvalPolicy,
          executionBinding,
          attachments,
          constraints,
          status: initialTask.status,
          parentTaskId: initialTask.parentTaskId,
          swarmGroupId: initialTask.swarmGroupId,
          templateId: initialTask.templateId,
        });
      } else if (composerMode === "workflow") {
        await onCreateWorkflow({
          name: trimmedName,
          goalDomain,
          goalObjective: goalObjective.trim(),
          scheduleKind,
          scheduleSpec,
          approvalPolicy,
          executionBinding,
          constraints,
          createdVia: "ui",
          children: children.filter((c) => c.name.trim()),
        });
      } else {
        await onCreateTask({
          name: trimmedName,
          goalDomain,
          goalObjective: goalObjective.trim(),
          scheduleKind,
          scheduleSpec,
          execMode,
          approvalPolicy,
          executionBinding,
          attachments,
          constraints,
          status: activateNow ? "active" : "draft",
          createdVia: "ui",
          ...(initialDraft?.workflowGraph?.nodes?.length
            ? { workflowGraph: initialDraft.workflowGraph }
            : {}),
        });
      }
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to save task"));
    } finally {
      setSubmitting(false);
    }
  }

  const eligibleWallets = eligibleWalletsFor(goalDomain);
  const walletList =
    eligibleWallets.length > 0 ? eligibleWallets : internalWallets;
  const promoteWalletPicker =
    goalDomain === "mining" ||
    goalDomain === "trading" ||
    goalDomain === "portfolio";

  const hasMultiBindings =
    walletList.length > 0 ||
    walletClusters.length > 0 ||
    evmWallets.length > 0 ||
    venueAccounts.length > 0;

  function renderWalletField(spanTwo = false) {
    return (
      <label className={`tsk-field${spanTwo ? " tsk-span-2" : ""}`}>
        <span>{t("Wallet")}</span>
        {hasMultiBindings ? (
          <select
            value={walletHandle}
            onChange={(e) => setWalletHandle(e.target.value)}
          >
            <option value="">{t("Default wallet")}</option>
            {walletList.length > 0 && (
              <optgroup label={t("Solana Wallets")}>
                {walletList.map((w) => (
                  <option key={w.id} value={w.handle}>
                    {formatWalletOption(w)}
                  </option>
                ))}
              </optgroup>
            )}
            {walletClusters.length > 0 && (
              <optgroup label={t("HD Clusters")}>
                {walletClusters.map((c) => (
                  <option key={c.id} value={`@cluster:${c.id}`}>
                    {`${c.name} (${c.walletIds.length} ${t("wallets")})`}
                  </option>
                ))}
              </optgroup>
            )}
            {evmWallets.length > 0 && (
              <optgroup label={t("EVM Wallets")}>
                {evmWallets
                  .filter((w) => !w.policy.frozen)
                  .map((w) => (
                    <option key={w.id} value={`@evm:${w.id}`}>
                      {`${w.name} (${w.role})`}
                    </option>
                  ))}
              </optgroup>
            )}
            {venueAccounts.length > 0 && (
              <optgroup label={t("API Wallets")}>
                {venueAccounts.map((v) => (
                  <option key={v.id} value={`@venue:${v.id}`}>
                    {`${v.name} (${v.venue})`}
                  </option>
                ))}
              </optgroup>
            )}
          </select>
        ) : (
          <input
            type="text"
            value={walletHandle}
            onChange={(e) => setWalletHandle(e.target.value)}
            placeholder={t("Default wallet")}
          />
        )}
      </label>
    );
  }

  const dialogTitle = isEdit
    ? t("Edit Task")
    : composerMode === "workflow"
      ? t("New Workflow")
      : t("New Task");

  return (
    <Dialog title={dialogTitle} onClose={onClose} wide className="tsk-modal">
      <form className="tsk-form" onSubmit={(e) => void handleSubmit(e)}>
        {!isEdit && (
          <div className="f-seg" role="group" aria-label={t("Task kind")}>
            <button
              type="button"
              aria-pressed={composerMode === "single"}
              onClick={() => setComposerMode("single")}
            >
              {t("Single Task")}
            </button>
            <button
              type="button"
              aria-pressed={composerMode === "workflow"}
              onClick={() => setComposerMode("workflow")}
            >
              {t("Workflow")}
            </button>
          </div>
        )}

        {!isEdit && (initialDraft?.workflowGraph?.nodes?.length ?? 0) > 0 && (
          <div className="f-pill f-mono" data-testid="composer-attached-dag">
            {`${t("Visual DAG attached")} · ${initialDraft!.workflowGraph!.nodes.length} ${t("nodes")}`}
          </div>
        )}

        <div className="tsk-form-grid">
          <label className="tsk-field tsk-span-2">
            <span>{t("Task name")}</span>
            <input
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={
                composerMode === "workflow"
                  ? "Macro News → Risk Guard"
                  : "WEN EV Contrarian Loop"
              }
              required
            />
          </label>

          <label className="tsk-field">
            <span>{t("Category")}</span>
            <select
              value={goalDomain}
              onChange={(e) => handleGoalChange(e.target.value as GoalDomain)}
            >
              <option value="mining">{t("Mining")}</option>
              <option value="trading">{t("Trading")}</option>
              <option value="news">{t("News")}</option>
              <option value="monitoring">{t("Monitoring")}</option>
              <option value="portfolio">{t("Portfolio")}</option>
              <option value="research">{t("Research")}</option>
              <option value="notifications">{t("Alerts")}</option>
              <option value="custom">{t("Custom")}</option>
            </select>
          </label>

          <label className="tsk-field">
            <span>{t("Mode")}</span>
            <select
              value={execMode}
              onChange={(e) => setExecMode(e.target.value as ExecMode)}
              disabled={composerMode === "workflow"}
            >
              <option value="standalone">{t("Rules (No AI)")}</option>
              <option value="hybrid">{t("Rules + AI")}</option>
              <option value="ai">{t("AI Agent")}</option>
            </select>
          </label>

          <label className="tsk-field tsk-span-2">
            <span>{t("Objective")}</span>
            <input
              type="text"
              value={goalObjective}
              onChange={(e) => setGoalObjective(e.target.value)}
              placeholder={t(
                "Describe what this task should monitor or execute",
              )}
            />
          </label>

          {promoteWalletPicker && renderWalletField(goalDomain === "mining")}

          {(goalDomain === "portfolio" || goalDomain === "trading") && (
            <label className="tsk-field">
              <span>{t("Action preset")}</span>
              <select
                value={strategyId === "auto-sweep" ? "auto-sweep" : ""}
                onChange={(e) => {
                  setStrategyTouched(true);
                  setStrategyId(e.target.value);
                }}
              >
                <option value="">
                  {goalDomain === "trading"
                    ? t("Trade / Solana triggers")
                    : t("Portfolio watchdog")}
                </option>
                <option value="auto-sweep">{t("Vault Auto-Sweep")}</option>
              </select>
            </label>
          )}

          {goalDomain === "mining" && (
            <div className="tsk-field tsk-span-2">
              <span>{t("Mining Trigger")}</span>
              <div
                className="f-seg"
                role="group"
                aria-label={t("Mining Trigger")}
              >
                {(
                  [
                    { label: "Every round", topic: "mining.round.opened" },
                    { label: "Round settled", topic: "mining.round.settled" },
                    { label: "Price move", topic: "market.tick" },
                    { label: "Watched wallet", topic: "wallet.watch.activity" },
                  ] as const
                ).map((preset) => {
                  const active =
                    scheduleKind === "event" && eventFilter === preset.topic;
                  return (
                    <button
                      key={preset.topic}
                      type="button"
                      aria-pressed={active}
                      onClick={() => {
                        setScheduleKind("event");
                        setEventFilter(preset.topic);
                      }}
                    >
                      {t(preset.label)}
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          <label className="tsk-field">
            <span>{t("Schedule")}</span>
            <select
              value={scheduleKind}
              onChange={(e) => setScheduleKind(e.target.value as ScheduleKind)}
            >
              <option value="interval">{t("Interval")}</option>
              <option value="continuous">{t("Continuous")}</option>
              <option value="cron">{t("Scheduled")}</option>
              <option value="event">{t("On Event")}</option>
              <option value="once">{t("Run once")}</option>
            </select>
          </label>

          {scheduleKind === "cron" ? (
            <label className="tsk-field">
              <span>{t("Frequency")}</span>
              <div className="tsk-dual-inputs">
                <select
                  aria-label={t("Schedule preset")}
                  value={cronPreset}
                  onChange={(e) => {
                    const next = e.target.value;
                    setCronPreset(next);
                    if (next !== "__custom__") setCronExpr(next);
                  }}
                >
                  {TASK_CRON_PRESETS.map((p) => (
                    <option key={p.value} value={p.value}>
                      {p.label}
                    </option>
                  ))}
                  <option value="__custom__">{t("Custom")}</option>
                </select>
                {cronPreset === "__custom__" && (
                  <input
                    type="text"
                    aria-label={t("Cron expression")}
                    value={cronExpr}
                    onChange={(e) => setCronExpr(e.target.value)}
                    placeholder="0 */4 * * *"
                  />
                )}
              </div>
            </label>
          ) : scheduleKind === "event" ? (
            <label className="tsk-field">
              <span>{t("Event topic")}</span>
              <select
                value={eventFilter}
                onChange={(e) => setEventFilter(e.target.value)}
              >
                {TASK_EVENT_TOPICS.map((topic) => (
                  <option key={topic.value} value={topic.value}>
                    {t(topic.label)}
                  </option>
                ))}
              </select>
            </label>
          ) : (
            <label className="tsk-field">
              <span>{t("Every")}</span>
              <div className="tsk-dual-inputs">
                <input
                  type="number"
                  min={1}
                  aria-label={t("Interval value")}
                  value={intervalVal}
                  onChange={(e) => setIntervalVal(e.target.value)}
                  disabled={scheduleKind === "once"}
                />
                <select
                  aria-label={t("Interval unit")}
                  value={intervalUnit}
                  onChange={(e) =>
                    setIntervalUnit(e.target.value as IntervalUnit)
                  }
                  disabled={scheduleKind === "once"}
                >
                  <option value="sec">{t("Seconds")}</option>
                  <option value="min">{t("Minutes")}</option>
                  <option value="hr">{t("Hours")}</option>
                </select>
              </div>
            </label>
          )}
        </div>

        <details className="tsk-disclosure" open={hasAdvancedValues}>
          <summary>{t("Execution & Limits")}</summary>
          <div className="tsk-disclosure-body">
            <div className="tsk-form-grid">
              <label className="tsk-field">
                <span>{t("Approval")}</span>
                <select
                  value={approvalPolicy}
                  onChange={(e) =>
                    setApprovalPolicy(e.target.value as ApprovalPolicy)
                  }
                >
                  <option value="manual">{t("Manual")}</option>
                  <option value="semi_auto">{t("Review first")}</option>
                  <option value="auto">{t("Automatic")}</option>
                </select>
              </label>

              <label className="tsk-field">
                <span>{t("Role")}</span>
                <select
                  value={personaId}
                  onChange={(e) => {
                    setPersonaTouched(true);
                    setPersonaId(e.target.value);
                  }}
                >
                  <option value="">{t("None")}</option>
                  {(libraries?.personas ?? []).map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              </label>

              {!promoteWalletPicker && renderWalletField(false)}

              <label className="tsk-field">
                <span>{t("Venue / Strategy")}</span>
                <div className="tsk-dual-inputs">
                  <input
                    type="text"
                    aria-label={t("Venue")}
                    value={venue}
                    onChange={(e) => setVenue(e.target.value)}
                    placeholder="hyperliquid / wen"
                  />
                  <input
                    type="text"
                    aria-label={t("Strategy")}
                    value={strategyId}
                    onChange={(e) => {
                      setStrategyTouched(true);
                      setStrategyId(e.target.value);
                    }}
                    placeholder="wide / ev"
                  />
                </div>
              </label>

              <label className="tsk-field">
                <span>{t("Symbol")}</span>
                <input
                  type="text"
                  value={symbol}
                  onChange={(e) => setSymbol(e.target.value)}
                  placeholder="BTC / SOL"
                />
              </label>

              <label className="tsk-field">
                <span>{t("Script ID")}</span>
                <input
                  type="text"
                  aria-label={t("Script ID")}
                  value={scriptId}
                  onChange={(e) => setScriptId(e.target.value)}
                  placeholder="ema-rsi-trend"
                />
              </label>

              <label className="tsk-field">
                <span>{t("Max runs / USD cap")}</span>
                <div className="tsk-dual-inputs">
                  <input
                    type="number"
                    min={0}
                    aria-label={t("Max runs")}
                    value={maxRuns}
                    onChange={(e) => setMaxRuns(e.target.value)}
                    placeholder="0 (∞)"
                  />
                  <input
                    type="number"
                    min={0}
                    aria-label={t("USD cap")}
                    value={maxSpendUsd}
                    onChange={(e) => setMaxSpendUsd(e.target.value)}
                    placeholder="USD"
                  />
                </div>
              </label>

              {(goalDomain === "trading" || goalDomain === "news") && (
                <>
                  <label className="tsk-field">
                    <span>{t("Daily loss cap ($)")}</span>
                    <input
                      type="number"
                      min={0}
                      step={25}
                      aria-label={t("Daily loss cap ($)")}
                      value={dailyLossCapUsd}
                      onChange={(e) => setDailyLossCapUsd(e.target.value)}
                      placeholder="0"
                    />
                  </label>
                  <div
                    className="tsk-macro-guard-box tsk-span-2"
                    data-testid="task-macro-guard-section"
                  >
                    <label className="tsk-check">
                      <input
                        type="checkbox"
                        data-testid="task-macro-guard-toggle"
                        checked={macroGuardEnabled}
                        onChange={(e) => {
                          setMacroGuardEnabled(e.target.checked);
                          if (e.target.checked && !macroBlackoutMin) {
                            setMacroBlackoutMin(macroPreMin || "15");
                          }
                        }}
                      />
                      <span>{t("Macro Calendar Auto-Guard")}</span>
                    </label>
                    {macroGuardEnabled && (
                      <div className="tsk-macro-guard-grid">
                        <label className="tsk-field">
                          <span>{t("Pre-event (min)")}</span>
                          <input
                            type="number"
                            min={0}
                            max={240}
                            data-testid="task-macro-pre-input"
                            value={macroPreMin}
                            onChange={(e) => {
                              setMacroPreMin(e.target.value);
                              setMacroBlackoutMin(e.target.value);
                            }}
                          />
                        </label>
                        <label className="tsk-field">
                          <span>{t("Post-event (min)")}</span>
                          <input
                            type="number"
                            min={0}
                            max={240}
                            data-testid="task-macro-post-input"
                            value={macroPostMin}
                            onChange={(e) => setMacroPostMin(e.target.value)}
                          />
                        </label>
                        <label className="tsk-field">
                          <span>{t("Impact")}</span>
                          <select
                            data-testid="task-macro-impact-select"
                            value={macroImpacts}
                            onChange={(e) =>
                              setMacroImpacts(
                                e.target.value as "high" | "high_medium",
                              )
                            }
                          >
                            <option value="high">{t("High only")}</option>
                            <option value="high_medium">
                              {t("High + Medium")}
                            </option>
                          </select>
                        </label>
                        <label className="tsk-field">
                          <span>{t("Action")}</span>
                          <select
                            data-testid="task-macro-action-select"
                            value={macroAction}
                            onChange={(e) =>
                              setMacroAction(e.target.value as MacroGuardAction)
                            }
                          >
                            <option value="pause">{t("Pause")}</option>
                            <option value="reduce_size">
                              {t("Halve size (0.5x)")}
                            </option>
                            <option value="switch_regime">
                              {t("Switch regime")}
                            </option>
                          </select>
                        </label>
                        {macroAction === "switch_regime" && (
                          <label className="tsk-field">
                            <span>{t("Target regime")}</span>
                            <select
                              value={macroRegimeTarget}
                              onChange={(e) =>
                                setMacroRegimeTarget(e.target.value)
                              }
                            >
                              <option value="trend">{t("Trend")}</option>
                              <option value="defensive">
                                {t("Defensive")}
                              </option>
                            </select>
                          </label>
                        )}
                      </div>
                    )}
                  </div>
                </>
              )}
            </div>

            {availableSkills.length > 0 && composerMode === "single" && (
              <div className="tsk-skills-wrap">
                <span className="tsk-field-label">{t("Skills")}</span>
                <div className="f-chip-group">
                  {availableSkills.map((sk) => {
                    const selected = skillIds.includes(sk.id);
                    return (
                      <button
                        key={sk.id}
                        type="button"
                        aria-pressed={selected}
                        className={`tsk-chip ${selected ? "is-selected" : ""}`}
                        onClick={() => toggleSkill(sk.id)}
                      >
                        {sk.name}
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            <label className="tsk-check">
              <input
                type="checkbox"
                checked={stopOnReversal}
                onChange={(e) => setStopOnReversal(e.target.checked)}
              />
              <span>{t("Stop automatically on trend reversal")}</span>
            </label>
          </div>
        </details>

        {composerMode === "workflow" && !isEdit && (
          <div className="tsk-wf-builder">
            <div className="tsk-wf-builder-head">
              <span className="tsk-field-label">
                {t("Downstream steps")} ({children.length})
              </span>
              <button type="button" className="tsk-chip" onClick={addChild}>
                <Plus size={12} aria-hidden="true" />
                {t("Add step")}
              </button>
            </div>
            {children.map((child, idx) => (
              <div key={idx} className="tsk-wf-child-row">
                <input
                  type="text"
                  aria-label={t("Step name")}
                  value={child.name}
                  onChange={(e) => updateChild(idx, { name: e.target.value })}
                  placeholder={t("Step name")}
                />
                <select
                  aria-label={t("Step category")}
                  value={child.goalDomain ?? "monitoring"}
                  onChange={(e) =>
                    updateChild(idx, {
                      goalDomain: e.target.value as GoalDomain,
                    })
                  }
                >
                  <option value="monitoring">{t("Monitoring")}</option>
                  <option value="mining">{t("Mining")}</option>
                  <option value="trading">{t("Trading")}</option>
                  <option value="notifications">{t("Alerts")}</option>
                  <option value="research">{t("Research")}</option>
                </select>
                <select
                  aria-label={t("Step condition")}
                  value={child.condition ?? "on_signal"}
                  onChange={(e) =>
                    updateChild(idx, {
                      condition: e.target.value as EdgeCondition,
                    })
                  }
                >
                  <option value="on_signal">{t("When signal fires")}</option>
                  <option value="on_success">{t("On success")}</option>
                  <option value="on_threshold">{t("On threshold")}</option>
                  <option value="on_failure">{t("On failure")}</option>
                  <option value="always">{t("Always")}</option>
                </select>
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={t("Remove step")}
                  disabled={children.length <= 1}
                  onClick={() => removeChild(idx)}
                >
                  <Trash2 size={13} aria-hidden="true" />
                </button>
              </div>
            ))}
          </div>
        )}

        {!isEdit && composerMode === "single" && (
          <label className="tsk-check">
            <input
              type="checkbox"
              checked={activateNow}
              onChange={(e) => setActivateNow(e.target.checked)}
            />
            <span>{t("Activate immediately")}</span>
          </label>
        )}

        {error && (
          <div className="tsk-error" role="alert">
            {error}
          </div>
        )}

        <div className="tsk-modal-foot">
          <button type="button" className="wt-btn-soft" onClick={onClose}>
            {t("Cancel")}
          </button>
          <button
            type="submit"
            className="wt-btn-rose-sm"
            disabled={submitting}
          >
            {submitting
              ? t("Saving…")
              : isEdit
                ? t("Save changes")
                : composerMode === "workflow"
                  ? t("Create Workflow")
                  : activateNow
                    ? t("Create & Activate")
                    : t("Save Draft")}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
