package custody

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestPR5A2MEVRebroadcastFailsClosedAndPollsStatus(t *testing.T) {
	t.Parallel()
	cfg := onchain.RebroadcastConfig{
		MaxAttempts:  2,
		Sleep:        defaultBroadcastSleep,
		InitialDelay: time.Millisecond,
	}

	// 1. Rebroadcast fails closed as LedgerUnknown when Jito returns HTTP 502 (never falls back to public RPC
	//    and holds cap reservation until independent witness reconciliation confirms non-inclusion).
	var rpcHits []string
	failRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rpcHits = append(rpcHits, r.URL.String())
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"error":"jito congested"}`)),
		}, nil
	})
	sig, state, err := sendSignedRPCTxWithRebroadcast(
		t.Context(), failRT,
		"https://mainnet.helius-rpc.com", "", "mainnet-beta", "jito_turbo",
		"expSig", "11111111111111111111111111111111", 500, []byte{1, 2, 3}, cfg,
	)
	if err == nil || sig != "expSig" || state != LedgerUnknown {
		t.Fatalf("expected fail-closed LedgerUnknown without fallback on MEV 502, got sig=%q state=%q err=%v", sig, state, err)
	}
	for _, u := range rpcHits {
		if strings.Contains(u, "mainnet.helius-rpc.com") {
			t.Fatalf("MEV rejection leaked to public RPC %s", u)
		}
	}

	// 2. MEV accept polls getSignatureStatuses to LedgerConfirmed.
	confirmRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.String(), "block-engine.jito.wtf") {
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"sig_mev_ok"}`), nil
		}
		return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[{"confirmationStatus":"confirmed","err":null}]}}`), nil
	})
	sig, state, err = sendSignedRPCTxWithRebroadcast(
		t.Context(), confirmRT,
		"https://mainnet.helius-rpc.com", "", "mainnet-beta", "jito_turbo",
		"sig_mev_ok", "11111111111111111111111111111111", 500, []byte{1, 2, 3}, cfg,
	)
	if err != nil || sig != "sig_mev_ok" || state != LedgerConfirmed {
		t.Fatalf("expected LedgerConfirmed from MEV status polling, got sig=%q state=%q err=%v", sig, state, err)
	}

	// 3. MEV accept reports LedgerUnknown when uncorroborated primary RPC reports an instruction error
	//    (so cap release MUST go through independent witness reconciliation).
	failedOnchainRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.String(), "sender.helius-rpc.com") {
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"sig_mev_err"}`), nil
		}
		return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[{"confirmationStatus":"confirmed","err":{"InstructionError":[0,"Custom"]}}]}}`), nil
	})
	sig, state, err = sendSignedRPCTxWithRebroadcast(
		t.Context(), failedOnchainRT,
		"https://mainnet.helius-rpc.com", "", "mainnet-beta", "helius_sender",
		"sig_mev_err", "11111111111111111111111111111111", 500, []byte{1, 2, 3}, cfg,
	)
	if err == nil || sig != "sig_mev_err" || state != LedgerUnknown {
		t.Fatalf("expected LedgerUnknown from uncorroborated on-chain err poll, got sig=%q state=%q err=%v", sig, state, err)
	}

	// 4. Deterministic -32002 preflight rejection from Jito breaks immediately without retrying and returns LedgerFailed hint.
	var detHits int
	detRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		detHits++
		return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"Transaction simulation failed: insufficient funds"}}`), nil
	})
	_, state, err = sendSignedRPCTxWithRebroadcast(
		t.Context(), detRT,
		"https://mainnet.helius-rpc.com", "", "mainnet-beta", "jito_turbo",
		"expSigDet", "11111111111111111111111111111111", 500, []byte{1, 2, 3}, cfg,
	)
	if err == nil || state != LedgerFailed || detHits != 1 {
		t.Fatalf("expected deterministic preflight rejection without retry, got hits=%d state=%q err=%v", detHits, state, err)
	}
}

func TestPR5A2JupiterSwapAutoPriorityFeeAnd300kCU(t *testing.T) {
	t.Parallel()
	bh := Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})
	genesis := "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d"
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		switch {
		case strings.Contains(body, `"getGenesisHash"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"`+genesis+`"}`), nil
		case strings.Contains(body, `"getVersion"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"solana-core":"2.0.0"}}`), nil
		case strings.Contains(body, `"getSlot"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":100}`), nil
		case strings.Contains(body, `"getLatestBlockhash"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"blockhash":"`+bh+`","lastValidBlockHeight":200}}}`), nil
		case strings.Contains(body, `"getPriorityFeeEstimate"`):
			// >50_000 mining cap: 200_000 micro-lamports/CU allowed by swap cap up to MaxFeeLamports.
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"priorityFeeEstimate":200000}}`), nil
		case strings.Contains(body, `"getRecentPrioritizationFees"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":[{"prioritizationFee":200000}]}`), nil
		case strings.Contains(body, `"simulateTransaction"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"err":null}}}`), nil
		default:
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
		}
	})
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, RPCTransport: rt})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(t.Context(), "Swap Fee Desk", RoleTrading, "https://mainnet.helius-rpc.com/?api-key=k")
	if err != nil {
		t.Fatal(err)
	}
	// Enable allowAnySwapToken so quote passes output allowlist.
	pol := w.Policy
	pol.AllowAnySwapToken = true
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap"}
	pol.Programs = []string{SolanaSystemProgram, SolanaTokenProgram, SolanaToken2022, onchain.AssociatedToken, SolanaJupiterV6Program, onchain.Compute}
	pol.SOLCap.MaxPerTxRaw = 1_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	pol.MaxDailyUSD = 1000
	if _, err := svc.UpdatePolicy(t.Context(), w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	poolPub, _, _ := ed25519.GenerateKey(rand.Reader)
	srcATA, _ := onchain.TokenAccount(w.PublicKey, onchain.SOL)
	dstATA, _ := onchain.TokenAccount(w.PublicKey, onchain.USDC)
	swapData := make([]byte, 39)
	copy(swapData[:8], []byte{187, 100, 250, 204, 49, 196, 175, 20})
	binary.LittleEndian.PutUint64(swapData[8:], 20_000_000)
	binary.LittleEndian.PutUint64(swapData[16:], 3_000_000)
	binary.LittleEndian.PutUint16(swapData[24:], 50)
	binary.LittleEndian.PutUint32(swapData[30:], 1)
	quote := onchain.Quote{
		Version:        onchain.Version,
		Owner:          w.PublicKey,
		InputMint:      onchain.SOL,
		OutputMint:     onchain.USDC,
		Amount:         "20000000",
		Output:         "3000000",
		MinimumOutput:  "2985000",
		SlippageBPS:    50,
		MaxFeeLamports: 100_000, // At 300k CU, maxMicro = (100_000-5_000)*1e6/300_000 = 316_666 >= 200_000
		Instructions: []onchain.Instruction{{
			ProgramID: SolanaJupiterV6Program,
			Accounts: []onchain.Meta{
				{Pubkey: w.PublicKey, IsSigner: true, IsWritable: true},
				{Pubkey: srcATA, IsWritable: true},
				{Pubkey: dstATA, IsWritable: true},
				{Pubkey: onchain.SOL},
				{Pubkey: onchain.USDC},
				{Pubkey: SolanaTokenProgram},
				{Pubkey: SolanaTokenProgram},
				{Pubkey: SolanaJupiterV6Program},
				{Pubkey: onchain.EventAuthority},
				{Pubkey: SolanaJupiterV6Program},
				{Pubkey: Base58Encode(poolPub), IsWritable: true},
			},
			Data: base64.StdEncoding.EncodeToString(swapData),
		}},
	}
	rev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "jupiter.swap",
		OutputMint:   onchain.USDC,
		AmountRaw:    20_000_000,
		JupiterQuote: &quote,
	})
	if err != nil {
		t.Fatalf("PrepareReview jupiter.swap failed: %v", err)
	}
	msgBytes, err := base64.StdEncoding.DecodeString(rev.UnsignedMsgBase64)
	if err != nil {
		t.Fatal(err)
	}
	// Verify 300_000 SetComputeUnitLimit (opcode 2) and 200_000 SetComputeUnitPrice (opcode 3) exist in message bytes!
	wantCU := make([]byte, 5)
	wantCU[0] = 2
	binary.LittleEndian.PutUint32(wantCU[1:], 300_000)
	wantPrice := make([]byte, 9)
	wantPrice[0] = 3
	binary.LittleEndian.PutUint64(wantPrice[1:], 200_000)
	if !bytes.Contains(msgBytes, wantCU) {
		t.Fatalf("expected 300_000 SetComputeUnitLimit in swap message")
	}
	if !bytes.Contains(msgBytes, wantPrice) {
		t.Fatalf("expected 200_000 micro-lamport priority fee (>50k mining cap) in swap message")
	}
}
