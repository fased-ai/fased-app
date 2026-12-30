package core

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func isScopedMarketReadPath(method, path string) bool {
	return method == http.MethodGet && isMarketRecorderRead(path)
}

func isMarketRecorderRead(path string) bool {
	switch path {
	case "/api/v1/market/points",
		"/api/v1/market/composite",
		"/api/v1/market/heatmap",
		"/api/v1/market/tpo",
		"/api/v1/market/liquidations",
		"/api/v1/market/recorder/status":
		return true
	default:
		return false
	}
}

func (h *HTTPHandler) marketRecorderAPI(
	w http.ResponseWriter,
	r *http.Request,
	token string,
	svc *marketdata.Service,
	rel string,
	q url.Values,
	ctx context.Context,
) {
	if isMarketRecorderRead(r.URL.Path) && r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	switch rel {
	case "points", "heatmap", "liquidations", "tpo", "composite":
		format := strings.ToLower(strings.TrimSpace(q.Get("format")))
		if rel == "points" && format != "" && format != "json" && format != "ndjson" && format != "csv" {
			writeError(w, 400, "format must be json, ndjson, or csv")
			return
		}
		result, err := svc.OverlayRead(ctx, rel, q)
		if resp, ok := result.(marketdata.MarketPointsResponse); err == nil && ok {
			writeMarketPointsFormatted(w, format, resp)
			return
		}
		writeMarketRead(w, result, err)
	case "recorder/status":
		st, err := svc.RecorderStatus(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "recorder status unavailable")
			return
		}
		writeJSON(w, http.StatusOK, st)

	case "recorder/config":
		if r.Method != http.MethodPut {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if token == mcpScopedSessionSentinel || !h.v2Mutation(w, r, token, true) {
			if token == mcpScopedSessionSentinel {
				writeError(w, http.StatusForbidden, "owner session required to modify recorder configuration")
			}
			return
		}
		var cfg marketdata.RecorderConfig
		if !decodeJSON(w, r, &cfg) {
			return
		}
		st, err := svc.UpdateRecorderConfig(ctx, cfg)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)

	case "recorder/prune":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if token == mcpScopedSessionSentinel || !h.v2Mutation(w, r, token, false) {
			if token == mcpScopedSessionSentinel {
				writeError(w, http.StatusForbidden, "owner session required to prune recorder partitions")
			}
			return
		}
		removed, st, err := svc.PruneRecorder(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"removed": removed,
			"status":  st,
		})

	default:
		writeError(w, http.StatusNotFound, "unknown market operation")
	}
}

func writeMarketPointsFormatted(w http.ResponseWriter, format string, resp marketdata.MarketPointsResponse) {
	switch format {
	case "ndjson":
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		for _, pt := range resp.Points {
			if err := enc.Encode(struct {
				marketdata.MarketPoint
				Source  string `json:"source"`
				Quality string `json:"quality"`
				Fixture bool   `json:"fixture"`
			}{pt, resp.Source, resp.Quality, resp.Fixture}); err != nil {
				return
			}
		}
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=\"fased-%s.csv\"", resp.Dataset))
		w.WriteHeader(http.StatusOK)
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"time", "dataset", "venue", "symbol", "price", "value", "secondary", "side", "source", "quality", "fixture", "meta"})
		for _, pt := range resp.Points {
			meta, _ := json.Marshal(pt.Meta)
			_ = cw.Write([]string{
				strconv.FormatInt(pt.Time, 10),
				pt.Dataset,
				pt.Venue,
				pt.Symbol,
				strconv.FormatFloat(pt.Price, 'f', -1, 64),
				strconv.FormatFloat(pt.Value, 'f', -1, 64),
				strconv.FormatFloat(pt.Secondary, 'f', -1, 64),
				pt.Side, resp.Source, resp.Quality, strconv.FormatBool(resp.Fixture), string(meta),
			})
		}
		cw.Flush()
	default:
		writeJSON(w, http.StatusOK, resp)
	}
}

func toolGetRecorderStatus(ctx context.Context, s *Store, _ string, _ json.RawMessage) (any, error) {
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.RecorderStatus(ctx)
}
