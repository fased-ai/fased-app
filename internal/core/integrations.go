package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/mcpclient"
)

func (s *Store) mcpClientService() (*mcpclient.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.mcpClientSvc.get(s, func(in serviceInputs) (*mcpclient.Service, error) {
		return mcpclient.NewService(mcpclient.Config{
			DataDir:       in.dir,
			FixtureMode:   in.fixture,
			Now:           in.now,
			SecretSource:  s.taskSecrets,
			HTTPTransport: s.mcpClientTransport,
		})
	})
}

func (h *HTTPHandler) mcpClientsAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "mcpclient", 120) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.mcpClientService()
	if err != nil {
		writeError(w, 500, "external MCP client service unavailable")
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/v1/mcp/clients")
	if strings.Contains(path, "//") || strings.Contains(strings.ToLower(r.URL.RawPath), "%2f") {
		writeError(w, 404, "unknown external MCP client route")
		return
	}
	id, action, sub := strings.Cut(strings.Trim(path, "/"), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var result any
	switch {
	case id == "":
		switch r.Method {
		case http.MethodGet:
			result, err = svc.ClientListing(ctx)
			if err != nil {
				writeError(w, 500, "external MCP servers unavailable")
				return
			}
		case http.MethodPut:
			var in mcpclient.ServerInput
			if !h.decodeMutation(w, r, token, true, 16*1024, &in) {
				return
			}
			result, err = svc.SaveServer(ctx, in)
		default:
			writeError(w, 405, "method not allowed")
			return
		}
	case !sub:
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var deleted bool
		deleted, err = svc.DeleteServer(ctx, id)
		if err == nil && !deleted {
			err = os.ErrNotExist
		}
		result = map[string]any{"deleted": deleted, "id": id}
	case action == "sync", action == "approve-schema", action == "call":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, action != "sync") {
			return
		}
		switch action {
		case "sync":
			result, err = svc.SyncServer(ctx, id)
		case "approve-schema":
			var body struct {
				Tool string `json:"tool"`
			}
			if !decodeJSON(w, r, &body) {
				return
			}
			result, err = svc.ApproveToolSchema(ctx, id, body.Tool)
		case "call":
			var body struct {
				Tool      string          `json:"tool"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if !decodeJSON(w, r, &body) {
				return
			}
			result, err = svc.CallTool(ctx, id, body.Tool, body.Arguments)
		}
	default:
		writeError(w, 404, "unknown external MCP client route")
		return
	}
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, 404, "external MCP server not found")
	} else if err != nil {
		writeError(w, 400, err.Error())
	} else {
		writeJSON(w, 200, result)
	}
}

func toolCallExternalMCP(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ServerID  string          `json:"serverId"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.ServerID) == "" || strings.TrimSpace(args.Tool) == "" {
		return nil, errors.New("call_external_mcp_tool requires serverId and tool")
	}
	svc, err := s.mcpClientService()
	if err != nil {
		return nil, err
	}
	return svc.CallReadTool(ctx, args.ServerID, args.Tool, args.Arguments)
}
