package onchain

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// ParsedWithdrawal summarizes a strictly validated owner withdrawal transaction message.
type ParsedWithdrawal struct {
	Kind        string `json:"kind"`
	Destination string `json:"destination"`
	Mint        string `json:"mint,omitempty"`
	Amount      uint64 `json:"amount"`
	Decimals    uint8  `json:"decimals,omitempty"`
}

func validateWithdrawalFeeBudget(cuLimit uint32, cuPriceMicroLamports uint64) (uint32, error) {
	if cuLimit == 0 {
		cuLimit = 50_000
	}
	if cuLimit < 5_000 || cuLimit > 1_400_000 {
		return 0, errors.New("compute unit limit out of bounds")
	}
	if cuPriceMicroLamports > DevnetPriorityFeeCapMicroLamports {
		return 0, errors.New("priority fee exceeds withdrawal cap")
	}
	return cuLimit, nil
}

// BuildSolanaTransferMessage constructs a canonical legacy Solana message containing
// ComputeBudget instructions plus a single System::Transfer instruction.
func BuildSolanaTransferMessage(
	feePayer, destination, recentBlockhash [32]byte,
	lamports uint64,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	var zero [32]byte
	if feePayer == zero || destination == zero || recentBlockhash == zero {
		return nil, errors.New("fee payer, destination, and recent blockhash must be non-zero")
	}
	if feePayer == destination {
		return nil, errors.New("withdrawal destination cannot equal signer wallet")
	}
	if lamports == 0 {
		return nil, errors.New("withdrawal lamports must be non-zero")
	}
	limit, err := validateWithdrawalFeeBudget(cuLimit, cuPriceMicroLamports)
	if err != nil {
		return nil, err
	}

	computeKey, err := Key(Compute)
	if err != nil {
		return nil, err
	}
	sysKey, err := Key(System)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(destination[:], computeKey) || bytes.Equal(destination[:], sysKey) {
		return nil, errors.New("withdrawal destination cannot target a program account")
	}

	cuData := make([]byte, 5)
	cuData[0] = 2
	binary.LittleEndian.PutUint32(cuData[1:], limit)

	priceData := make([]byte, 9)
	priceData[0] = 3
	binary.LittleEndian.PutUint64(priceData[1:], cuPriceMicroLamports)

	xferData := make([]byte, 12)
	binary.LittleEndian.PutUint32(xferData[0:4], 2)
	binary.LittleEndian.PutUint64(xferData[4:12], lamports)

	msg := make([]byte, 0, 256)
	// Header: 1 signer (writable), 0 readonly signed, 2 readonly unsigned (Compute, System)
	msg = append(msg, 1, 0, 2)
	msg = append(msg, short(4)...)
	msg = append(msg, feePayer[:]...)
	msg = append(msg, destination[:]...)
	msg = append(msg, computeKey...)
	msg = append(msg, sysKey...)
	msg = append(msg, recentBlockhash[:]...)

	msg = append(msg, short(3)...)
	// Ix 0: ComputeBudget SetComputeUnitLimit (prog index 2)
	msg = append(msg, 2, 0)
	msg = append(msg, short(len(cuData))...)
	msg = append(msg, cuData...)
	// Ix 1: ComputeBudget SetComputeUnitPrice (prog index 2)
	msg = append(msg, 2, 0)
	msg = append(msg, short(len(priceData))...)
	msg = append(msg, priceData...)
	// Ix 2: System::Transfer from 0 -> 1 (prog index 3)
	msg = append(msg, 3, 2, 0, 1)
	msg = append(msg, short(len(xferData))...)
	msg = append(msg, xferData...)

	if _, err := ValidateWithdrawalMessage(msg, feePayer); err != nil {
		return nil, err
	}
	return msg, nil
}

// BuildSPLTransferMessage constructs a canonical legacy Solana message containing
// ComputeBudget instructions, optional AssociatedToken::CreateIdempotent, and Classic SPL Token::TransferChecked.
func BuildSPLTransferMessage(
	feePayer, destOwner, mint, recentBlockhash [32]byte,
	amount uint64,
	decimals uint8,
	createDestATA bool,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	return BuildSPLTransferMessageForProgram(
		feePayer, destOwner, mint, recentBlockhash,
		Token, amount, decimals, createDestATA, cuLimit, cuPriceMicroLamports,
	)
}

// normalizeTokenProgramID resolves friendly labels ("spl", "spl-token", "token-2022") or program pubkeys
// into canonical SPL Token or Token-2022 program IDs.
func normalizeTokenProgramID(raw string) (string, error) {
	tokProg := strings.TrimSpace(raw)
	switch strings.ToLower(tokProg) {
	case "", "spl", "spl-token":
		return Token, nil
	case "token-2022", "token2022":
		return Token2022, nil
	}
	if tokProg == Token || tokProg == Token2022 {
		return tokProg, nil
	}
	return "", fmt.Errorf("unsupported token program %q", raw)
}

// BuildSPLTransferMessageForProgram constructs a canonical legacy Solana message containing
// ComputeBudget instructions, optional AssociatedToken::CreateIdempotent, and Token/Token-2022 TransferChecked.
func BuildSPLTransferMessageForProgram(
	feePayer, destOwner, mint, recentBlockhash [32]byte,
	tokenProgramID string,
	amount uint64,
	decimals uint8,
	createDestATA bool,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	var zero [32]byte
	if feePayer == zero || destOwner == zero || mint == zero || recentBlockhash == zero {
		return nil, errors.New("fee payer, destination owner, mint, and blockhash must be non-zero")
	}
	if feePayer == destOwner {
		return nil, errors.New("withdrawal destination owner cannot equal signer wallet")
	}
	if amount == 0 {
		return nil, errors.New("SPL withdrawal amount must be non-zero")
	}
	if decimals > 18 {
		return nil, errors.New("SPL token decimals exceed supported bound")
	}
	tokProg, err := normalizeTokenProgramID(tokenProgramID)
	if err != nil {
		return nil, err
	}
	limit, err := validateWithdrawalFeeBudget(cuLimit, cuPriceMicroLamports)
	if err != nil {
		return nil, err
	}

	feePayerB58 := Base58(feePayer[:])
	destOwnerB58 := Base58(destOwner[:])
	mintB58 := Base58(mint[:])

	srcATAB58, err := TokenAccountForProgram(feePayerB58, mintB58, tokProg)
	if err != nil {
		return nil, err
	}
	dstATAB58, err := TokenAccountForProgram(destOwnerB58, mintB58, tokProg)
	if err != nil {
		return nil, err
	}
	srcATA, err := Key(srcATAB58)
	if err != nil {
		return nil, err
	}
	dstATA, err := Key(dstATAB58)
	if err != nil {
		return nil, err
	}
	computeKey, err := Key(Compute)
	if err != nil {
		return nil, err
	}
	sysKey, err := Key(System)
	if err != nil {
		return nil, err
	}
	tokenKey, err := Key(tokProg)
	if err != nil {
		return nil, err
	}
	ataProgKey, err := Key(AssociatedToken)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(destOwner[:], computeKey) || bytes.Equal(destOwner[:], sysKey) || bytes.Equal(destOwner[:], tokenKey) || bytes.Equal(destOwner[:], ataProgKey) {
		return nil, errors.New("SPL withdrawal destination owner cannot target a program account")
	}

	cuData := make([]byte, 5)
	cuData[0] = 2
	binary.LittleEndian.PutUint32(cuData[1:], limit)

	priceData := make([]byte, 9)
	priceData[0] = 3
	binary.LittleEndian.PutUint64(priceData[1:], cuPriceMicroLamports)

	xferData := make([]byte, 10)
	xferData[0] = 12 // Token::TransferChecked
	binary.LittleEndian.PutUint64(xferData[1:9], amount)
	xferData[9] = decimals

	msg := make([]byte, 0, 384)
	if createDestATA {
		// 0: feePayer (W,S), 1: srcATA (W), 2: dstATA (W),
		// 3: destOwner (R), 4: mint (R), 5: Compute (R), 6: System (R), 7: Token (R), 8: AssociatedToken (R)
		msg = append(msg, 1, 0, 6)
		msg = append(msg, short(9)...)
		msg = append(msg, feePayer[:]...)
		msg = append(msg, srcATA...)
		msg = append(msg, dstATA...)
		msg = append(msg, destOwner[:]...)
		msg = append(msg, mint[:]...)
		msg = append(msg, computeKey...)
		msg = append(msg, sysKey...)
		msg = append(msg, tokenKey...)
		msg = append(msg, ataProgKey...)
		msg = append(msg, recentBlockhash[:]...)

		msg = append(msg, short(4)...)
		// ComputeLimit (prog 5)
		msg = append(msg, 5, 0)
		msg = append(msg, short(len(cuData))...)
		msg = append(msg, cuData...)
		// ComputePrice (prog 5)
		msg = append(msg, 5, 0)
		msg = append(msg, short(len(priceData))...)
		msg = append(msg, priceData...)
		// AssociatedToken::CreateIdempotent (prog 8): payer=0, ata=2, owner=3, mint=4, system=6, token=7
		msg = append(msg, 8, 6, 0, 2, 3, 4, 6, 7)
		msg = append(msg, short(1)...)
		msg = append(msg, 1)
		// Token::TransferChecked (prog 7): source=1, mint=4, dest=2, owner=0
		msg = append(msg, 7, 4, 1, 4, 2, 0)
		msg = append(msg, short(len(xferData))...)
		msg = append(msg, xferData...)
	} else {
		// 0: feePayer (W,S), 1: srcATA (W), 2: dstATA (W),
		// 3: mint (R), 4: Compute (R), 5: Token (R)
		msg = append(msg, 1, 0, 3)
		msg = append(msg, short(6)...)
		msg = append(msg, feePayer[:]...)
		msg = append(msg, srcATA...)
		msg = append(msg, dstATA...)
		msg = append(msg, mint[:]...)
		msg = append(msg, computeKey...)
		msg = append(msg, tokenKey...)
		msg = append(msg, recentBlockhash[:]...)

		msg = append(msg, short(3)...)
		// ComputeLimit (prog 4)
		msg = append(msg, 4, 0)
		msg = append(msg, short(len(cuData))...)
		msg = append(msg, cuData...)
		// ComputePrice (prog 4)
		msg = append(msg, 4, 0)
		msg = append(msg, short(len(priceData))...)
		msg = append(msg, priceData...)
		// Token::TransferChecked (prog 5): source=1, mint=3, dest=2, owner=0
		msg = append(msg, 5, 4, 1, 3, 2, 0)
		msg = append(msg, short(len(xferData))...)
		msg = append(msg, xferData...)
	}

	if _, err := ValidateWithdrawalMessage(msg, feePayer); err != nil {
		return nil, err
	}
	return msg, nil
}

// BuildCloseTokenAccountMessage constructs an unsigned legacy Solana message closing an empty
// SPL Token or Token-2022 Associated Token Account (CloseAccount opcode 9) and reclaiming its rent
// lamports (~0.00203928 SOL) to destOwner (which may equal feePayer or target a Vault wallet).
func BuildCloseTokenAccountMessage(
	feePayer, destOwner, mint, recentBlockhash [32]byte,
	tokenProgramID string,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	var zero [32]byte
	if feePayer == zero || destOwner == zero || mint == zero || recentBlockhash == zero {
		return nil, errors.New("fee payer, destination, mint, and blockhash must be non-zero")
	}
	limit, err := validateWithdrawalFeeBudget(cuLimit, cuPriceMicroLamports)
	if err != nil {
		return nil, err
	}
	tokProg := strings.TrimSpace(tokenProgramID)
	if tokProg == "" || tokProg == "spl-token" || tokProg == "spl" {
		tokProg = Token
	} else if tokProg == "token-2022" {
		tokProg = Token2022
	}
	if tokProg != Token && tokProg != Token2022 {
		return nil, fmt.Errorf("unsupported token program %q for CloseAccount", tokenProgramID)
	}

	feePayerB58 := Base58(feePayer[:])
	mintB58 := Base58(mint[:])
	srcATAB58, err := TokenAccountForProgram(feePayerB58, mintB58, tokProg)
	if err != nil {
		return nil, err
	}
	srcATA, err := Key(srcATAB58)
	if err != nil {
		return nil, err
	}
	computeKey, err := Key(Compute)
	if err != nil {
		return nil, err
	}
	tokenKey, err := Key(tokProg)
	if err != nil {
		return nil, err
	}
	sysKey, err := Key(System)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(destOwner[:], computeKey) || bytes.Equal(destOwner[:], tokenKey) || bytes.Equal(destOwner[:], sysKey) {
		return nil, errors.New("rent reclaim destination cannot target a program account")
	}

	cuData := make([]byte, 5)
	cuData[0] = 2
	binary.LittleEndian.PutUint32(cuData[1:], limit)

	priceData := make([]byte, 9)
	priceData[0] = 3
	binary.LittleEndian.PutUint64(priceData[1:], cuPriceMicroLamports)

	closeData := []byte{9} // Token::CloseAccount

	msg := make([]byte, 0, 256)
	ixCount := 2
	if cuPriceMicroLamports > 0 {
		ixCount = 3
	}
	if destOwner == feePayer {
		// 0: feePayer (W,S), 1: srcATA (W), 2: Compute (R), 3: TokenProgram (R)
		msg = append(msg, 1, 0, 2)
		msg = append(msg, short(4)...)
		msg = append(msg, feePayer[:]...)
		msg = append(msg, srcATA...)
		msg = append(msg, computeKey...)
		msg = append(msg, tokenKey...)
		msg = append(msg, recentBlockhash[:]...)

		msg = append(msg, short(ixCount)...)
		msg = append(msg, 2, 0)
		msg = append(msg, short(len(cuData))...)
		msg = append(msg, cuData...)
		if cuPriceMicroLamports > 0 {
			msg = append(msg, 2, 0)
			msg = append(msg, short(len(priceData))...)
			msg = append(msg, priceData...)
		}
		// CloseAccount (prog 3): account=1, destination=0, owner=0
		msg = append(msg, 3, 3, 1, 0, 0)
		msg = append(msg, short(len(closeData))...)
		msg = append(msg, closeData...)
		return msg, nil
	}

	// 0: feePayer (W,S), 1: srcATA (W), 2: destOwner (W), 3: Compute (R), 4: TokenProgram (R)
	msg = append(msg, 1, 0, 2)
	msg = append(msg, short(5)...)
	msg = append(msg, feePayer[:]...)
	msg = append(msg, srcATA...)
	msg = append(msg, destOwner[:]...)
	msg = append(msg, computeKey...)
	msg = append(msg, tokenKey...)
	msg = append(msg, recentBlockhash[:]...)

	msg = append(msg, short(ixCount)...)
	msg = append(msg, 3, 0)
	msg = append(msg, short(len(cuData))...)
	msg = append(msg, cuData...)
	if cuPriceMicroLamports > 0 {
		msg = append(msg, 3, 0)
		msg = append(msg, short(len(priceData))...)
		msg = append(msg, priceData...)
	}
	// CloseAccount (prog 4): account=1, destination=2, owner=0
	msg = append(msg, 4, 3, 1, 2, 0)
	msg = append(msg, short(len(closeData))...)
	msg = append(msg, closeData...)
	return msg, nil
}

// NativeTransferLeg specifies one recipient and lamport amount inside a batched SOL transfer transaction.
type NativeTransferLeg struct {
	Destination [32]byte
	Lamports    uint64
}

// CloseTokenAccountLeg specifies one empty SPL or Token-2022 ATA to close inside a batched rent-reclaim transaction.
type CloseTokenAccountLeg struct {
	Mint           [32]byte
	TokenProgramID string
}

// BuildBatchSolanaTransferMessage packs 1..16 System::Transfer instructions into a single legacy Solana
// message (fits comfortably inside the 1232-byte UDP packet limit), avoiding sequential ErrAmbiguousState
// lockups during cluster dispersals and cutting priority-fee overhead.
func BuildBatchSolanaTransferMessage(
	feePayer, recentBlockhash [32]byte,
	legs []NativeTransferLeg,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	var zero [32]byte
	if feePayer == zero || recentBlockhash == zero {
		return nil, errors.New("fee payer and recent blockhash must be non-zero")
	}
	if len(legs) == 0 || len(legs) > 16 {
		return nil, fmt.Errorf("batch transfer leg count %d out of bounds (1..16)", len(legs))
	}
	if cuLimit == 0 {
		cuLimit = uint32(30_000 + len(legs)*10_000)
	}
	limit, err := validateWithdrawalFeeBudget(cuLimit, cuPriceMicroLamports)
	if err != nil {
		return nil, err
	}
	computeKey, err := Key(Compute)
	if err != nil {
		return nil, err
	}
	sysKey, err := Key(System)
	if err != nil {
		return nil, err
	}

	// Accounts layout:
	// 0: feePayer (W,S)
	// 1..K: deduplicated writable recipients (W)
	// K+1: ComputeBudget (R)
	// K+2: SystemProgram (R)
	destIdx := make(map[[32]byte]byte, len(legs))
	destKeys := make([][32]byte, 0, len(legs))
	for i, leg := range legs {
		if leg.Destination == zero {
			return nil, fmt.Errorf("batch leg %d destination is zero", i)
		}
		if leg.Destination == feePayer {
			return nil, fmt.Errorf("batch leg %d destination cannot equal fee payer", i)
		}
		if leg.Lamports == 0 {
			return nil, fmt.Errorf("batch leg %d lamports must be non-zero", i)
		}
		if bytes.Equal(leg.Destination[:], computeKey) || bytes.Equal(leg.Destination[:], sysKey) {
			return nil, fmt.Errorf("batch leg %d destination cannot target a program account", i)
		}
		if _, ok := destIdx[leg.Destination]; !ok {
			destIdx[leg.Destination] = byte(1 + len(destKeys))
			destKeys = append(destKeys, leg.Destination)
		}
	}

	computeProgIdx := byte(1 + len(destKeys))
	sysProgIdx := byte(2 + len(destKeys))
	acctCount := 3 + len(destKeys)

	cuData := make([]byte, 5)
	cuData[0] = 2
	binary.LittleEndian.PutUint32(cuData[1:], limit)

	priceData := make([]byte, 9)
	priceData[0] = 3
	binary.LittleEndian.PutUint64(priceData[1:], cuPriceMicroLamports)

	ixCount := len(legs) + 1
	if cuPriceMicroLamports > 0 {
		ixCount++
	}

	msg := make([]byte, 0, 128+acctCount*32+len(legs)*18)
	msg = append(msg, 1, 0, 2)
	msg = append(msg, short(acctCount)...)
	msg = append(msg, feePayer[:]...)
	for _, dk := range destKeys {
		msg = append(msg, dk[:]...)
	}
	msg = append(msg, computeKey...)
	msg = append(msg, sysKey...)
	msg = append(msg, recentBlockhash[:]...)

	msg = append(msg, short(ixCount)...)
	msg = append(msg, computeProgIdx, 0)
	msg = append(msg, short(len(cuData))...)
	msg = append(msg, cuData...)
	if cuPriceMicroLamports > 0 {
		msg = append(msg, computeProgIdx, 0)
		msg = append(msg, short(len(priceData))...)
		msg = append(msg, priceData...)
	}
	for _, leg := range legs {
		xferData := make([]byte, 12)
		binary.LittleEndian.PutUint32(xferData[0:4], 2)
		binary.LittleEndian.PutUint64(xferData[4:12], leg.Lamports)
		msg = append(msg, sysProgIdx, 2, 0, destIdx[leg.Destination])
		msg = append(msg, short(len(xferData))...)
		msg = append(msg, xferData...)
	}
	if len(msg)+65 > 1232 {
		return nil, fmt.Errorf("batch transfer message (%d bytes) exceeds Solana packet limit", len(msg))
	}
	return msg, nil
}

// BuildBatchCloseTokenAccountMessage packs 1..16 SPL / Token-2022 CloseAccount (opcode 9) instructions
// into one legacy Solana message reclaiming rent lamports to destOwner (or feePayer when equal).
func BuildBatchCloseTokenAccountMessage(
	feePayer, destOwner, recentBlockhash [32]byte,
	legs []CloseTokenAccountLeg,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	var zero [32]byte
	if feePayer == zero || destOwner == zero || recentBlockhash == zero {
		return nil, errors.New("fee payer, destination, and blockhash must be non-zero")
	}
	if len(legs) == 0 || len(legs) > 16 {
		return nil, fmt.Errorf("batch close leg count %d out of bounds (1..16)", len(legs))
	}
	if cuLimit == 0 {
		cuLimit = uint32(30_000 + len(legs)*15_000)
	}
	limit, err := validateWithdrawalFeeBudget(cuLimit, cuPriceMicroLamports)
	if err != nil {
		return nil, err
	}
	computeKey, err := Key(Compute)
	if err != nil {
		return nil, err
	}
	sysKey, err := Key(System)
	if err != nil {
		return nil, err
	}
	splKey, err := Key(Token)
	if err != nil {
		return nil, err
	}
	t22Key, err := Key(Token2022)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(destOwner[:], computeKey) || bytes.Equal(destOwner[:], sysKey) || bytes.Equal(destOwner[:], splKey) || bytes.Equal(destOwner[:], t22Key) {
		return nil, errors.New("rent reclaim destination cannot target a program account")
	}

	feePayerB58 := Base58(feePayer[:])
	type resolvedClose struct {
		ataIdx  byte
		progStr string
	}
	seenATA := make(map[[32]byte]byte, len(legs))
	ataKeys := make([][32]byte, 0, len(legs))
	resolved := make([]resolvedClose, 0, len(legs))
	usesSPL := false
	usesT22 := false
	for i, leg := range legs {
		if leg.Mint == zero {
			return nil, fmt.Errorf("batch close leg %d mint is zero", i)
		}
		tokProg, pErr := normalizeTokenProgramID(leg.TokenProgramID)
		if pErr != nil {
			return nil, fmt.Errorf("batch close leg %d: %w", i, pErr)
		}
		ataB58, aErr := TokenAccountForProgram(feePayerB58, Base58(leg.Mint[:]), tokProg)
		if aErr != nil {
			return nil, fmt.Errorf("batch close leg %d ATA: %w", i, aErr)
		}
		ataBytes, kErr := Key(ataB58)
		if kErr != nil {
			return nil, kErr
		}
		var ataArr [32]byte
		copy(ataArr[:], ataBytes)
		if _, dup := seenATA[ataArr]; dup {
			continue
		}
		idx := byte(1 + len(ataKeys))
		seenATA[ataArr] = idx
		ataKeys = append(ataKeys, ataArr)
		resolved = append(resolved, resolvedClose{ataIdx: idx, progStr: tokProg})
		if tokProg == Token2022 {
			usesT22 = true
		} else {
			usesSPL = true
		}
	}
	if len(resolved) == 0 {
		return nil, errors.New("no unique token accounts to close")
	}

	// Accounts layout:
	// 0: feePayer (W,S)
	// 1..K: deduplicated writable ATAs (W)
	// optional K+1: destOwner (W) when destOwner != feePayer
	// readonly unsigned: ComputeBudget, optional Token, optional Token2022
	var destAcctIdx byte
	writableCount := 1 + len(ataKeys)
	if destOwner == feePayer {
		destAcctIdx = 0
	} else {
		destAcctIdx = byte(writableCount)
		writableCount++
	}
	roKeys := make([][]byte, 0, 3)
	computeProgIdx := byte(writableCount + len(roKeys))
	roKeys = append(roKeys, computeKey)
	var splProgIdx, t22ProgIdx byte
	if usesSPL {
		splProgIdx = byte(writableCount + len(roKeys))
		roKeys = append(roKeys, splKey)
	}
	if usesT22 {
		t22ProgIdx = byte(writableCount + len(roKeys))
		roKeys = append(roKeys, t22Key)
	}
	acctCount := writableCount + len(roKeys)

	cuData := make([]byte, 5)
	cuData[0] = 2
	binary.LittleEndian.PutUint32(cuData[1:], limit)

	priceData := make([]byte, 9)
	priceData[0] = 3
	binary.LittleEndian.PutUint64(priceData[1:], cuPriceMicroLamports)

	closeData := []byte{9}
	ixCount := len(resolved) + 1
	if cuPriceMicroLamports > 0 {
		ixCount++
	}

	msg := make([]byte, 0, 128+acctCount*32+len(resolved)*8)
	msg = append(msg, 1, 0, byte(len(roKeys)))
	msg = append(msg, short(acctCount)...)
	msg = append(msg, feePayer[:]...)
	for _, ak := range ataKeys {
		msg = append(msg, ak[:]...)
	}
	if destOwner != feePayer {
		msg = append(msg, destOwner[:]...)
	}
	for _, rk := range roKeys {
		msg = append(msg, rk...)
	}
	msg = append(msg, recentBlockhash[:]...)

	msg = append(msg, short(ixCount)...)
	msg = append(msg, computeProgIdx, 0)
	msg = append(msg, short(len(cuData))...)
	msg = append(msg, cuData...)
	if cuPriceMicroLamports > 0 {
		msg = append(msg, computeProgIdx, 0)
		msg = append(msg, short(len(priceData))...)
		msg = append(msg, priceData...)
	}
	for _, rc := range resolved {
		pIdx := splProgIdx
		if rc.progStr == Token2022 {
			pIdx = t22ProgIdx
		}
		// CloseAccount: account=rc.ataIdx, destination=destAcctIdx, owner=0
		msg = append(msg, pIdx, 3, rc.ataIdx, destAcctIdx, 0)
		msg = append(msg, short(len(closeData))...)
		msg = append(msg, closeData...)
	}
	if len(msg)+65 > 1232 {
		return nil, fmt.Errorf("batch close message (%d bytes) exceeds Solana packet limit", len(msg))
	}
	return msg, nil
}

// BurnAndCloseTokenAccountLeg specifies one dust SPL or Token-2022 ATA to burn (BurnChecked opcode 15)
// and immediately close (CloseAccount opcode 9) to reclaim ~0.00203928 SOL rent atomically.
type BurnAndCloseTokenAccountLeg struct {
	Mint           [32]byte
	AmountRaw      uint64
	Decimals       uint8
	TokenProgramID string
}

// BuildBurnAndCloseTokenAccountMessage builds a single-leg atomic BurnChecked + CloseAccount legacy message.
func BuildBurnAndCloseTokenAccountMessage(
	feePayer, destOwner, recentBlockhash, mint [32]byte,
	amountRaw uint64,
	decimals uint8,
	tokenProgramID string,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	return BuildBatchBurnAndCloseTokenAccountMessage(feePayer, destOwner, recentBlockhash, []BurnAndCloseTokenAccountLeg{
		{
			Mint:           mint,
			AmountRaw:      amountRaw,
			Decimals:       decimals,
			TokenProgramID: tokenProgramID,
		},
	}, cuLimit, cuPriceMicroLamports)
}

// BuildBatchBurnAndCloseTokenAccountMessage packs 1..8 atomic (BurnChecked opcode 15 + CloseAccount opcode 9)
// pairs for dust SPL & Token-2022 accounts into a single legacy Solana transaction.
func BuildBatchBurnAndCloseTokenAccountMessage(
	feePayer, destOwner, recentBlockhash [32]byte,
	legs []BurnAndCloseTokenAccountLeg,
	cuLimit uint32,
	cuPriceMicroLamports uint64,
) ([]byte, error) {
	var zero [32]byte
	if feePayer == zero || recentBlockhash == zero {
		return nil, errors.New("fee payer and recent blockhash must be non-zero")
	}
	if destOwner == zero {
		destOwner = feePayer
	}
	if len(legs) == 0 || len(legs) > 8 {
		return nil, fmt.Errorf("batch burn-and-close leg count %d out of bounds (1..8)", len(legs))
	}
	if cuLimit == 0 {
		cuLimit = uint32(25_000 + len(legs)*22_000)
	}
	limit, err := validateWithdrawalFeeBudget(cuLimit, cuPriceMicroLamports)
	if err != nil {
		return nil, err
	}
	computeKey, err := Key(Compute)
	if err != nil {
		return nil, err
	}
	sysKey, err := Key(System)
	if err != nil {
		return nil, err
	}
	splKey, err := Key(Token)
	if err != nil {
		return nil, err
	}
	t22Key, err := Key(Token2022)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(destOwner[:], computeKey) || bytes.Equal(destOwner[:], splKey) || bytes.Equal(destOwner[:], t22Key) || bytes.Equal(destOwner[:], sysKey) {
		return nil, errors.New("rent reclaim destination cannot target a program account")
	}

	feePayerB58 := Base58(feePayer[:])
	type resolvedBurnLeg struct {
		ataIdx    byte
		mintIdx   byte
		amountRaw uint64
		decimals  uint8
		progStr   string
	}
	writableKeys := make([][32]byte, 0, len(legs)*2+1)
	writableIdx := make(map[[32]byte]byte, len(legs)*2+1)
	addWritable := func(k [32]byte) byte {
		if idx, ok := writableIdx[k]; ok {
			return idx
		}
		idx := byte(1 + len(writableKeys))
		writableIdx[k] = idx
		writableKeys = append(writableKeys, k)
		return idx
	}

	resolved := make([]resolvedBurnLeg, 0, len(legs))
	seenATA := make(map[[32]byte]bool, len(legs))
	useSPL := false
	useT22 := false
	for i, leg := range legs {
		if leg.Mint == zero {
			return nil, fmt.Errorf("burn leg %d mint is zero", i)
		}
		if leg.AmountRaw == 0 {
			return nil, fmt.Errorf("burn leg %d amountRaw must be positive", i)
		}
		if leg.Decimals > 18 {
			return nil, fmt.Errorf("burn leg %d decimals out of bounds", i)
		}
		prog, pErr := normalizeTokenProgramID(leg.TokenProgramID)
		if pErr != nil {
			return nil, fmt.Errorf("burn leg %d: %w", i, pErr)
		}
		ataB58, aErr := TokenAccountForProgram(feePayerB58, Base58(leg.Mint[:]), prog)
		if aErr != nil {
			return nil, fmt.Errorf("burn leg %d derive ATA: %w", i, aErr)
		}
		ataRaw, kErr := Key(ataB58)
		if kErr != nil {
			return nil, kErr
		}
		var ataKey [32]byte
		copy(ataKey[:], ataRaw)
		if seenATA[ataKey] {
			continue
		}
		seenATA[ataKey] = true
		if prog == Token2022 {
			useT22 = true
		} else {
			useSPL = true
		}
		resolved = append(resolved, resolvedBurnLeg{
			ataIdx:    addWritable(ataKey),
			mintIdx:   addWritable(leg.Mint),
			amountRaw: leg.AmountRaw,
			decimals:  leg.Decimals,
			progStr:   prog,
		})
	}
	if len(resolved) == 0 {
		return nil, errors.New("at least one burn-and-close leg is required")
	}

	var destAcctIdx byte
	if destOwner == feePayer {
		destAcctIdx = 0
	} else {
		destAcctIdx = addWritable(destOwner)
	}

	roKeys := [][]byte{computeKey}
	computeProgIdx := byte(1 + len(writableKeys))
	var splProgIdx, t22ProgIdx byte
	if useSPL {
		splProgIdx = byte(1 + len(writableKeys) + len(roKeys))
		roKeys = append(roKeys, splKey)
	}
	if useT22 {
		t22ProgIdx = byte(1 + len(writableKeys) + len(roKeys))
		roKeys = append(roKeys, t22Key)
	}
	acctCount := 1 + len(writableKeys) + len(roKeys)

	cuData := make([]byte, 5)
	cuData[0] = 2
	binary.LittleEndian.PutUint32(cuData[1:], limit)

	priceData := make([]byte, 9)
	priceData[0] = 3
	binary.LittleEndian.PutUint64(priceData[1:], cuPriceMicroLamports)

	closeData := []byte{9}
	ixCount := len(resolved)*2 + 1
	if cuPriceMicroLamports > 0 {
		ixCount++
	}

	msg := make([]byte, 0, 128+acctCount*32+len(resolved)*24)
	msg = append(msg, 1, 0, byte(len(roKeys)))
	msg = append(msg, short(acctCount)...)
	msg = append(msg, feePayer[:]...)
	for _, wk := range writableKeys {
		msg = append(msg, wk[:]...)
	}
	for _, rk := range roKeys {
		msg = append(msg, rk...)
	}
	msg = append(msg, recentBlockhash[:]...)

	msg = append(msg, short(ixCount)...)
	msg = append(msg, computeProgIdx, 0)
	msg = append(msg, short(len(cuData))...)
	msg = append(msg, cuData...)
	if cuPriceMicroLamports > 0 {
		msg = append(msg, computeProgIdx, 0)
		msg = append(msg, short(len(priceData))...)
		msg = append(msg, priceData...)
	}
	for _, rc := range resolved {
		pIdx := splProgIdx
		if rc.progStr == Token2022 {
			pIdx = t22ProgIdx
		}
		// 1. Token::BurnChecked (opcode 15): [account(W), mint(W), owner(S)]
		burnData := make([]byte, 10)
		burnData[0] = 15
		binary.LittleEndian.PutUint64(burnData[1:9], rc.amountRaw)
		burnData[9] = rc.decimals
		msg = append(msg, pIdx, 3, rc.ataIdx, rc.mintIdx, 0)
		msg = append(msg, short(len(burnData))...)
		msg = append(msg, burnData...)
		// 2. Token::CloseAccount (opcode 9): [account(W), destination(W), owner(S)]
		msg = append(msg, pIdx, 3, rc.ataIdx, destAcctIdx, 0)
		msg = append(msg, short(len(closeData))...)
		msg = append(msg, closeData...)
	}
	if len(msg)+65 > 1232 {
		return nil, fmt.Errorf("batch burn-and-close message (%d bytes) exceeds Solana packet limit", len(msg))
	}
	return msg, nil
}

// ValidateWithdrawalMessage strictly verifies a legacy withdrawal message contains only
// ComputeBudget, AssociatedToken CreateIdempotent, and a single SOL or SPL/Token-2022 TransferChecked.
func ValidateWithdrawalMessage(messageBytes []byte, expectedFeePayer [32]byte) (*ParsedWithdrawal, error) {
	if len(messageBytes) < 3+1+64+32+1 || len(messageBytes)+65 > 1232 {
		return nil, errors.New("withdrawal message length out of bounds")
	}
	if (messageBytes[0] & 0x80) != 0 {
		return nil, errors.New("withdrawal message must be legacy transaction format")
	}
	numReq := int(messageBytes[0])
	numROSigned := int(messageBytes[1])
	numROUnsigned := int(messageBytes[2])
	if numReq != 1 || numROSigned != 0 {
		return nil, errors.New("withdrawal message must require exactly one writable fee-payer signer")
	}
	pos := 3
	accountCount, n, err := decodeShort(messageBytes[pos:])
	if err != nil {
		return nil, err
	}
	pos += n
	if accountCount < 2 || accountCount > 16 || numROUnsigned > accountCount-numReq {
		return nil, errors.New("withdrawal account header out of bounds")
	}
	if pos+accountCount*32+32+1 > len(messageBytes) {
		return nil, errors.New("truncated withdrawal accounts or blockhash")
	}
	accounts := make([][32]byte, accountCount)
	for i := 0; i < accountCount; i++ {
		copy(accounts[i][:], messageBytes[pos:pos+32])
		pos += 32
	}
	if accounts[0] != expectedFeePayer {
		return nil, errors.New("withdrawal message fee payer mismatch")
	}
	var zeroHash [32]byte
	if bytes.Equal(messageBytes[pos:pos+32], zeroHash[:]) {
		return nil, errors.New("non-zero recent blockhash required")
	}
	pos += 32

	ixCount, n, err := decodeShort(messageBytes[pos:])
	if err != nil {
		return nil, err
	}
	pos += n
	if ixCount < 1 || ixCount > 6 {
		return nil, errors.New("withdrawal instruction count out of bounds")
	}

	var parsed *ParsedWithdrawal
	for i := 0; i < ixCount; i++ {
		if pos >= len(messageBytes) {
			return nil, errors.New("truncated withdrawal instruction")
		}
		progIdx := int(messageBytes[pos])
		pos++
		if progIdx < numReq || progIdx >= accountCount {
			return nil, errors.New("withdrawal instruction program index invalid")
		}
		progID := Base58(accounts[progIdx][:])
		acctIdxCount, n, err := decodeShort(messageBytes[pos:])
		if err != nil {
			return nil, err
		}
		pos += n
		if acctIdxCount > 12 || pos+acctIdxCount > len(messageBytes) {
			return nil, errors.New("truncated withdrawal instruction accounts")
		}
		acctIdxs := make([]int, acctIdxCount)
		for j := 0; j < acctIdxCount; j++ {
			idx := int(messageBytes[pos+j])
			if idx >= accountCount {
				return nil, errors.New("withdrawal instruction account index out of range")
			}
			acctIdxs[j] = idx
		}
		pos += acctIdxCount
		dataLen, n, err := decodeShort(messageBytes[pos:])
		if err != nil {
			return nil, err
		}
		pos += n
		if dataLen > 64 || pos+dataLen > len(messageBytes) {
			return nil, errors.New("truncated withdrawal instruction data")
		}
		data := messageBytes[pos : pos+dataLen]
		pos += dataLen

		switch progID {
		case Compute:
			if len(acctIdxs) != 0 || (len(data) != 5 && len(data) != 9) {
				return nil, errors.New("unsupported ComputeBudget instruction in withdrawal")
			}
		case AssociatedToken:
			if len(data) != 1 || data[0] != 1 || len(acctIdxs) != 6 || acctIdxs[0] != 0 {
				return nil, errors.New("only AssociatedToken CreateIdempotent allowed in withdrawal")
			}
		case System:
			if len(data) != 12 || binary.LittleEndian.Uint32(data[0:4]) != 2 || len(acctIdxs) != 2 || acctIdxs[0] != 0 || acctIdxs[1] == 0 {
				return nil, errors.New("only System::Transfer allowed in withdrawal")
			}
			lamports := binary.LittleEndian.Uint64(data[4:12])
			if lamports == 0 {
				return nil, errors.New("withdrawal lamports must be non-zero")
			}
			if parsed != nil {
				return nil, errors.New("multiple transfer instructions denied in withdrawal")
			}
			parsed = &ParsedWithdrawal{
				Kind:        "sol",
				Destination: Base58(accounts[acctIdxs[1]][:]),
				Amount:      lamports,
			}
		case Token, Token2022:
			if len(data) != 10 || data[0] != 12 || len(acctIdxs) != 4 || acctIdxs[3] != 0 {
				return nil, errors.New("only SPL Token TransferChecked allowed in withdrawal")
			}
			amount := binary.LittleEndian.Uint64(data[1:9])
			decimals := data[9]
			if amount == 0 || decimals > 18 {
				return nil, errors.New("invalid SPL withdrawal amount or decimals")
			}
			if parsed != nil {
				return nil, errors.New("multiple transfer instructions denied in withdrawal")
			}
			parsed = &ParsedWithdrawal{
				Kind:        "spl",
				Destination: Base58(accounts[acctIdxs[2]][:]),
				Mint:        Base58(accounts[acctIdxs[1]][:]),
				Amount:      amount,
				Decimals:    decimals,
			}
		default:
			return nil, errors.New("program not permitted in withdrawal message")
		}
	}
	if pos != len(messageBytes) {
		return nil, errors.New("unexpected trailing bytes in withdrawal message")
	}
	if parsed == nil {
		return nil, errors.New("withdrawal message missing transfer instruction")
	}
	return parsed, nil
}
