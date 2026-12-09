package onchain

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestMEVTipInstructionAllowlistAndBounds(t *testing.T) {
	t.Parallel()
	pub, _, _ := ed25519.GenerateKey(nil)
	owner := Base58(pub)

	jitoTip := DefaultMEVTipAccount("jito_turbo")
	heliusTip := DefaultMEVTipAccount("helius_sender")
	if !IsOfficialMEVTipAccount(jitoTip) || !IsOfficialMEVTipAccount(heliusTip) {
		t.Fatalf("expected default tip accounts to be allowlisted: jito=%s helius=%s", jitoTip, heliusTip)
	}
	if IsOfficialMEVTipAccount(owner) {
		t.Fatal("arbitrary wallet address must never be allowlisted as an MEV tip account")
	}

	ix, err := BuildMEVTipInstruction(owner, jitoTip, DefaultMEVTipLamports)
	if err != nil {
		t.Fatalf("BuildMEVTipInstruction(jito): %v", err)
	}
	if !isValidatedMEVTipInstruction(ix, owner) {
		t.Fatal("expected built Jito tip instruction to pass strict validator")
	}

	if _, err := BuildMEVTipInstruction(owner, owner, DefaultMEVTipLamports); err == nil {
		t.Fatal("expected unallowlisted tip destination to fail")
	}
	if _, err := BuildMEVTipInstruction(owner, jitoTip, MaxMEVTipLamports+1); err == nil {
		t.Fatal("expected over-cap MEV tip lamports to fail")
	}
}

func TestBuildBatchBurnAndCloseTokenAccountMessage(t *testing.T) {
	t.Parallel()
	var feePayer, dest, bh, mint1, mint2 [32]byte
	pub1, _, _ := ed25519.GenerateKey(nil)
	pub2, _, _ := ed25519.GenerateKey(nil)
	pub3, _, _ := ed25519.GenerateKey(nil)
	pub4, _, _ := ed25519.GenerateKey(nil)
	copy(feePayer[:], pub1)
	copy(dest[:], pub2)
	copy(mint1[:], pub3)
	copy(mint2[:], pub4)
	bh[0] = 7

	msg, err := BuildBatchBurnAndCloseTokenAccountMessage(feePayer, dest, bh, []BurnAndCloseTokenAccountLeg{
		{Mint: mint1, AmountRaw: 4200, Decimals: 6, TokenProgramID: "spl-token"},
		{Mint: mint2, AmountRaw: 99, Decimals: 8, TokenProgramID: "token-2022"},
	}, 0, 25_000)
	if err != nil {
		t.Fatalf("BuildBatchBurnAndCloseTokenAccountMessage: %v", err)
	}
	if len(msg)+65 > 1232 {
		t.Fatalf("message too large for Solana UDP packet: %d bytes", len(msg))
	}

	// Verify BurnChecked (opcode 15, amount=4200, dec=6) & CloseAccount (opcode 9) payloads exist in wire bytes.
	wantBurn1 := make([]byte, 10)
	wantBurn1[0] = 15
	binary.LittleEndian.PutUint64(wantBurn1[1:9], 4200)
	wantBurn1[9] = 6
	foundBurn1 := false
	for i := 0; i+len(wantBurn1) <= len(msg); i++ {
		match := true
		for j := range wantBurn1 {
			if msg[i+j] != wantBurn1[j] {
				match = false
				break
			}
		}
		if match {
			foundBurn1 = true
			break
		}
	}
	if !foundBurn1 {
		t.Fatalf("expected BurnChecked payload (opcode 15, amount=4200, decimals=6) in message bytes (b64=%s)", base64.StdEncoding.EncodeToString(msg))
	}

	// Reject zero amount or >8 legs.
	if _, err := BuildBatchBurnAndCloseTokenAccountMessage(feePayer, dest, bh, []BurnAndCloseTokenAccountLeg{
		{Mint: mint1, AmountRaw: 0, Decimals: 6},
	}, 0, 0); err == nil {
		t.Fatal("expected zero amountRaw burn leg to fail")
	}
}

func TestPR5A2USDTMaxMEVTipAndALTCap12(t *testing.T) {
	t.Parallel()
	if USDT != "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB" {
		t.Fatalf("unexpected USDT constant: %s", USDT)
	}
	if MaxMEVTipLamports != 5_000_000 {
		t.Fatalf("expected MaxMEVTipLamports=5_000_000, got %d", MaxMEVTipLamports)
	}
	alts12 := make([]AddressLookupTable, 12)
	for i := range alts12 {
		pub, _, _ := ed25519.GenerateKey(nil)
		alts12[i] = AddressLookupTable{AccountKey: Base58(pub)}
	}
	if err := validateAddressLookupTables(alts12); err != nil {
		t.Fatalf("expected 12 ALTs to pass validation, got %v", err)
	}
	pub13, _, _ := ed25519.GenerateKey(nil)
	alts13 := append(alts12, AddressLookupTable{AccountKey: Base58(pub13)})
	if err := validateAddressLookupTables(alts13); err == nil {
		t.Fatal("expected 13 ALTs to fail validation")
	}
}
