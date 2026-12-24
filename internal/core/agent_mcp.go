package core

import (
	"context"
	"mime"
	"net/http"
	"strings"
)

func (h *HTTPHandler) mcpAPI(w http.ResponseWriter, r *http.Request, token string) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, h.store.mcpHost().Discovery(r.Context()))
		return

	case http.MethodPost:
		if !h.allowRate(r, "mcp", 60) {
			writeError(w, http.StatusTooManyRequests, ErrRateLimited.Error())
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "JSON content type required")
			return
		}
		origin := r.Header.Get("Origin")
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		if token == mcpScopedSessionSentinel {
			// Already authenticated via dedicated read/draft-scoped MCP bearer token.
		} else if origin != "" || authHeader == "" {
			if !h.origins[origin] {
				writeError(w, http.StatusForbidden, "same-origin request required")
				return
			}
			if !h.csrf(w, r, token) {
				return
			}
		} else {
			if h.instanceLocation == "local" {
				if !h.checkLoopbackPeerUID(r, false) {
					writeError(w, http.StatusForbidden, "local loopback peer identity required")
					return
				}
			} else if h.instanceLocation == "remote" {
				if !strings.HasPrefix(authHeader, "Bearer ") || r.Header.Get("Sec-Fetch-Site") != "" || !h.ownerSession(r, token) {
					writeError(w, http.StatusForbidden, "owner Bearer authorization required for remote MCP")
					return
				}
			} else {
				writeError(w, http.StatusForbidden, "local loopback peer identity required")
				return
			}
		}

		h.store.mcpHost().ServeMCP(w, r)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func mcpProjections(s *Store) map[string]func(context.Context) (any, error) {
	return map[string]func(context.Context) (any, error){
		"fased://memories": s.Memory.SharedResource,
		"fased://market/watchlists": func(ctx context.Context) (any, error) {
			return toolListWatchlists(ctx, s, "", nil)
		},
		"fased://mcp/clients": func(ctx context.Context) (any, error) {
			svc, err := s.mcpClientService()
			if err != nil {
				return nil, err
			}
			return svc.ClientListing(ctx)
		},
		"fased://intel/events": func(ctx context.Context) (any, error) {
			svc, err := s.worldIntelService()
			if err != nil {
				return nil, err
			}
			return svc.EventResource(ctx)
		},
	}
}
