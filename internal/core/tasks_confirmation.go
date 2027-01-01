package core

import (
	"context"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"net/http"
)

func (c taskHTTP) confirmation(ctx context.Context) {
	if c.r.Method == http.MethodGet {
		strict, err := c.eng.StrictConfirmation(ctx)
		if err != nil {
			writeError(c.w, 503, "confirmation settings unavailable")
			return
		}
		mode := "standard"
		if strict {
			mode = "strict"
		}
		writeJSON(c.w, 200, map[string]string{"mode": mode})
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if !c.method(http.MethodPut) || !httpapi.DecodeStrictJSON(c.w, c.r, 1024, &body) {
		return
	}
	if body.Mode == "standard" {
		if _, ok := c.h.requireStepUpCtx(c.w, c.r, c.token, "task-activate", "confirmation-standard"); !ok {
			return
		}
	}
	writeInputResult(c.w, 200, body, c.eng.SetConfirmation(ctx, body.Mode))
}
