package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/predictions"
)

func (s *Store) deskService() (*desk.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.deskSvc.get(s, s.openDeskService)
}

func (s *Store) openDeskService(in serviceInputs) (*desk.Service, error) {
	return desk.NewService(desk.Config{
		DataDir: in.dir,
		Now:     in.now,
	})
}

func (h *HTTPHandler) deskAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "desk", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.deskService()
	if err != nil {
		writeError(w, 500, "journal service unavailable")
		return
	}

	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/desk/"), "/")
	kind, id, hasID := strings.Cut(rel, "/")
	singleID := hasID && !strings.Contains(id, "/")
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	switch {
	case rel == "journal":
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 250, 2500)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			page, err := svc.JournalPage(ctx, desk.JournalFilter{
				Symbol:  q.Get("symbol"),
				Outcome: q.Get("outcome"),
				Source:  q.Get("source"), Mode: q.Get("mode"),
				Tag:   q.Get("tag"),
				Limit: limit,
			})
			if err != nil {
				writeError(w, 500, "trade journal unavailable")
				return
			}
			writeJSON(w, 200, page)
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in desk.JournalCreateInput
			if !httpapi.DecodeStrictJSON(w, r, 1024*1024, &in) {
				return
			}
			entry, err := svc.CreateJournalEntry(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 201, map[string]any{"entry": entry})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "journal/import":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in desk.JournalImportInput
		if !httpapi.DecodeStrictJSON(w, r, 1024*1024, &in) {
			return
		}
		res, iErr := svc.ImportJournalCSV(ctx, in)
		if iErr != nil {
			writeError(w, 400, iErr.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "journal/sync":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		syncRes, sErr := h.store.journalSources().Sync(ctx, svc)
		if sErr != nil {
			writeError(w, 500, sErr.Error())
			return
		}
		writeJSON(w, 200, syncRes)

	case kind == "journal" && singleID:
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in desk.JournalAnnotateInput
			if !httpapi.DecodeStrictJSON(w, r, 1024*1024, &in) {
				return
			}
			updated, uErr := svc.AnnotateJournalEntry(ctx, id, in)
			if uErr != nil {
				if errors.Is(uErr, desk.ErrNotFound) {
					writeError(w, 404, "journal entry not found")
					return
				}
				writeError(w, 400, uErr.Error())
				return
			}
			writeJSON(w, 200, updated)
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			if dErr := svc.DeleteJournalEntry(ctx, id); dErr != nil {
				if errors.Is(dErr, desk.ErrNotFound) {
					writeError(w, 404, "journal entry not found")
					return
				}
				writeError(w, 400, dErr.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "lessons":
		deskCollection(ctx, h, w, r, token, rel, svc.ListLessons, svc.SaveLesson)
	case rel == "ideas":
		deskCollection(ctx, h, w, r, token, rel, func(ctx context.Context, limit int) ([]desk.IdeaRecord, error) {
			return svc.ListIdeas(ctx, q.Get("status"), q.Get("symbol"), limit)
		}, svc.SaveIdea)
	case singleID && (kind == "lessons" || kind == "ideas"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		remove, missing := svc.DeleteLesson, "lesson not found"
		if kind == "ideas" {
			remove, missing = svc.DeleteIdea, "idea not found"
		}
		deleted, err := remove(ctx, id)
		switch {
		case err != nil:
			writeError(w, 400, err.Error())
		case !deleted:
			writeError(w, 404, missing)
		default:
			writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
		}
	default:
		writeError(w, 404, "unknown journal operation")
	}
}

func deskCollection[Input, Record any](
	ctx context.Context, h *HTTPHandler, w http.ResponseWriter, r *http.Request, token, kind string,
	list func(context.Context, int) ([]Record, error),
	save func(context.Context, Input) (Record, error),
) {
	defaultLimit, maxLimit, maxBytes := 50, 100, int64(64<<10)
	unavailable := "trading lessons unavailable"
	if kind == "ideas" {
		defaultLimit, maxLimit, maxBytes = 100, 500, 1<<20
		unavailable = "trade ideas unavailable"
	}
	switch r.Method {
	case http.MethodGet:
		limit, err := queryPositiveInt(r.URL.Query().Get("limit"), defaultLimit, maxLimit)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		items, err := list(ctx, limit)
		if err != nil {
			writeError(w, 500, unavailable)
			return
		}
		writeJSON(w, 200, map[string]any{kind: items, "count": len(items)})
	case http.MethodPut:
		var in Input
		if !h.v2Mutation(w, r, token, true) || !httpapi.DecodeStrictJSON(w, r, maxBytes, &in) {
			return
		}
		saved, err := save(ctx, in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, saved)
	default:
		writeError(w, 405, "method not allowed")
	}
}

func journalTool[T any](read func(*desk.Service, context.Context, desk.JournalFilter) (T, error)) func(context.Context, *Store, string, json.RawMessage) (any, error) {
	return func(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
		var args desk.JournalFilter
		if err := decodeToolArgs(rawArgs, &args); err != nil {
			return nil, err
		}
		svc, err := s.deskService()
		if err != nil {
			return nil, err
		}
		return read(svc, ctx, args)
	}
}

func toolListDeskLessons(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Limit int `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.deskService()
	if err != nil {
		return nil, err
	}
	items, err := svc.ListLessons(ctx, args.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"lessons": items, "count": len(items)}, nil
}

func (s *Store) journalSources() *desk.Sources {
	return &desk.Sources{
		Now:                    s.now,
		TradeService:           s.tradeService,
		Accounts:               s.accounts,
		DeskService:            s.deskService,
		Hl:                     &s.hl,
		Lt:                     &s.lt,
		MarketDataService:      s.marketDataService,
		CustodyBackend:         s.custodyBackend,
		SolTokens:              s.solTokens,
		PredictionTargets:      s.funds.PredictionTargets,
		FetchVenueAccountFills: s.FetchVenueAccountFills,
		Fixture:                func(network string) bool { return s.providerFixture && s.stage4HyperliquidClient(network) == nil },
		Predictions: func() (*predictions.PolymarketClient, error) {
			rt, err := s.predictionsService()
			if err != nil || rt == nil {
				return nil, err
			}
			return rt.Client, nil
		},
	}
}
