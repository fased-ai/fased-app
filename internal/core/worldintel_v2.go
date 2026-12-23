package core

import (
	"context"
	"net/http"
	"strings"
	"time"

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
		detail, err := h.store.AI.Probe(ctx, req.AccountRef, req.Provider, req.Model)
		res.LatencyMs = time.Since(start).Milliseconds()
		if err != nil {
			res.Error = providers.SanitizeDiagValue(err.Error(), 200)
		} else {
			res.OK = true
			res.StatusCode = http.StatusOK
			res.SampleCount = 1
			res.Detail = detail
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
