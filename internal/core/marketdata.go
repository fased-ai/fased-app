package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/portfolio"
)

func (s *Store) marketDataService() (*marketdata.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.marketData.load(s, s.openMarketDataService, s.notifyReactiveBus)
}

func (s *Store) openMarketDataService(in serviceInputs) (*marketdata.Service, error) {
	providers := s.feeds.EnabledMarketPluginIDs
	if s.providerFixture && !s.enforceDataPlugins {
		providers = nil
	}
	return marketdata.NewService(marketdata.Config{
		CanWriteHistory: func(estimate uint64) bool {
			free, ok := coreDiskFreeBytes(in.dir)
			return ok && free >= systemDoctorLowDiskBytes && free-systemDoctorLowDiskBytes >= estimate
		},
		DataDir:          in.dir,
		FixtureMode:      in.fixture,
		Now:              in.now,
		HTTPTransport:    s.marketDataTransport,
		EnabledProviders: providers,
		ProviderKeyFunc:  s.feeds.EnabledPluginKey,
		QuotaCheckFunc: func(serviceID, source string) error {
			dec, qErr := s.Quotas.CheckServiceQuotaForSource(context.Background(), serviceID, source)
			if qErr == nil && !dec.Allowed && (dec.FailClosed || strings.Contains(strings.ToLower(dec.Reason), "paused")) {
				return fmt.Errorf("%s API quota exceeded: %s", serviceID, dec.Reason)
			}
			return nil
		},
		QuotaRecordFunc: func(serviceID, source, host string, count int) {
			s.Quotas.RecordServiceUsageWithSourceAndHost(context.Background(), serviceID, source, host, 0, int64(count))
		},
		SolanaMintResolverFunc: func(ctx context.Context, rawSymbol string) (string, bool) {
			eng, tErr := s.solTokens()
			if tErr != nil || eng == nil {
				return "", false
			}
			return eng.ResolveMintBySymbol(ctx, rawSymbol)
		},
		SolanaSupplyFunc: func(ctx context.Context, mint string) (float64, float64, bool) {
			eng, tErr := s.solTokens()
			if tErr != nil || eng == nil {
				return 0, 0, false
			}
			metas := eng.LookupMints(ctx, []string{mint}, nil)
			meta, ok := metas[mint]
			if !ok {
				return 0, 0, false
			}
			supply := meta.CirculatingSupply
			if supply <= 0 {
				supply = meta.TotalSupply
			}
			return supply, meta.MarketCapUSD, supply > 0 || meta.MarketCapUSD > 0
		},
		SolanaPriceFunc: func(ctx context.Context, mint string) (float64, bool) {
			eng, tErr := s.solTokens()
			if tErr != nil || eng == nil {
				return 0, false
			}
			pm := eng.FetchPrices(ctx, []string{mint})
			p, ok := pm[mint]
			return p.USDPrice, ok && p.USDPrice > 0
		},
	})
}

func queryPositiveInt(raw string, def, maxVal int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return def, nil
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v <= 0 || v > maxVal {
		return 0, fmt.Errorf("parameter must be an integer between 1 and %d", maxVal)
	}
	return v, nil
}

func queryOptionalFloat(raw string) (float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || v < 0 {
		return 0, errors.New("numeric parameter must be non-negative")
	}
	return v, nil
}

func (h *HTTPHandler) marketDataAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "marketdata", 600) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.marketDataService()
	if err != nil {
		writeError(w, 500, "market data service unavailable")
		return
	}

	rel := strings.TrimPrefix(r.URL.Path, "/api/v1/market/")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, 400, "invalid market query")
		return
	}
	reqTimeout := 15 * time.Second
	if rel == "backfill" || rel == "storage/repair-gaps" || rel == "storage/scan-gaps" || rel == "storage/export" {
		reqTimeout = 110 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), reqTimeout)
	defer cancel()

	optionalPost := func(dst any, limit int64) bool {
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.v2Mutation(w, r, token, false) {
			return false
		}
		return r.Body == nil || r.ContentLength == 0 || httpapi.DecodeStrictJSON(w, r, limit, dst)
	}
	respond := func(value any, err error) {
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, value)
	}

	switch {
	case rel == "core-feeds/start", rel == "feeds/bootstrap":
		var req struct {
			Scope      string `json:"scope,omitempty"`
			ForceReset bool   `json:"forceReset,omitempty"`
		}
		if !optionalPost(&req, 8*1024) {
			return
		}
		res, eErr := h.store.feeds.BootstrapMarketFeeds(req.Scope, req.ForceReset)
		if eErr != nil {
			writeError(w, 500, eErr.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "telemetry":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		telem := svc.GetVenueTelemetry()
		writeJSON(w, 200, map[string]any{"venues": telem, "count": len(telem)})

	case rel == "storage/inventory":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		respond(svc.StorageInventory(ctx, q.Get("venue")))

	case rel == "storage/scan-gaps":
		var req marketdata.GapScanRequest
		if !optionalPost(&req, 16*1024) {
			return
		}
		respond(svc.ScanStorageGaps(ctx, req))

	case rel == "storage/repair-gaps":
		var req marketdata.GapRepairRequest
		if !optionalPost(&req, 16*1024) {
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(120 * time.Second))
		respond(svc.RepairStorageGaps(ctx, req))

	case rel == "storage/export":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		export, err := svc.PrepareHistoryExport(q)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(120 * time.Second))
		switch export.Format {
		case "zip":
			w.Header().Set("Content-Type", "application/zip")
		case "json":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
		case "csv":
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		}
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", export.Filename))
		w.Header().Set("Cache-Control", "no-store")
		if err := export.Write(ctx, w); err != nil {
			// Never append a JSON error or complete a truncated download.
			panic(http.ErrAbortHandler)
		}

	case rel == "storage/series":
		if !httpapi.RequireMethod(w, r, http.MethodDelete) {
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		deleted, dErr := svc.DeleteStoredSeries(ctx, q.Get("venue"), q.Get("symbol"), q.Get("interval"))
		if dErr != nil {
			writeError(w, 400, dErr.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "barsDeleted": deleted})

	case rel == "sync/status":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, 200, svc.GetSyncStatus())

	case rel == "sync/trigger":
		var req marketdata.SyncTriggerRequest
		if !optionalPost(&req, 32*1024) {
			return
		}
		status, queued, sErr := svc.TriggerSync(ctx, req)
		if sErr != nil {
			writeError(w, 400, sErr.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"status": status, "queued": queued})

	case rel == "icon":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		sym := strings.TrimSpace(q.Get("symbol"))
		if sym == "" || len(sym) > 64 {
			writeError(w, 400, "invalid symbol")
			return
		}
		w.Header().Set("Cache-Control", "private, max-age=3600")
		writeJSON(w, 200, map[string]any{
			"symbol":  sym,
			"dataUri": svc.GetMarketIcon(ctx, sym),
		})

	case rel == "icons":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		rawSyms := strings.TrimSpace(q.Get("symbols"))
		var symbols []string
		if rawSyms != "" {
			for _, part := range strings.Split(rawSyms, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					symbols = append(symbols, trimmed)
				}
			}
		}
		w.Header().Set("Cache-Control", "private, max-age=3600")
		writeJSON(w, 200, map[string]any{
			"icons": svc.GetMarketIconsBatch(ctx, symbols),
		})

	case rel == "candles", rel == "footprint", rel == "orderbook", rel == "trades":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		data, err := svc.ChartRead(ctx, rel, q)
		writeMarketRead(w, data, err)

	case rel == "mids", rel == "instruments", rel == "macro", rel == "sec", rel == "cohorts", strings.HasPrefix(rel, "intel/"):
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		snap, err := svc.ProviderSnapshot(ctx, rel, q)
		if err == nil && snap == nil {
			writeError(w, 404, "unknown market operation")
			return
		}
		writeMarketRead(w, snap, err)

	case rel == "dex/pools":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		pools, pErr := svc.ListMultiChainDEXPools(ctx, q.Get("chain"), q.Get("q"))
		if pErr != nil {
			writeMarketError(w, pErr)
			return
		}
		writeJSON(w, 200, map[string]any{"pools": pools, "count": len(pools)})

	case rel == "watchlists":
		if r.Method == http.MethodGet {
			items, err := svc.ListWatchlists(ctx)
			if err != nil {
				writeError(w, 500, "watchlists unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"watchlists": items, "count": len(items)})
			return
		}
		var wl marketdata.Watchlist
		if !httpapi.RequireMethod(w, r, http.MethodPut) || !h.decodeMutation(w, r, token, true, 16*1024, &wl) {
			return
		}
		respond(svc.SaveWatchlist(ctx, wl))

	case rel == "drawings":
		if r.Method == http.MethodGet {
			items, err := svc.ListDrawings(ctx, q.Get("venue"), q.Get("symbol"), q.Get("interval"))
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"drawings": items, "count": len(items)})
			return
		}
		var drawing marketdata.ChartDrawing
		if !httpapi.RequireMethod(w, r, http.MethodPut) || !h.decodeMutation(w, r, token, true, 16*1024, &drawing) {
			return
		}
		respond(svc.SaveDrawing(ctx, drawing))

	case strings.HasPrefix(rel, "watchlists/"), strings.HasPrefix(rel, "drawings/"):
		if !httpapi.RequireMethod(w, r, http.MethodDelete) || !h.v2Mutation(w, r, token, false) {
			return
		}
		group, id, _ := strings.Cut(rel, "/")
		var deleted bool
		if group == "watchlists" {
			deleted, err = svc.DeleteWatchlist(ctx, id)
		} else {
			deleted, err = svc.DeleteDrawing(ctx, id)
			id = strings.TrimSpace(id)
		}
		if err == nil && !deleted {
			writeError(w, 404, strings.TrimSuffix(group, "s")+" not found")
			return
		}
		respond(map[string]any{"deleted": true, "id": id}, err)

	case rel == "custom-feeds" && r.Method == http.MethodGet:
		items, err := svc.ListCustomFeeds(ctx)
		if err != nil {
			writeError(w, 500, "custom feeds unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"feeds": items, "count": len(items)})

	case rel == "custom-feeds", strings.HasPrefix(rel, "custom-feeds/"):
		if !httpapi.RequireMethod(w, r, http.MethodDelete) || !h.v2Mutation(w, r, token, false) {
			return
		}
		venue, symbol, interval := q.Get("venue"), q.Get("symbol"), q.Get("interval")
		if id, ok := strings.CutPrefix(rel, "custom-feeds/"); ok {
			parts := strings.Split(id, "::")
			if len(parts) != 3 {
				writeError(w, 400, "custom feed id must be venue::symbol::interval")
				return
			}
			venue, symbol, interval = parts[0], parts[1], parts[2]
		}
		err := svc.DeleteCustomFeed(ctx, venue, symbol, interval)
		if errors.Is(err, marketdata.ErrCustomFeedNotFound) {
			writeError(w, 404, err.Error())
			return
		}
		respond(map[string]any{"deleted": true}, err)

	case rel == "ingest":
		var req marketdata.IngestCandlesRequest
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.decodeMutation(w, r, token, true, 512*1024, &req) {
			return
		}
		respond(svc.IngestCustomCandles(ctx, req))

	case rel == "backfill":
		var req marketdata.BackfillRequest
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.decodeMutation(w, r, token, true, 64*1024, &req) {
			return
		}
		respond(svc.BackfillCandles(ctx, req))

	case rel == "solana/pools":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		mintQuery := strings.TrimSpace(q.Get("mint"))
		if mintQuery == "" {
			writeError(w, 400, "mint query parameter required")
			return
		}
		fresh := strings.EqualFold(strings.TrimSpace(q.Get("fresh")), "true") || strings.TrimSpace(q.Get("fresh")) == "1"
		pools, pErr := svc.ListSolanaPoolsWithOptions(ctx, mintQuery, fresh)
		if pErr != nil {
			writeMarketError(w, pErr)
			return
		}
		writeJSON(w, 200, map[string]any{"pools": pools, "count": len(pools)})

	case rel == "solana/markers":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		limit, lErr := queryPositiveInt(q.Get("limit"), 200, 500)
		if lErr != nil {
			writeError(w, 400, lErr.Error())
			return
		}
		respond(h.store.portfolioSource().SwapMarkers(ctx, q.Get("walletId"), q.Get("mint"), limit))

	case rel == "stream":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		h.marketDataStreamSSE(w, r, token, svc, q)

	default:
		h.marketRecorderAPI(w, r, token, svc, rel, q, ctx)
	}
}

func writeMarketRead(w http.ResponseWriter, value any, err error) {
	if err != nil {
		writeMarketError(w, err)
		return
	}
	writeJSON(w, 200, value)
}

func (h *HTTPHandler) marketDataStreamSSE(w http.ResponseWriter, r *http.Request, token string, svc *marketdata.Service, q url.Values) {
	streamCtx, releaseStream, ok := h.acquireSSEStream(w, r, token)
	if !ok {
		return
	}
	defer releaseStream()

	stream, initial, err := svc.OpenChartQuery(streamCtx, q)
	if err != nil {
		writeMarketError(w, err)
		return
	}
	defer stream.Close()
	first := stream.First

	name, payload := "snapshot", any(initial)
	if initial == nil {
		name, payload = "ready", map[string]any{"status": "connected", "venue": first.Venue, "symbol": first.Symbol}
	}
	serveModuleSSE(streamCtx, w, stream.Events, 15*time.Second, name, payload, func(evt marketdata.Event, send func(string, any) bool) bool {
		return stream.Dispatch(evt, func(e marketdata.Event) bool { return send(nonEmpty(e.Type, "update"), e) })
	})
}

func writeMarketError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, marketdata.ErrDisabled) {
		status = http.StatusPreconditionFailed
	}
	writeError(w, status, err.Error())
}

// Preserve strict per-tool argument shapes. Resolve the current workspace
// only after decoding, then leave market selection to Market Data.
func marketTool[Q, R any](read func(*marketdata.Service, context.Context, Q) (R, error)) func(context.Context, *Store, string, json.RawMessage) (any, error) {
	return func(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
		var q Q
		if err := decodeToolArgs(raw, &q); err != nil {
			return nil, err
		}
		svc, err := s.marketDataService()
		if err != nil {
			return nil, err
		}
		return read(svc, ctx, q)
	}
}

var (
	toolGetMarketCandles          = marketTool((*marketdata.Service).ReadCandle)
	toolGetOrderBook              = marketTool((*marketdata.Service).ReadBook)
	toolGetFootprint              = marketTool((*marketdata.Service).ReadFootprint)
	toolGetMacroOrSEC             = marketTool((*marketdata.Service).ReadReference)
	toolGetCrossExchangeComposite = marketTool((*marketdata.Service).ReadComposite)
	toolGetOrderbookHeatmap       = marketTool((*marketdata.Service).ReadHeatmap)
	toolGetTPOProfile             = marketTool((*marketdata.Service).ReadTPO)
	toolGetMarketPoints           = marketTool((*marketdata.Service).QueryMarketPoints)
)

func (s *Store) portfolioSource() *portfolio.Source {
	return &portfolio.Source{Custody: s.custodyBackend, Tokens: s.solTokens, Watch: s.funds.WatchSnapshot, Now: s.now, Fixture: s.providerFixture, FixturePnL: s.providerFixture && s.marketDataTransport == nil}
}
