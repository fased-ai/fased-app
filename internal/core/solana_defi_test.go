package core

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func buildUnsignedDeFiTxForWallet(t *testing.T, ownerBase58 string, progIDs []string) string {
	t.Helper()
	ownerKey, err := onchain.Key(ownerBase58)
	if err != nil {
		t.Fatalf("owner key: %v", err)
	}
	var bh [32]byte
	bh[0] = 0x55
	bh[31] = 0xAA

	msg := make([]byte, 0, 256)
	msg = append(msg, 1, 0, byte(len(progIDs)))
	msg = append(msg, byte(1+len(progIDs)))
	msg = append(msg, ownerKey...)
	for _, id := range progIDs {
		k, kErr := onchain.Key(id)
		if kErr != nil {
			t.Fatalf("Key(%s): %v", id, kErr)
		}
		msg = append(msg, k...)
	}
	msg = append(msg, bh[:]...)
	msg = append(msg, byte(len(progIDs)))
	claimFee2Disc := []byte{0x70, 0xbf, 0x65, 0xab, 0x1c, 0x90, 0x7f, 0xbb, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	for i, id := range progIDs {
		data := []byte{2, 0x40, 0x0d, 0x03, 0x00} // ComputeBudget SetComputeUnitLimit
		if id == onchain.MeteoraDLMMProgram {
			data = claimFee2Disc
		}
		msg = append(msg, byte(i+1), 1, 0, byte(len(data)))
		msg = append(msg, data...)
	}
	pkt := make([]byte, 0, 1+64+len(msg))
	pkt = append(pkt, 1)
	pkt = append(pkt, make([]byte, 64)...)
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt)
}

func TestSolanaDeFiPrepareAndExecuteSignedFlow(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	token := claimFixture(t, srv.Store)
	csrf := csrfToken(token)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// Create a trading native wallet with SOL + swap/DeFi policy.
	cs, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	w, err := cs.CreateNativeWallet(t.Context(), "DeFi LP Trader", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	w, err = cs.UpdatePolicy(t.Context(), w.ID, custody.WalletPolicy{
		Role:         custody.RoleTrading,
		ApprovalMode: custody.ApprovalManualReview,
		Operations:   []string{"solana.nativeTransfer", "jupiter.swap", custody.DeFiOpDeposit, custody.DeFiOpWithdraw, custody.DeFiOpClaim, custody.DeFiOpStake, custody.DeFiOpSupply},
		Programs:     []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, custody.SolanaJupiterV6Program, onchain.MeteoraDLMMProgram},
		SOLCap: custody.AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 5_000_000_000,
			MaxDailyRaw: 20_000_000_000,
		},
		MaxDailyUSD:       50_000,
		AllowAnySwapToken: true,
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// 1. Prepare Meteora DLMM LP deposit in fixture rehearsal mode -> returns SimulationDiffCard preview & signs via ExecuteNativeReview.
	prepBody := `{"walletId":"` + w.ID + `","poolId":"meteora-sol-usdc-dlmm","action":"deposit_lp","amountHuman":"1.5","rangeWidthPct":10}`
	prepResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/solana/defi/action/prepare", prepBody, token, srv.URL, csrf)
	if prepResp.Code != 200 {
		t.Fatalf("POST /api/v1/solana/defi/action/prepare failed (%d): %s", prepResp.Code, prepResp.Body.String())
	}
	var out SolanaDeFiActionPrepareResponse
	if err := json.Unmarshal(prepResp.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode prepare response: %v", err)
	}
	if out.Review.ID == "" || out.Review.Operation != custody.DeFiOpDeposit || out.Review.SimPreview == nil || !out.Review.SimulationOK {
		t.Fatalf("unexpected DeFi review: %+v", out.Review)
	}
	if !strings.Contains(strings.Join(out.Review.SimPreview.Programs, ","), "Meteora DLMM") {
		t.Fatalf("expected Meteora DLMM in SimPreview programs, got %v", out.Review.SimPreview.Programs)
	}
	entry, err := cs.ExecuteNativeReview(t.Context(), w.ID, out.Review.ID, "owner:defi-lp")
	if err != nil || entry.State != custody.LedgerConfirmed {
		t.Fatalf("ExecuteNativeReview DeFi deposit failed: entry=%+v err=%v", entry, err)
	}

	// 2. Prepare direct rawUnsignedTxBase64 targeting Meteora DLMM -> accepted as direct_defi_tx.
	goodTx := buildUnsignedDeFiTxForWallet(t, w.PublicKey, []string{onchain.Compute, onchain.MeteoraDLMMProgram})
	directReq, _ := json.Marshal(SolanaDeFiActionPrepareRequest{
		WalletID:            w.ID,
		PoolID:              "meteora-sol-usdc-dlmm",
		Action:              "claim_fees",
		AmountHuman:         "0",
		RawUnsignedTxBase64: goodTx,
	})
	directResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/solana/defi/action/prepare", string(directReq), token, srv.URL, csrf)
	if directResp.Code != 200 {
		t.Fatalf("direct_defi_tx prepare failed (%d): %s", directResp.Code, directResp.Body.String())
	}
	var directOut SolanaDeFiActionPrepareResponse
	if err := json.Unmarshal(directResp.Body.Bytes(), &directOut); err != nil || directOut.ExecutionPath != "direct_defi_tx" {
		t.Fatalf("expected direct_defi_tx, got %+v err=%v", directOut, err)
	}

	// 3. Reject rawUnsignedTxBase64 containing an arbitrary non-allowlisted program.
	evilPub, _, _ := ed25519.GenerateKey(nil)
	badTx := buildUnsignedDeFiTxForWallet(t, w.PublicKey, []string{onchain.MeteoraDLMMProgram, onchain.Base58(evilPub)})
	badReq, _ := json.Marshal(SolanaDeFiActionPrepareRequest{
		WalletID:            w.ID,
		PoolID:              "meteora-sol-usdc-dlmm",
		Action:              "deposit_lp",
		AmountHuman:         "1",
		RawUnsignedTxBase64: badTx,
	})
	badResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/solana/defi/action/prepare", string(badReq), token, srv.URL, csrf)
	if badResp.Code != 403 {
		t.Fatalf("expected 403 policy rejection on disallowed program tx, got %d: %s", badResp.Code, badResp.Body.String())
	}
}
