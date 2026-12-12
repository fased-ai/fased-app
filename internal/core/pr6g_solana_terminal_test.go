package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPR6G_ResolveDefaultSolanaTrackMintAndDecimals(t *testing.T) {
	const bonkMint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"

	// SOL -> BONK must track BONK's USD price (not SOL's).
	tm, ts := resolveDefaultSolanaTrackMint(onchain.SOL, bonkMint, "SOL", "BONK")
	if tm != bonkMint || ts != "BONK" {
		t.Fatalf("expected SOL->BONK to track BONK, got %s (%s)", tm, ts)
	}
	// BONK -> SOL must also track BONK's USD price.
	tm, ts = resolveDefaultSolanaTrackMint(bonkMint, onchain.SOL, "BONK", "SOL")
	if tm != bonkMint || ts != "BONK" {
		t.Fatalf("expected BONK->SOL to track BONK, got %s (%s)", tm, ts)
	}
	// USDC -> SOL tracks SOL; SOL -> USDC tracks SOL.
	tm, ts = resolveDefaultSolanaTrackMint(onchain.USDC, onchain.SOL, "USDC", "SOL")
	if tm != onchain.SOL || ts != "SOL" {
		t.Fatalf("expected USDC->SOL to track SOL, got %s (%s)", tm, ts)
	}
	tm, ts = resolveDefaultSolanaTrackMint(onchain.SOL, onchain.USDC, "SOL", "USDC")
	if tm != onchain.SOL || ts != "SOL" {
		t.Fatalf("expected SOL->USDC to track SOL, got %s (%s)", tm, ts)
	}
}

func TestPR6G_SolanaTriggerValidationAndEscrowDeleteGuard(t *testing.T) {
	s := fixtureStore(t)

	svc, err := s.tradeService()
	if err != nil {
		t.Fatalf("tradeService: %v", err)
	}
	const bonkMint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"

	// 1. ValidateSolanaTriggerRequest rejects invalid on-chain kind BEFORE any escrow tx could broadcast.
	err = svc.ValidateSolanaTriggerRequest(context.Background(), trade.CreateSolanaTriggerRequest{
		WalletID:       "w1",
		Kind:           trade.TriggerKindTrailingStop,
		Engine:         trade.TriggerEngineOnchainJupV1,
		InputMint:      onchain.USDC,
		OutputMint:     bonkMint,
		AmountHuman:    "50",
		TrailBps:       200,
		TargetPriceUSD: 0.00002,
	})
	if err == nil || !strings.Contains(err.Error(), "simple limit orders") {
		t.Fatalf("expected pre-validation error for trailing_stop on Trigger V1, got %v", err)
	}

	// 2. Creating an active on-chain Trigger V1 record then trying to DELETE it directly must fail until cancelled.
	created, err := svc.CreateSolanaTrigger(context.Background(), trade.CreateSolanaTriggerRequest{
		WalletID:           "w1",
		Kind:               trade.TriggerKindLimit,
		Engine:             trade.TriggerEngineOnchainJupV1,
		InputMint:          onchain.USDC,
		InputSymbol:        "USDC",
		InputDecimals:      6,
		OutputMint:         bonkMint,
		OutputSymbol:       "BONK",
		OutputDecimals:     5,
		AmountHuman:        "50",
		TargetPriceUSD:     0.00002,
		OnchainOrderPubkey: "JupEscrowOrder11111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger: %v", err)
	}
	if err := svc.DeleteSolanaTrigger(context.Background(), created.ID); err == nil || !strings.Contains(err.Error(), "cancel active on-chain escrow") {
		t.Fatalf("expected active on-chain escrow delete guard, got %v", err)
	}
	if _, err := svc.CancelSolanaTrigger(context.Background(), created.ID); err != nil {
		t.Fatalf("CancelSolanaTrigger: %v", err)
	}
	if err := svc.DeleteSolanaTrigger(context.Background(), created.ID); err != nil {
		t.Fatalf("expected delete after cancel to succeed, got %v", err)
	}

	// 3. BONK 5-decimal ladder trigger slicing formats to <= 5 decimals (ParseHumanAmountToRaw safe).
	var executedAmt string
	ladder, err := svc.CreateSolanaTrigger(context.Background(), trade.CreateSolanaTriggerRequest{
		WalletID:       "w1",
		Kind:           trade.TriggerKindLadder,
		Engine:         trade.TriggerEngineLocal,
		InputMint:      bonkMint,
		InputSymbol:    "BONK",
		InputDecimals:  5,
		OutputMint:     onchain.USDC,
		OutputSymbol:   "USDC",
		OutputDecimals: 6,
		TrackMint:      bonkMint,
		AmountHuman:    "1000.12345",
		Direction:      "above",
		LadderRungs: []trade.TriggerRung{
			{TargetPriceUSD: 0.00003, AllocationPct: 33.33},
			{TargetPriceUSD: 0.00005, AllocationPct: 66.67},
		},
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger ladder: %v", err)
	}
	_, err = svc.EvaluateSolanaTriggers(context.Background(),
		func(ctx context.Context, mints []string) map[string]trade.SolanaPricePoint {
			return map[string]trade.SolanaPricePoint{
				bonkMint: {PriceUSD: 0.000035},
			}
		},
		func(ctx context.Context, tr trade.SolanaTrigger, leg, inMint, outMint, amountHuman string) (string, error) {
			if tr.ID == ladder.ID {
				executedAmt = amountHuman
			}
			return "sig-bonk-ladder", nil
		},
	)
	if err != nil {
		t.Fatalf("EvaluateSolanaTriggers: %v", err)
	}
	if executedAmt == "" {
		t.Fatal("expected ladder rung 1 to fire")
	}
	if _, err := custody.ParseHumanAmountToRaw(executedAmt, 5); err != nil {
		t.Fatalf("expected BONK 5-decimal sliced amount %q to parse cleanly with 5 decimals, got %v", executedAmt, err)
	}
}

func TestPR6G_SolanaAuditRugCheckFullReportAndIssuerFreeze(t *testing.T) {
	const testMint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"
	rcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/tokens/" + testMint + "/report":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"score": 1400,
				"score_normalised": 18,
				"creator": "DevCreator111111111111111111111111111111111",
				"creatorBalance": 25000,
				"token": {"supply": 1000000, "decimals": 5},
				"topHolders": [{"address": "H1", "pct": 9.5}, {"address": "H2", "pct": 7.2}],
				"markets": [{"lp": {"lpLockedPct": 96.4}}],
				"risks": []
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer rcSrv.Close()

	eng, err := soltokens.NewEngine(soltokens.Config{
		DataDir:         t.TempDir(),
		RugCheckBaseURL: rcSrv.URL + "/v1/tokens",
		HTTPTransport:   rcSrv.Client().Transport,
	})
	if err != nil {
		t.Fatalf("soltokens.NewEngine: %v", err)
	}
	defer eng.Close()

	audit := eng.AuditToken(context.Background(), testMint, nil, soltokens.AuditOptions{Fresh: true})
	if audit.RiskLevel != "safe" || audit.RiskScore != 18 {
		t.Fatalf("expected normalized RugCheck score 18 (safe), got score=%v level=%s", audit.RiskScore, audit.RiskLevel)
	}
	if audit.Top10HoldersPct == nil || *audit.Top10HoldersPct < 16.6 || *audit.Top10HoldersPct > 16.8 {
		t.Fatalf("expected Top10HoldersPct ~16.7%% from full /report, got %v", audit.Top10HoldersPct)
	}
	if audit.DevHoldingsPct == nil || *audit.DevHoldingsPct < 2.4 || *audit.DevHoldingsPct > 2.6 {
		t.Fatalf("expected DevHoldingsPct ~2.5%% from full /report, got %v", audit.DevHoldingsPct)
	}
	if audit.LPLockedPct == nil || *audit.LPLockedPct < 96.3 {
		t.Fatalf("expected LPLockedPct 96.4%% from markets, got %v", audit.LPLockedPct)
	}

	// Canonical USDC with issuer freeze authority must NOT escalate to "danger".
	usdcAudit := eng.AuditToken(context.Background(), onchain.USDC, nil, soltokens.AuditOptions{Fresh: true})
	if usdcAudit.RiskLevel == "danger" {
		t.Fatalf("expected canonical USDC not to be flagged danger, got %+v", usdcAudit)
	}
}

func TestPR6G_ParseGeckoTerminalTradesQuoteSideAndUniqueIDs(t *testing.T) {
	raw := []byte(`{"data":[
		{"id":"gt-1","attributes":{
			"block_timestamp":"2026-12-12T18:00:00Z",
			"tx_hash":"5txSigABC",
			"tx_from_address":"MakerWallet111111111111111111111111111111",
			"kind":"buy",
			"volume_in_usd":"2500.0",
			"from_token_amount":"10.0",
			"to_token_amount":"250000.0",
			"price_from_in_usd":"250.0",
			"price_to_in_usd":"0.01"
		}},
		{"id":"","attributes":{
			"block_timestamp":"2026-12-12T18:00:01Z",
			"tx_hash":"5txSigABC",
			"tx_from_address":"MakerWallet111111111111111111111111111111",
			"kind":"sell",
			"volume_in_usd":"500.0",
			"from_token_amount":"50000.0",
			"to_token_amount":"2.0",
			"price_from_in_usd":"0.01",
			"price_to_in_usd":"250.0"
		}}
	]}`)

	baseTicks, err := marketdata.ParseGeckoTerminalTradesForSide(raw, "PoolAddr1", "base", 20)
	if err != nil || len(baseTicks) != 2 {
		t.Fatalf("base parse failed: len=%d err=%v", len(baseTicks), err)
	}
	if baseTicks[0].Side != "buy" || baseTicks[0].Price != 0.01 || baseTicks[0].TxHash != "5txSigABC" || baseTicks[0].PoolAddress != "PoolAddr1" {
		t.Fatalf("unexpected base tick[0]: %+v", baseTicks[0])
	}
	if baseTicks[0].ID == baseTicks[1].ID {
		t.Fatalf("expected unique IDs for same-tx hops, got %q", baseTicks[0].ID)
	}

	// Viewing the quote side flips buy->sell and reads quote price ($250) and size (10).
	quoteTicks, err := marketdata.ParseGeckoTerminalTradesForSide(raw, "PoolAddr1", "quote", 20)
	if err != nil || len(quoteTicks) != 2 {
		t.Fatalf("quote parse failed: len=%d err=%v", len(quoteTicks), err)
	}
	if quoteTicks[0].Side != "sell" || quoteTicks[0].Price != 250.0 || quoteTicks[0].Size != 10.0 {
		t.Fatalf("expected quote-side flip sell @ 250 sz 10, got %+v", quoteTicks[0])
	}
}
