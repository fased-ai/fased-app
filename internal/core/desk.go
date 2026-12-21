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
			items, err := svc.ListJournalFiltered(ctx, desk.JournalFilter{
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
			writeJSON(w, 200, map[string]any{"journal": items, "count": len(items)})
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

	case strings.HasPrefix(rel, "journal/") && !strings.Contains(strings.TrimPrefix(rel, "journal/"), "/"):
		id := strings.TrimPrefix(rel, "journal/")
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
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 50, 100)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			items, err := svc.ListLessons(ctx, limit)
			if err != nil {
				writeError(w, 500, "trading lessons unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"lessons": items, "count": len(items)})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in desk.LessonInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			saved, err := svc.SaveLesson(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "lessons/") && !strings.Contains(strings.TrimPrefix(rel, "lessons/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "lessons/")
		deleted, err := svc.DeleteLesson(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "lesson not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	case rel == "ideas":
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 100, 500)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			items, err := svc.ListIdeas(ctx, q.Get("status"), q.Get("symbol"), limit)
			if err != nil {
				writeError(w, 500, "trade ideas unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"ideas": items, "count": len(items)})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in desk.IdeaInput
			if !httpapi.DecodeStrictJSON(w, r, 1024*1024, &in) {
				return
			}
			saved, err := svc.SaveIdea(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "ideas/") && !strings.Contains(strings.TrimPrefix(rel, "ideas/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "ideas/")
		deleted, err := svc.DeleteIdea(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "idea not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	default:
		writeError(w, 404, "unknown journal operation")
	}
}

func toolListDeskJournal(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Symbol  string `json:"symbol"`
		Outcome string `json:"outcome"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.deskService()
	if err != nil {
		return nil, err
	}
	items, err := svc.ListJournal(ctx, args.Symbol, args.Outcome, args.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"journal": items, "count": len(items)}, nil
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
			return rt.client, nil
		},
	}
}
