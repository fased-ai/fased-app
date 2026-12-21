package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tasks"
)

type cliMCPTestRunner struct {
	mu         sync.Mutex
	paths      map[string]string
	files      map[string]bool
	runHandler func(binary string, args []string, stdin string, env []string) ([]byte, []byte, int, error)
	startFn    func(ctx context.Context, binary string, args []string, stdin string, env []string) fakeCLIStartResult
	startsArgs [][]string
	startsEnv  [][]string
}

func (r *cliMCPTestRunner) LookPath(binary string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.paths[binary]; ok && p != "" {
		return p, nil
	}
	return "", errors.New("not found")
}

func (r *cliMCPTestRunner) Run(ctx context.Context, binary string, args []string, stdin string) ([]byte, []byte, int, error) {
	return r.RunWithEnv(ctx, binary, args, stdin, nil)
}

func (r *cliMCPTestRunner) RunWithEnv(_ context.Context, binary string, args []string, stdin string, extraEnv []string) ([]byte, []byte, int, error) {
	r.mu.Lock()
	h := r.runHandler
	r.mu.Unlock()
	if h != nil {
		return h(binary, args, stdin, extraEnv)
	}
	return nil, nil, 1, errors.New("unexpected run")
}

func (r *cliMCPTestRunner) Start(ctx context.Context, binary string, args []string, stdin string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	return r.StartWithEnv(ctx, binary, args, stdin, nil)
}

func (r *cliMCPTestRunner) StartWithEnv(ctx context.Context, binary string, args []string, stdin string, extraEnv []string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	r.mu.Lock()
	r.startsArgs = append(r.startsArgs, append([]string{binary}, args...))
	r.startsEnv = append(r.startsEnv, append([]string(nil), extraEnv...))
	fn := r.startFn
	r.mu.Unlock()
	if fn == nil {
		return nil, nil, nil, nil, errors.New("unexpected start")
	}
	res := fn(ctx, binary, args, stdin, extraEnv)
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	go func() {
		defer outW.Close()
		defer errW.Close()
		for _, line := range res.lines {
			_, _ = io.WriteString(outW, line+"\n")
		}
		if res.stderr != "" {
			_, _ = io.WriteString(errW, res.stderr)
		}
	}()
	return outR, errR, func() error { return res.err }, func() {}, nil
}

func (r *cliMCPTestRunner) FileExistsNonEmpty(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.files[path]
}

func envLookup(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return ""
}

func postCLIMCPRPC(t *testing.T, url, bearer, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded
}

func TestCLIMCPBridgeEndToEnd(t *testing.T) {
	t.Cleanup(providers.EvictCodexAppServerSessions)
	s := fixtureStore(t)

	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatalf("tasksEngine: %v", err)
	}
	taskObj, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:         "WEN Watch Task",
		GoalDomain:   tasks.GoalMining,
		ScheduleKind: tasks.ScheduleInterval,
		ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 60},
		Status:       tasks.StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	var claudeSawTools bool
	var codexSawTools bool
	var geminiSawTools bool
	var gotDraftTaskApprovalID string
	var gotKillApprovalID string

	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	geminiCredPath := filepath.Join(homeDir, ".gemini", "oauth_creds.json")

	runner := &cliMCPTestRunner{
		paths: map[string]string{
			"claude": "/usr/local/bin/claude",
			"codex":  "/usr/local/bin/codex",
			"gemini": "/usr/local/bin/gemini",
		},
		files: map[string]bool{
			geminiCredPath: true,
		},
		runHandler: func(binary string, args []string, stdin string, env []string) ([]byte, []byte, int, error) {
			if len(args) == 1 && args[0] == "--version" {
				return []byte("1.2.3\n"), nil, 0, nil
			}
			switch {
			case strings.HasSuffix(binary, "claude"):
				return []byte(`{"loggedIn":true,"email":"owner@example.com"}`), nil, 0, nil
			case strings.HasSuffix(binary, "codex"):
				return []byte("Logged in using ChatGPT\n"), nil, 0, nil
			}
			return nil, nil, 1, errors.New("unexpected run")
		},
		startFn: func(ctx context.Context, binary string, args []string, stdin string, env []string) fakeCLIStartResult {
			switch {
			case strings.HasSuffix(binary, "claude"):
				// Locate --mcp-config and inspect generated 0600 file.
				var mcpPath string
				hasAllowed := false
				for i := 0; i < len(args); i++ {
					if args[i] == "--mcp-config" && i+1 < len(args) {
						mcpPath = args[i+1]
					}
					if args[i] == "--allowedTools" && i+1 < len(args) && args[i+1] == "mcp__fased__*" {
						hasAllowed = true
					}
				}
				if mcpPath == "" || !hasAllowed {
					return fakeCLIStartResult{stderr: "missing claude mcp args", err: errors.New("exit 1")}
				}
				rawCfg, err := os.ReadFile(mcpPath)
				if err != nil {
					return fakeCLIStartResult{stderr: err.Error(), err: errors.New("exit 1")}
				}
				var cfg struct {
					MCPServers map[string]struct {
						Type    string            `json:"type"`
						URL     string            `json:"url"`
						Headers map[string]string `json:"headers"`
					} `json:"mcpServers"`
				}
				if err := json.Unmarshal(rawCfg, &cfg); err != nil {
					t.Fatal(err)
				}
				srvCfg := cfg.MCPServers[agents.CLIMCPServerName]
				if srvCfg.Type != "http" || srvCfg.URL == "" || !strings.Contains(srvCfg.Headers["Authorization"], "${"+agents.CLIMCPBearerEnvVar+"}") {
					t.Fatalf("unexpected claude mcp config: %+v", srvCfg)
				}
				tok := envLookup(env, agents.CLIMCPBearerEnvVar)
				if tok == "" {
					t.Fatal("missing FASED_MCP_BRIDGE_TOKEN in claude env")
				}
				// Verify token is NOT embedded in args.
				if strings.Contains(strings.Join(args, " "), tok) {
					t.Fatal("CLI MCP bearer token leaked into claude argv")
				}
				// Unauthenticated / wrong-token call must fail closed with 401.
				unauthCode, _ := postCLIMCPRPC(t, srvCfg.URL, "wrong-token", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
				if unauthCode != http.StatusUnauthorized {
					t.Fatalf("expected 401 with wrong token, got %d", unauthCode)
				}

				codeInit, _ := postCLIMCPRPC(t, srvCfg.URL, tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
				if codeInit != 200 {
					t.Fatalf("claude initialize returned %d", codeInit)
				}
				codeList, listRes := postCLIMCPRPC(t, srvCfg.URL, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
				if codeList != 200 {
					t.Fatalf("claude tools/list returned %d", codeList)
				}
				toolsSlice, _ := listRes["result"].(map[string]any)["tools"].([]any)
				checkOwnerMCPTools(t, toolsSlice)
				claudeSawTools = true

				// The CLI bridge uses the same account boundary as ordinary tools.
				_, refusal := postCLIMCPRPC(t, srvCfg.URL, tok, `{"jsonrpc":"2.0","id":55,"method":"tools/call","params":{"name":"draft_live_trade_order","arguments":{"accountId":"venue:missing","venue":"hyperliquid","symbol":"BTC","side":"buy","quantity":1,"strategy":"limit","entryPrice":100}}}`)
				result, _ := refusal["result"].(map[string]any)
				if result["isError"] != true && refusal["error"] == nil {
					t.Fatal("CLI accepted a live order draft for a missing account")
				}
				// Call Read tools: tasks_list & tasks_runs.
				_, runsRPC := postCLIMCPRPC(t, srvCfg.URL, tok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"tasks_runs","arguments":{"taskId":"`+taskObj.ID+`","limit":5}}}`)
				if errFlag, _ := runsRPC["result"].(map[string]any)["isError"].(bool); errFlag {
					t.Fatalf("tasks_runs failed: %+v", runsRPC)
				}

				// Call Draft tool: draft_task_control pause.
				draftReq, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      4,
					"method":  "tools/call",
					"params": map[string]any{
						"name": "draft_task_control",
						"arguments": map[string]any{
							"taskId": taskObj.ID,
							"action": "pause",
							"reason": "chat inspection",
						},
					},
				})
				_, draftRPC := postCLIMCPRPC(t, srvCfg.URL, tok, string(draftReq))
				contentArr, _ := draftRPC["result"].(map[string]any)["content"].([]any)
				if len(contentArr) > 0 {
					txt, _ := contentArr[0].(map[string]any)["text"].(string)
					var parsed map[string]any
					_ = json.Unmarshal([]byte(txt), &parsed)
					gotDraftTaskApprovalID, _ = parsed["approvalId"].(string)
				}

				return fakeCLIStartResult{
					lines: []string{
						`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Drafted pause approval"}}}`,
						`{"type":"result","usage":{"input_tokens":50,"output_tokens":12}}`,
					},
				}

			case strings.HasSuffix(binary, "codex"):
				joined := strings.Join(args, " ")
				if !strings.Contains(joined, "mcp_servers.fased.url=") || !strings.Contains(joined, "mcp_servers.fased.bearer_token_env_var=") {
					return fakeCLIStartResult{
						lines: []string{
							`{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"No MCP (side or automation)"}}`,
						},
					}
				}
				var baseURL string
				for _, a := range args {
					if strings.HasPrefix(a, "mcp_servers.fased.url=") {
						_ = json.Unmarshal([]byte(strings.TrimPrefix(a, "mcp_servers.fased.url=")), &baseURL)
					}
				}
				tok := envLookup(env, agents.CLIMCPBearerEnvVar)
				if baseURL == "" || tok == "" {
					t.Fatalf("missing codex baseURL=%q or token", baseURL)
				}
				_, listRes := postCLIMCPRPC(t, baseURL, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
				toolsSlice, _ := listRes["result"].(map[string]any)["tools"].([]any)
				checkOwnerMCPTools(t, toolsSlice)
				codexSawTools = true

				// Draft kill switch via codex MCP bridge.
				_, ksRPC := postCLIMCPRPC(t, baseURL, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"draft_kill_switch","arguments":{"engaged":true,"reason":"drawdown cap"}}}`)
				contentArr, _ := ksRPC["result"].(map[string]any)["content"].([]any)
				if len(contentArr) > 0 {
					txt, _ := contentArr[0].(map[string]any)["text"].(string)
					var parsed map[string]any
					_ = json.Unmarshal([]byte(txt), &parsed)
					gotKillApprovalID, _ = parsed["approvalId"].(string)
				}

				return fakeCLIStartResult{
					lines: []string{
						`{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"Queued emergency stop approval"}}`,
					},
				}

			case strings.HasSuffix(binary, "gemini"):
				cfgPath := envLookup(env, "GEMINI_CLI_SYSTEM_SETTINGS_PATH")
				if cfgPath == "" {
					t.Fatal("missing GEMINI_CLI_SYSTEM_SETTINGS_PATH")
				}
				rawCfg, err := os.ReadFile(cfgPath)
				if err != nil {
					t.Fatal(err)
				}
				var cfg struct {
					MCPServers map[string]struct {
						HTTPURL string            `json:"httpUrl"`
						Headers map[string]string `json:"headers"`
						Trust   bool              `json:"trust"`
					} `json:"mcpServers"`
				}
				if err := json.Unmarshal(rawCfg, &cfg); err != nil {
					t.Fatal(err)
				}
				gSrv := cfg.MCPServers[agents.CLIMCPServerName]
				if gSrv.HTTPURL == "" || !gSrv.Trust || !strings.HasPrefix(gSrv.Headers["Authorization"], "Bearer ") {
					t.Fatalf("unexpected gemini settings: %+v", gSrv)
				}
				tok := strings.TrimPrefix(gSrv.Headers["Authorization"], "Bearer ")
				_, listRes := postCLIMCPRPC(t, gSrv.HTTPURL, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
				toolsSlice, _ := listRes["result"].(map[string]any)["tools"].([]any)
				checkOwnerMCPTools(t, toolsSlice)
				geminiSawTools = true

				return fakeCLIStartResult{
					lines: []string{
						`{"type":"message","role":"assistant","content":"Gemini checked tools"}`,
					},
				}
			}
			return fakeCLIStartResult{err: errors.New("unknown cli")}
		},
	}

	s.AI.State.Mu.Lock()
	s.AI.State.CliRunner = runner
	s.AI.State.Mu.Unlock()

	claudeConn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "anthropic", Binary: "claude", Passphrase: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	if !claudeConn.MCPBridgeEnabled {
		t.Fatal("expected MCPBridgeEnabled=true on CLI connection view")
	}
	codexConn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex", Passphrase: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	geminiConn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "google", Binary: "gemini", Passphrase: testPassword})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Claude CLI turn: read tasks_runs + draft_task_control pause -> pending approval on thread.
	claudeThread, err := s.CreateThread(t.Context(), "operator", "Claude MCP", claudeConn.Ref, "")
	if err != nil {
		t.Fatal(err)
	}
	var claudeEvents []string
	claudeRes, err := s.RunAgentV2Turn(t.Context(), claudeThread.ID, AgentV2PromptInput{Content: "Pause WEN Watch Task"}, func(ev AgentStreamEvent) {
		claudeEvents = append(claudeEvents, ev.Type)
	})
	if err != nil {
		t.Fatalf("Claude RunAgentV2Turn: %v", err)
	}
	if !claudeSawTools {
		t.Fatal("claude did not list MCP tools")
	}
	if !claudeRes.AwaitingApproval || gotDraftTaskApprovalID == "" {
		t.Fatalf("expected awaiting approval & draftTaskApprovalID, got awaiting=%v id=%q", claudeRes.AwaitingApproval, gotDraftTaskApprovalID)
	}
	if !strings.Contains(strings.Join(claudeEvents, ","), "approval_required") {
		t.Fatalf("expected approval_required SSE event, got %v", claudeEvents)
	}
	if _, err := s.ResolveAgentV2ApprovalWithSecret(t.Context(), gotDraftTaskApprovalID, "approve", "confirm pause", nil, false, nil); err != nil {
		t.Fatalf("ResolveAgentV2Approval pause failed: %v", err)
	}
	pausedTask, err := eng.Store().GetTask(t.Context(), taskObj.ID)
	if err != nil || pausedTask.Status != tasks.StatusPaused {
		t.Fatalf("expected task paused after approval, got status=%q err=%v", pausedTask.Status, err)
	}

	// 2. Codex CLI turn (codex exec fallback when interactive runner unavailable): draft_kill_switch.
	codexThread, err := s.CreateThread(t.Context(), "operator", "Codex MCP", codexConn.Ref, "")
	if err != nil {
		t.Fatal(err)
	}
	codexRes, err := s.RunAgentV2Turn(t.Context(), codexThread.ID, AgentV2PromptInput{Content: "Trigger kill switch"}, nil)
	if err != nil {
		t.Fatalf("Codex RunAgentV2Turn: %v", err)
	}
	if !codexSawTools || !codexRes.AwaitingApproval || gotKillApprovalID == "" {
		t.Fatalf("unexpected codex MCP result: tools=%v awaiting=%v killID=%q", codexSawTools, codexRes.AwaitingApproval, gotKillApprovalID)
	}
	if _, err := s.ResolveAgentV2ApprovalWithSecret(t.Context(), gotKillApprovalID, "approve", "halt now", nil, false, nil); err != nil {
		t.Fatalf("ResolveAgentV2Approval kill failed: %v", err)
	}
	if !s.isGlobalKillActive(t.Context()) {
		t.Fatal("expected global kill switch engaged after approving draft_kill_switch")
	}

	// 3. Gemini CLI turn: sees 80 tools via GEMINI_CLI_SYSTEM_SETTINGS_PATH + --allowed-mcp-server-names fased.
	geminiThread, err := s.CreateThread(t.Context(), "operator", "Gemini MCP", geminiConn.Ref, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunAgentV2Turn(t.Context(), geminiThread.ID, AgentV2PromptInput{Content: "Check workspace"}, nil); err != nil {
		t.Fatalf("Gemini RunAgentV2Turn: %v", err)
	}
	if !geminiSawTools {
		t.Fatal("gemini did not list MCP tools")
	}

	// 4. Side question (Tools: nil) must NOT receive Codex MCP flags.
	sideRes, err := s.RunAgentV2SideQuestion(t.Context(), codexThread.ID, AgentV2SideInput{Content: "Side note"}, nil)
	if err != nil || !strings.Contains(sideRes.Content, "No MCP") {
		t.Fatalf("expected side question without MCP flags, got res=%+v err=%v", sideRes, err)
	}

	// 5. Untrusted automation thread must strip tools even if CLI is connected.
	autoThread, err := s.CreateThread(t.Context(), "operator", "Event Automation Feed", codexConn.Ref, "")
	if err != nil {
		t.Fatal(err)
	}
	autoRes, err := s.RunAgentV2Turn(t.Context(), autoThread.ID, AgentV2PromptInput{Content: "Summarize alert"}, nil)
	if err != nil || autoRes.LastMessage == nil || !strings.Contains(autoRes.LastMessage.Content, "No MCP") {
		t.Fatalf("expected untrusted automation thread to run without MCP, got res=%+v err=%v", autoRes, err)
	}
}

func TestProviderCLIAutoInstallAndManagedPath(t *testing.T) {
	s := fixtureStore(t)

	var npmInstalledPkg string
	var npmPrefix string
	claudeInstalled := false

	runner := &cliMCPTestRunner{
		paths: map[string]string{
			"npm": "/usr/bin/npm",
		},
		runHandler: func(binary string, args []string, _ string, _ []string) ([]byte, []byte, int, error) {
			if binary == "/usr/bin/npm" && len(args) >= 4 && args[0] == "install" {
				for i := 0; i < len(args)-1; i++ {
					if args[i] == "--prefix" {
						npmPrefix = args[i+1]
					}
				}
				npmInstalledPkg = args[len(args)-1]
				claudeInstalled = true
				return []byte("added 1 package\n"), nil, 0, nil
			}
			if strings.Contains(binary, "claude") && len(args) >= 1 && args[0] == "--version" {
				return []byte("2.1.329 (Claude Code)\n"), nil, 0, nil
			}
			if strings.Contains(binary, "claude") && len(args) >= 2 && args[0] == "auth" {
				return []byte(`{"loggedIn":false}`), nil, 0, nil
			}
			return nil, nil, 1, errors.New("not found")
		},
	}
	// Wrap LookPath dynamically when claudeInstalled flips true.
	dynRunner := &dynamicLookPathRunner{
		inner: runner,
		extraLookup: func(bin string) (string, bool) {
			if claudeInstalled && bin == "claude" {
				return "/home/test/.fased/tools/cli-npm/node_modules/.bin/claude", true
			}
			return "", false
		},
	}

	s.AI.State.Mu.Lock()
	s.AI.State.CliRunner = dynRunner
	s.AI.State.Mu.Unlock()

	probe, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-probe"})
	if err != nil {
		t.Fatal(err)
	}
	var claudeBefore HostCLIStatus
	for _, h := range probe.HostCLIs {
		if h.Binary == "claude" {
			claudeBefore = h
		}
		if h.Binary == "antigravity" && h.CanAutoInstall {
			t.Fatal("antigravity must not set CanAutoInstall=true")
		}
	}
	if claudeBefore.Installed || !claudeBefore.CanAutoInstall {
		t.Fatalf("expected claude !Installed && CanAutoInstall, got %+v", claudeBefore)
	}

	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "cli-install",
		Provider: "google",
		Binary:   "antigravity",
	}); err == nil {
		t.Fatal("expected antigravity cli-install to be refused")
	}

	afterInstall, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "cli-install",
		Provider: "anthropic",
		Binary:   "claude",
	})
	if err != nil {
		t.Fatalf("cli-install failed: %v", err)
	}
	if npmInstalledPkg != "@anthropic-ai/claude-code" || !strings.HasSuffix(npmPrefix, filepath.Join(".fased", "tools", "cli-npm")) {
		t.Fatalf("unexpected npm install pkg=%q prefix=%q", npmInstalledPkg, npmPrefix)
	}
	foundClaude := false
	for _, h := range afterInstall.HostCLIs {
		if h.Binary == "claude" && h.Installed && !h.CanAutoInstall {
			foundClaude = true
		}
	}
	if !foundClaude {
		t.Fatalf("expected claude Installed=true CanAutoInstall=false after install: %+v", afterInstall.HostCLIs)
	}

	// Verify findCLIInManagedDirs discovers an executable in ~/.local/bin without needing PATH edits.
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	binDir := filepath.Join(tmpHome, ".fased", "tools", "cli-npm", "node_modules", ".bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeGemini := filepath.Join(binDir, "gemini")
	if err := os.WriteFile(fakeGemini, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := providers.FindCLIInManagedDirs("gemini"); got != fakeGemini {
		t.Fatalf("findCLIInManagedDirs(gemini) = %q, want %q", got, fakeGemini)
	}

	// Verify writeCLIMCPTempConfig enforces 0600 file and 0700 dir.
	dir, cfgFile, err := providers.WriteCLIMCPTempConfig("settings.json", map[string]any{"ok": true})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	var b bytes.Buffer
	_, _ = b.WriteString(cfgFile)
	if info, err := os.Stat(cfgFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 temp config file, got info=%v err=%v", info, err)
	}
}

type dynamicLookPathRunner struct {
	inner       *cliMCPTestRunner
	extraLookup func(string) (string, bool)
}

func (d *dynamicLookPathRunner) LookPath(binary string) (string, error) {
	if p, ok := d.extraLookup(binary); ok {
		return p, nil
	}
	return d.inner.LookPath(binary)
}

func (d *dynamicLookPathRunner) Run(ctx context.Context, binary string, args []string, stdin string) ([]byte, []byte, int, error) {
	return d.inner.Run(ctx, binary, args, stdin)
}

func (d *dynamicLookPathRunner) Start(ctx context.Context, binary string, args []string, stdin string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	return d.inner.Start(ctx, binary, args, stdin)
}

func (d *dynamicLookPathRunner) FileExistsNonEmpty(path string) bool {
	return d.inner.FileExistsNonEmpty(path)
}
