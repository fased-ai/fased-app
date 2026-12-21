package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/httpapi"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func (s *Store) resolveWatchRPCEndpoint(pluginID, fallback string) string {
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil || doc == nil {
		return fallback
	}
	for _, rec := range doc.Plugins {
		if rec.ID != pluginID {
			continue
		}
		if strings.TrimSpace(rec.Endpoint) != "" {
			return strings.TrimSpace(rec.Endpoint)
		}
	}
	return fallback
}

func (s *Store) publishWatch(ctx context.Context, list []walletsvc.WatchedWallet, events []walletsvc.WatchedWalletCheckEvent) {
	if len(events) > 0 {
		if autoSvc, aErr := s.automationService(); aErr == nil && autoSvc != nil {
			byID := map[string]walletsvc.WatchedWallet{}
			for _, w := range list {
				byID[w.ID] = w
			}
			for _, ev := range events {
				if w, ok := byID[ev.WalletID]; ok && w.AlertsEnabled {
					metaRaw, _ := json.Marshal(map[string]any{
						"watchId":   ev.WalletID,
						"chain":     ev.Chain,
						"address":   ev.Address,
						"direction": ev.Direction,
						"txHash":    ev.TxHash,
					})
					_, _ = autoSvc.RecordNotification(ctx, automation.Notification{
						Source:       automation.SourceWallets,
						Category:     "watch",
						EventKey:     "watch",
						Kind:         automation.KindPrice,
						Severity:     automation.SeverityInfo,
						Tone:         "info",
						Title:        fmt.Sprintf("Watched wallet activity · %s", ev.Label),
						Body:         ev.Summary,
						ActionRoute:  "wallets/watch",
						ActionLabel:  "View",
						DedupeKey:    fmt.Sprintf("watch:%s:%s:%d", ev.WalletID, ev.Direction, ev.CheckedAt),
						MetadataJSON: string(metaRaw),
					})
				}
			}
		}
		if taskEng := s.loadedTasksEngine(); taskEng != nil {
			for _, ev := range events {
				if rawEv, mErr := json.Marshal(ev); mErr == nil {
					taskEng.EmitEvent(ctx, "wallet.watch.activity", string(rawEv))
				}
			}
		}
	}

}
func (h *HTTPHandler) handleWalletWatchAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	switch {
	case rel == "watch":
		switch r.Method {
		case http.MethodGet:
			items, err := h.store.funds.ListWatchedWallets(ctx)
			if err != nil {
				writeError(w, 500, "watchlist unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"items": items, "count": len(items)})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			var req walletsvc.WatchedWalletInput
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return
			}
			created, err := h.store.funds.AddWatchedWallet(ctx, req)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 201, map[string]any{"item": created})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "watch/batch":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req walletsvc.WatchedWalletBatchRequest
		if !httpapi.DecodeStrictJSON(w, r, 256*1024, &req) {
			return
		}
		res, err := h.store.funds.BatchImportWatchedWallets(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "watch/check":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req struct {
			IDs []string `json:"ids,omitempty"`
		}
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return
			}
		}
		res, err := h.store.funds.CheckWatchedWallets(ctx, req.IDs)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case strings.HasPrefix(rel, "watch/"):
		id := strings.TrimPrefix(rel, "watch/")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, 404, "not found")
			return
		}
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			var patch walletsvc.WatchedWalletPatch
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &patch) {
				return
			}
			updated, err := h.store.funds.UpdateWatchedWallet(ctx, id, patch)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"item": updated})
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			removed, err := h.store.funds.DeleteWatchedWallet(ctx, id)
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"removed": removed})
		default:
			writeError(w, 405, "method not allowed")
		}

	default:
		writeError(w, 404, "not found")
	}
}
