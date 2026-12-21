package core

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func (h *HTTPHandler) worldIntelMatchMarketsAPI(ctx context.Context, w http.ResponseWriter, r *http.Request, svc *worldintel.Service) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	q := r.URL.Query()
	limit, err := queryPositiveInt(q.Get("limit"), 2, 6)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}

	title := strings.TrimSpace(q.Get("title"))
	summary := strings.TrimSpace(q.Get("summary"))
	category := strings.TrimSpace(q.Get("category"))
	var tickers []string
	if rawTickers := strings.TrimSpace(q.Get("tickers")); rawTickers != "" {
		for _, part := range strings.Split(rawTickers, ",") {
			if tk := worldintel.NormalizeTicker(part); tk != "" {
				tickers = append(tickers, tk)
			}
		}
	}

	var search worldintel.MarketSearch
	if !h.store.providerFixture && (q.Get("live") == "1" || strings.EqualFold(q.Get("live"), "true")) {
		search = h.store.predictionExecution().SearchPolymarketMarkets
	}
	result, err := svc.RelatedMarkets(ctx, strings.TrimSpace(q.Get("storyId")), title, summary, category, tickers, limit, search)
	if err != nil {
		writeError(w, 500, "prediction catalog unavailable")
		return
	}
	writeJSON(w, 200, result)
}

func (h *HTTPHandler) worldIntelConnectorTestAPI(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, svc *worldintel.Service) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.v2Mutation(w, r, token, false) {
		return
	}
	var req worldintel.ConnectorProbeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target == "" {
		writeError(w, 400, "target is required")
		return
	}

	if target == "ai_provider" {
		start := time.Now()
		res := worldintel.ConnectorProbeResult{Target: "ai_provider"}
		explicitRef := strings.TrimSpace(req.AccountRef)
		if explicitRef == "" {
			explicitRef = strings.TrimSpace(req.Provider)
		}
		resolved, rErr := providers.Resolve(ctx, h.store.AI, explicitRef, "", strings.TrimSpace(req.Model), "", "")
		if rErr != nil {
			res.LatencyMs = time.Since(start).Milliseconds()
			res.Error = providers.SanitizeDiagValue(rErr.Error(), 200)
			writeJSON(w, 200, res)
			return
		}
		if resolved.Fixture && h.store.agentV2TransportOverride == nil {
			res.OK = true
			res.StatusCode = 200
			res.SampleCount = 1
			res.Detail = fmt.Sprintf("%s · %s ready (fixture)", resolved.Provider, resolved.Model)
			res.LatencyMs = time.Since(start).Milliseconds()
			writeJSON(w, 200, res)
			return
		}
		pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		turn, pErr := providers.Stream(pingCtx, h.store.AI, resolved, agents.Prompt{
			Instructions: "Reply with OK.",
			Messages: []AgentV2Message{
				{Role: "user", Content: "ping"},
			},
		}, agents.Callbacks{})
		cancel()
		res.LatencyMs = time.Since(start).Milliseconds()
		if pErr != nil {
			res.Error = providers.SanitizeDiagValue(pErr.Error(), 200)
			writeJSON(w, 200, res)
			return
		}
		costTag := "cloud"
		if resolved.Provider == "local" || resolved.AuthMethod == "local" {
			costTag = "$0 local"
		}
		res.OK = true
		res.StatusCode = 200
		res.SampleCount = 1
		if strings.TrimSpace(turn.Text) != "" {
			res.Detail = fmt.Sprintf("%s · %s ready (%s)", resolved.Provider, resolved.Model, costTag)
		} else {
			res.Detail = fmt.Sprintf("%s · %s reachable (%s)", resolved.Provider, resolved.Model, costTag)
		}
		writeJSON(w, 200, res)
		return
	}

	if target == "x_list" || target == "alpaca" {
		writeError(w, 404, "unsupported connector")
		return
	}
	probe := svc.ProbeConnector(ctx, req)
	writeJSON(w, 200, probe)
}
