package custody

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

type sprint4BRT func(*http.Request) (*http.Response, error)

func (f sprint4BRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonRPCResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestSprint4BBroadcastFallbackAndBoundedRebroadcast(t *testing.T) {
	t.Parallel()

	zeroSleep := onchain.RebroadcastConfig{
		MaxAttempts:  3,
		InitialDelay: time.Millisecond,
		MaxDelay:     time.Millisecond,
		Sleep:        func(context.Context, time.Duration) error { return nil },
	}
	pkt := []byte{1, 2, 3, 4}

	t.Run("PrimaryTransientFailsOverImmediatelyToFallback", func(t *testing.T) {
		var primaryHits, fallbackHits atomic.Int32
		rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "primary") {
				primaryHits.Add(1)
				return jsonRPCResp(http.StatusServiceUnavailable, `{"error":"unavailable"}`), nil
			}
			fallbackHits.Add(1)
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"SigFallbackOK"}`), nil
		})
		sig, hint, err := sendSignedRPCTxWithRebroadcast(
			t.Context(), rt,
			"https://primary.rpc.example", "https://fallback.rpc.example",
			"devnet", "", "SigExpected", "11111111111111111111111111111111", 500, pkt, zeroSleep,
		)
		if err != nil || sig != "SigFallbackOK" || hint != LedgerBroadcast {
			t.Fatalf("expected immediate fallback success, got sig=%q hint=%q err=%v", sig, hint, err)
		}
		if primaryHits.Load() != 1 || fallbackHits.Load() != 1 {
			t.Fatalf("expected 1 primary + 1 fallback hit, got primary=%d fallback=%d", primaryHits.Load(), fallbackHits.Load())
		}
	})

	t.Run("DeterministicPreflightRejectionShortCircuitsToFailed", func(t *testing.T) {
		var primaryHits, fallbackHits atomic.Int32
		rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "primary") {
				primaryHits.Add(1)
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"Transaction simulation failed: insufficient funds"}}`), nil
			}
			fallbackHits.Add(1)
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"ShouldNotReach"}`), nil
		})
		_, hint, err := sendSignedRPCTxWithRebroadcast(
			t.Context(), rt,
			"https://primary.rpc.example", "https://fallback.rpc.example",
			"devnet", "", "SigExpected", "11111111111111111111111111111111", 500, pkt, zeroSleep,
		)
		if err == nil || hint != LedgerFailed {
			t.Fatalf("expected deterministic preflight LedgerFailed, got hint=%q err=%v", hint, err)
		}
		if primaryHits.Load() != 1 || fallbackHits.Load() != 0 {
			t.Fatalf("expected short-circuit without fallback, got primary=%d fallback=%d", primaryHits.Load(), fallbackHits.Load())
		}
	})

	t.Run("Attempt2ShortCircuitsWhenAlreadyConfirmedOnChain", func(t *testing.T) {
		var sendHits atomic.Int32
		rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(raw, &req)
			switch req.Method {
			case "sendTransaction":
				sendHits.Add(1)
				return jsonRPCResp(http.StatusServiceUnavailable, `{"error":"timeout"}`), nil
			case "getSignatureStatuses":
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[{"confirmationStatus":"confirmed","err":null}]}}`), nil
			default:
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":100}`), nil
			}
		})
		sig, hint, err := sendSignedRPCTxWithRebroadcast(
			t.Context(), rt,
			"https://primary.rpc.example", "",
			"devnet", "", "SigConfirmed", "11111111111111111111111111111111", 500, pkt, zeroSleep,
		)
		if err != nil || sig != "SigConfirmed" || hint != LedgerConfirmed {
			t.Fatalf("expected LedgerConfirmed short-circuit, got sig=%q hint=%q err=%v", sig, hint, err)
		}
		if sendHits.Load() != 1 {
			t.Fatalf("expected no duplicate sendTransaction after confirmation check, got %d", sendHits.Load())
		}
	})

	t.Run("Attempt2ShortCircuitsWhenBlockhashExpired", func(t *testing.T) {
		var sendHits atomic.Int32
		rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(raw, &req)
			switch req.Method {
			case "sendTransaction":
				sendHits.Add(1)
				return jsonRPCResp(http.StatusServiceUnavailable, `{"error":"503"}`), nil
			case "getSignatureStatuses":
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[null]}}`), nil
			case "getBlockHeight":
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":999}`), nil
			case "isBlockhashValid":
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":false}}`), nil
			default:
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
			}
		})
		_, hint, err := sendSignedRPCTxWithRebroadcast(
			t.Context(), rt,
			"https://primary.rpc.example", "",
			"devnet", "", "SigExpired", "11111111111111111111111111111111", 500, pkt, zeroSleep,
		)
		if err == nil || hint != LedgerUnknown {
			t.Fatalf("expected LedgerUnknown (awaiting witness reconcile) on expired blockhash, got hint=%q err=%v", hint, err)
		}
		if sendHits.Load() != 1 {
			t.Fatalf("expected no rebroadcast after expiry, got %d", sendHits.Load())
		}
	})

	t.Run("RebroadcastSucceedsOnAttempt2AfterBlockhashNotFoundLag", func(t *testing.T) {
		var sendHits atomic.Int32
		rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(raw, &req)
			switch req.Method {
			case "sendTransaction":
				n := sendHits.Add(1)
				if n <= 2 {
					return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"Transaction simulation failed: Blockhash not found"}}`), nil
				}
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"SigRetryOK"}`), nil
			case "getSignatureStatuses":
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[null]}}`), nil
			case "getBlockHeight":
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":400}`), nil
			default:
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
			}
		})
		sig, hint, err := sendSignedRPCTxWithRebroadcast(
			t.Context(), rt,
			"https://primary.rpc.example", "https://fallback.rpc.example",
			"devnet", "", "SigRetryOK", "11111111111111111111111111111111", 500, pkt, zeroSleep,
		)
		if err != nil || sig != "SigRetryOK" || hint != LedgerBroadcast {
			t.Fatalf("expected rebroadcast success on attempt 2, got sig=%q hint=%q err=%v", sig, hint, err)
		}
		if sendHits.Load() != 3 {
			t.Fatalf("expected 3 sendTransaction calls (att1 primary+fallback, att2 fallback), got %d", sendHits.Load())
		}
	})
}

func TestSprint4BLiveSOLValuationReplacesHardcoded250(t *testing.T) {
	t.Parallel()

	// 1. Explicit SOLPriceUSD callback drives live USD valuation on native transfers and rejects caller under-reporting.
	livePrice := 120.0
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
		SOLPriceUSD: func(context.Context) float64 { return livePrice },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(t.Context(), "Priced Trader", RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	dest, err := svc.CreateNativeWallet(t.Context(), "Vault Dest", RoleVault, OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{SolanaComputeBudget, SolanaSystemProgram}
	pol.Destinations = []string{dest.PublicKey}
	pol.SOLCap.MaxPerTxRaw = 5_000_000_000
	pol.SOLCap.MaxDailyRaw = 10_000_000_000
	w, err = svc.UpdatePolicy(t.Context(), w.ID, pol, true, pol.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	rev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "solana.nativeTransfer",
		Destination:  dest.PublicKey,
		AmountRaw:    1_000_000_000, // 1 SOL
		EstimatedUSD: 1.0,           // Attacker under-report attempt MUST be ignored
	})
	if err != nil {
		t.Fatal(err)
	}
	if rev.EstimatedUSD != 120.0 {
		t.Fatalf("expected live SOLPriceUSD $120.00 (ignoring $1 under-report), got $%.2f", rev.EstimatedUSD)
	}

	// 2. Helius DAS 5m cache drives live SOL valuation even when SOLPriceUSD callback is nil.
	rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "getGenesisHash":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"`+SolanaDevnetGenesis+`"}`), nil
		case "getSlot":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":1000}`), nil
		case "getAssetsByOwner":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"nativeBalance":{"lamports":2000000000,"price_per_sol":142.5,"total_price":285.0},"items":[]}}`), nil
		case "getLatestBlockhash":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"blockhash":"`+Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})+`","lastValidBlockHeight":2000}}}`), nil
		case "getRecentPrioritizationFees":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":[]}`), nil
		case "simulateTransaction":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"err":null}}}`), nil
		default:
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
		}
	})
	svcDAS, err := NewService(Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: rt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svcDAS.Close()

	wDAS, err := svcDAS.CreateNativeWallet(t.Context(), "DAS Trader", RoleTrading, "https://devnet.helius-rpc.com/?api-key=test")
	if err != nil {
		t.Fatal(err)
	}
	destDAS, err := svcDAS.CreateNativeWallet(t.Context(), "DAS Dest", RoleVault, "https://devnet.helius-rpc.com/?api-key=test")
	if err != nil {
		t.Fatal(err)
	}
	polD := wDAS.Policy
	polD.Operations = []string{"solana.nativeTransfer"}
	polD.Programs = []string{SolanaComputeBudget, SolanaSystemProgram}
	polD.Destinations = []string{destDAS.PublicKey}
	polD.SOLCap.MaxPerTxRaw = 5_000_000_000
	polD.SOLCap.MaxDailyRaw = 10_000_000_000
	wDAS, err = svcDAS.UpdatePolicy(t.Context(), wDAS.ID, polD, true, polD.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	// Before DAS balance fetch, offline conservative fallback is $250/SOL.
	if got := svcDAS.effectiveSOLPriceUSD(t.Context()); got != 250.0 {
		t.Fatalf("expected offline ceiling $250.00 before DAS fetch, got %.2f", got)
	}
	bal, err := svcDAS.FetchBalance(t.Context(), wDAS.ID)
	if err != nil || bal.SOLPriceUSD != 142.5 {
		t.Fatalf("expected DAS SOLPriceUSD=142.5, got %+v err=%v", bal, err)
	}
	revDAS, err := svcDAS.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:    wDAS.ID,
		Operation:   "solana.nativeTransfer",
		Destination: destDAS.PublicKey,
		AmountRaw:   1_000_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if revDAS.EstimatedUSD != 142.5 {
		t.Fatalf("expected DAS-cached SOL valuation $142.50, got $%.2f", revDAS.EstimatedUSD)
	}
}

func TestSprint4BCreateNativeWalletClusterSLIP10AndSocketIPC(t *testing.T) {
	t.Parallel()

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	sock, err := StartSocketServer(svc)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close(context.Background())

	client, err := NewSocketClient(sock.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	rootID, wallets, err := client.CreateNativeWalletCluster(t.Context(), "MM Desk", 3, RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWalletCluster over IPC failed: %v", err)
	}
	if rootID == "" || len(wallets) != 3 {
		t.Fatalf("expected non-empty rootID and 3 wallets, got rootID=%q len=%d", rootID, len(wallets))
	}

	// Unseal the stored master seed in signer DB and verify every child pubkey matches SLIP-0010 m/44'/501'/i'/0'!
	var nonce, ct []byte
	if err := svc.db.QueryRowContext(t.Context(), `SELECT seed_nonce, seed_ciphertext FROM hd_roots WHERE id = ?`, rootID).Scan(&nonce, &ct); err != nil {
		t.Fatalf("hd_roots missing root %s: %v", rootID, err)
	}
	masterSeed, err := svc.openBytes("custody-hd-root:"+rootID, nonce, ct)
	if err != nil {
		t.Fatalf("open hd root seed: %v", err)
	}
	defer clear(masterSeed)

	for i, w := range wallets {
		wantPath := FormatSolanaDerivationPath(uint32(i))
		if w.HDRootID != rootID || w.DerivationPath != wantPath {
			t.Fatalf("wallet %d metadata mismatch: root=%q path=%q want root=%q path=%q", i, w.HDRootID, w.DerivationPath, rootID, wantPath)
		}
		derived, dErr := DeriveSLIP10Ed25519(masterSeed, SolanaDerivationPath(uint32(i)))
		if dErr != nil {
			t.Fatal(dErr)
		}
		pub, priv := derived.Ed25519KeyPair()
		clear(priv)
		derived.Clear()
		if gotPub := Base58Encode(pub); gotPub != w.PublicKey {
			t.Fatalf("wallet %d pubkey %s does not match SLIP-0010 derived pubkey %s", i, w.PublicKey, gotPub)
		}
	}
}

func TestSprint4BPaginatedLedgerAndHistoryIPC(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var seenBeforeCursors []string
	rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "getGenesisHash":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"`+SolanaDevnetGenesis+`"}`), nil
		case "getSlot":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":500}`), nil
		case "getSignaturesForAddress":
			var cfg map[string]any
			if len(req.Params) > 1 {
				_ = json.Unmarshal(req.Params[1], &cfg)
			}
			before, _ := cfg["before"].(string)
			mu.Lock()
			seenBeforeCursors = append(seenBeforeCursors, before)
			mu.Unlock()
			if before == "" {
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":[{"signature":"SigPage1A","slot":102,"blockTime":1700000102,"err":null},{"signature":"SigPage1B","slot":101,"blockTime":1700000101,"err":null}]}`), nil
			}
			if before == "SigPage1B" {
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":[{"signature":"SigPage2A","slot":100,"blockTime":1700000100,"err":null}]}`), nil
			}
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":[]}`), nil
		case "getTransaction":
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"slot":100,"blockTime":1700000100,"meta":{"err":null,"fee":5000,"preBalances":[1000],"postBalances":[2000],"preTokenBalances":[],"postTokenBalances":[]},"transaction":{"message":{"accountKeys":[]}}}}`), nil
		default:
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
		}
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: rt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(t.Context(), "Tax Wallet", RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}

	// Insert 65 confirmed ledger entries including same-second timestamps to test exact cursor pagination.
	for i := 0; i < 65; i++ {
		ts := int64(1700000000 + (i / 3))
		entry := LedgerEntry{
			ID:          "led-" + string(rune('a'+(i/26))) + string(rune('a'+(i%26))),
			ReviewID:    "rev-" + string(rune('a'+(i%26))),
			WalletID:    w.ID,
			Cluster:     "devnet",
			Operation:   "solana.nativeTransfer",
			Asset:       "SOL",
			AmountRaw:   1_000_000,
			AmountHuman: "0.001",
			State:       LedgerConfirmed,
			TxSignature: "TxSig" + string(rune('A'+(i/26))) + string(rune('A'+(i%26))),
			CreatedAt:   ts,
			UpdatedAt:   ts,
		}
		b, _ := json.Marshal(entry)
		if _, err := svc.db.ExecContext(t.Context(),
			`INSERT INTO ledger (id, review_id, wallet_id, cluster, state, payload_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.ID, entry.ReviewID, entry.WalletID, entry.Cluster, entry.State, string(b), entry.CreatedAt, entry.UpdatedAt,
		); err != nil {
			t.Fatal(err)
		}
	}

	sock, err := StartSocketServer(svc)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close(context.Background())

	client, err := NewSocketClient(sock.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// Paginate all 65 entries with page size 25 over Unix socket.
	var all []LedgerEntry
	var beforeTS int64
	var beforeID string
	for {
		page, err := client.ListLedgerEntries(t.Context(), w.ID, 25, beforeTS, beforeID)
		if err != nil {
			t.Fatalf("ListLedgerEntries failed: %v", err)
		}
		if len(page) == 0 {
			break
		}
		all = append(all, page...)
		if len(page) < 25 {
			break
		}
		last := page[len(page)-1]
		beforeTS = last.CreatedAt
		beforeID = last.ID
	}
	if len(all) != 65 {
		t.Fatalf("expected all 65 ledger entries across pages, got %d", len(all))
	}
	seenIDs := make(map[string]bool, len(all))
	for _, e := range all {
		if seenIDs[e.ID] {
			t.Fatalf("duplicate ledger entry %s across pagination pages", e.ID)
		}
		seenIDs[e.ID] = true
	}

	if _, err := svc.db.ExecContext(t.Context(), `UPDATE ledger SET payload_json = '{' WHERE id = ?`, all[1].ID); err != nil {
		t.Fatal(err)
	}
	if page, err := client.ListLedgerEntries(t.Context(), w.ID, 25, 0, ""); err == nil || len(page) != 0 {
		t.Errorf("corrupt ledger looked like end of history: %d rows, %v", len(page), err)
	}

	// Verify FetchWalletHistoryPage forwards beforeSig cursor cleanly over IPC.
	p1, err := client.FetchWalletHistoryPage(t.Context(), w.ID, 2, "")
	if err != nil || len(p1) != 2 || p1[1].Signature != "SigPage1B" {
		t.Fatalf("unexpected history page 1: %+v err=%v", p1, err)
	}
	p2, err := client.FetchWalletHistoryPage(t.Context(), w.ID, 2, p1[1].Signature)
	if err != nil || len(p2) != 1 || p2[0].Signature != "SigPage2A" {
		t.Fatalf("unexpected history page 2: %+v err=%v", p2, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenBeforeCursors) != 2 || seenBeforeCursors[0] != "" || seenBeforeCursors[1] != "SigPage1B" {
		t.Fatalf("unexpected getSignaturesForAddress before cursors: %+v", seenBeforeCursors)
	}
}
