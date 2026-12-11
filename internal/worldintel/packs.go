package worldintel

// CuratedSourcePacks groups built-in high-alpha sources into 1-click curated packs
// for the #data (Macro & News) hub and #news Desk Starter. Every pack starts opt-in (0-by-default).
func CuratedSourcePacks() []SourcePack {
	return []SourcePack{
		{
			ID:          "core-macro",
			Name:        "Core Macro & Central Banks",
			Category:    CategoryMacro,
			Description: "Fed, ECB, BoE, BoJ, BIS speeches, World Bank CPI, Bloomberg Markets, FT, CNBC, MarketWatch, and Politico.",
			SourceIDs: []string{
				"fed-press", "ecb-press", "boe-press", "boj-press", "worldbank-gdp",
				"bis-speeches", "bloomberg-markets", "ft-home", "marketwatch-top",
				"cnbc-markets", "yahoo-finance", "politico-policy",
			},
		},
		{
			ID:          "crypto-fast-lane",
			Name:        "Crypto Fast Lane",
			Category:    CategoryCrypto,
			Description: "Tree of Alpha WS push, Bloomberg Crypto, CoinDesk, The Block, Cointelegraph, Decrypt, The Defiant, Chainwire, and CryptoPanic (BYOK).",
			SourceIDs: []string{
				"treeofalpha-ws", "coindesk-rss", "theblock-rss", "globenewswire-crypto", "cryptopanic",
				"cointelegraph-rss", "decrypt-rss", "thedefiant-rss", "chainwire-rss",
				"cryptoslate-rss", "bitcoinmagazine-rss", "unchained-rss", "bloomberg-crypto",
			},
		},
		{
			ID:          "sec-filings",
			Name:        "SEC Filings & Halts",
			Category:    CategoryPolicy,
			Description: "SEC EDGAR 8-K item stream, S-3/13D, Form 4 insiders, SEC Press Releases, and NASDAQ trade halts.",
			SourceIDs:   []string{"sec-8k-filings", "sec-s3-13d", "sec-form4-insiders", "sec-press-releases", "nasdaq-halts"},
		},
		{
			ID:          "equities-wires",
			Name:        "Equities & Corporate Wires",
			Category:    CategoryEquities,
			Description: "Business Wire, PR Newswire, Seeking Alpha, Fox Business, Business Insider, Bluesky Jetstream, Finnhub & Alpaca News WS (BYOK).",
			SourceIDs: []string{
				"businesswire-finance", "bluesky-jetstream", "alpaca-news-ws", "finnhub-news",
				"prnewswire-releases", "seekingalpha-currents", "foxbusiness-latest", "businessinsider-rss",
			},
		},
		{
			ID:          "ai-semis-tech",
			Name:        "AI, Semis & Tech Policy",
			Category:    CategoryEquities,
			Description: "VentureBeat AI, The Verge AI, MIT Tech Review, Politico Tech, InfoQ, and The New Stack.",
			SourceIDs:   []string{"venturebeat-ai", "theverge-ai", "mit-techreview-ai", "politico-tech", "infoq-tech", "thenewstack-infra"},
		},
		{
			ID:          "geo-energy",
			Name:        "Geopolitics, Defense & Maritime",
			Category:    CategoryGeopolitics,
			Description: "GDELT, UCDP conflict, USGS seismic, gCaptain maritime chokepoints, Defense One, Breaking Defense, Al Jazeera, DW, BBC Asia, SCMP, Kyiv Independent, and Iran Intl.",
			SourceIDs: []string{
				"gdelt-global", "ucdp-conflict", "eia-energy", "cisa-advisories", "usgs-quakes",
				"gcaptain-maritime", "defenseone-rss", "breakingdefense-rss", "aljazeera-world",
				"dw-world", "bbc-asia", "france24-apac", "scmp-asia", "kyivindependent-rss", "iranintl-rss",
			},
		},
		{
			ID:          "commodities-metals",
			Name:        "Energy, Oil & Metals",
			Category:    CategoryEnergy,
			Description: "OilPrice.com, Rigzone, US EIA Press Room, FT Energy, Mining.com, Seeking Alpha Gold, GoldSeek, SilverSeek, and Northern Miner.",
			SourceIDs: []string{
				"oilprice-main", "rigzone-energy", "eia-press", "ft-energy",
				"mining-com", "seekingalpha-metals", "goldseek-rss", "silverseek-rss", "northernminer-rss",
			},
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
			Description: "Public breaking-news Telegram channels (WatcherGuru, Unfolded, BNO News, Spectator Index, LiveUAMap, CNA, Times of Israel, France 24, WAM) — zero bot token required.",
			SourceIDs: []string{
				"tg-watcherguru", "tg-bnonews", "tg-spectatorindex", "tg-liveuamap", "tg-thehackernews",
				"tg-unfolded", "tg-cnalatest", "tg-timesofisrael", "tg-france24-en", "tg-wamnews-en",
			},
		},
		{
			ID:          "telegram-osint-geo",
			Name:        "Telegram OSINT Conflict & Geo",
			Category:    CategoryConflict,
			Description: "WorldMonitor curated OSINT Telegram wires (OSINTdefender, Aurora Intel, Clash Report, DeepState UA, Iran Intl, Middle East Eye, Bellingcat, NEXTA, RN Intel).",
			SourceIDs: []string{
				"tg-osintdefender", "tg-auroraintel", "tg-clashreport", "tg-deepstateua",
				"tg-iranintl-en", "tg-middleeasteye", "tg-englishabuali", "tg-warfareanalysis",
				"tg-bellingcat", "tg-nexta-tv", "tg-wfwitness", "tg-middleeastspectator", "tg-rnintel",
			},
		},
		{
			ID:          "cyber-exploits",
			Name:        "Cyber & Security Advisories",
			Category:    CategoryPolicy,
			Description: "CISA Advisories, Krebs on Security, and public cyber-intel Telegram wires (The Hacker News, vx-underground, Dark Web Informer, The CyberWire, FalconFeeds).",
			SourceIDs: []string{
				"cisa-advisories", "krebs-security", "tg-thehackernews",
				"tg-vxunderground", "tg-darkwebinformer", "tg-thecyberwire", "tg-falconfeeds", "tg-cyberdetective",
			},
		},
	}
}
