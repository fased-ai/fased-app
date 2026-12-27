package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
)

func FormatCLIPrompt(prompt agents.Prompt) (systemPrompt string, conversation string) {
	sys := strings.TrimSpace(prompt.Instructions)
	var b strings.Builder
	if len(sys) > 6000 {
		b.WriteString("System instructions:\n")
		b.WriteString(sys)
		b.WriteString("\n\n")
		sys = ""
	}
	for _, m := range prompt.Messages {
		switch m.Role {
		case "user":
			if strings.TrimSpace(m.Content) != "" {
				b.WriteString("User:\n")
				b.WriteString(strings.TrimSpace(m.Content))
				b.WriteString("\n\n")
			}
		case "assistant":
			if strings.TrimSpace(m.Content) != "" {
				b.WriteString("Assistant:\n")
				b.WriteString(strings.TrimSpace(m.Content))
				b.WriteString("\n\n")
			}
		}
	}
	if len(prompt.CurrentTurnImages) > 0 {
		b.WriteString(fmt.Sprintf("[Vision note: %d chart screenshot(s) attached; CLI transport is text-only, inspect market tools for live bar data.]\n", len(prompt.CurrentTurnImages)))
	}
	return sys, strings.TrimSpace(b.String())
}

func CliExecArgs(provider, binary, model, sysPrompt, mcpConfigPath string, mcpArgs []string) ([]string, string, error) {
	switch provider {
	case "anthropic":
		args := []string{
			"-p",
			"--output-format", "stream-json",
			"--verbose",
			"--include-partial-messages",
			"--no-session-persistence",
			"--strict-mcp-config",
			"--tools", "",
		}
		if mcpConfigPath != "" {
			args = append(args, "--mcp-config", mcpConfigPath, "--allowedTools", "mcp__"+agents.CLIMCPServerName+"__*")
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		if sysPrompt != "" {
			args = append(args, "--system-prompt", sysPrompt)
		}
		return args, binary, nil

	case "openai":
		args := []string{
			"exec",
			"--json",
			"--ephemeral",
			"--skip-git-repo-check",
			"--sandbox", "read-only",
			"-c", "features.shell_tool=false",
			"-c", `web_search="disabled"`,
		}
		if model != "" {
			args = append(args, "-m", model)
		}
		if len(mcpArgs) > 0 {
			args = append(args, mcpArgs...)
		}
		args = append(args, "-")
		return args, binary, nil

	case "google":
		args := []string{"-o", "stream-json"}
		if len(mcpArgs) > 0 {
			args = append(args, mcpArgs...)
		}
		if model != "" {
			args = append(args, "-m", model)
		}
		return args, binary, nil

	case "xai":
		args := []string{"--no-tools", "-p", "-"}
		if model != "" {
			args = append(args, "--model", model)
		}
		return args, binary, nil

	default:
		return nil, "", errors.New("unsupported CLI provider")
	}
}

func parseClaudeStreamLine(line string, fullText *strings.Builder, result *Result, cb agents.Callbacks, needParaBreak *bool) (errMsg string) {
	var ev struct {
		Type    string `json:"type"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
		Event   struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
		Usage *struct {
			Input     int64 `json:"input_tokens"`
			Output    int64 `json:"output_tokens"`
			CacheRead int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal([]byte(line), &ev) != nil {
		return ""
	}
	switch ev.Type {
	case "stream_event":
		if ev.Event.Type == "message_start" && fullText.Len() > 0 && needParaBreak != nil {
			*needParaBreak = true
		}
		if ev.Event.Type == "content_block_delta" && ev.Event.Delta.Type == "text_delta" && ev.Event.Delta.Text != "" {
			delta := ev.Event.Delta.Text
			if needParaBreak != nil && *needParaBreak {
				*needParaBreak = false
				if !strings.HasSuffix(fullText.String(), "\n") && !strings.HasPrefix(delta, "\n") {
					fullText.WriteString("\n\n")
					if cb.OnTextDelta != nil {
						cb.OnTextDelta("\n\n")
					}
				}
			}
			fullText.WriteString(delta)
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(delta)
			}
		}
	case "assistant":
		if fullText.Len() == 0 {
			for _, part := range ev.Message.Content {
				if part.Type == "text" && part.Text != "" {
					fullText.WriteString(part.Text)
					if cb.OnTextDelta != nil {
						cb.OnTextDelta(part.Text)
					}
				}
			}
		}
	case "result":
		if ev.Usage != nil {
			result.InputTokens = ev.Usage.Input
			result.OutputTokens = ev.Usage.Output
			result.CachedTokens = ev.Usage.CacheRead
		}
		if ev.IsError && ev.Result != "" {
			return SanitizeDiagValue(ev.Result, 200)
		}
		if fullText.Len() == 0 && ev.Result != "" {
			fullText.WriteString(ev.Result)
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(ev.Result)
			}
		}
	}
	return ""
}

func parseCodexStreamLine(line string, fullText *strings.Builder, itemSeen map[string]string, result *Result, cb agents.Callbacks) (errMsg string) {
	var ev struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Error   *struct {
			Message string `json:"message"`
		} `json:"error"`
		Item *struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Usage *struct {
			Input  int64 `json:"input_tokens"`
			Cached int64 `json:"cached_input_tokens"`
			Output int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal([]byte(line), &ev) != nil {
		return ""
	}
	switch ev.Type {
	case "item.updated", "item.completed":
		if ev.Item != nil && (ev.Item.Type == "agent_message" || ev.Item.Type == "message") && ev.Item.Text != "" {
			key := ev.Item.ID
			if key == "" {
				key = "_default"
			}
			prev := itemSeen[key]
			if strings.HasPrefix(ev.Item.Text, prev) {
				delta := ev.Item.Text[len(prev):]
				if delta != "" {
					itemSeen[key] = ev.Item.Text
					fullText.WriteString(delta)
					if cb.OnTextDelta != nil {
						cb.OnTextDelta(delta)
					}
				}
			} else if ev.Item.Text != prev {
				itemSeen[key] = ev.Item.Text
				fullText.WriteString(ev.Item.Text)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(ev.Item.Text)
				}
			}
		}
	case "turn.completed":
		if ev.Usage != nil {
			result.InputTokens = ev.Usage.Input
			result.CachedTokens = ev.Usage.Cached
			result.OutputTokens = ev.Usage.Output
		}
	case "error", "turn.failed":
		if ev.Error != nil && ev.Error.Message != "" {
			return SanitizeDiagValue(ev.Error.Message, 200)
		}
		if ev.Message != "" {
			return SanitizeDiagValue(ev.Message, 200)
		}
	}
	return ""
}

func parseGeminiStreamLine(line string, fullText *strings.Builder, result *Result, cb agents.Callbacks) (errMsg string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return ""
	}
	if !strings.HasPrefix(trimmed, "{") {
		if fullText.Len() > 0 {
			fullText.WriteByte('\n')
			if cb.OnTextDelta != nil {
				cb.OnTextDelta("\n")
			}
		}
		fullText.WriteString(line)
		if cb.OnTextDelta != nil {
			cb.OnTextDelta(line)
		}
		return ""
	}
	var ev struct {
		Type     string `json:"type"`
		Role     string `json:"role"`
		Content  string `json:"content"`
		Response string `json:"response"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
		Stats *struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
			Cached       int64 `json:"cached"`
		} `json:"stats"`
	}
	if json.Unmarshal([]byte(trimmed), &ev) != nil {
		return ""
	}
	if ev.Error != nil && ev.Error.Message != "" {
		return SanitizeDiagValue(ev.Error.Message, 200)
	}
	if (ev.Type == "message" || ev.Role == "assistant" || ev.Role == "model") && ev.Content != "" {
		fullText.WriteString(ev.Content)
		if cb.OnTextDelta != nil {
			cb.OnTextDelta(ev.Content)
		}
	}
	if ev.Type == "result" {
		if ev.Stats != nil {
			result.InputTokens = ev.Stats.InputTokens
			result.OutputTokens = ev.Stats.OutputTokens
			result.CachedTokens = ev.Stats.Cached
		}
		if fullText.Len() == 0 && ev.Response != "" {
			fullText.WriteString(ev.Response)
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(ev.Response)
			}
		}
	}
	return ""
}

func streamProviderCLIV2(ctx context.Context, s *Connections, target Route, prompt agents.Prompt, cb agents.Callbacks) (Result, error) {
	s.State.Mu.Lock()
	v, err := s.aiConnectionLocked(target.Ref)
	state := s.CredentialLocked(target.Ref)
	cred, ok := ParseCLIProviderCredential(state.Key)
	lockedOut := (v.Provider == "anthropic" && !s.ProviderFixture()) || err != nil || v.Ref != target.Ref || v.Locked || v.Disabled || v.PlanPaused || v.AuthMethod != "cli" || !ok || cred.Provider != target.Provider
	runner := s.cliRunner()
	s.State.Mu.Unlock()
	if lockedOut {
		return Result{}, errors.New("CLI subscription account is locked or unavailable")
	}

	var lease *agents.Lease
	if len(prompt.Tools) > 0 && s != nil {
		bridge, bErr := s.Bridge()
		if bErr == nil && bridge != nil {
			lease = bridge.RegisterTurn(ctx, prompt, cb)
			defer lease.Release()
		}
	}

	res, err := s.streamCLIWithCred(ctx, runner, target, cred, prompt, lease, cb)
	if lease != nil {
		calls, approvals, awaiting := lease.Snapshot()
		res.CLIToolCalls = calls
		res.CLIApprovals = approvals
		res.AwaitingApproval = awaiting
	}
	return res, err
}

func codexMCPConfigArgs(baseURL string) []string {
	if baseURL == "" {
		return nil
	}
	return []string{
		"-c", fmt.Sprintf("mcp_servers.%s.url=%q", agents.CLIMCPServerName, baseURL),
		"-c", fmt.Sprintf("mcp_servers.%s.bearer_token_env_var=%q", agents.CLIMCPServerName, agents.CLIMCPBearerEnvVar),
		"-c", fmt.Sprintf("mcp_servers.%s.enabled=true", agents.CLIMCPServerName),
	}
}

func WriteCLIMCPTempConfig(filename string, payload any) (dir string, filePath string, err error) {
	dir, err = os.MkdirTemp("", "fased-cli-mcp-*")
	if err != nil {
		return "", "", err
	}
	_ = os.Chmod(dir, 0o700)
	encoded, err := json.Marshal(payload)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", "", err
	}
	filePath = filepath.Join(dir, filename)
	if err := os.WriteFile(filePath, encoded, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", "", err
	}
	return dir, filePath, nil
}

func resolveCLIBinary(runner CLIRunner, cred cliProviderCredential) (string, error) {
	lookupTarget := cred.Binary
	if cred.BinaryPath != "" {
		if !ValidCustomCLIBinaryPathForVendor(cred.BinaryPath, cred.Binary) {
			return "", errors.New("invalid CLI binary path")
		}
		lookupTarget = ExpandCLIUserPath(cred.BinaryPath)
	}
	binPath, err := runner.LookPath(lookupTarget)
	if err != nil || binPath == "" {
		return "", errors.New(cred.Binary + " CLI is not installed on this host")
	}

	return binPath, nil
}

func (s *Connections) streamCLIWithCred(ctx context.Context, runner CLIRunner, target Route, cred cliProviderCredential, prompt agents.Prompt, lease *agents.Lease, cb agents.Callbacks) (Result, error) {
	if cred.Binary == "antigravity" {
		return streamAntigravityACPV2(ctx, runner, target, cred, prompt, lease, cb)
	}

	binPath, err := resolveCLIBinary(runner, cred)
	if err != nil {
		return Result{}, err
	}

	sysPrompt, conversation := FormatCLIPrompt(prompt)
	if note := agents.CLIMCPSystemPromptNote(lease.HasTools()); note != "" {
		if sysPrompt != "" {
			sysPrompt += "\n\n" + note
		} else {
			sysPrompt = note
		}
	}
	if target.Provider != "anthropic" && sysPrompt != "" {
		conversation = "System instructions:\n" + sysPrompt + "\n\n" + conversation
		sysPrompt = ""
	}
	extraArgs, err := ParseSafeCLILaunchArgs(cred.LaunchArgs)
	if err != nil {
		return Result{}, err
	}
	extraEnv := cliConfigEnvWithShadow(cred.Provider, cred.Binary, cred.ConfigDir, cred.ShadowHome)
	var mcpConfigPath string
	var mcpArgs []string
	var mcpURL string
	hasCLIMCP := lease.HasTools()
	if cred.Binary == "gemini" {
		// Always disable non-MCP built-in shell/filesystem/web tools on Gemini CLI.
		geminiSettings := map[string]any{
			"tools": map[string]any{
				"core": []string{},
				"exclude": []string{
					"run_shell_command",
					"write_file",
					"replace",
					"read_file",
					"read_many_files",
					"list_directory",
					"glob",
					"search_file_content",
					"google_web_search",
					"web_fetch",
				},
			},
		}
		if hasCLIMCP {
			geminiSettings["mcpServers"] = map[string]any{
				agents.CLIMCPServerName: map[string]any{
					"httpUrl": lease.TurnURL(),
					"headers": map[string]string{
						"Authorization": "Bearer " + lease.Token(),
					},
					"trust": true,
				},
			}
			mcpArgs = []string{"--allowed-mcp-server-names", agents.CLIMCPServerName}
		}
		mcpDir, cfgPath, wErr := WriteCLIMCPTempConfig("settings.json", geminiSettings)
		if wErr == nil {
			defer os.RemoveAll(mcpDir)
			extraEnv = append(extraEnv, "GEMINI_CLI_SYSTEM_SETTINGS_PATH="+cfgPath)
		}
	} else if hasCLIMCP {
		switch cred.Binary {
		case "claude":
			mcpDir, cfgPath, wErr := WriteCLIMCPTempConfig("mcp.json", map[string]any{
				"mcpServers": map[string]any{
					agents.CLIMCPServerName: map[string]any{
						"type": "http",
						"url":  lease.TurnURL(),
						"headers": map[string]string{
							"Authorization": fmt.Sprintf("Bearer ${%s}", agents.CLIMCPBearerEnvVar),
						},
					},
				},
			})
			if wErr == nil {
				defer os.RemoveAll(mcpDir)
				mcpConfigPath = cfgPath
				extraEnv = append(extraEnv, agents.CLIMCPBearerEnvVar+"="+lease.Token())
			}
		case "codex":
			mcpURL = lease.TurnURL()
			mcpArgs = codexMCPConfigArgs(mcpURL)
			extraEnv = append(extraEnv, agents.CLIMCPBearerEnvVar+"="+lease.Token())
		}
	}

	if cred.Binary == "codex" {
		codexExtraArgs := append(append([]string(nil), extraArgs...), mcpArgs...)
		appRes, used, appErr := runCodexAppServerTurn(ctx, runner, &s.codex, codexAppServerTurnRequest{
			BinPath:     binPath,
			Cred:        cred,
			Model:       target.Model,
			Prompt:      conversation,
			MCPURL:      mcpURL,
			ExtraArgs:   codexExtraArgs,
			ExtraEnv:    extraEnv,
			OnTextDelta: cb.OnTextDelta,
		})
		if used {
			if appErr != nil {
				return Result{}, appErr
			}
			return Result{
				Text:         appRes.Text,
				InputTokens:  appRes.InputTokens,
				CachedTokens: appRes.CachedTokens,
				OutputTokens: appRes.OutputTokens,
				FinishReason: "stop",
			}, nil
		}
		if cred.ShadowHome != "" {
			if _, isOS := runner.(OsCLIRunner); isOS {
				if _, prepErr := PrepareCodexShadowHome(cred.ConfigDir, cred.ShadowHome); prepErr != nil {
					return Result{}, prepErr
				}
			}
		}
	}

	args, _, err := CliExecArgs(cred.Provider, binPath, target.Model, sysPrompt, mcpConfigPath, mcpArgs)
	if err != nil {
		return Result{}, err
	}
	if len(extraArgs) > 0 {
		args = appendSafeCLIExecArgs(cred.Provider, args, extraArgs)
	}

	execCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	var stdout, stderr io.ReadCloser
	var waitFn func() error
	var killFn func()
	var startErr error
	if er, ok := runner.(envCLIRunner); ok && len(extraEnv) > 0 {
		stdout, stderr, waitFn, killFn, startErr = er.StartWithEnv(execCtx, binPath, args, conversation, extraEnv)
	} else {
		stdout, stderr, waitFn, killFn, startErr = runner.Start(execCtx, binPath, args, conversation)
	}
	if startErr != nil {
		return Result{}, errors.New("failed to launch " + cred.Binary + " CLI")
	}
	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-execCtx.Done():
			if killFn != nil {
				killFn()
			}
		case <-doneWatch:
		}
	}()
	defer close(doneWatch)

	errCh := make(chan string, 1)
	go func() {
		if stderr == nil {
			errCh <- ""
			return
		}
		defer stderr.Close()
		raw, _ := io.ReadAll(io.LimitReader(stderr, 8192))
		errCh <- SanitizeDiagValue(stripANSI(string(raw)), 240)
	}()

	var fullText strings.Builder
	var turnResult Result
	var streamErrMsg string
	codexSeen := map[string]string{}
	var claudeParaBreak bool

	if stdout != nil {
		defer stdout.Close()
		scanner := bufio.NewScanner(io.LimitReader(stdout, 2*1024*1024))
		scanner.Buffer(make([]byte, 8192), 256*1024)
		for scanner.Scan() {
			line := scanner.Text()
			switch cred.Provider {
			case "anthropic":
				if msg := parseClaudeStreamLine(line, &fullText, &turnResult, cb, &claudeParaBreak); msg != "" {
					streamErrMsg = msg
				}
			case "openai":
				if msg := parseCodexStreamLine(line, &fullText, codexSeen, &turnResult, cb); msg != "" {
					streamErrMsg = msg
				}
			case "google":
				if msg := parseGeminiStreamLine(line, &fullText, &turnResult, cb); msg != "" {
					streamErrMsg = msg
				}
			default:
				if fullText.Len() > 0 {
					fullText.WriteByte('\n')
					if cb.OnTextDelta != nil {
						cb.OnTextDelta("\n")
					}
				}
				fullText.WriteString(line)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(line)
				}
			}
			if fullText.Len() > 1024*1024 {
				break
			}
		}
	}

	stderrMsg := <-errCh
	waitErr := error(nil)
	if waitFn != nil {
		waitErr = waitFn()
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if streamErrMsg != "" && fullText.Len() == 0 {
		return Result{}, errors.New(streamErrMsg)
	}
	if waitErr != nil {
		if stderrMsg != "" {
			return Result{}, errors.New(cred.Binary + " failed: " + stderrMsg)
		}
		return Result{}, errors.New(cred.Binary + " execution failed")
	}
	turnResult.Text = strings.TrimSpace(fullText.String())
	if turnResult.Text == "" {
		return Result{}, errors.New(cred.Binary + " returned an empty reply")
	}
	turnResult.FinishReason = "stop"
	return turnResult, nil
}

func appendSafeCLIExecArgs(provider string, base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	if provider == "openai" && len(base) > 0 && base[len(base)-1] == "-" {
		out := make([]string, 0, len(base)+len(extra))
		out = append(out, base[:len(base)-1]...)
		out = append(out, extra...)
		out = append(out, "-")
		return out
	}
	out := make([]string, 0, len(base)+len(extra))
	out = append(out, base...)
	out = append(out, extra...)
	return out
}

var errAntigravityLogin = errors.New("Antigravity ACP requires Google sign-in. Run '" + antigravityLoginCommand + "' and reconnect")

func streamAntigravityACPV2(ctx context.Context, runner CLIRunner, target Route, cred cliProviderCredential, prompt agents.Prompt, lease *agents.Lease, cb agents.Callbacks) (Result, error) {
	interactive, ok := runner.(interactiveCLIRunner)
	if !ok {
		return Result{}, errors.New("Antigravity ACP requires interactive stdio support")
	}
	_, isolated := runner.(*isolatedRunner)
	binPath, cwd := "antigravity", "/work"
	var extraArgs []string
	if !isolated {
		var err error
		binPath, err = DiscoverAntigravityACP(runner, cred.BinaryPath)
		if err != nil {
			return Result{}, err
		}
		extraArgs, err = ParseSafeCLILaunchArgs(cred.LaunchArgs)
		if err != nil {
			return Result{}, err
		}

		cwd, err = os.MkdirTemp("", "fased-acp-turn-*")
		if err != nil {
			return Result{}, err
		}
		defer os.RemoveAll(cwd)

	}
	execCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	acpArgs := append([]string{"acp", "--stdio", "--disable-telemetry"}, extraArgs...)
	stdin, stdout, stderr, waitFn, killFn, err := interactive.StartInteractive(
		execCtx,
		binPath,
		acpArgs,
		antigravityACPEnv(cred.ConfigDir),
	)
	if err != nil {
		return Result{}, errors.New("failed to launch Antigravity ACP")
	}

	errCh := make(chan string, 1)
	go func() {
		if stderr == nil {
			errCh <- ""
			return
		}
		defer stderr.Close()
		raw, _ := io.ReadAll(io.LimitReader(stderr, 8192))
		errCh <- SanitizeDiagValue(stripANSI(string(raw)), 240)
	}()

	conn := newACPConn(stdin, stdout)
	doneWatch := make(chan struct{})
	watchDone := make(chan struct{})
	var cancelOnce sync.Once
	var sessionIDMu sync.Mutex
	var activeSessionID string
	sendCancelAndKill := func() {
		cancelOnce.Do(func() {
			sessionIDMu.Lock()
			sid := activeSessionID
			sessionIDMu.Unlock()
			if sid != "" {
				sent := make(chan struct{})
				go func() {
					_ = conn.sendJSON(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/cancel",
						"params":  map[string]any{"sessionId": sid},
					})
					close(sent)
				}()
				select {
				case <-sent:
				case <-time.After(150 * time.Millisecond):
				}
			}
			if killFn != nil {
				killFn()
			}
		})
	}
	go func() {
		defer close(watchDone)
		select {
		case <-execCtx.Done():
			sendCancelAndKill()
		case <-doneWatch:
			if execCtx.Err() != nil {
				sendCancelAndKill()
			}
		}
	}()
	defer func() {
		close(doneWatch)
		<-watchDone
		if stdin != nil {
			_ = stdin.Close()
		}
		if killFn != nil {
			killFn()
		}
		if waitFn != nil {
			_ = waitFn()
		}
	}()

	initResp, err := conn.call(execCtx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]any{"name": "fased", "version": platform.Version},
	})
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, errors.New("Antigravity ACP initialize failed")
	}
	if initResp.Error != nil {
		if isAntigravityAuthError(initResp.Error, "") {
			return Result{}, errAntigravityLogin
		}
		return Result{}, errors.New("Antigravity ACP initialize error: " + SanitizeDiagValue(initResp.Error.Message, 160))
	}

	acpMCPServers := []any{}
	if lease.HasTools() {
		acpMCPServers = append(acpMCPServers, map[string]any{
			"type": "http",
			"name": agents.CLIMCPServerName,
			"url":  lease.TurnURL(),
			"headers": []map[string]string{
				{"name": "Authorization", "value": "Bearer " + lease.Token()},
			},
		})
	}
	sessResp, err := conn.call(execCtx, "session/new", map[string]any{
		"cwd":        cwd,
		"mcpServers": acpMCPServers,
	})
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, errors.New("Antigravity ACP session creation failed")
	}
	if sessResp.Error != nil {
		if isAntigravityAuthError(sessResp.Error, "") {
			return Result{}, errAntigravityLogin
		}
		return Result{}, errors.New("Antigravity ACP session error: " + SanitizeDiagValue(sessResp.Error.Message, 160))
	}
	var sessRes acpSessionNewResult
	if json.Unmarshal(sessResp.Result, &sessRes) != nil || sessRes.SessionID == "" {
		return Result{}, errors.New("Antigravity ACP returned an invalid session")
	}

	// Only personal plans are covered by the CLI's useG1Credits control.
	// Reject API key, organizational and unknown sessions before selecting a model.
	if isolated && !includedGooglePlan(sessRes) {
		return Result{}, errWorker
	}

	sessionIDMu.Lock()
	activeSessionID = sessRes.SessionID
	sessionIDMu.Unlock()

	models, configModelSet := antigravityModelsFromSession(sessRes)
	if !slices.Contains(models, target.Model) {
		return Result{}, errors.New("refresh ACP models and select an available model")
	}
	method := "session/set_model"
	params := map[string]any{"sessionId": sessRes.SessionID, "modelId": target.Model}
	if configModelSet[target.Model] {
		method = "session/set_config_option"
		params = map[string]any{"sessionId": sessRes.SessionID, "configId": "model", "value": target.Model}
	}
	selected, e := conn.call(execCtx, method, params)
	if e != nil || selected.Error != nil || len(selected.Result) == 0 {
		return Result{}, errors.New("ACP model selection refused")
	}
	if r, ok := runner.(*isolatedRunner); ok && r.verify != nil {
		if err := r.verify(); err != nil {
			return Result{}, err
		}
	}

	sysPrompt, conversation := FormatCLIPrompt(prompt)
	if note := agents.CLIMCPSystemPromptNote(lease.HasTools()); note != "" {
		if sysPrompt != "" {
			sysPrompt += "\n\n" + note
		} else {
			sysPrompt = note
		}
	}
	combinedPrompt := conversation
	if sysPrompt != "" {
		combinedPrompt = "System instructions:\n" + sysPrompt + "\n\n" + conversation
	}

	conn.nextID++
	promptID := conn.nextID
	wantPromptID := fmt.Sprintf("%d", promptID)
	if err := conn.sendJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      promptID,
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": sessRes.SessionID,
			"prompt": []map[string]any{
				{"type": "text", "text": combinedPrompt},
			},
		},
	}); err != nil {
		return Result{}, errors.New("failed to send prompt to Antigravity ACP")
	}

	var fullText strings.Builder
	var turnResult Result
	for {
		if execCtx.Err() != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			return Result{}, execCtx.Err()
		}
		env, readErr := conn.readEnvelope()
		if readErr != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			break
		}
		if env.Method != "" && len(env.ID) > 0 {
			if isolated {
				return Result{}, errWorker
			}
			_ = conn.handleServerRequest(env)
			continue
		}
		if env.Method == "session/update" {
			var notif struct {
				SessionID string `json:"sessionId"`
				Update    struct {
					SessionUpdate string `json:"sessionUpdate"`
					Used          int64  `json:"used"`
					Content       *struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content,omitempty"`
				} `json:"update"`
			}
			if json.Unmarshal(env.Params, &notif) == nil && (notif.SessionID == "" || notif.SessionID == sessRes.SessionID) {
				if isolated && strings.HasPrefix(notif.Update.SessionUpdate, "tool_call") {
					return Result{}, errWorker
				}
				if notif.Update.SessionUpdate == "agent_message_chunk" && notif.Update.Content != nil && notif.Update.Content.Type == "text" && notif.Update.Content.Text != "" {
					if fullText.Len() < 1024*1024 {
						fullText.WriteString(notif.Update.Content.Text)
					}
					if cb.OnTextDelta != nil {
						cb.OnTextDelta(notif.Update.Content.Text)
					}
				}
				if notif.Update.SessionUpdate == "usage_update" && notif.Update.Used > turnResult.InputTokens {
					turnResult.InputTokens = notif.Update.Used
				}
			}
			continue
		}
		if len(env.ID) > 0 && strings.TrimSpace(string(env.ID)) == wantPromptID {
			if env.Error != nil {
				stderrMsg := ""
				select {
				case stderrMsg = <-errCh:
				default:
				}
				if isAntigravityAuthError(env.Error, stderrMsg) {
					return Result{}, errAntigravityLogin
				}
				return Result{}, errors.New("Antigravity ACP error: " + SanitizeDiagValue(env.Error.Message, 160))
			}
			var res acpPromptResult
			parsed := json.Unmarshal(env.Result, &res) == nil
			if isolated && (!parsed || res.StopReason != "end_turn" || res.Usage == nil || res.Usage.InputTokens <= 0 || res.Usage.OutputTokens <= 0) {
				return Result{}, errWorker
			}
			if parsed && res.Usage != nil {
				if res.Usage.InputTokens > 0 {
					turnResult.InputTokens = res.Usage.InputTokens
				}
				if res.Usage.OutputTokens > 0 {
					turnResult.OutputTokens = res.Usage.OutputTokens
				}
				if res.Usage.CachedReadTokens > 0 {
					turnResult.CachedTokens = res.Usage.CachedReadTokens
				}
			}
			break
		}
	}

	if isolated && turnResult.OutputTokens == 0 {
		return Result{}, errWorker
	}
	turnResult.Text = strings.TrimSpace(fullText.String())
	if turnResult.Text == "" {
		stderrMsg := ""
		select {
		case stderrMsg = <-errCh:
		case <-time.After(100 * time.Millisecond):
		}
		if stderrMsg != "" {
			return Result{}, errors.New("Antigravity ACP failed: " + stderrMsg)
		}
		return Result{}, errors.New("Antigravity ACP returned an empty reply")
	}
	turnResult.FinishReason = "stop"
	return turnResult, nil
}

func includedGooglePlan(r acpSessionNewResult) bool {
	if r.Meta == nil || r.Meta.Antigravity == nil || r.Meta.Antigravity.Tier == nil {
		return false
	}
	id := r.Meta.Antigravity.Tier.ID
	return id == "g1-pro-tier" || id == "g1-ultra-tier"
}
