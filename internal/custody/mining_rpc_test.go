package custody

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

type miningTestTransport func(*http.Request) (*http.Response, error)

func (fn miningTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestMiningRPCSignerLimitAndMeter(t *testing.T) {
	for _, want := range []int64{0, 1} {
		finished := 0
		ctx := WithMiningRPC(t.Context(), func(string, int64) (MiningRPCBudget, func(MiningRPCUsage), error) {
			return MiningRPCBudget{Credits: 1, Attempts: 2}, func(usage MiningRPCUsage) {
				used := usage.Credits
				finished++
				if want > 0 && (!usage.BreakdownKnown || usage.HeliusAttempts != 0 || usage.Retries != 0) {
					t.Errorf("bad provider diagnostics: %+v", usage)
				}
				if used != want {
					t.Errorf("charged %d want %d", used, want)
				}
			}, nil
		})
		client := SocketClient{client: &http.Client{Transport: miningTestTransport(func(r *http.Request) (*http.Response, error) {
			limit, err := strconv.ParseInt(r.Header.Get("X-Fased-Mining-Credit-Limit"), 10, 64)
			if err != nil || limit != 1 || r.Header.Get("X-Fased-Mining-Request-Limit") != "2" {
				t.Fatalf("missing signer limit: %d %v", limit, err)
			}
			server, scope := withRPCRuntime(t.Context(), nil)
			scope.limit = limit
			if want != 0 {
				call := func() error {
					return recordRPCUsageFromContext(server, "https://example.com", "getMultipleAccounts", []any{})
				}
				if call() != nil || call() == nil {
					t.Fatal("signer failed to stop at the credit ceiling")
				}
			}
			rec := httptest.NewRecorder()
			writer := rpcMeterResponseWriter{ResponseWriter: rec, scope: scope}
			writer.WriteHeader(http.StatusOK)
			return rec.Result(), nil
		})}}
		if err := client.do(ctx, http.MethodPost, "/v1/wallets/test/rpc-accounts", nil, nil); err != nil || finished != 1 {
			t.Fatalf("finish count=%d err=%v", finished, err)
		}
	}
}

func TestMiningAccountReadBackupBudget(t *testing.T) {
	for _, fault := range []string{"stall", "throttle", "quota", "rpm", "cancel"} {
		t.Run(fault, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 800*time.Millisecond)
			defer cancel()
			ctx, meter := withRPCRuntime(ctx, nil)
			if fault == "rpm" {
				meter.attemptLimit = 1
			}
			if fault == "quota" {
				meter.limit = 1
			}
			var primary, backup int
			s := &Service{cfg: Config{RPCTransport: miningTestTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "a.invalid":
					primary++
					if fault == "cancel" {
						cancel()
					}
					if fault == "stall" || fault == "cancel" {
						<-r.Context().Done()
						return nil, r.Context().Err()
					}
					return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"10"}}, Body: http.NoBody}, nil
				case "b.invalid":
					backup++
					if ctx.Err() != nil {
						t.Fatal("called backup after cancellation")
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"context":{"slot":101},"value":[null]}}`))}, nil
				default:
					t.Fatal("unconfigured provider")
					return nil, nil
				}
			})}}
			res, err := s.readAccountsSlicedViaCreds(ctx, []string{SolanaSystemProgram}, 0, 45, "devnet", "https://a.invalid", sealedRPCPayload{PrimaryURL: "https://a.invalid", FallbackURL: "https://b.invalid/private?api-key=test"})
			if fault == "quota" || fault == "rpm" || fault == "cancel" {
				if err == nil || backup != 0 || meter.credits.Load() != 1 || meter.attempts.Load() != 1 {
					t.Fatalf("unexpected retry: backup=%d err=%v", backup, err)
				}
				return
			}
			if err != nil || primary != 1 || backup != 1 || res.RPCHost != "https://b.invalid" || res.ContextSlot != 101 || meter.credits.Load() != 2 {
				t.Fatalf("recovery failed: primary=%d backup=%d credits=%d slot=%d hostOK=%v err=%v", primary, backup, meter.credits.Load(), res.ContextSlot, res.RPCHost == "https://b.invalid", err)
			}
		})
	}
}

func TestMiningHistoricalCreditWeights(t *testing.T) {
	for method, want := range map[string]int64{"getTransaction": 1, "getSignaturesForAddress": 1, "getSignatureStatuses": 1, "getBlock": 1, "getBlockTime": 1, "getProgramAccounts": 10, "getProgramAccountsV2": 1, "getAssetsByOwner": 10} {
		if got := ClassifyHeliusCredits(method, []any{[]string{"test"}, map[string]any{"searchTransactionHistory": true}}); got != want {
			t.Errorf("%s: charged %d want %d", method, got, want)
		}
	}
}

func TestMixedProviderMeter(t *testing.T) {
	ctx, scope := withRPCRuntime(t.Context(), nil)
	for _, url := range []string{"https://devnet.helius-rpc.com", "https://api.devnet.solana.com"} {
		if err := recordRPCUsageFromContext(ctx, url, "getMultipleAccounts", nil); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	writer := rpcMeterResponseWriter{ResponseWriter: rec, scope: scope}
	writer.WriteHeader(http.StatusOK)
	if rec.Header().Get("X-Fased-RPC-Helius-Credits") != "1" || rec.Header().Get("X-Fased-RPC-Attempts") != "2" || rec.Header().Get("X-Fased-RPC-Credits") != "2" {
		t.Fatal("cannot distinguish primary and backup usage")
	}
}

func TestSustainedMiningFailoverBudget(t *testing.T) {
	ctx, meter := withRPCRuntime(t.Context(), nil)
	// Each logical read incurs one throttled Helius call and one public read.
	// One last credit permits a primary attempt but must prevent the backup.
	meter.limit = 401
	var primary, backup int
	s := &Service{cfg: Config{RPCTransport: miningTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "devnet.helius-rpc.com":
			primary++
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"10"}}, Body: http.NoBody}, nil
		case "api.devnet.solana.com":
			backup++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"context":{"slot":101},"value":[null]}}`))}, nil
		default:
			t.Fatalf("unexpected endpoint")
			return nil, nil
		}
	})}}
	creds := sealedRPCPayload{PrimaryURL: "https://devnet.helius-rpc.com", FallbackURL: "https://api.devnet.solana.com"}
	for i := 0; i < 204; i++ {
		res, err := s.readAccountsSlicedViaCreds(ctx, []string{SolanaSystemProgram}, 0, 45, "devnet", creds.PrimaryURL, creds)
		if i < 200 && (err != nil || res.ContextSlot != 101 || res.RPCHost != creds.FallbackURL) {
			t.Fatalf("read %d failed: %v", i, err)
		}
		if i >= 200 && err == nil {
			t.Fatalf("read %d exceeded cap", i)
		}
	}
	rec := httptest.NewRecorder()
	writer := rpcMeterResponseWriter{ResponseWriter: rec, scope: meter}
	writer.WriteHeader(http.StatusOK)
	if rec.Header().Get("X-Fased-RPC-Helius-Attempts") != "201" || rec.Header().Get("X-Fased-RPC-Retries") != "0" || primary != 201 || backup != 200 || rec.Header().Get("X-Fased-RPC-Helius-Credits") != "201" || rec.Header().Get("X-Fased-RPC-Attempts") != "401" || rec.Header().Get("X-Fased-RPC-Credits") != "401" {
		t.Fatalf("primary=%d backup=%d meter=%v", primary, backup, rec.Header())
	}
}

func TestMiningSimulationBudgetAndRejection(t *testing.T) {
	for _, fault := range []string{"credit", "attempt", "cancel", "preflight", "invalid", "throttle"} {
		t.Run(fault, func(t *testing.T) {
			base, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, meter := withRPCRuntime(context.WithValue(base, miningReviewKey{}, true), nil)
			if fault == "credit" {
				meter.limit = 1
			}
			if fault == "attempt" {
				meter.attemptLimit = 1
			}
			calls := 0
			transport := miningTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) > 4*time.Second {
					t.Fatal("missing mining review RPC deadline")
				}
				body := `{"result":{"value":{"err":null}}}`
				if r.URL.Host == "primary.invalid" {
					switch fault {
					case "cancel":
						cancel()
						return nil, context.Canceled
					case "preflight":
						body = `{"error":{"code":-32002,"message":"rejected"}}`
					case "invalid":
						body = `{"result":{"value":{}}}`
					default:
						return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"10"}}, Body: http.NoBody}, nil
					}
				} else if r.URL.Host != "backup.invalid" {
					t.Fatal("unconfigured provider")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			creds := sealedRPCPayload{PrimaryURL: "https://primary.invalid", FallbackURL: "https://backup.invalid"}
			ok, _ := simulateMiningReview(ctx, transport, creds, []byte{1})
			want := 1
			if fault == "throttle" || fault == "invalid" {
				want = 2
			}
			if ok != (want == 2) || calls != want || meter.attempts.Load() != int64(want) || meter.credits.Load() != int64(want) {
				t.Fatalf("ok=%v calls=%d attempts=%d credits=%d", ok, calls, meter.attempts.Load(), meter.credits.Load())
			}
		})
	}
}

func TestMiningAccountBatchDistinguishesAbsentFromUnknown(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
	}{{"[null,null]", true}, {"[null]", false}, {"[null,{}]", false}} {
		transport := miningTestTransport(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"context":{"slot":11},"value":` + tc.value + `}}`))}, nil
		})
		_, _, _, _, _, err := fetchMultipleAccountsSlicedWithSlotExecRPC(t.Context(), transport, "https://devnet.helius.test", []string{"wallet", "stake"}, -1, 0)
		if (err == nil) != tc.valid {
			t.Errorf("batch %s: %v", tc.value, err)
		}
	}
}

func TestMiningSignerOptionalBreakdown(t *testing.T) {
	for _, tc := range []struct {
		helius, retries string
		known           bool
	}{
		{"", "", false}, {"3", "0", false}, {"1", "2", false}, {"1", "-1", false}, {"1", "0", true},
	} {
		var got MiningRPCUsage
		ctx := WithMiningRPC(t.Context(), func(string, int64) (MiningRPCBudget, func(MiningRPCUsage), error) {
			return MiningRPCBudget{}, func(u MiningRPCUsage) { got = u }, nil
		})
		client := SocketClient{client: &http.Client{Transport: miningTestTransport(func(*http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			for name, value := range map[string]string{"Credits": "11", "Attempts": "2", "Helius-Credits": "10", "Helius-Attempts": tc.helius, "Retries": tc.retries} {
				if value != "" {
					rec.Header().Set("X-Fased-RPC-"+name, value)
				}
			}
			return rec.Result(), nil
		})}}
		if err := client.do(ctx, http.MethodPost, "/v1/wallets/test/rpc-accounts", nil, nil); err != nil {
			t.Fatal(err)
		}
		if got.Credits != 11 || got.HeliusCredits != 10 || got.Attempts != 2 || got.BreakdownKnown != tc.known {
			t.Fatalf("%+v: %+v", tc, got)
		}
	}
}

func TestMiningObservedSlotHint(t *testing.T) {
	transport := miningTestTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":[{"slot":123,"confirmationStatus":"confirmed","err":null},{"slot":124,"confirmationStatus":"processed","err":null},{"slot":125,"confirmationStatus":"finalized","err":"failed"}]}}`))}, nil
	})
	got, err := checkSignatureStatusesBatchRPC(t.Context(), transport, "https://api.devnet.solana.com", []string{"a", "b", "c"}, false)
	if err != nil || len(got) != 3 || got[0].Slot != 123 || got[1].Slot != 0 || got[2].Slot != 0 {
		t.Fatal(got, err)
	}
}
