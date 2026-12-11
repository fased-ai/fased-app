package worldintel

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	reTelegramHandle   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{3,31}$`)
	reTelegramDataPost = regexp.MustCompile(`data-post="([A-Za-z0-9_]{4,32}/[0-9]{1,12})"`)
	reTelegramTimeAttr = regexp.MustCompile(`<time[^>]*\bdatetime="([^"]+)"`)
	reTelegramBreakTag = regexp.MustCompile(`(?i)<br\s*/?>`)
)

// NormalizeTelegramChannelHandle validates and strips @ / https://t.me/(s/) prefixes from a public Telegram channel handle.
func NormalizeTelegramChannelHandle(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("telegram channel handle is required")
	}
	if strings.HasPrefix(strings.ToLower(s), "https://") || strings.HasPrefix(strings.ToLower(s), "http://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("invalid telegram channel URL: %w", err)
		}
		host := strings.ToLower(u.Hostname())
		if host != "t.me" && host != "telegram.me" {
			return "", fmt.Errorf("telegram channel URL must target t.me, got %q", host)
		}
		p := strings.Trim(u.Path, "/")
		if strings.HasPrefix(strings.ToLower(p), "s/") {
			p = p[2:]
		}
		if idx := strings.IndexByte(p, '/'); idx >= 0 {
			p = p[:idx]
		}
		s = p
	}
	s = strings.TrimPrefix(s, "@")
	s = strings.Trim(s, "/")
	if !reTelegramHandle.MatchString(s) {
		return "", errors.New("telegram channel handle must be 4-32 alphanumeric/underscore chars starting with a letter")
	}
	return s, nil
}

// NormalizeTelegramChannelEndpoint canonicalizes any handle or t.me link into https://t.me/s/<handle>.
func NormalizeTelegramChannelEndpoint(raw string) (handle string, endpoint string, err error) {
	h, err := NormalizeTelegramChannelHandle(raw)
	if err != nil {
		return "", "", err
	}
	return h, "https://t.me/s/" + h, nil
}

// extractTelegramMessageTextHTML scans O(n) for the first .tgme_widget_message_text block in a
// message chunk, tracking nested <div> tags so untrusted inline HTML can never confuse parsing.
func extractTelegramMessageTextHTML(chunk string) string {
	marker := "tgme_widget_message_text"
	idx := strings.Index(chunk, marker)
	if idx < 0 {
		return ""
	}
	// Advance to the end of the opening tag containing tgme_widget_message_text.
	openEnd := strings.IndexByte(chunk[idx:], '>')
	if openEnd < 0 {
		return ""
	}
	start := idx + openEnd + 1
	rest := chunk[start:]
	depth := 1
	pos := 0
	for pos < len(rest) {
		lt := strings.IndexByte(rest[pos:], '<')
		if lt < 0 {
			break
		}
		pos += lt
		lower := strings.ToLower(rest[pos:])
		if strings.HasPrefix(lower, "<div") && (len(lower) == 4 || lower[4] == ' ' || lower[4] == '>' || lower[4] == '\t' || lower[4] == '\n') {
			depth++
			pos += 4
			continue
		}
		if strings.HasPrefix(lower, "</div") {
			depth--
			if depth == 0 {
				return rest[:pos]
			}
			pos += 5
			continue
		}
		pos++
	}
	return ""
}

// ParseTelegramPublicHTML extracts breaking-news posts from a public https://t.me/s/<channel>
// HTML preview page. Every extracted event is strictly sanitized via StripUntrustedMarkup,
// deduplicated by channel/message-id, and marked Untrusted=true.
func ParseTelegramPublicHTML(raw []byte, src SourceConfig, now int64) ([]IntelEvent, error) {
	htmlBody := string(raw)
	if len(strings.TrimSpace(htmlBody)) == 0 {
		return nil, errors.New("empty Telegram channel HTML payload")
	}
	// Quick sanity check so random error pages don't silently succeed as 0 messages unless it's a Telegram page.
	if !strings.Contains(htmlBody, "tgme_widget_message") && !strings.Contains(htmlBody, "tgme_channel_info") && !strings.Contains(htmlBody, "tgme_page") {
		return nil, errors.New("response does not look like a public Telegram channel preview")
	}

	parts := strings.Split(htmlBody, "tgme_widget_message_wrap")
	if len(parts) <= 1 {
		return nil, nil
	}

	// Iterate newest messages last in t.me/s/ HTML -> reverse so newest come first, capped at 25.
	var parsed []IntelEvent
	seenPost := make(map[string]bool, 32)
	for i := len(parts) - 1; i >= 1; i-- {
		chunk := parts[i]
		postMatch := reTelegramDataPost.FindStringSubmatch(chunk)
		if len(postMatch) < 2 {
			continue
		}
		dataPost := postMatch[1]
		if seenPost[dataPost] {
			continue
		}
		seenPost[dataPost] = true

		textHTML := extractTelegramMessageTextHTML(chunk)
		if textHTML == "" {
			continue
		}
		// Preserve line breaks before markup stripping so line 1 becomes a crisp headline.
		withNewlines := reTelegramBreakTag.ReplaceAllString(textHTML, "\n")
		rawLines := strings.Split(withNewlines, "\n")
		cleanLines := make([]string, 0, len(rawLines))
		for _, ln := range rawLines {
			c := StripUntrustedMarkup(ln, 320)
			if c != "" {
				cleanLines = append(cleanLines, c)
			}
		}
		if len(cleanLines) == 0 {
			continue
		}

		title := StripUntrustedMarkup(cleanLines[0], 220)
		// Drop tiny sticker/link-only or boilerplate posts.
		if len(title) < 12 {
			if len(cleanLines) > 1 {
				title = StripUntrustedMarkup(strings.Join(cleanLines, " "), 220)
			}
			if len(title) < 12 {
				continue
			}
		}
		summary := ""
		if len(cleanLines) > 1 {
			summary = StripUntrustedMarkup(strings.Join(cleanLines[1:], " · "), 360)
		}

		pubAt := now
		if tm := reTelegramTimeAttr.FindStringSubmatch(chunk); len(tm) >= 2 {
			pubAt = parseFlexibleTimestamp(tm[1], now)
		}

		postURL := ValidateEventURL("https://t.me/" + dataPost)
		combined := title
		if summary != "" {
			combined += " " + summary
		}
		reg, cc, lat, lon := InferLocation(combined, src.Region)
		cat := src.Category
		if cat == "" {
			cat = CategoryMacro
		}
		sourceName := strings.TrimSpace(src.Name)
		if sourceName == "" {
			if slash := strings.IndexByte(dataPost, '/'); slash > 0 {
				sourceName = "Telegram @" + dataPost[:slash]
			} else {
				sourceName = "Telegram Wire"
			}
		}

		parsed = append(parsed, IntelEvent{
			ID:           makeEventID(src.ID, "tg:"+dataPost, ""),
			SourceID:     src.ID,
			SourceName:   sourceName,
			Category:     cat,
			Title:        title,
			Summary:      summary,
			URL:          postURL,
			Region:       reg,
			CountryCode:  cc,
			Lat:          lat,
			Lon:          lon,
			Tickers:      ExtractTickers(combined),
			PublishedAt:  pubAt,
			IngestedAt:   now,
			Lane:         LaneFast,
			LinkVerified: postURL != "",
			Untrusted:    true,
		})
		if len(parsed) >= 25 {
			break
		}
	}
	return parsed, nil
}
