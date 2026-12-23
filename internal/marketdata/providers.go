package marketdata

import (
	"context"
	"errors"
	"fmt"
	"net/url"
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

// ProviderSnapshot serves current observations only. A disabled discovery
// source yields an empty catalog, while data reads retain ErrDisabled.
func (s *Service) ProviderSnapshot(ctx context.Context, rel string, q url.Values) (any, error) {
	if err := ValidateLiveQuery(q); err != nil {
		return nil, err
	}
	venue := EffectiveVenue(q.Get("venue"), q.Get("network"))
	switch rel {
	case "instruments":
		items, err := s.ListInstruments(ctx, venue)
		if errors.Is(err, ErrDisabled) {
			return map[string]any{"instruments": []Instrument{}, "count": 0, "disabled": true}, nil
		}
		return map[string]any{"instruments": items, "count": len(items)}, err
	case "mids":
		if venue == "" {
			venue = EffectiveVenue(VenueHyperliquid, q.Get("network"))
		}
		snap, err := s.GetAllMids(ctx, venue)
		if errors.Is(err, ErrDisabled) {
			return AllMidsPayload{Venue: venue, Full: true, Mids: map[string]float64{}, Timestamp: s.now().UnixMilli()}, nil
		}
		return snap, err
	case "macro", "sec":
		def, maxLimit := 120, 500
		if rel == "sec" {
			def, maxLimit = 20, 100
		}
		limit, err := queryCount(q, "limit", def, maxLimit)
		if err != nil {
			return nil, err
		}
		return s.referenceSeries(ctx, rel, q.Get("seriesId"), strings.TrimSpace(q.Get("cik")), limit)
	case "cohorts":
		return s.GetCohorts(ctx, q.Get("window"))
	case "intel/hyperliquid":
		return s.GetHyperliquidIntel(ctx, q.Get("window"))
	case "intel/defillama":
		return s.GetDeFiLlamaIntel(ctx)
	case "intel/calendar":
		days, err := queryCount(q, "days", 14, 30)
		if err != nil {
			return nil, err
		}
		return s.GetEconomicCalendar(ctx, days)
	case "intel/perps-matrix":
		limit, err := queryCount(q, "limit", 25, 50)
		if err != nil {
			return nil, err
		}
		return s.GetPerpsMatrix(ctx, limit)
	case "intel/screener":
		return s.GetScreenerHeatmap(ctx)
	case "intel/liqmap":
		return s.GetEstimatedLiqMap(ctx, venue, q.Get("symbol"))
	case "intel/seasonality":
		return s.GetSeasonality(ctx, venue, q.Get("symbol"))
	case "intel/cot":
		return s.GetCFTCCOT(ctx)
	case "intel/treasury-yields":
		days, err := queryCount(q, "days", 30, 90)
		if err != nil {
			return nil, err
		}
		return s.GetTreasuryYieldCurve(ctx, days)
	case "intel/etf-flows":
		return s.GetSpotETFFlows(ctx)
	case "intel/btc-onchain":
		return s.GetBTCOnchainStats(ctx)
	default:
		return nil, nil
	}
}

func (s *Service) referenceSeries(ctx context.Context, kind, id, cik string, limit int) (map[string]any, error) {
	if kind == "sec" {
		filings, err := s.GetSECFilings(ctx, cik, limit)
		return map[string]any{"cik": cik, "filings": filings, "count": len(filings)}, err
	}
	pts, err := s.GetMacroSeries(ctx, id, limit)
	return map[string]any{"seriesId": strings.ToUpper(strings.TrimSpace(id)), "points": pts, "count": len(pts)}, err
}

type ReferenceQuery struct {
	Kind     string `json:"kind"`
	SeriesID string `json:"seriesId"`
	CIK      string `json:"cik"`
	Window   string `json:"window"`
	Limit    int    `json:"limit"`
}

func (s *Service) ReadReference(ctx context.Context, args ReferenceQuery) (any, error) {
	kind := strings.ToLower(strings.TrimSpace(args.Kind))
	if (kind == "" || kind == "fred" || kind == "macro") && strings.TrimSpace(args.SeriesID) == "" && strings.TrimSpace(args.CIK) != "" {
		kind = "sec"
	}
	switch kind {
	case "macro", "fred", "", "sec", "edgar":
		if kind == "edgar" {
			kind = "sec"
		} else if kind != "sec" {
			kind = "macro"
		}
		result, err := s.referenceSeries(ctx, kind, args.SeriesID, args.CIK, args.Limit)
		if err != nil {
			return nil, err
		}
		result["kind"] = kind
		return result, nil
	case "cohorts", "leaderboard":
		return s.GetCohorts(ctx, args.Window)
	default:
		return nil, fmt.Errorf("unsupported kind %q (expected macro, sec, or cohorts)", args.Kind)
	}
}
