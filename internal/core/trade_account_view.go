package core

import (
	"context"
	"errors"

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
		Venues:      func() ([]tradeaccounts.VenueFact, error) { return s.accounts.Facts(s.feeds.TradingGrants()) },
		LiveCustody: s.liveCustodyEnabled,
	}
}

// A discovery request may read an existing signer but cannot provision one.
func (s *Store) accountCustody(ctx context.Context) (tradeaccounts.PublicCustody, error) {
	if s.closing.Load() || ctx.Err() != nil {
		return nil, errors.New("account reader unavailable")
	}
	cs, freeze, err := s.stopSigner(ctx)
	if err != nil || freeze.Active || s.closing.Load() {
		return nil, err
	}
	return cs, nil
}
