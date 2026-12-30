package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/permissions"
)

// RunInput provides execution context to DomainRunner and AIGovernor.
type RunInput struct {
	ExamplePolicy       string         `json:"-"`
	ExampleTarget       ResearchTarget `json:"-"`
	intelClaim          func(string) bool
	researchLease       func(context.Context) error
	fillRunID           string
	fillRevision        int
	queuedPolicy        string
	queuedAt            int64
	reviewedPolicy      string
	parentPolicy        string
	edgeID              string
	RunID               string  `json:"runId,omitempty"`
	TriggerSource       string  `json:"triggerSource"`
	ParentRunID         string  `json:"parentRunId,omitempty"`
	ParentOutputJSON    string  `json:"parentOutputJson,omitempty"`
	EventTopic          string  `json:"eventTopic,omitempty"`
	EventPayloadJSON    string  `json:"eventPayloadJson,omitempty"`
	Depth               int     `json:"depth,omitempty"`
	MacroGuardActive    bool    `json:"macroGuardActive,omitempty"`
	MacroGuardAction    string  `json:"macroGuardAction,omitempty"`
	MacroSizeMultiplier float64 `json:"macroSizeMultiplier,omitempty"`
	MacroRegimeOverride string  `json:"macroRegimeOverride,omitempty"`
	MacroEventDetail    string  `json:"macroEventDetail,omitempty"`
}

// RunOutput holds the structured result emitted by a task's DomainRunner or AIGovernor.
type RunOutput struct {
	Status          string  `json:"status,omitempty"` // completed | pending_approval
	ActionTaken     string  `json:"actionTaken,omitempty"`
	DecisionSummary string  `json:"decisionSummary,omitempty"`
	SignalEmitted   bool    `json:"signalEmitted,omitempty"`
	ThresholdHit    bool    `json:"thresholdHit,omitempty"`
	RequestGovernor bool    `json:"requestGovernor,omitempty"`
	PnLMicroUSD     int64   `json:"pnlMicroUsd,omitempty"`
	SatEarnedAtoms  int64   `json:"satEarnedAtoms,omitempty"`
	OutcomeKind     string  `json:"outcomeKind,omitempty"` // win | loss | neutral | error
	SlippageBps     float64 `json:"slippageBps,omitempty"`
	TokensIn        int64   `json:"tokensIn,omitempty"`
	TokensOut       int64   `json:"tokensOut,omitempty"`
	CostMicroUSD    int64   `json:"costMicroUsd,omitempty"`
	ResultJSON      string  `json:"resultJson,omitempty"`
	RecommendPause  bool    `json:"recommendPause,omitempty"`
	PauseReason     string  `json:"pauseReason,omitempty"`
}

// DomainRunner executes deterministic or domain-specific work for a task.
type DomainRunner func(ctx context.Context, task Task, input RunInput) (RunOutput, error)

// AIGovernor evaluates strategy/regime/decisions when a task uses ExecAI or ExecHybrid.
type AIGovernor func(ctx context.Context, task Task, personas []TaskPersona, skills []TaskSkill, domainOutput RunOutput, input RunInput) (RunOutput, error)

// NotifyHook dispatches task run notifications across configured NotificationChannels.
type NotifyHook func(ctx context.Context, task Task, run TaskRun)

// ReflectHook triggers periodic self-learning reflection evaluation after every CadenceRuns.
type ReflectHook func(ctx context.Context, task Task, run TaskRun)

// PaperExposure is a complete task-scoped observation or the reader returns an error.
type PaperExposure struct {
	TaskID                         string
	AsOf                           time.Time
	OpenLossUSD, InitialCapitalUSD float64
}
type ExposureReader func(context.Context, string) (PaperExposure, error)

// Config configures an authoritative Universal Task Engine instance.
type Config struct {
	Maintenance    *sync.RWMutex
	ModelAccess    func(string, string) permissions.ModelAccess
	ResearchTarget ResearchTarget

	CheckAI           func(context.Context, string, string) error
	ScriptSource      func(context.Context, string) (string, error)
	DataDir           string
	Now               func() time.Time
	DomainRunner      DomainRunner
	AIGovernor        AIGovernor
	NotifyHook        NotifyHook
	RoutineRunsMuted  func() bool
	ReflectHook       ReflectHook
	IsKillActive      func(ctx context.Context) bool
	IsMacroWindow     func(ctx context.Context, preMin, postMin int, impacts []string) (bool, string)
	ReadPaperExposure ExposureReader
}

// Engine schedules, executes, chains, and monitors tasks across all Fased domains.
type Engine struct {
	maintenance       *sync.RWMutex
	modelAccess       func(string, string) permissions.ModelAccess
	attachedMS        atomic.Int64
	store             *Store
	now               func() time.Time
	researchBusy      map[string]bool
	domainRunner      DomainRunner
	aiGovernor        AIGovernor
	notifyHook        NotifyHook
	reflectHook       ReflectHook
	isKillActive      func(ctx context.Context) bool
	isMacroWindow     func(ctx context.Context, preMin, postMin int, impacts []string) (bool, string)
	readPaperExposure ExposureReader

	killed atomic.Bool

	subMu             sync.Mutex
	subscribersClosed bool
	subs              map[uint64]chan TaskEvent
	subID             uint64

	runMu      sync.Mutex
	inFlight   map[string]context.CancelFunc
	lastEmit   map[string]time.Time
	reflecting map[string]bool

	activeCacheMu           sync.Mutex
	activeCacheDirty        atomic.Bool
	activeCount             atomic.Int32
	activeEventCount        atomic.Int32
	mutationSeq             atomic.Uint64
	receiptsSinceCheckpoint atomic.Uint64

	lifecycleMu sync.Mutex
	closed      bool
	closeErr    error
	loopMu      sync.Mutex
	stopped     bool
	baseCtx     context.Context
	baseCancel  context.CancelFunc
	loopCancel  context.CancelFunc
	loopCtx     context.Context
	wakeCh      chan struct{}
	wg          sync.WaitGroup
}

func (e *Engine) signalWake() {
	if e == nil || e.wakeCh == nil {
		return
	}
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) stoppedLocked() bool { return e.stopped || e.loopCtx != nil && e.loopCtx.Err() != nil }

// Serialize admission with Stop and Close. Manual runs need the same
// drain guarantee as queued work, including their final durable write.
func (e *Engine) beginWork() (context.Context, bool) {
	e.loopMu.Lock()
	defer e.loopMu.Unlock()
	if e.stoppedLocked() || e.maintenance != nil && !e.maintenance.TryRLock() {
		return nil, false
	}
	e.wg.Add(1)
	return e.baseCtx, true
}

func (e *Engine) finishWork() {
	if e.maintenance != nil {
		e.maintenance.RUnlock()
	}
	e.wg.Done()
}

func (e *Engine) spawnTracked(fn func(context.Context)) bool {
	parent, ok := e.beginWork()
	if !ok {
		return false
	}
	go func() {
		defer e.finishWork()
		fn(parent)
	}()
	return true
}

// NewEngine initializes the persistent Store and task execution Engine.
func NewEngine(cfg Config) (*Engine, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	store, err := NewStore(cfg.DataDir, cfg.Now)
	if err != nil {
		return nil, err
	}
	store.routineRunsMuted = cfg.RoutineRunsMuted
	store.scriptSource = cfg.ScriptSource
	store.checkAI = cfg.CheckAI
	store.researchTarget = cfg.ResearchTarget

	// An interrupted claim is evidence, never a reason to issue a second call.
	if _, err = store.db.Exec("UPDATE tasks SET status='paused',last_error='Interrupted research. Review the uncertain run before resuming.' WHERE status='active' AND goal_domain='research' AND next_run_at=0 AND EXISTS (SELECT 1 FROM task_runs WHERE task_id=tasks.id AND action_taken='schedule_admitted' AND status='uncertain')"); err != nil {
		store.Close()
		return nil, err
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	eng := &Engine{
		modelAccess:       cfg.ModelAccess,
		store:             store,
		now:               cfg.Now,
		researchBusy:      map[string]bool{},
		domainRunner:      cfg.DomainRunner,
		aiGovernor:        cfg.AIGovernor,
		notifyHook:        cfg.NotifyHook,
		reflectHook:       cfg.ReflectHook,
		maintenance:       cfg.Maintenance,
		isKillActive:      cfg.IsKillActive,
		isMacroWindow:     cfg.IsMacroWindow,
		readPaperExposure: cfg.ReadPaperExposure,
		subs:              make(map[uint64]chan TaskEvent),
		inFlight:          make(map[string]context.CancelFunc),
		lastEmit:          make(map[string]time.Time),
		reflecting:        make(map[string]bool),
		baseCtx:           baseCtx,
		baseCancel:        baseCancel,
		wakeCh:            make(chan struct{}, 1),
	}
	eng.activeCacheDirty.Store(true)
	store.SetMutationHook(func(deletedTaskID string, draftReceipt bool) {
		if draftReceipt {
			return
		}
		eng.mutationSeq.Add(1)
		eng.activeCacheDirty.Store(true)
		eng.signalWake()
		if deletedTaskID != "" {
			eng.runMu.Lock()
			delete(eng.lastEmit, deletedTaskID)
			eng.runMu.Unlock()
		}
	})
	eng.attachedMS.Store(cfg.Now().UnixMilli())
	return eng, nil
}

func (e *Engine) ensureActiveCounts(ctx context.Context) (int32, int32) {
	if e == nil || e.store == nil || ctx.Err() != nil {
		return 0, 0
	}
	if !e.activeCacheDirty.Load() {
		e.loopMu.Lock()
		defer e.loopMu.Unlock()
		if e.stoppedLocked() {
			return 0, 0
		}
		return e.activeCount.Load(), e.activeEventCount.Load()
	}
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return 0, 0
	}
	defer done()
	e.activeCacheMu.Lock()
	defer e.activeCacheMu.Unlock()
	if !e.activeCacheDirty.Load() {
		return e.activeCount.Load(), e.activeEventCount.Load()
	}
	seq := e.mutationSeq.Load()
	total, eventN, err := e.store.CountActiveTasks(ctx)
	if err != nil {
		return 1, 1
	}
	e.activeCount.Store(int32(total))
	e.activeEventCount.Store(int32(eventN))
	if e.mutationSeq.Load() == seq {
		e.activeCacheDirty.Store(false)
	}
	return int32(total), int32(eventN)
}

// HasActiveTasks reports whether at least one active task exists in the store.
func (e *Engine) HasActiveTasks(ctx context.Context) bool {
	total, _ := e.ensureActiveCounts(ctx)
	return total > 0
}

// HasActiveEventTasks reports whether at least one active event-listening task exists in the store.
func (e *Engine) HasActiveEventTasks(ctx context.Context) bool {
	_, eventN := e.ensureActiveCounts(ctx)
	return eventN > 0
}

// Store returns the backing SQLite Store.
func (e *Engine) Store() *Store {
	return e.store
}

// Close stops background loops, waits for in-flight runs, and closes SQLite cleanly.
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	if e.closed {
		return e.closeErr
	}
	e.closed = true
	e.stopLocked()
	e.subMu.Lock()
	e.subscribersClosed = true
	for id, ch := range e.subs {
		delete(e.subs, id)
		close(ch)
	}
	e.subMu.Unlock()
	e.runMu.Lock()
	clear(e.lastEmit)
	e.runMu.Unlock()
	if e.store != nil {
		e.closeErr = e.store.Close()
	}
	return e.closeErr
}

// Start launches the 1s scheduler tick loop until Stop() or ctx cancellation.
func (e *Engine) Start(ctx context.Context) {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	if e.closed || ctx.Err() != nil {
		return
	}
	// Join a canceled generation before reusing the scheduler or its wait group.
	if e.loopCtx != nil {
		if e.loopCtx.Err() == nil {
			return
		}
		e.stopLocked()
	}
	e.loopMu.Lock()
	if e.stopped {
		e.attachedMS.Store(e.now().UnixMilli())
		e.stopped = false
		e.baseCtx, e.baseCancel = context.WithCancel(context.Background())
	}
	lCtx, cancel := context.WithCancel(ctx)
	e.loopCtx, e.loopCancel = lCtx, cancel
	// Include tracked work admitted before Start. Capture this generation only.
	context.AfterFunc(lCtx, e.baseCancel)
	e.wg.Add(1)
	e.loopMu.Unlock()

	go func() {
		defer e.wg.Done()
		for {
			if !e.HasActiveTasks(lCtx) {
				select {
				case <-lCtx.Done():
					return
				case <-e.wakeCh:
					continue
				}
			}
			e.Tick(lCtx)
			ticker := time.NewTicker(time.Second)
		activeLoop:
			for e.HasActiveTasks(lCtx) {
				select {
				case <-lCtx.Done():
					ticker.Stop()
					return
				case <-e.wakeCh:
					e.Tick(lCtx)
				case <-ticker.C:
					e.Tick(lCtx)
					if !e.HasActiveTasks(lCtx) {
						break activeLoop
					}
				}
			}
			ticker.Stop()
		}
	}()
}

// Stop stops the scheduler loop and cancels any active runs cleanly.
func (e *Engine) Stop() {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	if !e.closed {
		e.stopLocked()
	}
}

// Serialize the entire drain with Start so a new generation cannot add
// workers to the wait group while the previous one is stopping.
func (e *Engine) stopLocked() {
	e.loopMu.Lock()
	e.stopped = true
	cancel := e.loopCancel
	e.loopCancel = nil
	e.loopCtx = nil
	baseCancel := e.baseCancel
	e.loopMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if baseCancel != nil {
		baseCancel()
	}
	e.runMu.Lock()
	for id, fn := range e.inFlight {
		fn()
		delete(e.inFlight, id)
	}
	e.runMu.Unlock()
	e.wg.Wait()
}

// Subscribe registers a listener for live task lifecycle, run, and log events.
func (e *Engine) Subscribe() (<-chan TaskEvent, func()) {
	ch := make(chan TaskEvent, 64)
	e.subMu.Lock()
	if e.subscribersClosed {
		close(ch)
		e.subMu.Unlock()
		return ch, func() {}
	}
	e.subID++
	id := e.subID
	e.subs[id] = ch
	e.subMu.Unlock()
	return ch, func() {
		e.subMu.Lock()
		if cur, ok := e.subs[id]; ok {
			delete(e.subs, id)
			close(cur)
		}
		e.subMu.Unlock()
	}
}

// PublishEvent broadcasts a live TaskEvent to all active stream subscribers.
func (e *Engine) PublishEvent(ev TaskEvent) {
	e.publish(ev)
}

func (e *Engine) publish(ev TaskEvent) {
	if ev.Timestamp == 0 {
		ev.Timestamp = e.now().Unix()
	}
	e.subMu.Lock()
	for _, ch := range e.subs {
		select {
		case ch <- ev:
		default:
			latest := ev
			select {
			case <-ch:
				latest.Gap = true
			default:
			}
			select {
			case ch <- latest:
			default:
			}
		}
	}
	e.subMu.Unlock()
}

func (e *Engine) killBlocked(ctx context.Context) bool {
	if e.killed.Load() {
		return true
	}
	if e.isKillActive != nil && e.isKillActive(ctx) {
		return true
	}
	return false
}

// CreateTask creates a validated task (always Draft if createdVia is chat or mcp).
func (e *Engine) CreateTask(ctx context.Context, in Task) (Task, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return Task{}, err
	}
	defer done()
	if (in.CreatedVia == "chat" || in.CreatedVia == "mcp") && in.GoalDomain != GoalMining {
		in.ApprovalPolicy = ApprovalManual
		in.ExecutionBinding.AccountID = ""
		in.ExecutionBinding.WalletHandle = ""
		in.ExecutionBinding.NotificationChannels = nil
	}
	if in.CreatedVia == "chat" || in.CreatedVia == "mcp" || in.CreatedVia == "telegram" {
		in.Status = StatusDraft
	}
	t, err := e.store.CreateTask(ctx, in)
	if err != nil {
		return Task{}, err
	}
	e.publish(TaskEvent{Event: "task.updated", TaskID: t.ID, Task: &t})
	return t, nil
}

// InstantiateTemplate creates a task from a seeded or user-defined template ID.
func (e *Engine) InstantiateTemplate(ctx context.Context, templateID string, overrides Task) (Task, error) {
	def, err := e.PrepareTemplate(ctx, templateID, overrides)
	if err != nil {
		return Task{}, err
	}
	return e.CreateTask(ctx, def)
}

// PrepareTemplate produces the exact definition used for owner authentication and creation.
func (e *Engine) PrepareTemplate(ctx context.Context, templateID string, overrides Task) (Task, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return Task{}, err
	}
	defer done()
	tpl, err := e.store.GetTemplate(ctx, templateID)
	if err != nil {
		return Task{}, err
	}
	def := tpl.DefaultTask
	def.TemplateID = tpl.ID
	if strings.TrimSpace(overrides.Name) != "" {
		def.Name = overrides.Name
	}
	if overrides.GoalObjective != "" {
		def.GoalObjective = overrides.GoalObjective
	}
	if overrides.ScheduleKind != "" {
		def.ScheduleKind = overrides.ScheduleKind
		def.ScheduleSpec = overrides.ScheduleSpec
	}
	if overrides.ExecMode != "" {
		def.ExecMode = overrides.ExecMode
	}
	if overrides.ApprovalPolicy != "" {
		def.ApprovalPolicy = overrides.ApprovalPolicy
	}
	if overrides.ExecutionBinding.WalletHandle != "" || overrides.ExecutionBinding.AccountID != "" || overrides.ExecutionBinding.Venue != "" || overrides.ExecutionBinding.Symbol != "" {
		def.ExecutionBinding = overrides.ExecutionBinding
	}
	if overrides.Attachments.PersonaID != "" {
		def.Attachments.PersonaID = overrides.Attachments.PersonaID
	}
	if len(overrides.Attachments.SkillIDs) > 0 {
		def.Attachments.SkillIDs = overrides.Attachments.SkillIDs
	}
	if overrides.Attachments.StrategyID != "" {
		def.Attachments.StrategyID = overrides.Attachments.StrategyID
	}
	if overrides.Attachments.ScriptID != "" {
		def.Attachments.ScriptID = overrides.Attachments.ScriptID
	}
	if overrides.Attachments.AIProvider != "" {
		def.Attachments.AIProvider = overrides.Attachments.AIProvider
		def.Attachments.AIModel = overrides.Attachments.AIModel
	}
	if overrides.WorkflowGraph != nil {
		def.WorkflowGraph = overrides.WorkflowGraph
	}
	if overrides.Constraints != (TaskConstraints{}) {
		def.Constraints = overrides.Constraints
	}
	if overrides.CreatedVia != "" {
		def.CreatedVia = overrides.CreatedVia
	}
	if overrides.Tainted || def.Tainted {
		def.Tainted = true
		def.ApprovalPolicy = ApprovalManual
	}
	if overrides.Status != "" {
		def.Status = overrides.Status
	} else {
		def.Status = StatusDraft
	}
	return def, nil
}

// Activate transitions a task to active unless kill switch is asserted.
func (e *Engine) Activate(ctx context.Context, id string) (Task, error) {
	return e.transition(ctx, id, StatusActive, "", nil)
}

func (e *Engine) Pause(ctx context.Context, id, reason string) (Task, error) {
	return e.transition(ctx, id, StatusPaused, reason, nil)
}

// PauseTrading applies a breaker to every active trading task, independent
// of dashboard pagination. A replaced or stopped task must not be overwritten.
func (e *Engine) PauseTrading(ctx context.Context, reason string) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	active, err := e.store.listMatchingTasks(ctx, TaskFilter{GoalDomain: GoalTrading, Status: StatusActive})
	if err != nil {
		return err
	}
	var first error
	for _, task := range active {
		if err := ctx.Err(); err != nil {
			return err
		}
		reviewed := Control{Status: task.Status, Policy: ComputeTaskPolicyHash(task)}
		paused, err := e.transition(ctx, task.ID, StatusPaused, reason, &reviewed)
		if err == nil {
			_, err = e.store.AddLesson(ctx, TaskLesson{TaskID: paused.ID, Category: "risk", Severity: "critical", Lesson: "Auto-paused by Portfolio Drawdown Circuit Breaker: " + reason, RevisionVersion: paused.ActiveRevision})
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (e *Engine) StopTask(ctx context.Context, id, reason string) (Task, error) {
	return e.transition(ctx, id, StatusStopped, reason, nil)
}

// Persist the checked transition before cancellation so a stale review
// cannot interrupt a replacement deployment.
func (e *Engine) transition(ctx context.Context, id string, status TaskStatus, reason string, reviewed *Control) (Task, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return Task{}, err
	}
	defer done()
	if status == StatusActive && e.killBlocked(ctx) {
		return Task{}, errors.New("kill switch active; cannot activate task")
	}
	t, err := e.store.setTaskStatus(ctx, id, status, reason, reviewed)
	if err != nil {
		return Task{}, err
	}
	level, msg := "info", "Task activated"
	if status != StatusActive {
		e.cancelTaskRuns(id)
		msg = "Task paused"
		if strings.TrimSpace(reason) != "" {
			msg += ": " + strings.TrimSpace(reason)
		}
		if status == StatusStopped {
			e.runMu.Lock()
			delete(e.lastEmit, id)
			e.runMu.Unlock()
			level, msg = "warn", "Task stopped"
		}
	}
	_, _ = e.store.AppendLog(ctx, TaskLog{TaskID: t.ID, Level: level, Stage: "lifecycle", Message: msg})
	e.publish(TaskEvent{Event: "task.updated", TaskID: t.ID, Task: &t})
	return t, nil
}

// KillAll halts every active/paused task immediately.
func (e *Engine) KillAll(ctx context.Context, reason, actor string) ([]string, error) {
	e.killed.Store(true)
	e.runMu.Lock()
	for id, fn := range e.inFlight {
		fn()
		delete(e.inFlight, id)
	}
	clear(e.lastEmit)
	e.runMu.Unlock()
	if strings.TrimSpace(reason) == "" {
		reason = "emergency kill switch"
	}
	ids, err := e.store.killAllTasks(ctx, reason, actor, randomHexID("stop-"))
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		_, _ = e.store.AppendLog(ctx, TaskLog{TaskID: id, Level: "error", Stage: "kill_switch", Message: "Killed: " + reason})
	}
	e.publish(TaskEvent{Event: TasksKilled, Reason: reason})
	return ids, nil
}

func (e *Engine) cancelTaskRuns(taskID string) {
	e.runMu.Lock()
	for runID, fn := range e.inFlight {
		if strings.HasPrefix(runID, taskID+":") {
			fn()
			delete(e.inFlight, runID)
		}
	}
	e.runMu.Unlock()
}

// A clean, empty cache needs no generation context. Count refresh, policy
// checks and queue admission must all finish before Stop can return.
func (e *Engine) beginAdmission(ctx context.Context, eventOnly bool) (context.Context, func()) {
	if e == nil || ctx.Err() != nil {
		return nil, nil
	}
	count := &e.activeCount
	if eventOnly {
		count = &e.activeEventCount
	}
	if !e.activeCacheDirty.Load() && count.Load() == 0 {
		return nil, nil
	}
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return nil, nil
	}
	total, events := e.ensureActiveCounts(ctx)
	if total == 0 || eventOnly && events == 0 || ctx.Err() != nil || e.killBlocked(ctx) || ctx.Err() != nil {
		done()
		return nil, nil
	}
	return ctx, done
}

// Tick advances scheduled due tasks and enforces expiry constraints.
func (e *Engine) Tick(ctx context.Context) {
	ctx, done := e.beginAdmission(ctx, false)
	if done == nil {
		return
	}
	defer done()
	tasks, err := e.store.scheduledTasks(ctx)
	if err != nil {
		return
	}
	nowUnix := e.now().Unix()
	for _, t := range tasks {
		if t.Constraints.ExpiresAt > 0 && nowUnix >= t.Constraints.ExpiresAt {
			_, _ = e.transition(ctx, t.ID, StatusStopped, "task expired", &Control{Status: t.Status, Policy: ComputeTaskPolicyHash(t)})
			continue
		}
		if t.NextRunAt > 0 && nowUnix >= t.NextRunAt {
			// Skip already-running tasks (prevents 1s duplicate concurrent spawns on runs > 1s).
			e.runMu.Lock()
			busy := e.hasInFlightLocked(t.ID)
			if !busy {
				e.inFlight[t.ID] = func() {}
			}
			e.runMu.Unlock()
			if busy {
				continue
			}
			taskCopy := t
			if !e.spawnTracked(func(runCtx context.Context) {
				defer func() {
					e.runMu.Lock()
					delete(e.inFlight, taskCopy.ID)
					e.runMu.Unlock()
				}()
				_, _ = e.RunTaskNow(runCtx, taskCopy.ID, RunInput{TriggerSource: "scheduler", queuedAt: taskCopy.NextRunAt, queuedPolicy: ComputeTaskPolicyHash(taskCopy)})
			}) {
				e.runMu.Lock()
				delete(e.inFlight, taskCopy.ID)
				e.runMu.Unlock()
			}
		}
	}
}

func (e *Engine) hasInFlightLocked(taskID string) bool {
	prefix := taskID + ":"
	for flightKey := range e.inFlight {
		if flightKey == taskID || strings.HasPrefix(flightKey, prefix) {
			return true
		}
	}
	return false
}

// EmitEvent evaluates active event-scheduled and event-filtered continuous tasks matching topic,
// enforces in-flight and cooldown deduplication, and returns the count of dispatched async runs.
func (e *Engine) EmitEvent(ctx context.Context, topic, payloadJSON string) int {
	// Only these local adapters accept raw payloads. Market and Intel use
	// Observe, while execution evidence must enter through the fill receiver.
	topic = strings.TrimSpace(topic)
	if topic != "webhook.tradingview" && !strings.HasPrefix(topic, "mining.") {
		return 0
	}
	if topic == "mining.round.opened" {
		var ev struct {
			Event, Cluster, ProgramID, LedgerID string
			RoundSlot                           int64
		}
		if json.Unmarshal([]byte(payloadJSON), &ev) != nil || ev.RoundSlot <= 0 || (ev.Event != "" && ev.Event != "round.opened") {
			return 0
		}
		// A round may be observed by many wallets. Each task has its own
		// binding and its own durable claim, independent of the event timestamp.
		return e.emit(ctx, topic, payloadJSON, "round:"+ev.Cluster+":"+ev.ProgramID+":"+ev.LedgerID, ev.RoundSlot)
	}
	return e.emit(ctx, topic, payloadJSON, "", 0)
}

// Observation identifies one source delivery, shared by all of its topic aliases.
// Observations cannot stand in for verified fills or privileged commands.
type Observation struct {
	Topic, Source string
	Timestamp     int64
	Payload       json.RawMessage
}

func (e *Engine) Observe(ctx context.Context, ev Observation) int {
	var prefix string
	switch ev.Topic {
	case "market.candle", "market.trade", "market.drawing", "market.liquidation", "market.funding_spike", "market.composite", "market.tick":
		prefix = "market:"
	case "prediction.odds_shift", "world.prediction", "world.urgent", "news.fast":
		prefix = "intel:"
	case "wallet.watch.activity":
		prefix = "watch:"
	default:
		return 0
	}
	payload := bytes.TrimSpace(ev.Payload)
	if ev.Timestamp <= 0 || !strings.HasPrefix(ev.Source, prefix) || strings.HasSuffix(ev.Source, ":") || len(payload) == 0 || payload[0] != '{' || !json.Valid(payload) {
		return 0
	}
	return e.emit(ctx, ev.Topic, string(ev.Payload), ev.Source, ev.Timestamp)
}

func (e *Engine) emit(ctx context.Context, topic, payloadJSON, source string, stamp int64) int {
	ctx, done := e.beginAdmission(ctx, true)
	if done == nil {
		return 0
	}
	defer done()
	tasks, err := e.store.scheduledTasks(ctx)
	if err != nil {
		return 0
	}
	nowTime := e.now()
	nowUnix := nowTime.Unix()
	dispatched := 0
	for _, t := range tasks {
		if !t.subscribesTo(topic) {
			continue
		}
		if t.Constraints.MaxRuns > 0 && t.RunCount >= t.Constraints.MaxRuns {
			continue
		}
		if t.Constraints.ExpiresAt > 0 && nowUnix >= t.Constraints.ExpiresAt {
			continue
		}

		e.runMu.Lock()
		if e.hasInFlightLocked(t.ID) {
			e.runMu.Unlock()
			continue
		}
		cooldownSec := t.Constraints.CooldownSec
		// Guard high-frequency market.tick event tasks from firing continuously when CooldownSec is unset.
		if cooldownSec <= 0 && topic == "market.tick" {
			cooldownSec = 15
		}
		if cooldownSec > 0 {
			cd := time.Duration(cooldownSec) * time.Second
			if prev, ok := e.lastEmit[t.ID]; ok && nowTime.Sub(prev) < cd {
				e.runMu.Unlock()
				continue
			}
			if t.LastRunAt > 0 && nowUnix-t.LastRunAt < cooldownSec {
				e.runMu.Unlock()
				continue
			}
		}
		if source != "" {
			// Store mutations may call back into runMu. Never hold it during I/O.
			e.runMu.Unlock()
			claimed, err := e.store.ClaimTaskSignal(ctx, t.ID, "@source:"+source, stamp, "event")
			if err != nil || !claimed {
				continue
			}
			e.runMu.Lock()
			if e.hasInFlightLocked(t.ID) {
				e.runMu.Unlock()
				continue
			}
			if prev, ok := e.lastEmit[t.ID]; ok && cooldownSec > 0 && nowTime.Sub(prev) < time.Duration(cooldownSec)*time.Second {
				e.runMu.Unlock()
				continue
			}
		}
		if e.lastEmit == nil {
			e.lastEmit = make(map[string]time.Time)
		}
		e.lastEmit[t.ID] = nowTime
		e.runMu.Unlock()

		taskID := t.ID
		queuedPolicy := ComputeTaskPolicyHash(t)
		if e.spawnTracked(func(runCtx context.Context) {
			_, _ = e.RunTaskNow(runCtx, taskID, RunInput{
				TriggerSource:    "event:" + topic,
				queuedPolicy:     queuedPolicy,
				EventTopic:       topic,
				EventPayloadJSON: payloadJSON,
			})
		}) {
			dispatched++
		}
	}
	return dispatched
}

// Bind synchronous work to both caller cancellation and the current engine generation.
func (e *Engine) workContext(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	parent, ok := e.beginWork()
	if !ok {
		return nil, nil, errors.New("tasks stopped")
	}
	ctx, cancel := context.WithCancel(ctx)
	detach := context.AfterFunc(parent, cancel)
	return ctx, func() { detach(); cancel(); e.finishWork() }, nil
}

// Admission and approval claims use the same exposure and cost limits.
// A delayed review may decline an order but must not pause a replacement deployment.
func (e *Engine) checkRunRisk(ctx context.Context, t Task, nowTime time.Time, pause bool) error {
	var err error
	pauseRisk := func(reason string) error {
		if !pause {
			return errors.New(reason)
		}
		_, _ = e.Pause(ctx, t.ID, reason)
		_, _ = e.store.AddLesson(ctx, TaskLesson{TaskID: t.ID, Category: "risk", Severity: "critical", Lesson: "Auto-paused: " + reason, RevisionVersion: t.ActiveRevision})
		return errors.New(reason)
	}

	var exposure PaperExposure
	if t.GoalDomain == GoalTrading && (t.Constraints.DailyLossCapUSD > 0 || t.ReflectionPolicy.MaxDrawdownPct > 0) {
		if e.readPaperExposure == nil {
			return errors.New("paper exposure unavailable: missing reader")
		}
		exposure, err = e.readPaperExposure(ctx, t.ID)
		if err != nil {
			return fmt.Errorf("paper exposure unavailable: %w", err)
		}
		if exposure.TaskID != t.ID || exposure.AsOf.Before(nowTime) || exposure.AsOf.After(e.now()) ||
			!(exposure.OpenLossUSD >= 0) || math.IsInf(exposure.OpenLossUSD, 0) ||
			!(exposure.InitialCapitalUSD > 0) || math.IsInf(exposure.InitialCapitalUSD, 0) {
			return errors.New("paper exposure unavailable: invalid observation")
		}
	}
	if t.Constraints.DailyLossCapUSD > 0 {
		dayStart := time.Date(nowTime.Year(), nowTime.Month(), nowTime.Day(), 0, 0, 0, 0, time.UTC).Unix()
		dailyLossMicro, lErr := e.store.DailyLossMicroUSD(ctx, t.ID, dayStart)
		if lErr != nil {
			return fmt.Errorf("daily loss cap verification failed (fail-closed): %w", lErr)
		}
		capMicro := int64(t.Constraints.DailyLossCapUSD * 1_000_000)
		if dailyLossMicro >= capMicro || exposure.OpenLossUSD >= float64(capMicro-dailyLossMicro)/1e6 {
			reason := fmt.Sprintf("daily loss cap reached ($%.2f / $%.2f)", float64(dailyLossMicro)/1e6, t.Constraints.DailyLossCapUSD)
			if exposure.OpenLossUSD > 0 {
				reason = fmt.Sprintf("realized+unrealized loss $%.2f reached daily cap $%.2f", float64(dailyLossMicro)/1e6+exposure.OpenLossUSD, t.Constraints.DailyLossCapUSD)
			}
			return pauseRisk(reason)
		}
	}
	if t.Constraints.MaxSpendUSD > 0 {
		spentMicro, sErr := e.store.CumulativeCostMicroUSD(ctx, t.ID)
		if sErr != nil {
			return fmt.Errorf("max spend cap verification failed (fail-closed): %w", sErr)
		}
		capMicro := int64(t.Constraints.MaxSpendUSD * 1_000_000)
		if spentMicro >= capMicro {
			reason := fmt.Sprintf("max spend cap reached ($%.2f / $%.2f)", float64(spentMicro)/1e6, t.Constraints.MaxSpendUSD)
			return pauseRisk(reason)
		}
	}

	if limit := t.ReflectionPolicy.MaxDrawdownPct; limit > 0 && exposure.InitialCapitalUSD > 0 {
		if dd := 100 * exposure.OpenLossUSD / exposure.InitialCapitalUSD; dd >= limit {
			reason := fmt.Sprintf("open drawdown %.2f%% reached limit %.2f%%", dd, limit)
			return pauseRisk(reason)
		}
	}

	return nil
}

// RunTaskNow executes a task synchronously and persists its run and telemetry.
func (e *Engine) RunTaskNow(ctx context.Context, id string, input RunInput) (TaskRun, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return TaskRun{}, err
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return TaskRun{}, err
	}
	if e.killBlocked(ctx) {
		return TaskRun{}, errors.New("kill switch active; execution refused")
	}
	t, err := e.store.GetTask(ctx, id)
	if err != nil {
		return TaskRun{}, err
	}
	research := t.ResearchGraph()
	if (input.ExamplePolicy != "" || input.ExampleTarget != nil) && (!input.matchesExample(t) || input.ExampleTarget == nil) {
		return TaskRun{}, errors.New("review the manual example again")
	}
	if research {
		if err := t.CheckResearchGraph(); err != nil {
			if input.TriggerSource == "scheduler" && t.Status == StatusActive {
				e.pauseDeployment(t, err)
			}
			return TaskRun{}, err
		}
		if e.domainRunner == nil {
			return TaskRun{}, errors.New("research workflow runner unavailable")
		}
	}
	if t.GoalDomain != GoalMining {
		if research && ((input.TriggerSource != "manual" && input.TriggerSource != "scheduler") || input.ParentRunID != "" || input.Depth != 0 || input.EventPayloadJSON != "" || input.ParentOutputJSON != "") {
			return TaskRun{}, errors.New("AI research requires a manual or scheduled run")
		}
		if (t.Status == StatusActive || t.Imported()) && t.runLimitReached() {
			return TaskRun{}, errors.New("task run limit reached")
		}
		if t.HasLiveWalletBinding() && (t.Status != StatusActive || t.Attachments.GrantID == "") {
			return TaskRun{}, errors.New("live task requires an active grant")
		}
		if err := e.CheckDeployment(ctx, t); err != nil {
			if ctx.Err() == nil && t.Status == StatusActive && input.queuedPolicy != "" && input.queuedPolicy == ComputeTaskPolicyHash(t) {
				e.pauseDeployment(t, err)
			}
			return TaskRun{}, err
		}
		if input.TriggerSource == "scheduler" || strings.HasPrefix(input.TriggerSource, "event:") || strings.HasPrefix(input.TriggerSource, "webhook:") {
			if t.Status != StatusActive || input.queuedPolicy != ComputeTaskPolicyHash(t) || t.Attachments.GrantID == "" {
				return TaskRun{}, errors.New("scheduled task changed or is no longer active")
			}
		}
		if strings.HasPrefix(input.TriggerSource, "webhook:") && !t.subscribesTo(input.EventTopic) {
			return TaskRun{}, errors.New("task is not subscribed to this webhook")
		}

	}
	if input.TriggerSource == "agent_approved" && (t.Status != StatusActive || t.HasLiveWalletBinding() || t.NeedsOwnerStepUpToActivate() || input.queuedPolicy == "" || input.queuedPolicy != ComputeTaskPolicyHash(t)) {
		return TaskRun{}, errors.New("task changed or requires owner step-up in the Tasks panel")
	}
	if (t.Imported() || input.reviewedPolicy != "") && (!t.Imported() || input.reviewedPolicy == "" || input.reviewedPolicy != ComputeTaskPolicyHash(t) || t.Status != StatusDraft || t.HasLiveWalletBinding() || t.ApprovalPolicy != ApprovalManual) {
		return TaskRun{}, errors.New("review and replay the current imported draft before running Paper")
	}
	if strings.HasPrefix(input.TriggerSource, "dag:") {
		parentID := strings.TrimPrefix(input.TriggerSource, "dag:")
		parent, err := e.store.GetTask(ctx, parentID)
		if err != nil || parent.Status != StatusActive || t.Status != StatusActive || e.CheckDeployment(ctx, parent) != nil || input.queuedPolicy != ComputeTaskPolicyHash(t) || input.parentPolicy != ComputeTaskPolicyHash(parent) || CheckChildPrivilege(parent, t) != nil || parent.Tainted && !t.Tainted {
			return TaskRun{}, errors.New("linked task permission changed")
		}
		edges, err := e.store.ListEdges(ctx, parentID)
		found := false
		for _, edge := range edges {
			if edge.ID == input.edgeID && edge.ChildTaskID == t.ID && edge.ParentTaskID == parentID {
				found = true
				break
			}
		}
		if err != nil || !found {
			return TaskRun{}, errors.New("task link no longer authorized")
		}
	}
	if input.fillRunID != "" && (t.Status != StatusActive || t.ActiveRevision != input.fillRevision || !matchesEventFilter(t.ScheduleSpec.EventFilter, "trade.fill")) {
		return TaskRun{}, errors.New("fill subscription changed before execution")
	}
	if err := t.validateExecutionTarget(); err != nil {
		return TaskRun{}, err
	}
	if t.Status == StatusKilled {
		return TaskRun{}, errors.New("task is killed")
	}
	if t.GoalDomain == GoalMining && t.ApprovalPolicy == ApprovalAuto && t.Status != StatusActive {
		return TaskRun{}, errors.New("automatic mining task is not active")
	}
	if t.Tainted && (t.HasLiveWalletBinding() || t.ApprovalPolicy == ApprovalAuto) {
		reason := "tainted task blocked from live or autonomous execution until reviewed"
		if input.TriggerSource == "scheduler" && t.Status == StatusActive {
			_, _ = e.Pause(context.Background(), t.ID, reason)
		}
		return TaskRun{}, errors.New(reason)
	}

	nowTime := e.now().UTC()
	if err := e.checkRunRisk(ctx, t, nowTime, true); err != nil {
		return TaskRun{}, err
	}
	if input.TriggerSource == "" {
		input.TriggerSource = "manual"
	}

	scheduledResearch := research && input.TriggerSource == "scheduler"
	if research {
		if scheduledResearch {
			if err := e.store.checkResearchGrant(t); err != nil {
				e.pauseDeployment(t, err)
				return TaskRun{}, err
			}
		} else if t.Status != StatusDraft {
			return TaskRun{}, errors.New("only a draft can run manually, review and activate a paused schedule")
		}
		if !scheduledResearch {
			target := input.ExampleTarget
			scope, err := e.store.researchRoutes(t, target)
			if err != nil {
				return TaskRun{}, err
			}
			policy := ComputeTaskPolicyHash(t)
			input.researchLease = func(c context.Context) error {
				current, err := e.store.GetTask(c, t.ID)
				if err != nil || current.Status != StatusDraft || policy == "" || ComputeTaskPolicyHash(current) != policy || current.expired(e.now().Unix()) {
					return errors.New("research draft changed or expired, review again")
				}
				if now, err := e.store.researchRoutes(current, target); err != nil || now != scope {
					return errors.New("research route changed")
				}
				return c.Err()
			}
		}
		release, err := e.reserveResearch(t)
		if err != nil {
			return TaskRun{}, err
		}
		defer release()
	}
	runID := input.fillRunID
	if t.GoalDomain != GoalMining && input.TriggerSource == "scheduler" {

		runID, err = e.store.admitTrigger(ctx, t, "schedule:"+input.queuedPolicy, input.queuedAt, "", true)
		if err != nil {
			if scheduledResearch && errors.Is(err, errResearchQuota) {
				e.pauseDeployment(t, err)
			}
			return TaskRun{}, err
		}
		if runID == "" {
			return TaskRun{}, errors.New("scheduled interval already claimed")
		}
	}
	admitted := runID != ""
	if runID == "" {
		runID = randomHexID("run_")
	}
	if (t.GoalDomain == GoalTrading || t.GoalDomain == GoalNews) && e.isMacroWindow != nil {
		mg := t.Constraints.EffectiveMacroGuard()
		if mg.Enabled {
			blocked, detail := e.isMacroWindow(ctx, mg.PreEventMin, mg.PostEventMin, mg.Impacts)
			if blocked {
				cleanDetail := strings.TrimSpace(detail)
				switch mg.Action {
				case "reduce_size":
					input.MacroGuardActive = true
					input.MacroGuardAction = "reduce_size"
					input.MacroSizeMultiplier = mg.SizeMultiplier
					input.MacroEventDetail = cleanDetail
				case "switch_regime":
					input.MacroGuardActive = true
					input.MacroGuardAction = "switch_regime"
					input.MacroRegimeOverride = mg.RegimeTarget
					input.MacroEventDetail = cleanDetail
				default: // "pause"
					nowSec := nowTime.Unix()
					summary := "Macro Auto-Guard paused execution"
					if cleanDetail != "" {
						summary = "Macro Auto-Guard paused execution: " + cleanDetail
					}
					run := TaskRun{
						ID:              runID,
						TaskID:          t.ID,
						ParentRunID:     input.ParentRunID,
						TriggerSource:   input.TriggerSource,
						ExecMode:        t.ExecMode,
						Status:          "skipped",
						Tainted:         t.Tainted,
						StartedAt:       nowSec,
						FinishedAt:      nowSec,
						DurationMs:      0,
						OutcomeKind:     "neutral",
						RevisionVersion: t.ActiveRevision,
						ActionTaken:     "macro_risk_gate",
						DecisionSummary: summary,
					}
					updatedTask, recErr := e.store.recordRun(context.Background(), run, 0, admitted, &t)
					if errors.Is(recErr, errRunReplaced) {
						return run, recErr
					}
					if recErr != nil {
						run.Status = "uncertain"
						return run, recErr
					}
					e.publish(TaskEvent{Event: RunCompleted, TaskID: t.ID, Task: &updatedTask, Run: &run})
					logEntry, _ := e.store.AppendLog(context.Background(), TaskLog{
						TaskID:  t.ID,
						RunID:   runID,
						Seq:     1,
						Level:   "warn",
						Stage:   "risk_gate",
						Message: summary,
					})
					e.publish(TaskEvent{Event: "task.log", TaskID: t.ID, Log: &logEntry})
					if !research && !t.Imported() && e.notifyHook != nil {
						e.notifyHook(context.Background(), t, run)
					}
					return run, nil
				}
			}
		}
	}

	flightKey := t.ID + ":" + runID
	duration := 45 * time.Second
	if scheduledResearch {
		duration = min(duration, time.Unix(t.Constraints.ExpiresAt, 0).Sub(e.now()))
		if t.intelRead() {
			var claimed atomic.Bool
			input.intelClaim = func(id string) bool { return id == runID && claimed.CompareAndSwap(false, true) }
		}
		input.researchLease = func(c context.Context) error {
			if err := c.Err(); err != nil {
				return err
			}
			current, err := e.ActiveGrant(c, t.ID, t.PolicyHash)
			if err != nil {
				return err
			}
			return e.store.checkResearchGrant(current)
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, duration)
	e.runMu.Lock()
	e.inFlight[flightKey] = cancel
	e.runMu.Unlock()
	defer func() {
		cancel()
		e.runMu.Lock()
		delete(e.inFlight, flightKey)
		e.runMu.Unlock()
	}()

	// Risk and macro reads may have blocked while the owner revoked the task.
	if t.Imported() {
		if e.killBlocked(runCtx) {
			return TaskRun{}, errors.New("kill switch active; execution refused")
		}
		if err = e.store.admitPaper(runCtx, t, runID, input.ParentRunID); err != nil {
			return TaskRun{}, err
		}
		admitted = true
	} else if t.GoalDomain != GoalMining && t.Status == StatusActive {
		if _, err = e.ActiveGrant(runCtx, t.ID, ComputeTaskPolicyHash(t)); err != nil {
			if !admitted {
				return TaskRun{}, err
			}
			run := TaskRun{ID: runID, TaskID: t.ID, TriggerSource: input.TriggerSource, ExecMode: t.ExecMode, Status: "skipped", RevisionVersion: t.ActiveRevision, StartedAt: nowTime.Unix(), FinishedAt: e.now().Unix(), DecisionSummary: err.Error()}
			_, saveErr := e.store.recordRun(context.WithoutCancel(ctx), run, 0, true, &t)
			return run, errors.Join(err, saveErr)
		}
	}
	started := e.now()
	input.RunID = runID
	e.publish(TaskEvent{Event: "task.run.started", TaskID: t.ID, Task: &t, Reason: input.TriggerSource})
	startLog := &TaskLog{
		TaskID: t.ID, RunID: runID, Seq: 1, Timestamp: started.Unix(),
		Level: "info", Stage: string(t.ExecMode),
		Message: fmt.Sprintf("Started %s (%s)", t.Name, input.TriggerSource),
	}
	persistStart := func() {
		if startLog != nil {
			_, _ = e.store.AppendLog(ctx, *startLog)
			startLog = nil
		}
	}
	if admitted || !t.manualObservation(input.TriggerSource) {
		persistStart()
	}

	var out RunOutput
	var runErr error
	var updatedHybridAt int64

	// Research always runs through the graph, never the general AI governor.
	switch {
	case research:
		out, runErr = e.domainRunner(runCtx, t, input)
	case t.ExecMode == ExecStandalone:
		// Strict guarantee: Standalone NEVER calls AIGovernor.
		if e.domainRunner != nil {
			out, runErr = e.domainRunner(runCtx, t, input)
		} else {
			out = RunOutput{Status: "completed", ActionTaken: "standalone_eval", DecisionSummary: "Deterministic task check completed"}
		}

	case t.ExecMode == ExecHybrid:
		if e.domainRunner != nil {
			out, runErr = e.domainRunner(runCtx, t, input)
		}
		graphRanGovernor := false
		if t.WorkflowGraph != nil {
			for _, n := range t.WorkflowGraph.Nodes {
				if n.Kind == NodeKindAIGovernor {
					graphRanGovernor = true
					break
				}
			}
		}
		cadence := t.Attachments.HybridCadenceSec
		if cadence <= 0 {
			cadence = 300
		}
		needGov := runErr == nil && !graphRanGovernor && (out.RequestGovernor || t.LastHybridAt == 0 || started.Unix()-t.LastHybridAt >= cadence)
		if graphRanGovernor && runErr == nil {
			updatedHybridAt = started.Unix()
		}
		if needGov && e.aiGovernor != nil {
			persistStart() // Hybrid observations can still request a model.
			personas, skills := e.resolveAttachments(ctx, t)
			govOut, gErr := e.aiGovernor(runCtx, t, personas, skills, out, input)
			if gErr != nil {
				runErr = gErr
			} else {
				updatedHybridAt = started.Unix()
				out.TokensIn += govOut.TokensIn
				out.TokensOut += govOut.TokensOut
				out.CostMicroUSD += govOut.CostMicroUSD
				if govOut.DecisionSummary != "" {
					out.DecisionSummary = govOut.DecisionSummary
				}
				if govOut.ActionTaken != "" {
					out.ActionTaken = govOut.ActionTaken
				}
				if govOut.SignalEmitted {
					out.SignalEmitted = true
				}
				if govOut.ThresholdHit {
					out.ThresholdHit = true
				}
				if govOut.ResultJSON != "" {
					out.ResultJSON = mergeResultJSON(out.ResultJSON, govOut.ResultJSON)
				}
				out.RecommendPause = govOut.RecommendPause
				out.PauseReason = govOut.PauseReason
			}
		}

	case t.ExecMode == ExecAI:
		if e.aiGovernor != nil {
			personas, skills := e.resolveAttachments(ctx, t)
			out, runErr = e.aiGovernor(runCtx, t, personas, skills, RunOutput{}, input)
		} else {
			runErr = errors.New("AI governor unavailable")
		}
	}

	if research {
		if err := input.CheckResearchLease(runCtx); err != nil {
			out = RunOutput{}
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				runErr = errors.New("research deadline expired")
			} else {
				runErr = errors.New("research cancelled, expired or revoked")
			}
		}
	}
	finished := e.now()
	runStatus := "completed"
	errStr := ""
	if runErr != nil {
		runStatus = "failed"
		if out.Status == "uncertain" {
			runStatus = "uncertain"
		}
		errStr = runErr.Error()
	} else if out.Status != "" {
		runStatus = out.Status
	}

	run := TaskRun{
		ID:              runID,
		TaskID:          t.ID,
		ParentRunID:     input.ParentRunID,
		TriggerSource:   input.TriggerSource,
		ExecMode:        t.ExecMode,
		Status:          runStatus,
		Tainted:         t.Tainted,
		StartedAt:       started.Unix(),
		FinishedAt:      finished.Unix(),
		DurationMs:      finished.Sub(started).Milliseconds(),
		TokensIn:        out.TokensIn,
		TokensOut:       out.TokensOut,
		CostMicroUSD:    out.CostMicroUSD,
		PnLMicroUSD:     out.PnLMicroUSD,
		SatEarnedAtoms:  out.SatEarnedAtoms,
		OutcomeKind:     out.OutcomeKind,
		SlippageBps:     out.SlippageBps,
		RevisionVersion: t.ActiveRevision,
		SignalEmitted:   out.SignalEmitted,
		ThresholdHit:    out.ThresholdHit,
		ActionTaken:     out.ActionTaken,
		DecisionSummary: out.DecisionSummary,
		ResultJSON:      out.ResultJSON,
		Error:           errStr,
	}

	logLevel := "info"
	logMsg := out.DecisionSummary
	if runErr != nil {
		logLevel = "error"
		logMsg = runErr.Error()
	} else if logMsg == "" {
		logMsg = "Run completed: " + runStatus
	}
	logEntry := TaskLog{
		TaskID: t.ID, RunID: runID, Seq: 2,
		Level: logLevel, Stage: "result", Message: logMsg,
	}
	updatedTask, recErr := e.store.recordRun(context.Background(), run, updatedHybridAt, admitted, &t, startLog, &logEntry)
	if scheduledResearch && recErr != nil {
		run.Status, run.ResultJSON, run.DecisionSummary, run.Error = "failed", "", "", "unconfirmed or revoked research result"
	}
	if errors.Is(recErr, errRunReplaced) {
		return run, recErr
	}
	if recErr != nil {
		run.Status = "uncertain"
		run.Error = "run outcome could not be committed, reconcile before retry"
		return run, fmt.Errorf("%s: %w", run.Error, recErr)
	}
	e.checkpointReceipts()
	if out.RecommendPause && t.Constraints.StopOnReversal {
		updatedTask, _ = e.Pause(context.Background(), t.ID, out.PauseReason)
	}
	e.publish(TaskEvent{Event: RunCompleted, TaskID: t.ID, Task: &updatedTask, Run: &run})
	approvalID := run.PendingApprovalID()
	if approvalID != "" {
		e.publish(TaskEvent{Event: ApprovalCreated, TaskID: t.ID, ApprovalID: approvalID, Reason: run.DecisionSummary})
	}
	if !research && !t.Imported() && e.notifyHook != nil && (approvalID != "" || len(updatedTask.ExecutionBinding.NotificationChannels) > 0 && (run.SignalEmitted || run.ThresholdHit || run.Status == "failed" || run.Status == "uncertain")) {
		taskSnap, runSnap := updatedTask, run
		e.spawnTracked(func(parentCtx context.Context) {
			nCtx, nCancel := context.WithTimeout(parentCtx, 10*time.Second)
			defer nCancel()
			e.notifyHook(nCtx, taskSnap, runSnap)
		})
	}
	if !research && !t.Imported() && e.reflectHook != nil && updatedTask.ReflectionPolicy.Enabled && run.Status == "completed" {
		cadence := int64(updatedTask.ReflectionPolicy.CadenceRuns)
		if cadence < 3 {
			cadence = 5
		}
		if updatedTask.RunCount > 0 && updatedTask.RunCount%cadence == 0 {
			e.runMu.Lock()
			already := e.reflecting[updatedTask.ID]
			if !already {
				e.reflecting[updatedTask.ID] = true
			}
			e.runMu.Unlock()
			if !already {
				taskSnap, runSnap := updatedTask, run
				if !e.spawnTracked(func(parentCtx context.Context) {
					defer func() {
						e.runMu.Lock()
						delete(e.reflecting, taskSnap.ID)
						e.runMu.Unlock()
					}()
					rCtx, rCancel := context.WithTimeout(parentCtx, 60*time.Second)
					defer rCancel()
					e.reflectHook(rCtx, taskSnap, runSnap)
				}) {
					e.runMu.Lock()
					delete(e.reflecting, taskSnap.ID)
					e.runMu.Unlock()
				}
			}
		}
	}
	if logEntry.ID != 0 {
		e.publish(TaskEvent{Event: "task.log", TaskID: t.ID, Log: &logEntry})
	}

	if run.Status != "uncertain" && run.Status != "pending_approval" && !research && !t.Imported() && input.Depth < MaxDAGDepth {
		e.dispatchChildren(ctx, t, run, out, input.Depth+1)
	}
	return run, runErr
}

func mergeResultJSON(baseJSON, overlayJSON string) string {
	if strings.TrimSpace(baseJSON) == "" {
		return overlayJSON
	}
	if strings.TrimSpace(overlayJSON) == "" {
		return baseJSON
	}
	var baseMap, overMap map[string]any
	if json.Unmarshal([]byte(baseJSON), &baseMap) != nil || json.Unmarshal([]byte(overlayJSON), &overMap) != nil {
		return overlayJSON
	}
	for k, v := range overMap {
		baseMap[k] = v
	}
	b, err := json.Marshal(baseMap)
	if err != nil {
		return overlayJSON
	}
	return string(b)
}

func (e *Engine) resolveAttachments(ctx context.Context, t Task) ([]TaskPersona, []TaskSkill) {
	libs, err := e.store.ListLibraries(ctx)
	if err != nil {
		return nil, nil
	}
	var personas []TaskPersona
	for _, p := range libs.Personas {
		if p.ID == t.Attachments.PersonaID {
			personas = append(personas, p)
		}
	}
	skillSet := map[string]bool{}
	for _, sid := range t.Attachments.SkillIDs {
		skillSet[sid] = true
	}
	var skills []TaskSkill
	for _, sk := range libs.Skills {
		if skillSet[sk.ID] {
			skills = append(skills, sk)
		}
	}
	return personas, skills
}

func (e *Engine) dispatchChildren(ctx context.Context, parent Task, run TaskRun, out RunOutput, nextDepth int) {
	if parent.Status != StatusActive || nextDepth >= MaxDAGDepth || e.killBlocked(ctx) {
		return
	}
	edges, err := e.store.ListEdges(ctx, parent.ID)
	if err != nil {
		return
	}
	for _, edge := range edges {
		if edge.ParentTaskID != parent.ID {
			continue
		}
		match := false
		switch edge.Condition {
		case EdgeAlways:
			match = true
		case EdgeOnSuccess:
			match = run.Status == "completed"
		case EdgeOnSignal:
			match = run.Status == "completed" && out.SignalEmitted
		case EdgeOnThreshold:
			match = run.Status == "completed" && out.ThresholdHit
		case EdgeOnFailure:
			match = run.Status == "failed"
		}
		if !match {
			continue
		}
		child, cErr := e.store.GetTask(ctx, edge.ChildTaskID)
		if cErr != nil || child.Status != StatusActive || CheckChildPrivilege(parent, child) != nil {
			continue
		}
		childID := child.ID
		parentResult := out.ResultJSON
		if parentResult == "" && out.DecisionSummary != "" {
			b, _ := json.Marshal(map[string]any{"summary": out.DecisionSummary, "action": out.ActionTaken})
			parentResult = string(b)
		}
		mappedPayload := EvalPayloadMap(edge.PayloadMapJSON, parentResult)
		e.spawnTracked(func(childCtx context.Context) {
			_, _ = e.RunTaskNow(childCtx, childID, RunInput{
				TriggerSource: "dag:" + parent.ID, queuedPolicy: ComputeTaskPolicyHash(child), parentPolicy: ComputeTaskPolicyHash(parent), edgeID: edge.ID,
				ParentRunID:      run.ID,
				ParentOutputJSON: mappedPayload,
				Depth:            nextDepth,
			})
		})
	}
}

// CreateWorkflow builds a root coordinator task and linked worker child DAG cleanly.
func (e *Engine) CreateWorkflow(ctx context.Context, req WorkflowRequest) (WorkflowResponse, error) {
	if len(req.Children) == 0 || len(req.Children) > MaxDAGFanOut {
		return WorkflowResponse{}, fmt.Errorf("workflow children must be 1..%d", MaxDAGFanOut)
	}
	groupID := randomHexID("swm_")
	rootTask, err := e.CreateTask(ctx, Task{
		Name:             req.Name,
		GoalDomain:       req.GoalDomain,
		GoalObjective:    req.GoalObjective,
		ScheduleKind:     req.ScheduleKind,
		ScheduleSpec:     req.ScheduleSpec,
		ExecMode:         ExecAI,
		ApprovalPolicy:   req.ApprovalPolicy,
		ExecutionBinding: req.ExecutionBinding,
		Constraints:      req.Constraints,
		Status:           StatusDraft,
		SwarmGroupID:     groupID,
		CreatedVia:       req.CreatedVia,
	})
	if err != nil {
		return WorkflowResponse{}, err
	}

	children := make([]Task, 0, len(req.Children))
	edges := make([]TaskEdge, 0, len(req.Children))

	for i, ch := range req.Children {
		gd := ch.GoalDomain
		if gd == "" {
			gd = rootTask.GoalDomain
		}
		em := ch.ExecMode
		if em == "" {
			em = ExecAI
		}
		childIn := Task{
			Name:             ch.Name,
			GoalDomain:       gd,
			GoalObjective:    ch.Objective,
			ScheduleKind:     ScheduleEvent,
			ScheduleSpec:     ScheduleSpec{EventFilter: "dag:" + rootTask.ID},
			ExecMode:         em,
			ApprovalPolicy:   rootTask.ApprovalPolicy,
			ExecutionBinding: rootTask.ExecutionBinding,
			Constraints:      rootTask.Constraints,
			Attachments:      TaskAttachments{PersonaID: ch.PersonaID, SkillIDs: ch.SkillIDs},
			Status:           StatusDraft,
			ParentTaskID:     rootTask.ID,
			SwarmGroupID:     groupID,
			TemplateID:       ch.TemplateID,
			CreatedVia:       "workflow",
		}
		if childIn.GoalObjective == "" {
			childIn.GoalObjective = rootTask.GoalObjective
		}
		createdChild, cErr := e.CreateTask(ctx, childIn)
		if cErr != nil {
			_ = e.store.DeleteTask(ctx, rootTask.ID)
			for _, prev := range children {
				_ = e.store.DeleteTask(ctx, prev.ID)
			}
			return WorkflowResponse{}, fmt.Errorf("workflow child[%d] failed: %w", i, cErr)
		}
		children = append(children, createdChild)
	}

	for i, ch := range req.Children {
		cond := ch.Condition
		if cond == "" {
			cond = EdgeOnSuccess
		}
		parents := ch.DependsOn
		if len(parents) == 0 {
			ed, eErr := e.store.AddEdge(ctx, TaskEdge{
				ParentTaskID: rootTask.ID,
				ChildTaskID:  children[i].ID,
				Condition:    cond,
			})
			if eErr != nil {
				return WorkflowResponse{}, eErr
			}
			edges = append(edges, ed)
			continue
		}
		for _, pidIdx := range parents {
			if pidIdx < 0 || pidIdx >= i || pidIdx >= len(children) {
				return WorkflowResponse{}, fmt.Errorf("invalid dependsOn index %d on child %d", pidIdx, i)
			}
			ed, eErr := e.store.AddEdge(ctx, TaskEdge{
				ParentTaskID: children[pidIdx].ID,
				ChildTaskID:  children[i].ID,
				Condition:    cond,
			})
			if eErr != nil {
				return WorkflowResponse{}, eErr
			}
			edges = append(edges, ed)
		}
	}

	return WorkflowResponse{
		SwarmGroupID: groupID,
		RootTask:     rootTask,
		Children:     children,
		Edges:        edges,
	}, nil
}

// ActiveGrant reloads authority at the point of use, including after a wait.
func (e *Engine) ActiveGrant(ctx context.Context, id, policy string) (Task, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return Task{}, err
	}
	defer done()
	t, err := e.store.GetTask(ctx, id)
	if err != nil {
		return Task{}, err
	}
	valid := func(t Task) bool {
		if t.GoalDomain == GoalMining {
			return !e.killBlocked(ctx) && t.Status == StatusActive && policy == ComputeTaskPolicyHash(t)
		}
		return permissions.Evaluate(permissions.TaskRun, permissions.Evidence{
			permissions.Activity: permissions.Check(ctx.Err() == nil && !e.killBlocked(ctx) && t.Status == StatusActive && !t.expired(e.now().Unix())),
			permissions.Grant:    permissions.Check(t.Attachments.GrantID != ""),
			permissions.Policy:   permissions.Check(policy != "" && policy == ComputeTaskPolicyHash(t)),
		}).Effect == permissions.Allow
	}
	if !valid(t) {
		return Task{}, errors.New("task grant changed or revoked")
	}
	if err = e.CheckDeployment(ctx, t); err != nil {
		return Task{}, err
	}
	// Script resolution may block on another service. Never return a grant
	// read before that wait without rechecking its deployment.
	if len(t.Attachments.ScriptDigests) > 0 {
		t, err = e.store.GetTask(ctx, id)
		if err != nil {
			return Task{}, err
		}
		if !valid(t) || t.expired(e.now().Unix()) {
			return Task{}, errors.New("task changed during strategy validation")
		}
	}
	return t, ctx.Err()
}

func (t Task) subscribesTo(topic string) bool {
	return (t.ScheduleKind == ScheduleEvent || t.ScheduleKind == ScheduleContinuous && strings.TrimSpace(t.ScheduleSpec.EventFilter) != "") && matchesEventFilter(t.ScheduleSpec.EventFilter, topic)
}

var ErrWebhookInactive = errors.New("target task must be active")

// DispatchWebhook keeps explicit targeting distinct from a broadcast.
// Failure of a selected task must never fall through to other subscriptions.
func (e *Engine) DispatchWebhook(ctx context.Context, id, payload string) (TaskRun, int, error) {
	if id == "" {
		return TaskRun{}, e.EmitEvent(ctx, "webhook.tradingview", payload), nil
	}
	t, err := e.GetTask(ctx, id)
	if err != nil {
		return TaskRun{}, 0, err
	}
	if t.Status != StatusActive {
		return TaskRun{}, 0, fmt.Errorf("%w (currently %s)", ErrWebhookInactive, t.Status)
	}

	if t.GoalDomain == GoalMining || !t.subscribesTo("webhook.tradingview") {
		return TaskRun{}, 0, errors.New("task does not accept TradingView alerts")
	}
	run, err := e.RunTaskNow(ctx, t.ID, RunInput{TriggerSource: "webhook:tradingview", EventTopic: "webhook.tradingview", EventPayloadJSON: payload, queuedPolicy: ComputeTaskPolicyHash(t)})
	return run, 0, err
}

// MaintainHistory applies the Tasks retention policy to an already loaded engine.
func (e *Engine) MaintainHistory(ctx context.Context) error {
	if e.store == nil {
		return nil
	}
	_, err := e.store.PruneRetention(ctx, 500, 50)
	return err
}
