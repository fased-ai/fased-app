package worldintel

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/news"
)

// DefaultSources returns Fased's built-in clean-room intelligence and prediction market feeds.
// Every built-in source starts disabled (0-by-default) until explicitly enabled by the user.
func DefaultSources() []SourceConfig {
	base := []SourceConfig{
		{
			ID:              "gdelt-global",
			Name:            "GDELT Global Macro & Geo",
			Kind:            KindGDELT,
			Endpoint:        "https://api.gdeltproject.org/api/v2/doc/doc?query=crypto%20OR%20central%20bank%20OR%20oil%20OR%20tariff&mode=ArtList&maxrecords=30&format=json",
			Category:        CategoryGeopolitics,
			Region:          RegionGlobal,
			Lane:            LaneBroad,
			PackID:          "",
			Tier:            TierSpecialty,
			PollIntervalSec: 900,
			SourceType:      "intel",
			PropagandaRisk:  RiskLow,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:             "usgs-quakes",
			Name:           "USGS M4.5+ Seismic",
			Kind:           KindUSGS,
			Endpoint:       "https://earthquake.usgs.gov/earthquakes/feed/v1.0/summary/4.5_day.geojson",
			Category:       CategorySeismic,
			Region:         RegionGlobal,
			Lane:           LaneBroad,
			PackID:         "geo-energy",
			Tier:           TierWire,
			SourceType:     "gov",
			PropagandaRisk: RiskLow,
			Enabled:        false,
			BuiltIn:        true,
		},
		{
			ID:             "polymarket-top",
			Name:           "Polymarket Active Markets",
			Kind:           KindPolymarket,
			Endpoint:       "https://gamma-api.polymarket.com/markets?active=true&closed=false&order=volume24hr&ascending=false&limit=80",
			Category:       CategoryPrediction,
			Region:         RegionGlobal,
			Lane:           LaneFast,
			PackID:         "prediction-odds",
			Tier:           TierEstablished,
			SourceType:     "market",
			PropagandaRisk: RiskLow,
			Enabled:        false,
			BuiltIn:        true,
		},
		{
			ID:              "fed-press",
			Name:            "Federal Reserve Press",
			Kind:            KindRSS,
			Endpoint:        "https://www.federalreserve.gov/feeds/press_all.xml",
			Category:        CategoryMacro,
			Region:          RegionNA,
			Lane:            LaneBroad,
			PackID:          "core-macro",
			Tier:            TierWire,
			SourceType:      "gov",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 300,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "ecb-press",
			Name:            "ECB Press Releases",
			Kind:            KindRSS,
			Endpoint:        "https://www.ecb.europa.eu/rss/press.html",
			Category:        CategoryMacro,
			Region:          RegionEU,
			Lane:            LaneBroad,
			PackID:          "core-macro",
			Tier:            TierWire,
			SourceType:      "gov",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 300,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:             "worldbank-gdp",
			Name:           "World Bank Global Macro (CPI)",
			Kind:           KindWorldBank,
			Endpoint:       "https://api.worldbank.org/v2/country/USA;CHN;EMU/indicator/FP.CPI.TOTL.ZG?format=json&per_page=15",
			Category:       CategoryMacro,
			Region:         RegionGlobal,
			Lane:           LaneBroad,
			PackID:         "core-macro",
			Tier:           TierWire,
			SourceType:     "gov",
			PropagandaRisk: RiskLow,
			Enabled:        false,
			BuiltIn:        true,
		},
		{
			ID:             "ucdp-conflict",
			Name:           "UCDP Georeferenced Conflict Feed",
			Kind:           KindConflict,
			Endpoint:       "https://ucdpapi.pcr.uu.se/api/gedevents/24.1?pagesize=25",
			Category:       CategoryConflict,
			Region:         RegionGlobal,
			Lane:           LaneBroad,
			PackID:         "geo-energy",
			Tier:           TierEstablished,
			SourceType:     "intel",
			PropagandaRisk: RiskLow,
			Enabled:        false,
			BuiltIn:        true,
		},
		// Phase 6A high-alpha primary & fast-lane sources (appended after indices 0..10 for compatibility).
		{
			ID:             "treeofalpha-ws",
			Name:           "Tree of Alpha Breaking Wire (WS)",
			Kind:           KindTreeOfAlphaWS,
			Endpoint:       "wss://news.treeofalpha.com/ws",
			Category:       CategoryCrypto,
			Region:         RegionGlobal,
			Lane:           LaneFast,
			PackID:         "crypto-fast-lane",
			Tier:           TierEstablished,
			SourceType:     "wire",
			PropagandaRisk: RiskLow,
			Enabled:        false,
			BuiltIn:        true,
		},
		{
			ID:             "bluesky-jetstream",
			Name:           "Bluesky Jetstream Markets Firehose (WS)",
			Kind:           KindBlueskyJetstream,
			Endpoint:       "wss://jetstream2.us-east.bsky.network/subscribe?wantedCollections=app.bsky.feed.post",
			Category:       CategoryMacro,
			Region:         RegionGlobal,
			Lane:           LaneFast,
			PackID:         "",
			Tier:           TierSpecialty,
			SourceType:     "other",
			PropagandaRisk: RiskUnknown,
			Enabled:        false,
			BuiltIn:        true,
		},
		{
			ID:              "boe-press",
			Name:            "Bank of England News",
			Kind:            KindRSS,
			Endpoint:        "https://www.bankofengland.co.uk/rss/news",
			Category:        CategoryMacro,
			Region:          RegionEU,
			Lane:            LaneBroad,
			PackID:          "core-macro",
			Tier:            TierWire,
			SourceType:      "gov",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 300,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "boj-press",
			Name:            "Bank of Japan Releases",
			Kind:            KindRSS,
			Endpoint:        "https://www.boj.or.jp/en/rss/whatsnew.xml",
			Category:        CategoryMacro,
			Region:          RegionAPAC,
			Lane:            LaneBroad,
			PackID:          "core-macro",
			Tier:            TierWire,
			SourceType:      "gov",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 300,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "globenewswire-crypto",
			Name:            "GlobeNewswire Public Crypto & FinTech",
			Kind:            KindRSS,
			Endpoint:        "https://www.globenewswire.com/RssFeed/subjectcode/25-Blockchain%20and%20Cryptocurrency/feedTitle/GlobeNewswire%20-%20Blockchain%20and%20Cryptocurrency",
			Category:        CategoryCrypto,
			Region:          RegionGlobal,
			Lane:            LaneBroad,
			PackID:          "crypto-fast-lane",
			Tier:            TierEstablished,
			SourceType:      "wire",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 180,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "coindesk-rss",
			Name:            "CoinDesk Markets",
			Kind:            KindRSS,
			Endpoint:        "https://www.coindesk.com/arc/outboundfeeds/rss/",
			Category:        CategoryCrypto,
			Region:          RegionGlobal,
			Lane:            LaneBroad,
			PackID:          "crypto-fast-lane",
			Tier:            TierEstablished,
			SourceType:      "market",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 600,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "theblock-rss",
			Name:            "The Block Crypto",
			Kind:            KindRSS,
			Endpoint:        "https://www.theblock.co/rss.xml",
			Category:        CategoryCrypto,
			Region:          RegionGlobal,
			Lane:            LaneBroad,
			PackID:          "crypto-fast-lane",
			Tier:            TierEstablished,
			SourceType:      "market",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 180,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "cisa-advisories",
			Name:            "CISA Cyber Advisories",
			Kind:            KindRSS,
			Endpoint:        "https://www.cisa.gov/cybersecurity-advisories/all.xml",
			Category:        CategoryPolicy,
			Region:          RegionNA,
			Lane:            LaneBroad,
			PackID:          "geo-energy",
			Tier:            TierWire,
			SourceType:      "gov",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 300,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "eia-energy",
			Name:            "US EIA Energy Today",
			Kind:            KindRSS,
			Endpoint:        "https://www.eia.gov/rss/todayinenergy.xml",
			Category:        CategoryEnergy,
			Region:          RegionNA,
			Lane:            LaneBroad,
			PackID:          "geo-energy",
			Tier:            TierWire,
			SourceType:      "gov",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 300,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "cryptopanic",
			Name:            "CryptoPanic Fast Wire",
			Kind:            KindCryptoPanic,
			Endpoint:        "https://cryptopanic.com/api/v1/posts/?public=true",
			Category:        CategoryCrypto,
			Region:          RegionGlobal,
			Lane:            LaneFast,
			PackID:          "crypto-fast-lane",
			Tier:            TierEstablished,
			SourceType:      "market",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 60,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:             "polymarket-clob-ws",
			Name:           "Polymarket Live Odds WS",
			Kind:           KindPolymarketWS,
			Endpoint:       "wss://ws-subscriptions-clob.polymarket.com/ws/market",
			Category:       CategoryPrediction,
			Region:         RegionGlobal,
			Lane:           LaneFast,
			PackID:         "prediction-odds",
			Tier:           TierWire,
			SourceType:     "market",
			PropagandaRisk: RiskLow,
			Enabled:        false,
			BuiltIn:        true,
		},
		// Phase 6C public breaking-news Telegram channels (zero bot token required, 0-by-default).
		{
			ID:              "tg-watcherguru",
			Name:            "Telegram · WatcherGuru",
			Kind:            KindTelegramChannel,
			Endpoint:        "https://t.me/s/WatcherGuru",
			Category:        CategoryCrypto,
			Region:          RegionGlobal,
			Lane:            LaneFast,
			PackID:          "telegram-breaking",
			Tier:            TierEstablished,
			SourceType:      "wire",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 60,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "tg-bnonews",
			Name:            "Telegram · BNO News",
			Kind:            KindTelegramChannel,
			Endpoint:        "https://t.me/s/BNONews",
			Category:        CategoryMacro,
			Region:          RegionGlobal,
			Lane:            LaneFast,
			PackID:          "telegram-breaking",
			Tier:            TierWire,
			SourceType:      "wire",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 60,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "tg-spectatorindex",
			Name:            "Telegram · Spectator Index",
			Kind:            KindTelegramChannel,
			Endpoint:        "https://t.me/s/spectatorindex",
			Category:        CategoryGeopolitics,
			Region:          RegionGlobal,
			Lane:            LaneFast,
			PackID:          "telegram-breaking",
			Tier:            TierSpecialty,
			SourceType:      "intel",
			PropagandaRisk:  RiskMedium,
			PollIntervalSec: 60,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "tg-liveuamap",
			Name:            "Telegram · LiveUAMap",
			Kind:            KindTelegramChannel,
			Endpoint:        "https://t.me/s/LiveUAMap",
			Category:        CategoryConflict,
			Region:          RegionGlobal,
			Lane:            LaneFast,
			PackID:          "telegram-breaking",
			Tier:            TierSpecialty,
			SourceType:      "intel",
			PropagandaRisk:  RiskMedium,
			PollIntervalSec: 60,
			Enabled:         false,
			BuiltIn:         true,
		},
		{
			ID:              "tg-thehackernews",
			Name:            "Telegram · The Hacker News",
			Kind:            KindTelegramChannel,
			Endpoint:        "https://t.me/s/thehackernews",
			Category:        CategoryPolicy,
			Region:          RegionGlobal,
			Lane:            LaneFast,
			PackID:          "telegram-breaking",
			Tier:            TierSpecialty,
			SourceType:      "intel",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 90,
			Enabled:         false,
			BuiltIn:         true,
		},
	}
	sources := append(base, curatedCatalogSources()...)
	out := sources[:0]
	for _, src := range sources {
		if publicSource(src) {
			out = append(out, src)
		}
	}
	return out
}

func makeEventID(sourceID, urlOrKey, title string) string {
	return news.Hash([]byte(sourceID + ":" + urlOrKey + ":" + title))[:24]
}

func trimText(s string, max int) string {
	cleaned := strings.TrimSpace(s)
	if len(cleaned) <= max {
		return cleaned
	}
	return strings.TrimSpace(cleaned[:max])
}

func parseFlexibleTimestamp(raw string, fallback int64) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"20060102T150405Z",
		"20060102150405",
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.Unix()
			if u > fallback {
				return fallback
			}
			return u
		}
	}
	return fallback
}

// ParseGDELTJSON parses GDELT v2 Doc ArtList JSON payloads into untrusted IntelEvents.
func ParseGDELTJSON(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	var doc struct {
		Articles []struct {
			URL           string `json:"url"`
			Title         string `json:"title"`
			SeenDate      string `json:"seendate"`
			Domain        string `json:"domain"`
			SourceCountry string `json:"sourcecountry"`
		} `json:"articles"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode GDELT JSON: %w", err)
	}
	events := make([]IntelEvent, 0, len(doc.Articles))
	for i, art := range doc.Articles {
		if i >= 40 {
			break
		}
		title := trimText(art.Title, 280)
		if title == "" {
			continue
		}
		safeURL := ValidateEventURL(art.URL)
		pubAt := parseFlexibleTimestamp(art.SeenDate, now)
		locRegion, country, lat, lon := InferLocation(title+" "+art.SourceCountry, src.Region)
		events = append(events, IntelEvent{
			ID:          makeEventID(src.ID, safeURL, title),
			SourceID:    src.ID,
			SourceName:  src.Name,
			Category:    src.Category,
			Title:       title,
			Summary:     trimText(art.Domain, 120),
			URL:         safeURL,
			Region:      locRegion,
			CountryCode: country,
			Lat:         lat,
			Lon:         lon,
			Tickers:     ExtractTickers(title),
			PublishedAt: pubAt,
			IngestedAt:  now,
			Untrusted:   true,
		})
	}
	return events, nil
}

// ParseUSGSGeoJSON parses USGS earthquake GeoJSON feature collections.
func ParseUSGSGeoJSON(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	var fc struct {
		Features []struct {
			ID         string `json:"id"`
			Properties struct {
				Mag   float64 `json:"mag"`
				Place string  `json:"place"`
				Title string  `json:"title"`
				Time  int64   `json:"time"`
				URL   string  `json:"url"`
			} `json:"properties"`
			Geometry struct {
				Coordinates []float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	if err := json.Unmarshal(raw, &fc); err != nil {
		return nil, fmt.Errorf("decode USGS GeoJSON: %w", err)
	}
	out := make([]IntelEvent, 0, len(fc.Features))
	for i, feat := range fc.Features {
		if i >= 40 {
			break
		}
		title := trimText(feat.Properties.Title, 280)
		if title == "" {
			title = trimText(feat.Properties.Place, 280)
		}
		if title == "" {
			continue
		}
		var lat, lon float64
		if len(feat.Geometry.Coordinates) >= 2 {
			lon = feat.Geometry.Coordinates[0]
			lat = feat.Geometry.Coordinates[1]
		}
		reg, country, infLat, infLon := InferLocation(feat.Properties.Place, RegionAPAC)
		if math.Abs(lat) <= 90 && math.Abs(lon) <= 180 && (lat != 0 || lon != 0) {
			lat, lon = sanitizeCoord(lat, lon, reg)
		} else {
			lat, lon = infLat, infLon
		}
		pubAt := now
		if feat.Properties.Time > 0 {
			sec := feat.Properties.Time / 1000
			if sec <= now {
				pubAt = sec
			}
		}
		mag := feat.Properties.Mag
		if math.IsNaN(mag) || math.IsInf(mag, 0) {
			mag = 0
		}
		summary := fmt.Sprintf("M%.1f %s", mag, trimText(feat.Properties.Place, 160))
		safeURL := ValidateEventURL(feat.Properties.URL)
		out = append(out, IntelEvent{
			ID:          makeEventID(src.ID, feat.ID, title),
			SourceID:    src.ID,
			SourceName:  src.Name,
			Category:    CategorySeismic,
			Title:       title,
			Summary:     summary,
			URL:         safeURL,
			Region:      reg,
			CountryCode: country,
			Lat:         lat,
			Lon:         lon,
			Tickers:     ExtractTickers(title + " " + summary),
			PublishedAt: pubAt,
			IngestedAt:  now,
			Untrusted:   true,
		})
	}
	return out, nil
}

// ParsePolymarketJSON parses public Polymarket Gamma markets API arrays or {data:[]} envelopes.
func ParsePolymarketJSON(raw []byte, now int64) ([]PredictionMarket, error) {
	type rawPoly struct {
		ID            string          `json:"id"`
		Slug          string          `json:"slug"`
		Question      string          `json:"question"`
		Category      string          `json:"category"`
		OutcomePrices json.RawMessage `json:"outcomePrices"`
		ClobTokenIDs  json.RawMessage `json:"clobTokenIds"`
		Volume24hr    any             `json:"volume24hr"`
		Liquidity     any             `json:"liquidity"`
		OneDayChange  any             `json:"oneDayPriceChange"`
		EndDate       string          `json:"endDate"`
		Closed        *bool           `json:"closed"`
		Active        *bool           `json:"active"`
	}
	var items []rawPoly
	if err := json.Unmarshal(raw, &items); err != nil {
		var env struct {
			Data []rawPoly `json:"data"`
		}
		if err2 := json.Unmarshal(raw, &env); err2 != nil {
			return nil, fmt.Errorf("decode Polymarket JSON: %w", err)
		}
		items = env.Data
	}

	nowTime := time.Unix(now, 0).UTC()
	out := make([]PredictionMarket, 0, len(items))
	for _, it := range items {
		if len(out) >= 80 {
			break
		}
		if it.Closed != nil && *it.Closed {
			continue
		}
		if it.Active != nil && !*it.Active {
			continue
		}
		q := trimText(it.Question, 280)
		if q == "" {
			continue
		}
		yesProb := parsePolymarketYesProb(it.OutcomePrices)
		if yesProb >= 0.995 || yesProb <= 0.005 {
			continue
		}
		endDate := trimText(it.EndDate, 64)
		if endT, ok := ParsePredictionEndTime(endDate); ok && endT.Before(nowTime.Add(-5*time.Minute)) {
			continue
		}
		noProb := clamp01(1 - yesProb)
		yesTok, noTok := parsePolymarketTokenIDs(it.ClobTokenIDs)
		slug := trimText(it.Slug, 120)
		id := trimText(it.ID, 64)
		if id == "" {
			id = news.Hash([]byte("poly:" + slug + ":" + q))[:16]
		}
		cat := inferPredictionCategory(q, it.Category)
		reg, _, lat, lon := InferLocation(q, RegionGlobal)
		url := ""
		if slug != "" {
			url = ValidateEventURL("https://polymarket.com/event/" + slug)
		}
		vol := math.Max(0, parseFlexibleFloat(it.Volume24hr))
		liq := math.Max(0, parseFlexibleFloat(it.Liquidity))
		chg := parseFlexibleFloat(it.OneDayChange)
		if math.IsNaN(chg) || math.IsInf(chg, 0) {
			chg = 0
		}
		out = append(out, PredictionMarket{
			ID:         "poly-" + id,
			Venue:      VenuePolymarket,
			Slug:       slug,
			Question:   q,
			Category:   cat,
			YesProb:    clamp01(yesProb),
			NoProb:     noProb,
			Volume24h:  math.Round(vol*100) / 100,
			Liquidity:  math.Round(liq*100) / 100,
			Change24h:  math.Round(chg*1000) / 1000,
			URL:        url,
			EndDate:    trimText(it.EndDate, 64),
			Tickers:    ExtractTickers(q),
			Region:     reg,
			Lat:        lat,
			Lon:        lon,
			YesTokenID: yesTok,
			NoTokenID:  noTok,
			UpdatedAt:  now,
		})
	}
	return out, nil
}

func parsePolymarketTokenIDs(raw json.RawMessage) (string, string) {
	if len(raw) == 0 {
		return "", ""
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err != nil {
		var encoded string
		if err2 := json.Unmarshal(raw, &encoded); err2 == nil && strings.TrimSpace(encoded) != "" {
			_ = json.Unmarshal([]byte(encoded), &arr)
		}
	}
	var yesTok, noTok string
	if len(arr) > 0 {
		yesTok = trimText(arr[0], 128)
	}
	if len(arr) > 1 {
		noTok = trimText(arr[1], 128)
	}
	return yesTok, noTok
}

func parsePolymarketYesProb(raw json.RawMessage) float64 {
	if len(raw) == 0 {
		return 0.5
	}
	var arr []any
	if err := json.Unmarshal(raw, &arr); err == nil && len(arr) > 0 {
		return clamp01(parseFlexibleFloat(arr[0]))
	}
	var encodedStr string
	if err := json.Unmarshal(raw, &encodedStr); err == nil && strings.TrimSpace(encodedStr) != "" {
		var inner []any
		if err2 := json.Unmarshal([]byte(encodedStr), &inner); err2 == nil && len(inner) > 0 {
			return clamp01(parseFlexibleFloat(inner[0]))
		}
	}
	return 0.5
}

func inferPredictionCategory(question, rawCat string) string {
	qLower := strings.ToLower(question + " " + rawCat)
	switch {
	case strings.Contains(qLower, "btc") || strings.Contains(qLower, "bitcoin") || strings.Contains(qLower, "eth") || strings.Contains(qLower, "sol") || strings.Contains(qLower, "crypto"):
		return CategoryCrypto
	case strings.Contains(qLower, "fed") || strings.Contains(qLower, "cpi") || strings.Contains(qLower, "rate") || strings.Contains(qLower, "gdp") || strings.Contains(qLower, "ecb"):
		return CategoryMacro
	case strings.Contains(qLower, "oil") || strings.Contains(qLower, "opec") || strings.Contains(qLower, "energy"):
		return CategoryEnergy
	case strings.Contains(qLower, "war") || strings.Contains(qLower, "ceasefire") || strings.Contains(qLower, "election") || strings.Contains(qLower, "tariff"):
		return CategoryGeopolitics
	default:
		if norm := NormalizeCategory(rawCat); norm != "" {
			return norm
		}
		return CategoryPrediction
	}
}

// ParseRSSOrAtom delegates canonical feeds to internal/news.ParseFeed and accepts
// safe public HTTPS feeds exceeding internal/news's strict 64KiB/queryless limits while
// strictly refusing XML DTDs, entities, directives, or non-xml processing instructions.
func ParseRSSOrAtom(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	if len(raw) == 0 || len(raw) > maxResponseBytes {
		return nil, errors.New("RSS payload outside bounds")
	}
	// Reject HTML/Cloudflare interstitials before XML decode.
	if !LooksLikeFeedXML(raw) {
		return nil, errors.New("payload is not valid RSS/Atom/Sitemap XML")
	}
	// First enforce XML structural safety before any decode (rejects DTDs/XXE/excessive depth).
	if err := checkSafeXMLTokens(raw); err != nil {
		return nil, err
	}

	var canonical []IntelEvent
	if len(raw) <= 65536 {
		fetchSeed := news.Fetch{
			SourceID:      src.ID,
			URL:           src.Endpoint,
			MaxAgeSeconds: 14 * 24 * 3600,
			CreatedAt:     now,
		}
		if parsed, err := news.ParseFeed(raw, fetchSeed, now, func(t string) bool { return strings.TrimSpace(t) != "" }); err == nil && len(parsed.Items) > 0 {
			events := make([]IntelEvent, 0, len(parsed.Items))
			for _, item := range parsed.Items {
				gatedURL, linkOK := CheckPublisherLinkGate(src, item.URL)
				cleanTitle := StripUntrustedMarkup(item.Title, 280)
				if cleanTitle == "" {
					continue
				}
				reg, country, lat, lon := InferLocation(cleanTitle, src.Region)
				events = append(events, IntelEvent{
					ID:           makeEventID(src.ID, item.URL, cleanTitle),
					SourceID:     src.ID,
					SourceName:   src.Name,
					Category:     src.Category,
					Title:        cleanTitle,
					URL:          gatedURL,
					LinkVerified: linkOK,
					Region:       reg,
					CountryCode:  country,
					Lat:          lat,
					Lon:          lon,
					Tickers:      ExtractTickers(cleanTitle),
					PublishedAt:  item.PublishedAt,
					IngestedAt:   now,
					Untrusted:    true,
				})
			}
			// The small-feed parser omits summaries. Recover explicit
			// editorial notices without broadening the set of admitted items.
			lower := bytes.ToLower(raw)
			if !bytes.Contains(lower, []byte("retract")) && !bytes.Contains(lower, []byte("withdraw")) && !bytes.Contains(lower, []byte("correction")) {
				return events, nil
			}
			canonical = events
		}
	}

	type rawFeedItem struct {
		title string
		link  string
		pub   string
		desc  string
	}
	var items []rawFeedItem

	var rss struct {
		XMLName  xml.Name `xml:"rss"`
		Channels []struct {
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				PubDate     string `xml:"pubDate"`
				Description string `xml:"description"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if decodeXMLWithCharset(raw, &rss) == nil && rss.XMLName.Local == "rss" && len(rss.Channels) > 0 {
		for _, it := range rss.Channels[0].Items {
			items = append(items, rawFeedItem{title: it.Title, link: it.Link, pub: it.PubDate, desc: it.Description})
		}
	} else {
		var atom struct {
			XMLName xml.Name `xml:"feed"`
			Entries []struct {
				Title     string `xml:"title"`
				Summary   string `xml:"summary"`
				Published string `xml:"published"`
				Updated   string `xml:"updated"`
				Links     []struct {
					Href string `xml:"href,attr"`
					Rel  string `xml:"rel,attr"`
				} `xml:"link"`
			} `xml:"entry"`
		}
		if err := decodeXMLWithCharset(raw, &atom); err == nil && atom.XMLName.Local == "feed" {
			for _, ent := range atom.Entries {
				link := ""
				for _, l := range ent.Links {
					rel := strings.ToLower(strings.TrimSpace(l.Rel))
					if rel == "alternate" {
						link = l.Href
						break
					}
					if rel == "" && link == "" {
						link = l.Href
					}
				}
				pub := strings.TrimSpace(ent.Published)
				if pub == "" {
					pub = strings.TrimSpace(ent.Updated)
				}
				items = append(items, rawFeedItem{title: ent.Title, link: link, pub: pub, desc: ent.Summary})
			}
		} else {
			// RSS 1.0 / RDF (<rdf:RDF>) used by central banks such as BIS speeches.
			var rdf struct {
				XMLName xml.Name `xml:"RDF"`
				Items   []struct {
					About       string `xml:"about,attr"`
					Title       string `xml:"title"`
					Link        string `xml:"link"`
					Description string `xml:"description"`
					DCDate      string `xml:"http://purl.org/dc/elements/1.1/ date"`
					Date        string `xml:"date"`
				} `xml:"item"`
			}
			if err := decodeXMLWithCharset(raw, &rdf); err != nil || rdf.XMLName.Local != "RDF" {
				return nil, errors.New("unsupported or invalid RSS/Atom feed")
			}
			for _, it := range rdf.Items {
				link := strings.TrimSpace(it.Link)
				if link == "" {
					link = strings.TrimSpace(it.About)
				}
				pub := strings.TrimSpace(it.DCDate)
				if pub == "" {
					pub = strings.TrimSpace(it.Date)
				}
				items = append(items, rawFeedItem{title: it.Title, link: link, pub: pub, desc: it.Description})
			}
		}
	}

	if canonical != nil {
		notices := make(map[string]string)
		for _, item := range items {
			text := StripUntrustedMarkup(item.desc, 280)
			if isWithdrawal(text) || strings.HasPrefix(strings.ToLower(text), "correction:") {
				notices[makeEventID(src.ID, strings.TrimSpace(item.link), StripUntrustedMarkup(item.title, 280))] = text
			}
		}
		for i := range canonical {
			canonical[i].Summary = notices[canonical[i].ID]
		}
		return canonical, nil
	}

	events := make([]IntelEvent, 0, len(items))
	for _, it := range items {
		if len(events) >= 40 {
			break
		}
		title := StripUntrustedMarkup(it.title, 280)
		safeURL := ValidateEventURL(it.link)
		if title == "" || safeURL == "" {
			continue
		}
		gatedURL, linkOK := CheckPublisherLinkGate(src, safeURL)
		desc := StripUntrustedMarkup(it.desc, 280)
		pubAt := parseFlexibleTimestamp(it.pub, now)
		reg, country, lat, lon := InferLocation(title+" "+desc, src.Region)
		events = append(events, IntelEvent{
			ID:           makeEventID(src.ID, safeURL, title),
			SourceID:     src.ID,
			SourceName:   src.Name,
			Category:     src.Category,
			Title:        title,
			Summary:      desc,
			URL:          gatedURL,
			LinkVerified: linkOK,
			Region:       reg,
			CountryCode:  country,
			Lat:          lat,
			Lon:          lon,
			Tickers:      ExtractTickers(title + " " + desc),
			PublishedAt:  pubAt,
			IngestedAt:   now,
			Untrusted:    true,
		})
	}
	return events, nil
}

type latin1Reader struct {
	src io.Reader
	buf []byte
}

func (r *latin1Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if cap(r.buf) < len(p)/2+1 {
		r.buf = make([]byte, len(p)/2+1)
	}
	maxIn := len(p) / 2
	if maxIn < 1 {
		maxIn = 1
	}
	n, err := r.src.Read(r.buf[:maxIn])
	out := 0
	for i := 0; i < n; i++ {
		b := r.buf[i]
		if b < 0x80 {
			p[out] = b
			out++
		} else {
			p[out] = 0xC0 | (b >> 6)
			p[out+1] = 0x80 | (b & 0x3F)
			out += 2
		}
	}
	return out, err
}

func xmlCharsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252", "us-ascii", "ascii":
		return &latin1Reader{src: input}, nil
	default:
		return nil, fmt.Errorf("unsupported xml charset %q", charset)
	}
}

func decodeXMLWithCharset(raw []byte, dst any) error {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.CharsetReader = xmlCharsetReader
	return dec.Decode(dst)
}

func checkSafeXMLTokens(raw []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.CharsetReader = xmlCharsetReader
	depth, tokens, roots := 0, 0, 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("invalid feed XML")
		}
		tokens++
		if tokens > 32768 {
			return errors.New("feed XML token bound exceeded")
		}
		switch x := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
			}
			depth++
			if depth > 24 {
				return errors.New("feed XML nesting bound exceeded")
			}
		case xml.EndElement:
			depth--
		case xml.Directive:
			return errors.New("XML directives refused")
		case xml.ProcInst:
			if x.Target != "xml" && x.Target != "xml-stylesheet" {
				return errors.New("XML processing instruction refused")
			}
		}
	}
	if roots != 1 || depth != 0 {
		return errors.New("incomplete XML feed document")
	}
	return nil
}

// ParseCustomJSONFeed parses clean-room custom JSON event feeds.
func ParseCustomJSONFeed(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	type rawSidecarItem struct {
		ID          string   `json:"id"`
		Title       string   `json:"title"`
		Summary     string   `json:"summary"`
		URL         string   `json:"url"`
		Category    string   `json:"category"`
		Region      string   `json:"region"`
		Lat         float64  `json:"lat"`
		Lon         float64  `json:"lon"`
		PublishedAt any      `json:"publishedAt"`
		Tickers     []string `json:"tickers"`
	}
	var items []rawSidecarItem
	var env struct {
		Events []rawSidecarItem `json:"events"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Events != nil {
		items = env.Events
	} else if err2 := json.Unmarshal(raw, &items); err2 != nil {
		return nil, fmt.Errorf("decode sidecar JSON: %w", err2)
	}

	out := make([]IntelEvent, 0, len(items))
	for i, it := range items {
		if i >= 60 {
			break
		}
		title := trimText(it.Title, 280)
		if title == "" {
			continue
		}
		cat := NormalizeCategory(it.Category)
		if cat == "" {
			cat = src.Category
		}
		defaultReg := NormalizeRegion(it.Region)
		if defaultReg == "" {
			defaultReg = src.Region
		}
		reg, country, infLat, infLon := InferLocation(title+" "+it.Summary, defaultReg)
		lat, lon := sanitizeCoord(it.Lat, it.Lon, reg)
		if it.Lat == 0 && it.Lon == 0 {
			lat, lon = infLat, infLon
		}
		tickSet := make(map[string]bool)
		for _, tk := range ExtractTickers(title + " " + it.Summary) {
			tickSet[tk] = true
		}
		for _, rawTk := range it.Tickers {
			if norm := NormalizeTicker(rawTk); norm != "" {
				tickSet[norm] = true
			}
		}
		var tickers []string
		for tk := range tickSet {
			tickers = append(tickers, tk)
		}
		sort.Strings(tickers)
		id := trimText(it.ID, 64)
		safeURL := ValidateEventURL(it.URL)
		if id == "" {
			id = makeEventID(src.ID, safeURL, title)
		}
		pubAt := now
		if num := parseFlexibleFloat(it.PublishedAt); num > 0 {
			if num >= 1e12 {
				num /= 1000.0
			}
			pubAt = int64(num)
			if pubAt > now {
				pubAt = now
			}
		} else if s, ok := it.PublishedAt.(string); ok {
			pubAt = parseFlexibleTimestamp(s, now)
		}
		out = append(out, IntelEvent{
			ID:          id,
			SourceID:    src.ID,
			SourceName:  src.Name,
			Category:    cat,
			Title:       title,
			Summary:     trimText(it.Summary, 280),
			URL:         safeURL,
			Region:      reg,
			CountryCode: country,
			Lat:         lat,
			Lon:         lon,
			Tickers:     tickers,
			PublishedAt: pubAt,
			IngestedAt:  now,
			Untrusted:   true,
		})
	}
	return out, nil
}

// ParseWorldBankJSON parses World Bank v2 indicator JSON arrays into normalized macro events.
func ParseWorldBankJSON(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("empty world bank payload")
	}
	var outer []json.RawMessage
	if err := json.Unmarshal(raw, &outer); err != nil || len(outer) < 2 {
		return nil, errors.New("expected world bank v2 array payload")
	}
	var rows []struct {
		Indicator struct {
			ID    string `json:"id"`
			Value string `json:"value"`
		} `json:"indicator"`
		Country struct {
			ID    string `json:"id"`
			Value string `json:"value"`
		} `json:"country"`
		CountryISO3 string   `json:"countryiso3code"`
		Date        string   `json:"date"`
		Value       *float64 `json:"value"`
	}
	if err := json.Unmarshal(outer[1], &rows); err != nil {
		return nil, err
	}

	out := make([]IntelEvent, 0, len(rows))
	for _, r := range rows {
		if r.Value == nil || math.IsNaN(*r.Value) || math.IsInf(*r.Value, 0) {
			continue
		}
		if len(out) >= 30 {
			break
		}
		countryName := trimText(r.Country.Value, 64)
		indName := trimText(r.Indicator.Value, 96)
		if countryName == "" || indName == "" {
			continue
		}
		title := trimText(fmt.Sprintf("%s %s: %.2f%% (%s)", countryName, indName, *r.Value, trimText(r.Date, 16)), 280)
		reg, cc, lat, lon := InferLocation(countryName+" "+r.CountryISO3, src.Region)
		out = append(out, IntelEvent{
			ID:          makeEventID(src.ID, r.CountryISO3+":"+r.Indicator.ID+":"+r.Date, title),
			SourceID:    src.ID,
			SourceName:  src.Name,
			Category:    CategoryMacro,
			Title:       title,
			Summary:     trimText(fmt.Sprintf("World Bank %s reading for %s (%s)", r.Indicator.ID, countryName, r.Date), 280),
			URL:         ValidateEventURL(src.Endpoint),
			Region:      reg,
			CountryCode: cc,
			Lat:         lat,
			Lon:         lon,
			Tickers:     ExtractTickers(title),
			PublishedAt: now,
			IngestedAt:  now,
			Untrusted:   true,
		})
	}
	return out, nil
}

// ParseConflictJSON parses UCDP GED (`Result`) and ACLED (`data`) conflict feeds cleanly.
func ParseConflictJSON(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("empty conflict payload")
	}
	var envelope struct {
		Result []struct {
			ID        any     `json:"id"`
			Country   string  `json:"country"`
			Region    string  `json:"region"`
			SideA     string  `json:"side_a"`
			SideB     string  `json:"side_b"`
			DateStart string  `json:"date_start"`
			Best      float64 `json:"best"`
			Latitude  any     `json:"latitude"`
			Longitude any     `json:"longitude"`
			WhereDesc string  `json:"where_description"`
		} `json:"Result"`
		Data []struct {
			EventID    string `json:"event_id_cnty"`
			EventDate  string `json:"event_date"`
			EventType  string `json:"event_type"`
			Country    string `json:"country"`
			Region     string `json:"region"`
			Location   string `json:"location"`
			Notes      string `json:"notes"`
			Fatalities any    `json:"fatalities"`
			Latitude   any    `json:"latitude"`
			Longitude  any    `json:"longitude"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}

	out := make([]IntelEvent, 0, len(envelope.Result)+len(envelope.Data))
	for _, item := range envelope.Result {
		if len(out) >= 40 {
			break
		}
		place := trimText(strings.TrimSpace(item.WhereDesc+" "+item.Country), 120)
		title := trimText(fmt.Sprintf("Conflict: %s vs %s in %s", trimText(item.SideA, 48), trimText(item.SideB, 48), place), 280)
		if title == "" {
			continue
		}
		reg, cc, infLat, infLon := InferLocation(place+" "+item.Region, src.Region)
		latF := parseFlexibleFloat(item.Latitude)
		lonF := parseFlexibleFloat(item.Longitude)
		lat, lon := sanitizeCoord(latF, lonF, reg)
		if latF == 0 && lonF == 0 {
			lat, lon = infLat, infLon
		}
		urgency := 0.55
		if item.Best >= 10 {
			urgency = 0.90
		} else if item.Best >= 1 {
			urgency = 0.72
		}
		out = append(out, IntelEvent{
			ID:          makeEventID(src.ID, fmt.Sprint(item.ID), title),
			SourceID:    src.ID,
			SourceName:  src.Name,
			Category:    CategoryConflict,
			Title:       title,
			Summary:     trimText(fmt.Sprintf("UCDP recorded incident (%s, %.0f reported fatalities)", item.DateStart, math.Max(0, item.Best)), 280),
			URL:         ValidateEventURL(src.Endpoint),
			Region:      reg,
			CountryCode: cc,
			Lat:         lat,
			Lon:         lon,
			Tickers:     ExtractTickers(title),
			PublishedAt: parseFlexibleTimestamp(item.DateStart, now),
			IngestedAt:  now,
			Urgency:     urgency,
			Untrusted:   true,
		})
	}
	for _, item := range envelope.Data {
		if len(out) >= 40 {
			break
		}
		place := trimText(strings.TrimSpace(item.Location+" "+item.Country), 120)
		title := trimText(fmt.Sprintf("%s in %s", trimText(item.EventType, 64), place), 280)
		if title == "" {
			continue
		}
		reg, cc, infLat, infLon := InferLocation(place+" "+item.Region+" "+item.Notes, src.Region)
		latF := parseFlexibleFloat(item.Latitude)
		lonF := parseFlexibleFloat(item.Longitude)
		lat, lon := sanitizeCoord(latF, lonF, reg)
		if latF == 0 && lonF == 0 {
			lat, lon = infLat, infLon
		}
		fat := parseFlexibleFloat(item.Fatalities)
		urgency := 0.52
		if fat >= 10 {
			urgency = 0.88
		} else if fat >= 1 {
			urgency = 0.70
		}
		out = append(out, IntelEvent{
			ID:          makeEventID(src.ID, item.EventID, title),
			SourceID:    src.ID,
			SourceName:  src.Name,
			Category:    CategoryConflict,
			Title:       title,
			Summary:     trimText(item.Notes, 280),
			URL:         ValidateEventURL(src.Endpoint),
			Region:      reg,
			CountryCode: cc,
			Lat:         lat,
			Lon:         lon,
			Tickers:     ExtractTickers(title + " " + item.Notes),
			PublishedAt: parseFlexibleTimestamp(item.EventDate, now),
			IngestedAt:  now,
			Urgency:     urgency,
			Untrusted:   true,
		})
	}
	return out, nil
}

// Apply the same scope to fresh catalogs and saved configurations.
func publicSource(src SourceConfig) bool {
	// The retired local sidecar used a kind still supported for custom feeds.
	if src.BuiltIn && (src.ID == "kalshi-open" || src.ID == "worldmonitor-local") {
		return false
	}
	return validKinds[src.Kind] && src.Category != CategoryEquities && src.PackID != "sec-filings" && src.PackID != "equities-wires" && src.PackID != "ai-semis-tech"
}
