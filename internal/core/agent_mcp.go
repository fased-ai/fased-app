package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

const (
	mcpProtocolVersion = "2025-03-26"
	mcpMaxRequestBytes = 64 * 1024
)

var mcpReadTools = map[string]bool{
	"workspace_status":             true,
	"list_wallets":                 true,
	"get_wallet_balances":          true,
	"get_portfolio_summary":        true,
	"web_search":                   true,
	"fetch_web_page":               true,
	"get_token_price":              true,
	"get_swap_quote":               true,
	"list_tasks":                   true,
	"tasks_list":                   true,
	"tasks_runs":                   true,
	"tasks_rejection_trace":        true,
	"polymarket_rule_audit":        true,
	"run_news_event_study":         true,
	"tasks_libraries":              true,
	"tasks_reflections":            true,
	"tasks_lessons":                true,
	"search_memories":              true,
	"search_news":                  true,
	"list_strategies":              true,
	"get_market_candles":           true,
	"get_orderbook":                true,
	"get_footprint":                true,
	"get_macro_or_sec":             true,
	"get_market_points":            true,
	"get_cross_exchange_composite": true,
	"get_orderbook_heatmap":        true,
	"get_tpo_profile":              true,
	"get_options_gex":              true,
	"get_recorder_status":          true,
	"call_external_mcp_tool":       true,
	"get_world_intel":              true,
	"get_prediction_markets":       true,
	"list_event_triggers":          true,
	"list_notifications":           true,
	"list_lab_scripts":             true,
	"run_fasedscript_backtest":     true,
	"run_four_gate_validation":     true,
	"run_walk_forward":             true,
	"run_monte_carlo":              true,
	"optimize_strategy":            true,
	"list_desk_journal":            true,
	"analyze_journal":              true,
	"list_desk_lessons":            true,
	"get_sol_token_safety":         true,
	"get_execution_status":         true,
	"list_agent_vaults":            true,
	"get_cex_status":               true,
	"get_equities_status":          true,
	"get_options_chain":            true,
	"list_hub_packages":            true,
	"get_swarm_status":             true,
	"list_swarm_signals":           true,
	"cloud_status":                 true,
	"get_trade_state":              true,
	"list_watchlists":              true,
	"get_kill_switch_status":       true,
	"wen_mining_status":            true,
	"wen_mining_round":             true,
	"wen_mining_oracle_status":     true,
	"wen_mining_portfolio":         true,
	"wen_mining_preview":           true,
	"wen_mining_simulate":          true,
}

var mcpDraftTools = map[string]bool{
	"draft_task":             true,
	"draft_task_v2":          true,
	"draft_task_control":     true,
	"draft_kill_switch":      true,
	"draft_swap":             true,
	"draft_strategy":         true,
	"draft_lab_script":       true,
	"draft_event_trigger":    true,
	"save_desk_lesson":       true,
	"sync_world_intel":       true,
	"draft_cex_order":        true,
	"draft_equities_order":   true,
	"draft_hub_install":      true,
	"draft_swarm_signal":     true,
	"draft_trade_order":      true,
	"draft_live_trade_order": true,
	"draft_trade_modify":     true,
	"draft_trade_cancel":     true,
	"draft_position_close":   true,
	"draft_hl_leverage":      true,
	"edit_workflow_graph":    true,
}

type mcpResourceDescriptor struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

var mcpResources = []mcpResourceDescriptor{
	{
		URI:         "fased://workspace/status",
		Name:        "Workspace status",
		Description: "Deployment mode, connected AI providers, agent profiles, and non-custodial capability flags.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://wallets",
		Name:        "Public wallets",
		Description: "Configured watch wallets, public addresses, networks, and RPC endpoints.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://tasks",
		Name:        "Scheduled tasks",
		Description: "Configured agent tasks and recent bounded run outcomes.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://memories",
		Name:        "Workspace memories",
		Description: "Non-draft durable workspace rules and factual memories.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://strategies",
		Name:        "Trading strategies",
		Description: "Saved non-custodial strategies and paper trading definitions.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://market/watchlists",
		Name:        "Market watchlists",
		Description: "Saved market data watchlists and tracked instruments.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://market/recorder",
		Name:        "Perp Data Archiver",
		Description: "Opt-in 24/7 local SQLite perp market archiver status, tracked symbols, daily partitions, row counts, and disk usage.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://market/composite",
		Name:        "Cross-exchange orderflow composite",
		Description: "Live USD-normalized BTC composite CVD, OI-weighted funding rate, total Open Interest, and forced liquidations across venues.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://market/options",
		Name:        "Deribit options GEX and IV",
		Description: "Live free-public BTC Deribit options Call Wall, Put Wall, Gamma Flip, Max Pain, ATM IV, 25-delta Skew, and expiry term structure.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://mcp/clients",
		Name:        "External MCP clients",
		Description: "Configured external MCP client servers, read-only policy flags, and discovered tool schemas.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://intel/events",
		Name:        "World intelligence events",
		Description: "Recent geo-tagged global news, macro, seismic, and prediction-market intelligence (tagged untrusted=true).",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://automation/triggers",
		Name:        "Automation triggers",
		Description: "Configured event-driven triggers and current pause/kill-switch state.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://lab/scripts",
		Name:        "FasedScript library",
		Description: "Built-in and custom FasedScript indicator/strategy definitions and tunable input bounds.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://cex/status",
		Name:        "Stage 5 CEX router status",
		Description: "Compile-time mainnet lock, supported CEX venues, non-secret trade-only credentials, and paper/sandbox orders.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://equities/status",
		Name:        "Stage 5 Equities router status",
		Description: "Compile-time live lock, Alpaca Paper / IBKR DU* Paper origins, and paper/OCC option order log.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://hub/packages",
		Name:        "Community Hub packages",
		Description: "Ed25519-verified Community Hub artifacts and declarative WEN SAT hold metadata.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://swarm/status",
		Name:        "Swarm network status",
		Description: "Opt-in Fased Network Swarm configuration, peers, and verified A2A signals.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://trade/state",
		Name:        "Unified trade engine state",
		Description: "Active multi-strategy trade plans (Bracket, Trailing ATR, Grid, DCA, TWAP), global kill switch, and risk policy.",
		MimeType:    "application/json",
	},
}

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func mcpToolDefinitions() []map[string]any {
	entries := agentV2ToolRegistry()
	out := make([]map[string]any, 0, len(mcpReadTools)+len(mcpDraftTools))
	for _, entry := range entries {
		name := entry.spec.Name
		if !mcpReadTools[name] && !mcpDraftTools[name] {
			continue
		}
		out = append(out, map[string]any{
			"name":        name,
			"description": entry.spec.Description,
			"inputSchema": entry.spec.Parameters,
		})
	}
	return out
}

func writeMCPRPCResult(w http.ResponseWriter, id any, result any) {
	writeJSON(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func writeMCPRPCError(w http.ResponseWriter, id any, code int, msg string) {
	writeJSON(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

func (h *HTTPHandler) mcpAPI(w http.ResponseWriter, r *http.Request, token string) {
	switch r.Method {
	case http.MethodGet:
		tools := mcpToolDefinitions()
		writeJSON(w, http.StatusOK, map[string]any{
			"name":            "fased-mcp",
			"version":         Version,
			"protocolVersion": mcpProtocolVersion,
			"scopes":          []string{"read", "draft"},
			"endpoint":        "/api/v1/mcp",
			"toolCount":       len(tools),
			"resourceCount":   len(mcpResources),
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

		r.Body = http.MaxBytesReader(w, r.Body, mcpMaxRequestBytes)
		defer r.Body.Close()
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			writeMCPRPCError(w, nil, -32700, "invalid JSON-RPC payload")
			return
		}
		var req mcpRPCRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeMCPRPCError(w, nil, -32700, "parse error")
			return
		}
		if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
			writeMCPRPCError(w, req.ID, -32600, "invalid JSON-RPC 2.0 request")
			return
		}

		switch req.Method {
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return

		case "ping":
			writeMCPRPCResult(w, req.ID, map[string]any{})
			return

		case "initialize":
			writeMCPRPCResult(w, req.ID, map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities": map[string]any{
					"tools":     map[string]any{"listChanged": false},
					"resources": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "fased-mcp",
					"version": Version,
				},
			})
			return

		case "tools/list":
			writeMCPRPCResult(w, req.ID, map[string]any{
				"tools": mcpToolDefinitions(),
			})
			return

		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if len(req.Params) == 0 || json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.Name) == "" {
				writeMCPRPCError(w, req.ID, -32602, "tools/call requires a valid tool name")
				return
			}
			isRead := mcpReadTools[params.Name]
			isDraft := mcpDraftTools[params.Name]
			if !isRead && !isDraft {
				writeMCPRPCError(w, req.ID, -32602, "tool not exposed over scoped MCP")
				return
			}
			if isDraft {
				if scopes := mcpScopesFromContext(r.Context()); scopes != nil && !scopes["draft"] {
					writeMCPRPCError(w, req.ID, -32001, "MCP token lacks required 'draft' scope")
					return
				}
			}
			entry, known := lookupAgentV2Tool(params.Name)
			if !known || entry.execute == nil {
				writeMCPRPCError(w, req.ID, -32602, "tool unavailable")
				return
			}
			args := params.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			profileID := defaultMCPProfileID(r.Context(), h.store)
			callCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			defer cancel()
			if isDraft {
				if entry.preview == nil {
					writeMCPRPCError(w, req.ID, -32602, "draft tool requires approval handler")
					return
				}
				draft, prevErr := entry.preview(callCtx, h.store, profileID, args)
				if prevErr != nil {
					writeMCPRPCResult(w, req.ID, map[string]any{
						"isError": true,
						"content": []map[string]any{
							{"type": "text", "text": encodeToolResultJSON(map[string]any{"error": prevErr.Error()})},
						},
					})
					return
				}
				ap, thread, apErr := queueMCPToolApproval(callCtx, h.store, profileID, params.Name, args, draft)
				if apErr != nil {
					writeMCPRPCError(w, req.ID, -32603, "failed to queue approval: "+apErr.Error())
					return
				}
				// Always treat external MCP drafts as tainted: never emit 1-click Telegram approve buttons.
				h.store.MarkApprovalTainted(callCtx, ap.ID)
				h.store.notifyApprovalRequired(callCtx, ap.ID, "Approval required: "+ap.Title, ap.Summary, allowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, true))
				res := map[string]any{
					"status":     "awaiting_approval",
					"executed":   false,
					"approvalId": ap.ID,
					"threadId":   thread.ID,
					"toolName":   params.Name,
					"title":      ap.Title,
					"summary":    ap.Summary,
				}
				writeMCPRPCResult(w, req.ID, map[string]any{
					"isError": false,
					"content": []map[string]any{
						{"type": "text", "text": encodeToolResultJSON(res)},
					},
				})
				return
			}
			res, execErr := entry.execute(callCtx, h.store, profileID, args)
			if execErr != nil {
				writeMCPRPCResult(w, req.ID, map[string]any{
					"isError": true,
					"content": []map[string]any{
						{"type": "text", "text": encodeToolResultJSON(map[string]any{"error": execErr.Error()})},
					},
				})
				return
			}
			writeMCPRPCResult(w, req.ID, map[string]any{
				"isError": false,
				"content": []map[string]any{
					{"type": "text", "text": encodeToolResultJSON(res)},
				},
			})
			return

		case "resources/list":
			writeMCPRPCResult(w, req.ID, map[string]any{
				"resources": mcpResources,
			})
			return

		case "resources/read":
			var params struct {
				URI string `json:"uri"`
			}
			if len(req.Params) == 0 || json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.URI) == "" {
				writeMCPRPCError(w, req.ID, -32602, "resources/read requires a valid uri")
				return
			}
			payload, err := readMCPResource(r.Context(), h.store, strings.TrimSpace(params.URI))
			if err != nil {
				writeMCPRPCError(w, req.ID, -32602, err.Error())
				return
			}
			encoded, err := json.Marshal(payload)
			if err != nil {
				writeMCPRPCError(w, req.ID, -32603, "resource encoding failed")
				return
			}
			writeMCPRPCResult(w, req.ID, map[string]any{
				"contents": []map[string]any{
					{
						"uri":      strings.TrimSpace(params.URI),
						"mimeType": "application/json",
						"text":     string(encoded),
					},
				},
			})
			return

		default:
			writeMCPRPCError(w, req.ID, -32601, "unsupported MCP method")
			return
		}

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

func queueMCPToolApproval(ctx context.Context, s *Store, profileID, toolName string, rawArgs json.RawMessage, draft approvalDraft) (AgentApproval, AgentThread, error) {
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
	callID, err := randomToken()
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	tc, err := s.CreateToolCall(ctx, AgentToolCall{
		ThreadID:  th.ID,
		MessageID: msg.ID,
		CallID:    "mcp_" + callID,
		ToolName:  toolName,
		Tier:      toolTierAction,
		ArgsJSON:  string(rawArgs),
		Status:    "awaiting_approval",
	})
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	ap, err := s.CreateApproval(ctx, AgentApproval{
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

func defaultMCPProfileID(ctx context.Context, s *Store) string {
	if s == nil {
		return "operator"
	}
	if profiles, err := s.ListAgentProfiles(ctx); err == nil && len(profiles) > 0 {
		for _, p := range profiles {
			if p.ID == "operator" {
				return p.ID
			}
		}
		return profiles[0].ID
	}
	return "operator"
}

func isUntrustedMCPResource(uri string) bool {
	switch strings.TrimSpace(uri) {
	case "fased://intel/events",
		"fased://hub/packages",
		"fased://tasks",
		"fased://memories",
		"fased://strategies",
		"fased://lab/scripts",
		"fased://market/watchlists",
		"fased://automation/triggers",
		"fased://swarm/status":
		return true
	default:
		return false
	}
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
		rows, err := s.SearchMemories(ctx, "", "", 50)
		if err != nil {
			return nil, err
		}
		filtered := make([]AgentV2Memory, 0, len(rows))
		for _, m := range rows {
			if isV2DraftScope(m.Scope) {
				continue
			}
			filtered = append(filtered, m)
		}
		return map[string]any{"memories": filtered, "count": len(filtered)}, nil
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
	case "fased://market/options":
		return toolGetOptionsGEX(ctx, s, "", []byte(`{"base":"BTC","expiry":"all"}`))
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
	case "fased://cex/status":
		return toolGetCEXStatus(ctx, s, "", []byte(`{}`))
	case "fased://equities/status":
		return toolGetEquitiesStatus(ctx, s, "", []byte(`{}`))
	case "fased://hub/packages":
		return toolListHubPackages(ctx, s, "", []byte(`{}`))
	case "fased://swarm/status":
		return toolGetSwarmStatus(ctx, s, "", []byte(`{}`))
	case "fased://trade/state":
		return toolGetTradeState(ctx, s, "", []byte(`{}`))
	default:
		return nil, errors.New("unknown MCP resource uri")
	}
}
