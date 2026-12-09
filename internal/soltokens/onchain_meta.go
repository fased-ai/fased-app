package soltokens

import (
	"encoding/binary"
	"errors"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	// MetaplexMetadataProgramID is the canonical Metaplex Token Metadata program on Solana.
	MetaplexMetadataProgramID = "metaqbxxUerdq28cj1RbAWkYQm3ybzjb6a8bt518x1s"

	// Token-2022 account type byte at offset 165 (after 82-byte Mint + 83-byte padding to Account size).
	token2022AccountTypeOffset  = 165
	token2022AccountTypeMint    = 1
	token2022ExtTransferFee     = 1
	token2022ExtDefaultState    = 6
	token2022ExtNonTransferable = 9
	token2022ExtPermDelegate    = 12
	token2022ExtTransferHook    = 14
	token2022ExtMetadataPointer = 18
	token2022ExtTokenMetadata   = 19
	token2022ExtPausable        = 26
)

// SPLMintSecurity summarizes on-chain SPL Mint & Token-2022 TLV security posture.
type SPLMintSecurity struct {
	SupplyRaw               uint64
	Decimals                uint8
	MintAuthorityDisabled   bool
	FreezeAuthorityDisabled bool
	IsToken2022             bool
	TransferFeeBps          uint16
	PermanentDelegate       bool
	NonTransferable         bool
	DefaultAccountFrozen    bool
	TransferHook            bool
	Extensions              []string
}

// DeriveMetaplexMetadataPDA derives the canonical Metaplex Token Metadata PDA for a mint.
func DeriveMetaplexMetadataPDA(mint string) (string, error) {
	progKey, err := onchain.Key(MetaplexMetadataProgramID)
	if err != nil {
		return "", err
	}
	mintKey, err := onchain.Key(mint)
	if err != nil {
		return "", err
	}
	addr, _, err := onchain.FindProgramAddress(
		MetaplexMetadataProgramID,
		[]byte("metadata"),
		progKey,
		mintKey,
	)
	return addr, err
}

func readBorshString(data []byte, off int) (string, int, bool) {
	if off < 0 || off+4 > len(data) {
		return "", off, false
	}
	n := int(binary.LittleEndian.Uint32(data[off : off+4]))
	off += 4
	if n < 0 || n > 2048 || off+n > len(data) {
		return "", off, false
	}
	raw := string(data[off : off+n])
	clean := strings.TrimSpace(strings.TrimRight(raw, "\x00"))
	return clean, off + n, true
}

// DecodeMetaplexMetadata decodes name, symbol, and JSON URI from a Metaplex Token Metadata account.
// Layout: key(1) + updateAuthority(32) + mint(32) + Borsh(name, symbol, uri).
func DecodeMetaplexMetadata(data []byte) (name, symbol, uri string, ok bool) {
	// key byte for MetadataV1 is 4; minimum header is 1 + 32 + 32 = 65 bytes.
	if len(data) < 65+12 || data[0] != 4 {
		return "", "", "", false
	}
	off := 65
	name, off, ok = readBorshString(data, off)
	if !ok {
		return "", "", "", false
	}
	symbol, off, ok = readBorshString(data, off)
	if !ok {
		return "", "", "", false
	}
	uri, _, ok = readBorshString(data, off)
	if !ok {
		return "", "", "", false
	}
	if name == "" && symbol == "" {
		return "", "", "", false
	}
	return name, symbol, uri, true
}

// DecodeToken2022Metadata parses mint decimals and any embedded Token-2022 TokenMetadata TLV extension (type 19).
func DecodeToken2022Metadata(mintData []byte) (name, symbol, uri string, decimals uint8, ok bool) {
	if len(mintData) < 82 {
		return "", "", "", 0, false
	}
	decimals = mintData[44]
	if len(mintData) <= token2022AccountTypeOffset+4 {
		return "", "", "", decimals, false
	}
	if mintData[token2022AccountTypeOffset] != token2022AccountTypeMint {
		return "", "", "", decimals, false
	}
	off := token2022AccountTypeOffset + 1
	for off+4 <= len(mintData) {
		extType := binary.LittleEndian.Uint16(mintData[off : off+2])
		extLen := int(binary.LittleEndian.Uint16(mintData[off+2 : off+4]))
		off += 4
		if extType == 0 && extLen == 0 {
			break
		}
		if extLen < 0 || off+extLen > len(mintData) {
			break
		}
		if extType == token2022ExtTokenMetadata {
			val := mintData[off : off+extLen]
			// TokenMetadata layout: updateAuthority(32) + mint(32) + Borsh(name, symbol, uri)
			if len(val) < 64+12 {
				return "", "", "", decimals, false
			}
			vOff := 64
			var valid bool
			name, vOff, valid = readBorshString(val, vOff)
			if !valid {
				return "", "", "", decimals, false
			}
			symbol, vOff, valid = readBorshString(val, vOff)
			if !valid {
				return "", "", "", decimals, false
			}
			uri, _, valid = readBorshString(val, vOff)
			if !valid {
				return "", "", "", decimals, false
			}
			if name != "" || symbol != "" {
				return name, symbol, uri, decimals, true
			}
		}
		off += extLen
	}
	return "", "", "", decimals, false
}

// DecodeSPLMintInfo extracts raw supply and decimals from an initialized SPL or Token-2022 mint account.
func DecodeSPLMintInfo(mintData []byte) (supplyRaw uint64, decimals uint8, err error) {
	if len(mintData) < 82 || mintData[45] == 0 {
		return 0, 0, errors.New("not an initialized SPL mint account")
	}
	supplyRaw = binary.LittleEndian.Uint64(mintData[36:44])
	decimals = mintData[44]
	return supplyRaw, decimals, nil
}

func isZeroPubkeyBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// DecodeSPLMintSecurity decodes SPL Mint authorities and Token-2022 TLV security extensions.
func DecodeSPLMintSecurity(mintData []byte, ownerProgram string) (SPLMintSecurity, error) {
	supplyRaw, decimals, err := DecodeSPLMintInfo(mintData)
	if err != nil {
		return SPLMintSecurity{}, err
	}
	mintAuthOpt := binary.LittleEndian.Uint32(mintData[0:4])
	freezeAuthOpt := binary.LittleEndian.Uint32(mintData[46:50])
	sec := SPLMintSecurity{
		SupplyRaw:               supplyRaw,
		Decimals:                decimals,
		MintAuthorityDisabled:   mintAuthOpt == 0 || isZeroPubkeyBytes(mintData[4:36]),
		FreezeAuthorityDisabled: freezeAuthOpt == 0 || isZeroPubkeyBytes(mintData[50:82]),
		IsToken2022:             strings.TrimSpace(ownerProgram) == onchain.Token2022 || (len(mintData) > token2022AccountTypeOffset && mintData[token2022AccountTypeOffset] == token2022AccountTypeMint),
	}
	if !sec.IsToken2022 || len(mintData) <= token2022AccountTypeOffset+4 || mintData[token2022AccountTypeOffset] != token2022AccountTypeMint {
		return sec, nil
	}
	off := token2022AccountTypeOffset + 1
	for off+4 <= len(mintData) {
		extType := binary.LittleEndian.Uint16(mintData[off : off+2])
		extLen := int(binary.LittleEndian.Uint16(mintData[off+2 : off+4]))
		off += 4
		if extType == 0 && extLen == 0 {
			break
		}
		if extLen < 0 || off+extLen > len(mintData) {
			break
		}
		val := mintData[off : off+extLen]
		switch extType {
		case token2022ExtTransferFee:
			sec.Extensions = append(sec.Extensions, "TransferFeeConfig")
			var olderBps, newerBps uint16
			if len(val) >= 90 {
				olderBps = binary.LittleEndian.Uint16(val[88:90])
			}
			if len(val) >= 108 {
				newerBps = binary.LittleEndian.Uint16(val[106:108])
			}
			sec.TransferFeeBps = max(olderBps, newerBps)
		case token2022ExtDefaultState:
			sec.Extensions = append(sec.Extensions, "DefaultAccountState")
			if len(val) >= 1 && val[0] == 2 {
				sec.DefaultAccountFrozen = true
			}
		case token2022ExtNonTransferable:
			sec.Extensions = append(sec.Extensions, "NonTransferable")
			sec.NonTransferable = true
		case token2022ExtPermDelegate:
			sec.Extensions = append(sec.Extensions, "PermanentDelegate")
			if len(val) >= 32 && !isZeroPubkeyBytes(val[0:32]) {
				sec.PermanentDelegate = true
			}
		case token2022ExtTransferHook:
			sec.Extensions = append(sec.Extensions, "TransferHook")
			if len(val) >= 64 && !isZeroPubkeyBytes(val[32:64]) {
				sec.TransferHook = true
			}
		case token2022ExtMetadataPointer:
			sec.Extensions = append(sec.Extensions, "MetadataPointer")
		case token2022ExtTokenMetadata:
			sec.Extensions = append(sec.Extensions, "TokenMetadata")
		case token2022ExtPausable:
			sec.Extensions = append(sec.Extensions, "Pausable")
		default:
			sec.Extensions = append(sec.Extensions, "Ext"+strconv.Itoa(int(extType)))
		}
		off += extLen
	}
	return sec, nil
}

// DecodeSPLMintDecimals extracts decimals from a standard 82-byte SPL or Token-2022 mint account.
func DecodeSPLMintDecimals(mintData []byte) (uint8, error) {
	_, dec, err := DecodeSPLMintInfo(mintData)
	return dec, err
}
