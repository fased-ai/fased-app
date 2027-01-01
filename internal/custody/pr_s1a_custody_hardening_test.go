package custody

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestPRS1APolicyNumbersAndTwoStepTokenCapsBypass(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "Policy Hardening", RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	base := w.Policy
	base.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap"}
	base.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	base.SOLCap.MaxPerTxRaw = 1_000_000_000
	base.SOLCap.MaxDailyRaw = 2_000_000_000
	base.TokenCaps = []AssetCap{{Mint: onchain.USDC, Symbol: "USDC", Decimals: 6, MaxPerTxRaw: 100_000_000, MaxDailyRaw: 200_000_000}}
	w, err = svc.UpdatePolicy(ctx, w.ID, base, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Reject negative / NaN / Inf policy numbers in both ValidateWalletPolicyNumbers and UpdatePolicy.
	badCases := []func(*WalletPolicy){
		func(p *WalletPolicy) { p.MaxDailyUSD = -1 },
		func(p *WalletPolicy) { p.MaxDailyUSD = math.NaN() },
		func(p *WalletPolicy) { p.MaxWeeklyUSD = math.Inf(1) },
		func(p *WalletPolicy) { p.AutoApproveMaxUSD = -5 },
		func(p *WalletPolicy) { p.DailyLossCapUSD = math.NaN() },
		func(p *WalletPolicy) { p.MinOrganicScore = -1 },
		func(p *WalletPolicy) { p.MinOrganicScore = 101 },
		func(p *WalletPolicy) { p.ExpiresAt = -10 },
		func(p *WalletPolicy) { p.MaxSlippageBps = 5001 },
	}
	for i, mutate := range badCases {
		cand := w.Policy
		mutate(&cand)
		if IsPolicyTighterOrEqual(w.Policy, cand) {
			t.Fatalf("case %d: invalid policy MUST NOT satisfy IsPolicyTighterOrEqual", i)
		}
		if _, uErr := svc.UpdatePolicy(ctx, w.ID, cand, true, w.Policy.PolicyHash, "owner"); !errors.Is(uErr, ErrPolicyDenied) {
			t.Fatalf("case %d: expected ErrPolicyDenied on invalid policy update, got %v", i, uErr)
		}
	}

	// 2. Enabling AllowAnySwapToken or AllowBridgeDeposits is a policy loosening (never tightening).
	loosenSwap := w.Policy
	loosenSwap.AllowAnySwapToken = true
	if IsPolicyTighterOrEqual(w.Policy, loosenSwap) {
		t.Fatal("enabling AllowAnySwapToken MUST NOT be considered tightening")
	}
	loosenBridge := w.Policy
	loosenBridge.AllowBridgeDeposits = true
	if IsPolicyTighterOrEqual(w.Policy, loosenBridge) {
		t.Fatal("enabling AllowBridgeDeposits MUST NOT be considered tightening")
	}

	// 3. Setting MaxDailyUSD > 0 without AllowAnySwapToken MUST NOT unlock un-allowlisted SPL mints!
	withUSD := w.Policy
	withUSD.MaxDailyUSD = 500
	w, err = svc.UpdatePolicy(ctx, w.ID, withUSD, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "solana.splTransferChecked",
		Destination:  w.PublicKey,
		Mint:         onchain.USDT,
		Decimals:     6,
		AmountHuman:  "10",
		EstimatedUSD: 10,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected MaxDailyUSD>0 without AllowAnySwapToken to deny un-allowlisted USDT transfer, got %v", err)
	}
}

func TestPRS1AVaultBurnGuardAndManifestBoundExecuteBatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()

	svc, err := NewService(Config{
		DataDir:          dir,
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	appSrv, err := StartSocketServerAt(svc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appSrv.Close(ctx) })
	appCli, err := NewSocketClient(appSrv.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	const ownerPass = "prs1a-vault-burn-pass-2026"
	if err := svc.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatal(err)
	}

	vault, err := appCli.CreateNativeWallet(ctx, "Cold Vault", RoleVault, OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	trader, err := appCli.CreateNativeWallet(ctx, "Hot Trader", RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []WalletPublic{vault, trader} {
		pol := target.Policy
		pol.Operations = []string{"solana.nativeTransfer", "solana.burnAndCloseTokenAccount"}
		pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaToken2022, SolanaATAProgram}
		pol.SOLCap.MaxPerTxRaw = 1_000_000_000
		pol.SOLCap.MaxDailyRaw = 2_000_000_000
		polHash := pol
		polHash.Role = target.Role
		polHash.Version = target.Policy.Version + 1
		pProof, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "policy", target.ID, ComputePolicyHash(polHash))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := appCli.UpdatePolicy(WithOwnerProof(ctx, pProof), target.ID, pol, true, target.Policy.PolicyHash, "owner"); err != nil {
			t.Fatal(err)
		}
	}

	spamPub, _, _ := ed25519.GenerateKey(rand.Reader)
	spamMint := Base58Encode(spamPub)

	// Vault burnAndCloseTokenAccount MUST be rejected at RegisterBatchManifest (requires per-tx "execute" proof).
	vaultBurnRev, err := appCli.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     vault.ID,
		Operation:    "solana.burnAndCloseTokenAccount",
		EstimatedUSD: 0.05,
		BatchBurnCloseAccounts: []BatchBurnCloseInput{
			{Mint: spamMint, AmountRaw: 10, Decimals: 6, TokenProgram: "spl-token"},
		},
	})
	if err != nil {
		t.Fatalf("PrepareReview vault burn: %v", err)
	}
	if _, err := appCli.RegisterBatchManifest(ctx, "rent-reclaim", []BatchManifestItem{
		{WalletID: vault.ID, ReviewID: vaultBurnRev.ID, Operation: vaultBurnRev.Operation, TxDigest: vaultBurnRev.TxDigest},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected Vault burnAndCloseTokenAccount rejected from execute-batch manifest, got %v", err)
	}
	// Vault burn STILL works with an explicit per-tx digest-bound "execute" proof.
	execProof, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "execute", vault.ID, vaultBurnRev.TxDigest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appCli.ExecuteNativeReview(WithOwnerProof(ctx, execProof), vault.ID, vaultBurnRev.ID, "owner"); err != nil {
		t.Fatalf("expected Vault burn with per-tx bound execute proof to succeed, got %v", err)
	}

	// Trader burnAndCloseTokenAccount succeeds via manifest-bound "execute-batch" and consumes the proof once.
	trBurnRev, err := appCli.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     trader.ID,
		Operation:    "solana.burnAndCloseTokenAccount",
		EstimatedUSD: 0.10,
		BatchBurnCloseAccounts: []BatchBurnCloseInput{
			{Mint: spamMint, AmountRaw: 5, Decimals: 6, TokenProgram: "spl-token"},
		},
	})
	if err != nil {
		t.Fatalf("PrepareReview trader burn: %v", err)
	}
	digest, err := appCli.RegisterBatchManifest(ctx, "rent-reclaim", []BatchManifestItem{
		{WalletID: trader.ID, ReviewID: trBurnRev.ID, Operation: trBurnRev.Operation, TxDigest: trBurnRev.TxDigest},
	})
	if err != nil {
		t.Fatalf("RegisterBatchManifest trader burn: %v", err)
	}
	batchProof, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "execute-batch", "*", digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appCli.ExecuteNativeReview(WithOwnerProof(ctx, batchProof), trader.ID, trBurnRev.ID, "rent-reclaim"); err != nil {
		t.Fatalf("expected trader burn with manifest-bound execute-batch to succeed, got %v", err)
	}
}

func TestPRS1AEVMCapsAllowlistGasCrossChainAndArchived(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// 1. IsEVMPolicyTighterOrEqual: Archived un-archive, TokenCaps widening, MaxPerTxWei > MaxDailyWei.
	basePol := defaultEVMPolicy(EVMRoleTrading, nil)
	basePol.Archived = true
	unarchPol := basePol
	unarchPol.Archived = false
	if IsEVMPolicyTighterOrEqual(basePol, unarchPol) {
		t.Fatal("un-archiving an EVM wallet MUST NOT satisfy IsEVMPolicyTighterOrEqual")
	}
	basePol.Archived = false
	basePol.TokenCaps = []EVMAssetCap{{Contract: "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", Symbol: "USDC", Decimals: 6, MaxPerTxRaw: "100000000", MaxDailyRaw: "200000000"}}
	widerCap := basePol
	widerCap.TokenCaps = []EVMAssetCap{{Contract: "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", Symbol: "USDC", Decimals: 6, MaxPerTxRaw: "200000000", MaxDailyRaw: "200000000"}}
	if IsEVMPolicyTighterOrEqual(basePol, widerCap) {
		t.Fatal("widening EVM ERC-20 TokenCaps MUST NOT satisfy IsEVMPolicyTighterOrEqual")
	}

	// 2. EIP-712 Allowlist enforcement.
	validDomains := []EVMSignTypedDataRequest{
		{
			Domain:      venuecrypto.EIP712Domain{Name: "HyperliquidSignTransaction", Version: "1", ChainID: big.NewInt(42161), VerifyingContract: "0x0000000000000000000000000000000000000000"},
			PrimaryType: "HyperliquidTransaction:Withdraw",
		},
		{
			Domain:      venuecrypto.EIP712Domain{Name: "ClobAuthDomain", Version: "1", ChainID: big.NewInt(137)},
			PrimaryType: "ClobAuth",
		},
		{
			Domain:      venuecrypto.EIP712Domain{Name: "Polymarket CTF Exchange", Version: "2", ChainID: big.NewInt(137), VerifyingContract: venuecrypto.CTFExchange},
			PrimaryType: "Order",
		},
	}
	for i, req := range validDomains {
		if err := ValidateAllowedEVMTypedData(req.Domain, req.PrimaryType); err != nil {
			t.Fatalf("allowlisted EIP-712 case %d rejected: %v", i, err)
		}
	}
	blockedDomains := []EVMSignTypedDataRequest{
		{Domain: venuecrypto.EIP712Domain{Name: "Polymarket CTF Exchange", Version: "1", ChainID: big.NewInt(137), VerifyingContract: polymarketPolygonCTFExchange}, PrimaryType: "Order"},
		{Domain: venuecrypto.EIP712Domain{Name: "Polymarket CTF Exchange", Version: "2", ChainID: big.NewInt(137), VerifyingContract: venuecrypto.PositionExchange}, PrimaryType: "Order"},
		{Domain: venuecrypto.EIP712Domain{Name: "USD Coin", Version: "2", ChainID: big.NewInt(1), VerifyingContract: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"}, PrimaryType: "Permit"},
		{Domain: venuecrypto.EIP712Domain{Name: "Permit2", Version: "1", ChainID: big.NewInt(42161), VerifyingContract: "0x000000000022d473030f116ddee9f6b43ac78ba3"}, PrimaryType: "PermitSingle"},
		{Domain: venuecrypto.EIP712Domain{Name: "Seaport", Version: "1.6", ChainID: big.NewInt(1), VerifyingContract: "0x0000000000000068f116a894984e2db1123eb395"}, PrimaryType: "OrderComponents"},
		{Domain: venuecrypto.EIP712Domain{Name: "Exchange", Version: "1", ChainID: big.NewInt(1337), VerifyingContract: "0x0000000000000000000000000000000000000000"}, PrimaryType: "Agent"},
		{Domain: venuecrypto.EIP712Domain{Name: "HyperliquidSignTransaction", Version: "1", ChainID: big.NewInt(42161), VerifyingContract: "0x0000000000000000000000000000000000000000", HasSalt: true}, PrimaryType: "HyperliquidTransaction:Withdraw"},
		{Domain: venuecrypto.EIP712Domain{Name: "Polymarket CTF Exchange", Version: "1", ChainID: big.NewInt(137), VerifyingContract: "0x1111111111111111111111111111111111111111"}, PrimaryType: "Order"},
	}
	for i, req := range blockedDomains {
		if err := ValidateAllowedEVMTypedData(req.Domain, req.PrimaryType); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("blocked EIP-712 case %d should fail with ErrPolicyDenied, got %v", i, err)
		}
	}

	// 3. Cross-chain Mainnet daily spend reservation, gas-in-cap check, and ERC-20 TokenCaps on SendEVMTransfer.
	var currentChainHex atomic.Value
	currentChainHex.Store("0x2105") // 8453 Base
	var failBroadcast atomic.Bool
	var confirmedHash atomic.Value
	var nonce atomic.Uint64
	evmRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		switch {
		case strings.Contains(body, `"eth_chainId"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"`+currentChainHex.Load().(string)+`"}`), nil
		case strings.Contains(body, `"eth_getBalance"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"0xde0b6b3a7640000"}`), nil // 1 ETH
		case strings.Contains(body, `"eth_getTransactionCount"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"0x`+strconv.FormatUint(nonce.Load(), 16)+`"}`), nil
		case strings.Contains(body, `"eth_gasPrice"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"0x3b9aca00"}`), nil // 1 gwei
		case strings.Contains(body, `"eth_call"`):
			// balanceOf -> 200 USDC (200_000_000 = 0xbebc200)
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"0x000000000000000000000000000000000000000000000000000000000bebc200"}`), nil
		case strings.Contains(body, `"eth_sendRawTransaction"`):
			if failBroadcast.Load() {
				return nil, errors.New("network timeout after packet sent")
			}
			var request struct{ Params []string }
			if err := json.Unmarshal(raw, &request); err != nil || len(request.Params) != 1 {
				return nil, errors.New("invalid mock transaction")
			}
			signed, err := hex.DecodeString(strings.TrimPrefix(request.Params[0], "0x"))
			if err != nil {
				return nil, err
			}
			hash := venuecrypto.Keccak256(signed)
			nonce.Add(1)
			confirmedHash.Store("0x" + hex.EncodeToString(hash[:]))
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"0x`+hex.EncodeToString(hash[:])+`"}`), nil
		case strings.Contains(body, `"eth_getTransactionReceipt"`):
			if hash, ok := confirmedHash.Load().(string); ok && strings.Contains(body, hash) {
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"transactionHash":"`+hash+`","status":"0x1"}}`), nil
			}
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
		default:
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"0x1"}`), nil
		}
	})

	svc, err := NewService(Config{
		DataDir:             t.TempDir(),
		FixtureMode:         false,
		AllowMainnetCustody: true,
		AllowLoopbackRPC:    true,
		RPCTransport:        evmRT,
		FastKDF:             true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	if _, err := svc.SetDefaultEVMRPC(ctx, "http://127.0.0.1:18545", "", "owner"); err != nil {
		t.Fatal(err)
	}
	trader, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "EVM Trader", Role: EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	vault, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "EVM Vault", Role: EVMRoleVault})
	if err != nil {
		t.Fatal(err)
	}

	const usdcBase = "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
	pol := trader.Policy
	pol.MaxPerTxWei = "60000000000000000" // 0.06 ETH
	pol.MaxDailyWei = "90000000000000000" // 0.09 ETH across ALL Mainnet chains jointly
	pol.TokenCaps = []EVMAssetCap{{Contract: usdcBase, Symbol: "USDC", Decimals: 6, MaxPerTxRaw: "50000000", MaxDailyRaw: "75000000"}}
	trader, err = svc.UpdateEVMPolicy(ctx, trader.ID, pol, true, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// Excessive GasLimit MUST fail closed.
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		To:        vault.Handle,
		AmountEth: "0.01",
		GasLimit:  MaxEVMGasLimit + 1,
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected GasLimit > MaxEVMGasLimit rejected, got %v", err)
	}

	// Spend 0.05 ETH on Base (8453).
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:   8453,
		To:        vault.Handle,
		AmountEth: "0.05",
	}, "owner"); err != nil {
		t.Fatalf("Base 0.05 ETH send failed: %v", err)
	}
	// Switching to Arbitrum (42161) and trying to spend another 0.05 ETH MUST fail cross-chain Mainnet daily cap (0.05 + 0.05 > 0.09)!
	currentChainHex.Store("0xa4b1") // 42161 Arbitrum One
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:   42161,
		To:        vault.Handle,
		AmountEth: "0.05",
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected cross-chain Mainnet daily cap denial (Base + Arbitrum > 0.09 ETH), got %v", err)
	}

	// ERC-20 TokenCaps on Base: 60 USDC > 50 USDC per-tx cap rejected; 40 USDC succeeds; ambiguous timeout on 2nd 40 USDC preserves cap!
	currentChainHex.Store("0x2105") // 8453 Base
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:       8453,
		To:            vault.Handle,
		TokenContract: usdcBase,
		Decimals:      6,
		AmountEth:     "60",
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ERC-20 per-tx cap rejection (60 > 50), got %v", err)
	}
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:       8453,
		To:            vault.Handle,
		TokenContract: usdcBase,
		Decimals:      6,
		AmountEth:     "40",
	}, "owner"); err != nil {
		t.Fatalf("expected 40 USDC ERC-20 send to succeed, got %v", err)
	}
	// Second 40 USDC exceeds 75 USDC daily cap (40 + 40 > 75).
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:       8453,
		To:            vault.Handle,
		TokenContract: usdcBase,
		Decimals:      6,
		AmountEth:     "40",
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ERC-20 daily cap rejection (40+40 > 75), got %v", err)
	}
	// Ambiguous network timeout on 25 USDC still keeps reservation (40+25=65; another 20 > 75 rejected!).
	failBroadcast.Store(true)
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:       8453,
		To:            vault.Handle,
		TokenContract: usdcBase,
		Decimals:      6,
		AmountEth:     "25",
	}, "owner"); err == nil {
		t.Fatal("expected broadcast timeout error")
	}
	failBroadcast.Store(false)
	// Reconciliation can independently deny the next send. Verify the cap
	// actually retained the ambiguous debit before checking the denial.
	var spent string
	if err := svc.db.QueryRowContext(ctx, "SELECT spent_raw FROM evm_token_daily_usage WHERE wallet_id=? AND chain_id=8453", trader.ID).Scan(&spent); err != nil || spent != "65000000" {
		t.Fatalf("token usage %q: %v", spent, err)
	}
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:       8453,
		To:            vault.Handle,
		TokenContract: usdcBase,
		Decimals:      6,
		AmountEth:     "20",
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ambiguous broadcast to preserve pre-broadcast ERC-20 reservation (40+25+20 > 75), got %v", err)
	}
}

func TestPRS1ASolanaRPCFreezeAuthorityALTCustomGenesisWitnessAndSchemaV5(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	bh := Base58Encode([]byte{3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34})
	frozenMintPub, _, _ := ed25519.GenerateKey(rand.Reader)
	frozenMint := Base58Encode(frozenMintPub)
	cleanMintPub, _, _ := ed25519.GenerateKey(rand.Reader)
	cleanMint := Base58Encode(cleanMintPub)
	altPub, _, _ := ed25519.GenerateKey(rand.Reader)
	altKey := Base58Encode(altPub)

	var walletOwnerAddr atomic.Value
	walletOwnerAddr.Store("")

	makeMintAccountB64 := func(hasFreeze bool) string {
		raw := make([]byte, 82)
		raw[44] = 6 // decimals
		raw[45] = 1 // is_initialized
		if hasFreeze {
			binary.LittleEndian.PutUint32(raw[46:50], 1)
			raw[50] = 9 // non-zero freeze authority
		}
		return base64.StdEncoding.EncodeToString(raw)
	}
	makeALTAccountB64 := func(addrs ...string) string {
		raw := make([]byte, solanaALTHeaderBytes+32*len(addrs))
		binary.LittleEndian.PutUint32(raw[0:4], 1)
		binary.LittleEndian.PutUint64(raw[4:12], math.MaxUint64)
		for i, a := range addrs {
			k, _ := onchain.Key(a)
			copy(raw[solanaALTHeaderBytes+i*32:], k)
		}
		return base64.StdEncoding.EncodeToString(raw)
	}

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		switch {
		case strings.Contains(body, `"getGenesisHash"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d"}`), nil
		case strings.Contains(body, `"getVersion"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"solana-core":"2.0.0"}}`), nil
		case strings.Contains(body, `"getSlot"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":123}`), nil
		case strings.Contains(body, `"getLatestBlockhash"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"blockhash":"`+bh+`","lastValidBlockHeight":500}}}`), nil
		case strings.Contains(body, `"getRecentPrioritizationFees"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":[]}`), nil
		case strings.Contains(body, `"getAccountInfo"`) && strings.Contains(body, frozenMint):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"owner":"`+SolanaTokenProgram+`","data":["`+makeMintAccountB64(true)+`","base64"]}}}`), nil
		case strings.Contains(body, `"getAccountInfo"`) && strings.Contains(body, cleanMint):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"owner":"`+SolanaTokenProgram+`","data":["`+makeMintAccountB64(false)+`","base64"]}}}`), nil
		case strings.Contains(body, `"getAccountInfo"`) && strings.Contains(body, altKey):
			ownerStr, _ := walletOwnerAddr.Load().(string)
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"owner":"`+solanaALTProgramID+`","executable":false,"data":["`+makeALTAccountB64(ownerStr)+`","base64"]}}}`), nil
		case strings.Contains(body, `"simulateTransaction"`):
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":{"err":null}}}`), nil
		case strings.Contains(body, `"sendTransaction"`):
			// Simulate lying primary RPC returning -32002 on Mainnet outgoing tx!
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"Transaction simulation failed: custom error"}}`), nil
		default:
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
		}
	})

	// 1. Custom/empty genesis clusters MUST be blocked when mainnet custody is locked or forbidden.
	lockedSvc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: false, ForbidMainnetCustody: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lockedSvc.Close() })
	for _, cl := range []string{"mainnet-beta", "custom", ""} {
		if !lockedSvc.mainnetCustodyBlocked(WalletPublic{Custody: CustodyNativeSigner, RPC: WalletRPCStatus{Cluster: cl}}, "solana.nativeTransfer") {
			t.Fatalf("expected cluster %q blocked under ForbidMainnetCustody", cl)
		}
	}
	if lockedSvc.mainnetCustodyBlocked(WalletPublic{Custody: CustodyNativeSigner, RPC: WalletRPCStatus{Cluster: "devnet"}}, "solana.nativeTransfer") {
		t.Fatal("devnet should remain allowed under ForbidMainnetCustody")
	}

	// 2. Verify schema v5 tables and indexes exist in custody.sqlite.
	var idxCount int
	if err := lockedSvc.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ('idx_reviews_expires_at', 'idx_evm_ledger_wallet')`).Scan(&idxCount); err != nil || idxCount != 2 {
		t.Fatalf("expected custody schema v5 indexes created, got count=%d err=%v", idxCount, err)
	}
	var tblName string
	if err := lockedSvc.db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'evm_token_daily_usage'`).Scan(&tblName); err != nil || tblName != "evm_token_daily_usage" {
		t.Fatalf("expected evm_token_daily_usage table created, got %q err=%v", tblName, err)
	}

	// 3. Live RPC-backed service (Mainnet allowed) testing on-chain freeze authority, ALT owner smuggling,
	//    USDT EstimatedUSD floor, AllowBridgeDeposits policy gate, and lying-RPC LedgerUnknown hold!
	svc, err := NewService(Config{
		DataDir:             t.TempDir(),
		FixtureMode:         false,
		AllowMainnetCustody: true,
		AllowLoopbackRPC:    true,
		RPCTransport:        rt,
		FastKDF:             true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "Mainnet Guard", RoleTrading, "http://127.0.0.1:18899")
	if err != nil {
		t.Fatal(err)
	}
	walletOwnerAddr.Store(w.PublicKey)

	peerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	peerAddr := Base58Encode(peerPub)
	extPub, _, _ := ed25519.GenerateKey(rand.Reader)
	extAddr := Base58Encode(extPub)
	pol := w.Policy
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap", "jupiter.triggerV1"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	pol.AllowAnySwapToken = true
	pol.BlockFreezeAuthority = true
	pol.MaxSlippageBps = 100
	pol.MaxDailyUSD = 100
	pol.SOLCap.MaxPerTxRaw = 2_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	pol.Destinations = []string{peerAddr}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// 3a. On-chain freeze authority MUST block jupiter.swap even when caller lies (OutputFreezeAuthority=false)!
	poolPub, _, _ := ed25519.GenerateKey(rand.Reader)
	srcATA, _ := onchain.TokenAccount(w.PublicKey, onchain.SOL)
	frozenATA, _ := onchain.TokenAccount(w.PublicKey, frozenMint)
	routeData := make([]byte, 39)
	copy(routeData[:8], []byte{187, 100, 250, 204, 49, 196, 175, 20})
	binary.LittleEndian.PutUint64(routeData[8:], 100_000_000)
	binary.LittleEndian.PutUint64(routeData[16:], 50_000_000)
	binary.LittleEndian.PutUint16(routeData[24:], 50)
	binary.LittleEndian.PutUint32(routeData[30:], 1)
	_, err = svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:              w.ID,
		Operation:             "jupiter.swap",
		OutputMint:            frozenMint,
		OutputFreezeAuthority: false, // caller lies!
		EstimatedUSD:          20,
		JupiterQuote: &onchain.Quote{
			Version:        onchain.Version,
			Owner:          w.PublicKey,
			Blockhash:      bh,
			InputMint:      onchain.SOL,
			OutputMint:     frozenMint,
			Amount:         "100000000",
			Output:         "50000000",
			SlippageBPS:    50,
			MaxFeeLamports: 100_000,
			Instructions: []onchain.Instruction{{
				ProgramID: SolanaJupiterV6Program,
				Accounts: []onchain.Meta{
					{Pubkey: w.PublicKey, IsSigner: true, IsWritable: true},
					{Pubkey: srcATA, IsWritable: true},
					{Pubkey: frozenATA, IsWritable: true},
					{Pubkey: onchain.SOL},
					{Pubkey: frozenMint},
					{Pubkey: SolanaTokenProgram},
					{Pubkey: SolanaTokenProgram},
					{Pubkey: SolanaJupiterV6Program},
					{Pubkey: onchain.EventAuthority},
					{Pubkey: SolanaJupiterV6Program},
					{Pubkey: Base58Encode(poolPub), IsWritable: true},
				},
				Data: base64.StdEncoding.EncodeToString(routeData),
			}},
		},
	})
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "on-chain freeze authority") {
		t.Fatalf("expected signer RPC freeze authority rejection despite OutputFreezeAuthority=false, got %v", err)
	}

	// 3b. v0 Trigger tx whose ALT writable index resolves to wallet owner MUST fail closed!
	_, ownerPK, _ := ValidateSolanaPublicAddress(w.PublicKey)
	solKey, _ := onchain.Key(onchain.SOL)
	usdcKey, _ := onchain.Key(onchain.USDC)
	trigKey, _ := onchain.Key(onchain.JupiterTriggerV1)
	altRawKey, _ := onchain.Key(altKey)
	initData := make([]byte, 33)
	copy(initData[:8], onchain.DiscJupiterTriggerInitOrder[:])
	binary.LittleEndian.PutUint64(initData[8:16], 1)
	binary.LittleEndian.PutUint64(initData[16:24], 50_000_000)
	binary.LittleEndian.PutUint64(initData[24:32], 10_000_000)
	var bh32 [32]byte
	bhDec, _ := Base58Decode(bh)
	copy(bh32[:], bhDec)
	v0Msg := []byte{0x80, 1, 0, 3, 4}
	v0Msg = append(v0Msg, ownerPK[:]...)
	v0Msg = append(v0Msg, solKey...)
	v0Msg = append(v0Msg, usdcKey...)
	v0Msg = append(v0Msg, trigKey...)
	v0Msg = append(v0Msg, bh32[:]...)
	v0Msg = append(v0Msg, 1, 3, 3, 0, 1, 2, byte(len(initData)))
	v0Msg = append(v0Msg, initData...)
	v0Msg = append(v0Msg, 1) // 1 ALT
	v0Msg = append(v0Msg, altRawKey...)
	v0Msg = append(v0Msg, 1, 0) // writable index 0 -> ownerPubkey!
	v0Msg = append(v0Msg, 0)    // 0 readonly
	v0Pkt := append([]byte{1}, make([]byte, 64)...)
	v0Pkt = append(v0Pkt, v0Msg...)
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:            w.ID,
		Operation:           "jupiter.triggerV1",
		Mint:                onchain.SOL,
		OutputMint:          onchain.USDC,
		Decimals:            9,
		AmountRaw:           50_000_000,
		EstimatedUSD:        10,
		RawUnsignedTxBase64: base64.StdEncoding.EncodeToString(v0Pkt),
	}); !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "illegally references wallet owner") {
		t.Fatalf("expected ALT owner smuggling rejection, got %v", err)
	}

	// 3c. EstimatedUSD floor: caller claiming $0.01 for 500 USDT MUST be priced at $500 and hit MaxDailyUSD=$100!
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "solana.splTransferChecked",
		Destination:  peerAddr,
		Mint:         onchain.USDT,
		Decimals:     6,
		AmountRaw:    500_000_000, // 500 USDT
		EstimatedUSD: 0.01,        // caller under-reports!
	}); err != nil {
		// Note: PrepareReview computes EstimatedUSD=500; verify review.EstimatedUSD >= 500 (and ExecuteNativeReview enforces MaxDailyUSD=100).
		t.Fatalf("unexpected error preparing USDT transfer: %v", err)
	} else {
		revs, _, _, _ := svc.ListActivity(ctx, w.ID)
		if len(revs) == 0 || revs[0].EstimatedUSD < 499.9 {
			t.Fatalf("expected USDT EstimatedUSD floor >= 500 despite caller 0.01, got %+v", revs)
		}
		if _, execErr := svc.ExecuteNativeReview(ctx, w.ID, revs[0].ID, "owner"); !errors.Is(execErr, ErrPolicyDenied) {
			t.Fatalf("expected ExecuteNativeReview to block 500 USDT against MaxDailyUSD=100, got %v", execErr)
		}
	}

	// 3d. AllowBridgeDeposit without Policy.AllowBridgeDeposits MUST fail; once enabled, SimPreview includes warning.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:           w.ID,
		Operation:          "solana.nativeTransfer",
		Destination:        extAddr,
		AmountHuman:        "0.05",
		AllowBridgeDeposit: true,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected AllowBridgeDeposit denied without policy opt-in, got %v", err)
	}
	polBridge := w.Policy
	polBridge.AllowBridgeDeposits = true
	w, err = svc.UpdatePolicy(ctx, w.ID, polBridge, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	bRev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:           w.ID,
		Operation:          "solana.nativeTransfer",
		Destination:        extAddr,
		AmountHuman:        "0.05",
		AllowBridgeDeposit: true,
	})
	if err != nil {
		t.Fatalf("PrepareReview bridge with opt-in: %v", err)
	}
	hasBridgeWarn := false
	if bRev.SimPreview != nil {
		for _, warn := range bRev.SimPreview.Warnings {
			if strings.Contains(warn, "bypasses wallet allowlist") {
				hasBridgeWarn = true
			}
		}
	}
	if !hasBridgeWarn {
		t.Fatalf("expected SimPreview allowlist-bypass warning on bridge review, got %+v", bRev.SimPreview)
	}

	// 3e. Mainnet lying primary RPC returning -32002 on outgoing value op MUST stay LedgerUnknown (preserving daily cap)!
	led, sendErr := svc.ExecuteNativeReview(ctx, w.ID, bRev.ID, "owner")
	if sendErr == nil || led.State != LedgerUnknown {
		t.Fatalf("expected Mainnet outgoing -32002 to hold reservation as LedgerUnknown, got state=%q err=%v", led.State, sendErr)
	}
	wAfter, _ := svc.GetWallet(ctx, w.ID)
	if wAfter.DailyReservedLamports == 0 {
		t.Fatal("expected daily SOL cap reservation held while Mainnet outgoing tx is LedgerUnknown")
	}
	_ = hex.EncodeToString // keep import clean if needed
}
