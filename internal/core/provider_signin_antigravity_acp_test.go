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

type fakeACPServerFunc func(ctx context.Context, stdin io.Reader, stdout io.Writer, stderr io.Writer, args []string, env []string)

type fakeACPRunner struct {
	mu           sync.Mutex
	paths        map[string]string
	files        map[string]bool
	runHandler   func(binary string, args []string, stdin string, env []string) ([]byte, []byte, int, error)
	startEnvList [][]string
	runEnvList   [][]string
	acpServer    fakeACPServerFunc
}

func (f *fakeACPRunner) LookPath(binary string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.paths[binary]; ok && p != "" {
		return p, nil
	}
	return "", errors.New("not found")
}

func (f *fakeACPRunner) Run(ctx context.Context, binary string, args []string, stdin string) ([]byte, []byte, int, error) {
	return f.RunWithEnv(ctx, binary, args, stdin, nil)
}

func (f *fakeACPRunner) RunWithEnv(ctx context.Context, binary string, args []string, stdin string, extraEnv []string) ([]byte, []byte, int, error) {
	f.mu.Lock()
	if len(extraEnv) > 0 {
		f.runEnvList = append(f.runEnvList, append([]string(nil), extraEnv...))
	}
	handler := f.runHandler
	f.mu.Unlock()
	if handler != nil {
		return handler(binary, args, stdin, extraEnv)
	}
	return nil, nil, 1, errors.New("unexpected run")
}

func (f *fakeACPRunner) Start(ctx context.Context, binary string, args []string, stdin string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	return f.StartWithEnv(ctx, binary, args, stdin, nil)
}

func (f *fakeACPRunner) StartWithEnv(ctx context.Context, binary string, args []string, stdin string, extraEnv []string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	f.mu.Lock()
	if len(extraEnv) > 0 {
		f.startEnvList = append(f.startEnvList, append([]string(nil), extraEnv...))
	}
	f.mu.Unlock()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	go func() {
		defer outW.Close()
		defer errW.Close()
		_, _ = io.WriteString(outW, `{"type":"result","subtype":"success","result":"ok","usage":{"input_tokens":10,"output_tokens":2}}`+"\n")
	}()
	return outR, errR, func() error { return nil }, func() {}, nil
}

func (f *fakeACPRunner) FileExistsNonEmpty(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[path]
}

func (f *fakeACPRunner) StartInteractive(ctx context.Context, binary string, args []string, env []string) (io.WriteCloser, io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	f.mu.Lock()
	srv := f.acpServer
	if len(env) > 0 {
		f.startEnvList = append(f.startEnvList, append([]string(nil), env...))
	}
	f.mu.Unlock()
	if srv == nil {
		return nil, nil, nil, nil, nil, errors.New("no interactive ACP server")
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()

	done := make(chan struct{})
	srvCtx, cancelSrv := context.WithCancel(ctx)
	var closeOnce sync.Once
	kill := func() {
		closeOnce.Do(func() {
			cancelSrv()
			_ = inW.Close()
			_ = inR.Close()
			_ = outW.Close()
			_ = errW.Close()
		})
	}
	go func() {
		defer close(done)
		defer kill()
		srv(srvCtx, inR, outW, errW, args, env)
	}()
	wait := func() error {
		<-done
		return nil
	}
	return inW, outR, errR, wait, kill, nil
}

func writeFakeExecFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho ok\n"), 0755); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverAntigravityACP(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("FASED_ANTIGRAVITY_ACP_BIN", "")

	bin := t.TempDir()
	t.Setenv("PATH", bin)
	wrapper := filepath.Join(bin, "antigravity")
	if err := os.WriteFile(wrapper, []byte("#!/usr/bin/env bash\nexec \"/usr/share/antigravity/antigravity-app\" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := providers.DiscoverAntigravityACP(providers.OsCLIRunner{}, ""); err == nil {
		t.Errorf("IDE launcher reported as ACP: %s", got)
	}
	cli := filepath.Join(bin, "agy"+filepath.Ext(providers.AntigravityBinaryName()))
	writeFakeExecFile(t, cli)
	if got, err := providers.DiscoverAntigravityACP(providers.OsCLIRunner{}, ""); err != nil || got != cli {
		t.Errorf("missed agy CLI: %s %v", got, err)
	}

	// Reject path traversal in custom overrides.
	if _, err := providers.DiscoverAntigravityACP(providers.OsCLIRunner{}, "/tmp/../evil/antigravity"); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}
	if providers.ValidCLIConfigDir("../escape") || providers.ValidCustomCLIBinaryPath("foo/../../bar") {
		t.Fatal("expected relative .. segment rejection")
	}

	// Reject Electron GUI wrapper containing resources.pak / LICENSE.electron.txt.
	guiDir := filepath.Join(t.TempDir(), "antigravity-gui")
	guiBin := filepath.Join(guiDir, providers.AntigravityBinaryName())
	writeFakeExecFile(t, guiBin)
	if err := os.WriteFile(filepath.Join(guiDir, "resources.pak"), []byte("pak"), 0644); err != nil {
		t.Fatal(err)
	}
	if !providers.IsElectronGUIAntigravity(guiBin) {
		t.Fatal("expected Electron GUI bundle detection")
	}
	if _, err := providers.DiscoverAntigravityACP(providers.OsCLIRunner{}, guiBin); err == nil {
		t.Fatal("expected Electron GUI binary to be rejected as ACP binary")
	}

	// Prefer Fased-managed path over T3 path, and env override above both.
	arch := providers.AntigravityPlatformArch()
	binName := providers.AntigravityBinaryName()
	t3Bin := filepath.Join(tempHome, ".t3", "tools", "antigravity-acp", arch, "versions", "1.5.13", binName)
	writeFakeExecFile(t, t3Bin)
	got, err := providers.DiscoverAntigravityACP(providers.OsCLIRunner{}, "")
	if err != nil || got != t3Bin {
		t.Fatalf("expected T3 ACP path %q, got %q err=%v", t3Bin, got, err)
	}

	fasedBin := filepath.Join(tempHome, ".fased", "tools", "antigravity-acp", arch, binName)
	writeFakeExecFile(t, fasedBin)
	got, err = providers.DiscoverAntigravityACP(providers.OsCLIRunner{}, "")
	if err != nil || got != fasedBin {
		t.Fatalf("expected Fased ACP path %q, got %q err=%v", fasedBin, got, err)
	}

	envBin := filepath.Join(t.TempDir(), "custom", binName)
	writeFakeExecFile(t, envBin)
	t.Setenv("FASED_ANTIGRAVITY_ACP_BIN", envBin)
	got, err = providers.DiscoverAntigravityACP(providers.OsCLIRunner{}, "")
	if err != nil || got != envBin {
		t.Fatalf("expected env ACP path %q, got %q err=%v", envBin, got, err)
	}
}

func TestAntigravityACPProbeStreamPermissionCancelAndAuth(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	authFailMode := false
	hangPromptMode := false
	hangPromptEntered := make(chan struct{}, 1)
	cancelObserved := make(chan string, 1)
	var permissionReply map[string]any
	var setModelReceived string
	var unknownReplyErrorCode int

	runner := &fakeACPRunner{
		paths: map[string]string{
			"antigravity": "/mock/bin/antigravity",
		},
		acpServer: func(ctx context.Context, stdin io.Reader, stdout io.Writer, stderr io.Writer, args []string, env []string) {
			reader := bufio.NewReader(stdin)
			writeMsg := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = stdout.Write(append(b, '\n'))
			}
			for {
				line, err := reader.ReadBytes('\n')
				if len(line) > 0 {
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params json.RawMessage `json:"params"`
					}
					if json.Unmarshal(line, &req) == nil {
						switch req.Method {
						case "initialize":
							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"id":      json.RawMessage(req.ID),
								"result": map[string]any{
									"protocolVersion": 1,
									"agentInfo":       map[string]any{"name": "Antigravity ACP Server", "version": "1.5.13"},
								},
							})
						case "session/new":
							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"id":      json.RawMessage(req.ID),
								"result": map[string]any{
									"sessionId": "sess-ag-1",
									"configOptions": []any{
										map[string]any{
											"id":       "model",
											"category": "model",
											"options": []any{
												map[string]any{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
												map[string]any{"value": "gemini-3.8-flash", "name": "Gemini 3.8 Flash"},
												map[string]any{"value": "claude-opus-5-5", "name": "Claude Opus 5.5"},
											},
										},
									},
									"_meta": map[string]any{
										"antigravity": map[string]any{
											"tier": map[string]any{"id": "g1-ultra-tier", "name": "Google AI Ultra"},
										},
									},
								},
							})
						case "session/set_config_option":
							var p struct {
								ConfigID string `json:"configId"`
								Value    string `json:"value"`
							}
							_ = json.Unmarshal(req.Params, &p)
							mu.Lock()
							setModelReceived = p.Value
							mu.Unlock()
							writeMsg(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(req.ID), "result": map[string]any{}})
						case "session/cancel":
							select {
							case cancelObserved <- "cancelled":
							default:
							}
							return
						case "session/prompt":
							mu.Lock()
							failAuth := authFailMode
							hang := hangPromptMode
							mu.Unlock()
							if failAuth {
								writeMsg(map[string]any{
									"jsonrpc": "2.0",
									"id":      json.RawMessage(req.ID),
									"error":   map[string]any{"code": -32000, "message": "Authentication required: No browser available"},
								})
								continue
							}
							if hang {
								select {
								case hangPromptEntered <- struct{}{}:
								default:
								}
								continue
							}
							// Test permission request deny-by-default and unknown request refusal.
							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"id":      "perm-1",
								"method":  "session/request_permission",
								"params": map[string]any{
									"options": []any{
										map[string]any{"optionId": "allow_once", "kind": "allow_once"},
										map[string]any{"optionId": "reject_once", "kind": "reject_once"},
									},
								},
							})
							permLine, _ := reader.ReadBytes('\n')
							mu.Lock()
							_ = json.Unmarshal(permLine, &permissionReply)
							mu.Unlock()

							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"id":      "fs-1",
								"method":  "fs/read_text_file",
								"params":  map[string]any{"path": "/etc/passwd"},
							})
							fsLine, _ := reader.ReadBytes('\n')
							var fsResp struct {
								Error *providers.AcpRPCError `json:"error"`
							}
							_ = json.Unmarshal(fsLine, &fsResp)
							mu.Lock()
							if fsResp.Error != nil {
								unknownReplyErrorCode = fsResp.Error.Code
							}
							mu.Unlock()

							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"method":  "session/update",
								"params": map[string]any{
									"sessionId": "sess-ag-1",
									"update": map[string]any{
										"sessionUpdate": "agent_message_chunk",
										"content":       map[string]any{"type": "text", "text": "ACP "},
									},
								},
							})
							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"method":  "session/update",
								"params": map[string]any{
									"sessionId": "sess-ag-1",
									"update": map[string]any{
										"sessionUpdate": "agent_message_chunk",
										"content":       map[string]any{"type": "text", "text": "Verified"},
									},
								},
							})
							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"id":      json.RawMessage(req.ID),
								"result": map[string]any{
									"stopReason": "end_turn",
									"usage": map[string]any{
										"inputTokens":      1200,
										"outputTokens":     34,
										"cachedReadTokens": 200,
									},
								},
							})
						}
					}
				}
				if err != nil {
					return
				}
			}
		},
	}

	s := openLiveCLIStore(t, runner)

	view, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-probe"})
	if err != nil {
		t.Fatalf("cli-probe failed: %v", err)
	}
	var ag *HostCLIStatus
	for i := range view.HostCLIs {
		if view.HostCLIs[i].Binary == "antigravity" {
			ag = &view.HostCLIs[i]
			break
		}
	}
	if ag == nil || !ag.Installed || !ag.Authenticated || ag.Version != "1.5.13" || ag.Account != "Google AI Ultra" || ag.Transport != "acp" {
		t.Fatalf("unexpected Antigravity ACP probe status: %+v", ag)
	}
	if !slices.Contains(ag.Models, "gemini-4-neon") || !slices.Contains(ag.Models, "claude-opus-5-5") {
		t.Fatalf("expected Antigravity ACP models in probe, got %v", ag.Models)
	}

	conn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "cli-connect",
		Provider:   "google",
		Binary:     "antigravity",
		Name:       "Google Ultra ACP",
		Passphrase: testPassword,
	})
	if err != nil {
		t.Fatalf("cli-connect antigravity failed: %v", err)
	}
	again, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "google", Binary: "antigravity", Name: "Google", Passphrase: testPassword})
	if err != nil || again.Ref != conn.Ref {
		t.Fatalf("same Google runtime created another account: %v", err)
	}
	if conn.CLIVersion != "1.5.13" || conn.Binary != "antigravity" {
		t.Fatalf("expected CLIVersion=1.5.13 and Binary=antigravity, got %+v", conn)
	}

	approvePrivacy(t, s, providers.Disclosure{Ref: conn.Ref, Model: "gemini-3.8-flash", Purpose: "chat", Mode: "redacted", Tools: true})
	thread, err := s.History.CreateThread(t.Context(), "wen-operator", "Antigravity Thread", conn.Ref, "gemini-3.8-flash")
	if err != nil {
		t.Fatalf("CreateThread failed: %v", err)
	}
	var deltas []string
	res, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Ping ACP"}, func(ev AgentStreamEvent) {
		if ev.Type == "text_delta" && ev.Delta != "" {
			deltas = append(deltas, ev.Delta)
		}
	})
	if err != nil {
		t.Fatalf("RunAgentV2Turn failed: %v", err)
	}
	if res.LastMessage == nil || res.LastMessage.Content != "ACP Verified" || strings.Join(deltas, "") != "ACP Verified" {
		t.Fatalf("unexpected streamed reply: msg=%+v deltas=%v", res.LastMessage, deltas)
	}
	if res.LastMessage.InputTokens != 1200 || res.LastMessage.OutputTokens != 34 || res.LastMessage.CachedTokens != 200 {
		t.Fatalf("unexpected ACP usage: %+v", res.LastMessage)
	}
	mu.Lock()
	gotSetModel := setModelReceived
	gotPerm := permissionReply
	gotUnknownCode := unknownReplyErrorCode
	mu.Unlock()
	if gotSetModel != "gemini-3.8-flash" {
		t.Fatalf("expected stripped config model gemini-3.8-flash, got %q", gotSetModel)
	}
	if gotUnknownCode != -32601 {
		t.Fatalf("expected fs/read_text_file refusal -32601, got %d", gotUnknownCode)
	}
	outcome, _ := gotPerm["result"].(map[string]any)["outcome"].(map[string]any)
	if outcome["optionId"] != "reject_once" {
		t.Fatalf("expected reject_once permission denial, got %+v", gotPerm)
	}

	// Auth error (-32000) maps cleanly to actionable sign-in error.
	mu.Lock()
	authFailMode = true
	mu.Unlock()
	if _, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Auth fail"}, nil); err == nil || !strings.Contains(err.Error(), "agy acp --login") {
		t.Fatalf("expected actionable Antigravity sign-in error, got %v", err)
	}

	// Cancellation sends session/cancel and terminates cleanly.
	mu.Lock()
	authFailMode = false
	hangPromptMode = true
	mu.Unlock()
	cancelCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-hangPromptEntered:
			cancel()
		case <-time.After(4 * time.Second):
			cancel()
		}
	}()
	if _, err := s.Turns.Run(cancelCtx, thread.ID, AgentV2PromptInput{Content: "Cancel me"}, nil); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation error, got %v", err)
	}
	select {
	case <-cancelObserved:
	case <-time.After(2 * time.Second):
		t.Fatal("expected session/cancel notification on ACP cancel")
	}
}

func TestProviderCLIEnabledToggleConfigDirAndAccentColor(t *testing.T) {
	t.Parallel()

	runner := &fakeACPRunner{
		paths: map[string]string{
			"claude":              "/usr/local/bin/claude",
			"/opt/claude2/claude": "/opt/claude2/claude",
		},
		runHandler: func(binary string, args []string, stdin string, extraEnv []string) ([]byte, []byte, int, error) {
			if len(args) == 1 && args[0] == "--version" {
				return []byte("2.1.329 (Claude Code)\n"), nil, 0, nil
			}
			return []byte(`{"loggedIn":true,"email":"work@example.com","authMethod":"claude.ai"}`), nil, 0, nil
		},
	}
	// Exercise legacy configuration only in fixtures. Existing records must be held in production.
	s := fixtureStore(t)
	s.AI.State.CliRunner = runner
	s.AI.State.ApiCredentials = true
	conn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:      "cli-connect",
		Provider:    "anthropic",
		Binary:      "claude",
		BinaryPath:  "/opt/claude2/claude",
		ConfigDir:   "~/work-claude",
		AccentColor: "#D97757",
		Name:        "Work Claude",
		Passphrase:  testPassword,
	})
	if err != nil {
		t.Fatalf("cli-connect failed: %v", err)
	}
	if conn.BinaryPath != "/opt/claude2/claude" || conn.ConfigDir != "~/work-claude" || conn.AccentColor != "#D97757" || conn.CLIVersion != "2.1.329" {
		t.Fatalf("unexpected CLI connection metadata: %+v", conn)
	}

	approvePrivacy(t, s, providers.Disclosure{Ref: conn.Ref, Model: "claude-sonnet-4-6", Purpose: "chat", Mode: "redacted", Tools: true})
	// Verify CLAUDE_CONFIG_DIR env is passed during probe and streaming turn.
	thread, err := s.History.CreateThread(t.Context(), "wen-operator", "Claude Work", conn.Ref, "claude-sonnet-4-6")
	if err != nil {
		t.Fatalf("CreateThread failed: %v", err)
	}
	if _, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Hi"}, nil); err != nil {
		t.Fatalf("RunAgentV2Turn failed: %v", err)
	}
	runner.mu.Lock()
	envs := append(append([][]string(nil), runner.runEnvList...), runner.startEnvList...)
	runner.mu.Unlock()
	foundConfigEnv := false
	for _, list := range envs {
		for _, item := range list {
			if strings.HasPrefix(item, "CLAUDE_CONFIG_DIR=") && strings.HasSuffix(item, "work-claude") {
				foundConfigEnv = true
			}
		}
	}
	if !foundConfigEnv {
		t.Fatalf("expected CLAUDE_CONFIG_DIR in env calls, got %+v", envs)
	}

	// Disable account via set-enabled; unlock state must remain while execution/models block.
	disabledView, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "set-enabled",
		Ref:      conn.Ref,
		Disabled: boolPtr(true),
	})
	if err != nil || !disabledView.Disabled || disabledView.Locked {
		t.Fatalf("expected Disabled=true and Locked=false preserved, got %+v err=%v", disabledView, err)
	}
	for _, m := range disabledView.Catalog.Models {
		if m.Selectable || m.Availability != "disabled" {
			t.Fatalf("expected disabled catalog model, got %+v", m)
		}
	}
	if _, err := providers.Resolve(t.Context(), s.AI, conn.Ref, "", "", "", "news-researcher"); err == nil {
		t.Fatal("expected disabled provider to be rejected in resolveAgentV2Provider")
	}

	// Re-enable and verify resolution works again.
	enabledView, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "set-enabled",
		Ref:      conn.Ref,
		Disabled: boolPtr(false),
	})
	if err != nil || enabledView.Disabled {
		t.Fatalf("re-enable failed: %+v err=%v", enabledView, err)
	}
	if _, err := providers.Resolve(t.Context(), s.AI, conn.Ref, "", "", "", "news-researcher"); err != nil {
		t.Fatalf("expected re-enabled provider to resolve, got %v", err)
	}
	s.providerFixture = false
	held, err := s.AI.AIConnection(conn.Ref)
	if err != nil || held.Ref != conn.Ref || len(held.Catalog.Models) != 0 || held.Model != "" || held.MCPBridgeEnabled {
		t.Fatal("legacy Claude record must be preserved without model or tool access")
	}

}

func TestProviderCLIV2TurnDispatch(t *testing.T) {
	t.Parallel()

	var refuse atomic.Bool
	runner := &fakeACPRunner{
		paths: map[string]string{"antigravity": "/mock/bin/antigravity"},
		acpServer: func(ctx context.Context, stdin io.Reader, stdout io.Writer, stderr io.Writer, args []string, env []string) {
			reader := bufio.NewReader(stdin)
			writeMsg := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = stdout.Write(append(b, '\n'))
			}
			for {
				line, err := reader.ReadBytes('\n')
				if len(line) > 0 {
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if json.Unmarshal(line, &req) == nil {
						switch req.Method {
						case "initialize":
							writeMsg(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(req.ID), "result": map[string]any{"protocolVersion": 1, "agentInfo": map[string]any{"name": "Antigravity ACP Server", "version": "1.5.13"}}})
						case "session/new":
							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"id":      json.RawMessage(req.ID),
								"result": map[string]any{
									"sessionId": "sess-task-1",
									"configOptions": []any{
										map[string]any{
											"id":       "model",
											"category": "model",
											"options":  []any{map[string]any{"value": "gemini-4-neon", "name": "Gemini 4 Neon"}},
										},
									},
									"_meta": map[string]any{"antigravity": map[string]any{"tier": map[string]any{"id": "g1-ultra-tier", "name": "Google AI Ultra"}}},
								},
							})
						case "session/set_config_option":
							if refuse.Load() {
								writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -1, "message": "model removed"}})
								continue
							}
							writeMsg(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(req.ID), "result": map[string]any{}})
						case "session/prompt":
							if refuse.Load() {
								t.Error("sent prompt after model refusal")
							}
							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"method":  "session/update",
								"params": map[string]any{
									"sessionId": "sess-task-1",
									"update": map[string]any{
										"sessionUpdate": "agent_message_chunk",
										"content":       map[string]any{"type": "text", "text": "SOL watch clean"},
									},
								},
							})
							writeMsg(map[string]any{
								"jsonrpc": "2.0",
								"id":      json.RawMessage(req.ID),
								"result":  map[string]any{"stopReason": "end_turn", "usage": map[string]any{"inputTokens": 300, "outputTokens": 18, "cachedReadTokens": 0}},
							})
						}
					}
				}
				if err != nil {
					return
				}
			}
		},
	}
	s := openLiveCLIStore(t, runner)

	conn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "cli-connect",
		Provider:   "google",
		Binary:     "antigravity",
		Name:       "Antigravity Scheduler",
		Passphrase: testPassword,
	})
	if err != nil {
		t.Fatalf("cli-connect failed: %v", err)
	}
	if len(conn.Catalog.Models) != 1 || conn.Catalog.Models[0].ID != "gemini-4-neon" || conn.Catalog.Source != "acp:session/new" {
		t.Fatal("ACP exposed models outside the connected account")
	}
	approvePrivacy(t, s, providers.Disclosure{Ref: conn.Ref, Model: "gemini-4-neon", Purpose: "chat", Mode: "redacted", Tools: true})
	res, err := runV2TestTurn(t, s, conn.Ref, "gemini-4-neon", "Summarize status concisely.", nil)
	if err != nil || res.LastMessage == nil || res.LastMessage.Content != "SOL watch clean" {
		t.Fatalf("unexpected V2 ACP CLI turn result: err=%v msg=%+v", err, res.LastMessage)
	}
	refuse.Store(true)
	if _, err := runV2TestTurn(t, s, conn.Ref, "gemini-4-neon", "Second request", nil); err == nil {
		t.Fatal("model selection failure ignored")
	}
}

func openLiveCLIStore(t *testing.T, runner providers.CLIRunner) *Store {
	t.Helper()
	s := fixtureStore(t)
	s.providerFixture = false
	s.AI.State.Mu.Lock()
	s.AI.State.CliRunner = runner
	s.AI.State.ApiCredentials = true
	s.AI.State.Mu.Unlock()
	return s
}

func TestProviderAccentColorNonCLISave(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)

	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:      "add",
		Provider:    "openai",
		Name:        "Bad Color",
		Key:         testAPIKey,
		Passphrase:  testVaultPassword,
		AccentColor: "not-hex",
	}); err == nil {
		t.Fatal("expected invalid accent color error on add")
	}
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:      "lock",
		AccentColor: "#27C5DA",
	}); err == nil {
		t.Fatal("expected accent color on lock to fail")
	}

	added, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:      "add",
		Provider:    "openai",
		Name:        "Primary API",
		Key:         testAPIKey,
		Passphrase:  testVaultPassword,
		AccentColor: "#27C5DA",
	})
	if err != nil {
		t.Fatalf("add with AccentColor failed: %v", err)
	}
	if added.AccentColor != "#27C5DA" {
		t.Fatalf("expected AccentColor #27C5DA, got %q", added.AccentColor)
	}

	// Replacing via save without specifying AccentColor preserves the existing swatch.
	saved, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "save",
		Ref:        added.Ref,
		Provider:   "openai",
		Name:       "Primary API Renamed",
		Key:        testAPIKey + "-2",
		Passphrase: testVaultPassword,
	})
	if err != nil {
		t.Fatalf("save preserving AccentColor failed: %v", err)
	}
	if saved.AccentColor != "#27C5DA" {
		t.Fatalf("expected preserved AccentColor #27C5DA, got %q", saved.AccentColor)
	}
}

func boolPtr(v bool) *bool { return &v }
