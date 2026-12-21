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
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func (s *Store) loadedWorldIntelService() *worldintel.Service {
	if s == nil {
		return nil
	}

	return s.worldIntelSvc.current.Load()
}

func (s *Store) worldIntelService() (*worldintel.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.worldIntelSvc.load(s, s.openWorldIntelService, s.notifyReactiveBus)
}

func (s *Store) openWorldIntelService(in serviceInputs) (*worldintel.Service, error) {
	return worldintel.NewService(worldintel.Config{
		DataDir:       in.dir,
		FixtureMode:   in.fixture,
		Now:           in.now,
		HTTPTransport: s.worldIntelTransport,
		Scorer: func(_ context.Context, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
			return decision.EvaluateFallback(req, s.now())
		},
		MarketSnapshot:  worldintel.Snapshots(s.marketDataService, s.now),
		AIComplete:      worldintel.Completion(s.AI),
		CloudTriage:     worldintel.Triage(s.AI, s.now),
		BYOKCredentials: s.worldIntelBYOKCredentials,
	})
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
		page, err := svc.StoryPage(ctx, worldintel.StoryFilter{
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
			writeError(w, 500, "world intelligence stories unavailable")
			return
		}
		writeJSON(w, 200, page)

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

	subCh, unsubscribe := svc.Subscribe(filter)
	defer unsubscribe()
	snapCtx, cancel := context.WithTimeout(streamCtx, 10*time.Second)
	snapshot, err := svc.StreamSnapshot(snapCtx, filter)
	cancel()
	if err != nil {
		writeError(w, 500, "world intelligence snapshot unavailable")
		return
	}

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

	if !writeSSE("snapshot", snapshot) {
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
	var args worldintel.BriefingQuery
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.worldIntelService()
	if err != nil {
		return nil, err
	}
	return svc.Briefing(ctx, args)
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
