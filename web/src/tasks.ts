import type { AgentV2CoreClient } from "./agents-v2";

export type GoalDomain =
  | "mining"
  | "trading"
  | "news"
  | "notifications"
  | "portfolio"
  | "research"
  | "monitoring"
  | "custom";

export type ScheduleKind =
  "continuous" | "interval" | "cron" | "once" | "event";

export type ExecMode = "standalone" | "ai" | "hybrid";
export type ApprovalPolicy = "manual" | "semi_auto" | "auto";
export type TaskStatus =
  "draft" | "active" | "paused" | "completed" | "stopped" | "killed" | "error";
export type EdgeCondition =
  | "on_success"
  | "on_signal"
  | "on_threshold"
  | "on_failure"
  | "on_false"
  | "always";

export type ScheduleSpec = {
  waitFirstInterval?: boolean;
  intervalSec?: number;
  cronExpr?: string;
  runAt?: number;
  eventFilter?: string;
  roundPhase?: string;
};

export type ExecutionBinding = {
  walletHandle?: string;
  venue?: string;
  symbol?: string;
  accountId?: string;
  broker?: string;
  cluster?: string;
  notificationChannels?: string[];
};

export type TaskAttachments = {
  personaId?: string;
  skillIds?: string[];
  strategyId?: string;
  miningMode?: "fixed" | "saved";
  miningWeightsBps?: number[];
  miningVersion?: number;
  scriptId?: string;
  aiProvider?: string;
  aiModel?: string;
  hybridCadenceSec?: number;
  promptTemplate?: string;
};

export type MacroGuardAction = "pause" | "reduce_size" | "switch_regime";

export type MacroGuardConfig = {
  enabled?: boolean;
  preEventMin?: number;
  postEventMin?: number;
  impacts?: string[];
  action?: MacroGuardAction | string;
  sizeMultiplier?: number;
  regimeTarget?: string;
};

export type TaskConstraints = {
  maxRuns?: number;
  expiresAt?: number;
  maxSpendUsd?: number;
  maxSpendLamports?: number;
  miningMaxRounds?: number;
  miningBudgetLamports?: number;
  miningGroupLamports?: number;
  miningFeeLimitLamports?: number;
  miningRentLimitLamports?: number;
  dailyLossCapUsd?: number;
  stopOnReversal?: boolean;
  cooldownSec?: number;
  macroBlackoutMin?: number;
  macroGuard?: MacroGuardConfig;
};

export type WorkflowNodeKind =
  | "trigger"
  | "data"
  | "condition"
  | "ai_governor"
  | "action"
  | "notify"
  | "reflect";

export type WorkflowNode = {
  id: string;
  kind: WorkflowNodeKind;
  subtype?: string;
  label: string;
  x: number;
  y: number;
  config?: Record<string, unknown>;
};

export type WorkflowEdge = {
  id: string;
  source: string;
  target: string;
  condition: EdgeCondition;
  sourcePort?: "out" | "true" | "false" | string;
  label?: string;
  payloadMap?: Record<string, string>;
};

export type WorkflowViewport = {
  x: number;
  y: number;
  zoom: number;
};

export type WorkflowGraph = {
  version: number;
  nodes: WorkflowNode[];
  edges: WorkflowEdge[];
  viewport: WorkflowViewport;
};

export type NodeTrace = {
  nodeId: string;
  kind: WorkflowNodeKind;
  subtype?: string;
  label: string;
  status: "completed" | "skipped" | "failed" | string;
  summary?: string;
  durationMs: number;
};

export type WorkflowRejection = {
  code: string;
  nodeId?: string;
  nodeLabel?: string;
  reason: string;
};

export type ReflectionPolicy = {
  enabled: boolean;
  cadenceRuns?: number;
  minRunsForEval?: number;
  autoPromote?: boolean;
  maxDrawdownPct?: number;
  validationMode?: "quantlab_4gate" | "wen_oos_replay" | "heuristic" | string;
};

export type TaskRevision = {
  id: string;
  taskId: string;
  version: number;
  status:
    "proposed" | "active" | "rejected" | "rolled_back" | "superseded" | string;
  proposedBy: string;
  summary: string;
  diffJson?: string;
  snapshotJson?: string;
  validationKind?: string;
  validationPassed: boolean;
  validationSummary?: string;
  validationReportJson?: string;
  createdAt: number;
  promotedAt?: number;
  rolledBackAt?: number;
};

export type TaskReflection = {
  id: string;
  taskId: string;
  revisionVersion: number;
  runsEvaluated: number;
  winRatePct: number;
  netPnlMicroUsd: number;
  avgSlippageBps: number;
  diagnosis: string;
  recommendation: string;
  proposedRevisionId?: string;
  autoPromoted?: boolean;
  rolledBack?: boolean;
  createdAt: number;
};

export type TaskLesson = {
  id: string;
  taskId: string;
  category: string;
  severity: "info" | "warn" | "critical" | string;
  lesson: string;
  sourceRunId?: string;
  revisionVersion: number;
  createdAt: number;
};

export type ReflectionEvalResponse = {
  task: UniversalTask;
  reflection: TaskReflection;
  revision?: TaskRevision;
  rolledBack?: boolean;
  lessons?: TaskLesson[];
};

export type UniversalTask = {
  financialReview?: boolean;
  id: string;
  name: string;
  goalDomain: GoalDomain;
  goalObjective: string;
  scheduleKind: ScheduleKind;
  scheduleSpec: ScheduleSpec;
  execMode: ExecMode;
  approvalPolicy: ApprovalPolicy;
  executionBinding: ExecutionBinding;
  attachments: TaskAttachments;
  constraints: TaskConstraints;
  workflowGraph?: WorkflowGraph;
  reflectionPolicy?: ReflectionPolicy;
  activeRevision?: number;
  status: TaskStatus;
  tainted?: boolean;
  parentTaskId?: string;
  swarmGroupId?: string;
  miningRounds?: number;
  miningProgress?: {
    firstRound: number;
    lastRound: number;
    confirmedLamports: number;
    pendingLamports: number;
    remainingLamports: number;
    expiredLamports: number;
    availableLamports: number;
    pendingRound?: number;
    failedRound?: number;
    skippedRounds: number;
    state: string;
    reason?: string;
  };
  templateId?: string;
  createdVia: string;
  policyHash: string;
  lastRunAt?: number;
  nextRunAt?: number;
  lastHybridAt?: number;
  runCount: number;
  errorCount: number;
  lastError?: string;
  createdAt: number;
  updatedAt: number;
};

export type TaskEdge = {
  id: string;
  parentTaskId: string;
  childTaskId: string;
  condition: EdgeCondition;
  payloadMapJson?: string;
  createdAt: number;
};

export type TaskRun = {
  id: string;
  taskId: string;
  parentRunId?: string;
  triggerSource: string;
  execMode: ExecMode;
  status: string;
  tainted?: boolean;
  startedAt: number;
  finishedAt: number;
  durationMs: number;
  tokensIn?: number;
  tokensOut?: number;
  costMicroUsd?: number;
  pnlMicroUsd?: number;
  satEarnedAtoms?: number;
  outcomeKind?: string;
  slippageBps?: number;
  revisionVersion?: number;
  signalEmitted?: boolean;
  thresholdHit?: boolean;
  actionTaken?: string;
  decisionSummary?: string;
  resultJson?: string;
  error?: string;
};

export type TaskLog = {
  id: number;
  taskId: string;
  runId?: string;
  seq: number;
  timestamp: number;
  level: string;
  stage: string;
  message: string;
  metaJson?: string;
};

export type TaskPersona = {
  id: string;
  name: string;
  role: string;
  goalDomains: GoalDomain[];
  systemPrompt: string;
  riskProfile: string;
  builtIn: boolean;
  createdAt: number;
};

export type TaskSkill = {
  id: string;
  name: string;
  goalDomain: GoalDomain;
  instructions: string;
  allowedTools: string[];
  source: string;
  sha256: string;
  builtIn: boolean;
  createdAt: number;
};

export type TaskTemplate = {
  id: string;
  name: string;
  description: string;
  goalDomain: GoalDomain;
  execMode: ExecMode;
  defaultTask: UniversalTask;
  builtIn: boolean;
  createdAt: number;
};

export type TaskLibraries = {
  personas: TaskPersona[];
  skills: TaskSkill[];
  templates: TaskTemplate[];
};

export type TaskDetail = {
  task: UniversalTask;
  edges: TaskEdge[];
  runs: TaskRun[];
  logs: TaskLog[];
  revisions?: TaskRevision[];
  reflections?: TaskReflection[];
  lessons?: TaskLesson[];
};

export type TaskWorkflowChildSpec = {
  name: string;
  templateId?: string;
  goalDomain?: GoalDomain;
  execMode?: ExecMode;
  personaId?: string;
  skillIds?: string[];
  objective?: string;
  condition?: EdgeCondition;
  dependsOn?: number[];
};

export type TaskWorkflowRequest = {
  name: string;
  goalDomain: GoalDomain;
  goalObjective: string;
  scheduleKind?: ScheduleKind;
  scheduleSpec?: ScheduleSpec;
  approvalPolicy?: ApprovalPolicy;
  executionBinding?: ExecutionBinding;
  constraints?: TaskConstraints;
  createdVia?: string;
  children: TaskWorkflowChildSpec[];
};

export type TaskWorkflowResponse = {
  swarmGroupId: string;
  rootTask: UniversalTask;
  children: UniversalTask[];
  edges: TaskEdge[];
};

export const TASK_GOAL_FILTERS: Array<{ id: "" | GoalDomain; label: string }> =
  [
    { id: "", label: "All" },
    { id: "mining", label: "Mining" },
    { id: "trading", label: "Trading" },
    { id: "news", label: "News" },
    { id: "monitoring", label: "Monitoring" },
    { id: "portfolio", label: "Portfolio" },
    { id: "research", label: "Research" },
    { id: "notifications", label: "Alerts" },
    { id: "custom", label: "Custom" },
  ];

export const TASK_EVENT_TOPICS: Array<{ value: string; label: string }> = [
  { value: "world.urgent", label: "Breaking news" },
  { value: "news.fast", label: "Fast-lane news" },
  { value: "prediction.odds_shift", label: "Prediction odds shift" },
  { value: "market.tick", label: "Market update" },
  { value: "mining.round.opened", label: "Mining round" },
  { value: "mining.round.settled", label: "Mining round settled" },
  { value: "wallet.watch.activity", label: "Watched wallet activity" },
  { value: "world.prediction", label: "Prediction odds" },
];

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

const TASK_DRAFT_KEY = "fased.task.draft.v1";

// This is a single-use composer suggestion. It never activates a task.
export function consumeTaskDraft(): TaskComposerDraftSeed | null {
  try {
    const raw = sessionStorage.getItem(TASK_DRAFT_KEY);
    if (raw === null) return null;
    sessionStorage.removeItem(TASK_DRAFT_KEY);
    const draft = JSON.parse(raw);
    return draft && typeof draft === "object" && !Array.isArray(draft)
      ? draft
      : null;
  } catch {
    return null;
  }
}

// Only open the composer after confirming that this draft replaced any older one.
export function handoffTaskDraftToTasks(
  draft: TaskComposerDraftSeed,
  open?: () => void,
): boolean {
  try {
    const raw = JSON.stringify(draft);
    sessionStorage.setItem(TASK_DRAFT_KEY, raw);
    if (sessionStorage.getItem(TASK_DRAFT_KEY) !== raw) return false;
  } catch {
    return false;
  }
  if (open) open();
  else if (typeof window !== "undefined") window.location.hash = "#tasks";
  return true;
}

export const TASK_CRON_PRESETS: Array<{ value: string; label: string }> = [
  { value: "0 1 * * *", label: "Daily at 01:00" },
  { value: "0 8 * * 1-5", label: "Weekdays at 08:00" },
  { value: "0 */4 * * *", label: "Every 4 hours" },
  { value: "*/15 * * * *", label: "Every 15 minutes" },
  { value: "0 9 * * 1", label: "Weekly Mon 09:00" },
];

const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

export function formatCronHuman(expr: string): string {
  const parts = expr.trim().split(/\s+/);
  if (parts.length !== 5) return expr.trim() || "Schedule";
  const [min, hour, dom, mon, dow] = parts;
  if (
    min.startsWith("*/") &&
    hour === "*" &&
    dom === "*" &&
    mon === "*" &&
    dow === "*"
  ) {
    return `Every ${min.slice(2)}m`;
  }
  if (
    /^\d+$/.test(min) &&
    hour.startsWith("*/") &&
    dom === "*" &&
    mon === "*" &&
    dow === "*"
  ) {
    return `Every ${hour.slice(2)}h`;
  }
  if (/^\d+$/.test(min) && /^\d+$/.test(hour) && dom === "*" && mon === "*") {
    const hh = hour.padStart(2, "0");
    const mm = min.padStart(2, "0");
    if (dow === "*") return `Daily at ${hh}:${mm}`;
    if (dow === "1-5") return `Weekdays at ${hh}:${mm}`;
    if (/^[0-6]$/.test(dow)) {
      return `Weekly ${WEEKDAYS[Number(dow)]} ${hh}:${mm}`;
    }
  }
  return expr.trim();
}

export function formatEventTopicLabel(topic?: string): string {
  const clean = (topic || "").trim();
  const match = TASK_EVENT_TOPICS.find((item) => item.value === clean);
  if (match) return match.label;
  if (
    clean === "news:catalyst" ||
    clean === "intel:event" ||
    clean === "intel:macro"
  ) {
    return "Breaking news";
  }
  if (clean === "candle:close") return "Market update";
  return clean || "Event";
}

export function formatTaskSchedule(
  task: Pick<UniversalTask, "scheduleKind" | "scheduleSpec">,
): string {
  switch (task.scheduleKind) {
    case "continuous":
      return task.scheduleSpec?.intervalSec
        ? `Live · ${task.scheduleSpec.intervalSec}s`
        : "Live";
    case "interval": {
      const s = task.scheduleSpec?.intervalSec || 60;
      const interval =
        s >= 3600 && s % 3600 === 0
          ? `${s / 3600}h`
          : s >= 60 && s % 60 === 0
            ? `${s / 60}m`
            : `${s}s`;
      return (
        `Every ${interval}` +
        (task.scheduleSpec?.waitFirstInterval
          ? ` · First run after ${interval}`
          : "")
      );
    }
    case "cron":
      return formatCronHuman(task.scheduleSpec?.cronExpr || "");
    case "event":
      return formatEventTopicLabel(task.scheduleSpec?.eventFilter);
    case "once":
      return "Run once";
    default:
      return task.scheduleKind;
  }
}

export function taskStatusLabel(status: TaskStatus | string): string {
  switch (status) {
    case "active":
      return "Active";
    case "paused":
      return "Paused";
    case "draft":
      return "Draft";
    case "completed":
      return "Completed";
    case "stopped":
    case "killed":
      return "Stopped";
    case "error":
      return "Error";
    default:
      return status;
  }
}

export function taskDomainLabel(domain: GoalDomain | string): string {
  switch (domain) {
    case "mining":
      return "Mining";
    case "trading":
      return "Trading";
    case "news":
      return "News";
    case "notifications":
      return "Alerts";
    case "portfolio":
      return "Portfolio";
    case "research":
      return "Research";
    case "monitoring":
      return "Monitoring";
    case "custom":
      return "Custom";
    default:
      return domain;
  }
}

export function taskExecModeLabel(mode: ExecMode | string): string {
  switch (mode) {
    case "standalone":
      return "Rules";
    case "hybrid":
      return "Rules + AI";
    case "ai":
      return "AI Agent";
    default:
      return mode;
  }
}

export function taskApprovalLabel(policy: ApprovalPolicy | string): string {
  switch (policy) {
    case "manual":
      return "Manual";
    case "semi_auto":
      return "Review first";
    case "auto":
      return "Automatic";
    default:
      return policy;
  }
}

export function taskEdgeConditionLabel(cond: EdgeCondition | string): string {
  switch (cond) {
    case "on_signal":
      return "When signal fires";
    case "on_success":
      return "On success";
    case "on_threshold":
      return "On threshold";
    case "on_failure":
      return "On failure";
    case "on_false":
      return "On false (else)";
    case "always":
      return "Always";
    default:
      return cond;
  }
}

export function defaultDefaultsForDomain(domain: GoalDomain): {
  personaId: string;
  strategyId: string;
} {
  switch (domain) {
    case "mining":
      return { personaId: "miner", strategyId: "wide" };
    case "trading":
      return { personaId: "trader", strategyId: "trend" };
    case "news":
      return { personaId: "analyst", strategyId: "" };
    case "portfolio":
      return { personaId: "portfolio_manager", strategyId: "" };
    case "monitoring":
      return { personaId: "risk_officer", strategyId: "" };
    case "research":
      return { personaId: "analyst", strategyId: "" };
    default:
      return { personaId: "", strategyId: "" };
  }
}

export function statusPillTone(
  status: TaskStatus | string,
): "is-ok" | "is-warn" | "is-danger" | "" {
  if (status === "active" || status === "completed") return "is-ok";
  if (status === "paused" || status === "draft") return "is-warn";
  if (status === "killed" || status === "error" || status === "stopped")
    return "is-danger";
  return "";
}

export function needsStepUpToActivate(
  task: Pick<
    UniversalTask,
    | "approvalPolicy"
    | "executionBinding"
    | "tainted"
    | "workflowGraph"
    | "financialReview"
  >,
): boolean {
  return Boolean(
    task.financialReview ||
    task.tainted ||
    task.workflowGraph?.nodes.some(researchNode) ||
    (task.approvalPolicy === "auto" &&
      (task.executionBinding?.accountId ||
        task.executionBinding?.walletHandle ||
        task.executionBinding?.venue)),
  );
}

export type TaskPermission = Pick<
  UniversalTask,
  "id" | "name" | "status" | "approvalPolicy"
> & {
  expiresAt?: number;
  startUntil?: number;
  nextRunAt?: number;
  effectiveUntil?: number;
  limit?: "task" | "sharing" | "start";
  blockedBy?: string;
  routes?: {
    connectionRef: string;
    model: string;
    inherited: boolean;
    account?: string;
    researchNode: boolean;
    interactive: boolean;
    scheduled: boolean;
    research: boolean;
    shared: boolean;
    until?: number;
  }[];
};

const reasons: Record<string, string> = {
  "sharing expiry": "Sharing ends before run",
  "task expiry": "Task ends before run",
  sharing: "Sharing required",
  model: "Model unavailable",
  task: "Limit reached",
  grant: "Review required",
};
export function taskAccessStatus(job: TaskPermission) {
  if (job.blockedBy) return reasons[job.blockedBy] ?? "Review required";
  return job.startUntil ? "One start approved" : job.status;
}

export function taskAccessSummary(
  job: TaskPermission,
  t: (text: string) => string = (text) => text,
) {
  const until = job.effectiveUntil ?? job.startUntil ?? job.expiresAt;
  const source =
    job.limit === "sharing"
      ? "Sharing ends"
      : job.limit === "start"
        ? "Start by"
        : "Task ends";
  const state =
    job.status === "active" && !job.blockedBy
      ? "Active"
      : taskAccessStatus(job);
  return until
    ? [t(state), t(source), new Date(until * 1000).toLocaleString()].join(" · ")
    : t(state);
}

export function taskPermissions(core: AgentV2CoreClient) {
  return core.request<TaskPermission[]>("tasks?view=permissions", "GET");
}

export function affectedTasks(
  jobs: TaskPermission[],
  pin: { connectionRef: string; model: string; purpose: string },
) {
  if (pin.purpose !== "governor") return [];
  return jobs.filter(
    (j) =>
      (j.status === "active" || (j.startUntil ?? 0) > Date.now() / 1000) &&
      j.routes?.some(
        (r) => r.connectionRef === pin.connectionRef && r.model === pin.model,
      ),
  );
}

export async function listUniversalTasks(
  core: AgentV2CoreClient,
  filter: { goal?: string; status?: string; q?: string; limit?: number } = {},
  signal?: AbortSignal,
): Promise<UniversalTask[]> {
  const params = new URLSearchParams();
  if (filter.goal) params.set("goal", filter.goal);
  if (filter.status) params.set("status", filter.status);
  if (filter.q) params.set("q", filter.q);
  if (filter.limit) params.set("limit", String(filter.limit));
  const suffix = params.toString() ? `?${params.toString()}` : "";
  const res = await core.request<{ tasks: UniversalTask[] }>(
    `tasks${suffix}`,
    "GET",
    undefined,
    signal,
  );
  return res.tasks ?? [];
}

export async function getTaskDetail(
  core: AgentV2CoreClient,
  id: string,
): Promise<TaskDetail> {
  return core.request<TaskDetail>(`tasks/${encodeURIComponent(id)}`);
}

export async function listTaskLibraries(
  core: AgentV2CoreClient,
): Promise<TaskLibraries> {
  return core.request<TaskLibraries>("tasks/libraries");
}

export async function listAllTaskEdges(
  core: AgentV2CoreClient,
): Promise<TaskEdge[]> {
  const res = await core.request<{ edges: TaskEdge[] }>("tasks/edges");
  return res.edges ?? [];
}

export type MiningTaskGroup = {
  requestId: string;
  name: string;
  strategyId: string;
  version?: number;
  weightsBps: number[];
  scheduleKind: ScheduleKind;
  intervalSec?: number;
  totalLamports: number;
  maxRounds: number;
  budgetLamports: number;
  feeLimitLamports?: number;
  rentLimitLamports?: number;
  members: {
    walletId: string;
    publicKey: string;
    policyHash: string;
    lamports: number;
  }[];
};

export async function createMiningTaskGroup(
  core: AgentV2CoreClient,
  input: MiningTaskGroup,
  stepUpToken?: string,
) {
  const result = await core.request<{ tasks: UniversalTask[] }>(
    "tasks/mining-group",
    "POST",
    input,
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
  if (
    result.tasks?.length !== input.members.length ||
    result.tasks.some(
      (t, i) =>
        t.swarmGroupId !== "mine_" + input.requestId ||
        t.executionBinding.walletHandle !==
          "@wallet:" + input.members[i].walletId ||
        t.constraints.maxSpendLamports !== input.members[i].lamports ||
        t.constraints.miningGroupLamports !== input.totalLamports ||
        t.constraints.miningMaxRounds !== input.maxRounds ||
        t.constraints.miningBudgetLamports !== input.budgetLamports ||
        (input.feeLimitLamports !== undefined &&
          t.constraints.miningFeeLimitLamports !== input.feeLimitLamports) ||
        (input.rentLimitLamports !== undefined &&
          t.constraints.miningRentLimitLamports !== input.rentLimitLamports),
    )
  )
    throw Error("Check the saved wallet tasks before retrying.");
  return result.tasks;
}

export async function createUniversalTask(
  core: AgentV2CoreClient,
  input: Partial<UniversalTask>,
  stepUpToken?: string,
): Promise<UniversalTask> {
  const res = await core.request<{ task: UniversalTask }>(
    "tasks",
    "POST",
    input,
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
  return res.task;
}

export async function updateUniversalTask(
  core: AgentV2CoreClient,
  id: string,
  input: Partial<UniversalTask>,
  stepUpToken?: string,
): Promise<UniversalTask> {
  const res = await core.request<{ task: UniversalTask }>(
    `tasks/${encodeURIComponent(id)}`,
    "PATCH",
    input,
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
  return res.task;
}

export async function instantiateTaskTemplate(
  core: AgentV2CoreClient,
  templateId: string,
  overrides: Partial<UniversalTask> = {},
  stepUpToken?: string,
): Promise<UniversalTask> {
  const res = await core.request<{ task: UniversalTask }>(
    "tasks/from-template",
    "POST",
    { templateId, overrides },
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
  return res.task;
}

export async function createTaskWorkflow(
  core: AgentV2CoreClient,
  req: TaskWorkflowRequest,
): Promise<TaskWorkflowResponse> {
  return core.request<TaskWorkflowResponse>("tasks/workflow", "POST", req);
}

export type ConfirmationMode = "standard" | "strict";
export async function taskConfirmation(core: AgentV2CoreClient) {
  const { mode } = await core.request<{ mode: ConfirmationMode }>(
    "tasks/confirmation",
    "GET",
  );
  return mode === "standard" ? "standard" : "strict";
}

// Only a direct owner click calls this. A review response never starts a job.
export async function quickStartTask(
  core: AgentV2CoreClient,
  id: string,
  policy?: string,
  onReview?: (strict: boolean) => void,
) {
  if (!policy) return false;
  const r = await core.request<{
    review?: boolean;
    strict?: boolean;
    task?: UniversalTask;
  }>(
    "tasks/" + encodeURIComponent(id) + "/activate?quick=1",
    "POST",
    {},
    undefined,
    { "If-Match": JSON.stringify(policy) },
  );
  if (r.review) {
    onReview?.(r.strict !== false);
    return false;
  }
  if (r.task?.id !== id || r.task.status !== "active")
    throw Error("Check Task status");
  return true;
}

export async function activateUniversalTask(
  core: AgentV2CoreClient,
  id: string,
  stepUpToken?: string,
  reviewedPolicy?: string,
): Promise<UniversalTask> {
  const res = await core.request<{ task: UniversalTask }>(
    `tasks/${encodeURIComponent(id)}/activate`,
    "POST",
    {},
    undefined,
    {
      ...(reviewedPolicy ? { "If-Match": JSON.stringify(reviewedPolicy) } : {}),
      ...(stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : {}),
    },
  );
  return res.task;
}

export async function pauseUniversalTask(
  core: AgentV2CoreClient,
  id: string,
  reason = "",
): Promise<UniversalTask> {
  const res = await core.request<{ task: UniversalTask }>(
    `tasks/${encodeURIComponent(id)}/pause`,
    "POST",
    reason ? { reason } : {},
  );
  return res.task;
}

export async function stopUniversalTask(
  core: AgentV2CoreClient,
  id: string,
): Promise<UniversalTask> {
  const res = await core.request<{ task: UniversalTask }>(
    `tasks/${encodeURIComponent(id)}/stop`,
    "POST",
    {},
  );
  return res.task;
}

export async function deleteUniversalTask(
  core: AgentV2CoreClient,
  id: string,
): Promise<void> {
  await core.request(`tasks/${encodeURIComponent(id)}`, "DELETE");
}

export function isHubDraft(task: UniversalTask) {
  return task.createdVia === "hub" || task.createdVia === "hub_fork";
}
// A preview has no review ID and must never enter the Paper action path.
export type HubSignalPreview = {
  mode: "signal_preview";
  signal: "hold" | "long" | "short" | "exit" | "exit_long" | "exit_short";
  bars: number;
  scriptId: string;
  symbol: string;
  interval: string;
};

export function signalPreviewScript(task: UniversalTask) {
  const nodes = task.workflowGraph?.nodes;
  if (
    task.createdVia !== "hub" ||
    task.status !== "draft" ||
    task.execMode !== "standalone" ||
    !["hyperliquid", "lighter"].includes(task.executionBinding?.venue ?? "") ||
    nodes?.length !== 5 ||
    nodes[1].subtype !== "market_candle" ||
    nodes[2].subtype !== "fasedscript" ||
    nodes[3].subtype !== "trade_order" ||
    nodes[3].config?.orderType !== "alo" ||
    !["reflect_4gate", "telegram"].includes(nodes[4].subtype ?? "")
  )
    return "";
  const id = nodes[2].config?.scriptId;
  return typeof id === "string" ? id : "";
}

export async function previewHubSignal(
  core: AgentV2CoreClient,
  task: UniversalTask,
) {
  const id = signalPreviewScript(task);
  if (!id || !task.policyHash) throw new Error("Signal preview unavailable");
  const result = await core.request<HubSignalPreview>(
    `tasks/${encodeURIComponent(task.id)}/signal-preview`,
    "POST",
    { policyHash: task.policyHash },
  );
  if (
    result?.mode !== "signal_preview" ||
    "reviewId" in result ||
    result.scriptId !== id ||
    result.symbol !== task.executionBinding.symbol ||
    result.interval !== task.workflowGraph?.nodes[1].config?.interval ||
    !Number.isInteger(result.bars) ||
    result.bars < 1 ||
    result.bars > 200 ||
    !["hold", "long", "short", "exit", "exit_long", "exit_short"].includes(
      result.signal,
    )
  )
    throw new Error("Signal preview unavailable");
  return result;
}

export type PaperReview = {
  reviewId: string;
  revision: number;
  policyHash: string;
  bars: number;
  summary: string;
  asOf: number;
  evidence: {
    venue: string;
    symbol: string;
    interval: string;
    first: number;
    last: number;
  };
};
export function replayDraft(core: AgentV2CoreClient, task: UniversalTask) {
  return core.request<PaperReview>(
    `tasks/${encodeURIComponent(task.id)}/replay`,
    "POST",
    { policyHash: task.policyHash },
  );
}
export function runReviewedPaper(
  core: AgentV2CoreClient,
  id: string,
  reviewId: string,
) {
  return core.request<{ run: TaskRun }>(
    `tasks/${encodeURIComponent(id)}/paper`,
    "POST",
    { reviewId },
  );
}

export async function runUniversalTaskNow(
  core: AgentV2CoreClient,
  id: string,
): Promise<TaskRun> {
  const res = await core.request<{ run: TaskRun }>(
    `tasks/${encodeURIComponent(id)}/run`,
    "POST",
    {},
  );
  return res.run;
}

export async function addTaskEdge(
  core: AgentV2CoreClient,
  parentTaskId: string,
  childTaskId: string,
  condition: EdgeCondition,
): Promise<TaskEdge> {
  const res = await core.request<{ edge: TaskEdge }>(
    `tasks/${encodeURIComponent(parentTaskId)}/edges`,
    "POST",
    { childTaskId, condition },
  );
  return res.edge;
}

export async function deleteTaskEdge(
  core: AgentV2CoreClient,
  taskId: string,
  edgeId: string,
): Promise<void> {
  await core.request(
    `tasks/${encodeURIComponent(taskId)}/edges/${encodeURIComponent(edgeId)}`,
    "DELETE",
  );
}

export async function killAllUniversalTasks(
  core: AgentV2CoreClient,
  reason = "Emergency stop from Tasks",
): Promise<string[]> {
  const res = await core.request<{ killedIds: string[] }>(
    "tasks/kill-all",
    "POST",
    { reason },
  );
  return res.killedIds ?? [];
}

export async function requestTaskStepUpToken(
  core: AgentV2CoreClient,
  password: string,
  targetId: string,
  bindingDigest?: string,
): Promise<string> {
  const res = await core.request<{ stepUpToken: string }>(
    "auth/step-up",
    "POST",
    { password, action: "task-activate", walletId: targetId, bindingDigest },
  );
  return res.stepUpToken;
}

export const researchLabels = {
  analysis: "AI analysis",
  classification: "AI classification",
  generation: "AI generation",
} as const;
export function manualExample(graph?: Pick<WorkflowGraph, "nodes">) {
  return (
    graph?.nodes.some((n) => n.kind === "data" && n.subtype === "sample") ??
    false
  );
}

export function researchNode(n: Pick<WorkflowNode, "kind" | "subtype">) {
  return (
    n.kind === "ai_governor" && Object.hasOwn(researchLabels, n.subtype ?? "")
  );
}

export const NODE_PALETTE_TEMPLATES: ReadonlyArray<{
  kind: WorkflowNodeKind;
  subtype: string;
  label: string;
  category: string;
}> = [
  {
    kind: "trigger",
    subtype: "interval",
    label: "Interval Trigger",
    category: "Triggers",
  },
  {
    kind: "trigger",
    subtype: "event",
    label: "Event Bus Trigger",
    category: "Triggers",
  },
  {
    kind: "trigger",
    subtype: "webhook",
    label: "TradingView Webhook",
    category: "Triggers",
  },
  {
    kind: "trigger",
    subtype: "news_event",
    label: "News Event Trigger",
    category: "Triggers",
  },
  {
    kind: "trigger",
    subtype: "prediction_shift",
    label: "Prediction Shift",
    category: "Triggers",
  },
  {
    kind: "data",
    subtype: "market_candle",
    label: "Market Candles",
    category: "Data",
  },
  {
    kind: "data",
    subtype: "world_intel",
    label: "WorldIntel Feed",
    category: "Data",
  },
  {
    kind: "data",
    subtype: "story_cluster",
    label: "Story Cluster",
    category: "Data",
  },
  {
    kind: "data",
    subtype: "prediction_book",
    label: "Prediction Book",
    category: "Data",
  },
  {
    kind: "data",
    subtype: "portfolio_exposure",
    label: "Portfolio Exposure",
    category: "Data",
  },
  {
    kind: "data",
    subtype: "wen_round",
    label: "WEN Round Feed",
    category: "Data",
  },
  {
    kind: "data",
    subtype: "orderflow_composite",
    label: "Cross-Exchange Composite",
    category: "Data",
  },
  {
    kind: "data",
    subtype: "liquidation_feed",
    label: "Liquidation Feed",
    category: "Data",
  },
  {
    kind: "data",
    subtype: "tpo_profile",
    label: "TPO Profile",
    category: "Data",
  },
  {
    kind: "condition",
    subtype: "threshold",
    label: "Signal Filter",
    category: "Logic",
  },
  {
    kind: "condition",
    subtype: "fasedscript",
    label: "FasedScript Signal",
    category: "Logic",
  },
  {
    kind: "condition",
    subtype: "dip_filter",
    label: "Dip Filter",
    category: "Logic",
  },
  {
    kind: "condition",
    subtype: "news_gate",
    label: "News Gate",
    category: "Logic",
  },
  {
    kind: "condition",
    subtype: "priced_in_guard",
    label: "Priced-In Guard",
    category: "Logic",
  },
  {
    kind: "condition",
    subtype: "orderflow_confirm",
    label: "Orderflow Confirm",
    category: "Logic",
  },
  {
    kind: "ai_governor",
    subtype: "llm_eval",
    label: "AI Governor",
    category: "AI",
  },
  {
    kind: "ai_governor",
    subtype: "news_thesis",
    label: "News Thesis AI",
    category: "AI",
  },
  ...Object.entries(researchLabels).map(([subtype, label]) => ({
    kind: "ai_governor" as const,
    subtype,
    label,
    category: "AI",
  })),
  {
    kind: "action",
    subtype: "trade_order",
    label: "Trade Order",
    category: "Actions",
  },
  {
    kind: "action",
    subtype: "grid_ladder",
    label: "Grid Ladder",
    category: "Actions",
  },
  {
    kind: "action",
    subtype: "dca_buy",
    label: "DCA Accumulate",
    category: "Actions",
  },
  {
    kind: "action",
    subtype: "twap_order",
    label: "TWAP Slice",
    category: "Actions",
  },
  {
    kind: "action",
    subtype: "wen_mine",
    label: "WEN Mining",
    category: "Actions",
  },
  {
    kind: "action",
    subtype: "risk_action",
    label: "Risk Circuit Breaker",
    category: "Actions",
  },
  {
    kind: "action",
    subtype: "polymarket_order",
    label: "Polymarket Order",
    category: "Actions",
  },
  {
    kind: "notify",
    subtype: "notify_alert",
    label: "Dispatch Alert",
    category: "Outputs",
  },
  {
    kind: "reflect",
    subtype: "reflect_4gate",
    label: "Self-Learn & Validate",
    category: "Learning",
  },
  {
    kind: "reflect",
    subtype: "news_outcome_eval",
    label: "News Outcome Eval",
    category: "Learning",
  },
];

export function nodeKindLabel(kind: WorkflowNodeKind): string {
  switch (kind) {
    case "trigger":
      return "Trigger";
    case "data":
      return "Data";
    case "condition":
      return "Condition";
    case "ai_governor":
      return "AI Governor";
    case "action":
      return "Action";
    case "notify":
      return "Notify";
    case "reflect":
      return "Reflect";
  }
}

export function computeBezierPath(
  x1: number,
  y1: number,
  x2: number,
  y2: number,
): string {
  const dx = Math.max(56, Math.abs(x2 - x1) * 0.45);
  return `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`;
}

export function hasCycleInWorkflowGraph(
  nodes: WorkflowNode[],
  edges: WorkflowEdge[],
): boolean {
  const inDeg = new Map<string, number>();
  const adj = new Map<string, string[]>();
  for (const n of nodes) {
    inDeg.set(n.id, 0);
    adj.set(n.id, []);
  }
  for (const e of edges) {
    if (!inDeg.has(e.source) || !inDeg.has(e.target)) continue;
    adj.get(e.source)!.push(e.target);
    inDeg.set(e.target, (inDeg.get(e.target) ?? 0) + 1);
  }
  const q: string[] = [];
  for (const [id, deg] of inDeg.entries()) {
    if (deg === 0) q.push(id);
  }
  let visited = 0;
  while (q.length > 0) {
    const cur = q.shift()!;
    visited++;
    for (const nxt of adj.get(cur) ?? []) {
      const nextDeg = (inDeg.get(nxt) ?? 0) - 1;
      inDeg.set(nxt, nextDeg);
      if (nextDeg === 0) q.push(nxt);
    }
  }
  return visited !== nodes.length;
}

export function autoLayoutWorkflowGraph(graph: WorkflowGraph): WorkflowGraph {
  const inDeg = new Map<string, number>();
  const adj = new Map<string, string[]>();
  for (const n of graph.nodes) {
    inDeg.set(n.id, 0);
    adj.set(n.id, []);
  }
  for (const e of graph.edges) {
    if (!inDeg.has(e.source) || !inDeg.has(e.target)) continue;
    adj.get(e.source)!.push(e.target);
    inDeg.set(e.target, (inDeg.get(e.target) ?? 0) + 1);
  }
  const depthMap = new Map<string, number>();
  const queue: string[] = [];
  for (const n of graph.nodes) {
    if ((inDeg.get(n.id) ?? 0) === 0) {
      depthMap.set(n.id, 0);
      queue.push(n.id);
    }
  }
  while (queue.length > 0) {
    const cur = queue.shift()!;
    const d = depthMap.get(cur) ?? 0;
    for (const nxt of adj.get(cur) ?? []) {
      const prev = depthMap.get(nxt) ?? -1;
      if (d + 1 > prev) depthMap.set(nxt, d + 1);
      const nextDeg = (inDeg.get(nxt) ?? 0) - 1;
      inDeg.set(nxt, nextDeg);
      if (nextDeg <= 0) queue.push(nxt);
    }
  }
  const cols = new Map<number, WorkflowNode[]>();
  for (const n of graph.nodes) {
    const col = depthMap.get(n.id) ?? 0;
    const list = cols.get(col) ?? [];
    list.push(n);
    cols.set(col, list);
  }
  const positioned = graph.nodes.map((n) => {
    const col = depthMap.get(n.id) ?? 0;
    const list = cols.get(col) ?? [n];
    const row = Math.max(
      0,
      list.findIndex((item) => item.id === n.id),
    );
    return {
      ...n,
      x: 40 + col * 320,
      y: 48 + row * 124,
    };
  });
  return {
    ...graph,
    nodes: positioned,
    viewport: { x: 0, y: 0, zoom: 1 },
  };
}

export function parseNodeTraces(resultJson?: string): NodeTrace[] {
  if (!resultJson) return [];
  try {
    const parsed = JSON.parse(resultJson) as { nodeTraces?: NodeTrace[] };
    if (Array.isArray(parsed?.nodeTraces)) {
      return parsed.nodeTraces;
    }
  } catch {}
  return [];
}

export function parseRunRejection(
  resultJson?: string,
): WorkflowRejection | null {
  if (!resultJson) return null;
  try {
    const parsed = JSON.parse(resultJson) as {
      rejection?: WorkflowRejection | null;
    };
    if (
      parsed?.rejection &&
      (parsed.rejection.code || parsed.rejection.reason)
    ) {
      return parsed.rejection;
    }
  } catch {}
  return null;
}

export async function saveTaskGraph(
  core: AgentV2CoreClient,
  taskId: string,
  graph: WorkflowGraph,
  policyHash?: string,
): Promise<{ task: UniversalTask; graph: WorkflowGraph }> {
  return core.request<{ task: UniversalTask; graph: WorkflowGraph }>(
    `tasks/${encodeURIComponent(taskId)}/graph`,
    "PUT",
    { graph, policyHash },
  );
}

export async function reflectTaskNow(
  core: AgentV2CoreClient,
  taskId: string,
): Promise<ReflectionEvalResponse> {
  return core.request<ReflectionEvalResponse>(
    `tasks/${encodeURIComponent(taskId)}/reflect`,
    "POST",
    {},
  );
}

export async function approveTaskRevision(
  core: AgentV2CoreClient,
  taskId: string,
  revId: string,
  stepUpToken?: string,
): Promise<{ task: UniversalTask; revision: TaskRevision }> {
  return core.request<{ task: UniversalTask; revision: TaskRevision }>(
    `tasks/${encodeURIComponent(taskId)}/revisions/${encodeURIComponent(revId)}/approve`,
    "POST",
    {},
    undefined,
    stepUpToken ? { "X-Fased-Step-Up": stepUpToken } : undefined,
  );
}

export async function rejectTaskRevision(
  core: AgentV2CoreClient,
  taskId: string,
  revId: string,
): Promise<{ revision: TaskRevision }> {
  return core.request<{ revision: TaskRevision }>(
    `tasks/${encodeURIComponent(taskId)}/revisions/${encodeURIComponent(revId)}/reject`,
    "POST",
    {},
  );
}

export type TaskPulse = {
  run?: TaskRun;
  taskId: string;
  taskName: string;
  goalDomain: GoalDomain;
  status: TaskStatus;
  scheduleKind: ScheduleKind;
  waitingOn: string;
  nextRunAt?: number;
  lastRunId?: string;
  lastStatus?: string;
  lastSummary?: string;
  lastAction?: string;
  lastRunAt?: number;
  lastTrace?: NodeTrace;
  pendingApprovals?: number;
  venue?: string;
  symbol?: string;
};

export async function listTaskPulses(
  core: Pick<AgentV2CoreClient, "request">,
  opts?: { goal?: string; limit?: number },
): Promise<TaskPulse[]> {
  const q = new URLSearchParams();
  if (opts?.goal) q.set("goal", opts.goal);
  if (opts?.limit) q.set("limit", String(opts.limit));
  const qs = q.toString();
  const res = await core.request<{ pulses?: TaskPulse[] }>(
    `tasks/pulses${qs ? `?${qs}` : ""}`,
  );
  return res.pulses ?? [];
}

export async function rollbackTaskRevision(
  core: AgentV2CoreClient,
  taskId: string,
  revId: string,
): Promise<{ task: UniversalTask; revision: TaskRevision }> {
  return core.request<{ task: UniversalTask; revision: TaskRevision }>(
    `tasks/${encodeURIComponent(taskId)}/revisions/${encodeURIComponent(revId)}/rollback`,
    "POST",
    {},
  );
}

// Build from reviewed fields only. Never clone a conversation, its tools or a grant.
export type ResearchStep = {
  kind: "analysis" | "classification" | "generation";
  pin?: import("./ai-routes").Pin;
};
export type ResearchPlan = {
  sample?: string;
  steps: ResearchStep[];
  scriptId?: string;
  symbol?: string;
  interval?: string;
};

export function promptDraft(
  text: string,
  pin: import("./ai-routes").Pin,
  intervalSec: number,
  plan?: ResearchPlan,
) {
  const prompt = text.trim();
  if (
    !prompt ||
    new TextEncoder().encode(prompt).length > 1024 ||
    !pin.model ||
    !pin.connectionRef ||
    pin.connectionRef === "auto" ||
    !Number.isInteger(intervalSec) ||
    intervalSec < 60 ||
    intervalSec > 43200
  )
    throw Error(
      "Choose a model, a prompt up to 1024 bytes and an interval of 1–720 minutes.",
    );
  const steps = plan?.steps ?? [{ kind: "generation" }];
  if (!steps.length || steps.length > 3)
    throw Error("Choose one to three AI nodes.");
  const script = plan?.scriptId?.trim();
  const sample = plan?.sample?.trim();
  if (
    plan?.sample !== undefined &&
    (!sample || script || new TextEncoder().encode(sample).length > 240)
  )
    throw Error("Enter one headline up to 240 bytes.");
  if (
    plan?.scriptId !== undefined &&
    (!script || !plan.symbol?.trim() || !plan.interval)
  )
    throw Error("Choose a script, symbol and interval.");
  const nodes: WorkflowNode[] = [
    sample
      ? {
          id: "sample",
          kind: "data",
          subtype: "sample",
          label: "Example",
          config: { headline: sample },
          x: 40,
          y: 80,
        }
      : script
        ? {
            id: "bars",
            kind: "condition",
            subtype: "fasedscript",
            label: "FasedScript",
            x: 40,
            y: 80,
            config: {
              scriptId: script,
              symbol: plan?.symbol?.trim(),
              interval: plan?.interval,
              evalMode: "bar_close",
            },
          }
        : {
            id: "news",
            kind: "data",
            subtype: "world_intel",
            label: "News",
            x: 40,
            y: 80,
          },
  ];
  const edges: WorkflowEdge[] = [];
  for (const { kind, pin: override } of steps) {
    if (
      !["analysis", "classification", "generation"].includes(kind) ||
      (override &&
        (!override.connectionRef ||
          override.connectionRef === "auto" ||
          !override.model))
    )
      throw Error("Choose an AI node and a model.");
    const id = "step-" + nodes.length;
    edges.push({
      id: "input-" + nodes.length,
      source: nodes[nodes.length - 1].id,
      target: id,
      condition: "on_success",
    });
    nodes.push({
      id,
      kind: "ai_governor",
      subtype: kind,
      label: "AI " + kind,
      x: 40 + 290 * nodes.length,
      y: 80,
      config: {
        useTaskObjective: true,
        ...(override
          ? { provider: override.connectionRef, model: override.model }
          : {}),
      },
    });
  }
  return {
    name:
      (sample ? "Example · " : script ? "FasedScript · " : "News research · ") +
      Array.from(prompt).slice(0, 32).join(""),
    goalDomain: "research",
    goalObjective: prompt,
    status: "draft",
    execMode: "ai",
    approvalPolicy: "manual",
    executionBinding: {},
    scheduleKind: "interval",
    scheduleSpec: { intervalSec },
    constraints: {
      maxRuns: 6,
      expiresAt: Math.floor(Date.now() / 1000) + 86400,
    },
    attachments: { aiProvider: pin.connectionRef, aiModel: pin.model },
    workflowGraph: {
      version: 1,
      viewport: { x: 0, y: 0, zoom: 1 },
      nodes,
      edges,
    },
  } satisfies Partial<UniversalTask>;
}

// The server revalidates evidence, the account and the grant at dispatch.
export function workflowOrderDeadline(
  task: Pick<
    UniversalTask,
    "id" | "status" | "policyHash" | "executionBinding"
  >,
  run: Pick<TaskRun, "id" | "taskId" | "status" | "resultJson">,
  approval: Pick<
    import("./agents-v2").AgentApproval,
    "id" | "toolName" | "status" | "createdAt" | "payloadJson"
  >,
): number {
  const b = task.executionBinding;
  if (
    task.status !== "active" ||
    run.status !== "pending_approval" ||
    task.id !== run.taskId ||
    b.cluster !== "testnet" ||
    !b.accountId ||
    !task.policyHash ||
    !approval.id ||
    approval.toolName !== "workflow_trade_order" ||
    approval.status !== "pending"
  )
    return 0;
  try {
    const pending = JSON.parse(run.resultJson || "{}")?.context?.pendingOrder;
    const order = JSON.parse(approval.payloadJson);
    const expiry = order.evidence?.signal?.expiresAt;
    if (
      pending?.approvalId !== approval.id ||
      order.taskId !== task.id ||
      order.runId !== run.id ||
      order.taskPolicy !== task.policyHash ||
      order.accountId !== b.accountId ||
      order.venue !== b.venue ||
      order.symbol !== b.symbol ||
      !Number.isSafeInteger(expiry) ||
      expiry <= 0 ||
      !Number.isSafeInteger(approval.createdAt)
    )
      return 0;
    return Math.min(approval.createdAt + 300, expiry);
  } catch {
    return 0;
  }
}

export function taskExpiryLabel(seconds: number) {
  const date = new Date(seconds * 1000);
  const utc = date.toISOString().slice(0, 19).replace("T", " ") + " UTC";
  if (!date.getTimezoneOffset()) return utc;
  return (
    date.toLocaleString(undefined, { timeZoneName: "short" }) + " · " + utc
  );
}
