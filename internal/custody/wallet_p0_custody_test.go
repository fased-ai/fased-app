package custody

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestFetchClosableTokenAccountsAndPrivacyRecordsOnMockRPC(t *testing.T) {
	t.Parallel()
	var sawShowZeroTrue bool

	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		var respBody string
		switch req.Method {
		case "getGenesisHash":
			respBody = `{"jsonrpc":"2.0","id":1,"result":"EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG"}`
		case "getSlot":
			respBody = `{"jsonrpc":"2.0","id":1,"result":12345}`
		case "getAssetsByOwner":
			if strings.Contains(string(req.Params), `"showZeroBalance":true`) {
				sawShowZeroTrue = true
			}
			respBody = `{"jsonrpc":"2.0","id":1,"result":{
				"nativeBalance":{"lamports":500000000,"price_per_sol":150,"total_price":75},
				"items":[
					{"id":"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v","interface":"FungibleToken","token_info":{"symbol":"USDC","balance":1000000,"decimals":6,"token_program":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"}},
					{"id":"DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263","interface":"FungibleToken","token_info":{"symbol":"BONK","balance":0,"decimals":5,"token_program":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"}},
					{"id":"XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp","interface":"FungibleToken","token_info":{"symbol":"AAPLx","balance":0,"decimals":8,"token_program":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb"}}
				]
			}}`
		default:
			respBody = `{"jsonrpc":"2.0","id":1,"result":{}}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(respBody)),
		}, nil
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FixtureMode:  true,
		RPCTransport: transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(t.Context(), "Live RPC Desk", RoleTrading, "https://devnet.helius-rpc.com/?api-key=secret-test-key")
	if err != nil {
		t.Fatal(err)
	}

	// Normal FetchBalance must still strip zero-balance ATAs.
	bal, err := svc.FetchBalance(t.Context(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bal.Tokens) != 1 || bal.Tokens[0].Symbol != "USDC" {
		t.Fatalf("expected FetchBalance to return only non-zero USDC, got %+v", bal.Tokens)
	}

	// FetchClosableTokenAccounts must set showZeroBalance:true and return both empty SPL & Token-2022 ATAs!
	closable, err := svc.FetchClosableTokenAccounts(t.Context(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sawShowZeroTrue {
		t.Fatal("expected FetchClosableTokenAccounts to query DAS with showZeroBalance:true")
	}
	zeroCount := 0
	for _, tok := range closable {
		if tok.AmountRaw == 0 {
			zeroCount++
		}
	}
	if zeroCount != 2 {
		t.Fatalf("expected 2 empty ATAs (SPL + Token-2022), got %d (%+v)", zeroCount, closable)
	}
}

func TestToken2022ManualSendBatchOpsAndPanicEvacuateToVault(t *testing.T) {
	t.Parallel()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	trader, err := svc.CreateNativeWallet(t.Context(), "Hot Trader", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	vault, err := svc.CreateNativeWallet(t.Context(), "Cold Vault", RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	peer1, _ := svc.CreateNativeWallet(t.Context(), "Cluster 1", RoleTrading, "https://api.devnet.solana.com")
	peer2, _ := svc.CreateNativeWallet(t.Context(), "Cluster 2", RoleTrading, "https://api.devnet.solana.com")

	pol := trader.Policy
	pol.ApprovalMode = ApprovalBoundedAuto
	pol.AllowAnySwapToken = true
	pol.MaxDailyUSD = 1000
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	pol.SOLCap.MaxPerTxRaw = 2_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	if _, err := svc.UpdatePolicy(t.Context(), trader.ID, pol, true, trader.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	// 1. Token-2022 manual send to an owned wallet succeeds WITHOUT manual TokenCaps or Destinations entry!
	t22Rev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.splTransferChecked",
		Destination:   vault.PublicKey,
		Mint:          "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp", // AAPLx Token-2022
		TokenProgram:  "token-2022",
		Decimals:      8,
		AmountHuman:   "1.5",
		CreateDestATA: true,
	})
	if err != nil || !t22Rev.SimulationOK {
		t.Fatalf("Token-2022 manual send failed: rev=%+v err=%v", t22Rev, err)
	}
	if _, err := svc.ExecuteNativeReview(t.Context(), trader.ID, t22Rev.ID, "owner"); err != nil {
		t.Fatalf("Token-2022 execute failed: %v", err)
	}

	// 2. Multi-target batchNativeTransfer packs 2 targets in 1 tx cleanly!
	batchRev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:  trader.ID,
		Operation: "solana.batchNativeTransfer",
		BatchTransfers: []BatchTransferInput{
			{Destination: peer1.PublicKey, AmountRaw: 100_000_000},
			{Destination: peer2.PublicKey, AmountRaw: 200_000_000},
		},
	})
	if err != nil || batchRev.AmountRaw != 300_000_000 {
		t.Fatalf("batchNativeTransfer failed: rev=%+v err=%v", batchRev, err)
	}
	if _, err := svc.ExecuteNativeReview(t.Context(), trader.ID, batchRev.ID, "owner"); err != nil {
		t.Fatalf("batchNativeTransfer execute failed: %v", err)
	}

	// 3. Multi-ATA batchCloseTokenAccount closes SPL + Token-2022 in 1 tx with 0 SOL debit!
	closeRev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:    trader.ID,
		Operation:   "solana.batchCloseTokenAccount",
		Destination: vault.PublicKey,
		BatchCloseAccounts: []BatchCloseInput{
			{Mint: onchain.USDC, TokenProgram: "spl-token"},
			{Mint: "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp", TokenProgram: "token-2022"},
		},
	})
	if err != nil {
		t.Fatalf("batchCloseTokenAccount failed: %v", err)
	}
	if _, err := svc.ExecuteNativeReview(t.Context(), trader.ID, closeRev.ID, "owner"); err != nil {
		t.Fatalf("batchCloseTokenAccount execute failed: %v", err)
	}

	// A duplicate after reopening must not reserve or broadcast a second transfer.
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc = reopened
	if _, err := svc.ExecuteNativeReview(t.Context(), trader.ID, batchRev.ID, "owner"); err == nil {
		t.Fatal("duplicate batch accepted after restart")
	}
	_, ledger, _, err := svc.ListActivity(t.Context(), trader.ID)
	if err != nil {
		t.Fatal(err)
	}
	matches := 0
	for _, row := range ledger {
		if row.ReviewID == batchRev.ID && row.State == LedgerConfirmed {
			matches++
		}
	}
	if matches != 1 || len(ledger) != 3 {
		t.Fatalf("duplicate retry: %d matched in %d rows", matches, len(ledger))
	}

	// A global freeze applies even to an owned vault destination.
	if _, err := svc.SetGlobalFreeze(t.Context(), true, "test panic freeze", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.nativeTransfer",
		Destination:   peer1.PublicKey, // NOT a Vault!
		AmountRaw:     100_000_000,
		PanicEvacuate: true,
	}); err == nil {
		t.Fatal("expected PanicEvacuate to non-Vault wallet under global freeze to be denied")
	}
	_, err = svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.nativeTransfer",
		Destination:   vault.PublicKey, // Owned RoleVault!
		AmountRaw:     10_000_000_000,
		PanicEvacuate: true,
	})
	if err == nil {
		t.Fatal("retired evacuation bypassed global freeze")
	}
}

// Stage 3 RPC Regression Guard (fased-rpc-testing-and-overuse-guide.md):
// 1. Repeat FetchBalance and FetchWalletHistory within TTL return cached results (0 extra RPC calls).
// 2. After history TTL expires, already-seen confirmed signatures incur 0 extra getTransaction calls.
// 3. ReconcileWalletPending batches N signatures into 1 getSignatureStatuses call (searchTransactionHistory=false).
// 4. estimatePriorityFeeRPC returning 0 from primary does NOT trigger FallbackURL.
// 5. HTTP 429 on primary Helius DAS produces <= 3 upstream attempts (no same-host amplification storm).
func TestCustodyRPCBudgetCachesBatchReconcileFeeAnd429(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var mu sync.Mutex
	counts := map[string]int{}
	var fallbackFeeCalls atomic.Int64
	var sawSearchHistoryTrue atomic.Bool
	var lastSigBatchLen atomic.Int64
	var force429 atomic.Bool

	nowSec := atomic.Int64{}
	nowSec.Store(1796068800)

	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		mu.Lock()
		counts[req.Method]++
		mu.Unlock()

		if force429.Load() && req.Method != "getGenesisHash" && req.Method != "getSlot" {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Content-Type": {"application/json"}, "Retry-After": {"1"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":429,"message":"rate limited"}}`)),
			}, nil
		}

		if strings.Contains(r.URL.Host, "fallback") && req.Method == "getRecentPrioritizationFees" {
			fallbackFeeCalls.Add(1)
		}

		var body string
		switch req.Method {
		case "getGenesisHash":
			body = `{"jsonrpc":"2.0","id":1,"result":"` + SolanaDevnetGenesis + `"}`
		case "getSlot":
			body = `{"jsonrpc":"2.0","id":1,"result":12345}`
		case "getAssetsByOwner":
			body = `{"jsonrpc":"2.0","id":1,"result":{"nativeBalance":{"lamports":900000000,"price_per_sol":150,"total_price":135},"items":[]}}`
		case "getSignaturesForAddress":
			body = `{"jsonrpc":"2.0","id":1,"result":[{"signature":"5SigCached1111111111111111111111111111111111111111111111111111111111111111111111111111","slot":100,"err":null,"blockTime":1796068700}]}`
		case "getTransaction":
			body = `{"jsonrpc":"2.0","id":1,"result":{"slot":100,"blockTime":1796068700,"meta":{"err":null,"fee":5000,"preBalances":[1000000000],"postBalances":[999995000],"preTokenBalances":[],"postTokenBalances":[]},"transaction":{"message":{"accountKeys":[]}}}}`
		case "getSignatureStatuses":
			var p []json.RawMessage
			_ = json.Unmarshal(req.Params, &p)
			var sigs []string
			if len(p) > 0 {
				_ = json.Unmarshal(p[0], &sigs)
			}
			lastSigBatchLen.Store(int64(len(sigs)))
			if len(p) > 1 && strings.Contains(string(p[1]), `"searchTransactionHistory":true`) {
				sawSearchHistoryTrue.Store(true)
			}
			vals := make([]any, len(sigs))
			for i := range sigs {
				vals[i] = map[string]any{"confirmationStatus": "confirmed", "err": nil}
			}
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"value": vals}})
			body = string(b)
		case "getRecentPrioritizationFees":
			body = `{"jsonrpc":"2.0","id":1,"result":[{"prioritizationFee":0},{"prioritizationFee":0}]}`
		case "getLatestBlockhash":
			body = `{"jsonrpc":"2.0","id":1,"result":{"value":{"blockhash":"` + SolanaDevnetGenesis + `","lastValidBlockHeight":999999}}}`
		case "simulateTransaction":
			body = `{"jsonrpc":"2.0","id":1,"result":{"value":{"err":null,"unitsConsumed":5000}}}`
		default:
			body = `{"jsonrpc":"2.0","id":1,"result":{}}`
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FixtureMode:  true,
		FastKDF:      true,
		RPCTransport: tr,
		Now:          func() time.Time { return time.Unix(nowSec.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "Budget Desk", RoleTrading, "https://devnet.helius-rpc.com/?api-key=test-p0")
	if err != nil {
		t.Fatal(err)
	}
	w, err = svc.SetWalletRPC(ctx, w.ID, "https://devnet.helius-rpc.com/?api-key=test-p0", "https://fallback.rpc.example", "owner")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Repeat FetchBalance within 20s TTL -> 0 extra DAS calls!
	mu.Lock()
	clear(counts)
	mu.Unlock()
	if _, err := svc.FetchBalance(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FetchBalance(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	dasCount := counts["getAssetsByOwner"]
	mu.Unlock()
	if dasCount != 1 {
		t.Fatalf("expected repeat FetchBalance within TTL to hit cache (want 1 DAS call, got %d)", dasCount)
	}

	// 2. Repeat FetchWalletHistory within 60s TTL -> 0 extra RPC calls!
	//    After 65s TTL expiry -> 1 getSignaturesForAddress, 0 extra getTransaction (immutable txBySig cache)!
	if _, err := svc.FetchWalletHistory(ctx, w.ID, 15); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FetchWalletHistory(ctx, w.ID, 15); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	sigCalls1 := counts["getSignaturesForAddress"]
	txCalls1 := counts["getTransaction"]
	mu.Unlock()
	if sigCalls1 != 1 || txCalls1 != 1 {
		t.Fatalf("expected cached FetchWalletHistory (want 1 sig + 1 tx, got sig=%d tx=%d)", sigCalls1, txCalls1)
	}
	nowSec.Add(65)
	if _, err := svc.FetchWalletHistory(ctx, w.ID, 15); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	txCalls2 := counts["getTransaction"]
	mu.Unlock()
	if txCalls2 != 1 {
		t.Fatalf("expected immutable txBySig cache to prevent repeat getTransaction (want 1, got %d)", txCalls2)
	}

	// 3. ReconcileWalletPending batches 3 pending entries into ONE 1-credit getSignatureStatuses call (searchTransactionHistory=false).
	for i := range 3 {
		id := "led-batch-" + string(rune('a'+i))
		entry := LedgerEntry{
			ID:          id,
			WalletID:    w.ID,
			ReviewID:    "rev-" + id,
			Operation:   "solana.nativeTransfer",
			State:       LedgerBroadcast,
			TxSignature: "5BatchSig" + string(rune('1'+i)) + strings.Repeat("A", 78),
			CreatedAt:   nowSec.Load() - 5,
			UpdatedAt:   nowSec.Load() - 5,
		}
		// Model pre-upgrade reviews without a separate USD reservation field.
		rev := WalletReview{ID: entry.ReviewID, WalletID: w.ID, Operation: entry.Operation, Status: ReviewStatusExecuted}
		raw, _ := json.Marshal(rev)
		if _, err := svc.db.ExecContext(ctx, `INSERT INTO reviews (id,wallet_id,status,payload_json,expires_at,created_at) VALUES (?,?,?,?,?,?)`,
			rev.ID, w.ID, rev.Status, string(raw), entry.CreatedAt+60, entry.CreatedAt); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(entry)
		if _, err := svc.db.ExecContext(ctx, `INSERT INTO ledger (id, wallet_id, review_id, state, payload_json, created_at, updated_at, cluster) VALUES (?, ?, ?, ?, ?, ?, ?, 'devnet')`,
			entry.ID, w.ID, entry.ReviewID, entry.State, string(b), entry.CreatedAt, entry.UpdatedAt); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	counts["getSignatureStatuses"] = 0
	mu.Unlock()
	recs, err := svc.ReconcileWalletPending(ctx, w.ID)
	if err != nil {
		t.Fatalf("ReconcileWalletPending failed: %v", err)
	}
	mu.Lock()
	statusCalls := counts["getSignatureStatuses"]
	mu.Unlock()
	if len(recs) != 3 || statusCalls != 1 || lastSigBatchLen.Load() != 3 || sawSearchHistoryTrue.Load() {
		t.Fatalf("expected 3 entries reconciled in 1 fast getSignatureStatuses batch (recs=%d calls=%d batchLen=%d searchHist=%v)",
			len(recs), statusCalls, lastSigBatchLen.Load(), sawSearchHistoryTrue.Load())
	}

	// 4. PrepareReview with uncongested primary priority fee (0) must NOT invoke FallbackURL!
	dest, err := svc.CreateNativeWallet(ctx, "Dest", RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.Operations = append(pol.Operations, "solana.nativeTransfer")
	pol.Programs = append(pol.Programs, SolanaSystemProgram, SolanaComputeBudget)
	pol.SOLCap.MaxPerTxRaw = 100_000_000
	pol.SOLCap.MaxDailyRaw = 500_000_000
	if _, err := svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	fallbackFeeCalls.Store(0)
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: dest.PublicKey,
		AmountRaw:   10_000_000,
	}); err != nil {
		t.Fatalf("PrepareReview failed: %v", err)
	}
	if got := fallbackFeeCalls.Load(); got != 0 {
		t.Fatalf("expected 0 fallback priority-fee calls when primary returned 0 uncongested, got %d", got)
	}

	// 5. HTTP 429 on primary Helius DAS (without fallback) must make <= 3 upstream attempts (no 12-24x amplification storm!).
	wNoFb, err := svc.CreateNativeWallet(ctx, "NoFB Desk", RoleTrading, "https://devnet.helius-rpc.com/?api-key=test-429")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	clear(counts)
	mu.Unlock()
	force429.Store(true)
	_, err = svc.FetchBalance(ctx, wNoFb.ID)
	force429.Store(false)
	if err == nil {
		t.Fatal("expected error when primary returns 429")
	}
	mu.Lock()
	total429Attempts := 0
	for _, n := range counts {
		total429Attempts += n
	}
	mu.Unlock()
	if total429Attempts > 3 {
		t.Fatalf("expected <= 3 upstream RPC attempts on 429 (anti-amplification), got %d (%+v)", total429Attempts, counts)
	}
}

func TestSocketClientQuotaEnforcementAndSQLiteTxCache(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var getTxCalls atomic.Int32
	var getSigCalls atomic.Int32
	const sharedSig = "5SharedTxSig111111111111111111111111111111111111111111111111111111111111111111111"
	var pkA, pkB string

	jsonResp := func(status int, body string) *http.Response {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}

	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "getGenesisHash":
			return jsonResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"`+SolanaDevnetGenesis+`"}`), nil
		case "getSlot":
			return jsonResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":200}`), nil
		case "getSignaturesForAddress":
			getSigCalls.Add(1)
			return jsonResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":[{"signature":"`+sharedSig+`","slot":199,"blockTime":1700001000,"err":null}]}`), nil
		case "getTransaction":
			getTxCalls.Add(1)
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"slot":199,"blockTime":1700001000,"meta":{"err":null,"fee":5000,"preBalances":[1000000000,500000000],"postBalances":[899995000,600000000],"preTokenBalances":[],"postTokenBalances":[]},"transaction":{"message":{"accountKeys":[%q,%q]}}}}`, pkA, pkB)
			return jsonResp(http.StatusOK, body), nil
		default:
			return jsonResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{}}`), nil
		}
	})

	dataDir := t.TempDir()
	sockPath := filepath.Join(t.TempDir(), "signer.sock")
	svc, err := NewService(Config{
		DataDir:             dataDir,
		FixtureMode:         true,
		FastKDF:             true,
		AllowInsecureDevKEK: true,
		RPCTransport:        tr,
	})
	if err != nil {
		t.Fatal(err)
	}
	wA, err := svc.CreateNativeWallet(ctx, "Wallet A", RoleTrading, "https://devnet.helius-rpc.com/?api-key=test-p2")
	if err != nil {
		t.Fatal(err)
	}
	wB, err := svc.CreateNativeWallet(ctx, "Wallet B", RoleTrading, "https://devnet.helius-rpc.com/?api-key=test-p2")
	if err != nil {
		t.Fatal(err)
	}
	pkA, pkB = wA.PublicKey, wB.PublicKey

	sockSrv, err := StartSocketServerAt(svc, sockPath, -1, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewSocketClient(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	var quotaDeny atomic.Bool
	client.SetRPCQuotaChecker(func(host, method string) error {
		if quotaDeny.Load() {
			return errors.New("Solana RPC quota exceeded")
		}
		return nil
	})

	// Quota deny blocks RPC IPC before touching daemon/RPC while local ListWallets still works.
	quotaDeny.Store(true)
	if _, err := client.FetchBalance(ctx, wA.ID); err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("expected SocketClient quota error on FetchBalance, got %v", err)
	}
	if _, err := client.FetchWalletHistory(ctx, wA.ID, 5); err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("expected SocketClient quota error on FetchWalletHistory, got %v", err)
	}
	if listed, err := client.ListWallets(ctx); err != nil || len(listed) != 2 {
		t.Fatalf("expected local ListWallets to bypass RPC quota guard, got len=%d err=%v", len(listed), err)
	}
	if getSigCalls.Load() != 0 {
		t.Fatalf("expected 0 RPC calls while quota denied, got %d", getSigCalls.Load())
	}

	// Same tx signature decoded independently for owner A ("out") and owner B ("in").
	quotaDeny.Store(false)
	histA, err := client.FetchWalletHistory(ctx, wA.ID, 5)
	if err != nil || len(histA) != 1 || histA[0].Direction != "out" {
		t.Fatalf("expected Wallet A direction=out, got %+v err=%v", histA, err)
	}
	histB, err := client.FetchWalletHistory(ctx, wB.ID, 5)
	if err != nil || len(histB) != 1 || histB[0].Direction != "in" {
		t.Fatalf("expected Wallet B direction=in without cache collision, got %+v err=%v", histB, err)
	}
	if getTxCalls.Load() != 2 {
		t.Fatalf("expected 2 per-owner getTransaction calls on cold SQLite tx_cache, got %d", getTxCalls.Load())
	}

	_ = client.Close()
	_ = sockSrv.Close(ctx)
	_ = svc.Close()

	// Reopen custody Service on same DataDir -> SQLite tx_cache must satisfy both owners with 0 getTransaction calls.
	getTxCalls.Store(0)
	svc2, err := NewService(Config{
		DataDir:             dataDir,
		FixtureMode:         true,
		FastKDF:             true,
		AllowInsecureDevKEK: true,
		RPCTransport:        tr,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	histA2, err := svc2.FetchWalletHistory(ctx, wA.ID, 5)
	if err != nil || len(histA2) != 1 || histA2[0].Direction != "out" {
		t.Fatalf("reopened Wallet A expected cached direction=out, got %+v err=%v", histA2, err)
	}
	histB2, err := svc2.FetchWalletHistory(ctx, wB.ID, 5)
	if err != nil || len(histB2) != 1 || histB2[0].Direction != "in" {
		t.Fatalf("reopened Wallet B expected cached direction=in, got %+v err=%v", histB2, err)
	}
	if getTxCalls.Load() != 0 {
		t.Fatalf("expected 0 getTransaction calls after restart via SQLite tx_cache, got %d", getTxCalls.Load())
	}
}

func TestCachedHistoryRejectsInvalidReceiptAfterRestart(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true, AllowInsecureDevKEK: true}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.CreateNativeWallet(t.Context(), "Cache", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	tx := OnchainTxRecord{Signature: "one", Cluster: "devnet", Status: "confirmed"}
	s.savePersistedTxCache(w.PublicKey, tx)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.savePersistedTxCache(w.PublicKey, OnchainTxRecord{Signature: "two", Cluster: "devnet", Status: "failed"})
	for _, bad := range []string{`{"signature":"other","status":"confirmed"}`, `{`, `{"signature":"one","status":"pending"}`} {
		if _, err := s.db.Exec("UPDATE tx_cache SET record_json=? WHERE owner_pubkey=? AND signature=?", bad, w.PublicKey, tx.Signature); err != nil {
			t.Fatal(err)
		}
		if _, ok := s.loadPersistedTxCache(w.PublicKey, tx.Signature); ok {
			t.Error("accepted invalid receipt in single read")
		}
		if rows, err := s.ListCachedWalletHistory(t.Context(), w.ID, 10); err == nil || len(rows) != 0 {
			t.Error("returned invalid or partial history")
		}
	}
	s.savePersistedTxCache(w.PublicKey, tx)
	if rows, err := s.ListCachedWalletHistory(t.Context(), w.ID, 10); err != nil || len(rows) != 2 {
		t.Fatal("cache recovery", rows, err)
	}
}
