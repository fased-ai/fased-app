package core

import (
	"io"
	"net/http"
	"testing"
)

func TestWave10SolanaDeFiPoolsUnavailable(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. GET all Solana DeFi pools -> includes WENSAT/SOL, FCODE/SOL, Meteora, Raydium, Orca, Kamino, LSTs.
	allResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/solana/defi/pools", ts.URL, token, csrf, "", "application/json")
	rawAll, _ := io.ReadAll(allResp.Body)
	allResp.Body.Close()
	if allResp.StatusCode != 404 {
		t.Fatalf("public pools %d %s", allResp.StatusCode, rawAll)
	}
}
