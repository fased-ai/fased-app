package onchain

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestSPLTransferMessageToken2022AndValidation(t *testing.T) {
	t.Parallel()
	var payer, dest, mint, bh [32]byte
	payer[0] = 1
	dest[0] = 2
	mint[0] = 3
	bh[0] = 4

	for _, tc := range []struct {
		name          string
		prog          string
		createDestATA bool
	}{
		{"spl-create-ata", Token, true},
		{"spl-no-ata", "spl-token", false},
		{"token2022-create-ata", Token2022, true},
		{"token2022-label-no-ata", "token-2022", false},
	} {
		msg, err := BuildSPLTransferMessageForProgram(payer, dest, mint, bh, tc.prog, 500_000, 6, tc.createDestATA, 100_000, 5_000)
		if err != nil {
			t.Fatalf("%s build failed: %v", tc.name, err)
		}
		parsed, err := ValidateWithdrawalMessage(msg, payer)
		if err != nil {
			t.Fatalf("%s validate failed: %v", tc.name, err)
		}
		if parsed.Kind != "spl" || parsed.Amount != 500_000 || parsed.Decimals != 6 {
			t.Fatalf("%s unexpected parsed withdrawal: %+v", tc.name, parsed)
		}
		if tc.prog == Token2022 || tc.prog == "token-2022" {
			t22Key, _ := Key(Token2022)
			if !bytes.Contains(msg, t22Key) {
				t.Fatalf("%s expected Token2022 program pubkey in message bytes", tc.name)
			}
		}
	}
	if _, err := BuildSPLTransferMessageForProgram(payer, dest, mint, bh, "invalid-program", 100, 6, false, 50_000, 0); err == nil {
		t.Fatal("expected unsupported token program to fail")
	}
}

func TestBatchSolanaTransferAndBatchCloseTokenAccount(t *testing.T) {
	t.Parallel()
	var payer, destVault, bh [32]byte
	payer[0] = 10
	destVault[0] = 11
	bh[0] = 12

	legs := make([]NativeTransferLeg, 16)
	for i := range legs {
		var d [32]byte
		d[0] = byte(20 + i)
		legs[i] = NativeTransferLeg{Destination: d, Lamports: uint64(100_000 + i)}
	}
	batchMsg, err := BuildBatchSolanaTransferMessage(payer, bh, legs, 0, 2_000)
	if err != nil {
		t.Fatalf("BuildBatchSolanaTransferMessage(16 legs) failed: %v", err)
	}
	if len(batchMsg)+65 > 1232 {
		t.Fatalf("16-leg batch transfer exceeds Solana packet limit: %d", len(batchMsg)+65)
	}
	if _, err := BuildBatchSolanaTransferMessage(payer, bh, append(legs, legs[0]), 0, 0); err == nil {
		t.Fatal("expected >16 legs to fail")
	}

	closeLegs := make([]CloseTokenAccountLeg, 8)
	for i := range closeLegs {
		var m [32]byte
		m[0] = byte(50 + i)
		prog := Token
		if i%2 == 1 {
			prog = Token2022
		}
		closeLegs[i] = CloseTokenAccountLeg{Mint: m, TokenProgramID: prog}
	}
	closeMsg, err := BuildBatchCloseTokenAccountMessage(payer, destVault, bh, closeLegs, 0, 2_000)
	if err != nil {
		t.Fatalf("BuildBatchCloseTokenAccountMessage(8 mixed legs) failed: %v", err)
	}
	if len(closeMsg)+65 > 1232 {
		t.Fatalf("8-leg batch close exceeds Solana packet limit: %d", len(closeMsg)+65)
	}
	t22Key, _ := Key(Token2022)
	splKey, _ := Key(Token)
	if !bytes.Contains(closeMsg, t22Key) || !bytes.Contains(closeMsg, splKey) {
		t.Fatal("expected mixed batch close message to reference both SPL Token and Token2022 programs")
	}
}

func TestExtractAndValidateJupiterTriggerMessage(t *testing.T) {
	t.Parallel()
	var owner, bh [32]byte
	owner[0] = 42
	bh[0] = 99
	trigKey, _ := Key(JupiterTriggerV1)
	compKey, _ := Key(Compute)

	buildTx := func(payer [32]byte, progKey []byte) string {
		var msg []byte
		msg = append(msg, 1, 0, 2)
		msg = append(msg, short(3)...)
		msg = append(msg, payer[:]...)
		msg = append(msg, compKey...)
		msg = append(msg, progKey...)
		msg = append(msg, bh[:]...)
		msg = append(msg, short(2)...)
		cu := make([]byte, 5)
		cu[0] = 2
		binary.LittleEndian.PutUint32(cu[1:], 100_000)
		msg = append(msg, 1, 0, byte(len(cu)))
		msg = append(msg, cu...)
		trigData := make([]byte, 33)
		copy(trigData[:8], DiscJupiterTriggerInitOrder[:])
		binary.LittleEndian.PutUint64(trigData[8:16], 42)
		binary.LittleEndian.PutUint64(trigData[16:24], 100_000)
		binary.LittleEndian.PutUint64(trigData[24:32], 50_000)
		msg = append(msg, 2, 1, 0, byte(len(trigData)))
		msg = append(msg, trigData...)
		env := append([]byte{1}, make([]byte, 64)...)
		env = append(env, msg...)
		return base64.StdEncoding.EncodeToString(env)
	}

	validTx := buildTx(owner, trigKey)
	msg, progs, err := ExtractAndValidateJupiterTriggerMessage(validTx, owner)
	if err != nil {
		t.Fatalf("expected valid Jupiter Trigger tx to pass, got %v", err)
	}
	if len(msg) == 0 || len(progs) != 2 {
		t.Fatalf("unexpected extracted msg/progs: len=%d progs=%v", len(msg), progs)
	}

	var wrongOwner [32]byte
	wrongOwner[0] = 77
	if _, _, err := ExtractAndValidateJupiterTriggerMessage(validTx, wrongOwner); err == nil {
		t.Fatal("expected fee payer mismatch to fail")
	}
	evilProg := make([]byte, 32)
	evilProg[0] = 88
	if _, _, err := ExtractAndValidateJupiterTriggerMessage(buildTx(owner, evilProg), owner); err == nil {
		t.Fatal("expected disallowed program to fail")
	}
}
