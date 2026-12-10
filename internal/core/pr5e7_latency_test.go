package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPR5E7VenueAccountsCacheAndExternalInvalidation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer s.Close()

	ctx := context.Background()
	pub, err := s.CreateVenueAccount(ctx, CreateVenueAccountRequest{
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
	rec1, err := s.loadVenueAccountRecord("venue:" + pub.ID)
	if err != nil {
		t.Fatalf("loadVenueAccountRecord(1): %v", err)
	}
	if rec1.ID != pub.ID || len(rec1.Policy.AllowedPairs) != 2 {
		t.Fatalf("unexpected record: %+v", rec1)
	}
	// Mutating returned slice must not mutate the cached copy.
	rec1.Policy.AllowedPairs[0] = "MUTATED"
	rec2, err := s.loadVenueAccountRecord(pub.ID)
	if err != nil {
		t.Fatalf("loadVenueAccountRecord(2): %v", err)
	}
	if rec2.Policy.AllowedPairs[0] != "BTC" {
		t.Fatalf("expected isolated deep clone in cache, got %v", rec2.Policy.AllowedPairs)
	}

	// External disk modification with different size/mtime must invalidate cache and reload.
	path := s.venueAccountsPath()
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
	rec3, err := s.loadVenueAccountRecord(pub.ID)
	if err != nil {
		t.Fatalf("loadVenueAccountRecord(3): %v", err)
	}
	if rec3.Name != "HL External Update Extended Name" {
		t.Fatalf("expected cache invalidation on external edit, got name=%q", rec3.Name)
	}

	// External corrupt disk write must fail closed rather than serving stale cache.
	if err := os.WriteFile(path, []byte("{corrupt-json"), 0o600); err != nil {
		t.Fatalf("WriteFile corrupt: %v", err)
	}
	if _, err := s.loadVenueAccountRecord(pub.ID); err == nil {
		t.Fatalf("expected parse error after external corrupt write")
	}
}

func TestPR5E7ServiceQuotasDebounceAndCloseFlush(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	s.quotasFlushDelay = 80 * time.Millisecond

	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if _, err := s.RecordServiceUsageWithSourceAndHost(ctx, "helius", "trade", "https://devnet.helius-rpc.com/?api-key=secret", 0, 10); err != nil {
			t.Fatalf("RecordServiceUsage %d: %v", i, err)
		}
	}

	// File should not have been synchronously rewritten on every call.
	if _, statErr := os.Stat(s.serviceQuotasPath()); !os.IsNotExist(statErr) {
		t.Fatalf("expected debounced flush (no immediate disk write), statErr=%v", statErr)
	}

	// Wait for debounce timer to flush cleanly.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(s.serviceQuotasPath()); statErr == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, statErr := os.Stat(s.serviceQuotasPath()); statErr != nil {
		t.Fatalf("expected debounced service-quotas.json on disk, got %v", statErr)
	}

	// UpsertServiceQuota must flush immediately regardless of debounce window.
	s.quotasMu.Lock()
	s.quotasFlushDelay = 30 * time.Second
	s.quotasMu.Unlock()
	if _, err := s.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:         "helius",
		Category:          "data_api",
		Label:             "Solana RPC",
		DailyCreditBudget: 50000,
	}); err != nil {
		t.Fatalf("UpsertServiceQuota: %v", err)
	}

	// Record 3 more usages under a 30s debounce, then close store: Close() must flush deterministically.
	for i := 0; i < 3; i++ {
		if _, err := s.RecordServiceUsageWithSourceAndHost(ctx, "helius", "mine", "devnet.helius-rpc.com", 0, 20); err != nil {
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
	list, err := s2.ListServiceQuotas(ctx)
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
