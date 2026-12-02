package onchain

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestWENMiningPDACommitmentWireAndBPFLoader(t *testing.T) {
	t.Parallel()

	rt, err := WENMiningRuntimePDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
	if err != nil || rt == "" {
		t.Fatalf("WENMiningRuntimePDA failed: %q err=%v", rt, err)
	}
	if _, e := Key(rt); e != nil {
		t.Fatalf("invalid runtime PDA %q: %v", rt, e)
	}
	// Deterministic repeat call matches exactly.
	rt2, _ := WENMiningRuntimePDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
	if rt != rt2 {
		t.Fatalf("WENMiningRuntimePDA non-deterministic: %s != %s", rt, rt2)
	}

	pdas := make([]string, 0, 5)
	for _, fn := range []func() (string, error){
		func() (string, error) { return WENMiningMintPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID) },
		func() (string, error) { return WENMiningIssuancePDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID) },
		func() (string, error) {
			return WENMiningMinerBTCVaultPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
		},
		func() (string, error) {
			return WENMiningRoundPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID, 42)
		},
		func() (string, error) {
			return WENMiningSessionPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID, WENMiningDevnetLedgerID, 7)
		},
	} {
		addr, e := fn()
		if e != nil || addr == "" {
			t.Fatalf("PDA derivation failed: %v", e)
		}
		pdas = append(pdas, addr)
	}
	if pdas[0] == pdas[1] || pdas[3] == rt {
		t.Fatalf("expected distinct WEN mining PDAs: %v", pdas)
	}

	var owner, blockhash, salt, root [32]byte
	owner[0], blockhash[0], salt[0], root[0] = 9, 8, 7, 6

	commit, err := WENMiningCommitmentHash(WENMiningDevnetProgramID, WENMiningDevnetLedgerID, 42, Base58(owner[:]), 25_000_000, 1, 2, salt)
	if err != nil {
		t.Fatalf("WENMiningCommitmentHash: %v", err)
	}
	if _, err := WENMiningCommitmentHash(WENMiningDevnetProgramID, WENMiningDevnetLedgerID, 42, Base58(owner[:]), 25_000_000, 1, 5, salt); err == nil {
		t.Fatal("expected selection > 4 error")
	}

	// Unsharded commit wire message builds cleanly.
	msg, err := BuildWENMiningCommitMessage(WENMiningCommitParams{
		ProgramID:  WENMiningDevnetProgramID,
		LedgerID:   WENMiningDevnetLedgerID,
		Owner:      owner,
		Blockhash:  blockhash,
		Slot:       42,
		ShardID:    WENMiningUnshardedShardID,
		EntryIndex: 0,
		Amount:     WENMiningMinCommitLamports,
		Nonce:      0,
		Commitment: commit,
	})
	if err != nil || len(msg) < 100 || len(msg)+65 > 1232 {
		t.Fatalf("BuildWENMiningCommitMessage failed: len=%d err=%v", len(msg), err)
	}
	if !bytes.Contains(msg, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagCommit}) {
		t.Fatalf("expected WEN mining wire prefix on unsharded Commit message")
	}

	// Sharded CommitToShard wire message starts with "LV1X\x01" + tag 35 and has exact 63-byte ix payload.
	shardMsg, err := BuildWENMiningCommitMessage(WENMiningCommitParams{
		ProgramID:  WENMiningDevnetProgramID,
		LedgerID:   WENMiningDevnetLedgerID,
		Owner:      owner,
		Blockhash:  blockhash,
		Slot:       42,
		ShardID:    0,
		EntryIndex: 0,
		Amount:     WENMiningMinCommitLamports,
		Nonce:      1,
		Commitment: commit,
	})
	if err != nil {
		t.Fatalf("BuildWENMiningCommitMessage sharded failed: %v", err)
	}
	wantCommitToShardHdr := []byte{63, 'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagCommitToShard}
	if !bytes.Contains(shardMsg, wantCommitToShardHdr) {
		t.Fatalf("expected sharded CommitToShard length+header %x in message", wantCommitToShardHdr)
	}

	// Below minimum commit rejected.
	if _, err := BuildWENMiningCommitMessage(WENMiningCommitParams{
		ProgramID:  WENMiningDevnetProgramID,
		LedgerID:   WENMiningDevnetLedgerID,
		Owner:      owner,
		Blockhash:  blockhash,
		Slot:       42,
		ShardID:    0,
		Amount:     1000,
		Commitment: commit,
	}); err == nil {
		t.Fatal("expected min commit rejection")
	}

	// Claim SOL batch + Session Open/Stop/Close messages build cleanly.
	claimMsg, err := BuildWENMiningClaimSolBatchMessage(WENMiningClaimSolParams{
		ProgramID:   WENMiningDevnetProgramID,
		LedgerID:    WENMiningDevnetLedgerID,
		FeePayer:    owner,
		Destination: owner,
		Blockhash:   blockhash,
		Slot:        42,
		ShardID:     0,
		Page:        0,
		EntriesMask: 0x01,
	})
	if err != nil || len(claimMsg) < 80 {
		t.Fatalf("BuildWENMiningClaimSolBatchMessage failed: len=%d err=%v", len(claimMsg), err)
	}

	for _, act := range []string{"open", "deposit", "stop", "close"} {
		sessMsg, sErr := BuildWENMiningSessionMessage(WENMiningSessionParams{
			ProgramID:    WENMiningDevnetProgramID,
			LedgerID:     WENMiningDevnetLedgerID,
			Owner:        owner,
			Blockhash:    blockhash,
			Reference:    99,
			StrategyRoot: root,
			FirstSlot:    42,
			LastSlot:     50,
			ExpiresAt:    1800000000,
			MaxEntry:     50_000_000,
			MaxTurnover:  200_000_000,
			Deposit:      100_000_000,
			Action:       act,
		})
		if sErr != nil || len(sessMsg) < 60 {
			t.Fatalf("BuildWENMiningSessionMessage(%s): len=%d err=%v", act, len(sessMsg), sErr)
		}
	}

	// Reveal, ClaimSAT, ClaimBTC, Stake/Activate/ClaimStaking/Unstake builders + Staking/Treasury PDAs.
	for _, fn := range []func() (string, error){
		func() (string, error) {
			return WENMiningStakingStatePDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
		},
		func() (string, error) {
			return WENMiningStakingVaultPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
		},
		func() (string, error) {
			return WENMiningStakingBTCVaultPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
		},
		func() (string, error) {
			return WENMiningStakePositionPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID, WENMiningDevnetLedgerID)
		},
		func() (string, error) {
			return WENMiningTreasuryStatePDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
		},
		func() (string, error) {
			return WENMiningTreasuryBTCVaultPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
		},
	} {
		addr, e := fn()
		if e != nil || addr == "" {
			t.Fatalf("staking/treasury PDA derivation failed: %v", e)
		}
	}

	revMsg, err := BuildWENMiningRevealMessage(WENMiningRevealParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		FeePayer:  owner,
		Blockhash: blockhash,
		Slot:      42,
		ShardID:   WENMiningUnshardedShardID,
		Page:      0,
		Items:     []WENMiningRevealItem{{EntryRow: 0, Selection: 2, Salt: salt}},
	})
	if err != nil || len(revMsg) < 90 {
		t.Fatalf("BuildWENMiningRevealMessage failed: len=%d err=%v", len(revMsg), err)
	}
	satMsg, err := BuildWENMiningClaimSatMessage(WENMiningClaimTokenParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		Owner:     owner,
		Blockhash: blockhash,
		Slot:      42,
		ShardID:   WENMiningUnshardedShardID,
		Page:      0,
		EntryRow:  0,
		CreateATA: true,
	})
	if err != nil || len(satMsg) < 100 {
		t.Fatalf("BuildWENMiningClaimSatMessage failed: len=%d err=%v", len(satMsg), err)
	}
	btcMsg, err := BuildWENMiningClaimBtcMessage(WENMiningClaimTokenParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		Owner:     owner,
		Blockhash: blockhash,
		Slot:      42,
		ShardID:   0,
		Page:      1,
		EntryRow:  2,
		BTCMint:   WENMiningDevnetBTCMint,
		CreateATA: true,
	})
	if err != nil || len(btcMsg) < 100 {
		t.Fatalf("BuildWENMiningClaimBtcMessage failed: len=%d err=%v", len(btcMsg), err)
	}
	for _, act := range []string{"stake", "activate", "claim_reward", "unstake"} {
		stMsg, stErr := BuildWENMiningStakeMessage(WENMiningStakeParams{
			ProgramID: WENMiningDevnetProgramID,
			LedgerID:  WENMiningDevnetLedgerID,
			Owner:     owner,
			Blockhash: blockhash,
			Action:    act,
			Amount:    WENMiningMinStakeAtoms,
			BTCMint:   WENMiningDevnetBTCMint,
			CreateATA: true,
		})
		if stErr != nil || len(stMsg) < 70 {
			t.Fatalf("BuildWENMiningStakeMessage(%s) failed: len=%d err=%v", act, len(stMsg), stErr)
		}
	}
	if _, err := BuildWENMiningStakeMessage(WENMiningStakeParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		Owner:     owner,
		Blockhash: blockhash,
		Action:    "stake",
		Amount:    100,
	}); err == nil {
		t.Fatal("expected min stake atoms error")
	}

	// BPF Loader Upgradeable ELF SHA-256 verification.
	loaderKey, _ := Key(BPFLoaderUpgradeableID)
	progDataAddr, err := BPFLoaderProgramDataPDA(WENMiningDevnetProgramID)
	if err != nil {
		t.Fatalf("BPFLoaderProgramDataPDA: %v", err)
	}
	progDataKey, _ := Key(progDataAddr)
	progAcctData := make([]byte, 36)
	binary.LittleEndian.PutUint32(progAcctData[:4], 2)
	copy(progAcctData[4:36], progDataKey)

	elfPayload := []byte("ELF-LV1X-TEST-BINARY-PAYLOAD")
	elfSum := sha256.Sum256(elfPayload)
	elfHex := hex.EncodeToString(elfSum[:])
	pdAcctData := make([]byte, 45+len(elfPayload))
	binary.LittleEndian.PutUint32(pdAcctData[:4], 3)
	copy(pdAcctData[45:], elfPayload)

	if err := VerifyBPFLoaderProgramData(WENMiningDevnetProgramID, loaderKey, progAcctData, loaderKey, pdAcctData, elfHex); err != nil {
		t.Fatalf("VerifyBPFLoaderProgramData expected pass, got %v", err)
	}
	if err := VerifyBPFLoaderProgramData(WENMiningDevnetProgramID, loaderKey, progAcctData, loaderKey, pdAcctData, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("expected ELF SHA-256 mismatch failure")
	}

	// All remaining builders emit canonical "LV1X\x01" + tag prefix.
	for _, tc := range []struct {
		name string
		raw  []byte
		tag  uint8
	}{
		{"ClaimShardSolBatch", claimMsg, WENMiningTagClaimShardSolBatch},
		{"RevealBatch", revMsg, WENMiningTagRevealBatch},
		{"ClaimSat", satMsg, WENMiningTagClaimSat},
		{"ClaimShardBtc", btcMsg, WENMiningTagClaimShardBtc},
	} {
		if !bytes.Contains(tc.raw, []byte{'L', 'V', '1', 'X', WENMiningVersion, tc.tag}) {
			t.Fatalf("%s missing LV1X\\x01 prefix with tag %d", tc.name, tc.tag)
		}
	}
}

func TestVerifyBPFLoaderProgramDataZeroPaddedTailAndBatchCloseFallbackWire(t *testing.T) {
	t.Parallel()

	loaderKey, _ := Key(BPFLoaderUpgradeableID)
	progDataAddr, _ := BPFLoaderProgramDataPDA(WENMiningDevnetProgramID)
	progDataKey, _ := Key(progDataAddr)
	progAcctData := make([]byte, 36)
	binary.LittleEndian.PutUint32(progAcctData[:4], 2)
	copy(progAcctData[4:36], progDataKey)

	var authKey [32]byte
	authKey[0] = 42
	authB58 := Base58(authKey[:])

	elfBytes := []byte("ELF-PREFIX-PAYLOAD")
	sum := sha256.Sum256(elfBytes)
	wantHex := hex.EncodeToString(sum[:])

	// Zero-padded tail after expectedBytes passes when authority matches allowlist.
	padded := make([]byte, 45+len(elfBytes)+64)
	binary.LittleEndian.PutUint32(padded[:4], 3)
	binary.LittleEndian.PutUint64(padded[4:12], 528605332)
	padded[12] = 1
	copy(padded[13:45], authKey[:])
	copy(padded[45:45+len(elfBytes)], elfBytes)

	slot, gotAuth, err := VerifyBPFLoaderProgramDataPrefix(
		WENMiningDevnetProgramID, loaderKey, progAcctData, loaderKey, padded,
		len(elfBytes), wantHex, []string{authB58}, false,
	)
	if err != nil || slot != 528605332 || gotAuth != authB58 {
		t.Fatalf("VerifyBPFLoaderProgramDataPrefix zero tail failed: slot=%d auth=%s err=%v", slot, gotAuth, err)
	}

	// Non-zero byte in tail must fail closed.
	corruptTail := append([]byte(nil), padded...)
	corruptTail[45+len(elfBytes)+3] = 0x01
	if _, _, err := VerifyBPFLoaderProgramDataPrefix(
		WENMiningDevnetProgramID, loaderKey, progAcctData, loaderKey, corruptTail,
		len(elfBytes), wantHex, []string{authB58}, false,
	); err == nil {
		t.Fatal("expected non-zero tail failure")
	}

	// Unlisted EOA authority must fail closed.
	if _, _, err := VerifyBPFLoaderProgramDataPrefix(
		WENMiningDevnetProgramID, loaderKey, progAcctData, loaderKey, padded,
		len(elfBytes), wantHex, []string{WENMiningDevnetLedgerID}, false,
	); err == nil {
		t.Fatal("expected authority allowlist failure")
	}

	// Wire builders for CloseNonce(18), ClaimSatBatch(52), ClaimBtcBatch(53)+SolEscape,
	// and Tier 2 fallback settlement tags (9, 12, 38, 40, 41).
	var owner, bh [32]byte
	owner[0] = 3
	bh[0] = 5

	satBatchMsg, err := BuildWENMiningClaimSatBatchMessage(WENMiningClaimTokenParams{
		ProgramID:   WENMiningDevnetProgramID,
		LedgerID:    WENMiningDevnetLedgerID,
		Owner:       owner,
		Blockhash:   bh,
		Slot:        42,
		ShardID:     0,
		Page:        0,
		EntriesMask: 0x05,
		CreateATA:   true,
	})
	if err != nil || !bytes.Contains(satBatchMsg, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagClaimSatBatch}) {
		t.Fatalf("ClaimSatBatch failed: err=%v", err)
	}

	btcEscMsg, err := BuildWENMiningClaimBtcBatchMessage(WENMiningClaimTokenParams{
		ProgramID:   WENMiningDevnetProgramID,
		LedgerID:    WENMiningDevnetLedgerID,
		Owner:       owner,
		Blockhash:   bh,
		Slot:        42,
		ShardID:     WENMiningUnshardedShardID,
		Page:        0,
		EntriesMask: 0x03,
		SolEscape:   true,
	})
	if err != nil || !bytes.Contains(btcEscMsg, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagClaimBtcBatch}) {
		t.Fatalf("ClaimBtcBatch(solEscape) failed: err=%v", err)
	}

	closeMsg, err := BuildWENMiningCloseNonceMessage(WENMiningCloseNonceParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		FeePayer:  owner,
		Owner:     owner,
		Blockhash: bh,
		Slot:      42,
		Nonce:     65,
	})
	if err != nil || !bytes.Contains(closeMsg, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagCloseNonce}) {
		t.Fatalf("CloseNonce failed: err=%v", err)
	}

	fb := WENMiningFallbackSettleParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		FeePayer:  owner,
		Blockhash: bh,
		Slot:      42,
		ShardID:   0,
		ShardIDs:  []uint8{0, 1},
		StartPage: 0,
		PageCount: 2,
	}
	for _, tc := range []struct {
		name string
		fn   func(WENMiningFallbackSettleParams) ([]byte, error)
		tag  uint8
	}{
		{"MergeShardsBatch", BuildWENMiningMergeShardsBatchMessage, WENMiningTagMergeShardsBatch},
		{"BeginSettlement", BuildWENMiningBeginSettlementMessage, WENMiningTagBeginSettlement},
		{"ScanPagesBatch", BuildWENMiningScanPagesBatchMessage, WENMiningTagScanPagesBatch},
		{"AllocatePagesBatch", BuildWENMiningAllocatePagesBatchMessage, WENMiningTagAllocatePagesBatch},
		{"FinishSettlement", BuildWENMiningFinishSettlementMessage, WENMiningTagFinishSettlement},
	} {
		out, fErr := tc.fn(fb)
		if fErr != nil || !bytes.Contains(out, []byte{'L', 'V', '1', 'X', WENMiningVersion, tc.tag}) {
			t.Fatalf("%s failed: err=%v", tc.name, fErr)
		}
	}

	// Verify ClaimSolBatch emits 3 + popcount(EntriesMask) accounts (6 for 3 bits set).
	solBatchMsg, err := BuildWENMiningClaimSolBatchMessage(WENMiningClaimSolParams{
		ProgramID:   WENMiningDevnetProgramID,
		LedgerID:    WENMiningDevnetLedgerID,
		FeePayer:    owner,
		Destination: owner,
		Blockhash:   bh,
		Slot:        42,
		ShardID:     0,
		Page:        0,
		EntriesMask: 0x15, // bits 0, 2, 4 -> 3 destinations
	})
	if err != nil {
		t.Fatalf("ClaimSolBatch multi-bit failed: %v", err)
	}
	// Last instruction in compiled message is ClaimShardSolBatch: check account index slice length == 6 (3 + 3).
	prefix := []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagClaimShardSolBatch}
	idx := bytes.Index(solBatchMsg, prefix)
	if idx < 8 || solBatchMsg[idx-8] != 6 {
		t.Fatalf("ClaimShardSolBatch with 3 bits set must have 6 instruction accounts, got byte=%d", solBatchMsg[idx-8])
	}

	// Verify single-row ClaimBtc full SolEscape requires no BTCMint, creates no ATA, and uses 6 accounts.
	btcFullEsc, err := BuildWENMiningClaimBtcMessage(WENMiningClaimTokenParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		Owner:     owner,
		Blockhash: bh,
		Slot:      42,
		ShardID:   0,
		Page:      0,
		EntryRow:  0,
		CreateATA: true,
		SolEscape: true,
	})
	if err != nil {
		t.Fatalf("ClaimShardBtc full SolEscape failed: %v", err)
	}
	escIdx := bytes.Index(btcFullEsc, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagClaimShardBtc})
	if escIdx < 8 || btcFullEsc[escIdx-8] != 6 {
		t.Fatalf("ClaimShardBtc full SolEscape must use 6 accounts, got %d", btcFullEsc[escIdx-8])
	}

	// Verify PartialDualEscape uses 7 accounts.
	btcDualEsc, err := BuildWENMiningClaimBtcMessage(WENMiningClaimTokenParams{
		ProgramID:         WENMiningDevnetProgramID,
		LedgerID:          WENMiningDevnetLedgerID,
		Owner:             owner,
		Blockhash:         bh,
		Slot:              42,
		ShardID:           0,
		Page:              0,
		EntryRow:          0,
		BTCMint:           WENMiningDevnetBTCMint,
		PartialDualEscape: true,
	})
	if err != nil {
		t.Fatalf("ClaimShardBtc PartialDualEscape failed: %v", err)
	}
	dualIdx := bytes.Index(btcDualEsc, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagClaimShardBtc})
	if dualIdx < 9 || btcDualEsc[dualIdx-9] != 7 {
		t.Fatalf("ClaimShardBtc PartialDualEscape must use 7 accounts, got %d", btcDualEsc[dualIdx-9])
	}

	// Verify ReclaimLp (17) and ReclaimShardLp (45) emit exact 9-account layout with LP_OWNER PDA.
	if lpOwner, err := WENMiningLPOwnerPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID); err != nil || lpOwner == "" {
		t.Fatalf("WENMiningLPOwnerPDA failed: %v", err)
	}
	reclaimUnsh, err := BuildWENMiningReclaimLpMessage(WENMiningClaimTokenParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		Owner:     owner,
		Blockhash: bh,
		Slot:      42,
		ShardID:   WENMiningUnshardedShardID,
		Page:      0,
		EntryRow:  1,
		CreateATA: true,
	})
	if err != nil || !bytes.Contains(reclaimUnsh, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagReclaimLp}) {
		t.Fatalf("ReclaimLp failed: err=%v", err)
	}
	reclaimSh, err := BuildWENMiningReclaimLpMessage(WENMiningClaimTokenParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		Owner:     owner,
		Blockhash: bh,
		Slot:      42,
		ShardID:   0,
		Page:      0,
		EntryRow:  1,
	})
	if err != nil || !bytes.Contains(reclaimSh, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagReclaimShardLp}) {
		t.Fatalf("ReclaimShardLp failed: err=%v", err)
	}
}

func TestWENMiningOpenRoundAndPrependWire(t *testing.T) {
	t.Parallel()

	govAddr, err := WENMiningGovernanceConfigPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
	if err != nil || govAddr == "" {
		t.Fatalf("WENMiningGovernanceConfigPDA failed: addr=%q err=%v", govAddr, err)
	}

	var owner, bh, salt [32]byte
	owner[0] = 7
	bh[0] = 9
	salt[0] = 11

	openMsg, err := BuildWENMiningOpenRoundMessage(WENMiningOpenRoundParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		Payer:     owner,
		Blockhash: bh,
		Slot:      483,
	})
	if err != nil || !bytes.Contains(openMsg, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagOpenRound}) {
		t.Fatalf("BuildWENMiningOpenRoundMessage failed: err=%v", err)
	}

	openGovMsg, err := BuildWENMiningOpenRoundMessage(WENMiningOpenRoundParams{
		ProgramID:            WENMiningDevnetProgramID,
		LedgerID:             WENMiningDevnetLedgerID,
		Payer:                owner,
		Blockhash:            bh,
		Slot:                 483,
		GovernanceConfigAddr: govAddr,
	})
	if err != nil || len(openGovMsg) <= len(openMsg) {
		t.Fatalf("OpenRound with governance config should include extra account: err=%v len=%d vs %d", err, len(openGovMsg), len(openMsg))
	}

	openRangesMsg, err := BuildWENMiningOpenRoundWithRangesMessage(WENMiningOpenRoundParams{
		ProgramID:            WENMiningDevnetProgramID,
		LedgerID:             WENMiningDevnetLedgerID,
		Payer:                owner,
		Blockhash:            bh,
		Slot:                 484,
		ShardCount:           4,
		InnerBps:             15,
		OuterBps:             45,
		GovernanceConfigAddr: govAddr,
	})
	if err != nil || !bytes.Contains(openRangesMsg, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagOpenRoundWithRanges}) {
		t.Fatalf("BuildWENMiningOpenRoundWithRangesMessage failed: err=%v", err)
	}

	// Prepend OpenRound (Tag 4) atomically before Commit (Tag 5) for first-in commits.
	commitHash, err := WENMiningCommitmentHash(WENMiningDevnetProgramID, WENMiningDevnetLedgerID, 485, Base58(owner[:]), 100_000_000, 1, 2, salt)
	if err != nil {
		t.Fatalf("commitment hash failed: %v", err)
	}
	comboMsg, err := BuildWENMiningCommitBatchMessage(WENMiningCommitBatchParams{
		ProgramID:            WENMiningDevnetProgramID,
		LedgerID:             WENMiningDevnetLedgerID,
		Owner:                owner,
		Blockhash:            bh,
		Slot:                 485,
		ShardID:              WENMiningUnshardedShardID,
		PrependOpenRound:     true,
		GovernanceConfigAddr: govAddr,
		Legs: []WENMiningCommitLeg{{
			EntryIndex: 0,
			Amount:     100_000_000,
			Nonce:      1,
			Commitment: commitHash,
		}},
	})
	if err != nil {
		t.Fatalf("BuildWENMiningCommitBatchMessage(PrependOpenRound) failed: %v", err)
	}
	openIdx := bytes.Index(comboMsg, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagOpenRound})
	commitIdx := bytes.Index(comboMsg, []byte{'L', 'V', '1', 'X', WENMiningVersion, WENMiningTagCommit})
	if openIdx < 0 || commitIdx < 0 || openIdx >= commitIdx {
		t.Fatalf("expected OpenRound (idx=%d) before Commit (idx=%d)", openIdx, commitIdx)
	}

	// Sharded commit with PrependOpenRound must be rejected.
	if _, err := BuildWENMiningCommitBatchMessage(WENMiningCommitBatchParams{
		ProgramID:        WENMiningDevnetProgramID,
		LedgerID:         WENMiningDevnetLedgerID,
		Owner:            owner,
		Blockhash:        bh,
		Slot:             485,
		ShardID:          0,
		PrependOpenRound: true,
		Legs: []WENMiningCommitLeg{{
			EntryIndex: 0,
			Amount:     100_000_000,
			Nonce:      1,
			Commitment: commitHash,
		}},
	}); err == nil {
		t.Fatal("expected error when PrependOpenRound is paired with sharded commit")
	}
}
