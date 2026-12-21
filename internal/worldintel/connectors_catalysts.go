package worldintel

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var (
	reSEC8KItemCode = regexp.MustCompile(`(?i)\bItem\s+(1\.01|1\.02|2\.02|4\.02|5\.02|7\.01|8\.01)\b`)
	reSECTickerHint = regexp.MustCompile(`\(([A-Z]{1,5})\)`)
)

// ParseFinnhubNewsJSON parses Finnhub /api/v1/news or /company-news JSON arrays (BYOK).
func ParseFinnhubNewsJSON(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	var items []struct {
		ID       int64  `json:"id"`
		Category string `json:"category"`
		Datetime int64  `json:"datetime"`
		Headline string `json:"headline"`
		Related  string `json:"related"`
		Source   string `json:"source"`
		Summary  string `json:"summary"`
		URL      string `json:"url"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decode Finnhub JSON: %w", err)
	}
	out := make([]IntelEvent, 0, len(items))
	for i, it := range items {
		if i >= 40 {
			break
		}
		title := StripUntrustedMarkup(it.Headline, 280)
		if title == "" {
			continue
		}
		summary := StripUntrustedMarkup(it.Summary, 360)
		safeURL := ValidateEventURL(it.URL)
		pubAt := it.Datetime
		if pubAt <= 0 || pubAt > now {
			pubAt = now
		}
		tickers := ExtractTickers(title + " " + summary)
		for _, part := range strings.Split(it.Related, ",") {
			if tk := NormalizeTicker(part); tk != "" {
				tickers = append(tickers, tk)
			}
		}
		tickers = uniqueSortedStrings(tickers)
		cat := src.Category
		if cat == "" {
			cat = CategoryEquities
		}
		if strings.EqualFold(it.Category, "crypto") {
			cat = CategoryCrypto
		}
		reg, cc, lat, lon := InferLocation(title+" "+summary, src.Region)
		srcName := StripUntrustedMarkup(it.Source, 60)
		if srcName == "" {
			srcName = src.Name
		}
		out = append(out, IntelEvent{
			ID:           makeEventID(src.ID, fmt.Sprintf("fh:%d", it.ID), title),
			SourceID:     src.ID,
			SourceName:   srcName,
			Category:     cat,
			Title:        title,
			Summary:      summary,
			URL:          safeURL,
			LinkVerified: safeURL != "",
			Region:       reg,
			CountryCode:  cc,
			Lat:          lat,
			Lon:          lon,
			Tickers:      tickers,
			PublishedAt:  pubAt,
			IngestedAt:   now,
			Lane:         LaneFast,
			Catalyst:     DetectCatalyst(title, summary, src.Kind),
			Untrusted:    true,
		})
	}
	return out, nil
}

// ParseCryptoPanicJSON parses CryptoPanic /api/v1/posts/ JSON payloads (BYOK).
func ParseCryptoPanicJSON(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	var env struct {
		Results []struct {
			ID          int64  `json:"id"`
			Title       string `json:"title"`
			URL         string `json:"url"`
			PublishedAt string `json:"published_at"`
			Source      struct {
				Title  string `json:"title"`
				Domain string `json:"domain"`
			} `json:"source"`
			Currencies []struct {
				Code string `json:"code"`
			} `json:"currencies"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decode CryptoPanic JSON: %w", err)
	}
	out := make([]IntelEvent, 0, len(env.Results))
	for i, it := range env.Results {
		if i >= 40 {
			break
		}
		title := StripUntrustedMarkup(it.Title, 280)
		if title == "" {
			continue
		}
		safeURL := ValidateEventURL(it.URL)
		pubAt := parseFlexibleTimestamp(it.PublishedAt, now)
		tickers := ExtractTickers(title)
		for _, c := range it.Currencies {
			if tk := NormalizeTicker(c.Code); tk != "" {
				tickers = append(tickers, tk)
			}
		}
		tickers = uniqueSortedStrings(tickers)
		reg, cc, lat, lon := InferLocation(title, RegionGlobal)
		srcName := StripUntrustedMarkup(it.Source.Title, 60)
		if srcName == "" {
			srcName = src.Name
		}
		out = append(out, IntelEvent{
			ID:           makeEventID(src.ID, fmt.Sprintf("cp:%d", it.ID), title),
			SourceID:     src.ID,
			SourceName:   srcName,
			Category:     CategoryCrypto,
			Title:        title,
			Summary:      StripUntrustedMarkup(it.Source.Domain, 100),
			URL:          safeURL,
			LinkVerified: safeURL != "",
			Region:       reg,
			CountryCode:  cc,
			Lat:          lat,
			Lon:          lon,
			Tickers:      tickers,
			PublishedAt:  pubAt,
			IngestedAt:   now,
			Lane:         LaneBroad,
			Catalyst:     DetectCatalyst(title, "", src.Kind),
			Untrusted:    true,
		})
	}
	return out, nil
}

// ParseMarketauxNewsJSON parses Marketaux /v1/news/all JSON payloads with entity-tagged tickers.
func ParseMarketauxNewsJSON(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	var env struct {
		Data []struct {
			UUID        string `json:"uuid"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Snippet     string `json:"snippet"`
			URL         string `json:"url"`
			PublishedAt string `json:"published_at"`
			Source      string `json:"source"`
			Entities    []struct {
				Symbol string `json:"symbol"`
				Type   string `json:"type"`
			} `json:"entities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decode Marketaux JSON: %w", err)
	}
	out := make([]IntelEvent, 0, len(env.Data))
	for i, it := range env.Data {
		if i >= 40 {
			break
		}
		title := StripUntrustedMarkup(it.Title, 280)
		if title == "" {
			continue
		}
		rawSummary := strings.TrimSpace(it.Description)
		if rawSummary == "" {
			rawSummary = strings.TrimSpace(it.Snippet)
		}
		summary := StripUntrustedMarkup(rawSummary, 360)
		safeURL := ValidateEventURL(it.URL)
		pubAt := parseFlexibleTimestamp(it.PublishedAt, now)
		tickers := ExtractTickers(title + " " + summary)
		hasCrypto := false
		for _, ent := range it.Entities {
			if tk := NormalizeTicker(ent.Symbol); tk != "" {
				tickers = append(tickers, tk)
			}
			if strings.EqualFold(ent.Type, "cryptocurrency") {
				hasCrypto = true
			}
		}
		tickers = uniqueSortedStrings(tickers)
		cat := src.Category
		if cat == "" {
			cat = CategoryEquities
		}
		if hasCrypto {
			cat = CategoryCrypto
		}
		reg, cc, lat, lon := InferLocation(title+" "+summary, src.Region)
		srcName := StripUntrustedMarkup(it.Source, 60)
		if srcName == "" {
			srcName = src.Name
		}
		key := strings.TrimSpace(it.UUID)
		if key == "" {
			key = safeURL
		}
		out = append(out, IntelEvent{
			ID:           makeEventID(src.ID, "mx:"+key, title),
			SourceID:     src.ID,
			SourceName:   srcName,
			Category:     cat,
			Title:        title,
			Summary:      summary,
			URL:          safeURL,
			LinkVerified: safeURL != "",
			Region:       reg,
			CountryCode:  cc,
			Lat:          lat,
			Lon:          lon,
			Tickers:      tickers,
			PublishedAt:  pubAt,
			IngestedAt:   now,
			Lane:         LaneBroad,
			Catalyst:     DetectCatalyst(title, summary, src.Kind),
			Untrusted:    true,
		})
	}
	return out, nil
}
