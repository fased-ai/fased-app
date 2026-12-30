package providers

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestQuotaBookSettlementAndFailedClose(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b := NewQuotaBook(dir, time.Hour)
	_, err := b.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "helius", DailyCreditBudget: 900})
	if err != nil {
		t.Fatal(err)
	}
	held, _, settle, err := b.ReserveSolana("trade", "rpc", 0)
	if err != nil || held != 256 || settle == nil {
		t.Fatalf("reservation %d: %v", held, err)
	}
	if b.Reload() == nil || b.Close() == nil {
		t.Fatal("lost in-flight usage")
	}
	settle(17, 2, 12)
	settle(17, 2, 12)
	tmp := b.path + ".tmp"
	if err := os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	if b.Reload() == nil {
		t.Fatal("reload discarded unsaved usage")
	}
	check := func(book *QuotaBook) {
		t.Helper()
		list, err := book.ListServiceQuotas(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range list {
			if r.ServiceID == "helius" && r.CreditsToday == 17 && r.RequestsToday == 2 && r.DailyCreditBudget == 900 && r.ByHost["helius-rpc.com"] == 12 && r.ByHost["rpc"] == 5 {
				return
			}
		}
		t.Fatal("quota or settlement drift")
	}
	check(b)
	if b.Close() == nil || b.timer != nil {
		t.Fatal("failed close left a background writer")
	}
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if b.Reload() == nil {
		t.Fatal("closed quota book reopened")
	}
	if _, err := b.RecordServiceUsage(ctx, "helius", 0, 5); err == nil {
		t.Fatal("closed quota book accepted late usage")
	}
	check(NewQuotaBook(dir, time.Hour))
}

func TestMarketQuotaAtomic(t *testing.T) {
	dir := t.TempDir()
	b := NewQuotaBook(dir, time.Hour)
	if _, err := b.UpsertServiceQuota(t.Context(), ServiceQuotaRule{ServiceID: "hyperliquid", DailyCreditBudget: 55, EngineLimits: map[string]int64{"ohlcv": 54}}); err != nil {
		t.Fatal(err)
	}
	admit := func(src string, n int64) error {
		return b.AdmitMarket("hyperliquid", src, "api.hyperliquid-testnet.xyz", n)
	}
	results := make(chan error, 16)
	for range cap(results) {
		go func() { results <- admit("ohlcv", 28) }()
	}
	successes := 0
	for range cap(results) {
		if <-results == nil {
			successes++
		}
	}
	if successes != 1 || admit("ohlcv", 27) == nil || admit("market", 27) != nil || admit("market", 1) == nil {
		t.Fatalf("bad admission, %d concurrent successes", successes)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if admit("market", 1) == nil {
		t.Fatal("closed quota book admitted request")
	}
	b = NewQuotaBook(dir, time.Hour)
	defer b.Close()
	rules, err := b.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.ServiceID == "hyperliquid" && r.RequestsToday == 2 && r.CreditsToday == 55 && r.BySource["ohlcv"] == 28 {
			return
		}
	}
	t.Fatal("weighted usage did not persist")
}
