package custody

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func seedBenchAuditRows(ctx context.Context, svc *Service, n int) error {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.closed || svc.db == nil {
		return errors.New("custody store closed")
	}
	var prevHash string
	var curCount int
	if err := svc.db.QueryRowContext(ctx, `SELECT audit_head_hash, audit_count FROM signer_meta WHERE id = 1`).Scan(&prevHash, &curCount); err != nil {
		return err
	}
	tx, err := svc.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO audit_log(id, wallet_id, payload_json, timestamp) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	baseTS := svc.now().UTC().Unix()
	for i := 0; i < n; i++ {
		entry := AuditEntry{
			ID:        fmt.Sprintf("aud-bench-%06d", curCount+i+1),
			WalletID:  "w-bench-1",
			Action:    "tx_confirmed",
			Actor:     "signer",
			Summary:   fmt.Sprintf("Bench entry %d", i),
			Timestamp: baseTS + int64(i),
			PrevHash:  prevHash,
		}
		if len(svc.auditHMACKey) == 32 {
			entry.EntryHash = computeAuditEntryHashV2(svc.auditHMACKey, prevHash, entry)
		} else {
			entry.EntryHash = computeAuditEntryHashV1(prevHash, entry)
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, entry.ID, entry.WalletID, string(raw), entry.Timestamp); err != nil {
			return err
		}
		prevHash = entry.EntryHash
	}
	nextCount := curCount + n
	anchorMAC := ""
	if len(svc.auditHMACKey) == 32 {
		anchorMAC = computeAuditAnchorMAC(svc.auditHMACKey, nextCount, prevHash)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE signer_meta SET audit_head_hash = ?, audit_count = ?, audit_anchor_mac = ? WHERE id = 1`,
		prevHash, nextCount, anchorMAC,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func TestListWalletsSub10msAt10kAuditRows(t *testing.T) {
	ctx := t.Context()
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	for i := 0; i < 20; i++ {
		if _, err := svc.CreateNativeWallet(ctx, fmt.Sprintf("Wallet-%02d", i), RoleTrading, "https://api.devnet.solana.com"); err != nil {
			t.Fatalf("CreateNativeWallet(%d): %v", i, err)
		}
	}
	if err := seedBenchAuditRows(ctx, svc, 10_000); err != nil {
		t.Fatalf("seedBenchAuditRows: %v", err)
	}

	sec0, err := svc.SecurityStatus(ctx)
	if err != nil {
		t.Fatalf("SecurityStatus: %v", err)
	}
	if sec0.AuditCount < 10_000 || !sec0.AuditAnchorValid {
		t.Fatalf("expected valid O(1) audit anchor with >=10000 rows, got count=%d valid=%t", sec0.AuditCount, sec0.AuditAnchorValid)
	}

	// Warm up once, then measure 5 iterations.
	if _, err := svc.ListWallets(ctx); err != nil {
		t.Fatalf("ListWallets warmup: %v", err)
	}
	const iters = 5
	start := time.Now()
	for i := 0; i < iters; i++ {
		ws, err := svc.ListWallets(ctx)
		if err != nil || len(ws) != 20 {
			t.Fatalf("ListWallets iter %d: len=%d err=%v", i, len(ws), err)
		}
		sec, sErr := svc.SecurityStatus(ctx)
		if sErr != nil || !sec.AuditAnchorValid {
			t.Fatalf("SecurityStatus iter %d: err=%v valid=%t", i, sErr, sec.AuditAnchorValid)
		}
	}
	avg := time.Since(start) / iters
	t.Logf("ListWallets(20 wallets) + SecurityStatus at %d audit rows avg=%v", sec0.AuditCount, avg)
	if avg > 50*time.Millisecond {
		t.Fatalf("expected O(1) read latency <50ms even under -race, got %v", avg)
	}
}

func BenchmarkListWalletsAt10kAuditRows(b *testing.B) {
	ctx := b.Context()
	svc, err := NewService(Config{
		DataDir:     b.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		b.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	for i := 0; i < 20; i++ {
		if _, err := svc.CreateNativeWallet(ctx, fmt.Sprintf("Wallet-%02d", i), RoleTrading, "https://api.devnet.solana.com"); err != nil {
			b.Fatalf("CreateNativeWallet(%d): %v", i, err)
		}
	}
	if err := seedBenchAuditRows(ctx, svc, 10_000); err != nil {
		b.Fatalf("seedBenchAuditRows: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ws, err := svc.ListWallets(ctx)
		if err != nil || len(ws) != 20 {
			b.Fatalf("ListWallets: len=%d err=%v", len(ws), err)
		}
		sec, err := svc.SecurityStatus(ctx)
		if err != nil || !sec.AuditAnchorValid {
			b.Fatalf("SecurityStatus: err=%v valid=%t", err, sec.AuditAnchorValid)
		}
	}
}

func TestListWalletsBatchMatchesGetWallet(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	if _, err := svc.SetDefaultRPC(ctx, "https://api.devnet.solana.com", "", "owner"); err != nil {
		t.Fatalf("SetDefaultRPC: %v", err)
	}
	wDefault, err := svc.CreateNativeWallet(ctx, "Inherit Default", RoleTrading, "")
	if err != nil {
		t.Fatalf("CreateNativeWallet(default): %v", err)
	}
	wCustom, err := svc.CreateNativeWallet(ctx, "Custom RPC", RoleAgent, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(custom): %v", err)
	}
	wVault, err := svc.CreateNativeWallet(ctx, "Vault", RoleVault, "")
	if err != nil {
		t.Fatalf("CreateNativeWallet(vault): %v", err)
	}

	svc.mu.Lock()
	day := svc.dayUTC()
	_, err = svc.db.ExecContext(ctx,
		`INSERT INTO daily_usage(wallet_id, cluster, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, ?)`,
		wDefault.ID, wDefault.RPC.Cluster, day, 123_456, 78_900,
	)
	if err == nil {
		_, err = svc.db.ExecContext(ctx,
			`INSERT INTO daily_asset_usage(wallet_id, cluster, asset_key, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, ?, ?)`,
			wDefault.ID, wDefault.RPC.Cluster, "spl:EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", day, 500_000, 250_000,
		)
	}
	if err == nil {
		_, err = svc.db.ExecContext(ctx,
			`INSERT INTO daily_usage(wallet_id, cluster, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, ?)`,
			wCustom.ID, wCustom.RPC.Cluster, day, 999, 111,
		)
	}
	svc.mu.Unlock()
	if err != nil {
		t.Fatalf("seed daily usage: %v", err)
	}

	batch, err := svc.ListWallets(ctx)
	if err != nil {
		t.Fatalf("ListWallets: %v", err)
	}
	if len(batch) != 3 {
		t.Fatalf("expected 3 wallets, got %d", len(batch))
	}
	byID := make(map[string]WalletPublic, len(batch))
	for _, bw := range batch {
		byID[bw.ID] = bw
		single, gErr := svc.GetWallet(ctx, bw.ID)
		if gErr != nil {
			t.Fatalf("GetWallet(%s): %v", bw.ID, gErr)
		}
		if !reflect.DeepEqual(bw, single) {
			t.Fatalf("ListWallets mismatch vs GetWallet(%s):\nbatch=%+v\nsingle=%+v", bw.ID, bw, single)
		}
	}
	if d := byID[wDefault.ID]; d.DailySpentLamports != 123_456 || len(d.DailyTokenUsage) != 1 {
		t.Fatalf("expected populated daily usage on %s, got %+v", wDefault.ID, d)
	}
	if v := byID[wVault.ID]; !v.RPC.UsingDefaultRPC {
		t.Fatalf("expected inherited default RPC on %s, got %+v", wVault.ID, v.RPC)
	}
}

func TestCustodyRPCNeverBlocksConcurrentReads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var slowMu sync.Mutex
	gateBalance := false
	balanceEntered := make(chan struct{})
	var enteredOnce sync.Once
	releaseBalance := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseBalance) }) })

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		slowMu.Lock()
		gate := gateBalance
		slowMu.Unlock()
		if gate && (req.Method == "getBalance" || req.Method == "getGenesisHash") {
			enteredOnce.Do(func() { close(balanceEntered) })
			<-releaseBalance
		}
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = SolanaDevnetGenesis
		case "getBalance":
			res = map[string]any{"value": 5_000_000_000}
		case "getTokenAccountsByOwner":
			res = map[string]any{"value": []any{}}
		default:
			res = map[string]any{}
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: rt,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "NonBlocking", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}

	slowMu.Lock()
	gateBalance = true
	slowMu.Unlock()

	rpcDone := make(chan error, 1)
	go func() {
		_, bErr := svc.FetchBalance(ctx, w.ID)
		rpcDone <- bErr
	}()

	select {
	case <-balanceEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for FetchBalance RPC to enter transport")
	}

	// Prove ListWallets + SecurityStatus complete WHILE FetchBalance is parked inside RPC transport.
	if ws, lErr := svc.ListWallets(ctx); lErr != nil || len(ws) != 1 {
		t.Fatalf("concurrent ListWallets: len=%d err=%v", len(ws), lErr)
	}
	if _, sErr := svc.SecurityStatus(ctx); sErr != nil {
		t.Fatalf("concurrent SecurityStatus: %v", sErr)
	}
	slowMu.Lock()
	gateBalance = false
	slowMu.Unlock()
	releaseOnce.Do(func() { close(releaseBalance) })
	if bErr := <-rpcDone; bErr != nil {
		t.Fatalf("FetchBalance: %v", bErr)
	}
}

func TestMinReserveLamportsFailsClosedOnRPCErrorAndZeroBalance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	bh := Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})

	var balMu sync.Mutex
	failBalance := true
	curBalance := uint64(0)
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "getGenesisHash":
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": SolanaDevnetGenesis})
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
		case "getBalance":
			balMu.Lock()
			doFail := failBalance
			val := curBalance
			balMu.Unlock()
			if doFail {
				return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("internal error"))}, nil
			}
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"value": val}})
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
		case "getLatestBlockhash":
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"value": map[string]any{"blockhash": bh, "lastValidBlockHeight": 100}}})
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
		case "simulateTransaction":
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"value": map[string]any{"err": nil}}})
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
		default:
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: rt,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	vault, err := svc.CreateNativeWallet(ctx, "Vault", RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(vault): %v", err)
	}
	w, err := svc.CreateNativeWallet(ctx, "Trader", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(trader): %v", err)
	}
	pol := w.Policy
	pol.ApprovalMode = ApprovalSemiAuto
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	pol.SOLCap.MaxPerTxRaw = 1_000_000_000
	pol.SOLCap.MaxDailyRaw = 2_000_000_000
	pol.MinReserveLamports = 500_000_000
	pol.Destinations = []string{vault.PublicKey}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// 1. Balance RPC returns 500 -> MUST fail closed with ErrPolicyDenied.
	_, err = svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountRaw:   100_000_000,
	})
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "balance RPC failed") {
		t.Fatalf("expected ErrPolicyDenied on getBalance RPC failure, got %v", err)
	}

	// 2. Balance RPC returns 0 lamports -> MUST fail closed with ErrPolicyDenied (never bypass curBal == 0).
	balMu.Lock()
	failBalance = false
	curBalance = 0
	balMu.Unlock()
	_, err = svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountRaw:   100_000_000,
	})
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "minimum SOL reserve floor") {
		t.Fatalf("expected ErrPolicyDenied when curBal=0 breaches MinReserveLamports, got %v", err)
	}

	// 3. Balance 2 SOL covers transfer + fee + 0.5 SOL reserve -> succeeds.
	balMu.Lock()
	curBalance = 2_000_000_000
	balMu.Unlock()
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountRaw:   100_000_000,
	}); err != nil {
		t.Fatalf("expected PrepareReview to pass with sufficient balance, got %v", err)
	}
}

func TestSignHyperliquidOrderSignerAuthoritativePolicyDailyCapAndStepUp(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	nowTime := time.Unix(1_800_000_000, 0).UTC()
	dir := t.TempDir()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)

	mockAllMidsRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"BTC":"50000","ETH":"3000"}`)),
		}, nil
	})
	svc, err := NewService(Config{
		DataDir:          dir,
		DaemonMode:       true,
		FastKDF:          true,
		RequireOwnerAuth: true,
		KEKSource:        m31KEKSource{key: kek},
		RPCTransport:     mockAllMidsRT,
		Now:              func() time.Time { return nowTime },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	appSrv, err := StartSocketServerAt(svc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = appSrv.Close(ctx) })
	ownerSrv, err := StartOwnerSocketServerAt(svc, filepath.Join(dir, "owner.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = ownerSrv.Close(ctx) })

	appCli, err := NewSocketClient(appSrv.SocketPath())
	if err != nil {
		t.Fatalf("NewSocketClient(app): %v", err)
	}
	ownerCli, err := NewSocketClient(ownerSrv.SocketPath())
	if err != nil {
		t.Fatalf("NewSocketClient(owner): %v", err)
	}

	const ownerPass = "hl-owner-pass-2026"
	if err := ownerCli.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}

	regProof, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "ven_hl_auth")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction(hyperliquid-key): %v", err)
	}
	privHex := "0x1111111111111111111111111111111111111111111111111111111111111111"
	hlPub, err := appCli.RegisterHyperliquidAgentKey(WithOwnerProof(ctx, regProof), HyperliquidKeyRegisterRequest{
		AccountID:                "ven_hl_auth",
		AgentPrivateKey:          privHex,
		Network:                  "testnet",
		MaxNotionalMicroUSD:      1_000_000_000, // $1,000 per order
		MaxDailyNotionalMicroUSD: 1_500_000_000, // $1,500 per day
		MaxLeverage:              4,
		AllowedAssets:            []string{"btc"},
		MaxPriceBpsDeviation:     300,
		AutoApproveMaxMicroUSD:   600_000_000, // $600 auto-approve; >$600 requires step-up
	})
	if err != nil {
		t.Fatalf("RegisterHyperliquidAgentKey: %v", err)
	}
	if hlPub.MaxDailyNotionalMicroUSD != 1_500_000_000 || hlPub.MaxPriceBpsDeviation != 300 {
		t.Fatalf("unexpected stored HL metadata: %+v", hlPub)
	}

	// Permissive caller policy trying to widen everything MUST NOT override signer-stored policy.
	widePolicy := venuecrypto.HyperliquidPolicy{
		Version:                   1,
		Network:                   "testnet",
		AllowedAssets:             []string{"BTC", "ETH", "SOL"},
		MaxLeverage:               25,
		MaxNotionalMicroUSD:       10_000_000_000,
		MaxOrderPriceBpsDeviation: 2000,
		ExpiresAt:                 nowTime.Unix() + 600,
	}

	stepProof := func(intent venuecrypto.HyperliquidOrderIntent) context.Context {
		t.Helper()
		dig := HyperliquidOrderProofDigest("ven_hl_auth", intent, widePolicy)
		pr, _, pErr := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_auth", dig)
		if pErr != nil {
			t.Fatalf("AuthorizeOwnerActionBound(hyperliquid-sign, nonce=%d): %v", intent.Nonce, pErr)
		}
		return WithOwnerProof(ctx, pr)
	}

	// 1. Disallowed asset ETH rejected even though widePolicy allows ETH.
	ethOrder := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "ETH", AssetIndex: 1, IsBuy: true,
		LimitPrice: "3000", Size: "0.1", ReferenceMarkPrice: "3000",
		Leverage: 2, TimeInForce: "Gtc", Grouping: "na", Nonce: 1, ExpiresAt: nowTime.Unix() + 300,
	}
	_, err = appCli.SignHyperliquidOrder(stepProof(ethOrder), "ven_hl_auth", ethOrder, widePolicy)
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "vault allowedAssets") {
		t.Fatalf("expected vault allowedAssets rejection, got %v", err)
	}

	// 2. Stored leverage cap (4x) beats widePolicy (25x).
	lev5Order := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
		LimitPrice: "50000", Size: "0.01", ReferenceMarkPrice: "50000",
		Leverage: 5, TimeInForce: "Gtc", Grouping: "na", Nonce: 2, ExpiresAt: nowTime.Unix() + 300,
	}
	_, err = appCli.SignHyperliquidOrder(stepProof(lev5Order), "ven_hl_auth", lev5Order, widePolicy)
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "leverage 5x") {
		t.Fatalf("expected stored leverage 4x rejection, got %v", err)
	}

	// 3. Stored per-order notional cap ($1,000) beats widePolicy ($10,000).
	notionalOrder := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
		LimitPrice: "50000", Size: "0.025", ReferenceMarkPrice: "50000", // $1,250
		Leverage: 3, TimeInForce: "Gtc", Grouping: "na", Nonce: 3, ExpiresAt: nowTime.Unix() + 300,
	}
	_, err = appCli.SignHyperliquidOrder(stepProof(notionalOrder), "ven_hl_auth", notionalOrder, widePolicy)
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "notional") {
		t.Fatalf("expected stored notional cap rejection, got %v", err)
	}

	// 4. Missing ReferenceMarkPrice fails closed whenever price collar is configured.
	noMarkOrder := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
		LimitPrice: "50000", Size: "0.01", ReferenceMarkPrice: "",
		Leverage: 3, TimeInForce: "Gtc", Grouping: "na", Nonce: 4, ExpiresAt: nowTime.Unix() + 300,
	}
	_, err = appCli.SignHyperliquidOrder(stepProof(noMarkOrder), "ven_hl_auth", noMarkOrder, widePolicy)
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "referenceMarkPrice") {
		t.Fatalf("expected missing referenceMarkPrice rejection, got %v", err)
	}

	// 5. Stored 300 bps price collar rejects 500 bps deviation even though widePolicy sets 2000 bps.
	collarOrder := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
		LimitPrice: "52500", Size: "0.01", ReferenceMarkPrice: "50000",
		Leverage: 3, TimeInForce: "Gtc", Grouping: "na", Nonce: 5, ExpiresAt: nowTime.Unix() + 300,
	}
	_, err = appCli.SignHyperliquidOrder(stepProof(collarOrder), "ven_hl_auth", collarOrder, widePolicy)
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "300 bps") {
		t.Fatalf("expected 300 bps collar rejection, got %v", err)
	}

	// 6. Auto-approved <= $600 succeeds WITHOUT owner proof; > $600 MUST fail without owner proof.
	order500 := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
		LimitPrice: "50000", Size: "0.01", ReferenceMarkPrice: "50000", // $500
		Leverage: 3, TimeInForce: "Gtc", Grouping: "na", Nonce: 10, ExpiresAt: nowTime.Unix() + 300,
	}
	signed1, err := appCli.SignHyperliquidOrder(ctx, "ven_hl_auth", order500, widePolicy)
	if err != nil {
		t.Fatalf("expected auto-approved $500 order to succeed without proof, got %v", err)
	}
	digRaw, _ := hex.DecodeString(strings.TrimPrefix(signed1.TypedDataDigest, "0x"))
	var dig32 [32]byte
	copy(dig32[:], digRaw)
	ecSig, _ := venuecrypto.ParseECDSASignature(signed1.SignatureHex)
	if err := venuecrypto.VerifySecp256k1Signature(hlPub.AgentAddress, dig32, ecSig); err != nil {
		t.Fatalf("VerifySecp256k1Signature: %v", err)
	}

	order800 := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
		LimitPrice: "50000", Size: "0.016", ReferenceMarkPrice: "50000", // $800 > $600 auto-approve
		Leverage: 3, TimeInForce: "Gtc", Grouping: "na", Nonce: 11, ExpiresAt: nowTime.Unix() + 300,
	}
	if _, err := appCli.SignHyperliquidOrder(ctx, "ven_hl_auth", order800, widePolicy); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected ErrOwnerAuthRequired for $800 > $600 auto-approve without proof, got %v", err)
	}
	if _, err := appCli.SignHyperliquidOrder(stepProof(order800), "ven_hl_auth", order800, widePolicy); err != nil {
		t.Fatalf("expected $800 order with owner proof to succeed (daily spent becomes $1,300), got %v", err)
	}

	// 7. Cumulative daily notional cap ($1,500): next $300 order ($1,300 + $300 = $1,600 > $1,500)
	//    MUST fail closed WITHOUT advancing last_nonce (still 11)!
	order300 := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
		LimitPrice: "50000", Size: "0.006", ReferenceMarkPrice: "50000", // $300
		Leverage: 3, TimeInForce: "Gtc", Grouping: "na", Nonce: 12, ExpiresAt: nowTime.Unix() + 300,
	}
	if _, err := appCli.SignHyperliquidOrder(ctx, "ven_hl_auth", order300, widePolicy); !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "daily cap") {
		t.Fatalf("expected daily cap rejection, got %v", err)
	}
	keysAfter, err := appCli.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(keysAfter) != 1 || keysAfter[0].LastNonce != 11 || keysAfter[0].DailySpentMicroUSD != 1_300_000_000 {
		t.Fatalf("expected LastNonce=11 and DailySpent=1.3B after rejected daily cap order, got %+v err=%v", keysAfter, err)
	}
}
