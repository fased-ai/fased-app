package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestPRS1BSolanaPlatformFeeATAVerificationAndExoticFallback(t *testing.T) {
	pubT, _, _ := ed25519.GenerateKey(rand.Reader)
	treasury := custody.Base58Encode(pubT)
	t.Setenv("FASED_SOLANA_FEE_TREASURY", treasury)

	// 1. Exotic token-to-token pair (neither leg in wSOL/USDC/USDT/JitoSOL/mSOL) -> 0 bps fallback!
	exoticA, _, _ := ed25519.GenerateKey(rand.Reader)
	exoticB, _, _ := ed25519.GenerateKey(rand.Reader)
	exSched := onchain.EffectiveSolanaPlatformFee("mainnet-beta", custody.Base58Encode(exoticA), custody.Base58Encode(exoticB), onchain.Token, onchain.Token, onchain.FeeTierStandard)
	if exSched.Enabled || exSched.FeeBps != 0 {
		t.Fatalf("expected 0 bps fallback for exotic pair, got %+v", exSched)
	}

	// 2. Live RPC verification: detects actual on-chain Token-2022 mint owner and verifies initialized ATA!
	usdcPub, err := onchain.Key(onchain.USDC)
	if err != nil {
		t.Fatal(err)
	}
	treasPub, err := onchain.Key(treasury)
	if err != nil {
		t.Fatal(err)
	}
	t22USDCATA, err := onchain.TokenAccountForProgram(treasury, onchain.USDC, onchain.Token2022)
	if err != nil {
		t.Fatal(err)
	}

	makeMintAccount := func() string {
		b := make([]byte, 82)
		b[44] = 6 // decimals
		b[45] = 1 // is_initialized
		return base64.StdEncoding.EncodeToString(b)
	}
	makeATAAccount := func(mintBytes, ownerBytes []byte, state byte) string {
		b := make([]byte, 165)
		copy(b[0:32], mintBytes)
		copy(b[32:64], ownerBytes)
		b[108] = state
		return base64.StdEncoding.EncodeToString(b)
	}

	ataState := byte(1) // Initialized
	ataExists := true
	rpcRT := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		var rpcReq struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		_ = json.Unmarshal(body, &rpcReq)
		if rpcReq.Method == "getGenesisHash" {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"result":"5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d"}`))),
			}, nil
		}
		if rpcReq.Method == "getMultipleAccounts" {
			addrs, _ := rpcReq.Params[0].([]any)
			vals := make([]any, len(addrs))
			for i, a := range addrs {
				addr, _ := a.(string)
				switch addr {
				case onchain.USDC:
					vals[i] = map[string]any{
						"owner":    onchain.Token2022, // on-chain mint owner is Token-2022 even if metadata guessed SPL!
						"lamports": 1000000,
						"data":     []any{makeMintAccount(), "base64"},
					}
				case t22USDCATA:
					if ataExists {
						vals[i] = map[string]any{
							"owner":    onchain.Token2022,
							"lamports": 2039280,
							"data":     []any{makeATAAccount(usdcPub, treasPub, ataState), "base64"},
						}
					}
				}
			}
			respBytes, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result":  map[string]any{"value": vals},
			})
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(respBytes)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"result":{"value":[]}}`))),
		}, nil
	})

	s := fixtureStore(t)
	s.providerFixture = false
	s.marketDataTransport = rpcRT
	svc, err := custody.NewService(custody.Config{
		DataDir:             t.TempDir(),
		FixtureMode:         false,
		FastKDF:             true,
		AllowMainnetCustody: true,
		RPCTransport:        rpcRT,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	w, err := svc.CreateNativeWallet(t.Context(), "Mainnet Fee Check", custody.RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	now := s.now()
	s.now = func() time.Time { return now }
	// Case A: Token-2022 mint with initialized Token-2022 treasury ATA -> resolves exact Token-2022 ATA even when hint was SPL!
	sched := s.solanaExecution().ResolveVerifiedSolanaPlatformFee(t.Context(), svc, w, custody.Base58Encode(exoticA), onchain.USDC, onchain.Token, onchain.Token, onchain.FeeTierStandard)
	if !sched.Enabled || sched.FeeBps != 50 || sched.FeeAccount != t22USDCATA || sched.FeeOwner != treasury {
		t.Fatalf("expected verified Token-2022 treasury ATA %s, got %+v", t22USDCATA, sched)
	}

	// Case B: Uninitialized treasury ATA -> graceful 0 bps fallback (never reverts on-chain!).
	now = now.Add(6 * time.Minute)
	ataExists = false
	schedMissing := s.solanaExecution().ResolveVerifiedSolanaPlatformFee(t.Context(), svc, w, custody.Base58Encode(exoticA), onchain.USDC, onchain.Token, onchain.Token, onchain.FeeTierStandard)
	if schedMissing.Enabled || schedMissing.FeeBps != 0 {
		t.Fatalf("expected graceful 0 bps fallback when treasury ATA missing, got %+v", schedMissing)
	}

	// Case C: Frozen treasury ATA (state == 2) -> graceful 0 bps fallback!
	now = now.Add(6 * time.Minute)
	ataExists = true
	ataState = 2
	schedFrozen := s.solanaExecution().ResolveVerifiedSolanaPlatformFee(t.Context(), svc, w, custody.Base58Encode(exoticA), onchain.USDC, onchain.Token, onchain.Token, onchain.FeeTierStandard)
	if schedFrozen.Enabled || schedFrozen.FeeBps != 0 {
		t.Fatalf("expected graceful 0 bps fallback when treasury ATA frozen, got %+v", schedFrozen)
	}
}

func TestPRS1BAuthPasswordsPerRowKDFAndNoGlobalRateLimitDoS(t *testing.T) {
	// 1. Whitespace-only & invalid UTF-8 passwords MUST be rejected.
	for _, bad := range []string{"", "       ", "        ", "\t\t\t\t\t\t\t\t", "   abc   ", string([]byte{0xff, 0xfe, 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'})} {
		if auth.ValidPassword(bad) {
			t.Fatalf("expected auth.ValidPassword(%q) to return false", bad)
		}
	}
	if !auth.ValidPassword("ValidPass123!") {
		t.Fatal("expected valid password to pass")
	}

	// 2. RateLimiter under 1,024 locked attacker IPs MUST NOT globally DoS a new legitimate IP!
	var rl auth.RateLimiter
	now := time.Date(2026, 12, 11, 4, 0, 0, 0, time.UTC)
	for i := 0; i < 1024; i++ {
		key := "attacker-" + string(rune('a'+i%26)) + "-" + time.Duration(i).String()
		// Exhaust limit=1 so every single one of the 1,024 buckets is locked.
		rl.Allow(now.Add(time.Duration(i)*time.Millisecond), key, 1)
	}
	if ok, _ := rl.AllowWait(now.Add(2*time.Second), "legit-owner-ip", 8); !ok {
		t.Fatal("SECURITY/AVAILABILITY FAILURE: 1,024 locked attacker buckets globally DoS'd legitimate IP")
	}

	// 3. GlobalBackoff per-key isolation: 100 failed password logins from attacker IP MUST NOT lock out
	//    legitimate owner IP or passkey login!
	var gb auth.GlobalBackoff
	for i := 0; i < 105; i++ {
		gb.RecordFailureKey(now, "pw:ip:198.51.100.1")
	}
	if ok, _ := gb.AllowKeyWait(now, "pw:ip:198.51.100.1"); ok {
		t.Fatal("expected attacker IP to be backed off after 105 failures")
	}
	if ok, _ := gb.AllowKeyWait(now, "pw:ip:203.0.113.10"); !ok {
		t.Fatal("attacker IP failures must not lock out legitimate owner IP")
	}
	if ok, _ := gb.AllowKeyWait(now, "passkey:ip:198.51.100.1"); !ok {
		t.Fatal("password failures must not lock out cryptographic passkey login")
	}

	// 4. Core per-row Argon2id params persist and survive global KDF parameter upgrade!
	s := fixtureStore(t)
	ctx := context.Background()
	claim, err := s.IssueClaimCode(ctx)
	if err != nil {
		t.Fatalf("IssueClaimCode: %v", err)
	}
	origT, origM, origP := kdfTime, kdfMemory, kdfThreads
	t.Cleanup(func() { kdfTime, kdfMemory, kdfThreads = origT, origM, origP })

	kdfTime, kdfMemory, kdfThreads = 1, 64, 1
	if _, err := s.Claim(ctx, claim.Code, "PerRowKDF-Pass!2026"); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	// Simulate upgrading build global KDF parameters: existing row MUST still verify using stored row params!
	kdfTime, kdfMemory, kdfThreads = 2, 128, 1
	if _, err := s.Login(ctx, "PerRowKDF-Pass!2026"); err != nil {
		t.Fatalf("Login after KDF upgrade failed (row params not respected): %v", err)
	}
	if err := s.VerifyOwnerPassword(ctx, "PerRowKDF-Pass!2026"); err != nil {
		t.Fatalf("VerifyOwnerPassword after KDF upgrade failed: %v", err)
	}
}

// A quiet process may not hit another garbage collection before the next
// login. Check the return path without relying on incidental collections.
func TestProductionPasswordWorkspaceReleased(t *testing.T) {
	old := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(old)
	prev := kdfMemory
	kdfMemory = prodKDFMemory
	defer func() { kdfMemory = prev }()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	got := passwordHash("local-regression", []byte("0123456789abcdef"))
	runtime.ReadMemStats(&after)
	if len(got) != 32 || after.HeapAlloc >= before.HeapAlloc+uint64(prodKDFMemory)*1024 {
		t.Fatalf("production password scratch still allocated: before=%d after=%d", before.HeapAlloc, after.HeapAlloc)
	}
}
