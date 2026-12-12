package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func effectiveMarketVenue(venue, network string) string {
	v := strings.ToLower(strings.TrimSpace(venue))
	if v == marketdata.VenueHyperliquid && strings.EqualFold(strings.TrimSpace(network), "testnet") {
		return marketdata.VenueHyperliquidTestnet
	}
	if v == marketdata.VenueLighter && strings.EqualFold(strings.TrimSpace(network), "testnet") {
		return marketdata.VenueLighterTestnet
	}
	return venue
}

func (s *Store) loadedMarketDataService() *marketdata.Service {
	if s == nil {
		return nil
	}
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()
	return s.marketData
}

func (s *Store) marketDataProviderKey(providerID string) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(providerID))
	if id == "" {
		return "", false
	}
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	var (
		enabled bool
		sealed  *sealedPluginSecret
	)
	if err == nil && doc != nil {
		for _, p := range doc.Plugins {
			if p.ID == id {
				enabled = p.Enabled
				if p.SealedAPIKey != nil {
					cp := *p.SealedAPIKey
					sealed = &cp
				}
				break
			}
		}
	}
	s.pluginsMu.Unlock()
	if !enabled || sealed == nil {
		return "", false
	}
	key, uErr := s.unsealPluginValue(id, "apiKey", sealed)
	if uErr != nil || strings.TrimSpace(key) == "" {
		return "", false
	}
	return strings.TrimSpace(key), true
}

func (s *Store) marketDataService() (*marketdata.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()
	if s.marketData != nil {
		return s.marketData, nil
	}
	svc, err := marketdata.NewService(marketdata.Config{
		DataDir:         s.dir,
		FixtureMode:     s.providerFixture,
		Now:             s.now,
		HTTPTransport:   s.marketDataTransport,
		ProviderKeyFunc: s.marketDataProviderKey,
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
			resolved := strings.TrimSpace(mint)
			if len(resolved) < 32 {
				if m, ok := eng.ResolveMintBySymbol(ctx, resolved); ok {
					resolved = m
				}
			}
			metas := eng.LookupMints(ctx, []string{resolved}, nil)
			meta, ok := metas[resolved]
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
			resolved := strings.TrimSpace(mint)
			if len(resolved) < 32 {
				if m, ok := eng.ResolveMintBySymbol(ctx, resolved); ok {
					resolved = m
				}
			}
			pm := eng.FetchPrices(ctx, []string{resolved})
			p, ok := pm[resolved]
			return p.USDPrice, ok && p.USDPrice > 0
		},
	})
	if err != nil {
		return nil, err
	}
	s.marketData = svc
	s.notifyReactiveBus()
	return svc, nil
}

// resumeMarketRecorderIfEnabled wakes marketDataService on Core startup ONLY when
// an existing <dir>/marketdata/meta.sqlite indicates prior marketdata state, so
// zero-by-default Rec 24/7 auto-resumes after restarts without overhead on fresh installs.
func (s *Store) resumeMarketRecorderIfEnabled() {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return
	}
	metaPath := filepath.Join(s.dir, "marketdata", "meta.sqlite")
	if _, err := os.Stat(metaPath); err != nil {
		return
	}
	_, _ = s.marketDataService()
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
		venueFilter := effectiveMarketVenue(q.Get("venue"), q.Get("network"))
		if venueFilter != "" && !h.store.isMarketVenueEnabled(venueFilter) {
			writeJSON(w, 200, map[string]any{"instruments": []marketdata.Instrument{}, "count": 0, "disabled": true})
			return
		}
		if venueFilter == "" && (!h.store.providerFixture || h.store.enforceDataPlugins) {
			enabledIDs := h.store.enabledMarketPluginIDs()
			order := []struct {
				pluginID string
				venue    string
			}{
				{"hyperliquid", marketdata.VenueHyperliquid},
				{"lighter", marketdata.VenueLighter},
				{"binance", marketdata.VenueBinance},
				{"yahoo", marketdata.VenueYahoo},
				{"bybit", marketdata.VenueBybit},
				{"okx", marketdata.VenueOKX},
				{"kraken", marketdata.VenueKraken},
				{"coinbase", marketdata.VenueCoinbase},
				{"deribit", marketdata.VenueDeribit},
				{"solana", marketdata.VenueSolana},
				{"alpaca", marketdata.VenueAlpaca},
				{"fred", marketdata.VenueFRED},
				{"sec_edgar", marketdata.VenueSEC},
				{"custom", marketdata.VenueCustom},
			}
			var combined []marketdata.Instrument
			for _, entry := range order {
				if !enabledIDs[entry.pluginID] {
					continue
				}
				if sub, sErr := svc.ListInstruments(ctx, entry.venue); sErr == nil {
					combined = append(combined, sub...)
				}
			}
			writeJSON(w, 200, map[string]any{"instruments": combined, "count": len(combined)})
			return
		}
		items, err := svc.ListInstruments(ctx, venueFilter)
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
		venueParam := effectiveMarketVenue(nonEmpty(q.Get("venue"), marketdata.VenueHyperliquid), q.Get("network"))
		if !h.store.isMarketVenueEnabled(venueParam) {
			writeJSON(w, 200, marketdata.AllMidsPayload{Venue: venueParam, Full: true, Mids: map[string]float64{}, Timestamp: h.store.now().UTC().UnixMilli()})
			return
		}
		snap, mErr := svc.GetAllMids(ctx, venueParam)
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
		venueParam := effectiveMarketVenue(q.Get("venue"), q.Get("network"))
		if !h.store.isMarketVenueEnabled(venueParam) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 200, 2000)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		brickSize, err := queryOptionalFloat(q.Get("brickSize"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		rangeSize, err := queryOptionalFloat(q.Get("rangeSize"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		reversal, err := queryOptionalFloat(q.Get("reversal"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		boxSize, err := queryOptionalFloat(q.Get("boxSize"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		lineBreakCount, err := queryPositiveInt(q.Get("lineBreakCount"), 3, 20)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		tickCount, err := queryPositiveInt(q.Get("tickCount"), 50, 5000)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		volThresh, err := queryOptionalFloat(q.Get("volumeThreshold"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		var fromSec, toSec int64
		if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
			v, pErr := strconv.ParseInt(rawFrom, 10, 64)
			if pErr != nil || v < 0 {
				writeError(w, 400, "from must be a non-negative unix timestamp")
				return
			}
			fromSec = v
		}
		if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
			v, pErr := strconv.ParseInt(rawTo, 10, 64)
			if pErr != nil || v < 0 {
				writeError(w, 400, "to must be a non-negative unix timestamp")
				return
			}
			toSec = v
		}
		if fromSec > 0 && toSec > 0 && fromSec >= toSec {
			writeError(w, 400, "from must be strictly less than to")
			return
		}
		series, err := svc.GetCandlesWithOptions(ctx, marketdata.CandleQuery{
			Venue:    venueParam,
			Symbol:   q.Get("symbol"),
			Interval: q.Get("interval"),
			Options: marketdata.TransformOptions{
				Style:           q.Get("style"),
				BrickSize:       brickSize,
				RangeSize:       rangeSize,
				Reversal:        reversal,
				BoxSize:         boxSize,
				LineBreakCount:  lineBreakCount,
				TickCount:       tickCount,
				VolumeThreshold: volThresh,
			},
			Limit:    limit,
			FromSec:  fromSec,
			ToSec:    toSec,
			Pool:     q.Get("pool"),
			Mode:     q.Get("mode"),
			Provider: q.Get("provider"),
		})
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, series)

	case rel == "orderbook":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueParam := effectiveMarketVenue(q.Get("venue"), q.Get("network"))
		if !h.store.isMarketVenueEnabled(venueParam) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 20, 100)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		book, err := svc.GetOrderBook(ctx, venueParam, q.Get("symbol"), limit)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, book)

	case rel == "trades":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		venueParam := effectiveMarketVenue(q.Get("venue"), q.Get("network"))
		if !h.store.isMarketVenueEnabled(venueParam) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 60, 200)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		trades, err := svc.GetTradesWithPool(ctx, venueParam, q.Get("symbol"), q.Get("pool"), limit)
		if err != nil {
			if strings.EqualFold(venueParam, marketdata.VenueSolana) &&
				strings.Contains(strings.ToLower(err.Error()), "rate-limited") {
				writeJSON(w, 200, map[string]any{
					"venue":       marketdata.VenueSolana,
					"symbol":      strings.TrimSpace(q.Get("symbol")),
					"trades":      []marketdata.TradeTick{},
					"count":       0,
					"rateLimited": true,
				})
				return
			}
			writeError(w, 400, err.Error())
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
		venueParam := effectiveMarketVenue(q.Get("venue"), q.Get("network"))
		if !h.store.isMarketVenueEnabled(venueParam) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
			return
		}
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
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, fp)

	case rel == "macro":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.store.isMarketVenueEnabled(marketdata.VenueFRED) {
			writeError(w, http.StatusPreconditionFailed, "FRED data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 120, 500)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		pts, err := svc.GetMacroSeries(ctx, q.Get("seriesId"), limit)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"seriesId": strings.ToUpper(strings.TrimSpace(q.Get("seriesId"))), "points": pts, "count": len(pts)})

	case rel == "sec":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.store.isMarketVenueEnabled(marketdata.VenueSEC) {
			writeError(w, http.StatusPreconditionFailed, "SEC EDGAR data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 20, 100)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		filings, err := svc.GetSECFilings(ctx, q.Get("cik"), limit)
		if err != nil {
			writeError(w, 400, err.Error())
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
		if !h.store.isMarketVenueEnabled(marketdata.VenueDEX) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable GeckoTerminal Multi-Chain DEX in Data & APIs")
			return
		}
		pools, pErr := svc.ListMultiChainDEXPools(ctx, q.Get("chain"), q.Get("q"))
		if pErr != nil {
			writeError(w, 400, pErr.Error())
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
		prevKeys := map[string]bool{}
		if prevLists, lErr := svc.ListWatchlists(ctx); lErr == nil {
			for _, pl := range prevLists {
				if pl.ID != wl.ID {
					continue
				}
				for _, it := range pl.Items {
					prevKeys[strings.ToLower(strings.TrimSpace(it.Venue))+"|"+strings.TrimSpace(it.Symbol)] = true
				}
			}
		}
		saved, err := svc.SaveWatchlist(ctx, wl)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		var newlyAdded []marketdata.WatchlistItem
		for _, it := range saved.Items {
			k := strings.ToLower(strings.TrimSpace(it.Venue)) + "|" + strings.TrimSpace(it.Symbol)
			if !prevKeys[k] && h.store.isMarketVenueEnabled(it.Venue) {
				newlyAdded = append(newlyAdded, it)
			}
		}
		if len(newlyAdded) > 0 && !h.store.providerFixture {
			svc.EnqueueWatchlistSync(newlyAdded, "watchlist")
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
		if !h.store.isMarketVenueEnabled(marketdata.VenueSolana) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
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
			writeError(w, 400, pErr.Error())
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
		res, mErr := h.store.buildSolanaSwapMarkers(ctx, q.Get("walletId"), q.Get("mint"), limit)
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

// SolanaSwapMarker represents one historical buy/sell swap event for a chart mint derived
// strictly from local Custody V2 SQLite ledger records and cached Watchlist alerts (zero Solana RPC credits).
type SolanaSwapMarker struct {
	Time        int64   `json:"time"`
	Side        string  `json:"side"`               // buy | sell
	Category    string  `json:"category,omitempty"` // user | watchlist | whale | dev
	Label       string  `json:"label,omitempty"`
	PriceUSD    float64 `json:"priceUsd"`
	AmountToken float64 `json:"amountToken"`
	ValueUSD    float64 `json:"valueUsd"`
	TxSignature string  `json:"txSignature,omitempty"`
	WalletID    string  `json:"walletId,omitempty"`
	Source      string  `json:"source,omitempty"`
}

// SolanaSwapMarkersResponse returns chronological buy/sell markers plus moving-average cost basis.
type SolanaSwapMarkersResponse struct {
	Mint             string             `json:"mint"`
	WalletID         string             `json:"walletId,omitempty"`
	Markers          []SolanaSwapMarker `json:"markers"`
	Count            int                `json:"count"`
	CostBasisUSD     float64            `json:"costBasisUsd"`
	AvgEntryUSD      float64            `json:"avgEntryUsd,omitempty"`
	TotalBought      float64            `json:"totalBought"`
	TotalSold        float64            `json:"totalSold"`
	NetPosition      float64            `json:"netPosition"`
	CurrentPriceUSD  float64            `json:"currentPriceUsd,omitempty"`
	CurrentValueUSD  float64            `json:"currentValueUsd,omitempty"`
	UnrealizedPnLUSD float64            `json:"unrealizedPnlUsd,omitempty"`
	UnrealizedPnLPct float64            `json:"unrealizedPnlPct,omitempty"`
	RealizedPnLUSD   float64            `json:"realizedPnlUsd"`
	ConfirmedOnly    bool               `json:"confirmedOnly,omitempty"`
}

func (s *Store) buildSolanaSwapMarkers(ctx context.Context, walletID, mintRaw string, limit int) (SolanaSwapMarkersResponse, error) {
	canonMint, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(mintRaw))
	if err != nil {
		return SolanaSwapMarkersResponse{}, errors.New("valid Solana token mint required")
	}
	wid := strings.TrimSpace(walletID)
	out := SolanaSwapMarkersResponse{
		Mint:     canonMint,
		WalletID: wid,
		Markers:  []SolanaSwapMarker{},
	}
	if s.providerFixture {
		nowSec := s.now().UTC().Unix()
		markers := []SolanaSwapMarker{
			{Time: nowSec - 7200, Side: "buy", Category: "user", Label: "You", PriceUSD: 1.20, AmountToken: 100, ValueUSD: 120.0, TxSignature: "fixture-buy-1", WalletID: wid, Source: "custody-v2"},
			{Time: nowSec - 4500, Side: "buy", Category: "whale", Label: "Whale", PriceUSD: 1.32, AmountToken: 5000, ValueUSD: 6600.0, TxSignature: "fixture-whale-1", Source: "watchlist"},
			{Time: nowSec - 2700, Side: "sell", Category: "dev", Label: "Dev", PriceUSD: 1.48, AmountToken: 2200, ValueUSD: 3256.0, TxSignature: "fixture-dev-1", Source: "watchlist"},
			{Time: nowSec - 1800, Side: "sell", Category: "user", Label: "You", PriceUSD: 1.50, AmountToken: 40, ValueUSD: 60.0, TxSignature: "fixture-sell-1", WalletID: wid, Source: "custody-v2"},
		}
		out.Markers = markers
		out.Count = len(markers)
		out.TotalBought = 100
		out.TotalSold = 40
		out.NetPosition = 60
		out.CostBasisUSD = 1.20
		out.AvgEntryUSD = 1.20
		out.CurrentPriceUSD = 1.50
		out.CurrentValueUSD = 90.0
		out.UnrealizedPnLUSD = 18.0
		out.UnrealizedPnLPct = 25.0
		out.RealizedPnLUSD = 12.0
		out.ConfirmedOnly = true
		return out, nil
	}
	res := SolanaSwapMarkersResponse{
		Mint:     canonMint,
		WalletID: wid,
		Markers:  []SolanaSwapMarker{},
	}
	if wid != "" {
		if cs, csErr := s.custodyBackend(); csErr == nil && cs != nil {
			var walletIDs []string
			if strings.EqualFold(wid, "all") {
				if wallets, wErr := cs.ListWallets(ctx); wErr == nil {
					for _, w := range wallets {
						if w.Custody == custody.CustodyNativeSigner && w.Role != custody.RoleWatch && !w.Policy.Archived {
							walletIDs = append(walletIDs, w.ID)
						}
					}
				}
			} else {
				walletIDs = []string{wid}
			}
			if len(walletIDs) > 0 {
				var decimals uint8 = 6
				if canonMint == onchain.SOL {
					decimals = 9
				}
				if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
					if metas := eng.LookupMints(ctx, []string{canonMint}, nil); metas[canonMint].Decimals > 0 {
						decimals = metas[canonMint].Decimals
					}
				}
				ledger := make([]custody.LedgerEntry, 0, 32)
				cachedTxs := make([]custody.OnchainTxRecord, 0, 32)
				for _, targetID := range walletIDs {
					if entries, lErr := cs.ListLedgerEntries(ctx, targetID, 500, 0, ""); lErr == nil {
						ledger = append(ledger, entries...)
					}
					if hist, hErr := cs.ListCachedWalletHistory(ctx, targetID, 500); hErr == nil {
						cachedTxs = append(cachedTxs, hist...)
					}
				}
				res = computeConfirmedSolanaMarkers(canonMint, wid, decimals, ledger, cachedTxs, limit)
				s.enrichMarkersWithUnrealized(ctx, canonMint, &res)
			}
		}
	}

	// Enrich with zero-RPC local watchlist / whale / dev cached activity markers.
	s.watchMu.Lock()
	watched, wErr := s.loadWatchedWalletsLocked()
	s.watchMu.Unlock()
	if wErr == nil {
		for _, ww := range watched {
			if !strings.EqualFold(strings.TrimSpace(ww.Chain), "solana") || ww.LastCheckedAt <= 0 {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(ww.Address), canonMint) &&
				!strings.Contains(strings.ToLower(ww.LastEventSummary), strings.ToLower(canonMint)) {
				continue
			}
			cat := classifyWatchedMarkerCategory(ww)
			side := "buy"
			lowerSum := strings.ToLower(ww.LastEventSummary)
			if strings.Contains(lowerSum, "sell") || strings.Contains(lowerSum, "out") || strings.Contains(lowerSum, "dump") {
				side = "sell"
			}
			lbl := strings.TrimSpace(ww.Label)
			if lbl == "" {
				lbl = cat
			}
			ts := ww.LastCheckedAt
			if ts > 1e12 {
				ts /= 1000
			}
			res.Markers = append(res.Markers, SolanaSwapMarker{
				Time:        ts,
				Side:        side,
				Category:    cat,
				Label:       lbl,
				PriceUSD:    ww.PriceUSD,
				TxSignature: ww.LastTxHash,
				Source:      "watchlist",
			})
		}
		sort.SliceStable(res.Markers, func(i, j int) bool {
			return res.Markers[i].Time < res.Markers[j].Time
		})
		if limit > 0 && len(res.Markers) > limit {
			res.Markers = res.Markers[len(res.Markers)-limit:]
		}
		res.Count = len(res.Markers)
	}
	return res, nil
}

func classifyWatchedMarkerCategory(w WatchedWallet) string {
	for _, tg := range w.Tags {
		low := strings.ToLower(strings.TrimSpace(tg))
		if strings.Contains(low, "dev") || strings.Contains(low, "deployer") || strings.Contains(low, "team") {
			return "dev"
		}
		if strings.Contains(low, "whale") || strings.Contains(low, "smart") {
			return "whale"
		}
	}
	lowLbl := strings.ToLower(strings.TrimSpace(w.Label))
	if strings.Contains(lowLbl, "dev") || strings.Contains(lowLbl, "deployer") {
		return "dev"
	}
	if strings.Contains(lowLbl, "whale") {
		return "whale"
	}
	return "watchlist"
}

func computeSolanaMarkersFromLedger(canonMint, walletID string, decimals uint8, ledger []custody.LedgerEntry, limit int) SolanaSwapMarkersResponse {
	out := SolanaSwapMarkersResponse{
		Mint:     canonMint,
		WalletID: walletID,
		Markers:  []SolanaSwapMarker{},
	}
	scale := math.Pow10(int(decimals))
	if scale <= 0 {
		scale = 1e6
	}
	markers := make([]SolanaSwapMarker, 0, len(ledger))
	for _, e := range ledger {
		if e.State != custody.LedgerConfirmed && e.State != custody.LedgerBroadcast {
			continue
		}
		opLower := strings.ToLower(strings.TrimSpace(e.Operation))
		if !strings.Contains(opLower, "swap") && e.Operation != "jupiter.triggerV1" {
			continue
		}
		var side string
		var qty float64
		if strings.EqualFold(strings.TrimSpace(e.OutputMint), canonMint) {
			side = "buy"
			if e.QuotedOutRaw > 0 {
				qty = float64(e.QuotedOutRaw) / scale
			}
		} else if strings.EqualFold(strings.TrimSpace(e.Mint), canonMint) {
			side = "sell"
			if hQty, pErr := strconv.ParseFloat(strings.TrimSpace(e.AmountHuman), 64); pErr == nil && !math.IsNaN(hQty) && !math.IsInf(hQty, 0) && hQty > 0 {
				qty = hQty
			} else if e.AmountRaw > 0 {
				qty = float64(e.AmountRaw) / scale
			}
		}
		if side == "" || qty <= 0 {
			continue
		}
		px := 0.0
		if e.EstimatedUSD > 0 {
			px = e.EstimatedUSD / qty
		}
		ts := e.CreatedAt
		if ts > 1e12 {
			ts /= 1000
		}
		markers = append(markers, SolanaSwapMarker{
			Time:        ts,
			Side:        side,
			Category:    "user",
			Label:       "You",
			PriceUSD:    px,
			AmountToken: qty,
			ValueUSD:    e.EstimatedUSD,
			TxSignature: e.TxSignature,
			WalletID:    e.WalletID,
			Source:      e.Operation,
		})
	}

	sort.SliceStable(markers, func(i, j int) bool {
		return markers[i].Time < markers[j].Time
	})

	var (
		netQty      float64
		costPoolUSD float64
		realizedPnL float64
		totalBought float64
		totalSold   float64
	)
	for _, m := range markers {
		if m.Side == "buy" {
			totalBought += m.AmountToken
			netQty += m.AmountToken
			if m.ValueUSD > 0 {
				costPoolUSD += m.ValueUSD
			}
		} else {
			totalSold += m.AmountToken
			if netQty > 0 {
				avgCost := costPoolUSD / netQty
				soldUsed := math.Min(m.AmountToken, netQty)
				if m.ValueUSD > 0 && avgCost > 0 {
					realizedPnL += (m.ValueUSD * (soldUsed / m.AmountToken)) - avgCost*soldUsed
				}
				costPoolUSD -= avgCost * soldUsed
				netQty -= soldUsed
				if netQty <= 1e-12 {
					netQty = 0
					costPoolUSD = 0
				}
			}
		}
	}
	costBasis := 0.0
	if netQty > 0 && costPoolUSD > 0 {
		costBasis = costPoolUSD / netQty
	}
	if limit > 0 && len(markers) > limit {
		markers = markers[len(markers)-limit:]
	}
	out.Markers = markers
	out.Count = len(markers)
	out.CostBasisUSD = costBasis
	out.TotalBought = totalBought
	out.TotalSold = totalSold
	out.NetPosition = netQty
	out.RealizedPnLUSD = realizedPnL
	return out
}

func parseStreamSubsParam(raw string) ([]marketdata.Filter, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	if len(parts) > 16 {
		return nil, errors.New("subs cannot exceed 16 streams")
	}
	filters := make([]marketdata.Filter, 0, len(parts))
	for _, entry := range parts {
		fields := strings.Split(strings.TrimSpace(entry), ":")
		if len(fields) < 2 || len(fields) > 4 {
			return nil, fmt.Errorf("invalid subscription tuple %q", entry)
		}
		first := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(fields) == 2 && (first == "liquidation" || first == "composite") {
			sym, err := marketdata.NormalizeSymbol(fields[1])
			if err != nil {
				return nil, err
			}
			filters = append(filters, marketdata.Filter{
				Type:   first,
				Symbol: strings.ToUpper(sym),
			})
			continue
		}
		v, err := marketdata.NormalizeVenue(fields[0])
		if err != nil {
			return nil, err
		}
		sym, err := marketdata.NormalizeSymbol(fields[1])
		if err != nil {
			return nil, err
		}
		iv := ""
		if len(fields) >= 3 && strings.TrimSpace(fields[2]) != "" {
			iv, err = marketdata.NormalizeInterval(fields[2])
			if err != nil {
				return nil, err
			}
		}
		st := ""
		if len(fields) == 4 && strings.TrimSpace(fields[3]) != "" {
			st, err = marketdata.NormalizeStyle(fields[3])
			if err != nil {
				return nil, err
			}
		}
		filters = append(filters, marketdata.Filter{
			Venue:    v,
			Symbol:   sym,
			Interval: iv,
			Style:    st,
		})
	}
	return filters, nil
}

func (h *HTTPHandler) marketDataStreamSSE(w http.ResponseWriter, r *http.Request, token string, svc *marketdata.Service) {
	streamCtx, releaseStream, ok := h.acquireSSEStream(w, r, token)
	if !ok {
		return
	}
	defer releaseStream()

	q := r.URL.Query()
	reqNetwork := strings.TrimSpace(q.Get("network"))
	venue := strings.ToLower(strings.TrimSpace(effectiveMarketVenue(q.Get("venue"), reqNetwork)))
	symbol := strings.TrimSpace(q.Get("symbol"))
	interval := strings.ToLower(strings.TrimSpace(q.Get("interval")))
	style := strings.ToLower(strings.TrimSpace(q.Get("style")))
	noSnapshot := q.Get("noSnapshot") == "1" || strings.EqualFold(q.Get("noSnapshot"), "true")
	subsParam := strings.TrimSpace(q.Get("subs"))

	filters, err := parseStreamSubsParam(subsParam)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	for i := range filters {
		filters[i].Venue = effectiveMarketVenue(filters[i].Venue, reqNetwork)
	}
	if len(filters) == 0 {
		if venue != "" {
			var err error
			venue, err = marketdata.NormalizeVenue(venue)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
		}
		if symbol != "" {
			var err error
			symbol, err = marketdata.NormalizeSymbol(symbol)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
		}
		if interval != "" {
			var err error
			interval, err = marketdata.NormalizeInterval(interval)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
		}
		if style != "" {
			var err error
			style, err = marketdata.NormalizeStyle(style)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
		}
		filters = []marketdata.Filter{{
			Venue:    venue,
			Symbol:   symbol,
			Interval: interval,
			Style:    style,
		}}
	}

	var initial *marketdata.CandleSeries
	if len(filters) == 1 && subsParam == "" && !noSnapshot && venue != "" && symbol != "" {
		if !h.store.isMarketVenueEnabled(venue) {
			writeError(w, http.StatusPreconditionFailed, "data source disabled; enable in Settings -> Data & Feeds")
			return
		}
		snapCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		series, err := svc.GetCandles(snapCtx, venue, symbol, interval, marketdata.TransformOptions{Style: style}, 100)
		cancel()
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		initial = &series
	}

	busFilters := make([]marketdata.Filter, 0, len(filters)*2)
	derivedStyles := make(map[string][]string)
	wantStandard := make(map[string]bool)
	styleKeyFor := func(v, s, iv string) string {
		up := strings.ToUpper(strings.TrimSpace(s))
		lv := strings.ToLower(strings.TrimSpace(v))
		if (lv == marketdata.VenueHyperliquid || lv == marketdata.VenueHyperliquidTestnet) && strings.HasSuffix(up, "-PERP") {
			up = strings.TrimSuffix(up, "-PERP")
		}
		return lv + "|" + up + "|" + strings.ToLower(strings.TrimSpace(iv))
	}
	for _, f := range filters {
		if f.Venue != "" && !h.store.isMarketVenueEnabled(f.Venue) {
			continue
		}
		busFilters = append(busFilters, f)
		k := styleKeyFor(f.Venue, f.Symbol, f.Interval)
		if f.Style != "" && f.Style != marketdata.StyleStandard && f.Style != marketdata.StyleTick && f.Style != marketdata.StyleVolume {
			list := derivedStyles[k]
			exists := false
			for _, item := range list {
				if item == f.Style {
					exists = true
					break
				}
			}
			if !exists {
				derivedStyles[k] = append(list, f.Style)
			}
			stdFilter := f
			stdFilter.Style = marketdata.StyleStandard
			busFilters = append(busFilters, stdFilter)
		} else if f.Style == marketdata.StyleStandard || f.Style == "" {
			wantStandard[k] = true
		}
	}

	subCh, unsubscribe := svc.SubscribeMulti(busFilters)
	defer unsubscribe()

	var releaseFeeds []func()
	acquired := make(map[string]bool, len(filters))
	for _, f := range filters {
		if f.Type == "liquidation" && f.Symbol != "" {
			key := "liq:" + strings.ToUpper(f.Symbol)
			if !acquired[key] {
				acquired[key] = true
				releaseFeeds = append(releaseFeeds, svc.AcquireLiquidations(f.Symbol))
			}
			continue
		}
		if f.Venue == "" || f.Symbol == "" || !h.store.isMarketVenueEnabled(f.Venue) {
			continue
		}
		key := f.Venue + ":" + strings.ToUpper(f.Symbol)
		if acquired[key] {
			continue
		}
		acquired[key] = true
		releaseFeeds = append(releaseFeeds, svc.AcquireFeed(f.Venue, f.Symbol))
	}
	defer func() {
		for _, release := range releaseFeeds {
			release()
		}
	}()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	writeSSE := func(eventName string, payload any) bool {
		raw, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	if initial != nil {
		if !writeSSE("snapshot", initial) {
			return
		}
	} else {
		if !writeSSE("ready", map[string]any{"status": "connected", "venue": venue, "symbol": symbol}) {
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
		case evt, ok := <-subCh:
			if !ok {
				return
			}
			evtName := evt.Type
			if evtName == "" {
				evtName = "update"
			}
			if evt.Type == "candle" && evt.Style == marketdata.StyleStandard {
				ek := styleKeyFor(evt.Venue, evt.Symbol, evt.Interval)
				styles := derivedStyles[ek]
				if len(derivedStyles) == 0 || len(styles) == 0 || wantStandard[ek] {
					if !writeSSE(evtName, evt) {
						return
					}
				}
				for _, reqStyle := range styles {
					cached, has := svc.CachedCandles(evt.Venue, evt.Symbol, evt.Interval, 160)
					if !has || len(cached) == 0 {
						continue
					}
					transformed, tErr := marketdata.TransformCandles(cached, marketdata.TransformOptions{Style: reqStyle})
					if tErr != nil || len(transformed) == 0 {
						continue
					}
					derivedEvt := evt
					derivedEvt.Style = reqStyle
					derivedEvt.Payload = transformed[len(transformed)-1]
					if !writeSSE(evtName, derivedEvt) {
						return
					}
				}
				continue
			}
			if !writeSSE(evtName, evt) {
				return
			}
		}
	}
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
	switch strings.ToLower(strings.TrimSpace(args.Kind)) {
	case "macro", "fred", "":
		if strings.TrimSpace(args.SeriesID) == "" && strings.TrimSpace(args.CIK) != "" {
			filings, err := svc.GetSECFilings(ctx, args.CIK, args.Limit)
			if err != nil {
				return nil, err
			}
			return map[string]any{"kind": "sec", "cik": args.CIK, "filings": filings, "count": len(filings)}, nil
		}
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
