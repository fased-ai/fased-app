package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/scheduler"
)

// GoalDomain constrains what objective and engine family a task may operate on.
type GoalDomain string

const (
	GoalMining        GoalDomain = "mining"
	GoalTrading       GoalDomain = "trading"
	GoalNews          GoalDomain = "news"
	GoalNotifications GoalDomain = "notifications"
	GoalPortfolio     GoalDomain = "portfolio"
	GoalResearch      GoalDomain = "research"
	GoalMonitoring    GoalDomain = "monitoring"
	GoalCustom        GoalDomain = "custom"
)

// ScheduleKind controls when a task executes.
type ScheduleKind string

const (
	ScheduleContinuous ScheduleKind = "continuous" // round-synchronized or real-time stream loop
	ScheduleInterval   ScheduleKind = "interval"   // fixed interval in seconds
	ScheduleCron       ScheduleKind = "cron"       // cron expression
	ScheduleOnce       ScheduleKind = "once"       // one-shot immediate or scheduled timestamp
	ScheduleEvent      ScheduleKind = "event"      // event bus filter (price, indicator, news, round-phase, parent)
)

// ExecMode determines whether AI models are invoked or avoided.
type ExecMode string

const (
	ExecStandalone ExecMode = "standalone" // deterministic Go/FasedScript/Mining loop — zero AI calls
	ExecAI         ExecMode = "ai"         // Agent V2 LLM turn with attached Goal + Persona + Skills
	ExecHybrid     ExecMode = "hybrid"     // deterministic fast loop + periodic AI strategic governor
)

// ApprovalPolicy controls autonomous execution gates.
type ApprovalPolicy string

const (
	ApprovalManual   ApprovalPolicy = "manual"
	ApprovalSemiAuto ApprovalPolicy = "semi_auto"
	ApprovalAuto     ApprovalPolicy = "auto"
)

// TaskStatus tracks lifecycle state of a task.
type TaskStatus string

const (
	StatusDraft     TaskStatus = "draft"
	StatusActive    TaskStatus = "active"
	StatusPaused    TaskStatus = "paused"
	StatusCompleted TaskStatus = "completed"
	StatusStopped   TaskStatus = "stopped"
	StatusKilled    TaskStatus = "killed"
	StatusError     TaskStatus = "error"
)

// EdgeCondition gates child task triggering along a DAG edge.
type EdgeCondition string

const (
	EdgeOnSuccess   EdgeCondition = "on_success"
	EdgeOnSignal    EdgeCondition = "on_signal"
	EdgeOnThreshold EdgeCondition = "on_threshold"
	EdgeOnFailure   EdgeCondition = "on_failure"
	EdgeOnFalse     EdgeCondition = "on_false"
	EdgeAlways      EdgeCondition = "always"
)

// ScheduleSpec captures schedule parameters matching ScheduleKind.
type ScheduleSpec struct {
	WaitFirstInterval bool   `json:"waitFirstInterval,omitempty"`
	IntervalSec       int64  `json:"intervalSec,omitempty"`
	CronExpr          string `json:"cronExpr,omitempty"`
	RunAt             int64  `json:"runAt,omitempty"`
	EventFilter       string `json:"eventFilter,omitempty"`
	RoundPhase        string `json:"roundPhase,omitempty"` // commit | reveal | settle
}

// ExecutionBinding links a task to a wallet, supported execution target or alert channel.
type ExecutionBinding struct {
	WalletHandle         string   `json:"walletHandle,omitempty"` // e.g. @wallet:wlt_...
	Venue                string   `json:"venue,omitempty"`
	Symbol               string   `json:"symbol,omitempty"`
	AccountID            string   `json:"accountId,omitempty"`
	Broker               string   `json:"broker,omitempty"`
	Cluster              string   `json:"cluster,omitempty"` // devnet | mainnet-beta
	NotificationChannels []string `json:"notificationChannels,omitempty"`
}

// TaskAttachments binds composable persona, skills, strategy, script, and AI model overrides.
type TaskAttachments struct {
	// Issued by Tasks at activation. Both fields participate in the policy hash.
	GrantID          string            `json:"grantId,omitempty"`
	ScriptDigests    map[string]string `json:"scriptDigests,omitempty"`
	MiningPolicyHash string            `json:"miningPolicyHash,omitempty"`
	MiningPublicKey  string            `json:"miningPublicKey,omitempty"`
	MiningWeights    []uint16          `json:"miningWeightsBps,omitempty"`
	MiningMode       string            `json:"miningMode,omitempty"`
	MiningVersion    int64             `json:"miningVersion,omitempty"`
	PersonaID        string            `json:"personaId,omitempty"`
	SkillIDs         []string          `json:"skillIds,omitempty"`
	StrategyID       string            `json:"strategyId,omitempty"`
	ScriptID         string            `json:"scriptId,omitempty"`
	AIProvider       string            `json:"aiProvider,omitempty"`
	AIModel          string            `json:"aiModel,omitempty"`
	HybridCadenceSec int64             `json:"hybridCadenceSec,omitempty"`
	PromptTemplate   string            `json:"promptTemplate,omitempty"`
}

// MacroGuardConfig governs automated macro-calendar risk protection for a task.
type MacroGuardConfig struct {
	Enabled        bool     `json:"enabled,omitempty"`
	PreEventMin    int      `json:"preEventMin,omitempty"`    // minutes before catalyst (default 15)
	PostEventMin   int      `json:"postEventMin,omitempty"`   // minutes after catalyst (default 15)
	Impacts        []string `json:"impacts,omitempty"`        // e.g. ["high"] or ["high","medium"]
	Action         string   `json:"action,omitempty"`         // "pause" | "reduce_size" | "switch_regime"
	SizeMultiplier float64  `json:"sizeMultiplier,omitempty"` // 0.1..0.9 when action == "reduce_size" (default 0.5)
	RegimeTarget   string   `json:"regimeTarget,omitempty"`   // e.g. "trend" | "defensive" when action == "switch_regime"
}

// TaskConstraints bounds budget, run counts, lifetimes, and reversal safeguards.
type TaskConstraints struct {
	MaxRuns              int64             `json:"maxRuns,omitempty"`
	ExpiresAt            int64             `json:"expiresAt,omitempty"`
	MaxSpendUSD          float64           `json:"maxSpendUsd,omitempty"`
	MiningFeeLimit       uint64            `json:"miningFeeLimitLamports,omitempty"`
	MiningRentLimit      uint64            `json:"miningRentLimitLamports,omitempty"`
	MiningMaxRounds      uint64            `json:"miningMaxRounds,omitempty"`
	MiningBudgetLamports uint64            `json:"miningBudgetLamports,omitempty"`
	MiningGroupLamports  uint64            `json:"miningGroupLamports,omitempty"`
	MaxSpendLamports     uint64            `json:"maxSpendLamports,omitempty"`
	DailyLossCapUSD      float64           `json:"dailyLossCapUsd,omitempty"`
	StopOnReversal       bool              `json:"stopOnReversal,omitempty"`
	CooldownSec          int64             `json:"cooldownSec,omitempty"`
	MacroBlackoutMin     int               `json:"macroBlackoutMin,omitempty"`
	MacroGuard           *MacroGuardConfig `json:"macroGuard,omitempty"`
}

// EffectiveMacroGuard returns a normalized MacroGuardConfig honoring both structured MacroGuard
// and legacy MacroBlackoutMin seamlessly.
func (c TaskConstraints) EffectiveMacroGuard() MacroGuardConfig {
	var out MacroGuardConfig
	if c.MacroGuard != nil {
		out = *c.MacroGuard
		out.Impacts = append([]string(nil), c.MacroGuard.Impacts...)
	} else if c.MacroBlackoutMin > 0 {
		out = MacroGuardConfig{
			Enabled:      true,
			PreEventMin:  c.MacroBlackoutMin,
			PostEventMin: c.MacroBlackoutMin,
			Impacts:      []string{"high"},
			Action:       "pause",
		}
	}
	if !out.Enabled {
		return MacroGuardConfig{}
	}
	if out.PreEventMin <= 0 {
		if c.MacroBlackoutMin > 0 {
			out.PreEventMin = c.MacroBlackoutMin
		} else {
			out.PreEventMin = 15
		}
	}
	if out.PreEventMin > 240 {
		out.PreEventMin = 240
	}
	if out.PostEventMin < 0 {
		out.PostEventMin = 0
	}
	if out.PostEventMin > 240 {
		out.PostEventMin = 240
	}
	if len(out.Impacts) == 0 {
		out.Impacts = []string{"high"}
	}
	act := strings.ToLower(strings.TrimSpace(out.Action))
	switch act {
	case "", "pause":
		out.Action = "pause"
	case "reduce_size", "switch_regime":
		out.Action = act
	default:
		out.Action = "pause"
	}
	if out.Action == "reduce_size" {
		if out.SizeMultiplier <= 0 || out.SizeMultiplier >= 1 {
			out.SizeMultiplier = 0.5
		}
	}
	if out.Action == "switch_regime" && strings.TrimSpace(out.RegimeTarget) == "" {
		out.RegimeTarget = "trend"
	}
	return out
}

// Task is the authoritative universal task unit across Mining, Trading, News, and Ops.
type Task struct {
	// FinancialReview is a read projection only. Admission always derives it from the saved binding and graph.
	FinancialReview  bool             `json:"financialReview,omitempty"`
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	GoalDomain       GoalDomain       `json:"goalDomain"`
	GoalObjective    string           `json:"goalObjective"`
	ScheduleKind     ScheduleKind     `json:"scheduleKind"`
	ScheduleSpec     ScheduleSpec     `json:"scheduleSpec"`
	ExecMode         ExecMode         `json:"execMode"`
	ApprovalPolicy   ApprovalPolicy   `json:"approvalPolicy"`
	ExecutionBinding ExecutionBinding `json:"executionBinding"`
	Attachments      TaskAttachments  `json:"attachments"`
	Constraints      TaskConstraints  `json:"constraints"`
	WorkflowGraph    *WorkflowGraph   `json:"workflowGraph,omitempty"`
	ReflectionPolicy ReflectionPolicy `json:"reflectionPolicy,omitempty"`
	ActiveRevision   int              `json:"activeRevision,omitempty"`
	Status           TaskStatus       `json:"status"`
	Tainted          bool             `json:"tainted,omitempty"`
	ParentTaskID     string           `json:"parentTaskId,omitempty"`
	SwarmGroupID     string           `json:"swarmGroupId,omitempty"`
	TemplateID       string           `json:"templateId,omitempty"`
	CreatedVia       string           `json:"createdVia"`
	PolicyHash       string           `json:"policyHash"`
	LastRunAt        int64            `json:"lastRunAt,omitempty"`
	NextRunAt        int64            `json:"nextRunAt,omitempty"`
	LastHybridAt     int64            `json:"lastHybridAt,omitempty"`
	MiningProgress   *MiningProgress  `json:"miningProgress,omitempty"`
	MiningRounds     uint64           `json:"miningRounds,omitempty"`
	RunCount         int64            `json:"runCount"`
	ErrorCount       int64            `json:"errorCount"`
	LastError        string           `json:"lastError,omitempty"`
	CreatedAt        int64            `json:"createdAt"`
	UpdatedAt        int64            `json:"updatedAt"`
}

// TaskEdge represents a directed acyclic dependency between a parent and child task.
type TaskEdge struct {
	ID             string        `json:"id"`
	ParentTaskID   string        `json:"parentTaskId"`
	ChildTaskID    string        `json:"childTaskId"`
	Condition      EdgeCondition `json:"condition"`
	PayloadMapJSON string        `json:"payloadMapJson,omitempty"`
	CreatedAt      int64         `json:"createdAt"`
}

// TaskRun records one execution invocation of a task.
type TaskRun struct {
	ID              string   `json:"id"`
	TaskID          string   `json:"taskId"`
	ParentRunID     string   `json:"parentRunId,omitempty"`
	TriggerSource   string   `json:"triggerSource"`
	ExecMode        ExecMode `json:"execMode"`
	Status          string   `json:"status"` // completed | skipped | failed | killed | pending_approval
	Tainted         bool     `json:"tainted,omitempty"`
	StartedAt       int64    `json:"startedAt"`
	FinishedAt      int64    `json:"finishedAt"`
	DurationMs      int64    `json:"durationMs"`
	TokensIn        int64    `json:"tokensIn,omitempty"`
	TokensOut       int64    `json:"tokensOut,omitempty"`
	CostMicroUSD    int64    `json:"costMicroUsd,omitempty"`
	PnLMicroUSD     int64    `json:"pnlMicroUsd,omitempty"`
	SatEarnedAtoms  int64    `json:"satEarnedAtoms,omitempty"`
	OutcomeKind     string   `json:"outcomeKind,omitempty"` // win | loss | neutral | error
	SlippageBps     float64  `json:"slippageBps,omitempty"`
	RevisionVersion int      `json:"revisionVersion,omitempty"`
	SignalEmitted   bool     `json:"signalEmitted,omitempty"`
	ThresholdHit    bool     `json:"thresholdHit,omitempty"`
	ActionTaken     string   `json:"actionTaken,omitempty"`
	DecisionSummary string   `json:"decisionSummary,omitempty"`
	ResultJSON      string   `json:"resultJson,omitempty"`
	Error           string   `json:"error,omitempty"`
}

// PendingApprovalID uses the same durable identity as the order claim.
func (r TaskRun) PendingApprovalID() string {
	if r.Status != "pending_approval" {
		return ""
	}
	var v struct {
		Context struct{ PendingOrder struct{ ApprovalID string } }
	}
	if json.Unmarshal([]byte(r.ResultJSON), &v) != nil {
		return ""
	}
	return v.Context.PendingOrder.ApprovalID
}

// TaskLog is a bounded structured telemetry line emitted during task lifecycle or runs.
type TaskLog struct {
	ID        int64  `json:"id"`
	TaskID    string `json:"taskId"`
	RunID     string `json:"runId,omitempty"`
	Seq       int    `json:"seq"`
	Timestamp int64  `json:"timestamp"`
	Level     string `json:"level"` // info | warn | error
	Stage     string `json:"stage"`
	Message   string `json:"message"`
	MetaJSON  string `json:"metaJson,omitempty"`
}

// TaskPersona defines an attachable AI operator persona.
type TaskPersona struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Role         string       `json:"role"`
	GoalDomains  []GoalDomain `json:"goalDomains"`
	SystemPrompt string       `json:"systemPrompt"`
	RiskProfile  string       `json:"riskProfile"`
	BuiltIn      bool         `json:"builtIn"`
	CreatedAt    int64        `json:"createdAt"`
}

// TaskSkill defines a goal-scoped AI capability module.
type TaskSkill struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	GoalDomain   GoalDomain `json:"goalDomain"`
	Instructions string     `json:"instructions"`
	AllowedTools []string   `json:"allowedTools"`
	Source       string     `json:"source"`
	SHA256       string     `json:"sha256"`
	BuiltIn      bool       `json:"builtIn"`
	CreatedAt    int64      `json:"createdAt"`
}

// TaskTemplate defines a ready-to-launch task blueprint.
type TaskTemplate struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	GoalDomain  GoalDomain `json:"goalDomain"`
	ExecMode    ExecMode   `json:"execMode"`
	DefaultTask Task       `json:"defaultTask"`
	BuiltIn     bool       `json:"builtIn"`
	CreatedAt   int64      `json:"createdAt"`
}

// TaskLibraries bundles personas, skills, and templates for UI/API inspection.
type TaskLibraries struct {
	Personas  []TaskPersona  `json:"personas"`
	Skills    []TaskSkill    `json:"skills"`
	Templates []TaskTemplate `json:"templates"`
}

type EventKind string

const (
	ApprovalCreated EventKind = "task.approval.created"
	RunCompleted    EventKind = "task.run.completed"
	TasksKilled     EventKind = "tasks.killed"
)

// TaskEvent is published to live WebSocket listeners on changes or run progress.
type TaskEvent struct {
	StopID     string     `json:"-"`             // Populated only from a committed stop notice.
	Gap        bool       `json:"gap,omitempty"` // This subscriber lost earlier updates. Reload durable state.
	Event      EventKind  `json:"event"`         // task.updated | task.deleted | task.run.started | task.node.completed | task.run.completed | task.approval.created | task.approval.resolved | task.log | tasks.killed
	TaskID     string     `json:"taskId,omitempty"`
	Task       *Task      `json:"task,omitempty"`
	Run        *TaskRun   `json:"run,omitempty"`
	NodeTrace  *NodeTrace `json:"nodeTrace,omitempty"`
	Log        *TaskLog   `json:"log,omitempty"`
	ApprovalID string     `json:"approvalId,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	Timestamp  int64      `json:"timestamp"`
}

func StreamTaskID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || strings.ContainsAny(id, " \t\r\n/") {
		return "", errors.New("invalid task stream topic")
	}
	return id, nil
}

// ForSubscriber exposes global stops to every task. A missed update on a
// filtered channel requires a rescan without disclosing the other task.
func (e TaskEvent) ForSubscriber(id string) (EventKind, *TaskEvent) {
	if id == "" || e.TaskID == id || e.Event == TasksKilled {
		return e.Event, &e
	}
	if e.Gap {
		return "tasks.resync", nil
	}
	return "", nil
}

// TaskPulse pairs a recent TaskRun with parent task metadata for the Live Task Pulses view.
type TaskPulse struct {
	Run        TaskRun    `json:"run"`
	TaskName   string     `json:"taskName"`
	TaskStatus TaskStatus `json:"taskStatus"`
	GoalDomain GoalDomain `json:"goalDomain"`
	Venue      string     `json:"venue,omitempty"`
	Symbol     string     `json:"symbol,omitempty"`
	NextRunAt  int64      `json:"nextRunAt,omitempty"`
}

// TaskFilter narrows task listing queries.
type TaskFilter struct {
	WithProgress bool       `json:"-"`
	GoalDomain   GoalDomain `json:"goalDomain,omitempty"`
	Status       TaskStatus `json:"status,omitempty"`
	Query        string     `json:"query,omitempty"`
	Limit        int        `json:"limit,omitempty"`
}

// WorkflowChildSpec configures one child worker in a local workflow.
type WorkflowChildSpec struct {
	Name       string        `json:"name"`
	TemplateID string        `json:"templateId,omitempty"`
	GoalDomain GoalDomain    `json:"goalDomain,omitempty"`
	ExecMode   ExecMode      `json:"execMode,omitempty"`
	PersonaID  string        `json:"personaId,omitempty"`
	SkillIDs   []string      `json:"skillIds,omitempty"`
	Objective  string        `json:"objective,omitempty"`
	Condition  EdgeCondition `json:"condition,omitempty"`
	DependsOn  []int         `json:"dependsOn,omitempty"` // zero-based indices into Children; default parent root
}

// WorkflowRequest spawns a coordinated DAG task hierarchy from one root request.
type WorkflowRequest struct {
	Name             string              `json:"name"`
	GoalDomain       GoalDomain          `json:"goalDomain"`
	GoalObjective    string              `json:"goalObjective"`
	ScheduleKind     ScheduleKind        `json:"scheduleKind,omitempty"`
	ScheduleSpec     ScheduleSpec        `json:"scheduleSpec,omitempty"`
	ApprovalPolicy   ApprovalPolicy      `json:"approvalPolicy,omitempty"`
	ExecutionBinding ExecutionBinding    `json:"executionBinding,omitempty"`
	Constraints      TaskConstraints     `json:"constraints,omitempty"`
	CreatedVia       string              `json:"createdVia,omitempty"`
	Children         []WorkflowChildSpec `json:"children"`
}

// WorkflowResponse returns the created root task, child tasks, and DAG edges.
type WorkflowResponse struct {
	SwarmGroupID string     `json:"swarmGroupId"`
	RootTask     Task       `json:"rootTask"`
	Children     []Task     `json:"children"`
	Edges        []TaskEdge `json:"edges"`
}

const (
	MaxDAGDepth       = 6
	MaxDAGFanOut      = 8
	maxLogsPerTask    = 500
	maxTaskNameBytes  = 96
	maxObjectiveBytes = 1024
)

var safeIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,79}$`)

// ValidGoalDomain reports whether d is a supported GoalDomain.
func ValidGoalDomain(d GoalDomain) bool {
	switch d {
	case GoalMining, GoalTrading, GoalNews, GoalNotifications, GoalPortfolio, GoalResearch, GoalMonitoring, GoalCustom:
		return true
	default:
		return false
	}
}

// ValidScheduleKind reports whether k is a supported ScheduleKind.
func ValidScheduleKind(k ScheduleKind) bool {
	switch k {
	case ScheduleContinuous, ScheduleInterval, ScheduleCron, ScheduleOnce, ScheduleEvent:
		return true
	default:
		return false
	}
}

// ValidExecMode reports whether m is a supported ExecMode.
func ValidExecMode(m ExecMode) bool {
	switch m {
	case ExecStandalone, ExecAI, ExecHybrid:
		return true
	default:
		return false
	}
}

// ValidApprovalPolicy reports whether p is a supported ApprovalPolicy.
func ValidApprovalPolicy(p ApprovalPolicy) bool {
	switch p {
	case ApprovalManual, ApprovalSemiAuto, ApprovalAuto:
		return true
	default:
		return false
	}
}

// ValidEdgeCondition reports whether c is a supported EdgeCondition.
func ValidEdgeCondition(c EdgeCondition) bool {
	switch c {
	case EdgeOnSuccess, EdgeOnSignal, EdgeOnThreshold, EdgeOnFailure, EdgeOnFalse, EdgeAlways:
		return true
	default:
		return false
	}
}

// HasLiveWalletBinding reports whether the task targets a live custody wallet reference.
func (t Task) HasLiveWalletBinding() bool {
	return strings.TrimSpace(t.ExecutionBinding.WalletHandle) != "" ||
		strings.TrimSpace(t.ExecutionBinding.AccountID) != ""
}

// NeedsOwnerStepUpToActivate reports whether activating this task requires owner step-up.
func (t Task) NeedsOwnerStepUpToActivate() bool {
	if t.Tainted || t.ResearchGraph() || t.FinancialDeployment() {
		return true
	}
	if t.ApprovalPolicy == ApprovalAuto && (t.HasLiveWalletBinding() || t.GoalDomain == GoalMining || t.GoalDomain == GoalTrading) {
		return true
	}
	return false
}

// ComputeTaskPolicyHash returns a deterministic SHA-256 commitment over security-critical fields.
func ComputeTaskPolicyHash(t Task) string {
	b, err := canonicalTaskPolicy(t)
	if err != nil {
		return ""
	}
	return digest(b)
}

// Compare the actual reviewed policies without constructing two hex digests.
// Two failed encodings must never authorize a late result.
func sameReceiptPolicy(current, original Task) bool {
	a, err := canonicalTaskPolicy(current)
	if err != nil {
		return false
	}
	b, err := canonicalTaskPolicy(original)
	return err == nil && slices.Equal(a, b)
}

func canonicalTaskPolicy(t Task) ([]byte, error) {
	canonical := struct {
		GoalDomain       GoalDomain       `json:"goalDomain"`
		GoalObjective    string           `json:"goalObjective"`
		ScheduleKind     ScheduleKind     `json:"scheduleKind"`
		ScheduleSpec     ScheduleSpec     `json:"scheduleSpec"`
		ExecMode         ExecMode         `json:"execMode"`
		ApprovalPolicy   ApprovalPolicy   `json:"approvalPolicy"`
		ExecutionBinding ExecutionBinding `json:"executionBinding"`
		Attachments      TaskAttachments  `json:"attachments"`
		Constraints      TaskConstraints  `json:"constraints"`
		ParentTaskID     string           `json:"parentTaskId,omitempty"`
		Tainted          bool             `json:"tainted,omitempty"`
	}{
		GoalDomain:       t.GoalDomain,
		GoalObjective:    strings.TrimSpace(t.GoalObjective),
		ScheduleKind:     t.ScheduleKind,
		ScheduleSpec:     t.ScheduleSpec,
		ExecMode:         t.ExecMode,
		ApprovalPolicy:   t.ApprovalPolicy,
		ExecutionBinding: t.ExecutionBinding,
		Attachments:      t.Attachments,
		Constraints:      t.Constraints,
		ParentTaskID:     strings.TrimSpace(t.ParentTaskID),
		Tainted:          t.Tainted,
	}
	// Keep existing signer policy identities for mining. Bind all other
	// reviews to the exact graph, revision and reflection controls.
	var payload any = canonical
	if t.GoalDomain != GoalMining {
		payload = struct {
			Policy     any
			Graph      *WorkflowGraph
			Revision   int
			Reflection ReflectionPolicy
		}{canonical, t.WorkflowGraph, t.ActiveRevision, t.ReflectionPolicy}
	}
	return json.Marshal(payload)
}

// Execution targets are independent of watchlists and read-only data sources.
// Validate saved tasks again on activation and dispatch, including after restart.
func validateExecutionBinding(b ExecutionBinding) error {
	if strings.TrimSpace(b.Broker) != "" {
		return errors.New("unsupported execution broker")
	}
	for _, handle := range []string{b.AccountID, b.WalletHandle} {
		if strings.HasPrefix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(handle)), "@"), "plugin:") {
			return errors.New("unsupported execution account")
		}
	}
	switch strings.ToLower(strings.TrimSpace(b.Venue)) {
	case "", "hyperliquid", "lighter", "solana", "onchain", "polymarket", "paper":
		return nil
	default:
		return errors.New("unsupported task execution venue")
	}
}

// OrderAccount resolves the composer handle without changing Paper into a
// funded account. Provider selection alone never authorizes a live order.
func (b ExecutionBinding) OrderAccount() string {
	id := strings.TrimSpace(b.AccountID)
	if id == "" {
		id = strings.TrimSpace(b.WalletHandle)
	}
	if strings.HasPrefix(id, "@venue:") {
		return id[1:]
	}
	if id == "" {
		return "paper"
	}
	return id
}

// ValidateOrderTarget checks action configuration both at import and after
// edge payload mapping. Market data nodes may use independent public feeds.
func (t Task) ValidateOrderTarget(n WorkflowNode, config map[string]any) error {
	binding := t.ExecutionBinding
	if n.Kind != NodeKindAction {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(n.Subtype)) {
	case "trade_order", "twap_order", "grid_ladder", "dca_buy", SubtypePolymarketOrder:
		var b ExecutionBinding
		var mode string
		for key, dst := range map[string]*string{"executionMode": &mode, "venue": &b.Venue, "accountId": &b.AccountID, "walletHandle": &b.WalletHandle, "broker": &b.Broker} {
			if v, ok := config[key]; ok && v != nil {
				text, ok := v.(string)
				if !ok {
					return fmt.Errorf("invalid order target field %s", key)
				}
				*dst = text
			}
		}
		if err := validateExecutionBinding(b); err != nil {
			return err
		}
		mode = strings.ToLower(strings.TrimSpace(mode))
		// Polymarket defaults to Paper even for a bound wallet. Payload
		// mapping cannot supply a live mode absent from the reviewed node.
		if strings.EqualFold(strings.TrimSpace(n.Subtype), SubtypePolymarketOrder) {
			saved, _ := n.Config["executionMode"].(string)
			if mode == "live" && !strings.EqualFold(strings.TrimSpace(saved), "live") {
				return errors.New("prediction execution mode changed")
			}
			return nil
		}
		if err := t.validateNewsMarket(n, config); err != nil {
			return err
		}
		id := binding.OrderAccount()
		expected := "live"
		if id == "paper" {
			expected = "paper"
		}
		differentAccount := (b.AccountID != "" || b.WalletHandle != "") && b.OrderAccount() != id
		differentVenue := expected == "live" && b.Venue != "" && binding.Venue != "" && !strings.EqualFold(b.Venue, binding.Venue)
		if mode != "" && mode != expected || differentAccount || differentVenue || b.AccountID != "" && b.WalletHandle != "" {
			return errors.New("workflow action conflicts with the reviewed execution binding")
		}
	}
	return nil
}

func (t Task) validateExecutionTarget() error {
	if t.GoalDomain != GoalMining {
		if err := validateExecutionBinding(t.ExecutionBinding); err != nil {
			return err
		}
	}
	if t.WorkflowGraph != nil {
		for _, n := range t.WorkflowGraph.Nodes {
			if err := t.ValidateOrderTarget(n, n.Config); err != nil {
				return err
			}
		}
	}
	return nil
}

// NormalizeAndValidate validates task structure and fills defaults safely.
func NormalizeAndValidate(t *Task) error {
	if t == nil {
		return errors.New("task is nil")
	}
	if err := t.validateExecutionTarget(); err != nil {
		return err
	}
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" || len(t.Name) > maxTaskNameBytes {
		return fmt.Errorf("task name must be 1..%d bytes", maxTaskNameBytes)
	}
	t.GoalObjective = strings.TrimSpace(t.GoalObjective)
	if len(t.GoalObjective) > maxObjectiveBytes {
		return fmt.Errorf("goalObjective exceeds %d bytes", maxObjectiveBytes)
	}
	if t.GoalDomain == "" {
		t.GoalDomain = GoalCustom
	}
	if !ValidGoalDomain(t.GoalDomain) {
		return fmt.Errorf("invalid goalDomain %q", t.GoalDomain)
	}
	if t.ScheduleKind == "" {
		t.ScheduleKind = ScheduleInterval
	}
	if !ValidScheduleKind(t.ScheduleKind) {
		return fmt.Errorf("invalid scheduleKind %q", t.ScheduleKind)
	}
	if t.ScheduleSpec.WaitFirstInterval && (t.GoalDomain != GoalResearch || t.ScheduleKind != ScheduleInterval) {
		return errors.New("delayed start requires an interval research task")
	}
	if t.ScheduleKind == ScheduleInterval && t.ScheduleSpec.IntervalSec <= 0 {
		t.ScheduleSpec.IntervalSec = 60
	}
	if t.ScheduleKind == ScheduleContinuous && t.ScheduleSpec.IntervalSec <= 0 {
		t.ScheduleSpec.IntervalSec = 10
	}
	if t.ScheduleKind == ScheduleCron {
		expr := strings.TrimSpace(t.ScheduleSpec.CronExpr)
		if expr == "" {
			return errors.New("cron schedule requires cronExpr")
		}
		if _, err := scheduler.ParseCron(expr); err != nil {
			return fmt.Errorf("invalid cronExpr %q: %w", expr, err)
		}
		t.ScheduleSpec.CronExpr = expr
	}
	if t.ActiveRevision <= 0 {
		t.ActiveRevision = 1
	}
	NormalizeReflectionPolicy(&t.ReflectionPolicy, t.GoalDomain)
	if t.WorkflowGraph != nil {
		if err := ValidateWorkflowGraph(t.WorkflowGraph); err != nil {
			return err
		}
	}
	if t.ExecMode == "" {
		t.ExecMode = ExecStandalone
	}
	if err := t.CheckResearchGraph(); err != nil {
		return err
	}
	if !ValidExecMode(t.ExecMode) {
		return fmt.Errorf("invalid execMode %q", t.ExecMode)
	}
	if t.ApprovalPolicy == "" {
		t.ApprovalPolicy = ApprovalManual
	}
	if !ValidApprovalPolicy(t.ApprovalPolicy) {
		return fmt.Errorf("invalid approvalPolicy %q", t.ApprovalPolicy)
	}
	if t.Status == "" {
		t.Status = StatusDraft
	}
	if t.CreatedVia == "" {
		t.CreatedVia = "ui"
	}
	if _, err := spendMicros(t.Constraints.MaxSpendUSD); err != nil {
		return err
	}
	if t.Constraints.MaxSpendUSD < 0 || t.Constraints.DailyLossCapUSD < 0 || t.Constraints.MaxRuns < 0 || t.Constraints.CooldownSec < 0 || t.Constraints.MacroBlackoutMin < 0 {
		return errors.New("task constraints cannot be negative")
	}
	if t.Constraints.MacroGuard != nil {
		mg := t.Constraints.EffectiveMacroGuard()
		if mg.Enabled {
			t.Constraints.MacroGuard = &mg
			if t.Constraints.MacroBlackoutMin <= 0 {
				t.Constraints.MacroBlackoutMin = mg.PreEventMin
			}
		} else {
			t.Constraints.MacroGuard = nil
		}
	} else if t.Constraints.MacroBlackoutMin > 0 {
		mg := t.Constraints.EffectiveMacroGuard()
		t.Constraints.MacroGuard = &mg
	}
	if t.ID != "" && !safeIDRe.MatchString(t.ID) {
		return errors.New("invalid task id format")
	}
	if t.ParentTaskID != "" && !safeIDRe.MatchString(t.ParentTaskID) {
		return errors.New("invalid parentTaskId format")
	}
	if len(t.Attachments.SkillIDs) > 16 {
		return errors.New("too many attached skills (max 16)")
	}
	t.FinancialReview = t.FinancialDeployment()
	t.PolicyHash = ComputeTaskPolicyHash(*t)
	return nil
}

func approvalRank(p ApprovalPolicy) int {
	switch p {
	case ApprovalManual:
		return 1
	case ApprovalSemiAuto:
		return 2
	case ApprovalAuto:
		return 3
	default:
		return 0
	}
}

// CheckChildPrivilege verifies that child never escalates goal, wallet, approval, or budget bounds above parent.
func CheckChildPrivilege(parent, child Task) error {
	if approvalRank(child.ApprovalPolicy) > approvalRank(parent.ApprovalPolicy) {
		return errors.New("child task cannot loosen approvalPolicy beyond parent")
	}
	p, c := parent.ExecutionBinding, child.ExecutionBinding
	if child.HasLiveWalletBinding() && (p.AccountID != c.AccountID || p.WalletHandle != c.WalletHandle || p.Cluster != c.Cluster || p.Venue != c.Venue || p.Symbol != "" && p.Symbol != c.Symbol) {
		return errors.New("child cannot change execution account, venue, instrument or network")
	}
	for _, channel := range c.NotificationChannels {
		if !slices.Contains(p.NotificationChannels, channel) {
			return errors.New("child cannot add notification destinations")
		}
	}
	if child.Attachments.AIProvider != "" && child.Attachments.AIProvider != parent.Attachments.AIProvider || child.Attachments.AIModel != "" && child.Attachments.AIModel != parent.Attachments.AIModel {
		return errors.New("child cannot change the approved model route")
	}
	a, b := parent.Constraints, child.Constraints
	if a.ExpiresAt > 0 && (b.ExpiresAt <= 0 || b.ExpiresAt > a.ExpiresAt) || a.DailyLossCapUSD > 0 && (b.DailyLossCapUSD <= 0 || b.DailyLossCapUSD > a.DailyLossCapUSD) || a.MaxRuns > 0 && (b.MaxRuns <= 0 || b.MaxRuns > a.MaxRuns) || b.CooldownSec < a.CooldownSec {
		return errors.New("child cannot expand duration, frequency or loss limits")
	}
	if child.HasLiveWalletBinding() {
		if !parent.HasLiveWalletBinding() {
			return errors.New("child task cannot bind a live wallet when parent has no live wallet")
		}
		if strings.TrimSpace(child.ExecutionBinding.WalletHandle) != "" &&
			strings.TrimSpace(child.ExecutionBinding.WalletHandle) != strings.TrimSpace(parent.ExecutionBinding.WalletHandle) {
			return errors.New("child task cannot switch live wallet handle from parent")
		}
	}
	if parent.GoalDomain != GoalResearch && parent.GoalDomain != GoalCustom && parent.GoalDomain != GoalPortfolio {
		allowed := child.GoalDomain == parent.GoalDomain ||
			child.GoalDomain == GoalNotifications ||
			child.GoalDomain == GoalMonitoring
		if !allowed {
			return fmt.Errorf("child goalDomain %q exceeds parent scope %q", child.GoalDomain, parent.GoalDomain)
		}
	}
	if parent.Constraints.MaxSpendUSD > 0 && (child.Constraints.MaxSpendUSD <= 0 || child.Constraints.MaxSpendUSD > parent.Constraints.MaxSpendUSD) {
		return errors.New("child maxSpendUsd exceeds parent cap")
	}
	if parent.Constraints.MaxSpendLamports > 0 && (child.Constraints.MaxSpendLamports == 0 || child.Constraints.MaxSpendLamports > parent.Constraints.MaxSpendLamports) {
		return errors.New("child maxSpendLamports exceeds parent cap")
	}
	return nil
}

// Imported definitions are inert even when restored from an older profile.
func (t Task) Imported() bool { return t.CreatedVia == "hub" || t.CreatedVia == "hub_fork" }

func (t *Task) clearGrant() {
	t.Attachments.GrantID = ""
	t.Attachments.ScriptDigests = nil
}
func (t Task) expired(at int64) bool {
	return t.Constraints.ExpiresAt > 0 && at >= t.Constraints.ExpiresAt
}
func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Compare the actual bytes consumed by the evaluator too, in case an edit
// races with admission. Replay of an undeployed draft has its own input frame.
func (t Task) CheckSource(id, source string) error {
	actual := digest([]byte(source))
	if err := t.checkStudioSource(id, actual); err != nil {
		return err
	}
	if (t.Attachments.GrantID != "" || t.Status == StatusActive) && t.Attachments.ScriptDigests[id] != actual {
		return errors.New("strategy changed, review and reactivate the task")
	}
	return nil
}

// A Studio draft can predate its first activation review. Do not silently
// bind that review to source edited after the graph was created.
func (t Task) checkStudioSource(id, actual string) error {
	if t.WorkflowGraph == nil {
		return nil
	}
	for _, node := range t.WorkflowGraph.Nodes {
		script, _ := node.Config["scriptId"].(string)
		if expected, ok := node.Config["scriptDigest"]; ok && strings.TrimSpace(script) == id && expected != actual {
			return errors.New("strategy changed, rebuild the workflow from the saved script")
		}
	}
	return nil
}

func (t Task) scripts() map[string]string {
	ids := map[string]string{}
	add := func(id string) {
		if id = strings.TrimSpace(id); id != "" {
			ids[id] = ""
		}
	}
	add(t.Attachments.ScriptID)
	if t.WorkflowGraph != nil {
		for _, node := range t.WorkflowGraph.Nodes {
			if id, ok := node.Config["scriptId"].(string); ok {
				add(id)
			}
		}
	}
	return ids
}

// These historical drafts requested reports, but a governor only returns a verdict.
func (t Task) checkReportRoute() error {
	if (t.TemplateID == "tpl-daily-briefing" || t.TemplateID == "tpl-research-swarm") && !t.ResearchGraph() {
		return errors.New("add a research data source and an AI analysis or generation node before running this draft")
	}
	return nil
}

// Financial deployments must have both an exposure limit and an end.
// A read-only wallet lookup and a Paper order do not authorize funds.
func (t Task) FinancialDeployment() bool {
	if t.GoalDomain == GoalMining {
		return false
	}
	if t.WorkflowGraph == nil || len(t.WorkflowGraph.Nodes) == 0 {
		return t.GoalDomain == GoalTrading && t.ExecutionBinding.OrderAccount() != "paper" ||
			t.GoalDomain == GoalPortfolio && t.ApprovalPolicy == ApprovalAuto && strings.EqualFold(strings.TrimSpace(t.Attachments.StrategyID), "auto-sweep")
	}
	for _, n := range t.WorkflowGraph.Nodes {
		if n.Kind != NodeKindAction {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(n.Subtype)) {
		case SubtypePolymarketOrder:
			mode, _ := n.Config["executionMode"].(string)
			if strings.EqualFold(strings.TrimSpace(mode), "live") {
				return true
			}
		case "wallet_sweep":
			if t.ApprovalPolicy == ApprovalAuto {
				return true
			}
		case "trade_order", "twap_order", "grid_ladder", "dca_buy":
			if t.ExecutionBinding.OrderAccount() != "paper" {
				return true
			}
		}
	}
	return false
}

func (t Task) usesModel(n WorkflowNode) bool {
	return t.ExecMode != ExecStandalone && n.Kind == NodeKindAIGovernor && !strings.EqualFold(strings.TrimSpace(n.Subtype), SubtypeNewsThesis)
}

func (s *Store) checkAuthority(ctx context.Context, t Task) error {
	if t.FinancialDeployment() {
		// Imported agent strategies classify directly. Their deployment grant
		// cannot authorize an order based on a future, unreviewed signal.
		if t.GoalDomain == GoalTrading && t.CreatedVia == "trade" && t.WorkflowGraph == nil && t.Attachments.StrategyID == t.ID && t.Attachments.PersonaID != "" {
			return errors.New("use a reviewed evidence workflow for AI trading on venue accounts")
		}
		c := t.Constraints
		if !(c.MaxSpendUSD > 0) || (c.ExpiresAt <= 0 && c.MaxRuns <= 0 && t.ScheduleKind != ScheduleOnce) {
			return errors.New("set a positive USD cap and an expiry or run limit before activating a financial task")
		}
	}
	if s.checkAI == nil || t.ExecMode == ExecStandalone || t.ResearchGraph() {
		return nil
	}
	for _, n := range t.GraphOrDefault().Nodes {
		if !t.usesModel(n) {
			continue
		}
		ref, model, err := t.AISelection(n)
		if err == nil {
			err = s.checkAI(ctx, ref, model)
		}
		if err != nil {
			return fmt.Errorf("AI node %s: %w", n.ID, err)
		}
	}
	return nil
}

func (s *Store) issueGrant(ctx context.Context, t *Task, review *Control) error {
	if err := t.checkReportRoute(); err != nil {
		return err
	}
	suffix := ""
	if t.ResearchGraph() {
		if review == nil || !review.ownerPanel {
			return errors.New("research requires owner activation review")
		}
		var target ResearchTarget
		if review.quickSession != "" {
			target = s.localResearchTarget
		}
		if err := s.checkResearchConstraints(*t); err != nil {
			return err
		}
		scope, err := s.researchRoutes(*t, target)
		if err != nil {
			return err
		}
		suffix = "." + scope
	}
	if t.GoalDomain == GoalMining {
		return nil
	}
	if t.runLimitReached() {
		return errors.New("task run limit reached, review the run budget")
	}
	if t.FinancialDeployment() && (review == nil || !review.ownerPanel) {
		return errors.New("review financial access in Tasks before activation")
	}
	if err := s.checkAuthority(ctx, *t); err != nil {
		return err
	}
	if t.expired(s.now().Unix()) {
		return errors.New("task expired")
	}
	if err := s.pinScripts(ctx, t); err != nil {
		return err
	}
	t.Attachments.GrantID = randomHexID("grant_") + suffix
	t.PolicyHash = ComputeTaskPolicyHash(*t)
	return nil
}
func (s *Store) pinScripts(ctx context.Context, t *Task) error {
	ids := t.scripts()
	for id := range ids {
		if s.scriptSource == nil {
			return errors.New("strategy source unavailable")
		}
		src, err := s.scriptSource(ctx, id)
		if err != nil {
			return err
		}
		ids[id] = digest([]byte(src))
		if err := t.checkStudioSource(id, ids[id]); err != nil {
			return err
		}
	}
	t.Attachments.ScriptDigests = ids
	return nil
}
func (e *Engine) CheckDeployment(ctx context.Context, t Task) error {
	if err := t.checkReportRoute(); err != nil {
		return err
	}
	if t.GoalDomain == GoalMining {
		return nil
	}
	if t.expired(e.now().Unix()) {
		return errors.New("task expired")
	}
	if t.Status != StatusActive {
		return nil
	}
	if t.PolicyHash == "" || t.PolicyHash != ComputeTaskPolicyHash(t) || t.Attachments.GrantID == "" {
		return errors.New("task grant changed, review again")
	}
	if err := e.store.checkAuthority(ctx, t); err != nil {
		return err
	}
	for id := range t.scripts() {
		if e.store.scriptSource == nil {
			return errors.New("strategy source unavailable")
		}
		src, err := e.store.scriptSource(ctx, id)
		if err != nil {
			return err
		}
		if err = t.CheckSource(id, src); err != nil {
			return err
		}
	}
	return nil
}
