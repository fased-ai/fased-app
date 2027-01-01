package core

import (
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
)

func TestPrivateRiskGapFrame(t *testing.T) {
	for _, gap := range []bool{false, true} {
		for _, frame := range []streamOutboundFrame{
			userStreamFrame(hyperliquid.UserStreamEvent{Channel: "riskSync", Gap: gap, Data: json.RawMessage(`"pending"`)}),
			userStreamFrame(lighter.UserWSEvent{Channel: "riskSync", Gap: gap, Data: "pending"}),
		} {
			b, err := json.Marshal(frame)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				Event   string
				Gap     bool
				Payload struct {
					Data string
					Gap  bool
				}
			}
			if json.Unmarshal(b, &wire) != nil || wire.Event != "riskSync" || wire.Gap != gap || wire.Payload.Data != "pending" || wire.Payload.Gap {
				t.Fatalf("wrong gap scope %s", b)
			}
		}
	}
}

func TestPrivateLighterBalanceFrame(t *testing.T) {
	for _, tc := range []struct {
		fields string
		want   map[string]float64
	}{
		{`"collateral":"0.0","available_balance":0`, map[string]float64{"collateral": 0, "available": 0}},
		{`"collateral":12.5`, map[string]float64{"collateral": 12.5}},
		{`"available_balance":" 0 "`, map[string]float64{"available": 0}},
		{`"collateral":null,"available_balance":false`, nil},
		{`"collateral":"NaN","available_balance":"bad"`, nil},
		{`"collateral":"","available_balance":"Inf"`, nil},
	} {
		ev, ok := lighter.ParseUserWSFrame([]byte(`{"type":"update/account_all","channel":"account_all/7",`+tc.fields+`}`), lighter.MarketSnapshot{})
		if !ok {
			t.Fatal(tc.fields)
		}
		b, err := json.Marshal(userStreamFrame(ev))
		var frame struct{ Payload map[string]any }
		if err != nil || json.Unmarshal(b, &frame) != nil || frame.Payload["kind"] != "account" {
			t.Fatalf("frame %s %v", b, err)
		}
		for _, key := range []string{"collateral", "available"} {
			got, seen := frame.Payload[key]
			want, present := tc.want[key]
			if seen != present || present && got != want {
				t.Errorf("%s: %s in %s", tc.fields, key, b)
			}
		}
	}
}
