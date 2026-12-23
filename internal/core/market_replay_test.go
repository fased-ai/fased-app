package core

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestReplayNetworkIdentity(t *testing.T) {
	for _, pair := range [][2]string{{marketdata.VenueLighter, marketdata.VenueLighterTestnet}, {marketdata.VenueHyperliquid, marketdata.VenueHyperliquidTestnet}} {
		for _, v := range []string{pair[0], pair[1]} {
			base, venue := marketdata.RecorderVenue(v, "testnet")
			if base != pair[0] || venue != pair[1] {
				t.Errorf("%s: got %s %s", v, base, venue)
			}
		}
	}
}

func TestReplayPaperHTTPWithoutSigner(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	s.custodyMu.Lock()
	s.custodyUnavailableReason = "no signer in simulator"
	s.custodyMu.Unlock()
	response := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{"accountId":"paper","executionMode":"paper","venue":"hyperliquid","symbol":"BTC","side":"buy","strategy":"market","quantity":0.001}`, "application/json")
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("paper HTTP status %d", response.StatusCode)
	}
	svc, e := s.tradeService()
	if e != nil {
		t.Fatal(e)
	}
	snap, e := svc.GetSnapshot(t.Context())
	if e != nil || len(snap.PaperPositions) != 1 {
		t.Fatalf("paper fill absent: %v", e)
	}
	if s.custodySvc != nil || s.custodyClient != nil {
		t.Error("paper opened signer")
	}
	if _, e = os.Stat(filepath.Join(s.dir, "signer-vault", "custody.sqlite")); !os.IsNotExist(e) {
		t.Fatal("unexpected signer files")
	}
}

func TestReplayDepthPaperHTTP(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	response := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{"accountId":"paper","executionMode":"paper","paperModel":"depth","venue":"hyperliquid","symbol":"BTC","side":"buy","strategy":"market","quantity":0.001}`, "application/json")
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("depth Paper status %d", response.StatusCode)
	}
	svc, e := s.tradeService()
	if e != nil {
		t.Fatal(e)
	}
	view, e := svc.GetSnapshot(t.Context())
	if e != nil || len(view.PaperPositions) != 1 || s.custodySvc != nil || s.custodyClient != nil {
		t.Fatal("no isolated Paper fill")
	}
}

func TestMarketDisabledStreamAndTool(t *testing.T) {
	s := fixtureStore(t)
	s.enforceDataPlugins = true
	ts, token, _ := startV2HTTPTestServer(t, s)
	for _, q := range []string{"subs=hyperliquid:BTC:1h", "venue=hyperliquid&symbol=BTC"} {
		r := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/stream?noSnapshot=1&"+q, "", token, "", "", "application/json")
		r.Body.Close()
		if r.StatusCode != http.StatusPreconditionFailed {
			t.Errorf("disabled %s got %d", q, r.StatusCode)
		}
	}
	for _, path := range []string{"points?dataset=candles&symbol=BTC", "liquidations?venue=lighter&network=testnet"} {
		r := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/"+path, "", token, "", "", "application/json")
		r.Body.Close()
		if r.StatusCode != http.StatusPreconditionFailed {
			t.Errorf("disabled %s got %d", path, r.StatusCode)
		}
	}
	if _, err := toolGetMarketPoints(t.Context(), s, "", []byte(`{"dataset":"candles","symbol":"BTC"}`)); err == nil {
		t.Error("implicit disabled venue returned to tool")
	}
	if _, err := toolGetMarketCandles(t.Context(), s, "", []byte(`{"venue":"hyperliquid","symbol":"BTC","interval":"1h"}`)); err == nil {
		t.Error("disabled candles returned to tool")
	}
}
func TestMarketHistoryInvalidTransform(t *testing.T) {
	s := fixtureStore(t)
	ts, token, _ := startV2HTTPTestServer(t, s)
	r := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/candles?venue=hyperliquid&symbol=BTC&interval=1h&brickSize=NaN", "", token, "", "", "application/json")
	defer r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("nonfinite transform got %d", r.StatusCode)
	}
}

func TestMarketControllerCutoff(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, _ := startV2HTTPTestServer(t, s)
	check := func(path string, want int) {
		t.Helper()
		resp := stage4Req(ts.Config.Handler, http.MethodGet, ts.URL, "/api/v1/market/"+path, "", token, "", "")
		if resp.Code != want {
			t.Errorf("%s got %d, want %d", path, resp.Code, want)
		}
	}
	const query = "?venue=hyperliquid&symbol=BTC&interval=1m&limit=5&"
	for _, path := range []string{"candles", "points", "heatmap", "footprint", "liquidations"} {
		for _, bad := range []string{"to=", "to=0", "to=1700000000&to=1800000000"} {
			check(path+query+bad, 400)
		}
	}
	for _, path := range []string{"trades", "orderbook", "composite", "tpo", "mids", "instruments", "intel/seasonality", "cohorts"} {
		check(path+query+"to=1700000000", 400)
	}
	for _, path := range []string{"points", "heatmap", "candles", "trades", "mids", "orderbook", "footprint"} {
		check(path+query+"venue=lighter", 400)
		check(path+query+"network=testnet&network=mainnet", 400)
	}
	check("footprint"+query+"stepSize=NaN", 400)
	check("candles"+query+"from=1700000000&from=1700000001", 400)
	check("candles"+query+"to=1700000000", 200)
	check("heatmap"+query+"to=1700000000", 200)
	check("points"+query+"to=1700000000", 200)
}
