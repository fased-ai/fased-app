package onchain

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// RouteV2 puts amount/slippage before the opaque route plan. Never tail-parse
// legacy Route data: its variable-length enum could alias the reviewed amounts.
var routeV2 = [8]byte{187, 100, 250, 204, 49, 196, 175, 20}
var sharedRouteV2 = [8]byte{209, 152, 83, 147, 124, 254, 216, 233}

func validateAddressLookupTables(tables []AddressLookupTable) error {
	if len(tables) > 12 {
		return errors.New("address lookup table count exceeds bound")
	}
	seen := make(map[string]bool, len(tables))
	for _, tbl := range tables {
		if _, e := Key(tbl.AccountKey); e != nil {
			return e
		}
		if seen[tbl.AccountKey] {
			return errors.New("duplicate address lookup table")
		}
		seen[tbl.AccountKey] = true
		if len(tbl.Addresses) > 256 {
			return errors.New("address lookup table exceeds 256 entries")
		}
		for _, addr := range tbl.Addresses {
			if _, e := Key(addr); e != nil {
				return e
			}
		}
	}
	return nil
}

func ValidateInstructions(q Quote) error {
	if e := validateAddressLookupTables(q.AddressLookupTables); e != nil {
		return e
	}
	maxIxs := 4
	if q.WrapAndUnwrapSol {
		if q.InputMint != SOL && q.OutputMint != SOL {
			return errors.New("wrapAndUnwrapSol requires native SOL input or output")
		}
		maxIxs = 6
	}
	if len(q.Instructions) < 1 || len(q.Instructions) > maxIxs {
		return errors.New("unsupported swap instruction count")
	}
	sourceToken, e := TokenAccount(q.Owner, q.InputMint)
	if e != nil {
		return e
	}
	destToken, e := TokenAccount(q.Owner, q.OutputMint)
	if e != nil {
		return e
	}
	wsolATA, e := TokenAccount(q.Owner, SOL)
	if e != nil {
		return e
	}
	amount, e := Uint(q.Amount)
	if e != nil {
		return e
	}
	out, e := Uint(q.Output)
	if e != nil {
		return e
	}
	swaps := 0
	setup := map[string]bool{}
	systemTransfers := 0
	mevTips := 0
	syncNatives := 0
	closes := 0
	hasTrailingTip := len(q.Instructions) >= 2 && isValidatedMEVTipInstruction(q.Instructions[len(q.Instructions)-1], q.Owner)
	swapTailEnd := len(q.Instructions) - 1
	if hasTrailingTip {
		swapTailEnd = len(q.Instructions) - 2
	}
	for i, ix := range q.Instructions {
		data, e := base64.StdEncoding.Strict().DecodeString(ix.Data)
		if e != nil || len(data) > 1024 || len(ix.Accounts) > 64 {
			return errors.New("invalid swap instruction")
		}
		for _, a := range ix.Accounts {
			if _, e := Key(a.Pubkey); e != nil {
				return e
			}
			if a.IsSigner && a.Pubkey != q.Owner {
				return errors.New("additional swap signer denied")
			}
		}
		switch ix.ProgramID {
		case AssociatedToken:
			if swaps != 0 || len(data) != 1 || data[0] != 1 || len(ix.Accounts) != 6 {
				return errors.New("only pre-swap idempotent token setup is supported")
			}
			a := ix.Accounts
			mint := a[3].Pubkey
			tokProg := a[5].Pubkey
			if !IsTokenProgram(tokProg) || (mint == SOL && tokProg != Token) {
				return errors.New("token setup differs from wallet/mints")
			}
			ata, e := TokenAccountForProgram(q.Owner, mint, tokProg)
			if e != nil || (mint != q.InputMint && mint != q.OutputMint) || a[0].Pubkey != q.Owner || !a[0].IsSigner || !a[0].IsWritable || a[1].Pubkey != ata || !a[1].IsWritable || a[2].Pubkey != q.Owner || a[4].Pubkey != System || setup[ata] {
				return errors.New("token setup differs from wallet/mints")
			}
			setup[ata] = true
		case System:
			if swaps == 1 && i == len(q.Instructions)-1 && mevTips == 0 && isValidatedMEVTipInstruction(ix, q.Owner) {
				mevTips++
				continue
			}
			if !q.WrapAndUnwrapSol || q.InputMint != SOL || swaps != 0 || systemTransfers != 0 || len(data) != 12 || binary.LittleEndian.Uint32(data[:4]) != 2 || binary.LittleEndian.Uint64(data[4:12]) != amount || len(ix.Accounts) != 2 {
				return errors.New("unsupported system setup instruction")
			}
			a := ix.Accounts
			if a[0].Pubkey != q.Owner || !a[0].IsSigner || !a[0].IsWritable || a[1].Pubkey != wsolATA || !a[1].IsWritable || a[1].IsSigner {
				return errors.New("native SOL wrap transfer differs from wallet/wSOL ATA")
			}
			systemTransfers++
		case Token:
			if !q.WrapAndUnwrapSol {
				return errors.New("token program instruction requires wrapAndUnwrapSol")
			}
			if swaps == 0 {
				if q.InputMint != SOL || syncNatives != 0 || len(data) != 1 || data[0] != 17 || len(ix.Accounts) != 1 || ix.Accounts[0].Pubkey != wsolATA || !ix.Accounts[0].IsWritable || ix.Accounts[0].IsSigner {
					return errors.New("invalid wSOL sync instruction")
				}
				syncNatives++
			} else {
				if closes != 0 || i != swapTailEnd || len(data) != 1 || data[0] != 9 || len(ix.Accounts) != 3 {
					return errors.New("invalid post-swap token close instruction")
				}
				a := ix.Accounts
				if a[0].Pubkey != wsolATA || !a[0].IsWritable || a[0].IsSigner || a[1].Pubkey != q.Owner || !a[1].IsWritable || a[2].Pubkey != q.Owner || !a[2].IsSigner {
					return errors.New("wSOL close recipient or authority differs from wallet")
				}
				closes++
			}
		case Jupiter:
			atEnd := i == swapTailEnd || (q.WrapAndUnwrapSol && i == swapTailEnd-1)
			if swaps != 0 || !atEnd || len(data) < 38 {
				return errors.New("one final Jupiter RouteV2 required")
			}
			swaps++
			offset := 8
			shared := bytes.Equal(data[:8], sharedRouteV2[:])
			if shared {
				offset++
			} else if !bytes.Equal(data[:8], routeV2[:]) {
				return errors.New("unsupported Jupiter route variant")
			}
			if q.PlatformFeeBPS > MaxSolanaPlatformFeeBps {
				return errors.New("Jupiter platformFeeBps exceeds maximum safety ceiling")
			}
			if len(data) < offset+26 || binary.LittleEndian.Uint64(data[offset:]) != amount || binary.LittleEndian.Uint64(data[offset+8:]) != out || binary.LittleEndian.Uint16(data[offset+16:]) != q.SlippageBPS || binary.LittleEndian.Uint16(data[offset+18:]) != q.PlatformFeeBPS || binary.LittleEndian.Uint16(data[offset+20:]) != 0 {
				return errors.New("Jupiter amount, slippage or fees differ from review")
			}
			steps := binary.LittleEndian.Uint32(data[offset+22:])
			if steps < 1 || steps > 16 || len(data) < offset+26+int(steps)*5 {
				return errors.New("invalid Jupiter route plan")
			}
			verifyFeeAccount := func(inProg, outProg string) (string, error) {
				if q.PlatformFeeBPS == 0 {
					return Jupiter, nil
				}
				if strings.TrimSpace(q.FeeOwner) == "" || strings.TrimSpace(q.FeeAccount) == "" {
					return "", errors.New("Jupiter platform fee requires pinned feeOwner and feeAccount")
				}
				outATA, eOut := TokenAccountForProgram(q.FeeOwner, q.OutputMint, outProg)
				inATA, eIn := TokenAccountForProgram(q.FeeOwner, q.InputMint, inProg)
				if (eOut == nil && q.FeeAccount == outATA) || (eIn == nil && q.FeeAccount == inATA) {
					return q.FeeAccount, nil
				}
				return "", errors.New("Jupiter feeAccount does not match pinned feeOwner ATA for swap pair")
			}
			a := ix.Accounts
			coreEnd := 10
			if !shared {
				if len(a) < 10 {
					return errors.New("Jupiter token/wallet account binding differs")
				}
				inProg, outProg := a[5].Pubkey, a[6].Pubkey
				if !IsTokenProgram(inProg) || !IsTokenProgram(outProg) || (q.InputMint == SOL && inProg != Token) || (q.OutputMint == SOL && outProg != Token) {
					return errors.New("Jupiter token/wallet account binding differs")
				}
				expectedFeeAcct, fErr := verifyFeeAccount(inProg, outProg)
				if fErr != nil {
					return fErr
				}
				source := sourceToken
				if inProg != Token {
					source, e = TokenAccountForProgram(q.Owner, q.InputMint, inProg)
					if e != nil {
						return e
					}
				}
				dest := destToken
				if outProg != Token {
					dest, e = TokenAccountForProgram(q.Owner, q.OutputMint, outProg)
					if e != nil {
						return e
					}
				}
				if a[0].Pubkey != q.Owner || !a[0].IsSigner || a[1].Pubkey != source || !a[1].IsWritable || a[2].Pubkey != dest || !a[2].IsWritable || a[3].Pubkey != q.InputMint || a[4].Pubkey != q.OutputMint || a[7].Pubkey != expectedFeeAcct || a[7].IsSigner || a[8].Pubkey != EventAuthority || a[9].Pubkey != Jupiter {
					return errors.New("Jupiter token/wallet account binding differs")
				}
			} else {
				if len(a) < 12 {
					return errors.New("Jupiter shared-account binding differs")
				}
				inProg, outProg := a[8].Pubkey, a[9].Pubkey
				if !IsTokenProgram(inProg) || !IsTokenProgram(outProg) || (q.InputMint == SOL && inProg != Token) || (q.OutputMint == SOL && outProg != Token) {
					return errors.New("Jupiter shared-account binding differs")
				}
				expectedFeeAcct, fErr := verifyFeeAccount(inProg, outProg)
				if fErr != nil {
					return fErr
				}
				progAuth, e := JupiterProgramAuthority(data[8])
				if e != nil {
					return e
				}
				source, e := TokenAccountForProgram(q.Owner, q.InputMint, inProg)
				if e != nil {
					return e
				}
				dest, e := TokenAccountForProgram(q.Owner, q.OutputMint, outProg)
				if e != nil {
					return e
				}
				progSource, e := TokenAccountForProgram(progAuth, q.InputMint, inProg)
				if e != nil {
					return e
				}
				progDest, e := TokenAccountForProgram(progAuth, q.OutputMint, outProg)
				if e != nil {
					return e
				}
				if a[0].Pubkey != progAuth || a[0].IsSigner || a[0].IsWritable ||
					a[1].Pubkey != q.Owner || !a[1].IsSigner ||
					a[2].Pubkey != source || !a[2].IsWritable || a[2].IsSigner ||
					a[3].Pubkey != progSource || !a[3].IsWritable || a[3].IsSigner ||
					a[4].Pubkey != progDest || !a[4].IsWritable || a[4].IsSigner ||
					a[5].Pubkey != dest || !a[5].IsWritable || a[5].IsSigner ||
					a[6].Pubkey != q.InputMint || a[6].IsSigner ||
					a[7].Pubkey != q.OutputMint || a[7].IsSigner ||
					a[8].IsSigner || a[9].IsSigner {
					return errors.New("Jupiter shared-account binding differs")
				}
				if q.PlatformFeeBPS == 0 && a[10].Pubkey == EventAuthority && a[11].Pubkey == Jupiter {
					coreEnd = 12
				} else if len(a) >= 13 && a[10].Pubkey == expectedFeeAcct && !a[10].IsSigner && a[11].Pubkey == EventAuthority && a[12].Pubkey == Jupiter {
					coreEnd = 13
				} else {
					return errors.New("Jupiter shared-account tail binding differs")
				}
			}
			// Guard remaining_accounts: never allow q.Owner to be marked writable/signer
			// or extra unvalidated token authorities inside AMM pool accounts.
			for j := coreEnd; j < len(a); j++ {
				if a[j].Pubkey == q.Owner && (a[j].IsWritable || a[j].IsSigner) {
					return errors.New("Jupiter remaining accounts may not mark wallet owner writable or signer")
				}
			}
		default:
			return errors.New("unapproved swap instruction program")
		}
	}
	if swaps != 1 {
		return errors.New("Jupiter swap instruction missing")
	}
	return nil
}

func short(n int) []byte {
	out := []byte{}
	for {
		b := byte(n & 127)
		n >>= 7
		if n != 0 {
			b |= 128
		}
		out = append(out, b)
		if n == 0 {
			return out
		}
	}
}

// Message constructs a Solana v0 message from validated instructions and
// review-bound AddressLookupTables. We never sign externally serialized messages.
func Message(q Quote) ([]byte, error) {
	if e := ValidateInstructions(q); e != nil {
		return nil, e
	}
	owner, e := Key(q.Owner)
	if e != nil {
		return nil, e
	}
	block, e := Key(q.Blockhash)
	if e != nil {
		return nil, e
	}
	if q.MaxFeeLamports < 5000 || q.MaxFeeLamports > 5_000_000 {
		return nil, errors.New("invalid fee cap")
	}
	cuLimit := uint32(400_000)
	if q.ComputeUnits > 0 {
		if q.ComputeUnits < 50_000 || q.ComputeUnits > 1_400_000 {
			return nil, errors.New("compute unit limit outside supported bounds")
		}
		cuLimit = q.ComputeUnits
	}
	maxMicro := (q.MaxFeeLamports - 5000) * 1_000_000 / uint64(cuLimit)
	var microPrice uint64
	if q.ComputeUnits > 0 || q.PriorityFeeMicroLamports > 0 {
		if q.PriorityFeeMicroLamports > maxMicro {
			return nil, errors.New("priority fee exceeds max fee cap")
		}
		microPrice = q.PriorityFeeMicroLamports
	} else {
		microPrice = maxMicro
	}
	cu := make([]byte, 5)
	cu[0] = 2
	binary.LittleEndian.PutUint32(cu[1:], cuLimit)
	price := make([]byte, 9)
	price[0] = 3
	binary.LittleEndian.PutUint64(price[1:], microPrice)
	ixs := append([]Instruction{{Compute, nil, base64.StdEncoding.EncodeToString(cu)}, {Compute, nil, base64.StdEncoding.EncodeToString(price)}}, q.Instructions...)
	flags := map[string]bool{q.Owner: true}
	for _, ix := range ixs {
		if _, e := Key(ix.ProgramID); e != nil {
			return nil, e
		}
		if _, ok := flags[ix.ProgramID]; !ok {
			flags[ix.ProgramID] = false
		}
		for _, a := range ix.Accounts {
			flags[a.Pubkey] = flags[a.Pubkey] || a.IsWritable
		}
	}

	pinned := map[string]bool{
		q.Owner:         true,
		System:          true,
		Token:           true,
		Token2022:       true,
		AssociatedToken: true,
		Compute:         true,
		EventAuthority:  true,
		Jupiter:         true,
		q.InputMint:     true,
		q.OutputMint:    true,
	}
	for _, ix := range ixs {
		pinned[ix.ProgramID] = true
		if ix.ProgramID == Jupiter {
			// Pin all core Jupiter swap accounts (10 for RouteV2 [0..9],
			// 12 or 13 for SharedAccountsRouteV2 including EventAuthority and Program)
			// so none can EVER be substituted via a v0 Address Lookup Table while
			// keeping DEX pool remaining_accounts ALT-eligible.
			coreCount := 10
			if rawIx, dErr := base64.StdEncoding.Strict().DecodeString(ix.Data); dErr == nil && len(rawIx) >= 8 && bytes.Equal(rawIx[:8], sharedRouteV2[:]) {
				coreCount = 12
				if len(ix.Accounts) >= 13 && ix.Accounts[10].Pubkey == Jupiter && ix.Accounts[11].Pubkey == EventAuthority && ix.Accounts[12].Pubkey == Jupiter {
					coreCount = 13
				}
			}
			limit := min(len(ix.Accounts), coreCount)
			for i := 0; i < limit; i++ {
				pinned[ix.Accounts[i].Pubkey] = true
			}
		}
	}
	if src, srcErr := TokenAccount(q.Owner, q.InputMint); srcErr == nil {
		pinned[src] = true
	}
	if dst, dstErr := TokenAccount(q.Owner, q.OutputMint); dstErr == nil {
		pinned[dst] = true
	}
	if src22, srcErr := TokenAccountForProgram(q.Owner, q.InputMint, Token2022); srcErr == nil {
		pinned[src22] = true
	}
	if dst22, dstErr := TokenAccountForProgram(q.Owner, q.OutputMint, Token2022); dstErr == nil {
		pinned[dst22] = true
	}

	type resolvedLookup struct {
		accountKey   string
		writable     []byte
		writableKeys []string
		readonly     []byte
		readonlyKeys []string
	}
	assigned := map[string]bool{}
	usedLookups := make([]resolvedLookup, 0, len(q.AddressLookupTables))
	for _, tbl := range q.AddressLookupTables {
		entry := resolvedLookup{accountKey: tbl.AccountKey}
		for pos, addr := range tbl.Addresses {
			if _, used := flags[addr]; !used || pinned[addr] || assigned[addr] {
				continue
			}
			assigned[addr] = true
			if flags[addr] {
				entry.writable = append(entry.writable, byte(pos))
				entry.writableKeys = append(entry.writableKeys, addr)
			} else {
				entry.readonly = append(entry.readonly, byte(pos))
				entry.readonlyKeys = append(entry.readonlyKeys, addr)
			}
		}
		if len(entry.writable) > 0 || len(entry.readonly) > 0 {
			usedLookups = append(usedLookups, entry)
		}
	}

	keys := []string{q.Owner}
	rest := []string{}
	for k := range flags {
		if k != q.Owner && !assigned[k] {
			rest = append(rest, k)
		}
	}
	sort.Slice(rest, func(i, j int) bool {
		if flags[rest[i]] != flags[rest[j]] {
			return flags[rest[i]]
		}
		return rest[i] < rest[j]
	})
	keys = append(keys, rest...)
	if len(keys) > 48 {
		return nil, errors.New("route exceeds supported inline account limit")
	}
	readonly := 0
	indexes := map[string]byte{}
	for i, k := range keys {
		indexes[k] = byte(i)
		if !flags[k] {
			readonly++
		}
	}
	nextIdx := len(keys)
	for _, u := range usedLookups {
		for _, k := range u.writableKeys {
			if nextIdx >= 255 {
				return nil, errors.New("route exceeds maximum transaction accounts")
			}
			indexes[k] = byte(nextIdx)
			nextIdx++
		}
	}
	for _, u := range usedLookups {
		for _, k := range u.readonlyKeys {
			if nextIdx >= 255 {
				return nil, errors.New("route exceeds maximum transaction accounts")
			}
			indexes[k] = byte(nextIdx)
			nextIdx++
		}
	}
	message := []byte{0x80, 1, 0, byte(readonly)}
	message = append(message, short(len(keys))...)
	message = append(message, owner...)
	for _, k := range keys[1:] {
		b, _ := Key(k)
		message = append(message, b...)
	}
	message = append(message, block...)
	message = append(message, short(len(ixs))...)
	for _, ix := range ixs {
		message = append(message, indexes[ix.ProgramID])
		message = append(message, short(len(ix.Accounts))...)
		for _, a := range ix.Accounts {
			message = append(message, indexes[a.Pubkey])
		}
		data, _ := base64.StdEncoding.DecodeString(ix.Data)
		message = append(message, short(len(data))...)
		message = append(message, data...)
	}
	message = append(message, short(len(usedLookups))...)
	for _, u := range usedLookups {
		tk, _ := Key(u.accountKey)
		message = append(message, tk...)
		message = append(message, short(len(u.writable))...)
		message = append(message, u.writable...)
		message = append(message, short(len(u.readonly))...)
		message = append(message, u.readonly...)
	}
	if len(message)+65 > 1232 {
		return nil, errors.New("route exceeds supported transaction size")
	}
	return message, nil
}
func Unsigned(q Quote) ([]byte, error) {
	m, e := Message(q)
	if e != nil {
		return nil, e
	}
	return append(append([]byte{1}, make([]byte, 64)...), m...), nil
}
func Signed(q Quote, signature []byte) ([]byte, error) {
	m, e := Message(q)
	if e != nil {
		return nil, e
	}
	owner, e := Key(q.Owner)
	if e != nil || len(signature) != 64 || !ed25519.Verify(owner, m, signature) {
		return nil, errors.New("swap signature verification failed")
	}
	return append(append([]byte{1}, signature...), m...), nil
}

// AddressLookupTableRef captures an external v0 transaction's referenced ALT key plus the exact
// writable and readonly table indices it pulls into the message's dynamic account list.
type AddressLookupTableRef struct {
	AccountKey      string
	WritableIndexes []uint8
	ReadonlyIndexes []uint8
}

// ValidatedSolanaPacket carries a wire-validated Solana message plus its invoked
// program IDs and referenced v0 Address Lookup Table account keys and index refs.
type ValidatedSolanaPacket struct {
	Message                []byte
	Programs               []string
	AddressLookupTables    []string
	AddressLookupTableRefs []AddressLookupTableRef
	RequiredSignatures     int
}

// Canonical Anchor 8-byte discriminators (sha256("global:<name>")[:8]) for Jupiter Trigger V1
// (Limit Order V2) and Jupiter Recurring/DCA V1 instructions.
var (
	DiscJupiterTriggerInitOrder      = [8]byte{0x85, 0x6e, 0x4a, 0xaf, 0x70, 0x9f, 0xf5, 0x9f}
	DiscJupiterTriggerCancelOrder    = [8]byte{0x5f, 0x81, 0xed, 0xf0, 0x08, 0x31, 0xdf, 0x84}
	DiscJupiterTriggerCancelOrders   = [8]byte{0xee, 0xe1, 0x5f, 0x9e, 0xe3, 0x67, 0x08, 0xc2}
	DiscJupiterRecurringOpenDCA      = [8]byte{0x24, 0x41, 0xb9, 0x36, 0x01, 0xd2, 0x64, 0xa3}
	DiscJupiterRecurringOpenDCAV2    = [8]byte{0x8e, 0x77, 0x2b, 0x6d, 0xa2, 0x34, 0x0b, 0xb1}
	DiscJupiterRecurringCloseDCA     = [8]byte{0x16, 0x07, 0x21, 0x62, 0xa8, 0xb7, 0x22, 0xf3}
	DiscJupiterRecurringEndAndClose  = [8]byte{0x53, 0x7d, 0xa6, 0x45, 0xf7, 0xfc, 0x67, 0x85}
	DiscJupiterRecurringWithdraw     = [8]byte{0xb7, 0x12, 0x46, 0x9c, 0x94, 0x6d, 0xa1, 0x22}
)

// JupiterAuxSpec binds a reviewed Jupiter Trigger V1 or Recurring/DCA V1 order's policy intent
// (owner, mints, input cap, output floor, create vs cancel) to the raw Solana wire bytes.
type JupiterAuxSpec struct {
	ExpectedOwner [32]byte
	InputMint     string
	OutputMint    string
	MaxInputRaw   uint64
	MinOutputRaw  uint64
	IsCancel      bool
	EnforceCaps   bool
}

// validateAuxSolanaInstruction inspects System, Token, Token2022, and AssociatedToken instructions
// inside externally-supplied Jupiter Trigger V1 or Solana DeFi transactions so a malicious upstream
// cannot smuggle arbitrary System::Transfer drains, Token::Transfer drains, Approve delegations,
// Burn instructions, SetAuthority takeovers, ATA rent griefing, or ALT-obscured account mutations.
func validateAuxSolanaInstruction(progID string, ixAccounts []byte, ixData []byte, staticAccounts [][32]byte, expectedOwner [32]byte) error {
	var totalCreate uint64
	return validateAuxSolanaInstructionWithBudget(progID, ixAccounts, ixData, staticAccounts, expectedOwner, true, 0, &totalCreate)
}

func validateAuxSolanaInstructionWithBudget(
	progID string,
	ixAccounts []byte,
	ixData []byte,
	staticAccounts [][32]byte,
	expectedOwner [32]byte,
	allowWrap bool,
	maxWrapLamports uint64,
	totalCreateLamports *uint64,
) error {
	const maxTotalCreateLamports = uint64(100_000_000) // 0.1 SOL total rent budget across tx
	lookupAcct := func(pos int) ([32]byte, bool) {
		if pos < 0 || pos >= len(ixAccounts) {
			return [32]byte{}, false
		}
		idx := int(ixAccounts[pos])
		if idx < 0 || idx >= len(staticAccounts) {
			return [32]byte{}, false
		}
		return staticAccounts[idx], true
	}
	switch progID {
	case System:
		if len(ixData) < 4 {
			return errors.New("truncated System instruction in external transaction")
		}
		op := binary.LittleEndian.Uint32(ixData[:4])
		switch op {
		case 0: // CreateAccount
			if len(ixData) < 12 {
				return errors.New("truncated System::CreateAccount instruction")
			}
			lamports := binary.LittleEndian.Uint64(ixData[4:12])
			// Fail closed on ALT-obscured accounts and cap cumulative CreateAccount funding at 0.1 SOL.
			if _, ok := lookupAcct(0); !ok {
				return errors.New("System::CreateAccount funding account must be a static account")
			}
			dst, ok := lookupAcct(1)
			if !ok {
				return errors.New("System::CreateAccount destination must be a static account")
			}
			if dst == expectedOwner {
				return errors.New("System::CreateAccount cannot target wallet owner")
			}
			if lamports > maxTotalCreateLamports {
				return errors.New("System::CreateAccount lamports exceeds 0.1 SOL rent ceiling")
			}
			if totalCreateLamports != nil {
				if *totalCreateLamports > maxTotalCreateLamports-lamports {
					return errors.New("cumulative System::CreateAccount lamports exceeds 0.1 SOL rent ceiling")
				}
				*totalCreateLamports += lamports
			}
			return nil
		case 3: // CreateAccountWithSeed
			// Layout: u32(3) | base([32]byte) | seed_len(u64) | seed | lamports(u64) | space(u64) | owner([32]byte)
			if len(ixData) < 44 {
				return errors.New("truncated System::CreateAccountWithSeed instruction")
			}
			seedLen := binary.LittleEndian.Uint64(ixData[36:44])
			if seedLen > 32 || uint64(len(ixData)) < 44+seedLen+8 {
				return errors.New("invalid System::CreateAccountWithSeed seed or payload length")
			}
			lamports := binary.LittleEndian.Uint64(ixData[44+seedLen : 44+seedLen+8])
			if _, ok := lookupAcct(0); !ok {
				return errors.New("System::CreateAccountWithSeed funding account must be a static account")
			}
			dst, ok := lookupAcct(1)
			if !ok {
				return errors.New("System::CreateAccountWithSeed destination must be a static account")
			}
			if dst == expectedOwner {
				return errors.New("System::CreateAccountWithSeed cannot target wallet owner")
			}
			if lamports > maxTotalCreateLamports {
				return errors.New("System::CreateAccountWithSeed lamports exceeds 0.1 SOL rent ceiling")
			}
			if totalCreateLamports != nil {
				if *totalCreateLamports > maxTotalCreateLamports-lamports {
					return errors.New("cumulative System::CreateAccount lamports exceeds 0.1 SOL rent ceiling")
				}
				*totalCreateLamports += lamports
			}
			return nil
		case 2: // Transfer — permitted ONLY for wrapping SOL into the owner's own WSOL ATA
			if len(ixData) < 12 {
				return errors.New("truncated System::Transfer instruction")
			}
			src, ok := lookupAcct(0)
			if !ok || src != expectedOwner {
				return errors.New("System::Transfer source must be wallet owner static account")
			}
			dst, ok := lookupAcct(1)
			if !ok {
				return errors.New("System::Transfer destination must be a static account")
			}
			solMint, _ := Key(SOL)
			tokProg, _ := Key(Token)
			ataProg, _ := Key(AssociatedToken)
			wsolATA, aErr := deriveAssociatedTokenAccount(expectedOwner[:], solMint, tokProg, ataProg)
			if aErr != nil || !bytes.Equal(dst[:], wsolATA) {
				return errors.New("disallowed System::Transfer to non-WSOL-ATA destination in external transaction")
			}
			lamports := binary.LittleEndian.Uint64(ixData[4:12])
			if !allowWrap {
				return errors.New("System::Transfer WSOL wrap is not permitted for non-SOL or zero-amount external transaction")
			}
			if maxWrapLamports > 0 && lamports > maxWrapLamports {
				return fmt.Errorf("System::Transfer WSOL wrap (%d lamports) exceeds reviewed cap (%d lamports)", lamports, maxWrapLamports)
			}
			return nil
		case 1, 10: // Assign / AssignWithSeed
			target, ok := lookupAcct(0)
			if !ok {
				return errors.New("System::Assign target must be a static account")
			}
			if target == expectedOwner {
				return errors.New("System::Assign cannot reassign wallet owner account")
			}
			return nil
		case 8, 9: // Allocate / AllocateWithSeed
			target, ok := lookupAcct(0)
			if !ok {
				return errors.New("System::Allocate target must be a static account")
			}
			if target == expectedOwner {
				return errors.New("System::Allocate cannot target wallet owner account")
			}
			return nil
		default:
			return fmt.Errorf("disallowed System opcode %d in external transaction", op)
		}
	case AssociatedToken:
		// Permit ONLY Create (empty data or [0]) or CreateIdempotent ([1]) for expectedOwner's own ATA.
		if len(ixData) > 1 || (len(ixData) == 1 && ixData[0] != 0 && ixData[0] != 1) {
			return errors.New("disallowed AssociatedToken instruction opcode in external transaction")
		}
		payer, okP := lookupAcct(0)
		wallet, okW := lookupAcct(2)
		if !okP || !okW || payer != expectedOwner || wallet != expectedOwner {
			return errors.New("AssociatedToken instruction payer and wallet must match wallet owner")
		}
		return nil
	case Token, Token2022:
		if len(ixData) < 1 {
			return errors.New("empty Token instruction in external transaction")
		}
		op := ixData[0]
		switch op {
		case 1, 16, 18, 17: // InitializeAccount, InitializeAccount2, InitializeAccount3, SyncNative
			if _, ok := lookupAcct(0); !ok {
				return errors.New("Token setup/sync target must be a static account")
			}
			return nil
		case 9: // CloseAccount — closed account, rent destination [1], and authority [2] MUST be static and match expectedOwner
			if _, ok := lookupAcct(0); !ok {
				return errors.New("Token::CloseAccount target must be a static account")
			}
			dst, ok := lookupAcct(1)
			if !ok || dst != expectedOwner {
				return errors.New("Token::CloseAccount rent destination must match wallet owner")
			}
			auth, okA := lookupAcct(2)
			if !okA || auth != expectedOwner {
				return errors.New("Token::CloseAccount authority must match wallet owner")
			}
			return nil
		default:
			// Explicitly rejects Transfer(3), Approve(4), SetAuthority(6), Burn(8),
			// TransferChecked(12), ApproveChecked(13), BurnChecked(15), and all unknown opcodes.
			return fmt.Errorf("disallowed Token opcode %d in external transaction", op)
		}
	}
	return nil
}

func deriveAssociatedTokenAccount(owner, mint, tokenProg, ataProg []byte) ([]byte, error) {
	if len(owner) != 32 || len(mint) != 32 || len(tokenProg) != 32 || len(ataProg) != 32 {
		return nil, errors.New("invalid pubkey lengths for ATA derivation")
	}
	ataProgB58 := Base58(ataProg)
	addrB58, _, err := FindProgramAddress(ataProgB58, owner, tokenProg, mint)
	if err != nil {
		return nil, err
	}
	return Key(addrB58)
}

// ExtractAndValidateJupiterTriggerMessage decodes a base64-encoded unsigned Solana transaction
// returned by Jupiter Trigger V1 (/trigger/v1/createOrder or /cancelOrder), extracts the raw
// message bytes (legacy or v0), verifies expectedOwner is account[0], ensures the Jupiter Trigger V1
// program is invoked, inspects System/Token/Token2022 instructions against blind-signing drains,
// and rejects any program outside {ComputeBudget, System, Token, Token2022, AssociatedToken, JupiterTriggerV1}.
func ExtractAndValidateJupiterTriggerMessage(txBase64 string, expectedOwner [32]byte) ([]byte, []string, error) {
	pkt, err := ExtractAndValidateJupiterTriggerPacket(txBase64, expectedOwner)
	if err != nil {
		return nil, nil, err
	}
	return pkt.Message, pkt.Programs, nil
}

// ExtractAndValidateJupiterTriggerPacket validates a Jupiter Trigger V1 transaction and returns
// its message bytes, invoked programs, referenced v0 ALT keys/refs, and required signature count.
func ExtractAndValidateJupiterTriggerPacket(txBase64 string, expectedOwner [32]byte) (ValidatedSolanaPacket, error) {
	return ExtractAndValidateJupiterTriggerPacketStrict(txBase64, JupiterAuxSpec{ExpectedOwner: expectedOwner})
}

// ExtractAndValidateJupiterTriggerPacketStrict validates a Jupiter Trigger V1 transaction against
// exact Anchor discriminators, owner account binding, input/output mints, and amount caps.
func ExtractAndValidateJupiterTriggerPacketStrict(txBase64 string, spec JupiterAuxSpec) (ValidatedSolanaPacket, error) {
	return extractAndValidateJupiterAuxPacket(txBase64, spec, JupiterTriggerV1, "Jupiter Trigger V1")
}

// ExtractAndValidateJupiterRecurringMessage validates a Jupiter Recurring/DCA V1 transaction
// and returns its raw message bytes and invoked programs.
func ExtractAndValidateJupiterRecurringMessage(txBase64 string, expectedOwner [32]byte) ([]byte, []string, error) {
	pkt, err := ExtractAndValidateJupiterRecurringPacket(txBase64, expectedOwner)
	if err != nil {
		return nil, nil, err
	}
	return pkt.Message, pkt.Programs, nil
}

// ExtractAndValidateJupiterRecurringPacket validates a Jupiter Recurring/DCA V1 transaction and
// returns its message bytes, invoked programs, referenced v0 ALT keys/refs, and required signature count.
func ExtractAndValidateJupiterRecurringPacket(txBase64 string, expectedOwner [32]byte) (ValidatedSolanaPacket, error) {
	return ExtractAndValidateJupiterRecurringPacketStrict(txBase64, JupiterAuxSpec{ExpectedOwner: expectedOwner})
}

// ExtractAndValidateJupiterRecurringPacketStrict validates a Jupiter Recurring/DCA V1 transaction
// against exact Anchor discriminators, owner account binding, input/output mints, and amount caps.
func ExtractAndValidateJupiterRecurringPacketStrict(txBase64 string, spec JupiterAuxSpec) (ValidatedSolanaPacket, error) {
	return extractAndValidateJupiterAuxPacket(txBase64, spec, JupiterRecurringV1, "Jupiter Recurring")
}

func validateJupiterAuxProtocolInstruction(requiredProgram string, ixAccts, ixData []byte, accounts [][32]byte, spec JupiterAuxSpec) error {
	if len(ixData) < 8 {
		return fmt.Errorf("truncated %s instruction discriminator", requiredProgram)
	}
	hasStaticAcct := func(target [32]byte) bool {
		for _, idx := range ixAccts {
			if int(idx) < len(accounts) && accounts[idx] == target {
				return true
			}
		}
		return false
	}
	if !hasStaticAcct(spec.ExpectedOwner) {
		return fmt.Errorf("%s instruction missing wallet owner account", requiredProgram)
	}
	checkMintPresent := func(mintStr, field string) error {
		m := strings.TrimSpace(mintStr)
		if m == "" {
			return nil
		}
		raw, err := Key(m)
		if err != nil || len(raw) != 32 {
			return fmt.Errorf("invalid %s mint %q", field, m)
		}
		var pk [32]byte
		copy(pk[:], raw)
		if !hasStaticAcct(pk) {
			return fmt.Errorf("instruction missing reviewed %s (%s)", field, m)
		}
		return nil
	}
	var disc [8]byte
	copy(disc[:], ixData[:8])
	switch requiredProgram {
	case JupiterTriggerV1:
		switch disc {
		case DiscJupiterTriggerInitOrder:
			if spec.EnforceCaps && spec.IsCancel {
				return errors.New("Jupiter Trigger V1 initialize_order not permitted for cancel operation")
			}
			if len(ixData) < 32 {
				return errors.New("truncated Jupiter Trigger V1 initialize_order payload")
			}
			makingAmt := binary.LittleEndian.Uint64(ixData[16:24])
			takingAmt := binary.LittleEndian.Uint64(ixData[24:32])
			if makingAmt == 0 || takingAmt == 0 {
				return errors.New("Jupiter Trigger V1 initialize_order making/taking amount must be positive")
			}
			if spec.EnforceCaps {
				if spec.MaxInputRaw == 0 || makingAmt > spec.MaxInputRaw {
					return fmt.Errorf("Jupiter Trigger V1 making_amount (%d) exceeds reviewed cap (%d)", makingAmt, spec.MaxInputRaw)
				}
				if spec.MinOutputRaw > 0 && takingAmt < spec.MinOutputRaw {
					return fmt.Errorf("Jupiter Trigger V1 taking_amount (%d) below reviewed floor (%d)", takingAmt, spec.MinOutputRaw)
				}
				if err := checkMintPresent(spec.InputMint, "inputMint"); err != nil {
					return fmt.Errorf("Jupiter Trigger V1: %w", err)
				}
				if err := checkMintPresent(spec.OutputMint, "outputMint"); err != nil {
					return fmt.Errorf("Jupiter Trigger V1: %w", err)
				}
			}
			return nil
		case DiscJupiterTriggerCancelOrder, DiscJupiterTriggerCancelOrders:
			if spec.EnforceCaps && !spec.IsCancel && spec.MaxInputRaw > 0 {
				return errors.New("Jupiter Trigger V1 cancel instruction not permitted when creating order")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Jupiter Trigger V1 instruction discriminator %s", hex.EncodeToString(disc[:]))
		}
	case JupiterRecurringV1:
		switch disc {
		case DiscJupiterRecurringOpenDCA, DiscJupiterRecurringOpenDCAV2:
			if spec.EnforceCaps && spec.IsCancel {
				return errors.New("Jupiter Recurring open_dca not permitted for cancel operation")
			}
			if len(ixData) < 40 {
				return errors.New("truncated Jupiter Recurring open_dca payload")
			}
			inAmt := binary.LittleEndian.Uint64(ixData[16:24])
			inPerCycle := binary.LittleEndian.Uint64(ixData[24:32])
			cycleFreq := int64(binary.LittleEndian.Uint64(ixData[32:40]))
			if inAmt == 0 || inPerCycle == 0 || inPerCycle > inAmt || cycleFreq <= 0 {
				return errors.New("Jupiter Recurring open_dca parameters out of bounds")
			}
			if spec.EnforceCaps {
				if spec.MaxInputRaw == 0 || inAmt > spec.MaxInputRaw {
					return fmt.Errorf("Jupiter Recurring in_amount (%d) exceeds reviewed cap (%d)", inAmt, spec.MaxInputRaw)
				}
				if err := checkMintPresent(spec.InputMint, "inputMint"); err != nil {
					return fmt.Errorf("Jupiter Recurring: %w", err)
				}
				if err := checkMintPresent(spec.OutputMint, "outputMint"); err != nil {
					return fmt.Errorf("Jupiter Recurring: %w", err)
				}
			}
			return nil
		case DiscJupiterRecurringCloseDCA, DiscJupiterRecurringEndAndClose, DiscJupiterRecurringWithdraw:
			if spec.EnforceCaps && !spec.IsCancel && spec.MaxInputRaw > 0 {
				return errors.New("Jupiter Recurring close/withdraw instruction not permitted when creating order")
			}
			return nil
		default:
			return fmt.Errorf("disallowed Jupiter Recurring instruction discriminator %s", hex.EncodeToString(disc[:]))
		}
	default:
		return fmt.Errorf("unsupported Jupiter aux program %s", requiredProgram)
	}
}

func extractAndValidateJupiterAuxPacket(txBase64 string, spec JupiterAuxSpec, requiredProgram, label string) (ValidatedSolanaPacket, error) {
	expectedOwner := spec.ExpectedOwner
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(txBase64))
	if err != nil {
		return ValidatedSolanaPacket{}, fmt.Errorf("invalid base64 %s transaction", label)
	}
	if len(raw) < 1+64+3+1+32+32+1 || len(raw) > 1232 {
		return ValidatedSolanaPacket{}, fmt.Errorf("%s transaction length out of bounds", label)
	}
	sigCount, n, err := decodeShort(raw)
	if err != nil || sigCount < 1 || sigCount > 2 {
		return ValidatedSolanaPacket{}, fmt.Errorf("unsupported %s signature count", label)
	}
	msgStart := n + sigCount*64
	if msgStart >= len(raw) {
		return ValidatedSolanaPacket{}, fmt.Errorf("truncated %s transaction envelope", label)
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
		return ValidatedSolanaPacket{}, fmt.Errorf("truncated %s message header", label)
	}
	numReq := int(msg[pos])
	pos += 3
	if numReq < 1 || numReq > sigCount {
		return ValidatedSolanaPacket{}, fmt.Errorf("%s required signer mismatch", label)
	}
	acctCount, k, err := decodeShort(msg[pos:])
	if err != nil || acctCount < 2 || acctCount > 64 {
		return ValidatedSolanaPacket{}, fmt.Errorf("%s account count out of bounds", label)
	}
	pos += k
	if pos+acctCount*32+32+1 > len(msg) {
		return ValidatedSolanaPacket{}, fmt.Errorf("truncated %s accounts or blockhash", label)
	}
	accounts := make([][32]byte, acctCount)
	for i := 0; i < acctCount; i++ {
		copy(accounts[i][:], msg[pos:pos+32])
		pos += 32
	}
	if accounts[0] != expectedOwner {
		return ValidatedSolanaPacket{}, fmt.Errorf("%s fee payer does not match wallet", label)
	}
	pos += 32 // skip recent blockhash

	ixCount, k, err := decodeShort(msg[pos:])
	if err != nil || ixCount < 1 || ixCount > 16 {
		return ValidatedSolanaPacket{}, fmt.Errorf("%s instruction count out of bounds", label)
	}
	pos += k
	allowed := map[string]bool{
		Compute:         true,
		System:          true,
		Token:           true,
		Token2022:       true,
		AssociatedToken: true,
		requiredProgram: true,
	}
	allowWrap := !spec.EnforceCaps
	maxWrapLamports := uint64(0)
	if spec.EnforceCaps && !spec.IsCancel && (strings.TrimSpace(spec.InputMint) == "" || strings.TrimSpace(spec.InputMint) == SOL) && spec.MaxInputRaw > 0 {
		allowWrap = true
		maxWrapLamports = spec.MaxInputRaw
	}
	seenProg := map[string]bool{}
	programs := make([]string, 0, 6)
	hasRequiredProg := false
	var totalCreateLamports uint64
	for i := 0; i < ixCount; i++ {
		if pos >= len(msg) {
			return ValidatedSolanaPacket{}, fmt.Errorf("truncated %s instruction", label)
		}
		progIdx := int(msg[pos])
		pos++
		if progIdx < 0 || progIdx >= acctCount {
			return ValidatedSolanaPacket{}, fmt.Errorf("%s program index outside static accounts", label)
		}
		progID := Base58(accounts[progIdx][:])
		if !allowed[progID] {
			return ValidatedSolanaPacket{}, fmt.Errorf("disallowed program in %s transaction: %s", label, progID)
		}
		if progID == requiredProgram {
			hasRequiredProg = true
		}
		if !seenProg[progID] {
			seenProg[progID] = true
			programs = append(programs, progID)
		}
		acLen, m, err := decodeShort(msg[pos:])
		if err != nil || pos+m+acLen > len(msg) {
			return ValidatedSolanaPacket{}, fmt.Errorf("truncated %s instruction accounts", label)
		}
		ixAccts := msg[pos+m : pos+m+acLen]
		pos += m + acLen
		dLen, m, err := decodeShort(msg[pos:])
		if err != nil || pos+m+dLen > len(msg) {
			return ValidatedSolanaPacket{}, fmt.Errorf("truncated %s instruction data", label)
		}
		ixData := msg[pos+m : pos+m+dLen]
		pos += m + dLen
		if err := validateAuxSolanaInstructionWithBudget(progID, ixAccts, ixData, accounts, expectedOwner, allowWrap, maxWrapLamports, &totalCreateLamports); err != nil {
			return ValidatedSolanaPacket{}, err
		}
		if progID == requiredProgram {
			if err := validateJupiterAuxProtocolInstruction(requiredProgram, ixAccts, ixData, accounts, spec); err != nil {
				return ValidatedSolanaPacket{}, err
			}
		}
	}
	if !hasRequiredProg {
		return ValidatedSolanaPacket{}, fmt.Errorf("transaction does not invoke %s program", label)
	}
	var altKeys []string
	var altRefs []AddressLookupTableRef
	if isV0 {
		if pos >= len(msg) {
			return ValidatedSolanaPacket{}, errors.New("truncated v0 address lookup table section")
		}
		altCount, m, err := decodeShort(msg[pos:])
		if err != nil || altCount > 12 {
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
		return ValidatedSolanaPacket{}, fmt.Errorf("unexpected trailing bytes in %s message", label)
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

// MaxMEVTipLamports caps any optional Jito or Helius Sender tip embedded inside a swap tx to 0.005 SOL.
const MaxMEVTipLamports uint64 = 5_000_000

// DefaultMEVTipLamports is the bounded tip (0.0001 SOL) added to mainnet jito_turbo / helius_sender swaps.
const DefaultMEVTipLamports uint64 = 100_000

// Official Jito Block Engine mainnet tip accounts (https://docs.jito.wtf/lowlatencytxnsend/#gettipaccounts).
var jitoMainnetTipAccounts = []string{
	"96gYZGLnJYVFmbjzopPSU6QiEV5fGqZNyN9nmNhvrZU5",
	"HFqU5x63VTqvQss8hp11i4wVV8bD44PvwucfZ2bU7gRe",
	"Cw8CFyM9FkoMi7K7Crf6HNQqf4uEMzpKw6QNghXLvLkY",
	"ADaUMid9yfUytqMBgopwjb2DTLSokTSzL1zt6iGPaS49",
	"DfXygSm4jCyNCybVYYK6DwvWqjKee8pbDmJGcLWNDXjh",
	"ADuUkR4vqLUMWXxW9gh6D6L8pMSawimctcNZ5pGwDcEt",
	"DttWaMuVvTiduZRnguLF7jNxTgiMBZ1hyAumKUiL2KRL",
	"3AVi9Tg9Uo68tJfuvoKvqKNWKkC5wPdSSdeBnizKZ6jT",
}

// Official Helius Sender tip accounts (https://www.helius.dev/docs/sending-transactions/sender).
var heliusSenderTipAccounts = []string{
	"4ACfpUFoaSD9bfPdeu6DBt89gB6ENTeHBXCAi87NhDEE",
	"D2L6yPZ2FmmmTKPgzaMKdhu6EWZcTpLy1Vhx8uvZe7NZ",
	"9bnz4RShgq1hAnLnZbP8kbgBg1kEmcJBYQq3gQbmnSta",
	"5VY91ws6B2hMmBFRsXkoAAdsPHBJwRfBht4DXox3xkwn",
	"2nyhqdwKcJZR2vcqCyrYsaPVdAnFoJjiksCXJ7hfEYgD",
	"2q5pghRs6arqVjRvT5gfgWfWcHWmw1ZuCzphgd5KfWGJ",
	"wyvPkWjVZz1M8fHQnMMCDTQDbkManefNNhweYk5WkcF",
	"3KCKozbAaF75qEU33jtzozcJ29yJuaLJTy2jFdzUY8bT",
	"4vieeGHPYPG2MmyPRcYjdiDmmhN3ww7hsFNap8pVN3Ey",
	"4TQLFNWK8AovT1gFvda5jfw2oJeRMKEmw7aH6MGBJ3or",
}

// IsOfficialMEVTipAccount reports whether addr is a pinned official Jito or Helius Sender tip destination.
func IsOfficialMEVTipAccount(addr string) bool {
	for _, a := range jitoMainnetTipAccounts {
		if a == addr {
			return true
		}
	}
	for _, a := range heliusSenderTipAccounts {
		if a == addr {
			return true
		}
	}
	return false
}

// DefaultMEVTipAccount returns a canonical pinned tip account for jito_turbo or helius_sender.
func DefaultMEVTipAccount(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "helius_sender":
		return heliusSenderTipAccounts[0]
	case "jito_turbo":
		return jitoMainnetTipAccounts[0]
	default:
		return ""
	}
}

// BuildMEVTipInstruction builds a bounded System::Transfer instruction paying tipLamports
// from owner to an allowlisted official Jito or Helius Sender tip account.
func BuildMEVTipInstruction(owner, tipAccount string, tipLamports uint64) (Instruction, error) {
	if _, err := Key(owner); err != nil {
		return Instruction{}, errors.New("invalid owner pubkey for MEV tip")
	}
	if !IsOfficialMEVTipAccount(tipAccount) {
		return Instruction{}, errors.New("tip account is not an official Jito or Helius Sender tip address")
	}
	if tipLamports == 0 || tipLamports > MaxMEVTipLamports {
		return Instruction{}, errors.New("MEV tip lamports out of safety bounds")
	}
	data := make([]byte, 12)
	binary.LittleEndian.PutUint32(data[0:4], 2) // System::Transfer
	binary.LittleEndian.PutUint64(data[4:12], tipLamports)
	return Instruction{
		ProgramID: System,
		Accounts: []Meta{
			{Pubkey: owner, IsSigner: true, IsWritable: true},
			{Pubkey: tipAccount, IsSigner: false, IsWritable: true},
		},
		Data: base64.StdEncoding.EncodeToString(data),
	}, nil
}

func isValidatedMEVTipInstruction(ix Instruction, owner string) bool {
	if ix.ProgramID != System || len(ix.Accounts) != 2 {
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(ix.Data)
	if err != nil || len(data) != 12 || binary.LittleEndian.Uint32(data[0:4]) != 2 {
		return false
	}
	lamports := binary.LittleEndian.Uint64(data[4:12])
	if lamports == 0 || lamports > MaxMEVTipLamports {
		return false
	}
	a := ix.Accounts
	return a[0].Pubkey == owner && a[0].IsSigner && a[0].IsWritable &&
		IsOfficialMEVTipAccount(a[1].Pubkey) && a[1].IsWritable && !a[1].IsSigner
}
