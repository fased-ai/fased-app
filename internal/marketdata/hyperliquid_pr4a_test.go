package marketdata

import (
	"testing"
)

func TestHyperliquidPR4AParsingAndCatalog(t *testing.T) {
	t.Parallel()
	nowSec := int64(1796768000)

	t.Run("core perps compute 8h funding rate and strict category", func(t *testing.T) {
		raw := `[{"universe":[{"name":"BTC","szDecimals":5,"maxLeverage":40},{"name":"ETH","szDecimals":4,"maxLeverage":25}]},[{"funding":"0.0000125","openInterest":"22770","prevDayPx":"95000","dayNtlVlm":"2878118636","oraclePx":"96000","markPx":"96290"},{"funding":"0.00001","openInterest":"1000","prevDayPx":"3300","dayNtlVlm":"710000000","oraclePx":"3400","markPx":"3420"}]]`
		items, err := parseHyperliquidMetaAndAssetCtxsForVenue(VenueHyperliquid, []byte(raw), nowSec)
		if err != nil {
			t.Fatalf("parseHyperliquidMetaAndAssetCtxs: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("expected 2 items, got %d", len(items))
		}
		btc := items[0]
		if btc.Category != "crypto" || !btc.Strict || btc.AssetIndex != 0 {
			t.Fatalf("unexpected BTC metadata: %+v", btc)
		}
		want8h := 0.0000125 * 8
		if btc.Funding8hRate < want8h-1e-12 || btc.Funding8hRate > want8h+1e-12 {
			t.Fatalf("expected Funding8hRate=%v, got %v", want8h, btc.Funding8hRate)
		}
	})

	t.Run("perpDexs and HIP-3 asset indexing and TradFi classification", func(t *testing.T) {
		dexRaw := `[null,{"name":"xyz","fullName":"XYZ"},{"name":"flx","fullName":"Felix"}]`
		dexs, err := parseHyperliquidPerpDexs([]byte(dexRaw))
		if err != nil {
			t.Fatalf("parseHyperliquidPerpDexs: %v", err)
		}
		if len(dexs) != 2 || dexs[0].Name != "xyz" || dexs[0].Index != 1 || dexs[1].Name != "flx" || dexs[1].Index != 2 {
			t.Fatalf("unexpected perpDexs: %+v", dexs)
		}

		xyzRaw := `[{"universe":[{"name":"xyz:XYZ100","szDecimals":4,"maxLeverage":30},{"name":"xyz:NVDA","szDecimals":3,"maxLeverage":10}]},[{"funding":"0.00000625","openInterest":"12853","prevDayPx":"26464","dayNtlVlm":"372294254","oraclePx":"26655","markPx":"26659"},{"funding":"0.000040375","openInterest":"3000600","prevDayPx":"130.5","dayNtlVlm":"278769129","oraclePx":"130.7","markPx":"130.75"}]]`
		items, err := parseHyperliquidHip3MetaAndAssetCtxsForVenue(VenueHyperliquid, "xyz", 1, []byte(xyzRaw), nowSec)
		if err != nil {
			t.Fatalf("parseHyperliquidHip3MetaAndAssetCtxs: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("expected 2 xyz items, got %d", len(items))
		}
		if items[0].AssetIndex != 110000 || items[0].Dex != "xyz" || items[0].Base != "XYZ100" || items[0].CoinID != "xyz:XYZ100" || !items[0].IsHip3 || items[0].Category != "tradfi" || !items[0].Strict {
			t.Fatalf("unexpected HIP-3 xyz:XYZ100: %+v", items[0])
		}
		if items[1].AssetIndex != 110001 || items[1].Category != "tradfi" {
			t.Fatalf("unexpected HIP-3 xyz:NVDA: %+v", items[1])
		}
	})

	t.Run("symbol normalization preserves HIP-3 and -USDC", func(t *testing.T) {
		fixture := fixtureHyperliquidCatalog(nowSec)
		if got, ok := matchHyperliquidInstrumentCoin(fixture, "BTC-USDC"); !ok || got != "BTC" {
			t.Fatalf("BTC-USDC -> %q (%v)", got, ok)
		}
		if got, ok := matchHyperliquidInstrumentCoin(fixture, "xyz:XYZ100-USDC"); !ok || got != "xyz:XYZ100" {
			t.Fatalf("xyz:XYZ100-USDC -> %q (%v)", got, ok)
		}
		if got := venueQuerySymbol(VenueHyperliquid, "xyz:XYZ100-USDC"); got != "xyz:XYZ100" {
			t.Fatalf("venueQuerySymbol(xyz:XYZ100-USDC) = %q", got)
		}
		if got := venueQuerySymbol(VenueHyperliquid, "BTC-USDC"); got != "BTC" {
			t.Fatalf("venueQuerySymbol(BTC-USDC) = %q", got)
		}
	})

	t.Run("selectTrackedHyperliquidPerpDexs caps Testnet 295-dex fan-out while preserving L1 Index", func(t *testing.T) {
		all := make([]hlPerpDexEntry, 0, 295)
		for i := 1; i <= 295; i++ {
			name := "junk" + string(rune('a'+(i%26))) + string(rune('0'+(i%10)))
			if i == 173 {
				name = "xyz"
			}
			all = append(all, hlPerpDexEntry{Name: name, Index: i})
		}
		tn := selectTrackedHyperliquidPerpDexs(all, true)
		if len(tn) != 1 || tn[0].Name != "xyz" || tn[0].Index != 173 {
			t.Fatalf("expected Testnet tracked dexes to be [xyz@173], got %+v", tn)
		}
		mn := selectTrackedHyperliquidPerpDexs(all, false)
		if len(mn) != maxTrackedHyperliquidPerpDexs || mn[0].Name != "xyz" || mn[0].Index != 173 {
			t.Fatalf("expected Mainnet tracked dexes capped at %d with xyz@173 first, got len=%d first=%+v", maxTrackedHyperliquidPerpDexs, len(mn), mn[0])
		}
	})
}
