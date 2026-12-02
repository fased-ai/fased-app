package custody

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"
)

// HardenedOffset is the SLIP-0010 / BIP-32 hardened child index offset (2^31).
const HardenedOffset uint32 = 0x80000000

const slip10Ed25519CurveSeed = "ed25519 seed"

// SLIP10Key holds a 32-byte Ed25519 private seed (Key) and 32-byte chain code derived via SLIP-0010.
type SLIP10Key struct {
	Key       [32]byte
	ChainCode [32]byte
}

// Clear wipes key and chain code bytes in place.
func (k *SLIP10Key) Clear() {
	if k == nil {
		return
	}
	clear(k.Key[:])
	clear(k.ChainCode[:])
}

// Ed25519KeyPair returns the Solana-compatible Ed25519 keypair for this derived SLIP-0010 node.
// Callers must wipe the returned ed25519.PrivateKey after use.
func (k *SLIP10Key) Ed25519KeyPair() (ed25519.PublicKey, ed25519.PrivateKey) {
	priv := ed25519.NewKeyFromSeed(k.Key[:])
	pub := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(pub, priv[ed25519.SeedSize:])
	return pub, priv
}

// DeriveSLIP10Ed25519 derives an Ed25519 child key from seed along a strictly hardened SLIP-0010 path.
// Per SLIP-0010, Ed25519 supports hardened child derivation only; non-hardened indices are rejected.
func DeriveSLIP10Ed25519(seed []byte, path []uint32) (SLIP10Key, error) {
	if len(seed) < 16 || len(seed) > 64 {
		return SLIP10Key{}, errors.New("SLIP-0010 master seed must be between 16 and 64 bytes")
	}

	mac := hmac.New(sha512.New, []byte(slip10Ed25519CurveSeed))
	_, _ = mac.Write(seed)
	var digest [64]byte
	defer clear(digest[:])
	mac.Sum(digest[:0])

	var out SLIP10Key
	copy(out.Key[:], digest[:32])
	copy(out.ChainCode[:], digest[32:64])

	var data [37]byte
	defer clear(data[:])
	for _, idx := range path {
		if idx < HardenedOffset {
			out.Clear()
			return SLIP10Key{}, fmt.Errorf("SLIP-0010 Ed25519 requires hardened index (>= 0x80000000), got %d", idx)
		}
		data[0] = 0x00
		copy(data[1:33], out.Key[:])
		binary.BigEndian.PutUint32(data[33:37], idx)

		childMAC := hmac.New(sha512.New, out.ChainCode[:])
		_, _ = childMAC.Write(data[:])
		childMAC.Sum(digest[:0])
		copy(out.Key[:], digest[:32])
		copy(out.ChainCode[:], digest[32:64])
	}
	return out, nil
}

// SolanaDerivationPath returns the standard Solana Phantom/Ledger SLIP-0010 path m/44'/501'/<account>'/0'.
func SolanaDerivationPath(accountIndex uint32) []uint32 {
	return []uint32{
		44 | HardenedOffset,
		501 | HardenedOffset,
		accountIndex | HardenedOffset,
		0 | HardenedOffset,
	}
}

// FormatSolanaDerivationPath formats accountIndex as m/44'/501'/<account>'/0'.
func FormatSolanaDerivationPath(accountIndex uint32) string {
	return fmt.Sprintf("m/44'/501'/%d'/0'", accountIndex)
}
