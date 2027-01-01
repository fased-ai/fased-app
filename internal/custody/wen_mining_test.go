package custody

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestRoleWENMiningPolicyCapsAndApprovalModes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Create dedicated RoleMining wallet on Devnet.
	mineWallet, err := svc.CreateNativeWallet(ctx, "Devnet Miner", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	// Configure bounded_auto with Devnet WEN mining policy (0.05 SOL/round, 0.15 SOL/day).
	miningPol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 25.0,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap: AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 60_000_000,
			MaxDailyRaw: 150_000_000,
		},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   150_000_000,
			AllowedStrategies:     []string{"wide", "center"},
			AutoClaim:             true,
		},
	}
	mineWallet, err = svc.UpdatePolicy(ctx, mineWallet.ID, miningPol, true, mineWallet.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy RoleMining: %v", err)
	}

	// Mainnet WEN mining policy update MUST be hard-rejected while WENMiningMainnetProgramID is empty.
	badMainnet := mineWallet.Policy
	badMainnet.Mining = &MiningPolicy{
		Cluster:               "mainnet-beta",
		ProgramID:             onchain.WENMiningDevnetProgramID,
		LedgerID:              onchain.WENMiningDevnetLedgerID,
		ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
		MaxSOLPerRoundLamport: 20_000_000,
		AllowMainnet:          true,
	}
	if _, err := svc.UpdatePolicy(ctx, mineWallet.ID, badMainnet, true, mineWallet.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for Mainnet WEN mining policy, got %v", err)
	}

	// Generic trading bots CANNOT use RoleMining wallets even with Auto policy.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    mineWallet.ID,
		Operation:   "solana.nativeTransfer",
		Destination: mineWallet.PublicKey,
		AmountRaw:   10_000_000,
		IsBotOrAuto: true,
	}); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied for generic bot on RoleMining wallet, got %v", err)
	}

	// RoleVault CANNOT execute mining operations.
	vaultW, err := svc.CreateNativeWallet(ctx, "Vault", RoleVault, OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  vaultW.ID,
		Operation: MiningOpCommit,
		WENMining: &WENMiningRequest{
			RoundSlot:      101,
			ShardID:        0,
			Selection:      2,
			AmountLamports: 20_000_000,
		},
	}); err == nil {
		t.Fatal("expected RoleVault mining denial")
	}

	// Unallowed strategy rejected.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  mineWallet.ID,
		Operation: MiningOpCommit,
		WENMining: &WENMiningRequest{
			RoundSlot:      101,
			ShardID:        0,
			Selection:      2,
			AmountLamports: 20_000_000,
			StrategyID:     "trend_up",
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for unallowed strategy, got %v", err)
	}

	// Valid bounded_auto commit executes cleanly within per-round cap (30M <= 50M).
	rev1, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    mineWallet.ID,
		Operation:   MiningOpCommit,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			RoundSlot:      101,
			ShardID:        0,
			Selection:      2,
			AmountLamports: 30_000_000,
			StrategyID:     "wide",
		},
	})
	if err != nil {
		t.Fatalf("PrepareReview mining.wen.commit failed: %v", err)
	}
	if !allowMiningAutonomousExecution(mineWallet, rev1, "task:tsk-mine-1") {
		t.Fatal("expected allowMiningAutonomousExecution=true for RoleMining bounded_auto")
	}
	led1, err := svc.ExecuteNativeReview(ctx, mineWallet.ID, rev1.ID, "task:tsk-mine-1")
	if err != nil || led1.State != LedgerConfirmed {
		t.Fatalf("ExecuteNativeReview failed: state=%s err=%v", led1.State, err)
	}

	// Second commit in SAME round exceeding 50M total (30M + 25M = 55M > 50M) MUST be denied.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  mineWallet.ID,
		Operation: MiningOpCommit,
		WENMining: &WENMiningRequest{
			RoundSlot:      101,
			ShardID:        0,
			Selection:      1,
			AmountLamports: 25_000_000,
			StrategyID:     "center",
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected per-round cap rejection (55M > 50M), got %v", err)
	}

	// Semi-Auto permits unattended AutoClaim, but refuses unattended Commit.
	semiPol := mineWallet.Policy
	semiPol.ApprovalMode = ApprovalSemiAuto
	semiWallet, err := svc.UpdatePolicy(ctx, mineWallet.ID, semiPol, false, mineWallet.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("tighten to Semi-Auto: %v", err)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    semiWallet.ID,
		Operation:   MiningOpCommit,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			RoundSlot:      102,
			ShardID:        0,
			Selection:      2,
			AmountLamports: 20_000_000,
		},
	}); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied for Semi-Auto unattended commit, got %v", err)
	}
	claimRev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    semiWallet.ID,
		Operation:   MiningOpClaim,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			RoundSlot:   101,
			ShardID:     0,
			Page:        0,
			EntriesMask: 0x01,
		},
	})
	if err != nil {
		t.Fatalf("expected Semi-Auto unattended AutoClaim allowed, got %v", err)
	}
	if !allowMiningAutonomousExecution(semiWallet, claimRev, "mining-engine") {
		t.Fatal("expected allowMiningAutonomousExecution=true for Semi-Auto AutoClaim")
	}

	// Reveal, ClaimSAT, ClaimBTC, Stake/Activate/ClaimStaking/Unstake, and Session Deposit.
	saltHex := "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"
	for _, tc := range []struct {
		name string
		op   string
		req  WENMiningRequest
		auto bool
	}{
		{"reveal", MiningOpReveal, WENMiningRequest{RoundSlot: 101, ShardID: 0, Page: 0, EntryRow: 0, Selection: 2, SaltHex: saltHex}, true},
		{"claim_sat", MiningOpClaimSat, WENMiningRequest{RoundSlot: 101, ShardID: 0, Page: 0, EntryRow: 0, CreateATA: true}, true},
		{"claim_btc", MiningOpClaimBtc, WENMiningRequest{RoundSlot: 101, ShardID: 0, Page: 0, EntryRow: 0, BtcMint: onchain.WENMiningDevnetBTCMint, CreateATA: true}, true},
		{"claim_staking", MiningOpClaimStaking, WENMiningRequest{BtcMint: onchain.WENMiningDevnetBTCMint, CreateATA: true}, true},
		{"stake", MiningOpStake, WENMiningRequest{SatAmountAtoms: onchain.WENMiningMinStakeAtoms}, false},
		{"activate", MiningOpActivateStake, WENMiningRequest{}, false},
		{"unstake", MiningOpUnstake, WENMiningRequest{SatAmountAtoms: onchain.WENMiningMinStakeAtoms, CreateATA: true}, false},
		{"sess_deposit", MiningOpSession, WENMiningRequest{SessionAction: "deposit", SessionRef: 7, AmountLamports: 15_000_000}, false},
	} {
		rev, pErr := svc.PrepareReview(ctx, PrepareReviewRequest{
			WalletID:    semiWallet.ID,
			Operation:   tc.op,
			IsBotOrAuto: tc.auto,
			WENMining:   &tc.req,
		})
		if pErr != nil {
			t.Fatalf("%s PrepareReview failed: %v", tc.name, pErr)
		}
		actor := "owner"
		if tc.auto {
			actor = "mining-engine"
		}
		led, eErr := svc.ExecuteNativeReview(ctx, semiWallet.ID, rev.ID, actor)
		if eErr != nil || led.State != LedgerConfirmed {
			t.Fatalf("%s ExecuteNativeReview failed: state=%s err=%v", tc.name, led.State, eErr)
		}
	}

	// Autonomous Stake on Semi-Auto MUST be rejected.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    semiWallet.ID,
		Operation:   MiningOpStake,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{SatAmountAtoms: onchain.WENMiningMinStakeAtoms},
	}); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied for autonomous stake, got %v", err)
	}
}

func buildTestWENMiningManifestEnvelope(t *testing.T, priv ed25519.PrivateKey, _ ed25519.PublicKey, keyID string, payload onchain.WENMiningManifestPayload) []byte {
	t.Helper()
	payloadRaw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	msg := make([]byte, 0, len(onchain.WENMiningManifestDomain)+len(payloadRaw))
	msg = append(msg, []byte(onchain.WENMiningManifestDomain)...)
	msg = append(msg, payloadRaw...)
	sig := ed25519.Sign(priv, msg)
	env := onchain.WENMiningManifestEnvelope{
		Version:   1,
		KeyID:     keyID,
		Payload:   json.RawMessage(payloadRaw),
		Signature: sig,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func buildTestWENMiningRuntimeAccount(t *testing.T, ledgerID, mintID, btcMintID string) []byte {
	t.Helper()
	var body bytes.Buffer
	writeKey := func(b58 string) {
		pk, err := onchain.Key(b58)
		if err != nil {
			t.Fatalf("invalid key %s: %v", b58, err)
		}
		body.Write(pk)
	}
	writeU64 := func(v uint64) {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], v)
		body.Write(b[:])
	}
	writeKey(ledgerID)
	writeU64(0) // epoch
	for range 3 {
		writeKey(ledgerID) // admins[3]
	}
	for range 3 {
		writeKey(ledgerID) // recorders[3]
	}
	body.WriteByte(2) // quorumThreshold
	writeKey(mintID)
	writeKey(btcMintID)
	body.WriteByte(0)        // phase
	body.Write([]byte{0, 0}) // paused, bootstrapWinddown
	writeU64(0)              // awarded
	writeU64(0)              // pending
	writeU64(0)              // boostAwarded
	writeU64(0)              // boostPending
	body.WriteByte(0)        // boostRetired
	body.WriteByte(0)        // latestSlot None
	body.WriteByte(0)        // settledSlot None
	writeU64(0)              // bootstrapGross
	writeU64(0)              // lpSol
	writeU64(0)              // lpSat
	writeU64(0)              // operating
	writeU64(0)              // normalFrom
	writeU64(0)              // graduatedAt
	writeKey(ledgerID)       // pool
	writeKey(ledgerID)       // btcPool
	writeU64(onchain.WENMiningDefaultLPSolMin)
	writeU64(onchain.WENMiningDefaultLPSatMin)

	out := make([]byte, onchain.WENMiningSpaceRuntime)
	copy(out[:8], onchain.WENMiningMagicRuntime)
	binary.LittleEndian.PutUint32(out[8:12], uint32(body.Len()))
	copy(out[12:], body.Bytes())
	return out
}

func TestCustodyMainnetUnlockRequiresManifestPlusLiveBPFPlusOwnerStepUp(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 11, 27, 20, 0, 0, 0, time.UTC)

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyHash := sha256.Sum256(pub)
	keyID := hex.EncodeToString(keyHash[:])
	keys := map[string]string{keyID: hex.EncodeToString(pub)}

	elf := bytes.Repeat([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0}, 16) // 128 bytes
	elfSum := sha256.Sum256(elf)
	elfHex := hex.EncodeToString(elfSum[:])

	authPub := onchain.WENMiningDevnetLedgerID
	authPK, err := onchain.Key(authPub)
	if err != nil {
		t.Fatal(err)
	}
	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, err := onchain.WENMiningMintPDA(progID, ledgerID)
	if err != nil {
		t.Fatal(err)
	}
	btcMintID := onchain.WENMiningMainnetBTCMint

	progDataAddr, err := onchain.BPFLoaderProgramDataPDA(progID)
	if err != nil {
		t.Fatal(err)
	}
	progDataPK, _ := onchain.Key(progDataAddr)
	rtAddr, err := onchain.WENMiningRuntimePDA(progID, ledgerID)
	if err != nil {
		t.Fatal(err)
	}

	genesisResp := SolanaMainnetGenesis
	trailingByte := byte(0)
	corruptELF := false
	overrideAuth := authPK
	runtimeLedger := ledgerID
	bh := Base58Encode([]byte{7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38})

	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = genesisResp
		case "getBalance":
			res = map[string]any{"value": 5_000_000_000}
		case "getLatestBlockhash":
			res = map[string]any{"value": map[string]any{"blockhash": bh}}
		case "simulateTransaction":
			res = map[string]any{"value": map[string]any{"err": nil}}
		case "sendTransaction":
			res = "5xMainnetWENSig11111111111111111111111111111"
		case "getSignatureStatuses":
			res = map[string]any{"value": []any{map[string]any{"confirmationStatus": "finalized", "err": nil}}}
		case "getMultipleAccounts":
			var addrs []string
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params[0], &addrs)
			}
			progAcct := make([]byte, 36)
			binary.LittleEndian.PutUint32(progAcct[:4], 2)
			copy(progAcct[4:36], progDataPK)

			pdAcct := make([]byte, 45+len(elf)+32)
			binary.LittleEndian.PutUint32(pdAcct[:4], 3)
			binary.LittleEndian.PutUint64(pdAcct[4:12], 320_000_000)
			pdAcct[12] = 1
			copy(pdAcct[13:45], overrideAuth)
			copy(pdAcct[45:45+len(elf)], elf)
			if corruptELF {
				pdAcct[45] ^= 0xff
			}
			pdAcct[len(pdAcct)-1] = trailingByte

			rtAcct := buildTestWENMiningRuntimeAccount(t, runtimeLedger, mintID, btcMintID)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				switch a {
				case progID:
					vals = append(vals, map[string]any{
						"owner":      onchain.BPFLoaderUpgradeableID,
						"lamports":   1_000_000,
						"executable": true,
						"data":       []string{base64.StdEncoding.EncodeToString(progAcct), "base64"},
					})
				case progDataAddr:
					vals = append(vals, map[string]any{
						"owner":      onchain.BPFLoaderUpgradeableID,
						"lamports":   1_000_000,
						"executable": false,
						"data":       []string{base64.StdEncoding.EncodeToString(pdAcct), "base64"},
					})
				case rtAddr:
					vals = append(vals, map[string]any{
						"owner":    progID,
						"lamports": 1_000_000,
						"data":     []string{base64.StdEncoding.EncodeToString(rtAcct), "base64"},
					})
				default:
					vals = append(vals, nil)
				}
			}
			res = map[string]any{"value": vals}
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})

	svc, err := NewService(Config{
		DataDir:            t.TempDir(),
		FastKDF:            true,
		RPCTransport:       transport,
		ManifestVerifyKeys: keys,
		Now:                func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "Mainnet Miner", RoleMining, OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	mainnetPol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 25.0,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, progID},
		SOLCap: AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 60_000_000,
			MaxDailyRaw: 200_000_000,
		},
		Mining: &MiningPolicy{
			Cluster:               "mainnet-beta",
			ProgramID:             progID,
			LedgerID:              ledgerID,
			ExpectedELFSHA256:     elfHex,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   200_000_000,
			AllowedStrategies:     []string{"wide"},
			AutoClaim:             true,
			AllowMainnet:          true,
		},
	}

	// 1. Rejected without manifest.
	if _, err := svc.UpdatePolicy(ctx, w.ID, mainnetPol, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied without manifest, got %v", err)
	}

	// 2. Signed pending manifest accepted by custody store, still refuses mainnet activation.
	pendingEnv := buildTestWENMiningManifestEnvelope(t, priv, pub, keyID, onchain.WENMiningManifestPayload{
		Schema:             onchain.WENMiningManifestSchema,
		Sequence:           "1",
		IssuedAt:           now.Unix() - 60,
		ExpiresAt:          now.Unix() + 86400,
		MinFasedVersion:    "0.5.0",
		ProtocolSchemaHash: onchain.WENMiningProtocolSchemaHash,
		Clusters: map[string]onchain.WENMiningManifestCluster{
			"mainnet-beta": {
				Status:            "pending",
				GenesisHash:       SolanaMainnetGenesis,
				ExpectedELFBytes:  len(elf),
				ExpectedELFSHA256: elfHex,
			},
		},
	})
	if _, err := svc.SetVerifiedMiningManifest(ctx, pendingEnv); err != nil {
		t.Fatalf("SetVerifiedMiningManifest(pending) failed: %v", err)
	}
	if _, err := svc.UpdatePolicy(ctx, w.ID, mainnetPol, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied while mainnet manifest is pending, got %v", err)
	}

	// 3. Tampered signature / JSON rejected fail-closed.
	badEnv := append([]byte(nil), pendingEnv...)
	badEnv = bytes.Replace(badEnv, []byte(`"pending"`), []byte(`"active"`), 1)
	if _, err := svc.SetVerifiedMiningManifest(ctx, badEnv); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied on tampered manifest, got %v", err)
	}

	// 4. Signed active manifest seq 2 accepted cleanly.
	activeEnv := buildTestWENMiningManifestEnvelope(t, priv, pub, keyID, onchain.WENMiningManifestPayload{
		Schema:             onchain.WENMiningManifestSchema,
		Sequence:           "2",
		IssuedAt:           now.Unix() - 60,
		ExpiresAt:          now.Unix() + 86400,
		MinFasedVersion:    "0.5.0",
		ProtocolSchemaHash: onchain.WENMiningProtocolSchemaHash,
		Clusters: map[string]onchain.WENMiningManifestCluster{
			"mainnet-beta": {
				Status:                    "active",
				GenesisHash:               SolanaMainnetGenesis,
				ProgramID:                 progID,
				ProgramDataAddress:        progDataAddr,
				LedgerID:                  ledgerID,
				Mint:                      mintID,
				BTCMint:                   btcMintID,
				ExpectedELFBytes:          len(elf),
				ExpectedELFSHA256:         elfHex,
				AllowedUpgradeAuthorities: []string{authPub},
			},
		},
	})
	vm, err := svc.SetVerifiedMiningManifest(ctx, activeEnv)
	if err != nil || !vm.Compatible {
		t.Fatalf("SetVerifiedMiningManifest(active) failed: vm=%+v err=%v", vm, err)
	}

	// 5. Rejections on live on-chain BPF / Runtime checks.
	genesisResp = SolanaDevnetGenesis
	if _, err := svc.UpdatePolicy(ctx, w.ID, mainnetPol, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected wrong genesisHash rejection, got %v", err)
	}
	genesisResp = SolanaMainnetGenesis

	corruptELF = true
	if _, err := svc.UpdatePolicy(ctx, w.ID, mainnetPol, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected bad ELF prefix hash rejection, got %v", err)
	}
	corruptELF = false

	trailingByte = 0xAA
	if _, err := svc.UpdatePolicy(ctx, w.ID, mainnetPol, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected non-zero trailing BPF byte rejection, got %v", err)
	}
	trailingByte = 0

	badAuth := make([]byte, 32)
	badAuth[0] = 9
	overrideAuth = badAuth
	if _, err := svc.UpdatePolicy(ctx, w.ID, mainnetPol, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected unauthorized BPF upgrade authority rejection, got %v", err)
	}
	overrideAuth = authPK

	runtimeLedger = progID
	if _, err := svc.UpdatePolicy(ctx, w.ID, mainnetPol, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected runtime ledger mismatch rejection, got %v", err)
	}
	runtimeLedger = ledgerID

	// 6. Owner step-up required.
	if _, err := svc.UpdatePolicy(ctx, w.ID, mainnetPol, false, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected confirmLoosen required for mainnet unlock, got %v", err)
	}

	// 7. Full live check passes -> PrepareReview + ExecuteNativeReview succeed on mainnet-beta.
	w, err = svc.UpdatePolicy(ctx, w.ID, mainnetPol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy mainnet unlock failed: %v", err)
	}
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpCommit,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			Cluster:        "mainnet-beta",
			RoundSlot:      501,
			ShardID:        0,
			Selection:      1,
			AmountLamports: 20_000_000,
			StrategyID:     "wide",
		},
	})
	if err != nil {
		t.Fatalf("PrepareReview mainnet commit failed: %v", err)
	}
	led, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "task:tsk-mainnet-1")
	if err != nil || led.State != LedgerBroadcast {
		t.Fatalf("ExecuteNativeReview mainnet commit failed: state=%s err=%v", led.State, err)
	}
	if rec, rErr := svc.ReconcileLedgerEntry(ctx, w.ID, led.ID); rErr != nil || rec.State != LedgerConfirmed {
		t.Fatalf("ReconcileLedgerEntry mainnet commit failed: state=%s err=%v", rec.State, rErr)
	}
	if svc.VerifyMiningWallet(ctx, w.ID, vm.PayloadSHA256) {
		t.Fatal("live custody off must block readiness")
	}
	if _, err := svc.SetMainnetLiveEnabled(ctx, true, "fixture"); err != nil {
		t.Fatal(err)
	}
	if !svc.VerifyMiningWallet(ctx, w.ID, vm.PayloadSHA256) || svc.VerifyMiningWallet(ctx, w.ID, "wrong") {
		t.Fatal("readiness must bind the approved manifest and wallet")
	}
	// Retiring a manifest must not retire its sequence floor.
	now = now.Add(25 * time.Hour)
	lower := vm.Payload
	lower.Sequence = "1"
	lower.IssuedAt = now.Unix() - 1
	lower.ExpiresAt = now.Unix() + 3600
	if _, err := svc.SetVerifiedMiningManifest(ctx, buildTestWENMiningManifestEnvelope(t, priv, pub, keyID, lower)); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expired deployment accepted a lower sequence: %v", err)
	}

}

func TestCustodyAutoStakeWensatFallbackCrankBatchClaimsAndRPCAccounts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 11, 27, 20, 0, 0, 0, time.UTC)

	bh := Base58Encode([]byte{3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3})
	fallbackAcct := base64.StdEncoding.EncodeToString([]byte{1, 2, 3, 4})
	var confirmState string
	confirmState = "finalized"
	var claimFault string
	var simHosts []string
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		if r.URL.Host == "primary.devnet.test" && req.Method == "getMultipleAccounts" {
			return nil, errors.New("primary RPC down")
		}
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = SolanaDevnetGenesis
		case "getBalance":
			res = map[string]any{"value": 5_000_000_000}
		case "getLatestBlockhash":
			res = map[string]any{"value": map[string]any{"blockhash": bh}}
		case "simulateTransaction":
			if claimFault != "" {
				simHosts = append(simHosts, r.URL.Host)
				if r.URL.Host == "primary.devnet.test" {
					switch claimFault {
					case "stall":
						<-r.Context().Done()
						return nil, r.Context().Err()
					case "rejected":
						res = map[string]any{"value": map[string]any{"err": "InstructionError"}}
						break
					}
					break
				}
			}
			res = map[string]any{"value": map[string]any{"err": nil}}
		case "sendTransaction":
			res = "5xDevnetPhase2Sig1111111111111111111111111111"
		case "getSignatureStatuses":
			if confirmState == "pending" {
				res = map[string]any{"value": []any{nil}}
			} else {
				res = map[string]any{"value": []any{map[string]any{"confirmationStatus": "finalized", "err": nil}}}
			}
		case "getMultipleAccounts":
			res = map[string]any{"value": []any{map[string]any{
				"owner":    onchain.WENMiningDevnetProgramID,
				"lamports": 1_234_567,
				"data":     []string{fallbackAcct, "base64"},
			}}}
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
		RPCTransport: transport,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "Devnet SelfKeeper", RoleMining, "https://primary.devnet.test/rpc?api-key=secret-key")
	if err != nil {
		t.Fatal(err)
	}
	w, err = svc.SetWalletRPC(ctx, w.ID, "https://primary.devnet.test/rpc?api-key=secret-key", "https://fallback.devnet.test/rpc?api-key=fb-secret", "owner")
	if err != nil {
		t.Fatalf("SetWalletRPC: %v", err)
	}

	// ReadWalletAccountsRPC fails over cleanly to fallback without exposing URLs.
	acctRes, err := svc.ReadWalletAccountsRPC(ctx, w.ID, []string{onchain.WENMiningDevnetLedgerID})
	if err != nil {
		t.Fatalf("ReadWalletAccountsRPC: %v", err)
	}
	if len(acctRes.Accounts) != 1 || !bytes.Equal(acctRes.Accounts[0], []byte{1, 2, 3, 4}) || strings.Contains(acctRes.RPCHost, "secret") {
		t.Fatalf("unexpected ReadWalletAccountsRPC result: %+v", acctRes)
	}

	// Notice SolanaATAProgram intentionally omitted to verify solEscape=true skips ATA creation.
	pol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 25.0,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, onchain.WENMiningDevnetProgramID},
		SOLCap: AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 50_000_000,
			MaxDailyRaw: 200_000_000,
		},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 30_000_000,
			MaxDailySOLLamports:   200_000_000,
			AutoClaim:             true,
			AutoStakeWensat:       false,
			AllowFallbackCrank:    false,
		},
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// AutoStakeWensat=false rejects unattended Stake.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpStake,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{SatAmountAtoms: onchain.WENMiningMinStakeAtoms},
	}); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied for unattended stake when AutoStakeWensat=false, got %v", err)
	}
	// AllowFallbackCrank=false rejects fallback settle.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpFallbackSettle,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{RoundSlot: 90, FallbackStep: "begin"},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when AllowFallbackCrank=false, got %v", err)
	}

	// Enabling AutoStakeWensat / AllowFallbackCrank requires confirmLoosen=true.
	expanded := w.Policy
	expanded.Mining.AutoStakeWensat = true
	expanded.Mining.AllowFallbackCrank = true
	if _, err := svc.UpdatePolicy(ctx, w.ID, expanded, false, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected confirmLoosen=true requirement for AutoStakeWensat/AllowFallbackCrank, got %v", err)
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, expanded, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("enable AutoStakeWensat+AllowFallbackCrank: %v", err)
	}

	// Below 1 WENSAT (1e9) rejected; >= 1 WENSAT unattended Stake allowed; Unstake ALWAYS manual.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpStake,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{SatAmountAtoms: onchain.WENMiningMinStakeAtoms - 1},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected <1 WENSAT stake rejection, got %v", err)
	}
	stakeRev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpStake,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{SatAmountAtoms: onchain.WENMiningMinStakeAtoms},
	})
	if err != nil {
		t.Fatalf("unattended 1 WENSAT stake failed: %v", err)
	}
	stakeLed, err := svc.ExecuteNativeReview(ctx, w.ID, stakeRev.ID, "mining-engine")
	if err != nil || stakeLed.State != LedgerBroadcast {
		t.Fatalf("ExecuteNativeReview stake failed: state=%s err=%v", stakeLed.State, err)
	}
	if rec, rErr := svc.ReconcileLedgerEntry(ctx, w.ID, stakeLed.ID); rErr != nil || rec.State != LedgerConfirmed {
		t.Fatalf("ReconcileLedgerEntry(stake) failed: state=%s err=%v", rec.State, rErr)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpUnstake,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{SatAmountAtoms: onchain.WENMiningMinStakeAtoms},
	}); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied for unattended unstake, got %v", err)
	}

	// A stalled primary must leave time for the pinned backup. Never route
	// around a program rejection, even when another RPC would say success.
	for _, fault := range []string{"stall", "rejected"} {
		claimFault, simHosts = fault, nil
		claimCtx, cancel := context.WithTimeout(ctx, 1600*time.Millisecond)
		rev, err := svc.PrepareReview(claimCtx, PrepareReviewRequest{
			WalletID: w.ID, Operation: MiningOpClaimSatBatch, IsBotOrAuto: true,
			WENMining: &WENMiningRequest{RoundSlot: 2438, EntriesMask: 3},
		})
		cancel()
		want := "primary.devnet.test"
		if fault == "stall" {
			want += ",fallback.devnet.test"
		}
		if err != nil || rev.SimulationOK != (fault == "stall") || strings.Join(simHosts, ",") != want {
			t.Fatalf("%s simulation ok=%v providers=%v err=%v", fault, rev.SimulationOK, simHosts, err)
		}
	}
	claimFault = ""

	// ClaimBtcBatch(solEscape=true), ClaimSatBatch, CloseNonce prepare & execute cleanly.
	for _, tc := range []struct {
		op  string
		req *WENMiningRequest
	}{
		{MiningOpClaimBtcBatch, &WENMiningRequest{RoundSlot: 90, ShardID: 0, Page: 0, EntriesMask: 0x05, SolEscape: true}},
		{MiningOpClaimSatBatch, &WENMiningRequest{RoundSlot: 90, ShardID: 0, Page: 0, EntriesMask: 0x03}},
		{MiningOpCloseNonce, &WENMiningRequest{RoundSlot: 90, Nonce: 7}},
	} {
		rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
			WalletID:    w.ID,
			Operation:   tc.op,
			IsBotOrAuto: true,
			WENMining:   tc.req,
		})
		if err != nil {
			t.Fatalf("PrepareReview(%s) failed: %v", tc.op, err)
		}
		led, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "mining-engine")
		if err != nil {
			t.Fatalf("ExecuteNativeReview(%s) failed: %v", tc.op, err)
		}
		if rec, rErr := svc.ReconcileLedgerEntry(ctx, w.ID, led.ID); rErr != nil || rec.State != LedgerConfirmed {
			t.Fatalf("ReconcileLedgerEntry(%s) failed: state=%s err=%v", tc.op, rec.State, rErr)
		}
	}

	// Fallback Crank 0.005 SOL/day hard cap + ReconcileLedgerEntry settlement.
	dayUTC := now.UTC().Format("2006-01-02")
	if _, err := svc.db.ExecContext(ctx,
		`INSERT INTO mining_fallback_gas(wallet_id, day_utc, spent_lamports, reserved_lamports) VALUES (?, ?, ?, 0)`,
		w.ID, dayUTC, MaxDailyFallbackGasLamports-10_000,
	); err != nil {
		t.Fatal(err)
	}
	confirmState = "pending"
	fbRev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpFallbackSettle,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{RoundSlot: 90, FallbackStep: "finish"},
	})
	if err != nil {
		t.Fatalf("PrepareReview final allowed fallback step failed: %v", err)
	}
	fbLed, err := svc.ExecuteNativeReview(ctx, w.ID, fbRev.ID, "mining-engine")
	if err != nil || fbLed.State != LedgerBroadcast {
		t.Fatalf("ExecuteNativeReview fallback settle pending state=%s err=%v", fbLed.State, err)
	}
	confirmState = "finalized"
	reconciled, err := svc.ReconcileLedgerEntry(ctx, w.ID, fbLed.ID)
	if err != nil || reconciled.State != LedgerConfirmed {
		t.Fatalf("ReconcileLedgerEntry fallback settle failed: state=%v err=%v", reconciled.State, err)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpFallbackSettle,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{RoundSlot: 91, FallbackStep: "begin"},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected 0.005 SOL/day fallback gas cap denial, got %v", err)
	}
}

func TestMiningRevealBatchDecoupledAndBoundedPriorityFees(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Bounded priority fees: 0 uncongested, P75 clamped to [5_000, 50_000] congested.
	makeFeeRT := func(fees []uint64) roundTripFunc {
		return func(req *http.Request) (*http.Response, error) {
			rows := make([]map[string]uint64, len(fees))
			for i, f := range fees {
				rows[i] = map[string]uint64{"prioritizationFee": f}
			}
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": rows})
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
	}
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeFeeRT([]uint64{0, 0, 0}), "https://api.devnet.solana.com"); fErr != nil || fee != 0 {
		t.Fatalf("expected 0 priority fee when uncongested, got %d err=%v", fee, fErr)
	}
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeFeeRT([]uint64{100, 200, 300, 400}), "https://api.devnet.solana.com"); fErr != nil || fee != 5_000 {
		t.Fatalf("expected congested floor 5_000, got %d err=%v", fee, fErr)
	}
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeFeeRT([]uint64{10_000, 20_000, 30_000, 40_000}), "https://api.devnet.solana.com"); fErr != nil || fee != 30_000 {
		t.Fatalf("expected P75=30_000, got %d err=%v", fee, fErr)
	}
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeFeeRT([]uint64{80_000, 120_000, 500_000}), "https://api.devnet.solana.com"); fErr != nil || fee != 50_000 {
		t.Fatalf("expected congested cap 50_000, got %d err=%v", fee, fErr)
	}

	// 1b. Mainnet Helius uses getPriorityFeeEstimate (1 cr) clamped cleanly, with fallback on error.
	makeHeliusFeeRT := func(est float64, failEst bool, fallback []uint64) roundTripFunc {
		return func(req *http.Request) (*http.Response, error) {
			var payload struct {
				Method string `json:"method"`
			}
			raw, _ := io.ReadAll(req.Body)
			_ = json.Unmarshal(raw, &payload)
			if payload.Method == "getPriorityFeeEstimate" {
				if failEst {
					body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32601, "message": "unsupported"}})
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
				}
				body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"priorityFeeEstimate": est}})
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
			rows := make([]map[string]uint64, len(fallback))
			for i, f := range fallback {
				rows[i] = map[string]uint64{"prioritizationFee": f}
			}
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": rows})
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
	}
	const heliusMainnetTestURL = "https://mainnet.helius-rpc.com/?api-key=test"
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeHeliusFeeRT(0, false, nil), heliusMainnetTestURL); fErr != nil || fee != 0 {
		t.Fatalf("expected Helius 0 uncongested fee, got %d err=%v", fee, fErr)
	}
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeHeliusFeeRT(200, false, nil), heliusMainnetTestURL); fErr != nil || fee != 5_000 {
		t.Fatalf("expected Helius congested floor 5_000, got %d err=%v", fee, fErr)
	}
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeHeliusFeeRT(22_500, false, nil), heliusMainnetTestURL); fErr != nil || fee != 22_500 {
		t.Fatalf("expected Helius 22_500, got %d err=%v", fee, fErr)
	}
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeHeliusFeeRT(120_000, false, nil), heliusMainnetTestURL); fErr != nil || fee != 50_000 {
		t.Fatalf("expected Helius cap 50_000, got %d err=%v", fee, fErr)
	}
	if fee, fErr := estimatePriorityFeeRPC(ctx, makeHeliusFeeRT(0, true, []uint64{10_000, 12_000, 18_000, 24_000}), heliusMainnetTestURL); fErr != nil || fee != 18_000 {
		t.Fatalf("expected Helius fallback to getRecentPrioritizationFees P75=18_000, got %d err=%v", fee, fErr)
	}

	// 2. Decoupled Auto-Reveal (AutoClaim=false + ApprovalManualReview) & batched RevealPageBatch(37).
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "Batch Reveal Miner", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalManualReview,
		AutoApproveMaxUSD: 0,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap:            AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 60_000_000, MaxDailyRaw: 200_000_000},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   200_000_000,
			AllowedStrategies:     []string{"wide"},
			AutoClaim:             false,
		},
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	saltHex := "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"
	// Non-ascending RevealItems rejected.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpReveal,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			RoundSlot: 105,
			ShardID:   0,
			Page:      0,
			RevealItems: []WENMiningRevealItem{
				{EntryRow: 2, Selection: 2, SaltHex: saltHex},
				{EntryRow: 1, Selection: 1, SaltHex: saltHex},
			},
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for non-ascending RevealItems, got %v", err)
	}

	// Valid 4-item batched RevealPageBatch(37) succeeds autonomously even with AutoClaim=false & ManualReview.
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpReveal,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			RoundSlot: 105,
			ShardID:   0,
			Page:      0,
			RevealItems: []WENMiningRevealItem{
				{EntryRow: 0, Selection: 1, SaltHex: saltHex},
				{EntryRow: 1, Selection: 2, SaltHex: saltHex},
				{EntryRow: 2, Selection: 3, SaltHex: saltHex},
				{EntryRow: 3, Selection: 4, SaltHex: saltHex},
			},
		},
	})
	if err != nil {
		t.Fatalf("batched PrepareReview(MiningOpReveal) failed: %v", err)
	}
	if !allowMiningAutonomousExecution(w, rev, "mining-engine") {
		t.Fatal("expected autonomous reveal allowed even when AutoClaim=false and ApprovalManualReview")
	}
	if led, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "mining-engine"); err != nil || led.State != LedgerConfirmed {
		t.Fatalf("batched reveal ExecuteNativeReview failed: led=%+v err=%v", led, err)
	}

	// Claims remain strictly gated when AutoClaim=false.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpClaim,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{RoundSlot: 105, ShardID: 0, Page: 0, EntriesMask: 0x01},
	}); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected MiningOpClaim still denied on ManualReview/AutoClaim=false, got %v", err)
	}
}

func TestRPCVerify4MiBELFAnd429RetryAndBlockhashExpiryReconcile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. R1: 642,624-byte ELF (~857 KiB base64 > old 256 KiB cap) verifies cleanly under 4 MiB limit.
	largeELF := make([]byte, onchain.WENMiningDevnetELFBytes)
	for i := range largeELF {
		largeELF[i] = byte((i*31 + 7) & 0xff)
	}
	elfSum := sha256.Sum256(largeELF)
	expectedHash := hex.EncodeToString(elfSum[:])

	progAddr := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, err := onchain.WENMiningMintPDA(progAddr, ledgerID)
	if err != nil {
		t.Fatal(err)
	}
	rtAddr, err := onchain.WENMiningRuntimePDA(progAddr, ledgerID)
	if err != nil {
		t.Fatal(err)
	}
	progDataAddr, err := onchain.BPFLoaderProgramDataPDA(progAddr)
	if err != nil {
		t.Fatal(err)
	}
	progAcct := make([]byte, 36)
	binary.LittleEndian.PutUint32(progAcct[0:4], 2) // Program
	_, pdBytes, err := ValidateSolanaPublicAddress(progDataAddr)
	if err != nil {
		t.Fatal(err)
	}
	copy(progAcct[4:36], pdBytes[:])

	pdAcct := make([]byte, 45+len(largeELF))
	binary.LittleEndian.PutUint32(pdAcct[0:4], 3) // ProgramData
	binary.LittleEndian.PutUint64(pdAcct[4:12], 420000)
	pdAcct[12] = 0 // immutable / none
	copy(pdAcct[45:], largeELF)
	rtAcct := buildTestWENMiningRuntimeAccount(t, ledgerID, mintID, onchain.WENMiningDevnetBTCMint)

	var genesisAttempts atomic.Int32
	var primarySendAttempts atomic.Int32
	var fallbackSendAttempts atomic.Int32
	var seenSearchHistory atomic.Bool
	blockhash := Base58Encode(bytes.Repeat([]byte{9}, 32))

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		isPrimary := strings.Contains(req.URL.Host, "primary")

		// R4: return 429 once on getGenesisHash to prove bounded retry works.
		if body.Method == "getGenesisHash" && isPrimary && genesisAttempts.Add(1) == 1 {
			h := make(http.Header)
			h.Set("Retry-After", "0")
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: h, Body: io.NopCloser(strings.NewReader("rate limited"))}, nil
		}
		// R4: simulate primary down on getBalance so FallbackURL handles it.
		if body.Method == "getBalance" && isPrimary {
			return &http.Response{StatusCode: http.StatusInternalServerError, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("primary error"))}, nil
		}
		// R4: sendTransaction must NEVER retry on 429 on the same host; return 429 on both primary and fallback to produce LedgerUnknown.
		if body.Method == "sendTransaction" {
			if isPrimary {
				primarySendAttempts.Add(1)
			} else {
				fallbackSendAttempts.Add(1)
			}
			h := make(http.Header)
			h.Set("Retry-After", "0")
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: h, Body: io.NopCloser(strings.NewReader("rate limited"))}, nil
		}

		var res any
		switch body.Method {
		case "getGenesisHash":
			res = SolanaDevnetGenesis
		case "getHealth":
			res = "ok"
		case "getBalance":
			res = map[string]any{"value": uint64(3_500_000_000)}
		case "getTokenAccountsByOwner":
			res = map[string]any{"value": []any{}}
		case "getRecentPrioritizationFees":
			res = []any{}
		case "getLatestBlockhash":
			res = map[string]any{"value": map[string]any{"blockhash": blockhash, "lastValidBlockHeight": uint64(1000)}}
		case "simulateTransaction":
			res = map[string]any{"value": map[string]any{"err": nil, "unitsConsumed": uint64(45_000)}}
		case "getSignatureStatuses":
			if len(body.Params) > 1 && strings.Contains(string(body.Params[1]), `"searchTransactionHistory":true`) {
				seenSearchHistory.Store(true)
			}
			res = map[string]any{"value": []any{nil}}
		case "getBlockHeight":
			res = uint64(1205) // past lastValidBlockHeight 1000
		case "isBlockhashValid":
			res = map[string]any{"value": false}
		case "getMultipleAccounts":
			var addrs []string
			if len(body.Params) > 0 {
				_ = json.Unmarshal(body.Params[0], &addrs)
			}
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				switch a {
				case progAddr:
					vals = append(vals, map[string]any{
						"owner":      onchain.BPFLoaderUpgradeableID,
						"executable": true,
						"lamports":   1_000_000,
						"data":       []string{base64.StdEncoding.EncodeToString(progAcct), "base64"},
					})
				case progDataAddr:
					vals = append(vals, map[string]any{
						"owner":      onchain.BPFLoaderUpgradeableID,
						"executable": false,
						"lamports":   5_000_000,
						"data":       []string{base64.StdEncoding.EncodeToString(pdAcct), "base64"},
					})
				case rtAddr:
					vals = append(vals, map[string]any{
						"owner":      progAddr,
						"executable": false,
						"lamports":   1_000_000,
						"data":       []string{base64.StdEncoding.EncodeToString(rtAcct), "base64"},
					})
				default:
					vals = append(vals, nil)
				}
			}
			res = map[string]any{"value": vals}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(out))}, nil
	})

	// R6: Scrub secret URLs from RPC error messages.
	if scrubbed := scrubRPCSecrets("failed calling https://mainnet.helius-rpc.com/?api-key=super-secret-123 and /v2/alchemySuperSecret123456"); strings.Contains(scrubbed, "super-secret-123") || strings.Contains(scrubbed, "alchemySuperSecret123456") {
		t.Fatalf("scrubRPCSecrets leaked secret: %q", scrubbed)
	}

	svc, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, RPCTransport: rt})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// R1: Verify 642,624-byte ELF (~857 KiB base64 > old 256 KiB cap) passes under 4 MiB cap.
	if err := svc.verifyMiningProgramOnChain(
		ctx,
		"https://primary.helius-rpc.com/?api-key=secret-1",
		&MiningPolicy{Cluster: "devnet", ProgramID: progAddr, LedgerID: ledgerID, ExpectedELFSHA256: expectedHash},
		onchain.WENMiningManifestCluster{
			Status:             "active",
			GenesisHash:        SolanaDevnetGenesis,
			ProgramID:          progAddr,
			ProgramDataAddress: progDataAddr,
			DeploymentSlot:     "420000",
			LedgerID:           ledgerID,
			Mint:               mintID,
			BTCMint:            onchain.WENMiningDevnetBTCMint,
			ExpectedELFBytes:   onchain.WENMiningDevnetELFBytes,
			ExpectedELFSHA256:  expectedHash,
			AllowImmutable:     true,
		},
	); err != nil {
		t.Fatalf("verifyMiningProgramOnChain 642KiB ELF failed: %v", err)
	}

	w, err := svc.CreateNativeWallet(ctx, "Helius Devnet Miner", RoleMining, "https://primary.helius-rpc.com/?api-key=secret-primary")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	if genesisAttempts.Load() < 2 {
		t.Fatalf("expected getGenesisHash 429 retry to run >=2 attempts, got %d", genesisAttempts.Load())
	}
	w, err = svc.SetWalletRPC(ctx, w.ID, "https://primary.helius-rpc.com/?api-key=secret-primary", "https://fallback.helius-rpc.com/?api-key=secret-fb", "owner")
	if err != nil {
		t.Fatalf("SetWalletRPC with fallback: %v", err)
	}

	// R4: FetchBalance fails over from primary 500 to FallbackURL.
	bal, err := svc.FetchBalance(ctx, w.ID)
	if err != nil || bal.Lamports != 3_500_000_000 {
		t.Fatalf("FetchBalance fallback failed: bal=%+v err=%v", bal, err)
	}

	// R5: Cross-cluster policy mismatch (devnet RPC wallet with mainnet-beta mining policy) rejected.
	badPol := w.Policy
	badPol.Mining = &MiningPolicy{
		Cluster:               "mainnet-beta",
		ProgramID:             progAddr,
		LedgerID:              onchain.WENMiningDevnetLedgerID,
		ExpectedELFSHA256:     expectedHash,
		MaxSOLPerRoundLamport: 100_000_000,
		MaxDailySOLLamports:   500_000_000,
		AllowedStrategies:     []string{"wide"},
	}
	if _, err := svc.UpdatePolicy(ctx, w.ID, badPol, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for cross-cluster UpdatePolicy, got %v", err)
	}

	// Enable valid devnet mining policy.
	goodPol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50.0,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, progAddr},
		SOLCap:            AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 100_000_000, MaxDailyRaw: 500_000_000},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             progAddr,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     expectedHash,
			MaxSOLPerRoundLamport: 100_000_000,
			MaxDailySOLLamports:   500_000_000,
			AllowedStrategies:     []string{"wide"},
		},
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, goodPol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy devnet: %v", err)
	}

	// R2: Commit broadcast returns 429 -> sendTransaction NOT retried -> LedgerUnknown with Blockhash+LastValidBlockHeight.
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpCommit,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			Cluster:        "devnet",
			RoundSlot:      555,
			Nonce:          0,
			Selection:      2,
			AmountLamports: 50_000_000,
			StrategyID:     "wide",
		},
	})
	if err != nil {
		t.Fatalf("PrepareReview commit: %v", err)
	}
	if rev.Blockhash != blockhash || rev.LastValidBlockHeight != 1000 {
		t.Fatalf("expected review blockhash=%s lvbh=1000, got bh=%s lvbh=%d", blockhash, rev.Blockhash, rev.LastValidBlockHeight)
	}
	led, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "mining-engine")
	if err == nil || led.State != LedgerUnknown {
		t.Fatalf("expected sendTransaction 429 -> LedgerUnknown, got state=%s err=%v", led.State, err)
	}
	if primarySendAttempts.Load() != 1 || fallbackSendAttempts.Load() != 1 {
		t.Fatalf("sendTransaction must try primary once and fail over to fallback once without retrying 429 on either host, got primary=%d fallback=%d", primarySendAttempts.Load(), fallbackSendAttempts.Load())
	}
	if led.Blockhash != blockhash || led.LastValidBlockHeight != 1000 {
		t.Fatalf("expected ledger entry to preserve blockhash & lvbh, got %+v", led)
	}

	// Verify round reservation is held while LedgerUnknown.
	var resBefore uint64
	_ = svc.db.QueryRowContext(ctx, `SELECT reserved_lamports FROM mining_round_usage WHERE wallet_id = ? AND cluster = 'devnet' AND round_slot = 555`, w.ID).Scan(&resBefore)
	if resBefore != 50_000_000 {
		t.Fatalf("expected 50_000_000 reserved while unknown, got %d", resBefore)
	}

	// Reconcile resolves expired dropped tx -> LedgerFailed and releases mining_round_usage reservation!
	rec, err := svc.ReconcileLedgerEntry(ctx, w.ID, led.ID)
	if err != nil || rec.State != LedgerFailed {
		t.Fatalf("ReconcileLedgerEntry blockhash expiry failed: state=%s err=%v", rec.State, err)
	}
	if !seenSearchHistory.Load() {
		t.Fatal("expected getSignatureStatuses to pass searchTransactionHistory:true")
	}
	var resAfter uint64
	_ = svc.db.QueryRowContext(ctx, `SELECT reserved_lamports FROM mining_round_usage WHERE wallet_id = ? AND cluster = 'devnet' AND round_slot = 555`, w.ID).Scan(&resAfter)
	if resAfter != 0 {
		t.Fatalf("expected reserved_lamports released to 0 after expired-blockhash reconcile, got %d", resAfter)
	}
}

func TestSendTransactionPreflightFailFastAndBlockhashRetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var bh [32]byte
	for i := range bh {
		bh[i] = byte(i + 17)
	}
	blockhash := Base58Encode(bh[:])
	var sendMode atomic.Int32 // 0 = -32002 invalid arg, 1 = -32002 Blockhash not found once then ok
	var sendCalls atomic.Int32
	var seenPreflightProcessed atomic.Bool

	tr := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var rpcReq struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(req.Body).Decode(&rpcReq)
		jsonResp := func(body string) *http.Response {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}
		}
		switch rpcReq.Method {
		case "getGenesisHash":
			return jsonResp(`{"jsonrpc":"2.0","id":1,"result":"` + SolanaDevnetGenesis + `"}`), nil
		case "getSlot":
			return jsonResp(`{"jsonrpc":"2.0","id":1,"result":1000}`), nil
		case "getBalance":
			return jsonResp(`{"jsonrpc":"2.0","id":1,"result":{"value":2000000000}}`), nil
		case "getLatestBlockhash":
			return jsonResp(`{"jsonrpc":"2.0","id":1,"result":{"value":{"blockhash":"` + blockhash + `","lastValidBlockHeight":1500}}}`), nil
		case "simulateTransaction":
			return jsonResp(`{"jsonrpc":"2.0","id":1,"result":{"value":{"err":null}}}`), nil
		case "sendTransaction":
			n := sendCalls.Add(1)
			if len(rpcReq.Params) > 1 && strings.Contains(string(rpcReq.Params[1]), `"preflightCommitment":"processed"`) {
				seenPreflightProcessed.Store(true)
			}
			if sendMode.Load() == 0 {
				return jsonResp(`{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"Transaction simulation failed: Error processing Instruction 1: invalid program argument"}}`), nil
			}
			if n == 1 {
				return jsonResp(`{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"Transaction simulation failed: Blockhash not found"}}`), nil
			}
			var encoded string
			if err := json.Unmarshal(rpcReq.Params[0], &encoded); err != nil {
				return nil, err
			}
			raw, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || len(raw) < 65 || raw[0] != 1 {
				return nil, errors.New("invalid test transaction")
			}
			return jsonResp(`{"jsonrpc":"2.0","id":1,"result":"` + Base58Encode(raw[1:65]) + `"}`), nil
		default:
			return jsonResp(`{"jsonrpc":"2.0","id":1,"result":null}`), nil
		}
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FixtureMode:  true,
		FastKDF:      true,
		RPCTransport: tr,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "Preflight Test", RoleTrading, "https://primary.rpc.example")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	pol := w.Policy
	pol.ApprovalMode = ApprovalManualReview
	pol.MaxDailyUSD = 500
	pol.SOLCap = AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 500_000_000, MaxDailyRaw: 1_000_000_000}
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	destW, err := svc.CreateNativeWallet(ctx, "Dest", RoleVault, "https://primary.rpc.example")
	if err != nil {
		t.Fatalf("CreateNativeWallet dest: %v", err)
	}
	pol.Destinations = []string{destW.PublicKey}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// Case 1: Synchronous -32002 preflight rejection -> LedgerFailed immediately, releases reservation, no ambiguous lock.
	rev1, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: destW.PublicKey,
		AmountRaw:   100_000_000,
	})
	if err != nil {
		t.Fatalf("PrepareReview 1: %v", err)
	}
	led1, err := svc.ExecuteNativeReview(ctx, w.ID, rev1.ID, "owner")
	if err == nil || led1.State != LedgerFailed {
		t.Fatalf("expected -32002 preflight rejection -> LedgerFailed, got state=%s err=%v", led1.State, err)
	}
	if !seenPreflightProcessed.Load() {
		t.Fatal("expected sendTransaction to use preflightCommitment=processed")
	}
	if sendCalls.Load() != 1 {
		t.Fatalf("non-blockhash -32002 must NOT retry, got %d calls", sendCalls.Load())
	}
	var reservedSOL uint64
	_ = svc.db.QueryRowContext(ctx, `SELECT reserved_raw FROM daily_usage WHERE wallet_id = ?`, w.ID).Scan(&reservedSOL)
	if reservedSOL != 0 {
		t.Fatalf("expected daily_usage.reserved_raw released immediately on -32002, got %d", reservedSOL)
	}
	_, _, audits, err := svc.ListActivity(ctx, w.ID)
	foundTxFailedErr := false
	for _, a := range audits {
		if a.Action == "tx_failed" && strings.Contains(a.Summary, "err=RPC error -32002") {
			foundTxFailedErr = true
			break
		}
	}
	if err != nil || !foundTxFailedErr {
		t.Fatalf("expected tx_failed audit summary to record RPC -32002 error, got %+v err=%v", audits, err)
	}

	// Case 2: Wallet is NOT locked in ErrAmbiguousState; next tx encountering transient -32002 "Blockhash not found"
	// retries once idempotently and succeeds into LedgerBroadcast.
	sendMode.Store(1)
	sendCalls.Store(0)
	// A distinct amount makes this a new intent even with the cached blockhash.
	rev2, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: destW.PublicKey,
		AmountRaw:   100_000_001,
	})
	if err != nil {
		t.Fatalf("PrepareReview 2 (should not be blocked by ErrAmbiguousState): %v", err)
	}
	led2, err := svc.ExecuteNativeReview(ctx, w.ID, rev2.ID, "owner")
	if err != nil || led2.State != LedgerBroadcast {
		t.Fatalf("expected transient Blockhash not found retry -> LedgerBroadcast, got state=%s err=%v", led2.State, err)
	}
	if sendCalls.Load() != 2 {
		t.Fatalf("expected exactly 2 sendTransaction attempts on Blockhash not found retry, got %d", sendCalls.Load())
	}
}

func TestVerifyFcodStakingELFManifestPin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	buildELF := func(seed byte) ([]byte, string) {
		elf := make([]byte, 8192)
		for i := range elf {
			elf[i] = byte((i*17 + int(seed)) & 0xff)
		}
		sum := sha256.Sum256(elf)
		return elf, hex.EncodeToString(sum[:])
	}
	miningELF, miningHash := buildELF(1)
	fcodELF, fcodHash := buildELF(9)

	progAddr := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, err := onchain.WENMiningMintPDA(progAddr, ledgerID)
	if err != nil {
		t.Fatal(err)
	}
	rtAddr, err := onchain.WENMiningRuntimePDA(progAddr, ledgerID)
	if err != nil {
		t.Fatal(err)
	}
	progDataAddr, err := onchain.BPFLoaderProgramDataPDA(progAddr)
	if err != nil {
		t.Fatal(err)
	}
	fcodProgID := onchain.FcodStakingDevnetProgramID
	fcodPDAddr, err := onchain.BPFLoaderProgramDataPDA(fcodProgID)
	if err != nil {
		t.Fatal(err)
	}

	makeProgAcct := func(pdAddr string) []byte {
		b := make([]byte, 36)
		binary.LittleEndian.PutUint32(b[0:4], 2)
		_, pdBytes, decErr := ValidateSolanaPublicAddress(pdAddr)
		if decErr != nil {
			t.Fatal(decErr)
		}
		copy(b[4:36], pdBytes[:])
		return b
	}
	makePDAcct := func(elf []byte) []byte {
		b := make([]byte, 45+len(elf))
		binary.LittleEndian.PutUint32(b[0:4], 3)
		binary.LittleEndian.PutUint64(b[4:12], 420000)
		b[12] = 0
		copy(b[45:], elf)
		return b
	}

	var fcodTampered atomic.Bool
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		var res any
		switch body.Method {
		case "getGenesisHash":
			res = SolanaDevnetGenesis
		case "getMultipleAccounts":
			var addrs []string
			_ = json.Unmarshal(body.Params[0], &addrs)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				switch a {
				case progAddr:
					vals = append(vals, map[string]any{"owner": onchain.BPFLoaderUpgradeableID, "executable": true, "lamports": 1_000_000, "data": []string{base64.StdEncoding.EncodeToString(makeProgAcct(progDataAddr)), "base64"}})
				case progDataAddr:
					vals = append(vals, map[string]any{"owner": onchain.BPFLoaderUpgradeableID, "executable": false, "lamports": 5_000_000, "data": []string{base64.StdEncoding.EncodeToString(makePDAcct(miningELF)), "base64"}})
				case rtAddr:
					rtAcct := buildTestWENMiningRuntimeAccount(t, ledgerID, mintID, onchain.WENMiningDevnetBTCMint)
					vals = append(vals, map[string]any{"owner": progAddr, "executable": false, "lamports": 1_000_000, "data": []string{base64.StdEncoding.EncodeToString(rtAcct), "base64"}})
				case fcodProgID:
					vals = append(vals, map[string]any{"owner": onchain.BPFLoaderUpgradeableID, "executable": true, "lamports": 1_000_000, "data": []string{base64.StdEncoding.EncodeToString(makeProgAcct(fcodPDAddr)), "base64"}})
				case fcodPDAddr:
					curELF := fcodELF
					if fcodTampered.Load() {
						curELF, _ = buildELF(99)
					}
					vals = append(vals, map[string]any{"owner": onchain.BPFLoaderUpgradeableID, "executable": false, "lamports": 5_000_000, "data": []string{base64.StdEncoding.EncodeToString(makePDAcct(curELF)), "base64"}})
				default:
					vals = append(vals, nil)
				}
			}
			res = map[string]any{"value": vals}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(out))}, nil
	})

	svc, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, RPCTransport: rt})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	cl := onchain.WENMiningManifestCluster{
		Status:             "active",
		GenesisHash:        SolanaDevnetGenesis,
		ProgramID:          progAddr,
		ProgramDataAddress: progDataAddr,
		DeploymentSlot:     "420000",
		LedgerID:           ledgerID,
		Mint:               mintID,
		BTCMint:            onchain.WENMiningDevnetBTCMint,
		ExpectedELFBytes:   len(miningELF),
		ExpectedELFSHA256:  miningHash,
		AllowImmutable:     true,
		FcodStaking: &onchain.WENMiningManifestFcodPin{
			ProgramID:         fcodProgID,
			Mint:              onchain.FcodStakingDevnetMint,
			ExpectedELFBytes:  len(fcodELF),
			ExpectedELFSHA256: fcodHash,
		},
	}
	pol := &MiningPolicy{Cluster: "devnet", ProgramID: progAddr, LedgerID: ledgerID, ExpectedELFSHA256: miningHash}
	if err := svc.verifyMiningProgramOnChain(ctx, "https://primary.helius-rpc.com/?api-key=secret-1", pol, cl); err != nil {
		t.Fatalf("expected valid FCOD ELF manifest pin verification to pass, got: %v", err)
	}

	fcodTampered.Store(true)
	if err := svc.verifyMiningProgramOnChain(ctx, "https://primary.helius-rpc.com/?api-key=secret-1", pol, cl); err == nil || !strings.Contains(err.Error(), "fcod staking ELF verification failed") {
		t.Fatalf("expected tampered fcode-staking ELF to fail closed, got: %v", err)
	}
}

func TestEnsureMiningProgramVerifiedHeaderSliceSingleflightAndSlotChange(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	elf := make([]byte, 4096)
	for i := range elf {
		elf[i] = byte((i*17 + 5) & 0xff)
	}
	sum := sha256.Sum256(elf)
	elfHash := hex.EncodeToString(sum[:])

	progAddr := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, err := onchain.WENMiningMintPDA(progAddr, ledgerID)
	if err != nil {
		t.Fatal(err)
	}
	rtAddr, err := onchain.WENMiningRuntimePDA(progAddr, ledgerID)
	if err != nil {
		t.Fatal(err)
	}
	progDataAddr, err := onchain.BPFLoaderProgramDataPDA(progAddr)
	if err != nil {
		t.Fatal(err)
	}
	authAddr := ledgerID
	_, authKey, err := ValidateSolanaPublicAddress(authAddr)
	if err != nil {
		t.Fatal(err)
	}
	_, pdKey, err := ValidateSolanaPublicAddress(progDataAddr)
	if err != nil {
		t.Fatal(err)
	}
	progAcct := make([]byte, 36)
	binary.LittleEndian.PutUint32(progAcct[0:4], 2)
	copy(progAcct[4:36], pdKey[:])

	var curSlot atomic.Uint64
	curSlot.Store(500_000)
	var isImmutable atomic.Bool
	var tampered atomic.Bool
	var fullMultiCalls atomic.Int32
	var slicedMultiCalls atomic.Int32
	var curNow atomic.Int64
	curNow.Store(1_795_800_000)

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		var res any
		switch body.Method {
		case "getGenesisHash":
			res = SolanaDevnetGenesis
		case "getMultipleAccounts":
			var addrs []string
			_ = json.Unmarshal(body.Params[0], &addrs)
			var opts struct {
				DataSlice *struct {
					Offset int `json:"offset"`
					Length int `json:"length"`
				} `json:"dataSlice"`
			}
			if len(body.Params) > 1 {
				_ = json.Unmarshal(body.Params[1], &opts)
			}
			if opts.DataSlice != nil && opts.DataSlice.Offset == 0 && opts.DataSlice.Length == 45 {
				slicedMultiCalls.Add(1)
			} else {
				fullMultiCalls.Add(1)
				time.Sleep(15 * time.Millisecond)
			}
			pd := make([]byte, 45+len(elf))
			binary.LittleEndian.PutUint32(pd[0:4], 3)
			binary.LittleEndian.PutUint64(pd[4:12], curSlot.Load())
			if isImmutable.Load() {
				pd[12] = 0
			} else {
				pd[12] = 1
				copy(pd[13:45], authKey[:])
			}
			copy(pd[45:], elf)
			if tampered.Load() {
				pd[45] ^= 0xff
			}
			sliceData := func(b []byte) []byte {
				if opts.DataSlice == nil {
					return b
				}
				start := min(opts.DataSlice.Offset, len(b))
				end := min(start+opts.DataSlice.Length, len(b))
				return b[start:end]
			}
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				switch a {
				case progAddr:
					vals = append(vals, map[string]any{"owner": onchain.BPFLoaderUpgradeableID, "executable": true, "lamports": 1_000_000, "data": []string{base64.StdEncoding.EncodeToString(sliceData(progAcct)), "base64"}})
				case progDataAddr:
					vals = append(vals, map[string]any{"owner": onchain.BPFLoaderUpgradeableID, "executable": false, "lamports": 5_000_000, "data": []string{base64.StdEncoding.EncodeToString(sliceData(pd)), "base64"}})
				case rtAddr:
					rtAcct := buildTestWENMiningRuntimeAccount(t, ledgerID, mintID, onchain.WENMiningDevnetBTCMint)
					vals = append(vals, map[string]any{"owner": progAddr, "executable": false, "lamports": 1_000_000, "data": []string{base64.StdEncoding.EncodeToString(sliceData(rtAcct)), "base64"}})
				default:
					vals = append(vals, nil)
				}
			}
			res = map[string]any{"value": vals}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(out))}, nil
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: rt,
		Now:          func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	cl := onchain.WENMiningManifestCluster{
		Status:                    "active",
		GenesisHash:               SolanaDevnetGenesis,
		ProgramID:                 progAddr,
		ProgramDataAddress:        progDataAddr,
		DeploymentSlot:            "500000",
		LedgerID:                  ledgerID,
		Mint:                      mintID,
		BTCMint:                   onchain.WENMiningDevnetBTCMint,
		ExpectedELFBytes:          len(elf),
		ExpectedELFSHA256:         elfHash,
		AllowedUpgradeAuthorities: []string{authAddr},
		AllowImmutable:            true,
	}
	pol := &MiningPolicy{Cluster: "mainnet-beta", ProgramID: progAddr, LedgerID: ledgerID, ExpectedELFSHA256: elfHash}
	rpcURL := "https://primary.helius-rpc.com/?api-key=secret-1"

	// 1. Concurrent initial calls coalesce via singleflight to 1 full un-sliced ELF fetch.
	errCh := make(chan error, 4)
	for range 4 {
		go func() {
			errCh <- svc.ensureMiningProgramVerified(ctx, rpcURL, pol, cl)
		}()
	}
	for range 4 {
		if e := <-errCh; e != nil {
			t.Fatalf("concurrent initial verify failed: %v", e)
		}
	}
	if fullMultiCalls.Load() != 1 || slicedMultiCalls.Load() != 0 {
		t.Fatalf("expected 1 full call + 0 sliced calls after singleflight, got full=%d sliced=%d", fullMultiCalls.Load(), slicedMultiCalls.Load())
	}

	// 2. Advance +301s past 5m upgradeable TTL with unchanged slot -> uses 45B header slice only (0 full downloads!).
	curNow.Add(301)
	if err := svc.ensureMiningProgramVerified(ctx, rpcURL, pol, cl); err != nil {
		t.Fatalf("sliced header refresh failed: %v", err)
	}
	if fullMultiCalls.Load() != 1 || slicedMultiCalls.Load() != 1 {
		t.Fatalf("expected 1 full + 1 sliced call on unchanged slot, got full=%d sliced=%d", fullMultiCalls.Load(), slicedMultiCalls.Load())
	}

	// 3. Program upgraded (slot bumps + ELF tampered) after TTL -> header check misses and full verification fails closed!
	curNow.Add(301)
	curSlot.Store(500_001)
	tampered.Store(true)
	if err := svc.ensureMiningProgramVerified(ctx, rpcURL, pol, cl); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected slot change with tampered ELF to fail closed on full re-download, got: %v", err)
	}
	if fullMultiCalls.Load() != 2 || slicedMultiCalls.Load() != 2 {
		t.Fatalf("expected fallback to full ELF download on slot change, got full=%d sliced=%d", fullMultiCalls.Load(), slicedMultiCalls.Load())
	}

	// 4. Revoking authority (immutable) upgrades cache TTL to 24h (86400s).
	tampered.Store(false)
	isImmutable.Store(true)
	if err := svc.ensureMiningProgramVerified(ctx, rpcURL, pol, cl); err != nil {
		t.Fatalf("immutable verify failed: %v", err)
	}
	curNow.Add(12 * 3600) // +12h still fresh for immutable program!
	if !svc.isBPFVerifiedFresh(rpcURL, pol, cl, curNow.Load()) {
		t.Fatalf("expected immutable BPF verification to remain fresh for 24h")
	}
}
