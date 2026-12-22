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
	venue := marketdata.EffectiveVenue(q.Get("venue"), q.Get("network"))
	var from, to int64
	if isMarketRecorderRead(r.URL.Path) {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		if q.Has("to") && (rel == "composite" || rel == "tpo") {
			writeError(w, 400, "live overlay does not support a replay cutoff")
			return
		}
		if rel == "points" || rel == "heatmap" || rel == "liquidations" {
			var err error
			from, to, err = marketdata.ParseHistoryWindow(q)
			if err != nil {
				writeMarketError(w, err)
				return
			}
		}
	}
	switch rel {
	case "points":
		limit, err := queryPositiveInt(q.Get("limit"), 200, 2000)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		format := strings.ToLower(strings.TrimSpace(q.Get("format")))
		if format == "" {
			format = "json"
		}
		if format != "json" && format != "ndjson" && format != "csv" {
			writeError(w, http.StatusBadRequest, "format must be json, ndjson, or csv")
			return
		}
		resp, err := svc.QueryMarketPoints(ctx, marketdata.MarketPointsQuery{
			Dataset:  strings.TrimSpace(q.Get("dataset")),
			Venue:    venue,
			Symbol:   strings.TrimSpace(q.Get("symbol")),
			Base:     strings.TrimSpace(q.Get("base")),
			Interval: strings.TrimSpace(q.Get("interval")),
			From:     from,
			To:       to,
			Limit:    limit,
			Format:   format,
		})
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeMarketPointsFormatted(w, format, resp)

	case "composite":
		windowSec, err := queryPositiveInt(q.Get("windowSec"), 3600, 86400*7)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		snap, err := svc.GetCrossExchangeComposite(ctx, q.Get("base"), int64(windowSec))
		writeMarketRead(w, snap, err)

	case "heatmap":
		limit, err := queryPositiveInt(q.Get("limit"), 48, 240)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		hm, err := svc.GetOrderbookHeatmap(ctx, venue, q.Get("symbol"), from, to, limit)
		writeMarketRead(w, hm, err)

	case "tpo":
		limit, err := queryPositiveInt(q.Get("limit"), 48, 200)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		profile, err := svc.ComputeTPOProfile(ctx, venue, q.Get("symbol"), q.Get("interval"), limit)
		writeMarketRead(w, profile, err)

	case "liquidations":
		limit, err := queryPositiveInt(q.Get("limit"), 100, 500)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		base := marketdata.NormalizeBaseAsset(q.Get("base"))
		liqs, err := svc.QueryLiquidations(ctx, base, venue, from, to, limit)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		if liqs == nil {
			liqs = []marketdata.LiquidationEvent{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"base":         base,
			"venue":        venue,
			"liquidations": liqs,
			"count":        len(liqs),
		})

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
			if err := enc.Encode(pt); err != nil {
				return
			}
		}
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=\"fased-%s.csv\"", resp.Dataset))
		w.WriteHeader(http.StatusOK)
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"time", "dataset", "venue", "symbol", "price", "value", "secondary", "side"})
		for _, pt := range resp.Points {
			_ = cw.Write([]string{
				strconv.FormatInt(pt.Time, 10),
				pt.Dataset,
				pt.Venue,
				pt.Symbol,
				strconv.FormatFloat(pt.Price, 'f', -1, 64),
				strconv.FormatFloat(pt.Value, 'f', -1, 64),
				strconv.FormatFloat(pt.Secondary, 'f', -1, 64),
				pt.Side,
			})
		}
		cw.Flush()
	default:
		writeJSON(w, http.StatusOK, resp)
	}
}

func toolGetMarketPoints(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args marketdata.MarketPointsQuery
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.QueryMarketPoints(ctx, args)
}

func toolGetCrossExchangeComposite(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Base      string `json:"base"`
		WindowSec int64  `json:"windowSec"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Base) == "" {
		args.Base = "BTC"
	}
	if args.WindowSec <= 0 {
		args.WindowSec = 3600
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.GetCrossExchangeComposite(ctx, args.Base, args.WindowSec)
}

func toolGetOrderbookHeatmap(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Venue  string `json:"venue"`
		Symbol string `json:"symbol"`
		From   int64  `json:"from"`
		To     int64  `json:"to"`
		Limit  int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Symbol) == "" {
		args.Symbol = "BTC"
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.GetOrderbookHeatmap(ctx, args.Venue, args.Symbol, args.From, args.To, args.Limit)
}

func toolGetTPOProfile(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Venue    string `json:"venue"`
		Symbol   string `json:"symbol"`
		Interval string `json:"interval"`
		Limit    int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Symbol) == "" {
		args.Symbol = "BTC"
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.ComputeTPOProfile(ctx, args.Venue, args.Symbol, args.Interval, args.Limit)
}

func toolGetRecorderStatus(ctx context.Context, s *Store, _ string, _ json.RawMessage) (any, error) {
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.RecorderStatus(ctx)
}
