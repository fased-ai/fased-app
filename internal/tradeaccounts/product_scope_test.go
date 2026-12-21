package tradeaccounts

import (
	"github.com/fased-ai/fased-app/internal/trade"
	"testing"
)

func TestScopeRetirementPersistedAccounts(t *testing.T) {
	fact := VenueFact{VenueAccountPublic: VenueAccountPublic{ID: "one", Name: "old", Venue: "kraken", AccountType: "cex_api", Network: "testnet", HasCredentials: true}, Trading: true}
	svc := Service{Venues: func() ([]VenueFact, error) { return []VenueFact{fact}, nil }}
	req := trade.OrderRequest{AccountID: "venue:one", Venue: "kraken", ExpectedNetwork: "testnet", ExecutionMode: trade.ExecutionModeLive, Mode: trade.ModeManual}
	if opts := svc.List(t.Context()); len(opts) != 1 || opts[0].ID != "paper" {
		t.Error("stale record appeared in picker")
	}
	if _, err := svc.Review(t.Context(), req); err == nil {
		t.Error("stale live order authorized")
	}
}
