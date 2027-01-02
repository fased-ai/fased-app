package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type mockHooks struct {
	mu           sync.Mutex
	state        automation.ControlState
	alerts       []automation.Notification
	approvals    []agents.PendingApprovalBrief
	secretID     string
	resolvedLog  []string
	stateActions []string
}

func (m *mockHooks) StatusSummary(_ context.Context) (StatusSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return StatusSnapshot{
		InstanceID:       "inst-test",
		AutomationState:  m.state,
		EnabledTriggers:  3,
		UnreadAlerts:     len(m.alerts),
		PendingApprovals: len(m.approvals),
		FinancialLive:    false,
	}, nil
}

func (m *mockHooks) ListRecentAlerts(_ context.Context, limit int) ([]automation.Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit > 0 && limit < len(m.alerts) {
		return m.alerts[:limit], nil
	}
	return m.alerts, nil
}

func (m *mockHooks) ListPendingApprovals(_ context.Context) ([]agents.PendingApprovalBrief, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]agents.PendingApprovalBrief, len(m.approvals))
	copy(out, m.approvals)
	return out, nil
}

func (m *mockHooks) ResolveApproval(_ context.Context, id, decision, note string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.KillSwitchActive && decision == "approve" {
		return "", errors.New("kill switch is active; approvals locked")
	}
	if id == m.secretID {
		return "", errors.New("request_secret approvals are disabled over Telegram")
	}
	m.resolvedLog = append(m.resolvedLog, id+":"+decision+":"+note)
	return decision + "d " + id, nil
}

func (m *mockHooks) SetAutomationState(_ context.Context, action, reason, actor string) (automation.ControlState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stateActions = append(m.stateActions, action+":"+actor)
	switch action {
	case "pause":
		m.state.Paused = true
	case "resume":
		if m.state.KillSwitchActive {
			return automation.ControlState{}, errors.New("kill switch active; unkill first")
		}
		m.state.Paused = false
	case "kill":
		m.state.KillSwitchActive = true
		m.state.Paused = true
		m.state.KillSwitchReason = reason
	case "unkill":
		m.state.KillSwitchActive = false
		m.state.Paused = false
		m.state.KillSwitchReason = ""
	}
	return m.state, nil
}

// A nil embedded interface panics if a preview touches any controller method.
type previewTrap struct {
	ControllerHooks
	BriefHooks
	TradeControlHooks
	TaskHooks
}

func TestAuthorizationCommandsOffsetAndRedaction(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 24, 13, 0, 0, 0, time.UTC)

	autoSvc, err := automation.NewService(automation.Config{
		DataDir: dir,
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("automation NewService: %v", err)
	}
	defer autoSvc.Close()

	hooks := &mockHooks{
		alerts: []automation.Notification{
			{ID: "n1", Severity: "warn", Title: "Brent shock", Urgency: 0.9, Untrusted: true},
		},
		approvals: []agents.PendingApprovalBrief{
			{ID: "ap-draft-1", ToolName: "draft_swap", Title: "Draft swap preview"},
			{ID: "ap-secret-1", ToolName: "request_secret", Title: "Enter secret"},
		},
		secretID: "ap-secret-1",
	}

	var (
		mu          sync.Mutex
		sentTexts   []string
		pollCount   int
		fakeOffsets []int64
	)
	botToken := "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef123"

	svc, err := NewService(Config{
		Secrets: autoSvc,
		Hooks:   hooks,
		Now:     func() time.Time { return now },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			if strings.HasSuffix(r.URL.Path, "/getUpdates") {
				var reqBody struct {
					Offset int64 `json:"offset"`
				}
				_ = json.Unmarshal(raw, &reqBody)
				mu.Lock()
				fakeOffsets = append(fakeOffsets, reqBody.Offset)
				pollCount++
				p := pollCount
				mu.Unlock()
				if p == 1 {
					payload := `{"ok":true,"result":[
						{"update_id":10,"message":{"message_id":1,"chat":{"id":999999},"from":{"id":999999},"text":"/status"}},
						{"update_id":11,"message":{"message_id":2,"chat":{"id":777001},"from":{"id":888888},"text":"/status"}},
						{"update_id":12,"message":{"message_id":3,"chat":{"id":777001},"from":{"id":777001},"text":"/status@fased_bot"}}
					]}`
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}, nil
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":[]}`)), Header: make(http.Header)}, nil
			}
			if strings.HasSuffix(r.URL.Path, "/sendMessage") {
				var msgBody struct {
					ChatID int64  `json:"chat_id"`
					Text   string `json:"text"`
				}
				_ = json.Unmarshal(raw, &msgBody)
				mu.Lock()
				sentTexts = append(sentTexts, msgBody.Text)
				mu.Unlock()
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":99}}`)), Header: make(http.Header)}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
		}),
	})
	if err != nil {
		t.Fatalf("telegram NewService: %v", err)
	}

	// Fail closed when enabling with empty allowlist.
	if _, err := svc.SaveConfig(t.Context(), ConfigInput{
		Enabled:        true,
		BotToken:       botToken,
		AllowedChatIDs: nil,
		MinUrgency:     0.7,
	}); err == nil {
		t.Fatal("expected error enabling telegram without allowedChatIds")
	}

	view, err := svc.SaveConfig(t.Context(), ConfigInput{
		Enabled:            true,
		BotToken:           botToken,
		AllowedChatIDs:     []int64{777001},
		MinUrgency:         0.70,
		NotifyOnApproval:   true,
		NotifyOnKillSwitch: true,
	})
	if err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if !view.HasBotToken || strings.Contains(view.BotTokenMasked, botToken[:12]) {
		t.Fatalf("unexpected bot token masking: %+v", view)
	}

	// PollOnce processes update 10 (unauthorized), 11 (spoofed fromID), 12 (authorized).
	if err := svc.PollOnce(t.Context()); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	mu.Lock()
	if len(sentTexts) != 1 || !strings.Contains(sentTexts[0], "Fased Status") {
		t.Fatalf("expected only authorized update_id=12 reply, got %+v", sentTexts)
	}
	mu.Unlock()

	// Reopening service preserves monotonic offset >= 13 so updates are never replayed.
	svcReopened, err := NewService(Config{
		Secrets: autoSvc,
		Hooks:   hooks,
		Now:     func() time.Time { return now },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			if strings.HasSuffix(r.URL.Path, "/getUpdates") {
				var reqBody struct {
					Offset int64 `json:"offset"`
				}
				_ = json.Unmarshal(raw, &reqBody)
				mu.Lock()
				fakeOffsets = append(fakeOffsets, reqBody.Offset)
				mu.Unlock()
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":[]}`)), Header: make(http.Header)}, nil
		}),
	})
	if err != nil {
		t.Fatalf("reopen telegram NewService: %v", err)
	}
	if err := svcReopened.PollOnce(t.Context()); err != nil {
		t.Fatalf("PollOnce #2: %v", err)
	}
	mu.Lock()
	lastOffset := fakeOffsets[len(fakeOffsets)-1]
	mu.Unlock()
	if lastOffset != 13 {
		t.Fatalf("expected persisted monotonic offset 13, got %d", lastOffset)
	}

	// The preview must not even read through a controller hook.
	before, err := svc.GetConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	svc.SetHooks(&previewTrap{})
	for _, text := range []string{"/status", "/approve ap-draft-1", "/kill drawdown", "/close SOL paper", "/task_resume id", "/alerts", "/positions"} {
		reply, err := svc.SimulateCommand(t.Context(), 777001, text)
		if err != nil || !reply.Authorized || len(reply.Buttons) != 0 || !strings.Contains(reply.Text, "Preview") {
			t.Errorf("unsafe preview %s: %v %v", text, reply, err)
		}
	}
	after, err := svc.GetConfig(t.Context())
	if err != nil || len(after.RecentDeliveries) != len(before.RecentDeliveries) {
		t.Fatal("preview recorded an operational receipt")
	}
	if reply := ExecuteCommand(t.Context(), hooks, []int64{777001}, 777001, 0, "/kill", ""); reply.Authorized {
		t.Fatal("missing sender accepted")
	}
	svc.SetHooks(hooks)

	route := func(text string) CommandReply {
		return ExecuteCommand(t.Context(), hooks, []int64{777001}, 777001, 777001, text, "")
	}
	// Test bare /alerts (zero-arg), bounded /alerts N, and status inline callback routing.
	if bareAlerts := route("/alerts"); !bareAlerts.Authorized || !strings.Contains(bareAlerts.Text, "Recent Alerts") {
		t.Fatalf("bare /alerts regression failed: %+v", bareAlerts)
	}
	if twoAlerts := route("/alerts 2"); !twoAlerts.Authorized || !strings.Contains(twoAlerts.Text, "Recent Alerts") {
		t.Fatalf("/alerts 2 regression failed: %+v", twoAlerts)
	}
	if cbCmd, cbArgs := ParseCallbackData("status"); cbCmd != "status" || cbArgs != "" {
		t.Fatalf("ParseCallbackData(status) = (%q, %q), want (\"status\", \"\")", cbCmd, cbArgs)
	}

	// Test request_secret refusal and valid draft approval through the fixture controller.
	secReply := route("/approve ap-secret-1")
	if !strings.Contains(secReply.Text, "disabled over Telegram") {
		t.Fatalf("expected request_secret refusal, got %+v", secReply)
	}

	okReply := route("/approve ap-draft-1 looks solid")
	if !strings.Contains(okReply.Text, "approved ap-draft-1") {
		t.Fatalf("expected draft approval success, got %+v", okReply)
	}

	// Kill switch blocks /approve and /resume, and /unkill requires exact CONFIRM token.
	killReply := route("/kill drawdown")
	if !strings.Contains(killReply.Text, "KILL SWITCH ACTIVE") {
		t.Fatalf("expected kill activation, got %+v", killReply)
	}
	blockedApprove := route("/approve ap-draft-1")
	if !strings.Contains(blockedApprove.Text, "failed:") {
		t.Fatalf("expected approve blocked under kill switch, got %+v", blockedApprove)
	}
	badUnkill := route("/unkill")
	if !strings.Contains(badUnkill.Text, "CONFIRM") {
		t.Fatalf("expected /unkill CONFIRM guard, got %+v", badUnkill)
	}
	goodUnkill := route("/unkill CONFIRM")
	if !strings.Contains(goodUnkill.Text, "Kill switch cleared") {
		t.Fatalf("expected /unkill CONFIRM success, got %+v", goodUnkill)
	}

	// Verify MinUrgency filtering suppresses low-urgency noise but passes high-urgency alerts.
	lowStatus := svc.SendNotification(t.Context(), automation.Notification{
		Kind:     automation.KindPrice,
		Severity: automation.SeverityInfo,
		Title:    "Routine tick",
		Urgency:  0.40,
	})
	if lowStatus != "below-urgency-threshold" {
		t.Fatalf("expected below-urgency-threshold, got %q", lowStatus)
	}
	highStatus := svc.SendNotification(t.Context(), automation.Notification{
		Kind:      automation.KindNews,
		Severity:  automation.SeverityCritical,
		Title:     "Urgent macro shock",
		Body:      "Major event",
		Urgency:   0.92,
		Untrusted: true,
	})
	if highStatus != "sent" {
		t.Fatalf("expected sent for urgent notification, got %q", highStatus)
	}

	// Verify redactToken scrubs token from HTTP client errors cleanly.
	errSvc, err := NewService(Config{
		Secrets: autoSvc,
		Now:     func() time.Time { return now },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("Post \"" + r.URL.String() + "\": connection reset")
		}),
	})
	if err != nil {
		t.Fatalf("errSvc: %v", err)
	}
	_, sendErr := errSvc.SendTest(t.Context())
	if sendErr == nil || strings.Contains(sendErr.Error(), botToken) || !strings.Contains(sendErr.Error(), "[REDACTED]") {
		t.Fatalf("expected bot token redacted from error, got %v", sendErr)
	}
}

type unavailableOffset struct{ automation.SecretStore }

func (s unavailableOffset) SetSealedValue(ctx context.Context, key, value string) error {
	if key == telegramOffsetKey {
		return errors.New("offset write failed")
	}
	return s.SecretStore.SetSealedValue(ctx, key, value)
}

func TestTelegramSaveConfigValidationPreservesTokenAndPollDoesNotRevertConfig(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 24, 14, 0, 0, 0, time.UTC)
	botToken := "987654321:XYZ_valid_secret_token_987654321"

	autoSvc, err := automation.NewService(automation.Config{
		DataDir: dir,
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("automation NewService: %v", err)
	}
	defer func() { _ = autoSvc.Close() }()

	pollStarted := make(chan struct{})
	releasePoll := make(chan struct{})
	hooks := &taskMockHooks{}
	var once sync.Once
	cfg := Config{
		Secrets: autoSvc,
		Hooks:   hooks,
		Now:     func() time.Time { return now },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/getUpdates") {
				once.Do(func() { close(pollStarted) })
				<-releasePoll
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":[{"update_id":8,"message":{"chat":{"id":777001},"from":{"id":777001},"text":"/task_resume tsk-1 ready"}}]}`)), Header: make(http.Header)}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
		}),
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.SaveConfig(t.Context(), ConfigInput{
		Enabled:        true,
		BotToken:       botToken,
		AllowedChatIDs: []int64{777001},
		MinUrgency:     0.7,
	}); err != nil {
		t.Fatalf("SaveConfig initial: %v", err)
	}

	// Failing SaveConfig (Enabled=true without chat IDs + ClearToken=true) must NOT wipe existing token.
	if _, err := svc.SaveConfig(t.Context(), ConfigInput{
		Enabled:        true,
		ClearToken:     true,
		AllowedChatIDs: nil,
		MinUrgency:     0.7,
	}); err == nil {
		t.Fatal("expected SaveConfig error when enabling with empty AllowedChatIDs")
	}
	cfgAfterErr, err := svc.GetConfig(t.Context())
	if err != nil || !cfgAfterErr.HasBotToken {
		t.Fatalf("expected existing bot token to remain intact after validation error, got %+v err=%v", cfgAfterErr, err)
	}

	// Concurrent SaveConfig disabling bot during PollOnce must NOT be reverted when PollOnce finishes.
	pollDone := make(chan error, 1)
	go func() {
		pollDone <- svc.PollOnce(t.Context())
	}()
	<-pollStarted
	if _, err := svc.SaveConfig(t.Context(), ConfigInput{
		Enabled:        false,
		AllowedChatIDs: []int64{555002},
		MinUrgency:     0.8,
	}); err != nil {
		t.Fatalf("concurrent SaveConfig disable: %v", err)
	}
	close(releasePoll)
	if err := <-pollDone; err != nil {
		t.Fatalf("PollOnce returned unexpected error: %v", err)
	}
	if hooks.lastAction != "" {
		t.Fatalf("revoked chat dispatched task command %q", hooks.lastAction)
	}
	if offset, err := svc.loadOffset(t.Context()); err != nil || offset != 9 {
		t.Fatalf("revoked update could replay, next offset %d", offset)
	}
	finalCfg, err := svc.GetConfig(t.Context())
	if err != nil || finalCfg.Enabled || len(finalCfg.AllowedChatIDs) != 1 || finalCfg.AllowedChatIDs[0] != 555002 {
		t.Fatalf("PollOnce overwrote concurrent SaveConfig: %+v err=%v", finalCfg, err)
	}
	// Restart and re-authorize the same chat. A duplicate response containing
	// the already rejected update must not revive the old command.
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err := reopened.SaveConfig(t.Context(), ConfigInput{Enabled: true, AllowedChatIDs: []int64{777001}}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if hooks.lastAction != "" {
		t.Errorf("old update replayed after reauthorization: %q", hooks.lastAction)
	}

	hooks.lastAction = ""
	cfg.Secrets = unavailableOffset{autoSvc}
	cfg.HTTPTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":[{"update_id":9,"message":{"chat":{"id":777001},"from":{"id":777001},"text":"/task_resume tsk-1 ready"}}]}`)), Header: make(http.Header)}, nil
	})
	blocked, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer blocked.Close()
	if err := blocked.PollOnce(t.Context()); err == nil || hooks.lastAction != "" {
		t.Fatalf("offset failure dispatched %q, err=%v", hooks.lastAction, err)
	}

}

type briefMockHooks struct {
	mockHooks
}

func (b *briefMockHooks) BriefSummary(_ context.Context) (string, error) {
	return "Fased Brief (ACTIVE)\nDesk (paper): Equity $100000.00", nil
}

func (b *briefMockHooks) PositionsSummary(_ context.Context) (string, error) {
	return "Open Desk Positions (1):\n- BUY BTC 0.0500 @ 94000.0000", nil
}

func TestBriefAndPositionsCommands(t *testing.T) {
	h := &briefMockHooks{}
	allowed := []int64{777001}

	brief := ExecuteCommand(t.Context(), h, allowed, 777001, 777001, "/brief", "")
	if !brief.Authorized || brief.Command != "brief" || !strings.Contains(brief.Text, "Fased Brief") {
		t.Fatalf("unexpected /brief reply: %+v", brief)
	}
	pos := ExecuteCommand(t.Context(), h, allowed, 777001, 777001, "/positions", "")
	if !pos.Authorized || pos.Command != "positions" || !strings.Contains(pos.Text, "BUY BTC") {
		t.Fatalf("unexpected /positions reply: %+v", pos)
	}
	// Unauthorized chat still rejected.
	unauth := ExecuteCommand(t.Context(), h, allowed, 999999, 999999, "/brief", "")
	if unauth.Authorized {
		t.Fatalf("expected unauthorized rejection on /brief: %+v", unauth)
	}
	// Missing BriefHooks falls back cleanly.
	fallback := ExecuteCommand(t.Context(), &mockHooks{}, allowed, 777001, 777001, "/positions", "")
	if !fallback.Authorized || fallback.Text != "No open desk positions." {
		t.Fatalf("unexpected fallback /positions reply: %+v", fallback)
	}
}

type taskMockHooks struct {
	mockHooks
	lastAction string
	lastTaskID string
	lastReason string
	lastTplID  string
}

func (m *taskMockHooks) ListTasksSummary(_ context.Context) (string, error) {
	return "Tasks (2):\n- [active] tsk-1 WEN EV Auto (mining/hybrid)", nil
}

func (m *taskMockHooks) ControlTask(_ context.Context, action, taskID, reason, _ string) (string, error) {
	m.lastAction = action
	m.lastTaskID = taskID
	m.lastReason = reason
	return "Task " + taskID + " " + action + "d.", nil
}

func (m *taskMockHooks) TaskLogsSummary(_ context.Context, taskID string) (string, error) {
	return "Logs for " + taskID + ":\n- run completed", nil
}

func (m *taskMockHooks) CreateDraftTaskFromTemplate(_ context.Context, tplID, _ string) (string, error) {
	m.lastTplID = tplID
	return "Drafted task tsk-draft from " + tplID, nil
}

func TestTelegramUniversalTaskCommands(t *testing.T) {
	h := &taskMockHooks{}
	allowed := []int64{777001}

	list := ExecuteCommand(t.Context(), h, allowed, 777001, 777001, "/tasks", "")
	if !list.Authorized || !strings.Contains(list.Text, "WEN EV Auto") {
		t.Fatalf("unexpected /tasks reply: %+v", list)
	}
	pause := ExecuteCommand(t.Context(), h, allowed, 777001, 777001, "/task_pause tsk-1 volatility spike", "")
	if !pause.Authorized || h.lastAction != "pause" || h.lastTaskID != "tsk-1" || h.lastReason != "volatility spike" {
		t.Fatalf("unexpected /task_pause result: %+v action=%s reason=%q", pause, h.lastAction, h.lastReason)
	}
	resume := ExecuteCommand(t.Context(), h, allowed, 777001, 777001, "/task_resume tsk-1 ready", "")
	if !resume.Authorized || h.lastAction != "activate" || h.lastTaskID != "tsk-1" {
		t.Fatalf("unexpected /task_resume result: %+v action=%s", resume, h.lastAction)
	}
	logs := ExecuteCommand(t.Context(), h, allowed, 777001, 777001, "/task_logs tsk-1", "")
	if !logs.Authorized || !strings.Contains(logs.Text, "run completed") {
		t.Fatalf("unexpected /task_logs reply: %+v", logs)
	}
	newDraft := ExecuteCommand(t.Context(), h, allowed, 777001, 777001, "/task_new tpl-mine-ev-auto", "")
	if !newDraft.Authorized || h.lastTplID != "tpl-mine-ev-auto" || !strings.Contains(newDraft.Text, "Drafted task") {
		t.Fatalf("unexpected /task_new reply: %+v tpl=%s", newDraft, h.lastTplID)
	}
	unauth := ExecuteCommand(t.Context(), h, allowed, 999999, 999999, "/tasks", "")
	if unauth.Authorized {
		t.Fatalf("expected unauthorized rejection for /tasks: %+v", unauth)
	}
}

func TestTelegramRunPollingLoopIdleDoesNotReportActiveUntilEnabled(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_760_000_000, 0)
	autoSvc, err := automation.NewService(automation.Config{
		DataDir:     dir,
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("automation.NewService: %v", err)
	}
	defer func() { _ = autoSvc.Close() }()

	var pollCalls int
	var mu sync.Mutex
	polledCh := make(chan struct{}, 1)
	svc, err := NewService(Config{
		Secrets: autoSvc,
		Now:     func() time.Time { return now },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			pollCalls++
			mu.Unlock()
			select {
			case polledCh <- struct{}{}:
			default:
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":[]}`)), Header: make(http.Header)}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	loopCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.RunPollingLoop(loopCtx)
	}()

	time.Sleep(40 * time.Millisecond)
	cfg, err := svc.GetConfig(context.Background())
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	if cfg.PollingActive {
		t.Fatal("expected PollingActive=false while Telegram is disabled")
	}
	mu.Lock()
	if pollCalls != 0 {
		t.Fatalf("expected 0 HTTP polls while disabled, got %d", pollCalls)
	}
	mu.Unlock()

	if _, err := svc.SaveConfig(context.Background(), ConfigInput{
		Enabled:        true,
		AllowedChatIDs: []int64{777001},
		BotToken:       "1234567890:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefgh",
	}); err != nil {
		t.Fatalf("SaveConfig enable: %v", err)
	}
	select {
	case <-polledCh:
	case <-time.After(2 * time.Second):
		t.Fatal("RunPollingLoop did not wake promptly after enabling config")
	}
	cfgAfter, err := svc.GetConfig(context.Background())
	if err != nil || !cfgAfter.PollingActive {
		t.Fatalf("expected PollingActive=true after enabling, got %+v err=%v", cfgAfter, err)
	}
	cancel()
	<-done
}

func TestRecipientRevokedDuringSend(t *testing.T) {
	for _, kind := range []string{"notification", "test"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			db, err := automation.NewService(automation.Config{DataDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var svc *Service
			calls := 0
			svc, err = NewService(Config{Secrets: db, Hooks: &taskMockHooks{}, HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					_, err := svc.SaveConfig(ctx, ConfigInput{Enabled: true, AllowedChatIDs: []int64{101}})
					if err != nil {
						return nil, err
					}
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.SaveConfig(ctx, ConfigInput{Enabled: true, BotToken: "987654321:XYZ_valid_secret_token_987654321", AllowedChatIDs: []int64{101, 202}}); err != nil {
				t.Fatal(err)
			}
			if kind == "test" {
				if _, err := svc.SendTest(ctx); err == nil {
					t.Error("reported complete test delivery")
				}
			} else if status := svc.SendNotification(ctx, automation.Notification{Urgency: 1}); status != "configuration-changed" {
				t.Error("reported complete notification delivery")
			}
			if got := svc.listReceipts(); calls != 1 || len(got) != 1 || got[0].ChatID != 101 || got[0].Status != "sent" {
				t.Fatalf("calls=%d receipts=%v", calls, got)
			}
			if _, err := svc.SendTest(ctx); err != nil || calls != 2 {
				t.Fatalf("fresh send: %d %v", calls, err)
			}
		})
	}
}
