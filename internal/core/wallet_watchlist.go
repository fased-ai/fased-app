package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/tasks"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func (s *Store) publishWatch(ctx context.Context, events []walletsvc.WatchedWalletCheckEvent) {
	auto, err := s.automationService()
	eng := s.loadedTasksEngine()
	for _, ev := range events {
		if eng != nil {
			if raw, e := json.Marshal(ev); e == nil {
				eng.Observe(ctx, tasks.Observation{Topic: "wallet.watch.activity", Source: "watch:" + ev.WalletID + ":" + ev.Direction + ":" + nonEmpty(ev.TxHash, "balance"), Timestamp: ev.CheckedAt, Payload: raw})
			}
		}
		if err != nil || auto == nil || !ev.AlertsEnabled {
			continue
		}
		meta, _ := json.Marshal(map[string]string{
			"watchId":   ev.WalletID,
			"chain":     ev.Chain,
			"address":   ev.Address,
			"direction": ev.Direction,
			"txHash":    ev.TxHash,
		})
		_, _ = auto.RecordNotification(ctx, automation.Notification{
			Source:       automation.SourceWallets,
			Category:     "watch",
			EventKey:     "watch",
			Kind:         automation.KindPrice,
			Severity:     automation.SeverityInfo,
			Title:        "Watched wallet activity · " + ev.Label,
			Body:         ev.Summary,
			ActionRoute:  "wallets/watch",
			ActionLabel:  "View",
			DedupeKey:    fmt.Sprintf("watch:%s:%s:%d", ev.WalletID, ev.Direction, ev.CheckedAt),
			MetadataJSON: string(meta),
		})
	}
}

// Only an empty body or {} may omit the selection, regardless of transport framing.
func watchCheckIDs(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil || len(body) == 0 {
		return nil, err == nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, _ := dec.Token(); start != json.Delim('{') || !utf8.Valid(body) || !json.Valid(body) {
		return nil, false
	}
	if !dec.More() {
		return nil, true
	}
	key, _ := dec.Token()
	var ids []string
	ok := key == "ids" && dec.Decode(&ids) == nil && ids != nil && !dec.More()
	return ids, ok
}

func (h *HTTPHandler) handleWalletWatchAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	funds := &h.store.funds
	status, failure := 200, 400
	var result any
	var err error
	id, child := strings.CutPrefix(rel, "watch/")
	switch {
	case rel == "watch" && r.Method == http.MethodGet:
		items, e := funds.ListWatchedWallets(ctx)
		if e != nil {
			writeError(w, 500, "watchlist unavailable")
			return
		}
		result = map[string]any{"items": items, "count": len(items)}
	case (rel == "watch" || id == "batch" || id == "check") && r.Method != http.MethodPost:
		writeError(w, 405, "method not allowed")
		return
	case rel == "watch":
		var req walletsvc.WatchedWalletInput
		if !h.decodeMutation(w, r, token, false, 16<<10, &req) {
			return
		}
		status = 201
		result, err = funds.AddWatchedWallet(ctx, req)
		result = map[string]any{"item": result}
	case rel == "watch/batch":
		var req walletsvc.WatchedWalletBatchRequest
		if !h.decodeMutation(w, r, token, false, 256<<10, &req) {
			return
		}
		result, err = funds.BatchImportWatchedWallets(ctx, req)
	case rel == "watch/check":
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		ids, ok := watchCheckIDs(w, r)
		if !ok {
			writeError(w, 400, "invalid JSON request")
			return
		}
		result, err = funds.CheckWatchedWallets(ctx, ids)
		if err != nil && err != walletsvc.ErrWatchSelection {
			failure = 500
		}
	case !child || id == "" || strings.Contains(id, "/"):
		writeError(w, 404, "not found")
		return
	case r.Method == http.MethodPatch:
		var patch walletsvc.WatchedWalletPatch
		if !h.decodeMutation(w, r, token, false, 16<<10, &patch) {
			return
		}
		result, err = funds.UpdateWatchedWallet(ctx, id, patch)
		result = map[string]any{"item": result}
	case r.Method == http.MethodDelete:
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		failure = 500
		result, err = funds.DeleteWatchedWallet(ctx, id)
		result = map[string]any{"removed": result}
	default:
		writeError(w, 405, "method not allowed")
		return
	}
	if err != nil {
		writeError(w, failure, err.Error())
		return
	}
	writeJSON(w, status, result)
}
