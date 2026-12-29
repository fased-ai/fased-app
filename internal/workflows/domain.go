package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func strategyTaskIdentity(t tasks.Task) bool {
	return t.CreatedVia == "trade" && strings.HasPrefix(t.ID, "bot-")
}

func (s Runtime) Run(ctx context.Context, task tasks.Task, input tasks.RunInput) (tasks.RunOutput, error) {
	if strategyTaskIdentity(task) {
		return s.runStrategy(ctx, task, input)
	}
	if task.WorkflowGraph != nil && len(task.WorkflowGraph.Nodes) > 0 {
		return s.RunGraph(ctx, task, input)
	}
	return s.runDomain(ctx, task, input)
}

func (s Runtime) runTrading(ctx context.Context, task tasks.Task) (tasks.RunOutput, error) {
	walletID := strings.TrimPrefix(strings.TrimSpace(task.ExecutionBinding.WalletHandle), "@wallet:")
	strategyID := strings.ToLower(strings.TrimSpace(task.Attachments.StrategyID))
	if walletID != "" && strategyID == "auto-sweep" {
		return s.Sweep(ctx, walletID, task)
	}
	if task.Attachments.ScriptID != "" {
		ql, err := s.Lab()
		if err != nil {
			return tasks.RunOutput{}, err
		}
		rec, ok, err := ql.GetScript(ctx, task.Attachments.ScriptID)
		if err != nil {
			return tasks.RunOutput{}, err
		}
		if !ok {
			return tasks.RunOutput{}, fmt.Errorf("strategy %s unavailable", task.Attachments.ScriptID)
		}
		if err = task.CheckSource(rec.ID, rec.Source); err != nil {
			return tasks.RunOutput{}, err
		}
		bt, bErr := ql.RunBacktest(ctx, quantlab.BacktestRequest{
			ScriptID: rec.ID,
			Source:   rec.Source,
			Config: quantlab.BacktestConfig{
				Venue:    nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"),
				Symbol:   nonEmpty(task.ExecutionBinding.Symbol, "BTC"),
				Interval: "15m",
			},
		})
		if bErr != nil {
			return tasks.RunOutput{}, bErr
		}
		// Historical QuantLab backtests are strictly analytical simulations;
		// never report simulated backtest returns as realized PnLMicroUSD
		// (which governs real DailyLossCapUSD risk breakers).
		b, _ := json.Marshal(map[string]any{
			"simulated":          true,
			"scriptId":           rec.ID,
			"walletId":           walletID,
			"trades":             bt.Metrics.TradeCount,
			"winRate":            bt.Metrics.WinRatePct,
			"totalReturnPct":     bt.Metrics.TotalReturnPct,
			"simulatedReturnPct": bt.Metrics.TotalReturnPct,
			"sharpe":             bt.Metrics.AnnualizedSharpe,
		})
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "fasedscript_eval",
			DecisionSummary: fmt.Sprintf("Simulated backtest %s (%d trades, %.1f%% win, %.2f%% ret)", rec.Name, bt.Metrics.TradeCount, bt.Metrics.WinRatePct, bt.Metrics.TotalReturnPct),
			PnLMicroUSD:     0,
			OutcomeKind:     "neutral",
			SignalEmitted:   bt.Metrics.TradeCount > 0,
			ResultJSON:      string(b),
		}, nil
	}
	if walletID != "" {
		// A monitor can inspect its own wallet. The scheduler owns execution.
		ts, err := s.Trade()
		if err != nil {
			return tasks.RunOutput{}, err
		}
		rules, err := ts.ListSolanaTriggers(ctx, walletID, "")
		if err != nil {
			return tasks.RunOutput{}, err
		}
		b, _ := json.Marshal(map[string]any{"walletId": walletID, "triggersObserved": len(rules)})
		return tasks.RunOutput{Status: "completed", ActionTaken: "solana_triggers_check",
			DecisionSummary: fmt.Sprintf("Reviewed %d recent triggers for %s", len(rules), task.ExecutionBinding.WalletHandle), ResultJSON: string(b)}, nil
	}
	return tasks.RunOutput{
		Status:          "completed",
		ActionTaken:     "trading_monitor",
		DecisionSummary: fmt.Sprintf("Checked %s %s strategy rules", nonEmpty(task.ExecutionBinding.Venue, "paper"), nonEmpty(task.ExecutionBinding.Symbol, "SOL/USDC")),
	}, nil
}
func (s Runtime) runDomain(ctx context.Context, task tasks.Task, input tasks.RunInput) (tasks.RunOutput, error) {
	switch task.GoalDomain {
	case tasks.GoalNews:
		wi, err := s.Intel()
		if err != nil {
			return tasks.RunOutput{Status: "completed", ActionTaken: "news_skip", DecisionSummary: "News feed engine uninitialized"}, nil
		}
		events, err := wi.ListEvents(ctx, worldintel.EventFilter{Limit: 25})
		if err != nil {
			return tasks.RunOutput{}, err
		}
		highCount := 0
		for _, ev := range events {
			if ev.Urgency >= 0.7 {
				highCount++
			}
		}
		b, _ := json.Marshal(map[string]any{"events": len(events), "highUrgency": highCount})
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "news_scan",
			DecisionSummary: fmt.Sprintf("Scanned %d news events (%d high urgency)", len(events), highCount),
			SignalEmitted:   highCount > 0,
			ThresholdHit:    highCount > 0,
			ResultJSON:      string(b),
		}, nil

	case tasks.GoalTrading:
		return s.runTrading(ctx, task)

	case tasks.GoalMining:
		return s.MiningTask(ctx, task, input)
	case tasks.GoalMonitoring, tasks.GoalNotifications, tasks.GoalPortfolio:
		walletID := strings.TrimPrefix(strings.TrimSpace(task.ExecutionBinding.WalletHandle), "@wallet:")
		if task.GoalDomain == tasks.GoalPortfolio && walletID != "" && strings.EqualFold(strings.TrimSpace(task.Attachments.StrategyID), "auto-sweep") {
			return s.Sweep(ctx, walletID, task)
		}
		if task.TemplateID == "tpl-macro-risk-guard" {
			mg := task.Constraints.EffectiveMacroGuard()
			preMin := mg.PreEventMin
			postMin := mg.PostEventMin
			impacts := mg.Impacts
			if !mg.Enabled {
				preMin = 15
				postMin = 15
				impacts = []string{"high"}
			}
			if md, mErr := s.Market(); mErr == nil && md != nil {
				if active, ev, minTo := md.ActiveMacroWindow(ctx, preMin, postMin, impacts); active {
					pausedCount := 0
					if eng := s.LoadedTasks(); eng != nil {
						if list, lErr := eng.ListTasks(ctx, tasks.TaskFilter{GoalDomain: tasks.GoalTrading, Status: tasks.StatusActive, Limit: 50}); lErr == nil {
							for _, tk := range list {
								if tk.ID == task.ID {
									continue
								}
								_, _ = eng.Pause(ctx, tk.ID, fmt.Sprintf("Macro Risk Guard: %s (%s)", ev.Title, ev.ShortLabel))
								pausedCount++
							}
						}
					}
					b, _ := json.Marshal(map[string]any{"event": ev.Title, "shortLabel": ev.ShortLabel, "minutesToEvent": minTo, "pausedTasks": pausedCount})
					return tasks.RunOutput{
						Status:          "completed",
						ActionTaken:     "macro_risk_guard_triggered",
						DecisionSummary: fmt.Sprintf("Macro catalyst %s (%s) in window (%dm); paused %d active trading task(s)", ev.Title, ev.ShortLabel, minTo, pausedCount),
						SignalEmitted:   true,
						ThresholdHit:    true,
						ResultJSON:      string(b),
					}, nil
				}
			}
			return tasks.RunOutput{
				Status:          "completed",
				ActionTaken:     "macro_risk_guard_clear",
				DecisionSummary: fmt.Sprintf("Macro Risk Guard clear (no %s catalysts within -%dm/+%dm)", strings.Join(impacts, "/"), preMin, postMin),
			}, nil
		}
		if task.TemplateID == "tpl-drawdown-breaker" {
			st, dErr := s.Drawdown(ctx)
			if dErr != nil {
				return tasks.RunOutput{Status: "completed", ActionTaken: "drawdown_check_unavailable", DecisionSummary: dErr.Error()}, nil
			}
			b, _ := json.Marshal(st)
			summary := fmt.Sprintf("Portfolio equity $%.2f (peak $%.2f, DD %.2f%% / $%.2f)", st.TotalEquityUSD, st.DailyPeakEquityUSD, st.DrawdownPct, st.DrawdownUSD)
			if st.Tripped {
				summary = "TRIPPED: " + nonEmpty(st.TrippedReason, summary)
			}
			return tasks.RunOutput{
				Status:          "completed",
				ActionTaken:     "drawdown_breaker_audit",
				DecisionSummary: summary,
				SignalEmitted:   st.Tripped,
				ThresholdHit:    st.Tripped,
				ResultJSON:      string(b),
			}, nil
		}
		killed := s.Killed(ctx)
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "watchdog_ok",
			DecisionSummary: fmt.Sprintf("Watchdog check complete (globalKill=%v)", killed),
			ThresholdHit:    killed,
		}, nil

	default:
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "task_executed",
			DecisionSummary: fmt.Sprintf("Executed %s (%s)", task.Name, input.TriggerSource),
		}, nil
	}
}

func (s Runtime) Sweep(ctx context.Context, walletID string, task tasks.Task) (tasks.RunOutput, error) {
	if s.Killed(ctx) {
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "wallet_auto_sweep_killed",
			DecisionSummary: "Auto-sweep skipped while global kill switch is active",
			ThresholdHit:    true,
		}, nil
	}
	plan, err := s.PlanSweep(ctx, walletID)
	if err != nil {
		return tasks.RunOutput{Status: "failed", DecisionSummary: err.Error()}, err
	}
	if !plan.Eligible || plan.Destination == "" {
		b, _ := json.Marshal(plan)
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "wallet_auto_sweep_idle",
			DecisionSummary: nonEmpty(plan.Reason, "No excess balance eligible to sweep"),
			ResultJSON:      string(b),
		}, nil
	}
	destLabel := nonEmpty(plan.DestinationLabel, plan.Destination)
	if task.ApprovalPolicy == tasks.ApprovalManual || task.GoalDomain != tasks.GoalMining && (task.ApprovalPolicy != tasks.ApprovalAuto || task.Tainted) {
		b, _ := json.Marshal(plan)
		return tasks.RunOutput{
			Status:          "completed",
			ActionTaken:     "wallet_auto_sweep_preview",
			DecisionSummary: fmt.Sprintf("Sweep ready -> %s (%s SOL, %d tokens; manual approval required)", destLabel, nonEmpty(plan.SweepSOL, "0"), len(plan.TokenSweeps)),
			SignalEmitted:   true,
			ThresholdHit:    true,
			ResultJSON:      string(b),
		}, nil
	}

	if task.GoalDomain != tasks.GoalMining {
		if cluster := task.ExecutionBinding.Cluster; cluster != "" && cluster != plan.SourceCluster {
			return tasks.RunOutput{}, fmt.Errorf("sweep environment changed")
		}
		plan.TaskLimitUSD = task.Constraints.MaxSpendUSD
	}
	authorize := func(ctx context.Context) error {
		if task.GoalDomain == tasks.GoalMining {
			return nil
		}
		if task.Constraints.MaxSpendLamports > 0 && plan.SweepLamports > task.Constraints.MaxSpendLamports {
			return fmt.Errorf("sweep exceeds task lamport limit")
		}
		if plan.WalletID != walletID || task.ExecutionBinding.AccountID != "" || strings.TrimPrefix(task.ExecutionBinding.WalletHandle, "@wallet:") != walletID {
			return fmt.Errorf("sweep wallet binding changed")
		}
		return s.requireGrant(ctx, task)
	}
	if err := authorize(ctx); err != nil {
		return tasks.RunOutput{}, err
	}
	executed, runErr := s.SubmitSweep(ctx, plan, task.ID, authorize)
	b, _ := json.Marshal(map[string]any{
		"walletId":    walletID,
		"destination": plan.Destination,
		"executed":    executed,
		"sweepSol":    plan.SweepSOL,
		"tokens":      len(plan.TokenSweeps),
	})
	if runErr != nil {
		status := "failed"
		if errors.Is(runErr, custody.ErrAmbiguousState) || len(executed) > 0 {
			status = "uncertain"
		}
		return tasks.RunOutput{Status: status, DecisionSummary: runErr.Error(), ResultJSON: string(b)}, runErr
	}
	return tasks.RunOutput{
		Status:          "completed",
		ActionTaken:     "wallet_auto_sweep",
		DecisionSummary: fmt.Sprintf("Submitted %d transfer(s) to %s", len(executed), destLabel),
		SignalEmitted:   len(executed) > 0,
		ThresholdHit:    len(executed) > 0,
		ResultJSON:      string(b),
	}, nil
}
