package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/worldintel"
)

func (s *Store) worldIntelService() (*worldintel.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.worldIntelSvc.load(s, s.openWorldIntelService, s.notifyReactiveBus)
}

func (s *Store) openWorldIntelService(in serviceInputs) (*worldintel.Service, error) {
	return worldintel.NewService(worldintel.Config{
		DataDir: in.dir,
		SourcesChanged: func(rows []worldintel.SourceConfig) error {
			s.notifyWorldIntelConfigChanged()
			return s.feeds.ProjectSources(rows)
		},
		FixtureMode:     in.fixture,
		Now:             in.now,
		HTTPTransport:   s.worldIntelTransport,
		MarketSnapshot:  worldintel.Snapshots(s.marketDataService, s.now),
		AIComplete:      worldintel.Completion(s.AI),
		CloudTriage:     worldintel.Triage(s.AI, s.now),
		BYOKCredentials: s.feeds.WorldIntelBYOKCredentials,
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

	method := func(want string) bool {
		if r.Method != want {
			writeError(w, 405, "method not allowed")
			return false
		}
		return true
	}
	bad := func(err error) bool {
		if err != nil {
			writeError(w, 400, err.Error())
		}
		return err != nil
	}
	respond := func(value any, err error) {
		if !bad(err) {
			writeJSON(w, 200, value)
		}
	}
	respondLookup := func(value any, err error, message string) {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, 404, message)
			return
		}
		respond(value, err)
	}
	optionalBody := func(dst any) bool {
		return r.ContentLength == 0 || !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") || decodeJSON(w, r, dst)
	}

	switch {
	case rel == "events":
		if !method(http.MethodGet) {
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 100, worldintel.MaxListLimit)
		if bad(err) {
			return
		}
		minUrgency, err := queryOptionalFloat(q.Get("minUrgency"))
		if bad(err) {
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
		items, err := svc.ListEvents(ctx, worldintel.EventFilter{
			Category:      q.Get("category"),
			Region:        q.Get("region"),
			Ticker:        q.Get("ticker"),
			Query:         q.Get("q"),
			MinUrgency:    minUrgency,
			Since:         since,
			Lang:          q.Get("lang"),
			TranslateLang: q.Get("translateLang"),
			SignalOnly:    intelFlag(strings.TrimSpace(q.Get("signalOnly"))),
			Limit:         limit,
		})
		if bad(err) {
			return
		}
		writeJSON(w, 200, map[string]any{"events": items, "count": len(items)})

	case rel == "map":
		if !method(http.MethodGet) {
			return
		}
		minUrgency, err := queryOptionalFloat(q.Get("minUrgency"))
		if bad(err) {
			return
		}
		hours, err := queryPositiveInt(q.Get("hours"), 72, worldintel.MaxLookbackHours)
		if bad(err) {
			return
		}
		respond(svc.GetMapSummaryFiltered(ctx, q.Get("category"), minUrgency, hours, q.Get("lang"), q.Get("translateLang")))

	case rel == "predictions":
		if !method(http.MethodGet) {
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 100, worldintel.MaxListLimit)
		if bad(err) {
			return
		}
		respond(svc.ListPredictions(ctx, worldintel.PredictionFilter{
			Venue:         q.Get("venue"),
			Category:      q.Get("category"),
			Query:         q.Get("q"),
			Limit:         limit,
			IncludeSports: intelFlag(q.Get("includeSports")),
		}))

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
			var in worldintel.SourceInput
			if !h.decodeMutation(w, r, token, true, 16*1024, &in) {
				return
			}
			respond(svc.SaveSource(ctx, in))
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "sources/") && strings.HasSuffix(rel, "/retry"):
		if !method(http.MethodPost) || !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "sources/"), "/retry")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid source id")
			return
		}
		src, syncRes, err := svc.RetrySource(ctx, id)
		respondLookup(map[string]any{"source": src, "sync": syncRes}, err, "intel source not found")

	case (strings.HasPrefix(rel, "sources/") || strings.HasPrefix(rel, "packs/")) && strings.HasSuffix(rel, "/toggle"):
		if !method(http.MethodPost) || !h.v2Mutation(w, r, token, true) {
			return
		}
		group, rest, _ := strings.Cut(rel, "/")
		id := strings.TrimSuffix(rest, "/toggle")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid "+strings.TrimSuffix(group, "s")+" id")
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if group == "packs" {
			result, err := svc.ChangePack(ctx, id, body.Enabled)
			respondLookup(result, err, "source pack not found")
			return
		}
		saved, err := svc.ToggleSourceEnabled(ctx, id, body.Enabled)
		respondLookup(saved, err, "intel source not found")

	case strings.HasPrefix(rel, "sources/") && !strings.Contains(strings.TrimPrefix(rel, "sources/"), "/"):
		if !method(http.MethodDelete) || !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "sources/")
		deleted, err := svc.DeleteSource(ctx, id)
		if bad(err) {
			return
		}
		if !deleted {
			writeError(w, 404, "intel source not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	case rel == "sync":
		if !method(http.MethodPost) || !h.v2Mutation(w, r, token, false) {
			return
		}
		var body worldintel.SyncRequest
		if !optionalBody(&body) {
			return
		}
		res, err := svc.Sync(ctx, body.SourceID)
		respondLookup(res, err, "intel source not found")

	case rel == "stories":
		if !method(http.MethodGet) {
			return
		}
		filter, err := intelStoryFilter(q)
		if bad(err) {
			return
		}
		page, err := svc.StoryPage(ctx, filter)
		if err != nil {
			writeError(w, 500, "world intelligence stories unavailable")
			return
		}
		writeJSON(w, 200, page)

	case strings.HasPrefix(rel, "stories/") && strings.HasSuffix(rel, "/triage"):
		if !method(http.MethodPost) || !h.v2Mutation(w, r, token, false) {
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
		if !optionalBody(&body) {
			return
		}
		analysis, err := svc.TriageStory(ctx, storyID, body.Force)
		respondLookup(analysis, err, "story not found")

	case rel == "pulse":
		if !method(http.MethodGet) {
			return
		}
		hours, err := queryPositiveInt(q.Get("hours"), 24, 168)
		if bad(err) {
			return
		}
		respond(svc.GetPulseSnapshot(ctx, hours, q.Get("category")))

	case rel == "packs":
		if !method(http.MethodGet) {
			return
		}
		packs, err := svc.ListSourcePacksWithStatus(ctx)
		if err != nil {
			writeError(w, 500, "intel packs unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"packs": packs, "count": len(packs)})

	case rel == "packs/activate":
		if !method(http.MethodPost) || !h.v2Mutation(w, r, token, true) {
			return
		}
		var body struct {
			PackIDs []string `json:"packIds"`
			Sync    bool     `json:"sync"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		respond(svc.ActivatePacks(ctx, body.PackIDs, body.Sync))

	case rel == "scorecards":
		if !method(http.MethodGet) {
			return
		}
		cards, err := svc.ListSourceScorecards(ctx)
		if err != nil {
			writeError(w, 500, "source scorecards unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"scorecards": cards, "count": len(cards)})

	case rel == "outcomes":
		if !method(http.MethodGet) {
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 50, 200)
		if bad(err) {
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
			var in worldintel.Stage2Config
			if !h.decodeMutation(w, r, token, true, 16*1024, &in) {
				return
			}
			respond(svc.SaveStage2Config(ctx, in))
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "directory":
		if !method(http.MethodGet) {
			return
		}
		filter, err := intelDirectoryFilter(q)
		if bad(err) {
			return
		}
		res, err := svc.ListDirectory(ctx, filter)
		if err != nil {
			writeError(w, 500, "feed directory unavailable")
			return
		}
		writeJSON(w, 200, res)

	case rel == "directory/toggle":
		var in struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		}
		if !method(http.MethodPost) || !h.decodeMutation(w, r, token, true, 16*1024, &in) {
			return
		}
		src, entry, err := svc.ToggleDirectoryEntry(ctx, in.ID, in.Enabled)
		if bad(err) {
			return
		}
		writeJSON(w, 200, map[string]any{"entry": entry, "source": src})

	case rel == "directory/bulk":
		var in struct {
			IDs     []string `json:"ids"`
			Enabled bool     `json:"enabled"`
		}
		if !method(http.MethodPost) || !h.decodeMutation(w, r, token, true, 16*1024, &in) {
			return
		}
		updated, err := svc.BulkToggleDirectory(ctx, in.IDs, in.Enabled)
		if bad(err) {
			return
		}
		writeJSON(w, 200, map[string]any{"updated": len(updated), "sources": updated})

	case rel == "match-markets":
		h.worldIntelMatchMarketsAPI(ctx, w, r, svc)

	case rel == "connectors/test":
		h.worldIntelConnectorTestAPI(ctx, w, r, token, svc)

	case rel == "translate":
		if !method(http.MethodPost) || !h.v2Mutation(w, r, token, false) {
			return
		}
		var req worldintel.TranslateRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		tr, err := svc.TranslateItem(ctx, req)
		respondLookup(tr, err, "headline not found")

	case rel == "stream":
		if !method(http.MethodGet) {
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

	serveModuleSSE(streamCtx, w, subCh, 15*time.Second, "snapshot", snapshot, func(evt worldintel.StreamEvent, send func(string, any) bool) bool { return send(evt.Type, evt) })
}

func toolGetWorldIntel(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	args := worldintel.BriefingQuery{Limit: 25}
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
	args := worldintel.PredictionFilter{Limit: 30}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.worldIntelService()
	if err != nil {
		return nil, err
	}
	if err := worldintel.ValidateListLimit(args.Limit); err != nil {
		return nil, err
	}
	return svc.ListPredictions(ctx, args)
}

func queryNonNegativeInt(raw string, maxVal int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v < 0 || v > maxVal {
		return 0, fmt.Errorf("parameter must be an integer between 0 and %d", maxVal)
	}
	return v, nil
}

func intelFlag(raw string) bool {
	return raw == "1" || strings.EqualFold(raw, "true")
}

func intelStoryFilter(q url.Values) (worldintel.StoryFilter, error) {
	limit, err := queryPositiveInt(q.Get("limit"), 100, worldintel.MaxListLimit)
	if err != nil {
		return worldintel.StoryFilter{}, err
	}
	hours, err := queryPositiveInt(q.Get("hours"), 72, worldintel.MaxLookbackHours)
	if err != nil {
		return worldintel.StoryFilter{}, err
	}
	minImp, err := queryNonNegativeInt(q.Get("minImportance"), 100)
	if err != nil {
		return worldintel.StoryFilter{}, err
	}
	minCred, err := queryNonNegativeInt(q.Get("minCredibility"), 100)
	if err != nil {
		return worldintel.StoryFilter{}, err
	}
	return worldintel.StoryFilter{
		Category:       q.Get("category"),
		Catalyst:       q.Get("catalyst"),
		Region:         q.Get("region"),
		Ticker:         q.Get("ticker"),
		Lane:           q.Get("lane"),
		Query:          q.Get("q"),
		MinImportance:  minImp,
		MinCredibility: minCred,
		ExcludeNoise:   intelFlag(q.Get("excludeNoise")),
		Hours:          hours,
		Lang:           q.Get("lang"),
		TranslateLang:  q.Get("translateLang"),
		Limit:          limit,
	}, nil
}

func intelDirectoryFilter(q url.Values) (worldintel.DirectoryFilter, error) {
	offset, err := queryNonNegativeInt(q.Get("offset"), math.MaxInt)
	if err != nil {
		return worldintel.DirectoryFilter{}, errors.New("offset must be a non-negative integer")
	}
	limit, err := queryPositiveInt(q.Get("limit"), 40, 100)
	if err != nil {
		return worldintel.DirectoryFilter{}, err
	}
	tier, err := queryNonNegativeInt(q.Get("tier"), 4)
	if err != nil {
		return worldintel.DirectoryFilter{}, errors.New("tier must be 0..4")
	}
	return worldintel.DirectoryFilter{
		Lang:        q.Get("lang"),
		Topic:       q.Get("topic"),
		Category:    q.Get("category"),
		Region:      q.Get("region"),
		Method:      q.Get("method"),
		Tier:        tier,
		Query:       q.Get("q"),
		EnabledOnly: intelFlag(strings.TrimSpace(q.Get("enabledOnly"))),
		Offset:      offset,
		Limit:       limit,
	}, nil
}
