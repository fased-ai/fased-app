package onchain

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"math"
	"testing"
)

func TestFcodVaultDecodePDAsAndMessages(t *testing.T) {
	t.Parallel()
	pub1, _, _ := ed25519.GenerateKey(rand.Reader)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	pub3, _, _ := ed25519.GenerateKey(rand.Reader)
	progID := Base58(pub1)
	fcodMint := Base58(pub2)
	var owner [32]byte
	copy(owner[:], pub3)

	pdas, err := DeriveFcodVaultPDAs(progID, fcodMint)
	if err != nil {
		t.Fatalf("DeriveFcodVaultPDAs: %v", err)
	}
	if pdas.VaultState == "" || pdas.XfcodMint == "" || pdas.FcodVault == "" {
		t.Fatalf("empty PDAs: %+v", pdas)
	}

	raw := make([]byte, FcodVaultSpace)
	copy(raw[:8], FcodVaultMagic)
	raw[8] = 1 // version
	raw[9] = 0 // paused
	binary.LittleEndian.PutUint16(raw[10:12], 25)
	raw[12] = pdas.VaultBump
	raw[13] = pdas.XfcodMintBump
	raw[14] = pdas.FcodVaultBump
	raw[15] = 9
	copy(raw[112:144], pub2)
	xmBytes, _ := Key(pdas.XfcodMint)
	fvBytes, _ := Key(pdas.FcodVault)
	copy(raw[144:176], xmBytes)
	copy(raw[176:208], fvBytes)
	binary.LittleEndian.PutUint64(raw[208:216], 1_050_000_000_000) // 1050 FCOD
	binary.LittleEndian.PutUint64(raw[216:224], 50_000_000_000)    // 50 FCOD streaming
	binary.LittleEndian.PutUint64(raw[224:232], uint64(1000))
	binary.LittleEndian.PutUint64(raw[232:240], uint64(1000+7*86400))
	binary.LittleEndian.PutUint64(raw[240:248], uint64(7*86400))
	binary.LittleEndian.PutUint64(raw[248:256], 200_000_000_000)
	binary.LittleEndian.PutUint64(raw[256:264], 2_500_000_000)
	binary.LittleEndian.PutUint64(raw[264:272], 4)

	vs, err := DecodeFcodVaultState(raw)
	if err != nil {
		t.Fatalf("DecodeFcodVaultState: %v", err)
	}
	if vs.ExitFeeBps != 25 || vs.Decimals != 9 || vs.EpochCount != 4 || vs.FcodMint != fcodMint {
		t.Fatalf("unexpected decoded vault: %+v", vs)
	}
	if _, err := DecodeFcodVaultState(raw[:100]); err == nil {
		t.Fatalf("expected invalid length error")
	}

	// Day 6 of 7 (1 day left): linear stream should release 6/7 of 50 FCOD, leaving ~7.14 FCOD over 1 day.
	// Remaining-stream APY MUST stay consistent (~(7.14/1042.86)*(365/1)*100 ≈ 250%), NOT inflate 7x!
	day6Ts := int64(1000 + 6*86400)
	proj := ProjectFcodVaultAt(vs, 1_000_000_000_000, day6Ts)
	if proj.ExchangeRate < 1.04 || proj.ExchangeRate > 1.045 {
		t.Fatalf("expected exchange rate ~1.0428, got %.6f", proj.ExchangeRate)
	}
	// Verify APY matches day-0 linear rate (~250%), NOT 7x inflated (~1750%)!
	projDay0 := ProjectFcodVaultAt(vs, 1_000_000_000_000, 1000)
	if math.Abs(proj.AnnualizedApyPct-projDay0.AnnualizedApyPct) > 15.0 {
		t.Fatalf("expected remaining-stream APY consistency across epoch (day0=%.2f%% vs day6=%.2f%%)", projDay0.AnnualizedApyPct, proj.AnnualizedApyPct)
	}

	// Zero effective assets guard (must NOT produce NaN/Inf/panic).
	zeroState := vs
	zeroState.TotalPooledFcod = 0
	zeroState.StreamRemainingFcod = 0
	projZero := ProjectFcodVaultAt(zeroState, 0, 1000)
	if projZero.ExchangeRate != 1.0 || projZero.AnnualizedApyPct != 0 {
		t.Fatalf("unexpected zero vault projection: %+v", projZero)
	}

	// Build Deposit and RedeemInstant messages cleanly.
	var bh [32]byte
	bh[0] = 7
	depMsg, err := BuildFcodDepositMessage(FcodStakeTxParams{
		ProgramID: progID,
		FcodMint:  fcodMint,
		Owner:     owner,
		Blockhash: bh,
		Amount:    5_000_000_000,
		MinOut:    4_500_000_000,
		CreateATA: true,
	})
	if err != nil || len(depMsg) == 0 {
		t.Fatalf("BuildFcodDepositMessage failed: err=%v len=%d", err, len(depMsg))
	}
	redMsg, err := BuildFcodRedeemInstantMessage(FcodStakeTxParams{
		ProgramID: progID,
		FcodMint:  fcodMint,
		Owner:     owner,
		Blockhash: bh,
		Amount:    2_000_000_000,
		MinOut:    1_900_000_000,
		CreateATA: true,
	})
	if err != nil || len(redMsg) == 0 {
		t.Fatalf("BuildFcodRedeemInstantMessage failed: err=%v len=%d", err, len(redMsg))
	}
}

func TestParseFcodBuybackMemo(t *testing.T) {
	t.Parallel()
	memo, ok := ParseFcodBuybackMemo(`[108] {"v":1,"ep":3,"p":"2026-W48","grossSol":12.5,"infraSol":1.5,"netSol":11.0,"bps":500,"buySol":0.55,"fcod":4200}`)
	if !ok || memo == nil {
		t.Fatalf("expected valid memo parse")
	}
	if memo.Epoch != 3 || memo.Period != "2026-W48" || memo.ShareBps != 500 || memo.BuybackSol == nil || *memo.BuybackSol != 0.55 {
		t.Fatalf("unexpected memo fields: %+v", memo)
	}
	if _, ok := ParseFcodBuybackMemo(`{"v":2,"ep":1}`); ok {
		t.Fatalf("expected invalid version to be rejected")
	}
	if _, ok := ParseFcodBuybackMemo(`not json`); ok {
		t.Fatalf("expected non-json memo to be rejected")
	}
}

func TestBuildWENMiningClaimSolBatchTwoDestsSessionAllowance(t *testing.T) {
	t.Parallel()
	ownerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	sessPub, _, _ := ed25519.GenerateKey(rand.Reader)
	var owner, sess, bh [32]byte
	copy(owner[:], ownerPub)
	copy(sess[:], sessPub)
	bh[0] = 11

	// 1 set bit in EntriesMask with 2 destinations (session PDA + owner for return_to_budget==false) MUST succeed!
	msg, err := BuildWENMiningClaimSolBatchMessage(WENMiningClaimSolParams{
		ProgramID:    WENMiningDevnetProgramID,
		LedgerID:     WENMiningDevnetLedgerID,
		FeePayer:     owner,
		Destinations: [][32]byte{sess, owner},
		Blockhash:    bh,
		Slot:         42,
		ShardID:      0,
		Page:         0,
		EntriesMask:  0x01,
	})
	if err != nil || len(msg) == 0 {
		t.Fatalf("expected 2 destinations for 1 set bit (return_to_budget=false) to succeed, got err=%v", err)
	}

	// 3 destinations for 1 set bit MUST still be rejected!
	if _, err := BuildWENMiningClaimSolBatchMessage(WENMiningClaimSolParams{
		ProgramID:    WENMiningDevnetProgramID,
		LedgerID:     WENMiningDevnetLedgerID,
		FeePayer:     owner,
		Destinations: [][32]byte{sess, owner, owner},
		Blockhash:    bh,
		Slot:         42,
		ShardID:      0,
		Page:         0,
		EntriesMask:  0x01,
	}); err == nil {
		t.Fatalf("expected > destCount*2 destinations to be rejected")
	}
}
