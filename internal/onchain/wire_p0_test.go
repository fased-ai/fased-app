package onchain

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

type testIxSpec struct {
	progIdx byte
	accts   []byte
	data    []byte
}

func buildCustomLegacyTx(t *testing.T, numSigs byte, accounts [][32]byte, ixs []testIxSpec, extraSigs [][]byte) string {
	t.Helper()
	var bh [32]byte
	bh[0] = 0x55
	bh[31] = 0xaa

	msg := make([]byte, 0, 512)
	msg = append(msg, numSigs, 0, 0)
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

	pkt := make([]byte, 0, 1+int(numSigs)*64+len(msg))
	pkt = append(pkt, short(int(numSigs))...)
	for i := 0; i < int(numSigs); i++ {
		if i < len(extraSigs) && len(extraSigs[i]) == 64 {
			pkt = append(pkt, extraSigs[i]...)
		} else {
			pkt = append(pkt, make([]byte, 64)...)
		}
	}
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt)
}

func key32(t *testing.T, addr string) [32]byte {
	t.Helper()
	k, err := Key(addr)
	if err != nil {
		t.Fatalf("Key(%s): %v", addr, err)
	}
	var out [32]byte
	copy(out[:], k)
	return out
}

func TestSprint1BAuxInstructionDrainProtection(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var owner [32]byte
	copy(owner[:], pub)

	attPub, _, _ := ed25519.GenerateKey(nil)
	var attacker [32]byte
	copy(attacker[:], attPub)

	solMint := key32(t, SOL)
	tokProg := key32(t, Token)
	ataProg := key32(t, AssociatedToken)
	sysProg := key32(t, System)
	trigProg := key32(t, JupiterTriggerV1)
	meteoraProg := key32(t, MeteoraDLMMProgram)

	wsolRaw, err := deriveAssociatedTokenAccount(owner[:], solMint[:], tokProg[:], ataProg[:])
	if err != nil {
		t.Fatalf("deriveAssociatedTokenAccount: %v", err)
	}
	var wsolATA [32]byte
	copy(wsolATA[:], wsolRaw)

	// 1. Valid WSOL wrap (System::Transfer to owner's WSOL ATA) + Token::SyncNative +
	//    JupiterTriggerV1 + Token::CloseAccount (rent -> owner) MUST SUCCEED.
	sysTransferData := make([]byte, 12)
	binary.LittleEndian.PutUint32(sysTransferData[:4], 2)
	binary.LittleEndian.PutUint64(sysTransferData[4:12], 500_000_000)

	trigInitData := make([]byte, 33)
	copy(trigInitData[:8], DiscJupiterTriggerInitOrder[:])
	binary.LittleEndian.PutUint64(trigInitData[8:16], 1)
	binary.LittleEndian.PutUint64(trigInitData[16:24], 500_000_000)
	binary.LittleEndian.PutUint64(trigInitData[24:32], 100_000_000)

	validAccounts := [][32]byte{owner, wsolATA, sysProg, tokProg, trigProg}
	validTx := buildCustomLegacyTx(t, 1, validAccounts, []testIxSpec{
		{progIdx: 2, accts: []byte{0, 1}, data: sysTransferData},
		{progIdx: 3, accts: []byte{1}, data: []byte{17}},       // SyncNative
		{progIdx: 4, accts: []byte{0, 1}, data: trigInitData},  // JupiterTriggerV1 initialize_order
		{progIdx: 3, accts: []byte{1, 0, 0}, data: []byte{9}},  // CloseAccount -> owner
	}, nil)
	pkt, err := ExtractAndValidateJupiterTriggerPacket(validTx, owner)
	if err != nil {
		t.Fatalf("expected valid WSOL wrap + JupiterTriggerV1 tx to pass, got %v", err)
	}
	if pkt.RequiredSignatures != 1 || len(pkt.Message) == 0 {
		t.Fatalf("unexpected valid packet metadata: %+v", pkt)
	}

	// 2. Smuggled System::Transfer to attacker MUST BE REJECTED on both TriggerV1 and DeFi.
	drainAccounts := [][32]byte{owner, attacker, sysProg, tokProg, trigProg, meteoraProg}
	drainTrigTx := buildCustomLegacyTx(t, 1, drainAccounts, []testIxSpec{
		{progIdx: 2, accts: []byte{0, 1}, data: sysTransferData},
		{progIdx: 4, accts: []byte{0}, data: []byte{1, 2}},
	}, nil)
	if _, err := ExtractAndValidateJupiterTriggerPacket(drainTrigTx, owner); err == nil || !strings.Contains(err.Error(), "non-WSOL-ATA") {
		t.Fatalf("expected TriggerV1 System::Transfer drain rejection, got %v", err)
	}
	drainDeFiTx := buildCustomLegacyTx(t, 1, drainAccounts, []testIxSpec{
		{progIdx: 2, accts: []byte{0, 1}, data: sysTransferData},
		{progIdx: 5, accts: []byte{0}, data: []byte{1, 2}},
	}, nil)
	if _, err := ExtractAndValidateSolanaDeFiPacket(drainDeFiTx, owner, MeteoraDLMMProgram); err == nil || !strings.Contains(err.Error(), "non-WSOL-ATA") {
		t.Fatalf("expected DeFi System::Transfer drain rejection, got %v", err)
	}

	// 3. Smuggled System::CreateAccount > 0.1 SOL MUST BE REJECTED.
	bigCreate := make([]byte, 52)
	binary.LittleEndian.PutUint32(bigCreate[:4], 0)
	binary.LittleEndian.PutUint64(bigCreate[4:12], 200_000_000) // 0.2 SOL > 0.1 SOL cap
	bigCreateTx := buildCustomLegacyTx(t, 1, drainAccounts, []testIxSpec{
		{progIdx: 2, accts: []byte{0, 1}, data: bigCreate},
		{progIdx: 4, accts: []byte{0}, data: []byte{1}},
	}, nil)
	if _, err := ExtractAndValidateJupiterTriggerPacket(bigCreateTx, owner); err == nil || !strings.Contains(err.Error(), "0.1 SOL") {
		t.Fatalf("expected System::CreateAccount > 0.1 SOL rejection, got %v", err)
	}

	// 4. Smuggled System::CreateAccountWithSeed > 0.1 SOL MUST BE REJECTED.
	seed := []byte("drain")
	bigSeedCreate := make([]byte, 4+32+8+len(seed)+8+8+32)
	binary.LittleEndian.PutUint32(bigSeedCreate[:4], 3)
	copy(bigSeedCreate[4:36], owner[:])
	binary.LittleEndian.PutUint64(bigSeedCreate[36:44], uint64(len(seed)))
	copy(bigSeedCreate[44:44+len(seed)], seed)
	binary.LittleEndian.PutUint64(bigSeedCreate[44+len(seed):44+len(seed)+8], 250_000_000)
	bigSeedTx := buildCustomLegacyTx(t, 1, drainAccounts, []testIxSpec{
		{progIdx: 2, accts: []byte{0, 1}, data: bigSeedCreate},
		{progIdx: 5, accts: []byte{0}, data: []byte{1}},
	}, nil)
	if _, err := ExtractAndValidateSolanaDeFiPacket(bigSeedTx, owner, MeteoraDLMMProgram); err == nil || !strings.Contains(err.Error(), "0.1 SOL") {
		t.Fatalf("expected CreateAccountWithSeed > 0.1 SOL rejection, got %v", err)
	}

	// 5. System::Assign targeting wallet owner MUST BE REJECTED.
	assignData := make([]byte, 36)
	binary.LittleEndian.PutUint32(assignData[:4], 1)
	copy(assignData[4:36], attacker[:])
	assignTx := buildCustomLegacyTx(t, 1, drainAccounts, []testIxSpec{
		{progIdx: 2, accts: []byte{0}, data: assignData},
		{progIdx: 4, accts: []byte{0}, data: []byte{1}},
	}, nil)
	if _, err := ExtractAndValidateJupiterTriggerPacket(assignTx, owner); err == nil || !strings.Contains(err.Error(), "Assign") {
		t.Fatalf("expected System::Assign on owner rejection, got %v", err)
	}

	// 6. Token::Transfer(3), Approve(4), SetAuthority(6), TransferChecked(12) MUST BE REJECTED.
	for _, badOp := range []byte{3, 4, 6, 8, 12, 13, 15} {
		tokTx := buildCustomLegacyTx(t, 1, drainAccounts, []testIxSpec{
			{progIdx: 3, accts: []byte{0, 1, 0}, data: []byte{badOp, 1, 0, 0, 0, 0, 0, 0, 0}},
			{progIdx: 4, accts: []byte{0}, data: []byte{1}},
		}, nil)
		if _, err := ExtractAndValidateJupiterTriggerPacket(tokTx, owner); err == nil || !strings.Contains(err.Error(), "disallowed Token opcode") {
			t.Fatalf("expected Token opcode %d rejection, got %v", badOp, err)
		}
	}

	// 7. Token::CloseAccount sending rent to attacker instead of owner MUST BE REJECTED.
	badCloseTx := buildCustomLegacyTx(t, 1, drainAccounts, []testIxSpec{
		{progIdx: 3, accts: []byte{0, 1, 0}, data: []byte{9}},
		{progIdx: 5, accts: []byte{0}, data: []byte{1}},
	}, nil)
	if _, err := ExtractAndValidateSolanaDeFiPacket(badCloseTx, owner, MeteoraDLMMProgram); err == nil || !strings.Contains(err.Error(), "CloseAccount") {
		t.Fatalf("expected CloseAccount to attacker rejection, got %v", err)
	}
}
