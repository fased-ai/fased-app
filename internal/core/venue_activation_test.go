package core

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestVenueLiveActivationFailure(t *testing.T) {
	for _, mode := range []string{"unavailable", "write-failure", "already-enabled", "missing-key", "unmanaged", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			s := fixtureStore(t)
			s.providerFixture = false
			ts, token, csrf := startV2HTTPTestServer(t, s)
			const pass = "PR6A-Owner-Pass!2026"
			if code, _ := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": pass}); code != 200 {
				t.Fatal(code)
			}
			ctx := t.Context()
			acct, err := tradeexec.EnrollAccount(ctx, &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{
				Name: "Activation", AccountType: "hyperliquid_api", Venue: "hyperliquid", Network: "mainnet",
				MainAddress:      "0x1111111111111111111111111111111111111111",
				GenerateAgentKey: mode != "unmanaged",
				Policy:           VenueAccountPolicy{ApprovalMode: "bounded_auto", MaxOrderUSD: 200, MaxDailyVolumeUSD: 1000, MaxDailyLossUSD: 500, MaxLeverage: 5, MarginMode: "isolated"},
			})
			if err != nil {
				t.Fatal(err)
			}
			rec, err := s.accounts.Lookup(acct.ID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "missing-key" {
				rec.ID = "missing"
			}
			// Fault only the account directory. The isolated signer remains writable.
			dir := t.TempDir()
			s.accounts = tradeaccounts.OpenBook(dir)
			if err := s.accounts.Add(rec); err != nil {
				t.Fatal(err)
			}
			signer, err := s.custodyBackend()
			if err != nil {
				t.Fatal(err)
			}
			prior := mode == "already-enabled" || mode == "interrupted"
			if _, err = signer.SetMainnetLiveEnabled(ctx, prior, "owner"); err != nil {
				t.Fatal(err)
			}
			step := mintPR5G1StepUp(t, ts.URL, token, csrf, pass, "custody-mainnet-toggle", "*", "")
			if mode == "interrupted" {
				func() {
					defer func() {
						if recover() != "stopped" {
							t.Fatal("activation never staged")
						}
					}()
					_, _ = s.accounts.SetLive(rec.VenueAccountPublic, true, func() error { panic("stopped") })
				}()
				s.accounts = tradeaccounts.OpenBook(dir)
			} else if mode == "unavailable" {
				s.ConfigureCustodyUnavailable("offline")
			} else if mode == "write-failure" || mode == "already-enabled" {
				if err = os.Chmod(dir, 0500); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(dir, 0700)
			}
			code, body := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/venues/"+rec.ID+"/live-trading", ts.URL, token, csrf, step, map[string]any{"enabled": true})
			if code < 400 || (mode == "interrupted" && code != http.StatusConflict) {
				t.Errorf("activation unexpectedly returned %d", code)
			}
			if mode == "write-failure" || mode == "already-enabled" {
				if !strings.Contains(string(body), "permission denied") {
					t.Fatalf("did not reach account write: %d %s", code, body)
				}
			}
			sec, err := signer.SecurityStatus(ctx)
			if err != nil || sec.MainnetLiveEnabled != prior {
				t.Errorf("signer changed despite failed account activation: enabled=%v err=%v", sec.MainnetLiveEnabled, err)
			}
			after, err := tradeaccounts.OpenBook(dir).Lookup(rec.ID)
			if err != nil || after.CheckLiveEnabled() == nil {
				t.Errorf("expected disabled account after reopen, err=%v", err)
			}
		})
	}
}

// If acknowledgement cannot be persisted, global status is not evidence
// that an account is allowed to trade. Recovery must never replay a toggle.
func TestVenueActivationAfterSignerWrite(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	a, err := tradeexec.EnrollAccount(ctx, &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{
		Name: "Recovery", Venue: "lighter", Network: "mainnet", LighterAccountIndex: 7, GenerateAgentKey: true,
		MainAddress: "0x3333333333333333333333333333333333333333",
	})
	if err != nil {
		t.Fatal(err)
	}
	signer, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	dir := s.dir
	defer os.Chmod(dir, 0700)
	calls := 0
	_, err = s.accounts.SetLive(a, true, func() error {
		calls++
		status, e := signer.SetMainnetLiveEnabled(ctx, true, "owner")
		if e != nil || !status.MainnetLiveEnabled {
			t.Fatal("signer did not commit", e)
		}
		if e = os.Chmod(dir, 0500); e != nil {
			t.Fatal(e)
		}
		return nil
	})
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(err, tradeaccounts.ErrPending) || calls != 1 {
		t.Fatal("lost interrupted state", err, calls)
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	fresh := reopenFixtureStore(t, dir)
	if _, e := fresh.accounts.Lookup(a.ID); !errors.Is(e, tradeaccounts.ErrPending) {
		t.Fatal("pending grant visible", e)
	}
	if e := fresh.recoverVenueAccounts(ctx, ""); e != nil {
		t.Fatal(e)
	}
	if e := fresh.recoverVenueAccounts(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	r, e := fresh.accounts.Lookup(a.ID)
	if e != nil || r.CheckLiveEnabled() == nil {
		t.Fatal("recovered unconfirmed grant", e)
	}
	if fresh.custodySvc != nil {
		t.Fatal("recovery opened signer")
	}
	reopened, e := fresh.custodyBackend()
	if e != nil {
		t.Fatal(e)
	}
	status, e := reopened.SecurityStatus(ctx)
	if e != nil || !status.MainnetLiveEnabled {
		t.Fatal("recovery rewrote shared owner setting", e)
	}
}

// Simulate cancellation after the signer persisted its setting but before
// the host received its reply. The signer setting is not an account grant.
type canceledVenueSigner struct {
	custody.Backend
	cancel context.CancelFunc
	writes int
}

func (s *canceledVenueSigner) SetMainnetLiveEnabled(ctx context.Context, on bool, actor string) (custody.SecurityStatus, error) {
	s.writes++
	sec, err := s.Backend.SetMainnetLiveEnabled(ctx, on, actor)
	s.cancel()
	return sec, err
}

func TestH5CanceledSignerReply(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	a, err := tradeexec.EnrollAccount(ctx, &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{Name: "Canceled", Venue: "lighter", Network: "mainnet", LighterAccountIndex: 7, GenerateAgentKey: true, MainAddress: "0x3333333333333333333333333333333333333333"})
	if err != nil {
		t.Fatal(err)
	}
	backend, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	req, cancel := context.WithCancel(ctx)
	defer cancel()
	signer := &canceledVenueSigner{Backend: backend, cancel: cancel}
	_, err = s.accounts.SetLive(a, true, func() error {
		_, _, err := s.mainnetStatus(req, signer, new(true))
		return err
	})
	if !errors.Is(err, context.Canceled) || signer.writes != 1 || s.signerMainnetLive {
		t.Errorf("canceled reply: %v, writes %d, cached live %v", err, signer.writes, s.signerMainnetLive)
	}
	dir := s.dir
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := reopenFixtureStore(t, dir)
	if err = fresh.recoverVenueAccounts(ctx, ""); err != nil {
		t.Fatal(err)
	}
	rec, err := fresh.accounts.Lookup(a.ID)
	if err != nil || rec.CheckLiveEnabled() == nil {
		t.Fatalf("canceled account enabled after restart: %v", err)
	}
	svc, err := fresh.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	sec, err := svc.SecurityStatus(ctx)
	if err != nil || !sec.MainnetLiveEnabled {
		t.Fatalf("lost independent signer setting: %v", err)
	}
}

func TestH5VenueMutationAdmission(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "example", Venue: "hyperliquid", AccountType: "hyperliquid_api", Network: "testnet", Name: "original"}}
	if err := s.accounts.Add(rec); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/v1/wallets/venues/example"
	for _, tc := range []struct {
		method string
		body   map[string]any
		want   int
	}{
		{"GET", nil, 405}, {"PUT", map[string]any{"name": "wrong"}, 405}, {"PATCH", map[string]any{}, 400},
		{"PATCH", map[string]any{"label": "ignored", "name": "approved", "policy": map[string]any{"maxOrderUsd": 25}, "builderFeeApproved": true}, 400},
		{"PATCH", map[string]any{"name": "approved", "policy": map[string]any{"maxOrderUsd": 25}}, 200},
		{"PATCH", map[string]any{"name": " ", "label": "ignored", "builderFeeApproved": false}, 400},
	} {
		code, _ := doPR5G1Req(t, tc.method, url, ts.URL, token, csrf, "", tc.body)
		if code != tc.want {
			t.Fatalf("%s: got %d want %d", tc.method, code, tc.want)
		}
	}
	s.accounts.Invalidate()
	got, err := s.accounts.Lookup(rec.ID)
	if err != nil || got.Name != "approved" || got.BuilderFeeApproved || got.Policy.MaxOrderUSD != 25 {
		t.Fatalf("inconsistent policy and consent %v", err)
	}
	if code, _ := doPR5G1Req(t, "DELETE", url, ts.URL, token, "", "", nil); code != 403 {
		t.Fatalf("missing CSRF: %d", code)
	}
	if code, _ := doPR5G1Req(t, "DELETE", url, ts.URL, token, csrf, "", nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := doPR5G1Req(t, "DELETE", url, ts.URL, token, csrf, "", nil); code != 404 {
		t.Fatalf("delete replay: %d", code)
	}
}
