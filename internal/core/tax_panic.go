package core

import (
	"fmt"
	"net/http"
)

func (h *HTTPHandler) handleTaxExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	raw, info, err := h.store.journalSources().BuildTaxExportCSV(ctx, r.URL.Query().Get("format"), r.URL.Query().Get("cluster"))
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if info.Partial {
		w.Header().Set("X-Fased-Partial", "true")
	}
	if r.URL.Query().Get("envelope") == "json" {
		writeJSON(w, 200, map[string]any{"filename": info.Filename, "partial": info.Partial, "csv": string(raw)})
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, info.Filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)

}
