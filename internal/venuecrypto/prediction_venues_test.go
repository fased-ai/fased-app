package venuecrypto

import (
	"errors"
	"strings"
	"testing"
)

func TestPolymarketOrderDigestStateless(t *testing.T) {
	t.Parallel()
	addr := "0x2c7536E3605D9C16a7a3D7b1898e529396a65c23"
	zero := "0x0000000000000000000000000000000000000000"

	for _, bad := range []PolymarketOrderIntent{
		{Network: "mainnet", ChainID: PolymarketMainnetChainID},
		{Network: "polygon", ChainID: PolymarketMainnetChainID},
		{Network: "amoy", ChainID: PolymarketMainnetChainID},
	} {
		if _, _, _, _, err := PolymarketOrderDigest(bad); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable for %+v, got %v", bad, err)
		}
	}

	baseIntent := PolymarketOrderIntent{
		Network:       "amoy",
		ChainID:       PolymarketAmoyChainID,
		Salt:          "987654321",
		Maker:         addr,
		Signer:        addr,
		Taker:         zero,
		TokenID:       "12345678901234567890",
		MakerAmount:   "4000000",
		TakerAmount:   "10000000",
		Expiration:    1800000000,
		Nonce:         1,
		FeeRateBps:    0,
		Side:          0,
		SignatureType: 0,
	}
	dom1, sh1, d1, c1, err := PolymarketOrderDigest(baseIntent)
	if err != nil {
		t.Fatalf("PolymarketOrderDigest failed: %v", err)
	}
	canonEx, _ := ValidateEthereumAddress(strings.ToLower(PolymarketAmoyExchangeContract))
	if c1 != canonEx {
		t.Fatalf("contract = %s, want %s", c1, canonEx)
	}
	negIntent := baseIntent
	negIntent.NegRisk = true
	dom2, sh2, d2, c2, err := PolymarketOrderDigest(negIntent)
	if err != nil {
		t.Fatalf("PolymarketOrderDigest NegRisk failed: %v", err)
	}
	canonNeg, _ := ValidateEthereumAddress(strings.ToLower(PolymarketAmoyNegRiskExchangeContract))
	if c2 != canonNeg || dom1 == dom2 || d1 == d2 || sh1 != sh2 {
		t.Fatalf("unexpected NegRisk digest behavior: c2=%s domEq=%v shEq=%v", c2, dom1 == dom2, sh1 == sh2)
	}
}
