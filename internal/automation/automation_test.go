package automation

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func sampleRisingCandles(count int, startPrice float64) []marketdata.Candle {
	out := make([]marketdata.Candle, count)
	baseTs := int64(1795400000)
	for i := 0; i < count; i++ {
		open := startPrice + float64(i)*10
		closePrice := open + 8
		vol := 100.0 + float64(i%5)*10
		if i == count-1 {
			vol = 600.0 // spike on final bar
		}
		out[i] = marketdata.Candle{
			Time:   baseTs + int64(i)*3600,
			Open:   open,
			High:   closePrice + 4,
			Low:    open - 3,
			Close:  closePrice,
			Volume: vol,
		}
	}
	return out
}

func TestIndicatorsAndCompareMetric(t *testing.T) {
	candles := sampleRisingCandles(30, 100)

	rsiCurr, rsiPrev, ok := ComputeRSI14(candles)
	if !ok || rsiCurr <= 70 || rsiPrev <= 70 {
		t.Fatalf("expected high RSI on strictly rising candles, got curr=%.2f prev=%.2f ok=%v", rsiCurr, rsiPrev, ok)
	}

	emaCurr, emaPrev, ok := ComputeEMACross(candles, 9, 21)
	if !ok || emaCurr <= 0 || emaCurr <= emaPrev {
		t.Fatalf("expected widening positive EMA spread, got curr=%.4f prev=%.4f ok=%v", emaCurr, emaPrev, ok)
	}

	vwapCurr, vwapPrev, ok := ComputeVWAPDelta(candles)
	if !ok || vwapCurr <= 0 || vwapPrev <= 0 {
		t.Fatalf("expected positive close-VWAP delta on rising series, got curr=%.4f prev=%.4f ok=%v", vwapCurr, vwapPrev, ok)
	}

	spikeCurr, spikePrev, ok := ComputeVolumeSpike(candles, 20)
	if !ok || spikeCurr < 4.0 || spikePrev >= spikeCurr {
		t.Fatalf("expected >4x volume spike on final bar, got curr=%.2f prev=%.2f ok=%v", spikeCurr, spikePrev, ok)
	}

	cvdCurr, _, ok := ComputeCVDDelta(candles, 10)
	if !ok || cvdCurr <= 0 {
		t.Fatalf("expected positive CVD delta, got curr=%.2f ok=%v", cvdCurr, ok)
	}

	if !CompareMetric(CompCrossAbove, 1.5, -0.5, 0) {
		t.Fatal("expected cross_above match")
	}
	if CompareMetric(CompCrossAbove, 1.5, 0.5, 0) {
		t.Fatal("did not expect cross_above when previous already above threshold")
	}
	if !CompareMetric(CompPctChangeGTE, 110, 100, 10) {
		t.Fatal("expected pct_change_gte 10% match")
	}
}

func TestServiceTriggersControlsCooldownDedupAndWebhook(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 24, 12, 15, 0, 0, time.UTC)

	var (
		mu             sync.Mutex
		webhookHeaders http.Header
		webhookBody    []byte
		agentPrompts   []string
	)

	candles := sampleRisingCandles(30, 68000)
	events := []worldintel.IntelEvent{
		{
			ID:         "ev-hormuz-1",
			SourceName: "GDELT Macro",
			Category:   worldintel.CategoryEnergy,
			Region:     worldintel.RegionMENA,
			Title:      "Urgent Strait of Hormuz oil tanker disruption",
			Urgency:    0.92,
			Sentiment:  "bearish",
			Tickers:    []string{"OIL", "BTC"},
			URL:        "https://example.org/oil",
			Untrusted:  true,
		},
	}
	preds := worldintel.PredictionList{
		Markets: []worldintel.PredictionMarket{{ID: "fed", Venue: worldintel.VenuePolymarket, Question: "Fed 25bps cut", YesProb: 0.62, Change24h: 0.14, Tickers: []string{"DXY"}}},
	}

	svc, err := NewService(Config{
		DataDir: dir,
		Now:     func() time.Time { return now },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			webhookHeaders = r.Header.Clone()
			webhookBody = raw
			mu.Unlock()
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Header:     make(http.Header),
			}, nil
		}),
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return candles, nil
		},
		IntelEvents: func(_ context.Context, _ worldintel.EventFilter) ([]worldintel.IntelEvent, error) {
			return events, nil
		},
		IntelPredictions: func(_ context.Context, _ worldintel.PredictionFilter) (worldintel.PredictionList, error) {
			return preds, nil
		},
		Scorer: func(_ context.Context, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
			return decision.EvaluateFallback(req, now)
		},
		OnAgentPrompt: func(_ context.Context, tr Trigger, prompt string, untrusted bool) {
			mu.Lock()
			agentPrompts = append(agentPrompts, tr.ID+":"+prompt)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Configure HTTPS webhook with signing secret and verify masking.
	whSecret := "super-webhook-hmac-secret-9876"
	wh, err := svc.SaveWebhookConfig(t.Context(), WebhookInput{
		Enabled:  true,
		Endpoint: "https://hooks.example.invalid/fased",
		Secret:   whSecret,
	})
	if err != nil {
		t.Fatalf("SaveWebhookConfig: %v", err)
	}
	if !wh.HasSecret || strings.Contains(wh.SecretMasked, whSecret) {
		t.Fatalf("unexpected webhook secret masking: %+v", wh)
	}
	testWH, err := svc.SendWebhookTest(t.Context())
	if err != nil || (testWH.LastStatus != "delivered" && testWH.LastStatus != "fixture-delivered") {
		t.Fatalf("SendWebhookTest failed: %+v err=%v", testWH, err)
	}

	// Reject non-https webhook URL.
	if _, err := svc.SaveWebhookConfig(t.Context(), WebhookInput{
		Enabled:  true,
		Endpoint: "http://127.0.0.1:8080/hook",
	}); err == nil {
		t.Fatal("expected http:// webhook rejection")
	}

	// Subscribe to SSE bus before firing.
	subCh, unsub := svc.Subscribe()
	defer unsub()

	// Create triggers of all 5 kinds.
	inputs := []TriggerInput{
		{
			ID:              "btc-price",
			Name:            "BTC Above 68k",
			Kind:            KindPrice,
			CooldownSeconds: 300,
			Condition:       TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", Comparator: CompAbove, Threshold: 68000},
			Action:          TriggerAction{Type: ActionNotify, SendWebhook: true, Severity: SeverityInfo},
		},
		{
			ID:              "btc-rsi",
			Name:            "BTC Overbought RSI",
			Kind:            KindIndicator,
			CooldownSeconds: 300,
			Condition:       TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", Indicator: IndRSI14, Comparator: CompAbove, Threshold: 70},
			Action:          TriggerAction{Type: ActionAITriage, Severity: SeverityWarn},
		},
		{
			ID:              "mena-energy",
			Name:            "MENA Energy Shock",
			Kind:            KindNews,
			CooldownSeconds: 300,
			Condition:       TriggerCondition{Category: worldintel.CategoryEnergy, Region: worldintel.RegionMENA, MinUrgency: 0.70},
			Action:          TriggerAction{Type: ActionAgentPrompt, PromptTemplate: "Assess crude oil contagion.", Severity: SeverityCritical},
		},
		{
			ID:              "pred-shift",
			Name:            "Fed Odds Shift",
			Kind:            KindPrediction,
			CooldownSeconds: 300,
			Condition:       TriggerCondition{MinSpreadPct: 8.0},
			Action:          TriggerAction{Type: ActionPaperAlert, Severity: SeverityWarn},
		},
		{
			ID:              "cron-desk",
			Name:            "Quarter Hour Brief",
			Kind:            KindCron,
			CooldownSeconds: 60,
			Condition:       TriggerCondition{CronExpr: "15 12 * * *"},
			Action:          TriggerAction{Type: ActionNotify, Severity: SeverityInfo},
		},
	}
	for _, in := range inputs {
		if _, err := svc.SaveTrigger(t.Context(), in); err != nil {
			t.Fatalf("SaveTrigger %s: %v", in.ID, err)
		}
	}

	sweep1, err := svc.EvaluateNow(t.Context())
	if err != nil {
		t.Fatalf("EvaluateNow: %v", err)
	}
	if sweep1.Evaluated != 5 || sweep1.Fired != 5 {
		t.Fatalf("expected 5 evaluated & 5 fired, got %+v", sweep1)
	}

	// Verify HMAC webhook signature was sent cleanly.
	mu.Lock()
	gotSig := webhookHeaders.Get("X-Fased-Signature-256")
	gotBody := append([]byte(nil), webhookBody...)
	gotPrompts := append([]string(nil), agentPrompts...)
	mu.Unlock()
	mac := hmac.New(sha256.New, []byte(whSecret))
	_, _ = mac.Write(gotBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != wantSig {
		t.Fatalf("webhook signature mismatch: got %q want %q", gotSig, wantSig)
	}
	if len(gotPrompts) != 2 { // ActionAgentPrompt + ActionPaperAlert
		t.Fatalf("expected 2 agent prompts, got %d", len(gotPrompts))
	}
	if !strings.Contains(gotPrompts[0], "untrusted=true") {
		t.Fatalf("expected untrusted tag in external news prompt, got %q", gotPrompts[0])
	}

	// Drain at least 1 notification SSE event from bus.
	select {
	case evt := <-subCh:
		if evt.Type == "" {
			t.Fatal("empty stream event type")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for automation stream event")
	}

	// Immediate re-sweep inside cooldown suppresses duplicates cleanly.
	sweep2, err := svc.EvaluateNow(t.Context())
	if err != nil {
		t.Fatalf("EvaluateNow #2: %v", err)
	}
	if sweep2.Fired != 0 {
		t.Fatalf("expected 0 fired during cooldown, got %+v", sweep2)
	}

	// Test Pause, Kill-Switch, Resume refusal while killed, and Unkill persistence.
	if _, err := svc.SetState(t.Context(), StateActionPause, "maintenance", "owner"); err != nil {
		t.Fatalf("pause: %v", err)
	}
	pausedSweep, err := svc.EvaluateNow(t.Context())
	if err != nil || pausedSweep.Skipped != "paused" {
		t.Fatalf("expected skipped=paused, got %+v err=%v", pausedSweep, err)
	}

	if _, err := svc.SetState(t.Context(), StateActionKill, "drawdown guard", "telegram:777"); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if _, err := svc.SetState(t.Context(), StateActionResume, "", "owner"); err == nil {
		t.Fatal("expected resume refusal while kill switch is active")
	}

	// Verify kill-switch state & notifications persist across reopen.
	_ = svc.Close()
	reopened, err := NewService(Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("reopen NewService: %v", err)
	}
	defer reopened.Close()

	stateAfterReopen, err := reopened.GetState(t.Context())
	if err != nil || !stateAfterReopen.KillSwitchActive || !stateAfterReopen.Paused {
		t.Fatalf("expected persisted kill-switch after reopen, got %+v err=%v", stateAfterReopen, err)
	}

	ntfs, err := reopened.ListNotifications(t.Context(), NotificationFilter{Limit: 20})
	if err != nil || ntfs.Total < 6 || ntfs.UnreadCount < 6 {
		t.Fatalf("expected >=6 notifications persisted (5 triggers + kill switch), got %+v err=%v", ntfs, err)
	}

	// Mark all read and verify unread becomes 0.
	if _, err := reopened.MarkNotificationsRead(t.Context(), "", true); err != nil {
		t.Fatalf("MarkNotificationsRead: %v", err)
	}
	ntfsAfterRead, _ := reopened.ListNotifications(t.Context(), NotificationFilter{UnreadOnly: true})
	if ntfsAfterRead.UnreadCount != 0 || len(ntfsAfterRead.Notifications) != 0 {
		t.Fatalf("expected 0 unread after mark all, got %+v", ntfsAfterRead)
	}

	// Unkill restores active state cleanly.
	unkilled, err := reopened.SetState(t.Context(), StateActionUnkill, "", "owner")
	if err != nil || unkilled.KillSwitchActive || unkilled.Paused {
		t.Fatalf("expected clean unkill state, got %+v err=%v", unkilled, err)
	}
}

func TestCVDRealBuySellAndUTCVWAPReset(t *testing.T) {
	t.Parallel()
	day1 := time.Date(2026, 11, 24, 22, 0, 0, 0, time.UTC).Unix()
	candles := make([]marketdata.Candle, 16)
	for i := 0; i < 16; i++ {
		ts := day1 + int64(i)*3600
		buyV, sellV := 10.0, 40.0 // net bearish flow despite green candle closes
		if i == 15 {
			buyV, sellV = 100.0, 20.0
		}
		candles[i] = marketdata.Candle{
			Time:       ts,
			Open:       100,
			High:       110,
			Low:        95,
			Close:      105, // always green vs open!
			Volume:     buyV + sellV,
			BuyVolume:  buyV,
			SellVolume: sellV,
		}
	}
	cvdCurr, cvdPrev, ok := ComputeCVDDelta(candles, 4)
	if !ok || cvdPrev >= 0 || cvdCurr <= cvdPrev {
		t.Fatalf("expected ComputeCVDDelta to use BuyVolume-SellVolume (negative prior, improving current), got curr=%.2f prev=%.2f ok=%v", cvdCurr, cvdPrev, ok)
	}

	// Huge day-1 outlier volume at elevated price must NOT poison UTC day-2 session VWAP.
	vwapCandles := []marketdata.Candle{
		{Time: time.Date(2026, 11, 24, 23, 0, 0, 0, time.UTC).Unix(), Open: 500, High: 505, Low: 495, Close: 500, Volume: 1_000_000},
		{Time: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC).Unix(), Open: 100, High: 102, Low: 98, Close: 100, Volume: 10},
		{Time: time.Date(2026, 11, 25, 1, 0, 0, 0, time.UTC).Unix(), Open: 100, High: 105, Low: 100, Close: 104, Volume: 20},
	}
	deltaCurr, _, ok := ComputeVWAPDelta(vwapCandles)
	if !ok || deltaCurr <= 0 {
		t.Fatalf("expected positive close-VWAP delta after UTC day reset, got %.4f ok=%v", deltaCurr, ok)
	}
}

func TestFasedScriptTriggerNotificationAndPermanentDedup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mu := sync.Mutex{}
	now := time.Date(2026, 11, 24, 14, 0, 0, 0, time.UTC)

	candles := sampleRisingCandles(40, 50000)
	publishedSec := time.Date(2026, 11, 24, 13, 55, 0, 0, time.UTC).Unix()
	newsEvents := []worldintel.IntelEvent{
		{
			ID:          "ev-perm-1",
			SourceName:  "GDELT",
			Category:    worldintel.CategoryEnergy,
			Region:      worldintel.RegionMENA,
			Title:       "Permanent dedup news test",
			Urgency:     0.9,
			Sentiment:   "bearish",
			PublishedAt: publishedSec,
			URL:         "https://example.org/perm",
			Untrusted:   true,
		},
	}

	svc, err := NewService(Config{
		DataDir: dir,
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return candles, nil
		},
		IntelEvents: func(_ context.Context, _ worldintel.EventFilter) ([]worldintel.IntelEvent, error) {
			return newsEvents, nil
		},
		ScriptReader: func(_ context.Context, scriptID string) (string, error) {
			return "strategy({ long: close > 0, stopLossPct: 2.0 });", nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:              "script-desk",
		Name:            "Always Long Script",
		Kind:            KindFasedScript,
		CooldownSeconds: 15,
		Condition:       TriggerCondition{ScriptID: "always-long", Venue: "hyperliquid", Symbol: "BTC", Interval: "1h"},
		Action:          TriggerAction{Type: ActionNotify, Severity: SeverityWarn},
	}); err != nil {
		t.Fatalf("SaveTrigger script-desk: %v", err)
	}

	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:              "news-perm",
		Name:            "News Perm",
		Kind:            KindNews,
		CooldownSeconds: 15,
		Condition:       TriggerCondition{Category: worldintel.CategoryEnergy, MinUrgency: 0.5},
		Action:          TriggerAction{Type: ActionNotify, Severity: SeverityInfo},
	}); err != nil {
		t.Fatalf("SaveTrigger news-perm: %v", err)
	}

	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:              "cron-min-dedup",
		Name:            "Cron 1m Dedup",
		Kind:            KindCron,
		CooldownSeconds: 10,
		Condition:       TriggerCondition{CronExpr: "* * * * *"},
		Action:          TriggerAction{Type: ActionNotify, Severity: SeverityInfo},
	}); err != nil {
		t.Fatalf("SaveTrigger cron-min-dedup: %v", err)
	}

	sweep1, err := svc.EvaluateNow(t.Context())
	if err != nil || sweep1.Fired != 3 {
		t.Fatalf("expected 3 fired on initial sweep, got %+v err=%v", sweep1, err)
	}
	var scriptRes *EvalResult
	for i := range sweep1.Results {
		if sweep1.Results[i].TriggerID == "script-desk" {
			scriptRes = &sweep1.Results[i]
			break
		}
	}
	if scriptRes == nil || scriptRes.Notification == nil || !scriptRes.Fired {
		t.Fatalf("expected FasedScript notification, got %+v", scriptRes)
	}

	// Advance 25s (< 60s minute bucket, > 2x 10s cron cooldown, > 15s script/news cooldown) -> cron STILL duplicates!
	mu.Lock()
	now = now.Add(25 * time.Second)
	mu.Unlock()
	sweep2, err := svc.EvaluateNow(t.Context())
	if err != nil || sweep2.Fired != 0 {
		t.Fatalf("expected 0 fired (permanent fingerprint dedup for fasedscript, news, same-minute cron), got %+v err=%v", sweep2, err)
	}

	// Advance 5 minutes (> 2x cooldown) -> same candle/news STILL suppressed!
	mu.Lock()
	now = now.Add(5 * time.Minute)
	mu.Unlock()
	evScript, err := svc.EvaluateTrigger(t.Context(), "script-desk", false, false)
	if err != nil || evScript.Fired || evScript.Suppressed != "duplicate" {
		t.Fatalf("expected script-desk permanent duplicate suppression on same candle, got %+v err=%v", evScript, err)
	}
	evNews, err := svc.EvaluateTrigger(t.Context(), "news-perm", false, false)
	if err != nil || evNews.Fired {
		t.Fatalf("expected news-perm not to re-fire same news article after cooldown*2, got %+v err=%v", evNews, err)
	}
}

func TestAutomationPersistsLastFiredAtBeforeAgentPromptCompletion(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 24, 14, 0, 0, 0, time.UTC)
	candles := sampleRisingCandles(25, 90000)

	var (
		mu          sync.Mutex
		promptCalls int
		svc         *Service
	)
	var err error
	svc, err = NewService(Config{
		DataDir: dir,
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return candles, nil
		},
		OnAgentPrompt: func(ctx context.Context, tr Trigger, _ string, _ bool) {
			mu.Lock()
			promptCalls++
			mu.Unlock()
			if ctx.Err() != nil {
				t.Fatalf("expected promptHook to receive non-cancelled detached context, got %v", ctx.Err())
			}
			// Verify runtime state was already durably updated in SQLite before promptHook returned.
			stored, err := svc.store.listTriggers(context.Background())
			if err != nil || len(stored) != 1 || stored[0].LastFiredAt == 0 || stored[0].FireCount != 1 {
				t.Fatalf("expected LastFiredAt & FireCount=1 persisted before promptHook, got %+v err=%v", stored, err)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Close()

	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:              "btc-agent-slow",
		Name:            "Slow Agent Prompt",
		Kind:            KindPrice,
		CooldownSeconds: 300,
		Condition:       TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", Comparator: CompAbove, Threshold: 100},
		Action:          TriggerAction{Type: ActionAgentPrompt, Severity: SeverityInfo},
	}); err != nil {
		t.Fatalf("SaveTrigger failed: %v", err)
	}

	// Simulate an EvaluateNow call with a short deadline that expires slightly after firing.
	sweepCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sw1, err := svc.EvaluateNow(sweepCtx)
	if err != nil || sw1.Fired != 1 {
		t.Fatalf("expected 1 trigger fired, got %+v err=%v", sw1, err)
	}
	// Trigger must not re-fire 15s later within cooldown.
	now = now.Add(15 * time.Second)
	sw2, err := svc.EvaluateNow(t.Context())
	if err != nil || sw2.Fired != 0 {
		t.Fatalf("expected 0 triggers on 15s follow-up sweep, got %+v err=%v", sw2, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if promptCalls != 1 {
		t.Fatalf("expected exactly 1 promptHook invocation, got %d", promptCalls)
	}
}

func TestKindDrawingBreachAndEvaluateScope(t *testing.T) {
	now := time.Date(2026, 11, 25, 20, 0, 0, 0, time.UTC)
	drawings := map[string]marketdata.ChartDrawing{
		"hline-1": {
			ID:     "hline-1",
			Venue:  marketdata.VenueHyperliquid,
			Symbol: "BTC",
			Kind:   marketdata.DrawingKindHLine,
			P1:     marketdata.DrawingPoint{Time: 1000, Price: 95000},
			Label:  "Resistance",
		},
		"trend-1": {
			ID:     "trend-1",
			Venue:  marketdata.VenueHyperliquid,
			Symbol: "BTC",
			Kind:   marketdata.DrawingKindTrendline,
			P1:     marketdata.DrawingPoint{Time: 1000, Price: 90000},
			P2:     &marketdata.DrawingPoint{Time: 2000, Price: 92000},
		},
	}
	candles := []marketdata.Candle{
		{Time: 2000, Open: 91000, High: 92500, Low: 90500, Close: 91800, Volume: 100},
		{Time: 3000, Open: 91800, High: 95600, Low: 91700, Close: 95500, Volume: 150},
	}

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
		MarketReader: func(_ context.Context, _ string, _ string, _ string, _ int) ([]marketdata.Candle, error) {
			return candles, nil
		},
		DrawingReader: func(_ context.Context, id string) (marketdata.ChartDrawing, bool, error) {
			d, ok := drawings[id]
			return d, ok, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// Reject pct_change_gte and missing drawingId.
	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:        "bad-pct",
		Name:      "Bad Pct",
		Kind:      KindDrawingBreach,
		Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", DrawingID: "hline-1", Comparator: CompPctChangeGTE},
		Action:    TriggerAction{Type: ActionNotify},
	}); err == nil {
		t.Fatal("expected drawing_breach pct_change_gte rejection")
	}
	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:        "missing-did",
		Name:      "Missing DID",
		Kind:      KindDrawingBreach,
		Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC"},
		Action:    TriggerAction{Type: ActionNotify},
	}); err == nil {
		t.Fatal("expected drawing_breach empty drawingId rejection")
	}

	// Save sloped trendline breach (at t=2000 level=92000 close=91800 <= 92000; at t=3000 level=94000 close=95500 > 94000).
	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:              "trend-breach",
		Name:            "Trendline Cross",
		Kind:            KindDrawingBreach,
		CooldownSeconds: 60,
		Condition:       TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", DrawingID: "trend-1", Comparator: CompCrossAbove},
		Action:          TriggerAction{Type: ActionNotify, Severity: SeverityWarn},
	}); err != nil {
		t.Fatalf("SaveTrigger trend-breach: %v", err)
	}
	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:              "cron-skip",
		Name:            "Cron Should Be Filtered",
		Kind:            KindCron,
		CooldownSeconds: 60,
		Condition:       TriggerCondition{CronExpr: "* * * * *"},
		Action:          TriggerAction{Type: ActionNotify},
	}); err != nil {
		t.Fatalf("SaveTrigger cron: %v", err)
	}

	if _, err := svc.EvaluateScope(t.Context(), 0); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if sw, err := svc.EvaluateScope(t.Context(), SweepIntel); err != nil || sw.Evaluated != 0 {
		t.Fatalf("intel scope leaked: %+v %v", sw, err)
	}
	targets, err := svc.ActiveFeedTargets(t.Context())
	if err != nil || len(targets) != 1 || targets[0] != [2]string{"hyperliquid", "BTC"} {
		t.Fatalf("feed targets %v %v", targets, err)
	}
	sw, err := svc.EvaluateScope(t.Context(), SweepMarket)
	if err != nil {
		t.Fatalf("EvaluateScope: %v", err)
	}
	if sw.Evaluated != 1 || sw.Fired != 1 {
		t.Fatalf("expected Evaluated=1 Fired=1 for KindDrawingBreach, got %+v", sw)
	}

	// Venue/symbol mismatch fails cleanly during test evaluation.
	drawings["hline-1"] = marketdata.ChartDrawing{
		ID:     "hline-1",
		Venue:  marketdata.VenueHyperliquid,
		Symbol: "ETH",
		Kind:   marketdata.DrawingKindHLine,
		P1:     marketdata.DrawingPoint{Time: 1000, Price: 3200},
	}
	if _, err := svc.SaveTrigger(t.Context(), TriggerInput{
		ID:        "mismatch-breach",
		Name:      "Mismatch",
		Kind:      KindDrawingBreach,
		Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", DrawingID: "hline-1", Comparator: CompAbove},
		Action:    TriggerAction{Type: ActionNotify},
	}); err != nil {
		t.Fatalf("SaveTrigger mismatch: %v", err)
	}
	if _, err := svc.EvaluateTrigger(t.Context(), "mismatch-breach", true, true); err == nil {
		t.Fatal("expected venue/symbol mismatch error from EvaluateTrigger")
	}
}

func TestNotificationPreferencesDedupeSourceAndClear(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: dir,
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	prefs, err := svc.GetNotificationPreferences(t.Context())
	if err != nil {
		t.Fatalf("GetNotificationPreferences: %v", err)
	}
	if !prefs.OSPushOnlyWhenHidden || prefs.Engines[SourceNews].Style != StyleTicker {
		t.Fatalf("unexpected defaults: %+v", prefs)
	}

	// Dedupe identical notifications by DedupeKey within window.
	n1, err := svc.RecordNotification(t.Context(), Notification{
		Source:      SourceMine,
		Category:    "fill",
		EventKey:    "fills",
		Kind:        "mining",
		Severity:    SeverityInfo,
		Tone:        "success",
		Title:       "Entered round #100",
		ActionRoute: "mine",
		DedupeKey:   "mine:round:100",
	})
	if err != nil {
		t.Fatalf("RecordNotification 1: %v", err)
	}
	n2, err := svc.RecordNotification(t.Context(), Notification{
		Source:      SourceMine,
		Category:    "fill",
		EventKey:    "fills",
		Kind:        "mining",
		Severity:    SeverityInfo,
		Tone:        "success",
		Title:       "Entered round #100 duplicate",
		ActionRoute: "mine",
		DedupeKey:   "mine:round:100",
	})
	if err != nil {
		t.Fatalf("RecordNotification 2: %v", err)
	}
	if n1.ID == "" || n1.ID != n2.ID {
		t.Fatalf("expected deduplication to return same notification ID %q, got %q", n1.ID, n2.ID)
	}

	// Event filter suppresses disabled mine.oracle event while preserving kill_switch.
	minePref := prefs.Engines[SourceMine]
	minePref.Events["oracle"] = false
	prefs.Engines[SourceMine] = minePref
	if _, err := svc.SaveNotificationPreferences(t.Context(), prefs); err != nil {
		t.Fatalf("SaveNotificationPreferences: %v", err)
	}
	suppressed, err := svc.RecordNotification(t.Context(), Notification{
		Source:   SourceMine,
		EventKey: "oracle",
		Kind:     "mining",
		Title:    "Suppressed oracle warning",
	})
	if err != nil {
		t.Fatalf("RecordNotification suppressed: %v", err)
	}
	if suppressed.ID != "" {
		t.Fatalf("expected disabled eventKey oracle to be filtered, got %+v", suppressed)
	}

	if _, err := svc.RecordNotification(t.Context(), Notification{
		Source:   SourceTrade,
		EventKey: "fills",
		Kind:     "trade",
		Title:    "Filled BTC perp",
	}); err != nil {
		t.Fatalf("RecordNotification trade: %v", err)
	}

	mineOnly, err := svc.ListNotifications(t.Context(), NotificationFilter{Source: SourceMine, Limit: 20})
	if err != nil {
		t.Fatalf("ListNotifications mine: %v", err)
	}
	if len(mineOnly.Notifications) != 1 || mineOnly.Notifications[0].Source != SourceMine {
		t.Fatalf("expected 1 mine notification, got %+v", mineOnly.Notifications)
	}

	deleted, err := svc.ClearNotifications(t.Context(), SourceMine)
	if err != nil || deleted != 1 {
		t.Fatalf("ClearNotifications(mine) = %d err=%v, want 1", deleted, err)
	}
	remaining, err := svc.ListNotifications(t.Context(), NotificationFilter{Limit: 20})
	if err != nil {
		t.Fatalf("ListNotifications remaining: %v", err)
	}
	if remaining.Total != 1 || remaining.Notifications[0].Source != SourceTrade {
		t.Fatalf("expected 1 trade notification remaining, got %+v", remaining)
	}
}

func TestStep6OutboundTrust(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	calls := 0
	s.SetNotifyHook(func(context.Context, Notification) string { calls++; return "delivered" })
	s.dispatchOutbound(t.Context(), Notification{Untrusted: true}, true, true, func() bool { return true })
	if calls != 0 {
		t.Error("untrusted feed sent to Telegram")
	}
}

func TestStep6RetryAfterRestart(t *testing.T) {
	ctx := t.Context()
	attempts, telegram := 0, 0
	cfg := Config{DataDir: t.TempDir(), HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		code := 200
		if attempts == 1 {
			code = 429
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	}), OnNotify: func(context.Context, Notification) string { telegram++; return "sent" }}
	grants := []string{"telegram", "webhook"}
	cfg.RunNoticeChannels = func(_ context.Context, id string) []string {
		if id != "run:1" {
			t.Fatalf("wrong run %q", id)
		}
		return grants
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveWebhookConfig(ctx, WebhookInput{Enabled: true, Endpoint: "https://hooks.example.invalid/fased"}); err != nil {
		t.Fatal(err)
	}
	n, err := s.RecordNotification(ctx, Notification{Source: SourceTasks, Kind: "task", Title: "Run failed", EventKey: "failures", DedupeKey: "task-run:run:1"})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if !strings.Contains(n.DeliveryStatus, "webhook-rate-limited") {
		t.Fatalf("missing retry state %s", n.DeliveryStatus)
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, b := s.GetNotificationPreferences(ctx)
	if b != nil {
		t.Fatal(b)
	}
	if _, err = s.SetState(ctx, StateActionPause, "paused", "owner"); err != nil {
		t.Fatal(err)
	}
	if c := s.allowedChannels(ctx, n, nil); c.Telegram || c.Webhook {
		t.Error("task delivery allowed while paused")
	}
	if _, err = s.SetState(ctx, StateActionResume, "", "owner"); err != nil {
		t.Fatal(err)
	}
	a.DND = true
	if _, err = s.SaveNotificationPreferences(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RetryWebhook(ctx, n.ID); err == nil {
		t.Fatal("bypassed DND")
	}
	a.DND = false
	if _, err = s.SaveNotificationPreferences(ctx, a); err != nil {
		t.Fatal(err)
	}
	grants = []string{"telegram"}
	if _, err = s.RetryWebhook(ctx, n.ID); err == nil || attempts != 1 {
		t.Fatal("retry ignored revoked webhook grant")
	}
	grants = []string{"webhook"}
	if _, err = s.RetryWebhook(ctx, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RetryWebhook(ctx, n.ID); err == nil {
		t.Fatal("duplicate delivery")
	}
	list, err := s.ListNotifications(ctx, NotificationFilter{})
	if err != nil || len(list.Notifications) != 1 || attempts != 2 || telegram != 1 || !strings.Contains(list.Notifications[0].DeliveryStatus, "webhook-delivered") {
		t.Fatalf("webhook attempts=%d telegram=%d status=%v", attempts, telegram, err)
	}
}

func TestInboundAlertLifetime(t *testing.T) {
	now := time.Unix(1900000000, 0)
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }}
	for _, step := range []int64{0, 300, 301} {
		now = time.Unix(1900000000+step, 0)
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := s.claimInboundAlert(t.Context(), "same")
		s.Close()
		if err != nil || ok != (step != 300) {
			t.Fatalf("age %d allowed=%v err=%v", step, ok, err)
		}
	}
}

func TestStep311LegacyTriageHasOneDispatchName(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	in := TriggerInput{ID: "history", Name: "Existing triage", Kind: KindPrice, CooldownSeconds: 60, Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Comparator: CompAbove, Threshold: 100}, Action: TriggerAction{Type: ActionAITriage}}
	if _, err = s.SaveTrigger(ctx, in); err != nil {
		t.Fatal(err)
	}
	const raw = `{"type":"jev_triage","severity":"warn","promptTemplate":"review"}`
	if _, err = s.store.db.ExecContext(ctx, "UPDATE triggers SET action_json=?,enabled=1 WHERE id=?", raw, in.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	list, err := reopened.ListTriggers(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	one, ok, err := reopened.store.getTrigger(ctx, in.ID)
	if err != nil || !ok {
		t.Fatalf("get: %v %v", ok, err)
	}
	for _, tr := range []Trigger{list[0], one} {
		if !tr.Enabled || tr.UnsupportedAction || tr.Action.Type != ActionAITriage || tr.Action.PromptTemplate != "review" || tr.Action.Severity != SeverityWarn {
			t.Errorf("noncanonical saved action: %+v", tr.Action)
		}
	}
	if validActions[ActionJevTriage] {
		t.Error("legacy spelling remains a dispatch target")
	}
	var stored string
	if err = reopened.store.db.QueryRowContext(ctx, "SELECT action_json FROM triggers WHERE id=?", in.ID).Scan(&stored); err != nil || stored != raw {
		t.Fatalf("read changed saved action: %q %v", stored, err)
	}
}

func TestStep311SavedTriggerQuarantine(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	in := TriggerInput{ID: "retired", Name: "Historical alert", Kind: KindPrice, CooldownSeconds: 60, Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Comparator: CompAbove, Threshold: 100}, Action: TriggerAction{Type: "desk_cycle"}}
	if _, err = s.SaveTrigger(ctx, in); err == nil {
		t.Error("accepted retired action")
	}
	in.Action.Type = ActionNotify
	if _, err = s.SaveTrigger(ctx, in); err != nil {
		t.Fatal(err)
	}
	const original = `{"type":"desk_cycle","deskMode":"shadow","scriptId":"old","sendWebhook":true}`
	if _, err = s.store.db.ExecContext(ctx, "UPDATE triggers SET action_json=?,enabled=1 WHERE id=?", original, in.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	list, err := reopened.ListTriggers(ctx)
	if err != nil || len(list) != 1 || list[0].Enabled || list[0].Action.Type != "desk_cycle" {
		t.Errorf("retired record must remain visible and inactive: %+v %v", list, err)
	}
	if _, err = reopened.EvaluateTrigger(ctx, in.ID, false, true); err == nil || !strings.Contains(err.Error(), "unsupported action") {
		t.Errorf("manual dispatch: %v", err)
	}
	if sweep, e := reopened.EvaluateNow(ctx); e != nil || len(sweep.Results) != 0 {
		t.Errorf("background dispatch: %+v %v", sweep, e)
	}
	if n, e := reopened.EvaluateTick(ctx, "hyperliquid", "BTC", 200, time.Now()); e != nil || n != 0 {
		t.Errorf("tick fired %d: %v", n, e)
	}
	var raw string
	var enabled, fired, last int
	if e := reopened.store.db.QueryRowContext(ctx, "SELECT action_json,enabled,fire_count,last_evaluated_at FROM triggers WHERE id=?", in.ID).Scan(&raw, &enabled, &fired, &last); e != nil || raw != original || enabled != 1 || fired != 0 || last != 0 {
		t.Errorf("saved trigger mutated: %v %d %d %d %v", raw, enabled, fired, last, e)
	}
	in.Action.Type = ActionJevTriage
	if tr, e := reopened.SaveTrigger(ctx, in); e != nil || tr.Action.Type != ActionAITriage || !tr.Enabled {
		t.Fatalf("explicit supported replacement: %+v %v", tr, e)
	}
}

func TestStep312InboxSnapshot(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			if _, err := s.RecoverNotification(ctx, Notification{Source: SourceTasks, Kind: "task", Severity: SeverityInfo, Title: "Recovered", Body: "Ready"}); err != nil {
				done <- err
				return
			}
			if _, err := s.ClearNotifications(ctx, SourceTasks); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	defer func() {
		close(stop)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for range 100 {
		page, err := s.ListNotifications(ctx, NotificationFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != len(page.Notifications) || page.UnreadCount != page.Total {
			t.Fatalf("mixed snapshots: rows=%d total=%d unread=%d", len(page.Notifications), page.Total, page.UnreadCount)
		}
	}
}

func TestStep6TriggerChannelGrants(t *testing.T) {
	ctx := t.Context()
	var telegram, webhook int
	s, err := NewService(Config{DataDir: t.TempDir(), OnNotify: func(context.Context, Notification) string { telegram++; return "sent" }, HTTPTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		webhook++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.SaveWebhookConfig(ctx, WebhookInput{Enabled: true, Endpoint: "https://hooks.example.invalid/fased"}); err != nil {
		t.Fatal(err)
	}
	tr, err := s.SaveTrigger(ctx, TriggerInput{ID: "price", Name: "BTC", Kind: KindPrice, Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Comparator: CompAbove, Threshold: 100}, Action: TriggerAction{Type: ActionNotify, SendTelegram: true, SendWebhook: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		tg, wh int
	}{{"telegram", 1, 0}, {"webhook", 0, 1}, {"dnd", 0, 0}, {"off", 0, 0}, {"muted", 0, 0}, {"disabled", 0, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			telegram, webhook = 0, 0
			prefs := DefaultNotificationPreferences()
			p := prefs.Engines[SourceTrade]
			p.Channels.Telegram = tc.name != "webhook"
			p.Channels.Webhook = tc.name != "telegram"
			p.Events["triggers"] = tc.name != "muted"
			p.Enabled = tc.name != "disabled"
			if tc.name == "off" {
				p.Style = StyleOff
			}
			prefs.Engines[SourceTrade] = p
			prefs.DND = tc.name == "dnd"
			if _, err := s.SaveNotificationPreferences(ctx, prefs); err != nil {
				t.Fatal(err)
			}
			current, ok, err := s.store.getTrigger(ctx, tr.ID)
			if err != nil || !ok {
				t.Fatal("missing rule", err)
			}
			r, err := s.finalizeTriggerMatch(ctx, current, conditionEval{matched: true, title: "BTC", body: "above"}, false, true)
			if err != nil || !r.Fired || r.Notification == nil || r.Notification.ID == "" {
				t.Fatalf("missing local incident: %+v %v", r, err)
			}
			if telegram != tc.tg || webhook != tc.wh {
				t.Fatalf("telegram=%d webhook=%d", telegram, webhook)
			}
		})
	}
}

func TestAutomationPinsScript(t *testing.T) {
	ctx := t.Context()
	source := "strategy({ long: close > 0 });"
	cfg := Config{DataDir: t.TempDir(), ScriptReader: func(context.Context, string) (string, error) { return source, nil }, MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return sampleRisingCandles(40, 100), nil
	}}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	in := TriggerInput{ID: "pin", Name: "Pinned", Kind: KindFasedScript, Condition: TriggerCondition{ScriptID: "test", Venue: "hyperliquid", Symbol: "BTC", Interval: "1h"}, Action: TriggerAction{Type: ActionNotify, Severity: SeverityWarn}}
	if _, err = s.SaveTrigger(ctx, in); err != nil {
		t.Fatal(err)
	}
	s.Close()
	source = "strategy({ short: close > 0 });"
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.EvaluateTrigger(ctx, in.ID, true, true); err == nil {
		t.Error("edited script evaluated after restart")
	}
	if _, err = s.SaveTrigger(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err = s.EvaluateTrigger(ctx, in.ID, true, true); err != nil {
		t.Fatal(err)
	}
}

func TestStep6TriggerCommit(t *testing.T) {
	for _, scenario := range []string{"disabled", "edited", "paused", "stale-tick", "duplicate", "failed-write", "failed-inbox"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(1700000000, 0) }}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			calls := 0
			s.SetAgentPromptHook(func(context.Context, Trigger, string, bool) { calls++ })
			in := TriggerInput{ID: "rule", Name: "Watch", Kind: KindPrice, OneShot: scenario == "duplicate", Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", Comparator: CompAbove, Threshold: 100}, Action: TriggerAction{Type: ActionAgentPrompt, Severity: SeverityInfo}}
			tr, err := s.SaveTrigger(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			ev := conditionEval{matched: true, metric: 101, title: "BTC", body: "above"}
			want := 0
			switch scenario {
			case "disabled", "edited", "stale-tick":
				enabled := scenario == "edited"
				in.Enabled = &enabled
				in.Condition.Threshold = 200
				if _, err = s.SaveTrigger(ctx, in); err != nil {
					t.Fatal(err)
				}
				ev.matched = scenario != "stale-tick"
			case "paused":
				if _, err = s.SetState(ctx, StateActionPause, "test", "owner"); err != nil {
					t.Fatal(err)
				}
			case "duplicate":
				want = 1
				if r, err := s.finalizeTriggerMatch(ctx, tr, ev, false, false); err != nil || !r.Fired {
					t.Fatal(r, err)
				}
			case "failed-inbox":
				if _, err = s.store.db.ExecContext(ctx, "CREATE TRIGGER fail_insert BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT,'write failure'); END"); err != nil {
					t.Fatal(err)
				}
			case "failed-write":
				if _, err = s.store.db.ExecContext(ctx, "CREATE TRIGGER fail_update BEFORE UPDATE ON triggers BEGIN SELECT RAISE(ABORT,'write failure'); END"); err != nil {
					t.Fatal(err)
				}
			}
			r, err := s.finalizeTriggerMatch(ctx, tr, ev, false, true)
			if strings.HasPrefix(scenario, "failed-") && err == nil {
				t.Fatal("missing failure")
			}
			if r.Fired || calls != want {
				t.Errorf("stale action fired=%v prompts=%d", r.Fired, calls)
			}
			s.Close()
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			got, ok, err := s.store.getTrigger(ctx, tr.ID)
			if err != nil || !ok || got.FireCount != want || want == 0 && got.LastValue != 0 || got.Enabled != (scenario != "disabled" && scenario != "duplicate" && scenario != "stale-tick") {
				t.Errorf("persisted enabled=%v fired=%d value=%v err=%v", got.Enabled, got.FireCount, got.LastValue, err)
			}
			list, err := s.ListNotifications(ctx, NotificationFilter{})
			if err != nil || list.Total != want {
				t.Errorf("incidents after restart=%d err=%v", list.Total, err)
			}
		})
	}
}

func TestStep6OneShotDelivery(t *testing.T) {
	for _, pause := range []bool{false, true} {
		ctx := t.Context()
		calls := 0
		s, err := NewService(Config{DataDir: t.TempDir(), OnNotify: func(context.Context, Notification) string { calls++; return "sent" }})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		prefs := DefaultNotificationPreferences()
		p := prefs.Engines[SourceTrade]
		p.Channels.Telegram = true
		prefs.Engines[SourceTrade] = p
		if _, err = s.SaveNotificationPreferences(ctx, prefs); err != nil {
			t.Fatal(err)
		}
		tr, err := s.SaveTrigger(ctx, TriggerInput{ID: "once", Name: "BTC", Kind: KindPrice, OneShot: true, Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Comparator: CompAbove, Threshold: 100}, Action: TriggerAction{Type: ActionNotify, SendTelegram: true}})
		if err != nil {
			t.Fatal(err)
		}
		if pause {
			s.SetTriggersChangedHook(func() {
				if _, err := s.SetState(ctx, StateActionPause, "test", "owner"); err != nil {
					t.Fatal(err)
				}
			})
		}
		ch, unsub := s.Subscribe()
		r, err := s.finalizeTriggerMatch(ctx, tr, conditionEval{matched: true, title: "BTC"}, false, false)
		if err != nil || !r.Fired {
			t.Fatal(err)
		}
		if pause && calls != 0 || !pause && calls != 1 {
			t.Errorf("pause=%v deliveries=%d", pause, calls)
		}
		select {
		case ev := <-ch:
			if ev.Notification == nil || ev.Notification.DeliveryStatus != "" {
				t.Error("published incident changed after enqueue")
			}
		default:
			t.Fatal("missing incident")
		}
		unsub()
	}
}

func TestStep6OverlappingEvaluations(t *testing.T) {
	ctx := t.Context()
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	s, err := NewService(Config{DataDir: t.TempDir(), MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		ready <- struct{}{}
		<-release
		return sampleRisingCandles(25, 90000), nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tr, err := s.SaveTrigger(ctx, TriggerInput{ID: "race", Name: "BTC", Kind: KindPrice, OneShot: true, Condition: TriggerCondition{Venue: "hyperliquid", Symbol: "BTC", Comparator: CompAbove, Threshold: 100}, Action: TriggerAction{Type: ActionNotify}})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan bool, 2)
	for range 2 {
		go func() { r, _ := s.EvaluateTrigger(ctx, tr.ID, false, false); results <- r.Fired }()
	}
	for range 2 {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("readers did not overlap")
		}
	}
	close(release)
	if first, second := <-results, <-results; first == second {
		t.Fatal("expected exactly one firing", first, second)
	}
	list, err := s.ListNotifications(ctx, NotificationFilter{})
	if err != nil || list.Total != 1 {
		t.Fatal(list.Total, err)
	}
}

func TestStep6IndependentDeliveryGrants(t *testing.T) {
	for change, status := range map[string]string{
		"unchanged":  "telegram:sent,webhook-delivered",
		"revoke":     "telegram:sent,webhook-permission-changed",
		"pause":      "telegram:sent,webhook-permission-changed",
		"mute":       "telegram:sent,webhook-permission-changed",
		"replace":    "telegram:sent,webhook-destination-changed",
		"enable":     "telegram:sent",
		"unreadable": "telegram:sent,webhook-error",
	} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			grants := []string{"telegram", "webhook"}
			attempts, telegram := 0, 0
			s, err := NewService(Config{DataDir: t.TempDir(), RunNoticeChannels: func(context.Context, string) []string { return grants }, HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			save := func(path string) {
				if _, err := s.SaveWebhookConfig(ctx, WebhookInput{Enabled: true, Endpoint: "https://hooks.example.invalid/" + path}); err != nil {
					t.Fatal(err)
				}
			}
			if change != "enable" {
				save("original")
			}
			s.SetNotifyHook(func(context.Context, Notification) string {
				telegram++
				switch change {
				case "revoke":
					grants = []string{"telegram"}
				case "pause":
					_, err = s.SetState(ctx, StateActionPause, "paused", "owner")
				case "mute":
					prefs := DefaultNotificationPreferences()
					prefs.DND = true
					_, err = s.SaveNotificationPreferences(ctx, prefs)
				case "replace", "enable":
					save("new")
				case "unreadable":
					_, err = s.store.db.ExecContext(ctx, "INSERT INTO kv_secrets VALUES (?, ?, 1)", webhookSecretKey, []byte("damaged fixture"))
				}
				if err != nil {
					t.Fatal(err)
				}
				return "sent"
			})
			n, err := s.RecordNotification(ctx, Notification{Source: SourceTasks, Kind: "task", Title: "Run failed", EventKey: "failures", DedupeKey: "task-run:run:1"})
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if change == "unchanged" {
				want = 1
			}
			if attempts != want || telegram != 1 || n.DeliveryStatus != status {
				t.Errorf("telegram=%d webhooks=%d status=%s", telegram, attempts, n.DeliveryStatus)
			}
			list, err := s.ListNotifications(ctx, NotificationFilter{})
			if err != nil || len(list.Notifications) != 1 || list.Notifications[0].ID != n.ID || list.Notifications[0].DeliveryStatus != n.DeliveryStatus {
				t.Error("lost incident history", err)
			}
		})
	}
}

func TestAutomationStrategyClock(t *testing.T) {
	ctx := t.Context()
	bars := sampleRisingCandles(40, 100)
	last := &bars[len(bars)-1]
	now := time.Unix(last.Time+3600, 0)
	last.AvailableAt = now.Unix() + 1
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now },
		ScriptReader: func(context.Context, string) (string, error) { return "strategy({ long: close > 490 });", nil },
		MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) { return bars, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tr, err := s.SaveTrigger(ctx, TriggerInput{ID: "clock", Name: "Clock", Kind: KindFasedScript, Condition: TriggerCondition{ScriptID: "clock", Venue: "hyperliquid", Symbol: "BTC", Interval: "1h"}, Action: TriggerAction{Type: ActionNotify, Severity: SeverityWarn}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		r, err := s.EvaluateTrigger(ctx, tr.ID, true, true)
		if err != nil || r.Matched != want {
			t.Errorf("want matched=%v, got %+v %v", want, r, err)
		}
	}
	check(false)
	now = now.Add(time.Second)
	if _, err = s.EvaluateTrigger(ctx, tr.ID, true, true); err == nil {
		t.Fatal("late bar used as a closed observation")
	}
	last.AvailableAt = last.Time + 3600
	check(true)
	last.AvailableAt = 0
	now = time.Unix(last.Time+3599, 0)
	check(false)
}

func TestEvaluatorIntelReplacement(t *testing.T) {
	open := func() *worldintel.Service {
		s, err := worldintel.NewService(worldintel.Config{DataDir: t.TempDir(), FixtureMode: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	a, b := open(), open()
	var f IntelFeed
	defer f.Close()
	f.Attach(a)
	old := f.Events
	ctx := t.Context()
	ev := worldintel.StreamEvent{Type: "event", Delivery: 1, Event: &worldintel.IntelEvent{}}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if f.Refresh(canceled, a, ev, true) || !f.Refresh(ctx, a, ev, true) || f.Refresh(ctx, a, ev, true) {
		t.Fatal("cancellation, source or duplicate")
	}
	ev.Type = "prediction"
	ev.Delivery++
	if f.Refresh(ctx, a, ev, true) {
		t.Fatal("payload mismatch")
	}
	ev.Delivery += 2
	if !f.Refresh(ctx, a, ev, true) {
		t.Fatal("missed delivery")
	}
	if f.Refresh(ctx, b, ev, true) || f.source != b {
		t.Fatal("stale intel feed stalled replacement")
	}
	select {
	case _, ok := <-old:
		if ok {
			t.Fatal("old source still live")
		}
	default:
		t.Fatal("subscription leaked")
	}
	ev.Delivery = 1
	ev.Prediction = &worldintel.PredictionMarket{}
	if !f.Refresh(ctx, b, ev, true) {
		t.Fatal("replacement ignored")
	}
	f.Refresh(ctx, b, ev, false)
	f.Attach(b)
	if f.Events != nil {
		t.Fatal("closed stream reopened")
	}
	f.Attach(a)
	if f.Events == nil {
		t.Fatal("replacement blocked")
	}
	f.Close()
	f.Close()
	f.Attach(b)
	if f.Events != nil {
		t.Fatal("terminal close reopened")
	}
}

func TestD3SweepSchedule(t *testing.T) {
	var s SweepSchedule
	defer s.Stop()
	s.Market.Reset()
	first := s.Market.Ready()
	s.Market.Reset()
	if first != s.Market.Ready() || s.Intel.Ready() != nil {
		t.Fatal("duplicate or cross-source timer")
	}
	s.Intel.Reset()
	if s.Intel.Ready() == first {
		t.Fatal("shared deadline")
	}
	s.Stop()
	if s.Intel.Ready() != nil || s.Market.Ready() != nil {
		t.Fatal("pending sweep after stop")
	}
}

func TestM3HeliusDailyAlert(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	record := func(key string, at int64) string {
		n, err := svc.RecordNotification(t.Context(), Notification{Source: SourceWallets, EventKey: "helius_low_credits", Category: "rpc", Kind: "system", Title: "Low credits", DedupeKey: "helius-low:" + key, CreatedAt: at})
		if err != nil || n.ID == "" {
			t.Fatal(err)
		}
		return n.ID
	}
	now := time.Now().UTC().Truncate(24 * time.Hour).Unix()
	id := record("a:day1", now)
	if record("a:day1", now+3600) != id || record("b:day1", now+3601) == id || record("a:day2", now+86400) == id {
		t.Error("expected one notification per project and UTC day")
	}
}

func TestPermissionCancelledDelivery(t *testing.T) {
	var s Service
	called := false
	s.SetNotifyHook(func(context.Context, Notification) string { called = true; return "sent" })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.dispatchOutbound(ctx, Notification{}, true, false, nil)
	if called {
		t.Fatal("cancelled delivery sent to Telegram")
	}
}

func TestRoutineRunPreferencesRequireSave(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if svc.RoutineRunsMuted() {
		t.Fatal("unloaded preferences must retain the outbox")
	}
	prefs, err := svc.GetNotificationPreferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	prefs.Engines[SourceTasks].Events["runs"] = true
	if !svc.RoutineRunsMuted() {
		t.Fatal("unsaved edit changed the active preference")
	}
	saved, err := svc.SaveNotificationPreferences(t.Context(), prefs)
	if err != nil {
		t.Fatal(err)
	}
	saved.Engines[SourceTasks].Events["runs"] = false
	if svc.RoutineRunsMuted() {
		t.Fatal("unsaved edit muted a committed preference")
	}
}
