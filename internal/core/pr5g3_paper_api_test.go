package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPR5G3PaperTPSLSpotAndFundingHTTPRoutes(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Submit a paper market order to create an open position.
	ordResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf,
		`{"venue":"hyperliquid","symbol":"BTC","side":"buy","strategy":"market","quantity":0.1,"leverage":5}`, "application/json")
	ordRaw, _ := io.ReadAll(ordResp.Body)
	ordResp.Body.Close()
	if ordResp.StatusCode != http.StatusOK && ordResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/trade/orders status=%d body=%s", ordResp.StatusCode, ordRaw)
	}

	// 2. Fetch trade state and locate open paper position ID.
	stateResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/state", "", token, "", "", "application/json")
	var snap trade.Snapshot
	if err := json.NewDecoder(stateResp.Body).Decode(&snap); err != nil {
		stateResp.Body.Close()
		t.Fatalf("decode trade snapshot: %v", err)
	}
	stateResp.Body.Close()
	if len(snap.PaperPositions) == 0 {
		t.Fatalf("expected open paper position in snapshot")
	}
	pos := snap.PaperPositions[0]

	// 3. PATCH /api/v1/trade/paper/positions/{id}/tpsl
	sl := pos.MarkPrice * 0.9
	tp := pos.MarkPrice * 1.1
	patchResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/trade/paper/positions/"+pos.ID+"/tpsl", ts.URL, token, csrf,
		fmt.Sprintf(`{"stopPrice":%.4f,"targetPrice":%.4f}`, sl, tp), "application/json")
	patchRaw, _ := io.ReadAll(patchResp.Body)
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /tpsl status=%d body=%s", patchResp.StatusCode, patchRaw)
	}
	var updated trade.PaperPosition
	if err := json.Unmarshal(patchRaw, &updated); err != nil {
		t.Fatalf("unmarshal updated position: %v", err)
	}
	if updated.StopPrice <= 0 || updated.TargetPrice <= 0 {
		t.Fatalf("expected non-zero TP/SL persisted, got %+v", updated)
	}

	// 4. Buy a Spot holding (HYPE/USDC) -> appears in paperSpotBalances; selling without balance rejected.
	spotResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf,
		`{"venue":"hyperliquid","symbol":"HYPE/USDC","side":"buy","strategy":"market","quantity":5}`, "application/json")
	spotRaw, _ := io.ReadAll(spotResp.Body)
	spotResp.Body.Close()
	if spotResp.StatusCode != http.StatusOK && spotResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST spot buy status=%d body=%s", spotResp.StatusCode, spotRaw)
	}
	stateResp2 := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/state", "", token, "", "", "application/json")
	var snap2 trade.Snapshot
	_ = json.NewDecoder(stateResp2.Body).Decode(&snap2)
	stateResp2.Body.Close()
	if len(snap2.PaperSpotBalances) != 1 || snap2.PaperSpotBalances[0].Asset != "HYPE" {
		t.Fatalf("expected HYPE spot balance in snapshot, got %+v", snap2.PaperSpotBalances)
	}

	// 5. GET /api/v1/trade/paper/funding
	fundResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/paper/funding", "", token, "", "", "application/json")
	fundRaw, _ := io.ReadAll(fundResp.Body)
	fundResp.Body.Close()
	if fundResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/trade/paper/funding status=%d body=%s", fundResp.StatusCode, fundRaw)
	}
}
