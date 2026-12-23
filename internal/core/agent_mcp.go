package core

import (
	"context"
	"errors"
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

func readMCPResource(ctx context.Context, s *Store, uri string) (any, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	switch uri {
	case "fased://memories":
		rows, err := s.Memory.SharedSearch(ctx, "", "", 50)
		if err != nil {
			return nil, err
		}
		return map[string]any{"memories": rows, "count": len(rows)}, nil
	case "fased://market/watchlists":
		svc, err := s.marketDataService()
		if err != nil {
			return nil, err
		}
		lists, err := svc.ListWatchlists(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"watchlists": lists, "count": len(lists)}, nil
	case "fased://mcp/clients":
		svc, err := s.mcpClientService()
		if err != nil {
			return nil, err
		}
		clients, err := svc.ListServers(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"clients": clients, "count": len(clients)}, nil
	case "fased://intel/events":
		svc, err := s.worldIntelService()
		if err != nil {
			return nil, err
		}
		return svc.EventResource(ctx)
	default:
		return s.mcpHost().ReadToolResource(ctx, uri)
	}
}
