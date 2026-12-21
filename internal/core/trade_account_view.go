package core

import (
	"context"

	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

// Preserve the API type while the domain owns the projection.
type TradeAccountOption = tradeaccounts.TradeAccountOption

// Bind readers, never snapshots. A workflow review and its dispatch must
// independently observe the current account, signer and provider policy.
func (s *Store) tradeAccounts() tradeaccounts.Service {
	if s == nil {
		return tradeaccounts.Service{}
	}
	return tradeaccounts.Service{
		ReadCustody: s.accountCustody,
		Venues:      s.venueAccountFacts,
		LiveCustody: s.liveCustodyEnabled,
	}
}

// A discovery request may read an existing signer but cannot provision one.
func (s *Store) accountCustody(ctx context.Context) tradeaccounts.PublicCustody {
	if s.closing.Load() || ctx.Err() != nil {
		return nil
	}
	cs, freeze, err := s.stopSigner(ctx)
	if err != nil || freeze.Active || cs == nil || s.closing.Load() {
		return nil
	}
	return cs
}

func (s *Store) venueAccountFacts() ([]tradeaccounts.VenueFact, error) {
	return s.accounts.Facts(s.feeds.VenuePermissions())
}
