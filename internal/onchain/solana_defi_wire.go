package onchain

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// Pinned Solana DeFi protocol program IDs permitted inside fased-signer DeFi LP / Lending / LST reviews.
const (
	MeteoraDLMMProgram     = "LBUZKhRxPF3XUpBCjp4YzTKgLccjZhTSDM9YuVaPwxo"
	MeteoraDAMMProgram     = "cpamdpZCGKUy5JxQXB4dcpGPiikHawvSWAd6mEn1sGG"
	RaydiumCLMMProgram     = "CAMMCzo5YL8w4VFF8KVHrK22GGUsp5VTaW7grrKgrWqK"
	OrcaWhirlpoolProgram   = "whirLbMiicVdio4qvUfM5KAg6Ct8VwpYzGff3uctyCc"
	KaminoLendProgram      = "KLend2g3cP87fffoy8q1mQqGKjrxjC8boSyAYavgmjD"
	JitoStakePoolProgram   = "SPoo1Ku8WFXoNDMHPsrGSTSG1Y47rzgn41SLUNakuHy"
	MarinadeFinanceProgram = "MarBmsSgKXdrN1egZf5sqe1TMai9K1rChYNDJgjq7aD"
	SanctumRouterProgram   = "5ocnV1qiCgaQR8Jb8xWnVbApfaygJ8tNoZfgPwsgx9kx"
)

// IsAllowedSolanaDeFiProgram reports whether progID is one of Fased's pinned Solana DeFi protocols.
func IsAllowedSolanaDeFiProgram(progID string) bool {
	return DeFiProgramName(progID) != ""
}

// DeFiProgramName returns the human-readable protocol label for a pinned DeFi program ID, or "".
func DeFiProgramName(progID string) string {
	switch strings.TrimSpace(progID) {
	case MeteoraDLMMProgram:
		return "Meteora DLMM"
	case MeteoraDAMMProgram:
		return "Meteora DAMM"
	case RaydiumCLMMProgram:
		return "Raydium CLMM"
	case OrcaWhirlpoolProgram:
		return "Orca Whirlpool"
	case KaminoLendProgram:
		return "Kamino Lend"
	case JitoStakePoolProgram:
		return "Jito Stake Pool"
	case MarinadeFinanceProgram:
		return "Marinade Finance"
	case SanctumRouterProgram:
		return "Sanctum Router"
	default:
		return ""
	}
}

// ExtractAndValidateSolanaDeFiMessage decodes a base64-encoded unsigned Solana transaction
// targeting one of Fased's pinned DeFi protocols, verifies expectedOwner is account[0] (fee payer),
// inspects System/Token/Token2022 instructions against blind-signing drains, rejects any program
// outside {ComputeBudget, System, Token, Token2022, AssociatedToken, Memo, Jupiter, <pinned DeFi programs>},
// and requires expectedProgramID to be invoked when specified.
func ExtractAndValidateSolanaDeFiMessage(txBase64 string, expectedOwner [32]byte, expectedProgramID string) ([]byte, []string, error) {
	pkt, err := ExtractAndValidateSolanaDeFiPacket(txBase64, expectedOwner, expectedProgramID)
	if err != nil {
		return nil, nil, err
	}
	return pkt.Message, pkt.Programs, nil
}

// ExtractAndValidateSolanaDeFiPacket validates a Solana DeFi transaction and returns its
// message bytes, invoked programs, referenced v0 ALT keys, and required signature count.
func ExtractAndValidateSolanaDeFiPacket(txBase64 string, expectedOwner [32]byte, expectedProgramID string) (ValidatedSolanaPacket, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(txBase64))
	if err != nil {
		return ValidatedSolanaPacket{}, errors.New("invalid base64 Solana DeFi transaction")
	}
	if len(raw) < 1+64+3+1+32+32+1 || len(raw) > 1232 {
		return ValidatedSolanaPacket{}, errors.New("Solana DeFi transaction length out of bounds")
	}
	sigCount, n, err := decodeShort(raw)
	if err != nil || sigCount < 1 || sigCount > 3 {
		return ValidatedSolanaPacket{}, errors.New("unsupported Solana DeFi signature count")
	}
	msgStart := n + sigCount*64
	if msgStart >= len(raw) {
		return ValidatedSolanaPacket{}, errors.New("truncated Solana DeFi transaction envelope")
	}
	msg := raw[msgStart:]
	pos := 0
	isV0 := false
	if (msg[0] & 0x80) != 0 {
		if (msg[0] & 0x7f) != 0 {
			return ValidatedSolanaPacket{}, errors.New("unsupported versioned transaction version")
		}
		isV0 = true
		pos = 1
	}
	if pos+3 >= len(msg) {
		return ValidatedSolanaPacket{}, errors.New("truncated Solana DeFi message header")
	}
	numReq := int(msg[pos])
	pos += 3
	if numReq < 1 || numReq > sigCount {
		return ValidatedSolanaPacket{}, errors.New("Solana DeFi required signer mismatch")
	}
	acctCount, k, err := decodeShort(msg[pos:])
	if err != nil || acctCount < 2 || acctCount > 64 {
		return ValidatedSolanaPacket{}, errors.New("Solana DeFi account count out of bounds")
	}
	pos += k
	if pos+acctCount*32+32+1 > len(msg) {
		return ValidatedSolanaPacket{}, errors.New("truncated Solana DeFi accounts or blockhash")
	}
	accounts := make([][32]byte, acctCount)
	for i := 0; i < acctCount; i++ {
		copy(accounts[i][:], msg[pos:pos+32])
		pos += 32
	}
	if accounts[0] != expectedOwner {
		return ValidatedSolanaPacket{}, errors.New("Solana DeFi fee payer does not match wallet")
	}
	pos += 32 // skip recent blockhash

	ixCount, k, err := decodeShort(msg[pos:])
	if err != nil || ixCount < 1 || ixCount > 24 {
		return ValidatedSolanaPacket{}, errors.New("Solana DeFi instruction count out of bounds")
	}
	pos += k
	allowed := map[string]bool{
		Compute:                true,
		System:                 true,
		Token:                  true,
		Token2022:              true,
		AssociatedToken:        true,
		MemoProgram:            true,
		Jupiter:                true,
		MeteoraDLMMProgram:     true,
		MeteoraDAMMProgram:     true,
		RaydiumCLMMProgram:     true,
		OrcaWhirlpoolProgram:   true,
		KaminoLendProgram:      true,
		JitoStakePoolProgram:   true,
		MarinadeFinanceProgram: true,
		SanctumRouterProgram:   true,
	}
	wantProg := strings.TrimSpace(expectedProgramID)
	if wantProg != "" && !IsAllowedSolanaDeFiProgram(wantProg) {
		return ValidatedSolanaPacket{}, fmt.Errorf("expected DeFi program %s is not in Fased pinned allowlist", wantProg)
	}
	seenProg := map[string]bool{}
	programs := make([]string, 0, 8)
	hasExpectedProg := wantProg == ""
	hasAnyDeFiProg := false
	for i := 0; i < ixCount; i++ {
		if pos >= len(msg) {
			return ValidatedSolanaPacket{}, errors.New("truncated Solana DeFi instruction")
		}
		progIdx := int(msg[pos])
		pos++
		if progIdx < 0 || progIdx >= acctCount {
			return ValidatedSolanaPacket{}, errors.New("Solana DeFi program index outside static accounts")
		}
		progID := Base58(accounts[progIdx][:])
		if !allowed[progID] {
			return ValidatedSolanaPacket{}, errors.New("disallowed program in Solana DeFi transaction: " + progID)
		}
		if progID == wantProg {
			hasExpectedProg = true
		}
		if IsAllowedSolanaDeFiProgram(progID) {
			hasAnyDeFiProg = true
		}
		if !seenProg[progID] {
			seenProg[progID] = true
			programs = append(programs, progID)
		}
		acLen, m, err := decodeShort(msg[pos:])
		if err != nil || pos+m+acLen > len(msg) {
			return ValidatedSolanaPacket{}, errors.New("truncated Solana DeFi instruction accounts")
		}
		ixAccts := msg[pos+m : pos+m+acLen]
		pos += m + acLen
		dLen, m, err := decodeShort(msg[pos:])
		if err != nil || pos+m+dLen > len(msg) {
			return ValidatedSolanaPacket{}, errors.New("truncated Solana DeFi instruction data")
		}
		ixData := msg[pos+m : pos+m+dLen]
		pos += m + dLen
		if err := validateAuxSolanaInstruction(progID, ixAccts, ixData, accounts, expectedOwner); err != nil {
			return ValidatedSolanaPacket{}, err
		}
	}
	if !hasExpectedProg {
		return ValidatedSolanaPacket{}, fmt.Errorf("transaction does not invoke expected DeFi program %s", wantProg)
	}
	if !hasAnyDeFiProg {
		return ValidatedSolanaPacket{}, errors.New("transaction does not invoke any pinned Solana DeFi program")
	}
	var altKeys []string
	if isV0 && pos < len(msg) {
		altCount, m, err := decodeShort(msg[pos:])
		if err != nil || altCount > 4 {
			return ValidatedSolanaPacket{}, errors.New("invalid v0 address lookup table section")
		}
		pos += m
		for i := 0; i < altCount; i++ {
			if pos+32 >= len(msg) {
				return ValidatedSolanaPacket{}, errors.New("truncated v0 address lookup table key")
			}
			altKeys = append(altKeys, Base58(msg[pos:pos+32]))
			pos += 32
			wLen, m, err := decodeShort(msg[pos:])
			if err != nil || pos+m+wLen > len(msg) {
				return ValidatedSolanaPacket{}, errors.New("truncated v0 address lookup writable indices")
			}
			pos += m + wLen
			rLen, m, err := decodeShort(msg[pos:])
			if err != nil || pos+m+rLen > len(msg) {
				return ValidatedSolanaPacket{}, errors.New("truncated v0 address lookup readonly indices")
			}
			pos += m + rLen
		}
	}
	if pos != len(msg) {
		return ValidatedSolanaPacket{}, errors.New("unexpected trailing bytes in Solana DeFi message")
	}
	out := make([]byte, len(msg))
	copy(out, msg)
	return ValidatedSolanaPacket{
		Message:             out,
		Programs:            programs,
		AddressLookupTables: altKeys,
		RequiredSignatures:  numReq,
	}, nil
}

// BuildSolanaDeFiRehearsalMessage constructs a strictly non-draining legacy Solana message
// (ComputeBudget + SPL Memo v2) encoding a canonical DeFi action intent for Devnet / Fixture
// rehearsal verification through fased-signer. Never used on Mainnet-beta.
func BuildSolanaDeFiRehearsalMessage(
	feePayer, recentBlockhash [32]byte,
	programID, action, poolID, amountHuman string,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	var zero [32]byte
	if feePayer == zero || recentBlockhash == zero {
		return nil, errors.New("fee payer and recent blockhash must be non-zero")
	}
	prog := strings.TrimSpace(programID)
	if !IsAllowedSolanaDeFiProgram(prog) {
		return nil, fmt.Errorf("DeFi program %q is not in pinned allowlist", prog)
	}
	act := strings.TrimSpace(action)
	pool := strings.TrimSpace(poolID)
	if act == "" || pool == "" {
		return nil, errors.New("DeFi action and poolId are required")
	}
	limit, err := validateWithdrawalFeeBudget(cuLimit, cuPriceMicroLamports)
	if err != nil {
		return nil, err
	}
	computeKey, err := Key(Compute)
	if err != nil {
		return nil, err
	}
	memoKey, err := Key(MemoProgram)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(feePayer[:], computeKey) || bytes.Equal(feePayer[:], memoKey) {
		return nil, errors.New("fee payer cannot be a program account")
	}

	memoText := fmt.Sprintf("fased-defi-rehearsal-v1|prog=%s|act=%s|pool=%s|amt=%s", prog, act, pool, strings.TrimSpace(amountHuman))
	if len(memoText) > 256 {
		memoText = memoText[:256]
	}

	cuData := make([]byte, 5)
	cuData[0] = 2
	binary.LittleEndian.PutUint32(cuData[1:], limit)

	priceData := make([]byte, 9)
	priceData[0] = 3
	binary.LittleEndian.PutUint64(priceData[1:], cuPriceMicroLamports)

	msg := make([]byte, 0, 256+len(memoText))
	// Header: 1 signer (writable), 0 readonly signed, 2 readonly unsigned (Compute, MemoProgram)
	msg = append(msg, 1, 0, 2)
	msg = append(msg, short(3)...)
	msg = append(msg, feePayer[:]...)
	msg = append(msg, computeKey...)
	msg = append(msg, memoKey...)
	msg = append(msg, recentBlockhash[:]...)

	msg = append(msg, short(3)...)
	// Ix 0: ComputeBudget SetComputeUnitLimit (prog index 1)
	msg = append(msg, 1, 0)
	msg = append(msg, short(len(cuData))...)
	msg = append(msg, cuData...)
	// Ix 1: ComputeBudget SetComputeUnitPrice (prog index 1)
	msg = append(msg, 1, 0)
	msg = append(msg, short(len(priceData))...)
	msg = append(msg, priceData...)
	// Ix 2: MemoProgram signed by feePayer (prog index 2, 1 account: 0)
	msg = append(msg, 2, 1, 0)
	msg = append(msg, short(len(memoText))...)
	msg = append(msg, []byte(memoText)...)
	return msg, nil
}
