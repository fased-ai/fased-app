package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type pr5g2HLTransport struct {
	mu          sync.Mutex
	submissions []map[string]any
}

func (rt *pr5g2HLTransport) ControlledFixture() bool { return true }

func (rt *pr5g2HLTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	bodyBytes, _ := io.ReadAll(req.Body)
	var payload map[string]any
	_ = json.Unmarshal(bodyBytes, &payload)

	var respBody string
	switch req.URL.Path {
	case "/info":
		reqType, _ := payload["type"].(string)
		switch reqType {
		case "clearinghouseState":
			dex, _ := payload["dex"].(string)
			if dex == "xyz" {
				respBody = `{"marginSummary":{"accountValue":"1250.5","totalMarginUsed":"250.0","totalNtlPos":"2500.0","totalRawUsd":"1000.5"},"crossMarginSummary":{"accountValue":"1250.5","totalMarginUsed":"250.0","totalNtlPos":"2500.0","totalRawUsd":"1000.5"},"crossMaintenanceMarginUsed":"62.5","withdrawable":"1000.5","assetPositions":[{"position":{"coin":"NVDA","szi":"10","entryPx":"130.0","positionValue":"1350.0","unrealizedPnl":"50.0","returnOnEquity":"0.25","liquidationPx":"105.0","marginUsed":"200.0","maxLeverage":10,"leverage":{"type":"isolated","value":5},"cumFunding":{"allTime":"-1.25","sinceOpen":"-0.45","sinceChange":"-0.10"}}}]}`
			} else {
				respBody = `{"marginSummary":{"accountValue":"5000.0","totalMarginUsed":"500.0","totalNtlPos":"4800.0","totalRawUsd":"4500.0"},"crossMarginSummary":{"accountValue":"5000.0","totalMarginUsed":"500.0","totalNtlPos":"4800.0","totalRawUsd":"4500.0"},"crossMaintenanceMarginUsed":"120.0","withdrawable":"4500.0","assetPositions":[{"position":{"coin":"BTC","szi":"0.05","entryPx":"95000.0","positionValue":"4800.0","unrealizedPnl":"50.0","returnOnEquity":"0.10","liquidationPx":"80000.0","marginUsed":"500.0","maxLeverage":40,"leverage":{"type":"cross","value":10},"cumFunding":{"allTime":"-4.20","sinceOpen":"-1.15","sinceChange":"-0.20"}}}]}`
			}
		case "frontendOpenOrders", "openOrders":
			respBody = `[]`
		case "spotClearinghouseState":
			respBody = `{"balances":[{"coin":"USDC","total":"850.25","hold":"0.0"}]}`
		case "userAbstraction":
			respBody = `"unifiedAccount"`
		case "perpDexs":
			respBody = `[null,{"name":"xyz"}]`
		default:
			respBody = `{}`
		}
	case "/exchange":
		rt.mu.Lock()
		rt.submissions = append(rt.submissions, payload)
		rt.mu.Unlock()
		respBody = `{"status":"ok","response":{"type":"default"}}`
	default:
		respBody = `{}`
	}
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(respBody)),
	}, nil
}

func TestPR5G2ClearinghouseFullFieldsAndParallelHip3Aggregation(t *testing.T) {
	t.Parallel()
	rt := &pr5g2HLTransport{}
	cli, err := hyperliquid.NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	st, err := cli.FetchAccountState(context.Background(), "0x2222222222222222222222222222222222222222")
	if err != nil {
		t.Fatalf("FetchAccountState: %v", err)
	}
	if len(st.Positions) != 2 {
		t.Fatalf("expected 2 positions (core BTC + HIP-3 xyz:NVDA), got %d", len(st.Positions))
	}
	if st.AccountValue != "6250.500000" {
		t.Fatalf("expected aggregated AccountValue 6250.500000 (5000+1250.5), got %q", st.AccountValue)
	}
	if st.Withdrawable != "5500.500000" {
		t.Fatalf("expected aggregated Withdrawable 5500.500000, got %q", st.Withdrawable)
	}
	if st.CrossMaintenanceMarginUsed != "182.500000" {
		t.Fatalf("expected aggregated CrossMaintenanceMarginUsed 182.500000, got %q", st.CrossMaintenanceMarginUsed)
	}
	if st.TotalNtlPos != "7300.000000" {
		t.Fatalf("expected aggregated TotalNtlPos 7300.000000, got %q", st.TotalNtlPos)
	}
	if st.Positions[0].MarginUsed != "500.0" || st.Positions[0].ReturnOnEquity != "0.10" || st.Positions[0].CumFundingSinceOpen != "-1.15" {
		t.Fatalf("expected rich core position fields, got %+v", st.Positions[0])
	}
	if st.Positions[1].Symbol != "xyz:NVDA" || st.Positions[1].MarginUsed != "200.0" || st.Positions[1].ReturnOnEquity != "0.25" {
		t.Fatalf("expected rich HIP-3 position fields, got %+v", st.Positions[1])
	}

	// Verify ParseTwapStates handles both twapStates WS envelope and webData2 raw array.
	wsRaw := json.RawMessage(`{"user":"0x2222222222222222222222222222222222222222","states":[[901,{"coin":"BTC","user":"0x2222222222222222222222222222222222222222","side":"B","sz":"0.5","executedSz":"0.1","executedNtl":"9600","minutes":30,"reduceOnly":false,"randomize":true,"timestamp":1770000000000}]]}`)
	twaps := hyperliquid.ParseTwapStates(wsRaw)
	if len(twaps) != 1 || twaps[0].TwapID != 901 || twaps[0].Coin != "BTC" || twaps[0].ExecutedSize != "0.1" {
		t.Fatalf("unexpected ParseTwapStates output: %+v", twaps)
	}
}

func TestPR5G2GenerateAgentKeyWithdraw3AndArbitrumBridge2Deposit(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = false
	ownerPass := "PR5G2-Owner-Pass!2026"

	rt := &pr5g2HLTransport{}
	tnCli, err := hyperliquid.NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatalf("NewControlledClient(testnet): %v", err)
	}
	if err := s.setStage4Runtime(t.Context(), &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileOff,
		hyperliquidClient: tnCli,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.clearStage4Runtime() })

	ts, token, csrf := startV2HTTPTestServer(t, s)
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	// Derive a deterministic external Main EVM keypair for testing EIP-712 withdraw3 signature verification.
	mainPrivHex := "2222222222222222222222222222222222222222222222222222222222222222"
	_, _, _, mainAddr, err := venuecrypto.SignHyperliquidWithdrawWithKey(mainPrivHex, "testnet", "0x2222222222222222222222222222222222222222", "10", 1770000000000)
	if err != nil {
		t.Fatalf("derive mainAddr: %v", err)
	}

	// 1. Create Hyperliquid Testnet account with generateAgentKey=true (key generated inside fased-signer).
	regTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "hyperliquid-key", "register:testnet", "")
	code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, regTok, map[string]any{
		"name":             "HL Generated Agent Testnet",
		"venue":            "hyperliquid",
		"accountType":      "hyperliquid_api",
		"network":          "testnet",
		"mainAddress":      mainAddr,
		"generateAgentKey": true,
		"policy": map[string]any{
			"approvalMode": "manual_review",
			"maxOrderUsd":  10000,
			"maxLeverage":  10,
		},
	})
	if code != 201 {
		t.Fatalf("create generated-agent venue account: %d %s", code, data)
	}
	if strings.Contains(strings.ToLower(string(data)), "privatekey") {
		t.Fatalf("agent private key must never appear in HTTP response: %s", data)
	}
	var created struct {
		Account VenueAccountPublic `json:"account"`
	}
	_ = json.Unmarshal(data, &created)
	acctID := created.Account.ID
	firstAgent := created.Account.AgentAddress
	if acctID == "" || !strings.HasPrefix(firstAgent, "0x") || !created.Account.CustodyV2Managed {
		t.Fatalf("expected vault-generated Custody V2 agent address, got %+v", created.Account)
	}

	// 2. Rotate agent key via POST /generate-agent.
	rotTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "hyperliquid-key", acctID, "")
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/generate-agent", ts.URL, token, csrf, rotTok, map[string]any{})
	if code != 200 {
		t.Fatalf("POST /generate-agent: %d %s", code, data)
	}
	var rotated struct {
		Account      VenueAccountPublic `json:"account"`
		AgentAddress string             `json:"agentAddress"`
	}
	_ = json.Unmarshal(data, &rotated)
	if rotated.Account.AgentApproved || rotated.Account.AgentName != "Fased-"+firstAgent[32:] {
		t.Errorf("rotation must preserve the original approval slot and require new approval")
	}
	if rotated.AgentAddress == "" || strings.EqualFold(rotated.AgentAddress, firstAgent) {
		t.Fatalf("expected fresh rotated agent address != %s, got %s", firstAgent, rotated.AgentAddress)
	}

	code, _ = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/usd-class-transfer", ts.URL, token, csrf, "", map[string]any{"amount": "5", "toPerp": true})
	if code != 400 {
		t.Errorf("shared collateral transfer returned %d", code)
	}

	// 3. GET /twap/states returns empty list cleanly before stream receives active TWAPs.
	code, data = doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+acctID+"/twap/states", ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(string(data), `"twaps":[]`) {
		t.Fatalf("GET /twap/states: %d %s", code, data)
	}

	// 4. POST /withdraw: reject < 2 USDC and reject custom destination without explicit unlock.
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/withdraw", ts.URL, token, csrf, "", map[string]any{
		"amount": "1.5",
	})
	if code != 400 {
		t.Fatalf("expected 400 for < 2 USDC withdraw3, got %d %s", code, data)
	}
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/withdraw", ts.URL, token, csrf, "", map[string]any{
		"amount":      "25",
		"destination": "0x3333333333333333333333333333333333333333",
	})
	if code != 400 || !strings.Contains(string(data), "locked to your Main 0x address") {
		t.Fatalf("expected 400 locking destination to main address, got %d %s", code, data)
	}

	// 5. Prepare EIP-712 withdraw3 to own MainAddress -> sign with mainPrivHex -> submit!
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/withdraw", ts.URL, token, csrf, "", map[string]any{
		"amount": "25",
	})
	if code != 200 {
		t.Fatalf("prepare withdraw3 failed: %d %s", code, data)
	}
	var prepW struct {
		Submitted   bool           `json:"submitted"`
		TimeMs      uint64         `json:"timeMs"`
		Destination string         `json:"destination"`
		TypedData   map[string]any `json:"typedData"`
	}
	_ = json.Unmarshal(data, &prepW)
	if prepW.Submitted || prepW.TimeMs == 0 || !strings.EqualFold(prepW.Destination, mainAddr) || prepW.TypedData["primaryType"] != "HyperliquidTransaction:Withdraw" {
		t.Fatalf("unexpected prepare withdraw3 response: %s", data)
	}
	rHex, sHex, vByte, _, err := venuecrypto.SignHyperliquidWithdrawWithKey(mainPrivHex, "testnet", mainAddr, "25", prepW.TimeMs)
	if err != nil {
		t.Fatalf("SignHyperliquidWithdrawWithKey: %v", err)
	}
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/withdraw", ts.URL, token, csrf, "", map[string]any{
		"amount": "25",
		"timeMs": prepW.TimeMs,
		"r":      rHex,
		"s":      sHex,
		"v":      vByte,
	})
	if code != 200 || !strings.Contains(string(data), `"submitted":true`) {
		t.Fatalf("submit signed withdraw3 failed: %d %s", code, data)
	}

	// 6. POST /deposit: reject < 5 USDC (4.99) and return pinned Arbitrum Sepolia Bridge2 calldata for >= 5 USDC.
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/deposit", ts.URL, token, csrf, "", map[string]any{
		"amount": "4.99",
	})
	if code != 400 || !strings.Contains(string(data), "at least 5 USDC") {
		t.Fatalf("expected 400 for < 5 USDC Bridge2 deposit, got %d %s", code, data)
	}
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/deposit", ts.URL, token, csrf, "", map[string]any{
		"amount": "50",
	})
	if code != 200 {
		t.Fatalf("prepare Bridge2 deposit failed: %d %s", code, data)
	}
	var depOut struct {
		ChainID        uint64 `json:"chainId"`
		UsdcContract   string `json:"usdcContract"`
		BridgeContract string `json:"bridgeContract"`
		AmountAtomic   string `json:"amountAtomic"`
		Calldata       string `json:"calldata"`
	}
	_ = json.Unmarshal(data, &depOut)
	if depOut.ChainID != 421614 || !strings.EqualFold(depOut.BridgeContract, tradeexec.HyperliquidTestnetBridge2Contract) || !strings.EqualFold(depOut.UsdcContract, tradeexec.HyperliquidTestnetArbUSDCContract) || depOut.AmountAtomic != "50000000" || !strings.HasPrefix(depOut.Calldata, "0xa9059cbb") {
		t.Fatalf("unexpected Bridge2 deposit params: %+v", depOut)
	}
	_ = time.Second
}
