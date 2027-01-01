package backup

import (
	"context"
	"database/sql"
	"testing"
)

func TestPaperReviewRequiresBothChecks(t *testing.T) {
	unexpected := func(context.Context, *sql.Tx) error {
		t.Fatal("partial review reached a ledger")
		return nil
	}
	for _, review := range []PaperReview{{}, {Trade: unexpected}, {Subscribers: unexpected}} {
		pending, err := CheckPaperLedgers(t.Context(), t.TempDir(), &review)
		if pending || err == nil || err.Error() != "incomplete Paper review" {
			t.Fatalf("partial review: pending=%v err=%v", pending, err)
		}
	}
}
