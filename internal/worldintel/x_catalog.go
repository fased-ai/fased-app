package worldintel

// CuratedXAccount represents a verified WorldMonitor X (Twitter) news account with immutable numeric ID.
type CuratedXAccount struct {
	Handle    string `json:"handle"`
	AccountID string `json:"accountId"`
	Name      string `json:"name"`
	Topic     string `json:"topic"`
	Region    string `json:"region"`
	Tier      int    `json:"tier"`
}

// CuratedXAccounts returns all 65 verified WorldMonitor news/OSINT/cyber X accounts with immutable accountIds
// for 1-click pinning inside the BYOK X API v2 Single-List poller.
func CuratedXAccounts() []CuratedXAccount {
	return []CuratedXAccount{
		{Handle: "Reuters", AccountID: "1652541", Name: "Reuters", Topic: "breaking", Region: "global", Tier: 1},
		{Handle: "AP", AccountID: "51241574", Name: "AP News", Topic: "breaking", Region: "global", Tier: 1},
		{Handle: "AFP", AccountID: "380648579", Name: "AFP", Topic: "breaking", Region: "global", Tier: 1},
		{Handle: "BBCBreaking", AccountID: "5402612", Name: "BBC World", Topic: "breaking", Region: "global", Tier: 2},
		{Handle: "BBCWorld", AccountID: "742143", Name: "BBC World", Topic: "geopolitics", Region: "global", Tier: 2},
		{Handle: "nytimes", AccountID: "807095", Name: "New York Times", Topic: "geopolitics", Region: "global", Tier: 2},
		{Handle: "WSJ", AccountID: "3108351", Name: "Wall Street Journal", Topic: "geopolitics", Region: "global", Tier: 1},
		{Handle: "washingtonpost", AccountID: "2467791", Name: "Washington Post", Topic: "geopolitics", Region: "na", Tier: 2},
		{Handle: "CNN", AccountID: "759251", Name: "CNN World", Topic: "breaking", Region: "global", Tier: 2},
		{Handle: "cnnbrk", AccountID: "428333", Name: "CNN World", Topic: "breaking", Region: "global", Tier: 2},
		{Handle: "guardian", AccountID: "87818409", Name: "Guardian World", Topic: "geopolitics", Region: "global", Tier: 2},
		{Handle: "FT", AccountID: "18949452", Name: "Financial Times", Topic: "geopolitics", Region: "global", Tier: 2},
		{Handle: "TheEconomist", AccountID: "5988062", Name: "The Economist", Topic: "geopolitics", Region: "global", Tier: 2},
		{Handle: "business", AccountID: "34713362", Name: "Bloomberg", Topic: "breaking", Region: "global", Tier: 1},
		{Handle: "DeutscheWelle", AccountID: "16449615", Name: "DW News", Topic: "geopolitics", Region: "eu", Tier: 2},
		{Handle: "France24_en", AccountID: "25049056", Name: "France 24", Topic: "geopolitics", Region: "eu", Tier: 2},
		{Handle: "AJEnglish", AccountID: "4970411", Name: "Al Jazeera", Topic: "middleeast", Region: "mena", Tier: 2},
		{Handle: "AlArabiya_Eng", AccountID: "22240612", Name: "Al Arabiya", Topic: "middleeast", Region: "mena", Tier: 2},
		{Handle: "nhk_news", AccountID: "204245399", Name: "NHK News", Topic: "geopolitics", Region: "apac", Tier: 2},
		{Handle: "NikkeiAsia", AccountID: "436429668", Name: "Nikkei Asia", Topic: "geopolitics", Region: "apac", Tier: 2},
		{Handle: "KyivIndependent", AccountID: "1462548977367359490", Name: "Kyiv Independent", Topic: "conflict", Region: "eu", Tier: 2},
		{Handle: "Ukrinform_News", AccountID: "3342536589", Name: "Ukrinform", Topic: "conflict", Region: "eu", Tier: 1},
		{Handle: "Liveuamap", AccountID: "2388075212", Name: "LiveUAMap", Topic: "breaking", Region: "global", Tier: 3},
		{Handle: "BNONews", AccountID: "189305014", Name: "BNO News", Topic: "breaking", Region: "global", Tier: 1},
		{Handle: "TimesofIsrael", AccountID: "432557320", Name: "Times of Israel", Topic: "middleeast", Region: "mena", Tier: 2},
		{Handle: "haaretzcom", AccountID: "24506246", Name: "Haaretz", Topic: "middleeast", Region: "mena", Tier: 2},
		{Handle: "Jerusalem_Post", AccountID: "19489239", Name: "Jerusalem Post", Topic: "middleeast", Region: "mena", Tier: 2},
		{Handle: "IDF", AccountID: "18576537", Name: "IDF", Topic: "conflict", Region: "mena", Tier: 1},
		{Handle: "StateDept", AccountID: "9624742", Name: "State Dept", Topic: "geopolitics", Region: "na", Tier: 1},
		{Handle: "DeptofWar", AccountID: "66369181", Name: "Department of Defense", Topic: "conflict", Region: "na", Tier: 1},
		{Handle: "CENTCOM", AccountID: "25159286", Name: "US CENTCOM", Topic: "conflict", Region: "mena", Tier: 1},
		{Handle: "DefenceHQ", AccountID: "16133530", Name: "UK MOD", Topic: "conflict", Region: "eu", Tier: 1},
		{Handle: "NATO", AccountID: "83795099", Name: "NATO", Topic: "geopolitics", Region: "eu", Tier: 1},
		{Handle: "UN", AccountID: "14159148", Name: "UN News", Topic: "geopolitics", Region: "global", Tier: 1},
		{Handle: "iaeaorg", AccountID: "19386622", Name: "IAEA", Topic: "geopolitics", Region: "global", Tier: 1},
		{Handle: "TheStudyofWar", AccountID: "71298686", Name: "ISW", Topic: "conflict", Region: "global", Tier: 2},
		{Handle: "thewarzonewire", AccountID: "723234222945767424", Name: "The War Zone", Topic: "conflict", Region: "global", Tier: 3},
		{Handle: "DefenseOne", AccountID: "1433356862", Name: "Defense One", Topic: "conflict", Region: "global", Tier: 3},
		{Handle: "BreakingDefense", AccountID: "236221098", Name: "Breaking Defense", Topic: "conflict", Region: "global", Tier: 3},
		{Handle: "JanesINTEL", AccountID: "70529694", Name: "Janes", Topic: "conflict", Region: "global", Tier: 3},
		{Handle: "sentdefender", AccountID: "1457867047334031360", Name: "OSINTdefender", Topic: "conflict", Region: "global", Tier: 3},
		{Handle: "IntelCrab", AccountID: "3331851939", Name: "Intel Crab", Topic: "osint", Region: "global", Tier: 3},
		{Handle: "Osinttechnical", AccountID: "1188329290162675713", Name: "OSINT Technical", Topic: "osint", Region: "global", Tier: 3},
		{Handle: "AuroraIntel", AccountID: "1050478262009262080", Name: "Aurora Intel", Topic: "conflict", Region: "global", Tier: 3},
		{Handle: "clashreport", AccountID: "3247652319", Name: "Clash Report", Topic: "conflict", Region: "global", Tier: 3},
		{Handle: "Deepstate_UA", AccountID: "1518640043786739713", Name: "DeepState", Topic: "conflict", Region: "eu", Tier: 3},
		{Handle: "IranIntl_En", AccountID: "1028770525160660993", Name: "Iran International EN", Topic: "geopolitics", Region: "mena", Tier: 3},
		{Handle: "IranIntl", AccountID: "728252911675944961", Name: "Iran International", Topic: "geopolitics", Region: "mena", Tier: 3},
		{Handle: "meduza_en", AccountID: "3004163369", Name: "Meduza", Topic: "geopolitics", Region: "eu", Tier: 2},
		{Handle: "MoscowTimes", AccountID: "19527964", Name: "Moscow Times", Topic: "geopolitics", Region: "eu", Tier: 2},
		{Handle: "tass_agency", AccountID: "285532415", Name: "TASS", Topic: "geopolitics", Region: "eu", Tier: 3},
		{Handle: "RT_com", AccountID: "64643056", Name: "RT", Topic: "geopolitics", Region: "eu", Tier: 3},
		{Handle: "CGTNOfficial", AccountID: "1115874631", Name: "CGTN", Topic: "geopolitics", Region: "apac", Tier: 3},
		{Handle: "XinhuaChinese", AccountID: "3319804777", Name: "Xinhua", Topic: "geopolitics", Region: "apac", Tier: 3},
		{Handle: "PressTV", AccountID: "192547775", Name: "Press TV", Topic: "middleeast", Region: "mena", Tier: 3},
		{Handle: "IrnaEnglish", AccountID: "813279088865644544", Name: "IRNA", Topic: "middleeast", Region: "mena", Tier: 3},
		{Handle: "TheIranWatcher", AccountID: "91163520", Name: "The Iran Watcher", Topic: "osint", Region: "mena", Tier: 3},
		{Handle: "TheHackersNews", AccountID: "209811713", Name: "The Hacker News", Topic: "cyber", Region: "global", Tier: 3},
		{Handle: "vxunderground", AccountID: "1158139840866791424", Name: "vx-underground", Topic: "cyber", Region: "global", Tier: 3},
		{Handle: "CISACyber", AccountID: "18066440", Name: "CISA", Topic: "cyber", Region: "na", Tier: 1},
		{Handle: "briankrebs", AccountID: "22790881", Name: "Krebs Security", Topic: "cyber", Region: "global", Tier: 3},
		{Handle: "kaspersky", AccountID: "13904152", Name: "Kaspersky", Topic: "cyber", Region: "global", Tier: 3},
		{Handle: "CrowdStrike", AccountID: "368621253", Name: "CrowdStrike", Topic: "cyber", Region: "global", Tier: 3},
		{Handle: "DarkWebInformer", AccountID: "1697387633247150081", Name: "Dark Web Informer", Topic: "cyber", Region: "global", Tier: 3},
		{Handle: "thecyberwire", AccountID: "851460667", Name: "The CyberWire", Topic: "cyber", Region: "global", Tier: 3},
	}
}

// CuratedXAccountPins converts all 65 curated accounts into XAccountPin records for XListPoller.
func CuratedXAccountPins() []XAccountPin {
	raw := CuratedXAccounts()
	out := make([]XAccountPin, 0, len(raw))
	for _, a := range raw {
		out = append(out, XAccountPin{
			AccountID: a.AccountID,
			Handle:    a.Handle,
			Tier:      a.Tier,
		})
	}
	return out
}
