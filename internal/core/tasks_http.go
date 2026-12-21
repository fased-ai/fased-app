package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/wenmining"
	"github.com/fased-ai/fased-app/internal/workflows"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

type taskBridgeHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *Store) loadedTasksEngine() *tasks.Engine {
	if s == nil || s.closing.Load() {
		return nil
	}
	return s.taskSlot.current.Load()
}

func (s *Store) tasksEngine() (*tasks.Engine, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.taskSlot.load(s, s.openTasksEngine, func() {
		s.notifyReactiveBus()
		// Trade's constructor replays pending fills when it opens second.
		// If Trade opened first (or is still opening), join its publication
		// before replay. The receiver is already visible to verified fill delivery.
		recoverTaskFills(context.Background(), s.loadedTradeService())
	})
}

func recoverTaskFills(ctx context.Context, svc *trade.Service) {
	if svc == nil {
		return
	}
	if err := svc.RecoverPendingFills(ctx); err != nil {
		coreLogger.Warn("pending fills require reconciliation", "err", providers.SanitizeDiagValue(err.Error(), 200))
	}
}

func (s *Store) openTasksEngine(in serviceInputs) (*tasks.Engine, error) {
	wf := s.workflows()
	return tasks.NewEngine(tasks.Config{
		DataDir:       in.dir,
		Now:           in.now,
		IsKillActive:  s.isGlobalKillActive,
		IsMacroWindow: wf.MacroWindow,
		ScriptSource:  wf.ScriptSource,
		DomainRunner:  wf.Run,
		AIGovernor:    wf.Govern,
		NotifyHook:    wf.Notify,
		ReflectHook: func(rCtx context.Context, task tasks.Task, _ tasks.TaskRun) {
			_, _ = wf.Reflect(rCtx, task.ID)
		},
		ReadPaperExposure: func(ctx context.Context, id string) (tasks.PaperExposure, error) {
			svc, err := s.tradeService()
			if err != nil {
				return tasks.PaperExposure{}, err
			}
			loss, capital, err := svc.TaskExposure(ctx, id)
			return tasks.PaperExposure{TaskID: id, AsOf: s.now(), OpenLossUSD: loss, InitialCapitalUSD: capital}, err
		},
	})
}

func (s *Store) startTasksEngine(ctx context.Context) {
	if s == nil || s.dir == "" {
		return
	}
	prepared := s.loadedTasksEngine() != nil
	eng, err := s.tasksEngine()
	if err != nil {
		reason := "Task database unavailable or incompatible. Check the installed version before resuming automation."
		s.miningStartupIssue.Store(&reason)
		return
	}
	if eng != nil {
		s.recoverMiningGroups(ctx, eng.Store())
		// Either constructor recovers cold starts. A prepared or stopped
		// receiver could have declined a fill since then. Revisit only
		// undelivered evidence once the engine can accept it again.
		svc := s.loadedOrExistingTradeService()
		eng.Start(ctx)
		if prepared {
			recoverTaskFills(ctx, svc)
		}
		s.startTaskEventBridge(ctx, eng)
	}
}

func validTaskOpening(ev wenmining.MiningEvent, r wenmining.RoundTelemetry, fixture bool) bool {
	return ev.Event == "round.opened" && !ev.Gap && ev.RoundSlot > 0 && ev.RoundSlot == r.RoundSlot &&
		ev.Cluster == "devnet" && r.Cluster == ev.Cluster && r.ProgramID != "" && r.LedgerID != "" &&
		r.Phase == "commit" && r.RemainingSec > 60 && (r.Source == "devnet-rpc" || fixture && r.Source == "simulation")
}

// Stop the reader before any subscribed service is torn down.
func (s *Store) stopTaskEventBridge() {
	s.busNotifyMu.Lock()
	bridge := s.taskBridge
	s.busNotifyMu.Unlock()
	if bridge != nil {
		bridge.cancel()
		<-bridge.done
	}
}

func (s *Store) startTaskEventBridge(ctx context.Context, eng *tasks.Engine) {
	if s == nil || eng == nil || ctx == nil {
		return
	}
	bridgeCtx, bridgeCancel := context.WithCancel(ctx)
	handle := &taskBridgeHandle{
		cancel: bridgeCancel,
		done:   make(chan struct{}),
	}
	s.busNotifyMu.Lock()
	if s.taskBridge != nil || s.closing.Load() || ctx.Err() != nil {
		s.busNotifyMu.Unlock()
		bridgeCancel()
		return
	}
	s.taskBridge = handle
	s.busNotifyMu.Unlock()
	go func() {
		defer close(handle.done)
		defer func() {
			s.busNotifyMu.Lock()
			if s.taskBridge == handle {
				s.taskBridge = nil
			}
			s.busNotifyMu.Unlock()
		}()

		var mdCh <-chan marketdata.Event
		var mdUnsub func()
		var wiCh <-chan worldintel.StreamEvent
		var wiUnsub func()
		var miningCh <-chan wenmining.MiningEvent
		var miningUnsub func()

		defer func() {
			if mdUnsub != nil {
				mdUnsub()
			}
			if wiUnsub != nil {
				wiUnsub()
			}
			if miningUnsub != nil {
				miningUnsub()
			}
		}()

		var md *marketdata.Service
		var wi *worldintel.Service
		var mine *wenmining.Engine
		var mdFeed, wiFeed workflows.Feed
		attach := func() {
			if next := s.loadedMarketDataService(); next != md {
				if mdUnsub != nil {
					mdUnsub()
				}
				md, mdCh, mdUnsub = next, nil, nil
				mdFeed = workflows.NewFeed(s.now().Unix())
				if md != nil {
					mdCh, mdUnsub = md.SubscribeMulti([]marketdata.Filter{
						{Type: "candle"},
						{Type: "trade"},
						{Type: "drawing"},
						{Type: "liquidation"},
						{Type: "funding_spike"},
						{Type: "composite"},
					})
				}
			}
			if next := s.loadedWorldIntelService(); next != wi {
				if wiUnsub != nil {
					wiUnsub()
				}
				wi, wiCh, wiUnsub = next, nil, nil
				wiFeed = workflows.NewFeed(s.now().Unix())
				if wi != nil {
					wiCh, wiUnsub = wi.Subscribe(worldintel.StreamFilter{})
				}
			}
			if next := s.loadedWENMiningEngine(); next != mine {
				if miningUnsub != nil {
					miningUnsub()
				}
				mine, miningCh, miningUnsub = next, nil, nil
				if mine != nil {
					// Subscribe first. A concurrent confirmation will be re-read, never
					// counted by incrementing a counter from an unreliable event.
					miningCh, miningUnsub = mine.Subscribe()
					s.recoverMiningGroups(bridgeCtx, eng.Store())
				}
			}
		}

		busCh := s.busNotifyChannel()
		attach()

		for {
			select {
			case <-bridgeCtx.Done():
				return
			case <-busCh:
				busCh = s.busNotifyChannel()
				attach()
			case ev, ok := <-mdCh:
				if !ok {
					mdCh = nil
					attach()
					continue
				}
				if md != s.loadedMarketDataService() {
					attach()
					continue
				}
				mdFeed.Market(bridgeCtx, eng, ev, s.now().Unix())
			case ev, ok := <-wiCh:
				if !ok {
					wiCh = nil
					attach()
					continue
				}
				if wi != s.loadedWorldIntelService() {
					attach()
					continue
				}
				wiFeed.Intel(bridgeCtx, eng, ev, s.now().Unix())
			case ev, ok := <-miningCh:
				if !ok {
					miningCh = nil
					attach()
					continue
				}
				if mine != s.loadedWENMiningEngine() {
					attach()
					continue
				}
				if ev.Gap {
					s.recoverMiningGroups(bridgeCtx, eng.Store())
					continue
				}
				if ev.Event == "receipt.updated" {
					s.syncMiningGroups(bridgeCtx, eng.Store(), true)
					continue
				}
				if ev.Event == "round.updated" || ev.Event == "" {
					continue
				}
				if !eng.HasActiveEventTasks(bridgeCtx) {
					continue
				}
				raw := strings.ToLower(strings.TrimSpace(ev.Event))
				if raw == "round.opened" {
					if ev.RoundSlot == 0 || ev.Cluster != "devnet" {
						continue
					}
					current := mine.CurrentRound(bridgeCtx, ev.Cluster)
					if !validTaskOpening(ev, current, s.providerFixture) {
						continue
					}
					payload, err := json.Marshal(struct {
						wenmining.MiningEvent
						ProgramID string `json:"programId"`
						LedgerID  string `json:"ledgerId"`
					}{ev, current.ProgramID, current.LedgerID})
					if err == nil {
						eng.EmitEvent(bridgeCtx, "mining.round.opened", string(payload))
					}
				} else if raw != "" && raw != "round.updated" {
					if b, err := json.Marshal(ev); err == nil {
						eng.EmitEvent(bridgeCtx, "mining."+raw, string(b))
					}
				}
			}
		}
	}()
}

func (s *Store) syncTasksKill(ctx context.Context, active bool, reason, actor string) ([]string, error) {
	eng := s.loadedTasksEngine()
	if eng == nil {
		if _, err := os.Stat(filepath.Join(s.dir, "tasks", "tasks.sqlite")); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		// Open durable state without starting a scheduler or creating a fresh workspace.
		var err error
		eng, err = s.tasksEngine()
		if err != nil {
			return nil, err
		}
	}
	if active {
		return eng.KillAll(ctx, reason, actor)
	}
	count, _, err := eng.Store().CountActiveTasks(ctx)
	if err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, errors.New("active tasks remain after stop")
	}
	eng.ClearKill()
	return nil, nil
}

func miningTaskPlan(a tasks.TaskAttachments, id string, saved wenmining.SavedStrategy, found bool) (*[5]uint16, error) {
	switch a.MiningMode {
	case "fixed":
		if len(a.MiningWeights) != 5 {
			return nil, errors.New("fixed mining task needs five weights")
		}
		w := [5]uint16(a.MiningWeights)
		return &w, nil
	case "saved":
		if !found || saved.ID != id || a.MiningVersion <= 0 || saved.UpdatedAt != a.MiningVersion {
			return nil, errors.New("saved mining strategy missing or changed, review the task")
		}
	case "":
		if !found {
			switch id {
			case "adaptive-trend", "fasedscript-miner", "det-band", "contrarian-ev":
				return nil, nil
			case "wide", "center", "trend_up", "trend_down", "trend-up", "trend-down", "tails":
				w := wenmining.BuiltInPresetWeights[wenmining.CanonicalPresetID(id)]
				return &w, nil
			default:
				return nil, errors.New("unknown mining strategy or missing fixed allocation")
			}
		}
	default:
		return nil, errors.New("unknown mining execution mode")
	}
	if saved.Pipeline != nil || saved.Schedule != nil {
		return nil, errors.New("use a mining session to enforce this strategy's schedule or pipeline")
	}
	return nil, nil
}

func skippedMiningWindow(slot uint64) tasks.RunOutput {
	return tasks.RunOutput{Status: "skipped", ActionTaken: "mining_window_closed", DecisionSummary: fmt.Sprintf("Entry closed for #%d. Waiting for the next round.", slot)}
}

// A verified shortfall is a skipped run. The task can try again only on
// its normal schedule, under its original run limits and wallet binding.
func miningTaskCommitFailure(ctx context.Context, store *tasks.Store, taskID, cluster string, slot uint64, led *custody.LedgerEntry, err error) (tasks.RunOutput, error) {
	// SubmitCommit returns a receipt on broadcast or uncertainty, even for a
	// failed ledger state. Only a known unsent attempt may release its round.
	if led == nil {
		reason := ""
		var short *wenmining.FundingShortfall
		switch {
		case errors.As(err, &short):
			reason = "Low SOL"
		case errors.Is(err, wenmining.ErrTaskWindowClosed):
			reason = "Entry window closed"
		case errors.Is(err, wenmining.ErrTaskCostLimit):
			reason = "Fee or rent allowance exceeded"
		}
		if releaseErr := store.FinishUnsentMining(ctx, taskID, cluster, slot, reason); releaseErr != nil {
			err = errors.Join(err, releaseErr)
		} else {
			if errors.Is(err, wenmining.ErrTaskCostLimit) {
				return tasks.RunOutput{Status: "skipped", ActionTaken: "mining_cost_limit", DecisionSummary: reason}, nil
			}
			if errors.Is(err, wenmining.ErrTaskShardBusy) {
				return tasks.RunOutput{Status: "skipped", ActionTaken: "mining_shard_busy", DecisionSummary: "Waiting for earlier mining entries to confirm"}, nil
			}
			if errors.Is(err, wenmining.ErrTaskWindowClosed) {
				return skippedMiningWindow(slot), nil
			}
			var low *wenmining.FundingShortfall
			if errors.As(err, &low) {
				return tasks.RunOutput{Status: "skipped", ActionTaken: "mining_low_sol", DecisionSummary: fmt.Sprintf("Skipped #%d · Low SOL · %s", slot, low)}, nil
			}
		}
	}
	if err == nil {
		err = errors.New("mining returned no ledger receipt")
	}
	return tasks.RunOutput{Status: "failed", DecisionSummary: err.Error()}, err
}

func (s *Store) runMiningTask(ctx context.Context, task tasks.Task, input tasks.RunInput) (tasks.RunOutput, error) {
	mEng, err := s.wenMiningEngine()
	if err != nil {
		return tasks.RunOutput{Status: "failed", DecisionSummary: err.Error()}, err
	}
	cluster := nonEmpty(task.ExecutionBinding.Cluster, "devnet")
	walletID := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(task.ExecutionBinding.WalletHandle), "@wallet:"))
	strategyID := strings.TrimSpace(task.Attachments.StrategyID)
	fail := func(err error) (tasks.RunOutput, error) {
		return tasks.RunOutput{Status: "failed", DecisionSummary: err.Error()}, err
	}
	var limit *wenmining.TaskLimit
	if task.Constraints.HasMiningLimits() {
		engine, err := s.tasksEngine()
		if err != nil {
			return fail(err)
		}
		var done, pending bool
		limit, done, pending, err = syncMiningUsage(ctx, engine.Store(), mEng, task)
		if err != nil {
			return fail(err)
		}
		if done {
			return tasks.RunOutput{Status: "completed", ActionTaken: "mining_limit_reached", DecisionSummary: "Approved mining allocation completed"}, nil
		}
		if pending {
			return tasks.RunOutput{Status: "skipped", ActionTaken: "mining_awaiting_confirmation", DecisionSummary: "Waiting for the previous allocation to reconcile"}, nil
		}
	}
	if cluster != "devnet" && cluster != "mainnet-beta" {
		return fail(errors.New("invalid mining network"))
	}
	if task.ApprovalPolicy == tasks.ApprovalAuto || strategyID == "auto-claim" || strategyID == "yield-sweep" || strategyID == "auto-sweep" {
		if walletID == "" || task.ExecutionBinding.Cluster == "" {
			return fail(errors.New("explicit mining wallet and network required"))
		}
		if err := mEng.CheckTaskWallet(ctx, cluster, walletID); err != nil {
			return fail(err)
		}
	}
	round := mEng.CurrentRound(ctx, cluster)
	if task.Attachments.MiningMode != "" && (strategyID == "yield-sweep" || strategyID == "auto-sweep" || strategyID == "auto-claim") {
		return fail(errors.New("invalid mining strategy binding"))
	}
	if strategyID == "yield-sweep" || strategyID == "auto-sweep" {
		if task.ApprovalPolicy != tasks.ApprovalAuto {
			task.ApprovalPolicy = tasks.ApprovalManual
		}
		out, err := s.workflows().Sweep(ctx, walletID, task)
		if err != nil {
			return fail(err)
		}
		payload, _ := json.Marshal(map[string]any{"vaultSweep": out})
		out.ActionTaken = "mining_yield_sweep"
		out.ResultJSON = string(payload)
		return out, nil
	}
	if strategyID == "auto-claim" {
		if task.ApprovalPolicy != tasks.ApprovalAuto {
			return tasks.RunOutput{Status: "completed", ActionTaken: "mining_auto_claim_check", DecisionSummary: "Claim requires automatic approval"}, nil
		}
		claimed, err := mEng.SubmitClaimAll(ctx, wenmining.ClaimAllRequest{WalletID: walletID, Cluster: cluster, Assets: []string{"sol", "sat", "btc"}, Autonomous: true, TaskID: task.ID})
		if err != nil {
			return fail(err)
		}
		if len(claimed) == 0 {
			return tasks.RunOutput{Status: "completed", ActionTaken: "mining_auto_claim_check", DecisionSummary: "No claims submitted"}, nil
		}
		return tasks.RunOutput{Status: "completed", ActionTaken: "mining_auto_claim", DecisionSummary: fmt.Sprintf("Submitted %d claim transactions", len(claimed)), SignalEmitted: true}, nil
	}

	if limit != nil && limit.First != 0 && round.RoundSlot != 0 {
		last := limit.First + (limit.Rounds-1)*limit.Step
		if round.RoundSlot > last {
			engine, err := s.tasksEngine()
			if err != nil {
				return fail(err)
			}
			if err = engine.Store().ExpireMiningWindow(ctx, task, round.RoundSlot); err != nil {
				return fail(err)
			}
			return tasks.RunOutput{Status: "completed", ActionTaken: "mining_limit_reached", DecisionSummary: "Scheduled mining rounds ended"}, nil
		}
		if round.RoundSlot < limit.First || (round.RoundSlot-limit.First)%limit.Step != 0 {
			return tasks.RunOutput{Status: "skipped", ActionTaken: "mining_off_schedule", DecisionSummary: "Waiting for the next scheduled round"}, nil
		}
	}
	if limit != nil && round.TaskWindowClosed() {
		return skippedMiningWindow(round.RoundSlot), nil
	}
	if wantedPhase := strings.TrimSpace(task.ScheduleSpec.RoundPhase); wantedPhase != "" && input.TriggerSource != "manual" && !matchesMiningRoundPhase(wantedPhase, round.Phase) {
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "mining_phase_skip",
			DecisionSummary: fmt.Sprintf("Skipped slot %d (%s): round phase %q != required %q", round.RoundSlot, cluster, round.Phase, wantedPhase),
		}, nil
	}

	// Estimate realized 10m BTC volatility in bps from recent candles, and
	// fail closed on live nodes if the BTC/USD feed is stale or unavailable.
	volBps := 10
	cResp, cErr := mEng.GetCandles(ctx, "10m", 12)
	isFixture := !s.rpcAdmission
	if !isFixture && (cErr != nil || cResp.Stale || len(cResp.Candles) == 0 || round.OpenPriceUSD <= 0 || round.MarkPriceUSD <= 0) {
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "mining_stale_feed_skip",
			DecisionSummary: fmt.Sprintf("Skipped round #%d (%s): BTC/USD price feed is stale or unavailable (%s)", round.RoundSlot, cluster, nonEmpty(cResp.ActiveFeed, "unavailable")),
		}, nil
	}
	if cErr == nil && len(cResp.Candles) >= 3 {
		var sumAbs float64
		for _, bar := range cResp.Candles {
			if bar.Open > 0 {
				sumAbs += math.Abs((bar.Close - bar.Open) / bar.Open * 10000.0)
			}
		}
		if avg := int(math.Round(sumAbs / float64(len(cResp.Candles)))); avg > 0 {
			volBps = avg
		}
	}

	// Macro/News risk veto via WorldIntel when running adaptive strategies.
	if strategyID == "adaptive-trend" || strategyID == "fasedscript-miner" {
		if wi, wErr := s.worldIntelService(); wErr == nil && wi != nil {
			if evs, lErr := wi.ListEvents(ctx, worldintel.EventFilter{MinUrgency: 0.85, Limit: 6}); lErr == nil {
				for _, ev := range evs {
					sent := strings.ToLower(strings.TrimSpace(ev.Sentiment))
					if (sent == "bearish" || sent == "negative" || sent == "risk_off") && task.Constraints.StopOnReversal {
						return tasks.RunOutput{
							Status:          "completed",
							ActionTaken:     "mining_risk_veto",
							DecisionSummary: fmt.Sprintf("WorldIntel risk veto active (%s, urgency=%.2f, sentiment=%s)", ev.Title, ev.Urgency, ev.Sentiment),
							SignalEmitted:   true,
							ThresholdHit:    true,
						}, nil
					}
				}
			}
		}
	}

	baseSOL := 0.02
	if task.Constraints.MaxSpendLamports > 0 {
		baseSOL = float64(task.Constraints.MaxSpendLamports) / 1e9
		if baseSOL < 0.01 || task.Constraints.MaxSpendLamports > 1<<53 || uint64(math.Round(baseSOL*1e9)) != task.Constraints.MaxSpendLamports {
			return fail(errors.New("invalid mining amount in lamports"))
		}
	} else if task.ApprovalPolicy == tasks.ApprovalAuto {
		return fail(errors.New("autonomous mining needs an explicit SOL amount"))
	} else if task.Constraints.MaxSpendUSD > 0 {
		baseSOL = math.Max(0.01, task.Constraints.MaxSpendUSD/250.0)
	}

	var dec wenmining.TrendDecision
	var savedCommitWeights *[5]uint16
	var savedCommitCurve []float64
	var savedCommitID string
	saved, found := mEng.GetSavedStrategy(ctx, strategyID)
	fixed, err := miningTaskPlan(task.Attachments, strategyID, saved, found)
	if err != nil {
		return fail(err)
	}
	if fixed != nil {
		if err := wenmining.ValidateFixedAllocation(uint64(math.Round(baseSOL*1e9)), *fixed); err != nil {
			// The Tasks editor can run an unbound draft. Its implicit
			// preview size is not an approved amount. Never increase it to fit.
			if (task.ApprovalPolicy == tasks.ApprovalManual || task.ApprovalPolicy == tasks.ApprovalSemiAuto) &&
				walletID == "" && task.Attachments.MiningMode == "" &&
				task.Constraints.MaxSpendLamports == 0 && task.Constraints.MaxSpendUSD == 0 {
				return tasks.RunOutput{Status: "skipped", ActionTaken: "mining_allocation_required", DecisionSummary: "Set a mining allocation before running this strategy. No funds were committed."}, nil
			}
			return fail(err)
		}
		savedCommitWeights = fixed
		savedCommitCurve = wenmining.CurveFromBuckets(*fixed)
		// A snapshot can have a curated label or edited preset weights.
		// Do not send the signer a built-in policy label for a different allocation.
		savedCommitID = fixedTaskStrategy(strategyID, *fixed)
		dec = wenmining.EvaluateTrendDecision(strategyID, task.Constraints.StopOnReversal, round.MoveBps, volBps, round, baseSOL)
		if dec.Action != "pause" {
			dec.SelectedPreset = savedCommitID
			dec.SignalTriggered = true
			dec.RecommendedSOL = baseSOL
			dec.SelectedBucket = wenmining.DominantBucket(*fixed)
			dec.Reason = fmt.Sprintf("Fixed %s, A–E bps %v", strategyID, *fixed)
		}
	} else if found {
		roundStart := int64(0)
		if round.EndsAt > 600 {
			roundStart = round.EndsAt - 600
		} else if round.LiveRaceStartSec > 0 {
			roundStart = round.LiveRaceStartSec
		}
		if !wenmining.IsInUTCWindows(roundStart, saved.UTCWindows) {
			return tasks.RunOutput{
				Status:          "completed",
				ActionTaken:     "mining_strategy_skip",
				DecisionSummary: fmt.Sprintf("Saved strategy %s skipped slot %d (outside UTC window)", saved.Name, round.RoundSlot),
			}, nil
		}
		var priorMoves []float64
		if streak, sErr := mEng.ListStreak(ctx, 24); sErr != nil && (len(saved.Rules) > 0 || len(saved.Conditions) > 0) {
			return fail(sErr)
		} else {
			for _, sr := range streak {
				priorMoves = append(priorMoves, float64(sr.MoveBps))
			}
		}
		if !wenmining.EvalStrategyConditions(saved.Conditions, priorMoves) {
			return tasks.RunOutput{
				Status:          "completed",
				ActionTaken:     "mining_strategy_skip",
				DecisionSummary: fmt.Sprintf("Saved strategy %s skipped slot %d (conditions not met)", saved.Name, round.RoundSlot),
			}, nil
		}
		resolved := wenmining.ResolveStrategyBuckets(saved.Buckets, saved.Rules, priorMoves)
		savedCommitWeights = &resolved
		savedCommitCurve = wenmining.CurveFromBuckets(resolved)
		savedCommitID = saved.ID
		domBucket := wenmining.DominantBucket(resolved)
		dec = wenmining.TrendDecision{
			Action:          "commit",
			SelectedPreset:  saved.ID,
			SelectedBucket:  domBucket,
			TrendRegime:     saved.Mode,
			Reason:          fmt.Sprintf("Saved strategy %s (%s) active on slot %d", saved.Name, wenmining.BucketCodes[domBucket], round.RoundSlot),
			RecommendedSOL:  baseSOL,
			SignalTriggered: true,
		}
	} else {
		switch strategyID {
		case "contrarian-ev":
			bestIdx := uint8(2)
			bestEV := 0.0
			evSource := "round"
			if !round.CrowdHidden {
				for _, bk := range round.Buckets {
					if bk.EVMultiple > bestEV {
						bestEV = bk.EVMultiple
						bestIdx = bk.Index
					}
				}
			} else if lb, lErr := mEng.Leaderboard(ctx, cluster, "24h"); lErr == nil && len(lb.Rounds) >= 6 {
				// On live pre-reveal rounds, bucket commitments are cryptographically hidden on-chain.
				// Derive contrarian edge from real historical settled hit-rate vs crowd stake share.
				var winCounts [5]float64
				var crowdSum [5]float64
				var validRounds float64
				for _, sr := range lb.Rounds {
					if sr.WinningRange == nil || *sr.WinningRange > 4 {
						continue
					}
					validRounds++
					winCounts[*sr.WinningRange]++
					for i := range 5 {
						if i < len(sr.CrowdShares) {
							crowdSum[i] += sr.CrowdShares[i]
						}
					}
				}
				if validRounds >= 6 {
					evSource = "settled-24h"
					for i := range 5 {
						histHit := winCounts[i] / validRounds
						histCrowd := crowdSum[i] / validRounds
						if histCrowd >= 0.05 {
							edge := histHit / histCrowd
							if edge > bestEV {
								bestEV = edge
								bestIdx = uint8(i)
							}
						}
					}
				}
			}
			if bestEV < 1.15 {
				return tasks.RunOutput{
					Status:          "completed",
					ActionTaken:     "mining_ev_skip",
					DecisionSummary: fmt.Sprintf("Contrarian-EV skipped slot %d (%s max EV=%.2fx < 1.15x)", round.RoundSlot, evSource, bestEV),
				}, nil
			}
			dec = wenmining.TrendDecision{
				Action:          "commit",
				SelectedPreset:  "wide",
				SelectedBucket:  bestIdx,
				TrendRegime:     "contrarian",
				Reason:          fmt.Sprintf("Contrarian-EV selected bucket %s (%s EV=%.2fx)", wenmining.BucketCodes[bestIdx], evSource, bestEV),
				RecommendedSOL:  baseSOL,
				SignalTriggered: true,
			}
		case "det-band":
			preset := "wide"
			bucket := uint8(2)
			innerThresh := max(5, round.InnerBps)
			outerThresh := max(20, round.OuterBps)
			trendThresh := max(innerThresh*2, 10)
			switch {
			case volBps <= innerThresh+3 && round.MoveBps > -trendThresh && round.MoveBps < trendThresh:
				preset = "center"
				bucket = 2
			case round.MoveBps >= trendThresh:
				preset = "trend-up"
				bucket = 3
			case round.MoveBps <= -trendThresh:
				preset = "trend-down"
				bucket = 1
			case volBps >= outerThresh+8:
				preset = "tails"
				bucket = 0
			}
			dec = wenmining.TrendDecision{
				Action:          "commit",
				SelectedPreset:  preset,
				SelectedBucket:  bucket,
				TrendRegime:     fmt.Sprintf("det-band(vol=%dbps)", volBps),
				Reason:          fmt.Sprintf("Det-Band chose %s (move=%dbps, vol=%dbps)", preset, round.MoveBps, volBps),
				RecommendedSOL:  baseSOL,
				SignalTriggered: true,
			}
		default:
			evalStrat := strategyID
			if strategyID == "adaptive-trend" || strategyID == "fasedscript-miner" {
				evalStrat = "wide"
			}
			dec = wenmining.EvaluateTrendDecision(evalStrat, task.Constraints.StopOnReversal, round.MoveBps, volBps, round, baseSOL)
		}
	}

	if dec.Action == "pause" {
		b, _ := json.Marshal(dec)
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "mining_reversal_pause",
			DecisionSummary: dec.Reason,
			SignalEmitted:   true,
			ThresholdHit:    true,
			ResultJSON:      string(b),
		}, nil
	}
	if walletID != "" && task.ApprovalPolicy == tasks.ApprovalAuto {
		tEng, err := s.tasksEngine()
		if err != nil || tEng == nil || tEng.Store() == nil || round.RoundSlot == 0 {
			return fail(errors.New("mining task reservation unavailable"))
		}
		hash := task.Attachments.MiningPolicyHash
		var claimed bool
		if hash != "" {
			if cluster != "devnet" || savedCommitWeights == nil || task.Status != tasks.StatusActive {
				return fail(errors.New("invalid mining group member"))
			}
			if len(task.Attachments.MiningWeights) != 5 || [5]uint16(task.Attachments.MiningWeights) != *savedCommitWeights {
				return fail(errors.New("reviewed mining allocation changed"))
			}
			if err := wenmining.ValidateFixedAllocation(task.Constraints.MaxSpendLamports, *savedCommitWeights); err != nil {
				return fail(err)
			}
			if _, err := mEng.CheckTaskBinding(ctx, walletID, task.Attachments.MiningPublicKey, hash, savedCommitID, task.Constraints.MaxSpendLamports); err != nil {
				return fail(err)
			}
			claimed, err = tEng.Store().ReserveMiningRun(ctx, task, round.RoundSlot)
		} else {
			claimed, err = tEng.Store().ClaimMiningTaskSlot(ctx, task.ID, cluster, round.RoundSlot)
		}
		if err != nil {
			if errors.Is(err, tasks.ErrMiningExpired) {
				return tasks.RunOutput{Status: "completed", ActionTaken: "mining_limit_reached", DecisionSummary: err.Error()}, nil
			}
			return fail(fmt.Errorf("reserve mining round: %w", err))
		}
		if !claimed {
			return tasks.RunOutput{
				Status:          "completed",
				ActionTaken:     "mining_slot_already_committed",
				DecisionSummary: fmt.Sprintf("Skipped duplicate commit for slot %d (%s)", round.RoundSlot, cluster),
			}, nil
		}
		var selPtr *uint8
		if savedCommitWeights == nil && (strategyID == "contrarian-ev" || dec.SelectedPreset == "") {
			selCopy := dec.SelectedBucket
			selPtr = &selCopy
		}
		commitStratID := dec.SelectedPreset
		if savedCommitID != "" {
			commitStratID = savedCommitID
		}
		_, led, cErr := mEng.SubmitTaskCommit(ctx, wenmining.CommitRequest{
			ExpectedRound: round.RoundSlot,
			WalletID:      walletID,
			Cluster:       cluster,
			AmountSOL:     dec.RecommendedSOL,
			Selection:     selPtr,
			BucketWeights: savedCommitWeights,
			Curve:         savedCommitCurve,
			StrategyID:    commitStratID,
			Autonomous:    true,
			TaskID:        task.ID,
		}, hash, limit, func() error {
			if err := tEng.CheckMiningRun(ctx, task); err != nil {
				return err
			}
			if limit != nil {
				return tEng.Store().MarkMiningDispatch(ctx, task, round.RoundSlot)
			}
			return nil
		})
		if limit != nil && led != nil && (led.State == custody.LedgerConfirmed || led.State == custody.LedgerFailed) {
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, _, _, err := syncMiningUsage(saveCtx, tEng.Store(), mEng, task); err != nil {
				if errors.Is(err, wenmining.ErrTaskCommitFailed) {
					return fail(err)
				}
				return fail(fmt.Errorf("mining submitted, reconcile receipt: %w", err))
			}
		}
		if cErr != nil || led == nil {
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			return miningTaskCommitFailure(saveCtx, tEng.Store(), task.ID, cluster, round.RoundSlot, led, cErr)
		} else if led.State != custody.LedgerConfirmed {
			return tasks.RunOutput{Status: "completed", ActionTaken: "mining_awaiting_confirmation", DecisionSummary: fmt.Sprintf("Round #%d submitted, awaiting confirmation", round.RoundSlot)}, nil
		} else {
			b, _ := json.Marshal(dec)
			targetDesc := fmt.Sprintf("preset %s", dec.SelectedPreset)
			if selPtr != nil {
				targetDesc = fmt.Sprintf("bucket %d", *selPtr)
			}
			return tasks.RunOutput{
				Status:          "completed",
				ActionTaken:     "mining_auto_commit",
				DecisionSummary: fmt.Sprintf("%s -> committed %.9f SOL (%s)", dec.Reason, dec.RecommendedSOL, targetDesc),
				SignalEmitted:   dec.SignalTriggered,
				ResultJSON:      string(b),
			}, nil
		}
	}
	b, _ := json.Marshal(dec)
	return tasks.RunOutput{
		Status:          "completed",
		ActionTaken:     "mining_check",
		DecisionSummary: dec.Reason,
		SignalEmitted:   dec.SignalTriggered,
		ResultJSON:      string(b),
	}, nil

}
func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func (h *HTTPHandler) tasksAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "tasks", 240) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	eng, err := h.store.tasksEngine()
	if err != nil {
		writeError(w, 500, "tasks engine unavailable")
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/tasks"), "/")
	if rel == "stream" {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		h.tasksStreamSSE(w, r, token, eng)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	authorize := func(t tasks.Task, key string) bool {
		if !t.NeedsOwnerStepUpToActivate() {
			return true
		}
		configured, err := h.ownerAuthConfigured(ctx)
		if err != nil {
			writeError(w, 500, "owner authentication unavailable")
			return false
		}
		if !configured {
			return true
		}
		_, ok := h.requireStepUpCtx(w, r, token, "task-activate", key)
		return ok
	}

	switch {
	case rel == "":
		switch r.Method {
		case http.MethodGet:
			q := r.URL.Query()
			limit, _ := strconv.Atoi(q.Get("limit"))
			list, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{
				GoalDomain: tasks.GoalDomain(strings.TrimSpace(q.Get("goal"))),
				Status:     tasks.TaskStatus(strings.TrimSpace(q.Get("status"))),
				Query:      strings.TrimSpace(q.Get("q")),
				Limit:      limit,
			})
			if err != nil {
				writeError(w, 500, "failed to list tasks")
				return
			}
			eng.Store().AttachMiningProgress(ctx, list)
			writeJSON(w, 200, map[string]any{"tasks": list})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in tasks.Task
			if !httpapi.DecodeStrictJSON(w, r, 128*1024, &in) {
				return
			}
			if in.Status == tasks.StatusActive && !authorize(in, in.Name) {
				return
			}
			created, err := eng.CreateTask(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 201, map[string]any{"task": created})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "mining-group":
		h.createMiningGroup(ctx, w, r, token, eng)
	case rel == "pulses":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		pulses, err := eng.Store().ListRecentPulses(ctx, strings.TrimSpace(q.Get("goal")), limit)
		if err != nil {
			writeError(w, 500, "failed to load task pulses")
			return
		}
		writeJSON(w, 200, map[string]any{"pulses": pulses})

	case rel == "libraries":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		libs, err := eng.Store().ListLibraries(ctx)
		if err != nil {
			writeError(w, 500, "failed to load task libraries")
			return
		}
		writeJSON(w, 200, libs)

	case rel == "edges":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		edges, err := eng.Store().ListEdges(ctx, "")
		if err != nil {
			writeError(w, 500, "failed to list task edges")
			return
		}
		writeJSON(w, 200, map[string]any{"edges": edges})

	case rel == "from-template":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			TemplateID string     `json:"templateId"`
			Overrides  tasks.Task `json:"overrides"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 128*1024, &in) {
			return
		}
		tplID := strings.TrimSpace(in.TemplateID)
		def, err := eng.PrepareTemplate(ctx, tplID, in.Overrides)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if def.Status == tasks.StatusActive && !authorize(def, tplID) {
			return
		}
		created, err := eng.CreateTask(ctx, def)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 201, map[string]any{"task": created})

	case rel == "workflow":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req tasks.WorkflowRequest
		if !httpapi.DecodeStrictJSON(w, r, 256*1024, &req) {
			return
		}
		res, err := eng.CreateWorkflow(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 201, res)

	case rel == "kill-all":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
		}
		reason := nonEmpty(in.Reason, "Manual task engine emergency kill")
		state, ids, err := h.store.changeGlobalStop(ctx, true, reason, "owner")
		if err != nil {
			writeStopError(w, state, ids)
			return
		}
		writeJSON(w, 200, map[string]any{"killedIds": ids})

	default:
		parts := strings.Split(rel, "/")
		taskID := strings.TrimSpace(parts[0])
		if taskID == "" {
			writeError(w, 404, "not found")
			return
		}
		if len(parts) == 1 {
			switch r.Method {
			case http.MethodGet:
				t, err := eng.Store().GetTask(ctx, taskID)
				if err != nil {
					writeError(w, 404, "task not found")
					return
				}
				edges, _ := eng.Store().ListEdges(ctx, taskID)
				runs, _ := eng.Store().ListRuns(ctx, taskID, 30)
				logs, _ := eng.Store().ListLogs(ctx, taskID, 100)
				revisions, _ := eng.Store().ListRevisions(ctx, taskID, 20)
				reflections, _ := eng.Store().ListReflections(ctx, taskID, 20)
				lessons, _ := eng.Store().ListLessons(ctx, taskID, 30)
				writeJSON(w, 200, map[string]any{
					"task":        t,
					"edges":       edges,
					"runs":        runs,
					"logs":        logs,
					"revisions":   revisions,
					"reflections": reflections,
					"lessons":     lessons,
				})
			case http.MethodPatch:
				if !h.v2Mutation(w, r, token, true) {
					return
				}
				var in tasks.Task
				if !httpapi.DecodeStrictJSON(w, r, 128*1024, &in) {
					return
				}
				in.ID = taskID
				edit, err := eng.PrepareEdit(ctx, in)
				if err != nil {
					writeError(w, 400, err.Error())
					return
				}
				if edit.Status == tasks.StatusActive && !authorize(edit, taskID) {
					return
				}
				updated, err := eng.SaveEdit(ctx, edit)
				if err != nil {
					writeError(w, 400, err.Error())
					return
				}
				writeJSON(w, 200, map[string]any{"task": updated})
			case http.MethodDelete:
				if !h.v2Mutation(w, r, token, true) {
					return
				}
				if err := eng.Store().DeleteTask(ctx, taskID); err != nil {
					writeError(w, 404, "task not found")
					return
				}
				writeJSON(w, 200, map[string]any{"deleted": true, "id": taskID})
			default:
				writeError(w, 405, "method not allowed")
			}
			return
		}

		action := parts[1]
		switch {
		case len(parts) == 2 && action == "activate":
			if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
				return
			}
			review, cur, err := eng.ReviewControl(ctx, tasks.Control{TaskID: taskID, Action: "activate"})
			if err != nil {
				writeError(w, 404, "task not found")
				return
			}
			if cur.Constraints.HasMiningLimits() {
				if cur.Status != tasks.StatusPaused || cur.MiningLimitReached() {
					writeError(w, 400, "only an unfinished paused mining task can resume")
					return
				}
				m, err := h.store.wenMiningEngine()
				if err != nil {
					writeError(w, 503, "mining unavailable")
					return
				}
				if _, done, pending, err := syncMiningUsage(ctx, eng.Store(), m, cur); err != nil {
					writeError(w, 409, err.Error())
					return
				} else if done || pending {
					writeError(w, 409, "mining task completed or awaiting a receipt")
					return
				}
				granted, err := validateMiningMember(ctx, m, cur)
				if err != nil {
					writeError(w, 400, err.Error())
					return
				}
				if !granted {
					if _, ok := h.requireStepUpCtx(w, r, token, "task-activate", taskID); !ok {
						return
					}
				}
			} else if !authorize(cur, taskID) {
				return
			}
			t, err := eng.ActivateReviewed(ctx, review)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"task": t})

		case len(parts) == 2 && action == "pause":
			if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Reason string `json:"reason"`
			}
			if r.ContentLength > 0 {
				_ = httpapi.DecodeStrictJSON(w, r, 16*1024, &in)
			}
			t, err := eng.Pause(ctx, taskID, in.Reason)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"task": t})

		case len(parts) == 2 && action == "stop":
			if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
				return
			}
			t, err := eng.StopTask(ctx, taskID, "manual stop")
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"task": t})

		case len(parts) == 2 && (action == "replay" || action == "paper"):
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var input struct {
				Policy string `json:"policyHash"`
				Review string `json:"reviewId"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 4096, &input) {
				return
			}
			task, err := eng.Store().GetTask(ctx, taskID)
			if err != nil {
				writeError(w, 404, "task not found")
				return
			}
			res, err := h.store.workflows().ReviewHubTask(ctx, eng, task, action == "replay", input.Policy, input.Review)
			if err != nil {
				writeError(w, 409, err.Error())
				return
			}
			writeJSON(w, 200, res)
		case len(parts) == 2 && action == "run":
			if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
				return
			}
			run, err := eng.RunTaskNow(ctx, taskID, tasks.RunInput{TriggerSource: "manual"})
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"run": run})

		case len(parts) == 2 && action == "runs":
			if r.Method != http.MethodGet {
				writeError(w, 405, "method not allowed")
				return
			}
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			runs, err := eng.Store().ListRuns(ctx, taskID, limit)
			if err != nil {
				writeError(w, 500, "failed to load runs")
				return
			}
			writeJSON(w, 200, map[string]any{"runs": runs})

		case len(parts) == 2 && action == "logs":
			if r.Method != http.MethodGet {
				writeError(w, 405, "method not allowed")
				return
			}
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			logs, err := eng.Store().ListLogs(ctx, taskID, limit)
			if err != nil {
				writeError(w, 500, "failed to load logs")
				return
			}
			writeJSON(w, 200, map[string]any{"logs": logs})

		case len(parts) == 2 && action == "edges":
			if r.Method == http.MethodGet {
				edges, err := eng.Store().ListEdges(ctx, taskID)
				if err != nil {
					writeError(w, 500, "failed to list edges")
					return
				}
				writeJSON(w, 200, map[string]any{"edges": edges})
				return
			}
			if r.Method == http.MethodPost && h.v2Mutation(w, r, token, true) {
				var in tasks.TaskEdge
				if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
					return
				}
				in.ParentTaskID = taskID
				edge, err := eng.Store().AddEdge(ctx, in)
				if err != nil {
					writeError(w, 400, err.Error())
					return
				}
				writeJSON(w, 201, map[string]any{"edge": edge})
				return
			}

		case len(parts) == 3 && action == "edges" && r.Method == http.MethodDelete:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			if err := eng.Store().DeleteEdge(ctx, parts[2]); err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true})

		case len(parts) == 2 && action == "graph":
			if r.Method == http.MethodGet {
				t, err := eng.Store().GetTask(ctx, taskID)
				if err != nil {
					writeError(w, 404, "task not found")
					return
				}
				graph := tasks.DefaultWorkflowGraphForTask(t)
				if t.WorkflowGraph != nil {
					graph = *t.WorkflowGraph
				}
				writeJSON(w, 200, map[string]any{"graph": graph, "taskId": taskID})
				return
			}
			if r.Method == http.MethodPut && h.v2Mutation(w, r, token, true) {
				var in struct {
					Graph      tasks.WorkflowGraph `json:"graph"`
					PolicyHash string              `json:"policyHash,omitempty"`
				}
				if !httpapi.DecodeStrictJSON(w, r, 256*1024, &in) {
					return
				}
				updated, err := eng.Store().SaveWorkflowGraph(ctx, taskID, in.Graph, in.PolicyHash)
				if err != nil {
					writeError(w, 400, err.Error())
					return
				}
				writeJSON(w, 200, map[string]any{"task": updated, "graph": updated.WorkflowGraph})
				return
			}
			writeError(w, 405, "method not allowed")

		case len(parts) == 2 && action == "reflect":
			if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
				return
			}
			refCtx, refCancel := context.WithTimeout(r.Context(), 90*time.Second)
			defer refCancel()
			res, err := h.store.workflows().Reflect(refCtx, taskID)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, res)

		case len(parts) == 2 && action == "revisions":
			if r.Method != http.MethodGet {
				writeError(w, 405, "method not allowed")
				return
			}
			revs, err := eng.Store().ListRevisions(ctx, taskID, 30)
			if err != nil {
				writeError(w, 500, "failed to list revisions")
				return
			}
			refs, _ := eng.Store().ListReflections(ctx, taskID, 20)
			writeJSON(w, 200, map[string]any{"revisions": revs, "reflections": refs})

		case len(parts) == 4 && action == "revisions" && r.Method == http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			revID := strings.TrimSpace(parts[2])
			subAction := strings.TrimSpace(parts[3])
			switch subAction {
			case "approve":
				cur, err := eng.Store().GetTask(ctx, taskID)
				if err != nil {
					writeError(w, 404, "task not found")
					return
				}
				if !authorize(cur, taskID) {
					return
				}
				updated, rev, err := eng.SelectRevision(ctx, taskID, revID, false)
				if err != nil {
					writeError(w, 400, err.Error())
					return
				}
				writeJSON(w, 200, map[string]any{"task": updated, "revision": rev})
			case "reject":
				rev, err := eng.Store().RejectRevision(ctx, taskID, revID)
				if err != nil {
					writeError(w, 400, err.Error())
					return
				}
				writeJSON(w, 200, map[string]any{"revision": rev})
			case "rollback":
				updated, rev, err := eng.SelectRevision(ctx, taskID, revID, true)
				if err != nil {
					writeError(w, 400, err.Error())
					return
				}
				writeJSON(w, 200, map[string]any{"task": updated, "revision": rev})
			default:
				writeError(w, 404, "not found")
			}

		case len(parts) == 2 && action == "lessons":
			if r.Method != http.MethodGet {
				writeError(w, 405, "method not allowed")
				return
			}
			lessons, err := eng.Store().ListLessons(ctx, taskID, 40)
			if err != nil {
				writeError(w, 500, "failed to load lessons")
				return
			}
			writeJSON(w, 200, map[string]any{"lessons": lessons})

		default:
			writeError(w, 404, "not found")
		}
	}
}

func toolTasksList(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}
	var args struct {
		Goal   string `json:"goal"`
		Status string `json:"status"`
	}
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &args)
	}
	list, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{
		GoalDomain: tasks.GoalDomain(strings.TrimSpace(args.Goal)),
		Status:     tasks.TaskStatus(strings.TrimSpace(args.Status)),
		Limit:      50,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"tasks": list}, nil
}

func toolTasksLibraries(ctx context.Context, s *Store, _ string, _ json.RawMessage) (any, error) {
	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListLibraries(ctx)
}

func previewDraftTaskV2(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := tasks.ParseDraft(rawArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	payload, _ := json.Marshal(a)
	return agents.Draft{
		Title:       "Draft Task: " + a.Name,
		Summary:     fmt.Sprintf("%s · %s (%s) — saved as draft for owner review", a.GoalDomain, nonEmpty(a.ExecMode, "standalone"), nonEmpty(a.ScheduleKind, "interval")),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftTaskV2(ctx context.Context, s *Store, profileOrThreadID string, rawArgs json.RawMessage) (any, error) {
	a, err := tasks.ParseDraft(rawArgs)
	if err != nil {
		return nil, err
	}
	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}
	tainted := agents.IsContextTainted(ctx)
	lookupThreadID := agents.AgentThreadIDFromCtx(ctx)
	if lookupThreadID == "" {
		lookupThreadID = strings.TrimSpace(profileOrThreadID)
	}
	if !tainted && lookupThreadID != "" {
		if ts, _ := s.GetThreadTaint(ctx, lookupThreadID); ts > 0 {
			tainted = true
		}
	}
	created, err := eng.SaveDraft(ctx, a, tainted)
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "draft_saved", "task": created}, nil
}

func toolTasksRuns(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}
	var args struct {
		TaskID string `json:"taskId"`
		Limit  int    `json:"limit"`
	}
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &args)
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return nil, errors.New("taskId is required")
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	runs, err := eng.Store().ListRuns(ctx, taskID, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"taskId": taskID, "runs": runs, "count": len(runs)}, nil
}

func previewDraftTaskControl(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	var a tasks.Control
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return agents.Draft{}, err
	}
	eng, err := s.tasksEngine()
	if err != nil {
		return agents.Draft{}, err
	}
	a, tk, err := eng.ReviewControl(ctx, a)
	if err != nil {
		return agents.Draft{}, err
	}
	payload, _ := json.Marshal(a)
	summary := fmt.Sprintf("%s task %q (%s)", strings.ToUpper(a.Action), tk.Name, tk.ID)
	if a.Reason != "" {
		summary += " — " + a.Reason
	}
	return agents.Draft{
		Title:       "Task Control: " + tk.Name,
		Summary:     summary,
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftTaskControl(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var a tasks.Control
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return nil, err
	}
	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}
	return eng.ApplyControl(ctx, a, agents.IsContextTainted(ctx))
}

type draftKillSwitchArgs struct {
	Engaged bool   `json:"engaged"`
	Reason  string `json:"reason"`
}

func previewDraftKillSwitch(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	var a draftKillSwitchArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return agents.Draft{}, err
	}
	a.Reason = strings.TrimSpace(a.Reason)
	payload, _ := json.Marshal(a)
	title := "Engage Emergency Stop"
	summary := "Halt trading orders, tasks, and automated strategies immediately"
	if !a.Engaged {
		return agents.Draft{}, errors.New("resume requires owner step-up in the local UI")
	}
	if a.Reason != "" {
		summary += " — " + a.Reason
	}
	return agents.Draft{
		Title:       title,
		Summary:     summary,
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftKillSwitch(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var a draftKillSwitchArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return nil, err
	}
	if !a.Engaged {
		return nil, errors.New("resume requires owner step-up in the local UI")
	}
	why := nonEmpty(strings.TrimSpace(a.Reason), "agent_approved")
	ks, err := s.syncGlobalKill(ctx, a.Engaged, why, "agent_approved")
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "updated", "killSwitch": ks}, nil
}

func (h *HTTPHandler) tasksStreamSSE(w http.ResponseWriter, r *http.Request, token string, eng *tasks.Engine) {
	streamCtx, releaseStream, ok := h.acquireSSEStream(w, r, token)
	if !ok {
		return
	}
	defer releaseStream()

	subCh, unsubscribe := eng.Subscribe()
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	writeSSE := func(eventName string, payload any) bool {
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			return false
		}
		if _, wErr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); wErr != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	if !writeSSE("ready", map[string]any{"ok": true}) {
		return
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-streamCtx.Done():
			return
		case <-heartbeat.C:
			if !writeSSE("heartbeat", map[string]any{"timestamp": time.Now().UTC().UnixMilli()}) {
				return
			}
		case evt, ok := <-subCh:
			if !ok {
				return
			}
			evtName := string(evt.Event)
			if evtName == "" {
				evtName = "event"
			}
			if !writeSSE(evtName, evt) {
				return
			}
		}
	}
}

func matchesMiningRoundPhase(wanted, actual string) bool {
	w := strings.ToLower(strings.TrimSpace(wanted))
	a := strings.ToLower(strings.TrimSpace(actual))
	switch w {
	case "":
		return true
	case "commit":
		return a == "commit"
	case "reveal":
		return a == "reveal"
	case "settle", "settled":
		return a == "settled" || a == "settling"
	default:
		return a == w
	}
}

func taskMatchesWallet(t tasks.Task, walletID string) bool {
	cleanID := strings.TrimPrefix(strings.TrimSpace(walletID), "@wallet:")
	if cleanID == "" {
		return true
	}
	bound := strings.TrimPrefix(strings.TrimSpace(t.ExecutionBinding.WalletHandle), "@wallet:")
	return bound != "" && bound == cleanID
}

func (h *HTTPHandler) listActiveMiningTasks(ctx context.Context, walletID string) ([]tasks.Task, error) {
	if h == nil || h.store == nil {
		return nil, errors.New("task store unavailable")
	}
	eng, err := h.store.tasksEngine()
	if err != nil || eng == nil || eng.Store() == nil {
		return nil, errors.New("task engine unavailable")
	}
	all, err := eng.Store().ActiveMiningTasks(ctx)
	if err != nil {
		return nil, err
	}
	matched := make([]tasks.Task, 0, len(all))
	for _, tk := range all {
		if taskMatchesWallet(tk, walletID) {
			matched = append(matched, tk)
		}
	}
	return matched, nil
}

func (h *HTTPHandler) pauseMiningTasks(ctx context.Context, walletID, reason string) int {
	if h == nil || h.store == nil {
		return 0
	}
	eng, err := h.store.tasksEngine()
	if err != nil || eng == nil {
		return 0
	}
	targets, err := h.listActiveMiningTasks(ctx, walletID)
	if err != nil {
		return 0
	}
	paused := 0
	why := nonEmpty(reason, "mining wallet lifecycle")
	for _, tk := range targets {
		if _, pErr := eng.Pause(ctx, tk.ID, why); pErr == nil {
			paused++
		}
	}
	return paused
}
