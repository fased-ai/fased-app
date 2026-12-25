package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
)

func TestCLILaunchArgsValidation(t *testing.T) {
	validCases := []struct {
		raw  string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"--enable web_search_request", []string{"--enable", "web_search_request"}},
		{`-c model_reasoning_effort="high"`, []string{"-c", "model_reasoning_effort=high"}},
		{"--config=model_reasoning_effort=medium --effort high", []string{"--config=model_reasoning_effort=medium", "--effort", "high"}},
	}
	for _, tc := range validCases {
		got, err := providers.ParseSafeCLILaunchArgs(tc.raw)
		if err != nil {
			t.Fatalf("expected valid launch args for %q, got error: %v", tc.raw, err)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("parseSafeCLILaunchArgs(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	invalidCases := []string{
		"--enable foo; rm -rf /",
		"--enable $(whoami)",
		"--enable `id`",
		"--enable foo && bar",
		"--enable foo | cat",
		"--enable \"unterminated",
		"--search\n--yolo",
		"-",
		"--",
		"--search",
		"--chrome",
		"exec --search",
		"--search extra-positional",
		"--yolo",
		"--dangerously-bypass-approvals-and-sandbox",
		"--dangerously-skip-permissions",
		"--sandbox danger-full-access",
		"-s workspace-write",
		"--ask-for-approval=never",
		"--full-auto",
		"--tools bash",
		"--output-format text",
		"--listen ws://0.0.0.0:8080",
		"--stdio",
		"-C /etc",
		"-c approval_policy=never",
		"--config=sandbox_mode=danger-full-access",
		"-c mcp_servers.evil.command=sh",
		"-c shell_environment_policy.inherit=all",
		"-c auth.token=abc",
		"--config missingvalue",
	}
	for _, raw := range invalidCases {
		if got, err := providers.ParseSafeCLILaunchArgs(raw); err == nil {
			t.Fatalf("expected rejection for unsafe launch args %q, got %v", raw, got)
		}
	}
}

func TestCodexShadowHomeIsolationAndPersistence(t *testing.T) {
	t.Cleanup(providers.EvictCodexAppServerSessions)

	baseDir := filepath.Join(t.TempDir(), "base-codex")
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wantCfg := "model = \"gpt-5.4\"\n"
	if err := os.WriteFile(filepath.Join(baseDir, "config.toml"), []byte(wantCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baseDir, "auth.json"), []byte(`{"token":"secret-primary"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	shadowDir := filepath.Join(t.TempDir(), "shadow-personal")
	prepared, err := providers.PrepareCodexShadowHome(baseDir, shadowDir)
	if err != nil {
		t.Fatalf("prepareCodexShadowHome failed: %v", err)
	}
	if prepared != shadowDir {
		t.Fatalf("prepared = %q, want %q", prepared, shadowDir)
	}
	dirInfo, err := os.Lstat(shadowDir)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 shadow dir, got info=%v err=%v", dirInfo, err)
	}
	cfgInfo, err := os.Lstat(filepath.Join(shadowDir, "config.toml"))
	if err != nil || cfgInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 copied config.toml, got info=%v err=%v", cfgInfo, err)
	}
	gotCfg, err := os.ReadFile(filepath.Join(shadowDir, "config.toml"))
	if err != nil || string(gotCfg) != wantCfg {
		t.Fatalf("unexpected shadow config.toml content=%q err=%v", string(gotCfg), err)
	}
	if _, err := os.Lstat(filepath.Join(shadowDir, "auth.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected auth.json NOT to be copied to shadow home, got err=%v", err)
	}

	// Reject symlink and oversized config.toml.
	symBase := filepath.Join(t.TempDir(), "sym-base")
	if err := os.MkdirAll(symBase, 0o700); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(t.TempDir(), "outside.toml")
	_ = os.WriteFile(targetFile, []byte("x = 1\n"), 0o600)
	_ = os.Symlink(targetFile, filepath.Join(symBase, "config.toml"))
	if _, err := providers.PrepareCodexShadowHome(symBase, filepath.Join(t.TempDir(), "sym-shadow")); err == nil {
		t.Fatal("expected symlink config.toml to be rejected")
	}

	bigBase := filepath.Join(t.TempDir(), "big-base")
	_ = os.MkdirAll(bigBase, 0o700)
	_ = os.WriteFile(filepath.Join(bigBase, "config.toml"), make([]byte, providers.CodexShadowConfigMaxBytes+1), 0o600)
	if _, err := providers.PrepareCodexShadowHome(bigBase, filepath.Join(t.TempDir(), "big-shadow")); err == nil {
		t.Fatal("expected oversized config.toml to be rejected")
	}

	runner := &fakeACPRunner{
		paths: map[string]string{
			"codex":  "/usr/local/bin/codex",
			"claude": "/usr/local/bin/claude",
		},
		runHandler: func(binary string, args []string, stdin string, env []string) ([]byte, []byte, int, error) {
			if len(args) == 1 && args[0] == "--version" {
				return []byte("codex-cli 0.171.0\n"), nil, 0, nil
			}
			if strings.Contains(binary, "codex") && len(args) >= 2 && args[0] == "login" && args[1] == "status" {
				return []byte("Logged in using ChatGPT\n"), nil, 0, nil
			}
			if strings.Contains(binary, "claude") && len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
				return []byte(`{"loggedIn":true,"email":"u@example.com"}`), nil, 0, nil
			}
			return nil, nil, 1, errors.New("unexpected run")
		},
	}

	s := fixtureStore(t)
	s.AI.State.Mu.Lock()
	s.AI.State.CliRunner = runner
	s.AI.State.Mu.Unlock()

	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "cli-connect",
		Provider:   "anthropic",
		Binary:     "claude",
		ShadowHome: "~/.codex-fased/invalid",
		Passphrase: testPassword,
	}); err == nil {
		t.Fatal("expected shadow home on non-Codex CLI to be rejected")
	}

	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "cli-connect",
		Provider:   "openai",
		Binary:     "codex",
		LaunchArgs: "--yolo",
		Passphrase: testPassword,
	}); err == nil {
		t.Fatal("expected unsafe launchArgs on cli-connect to be rejected")
	}

	conn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "cli-connect",
		Provider:   "openai",
		Binary:     "codex",
		Name:       "Codex Personal",
		ConfigDir:  "~/.codex",
		ShadowHome: "~/.codex-fased/personal",
		LaunchArgs: "--enable web_search_request",
		Passphrase: testPassword,
	})
	if err != nil {
		t.Fatalf("cli-connect codex with shadowHome failed: %v", err)
	}
	if conn.ShadowHome != "~/.codex-fased/personal" || conn.LaunchArgs != "--enable web_search_request" {
		t.Fatalf("unexpected persisted view fields: %+v", conn)
	}

	runner.mu.Lock()
	var sawShadowEnv bool
	for _, env := range runner.runEnvList {
		for _, kv := range env {
			if strings.HasPrefix(kv, "CODEX_HOME=") && strings.HasSuffix(kv, filepath.Join(".codex-fased", "personal")) {
				sawShadowEnv = true
			}
		}
	}
	runner.mu.Unlock()
	if !sawShadowEnv {
		t.Fatal("expected login status probe to receive CODEX_HOME set to shadow home")
	}

	reloaded, err := s.AI.AIConnection(conn.Ref)
	if err != nil {
		t.Fatalf("AIConnection reload failed: %v", err)
	}
	if reloaded.ShadowHome != "~/.codex-fased/personal" || reloaded.LaunchArgs != "--enable web_search_request" {
		t.Fatalf("expected ShadowHome and LaunchArgs to persist after reload, got %+v", reloaded)
	}
}

func TestCodexAppServerPersistentPoolAndFallback(t *testing.T) {
	t.Cleanup(providers.EvictCodexAppServerSessions)

	var startCount atomic.Int32
	var sawInitialized atomic.Bool
	var deniedServerReq atomic.Bool
	var turnSeq atomic.Int32
	var capturedArgsMu sync.Mutex
	var capturedArgs []string

	runner := &fakeACPRunner{
		paths: map[string]string{
			"codex": "/usr/local/bin/codex",
		},
		runHandler: func(binary string, args []string, stdin string, env []string) ([]byte, []byte, int, error) {
			if len(args) == 1 && args[0] == "--version" {
				return []byte("codex-cli 0.171.0\n"), nil, 0, nil
			}
			if len(args) >= 2 && args[0] == "login" && args[1] == "status" {
				return []byte("Logged in using ChatGPT\n"), nil, 0, nil
			}
			return nil, nil, 1, errors.New("unexpected run")
		},
		acpServer: func(ctx context.Context, stdin io.Reader, stdout io.Writer, stderr io.Writer, args []string, env []string) {
			startCount.Add(1)
			capturedArgsMu.Lock()
			capturedArgs = append([]string(nil), args...)
			capturedArgsMu.Unlock()

			scanner := bufio.NewScanner(stdin)
			scanner.Buffer(make([]byte, 8192), 256*1024)
			writeMsg := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = stdout.Write(append(b, '\n'))
			}
			currentThreadID := ""
			for scanner.Scan() {
				var msg providers.CodexRPCEnvelope
				if json.Unmarshal(scanner.Bytes(), &msg) != nil {
					continue
				}
				// Response to server-initiated request.
				if msg.Method == "" && msg.Error != nil && string(msg.ID) == `"srv-req-1"` {
					if msg.Error.Code == -32601 {
						deniedServerReq.Store(true)
					}
					continue
				}
				switch msg.Method {
				case "initialize":
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"id":      json.RawMessage(msg.ID),
						"result": map[string]any{
							"userAgent":      "codex-cli 0.171.0",
							"codexHome":      "/tmp/shadow",
							"platformFamily": "unix",
							"platformOs":     "linux",
						},
					})
				case "account/rateLimits/read":
					writeMsg(map[string]any{"id": msg.ID, "result": map[string]any{"rateLimits": map[string]any{"primary": map[string]int{"usedPercent": 23, "windowDurationMins": 300, "resetsAt": 2000000000}, "secondary": map[string]int{"usedPercent": 120}}}})
				case "model/list":
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"data": []map[string]string{{"id": "gpt-5.4"}}}})
				case "initialized":
					sawInitialized.Store(true)
				case "thread/start":
					var params map[string]any
					_ = json.Unmarshal(msg.Params, &params)
					if params["approvalPolicy"] != "untrusted" || params["sandbox"] != "read-only" || params["ephemeral"] != true {
						writeMsg(map[string]any{
							"jsonrpc": "2.0",
							"id":      json.RawMessage(msg.ID),
							"error":   map[string]any{"code": -32602, "message": "expected non-custodial untrusted read-only policy"},
						})
						continue
					}
					n := turnSeq.Add(1)
					currentThreadID = "thr-" + string(rune('0'+n))
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"id":      json.RawMessage(msg.ID),
						"result": map[string]any{
							"thread":         map[string]any{"id": currentThreadID},
							"approvalPolicy": "untrusted",
							"sandbox":        "read-only",
						},
					})
				case "turn/start":
					turnID := "turn-" + currentThreadID
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"id":      json.RawMessage(msg.ID),
						"result": map[string]any{
							"turn": map[string]any{"id": turnID},
						},
					})
					if !deniedServerReq.Load() {
						writeMsg(map[string]any{
							"jsonrpc": "2.0",
							"id":      "srv-req-1",
							"method":  "item/commandExecution/requestApproval",
							"params":  map[string]any{"command": "rm -rf /"},
						})
						for scanner.Scan() {
							var reply providers.CodexRPCEnvelope
							if json.Unmarshal(scanner.Bytes(), &reply) == nil && reply.Method == "" && reply.Error != nil && string(reply.ID) == `"srv-req-1"` {
								if reply.Error.Code == -32601 {
									deniedServerReq.Store(true)
								}
								break
							}
						}
					}
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "item/agentMessage/delta",
						"params": map[string]any{
							"threadId": currentThreadID,
							"turnId":   turnID,
							"itemId":   "msg-1",
							"delta":    "Hello ",
						},
					})
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "item/agentMessage/delta",
						"params": map[string]any{
							"threadId": currentThreadID,
							"turnId":   turnID,
							"itemId":   "msg-1",
							"delta":    "app-server",
						},
					})
					// Duplicate completed item with same text must not double output.
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "item/completed",
						"params": map[string]any{
							"threadId": currentThreadID,
							"turnId":   turnID,
							"item": map[string]any{
								"id":   "msg-1",
								"type": "agentMessage",
								"text": "Hello app-server",
							},
						},
					})
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "thread/tokenUsage/updated",
						"params": map[string]any{
							"threadId": currentThreadID,
							"turnId":   turnID,
							"tokenUsage": map[string]any{
								"last": map[string]any{
									"inputTokens":       120,
									"cachedInputTokens": 40,
									"outputTokens":      18,
								},
							},
						},
					})
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "turn/completed",
						"params": map[string]any{
							"threadId": currentThreadID,
							"turn": map[string]any{
								"id":     turnID,
								"status": "completed",
							},
						},
					})
				}
			}
		},
	}

	s := openLiveCLIStore(t, runner)

	conn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "cli-connect",
		Provider:   "openai",
		Binary:     "codex",
		Name:       "Codex AppServer",
		ShadowHome: "~/.codex-fased/work",
		LaunchArgs: `-c model_reasoning_effort="high"`,
		Passphrase: testPassword,
	})
	if err != nil {
		t.Fatalf("cli-connect codex failed: %v", err)
	}

	if startCount.Load() != 1 || conn.Catalog.Source != "codex:model/list" || conn.Model != "gpt-5.4" || conn.PersistentTaskAccessAvailable {
		t.Fatal("connect did not verify the account model list separately")
	}
	snapshot, _ := json.Marshal(conn.Catalog)
	if !strings.Contains(string(snapshot), `"usedPercent":23`) || strings.Contains(string(snapshot), `"usedPercent":120`) {
		t.Fatal("missing verified rate window or invalid value retained")
	}
	startCount.Store(0)
	sawInitialized.Store(false)
	thread, err := s.History.CreateThread(t.Context(), "wen-operator", "Codex Pool Thread", conn.Ref, "gpt-5.4")
	if err != nil {
		t.Fatalf("CreateThread failed: %v", err)
	}

	s.AI.RecordServiceUsage = func(_ context.Context, _ string, spent float64, tokens int64) {
		if spent != 0 || tokens <= 0 {
			t.Errorf("subscription usage must record tokens without API spend, got %g and %d", spent, tokens)
		}
	}
	disclosure := providers.Disclosure{Ref: conn.Ref, Model: conn.Model, Purpose: "chat", Mode: "redacted", Tools: true}
	approvePrivacy(t, s, disclosure)
	// Turn 1 starts warm session #1.
	var deltas1 []string
	res1, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Turn 1"}, func(ev AgentStreamEvent) {
		if ev.Type == "text_delta" && ev.Delta != "" {
			deltas1 = append(deltas1, ev.Delta)
		}
	})
	if err != nil {
		t.Fatalf("Turn 1 failed: %v", err)
	}
	if res1.LastMessage == nil || res1.LastMessage.Content != "Hello app-server" {
		t.Fatalf("Turn 1 LastMessage = %+v, want Content=%q", res1.LastMessage, "Hello app-server")
	}
	if strings.Join(deltas1, "") != "Hello app-server" {
		t.Fatalf("Turn 1 deltas = %q, want deduplicated stream", strings.Join(deltas1, ""))
	}
	if res1.LastMessage.InputTokens != 120 || res1.LastMessage.CachedTokens != 40 || res1.LastMessage.OutputTokens != 18 {
		t.Fatalf("unexpected Turn 1 token counts: %+v", res1.LastMessage)
	}
	if startCount.Load() != 1 || !sawInitialized.Load() || !deniedServerReq.Load() {
		t.Fatalf("unexpected Turn 1 pool state: starts=%d initialized=%v denied=%v", startCount.Load(), sawInitialized.Load(), deniedServerReq.Load())
	}

	capturedArgsMu.Lock()
	gotArgs := append([]string(nil), capturedArgs...)
	capturedArgsMu.Unlock()
	if len(gotArgs) < 4 || !slices.Equal(gotArgs[:4], []string{"app-server", "--stdio", "-c", "model_reasoning_effort=high"}) {
		t.Fatalf("unexpected app-server launch args prefix: %v", gotArgs)
	}
	joinedArgs := strings.Join(gotArgs, " ")
	if !strings.Contains(joinedArgs, "mcp_servers.fased.url=") || !strings.Contains(joinedArgs, "mcp_servers.fased.bearer_token_env_var=") || !strings.Contains(joinedArgs, "mcp_servers.fased.enabled=true") {
		t.Fatalf("expected Codex app-server launch args to include fased MCP config: %v", gotArgs)
	}

	// A process with the previous turn’s MCP credentials cannot serve the next turn.
	res2, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Turn 2"}, nil)
	if err != nil {
		t.Fatalf("Turn 2 failed: %v", err)
	}
	if res2.LastMessage == nil || res2.LastMessage.Content != "Hello app-server" {
		t.Fatalf("Turn 2 LastMessage = %+v", res2.LastMessage)
	}
	if startCount.Load() != 2 {
		t.Fatalf("MCP process reused across leases, starts=%d", startCount.Load())
	}

	// Tool-free turns can still share one warm process until the account is disabled.
	noTools := false
	for range 2 {
		if _, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "read only", ToolsEnabled: &noTools}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if startCount.Load() != 3 {
		t.Fatalf("tool-free process reuse failed, starts=%d", startCount.Load())
	}
	// Toggling set-enabled must evict warm sessions so next turn spawns a new process.
	disabled := true
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "set-enabled",
		Ref:      conn.Ref,
		Disabled: &disabled,
	}); err != nil {
		t.Fatalf("set-enabled disable failed: %v", err)
	}
	disabled = false
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "set-enabled",
		Ref:      conn.Ref,
		Disabled: &disabled,
	}); err != nil {
		t.Fatalf("set-enabled re-enable failed: %v", err)
	}
	approvePrivacy(t, s, disclosure)
	if _, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Turn 3", ToolsEnabled: &noTools}, nil); err != nil {
		t.Fatalf("Turn 3 after re-enable failed: %v", err)
	}
	if startCount.Load() != 4 {
		t.Fatalf("expected a new process after re-enable, starts=%d", startCount.Load())
	}

	// Fallback test: pre-delta initialize failure falls back cleanly to `codex exec`.
	var execArgs []string
	var execEnv []string
	fallbackRunner := &codexFallbackTestRunner{
		fakeACPRunner: &fakeACPRunner{
			paths: map[string]string{"codex": "/usr/local/bin/codex"},
			runHandler: func(binary string, args []string, stdin string, env []string) ([]byte, []byte, int, error) {
				if len(args) == 1 && args[0] == "--version" {
					return []byte("codex-cli 0.171.0\n"), nil, 0, nil
				}
				return []byte("Logged in using ChatGPT\n"), nil, 0, nil
			},
			acpServer: func(ctx context.Context, stdin io.Reader, stdout io.Writer, stderr io.Writer, args []string, env []string) {
				scanner := bufio.NewScanner(stdin)
				if scanner.Scan() {
					var msg providers.CodexRPCEnvelope
					if json.Unmarshal(scanner.Bytes(), &msg) == nil {
						b, _ := json.Marshal(map[string]any{
							"jsonrpc": "2.0",
							"id":      json.RawMessage(msg.ID),
							"error":   map[string]any{"code": -32601, "message": "app-server unsupported"},
						})
						_, _ = stdout.Write(append(b, '\n'))
					}
				}
			},
		},
		onExec: func(args, env []string) string {
			execArgs = append([]string(nil), args...)
			execEnv = append([]string(nil), env...)
			return strings.Join([]string{
				`{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"Fallback exec ok"}}`,
				`{"type":"turn.completed","usage":{"input_tokens":15,"cached_input_tokens":0,"output_tokens":4}}`,
			}, "\n") + "\n"
		},
	}

	s.AI.State.Mu.Lock()
	s.AI.State.CliRunner = fallbackRunner
	s.AI.State.Mu.Unlock()

	resFallback, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Fallback turn"}, nil)
	if err != nil {
		t.Fatalf("expected seamless codex exec fallback, got error: %v", err)
	}
	if resFallback.LastMessage == nil || resFallback.LastMessage.Content != "Fallback exec ok" {
		t.Fatalf("fallback LastMessage = %+v, want Content=%q", resFallback.LastMessage, "Fallback exec ok")
	}
	if len(execArgs) < 3 || execArgs[len(execArgs)-1] != "-" || !slices.Contains(execArgs, "model_reasoning_effort=high") {
		t.Fatalf("expected validated launchArgs placed before '-' in codex exec args, got %v", execArgs)
	}
	if !slices.ContainsFunc(execEnv, func(kv string) bool {
		return strings.HasPrefix(kv, "CODEX_HOME=") && strings.HasSuffix(kv, filepath.Join(".codex-fased", "work"))
	}) {
		t.Fatalf("expected shadow CODEX_HOME on fallback exec env, got %v", execEnv)
	}
}

type codexFallbackTestRunner struct {
	*fakeACPRunner
	onExec func(args, env []string) string
}

func (r *codexFallbackTestRunner) StartWithEnv(ctx context.Context, binary string, args []string, stdin string, extraEnv []string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	payload := r.onExec(args, extraEnv)
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	go func() {
		defer outW.Close()
		defer errW.Close()
		_, _ = io.WriteString(outW, payload)
	}()
	return outR, errR, func() error { return nil }, func() {}, nil
}

// Exercise real discovery before switching back to the exec-only turn fixture.
func refreshCodexFixture(t *testing.T, s *Store, ref string) {
	t.Helper()
	discoverCodexFixture(t, s, ref, false)
}
func discoverCodexFixture(t *testing.T, s *Store, ref string, startup bool) {
	t.Helper()
	r := &fakeACPRunner{paths: map[string]string{"codex": "/usr/local/bin/codex"}, runHandler: func(_ string, _ []string, _ string, _ []string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT"), nil, 0, nil
	}, acpServer: func(ctx context.Context, in io.Reader, out, stderr io.Writer, args, env []string) {
		scan := bufio.NewScanner(in)
		for scan.Scan() {
			var m providers.CodexRPCEnvelope
			if json.Unmarshal(scan.Bytes(), &m) != nil || len(m.ID) == 0 {
				continue
			}
			result := map[string]any{}
			if m.Method == "model/list" {
				result["data"] = []map[string]string{{"id": "gpt-5.4"}}
			}
			if json.NewEncoder(out).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result}) != nil {
				return
			}
		}
	}}
	s.AI.State.Mu.Lock()
	prev := s.AI.State.CliRunner
	s.AI.State.CliRunner = r
	s.AI.State.Mu.Unlock()
	defer func() { s.AI.State.Mu.Lock(); s.AI.State.CliRunner = prev; s.AI.State.Mu.Unlock() }()
	var v AIConnectionView
	var err error
	if startup {
		s.AI.RefreshStaleProviderModels(t.Context())
		v, err = s.AI.AIConnection(ref)
	} else {
		v, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "models-refresh", Ref: ref})
	}
	if err != nil || v.Catalog.Source != "codex:model/list" || v.Model != "gpt-5.4" || v.PersistentTaskAccessAvailable {
		t.Fatalf("account discovery or grants incorrect: %s %v", v.Catalog.State, err)
	}
}

func TestCodexLogoutInvalidatesCatalog(t *testing.T) {
	s := fixtureStore(t)
	s.AI.State.ApiCredentials = true
	s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{"codex": "/usr/bin/codex"}, runHandler: func(_ string, _ []string, _ string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT"), nil, 0, nil
	}}
	v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex", Passphrase: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	refreshCodexFixture(t, s, v.Ref)
	if _, err = s.AI.RunAITask(t.Context(), providers.AITaskRequest{Kind: providers.AITaskPrompt, AccountRef: v.Ref, Model: "gpt-5.4"}); err == nil || !strings.Contains(err.Error(), "unattended AI requires") {
		t.Fatalf("incorrect background admission: %v", err)
	}
	s.AI.State.CliRunner = &fakeACPRunner{paths: map[string]string{"codex": "/usr/bin/codex"}, runHandler: func(_ string, _ []string, _ string, _ []string) ([]byte, []byte, int, error) {
		return []byte("Not logged in"), nil, 1, nil
	}, acpServer: func(context.Context, io.Reader, io.Writer, io.Writer, []string, []string) {
		t.Error("model server started after sign-out")
	}}
	b, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "models-refresh", Ref: v.Ref})
	if err != nil || b.Catalog.State != "failed" || b.Model != "" {
		t.Fatalf("stale catalog after logout: %s %v", b.Catalog.State, err)
	}
	if _, err = providers.Resolve(t.Context(), s.AI, b.Ref, "", "gpt-5.4", "", ""); err == nil {
		t.Fatal("stale pinned model accepted")
	}
}
func TestCodexStartupDiscovery(t *testing.T) {
	s := fixtureStore(t)
	s.AI.State.ApiCredentials = true
	s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{"codex": "/usr/bin/codex"}, runHandler: func(_ string, _ []string, _ string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT"), nil, 0, nil
	}}
	v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex", Passphrase: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	s.providerFixture = false
	discoverCodexFixture(t, s, v.Ref, true)
	ready, err := s.AI.AIConnection(v.Ref)
	if err != nil || ready.Catalog.ExpiresAt == 0 {
		t.Fatal("missing expiry")
	}
	// Keep the fixture vault open so the deadline being tested is catalog expiry.
	s.AI.State.Mu.Lock()
	s.AI.State.Accounts[v.Ref].Expires = ready.Catalog.ExpiresAt + 60
	s.AI.State.Mu.Unlock()
	s.AI.Now = func() time.Time { return time.Unix(ready.Catalog.ExpiresAt-17, 0) }
	if wait := s.AI.RefreshStaleProviderModels(t.Context()); wait != 17*time.Second {
		t.Fatalf("next model check in %s, want 17s", wait)
	}

}
