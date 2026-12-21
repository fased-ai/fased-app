package core

import (
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/wallets"
)

func (h *HTTPHandler) handleAddressBookAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	switch {
	case rel == "address-book":
		switch r.Method {
		case http.MethodGet:
			list, err := h.store.funds.ListAddressBook(ctx)
			if err != nil {
				writeError(w, 500, "address book unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"entries": list, "count": len(list)})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in wallets.AddressBookEntry
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			saved, err := h.store.funds.UpsertAddressBookEntry(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 201, map[string]any{"entry": saved})
		default:
			writeError(w, 405, "method not allowed")
		}
	case rel == "address-book/check":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var in struct {
			Address string `json:"address"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		chk, err := h.store.funds.CheckAddressPoisoning(ctx, in.Address)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, chk)
	case strings.HasPrefix(rel, "address-book/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "address-book/")
		if err := h.store.funds.DeleteAddressBookEntry(ctx, id); err != nil {
			writeError(w, 404, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
	default:
		writeError(w, 404, "not found")
	}
}
