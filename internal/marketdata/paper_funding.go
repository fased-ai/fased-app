package marketdata

import "strings"

// IsPaperSpot keeps Paper and backtests on the same spot exclusions.
func IsPaperSpot(venue, symbol string) bool {
	v := strings.ToLower(strings.TrimSpace(venue))
	switch v {
	case VenueSolana, VenueDEX, "yahoo", "alpaca", "sec", "fred", "onchain",
		"coinbase", "kraken", "bitstamp", "gemini", "custom":
		return true
	}
	sym := strings.TrimSpace(symbol)
	upper := strings.ToUpper(sym)
	return strings.HasPrefix(sym, "@") ||
		strings.Contains(sym, "/") ||
		strings.HasSuffix(upper, "-SPOT") ||
		strings.HasSuffix(upper, "_SPOT")
}

// HourlyPaperFunding selects the Paper model that settles at UTC hour boundaries.
func HourlyPaperFunding(venue string) bool {
	switch venue {
	case VenueHyperliquid, VenueHyperliquidTestnet, VenueLighter, VenueLighterTestnet:
		return true
	}
	return false
}
