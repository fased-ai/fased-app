package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
)

type fakeCLIStartResult struct {
	stdout string
	stderr string
	lines  []string
	hold   bool
	err    error
}

type fakeCLIRunner struct {
	mu          sync.Mutex
	paths       map[string]string
	runHandler  func(binary string, args []string, stdin string) ([]byte, []byte, int, error)
	startFn     func(ctx context.Context, binary string, args []string, stdin string) fakeCLIStartResult
	files       map[string]bool
	lookups     []string
	runs        [][]string
	starts      [][]string
	killedCount int
}

func (f *fakeCLIRunner) LookPath(binary string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, binary)
	if p, ok := f.paths[binary]; ok && p != "" {
		return p, nil
	}
	return "", errors.New("not found")
}

func (f *fakeCLIRunner) Run(ctx context.Context, binary string, args []string, stdin string) ([]byte, []byte, int, error) {
	f.mu.Lock()
	f.runs = append(f.runs, append([]string{binary}, args...))
	handler := f.runHandler
	f.mu.Unlock()
	if len(args) == 1 && args[0] == "--version" && strings.HasSuffix(binary, "codex") {
		return []byte("codex-cli 0.180.0"), nil, 0, nil
	}
	if handler != nil {
		return handler(binary, args, stdin)
	}
	return nil, nil, 1, errors.New("unexpected run")
}

func (f *fakeCLIRunner) Start(ctx context.Context, binary string, args []string, stdin string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	f.mu.Lock()
	f.starts = append(f.starts, append([]string{binary}, args...))
	fn := f.startFn
	f.mu.Unlock()
	if fn == nil {
		return nil, nil, nil, nil, errors.New("unexpected start")
	}
	res := fn(ctx, binary, args, stdin)
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()

	done := make(chan struct{})
	var closeOnce sync.Once
	cancelCh := make(chan struct{})
	kill := func() {
		closeOnce.Do(func() {
			f.mu.Lock()
			f.killedCount++
			f.mu.Unlock()
			close(cancelCh)
		})
	}

	go func() {
		defer close(done)
		defer outW.Close()
		defer errW.Close()
		if len(res.lines) > 0 {
			for _, line := range res.lines {
				_, _ = io.WriteString(outW, line+"\n")
			}
		} else if res.stdout != "" {
			_, _ = io.WriteString(outW, res.stdout)
		}
		if res.stderr != "" {
			_, _ = io.WriteString(errW, res.stderr)
		}
		if res.hold {
			select {
			case <-cancelCh:
			case <-ctx.Done():
			}
		}
	}()

	wait := func() error {
		<-done
		select {
		case <-cancelCh:
			if res.err != nil {
				return res.err
			}
			return errors.New("killed")
		default:
		}
		return res.err
	}
	return outR, errR, wait, kill, nil
}

func (f *fakeCLIRunner) FileExistsNonEmpty(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, ok := range f.files {
		if ok && strings.HasSuffix(path, k) {
			return true
		}
	}
	return false
}

func (f *fakeCLIRunner) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

func (f *fakeCLIRunner) killed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.killedCount
}

func TestProviderCLIProbeAndConnectAllVendors(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	runner := &fakeCLIRunner{
		paths: map[string]string{
			"codex":  "/usr/local/bin/codex",
			"claude": "/usr/local/bin/claude",
			"gemini": "/usr/local/bin/gemini",
			"grok":   "/usr/local/bin/grok",
		},
		files: map[string]bool{
			"/.gemini/oauth_creds.json": true,
		},
		runHandler: func(binary string, args []string, stdin string) ([]byte, []byte, int, error) {
			switch {
			case strings.HasSuffix(binary, "codex"):
				return []byte("Logged in using ChatGPT\n"), nil, 0, nil
			case strings.HasSuffix(binary, "claude"):
				return []byte(`{"loggedIn":true,"email":"owner@example.com","authMethod":"claude.ai"}`), nil, 0, nil
			case strings.HasSuffix(binary, "grok"):
				return []byte("Authenticated as @owner\n"), nil, 0, nil
			default:
				return nil, nil, 1, errors.New("unsupported")
			}
		},
	}
	s.AI.State.Mu.Lock()
	s.AI.State.CliRunner = runner
	s.AI.State.Mu.Unlock()

	view, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-probe"})
	if err != nil {
		t.Fatalf("cli-probe failed: %v", err)
	}
	if len(view.HostCLIs) != 5 {
		t.Fatalf("expected 5 host CLIs, got %d", len(view.HostCLIs))
	}
	byProvider := map[string]HostCLIStatus{}
	byBinary := map[string]HostCLIStatus{}
	for _, st := range view.HostCLIs {
		byBinary[st.Binary] = st
		if st.Provider == "google" && st.Binary == "antigravity" {
			// In this mock runner antigravity is not configured for ACP; gemini is checked below.
			continue
		}
		byProvider[st.Provider] = st
		if !st.Installed || !st.Authenticated {
			t.Fatalf("expected %s (%s) installed+authenticated, got %+v", st.Provider, st.Binary, st)
		}
	}
	if _, ok := byBinary["antigravity"]; !ok {
		t.Fatal("expected antigravity runtime in HostCLIs")
	}
	if byProvider["anthropic"].Account != "owner@example.com" {
		t.Fatalf("expected claude email account, got %q", byProvider["anthropic"].Account)
	}
	if byProvider["openai"].Account != "Logged in using ChatGPT" {
		t.Fatalf("expected codex account line, got %q", byProvider["openai"].Account)
	}
	if byProvider["google"].Account != "Google CLI" {
		t.Fatalf("expected gemini account label, got %q", byProvider["google"].Account)
	}
	if byProvider["xai"].Account != "Authenticated as @owner" {
		t.Fatalf("expected grok account label, got %q", byProvider["xai"].Account)
	}

	// Verify xai and anthropic OAuth sign-in-start remain refused.
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "xai"}); err == nil {
		t.Fatal("expected xai sign-in-start to stay refused")
	}
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "anthropic"}); err == nil {
		t.Fatal("expected anthropic sign-in-start to stay refused")
	}

	refs := map[string]string{}
	for _, p := range []string{"openai", "anthropic", "google", "xai"} {
		conn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
			Action:     "cli-connect",
			Provider:   p,
			Name:       strings.ToUpper(p) + " CLI",
			Passphrase: testPassword,
		})
		if err != nil {
			t.Fatalf("cli-connect %s failed: %v", p, err)
		}
		if conn.AuthMethod != "cli" || conn.CredentialMode != "cli" {
			t.Fatalf("unexpected auth/credential mode for %s: %+v", p, conn)
		}
		if p == "openai" {
			if conn.Catalog.State != "unverified" || len(conn.Catalog.Models) != 0 || conn.PersistentTaskAccessAvailable {
				t.Fatal("exec-only runner claimed verified Codex access")
			}
			refs[p] = conn.Ref
			continue
		}
		if conn.Catalog.State != "ready" {
			t.Fatalf("expected catalog ready for %s, got %q", p, conn.Catalog.State)
		}
		hasSelectableCLI := false
		for _, m := range conn.Catalog.Models {
			if m.Method == "cli" && m.Selectable {
				hasSelectableCLI = true
				break
			}
		}
		if !hasSelectableCLI {
			t.Fatalf("expected at least one selectable CLI model for %s: %+v", p, conn.Catalog.Models)
		}
		refs[p] = conn.Ref
	}

	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex", Ref: refs["anthropic"], Passphrase: testPassword}); err == nil {
		t.Fatal("CLI connection replaced a different provider")
	}

	// Inspect encrypted v8 vault on disk and verify zero vendor secrets & AAD tamper resistance.
	col, err := s.AI.ReadAIVaultCollection()
	if err != nil {
		t.Fatalf("readAIVaultCollection failed: %v", err)
	}
	if len(col.Accounts) != 4 {
		t.Fatalf("expected 4 v8 vault envelopes, got %d", len(col.Accounts))
	}
	for _, env := range col.Accounts {
		if env.Version != 8 || env.Mode != "cli" {
			t.Fatalf("expected Version=8 Mode=cli, got %+v", env)
		}
		plain, err := s.AI.OpenAIVaultWithContext(t.Context(), env, testPassword)
		if err != nil {
			t.Fatalf("openAIVault %s failed: %v", env.Provider, err)
		}
		if strings.Contains(string(plain), "owner@example.com") || strings.Contains(string(plain), "sk-") {
			t.Fatalf("vault payload must not store raw vendor tokens/emails: %s", string(plain))
		}
		cred, ok := providers.ParseCLIProviderCredential(plain)
		if !ok || cred.Provider != env.Provider {
			t.Fatalf("unexpected v8 credential payload: %s", string(plain))
		}
		// Mutate Provider AAD
		tampered := env
		tampered.Provider = "openai"
		if tampered.Provider == env.Provider {
			tampered.Provider = "anthropic"
		}
		if _, err := s.AI.OpenAIVaultWithContext(t.Context(), tampered, testPassword); err == nil {
			t.Fatalf("expected AAD tamper rejection when mutating Provider for %s", env.Ref)
		}
		// Mutate Ref AAD
		tamperedRef := env
		tamperedRef.Ref = env.Ref + "-tamper"
		if _, err := s.AI.OpenAIVaultWithContext(t.Context(), tamperedRef, testPassword); err == nil {
			t.Fatalf("expected AAD tamper rejection when mutating Ref for %s", env.Ref)
		}
	}

	// Verify save-over-CLI is refused.
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:         "save",
		Ref:            refs["openai"],
		Provider:       "openai",
		CredentialMode: "test",
		Key:            "fased-test-key-should-be-refused",
		Passphrase:     testPassword,
	}); err == nil {
		t.Fatal("expected save over CLI account to be refused")
	}

	// Verify models-refresh forces a host CLI re-probe and preserves ready catalog.
	beforeRuns := runner.runCount()
	refreshed, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action: "models-refresh",
		Ref:    refs["openai"],
	})
	if err != nil {
		t.Fatalf("models-refresh on CLI account failed: %v", err)
	}
	if runner.runCount() <= beforeRuns {
		t.Fatalf("expected models-refresh to invoke runner probe (before=%d, after=%d)", beforeRuns, runner.runCount())
	}
	if refreshed.Catalog.State != "unverified" {
		t.Fatalf("expected no model list from exec-only refresh, got %q", refreshed.Catalog.State)
	}

	// Lock -> Unlock -> Remove lifecycle.
	locked, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "lock", Ref: refs["anthropic"]})
	if err != nil || !locked.Locked {
		t.Fatalf("lock failed: v=%+v err=%v", locked, err)
	}
	unlocked, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "unlock",
		Ref:        refs["anthropic"],
		Passphrase: testPassword,
	})
	if err != nil || unlocked.Locked || unlocked.AuthMethod != "cli" {
		t.Fatalf("unlock failed: v=%+v err=%v", unlocked, err)
	}
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "remove",
		Ref:        refs["anthropic"],
		Passphrase: testPassword,
	}); err != nil {
		t.Fatalf("remove failed: %v", err)
	}
	afterRemove, err := s.AI.AIConnection()
	if err != nil {
		t.Fatalf("AIConnection after remove failed: %v", err)
	}
	if len(afterRemove.Connections) != 3 {
		t.Fatalf("expected 3 connections after remove, got %d", len(afterRemove.Connections))
	}
}

func (f *fakeCLIRunner) StartWithEnv(ctx context.Context, binary string, args []string, stdin string, env []string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	if len(args) > 1 && args[1] == "--device-auth" && (len(env) != 1 || !strings.Contains(env[0], "codex-device-")) {
		return nil, nil, nil, nil, errors.New("unscoped login")
	}
	return f.Start(ctx, binary, args, stdin)
}

func TestProviderCLIAuthDeviceCodeAndCancel(t *testing.T) {
	t.Parallel()

	// 1. ANSI stripping & trailing punctuation cleanup
	vURL, code := providers.ParseDeviceAuthLine("\x1b[1;36mOpen https://auth.openai.com/codex/device).\x1b[0m Code: \x1b[33mABCD-1234\x1b[0m")
	if vURL != "https://auth.openai.com/codex/device" {
		t.Fatalf("unexpected verificationUrl: %q", vURL)
	}
	if code != "ABCD-1234" {
		t.Fatalf("unexpected userCode: %q", code)
	}

	s := fixtureStore(t)
	var clock atomic.Int64
	clock.Store(time.Now().Unix())
	s.AI.Now = func() time.Time { return time.Unix(clock.Load(), 0) }

	var mu sync.Mutex
	authed := false
	holdMode := true
	runner := &fakeCLIRunner{
		paths: map[string]string{
			"codex":  "/usr/local/bin/codex",
			"gemini": "/usr/local/bin/gemini",
		},
		runHandler: func(binary string, args []string, stdin string) ([]byte, []byte, int, error) {
			mu.Lock()
			ok := authed
			mu.Unlock()
			if ok {
				return []byte("Logged in using ChatGPT\n"), nil, 0, nil
			}
			return nil, []byte("Not logged in"), 1, errors.New("exit 1")
		},
		startFn: func(ctx context.Context, binary string, args []string, stdin string) fakeCLIStartResult {
			mu.Lock()
			hold := holdMode
			mu.Unlock()
			return fakeCLIStartResult{
				lines: []string{
					"\x1b[32mVisit https://auth.openai.com/codex/device\x1b[0m",
					"Enter code: ABCD-1234",
				},
				hold: hold,
			}
		},
	}
	s.AI.State.Mu.Lock()
	s.AI.State.CliRunner = runner
	s.AI.State.Mu.Unlock()

	// Google CLI interactive terminal error
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "cli-auth-start",
		Provider: "google",
	}); err == nil || !strings.Contains(err.Error(), "interactive terminal") {
		t.Fatalf("expected google interactive terminal guidance error, got: %v", err)
	}

	// Start pending device-code auth and cancel it
	started, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "cli-auth-start",
		Provider: "openai",
	})
	if err != nil || started.CLIAuth == nil {
		t.Fatalf("cli-auth-start failed: v=%+v err=%v", started, err)
	}

	deadline := time.Now().Add(3 * time.Second)
	var cur AIConnectionView
	for time.Now().Before(deadline) {
		cur, err = s.AI.AIConnection()
		if err == nil && cur.CLIAuth != nil && cur.CLIAuth.State == "awaiting-code" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if cur.CLIAuth == nil || cur.CLIAuth.State != "awaiting-code" || cur.CLIAuth.VerificationURL != "https://auth.openai.com/codex/device" || cur.CLIAuth.UserCode != "ABCD-1234" {
		t.Fatalf("expected awaiting-code with URL+code, got %+v", cur.CLIAuth)
	}

	afterCancel, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "cli-auth-cancel",
		SignInID: cur.CLIAuth.ID,
	})
	if err != nil {
		t.Fatalf("cli-auth-cancel failed: %v", err)
	}
	if afterCancel.CLIAuth != nil {
		t.Fatalf("expected CLIAuth cleared on cancel, got %+v", afterCancel.CLIAuth)
	}
	if runner.killed() < 1 {
		t.Fatalf("expected process kill callback on cancel, got %d", runner.killed())
	}

	// Complete device-code auth flow where process exits 0 and probe reports authenticated=true
	mu.Lock()
	holdMode = false
	authed = true
	mu.Unlock()
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "cli-auth-start",
		Provider: "openai",
	}); err != nil {
		t.Fatalf("second cli-auth-start failed: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, err = s.AI.AIConnection()
		if err == nil && cur.CLIAuth != nil && cur.CLIAuth.State == "authenticated" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if cur.CLIAuth == nil || cur.CLIAuth.State != "authenticated" {
		t.Fatalf("expected CLIAuth authenticated state, got %+v", cur.CLIAuth)
	}
	grant := cur.CLIAuth
	if grant.UserCode != "" || grant.VerificationURL != "" || grant.ExpiresAt != clock.Load()+600 {
		t.Fatal("approval lifetime or redaction")
	}
	clock.Store(grant.ExpiresAt)
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex", SignInID: grant.ID, Passphrase: testPassword}); err == nil {
		t.Fatal("approval still valid at deadline")
	}
	cur, err = s.AI.AIConnection()
	if err != nil || cur.CLIAuth != nil || len(cur.Connections) != 0 {
		t.Fatal("expired approval persisted")
	}

}

func TestProviderCLIStreamingAgentV2(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)

	var mu sync.Mutex
	failNext := false
	runner := &fakeCLIRunner{
		paths: map[string]string{
			"codex":  "/usr/local/bin/codex",
			"claude": "/usr/local/bin/claude",
			"gemini": "/usr/local/bin/gemini",
		},
		files: map[string]bool{
			"/.gemini/oauth_creds.json": true,
		},
		runHandler: func(binary string, args []string, stdin string) ([]byte, []byte, int, error) {
			switch {
			case strings.HasSuffix(binary, "codex"):
				return []byte("Logged in using ChatGPT"), nil, 0, nil
			case strings.HasSuffix(binary, "claude"):
				return []byte(`{"loggedIn":true,"email":"owner@example.com"}`), nil, 0, nil
			default:
				return nil, nil, 1, errors.New("unused")
			}
		},
		startFn: func(ctx context.Context, binary string, args []string, stdin string) fakeCLIStartResult {
			mu.Lock()
			shouldFail := failNext
			mu.Unlock()
			if shouldFail {
				return fakeCLIStartResult{
					stderr: "\x1b[31mError:\x1b[0m rate limited by subscription quota",
					err:    errors.New("exit status 1"),
				}
			}
			switch {
			case strings.HasSuffix(binary, "claude"):
				return fakeCLIStartResult{
					lines: []string{
						`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hello "}}}`,
						`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"from Claude CLI"}}}`,
						`{"type":"result","usage":{"input_tokens":120,"output_tokens":34,"cache_read_input_tokens":10}}`,
					},
				}
			case strings.HasSuffix(binary, "codex"):
				return fakeCLIStartResult{
					lines: []string{
						`{"type":"item.updated","item":{"id":"m1","type":"agent_message","text":"Hello"}}`,
						`{"type":"item.updated","item":{"id":"m1","type":"agent_message","text":"Hello from Codex CLI"}}`,
						`{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"Hello from Codex CLI"}}`,
						`{"type":"turn.completed","usage":{"input_tokens":200,"cached_input_tokens":50,"output_tokens":45}}`,
					},
				}
			case strings.HasSuffix(binary, "gemini"):
				return fakeCLIStartResult{
					lines: []string{
						`{"type":"message","role":"assistant","content":"Hello from "}`,
						`{"type":"message","role":"assistant","content":"Gemini CLI"}`,
						`{"type":"result","stats":{"input_tokens":90,"output_tokens":22,"cached":8}}`,
					},
				}
			default:
				return fakeCLIStartResult{err: errors.New("unknown binary")}
			}
		},
	}
	s.AI.State.Mu.Lock()
	s.AI.State.CliRunner = runner
	s.AI.State.ApiCredentials = true
	s.AI.State.Mu.Unlock()

	type expectation struct {
		provider   string
		wantText   string
		wantDeltas []string
		inTok      int64
		outTok     int64
		cacheTok   int64
	}
	cases := []expectation{
		{
			provider:   "anthropic",
			wantText:   "Hello from Claude CLI",
			wantDeltas: []string{"Hello ", "from Claude CLI"},
			inTok:      120,
			outTok:     34,
			cacheTok:   10,
		},
		{
			provider:   "openai",
			wantText:   "Hello from Codex CLI",
			wantDeltas: []string{"Hello", " from Codex CLI"},
			inTok:      200,
			outTok:     45,
			cacheTok:   50,
		},
		{
			provider:   "google",
			wantText:   "Hello from Gemini CLI",
			wantDeltas: []string{"Hello from ", "Gemini CLI"},
			inTok:      90,
			outTok:     22,
			cacheTok:   8,
		},
	}

	var anthropicRef string
	for _, tc := range cases {
		conn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
			Action:     "cli-connect",
			Provider:   tc.provider,
			Name:       tc.provider + " sub",
			Passphrase: testPassword,
		})
		if err != nil {
			t.Fatalf("cli-connect %s failed: %v", tc.provider, err)
		}
		if tc.provider == "openai" {
			refreshCodexFixture(t, s, conn.Ref)
		}
		if tc.provider == "anthropic" {
			anthropicRef = conn.Ref
		}
		v, e := s.AI.AIConnection(conn.Ref)
		if e != nil {
			t.Fatal(e)
		}
		approvePrivacy(t, s, providers.Disclosure{Ref: v.Ref, Model: v.Model, Purpose: "chat", Mode: "redacted", Tools: true})
		thread, err := s.History.CreateThread(t.Context(), "wen-operator", "CLI "+tc.provider, conn.Ref, "")
		if err != nil {
			t.Fatalf("CreateThread %s failed: %v", tc.provider, err)
		}
		var deltas []string
		res, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Say hi"}, func(ev AgentStreamEvent) {
			if ev.Type == "text_delta" && ev.Delta != "" {
				deltas = append(deltas, ev.Delta)
			}
		})
		if err != nil {
			t.Fatalf("RunAgentV2Turn %s failed: %v", tc.provider, err)
		}
		if res.LastMessage == nil || res.LastMessage.Content != tc.wantText {
			t.Fatalf("%s message mismatch: got %+v, want %q", tc.provider, res.LastMessage, tc.wantText)
		}
		if jsonDelta, _ := json.Marshal(deltas); string(jsonDelta) != func() string { b, _ := json.Marshal(tc.wantDeltas); return string(b) }() {
			t.Fatalf("%s deltas mismatch: got %v, want %v", tc.provider, deltas, tc.wantDeltas)
		}
		if res.LastMessage.InputTokens != tc.inTok || res.LastMessage.OutputTokens != tc.outTok || res.LastMessage.CachedTokens != tc.cacheTok {
			t.Fatalf("%s usage mismatch: got %+v", tc.provider, res.LastMessage)
		}
	}

	// Non-zero exit with ANSI stderr produces sanitized error without ANSI codes.
	mu.Lock()
	failNext = true
	mu.Unlock()
	thread, err := s.History.CreateThread(t.Context(), "wen-operator", "CLI error", anthropicRef, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Turns.Run(t.Context(), thread.ID, AgentV2PromptInput{Content: "Trigger error"}, nil); err == nil {
		t.Fatal("expected non-zero CLI exit to fail turn")
	} else if strings.Contains(err.Error(), "\x1b") || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("expected ANSI-sanitized error mentioning rate limited, got %q", err.Error())
	}
}

func TestSanitizedCLIEnvUsesAllowlist(t *testing.T) {
	t.Setenv("FASED_SECRET_TEST", "must-strip")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "must-strip-aws")
	t.Setenv("OPENAI_API_KEY", "sk-must-strip-parent")

	env := providers.SanitizedCLIEnv()
	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{"FASED_SECRET_TEST", "AWS_SECRET_ACCESS_KEY", "OPENAI_API_KEY", "must-strip"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("sanitizedCLIEnv leaked %q", forbidden)
		}
	}
	if !strings.Contains(joined, "NO_COLOR=1") {
		t.Fatalf("expected NO_COLOR=1 in sanitizedCLIEnv")
	}
}

func TestSetupAdmissionWithoutNPM(t *testing.T) {
	s := fixtureStore(t)
	r := &fakeCLIRunner{paths: map[string]string{}}
	s.AI.State.CliRunner = r
	probe, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-probe"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range probe.HostCLIs {
		if h.Binary == "codex" && !h.CanAutoInstall {
			t.Error("missing verified Codex install without npm")
		}
	}
	r.paths["npm"] = "/usr/bin/npm"
	probe, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-probe"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range probe.HostCLIs {
		if h.Binary != "codex" && h.CanAutoInstall {
			t.Errorf("unapproved install: %s", h.Binary)
		}
	}
}

func TestSetupRejectsWrongIdentity(t *testing.T) {
	for _, reply := range []string{"Not logged in", "Logged in using an API key - secret"} {
		s := fixtureStore(t)
		s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{"codex": "/usr/bin/codex"}, runHandler: func(_ string, args []string, _ string) ([]byte, []byte, int, error) {
			if args[0] == "--version" {
				return []byte("codex-cli 0.180.0"), nil, 0, nil
			}
			return []byte(reply), nil, 0, nil
		}}
		v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-probe"})
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range v.HostCLIs {
			if h.Binary == "codex" && (h.Authenticated || h.Account != "") {
				t.Error("invalid subscription admitted")
			}
		}
	}
}

func TestSetupLiveCodexInstall(t *testing.T) {
	if os.Getenv("FASED_TEST_CODEX_DOWNLOAD") != "1" {
		t.Skip("opt-in official release download")
	}
	s := fixtureStore(t)
	h := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "PATH"} {
		t.Setenv(k, h)
	}
	for _, k := range []string{"DISPLAY", "WAYLAND_DISPLAY", "CODEX_HOME", "DBUS_SESSION_BUS_ADDRESS"} {
		t.Setenv(k, "")
	}
	s.AI.State.CliRunner = providers.OsCLIRunner{}
	var first os.FileInfo
	for i := 0; i < 2; i++ {
		v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-install", Provider: "openai", Binary: "codex"})
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, st := range v.HostCLIs {
			if st.Binary != "codex" {
				continue
			}
			found = true
			if !st.Installed || !st.Managed || st.Authenticated || st.CanAutoInstall || st.Problem != "" || !strings.HasPrefix(st.BinaryPath, h) {
				t.Fatalf("unexpected managed status: %+v", st)
			}
			info, err := os.Stat(st.BinaryPath)
			if err != nil {
				t.Fatal(err)
			}
			if first != nil && !os.SameFile(first, info) {
				t.Fatal("existing binary was replaced")
			}
			first = info
			t.Logf("verified managed version %s on attempt %d", st.Version, i+1)
		}
		if !found {
			t.Fatal("missing Codex status")
		}
	}
}

func TestSetupManualProbeIsScoped(t *testing.T) {
	s := fixtureStore(t)
	path := filepath.Join(t.TempDir(), "codex")
	s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{path: path, "relative/codex": path}, runHandler: func(_ string, _ []string, _ string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT"), nil, 0, nil
	}}
	cmd := AIConnectionCommand{Action: "cli-probe", Provider: "openai", Binary: "codex", BinaryPath: path}
	v, err := s.AI.ChangeAIConnection(t.Context(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range v.HostCLIs {
		if h.Binary == "codex" && h.Authenticated && h.BinaryPath == path {
			found = true
		}
	}
	if !found {
		t.Error("manual probe missing")
	}
	v, err = s.AI.AIConnection("")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range v.HostCLIs {
		if h.Binary == "codex" && h.Installed {
			t.Fatal("custom probe changed default status")
		}
	}
	cmd.BinaryPath = "relative/codex"
	if _, err = s.AI.ChangeAIConnection(t.Context(), cmd); err == nil {
		t.Error("relative executable accepted")
	}
}

func TestProviderCLIRejectsExpiredDeviceGrant(t *testing.T) {
	s := fixtureStore(t)
	s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{"codex": "/usr/bin/codex"}, runHandler: func(_ string, _ []string, _ string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT"), nil, 0, nil
	}}
	_, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex", Passphrase: testPassword, SignInID: "expired"})
	if err == nil {
		t.Fatal("expired device approval fell back to host credentials")
	}
}

func TestCodexAccountLabels(t *testing.T) {
	s := fixtureStore(t)
	s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{"codex": "/usr/local/bin/codex"}, runHandler: func(string, []string, string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT\n"), nil, 0, nil
	}}
	for i, name := range []string{"", "Codex CLI 2", "Codex CLI", "Research", ""} {
		got, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex", ConfigDir: filepath.Join(t.TempDir(), "codex"), Name: name, Passphrase: testPassword})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"Codex CLI", "Codex CLI 2", "Codex CLI 3", "Research", "Codex CLI 4"}[i]
		if got.Name != want {
			t.Errorf("connect %d: got %q want %q", i, got.Name, want)
		}
		v, err := s.AI.AIConnection(got.Ref)
		if err != nil || v.Name != want || len(v.Connections) != i+1 || v.Connections[i].Name != want || v.Connections[i].Ref != got.Ref {
			t.Errorf("account %d: inconsistent detail/list: %v", i, err)
		}
	}
}

func TestCodexReconnectPreservesBinding(t *testing.T) {
	s := fixtureStore(t)
	s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{"codex": "/usr/local/bin/codex"}, runHandler: func(string, []string, string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT\n"), nil, 0, nil
	}}
	cmd := AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex", Name: "Research", ConfigDir: "/tmp/fased-test-research", Passphrase: testPassword}
	a, err := s.AI.ChangeAIConnection(t.Context(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Name = ""
	b, err := s.AI.ChangeAIConnection(t.Context(), cmd)
	if err != nil || b.Ref != a.Ref || b.Name != a.Name || len(b.Connections) != 1 {
		t.Errorf("same runtime duplicated on retry: %v", err)
	}
	cmd.Ref = a.Ref
	c, err := s.AI.ChangeAIConnection(t.Context(), cmd)
	if err != nil || c.Ref != a.Ref || c.Name != a.Name {
		t.Errorf("reconnect changed binding: %v", err)
	}
	cmd.ConfigDir = "/tmp/fased-test-other"
	if _, err = s.AI.ChangeAIConnection(t.Context(), cmd); err == nil {
		t.Error("changed runtime silently inherited binding")
	}
	v, err := s.AI.AIConnection(a.Ref)
	if err != nil || v.Ref != a.Ref || len(v.Connections) != 1 {
		t.Fatal("prior binding lost")
	}
	cmd.Ref = ""
	other, err := s.AI.ChangeAIConnection(t.Context(), cmd)
	if err != nil || other.Ref == a.Ref {
		t.Fatalf("separate account: %v", err)
	}
	// Simulate two older records pointing to one runtime, without touching the vault.
	s.AI.State.Mu.Lock()
	prior := s.AI.State.Accounts[other.Ref].Key
	s.AI.State.Accounts[other.Ref].Key = append([]byte(nil), s.AI.State.Accounts[a.Ref].Key...)
	s.AI.State.Mu.Unlock()
	cmd.ConfigDir = "/tmp/fased-test-research"
	if _, err = s.AI.ChangeAIConnection(t.Context(), cmd); err == nil || !strings.Contains(err.Error(), "select the saved account") {
		t.Fatalf("ambiguous runtime: %v", err)
	}
	s.AI.State.Mu.Lock()
	s.AI.State.Accounts[other.Ref].Key = prior
	s.AI.State.Mu.Unlock()
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "remove", Ref: other.Ref, Passphrase: testPassword}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "set-enabled", Ref: a.Ref, Disabled: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), cmd); err == nil {
		t.Fatal("disabled binding reused")
	}
	s.AI.LockAIConnection()
	if _, err = s.AI.ChangeAIConnection(t.Context(), cmd); err == nil {
		t.Fatal("locked binding duplicated")
	}
	v, err = s.AI.AIConnection(a.Ref)
	if err != nil || len(v.Connections) != 1 || !v.Locked || !v.Disabled {
		t.Fatalf("surviving account changed: %v", err)
	}

}

type deviceIdentityRunner struct {
	*fakeCLIRunner
	user, workspace string
	pending         bool
}

func (r *deviceIdentityRunner) CodexIdentity(ctx context.Context, binary, home string) (string, string) {
	if r.pending {
		r.pending = false
		return "", ""
	}
	return r.user, r.workspace
}

func TestCodexDeviceIdentity(t *testing.T) {
	s := fixtureStore(t)
	r := &deviceIdentityRunner{&fakeCLIRunner{paths: map[string]string{"codex": "/usr/local/bin/codex"}, runHandler: func(string, []string, string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT"), nil, 0, nil
	}, startFn: func(context.Context, string, []string, string) fakeCLIStartResult {
		return fakeCLIStartResult{lines: []string{"Success"}}
	}}, "u1", "w1", true}
	s.AI.State.CliRunner = r
	connect := func(ref string) (AIConnectionView, error) {
		cmd := AIConnectionCommand{Provider: "openai", Binary: "codex", Action: "cli-auth-start", Ref: ref}
		v, err := s.AI.ChangeAIConnection(t.Context(), cmd)
		if err != nil {
			return v, err
		}
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			v, err = s.AI.AIConnection()
			if err != nil || v.CLIAuth == nil {
				t.Fatal("missing approval", err)
			}
			if v.CLIAuth.State == "authenticated" {
				cmd.Action = "cli-connect"
				cmd.SignInID = v.CLIAuth.ID
				cmd.Passphrase = testPassword
				return s.AI.ChangeAIConnection(t.Context(), cmd)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("no approval")
		return v, err
	}
	a, err := connect("")
	if err != nil {
		t.Fatal(err)
	}
	b, err := connect("")
	if err != nil || a.Ref != b.Ref || len(b.Connections) != 1 {
		t.Fatalf("repeat approval created another account: %v", err)
	}
	c, err := connect(a.Ref)
	if err != nil || a.Ref != c.Ref || len(c.Connections) != 1 {
		t.Fatalf("reconnect lost reference: %v", err)
	}
	r.workspace = "w2"
	if _, err = connect(a.Ref); err == nil {
		t.Fatal("wrong workspace inherited binding")
	}
	d, err := connect("")
	if err != nil || d.Ref == a.Ref || len(d.Connections) != 2 {
		t.Fatal("distinct workspace", err)
	}
	r.user = "u2"
	f, err := connect("")
	if err != nil || f.Ref == d.Ref || len(f.Connections) != 3 {
		t.Fatal("distinct user", err)
	}
	r.user = ""
	if _, err = connect(""); err == nil {
		t.Fatal("unknown identity saved automatically")
	}
	v, err := s.AI.AIConnection(a.Ref)
	if err != nil || len(v.Connections) != 3 || v.Ref != a.Ref || v.Locked {
		t.Fatal("prior account changed", err)
	}
}

func TestProviderCLIClaudeSubscriptionHeld(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = false
	s.AI.State.ApiCredentials = true
	s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{"claude": "/usr/local/bin/claude"}, runHandler: func(binary string, args []string, stdin string) ([]byte, []byte, int, error) {
		return []byte(`{"loggedIn":true,"authMethod":"claude.ai"}`), nil, 0, nil
	}}
	_, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "anthropic", Binary: "claude", Name: "Claude", Passphrase: testPassword})
	if err == nil || !strings.Contains(err.Error(), "Anthropic API key") {
		t.Fatalf("expected API-only admission, got %v", err)
	}
}
