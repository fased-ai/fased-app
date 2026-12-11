package onchain

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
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

// Canonical SPL StakePool & Anchor 8-byte instruction discriminators (sha256("global:<name>")[:8]).
var (
	// Marinade Finance
	discMarinadeDeposit       = [8]byte{0xf2, 0x23, 0xc6, 0x89, 0x52, 0xe1, 0xf2, 0xb6}
	discMarinadeLiquidUnstake = [8]byte{0x1e, 0x1e, 0x77, 0xf0, 0xbf, 0xe3, 0x0c, 0x10}
	discMarinadeOrderUnstake  = [8]byte{0x61, 0xa7, 0x90, 0x6b, 0x75, 0xbe, 0x80, 0x24}
	discMarinadeClaim         = [8]byte{0x3e, 0xc6, 0xd6, 0xc1, 0xd5, 0x9f, 0x6c, 0xd2}

	// Kamino Lend
	discKaminoInitUserMeta     = [8]byte{0x75, 0xa9, 0xb0, 0x45, 0xc5, 0x17, 0x0f, 0xa2}
	discKaminoInitObligation   = [8]byte{0xfb, 0x0a, 0xe7, 0x4c, 0x1b, 0x0b, 0x9f, 0x60}
	discKaminoRefreshReserve   = [8]byte{0x02, 0xda, 0x8a, 0xeb, 0x4f, 0xc9, 0x19, 0x66}
	discKaminoRefreshOblig     = [8]byte{0x21, 0x84, 0x93, 0xe4, 0x97, 0xc0, 0x48, 0x59}
	discKaminoDepositReserve   = [8]byte{0xa9, 0xc9, 0x1e, 0x7e, 0x06, 0xcd, 0x66, 0x44}
	discKaminoDepositCollat    = [8]byte{0x81, 0xc7, 0x04, 0x02, 0xde, 0x27, 0x1a, 0x2e}
	discKaminoDepositCollatV2  = [8]byte{0xd8, 0xe0, 0xbf, 0x1b, 0xcc, 0x97, 0x66, 0xaf}
	discKaminoWithdrawCollat   = [8]byte{0x4b, 0x5d, 0x5d, 0xdc, 0x22, 0x96, 0xda, 0xc4}
	discKaminoWithdrawCollatV2 = [8]byte{0xeb, 0x34, 0x77, 0x98, 0x95, 0xc5, 0x14, 0x07}
	discKaminoRedeemReserve    = [8]byte{0xea, 0x75, 0xb5, 0x7d, 0xb9, 0x8e, 0xdc, 0x1d}

	// Meteora DLMM
	discMeteoraInitPos         = [8]byte{0xdb, 0xc0, 0xea, 0x47, 0xbe, 0xbf, 0x66, 0x50}
	discMeteoraInitPosPDA      = [8]byte{0x2e, 0x52, 0x7d, 0x92, 0x55, 0x8d, 0xe4, 0x99}
	discMeteoraAddLiqStrategy  = [8]byte{0x07, 0x03, 0x96, 0x7f, 0x94, 0x28, 0x3d, 0xc8}
	discMeteoraAddLiqStrategy2 = [8]byte{0x03, 0xdd, 0x95, 0xda, 0x6f, 0x8d, 0x76, 0xd5}
	discMeteoraAddLiqWeight    = [8]byte{0x1c, 0x8c, 0xee, 0x63, 0xe7, 0xa2, 0x15, 0x95}
	discMeteoraAddLiq2         = [8]byte{0xe4, 0xa2, 0x4e, 0x1c, 0x46, 0xdb, 0x74, 0x73}
	discMeteoraRemoveLiqRange  = [8]byte{0x1a, 0x52, 0x66, 0x98, 0xf0, 0x4a, 0x69, 0x1a}
	discMeteoraRemoveLiqRange2 = [8]byte{0xcc, 0x02, 0xc3, 0x91, 0x35, 0x91, 0x91, 0xcd}
	discMeteoraClaimFee        = [8]byte{0xa9, 0x20, 0x4f, 0x89, 0x88, 0xe8, 0x46, 0x89}
	discMeteoraClaimFee2       = [8]byte{0x70, 0xbf, 0x65, 0xab, 0x1c, 0x90, 0x7f, 0xbb}
	discMeteoraClaimReward     = [8]byte{0x95, 0x5f, 0xb5, 0xf2, 0x5e, 0x5a, 0x9e, 0xa2}
	discMeteoraClaimReward2    = [8]byte{0xbe, 0x03, 0x7f, 0x77, 0xb2, 0x57, 0x9d, 0xb7}
	discMeteoraClosePos        = [8]byte{0x7b, 0x86, 0x51, 0x00, 0x31, 0x44, 0x62, 0x62}
	discMeteoraClosePos2       = [8]byte{0xae, 0x5a, 0x23, 0x73, 0xba, 0x28, 0x93, 0xe2}
	discMeteoraClosePosIfEmpty = [8]byte{0x3b, 0x7c, 0xd4, 0x76, 0x5b, 0x98, 0x6e, 0x9d}

	// Meteora DAMM v2 (CP-AMM)
	discDAMMCreatePos    = [8]byte{0x30, 0xd7, 0xc5, 0x99, 0x60, 0xcb, 0xb4, 0x85}
	discDAMMAddLiq       = [8]byte{0xb5, 0x9d, 0x59, 0x43, 0x8f, 0xb6, 0x34, 0x48}
	discDAMMRemoveLiq    = [8]byte{0x50, 0x55, 0xd1, 0x48, 0x18, 0xce, 0xb1, 0x6c}
	discDAMMRemoveAllLiq = [8]byte{0x0a, 0x33, 0x3d, 0x23, 0x70, 0x69, 0x18, 0x55}
	discDAMMClaimPosFee  = [8]byte{0xb4, 0x26, 0x9a, 0x11, 0x85, 0x21, 0xa2, 0xd3}

	// Raydium CLMM & Orca Whirlpools (shared Anchor names share discriminators)
	discCLMMOpenPos          = [8]byte{0x87, 0x80, 0x2f, 0x4d, 0x0f, 0x98, 0xf0, 0x31}
	discRaydiumOpenPosV2     = [8]byte{0x4d, 0xb8, 0x4a, 0xd6, 0x70, 0x56, 0xf1, 0xc7}
	discRaydiumOpenPosT22NFT = [8]byte{0x4d, 0xff, 0xae, 0x52, 0x7d, 0x1d, 0xc9, 0x2e}
	discOrcaOpenPosMeta      = [8]byte{0xf2, 0x1d, 0x86, 0x30, 0x3a, 0x6e, 0x0e, 0x3c}
	discOrcaOpenPosT22       = [8]byte{0xd4, 0x2f, 0x5f, 0x5c, 0x72, 0x66, 0x83, 0xfa}
	discCLMMIncreaseLiq      = [8]byte{0x2e, 0x9c, 0xf3, 0x76, 0x0d, 0xcd, 0xfb, 0xb2}
	discCLMMIncreaseLiqV2    = [8]byte{0x85, 0x1d, 0x59, 0xdf, 0x45, 0xee, 0xb0, 0x0a}
	discCLMMDecreaseLiq      = [8]byte{0xa0, 0x26, 0xd0, 0x6f, 0x68, 0x5b, 0x2c, 0x01}
	discCLMMDecreaseLiqV2    = [8]byte{0x3a, 0x7f, 0xbc, 0x3e, 0x4f, 0x52, 0xc4, 0x60}
	discOrcaUpdateFees       = [8]byte{0x9a, 0xe6, 0xfa, 0x0d, 0xec, 0xd1, 0x4b, 0xdf}
	discOrcaCollectFees      = [8]byte{0xa4, 0x98, 0xcf, 0x63, 0x1e, 0xba, 0x13, 0xb6}
	discOrcaCollectFeesV2    = [8]byte{0xcf, 0x75, 0x5f, 0xbf, 0xe5, 0xb4, 0xe2, 0x0f}
	discOrcaCollectReward    = [8]byte{0x46, 0x05, 0x84, 0x57, 0x56, 0xeb, 0xb1, 0x22}
	discOrcaCollectRewardV2  = [8]byte{0xb1, 0x6b, 0x25, 0xb4, 0xa0, 0x13, 0x31, 0xd1}
	discOrcaClosePosT22      = [8]byte{0x01, 0xb6, 0x87, 0x3b, 0x9b, 0x19, 0x63, 0xdf}
)

// DeFiValidationSpec binds a custody review's policy caps and intent to the raw Solana DeFi wire bytes.
type DeFiValidationSpec struct {
	Owner             [32]byte
	Op                string // optional: solana.defi.deposit | withdraw | claim | stake | supply
	ExpectedProgramID string
	InputMint         string
	OutputMint        string
	MaxInputRaw       uint64
	MinOutputRaw      uint64
	MaxSlippageBps    uint32
}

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
		return "Sanctum Infinity"
	default:
		return ""
	}
}

// ExtractAndValidateSolanaDeFiMessage validates a base64-encoded unsigned Solana DeFi transaction
// using fail-closed discriminator and account verification.
func ExtractAndValidateSolanaDeFiMessage(txBase64 string, expectedOwner [32]byte, expectedProgramID string) ([]byte, []string, error) {
	pkt, err := ExtractAndValidateSolanaDeFiPacketStrict(txBase64, DeFiValidationSpec{
		Owner:             expectedOwner,
		ExpectedProgramID: expectedProgramID,
	})
	if err != nil {
		return nil, nil, err
	}
	return pkt.Message, pkt.Programs, nil
}

// ExtractAndValidateSolanaDeFiPacket validates a Solana DeFi transaction with strict discriminator
// and auxiliary instruction checks (without amount caps; prefer ExtractAndValidateSolanaDeFiPacketStrict
// in signer policy flows).
func ExtractAndValidateSolanaDeFiPacket(txBase64 string, expectedOwner [32]byte, expectedProgramID string) (ValidatedSolanaPacket, error) {
	return ExtractAndValidateSolanaDeFiPacketStrict(txBase64, DeFiValidationSpec{
		Owner:             expectedOwner,
		ExpectedProgramID: expectedProgramID,
	})
}

// ExtractAndValidateSolanaDeFiPacketStrict decodes and strictly validates a base64-encoded unsigned
// (or partially co-signed) Solana DeFi transaction:
//   - Fee payer (account[0]) MUST match spec.Owner.
//   - Rejects Jupiter and any program outside {ComputeBudget, System, Token, Token2022, AssociatedToken, Memo, <8 pinned DeFi programs>}.
//   - Enforces cumulative System::CreateAccount <= 0.1 SOL, ALT-closed static account checks,
//     ATA owner/payer binding, and WSOL wrap <= spec.MaxInputRaw.
//   - Parses EVERY DeFi instruction's Anchor (8-byte) or Borsh (1-byte) discriminator, verifies op
//     compatibility, owner signer & owner ATA binding, and enforces MaxInputRaw / MinOutputRaw bounds.
func ExtractAndValidateSolanaDeFiPacketStrict(txBase64 string, spec DeFiValidationSpec) (ValidatedSolanaPacket, error) {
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
	if accounts[0] != spec.Owner {
		return ValidatedSolanaPacket{}, errors.New("Solana DeFi fee payer does not match wallet")
	}
	pos += 32 // skip recent blockhash

	ixCount, k, err := decodeShort(msg[pos:])
	if err != nil || ixCount < 1 || ixCount > 24 {
		return ValidatedSolanaPacket{}, errors.New("Solana DeFi instruction count out of bounds")
	}
	pos += k
	// Note: Jupiter is intentionally EXCLUDED from arbitrary DeFi transactions — Jupiter swaps MUST
	// go through onchain.ValidateInstructions inside the dedicated jupiter.swap review path.
	allowed := map[string]bool{
		Compute:                true,
		System:                 true,
		Token:                  true,
		Token2022:              true,
		AssociatedToken:        true,
		MemoProgram:            true,
		MeteoraDLMMProgram:     true,
		MeteoraDAMMProgram:     true,
		RaydiumCLMMProgram:     true,
		OrcaWhirlpoolProgram:   true,
		KaminoLendProgram:      true,
		JitoStakePoolProgram:   true,
		MarinadeFinanceProgram: true,
		SanctumRouterProgram:   true,
	}
	wantProg := strings.TrimSpace(spec.ExpectedProgramID)
	if wantProg != "" && !IsAllowedSolanaDeFiProgram(wantProg) {
		return ValidatedSolanaPacket{}, fmt.Errorf("expected DeFi program %s is not in Fased pinned allowlist", wantProg)
	}
	allowWrap := false
	maxWrapLamports := uint64(0)
	inMintClean := strings.TrimSpace(spec.InputMint)
	opClean := strings.TrimSpace(spec.Op)
	if opClean != "solana.defi.withdraw" && opClean != "solana.defi.claim" {
		if inMintClean == "" && spec.MaxInputRaw == 0 {
			allowWrap = true
		} else if (inMintClean == "" || inMintClean == SOL) && spec.MaxInputRaw > 0 {
			allowWrap = true
			maxWrapLamports = spec.MaxInputRaw
		}
	}
	var totalCreateLamports uint64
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

		if err := validateAuxSolanaInstructionWithBudget(progID, ixAccts, ixData, accounts, spec.Owner, allowWrap, maxWrapLamports, &totalCreateLamports); err != nil {
			return ValidatedSolanaPacket{}, err
		}
		if IsAllowedSolanaDeFiProgram(progID) {
			if err := validateDeFiProtocolInstruction(progID, ixAccts, ixData, accounts, spec); err != nil {
				return ValidatedSolanaPacket{}, err
			}
		}
	}
	if !hasExpectedProg {
		return ValidatedSolanaPacket{}, fmt.Errorf("transaction does not invoke expected DeFi program %s", wantProg)
	}
	if !hasAnyDeFiProg {
		return ValidatedSolanaPacket{}, errors.New("transaction does not invoke any pinned Solana DeFi program")
	}
	var altKeys []string
	var altRefs []AddressLookupTableRef
	if isV0 {
		if pos >= len(msg) {
			return ValidatedSolanaPacket{}, errors.New("truncated v0 address lookup table section")
		}
		altCount, m, err := decodeShort(msg[pos:])
		if err != nil || altCount > 4 {
			return ValidatedSolanaPacket{}, errors.New("invalid v0 address lookup table section")
		}
		pos += m
		for i := 0; i < altCount; i++ {
			if pos+32 >= len(msg) {
				return ValidatedSolanaPacket{}, errors.New("truncated v0 address lookup table key")
			}
			altKey := Base58(msg[pos : pos+32])
			altKeys = append(altKeys, altKey)
			pos += 32
			wLen, m, err := decodeShort(msg[pos:])
			if err != nil || pos+m+wLen > len(msg) {
				return ValidatedSolanaPacket{}, errors.New("truncated v0 address lookup writable indices")
			}
			wIdxs := append([]uint8(nil), msg[pos+m:pos+m+wLen]...)
			pos += m + wLen
			rLen, m, err := decodeShort(msg[pos:])
			if err != nil || pos+m+rLen > len(msg) {
				return ValidatedSolanaPacket{}, errors.New("truncated v0 address lookup readonly indices")
			}
			rIdxs := append([]uint8(nil), msg[pos+m:pos+m+rLen]...)
			pos += m + rLen
			altRefs = append(altRefs, AddressLookupTableRef{
				AccountKey:      altKey,
				WritableIndexes: wIdxs,
				ReadonlyIndexes: rIdxs,
			})
		}
	}
	if pos != len(msg) {
		return ValidatedSolanaPacket{}, errors.New("unexpected trailing bytes in Solana DeFi message")
	}
	out := make([]byte, len(msg))
	copy(out, msg)
	return ValidatedSolanaPacket{
		Message:                out,
		Programs:               programs,
		AddressLookupTables:    altKeys,
		AddressLookupTableRefs: altRefs,
		RequiredSignatures:     numReq,
	}, nil
}

func validateDeFiProtocolInstruction(progID string, ixAccts, ixData []byte, accounts [][32]byte, spec DeFiValidationSpec) error {
	lookup := func(pos int) ([32]byte, bool) {
		if pos < 0 || pos >= len(ixAccts) {
			return [32]byte{}, false
		}
		idx := int(ixAccts[pos])
		if idx < 0 || idx >= len(accounts) {
			return [32]byte{}, false
		}
		return accounts[idx], true
	}
	hasOwnerAccount := func() bool {
		for _, idx := range ixAccts {
			if int(idx) < len(accounts) && accounts[idx] == spec.Owner {
				return true
			}
		}
		return false
	}
	isOwnerATAForMint := func(acct [32]byte, mint [32]byte) bool {
		ataProg, _ := Key(AssociatedToken)
		for _, tokProgStr := range []string{Token, Token2022} {
			tokProg, _ := Key(tokProgStr)
			if derived, err := deriveAssociatedTokenAccount(spec.Owner[:], mint[:], tokProg, ataProg); err == nil && bytes.Equal(acct[:], derived) {
				return true
			}
		}
		return false
	}
	op := strings.TrimSpace(spec.Op)
	allowOp := func(allowedOps ...string) error {
		if op == "" {
			return nil
		}
		for _, a := range allowedOps {
			if op == a {
				return nil
			}
		}
		return fmt.Errorf("DeFi instruction does not match reviewed operation %q", op)
	}

	switch progID {
	case JitoStakePoolProgram:
		if len(ixData) < 9 {
			return errors.New("truncated Jito Stake Pool instruction")
		}
		tag := ixData[0]
		switch tag {
		case 14, 25: // DepositSol, DepositSolWithSlippage
			if err := allowOp("solana.defi.stake", "solana.defi.deposit"); err != nil {
				return err
			}
			lamports := binary.LittleEndian.Uint64(ixData[1:9])
			if spec.MaxInputRaw > 0 && lamports > spec.MaxInputRaw {
				return fmt.Errorf("Jito DepositSol amount (%d) exceeds reviewed cap (%d)", lamports, spec.MaxInputRaw)
			}
			if tag == 25 {
				if len(ixData) < 17 {
					return errors.New("truncated Jito DepositSolWithSlippage instruction")
				}
				minOut := binary.LittleEndian.Uint64(ixData[9:17])
				if spec.MinOutputRaw > 0 && minOut < spec.MinOutputRaw {
					return fmt.Errorf("Jito DepositSolWithSlippage minOut (%d) below floor (%d)", minOut, spec.MinOutputRaw)
				}
			}
			if from, ok := lookup(3); !ok || from != spec.Owner {
				return errors.New("Jito DepositSol funding account must match wallet owner")
			}
			destATA, okD := lookup(4)
			poolMint, okM := lookup(7)
			if !okD || !okM || !isOwnerATAForMint(destATA, poolMint) {
				return errors.New("Jito DepositSol destination must be wallet owner's pool token ATA")
			}
			return nil
		case 16, 26: // WithdrawSol, WithdrawSolWithSlippage
			if err := allowOp("solana.defi.withdraw"); err != nil {
				return err
			}
			poolTokens := binary.LittleEndian.Uint64(ixData[1:9])
			if spec.MaxInputRaw > 0 && poolTokens > spec.MaxInputRaw {
				return fmt.Errorf("Jito WithdrawSol amount (%d) exceeds reviewed cap (%d)", poolTokens, spec.MaxInputRaw)
			}
			if tag == 26 {
				if len(ixData) < 17 {
					return errors.New("truncated Jito WithdrawSolWithSlippage instruction")
				}
				minOut := binary.LittleEndian.Uint64(ixData[9:17])
				if spec.MinOutputRaw > 0 && minOut < spec.MinOutputRaw {
					return fmt.Errorf("Jito WithdrawSolWithSlippage minOut (%d) below floor (%d)", minOut, spec.MinOutputRaw)
				}
			}
			if auth, ok := lookup(2); !ok || auth != spec.Owner {
				return errors.New("Jito WithdrawSol transfer authority must match wallet owner")
			}
			if dstSol, ok := lookup(5); !ok || dstSol != spec.Owner {
				return errors.New("Jito WithdrawSol SOL destination must match wallet owner")
			}
			srcATA, okS := lookup(3)
			poolMint, okM := lookup(7)
			if !okS || !okM || !isOwnerATAForMint(srcATA, poolMint) {
				return errors.New("Jito WithdrawSol source must be wallet owner's pool token ATA")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Jito Stake Pool instruction tag %d", tag)
		}

	case MarinadeFinanceProgram:
		if len(ixData) < 8 {
			return errors.New("truncated Marinade instruction discriminator")
		}
		var disc [8]byte
		copy(disc[:], ixData[:8])
		switch disc {
		case discMarinadeDeposit:
			if err := allowOp("solana.defi.stake", "solana.defi.deposit"); err != nil {
				return err
			}
			if len(ixData) < 16 {
				return errors.New("truncated Marinade deposit instruction")
			}
			lamports := binary.LittleEndian.Uint64(ixData[8:16])
			if spec.MaxInputRaw > 0 && lamports > spec.MaxInputRaw {
				return fmt.Errorf("Marinade deposit amount (%d) exceeds reviewed cap (%d)", lamports, spec.MaxInputRaw)
			}
			if from, ok := lookup(6); !ok || from != spec.Owner {
				return errors.New("Marinade deposit funding account must match wallet owner")
			}
			msolMint, okM := lookup(1)
			destATA, okD := lookup(7)
			if !okM || !okD || !isOwnerATAForMint(destATA, msolMint) {
				return errors.New("Marinade deposit destination must be wallet owner's mSOL ATA")
			}
			return nil
		case discMarinadeLiquidUnstake:
			if err := allowOp("solana.defi.withdraw"); err != nil {
				return err
			}
			if len(ixData) < 16 {
				return errors.New("truncated Marinade liquid_unstake instruction")
			}
			amt := binary.LittleEndian.Uint64(ixData[8:16])
			if spec.MaxInputRaw > 0 && amt > spec.MaxInputRaw {
				return fmt.Errorf("Marinade liquid_unstake amount (%d) exceeds reviewed cap (%d)", amt, spec.MaxInputRaw)
			}
			msolMint, okM := lookup(1)
			srcATA, okS := lookup(5)
			auth, okA := lookup(6)
			dstSol, okD := lookup(7)
			if !okA || auth != spec.Owner || !okD || dstSol != spec.Owner {
				return errors.New("Marinade liquid_unstake authority and SOL destination must match wallet owner")
			}
			if !okM || !okS || !isOwnerATAForMint(srcATA, msolMint) {
				return errors.New("Marinade liquid_unstake source must be wallet owner's mSOL ATA")
			}
			return nil
		case discMarinadeOrderUnstake:
			if err := allowOp("solana.defi.withdraw"); err != nil {
				return err
			}
			if len(ixData) < 16 {
				return errors.New("truncated Marinade order_unstake instruction")
			}
			amt := binary.LittleEndian.Uint64(ixData[8:16])
			if spec.MaxInputRaw > 0 && amt > spec.MaxInputRaw {
				return fmt.Errorf("Marinade order_unstake amount (%d) exceeds reviewed cap (%d)", amt, spec.MaxInputRaw)
			}
			if !hasOwnerAccount() {
				return errors.New("Marinade order_unstake missing wallet owner account")
			}
			return nil
		case discMarinadeClaim:
			if err := allowOp("solana.defi.claim", "solana.defi.withdraw"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Marinade claim missing wallet owner account")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Marinade instruction discriminator %s", hex.EncodeToString(disc[:]))
		}

	case KaminoLendProgram:
		if len(ixData) < 8 {
			return errors.New("truncated Kamino Lend instruction discriminator")
		}
		var disc [8]byte
		copy(disc[:], ixData[:8])
		switch disc {
		case discKaminoRefreshReserve, discKaminoRefreshOblig:
			return nil
		case discKaminoInitUserMeta, discKaminoInitObligation:
			if ownerAcct, ok := lookup(0); !ok || ownerAcct != spec.Owner {
				return errors.New("Kamino init instruction owner must match wallet owner")
			}
			return nil
		case discKaminoDepositReserve, discKaminoDepositCollat, discKaminoDepositCollatV2:
			if err := allowOp("solana.defi.supply", "solana.defi.deposit"); err != nil {
				return err
			}
			if len(ixData) < 16 {
				return errors.New("truncated Kamino deposit instruction")
			}
			amt := binary.LittleEndian.Uint64(ixData[8:16])
			if spec.MaxInputRaw > 0 && amt > spec.MaxInputRaw {
				return fmt.Errorf("Kamino deposit amount (%d) exceeds reviewed cap (%d)", amt, spec.MaxInputRaw)
			}
			if ownerAcct, ok := lookup(0); !ok || ownerAcct != spec.Owner {
				return errors.New("Kamino deposit owner must match wallet owner")
			}
			if strings.TrimSpace(spec.InputMint) != "" {
				if mintB, err := Key(spec.InputMint); err == nil {
					var m32 [32]byte
					copy(m32[:], mintB)
					// user_source_liquidity is acct[9] in deposit_reserve_liquidity_and_obligation_collateral[_v2]
					// or acct[4] in deposit_reserve_liquidity. Verify at least one account matches owner ATA.
					matched := false
					for _, pos := range []int{4, 9} {
						if a, ok := lookup(pos); ok && isOwnerATAForMint(a, m32) {
							matched = true
							break
						}
					}
					if !matched {
						return errors.New("Kamino deposit source liquidity account must match wallet owner's ATA")
					}
				}
			}
			return nil
		case discKaminoWithdrawCollat, discKaminoWithdrawCollatV2, discKaminoRedeemReserve:
			if err := allowOp("solana.defi.withdraw", "solana.defi.claim"); err != nil {
				return err
			}
			if len(ixData) < 16 {
				return errors.New("truncated Kamino withdraw instruction")
			}
			if ownerAcct, ok := lookup(0); !ok || ownerAcct != spec.Owner {
				return errors.New("Kamino withdraw owner must match wallet owner")
			}
			checkMint := firstNonEmptyStr(spec.OutputMint, spec.InputMint)
			if checkMint != "" {
				if mintB, err := Key(checkMint); err == nil {
					var m32 [32]byte
					copy(m32[:], mintB)
					matched := false
					for _, pos := range []int{4, 9} {
						if a, ok := lookup(pos); ok && isOwnerATAForMint(a, m32) {
							matched = true
							break
						}
					}
					if !matched {
						return errors.New("Kamino withdraw destination liquidity account must match wallet owner's ATA")
					}
				}
			}
			return nil
		default:
			return fmt.Errorf("disallowed Kamino Lend instruction discriminator %s", hex.EncodeToString(disc[:]))
		}

	case MeteoraDLMMProgram:
		if len(ixData) < 8 {
			return errors.New("truncated Meteora DLMM instruction discriminator")
		}
		var disc [8]byte
		copy(disc[:], ixData[:8])
		switch disc {
		case discMeteoraInitPos, discMeteoraInitPosPDA:
			if err := allowOp("solana.defi.deposit"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Meteora DLMM initialize_position missing wallet owner account")
			}
			return nil
		case discMeteoraAddLiqStrategy, discMeteoraAddLiqStrategy2, discMeteoraAddLiqWeight, discMeteoraAddLiq2:
			if err := allowOp("solana.defi.deposit"); err != nil {
				return err
			}
			if len(ixData) < 24 {
				return errors.New("truncated Meteora DLMM add_liquidity instruction")
			}
			amtX := binary.LittleEndian.Uint64(ixData[8:16])
			amtY := binary.LittleEndian.Uint64(ixData[16:24])
			if !hasOwnerAccount() {
				return errors.New("Meteora DLMM add_liquidity missing wallet owner account")
			}
			if spec.MaxInputRaw > 0 {
				if amtX > spec.MaxInputRaw || amtY > spec.MaxInputRaw {
					return fmt.Errorf("Meteora DLMM add_liquidity amounts (%d, %d) exceed reviewed cap (%d)", amtX, amtY, spec.MaxInputRaw)
				}
				if strings.TrimSpace(spec.InputMint) != "" {
					if mX, okX := lookup(7); okX && Base58(mX[:]) == spec.InputMint && amtX > spec.MaxInputRaw {
						return fmt.Errorf("Meteora DLMM amount_x (%d) exceeds reviewed cap (%d)", amtX, spec.MaxInputRaw)
					}
					if mY, okY := lookup(8); okY && Base58(mY[:]) == spec.InputMint && amtY > spec.MaxInputRaw {
						return fmt.Errorf("Meteora DLMM amount_y (%d) exceeds reviewed cap (%d)", amtY, spec.MaxInputRaw)
					}
				}
			}
			// Require full standard Meteora account layout (>= 10 static accounts) and bind user ATAs [3,4] to mints [7,8].
			if len(ixAccts) < 10 {
				return errors.New("Meteora DLMM add_liquidity missing required static accounts for ATA verification")
			}
			uX, okUX := lookup(3)
			uY, okUY := lookup(4)
			mX, okMX := lookup(7)
			mY, okMY := lookup(8)
			if !okUX || !okUY || !okMX || !okMY || !isOwnerATAForMint(uX, mX) || !isOwnerATAForMint(uY, mY) {
				return errors.New("Meteora DLMM user token X/Y accounts must match wallet owner's ATAs")
			}
			return nil
		case discMeteoraRemoveLiqRange, discMeteoraRemoveLiqRange2:
			if err := allowOp("solana.defi.withdraw"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Meteora DLMM remove_liquidity missing wallet owner account")
			}
			if len(ixAccts) >= 10 {
				uX, okUX := lookup(3)
				uY, okUY := lookup(4)
				mX, okMX := lookup(7)
				mY, okMY := lookup(8)
				if !okUX || !okUY || !okMX || !okMY || !isOwnerATAForMint(uX, mX) || !isOwnerATAForMint(uY, mY) {
					return errors.New("Meteora DLMM withdraw destination accounts must match wallet owner's ATAs")
				}
			}
			return nil
		case discMeteoraClaimFee, discMeteoraClaimFee2, discMeteoraClaimReward, discMeteoraClaimReward2:
			if err := allowOp("solana.defi.claim", "solana.defi.withdraw"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Meteora DLMM claim instruction missing wallet owner account")
			}
			return nil
		case discMeteoraClosePos, discMeteoraClosePos2, discMeteoraClosePosIfEmpty:
			if err := allowOp("solana.defi.withdraw", "solana.defi.claim"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Meteora DLMM close_position missing wallet owner account")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Meteora DLMM instruction discriminator %s", hex.EncodeToString(disc[:]))
		}

	case MeteoraDAMMProgram:
		if len(ixData) < 8 {
			return errors.New("truncated Meteora DAMM instruction discriminator")
		}
		var disc [8]byte
		copy(disc[:], ixData[:8])
		switch disc {
		case discDAMMCreatePos:
			if err := allowOp("solana.defi.deposit"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Meteora DAMM create_position missing wallet owner account")
			}
			return nil
		case discDAMMAddLiq:
			if err := allowOp("solana.defi.deposit"); err != nil {
				return err
			}
			if len(ixData) < 40 {
				return errors.New("truncated Meteora DAMM add_liquidity instruction")
			}
			if !hasOwnerAccount() {
				return errors.New("Meteora DAMM add_liquidity missing wallet owner account")
			}
			threshA := binary.LittleEndian.Uint64(ixData[24:32])
			threshB := binary.LittleEndian.Uint64(ixData[32:40])
			if spec.MaxInputRaw > 0 && (threshA > spec.MaxInputRaw || threshB > spec.MaxInputRaw) {
				return fmt.Errorf("Meteora DAMM add_liquidity thresholds (%d, %d) exceed reviewed cap (%d)", threshA, threshB, spec.MaxInputRaw)
			}
			return nil
		case discDAMMRemoveLiq, discDAMMRemoveAllLiq, discMeteoraClosePos:
			if err := allowOp("solana.defi.withdraw", "solana.defi.claim"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Meteora DAMM withdraw/close missing wallet owner account")
			}
			return nil
		case discDAMMClaimPosFee:
			if err := allowOp("solana.defi.claim", "solana.defi.withdraw"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Meteora DAMM claim_position_fee missing wallet owner account")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Meteora DAMM instruction discriminator %s", hex.EncodeToString(disc[:]))
		}

	case RaydiumCLMMProgram:
		if len(ixData) < 8 {
			return errors.New("truncated Raydium CLMM instruction discriminator")
		}
		var disc [8]byte
		copy(disc[:], ixData[:8])
		switch disc {
		case discCLMMOpenPos, discRaydiumOpenPosV2, discRaydiumOpenPosT22NFT:
			if err := allowOp("solana.defi.deposit"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Raydium CLMM open_position missing wallet owner account")
			}
			if len(ixData) < 56 {
				return errors.New("truncated Raydium CLMM open_position instruction")
			}
			amt0Max := binary.LittleEndian.Uint64(ixData[40:48])
			amt1Max := binary.LittleEndian.Uint64(ixData[48:56])
			if spec.MaxInputRaw > 0 && (amt0Max > spec.MaxInputRaw || amt1Max > spec.MaxInputRaw) {
				return fmt.Errorf("Raydium CLMM open_position max amounts (%d, %d) exceed reviewed cap (%d)", amt0Max, amt1Max, spec.MaxInputRaw)
			}
			return nil
		case discCLMMIncreaseLiq, discCLMMIncreaseLiqV2:
			if err := allowOp("solana.defi.deposit"); err != nil {
				return err
			}
			if len(ixData) < 40 {
				return errors.New("truncated Raydium CLMM increase_liquidity instruction")
			}
			if !hasOwnerAccount() {
				return errors.New("Raydium CLMM increase_liquidity missing wallet owner account")
			}
			max0 := binary.LittleEndian.Uint64(ixData[24:32])
			max1 := binary.LittleEndian.Uint64(ixData[32:40])
			if spec.MaxInputRaw > 0 && (max0 > spec.MaxInputRaw || max1 > spec.MaxInputRaw) {
				return fmt.Errorf("Raydium CLMM increase_liquidity max (%d, %d) exceeds reviewed cap (%d)", max0, max1, spec.MaxInputRaw)
			}
			return nil
		case discCLMMDecreaseLiq, discCLMMDecreaseLiqV2, discMeteoraClosePos:
			// Note: Raydium CLMM collects fees via decrease_liquidity_v2(liquidity=0, min=0).
			if err := allowOp("solana.defi.withdraw", "solana.defi.claim"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Raydium CLMM decrease/close missing wallet owner account")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Raydium CLMM instruction discriminator %s", hex.EncodeToString(disc[:]))
		}

	case OrcaWhirlpoolProgram:
		if len(ixData) < 8 {
			return errors.New("truncated Orca Whirlpool instruction discriminator")
		}
		var disc [8]byte
		copy(disc[:], ixData[:8])
		switch disc {
		case discCLMMOpenPos, discOrcaOpenPosMeta, discOrcaOpenPosT22:
			if err := allowOp("solana.defi.deposit"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Orca Whirlpool open_position missing wallet owner account")
			}
			return nil
		case discCLMMIncreaseLiq, discCLMMIncreaseLiqV2:
			if err := allowOp("solana.defi.deposit"); err != nil {
				return err
			}
			if len(ixData) < 40 {
				return errors.New("truncated Orca Whirlpool increase_liquidity instruction")
			}
			if !hasOwnerAccount() {
				return errors.New("Orca Whirlpool increase_liquidity missing wallet owner account")
			}
			maxA := binary.LittleEndian.Uint64(ixData[24:32])
			maxB := binary.LittleEndian.Uint64(ixData[32:40])
			if spec.MaxInputRaw > 0 && (maxA > spec.MaxInputRaw || maxB > spec.MaxInputRaw) {
				return fmt.Errorf("Orca Whirlpool increase_liquidity max (%d, %d) exceeds reviewed cap (%d)", maxA, maxB, spec.MaxInputRaw)
			}
			return nil
		case discCLMMDecreaseLiq, discCLMMDecreaseLiqV2, discMeteoraClosePos, discOrcaClosePosT22:
			if err := allowOp("solana.defi.withdraw", "solana.defi.claim"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Orca Whirlpool decrease/close missing wallet owner account")
			}
			return nil
		case discOrcaUpdateFees:
			if err := allowOp("solana.defi.claim", "solana.defi.withdraw"); err != nil {
				return err
			}
			return nil
		case discOrcaCollectFees, discOrcaCollectFeesV2, discOrcaCollectReward, discOrcaCollectRewardV2:
			if err := allowOp("solana.defi.claim", "solana.defi.withdraw"); err != nil {
				return err
			}
			if !hasOwnerAccount() {
				return errors.New("Orca Whirlpool collect instruction missing wallet owner account")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Orca Whirlpool instruction discriminator %s", hex.EncodeToString(disc[:]))
		}

	case SanctumRouterProgram:
		if len(ixData) < 1 {
			return errors.New("truncated Sanctum Infinity instruction")
		}
		if len(ixAccts) < 4 {
			return errors.New("Sanctum Infinity instruction missing required accounts")
		}
		signerAcct, okS := lookup(0)
		if !okS || signerAcct != spec.Owner {
			return errors.New("Sanctum Infinity signer account[0] must match wallet owner")
		}
		hasOwnerATA := func(mintStr string) bool {
			m := strings.TrimSpace(mintStr)
			if m == "" || m == SOL {
				return true
			}
			raw, err := Key(m)
			if err != nil || len(raw) != 32 {
				return false
			}
			var m32 [32]byte
			copy(m32[:], raw)
			for pos := range ixAccts {
				if acct, ok := lookup(pos); ok && isOwnerATAForMint(acct, m32) {
					return true
				}
			}
			return false
		}
		// S-Controller 1-byte enum: 0=SwapExactIn(27B), 1=SwapExactOut(27B), 2=AddLiquidity(22B), 3=RemoveLiquidity(22B).
		switch ixData[0] {
		case 0: // SwapExactIn: tag(1)|src_idx(4)|dst_idx(4)|src_calc(1)|dst_calc(1)|amount(8)|min_out(8)
			if err := allowOp("solana.defi.stake", "solana.defi.deposit", "solana.defi.withdraw"); err != nil {
				return err
			}
			if len(ixData) != 27 {
				return errors.New("invalid Sanctum Infinity SwapExactIn payload length")
			}
			amtIn := binary.LittleEndian.Uint64(ixData[11:19])
			minOut := binary.LittleEndian.Uint64(ixData[19:27])
			if amtIn == 0 {
				return errors.New("Sanctum Infinity SwapExactIn amount must be positive")
			}
			if spec.MaxInputRaw > 0 && amtIn > spec.MaxInputRaw {
				return fmt.Errorf("Sanctum Infinity SwapExactIn amount (%d) exceeds reviewed cap (%d)", amtIn, spec.MaxInputRaw)
			}
			if spec.MinOutputRaw > 0 && minOut < spec.MinOutputRaw {
				return fmt.Errorf("Sanctum Infinity SwapExactIn min_out (%d) below reviewed floor (%d)", minOut, spec.MinOutputRaw)
			}
			if !hasOwnerATA(spec.OutputMint) {
				return errors.New("Sanctum Infinity SwapExactIn missing wallet owner destination ATA")
			}
			return nil
		case 1: // SwapExactOut: tag(1)|src_idx(4)|dst_idx(4)|src_calc(1)|dst_calc(1)|out_amount(8)|max_in(8)
			if err := allowOp("solana.defi.stake", "solana.defi.deposit", "solana.defi.withdraw"); err != nil {
				return err
			}
			if len(ixData) != 27 {
				return errors.New("invalid Sanctum Infinity SwapExactOut payload length")
			}
			outAmt := binary.LittleEndian.Uint64(ixData[11:19])
			maxIn := binary.LittleEndian.Uint64(ixData[19:27])
			if outAmt == 0 || maxIn == 0 {
				return errors.New("Sanctum Infinity SwapExactOut amounts must be positive")
			}
			if spec.MaxInputRaw > 0 && maxIn > spec.MaxInputRaw {
				return fmt.Errorf("Sanctum Infinity SwapExactOut max_in (%d) exceeds reviewed cap (%d)", maxIn, spec.MaxInputRaw)
			}
			if spec.MinOutputRaw > 0 && outAmt < spec.MinOutputRaw {
				return fmt.Errorf("Sanctum Infinity SwapExactOut out_amount (%d) below reviewed floor (%d)", outAmt, spec.MinOutputRaw)
			}
			if !hasOwnerATA(spec.OutputMint) {
				return errors.New("Sanctum Infinity SwapExactOut missing wallet owner destination ATA")
			}
			return nil
		case 2: // AddLiquidity: tag(1)|calc(1)|lst_idx(4)|amount(8)|min_lp_out(8)
			if err := allowOp("solana.defi.stake", "solana.defi.deposit"); err != nil {
				return err
			}
			if len(ixData) != 22 {
				return errors.New("invalid Sanctum Infinity AddLiquidity payload length")
			}
			amtIn := binary.LittleEndian.Uint64(ixData[6:14])
			minLPOut := binary.LittleEndian.Uint64(ixData[14:22])
			if amtIn == 0 {
				return errors.New("Sanctum Infinity AddLiquidity amount must be positive")
			}
			if spec.MaxInputRaw > 0 && amtIn > spec.MaxInputRaw {
				return fmt.Errorf("Sanctum Infinity AddLiquidity amount (%d) exceeds reviewed cap (%d)", amtIn, spec.MaxInputRaw)
			}
			if spec.MinOutputRaw > 0 && minLPOut < spec.MinOutputRaw {
				return fmt.Errorf("Sanctum Infinity AddLiquidity min_lp_out (%d) below reviewed floor (%d)", minLPOut, spec.MinOutputRaw)
			}
			if !hasOwnerATA(spec.OutputMint) {
				return errors.New("Sanctum Infinity AddLiquidity missing wallet owner LP ATA")
			}
			return nil
		case 3: // RemoveLiquidity: tag(1)|calc(1)|lst_idx(4)|lp_amount(8)|min_lst_out(8)
			if err := allowOp("solana.defi.withdraw"); err != nil {
				return err
			}
			if len(ixData) != 22 {
				return errors.New("invalid Sanctum Infinity RemoveLiquidity payload length")
			}
			lpAmt := binary.LittleEndian.Uint64(ixData[6:14])
			minOut := binary.LittleEndian.Uint64(ixData[14:22])
			if lpAmt == 0 {
				return errors.New("Sanctum Infinity RemoveLiquidity amount must be positive")
			}
			if spec.MaxInputRaw > 0 && lpAmt > spec.MaxInputRaw {
				return fmt.Errorf("Sanctum Infinity RemoveLiquidity lp_amount (%d) exceeds reviewed cap (%d)", lpAmt, spec.MaxInputRaw)
			}
			if spec.MinOutputRaw > 0 && minOut < spec.MinOutputRaw {
				return fmt.Errorf("Sanctum Infinity RemoveLiquidity min_lst_out (%d) below reviewed floor (%d)", minOut, spec.MinOutputRaw)
			}
			if !hasOwnerATA(spec.OutputMint) {
				return errors.New("Sanctum Infinity RemoveLiquidity missing wallet owner output ATA")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Sanctum Infinity instruction tag %d", ixData[0])
		}

	default:
		return fmt.Errorf("unrecognized DeFi program %s", progID)
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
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
