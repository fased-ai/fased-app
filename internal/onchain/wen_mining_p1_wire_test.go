package onchain

import (
	"crypto/ed25519"
	"encoding/binary"
	"testing"
)

func TestWENMiningWireP1SubmitPriceWindowOpenShardedReclaimAndV0ALT(t *testing.T) {
	t.Parallel()

	var feePayer, bh, progPK, ledgerPK [32]byte
	feePayer[0] = 11
	bh[0] = 22
	rawProg, _ := Key(WENMiningDevnetProgramID)
	rawLed, _ := Key(WENMiningDevnetLedgerID)
	copy(progPK[:], rawProg)
	copy(ledgerPK[:], rawLed)

	// 1. OpenShardedRound (Tag 39): 15-byte ix data = LV1X + 1 + 39 + slot(8) + shardCount(1).
	openMsg, err := BuildWENMiningOpenShardedRoundMessage(WENMiningOpenRoundParams{
		ProgramID:  WENMiningDevnetProgramID,
		LedgerID:   WENMiningDevnetLedgerID,
		Payer:      feePayer,
		Blockhash:  bh,
		Slot:       500,
		ShardCount: 8,
		ComputeCU:  200_000,
	})
	if err != nil {
		t.Fatalf("BuildWENMiningOpenShardedRoundMessage: %v", err)
	}
	if len(openMsg) == 0 || openMsg[0]&0x80 != 0 {
		t.Fatalf("expected legacy OpenShardedRound message, got len=%d first=0x%02x", len(openMsg), openMsg[0])
	}

	// 2. SubmitPriceWindow (Tag 8): adjacent [Ed25519Verify(144B), SubmitPriceWindow(109B)] pairs.
	var privs [3]ed25519.PrivateKey
	var pubs [3][32]byte
	for i := 0; i < 3; i++ {
		pub, priv, _ := ed25519.GenerateKey(nil)
		privs[i] = priv
		copy(pubs[i][:], pub)
	}
	v0, err := VerifyWENMiningWindowReport(progPK, ledgerPK, pubs, makeTestSignedOraclePayload(t, privs[0], progPK, ledgerPK, 500, 0, 0, 9_500_000))
	if err != nil {
		t.Fatal(err)
	}
	v1, err := VerifyWENMiningWindowReport(progPK, ledgerPK, pubs, makeTestSignedOraclePayload(t, privs[1], progPK, ledgerPK, 500, 0, 1, 9_500_100))
	if err != nil {
		t.Fatal(err)
	}
	submitMsg, err := BuildWENMiningSubmitPriceWindowMessage(WENMiningSubmitPriceWindowParams{
		ProgramID: WENMiningDevnetProgramID,
		LedgerID:  WENMiningDevnetLedgerID,
		FeePayer:  feePayer,
		Blockhash: bh,
		Reports:   []WENMiningVerifiedOracleReport{v0, v1},
		ComputeCU: 250_000,
	})
	if err != nil {
		t.Fatalf("BuildWENMiningSubmitPriceWindowMessage: %v", err)
	}
	if len(submitMsg) == 0 || len(submitMsg)+65 > 1232 {
		t.Fatalf("unexpected SubmitPriceWindow msg len=%d", len(submitMsg))
	}

	// 3. Reclaim Rent messages (Tags 19, 20, 46, 47).
	if m, err := BuildWENMiningClosePageBatchMessage(WENMiningReclaimRentParams{
		ProgramID: WENMiningDevnetProgramID, LedgerID: WENMiningDevnetLedgerID, FeePayer: feePayer, Blockhash: bh, Slot: 500, Pages: []uint32{0, 1, 2, 3},
	}); err != nil || len(m) == 0 {
		t.Fatalf("BuildWENMiningClosePageBatchMessage: %v", err)
	}
	if m, err := BuildWENMiningCloseShardPageBatchMessage(WENMiningReclaimRentParams{
		ProgramID: WENMiningDevnetProgramID, LedgerID: WENMiningDevnetLedgerID, FeePayer: feePayer, Blockhash: bh, Slot: 500, ShardID: 2, Pages: []uint32{0, 1},
	}); err != nil || len(m) == 0 {
		t.Fatalf("BuildWENMiningCloseShardPageBatchMessage: %v", err)
	}
	if m, err := BuildWENMiningCloseRoundMessage(WENMiningReclaimRentParams{
		ProgramID: WENMiningDevnetProgramID, LedgerID: WENMiningDevnetLedgerID, FeePayer: feePayer, Blockhash: bh, Slot: 500,
	}); err != nil || len(m) == 0 {
		t.Fatalf("BuildWENMiningCloseRoundMessage: %v", err)
	}

	// 4. v0 + ALT compression unlocks 16-shard MergeShardsBatch & 16-shard CloseShard well under 1232B.
	rkAddr, _ := WENMiningRoundPDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID, 500)
	rtAddr, _ := WENMiningRuntimePDA(WENMiningDevnetProgramID, WENMiningDevnetLedgerID)
	altAddrs := []string{rtAddr, rkAddr}
	shards := make([]uint8, 16)
	for i := 0; i < 16; i++ {
		shards[i] = uint8(i)
		shAddr, _ := WENMiningShardPDA(WENMiningDevnetProgramID, rkAddr, uint8(i))
		altAddrs = append(altAddrs, shAddr)
	}
	var altKey [32]byte
	altKey[0] = 77
	alts := []AddressLookupTable{{AccountKey: Base58(altKey[:]), Addresses: altAddrs}}

	v0Merge, err := BuildWENMiningMergeShardsBatchMessage(WENMiningFallbackSettleParams{
		ProgramID: WENMiningDevnetProgramID, LedgerID: WENMiningDevnetLedgerID, FeePayer: feePayer, Blockhash: bh, Slot: 500, ShardIDs: shards, AddressLookupTables: alts,
	})
	if err != nil {
		t.Fatalf("v0 MergeShardsBatch 16 shards failed: %v", err)
	}
	if v0Merge[0] != 0x80 || len(v0Merge)+65 > 1232 {
		t.Fatalf("expected 0x80 v0 message <= 1167B, got prefix=0x%02x len=%d", v0Merge[0], len(v0Merge))
	}
	v0CloseShards, err := BuildWENMiningCloseShardBatchMessage(WENMiningReclaimRentParams{
		ProgramID: WENMiningDevnetProgramID, LedgerID: WENMiningDevnetLedgerID, FeePayer: feePayer, Blockhash: bh, Slot: 500, ShardIDs: shards, AddressLookupTables: alts,
	})
	if err != nil || v0CloseShards[0] != 0x80 {
		t.Fatalf("expected 0x80 CloseShard 16 shards, got err=%v", err)
	}
	_ = binary.LittleEndian
}
