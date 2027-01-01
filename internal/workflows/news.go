package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func isNewsTriggerSubtype(sub string) bool {
	switch strings.ToLower(strings.TrimSpace(sub)) {
	case tasks.SubtypeNewsEvent, tasks.SubtypePredictionShift:
		return true
	default:
		return false
	}
}

func isNewsDataSubtype(sub string) bool {
	switch strings.ToLower(strings.TrimSpace(sub)) {
	case tasks.SubtypePredictionBook, tasks.SubtypePortfolioExposure:
		return true
	default:
		return false
	}
}

func isNewsConditionSubtype(sub string) bool {
	switch strings.ToLower(strings.TrimSpace(sub)) {
	case tasks.SubtypeNewsGate, tasks.SubtypePricedInGuard, tasks.SubtypeOrderflowConfirm:
		return true
	default:
		return false
	}
}

func isNewsAIGovernorSubtype(sub string) bool {
	return strings.EqualFold(strings.TrimSpace(sub), tasks.SubtypeNewsThesis)
}

func isNewsReflectSubtype(sub string) bool {
	return strings.EqualFold(strings.TrimSpace(sub), tasks.SubtypeNewsOutcomeEval)
}

func contextString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func contextFloat(m map[string]any, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func contextInt(m map[string]any, key string) int {
	f, ok := contextFloat(m, key)
	if !ok {
		return 0
	}
	return int(math.Round(f))
}

func contextInt64(m map[string]any, key string) int64 {
	f, ok := contextFloat(m, key)
	if !ok {
		return 0
	}
	return int64(math.Round(f))
}

func contextBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	b, _ := v.(bool)
	return b
}

func applyStoryToGraphContext(graphContext map[string]any, st worldintel.CanonicalStory, nowMs int64, explicitClusterKey string) {
	graphContext["storyId"] = st.StoryID
	graphContext["storyTitle"] = st.Title
	graphContext["storyCategory"] = st.Category
	graphContext["storyCatalyst"] = st.Catalyst
	graphContext["credibility"] = st.Credibility
	graphContext["importance"] = st.Importance
	graphContext["uniquePublishers"] = st.UniquePublishers
	graphContext["mentionCount"] = st.MentionCount
	graphContext["publishers"] = st.Publishers
	graphContext["storyVelocity"] = st.Velocity
	graphContext["velocityTrend"] = st.VelocityTrend
	graphContext["storyPhase"] = st.Phase
	graphContext["storySentiment"] = st.Sentiment
	graphContext["storyLane"] = st.Lane
	graphContext["isOpinion"] = st.IsOpinion
	graphContext["isHistorical"] = st.IsHistorical
	graphContext["storyTickers"] = st.Tickers
	refMs := st.ReceivedAtMs
	if refMs <= 0 {
		refMs = st.FirstSeenMs
	}
	if refMs <= 0 && st.PublishedAt > 0 {
		refMs = st.PublishedAt * 1000
	}
	ageSec := int64(0)
	if refMs > 0 && nowMs > refMs {
		ageSec = (nowMs - refMs) / 1000
	}
	graphContext["storyAgeSec"] = ageSec

	clusterKey := strings.TrimSpace(explicitClusterKey)
	if clusterKey == "" {
		cat := strings.ToLower(strings.TrimSpace(nonEmpty(st.Category, "general")))
		catal := strings.ToLower(strings.TrimSpace(nonEmpty(st.Catalyst, "news")))
		clusterKey = cat + ":" + catal
	}
	graphContext["clusterKey"] = clusterKey

	if contextString(graphContext, "symbol") == "" && len(st.Tickers) > 0 {
		graphContext["symbol"] = strings.ToUpper(strings.TrimSpace(st.Tickers[0]))
	}
}

func (s Runtime) evalNewsTriggerNode(ctx context.Context, node tasks.WorkflowNode, cfg map[string]any, task tasks.Task, input tasks.RunInput, graphContext map[string]any) (sigEmitted bool, thrHit bool, summary string) {
	sub := strings.ToLower(strings.TrimSpace(node.Subtype))
	nowMs := s.Now().UTC().UnixMilli()

	// Merge any news-specific event payload fields passed via EventPayloadJSON.
	if strings.TrimSpace(input.EventPayloadJSON) != "" {
		var ev map[string]any
		if json.Unmarshal([]byte(input.EventPayloadJSON), &ev) == nil && len(ev) > 0 {
			for _, k := range []string{"storyId", "clusterKey", "marketId", "yesProb", "oddsDelta24h", "credibility", "importance", "uniquePublishers", "storyAgeSec", "isOpinion", "isHistorical"} {
				if v, ok := ev[k]; ok && v != nil {
					graphContext[k] = v
				}
			}
		}
	}

	wi, wErr := s.Intel()

	switch sub {
	case tasks.SubtypeNewsEvent:
		explicitStoryID := nonEmpty(configString(cfg, "storyId"), contextString(graphContext, "storyId"))
		clusterOverride := configString(cfg, "clusterKey")
		if wi != nil && wErr == nil {
			if explicitStoryID != "" {
				if st, found, gErr := wi.GetStory(ctx, explicitStoryID); gErr == nil && found && automation.OriginalNewsStory(st) {
					applyStoryToGraphContext(graphContext, st, nowMs, clusterOverride)
					return true, st.Importance >= 75, fmt.Sprintf("News event [%s]: %s (cred=%d imp=%d pubs=%d)", st.Catalyst, truncateSummary(st.Title, 64), st.Credibility, st.Importance, st.UniquePublishers)
				}
				return false, false, "Story unavailable or revised"
			}
			stories, lErr := wi.ListStories(ctx, worldintel.StoryFilter{
				Category:       configString(cfg, "category"),
				Catalyst:       configString(cfg, "catalyst"),
				Ticker:         nonEmpty(configString(cfg, "ticker"), configString(cfg, "symbol")),
				Lane:           configString(cfg, "lane"),
				Query:          configString(cfg, "query"),
				MinImportance:  int(math.Round(configFloat(cfg, "minImportance", 0))),
				MinCredibility: int(math.Round(configFloat(cfg, "minCredibility", 0))),
				Limit:          5,
			})
			if lErr == nil && len(stories) > 0 && automation.OriginalNewsStory(stories[0]) {
				st := stories[0]
				applyStoryToGraphContext(graphContext, st, nowMs, clusterOverride)
				return true, st.Importance >= 75, fmt.Sprintf("News event [%s]: %s (cred=%d imp=%d pubs=%d)", st.Catalyst, truncateSummary(st.Title, 64), st.Credibility, st.Importance, st.UniquePublishers)
			}
		}
		return false, false, "News trigger: no matching canonical story"

	case tasks.SubtypePredictionShift:
		minShift := configFloat(cfg, "minShiftPct", 0.05)
		if minShift > 1 {
			minShift = minShift / 100.0
		}
		if wi != nil && wErr == nil {
			list, lErr := wi.ListPredictions(ctx, worldintel.PredictionFilter{
				Venue:    configString(cfg, "venue"),
				Category: configString(cfg, "category"),
				Query:    nonEmpty(configString(cfg, "query"), task.ExecutionBinding.Symbol),
				Limit:    25,
			})
			if lErr == nil && len(list.Markets) > 0 {
				best := list.Markets[0]
				for _, m := range list.Markets[1:] {
					if math.Abs(m.Change24h) > math.Abs(best.Change24h) {
						best = m
					}
				}
				graphContext["predictionMarketId"] = best.ID
				graphContext["predictionVenue"] = best.Venue
				graphContext["predictionQuestion"] = best.Question
				graphContext["yesProb"] = best.YesProb
				graphContext["noProb"] = best.NoProb
				graphContext["oddsDelta24h"] = best.Change24h
				graphContext["predictionLiquidity"] = best.Liquidity
				graphContext["predictionVolume24h"] = best.Volume24h
				if contextString(graphContext, "storyId") == "" {
					graphContext["storyId"] = "pred:" + best.ID
				}
				if contextString(graphContext, "clusterKey") == "" {
					graphContext["clusterKey"] = "prediction:" + nonEmpty(best.Category, "general")
				}
				if contextString(graphContext, "symbol") == "" && len(best.Tickers) > 0 {
					graphContext["symbol"] = strings.ToUpper(best.Tickers[0])
				}
				hit := math.Abs(best.Change24h) >= minShift
				return true, hit, fmt.Sprintf("Prediction shift [%s]: %s (Yes %.0f%%, Δ24h %+.1f%%)", best.Venue, truncateSummary(best.Question, 52), best.YesProb*100, best.Change24h*100)
			}
		}
		if yp, ok := contextFloat(graphContext, "yesProb"); ok && yp > 0 {
			delta, _ := contextFloat(graphContext, "oddsDelta24h")
			return true, math.Abs(delta) >= minShift, fmt.Sprintf("Prediction shift payload (Yes %.0f%%, Δ %+.1f%%)", yp*100, delta*100)
		}
		return false, false, "Prediction shift trigger: no matching markets"
	}
	return true, false, fmt.Sprintf("Triggered via %s", nonEmpty(input.TriggerSource, string(task.ScheduleKind)))
}

func (s Runtime) evalStoryCluster(ctx context.Context, cfg, graphContext map[string]any) (available, threshold bool, summary string) {
	nowMs := s.Now().UTC().UnixMilli()
	wi, err := s.Intel()
	if err != nil || wi == nil {
		return false, false, "WorldIntel offline for story_cluster"
	}
	sid := nonEmpty(configString(cfg, "storyId"), contextString(graphContext, "storyId"))
	var st worldintel.CanonicalStory
	var found bool
	if sid != "" {
		st, found, _ = wi.GetStory(ctx, sid)
	} else {
		if list, lErr := wi.ListStories(ctx, worldintel.StoryFilter{
			Category: configString(cfg, "category"),
			Ticker:   nonEmpty(configString(cfg, "ticker"), contextString(graphContext, "symbol")),
			Limit:    1,
		}); lErr == nil && len(list) > 0 {
			st = list[0]
			found = true
		}
	}
	if !found || !automation.OriginalNewsStory(st) {
		return false, false, "Story cluster not found"
	}
	applyStoryToGraphContext(graphContext, st, nowMs, configString(cfg, "clusterKey"))
	return true, st.UniquePublishers >= 2 || st.Velocity >= 1.5,
		fmt.Sprintf("Cluster %s: %d publishers, velocity %.2f (%s), phase=%s", st.StoryID, st.UniquePublishers, st.Velocity, st.VelocityTrend, st.Phase)
}

func (s Runtime) evalNewsDataNode(ctx context.Context, node tasks.WorkflowNode, cfg map[string]any, task tasks.Task, graphContext map[string]any) (thrHit bool, summary string) {
	sub := strings.ToLower(strings.TrimSpace(node.Subtype))

	switch sub {
	case tasks.SubtypePredictionBook:
		wi, err := s.Intel()
		if err != nil || wi == nil {
			return false, "WorldIntel offline for prediction_book"
		}
		query := nonEmpty(configString(cfg, "query"), nonEmpty(contextString(graphContext, "predictionQuestion"), contextString(graphContext, "symbol")))
		list, lErr := wi.ListPredictions(ctx, worldintel.PredictionFilter{
			Venue:    configString(cfg, "venue"),
			Category: configString(cfg, "category"),
			Query:    query,
			Limit:    10,
		})
		if lErr != nil || len(list.Markets) == 0 {
			return false, "No matching prediction book found"
		}
		targetID := nonEmpty(configString(cfg, "marketId"), contextString(graphContext, "predictionMarketId"))
		picked := list.Markets[0]
		if targetID != "" {
			for _, m := range list.Markets {
				if m.ID == targetID {
					picked = m
					break
				}
			}
		}
		graphContext["predictionMarketId"] = picked.ID
		graphContext["predictionVenue"] = picked.Venue
		graphContext["predictionQuestion"] = picked.Question
		graphContext["yesProb"] = picked.YesProb
		graphContext["noProb"] = picked.NoProb
		graphContext["oddsDelta24h"] = picked.Change24h
		graphContext["predictionLiquidity"] = picked.Liquidity
		graphContext["predictionVolume24h"] = picked.Volume24h
		graphContext["predictionEndDate"] = picked.EndDate
		graphContext["predictionSlug"] = picked.Slug
		// Hydrate verbatim Polymarket resolution rules + skeptic audit whenever Polymarket is selected.
		if strings.EqualFold(picked.Venue, worldintel.VenuePolymarket) {
			if s.Book != nil {
				if book, bErr := s.Book(ctx, picked.ID, picked.Slug); bErr == nil {
					audit := predictions.AuditResolutionRules(book, predictions.RuleAuditOptions{}, s.Now().UTC())
					graphContext["rulesPrimary"] = book.RulesPrimary
					graphContext["resolutionSource"] = book.ResolutionSource
					graphContext["endDateIso"] = book.EndDateISO
					graphContext["yesTokenId"] = book.YesTokenID
					graphContext["noTokenId"] = book.NoTokenID
					graphContext["negRisk"] = book.NegRisk
					graphContext["umaStatus"] = book.UMAStatus
					graphContext["ruleAuditPassed"] = audit.Passed
					graphContext["ruleAuditVerdict"] = audit.Verdict
					graphContext["ruleAuditSummary"] = audit.Summary
				}
			}
		}
		return false, fmt.Sprintf("Prediction book [%s]: Yes=%.1f%% No=%.1f%% liq=$%.0f", picked.Venue, picked.YesProb*100, picked.NoProb*100, picked.Liquidity)

	case tasks.SubtypePortfolioExposure:
		ts, err := s.Trade()
		if err != nil || ts == nil {
			return false, "Trade engine offline for portfolio_exposure"
		}
		snap, sErr := ts.GetSnapshot(ctx)
		if sErr != nil {
			return false, "Failed to read portfolio exposure"
		}
		filterSym := strings.ToUpper(strings.TrimSpace(nonEmpty(configString(cfg, "symbol"), nonEmpty(contextString(graphContext, "symbol"), task.ExecutionBinding.Symbol))))
		if filterSym == "*" || strings.EqualFold(filterSym, "ALL") {
			filterSym = ""
		}
		var totalNotional float64
		var matching []map[string]any
		primarySide := ""
		for _, pos := range snap.PaperPositions {
			if pos.Status != "open" || pos.Quantity <= 0 {
				continue
			}
			if filterSym != "" && !strings.EqualFold(pos.Symbol, filterSym) {
				continue
			}
			px := pos.MarkPrice
			if px <= 0 {
				px = pos.EntryPrice
			}
			notional := pos.Quantity * px
			totalNotional += notional
			if primarySide == "" {
				primarySide = pos.Side
			}
			matching = append(matching, map[string]any{
				"id":          pos.ID,
				"venue":       pos.Venue,
				"symbol":      pos.Symbol,
				"side":        pos.Side,
				"quantity":    pos.Quantity,
				"notionalUsd": notional,
			})
		}
		graphContext["hasExposure"] = len(matching) > 0
		graphContext["exposureNotionalUsd"] = totalNotional
		graphContext["exposureSide"] = primarySide
		graphContext["openPositionCount"] = len(matching)
		graphContext["openPositions"] = matching
		if len(matching) == 0 {
			return false, fmt.Sprintf("Portfolio exposure (%s): flat ($0)", nonEmpty(filterSym, "ALL"))
		}
		return true, fmt.Sprintf("Portfolio exposure (%s): %d open pos, $%.2f notional", nonEmpty(filterSym, "ALL"), len(matching), totalNotional)
	}
	return false, "News data node skipped"
}

func (s Runtime) evalNewsConditionNode(ctx context.Context, node tasks.WorkflowNode, cfg map[string]any, task tasks.Task, graphContext map[string]any) (passed bool, rejectCode string, summary string) {
	sub := strings.ToLower(strings.TrimSpace(node.Subtype))
	switch sub {
	case tasks.SubtypeNewsGate:
		in := tasks.NewsGateInput{
			StoryID:          contextString(graphContext, "storyId"),
			Credibility:      contextInt(graphContext, "credibility"),
			Importance:       contextInt(graphContext, "importance"),
			UniquePublishers: contextInt(graphContext, "uniquePublishers"),
			AgeSec:           contextInt64(graphContext, "storyAgeSec"),
			IsOpinion:        contextBool(graphContext, "isOpinion"),
			IsHistorical:     contextBool(graphContext, "isHistorical"),
		}
		rule := tasks.NewsGateRule{
			MinCredibility: int(math.Round(configFloat(cfg, "minCredibility", 65))),
			MinImportance:  int(math.Round(configFloat(cfg, "minImportance", 0))),
			MinPublishers:  int(math.Round(configFloat(cfg, "minPublishers", 1))),
			MaxAgeSec:      int64(math.Round(configFloat(cfg, "maxAgeSec", 3600))),
			RejectOpinion:  configBoolDefault(cfg, "rejectOpinion", true),
			RejectHistoric: configBoolDefault(cfg, "rejectHistorical", true),
		}
		return tasks.EvalNewsGate(in, rule)

	case tasks.SubtypePricedInGuard:
		yp, hasYP := contextFloat(graphContext, "yesProb")
		moveAbs, hasMove := contextFloat(graphContext, "priceMoveAbs")
		atrVal, hasATR := contextFloat(graphContext, "atr")
		if !hasMove || !hasATR {
			venue := nonEmpty(configString(cfg, "venue"), nonEmpty(contextString(graphContext, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid")))
			sym := nonEmpty(configString(cfg, "symbol"), nonEmpty(contextString(graphContext, "symbol"), task.ExecutionBinding.Symbol))
			iv := nonEmpty(configString(cfg, "interval"), "15m")
			if sym != "" {
				if md, mErr := s.Market(); mErr == nil && md != nil {
					if cs, cErr := md.GetCandles(ctx, venue, sym, iv, marketdata.TransformOptions{Style: marketdata.StyleStandard}, 24); cErr == nil && len(cs.Candles) >= 3 {
						n := len(cs.Candles)
						var trSum float64
						for i := 1; i < n; i++ {
							c := cs.Candles[i]
							prevClose := cs.Candles[i-1].Close
							tr := math.Max(c.High-c.Low, math.Max(math.Abs(c.High-prevClose), math.Abs(c.Low-prevClose)))
							trSum += tr
						}
						atrVal = trSum / float64(n-1)
						moveAbs = math.Abs(cs.Candles[n-1].Close - cs.Candles[n-2].Open)
						hasATR = atrVal > 0
						hasMove = true
						graphContext["atr"] = atrVal
						graphContext["priceMoveAbs"] = moveAbs
						graphContext["lastPrice"] = cs.Candles[n-1].Close
					}
				}
			}
		}
		in := tasks.PricedInInput{
			YesProb:       yp,
			HasPrediction: hasYP && yp > 0,
			PriceMoveAbs:  moveAbs,
			ATR:           atrVal,
			HasATR:        hasATR && hasMove && atrVal > 0,
		}
		rule := tasks.PricedInRule{
			MaxYesProb: configFloat(cfg, "maxYesProb", 0.90),
			MinYesProb: configFloat(cfg, "minYesProb", 0),
			MaxATRMult: configFloat(cfg, "maxAtrMult", 2.5),
		}
		return tasks.EvalPricedInGuard(in, rule)

	case tasks.SubtypeOrderflowConfirm:
		desiredSide := nonEmpty(configString(cfg, "side"), nonEmpty(contextString(graphContext, "signalSide"), "buy"))
		minAbsCVD := configFloat(cfg, "minAbsCvdUsd", 1000)
		cvd, hasCVD := contextFloat(graphContext, "compositeCvdUsd")
		if !hasCVD {
			base := marketdata.NormalizeBaseAsset(nonEmpty(configString(cfg, "base"), nonEmpty(contextString(graphContext, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))))
			winSec := int64(configFloat(cfg, "windowSec", 3600))
			if md, mErr := s.Market(); mErr == nil && md != nil {
				if comp, cErr := md.GetCrossExchangeComposite(ctx, base, winSec); cErr == nil {
					cvd = comp.CompositeCVDUSD
					hasCVD = true
					graphContext["compositeCvdUsd"] = cvd
				}
			}
		}
		if !hasCVD {
			return false, tasks.RejectOrderflowDivergent, tasks.FormatRejection(tasks.RejectOrderflowDivergent, "composite CVD feed unavailable")
		}
		return tasks.EvalOrderflowConfirm(desiredSide, cvd, minAbsCVD)
	}
	return true, "", "News condition passed"
}

func (s Runtime) evalNewsAIGovernorNode(ctx context.Context, node tasks.WorkflowNode, cfg map[string]any, task tasks.Task, graphContext map[string]any) (approved bool, rejectCode string, summary string, analysis worldintel.NewsAnalysis, err error) {
	sid := nonEmpty(configString(cfg, "storyId"), contextString(graphContext, "storyId"))
	if sid == "" {
		return false, tasks.RejectNewsNoStory, tasks.FormatRejection(tasks.RejectNewsNoStory, "news_thesis requires an upstream storyId"), worldintel.NewsAnalysis{}, nil
	}
	wi, wErr := s.Intel()
	if wErr != nil || wi == nil {
		return false, tasks.RejectAIThesisVeto, tasks.FormatRejection(tasks.RejectAIThesisVeto, "worldintel service unavailable"), worldintel.NewsAnalysis{}, nil
	}
	force := configBoolDefault(cfg, "force", false)
	an, tErr := wi.TriageStory(ctx, sid, force)
	if tErr != nil {
		return false, tasks.RejectAIThesisVeto, tasks.FormatRejection(tasks.RejectAIThesisVeto, "triage failed: "+tErr.Error()), worldintel.NewsAnalysis{}, tErr
	}

	// Enforce +2 severity upgrade cap against deterministic story base importance.
	baseImp := contextInt(graphContext, "importance")
	clampedMat := tasks.ClampSeverityUpgrade(baseImp, an.Materiality)
	an.Materiality = clampedMat

	minMat := int(math.Round(configFloat(cfg, "minMateriality", 60)))
	minSurp := int(math.Round(configFloat(cfg, "minSurprise", 0)))
	skeptic := configBoolDefault(cfg, "skeptic", false)
	vetoOnIgnore := configBoolDefault(cfg, "vetoOnIgnore", true)

	graphContext["newsThesis"] = map[string]any{
		"storyId":      an.StoryID,
		"materiality":  an.Materiality,
		"surprise":     an.Surprise,
		"horizon":      an.Horizon,
		"action":       an.Action,
		"thesis":       an.Thesis,
		"invalidation": an.Invalidation,
		"provider":     an.Provider,
		"model":        an.Model,
	}

	if vetoOnIgnore && strings.EqualFold(strings.TrimSpace(an.Action), "ignore") {
		reason := tasks.FormatRejection(tasks.RejectAIThesisVeto, fmt.Sprintf("thesis action=ignore (mat=%d, surp=%d)", an.Materiality, an.Surprise))
		graphContext["aiDecision"] = map[string]any{"approved": false, "summary": reason, "reason": reason}
		return false, tasks.RejectAIThesisVeto, reason, an, nil
	}
	if an.Materiality < minMat {
		reason := tasks.FormatRejection(tasks.RejectAIThesisVeto, fmt.Sprintf("materiality %d < %d", an.Materiality, minMat))
		graphContext["aiDecision"] = map[string]any{"approved": false, "summary": reason, "reason": reason}
		return false, tasks.RejectAIThesisVeto, reason, an, nil
	}
	if an.Surprise < minSurp {
		reason := tasks.FormatRejection(tasks.RejectAIThesisVeto, fmt.Sprintf("surprise %d < %d", an.Surprise, minSurp))
		graphContext["aiDecision"] = map[string]any{"approved": false, "summary": reason, "reason": reason}
		return false, tasks.RejectAIThesisVeto, reason, an, nil
	}
	if skeptic {
		pubs := contextInt(graphContext, "uniquePublishers")
		if pubs > 0 && pubs < 2 && an.Materiality < 80 {
			reason := tasks.FormatRejection(tasks.RejectAIThesisVeto, fmt.Sprintf("skeptic veto: single-source story (%d pub) with materiality %d < 80", pubs, an.Materiality))
			graphContext["aiDecision"] = map[string]any{"approved": false, "summary": reason, "reason": reason}
			return false, tasks.RejectAIThesisVeto, reason, an, nil
		}
	}

	// Derive preferred trade direction from asset impacts for downstream trade_order nodes.
	targetSym := strings.ToUpper(strings.TrimSpace(nonEmpty(contextString(graphContext, "symbol"), task.ExecutionBinding.Symbol)))
	var chosenImpact *worldintel.AssetImpact
	for i := range an.AssetImpacts {
		imp := &an.AssetImpacts[i]
		if targetSym != "" && strings.EqualFold(imp.Symbol, targetSym) {
			chosenImpact = imp
			break
		}
		if chosenImpact == nil || imp.Conviction > chosenImpact.Conviction {
			chosenImpact = imp
		}
	}
	if chosenImpact != nil {
		if chosenImpact.Direction < 0 {
			graphContext["signalSide"] = trade.SideSell
		} else if chosenImpact.Direction > 0 {
			graphContext["signalSide"] = trade.SideBuy
		}
		if contextString(graphContext, "symbol") == "" && strings.TrimSpace(chosenImpact.Symbol) != "" {
			graphContext["symbol"] = strings.ToUpper(strings.TrimSpace(chosenImpact.Symbol))
		}
	}
	sum := fmt.Sprintf("Thesis approved [%s]: %s (mat=%d, surp=%d, via %s)", an.Action, truncateSummary(an.Thesis, 72), an.Materiality, an.Surprise, nonEmpty(an.Provider, "deterministic"))
	graphContext["aiDecision"] = map[string]any{"approved": true, "summary": sum, "action": an.Action}
	return true, "", sum, an, nil
}

func (s Runtime) NewsRiskAction(ctx context.Context, node tasks.WorkflowNode, cfg map[string]any, task tasks.Task, input tasks.RunInput, graphContext map[string]any) (actionTaken string, rejectCode string, summary string, err error) {
	mode := strings.ToLower(strings.TrimSpace(nonEmpty(configString(cfg, "riskMode"), nonEmpty(configString(cfg, "mode"), "flatten_symbol"))))
	b := task.ExecutionBinding
	paper := func(v tasks.ExecutionBinding) bool {
		return v.WalletHandle == "" && (v.AccountID == "" || v.AccountID == "paper")
	}
	// Only paper positions are available in this snapshot. Never apply them to a funded account.
	if task.Tainted || (!paper(b) && (mode != "pause_bots" || task.Status != tasks.StatusActive || task.ApprovalPolicy != tasks.ApprovalAuto || b.AccountID == "" || b.Venue == "" || b.Cluster == "")) {
		return "", tasks.RejectRuleAudit, "risk action outside approved account scope", nil
	}
	if !paper(b) {
		if err := s.requireGrant(ctx, task); err != nil {
			return "", tasks.RejectRuleAudit, err.Error(), err
		}
	}
	filterSym := strings.ToUpper(strings.TrimSpace(nonEmpty(configString(cfg, "symbol"), nonEmpty(contextString(graphContext, "symbol"), b.Symbol))))
	if filterSym == "*" || filterSym == "ALL" {
		filterSym = ""
	}
	if b.Symbol != "" && !strings.EqualFold(b.Symbol, filterSym) {
		return "", tasks.RejectRuleAudit, "risk action outside approved market", nil
	}
	switch mode {
	case "pause_bots":
		eng, eErr := s.Tasks()
		if eErr != nil || eng == nil {
			return "", "", "", errors.New("tasks engine unavailable for pause_bots")
		}
		allTasks, lErr := eng.ListTasks(ctx, tasks.TaskFilter{
			GoalDomain: tasks.GoalTrading,
			Status:     tasks.StatusActive,
			Limit:      100,
		})
		if lErr != nil {
			return "", "", "", lErr
		}
		reason := fmt.Sprintf("News circuit breaker (%s: %s)", task.Name, nonEmpty(contextString(graphContext, "storyId"), "risk_action"))
		paused := make([]string, 0, len(allTasks))
		for _, t := range allTasks {
			target := t.ExecutionBinding
			if paper(b) != paper(target) || (b.Venue != "" && b.Venue != target.Venue) || (b.Cluster != "" && b.Cluster != target.Cluster) {
				continue
			}
			if !paper(b) && (b.AccountID != target.AccountID || b.WalletHandle != target.WalletHandle) {
				continue
			}
			if t.ID == task.ID {
				continue
			}
			if filterSym != "" && !strings.EqualFold(t.ExecutionBinding.Symbol, filterSym) {
				continue
			}
			if _, pErr := eng.Pause(ctx, t.ID, reason); pErr == nil {
				paused = append(paused, t.ID)
			}
		}
		graphContext["pausedTaskIds"] = paused
		return "risk_action_pause_bots", "", fmt.Sprintf("Paused %d active trading bot(s) (scope=%s)", len(paused), nonEmpty(filterSym, "ALL")), nil

	case "tighten_stops":
		ts, tErr := s.Trade()
		if tErr != nil || ts == nil {
			return "", "", "", errors.New("trade service unavailable for tighten_stops")
		}
		snap, sErr := ts.GetSnapshot(ctx)
		if sErr != nil {
			return "", "", "", sErr
		}
		stopPct := configFloat(cfg, "stopPct", 1.0)
		if stopPct <= 0 || stopPct > 25 {
			stopPct = 1.0
		}
		tightened := 0
		for _, pos := range snap.PaperPositions {
			if (b.Venue != "" && b.Venue != pos.Venue) || pos.Status != "open" || pos.Quantity <= 0 {
				continue
			}
			if filterSym != "" && !strings.EqualFold(pos.Symbol, filterSym) {
				continue
			}
			px := pos.MarkPrice
			if px <= 0 {
				px = pos.EntryPrice
			}
			if px <= 0 {
				continue
			}
			closeSide := trade.SideSell
			stopPx := px * (1 - stopPct/100.0)
			if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, trade.SideSell) {
				closeSide = trade.SideBuy
				stopPx = px * (1 + stopPct/100.0)
			}
			// Always ReduceOnly=true so defensive stop tightening bypasses story/cluster risk caps.
			if _, _, _, rErr := s.RouteOrder(ctx, task, input.RunID, node.ID, trade.OrderRequest{
				Venue:        pos.Venue,
				Symbol:       pos.Symbol,
				Interval:     "15m",
				Strategy:     trade.StrategyStopMarket,
				Side:         closeSide,
				Quantity:     pos.Quantity,
				StopPrice:    stopPx,
				TriggerPrice: stopPx,
				TPSL:         "sl",
				ReduceOnly:   true,
				StoryID:      contextString(graphContext, "storyId"),
				ClusterKey:   contextString(graphContext, "clusterKey"),
				AgentNote:    fmt.Sprintf("News risk_action tighten_stops %.2f%%", stopPct),
			}); rErr == nil {
				tightened++
			}
		}
		if tightened == 0 {
			return "", tasks.RejectNoExposure, tasks.FormatRejection(tasks.RejectNoExposure, fmt.Sprintf("no open positions to tighten stops for %s", nonEmpty(filterSym, "ALL"))), nil
		}
		graphContext["tightenedStopsCount"] = tightened
		return "risk_action_tighten_stops", "", fmt.Sprintf("Tightened reduce-only stops (%.2f%%) on %d position(s)", stopPct, tightened), nil

	default:
		return "", tasks.RejectRuleAudit, "unknown risk action", nil
	case "flatten_symbol":
		ts, tErr := s.Trade()
		if tErr != nil || ts == nil {
			return "", "", "", errors.New("trade service unavailable for flatten_symbol")
		}
		snap, sErr := ts.GetSnapshot(ctx)
		if sErr != nil {
			return "", "", "", sErr
		}
		flattened := make([]string, 0, 4)
		for _, pos := range snap.PaperPositions {
			if (b.Venue != "" && b.Venue != pos.Venue) || pos.Status != "open" || pos.Quantity <= 0 {
				continue
			}
			if filterSym != "" && !strings.EqualFold(pos.Symbol, filterSym) {
				continue
			}
			closeSide := trade.SideSell
			if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, trade.SideSell) {
				closeSide = trade.SideBuy
			}
			// Submit defensive ReduceOnly market order so story/cluster risk caps are explicitly bypassed.
			plan, _, _, rErr := s.RouteOrder(ctx, task, input.RunID, node.ID, trade.OrderRequest{
				Venue:      pos.Venue,
				Symbol:     pos.Symbol,
				Interval:   "15m",
				Strategy:   trade.StrategyMarket,
				Side:       closeSide,
				Quantity:   pos.Quantity,
				ReduceOnly: true,
				StoryID:    contextString(graphContext, "storyId"),
				ClusterKey: contextString(graphContext, "clusterKey"),
				AgentNote:  "News risk_action flatten_symbol (reduce-only)",
			})
			if rErr != nil {
				return "", "", "", rErr
			} else if plan != nil {
				flattened = append(flattened, pos.Symbol)
			}
		}
		if len(flattened) == 0 {
			return "", tasks.RejectNoExposure, tasks.FormatRejection(tasks.RejectNoExposure, fmt.Sprintf("no open exposure to flatten for %s", nonEmpty(filterSym, "ALL"))), nil
		}
		graphContext["flattenedSymbols"] = flattened
		return "risk_action_flatten_symbol", "", fmt.Sprintf("Flattened %d reduce-only position(s): %s", len(flattened), strings.Join(flattened, ", ")), nil
	}
}

func (s Runtime) evalPolymarketOrderNode(ctx context.Context, node tasks.WorkflowNode, cfg map[string]any, task tasks.Task, input tasks.RunInput, graphContext map[string]any) (actionTaken string, rejectCode string, summary string, err error) {
	marketID := nonEmpty(configString(cfg, "marketId"), contextString(graphContext, "predictionMarketId"))
	slug := nonEmpty(configString(cfg, "slug"), contextString(graphContext, "predictionSlug"))
	if marketID == "" && slug == "" {
		return "", tasks.RejectRuleAudit, tasks.FormatRejection(tasks.RejectRuleAudit, "polymarket_order requires marketId or slug"), nil
	}
	outcome := strings.ToUpper(nonEmpty(configString(cfg, "outcome"), "YES"))
	if outcome != "NO" {
		outcome = "YES"
	}
	side := strings.ToLower(nonEmpty(configString(cfg, "side"), "buy"))
	if side != "sell" {
		side = "buy"
	}
	notional := configFloat(cfg, "notionalUsd", 50)
	if notional <= 0 {
		notional = 50
	}
	limitPx := configFloat(cfg, "limitPrice", 0)
	maxSpread := configFloat(cfg, "maxSpreadPct", 8.0)

	// A news node may narrow an approved action, never select its own wallet.
	execMode := strings.ToLower(strings.TrimSpace(configString(cfg, "executionMode")))
	if execMode == "" {
		execMode = "paper"
	}
	walletID := ""
	if execMode == "live" {
		b := task.ExecutionBinding
		walletID = strings.TrimPrefix(strings.TrimSpace(b.WalletHandle), "@evm:")
		nodeWallet := strings.TrimSpace(configString(cfg, "walletId"))
		network := nonEmpty(configString(cfg, "network"), "polygon")
		if task.Tainted || task.ApprovalPolicy != tasks.ApprovalAuto || task.Status != tasks.StatusActive || !strings.HasPrefix(b.WalletHandle, "@evm:") || walletID == "" || nodeWallet != "" && nodeWallet != walletID || b.Venue != "polymarket" || b.Cluster != network {
			return "", tasks.RejectRuleAudit, tasks.FormatRejection(tasks.RejectRuleAudit, "live Polymarket action requires the active approved account and network"), nil
		}
		if err := s.requireGrant(ctx, task); err != nil {
			return "", tasks.RejectRuleAudit, err.Error(), err
		}
	} else if execMode != "paper" {
		return "", tasks.RejectRuleAudit, "unsupported prediction execution mode", nil
	}

	var paperIntent string
	if execMode == "paper" {
		if strings.TrimSpace(task.ID) == "" || strings.TrimSpace(input.RunID) == "" || strings.TrimSpace(node.ID) == "" {
			return "", "", "", errors.New("Paper prediction requires task, run and node identity")
		}
		// The execution engine checks terms separately. Changing an amount
		// must conflict with this intent, not create another order.
		identity := fmt.Sprintf("%q:%q:%q", task.ID, input.RunID, node.ID)
		paperIntent = fmt.Sprintf("workflow_%x", sha256.Sum256([]byte(identity)))
	}
	reqAudit := true
	rec, oErr := s.Predict(ctx, predictions.OrderRequest{
		PaperIntentID:    paperIntent,
		MarketID:         marketID,
		Slug:             slug,
		Question:         contextString(graphContext, "predictionQuestion"),
		Outcome:          outcome,
		Side:             side,
		NotionalUSD:      notional,
		LimitPrice:       limitPx,
		ExecutionMode:    execMode,
		WalletID:         walletID,
		Network:          nonEmpty(configString(cfg, "network"), "polygon"),
		StoryID:          contextString(graphContext, "storyId"),
		ClusterKey:       contextString(graphContext, "clusterKey"),
		TaskID:           task.ID,
		RequireRuleAudit: &reqAudit,
		MaxSpreadPct:     maxSpread,
		AllowSubjective:  configBoolDefault(cfg, "allowSubjective", false),
	})
	if oErr != nil {
		if errors.Is(oErr, predictions.ErrRuleVeto) {
			return "", tasks.RejectRuleAudit, tasks.FormatRejection(tasks.RejectRuleAudit, rec.RuleAudit.Summary), nil
		}
		if errors.Is(oErr, trade.ErrStoryRiskRejected) {
			return "", tasks.RejectStoryRiskCap, tasks.FormatRejection(tasks.RejectStoryRiskCap, oErr.Error()), nil
		}
		return "", "", "", oErr
	}
	graphContext["polymarketOrderId"] = rec.ID
	graphContext["polymarketOrderStatus"] = rec.Status
	graphContext["ruleAuditPassed"] = rec.RuleAudit.Passed
	return "polymarket_order_" + rec.Status, "", fmt.Sprintf("Polymarket %s %s $%.2f @ %.2f (%s: %s)", strings.ToUpper(side), outcome, rec.NotionalUSD, rec.LimitPrice, rec.ExecutionMode, rec.ID), nil
}

func (s Runtime) ReflectNews(ctx context.Context, cfg map[string]any, task tasks.Task, graphContext map[string]any) string {
	storyID := contextString(graphContext, "storyId")
	sym := nonEmpty(configString(cfg, "symbol"), nonEmpty(contextString(graphContext, "symbol"), task.ExecutionBinding.Symbol))
	venue := nonEmpty(configString(cfg, "venue"), nonEmpty(contextString(graphContext, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid")))
	entryPx, hasEntry := contextFloat(graphContext, "lastPrice")
	eval := map[string]any{
		"storyId": storyID,
		"symbol":  sym,
		"venue":   venue,
		"windows": []string{"+15m", "+4h", "+24h"},
	}
	if sym != "" {
		if md, mErr := s.Market(); mErr == nil && md != nil {
			if cs, cErr := md.GetCandles(ctx, venue, sym, "15m", marketdata.TransformOptions{Style: marketdata.StyleStandard}, 4); cErr == nil && len(cs.Candles) > 0 {
				curPx := cs.Candles[len(cs.Candles)-1].Close
				eval["currentPrice"] = curPx
				if hasEntry && entryPx > 0 {
					eval["realizedMoveBps"] = math.Round(((curPx - entryPx) / entryPx) * 10000)
				}
			}
		}
	}
	if yp, ok := contextFloat(graphContext, "yesProb"); ok && yp > 0 {
		eval["entryYesProb"] = yp
		if outcome, hasOut := contextFloat(graphContext, "resolvedOutcome"); hasOut {
			brier := math.Pow(yp-outcome, 2)
			eval["brierScore"] = math.Round(brier*10000) / 10000
		}
	}
	// Schedule real delayed +15m / +4h / +24h forward-return checkpoint in worldintel.
	if storyID != "" && sym != "" {
		px := entryPx
		if px <= 0 {
			if cp, ok := eval["currentPrice"].(float64); ok && cp > 0 {
				px = cp
			}
		}
		if px > 0 {
			if wi, wErr := s.Intel(); wErr == nil && wi != nil {
				dir := 1
				if strings.EqualFold(contextString(graphContext, "sentiment"), "bearish") {
					dir = -1
				}
				yp, _ := contextFloat(graphContext, "yesProb")
				_ = wi.EnqueueOutcomeCheckpoint(ctx, worldintel.OutcomeCheckpointInput{
					StoryID:      storyID,
					SourceID:     contextString(graphContext, "sourceId"),
					Symbol:       sym,
					Venue:        venue,
					Direction:    dir,
					EntryPrice:   px,
					EntryYesProb: yp,
					EntryAt:      s.Now().UTC().Unix(),
				})
				eval["delayedCheckpointScheduled"] = true
			}
		}
	}
	graphContext["newsOutcomeEval"] = eval
	return fmt.Sprintf("News outcome checkpoint logged (story=%s, symbol=%s)", nonEmpty(storyID, "none"), nonEmpty(sym, "ALL"))
}

func recordWorkflowRejectionLog(ctx context.Context, eng *tasks.Engine, taskID, runID string, rej tasks.WorkflowRejection) {
	if eng == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	metaB, _ := json.Marshal(rej)
	_, _ = eng.Store().AppendLog(ctx, tasks.TaskLog{
		TaskID:   taskID,
		RunID:    runID,
		Level:    "warn",
		Stage:    "rejection",
		Message:  rej.Reason,
		MetaJSON: string(metaB),
	})
}

func truncateSummary(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}
