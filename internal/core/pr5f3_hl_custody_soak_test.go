package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type soakHLTransport struct {
	mu          sync.Mutex
	submissions []map[string]any
	nextOID     uint64
}

func (rt *soakHLTransport) ControlledFixture() bool { return true }

func (rt *soakHLTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	bodyBytes, _ := io.ReadAll(req.Body)
	var payload map[string]any
	_ = json.Unmarshal(bodyBytes, &payload)

	var respBody string
	switch req.URL.Path {
	case "/info":
		reqType, _ := payload["type"].(string)
		switch reqType {
		case "allMids":
			dex, _ := payload["dex"].(string)
			if dex == "xyz" {
				respBody = `{"xyz:XYZ100":"26659","xyz:NVDA":"130.75"}`
			} else {
				respBody = `{"BTC":"96420","ETH":"3420.5","SOL":"214.8","PURR/USDC":"0.245","@0":"0.245"}`
			}
		case "metaAndAssetCtxs":
			dex, _ := payload["dex"].(string)
			if dex == "xyz" {
				respBody = `[{"universe":[
					{"name":"xyz:XYZ100","szDecimals":4,"maxLeverage":30,"onlyIsolated":true},
					{"name":"xyz:NVDA","szDecimals":3,"maxLeverage":10,"onlyIsolated":true}
				]},[
					{"markPx":"26659","oraclePx":"26655","funding":"0.00001","openInterest":"10000","dayNtlVlm":"200000000"},
					{"markPx":"130.75","oraclePx":"130.70","funding":"0.00002","openInterest":"50000","dayNtlVlm":"150000000"}
				]]`
			} else {
				respBody = `[{"universe":[
					{"name":"BTC","szDecimals":5,"maxLeverage":40,"onlyIsolated":false},
					{"name":"ETH","szDecimals":4,"maxLeverage":25,"onlyIsolated":false},
					{"name":"SOL","szDecimals":2,"maxLeverage":20,"onlyIsolated":false}
				]},[
					{"markPx":"96420","oraclePx":"96415","funding":"0.00001","openInterest":"50000","dayNtlVlm":"1200000000"},
					{"markPx":"3420.5","oraclePx":"3420.0","funding":"0.00001","openInterest":"120000","dayNtlVlm":"600000000"},
					{"markPx":"214.8","oraclePx":"214.7","funding":"0.00001","openInterest":"400000","dayNtlVlm":"250000000"}
				]]`
			}
		case "spotMetaAndAssetCtxs":
			respBody = `[{"tokens":[{"name":"USDC","index":0,"szDecimals":8,"weiDecimals":8},{"name":"PURR","index":1,"szDecimals":0,"weiDecimals":5}],"universe":[{"name":"PURR/USDC","tokens":[1,0],"index":0}]},[{"markPx":"0.245","dayNtlVlm":"5000000"}]]`
		case "perpDexs":
			respBody = `[null,{"name":"xyz"}]`
		case "clearinghouseState":
			respBody = `{"marginSummary":{"accountValue":"5000.0","totalMarginUsed":"500.0","totalNtlPos":"964.2"},"withdrawable":"4500.0","assetPositions":[{"position":{"coin":"BTC","szi":"0.01","entryPx":"96400","positionValue":"964.2","unrealizedPnl":"0.2","leverage":{"type":"cross","value":5}}}]}`
		case "openOrders", "frontendOpenOrders":
			respBody = `[]`
		case "spotClearinghouseState":
			respBody = `{"balances":[{"coin":"USDC","total":"5000.0","hold":"0.0"}]}`
		case "maxBuilderFee":
			respBody = `30`
		case "candleSnapshot":
			reqObj, _ := payload["req"].(map[string]any)
			coin, _ := reqObj["coin"].(string)
			px := "130.75"
			switch strings.ToUpper(strings.TrimSpace(coin)) {
			case "BTC":
				px = "96420"
			case "ETH":
				px = "3420.5"
			case "SOL":
				px = "214.8"
			case "XYZ:XYZ100":
				px = "26659"
			}
			end, _ := reqObj["endTime"].(float64)
			iv, _ := reqObj["interval"].(string)
			step, err := marketdata.IntervalSeconds(iv)
			if err != nil {
				return nil, err
			}
			respBody = `[{"t":` + strconv.FormatInt(int64(end)-step*1000, 10) + `,"T":` + strconv.FormatInt(int64(end)-1, 10) + `,"o":"` + px + `","h":"` + px + `","l":"` + px + `","c":"` + px + `","v":"1000","n":10}]`
		default:
			respBody = `{}`
		}
	case "/exchange":
		act, _ := payload["action"].(map[string]any)
		actType, _ := act["type"].(string)
		orders, _ := act["orders"].([]any)
		if actType == "modify" {
			orders = []any{act["order"]}
		} else if actType == "batchModify" {
			orders, _ = act["modifies"].([]any)
		}
		// A multi-leg response consumes a contiguous range, not just its first ID.
		rt.mu.Lock()
		oid := rt.nextOID + 1
		rt.nextOID += uint64(max(1, len(orders)))
		rt.submissions = append(rt.submissions, payload)
		rt.mu.Unlock()
		switch actType {
		case "order", "batchModify", "modify":
			statuses := make([]map[string]any, 0, len(orders))
			for i := range orders {
				statuses = append(statuses, map[string]any{
					"resting": map[string]any{"oid": oid + uint64(i)},
				})
			}
			b, _ := json.Marshal(map[string]any{
				"status": "ok",
				"response": map[string]any{
					"type": "order",
					"data": map[string]any{"statuses": statuses},
				},
			})
			respBody = string(b)
		case "cancel":
			respBody = `{"status":"ok","response":{"type":"cancel","data":{"statuses":["success"]}}}`
		case "updateIsolatedMargin":
			respBody = `{"status":"ok","response":{"type":"default"}}`
		case "twapOrder":
			b, _ := json.Marshal(map[string]any{
				"status": "ok",
				"response": map[string]any{
					"type": "twapOrder",
					"data": map[string]any{
						"status": map[string]any{
							"running": map[string]any{"twapId": oid},
						},
					},
				},
			})
			respBody = string(b)
		case "updateLeverage":
			respBody = `{"status":"ok","response":{"type":"default"}}`
		case "approveBuilderFee":
			respBody = `{"status":"ok","response":{"type":"default"}}`
		default:
			respBody = `{"status":"ok","response":{"type":"default"}}`
		}
	default:
		respBody = `{}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(respBody)),
	}, nil
}

func (rt *soakHLTransport) recorded() []map[string]any {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make([]map[string]any, len(rt.submissions))
	copy(out, rt.submissions)
	return out
}

func soakHLStore(t *testing.T) *Store {
	t.Helper()
	s := fixtureStore(t)
	// The mock closes the candle at the requested endTime. Keep the order
	// decision and that request on the same clock even across a second tick.
	at := time.Now()
	s.now = func() time.Time { return at }
	s.providerFixture = false
	return s
}

func TestPR5F3HyperliquidTestnetCustodyV2FullSoakWithoutStage4Flags(t *testing.T) {
	s := soakHLStore(t)
	// Intentionally DO NOT configure --execution-profile=testnet or mainnet-capped!
	// Custody V2 Hyperliquid Testnet accounts must execute cleanly under wallet policy.

	rt := &soakHLTransport{nextOID: 5000}
	s.marketDataTransport = rt
	testCli, err := hyperliquid.NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatalf("NewControlledClient(testnet): %v", err)
	}
	// Inject controlled test transport without setting stage4 profile.
	if err := s.setStage4Runtime(t.Context(), &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileOff,
		hyperliquidClient: testCli,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.clearStage4Runtime() })

	// Create real Custody V2 Hyperliquid Testnet API account.
	agentPrivHex := "1111111111111111111111111111111111111111111111111111111111111111"
	acct, err := tradeexec.EnrollAccount(context.Background(), &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{
		Name:            "HL Testnet Soak",
		Venue:           "hyperliquid",
		AccountType:     "hyperliquid_api",
		Network:         "testnet",
		MainAddress:     "0x1111111111111111111111111111111111111111",
		AgentPrivateKey: agentPrivHex,
		Policy: VenueAccountPolicy{
			MaxOrderUSD:     25000,
			MaxDailyLossUSD: 5000,
			MaxLeverage:     20,
			ApprovalMode:    "bounded_auto",
		},
	})
	if err != nil {
		t.Fatalf("CreateVenueAccount(testnet): %v", err)
	}

	ts, token, csrf := startV2HTTPTestServer(t, s)

	approveFixtureAPIWallet(t, s, acct.ID)
	// 1. Execution status reports HyperliquidTestnet ready even with --execution-profile=off.
	status := s.executionStatus(context.Background())
	if !status.HyperliquidTestnet {
		t.Fatalf("expected executionStatus.HyperliquidTestnet=true for Custody V2 testnet key, got %+v", status)
	}

	// 2. Limit Gtc order on BTC (Testnet) -> succeeds without Stage-4 flags.
	ord1 := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue":"hyperliquid","symbol":"BTC","side":"buy","quantity":0.01,"entryPrice":96000,
		"strategy":"limit","timeInForce":"Gtc","leverage":5,"marginMode":"cross",
		"mode":"manual","accountId":"venue:`+acct.ID+`","executionMode":"live"
	}`, "application/json")
	rawOrd1, _ := io.ReadAll(ord1.Body)
	ord1.Body.Close()
	if ord1.StatusCode != http.StatusOK {
		t.Fatalf("Testnet BTC limit order failed: code=%d body=%s", ord1.StatusCode, rawOrd1)
	}

	// 3. Atomic Bracket (normalTpsl: Entry + TP + SL) on BTC (Testnet).
	ord2 := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue":"hyperliquid","symbol":"BTC","side":"buy","quantity":0.01,"entryPrice":96420,
		"targetPrice":99000,"stopPrice":94500,
		"strategy":"market","leverage":5,"marginMode":"cross",
		"mode":"manual","accountId":"venue:`+acct.ID+`","executionMode":"live"
	}`, "application/json")
	rawOrd2, _ := io.ReadAll(ord2.Body)
	ord2.Body.Close()
	if ord2.StatusCode != http.StatusOK {
		t.Fatalf("Testnet BTC bracket order failed: code=%d body=%s", ord2.StatusCode, rawOrd2)
	}

	// 4. Native L1 Modify (resting BTC order).
	modResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/orders/5001/modify", ts.URL, token, csrf, `{
		"symbol":"BTC","side":"buy","price":96100,"size":0.01,"timeInForce":"Alo"
	}`, "application/json")
	rawMod, _ := io.ReadAll(modResp.Body)
	modResp.Body.Close()
	if modResp.StatusCode != http.StatusOK {
		t.Fatalf("Testnet BTC modify failed: code=%d body=%s", modResp.StatusCode, rawMod)
	}

	// 5. Cancel the replacement, never the retired order.
	var modified struct {
		Result hyperliquid.ExchangeSubmissionResult `json:"result"`
	}
	if err := json.Unmarshal(rawMod, &modified); err != nil || modified.Result.OrderID == 0 || modified.Result.OrderID == 5001 {
		t.Fatalf("expected replacement receipt, got %s", rawMod)
	}
	canResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/orders/"+strconv.FormatUint(modified.Result.OrderID, 10)+"/cancel", ts.URL, token, csrf, `{"symbol":"BTC"}`, "application/json")
	rawCan, _ := io.ReadAll(canResp.Body)
	canResp.Body.Close()
	if canResp.StatusCode != http.StatusOK {
		t.Fatalf("Testnet BTC cancel failed: code=%d body=%s", canResp.StatusCode, rawCan)
	}

	// 6. Close live position.
	closeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/positions/close", ts.URL, token, csrf, `{"symbol":"BTC","quantity":0.01}`, "application/json")
	rawClose, _ := io.ReadAll(closeResp.Body)
	closeResp.Body.Close()
	// This transport always replies "resting", even for IOC. Never claim a close.
	if closeResp.StatusCode != http.StatusAccepted || !strings.Contains(string(rawClose), `"closed":false`) || !strings.Contains(string(rawClose), `"submitted":true`) {
		t.Fatalf("Testnet BTC position close failed: code=%d body=%s", closeResp.StatusCode, rawClose)
	}

	// 7. HIP-3 xyz:NVDA isolated perp order (assetIndex=110001).
	hip3Resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue":"hyperliquid","symbol":"xyz:NVDA","side":"buy","quantity":1,"entryPrice":130.5,
		"strategy":"limit","timeInForce":"Gtc","leverage":5,"marginMode":"isolated",
		"mode":"manual","accountId":"venue:`+acct.ID+`","executionMode":"live"
	}`, "application/json")
	rawHip3, _ := io.ReadAll(hip3Resp.Body)
	hip3Resp.Body.Close()
	if hip3Resp.StatusCode != http.StatusOK {
		t.Fatalf("Testnet HIP-3 xyz:NVDA order failed: code=%d body=%s", hip3Resp.StatusCode, rawHip3)
	}

	subs := rt.recorded()
	var sawOrder, sawNormalTpsl, sawModify, sawCancel, sawHip3 bool
	for _, sub := range subs {
		act, _ := sub["action"].(map[string]any)
		switch act["type"] {
		case "order":
			sawOrder = true
			if act["grouping"] == "normalTpsl" {
				sawNormalTpsl = true
			}
			if legs, ok := act["orders"].([]any); ok {
				for _, l := range legs {
					if lm, ok := l.(map[string]any); ok {
						if aNum, ok := lm["a"].(float64); ok && int(aNum) >= 110000 {
							sawHip3 = true
						}
					}
				}
			}
		case "modify":
			sawModify = true
		case "cancel":
			sawCancel = true
		}
	}
	if !sawOrder || !sawNormalTpsl || !sawModify || !sawCancel || !sawHip3 {
		t.Fatalf("incomplete Testnet soak coverage: order=%v normalTpsl=%v modify=%v cancel=%v hip3=%v (total=%d)",
			sawOrder, sawNormalTpsl, sawModify, sawCancel, sawHip3, len(subs))
	}
}

func TestPR5F3HyperliquidMainnetCustodyV2GateAndBuilderFee(t *testing.T) {
	t.Setenv("FASED_HL_BUILDER_ADDRESS", "0x2222222222222222222222222222222222222222")

	s := soakHLStore(t)

	rt := &soakHLTransport{nextOID: 8000}
	s.marketDataTransport = rt
	// Use the same controlled custody profile on both sides of the live grant.
	mainCli, err := hyperliquid.NewControlledCustodyMainnetClient(rt)
	if err != nil {
		t.Fatalf("NewControlledCustodyMainnetClient: %v", err)
	}
	if err := s.setStage4Runtime(t.Context(), &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileOff,
		hyperliquidClient: mainCli,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.clearStage4Runtime() })

	// Create a local Custody V2 EVM wallet to act as the Hyperliquid MainAddress for 1-click ApproveBuilderFee.
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	evmWallet, err := cs.CreateNativeEVMWallet(context.Background(), custody.EVMCreateWalletRequest{
		Name: "HL Main EVM",
		Role: custody.RoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet: %v", err)
	}

	acct, err := tradeexec.EnrollAccount(context.Background(), &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{
		Name:            "HL Mainnet Custody V2",
		Venue:           "hyperliquid",
		AccountType:     "hyperliquid_api",
		Network:         "mainnet",
		MainAddress:     evmWallet.Address,
		AgentPrivateKey: "3333333333333333333333333333333333333333333333333333333333333333",
		Policy: VenueAccountPolicy{
			MaxOrderUSD:     50000,
			MaxDailyLossUSD: 5000,
			MaxLeverage:     20,
			ApprovalMode:    "bounded_auto",
		},
	})
	if err != nil {
		t.Fatalf("CreateVenueAccount(mainnet): %v", err)
	}

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. With allowLiveCustody=false, Mainnet order MUST fail closed with clean Custody V2 message (zero legacy --agent-vault-id jargon).
	lockedResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue":"hyperliquid","symbol":"BTC","side":"buy","quantity":0.01,"entryPrice":96000,
		"strategy":"limit","timeInForce":"Gtc","leverage":5,"marginMode":"cross",
		"mode":"manual","accountId":"venue:`+acct.ID+`","executionMode":"live"
	}`, "application/json")
	rawLocked, _ := io.ReadAll(lockedResp.Body)
	lockedResp.Body.Close()
	if lockedResp.StatusCode == http.StatusOK {
		t.Fatalf("expected locked Mainnet HL order to be rejected, got 200: %s", rawLocked)
	}
	if strings.Contains(string(rawLocked), "agent-vault-id") || strings.Contains(string(rawLocked), "mainnet-capped") {
		t.Fatalf("legacy Stage-4 flag jargon leaked in Mainnet HL gate error: %s", rawLocked)
	}

	// 2. Clean Custody V2 Mainnet store (--allow-live-custody, NO --execution-profile=mainnet-capped --agent-vault-id).
	sLive := soakHLStore(t)
	sLive.ConfigureLiveCustody(true)

	rtLive := &soakHLTransport{nextOID: 9000}
	sLive.marketDataTransport = rtLive
	mainCliLive, err := hyperliquid.NewControlledCustodyMainnetClient(rtLive)
	if err != nil {
		t.Fatalf("NewControlledCustodyMainnetClient(live): %v", err)
	}
	if err := sLive.setStage4Runtime(t.Context(), &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileOff,
		hyperliquidClient: mainCliLive,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sLive.clearStage4Runtime() })

	csLive, err := sLive.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend(live): %v", err)
	}
	evmLive, err := csLive.CreateNativeEVMWallet(context.Background(), custody.EVMCreateWalletRequest{
		Name: "HL Main EVM Live",
		Role: custody.RoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet(live): %v", err)
	}
	acctLive, err := tradeexec.EnrollAccount(context.Background(), &sLive.hl, &sLive.lt, tradeexec.CreateVenueAccountRequest{
		Name:            "HL Mainnet Custody V2 Live",
		Venue:           "hyperliquid",
		AccountType:     "hyperliquid_api",
		Network:         "mainnet",
		MainAddress:     evmLive.Address,
		AgentPrivateKey: "4444444444444444444444444444444444444444444444444444444444444444",
		Policy: VenueAccountPolicy{
			MaxOrderUSD:     50000,
			MaxDailyLossUSD: 5000,
			MaxLeverage:     20,
			ApprovalMode:    "bounded_auto",
		},
	})
	if err != nil {
		t.Fatalf("CreateVenueAccount(mainnet live): %v", err)
	}
	tsLive, tokenLive, csrfLive := startV2HTTPTestServer(t, sLive)

	// 2a. 1-click ApproveBuilderFee via local Custody V2 EVM wallet signs & verifies EIP-712 covering native + HIP-3.
	approveFixtureAPIWallet(t, sLive, acctLive.ID)
	if acctLive.CheckLiveEnabled() == nil {
		t.Fatal("global unlock enabled an account")
	}
	if _, err := sLive.accounts.SetLive(acctLive, true, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	approveResp := doV2JSONRequest(t, http.MethodPost, tsLive.URL+"/api/v1/wallets/venues/"+acctLive.ID+"/approve-builder-fee", tsLive.URL, tokenLive, csrfLive, `{"useLocalWallet":true}`, "application/json")
	rawApprove, _ := io.ReadAll(approveResp.Body)
	approveResp.Body.Close()
	if approveResp.StatusCode != http.StatusOK || !strings.Contains(string(rawApprove), `"approved":true`) || !strings.Contains(string(rawApprove), "HIP-3") {
		t.Fatalf("1-click local ApproveBuilderFee failed: code=%d body=%s", approveResp.StatusCode, rawApprove)
	}

	// 2b. Place Mainnet HIP-3 xyz:NVDA order > $250 (proves legacy Stage-4 $250 cap is replaced by Custody V2 wallet policy!)
	// AND verifies builder fee {"b":"0x2222...","f":30} is attached on HIP-3 orders!
	hip3Main := doV2JSONRequest(t, http.MethodPost, tsLive.URL+"/api/v1/trade/orders", tsLive.URL, tokenLive, csrfLive, `{
		"venue":"hyperliquid","symbol":"xyz:NVDA","side":"buy","quantity":3,"entryPrice":130.5,
		"strategy":"limit","timeInForce":"Gtc","leverage":5,"marginMode":"isolated",
		"mode":"manual","accountId":"venue:`+acctLive.ID+`","executionMode":"live"
	}`, "application/json")
	rawHip3Main, _ := io.ReadAll(hip3Main.Body)
	hip3Main.Body.Close()
	if hip3Main.StatusCode != http.StatusOK {
		t.Fatalf("Mainnet Custody V2 HIP-3 xyz:NVDA order failed: code=%d body=%s", hip3Main.StatusCode, rawHip3Main)
	}

	var sawBuilderOnHip3 bool
	for _, sub := range rtLive.recorded() {
		act, _ := sub["action"].(map[string]any)
		if act["type"] != "order" {
			continue
		}
		builder, _ := act["builder"].(map[string]any)
		bAddr, _ := builder["b"].(string)
		bFee, _ := builder["f"].(float64)
		if strings.EqualFold(bAddr, "0x2222222222222222222222222222222222222222") && int(bFee) == 30 {
			sawBuilderOnHip3 = true
		}
	}
	if !sawBuilderOnHip3 {
		t.Fatalf("expected Hyperliquid builder fee {b:0x2222...,f:30} attached to Mainnet HIP-3 xyz:NVDA order, recorded=%+v", rtLive.recorded())
	}

	// Ensure executionStatus reflects HyperliquidMainnet=true under Custody V2.
	if st := sLive.executionStatus(context.Background()); !st.HyperliquidMainnet {
		t.Fatalf("expected executionStatus.HyperliquidMainnet=true under Custody V2, got %+v", st)
	}
}
