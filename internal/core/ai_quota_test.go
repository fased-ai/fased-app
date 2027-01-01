package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/permissions"
	"github.com/fased-ai/fased-app/internal/providers"
)

func TestPaidAttemptAdmission(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	d := providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "redacted"}
	approvePrivacy(t, s, d)
	route := providers.Route{Ref: a.Ref, Provider: a.Provider, AuthMethod: a.AuthMethod, Model: a.Model}
	ctx := t.Context()
	if _, err := s.Quotas.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: a.Provider, MaxDailyUSD: 100, MaxRequestsPerMin: 1}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.agentV2TransportOverride = aiTestTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("unknown remote outcome")
	})
	done := make(chan error, 4)
	for range cap(done) {
		go func() {
			_, err := providers.Stream(ctx, s.AI, route, agents.Prompt{Purpose: "chat", Messages: []agents.AgentV2Message{{Role: "user", Content: "check"}}}, agents.Callbacks{})
			done <- err
		}()
	}
	for range cap(done) {
		if err := <-done; err == nil {
			t.Fatal("unexpected completion")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("one allowed attempt reached provider %d times", calls.Load())
	}
	reopened := providers.NewQuotaBook(s.dir, time.Hour)
	rules, err := reopened.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.ServiceID == a.Provider && r.RequestsToday == 1 && r.SpentTodayUSD > 0 && r.CreditsToday > 0 {
			return
		}
	}
	t.Fatal("unknown charge was not retained on reopen")
}

func TestTaskBudgetAtPaidTransport(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	approvePrivacy(t, s, providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "chat", Mode: "redacted"})
	route := providers.Route{Ref: a.Ref, Provider: a.Provider, AuthMethod: a.AuthMethod, Model: a.Model}
	for _, tc := range []string{"denied", "success", "unknown", "different model", "missing model", "missing response id", "blank response id", "unknown cache tariff", "lost terminal", "reset after receipt", "reset before receipt", "changed input", "reset with late cache charge", "conflicting tokens", "receipt fault", "panic", "cancel during hold", "provider refusal"} {
		t.Run(tc, func(t *testing.T) {
			var attempted, finished int
			var bound, actual int64
			var confirmed bool
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := permissions.WithPaidBudget(parent, func(_ context.Context, n int64) (func(int64, bool) error, error) {
				bound = n
				if tc == "cancel during hold" {
					cancel()
				}
				// A provider may be paused after the optimistic quota check.
				if tc == "provider refusal" {
					if _, err := s.Quotas.UpsertServiceQuota(t.Context(), ServiceQuotaRule{ServiceID: a.Provider, Paused: true}); err != nil {
						t.Fatal(err)
					}
				}
				if tc == "denied" {
					return nil, errors.New("task limit")
				}
				return func(cost int64, ok bool) error {
					finished++
					actual, confirmed = cost, ok
					if tc == "receipt fault" {
						return errors.New("unwritable receipt")
					}
					return nil
				}, nil
			})
			s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
				attempted++
				if bound <= 0 || finished != 0 {
					t.Error("attempt without an active reservation")
				}
				switch tc {
				case "unknown":
					return nil, errors.New("lost response")
				case "panic":
					panic("interrupted")
				}
				raw := nativeStreamBytes(t, a.Provider, a.Model)
				switch tc {
				case "different model", "missing model":
					model := "different-model"
					if tc == "missing model" {
						model = ""
					}
					raw = bytes.ReplaceAll(raw, []byte(providers.ProviderRemoteModel(a.Provider, a.Model)), []byte(model))
				case "missing response id":
					raw = bytes.Replace(raw, []byte(`"id":"fixture-anthropic",`), nil, 1)
				case "blank response id":
					raw = bytes.Replace(raw, []byte(`"fixture-anthropic"`), []byte(`"  "`), 1)
				case "lost terminal", "reset before receipt":
					raw, _, _ = bytes.Cut(raw, []byte("event: message_stop"))
				case "changed input":
					raw = bytes.Replace(raw, []byte(`"input_tokens":null`), []byte(`"input_tokens":512`), 1)
				case "reset with late cache charge":
					raw = bytes.Replace(raw, []byte(`"cache_creation_input_tokens":null`), []byte(`"cache_creation_input_tokens":8`), 1)
				case "conflicting tokens":
					raw = bytes.Replace(raw, []byte(`"input_tokens":256`), []byte(`"input_tokens":256,"input_tokens":1`), 1)
				case "unknown cache tariff":
					raw = bytes.Replace(raw, []byte(`"input_tokens":256`), []byte(`"input_tokens":256,"cache_creation_input_tokens":8`), 1)
				}
				var body io.Reader = bytes.NewReader(raw)
				if tc == "reset after receipt" || tc == "reset before receipt" || tc == "reset with late cache charge" {
					body = io.MultiReader(body, iotest.ErrReader(io.ErrUnexpectedEOF))
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(body), Request: r}, nil
			})
			var res providers.Result
			var err error
			func() {
				if tc == "panic" {
					defer func() {
						if recover() == nil {
							t.Error("expected transport interruption")
						}
					}()
				}
				res, err = providers.Stream(ctx, s.AI, route, agents.Prompt{Purpose: "chat", Messages: []agents.AgentV2Message{{Role: "user", Content: "check"}}}, agents.Callbacks{})
			}()
			wantIO, wantFinish := 1, 1
			if tc == "denied" {
				wantIO, wantFinish = 0, 0
			}
			if tc == "provider refusal" || tc == "cancel during hold" {
				wantIO = 0
			}
			if attempted != wantIO || finished != wantFinish || bound <= 0 {
				t.Fatalf("sent=%d finished=%d bound=%d", attempted, finished, bound)
			}
			switch tc {
			case "reset after receipt":
				expected, known := s.AI.EstimateCost(a.Provider, a.Model, 256, 0, 128)
				if !known || !confirmed || actual != expected || actual >= bound || err == nil || err.Error() != "provider response unavailable" || res.Text != "" || len(res.ToolCalls) != 0 {
					t.Fatalf("confirmed=%v actual=%d expected=%d err=%v", confirmed, actual, expected, err)
				}
			case "success", "receipt fault":
				if !confirmed || actual <= 0 || actual >= bound || (tc == "success" && (err != nil || actual != res.CostMicroUSD)) || (tc == "receipt fault" && (err == nil || res.Text != "")) {
					t.Fatalf("confirmed=%v actual=%d bound=%d err=%v", confirmed, actual, bound, err)
				}
			case "provider refusal", "cancel during hold":
				if !confirmed || actual != 0 || err == nil {
					t.Fatal("local refusal kept task charge")
				}
			default:
				if confirmed || actual != 0 || tc != "panic" && err == nil {
					t.Fatalf("unverified result released spending capacity: confirmed=%v cost=%d bound=%d", confirmed, actual, bound)
				}
			}
		})
	}
}

func TestUncappedBillingEvidence(t *testing.T) {
	for _, purpose := range []string{"chat", "governor"} {
		t.Run(purpose, func(t *testing.T) {
			s := fixtureStore(t)
			a := addNativeAccount(t, s, "anthropic", true)
			approvePrivacy(t, s, providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: purpose, Mode: "redacted"})
			target := providers.Route{Ref: a.Ref, Provider: a.Provider, AuthMethod: a.AuthMethod, Model: a.Model}
			body := nativeStreamBytes(t, a.Provider, a.Model)
			var attempts int
			s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
			})
			for _, tc := range []string{"anonymous", "wrong model", "verified"} {
				body = nativeStreamBytes(t, a.Provider, a.Model)
				switch tc {
				case "anonymous":
					body = bytes.Replace(body, []byte(`"id":"fixture-anthropic",`), nil, 1)
				case "wrong model":
					body = bytes.ReplaceAll(body, []byte(providers.ProviderRemoteModel(a.Provider, a.Model)), []byte("other-model"))
				}
				var delivered int
				res, err := providers.Stream(t.Context(), s.AI, target, agents.Prompt{Purpose: purpose, Messages: []agents.AgentV2Message{{Role: "user", Content: "Synthetic evidence"}}}, agents.Callbacks{OnTextDelta: func(text string) { delivered += len(text) }})
				if tc == "verified" {
					if err != nil || res.CostMicroUSD != 90 || delivered == 0 {
						t.Errorf("verified receipt cost=%d delivery=%d err=%v", res.CostMicroUSD, delivered, err)
					}
				} else if res.CostMicroUSD != 0 || (purpose == "governor" && (!errors.Is(err, permissions.ErrPaidAttemptUnresolved) || delivered != 0 || res.Text != "")) || (purpose == "chat" && (err != nil || delivered == 0)) {
					t.Errorf("%s cost=%d delivery=%d err=%v", tc, res.CostMicroUSD, delivered, err)
				}
			}
			cold := providers.NewQuotaBook(s.dir, time.Hour)
			defer cold.Close()
			rules, err := cold.ListServiceQuotas(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rules {
				if r.ServiceID == a.Provider && r.HeldRequestsMonth == 2 && r.HeldMonthMicroUSD == 204096 && r.SpentMonthUSD == 0.204186 && attempts == 3 {
					return
				}
			}
			t.Fatal("expected two holds and one confirmed receipt after restart")
		})
	}
}

func TestPaidWorkflowInterruptedReceipt(t *testing.T) {
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", true)
	approvePrivacy(t, s, providers.Disclosure{Ref: a.Ref, Model: a.Model, Purpose: "governor", Mode: "redacted"})
	var attempts int
	s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		attempts++
		body := nativeStreamBytes(t, a.Provider, a.Model)
		if attempts == 1 {
			body, _, _ = bytes.Cut(body, []byte("event: message_stop"))
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(io.MultiReader(bytes.NewReader(body), iotest.ErrReader(io.ErrUnexpectedEOF))), Request: r}, nil
	})
	for i, want := range []int64{0, 90} {
		result, err := s.AI.EvaluateWorkflow(t.Context(), a.Ref, a.Model, "Check the fixture", "Synthetic")
		if !errors.Is(err, permissions.ErrPaidAttemptUnresolved) || result != (providers.AITaskResult{CostMicroUSD: want}) || attempts != i+1 {
			t.Fatalf("attempts=%d returned cost=%d want=%d err=%v", attempts, result.CostMicroUSD, want, err)
		}
	}
}

// A local classification fallback cannot settle a request whose reply was lost.
// Chat approval also cannot grant classification or authorize another route.
func TestClassificationFallbackRetainsProviderHold(t *testing.T) {
	for _, id := range []string{"openai", "anthropic", "xai", "google", "openrouter", "qwen", "moonshot-intl", "opencode"} {
		t.Run(id, func(t *testing.T) {
			s := fixtureStore(t)
			a := addNativeAccount(t, s, id, true)
			model := providers.RegistryForProvider(id).Models[0].ID
			route, _ := providers.ProviderDefinitionFor(id)
			if _, err := s.Quotas.UpsertServiceQuota(t.Context(), ServiceQuotaRule{ServiceID: id, MaxRequestsPerMin: 1}); err != nil {
				t.Fatal(err)
			}
			calls := 0
			s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != route.Host {
					t.Errorf("unexpected route %q", r.URL.Host)
				}
				return nil, io.ErrUnexpectedEOF
			})
			req := decision.EvaluateRequest{ProviderAccountRef: a.Ref, Provider: id, Model: model, State: "BTC breakout", Questions: map[string]decision.QuestionSpec{"q": {Type: decision.TypeNoul, Instructions: "Rate 0..1."}}}
			check := func(want int) {
				t.Helper()
				result, err := s.AI.ClassifyWithAI(t.Context(), req)
				if err != nil || !result.Fallback || result.Provider != "deterministic-fallback" || calls != want {
					t.Fatalf("fallback=%v calls=%d want=%d err=%v", result.Fallback, calls, want, err)
				}
			}
			d := providers.Disclosure{Ref: a.Ref, Model: model, Purpose: "chat", Mode: "redacted"}
			approvePrivacy(t, s, d)
			check(0)
			d.Purpose = "classify"
			approvePrivacy(t, s, d)
			req.Provider = "local"
			check(0) // even with a free slot, the pinned account must match
			req.Provider = id
			check(1)
			check(1) // the first attempt consumed the only slot
			cold := providers.NewQuotaBook(s.dir, time.Hour)
			defer cold.Close()
			rules, err := cold.ListServiceQuotas(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rules {
				if r.ServiceID != id {
					continue
				}
				if r.HeldRequestsMonth != 1 || r.RequestsToday != 1 || r.PricedHoldsMonth > 1 || (r.PricedHoldsMonth == 1) != (r.HeldMonthMicroUSD > 0) {
					t.Fatalf("unexpected reservation: %d requests, %d held, %d priced", r.RequestsToday, r.HeldRequestsMonth, r.PricedHoldsMonth)
				}
				return
			}
			t.Fatal("missing provider evidence")
		})
	}
}

// A separately approved key for the same brand must not rescue a lost subscription.
func TestClassificationMixedAccountCancellation(t *testing.T) {
	s := fixtureStore(t)
	plan := completeSignInFixture(t, s, true)
	paid := addNativeAccount(t, s, "openai", true)
	model := providers.RegistryForProvider("openai").Models[0].ID
	approvePrivacy(t, s, providers.Disclosure{Ref: paid.Ref, Model: model, Purpose: "classify", Mode: "redacted"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		cancel()
		return nil, context.Canceled
	})
	req := decision.EvaluateRequest{Provider: "openai", Model: model, State: "BTC breakout", Questions: map[string]decision.QuestionSpec{"q": {Type: decision.TypeNoul, Instructions: "Rate 0..1."}}}
	refuse := func(ref string) {
		t.Helper()
		req.ProviderAccountRef = ref
		got, err := s.AI.ClassifyWithAI(t.Context(), req)
		if err != nil || !got.Fallback || got.Provider != "deterministic-fallback" || calls.Load() != 0 {
			t.Fatalf("unexpected remote selection: fallback=%v calls=%d err=%v", got.Fallback, calls.Load(), err)
		}
	}
	refuse("")
	refuse(plan.Ref)
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-disconnect", Ref: plan.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	refuse(plan.Ref)
	refuse("")
	req.ProviderAccountRef = paid.Ref
	got, err := s.AI.ClassifyWithAI(ctx, req)
	if !errors.Is(err, context.Canceled) || got.Fallback || calls.Load() != 1 {
		t.Fatalf("cancel after dispatch: fallback=%v calls=%d err=%v", got.Fallback, calls.Load(), err)
	}
	if _, err := s.AI.ClassifyWithAI(ctx, req); !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatal("cancelled request dispatched again")
	}
	cold := providers.NewQuotaBook(s.dir, time.Hour)
	defer cold.Close()
	rules, err := cold.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.ServiceID == "openai" {
			if r.RequestsToday != 1 || r.HeldRequestsMonth != 1 {
				t.Fatalf("cancelled dispatch: %d requests, %d holds", r.RequestsToday, r.HeldRequestsMonth)
			}
			return
		}
	}
	t.Fatal("missing paid attempt evidence")
}
