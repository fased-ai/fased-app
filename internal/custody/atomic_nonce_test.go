package custody

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestHyperliquidAtomicNonceMintingConcurrentBurstAndReplayGuard(t *testing.T) {
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cfg := Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
		Now:         func() time.Time { return fixedNow },
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	privHex := "0x1111111111111111111111111111111111111111111111111111111111111111"
	if _, err := svc.RegisterHyperliquidAgentKey(ctx, HyperliquidKeyRegisterRequest{
		AccountID:                "ven_hl_burst",
		AgentPrivateKey:          privHex,
		Network:                  "testnet",
		MaxNotionalMicroUSD:      10_000_000_000,
		MaxDailyNotionalMicroUSD: 100_000_000_000,
		MaxLeverage:              20,
		AutoApproveMaxMicroUSD:   10_000_000_000,
	}); err != nil {
		t.Fatalf("RegisterHyperliquidAgentKey: %v", err)
	}

	// 1. Fire 16 concurrent SignHyperliquidCancel calls with Nonce=0 against a frozen clock.
	// Every caller must receive a unique strictly increasing nonce with zero collisions.
	const n = 16
	nonces := make([]uint64, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			signed, sErr := svc.SignHyperliquidCancel(ctx, "ven_hl_burst", venuecrypto.HyperliquidCancelIntent{
				Network:    "testnet",
				Asset:      "BTC",
				AssetIndex: 0,
				OrderID:    uint64(1000 + idx),
				Nonce:      0,
				ExpiresAt:  fixedNow.Unix() + 60,
			}, venuecrypto.HyperliquidPolicy{
				Version: 1,
				Network: "testnet",
			})
			errs[idx] = sErr
			nonces[idx] = signed.Nonce
		}(i)
	}
	wg.Wait()

	for i, e := range errs {
		if e != nil {
			t.Fatalf("burst cancel[%d] failed: %v", i, e)
		}
		if nonces[i] == 0 {
			t.Fatalf("burst cancel[%d] returned zero nonce", i)
		}
	}
	sort.Slice(nonces, func(i, j int) bool { return nonces[i] < nonces[j] })
	baseMs := uint64(fixedNow.UnixMilli())
	for i := 0; i < n; i++ {
		want := baseMs + uint64(i)
		if nonces[i] != want {
			t.Fatalf("expected strictly monotonic nonce[%d]=%d, got %d (all=%v)", i, want, nonces[i], nonces)
		}
	}

	// 2. SignHyperliquidOrder with Nonce=0 mints next monotonic nonce cleanly.
	signedOrd, err := svc.SignHyperliquidOrder(ctx, "ven_hl_burst", venuecrypto.HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              true,
		LimitPrice:         "50000",
		ReferenceMarkPrice: "50000",
		Size:               "0.01",
		TimeInForce:        "Gtc",
		Leverage:           5,
		Nonce:              0,
		ExpiresAt:          fixedNow.Unix() + 60,
	}, venuecrypto.HyperliquidPolicy{
		Version: 1,
		Network: "testnet",
	})
	if err != nil {
		t.Fatalf("SignHyperliquidOrder Nonce=0: %v", err)
	}
	if signedOrd.Nonce != baseMs+n {
		t.Fatalf("expected order nonce=%d, got %d", baseMs+n, signedOrd.Nonce)
	}

	// The signer owns the nonce floor. Reopening it with the same clock
	// must reject both the last signed nonce and older values.
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc = reopened
	keys, err := svc.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].LastNonce != signedOrd.Nonce {
		t.Fatalf("lost signer nonce on restart: keys=%d, err=%v", len(keys), err)
	}
	for _, replay := range []uint64{signedOrd.Nonce, nonces[0]} {
		if _, err := svc.SignHyperliquidCancel(ctx, "ven_hl_burst", venuecrypto.HyperliquidCancelIntent{
			Network:    "testnet",
			Asset:      "BTC",
			AssetIndex: 0,
			OrderID:    9999,
			Nonce:      replay,
			ExpiresAt:  fixedNow.Unix() + 60,
		}, venuecrypto.HyperliquidPolicy{
			Version: 1,
			Network: "testnet",
		}); err == nil {
			t.Fatalf("accepted replay nonce %d after restart", replay)
		}
	}
}
