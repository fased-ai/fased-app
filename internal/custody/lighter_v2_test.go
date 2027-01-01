package custody

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestPR5H2LighterCustodyV2SocketIPCAndHardening(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	svc, err := NewService(Config{
		DataDir: dir,
		RPCTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"0xa4b1"}`), nil
		}),
		KEKSource:        m31KEKSource{key: bytes.Repeat([]byte{12}, 32)},
		RequireOwnerAuth: true,
		FastKDF:          true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	const ownerPw = "LighterCustodyTest#2026"
	if err := svc.ConfigureOwnerAuth(ctx, ownerPw); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}

	sockPath := filepath.Join(t.TempDir(), "signer.sock")
	srv, err := StartSocketServerAt(svc, sockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	defer srv.Close(ctx)

	client, err := NewSocketClient(sockPath)
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	authCtx := func(action, walletID, digest string) context.Context {
		t.Helper()
		proof, _, err := client.AuthorizeOwnerActionBound(ctx, ownerPw, action, walletID, digest)
		if err != nil {
			t.Fatalf("AuthorizeOwnerActionBound(%s,%s): %v", action, walletID, err)
		}
		return WithOwnerProof(ctx, proof)
	}

	// 1. Wildcard "*" lighter-key proof MUST be rejected.
	if _, _, err := client.AuthorizeOwnerActionBound(ctx, ownerPw, "lighter-key", "*", ""); err == nil {
		t.Fatal("expected wildcard lighter-key authorization rejected")
	}

	// Create a local Custody V2 EVM trader wallet & vault wallet to test L1 signing.
	evmTrader, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{
		Name: "Lighter Main EVM", Role: EVMRoleTrading, PrimaryRPCURL: "https://arb1.arbitrum.io/rpc",
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet trader: %v", err)
	}
	evmVault, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{
		Name: "Cold Vault EVM", Role: EVMRoleVault, PrimaryRPCURL: "https://arb1.arbitrum.io/rpc",
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet vault: %v", err)
	}

	// 2. Generate a Testnet Lighter ECgFp5 API key inside fased-signer via socket IPC.
	const acctID = "ven_lighter_test_1"
	genReq := LighterKeyRegisterRequest{
		AccountID:                acctID,
		MainAddress:              evmTrader.Address,
		L2AccountIndex:           141,
		ApiKeyIndex:              3,
		Network:                  "testnet",
		MaxNotionalMicroUSD:      2_000_000_000, // $2,000
		MaxDailyNotionalMicroUSD: 3_000_000_000, // $3,000
		MaxLeverage:              10,
		AllowedAssets:            []string{"BTC", "ETH"},
		AutoApproveMaxMicroUSD:   0, // force step-up on Testnet orders too
	}
	// Missing proof MUST fail.
	if _, err := client.GenerateLighterAPIKey(ctx, genReq); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected ErrOwnerAuthRequired without proof, got %v", err)
	}
	pub, err := client.GenerateLighterAPIKey(authCtx("lighter-key", "register:testnet", ""), genReq)
	if err != nil {
		t.Fatalf("GenerateLighterAPIKey: %v", err)
	}
	if pub.AccountID != acctID || pub.L2AccountIndex != 141 || pub.ApiKeyIndex != 3 || len(pub.PublicKeyHex) != 80 {
		t.Fatalf("unexpected generated LighterKeyPublic: %+v", pub)
	}

	// Overwriting/rotating existing key MUST reject "register:testnet" and require exact acctID.
	if _, err := client.GenerateLighterAPIKey(authCtx("lighter-key", "register:testnet", ""), genReq); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected register:testnet rejected on existing key rotation, got %v", err)
	}
	rotated, err := client.GenerateLighterAPIKey(authCtx("lighter-key", acctID, ""), genReq)
	if err != nil {
		t.Fatalf("rotate GenerateLighterAPIKey: %v", err)
	}
	if rotated.PublicKeyHex == pub.PublicKeyHex {
		t.Fatal("expected rotated key to have distinct publicKeyHex")
	}
	pub = rotated

	// 3. List keys & SignLighterAuthToken (no step-up required for read auth token).
	listed, err := client.ListLighterAPIKeys(ctx)
	if err != nil || len(listed) != 1 || listed[0].PublicKeyHex != pub.PublicKeyHex {
		t.Fatalf("ListLighterAPIKeys: len=%d err=%v", len(listed), err)
	}
	tokRes, err := client.SignLighterAuthToken(ctx, acctID, time.Now().Unix()+600)
	if err != nil {
		t.Fatalf("SignLighterAuthToken: %v", err)
	}
	pkBytes, _ := hex.DecodeString(pub.PublicKeyHex)
	if _, gotAcct, gotKey, err := venuecrypto.LighterVerifyAuthToken(pkBytes, tokRes.Token); err != nil || gotAcct != 141 || gotKey != 3 {
		t.Fatalf("LighterVerifyAuthToken failed: (%d,%d,%v)", gotAcct, gotKey, err)
	}

	expMs := time.Now().Add(10 * time.Minute).UnixMilli()
	ordExpMs := time.Now().Add(24 * time.Hour).UnixMilli()

	// 4. L2ChangePubKey (Tx 8) with local Custody V2 EVM wallet L1 signing + Vault rejection.
	cpkIntent := venuecrypto.LighterChangePubKeyIntent{
		Network:      "testnet",
		ChainID:      300,
		OperationID:  "op-cpk",
		AccountIndex: 141,
		ApiKeyIndex:  3,
		PubKeyHex:    pub.PublicKeyHex,
		Nonce:        0,
		ExpiredAt:    expMs,
	}
	// Vault EVM wallet MUST be denied.
	vaultDigest := LighterChangePubKeyProofDigest(acctID, cpkIntent, evmVault.ID)
	if _, err := client.SignLighterChangePubKey(authCtx("lighter-sign", acctID, vaultDigest), acctID, cpkIntent, evmVault.ID); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied for vault EVM wallet L1 sign, got %v", err)
	}
	// Trader EVM wallet succeeds and embeds 65-byte L1Sig.
	cpkDigest := LighterChangePubKeyProofDigest(acctID, cpkIntent, evmTrader.ID)
	cpkSigned, err := client.SignLighterChangePubKey(authCtx("lighter-sign", acctID, cpkDigest), acctID, cpkIntent, evmTrader.ID)
	if err != nil {
		t.Fatalf("SignLighterChangePubKey(localEVM): %v", err)
	}
	if cpkSigned.TxType != venuecrypto.LighterTxTypeChangePubKey || !strings.HasPrefix(cpkSigned.L1Sig, "0x") || len(cpkSigned.L1Sig) != 132 {
		t.Fatalf("unexpected L2ChangePubKey result: %+v", cpkSigned)
	}

	// 5. SignLighterOrder (Tx 14) enforces digest binding, allowlist, notional cap, and daily usage.
	ordIntent := venuecrypto.LighterOrderIntent{
		Network:            "testnet",
		ChainID:            300,
		OperationID:        "op-ord-1",
		Asset:              "BTC",
		EstimatedMicroUSD:  1_800_000_000, // $1,800 (within $2,000 single & $3,000 daily)
		ReferenceMarkPrice: "50000",
		LimitPriceDecimal:  "50100",
		Leverage:           5,
		AccountIndex:       141,
		ApiKeyIndex:        3,
		MarketIndex:        4096,
		ClientOrderIndex:   101,
		BaseAmount:         3600,
		Price:              501000,
		IsAsk:              0,
		OrderType:          venuecrypto.LighterOrderTypeLimit,
		TimeInForce:        venuecrypto.LighterTIFGoodTillTime,
		OrderExpiry:        ordExpMs,
		Nonce:              1,
		ExpiredAt:          expMs,
	}
	ordPol := venuecrypto.LighterPolicy{Network: "testnet", MaxNotionalMicroUSD: 2_000_000_000, MaxLeverage: 10}
	// Without proof -> rejected.
	if _, err := client.SignLighterOrder(ctx, acctID, ordIntent, ordPol); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected ErrOwnerAuthRequired for SignLighterOrder, got %v", err)
	}
	ordDigest := LighterOrderProofDigest(acctID, ordIntent, ordPol)
	signedOrd, err := client.SignLighterOrder(authCtx("lighter-sign", acctID, ordDigest), acctID, ordIntent, ordPol)
	if err != nil {
		t.Fatalf("SignLighterOrder: %v", err)
	}
	if signedOrd.TxType != venuecrypto.LighterTxTypeCreateOrder {
		t.Fatalf("txType=%d", signedOrd.TxType)
	}

	// Second $1,500 order exceeds $3,000 daily cap ($1,800 + $1,500 = $3,300) -> ErrPolicyDenied!
	ord2 := ordIntent
	ord2.Nonce = 2
	ord2.EstimatedMicroUSD = 1_500_000_000
	ord2Digest := LighterOrderProofDigest(acctID, ord2, ordPol)
	if _, err := client.SignLighterOrder(authCtx("lighter-sign", acctID, ord2Digest), acctID, ord2, ordPol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected daily cap ErrPolicyDenied, got %v", err)
	}

	// Disallowed asset "SOL" -> ErrPolicyDenied!
	ordSol := ordIntent
	ordSol.Nonce = 2
	ordSol.Asset = "SOL"
	ordSol.EstimatedMicroUSD = 100_000_000
	if _, err := client.SignLighterOrder(authCtx("lighter-sign", acctID, LighterOrderProofDigest(acctID, ordSol, ordPol)), acctID, ordSol, ordPol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected disallowed asset ErrPolicyDenied, got %v", err)
	}

	// 6. Modify (Tx 17), Cancel (Tx 15), CancelAll (Tx 16), Leverage (Tx 20), Margin (Tx 29), Grouped (Tx 28).
	modIntent := venuecrypto.LighterModifyIntent{
		Network: "testnet", ChainID: 300, OperationID: "op-mod", Asset: "BTC",
		EstimatedMicroUSD: 500_000_000, AccountIndex: 141, ApiKeyIndex: 3,
		MarketIndex: 4096, OrderIndex: 101, BaseAmount: 1000, Price: 502000, Nonce: 2, ExpiredAt: expMs,
	}
	if _, err := client.SignLighterModify(authCtx("lighter-sign", acctID, LighterModifyProofDigest(acctID, modIntent, ordPol)), acctID, modIntent, ordPol); err != nil {
		t.Fatalf("SignLighterModify: %v", err)
	}
	// Cancel & CancelAll require ZERO step-up (risk-reducing).
	if _, err := client.SignLighterCancel(ctx, acctID, venuecrypto.LighterCancelIntent{
		Network: "testnet", ChainID: 300, OperationID: "op-cxl", AccountIndex: 141, ApiKeyIndex: 3, MarketIndex: 4096, OrderIndex: 101, Nonce: 3, ExpiredAt: expMs,
	}); err != nil {
		t.Fatalf("SignLighterCancel: %v", err)
	}
	if _, err := client.SignLighterCancelAll(ctx, acctID, venuecrypto.LighterCancelAllIntent{
		Network: "testnet", ChainID: 300, OperationID: "op-cxlall", AccountIndex: 141, ApiKeyIndex: 3, TimeInForce: 0, Time: 0, Nonce: 4, ExpiredAt: expMs,
	}); err != nil {
		t.Fatalf("SignLighterCancelAll: %v", err)
	}
	levIntent := venuecrypto.LighterUpdateLeverageIntent{
		Network: "testnet", ChainID: 300, OperationID: "op-lev", Asset: "BTC",
		AccountIndex: 141, ApiKeyIndex: 3, MarketIndex: 4096, Leverage: 10, MarginMode: venuecrypto.LighterMarginModeIsolated, Nonce: 5, ExpiredAt: expMs,
	}
	if _, err := client.SignLighterUpdateLeverage(authCtx("lighter-sign", acctID, LighterLeverageProofDigest(acctID, levIntent)), acctID, levIntent); err != nil {
		t.Fatalf("SignLighterUpdateLeverage: %v", err)
	}
	marginIntent := venuecrypto.LighterUpdateMarginIntent{
		Network: "testnet", ChainID: 300, OperationID: "op-mgn", Asset: "BTC",
		AccountIndex: 141, ApiKeyIndex: 3, MarketIndex: 4096, USDCAmount: 100_000_000, Direction: venuecrypto.LighterMarginAdd, Nonce: 6, ExpiredAt: expMs,
	}
	if _, err := client.SignLighterUpdateMargin(authCtx("lighter-sign", acctID, LighterMarginProofDigest(acctID, marginIntent)), acctID, marginIntent); err != nil {
		t.Fatalf("SignLighterUpdateMargin: %v", err)
	}
	grpIntent := venuecrypto.LighterGroupedOrdersIntent{
		Network: "testnet", ChainID: 300, OperationID: "op-grp", Asset: "BTC",
		EstimatedMicroUSD: 200_000_000, AccountIndex: 141, ApiKeyIndex: 3, GroupingType: venuecrypto.LighterGroupingOTO,
		Orders: []venuecrypto.LighterGroupedOrderLeg{
			{MarketIndex: 4096, ClientOrderIndex: 201, BaseAmount: 400, Price: 500000, IsAsk: 0, OrderType: venuecrypto.LighterOrderTypeLimit, TimeInForce: venuecrypto.LighterTIFGoodTillTime, OrderExpiry: ordExpMs},
			{MarketIndex: 4096, ClientOrderIndex: 202, BaseAmount: 0, Price: 520000, IsAsk: 1, OrderType: venuecrypto.LighterOrderTypeTakeProfit, TimeInForce: venuecrypto.LighterTIFImmediateOrCancel, ReduceOnly: 1, TriggerPrice: 515000, OrderExpiry: ordExpMs},
		},
		Nonce: 7, ExpiredAt: expMs,
	}
	if _, err := client.SignLighterGroupedOrders(authCtx("lighter-sign", acctID, LighterGroupedOrdersProofDigest(acctID, grpIntent, ordPol)), acctID, grpIntent, ordPol); err != nil {
		t.Fatalf("SignLighterGroupedOrders: %v", err)
	}

	// 7. Mainnet (304) gate + Pinned Integrator Fee injection & anti-hijack.
	origIdx, origTaker, origMaker := onchain.FasedLighterIntegratorAccountIndex, onchain.FasedLighterIntegratorTakerFee, onchain.FasedLighterIntegratorMakerFee
	t.Cleanup(func() {
		onchain.FasedLighterIntegratorAccountIndex = origIdx
		onchain.FasedLighterIntegratorTakerFee = origTaker
		onchain.FasedLighterIntegratorMakerFee = origMaker
	})
	onchain.FasedLighterIntegratorAccountIndex = "77777"
	onchain.FasedLighterIntegratorTakerFee = "300"
	onchain.FasedLighterIntegratorMakerFee = "100"

	const mainAcctID = "ven_lighter_main_1"
	mainPub, err := client.GenerateLighterAPIKey(authCtx("lighter-key", "register:mainnet", ""), LighterKeyRegisterRequest{
		AccountID: mainAcctID, MainAddress: evmTrader.Address, L2AccountIndex: 555, ApiKeyIndex: 3, Network: "mainnet",
		MaxNotionalMicroUSD: 2_000_000_000, MaxDailyNotionalMicroUSD: 5_000_000_000, MaxLeverage: 10,
	})
	if err != nil {
		t.Fatalf("GenerateLighterAPIKey mainnet: %v", err)
	}
	mainOrd := ordIntent
	mainOrd.Network = "mainnet"
	mainOrd.ChainID = 304
	mainOrd.AccountIndex = 555
	mainOrd.EstimatedMicroUSD = 250_000_000
	mainOrd.Nonce = 1
	mainPol := venuecrypto.LighterPolicy{Network: "mainnet", MaxNotionalMicroUSD: 2_000_000_000, MaxLeverage: 10}
	// Mainnet Live Custody disabled -> MUST fail closed!
	if _, err := client.SignLighterOrder(authCtx("lighter-sign", mainAcctID, LighterOrderProofDigest(mainAcctID, mainOrd, mainPol)), mainAcctID, mainOrd, mainPol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when Mainnet Live Trading disabled, got %v", err)
	}
	// Enable Live Mainnet Trading via step-up.
	if _, err := client.SetMainnetLiveEnabled(authCtx("custody-mainnet-toggle", "*", ""), true, "owner"); err != nil {
		t.Fatalf("SetMainnetLiveEnabled: %v", err)
	}
	// Now Mainnet order succeeds AND automatically injects pinned Integrator Account 77777 (300/100)!
	mainSigned, err := client.SignLighterOrder(authCtx("lighter-sign", mainAcctID, LighterOrderProofDigest(mainAcctID, mainOrd, mainPol)), mainAcctID, mainOrd, mainPol)
	if err != nil {
		t.Fatalf("SignLighterOrder mainnet: %v", err)
	}
	if !strings.Contains(mainSigned.TxInfoJSON, `"1":77777`) || !strings.Contains(mainSigned.TxInfoJSON, `"2":300`) || !strings.Contains(mainSigned.TxInfoJSON, `"3":100`) {
		t.Fatalf("expected auto-injected pinned integrator attrs in Mainnet order txInfoJson: %s", mainSigned.TxInfoJSON)
	}
	// Hijacked integrator account index MUST fail closed!
	hijackOrd := mainOrd
	hijackOrd.Nonce = 2
	hijackOrd.Attributes.IntegratorAccountIndex = 99999
	if _, err := client.SignLighterOrder(authCtx("lighter-sign", mainAcctID, LighterOrderProofDigest(mainAcctID, hijackOrd, mainPol)), mainAcctID, hijackOrd, mainPol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected hijacked integratorAccountIndex rejected, got %v", err)
	}
	// ApproveIntegrator (Tx 45) on Mainnet succeeds for pinned 77777 and rejects 99999!
	approveIntent := venuecrypto.LighterApproveIntegratorIntent{
		Network: "mainnet", ChainID: 304, OperationID: "op-approve", AccountIndex: 555, ApiKeyIndex: 3,
		IntegratorAccountIndex: 77777, MaxPerpsTakerFee: 300, MaxPerpsMakerFee: 100, MaxSpotTakerFee: 300, MaxSpotMakerFee: 100,
		ApprovalExpiry: ordExpMs, Nonce: 2, ExpiredAt: expMs,
	}
	appSigned, err := client.SignLighterApproveIntegrator(authCtx("lighter-sign", mainAcctID, LighterApproveIntegratorProofDigest(mainAcctID, approveIntent, evmTrader.ID)), mainAcctID, approveIntent, evmTrader.ID)
	if err != nil {
		t.Fatalf("SignLighterApproveIntegrator: %v", err)
	}
	if appSigned.TxType != venuecrypto.LighterTxTypeApproveInteg || len(appSigned.L1Sig) != 132 {
		t.Fatalf("unexpected ApproveIntegrator result: %+v", appSigned)
	}
	badApprove := approveIntent
	badApprove.IntegratorAccountIndex = 99999
	if _, err := client.SignLighterApproveIntegrator(authCtx("lighter-sign", mainAcctID, LighterApproveIntegratorProofDigest(mainAcctID, badApprove, "")), mainAcctID, badApprove, ""); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected hijacked approve integrator rejected, got %v", err)
	}

	// 8. Backup & cross-machine restore preserves lighter_keys and counts Meta.LighterKeys == 2!
	var backupBuf bytes.Buffer
	prepareBackupTest(t, svc)
	bundle, err := svc.ExportCustodyBackup(ctx, &backupBuf, CustodyBackupOptions{}, "owner")
	if err != nil {
		t.Fatalf("ExportCustodyBackup: %v", err)
	}
	defer clear(bundle.SealedKey)
	if bundle.Meta.LighterKeys != 2 {
		t.Fatalf("expected Meta.LighterKeys=2, got %+v", bundle.Meta)
	}
	svcB, err := NewService(Config{DataDir: t.TempDir(), KEKSource: m31KEKSource{key: bytes.Repeat([]byte{12}, 32)}, RequireOwnerAuth: true, FastKDF: true})
	if err != nil {
		t.Fatalf("NewService B: %v", err)
	}
	defer svcB.Close()
	prepareBackupTest(t, svc, svcB)
	restoredMeta, err := svcB.RestoreCustodyBackup(ctx, bytes.NewReader(backupBuf.Bytes()), bundle.SealedKey, "owner")
	if err != nil {
		t.Fatalf("RestoreCustodyBackup: %v", err)
	}
	if restoredMeta.LighterKeys != 2 {
		t.Fatalf("expected restored Meta.LighterKeys=2, got %+v", restoredMeta)
	}
	// A restored signer can read for reconciliation but cannot place an order.
	if svcB.mainnetLiveEnabled {
		t.Fatal("restored stored mainnet permission")
	}
	if _, err := svcB.SignLighterOrder(ctx, acctID, ordIntent, ordPol); !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "global freeze") {
		t.Fatalf("restored order not stopped by signer: %v", err)
	}
	restoredTok, err := svcB.SignLighterAuthToken(ctx, mainAcctID, time.Now().Unix()+600)
	if err != nil || restoredTok.PublicKeyHex != mainPub.PublicKeyHex {
		t.Fatalf("post-restore SignLighterAuthToken failed: %+v err=%v", restoredTok, err)
	}

	// 9. Freeze & Delete require exact acctID proof.
	if _, err := client.UpdateLighterAPIKeyPolicy(authCtx("lighter-key", acctID, ""), acctID, LighterKeyPolicyUpdateRequest{
		MaxNotionalMicroUSD: 1_000_000_000, MaxDailyNotionalMicroUSD: 2_000_000_000, MaxLeverage: 5, Frozen: true,
	}); err != nil {
		t.Fatalf("freeze policy update: %v", err)
	}
	if _, err := client.SignLighterAuthToken(ctx, acctID, time.Now().Unix()+600); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected frozen key denied auth token, got %v", err)
	}
	if deleted, err := client.DeleteLighterAPIKey(authCtx("lighter-key", acctID, ""), acctID); err != nil || !deleted {
		t.Fatalf("DeleteLighterAPIKey: deleted=%v err=%v", deleted, err)
	}
}

func TestLighterReduceOnlyExemptsMaxLeverageAndDailyNotional(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir:             t.TempDir(),
		AllowInsecureDevKEK: true,
		RequireOwnerAuth:    false,
		FastKDF:             true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	acctID := "ven_lighter_ro_test"
	if _, err := svc.GenerateLighterAPIKey(ctx, LighterKeyRegisterRequest{
		AccountID:                acctID,
		Network:                  "testnet",
		MainAddress:              "0x226bce46f56aa7ad74399555e987ec9b03057bf1",
		L2AccountIndex:           809,
		ApiKeyIndex:              3,
		MaxNotionalMicroUSD:      100_000_000, // $100
		MaxDailyNotionalMicroUSD: 100_000_000, // $100
		MaxLeverage:              5,
	}); err != nil {
		t.Fatalf("GenerateLighterAPIKey: %v", err)
	}

	nowMs := time.Now().UnixMilli()
	expMs := nowMs + 60_000
	ordExpMs := nowMs + 3600_000
	pol := venuecrypto.LighterPolicy{Network: "testnet", MaxNotionalMicroUSD: 100_000_000, MaxLeverage: 5}

	// Non-reduce-only order with 20x > 5x max leverage MUST be denied.
	openOverLev := venuecrypto.LighterOrderIntent{
		Network: "testnet", ChainID: 300, OperationID: "open-20x", Asset: "ETH",
		EstimatedMicroUSD: 50_000_000, Leverage: 20, AccountIndex: 809, ApiKeyIndex: 3,
		MarketIndex: 0, ClientOrderIndex: 1001, BaseAmount: 200, Price: 150000,
		IsAsk: 0, OrderType: venuecrypto.LighterOrderTypeMarket, TimeInForce: venuecrypto.LighterTIFImmediateOrCancel,
		ReduceOnly: 0, Nonce: 1, ExpiredAt: expMs,
	}
	if _, err := svc.SignLighterOrder(ctx, acctID, openOverLev, pol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected non-reduce-only 20x rejected, got %v", err)
	}

	// Reduce-only close with 20x leverage and >$100 notional MUST be allowed and not consume daily budget.
	closeOverLev := openOverLev
	closeOverLev.OperationID = "close-20x"
	closeOverLev.EstimatedMicroUSD = 250_000_000 // > $100 cap
	closeOverLev.IsAsk = 1
	closeOverLev.ReduceOnly = 1
	if _, err := svc.SignLighterOrder(ctx, acctID, closeOverLev, pol); err != nil {
		t.Fatalf("expected reduce-only close allowed despite 20x > 5x & >$100 notional, got %v", err)
	}

	// Grouped reduce-only OCO TP/SL MUST also be allowed above notional cap without consuming daily budget.
	grouped := venuecrypto.LighterGroupedOrdersIntent{
		Network: "testnet", ChainID: 300, OperationID: "grp-oco", Asset: "ETH",
		EstimatedMicroUSD: 250_000_000, AccountIndex: 809, ApiKeyIndex: 3,
		GroupingType: 2, Nonce: 2, ExpiredAt: expMs,
		Orders: []venuecrypto.LighterGroupedOrderLeg{
			{MarketIndex: 0, ClientOrderIndex: 2001, BaseAmount: 200, Price: 170000, IsAsk: 1, OrderType: venuecrypto.LighterOrderTypeTakeProfit, TimeInForce: venuecrypto.LighterTIFImmediateOrCancel, ReduceOnly: 1, TriggerPrice: 170000, OrderExpiry: ordExpMs},
			{MarketIndex: 0, ClientOrderIndex: 2002, BaseAmount: 200, Price: 130000, IsAsk: 1, OrderType: venuecrypto.LighterOrderTypeStopLoss, TimeInForce: venuecrypto.LighterTIFImmediateOrCancel, ReduceOnly: 1, TriggerPrice: 130000, OrderExpiry: ordExpMs},
		},
	}
	if _, err := svc.SignLighterGroupedOrders(ctx, acctID, grouped, pol); err != nil {
		t.Fatalf("expected reduce-only grouped TP/SL allowed, got %v", err)
	}
}
