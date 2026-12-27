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
