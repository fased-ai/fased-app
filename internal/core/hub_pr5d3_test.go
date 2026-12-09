package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestPR5D3VaultSealedAuthorKeyAndLegacyMigration(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	// 1. Fresh author.key must be sealed under HKDF-SHA256 AES-GCM (never raw hex on disk).
	priv1, err := srv.Store.localHubAuthorKey(t.Context())
	if err != nil {
		t.Fatalf("localHubAuthorKey fresh failed: %v", err)
	}
	keyPath := filepath.Join(dir, "hub", "author.key")
	rawBytes, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(rawBytes, []byte("FASED-SEALED-KEY:v1\n")) {
		t.Fatalf("expected sealed author.key envelope, got %d raw bytes", len(rawBytes))
	}
	if strings.Contains(string(rawBytes), hex.EncodeToString(priv1.Seed())) {
		t.Fatal("author.key must never store plaintext hex seed")
	}

	// Reopening loads the exact same author key.
	privAgain, err := srv.Store.localHubAuthorKey(t.Context())
	if err != nil || !bytes.Equal(priv1.Seed(), privAgain.Seed()) {
		t.Fatalf("expected deterministic unseal of identical author key, err=%v", err)
	}

	// Sealed key without KEK fails closed.
	origSecrets := srv.Store.taskSecrets
	srv.Store.taskSecrets = &waveS4MemSecretSource{err: providersecrets.ErrUnavailable}
	if _, err := srv.Store.localHubAuthorKey(t.Context()); err == nil {
		t.Fatal("expected sealed author.key without OS/vault KEK to fail closed")
	}
	srv.Store.taskSecrets = origSecrets

	// 2. Transparent legacy 64-char hex author.key migration preserves key identity and seals in place.
	_, legacyPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	legacyHex := hex.EncodeToString(legacyPriv.Seed()) + "\n"
	if err := os.WriteFile(keyPath, []byte(legacyHex), 0o600); err != nil {
		t.Fatal(err)
	}
	migratedPriv, err := srv.Store.localHubAuthorKey(t.Context())
	if err != nil {
		t.Fatalf("legacy author.key migration failed: %v", err)
	}
	if !bytes.Equal(migratedPriv.Seed(), legacyPriv.Seed()) {
		t.Fatal("migrated author.key changed Ed25519 keypair identity")
	}
	migratedDisk, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(migratedDisk, []byte("FASED-SEALED-KEY:v1\n")) {
		t.Fatalf("expected migrated author.key to be sealed on disk, got %d bytes", len(migratedDisk))
	}
}

func TestPR5D3LosslessWorkflowExportVersionsAndDiffHTTP(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	token := claimFixture(t, srv.Store)
	csrf := csrfToken(token)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. Create a task rich with non-custodial settings + private custody bindings.
	eng, err := srv.Store.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	origTask, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:          "Lossless Macro Guard",
		GoalDomain:    tasks.GoalTrading,
		GoalObjective: "Filter Hyperliquid swings on 15m bar close",
		ScheduleKind:  tasks.ScheduleEvent,
		ScheduleSpec: tasks.ScheduleSpec{
			IntervalSec: 300,
			EventFilter: "price:BTC:pct>=1.5",
			RoundPhase:  "settle",
		},
		ExecMode:       tasks.ExecHybrid,
		ApprovalPolicy: tasks.ApprovalAuto,
		ExecutionBinding: tasks.ExecutionBinding{
			WalletHandle:         "@wallet:wlt_secret_custody",
			AccountID:            "acct-private-99",
			Broker:               "secret-broker",
			Venue:                "hyperliquid",
			Symbol:               "BTC",
			Cluster:              "mainnet-beta",
			NotificationChannels: []string{"telegram", "chat"},
		},
		Attachments: tasks.TaskAttachments{
			PersonaID:        "prs_quant_pro",
			SkillIDs:         []string{"skill-risk", "skill-atr"},
			StrategyID:       "strat_ema",
			ScriptID:         "ema-rsi-trend",
			AIProvider:       "openai",
			AIModel:          "gpt-5-mini",
			HybridCadenceSec: 900,
			PromptTemplate:   "Review funding & ATR before entries.",
		},
		Constraints: tasks.TaskConstraints{
			MaxRuns:          120,
			MaxSpendUSD:      500,
			DailyLossCapUSD:  75,
			StopOnReversal:   true,
			CooldownSec:      180,
			MacroBlackoutMin: 30,
		},
		ReflectionPolicy: tasks.ReflectionPolicy{
			Enabled:        true,
			CadenceRuns:    10,
			MinRunsForEval: 5,
			AutoPromote:    false,
			MaxDrawdownPct: 12,
			ValidationMode: "quantlab_4gate",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{
					ID: "t1", Kind: "trigger", Subtype: "event", Label: "Price Event", X: 40, Y: 60,
					Config: map[string]any{"eventFilter": "price:BTC", "walletHandle": "LEAK", "apiKey": "LEAK_KEY"},
				},
				{ID: "a1", Kind: "action", Subtype: "twap_order", Label: "TWAP", X: 320, Y: 60},
			},
			Edges: []tasks.WorkflowEdge{{ID: "e1", Source: "t1", Target: "a1", Condition: "always"}},
		},
		Status:     tasks.StatusActive,
		CreatedVia: "chat",
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}

	// Export task as Hub package and verify all non-custodial fields exported while custody fields are stripped.
	pkg, err := srv.Store.exportTaskAsHubPackage(t.Context(), origTask.ID, "Builder", "Lossless workflow test", "1.0.0", 0, 0)
	if err != nil {
		t.Fatalf("exportTaskAsHubPackage failed: %v", err)
	}
	if strings.Contains(pkg.Payload, "wlt_secret_custody") || strings.Contains(pkg.Payload, "acct-private-99") || strings.Contains(pkg.Payload, "LEAK_KEY") {
		t.Fatalf("custody or secret leaked in exported payload: %s", pkg.Payload)
	}

	// Delete original task so install creates cleanly, then install and inspect restored task.
	_ = eng.Store().DeleteTask(t.Context(), origTask.ID)
	instResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/hub/install", `{"id":"`+pkg.ID+`"}`, token, srv.URL, csrf)
	if instResp.Code != 200 {
		t.Fatalf("POST /api/v1/hub/install failed (%d): %s", instResp.Code, instResp.Body.String())
	}
	allTasks, err := eng.Store().ListTasks(t.Context(), tasks.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var restored *tasks.Task
	for i := range allTasks {
		if allTasks[i].TemplateID == pkg.ID {
			restored = &allTasks[i]
			break
		}
	}
	if restored == nil {
		t.Fatalf("expected installed task with TemplateID=%s", pkg.ID)
	}
	if restored.Status != tasks.StatusDraft || restored.ApprovalPolicy != tasks.ApprovalManual || !restored.Tainted {
		t.Fatalf("installed flow must be manual Draft+Tainted, got status=%s approval=%s tainted=%t", restored.Status, restored.ApprovalPolicy, restored.Tainted)
	}
	if restored.ExecutionBinding.WalletHandle != "" || restored.ExecutionBinding.AccountID != "" || restored.ExecutionBinding.Broker != "" {
		t.Fatalf("custody binding leaked on install: %+v", restored.ExecutionBinding)
	}
	if restored.ScheduleSpec.EventFilter != "price:BTC:pct>=1.5" || restored.ScheduleSpec.RoundPhase != "settle" ||
		restored.Attachments.PersonaID != "prs_quant_pro" || restored.Attachments.ScriptID != "ema-rsi-trend" ||
		restored.Constraints.DailyLossCapUSD != 75 || restored.Constraints.MacroBlackoutMin != 30 ||
		restored.ReflectionPolicy.ValidationMode != "quantlab_4gate" || restored.ReflectionPolicy.CadenceRuns != 10 || len(restored.ExecutionBinding.NotificationChannels) != 2 {
		t.Fatalf("lossless fields dropped during export/install: %+v", restored)
	}

	// 2. Publish v1.0.0 and v1.1.0 of a script, modify local installed script, and verify /api/v1/hub/versions & /api/v1/hub/diff.
	ql, err := srv.Store.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	_, err = ql.SaveScript(t.Context(), quantlab.ScriptInput{
		ID:       "strat-diff-demo",
		Name:     "Diff Demo",
		Category: "trend",
		Source:   "const f = ema(close, 12);\nsignal(\"long\", close > f);\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	expV1, err := srv.Store.exportScriptAsHubPackage(t.Context(), "strat-diff-demo", "Builder", "Initial", "1.0.0", "trend")
	if err != nil {
		t.Fatalf("exportScript v1 failed: %v", err)
	}
	_, _ = ql.SaveScript(t.Context(), quantlab.ScriptInput{
		ID:       "strat-diff-demo",
		Name:     "Diff Demo",
		Category: "trend",
		Source:   "const f = ema(close, 21);\nconst s = ema(close, 55);\nsignal(\"long\", f > s);\n",
	})
	expV2, err := srv.Store.exportScriptAsHubPackage(t.Context(), "strat-diff-demo", "Builder", "EMA 21/55 upgrade", "1.1.0", "trend")
	if err != nil {
		t.Fatalf("exportScript v2 failed: %v", err)
	}
	// Mutate local installed script further so diff against=local differs cleanly.
	_, _ = ql.SaveScript(t.Context(), quantlab.ScriptInput{
		ID:       expV2.ID,
		Name:     "Diff Demo",
		Category: "trend",
		Source:   "const f = ema(close, 9);\nconst s = ema(close, 55);\nsignal(\"long\", f > s);\n",
	})

	versResp := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/hub/versions?id="+expV1.ID, "", token, "", "")
	if versResp.Code != 200 || !strings.Contains(versResp.Body.String(), `"1.1.0"`) || !strings.Contains(versResp.Body.String(), `"1.0.0"`) {
		t.Fatalf("GET /api/v1/hub/versions failed (%d): %s", versResp.Code, versResp.Body.String())
	}

	diffPrev := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/hub/diff?id="+expV1.ID+"&against=previous", "", token, "", "")
	if diffPrev.Code != 200 {
		t.Fatalf("GET /api/v1/hub/diff previous failed (%d): %s", diffPrev.Code, diffPrev.Body.String())
	}
	var prevOut hub.PackageDiff
	if err := json.Unmarshal(diffPrev.Body.Bytes(), &prevOut); err != nil || !prevOut.Changed || prevOut.Additions == 0 {
		t.Fatalf("expected non-empty diff against previous version, got %+v err=%v", prevOut, err)
	}

	diffLocal := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/hub/diff?id="+expV2.ID+"&against=local", "", token, "", "")
	if diffLocal.Code != 200 {
		t.Fatalf("GET /api/v1/hub/diff local failed (%d): %s", diffLocal.Code, diffLocal.Body.String())
	}
	var localOut hub.PackageDiff
	if err := json.Unmarshal(diffLocal.Body.Bytes(), &localOut); err != nil || !localOut.Changed || !strings.Contains(localOut.BaseLabel, "Local script") {
		t.Fatalf("expected local script diff, got %+v err=%v", localOut, err)
	}

	// Downgrade attempt via HTTP Publish returns 409 Conflict.
	downgradeBody, _ := json.Marshal(hub.PublishRequest{
		ID:              expV1.ID,
		Name:            expV1.Name,
		Kind:            expV1.Kind,
		Version:         expV1.Version,
		AuthorPubKeyHex: expV1.AuthorPubKeyHex,
		AuthorName:      expV1.AuthorName,
		Description:     expV1.Description,
		Category:        expV1.Category,
		Verified4Gate:   expV1.Verified4Gate,
		Payload:         expV1.Payload,
		SignatureHex:    expV1.SignatureHex,
	})
	downResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/hub/publish", string(downgradeBody), token, srv.URL, csrf)
	if downResp.Code != 409 {
		t.Fatalf("expected 409 Conflict on version downgrade, got %d: %s", downResp.Code, downResp.Body.String())
	}
}
