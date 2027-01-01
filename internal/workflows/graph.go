package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

type wfNodeState struct {
	// Only evaluated script exits on matched edges can constrain Paper orders.
	// Payload maps and unrelated branches must not supply this flag.
	paperExitSide string
	executed      bool
	unreached     bool
	failed        bool
	condPassed    bool
	sigEmitted    bool
	thrHit        bool
	outJSON       string
	evidence      []observation
}

func matchesWorkflowEdge(e tasks.WorkflowEdge, srcNode, dstNode tasks.WorkflowNode, st wfNodeState) bool {
	if st.unreached {
		return false
	}
	isGate := srcNode.Kind == tasks.NodeKindCondition || srcNode.Kind == tasks.NodeKindAIGovernor
	port := strings.ToLower(strings.TrimSpace(e.SourcePort))
	if e.Condition == tasks.EdgeOnFalse || port == "false" {
		return st.executed && !st.failed && !st.condPassed
	}
	if port == "true" {
		return st.executed && !st.failed && st.condPassed
	}
	switch e.Condition {
	case tasks.EdgeAlways:
		if isGate && dstNode.Kind == tasks.NodeKindAction && !st.condPassed {
			return false
		}
		return st.executed || st.failed
	case tasks.EdgeOnFailure:
		return st.failed
	case tasks.EdgeOnSignal:
		return st.executed && !st.failed && st.condPassed && st.sigEmitted
	case tasks.EdgeOnThreshold:
		return st.executed && !st.failed && st.condPassed && st.thrHit
	case tasks.EdgeOnSuccess, "":
		return st.executed && !st.failed && (!isGate || st.condPassed)
	default:
		return false
	}
}

func cloneNodeConfig(cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	return out
}

func mergeWebhookEventIntoContext(graphContext map[string]any, rawEventJSON string) {
	if strings.TrimSpace(rawEventJSON) == "" {
		return
	}
	var evMap map[string]any
	if json.Unmarshal([]byte(rawEventJSON), &evMap) != nil || len(evMap) == 0 {
		return
	}
	graphContext["webhook"] = evMap
	for _, k := range []string{"symbol", "venue", "side", "signalSide", "interval", "notionalUsd", "qty", "amountUsd"} {
		if v, ok := evMap[k]; ok && v != nil {
			if s, okStr := v.(string); !okStr || strings.TrimSpace(s) != "" {
				graphContext[k] = v
			}
		}
	}
	if px, ok := evMap["price"].(float64); ok && px > 0 {
		graphContext["lastPrice"] = px
	} else if px, ok := evMap["lastPrice"].(float64); ok && px > 0 {
		graphContext["lastPrice"] = px
	}
	if msg, ok := evMap["message"].(string); ok && strings.TrimSpace(msg) != "" {
		graphContext["webhookMessage"] = strings.TrimSpace(msg)
	}
}

type macroSizeScaleCtxKey struct{}

func withMacroSizeScale(ctx context.Context, scale float64) context.Context {
	if scale <= 0 || scale >= 1 {
		return ctx
	}
	return context.WithValue(ctx, macroSizeScaleCtxKey{}, scale)
}

func macroSizeScaleFromCtx(ctx context.Context) float64 {
	if ctx == nil {
		return 1.0
	}
	if v, ok := ctx.Value(macroSizeScaleCtxKey{}).(float64); ok && v > 0 && v < 1 {
		return v
	}
	return 1.0
}

// RunGraph runs a task's visual n8n-style WorkflowGraph in deterministic topological order
// with real per-edge condition/branch routing, PayloadMap projection, fail-closed AI governor gating,
// bar-close FasedScript dedupe, and live node pulses.
func (s Runtime) RunGraph(ctx context.Context, task tasks.Task, input tasks.RunInput) (result tasks.RunOutput, runErr error) {
	if input.MacroGuardActive && input.MacroGuardAction == "reduce_size" && input.MacroSizeMultiplier > 0 && input.MacroSizeMultiplier < 1 {
		ctx = withMacroSizeScale(ctx, input.MacroSizeMultiplier)
	}
	research := task.ResearchGraph()
	if research {
		if err := task.CheckResearchGraph(); err != nil {
			return tasks.RunOutput{}, err
		}
		if input.CheckResearchLease(ctx) != nil || input.ParentRunID != "" || input.EventPayloadJSON != "" || input.ParentOutputJSON != "" || workspaceFrame(ctx) != nil {
			return tasks.RunOutput{}, errors.New("research requires a direct run or active lease")
		}
	}
	records := map[string]researchRecord{}
	var researchErr, nodeErr error
	frame := workspaceFrame(ctx)
	if task.Imported() && frame == nil {
		return tasks.RunOutput{}, errors.New("imported graph requires Paper review")
	}
	ordered, err := tasks.TopologicalOrder(task.WorkflowGraph)
	if err != nil {
		return tasks.RunOutput{Status: "failed", DecisionSummary: err.Error()}, err
	}
	eng, _ := s.Tasks()
	nodeByID := make(map[string]tasks.WorkflowNode, len(ordered))
	inEdges := make(map[string][]tasks.WorkflowEdge, len(ordered))
	var mappedSources map[string]bool
	for _, n := range ordered {
		if !research && task.ExecMode != tasks.ExecStandalone && n.Kind == tasks.NodeKindAIGovernor && !isNewsAIGovernorSubtype(n.Subtype) {
			if _, _, err := task.AISelection(n); err != nil {
				return tasks.RunOutput{Status: "failed", DecisionSummary: err.Error(), RecommendPause: true, PauseReason: err.Error()}, err
			}
		}
		nodeByID[n.ID] = n
	}
	if task.WorkflowGraph != nil {
		for _, e := range task.WorkflowGraph.Edges {
			inEdges[e.Target] = append(inEdges[e.Target], e)
			if len(e.PayloadMap) > 0 {
				if mappedSources == nil {
					mappedSources = make(map[string]bool)
				}
				mappedSources[e.Source] = true
			}
		}
	}

	traces := make([]tasks.NodeTrace, 0, len(ordered))
	nodeStates := make(map[string]wfNodeState, len(ordered))
	var finalOut tasks.RunOutput
	// Only the graph knows what prior nodes already consumed. Keep their
	// counters even on an early, redacted return. Never publish a partial action.
	defer func() {
		if recover() != nil {
			result = tasks.RunOutput{Status: "uncertain"}
			runErr = errors.New("workflow interrupted, reconcile the outcome before retrying")
		}
		result.TokensIn, result.TokensOut, result.CostMicroUSD = finalOut.TokensIn, finalOut.TokensOut, finalOut.CostMicroUSD
	}()
	finalOut.Status = "completed"
	var firstRejection *tasks.WorkflowRejection
	var anyActionExecuted bool
	var summaries []string
	graphContext := map[string]any{
		"trigger": input.TriggerSource,
		"topic":   input.EventTopic,
	}
	if input.MacroGuardActive {
		graphContext["macro"] = map[string]any{
			"active":         true,
			"action":         input.MacroGuardAction,
			"sizeMultiplier": input.MacroSizeMultiplier,
			"regimeOverride": input.MacroRegimeOverride,
			"event":          input.MacroEventDetail,
		}
		if input.MacroRegimeOverride != "" {
			graphContext["regime"] = input.MacroRegimeOverride
		}
	}
	mergeWebhookEventIntoContext(graphContext, input.EventPayloadJSON)

	publishPulse := func(tr tasks.NodeTrace) {
		if frame != nil && frame.replay {
			return
		}
		if eng != nil {
			trCopy := tr
			eng.PublishEvent(tasks.TaskEvent{
				Event:     "task.node.completed",
				TaskID:    task.ID,
				NodeTrace: &trCopy,
				Reason:    input.RunID,
			})
		}
	}

	for _, node := range ordered {
		if err := ctx.Err(); err != nil {
			return tasks.RunOutput{}, err
		}
		nStart := time.Now()
		trace := tasks.NodeTrace{
			NodeID:  node.ID,
			Kind:    node.Kind,
			Subtype: node.Subtype,
			Label:   node.Label,
			Status:  "completed",
		}
		effectiveCfg := cloneNodeConfig(node.Config)
		var paperExitSide string

		if edges := inEdges[node.ID]; len(edges) > 0 {
			matchedAny := false
			matchedAll := true
			for _, e := range edges {
				srcNode := nodeByID[e.Source]
				srcState := nodeStates[e.Source]
				if !matchesWorkflowEdge(e, srcNode, node, srcState) {
					matchedAll = false
					continue
				}
				matchedAny = true
				if side := srcState.paperExitSide; side != "" {
					if paperExitSide != "" && paperExitSide != side {
						paperExitSide = "conflict"
					} else {
						paperExitSide = side
					}
				}
				if len(e.PayloadMap) > 0 && strings.TrimSpace(srcState.outJSON) != "" {
					if pmB, pmErr := json.Marshal(e.PayloadMap); pmErr == nil {
						mappedStr := tasks.EvalPayloadMap(string(pmB), srcState.outJSON)
						var mapped map[string]any
						if json.Unmarshal([]byte(mappedStr), &mapped) == nil {
							for k, v := range mapped {
								graphContext[k] = v
								effectiveCfg[k] = v
							}
						}
					}
				}
			}
			if !matchedAny || node.ResearchNode() && !matchedAll {
				trace.Status = "skipped"
				trace.Summary = "Skipped (branch not taken)"
				trace.DurationMs = time.Since(nStart).Milliseconds()
				traces = append(traces, trace)
				nodeStates[node.ID] = wfNodeState{unreached: true}
				publishPulse(trace)
				continue
			}
		}

		if research {
			if err := input.CheckResearchLease(ctx); err != nil {
				return tasks.RunOutput{}, err
			}
		} else if input.RunID != "" && task.Attachments.GrantID != "" && (node.Kind == tasks.NodeKindAction || (frame == nil && task.GoalDomain != tasks.GoalMining)) {
			if err := s.requireGrant(ctx, task); err != nil {
				return finalOut, err
			}
		}
		st := wfNodeState{executed: true, condPassed: true, paperExitSide: paperExitSide}

		switch node.Kind {
		case tasks.NodeKindTrigger:
			if isNewsTriggerSubtype(node.Subtype) {
				sig, thr, sum := s.evalNewsTriggerNode(ctx, node, effectiveCfg, task, input, graphContext)
				if strings.EqualFold(strings.TrimSpace(node.Subtype), tasks.SubtypeNewsEvent) && !sig {
					st.unreached, trace.Status = true, "skipped"
				}
				st.sigEmitted = sig
				st.thrHit = thr
				finalOut.SignalEmitted = finalOut.SignalEmitted || sig
				finalOut.ThresholdHit = finalOut.ThresholdHit || thr
				trace.Summary = sum
				break
			}
			st.sigEmitted = true
			if strings.EqualFold(strings.TrimSpace(node.Subtype), "webhook") {
				sym, _ := graphContext["symbol"].(string)
				side, _ := graphContext["side"].(string)
				if sym != "" || side != "" {
					trace.Summary = fmt.Sprintf("TradingView webhook: %s %s", strings.ToUpper(side), strings.ToUpper(sym))
				} else {
					trace.Summary = fmt.Sprintf("Triggered via webhook (%s)", nonEmpty(input.TriggerSource, "webhook"))
				}
			} else {
				trace.Summary = fmt.Sprintf("Triggered via %s", nonEmpty(input.TriggerSource, string(task.ScheduleKind)))
			}

		case tasks.NodeKindData:
			if strings.EqualFold(strings.TrimSpace(node.Subtype), tasks.SubtypeStoryCluster) {
				available, thr, sum := s.evalStoryCluster(ctx, effectiveCfg, graphContext)
				if !available {
					st.unreached, trace.Status = true, "skipped"
				}
				st.thrHit, trace.Summary = thr, sum
				finalOut.ThresholdHit = finalOut.ThresholdHit || thr
				break
			}
			if isNewsDataSubtype(node.Subtype) {
				thr, sum := s.evalNewsDataNode(ctx, node, effectiveCfg, task, graphContext)
				st.thrHit = thr
				finalOut.ThresholdHit = finalOut.ThresholdHit || thr
				trace.Summary = sum
				break
			}
			switch strings.ToLower(strings.TrimSpace(node.Subtype)) {
			case "sample":
				if !research || input.TriggerSource != "manual" {
					return tasks.RunOutput{}, errors.New("example requires manual research")
				}
				title, _ := node.Config["headline"].(string)
				st.evidence = []observation{{Source: "sample", ID: "example", Observed: s.Now().Unix(), Text: title, Unit: "urgency_fraction", Value: 0}}
				trace.Summary = "Manual example"
			case "world_intel":
				var evs []worldintel.IntelEvent
				viaMCP := research && node.Config["mcpRead"] == "get_world_intel" && input.TriggerSource == "scheduler"
				if viaMCP {
					if s.ScheduledIntel == nil {
						return tasks.RunOutput{}, errors.New("scheduled MCP unavailable")
					}
					var err error
					evs, err = s.ScheduledIntel(ctx, input)
					if err != nil {
						return tasks.RunOutput{}, errors.New("scheduled World Intel MCP permission or read failed")
					}
				} else if wi, wErr := s.Intel(); wErr == nil && wi != nil {
					filter := worldintel.EventFilter{MinUrgency: 0.6, Limit: 5}
					if research {
						// Since is inclusive. An observation expires at exactly one hour.
						filter.Since = s.Now().Unix() - researchEvidenceLifetimeSeconds + 1
					}
					evs, _ = wi.ListEvents(ctx, filter)
				} else {
					trace.Summary = "WorldIntel offline"
					break
				}
				if research {
					for _, ev := range evs {
						st.evidence = append(st.evidence, observation{Source: ev.SourceID, ID: ev.ID, Observed: ev.PublishedAt, Text: ev.Title, Value: ev.Urgency, Unit: "urgency_fraction"})
					}
				} else {
					graphContext["intelCount"] = len(evs)
				}
				if len(evs) > 0 {
					if !research {
						graphContext["topCatalyst"] = evs[0].Title
					}
					graphContext["topUrgency"] = evs[0].Urgency
					graphContext["topSentiment"] = evs[0].Sentiment
					trace.Summary = fmt.Sprintf("%d urgent catalysts (top: %s %.0f%%)", len(evs), evs[0].Sentiment, evs[0].Urgency*100)
					if evs[0].Urgency >= 0.75 {
						finalOut.ThresholdHit = true
						st.thrHit = true
					}
				} else {
					trace.Summary = "No urgent catalysts in window"
				}
				if viaMCP {
					trace.Summary = "MCP get_world_intel · " + trace.Summary
				}
			case "wen_round":
				if mEng, mErr := s.Mining(); mErr == nil && mEng != nil {
					cl := nonEmpty(task.ExecutionBinding.Cluster, "devnet")
					rd := mEng.CurrentRound(ctx, cl)
					graphContext["roundSlot"] = rd.RoundSlot
					graphContext["moveBps"] = rd.MoveBps
					trace.Summary = fmt.Sprintf("Round #%d (%s, move %dbps)", rd.RoundSlot, cl, rd.MoveBps)
				} else {
					trace.Summary = "WEN mining round feed unavailable"
				}
			case "orderflow_composite":
				base := marketdata.NormalizeBaseAsset(nonEmpty(configString(effectiveCfg, "base"), nonEmpty(task.ExecutionBinding.Symbol, "BTC")))
				winSec := int64(configFloat(effectiveCfg, "windowSec", 3600))
				if md, mErr := s.Market(); mErr == nil && md != nil {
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
				base := marketdata.NormalizeBaseAsset(nonEmpty(configString(effectiveCfg, "base"), nonEmpty(task.ExecutionBinding.Symbol, "BTC")))
				minLiq := configFloat(effectiveCfg, "minNotionalUsd", 100000)
				if md, mErr := s.Market(); mErr == nil && md != nil {
					liqs, lErr := md.GetLiquidations(ctx, base, configString(effectiveCfg, "venue"), 0, 0, 50)
					if lErr == nil {
						var totalUSD float64
						for _, lq := range liqs {
							totalUSD += lq.NotionalUSD
						}
						graphContext["liqCount"] = len(liqs)
						graphContext["liqNotionalUsd"] = totalUSD
						if totalUSD >= minLiq {
							finalOut.ThresholdHit = true
							st.thrHit = true
						}
						trace.Summary = fmt.Sprintf("%s liquidations: %d prints ($%.0f notional)", base, len(liqs), totalUSD)
					} else {
						trace.Summary = fmt.Sprintf("%s liquidations unavailable", base)
					}
				} else {
					trace.Summary = fmt.Sprintf("Liquidation feed %s ready", base)
				}
			case "tpo_profile":
				venue := nonEmpty(configString(effectiveCfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(effectiveCfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				iv := nonEmpty(configString(effectiveCfg, "interval"), "30m")
				if md, mErr := s.Market(); mErr == nil && md != nil {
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
				venue := nonEmpty(configString(effectiveCfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(effectiveCfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				iv := nonEmpty(configString(effectiveCfg, "interval"), "15m")
				graphContext["venue"] = venue
				graphContext["symbol"] = sym
				graphContext["interval"] = iv
				if md, mErr := s.Market(); mErr == nil && md != nil {
					var cs marketdata.CandleSeries
					var cErr error
					if frame != nil {
						cs.Candles = frame.bars[max(0, len(frame.bars)-48):]
					} else {
						cs, cErr = md.GetCandles(ctx, venue, sym, iv, marketdata.TransformOptions{Style: marketdata.StyleStandard}, 48)
					}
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
			if isNewsConditionSubtype(condSub) {
				passed, rejCode, sum := s.evalNewsConditionNode(ctx, node, effectiveCfg, task, graphContext)
				trace.Summary = sum
				if passed {
					finalOut.SignalEmitted = true
					finalOut.ThresholdHit = true
				} else {
					trace.Status = "skipped"
					rej := tasks.WorkflowRejection{
						Code:      nonEmpty(rejCode, "condition_rejected"),
						NodeID:    node.ID,
						NodeLabel: node.Label,
						Reason:    sum,
					}
					if firstRejection == nil {
						rejCopy := rej
						firstRejection = &rejCopy
					}
					recordWorkflowRejectionLog(ctx, eng, task.ID, input.RunID, rej)
				}
				st.condPassed = passed
				st.sigEmitted = passed
				st.thrHit = passed
				break
			}
			scriptID := nonEmpty(configString(effectiveCfg, "scriptId"), task.Attachments.ScriptID)
			_, hasMinUrg := effectiveCfg["minUrgency"]
			_, hasDip := effectiveCfg["dipPct"]
			_, hasMinPrice := effectiveCfg["minPrice"]
			_, hasMaxPrice := effectiveCfg["maxPrice"]
			minUrg := configFloat(effectiveCfg, "minUrgency", 0.70)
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
					dedupeSignals := input.TriggerSource != "manual" && (frame == nil || !frame.replay)
					if research {
						delete(graphContext, "barTime")
						delete(graphContext, "candleCount")
					}
					sigSide, matched, sigSummary, sErr := s.evalWorkflowFasedScriptCondition(ctx, task, node.ID, effectiveCfg, scriptID, dedupeSignals, graphContext)
					if research && sErr == nil {
						bar, _ := graphContext["barTime"].(int64)
						count, _ := graphContext["candleCount"].(int)
						iv := nonEmpty(configString(node.Config, "interval"), "15m")
						seconds, _ := marketdata.IntervalSeconds(iv)
						if bar > 0 && seconds > 0 {
							entry, _ := graphContext["strategySignal"].(string)
							if !matched || (entry != "long" && entry != "short") {
								entry = ""
							}
							st.evidence = []observation{{Entry: entry, Source: "FasedScript", ID: scriptID, Observed: bar + seconds, Text: sigSummary, Value: float64(count), Unit: "closed_bars"}}
						}
					}
					if sErr != nil {
						if frame != nil {
							return tasks.RunOutput{}, sErr
						}
						trace.Status = "failed"
						st.failed = true
						trace.Summary = sErr.Error()
					} else if matched {
						condPassed = true
						finalOut.SignalEmitted = true
						finalOut.ThresholdHit = true
						if sigSide != "" {
							graphContext["signalSide"] = sigSide
							if task.ExecutionBinding.OrderAccount() == trade.ExecutionModePaper {
								switch graphContext["strategySignal"] {
								case "exit_long", "exit_short":
									if st.paperExitSide != "" && st.paperExitSide != sigSide {
										st.paperExitSide = "conflict"
									} else {
										st.paperExitSide = sigSide
									}
								}
							}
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
				dipReq := configFloat(effectiveCfg, "dipPct", 2.0)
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
			} else if lp, ok := graphContext["lastPrice"].(float64); (ok && (configFloat(effectiveCfg, "minPrice", 0) > 0 || configFloat(effectiveCfg, "maxPrice", 0) > 0)) || hasMinPrice || hasMaxPrice {
				if !ok {
					trace.Status = "skipped"
					trace.Summary = "Price condition not met (no market price)"
				} else {
					minP := configFloat(effectiveCfg, "minPrice", 0)
					maxP := configFloat(effectiveCfg, "maxPrice", 0)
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
			st.condPassed = condPassed
			st.sigEmitted = condPassed
			st.thrHit = condPassed

		case tasks.NodeKindAIGovernor:
			if node.ResearchNode() {
				rec, err := s.research(ctx, task, node, inEdges[node.ID], nodeStates, records, &finalOut)
				if leaseErr := input.CheckResearchLease(ctx); leaseErr != nil {
					return tasks.RunOutput{}, leaseErr
				}
				if err != nil {
					researchErr = err
					trace.Status = "failed"
					trace.Summary = err.Error()
					st.failed = true
					finalOut.Status = "failed"
				} else {
					records[node.ID] = rec
					st.evidence = rec.Evidence
					trace.Summary = "Research complete · " + rec.Model
					if *rec.Result.Abstain {
						trace.Summary = "Abstained · " + rec.Model
						finalOut.Status = "skipped"
						st.condPassed = false
					}
				}
				break
			}
			if task.ExecMode == tasks.ExecStandalone {
				trace.Status = "skipped"
				trace.Summary = "Skipped (Standalone zero-AI mode)"
				st.condPassed = true
				st.sigEmitted = true
			} else if isNewsAIGovernorSubtype(node.Subtype) {
				approved, rejCode, sum, an, gErr := s.evalNewsAIGovernorNode(ctx, node, effectiveCfg, task, graphContext)
				if err := finalOut.AddUsage(int64(an.TokensIn), int64(an.TokensOut), an.CostMicroUSD); err != nil {
					return finalOut, err
				}
				if gErr != nil {
					trace.Status = "failed"
					trace.Summary = sum
					st.failed = true
					st.condPassed = false
				} else if !approved {
					trace.Status = "skipped"
					trace.Summary = sum
					st.condPassed = false
					st.sigEmitted = false
					rej := tasks.WorkflowRejection{
						Code:      nonEmpty(rejCode, tasks.RejectAIThesisVeto),
						NodeID:    node.ID,
						NodeLabel: node.Label,
						Reason:    sum,
					}
					if firstRejection == nil {
						rejCopy := rej
						firstRejection = &rejCopy
					}
					recordWorkflowRejectionLog(ctx, eng, task.ID, input.RunID, rej)
				} else {
					st.condPassed = true
					st.sigEmitted = true
					st.thrHit = an.Materiality >= 75
					finalOut.SignalEmitted = true
					trace.Summary = sum
				}
			} else {
				var personas []tasks.TaskPersona
				var skills []tasks.TaskSkill
				if eng != nil {
					if libs, lErr := eng.ListLibraries(ctx); lErr == nil {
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
				ref, model, routeErr := task.AISelection(node)
				if routeErr != nil {
					finalOut.Status = "failed"
					finalOut.RecommendPause = true
					finalOut.DecisionSummary = routeErr.Error()
					finalOut.PauseReason = routeErr.Error()
					return finalOut, routeErr
				}
				govTask.Attachments.AIProvider, govTask.Attachments.AIModel = ref, model
				if !task.Tainted {
					if prOv := configString(effectiveCfg, "prompt"); prOv != "" {
						govTask.Attachments.PromptTemplate = prOv
					}
				}
				failClosed := configBoolDefault(effectiveCfg, "failClosed", true)
				if task.Tainted || ref != "" {
					failClosed = true
				}
				govInput := input
				if ctxBytes, cErr := json.Marshal(graphContext); cErr == nil && len(ctxBytes) > 2 {
					govInput.ParentOutputJSON = string(ctxBytes)
				}
				govOut, gErr := s.govern(ctx, govTask, personas, skills, finalOut, govInput, failClosed)
				if err := finalOut.AddUsage(govOut.TokensIn, govOut.TokensOut, govOut.CostMicroUSD); err != nil {
					return finalOut, err
				}
				if govOut.Status == "uncertain" {
					finalOut.Status, finalOut.RecommendPause, finalOut.PauseReason = govOut.Status, true, govOut.PauseReason
					return finalOut, gErr
				}
				if gErr != nil {
					trace.Status = "failed"
					trace.Summary = gErr.Error()
					st.failed = true
					st.condPassed = false
					if failClosed {
						finalOut.RecommendPause = true
						finalOut.PauseReason = gErr.Error()
					}
				} else {
					finalOut.RecommendPause = finalOut.RecommendPause || govOut.RecommendPause
					if govOut.PauseReason != "" {
						finalOut.PauseReason = govOut.PauseReason
					}
					st.condPassed = !govOut.RecommendPause
					st.sigEmitted = st.condPassed
					st.thrHit = govOut.ThresholdHit || govOut.RecommendPause
					if !st.condPassed {
						trace.Status = "skipped"
					}
					if govTask.Attachments.AIProvider != "" || govTask.Attachments.AIModel != "" {
						graphContext["aiProvider"] = nonEmpty(govTask.Attachments.AIProvider, "auto")
						graphContext["aiModel"] = govTask.Attachments.AIModel
					}
					graphContext["aiDecision"] = map[string]any{
						"approved": !govOut.RecommendPause,
						"summary":  govOut.DecisionSummary,
						"reason":   govOut.PauseReason,
					}
					trace.Summary = govOut.DecisionSummary
				}
			}

		case tasks.NodeKindAction:
			if finalOut.RecommendPause {
				trace.Status = "skipped"
				trace.Summary = nonEmpty(finalOut.PauseReason, "Skipped (AI governor vetoed action)")
				st.condPassed = false
				break
			}
			if err := task.ValidateOrderTarget(node, effectiveCfg); err != nil {
				finalOut.Status = "failed"
				finalOut.ActionTaken = "invalid_order_target"
				return finalOut, err
			}
			actionSub := strings.ToLower(strings.TrimSpace(node.Subtype))

			// All order nodes share rejection, waiting and signal semantics.
			orderResult := func(kind string, plan *trade.OrderPlan, approvalID string, reused bool, rErr error) error {
				if errors.Is(rErr, trade.ErrExecutionUncertain) {
					finalOut.Status, finalOut.ActionTaken = "uncertain", kind+"_uncertain"
					finalOut.DecisionSummary = "Order outcome needs reconciliation"
					return rErr
				}
				if errors.Is(rErr, trade.ErrStoryRiskRejected) {
					reason := tasks.FormatRejection(tasks.RejectStoryRiskCap, rErr.Error())
					trace.Status = "skipped"
					trace.Summary = reason
					st.condPassed = false
					rej := tasks.WorkflowRejection{Code: tasks.RejectStoryRiskCap, NodeID: node.ID, NodeLabel: node.Label, Reason: reason}
					if firstRejection == nil {
						rejCopy := rej
						firstRejection = &rejCopy
					}
					recordWorkflowRejectionLog(ctx, eng, task.ID, input.RunID, rej)

					return nil
				}
				if rErr != nil {
					trace.Status, trace.Summary = "failed", rErr.Error()
					finalOut.Status, finalOut.ActionTaken = "failed", kind+"_failed"
					return rErr
				}
				anyActionExecuted = true
				if approvalID != "" {
					finalOut.Status, finalOut.ActionTaken = "pending_approval", kind+"_pending_approval"
					finalOut.ThresholdHit, st.thrHit = true, true
				} else if plan != nil {
					graphContext["orderPlanId"] = plan.ID
					graphContext["orderStatus"] = plan.Status
					graphContext["executionMode"] = plan.ExecutionMode

					if kind != "trade_order" {
						graphContext["reusedActivePlan"] = reused
					}
					if kind == "twap_order" || kind == "dca_order" {
						graphContext["slicesFilled"] = plan.SlicesFilled
					}
					finalOut.SignalEmitted, st.sigEmitted = true, true
				}
				return nil
			}
			switch actionSub {
			case tasks.SubtypeRiskAction:
				actTaken, rejCode, sum, rErr := s.NewsRiskAction(ctx, node, effectiveCfg, task, input, graphContext)
				if rErr != nil {
					trace.Status = "failed"
					trace.Summary = rErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "risk_action_failed"
					return finalOut, rErr
				}
				if rejCode != "" {
					trace.Status = "skipped"
					trace.Summary = sum
					st.condPassed = false
					rej := tasks.WorkflowRejection{
						Code:      rejCode,
						NodeID:    node.ID,
						NodeLabel: node.Label,
						Reason:    sum,
					}
					if firstRejection == nil {
						rejCopy := rej
						firstRejection = &rejCopy
					}
					recordWorkflowRejectionLog(ctx, eng, task.ID, input.RunID, rej)
				} else {
					anyActionExecuted = true
					finalOut.SignalEmitted = true
					finalOut.ThresholdHit = true
					finalOut.ActionTaken = nonEmpty(actTaken, "risk_action")
					st.sigEmitted = true
					st.thrHit = true
					trace.Summary = sum
				}

			case tasks.SubtypePolymarketOrder:
				actTaken, rejCode, sum, pErr := s.evalPolymarketOrderNode(ctx, node, effectiveCfg, task, input, graphContext)
				if pErr != nil {
					trace.Status = "failed"
					trace.Summary = pErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "polymarket_order_failed"
					return finalOut, pErr
				}
				if rejCode != "" {
					trace.Status = "skipped"
					trace.Summary = sum
					st.condPassed = false
					rej := tasks.WorkflowRejection{
						Code:      rejCode,
						NodeID:    node.ID,
						NodeLabel: node.Label,
						Reason:    sum,
					}
					if firstRejection == nil {
						rejCopy := rej
						firstRejection = &rejCopy
					}
					recordWorkflowRejectionLog(ctx, eng, task.ID, input.RunID, rej)
				} else {
					anyActionExecuted = true
					finalOut.SignalEmitted = true
					finalOut.ThresholdHit = true
					finalOut.ActionTaken = nonEmpty(actTaken, "polymarket_order")
					st.sigEmitted = true
					st.thrHit = true
					trace.Summary = sum
				}

			case "grid_ladder":
				lp, _ := graphContext["lastPrice"].(float64)
				lower := configFloat(effectiveCfg, "lowerPrice", 0)
				upper := configFloat(effectiveCfg, "upperPrice", 0)
				if lower <= 0 || upper <= lower || lp <= 0 {
					if resolvedPx, rErr := s.resolveWorkflowRefPrice(ctx,
						nonEmpty(configString(effectiveCfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid")),
						nonEmpty(configString(effectiveCfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC")),
						nonEmpty(configString(effectiveCfg, "interval"), "15m"),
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
				levels := int(math.Round(configFloat(effectiveCfg, "levels", 6)))
				if levels < 2 {
					levels = 2
				} else if levels > 20 {
					levels = 20
				}
				totalUSD := configFloat(effectiveCfg, "totalUsd", 1000)
				if totalUSD <= 0 {
					totalUSD = 1000
				}
				bias := strings.ToLower(nonEmpty(configString(effectiveCfg, "side"), "neutral"))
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
				if cap := task.Constraints.MaxSpendUSD; cap > 0 && totalUSD > cap {
					finalOut.Status, finalOut.ActionTaken = "failed", node.Subtype+"_failed"
					return finalOut, errors.New("order outside task spend limit")
				}
				qty := boundedQuantity(totalUSD, math.Max(mid, 1e-6))
				venue := nonEmpty(configString(effectiveCfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(effectiveCfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				plan, approvalID, reused, rErr := s.RouteOrder(ctx, task, input.RunID, node.ID, trade.OrderRequest{
					Venue:      venue,
					Symbol:     sym,
					Interval:   nonEmpty(configString(effectiveCfg, "interval"), "15m"),
					Strategy:   trade.StrategyGrid,
					Side:       orderSide,
					Quantity:   qty,
					EntryPrice: mid,
					GridLower:  lower,
					GridUpper:  upper,
					GridLevels: levels,
					StoryID:    contextString(graphContext, "storyId"),
					ClusterKey: contextString(graphContext, "clusterKey"),
				})
				if err := orderResult("grid_ladder", plan, approvalID, reused, rErr); err != nil {
					return finalOut, err
				}
				if approvalID != "" {
					graphContext["pendingOrder"] = map[string]any{"approvalId": approvalID, "strategy": trade.StrategyGrid, "symbol": sym, "venue": venue, "lower": lower, "upper": upper, "levels": levels, "totalUsd": totalUSD}
					trace.Summary = fmt.Sprintf("Grid %d levels [%.2f..%.2f] awaiting owner approval", levels, lower, upper)
				} else if plan != nil {
					if reused {
						finalOut.ActionTaken = "grid_ladder_evaluated"
						trace.Summary = fmt.Sprintf("Grid %s (%s): evaluated active plan %s (%d levels)", sym, orderDestination(plan), plan.ID, levels)
					} else {
						finalOut.ActionTaken = "grid_ladder_routed"
						trace.Summary = fmt.Sprintf("Grid %d levels [%.2f..%.2f] ($%.0f) routed (%s: %s)", levels, lower, upper, totalUSD, orderDestination(plan), plan.ID)
					}
				}

			case "dca_buy":
				amtUSD := configFloat(effectiveCfg, "amountUsd", 100)
				if amtUSD <= 0 {
					amtUSD = 100
				}
				dipPct := configFloat(effectiveCfg, "dipPct", 2.0)
				maxOrders := int(math.Round(configFloat(effectiveCfg, "maxOrders", 5)))
				if maxOrders < 1 {
					maxOrders = 1
				}
				venue := nonEmpty(configString(effectiveCfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(effectiveCfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				iv := nonEmpty(configString(effectiveCfg, "interval"), "15m")
				refPrice, pxErr := s.resolveWorkflowRefPrice(ctx, venue, sym, iv, graphContext)
				if pxErr != nil {
					trace.Status = "failed"
					trace.Summary = pxErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "dca_order_failed"
					return finalOut, pxErr
				}
				totalUSD := amtUSD * float64(maxOrders)
				if cap := task.Constraints.MaxSpendUSD; cap > 0 && totalUSD > cap {
					finalOut.Status, finalOut.ActionTaken = "failed", node.Subtype+"_failed"
					return finalOut, errors.New("order outside task spend limit")
				}
				qty := boundedQuantity(totalUSD, refPrice)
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
				plan, approvalID, reused, rErr := s.RouteOrder(ctx, task, input.RunID, node.ID, trade.OrderRequest{
					Venue:           venue,
					Symbol:          sym,
					Interval:        iv,
					Strategy:        trade.StrategyDCA,
					Side:            trade.SideBuy,
					Quantity:        qty,
					EntryPrice:      refPrice,
					Slices:          maxOrders,
					IntervalSeconds: cadenceSec,
					StoryID:         contextString(graphContext, "storyId"),
					ClusterKey:      contextString(graphContext, "clusterKey"),
				})
				if err := orderResult("dca_order", plan, approvalID, reused, rErr); err != nil {
					return finalOut, err
				}
				if approvalID != "" {
					graphContext["pendingOrder"] = map[string]any{"approvalId": approvalID, "strategy": trade.StrategyDCA, "symbol": sym, "venue": venue, "amountUsd": amtUSD, "maxOrders": maxOrders}
					trace.Summary = fmt.Sprintf("DCA $%.0f on -%.1f%% dip awaiting owner approval", amtUSD, dipPct)
				} else if plan != nil {
					if reused {
						finalOut.ActionTaken = "dca_order_evaluated"
						trace.Summary = fmt.Sprintf("DCA %s (%s): %d/%d slices filled (%s)", sym, orderDestination(plan), plan.SlicesFilled, plan.Slices, plan.ID)
					} else {
						finalOut.ActionTaken = "dca_order_routed"
						trace.Summary = fmt.Sprintf("DCA $%.0f x %d routed (%s: %s)", amtUSD, maxOrders, orderDestination(plan), plan.ID)
					}
				}

			case "twap_order":
				side := strings.ToLower(nonEmpty(configString(effectiveCfg, "side"), "buy"))
				if side != trade.SideSell {
					side = trade.SideBuy
				}
				totalUSD := configFloat(effectiveCfg, "totalUsd", 500)
				if totalUSD <= 0 {
					totalUSD = 500
				}
				slices := int(math.Round(configFloat(effectiveCfg, "slices", 6)))
				if slices < 2 {
					slices = 2
				} else if slices > 24 {
					slices = 24
				}
				durationMin := int(math.Round(configFloat(effectiveCfg, "durationMin", 30)))
				if durationMin < 1 {
					durationMin = 30
				}
				venue := nonEmpty(configString(effectiveCfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
				sym := nonEmpty(configString(effectiveCfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
				iv := nonEmpty(configString(effectiveCfg, "interval"), "15m")
				refPrice, pxErr := s.resolveWorkflowRefPrice(ctx, venue, sym, iv, graphContext)
				if pxErr != nil {
					trace.Status = "failed"
					trace.Summary = pxErr.Error()
					finalOut.Status = "failed"
					finalOut.ActionTaken = "twap_order_failed"
					return finalOut, pxErr
				}
				if cap := task.Constraints.MaxSpendUSD; cap > 0 && totalUSD > cap {
					finalOut.Status, finalOut.ActionTaken = "failed", node.Subtype+"_failed"
					return finalOut, errors.New("order outside task spend limit")
				}
				qty := boundedQuantity(totalUSD, refPrice)
				sliceCadenceSec := max(60, (durationMin*60)/slices)
				graphContext["twapPlan"] = map[string]any{
					"symbol":      sym,
					"side":        side,
					"totalUsd":    totalUSD,
					"slices":      slices,
					"sliceUsd":    totalUSD / float64(slices),
					"durationMin": durationMin,
				}
				plan, approvalID, reused, rErr := s.RouteOrder(ctx, task, input.RunID, node.ID, trade.OrderRequest{
					Venue:           venue,
					Symbol:          sym,
					Interval:        iv,
					Strategy:        trade.StrategyTWAP,
					Side:            side,
					Quantity:        qty,
					EntryPrice:      refPrice,
					Slices:          slices,
					IntervalSeconds: sliceCadenceSec,
					StoryID:         contextString(graphContext, "storyId"),
					ClusterKey:      contextString(graphContext, "clusterKey"),
				})
				if err := orderResult("twap_order", plan, approvalID, reused, rErr); err != nil {
					return finalOut, err
				}
				if approvalID != "" {
					graphContext["pendingOrder"] = map[string]any{"approvalId": approvalID, "strategy": trade.StrategyTWAP, "symbol": sym, "venue": venue, "side": side, "totalUsd": totalUSD, "slices": slices}
					trace.Summary = fmt.Sprintf("TWAP %s $%.0f awaiting owner approval", strings.ToUpper(side), totalUSD)
				} else if plan != nil {
					if reused {
						finalOut.ActionTaken = "twap_order_evaluated"
						trace.Summary = fmt.Sprintf("TWAP %s (%s): %d/%d slices filled (%s)", sym, orderDestination(plan), plan.SlicesFilled, plan.Slices, plan.ID)
					} else {
						finalOut.ActionTaken = "twap_order_routed"
						trace.Summary = fmt.Sprintf("TWAP %s $%.0f (%d/%d slices) routed (%s: %s)", strings.ToUpper(side), totalUSD, plan.SlicesFilled, plan.Slices, orderDestination(plan), plan.ID)
					}
				}

			case "trade_order":
				_, hasNotional := effectiveCfg["notionalUsd"]
				_, hasSide := effectiveCfg["side"]
				sigSide, hasSignalSide := graphContext["signalSide"].(string)
				if hasNotional || hasSide || (hasSignalSide && sigSide != "") {
					side := strings.ToLower(nonEmpty(configString(effectiveCfg, "side"), nonEmpty(sigSide, trade.SideBuy)))
					if side != trade.SideSell {
						side = trade.SideBuy
					}
					notionalUSD := configFloat(effectiveCfg, "notionalUsd", 250)
					if notionalUSD <= 0 {
						notionalUSD = 250
					}
					orderType := strings.ToLower(nonEmpty(configString(effectiveCfg, "orderType"), trade.StrategyMarket))
					if orderType != trade.StrategyLimit {
						orderType = trade.StrategyMarket
					}
					venue := nonEmpty(configString(effectiveCfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
					sym := nonEmpty(configString(effectiveCfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
					iv := nonEmpty(configString(effectiveCfg, "interval"), "15m")
					refPrice := configFloat(effectiveCfg, "entryPrice", 0)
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
					if cap := task.Constraints.MaxSpendUSD; cap > 0 && notionalUSD > cap {
						finalOut.Status, finalOut.ActionTaken = "failed", "trade_order_failed"
						return finalOut, errors.New("order outside task spend limit")
					}
					if st.paperExitSide != "" && st.paperExitSide != side {
						finalOut.Status, finalOut.ActionTaken = "failed", "trade_order_failed"
						return finalOut, errors.New("order side conflicts with Paper strategy exit")
					}
					qty := boundedQuantity(notionalUSD, refPrice)
					req := trade.OrderRequest{
						Venue:      venue,
						Symbol:     sym,
						Interval:   iv,
						Strategy:   orderType,
						Side:       side,
						Quantity:   qty,
						ReduceOnly: st.paperExitSide != "",
						StoryID:    contextString(graphContext, "storyId"),
						ClusterKey: contextString(graphContext, "clusterKey"),
					}
					if orderType == trade.StrategyLimit || task.Constraints.MaxSpendUSD > 0 {
						req.EntryPrice = refPrice
					}
					if frame != nil && frame.replay {
						trace.Summary = fmt.Sprintf("Replay %s %s %s · %.2f USD at %.8f", venue, sym, side, notionalUSD, refPrice)
						graphContext["proposedOrder"] = req
						break
					}
					plan, approvalID, reused, rErr := s.RouteOrder(ctx, task, input.RunID, node.ID, req)
					if err := orderResult("trade_order", plan, approvalID, reused, rErr); err != nil {
						return finalOut, err
					}
					if approvalID != "" {
						graphContext["pendingOrder"] = map[string]any{"approvalId": approvalID, "strategy": orderType, "symbol": sym, "venue": venue, "side": side, "notionalUsd": notionalUSD}
						trace.Summary = fmt.Sprintf("Order %s %s $%.2f awaiting owner approval", strings.ToUpper(side), sym, notionalUSD)
					} else if plan != nil {
						finalOut.ActionTaken = "trade_order_routed"
						trace.Summary = routedOrderSummary(side, sym, notionalUSD, plan)
					}
					break
				}
				fallthrough

			default:
				// Strip workflow graph on cloned task so domain action executes the concrete strategy cleanly without recursion.
				plainTask := task
				plainTask.WorkflowGraph = nil
				actOut, aErr := s.runDomain(ctx, plainTask, input)
				if aErr != nil {
					trace.Status = "failed"
					trace.Summary = aErr.Error()
					traces = append(traces, trace)
					b, _ := json.Marshal(map[string]any{"nodeTraces": traces, "context": graphContext})
					finalOut.Status = "failed"
					finalOut.ActionTaken = "workflow_graph_failed"
					finalOut.DecisionSummary = fmt.Sprintf("Node %s failed: %v", node.Label, aErr)
					finalOut.ResultJSON = string(b)
					publishPulse(trace)
					return finalOut, aErr
				}
				finalOut.ActionTaken = nonEmpty(actOut.ActionTaken, "workflow_action")
				finalOut.SignalEmitted = finalOut.SignalEmitted || actOut.SignalEmitted
				finalOut.ThresholdHit = finalOut.ThresholdHit || actOut.ThresholdHit
				finalOut.PnLMicroUSD += actOut.PnLMicroUSD
				finalOut.SatEarnedAtoms += actOut.SatEarnedAtoms
				st.sigEmitted = actOut.SignalEmitted
				st.thrHit = actOut.ThresholdHit
				trace.Summary = nonEmpty(actOut.DecisionSummary, "Action executed")
			}

		case tasks.NodeKindNotify:
			finalOut.ThresholdHit = true
			st.thrHit = true
			msgBody := configString(effectiveCfg, "message")
			if msgBody == "" {
				msgBody = nonEmpty(strings.Join(summaries, " -> "), node.Label)
			}
			// Record the message in the run. Only committed runs may notify.
			trace.Summary = msgBody

		case tasks.NodeKindReflect:
			if isNewsReflectSubtype(node.Subtype) {
				trace.Summary = s.ReflectNews(ctx, effectiveCfg, task, graphContext)
			} else {
				trace.Summary = "Self-learning reflection checkpoint ready"
			}
		}

		if st.failed && nodeErr == nil {
			nodeErr = fmt.Errorf("workflow node %s failed", node.ID)
		}
		trace.DurationMs = time.Since(nStart).Milliseconds()
		traces = append(traces, trace)
		// Snapshot mapped outputs now, before another node changes the context.
		if mappedSources[node.ID] {
			nodeOutMap := make(map[string]any, len(graphContext)+5)
			for k, v := range graphContext {
				nodeOutMap[k] = v
			}
			nodeOutMap["nodeId"] = node.ID
			nodeOutMap["status"] = trace.Status
			nodeOutMap["summary"] = trace.Summary
			nodeOutMap["condPassed"] = st.condPassed
			nodeOutMap["signalEmitted"] = st.sigEmitted
			nodeOutMap["thresholdHit"] = st.thrHit
			if outB, oErr := json.Marshal(nodeOutMap); oErr == nil {
				st.outJSON = string(outB)
			}
		}
		nodeStates[node.ID] = st
		if node.Kind == tasks.NodeKindAction && input.RunID != "" && eng != nil && task.Attachments.GrantID != "" {
			ref := map[string]any{"nodeId": node.ID, "revision": task.ActiveRevision, "status": finalOut.Status}
			if pending, ok := graphContext["pendingOrder"].(map[string]any); ok {
				ref["approvalId"] = pending["approvalId"]
			}
			for _, key := range []string{"orderPlanId", "polymarketOrderId"} {
				if id, ok := graphContext[key].(string); ok {
					ref[key] = id
				}
			}
			meta, _ := json.Marshal(ref)
			if _, err := eng.Store().AppendLog(context.WithoutCancel(ctx), tasks.TaskLog{TaskID: task.ID, RunID: input.RunID, Stage: "workflow.action", Message: finalOut.ActionTaken, MetaJSON: string(meta)}); err != nil {
				return tasks.RunOutput{Status: "uncertain", DecisionSummary: "Action outcome needs reconciliation"}, err
			}
		}
		publishPulse(trace)
		if trace.Summary != "" {
			summaries = append(summaries, fmt.Sprintf("%s: %s", node.Label, trace.Summary))
		}
		if research && finalOut.Status != "completed" {
			break
		}
		if finalOut.Status == "pending_approval" {
			break
		}
	}

	if firstRejection != nil && !anyActionExecuted && finalOut.Status == "completed" {
		finalOut.Status = "skipped"
		finalOut.ActionTaken = "rejected_" + firstRejection.Code
		finalOut.DecisionSummary = firstRejection.Reason
	} else {
		if finalOut.ActionTaken == "" {
			finalOut.ActionTaken = "workflow_graph_executed"
		}
		finalOut.DecisionSummary = fmt.Sprintf("Graph (%d nodes): %s", len(traces), nonEmpty(strings.Join(summaries, " | "), "completed"))
	}
	resPayload := map[string]any{
		"nodeTraces": traces,
		"context":    graphContext,
	}
	if firstRejection != nil {
		resPayload["rejection"] = firstRejection
	}
	if research {
		finalOut.SignalEmitted, finalOut.ThresholdHit = false, false
		resPayload["research"] = records
		delete(resPayload, "context")
		if len(records) == 0 && researchErr == nil {
			finalOut.Status = "skipped"
			finalOut.DecisionSummary = "Waiting for required evidence"
		}
	}
	resB, _ := json.Marshal(resPayload)
	finalOut.ResultJSON = string(resB)
	if nodeErr != nil && researchErr == nil && (finalOut.Status == "completed" || finalOut.Status == "skipped") {
		finalOut.Status, finalOut.ActionTaken = "failed", "workflow_graph_failed"
		return finalOut, nodeErr
	}
	return finalOut, researchErr
}

func configBoolDefault(m map[string]any, key string, fallback bool) bool {
	if m == nil {
		return fallback
	}
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		low := strings.ToLower(strings.TrimSpace(b))
		if low == "true" || low == "1" || low == "yes" {
			return true
		}
		if low == "false" || low == "0" || low == "no" {
			return false
		}
	}
	return fallback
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

func (s Runtime) resolveWorkflowRefPrice(ctx context.Context, venue, sym, interval string, graphContext map[string]any) (float64, error) {
	if lp, ok := graphContext["lastPrice"].(float64); ok && lp > 0 && !math.IsNaN(lp) && !math.IsInf(lp, 0) {
		return lp, nil
	}
	if frame := workspaceFrame(ctx); frame != nil {
		return frame.bars[len(frame.bars)-1].Close, nil
	}
	if md, err := s.Market(); err == nil && md != nil {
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

// Keep the rounded quantity inside the reviewed notional, even at an exact spend cap.
func boundedQuantity(amount, price float64) float64 {
	qty := amount / price
	if qty*price > amount {
		return math.Nextafter(qty, 0)
	}
	return qty
}

func orderDestination(plan *trade.OrderPlan) string {
	destination := plan.ExecutionMode
	if destination == trade.ExecutionModeLive && plan.ExecutionNetwork != "" {
		destination = plan.ExecutionNetwork
	}
	return destination
}

func routedOrderSummary(side, sym string, notionalUSD float64, plan *trade.OrderPlan) string {
	return fmt.Sprintf("Order %s %s $%.2f (%s) routed: %s", strings.ToUpper(side), sym, notionalUSD, orderDestination(plan), plan.ID)
}
