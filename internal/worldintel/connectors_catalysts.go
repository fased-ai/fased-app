package worldintel

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	reSEC8KItemCode = regexp.MustCompile(`(?i)\bItem\s+(1\.01|1\.02|2\.02|4\.02|5\.02|7\.01|8\.01)\b`)
	reSECTickerHint = regexp.MustCompile(`\(([A-Z]{1,5})\)`)
)

// ParseSEC8KFeed parses SEC EDGAR Atom streams for Form 8-K, S-3, 424B5, and Schedule 13D/13G
// into structured catalyst events with item-level urgency classification.
func ParseSEC8KFeed(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	if len(raw) == 0 || len(raw) > maxResponseBytes {
		return nil, errors.New("SEC EDGAR feed payload outside bounds")
	}
	if !LooksLikeFeedXML(raw) {
		return nil, errors.New("SEC payload is not valid Atom XML")
	}
	if err := checkSafeXMLTokens(raw); err != nil {
		return nil, err
	}

	var atom struct {
		XMLName xml.Name `xml:"feed"`
		Entries []struct {
			ID       string `xml:"id"`
			Title    string `xml:"title"`
			Summary  string `xml:"summary"`
			Updated  string `xml:"updated"`
			Category struct {
				Term  string `xml:"term,attr"`
				Label string `xml:"label,attr"`
			} `xml:"category"`
			Links []struct {
				Href string `xml:"href,attr"`
				Rel  string `xml:"rel,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := decodeXMLWithCharset(raw, &atom); err != nil || atom.XMLName.Local != "feed" {
		return nil, errors.New("invalid SEC EDGAR Atom feed")
	}

	out := make([]IntelEvent, 0, len(atom.Entries))
	for _, ent := range atom.Entries {
		if len(out) >= 40 {
			break
		}
		title := StripUntrustedMarkup(ent.Title, 280)
		if title == "" {
			continue
		}
		summary := StripUntrustedMarkup(ent.Summary, 340)
		link := ""
		for _, l := range ent.Links {
			if strings.EqualFold(l.Rel, "alternate") || link == "" {
				link = l.Href
			}
		}
		gatedURL, linkOK := CheckPublisherLinkGate(src, link)
		combined := title + " " + summary + " " + ent.Category.Term
		formUpper := strings.ToUpper(strings.TrimSpace(ent.Category.Term))

		urgency := 0.58
		catalyst := CatalystSEC8K
		itemTags := reSEC8KItemCode.FindAllStringSubmatch(combined, -1)
		for _, m := range itemTags {
			if len(m) < 2 {
				continue
			}
			switch m[1] {
			case "1.01", "1.02": // Material definitive agreement / M&A / termination
				if urgency < 0.85 {
					urgency = 0.85
				}
			case "2.02": // Results of Operations / Earnings
				catalyst = CatalystEarnings
				if urgency < 0.82 {
					urgency = 0.82
				}
			case "4.02": // Non-reliance on financial statements / restatement
				if urgency < 0.92 {
					urgency = 0.92
				}
			case "5.02": // CEO/CFO departure or appointment
				if urgency < 0.78 {
					urgency = 0.78
				}
			case "7.01", "8.01": // Reg FD / Other material event
				if urgency < 0.70 {
					urgency = 0.70
				}
			}
		}
		switch {
		case strings.Contains(formUpper, "13D") || strings.Contains(strings.ToUpper(title), "SC 13D"):
			if urgency < 0.80 {
				urgency = 0.80
			}
		case strings.Contains(formUpper, "S-3") || strings.Contains(formUpper, "424B5") || strings.Contains(strings.ToUpper(title), "S-3"):
			if urgency < 0.76 {
				urgency = 0.76
			}
		}

		tickers := ExtractTickers(combined)
		for _, m := range reSECTickerHint.FindAllStringSubmatch(title, -1) {
			if len(m) >= 2 {
				if tk := NormalizeTicker(m[1]); tk != "" && !cashtagStopwords[tk] {
					tickers = append(tickers, tk)
				}
			}
		}
		tickers = uniqueSortedStrings(tickers)

		pubAt := parseFlexibleTimestamp(ent.Updated, now)
		reg, cc, lat, lon := InferLocation(combined, RegionNA)
		evID := ent.ID
		if evID == "" {
			evID = link
		}
		out = append(out, IntelEvent{
			ID:           makeEventID(src.ID, evID, title),
			SourceID:     src.ID,
			SourceName:   src.Name,
			Category:     CategoryEquities,
			Title:        title,
			Summary:      summary,
			URL:          gatedURL,
			LinkVerified: linkOK,
			Region:       reg,
			CountryCode:  cc,
			Lat:          lat,
			Lon:          lon,
			Tickers:      tickers,
			PublishedAt:  pubAt,
			IngestedAt:   now,
			Lane:         LaneFast,
			Catalyst:     catalyst,
			Urgency:      urgency,
			Verified:     true,
			Untrusted:    true,
		})
	}
	return out, nil
}

// ParseNASDAQHaltsRSS parses NASDAQ Trader Trade Halts RSS feeds (T1 news pending & LULD pauses).
func ParseNASDAQHaltsRSS(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	if len(raw) == 0 || len(raw) > maxResponseBytes {
		return nil, errors.New("NASDAQ halts payload outside bounds")
	}
	if !LooksLikeFeedXML(raw) {
		return nil, errors.New("NASDAQ halts payload is not valid RSS XML")
	}
	if err := checkSafeXMLTokens(raw); err != nil {
		return nil, err
	}

	var rss struct {
		XMLName xml.Name `xml:"rss"`
		Channel struct {
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				PubDate     string `xml:"pubDate"`
				Description string `xml:"description"`
				IssueSymbol string `xml:"IssueSymbol"`
				IssueName   string `xml:"IssueName"`
				ReasonCode  string `xml:"ReasonCode"`
				HaltDate    string `xml:"HaltDate"`
				HaltTime    string `xml:"HaltTime"`
				ResumpTime  string `xml:"ResumptionTradeTime"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := decodeXMLWithCharset(raw, &rss); err != nil || rss.XMLName.Local != "rss" {
		return nil, errors.New("invalid NASDAQ halts RSS feed")
	}

	out := make([]IntelEvent, 0, len(rss.Channel.Items))
	for _, it := range rss.Channel.Items {
		if len(out) >= 40 {
			break
		}
		sym := NormalizeTicker(it.IssueSymbol)
		reason := strings.ToUpper(strings.TrimSpace(it.ReasonCode))
		title := StripUntrustedMarkup(it.Title, 280)
		if sym != "" && !strings.Contains(strings.ToUpper(title), sym) {
			title = fmt.Sprintf("NASDAQ Trade Halt: %s (%s) — %s", sym, reason, StripUntrustedMarkup(it.IssueName, 120))
		}
		if title == "" {
			continue
		}
		summary := StripUntrustedMarkup(it.Description, 280)
		if summary == "" && reason != "" {
			summary = fmt.Sprintf("Halt reason %s at %s %s", reason, strings.TrimSpace(it.HaltDate), strings.TrimSpace(it.HaltTime))
		}
		gatedURL, linkOK := CheckPublisherLinkGate(src, it.Link)

		urgency := 0.78
		switch reason {
		case "T1", "T2", "T3", "H4", "H9", "H10", "H11": // News pending / regulatory / SEC suspension
			urgency = 0.90
		case "LUDP", "LUDS", "M": // LULD volatility pause
			urgency = 0.80
		}
		tickers := ExtractTickers(title + " " + summary)
		if sym != "" {
			tickers = uniqueSortedStrings(append(tickers, sym))
		}
		pubAt := parseFlexibleTimestamp(it.PubDate, now)
		lat, lon := regionFallbackCoords(RegionNA)
		out = append(out, IntelEvent{
			ID:           makeEventID(src.ID, sym+":"+it.HaltDate+":"+it.HaltTime, title),
			SourceID:     src.ID,
			SourceName:   src.Name,
			Category:     CategoryEquities,
			Title:        title,
			Summary:      summary,
			URL:          gatedURL,
			LinkVerified: linkOK,
			Region:       RegionNA,
			CountryCode:  "US",
			Lat:          lat,
			Lon:          lon,
			Tickers:      tickers,
			PublishedAt:  pubAt,
			IngestedAt:   now,
			Lane:         LaneFast,
			Catalyst:     CatalystHalt,
			Urgency:      urgency,
			Verified:     true,
			Untrusted:    true,
		})
	}
	return out, nil
}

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
