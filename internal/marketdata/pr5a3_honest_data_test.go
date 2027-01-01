package marketdata

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type pr5a3RTFunc func(*http.Request) (*http.Response, error)

func (f pr5a3RTFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func pr5a3JSONResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestPR5A3HonestCalendarHeatmapDeFiLlamaScreenerAndSeasonality(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	// 1. Calendar fails open on upstream error (never generates fake daily 18:00 UTC CPI blackout).
	failSvc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return now },
		HTTPTransport: pr5a3RTFunc(func(r *http.Request) (*http.Response, error) {
			return pr5a3JSONResp(http.StatusBadGateway, `{"error":"down"}`), nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer failSvc.Close()

	calFail, err := failSvc.GetEconomicCalendar(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(calFail.Events) != 0 || calFail.Fixture || calFail.Source != "calendar-unavailable" {
		t.Fatalf("expected empty calendar-unavailable on error, got %+v", calFail)
	}
	if blocked, _ := failSvc.ActiveMacroBlackout(t.Context(), 30); blocked {
		t.Fatal("failed upstream calendar must never trigger fake macro blackout")
	}

	// 2. Real ForexFactory public JSON + streaming >2 MiB DeFiLlama /protocols + Screener kPEPE/no stale equities + live L2 heatmap.
	evTime := now.Add(15 * time.Minute).Format(time.RFC3339)
	type protoEntry struct {
		Name     string   `json:"name"`
		Symbol   string   `json:"symbol"`
		Category string   `json:"category"`
		Chain    string   `json:"chain"`
		TVL      float64  `json:"tvl"`
		Change1d *float64 `json:"change_1d"`
		Change7d *float64 `json:"change_7d"`
	}
	// Build a >2.5 MiB /protocols response (> maxUpstreamBodyBytes 2 MiB) to prove streaming succeeds!
	c1 := 2.5
	hugeProtos := make([]protoEntry, 0, 15000)
	for i := 0; i < 15000; i++ {
		tvl := 1_000_000.0
		name := "Long Tail Protocol Number Pad Text For Size Expansion"
		if i == 5000 {
			tvl = 30_000_000_000.0
			name = "Aave Streaming Top"
		}
		hugeProtos = append(hugeProtos, protoEntry{
			Name:     name,
			Symbol:   "AAVE",
			Category: "Lending",
			Chain:    "Ethereum",
			TVL:      tvl,
			Change1d: &c1,
		})
	}
	hugeProtosBytes, _ := json.Marshal(hugeProtos)
	if len(hugeProtosBytes) <= 2<<20 {
		t.Fatalf("expected >2 MiB protocols payload for streaming test, got %d", len(hugeProtosBytes))
	}

	liveSvc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return now },
		HTTPTransport: pr5a3RTFunc(func(r *http.Request) (*http.Response, error) {
			u := r.URL.String()
			switch {
			case strings.Contains(u, "nfs.faireconomy.media"):
				payload, _ := json.Marshal([]map[string]any{
					{"title": "Core CPI m/m", "country": "USD", "date": evTime, "impact": "High", "forecast": "0.3%", "previous": "0.2%"},
					{"title": "Low Bond Auction", "country": "USD", "date": evTime, "impact": "Low"},
				})
				return pr5a3JSONResp(http.StatusOK, string(payload)), nil
			case strings.Contains(u, "api.llama.fi/v2/chains"):
				return pr5a3JSONResp(http.StatusOK, `[{"name":"Solana","tokenSymbol":"SOL","tvl":12000000000}]`), nil
			case strings.Contains(u, "api.llama.fi/protocols"):
				return pr5a3JSONResp(http.StatusOK, string(hugeProtosBytes)), nil
			case strings.Contains(u, "stablecoins.llama.fi"):
				return pr5a3JSONResp(http.StatusOK, `{"peggedAssets":[{"name":"USDC","symbol":"USDC","pegType":"peggedUSD","circulating":{"peggedUSD":50000000000},"circulatingPrevWeek":{"peggedUSD":49000000000}}]}`), nil
			case strings.Contains(u, "api.hyperliquid.xyz/info"):
				raw, _ := io.ReadAll(r.Body)
				body := string(raw)
				switch {
				case strings.Contains(body, `"perpDexs"`):
					return pr5a3JSONResp(http.StatusOK, `[null]`), nil
				case strings.Contains(body, `"metaAndAssetCtxs"`):
					return pr5a3JSONResp(http.StatusOK, `[
						{"universe":[{"name":"BTC","szDecimals":5,"maxLeverage":40},{"name":"kPEPE","szDecimals":0,"maxLeverage":10}]},
						[{"markPx":"95000","prevDayPx":"90000","dayNtlVlm":"1000000000","openInterest":"10000","funding":"0.0001"},
						 {"markPx":"0.018","prevDayPx":"0.017","dayNtlVlm":"200000000","openInterest":"5000000","funding":"0.0001"}]
					]`), nil
				case strings.Contains(body, `"spotMetaAndAssetCtxs"`):
					return pr5a3JSONResp(http.StatusOK, `[{"tokens":[],"universe":[]},[]]`), nil
				case strings.Contains(body, `"l2Book"`):
					return pr5a3JSONResp(http.StatusOK, `{"coin":"BTC","time":1796817600000,"levels":[[{"px":"94990","sz":"2.5"}],[{"px":"95010","sz":"1.8"}]]}`), nil
				case strings.Contains(body, `"candleSnapshot"`):
					// Return 4 distinct days inside Dec 2026 compounding +10% total (90000 -> 99000).
					var bars []map[string]any
					prices := [][2]string{{"90000", "92000"}, {"92000", "94000"}, {"94000", "97000"}, {"97000", "99000"}}
					for i, p := range prices {
						ts := time.Date(2026, 12, 1+i, 0, 0, 0, 0, time.UTC).UnixMilli()
						bars = append(bars, map[string]any{"t": ts, "o": p[0], "h": p[1], "l": p[0], "c": p[1], "v": "100"})
					}
					b, _ := json.Marshal(bars)
					return pr5a3JSONResp(http.StatusOK, string(b)), nil
				}
			}
			return pr5a3JSONResp(http.StatusNotFound, `{}`), nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer liveSvc.Close()

	// Verify real ForexFactory parsing (full high/med/low calendar) & high-impact blackout trigger within 30m window.
	calLive, err := liveSvc.GetEconomicCalendar(t.Context(), 5)
	if err != nil || calLive.Fixture || calLive.Source != "forexfactory-public" || len(calLive.Events) != 2 || calLive.Events[0].ShortLabel != "CPI" || calLive.Events[1].Category != "Bonds" {
		t.Fatalf("expected 2 live ForexFactory events (CPI + Low Bond Auction), got %+v err=%v", calLive, err)
	}
	if blocked, ev := liveSvc.ActiveMacroBlackout(t.Context(), 30); !blocked || ev.ShortLabel != "CPI" {
		t.Fatalf("expected active blackout from live CPI event, got blocked=%v ev=%+v", blocked, ev)
	}

	// Verify >2 MiB streaming DeFiLlama /protocols succeeds with real top protocol!
	llama, err := liveSvc.GetDeFiLlamaIntel(t.Context())
	if err != nil || llama.Fixture || len(llama.Protocols) == 0 || llama.Protocols[0].Name != "Aave Streaming Top" {
		t.Fatalf("expected streamed >2MiB DeFiLlama protocol 'Aave Streaming Top', got %+v err=%v", llama, err)
	}

	// Verify live OrderbookHeatmap returns single L2 snapshot (NOT fabricated multi-bar sine/cosine walls).
	hm, err := liveSvc.GetOrderbookHeatmap(t.Context(), VenueHyperliquid, "BTC", 0, 0, 40)
	if err != nil || hm.Fixture || hm.Source != "live-l2-snapshot" || len(hm.Slices) != 1 {
		t.Fatalf("expected single live-l2-snapshot without synthetic walls, got source=%q fixture=%t slices=%d err=%v", hm.Source, hm.Fixture, len(hm.Slices), err)
	}

	// Verify live Screener matches kPEPE -> PEPE and omits hardcoded fallback equities (SPY/AAPL) when absent from live HL instruments.
	scr, err := liveSvc.GetScreenerHeatmap(t.Context())
	if err != nil || scr.Fixture {
		t.Fatalf("expected live non-fixture screener, got fixture=%t err=%v", scr.Fixture, err)
	}
	var sawPEPE, sawFakeSPY bool
	for _, a := range scr.Assets {
		if a.Symbol == "PEPE" && a.ChartSymbol == "kPEPE" {
			sawPEPE = true
		}
		if a.Symbol == "SPY" {
			sawFakeSPY = true
		}
	}
	if !sawPEPE || sawFakeSPY {
		t.Fatalf("expected kPEPE->PEPE match and zero hardcoded SPY fallback, assets=%+v", scr.Assets)
	}

	// Verify Seasonality computes compounded Dec return (90000 -> 99000 = +10.0%) across 1 distinct month sample, NOT daily bar avg.
	seas, err := liveSvc.GetSeasonality(t.Context(), VenueHyperliquid, "BTC")
	if err != nil {
		t.Fatal(err)
	}
	dec := seas.Monthly[11]
	if dec.Samples != 1 || dec.AvgRetPct < 9.99 || dec.AvgRetPct > 10.01 {
		t.Fatalf("expected Dec compounded +10.0%% (1 calendar-month sample), got %+v", dec)
	}
}
