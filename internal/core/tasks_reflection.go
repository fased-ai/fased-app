package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/wenmining"
	"github.com/fased-ai/fased-app/internal/worldintel"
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

func (s *Store) dispatchTaskNotifications(ctx context.Context, task tasks.Task, run tasks.TaskRun) {
	if s == nil || len(task.ExecutionBinding.NotificationChannels) == 0 {
		return
	}
	autoSvc, err := s.automationService()
	if err != nil || autoSvc == nil {
		return
	}
	severity := "info"
	tone := "success"
	eventKey := "runs"
	urgency := 0.55
	sound := ""
	if run.Status == "failed" {
		severity = "critical"
		tone = "error"
		eventKey = "failures"
		urgency = 0.90
		sound = "error"
	} else if run.ThresholdHit {
		severity = "warn"
		tone = "warn"
		urgency = 0.80
	}
	channels := strings.Join(task.ExecutionBinding.NotificationChannels, ", ")
	body := nonEmpty(run.DecisionSummary, run.Error)
	if body == "" {
		body = fmt.Sprintf("Task %s finished (%s)", task.Name, run.Status)
	}
	_, _ = autoSvc.RecordNotification(ctx, automation.Notification{
		Source:      automation.SourceTasks,
		Category:    "task_run",
		EventKey:    eventKey,
		Kind:        "task",
		Severity:    severity,
		Tone:        tone,
		Sound:       sound,
		Title:       fmt.Sprintf("[%s] %s", strings.ToUpper(string(task.GoalDomain)), task.Name),
		Body:        fmt.Sprintf("%s (channels: %s)", body, channels),
		ActionRoute: "tasks",
		ActionLabel: "View",
		DedupeKey:   "task-run:" + run.ID,
		Urgency:     urgency,
		Untrusted:   task.Tainted,
	})
}

// executeTaskWorkflowGraph runs a task's visual n8n-style WorkflowGraph in deterministic topological order
// and emits structured nodeTraces inside ResultJSON alongside the aggregated RunOutput.
func (s *Store) executeTaskWorkflowGraph(ctx context.Context, task tasks.Task, input tasks.RunInput) (tasks.RunOutput, error) {
	ordered, err := tasks.TopologicalOrder(task.WorkflowGraph)
	if err != nil {
		return tasks.RunOutput{Status: "failed", DecisionSummary: err.Error()}, err
	}
	traces := make([]tasks.NodeTrace, 0, len(ordered))
	var finalOut tasks.RunOutput
	finalOut.Status = "completed"
	var summaries []string
	graphContext := map[string]any{
		"trigger": input.TriggerSource,
		"topic":   input.EventTopic,
	}

	for _, node := range ordered {
		nStart := time.Now()
		trace := tasks.NodeTrace{
			NodeID:  node.ID,
			Kind:    node.Kind,
			Subtype: node.Subtype,
			Label:   node.Label,
			Status:  "completed",
		}
		switch node.Kind {
		case tasks.NodeKindTrigger:
			trace.Summary = fmt.Sprintf("Triggered via %s", nonEmpty(input.TriggerSource, string(task.ScheduleKind)))

		case tasks.NodeKindData:
			switch strings.ToLower(strings.TrimSpace(node.Subtype)) {
			case "world_intel":
				if wi, wErr := s.worldIntelService(); wErr == nil && wi != nil {
					evs, _ := wi.ListEvents(ctx, worldintel.EventFilter{MinUrgency: 0.6, Limit: 5})
					graphContext["intelCount"] = len(evs)
					if len(evs) > 0 {
						graphContext["topCatalyst"] = evs[0].Title
						graphContext["topUrgency"] = evs[0].Urgency
						graphContext["topSentiment"] = evs[0].Sentiment
						trace.Summary = fmt.Sprintf("%d urgent catalysts (top: %s %.0f%%)", len(evs), evs[0].Sentiment, evs[0].Urgency*100)
						if evs[0].Urgency >= 0.75 {
							finalOut.ThresholdHit = true
						}
					} else {
						trace.Summary = "No urgent catalysts in window"
					}
				} else {
					trace.Summary = "WorldIntel offline"
				}
			case "wen_round":
				if mEng, mErr := s.wenMiningEngine(); mErr == nil && mEng != nil {
					cl := nonEmpty(task.ExecutionBinding.Cluster, "devnet")
					rd := mEng.CurrentRound(ctx, cl)
					graphContext["roundSlot"] = rd.RoundSlot
					graphContext["moveBps"] = rd.MoveBps
					trace.Summary = fmt.Sprintf("Round #%d (%s, move %dbps)", rd.RoundSlot, cl, rd.MoveBps)
				} else {
					trace.Summary = "WEN mining round feed unavailable"
				}
			case "orderflow_composite":
				base := marketdata.NormalizeBaseAsset(nonEmpty(configString(node.Config, "base"), nonEmpty(task.ExecutionBinding.Symbol, "BTC")))
				winSec := int64(configFloat(node.Config, "windowSec", 3600))
				if md, mErr := s.marketDataService(); mErr == nil && md != nil {
					comp, cErr := md.GetCrossExchangeComposite(ctx, base, winSec)
					if cErr == nil {
						graphContext["base"] = comp.Base
						graphContext["compositeCvdUsd"] = comp.CompositeCVDUSD
						graphContext["fundingWeighted"] = comp.FundingWeighted
						graphContext["totalOiUsd"] = comp.TotalOIUSD
						graphContext["totalLiqUsd"] = comp.TotalLiqUSD
						graphContext["activeVenues"] = comp.ActiveVenues
						trace.Summary = fmt.Sprintf("%s composite (%d venues): CVD $%.0f, OI $%.0fM, funding %.4f%%", comp.Base, comp.ActiveVenues, comp.CompositeCVDUSD, comp.TotalOIUSD/1e6, comp.FundingWeighted*100)
					} else {
						trace.Summary = fmt.Sprintf("%s composite unavailable", base)
					}
				} else {
					trace.Summary = fmt.Sprintf("Composite orderflow %s ready", base)
				}
			case "liquidation_feed":
				base := marketdata.NormalizeBaseAsset(nonEmpty(configString(node.Config, "base"), nonEmpty(task.ExecutionBinding.Symbol, "BTC")))
				minLiq := configFloat(node.Config, "minNotionalUsd", 100000)
				if md, mErr := s.marketDataService(); mErr == nil && md != nil {
					liqs, lErr := md.GetLiquidations(ctx, base, configString(node.Config, "venue"), 0, 0, 50)
					if lErr == nil {
						var totalUSD float64
						for _, lq := range liqs {
							totalUSD += lq.NotionalUSD
						}
						graphContext["liqCount"] = len(liqs)
						graphContext["liqNotionalUsd"] = totalUSD
						if totalUSD >= minLiq {
							finalOut.ThresholdHit = true
						}
						trace.Summary = fmt.Sprintf("%s liquidations: %d prints ($%.0f notional)", base, len(liqs), totalUSD)
					} else {
						trace.Summary = fmt.Sprintf("%s liquidations unavailable", base)
					}
				} else {
					trace.Summary = fmt.Sprintf("Liquidation feed %s ready", base)
				}
			case "tpo_profile":
				venue := nonEmpty(configString(node.Config, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(node.Config, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				iv := nonEmpty(configString(node.Config, "interval"), "30m")
				if md, mErr := s.marketDataService(); mErr == nil && md != nil {
					tpo, tErr := md.ComputeTPOProfile(ctx, venue, sym, iv, 48)
					if tErr == nil {
						graphContext["tpoPoc"] = tpo.POC
						graphContext["tpoVah"] = tpo.VAH
						graphContext["tpoVal"] = tpo.VAL
						graphContext["tpoIbh"] = tpo.IBH
						graphContext["tpoIbl"] = tpo.IBL
						trace.Summary = fmt.Sprintf("%s %s TPO: POC=%.2f VA=[%.2f..%.2f]", venue, sym, tpo.POC, tpo.VAL, tpo.VAH)
					} else {
						trace.Summary = fmt.Sprintf("%s %s TPO unavailable", venue, sym)
					}
				} else {
					trace.Summary = fmt.Sprintf("TPO profile %s %s ready", venue, sym)
				}
			default:
				venue := nonEmpty(configString(node.Config, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(node.Config, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				iv := nonEmpty(configString(node.Config, "interval"), "15m")
				graphContext["venue"] = venue
				graphContext["symbol"] = sym
				graphContext["interval"] = iv
				if md, mErr := s.marketDataService(); mErr == nil && md != nil {
					cs, cErr := md.GetCandles(ctx, venue, sym, iv, marketdata.TransformOptions{Style: marketdata.StyleStandard}, 48)
					if cErr == nil && len(cs.Candles) > 0 {
						last := cs.Candles[len(cs.Candles)-1]
						recentHigh := cs.Candles[0].High
						recentLow := cs.Candles[0].Low
						for _, c := range cs.Candles[1:] {
							if c.High > recentHigh {
								recentHigh = c.High
							}
							if c.Low < recentLow {
								recentLow = c.Low
							}
						}
						dipFromHighPct := 0.0
						if recentHigh > 0 && last.Close < recentHigh {
							dipFromHighPct = ((recentHigh - last.Close) / recentHigh) * 100
						}
						changePct := 0.0
						if cs.Candles[0].Close > 0 {
							changePct = ((last.Close - cs.Candles[0].Close) / cs.Candles[0].Close) * 100
						}
						graphContext["lastPrice"] = last.Close
						graphContext["recentHigh"] = recentHigh
						graphContext["recentLow"] = recentLow
						graphContext["dipFromHighPct"] = dipFromHighPct
						graphContext["changePct"] = changePct
						graphContext["candleCount"] = len(cs.Candles)
						trace.Summary = fmt.Sprintf("%s %s %s close=%.4f (dip %.2f%%)", venue, sym, iv, last.Close, dipFromHighPct)
					} else {
						trace.Summary = fmt.Sprintf("%s %s candles unavailable", venue, sym)
					}
				} else {
					trace.Summary = fmt.Sprintf("Market feed %s %s ready", venue, sym)
				}
			}

		case tasks.NodeKindCondition:
			condSub := strings.ToLower(strings.TrimSpace(node.Subtype))
			scriptID := nonEmpty(configString(node.Config, "scriptId"), task.Attachments.ScriptID)
			_, hasMinUrg := node.Config["minUrgency"]
			_, hasDip := node.Config["dipPct"]
			_, hasMinPrice := node.Config["minPrice"]
			_, hasMaxPrice := node.Config["maxPrice"]
			minUrg := configFloat(node.Config, "minUrgency", 0.70)
			condPassed := false
			if urg, ok := graphContext["topUrgency"].(float64); (ok || hasMinUrg) && condSub != "dip_filter" && condSub != "fasedscript" {
				if !ok {
					urg = 0
				}
				if urg >= minUrg {
					condPassed = true
					finalOut.SignalEmitted = true
					finalOut.ThresholdHit = true
					trace.Summary = fmt.Sprintf("Condition met (urgency %.2f >= %.2f)", urg, minUrg)
				} else {
					trace.Status = "skipped"
					trace.Summary = fmt.Sprintf("Condition not met (urgency %.2f < %.2f)", urg, minUrg)
				}
			} else if condSub == "fasedscript" || (scriptID != "" && !hasDip && !hasMinPrice && !hasMaxPrice) {
				if scriptID == "" {
					trace.Status = "skipped"
					trace.Summary = "FasedScript condition skipped (no scriptId)"
				} else {
					sigSide, matched, sigSummary, sErr := s.evalWorkflowFasedScriptCondition(ctx, task, node.Config, scriptID, graphContext)
					if sErr != nil {
						trace.Status = "failed"
						trace.Summary = sErr.Error()
					} else if matched {
						condPassed = true
						finalOut.SignalEmitted = true
						finalOut.ThresholdHit = true
						if sigSide != "" {
							graphContext["signalSide"] = sigSide
						}
						graphContext["scriptId"] = scriptID
						trace.Summary = sigSummary
					} else {
						trace.Status = "skipped"
						graphContext["scriptId"] = scriptID
						trace.Summary = sigSummary
					}
				}
			} else if condSub == "dip_filter" || hasDip {
				dipReq := configFloat(node.Config, "dipPct", 2.0)
				dipSeen, _ := graphContext["dipFromHighPct"].(float64)
				if _, hasCount := graphContext["candleCount"]; !hasCount {
					trace.Status = "skipped"
					trace.Summary = "Dip filter skipped (no candle history)"
				} else if dipSeen >= dipReq {
					condPassed = true
					finalOut.SignalEmitted = true
					finalOut.ThresholdHit = true
					trace.Summary = fmt.Sprintf("Dip condition met (%.2f%% >= %.2f%%)", dipSeen, dipReq)
				} else {
					trace.Status = "skipped"
					trace.Summary = fmt.Sprintf("Dip condition not met (%.2f%% < %.2f%%)", dipSeen, dipReq)
				}
			} else if lp, ok := graphContext["lastPrice"].(float64); (ok && (configFloat(node.Config, "minPrice", 0) > 0 || configFloat(node.Config, "maxPrice", 0) > 0)) || hasMinPrice || hasMaxPrice {
				if !ok {
					trace.Status = "skipped"
					trace.Summary = "Price condition not met (no market price)"
				} else {
					minP := configFloat(node.Config, "minPrice", 0)
					maxP := configFloat(node.Config, "maxPrice", 0)
					condPassed = (minP <= 0 || lp >= minP) && (maxP <= 0 || lp <= maxP)
					if condPassed {
						finalOut.SignalEmitted = true
						finalOut.ThresholdHit = true
						trace.Summary = fmt.Sprintf("Price condition met (%.4f)", lp)
					} else {
						trace.Status = "skipped"
						trace.Summary = fmt.Sprintf("Price condition not met (%.4f)", lp)
					}
				}
			} else {
				condPassed = true
				finalOut.SignalEmitted = true
				trace.Summary = "Condition evaluated (signal passed)"
			}
			graphContext["conditionFailed"] = !condPassed

		case tasks.NodeKindAIGovernor:
			if task.ExecMode == tasks.ExecStandalone {
				trace.Status = "skipped"
				trace.Summary = "Skipped (Standalone zero-AI mode)"
			} else {
				eng, _ := s.tasksEngine()
				var personas []tasks.TaskPersona
				var skills []tasks.TaskSkill
				if eng != nil {
					if libs, lErr := eng.Store().ListLibraries(ctx); lErr == nil {
						for _, p := range libs.Personas {
							if p.ID == task.Attachments.PersonaID {
								personas = append(personas, p)
							}
						}
						skSet := map[string]bool{}
						for _, id := range task.Attachments.SkillIDs {
							skSet[id] = true
						}
						for _, sk := range libs.Skills {
							if skSet[sk.ID] {
								skills = append(skills, sk)
							}
						}
					}
				}
				govTask := task
				if pOv := configString(node.Config, "provider"); pOv != "" {
					govTask.Attachments.AIProvider = pOv
				}
				if mOv := configString(node.Config, "model"); mOv != "" {
					govTask.Attachments.AIModel = mOv
				}
				if prOv := configString(node.Config, "prompt"); prOv != "" {
					govTask.Attachments.PromptTemplate = prOv
				}
				govOut, gErr := s.runTaskAIGovernor(ctx, govTask, personas, skills, finalOut, input)
				if gErr != nil {
					trace.Status = "failed"
					trace.Summary = gErr.Error()
				} else {
					finalOut.TokensIn += govOut.TokensIn
					finalOut.TokensOut += govOut.TokensOut
					finalOut.CostMicroUSD += govOut.CostMicroUSD
					finalOut.RecommendPause = finalOut.RecommendPause || govOut.RecommendPause
					if govOut.PauseReason != "" {
						finalOut.PauseReason = govOut.PauseReason
					}
					if govTask.Attachments.AIProvider != "" || govTask.Attachments.AIModel != "" {
						graphContext["aiProvider"] = nonEmpty(govTask.Attachments.AIProvider, "auto")
						graphContext["aiModel"] = govTask.Attachments.AIModel
					}
					trace.Summary = govOut.DecisionSummary
				}
			}

		case tasks.NodeKindAction:
			if failed, _ := graphContext["conditionFailed"].(bool); failed {
				trace.Status = "skipped"
				trace.Summary = "Skipped (upstream condition not met)"
				break
			}
			if finalOut.RecommendPause {
				trace.Status = "skipped"
				trace.Summary = nonEmpty(finalOut.PauseReason, "Skipped (AI governor vetoed action)")
				break
			}
			actionSub := strings.ToLower(strings.TrimSpace(node.Subtype))
			switch actionSub {
			case "grid_ladder":
				lp, _ := graphContext["lastPrice"].(float64)
				lower := configFloat(node.Config, "lowerPrice", 0)
				upper := configFloat(node.Config, "upperPrice", 0)
				if lower <= 0 || upper <= lower || lp <= 0 {
					if resolvedPx, rErr := s.resolveWorkflowRefPrice(ctx,
						nonEmpty(configString(node.Config, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid")),
						nonEmpty(configString(node.Config, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC")),
						nonEmpty(configString(node.Config, "interval"), "15m"),
						graphContext,
					); rErr == nil && resolvedPx > 0 {
						lp = resolvedPx
					}
				}
				if lower <= 0 && lp > 0 {
					lower = lp * 0.95
				}
				if upper <= lower && lp > 0 {
					upper = lp * 1.05
				}
				if lower <= 0 || upper <= lower {
					errMsg := "missing reference price or valid lower/upper bounds for grid_ladder; add a market_candle node or verify market feed"
					trace.Status = "failed"
					trace.Summary = errMsg
					finalOut.Status = "failed"
					finalOut.ActionTaken = "grid_ladder_failed"
					return finalOut, errors.New(errMsg)
				}
				levels := int(math.Round(configFloat(node.Config, "levels", 6)))
				if levels < 2 {
					levels = 2
				} else if levels > 20 {
					levels = 20
				}
				totalUSD := configFloat(node.Config, "totalUsd", 1000)
				if totalUSD <= 0 {
					totalUSD = 1000
				}
				bias := strings.ToLower(nonEmpty(configString(node.Config, "side"), "neutral"))
				mid := (lower + upper) / 2.0
				if lp > 0 {
					mid = lp
				}
				step := (upper - lower) / float64(levels-1)
				perLevelUSD := totalUSD / float64(levels)
				rungs := make([]map[string]any, 0, levels)
				for i := 0; i < levels; i++ {
					px := lower + float64(i)*step
					side := "buy"
					if bias == "short" || (bias == "neutral" && px > mid) {
						side = "sell"
					}
					rungs = append(rungs, map[string]any{
						"price":       px,
						"side":        side,
						"notionalUsd": perLevelUSD,
					})
				}
				graphContext["gridLevels"] = rungs
				orderSide := trade.SideBuy
				if bias == "short" || bias == "sell" {
					orderSide = trade.SideSell
				}
				qty := totalUSD / math.Max(mid, 1e-6)
				venue := nonEmpty(configString(node.Config, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(node.Config, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				plan, pendingApproval, reused, rErr := s.routeWorkflowOrder(ctx, task, trade.OrderRequest{
					Venue:      venue,
					Symbol:     sym,
					Interval:   nonEmpty(configString(node.Config, "interval"), "15m"),
					Strategy:   trade.StrategyGrid,
					Side:       orderSide,
					Quantity:   qty,
					EntryPrice: mid,
					GridLower:  lower,
					GridUpper:  upper,
					GridLevels: levels,
				})
				if rErr != nil {
					trace.Status = "failed"
					trace.Summary = rErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "grid_ladder_failed"
					return finalOut, rErr
				}
				if pendingApproval {
					finalOut.Status = "pending_approval"
					finalOut.ActionTaken = "grid_ladder_pending_approval"
					finalOut.ThresholdHit = true
					graphContext["pendingOrder"] = map[string]any{"strategy": trade.StrategyGrid, "symbol": sym, "venue": venue, "lower": lower, "upper": upper, "levels": levels, "totalUsd": totalUSD}
					trace.Summary = fmt.Sprintf("Grid %d levels [%.2f..%.2f] awaiting owner approval", levels, lower, upper)
				} else if plan != nil {
					graphContext["orderPlanId"] = plan.ID
					graphContext["orderStatus"] = plan.Status
					graphContext["executionMode"] = plan.ExecutionMode
					graphContext["reusedActivePlan"] = reused
					finalOut.SignalEmitted = true
					if reused {
						finalOut.ActionTaken = "grid_ladder_evaluated"
						trace.Summary = fmt.Sprintf("Grid %s (%s): evaluated active plan %s (%d levels)", sym, plan.ExecutionMode, plan.ID, levels)
					} else {
						finalOut.ActionTaken = "grid_ladder_routed"
						trace.Summary = fmt.Sprintf("Grid %d levels [%.2f..%.2f] ($%.0f) routed (%s: %s)", levels, lower, upper, totalUSD, plan.ExecutionMode, plan.ID)
					}
				}

			case "dca_buy":
				amtUSD := configFloat(node.Config, "amountUsd", 100)
				if amtUSD <= 0 {
					amtUSD = 100
				}
				dipPct := configFloat(node.Config, "dipPct", 2.0)
				maxOrders := int(math.Round(configFloat(node.Config, "maxOrders", 5)))
				if maxOrders < 1 {
					maxOrders = 1
				}
				venue := nonEmpty(configString(node.Config, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(node.Config, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				iv := nonEmpty(configString(node.Config, "interval"), "15m")
				refPrice, pxErr := s.resolveWorkflowRefPrice(ctx, venue, sym, iv, graphContext)
				if pxErr != nil {
					trace.Status = "failed"
					trace.Summary = pxErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "dca_order_failed"
					return finalOut, pxErr
				}
				totalUSD := amtUSD * float64(maxOrders)
				qty := totalUSD / refPrice
				cadenceSec := int(task.ScheduleSpec.IntervalSec)
				if cadenceSec < 60 {
					cadenceSec = 60
				}
				graphContext["dcaPlan"] = map[string]any{
					"symbol":    sym,
					"amountUsd": amtUSD,
					"dipPct":    dipPct,
					"maxOrders": maxOrders,
				}
				plan, pendingApproval, reused, rErr := s.routeWorkflowOrder(ctx, task, trade.OrderRequest{
					Venue:           venue,
					Symbol:          sym,
					Interval:        iv,
					Strategy:        trade.StrategyDCA,
					Side:            trade.SideBuy,
					Quantity:        qty,
					EntryPrice:      refPrice,
					Slices:          maxOrders,
					IntervalSeconds: cadenceSec,
				})
				if rErr != nil {
					trace.Status = "failed"
					trace.Summary = rErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "dca_order_failed"
					return finalOut, rErr
				}
				if pendingApproval {
					finalOut.Status = "pending_approval"
					finalOut.ActionTaken = "dca_order_pending_approval"
					finalOut.ThresholdHit = true
					graphContext["pendingOrder"] = map[string]any{"strategy": trade.StrategyDCA, "symbol": sym, "venue": venue, "amountUsd": amtUSD, "maxOrders": maxOrders}
					trace.Summary = fmt.Sprintf("DCA $%.0f on -%.1f%% dip awaiting owner approval", amtUSD, dipPct)
				} else if plan != nil {
					graphContext["orderPlanId"] = plan.ID
					graphContext["orderStatus"] = plan.Status
					graphContext["executionMode"] = plan.ExecutionMode
					graphContext["slicesFilled"] = plan.SlicesFilled
					graphContext["reusedActivePlan"] = reused
					finalOut.SignalEmitted = true
					if reused {
						finalOut.ActionTaken = "dca_order_evaluated"
						trace.Summary = fmt.Sprintf("DCA %s (%s): %d/%d slices filled (%s)", sym, plan.ExecutionMode, plan.SlicesFilled, plan.Slices, plan.ID)
					} else {
						finalOut.ActionTaken = "dca_order_routed"
						trace.Summary = fmt.Sprintf("DCA $%.0f x %d routed (%s: %s)", amtUSD, maxOrders, plan.ExecutionMode, plan.ID)
					}
				}

			case "twap_order":
				side := strings.ToLower(nonEmpty(configString(node.Config, "side"), "buy"))
				if side != trade.SideSell {
					side = trade.SideBuy
				}
				totalUSD := configFloat(node.Config, "totalUsd", 500)
				if totalUSD <= 0 {
					totalUSD = 500
				}
				slices := int(math.Round(configFloat(node.Config, "slices", 6)))
				if slices < 2 {
					slices = 2
				} else if slices > 24 {
					slices = 24
				}
				durationMin := int(math.Round(configFloat(node.Config, "durationMin", 30)))
				if durationMin < 1 {
					durationMin = 30
				}
				venue := nonEmpty(configString(node.Config, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(node.Config, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				iv := nonEmpty(configString(node.Config, "interval"), "15m")
				refPrice, pxErr := s.resolveWorkflowRefPrice(ctx, venue, sym, iv, graphContext)
				if pxErr != nil {
					trace.Status = "failed"
					trace.Summary = pxErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "twap_order_failed"
					return finalOut, pxErr
				}
				qty := totalUSD / refPrice
				sliceCadenceSec := max(30, (durationMin*60)/slices)
				graphContext["twapPlan"] = map[string]any{
					"symbol":      sym,
					"side":        side,
					"totalUsd":    totalUSD,
					"slices":      slices,
					"sliceUsd":    totalUSD / float64(slices),
					"durationMin": durationMin,
				}
				plan, pendingApproval, reused, rErr := s.routeWorkflowOrder(ctx, task, trade.OrderRequest{
					Venue:           venue,
					Symbol:          sym,
					Interval:        iv,
					Strategy:        trade.StrategyTWAP,
					Side:            side,
					Quantity:        qty,
					EntryPrice:      refPrice,
					Slices:          slices,
					IntervalSeconds: sliceCadenceSec,
				})
				if rErr != nil {
					trace.Status = "failed"
					trace.Summary = rErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "twap_order_failed"
					return finalOut, rErr
				}
				if pendingApproval {
					finalOut.Status = "pending_approval"
					finalOut.ActionTaken = "twap_order_pending_approval"
					finalOut.ThresholdHit = true
					graphContext["pendingOrder"] = map[string]any{"strategy": trade.StrategyTWAP, "symbol": sym, "venue": venue, "side": side, "totalUsd": totalUSD, "slices": slices}
					trace.Summary = fmt.Sprintf("TWAP %s $%.0f awaiting owner approval", strings.ToUpper(side), totalUSD)
				} else if plan != nil {
					graphContext["orderPlanId"] = plan.ID
					graphContext["orderStatus"] = plan.Status
					graphContext["executionMode"] = plan.ExecutionMode
					graphContext["slicesFilled"] = plan.SlicesFilled
					graphContext["reusedActivePlan"] = reused
					finalOut.SignalEmitted = true
					if reused {
						finalOut.ActionTaken = "twap_order_evaluated"
						trace.Summary = fmt.Sprintf("TWAP %s (%s): %d/%d slices filled (%s)", sym, plan.ExecutionMode, plan.SlicesFilled, plan.Slices, plan.ID)
					} else {
						finalOut.ActionTaken = "twap_order_routed"
						trace.Summary = fmt.Sprintf("TWAP %s $%.0f (%d/%d slices) routed (%s: %s)", strings.ToUpper(side), totalUSD, plan.SlicesFilled, plan.Slices, plan.ExecutionMode, plan.ID)
					}
				}

			case "trade_order":
				_, hasNotional := node.Config["notionalUsd"]
				_, hasSide := node.Config["side"]
				sigSide, hasSignalSide := graphContext["signalSide"].(string)
				if hasNotional || hasSide || (hasSignalSide && sigSide != "") {
					side := strings.ToLower(nonEmpty(configString(node.Config, "side"), nonEmpty(sigSide, trade.SideBuy)))
					if side != trade.SideSell {
						side = trade.SideBuy
					}
					notionalUSD := configFloat(node.Config, "notionalUsd", 250)
					if notionalUSD <= 0 {
						notionalUSD = 250
					}
					orderType := strings.ToLower(nonEmpty(configString(node.Config, "orderType"), trade.StrategyMarket))
					if orderType != trade.StrategyLimit {
						orderType = trade.StrategyMarket
					}
					venue := nonEmpty(configString(node.Config, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
					sym := nonEmpty(configString(node.Config, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
					iv := nonEmpty(configString(node.Config, "interval"), "15m")
					refPrice := configFloat(node.Config, "entryPrice", 0)
					if refPrice <= 0 {
						var pxErr error
						refPrice, pxErr = s.resolveWorkflowRefPrice(ctx, venue, sym, iv, graphContext)
						if pxErr != nil {
							trace.Status = "failed"
							trace.Summary = pxErr.Error()
							finalOut.Status = "failed"
							finalOut.ActionTaken = "trade_order_failed"
							return finalOut, pxErr
						}
					}
					qty := notionalUSD / refPrice
					req := trade.OrderRequest{
						Venue:    venue,
						Symbol:   sym,
						Interval: iv,
						Strategy: orderType,
						Side:     side,
						Quantity: qty,
					}
					if orderType == trade.StrategyLimit {
						req.EntryPrice = refPrice
					}
					plan, pendingApproval, _, rErr := s.routeWorkflowOrder(ctx, task, req)
					if rErr != nil {
						trace.Status = "failed"
						trace.Summary = rErr.Error()
						finalOut.Status = "failed"
						finalOut.ActionTaken = "trade_order_failed"
						return finalOut, rErr
					}
					if pendingApproval {
						finalOut.Status = "pending_approval"
						finalOut.ActionTaken = "trade_order_pending_approval"
						finalOut.ThresholdHit = true
						graphContext["pendingOrder"] = map[string]any{"strategy": orderType, "symbol": sym, "venue": venue, "side": side, "notionalUsd": notionalUSD}
						trace.Summary = fmt.Sprintf("Order %s %s $%.0f awaiting owner approval", strings.ToUpper(side), sym, notionalUSD)
					} else if plan != nil {
						graphContext["orderPlanId"] = plan.ID
						graphContext["orderStatus"] = plan.Status
						graphContext["executionMode"] = plan.ExecutionMode
						finalOut.SignalEmitted = true
						finalOut.ActionTaken = "trade_order_routed"
						trace.Summary = fmt.Sprintf("Order %s %s $%.0f (%s) routed: %s", strings.ToUpper(side), sym, notionalUSD, plan.ExecutionMode, plan.ID)
					}
					break
				}
				fallthrough

			default:
				// Strip workflow graph on cloned task so domain action executes the concrete strategy cleanly without recursion.
				plainTask := task
				plainTask.WorkflowGraph = nil
				actOut, aErr := s.runTaskDomainCore(ctx, plainTask, input)
				if aErr != nil {
					trace.Status = "failed"
					trace.Summary = aErr.Error()
					traces = append(traces, trace)
					b, _ := json.Marshal(map[string]any{"nodeTraces": traces, "context": graphContext})
					finalOut.Status = "failed"
					finalOut.ActionTaken = "workflow_graph_failed"
					finalOut.DecisionSummary = fmt.Sprintf("Node %s failed: %v", node.Label, aErr)
					finalOut.ResultJSON = string(b)
					return finalOut, aErr
				}
				finalOut.ActionTaken = nonEmpty(actOut.ActionTaken, "workflow_action")
				finalOut.SignalEmitted = finalOut.SignalEmitted || actOut.SignalEmitted
				finalOut.ThresholdHit = finalOut.ThresholdHit || actOut.ThresholdHit
				finalOut.PnLMicroUSD += actOut.PnLMicroUSD
				finalOut.SatEarnedAtoms += actOut.SatEarnedAtoms
				trace.Summary = nonEmpty(actOut.DecisionSummary, "Action executed")
			}

		case tasks.NodeKindNotify:
			finalOut.ThresholdHit = true
			if len(task.ExecutionBinding.NotificationChannels) == 0 {
				tCopy := task
				tCopy.ExecutionBinding.NotificationChannels = []string{"inbox"}
				s.dispatchTaskNotifications(ctx, tCopy, tasks.TaskRun{
					Status:          "completed",
					DecisionSummary: nonEmpty(strings.Join(summaries, " -> "), node.Label),
					SignalEmitted:   true,
				})
			}
			trace.Summary = "Notification queued"

		case tasks.NodeKindReflect:
			trace.Summary = "Self-learning reflection checkpoint ready"
		}

		trace.DurationMs = time.Since(nStart).Milliseconds()
		traces = append(traces, trace)
		if trace.Summary != "" {
			summaries = append(summaries, fmt.Sprintf("%s: %s", node.Label, trace.Summary))
		}
	}

	if finalOut.ActionTaken == "" {
		finalOut.ActionTaken = "workflow_graph_executed"
	}
	finalOut.DecisionSummary = fmt.Sprintf("Graph (%d nodes): %s", len(traces), nonEmpty(strings.Join(summaries, " | "), "completed"))
	resB, _ := json.Marshal(map[string]any{
		"nodeTraces": traces,
		"context":    graphContext,
	})
	finalOut.ResultJSON = string(resB)
	return finalOut, nil
}

func (s *Store) evalWorkflowFasedScriptCondition(ctx context.Context, task tasks.Task, cfg map[string]any, scriptID string, graphContext map[string]any) (string, bool, string, error) {
	ql, err := s.quantLabService()
	if err != nil {
		return "", false, "", err
	}
	rec, found, err := ql.GetScript(ctx, scriptID)
	if err != nil {
		return "", false, "", err
	}
	if !found {
		return "", false, "", fmt.Errorf("fasedscript %q not found", scriptID)
	}
	prog, err := fasedscript.Compile(rec.Source)
	if err != nil {
		return "", false, "", err
	}
	md, err := s.marketDataService()
	if err != nil || md == nil {
		return "", false, "Market service unavailable for script eval", nil
	}
	venue := nonEmpty(configString(cfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
	sym := nonEmpty(configString(cfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
	iv := nonEmpty(configString(cfg, "interval"), "15m")
	cs, cErr := md.GetCandles(ctx, venue, sym, iv, marketdata.TransformOptions{Style: marketdata.StyleStandard}, 120)
	if cErr != nil || len(cs.Candles) == 0 {
		return "", false, fmt.Sprintf("No %s %s candles for %s", venue, sym, rec.Name), nil
	}
	res, err := prog.Eval(cs.Candles, nil)
	if err != nil {
		return "", false, "", err
	}
	last := len(cs.Candles) - 1
	graphContext["lastPrice"] = cs.Candles[last].Close
	graphContext["candleCount"] = len(cs.Candles)
	if last < len(res.Strategy.Long) && res.Strategy.Long[last] {
		return trade.SideBuy, true, fmt.Sprintf("%s triggered LONG on %s %s", rec.Name, sym, iv), nil
	}
	if last < len(res.Strategy.Short) && res.Strategy.Short[last] {
		return trade.SideSell, true, fmt.Sprintf("%s triggered SHORT on %s %s", rec.Name, sym, iv), nil
	}
	for _, sig := range res.Signals {
		if last >= len(sig.Bars) || !sig.Bars[last] {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(sig.Kind))
		if k == "short" || k == "sell" || k == "bear" || k == "exit_long" {
			return trade.SideSell, true, fmt.Sprintf("%s signal %q triggered on %s", rec.Name, sig.Kind, sym), nil
		}
		return trade.SideBuy, true, fmt.Sprintf("%s signal %q triggered on %s", rec.Name, sig.Kind, sym), nil
	}
	return "", false, fmt.Sprintf("%s evaluated %d bars (hold)", rec.Name, len(cs.Candles)), nil
}

func (s *Store) routeWorkflowOrder(ctx context.Context, task tasks.Task, req trade.OrderRequest) (*trade.OrderPlan, bool, bool, error) {
	ts, err := s.tradeService()
	if err != nil {
		return nil, false, false, err
	}
	acctID := strings.TrimSpace(task.ExecutionBinding.AccountID)
	walletHandle := strings.TrimSpace(task.ExecutionBinding.WalletHandle)
	isLiveAcct := (acctID != "" && !strings.EqualFold(acctID, trade.ExecutionModePaper)) || walletHandle != ""
	if isLiveAcct {
		if task.Tainted || task.ApprovalPolicy == tasks.ApprovalManual || task.ApprovalPolicy == tasks.ApprovalSemiAuto {
			return nil, true, false, nil
		}
		req.ExecutionMode = trade.ExecutionModeLive
		req.AccountID = nonEmpty(acctID, walletHandle)
	} else {
		req.ExecutionMode = trade.ExecutionModePaper
		req.AccountID = trade.ExecutionModePaper
	}
	req.Mode = trade.ModeBot
	req.Source = trade.SourceBot
	req.BotID = task.ID
	if req.AgentNote == "" {
		req.AgentNote = "Workflow task " + task.Name
	}

	if req.Strategy == trade.StrategyGrid || req.Strategy == trade.StrategyDCA || req.Strategy == trade.StrategyTWAP {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
			for i := range snap.Plans {
				p := snap.Plans[i]
				if p.BotID == task.ID && p.Strategy == req.Strategy && p.Status == trade.StatusActive && strings.EqualFold(p.Symbol, req.Symbol) {
					_, _ = ts.EvaluateActive(ctx)
					if fresh, fErr := ts.GetSnapshot(ctx); fErr == nil {
						for j := range fresh.Plans {
							if fresh.Plans[j].ID == p.ID {
								copyPlan := fresh.Plans[j]
								return &copyPlan, false, true, nil
							}
						}
					}
					return &p, false, true, nil
				}
			}
		}
	}

	plan, err := ts.SubmitOrder(ctx, req)
	if err != nil {
		return nil, false, false, err
	}
	return &plan, false, false, nil
}

func configString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

func configFloat(m map[string]any, key string, fallback float64) float64 {
	if m == nil {
		return fallback
	}
	if v, ok := m[key]; ok {
		switch x := v.(type) {
		case float64:
			if !math.IsNaN(x) && !math.IsInf(x, 0) {
				return x
			}
		case int:
			return float64(x)
		}
	}
	return fallback
}

// EvaluateTaskReflection runs the recursive self-learning reflection loop for one task:
// 1) Evaluates recent run telemetry (win rate, net PnL, avg slippage, failure rate).
// 2) Auto-rolls back any recently promoted revision that suffered excessive drawdown.
// 3) Proposes a bounded safe parameter/strategy tuning candidate (NEVER loosening spend/approval caps).
// 4) Validates trading candidates via QuantLab 4-Gate (PASS_4_GATE) and mining candidates via chronological WEN IS+OOS replay.
// 5) Auto-promotes ONLY when ValidationPassed && AutoPromote && ApprovalAuto && !Tainted; otherwise queues for owner approval.
func (s *Store) EvaluateTaskReflection(ctx context.Context, taskID string) (ReflectionEvalResponse, error) {
	eng, err := s.tasksEngine()
	if err != nil {
		return ReflectionEvalResponse{}, err
	}
	t, err := eng.Store().GetTask(ctx, taskID)
	if err != nil {
		return ReflectionEvalResponse{}, err
	}
	runs, err := eng.Store().ListRuns(ctx, taskID, 30)
	if err != nil {
		return ReflectionEvalResponse{}, err
	}
	existingLessons, _ := eng.Store().ListLessons(ctx, taskID, 10)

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
	for _, r := range runs {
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
	// Check for post-promotion degradation -> automatic fail-closed rollback.
	if t.ActiveRevision > 1 && revRuns >= 3 {
		revLossRate := float64(revLosses) / float64(revRuns)
		maxDDMicro := int64(0)
		if t.Constraints.DailyLossCapUSD > 0 {
			maxDDMicro = int64(t.Constraints.DailyLossCapUSD * (t.ReflectionPolicy.MaxDrawdownPct / 100.0) * 1_000_000)
		}
		degraded := revLossRate >= 0.67 || (maxDDMicro > 0 && -revPnLMicro >= maxDDMicro)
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
		if ql, qErr := s.quantLabService(); qErr == nil && ql != nil {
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
		mEng, mErr := s.wenMiningEngine()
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
			validationSummary = fmt.Sprintf("Healthy across %d runs (%.1f%% success, %d lessons retained)", totalEvaluated, winRatePct, len(existingLessons))
		}
		diagnosis = fmt.Sprintf("Evaluated %d %s runs (%.1f%% success, %d errors).", totalEvaluated, t.GoalDomain, winRatePct, errorsCount)
		recommendation = validationSummary
	}

	// Record durable negative/operational lessons when issues or slippage appear.
	if errorsCount > 0 {
		lsn, _ := eng.Store().AddLesson(ctx, tasks.TaskLesson{
			TaskID:          t.ID,
			Category:        "risk",
			Severity:        "warn",
			Lesson:          fmt.Sprintf("%d failed run(s) observed under v%d; enforce stricter pre-checks and cooldown", errorsCount, t.ActiveRevision),
			RevisionVersion: t.ActiveRevision,
		})
		newLessons = append(newLessons, lsn)
	}
	if avgSlip > 25 {
		lsn, _ := eng.Store().AddLesson(ctx, tasks.TaskLesson{
			TaskID:          t.ID,
			Category:        "slippage",
			Severity:        "warn",
			Lesson:          fmt.Sprintf("Elevated average slippage (%.1fbps) under v%d; prefer limit/post-only orders or tighter spread checks", avgSlip, t.ActiveRevision),
			RevisionVersion: t.ActiveRevision,
		})
		newLessons = append(newLessons, lsn)
	}

	snapB, _ := json.Marshal(candSnap)
	diffB, _ := json.Marshal(diffMap)
	rev, rErr := eng.Store().CreateRevision(ctx, tasks.TaskRevision{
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
	})
	if rErr != nil {
		return ReflectionEvalResponse{}, rErr
	}

	autoPromoted := false
	// Strict fail-closed promotion gate: ONLY auto-promote if validation passed, AutoPromote enabled,
	// task ApprovalPolicy == ApprovalAuto, and task is NOT tainted by untrusted external content.
	if validationPassed && t.ReflectionPolicy.AutoPromote && t.ApprovalPolicy == tasks.ApprovalAuto && !t.Tainted {
		if promotedT, promotedRev, pErr := eng.Store().PromoteRevision(ctx, t.ID, rev.ID); pErr == nil {
			t = promotedT
			rev = promotedRev
			autoPromoted = true
		}
	}

	ref, err := eng.Store().RecordReflection(ctx, tasks.TaskReflection{
		TaskID:             t.ID,
		RevisionVersion:    t.ActiveRevision,
		RunsEvaluated:      totalEvaluated,
		WinRatePct:         winRatePct,
		NetPnLMicroUSD:     netPnLMicro,
		AvgSlippageBps:     avgSlip,
		Diagnosis:          diagnosis,
		Recommendation:     recommendation,
		ProposedRevisionID: rev.ID,
		AutoPromoted:       autoPromoted,
	})
	if err != nil {
		return ReflectionEvalResponse{}, err
	}
	_, _ = eng.Store().AppendLog(ctx, tasks.TaskLog{
		TaskID: t.ID, Level: "info", Stage: "reflection",
		Message: fmt.Sprintf("Reflection complete (%s, passed=%v, autoPromoted=%v): %s", validationKind, validationPassed, autoPromoted, validationSummary),
	})

	return ReflectionEvalResponse{
		Task:       t,
		Reflection: ref,
		Revision:   &rev,
		Lessons:    newLessons,
	}, nil
}

// runTaskAIGovernorLive executes a real Agent V2 LLM evaluation with Persona, Skills, and durable
// TaskLessons injected, enforcing service quotas + usage accounting, with deterministic offline fallback.
func (s *Store) runTaskAIGovernorLive(ctx context.Context, task tasks.Task, personas []tasks.TaskPersona, skills []tasks.TaskSkill, domainOut tasks.RunOutput, input tasks.RunInput) (tasks.RunOutput, error) {
	personaName := "Default Analyst"
	personaPrompt := "You are a disciplined autonomous desk governor. Never loosen spend caps or bypass risk checks."
	if len(personas) > 0 {
		personaName = personas[0].Name
		if strings.TrimSpace(personas[0].SystemPrompt) != "" {
			personaPrompt = personas[0].SystemPrompt
		}
	}
	skillNames := make([]string, 0, len(skills))
	var skillNotes []string
	for _, sk := range skills {
		skillNames = append(skillNames, sk.Name)
		if strings.TrimSpace(sk.Instructions) != "" {
			skillNotes = append(skillNotes, fmt.Sprintf("- %s: %s", sk.Name, strings.TrimSpace(sk.Instructions)))
		}
	}

	var lessonLines []string
	if eng, err := s.tasksEngine(); err == nil && eng != nil {
		if lessons, lErr := eng.Store().ListLessons(ctx, task.ID, 6); lErr == nil {
			for _, lsn := range lessons {
				lessonLines = append(lessonLines, fmt.Sprintf("[%s/%s] %s", lsn.Severity, lsn.Category, lsn.Lesson))
			}
		}
	}

	var sysB strings.Builder
	sysB.WriteString(personaPrompt)
	sysB.WriteString("\nRespond concisely (<= 2 sentences) with an actionable decision. Prefix with PAUSE: only if risk reversal requires halting the task.")
	if len(skillNotes) > 0 {
		sysB.WriteString("\nAttached Skills:\n")
		sysB.WriteString(strings.Join(skillNotes, "\n"))
	}
	if len(lessonLines) > 0 {
		sysB.WriteString("\nLearned Lessons (never repeat past mistakes):\n")
		sysB.WriteString(strings.Join(lessonLines, "\n"))
	}

	userMsg := fmt.Sprintf("Task: %s (domain=%s, rev=v%d, trigger=%s)\nObjective: %s\nDomain Output: %s\nParent Payload: %s",
		task.Name, task.GoalDomain, max(1, task.ActiveRevision), input.TriggerSource,
		nonEmpty(task.GoalObjective, "Monitor and execute safely"),
		nonEmpty(domainOut.DecisionSummary, "none"),
		nonEmpty(input.ParentOutputJSON, "none"))
	if strings.TrimSpace(task.Attachments.PromptTemplate) != "" {
		userMsg += "\nCustom Instructions: " + strings.TrimSpace(task.Attachments.PromptTemplate)
	}

	// Attempt live/fixture Agent V2 LLM call (respecting ServiceQuota + RecordServiceUsage inside streamProviderV2).
	target, rErr := resolveAgentV2Provider(ctx, s, "", "", task.Attachments.AIModel, "", "")
	if rErr == nil {
		turnRes, pErr := streamProviderV2(ctx, s, target, providerV2Prompt{
			Instructions: sysB.String(),
			Messages: []AgentV2Message{
				{Role: "user", Content: userMsg},
			},
		}, providerStreamCallbacks{})
		if pErr == nil && strings.TrimSpace(turnRes.Text) != "" {
			cleanText := strings.TrimSpace(turnRes.Text)
			if len(cleanText) > 360 {
				cleanText = cleanText[:360]
			}
			recommendPause := strings.HasPrefix(strings.ToUpper(cleanText), "PAUSE:")
			pauseReason := ""
			if recommendPause {
				pauseReason = strings.TrimSpace(cleanText[len("PAUSE:"):])
			}
			costMicro := int64(math.Round(float64(turnRes.InputTokens)*3.0 + float64(turnRes.OutputTokens)*15.0))
			b, _ := json.Marshal(map[string]any{
				"persona":  personaName,
				"provider": target.Provider,
				"model":    target.Model,
				"skills":   skillNames,
				"lessons":  len(lessonLines),
				"tainted":  task.Tainted,
				"trigger":  input.TriggerSource,
				"liveLlm":  true,
			})
			return tasks.RunOutput{
				Status:          "completed",
				ActionTaken:     "ai_governor_llm",
				DecisionSummary: fmt.Sprintf("[%s · %s] %s", personaName, nonEmpty(target.Model, target.Provider), cleanText),
				SignalEmitted:   domainOut.SignalEmitted || !recommendPause,
				ThresholdHit:    domainOut.ThresholdHit || recommendPause,
				TokensIn:        turnRes.InputTokens,
				TokensOut:       turnRes.OutputTokens,
				CostMicroUSD:    costMicro,
				RecommendPause:  recommendPause,
				PauseReason:     pauseReason,
				ResultJSON:      string(b),
			}, nil
		}
	}

	// Deterministic offline fallback when no AI provider is configured or reachable.
	summary := fmt.Sprintf("[%s] Evaluated %s (%s); skills=%s; lessons=%d",
		personaName, task.Name, nonEmpty(domainOut.DecisionSummary, "objective check"),
		nonEmpty(strings.Join(skillNames, ", "), "none"), len(lessonLines))
	if task.Tainted {
		summary += " [tainted-context-guarded]"
	}
	b, _ := json.Marshal(map[string]any{
		"persona": personaName,
		"skills":  skillNames,
		"lessons": len(lessonLines),
		"tainted": task.Tainted,
		"trigger": input.TriggerSource,
		"liveLlm": false,
	})
	return tasks.RunOutput{
		Status:          "completed",
		ActionTaken:     "ai_governor_eval",
		DecisionSummary: summary,
		SignalEmitted:   domainOut.SignalEmitted,
		ThresholdHit:    domainOut.ThresholdHit,
		ResultJSON:      string(b),
	}, nil
}

func toolTasksReflections(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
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
	id := strings.TrimSpace(args.TaskID)
	if id == "" {
		return nil, errors.New("taskId is required")
	}
	refs, err := eng.Store().ListReflections(ctx, id, args.Limit)
	if err != nil {
		return nil, err
	}
	revs, _ := eng.Store().ListRevisions(ctx, id, args.Limit)
	return map[string]any{"taskId": id, "reflections": refs, "revisions": revs}, nil
}

func toolTasksLessons(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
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
	id := strings.TrimSpace(args.TaskID)
	if id == "" {
		return nil, errors.New("taskId is required")
	}
	lessons, err := eng.Store().ListLessons(ctx, id, args.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"taskId": id, "lessons": lessons}, nil
}

func (s *Store) resolveWorkflowRefPrice(ctx context.Context, venue, sym, interval string, graphContext map[string]any) (float64, error) {
	if lp, ok := graphContext["lastPrice"].(float64); ok && lp > 0 && !math.IsNaN(lp) && !math.IsInf(lp, 0) {
		return lp, nil
	}
	if md, err := s.marketDataService(); err == nil && md != nil {
		iv := nonEmpty(interval, "15m")
		if cs, cErr := md.GetCandles(ctx, venue, sym, iv, marketdata.TransformOptions{Style: marketdata.StyleStandard}, 2); cErr == nil && len(cs.Candles) > 0 {
			last := cs.Candles[len(cs.Candles)-1]
			if last.Close > 0 && !math.IsNaN(last.Close) && !math.IsInf(last.Close, 0) {
				if graphContext != nil {
					graphContext["lastPrice"] = last.Close
				}
				return last.Close, nil
			}
		}
	}
	return 0, fmt.Errorf("missing reference price for %s %s; add a market_candle node or verify market feed", venue, sym)
}
