package core

import (
	"github.com/fased-ai/fased-app/internal/agents"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/httpapi"
)

func (h *HTTPHandler) mcpAPIWithScopedToken(w http.ResponseWriter, r *http.Request) {
	// Dedicated MCP tokens are strictly non-browser Bearer credentials confined to /api/v1/mcp.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeError(w, http.StatusForbidden, "browser requests cannot use MCP bearer tokens")
		return
	}
	if r.Method == http.MethodGet {
		h.mcpAPI(w, r, "")
		return
	}
	// Delegate JSON-RPC execution directly without requiring owner session token.
	rCopy := r.Clone(r.Context())
	rCopy.Header = r.Header.Clone()
	rCopy.Header.Del("Origin")
	h.mcpAPI(w, rCopy, mcpScopedSessionSentinel)
}

const mcpScopedSessionSentinel = "__fased_mcp_scoped_token__"

func (h *HTTPHandler) mcpTokensAPI(w http.ResponseWriter, r *http.Request, token string) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/mcp/tokens"), "/")
	switch {
	case rel == "" && r.Method == http.MethodGet:
		list, err := h.store.Tokens.ListMCPTokens(r.Context())
		if err != nil {
			writeError(w, 500, "MCP tokens unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"tokens": list, "count": len(list)})
	case rel == "" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		if !h.allowAuthRate(r, "mcp-tokens", 10) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		var req agents.TokenRequest
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
			return
		}
		fullTok, view, err := h.store.Tokens.Issue(r.Context(), req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"token": fullTok, "meta": view})
	case rel != "" && !strings.Contains(rel, "/") && r.Method == http.MethodDelete:
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		revoked, err := h.store.Tokens.RevokeMCPToken(r.Context(), rel)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		if !revoked {
			writeError(w, 404, "MCP token not found")
			return
		}
		writeJSON(w, 200, map[string]any{"revoked": true, "id": rel})
	default:
		writeError(w, 405, "method not allowed")
	}
}
