package venuecrypto

import (
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
)

// base58PublicKey encodes a raw public key byte slice in canonical Bitcoin/Solana Base58.
func base58PublicKey(key []byte) string {
	const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	n := new(big.Int).SetBytes(key)
	base, remainder := big.NewInt(58), new(big.Int)
	out := make([]byte, 0, 44)
	for n.Sign() > 0 {
		n.QuoRem(n, base, remainder)
		out = append(out, alphabet[remainder.Int64()])
	}
	for _, b := range key {
		if b != 0 {
			break
		}
		out = append(out, '1')
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

// FormatPublicKey and ParsePublicAddress format public metadata only. Neither
// function accepts a seed, imports a key into custody, or grants authority.
func FormatPublicKey(publicKey string) (string, error) {
	key, err := hex.DecodeString(publicKey)
	if err != nil || len(key) != 32 || hex.EncodeToString(key) != publicKey {
		return "", errors.New("invalid public key")
	}
	return base58PublicKey(key), nil
}

// ParsePublicAddress validates a canonical Solana Base58 public address and returns
// its lowercase 32-byte hex representation.
func ParsePublicAddress(address string) (string, error) {
	fail := errors.New("enter a valid Solana public address")
	if len(address) < 32 || len(address) > 44 {
		return "", fail
	}
	const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	n, base := new(big.Int), big.NewInt(58)
	for i := range len(address) {
		v := strings.IndexByte(alphabet, address[i])
		if v < 0 {
			return "", fail
		}
		n.Mul(n, base)
		n.Add(n, big.NewInt(int64(v)))
	}
	b := n.Bytes()
	if len(b) > 32 {
		return "", fail
	}
	key := make([]byte, 32)
	copy(key[32-len(b):], b)
	if base58PublicKey(key) != address {
		return "", fail
	}
	return hex.EncodeToString(key), nil
}
