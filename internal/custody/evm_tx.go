package custody

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// EVMAccessTuple represents an EIP-2930 / EIP-1559 access list entry.
type EVMAccessTuple struct {
	Address     [20]byte
	StorageKeys [][32]byte
}

// EVMType2Tx represents an EIP-1559 dynamic-fee EVM transaction.
type EVMType2Tx struct {
	ChainID              uint64
	Nonce                uint64
	MaxPriorityFeePerGas *big.Int
	MaxFeePerGas         *big.Int
	GasLimit             uint64
	To                   [20]byte
	Value                *big.Int
	Data                 []byte
	AccessList           []EVMAccessTuple
}

func minimalUintBytes(v uint64) []byte {
	if v == 0 {
		return nil
	}
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], v)
	i := 0
	for i < len(buf) && buf[i] == 0 {
		i++
	}
	return append([]byte(nil), buf[i:]...)
}

func rlpLengthPrefix(payloadLen int, smallOffset, longOffset byte) []byte {
	if payloadLen < 56 {
		return []byte{smallOffset + byte(payloadLen)}
	}
	lenBytes := minimalUintBytes(uint64(payloadLen))
	out := make([]byte, 0, 1+len(lenBytes))
	out = append(out, longOffset+byte(len(lenBytes)))
	out = append(out, lenBytes...)
	return out
}

func rlpEncodeBytes(b []byte) []byte {
	if len(b) == 1 && b[0] < 0x80 {
		return []byte{b[0]}
	}
	prefix := rlpLengthPrefix(len(b), 0x80, 0xb7)
	out := make([]byte, 0, len(prefix)+len(b))
	out = append(out, prefix...)
	out = append(out, b...)
	return out
}

func rlpEncodeUint64(v uint64) []byte {
	return rlpEncodeBytes(minimalUintBytes(v))
}

func rlpEncodeBigInt(v *big.Int) []byte {
	if v == nil || v.Sign() <= 0 {
		return rlpEncodeBytes(nil)
	}
	return rlpEncodeBytes(v.Bytes())
}

func rlpEncodeList(items ...[]byte) []byte {
	total := 0
	for _, it := range items {
		total += len(it)
	}
	prefix := rlpLengthPrefix(total, 0xc0, 0xf7)
	out := make([]byte, 0, len(prefix)+total)
	out = append(out, prefix...)
	for _, it := range items {
		out = append(out, it...)
	}
	return out
}

func rlpEncodeAccessList(al []EVMAccessTuple) []byte {
	if len(al) == 0 {
		return rlpEncodeList()
	}
	tuples := make([][]byte, 0, len(al))
	for _, entry := range al {
		keys := make([][]byte, 0, len(entry.StorageKeys))
		for _, k := range entry.StorageKeys {
			keys = append(keys, rlpEncodeBytes(k[:]))
		}
		tuples = append(tuples, rlpEncodeList(
			rlpEncodeBytes(entry.Address[:]),
			rlpEncodeList(keys...),
		))
	}
	return rlpEncodeList(tuples...)
}

// SignEVMType2Tx encodes and signs an EIP-1559 Type-2 transaction under secp256k1,
// returning the raw 0x02-prefixed transaction bytes and canonical 0x transaction hash.
func SignEVMType2Tx(privKey32 []byte, tx EVMType2Tx) (rawTx []byte, txHash string, err error) {
	if err := venuecrypto.ValidateSecp256k1PrivateKey(privKey32); err != nil {
		return nil, "", err
	}
	if tx.ChainID == 0 {
		return nil, "", errors.New("chainId must be positive")
	}
	if tx.GasLimit < 21000 {
		return nil, "", errors.New("gasLimit must be at least 21000")
	}
	if tx.MaxPriorityFeePerGas == nil || tx.MaxPriorityFeePerGas.Sign() < 0 || tx.MaxPriorityFeePerGas.BitLen() > 256 {
		return nil, "", errors.New("maxPriorityFeePerGas must be a valid uint256")
	}
	if tx.MaxFeePerGas == nil || tx.MaxFeePerGas.Sign() < 0 || tx.MaxFeePerGas.BitLen() > 256 {
		return nil, "", errors.New("maxFeePerGas must be a valid uint256")
	}
	if tx.MaxFeePerGas.Cmp(tx.MaxPriorityFeePerGas) < 0 {
		return nil, "", errors.New("maxFeePerGas cannot be less than maxPriorityFeePerGas")
	}
	val := tx.Value
	if val == nil {
		val = big.NewInt(0)
	}
	if val.Sign() < 0 || val.BitLen() > 256 {
		return nil, "", errors.New("value must be a valid uint256")
	}

	commonFields := [][]byte{
		rlpEncodeUint64(tx.ChainID),
		rlpEncodeUint64(tx.Nonce),
		rlpEncodeBigInt(tx.MaxPriorityFeePerGas),
		rlpEncodeBigInt(tx.MaxFeePerGas),
		rlpEncodeUint64(tx.GasLimit),
		rlpEncodeBytes(tx.To[:]),
		rlpEncodeBigInt(val),
		rlpEncodeBytes(tx.Data),
		rlpEncodeAccessList(tx.AccessList),
	}
	unsignedRLP := rlpEncodeList(commonFields...)
	preimage := make([]byte, 1+len(unsignedRLP))
	preimage[0] = 0x02
	copy(preimage[1:], unsignedRLP)

	digest := venuecrypto.Keccak256(preimage)
	sig, err := venuecrypto.SignSecp256k1Digest(privKey32, digest)
	if err != nil {
		return nil, "", err
	}
	if sig.V != 27 && sig.V != 28 {
		return nil, "", errors.New("invalid ECDSA signature recovery id")
	}
	yParity := uint64(sig.V - 27)
	rBig := new(big.Int).SetBytes(sig.R[:])
	sBig := new(big.Int).SetBytes(sig.S[:])

	signedFields := append(commonFields,
		rlpEncodeUint64(yParity),
		rlpEncodeBigInt(rBig),
		rlpEncodeBigInt(sBig),
	)
	signedRLP := rlpEncodeList(signedFields...)
	rawTx = make([]byte, 1+len(signedRLP))
	rawTx[0] = 0x02
	copy(rawTx[1:], signedRLP)

	txHashBytes := venuecrypto.Keccak256(rawTx)
	return rawTx, "0x" + hex.EncodeToString(txHashBytes[:]), nil
}

// DecodeEVMAddressBytes validates an EVM address string and decodes its 20 bytes.
func DecodeEVMAddressBytes(addr string) ([20]byte, string, error) {
	var out [20]byte
	canon, err := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(addr))
	if err != nil {
		return out, "", err
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(canon, "0x"))
	if err != nil || len(raw) != 20 {
		return out, "", errors.New("invalid 20-byte EVM address")
	}
	copy(out[:], raw)
	return out, canon, nil
}

// EncodeERC20Transfer ABI-encodes ERC-20 transfer(address,uint256) calldata.
func EncodeERC20Transfer(toAddr string, amount *big.Int) ([]byte, error) {
	toBytes, _, err := DecodeEVMAddressBytes(toAddr)
	if err != nil {
		return nil, err
	}
	if amount == nil || amount.Sign() <= 0 || amount.BitLen() > 256 {
		return nil, errors.New("ERC-20 transfer amount must be a positive uint256")
	}
	out := make([]byte, 4+32+32)
	// selector 0xa9059cbb = keccak256("transfer(address,uint256)")[:4]
	out[0], out[1], out[2], out[3] = 0xa9, 0x05, 0x9c, 0xbb
	copy(out[4+12:4+32], toBytes[:])
	amtBytes := amount.Bytes()
	copy(out[4+32+(32-len(amtBytes)):4+64], amtBytes)
	return out, nil
}

// EncodeERC20BalanceOf ABI-encodes ERC-20 balanceOf(address) calldata.
func EncodeERC20BalanceOf(ownerAddr string) ([]byte, error) {
	ownerBytes, _, err := DecodeEVMAddressBytes(ownerAddr)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 4+32)
	// selector 0x70a08231 = keccak256("balanceOf(address)")[:4]
	out[0], out[1], out[2], out[3] = 0x70, 0xa0, 0x82, 0x31
	copy(out[4+12:4+32], ownerBytes[:])
	return out, nil
}

// DecodeABIUint8 decodes an ABI-encoded uint8/uint256 return word into [0..36].
func DecodeABIUint8(hexData string) (int, bool) {
	clean := strings.TrimPrefix(strings.TrimSpace(hexData), "0x")
	if len(clean) == 0 || len(clean)%2 != 0 {
		return 0, false
	}
	raw, err := hex.DecodeString(clean)
	if err != nil || len(raw) < 32 {
		return 0, false
	}
	v := new(big.Int).SetBytes(raw[len(raw)-32:])
	if !v.IsInt64() {
		return 0, false
	}
	n := v.Int64()
	if n < 0 || n > 36 {
		return 0, false
	}
	return int(n), true
}

func cleanPrintableTokenSymbol(b []byte) (string, bool) {
	trimmed := strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
	if idx := strings.IndexByte(trimmed, 0); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if trimmed == "" || len(trimmed) > 32 || !utf8.ValidString(trimmed) {
		return "", false
	}
	for _, r := range trimmed {
		if !unicode.IsPrint(r) || unicode.IsControl(r) {
			return "", false
		}
	}
	return trimmed, true
}

// DecodeABIStringOrBytes32 decodes either a standard ABI dynamic string or a fixed bytes32 ERC-20 symbol().
func DecodeABIStringOrBytes32(hexData string) (string, bool) {
	clean := strings.TrimPrefix(strings.TrimSpace(hexData), "0x")
	if len(clean) == 0 || len(clean)%2 != 0 {
		return "", false
	}
	raw, err := hex.DecodeString(clean)
	if err != nil {
		return "", false
	}
	if len(raw) == 32 {
		return cleanPrintableTokenSymbol(raw)
	}
	if len(raw) >= 96 {
		offBig := new(big.Int).SetBytes(raw[:32])
		if offBig.IsInt64() {
			off := int(offBig.Int64())
			if off >= 0 && off+32 <= len(raw) {
				lenBig := new(big.Int).SetBytes(raw[off : off+32])
				if lenBig.IsInt64() {
					n := int(lenBig.Int64())
					if n > 0 && n <= 64 && off+32+n <= len(raw) {
						return cleanPrintableTokenSymbol(raw[off+32 : off+32+n])
					}
				}
			}
		}
	}
	return "", false
}

// FormatTokenUnits formats a raw token integer balance using the given decimals precision.
func FormatTokenUnits(raw *big.Int, decimals int) string {
	return FormatBaseUnitsToDecimal(raw, decimals)
}

// ParseDecimalToBaseUnits converts a decimal string (e.g. "0.25") into base integer units for up to 18 decimals.
func ParseDecimalToBaseUnits(raw string, decimals int) (*big.Int, error) {
	if decimals < 0 || decimals > 18 {
		return nil, errors.New("decimals must be between 0 and 18")
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return big.NewInt(0), nil
	}
	if strings.HasPrefix(clean, "-") {
		return nil, errors.New("amount cannot be negative")
	}
	clean = strings.TrimPrefix(clean, "+")
	parts := strings.Split(clean, ".")
	if len(parts) > 2 {
		return nil, fmt.Errorf("invalid decimal amount %q", raw)
	}
	wholeStr := parts[0]
	if wholeStr == "" {
		wholeStr = "0"
	}
	for i := 0; i < len(wholeStr); i++ {
		if wholeStr[i] < '0' || wholeStr[i] > '9' {
			return nil, fmt.Errorf("invalid integer digit in %q", raw)
		}
	}
	fracStr := ""
	if len(parts) == 2 {
		fracStr = parts[1]
		for i := 0; i < len(fracStr); i++ {
			if fracStr[i] < '0' || fracStr[i] > '9' {
				return nil, fmt.Errorf("invalid fractional digit in %q", raw)
			}
		}
		if len(fracStr) > decimals {
			return nil, fmt.Errorf("too many decimal places for precision %d", decimals)
		}
	}
	for len(fracStr) < decimals {
		fracStr += "0"
	}
	combined := wholeStr + fracStr
	val, ok := new(big.Int).SetString(combined, 10)
	if !ok {
		return nil, fmt.Errorf("invalid decimal amount %q", raw)
	}
	return val, nil
}

// FormatBaseUnitsToDecimal converts base integer units (e.g. wei) to trimmed decimal text.
func FormatBaseUnitsToDecimal(v *big.Int, decimals int) string {
	if v == nil || v.Sign() == 0 {
		return "0"
	}
	neg := v.Sign() < 0
	abs := new(big.Int).Abs(v)
	if decimals <= 0 {
		if neg {
			return "-" + abs.String()
		}
		return abs.String()
	}
	s := abs.String()
	for len(s) <= decimals {
		s = "0" + s
	}
	split := len(s) - decimals
	whole := s[:split]
	frac := strings.TrimRight(s[split:], "0")
	out := whole
	if frac != "" {
		out += "." + frac
	}
	if neg {
		return "-" + out
	}
	return out
}
