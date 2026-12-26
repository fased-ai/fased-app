package agents

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/permissions"
)

type BridgeHost struct {
	Version           string
	Now               func() time.Time
	Specs             func() []AgentToolSpec
	Lookup            func(string) (ToolBinding, bool)
	DefaultProfile    func(context.Context) string
	Projections       map[string]func(context.Context) (any, error)
	Queue             func(context.Context, string, string, json.RawMessage, Draft) (AgentApproval, AgentThread, error)
	CreateToolCall    func(context.Context, AgentToolCall) (AgentToolCall, error)
	UpdateToolCall    func(context.Context, AgentToolCall) error
	CreateApproval    func(context.Context, AgentApproval) (AgentApproval, error)
	MarkThreadTainted func(context.Context, string, string)

	Notify func(context.Context, string, string, string, bool)
}

const (
	CLIMCPBearerEnvVar = "FASED_MCP_BRIDGE_TOKEN"
	CLIMCPServerName   = "fased"
)

type Lease struct {
	Bridge       *Bridge
	ID           string
	token        string
	turnCtx      context.Context
	cancel       context.CancelFunc
	threadID     string
	profileID    string
	messageID    string
	runCheck     func(context.Context) error
	allowedTools map[string]bool
	callbacks    Callbacks

	Tainted          atomic.Bool
	awaitingApproval atomic.Bool
	toolCalls        atomic.Int32
	drafts           atomic.Int32
	recordsMu        sync.Mutex
	records          []AgentToolCall
	approvals        []AgentApproval
}

type Bridge struct {
	store    *BridgeHost
	listener net.Listener
	server   *http.Server
	baseURL  string

	mu    sync.RWMutex
	turns map[string]*Lease

	closed bool
}

func NewBridge(s *BridgeHost) (*Bridge, error) {
	if s == nil {
		return nil, errors.New("store unavailable")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := &Bridge{
		store:    s,
		listener: ln,
		baseURL:  "http://" + ln.Addr().String() + "/mcp",

		turns: map[string]*Lease{},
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

func (b *Bridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	for _, l := range b.turns {
		l.cancel()
	}
	b.turns = map[string]*Lease{}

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

func (l *Lease) Token() string  { return l.token }
func (l *Lease) HasTools() bool { return l != nil && l.turnCtx.Err() == nil && len(l.allowedTools) > 0 }

func (l *Lease) TurnURL() string {
	if l == nil || l.Bridge == nil {
		return ""
	}
	return l.Bridge.baseURL + "/" + l.ID
}

func (l *Lease) Snapshot() (calls []AgentToolCall, approvals []AgentApproval, awaiting bool) {
	if l == nil {
		return nil, nil, false
	}
	l.recordsMu.Lock()
	calls = append([]AgentToolCall(nil), l.records...)
	approvals = append([]AgentApproval(nil), l.approvals...)
	l.recordsMu.Unlock()
	return calls, approvals, l.awaitingApproval.Load()
}

func (b *Bridge) RegisterTurn(turnCtx context.Context, prompt Prompt, cb Callbacks) *Lease {
	if prompt.Purpose != "" && prompt.Purpose != "chat" {
		prompt.Tools = nil
	}
	return b.register(turnCtx, prompt, cb, nil)
}

func (b *Bridge) register(turnCtx context.Context, prompt Prompt, cb Callbacks, runCheck func(context.Context) error) *Lease {
	if turnCtx == nil {
		turnCtx = context.Background()
	}
	id, err := auth.RandomToken()
	if err != nil {
		var rnd [16]byte
		_, _ = rand.Read(rnd[:])
		id = hex.EncodeToString(rnd[:])
	}
	var secret [32]byte
	rand.Read(secret[:])
	turnCtx, cancel := context.WithCancel(turnCtx)
	allowed := make(map[string]bool, len(prompt.Tools))
	for _, spec := range prompt.Tools {
		if exposed(spec.Name, spec.Tier) {
			allowed[spec.Name] = true
		}
	}
	lease := &Lease{
		Bridge: b, token: "fased_cli_mcp_" + hex.EncodeToString(secret[:]),
		ID:      id,
		turnCtx: turnCtx, cancel: cancel,
		threadID:     strings.TrimSpace(prompt.ThreadID),
		profileID:    strings.TrimSpace(prompt.ProfileID),
		messageID:    strings.TrimSpace(prompt.MessageID),
		allowedTools: allowed, runCheck: runCheck,
		callbacks: cb,
	}
	lease.Tainted.Store(prompt.TurnTainted)

	b.mu.Lock()
	if !b.closed {
		b.turns[id] = lease
	} else {
		cancel()
	}
	b.mu.Unlock()
	return lease
}

func (l *Lease) Release() {
	if l == nil || l.Bridge == nil {
		return
	}
	l.cancel()
	b := l.Bridge
	b.mu.Lock()
	delete(b.turns, l.ID)
	b.mu.Unlock()
}

func (b *Bridge) resolveLease(turnID string) *Lease {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.turns[turnID]
}

func (b *Lease) authorized(r *http.Request) bool {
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

func (b *Bridge) handleMCP(w http.ResponseWriter, r *http.Request) {
	turnID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/mcp"), "/")
	lease := b.resolveLease(turnID)
	sessions := r.Header.Values("Mcp-Session-Id")
	session := lease != nil && lease.authorized(r) && (len(sessions) == 0 || len(sessions) == 1 && sessions[0] == lease.ID)
	tools := session && lease.HasTools()
	// Never consult the Task lease on behalf of an unauthenticated caller.
	active := tools && (lease.runCheck == nil || lease.runCheck(r.Context()) == nil)
	d := permissions.Evaluate(permissions.ToolAccess, permissions.Evidence{
		permissions.Session:  permissions.Check(session),
		permissions.Tools:    permissions.Check(tools),
		permissions.Activity: permissions.Check(active),
	})
	if d.Effect != permissions.Allow {
		http.Error(w, "CLI MCP bridge authorization required", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(lease.turnCtx, cancel)
	defer stop()
	r = r.WithContext(ctx)
	if r.Method == http.MethodDelete {
		lease.Release()
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "JSON content type required", http.StatusUnsupportedMediaType)
		return
	}

	b.store.serve(w, r, lease)
}

type cliMCPRPCError struct {
	code int
	msg  string
}

func mcpToolErrorResult(msg string) map[string]any {
	return map[string]any{
		"isError": true,
		"content": []map[string]any{
			{"type": "text", "text": EncodeToolResultJSON(map[string]any{"error": msg})},
		},
	}
}

func mcpToolSuccessResult(v any) map[string]any {
	return map[string]any{
		"isError": false,
		"content": []map[string]any{
			{"type": "text", "text": EncodeToolResultJSON(v)},
		},
	}
}

func (b *Bridge) ExecuteLeaseTool(reqCtx context.Context, lease *Lease, toolName string, rawArgs json.RawMessage) (map[string]any, *cliMCPRPCError) {
	if lease == nil || b.resolveLease(lease.ID) != lease || lease.turnCtx.Err() != nil || reqCtx.Err() != nil || !lease.allowedTools[toolName] {
		return nil, &cliMCPRPCError{code: -32602, msg: "tool not authorized for this turn"}
	}
	if !SafeArguments(string(rawArgs)) {
		return nil, &cliMCPRPCError{code: -32602, msg: "unsafe tool arguments"}
	}
	isRead := MCPReadTools[toolName]
	isDraft := MCPDraftTools[toolName]
	if !isRead && !isDraft {
		return nil, &cliMCPRPCError{code: -32602, msg: "tool not exposed over CLI MCP bridge"}
	}
	entry, known := b.store.available(reqCtx, toolName)
	if !known {
		return nil, &cliMCPRPCError{code: -32602, msg: "tool unavailable"}
	}
	if lease.runCheck != nil {
		return b.readRun(reqCtx, lease, entry, rawArgs)
	}
	count := lease.toolCalls.Add(1)
	if int(count) > AgentV2MaxToolCallsPerTurn {
		return mcpToolErrorResult(fmt.Sprintf("maximum %d tool calls per turn reached", AgentV2MaxToolCallsPerTurn)), nil
	}
	args := rawArgs
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	profileID := lease.profileID
	if profileID == "" {
		profileID = b.store.DefaultProfile(reqCtx)
	}
	callCtx, cancel := context.WithTimeout(WithAgentThreadID(WithTaintState(reqCtx, lease.Tainted.Load()), lease.threadID), AgentV2PerToolTimeout)
	stop := context.AfterFunc(lease.turnCtx, cancel)
	defer stop()
	defer cancel()

	callID := "cli_mcp_" + fmt.Sprintf("%d", count)
	if tok, err := auth.RandomToken(); err == nil && len(tok) >= 12 {
		callID = "cli_mcp_" + tok[:12]
	}

	if isDraft {
		draftNum := lease.drafts.Add(1)
		if int(draftNum) > AgentV2MaxDraftsPerTurn {
			return mcpToolErrorResult(fmt.Sprintf("maximum %d action approval proposals per turn reached", AgentV2MaxDraftsPerTurn)), nil
		}
		if entry.Preview == nil {
			return nil, &cliMCPRPCError{code: -32602, msg: "draft tool requires approval handler"}
		}
		draft, prevErr := entry.Preview(callCtx, profileID, args)
		if prevErr != nil {
			return mcpToolErrorResult(prevErr.Error()), nil
		}
		if _, ok := b.store.available(callCtx, toolName); !ok || lease.turnCtx.Err() != nil {
			return nil, &cliMCPRPCError{code: -32602, msg: "tool withdrawn"}
		}
		var (
			ap      AgentApproval
			tc      AgentToolCall
			apErr   error
			thID    string
			tainted = lease.Tainted.Load()
		)
		if lease.threadID != "" && lease.messageID != "" {
			tc, apErr = b.store.CreateToolCall(callCtx, AgentToolCall{
				ThreadID:  lease.threadID,
				MessageID: lease.messageID,
				CallID:    callID,
				ToolName:  toolName,
				Tier:      ToolTierAction,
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
			}
		} else {
			var th AgentThread
			ap, th, apErr = b.store.Queue(callCtx, profileID, toolName, args, draft)
			thID = th.ID
		}
		if apErr != nil {
			return nil, &cliMCPRPCError{code: -32603, msg: "failed to queue approval: " + apErr.Error()}
		}
		lease.awaitingApproval.Store(true)
		b.store.Notify(callCtx, ap.ID, "Approval required: "+deliveryText(ap.Title), deliveryText(ap.Summary), AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, ap.Tainted))

		lease.recordsMu.Lock()
		if tc.ID != "" {
			lease.records = append(lease.records, tc)
		}
		lease.approvals = append(lease.approvals, ap)
		lease.recordsMu.Unlock()

		if lease.callbacks.OnToolCall != nil && tc.ID != "" {
			tcCopy := tc
			lease.callbacks.OnToolCall(&tcCopy)
		}
		if lease.callbacks.OnApproval != nil {
			apCopy := ap
			lease.callbacks.OnApproval(&apCopy)
		}
		return mcpDraftResult(ap, thID, toolName), nil
	}

	if lease.Tainted.Load() && IsEgressToolBlockedWhenTainted(toolName) {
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
			Tier:      ToolTierRead,
			ArgsJSON:  string(args),
			Status:    "running",
		})
		if cErr == nil {
			tc = created
			tcPersisted = true
			if lease.callbacks.OnToolCall != nil {
				tcCopy := tc
				lease.callbacks.OnToolCall(&tcCopy)
			}
		}
	}

	entry, known = b.store.available(callCtx, toolName)
	var res any
	var execErr error
	if !known || lease.turnCtx.Err() != nil || (lease.Tainted.Load() && IsEgressToolBlockedWhenTainted(toolName)) {
		execErr = errors.New("tool withdrawn")
	} else {
		res, execErr = entry.Execute(callCtx, profileID, args)
		if _, ok := b.store.available(callCtx, toolName); !ok || lease.turnCtx.Err() != nil {
			res, execErr = nil, errors.New("tool withdrawn")
		}
	}
	if IsUntrustedExternalTool(toolName) {
		lease.Tainted.Store(true)
		if lease.threadID != "" {
			b.store.MarkThreadTainted(callCtx, lease.threadID, "cli_mcp:"+toolName)
		}
		if lease.callbacks.OnTainted != nil {
			lease.callbacks.OnTainted(toolName)
		}
	}

	res = toolDisclosure(toolName, res)
	if tcPersisted {
		if execErr != nil {
			tc.Status = "error"
			tc.ErrorText = SafeAIText(execErr.Error())
			tc.ResultJSON = EncodeToolResultJSON(map[string]any{"status": "error", "error": execErr.Error()})
		} else {
			tc.Status = "completed"
			tc.ResultJSON = EncodeToolResultJSON(res)
		}
		tc.CompletedAt = b.store.Now().Unix()
		_ = b.store.UpdateToolCall(callCtx, tc)

		lease.recordsMu.Lock()
		lease.records = append(lease.records, tc)
		lease.recordsMu.Unlock()

		if lease.callbacks.OnToolResult != nil {
			tcCopy := tc
			lease.callbacks.OnToolResult(&tcCopy)
		}
	}

	if execErr != nil {
		return mcpToolErrorResult(execErr.Error()), nil
	}
	if IsUntrustedExternalTool(toolName) {
		return map[string]any{
			"isError": false,
			"content": []map[string]any{
				{"type": "text", "text": WrapUntrustedContextBlock("untrusted_tool_output", EncodeToolResultJSON(res))},
			},
		}, nil
	}
	return mcpToolSuccessResult(res), nil
}

func CLIMCPSystemPromptNote(hasTools bool) string {
	if !hasTools {
		return ""
	}
	return fmt.Sprintf("Fased local workspace tools are connected via the %q MCP server. Use these tools to inspect live local market data, wallets, tasks, mining status, or to draft tasks, workflows, orders, and emergency stops for owner approval.", CLIMCPServerName)
}
