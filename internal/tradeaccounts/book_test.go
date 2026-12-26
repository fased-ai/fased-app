package tradeaccounts

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
)

func fixtureRecord() Record {
	return Record{VenueAccountPublic: VenueAccountPublic{ID: "id", Venue: "lighter", AccountType: "lighter_api", Network: "testnet", LighterAccountIndex: 7, LighterApiKeyIndex: 2, LighterPublicKeyHex: "test", CustodyV2Managed: true, Policy: VenueAccountPolicy{AllowTasks: true, AllowAgents: true}}}
}

func TestBookRestartConcurrencyAndFailedWrite(t *testing.T) {
	dir := t.TempDir()
	a, b := OpenBook(dir), OpenBook(dir)
	rec := fixtureRecord()
	rec.CustodyV2Managed = false
	if err := a.Add(rec); err != nil {
		t.Fatal(err)
	}
	if err := b.Add(rec); err == nil {
		t.Fatal("duplicate inserted")
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := a.Rename("id", "renamed"); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		pol := rec.Policy
		pol.Frozen = true
		if _, err := b.Policy(rec, pol, nil, nil, nil); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		for range 10 {
			a.Invalidate()
			if _, err := a.List(); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Wait()
	bad := rec.VenueAccountPublic
	bad.AccountValueUSD = math.NaN()
	if _, err := b.Balance(rec, bad); err == nil {
		t.Fatal("invalid balance persisted")
	}
	for _, view := range []*Book{a, b, OpenBook(dir)} {
		r, err := view.Lookup("venue:id")
		if err != nil || !r.Policy.Frozen || r.Name != "renamed" || r.AccountValueUSD != 0 {
			t.Fatal("lost update or leaked failed write", err)
		}
	}
	fi, err := os.Stat(a.path)
	if err != nil || fi.Mode().Perm()&0077 != 0 {
		t.Fatal("account file is not private", err)
	}
	// Fail after the temporary file was created, not just at serialization.
	blocked := OpenBook(t.TempDir())
	if err := os.Mkdir(blocked.path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := blocked.commit([]Record{rec}); err == nil {
		t.Fatal("replacement of directory succeeded")
	}
	files, err := os.ReadDir(filepath.Dir(blocked.path))
	if err != nil || len(files) != 1 {
		t.Fatal("failed write left a temporary file", err)
	}
}

func TestConnectionProbeBinding(t *testing.T) {
	dir := t.TempDir()
	b := OpenBook(dir)
	rec := fixtureRecord()
	if err := b.Add(rec); err != nil {
		t.Fatal(err)
	}
	calls := 0
	auth := func(context.Context, Record, int64) error { calls++; return errors.New("no signer") }
	balance := func(context.Context, Record) (VenueAccountPublic, error) {
		p := rec.VenueAccountPublic
		p.WithdrawalsEnabled = true
		return p, nil
	}
	if _, err := b.List(); err != nil || calls != 0 {
		t.Fatal("discovery side effect", err)
	}
	pub, probe, err := b.Probe(t.Context(), rec.ID, balance, auth)
	if err == nil || probe.OK || calls != 1 || pub.Policy.AllowAgents || pub.Policy.AllowTasks || pub.Policy.ApprovalMode != "manual_review" {
		t.Fatal("probe failed open")
	}
	if r, err := OpenBook(dir).Lookup(rec.ID); err != nil || r.LastTestedAt == 0 || r.LastConnectionOK || !r.WithdrawalsEnabled {
		t.Fatal("lost probe on restart", err)
	}
	replacement := rec
	replacement.Network = "mainnet"
	late := func(context.Context, Record) (VenueAccountPublic, error) {
		if err := b.commit(nil); err != nil {
			t.Fatal(err)
		}
		if err := b.Add(replacement); err != nil {
			t.Fatal(err)
		}
		return rec.VenueAccountPublic, nil
	}
	if _, p, err := b.Probe(t.Context(), rec.ID, late, auth); err == nil || p.OK {
		t.Fatal("late probe accepted")
	}
	if r, err := b.Lookup(rec.ID); err != nil || r.LastTestedAt != 0 || r.Network != "mainnet" {
		t.Fatal("late result persisted to replacement")
	}
	if calls != 1 {
		t.Fatal("replacement reached signer")
	}
}

func TestBookRejectsUnboundNetworkAndStaleKey(t *testing.T) {
	b := OpenBook(t.TempDir())
	r := fixtureRecord()
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	changed := r
	changed.LighterApiKeyIndex++
	if _, err := b.LighterFlags(changed, new(true), nil, nil, nil); err == nil {
		t.Error("stale key activated")
	}
	r.ID = "missing-network"
	r.Network = ""
	if err := b.Add(r); err == nil {
		t.Fatal("invalid network saved")
	}
}

func TestBookPolicyCannotOverwriteNewGrant(t *testing.T) {
	b := OpenBook(t.TempDir())
	r := fixtureRecord()
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	reduced := r.Policy
	reduced.AllowAgents = false
	if _, err := b.Policy(r, reduced, nil, nil, func(VenueAccountPolicy) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Policy(r, r.Policy, nil, nil, func(VenueAccountPolicy) error { t.Fatal("stale policy reached signer"); return nil }); err == nil {
		t.Error("stale grant overwrote revocation")
	}
	got, err := b.Lookup(r.ID)
	if err != nil || got.Policy.AllowAgents {
		t.Fatal("lost revocation", err)
	}
}

func TestConnectionProbeCancellationAndReplacement(t *testing.T) {
	for _, phase := range []string{"balance", "auth", "replacement"} {
		t.Run(phase, func(t *testing.T) {
			b := OpenBook(t.TempDir())
			r := fixtureRecord()
			if err := b.Add(r); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			_, probe, err := b.Probe(ctx, r.ID, func(context.Context, Record) (VenueAccountPublic, error) {
				if phase == "balance" {
					cancel()
				}
				if phase == "replacement" {
					if err := b.commit(nil); err != nil {
						t.Fatal(err)
					}
					replacement := r
					replacement.CreatedAt++
					if err := b.Add(replacement); err != nil {
						t.Fatal(err)
					}
				}
				return r.VenueAccountPublic, nil
			}, func(context.Context, Record, int64) error { calls++; cancel(); return nil })
			if err == nil || probe.OK || phase != "auth" && calls != 0 {
				t.Errorf("invalid probe result err=%v ok=%t auth=%d", err, probe.OK, calls)
			}
			got, err := b.Lookup(r.ID)
			if err != nil || got.LastTestedAt != 0 {
				t.Error("invalid probe changed connection status", err)
			}
		})
	}
}

func TestBookSameSizeReplacementAndSnapshot(t *testing.T) {
	b := OpenBook(t.TempDir())
	r := fixtureRecord()
	r.Name = "first"
	r.Policy.AllowedPairs = []string{"BTC"}
	r.Policy.LiveTradingEnabled = new(true)
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	list, err := b.List()
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	list[0].Policy.AllowedPairs[0] = "ETH"
	*list[0].Policy.LiveTradingEnabled = false
	got, err := b.Lookup(r.ID)
	if err != nil || got.Policy.AllowedPairs[0] != "BTC" || !*got.Policy.LiveTradingEnabled {
		t.Fatal("shared policy", err)
	}
	old, err := os.Stat(b.path)
	if err != nil {
		t.Fatal(err)
	}
	other := OpenBook(filepath.Join(filepath.Dir(b.path), "other"))
	if err := os.Mkdir(filepath.Dir(other.path), 0700); err != nil {
		t.Fatal(err)
	}
	r.Name = "other"
	if err := other.Add(r); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other.path, old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other.path, b.path); err != nil {
		t.Fatal(err)
	}
	if got, err = b.Lookup(r.ID); err != nil || got.Name != "other" {
		t.Fatal("stale account cache", err)
	}
}
func TestBookInvalidID(t *testing.T) {
	b := OpenBook(t.TempDir())
	for _, id := range []string{" id ", "venue:id", ""} {
		r := fixtureRecord()
		r.ID = id
		if err := b.Add(r); err == nil {
			t.Errorf("accepted ambiguous ID %q", id)
		}
		if err := writeAccountFile(b.path, []Record{r}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.List(); err == nil {
			t.Errorf("loaded ambiguous ID %q", id)
		}
		if err := writeAccountFile(b.path, []Record{}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBookConcurrentPolicyAndProbe(t *testing.T) {
	dir := t.TempDir()
	a, b := OpenBook(dir), OpenBook(dir)
	r := fixtureRecord()
	if err := a.Add(r); err != nil {
		t.Fatal(err)
	}
	syncCalled := false
	_, err := a.Policy(r, r.Policy, nil, nil, func(VenueAccountPolicy) error {
		if _, err := b.List(); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Policy(r, r.Policy, nil, nil, func(VenueAccountPolicy) error { syncCalled = true; return nil }); err == nil || syncCalled {
			t.Error("overlapping signer updates")
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
	balance := func(context.Context, Record) (VenueAccountPublic, error) { return r.VenueAccountPublic, nil }
	auth := func(context.Context, Record, int64) error { return nil }
	_, _, err = a.Probe(t.Context(), r.ID, func(ctx context.Context, rec Record) (VenueAccountPublic, error) {
		if _, _, err := b.Probe(ctx, "venue:"+r.ID, balance, auth); err == nil {
			t.Error("overlapping probe accepted")
		}
		return rec.VenueAccountPublic, nil
	}, auth)
	if err != nil {
		t.Fatal(err)
	}
	if _, p, err := b.Probe(t.Context(), r.ID, balance, auth); err != nil || !p.OK {
		t.Fatal("probe did not release", err)
	}
}

func TestBookStaleLiveToggle(t *testing.T) {
	b := OpenBook(t.TempDir())
	r := fixtureRecord()
	r.Network = "mainnet"
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetLive(r.VenueAccountPublic, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetLive(r.VenueAccountPublic, true, func() error { return nil }); err == nil {
		t.Fatal("stale toggle enabled mainnet")
	}
}

func TestBookSignerIntentBeforeEffect(t *testing.T) {
	dir := t.TempDir()
	b := OpenBook(dir)
	r := fixtureRecord()
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	called := false
	_, err := b.Policy(r, r.Policy, nil, nil, func(VenueAccountPolicy) error { called = true; return nil })
	if err == nil || called {
		t.Fatal("signer reached without durable intent")
	}
}

func TestBookInterruptedSignerChange(t *testing.T) {
	dir := t.TempDir()
	b := OpenBook(dir)
	r := fixtureRecord()
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	pol := r.Policy
	pol.Frozen = true
	_, err := b.Policy(r, pol, nil, nil, func(VenueAccountPolicy) error { return context.DeadlineExceeded })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	other := OpenBook(dir)
	if _, err := other.Lookup(r.ID); err == nil {
		t.Fatal("unknown signer result allowed after restart")
	}
	if _, err := other.Rename(r.ID, "bypass"); err == nil {
		t.Fatal("pending record editable")
	}
	if _, err := other.SetLive(r.VenueAccountPublic, true, func() error { return nil }); err == nil {
		t.Fatal("pending record activated")
	}
	if _, err := other.Policy(r, pol, nil, nil, func(VenueAccountPolicy) error { t.Fatal("blind replay"); return nil }); err == nil {
		t.Fatal("overwrote intent")
	}
	rows, err := other.List()
	if err != nil || len(rows) != 1 || !rows[0].Policy.Frozen || rows[0].HasCredentials {
		t.Fatal("pending discovery is unsafe", err)
	}
	r.ID = "unrelated"
	if err := other.Add(r); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Lookup(r.ID); err != nil {
		t.Fatal(err)
	}
}

func TestBookInPlaceRewrite(t *testing.T) {
	b := OpenBook(t.TempDir())
	r := fixtureRecord()
	r.Name = "first"
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Lookup(r.ID); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(b.path)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	rewrite := func(data []byte) {
		if err := os.WriteFile(b.path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(b.path, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	rewrite(bytes.Replace(raw, []byte("first"), []byte("other"), 1))
	if got, err := b.Lookup(r.ID); err != nil || got.Name != "other" {
		t.Error("served stale record", err)
	}
	raw[0] = '!'
	rewrite(raw)
	if _, err := b.List(); err == nil {
		t.Error("served cached record after corruption")
	}
}

func TestConnectionProbeForeignResult(t *testing.T) {
	b := OpenBook(t.TempDir())
	r := fixtureRecord()
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	wrong := r.VenueAccountPublic
	wrong.ID = "other"
	wrong.WithdrawalsEnabled = true
	wrong.AccountValueUSD = 999
	if _, err := b.Balance(r, wrong); err == nil {
		t.Error("accepted foreign balance")
	}
	_, p, err := b.Probe(t.Context(), r.ID, func(context.Context, Record) (VenueAccountPublic, error) { return wrong, errors.New("offline") }, nil)
	got, e := b.Lookup(r.ID)
	if err == nil || e != nil || p.OK || p.WithdrawalsDetected || p.EquityUSD != 0 || got.AccountValueUSD != 0 || got.WithdrawalsEnabled || !got.Policy.AllowTasks || got.LastTestedAt == 0 || got.LastConnectionOK {
		t.Fatal("foreign result affected account or hid failed probe", err, e)
	}
}

func TestBookMissingGrants(t *testing.T) {
	b := OpenBook(t.TempDir())
	if _, err := b.Facts(nil); err == nil {
		t.Error("unavailable grants treated as empty")
	}
	if facts, err := b.Facts(map[string]bool{}); err != nil || len(facts) != 0 {
		t.Error("valid empty list", err)
	}
}

func TestActivationRecovery(t *testing.T) {
	for _, mode := range []string{"success", "timeout", "interrupted", "replaced", "cleanup-failure", "no-confirmation", "testnet"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			b, other := OpenBook(dir), OpenBook(dir)
			r := fixtureRecord()
			if mode != "testnet" {
				r.Network = "mainnet"
			}
			if err := b.Add(r); err != nil {
				t.Fatal(err)
			}
			calls := 0
			confirm := func() error {
				calls++
				if _, err := other.Lookup(r.ID); !errors.Is(err, ErrPending) {
					t.Fatalf("unconfirmed grant visible: %v", err)
				}
				list, err := other.List()
				if err != nil || len(list) != 1 || !list[0].RecoveryPending || list[0].CheckLiveEnabled() == nil {
					t.Fatal("pending activation listed as live")
				}
				if _, err := other.SetLive(r.VenueAccountPublic, false, nil); err == nil {
					t.Fatal("concurrent edit")
				}
				if err := other.Recover(t.Context(), r.ID, nil); err == nil {
					t.Fatal("recovered active operation")
				}
				switch mode {
				case "timeout":
					return context.DeadlineExceeded
				case "interrupted":
					panic("simulated shutdown")
				case "cleanup-failure":
					if err := os.Chmod(dir, 0500); err != nil {
						t.Fatal(err)
					}
				case "replaced":
					replacement := r
					replacement.LighterPublicKeyHex = "replacement"
					if err := writeAccountFile(b.path, []Record{replacement}); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			}
			if mode == "no-confirmation" {
				confirm = nil
			}
			defer os.Chmod(dir, 0700)
			var err error
			func() {
				if mode == "interrupted" {
					defer func() {
						if recover() != "simulated shutdown" {
							t.Fatal("expected interrupted activation")
						}
					}()
				}
				_, err = b.SetLive(r.VenueAccountPublic, true, confirm)
			}()
			if mode == "cleanup-failure" {
				if e := os.Chmod(dir, 0700); e != nil {
					t.Fatal(e)
				}
			}
			if mode == "testnet" {
				if err != nil || calls != 0 {
					t.Fatal("testnet touched signer", err)
				}
				return
			}
			if mode == "no-confirmation" {
				if err == nil {
					t.Fatal("missing approval accepted")
				}
				return
			}
			if calls != 1 {
				t.Fatal(calls)
			}
			if mode == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			if mode == "success" && err != nil {
				t.Fatal(err)
			}
			if mode == "cleanup-failure" && !errors.Is(err, ErrPending) {
				t.Fatal(err)
			}
			fresh := OpenBook(dir)
			recovery := fresh.Recover(t.Context(), "", nil)
			if mode == "replaced" {
				if !errors.Is(err, ErrPending) || !errors.Is(recovery, ErrPending) {
					t.Fatal("replacement accepted", err, recovery)
				}
				return
			}
			if recovery != nil {
				t.Fatal(recovery)
			}
			got, e := fresh.Lookup(r.ID)
			if e != nil || (got.CheckLiveEnabled() == nil) != (mode == "success") {
				t.Fatal("wrong recovered state", e)
			}
			if mode != "success" {
				if _, e = fresh.SetLive(got.VenueAccountPublic, true, func() error { calls++; return nil }); e != nil || calls != 2 {
					t.Fatal("fresh retry", e)
				}
			}
		})
	}
}

func TestSpotBalanceSurvivesAccountReload(t *testing.T) {
	dir := t.TempDir()
	b := OpenBook(dir)
	r := Record{VenueAccountPublic: VenueAccountPublic{ID: "hl", Venue: "hyperliquid", AccountType: "hyperliquid_api", Network: "testnet"}}
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	a := r.VenueAccountPublic
	a.SpotBalances = []hyperliquid.SpotBalance{{Coin: "USDC", Total: "42"}}
	if _, err := b.Balance(r, a); err != nil {
		t.Fatal(err)
	}
	a.SpotBalances[0].Total = "999"
	for _, book := range []*Book{b, OpenBook(dir)} {
		got, err := book.Lookup("hl")
		if err != nil || len(got.SpotBalances) != 1 || got.SpotBalances[0].Total != "42" || got.AccountValueUSD != 0 {
			t.Fatal("lost spot or changed perps", err)
		}
	}
	a.SpotBalances = nil
	if _, err := b.Balance(r, a); err != nil {
		t.Fatal(err)
	}
	if got, err := OpenBook(dir).Lookup("hl"); err != nil || len(got.SpotBalances) != 0 {
		t.Fatal("stale spot", err)
	}
}
