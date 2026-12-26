package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

const agentV2TurnTimeout = 5 * time.Minute

func (h *HTTPHandler) v2Mutation(w http.ResponseWriter, r *http.Request, token string, requireJSON bool) bool {
	if !h.origins[r.Header.Get("Origin")] {
		writeError(w, 403, "same-origin request required")
		return false
	}
	if requireJSON {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, 415, "JSON content type required")
			return false
		}
	}
	return h.csrf(w, r, token)
}

func (h *HTTPHandler) acquireAgentV2Turn(w http.ResponseWriter, r *http.Request) (func(), bool) {
	if !h.allowRate(r, "agent-v2", 30) {
		writeError(w, 429, "Too many requests. Wait before starting another agent turn.")
		return nil, false
	}
	if h.aiSlots != nil {
		select {
		case h.aiSlots <- struct{}{}:
			return func() { <-h.aiSlots }, true
		default:
			writeError(w, 429, "AI requests are already in progress.")
			return nil, false
		}
	}
	return func() {}, true
}

func v2WantsSSE(r *http.Request) bool {
	if r.URL.Query().Get("stream") == "1" {
		return true
	}
	if r.URL.Query().Get("stream") == "0" {
		return false
	}
	accept := strings.ToLower(strings.TrimSpace(r.Header.Get("Accept")))
	if strings.Contains(accept, "text/event-stream") {
		return true
	}
	if strings.Contains(accept, "application/json") {
		return false
	}
	return accept == "" || strings.Contains(accept, "*/*")
}

func startV2SSE(w http.ResponseWriter, cancel context.CancelFunc) func(AgentStreamEvent) {
	rc := http.NewResponseController(w)
	// Clear per-request write deadlines so long streams/tool loops are never truncated by Server.WriteTimeout.
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if rc.Flush() != nil {
		cancel()
		return func(AgentStreamEvent) {}
	}

	emit := func(ev AgentStreamEvent) {
		data, err := json.Marshal(ev)
		if err != nil {
			return
		}
		if _, err := w.Write([]byte("event: " + ev.Type + "\ndata: " + string(data) + "\n\n")); err != nil {
			cancel()
			return
		}
		if rc.Flush() != nil {
			cancel()
		}
	}
	return emit
}

func agentReply(w http.ResponseWriter, status int, body any, err error, unavailable string) {
	switch {
	case err == nil:
		writeJSON(w, status, body)
	case errors.Is(err, agents.ErrProfileNotFound), errors.Is(err, agents.ErrMemoryNotFound), errors.Is(err, agents.ErrThreadNotFound), errors.Is(err, agents.ErrApprovalNotFound):
		writeError(w, 404, err.Error())
	case errors.Is(err, ErrCorePaused), errors.Is(err, ErrConflict):
		writeError(w, 409, err.Error())
	case errors.Is(err, agents.ErrThreadUnavailable), errors.Is(err, agents.ErrApprovalUnavailable):
		writeError(w, 500, err.Error())
	case unavailable != "":
		writeError(w, 500, unavailable)
	default:
		writeError(w, 400, err.Error())
	}
}

func (h *HTTPHandler) agentsV2API(w http.ResponseWriter, r *http.Request, token string) {
	ctx, q := r.Context(), r.URL.Query()
	rel := strings.TrimPrefix(r.URL.Path, "/api/v1/agents/v2")
	switch {
	case rel == "/tools":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, map[string]any{"tools": agentV2ToolSpecs()})

	case rel == "/usage":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}

		days := 30
		if rawDays := strings.TrimSpace(q.Get("days")); rawDays != "" {
			d, err := strconv.Atoi(rawDays)
			if err != nil || d < 0 || d > 365 {
				writeError(w, 400, "days must be an integer between 0 and 365")
				return
			}
			days = d
		}
		summary, err := h.store.AI.GetAgentV2Usage(ctx, q.Get("profileId"), days)
		agentReply(w, 200, summary, err, "")

	case rel == "/task-threads":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		links, err := h.store.History.ListTaskThreadLinks(ctx, q.Get("profileId"))
		agentReply(w, 200, links, err, "task threads unavailable")

	case rel == "/profiles":
		switch r.Method {
		case http.MethodGet:
			profiles, err := h.store.Profiles.ListAgentProfiles(ctx)
			agentReply(w, 200, map[string]any{"profiles": profiles}, err, "profiles unavailable")
		case http.MethodPost:
			var req AgentProfileInput
			if !h.decodeMutation(w, r, token, true, 16*1024, &req) {
				return
			}
			p, err := h.store.Profiles.CreateAgentProfile(ctx, req)
			agentReply(w, 201, map[string]any{"profile": p}, err, "")
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "/profiles/"):
		profileID := strings.TrimPrefix(rel, "/profiles/")
		if !agents.ValidID(profileID) {
			writeError(w, 404, "profile not found")
			return
		}
		switch r.Method {
		case http.MethodGet:
			p, err := h.store.Profiles.GetAgentProfile(ctx, profileID)
			agentReply(w, 200, map[string]any{"profile": p}, err, "profile unavailable")
		case http.MethodPatch:
			var req AgentProfileInput
			if !h.decodeMutation(w, r, token, true, 16*1024, &req) {
				return
			}
			p, err := h.store.Profiles.UpdateAgentProfile(ctx, profileID, req)
			agentReply(w, 200, map[string]any{"profile": p}, err, "")
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			err := h.store.Profiles.DeleteAgentProfile(ctx, profileID)
			agentReply(w, 200, map[string]any{"deleted": profileID}, err, "")
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "/ai-privacy/sharing":
		if r.Method == http.MethodGet {
			writeJSON(w, 200, h.store.AI.Sharing())
			return
		}
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		var edit struct {
			Review string
			Until  time.Time
			Action string
		}
		if !h.decodeMutation(w, r, token, true, 4096, &edit) {
			return
		}
		if err := h.store.AI.RestrictSharing(edit.Review, edit.Until, edit.Action); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		h.store.RecordSecurityAudit(ctx, "permissions.data."+edit.Action, "owner", "sharing", "ok", "")
		writeJSON(w, 200, map[string]bool{"updated": true})
	case rel == "/ai-privacy":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		var request providers.Disclosure
		if !h.decodeMutation(w, r, token, true, 4096, &request) {
			return
		}
		review, err := h.store.AI.ReviewDisclosure(request)
		if err == nil && request.Review != "" {
			event := "permissions.data.revoke"
			if review.Approved {
				event = "permissions.data.approve"
			}
			h.store.RecordSecurityAudit(ctx, event, "owner", "sharing", "ok", "")
		}
		agentReply(w, 200, review, err, "")
	case rel == "/ai-roles":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		var roles providers.Roles
		if !h.decodeMutation(w, r, token, true, 4096, &roles) {
			return
		}
		err := h.store.AI.SaveRoles(ctx, roles)
		agentReply(w, 200, roles, err, "")
	case rel == "/model-manifest":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, h.store.AI.ModelManifestStatus(ctx))
		case http.MethodPut:
			var req struct {
				URL            string          `json:"url"`
				Source         string          `json:"source"`
				Manifest       json.RawMessage `json:"manifest"`
				RollbackSHA256 string          `json:"rollbackSHA256"`
			}
			if !h.decodeMutation(w, r, token, true, 640*1024, &req) {
				return
			}
			if req.RollbackSHA256 != "" {
				if req.URL != "" || req.Source != "" || len(req.Manifest) > 0 {
					writeError(w, 400, "rollback cannot include an update")
					return
				}
				status, err := h.store.AI.RollbackModelManifest(ctx, req.RollbackSHA256)
				agentReply(w, 200, status, err, "")
				return
			}
			status, err := h.store.AI.ApplyModelManifest(ctx, req.URL, req.Source, req.Manifest)
			agentReply(w, 200, status, err, "")
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			status, err := h.store.AI.ClearModelManifest(ctx)
			agentReply(w, 200, status, err, "")
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "/threads":
		switch r.Method {
		case http.MethodGet:
			archived := q.Get("archived") == "1" || strings.EqualFold(q.Get("archived"), "true")
			threads, err := h.store.History.ListThreads(ctx, q.Get("profileId"), archived)
			agentReply(w, 200, map[string]any{"threads": threads}, err, "threads unavailable")
		case http.MethodPost:
			var req struct {
				ProfileID     string `json:"profileId"`
				Title         string `json:"title"`
				ConnectionRef string `json:"connectionRef"`
				Model         string `json:"model"`
			}
			if !h.decodeMutation(w, r, token, true, 16*1024, &req) {
				return
			}
			t, err := h.store.History.CreateThread(ctx, req.ProfileID, req.Title, req.ConnectionRef, req.Model)
			agentReply(w, 201, map[string]any{"thread": t}, err, "")
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "/threads/"):
		sub := strings.TrimPrefix(rel, "/threads/")
		id, action, nested := strings.Cut(sub, "/")
		if !agents.ValidID(id) {
			writeError(w, 404, "thread not found")
			return
		}
		if nested {
			switch action {
			case "messages":
				h.agentV2MessagesAPI(w, r, token, id)
			case "side":
				h.agentV2SideAPI(w, r, token, id)
			case "compact":
				h.agentV2CompactAPI(w, r, token, id)
			default:
				writeError(w, 404, "thread not found")
			}
			return
		}
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 0, 500)
			if err != nil {
				writeError(w, 400, "invalid limit")
				return
			}
			beforeSeq, err := queryPositiveInt(q.Get("beforeSeq"), 0, math.MaxInt)
			if err != nil {
				writeError(w, 400, "invalid beforeSeq")
				return
			}
			detail, err := h.store.History.GetThreadPage(ctx, id, limit, beforeSeq)
			agentReply(w, 200, detail, err, "thread unavailable")
		case http.MethodPatch, http.MethodPut:
			var patch agents.ThreadUpdateInput
			if !h.decodeMutation(w, r, token, true, 16*1024, &patch) {
				return
			}
			t, err := h.store.History.UpdateThread(ctx, id, patch)
			agentReply(w, 200, map[string]any{"thread": t}, err, "")
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			err := h.store.History.DeleteThread(ctx, id)
			agentReply(w, 200, map[string]bool{"deleted": true}, err, "")
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "/approvals":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 50, agents.MaxPendingApprovals)
		if err != nil {
			writeError(w, 400, "invalid limit")
			return
		}
		items, err := h.store.History.ListPendingApprovals(ctx, limit)
		agentReply(w, 200, map[string]any{"approvals": items, "count": len(items)}, err, "approvals unavailable")

	case strings.HasPrefix(rel, "/approvals/"):
		approvalID := strings.TrimPrefix(rel, "/approvals/")
		if approvalID == "" || strings.Contains(approvalID, "/") {
			writeError(w, 404, "approval not found")
			return
		}
		h.agentV2ApprovalAPI(w, r, token, approvalID)

	case rel == "/memories":
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 20, 100)
			if err != nil {
				writeError(w, 400, "invalid limit")
				return
			}
			excludeDrafts := q.Get("excludeDrafts") == "1" || q.Get("excludeDrafts") == "true"
			mems, err := h.store.Memory.Inspect(ctx, q.Get("profileId"), q.Get("q"), q.Get("scope"), excludeDrafts, limit)
			agentReply(w, 200, map[string]any{"memories": mems}, err, "memories unavailable")
		case http.MethodPost:
			var in MemoryInput
			if !h.decodeMutation(w, r, token, true, 32*1024, &in) {
				return
			}
			m, err := h.store.Memory.CreateMemory(ctx, in)
			agentReply(w, 201, map[string]any{"memory": m}, err, "")
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "/memories/"):
		memID := strings.TrimPrefix(rel, "/memories/")
		if memID == "" || strings.Contains(memID, "/") {
			writeError(w, 404, "memory not found")
			return
		}
		switch r.Method {
		case http.MethodPatch:
			var in MemoryUpdateInput
			if !h.decodeMutation(w, r, token, true, 32*1024, &in) {
				return
			}
			m, err := h.store.Memory.UpdateMemory(ctx, memID, in)
			agentReply(w, 200, map[string]any{"memory": m}, err, "")
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			err := h.store.Memory.DeleteMemory(ctx, memID)
			agentReply(w, 200, map[string]bool{"deleted": true}, err, "")
		default:
			writeError(w, 405, "method not allowed")
		}

	default:
		writeError(w, 404, "unknown API operation")
	}
}

func (h *HTTPHandler) agentV2MessagesAPI(w http.ResponseWriter, r *http.Request, token, threadID string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var in AgentV2PromptInput
	if !h.decodeMutation(w, r, token, true, 3*1024*1024, &in) {
		return
	}
	h.serveAgentPrompt(w, r, token, threadID, func(ctx context.Context, emit func(AgentStreamEvent)) (any, error) {
		return h.store.Turns.Run(ctx, threadID, in, emit)
	})
}

func (h *HTTPHandler) serveAgentPrompt(w http.ResponseWriter, r *http.Request, token, threadID string, run func(context.Context, func(AgentStreamEvent)) (any, error)) {
	release, ok := h.acquireAgentV2Turn(w, r)
	if !ok {
		return
	}
	defer release()

	turnCtx, turnCancel := context.WithTimeout(r.Context(), agentV2TurnTimeout)
	defer turnCancel()
	unreg := h.registerSessionStream(tokenHash(token), turnCancel)
	defer unreg()

	var emit, send func(AgentStreamEvent)
	if v2WantsSSE(r) {
		// Commit SSE headers only after the turn has accepted the prompt and route.
		emit = func(event AgentStreamEvent) {
			if send == nil {
				send = startV2SSE(w, turnCancel)
			}
			if event.ThreadID != "" {
				threadID = event.ThreadID
			}
			send(event)
		}
	} else {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	}
	res, err := run(turnCtx, emit)
	if send != nil {
		if err != nil && turnCtx.Err() == nil {
			send(AgentStreamEvent{Type: "error", ThreadID: threadID, Error: err.Error()})
		}
		return
	}
	agentReply(w, 200, res, err, "")
}

func (h *HTTPHandler) agentV2CompactAPI(w http.ResponseWriter, r *http.Request, token, threadID string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.v2Mutation(w, r, token, false) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, 400, "invalid request body")
		return
	}
	var req struct {
		KeepRecent int `json:"keepRecent"`
	}
	if trimmed := strings.TrimSpace(string(body)); trimmed != "" {
		if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
			writeError(w, 415, "JSON content type required")
			return
		}
		decoder := json.NewDecoder(strings.NewReader(trimmed))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			writeError(w, 400, "invalid JSON request")
			return
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			writeError(w, 400, "one JSON object required")
			return
		}
	}
	res, err := h.store.History.CompactThread(r.Context(), threadID, req.KeepRecent)
	agentReply(w, 200, res, err, "")
}

func (h *HTTPHandler) agentV2SideAPI(w http.ResponseWriter, r *http.Request, token, threadID string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var in AgentV2SideInput
	if !h.decodeMutation(w, r, token, true, 48*1024, &in) {
		return
	}
	h.serveAgentPrompt(w, r, token, threadID, func(ctx context.Context, emit func(AgentStreamEvent)) (any, error) {
		return h.store.Turns.SideQuestion(ctx, threadID, in, emit)
	})
}

func (h *HTTPHandler) agentV2ApprovalAPI(w http.ResponseWriter, r *http.Request, token, approvalID string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var req struct {
		Decision string                   `json:"decision"`
		Note     string                   `json:"note"`
		Secret   *AgentV2SecretSubmission `json:"secret,omitempty"`
		Resume   *bool                    `json:"resume"`
	}
	if !h.decodeMutation(w, r, token, true, 16*1024, &req) {
		return
	}
	h.serveAgentPrompt(w, r, token, "", func(ctx context.Context, emit func(AgentStreamEvent)) (any, error) {
		return h.store.Turns.ResolveApproval(ctx, approvalID, req.Decision, req.Note, req.Secret, req.Resume == nil || *req.Resume, emit)
	})
}
