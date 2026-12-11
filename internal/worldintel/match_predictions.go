package worldintel

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// MatchedPredictionMarket annotates a PredictionMarket with deterministic headline correlation metadata.
type MatchedPredictionMarket struct {
	PredictionMarket
	MatchScore   float64  `json:"matchScore"`
	MatchReasons []string `json:"matchReasons,omitempty"`
}

// conceptEntry defines a canonical market/macro/geo topic and the keywords/aliases that map to it.
type conceptEntry struct {
	Label   string
	Weight  float64
	Aliases []string
}

var headlineConcepts = []conceptEntry{
	{Label: "BTC", Weight: 3.5, Aliases: []string{"btc", "bitcoin", "satoshi", "ibit", "fbtc"}},
	{Label: "ETH", Weight: 3.5, Aliases: []string{"eth", "ethereum", "ether", "vitalik"}},
	{Label: "SOL", Weight: 3.5, Aliases: []string{"sol", "solana"}},
	{Label: "XRP", Weight: 3.5, Aliases: []string{"xrp", "ripple"}},
	{Label: "DOGE", Weight: 3.2, Aliases: []string{"doge", "dogecoin"}},
	{Label: "HYPE", Weight: 3.5, Aliases: []string{"hype", "hyperliquid"}},
	{Label: "FED", Weight: 3.4, Aliases: []string{"fed", "fomc", "federal reserve", "jerome powell", "powell", "interest rate", "rate cut", "rate cuts", "rate hike", "basis points", "bps"}},
	{Label: "CPI", Weight: 3.2, Aliases: []string{"cpi", "inflation", "pce", "core cpi"}},
	{Label: "Recession", Weight: 3.2, Aliases: []string{"recession", "gdp contraction", "soft landing"}},
	{Label: "ECB", Weight: 3.2, Aliases: []string{"ecb", "christine lagarde", "lagarde", "european central bank"}},
	{Label: "BOJ", Weight: 3.2, Aliases: []string{"boj", "bank of japan", "ueda", "yen intervention"}},
	{Label: "SEC", Weight: 3.0, Aliases: []string{"sec", "gensler", "paul atkins", "spot etf", "etf approval", "etf approved"}},
	{Label: "Tariffs", Weight: 3.2, Aliases: []string{"tariff", "tariffs", "trade war", "customs duty", "import duties"}},
	{Label: "Trump", Weight: 2.8, Aliases: []string{"trump", "donald trump", "white house"}},
	{Label: "Iran", Weight: 3.4, Aliases: []string{"iran", "iranian", "tehran", "irgc", "hormuz", "strait of hormuz", "khamenei"}},
	{Label: "Israel", Weight: 3.2, Aliases: []string{"israel", "israeli", "idf", "netanyahu", "gaza", "hezbollah", "lebanon"}},
	{Label: "Ukraine", Weight: 3.2, Aliases: []string{"ukraine", "ukrainian", "kyiv", "zelensky", "zelenskyy"}},
	{Label: "Russia", Weight: 3.0, Aliases: []string{"russia", "russian", "kremlin", "putin", "moscow"}},
	{Label: "China", Weight: 3.0, Aliases: []string{"china", "chinese", "beijing", "pboc", "xi jinping", "taiwan"}},
	{Label: "Oil", Weight: 3.0, Aliases: []string{"crude oil", "wti", "brent", "opec", "opec+", "barrel"}},
	{Label: "Gold", Weight: 3.0, Aliases: []string{"gold", "xau", "bullion"}},
	{Label: "NVDA", Weight: 3.5, Aliases: []string{"nvda", "nvidia", "jensen huang"}},
	{Label: "TSLA", Weight: 3.5, Aliases: []string{"tsla", "tesla", "elon musk"}},
	{Label: "AAPL", Weight: 3.5, Aliases: []string{"aapl", "apple"}},
	{Label: "MSFT", Weight: 3.5, Aliases: []string{"msft", "microsoft"}},
	{Label: "OpenAI", Weight: 3.3, Aliases: []string{"openai", "chatgpt", "sam altman", "gpt-5", "gpt5"}},
	{Label: "Stablecoin", Weight: 3.0, Aliases: []string{"usdt", "tether", "usdc", "circle", "depeg", "stablecoin"}},
	{Label: "Shutdown", Weight: 3.2, Aliases: []string{"government shutdown", "debt ceiling", "default"}},
	{Label: "Ceasefire", Weight: 3.0, Aliases: []string{"ceasefire", "peace deal", "truce", "armistice"}},
}

var matchStopwords = map[string]bool{
	"will": true, "would": true, "could": true, "should": true, "before": true, "after": true,
	"during": true, "above": true, "below": true, "under": true, "between": true, "about": true,
	"against": true, "through": true, "into": true, "from": true, "with": true, "without": true,
	"that": true, "this": true, "these": true, "those": true, "there": true, "their": true,
	"they": true, "them": true, "what": true, "when": true, "where": true, "which": true,
	"while": true, "than": true, "then": true, "only": true, "also": true, "just": true,
	"more": true, "most": true, "much": true, "many": true, "some": true, "other": true,
	"very": true, "over": true, "such": true, "each": true, "both": true, "does": true,
	"have": true, "been": true, "being": true, "were": true, "make": true, "made": true,
	"says": true, "said": true, "report": true, "reports": true, "reported": true,
	"breaking": true, "news": true, "update": true, "alert": true, "today": true, "tomorrow": true,
	"week": true, "month": true, "year": true, "years": true, "next": true, "last": true,
	"first": true, "second": true, "third": true, "final": true, "reach": true, "hits": true,
	"price": true, "market": true, "markets": true, "global": true, "world": true,
	"2024": true, "2025": true, "2026": true, "2027": true, "2028": true,
	"january": true, "february": true, "march": true, "april": true, "june": true,
	"july": true, "august": true, "september": true, "october": true, "november": true, "december": true,
}

var sportsNegativeTokens = map[string]bool{
	"nba": true, "nfl": true, "mlb": true, "nhl": true, "fifa": true, "uefa": true,
	"premier": true, "champions": true, "playoffs": true, "superbowl": true, "stanley": true,
	"wimbledon": true, "ufc": true, "boxing": true, "counter-strike": true, "valorant": true,
	"esports": true, "dota": true, "lakers": true, "celtics": true, "yankees": true,
	"arsenal": true, "chelsea": true, "barcelona": true, "madrid": true, "mvp": true,
}

func tokenizeForMatch(s string) (map[string]bool, string) {
	lower := strings.ToLower(StripUntrustedMarkup(s, 600))
	words := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '+' && r != '-'
	})
	toks := make(map[string]bool, len(words))
	for _, w := range words {
		w = strings.Trim(w, "+-")
		if len(w) < 3 || matchStopwords[w] {
			continue
		}
		toks[w] = true
	}
	return toks, " " + lower + " "
}

func containsWholePhrase(paddedLower, phrase string) bool {
	if phrase == "" {
		return false
	}
	idx := 0
	for {
		pos := strings.Index(paddedLower[idx:], phrase)
		if pos < 0 {
			return false
		}
		abs := idx + pos
		end := abs + len(phrase)
		leftOK := abs == 0 || !isWordByte(paddedLower[abs-1])
		rightOK := end >= len(paddedLower) || !isWordByte(paddedLower[end])
		if leftOK && rightOK {
			return true
		}
		idx = abs + 1
	}
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func extractMatchedConcepts(paddedLower string, tickers []string) map[string]float64 {
	found := map[string]float64{}
	tkSet := map[string]bool{}
	for _, tk := range tickers {
		if norm := strings.ToLower(NormalizeTicker(tk)); norm != "" {
			tkSet[norm] = true
		}
	}
	for _, c := range headlineConcepts {
		if tkSet[strings.ToLower(c.Label)] {
			found[c.Label] = c.Weight
			continue
		}
		for _, alias := range c.Aliases {
			if tkSet[alias] || containsWholePhrase(paddedLower, alias) {
				found[c.Label] = c.Weight
				break
			}
		}
	}
	return found
}

func looksLikeSportsMarket(toks map[string]bool, category string) bool {
	if strings.EqualFold(strings.TrimSpace(category), "sports") {
		return true
	}
	for t := range toks {
		if sportsNegativeTokens[t] {
			return true
		}
	}
	return false
}

// MatchMarketsForHeadline deterministically ranks live Polymarket (or multi-venue) prediction markets
// that strongly correlate to a news headline using concept aliases, tickers, and token overlap
// with a strict precision floor to prevent unrelated sports/entertainment false positives.
func MatchMarketsForHeadline(title, summary, category string, tickers []string, markets []PredictionMarket, limit int) []MatchedPredictionMarket {
	if limit <= 0 {
		limit = 2
	}
	if limit > 8 {
		limit = 8
	}
	combined := strings.TrimSpace(title + " " + summary)
	if combined == "" || len(markets) == 0 {
		return nil
	}

	evTokens, evPadded := tokenizeForMatch(combined)
	evConcepts := extractMatchedConcepts(evPadded, tickers)
	evTickers := map[string]bool{}
	for _, tk := range tickers {
		if norm := NormalizeTicker(tk); norm != "" {
			evTickers[norm] = true
		}
	}
	for _, tk := range ExtractTickers(combined) {
		evTickers[tk] = true
	}
	evIsSports := looksLikeSportsMarket(evTokens, category)

	results := make([]MatchedPredictionMarket, 0, limit*2)
	for _, mkt := range markets {
		if strings.TrimSpace(mkt.Question) == "" {
			continue
		}
		mktTokens, mktPadded := tokenizeForMatch(mkt.Question + " " + strings.ReplaceAll(mkt.Slug, "-", " "))
		// Guard: never match sports markets against financial/macro/crypto/geo headlines.
		if !evIsSports && looksLikeSportsMarket(mktTokens, mkt.Category) {
			continue
		}
		mktConcepts := extractMatchedConcepts(mktPadded, mkt.Tickers)

		var score float64
		reasons := make([]string, 0, 4)
		reasonSeen := map[string]bool{}
		addReason := func(r string) {
			if r != "" && !reasonSeen[r] && len(reasons) < 4 {
				reasonSeen[r] = true
				reasons = append(reasons, r)
			}
		}

		conceptHits := 0
		for label, weight := range evConcepts {
			if _, ok := mktConcepts[label]; ok {
				score += weight
				conceptHits++
				addReason(label)
			}
		}

		// Exact explicit ticker overlap outside concept table (e.g., COIN, MSTR, PLTR, SUI).
		for tk := range evTickers {
			if len(tk) < 3 {
				continue
			}
			low := strings.ToLower(tk)
			if mktTokens[low] && !reasonSeen[tk] {
				score += 3.0
				conceptHits++
				addReason(tk)
			}
		}

		// Significant shared non-stopword content tokens (>=4 chars).
		tokenHits := 0
		for tok := range evTokens {
			if len(tok) < 4 {
				continue
			}
			if mktTokens[tok] {
				score += 1.0
				tokenHits++
				addReason(tok)
			}
		}

		// Require high precision: either a strong concept/ticker hit (>= 3.0) or >= 3 distinct content tokens.
		if conceptHits == 0 && tokenHits < 3 {
			continue
		}
		if score < 3.0 {
			continue
		}
		// Small tiebreaker bonus for matching high-level category and liquid markets.
		if category != "" && strings.EqualFold(category, mkt.Category) {
			score += 0.35
		}
		if mkt.Volume24h > 0 {
			score += math.Min(0.4, math.Log10(mkt.Volume24h+1)*0.06)
		}

		results = append(results, MatchedPredictionMarket{
			PredictionMarket: mkt,
			MatchScore:       math.Round(score*100) / 100,
			MatchReasons:     reasons,
		})
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].MatchScore != results[j].MatchScore {
			return results[i].MatchScore > results[j].MatchScore
		}
		if results[i].Volume24h != results[j].Volume24h {
			return results[i].Volume24h > results[j].Volume24h
		}
		return results[i].ID < results[j].ID
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results
}

// BuildGammaFallbackQuery extracts a focused 1-3 word search query from a headline for live
// Polymarket Gamma catalog search when cached top markets do not cover the topic.
func BuildGammaFallbackQuery(title string, tickers []string) string {
	tokens, padded := tokenizeForMatch(title)
	concepts := extractMatchedConcepts(padded, tickers)

	// Prefer the highest-weight recognized concept label (e.g. "Federal Reserve", "Bitcoin", "Iran", "Tariffs").
	type kv struct {
		label  string
		weight float64
	}
	ranked := make([]kv, 0, len(concepts))
	for l, w := range concepts {
		ranked = append(ranked, kv{label: l, weight: w})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].weight != ranked[j].weight {
			return ranked[i].weight > ranked[j].weight
		}
		return ranked[i].label < ranked[j].label
	})

	queryMap := map[string]string{
		"BTC":        "Bitcoin",
		"ETH":        "Ethereum",
		"SOL":        "Solana",
		"XRP":        "XRP",
		"DOGE":       "Dogecoin",
		"HYPE":       "Hyperliquid",
		"FED":        "Fed rate",
		"CPI":        "inflation",
		"BOJ":        "Japan",
		"ECB":        "ECB",
		"NVDA":       "Nvidia",
		"TSLA":       "Tesla",
		"AAPL":       "Apple",
		"MSFT":       "Microsoft",
		"SEC":        "SEC ETF",
		"Stablecoin": "Tether",
	}

	var parts []string
	for _, item := range ranked {
		term := item.label
		if mapped, ok := queryMap[term]; ok {
			term = mapped
		}
		parts = append(parts, term)
		if len(parts) >= 2 {
			break
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	// Fallback to up to 2 explicit tickers or longest non-stopword tokens.
	for _, tk := range tickers {
		if norm := NormalizeTicker(tk); len(norm) >= 3 {
			parts = append(parts, norm)
			if len(parts) >= 2 {
				return strings.Join(parts, " ")
			}
		}
	}
	sortedToks := make([]string, 0, len(tokens))
	for tok := range tokens {
		if len(tok) >= 5 {
			sortedToks = append(sortedToks, tok)
		}
	}
	sort.Slice(sortedToks, func(i, j int) bool {
		if len(sortedToks[i]) != len(sortedToks[j]) {
			return len(sortedToks[i]) > len(sortedToks[j])
		}
		return sortedToks[i] < sortedToks[j]
	})
	for _, tok := range sortedToks {
		parts = append(parts, tok)
		if len(parts) >= 2 {
			break
		}
	}
	return strings.Join(parts, " ")
}
