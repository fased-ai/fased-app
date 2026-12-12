package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func (s *Store) loadedWorldIntelService() *worldintel.Service {
	if s == nil {
		return nil
	}
	s.worldIntelMu.Lock()
	defer s.worldIntelMu.Unlock()
	return s.worldIntelSvc
}

func (s *Store) worldIntelService() (*worldintel.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.worldIntelMu.Lock()
	defer s.worldIntelMu.Unlock()
	if s.worldIntelSvc != nil {
		return s.worldIntelSvc, nil
	}
	svc, err := worldintel.NewService(worldintel.Config{
		DataDir:       s.dir,
		FixtureMode:   s.providerFixture,
		Now:           s.now,
		HTTPTransport: s.worldIntelTransport,
		Scorer: func(_ context.Context, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
			return decision.EvaluateFallback(req, s.now())
		},
		MarketSnapshot: func(ctx context.Context, symbols []string) map[string]worldintel.TickerMarketSnap {
			return s.worldIntelMarketSnapshots(ctx, symbols)
		},
		AIComplete:      s.worldIntelAIComplete,
		CloudTriage:     s.worldIntelCloudTriage,
		BYOKCredentials: s.worldIntelBYOKCredentials,
	})
	if err != nil {
		return nil, err
	}
	s.worldIntelSvc = svc
	s.notifyReactiveBus()
	return svc, nil
}

func (h *HTTPHandler) worldIntelAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "worldintel", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.worldIntelService()
	if err != nil {
		writeError(w, 500, "world intelligence service unavailable")
		return
	}

	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/intel/"), "/")
	q := r.URL.Query()
	timeout := 20 * time.Second
	if rel == "sync" {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	switch {
	case rel == "events":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 100, 500)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		minUrgency, err := queryOptionalFloat(q.Get("minUrgency"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		var since int64
		if rawSince := strings.TrimSpace(q.Get("since")); rawSince != "" {
			parsedSince, pErr := strconv.ParseInt(rawSince, 10, 64)
			if pErr != nil || parsedSince < 0 {
				writeError(w, 400, "since must be a non-negative Unix timestamp")
				return
			}
			since = parsedSince
		}
		signalOnly := strings.EqualFold(strings.TrimSpace(q.Get("signalOnly")), "true") || strings.TrimSpace(q.Get("signalOnly")) == "1"
		items, err := svc.ListEvents(ctx, worldintel.EventFilter{
			Category:      q.Get("category"),
			Region:        q.Get("region"),
			Ticker:        q.Get("ticker"),
			Query:         q.Get("q"),
			MinUrgency:    minUrgency,
			Since:         since,
			Lang:          q.Get("lang"),
			TranslateLang: q.Get("translateLang"),
			SignalOnly:    signalOnly,
			Limit:         limit,
		})
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"events": items, "count": len(items)})

	case rel == "map":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		minUrgency, err := queryOptionalFloat(q.Get("minUrgency"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		hours, err := queryPositiveInt(q.Get("hours"), 72, 720)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		summary, err := svc.GetMapSummaryFiltered(ctx, q.Get("category"), minUrgency, hours, q.Get("lang"), q.Get("translateLang"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, summary)

	case rel == "predictions":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 100, 500)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		includeSports := q.Get("includeSports") == "1" || strings.EqualFold(q.Get("includeSports"), "true")
		list, err := svc.ListPredictions(ctx, worldintel.PredictionFilter{
			Venue:         q.Get("venue"),
			Category:      q.Get("category"),
			Query:         q.Get("q"),
			Limit:         limit,
			IncludeSports: includeSports,
		})
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, list)

	case rel == "sources":
		switch r.Method {
		case http.MethodGet:
			sources, err := svc.ListSources(ctx)
			if err != nil {
				writeError(w, 500, "intel sources unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"sources": sources, "count": len(sources)})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in worldintel.SourceInput
			if !decodeJSON(w, r, &in) {
				return
			}
			saved, err := svc.SaveSource(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			h.store.syncWorldIntelSourceState(saved.ID, saved)
			h.store.notifyWorldIntelConfigChanged()
			writeJSON(w, 200, saved)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "sources/") && strings.HasSuffix(rel, "/retry"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "sources/"), "/retry")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid source id")
			return
		}
		src, syncRes, err := svc.RetrySource(ctx, id)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "intel source not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"source": src,
			"sync":   syncRes,
		})

	case strings.HasPrefix(rel, "sources/") && strings.HasSuffix(rel, "/toggle"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "sources/"), "/toggle")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid source id")
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		saved, err := svc.ToggleSourceEnabled(ctx, id, body.Enabled)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "intel source not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		h.store.syncWorldIntelSourceState(saved.ID, saved)
		h.store.notifyWorldIntelConfigChanged()
		writeJSON(w, 200, saved)

	case strings.HasPrefix(rel, "sources/") && !strings.Contains(strings.TrimPrefix(rel, "sources/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "sources/")
		deleted, err := svc.DeleteSource(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "intel source not found")
			return
		}
		h.store.notifyWorldIntelConfigChanged()
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	case rel == "sync":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var body struct {
			SourceID string `json:"sourceId"`
		}
		if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") && r.ContentLength != 0 {
			if !decodeJSON(w, r, &body) {
				return
			}
		}
		res, err := svc.Sync(ctx, body.SourceID)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "intel source not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "stories":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 100, 500)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		hours, err := queryPositiveInt(q.Get("hours"), 72, 720)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		minImp, err := queryNonNegativeInt(q.Get("minImportance"), 0, 100)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		minCred, err := queryNonNegativeInt(q.Get("minCredibility"), 0, 100)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		excludeNoise := q.Get("excludeNoise") == "1" || strings.EqualFold(q.Get("excludeNoise"), "true")
		sinceMs := h.store.now().UTC().UnixMilli() - int64(hours)*3_600_000
		stories, err := svc.ListStories(ctx, worldintel.StoryFilter{
			Category:       q.Get("category"),
			Catalyst:       q.Get("catalyst"),
			Region:         q.Get("region"),
			Ticker:         q.Get("ticker"),
			Lane:           q.Get("lane"),
			Query:          q.Get("q"),
			MinImportance:  minImp,
			MinCredibility: minCred,
			ExcludeNoise:   excludeNoise,
			SinceMs:        sinceMs,
			Lang:           q.Get("lang"),
			TranslateLang:  q.Get("translateLang"),
			Limit:          limit,
		})
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		ids := make([]string, 0, len(stories))
		for _, st := range stories {
			ids = append(ids, st.StoryID)
		}
		analyses, _ := svc.ListAnalysesForStories(ctx, ids)
		writeJSON(w, 200, map[string]any{
			"stories":  stories,
			"analyses": analyses,
			"count":    len(stories),
		})

	case strings.HasPrefix(rel, "stories/") && strings.HasSuffix(rel, "/triage"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		storyID := strings.TrimSuffix(strings.TrimPrefix(rel, "stories/"), "/triage")
		if storyID == "" || strings.Contains(storyID, "/") {
			writeError(w, 400, "invalid story id")
			return
		}
		var body struct {
			Force bool `json:"force"`
		}
		if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") && r.ContentLength != 0 {
			if !decodeJSON(w, r, &body) {
				return
			}
		}
		analysis, err := svc.TriageStory(ctx, storyID, body.Force)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "story not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, analysis)

	case rel == "pulse":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		hours, err := queryPositiveInt(q.Get("hours"), 24, 168)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		pulse, err := svc.GetPulseSnapshot(ctx, hours, q.Get("category"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, pulse)

	case rel == "packs":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		packs, err := svc.ListSourcePacksWithStatus(ctx)
		if err != nil {
			writeError(w, 500, "intel packs unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"packs": packs, "count": len(packs)})

	case rel == "packs/activate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var body struct {
			PackIDs []string `json:"packIds"`
			Sync    bool     `json:"sync"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		updated, activated, alreadyActive, err := svc.ActivateSourcePacks(ctx, body.PackIDs)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		for _, src := range updated {
			h.store.syncWorldIntelSourceState(src.ID, src)
		}
		h.store.notifyWorldIntelConfigChanged()
		var syncRes *worldintel.SyncResult
		if body.Sync && len(updated) > 0 {
			if sr, sErr := svc.Sync(ctx, ""); sErr == nil {
				syncRes = &sr
			}
		}
		packs, _ := svc.ListSourcePacksWithStatus(ctx)
		writeJSON(w, 200, worldintel.ActivatePacksResult{
			ActivatedPacks: activated,
			EnabledSources: len(updated),
			AlreadyActive:  alreadyActive,
			Packs:          packs,
			SyncResult:     syncRes,
		})

	case strings.HasPrefix(rel, "packs/") && strings.HasSuffix(rel, "/toggle"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		packID := strings.TrimSuffix(strings.TrimPrefix(rel, "packs/"), "/toggle")
		if packID == "" || strings.Contains(packID, "/") {
			writeError(w, 400, "invalid pack id")
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		updated, err := svc.ToggleSourcePack(ctx, packID, body.Enabled)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "source pack not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		for _, src := range updated {
			h.store.syncWorldIntelSourceState(src.ID, src)
		}
		h.store.notifyWorldIntelConfigChanged()
		packs, _ := svc.ListSourcePacksWithStatus(ctx)
		writeJSON(w, 200, map[string]any{
			"packId":  packID,
			"enabled": body.Enabled,
			"updated": len(updated),
			"packs":   packs,
		})

	case rel == "scorecards":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		cards, err := svc.ListSourceScorecards(ctx)
		if err != nil {
			writeError(w, 500, "source scorecards unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"scorecards": cards, "count": len(cards)})

	case rel == "outcomes":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 50, 200)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		outcomes, err := svc.ListOutcomeCheckpoints(ctx, limit)
		if err != nil {
			writeError(w, 500, "news outcomes unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"outcomes": outcomes, "count": len(outcomes)})

	case rel == "triage-config":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, svc.GetStage2Config())
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in worldintel.Stage2Config
			if !decodeJSON(w, r, &in) {
				return
			}
			saved, err := svc.SaveStage2Config(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "x-list":
		h.worldIntelXListConfigAPI(ctx, w, r, token, svc)

	case rel == "x-list/audit":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		h.worldIntelXListAuditAPI(ctx, w, svc)

	case rel == "x-list/catalog":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		accounts := worldintel.CuratedXAccounts()
		writeJSON(w, 200, map[string]any{"accounts": accounts, "count": len(accounts)})

	case rel == "directory":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		offset := 0
		if rawOff := strings.TrimSpace(q.Get("offset")); rawOff != "" {
			parsed, pErr := strconv.Atoi(rawOff)
			if pErr != nil || parsed < 0 {
				writeError(w, 400, "offset must be a non-negative integer")
				return
			}
			offset = parsed
		}
		limit, err := queryPositiveInt(q.Get("limit"), 40, 100)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		tier := 0
		if rawTier := strings.TrimSpace(q.Get("tier")); rawTier != "" {
			parsedTier, pErr := strconv.Atoi(rawTier)
			if pErr != nil || parsedTier < 0 || parsedTier > 4 {
				writeError(w, 400, "tier must be 0..4")
				return
			}
			tier = parsedTier
		}
		enabledOnly := strings.EqualFold(strings.TrimSpace(q.Get("enabledOnly")), "true") || strings.TrimSpace(q.Get("enabledOnly")) == "1"
		res, err := svc.ListDirectory(ctx, worldintel.DirectoryFilter{
			Lang:        q.Get("lang"),
			Topic:       q.Get("topic"),
			Category:    q.Get("category"),
			Region:      q.Get("region"),
			Method:      q.Get("method"),
			Tier:        tier,
			Query:       q.Get("q"),
			EnabledOnly: enabledOnly,
			Offset:      offset,
			Limit:       limit,
		})
		if err != nil {
			writeError(w, 500, "feed directory unavailable")
			return
		}
		writeJSON(w, 200, res)

	case rel == "directory/toggle":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		}
		if !decodeJSON(w, r, &in) {
			return
		}
		src, entry, err := svc.ToggleDirectoryEntry(ctx, in.ID, in.Enabled)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if src.ID != "" {
			h.store.syncWorldIntelSourceState(src.ID, src)
		}
		h.store.notifyWorldIntelConfigChanged()
		writeJSON(w, 200, map[string]any{"entry": entry, "source": src})

	case rel == "directory/bulk":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			IDs     []string `json:"ids"`
			Enabled bool     `json:"enabled"`
		}
		if !decodeJSON(w, r, &in) {
			return
		}
		updated, err := svc.BulkToggleDirectory(ctx, in.IDs, in.Enabled)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		for _, src := range updated {
			if src.ID != "" {
				h.store.syncWorldIntelSourceState(src.ID, src)
			}
		}
		h.store.notifyWorldIntelConfigChanged()
		writeJSON(w, 200, map[string]any{"updated": len(updated), "sources": updated})

	case rel == "live-video/resolve":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		ch := strings.TrimSpace(q.Get("channel"))
		res, err := svc.ResolveLiveVideo(ctx, ch)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "match-markets":
		h.worldIntelMatchMarketsAPI(ctx, w, r, svc)

	case rel == "connectors/test":
		h.worldIntelConnectorTestAPI(ctx, w, r, token, svc)

	case rel == "translate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req worldintel.TranslateRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		tr, err := svc.TranslateItem(ctx, req)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "headline not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, tr)

	case rel == "stream":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		h.worldIntelStreamSSE(w, r, token, svc)

	default:
		writeError(w, 404, "unknown world intelligence operation")
	}
}

func (h *HTTPHandler) worldIntelStreamSSE(w http.ResponseWriter, r *http.Request, token string, svc *worldintel.Service) {
	streamCtx, releaseStream, ok := h.acquireSSEStream(w, r, token)
	if !ok {
		return
	}
	defer releaseStream()

	q := r.URL.Query()
	filter := worldintel.StreamFilter{
		Category: q.Get("category"),
		Region:   q.Get("region"),
		Ticker:   q.Get("ticker"),
	}

	snapCtx, cancel := context.WithTimeout(streamCtx, 10*time.Second)
	events, err := svc.ListEvents(snapCtx, worldintel.EventFilter{
		Category: filter.Category,
		Region:   filter.Region,
		Ticker:   filter.Ticker,
		Limit:    25,
	})
	preds, pErr := svc.ListPredictions(snapCtx, worldintel.PredictionFilter{
		Category: filter.Category,
		Limit:    15,
	})
	cancel()
	if err != nil || pErr != nil {
		writeError(w, 500, "world intelligence snapshot unavailable")
		return
	}

	subCh, unsubscribe := svc.Subscribe(filter)
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	writeSSE := func(eventName string, payload any) bool {
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			return false
		}
		if _, wErr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); wErr != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	if !writeSSE("snapshot", map[string]any{
		"events":      events,
		"predictions": preds.Markets,
		"arbitrage":   preds.Arbitrage,
		"timestamp":   h.store.now().UTC().UnixMilli(),
	}) {
		return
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
				evtName = "event"
			}
			if !writeSSE(evtName, evt) {
				return
			}
		}
	}
}

func toolGetWorldIntel(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Category   string  `json:"category"`
		Region     string  `json:"region"`
		Ticker     string  `json:"ticker"`
		Query      string  `json:"query"`
		MinUrgency float64 `json:"minUrgency"`
		Hours      int     `json:"hours"`
		Limit      int     `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.worldIntelService()
	if err != nil {
		return nil, err
	}
	if args.Limit <= 0 {
		args.Limit = 25
	}
	var since int64
	if args.Hours > 0 {
		since = s.now().UTC().Unix() - int64(args.Hours)*3600
	}
	events, err := svc.ListEvents(ctx, worldintel.EventFilter{
		Category:   args.Category,
		Region:     args.Region,
		Ticker:     args.Ticker,
		Query:      args.Query,
		MinUrgency: args.MinUrgency,
		Since:      since,
		Limit:      args.Limit,
	})
	if err != nil {
		return nil, err
	}
	clusters := worldintel.BuildClusters(events)
	return map[string]any{
		"events":    events,
		"clusters":  clusters,
		"count":     len(events),
		"untrusted": true,
	}, nil
}

func toolGetPredictionMarkets(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Venue    string `json:"venue"`
		Category string `json:"category"`
		Query    string `json:"query"`
		Limit    int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.worldIntelService()
	if err != nil {
		return nil, err
	}
	if args.Limit <= 0 {
		args.Limit = 30
	}
	return svc.ListPredictions(ctx, worldintel.PredictionFilter{
		Venue:    args.Venue,
		Category: args.Category,
		Query:    args.Query,
		Limit:    args.Limit,
	})
}

func queryNonNegativeInt(raw string, def, maxVal int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return def, nil
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v < 0 || v > maxVal {
		return 0, fmt.Errorf("parameter must be an integer between 0 and %d", maxVal)
	}
	return v, nil
}

func (s *Store) worldIntelMarketSnapshots(ctx context.Context, symbols []string) map[string]worldintel.TickerMarketSnap {
	if len(symbols) == 0 {
		return nil
	}
	want := make(map[string]bool, len(symbols))
	for _, sym := range symbols {
		if norm := worldintel.NormalizeTicker(sym); norm != "" {
			want[norm] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	mdSvc, err := s.marketDataService()
	if err != nil || mdSvc == nil {
		return nil
	}
	snapCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	instruments, err := mdSvc.ListInstruments(snapCtx, marketdata.VenueHyperliquid)
	if err != nil || len(instruments) == 0 {
		return nil
	}
	out := make(map[string]worldintel.TickerMarketSnap, len(want))
	for _, inst := range instruments {
		base := worldintel.NormalizeTicker(inst.Base)
		if base == "" {
			base = worldintel.NormalizeTicker(inst.Symbol)
		}
		if !want[base] || inst.MarkPrice <= 0 {
			continue
		}
		// Prefer primary perp over spot/HIP-3 if duplicate base symbol exists.
		if existing, exists := out[base]; exists && existing.LastPrice > 0 && (inst.IsSpot || inst.IsHip3) {
			continue
		}
		out[base] = worldintel.TickerMarketSnap{
			Symbol:       base,
			LastPrice:    inst.MarkPrice,
			Change24hPct: inst.Change24hPct,
		}
	}
	return out
}

type storedXListConfig struct {
	ListID           string                   `json:"listId"`
	PollIntervalSec  int                      `json:"pollIntervalSec"`
	MaxResults       int                      `json:"maxResults"`
	DailyPostLimit   int                      `json:"dailyPostLimit"`
	MonthlyPostLimit int                      `json:"monthlyPostLimit"`
	PinnedAccounts   []worldintel.XAccountPin `json:"pinnedAccounts,omitempty"`
	SealedBearer     *sealedPluginSecret      `json:"sealedBearer,omitempty"`
}

func (h *HTTPHandler) worldIntelXListConfigAPI(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, svc *worldintel.Service) {
	const settingKey = "x_list_config"
	loadStored := func() storedXListConfig {
		stored := storedXListConfig{
			PollIntervalSec:  int(worldintel.DefaultXPollInterval.Seconds()),
			MaxResults:       worldintel.DefaultXListMaxResults,
			DailyPostLimit:   worldintel.DefaultXDailyPostLimit,
			MonthlyPostLimit: worldintel.DefaultXMonthlyPostLimit,
		}
		_, _ = svc.LoadEngineSetting(ctx, settingKey, &stored)
		if stored.PollIntervalSec <= 0 {
			stored.PollIntervalSec = int(worldintel.DefaultXPollInterval.Seconds())
		}
		if stored.MaxResults <= 0 {
			stored.MaxResults = worldintel.DefaultXListMaxResults
		}
		if stored.DailyPostLimit <= 0 {
			stored.DailyPostLimit = worldintel.DefaultXDailyPostLimit
		}
		if stored.MonthlyPostLimit <= 0 {
			stored.MonthlyPostLimit = worldintel.DefaultXMonthlyPostLimit
		}
		return stored
	}

	buildStatus := func(stored storedXListConfig) map[string]any {
		hasBearer := stored.SealedBearer != nil && len(stored.SealedBearer.Ciphertext) > 0
		masked := ""
		if hasBearer {
			masked = stored.SealedBearer.Masked
		}
		var budget worldintel.XBudgetSnapshot
		if stored.ListID != "" {
			if p, err := svc.NewXListPoller(worldintel.XListConfig{
				ListID:           stored.ListID,
				BearerToken:      "status-read-placeholder",
				MaxResults:       stored.MaxResults,
				DailyPostLimit:   stored.DailyPostLimit,
				MonthlyPostLimit: stored.MonthlyPostLimit,
			}); err == nil {
				budget, _ = p.BudgetSnapshot(ctx)
			}
		} else {
			budget = worldintel.XBudgetSnapshot{
				DailyLimit:   stored.DailyPostLimit,
				MonthlyLimit: stored.MonthlyPostLimit,
			}
		}
		return map[string]any{
			"listId":           stored.ListID,
			"pollIntervalSec":  stored.PollIntervalSec,
			"maxResults":       stored.MaxResults,
			"dailyPostLimit":   stored.DailyPostLimit,
			"monthlyPostLimit": stored.MonthlyPostLimit,
			"pinnedAccounts":   stored.PinnedAccounts,
			"hasBearerToken":   hasBearer,
			"bearerMasked":     masked,
			"budget":           budget,
		}
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, buildStatus(loadStored()))

	case http.MethodPut:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			ListID           string                   `json:"listId"`
			BearerToken      string                   `json:"bearerToken"`
			ClearBearerToken bool                     `json:"clearBearerToken"`
			PollIntervalSec  int                      `json:"pollIntervalSec"`
			MaxResults       int                      `json:"maxResults"`
			DailyPostLimit   int                      `json:"dailyPostLimit"`
			MonthlyPostLimit int                      `json:"monthlyPostLimit"`
			PinnedAccounts   []worldintel.XAccountPin `json:"pinnedAccounts"`
		}
		if !decodeJSON(w, r, &in) {
			return
		}
		stored := loadStored()
		stored.ListID = strings.TrimSpace(in.ListID)
		if len(stored.ListID) > 64 {
			writeError(w, 400, "listId too long")
			return
		}
		if in.PollIntervalSec >= 60 && in.PollIntervalSec <= 86400 {
			stored.PollIntervalSec = in.PollIntervalSec
		}
		if in.MaxResults >= 1 && in.MaxResults <= 100 {
			stored.MaxResults = in.MaxResults
		}
		if in.DailyPostLimit >= 5 && in.DailyPostLimit <= 10000 {
			stored.DailyPostLimit = in.DailyPostLimit
		}
		if in.MonthlyPostLimit >= 50 && in.MonthlyPostLimit <= 300000 {
			stored.MonthlyPostLimit = in.MonthlyPostLimit
		}
		if in.PinnedAccounts != nil {
			if len(in.PinnedAccounts) > 200 {
				writeError(w, 400, "pinnedAccounts exceeds 200 cap")
				return
			}
			stored.PinnedAccounts = in.PinnedAccounts
		}
		if in.ClearBearerToken {
			stored.SealedBearer = nil
		} else if trimmedTok := strings.TrimSpace(in.BearerToken); trimmedTok != "" {
			sealed, err := h.store.sealPluginValue("x-list", "bearerToken", trimmedTok)
			if err != nil {
				writeError(w, 500, "failed to seal X bearer token")
				return
			}
			stored.SealedBearer = sealed
		}
		if err := svc.SaveEngineSetting(ctx, settingKey, stored); err != nil {
			writeError(w, 500, "failed to save X list config")
			return
		}
		h.store.notifyWorldIntelConfigChanged()
		writeJSON(w, 200, buildStatus(stored))

	default:
		writeError(w, 405, "method not allowed")
	}
}

func (h *HTTPHandler) worldIntelXListAuditAPI(ctx context.Context, w http.ResponseWriter, svc *worldintel.Service) {
	var stored storedXListConfig
	ok, err := svc.LoadEngineSetting(ctx, "x_list_config", &stored)
	if err != nil || !ok || strings.TrimSpace(stored.ListID) == "" {
		writeError(w, 400, "configure X List ID before auditing")
		return
	}
	if h.store.providerFixture {
		writeJSON(w, 200, worldintel.XMembershipAuditResult{
			ListID:      stored.ListID,
			ListName:    "Fased Market Desk (Fixture)",
			MemberCount: len(stored.PinnedAccounts),
			AuditedAt:   h.store.now().UTC().Unix(),
		})
		return
	}
	if stored.SealedBearer == nil || len(stored.SealedBearer.Ciphertext) == 0 {
		writeError(w, 400, "configure X Bearer token before auditing")
		return
	}
	bearer, err := h.store.unsealPluginValue("x-list", "bearerToken", stored.SealedBearer)
	if err != nil || strings.TrimSpace(bearer) == "" {
		writeError(w, 500, "unable to unseal X bearer token")
		return
	}
	poller, err := svc.NewXListPoller(worldintel.XListConfig{
		ListID:           stored.ListID,
		BearerToken:      bearer,
		MaxResults:       stored.MaxResults,
		DailyPostLimit:   stored.DailyPostLimit,
		MonthlyPostLimit: stored.MonthlyPostLimit,
		PinnedAccounts:   stored.PinnedAccounts,
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	res, err := poller.AuditListMembership(ctx)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, res)
}
