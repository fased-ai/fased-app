package core

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestPR5H3LighterTestnetExecSoakPrivateWSAndJournalFIFO(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = false
	ownerPass := "PR5H3-Owner-Pass!2026"

	type recordedTx struct {
		TxType uint8
		TxInfo map[string]any
		Raw    string
	}
	var (
		mockMu    sync.Mutex
		nextNonce = int64(10)
		sentTxs   []recordedTx
		batchCnt  int
	)

	mockLighter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			// Expect 3 subscribe frames with auth token.
			for i := 0; i < 3; i++ {
				_, raw, rErr := conn.Read(ctx)
				if rErr != nil {
					return
				}
				if !strings.Contains(string(raw), `"auth"`) {
					return
				}
			}
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{
				"type":"update/account_all",
				"channel":"account_all/141",
				"collateral":"10000.00",
				"available_balance":"9500.00",
				"positions":{"4097":{"market_id":4097,"symbol":"SOL","sign":1,"position":"2.0","avg_entry_price":"180.0","position_value":"370.0","unrealized_pnl":"10.0","initial_margin_fraction":"20.00","margin_mode":0}}
			}`))
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{
				"type":"update/account_all_trades",
				"channel":"account_all_trades/141",
				"trades":{"4097":[{"trade_id":7701,"tx_hash":"0xwsfill","market_id":4097,"size":"1.0","price":"185.0","usd_amount":"185.0","bid_account_id":141,"ask_account_id":999,"is_maker_ask":true,"taker_fee":200,"maker_fee":0,"timestamp":1770007200000}]}
			}`))
			// Keep open briefly until client unsubscribes.
			time.Sleep(1500 * time.Millisecond)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/orderBookDetails":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"order_book_details": []map[string]any{
					{
						"symbol":                          "SOL",
						"market_id":                       4097,
						"market_type":                     "perp",
						"status":                          "active",
						"size_decimals":                   3,
						"price_decimals":                  3,
						"quote_decimals":                  6,
						"min_base_amount":                 "0.01",
						"min_quote_amount":                "1.0",
						"default_initial_margin_fraction": 400,
						"min_initial_margin_fraction":     400,
						"last_trade_price":                185.0,
						"mark_price":                      "185.000",
					},
					{
						"symbol":                          "BTC",
						"market_id":                       4096,
						"market_type":                     "perp",
						"status":                          "active",
						"size_decimals":                   5,
						"price_decimals":                  1,
						"quote_decimals":                  6,
						"min_base_amount":                 "0.0001",
						"default_initial_margin_fraction": 200,
						"min_initial_margin_fraction":     200,
						"last_trade_price":                94500.0,
						"mark_price":                      "94500.0",
					},
				},
				"spot_order_book_details": []map[string]any{
					{
						"symbol":           "ETH/USDC",
						"market_id":        4098,
						"market_type":      "spot",
						"status":           "active",
						"size_decimals":    4,
						"price_decimals":   2,
						"last_trade_price": 3350.0,
						"mark_price":       "3350.00",
						"open_interest":    "0",
					},
				},
			})
		case "/api/v1/candles":
			nowMs := time.Now().UTC().UnixMilli()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"r":    "1h",
				"c": []map[string]any{
					{"t": nowMs - 7200_000, "o": 180.0, "h": 186.0, "l": 179.0, "c": 184.0, "v": 1200.0},
					{"t": nowMs - 3600_000, "o": 184.0, "h": 191.0, "l": 183.0, "c": 185.0, "v": 1500.0},
				},
			})
		case "/api/v1/nextNonce":
			mockMu.Lock()
			n := nextNonce
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "nonce": n})
		case "/api/v1/account":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"accounts": []map[string]any{{
					"index":               141,
					"l1_address":          "0x1111111111111111111111111111111111111111",
					"collateral":          "10000.00",
					"available_balance":   "9200.00",
					"total_asset_value":   "10020.00",
					"total_order_count":   2,
					"pending_order_count": 2,
					"positions": []map[string]any{{
						"market_id":               4097,
						"symbol":                  "SOL",
						"sign":                    1,
						"position":                "2.0",
						"avg_entry_price":         "180.00",
						"position_value":          "370.00",
						"unrealized_pnl":          "10.00",
						"liquidation_price":       "142.00",
						"initial_margin_fraction": "20.00",
						"margin_mode":             0,
						"allocated_margin":        "74.00",
					}},
					"assets": []map[string]any{{
						"symbol":         "USDC",
						"asset_id":       1,
						"balance":        "10000.00",
						"locked_balance": "74.00",
					}},
				}},
			})
		case "/api/v1/accountInactiveOrders":
			if r.URL.Query().Get("account_index") != "141" || r.Header.Get("Authorization") == "" {
				w.WriteHeader(401)
				return
			}
			mockMu.Lock()
			var history []map[string]any
			for k, tx := range sentTxs {
				if tx.TxType != venuecrypto.LighterTxTypeCreateOrder {
					continue
				}
				info := tx.TxInfo
				base, _ := info["BaseAmount"].(float64)
				history = append(history, map[string]any{"order_index": 10000 + k, "market_index": info["MarketIndex"], "client_order_index": info["ClientOrderIndex"], "is_ask": info["IsAsk"] == float64(1), "reduce_only": info["ReduceOnly"] == float64(1), "initial_base_amount": base / 1000, "filled_base_amount": base / 1000, "remaining_base_amount": 0, "status": "filled"})
			}
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "orders": history})
		case "/api/v1/accountActiveOrders":
			if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"orders": []map[string]any{
					{
						"order_index":           9001,
						"client_order_index":    555,
						"order_id":              "9001",
						"market_index":          4097,
						"is_ask":                false,
						"type":                  "limit",
						"time_in_force":         "good-till-time",
						"price":                 "180.000",
						"initial_base_amount":   "2.000",
						"remaining_base_amount": "2.000",
						"status":                "open",
						"timestamp":             1770007000000,
					},
					{
						"order_index":           9002,
						"client_order_index":    556,
						"order_id":              "9002",
						"market_index":          4097,
						"is_ask":                false,
						"type":                  "twap",
						"time_in_force":         "good-till-time",
						"price":                 "188.000",
						"initial_base_amount":   "5.000",
						"remaining_base_amount": "3.000",
						"status":                "open",
						"timestamp":             1770007100000,
					},
				},
			})
		case "/api/v1/trades":
			if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"trades": []map[string]any{
					{
						"trade_id":       5001,
						"tx_hash":        "0xtrade_open",
						"market_id":      4097,
						"size":           "2.0",
						"price":          "180.00",
						"usd_amount":     "360.00",
						"bid_account_id": 141,
						"ask_account_id": 888,
						"bid_id":         9001,
						"ask_id":         1001,
						"is_maker_ask":   true,
						"taker_fee":      200, // 0.02% -> $0.072
						"maker_fee":      0,
						"timestamp":      1770003600000,
					},
					{
						"trade_id":       5002,
						"tx_hash":        "0xtrade_close",
						"market_id":      4097,
						"size":           "2.0",
						"price":          "190.00",
						"usd_amount":     "380.00",
						"bid_account_id": 888,
						"ask_account_id": 141,
						"bid_id":         1002,
						"ask_id":         9003,
						"is_maker_ask":   true, // account 141 is maker ask -> 0 fee
						"taker_fee":      200,
						"maker_fee":      0,
						"timestamp":      1770007200000,
					},
				},
			})
		case "/api/v1/positionFunding":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"position_fundings": []map[string]any{{
					"funding_id":    101,
					"market_id":     4097,
					"timestamp":     1770007200,
					"change":        "-0.15",
					"rate":          "0.0001",
					"position_size": "2.0",
					"position_side": "long",
				}},
			})
		case "/api/v1/pnl":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"pnl": []map[string]any{
					{"timestamp": 1770003600, "trade_pnl": 0.0, "inflow": 10000.0, "outflow": 0.0, "pool_pnl": 0.0},
					{"timestamp": 1770007200, "trade_pnl": 19.93, "inflow": 10000.0, "outflow": 0.0, "pool_pnl": 0.0},
				},
			})
		case "/api/v1/sendTx":
			if err := r.ParseForm(); err != nil {
				w.WriteHeader(400)
				return
			}
			tt, _ := strconv.Atoi(r.FormValue("tx_type"))
			rawInfo := r.FormValue("tx_info")
			var parsed map[string]any
			_ = json.Unmarshal([]byte(rawInfo), &parsed)
			mockMu.Lock()
			sentTxs = append(sentTxs, recordedTx{TxType: uint8(tt), TxInfo: parsed, Raw: rawInfo})
			nextNonce++
			idx := len(sentTxs)
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    200,
				"tx_hash": "0xlt_tx_" + strconv.Itoa(tt) + "_" + strconv.Itoa(idx),
			})
		case "/api/v1/sendTxBatch":
			if err := r.ParseForm(); err != nil {
				w.WriteHeader(400)
				return
			}
			var types []uint8
			var infos []string
			_ = json.Unmarshal([]byte(r.FormValue("tx_types")), &types)
			_ = json.Unmarshal([]byte(r.FormValue("tx_infos")), &infos)
			mockMu.Lock()
			batchCnt++
			hashes := make([]string, 0, len(types))
			for i, tt := range types {
				var parsed map[string]any
				if i < len(infos) {
					_ = json.Unmarshal([]byte(infos[i]), &parsed)
				}
				sentTxs = append(sentTxs, recordedTx{TxType: tt, TxInfo: parsed, Raw: infos[i]})
				nextNonce++
				hashes = append(hashes, "0xlt_batch_"+strconv.Itoa(batchCnt)+"_"+strconv.Itoa(i))
			}
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "tx_hash": hashes})
		default:
			w.WriteHeader(404)
		}
	}))
	defer mockLighter.Close()

	wsURL := "ws" + strings.TrimPrefix(mockLighter.URL, "http") + "/stream"
	mockParsedURL, _ := url.Parse(mockLighter.URL)
	s.marketDataTransport = lighterTestTransport{target: mockParsedURL, base: mockLighter.Client().Transport}
	bindLighterFixture(t, s, map[string]string{
		"testnet": mockLighter.URL,
		"mainnet": mockLighter.URL,
	}, mockLighter.Client())
	s.lt.ControlledWS = map[string]string{"testnet": wsURL}

	ts, token, csrf := startV2HTTPTestServer(t, s)
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	// 1. Create Custody V2 Lighter Testnet account (ChainID 300).
	regTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", "register:testnet", "")
	code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, regTok, map[string]any{
		"name":                "Lighter Testnet Soak",
		"accountType":         "lighter_api",
		"venue":               "lighter",
		"network":             "testnet",
		"mainAddress":         "0x1111111111111111111111111111111111111111",
		"lighterAccountIndex": 141,
		"lighterApiKeyIndex":  3,
		"generateAgentKey":    true,
		"policy": map[string]any{
			"approvalMode":      "manual_review",
			"maxOrderUsd":       5000,
			"maxDailyVolumeUsd": 25000,
			"maxLeverage":       25,
			"marginMode":        "cross",
		},
	})
	if code != 201 {
		t.Fatalf("create Lighter Testnet account: %d %s", code, data)
	}
	var created struct {
		Account VenueAccountPublic `json:"account"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatalf("decode created account: %v", err)
	}
	acctID := created.Account.ID
	if acctID == "" || !created.Account.CustodyV2Managed || created.Account.LighterAccountIndex != 141 {
		t.Fatalf("unexpected Lighter account: %+v", created.Account)
	}
	approveFixtureAPIWallet(t, s, acctID)

	// Helper: POST with automatic 403 lighter-sign bound step-up retry.
	postWithLighterStepUp := func(path string, body map[string]any) (int, []byte) {
		c, d := doPR5G1Req(t, http.MethodPost, ts.URL+path, ts.URL, token, csrf, "", body)
		if c == 403 {
			var ch struct {
				Code          string `json:"code"`
				Action        string `json:"action"`
				WalletID      string `json:"walletId"`
				BindingDigest string `json:"bindingDigest"`
				PrepareID     string `json:"prepareId"`
			}
			if json.Unmarshal(d, &ch) == nil && ch.Code == "step_up_required" {
				if ch.Action != "lighter-sign" {
					t.Fatalf("expected step-up action lighter-sign on %s, got %q (%s)", path, ch.Action, d)
				}
				stepTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, ch.Action, ch.WalletID, ch.BindingDigest)
				retryBody := make(map[string]any, len(body)+1)
				for k, v := range body {
					retryBody[k] = v
				}
				if ch.PrepareID != "" {
					retryBody["prepareId"] = ch.PrepareID
				}
				return doPR5G1Req(t, http.MethodPost, ts.URL+path, ts.URL, token, csrf, stepTok, retryBody)
			}
		}
		return c, d
	}

	// 2. Verify all account read endpoints (positions, orders, fills, funding, portfolio, spot-balances, twap/states).
	for _, sub := range []string{"positions", "orders", "fills", "funding", "portfolio", "spot-balances", "twap/states"} {
		gc, gd := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+acctID+"/"+sub, ts.URL, token, csrf, "", nil)
		if gc != 200 {
			t.Fatalf("GET venues/%s/%s: %d %s", acctID, sub, gc, gd)
		}
		if sub == "positions" && !strings.Contains(string(gd), `"SOL"`) {
			t.Fatalf("expected SOL position, got %s", gd)
		}
		if sub == "orders" && !strings.Contains(string(gd), `"9001"`) {
			t.Fatalf("expected order 9001, got %s", gd)
		}
		if sub == "twap/states" && !strings.Contains(string(gd), `"twapId":9002`) {
			t.Fatalf("expected TWAP 9002, got %s", gd)
		}
	}

	// 3. Market IOC order via POST /api/v1/trade/orders (bound lighter-sign step-up -> Tx 14).
	code, data = postWithLighterStepUp("/api/v1/trade/orders", map[string]any{
		"accountId":     "venue:" + acctID,
		"executionMode": "live",
		"venue":         "lighter",
		"symbol":        "SOL",
		"side":          "buy",
		"strategy":      "market",
		"quantity":      1.0,
		"leverage":      5,
		"marginMode":    "cross",
	})
	if code != 200 {
		t.Fatalf("Lighter Market order failed: %d %s", code, data)
	}
	var mktPlan trade.OrderPlan
	_ = json.Unmarshal(data, &mktPlan)
	if mktPlan.Simulated || !strings.HasPrefix(mktPlan.TxSignature, "0xlt_tx_14_") {
		t.Fatalf("unexpected Market plan receipt: %+v", mktPlan)
	}

	// 4. Switch Testnet policy to bounded_auto (auto-approve <= $500) to test both auto-approved
	//    Testnet order flow (Limit, Stop-Market, TWAP, Close) AND bound lighter-sign step-up
	//    (Market, Bracket, Leverage, Margin, Modify, Reverse 202 nextStepUp).
	polTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", acctID, "")
	if code, data = doPR5G1Req(t, http.MethodPatch, ts.URL+"/api/v1/wallets/venues/"+acctID, ts.URL, token, csrf, polTok, map[string]any{
		"policy": map[string]any{
			"approvalMode":      "bounded_auto",
			"maxOrderUsd":       500,
			"maxDailyVolumeUsd": 25000,
			"maxLeverage":       25,
			"marginMode":        "cross",
		},
	}); code != 200 {
		t.Fatalf("update Lighter Testnet policy to bounded_auto: %d %s", code, data)
	}

	// 4a. Resting Limit GTT order ($270 <= $500 Testnet auto-approve: zero step-up required!).
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, "", map[string]any{
		"accountId":     "venue:" + acctID,
		"executionMode": "live",
		"venue":         "lighter",
		"symbol":        "SOL",
		"side":          "buy",
		"strategy":      "limit",
		"entryPrice":    180.0,
		"quantity":      1.5,
		"timeInForce":   "Gtc",
	})
	if code != 200 {
		t.Fatalf("Lighter Limit order (auto-approved Testnet) failed: %d %s", code, data)
	}

	// 5. Native Stop-Market trigger order ($170 <= $500 Testnet auto-approve).
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, "", map[string]any{
		"accountId":     "venue:" + acctID,
		"executionMode": "live",
		"venue":         "lighter",
		"symbol":        "SOL",
		"side":          "sell",
		"strategy":      "stop_market",
		"triggerPrice":  170.0,
		"quantity":      1.0,
		"reduceOnly":    true,
		"tpsl":          "sl",
	})
	if code != 200 {
		t.Fatalf("Lighter Stop-Market trigger failed: %d %s", code, data)
	}

	// 6. Native Grouped OTOCO Bracket (Entry + TP + SL -> Tx 28, ExchangeManaged: true, total ~$552 > $500 -> requires bound lighter-sign step-up!).
	// Raise maxOrderUsd back to $5000 while keeping manual_review for step-up verification on Bracket/Leverage/Margin/Reverse.
	code, data = postWithLighterStepUp("/api/v1/trade/orders", map[string]any{
		"accountId":     "venue:" + acctID,
		"executionMode": "live",
		"venue":         "lighter",
		"symbol":        "SOL",
		"side":          "buy",
		"strategy":      "bracket",
		"entryPrice":    182.0,
		"targetPrice":   198.0,
		"stopPrice":     172.0,
		"quantity":      0.5,
		"leverage":      5,
	})
	if code != 200 {
		t.Fatalf("Lighter Grouped OTOCO Bracket failed: %d %s", code, data)
	}
	var brkPlan trade.OrderPlan
	_ = json.Unmarshal(data, &brkPlan)
	if !brkPlan.ExchangeManaged || !strings.HasPrefix(brkPlan.TxSignature, "0xlt_tx_28_") {
		t.Fatalf("expected ExchangeManaged Tx 28 bracket, got: %+v", brkPlan)
	}

	// 7. Update Leverage (Tx 20 - ALWAYS requires bound step-up), Update Isolated Margin (Tx 29 - ALWAYS requires bound step-up),
	//    Modify Order (Tx 17 - auto-approved <= $500), Native TWAP (Tx 14 Type 6 - auto-approved <= $500).
	if code, data = postWithLighterStepUp("/api/v1/wallets/venues/"+acctID+"/leverage", map[string]any{
		"symbol": "SOL", "leverage": 10, "marginMode": "isolated",
	}); code != 200 {
		t.Fatalf("Lighter leverage update failed: %d %s", code, data)
	}
	if code, data = postWithLighterStepUp("/api/v1/wallets/venues/"+acctID+"/isolated-margin", map[string]any{
		"symbol": "SOL", "deltaUsd": 25.0,
	}); code != 200 {
		t.Fatalf("Lighter isolated margin failed: %d %s", code, data)
	}
	if code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/9001/modify", ts.URL, token, csrf, "", map[string]any{
		"symbol": "SOL", "side": "buy", "price": 179.5, "size": 1.25,
	}); code != 200 {
		t.Fatalf("Lighter order modify failed: %d %s", code, data)
	}
	if code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/twap", ts.URL, token, csrf, "", map[string]any{
		"symbol": "SOL", "side": "buy", "quantity": 2.0, "minutes": 30,
	}); code != 200 {
		t.Fatalf("Lighter native TWAP failed: %d %s", code, data)
	}

	// 8. Risk-reducing actions (ZERO step-up): Cancel single order (Tx 15), Batch Cancel, Schedule Cancel (Tx 16).
	if code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/9001/cancel", ts.URL, token, csrf, "", map[string]any{"symbol": "SOL"}); code != http.StatusBadRequest || !strings.Contains(string(data), "Lighter cancellation awaiting venue confirmation") {
		t.Fatalf("an accepted transaction alone must not confirm cancellation: %d %s", code, data)
	}
	if code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/batch-cancel", ts.URL, token, csrf, "", map[string]any{
		"cancels": []map[string]any{{"symbol": "SOL", "orderId": 9001}, {"symbol": "SOL", "orderId": 9002}},
	}); code != 200 {
		t.Fatalf("Lighter batch cancel failed: %d %s", code, data)
	}
	if code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/schedule-cancel", ts.URL, token, csrf, "", map[string]any{
		"timeMs": uint64(time.Now().Add(5 * time.Minute).UnixMilli()),
	}); code != 200 {
		t.Fatalf("Lighter schedule-cancel failed: %d %s", code, data)
	}

	// 9. Position Close ($185 <= $500 auto-approved) & 2-Leg Position Reverse (Switch back to manual_review to test 202 nextStepUp lighter-sign -> Leg 2 open).
	if code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/positions/close", ts.URL, token, csrf, "", map[string]any{
		"symbol": "SOL", "quantity": 1.0,
	}); code != 200 {
		t.Fatalf("Lighter position close failed: %d %s", code, data)
	}
	polTok2 := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", acctID, "")
	if code, data = doPR5G1Req(t, http.MethodPatch, ts.URL+"/api/v1/wallets/venues/"+acctID, ts.URL, token, csrf, polTok2, map[string]any{
		"policy": map[string]any{
			"approvalMode":      "manual_review",
			"maxOrderUsd":       5000,
			"maxDailyVolumeUsd": 25000,
			"maxLeverage":       25,
			"marginMode":        "cross",
		},
	}); code != 200 {
		t.Fatalf("restore manual_review policy: %d %s", code, data)
	}
	revCode, revData := postWithLighterStepUp("/api/v1/wallets/venues/"+acctID+"/positions/reverse", map[string]any{
		"symbol": "SOL", "quantity": 1.5,
	})
	if revCode != 202 {
		t.Fatalf("expected 202 nextStepUp on Lighter reverse leg 1, got %d %s", revCode, revData)
	}
	var rev202 struct {
		Closed     bool `json:"closed"`
		NextStepUp struct {
			Action        string `json:"action"`
			WalletID      string `json:"walletId"`
			BindingDigest string `json:"bindingDigest"`
			PrepareID     string `json:"prepareId"`
		} `json:"nextStepUp"`
	}
	if err := json.Unmarshal(revData, &rev202); err != nil || !rev202.Closed || rev202.NextStepUp.Action != "lighter-sign" {
		t.Fatalf("unexpected reverse 202 payload: %s", revData)
	}
	leg2Tok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-sign", rev202.NextStepUp.WalletID, rev202.NextStepUp.BindingDigest)
	if code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/positions/reverse", ts.URL, token, csrf, leg2Tok, map[string]any{
		"symbol": "SOL", "quantity": 1.5, "prepareId": rev202.NextStepUp.PrepareID,
	}); code != 200 || !strings.Contains(string(data), `"reversed":true`) {
		t.Fatalf("Lighter reverse leg 2 failed: %d %s", code, data)
	}

	// 10. Verify wire tx types recorded on mock exchange.
	mockMu.Lock()
	seenTypes := map[uint8]int{}
	for _, tx := range sentTxs {
		seenTypes[tx.TxType]++
	}
	gotBatches := batchCnt
	mockMu.Unlock()
	for _, wantType := range []uint8{
		venuecrypto.LighterTxTypeCreateOrder,
		venuecrypto.LighterTxTypeCancelOrder,
		venuecrypto.LighterTxTypeCancelAll,
		venuecrypto.LighterTxTypeModifyOrder,
		venuecrypto.LighterTxTypeUpdateLev,
		venuecrypto.LighterTxTypeGroupedOrders,
		venuecrypto.LighterTxTypeUpdateMargin,
	} {
		if seenTypes[wantType] == 0 {
			t.Fatalf("expected Lighter L2 tx type %d on wire, seen=%v", wantType, seenTypes)
		}
	}
	if gotBatches < 1 {
		t.Fatalf("expected sendTxBatch call for batch-cancel")
	}

	// 11. Mainnet (304) custody lock must block live Mainnet Lighter orders when live custody is off.
	regMainTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", "register:mainnet", "")
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, regMainTok, map[string]any{
		"name":                "Lighter Mainnet Locked",
		"accountType":         "lighter_api",
		"venue":               "lighter",
		"network":             "mainnet",
		"mainAddress":         "0x2222222222222222222222222222222222222222",
		"lighterAccountIndex": 202,
		"lighterApiKeyIndex":  3,
		"generateAgentKey":    true,
		"policy":              map[string]any{"approvalMode": "manual_review", "maxOrderUsd": 500, "maxLeverage": 5},
	})
	if code != 201 {
		t.Fatalf("create Lighter Mainnet account: %d %s", code, data)
	}
	var mainCreated struct {
		Account VenueAccountPublic `json:"account"`
	}
	if err := json.Unmarshal(data, &mainCreated); err != nil {
		t.Fatal(err)
	}
	approveFixtureAPIWallet(t, s, mainCreated.Account.ID)
	check := s.tradeAccounts()
	selector := trade.OrderRequest{Mode: trade.ModeManual, ExecutionMode: trade.ExecutionModeLive, Venue: "lighter", AccountID: "venue:" + mainCreated.Account.ID, ExpectedNetwork: "mainnet"}
	if check.Check(t.Context(), selector) == nil {
		t.Fatal("locked Mainnet account eligible")
	}
	// Only override the read-only eligibility query, never the actual store or signer.
	check.LiveCustody = func() bool { return true }
	if check.Check(t.Context(), selector) == nil {
		t.Fatal("global unlock should not activate Lighter")
	}
	if _, err := s.accounts.SetLive(mainCreated.Account, true, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := check.Check(t.Context(), selector); err != nil {
		t.Fatalf("fixture must otherwise be eligible: %v", err)
	}
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, "", map[string]any{
		"accountId":     "venue:" + mainCreated.Account.ID,
		"executionMode": "live",
		"venue":         "lighter",
		"symbol":        "SOL",
		"side":          "buy",
		"strategy":      "market",
		"quantity":      0.5,
	})
	if code != 403 || !strings.Contains(string(data), "unavailable for lighter") {
		t.Fatalf("expected 403 mainnet custody lock for Mainnet Lighter order, got %d %s", code, data)
	}

	// 12. Verify private lighter_user:<id> WS stream receives live account & trade push events.
	wsCtx, wsCancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer wsCancel()
	evCh, unsub, err := s.lt.SubscribeLighterUserStream(wsCtx, acctID)
	if err != nil {
		t.Fatalf("subscribeLighterUserStream: %v", err)
	}
	defer unsub()
	sawAcct, sawTrade := false, false
	deadline := time.After(3 * time.Second)
	for !(sawAcct && sawTrade) {
		select {
		case ev := <-evCh:
			if ev.Kind == "account" && len(ev.Positions) == 1 && ev.Positions[0].Symbol == "SOL" {
				sawAcct = true
			}
			if ev.Kind == "trades" && len(ev.Trades) == 1 && ev.Trades[0].TradeID == 7701 {
				sawTrade = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for lighter_user WS events (sawAcct=%v sawTrade=%v)", sawAcct, sawTrade)
		}
	}

	// 13. Verify FIFO Journal Sync (BUY 2 SOL @ 180 -> SELL 2 SOL @ 190, net PnL = $20 - $0.072 = $19.928).
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/desk/journal/sync", ts.URL, token, csrf, "", map[string]any{})
	if code != 200 {
		t.Fatalf("POST /api/v1/desk/journal/sync: %d %s", code, data)
	}
	var syncRes struct {
		Synced  int `json:"synced"`
		Journal []struct {
			Source     string  `json:"source"`
			Venue      string  `json:"venue"`
			Symbol     string  `json:"symbol"`
			Side       string  `json:"side"`
			EntryPrice float64 `json:"entryPrice"`
			ExitPrice  float64 `json:"exitPrice"`
			Quantity   float64 `json:"quantity"`
			FeeUSD     float64 `json:"feeUsd"`
			PnLUSD     float64 `json:"pnlUsd"`
			Outcome    string  `json:"outcome"`
		} `json:"journal"`
	}
	if err := json.Unmarshal(data, &syncRes); err != nil {
		t.Fatalf("decode journal sync: %v", err)
	}
	foundLighter := false
	for _, je := range syncRes.Journal {
		if je.Source == "lighter" && je.Symbol == "SOL" {
			foundLighter = true
			if je.Venue != "lighter" || je.Side != "BUY" || je.EntryPrice != 180.0 || je.ExitPrice != 190.0 || je.Quantity != 2.0 {
				t.Fatalf("unexpected Lighter journal entry: %+v", je)
			}
			if math.Abs(je.FeeUSD-0.072) > 0.001 || math.Abs(je.PnLUSD-19.928) > 0.01 {
				t.Fatalf("unexpected Lighter journal fee/PnL: fee=%v pnl=%v", je.FeeUSD, je.PnLUSD)
			}
		}
	}
	if !foundLighter {
		t.Fatalf("expected FIFO matched Lighter journal entry, got %s", data)
	}
	// Re-sync must be idempotent (zero duplicates).
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/desk/journal/sync", ts.URL, token, csrf, "", map[string]any{})
	if code != 200 {
		t.Fatalf("second journal sync failed: %d %s", code, data)
	}
	var syncRes2 struct {
		Synced int `json:"synced"`
	}
	_ = json.Unmarshal(data, &syncRes2)
	if syncRes2.Synced != 0 {
		t.Fatalf("expected idempotent re-sync (synced=0), got %d", syncRes2.Synced)
	}
}

func TestReduceOnlyPolicyAndTradeToastNoAction(t *testing.T) {
	st := fixtureStore(t)
	ctx := context.Background()
	rec := venueAccountRecord{
		VenueAccountPublic: VenueAccountPublic{
			ID:          "ven_ro_policy",
			Name:        "Light",
			Venue:       "lighter",
			Network:     "testnet",
			AccountType: "lighter_api",
			Policy: VenueAccountPolicy{
				ApprovalMode: "bounded_auto",
				MaxOrderUSD:  500,
				MaxLeverage:  5,
			},
		},
	}

	// Non-ReduceOnly exceeding MaxLeverage or MaxOrderUSD must be blocked.
	if err := rec.ValidateOrder(trade.OrderRequest{
		Mode: trade.ModeManual, Venue: "lighter", Symbol: "ETH", Side: trade.SideBuy,
		Quantity: 1, Leverage: 20, ReduceOnly: false,
	}, 200); err == nil {
		t.Fatal("expected non-reduce-only 20x order blocked when MaxLeverage=5")
	}
	if err := rec.ValidateOrder(trade.OrderRequest{
		Mode: trade.ModeManual, Venue: "lighter", Symbol: "ETH", Side: trade.SideBuy,
		Quantity: 1, Leverage: 2, ReduceOnly: false,
	}, 800); err == nil {
		t.Fatal("expected non-reduce-only $800 order blocked when MaxOrderUSD=500")
	}

	// ReduceOnly exit must bypass MaxLeverage & MaxOrderUSD so open positions are never trapped.
	if err := rec.ValidateOrder(trade.OrderRequest{
		Mode: trade.ModeManual, Venue: "lighter", Symbol: "ETH", Side: trade.SideSell,
		Quantity: 1, Leverage: 20, ReduceOnly: true,
	}, 800); err != nil {
		t.Fatalf("expected ReduceOnly close allowed despite 20x > 5x and $800 > $500, got %v", err)
	}

	// Trade order notifications must NOT attach a dead "Trade" action button and must strip venue/network noise.
	st.recordTradeNotification(ctx, trade.TradeNotification{
		Category:  "fill",
		EventKey:  "fills",
		Severity:  "info",
		Tone:      "success",
		Sound:     "fill",
		Title:     "Hyperliquid Mainnet BUY filled: SOL",
		Body:      "lighter_testnet 0.5 @ 180.00 (Devnet)",
		Symbol:    "SOL",
		Venue:     "lighter",
		DedupeKey: "test:no-action",
	})
	autoSvc, err := st.automationService()
	if err != nil || autoSvc == nil {
		t.Fatalf("automationService: %v", err)
	}
	items, err := autoSvc.ListNotifications(ctx, automation.NotificationFilter{Limit: 20})
	if err != nil {
		t.Fatalf("ListNotifications: %v", err)
	}
	found := false
	for _, n := range items.Notifications {
		if n.Ticker == "SOL" {
			found = true
			if n.ActionRoute != "" || n.ActionLabel != "" {
				t.Fatalf("expected empty ActionRoute/ActionLabel on order toast, got route=%q label=%q", n.ActionRoute, n.ActionLabel)
			}
			if n.Venue != "" {
				t.Fatalf("expected empty Venue on sanitized order toast, got %q", n.Venue)
			}
			if strings.Contains(strings.ToLower(n.Title+" "+n.Body), "hyperliquid") ||
				strings.Contains(strings.ToLower(n.Title+" "+n.Body), "lighter") ||
				strings.Contains(strings.ToLower(n.Title+" "+n.Body), "mainnet") ||
				strings.Contains(strings.ToLower(n.Title+" "+n.Body), "testnet") ||
				strings.Contains(strings.ToLower(n.Title+" "+n.Body), "devnet") {
				t.Fatalf("expected venue/network stripped from order toast, got title=%q body=%q", n.Title, n.Body)
			}
			if !strings.Contains(n.Title, "SOL") || !strings.Contains(n.Body, "0.5 @ 180.00") {
				t.Fatalf("expected symbol and order details preserved, got title=%q body=%q", n.Title, n.Body)
			}
		}
	}
	if !found {
		t.Fatalf("expected recorded trade notification in automation inbox")
	}
}
