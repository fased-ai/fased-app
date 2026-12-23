package tradeaccounts

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

type recoveryReader struct {
	PublicCustody
	keys []custody.LighterKeyPublic
	err  error
}

func (s recoveryReader) ListLighterAPIKeys(context.Context) ([]custody.LighterKeyPublic, error) {
	return s.keys, s.err
}

func TestAccountRecoveryReadback(t *testing.T) {
	for _, scenario := range []string{"unknown", "wrong-network", "wrong-key", "duplicate", "missing", "unavailable", "replacement", "previous", "local-only", "current", "already-committed", "bad-journal"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			b := OpenBook(dir)
			r := fixtureRecord()
			r.Policy = VenueAccountPolicy{MaxOrderUSD: 10, MaxDailyVolumeUSD: 50, MaxLeverage: 3}
			if err := b.Add(r); err != nil {
				t.Fatal(err)
			}
			desired := r.Policy
			desired.AllowAgents = true
			desired.Frozen = scenario != "local-only"
			_, err := b.Policy(r, desired, nil, nil, func(VenueAccountPolicy) error {
				if _, e := OpenBook(dir).Lookup(r.ID); !errors.Is(e, ErrPending) {
					t.Fatal("in-flight lookup", e)
				}
				return context.DeadlineExceeded
			})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			key := custody.LighterKeyPublic{AccountID: r.ID, Network: r.Network, L2AccountIndex: r.LighterAccountIndex, ApiKeyIndex: r.LighterApiKeyIndex, PublicKeyHex: r.LighterPublicKeyHex, MaxNotionalMicroUSD: 10_000_000, MaxDailyNotionalMicroUSD: 50_000_000, MaxLeverage: 3, Frozen: desired.Frozen}
			reader := recoveryReader{keys: []custody.LighterKeyPublic{key}}
			switch scenario {
			case "unknown":
				reader.keys[0].MaxLeverage++
			case "wrong-network":
				reader.keys[0].Network = "mainnet"
			case "wrong-key":
				reader.keys[0].PublicKeyHex = "other"
			case "duplicate":
				reader.keys = append(reader.keys, key)
			case "missing":
				reader.keys = nil
			case "unavailable":
				reader.err = context.Canceled
			case "replacement":
				r.CreatedAt++
				if err := b.commit([]Record{r}); err != nil {
					t.Fatal(err)
				}
			case "previous":
				reader.keys[0].Frozen = false
			case "already-committed":
				if err := b.commit([]Record{b.pending[r.ID].apply(r)}); err != nil {
					t.Fatal(err)
				}
			case "bad-journal":
				if err := os.WriteFile(b.path+".pending", []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			opened := OpenBook(dir)
			err = opened.Recover(t.Context(), "venue:"+r.ID, func(context.Context) (PublicCustody, error) {
				if scenario == "replacement" || scenario == "already-committed" {
					t.Fatal("unexpected custody read")
				}
				return reader, nil
			})
			got, e := OpenBook(dir).Lookup(r.ID)
			switch scenario {
			case "previous", "local-only":
				if err != nil || e != nil || got.Policy.AllowAgents || got.Policy.Frozen {
					t.Fatal("granted unconfirmed rights", err, e)
				}
			case "current", "already-committed":
				if err != nil || e != nil || !got.Policy.Frozen || !got.Policy.AllowAgents {
					t.Fatal("failed to finish confirmed change", err, e)
				}
			default:
				if err == nil || !errors.Is(e, ErrPending) {
					t.Fatal("unproven outcome failed open", err, e)
				}
			}
		})
	}
}

func TestAccountRecoveryCancellation(t *testing.T) {
	for _, when := range []string{"before", "during"} {
		t.Run(when, func(t *testing.T) {
			dir := t.TempDir()
			b := OpenBook(dir)
			r := fixtureRecord()
			if err := b.Add(r); err != nil {
				t.Fatal(err)
			}
			if err := b.Remove(r, func() error { return context.DeadlineExceeded }); !errors.Is(err, ErrPending) {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if when == "before" {
				cancel()
			}
			err := OpenBook(dir).Recover(ctx, r.ID, func(context.Context) (PublicCustody, error) {
				if when == "before" {
					t.Error("opened signer after cancellation")
				}
				return signerRead{onRead: cancel}, nil
			})
			if !errors.Is(err, context.Canceled) {
				t.Error("lost cancellation", err)
			}
			if _, e := b.Lookup(r.ID); !errors.Is(e, ErrPending) {
				t.Fatal("lost intent", e)
			}
			if e := OpenBook(dir).Recover(t.Context(), r.ID, func(context.Context) (PublicCustody, error) { return signerRead{}, nil }); e != nil {
				t.Fatal(e)
			}
			if rows, e := b.List(); e != nil || len(rows) != 0 {
				t.Fatal("restart failed", e)
			}
		})
	}
}
