package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestPR5E7VenueAccountsCacheAndExternalInvalidation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer s.Close()

	ctx := context.Background()
	pub, err := tradeexec.EnrollAccount(ctx, &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{
		Name:        "HL Cache Test",
		AccountType: "hyperliquid_api",
		Venue:       "hyperliquid",
		Network:     "testnet",
		MainAddress: "0x1111111111111111111111111111111111111111",
		Policy: VenueAccountPolicy{
			ApprovalMode:      "manual_review",
			MaxOrderUSD:       1000,
			MaxDailyVolumeUSD: 5000,
			MaxDailyLossUSD:   500,
			MaxLeverage:       10,
			AllowedPairs:      []string{"BTC", "ETH"},
		},
	})
	if err != nil {
		t.Fatalf("CreateVenueAccount: %v", err)
	}

	// Verify cache populated via write-through and O(1) lookup returns deep-cloned record.
	rec1, err := s.accounts.Lookup("venue:" + pub.ID)
	if err != nil {
		t.Fatalf("accounts.Lookup(1): %v", err)
	}
	if rec1.ID != pub.ID || len(rec1.Policy.AllowedPairs) != 2 {
		t.Fatalf("unexpected record: %+v", rec1)
	}
	// Mutating returned slice must not mutate the cached copy.
	rec1.Policy.AllowedPairs[0] = "MUTATED"
	rec2, err := s.accounts.Lookup(pub.ID)
	if err != nil {
		t.Fatalf("accounts.Lookup(2): %v", err)
	}
	if rec2.Policy.AllowedPairs[0] != "BTC" {
		t.Fatalf("expected isolated deep clone in cache, got %v", rec2.Policy.AllowedPairs)
	}

	// External disk modification with different size/mtime must invalidate cache and reload.
	path := s.venueFixturePath()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var diskList []venueAccountRecord
	if err := json.Unmarshal(raw, &diskList); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	diskList[0].Name = "HL External Update Extended Name"
	updatedRaw, _ := json.MarshalIndent(diskList, "", "  ")
	if err := os.WriteFile(path, updatedRaw, 0o600); err != nil {
		t.Fatalf("WriteFile updated: %v", err)
	}
	rec3, err := s.accounts.Lookup(pub.ID)
	if err != nil {
		t.Fatalf("accounts.Lookup(3): %v", err)
	}
	if rec3.Name != "HL External Update Extended Name" {
		t.Fatalf("expected cache invalidation on external edit, got name=%q", rec3.Name)
	}

	// External corrupt disk write must fail closed rather than serving stale cache.
	if err := os.WriteFile(path, []byte("{corrupt-json"), 0o600); err != nil {
		t.Fatalf("WriteFile corrupt: %v", err)
	}
	if _, err := s.accounts.Lookup(pub.ID); err == nil {
		t.Fatalf("expected parse error after external corrupt write")
	}
}

func TestPR5E7ServiceQuotasDebounceAndCloseFlush(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	s.Quotas = providers.NewQuotaBook(dir, 80*time.Millisecond)

	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if _, err := s.Quotas.RecordServiceUsageWithSourceAndHost(ctx, "helius", "trade", "https://devnet.helius-rpc.com/?api-key=secret", 0, 10); err != nil {
			t.Fatalf("RecordServiceUsage %d: %v", i, err)
		}
	}

	// File should not have been synchronously rewritten on every call.
	if _, statErr := os.Stat(filepath.Join(s.dir, "service-quotas.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected debounced flush (no immediate disk write), statErr=%v", statErr)
	}

	// Wait for debounce timer to flush cleanly.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(filepath.Join(s.dir, "service-quotas.json")); statErr == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, statErr := os.Stat(filepath.Join(s.dir, "service-quotas.json")); statErr != nil {
		t.Fatalf("expected debounced service-quotas.json on disk, got %v", statErr)
	}

	// UpsertServiceQuota must flush immediately regardless of debounce window.
	s.Quotas = providers.NewQuotaBook(dir, 30*time.Second)
	if _, err := s.Quotas.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:         "helius",
		Category:          "data_api",
		Label:             "Solana RPC",
		DailyCreditBudget: 50000,
	}); err != nil {
		t.Fatalf("UpsertServiceQuota: %v", err)
	}

	// Record 3 more usages under a 30s debounce, then close store: Close() must flush deterministically.
	for i := 0; i < 3; i++ {
		if _, err := s.Quotas.RecordServiceUsageWithSourceAndHost(ctx, "helius", "mine", "devnet.helius-rpc.com", 0, 20); err != nil {
			t.Fatalf("RecordServiceUsage post-upsert %d: %v", i, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Store.Close: %v", err)
	}

	// Reopen and confirm all 8 requests + 110 credits + 50000 budget persisted.
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore(2): %v", err)
	}
	defer s2.Close()
	list, err := s2.Quotas.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatalf("ListServiceQuotas: %v", err)
	}
	var helius *ServiceQuotaRule
	for i := range list {
		if list[i].ServiceID == "helius" {
			helius = &list[i]
			break
		}
	}
	if helius == nil {
		t.Fatalf("helius quota missing after reopen")
	}
	if helius.RequestsToday != 8 || helius.CreditsToday != 110 || helius.DailyCreditBudget != 50000 {
		t.Fatalf("unexpected persisted helius quota: req=%d credits=%d budget=%d", helius.RequestsToday, helius.CreditsToday, helius.DailyCreditBudget)
	}
}

func TestVenueAccountSnapshotsIsolated(t *testing.T) {
	s := fixtureStore(t)
	record := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{
		ID: "a", Venue: "lighter", AccountType: "lighter_api", Network: "testnet",
		LighterSubAccounts: []lighter.SubAccountSummary{{Index: 7}},
	}, SealedAgentKey: &sealedPluginSecret{Nonce: []byte{1}, Ciphertext: []byte{2}}}
	if err := s.writeVenueFixture([]venueAccountRecord{record}); err != nil {
		t.Fatal(err)
	}
	public, err := s.accounts.List()
	if err != nil || len(public) != 1 {
		t.Fatal(err)
	}
	public[0].LighterSubAccounts[0].Index = 9
	copy, err := s.accounts.Lookup("venue:a")
	if err != nil {
		t.Fatal(err)
	}
	copy.SealedAgentKey.Nonce[0] = 8
	record.SealedAgentKey.Ciphertext[0] = 3
	got, err := s.accounts.Lookup("a")
	if err != nil {
		t.Fatal(err)
	}
	if got.LighterSubAccounts[0].Index != 7 {
		t.Error("public read altered cached subaccount")
	}
	if got.SealedAgentKey.Nonce[0] != 1 || got.SealedAgentKey.Ciphertext[0] != 2 {
		t.Error("shared mutable sealed bytes")
	}
}

func TestVenueAccountAmbiguousLookup(t *testing.T) {
	s := fixtureStore(t)
	r := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "same", Venue: "hyperliquid", AccountType: "hyperliquid_api", Network: "testnet"}}
	other := r
	other.Network = "mainnet"
	if err := s.writeVenueFixture([]venueAccountRecord{r, other}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.accounts.Lookup("same"); err == nil {
		t.Fatal("ambiguous direct lookup selected one network")
	}
}

// Seed persisted fixtures directly so tests can also load retired, corrupt
// or ambiguous records that production commands would refuse to create.
func (s *Store) venueFixturePath() string { return filepath.Join(s.dir, "venue-accounts.json") }
func (s *Store) writeVenueFixture(list []venueAccountRecord) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(s.venueFixturePath(), raw, 0600); err != nil {
		return err
	}
	s.accounts.Invalidate()
	return nil
}
func (s *Store) readVenueFixture() ([]venueAccountRecord, error) {
	raw, err := os.ReadFile(s.venueFixturePath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []venueAccountRecord
	if err = json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}
