package core

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	cliMCPBearerEnvVar = "FASED_MCP_BRIDGE_TOKEN"
	cliMCPServerName   = "fased"
)

type cliMCPTurnLease struct {
	bridge       *cliMCPBridgeServer
	id           string
	turnCtx      context.Context
	threadID     string
	profileID    string
	messageID    string
	allowedTools map[string]bool
	callbacks    providerStreamCallbacks

	tainted          atomic.Bool
	awaitingApproval atomic.Bool
	toolCalls        atomic.Int32
	drafts           atomic.Int32
	recordsMu        sync.Mutex
	records          []AgentToolCall
	approvals        []AgentApproval
}

type cliMCPBridgeServer struct {
	store    *Store
	listener net.Listener
	server   *http.Server
	baseURL  string
	token    string

	mu          sync.RWMutex
	turns       map[string]*cliMCPTurnLease
	defaultTurn string
	closed      bool
}

func newCLIMCPBridgeServer(s *Store) (*cliMCPBridgeServer, error) {
	if s == nil {
		return nil, errors.New("store unavailable")
	}
	var tokBytes [32]byte
	if _, err := rand.Read(tokBytes[:]); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := &cliMCPBridgeServer{
		store:    s,
		listener: ln,
		baseURL:  "http://" + ln.Addr().String() + "/mcp",
		token:    "fased_cli_mcp_" + hex.EncodeToString(tokBytes[:]),
		turns:    map[string]*cliMCPTurnLease{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", b.handleMCP)
	mux.HandleFunc("/mcp/", b.handleMCP)
	b.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = b.server.Serve(ln)
	}()
	return b, nil
}

func (s *Store) ensureCLIMCPBridge() (*cliMCPBridgeServer, error) {
	if s == nil {
		return nil, errors.New("store unavailable")
	}
	s.cliMCPMu.Lock()
	defer s.cliMCPMu.Unlock()
	if s.cliMCPBridge != nil {
		return s.cliMCPBridge, nil
	}
	b, err := newCLIMCPBridgeServer(s)
	if err != nil {
		return nil, err
	}
	s.cliMCPBridge = b
	return b, nil
}

func (s *Store) closeCLIMCPBridge() {
	if s == nil {
		return
	}
	s.cliMCPMu.Lock()
	b := s.cliMCPBridge
	s.cliMCPBridge = nil
	s.cliMCPMu.Unlock()
	if b != nil {
		b.Close()
	}
}

func (b *cliMCPBridgeServer) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.turns = map[string]*cliMCPTurnLease{}
	b.defaultTurn = ""
	b.mu.Unlock()
	if b.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = b.server.Shutdown(ctx)
		cancel()
	}
	if b.listener != nil {
		_ = b.listener.Close()
	}
}

func (b *cliMCPBridgeServer) BaseURL() string {
	if b == nil {
		return ""
	}
	return b.baseURL
}

func (b *cliMCPBridgeServer) Token() string {
	if b == nil {
		return ""
	}
	return b.token
}

func (l *cliMCPTurnLease) TurnURL() string {
	if l == nil || l.bridge == nil {
		return ""
	}
	return l.bridge.baseURL + "/" + l.id
}

func (l *cliMCPTurnLease) Snapshot() (calls []AgentToolCall, approvals []AgentApproval, awaiting bool) {
	if l == nil {
		return nil, nil, false
	}
	l.recordsMu.Lock()
	calls = append([]AgentToolCall(nil), l.records...)
	approvals = append([]AgentApproval(nil), l.approvals...)
	l.recordsMu.Unlock()
	return calls, approvals, l.awaitingApproval.Load()
}

func (b *cliMCPBridgeServer) registerTurn(turnCtx context.Context, prompt providerV2Prompt, cb providerStreamCallbacks) *cliMCPTurnLease {
	if turnCtx == nil {
		turnCtx = context.Background()
	}
	id, err := randomToken()
	if err != nil {
		var rnd [16]byte
		_, _ = rand.Read(rnd[:])
		id = hex.EncodeToString(rnd[:])
	}
	allowed := make(map[string]bool, len(prompt.Tools))
	for _, spec := range prompt.Tools {
		if mcpReadTools[spec.Name] || mcpDraftTools[spec.Name] {
			allowed[spec.Name] = true
		}
	}
	lease := &cliMCPTurnLease{
		bridge:       b,
		id:           id,
		turnCtx:      turnCtx,
		threadID:     strings.TrimSpace(prompt.ThreadID),
		profileID:    strings.TrimSpace(prompt.ProfileID),
		messageID:    strings.TrimSpace(prompt.MessageID),
		allowedTools: allowed,
		callbacks:    cb,
	}
	lease.tainted.Store(prompt.TurnTainted)

	b.mu.Lock()
	if !b.closed {
		b.turns[id] = lease
	}
	b.mu.Unlock()
	return lease
}

func (l *cliMCPTurnLease) Release() {
	if l == nil || l.bridge == nil {
		return
	}
	b := l.bridge
	b.mu.Lock()
	delete(b.turns, l.id)
	if b.defaultTurn == l.id {
		b.defaultTurn = ""
	}
	b.mu.Unlock()
}

func (b *cliMCPBridgeServer) setDefaultTurn(lease *cliMCPTurnLease) {
	if b == nil || lease == nil {
		return
	}
	b.mu.Lock()
	if !b.closed {
		b.defaultTurn = lease.id
	}
	b.mu.Unlock()
}

func (b *cliMCPBridgeServer) clearDefaultTurn(turnID string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.defaultTurn == turnID {
		b.defaultTurn = ""
	}
	b.mu.Unlock()
}

func (b *cliMCPBridgeServer) resolveLease(turnID string) *cliMCPTurnLease {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if turnID != "" {
		return b.turns[turnID]
	}
	if b.defaultTurn != "" {
		return b.turns[b.defaultTurn]
	}
	return nil
}

func (b *cliMCPBridgeServer) authorized(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	if len(got) != len(b.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(b.token)) == 1
}

func (b *cliMCPBridgeServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(r) {
		writeError(w, http.StatusUnauthorized, "CLI MCP bridge authorization required")
		return
	}
	turnID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/mcp"), "/")
	if strings.Contains(turnID, "/") {
		writeError(w, http.StatusNotFound, "invalid MCP turn path")
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "JSON content type required")
		return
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
	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusAccepted)
		return

	case "ping":
		writeMCPRPCResult(w, req.ID, map[string]any{})
		return

	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		proto := mcpProtocolVersion
		switch strings.TrimSpace(params.ProtocolVersion) {
		case "2024-11-05", "2025-03-26", "2025-06-18":
			proto = strings.TrimSpace(params.ProtocolVersion)
		}
		sid := turnID
		if sid == "" {
			sid = "fased-cli-session"
		}
		w.Header().Set("Mcp-Session-Id", sid)
		writeMCPRPCResult(w, req.ID, map[string]any{
			"protocolVersion": proto,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    cliMCPServerName,
				"version": Version,
			},
		})
		return
	}

	lease := b.resolveLease(turnID)
	if lease == nil {
		writeMCPRPCError(w, req.ID, -32001, "no active CLI turn registered for MCP request")
		return
	}

	switch req.Method {
	case "tools/list":
		allTools := mcpToolDefinitions()
		filtered := make([]map[string]any, 0, len(allTools))
		for _, def := range allTools {
			name, _ := def["name"].(string)
			if lease.allowedTools[name] {
				filtered = append(filtered, def)
			}
		}
		writeMCPRPCResult(w, req.ID, map[string]any{
			"tools": filtered,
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
		res, rpcErr := b.executeLeaseTool(r.Context(), lease, strings.TrimSpace(params.Name), params.Arguments)
		if rpcErr != nil {
			writeMCPRPCError(w, req.ID, rpcErr.code, rpcErr.msg)
			return
		}
		writeMCPRPCResult(w, req.ID, res)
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
		uri := strings.TrimSpace(params.URI)
		payload, err := readMCPResource(r.Context(), b.store, uri)
		if err != nil {
			writeMCPRPCError(w, req.ID, -32602, err.Error())
			return
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			writeMCPRPCError(w, req.ID, -32603, "resource encoding failed")
			return
		}
		text := string(encoded)
		if isUntrustedMCPResource(uri) {
			lease.tainted.Store(true)
			if lease.threadID != "" {
				b.store.MarkThreadTainted(r.Context(), lease.threadID, "cli_mcp_resource:"+uri)
			}
			if lease.callbacks.onTainted != nil {
				lease.callbacks.onTainted("resource:" + uri)
			}
			text = wrapUntrustedContextBlock("untrusted_resource_output", text)
		}
		writeMCPRPCResult(w, req.ID, map[string]any{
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
		writeMCPRPCError(w, req.ID, -32601, "unsupported MCP method")
		return
	}
}

type cliMCPRPCError struct {
	code int
	msg  string
}

func mcpToolErrorResult(msg string) map[string]any {
	return map[string]any{
		"isError": true,
		"content": []map[string]any{
			{"type": "text", "text": encodeToolResultJSON(map[string]any{"error": msg})},
		},
	}
}

func mcpToolSuccessResult(v any) map[string]any {
	return map[string]any{
		"isError": false,
		"content": []map[string]any{
			{"type": "text", "text": encodeToolResultJSON(v)},
		},
	}
}

func (b *cliMCPBridgeServer) executeLeaseTool(reqCtx context.Context, lease *cliMCPTurnLease, toolName string, rawArgs json.RawMessage) (map[string]any, *cliMCPRPCError) {
	if !lease.allowedTools[toolName] {
		return nil, &cliMCPRPCError{code: -32602, msg: "tool not authorized for this turn"}
	}
	isRead := mcpReadTools[toolName]
	isDraft := mcpDraftTools[toolName]
	if !isRead && !isDraft {
		return nil, &cliMCPRPCError{code: -32602, msg: "tool not exposed over CLI MCP bridge"}
	}
	entry, known := lookupAgentV2Tool(toolName)
	if !known || entry.execute == nil {
		return nil, &cliMCPRPCError{code: -32602, msg: "tool unavailable"}
	}
	count := lease.toolCalls.Add(1)
	if int(count) > agentV2MaxToolCallsPerTurn {
		return mcpToolErrorResult(fmt.Sprintf("maximum %d tool calls per turn reached", agentV2MaxToolCallsPerTurn)), nil
	}
	args := rawArgs
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	profileID := lease.profileID
	if profileID == "" {
		profileID = defaultMCPProfileID(reqCtx, b.store)
	}
	callCtx, cancel := context.WithTimeout(withAgentThreadID(WithTaintState(reqCtx, lease.tainted.Load()), lease.threadID), agentV2PerToolTimeout)
	defer cancel()

	callID := "cli_mcp_" + fmt.Sprintf("%d", count)
	if tok, err := randomToken(); err == nil && len(tok) >= 12 {
		callID = "cli_mcp_" + tok[:12]
	}

	if isDraft {
		draftNum := lease.drafts.Add(1)
		if int(draftNum) > agentV2MaxDraftsPerTurn {
			return mcpToolErrorResult(fmt.Sprintf("maximum %d action approval proposals per turn reached", agentV2MaxDraftsPerTurn)), nil
		}
		if entry.preview == nil {
			return nil, &cliMCPRPCError{code: -32602, msg: "draft tool requires approval handler"}
		}
		draft, prevErr := entry.preview(callCtx, b.store, profileID, args)
		if prevErr != nil {
			return mcpToolErrorResult(prevErr.Error()), nil
		}
		var (
			ap      AgentApproval
			tc      AgentToolCall
			apErr   error
			thID    string
			tainted = lease.tainted.Load()
		)
		if lease.threadID != "" && lease.messageID != "" {
			tc, apErr = b.store.CreateToolCall(callCtx, AgentToolCall{
				ThreadID:  lease.threadID,
				MessageID: lease.messageID,
				CallID:    callID,
				ToolName:  toolName,
				Tier:      toolTierAction,
				ArgsJSON:  string(args),
				Status:    "awaiting_approval",
			})
			if apErr == nil {
				ap, apErr = b.store.CreateApproval(callCtx, AgentApproval{
					ThreadID:    lease.threadID,
					MessageID:   lease.messageID,
					ToolCallID:  tc.ID,
					ToolName:    toolName,
					Title:       draft.Title,
					Summary:     draft.Summary,
					PayloadJSON: draft.PayloadJSON,
					Status:      "pending",
					Tainted:     tainted,
				})
				thID = lease.threadID
				if apErr == nil && tainted {
					b.store.MarkApprovalTainted(callCtx, ap.ID)
				}
			}
		} else {
			var th AgentThread
			ap, th, apErr = queueMCPToolApproval(callCtx, b.store, profileID, toolName, args, draft)
			thID = th.ID
			if apErr == nil && tainted {
				b.store.MarkApprovalTainted(callCtx, ap.ID)
			}
		}
		if apErr != nil {
			return nil, &cliMCPRPCError{code: -32603, msg: "failed to queue approval: " + apErr.Error()}
		}
		lease.awaitingApproval.Store(true)
		b.store.notifyApprovalRequired(callCtx, ap.ID, "Approval required: "+ap.Title, ap.Summary, allowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, tainted))

		lease.recordsMu.Lock()
		if tc.ID != "" {
			lease.records = append(lease.records, tc)
		}
		lease.approvals = append(lease.approvals, ap)
		lease.recordsMu.Unlock()

		if lease.callbacks.onToolCall != nil && tc.ID != "" {
			tcCopy := tc
			lease.callbacks.onToolCall(&tcCopy)
		}
		if lease.callbacks.onApproval != nil {
			apCopy := ap
			lease.callbacks.onApproval(&apCopy)
		}
		return mcpToolSuccessResult(map[string]any{
			"status":     "awaiting_approval",
			"executed":   false,
			"approvalId": ap.ID,
			"threadId":   thID,
			"toolName":   toolName,
			"title":      ap.Title,
			"summary":    ap.Summary,
		}), nil
	}

	if lease.tainted.Load() && isEgressToolBlockedWhenTainted(toolName) {
		msg := fmt.Sprintf("tool %q blocked after untrusted external content entered this turn; ask the owner to start a fresh turn", toolName)
		return mcpToolErrorResult(msg), nil
	}

	var tc AgentToolCall
	var tcPersisted bool
	if lease.threadID != "" && lease.messageID != "" {
		created, cErr := b.store.CreateToolCall(callCtx, AgentToolCall{
			ThreadID:  lease.threadID,
			MessageID: lease.messageID,
			CallID:    callID,
			ToolName:  toolName,
			Tier:      toolTierRead,
			ArgsJSON:  string(args),
			Status:    "running",
		})
		if cErr == nil {
			tc = created
			tcPersisted = true
			if lease.callbacks.onToolCall != nil {
				tcCopy := tc
				lease.callbacks.onToolCall(&tcCopy)
			}
		}
	}

	res, execErr := entry.execute(callCtx, b.store, profileID, args)
	if isUntrustedExternalTool(toolName) {
		lease.tainted.Store(true)
		if lease.threadID != "" {
			b.store.MarkThreadTainted(callCtx, lease.threadID, "cli_mcp:"+toolName)
		}
		if lease.callbacks.onTainted != nil {
			lease.callbacks.onTainted(toolName)
		}
	}

	if tcPersisted {
		if execErr != nil {
			tc.Status = "error"
			tc.ErrorText = execErr.Error()
			tc.ResultJSON = encodeToolResultJSON(map[string]any{"status": "error", "error": execErr.Error()})
		} else {
			tc.Status = "completed"
			tc.ResultJSON = encodeToolResultJSON(res)
		}
		tc.CompletedAt = b.store.now().Unix()
		_ = b.store.UpdateToolCall(callCtx, tc)

		lease.recordsMu.Lock()
		lease.records = append(lease.records, tc)
		lease.recordsMu.Unlock()

		if lease.callbacks.onToolResult != nil {
			tcCopy := tc
			lease.callbacks.onToolResult(&tcCopy)
		}
	}

	if execErr != nil {
		return mcpToolErrorResult(execErr.Error()), nil
	}
	if isUntrustedExternalTool(toolName) {
		return map[string]any{
			"isError": false,
			"content": []map[string]any{
				{"type": "text", "text": wrapUntrustedContextBlock("untrusted_tool_output", encodeToolResultJSON(res))},
			},
		}, nil
	}
	return mcpToolSuccessResult(res), nil
}

func cliMCPSystemPromptNote(hasTools bool) string {
	if !hasTools {
		return ""
	}
	return fmt.Sprintf("Fased local workspace tools are connected via the %q MCP server. Use these tools to inspect live local market data, wallets, tasks, mining status, or to draft tasks, workflows, orders, and emergency stops for owner approval.", cliMCPServerName)
}
