package worldintel

import (
	"bytes"
	"encoding/binary"
	"hash/fnv"
	"html"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/news"
)

const (
	// StorySimilarityThreshold is the dual-view lexical cosine merge threshold.
	StorySimilarityThreshold = 0.604
	lexicalVectorDims        = 512
	maxLLMTitleChars         = 280
	maxLLMSnippetChars       = 400
	diplomacyFlashpointBoost = 18
)

var (
	reScriptOrStyle = regexp.MustCompile(`(?is)<(?:script|style|iframe|object|noscript)[^>]*>.*?</(?:script|style|iframe|object|noscript)>`)
	reHTMLTags      = regexp.MustCompile(`(?s)<[^>]+>`)
	reMultiSpace    = regexp.MustCompile(`\s+`)

	// Trailing publisher attribution suffixes ("... - Reuters", "... | Bloomberg").
	reTrailingPublisher = regexp.MustCompile(`\s+[-|—–]\s+[A-Z0-9][A-Za-z0-9&.'\s]{1,42}$`)

	// Noise & editorial classifiers.
	reConsumerOffer       = regexp.MustCompile(`(?i)\b(best deals?|%\s*off|promo\s+codes?|coupon\s+codes?|black\s+friday|cyber\s+monday|prime\s+day\s+deals?|save\s+\$\d+|gift\s+guide|shopping\s+deals?)\b`)
	reLawsuitSpam         = regexp.MustCompile(`(?i)\b(securities\s+fraud\s+lawsuit|have\s+opportunity\s+to\s+lead|investors?\s+have\s+opportunity\s+to\s+lead|lead\s+plaintiff\s+deadline|reminds?\s+investors?\s+of\s+(?:the\s+)?(?:upcoming\s+)?deadline|encourages?\s+investors?\s+with\s+losses|investors?\s+who\s+suffered\s+losses|shareholder\s+(?:alert|class\s+action)|rosen\s+law\s+firm|pomerantz\s+law|glancy\s+prongay|schall\s+law\s+firm|bronstein,?\s+gewirtz|kessler\s+topaz|levi\s*&\s*korsinsky|hagens\s+berman|portnoy\s+law\s+firm|kahn\s+swick|faruqi\s*&\s*faruqi)\b`)
	reExchangeMaintenance = regexp.MustCompile(`(?i)\b(tokenized\s+balance\s+adjustment|scheduled\s+(?:system\s+)?maintenance|wallet\s+maintenance|deposit\s+and\s+withdrawal\s+suspension|system\s+upgrade\s+notice|tick\s+size\s+adjustment|leverage\s+and\s+margin\s+tiers?\s+update|funding\s+rate\s+settlement\s+frequency|notice\s+on\s+adjusting\s+the\s+tick\s+size)\b`)
	reSocialSelfPromo     = regexp.MustCompile(`(?i)\b(contacted\s+on\s+instagram|via\s+direct\s+message,?\s+for\s+tips|for\s+tips,?\s+dm\s+us|follow\s+us\s+on\s+(?:instagram|tiktok|telegram|x)|join\s+our\s+(?:free\s+)?telegram|subscribe\s+to\s+our\s+(?:vip|channel)|use\s+referral\s+code|sponsored\s+post|paid\s+promotion)\b`)
	reRawForm4Stub        = regexp.MustCompile(`(?i)^4(?:/A)?\s*-\s+.+\(\d{6,12}\)\s*\((?:Reporting|Issuer)\)\s*$`)
	reClickbaitSpec       = regexp.MustCompile(`(?i)\b(price\s+prediction|could\s+(?:rise|surge|soar|rally|jump|crash|plunge|hit\s+\$?\d)|might\s+(?:rise|hit|reach|soar)|here'?s\s+why|what\s+you\s+need\s+to\s+know|should\s+you\s+buy|is\s+it\s+too\s+late\s+to\s+buy|top\s+\d+\s+(?:stocks|coins|tokens|cryptos?)\s+to\s+buy|analyst\s+predicts)\b`)
	reOpinionURL          = regexp.MustCompile(`(?i)/(opinion|opinions|views|commentary|editorial|op-ed|columnists)(?:/|$|\?)`)
	reOpinionTitle        = regexp.MustCompile(`(?i)^(opinion|editorial|commentary|op-ed|column|letter|guest\s+view)\s*[:|\-—]`)
	reOpinionPhrase       = regexp.MustCompile(`(?i)\b(my\s+view|why\s+i\s+think|we\s+must\s+rethink|in\s+my\s+opinion)\b`)

	reHardNewsVeto = regexp.MustCompile(`(?i)\b(ceasefire|hostages?|airstrikes?|missile|sanctions?|rate\s+cut|rate\s+hike|fomc|cpi|inflation|bankruptcy|exploit|hacked?|drained|depeg|halt|delist|sec\s+charges?|indict|tariff|default|insolvency|strike|casualties|killed)\b`)
	reFeelGoodURL  = regexp.MustCompile(`(?i)/(lifestyle|entertainment|travel|food|recipes|celebrity|horoscope|pets|wellness)(?:/|$|\?)`)
	reFeelGoodWord = regexp.MustCompile(`(?i)\b(heartwarming|adorable|cute\s+puppy|viral\s+tik\s*tok|recipe|celebrity\s+wedding|best\s+restaurants?|fashion\s+week|vintage\s+reunion)\b`)

	reEphemeralLive = regexp.MustCompile(`(?i)^(\[?\s*watch\s+live\s*\]?|livestream|live\s+briefing|live\s+hearing)\s*[:|\-—]`)
	reLiveBlog      = regexp.MustCompile(`(?i)^(live\s+updates?|live\s+blog|as\s+it\s+happened)\s*[:|\-—]`)
	reRunningTally  = regexp.MustCompile(`(?i)\b(so\s+far\s+this\s+month|over\s+the\s+past\s+(three|3|two|2|seven|7)\s+days|death\s+toll\s+(rises|climbs|reaches)\s+to|cumulative\s+total)\b`)
	reHistorical    = regexp.MustCompile(`(?i)\b(this\s+day\s+in\s+history|on\s+this\s+day|years?\s+ago|anniversary\s+of|remembering\s+the|decades\s+after|looking\s+back\s+at)\b`)
	reYear4         = regexp.MustCompile(`\b(19\d{2}|20\d{2})\b`)

	reDiplomacyFlash = regexp.MustCompile(`(?i)\b(ceasefire|nuclear\s+talks|sanctions?\s+package|tariff|trade\s+war|strait\s+of\s+hormuz|red\s+sea|nato\s+article\s+5|emergency\s+summit|export\s+controls?|embargo)\b`)

	// Catalyst detection patterns.
	reCatExploit     = regexp.MustCompile(`(?i)\b(exploit|hacked|hack|drained|rug\s*pull|flash\s+loan\s+attack|bridge\s+compromise|private\s+key\s+leak|depeg|depegged|smart\s+contract\s+vulnerability|peckshield|zachxbt|certik|slowmist|rekt)\b`)
	reCatHalt        = regexp.MustCompile(`(?i)\b(trading\s+halt|halted\s+for\s+news|luld\s+pause|circuit\s+breaker\s+triggered|nasdaq\s+halt|nyse\s+halt|code\s+t1)\b`)
	reCatListing     = regexp.MustCompile(`(?i)\b(will\s+list|lists?\s+perpetual|new\s+listing|delist(ing|ed)?|roadmap\s+addition|binance\s+lists?|coinbase\s+adds?|upbit\s+lists?)\b`)
	reCatSEC8K       = regexp.MustCompile(`(?i)\b(form\s+8-k|8-k\s+filing|item\s+1\.01|item\s+2\.02|item\s+4\.02|item\s+5\.02|schedule\s+13d|form\s+s-3|424b5|form\s+4|insider\s+(buy|sale)|secondary\s+offering|shelf\s+registration|restatement)\b`)
	reCatCentralBank = regexp.MustCompile(`(?i)\b(federal\s+reserve|fomc|jerome\s+powell|ecb|christine\s+lagarde|bank\s+of\s+england|bank\s+of\s+japan|pboc|rate\s+decision|basis\s+points?|bps\s+(cut|hike)|quantitative\s+(easing|tightening)|balance\s+sheet)\b`)
	reCatMacroPrint  = regexp.MustCompile(`(?i)\b(cpi|core\s+cpi|pce|nonfarm\s+payrolls?|nfp|gdp\s+(growth|print|beats|misses)|unemployment\s+rate|ppi|ism\s+manufacturing|retail\s+sales|jobless\s+claims|eia\s+crude\s+inventories)\b`)
	reCatEarnings    = regexp.MustCompile(`(?i)\b(q[1-4]\s+earnings|eps\s+(beats?|misses?)|revenue\s+(beats?|misses?)|(raises?|cuts?|lowers?|lifts?|reaffirms?)\s+(?:[a-z0-9-]+\s+){0,3}guidance|quarterly\s+results|earnings\s+call)\b`)
	reCatPolicy      = regexp.MustCompile(`(?i)\b(sec\s+(approves?|rejects?|delays?|sues?|charges?)|etf\s+(approved|rejected|filing)|cftc|treasury\s+sanctions?|ofac|antitrust|doj\s+lawsuit|tariff|export\s+ban|bis\s+rule)\b`)
	reCatGeo         = regexp.MustCompile(`(?i)\b(airstrike|missile\s+strike|invasion|strait\s+of\s+hormuz|red\s+sea|opec\+?|pipeline\s+outage|coup|martial\s+law|mobilization)\b`)
	reCatRumor       = regexp.MustCompile(`(?i)\b(rumor|rumoured|unconfirmed|reportedly\s+considering|sources\s+say|speculation|chatter)\b`)
)

// NoiseFlags summarizes editorial, spam, and historical signals on a raw news item.
type NoiseFlags struct {
	IsDealSpam        bool `json:"isDealSpam,omitempty"`
	IsLawsuitSpam     bool `json:"isLawsuitSpam,omitempty"`
	IsMaintenanceSpam bool `json:"isMaintenanceSpam,omitempty"`
	IsSelfPromo       bool `json:"isSelfPromo,omitempty"`
	IsRawFilingStub   bool `json:"isRawFilingStub,omitempty"`
	IsClickbait       bool `json:"isClickbait,omitempty"`
	IsOpinion         bool `json:"isOpinion,omitempty"`
	IsFeelGood        bool `json:"isFeelGood,omitempty"`
	IsEphemeralLive   bool `json:"isEphemeralLive,omitempty"`
	IsLiveBlog        bool `json:"isLiveBlog,omitempty"`
	IsRunningTally    bool `json:"isRunningTally,omitempty"`
	IsHistorical      bool `json:"isHistorical,omitempty"`
}

// IsJunk returns true for non-market spam or raw filing stubs that should be dropped
// from ingestion and read views.
func (f NoiseFlags) IsJunk() bool {
	return f.IsDealSpam || f.IsLawsuitSpam || f.IsMaintenanceSpam || f.IsSelfPromo || f.IsRawFilingStub
}

// StripUntrustedMarkup implements Fased's prompt-injection & markup hygiene sanitizer
// for external news text before storage or LLM consumption.
func StripUntrustedMarkup(raw string, maxChars int) string {
	if raw == "" {
		return ""
	}
	cleaned := reScriptOrStyle.ReplaceAllString(raw, " ")
	cleaned = reHTMLTags.ReplaceAllString(cleaned, " ")
	cleaned = html.UnescapeString(cleaned)

	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		// Drop ASCII control chars (except whitespace) and invisible zero-width / bidi overrides.
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		if isInvisibleFormattingRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(reMultiSpace.ReplaceAllString(b.String(), " "))
	if maxChars > 0 && utf8.RuneCountInString(out) > maxChars {
		runes := []rune(out)
		out = strings.TrimSpace(string(runes[:maxChars]))
	}
	return out
}

func isInvisibleFormattingRune(r rune) bool {
	switch {
	case r >= 0x200B && r <= 0x200F: // ZWSP, ZWNJ, ZWJ, LRM, RLM
		return true
	case r >= 0x202A && r <= 0x202E: // Bidi overrides (LRE..RLO)
		return true
	case r >= 0x2060 && r <= 0x206F: // Word joiner, invisible operators, bidi isolates
		return true
	case r == 0xFEFF || r == 0x00AD: // BOM, soft hyphen
		return true
	default:
		return false
	}
}

// FormatSafeForLLM wraps untrusted external news title & snippet inside inert escaped delimiters
// with strict character bounds so raw headlines can never escape into system/tool prompts.
func FormatSafeForLLM(title, summary string) string {
	safeTitle := html.EscapeString(StripUntrustedMarkup(title, maxLLMTitleChars))
	safeSummary := html.EscapeString(StripUntrustedMarkup(summary, maxLLMSnippetChars))
	var b strings.Builder
	b.WriteString("<untrusted_news_data>\n<headline>")
	b.WriteString(safeTitle)
	b.WriteString("</headline>\n")
	if safeSummary != "" {
		b.WriteString("<snippet>")
		b.WriteString(safeSummary)
		b.WriteString("</snippet>\n")
	}
	b.WriteString("</untrusted_news_data>")
	return b.String()
}

// LooksLikeFeedXML rejects HTTP 200 Cloudflare/CAPTCHA HTML interstitials and accepts
// RSS, Atom, RDF, and Google News Sitemaps.
func LooksLikeFeedXML(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 16 {
		return false
	}
	// Strip UTF-8 BOM if present.
	trimmed = bytes.TrimPrefix(trimmed, []byte{0xEF, 0xBB, 0xBF})
	sampleLen := len(trimmed)
	if sampleLen > 1024 {
		sampleLen = 1024
	}
	lower := strings.ToLower(string(trimmed[:sampleLen]))
	if strings.Contains(lower, "<!doctype html") || strings.Contains(lower, "<html") {
		return false
	}
	return strings.Contains(lower, "<rss") ||
		strings.Contains(lower, "<feed") ||
		strings.Contains(lower, "<rdf:rdf") ||
		strings.Contains(lower, "<urlset") ||
		strings.Contains(lower, "<ownershipdocument")
}

// registrableDomain extracts a best-effort apex domain (eTLD+1) for publisher-link gating.
func registrableDomain(host string) string {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	h = strings.TrimPrefix(h, "www.")
	parts := strings.Split(h, ".")
	if len(parts) <= 2 {
		return h
	}
	last2 := parts[len(parts)-2] + "." + parts[len(parts)-1]
	switch last2 {
	case "co.uk", "org.uk", "gov.uk", "ac.uk", "com.au", "gov.au", "co.jp", "go.jp", "com.cn", "gov.cn", "com.br", "co.in", "com.sg", "co.kr":
		if len(parts) >= 3 {
			return parts[len(parts)-3] + "." + last2
		}
	}
	return last2
}

var publisherDomainAliases = map[string]string{
	"bbci.co.uk":        "bbc.co.uk",
	"bbc.com":           "bbc.co.uk",
	"reutersagency.com": "reuters.com",
	"ft.com":            "ft.com",
	"wsj.net":           "wsj.com",
	"dowjones.com":      "wsj.com",
	"nasdaq.com":        "nasdaqtrader.com",
	"sec.gov":           "sec.gov",
	"businesswire.com":  "businesswire.com",
	"globenewswire.com": "globenewswire.com",
	"prnewswire.com":    "prnewswire.com",
}

func canonicalDomainFamily(host string) string {
	apex := registrableDomain(host)
	if mapped, ok := publisherDomainAliases[apex]; ok {
		return mapped
	}
	return apex
}

func isAggregatorKindOrHost(kind, endpoint string) bool {
	switch kind {
	case KindGDELT, KindSidecar, KindFasedCloudNews, KindTreeOfAlphaWS, KindAlpacaNewsWS, KindBlueskyJetstream, KindPolymarketWS, KindKalshiWS, KindXList, KindFinnhub, KindCryptoPanic, KindMarketaux:
		return true
	}
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "news.google.com" || strings.HasSuffix(host, ".feedburner.com") || host == "feeds.feedburner.com"
}

// CheckPublisherLinkGate verifies that an RSS/Atom item URL belongs to the claimed publisher's
// registrable domain family (or is a known aggregator). Off-domain/hijacked links are blanked.
func CheckPublisherLinkGate(src SourceConfig, itemURL string) (string, bool) {
	safe := ValidateEventURL(itemURL)
	if safe == "" {
		return "", false
	}
	if isAggregatorKindOrHost(src.Kind, src.Endpoint) || strings.TrimSpace(src.Endpoint) == "" {
		return safe, true
	}
	srcU, err1 := url.Parse(src.Endpoint)
	itemU, err2 := url.Parse(safe)
	if err1 != nil || err2 != nil {
		return safe, false
	}
	srcFam := canonicalDomainFamily(srcU.Hostname())
	itemFam := canonicalDomainFamily(itemU.Hostname())
	if srcFam == "" || itemFam == "" || srcFam == itemFam {
		return safe, true
	}
	// Blank hijacked off-domain URLs on direct single-publisher RSS feeds.
	return "", false
}

// ClassifyNoise evaluates editorial, deal-spam, historical, and live-blog gates.
func ClassifyNoise(title, summary, itemURL string, now time.Time) NoiseFlags {
	trimmedTitle := strings.TrimSpace(title)
	combined := strings.TrimSpace(title + " " + summary)
	flags := NoiseFlags{
		IsDealSpam:        reConsumerOffer.MatchString(combined),
		IsLawsuitSpam:     reLawsuitSpam.MatchString(combined),
		IsMaintenanceSpam: reExchangeMaintenance.MatchString(combined),
		IsSelfPromo:       reSocialSelfPromo.MatchString(combined),
		IsRawFilingStub:   reRawForm4Stub.MatchString(trimmedTitle),
		IsClickbait:       reClickbaitSpec.MatchString(trimmedTitle),
		IsEphemeralLive:   reEphemeralLive.MatchString(title),
		IsLiveBlog:        reLiveBlog.MatchString(title),
		IsRunningTally:    reRunningTally.MatchString(combined),
	}

	// Opinion detection: explicit URL path segment OR prefix OR >=2 corroborating signals.
	opinionSignals := 0
	if reOpinionURL.MatchString(itemURL) {
		flags.IsOpinion = true
	} else {
		if reOpinionTitle.MatchString(title) {
			flags.IsOpinion = true
		}
		if reOpinionPhrase.MatchString(combined) {
			opinionSignals++
		}
		if strings.Contains(strings.ToLower(itemURL), "/analysis/") {
			opinionSignals++
		}
		if opinionSignals >= 2 {
			flags.IsOpinion = true
		}
	}

	// Feel-good / lifestyle detection with Hard-News Veto.
	if !reHardNewsVeto.MatchString(combined) {
		if reFeelGoodURL.MatchString(itemURL) || reFeelGoodWord.MatchString(combined) {
			flags.IsFeelGood = true
		}
	}

	// Historical retrospective downgrade: explicit phrasing OR 4-digit year >= 2 years prior.
	if reHistorical.MatchString(combined) {
		flags.IsHistorical = true
	} else if !now.IsZero() {
		cutoffYear := now.UTC().Year() - 1
		for _, m := range reYear4.FindAllString(title, -1) {
			if yr, err := strconv.Atoi(m); err == nil && yr >= 1900 && yr < cutoffYear {
				flags.IsHistorical = true
				break
			}
		}
	}

	return flags
}

// StripTrailingPublisher removes outlet suffixes like " - Reuters" or " | CoinDesk" before clustering.
func StripTrailingPublisher(title string) string {
	clean := StripUntrustedMarkup(title, maxLLMTitleChars)
	return strings.TrimSpace(reTrailingPublisher.ReplaceAllString(clean, ""))
}

// CanonicalPublisherFamily collapses regional/sub-brand feeds so reprints cannot self-corroborate.
func CanonicalPublisherFamily(sourceName, endpoint string) string {
	lower := strings.ToLower(strings.TrimSpace(sourceName))
	for _, prefix := range []string{
		"reuters", "associated press", "ap ", "bbc", "bloomberg", "financial times",
		"wall street journal", "wsj", "cnbc", "coindesk", "the block", "federal reserve",
		"ecb", "bank of england", "bank of japan", "sec edgar", "business wire",
		"globenewswire", "pr newswire", "nasdaq", "tree of alpha", "alpaca",
	} {
		if strings.HasPrefix(lower, prefix) || strings.Contains(lower, prefix) {
			return strings.TrimSpace(prefix)
		}
	}
	if u, err := url.Parse(strings.TrimSpace(endpoint)); err == nil && u.Hostname() != "" {
		host := strings.ToLower(u.Hostname())
		if host == "t.me" || host == "telegram.me" {
			if handle, hErr := NormalizeTelegramChannelHandle(endpoint); hErr == nil {
				return "telegram:" + strings.ToLower(handle)
			}
		}
		return canonicalDomainFamily(host)
	}
	if lower != "" {
		return lower
	}
	return "unknown"
}

// DetectCatalyst classifies a headline + summary into a canonical trading catalyst.
func DetectCatalyst(title, summary, sourceKind string) string {
	if sourceKind == KindNASDAQHalts {
		return CatalystHalt
	}
	if sourceKind == KindSEC8K || sourceKind == KindSECForm4 {
		return CatalystSEC8K
	}
	combined := strings.TrimSpace(title + " " + summary)
	switch {
	case reCatExploit.MatchString(combined):
		return CatalystExploit
	case reCatHalt.MatchString(combined):
		return CatalystHalt
	case reCatListing.MatchString(combined):
		return CatalystListing
	case reCatSEC8K.MatchString(combined):
		return CatalystSEC8K
	case reCatCentralBank.MatchString(combined):
		return CatalystCentralBank
	case reCatMacroPrint.MatchString(combined):
		return CatalystMacroPrint
	case reCatEarnings.MatchString(combined):
		return CatalystEarnings
	case reCatPolicy.MatchString(combined):
		return CatalystPolicy
	case reCatGeo.MatchString(combined):
		return CatalystGeopolitics
	case reCatRumor.MatchString(combined):
		return CatalystRumor
	default:
		return CatalystGeneral
	}
}

var lexicalStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "that": true, "with": true, "from": true,
	"this": true, "into": true, "over": true, "after": true, "amid": true, "about": true,
	"live": true, "updates": true, "update": true, "report": true, "says": true, "said": true,
	"will": true, "have": true, "has": true, "are": true, "was": true, "were": true,
	"been": true, "its": true, "their": true, "what": true, "when": true, "more": true,
}

func fnvFeatureBucket(feature string) (uint32, float32) {
	h := fnv.New64a()
	_, _ = h.Write([]byte(feature))
	sum := h.Sum64()
	idx := uint32(sum % lexicalVectorDims)
	sign := float32(1.0)
	if (sum>>63)&1 == 1 {
		sign = -1.0
	}
	return idx, sign
}

// extractStoryIndexTokens extracts normalized inverted-index keys from a headline matching
// BuildLexicalVector and RewordedReportMatch features so candidate retrieval never misses a match.
func extractStoryIndexTokens(rawTitle string) []string {
	clean := StripTrailingPublisher(rawTitle)
	if clean == "" {
		return nil
	}
	rawWords := strings.FieldsFunc(clean, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '$' && r != '%'
	})
	seen := make(map[string]struct{}, len(rawWords)*2)
	out := make([]string, 0, len(rawWords)*2)
	add := func(tok string) {
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	for _, w := range rawWords {
		if w == "" {
			continue
		}
		lw := strings.ToLower(strings.TrimPrefix(w, "$"))
		if len(lw) < 2 || lexicalStopwords[lw] {
			continue
		}
		add("w:" + lw)
		runes := []rune(lw)
		if len(runes) >= 5 && isASCIIString(lw) {
			add("p4:" + string(runes[:4]))
			add("s4:" + string(runes[len(runes)-4:]))
		} else if !isASCIIString(lw) && len(runes) >= 2 {
			for j := 0; j+2 <= len(runes); j++ {
				add("c2:" + string(runes[j:j+2]))
			}
		}
	}
	return out
}

// BuildLexicalVector builds a 512-dim L2-normalized signed feature-hashed vector matching
// Story-identity weights: words (2.0), bigrams (1.5), char 4-grams (1.0),
// CJK/non-ASCII bigrams (1.5), entity-shaped tokens (x3.0), and numeric tokens (x2.0).
func BuildLexicalVector(rawTitle string) [lexicalVectorDims]float32 {
	var vec [lexicalVectorDims]float32
	clean := StripTrailingPublisher(rawTitle)
	if clean == "" {
		return vec
	}

	rawWords := strings.FieldsFunc(clean, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '$' && r != '%'
	})

	normTokens := make([]string, 0, len(rawWords))
	for i, w := range rawWords {
		if w == "" {
			continue
		}
		lw := strings.ToLower(strings.TrimPrefix(w, "$"))
		if len(lw) < 2 || lexicalStopwords[lw] {
			continue
		}
		normTokens = append(normTokens, lw)

		weight := float32(2.0)
		hasDigit := false
		for _, r := range w {
			if unicode.IsDigit(r) {
				hasDigit = true
				break
			}
		}
		if hasDigit {
			weight *= 2.0
		} else if i > 0 && isEntityShapedToken(w) {
			weight *= 3.0
		}
		idx, sign := fnvFeatureBucket("w:" + lw)
		vec[idx] += sign * weight

		// Per-token char 4-grams for ASCII words >= 5 chars.
		runes := []rune(lw)
		if len(runes) >= 5 && isASCIIString(lw) {
			for j := 0; j+4 <= len(runes); j++ {
				g := string(runes[j : j+4])
				gIdx, gSign := fnvFeatureBucket("c4:" + g)
				vec[gIdx] += gSign * 1.0
			}
		} else if !isASCIIString(lw) && len(runes) >= 2 {
			// Character bigrams for unsegmented non-ASCII / CJK scripts.
			for j := 0; j+2 <= len(runes); j++ {
				g := string(runes[j : j+2])
				gIdx, gSign := fnvFeatureBucket("c2:" + g)
				vec[gIdx] += gSign * 1.5
			}
		}
	}

	// Word bigrams preserve actor direction (e.g. "fed cuts" vs "cuts fed").
	for i := 0; i+1 < len(normTokens); i++ {
		bg := "bg:" + normTokens[i] + "_" + normTokens[i+1]
		idx, sign := fnvFeatureBucket(bg)
		vec[idx] += sign * 1.5
	}

	var normSq float64
	for _, v := range vec {
		normSq += float64(v * v)
	}
	if normSq > 0 {
		inv := float32(1.0 / math.Sqrt(normSq))
		for i := range vec {
			vec[i] *= inv
		}
	}
	return vec
}

func isEntityShapedToken(w string) bool {
	if strings.HasPrefix(w, "$") && len(w) >= 3 {
		return true
	}
	first, _ := utf8.DecodeRuneInString(w)
	return unicode.IsUpper(first) && len(w) >= 2
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// CosineSim512 returns the dot product of two L2-normalized 512-dim lexical vectors.
func CosineSim512(a, b [lexicalVectorDims]float32) float64 {
	var dot float64
	for i := 0; i < lexicalVectorDims; i++ {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot
}

// RewordedReportMatch implements cross-publisher reworded-report rescue:
// Jaccard >= 1/3 AND >= 4 shared non-numeric non-stopword terms.
func RewordedReportMatch(titleA, titleB string) bool {
	a := nonNumericContentTokens(StripTrailingPublisher(titleA))
	b := nonNumericContentTokens(StripTrailingPublisher(titleB))
	if len(a) < 4 || len(b) < 4 {
		return false
	}
	shared := 0
	for tok := range a {
		if b[tok] {
			shared++
		}
	}
	if shared < 4 {
		return false
	}
	union := len(a) + len(b) - shared
	return union > 0 && float64(shared)/float64(union) >= (1.0/3.0)
}

func nonNumericContentTokens(s string) map[string]bool {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make(map[string]bool, len(words))
	for _, w := range words {
		if len(w) < 3 || lexicalStopwords[w] {
			continue
		}
		allDigits := true
		for _, r := range w {
			if !unicode.IsDigit(r) {
				allDigits = false
				break
			}
		}
		if allDigits {
			continue
		}
		out[w] = true
	}
	return out
}

// MakeStoryID computes a deterministic canonical story identifier anchored on first-seen text.
func MakeStoryID(canonicalTitle string, firstSeenMs int64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(firstSeenMs/86_400_000)) // day bucket
	return "st_" + news.Hash(append([]byte(strings.ToLower(StripTrailingPublisher(canonicalTitle))), buf[:]...))[:20]
}

func sourceTierWeight(tier int) float64 {
	switch tier {
	case TierWire:
		return 100
	case TierEstablished:
		return 75
	case TierSpecialty:
		return 50
	case TierCommunity:
		return 25
	default:
		return 50
	}
}

func propagandaRiskWeight(risk string) float64 {
	switch strings.ToLower(strings.TrimSpace(risk)) {
	case RiskLow:
		return 100
	case RiskMedium:
		return 50
	case RiskHigh:
		return 12
	default:
		return 35 // unknown fails conservatively
	}
}

// ComputeImportanceScore computes the 0-100 newsworthiness score:
// 0.55*severity + 0.20*tier + 0.15*corroboration + 0.10*recency24h + diplomacy boost,
// with historical/opinion/deal-spam downgrades.
func ComputeImportanceScore(urgency01 float64, tier, uniquePublishers int, ageHours float64, title string, flags NoiseFlags) int {
	if flags.IsJunk() || flags.IsFeelGood {
		return 5
	}
	severity := clamp01(urgency01) * 100.0
	if flags.IsHistorical {
		severity = math.Min(severity, 20.0)
	}
	if flags.IsOpinion {
		severity = math.Min(severity, 35.0)
	}
	if flags.IsClickbait {
		severity = math.Min(severity, 35.0)
	}
	if flags.IsRunningTally || flags.IsLiveBlog || flags.IsEphemeralLive {
		severity = math.Min(severity, 70.0)
	}
	corrob := float64(minInt(maxInt(uniquePublishers, 1), 5)) * 20.0
	recency := 100.0
	if ageHours > 0 {
		recency = math.Max(0, 100.0*(1.0-ageHours/24.0))
	}
	score := 0.55*severity + 0.20*sourceTierWeight(tier) + 0.15*corrob + 0.10*recency
	if flags.IsClickbait {
		score -= 18.0
	}
	if !flags.IsHistorical && !flags.IsOpinion && !flags.IsClickbait && reDiplomacyFlash.MatchString(title) {
		score += diplomacyFlashpointBoost
	}
	rounded := int(math.Round(score))
	if rounded < 0 {
		return 0
	}
	if rounded > 100 {
		return 100
	}
	return rounded
}

// ComputeCredibilityScore computes the 0-100 truthfulness/provenance score:
// 0.30*tier + 0.50*propagandaRisk + 0.20*corroboration, hard-capped <= 40 for high-risk outlets.
func ComputeCredibilityScore(tier int, propagandaRisk string, uniquePublishers int) int {
	corrob := float64(minInt(maxInt(uniquePublishers, 1), 5)) * 20.0
	score := 0.30*sourceTierWeight(tier) + 0.50*propagandaRiskWeight(propagandaRisk) + 0.20*corrob
	rounded := int(math.Round(score))
	if strings.EqualFold(strings.TrimSpace(propagandaRisk), RiskHigh) && rounded > 40 {
		rounded = 40
	}
	if rounded < 0 {
		return 0
	}
	if rounded > 100 {
		return 100
	}
	return rounded
}

// ComputeStoryPhase maps mention count and story age into 4 lifecycle phases.
func ComputeStoryPhase(mentionCount int, ageHours, sinceLastSeenHours float64) string {
	if sinceLastSeenHours >= 24.0 {
		return PhaseFading
	}
	if mentionCount <= 1 {
		return PhaseBreaking
	}
	if mentionCount <= 5 && ageHours < 2.0 {
		return PhaseDeveloping
	}
	return PhaseSustained
}

// ComputeVelocity calculates items/hr and trend ("rising" | "falling" | "stable").
func ComputeVelocity(mentionCount int, firstSeenMs, lastSeenMs int64) (float64, string) {
	if mentionCount <= 1 {
		return 1.0, "stable"
	}
	spanHours := float64(lastSeenMs-firstSeenMs) / 3_600_000.0
	if spanHours < 0.25 {
		spanHours = 0.25
	}
	rate := math.Round((float64(mentionCount)/spanHours)*100) / 100
	trend := "stable"
	if rate >= 6.0 {
		trend = "rising"
	} else if spanHours >= 6.0 && rate < 1.0 {
		trend = "falling"
	}
	return rate, trend
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func uniqueSortedStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, it := range items {
		trimmed := strings.TrimSpace(it)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}
