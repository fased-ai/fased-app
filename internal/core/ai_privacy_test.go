package core

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/permissions"
	"github.com/fased-ai/fased-app/internal/providers"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func approvePrivacy(t *testing.T, s *Store, d providers.Disclosure) providers.Review {
	t.Helper()
	r, err := s.AI.ReviewDisclosure(d)
	if err != nil {
		t.Fatal(d.Model, err)
	}
	got, err := s.AI.ReviewDisclosure(r.Disclosure)
	if err != nil || got.Approved != (d.Mode != "local") {
		t.Fatal(err)
	}
	return got
}
func TestAIPrivacyDispatch(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	d := providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "redacted"}
	var body, host string
	s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		host = r.URL.Host
		return nil, errors.New("offline capture")
	})
	target := providers.Route{Ref: a.Ref, Provider: a.Provider, AuthMethod: a.AuthMethod, Model: a.Model}
	dispatch := func(purpose string) error {
		body = ""
		_, err := providers.Stream(t.Context(), s.AI, target, agents.Prompt{Purpose: purpose, Instructions: "Use evidence only.", Messages: []agents.AgentV2Message{{Role: "user", Content: `{"wallet":"sensitive-id","balance":137,"portfolioValue":1000,"riskAmount":4,"riskBudget":2,"apiKey":"sensitive-key","title":"study"}`}}}, agents.Callbacks{})
		return err
	}
	if dispatch("chat") == nil || body != "" {
		t.Fatal("local only leaked")
	}
	preview, err := s.AI.ReviewDisclosure(d)
	if err != nil || preview.Approved || preview.Access == nil || !preview.Access.Interactive || !preview.Access.Scheduled || preview.Access.Research || preview.Access.Shared || preview.Classes != permissions.Classify(permissions.External, false) {
		t.Fatal("masked preview", err)
	}
	r := approvePrivacy(t, s, d)
	if r.Classes != preview.Classes {
		t.Fatal("review changed")
	}
	e := dispatch("chat")
	if host != "api.anthropic.com" || !strings.Contains(body, "balancePercent") || !strings.Contains(body, "riskUnits") || strings.Contains(body, "sensitive-") || strings.Contains(body, "137") {
		t.Fatalf("wrong filtered payload %s %.320s %v", host, body, e)
	}
	if dispatch("governor") == nil || body != "" {
		t.Fatal("chat consent reused")
	}
	other := target
	other.Model = "replaced-model"
	if _, err := providers.Stream(t.Context(), s.AI, other, agents.Prompt{}, agents.Callbacks{}); err == nil || body != "" {
		t.Fatal("changed model reused consent")
	}
	originalNow := s.AI.Now
	s.AI.Now = func() time.Time { return r.Until }
	if dispatch("chat") == nil || body != "" {
		t.Fatal("expired approval sent data")
	}
	s.AI.Now = originalNow
	r.Exact = true
	r.Mode = "custom"
	if _, err := s.AI.ReviewDisclosure(r.Disclosure); err == nil {
		t.Fatal("consent expanded")
	}
	d.Mode = "custom"
	d.Exact = true
	approvePrivacy(t, s, d)
	dispatch("chat")
	if !strings.Contains(body, "137") || strings.Contains(body, "sensitive-") {
		t.Fatal("custom policy")
	}
	d.Mode = "local"
	d.Exact = false
	approvePrivacy(t, s, d)
	if dispatch("chat") == nil || body != "" {
		t.Fatal("revocation")
	}
	d.Mode = "private"
	if _, err := s.AI.ReviewDisclosure(d); err == nil {
		t.Fatal("cloud relabelled private")
	}
}

func TestAIPrivacyStorageAndPrivateInstance(t *testing.T) {
	s := fixtureStore(t)
	a := addLocalFixtureAccount(t, s)
	d := providers.Disclosure{Ref: a.Ref, Model: "gemma4:e2b", Purpose: "chat", Mode: "private"}
	r := approvePrivacy(t, s, d)
	if r.Classes != permissions.Classify(permissions.Private, false) {
		t.Fatal("private preview")
	}
	if r.Destination != "http://127.0.0.1:11434/v1" || r.Instance == "" {
		t.Fatal("wrong server scope", r.Destination)
	}
	var body string
	s.agentV2TransportOverride = aiTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "local.fased.invalid" {
			t.Fatal("unexpected local destination", req.URL.Host)
		}
		data, _ := io.ReadAll(req.Body)
		body = string(data)
		return nil, errors.New("offline capture")
	})
	_, _ = providers.Stream(t.Context(), s.AI, providers.Route{Ref: a.Ref, Provider: a.Provider, AuthMethod: a.AuthMethod, Model: d.Model, Fixture: true}, agents.Prompt{Messages: []agents.AgentV2Message{{Role: "user", Content: "wallet: alice balance: 345"}}}, agents.Callbacks{})
	if !strings.Contains(body, "private-") || strings.Contains(body, "alice") || strings.Contains(body, "345") {
		t.Fatalf("private instance disclosure: %.250s", body)
	}
	thread, err := s.History.CreateThread(t.Context(), "trading-analyst", "privacy", a.Ref, d.Model)
	if err != nil {
		t.Fatal(err)
	}
	const sensitive = "api_key=synthetic-secret-value"
	if _, err = s.History.AppendMessage(t.Context(), agents.AgentV2Message{ThreadID: thread.ID, Role: "assistant", Content: sensitive, Reasoning: sensitive, ErrorText: sensitive}); err != nil {
		t.Fatal(err)
	}
	detail, err := s.History.GetThread(t.Context(), thread.ID)
	if err != nil || len(detail.Messages) != 1 {
		t.Fatal(err)
	}
	db, err := s.History.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := db.Reader().QueryRowContext(t.Context(), "SELECT content || reasoning || error_text FROM messages WHERE thread_id=?", thread.ID).Scan(&stored); err != nil || strings.Contains(stored, "synthetic-secret-value") {
		t.Fatal("stored sensitive history", err)
	}
	m := detail.Messages[0]
	if strings.Contains(m.Content+m.ErrorText+m.Reasoning+redactLogString(sensitive), "synthetic-secret-value") {
		t.Fatal("unsafe retention")
	}
	if _, err = s.Memory.CreateMemory(t.Context(), MemoryInput{ProfileID: "trading-analyst", Scope: "task_draft", Content: `{"secret":"synthetic-secret-value"}`, Source: "agent"}); err == nil || !strings.Contains(err.Error(), "credential") {
		t.Fatal("unsafe memory", err)
	}
}

func TestAIPrivacyAccountToggle(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	d := providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "redacted"}
	previous := approvePrivacy(t, s, d)
	for _, disabled := range []bool{true, false} {
		if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "set-enabled", Ref: a.Ref, Disabled: &disabled}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AI.ReviewDisclosure(previous.Disclosure); err == nil {
		t.Fatal("earlier authorization restored after disabling the account")
	}
	approvePrivacy(t, s, d)
}

func TestAIPrivacyRevokedDuringAdmission(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	d := providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "redacted"}
	approvePrivacy(t, s, d)
	s.AI.CheckQuota = func(context.Context, string) error {
		d.Mode = "local"
		approvePrivacy(t, s, d)
		return nil
	}
	called := false
	s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) { called = true; return nil, errors.New("offline") })
	_, err := providers.Stream(t.Context(), s.AI, providers.Route{Ref: a.Ref, Provider: a.Provider, AuthMethod: a.AuthMethod, Model: a.Model}, agents.Prompt{Purpose: "chat", Messages: []agents.AgentV2Message{{Role: "user", Content: "test"}}}, agents.Callbacks{})
	if err == nil || called {
		t.Fatal("dispatch after consent was revoked")
	}
}

func TestAIPrivacyModelToggle(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	b := addNativeAccount(t, s, "anthropic", true)
	d := providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "redacted"}
	prev := approvePrivacy(t, s, d)
	other := d
	other.Ref = b.Ref
	approvePrivacy(t, s, other)
	var sibling providers.Disclosure
	for _, m := range a.Catalog.Models {
		if m.ID != a.Model && m.Selectable {
			sibling = d
			sibling.Model = m.ID
			approvePrivacy(t, s, sibling)
			break
		}
	}
	if sibling.Model == "" {
		t.Fatal("fixture requires two models")
	}
	for _, disabled := range []bool{true, false} {
		if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "set-model-enabled", Ref: a.Ref, ModelID: a.Model, Disabled: &disabled}); err != nil {
			t.Fatal(err)
		}
		for _, unaffected := range []providers.Disclosure{sibling, other} {
			if r, err := s.AI.ReviewDisclosure(unaffected); err != nil || !r.Approved {
				t.Fatal("unrelated model approval lost", err)
			}
		}
	}
	if _, err := s.AI.ReviewDisclosure(prev.Disclosure); err == nil {
		t.Fatal("old model review reused")
	}
}

func TestPermissionsManageSharing(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	d := providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "custom", Exact: true, Tools: true}
	old := approvePrivacy(t, s, d)
	s.AI.Now = func() time.Time { return old.Until.Add(-time.Hour + time.Second) }
	current := approvePrivacy(t, s, d)
	if len(s.AI.Sharing()) != 1 {
		t.Fatal("missing approval")
	}
	if s.AI.RestrictSharing(old.Review, old.Until, "revoke") == nil || s.AI.RestrictSharing(current.Review, current.Until, "full") == nil {
		t.Fatal("stale or widening edit")
	}
	if err := s.AI.RestrictSharing(current.Review, current.Until, "mask"); err != nil {
		t.Fatal(err)
	}
	rows := s.AI.Sharing()
	if len(rows) != 1 || rows[0].Exact || rows[0].Tools || rows[0].Classes.Financial != permissions.Masked || !rows[0].Until.Equal(current.Until) {
		t.Fatal("narrowing changed scope or expiry")
	}
	if err := s.AI.RestrictSharing(rows[0].Review, rows[0].Until, "revoke"); err != nil || len(s.AI.Sharing()) != 0 {
		t.Fatal("revoke failed")
	}
	approvePrivacy(t, s, d)
	s.AI.Now = func() time.Time { return current.Until }
	if len(s.AI.Sharing()) != 0 {
		t.Fatal("expired approval")
	}
}

func TestPermissionsCategoryDispatch(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	d := providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "redacted"}
	before, err := s.AI.ReviewDisclosure(d)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal([]byte(`{"exclude":{"identity":true,"financial":true,"orders":true,"context":true,"files":true,"journal":true,"strategies":true}}`), &d); err != nil {
		t.Fatal(err)
	}
	d.Review = before.Review
	if _, err = s.AI.ReviewDisclosure(d); err == nil {
		t.Fatal("category change reused old confirmation")
	}
	d.Review = ""
	review := approvePrivacy(t, s, d)
	want := permissions.Classify(0, false)
	want.Public = permissions.Full
	if review.Classes != want {
		t.Fatal(review.Classes)
	}
	var body string
	s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		return nil, errors.New("offline capture")
	})
	target := providers.Route{Ref: a.Ref, Provider: a.Provider, AuthMethod: a.AuthMethod, Model: a.Model}
	_, _ = providers.Stream(t.Context(), s.AI, target, agents.Prompt{Instructions: "hidden-memory", Messages: []agents.AgentV2Message{{Role: "user", Content: "old-history"}, {Role: "user", Content: `{"title":"current-only","nested":{"accountId":"private-user","orders":[{"side":"sell"}],"balance":137,"portfolioValue":1000,"riskUnits":4,"journal":"private-entry"}}`}}}, agents.Callbacks{})
	if !strings.Contains(body, "current-only") {
		t.Fatal("selected message missing")
	}
	for _, k := range []string{"hidden-memory", "old-history", "private-", "balancePercent", "riskUnits", "accountId", "orders"} {
		if strings.Contains(body, k) {
			t.Fatal("excluded field sent", k)
		}
	}
}

func TestPermissionsTaskSharingIsExact(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	d := providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "redacted"}
	approvePrivacy(t, s, d)
	route := func() permissions.ModelAccess { return s.AI.ModelAccess(a.Ref, a.Model) }
	if v := route(); !v.Interactive || !v.Scheduled || v.Research || v.Shared || s.AI.CheckTaskPin(t.Context(), a.Ref, a.Model) == nil {
		t.Fatal("Chat granted Task access or eligible API was hidden", v)
	}
	d.Purpose = "governor"
	g := approvePrivacy(t, s, d)
	if v := route(); !v.Shared || v.Until != g.Until.Unix() || s.AI.CheckTaskPin(t.Context(), a.Ref, a.Model) != nil {
		t.Fatal("missing exact Task approval", v)
	}
	if s.AI.ModelAccess(a.Ref, "missing").Shared || s.AI.ModelAccess("other", a.Model).Shared {
		t.Fatal("approval moved")
	}
	if err := s.AI.RestrictSharing(g.Review, g.Until, "revoke"); err != nil || route().Shared || s.AI.CheckTaskPin(t.Context(), a.Ref, a.Model) == nil {
		t.Fatal("retained revoked grant", err)
	}
	g = approvePrivacy(t, s, d)
	s.AI.Now = func() time.Time { return g.Until }
	if route().Shared || s.AI.CheckTaskPin(t.Context(), a.Ref, a.Model) == nil {
		t.Fatal("expired sharing retained")
	}
}

func TestPermissionsTaskRejectsLateResult(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	g := approvePrivacy(t, s, providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "governor", Mode: "redacted"})
	target := providers.Route{Ref: a.Ref, Provider: a.Provider, AuthMethod: a.AuthMethod, Model: a.Model}
	calls := 0
	s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 2 {
			if err := s.AI.RestrictSharing(g.Review, g.Until, "revoke"); err != nil {
				t.Fatal(err)
			}
		}
		return providers.NativeFixtureResponse(r, a.Provider)
	})
	for attempt := 1; attempt <= 3; attempt++ {
		var output strings.Builder
		res, err := providers.Stream(t.Context(), s.AI, target, agents.Prompt{Purpose: "governor", Instructions: "Only public inputs", Messages: []agents.AgentV2Message{{Role: "user", Content: "Synthetic news"}}}, agents.Callbacks{OnTextDelta: func(v string) { output.WriteString(v) }})
		if attempt == 1 && (err != nil || output.Len() == 0) {
			t.Fatal("missing baseline result", err)
		}
		if attempt == 2 && (!errors.Is(err, permissions.ErrPaidAttemptUnresolved) || res.CostMicroUSD != 90 || res.ResponseID != "" || res.InputTokens != 0) {
			t.Fatalf("revoked result did not retain only verified cost: cost=%d err=%v", res.CostMicroUSD, err)
		}
		if attempt > 1 && (err == nil || res.Text != "" || output.Len() != 0) {
			t.Fatal("result escaped revoked sharing", attempt)
		}
	}
	if calls != 2 {
		t.Fatal("unexpected transport calls", calls)
	}
}
