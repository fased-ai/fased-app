package hyperliquid

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type phase1cMockRT struct {
	mu       sync.Mutex
	actions  []map[string]any
	perpsRaw string
	spotRaw  string
}

func (m *phase1cMockRT) ControlledFixture() bool { return true }

func (m *phase1cMockRT) RoundTrip(r *http.Request) (*http.Response, error) {
	bodyBytes, _ := io.ReadAll(r.Body)
	raw := string(bodyBytes)
	switch r.URL.Path {
	case "/info":
		var q map[string]any
		_ = json.Unmarshal(bodyBytes, &q)
		typ, _ := q["type"].(string)
		switch typ {
		case "spotMetaAndAssetCtxs":
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(m.spotRaw)),
			}, nil
		default:
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(m.perpsRaw)),
			}, nil
		}
	case "/exchange":
		var payload map[string]any
		_ = json.Unmarshal([]byte(raw), &payload)
		m.mu.Lock()
		m.actions = append(m.actions, payload)
		m.mu.Unlock()
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"status":"ok","response":{"type":"order","data":{"statuses":[{"resting":{"oid":9191}}]}}}`)),
		}, nil
	default:
		return &http.Response{
			StatusCode: 404,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("not found")),
		}, nil
	}
}

func TestHyperliquidPhase1CSpotPrecisionTriggerAndModify(t *testing.T) {
	t.Parallel()
	const perpsJSON = `[
		{"universe":[{"name":"BTC","szDecimals":5,"maxLeverage":40},{"name":"ETH","szDecimals":4,"maxLeverage":25,"onlyIsolated":true}]},
		[{"markPx":"96000"},{"markPx":"3400"}]
	]`
	const spotJSON = `[
		{
			"tokens":[{"name":"USDC","szDecimals":6,"weiDecimals":6,"index":0},{"name":"PURR","szDecimals":0,"weiDecimals":5,"index":1},{"name":"HYPE","szDecimals":2,"weiDecimals":8,"index":2}],
			"universe":[{"name":"PURR/USDC","tokens":[1,0],"index":0},{"name":"@107","tokens":[2,0],"index":107}]
		},
		[{"coin":"PURR/USDC","markPx":"0.245"},{"coin":"@107","markPx":"26.4"}]
	]`

	rt := &phase1cMockRT{perpsRaw: perpsJSON, spotRaw: spotJSON}
	cli, err := NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	snap, err := cli.FetchAllMarkets(t.Context())
	if err != nil {
		t.Fatalf("FetchAllMarkets: %v", err)
	}
	if len(snap.Markets) != 4 {
		t.Fatalf("expected 4 merged perp+spot markets, got %d: %+v", len(snap.Markets), snap.Markets)
	}

	now := time.Now().Unix()
	policy := venuecrypto.HyperliquidPolicy{
		Version:                   1,
		Network:                   "testnet",
		AllowedAssets:             []string{"BTC", "HYPE/USDC"},
		MaxLeverage:               10,
		MaxNotionalMicroUSD:       5_000_000_000,
		MaxOrderPriceBpsDeviation: 500,
		ExpiresAt:                 now + 300,
	}

	// Spot price precision allows <= 8 - szDecimals (2) = 6 decimals & <= 5 sig figs.
	spotPreview, spotIntent, err := PreviewOrderForProfile(snap, policy, OrderDraft{
		Asset:       "@107",
		IsBuy:       true,
		LimitPrice:  "26.123",
		Size:        "1.5",
		Leverage:    1,
		TimeInForce: "Gtc",
	}, 10, 11, now, false, 0)
	if err != nil {
		t.Fatalf("spot PreviewOrderForProfile failed: %v", err)
	}
	if spotIntent.AssetIndex != 10107 || spotIntent.Asset != "HYPE/USDC" || spotPreview.Intent.Asset != "HYPE/USDC" {
		t.Fatalf("expected canonical HYPE/USDC at 10107, got sym=%q idx=%d", spotPreview.Intent.Asset, spotIntent.AssetIndex)
	}

	// More than 5 sig figs or excessive decimals must fail precision check.
	if _, _, err := PreviewOrderForProfile(snap, policy, OrderDraft{
		Asset:      "HYPE/USDC",
		IsBuy:      true,
		LimitPrice: "26.1234", // 6 sig figs -> reject
		Size:       "1",
		Leverage:   1,
	}, 10, 11, now, false, 0); err == nil {
		t.Fatal("expected >5 sig figs price to be rejected")
	}
	if _, _, err := PreviewOrderForProfile(snap, policy, OrderDraft{
		Asset:      "HYPE/USDC",
		IsBuy:      true,
		LimitPrice: "0.0012345", // 7 decimals > 8 - 2 = 6 -> reject
		Size:       "1",
		Leverage:   1,
	}, 10, 11, now, false, 0); err == nil {
		t.Fatal("expected spot price > (8-szDecimals) decimals to be rejected")
	}

	// SkipBuilderFee=true keeps intent clean for modify actions even if FeeTier defaults would enable builder.
	modPreview, modOrderIntent, err := PreviewOrderForProfile(snap, policy, OrderDraft{
		Asset:          "BTC",
		IsBuy:          true,
		LimitPrice:     "95500",
		Size:           "0.01",
		Leverage:       3,
		TimeInForce:    "Gtc",
		SkipBuilderFee: true,
		FeeTier:        "free",
	}, 11, 12, now, false, 0)
	if err != nil || modOrderIntent.BuilderAddress != "" || modOrderIntent.BuilderFeeTenthsBps != 0 {
		t.Fatalf("expected SkipBuilderFee preview without builder fields, got intent=%+v err=%v", modOrderIntent, err)
	}
	_ = modPreview

	// BuildUpdateLeverageWirePayload rejects spot asset indices (>= 10000).
	if _, err := BuildUpdateLeverageWirePayload(venuecrypto.HyperliquidUpdateLeverageIntent{
		Network: "testnet", Asset: "HYPE/USDC", AssetIndex: 10107, Leverage: 1, Nonce: 13, ExpiresAt: now + 60,
	}, &venuecrypto.HyperliquidSignedAction{}, ""); err == nil {
		t.Fatal("expected BuildUpdateLeverageWirePayload to reject spot asset index")
	}

	// Native L1 modify wire payload has action.type="modify", oid, order and NO top-level builder.
	v := newTestHLSigner(t)
	modIntent := venuecrypto.HyperliquidModifyIntent{OrderID: 4242, Order: modOrderIntent}
	packedMod, err := venuecrypto.EncodeHyperliquidModifyAction(modIntent)
	if err != nil {
		t.Fatalf("EncodeHyperliquidModifyAction: %v", err)
	}
	signedMod, err := v.signAction("testnet", packedMod, modIntent.Order.Nonce, policy.VaultAddress, 955_000_000)
	if err != nil {
		t.Fatalf("signAction(modify): %v", err)
	}
	res, err := cli.SubmitSignedModify(t.Context(), modIntent, signedMod, "")
	if err != nil || res.State != "resting" || res.OrderID != 9191 {
		t.Fatalf("SubmitSignedModify unexpected: res=%+v err=%v", res, err)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.actions) != 1 {
		t.Fatalf("expected 1 exchange post, got %d", len(rt.actions))
	}
	act, _ := rt.actions[0]["action"].(map[string]any)
	if act["type"] != "modify" || act["oid"] != float64(4242) {
		t.Fatalf("unexpected modify action wire shape: %+v", act)
	}
	if _, hasBuilder := act["builder"]; hasBuilder {
		t.Fatalf("modify action must not contain builder field: %+v", act)
	}
}
