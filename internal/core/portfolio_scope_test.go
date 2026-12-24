package core

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPortfolioMissingStreamRefusesReset(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	if err := s.writeVenueFixture([]venueAccountRecord{{VenueAccountPublic: VenueAccountPublic{ID: "b", Venue: "lighter", AccountType: "lighter_api", Network: "mainnet", LighterAccountIndex: 7, HasCredentials: true}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EvaluatePortfolioDrawdown(t.Context()); err == nil {
		t.Error("missing account accepted")
	}
	if _, err := s.portfolioDrawdown(t.Context(), trade.DrawdownReset, nil); err == nil {
		t.Error("missing account allowed reset")
	}
}
func TestPortfolioUnknownNetwork(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	if err := s.writeVenueFixture([]venueAccountRecord{{VenueAccountPublic: VenueAccountPublic{ID: "hl", Venue: "hyperliquid", AccountType: "hyperliquid_api", MainAddress: "0x1111111111111111111111111111111111111111", Network: "unknown"}}}); err != nil {
		t.Fatal(err)
	}
	_, stop, err := s.hl.SubscribeHyperliquidUserStream(t.Context(), "hl", "")
	if stop != nil {
		stop()
	}
	if err == nil {
		t.Fatal("unknown account network defaulted to production")
	}
}
