package core

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type pr5a2RoundTripFunc func(*http.Request) (*http.Response, error)

func (f pr5a2RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func pr5a2JSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestPR5A2TradeRouterLimitGuardSubPennyBuyAndFilledPrice(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := fixtureStore(t)
	s.providerFixture = true
	if err := s.ConfigureTestnetExecution(ctx, TestnetExecutionConfig{
		Profile: venuecrypto.ExecutionProfileMainnetCapped,
		MainnetPolicy: venuecrypto.MainnetCappedPolicy{
			Confirmed:        true,
			MaxOrderMicroUSD: 100_000_000,
			MaxDailyMicroUSD: 250_000_000,
		},
		AgentVaultID: "0123456789abcdef0123456789abcdef",
	}); err != nil {
		t.Fatal(err)
	}
	defer s.clearStage4Runtime()

	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeWallet(ctx, "Solana Trader", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.AllowAnySwapToken = true
	pol.ApprovalMode = custody.ApprovalBoundedAuto
	pol.AutoApproveMaxUSD = 1000
	pol.AutoConfirmManual = true
	pol.MaxDailyUSD = 5000
	pol.SOLCap.MaxPerTxRaw = 1_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap"}
	pol.Programs = []string{onchain.System, onchain.Token, onchain.Token2022, onchain.AssociatedToken, onchain.Jupiter, onchain.Compute}
	if _, err := cs.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.UpdateConnections(ctx, w.ID, custody.WalletConnections{
		AllowTradeManual: true,
		AllowedVenues:    []string{marketdata.VenueSolana},
	}, "owner"); err != nil {
		t.Fatal(err)
	}

	// Calling the router directly cannot confer manual owner authority.
	plain := trade.OrderRequest{Venue: marketdata.VenueSolana, Symbol: "SOL", Side: trade.SideSell, Quantity: 0.1, Strategy: trade.StrategyMarket, AccountID: w.Handle, ExecutionMode: trade.ExecutionModeLive, Mode: trade.ModeManual}
	if _, err := s.liveRouter().Execute(ctx, plain, 140); !errors.Is(err, custody.ErrRoleDenied) {
		t.Fatalf("missing authenticated owner context: %v", err)
	}
	ownerCtx := tradeexec.WithManualSwap(ctx, &tradeexec.ManualSwap{})

	// 1. Live Solana StrategyLimit MUST fail closed on immediate swap path.
	if _, err := s.liveRouter().Execute(ownerCtx, trade.OrderRequest{
		Venue:     marketdata.VenueSolana,
		Symbol:    "SOL",
		Side:      trade.SideBuy,
		Quantity:  1,
		Strategy:  trade.StrategyLimit,
		AccountID: w.Handle, ExecutionMode: trade.ExecutionModeLive,
		Mode: trade.ModeManual,
	}, 140); err == nil || !strings.Contains(err.Error(), "triggers") {
		t.Fatalf("expected live Solana StrategyLimit rejection, got %v", err)
	}

	// 2. Zero/non-positive reference price on Solana buy fails closed.
	if _, err := s.liveRouter().Execute(ownerCtx, trade.OrderRequest{
		Venue:     marketdata.VenueSolana,
		Symbol:    "BONK",
		Side:      trade.SideBuy,
		Quantity:  1_000_000,
		Strategy:  trade.StrategyMarket,
		AccountID: w.Handle, ExecutionMode: trade.ExecutionModeLive,
		Mode: trade.ModeManual,
	}, 0); err == nil {
		t.Fatal("expected zero reference price buy swap to fail closed")
	}

	// 3. Sub-$0.0001 buy (1_000_000 BONK @ $0.000012 = 12.00 USDC, NOT $100) executes without overpayment
	// Keep the reviewed bounds pending until the wallet deltas arrive.
	bonkMint := "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"
	srcATA, _ := onchain.TokenAccount(w.PublicKey, onchain.USDC)
	dstATA, _ := onchain.TokenAccount(w.PublicKey, bonkMint)
	poolPub, _, _ := ed25519.GenerateKey(nil)
	swapData := make([]byte, 39)
	copy(swapData[:8], []byte{187, 100, 250, 204, 49, 196, 175, 20}) // routeV2
	binary.LittleEndian.PutUint64(swapData[8:], 12_000_000)          // 12 USDC (6 dec)
	binary.LittleEndian.PutUint64(swapData[16:], 100_000_000_000)    // 1,000,000 BONK (5 dec)
	binary.LittleEndian.PutUint16(swapData[24:], 50)
	binary.LittleEndian.PutUint32(swapData[30:], 1)
	var seenSwapInAmt string
	s.providerFixture = false
	s.marketDataTransport = pr5a2RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/swap/v1/quote":
			seenSwapInAmt = r.URL.Query().Get("amount")
			return pr5a2JSONResponse(http.StatusOK, `{
				"inputMint":"`+onchain.USDC+`",
				"inAmount":"12000000",
				"outputMint":"`+bonkMint+`",
				"outAmount":"100000000000",
				"otherAmountThreshold":"99500000000",
				"slippageBps":50,
				"priceImpactPct":"0.01",
				"routePlan":[{"swapInfo":{"label":"Raydium"}}]
			}`), nil
		case "/swap/v1/swap-instructions":
			payload, _ := json.Marshal(map[string]any{
				"setupInstructions": []any{},
				"swapInstruction": map[string]any{
					"programId": onchain.Jupiter,
					"accounts": []map[string]any{
						{"pubkey": w.PublicKey, "isSigner": true, "isWritable": true},
						{"pubkey": srcATA, "isWritable": true},
						{"pubkey": dstATA, "isWritable": true},
						{"pubkey": onchain.USDC},
						{"pubkey": bonkMint},
						{"pubkey": onchain.Token},
						{"pubkey": onchain.Token},
						{"pubkey": onchain.Jupiter},
						{"pubkey": onchain.EventAuthority},
						{"pubkey": onchain.Jupiter},
						{"pubkey": onchain.Base58(poolPub), "isWritable": true},
					},
					"data": base64.StdEncoding.EncodeToString(swapData),
				},
				"addressLookupTableAddresses": []string{},
			})
			return pr5a2JSONResponse(http.StatusOK, string(payload)), nil
		default:
			return pr5a2JSONResponse(http.StatusOK, `{}`), nil
		}
	})

	rec, err := s.liveRouter().Execute(ownerCtx, trade.OrderRequest{
		Venue:     marketdata.VenueSolana,
		Symbol:    "BONK",
		Side:      trade.SideBuy,
		Quantity:  1_000_000,
		Strategy:  trade.StrategyMarket,
		AccountID: w.Handle, ExecutionMode: trade.ExecutionModeLive,
		Mode: trade.ModeManual,
	}, 0.000012)
	if err != nil {
		t.Fatalf("sub-$0.0001 BONK buy failed: %v", err)
	}
	if seenSwapInAmt != "12000000" {
		t.Fatalf("expected 12000000 micro-USDC sent to Jupiter (NOT 100000000 overpayment), got %q", seenSwapInAmt)
	}
	if rec.FilledPrice != 0 || rec.Immediate || rec.Swap == nil || rec.Swap.Amount != "12" || rec.Swap.Minimum != "995000" || rec.Swap.Output != bonkMint {
		t.Fatalf("expected measured-fill hold and exact BONK bounds, got %+v", rec)
	}
}

func TestPR5A2JupiterTriggerV1SafetyUSDTZeroTakingAndReconcile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := openStoreWithTaskSecrets(stateDir, fixtureTaskSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	s.marketDataTransport = devnetRPCTestTransport()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeWallet(ctx, "Trigger V1 Desk", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	var gotCreateBody string
	failActive := true
	s.providerFixture = false
	s.marketDataTransport = pr5a2RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/trigger/v1/createOrder":
			raw, _ := io.ReadAll(r.Body)
			gotCreateBody = string(raw)
			return pr5a2JSONResponse(http.StatusOK, `{"order":"OrdUSDT11111111111111111111111111111111111","transaction":""}`), nil
		case r.URL.Path == "/recurring/v1/getRecurringOrders":
			if r.URL.Query().Get("orderStatus") == "active" {
				return pr5a2JSONResponse(http.StatusOK, `{"time":[]}`), nil
			}
			return pr5a2JSONResponse(http.StatusOK, `{"time":[{"orderKey":"dca-close","userClosed":true,"closeTx":"sig-dca-close"},{"orderKey":"dca-partial","userClosed":false,"closeTx":null}]}`), nil
		case strings.HasPrefix(r.URL.Path, "/trigger/v1/getTriggerOrders"):
			if r.URL.Query().Get("orderStatus") == "active" {
				if failActive {
					return pr5a2JSONResponse(http.StatusServiceUnavailable, "{}"), nil
				}
				return pr5a2JSONResponse(http.StatusOK, `{"orders":[]}`), nil
			}
			return pr5a2JSONResponse(http.StatusOK, `{"orders":[{"orderKey":"OrdReconcileFill1111111111111111111111111111","status":"Completed","closeTx":"sig_jup_fill_1"},{"orderKey":"OrdReconcileCan11111111111111111111111111111","status":"Cancelled","closeTx":"sig_jup_can_1"}]}`), nil
		case strings.Contains(r.URL.Path, "/price"):
			return pr5a2JSONResponse(http.StatusOK, `{}`), nil
		default:
			return pr5a2JSONResponse(http.StatusNotFound, `{}`), nil
		}
	})

	// 1. takingRaw == 0 MUST fail closed instead of clamping to 1 atomic unit!
	if _, err := createJupiterTriggerV1Order(t, s, ctx, w, onchain.USDC, onchain.SOL, 6, 9, "0.000001", 10_000_000, 1.0, 0); err == nil || !strings.Contains(err.Error(), "takingAmount is zero") {
		t.Fatalf("expected takingRaw=0 fail closed, got %v", err)
	}

	// 2. Non-stable unpriceable SOL->BONK MUST fail closed (no $250 hardcode).
	bonkMint := "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"
	if _, err := createJupiterTriggerV1Order(t, s, ctx, w, onchain.SOL, bonkMint, 9, 5, "1", 0.00002, 0, 0); err == nil || !strings.Contains(err.Error(), "unable to price") {
		t.Fatalf("expected unpriceable non-stable Trigger V1 to fail closed without $250 hardcode, got %v", err)
	}

	// 3. USDT stablecoin leg works natively without needing external inPriceUSD.
	ordPub, err := createJupiterTriggerV1Order(t, s, ctx, w, onchain.USDT, onchain.SOL, 6, 9, "100", 125.0, 0, 0)
	// The quote is valid but a provider order ID without a transaction is not evidence of execution.
	if err == nil || ordPub != "" {
		t.Fatalf("accepted unsigned Trigger V1 order: %q, %v", ordPub, err)
	}
	if !strings.Contains(gotCreateBody, `"makingAmount":"100000000"`) || !strings.Contains(gotCreateBody, `"takingAmount":"800000000"`) {
		t.Fatalf("unexpected USDT Trigger V1 create body: %s", gotCreateBody)
	}

	// 4. On-chain Trigger V1 reconciliation via evaluateSolanaTriggers updates active orders from Jupiter API.
	ts, err := trade.NewService(trade.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()

	trFill, err := ts.CreateSolanaTrigger(ctx, trade.CreateSolanaTriggerRequest{
		WalletID:           w.ID,
		Kind:               trade.TriggerKindLimit,
		Engine:             trade.TriggerEngineOnchainJupV1,
		InputMint:          onchain.USDC,
		OutputMint:         onchain.SOL,
		AmountHuman:        "50",
		TargetPriceUSD:     120,
		OnchainOrderPubkey: "OrdReconcileFill1111111111111111111111111111",
	})
	if err != nil {
		t.Fatal(err)
	}
	trCan, err := ts.CreateSolanaTrigger(ctx, trade.CreateSolanaTriggerRequest{
		WalletID:           w.ID,
		Kind:               trade.TriggerKindLimit,
		Engine:             trade.TriggerEngineOnchainJupV1,
		InputMint:          onchain.USDC,
		OutputMint:         onchain.SOL,
		AmountHuman:        "50",
		TargetPriceUSD:     120,
		OnchainOrderPubkey: "OrdReconcileCan11111111111111111111111111111",
	})
	if err != nil {
		t.Fatal(err)
	}
	trExp, err := ts.CreateSolanaTrigger(ctx, trade.CreateSolanaTriggerRequest{
		WalletID:           w.ID,
		Kind:               trade.TriggerKindLimit,
		Engine:             trade.TriggerEngineOnchainJupV1,
		InputMint:          onchain.USDC,
		OutputMint:         onchain.SOL,
		AmountHuman:        "50",
		TargetPriceUSD:     120,
		OnchainOrderPubkey: "OrdReconcileExp11111111111111111111111111111",
		ExpiresAt:          time.Now().UTC().Add(-10 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.evaluateSolanaTriggers(ctx, ts); err == nil {
		t.Fatal("missing active page was not reported")
	}
	pending, err := ts.ListSolanaTriggers(ctx, w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range pending {
		if (row.ID == trFill.ID || row.ID == trCan.ID) && row.Status != trade.TriggerStatusActive {
			t.Fatal("incomplete snapshot applied a terminal receipt")
		}
	}
	failActive = false
	var dca []trade.SolanaTrigger
	for _, key := range []string{"dca-close", "dca-partial"} {
		row, err := ts.CreateSolanaTrigger(ctx, trade.CreateSolanaTriggerRequest{WalletID: w.ID, Kind: trade.TriggerKindDCA, Engine: trade.TriggerEngineOnchainJupRecurring, InputMint: onchain.USDC, OutputMint: onchain.SOL, AmountHuman: "50", TotalSlices: 3, IntervalSeconds: 3600, OnchainOrderPubkey: key})
		if err != nil {
			t.Fatal(err)
		}
		dca = append(dca, row)
	}
	if _, err := s.evaluateSolanaTriggers(ctx, ts); err != nil {
		t.Fatalf("evaluateSolanaTriggers: %v", err)
	}
	list, _ := ts.ListSolanaTriggers(ctx, w.ID, "")
	byID := map[string]trade.SolanaTrigger{}
	for _, item := range list {
		byID[item.ID] = item
	}
	if byID[trFill.ID].Status != trade.TriggerStatusFilled || byID[trFill.ID].LastTxSignature != "sig_jup_fill_1" {
		t.Fatalf("expected onchain trigger filled via reconcile, got %+v", byID[trFill.ID])
	}
	if byID[trCan.ID].Status != trade.TriggerStatusCancelled {
		t.Fatalf("expected onchain trigger cancelled via reconcile, got %+v", byID[trCan.ID])
	}
	if closed := byID[dca[0].ID]; closed.Status != trade.TriggerStatusCancelled || closed.LastTxSignature != "sig-dca-close" || byID[dca[1].ID].Status != trade.TriggerStatusActive {
		t.Fatal("recurring closure receipt or partial order lost")
	}
	if byID[trExp.ID].Status != trade.TriggerStatusActive {
		t.Fatalf("missing history must not establish on-chain expiry, got %+v", byID[trExp.ID])
	}
}

func TestPR5A2JupiterQuoteCUParsingTipDynamicSlippageALTsAndDecimals(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := fixtureStore(t)

	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeWallet(ctx, "Pro Swap Desk", custody.RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.AllowAnySwapToken = true
	pol.MaxSlippageBps = 2500
	if _, err := cs.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	var seenQuoteQuery string
	var seenSwapBody map[string]any
	return13ALTs := false

	// Build a ComputeBudget SetComputeUnitLimit(425_000) instruction.
	cuData := make([]byte, 5)
	cuData[0] = 2
	binary.LittleEndian.PutUint32(cuData[1:], 425_000)
	cuB64 := base64.StdEncoding.EncodeToString(cuData)

	alts13 := make([]string, 13)
	for i := range alts13 {
		pub, _, _ := ed25519.GenerateKey(nil)
		alts13[i] = onchain.Base58(pub)
	}

	s.providerFixture = false
	s.marketDataTransport = pr5a2RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/swap/v1/quote":
			seenQuoteQuery = r.URL.RawQuery
			return pr5a2JSONResponse(http.StatusOK, `{
				"inputMint":"`+onchain.SOL+`",
				"inAmount":"1000000000",
				"outputMint":"`+onchain.USDT+`",
				"outAmount":"180000000",
				"otherAmountThreshold":"162000000",
				"slippageBps":1000,
				"priceImpactPct":"0.01",
				"routePlan":[{"swapInfo":{"label":"Raydium"}}]
			}`), nil
		case "/swap/v1/swap-instructions":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &seenSwapBody)
			altSlice := []string{}
			if return13ALTs {
				altSlice = alts13
			}
			payload, _ := json.Marshal(map[string]any{
				"computeBudgetInstructions": []map[string]any{{
					"programId": onchain.Compute,
					"accounts":  []any{},
					"data":      cuB64,
				}},
				"setupInstructions":           []any{},
				"swapInstruction":             map[string]any{"programId": onchain.Jupiter, "accounts": []any{}, "data": "AAAA"},
				"addressLookupTableAddresses": altSlice,
			})
			return pr5a2JSONResponse(http.StatusOK, string(payload)), nil
		default:
			return pr5a2JSONResponse(http.StatusOK, `{}`), nil
		}
	})

	// Disable PrepareReview when testing Jupiter response fields directly (avoids full signer routeV2 tx construction here).
	res, err := s.solanaExecution().QuoteSwap(ctx, w.ID, JupiterSwapQuoteRequest{
		InputMint:       onchain.SOL,
		OutputMint:      onchain.USDT,
		AmountHuman:     "1",
		SlippageBps:     1000, // > 500 legacy ceiling, <= 2500 policy & safety ceiling!
		DynamicSlippage: true,
		MevProtectMode:  "jito_turbo",
		MevTipLamports:  250_000,
	})
	if err != nil {
		t.Fatalf("quoteJupiterSwap with 1000 bps + USDT + dynamicSlippage failed: %v", err)
	}
	if res.OutputSymbol != "USDT" || res.JupiterQuote == nil || res.JupiterQuote.ComputeUnits != 300_000 {
		t.Fatalf("expected USDT + default 300_000 CU when PrepareReview=false, got %+v", res)
	}
	if !strings.Contains(seenQuoteQuery, "dynamicSlippage=true") {
		t.Fatalf("expected dynamicSlippage=true in Jupiter quote query, got %q", seenQuoteQuery)
	}

	// Over-max MEV tip fails closed.
	if _, err := s.solanaExecution().QuoteSwap(ctx, w.ID, JupiterSwapQuoteRequest{
		InputMint:      onchain.SOL,
		OutputMint:     onchain.USDT,
		AmountHuman:    "1",
		SlippageBps:    500,
		MevProtectMode: "jito_turbo",
		MevTipLamports: onchain.MaxMEVTipLamports + 1,
	}); err == nil {
		t.Fatal("expected over-cap mevTipLamports to fail closed")
	}

	// Unknown mint decimals in non-fixture mode MUST fail closed (never default silently to 6).
	if _, err := s.solanaExecution().QuoteSwap(ctx, w.ID, JupiterSwapQuoteRequest{
		InputMint:   onchain.SOL,
		OutputMint:  "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin", // synthetic Serum program pubkey not in token registry
		AmountHuman: "1",
		SlippageBps: 100,
	}); err == nil || !strings.Contains(err.Error(), "resolve decimals") {
		t.Fatalf("expected unknown mint decimals to fail closed, got %v", err)
	}

	// Verify >12 ALTs fails explicitly instead of silently truncating to 4!
	return13ALTs = true
	// Note: custodyBackend checks ALT & instruction verification at PrepareReview, and resolveALTsViaCustody runs right before PrepareReview.
	if _, err := s.solanaExecution().QuoteSwap(ctx, w.ID, JupiterSwapQuoteRequest{
		InputMint:       onchain.SOL,
		OutputMint:      onchain.USDT,
		AmountHuman:     "1",
		SlippageBps:     1000,
		DynamicSlippage: true,
		PrepareReview:   true,
	}); err == nil || !strings.Contains(err.Error(), "address lookup tables (max 12)") {
		t.Fatalf("expected >12 ALTs to error explicitly without truncation, got %v", err)
	}
	if dyn, _ := seenSwapBody["dynamicSlippage"].(bool); !dyn {
		t.Fatalf("expected dynamicSlippage=true in swap-instructions POST body, got %+v", seenSwapBody)
	}

	// Direct unit check on extractComputeUnitLimit parsing ComputeBudget opcode 2 (425_000 CU).
	gotCU := tradeexec.ExtractComputeUnitLimit([]onchain.Instruction{{ProgramID: onchain.Compute, Data: cuB64}})
	if gotCU != 425_000 {
		t.Fatalf("extractComputeUnitLimit = %d, want 425000", gotCU)
	}
	_ = httptest.NewRecorder()
}

func createJupiterTriggerV1Order(t *testing.T, s *Store,
	ctx context.Context,
	w custody.WalletPublic,
	inMint, outMint string,
	inDec, outDec uint8,
	amountHuman string,
	targetPriceUSD float64,
	inPriceUSD float64,
	expiresAt int64,
) (string, error) {
	t.Helper()
	plan, err := s.solanaExecution().PrepareTrigger(ctx, w, inMint, outMint, inDec, outDec, amountHuman, targetPriceUSD, inPriceUSD, expiresAt)
	if err != nil {
		return "", err
	}
	if _, err = s.solanaExecution().ExecutePrepared(ctx, plan); err != nil {
		return "", err
	}
	return plan.Order, nil
}
