package core

import (
	"context"
	"os"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// Fail only the metadata commit after a successful isolated custody operation.
type accountWriteFault struct {
	custody.Backend
	after func()
}

func (f accountWriteFault) UpdateHyperliquidAgentKeyPolicy(ctx context.Context, id string, p custody.HyperliquidKeyPolicyUpdateRequest) (custody.HyperliquidKeyPublic, error) {
	k, e := f.Backend.UpdateHyperliquidAgentKeyPolicy(ctx, id, p)
	if e == nil {
		f.after()
	}
	return k, e
}
func (f accountWriteFault) UpdateLighterAPIKeyPolicy(ctx context.Context, id string, p custody.LighterKeyPolicyUpdateRequest) (custody.LighterKeyPublic, error) {
	k, e := f.Backend.UpdateLighterAPIKeyPolicy(ctx, id, p)
	if e == nil {
		f.after()
	}
	return k, e
}
func (f accountWriteFault) DeleteHyperliquidAgentKey(ctx context.Context, id string) (bool, error) {
	ok, e := f.Backend.DeleteHyperliquidAgentKey(ctx, id)
	if e == nil {
		f.after()
	}
	return ok, e
}
func (f accountWriteFault) DeleteLighterAPIKey(ctx context.Context, id string) (bool, error) {
	ok, e := f.Backend.DeleteLighterAPIKey(ctx, id)
	if e == nil {
		f.after()
	}
	return ok, e
}

func TestAccountSignerCommitFailure(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		for _, op := range []string{"policy", "delete"} {
			t.Run(venue+"/"+op, func(t *testing.T) {
				st := fixtureStore(t)
				ctx := t.Context()
				st.providerFixture = true
				a, err := tradeexec.EnrollAccount(ctx, &st.hl, &st.lt, tradeexec.CreateVenueAccountRequest{Name: "before", Venue: venue, Network: "testnet", MainAddress: "0x3333333333333333333333333333333333333333", LighterAccountIndex: 7, GenerateAgentKey: true})
				if err != nil {
					t.Fatal(err)
				}
				r, err := st.accounts.Lookup(a.ID)
				if err != nil {
					t.Fatal(err)
				}
				cs, err := st.custodyBackend()
				if err != nil {
					t.Fatal(err)
				}
				writes := 0
				f := accountWriteFault{cs, func() {
					writes++
					if err := os.Chmod(st.dir, 0500); err != nil {
						t.Fatal(err)
					}
				}}
				defer os.Chmod(st.dir, 0700)
				st.execution.CustodyBackend = func() (custody.Backend, error) { return f, nil }
				if op == "policy" {
					pol := r.Policy
					pol.Frozen = true
					pol.AllowedPairs = []string{"BTC-PERP", "SOL"}
					_, err = st.UpdateVenueAccountPolicy(ctx, r, pol, new(true), new("after"))
				} else {
					err = st.DeleteVenueAccount(ctx, a.ID)
				}
				if e := os.Chmod(st.dir, 0700); e != nil {
					t.Fatal(e)
				}
				if writes != 1 || err == nil {
					t.Fatalf("expected a signer write then local failure, writes=%d err=%v", writes, err)
				}
				reopened := tradeaccounts.OpenBook(st.dir)
				if _, e := reopened.Lookup(a.ID); e == nil {
					t.Fatal("stale account usable after signer success and failed local commit")
				}
				st.accounts = reopened
				if e := st.recoverVenueAccounts(ctx, ""); e != nil {
					t.Fatal("recovery", e)
				}
				st.accounts = tradeaccounts.OpenBook(st.dir)
				if e := st.recoverVenueAccounts(ctx, a.ID); e != nil || writes != 1 {
					t.Fatal("replayed signer mutation", e, writes)
				}
				rows, e := st.accounts.List()
				if e != nil {
					t.Fatal(e)
				}
				if op == "delete" {
					if len(rows) != 0 {
						t.Fatal("deleted account resurrected")
					}
				} else {
					got, e := st.accounts.Lookup(a.ID)
					if e != nil || !got.Policy.Frozen || got.Name != "after" || !got.BuilderFeeApproved || len(got.Policy.AllowedPairs) != 2 {
						t.Fatal("policy recovery lost edits", e)
					}
				}
			})
		}
	}
}

func TestAccountSignerRetryDoesNotResend(t *testing.T) {
	st := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, st)
	a, err := tradeexec.EnrollAccount(t.Context(), &st.hl, &st.lt, tradeexec.CreateVenueAccountRequest{Name: "retry", Venue: "lighter", Network: "testnet", LighterAccountIndex: 7, GenerateAgentKey: true})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := st.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	f := accountWriteFault{cs, func() {
		writes++
		if writes == 1 {
			panic("interrupt")
		}
	}}
	st.execution.CustodyBackend = func() (custody.Backend, error) { return f, nil }
	r, err := st.accounts.Lookup(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	pol := r.Policy
	pol.Frozen = true
	func() {
		defer func() {
			if recover() != "interrupt" {
				t.Fatal("did not interrupt after signer commit")
			}
		}()
		_, _ = st.UpdateVenueAccountPolicy(t.Context(), r, pol, nil, nil)
	}()
	resp := doV2JSONRequest(t, "PATCH", ts.URL+"/api/v1/wallets/venues/"+a.ID, ts.URL, token, csrf, `{"policy":{"frozen":true}}`, "application/json")
	resp.Body.Close()
	got, err := st.accounts.Lookup(a.ID)
	if err != nil || !got.Policy.Frozen || writes != 1 || resp.StatusCode != 409 {
		t.Fatalf("retry must reconcile then require reload, writes=%d status=%d err=%v", writes, resp.StatusCode, err)
	}
}

func TestAccountSignerReplacementBeforeMutation(t *testing.T) {
	st := fixtureStore(t)
	ctx := t.Context()
	a, err := tradeexec.EnrollAccount(ctx, &st.hl, &st.lt, tradeexec.CreateVenueAccountRequest{Name: "replaced", Venue: "lighter", Network: "testnet", LighterAccountIndex: 7, GenerateAgentKey: true})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := st.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.DeleteLighterAPIKey(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	key, err := cs.GenerateLighterAPIKey(ctx, custody.LighterKeyRegisterRequest{AccountID: a.ID, Network: a.Network, L2AccountIndex: a.LighterAccountIndex, ApiKeyIndex: a.LighterApiKeyIndex})
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.accounts.Lookup(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	pol := r.Policy
	pol.Frozen = true
	if _, err := st.UpdateVenueAccountPolicy(ctx, r, pol, nil, nil); err == nil {
		t.Error("policy sent to replacement")
	}
	if err := st.DeleteVenueAccount(ctx, a.ID); err == nil {
		t.Error("replacement key deleted")
	}
	keys, err := cs.ListLighterAPIKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].PublicKeyHex != key.PublicKeyHex || keys[0].Frozen {
		t.Fatal("replacement changed", err)
	}
}
