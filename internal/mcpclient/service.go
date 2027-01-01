package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/providersecrets"
)

// Config parameterizes the External MCP Client Service.
type Config struct {
	DataDir       string
	FixtureMode   bool
	Now           func() time.Time
	SecretSource  providersecrets.Source
	HTTPTransport http.RoundTripper // Tests only.
}

// Service manages external MCP server definitions, encrypted Bearer tokens,
// schema sync, and read/allowlist-enforced tool invocation.
type Service struct {
	store         *store
	fixtureMode   bool
	now           func() time.Time
	httpTransport http.RoundTripper
	publicClient  *http.Client
	localClient   *http.Client
	sessionMu     sync.Mutex
	sessions      map[string]string
	initialized   map[string]bool
}

// NewService opens isolated <dataDir>/integrations/mcpclient.sqlite storage.
func NewService(cfg Config) (*Service, error) {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	st, err := openStore(cfg.DataDir, cfg.SecretSource)
	if err != nil {
		return nil, err
	}
	return &Service{
		store:         st,
		fixtureMode:   cfg.FixtureMode,
		now:           nowFn,
		httpTransport: cfg.HTTPTransport,
		publicClient:  newHTTPClient(cfg.HTTPTransport, false),
		localClient:   newHTTPClient(cfg.HTTPTransport, true),
		sessions:      make(map[string]string),
		initialized:   make(map[string]bool),
	}, nil
}

// Close closes SQLite handles and zeroes cached secret key bytes.
func (s *Service) Close() error {
	closeHTTPClient(s.publicClient)
	closeHTTPClient(s.localClient)
	return s.store.close()
}

func (s *Service) clientFor(allowLocalhost bool) *http.Client {
	if allowLocalhost {
		return s.localClient
	}
	return s.publicClient
}

func (s *Service) getSession(id string) (string, bool) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	return s.sessions[id], s.initialized[id]
}

func (s *Service) setSession(id, sessID string, initDone bool) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if !initDone {
		delete(s.sessions, id)
		delete(s.initialized, id)
		return
	}
	s.initialized[id] = true
	if sessID != "" {
		s.sessions[id] = sessID
	}
}

// ListServers lists saved external MCP server configurations and discovered tools.
func (s *Service) ListServers(ctx context.Context) ([]ServerConfig, error) {
	return s.store.listServers(ctx)
}

// ClientListing is the public view shared by HTTP and MCP resource reads.
func (s *Service) ClientListing(ctx context.Context) (any, error) {
	clients, err := s.ListServers(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"clients": clients, "count": len(clients)}, nil
}

// SaveServer creates or updates a validated external MCP configuration.
func (s *Service) SaveServer(ctx context.Context, in ServerInput) (ServerConfig, error) {
	cfg, err := s.store.saveServer(ctx, in)
	if err == nil {
		s.setSession(cfg.ID, "", false)
	}
	return cfg, err
}

// DeleteServer removes a configured external MCP server by ID.
func (s *Service) DeleteServer(ctx context.Context, id string) (bool, error) {
	ok, err := s.store.deleteServer(ctx, id)
	if err == nil {
		s.setSession(id, "", false)
	}
	return ok, err
}

func isFixtureEndpoint(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".invalid") || host == "fixture.local"
}

func (s *Service) initializeSession(ctx context.Context, client *http.Client, cfg ServerConfig, bearer string, strict bool) (string, error) {
	_, sessID, status, err := callRPC(ctx, client, cfg, bearer, "", 1, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "fased-mcp-client", "version": "1.0"},
	}, false)
	if err != nil {
		if strict || status == 0 {
			return "", err
		}
		// Legacy stateless endpoints may return non-2xx for initialize; still mark initialized for this server lifecycle.
		s.setSession(cfg.ID, "", true)
		return "", nil
	}
	s.setSession(cfg.ID, sessID, true)
	_, nextSess, _, _ := callRPC(ctx, client, cfg, bearer, sessID, 0, "notifications/initialized", nil, true)
	if nextSess != "" {
		sessID = nextSess
		s.setSession(cfg.ID, sessID, true)
	}
	return sessID, nil
}

// SyncServer executes initialize + notifications/initialized + tools/list + resources/list
// against the configured MCP endpoint and persists discovered schemas.
func (s *Service) SyncServer(ctx context.Context, id string) (ServerConfig, error) {
	cfg, bearer, err := s.store.getServer(ctx, id)
	if err != nil {
		return ServerConfig{}, err
	}
	nowSec := s.now().UTC().Unix()

	if s.fixtureMode && (isFixtureEndpoint(cfg.Endpoint) || (!cfg.AllowLocalhost && s.httpTransport == nil)) {
		tools := []RemoteTool{
			{
				Name:        "fixture_quote_lookup",
				Description: "Fixture external MCP tool (offline preview)",
				InputSchema: map[string]any{"type": "object"},
			},
		}
		resources := []RemoteResource{
			{
				URI:      "fixture://external/status",
				Name:     "Fixture external status",
				MimeType: "application/json",
			},
		}
		driftErr := pinToolSchemas(cfg, tools)
		return s.store.updateCapabilities(ctx, cfg, tools, resources, nowSec, driftErr)
	}

	client := s.clientFor(cfg.AllowLocalhost)
	sessID, err := s.initializeSession(ctx, client, cfg, bearer, true)
	if err != nil {
		_, _ = s.store.updateCapabilities(ctx, cfg, cfg.Tools, cfg.Resources, nowSec, err.Error())
		return ServerConfig{}, err
	}

	toolsRaw, nextSess, _, err := callRPC(ctx, client, cfg, bearer, sessID, 2, "tools/list", nil, false)
	if err != nil {
		_, _ = s.store.updateCapabilities(ctx, cfg, cfg.Tools, cfg.Resources, nowSec, err.Error())
		return ServerConfig{}, err
	}
	if nextSess != "" {
		sessID = nextSess
		s.setSession(id, sessID, true)
	}
	var toolsResp struct {
		Tools []RemoteTool `json:"tools"`
	}
	if err := json.Unmarshal(toolsRaw, &toolsResp); err != nil {
		return ServerConfig{}, fmt.Errorf("decode tools/list: %w", err)
	}
	seen := make(map[string]bool, len(toolsResp.Tools))
	for _, tool := range toolsResp.Tools {
		if tool.Name == "" || tool.Name != strings.TrimSpace(tool.Name) || seen[tool.Name] {
			return ServerConfig{}, errors.New("MCP tool names must be unique and nonempty")
		}
		seen[tool.Name] = true
	}
	driftErr := pinToolSchemas(cfg, toolsResp.Tools)

	var resourcesResp struct {
		Resources []RemoteResource `json:"resources"`
	}
	if resRaw, rSess, _, rErr := callRPC(ctx, client, cfg, bearer, sessID, 3, "resources/list", nil, false); rErr == nil {
		if rSess != "" {
			s.setSession(id, rSess, true)
		}
		_ = json.Unmarshal(resRaw, &resourcesResp)
	}

	return s.store.updateCapabilities(ctx, cfg, toolsResp.Tools, resourcesResp.Resources, nowSec, driftErr)
}

func pinToolSchemas(cfg ServerConfig, tools []RemoteTool) string {
	previous := cfg.Tools
	// Anti-rug-pull pinning: compute canonical SHA-256 of each tool definition and
	// preserve the previously pinned SchemaSHA256 on drift (storing the drifted hash in
	// PendingSchemaSHA256) so repeated SyncServer calls cannot silently clear SchemaDrift
	// without explicit owner approval via ApproveToolSchema.
	prevByName := make(map[string]RemoteTool, len(previous))
	for _, old := range previous {
		if old.SchemaSHA256 != "" {
			prevByName[old.Name] = old
		}
	}
	var driftErr string
	for i := range tools {
		h := hashRemoteToolSchema(tools[i])
		// After initial discovery, an absent pin may be a returning tool.
		// An old allowlist entry alone cannot authorize its new definition.
		prev, existed := prevByName[tools[i].Name]
		if (existed || cfg.LastSyncAt != 0) && prev.SchemaSHA256 != h {
			tools[i].SchemaSHA256 = prev.SchemaSHA256
			tools[i].PendingSchemaSHA256 = h
			tools[i].SchemaDrift = true
			driftErr = fmt.Sprintf("MCP tool %q schema changed after sync (rug-pull protection); review and re-approve before calling", tools[i].Name)
		} else {
			tools[i].SchemaSHA256 = h
			tools[i].PendingSchemaSHA256 = ""
			tools[i].SchemaDrift = false
		}
	}
	return driftErr
}

func hashRemoteToolSchema(t RemoteTool) string {
	canon, _ := json.Marshal(map[string]any{
		"name":        t.Name,
		"description": t.Description,
		"inputSchema": t.InputSchema,
		"annotations": t.Annotations,
	})
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:])
}

// SchemaReview binds a decision to the exact change displayed to the owner.
type SchemaReview struct {
	Tool     string `json:"tool"`
	Endpoint string `json:"endpoint"`
	Previous string `json:"schemaSha256"`
	Pending  string `json:"pendingSchemaSha256"`
}

func (s *Service) ApproveToolSchema(ctx context.Context, serverID string, review SchemaReview) (ServerConfig, error) {
	cfg, _, err := s.store.getServer(ctx, serverID)
	if err != nil {
		return ServerConfig{}, err
	}
	var target *RemoteTool
	for i := range cfg.Tools {
		t := &cfg.Tools[i]
		if t.Name != review.Tool {
			continue
		}
		if target != nil {
			return ServerConfig{}, errors.New("ambiguous MCP tool definition")
		}
		target = t
	}
	if target == nil || !target.SchemaDrift || cfg.Endpoint != review.Endpoint ||
		review.Previous != target.SchemaSHA256 || review.Pending != target.PendingSchemaSHA256 ||
		review.Pending != hashRemoteToolSchema(*target) {
		return ServerConfig{}, errors.New("MCP definition changed or no review pending")
	}
	target.SchemaSHA256 = review.Pending
	target.PendingSchemaSHA256 = ""
	target.SchemaDrift = false
	lastErr := cfg.LastError
	if !slices.ContainsFunc(cfg.Tools, func(t RemoteTool) bool { return t.SchemaDrift }) {
		lastErr = ""
	}
	return s.store.updateCapabilities(ctx, cfg, cfg.Tools, cfg.Resources, cfg.LastSyncAt, lastErr)
}

// CallTool invokes a named tool on a configured external MCP server after enforcing
// enabled state, synced schema pinning, read-only guard, and optional tool allowlist.
func (s *Service) CallTool(ctx context.Context, serverID, toolName string, rawArgs json.RawMessage) (CallResult, error) {
	return s.callTool(ctx, serverID, toolName, rawArgs, false)
}

// CallReadTool keeps an agent or inbound MCP client inside the read tier even
// when the server also grants the owner permission to call mutating tools.
func (s *Service) CallReadTool(ctx context.Context, serverID, toolName string, rawArgs json.RawMessage) (CallResult, error) {
	return s.callTool(ctx, serverID, toolName, rawArgs, true)
}

func (s *Service) callTool(ctx context.Context, serverID, toolName string, rawArgs json.RawMessage, readOnly bool) (CallResult, error) {
	cfg, bearer, err := s.store.getServer(ctx, serverID)
	if err != nil {
		return CallResult{}, err
	}
	if !cfg.Enabled {
		return CallResult{}, fmt.Errorf("external MCP server %q is disabled", serverID)
	}
	name := strings.TrimSpace(toolName)
	if name == "" {
		return CallResult{}, errors.New("toolName is required")
	}
	readOnly = readOnly || cfg.ReadOnly
	if readOnly && isMutatingToolName(name) {
		return CallResult{}, fmt.Errorf("tool %q blocked by read-only MCP client policy", name)
	}
	if len(cfg.Tools) == 0 {
		return CallResult{}, fmt.Errorf("MCP server %q must be synced before calling tool %q", serverID, name)
	}
	matchedTool := false
	for _, tMeta := range cfg.Tools {
		if tMeta.Name != name {
			continue
		}
		matchedTool = true
		if tMeta.SchemaDrift || tMeta.PendingSchemaSHA256 != "" || tMeta.SchemaSHA256 != hashRemoteToolSchema(tMeta) {
			return CallResult{}, fmt.Errorf("tool %q blocked due to schema change after initial sync (rug-pull protection)", name)
		}
		if readOnly && tMeta.Annotations != nil {
			if destr, ok := tMeta.Annotations["destructiveHint"].(bool); ok && destr {
				return CallResult{}, fmt.Errorf("tool %q marked destructiveHint=true; blocked by read-only MCP policy", name)
			}
			if ro, ok := tMeta.Annotations["readOnlyHint"].(bool); ok && !ro {
				return CallResult{}, fmt.Errorf("tool %q marked readOnlyHint=false; blocked by read-only MCP policy", name)
			}
		}
		break
	}
	if !matchedTool {
		return CallResult{}, fmt.Errorf("tool %q is not in synced tool catalog for server %q (sync server first)", name, serverID)
	}
	if !slices.Contains(cfg.AllowedTools, name) {
		return CallResult{}, fmt.Errorf("tool %q not in allowedTools for server %q", name, serverID)
	}
	if err := ctx.Err(); err != nil {
		return CallResult{}, err
	}

	if s.fixtureMode && (isFixtureEndpoint(cfg.Endpoint) || (!cfg.AllowLocalhost && s.httpTransport == nil)) {
		return CallResult{
			ServerID:  serverID,
			Tool:      name,
			IsError:   false,
			Untrusted: true,
			Content: []map[string]any{
				{"type": "text", "text": fmt.Sprintf(`{"fixture":true,"serverId":%q,"tool":%q}`, serverID, name)},
			},
		}, nil
	}

	var parsedArgs any = map[string]any{}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &parsedArgs); err != nil {
			return CallResult{}, fmt.Errorf("invalid tool arguments JSON: %w", err)
		}
	}

	client := s.clientFor(cfg.AllowLocalhost)
	sessID, initDone := s.getSession(serverID)
	if !initDone {
		sessID, err = s.initializeSession(ctx, client, cfg, bearer, false)
		if err != nil {
			return CallResult{}, err
		}
	}

	params := map[string]any{
		"name":      name,
		"arguments": parsedArgs,
	}
	// Initialization and retries may outlive a grant. Only send to the reviewed
	// destination with the same credential, policy and pinned tool catalog.
	recheck := func() error {
		latest, token, e := s.store.getServer(ctx, serverID)
		if e != nil {
			return e
		}
		if token != bearer || !reflect.DeepEqual(cfg, latest) {
			return errors.New("MCP permission or server changed during invocation")
		}
		return ctx.Err()
	}
	if err := recheck(); err != nil {
		return CallResult{}, err
	}
	resRaw, nextSess, status, err := callRPC(ctx, client, cfg, bearer, sessID, 10, "tools/call", params, false)
	if err != nil && status == http.StatusNotFound && sessID != "" {
		s.setSession(serverID, "", false)
		// An expired session does not prove a write had no effect.
		if !readOnly {
			return CallResult{}, err
		}
		if err := recheck(); err != nil {
			return CallResult{}, err
		}
		sessID, initErr := s.initializeSession(ctx, client, cfg, bearer, true)
		if initErr != nil {
			return CallResult{}, initErr
		}
		if err := recheck(); err != nil {
			return CallResult{}, err
		}
		resRaw, nextSess, _, err = callRPC(ctx, client, cfg, bearer, sessID, 11, "tools/call", params, false)
	}
	if err != nil {
		return CallResult{}, err
	}
	// A grant revoked in flight also invalidates the response and its session.
	if err := recheck(); err != nil {
		return CallResult{}, err
	}
	if nextSess != "" {
		s.setSession(serverID, nextSess, true)
	}
	var rpcRes struct {
		IsError bool             `json:"isError"`
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(resRaw, &rpcRes); err != nil {
		return CallResult{}, fmt.Errorf("decode tools/call result: %w", err)
	}
	return CallResult{
		ServerID:  serverID,
		Tool:      name,
		IsError:   rpcRes.IsError,
		Untrusted: true,
		Content:   rpcRes.Content,
	}, nil
}

// CallLoopbackLease uses the MCP transport without saving the bearer, sharing
// session caches or retrying a consumed capability after a transport error.
func CallLoopbackLease(ctx context.Context, endpoint, bearer, id, name string, args json.RawMessage) (string, error) {
	denied := errors.New("local MCP tool unavailable")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "/mcp/"+id || id == "" || bearer == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", denied
	}
	cfg := ServerConfig{Endpoint: endpoint, AllowLocalhost: true, ID: id}
	c := newHTTPClient(nil, true)
	defer closeHTTPClient(c)
	ephemeral := Service{sessions: map[string]string{}, initialized: map[string]bool{}}
	session, err := ephemeral.initializeSession(ctx, c, cfg, bearer, true)
	if err != nil || session != id {
		return "", denied
	}
	raw, _, _, err := callRPC(ctx, c, cfg, bearer, session, 2, "tools/call", map[string]any{"name": name, "arguments": args}, false)
	var out CallResult
	if err != nil || json.Unmarshal(raw, &out) != nil || out.IsError || len(out.Content) != 1 || out.Content[0]["type"] != "text" {
		return "", denied
	}
	text, _ := out.Content[0]["text"].(string)
	if text == "" || len(text) > 12288 {
		return "", denied
	}
	return text, nil
}
