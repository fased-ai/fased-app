import { useAIConnection } from "../../ai-connection";
import { pickRoute, type Pin } from "../../ai-routes";
import { useEffect, useState, type FormEvent } from "react";
import { useCore } from "../../core";
import {
  getTradeAccounts,
  selectedTradeAccount,
  type TradeAccountOption,
} from "../../trade-engine";
import {
  defaultDefaultsForDomain,
  TASK_CRON_PRESETS,
  type ApprovalPolicy,
  type ExecMode,
  type GoalDomain,
  type MacroGuardAction,
  type TaskComposerDraftSeed,
  type ScheduleKind,
  type TaskWorkflowChildSpec,
  type TaskWorkflowRequest,
  type TaskLibraries,
  type UniversalTask,
} from "../../tasks";
import { useUI } from "../../ui-preferences";
import type { EVMWallet } from "../../evm-wallets";
import type {
  SolanaWallet,
  VenueAccountPublic,
  WalletBalanceResult,
  WalletCluster,
} from "../../wallets";

export type ComposerMode = "single" | "workflow";

export type IntervalUnit = "sec" | "min" | "hr";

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

export type TaskComposerProps = {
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
  onCreateWorkflow: (input: TaskWorkflowRequest) => Promise<void>;
};
export function useTaskComposer({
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
}: TaskComposerProps) {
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
  const [waitFirstInterval, setWaitFirstInterval] = useState(
    initialTask?.scheduleSpec?.waitFirstInterval ?? false,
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
  const { view: aiView } = useAIConnection();
  const [aiPin, setAIPin] = useState<Pin | undefined>(
    initialTask
      ? {
          connectionRef: initialTask.attachments?.aiProvider || "",
          model: initialTask.attachments?.aiModel || "",
        }
      : undefined,
  );
  const preference = pickRoute(aiView?.roles, "fast");
  const route =
    aiPin ??
    (preference && "model" in preference
      ? preference
      : { connectionRef: "", model: "" });
  const [execMode, setExecMode] = useState<ExecMode>(
    initialTask?.execMode ?? initialDraft?.execMode ?? "hybrid",
  );
  const [approvalPolicy, setApprovalPolicy] = useState<ApprovalPolicy>(
    initialTask?.approvalPolicy ?? initialDraft?.approvalPolicy ?? "semi_auto",
  );
  const [personaId, setPersonaId] = useState(
    initialTask
      ? (initialTask.attachments?.personaId ?? "")
      : initialDefaults.personaId,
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
  const core = useCore();
  const [tradeAccounts, setTradeAccounts] = useState<TradeAccountOption[]>([]);
  const [walletHandle, setWalletHandle] = useState(
    (initialGoalDomain === "trading" &&
      initialTask?.executionBinding?.accountId) ||
      initialTask?.executionBinding?.walletHandle ||
      initialDraft?.walletHandle ||
      "",
  );
  const [venue, setVenue] = useState(
    initialTask?.executionBinding?.venue ?? initialDraft?.venue ?? "",
  );
  // Strategy templates use accountId. The original composer uses @venue: handles.
  // Show both forms and save a reviewed venue as its canonical account ID.
  const tradeTicket =
    goalDomain === "trading" &&
    Boolean(
      venue.trim() ||
      initialTask?.executionBinding?.accountId ||
      walletHandle.startsWith("@venue:") ||
      walletHandle.startsWith("venue:") ||
      walletHandle.startsWith("plugin:"),
    );
  const tradeId = walletHandle.startsWith("@venue:")
    ? walletHandle.slice(1)
    : walletHandle || "paper";
  const unavailable =
    tradeTicket &&
    tradeId !== "paper" &&
    !selectedTradeAccount(tradeAccounts, tradeId, venue);
  useEffect(() => {
    if (!tradeTicket || core.mode !== "ready") return;
    let active = true;
    void getTradeAccounts(core).then(({ accounts: options }) => {
      if (active) setTradeAccounts(options);
    });
    return () => {
      active = false;
    };
  }, [tradeTicket, core.mode, core.request]);
  const [symbol, setSymbol] = useState(
    initialTask?.executionBinding?.symbol ?? initialDraft?.symbol ?? "",
  );
  const [expiresAt, setExpiresAt] = useState(
    initialTask?.constraints?.expiresAt ?? 0,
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

  const [children, setChildren] = useState<TaskWorkflowChildSpec[]>([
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
      nextGoal !== "trading" &&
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

  function updateChild(index: number, patch: Partial<TaskWorkflowChildSpec>) {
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
        ? {
            intervalSec: toIntervalSeconds(intervalVal, intervalUnit),
            ...(goalDomain === "research" &&
            scheduleKind === "interval" &&
            waitFirstInterval
              ? { waitFirstInterval: true }
              : {}),
          }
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
      let cluster: string | undefined;
      if (tradeTicket && tradeId !== "paper") {
        const { accounts: options } = await getTradeAccounts(core);
        setTradeAccounts(options);
        const selected = selectedTradeAccount(options, tradeId, venue);
        const reviewed = selectedTradeAccount(tradeAccounts, tradeId, venue);
        if (!reviewed || !selected || reviewed.cluster !== selected.cluster) {
          setError(t("Account unavailable. Select an account again."));
          return;
        }
        if (tradeId.startsWith("venue:")) cluster = selected.cluster;
      }
      const executionBinding = {
        ...(cluster ? { cluster } : {}),
        ...(tradeTicket && (tradeId.startsWith("venue:") || tradeId === "paper")
          ? { accountId: tradeId }
          : walletHandle.trim()
            ? { walletHandle: walletHandle.trim() }
            : {}),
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
        ...(expiresAt > 0 ? { expiresAt } : {}),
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
        ...(goalDomain !== "mining" &&
        execMode !== "standalone" &&
        route.connectionRef
          ? { aiProvider: route.connectionRef, aiModel: route.model }
          : {}),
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

  return {
    t,
    isEdit,
    tradeTicket,
    tradeId,
    unavailable,
    hasAdvancedValues,
    availableSkills,
    formatWalletOption,
    handleGoalChange,
    toggleSkill,
    addChild,
    updateChild,
    removeChild,
    handleSubmit,
    walletList,
    promoteWalletPicker,
    hasMultiBindings,
    initialDraft,
    libraries,
    walletClusters,
    evmWallets,
    venueAccounts,
    onClose,
    composerMode,
    setComposerMode,
    name,
    setName,
    goalDomain,
    goalObjective,
    setGoalObjective,
    scheduleKind,
    setScheduleKind,
    intervalVal,
    setIntervalVal,
    waitFirstInterval,
    setWaitFirstInterval,
    intervalUnit,
    setIntervalUnit,
    cronPreset,
    setCronPreset,
    cronExpr,
    setCronExpr,
    eventFilter,
    setEventFilter,
    execMode,
    route,
    setAIPin,
    setExecMode,
    approvalPolicy,
    setApprovalPolicy,
    personaId,
    setPersonaId,
    setPersonaTouched,
    skillIds,
    strategyId,
    setStrategyId,
    scriptId,
    setScriptId,
    setStrategyTouched,
    tradeAccounts,
    walletHandle,
    setWalletHandle,
    venue,
    setVenue,
    symbol,
    setSymbol,
    expiresAt,
    setExpiresAt,
    maxRuns,
    setMaxRuns,
    maxSpendUsd,
    setMaxSpendUsd,
    stopOnReversal,
    setStopOnReversal,
    macroBlackoutMin,
    setMacroBlackoutMin,
    macroGuardEnabled,
    setMacroGuardEnabled,
    macroPreMin,
    setMacroPreMin,
    macroPostMin,
    setMacroPostMin,
    macroImpacts,
    setMacroImpacts,
    macroAction,
    setMacroAction,
    macroRegimeTarget,
    setMacroRegimeTarget,
    dailyLossCapUsd,
    setDailyLossCapUsd,
    activateNow,
    setActivateNow,
    children,
    submitting,
    error,
  };
}
export type ComposerForm = ReturnType<typeof useTaskComposer>;
