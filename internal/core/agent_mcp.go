package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/auth"
)

func (h *HTTPHandler) mcpAPI(w http.ResponseWriter, r *http.Request, token string) {
	switch r.Method {
	case http.MethodGet:
		tools := agents.ToolDefinitions(r.Context(), agentV2ToolSpecs())
		var scopes []string
		count := 0
		if agents.HasScope(r.Context(), "read") {
			scopes = append(scopes, "read")
			count = len(agents.Resources)
		}
		if agents.HasScope(r.Context(), "draft") {
			scopes = append(scopes, "draft")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"name":            "fased-mcp",
			"version":         Version,
			"protocolVersion": agents.MCPProtocolVersion,
			"scopes":          scopes,
			"endpoint":        "/api/v1/mcp",
			"toolCount":       len(tools),
			"resourceCount":   count,
		})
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

func ensureMCPApprovalThread(ctx context.Context, s *Store, profileID string) (AgentThread, error) {
	v2, err := s.ensureAgentV2(ctx)
	if err != nil {
		return AgentThread{}, err
	}
	profileID = s.validProfileOrDefault(ctx, profileID)
	var existingID string
	err = v2.db.QueryRowContext(ctx, `
SELECT id FROM threads
WHERE profile_id=? AND source_kind='mcp' AND source_ref='mcp-approvals' AND archived=0
ORDER BY updated_at DESC LIMIT 1`, profileID).Scan(&existingID)
	if err == nil && existingID != "" {
		return s.getThreadRow(ctx, v2, existingID)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AgentThread{}, err
	}
	th, err := s.CreateThread(ctx, profileID, "MCP Approvals", "", "")
	if err != nil {
		return AgentThread{}, err
	}
	if _, err := v2.db.ExecContext(ctx, `UPDATE threads SET source_kind='mcp', source_ref='mcp-approvals' WHERE id=?`, th.ID); err != nil {
		return AgentThread{}, err
	}
	th.SourceKind = "mcp"
	th.SourceRef = "mcp-approvals"
	return th, nil
}

func queueMCPToolApproval(ctx context.Context, s *Store, profileID, toolName string, rawArgs json.RawMessage, draft agents.Draft) (AgentApproval, AgentThread, error) {
	th, err := ensureMCPApprovalThread(ctx, s, profileID)
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	if v2, vErr := s.ensureAgentV2(ctx); vErr == nil {
		var pendingCount int
		if v2.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM approvals WHERE thread_id=? AND status='pending'`, th.ID).Scan(&pendingCount) == nil && pendingCount >= 5 {
			return AgentApproval{}, AgentThread{}, errors.New("pending MCP approval queue full (max 5); resolve existing items in Fased UI first")
		}
	}
	msg, err := s.AppendMessage(ctx, AgentV2Message{
		ThreadID: th.ID,
		Role:     "assistant",
		Content:  draft.Summary,
		Status:   "awaiting_approval",
	})
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	callID, err := auth.RandomToken()
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	tc, err := s.CreateToolCall(ctx, AgentToolCall{
		ThreadID:  th.ID,
		MessageID: msg.ID,
		CallID:    "mcp_" + callID,
		ToolName:  toolName,
		Tier:      agents.ToolTierAction,
		ArgsJSON:  string(rawArgs),
		Status:    "awaiting_approval",
	})
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	ap, err := s.CreateApproval(ctx, AgentApproval{
		Tainted:     true,
		ThreadID:    th.ID,
		MessageID:   msg.ID,
		ToolCallID:  tc.ID,
		ToolName:    toolName,
		Title:       draft.Title,
		Summary:     draft.Summary,
		PayloadJSON: draft.PayloadJSON,
		Status:      "pending",
	})
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	return ap, th, nil
}

func readMCPResource(ctx context.Context, s *Store, uri string) (any, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	switch uri {
	case "fased://workspace/status":
		return toolWorkspaceStatus(ctx, s, "", json.RawMessage(`{}`))
	case "fased://wallets":
		return toolListWallets(ctx, s, "", json.RawMessage(`{}`))
	case "fased://tasks":
		return toolListTasks(ctx, s, "", json.RawMessage(`{}`))
	case "fased://memories":
		rows, err := s.Memory.SharedSearch(ctx, "", "", 50)
		if err != nil {
			return nil, err
		}
		return map[string]any{"memories": rows, "count": len(rows)}, nil
	case "fased://strategies":
		return toolListStrategies(ctx, s, "", json.RawMessage(`{}`))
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
	case "fased://market/recorder":
		return toolGetRecorderStatus(ctx, s, "", []byte(`{}`))
	case "fased://market/composite":
		return toolGetCrossExchangeComposite(ctx, s, "", []byte(`{"base":"BTC","windowSec":3600}`))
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
		summary, err := svc.GetMapSummary(ctx, "", 0, 72)
		if err != nil {
			return nil, err
		}
		return map[string]any{"events": summary.Events, "clusters": summary.Clusters, "regionCounts": summary.RegionCounts, "count": len(summary.Events), "untrusted": true}, nil
	case "fased://automation/triggers":
		return toolListEventTriggers(ctx, s, "", []byte(`{}`))
	case "fased://lab/scripts":
		return toolListLabScripts(ctx, s, "", []byte(`{}`))
	case "fased://hub/packages":
		return toolListHubPackages(ctx, s, "", []byte(`{}`))
	case "fased://trade/state":
		return toolGetTradeState(ctx, s, "", []byte(`{}`))
	default:
		return nil, errors.New("unknown MCP resource uri")
	}
}
