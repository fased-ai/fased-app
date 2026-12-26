package agents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	MCPProtocolVersion = "2025-03-26"
	MCPMaxRequestBytes = 64 * 1024
)

var MCPReadTools = map[string]bool{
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
	"list_hub_packages":            true,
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

var MCPDraftTools = map[string]bool{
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
	"draft_hub_install":      true,
	"draft_trade_order":      true,
	"draft_live_trade_order": true,
	"draft_trade_modify":     true,
	"draft_trade_cancel":     true,
	"draft_position_close":   true,
	"draft_hl_leverage":      true,
	"edit_workflow_graph":    true,
}

type mcpResourceDescriptor struct {
	tool        string
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

var Resources = []mcpResourceDescriptor{
	{
		URI: "fased://workspace/status", tool: "workspace_status",
		Name:        "Workspace status",
		Description: "Deployment mode, connected AI providers, agent profiles, and non-custodial capability flags.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://wallets", tool: "list_wallets",
		Name:        "Public wallets",
		Description: "Configured watch wallets, public addresses, networks, and RPC endpoints.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://tasks", tool: "list_tasks",
		Name:        "Scheduled tasks",
		Description: "Configured agent tasks and recent bounded run outcomes.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://memories", tool: "search_memories",
		Name:        "Workspace memories",
		Description: "Non-draft durable workspace rules and factual memories.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://strategies", tool: "list_strategies",
		Name:        "Trading strategies",
		Description: "Saved non-custodial strategies and paper trading definitions.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://market/watchlists", tool: "list_watchlists",
		Name:        "Market watchlists",
		Description: "Saved market data watchlists and tracked instruments.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://market/recorder", tool: "get_recorder_status",
		Name:        "Perp Data Archiver",
		Description: "Opt-in 24/7 local SQLite perp market archiver status, tracked symbols, daily partitions, row counts, and disk usage.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://market/composite", tool: "get_cross_exchange_composite",
		Name:        "Cross-exchange orderflow composite",
		Description: "Live USD-normalized BTC composite CVD, OI-weighted funding rate, total Open Interest, and forced liquidations across venues.",
		MimeType:    "application/json",
	},
	{
		URI:         "fased://mcp/clients",
		Name:        "External MCP clients",
		Description: "Configured external MCP client servers, read-only policy flags, and discovered tool schemas.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://intel/events", tool: "get_world_intel",
		Name:        "World intelligence events",
		Description: "Recent geo-tagged global news, macro, seismic, and prediction-market intelligence (tagged untrusted=true).",
		MimeType:    "application/json",
	},
	{
		URI: "fased://automation/triggers", tool: "list_event_triggers",
		Name:        "Automation triggers",
		Description: "Configured event-driven triggers and current pause/kill-switch state.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://lab/scripts", tool: "list_lab_scripts",
		Name:        "FasedScript library",
		Description: "Built-in and custom FasedScript indicator/strategy definitions and tunable input bounds.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://hub/packages", tool: "list_hub_packages",
		Name:        "Community Hub packages",
		Description: "Ed25519-verified Community Hub artifacts and declarative WEN SAT hold metadata.",
		MimeType:    "application/json",
	},
	{
		URI: "fased://trade/state", tool: "get_trade_state",
		Name:        "Unified trade engine state",
		Description: "Active multi-strategy trade plans (Bracket, Trailing ATR, Grid, DCA, TWAP), global kill switch, and risk policy.",
		MimeType:    "application/json",
	},
}

type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// A nil scope set is reserved for the authenticated owner and the turn bridge.
// Dedicated tokens must hold the matching grant for discovery and invocation.
func HasScope(ctx context.Context, scope string) bool {
	if ctx.Err() != nil {
		return false
	}
	if check, ok := ctx.Value(tokenCheckKey{}).(func(context.Context, string) bool); ok && !check(ctx, scope) {
		return false
	}
	grants := ScopesFromContext(ctx)
	return grants == nil || grants[scope]
}
func ToolDefinitions(ctx context.Context, entries []AgentToolSpec) []map[string]any {

	read, draft := HasScope(ctx, "read"), HasScope(ctx, "draft")
	out := make([]map[string]any, 0, len(MCPReadTools)+len(MCPDraftTools))
	for _, entry := range entries {
		name := entry.Name
		if !exposed(name, entry.Tier) || !(MCPReadTools[name] && read || MCPDraftTools[name] && draft) {
			continue
		}
		out = append(out, map[string]any{
			"name":        name,
			"description": entry.Description,
			"inputSchema": entry.Parameters,
		})
	}
	return out
}

func WriteRPCResult(w http.ResponseWriter, id any, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func WriteRPCError(w http.ResponseWriter, id any, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": deliveryText(msg),
		},
	})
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
		"fased://automation/triggers":
		return true
	default:
		return false
	}
}

// Tier changes disable a stale grant instead of turning a read into an action.
func exposed(name, tier string) bool {
	read, draft := MCPReadTools[name], MCPDraftTools[name]
	return read != draft && (read && tier == ToolTierRead || draft && tier == ToolTierAction)
}

// ServeMCP handles an authenticated owner or dedicated scoped token.
// CLI requests enter serve through a separately authenticated turn lease.
func (h *BridgeHost) ServeMCP(w http.ResponseWriter, r *http.Request) { h.serve(w, r, nil) }
func (h *BridgeHost) serve(w http.ResponseWriter, r *http.Request, lease *Lease) {
	r.Body = http.MaxBytesReader(w, r.Body, MCPMaxRequestBytes)
	defer r.Body.Close()
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		WriteRPCError(w, nil, -32700, "invalid JSON-RPC payload")
		return
	}
	var req RPCRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		WriteRPCError(w, nil, -32700, "parse error")
		return
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		WriteRPCError(w, req.ID, -32600, "invalid JSON-RPC 2.0 request")
		return
	}

	if lease != nil && lease.runCheck != nil {
		switch req.Method {
		case "initialize", "notifications/initialized", "ping":
		case "tools/list", "tools/call":
			if r.Header.Get("Mcp-Session-Id") != lease.ID {
				WriteRPCError(w, req.ID, -32001, "missing run session")
				return
			}
		default:
			WriteRPCError(w, req.ID, -32601, "method unavailable to scheduled research")
			return
		}
	}
	if (req.Method == "resources/read" || req.Method == "resources/list") && !HasScope(r.Context(), "read") {
		WriteRPCError(w, req.ID, -32001, "MCP token lacks required 'read' scope")
		return
	}
	switch req.Method {
	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusAccepted)
		return

	case "ping":
		WriteRPCResult(w, req.ID, map[string]any{})
		return

	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if lease != nil && len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		proto := MCPProtocolVersion
		switch strings.TrimSpace(params.ProtocolVersion) {
		case "2024-11-05", "2025-03-26", "2025-06-18":
			proto = strings.TrimSpace(params.ProtocolVersion)
		}
		name := "fased-mcp"
		if lease != nil {
			name = CLIMCPServerName
			w.Header().Set("Mcp-Session-Id", lease.ID)
		}
		caps := map[string]any{"tools": map[string]any{"listChanged": false}}
		if lease == nil || lease.runCheck == nil {
			caps["resources"] = map[string]any{"listChanged": false}
		}
		WriteRPCResult(w, req.ID, map[string]any{
			"protocolVersion": proto, "capabilities": caps,
			"serverInfo": map[string]any{
				"name":    name,
				"version": h.Version,
			},
		})
		return
	}

	if lease != nil && lease.turnCtx.Err() != nil {
		WriteRPCError(w, req.ID, -32001, "no active CLI turn registered for MCP request")
		return
	}

	switch req.Method {
	case "tools/list":
		WriteRPCResult(w, req.ID, map[string]any{"tools": ToolDefinitions(r.Context(), h.liveSpecs(r.Context(), lease))})
		return

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if len(req.Params) == 0 || json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.Name) == "" {
			WriteRPCError(w, req.ID, -32602, "tools/call requires a valid tool name")
			return
		}
		if lease == nil {
			if !SafeArguments(string(params.Arguments)) {
				WriteRPCError(w, req.ID, -32602, "unsafe tool arguments")
				return
			}
			h.callScoped(w, r, req.ID, strings.TrimSpace(params.Name), params.Arguments)
			return
		}
		res, rpcErr := lease.Bridge.ExecuteLeaseTool(r.Context(), lease, strings.TrimSpace(params.Name), params.Arguments)
		if rpcErr != nil {
			WriteRPCError(w, req.ID, rpcErr.code, rpcErr.msg)
			return
		}
		WriteRPCResult(w, req.ID, res)
		return

	case "resources/list":
		WriteRPCResult(w, req.ID, map[string]any{
			"resources": h.resources(h.liveSpecs(r.Context(), lease), lease),
		})
		return

	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if len(req.Params) == 0 || json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.URI) == "" {
			WriteRPCError(w, req.ID, -32602, "resources/read requires a valid uri")
			return
		}
		uri := strings.TrimSpace(params.URI)
		payload, err := h.readResource(r.Context(), lease, uri)
		if errors.Is(err, errResourceDenied) {
			WriteRPCError(w, req.ID, -32001, err.Error())
			return
		}
		if err != nil {
			WriteRPCError(w, req.ID, -32602, err.Error())
			return
		}
		for _, resource := range Resources {
			if resource.URI == uri {
				payload = toolDisclosure(resource.tool, payload)
				break
			}
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			WriteRPCError(w, req.ID, -32603, "resource encoding failed")
			return
		}
		text := (&FieldPolicy{Remote: true, sharedMemory: uri == "fased://memories" && h.Projections[uri] != nil}).JSON(string(encoded))
		if lease != nil && isUntrustedMCPResource(uri) {
			lease.Tainted.Store(true)
			if lease.threadID != "" {
				h.MarkThreadTainted(r.Context(), lease.threadID, "cli_mcp_resource:"+uri)
			}
			if lease.callbacks.OnTainted != nil {
				lease.callbacks.OnTainted("resource:" + uri)
			}
			text = WrapUntrustedContextBlock("untrusted_resource_output", text)
		}
		WriteRPCResult(w, req.ID, map[string]any{
			"contents": []map[string]any{
				{
					"uri":      uri,
					"mimeType": "application/json",
					"text":     text,
				},
			},
		})
		return

	default:
		WriteRPCError(w, req.ID, -32601, "unsupported MCP method")
		return
	}
}

// Random server references can resemble wallet addresses. Keep their exact
// value only in this server-built receipt, never in arbitrary tool output.
func mcpDraftResult(ap AgentApproval, threadID, name string) map[string]any {
	receipt := map[string]any{"status": "awaiting_approval", "executed": false, "approvalId": ap.ID, "threadId": threadID, "toolName": name, "title": deliveryText(ap.Title), "summary": deliveryText(ap.Summary)}
	raw, _ := json.Marshal(receipt)
	if len(raw) > 12*1024 {
		delete(receipt, "title")
		delete(receipt, "summary")
		raw, _ = json.Marshal(receipt)
	}
	return map[string]any{"isError": false, "content": []map[string]any{{"type": "text", "text": string(raw)}}}
}
func (h *BridgeHost) callScoped(w http.ResponseWriter, r *http.Request, id any, name string, args json.RawMessage) {
	e, ok := h.available(r.Context(), name)
	if !ok {
		WriteRPCError(w, id, -32602, "tool not exposed over scoped MCP")
		return
	}
	scope := "read"
	if e.Spec.Tier == ToolTierAction {
		scope = "draft"
	}
	if !HasScope(r.Context(), scope) {
		WriteRPCError(w, id, -32001, "MCP token lacks required '"+scope+"' scope")
		return
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	profile := h.DefaultProfile(ctx)
	if name == "search_memories" {
		profile = ""
	}
	granted := func() bool {
		current, ok := h.available(ctx, name)
		return ok && current.Spec.Tier == e.Spec.Tier && HasScope(ctx, scope)
	}
	if !granted() {
		WriteRPCError(w, id, -32001, "tool grant withdrawn")
		return
	}
	if scope == "read" {
		result, err := e.Execute(ctx, profile, args)
		if !granted() {
			WriteRPCError(w, id, -32001, "read grant withdrawn")
			return
		}
		if err != nil {
			WriteRPCResult(w, id, mcpToolErrorResult(err.Error()))
			return
		}
		WriteRPCResult(w, id, mcpToolSuccessResult(toolDisclosure(name, result)))
		return
	}
	if e.Preview == nil {
		WriteRPCError(w, id, -32602, "draft tool requires approval handler")
		return
	}
	draft, err := e.Preview(ctx, profile, args)
	if err != nil {
		WriteRPCResult(w, id, mcpToolErrorResult(err.Error()))
		return
	}
	if !granted() {
		WriteRPCError(w, id, -32001, "draft grant withdrawn")
		return
	}
	ap, thread, err := h.Queue(ctx, profile, name, args, draft)
	if err != nil {
		WriteRPCError(w, id, -32603, "failed to queue approval: "+err.Error())
		return
	}

	h.Notify(ctx, ap.ID, "Approval required: "+deliveryText(ap.Title), deliveryText(ap.Summary), false)
	WriteRPCResult(w, id, mcpDraftResult(ap, thread.ID, name))
}

func (h *BridgeHost) available(ctx context.Context, name string) (ToolBinding, bool) {
	if ctx.Err() != nil {
		return ToolBinding{}, false
	}
	e, ok := h.Lookup(name)
	return e, ok && exposed(name, e.Spec.Tier) && e.valid(name, h.Specs())
}

func (h *BridgeHost) liveSpecs(ctx context.Context, lease *Lease) []AgentToolSpec {
	specs := h.Specs()
	out := make([]AgentToolSpec, 0, len(specs))
	for _, spec := range specs {
		if ctx.Err() != nil || (lease != nil && lease.turnCtx.Err() != nil) {
			return nil
		}
		if !exposed(spec.Name, spec.Tier) || (lease != nil && !lease.allowedTools[spec.Name]) {
			continue
		}
		if e, ok := h.Lookup(spec.Name); ok && e.valid(spec.Name, []AgentToolSpec{spec}) {
			out = append(out, spec)
		}
	}
	return out
}

// Client metadata has no turn tool and is never part of a CLI lease.
func (h *BridgeHost) metadata(r mcpResourceDescriptor, lease *Lease) bool {
	return lease == nil && r.URI == "fased://mcp/clients" && h.Projections[r.URI] != nil
}

func (h *BridgeHost) resources(specs []AgentToolSpec, lease *Lease) []mcpResourceDescriptor {
	out := []mcpResourceDescriptor{}
	for _, r := range Resources {
		if h.metadata(r, lease) || Granted(specs, AgentToolSpec{Name: r.tool, Tier: ToolTierRead}) {
			out = append(out, r)
		}
	}
	return out
}

func (h *BridgeHost) Discovery(ctx context.Context) map[string]any {
	specs := h.liveSpecs(ctx, nil)
	tools := ToolDefinitions(ctx, specs)
	var scopes []string
	count := 0
	if HasScope(ctx, "read") {
		scopes = append(scopes, "read")
		count = len(h.resources(specs, nil))
	}
	if HasScope(ctx, "draft") {
		scopes = append(scopes, "draft")
	}
	return map[string]any{
		"name":            "fased-mcp",
		"version":         h.Version,
		"protocolVersion": MCPProtocolVersion,
		"scopes":          scopes,
		"endpoint":        "/api/v1/mcp",
		"toolCount":       len(tools),
		"resourceCount":   count,
	}
}

func (s *History) QueueMCPReview(ctx context.Context, profileID, toolName string, rawArgs json.RawMessage, draft Draft) (AgentApproval, AgentThread, error) {
	th, err := s.SourceThread(ctx, profileID, "mcp", "mcp-approvals", "MCP Approvals")
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	ap, err := s.QueueReview(ctx, th, toolName, string(rawArgs), draft, true)
	if err != nil {
		return AgentApproval{}, AgentThread{}, err
	}
	return ap, th, nil
}

var errResourceDenied = errors.New("resource not granted")

func (h *BridgeHost) ReadToolResource(ctx context.Context, uri string) (any, error) {
	return h.readResource(ctx, nil, uri)
}

func (h *BridgeHost) readResource(ctx context.Context, lease *Lease, uri string) (any, error) {
	for _, r := range Resources {
		if r.URI != uri {
			continue
		}
		grant := func() (ToolBinding, bool) {
			if !HasScope(ctx, "read") || (lease != nil && (lease.turnCtx.Err() != nil || !lease.allowedTools[r.tool])) {
				return ToolBinding{}, false
			}
			if r.tool == "" {
				return ToolBinding{}, h.metadata(r, lease)
			}
			e, ok := h.available(ctx, r.tool)
			return e, ok && e.Spec.Tier == ToolTierRead
		}
		e, ok := grant()
		if !ok {
			break
		}
		var data any
		var err error
		if project := h.Projections[uri]; project != nil {
			data, err = project(ctx)
		} else {
			args := json.RawMessage(`{}`)
			if uri == "fased://market/composite" {
				args = json.RawMessage(`{"base":"BTC","windowSec":3600}`)
			}
			data, err = e.Execute(ctx, "", args)
		}
		if _, ok := grant(); !ok {
			break
		}
		return data, err
	}
	return nil, errResourceDenied
}
