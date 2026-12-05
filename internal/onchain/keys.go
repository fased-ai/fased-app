package onchain

import (
	"crypto/sha256"
	"errors"
	"math/big"
	"strings"

	"filippo.io/edwards25519"
)

const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

func Base58(raw []byte) string {
	n := new(big.Int).SetBytes(raw)
	base := big.NewInt(58)
	out := []byte{}
	for n.Sign() > 0 {
		r := new(big.Int)
		n.QuoRem(n, base, r)
		out = append(out, alphabet[r.Int64()])
	}
	for _, b := range raw {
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

// DecodeBase58 decodes a canonical Base58 string into raw bytes.
func DecodeBase58(s string) ([]byte, error) {
	if s == "" {
		return nil, errors.New("empty base58 string")
	}
	n := new(big.Int)
	base := big.NewInt(58)
	for _, c := range s {
		i := strings.IndexRune(alphabet, c)
		if i < 0 {
			return nil, errors.New("invalid base58 character")
		}
		n.Mul(n, base)
		n.Add(n, big.NewInt(int64(i)))
	}
	b := n.Bytes()
	leading := 0
	for _, c := range s {
		if c != '1' {
			break
		}
		leading++
	}
	return append(make([]byte, leading), b...), nil
}

func Key(s string) ([]byte, error) {
	if len(s) < 32 || len(s) > 44 {
		return nil, errors.New("invalid Solana address")
	}
	out, err := DecodeBase58(s)
	if err != nil {
		return nil, errors.New("invalid Solana address")
	}
	if len(out) != 32 || Base58(out) != s {
		return nil, errors.New("noncanonical Solana address")
	}
	return out, nil
}
func IsTokenProgram(prog string) bool {
	return prog == Token || prog == Token2022
}

func TokenAccount(owner, mint string) (string, error) {
	return TokenAccountForProgram(owner, mint, Token)
}

func TokenAccountForProgram(owner, mint, tokenProgram string) (string, error) {
	if !IsTokenProgram(tokenProgram) {
		return "", errors.New("unsupported token program")
	}
	o, e := Key(owner)
	if e != nil {
		return "", e
	}
	m, e := Key(mint)
	if e != nil {
		return "", e
	}
	t, _ := Key(tokenProgram)
	p, _ := Key(AssociatedToken)
	for bump := 255; bump >= 0; bump-- {
		data := append(append(append(append([]byte{}, o...), t...), m...), byte(bump))
		data = append(data, p...)
		data = append(data, []byte("ProgramDerivedAddress")...)
		h := sha256.Sum256(data)
		if _, e := new(edwards25519.Point).SetBytes(h[:]); e != nil {
			return Base58(h[:]), nil
		}
	}
	return "", errors.New("token account derivation failed")
}

// JupiterProgramAuthority derives Jupiter Aggregator V6's authority PDA
// for shared_accounts_route_v2: findProgramAddress(["authority", id], Jupiter).
func JupiterProgramAuthority(id byte) (string, error) {
	prog, err := Key(Jupiter)
	if err != nil {
		return "", err
	}
	for bump := 255; bump >= 0; bump-- {
		data := make([]byte, 0, len("authority")+2+len(prog)+len("ProgramDerivedAddress"))
		data = append(data, "authority"...)
		data = append(data, id, byte(bump))
		data = append(data, prog...)
		data = append(data, "ProgramDerivedAddress"...)
		h := sha256.Sum256(data)
		if _, e := new(edwards25519.Point).SetBytes(h[:]); e != nil {
			return Base58(h[:]), nil
		}
	}
	return "", errors.New("jupiter program authority derivation failed")
}
