package marketdata

import (
	"context"
	"errors"
	"strings"
)

var ErrDisabled = errors.New("data source disabled; enable in Settings -> Data & Feeds")

// Providers is a snapshot of enabled data feeds. It conveys no trading authority.
type Providers map[string]bool

func (p Providers) Enabled(venue string) bool {
	base, _ := RecorderVenue(venue, "")
	switch base {
	case "":
		return len(p) > 0
	case "jupiter":
		return p[VenueSolana]
	case VenueSEC:
		return p["sec_edgar"]
	case VenueDEX:
		return p["geckoterminal_dex"]
	default:
		return p[base]
	}
}

func FeedDefaults(scope string) (string, Providers) {
	p := Providers{"hyperliquid": true, "lighter": true, "solana": true, "rugcheck": true, "binance": true, "okx": true, "coinbase": true, "yahoo": true}
	if strings.EqualFold(strings.TrimSpace(scope), "news") {
		return "news", p
	}
	for _, id := range []string{"bybit", "kraken", "deribit", "fred"} {
		p[id] = true
	}
	return "trading", p
}

func (s *Service) enabledInstruments(ctx context.Context, enabled func(string) bool) []Instrument {
	var all []Instrument
	for _, venue := range []string{VenueHyperliquid, VenueLighter, VenueBinance, VenueYahoo, VenueBybit, VenueOKX, VenueKraken, VenueCoinbase, VenueDeribit, VenueSolana, VenueAlpaca, VenueFRED, VenueSEC, VenueCustom} {
		if ctx.Err() != nil {
			break
		}
		if enabled(venue) {
			if items, err := s.listInstruments(ctx, venue); err == nil {
				all = append(all, items...)
			}
		}
	}
	return all
}

func EffectiveVenue(venue, network string) string {
	v := strings.ToLower(strings.TrimSpace(venue))
	if v == VenueHyperliquid && strings.EqualFold(strings.TrimSpace(network), "testnet") {
		return VenueHyperliquidTestnet
	}
	if v == VenueLighter && strings.EqualFold(strings.TrimSpace(network), "testnet") {
		return VenueLighterTestnet
	}
	return v
}

func RecorderVenue(rawVenue, network string) (enableCheckVenue string, effectiveVenue string) {
	v := EffectiveVenue(rawVenue, network)
	switch v {
	case VenueHyperliquidTestnet:
		return VenueHyperliquid, v
	case VenueLighterTestnet:
		return VenueLighter, v
	default:
		return v, v
	}
}

func (s *Service) sourceEnabled(venue string) bool {
	return s.providerPolicy()(venue)
}

// Capture plugin settings once per batch, outside any subscription or worker lock.
func (s *Service) providerPolicy() func(string) bool {
	if s.cfg.EnabledProviders == nil {
		return func(string) bool { return true }
	}
	return s.cfg.EnabledProviders().Enabled
}

// Explicit venues have already passed enabledVenue. For a cross-venue
// history read use the same configured sources, including their storage names.
func (s *Service) historyVenues(venue string) recordedVenues {
	if venue != "" || s.cfg.EnabledProviders == nil {
		return singleVenue(venue)
	}
	feeds := s.cfg.EnabledProviders()
	venues := make(recordedVenues, 0, len(feeds))
	for id, on := range feeds {
		if !on {
			continue
		}
		switch id {
		case "gateio":
			id = "gate"
		case "sec_edgar":
			id = VenueSEC
		case "geckoterminal_dex":
			id = VenueDEX
		case VenueSolana:
			venues = append(venues, "jupiter")
		}
		venues = append(venues, id)
	}
	return venues
}

func (s *Service) enabledVenue(raw string) (string, error) {
	v, err := NormalizeVenue(raw)
	if err == nil && !s.sourceEnabled(v) {
		return "", ErrDisabled
	}
	return v, err
}

// BootstrapFeedsResult describes the outcome of an idempotent market feed bootstrap call.
type BootstrapFeedsResult struct {
	Scope               string   `json:"scope"`
	Enabled             []string `json:"enabled"`
	SkippedUserDisabled []string `json:"skippedUserDisabled,omitempty"`
	Count               int      `json:"count"`
}

// FeedSetting is the data-only projection of a plugin. Bootstrap cannot
// inspect credentials or change execution rights.
type FeedSetting struct {
	Kind                 string
	ID                   string
	Active, UserDisabled bool
}

func PlanBootstrap(scope string, force bool, feeds []FeedSetting) BootstrapFeedsResult {
	scope, want := FeedDefaults(scope)
	result := BootstrapFeedsResult{Scope: scope}
	active, primary, allStopped := false, false, true
	for _, f := range feeds {
		if !want[f.ID] || f.Kind == "solana_security" {
			continue
		}
		active = active || f.Active
		switch f.ID {
		case VenueHyperliquid, VenueLighter, VenueSolana:
			primary = true
			allStopped = allStopped && f.UserDisabled
		}
	}
	// Start after an explicit Stop All must recover a zero-feed workspace.
	reset := force || (!active && primary && allStopped)
	for _, f := range feeds {
		if !want[f.ID] {
			continue
		}
		if f.UserDisabled && !reset {
			result.SkippedUserDisabled = append(result.SkippedUserDisabled, f.ID)
			continue
		}
		result.Enabled = append(result.Enabled, f.ID)
	}
	result.Count = len(result.Enabled)
	return result
}

// Solana can serve a cached tape during throttling. An empty display response
// must still tell the client why fresh trades are unavailable.
func SolanaRateLimited(venue string, err error) bool {
	return err != nil && venue == VenueSolana && strings.Contains(strings.ToLower(err.Error()), "rate-limited")
}
