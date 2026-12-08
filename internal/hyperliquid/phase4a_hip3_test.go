package hyperliquid

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type hip3MockRT struct{}

func (m *hip3MockRT) ControlledFixture() bool { return true }

func (m *hip3MockRT) RoundTrip(req *http.Request) (*http.Response, error) {
	bodyBytes, _ := io.ReadAll(req.Body)
	var payload map[string]any
	_ = json.Unmarshal(bodyBytes, &payload)
	reqType, _ := payload["type"].(string)
	dex, _ := payload["dex"].(string)

	respJSON := ""
	status := 200
	switch {
	case reqType == "metaAndAssetCtxs" && dex == "":
		respJSON = `[{"universe":[{"name":"BTC","szDecimals":5,"maxLeverage":40}]},[{"markPx":"96000","funding":"0.0000125","openInterest":"1000","prevDayPx":"95000","dayNtlVlm":"1000000"}]]`
	case reqType == "spotMetaAndAssetCtxs":
		respJSON = `[{"tokens":[{"name":"USDC","szDecimals":6,"index":0},{"name":"PURR","szDecimals":0,"index":1}],"universe":[{"name":"PURR/USDC","tokens":[1,0],"index":0}]},[{"markPx":"0.245","prevDayPx":"0.23","dayNtlVlm":"500000"}]]`
	case reqType == "perpDexs":
		respJSON = `[null,{"name":"xyz","fullName":"XYZ"}]`
	case reqType == "metaAndAssetCtxs" && dex == "xyz":
		respJSON = `[{"universe":[{"name":"xyz:XYZ100","szDecimals":4,"maxLeverage":30}]},[{"markPx":"26659","funding":"0.00000625","openInterest":"12853","prevDayPx":"26464","dayNtlVlm":"372294254"}]]`
	default:
		status = 404
		respJSON = "not found"
	}
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewBufferString(respJSON)),
	}, nil
}

func TestFetchAllMarketsIncludesHip3BuilderDexs(t *testing.T) {
	t.Parallel()
	cli, err := NewControlledClient("testnet", &hip3MockRT{})
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	snap, err := cli.FetchAllMarkets(t.Context())
	if err != nil {
		t.Fatalf("FetchAllMarkets: %v", err)
	}
	var foundHip3 bool
	for _, m := range snap.Markets {
		if m.Symbol == "xyz:XYZ100" {
			foundHip3 = true
			if m.AssetIndex != 110000 || !m.IsHip3 || m.Dex != "xyz" || m.MaxLeverage != 30 {
				t.Fatalf("unexpected HIP-3 MarketMeta: %+v", m)
			}
		}
	}
	if !foundHip3 {
		t.Fatalf("expected xyz:XYZ100 in FetchAllMarkets, got %+v", snap.Markets)
	}
	if _, err := cli.FetchHip3Markets(t.Context()); err != nil {
		t.Fatalf("FetchHip3Markets: %v", err)
	}
	_ = strings.TrimSpace("")
}
