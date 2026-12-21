package onchain

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

func buildV0TestTx(t *testing.T, accounts [][32]byte, ixs []testIxSpec, alts []AddressLookupTableRef) string {
	t.Helper()
	var bh [32]byte
	bh[0] = 0x51
	bh[31] = 0x9e

	msg := []byte{0x80, 1, 0, byte(len(accounts) - 1)}
	msg = append(msg, short(len(accounts))...)
	for _, a := range accounts {
		msg = append(msg, a[:]...)
	}
	msg = append(msg, bh[:]...)
	msg = append(msg, short(len(ixs))...)
	for _, ix := range ixs {
		msg = append(msg, ix.progIdx)
		msg = append(msg, short(len(ix.accts))...)
		msg = append(msg, ix.accts...)
		msg = append(msg, short(len(ix.data))...)
		msg = append(msg, ix.data...)
	}
	msg = append(msg, short(len(alts))...)
	for _, alt := range alts {
		ak, err := Key(alt.AccountKey)
		if err != nil {
			t.Fatal(err)
		}
		msg = append(msg, ak...)
		msg = append(msg, short(len(alt.WritableIndexes))...)
		msg = append(msg, alt.WritableIndexes...)
		msg = append(msg, short(len(alt.ReadonlyIndexes))...)
		msg = append(msg, alt.ReadonlyIndexes...)
	}
	env := append([]byte{1}, make([]byte, 64)...)
	env = append(env, msg...)
	return base64.StdEncoding.EncodeToString(env)
}

func TestPRS1AJupiterTriggerAndRecurringStrictWireParser(t *testing.T) {
	t.Parallel()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var owner [32]byte
	copy(owner[:], pub)

	solMint := key32(t, SOL)
	usdcMint := key32(t, USDC)
	usdtMint := key32(t, USDT)
	sysProg := key32(t, System)
	tokProg := key32(t, Token)
	ataProg := key32(t, AssociatedToken)
	trigProg := key32(t, JupiterTriggerV1)
	recProg := key32(t, JupiterRecurringV1)
	altPub, _, _ := ed25519.GenerateKey(nil)
	altKey := Base58(altPub)

	wsolRaw, err := deriveAssociatedTokenAccount(owner[:], solMint[:], tokProg[:], ataProg[:])
	if err != nil {
		t.Fatal(err)
	}
	var wsolATA [32]byte
	copy(wsolATA[:], wsolRaw)

	// 1. Trigger V1 valid initialize_order passes strict validation & captures v0 ALT refs.
	initData := make([]byte, 33)
	copy(initData[:8], DiscJupiterTriggerInitOrder[:])
	binary.LittleEndian.PutUint64(initData[8:16], 11)
	binary.LittleEndian.PutUint64(initData[16:24], 500_000_000) // making = 0.5 SOL
	binary.LittleEndian.PutUint64(initData[24:32], 80_000_000)  // taking = 80 USDC

	trigV0 := buildV0TestTx(t,
		[][32]byte{owner, solMint, usdcMint, trigProg},
		[]testIxSpec{{progIdx: 3, accts: []byte{0, 1, 2}, data: initData}},
		[]AddressLookupTableRef{{AccountKey: altKey, WritableIndexes: []uint8{1, 3}, ReadonlyIndexes: []uint8{4}}},
	)
	pkt, err := ExtractAndValidateJupiterTriggerPacketStrict(trigV0, JupiterAuxSpec{
		ExpectedOwner: owner,
		InputMint:     SOL,
		OutputMint:    USDC,
		MaxInputRaw:   500_000_000,
		MinOutputRaw:  80_000_000,
		EnforceCaps:   true,
	})
	if err != nil {
		t.Fatalf("expected valid strict Trigger V1 v0 tx to pass, got %v", err)
	}
	if len(pkt.AddressLookupTableRefs) != 1 || pkt.AddressLookupTableRefs[0].AccountKey != altKey || len(pkt.AddressLookupTableRefs[0].WritableIndexes) != 2 {
		t.Fatalf("expected v0 ALT refs captured accurately, got %+v", pkt.AddressLookupTableRefs)
	}

	// 2. Exceeding MaxInputRaw or falling below MinOutputRaw MUST fail closed.
	if _, err := ExtractAndValidateJupiterTriggerPacketStrict(trigV0, JupiterAuxSpec{
		ExpectedOwner: owner, InputMint: SOL, OutputMint: USDC, MaxInputRaw: 400_000_000, EnforceCaps: true,
	}); err == nil || !strings.Contains(err.Error(), "exceeds reviewed cap") {
		t.Fatalf("expected making_amount cap rejection, got %v", err)
	}
	if _, err := ExtractAndValidateJupiterTriggerPacketStrict(trigV0, JupiterAuxSpec{
		ExpectedOwner: owner, InputMint: SOL, OutputMint: USDC, MaxInputRaw: 500_000_000, MinOutputRaw: 90_000_000, EnforceCaps: true,
	}); err == nil || !strings.Contains(err.Error(), "below reviewed floor") {
		t.Fatalf("expected taking_amount floor rejection, got %v", err)
	}

	// 3. Wrong/missing mint in static accounts or unknown discriminator (e.g. flash_fill_order) MUST fail closed.
	if _, err := ExtractAndValidateJupiterTriggerPacketStrict(trigV0, JupiterAuxSpec{
		ExpectedOwner: owner, InputMint: USDT, OutputMint: USDC, MaxInputRaw: 500_000_000, EnforceCaps: true,
	}); err == nil || !strings.Contains(err.Error(), "missing reviewed inputMint") {
		t.Fatalf("expected missing inputMint rejection, got %v", err)
	}
	badDiscData := append([]byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04}, make([]byte, 25)...)
	badDiscTx := buildCustomLegacyTx(t, 1, [][32]byte{owner, solMint, usdcMint, trigProg}, []testIxSpec{
		{progIdx: 3, accts: []byte{0, 1, 2}, data: badDiscData},
	}, nil)
	if _, err := ExtractAndValidateJupiterTriggerPacketStrict(badDiscTx, JupiterAuxSpec{
		ExpectedOwner: owner, InputMint: SOL, OutputMint: USDC, MaxInputRaw: 500_000_000, EnforceCaps: true,
	}); err == nil || !strings.Contains(err.Error(), "disallowed Jupiter Trigger V1 instruction discriminator") {
		t.Fatalf("expected unknown discriminator rejection, got %v", err)
	}

	// 4. Cancel op rejects initialize_order and accepts cancel_order; USDC input rejects smuggled WSOL System::Transfer!
	if _, err := ExtractAndValidateJupiterTriggerPacketStrict(trigV0, JupiterAuxSpec{
		ExpectedOwner: owner, IsCancel: true, EnforceCaps: true,
	}); err == nil || !strings.Contains(err.Error(), "not permitted for cancel") {
		t.Fatalf("expected initialize_order rejected on cancel spec, got %v", err)
	}
	cancelTx := buildCustomLegacyTx(t, 1, [][32]byte{owner, trigProg}, []testIxSpec{
		{progIdx: 1, accts: []byte{0}, data: append([]byte{}, DiscJupiterTriggerCancelOrder[:]...)},
	}, nil)
	if _, err := ExtractAndValidateJupiterTriggerPacketStrict(cancelTx, JupiterAuxSpec{
		ExpectedOwner: owner, IsCancel: true, EnforceCaps: true,
	}); err != nil {
		t.Fatalf("expected valid cancel_order to pass, got %v", err)
	}
	wrapData := make([]byte, 12)
	binary.LittleEndian.PutUint32(wrapData[:4], 2)
	binary.LittleEndian.PutUint64(wrapData[4:12], 1_000_000_000)
	usdcWrapTx := buildCustomLegacyTx(t, 1, [][32]byte{owner, wsolATA, sysProg, usdcMint, usdtMint, trigProg}, []testIxSpec{
		{progIdx: 2, accts: []byte{0, 1}, data: wrapData},
		{progIdx: 5, accts: []byte{0, 3, 4}, data: initData},
	}, nil)
	if _, err := ExtractAndValidateJupiterTriggerPacketStrict(usdcWrapTx, JupiterAuxSpec{
		ExpectedOwner: owner, InputMint: USDC, OutputMint: USDT, MaxInputRaw: 500_000_000, EnforceCaps: true,
	}); err == nil || !strings.Contains(err.Error(), "WSOL wrap is not permitted") {
		t.Fatalf("expected WSOL wrap blocked for non-SOL Trigger order, got %v", err)
	}

	// 5. Truncated v0 message missing ALT count byte MUST fail closed.
	rawV0, _ := base64.StdEncoding.DecodeString(buildV0TestTx(t, [][32]byte{owner, solMint, usdcMint, trigProg}, []testIxSpec{
		{progIdx: 3, accts: []byte{0, 1, 2}, data: initData},
	}, nil))
	truncV0 := base64.StdEncoding.EncodeToString(rawV0[:len(rawV0)-1])
	if _, err := ExtractAndValidateJupiterTriggerPacket(truncV0, owner); err == nil || !strings.Contains(err.Error(), "truncated v0 address lookup") {
		t.Fatalf("expected truncated v0 ALT section rejected, got %v", err)
	}

	// 6. Recurring V1 strict validation: open_dca_v2 cap, per-cycle bound, and close_dca.
	dcaData := make([]byte, 40)
	copy(dcaData[:8], DiscJupiterRecurringOpenDCAV2[:])
	binary.LittleEndian.PutUint64(dcaData[8:16], 1)
	binary.LittleEndian.PutUint64(dcaData[16:24], 200_000_000)
	binary.LittleEndian.PutUint64(dcaData[24:32], 50_000_000)
	binary.LittleEndian.PutUint64(dcaData[32:40], 3600)
	dcaTx := buildCustomLegacyTx(t, 1, [][32]byte{owner, usdcMint, solMint, recProg}, []testIxSpec{
		{progIdx: 3, accts: []byte{0, 1, 2}, data: dcaData},
	}, nil)
	if _, err := ExtractAndValidateJupiterRecurringPacketStrict(dcaTx, JupiterAuxSpec{
		ExpectedOwner: owner, InputMint: USDC, OutputMint: SOL, MaxInputRaw: 200_000_000, EnforceCaps: true,
	}); err != nil {
		t.Fatalf("expected valid open_dca_v2 to pass, got %v", err)
	}
	if _, err := ExtractAndValidateJupiterRecurringPacketStrict(dcaTx, JupiterAuxSpec{
		ExpectedOwner: owner, InputMint: USDC, OutputMint: SOL, MaxInputRaw: 100_000_000, EnforceCaps: true,
	}); err == nil || !strings.Contains(err.Error(), "exceeds reviewed cap") {
		t.Fatalf("expected Recurring in_amount cap rejection, got %v", err)
	}
	closeDCATx := buildCustomLegacyTx(t, 1, [][32]byte{owner, recProg}, []testIxSpec{
		{progIdx: 1, accts: []byte{0}, data: append([]byte{}, DiscJupiterRecurringCloseDCA[:]...)},
	}, nil)
	if _, err := ExtractAndValidateJupiterRecurringPacketStrict(closeDCATx, JupiterAuxSpec{
		ExpectedOwner: owner, IsCancel: true, EnforceCaps: true,
	}); err != nil {
		t.Fatalf("expected valid close_dca to pass, got %v", err)
	}
}
