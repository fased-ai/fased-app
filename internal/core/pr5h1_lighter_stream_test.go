package core

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR5H1LighterStreamTopicParsing(t *testing.T) {
	cases := []struct {
		raw      string
		wantKind string
		wantVen  string
		wantSym  string
		wantIv   string
	}{
		{"allmids:lighter", "allmids", marketdata.VenueLighter, "", ""},
		{"orderbook:lighter:XAUUSD", "orderbook", marketdata.VenueLighter, "XAUUSD", ""},
		{"trade:lighter:GBPUSD", "trade", marketdata.VenueLighter, "GBPUSD", ""},
		{"candle:lighter:BTC:3m:standard", "candle", marketdata.VenueLighter, "BTC", "3m"},
	}
	for _, tc := range cases {
		got, err := parseStreamTopic(tc.raw)
		if err != nil {
			t.Fatalf("parseStreamTopic(%q): %v", tc.raw, err)
		}
		if got.kind != tc.wantKind || got.market.Venue != tc.wantVen || got.market.Symbol != tc.wantSym || got.market.Interval != tc.wantIv {
			t.Fatalf("parseStreamTopic(%q) = %+v, want kind=%q venue=%q sym=%q iv=%q", tc.raw, got, tc.wantKind, tc.wantVen, tc.wantSym, tc.wantIv)
		}
	}
}
