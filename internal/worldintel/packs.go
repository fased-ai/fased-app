package worldintel

// CuratedSourcePacks groups built-in high-alpha sources into 1-click curated packs
// for the #data (Macro & News) hub. Every pack starts opt-in (0-by-default).
func CuratedSourcePacks() []SourcePack {
	return []SourcePack{
		{
			ID:          "core-macro",
			Name:        "Core Macro & Central Banks",
			Category:    CategoryMacro,
			Description: "Fed, ECB, BoE, BoJ press releases, World Bank CPI, and global macro wires.",
			SourceIDs:   []string{"fed-press", "ecb-press", "boe-press", "boj-press", "worldbank-gdp"},
		},
		{
			ID:          "crypto-fast-lane",
			Name:        "Crypto Fast Lane",
			Category:    CategoryCrypto,
			Description: "Tree of Alpha WS push stream, CoinDesk, The Block, GlobeNewswire, and CryptoPanic (BYOK).",
			SourceIDs:   []string{"treeofalpha-ws", "coindesk-rss", "theblock-rss", "globenewswire-crypto", "cryptopanic"},
		},
		{
			ID:          "sec-filings",
			Name:        "SEC Filings & Halts",
			Category:    CategoryPolicy,
			Description: "SEC EDGAR 8-K item stream (M&A, earnings, restatements), S-3/13D, Form 4 insiders, and NASDAQ trade halts.",
			SourceIDs:   []string{"sec-8k-filings", "sec-s3-13d", "sec-form4-insiders", "nasdaq-halts"},
		},
		{
			ID:          "equities-wires",
			Name:        "Equities & Corporate Wires",
			Category:    CategoryEquities,
			Description: "Business Wire corporate press releases, Bluesky Jetstream journalists, Finnhub & Alpaca Benzinga News WS (BYOK).",
			SourceIDs:   []string{"businesswire-finance", "bluesky-jetstream", "alpaca-news-ws", "finnhub-news"},
		},
		{
			ID:          "geo-energy",
			Name:        "Geopolitics, Cyber & Energy",
			Category:    CategoryGeopolitics,
			Description: "GDELT macro/geo, UCDP conflict, EIA energy releases, CISA cyber alerts, and USGS seismic.",
			SourceIDs:   []string{"gdelt-global", "ucdp-conflict", "eia-energy", "cisa-advisories", "usgs-quakes"},
		},
		{
			ID:          "prediction-odds",
			Name:        "Prediction Markets",
			Category:    CategoryPrediction,
			Description: "Polymarket REST + Live CLOB Odds WS and Kalshi read-only odds & spread detector.",
			SourceIDs:   []string{"polymarket-top", "polymarket-clob-ws", "kalshi-open"},
		},
		{
			ID:          "telegram-breaking",
			Name:        "Telegram Breaking Wires",
			Category:    CategoryMacro,
			Description: "Public breaking-news Telegram channels (WatcherGuru, BNO News, Spectator Index, LiveUAMap, The Hacker News) — zero bot token required.",
			SourceIDs:   []string{"tg-watcherguru", "tg-bnonews", "tg-spectatorindex", "tg-liveuamap", "tg-thehackernews"},
		},
	}
}
