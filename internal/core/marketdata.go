package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/portfolio"
)

func (s *Store) loadedMarketDataService() *marketdata.Service {
	if s == nil {
		return nil
	}

	return s.marketData.current.Load()
}

func (s *Store) marketDataService() (*marketdata.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.marketData.load(s, s.openMarketDataService, s.notifyReactiveBus)
}

func (s *Store) openMarketDataService(in serviceInputs) (*marketdata.Service, error) {
	providers := s.enabledMarketPluginIDs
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
		ProviderKeyFunc:  s.enabledPluginKey,
		QuotaCheckFunc: func(serviceID, source string) error {
			dec, qErr := s.CheckServiceQuotaForSource(context.Background(), serviceID, source)
			if qErr == nil && !dec.Allowed && (dec.FailClosed || strings.Contains(strings.ToLower(dec.Reason), "paused")) {
				return fmt.Errorf("%s API quota exceeded: %s", serviceID, dec.Reason)
			}
			return nil
		},
		QuotaRecordFunc: func(serviceID, source, host string, count int) {
			s.RecordServiceUsageWithSourceAndHost(context.Background(), serviceID, source, host, 0, int64(count))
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
	q := r.URL.Query()
	reqTimeout := 15 * time.Second
	if rel == "backfill" || rel == "storage/repair-gaps" || rel == "storage/scan-gaps" || rel == "storage/export" {
		reqTimeout = 110 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), reqTimeout)
	defer cancel()

	switch {
	case rel == "core-feeds/start", rel == "feeds/bootstrap":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req struct {
			Scope      string `json:"scope,omitempty"`
			ForceReset bool   `json:"forceReset,omitempty"`
		}
		if r.Body != nil && r.ContentLength != 0 {
			_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req)
		}
		res, eErr := h.store.BootstrapMarketFeeds(req.Scope, req.ForceReset)
		if eErr != nil {
			writeError(w, 500, eErr.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "telemetry":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		telem := svc.GetVenueTelemetry()
		writeJSON(w, 200, map[string]any{"venues": telem, "count": len(telem)})

	case rel == "storage/inventory":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		inv, iErr := svc.StorageInventory(ctx, q.Get("venue"))
		if iErr != nil {
			writeError(w, 400, iErr.Error())
			return
		}
		writeJSON(w, 200, inv)

	case rel == "storage/scan-gaps":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req marketdata.GapScanRequest
		if r.Body != nil && r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return
			}
		}
		res, sErr := svc.ScanStorageGaps(ctx, req)
		if sErr != nil {
			writeError(w, 400, sErr.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "storage/repair-gaps":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req marketdata.GapRepairRequest
		if r.Body != nil && r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return
			}
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(120 * time.Second))
		res, rErr := svc.RepairStorageGaps(ctx, req)
		if rErr != nil {
			writeError(w, 400, rErr.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "storage/export":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueParam := strings.TrimSpace(q.Get("venue"))
		if venueParam == "" {
			writeError(w, 400, "venue query parameter required")
			return
		}
		formatParam := strings.ToLower(strings.TrimSpace(q.Get("format")))
		if formatParam == "" {
			if strings.TrimSpace(q.Get("symbol")) == "" {
				formatParam = "zip"
			} else {
				formatParam = "csv"
			}
		}
		var fromSec, toSec int64
		if raw := strings.TrimSpace(q.Get("from")); raw != "" {
			if v, pErr := strconv.ParseInt(raw, 10, 64); pErr == nil && v >= 0 {
				fromSec = v
			}
		}
		if raw := strings.TrimSpace(q.Get("to")); raw != "" {
			if v, pErr := strconv.ParseInt(raw, 10, 64); pErr == nil && v >= 0 {
				toSec = v
			}
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(120 * time.Second))
		safeVenue := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				return r
			}
			return '_'
		}, venueParam)
		switch formatParam {
		case "zip":
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="fased-%s-history.zip"`, safeVenue))
			w.Header().Set("Cache-Control", "no-store")
			if _, eErr := svc.ExportVenueZip(ctx, w, venueParam, q.Get("interval"), fromSec, toSec); eErr != nil {
				return
			}
		case "json":
			symParam := strings.TrimSpace(q.Get("symbol"))
			ivParam := nonEmpty(q.Get("interval"), "1h")
			if symParam == "" {
				writeError(w, 400, "symbol query parameter required for json export (use format=zip for whole venue)")
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="fased-%s-%s-%s.json"`, safeVenue, sanitizeExportFilenamePart(symParam), sanitizeExportFilenamePart(ivParam)))
			w.Header().Set("Cache-Control", "no-store")
			_, _ = svc.ExportCandlesJSON(ctx, w, venueParam, symParam, ivParam, fromSec, toSec)
		case "csv":
			symParam := strings.TrimSpace(q.Get("symbol"))
			ivParam := nonEmpty(q.Get("interval"), "1h")
			if symParam == "" {
				writeError(w, 400, "symbol query parameter required for csv export (use format=zip for whole venue)")
				return
			}
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="fased-%s-%s-%s.csv"`, safeVenue, sanitizeExportFilenamePart(symParam), sanitizeExportFilenamePart(ivParam)))
			w.Header().Set("Cache-Control", "no-store")
			_, _ = svc.ExportCandlesCSV(ctx, w, venueParam, symParam, ivParam, fromSec, toSec)
		default:
			writeError(w, 400, "format must be csv, json, or zip")
		}

	case rel == "storage/series":
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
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
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, svc.GetSyncStatus())

	case rel == "sync/trigger":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req marketdata.SyncTriggerRequest
		if r.Body != nil && r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
				return
			}
		}
		status, queued, sErr := svc.TriggerSync(ctx, req)
		if sErr != nil {
			writeError(w, 400, sErr.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"status": status, "queued": queued})

	case rel == "instruments":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueFilter := marketdata.EffectiveVenue(q.Get("venue"), q.Get("network"))
		items, err := svc.ListInstruments(ctx, venueFilter)
		if errors.Is(err, marketdata.ErrDisabled) {
			writeJSON(w, 200, map[string]any{"instruments": []marketdata.Instrument{}, "count": 0, "disabled": true})
			return
		}
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"instruments": items, "count": len(items)})

	case rel == "mids":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueParam := marketdata.EffectiveVenue(nonEmpty(q.Get("venue"), marketdata.VenueHyperliquid), q.Get("network"))
		snap, mErr := svc.GetAllMids(ctx, venueParam)
		if errors.Is(mErr, marketdata.ErrDisabled) {
			writeJSON(w, 200, marketdata.AllMidsPayload{Venue: venueParam, Full: true, Mids: map[string]float64{}, Timestamp: h.store.now().UTC().UnixMilli()})
			return
		}
		if mErr != nil {
			writeError(w, 400, mErr.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "icon":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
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
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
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

	case rel == "candles":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueParam := marketdata.EffectiveVenue(q.Get("venue"), q.Get("network"))
		query, err := marketdata.ParseHistoryQuery(venueParam, q)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		series, err := svc.GetCandlesWithOptions(ctx, query)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeJSON(w, 200, series)

	case rel == "orderbook":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueParam := marketdata.EffectiveVenue(q.Get("venue"), q.Get("network"))
		limit, err := queryPositiveInt(q.Get("limit"), 20, 100)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		book, err := svc.GetOrderBook(ctx, venueParam, q.Get("symbol"), limit)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeJSON(w, 200, book)

	case rel == "trades":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueParam := marketdata.EffectiveVenue(q.Get("venue"), q.Get("network"))
		limit, err := queryPositiveInt(q.Get("limit"), 60, 200)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		trades, err := svc.GetTradesWithPool(ctx, venueParam, q.Get("symbol"), q.Get("pool"), limit)
		if err != nil {
			if marketdata.SolanaRateLimited(venueParam, err) {
				writeJSON(w, 200, map[string]any{
					"venue":       marketdata.VenueSolana,
					"symbol":      strings.TrimSpace(q.Get("symbol")),
					"trades":      []marketdata.TradeTick{},
					"count":       0,
					"rateLimited": true,
				})
				return
			}
			writeMarketError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{
			"venue":  strings.ToLower(strings.TrimSpace(venueParam)),
			"symbol": strings.TrimSpace(q.Get("symbol")),
			"trades": trades,
			"count":  len(trades),
		})

	case rel == "footprint":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueParam := marketdata.EffectiveVenue(q.Get("venue"), q.Get("network"))
		limit, err := queryPositiveInt(q.Get("limit"), 48, 200)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		stepSize, err := queryOptionalFloat(q.Get("stepSize"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		tickMult := 1
		if rawMult := strings.TrimSpace(q.Get("tickMult")); rawMult != "" {
			if m, mErr := queryPositiveInt(rawMult, 1, 10); mErr != nil {
				writeError(w, 400, mErr.Error())
				return
			} else {
				tickMult = m
			}
		}
		fp, err := svc.GetFootprintWithTickMult(ctx, venueParam, q.Get("symbol"), q.Get("interval"), stepSize, tickMult, limit)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeJSON(w, 200, fp)

	case rel == "macro":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 120, 500)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		pts, err := svc.GetMacroSeries(ctx, q.Get("seriesId"), limit)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"seriesId": strings.ToUpper(strings.TrimSpace(q.Get("seriesId"))), "points": pts, "count": len(pts)})

	case rel == "sec":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 20, 100)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		filings, err := svc.GetSECFilings(ctx, q.Get("cik"), limit)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"cik": strings.TrimSpace(q.Get("cik")), "filings": filings, "count": len(filings)})

	case rel == "cohorts":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetCohorts(ctx, q.Get("window"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/hyperliquid":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetHyperliquidIntel(ctx, q.Get("window"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/defillama":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetDeFiLlamaIntel(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/calendar":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		days, err := queryPositiveInt(q.Get("days"), 14, 30)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		snap, err := svc.GetEconomicCalendar(ctx, days)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/perps-matrix":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 25, 50)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		snap, err := svc.GetPerpsMatrix(ctx, limit)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/screener":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetScreenerHeatmap(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/liqmap":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetEstimatedLiqMap(ctx, q.Get("venue"), q.Get("symbol"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/seasonality":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetSeasonality(ctx, q.Get("venue"), q.Get("symbol"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/cot":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetCFTCCOT(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/treasury-yields":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		days, dErr := queryPositiveInt(q.Get("days"), 30, 90)
		if dErr != nil {
			writeError(w, 400, dErr.Error())
			return
		}
		snap, err := svc.GetTreasuryYieldCurve(ctx, days)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/etf-flows":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetSpotETFFlows(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "intel/btc-onchain":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetBTCOnchainStats(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, snap)

	case rel == "dex/pools":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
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
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var wl marketdata.Watchlist
		if !decodeJSON(w, r, &wl) {
			return
		}
		saved, err := svc.SaveWatchlist(ctx, wl)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, saved)

	case strings.HasPrefix(rel, "watchlists/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "watchlists/")
		deleted, err := svc.DeleteWatchlist(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "watchlist not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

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
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var drawing marketdata.ChartDrawing
		if !decodeJSON(w, r, &drawing) {
			return
		}
		saved, err := svc.SaveDrawing(ctx, drawing)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, saved)

	case strings.HasPrefix(rel, "drawings/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "drawings/")
		deleted, err := svc.DeleteDrawing(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "drawing not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": strings.TrimSpace(id)})

	case rel == "custom-feeds":
		switch r.Method {
		case http.MethodGet:
			items, err := svc.ListCustomFeeds(ctx)
			if err != nil {
				writeError(w, 500, "custom feeds unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"feeds": items, "count": len(items)})
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			q := r.URL.Query()
			if dErr := svc.DeleteCustomFeed(ctx, q.Get("venue"), q.Get("symbol"), q.Get("interval")); dErr != nil {
				status := 400
				if strings.Contains(dErr.Error(), "not found") {
					status = 404
				}
				writeError(w, status, dErr.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true})
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "custom-feeds/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		rawID := strings.TrimPrefix(rel, "custom-feeds/")
		parts := strings.Split(rawID, "::")
		if len(parts) != 3 {
			writeError(w, 400, "custom feed id must be venue::symbol::interval")
			return
		}
		if dErr := svc.DeleteCustomFeed(ctx, parts[0], parts[1], parts[2]); dErr != nil {
			status := 400
			if strings.Contains(dErr.Error(), "not found") {
				status = 404
			}
			writeError(w, status, dErr.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true})

	case rel == "ingest":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req marketdata.IngestCandlesRequest
		if !httpapi.DecodeStrictJSON(w, r, 512*1024, &req) {
			return
		}
		summary, err := svc.IngestCustomCandles(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, summary)

	case rel == "backfill":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req marketdata.BackfillRequest
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &req) {
			return
		}
		res, err := svc.BackfillCandles(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "solana/pools":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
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
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, lErr := queryPositiveInt(q.Get("limit"), 200, 500)
		if lErr != nil {
			writeError(w, 400, lErr.Error())
			return
		}
		res, mErr := h.store.portfolioSource().SwapMarkers(ctx, q.Get("walletId"), q.Get("mint"), limit)
		if mErr != nil {
			writeError(w, 400, mErr.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "stream":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		h.marketDataStreamSSE(w, r, token, svc)

	default:
		h.marketRecorderAPI(w, r, token, svc, rel, q, ctx)
	}
}

func (h *HTTPHandler) marketDataStreamSSE(w http.ResponseWriter, r *http.Request, token string, svc *marketdata.Service) {
	streamCtx, releaseStream, ok := h.acquireSSEStream(w, r, token)
	if !ok {
		return
	}
	defer releaseStream()

	stream, initial, err := svc.OpenChartQuery(streamCtx, r.URL.Query())
	if err != nil {
		writeMarketError(w, err)
		return
	}
	defer stream.Close()
	first := stream.First

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")

	w.WriteHeader(http.StatusOK)

	writeSSE := func(name string, payload any) bool {
		raw, err := json.Marshal(payload)
		return err == nil && writeSSEFrame(w, name, raw)
	}

	if initial != nil {
		if !writeSSE("snapshot", initial) {
			return
		}
	} else {
		if !writeSSE("ready", map[string]any{"status": "connected", "venue": first.Venue, "symbol": first.Symbol}) {
			return
		}
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-streamCtx.Done():
			return
		case <-heartbeat.C:
			if !writeSSE("heartbeat", map[string]any{"timestamp": time.Now().UTC().UnixMilli()}) {
				return
			}
		case evt, ok := <-stream.Events:
			if !ok || !stream.Dispatch(evt, func(e marketdata.Event) bool { return writeSSE(nonEmpty(e.Type, "update"), e) }) {
				return
			}
		}
	}
}

func writeMarketError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, marketdata.ErrDisabled) {
		status = http.StatusPreconditionFailed
	}
	writeError(w, status, err.Error())
}

func toolGetMarketCandles(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Venue    string `json:"venue"`
		Symbol   string `json:"symbol"`
		Interval string `json:"interval"`
		Style    string `json:"style"`
		Limit    int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Venue) == "" {
		args.Venue = marketdata.VenueHyperliquid
	}
	if strings.TrimSpace(args.Symbol) == "" {
		return nil, errors.New("get_market_candles requires symbol")
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.GetCandles(ctx, args.Venue, args.Symbol, args.Interval, marketdata.TransformOptions{Style: args.Style}, args.Limit)
}

func toolGetOrderBook(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Venue  string `json:"venue"`
		Symbol string `json:"symbol"`
		Limit  int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Venue) == "" {
		args.Venue = marketdata.VenueHyperliquid
	}
	if strings.TrimSpace(args.Symbol) == "" {
		return nil, errors.New("get_orderbook requires symbol")
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.GetOrderBook(ctx, args.Venue, args.Symbol, args.Limit)
}

func toolGetFootprint(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Venue    string  `json:"venue"`
		Symbol   string  `json:"symbol"`
		Interval string  `json:"interval"`
		StepSize float64 `json:"stepSize"`
		Limit    int     `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Venue) == "" {
		args.Venue = marketdata.VenueHyperliquid
	}
	if strings.TrimSpace(args.Symbol) == "" {
		return nil, errors.New("get_footprint requires symbol")
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	return svc.GetFootprint(ctx, args.Venue, args.Symbol, args.Interval, args.StepSize, args.Limit)
}

func toolGetMacroOrSEC(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Kind     string `json:"kind"`
		SeriesID string `json:"seriesId"`
		CIK      string `json:"cik"`
		Window   string `json:"window"`
		Limit    int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	kind := strings.ToLower(strings.TrimSpace(args.Kind))
	if (kind == "" || kind == "fred" || kind == "macro") && strings.TrimSpace(args.SeriesID) == "" && strings.TrimSpace(args.CIK) != "" {
		kind = "sec"
	}
	switch kind {
	case "macro", "fred", "":
		pts, err := svc.GetMacroSeries(ctx, args.SeriesID, args.Limit)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "macro", "seriesId": strings.ToUpper(strings.TrimSpace(args.SeriesID)), "points": pts, "count": len(pts)}, nil
	case "sec", "edgar":
		filings, err := svc.GetSECFilings(ctx, args.CIK, args.Limit)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "sec", "cik": args.CIK, "filings": filings, "count": len(filings)}, nil
	case "cohorts", "leaderboard":
		return svc.GetCohorts(ctx, args.Window)
	default:
		return nil, fmt.Errorf("unsupported kind %q (expected macro, sec, or cohorts)", args.Kind)
	}
}

func sanitizeExportFilenamePart(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "data"
	}
	return b.String()
}

func (s *Store) portfolioSource() *portfolio.Source {
	return &portfolio.Source{Custody: s.custodyBackend, Tokens: s.solTokens, Watch: s.funds.WatchSnapshot, Now: s.now, Fixture: s.providerFixture, FixturePnL: s.providerFixture && s.marketDataTransport == nil}
}
