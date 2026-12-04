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
	binary.LittleEndian.PutUint64(raw[272:280], 1_000_000_000_000) // total_shares = 1000 xFCOD
	var pendingHash [32]byte
	pendingHash[0] = 0xAB
	pendingHash[31] = 0xCD
	copy(raw[280:312], pendingHash[:])
	binary.LittleEndian.PutUint64(raw[312:320], uint64(1000+FcodTimelockSecs))

	vs, err := DecodeFcodVaultState(raw)
	if err != nil {
		t.Fatalf("DecodeFcodVaultState: %v", err)
	}
	if vs.ExitFeeBps != 25 || vs.Decimals != 9 || vs.EpochCount != 4 || vs.FcodMint != fcodMint {
		t.Fatalf("unexpected decoded vault: %+v", vs)
	}
	if vs.TotalShares != 1_000_000_000_000 || vs.PendingActionHash != pendingHash || vs.PendingActionEta != 1000+FcodTimelockSecs {
		t.Fatalf("unexpected wave 3 tail fields: totalShares=%d eta=%d hash=%x", vs.TotalShares, vs.PendingActionEta, vs.PendingActionHash)
	}
	if _, err := DecodeFcodVaultState(raw[:100]); err == nil {
		t.Fatalf("expected invalid length error")
	}

	// Day 6 of 7 (1 day left): linear stream should release 6/7 of 50 FCOD, leaving ~7.14 FCOD over 1 day.
	// Remaining-stream APY MUST stay consistent (~(7.14/1042.86)*(365/1)*100 ≈ 250%), NOT inflate 7x!
	// Also test external-burn immunity: even if xfcodSupply drops below TotalShares, vault uses vs.TotalShares.
	day6Ts := int64(1000 + 6*86400)
	proj := ProjectFcodVaultAt(vs, 900_000_000_000, day6Ts)
	if proj.TotalShares != 1_000_000_000_000 {
		t.Fatalf("expected external-burn immunity using TotalShares=1e12, got %d", proj.TotalShares)
	}
	if proj.ExchangeRate < 1.04 || proj.ExchangeRate > 1.045 {
		t.Fatalf("expected exchange rate ~1.0428, got %.6f", proj.ExchangeRate)
	}
	// Legacy pre-upgrade fallback: if on-chain TotalShares == 0 while TotalPooledFcod > 0, fall back to xfcodSupply.
	legacyState := vs
	legacyState.TotalShares = 0
	projLegacy := ProjectFcodVaultAt(legacyState, 1_000_000_000_000, day6Ts)
	if projLegacy.TotalShares != 1_000_000_000_000 || projLegacy.ExchangeRateE9 != proj.ExchangeRateE9 {
		t.Fatalf("expected legacy TotalShares fallback to match active projection: %+v vs %+v", projLegacy, proj)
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
	zeroState.TotalShares = 0
	projZero := ProjectFcodVaultAt(zeroState, 0, 1000)
	if projZero.ExchangeRate != 1.0 || projZero.AnnualizedApyPct != 0 || projZero.TotalShares != 0 {
		t.Fatalf("unexpected zero vault projection: %+v", projZero)
	}

	// ERC-4626 virtual offsets & quote helpers (empty vault 1:1, partial 1-atom dust-free redeem, full last-share zero-fee redeem).
	if got := QuoteFcodDepositShares(5_000_000_000, 0, 0); got != 5_000_000_000 {
		t.Fatalf("expected 1:1 deposit on empty vault, got %d", got)
	}
	// Donation inflation resistance: 1 share + 1000 virtual vs 1e9+1000 virtual assets.
	if got := QuoteFcodDepositShares(1_000_000, 1_000_000_000, 1); got == 0 {
		t.Fatalf("expected non-zero deposit shares under ERC-4626 virtual offset")
	}
	// Partial 1-atom redeem (vault dust rule removed in Wave 3).
	gPart, fPart, nPart := QuoteFcodRedeemInstant(1, 2_000_000_000, 1_000_000_000, 25)
	if gPart != 1 || fPart != 1 || nPart != 0 {
		t.Fatalf("expected 1-atom partial redeem gross=1 fee=1 net=0, got gross=%d fee=%d net=%d", gPart, fPart, nPart)
	}
	// Full last-share redeem bypasses exit fee cleanly.
	gFull, fFull, nFull := QuoteFcodRedeemInstant(1_000_000_000, 1_500_000_000, 1_000_000_000, 25)
	if gFull != 1_500_000_000 || fFull != 0 || nFull != 1_500_000_000 {
		t.Fatalf("expected full last-share redeem zero-fee (1.5e9/0/1.5e9), got %d/%d/%d", gFull, fFull, nFull)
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

	// OpenRoundWithRanges MUST validate inner/outer bounds against WEN bounds [4..50] / [8..200] & outer >= 2*inner.
	if _, err := BuildWENMiningOpenRoundWithRangesMessage(WENMiningOpenRoundParams{
		ProgramID:  WENMiningDevnetProgramID,
		LedgerID:   WENMiningDevnetLedgerID,
		Payer:      owner,
		Blockhash:  bh,
		Slot:       50,
		ShardCount: 1,
		InnerBps:   3,
		OuterBps:   20,
	}); err == nil {
		t.Fatalf("expected OpenRoundWithRanges to reject innerBps < 4")
	}
	if _, err := BuildWENMiningOpenRoundWithRangesMessage(WENMiningOpenRoundParams{
		ProgramID:  WENMiningDevnetProgramID,
		LedgerID:   WENMiningDevnetLedgerID,
		Payer:      owner,
		Blockhash:  bh,
		Slot:       50,
		ShardCount: 1,
		InnerBps:   12,
		OuterBps:   20,
	}); err == nil {
		t.Fatalf("expected OpenRoundWithRanges to reject outerBps < 2*innerBps")
	}
}
