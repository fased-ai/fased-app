package wenmining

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
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type testRT func(*http.Request) (*http.Response, error)

func (f testRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func encodeFrame(magic string, space int, body []byte) []byte {
	out := make([]byte, space)
	copy(out[:8], magic)
	binary.LittleEndian.PutUint32(out[8:12], uint32(len(body)))
	copy(out[12:], body)
	return out
}

func writeKey(buf *bytes.Buffer, b58 string) {
	k, _ := onchain.Key(b58)
	buf.Write(k)
}

func writeU16(buf *bytes.Buffer, v uint16) {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	buf.Write(b[:])
}

func writeU32(buf *bytes.Buffer, v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	buf.Write(b[:])
}

func writeU64(buf *bytes.Buffer, v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	buf.Write(b[:])
}

func buildTestRuntimeFrame(ledger, mint, btcMint string, epoch int64, phase uint8) []byte {
	var b bytes.Buffer
	writeKey(&b, ledger)
	writeU64(&b, uint64(epoch))
	for range 3 {
		writeKey(&b, ledger)
	}
	for range 3 {
		writeKey(&b, ledger)
	}
	b.WriteByte(2)
	writeKey(&b, mint)
	writeKey(&b, btcMint)
	b.WriteByte(phase)
	b.Write([]byte{0, 0})
	writeU64(&b, 50_000_000_000) // awarded
	writeU64(&b, 0)
	writeU64(&b, 1_000_000_000) // boostAwarded
	writeU64(&b, 0)
	b.WriteByte(0)
	b.WriteByte(0)
	b.WriteByte(0)
	writeU64(&b, 0)
	writeU64(&b, 40_000_000_000)
	writeU64(&b, 50_000_000_000_000)
	writeU64(&b, 0)
	writeU64(&b, 0)
	writeU64(&b, 0)
	writeKey(&b, ledger)
	writeKey(&b, ledger)
	writeU64(&b, onchain.WENMiningDefaultLPSolMin)
	writeU64(&b, onchain.WENMiningDefaultLPSatMin)
	writeU16(&b, onchain.WENMiningDefaultTGEBps)
	writeU32(&b, onchain.WENMiningBootstrapVestingSec)
	writeU32(&b, uint32(onchain.WENMiningDefaultBoostBudget))
	b.WriteByte(uint8(onchain.WENMiningDefaultBoostMult))
	b.WriteByte(0)
	return encodeFrame(onchain.WENMiningMagicRuntime, onchain.WENMiningSpaceRuntime, b.Bytes())
}

func buildTestRoundFrame(ledger string, slot uint64, start int64, stage uint8, totalStake, minerSat, minerBtcSol, minerBtcTotal uint64, openP, closeP uint64) []byte {
	var b bytes.Buffer
	writeKey(&b, ledger)
	writeKey(&b, ledger)
	writeU64(&b, slot)
	b.WriteByte(0) // previousSlot None
	writeU64(&b, uint64(start))
	b.WriteByte(1) // normal phase (instant SAT claimable without bootstrap vest lock)
	writeU64(&b, slot)
	writeU64(&b, 0)
	b.WriteByte(0)
	b.WriteByte(0)
	writeU64(&b, totalStake)
	writeU32(&b, 4)
	writeU64(&b, totalStake)
	b.WriteByte(stage)
	if openP > 0 {
		b.WriteByte(1)
		writeU64(&b, openP)
	} else {
		b.WriteByte(0)
	}
	if closeP > 0 {
		b.WriteByte(1)
		writeU64(&b, closeP)
	} else {
		b.WriteByte(0)
	}
	b.WriteByte(0) // OpenVotes
	b.WriteByte(0)
	b.WriteByte(0) // CloseVotes
	b.WriteByte(0)
	writeU32(&b, 1) // scanned
	writeU32(&b, 1) // allocated
	writeU32(&b, 0) // closedPages
	writeU64(&b, totalStake)
	writeU64(&b, 0)
	writeU64(&b, 0)
	cw := new(big.Int).Mul(new(big.Int).SetUint64(totalStake), big.NewInt(1_000_000))
	var cwLE [16]byte
	cwBytes := cw.Bytes()
	for i := 0; i < len(cwBytes) && i < 16; i++ {
		cwLE[i] = cwBytes[len(cwBytes)-1-i]
	}
	b.Write(cwLE[:]) // creditWeight u128 LE
	for range 3 {
		writeU64(&b, 0)
	}
	writeU64(&b, minerSat)
	writeU64(&b, minerSat)
	for range 3 {
		writeU64(&b, 0)
	}
	writeU64(&b, minerBtcSol)
	for range 4 {
		writeU64(&b, 0)
	}
	writeU32(&b, 0)
	b.Write(make([]byte, 16))
	for range 8 { // apportion.{sat, forfeitures, deductions, refund, lpSol, lpSat}, principalPaid, refundPaid
		writeU64(&b, 0)
	}
	minerBtcRemaining := uint64(0)
	if minerBtcTotal == 0 && minerBtcSol > 0 {
		minerBtcRemaining = minerBtcSol
	}
	writeU64(&b, minerBtcRemaining) // minerBtcRemaining
	writeU64(&b, minerBtcTotal)
	writeU64(&b, 0)
	b.Write(make([]byte, 16))
	writeU64(&b, 0)
	b.WriteByte(1) // shardCount=1
	for range 5 {
		writeU32(&b, 0)
	}
	writeU32(&b, 1) // totalPages=1
	writeU16(&b, 5)
	writeU16(&b, 20)
	return encodeFrame(onchain.WENMiningMagicRound, onchain.WENMiningSpaceRound, b.Bytes())
}

func buildTestPageFrame(ledger, rkAddr, owner string, slot, nonce, amount, principal, sat uint64) []byte {
	var b bytes.Buffer
	writeKey(&b, ledger)
	writeKey(&b, rkAddr)
	writeU64(&b, slot)
	writeU32(&b, 0)
	b.WriteByte(1) // 1 row
	writeKey(&b, owner)
	writeU64(&b, nonce)
	writeU64(&b, amount)
	b.Write(make([]byte, 32)) // commitment
	b.WriteByte(1)            // selection Some(2)
	b.WriteByte(2)
	writeU64(&b, principal)
	writeU64(&b, sat)
	writeU64(&b, 0) // satClaimed
	writeU64(&b, 0) // stakingRefund
	writeU64(&b, 0) // lpSol
	writeU64(&b, 0) // lpSat
	writeU64(&b, 1_000_000)
	b.WriteByte(1) // exact
	writeU64(&b, 0)
	writeU64(&b, 0)
	writeU64(&b, 0)
	b.Write([]byte{0, 0, 0}) // solClaimed, btcClaimed, lpReclaimed
	return encodeFrame(onchain.WENMiningMagicPage, onchain.WENMiningSpacePage, b.Bytes())
}

func buildTestStakingFrame(ledger string) []byte {
	var b bytes.Buffer
	writeKey(&b, ledger)
	writeU64(&b, 100_000_000_000)
	writeU64(&b, 5_000_000_000)
	b.Write(make([]byte, 16))
	writeU64(&b, 0)
	writeU64(&b, 100_000)
	writeU64(&b, 50_000)
	writeU64(&b, 1_795_800_000)
	writeU64(&b, 1_795_814_400)
	return encodeFrame(onchain.WENMiningMagicStakingState, onchain.WENMiningSpaceStakingState, b.Bytes())
}

func buildTestStakePosFrame(ledger, owner string, active, pending uint64, matureAt int64, unclaimedBtc uint64) []byte {
	var b bytes.Buffer
	writeKey(&b, ledger)
	writeKey(&b, owner)
	writeU64(&b, active)
	writeU64(&b, pending)
	writeU64(&b, uint64(matureAt))
	b.Write(make([]byte, 16))
	writeU64(&b, unclaimedBtc)
	return encodeFrame(onchain.WENMiningMagicStakePosition, onchain.WENMiningSpaceStakePosition, b.Bytes())
}

func buildTestTreasuryFrame(ledger string, btcBought, lpBurned uint64) []byte {
	var b bytes.Buffer
	writeKey(&b, ledger)
	writeU64(&b, 1_000_000)
	writeU64(&b, 2_000_000)
	writeU64(&b, btcBought)
	writeU64(&b, lpBurned)
	return encodeFrame(onchain.WENMiningMagicTreasuryState, onchain.WENMiningSpaceTreasuryState, b.Bytes())
}

func buildTestSPLAccount(mint, owner string, amount uint64) []byte {
	out := make([]byte, 165)
	if _, rawMint, err := custody.ValidateSolanaPublicAddress(mint); err == nil {
		copy(out[0:32], rawMint[:])
	}
	if _, rawOwner, err := custody.ValidateSolanaPublicAddress(owner); err == nil {
		copy(out[32:64], rawOwner[:])
	}
	binary.LittleEndian.PutUint64(out[64:72], amount)
	out[108] = 1 // Initialized
	return out
}

func TestSelfKeeperCommitRevealClaimCloseNonceLifecycle(t *testing.T) {
	runKeeperLifecycle(t, false)
}

func TestSessionLowSOLRecovery(t *testing.T) {
	runKeeperLifecycle(t, true)
}

func runKeeperLifecycle(t *testing.T, recovery bool) {
	t.Parallel()
	ctx := t.Context()

	epoch := int64(1795800000)
	var curNow atomic.Int64
	curNow.Store(epoch + 21*600 + 100) // slot 22, rem = 500s

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	kh := sha256.Sum256(pub)
	keyID := hex.EncodeToString(kh[:])

	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, _ := onchain.WENMiningMintPDA(progID, ledgerID)
	btcMint := onchain.WENMiningDevnetBTCMint
	rtAddr, _ := onchain.WENMiningRuntimePDA(progID, ledgerID)
	stAddr, _ := onchain.WENMiningStakingStatePDA(progID, ledgerID)
	trAddr, _ := onchain.WENMiningTreasuryStatePDA(progID, ledgerID)
	bh := custody.Base58Encode([]byte{9, 8, 7, 6, 5, 4, 3, 2, 1, 9, 8, 7, 6, 5, 4, 3, 2, 1, 9, 8, 7, 6, 5, 4, 3, 2, 1, 9, 8, 7, 6, 5})

	var sendCount atomic.Int32
	var balance atomic.Uint64
	balance.Store(65_000_000)
	var walletPub, otherPub string
	var posAddr, satATA, btcATA string
	settledSlot := uint64(20)
	stalledSlot := uint64(21)
	settledRkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, settledSlot)
	settledPageAddr, _ := onchain.WENMiningShardPagePDA(progID, settledRkAddr, 0, 0)
	stalledRkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, stalledSlot)

	transport := testRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = custody.SolanaDevnetGenesis
		case "getBalance":
			res = map[string]any{"value": 8_000_000_000}
		case "getLatestBlockhash":
			res = map[string]any{"value": map[string]any{"blockhash": bh}}
		case "simulateTransaction":
			res = map[string]any{"value": map[string]any{"err": nil}}
		case "sendTransaction":
			sendCount.Add(1)
			res = "5xSelfKeeperSig11111111111111111111111111111"
		case "getSignatureStatuses":
			res = map[string]any{"value": []any{map[string]any{"confirmationStatus": "finalized", "err": nil}}}
		case "getMultipleAccounts":
			var addrs []string
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params[0], &addrs)
			}
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				var acct []byte
				owner := progID
				var lamps uint64 = 1_000_000
				switch a {
				case progID:
					acct = []byte{2, 0, 0, 0}
					owner = onchain.BPFLoaderUpgradeableID
				case rtAddr:
					acct = buildTestRuntimeFrame(ledgerID, mintID, btcMint, epoch, 1)
				case stAddr:
					acct = buildTestStakingFrame(ledgerID)
				case trAddr:
					acct = buildTestTreasuryFrame(ledgerID, 55_000, 12_500_000_000)
				case posAddr:
					if walletPub != "" {
						acct = buildTestStakePosFrame(ledgerID, walletPub, 10_000_000_000, 5_000_000_000, epoch+10, 1_500)
					}
				case otherPub:
					owner = custody.SolanaSystemProgram
					lamps = 8_000_000_000
					acct = []byte{}
				case walletPub:
					owner = custody.SolanaSystemProgram
					lamps = balance.Load()
					acct = []byte{}
				case onchain.SolanaSysvarRent:
					owner = sysvarOwner
					acct = make([]byte, 17)
					binary.LittleEndian.PutUint64(acct, 2575)
					binary.LittleEndian.PutUint64(acct[8:], 0x3ff0000000000000)
				case satATA:
					owner = custody.SolanaTokenProgram
					acct = buildTestSPLAccount(mintID, walletPub, 2_500_000_000) // 2.5 WENSAT
				case btcATA:
					owner = custody.SolanaTokenProgram
					acct = buildTestSPLAccount(btcMint, walletPub, 5_000)
				case settledRkAddr:
					// Settled round past 24h grace window with sol_escape (MinerBtcTotal=0, MinerBtcRemaining>0) and +15bps win.
					acct = buildTestRoundFrame(ledgerID, settledSlot, epoch-90_000, 3, 2_000_000_000, 50_000_000_000, 100_000_000, 0, 6_000_000, 6_009_000)
				case settledPageAddr:
					if walletPub != "" {
						acct = buildTestPageFrame(ledgerID, settledRkAddr, walletPub, settledSlot, 9, 40_000_000, 38_000_000, 4_000_000_000)
					}
				case stalledRkAddr:
					acct = buildTestRoundFrame(ledgerID, stalledSlot, epoch+20*600, 0, 1_000_000_000, 0, 0, 0, 0, 0)
				default:
					acct = nil
				}
				if acct == nil {
					vals = append(vals, nil)
				} else {
					vals = append(vals, map[string]any{
						"owner":    owner,
						"lamports": lamps,
						"data":     []string{base64.StdEncoding.EncodeToString(acct), "base64"},
					})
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

	payloadBytes, _ := json.Marshal(onchain.WENMiningManifestPayload{
		Schema:             onchain.WENMiningManifestSchema,
		Sequence:           "1",
		IssuedAt:           curNow.Load() - 60,
		ExpiresAt:          curNow.Load() + 86400,
		MinFasedVersion:    "0.5.0",
		ProtocolSchemaHash: onchain.WENMiningProtocolSchemaHash,
		Clusters: map[string]onchain.WENMiningManifestCluster{
			"devnet": {
				Status:            "active",
				GenesisHash:       custody.SolanaDevnetGenesis,
				ProgramID:         progID,
				LedgerID:          ledgerID,
				Mint:              mintID,
				BTCMint:           btcMint,
				ExpectedELFBytes:  onchain.WENMiningDevnetELFBytes,
				ExpectedELFSHA256: onchain.WENMiningDevnetELFSHA256,
			},
		},
	})
	msg := append([]byte(onchain.WENMiningManifestDomain), payloadBytes...)
	envBytes, _ := json.Marshal(onchain.WENMiningManifestEnvelope{
		Version:   1,
		KeyID:     keyID,
		Payload:   json.RawMessage(payloadBytes),
		Signature: ed25519.Sign(priv, msg),
	})
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(envBytes)
	}))
	defer manifestSrv.Close()

	custSvc, err := custody.NewService(custody.Config{
		DataDir:            t.TempDir(),
		FastKDF:            true,
		RPCTransport:       transport,
		ManifestVerifyKeys: map[string]string{keyID: hex.EncodeToString(pub)},
		Now:                func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	w, err := custSvc.CreateNativeWallet(ctx, "SelfKeeper Miner", custody.RoleMining, "https://devnet.helius.test/?api-key=secret-token")
	if err != nil {
		t.Fatal(err)
	}
	walletPub = w.PublicKey
	posAddr, _ = onchain.WENMiningStakePositionPDA(progID, ledgerID, walletPub)
	satATA, _ = onchain.WENMiningAssociatedTokenAddress(walletPub, mintID)
	btcATA, _ = onchain.WENMiningAssociatedTokenAddress(walletPub, btcMint)

	pol := custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50.0,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, progID},
		SOLCap: custody.AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 200_000_000,
			MaxDailyRaw: 500_000_000,
		},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             progID,
			LedgerID:              ledgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 200_000_000,
			MaxDailySOLLamports:   500_000_000,
			AllowedStrategies:     []string{"wide", "center"},
			AutoClaim:             true,
			AutoStakeWensat:       false,
			AllowFallbackCrank:    true,
		},
	}
	pol.Mining.AllowPasswordlessSessions = recovery
	w, err = custSvc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		DataDir:              t.TempDir(),
		Custody:              custSvc,
		FixtureMode:          false,
		ManifestURLs:         []string{manifestSrv.URL},
		KeeperInterval:       40 * time.Millisecond,
		ManifestSyncInterval: time.Hour,
		HTTPClient:           manifestSrv.Client(),
		Now:                  func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	}
	eng, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if recovery {
		other, err := custSvc.CreateNativeWallet(ctx, "Second miner", custody.RoleMining, "https://devnet.helius.test/")
		if err != nil {
			t.Fatal(err)
		}
		otherPub = other.PublicKey
		other, err = custSvc.UpdatePolicy(ctx, other.ID, pol, true, other.Policy.PolicyHash, "owner")
		if err != nil {
			t.Fatal(err)
		}
		testLowSOLRecovery(t, eng, cfg, &curNow, &balance, epoch, w, other)
		return
	}
	defer eng.Close()

	evCh, unsub := eng.Subscribe()
	defer unsub()

	// Check the actual admission and execution paths before allowing any send.
	_, err = eng.CreateSession(ctx, SessionRecord{WalletID: w.ID, Cluster: "devnet", Mode: "auto", StrategyID: "wide", PerRoundSOL: 0.06, DepositSOL: 0.06, RoundsCount: 1, SelectedSlots: []uint64{22}})
	if !errors.Is(err, errFunding) {
		t.Fatalf("underfunded session: %v", err)
	}
	_, _, err = eng.SubmitCommit(ctx, CommitRequest{WalletID: w.ID, Cluster: "devnet", AmountSOL: 0.06, StrategyID: "wide", Autonomous: true})
	if !errors.Is(err, errFunding) || sendCount.Load() != 0 {
		t.Fatalf("underfunded commit: %v, sends %d", err, sendCount.Load())
	}
	balance.Store(8_000_000_000)
	// 1. Multi-bucket commit split into 4 buckets (30/20/30/20%) & sealed salts at rest.
	_, _, err = eng.SubmitCommit(ctx, CommitRequest{
		WalletID:      w.ID,
		Cluster:       "devnet",
		AmountSOL:     0.10,
		StrategyID:    "wide",
		BucketWeights: &[5]uint16{3000, 2000, 3000, 2000, 0},
		Autonomous:    true,
	})
	if err != nil {
		t.Fatalf("multi-bucket SubmitCommit failed: %v", err)
	}

	// Verify salts in SQLite use FASED-SEALED-V1: (zero raw plaintext hex).
	var commitRows int
	rows, err := eng.db.QueryContext(ctx, `SELECT salt_hex FROM mining_entries WHERE wallet_id = ? AND kind = 'commit' AND round_slot = 22`, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var sh string
		_ = rows.Scan(&sh)
		commitRows++
		if !strings.HasPrefix(sh, sealedSaltPrefix) {
			t.Fatalf("expected sealed salt prefix %s, got %q", sealedSaltPrefix, sh)
		}
	}
	_ = rows.Close()
	if commitRows != 4 {
		t.Fatalf("expected 4 split bucket commits, got %d", commitRows)
	}

	// Verify NextRevealAt == endsAt - 58 before reveal window.
	sk0 := eng.SelfKeeperStatus(ctx)
	if sk0.NextRevealAt != epoch+22*600-58 || sk0.ActiveRoundCommits != 4 {
		t.Fatalf("unexpected SelfKeeperStatus before reveal window: %+v", sk0)
	}

	// Record local unsettled entry for settled round #20 (nonce 9) & stalled round #21 so SelfKeeper handles them.
	eng.recordEntry(ctx, w.ID, "devnet", settledSlot, 0, 0, 0, 9, true, false, "commit", nil, "wide", 0.04, 0, 0, "", "sig-20", custody.LedgerConfirmed)
	eng.recordEntry(ctx, w.ID, "devnet", stalledSlot, 0, 0, 0, 1, true, false, "commit", nil, "wide", 0.02, 0, 0, "", "sig-21", custody.LedgerConfirmed)

	// Verify ListClaimableItemsForCluster decodes real on-chain Page + Round (#20 -> SolEscape=true, 0.038 SOL, 4 WENSAT).
	claimables, err := eng.ListClaimableItemsForCluster(ctx, "devnet", w.ID)
	if err != nil || len(claimables) != 1 || !claimables[0].SolEscape || claimables[0].SolLamports != 38_000_000 || claimables[0].VestedAtoms != 4_000_000_000 {
		t.Fatalf("unexpected on-chain decoded claimables: %+v err=%v", claimables, err)
	}

	// 2. Advance clock into Auto-Reveal window (endsAt - 48) and run sweep.
	curNow.Store(epoch + 22*600 - 48)
	sk1, err := eng.TriggerSelfKeeperSweep(ctx)
	if err != nil {
		t.Fatalf("TriggerSelfKeeperSweep failed: %v", err)
	}
	if !strings.Contains(sk1.LastSweepSummary, "revealed 4") ||
		!strings.Contains(sk1.LastSweepSummary, "claimed 3") ||
		!strings.Contains(sk1.LastSweepSummary, "closed 1 nonces") ||
		!strings.Contains(sk1.LastSweepSummary, "activated stake") ||
		!strings.Contains(sk1.LastSweepSummary, "claimed staking btc") ||
		!strings.Contains(sk1.LastSweepSummary, "fallback merge_shards #21") ||
		strings.Contains(sk1.LastSweepSummary, "auto-staked") {
		t.Fatalf("unexpected sweep summary (AutoStakeWensat=false): %q (err=%q)", sk1.LastSweepSummary, sk1.LastError)
	}
	// Verify the 4 split commits on the same page were revealed in ONE batched RevealPageBatch(37) tx.
	_, ledgerEntries, _, _ := custSvc.ListActivity(ctx, w.ID)
	revealTxCount := 0
	for _, le := range ledgerEntries {
		if le.Operation == custody.MiningOpReveal {
			revealTxCount++
		}
	}
	if revealTxCount != 1 {
		t.Fatalf("expected 1 batched RevealPageBatch tx for 4 same-page commits, got %d", revealTxCount)
	}
	if !sk1.ManifestCompatible || sk1.ManifestSequence != 1 || sk1.ManifestStatus != "pinned" {
		t.Fatalf("expected pinned manifest on SelfKeeperStatus, got %+v", sk1)
	}

	// 3. Opt in AutoStakeWensat=true and run sweep -> Auto-Stakes >= 1 WENSAT without ever calling Unstake.
	pol.Mining.AutoStakeWensat = true
	w, err = custSvc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	sk2, err := eng.TriggerSelfKeeperSweep(ctx)
	if err != nil || !strings.Contains(sk2.LastSweepSummary, "auto-staked 2 SAT") {
		t.Fatalf("expected AutoStakeWensat=true sweep to auto-stake 2 SAT, got %+v err=%v", sk2, err)
	}

	// 4. Verify real on-chain Streak from settled round #20, Balanced-A Treasury LP burned, and SessionState op.
	streak, err := eng.ListStreak(ctx, 24)
	if err != nil || len(streak) == 0 || streak[len(streak)-1].RoundSlot != settledSlot || streak[len(streak)-1].MoveBps != 15 {
		t.Fatalf("expected real decoded settled streak for slot 20 (+15bps), got %+v err=%v", streak, err)
	}
	pStats, err := eng.ProtocolStats(ctx, "devnet")
	if err != nil || pStats.LPBurnedSOL != 12.5 || pStats.BoostBudgetSat != 400_000 || pStats.BoostMultiplier != 24 || pStats.FeeSplit != [4]int{72, 13, 10, 5} {
		t.Fatalf("unexpected Balanced-A ProtocolStats: %+v err=%v", pStats, err)
	}
	if _, _, sErr := eng.SubmitSessionOp(ctx, w.ID, "devnet", "stop", 7, 0, 0, 0, 0, 0, 0, "", true, false); sErr != nil {
		t.Fatalf("SubmitSessionOp(stop) failed: %v", sErr)
	}

	// 5. Background Start + clean StopKeeper; collect lifecycle events.
	eng.Start(ctx)
	deadline := time.After(500 * time.Millisecond)
	seenEvents := make(map[string]bool)
loop:
	for {
		select {
		case ev := <-evCh:
			seenEvents[ev.Event] = true
			if seenEvents["round.reveal_window"] && seenEvents["stake.matured"] && seenEvents["manifest.updated"] {
				break loop
			}
		case <-deadline:
			break loop
		}
	}
	if !seenEvents["round.opened"] || !seenEvents["round.reveal_window"] || !seenEvents["stake.matured"] || !seenEvents["manifest.updated"] {
		t.Fatalf("missing expected lifecycle events, saw=%v", seenEvents)
	}
	eng.StopKeeper()
	if stStop := eng.SelfKeeperStatus(ctx); stStop.Running {
		t.Fatal("expected SelfKeeper stopped cleanly")
	}
}

func TestSelfKeeperDecoupledRevealLockedGuardStepUpSaltAndBackup(t *testing.T) {
	t.Setenv("FASED_FAST_TEST_KDF", "1")
	ctx := t.Context()

	epoch := int64(1_700_000_000)
	var curNow atomic.Int64
	curNow.Store(epoch + 22*600 - 120)

	custSvc, err := custody.NewService(custody.Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	w, err := custSvc.CreateNativeWallet(ctx, "Manual Reveal Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	// Turn OFF AutoClaim AND keep ApprovalManualReview: Auto-Reveal MUST still work!
	pol := custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalManualReview,
		AutoApproveMaxUSD: 0,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap:            custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 100_000_000, MaxDailyRaw: 500_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 80_000_000,
			MaxDailySOLLamports:   300_000_000,
			AllowedStrategies:     []string{"wide", "center"},
			AutoClaim:             false,
		},
	}
	w, err = custSvc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		Custody:     custSvc,
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. DryRunPreview -> ReviewID step-up commit MUST preserve sealed commit salt!
	dryRev, _, err := eng.SubmitCommit(ctx, CommitRequest{
		WalletID:      w.ID,
		Cluster:       "devnet",
		AmountSOL:     0.02,
		StrategyID:    "center",
		DryRunPreview: true,
	})
	if err != nil || dryRev.ID == "" {
		t.Fatalf("DryRunPreview commit failed: rev=%+v err=%v", dryRev, err)
	}
	_, led, err := eng.SubmitCommit(ctx, CommitRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		AmountSOL:  0.02,
		StrategyID: "center",
		ReviewID:   dryRev.ID,
	})
	if err != nil || led == nil {
		t.Fatalf("Step-up ReviewID commit failed: led=%+v err=%v", led, err)
	}

	var storedSalt string
	var commitSlot uint64
	if qErr := eng.db.QueryRowContext(ctx, `SELECT round_slot, salt_hex FROM mining_entries WHERE wallet_id = ? AND kind = 'commit' LIMIT 1`, w.ID).Scan(&commitSlot, &storedSalt); qErr != nil {
		t.Fatalf("expected recorded step-up commit row: %v", qErr)
	}
	if !strings.HasPrefix(storedSalt, sealedSaltPrefix) {
		t.Fatalf("expected preserved sealed salt after ReviewID step-up commit, got %q", storedSalt)
	}

	// 2. Portable passphrase-encrypted salt backup round-trip to a fresh Engine (different local saltKey!).
	bundle, err := eng.ExportSaltBackup(ctx, SaltBackupExportRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		Passphrase: "correct horse battery staple",
	})
	if err != nil || bundle.EntryCount != 1 || bundle.Schema != saltBackupSchemaV1 {
		t.Fatalf("ExportSaltBackup unexpected: bundle=%+v err=%v", bundle, err)
	}

	destEng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		Custody:     custSvc,
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer destEng.Close()

	// Wrong passphrase rejected.
	if _, err := destEng.ImportSaltBackup(ctx, SaltBackupImportRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		Passphrase: "wrong passphrase!",
		Bundle:     bundle,
	}); err == nil {
		t.Fatal("expected wrong passphrase to fail salt backup import")
	}
	imp, err := destEng.ImportSaltBackup(ctx, SaltBackupImportRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		Passphrase: "correct horse battery staple",
		Bundle:     bundle,
	})
	if err != nil || imp.Imported != 1 || imp.Skipped != 0 {
		t.Fatalf("ImportSaltBackup failed: res=%+v err=%v", imp, err)
	}
	// Re-importing same bundle is idempotent (skipped=1).
	imp2, err := destEng.ImportSaltBackup(ctx, SaltBackupImportRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		Passphrase: "correct horse battery staple",
		Bundle:     bundle,
	})
	if err != nil || imp2.Imported != 0 || imp2.Skipped != 1 {
		t.Fatalf("expected idempotent re-import skipped=1, got %+v err=%v", imp2, err)
	}

	// 3. Locked phase (RemainingSec <= 30) MUST NOT attempt reveal!
	endsAt := int64(commitSlot) * 600
	curNow.Store(endsAt - 25)
	skLocked, err := eng.TriggerSelfKeeperSweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(skLocked.LastSweepSummary, "revealed") {
		t.Fatalf("must NOT reveal during locked phase (rem<=30s), got %q", skLocked.LastSweepSummary)
	}

	// 4. Inside reveal window (30 < rem <= 58): Auto-Reveal succeeds even with AutoClaim=false & ManualReview!
	curNow.Store(endsAt - 45)
	skRev, err := eng.TriggerSelfKeeperSweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(skRev.LastSweepSummary, "revealed 1") {
		t.Fatalf("expected decoupled Auto-Reveal to reveal 1 commit with AutoClaim=false, got %q (err=%q)", skRev.LastSweepSummary, skRev.LastError)
	}

	// 5. selectBestCommitShard prefers least-loaded shard with single-page fit for multi-leg commit.
	rk := &onchain.WENMiningRoundAccount{ShardCount: 4}
	shards := map[uint8]*onchain.WENMiningRoundShardAccount{
		0: {ShardID: 0, Count: 6},  // only 2 slots left on page 0 -> cannot fit 4 legs
		1: {ShardID: 1, Count: 14}, // only 2 slots left on page 1 -> cannot fit 4 legs
		2: {ShardID: 2, Count: 8},  // 8 slots left on page 1 -> FITS 4 legs!
		3: {ShardID: 3, Count: 10}, // 6 slots left on page 1 -> fits, higher count than shard 2
	}
	picked, baseIdx, pickErr := selectBestCommitShard(rk, shards, 0, false, 4)
	if pickErr != nil || picked != 2 || baseIdx != 8 {
		t.Fatalf("expected shard 2 (count 8, fits 4 legs on 1 page), got shard=%d baseIdx=%d err=%v", picked, baseIdx, pickErr)
	}

	// 6. Verify planTier2FallbackStep handles unsharded Stage 1/2 entry counts (NOT page counts!) & predecessor checks.
	prevSlot := uint64(40)
	rtSettled := uint64(39)
	unshardedRk := onchain.WENMiningRoundAccount{
		OriginalPhase: 0, // Bootstrap round: final ScanPagesBatch must wait for PreviousSlot == rt.SettledSlot!
		Stage:         1,
		ShardCount:    0,
		Count:         12,
		Scanned:       8, // 8 entries scanned -> next page is 1 (final page)
		PreviousSlot:  &prevSlot,
	}
	if _, ok := eng.planTier2FallbackStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", 41, unshardedRk, &onchain.WENMiningRuntimeAccount{SettledSlot: &rtSettled}); ok {
		t.Fatal("expected bootstrap final scan_pages blocked when previous_slot != runtime.settled_slot")
	}
	unshardedRk.OriginalPhase = 1
	reqScan, ok := eng.planTier2FallbackStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", 41, unshardedRk, &onchain.WENMiningRuntimeAccount{SettledSlot: &rtSettled})
	if !ok || reqScan.FallbackStep != "scan_pages" || reqScan.ShardID != onchain.WENMiningUnshardedShardID || reqScan.StartPage != 1 || reqScan.PageCount != 1 {
		t.Fatalf("unexpected unsharded scan plan: ok=%v req=%+v", ok, reqScan)
	}
	unshardedRk.Stage = 2
	unshardedRk.Scanned = 12
	unshardedRk.Allocated = 12
	// Wave 3 HoL decoupling:
	// 1. Bootstrap (OriginalPhase == 0): Predecessor 40 != settled 39 -> must NOT submit finish yet!
	unshardedRk.OriginalPhase = 0
	if _, ok := eng.planTier2FallbackStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", 41, unshardedRk, &onchain.WENMiningRuntimeAccount{Phase: 0, SettledSlot: &rtSettled}); ok {
		t.Fatal("expected bootstrap finish blocked when previous_slot != runtime.settled_slot")
	}
	// 2. Normal (OriginalPhase == 1): blocked if runtime is still Bootstrap (0) or Draining (2),
	//    allowed out-of-order once runtime is Normal (Phase == 1) even when settled_slot (39) != previous_slot (40).
	unshardedRk.OriginalPhase = 1
	if _, ok := eng.planTier2FallbackStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", 41, unshardedRk, &onchain.WENMiningRuntimeAccount{Phase: 0, SettledSlot: &rtSettled}); ok {
		t.Fatal("expected normal finish blocked while runtime is in bootstrap phase 0")
	}
	reqFinNormal, ok := eng.planTier2FallbackStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", 41, unshardedRk, &onchain.WENMiningRuntimeAccount{Phase: 1, SettledSlot: &rtSettled})
	if !ok || reqFinNormal.FallbackStep != "finish" {
		t.Fatalf("expected normal finish allowed out-of-order when runtime phase==1: ok=%v req=%+v", ok, reqFinNormal)
	}
	// 3. Bootstrap finish succeeds once predecessor settled.
	unshardedRk.OriginalPhase = 0
	rtSettled = 40
	reqFin, ok := eng.planTier2FallbackStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", 41, unshardedRk, &onchain.WENMiningRuntimeAccount{Phase: 0, SettledSlot: &rtSettled})
	if !ok || reqFin.FallbackStep != "finish" {
		t.Fatalf("expected bootstrap finish once predecessor settled: ok=%v req=%+v", ok, reqFin)
	}

	// 7. Verify MasterChef pending staking BTC computation (even when UnclaimedBtc == 0).
	st := &onchain.WENMiningStakingStateAccount{
		TotalActiveStake:    100_000_000_000, // 100 WENSAT
		AccBtcPerSatE18:     big.NewInt(1_000_000_000_000),
		TotalBtcDistributed: 100_000,
		StreamRemainingBtc:  50_000,
		StreamLastTs:        1000,
		StreamEndTs:         2000,
	}
	pos := &onchain.WENMiningStakePositionAccount{
		ActiveStake:   50_000_000_000, // 50 WENSAT (50% share)
		RewardDebtBtc: new(big.Int).Mul(big.NewInt(50_000_000_000), big.NewInt(1_000_000_000_000)),
		UnclaimedBtc:  0,
	}
	// At t=1500 (50% of stream elapsed): 25,000 BTC atoms released -> 50% share = 12,500 BTC atoms claimable.
	if got := computeClaimableStakingBtcAtoms(st, pos, 1500); got != 12_500 {
		t.Fatalf("expected 12500 MasterChef pending BTC atoms, got %d", got)
	}
	// Zero totalActiveStake must NOT release stream.
	stZero := *st
	stZero.TotalActiveStake = 0
	if projDist, projRem := projectStakingStreamWithActive(stZero.TotalBtcDistributed, stZero.StreamRemainingBtc, 0, stZero.StreamLastTs, stZero.StreamEndTs, 1500); projDist != 100_000 || projRem != 50_000 {
		t.Fatalf("zero totalActiveStake must freeze stream, got dist=%d rem=%d", projDist, projRem)
	}
	// Verify weightedShareU64 zero for loser (CreditPpm == 0) and exact for winner.
	if got := weightedShareU64(1_000_000, big.NewInt(0), big.NewInt(500_000_000)); got != 0 {
		t.Fatalf("loser must get 0 BTC, got %d", got)
	}
	if got := weightedShareU64(1_000_000, big.NewInt(250_000_000), big.NewInt(1_000_000_000)); got != 250_000 {
		t.Fatalf("expected 250000 weighted BTC share, got %d", got)
	}
}

// A slow provider for the first wallet must not starve a second wallet.
type revealBarrier struct {
	custody.Backend
	arrivals chan string
}

func (b *revealBarrier) PrepareReview(ctx context.Context, req custody.PrepareReviewRequest) (custody.WalletReview, error) {
	if req.Operation == custody.MiningOpReveal {
		select {
		case b.arrivals <- req.WalletID:
		case <-b.arrivals:
		case <-time.After(time.Second):
			return custody.WalletReview{}, errors.New("other wallet blocked")
		}

	}
	return b.Backend.PrepareReview(ctx, req)
}

func TestPhase5MultiWalletSelfKeeperSweepSessionAndStreakIsolation(t *testing.T) {
	t.Parallel()
	runMultiWalletSweep(t, revealHealthy)
}

func TestMultiWalletRevealRecoveryAfterRestart(t *testing.T) {
	t.Parallel()
	runMultiWalletSweep(t, revealRestart)
}

func TestMultiWalletRevealRecoveryWithoutRestart(t *testing.T) {
	t.Parallel()
	runMultiWalletSweep(t, revealTransient)
}

type revealTestMode uint8

const (
	revealHealthy revealTestMode = iota
	revealRestart
	revealTransient
)

// Simulate an unreachable provider before the affected wallet can sign.
type miningReviewOutage struct {
	custody.Backend
	operation string
	blocked   string
	failures  atomic.Int32
	reviews   atomic.Int32
}

func (b *miningReviewOutage) PrepareReview(ctx context.Context, req custody.PrepareReviewRequest) (custody.WalletReview, error) {
	if req.Operation == b.operation {
		b.reviews.Add(1)
	}
	if req.Operation == b.operation && req.WalletID == b.blocked {
		b.failures.Add(1)
		return custody.WalletReview{}, errors.New("simulated RPC interruption before mining review")
	}
	return b.Backend.PrepareReview(ctx, req)
}

func runMultiWalletSweep(t *testing.T, mode revealTestMode) {
	t.Helper()
	ctx := t.Context()

	custSvc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	wVault, err := custSvc.CreateNativeWallet(ctx, "Vault Cold", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	w1, err := custSvc.CreateNativeWallet(ctx, "Miner One", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := custSvc.CreateNativeWallet(ctx, "Miner Two", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	configureMiner := func(w custody.WalletPublic, sweepToVault bool) custody.WalletPublic {
		pol := w.Policy
		pol.ApprovalMode = custody.ApprovalBoundedAuto
		pol.AutoApproveMaxUSD = 50
		pol.Operations = append(custody.AllMiningOperations(), "solana.nativeTransfer")
		pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID}
		pol.SOLCap = custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 2_000_000_000, MaxDailyRaw: 5_000_000_000}
		pol.Mining = &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 500_000_000,
			MaxDailySOLLamports:   2_000_000_000,
			AllowedStrategies:     []string{"wide", "center", "trend-up"},
			AutoClaim:             true,
		}
		if sweepToVault {
			pol.Destinations = []string{wVault.PublicKey}
			pol.Sweep = &custody.SweepPolicy{
				Enabled:              true,
				Destination:          wVault.Handle,
				TriggerAboveLamports: 1_000_000_000,
				KeepReserveLamports:  500_000_000,
				SweepPercent:         50,
			}
		}
		updated, uErr := custSvc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
		if uErr != nil {
			t.Fatalf("UpdatePolicy(%s): %v", w.Name, uErr)
		}
		return updated
	}
	w1 = configureMiner(w1, true)
	w2 = configureMiner(w2, false)

	// Start in commit window (450s remaining before round end).
	baseSlot := uint64(1750000000 / 600)
	endsAt := int64(baseSlot) * 600
	var curNow atomic.Int64
	curNow.Store(endsAt - 450)

	cfg := Config{
		DataDir:     t.TempDir(),
		Custody:     custSvc,
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	}
	eng, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if eng != nil {
			eng.Close()
		}
	}()

	// Create separate sessions for Miner One and Miner Two and verify per-wallet isolation.
	if _, err := eng.CreateSession(ctx, SessionRecord{
		WalletID: w1.ID, WalletHandle: w1.Handle, Cluster: "devnet", StrategyID: "center", Mode: "auto", PerRoundSOL: 0.02,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateSession(ctx, SessionRecord{
		WalletID: w2.ID, WalletHandle: w2.Handle, Cluster: "devnet", StrategyID: "wide", Mode: "auto", PerRoundSOL: 0.03,
	}); err != nil {
		t.Fatal(err)
	}
	s1, err := eng.ListSessionsForWallet(ctx, w1.ID)
	if err != nil || len(s1) != 1 || s1[0].WalletID != w1.ID {
		t.Fatalf("expected 1 isolated session for Miner One, got %+v err=%v", s1, err)
	}
	s2, err := eng.ListSessionsForWallet(ctx, w2.ID)
	if err != nil || len(s2) != 1 || s2[0].WalletID != w2.ID {
		t.Fatalf("expected 1 isolated session for Miner Two, got %+v err=%v", s2, err)
	}

	// Commit on BOTH Miner One and Miner Two in the same active round.
	sel1 := uint8(2)
	sel2 := uint8(3)
	if _, _, err := eng.SubmitCommit(ctx, CommitRequest{
		WalletID: w1.ID, Cluster: "devnet", AmountSOL: 0.02, Selection: &sel1, StrategyID: "center", Autonomous: true,
	}); err != nil {
		t.Fatalf("Miner One commit failed: %v", err)
	}
	if _, _, err := eng.SubmitCommit(ctx, CommitRequest{
		WalletID: w2.ID, Cluster: "devnet", AmountSOL: 0.03, Selection: &sel2, StrategyID: "wide", Autonomous: true,
	}); err != nil {
		t.Fatalf("Miner Two commit failed: %v", err)
	}

	// Verify streak isolation: insert a historical commit exclusively for Miner One on a settled streak slot.
	stAll, err := eng.StatusForWallet(ctx, "devnet", w1.ID)
	if err != nil || len(stAll.Streak) == 0 {
		t.Fatalf("StatusForWallet failed: %v", err)
	}
	histSlot := stAll.Streak[0].RoundSlot
	winRange := stAll.Streak[0].WinningRange
	if _, insErr := eng.db.ExecContext(ctx, `
INSERT INTO mining_entries (id, wallet_id, cluster, round_slot, shard_id, page, entry_row, kind, selection, amount_sol, salt_hex, tx_signature, revealed, status, created_at)
VALUES ('ent-hist-w1', ?, 'devnet', ?, 0, 0, 0, 'commit', ?, 0.02, '', 'sig-hist', 1, 'confirmed', ?)`,
		w1.ID, int64(histSlot), int(winRange), curNow.Load()-600,
	); insErr != nil {
		t.Fatalf("insert hist entry: %v", insErr)
	}
	streakW1, _ := eng.ListStreakForWallet(ctx, 24, w1.ID)
	streakW2, _ := eng.ListStreakForWallet(ctx, 24, w2.ID)
	if !streakW1[0].UserStaked || !streakW1[0].UserWon || streakW2[0].UserStaked || streakW2[0].UserWon {
		t.Fatalf("expected streak isolation (W1 staked+won, W2 neither), got W1=%+v W2=%+v", streakW1[0], streakW2[0])
	}

	if mode != revealHealthy {
		outage := &miningReviewOutage{Backend: custSvc, operation: custody.MiningOpReveal, blocked: w1.ID}
		eng.custody = outage
		check := func(wid string, want int) {
			t.Helper()
			var commits, revealed, receipts int
			err := eng.db.QueryRowContext(ctx, `SELECT COUNT(*) FILTER(WHERE kind='commit'), COUNT(*) FILTER(WHERE kind='commit' AND revealed=1), COUNT(*) FILTER(WHERE kind='reveal' AND status='confirmed') FROM mining_entries WHERE wallet_id=? AND cluster='devnet' AND round_slot=?`, wid, baseSlot).Scan(&commits, &revealed, &receipts)
			if err != nil || commits != 1 || revealed != want || receipts != want {
				t.Fatalf("want 1 commit and %d confirmed reveal, got %d commits, %d revealed, %d receipts: %v", want, commits, revealed, receipts, err)
			}
		}
		sweep := func() {
			t.Helper()
			status, err := eng.TriggerSelfKeeperSweep(ctx)
			if err != nil || status.SweptWallets != 2 {
				t.Fatalf("swept %d wallets: %v", status.SweptWallets, err)
			}
		}
		curNow.Store(endsAt - 52)
		sweep()
		check(w1.ID, 0)
		check(w2.ID, 1)
		curNow.Store(endsAt - 50)
		sweep()
		if outage.failures.Load() != 1 {
			t.Fatalf("expected one failed review during backoff, got %d", outage.failures.Load())
		}
		if mode == revealTransient {
			// Provider returns before the six-second backoff ends. Neither
			// an early review nor a duplicate successful reveal is safe.
			outage.blocked = ""
			curNow.Store(endsAt - 47)
			sweep()
			check(w1.ID, 0)
			check(w2.ID, 1)
			if n := outage.reviews.Load(); n != 2 {
				t.Fatalf("reviews during cooldown: %d", n)
			}
			for _, remaining := range []int64{46, 40, 31} {
				curNow.Store(endsAt - remaining)
				sweep()
				check(w1.ID, 1)
				check(w2.ID, 1)
			}
			if n := outage.reviews.Load(); n != 3 {
				t.Fatalf("expected only the interrupted review to retry, got %d attempts", n)
			}
			return
		}
		if err := eng.Close(); err != nil {
			t.Fatal(err)
		}
		eng = nil
		curNow.Store(endsAt - 44)
		outage.blocked = ""
		cfg.Custody = outage
		cfg.KeeperInterval = 200 * time.Millisecond
		eng, err = NewEngine(cfg)
		if err != nil {
			t.Fatal(err)
		}
		check(w1.ID, 0)
		check(w2.ID, 1)
		// Reopen the same SQLite store and allow the real keeper loop to recover
		// the outstanding reveal without a manual sweep or a new session.
		start := time.Now()
		eng.Start(ctx)
		for {
			eng.keeperMu.Lock()
			status := eng.lastKeeperStatus
			eng.keeperMu.Unlock()
			if status.LastSweepAt == curNow.Load() && status.SweptWallets == 2 {
				break
			}
			if time.Since(start) > 5*time.Second {
				t.Fatal("background keeper did not complete its recovery sweep")
			}
			time.Sleep(10 * time.Millisecond)
		}
		eng.StopKeeper()
		t.Logf("automatic recovery sweep took %v with a %v fixture cadence", time.Since(start), cfg.KeeperInterval)
		check(w1.ID, 1)
		check(w2.ID, 1)
		curNow.Store(endsAt - 36)
		sweep()
		check(w1.ID, 1)
		check(w2.ID, 1)
		if n := outage.reviews.Load(); n != 3 {
			t.Fatalf("expected one failed and two successful reveal reviews, got %d attempts", n)
		}
		return
	}

	// Advance into reveal window (45s remaining) and run ONE TriggerSelfKeeperSweep!
	// BOTH Miner One AND Miner Two MUST be revealed, SweptWallets == 2, AND Miner One auto-sweeps excess SOL to Vault!
	eng.custody = &revealBarrier{Backend: custSvc, arrivals: make(chan string)}
	curNow.Store(endsAt - 45)
	sk, err := eng.TriggerSelfKeeperSweep(ctx)
	if err != nil {
		t.Fatalf("TriggerSelfKeeperSweep: %v", err)
	}
	if sk.SweptWallets != 2 {
		t.Fatalf("expected SweptWallets == 2 across both mining wallets, got %d (%+v)", sk.SweptWallets, sk)
	}
	for _, wid := range []string{w1.ID, w2.ID} {
		var revealed int
		if qErr := eng.db.QueryRowContext(ctx, `SELECT revealed FROM mining_entries WHERE wallet_id = ? AND round_slot = ? AND kind = 'commit'`, wid, int64(baseSlot)).Scan(&revealed); qErr != nil || revealed != 1 {
			t.Fatalf("expected wallet %s commit to be auto-revealed by multi-wallet Self-Keeper, revealed=%d err=%v (summary=%q)", wid, revealed, qErr, sk.LastSweepSummary)
		}
	}
	if !strings.Contains(sk.LastSweepSummary, "swept") {
		t.Fatalf("expected post-claim auto-sweep summary for Miner One -> Vault, got %q", sk.LastSweepSummary)
	}
}

// Stage 3 RPC Regression Guard (fased-rpc-testing-and-overuse-guide.md):
// 1. Idle sweep with 0 active mining wallets issues 0 RPC calls.
// 2. 1 idle mining wallet with Sweep.Enabled issues 0 getAssetsByOwner DAS calls when nothing was claimed.
// 3. BPF ProgramData upgrade-authority read uses dataSlice (offset=0, length=45, rxBytes <= 1 KiB, never full ~860 KiB ELF).
// 4. 2nd sweep within 15s TTL hits global + wallet snapshot caches (0 extra getMultipleAccounts calls).
func TestSelfKeeperRPCBudgetIdleSweepDataSliceAndCache(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var rpcMu sync.Mutex
	methodCounts := map[string]int{}
	var totalCalls atomic.Int64
	var totalRxBytes atomic.Int64
	var sawProgDataSlice atomic.Bool
	var sawProgDataUnsliced atomic.Bool

	prog := onchain.WENMiningDevnetProgramID
	ledger := onchain.WENMiningDevnetLedgerID
	mint, _ := onchain.WENMiningMintPDA(prog, ledger)
	rtAddr, _ := onchain.WENMiningRuntimePDA(prog, ledger)
	progDataPub, _, _ := ed25519.GenerateKey(nil)
	progDataAddr := onchain.Base58(progDataPub)
	authPub, _, _ := ed25519.GenerateKey(nil)

	// Build 36-byte BPF Loader Upgradeable Program account pointing to progDataAddr.
	progAcc := make([]byte, 36)
	binary.LittleEndian.PutUint32(progAcc[0:4], 2)
	copy(progAcc[4:36], progDataPub)

	// Build 45-byte ProgramData header (variant=3, slot=100, hasAuth=1, auth=authPub).
	progDataHeader := make([]byte, 45)
	binary.LittleEndian.PutUint32(progDataHeader[0:4], 3)
	binary.LittleEndian.PutUint64(progDataHeader[4:12], 100)
	progDataHeader[12] = 1
	copy(progDataHeader[13:45], authPub)

	var nowVal atomic.Int64
	nowVal.Store(1796068800)
	rtFrame := buildTestRuntimeFrame(ledger, mint, onchain.WENMiningDevnetBTCMint, nowVal.Load()-6000, 1)

	mockRT := testRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		totalCalls.Add(1)
		rpcMu.Lock()
		methodCounts[req.Method]++
		rpcMu.Unlock()

		var body string
		switch req.Method {
		case "getGenesisHash":
			body = `{"jsonrpc":"2.0","id":1,"result":"` + custody.SolanaDevnetGenesis + `"}`
		case "getSlot":
			body = `{"jsonrpc":"2.0","id":1,"result":12345}`
		case "getMultipleAccounts":
			var params []json.RawMessage
			_ = json.Unmarshal(req.Params, &params)
			var addrs []string
			if len(params) > 0 {
				_ = json.Unmarshal(params[0], &addrs)
			}
			var opts struct {
				DataSlice *struct {
					Offset int `json:"offset"`
					Length int `json:"length"`
				} `json:"dataSlice"`
			}
			if len(params) > 1 {
				_ = json.Unmarshal(params[1], &opts)
			}
			vals := make([]any, len(addrs))
			for i, a := range addrs {
				switch a {
				case prog:
					vals[i] = map[string]any{"owner": "BPFLoaderUpgradeab1e11111111111111111111111", "lamports": 1000, "data": []string{base64.StdEncoding.EncodeToString(progAcc), "base64"}}
				case rtAddr:
					vals[i] = map[string]any{"owner": prog, "lamports": 1000, "data": []string{base64.StdEncoding.EncodeToString(rtFrame), "base64"}}
				case progDataAddr:
					if opts.DataSlice != nil && opts.DataSlice.Offset == 0 && opts.DataSlice.Length <= 64 {
						sawProgDataSlice.Store(true)
						vals[i] = map[string]any{"owner": "BPFLoaderUpgradeab1e11111111111111111111111", "lamports": 1000, "data": []string{base64.StdEncoding.EncodeToString(progDataHeader), "base64"}}
					} else {
						sawProgDataUnsliced.Store(true)
						vals[i] = map[string]any{"owner": "BPFLoaderUpgradeab1e11111111111111111111111", "lamports": 1000, "data": []string{base64.StdEncoding.EncodeToString(make([]byte, 860*1024)), "base64"}}
					}
				default:
					// Return 50_000_000 lamports (0.05 SOL, below sweep trigger) for wallet pubkey reads, nil for closed slots.
					vals[i] = map[string]any{"owner": custody.SolanaSystemProgram, "lamports": 50_000_000, "data": []string{"", "base64"}}
				}
			}
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"value": vals}})
			body = string(b)
		default:
			body = `{"jsonrpc":"2.0","id":1,"result":null}`
		}
		totalRxBytes.Add(int64(len(body)))
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})

	custSvc, err := custody.NewService(custody.Config{
		DataDir:      t.TempDir(),
		FixtureMode:  true,
		FastKDF:      true,
		RPCTransport: mockRT,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		Custody:     custSvc,
		FixtureMode: false,
		HTTPClient:  &http.Client{Transport: mockRT},
		Now:         func() time.Time { return time.Unix(nowVal.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. 0 active mining wallets -> strictly 0 RPC calls!
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("idle sweep failed: %v", err)
	}
	if got := totalCalls.Load(); got != 0 {
		t.Fatalf("expected 0 RPC calls when 0 mining wallets exist, got %d (%+v)", got, methodCounts)
	}

	// 2. Add 1 mining wallet on Helius with Auto-Sweep ON (trigger above 0.5 SOL, wallet holds 0.05 SOL).
	vaultW, err := custSvc.CreateNativeWallet(ctx, "Vault", custody.RoleVault, "https://devnet.helius-rpc.com/?api-key=test-budget")
	if err != nil {
		t.Fatal(err)
	}
	minerW, err := custSvc.CreateNativeWallet(ctx, "Idle Miner", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=test-budget")
	if err != nil {
		t.Fatal(err)
	}
	pol := minerW.Policy
	pol.ApprovalMode = custody.ApprovalBoundedAuto
	pol.Sweep = &custody.SweepPolicy{
		Enabled:              true,
		Destination:          vaultW.PublicKey,
		TriggerAboveLamports: 500_000_000,
		KeepReserveLamports:  100_000_000,
	}
	if _, err := custSvc.UpdatePolicy(ctx, minerW.ID, pol, true, minerW.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	// Reset counters after wallet creation verify calls.
	totalCalls.Store(0)
	totalRxBytes.Store(0)
	rpcMu.Lock()
	clear(methodCounts)
	rpcMu.Unlock()

	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("1-wallet idle sweep 1 failed: %v", err)
	}
	// A cold global read starts a recent-round backfill. Charge its RPCs to
	// the sweep that started it before sampling counters or advancing time.
	eng.waitBackgroundSync()
	rpcMu.Lock()
	dasCalls := methodCounts["getAssetsByOwner"]
	firstSweepGMA := methodCounts["getMultipleAccounts"]
	rpcMu.Unlock()
	if dasCalls != 0 {
		t.Fatalf("expected 0 getAssetsByOwner DAS calls for idle wallet with Sweep.Enabled, got %d", dasCalls)
	}
	if !sawProgDataSlice.Load() || sawProgDataUnsliced.Load() {
		t.Fatalf("expected ProgramData read to use dataSlice <=64B (sliced=%v unsliced=%v)", sawProgDataSlice.Load(), sawProgDataUnsliced.Load())
	}
	if totalRxBytes.Load() > 64*1024 {
		t.Fatalf("unexpected large RPC rxBytes=%d (ELF likely fetched without dataSlice)", totalRxBytes.Load())
	}

	// 3. 2nd sweep 5s later (within 15s TTL) must hit caches with 0 extra getMultipleAccounts & 0 DAS calls!
	nowVal.Add(5)
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("1-wallet idle sweep 2 failed: %v", err)
	}
	eng.waitBackgroundSync()
	rpcMu.Lock()
	secondSweepGMA := methodCounts["getMultipleAccounts"]
	secondSweepDAS := methodCounts["getAssetsByOwner"]
	rpcMu.Unlock()
	if secondSweepDAS != 0 {
		t.Fatalf("expected 0 DAS calls on 2nd idle sweep, got %d", secondSweepDAS)
	}
	if secondSweepGMA != firstSweepGMA {
		t.Fatalf("expected 2nd sweep within TTL to hit global+wallet caches (first=%d, after2nd=%d)", firstSweepGMA, secondSweepGMA)
	}
}

func TestKeeperRevealPrioritySingleWallet(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1795800000+22*600-47, 0)
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	round := eng.CurrentRound(ctx, "devnet")
	if round.RemainingSec <= 30 || round.RemainingSec > 58 {
		t.Fatalf("fixture not in reveal window: %d", round.RemainingSec)
	}
	target := sweepTarget{cluster: "devnet", wallet: custody.WalletPublic{ID: "only-miner"}}
	if res := eng.prioritizeReveals(ctx, []sweepTarget{target}); res[0].revealSlot != 0 {
		t.Fatal("idle keeper must not try reveal")
	}
	eng.recordEntry(ctx, target.wallet.ID, "devnet", round.RoundSlot, 0, 0, 0, 1, false, false, "commit", nil, "wide", 0.02, 0, 0, "", "sig-single", custody.LedgerConfirmed)
	op := fmt.Sprintf("reveal:only-miner:devnet:%d", round.RoundSlot)
	eng.recordKeeperOpOutcomeWithDelay(op, false, now.Unix(), 6)
	res := eng.prioritizeReveals(ctx, []sweepTarget{target})[0]
	if res.revealSlot != round.RoundSlot || res.activeCommits != 1 {
		t.Fatalf("single wallet skipped priority pass: %+v", res)
	}
}

func TestKeeperResumeAfterSleep(t *testing.T) {
	t.Parallel()
	var slept atomic.Int64
	clock := func() time.Time { return time.Now().Add(time.Duration(slept.Load())) }
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true, Now: clock, KeeperInterval: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	eng.Start(t.Context())
	// No normal sweep is due for 30 seconds. Advance wall time alone to
	// model suspend on systems whose monotonic clock stops while asleep.
	time.Sleep(100 * time.Millisecond)
	before := time.Now()
	slept.Store(int64(4 * time.Minute))
	for time.Since(before) < 4*time.Second {
		eng.keeperMu.Lock()
		at := eng.lastKeeperStatus.LastSweepAt
		eng.keeperMu.Unlock()
		if at >= before.Add(4*time.Minute).Unix() {
			t.Logf("resumed sweep after %v", time.Since(before))
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("keeper still waiting on pre-suspend timer")
}

// Two real policy-bound sessions with a simulated chain. Only the first
// wallet runs out of funds. The simulated signer still has enough for reveals.
func testLowSOLRecovery(t *testing.T, e *Engine, cfg Config, now *atomic.Int64, balance *atomic.Uint64, epoch int64, first, second custody.WalletPublic) {
	t.Helper()
	ctx := t.Context()
	defer func() {
		if e != nil {
			e.Close()
		}
	}()
	balance.Store(8_000_000_000)
	for _, w := range []custody.WalletPublic{first, second} {
		_, err := e.CreateSession(ctx, SessionRecord{WalletID: w.ID, SessionPolicyHash: w.Policy.PolicyHash, Cluster: "devnet", Mode: "auto", StrategyID: "wide", Curve: CurveFromBuckets(BuiltInPresetWeights["wide"]), PerRoundSOL: 0.06, DepositSOL: 0.30, RoundsCount: 5, SelectedSlots: []uint64{22, 23, 24, 26, 27}})
		if err != nil {
			t.Fatal(err)
		}
	}
	sweep := func(slot, remaining int64) SelfKeeperStatus {
		t.Helper()
		now.Store(epoch + slot*600 - remaining)
		st, err := e.TriggerSelfKeeperSweep(ctx)
		if err != nil || st.SweptWallets != 2 {
			t.Fatalf("sweep %d: %v, %s", slot, err, st.LastError)
		}
		return st
	}
	session := func(id string) SessionRecord {
		t.Helper()
		rows, err := e.ListSessionsForWallet(ctx, id)
		if err != nil || len(rows) != 1 {
			t.Fatalf("session: %d, %v", len(rows), err)
		}
		return rows[0]
	}
	check := func(id string, round, legs, reveals int) {
		t.Helper()
		var n, r int
		err := e.db.QueryRow("SELECT count(*),COALESCE(sum(revealed),0) FROM mining_entries WHERE kind='commit' AND wallet_id=? AND round_slot=?", id, round).Scan(&n, &r)
		if err != nil || n != legs || r != reveals {
			t.Fatalf("round %d got %d commits %d reveals, want %d/%d: %v (%s)", round, n, r, legs, reveals, err, session(id).LastDecision)
		}
	}
	sweep(22, 500)
	balance.Store(65_000_000)
	sweep(22, 48)
	check(first.ID, 22, 5, 5)
	check(second.ID, 22, 5, 5)
	st := sweep(23, 500)
	check(first.ID, 23, 0, 0)
	check(second.ID, 23, 5, 0)
	held := session(first.ID)
	if held.FundingHold == nil || held.FundingHold.ShortLamports != 1569600 || held.FundingHold.RoundSlot != 23 || held.FundingHold.RetryAt != now.Load()+20 {
		t.Fatalf("wrong wallet shortage: %+v", held.FundingHold)
	}
	if st.LastError != "" || e.keeperErrStreak != 0 || held.Status != "active" || held.RoundsPlayed != 1 || held.TotalCommitted != 0.06 || !strings.Contains(held.LastDecision, "Low SOL") {
		t.Fatalf("expected local hold without global backoff, decision=%q error=%q streak=%d", held.LastDecision, st.LastError, e.keeperErrStreak)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	balance.Store(8_000_000_000)
	sweep(23, 495)
	check(first.ID, 23, 0, 0)
	sweep(23, 478)
	sweep(23, 477)
	check(first.ID, 23, 5, 0)
	check(second.ID, 23, 5, 0)
	sweep(23, 48)
	check(first.ID, 23, 5, 5)
	check(second.ID, 23, 5, 5)
	balance.Store(0)
	sweep(24, 110)
	sweep(24, 65)
	balance.Store(8_000_000_000)
	sweep(24, 48)
	sweep(25, 500)
	check(first.ID, 24, 0, 0)
	check(first.ID, 25, 0, 0)
	check(second.ID, 24, 5, 5)
	if s := session(first.ID); s.FundingHold != nil || s.Status != "active" || s.LastLowSOLRound != 24 || s.TotalCommitted != 0.12 {
		t.Fatalf("unexpected status after skipped slot: %s", s.LastDecision)
	}
	sweep(26, 500)
	sweep(26, 48)
	check(first.ID, 26, 5, 5)
	check(second.ID, 26, 5, 5)
	balance.Store(0)
	sweep(27, 110)
	sweep(27, 48)
	sweep(28, 500)
	check(first.ID, 27, 0, 0)
	check(second.ID, 27, 5, 5)
	a, b := session(first.ID), session(second.ID)
	if a.Status != "closed" || a.RoundsPlayed != 3 || a.TotalCommitted != 0.18 || a.LastRoundSlot != 26 || a.LastLowSOLRound != 27 || !strings.Contains(a.LastDecision, "Skipped #27") || b.Status != "closed" || b.RoundsPlayed != 5 {
		t.Fatalf("completion %s %d %s / %s %d %s", a.Status, a.RoundsPlayed, a.LastDecision, b.Status, b.RoundsPlayed, b.LastDecision)
	}
}
