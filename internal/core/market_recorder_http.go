package core

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func isScopedMarketReadPath(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	switch path {
	case "/api/v1/market/points",
		"/api/v1/market/composite",
		"/api/v1/market/heatmap",
		"/api/v1/market/tpo",
		"/api/v1/market/liquidations",
		"/api/v1/market/options/gex",
		"/api/v1/market/recorder/status":
		return true
	default:
		return false
	}
}

func resolveRecorderVenue(rawVenue, network string) (enableCheckVenue string, effectiveVenue string) {
	v := strings.TrimSpace(rawVenue)
	if v == "" {
		return "", ""
	}
	low := strings.ToLower(v)
	if low == marketdata.VenueHyperliquid && strings.EqualFold(strings.TrimSpace(network), "testnet") {
		return marketdata.VenueHyperliquid, marketdata.VenueHyperliquidTestnet
	}
	if low == marketdata.VenueHyperliquidTestnet {
		return marketdata.VenueHyperliquid, marketdata.VenueHyperliquidTestnet
	}
	return v, v
}

func queryOptionalInt64(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	v, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || v < 0 {
		return 0, errors.New("timestamp parameter must be a non-negative integer")
	}
	return v, nil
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
	switch rel {
	case "points":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		rawVenue := strings.TrimSpace(q.Get("venue"))
		checkVenue, venue := resolveRecorderVenue(rawVenue, q.Get("network"))
		if checkVenue != "" && !h.store.isMarketVenueEnabled(checkVenue) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		fromVal, err := queryOptionalInt64(q.Get("from"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		toVal, err := queryOptionalInt64(q.Get("to"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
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
			From:     fromVal,
			To:       toVal,
			Limit:    limit,
			Format:   format,
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeMarketPointsFormatted(w, format, resp)

	case "composite":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		windowSec, err := queryPositiveInt(q.Get("windowSec"), 3600, 86400*7)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		snap, err := svc.GetCrossExchangeComposite(ctx, q.Get("base"), int64(windowSec))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)

	case "heatmap":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		rawVenue := strings.TrimSpace(q.Get("venue"))
		if rawVenue == "" {
			rawVenue = marketdata.VenueHyperliquid
		}
		checkVenue, venue := resolveRecorderVenue(rawVenue, q.Get("network"))
		if !h.store.isMarketVenueEnabled(checkVenue) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		fromSec, err := queryOptionalInt64(q.Get("from"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		toSec, err := queryOptionalInt64(q.Get("to"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 48, 240)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		hm, err := svc.GetOrderbookHeatmap(ctx, venue, q.Get("symbol"), fromSec, toSec, limit)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, hm)

	case "tpo":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		rawVenue := strings.TrimSpace(q.Get("venue"))
		if rawVenue == "" {
			rawVenue = marketdata.VenueHyperliquid
		}
		checkVenue, venue := resolveRecorderVenue(rawVenue, q.Get("network"))
		if !h.store.isMarketVenueEnabled(checkVenue) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 48, 200)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		profile, err := svc.ComputeTPOProfile(ctx, venue, q.Get("symbol"), q.Get("interval"), limit)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, profile)

	case "liquidations":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		fromMs, err := queryOptionalInt64(q.Get("from"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		toMs, err := queryOptionalInt64(q.Get("to"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 100, 500)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		base := marketdata.NormalizeBaseAsset(q.Get("base"))
		_, venue := resolveRecorderVenue(strings.TrimSpace(q.Get("venue")), q.Get("network"))
		liqs, err := svc.GetLiquidations(ctx, base, venue, fromMs, toMs, limit)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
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

	case "options/gex":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !h.store.isMarketVenueEnabled(marketdata.VenueDeribit) {
			writeError(w, http.StatusPreconditionFailed, "Deribit data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		snap, err := svc.GetOptionsGEX(ctx, q.Get("base"), q.Get("expiry"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)

	case "recorder/status":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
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
			writeError(w, http.StatusBadRequest, err.Error())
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
	var args struct {
		Dataset  string `json:"dataset"`
		Venue    string `json:"venue"`
		Symbol   string `json:"symbol"`
		Base     string `json:"base"`
		Interval string `json:"interval"`
		From     int64  `json:"from"`
		To       int64  `json:"to"`
		Limit    int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Dataset) == "" {
		args.Dataset = "candles"
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.QueryMarketPoints(ctx, marketdata.MarketPointsQuery{
		Dataset:  args.Dataset,
		Venue:    args.Venue,
		Symbol:   args.Symbol,
		Base:     args.Base,
		Interval: args.Interval,
		From:     args.From,
		To:       args.To,
		Limit:    args.Limit,
	})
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
	if strings.TrimSpace(args.Venue) == "" {
		args.Venue = marketdata.VenueHyperliquid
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
	if strings.TrimSpace(args.Venue) == "" {
		args.Venue = marketdata.VenueHyperliquid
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

func toolGetOptionsGEX(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Base   string `json:"base"`
		Expiry string `json:"expiry"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Base) == "" {
		args.Base = "BTC"
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.GetOptionsGEX(ctx, args.Base, args.Expiry)
}

func toolGetRecorderStatus(ctx context.Context, s *Store, _ string, _ json.RawMessage) (any, error) {
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.RecorderStatus(ctx)
}
