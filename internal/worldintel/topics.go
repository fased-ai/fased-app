package worldintel

import (
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	reSportsMatchOnDate = regexp.MustCompile(`(?i)\b(win|draw|lose|score|beat)\s+on\s+20\d{2}-\d{2}-\d{2}\b`)

	noisyEnglishTickers = map[string]bool{
		"THE": true, "AND": true, "FOR": true, "ALL": true, "ARE": true,
		"NOT": true, "YOU": true, "NEW": true, "NOW": true, "HAS": true,
		"WAS": true, "OUT": true, "BUY": true, "ITS": true, "ONE": true,
		"OUR": true, "WHO": true, "WHY": true, "HOW": true, "CAN": true,
		"WIN": true, "BIG": true, "TOP": true, "GET": true, "SET": true,
	}
	cryptoTopicTickers = map[string]bool{
		"BTC": true, "ETH": true, "SOL": true, "HYPE": true, "XRP": true,
		"DOGE": true, "BNB": true, "AVAX": true, "SUI": true, "LINK": true,
		"UNI": true, "AAVE": true, "ARB": true, "OP": true, "TON": true,
		"ADA": true, "DOT": true, "LTC": true, "BCH": true, "WIF": true,
		"PEPE": true, "BONK": true, "JUP": true, "USDC": true, "USDT": true,
		"MSTR": true, "COIN": true, "WENSAT": true, "SAT": true,
	}
	equitiesTopicTickers = map[string]bool{
		"NVDA": true, "AAPL": true, "MSFT": true, "TSLA": true, "META": true,
		"AMZN": true, "GOOGL": true, "GOOG": true, "AMD": true, "INTC": true,
		"NFLX": true, "PLTR": true, "SPY": true, "QQQ": true, "DIA": true,
		"IWM": true, "SPX": true, "NDQ": true, "TSM": true, "AVGO": true,
		"ORCL": true, "CRM": true, "JPM": true, "GS": true, "BAC": true,
		"COIN": true, "MSTR": true,
	}
	commoditiesTopicTickers = map[string]bool{
		"CL": true, "WTI": true, "BRENT": true, "OIL": true, "USOIL": true,
		"BRENTOIL": true, "NATGAS": true, "NG": true, "GOLD": true, "XAU": true,
		"SILVER": true, "XAG": true, "COPPER": true, "PLATINUM": true,
		"URANIUM": true, "USO": true, "GLD": true, "SLV": true,
	}
	macroTopicTickers = map[string]bool{
		"DXY": true, "USD": true, "EUR": true, "JPY": true, "GBP": true,
		"CHF": true, "CNY": true, "US10Y": true, "TLT": true, "VIX": true,
		"EURUSD": true, "USDJPY": true, "GBPUSD": true,
	}

	cryptoTopicKeywords = []string{
		"bitcoin", "ethereum", "solana", "crypto", "cryptocurrency", "stablecoin",
		"defi", "hyperliquid", "binance", "coinbase", "kraken", "polymarket",
		"on-chain", "onchain", "blockchain", "memecoin", "altcoin", "airdrop",
		"tether", "usdc", "usdt", "spot etf", "bitcoin etf", "eth etf",
		"smart contract", "bridge exploit", "wallet drain", "protocol hack",
	}
	macroTopicKeywords = []string{
		"federal reserve", "fomc", "jerome powell", "interest rate", "rate cut",
		"rate hike", "inflation", "cpi", "pce", "gdp", "nonfarm payroll", "payrolls",
		"unemployment", "recession", "treasury yield", "bond yield", "central bank",
		"ecb", "christine lagarde", "bank of japan", "boj", "bank of england",
		"boe", "quantitative tightening", "liquidity", "debt ceiling", "deficit",
		"imf", "world bank", "tariff", "tariffs", "stagflation", "yield curve",
	}
	equitiesTopicKeywords = []string{
		"earnings", "quarterly results", "guidance", "eps", "revenue beat",
		"revenue miss", "sec 8-k", "form 8-k", "form 4", "insider buy",
		"insider sell", "ipo", "nasdaq", "s&p 500", "dow jones", "wall street",
		"nvidia", "semiconductor", "ai chip", "data center", "openai", "anthropic",
		"stock split", "buyback", "dividend", "merger", "acquisition", "m&a",
		"trading halt", "nasdaq halt",
	}
	commoditiesTopicKeywords = []string{
		"crude oil", "wti", "brent", "opec", "opec+", "natural gas", "lng",
		"refinery", "pipeline", "tanker", "strait of hormuz", "hormuz", "suez",
		"red sea shipping", "gold price", "bullion", "silver price", "copper",
		"lithium", "uranium", "wheat", "grain", "rare earth", "oil inventory",
		"eia crude", "barrel", "energy supply",
	}
	geopoliticsTopicKeywords = []string{
		"sanctions", "diplomacy", "diplomatic", "nato", "g7", "g20", "brics",
		"summit", "treaty", "election", "parliament", "prime minister", "president",
		"foreign minister", "embassy", "taiwan strait", "south china sea",
		"trade war", "export control", "border", "united nations", "un security",
		"ceasefire", "nuclear talks",
	}
	conflictTopicKeywords = []string{
		"missile", "airstrike", "drone strike", "artillery", "shelling",
		"military strike", "troops", "invasion", "blockade", "warship",
		"naval", "submarine", "hezbollah", "houthi", "hamas", "idf", "pentagon",
		"escalation", "bombing", "insurgent", "frontline", "combat", "air defense",
	}
	policyTopicKeywords = []string{
		"sec ", "cftc", "ftc", "doj", "antitrust", "regulation", "regulatory",
		"legislation", "senate", "congress", "executive order", "supreme court",
		"lawsuit", "indictment", "compliance", "enforcement", "cyberattack",
		"ransomware", "zero-day", "cisa", "vulnerability",
	}

	extraSportsTeamTokens = map[string]bool{
		"vikings": true, "patriots": true, "pistons": true, "76ers": true,
		"nuggets": true, "warriors": true, "thunder": true, "suns": true,
		"knicks": true, "bucks": true, "heat": true, "mavs": true, "mavericks": true,
		"rockets": true, "clippers": true, "grizzlies": true, "pelicans": true,
		"spurs": true, "raptors": true, "bulls": true, "nets": true, "hawks": true,
		"hornets": true, "pacers": true, "cavaliers": true, "blazers": true,
		"timberwolves": true, "chiefs": true, "eagles": true, "cowboys": true,
		"bills": true, "ravens": true, "bengals": true, "packers": true,
		"steelers": true, "bears": true, "lions": true, "49ers": true,
		"seahawks": true, "broncos": true, "chargers": true, "raiders": true,
		"dolphins": true, "jets": true, "giants": true, "commanders": true,
		"falcons": true, "saints": true, "buccaneers": true, "panthers": true,
		"rams": true, "cardinals": true, "texans": true, "colts": true,
		"jaguars": true, "titans": true, "browns": true, "bruins": true,
		"rangers": true, "oilers": true, "maple": true, "canadiens": true,
		"dodgers": true, "astros": true, "braves": true, "phillies": true,
		"mets": true, "padres": true, "cubs": true, "redsox": true,
		"dreamleague": true, "ncaa": true, "nhl": true, "nfl": true, "nba": true,
		"mlb": true, "wnba": true, "mls": true, "atp": true, "wta": true,
		"pga": true, "nascar": true, "f1": true, "esl": true, "blast": true,
		"bo3": true, "bo5": true, "playoff": true,
		"fc": true, "cf": true, "uefa": true, "fifa": true,
		"leverkusen": true, "sociedad": true, "juventus": true,
		"arsenal": true, "chelsea": true, "liverpool": true, "tottenham": true,
		"dortmund": true, "villarreal": true, "sevilla": true, "valencia": true,
		"napoli": true, "fiorentina": true, "atalanta": true, "benfica": true,
		"sporting": true, "ajax": true, "feyenoord": true, "celtic": true,
	}
)

func filterNoisyTickers(tickers []string) []string {
	if len(tickers) == 0 {
		return nil
	}
	out := make([]string, 0, len(tickers))
	for _, tk := range tickers {
		clean := NormalizeTicker(tk)
		if clean == "" || noisyEnglishTickers[clean] {
			continue
		}
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// IsNoisySportsOrMicroMarket returns true for sports fixtures, esports matches,
// and ultra-short 5m/15m binary up/down markets that crowd out trading/macro intelligence.
func IsNoisySportsOrMicroMarket(question, slug, category string) bool {
	if reSportsMatchOnDate.MatchString(question) || reSportsMatchOnDate.MatchString(slug) {
		return true
	}
	combined := strings.TrimSpace(question + " " + slug)
	toks, padded := tokenizeForMatch(combined)
	if looksLikeSportsMarket(toks, category) {
		return true
	}
	for t := range toks {
		if extraSportsTeamTokens[t] {
			return true
		}
	}
	for _, phrase := range []string{
		" up or down ",
		" 5m ",
		" 15m ",
		" 5 min ",
		" 15 min ",
		" vs ",
		" vs. ",
		" o/u ",
		" over/under ",
		" spread ",
		" spread: ",
		" moneyline ",
		" map winner ",
		" map 1 ",
		" map 2 ",
		" natus vincere ",
		" team liquid ",
		" team spirit ",
		" faze clan ",
		" g2 esports ",
		" counter-strike ",
		" league of legends ",
		" valorant ",
		" dota ",
		" esports ",
		" premier league ",
		" champions league ",
		" la liga ",
		" serie a ",
		" bundesliga ",
		" formula 1 ",
		" grand prix ",
		" super bowl ",
		" world series ",
		" stanley cup ",
		" march madness ",
		" ufc ",
		" boxing ",
		" end in a draw ",
		" de fútbol ",
		" de futbol ",
		" ac milan ",
		" inter milan ",
		" real madrid ",
		" real sociedad ",
		" fc barcelona ",
		" bayer 04 ",
		" bayern munich ",
		" atletico madrid ",
		" manchester united ",
		" manchester city ",
		" paris saint ",
		" europa league ",
		" ligue 1 ",
		" copa del rey ",
		" club world cup ",
	} {
		if strings.Contains(padded, phrase) {
			return true
		}
	}
	return false
}

func matchesAnyKeyword(paddedLower string, keywords []string) bool {
	for _, kw := range keywords {
		if strings.Contains(paddedLower, kw) {
			return true
		}
	}
	return false
}

// ClassifyEventTopics assigns content-aware canonical multi-topic tags so articles from
// general wires (e.g. Reuters, Telegram) route accurately into Crypto, Macro, Equities,
// Commodities/Energy, Geopolitics, Conflict, and Policy terminal views.
func ClassifyEventTopics(title, summary, baseCategory, catalyst string, tickers []string) []string {
	set := make(map[string]bool, 4)
	base := NormalizeCategory(baseCategory)
	if base != "" && base != CategorySidecar {
		set[base] = true
		if base == CategoryEnergy {
			set["commodities"] = true
		}
	}

	catLower := strings.ToLower(strings.TrimSpace(catalyst))
	switch catLower {
	case CatalystCentralBank, CatalystMacroPrint:
		set[CategoryMacro] = true
	case CatalystSEC8K, CatalystEarnings, CatalystHalt:
		set[CategoryEquities] = true
		if catLower == CatalystSEC8K {
			set[CategoryPolicy] = true
		}
	case CatalystExploit, CatalystListing:
		set[CategoryCrypto] = true
	case CatalystGeopolitics:
		set[CategoryGeopolitics] = true
	case "sanctions":
		set[CategoryGeopolitics] = true
		set[CategoryPolicy] = true
	case "conflict":
		set[CategoryConflict] = true
		set[CategoryGeopolitics] = true
	case CatalystPolicy:
		set[CategoryPolicy] = true
	}

	for _, rawTk := range tickers {
		tk := NormalizeTicker(rawTk)
		if tk == "" {
			continue
		}
		if cryptoTopicTickers[tk] {
			set[CategoryCrypto] = true
		}
		if equitiesTopicTickers[tk] {
			set[CategoryEquities] = true
		}
		if commoditiesTopicTickers[tk] {
			set["commodities"] = true
			set[CategoryEnergy] = true
		}
		if macroTopicTickers[tk] {
			set[CategoryMacro] = true
		}
	}

	padded := " " + strings.ToLower(strings.TrimSpace(title+" "+summary)) + " "
	if matchesAnyKeyword(padded, cryptoTopicKeywords) {
		set[CategoryCrypto] = true
	}
	if matchesAnyKeyword(padded, macroTopicKeywords) {
		set[CategoryMacro] = true
	}
	if matchesAnyKeyword(padded, equitiesTopicKeywords) {
		set[CategoryEquities] = true
	}
	if matchesAnyKeyword(padded, commoditiesTopicKeywords) {
		set["commodities"] = true
		set[CategoryEnergy] = true
	}
	if matchesAnyKeyword(padded, geopoliticsTopicKeywords) {
		set[CategoryGeopolitics] = true
	}
	if matchesAnyKeyword(padded, conflictTopicKeywords) {
		set[CategoryConflict] = true
		set[CategoryGeopolitics] = true
	}
	if matchesAnyKeyword(padded, policyTopicKeywords) {
		set[CategoryPolicy] = true
	}

	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ClassifyPredictionCategory upgrades generic prediction-market categories ("prediction", "")
// into actionable trading domains (crypto, macro, equities, energy, conflict, geopolitics, policy).
func ClassifyPredictionCategory(question, slug, rawCategory string, tickers []string) string {
	norm := NormalizeCategory(rawCategory)
	if norm != "" && norm != CategoryPrediction && norm != CategorySidecar {
		return norm
	}
	topics := ClassifyEventTopics(question, slug, "", "", tickers)
	for _, preferred := range []string{
		CategoryCrypto,
		CategoryMacro,
		CategoryEquities,
		CategoryEnergy,
		CategoryConflict,
		CategoryGeopolitics,
		CategoryPolicy,
	} {
		for _, got := range topics {
			if got == preferred {
				return preferred
			}
		}
	}
	if norm != "" {
		return norm
	}
	return CategoryPrediction
}

// ParsePredictionEndTime parses RFC3339 or YYYY-MM-DD prediction market expiry dates.
func ParsePredictionEndTime(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			// Date-only end dates represent the end of that UTC day.
			if layout == "2006-01-02" {
				t = t.Add(23*time.Hour + 59*time.Minute + 59*time.Second)
			}
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// IsExpiredOrResolvedPrediction returns true if a prediction market is past its
// endDate or effectively already settled (>=99.5% or <=0.5% implied probability).
func IsExpiredOrResolvedPrediction(m PredictionMarket, now time.Time) bool {
	if endT, ok := ParsePredictionEndTime(m.EndDate); ok {
		if endT.Before(now.UTC().Add(-5 * time.Minute)) {
			return true
		}
	}
	if m.YesProb >= 0.995 || m.YesProb <= 0.005 {
		return true
	}
	return false
}

func isNoisyStoredOddsShiftEvent(ev IntelEvent) bool {
	if ev.Category != CategoryPrediction && !strings.HasSuffix(ev.SourceID, "-ws") && !strings.Contains(ev.Title, "Odds Shift") {
		return false
	}
	return IsNoisySportsOrMicroMarket(ev.Title, ev.URL, ev.Category)
}

// IsSignalEvent returns true when a headline represents actionable market signal rather
// than opinion, clickbait speculation, historical retrospectives, or low-signal chatter.
func IsSignalEvent(ev IntelEvent) bool {
	if ev.IsOpinion || ev.IsHistorical {
		return false
	}
	flags := ClassifyNoise(ev.Title, ev.Summary, ev.URL, time.Time{})
	if flags.IsJunk() || flags.IsClickbait || flags.IsFeelGood || flags.IsEphemeralLive || flags.IsOpinion || flags.IsHistorical {
		return false
	}
	if ev.Importance >= 45 || ev.Urgency >= 0.45 || ev.UniquePublishers >= 2 || ev.Lane == LaneFast {
		return true
	}
	if ev.Catalyst != "" && ev.Catalyst != CatalystGeneral && ev.Catalyst != CatalystRumor {
		return true
	}
	return false
}

func enrichEventsTopicsAndFilterNoise(events []IntelEvent) []IntelEvent {
	if len(events) == 0 {
		return events
	}
	out := make([]IntelEvent, 0, len(events))
	for _, ev := range events {
		if isNoisyStoredOddsShiftEvent(ev) {
			continue
		}
		if ClassifyNoise(ev.Title, ev.Summary, ev.URL, time.Time{}).IsJunk() {
			continue
		}
		ev.Tickers = filterNoisyTickers(ev.Tickers)
		if len(ev.Topics) == 0 {
			ev.Topics = ClassifyEventTopics(ev.Title, ev.Summary, ev.Category, ev.Catalyst, ev.Tickers)
		}
		out = append(out, ev)
	}
	return out
}
