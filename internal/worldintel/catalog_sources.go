package worldintel

// curatedCatalogSources returns the curated high-alpha direct RSS
// and public Telegram OSINT sources (all 0-by-default opt-in, appended after indices 0..32).
func curatedCatalogSources() []SourceConfig {
	rss := func(id, name, endpoint, cat, reg, pack string, tier int, srcType, risk string, pollSec int) SourceConfig {
		return SourceConfig{
			ID:              id,
			Name:            name,
			Kind:            KindRSS,
			Endpoint:        endpoint,
			Category:        cat,
			Region:          reg,
			Lane:            LaneBroad,
			PackID:          pack,
			Tier:            tier,
			SourceType:      srcType,
			PropagandaRisk:  risk,
			PollIntervalSec: pollSec,
			Enabled:         false,
			BuiltIn:         true,
		}
	}
	tg := func(id, name, handle, cat, reg, pack string, tier int, srcType, risk string, pollSec int) SourceConfig {
		return SourceConfig{
			ID:              id,
			Name:            name,
			Kind:            KindTelegramChannel,
			Endpoint:        "https://t.me/s/" + handle,
			Category:        cat,
			Region:          reg,
			Lane:            LaneFast,
			PackID:          pack,
			Tier:            tier,
			SourceType:      srcType,
			PropagandaRisk:  risk,
			PollIntervalSec: pollSec,
			Enabled:         false,
			BuiltIn:         true,
		}
	}

	return []SourceConfig{
		// Core Macro & Central Banks additions
		rss("bis-speeches", "BIS Central Bank Speeches", "https://www.bis.org/doclist/cbspeeches.rss", CategoryMacro, RegionGlobal, "core-macro", TierWire, "gov", RiskLow, 300),
		rss("bloomberg-markets", "Bloomberg Markets", "https://www.bloomberg.com/feeds/markets/news.rss", CategoryMacro, RegionGlobal, "core-macro", TierWire, "market", RiskLow, 180),
		rss("ft-home", "Financial Times", "https://www.ft.com/rss/home/international", CategoryMacro, RegionEU, "core-macro", TierEstablished, "market", RiskLow, 240),
		rss("marketwatch-top", "MarketWatch Top Stories", "https://feeds.content.dowjones.io/public/rss/mw_topstories", CategoryMacro, RegionNA, "core-macro", TierEstablished, "market", RiskLow, 180),
		rss("cnbc-markets", "CNBC Markets", "https://www.cnbc.com/id/100003114/device/rss/rss.html", CategoryMacro, RegionNA, "core-macro", TierEstablished, "market", RiskLow, 180),
		rss("yahoo-finance", "Yahoo Finance Top Stories", "https://feeds.finance.yahoo.com/rss/2.0/headline?s=^GSPC,BTC-USD&region=US&lang=en-US", CategoryMacro, RegionNA, "core-macro", TierSpecialty, "market", RiskLow, 240),
		rss("politico-policy", "Politico Policy & Politics", "https://rss.politico.com/politics-news.xml", CategoryPolicy, RegionNA, "core-macro", TierEstablished, "mainstream", RiskLow, 240),

		// Crypto & DeFi additions
		rss("cointelegraph-rss", "Cointelegraph", "https://cointelegraph.com/rss", CategoryCrypto, RegionGlobal, "crypto-fast-lane", TierSpecialty, "market", RiskLow, 180),
		rss("decrypt-rss", "Decrypt Crypto", "https://decrypt.co/feed", CategoryCrypto, RegionGlobal, "crypto-fast-lane", TierSpecialty, "market", RiskLow, 180),
		rss("thedefiant-rss", "The Defiant DeFi", "https://thedefiant.io/api/feed", CategoryCrypto, RegionGlobal, "crypto-fast-lane", TierSpecialty, "market", RiskLow, 240),
		rss("chainwire-rss", "Chainwire Crypto PR", "https://chainwire.org/feed/", CategoryCrypto, RegionGlobal, "crypto-fast-lane", TierSpecialty, "wire", RiskLow, 180),
		rss("cryptoslate-rss", "CryptoSlate", "https://cryptoslate.com/feed/", CategoryCrypto, RegionGlobal, "crypto-fast-lane", TierSpecialty, "market", RiskLow, 240),
		rss("bitcoinmagazine-rss", "Bitcoin Magazine", "https://bitcoinmagazine.com/feed", CategoryCrypto, RegionGlobal, "crypto-fast-lane", TierSpecialty, "market", RiskLow, 300),
		rss("unchained-rss", "Unchained Crypto", "https://unchainedcrypto.com/feed/", CategoryCrypto, RegionGlobal, "crypto-fast-lane", TierSpecialty, "market", RiskLow, 300),
		rss("bloomberg-crypto", "Bloomberg Crypto", "https://www.bloomberg.com/feeds/crypto/news.rss", CategoryCrypto, RegionGlobal, "crypto-fast-lane", TierWire, "market", RiskLow, 180),

		// SEC & Policy addition
		rss("sec-press-releases", "SEC Press Releases", "https://www.sec.gov/news/pressreleases.rss", CategoryPolicy, RegionNA, "sec-filings", TierWire, "gov", RiskLow, 180),

		// Equities & Corporate Wires additions
		rss("prnewswire-releases", "PR Newswire Releases", "https://www.prnewswire.com/rss/news-releases-list.rss", CategoryEquities, RegionNA, "equities-wires", TierEstablished, "wire", RiskLow, 180),
		rss("seekingalpha-currents", "Seeking Alpha Market Currents", "https://seekingalpha.com/market_currents.xml", CategoryEquities, RegionNA, "equities-wires", TierEstablished, "market", RiskLow, 180),
		rss("foxbusiness-latest", "Fox Business Latest", "https://moxie.foxbusiness.com/google-publisher/latest.xml", CategoryEquities, RegionNA, "equities-wires", TierEstablished, "market", RiskMedium, 240),
		rss("businessinsider-rss", "Business Insider", "https://feeds.businessinsider.com/custom/all", CategoryEquities, RegionNA, "equities-wires", TierEstablished, "market", RiskLow, 240),

		// AI, Semis & Tech Pack
		rss("venturebeat-ai", "VentureBeat AI", "https://venturebeat.com/category/ai/feed/", CategoryEquities, RegionNA, "", TierSpecialty, "tech", RiskLow, 600),
		rss("techcrunch-ai", "TechCrunch AI", "https://techcrunch.com/category/artificial-intelligence/feed/", CategoryEquities, RegionNA, "ai-semis-tech", TierEstablished, "tech", RiskLow, 300),
		rss("theverge-ai", "The Verge AI", "https://www.theverge.com/rss/ai-artificial-intelligence/index.xml", CategoryEquities, RegionNA, "ai-semis-tech", TierSpecialty, "tech", RiskLow, 300),
		rss("mit-techreview-ai", "MIT Tech Review AI", "https://www.technologyreview.com/topic/artificial-intelligence/feed", CategoryEquities, RegionNA, "ai-semis-tech", TierEstablished, "tech", RiskLow, 300),
		rss("politico-tech", "Politico Tech Policy", "https://rss.politico.com/technology.xml", CategoryPolicy, RegionNA, "ai-semis-tech", TierEstablished, "tech", RiskLow, 300),
		rss("infoq-tech", "InfoQ Engineering", "https://feed.infoq.com/", CategoryEquities, RegionGlobal, "ai-semis-tech", TierSpecialty, "tech", RiskLow, 360),
		rss("thenewstack-infra", "The New Stack Cloud", "https://thenewstack.io/feed/", CategoryEquities, RegionGlobal, "ai-semis-tech", TierSpecialty, "tech", RiskLow, 360),

		// Geopolitics, Defense & Maritime Chokepoints
		rss("gcaptain-maritime", "gCaptain Maritime & Shipping", "https://gcaptain.com/feed/", CategoryEnergy, RegionGlobal, "geo-energy", TierSpecialty, "intel", RiskLow, 240),
		rss("defenseone-rss", "Defense One", "https://www.defenseone.com/rss/all/", CategoryConflict, RegionNA, "geo-energy", TierSpecialty, "intel", RiskLow, 240),
		rss("breakingdefense-rss", "Breaking Defense", "https://breakingdefense.com/feed/", CategoryConflict, RegionGlobal, "geo-energy", TierSpecialty, "intel", RiskLow, 240),
		rss("aljazeera-world", "Al Jazeera World", "https://www.aljazeera.com/xml/rss/all.xml", CategoryGeopolitics, RegionMENA, "geo-energy", TierEstablished, "mainstream", RiskMedium, 180),
		rss("dw-world", "DW World News", "https://rss.dw.com/xml/rss-en-all", CategoryGeopolitics, RegionEU, "geo-energy", TierEstablished, "mainstream", RiskLow, 240),
		rss("bbc-asia", "BBC Asia Pacific", "https://feeds.bbci.co.uk/news/world/asia/rss.xml", CategoryGeopolitics, RegionAPAC, "geo-energy", TierEstablished, "mainstream", RiskLow, 240),
		rss("france24-apac", "France 24 Asia Pacific", "https://www.france24.com/en/asia-pacific/rss", CategoryGeopolitics, RegionAPAC, "geo-energy", TierEstablished, "mainstream", RiskLow, 240),
		rss("scmp-asia", "South China Morning Post", "https://www.scmp.com/rss/91/feed/", CategoryGeopolitics, RegionAPAC, "geo-energy", TierEstablished, "mainstream", RiskMedium, 240),
		rss("kyivindependent-rss", "Kyiv Independent", "https://kyivindependent.com/news-archive/rss/", CategoryConflict, RegionEU, "geo-energy", TierEstablished, "mainstream", RiskMedium, 240),
		rss("iranintl-rss", "Iran International EN", "https://www.iranintl.com/en/feed", CategoryGeopolitics, RegionMENA, "geo-energy", TierSpecialty, "mainstream", RiskMedium, 240),

		// Commodities, Oil & Metals Pack
		rss("oilprice-main", "OilPrice.com", "https://oilprice.com/rss/main", CategoryEnergy, RegionGlobal, "commodities-metals", TierEstablished, "market", RiskLow, 240),
		rss("rigzone-energy", "Rigzone Oil & Gas", "https://www.rigzone.com/news/rss/rigzone_latest.aspx", CategoryEnergy, RegionGlobal, "commodities-metals", TierSpecialty, "market", RiskLow, 300),
		rss("eia-press", "US EIA Press Room", "https://www.eia.gov/rss/press_rss.xml", CategoryEnergy, RegionNA, "commodities-metals", TierWire, "gov", RiskLow, 300),
		rss("ft-energy", "FT Energy", "https://www.ft.com/energy?format=rss", CategoryEnergy, RegionEU, "commodities-metals", TierEstablished, "market", RiskLow, 300),
		rss("mining-com", "Mining.com Metals", "https://www.mining.com/feed/", CategoryEnergy, RegionGlobal, "", TierSpecialty, "market", RiskLow, 300),
		rss("seekingalpha-metals", "Seeking Alpha Gold & Metals", "https://seekingalpha.com/tag/gold-and-precious-metals.xml", CategoryMacro, RegionGlobal, "commodities-metals", TierSpecialty, "market", RiskLow, 300),
		rss("goldseek-rss", "GoldSeek Bullion", "https://goldseek.com/rss.xml", CategoryMacro, RegionGlobal, "commodities-metals", TierSpecialty, "market", RiskLow, 360),
		rss("silverseek-rss", "SilverSeek Metals", "https://silverseek.com/rss.xml", CategoryMacro, RegionGlobal, "commodities-metals", TierSpecialty, "market", RiskLow, 360),
		rss("northernminer-rss", "Northern Miner", "https://www.northernminer.com/feed/", CategoryEnergy, RegionNA, "commodities-metals", TierSpecialty, "market", RiskLow, 360),

		// Cyber & Security Pack
		rss("krebs-security", "Krebs on Security", "https://krebsonsecurity.com/feed/", CategoryPolicy, RegionNA, "cyber-exploits", TierSpecialty, "intel", RiskLow, 300),
		tg("tg-vxunderground", "Telegram · vx-underground", "vxunderground", CategoryPolicy, RegionGlobal, "cyber-exploits", TierSpecialty, "intel", RiskMedium, 90),
		tg("tg-darkwebinformer", "Telegram · Dark Web Informer", "DarkWebInformer", CategoryPolicy, RegionGlobal, "cyber-exploits", TierSpecialty, "intel", RiskMedium, 90),
		tg("tg-thecyberwire", "Telegram · The CyberWire", "thecyberwire", CategoryPolicy, RegionGlobal, "cyber-exploits", TierSpecialty, "intel", RiskLow, 120),
		tg("tg-falconfeeds", "Telegram · FalconFeeds", "falconfeeds", CategoryPolicy, RegionGlobal, "cyber-exploits", TierSpecialty, "intel", RiskMedium, 120),
		tg("tg-cyberdetective", "Telegram · CyberDetective", "CyberDetective", CategoryPolicy, RegionGlobal, "cyber-exploits", TierSpecialty, "intel", RiskMedium, 120),

		// Telegram Breaking Wires additions
		tg("tg-unfolded", "Telegram · Unfolded Crypto", "unfolded", CategoryCrypto, RegionGlobal, "telegram-breaking", TierEstablished, "wire", RiskLow, 60),
		tg("tg-cnalatest", "Telegram · CNA Latest", "cnalatest", CategoryGeopolitics, RegionAPAC, "telegram-breaking", TierEstablished, "mainstream", RiskLow, 90),
		tg("tg-timesofisrael", "Telegram · Times of Israel", "TimesofIsrael", CategoryGeopolitics, RegionMENA, "telegram-breaking", TierEstablished, "mainstream", RiskLow, 90),
		tg("tg-france24-en", "Telegram · France 24 EN", "france24_en", CategoryGeopolitics, RegionEU, "telegram-breaking", TierEstablished, "mainstream", RiskMedium, 90),
		tg("tg-wamnews-en", "Telegram · WAM Emirates Wire", "wamnews_en", CategoryGeopolitics, RegionMENA, "telegram-breaking", TierWire, "wire", RiskMedium, 90),

		// Telegram OSINT Conflict & Geopolitics Pack (curated OSINT channels)
		tg("tg-osintdefender", "Telegram · OSINTdefender", "OSINTdefender", CategoryConflict, RegionGlobal, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 60),
		tg("tg-auroraintel", "Telegram · Aurora Intel", "AuroraIntel", CategoryConflict, RegionGlobal, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 60),
		tg("tg-clashreport", "Telegram · Clash Report", "ClashReport", CategoryConflict, RegionGlobal, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 60),
		tg("tg-deepstateua", "Telegram · DeepState UA", "DeepStateUA", CategoryConflict, RegionEU, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 90),
		tg("tg-iranintl-en", "Telegram · Iran International", "IranIntl_En", CategoryGeopolitics, RegionMENA, "telegram-osint-geo", TierEstablished, "mainstream", RiskMedium, 90),
		tg("tg-middleeasteye", "Telegram · Middle East Eye", "MiddleEastEye_TG", CategoryGeopolitics, RegionMENA, "telegram-osint-geo", TierEstablished, "mainstream", RiskMedium, 90),
		tg("tg-englishabuali", "Telegram · Abu Ali Express EN", "englishabuali", CategoryGeopolitics, RegionMENA, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 90),
		tg("tg-warfareanalysis", "Telegram · Warfare Analysis", "warfareanalysis", CategoryConflict, RegionGlobal, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 90),
		tg("tg-bellingcat", "Telegram · Bellingcat OSINT", "bellingcat", CategoryGeopolitics, RegionGlobal, "telegram-osint-geo", TierSpecialty, "intel", RiskLow, 120),
		tg("tg-nexta-tv", "Telegram · NEXTA Europe", "nexta_tv", CategoryGeopolitics, RegionEU, "telegram-osint-geo", TierSpecialty, "mainstream", RiskMedium, 90),
		tg("tg-wfwitness", "Telegram · Witness Breaking", "wfwitness", CategoryConflict, RegionGlobal, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 90),
		tg("tg-middleeastspectator", "Telegram · Middle East Spectator", "Middle_East_Spectator", CategoryGeopolitics, RegionMENA, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 90),
		tg("tg-rnintel", "Telegram · RN Intel", "rnintel", CategoryConflict, RegionGlobal, "telegram-osint-geo", TierSpecialty, "intel", RiskMedium, 90),

		// Global entity-tagged market news API (optional key via Data & APIs)
		{
			ID:              "marketaux-news",
			Name:            "Marketaux Global Market News",
			Kind:            KindMarketaux,
			Endpoint:        "https://api.marketaux.com/v1/news/all?language=en&filter_entities=true&limit=20",
			Category:        CategoryEquities,
			Region:          RegionGlobal,
			Lane:            LaneBroad,
			PackID:          "equities-wires",
			Tier:            TierEstablished,
			SourceType:      "market",
			PropagandaRisk:  RiskLow,
			PollIntervalSec: 300,
			Enabled:         false,
			BuiltIn:         true,
		},
	}
}
