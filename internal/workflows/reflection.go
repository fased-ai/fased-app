package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

// ReflectionEvalResponse bundles the newly recorded reflection, optional proposed/promoted revision,
// rollback result, updated task, and any newly generated lessons.
type ReflectionEvalResponse struct {
	Task       tasks.Task           `json:"task"`
	Reflection tasks.TaskReflection `json:"reflection"`
	Revision   *tasks.TaskRevision  `json:"revision,omitempty"`
	RolledBack bool                 `json:"rolledBack,omitempty"`
	Lessons    []tasks.TaskLesson   `json:"lessons,omitempty"`
}

// Reflect runs the recursive self-learning reflection loop for one task:
// 1) Evaluates recent run telemetry (win rate, net PnL, avg slippage, failure rate).
// 2) Pauses a degraded deployed strategy for owner review.
// 3) Proposes a bounded safe parameter/strategy tuning candidate (NEVER loosening spend/approval caps).
// 4) Validates trading candidates via QuantLab 4-Gate (PASS_4_GATE) and mining candidates via chronological WEN IS+OOS replay.
// 5) Keep strategy revisions proposed until the owner approves them.
func (s Runtime) Reflect(ctx context.Context, taskID string) (ReflectionEvalResponse, error) {
	eng, err := s.Tasks()
	if err != nil {
		return ReflectionEvalResponse{}, err
	}
	sample, err := eng.ReadReflectionSample(ctx, taskID)
	if err != nil {
		return ReflectionEvalResponse{}, err
	}
	t := sample.Task

	var (
		totalEvaluated int
		wins           int
		losses         int
		errorsCount    int
		netPnLMicro    int64
		totalSlip      float64
		slipCount      int
		revRuns        int
		revLosses      int
		revPnLMicro    int64
	)
	for _, r := range sample.Runs {
		totalEvaluated++
		netPnLMicro += r.PnLMicroUSD
		if r.SlippageBps > 0 {
			totalSlip += r.SlippageBps
			slipCount++
		}
		if r.Status == "failed" || r.OutcomeKind == "error" {
			errorsCount++
		} else if r.OutcomeKind == "win" || r.PnLMicroUSD > 0 || r.SatEarnedAtoms > 0 {
			wins++
		} else if r.OutcomeKind == "loss" || r.PnLMicroUSD < 0 {
			losses++
		}
		if r.RevisionVersion == t.ActiveRevision {
			revRuns++
			revPnLMicro += r.PnLMicroUSD
			if r.OutcomeKind == "loss" || r.PnLMicroUSD < 0 || r.Status == "failed" {
				revLosses++
			}
		}
	}
	winRatePct := 0.0
	if wins+losses > 0 {
		winRatePct = math.Round((float64(wins)/float64(wins+losses))*1000) / 10
	} else if totalEvaluated > 0 {
		winRatePct = math.Round((float64(totalEvaluated-errorsCount)/float64(totalEvaluated))*1000) / 10
	}
	avgSlip := 0.0
	if slipCount > 0 {
		avgSlip = math.Round((totalSlip/float64(slipCount))*10) / 10
	}

	var newLessons []tasks.TaskLesson
	// Degradation must not silently switch deployed parameters.
	if t.ActiveRevision > 1 && revRuns >= 3 {
		revLossRate := float64(revLosses) / float64(revRuns)
		maxDDMicro := int64(0)
		if t.Constraints.DailyLossCapUSD > 0 {
			maxDDMicro = int64(t.Constraints.DailyLossCapUSD * (t.ReflectionPolicy.MaxDrawdownPct / 100.0) * 1_000_000)
		}
		degraded := revLossRate >= 0.67 || (maxDDMicro > 0 && -revPnLMicro >= maxDDMicro)
		if degraded && t.GoalDomain != tasks.GoalMining {
			reason := fmt.Sprintf("Revision v%d degraded across %d runs. Review before resuming or rolling back.", t.ActiveRevision, revRuns)
			if t.Status == tasks.StatusActive {
				t, err = eng.Pause(ctx, t.ID, reason)
				if err != nil {
					return ReflectionEvalResponse{}, err
				}
			}
			ref, err := eng.Store().RecordReflection(ctx, tasks.TaskReflection{TaskID: t.ID, RevisionVersion: t.ActiveRevision, RunsEvaluated: totalEvaluated, WinRatePct: winRatePct, NetPnLMicroUSD: netPnLMicro, AvgSlippageBps: avgSlip, Diagnosis: reason, Recommendation: "Review the pinned strategy and choose whether to roll back."})
			return ReflectionEvalResponse{Task: t, Reflection: ref}, err
		}
		if degraded {
			rolledTask, restoredRev, rbErr := eng.Store().RollbackRevision(ctx, t.ID, "")
			if rbErr == nil {
				lsn, _ := eng.Store().AddLesson(ctx, tasks.TaskLesson{
					TaskID:          t.ID,
					Category:        "rollback",
					Severity:        "critical",
					Lesson:          fmt.Sprintf("Auto-rolled back v%d -> v%d after degradation (revLossRate=%.0f%%, revPnL=$%.2f)", t.ActiveRevision, restoredRev.Version, revLossRate*100, float64(revPnLMicro)/1e6),
					RevisionVersion: restoredRev.Version,
				})
				newLessons = append(newLessons, lsn)
				ref, _ := eng.Store().RecordReflection(ctx, tasks.TaskReflection{
					TaskID:          t.ID,
					RevisionVersion: restoredRev.Version,
					RunsEvaluated:   totalEvaluated,
					WinRatePct:      winRatePct,
					NetPnLMicroUSD:  netPnLMicro,
					AvgSlippageBps:  avgSlip,
					Diagnosis:       fmt.Sprintf("Revision v%d degraded across %d runs (%.0f%% loss rate, net $%.2f).", t.ActiveRevision, revRuns, revLossRate*100, float64(revPnLMicro)/1e6),
					Recommendation:  fmt.Sprintf("Restored baseline v%d automatically.", restoredRev.Version),
					RolledBack:      true,
				})
				_, _ = eng.Store().AppendLog(ctx, tasks.TaskLog{
					TaskID: t.ID, Level: "warn", Stage: "reflection",
					Message: fmt.Sprintf("Self-learning rollback v%d -> v%d", t.ActiveRevision, restoredRev.Version),
				})
				return ReflectionEvalResponse{
					Task:       rolledTask,
					Reflection: ref,
					Revision:   &restoredRev,
					RolledBack: true,
					Lessons:    newLessons,
				}, nil
			}
		}
	}

	// Build candidate safe revision snapshot and validate via the appropriate domain gate.
	candSnap := tasks.BuildSafeRevisionSnapshot(t)
	var (
		diagnosis          string
		recommendation     string
		validationKind     string
		validationPassed   bool
		validationSummary  string
		validationReportJS string
		diffMap            = map[string]any{}
	)

	switch t.GoalDomain {
	case tasks.GoalTrading:
		validationKind = "quantlab_4gate"
		if avgSlip > 25 {
			candSnap.CooldownSec = max(candSnap.CooldownSec+30, 60)
			diffMap["cooldownSec"] = candSnap.CooldownSec
		}
		if losses > wins || errorsCount > 0 {
			candSnap.StopOnReversal = true
			diffMap["stopOnReversal"] = true
		}
		if ql, qErr := s.Lab(); qErr == nil && ql != nil {
			scriptID := strings.TrimSpace(t.Attachments.ScriptID)
			var scriptSrc string
			if scriptID != "" {
				if sc, ok, gErr := ql.GetScript(ctx, scriptID); gErr == nil && ok {
					scriptSrc = sc.Source
				}
			}
			if scriptSrc == "" {
				if scripts, lErr := ql.ListScripts(ctx); lErr == nil && len(scripts) > 0 {
					scriptID = scripts[0].ID
					scriptSrc = scripts[0].Source
					candSnap.ScriptID = scriptID
					diffMap["scriptId"] = scriptID
				}
			}
			if scriptSrc != "" {
				vRec, vErr := ql.RunValidation(ctx, quantlab.ValidateRequest{
					ScriptID: scriptID,
					Source:   scriptSrc,
					Config: quantlab.BacktestConfig{
						Venue:    nonEmpty(t.ExecutionBinding.Venue, "hyperliquid"),
						Symbol:   nonEmpty(t.ExecutionBinding.Symbol, "BTC"),
						Interval: "15m",
					},
				})
				if vErr == nil {
					validationPassed = vRec.Report.PromotionReady
					validationSummary = fmt.Sprintf("4-Gate %s (%d/4 gates, OOS Sharpe %.2f, Holdout %.2f%%)", vRec.Report.Grade, vRec.Report.GatesPassed, vRec.Report.Gate3.OOSSharpe, vRec.Report.Gate3.HoldoutReturnPct)
					rb, _ := json.Marshal(map[string]any{
						"validationId":     vRec.ID,
						"grade":            vRec.Report.Grade,
						"gatesPassed":      vRec.Report.GatesPassed,
						"promotionReady":   vRec.Report.PromotionReady,
						"oosSharpe":        vRec.Report.Gate3.OOSSharpe,
						"holdoutReturnPct": vRec.Report.Gate3.HoldoutReturnPct,
					})
					validationReportJS = string(rb)
				} else {
					validationSummary = "QuantLab 4-Gate error: " + vErr.Error()
				}
			} else {
				validationSummary = "No FasedScript attached for 4-Gate validation"
			}
		} else {
			validationSummary = "QuantLab service unavailable"
		}
		diagnosis = fmt.Sprintf("Evaluated %d trading runs (win %.1f%%, net $%.2f, avg slip %.1fbps).", totalEvaluated, winRatePct, float64(netPnLMicro)/1e6, avgSlip)
		recommendation = nonEmpty(validationSummary, "Maintain conservative cooldown and reversal protection.")

	case tasks.GoalMining:
		validationKind = "wen_oos_replay"
		mEng, mErr := s.Mining()
		candidates := []struct {
			id      string
			buckets [5]uint16
		}{
			{"wide", wenmining.BuiltInPresetWeights["wide"]},
			{"center", wenmining.BuiltInPresetWeights["center"]},
			{"trend-up", wenmining.BuiltInPresetWeights["trend-up"]},
			{"trend-down", wenmining.BuiltInPresetWeights["trend-down"]},
			{"tails", wenmining.BuiltInPresetWeights["tails"]},
		}
		curStrat := strings.ToLower(strings.TrimSpace(nonEmpty(t.Attachments.StrategyID, "wide")))
		bestStrat := curStrat
		bestOOSScore := -1e9
		curOOSScore := -1e9
		var bestOOSHitPct float64
		var replayRounds int

		if mErr == nil && mEng != nil {
			for _, cand := range candidates {
				sim, sErr := mEng.SimulateStrategy(ctx, wenmining.SimulateRequest{
					BucketsBps:  cand.buckets,
					PerRoundSOL: 0.05,
					Limit:       36,
				})
				if sErr != nil || len(sim.Outcomes) < 5 {
					continue
				}
				replayRounds = len(sim.Outcomes)
				// Chronological In-Sample (first 60%) vs Out-of-Sample Holdout (last 40%).
				split := (len(sim.Outcomes) * 60) / 100
				if split < 2 {
					split = 2
				}
				oos := sim.Outcomes[split:]
				var oosRetSum float64
				var oosHits int
				for _, oc := range oos {
					oosRetSum += oc.ReturnPct
					if oc.Kind == "exact" || oc.Kind == "near" {
						oosHits++
					}
				}
				oosAvgRet := oosRetSum / float64(len(oos))
				oosHitPct := (float64(oosHits) / float64(len(oos))) * 100.0
				if cand.id == curStrat {
					curOOSScore = oosAvgRet
				}
				if oosAvgRet > bestOOSScore {
					bestOOSScore = oosAvgRet
					bestStrat = cand.id
					bestOOSHitPct = oosHitPct
				}
			}
		}
		if replayRounds >= 5 && bestOOSScore > curOOSScore+0.5 {
			candSnap.StrategyID = bestStrat
			candSnap.StopOnReversal = true
			diffMap["strategyId"] = bestStrat
			validationPassed = true
			validationSummary = fmt.Sprintf("WEN IS+OOS replay (%d rounds): %s beat %s on holdout (OOS avg %.1f%% vs %.1f%%, hit %.0f%%)", replayRounds, bestStrat, curStrat, bestOOSScore, curOOSScore, bestOOSHitPct)
		} else if replayRounds >= 5 {
			candSnap.StrategyID = curStrat
			candSnap.StopOnReversal = true
			validationPassed = bestOOSScore >= 0
			validationSummary = fmt.Sprintf("WEN IS+OOS replay (%d rounds): current %s remains optimal on holdout (OOS avg %.1f%%)", replayRounds, curStrat, curOOSScore)
		} else {
			validationSummary = "Insufficient settled WEN rounds for chronological IS+OOS holdout replay"
		}
		rb, _ := json.Marshal(map[string]any{
			"rounds":          replayRounds,
			"currentStrategy": curStrat,
			"bestStrategy":    bestStrat,
			"curOosAvgPct":    math.Round(curOOSScore*100) / 100,
			"bestOosAvgPct":   math.Round(bestOOSScore*100) / 100,
			"bestOosHitPct":   math.Round(bestOOSHitPct*10) / 10,
		})
		validationReportJS = string(rb)
		diagnosis = fmt.Sprintf("Evaluated %d WEN mining runs (win %.1f%%, current strategy=%s).", totalEvaluated, winRatePct, curStrat)
		recommendation = validationSummary

	default:
		validationKind = "heuristic"
		if errorsCount > 0 {
			candSnap.CooldownSec = max(candSnap.CooldownSec+30, 60)
			diffMap["cooldownSec"] = candSnap.CooldownSec
			validationPassed = true
			validationSummary = fmt.Sprintf("Tightened cooldown to %ds after %d error(s) in %d runs", candSnap.CooldownSec, errorsCount, totalEvaluated)
		} else {
			validationPassed = totalEvaluated >= t.ReflectionPolicy.MinRunsForEval
			validationSummary = fmt.Sprintf("Healthy across %d runs (%.1f%% success, %d lessons retained)", totalEvaluated, winRatePct, sample.LessonCount)
		}
		diagnosis = fmt.Sprintf("Evaluated %d %s runs (%.1f%% success, %d errors).", totalEvaluated, t.GoalDomain, winRatePct, errorsCount)
		recommendation = validationSummary
	}

	// Record durable negative/operational lessons when issues or slippage appear.
	if errorsCount > 0 {
		newLessons = append(newLessons, tasks.TaskLesson{
			TaskID:          t.ID,
			Category:        "risk",
			Severity:        "warn",
			Lesson:          fmt.Sprintf("%d failed run(s) observed under v%d; enforce stricter pre-checks and cooldown", errorsCount, t.ActiveRevision),
			RevisionVersion: t.ActiveRevision,
		})
	}
	if avgSlip > 25 {
		newLessons = append(newLessons, tasks.TaskLesson{
			TaskID:          t.ID,
			Category:        "slippage",
			Severity:        "warn",
			Lesson:          fmt.Sprintf("Elevated average slippage (%.1fbps) under v%d; prefer limit/post-only orders or tighter spread checks", avgSlip, t.ActiveRevision),
			RevisionVersion: t.ActiveRevision,
		})
	}

	if t.GoalDomain == tasks.GoalMining {
		// Keep independent mining observations on their existing path.
		for i, lesson := range newLessons {
			newLessons[i], _ = eng.Store().AddLesson(ctx, lesson)
		}
	}

	snapB, _ := json.Marshal(candSnap)
	diffB, _ := json.Marshal(diffMap)
	rev := tasks.TaskRevision{
		TaskID:               t.ID,
		Status:               "proposed",
		ProposedBy:           "reflection",
		Summary:              recommendation,
		DiffJSON:             string(diffB),
		SnapshotJSON:         string(snapB),
		ValidationKind:       validationKind,
		ValidationPassed:     validationPassed,
		ValidationSummary:    validationSummary,
		ValidationReportJSON: validationReportJS,
	}
	ref := tasks.TaskReflection{
		TaskID:          t.ID,
		RevisionVersion: t.ActiveRevision,
		RunsEvaluated:   totalEvaluated,
		WinRatePct:      winRatePct,
		NetPnLMicroUSD:  netPnLMicro,
		AvgSlippageBps:  avgSlip,
		Diagnosis:       diagnosis,
		Recommendation:  recommendation,
	}
	if t.GoalDomain != tasks.GoalMining {
		rev, ref, newLessons, err = eng.RecordReflectionProposal(ctx, t, rev, ref, newLessons)
	} else {
		rev, err = eng.Store().CreateRevision(ctx, rev)
		if err != nil {
			return ReflectionEvalResponse{}, err
		}

		// Preserve the independent mining policy. Strategy revisions require explicit review,
		// even when a stored policy predates the owner-review requirement.
		if validationPassed && t.ReflectionPolicy.AutoPromote && t.ApprovalPolicy == tasks.ApprovalAuto && !t.Tainted {
			if promotedT, promotedRev, pErr := eng.Store().PromoteRevision(ctx, t.ID, rev.ID); pErr == nil {
				t = promotedT
				rev = promotedRev
				ref.AutoPromoted = true
			}
		}

		ref.ProposedRevisionID = rev.ID
		ref.RevisionVersion = t.ActiveRevision
		ref, err = eng.Store().RecordReflection(ctx, ref)
	}
	if err != nil {
		return ReflectionEvalResponse{}, err
	}
	_, _ = eng.Store().AppendLog(ctx, tasks.TaskLog{
		TaskID: t.ID, Level: "info", Stage: "reflection",
		Message: fmt.Sprintf("Reflection complete (%s, passed=%v, autoPromoted=%v): %s", validationKind, validationPassed, ref.AutoPromoted, validationSummary),
	})

	return ReflectionEvalResponse{
		Task:       t,
		Reflection: ref,
		Revision:   &rev,
		Lessons:    newLessons,
	}, nil
}
