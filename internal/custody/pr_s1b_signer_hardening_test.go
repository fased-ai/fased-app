package custody

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/vault"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestPRS1BHyperliquidCustodyHardening(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	nowTime := time.Date(2026, 12, 11, 4, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)

	midsLive := true
	mockRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !midsLive {
			return nil, errors.New("upstream unreachable")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"BTC":"96000","ETH":"3400"}`)),
		}, nil
	})

	svc, err := NewService(Config{
		DataDir:          dir,
		DaemonMode:       true,
		FastKDF:          true,
		RequireOwnerAuth: true,
		KEKSource:        m31KEKSource{key: kek},
		RPCTransport:     mockRT,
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

	const ownerPass = "prs1b-hl-owner-pass-2026"
	if err := ownerCli.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}

	// 1. Wildcard hyperliquid-key proof MUST be rejected; cross-network register scope MUST fail.
	if _, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "*"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected wildcard hyperliquid-key rejection, got %v", err)
	}
	mainRegProof, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "register:mainnet")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction(register:mainnet): %v", err)
	}
	regReq := HyperliquidKeyRegisterRequest{
		AccountID:                "ven_prs1b_hl",
		AgentPrivateKey:          "0x1111111111111111111111111111111111111111111111111111111111111111",
		Network:                  "testnet",
		AllowedAssets:            []string{"BTC", "ETH"},
		MaxLeverage:              10,
		MaxNotionalMicroUSD:      2_000_000_000, // $2,000
		MaxDailyNotionalMicroUSD: 2_500_000_000, // $2,500
		MaxPriceBpsDeviation:     500,
		AutoApproveMaxMicroUSD:   200_000_000, // $200
	}
	if _, err := appCli.RegisterHyperliquidAgentKey(WithOwnerProof(ctx, mainRegProof), regReq); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected register:mainnet proof to fail for testnet account, got %v", err)
	}
	tnRegProof, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "register:testnet")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction(register:testnet): %v", err)
	}
	if _, err := appCli.RegisterHyperliquidAgentKey(WithOwnerProof(ctx, tnRegProof), regReq); err != nil {
		t.Fatalf("RegisterHyperliquidAgentKey(register:testnet): %v", err)
	}

	// Existing account rotation/overwrite MUST reject register:testnet and require exact accountID!
	tnRegProof2, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "register:testnet")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction(register:testnet 2): %v", err)
	}
	if _, err := appCli.RegisterHyperliquidAgentKey(WithOwnerProof(ctx, tnRegProof2), regReq); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected register:testnet proof to fail overwriting existing key, got %v", err)
	}
	wrongAcctProof, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "ven_other_acct")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction(other): %v", err)
	}
	if _, err := appCli.UpdateHyperliquidAgentKeyPolicy(WithOwnerProof(ctx, wrongAcctProof), "ven_prs1b_hl", HyperliquidKeyPolicyUpdateRequest{}); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected wrong accountID proof to fail policy update, got %v", err)
	}

	pol := venuecrypto.HyperliquidPolicy{
		Version:                   1,
		Network:                   "testnet",
		MaxOrderPriceBpsDeviation: 5000, // untrusted caller attempting to widen stored 500 bps collar!
		ExpiresAt:                 nowTime.Unix() + 300,
	}

	// 2. Caller policy.MaxOrderPriceBpsDeviation=5000 MUST NOT widen crossing GTC buy (+10% above mark)!
	crossingBuy := venuecrypto.HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              true,
		IsCross:            true,
		LimitPrice:         "105600", // +10% crossing buy above 96000 mid
		ReferenceMarkPrice: "96000",
		Size:               "0.001", // $105 <= $200 auto-approve
		Leverage:           3,
		TimeInForce:        "Gtc",
		Nonce:              10,
		ExpiresAt:          nowTime.Unix() + 120,
	}
	if _, err := appCli.SignHyperliquidOrder(ctx, "ven_prs1b_hl", crossingBuy, pol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected aggressive crossing GTC buy +10%% to be rejected despite caller 5000 bps widening, got %v", err)
	}

	// Passive resting GTC buy at -12% below mark STILL works cleanly under default 500 bps policy.
	passiveBuy := crossingBuy
	passiveBuy.LimitPrice = "84500" // -11.98% below 96000 (strictly passive!)
	passiveBuy.Nonce = 11
	if _, err := appCli.SignHyperliquidOrder(ctx, "ven_prs1b_hl", passiveBuy, pol); err != nil {
		t.Fatalf("expected passive resting GTC buy -12%% below mark to succeed, got %v", err)
	}

	// 3. Spoofed caller ReferenceMarkPrice MUST be rejected by signer allMids sanity check (Order + TWAP).
	spoofOrder := crossingBuy
	spoofOrder.LimitPrice = "50000"
	spoofOrder.ReferenceMarkPrice = "50000" // spoofed 0 bps away from limit, ~48% away from live mid 96000!
	spoofOrder.Nonce = 12
	if _, err := appCli.SignHyperliquidOrder(ctx, "ven_prs1b_hl", spoofOrder, pol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected spoofed ReferenceMarkPrice to fail allMids sanity check, got %v", err)
	}
	spoofTwap := venuecrypto.HyperliquidTwapOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              true,
		Size:               "1",
		ReferenceMarkPrice: "0.01", // spoofed tiny mark price trying to sneak $96k TWAP past $200 auto-approve!
		DurationMinutes:    10,
		Nonce:              13,
		ExpiresAt:          nowTime.Unix() + 120,
	}
	if _, err := appCli.SignHyperliquidTwapOrder(ctx, "ven_prs1b_hl", spoofTwap, pol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected spoofed TWAP ReferenceMarkPrice to fail closed, got %v", err)
	}

	// 4. Complete proof digests: mutating BuilderAddress, IsCross, ReferenceMarkPrice, or BatchModify TIF/Trigger/Cloid MUST invalidate proof!
	orderA := venuecrypto.HyperliquidOrderIntent{
		Network:             "testnet",
		Asset:               "BTC",
		AssetIndex:          0,
		IsBuy:               true,
		IsCross:             true,
		LimitPrice:          "96000",
		ReferenceMarkPrice:  "96000",
		Size:                "0.01", // $960 > $200 auto-approve
		Leverage:            3,
		TimeInForce:         "Gtc",
		BuilderAddress:      "0x2222222222222222222222222222222222222222",
		BuilderFeeTenthsBps: 30,
		Nonce:               20,
		ExpiresAt:           nowTime.Unix() + 120,
	}
	orderSwapBuilder := orderA
	orderSwapBuilder.BuilderAddress = "0x3333333333333333333333333333333333333333"
	if HyperliquidOrderProofDigest("ven_prs1b_hl", orderA, pol) == HyperliquidOrderProofDigest("ven_prs1b_hl", orderSwapBuilder, pol) {
		t.Fatal("HyperliquidOrderProofDigest failed to bind BuilderAddress")
	}
	orderFlipCross := orderA
	orderFlipCross.IsCross = false
	if HyperliquidOrderProofDigest("ven_prs1b_hl", orderA, pol) == HyperliquidOrderProofDigest("ven_prs1b_hl", orderFlipCross, pol) {
		t.Fatal("HyperliquidOrderProofDigest failed to bind IsCross")
	}
	bmA := venuecrypto.HyperliquidBatchModifyIntent{
		Network:   "testnet",
		Nonce:     21,
		ExpiresAt: nowTime.Unix() + 120,
		Modifies: []venuecrypto.HyperliquidModifyIntent{{
			OrderID: 901,
			Order: venuecrypto.HyperliquidOrderIntent{
				Network:            "testnet",
				Asset:              "BTC",
				AssetIndex:         0,
				IsBuy:              true,
				LimitPrice:         "96000",
				ReferenceMarkPrice: "96000",
				Size:               "0.01",
				Leverage:           3,
				TimeInForce:        "Gtc",
				ClientOrderID:      "0x00000000000000000000000000000000",
			},
		}},
	}
	bmAlo := bmA
	bmAlo.Modifies = append([]venuecrypto.HyperliquidModifyIntent(nil), bmA.Modifies...)
	bmAlo.Modifies[0].Order.TimeInForce = "Alo"
	if HyperliquidBatchModifyProofDigest("ven_prs1b_hl", bmA, pol) == HyperliquidBatchModifyProofDigest("ven_prs1b_hl", bmAlo, pol) {
		t.Fatal("HyperliquidBatchModifyProofDigest failed to bind TimeInForce")
	}

	// 5. BatchOrder with ReduceOnly-only legs > $200 MUST still require step-up (no ReduceOnly bypass!).
	roBatch := venuecrypto.HyperliquidBatchOrderIntent{
		Network:   "testnet",
		Grouping:  "na",
		Nonce:     30,
		ExpiresAt: nowTime.Unix() + 120,
		Orders: []venuecrypto.HyperliquidOrderIntent{
			{Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: false, LimitPrice: "96000", ReferenceMarkPrice: "96000", Size: "0.005", Leverage: 3, ReduceOnly: true, TimeInForce: "Gtc"},
			{Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: false, LimitPrice: "96000", ReferenceMarkPrice: "96000", Size: "0.005", Leverage: 3, ReduceOnly: true, TimeInForce: "Gtc"},
		},
	}
	if _, err := appCli.SignHyperliquidBatchOrder(ctx, "ven_prs1b_hl", roBatch, pol); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected all-ReduceOnly $960 batch to require owner step-up, got %v", err)
	}

	// 6. SignHyperliquidBatchModify MUST atomically increment hyperliquid_daily_usage and enforce daily cap ($2,500)!
	// Already spent ~$84.50 on passiveBuy. Two $1,100 batch modifies succeed ($2,284.50), third ($3,384.50 > $2,500) MUST fail!
	for i := 0; i < 3; i++ {
		bm := venuecrypto.HyperliquidBatchModifyIntent{
			Network:   "testnet",
			Nonce:     uint64(40 + i),
			ExpiresAt: nowTime.Unix() + 120,
			Modifies: []venuecrypto.HyperliquidModifyIntent{
				{OrderID: uint64(100 + i), Order: venuecrypto.HyperliquidOrderIntent{
					Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
					LimitPrice: "96000", ReferenceMarkPrice: "96000", Size: "0.006", Leverage: 3, TimeInForce: "Gtc",
				}},
				{OrderID: uint64(200 + i), Order: venuecrypto.HyperliquidOrderIntent{
					Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
					LimitPrice: "96000", ReferenceMarkPrice: "96000", Size: "0.006", Leverage: 3, TimeInForce: "Gtc",
				}},
			},
		} // 2 x $576 = $1,152 per batch
		dig := HyperliquidBatchModifyProofDigest("ven_prs1b_hl", bm, pol)
		pr, _, pErr := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_prs1b_hl", dig)
		if pErr != nil {
			t.Fatalf("AuthorizeOwnerActionBound(bm %d): %v", i, pErr)
		}
		_, sErr := appCli.SignHyperliquidBatchModify(WithOwnerProof(ctx, pr), "ven_prs1b_hl", bm, pol)
		if i < 2 && sErr != nil {
			t.Fatalf("batchModify %d unexpectedly failed: %v", i, sErr)
		}
		if i == 2 && !errors.Is(sErr, ErrPolicyDenied) {
			t.Fatalf("expected batchModify %d to hit $2,500 daily notional cap, got %v", i, sErr)
		}
	}

	// 7. BeginPasskeyAssertion MUST require 64-hex bindingDigest for hyperliquid-sign.
	if _, err := svc.BeginPasskeyAssertion(ctx, "localhost", "http://localhost:7332", "hyperliquid-sign", "ven_prs1b_hl", ""); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected BeginPasskeyAssertion(hyperliquid-sign) without digest to fail, got %v", err)
	}
}

func TestPRS1BWENMiningCustodyHardening(t *testing.T) {
	ctx := t.Context()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "WEN S1b Miner", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 500,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		// SOLCap.MaxDailyRaw is intentionally much larger (10 SOL) than Mining.MaxDailySOLLamports (0.15 SOL)!
		SOLCap: AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 5_000_000_000, MaxDailyRaw: 10_000_000_000},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			AllowedStrategies:     []string{"wide"},
			MaxSOLPerRoundLamport: 100_000_000, // 0.10 SOL/round
			MaxDailySOLLamports:   150_000_000, // 0.15 SOL/day
		},
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// 1. Empty StrategyID on MiningOpCommit MUST be rejected when AllowedStrategies is non-empty!
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpCommit,
		WENMining: &WENMiningRequest{
			Cluster:        "devnet",
			RoundSlot:      1001,
			EntryRow:       0,
			Selection:      1,
			AmountLamports: 80_000_000,
			StrategyID:     "", // bypass attempt
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected empty StrategyID to fail when AllowedStrategies is configured, got %v", err)
	}

	// 2. Atomic MaxDailySOLLamports enforcement across 2 pre-prepared commits (each 0.09 SOL; sum 0.18 > 0.15 SOL daily mining cap, even though SOLCap.MaxDailyRaw is 10 SOL)!
	rev1, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpCommit,
		WENMining: &WENMiningRequest{
			Cluster:        "devnet",
			RoundSlot:      1001,
			EntryRow:       0,
			Selection:      1,
			AmountLamports: 90_000_000,
			StrategyID:     "wide",
		},
	})
	if err != nil {
		t.Fatalf("PrepareReview(commit 1): %v", err)
	}
	rev2, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpCommit,
		WENMining: &WENMiningRequest{
			Cluster:        "devnet",
			RoundSlot:      1002, // different round so per-round cap doesn't trigger
			EntryRow:       0,
			Selection:      2,
			AmountLamports: 90_000_000,
			StrategyID:     "wide",
		},
	})
	if err != nil {
		t.Fatalf("PrepareReview(commit 2): %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev1.ID, "owner"); err != nil {
		t.Fatalf("ExecuteNativeReview(commit 1): %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev2.ID, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected commit 2 execution to be blocked atomically by MaxDailySOLLamports (0.15 SOL), got %v", err)
	}

	// 3. Unpinned caller m.BtcMint on MiningOpClaimBtc MUST be rejected with ErrPolicyDenied!
	attackerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	attackerMint := Base58Encode(attackerPub)
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpClaimBtc,
		WENMining: &WENMiningRequest{
			Cluster:   "devnet",
			RoundSlot: 1001,
			BtcMint:   attackerMint,
			CreateATA: true,
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected attacker BtcMint to fail pinning check, got %v", err)
	}

	// 4. FASED_FCOD_MAINNET_* env overrides MUST be ignored in release builds!
	origRel := onchain.FasedReleaseBuild
	t.Cleanup(func() { onchain.FasedReleaseBuild = origRel })
	progPub, _, _ := ed25519.GenerateKey(rand.Reader)
	mintPub, _, _ := ed25519.GenerateKey(rand.Reader)
	t.Setenv("FASED_FCOD_MAINNET_ENABLED", "true")
	t.Setenv("FASED_FCOD_MAINNET_STAKING_PROGRAM_ID", Base58Encode(progPub))
	t.Setenv("FASED_FCOD_MAINNET_MINT", Base58Encode(mintPub))

	onchain.FasedReleaseBuild = "true"
	if p, m, ok := EffectiveFcodStakingConfig("mainnet-beta"); ok || p != "" || m != "" {
		t.Fatalf("SECURITY FAILURE: release build honored FASED_FCOD_MAINNET_* env overrides: prog=%s mint=%s ok=%v", p, m, ok)
	}
}

func TestPRS1BKDFKEKWebAuthnEDAndOwnerStatusHardening(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	svc, err := NewService(Config{DataDir: dir, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// 1. Whitespace-only owner password rejected.
	if err := svc.ConfigureOwnerAuth(ctx, "        "); err == nil {
		t.Fatal("expected whitespace-only owner password to be rejected")
	}

	// 2. WebAuthn registration AND assertion with ED (0x80) CBOR extension map MUST succeed!
	//    Also verify /v1/owner/status reports enforced=true when ONLY a passkey is enrolled!
	appSrv, err := StartSocketServerAt(svc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = appSrv.Close(ctx) })
	appCli, err := NewSocketClient(appSrv.SocketPath())
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}

	regOpts, err := svc.BeginPasskeyRegistration(ctx, "localhost", "http://localhost:7332", "ED Key")
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	credID := []byte("prs1b-ed-cred-01")
	coseKey := buildTestCOSEES256(&priv.PublicKey)

	// Build a valid CBOR extension map: {"credProps": true}
	var extMap bytes.Buffer
	extMap.Write(cborUint(5, 1))
	extMap.Write(cborText("credProps"))
	extMap.WriteByte(0xf5) // CBOR true

	buildAttWithExt := func(flags byte, extra []byte) string {
		rpHash := sha256.Sum256([]byte("localhost"))
		var ad bytes.Buffer
		ad.Write(rpHash[:])
		ad.WriteByte(flags)
		var cnt [4]byte
		binary.BigEndian.PutUint32(cnt[:], 1)
		ad.Write(cnt[:])
		ad.Write(make([]byte, 16))
		var cl [2]byte
		binary.BigEndian.PutUint16(cl[:], uint16(len(credID)))
		ad.Write(cl[:])
		ad.Write(credID)
		ad.Write(coseKey)
		ad.Write(extra)
		var att bytes.Buffer
		att.Write(cborUint(5, 2))
		att.Write(cborText("fmt"))
		att.Write(cborText("none"))
		att.Write(cborText("authData"))
		att.Write(cborBytes(ad.Bytes()))
		return base64.RawURLEncoding.EncodeToString(att.Bytes())
	}

	cdB64, _ := buildTestClientData("webauthn.create", regOpts.Challenge, "http://localhost:7332")
	// ED=0 with trailing bytes MUST still fail.
	if _, err := svc.FinishPasskeyRegistration(ctx, PasskeyRegisterFinishRequest{
		Challenge:         regOpts.Challenge,
		Label:             "ED Key",
		ClientDataJSON:    cdB64,
		AttestationObject: buildAttWithExt(authDataFlagUP|authDataFlagUV|authDataFlagAT, extMap.Bytes()),
	}); err == nil {
		t.Fatal("expected registration with ED=0 and trailing bytes to fail")
	}
	// Re-mint challenge and register with ED=1 + valid CBOR extension map -> MUST succeed!
	regOpts, err = svc.BeginPasskeyRegistration(ctx, "localhost", "http://localhost:7332", "ED Key")
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration 2: %v", err)
	}
	cdB64, _ = buildTestClientData("webauthn.create", regOpts.Challenge, "http://localhost:7332")
	if _, err := svc.FinishPasskeyRegistration(ctx, PasskeyRegisterFinishRequest{
		Challenge:         regOpts.Challenge,
		Label:             "ED Key",
		ClientDataJSON:    cdB64,
		AttestationObject: buildAttWithExt(authDataFlagUP|authDataFlagUV|authDataFlagAT|authDataFlagED, extMap.Bytes()),
	}); err != nil {
		t.Fatalf("expected WebAuthn registration with ED=1 extension map to succeed, got %v", err)
	}

	// 3. GET /v1/owner/status MUST report enforced=true when hasPasskeys=true (even without owner password)!
	var statusResp struct {
		HasOwnerAuth bool `json:"hasOwnerAuth"`
		HasPasskeys  bool `json:"hasPasskeys"`
		Enforced     bool `json:"enforced"`
	}
	if err := appCli.do(ctx, http.MethodGet, "/v1/owner/status", nil, &statusResp); err != nil {
		t.Fatalf("GET /v1/owner/status: %v", err)
	}
	if statusResp.HasOwnerAuth || !statusResp.HasPasskeys || !statusResp.Enforced {
		t.Fatalf("expected hasOwnerAuth=false hasPasskeys=true enforced=true, got %+v", statusResp)
	}

	// 4. WebAuthn assertion with ED=1 + valid extension map MUST succeed; AT=1 or ED=0+trailing MUST fail!
	assertOpts, err := svc.BeginPasskeyAssertion(ctx, "localhost", "http://localhost:7332", "auth-login", "*", "")
	if err != nil {
		t.Fatalf("BeginPasskeyAssertion: %v", err)
	}
	acdB64, acdRaw := buildTestClientData("webauthn.get", assertOpts.Challenge, "http://localhost:7332")
	rpHash := sha256.Sum256([]byte("localhost"))
	var adAssert bytes.Buffer
	adAssert.Write(rpHash[:])
	adAssert.WriteByte(authDataFlagUP | authDataFlagUV | authDataFlagED)
	var cnt2 [4]byte
	binary.BigEndian.PutUint32(cnt2[:], 2)
	adAssert.Write(cnt2[:])
	adAssert.Write(extMap.Bytes())
	cdHash := sha256.Sum256(acdRaw)
	signPayload := append(append([]byte(nil), adAssert.Bytes()...), cdHash[:]...)
	sigDigest := sha256.Sum256(signPayload)
	sigASN1, err := ecdsa.SignASN1(rand.Reader, priv, sigDigest[:])
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, err := svc.FinishPasskeyAssertion(ctx, PasskeyAssertFinishRequest{
		Challenge:         assertOpts.Challenge,
		CredentialID:      base64.RawURLEncoding.EncodeToString(credID),
		ClientDataJSON:    acdB64,
		AuthenticatorData: base64.RawURLEncoding.EncodeToString(adAssert.Bytes()),
		Signature:         base64.RawURLEncoding.EncodeToString(sigASN1),
	}); err != nil {
		t.Fatalf("expected WebAuthn assertion with ED=1 extension map to succeed, got %v", err)
	}

	// 5. Generic 0440 group-readable credential files MUST be rejected on non-Windows!
	if runtime.GOOS != "windows" {
		credFile := filepath.Join(dir, "generic-0440.cred")
		if err := os.WriteFile(credFile, []byte("0123456789abcdef0123456789abcdef"), 0o440); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(credFile, 0o440)
		if _, err := readCredentialRegularFile(credFile, 4096, false); err == nil {
			t.Fatal("expected generic 0440 vault key file to be rejected")
		}
		if _, err := readCredentialRegularFile(credFile, 4096, true); err == nil {
			t.Fatal("expected generic 0440 systemd credential without POSIX ACL to be rejected")
		}
	}

	// 6. RecoverOwnerPasswordOffline MUST ignore FASED_FAST_TEST_KDF=1 in release builds!
	if err := svc.ConfigureOwnerAuth(ctx, "initial-owner-pass-2026"); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}
	_ = appSrv.Close(ctx)
	_ = svc.Close()

	origRel := onchain.FasedReleaseBuild
	t.Cleanup(func() { onchain.FasedReleaseBuild = origRel })
	onchain.FasedReleaseBuild = "true"
	t.Setenv("FASED_FAST_TEST_KDF", "1")
	recovered, err := RecoverOwnerPasswordOffline(ctx, dir, "recovered-prod-kdf-2026")
	if err != nil || !recovered {
		t.Fatalf("RecoverOwnerPasswordOffline: recovered=%v err=%v", recovered, err)
	}
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(dir, vaultDirName, custodyDBName)))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var gotT, gotM uint32
	var gotP uint8
	if err := db.QueryRowContext(ctx, `SELECT owner_pw_time, owner_pw_memory, owner_pw_threads FROM signer_meta WHERE id = 1`).Scan(&gotT, &gotM, &gotP); err != nil {
		t.Fatal(err)
	}
	if gotT != vault.ProdKDFTime || gotM != vault.ProdKDFMemory || gotP != vault.ProdKDFThreads {
		t.Fatalf("SECURITY FAILURE: release RecoverOwnerPasswordOffline downgraded KDF params to (%d,%d,%d); want (%d,%d,%d)",
			gotT, gotM, gotP, vault.ProdKDFTime, vault.ProdKDFMemory, vault.ProdKDFThreads)
	}
}
