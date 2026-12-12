package worldintel

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"

	"github.com/fased-ai/fased-app/internal/news"
)

const (
	CategoryMacro       = "macro"
	CategoryCrypto      = "crypto"
	CategoryEquities    = "equities"
	CategoryGeopolitics = "geopolitics"
	CategoryConflict    = "conflict"
	CategoryEnergy      = "energy"
	CategorySeismic     = "seismic"
	CategoryPolicy      = "policy"
	CategoryPrediction  = "prediction"
	CategorySidecar     = "sidecar"

	LaneFast  = "fast"
	LaneBroad = "broad"

	TierWire        = 1
	TierEstablished = 2
	TierSpecialty   = 3
	TierCommunity   = 4

	RiskLow     = "low"
	RiskMedium  = "medium"
	RiskUnknown = "unknown"
	RiskHigh    = "high"

	PhaseBreaking   = "breaking"
	PhaseDeveloping = "developing"
	PhaseSustained  = "sustained"
	PhaseFading     = "fading"

	CatalystExploit     = "exploit"
	CatalystSEC8K       = "sec_8k"
	CatalystHalt        = "halt"
	CatalystListing     = "listing"
	CatalystCentralBank = "central_bank"
	CatalystMacroPrint  = "macro_print"
	CatalystGeopolitics = "geopolitics"
	CatalystEarnings    = "earnings"
	CatalystPolicy      = "policy"
	CatalystRumor       = "rumor"
	CatalystGeneral     = "general"

	RegionNA     = "na"
	RegionEU     = "eu"
	RegionAPAC   = "apac"
	RegionMENA   = "mena"
	RegionLATAM  = "latam"
	RegionAfrica = "africa"
	RegionGlobal = "global"

	KindRSS              = "rss"
	KindGDELT            = "gdelt"
	KindUSGS             = "usgs"
	KindPolymarket       = "polymarket"
	KindKalshi           = "kalshi"
	KindWorldBank        = "worldbank"
	KindConflict         = "conflict"
	KindSECForm4         = "sec_form4"
	KindSEC8K            = "sec_8k"
	KindNASDAQHalts      = "nasdaq_halts"
	KindSidecar          = "custom_json"
	KindFasedCloudNews   = "fased_cloud_news"
	KindTreeOfAlphaWS    = "treeofalpha_ws"
	KindAlpacaNewsWS     = "alpaca_news_ws"
	KindBlueskyJetstream = "bluesky_jetstream"
	KindPolymarketWS     = "polymarket_ws"
	KindKalshiWS         = "kalshi_ws"
	KindXList            = "x_list"
	KindFinnhub          = "finnhub"
	KindCryptoPanic      = "cryptopanic"
	KindMarketaux        = "marketaux"
	KindTelegramChannel  = "telegram_channel"

	VenuePolymarket = "polymarket"
	VenueKalshi     = "kalshi"

	maxEventsRetained      = 2000
	maxRawItemsRetained    = 8000
	maxStoriesRetained     = 2000
	maxPredictionsRetained = 500
	maxSources             = 512
	maxResponseBytes       = 2 << 20 // 2 MiB.
)

var (
	safeIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

	validCategories = map[string]bool{
		CategoryMacro:       true,
		CategoryCrypto:      true,
		CategoryEquities:    true,
		CategoryGeopolitics: true,
		CategoryConflict:    true,
		CategoryEnergy:      true,
		CategorySeismic:     true,
		CategoryPolicy:      true,
		CategoryPrediction:  true,
		CategorySidecar:     true,
	}

	validRegions = map[string]bool{
		RegionNA:     true,
		RegionEU:     true,
		RegionAPAC:   true,
		RegionMENA:   true,
		RegionLATAM:  true,
		RegionAfrica: true,
		RegionGlobal: true,
	}

	validKinds = map[string]bool{
		KindRSS:              true,
		KindGDELT:            true,
		KindUSGS:             true,
		KindPolymarket:       true,
		KindKalshi:           true,
		KindWorldBank:        true,
		KindConflict:         true,
		KindSECForm4:         true,
		KindSEC8K:            true,
		KindNASDAQHalts:      true,
		KindSidecar:          true,
		KindFasedCloudNews:   true,
		KindTreeOfAlphaWS:    true,
		KindAlpacaNewsWS:     true,
		KindBlueskyJetstream: true,
		KindPolymarketWS:     true,
		KindKalshiWS:         true,
		KindXList:            true,
		KindFinnhub:          true,
		KindCryptoPanic:      true,
		KindMarketaux:        true,
		KindTelegramChannel:  true,
	}

	wsSourceKinds = map[string]bool{
		KindTreeOfAlphaWS:    true,
		KindAlpacaNewsWS:     true,
		KindBlueskyJetstream: true,
		KindPolymarketWS:     true,
		KindKalshiWS:         true,
	}
)

// SourceConfig describes a persistent clean-room intelligence or prediction feed source.
type SourceConfig struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Kind                string `json:"kind"`
	Endpoint            string `json:"endpoint"`
	Category            string `json:"category"`
	Region              string `json:"region"`
	Lane                string `json:"lane,omitempty"`
	PackID              string `json:"packId,omitempty"`
	Tier                int    `json:"tier,omitempty"`
	SourceType          string `json:"sourceType,omitempty"`
	PropagandaRisk      string `json:"propagandaRisk,omitempty"`
	PollIntervalSec     int    `json:"pollIntervalSec,omitempty"`
	ETag                string `json:"etag,omitempty"`
	LastModified        string `json:"lastModified,omitempty"`
	Enabled             bool   `json:"enabled"`
	AllowLocalhost      bool   `json:"allowLocalhost"`
	BuiltIn             bool   `json:"builtIn"`
	LastSyncAt          int64  `json:"lastSyncAt,omitempty"`
	LastError           string `json:"lastError,omitempty"`
	ConsecutiveFailures int    `json:"consecutiveFailures,omitempty"`
	NextRetryAt         int64  `json:"nextRetryAt,omitempty"`
	HealthState         string `json:"healthState,omitempty"` // healthy | cooldown | error | disabled
	FreshnessStatus     string `json:"freshnessStatus,omitempty"`
	AgeSeconds          int64  `json:"ageSeconds,omitempty"`
}

// SourceInput creates or updates a SourceConfig cleanly.
type SourceInput struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	Endpoint        string `json:"endpoint"`
	Category        string `json:"category"`
	Region          string `json:"region"`
	Lane            string `json:"lane,omitempty"`
	PackID          string `json:"packId,omitempty"`
	Tier            int    `json:"tier,omitempty"`
	SourceType      string `json:"sourceType,omitempty"`
	PropagandaRisk  string `json:"propagandaRisk,omitempty"`
	PollIntervalSec int    `json:"pollIntervalSec,omitempty"`
	Enabled         *bool  `json:"enabled,omitempty"`
	AllowLocalhost  bool   `json:"allowLocalhost"`
}

// SourcePack groups built-in sources into 1-click curated feed packs.
type SourcePack struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	SourceIDs   []string `json:"sourceIds"`
}

// IntelEvent represents a normalized, geo-tagged, structured-scored global event.
// External event text is strictly flagged untrusted=true.
type IntelEvent struct {
	ID                string   `json:"id"`
	SourceID          string   `json:"sourceId"`
	SourceName        string   `json:"sourceName"`
	Category          string   `json:"category"`
	Topics            []string `json:"topics,omitempty"`
	Title             string   `json:"title"`
	Summary           string   `json:"summary,omitempty"`
	URL               string   `json:"url"`
	Region            string   `json:"region"`
	CountryCode       string   `json:"countryCode,omitempty"`
	Lat               float64  `json:"lat"`
	Lon               float64  `json:"lon"`
	Tickers           []string `json:"tickers,omitempty"`
	PublishedAt       int64    `json:"publishedAt"`
	IngestedAt        int64    `json:"ingestedAt"`
	ReceivedAtMs      int64    `json:"receivedAtMs,omitempty"`
	BodySHA256        string   `json:"bodySha256,omitempty"`
	Lane              string   `json:"lane,omitempty"`
	StoryID           string   `json:"storyId,omitempty"`
	Catalyst          string   `json:"catalyst,omitempty"`
	Importance        int      `json:"importance,omitempty"`
	Credibility       int      `json:"credibility,omitempty"`
	Phase             string   `json:"phase,omitempty"`
	UniquePublishers  int      `json:"uniquePublishers,omitempty"`
	Velocity          float64  `json:"velocity,omitempty"`
	LinkVerified      bool     `json:"linkVerified,omitempty"`
	IsOpinion         bool     `json:"isOpinion,omitempty"`
	IsHistorical      bool     `json:"isHistorical,omitempty"`
	Urgency           float64  `json:"urgency"`
	Sentiment         string   `json:"sentiment"`
	Confidence        float64  `json:"confidence"`
	ScoreProvider     string   `json:"scoreProvider"`
	Verified          bool     `json:"verified"`
	Untrusted         bool     `json:"untrusted"`
	SourceLang        string   `json:"sourceLang,omitempty"`
	TranslatedLang    string   `json:"translatedLang,omitempty"`
	TranslatedTitle   string   `json:"translatedTitle,omitempty"`
	TranslatedSummary string   `json:"translatedSummary,omitempty"`
}

// RawNewsItem stores the layer-1 immutable raw receipt with local UTC received_at_ms
// for zero-lookahead QuantLab replay.
type RawNewsItem struct {
	ID           string `json:"id"`
	SourceID     string `json:"sourceId"`
	BodySHA256   string `json:"bodySha256"`
	PublishedAt  int64  `json:"publishedAt"`
	ReceivedAtMs int64  `json:"receivedAtMs"`
	URL          string `json:"url"`
	LinkVerified bool   `json:"linkVerified"`
	Lane         string `json:"lane"`
	Title        string `json:"title"`
	Summary      string `json:"summary,omitempty"`
}

// CanonicalStory represents a layer-2 deduplicated, corroborated story cluster.
type CanonicalStory struct {
	StoryID           string   `json:"storyId"`
	Title             string   `json:"title"`
	Summary           string   `json:"summary,omitempty"`
	PrimaryURL        string   `json:"primaryUrl,omitempty"`
	Category          string   `json:"category"`
	Catalyst          string   `json:"catalyst"`
	Region            string   `json:"region"`
	CountryCode       string   `json:"countryCode,omitempty"`
	Lat               float64  `json:"lat"`
	Lon               float64  `json:"lon"`
	Tickers           []string `json:"tickers,omitempty"`
	Importance        int      `json:"importance"`
	Credibility       int      `json:"credibility"`
	Phase             string   `json:"phase"`
	Velocity          float64  `json:"velocity"`
	VelocityTrend     string   `json:"velocityTrend"`
	UniquePublishers  int      `json:"uniquePublishers"`
	MentionCount      int      `json:"mentionCount"`
	Publishers        []string `json:"publishers"`
	EventIDs          []string `json:"eventIds"`
	FirstSeenMs       int64    `json:"firstSeenMs"`
	LastSeenMs        int64    `json:"lastSeenMs"`
	PublishedAt       int64    `json:"publishedAt"`
	ReceivedAtMs      int64    `json:"receivedAtMs"`
	Lane              string   `json:"lane"`
	Sentiment         string   `json:"sentiment"`
	IsOpinion         bool     `json:"isOpinion,omitempty"`
	IsHistorical      bool     `json:"isHistorical,omitempty"`
	Untrusted         bool     `json:"untrusted"`
	SourceLang        string   `json:"sourceLang,omitempty"`
	TranslatedLang    string   `json:"translatedLang,omitempty"`
	TranslatedTitle   string   `json:"translatedTitle,omitempty"`
	TranslatedSummary string   `json:"translatedSummary,omitempty"`
}

// AssetImpact encodes per-asset directional impact for a story (layer-3 analysis).
type AssetImpact struct {
	Symbol       string  `json:"symbol"`
	Direction    float64 `json:"direction"`
	Conviction   float64 `json:"conviction"`
	PricedInProb float64 `json:"pricedInProb,omitempty"`
}

// NewsAnalysis stores layer-3 structured Stage-2 AI or deterministic thesis verdicts.
type NewsAnalysis struct {
	StoryID      string        `json:"storyId"`
	Materiality  int           `json:"materiality"`
	Surprise     int           `json:"surprise"`
	Horizon      string        `json:"horizon"`
	Thesis       string        `json:"thesis"`
	Invalidation string        `json:"invalidation,omitempty"`
	Action       string        `json:"action"`
	AssetImpacts []AssetImpact `json:"assetImpacts,omitempty"`
	Provider     string        `json:"provider"`
	Model        string        `json:"model,omitempty"`
	TokensIn     int           `json:"tokensIn,omitempty"`
	TokensOut    int           `json:"tokensOut,omitempty"`
	CostMicroUSD int64         `json:"costMicroUsd,omitempty"`
	AnalyzedAtMs int64         `json:"analyzedAtMs"`
}

// SourceScorecard reports per-source speed, corroboration, and noise telemetry.
type SourceScorecard struct {
	SourceID          string  `json:"sourceId"`
	SourceName        string  `json:"sourceName"`
	Lane              string  `json:"lane"`
	Tier              int     `json:"tier"`
	ItemsIngested     int     `json:"itemsIngested"`
	FirstToBreakCount int     `json:"firstToBreakCount"`
	MedianLagSec      float64 `json:"medianLagSec"`
	CorroborationRate float64 `json:"corroborationRate"`
	FalseAlarmRate    float64 `json:"falseAlarmRate"`
	AvgPost15mMoveBps float64 `json:"avgPost15mMoveBps"`
	Grade             string  `json:"grade,omitempty"`
	UpdatedAt         int64   `json:"updatedAt"`
}

// StoryFilter narrows CanonicalStory queries from the hot ring or SQLite store.
type StoryFilter struct {
	Category       string
	Catalyst       string
	Region         string
	Ticker         string
	Lane           string
	Query          string
	MinImportance  int
	MinCredibility int
	SinceMs        int64
	ExcludeNoise   bool
	Lang           string
	TranslateLang  string
	Limit          int
}

// PredictionMarket represents a normalized public prediction contract from Polymarket or Kalshi.
type PredictionMarket struct {
	ID         string   `json:"id"`
	Venue      string   `json:"venue"`
	Slug       string   `json:"slug"`
	Question   string   `json:"question"`
	Category   string   `json:"category"`
	YesProb    float64  `json:"yesProb"`
	NoProb     float64  `json:"noProb"`
	Volume24h  float64  `json:"volume24h"`
	Liquidity  float64  `json:"liquidity"`
	Change24h  float64  `json:"change24h"`
	URL        string   `json:"url"`
	EndDate    string   `json:"endDate,omitempty"`
	Tickers    []string `json:"tickers,omitempty"`
	Region     string   `json:"region"`
	Lat        float64  `json:"lat"`
	Lon        float64  `json:"lon"`
	YesTokenID string   `json:"yesTokenId,omitempty"`
	NoTokenID  string   `json:"noTokenId,omitempty"`
	UpdatedAt  int64    `json:"updatedAt"`
}

// CorrelatedCluster groups multi-source or high-urgency regional/ticker events.
type CorrelatedCluster struct {
	ID         string   `json:"id"`
	Topic      string   `json:"topic"`
	Category   string   `json:"category"`
	Region     string   `json:"region"`
	Lat        float64  `json:"lat"`
	Lon        float64  `json:"lon"`
	EventCount int      `json:"eventCount"`
	Sources    []string `json:"sources"`
	AvgUrgency float64  `json:"avgUrgency"`
	Sentiment  string   `json:"sentiment"`
	Tickers    []string `json:"tickers,omitempty"`
	EventIDs   []string `json:"eventIds"`
}

// PredictionArbitrage flags probability divergences between Polymarket and Kalshi contracts.
type PredictionArbitrage struct {
	ID             string   `json:"id"`
	Topic          string   `json:"topic"`
	PolymarketID   string   `json:"polymarketId"`
	KalshiID       string   `json:"kalshiId"`
	PolymarketProb float64  `json:"polymarketProb"`
	KalshiProb     float64  `json:"kalshiProb"`
	SpreadPct      float64  `json:"spreadPct"`
	Similarity     float64  `json:"similarity"`
	PolymarketURL  string   `json:"polymarketUrl"`
	KalshiURL      string   `json:"kalshiUrl"`
	Tickers        []string `json:"tickers,omitempty"`
}

// EventFilter narrows IntelEvent queries.
type EventFilter struct {
	Category      string
	Region        string
	Ticker        string
	Query         string
	MinUrgency    float64
	Since         int64
	Lang          string
	TranslateLang string
	SignalOnly    bool
	Limit         int
}

// PredictionFilter narrows PredictionMarket queries.
type PredictionFilter struct {
	Venue         string
	Category      string
	Query         string
	Limit         int
	IncludeSports bool
}

// PredictionList bundles active prediction markets and detected cross-venue spreads.
type PredictionList struct {
	Markets   []PredictionMarket    `json:"markets"`
	Arbitrage []PredictionArbitrage `json:"arbitrage"`
	Count     int                   `json:"count"`
}

// MapSummary provides geo-pinned events, multi-source clusters, and regional breakdown.
type MapSummary struct {
	Events       []IntelEvent        `json:"events"`
	Clusters     []CorrelatedCluster `json:"clusters"`
	RegionCounts map[string]int      `json:"regionCounts"`
	LangCounts   map[string]int      `json:"langCounts,omitempty"`
	UpdatedAt    int64               `json:"updatedAt"`
}

// SyncResult reports per-sync metrics and sanitized per-source errors.
type SyncResult struct {
	SyncedSources   int               `json:"syncedSources"`
	EventCount      int               `json:"eventCount"`
	PredictionCount int               `json:"predictionCount"`
	Errors          map[string]string `json:"errors,omitempty"`
	SyncedAt        int64             `json:"syncedAt"`
}

// StreamFilter filters SSE updates on the WorldIntel bus.
type StreamFilter struct {
	Category       string
	Region         string
	Ticker         string
	Lane           string
	Catalyst       string
	MinCredibility int
}

// StreamEvent wraps live event, story, or prediction updates published on the Bus.
type StreamEvent struct {
	Type       string            `json:"type"`
	Lane       string            `json:"lane,omitempty"`
	Timestamp  int64             `json:"timestamp"`
	Event      *IntelEvent       `json:"event,omitempty"`
	Story      *CanonicalStory   `json:"story,omitempty"`
	Prediction *PredictionMarket `json:"prediction,omitempty"`
}

// NormalizeCategory maps raw category names onto canonical supported categories.
func NormalizeCategory(raw string) string {
	c := strings.ToLower(strings.TrimSpace(raw))
	if validCategories[c] {
		return c
	}
	return ""
}

// NormalizeRegion maps raw region names onto canonical supported regions.
func NormalizeRegion(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	if validRegions[r] {
		return r
	}
	return ""
}

// NormalizeTicker normalizes a single symbol tag without spaces or unsafe chars.
func NormalizeTicker(raw string) string {
	t := strings.ToUpper(strings.TrimSpace(raw))
	t = strings.TrimPrefix(t, "$")
	if t == "" || len(t) > 12 {
		return ""
	}
	for _, r := range t {
		if !((r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return ""
		}
	}
	return t
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return addr.Unmap().IsLoopback()
	}
	return false
}

// ValidateSourceEndpoint enforces strict SSRF safety on feed and optional sidecar URLs.
func ValidateSourceEndpoint(rawURL, kind string, allowLocalhost bool) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || len(trimmed) > 1024 {
		return "", errors.New("source endpoint must be 1-1024 characters")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid source endpoint: %w", err)
	}
	if u.User != nil {
		return "", errors.New("source endpoint must not embed credentials")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("source endpoint requires a hostname")
	}

	isSidecar := kind == KindSidecar
	isWSKind := wsSourceKinds[kind]
	if scheme == "http" {
		if !isSidecar || !allowLocalhost || !isLoopbackHostname(host) {
			return "", errors.New("plaintext http:// source allowed only for custom_json with allowLocalhost=true and loopback host")
		}
		return u.String(), nil
	}
	if scheme == "wss" {
		if !isWSKind {
			return "", fmt.Errorf("wss:// source scheme is only allowed for streaming source kinds, got %q", kind)
		}
	} else if scheme != "https" {
		return "", fmt.Errorf("unsupported source scheme %q", u.Scheme)
	}
	if kind == KindTelegramChannel && !isFixtureEndpoint(trimmed) {
		_, canonical, err := NormalizeTelegramChannelEndpoint(trimmed)
		if err != nil {
			return "", err
		}
		return canonical, nil
	}
	if ip := net.ParseIP(host); ip != nil {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return "", errors.New("invalid source IP")
		}
		addr = addr.Unmap()
		if addr.IsLoopback() {
			if !isSidecar || !allowLocalhost {
				return "", errors.New("loopback IP allowed only for custom_json with allowLocalhost=true")
			}
			return u.String(), nil
		}
		if !news.PublicIP(addr) {
			return "", fmt.Errorf("blocked non-public source IP %s", addr)
		}
	} else {
		for _, suffix := range []string{".localhost", ".local", ".internal", ".home", ".lan"} {
			if strings.HasSuffix(host, suffix) && (!isSidecar || !allowLocalhost) {
				return "", fmt.Errorf("blocked private suffix in host %q", host)
			}
		}
	}
	return u.String(), nil
}

// ValidateEventURL returns a sanitized public HTTP(S) URL for untrusted item links.
func ValidateEventURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 1024 {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || isLoopbackHostname(host) {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		if addr, ok := netip.AddrFromSlice(ip); !ok || !news.PublicIP(addr.Unmap()) {
			return ""
		}
	}
	return u.String()
}

// ValidateSourceInput normalizes and validates a SourceInput payload.
func ValidateSourceInput(in SourceInput) (SourceInput, error) {
	id := strings.TrimSpace(in.ID)
	if !safeIDPattern.MatchString(id) {
		return SourceInput{}, errors.New("source id must match [A-Za-z0-9._-] (1-64 chars)")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 80 {
		return SourceInput{}, errors.New("source name must be 1-80 characters")
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if !validKinds[kind] {
		return SourceInput{}, fmt.Errorf("unsupported source kind %q", in.Kind)
	}
	allowLocalhost := in.AllowLocalhost && kind == KindSidecar
	if in.AllowLocalhost && kind != KindSidecar {
		return SourceInput{}, errors.New("allowLocalhost is restricted to custom_json sources")
	}
	rawEndpoint := in.Endpoint
	if kind == KindTelegramChannel && !isFixtureEndpoint(rawEndpoint) {
		_, canonical, err := NormalizeTelegramChannelEndpoint(rawEndpoint)
		if err != nil {
			return SourceInput{}, err
		}
		rawEndpoint = canonical
	}
	endpoint, err := ValidateSourceEndpoint(rawEndpoint, kind, allowLocalhost)
	if err != nil {
		return SourceInput{}, err
	}
	cat := NormalizeCategory(in.Category)
	if cat == "" {
		return SourceInput{}, fmt.Errorf("invalid category %q", in.Category)
	}
	reg := NormalizeRegion(in.Region)
	if reg == "" {
		reg = RegionGlobal
	}
	enabledVal := true
	if in.Enabled != nil {
		enabledVal = *in.Enabled
	}
	lane := strings.ToLower(strings.TrimSpace(in.Lane))
	if lane != LaneFast && lane != LaneBroad {
		if wsSourceKinds[kind] || kind == KindSEC8K || kind == KindNASDAQHalts || kind == KindTelegramChannel {
			lane = LaneFast
		} else {
			lane = LaneBroad
		}
	}
	pollSec := in.PollIntervalSec
	if pollSec <= 0 && kind == KindTelegramChannel {
		pollSec = 60
	}
	tier := in.Tier
	if tier < TierWire || tier > TierCommunity {
		tier = TierEstablished
	}
	risk := strings.ToLower(strings.TrimSpace(in.PropagandaRisk))
	switch risk {
	case RiskLow, RiskMedium, RiskUnknown, RiskHigh:
	default:
		risk = RiskUnknown
	}
	return SourceInput{
		ID:              id,
		Name:            name,
		Kind:            kind,
		Endpoint:        endpoint,
		Category:        cat,
		Region:          reg,
		Lane:            lane,
		PackID:          strings.TrimSpace(in.PackID),
		Tier:            tier,
		SourceType:      strings.ToLower(strings.TrimSpace(in.SourceType)),
		PropagandaRisk:  risk,
		PollIntervalSec: pollSec,
		Enabled:         &enabledVal,
		AllowLocalhost:  allowLocalhost,
	}, nil
}
