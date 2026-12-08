package soltokens

import (
	"encoding/binary"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	// MetaplexMetadataProgramID is the canonical Metaplex Token Metadata program on Solana.
	MetaplexMetadataProgramID = "metaqbxxUerdq28cj1RbAWkYQm3ybzjb6a8bt518x1s"

	// Token-2022 account type byte at offset 165 (after 82-byte Mint + 83-byte padding to Account size).
	token2022AccountTypeOffset = 165
	token2022AccountTypeMint   = 1
	token2022ExtTokenMetadata  = 19
)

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

// DecodeSPLMintDecimals extracts decimals from a standard 82-byte SPL or Token-2022 mint account.
func DecodeSPLMintDecimals(mintData []byte) (uint8, error) {
	_, dec, err := DecodeSPLMintInfo(mintData)
	return dec, err
}
