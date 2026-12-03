package venuecrypto

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

const (
	// PolymarketActivationEnabled remains false until explicit owner Live Mainnet authorization.
	PolymarketActivationEnabled = false

	// KalshiActivationEnabled remains false until explicit owner Live Production authorization.
	KalshiActivationEnabled = false

	// PolymarketAmoyChainID identifies Polygon Amoy Testnet for Stage 4 rehearsal.
	PolymarketAmoyChainID uint64 = 80002

	// PolymarketMainnetChainID identifies Polygon Mainnet (locked while !PolymarketActivationEnabled).
	PolymarketMainnetChainID uint64 = 137

	// PolymarketAmoyExchangeContract is the canonical Amoy CTF Exchange verifyingContract.
	PolymarketAmoyExchangeContract = "0xdFE02Eb6733538f8Ea35D585af8DE5958AD99E40"

	// PolymarketAmoyNegRiskExchangeContract is the Amoy NegRisk CTF Exchange verifyingContract.
	PolymarketAmoyNegRiskExchangeContract = "0xC5d563A36AE78145C45a50134d48A1215220f80a"
)

var polymarketOrderTypeHash = Keccak256([]byte(
	"Order(uint256 salt,address maker,address signer,address taker,uint256 tokenId,uint256 makerAmount,uint256 takerAmount,uint256 expiration,uint256 nonce,uint256 feeRateBps,uint8 side,uint8 signatureType)",
))

// PolymarketStatus reports non-secret signer-owned Polymarket custody state.
type PolymarketStatus struct {
	Enabled                 bool   `json:"enabled"`
	Network                 string `json:"network"`
	ChainID                 uint64 `json:"chainId"`
	SignerAddress           string `json:"signerAddress,omitempty"`
	ExchangeContract        string `json:"exchangeContract"`
	NegRiskExchangeContract string `json:"negRiskExchangeContract"`
	MainnetLocked           bool   `json:"mainnetLocked"`
}

// PolymarketOrderIntent describes a bounded CTF Exchange V1 EIP-712 order for Stage 4 signing.
type PolymarketOrderIntent struct {
	Network         string `json:"network"`
	ChainID         uint64 `json:"chainId"`
	NegRisk         bool   `json:"negRisk,omitempty"`
	OperationID     string `json:"operationId"`
	Asset           string `json:"asset"`
	Salt            string `json:"salt"`
	Maker           string `json:"maker"`
	Signer          string `json:"signer"`
	Taker           string `json:"taker"`
	TokenID         string `json:"tokenId"`
	MakerAmount     string `json:"makerAmount"`
	TakerAmount     string `json:"takerAmount"`
	Expiration      uint64 `json:"expiration"`
	Nonce           uint64 `json:"nonce"`
	FeeRateBps      uint64 `json:"feeRateBps"`
	Side            uint8  `json:"side"` // 0 = BUY, 1 = SELL
	SignatureType   uint8  `json:"signatureType"`
	ReduceOnly      bool   `json:"reduceOnly,omitempty"`
	IntentExpiresAt int64  `json:"intentExpiresAt"`
}

// PolymarketSignedOrder returns canonical EIP-712 digests and low-S ECDSA signature.
type PolymarketSignedOrder struct {
	Network           string `json:"network"`
	ChainID           uint64 `json:"chainId"`
	VerifyingContract string `json:"verifyingContract"`
	SignerAddress     string `json:"signerAddress"`
	MakerAddress      string `json:"makerAddress"`
	TakerAddress      string `json:"takerAddress"`
	DomainSeparator   string `json:"domainSeparator"`
	StructHash        string `json:"structHash"`
	TypedDataDigest   string `json:"typedDataDigest"`
	SignatureHex      string `json:"signatureHex"`
	NotionalMicroUSD  uint64 `json:"notionalMicroUsd"`
	OperationID       string `json:"operationId"`
}

// KalshiStatus reports non-secret Kalshi Demo RSA-PSS signing readiness.
type KalshiStatus struct {
	Enabled         bool   `json:"enabled"`
	Environment     string `json:"environment"`
	Configured      bool   `json:"configured"`
	KeyID           string `json:"keyId,omitempty"`
	PublicKeyPEM    string `json:"publicKeyPem,omitempty"`
	PublicKeySHA256 string `json:"publicKeySha256,omitempty"`
	MainnetLocked   bool   `json:"mainnetLocked"`
}

// KalshiKeyProvision installs an owner-supplied RSA-2048+ private key PEM sealed under custody.
type KalshiKeyProvision struct {
	Environment   string `json:"environment"`
	KeyID         string `json:"keyId"`
	PrivateKeyPEM []byte `json:"privateKeyPem"`
}

// KalshiSignIntent describes a bounded Kalshi Demo Trade API v2 request to sign via RSA-PSS SHA-256.
type KalshiSignIntent struct {
	Environment       string `json:"environment"`
	Method            string `json:"method"`
	Path              string `json:"path"`
	TimestampMs       int64  `json:"timestampMs"`
	Ticker            string `json:"ticker,omitempty"`
	Asset             string `json:"asset,omitempty"`
	OperationID       string `json:"operationId"`
	EstimatedMicroUSD uint64 `json:"estimatedMicroUsd,omitempty"`
	ReduceOnly        bool   `json:"reduceOnly,omitempty"`
	ExpiresAt         int64  `json:"expiresAt"`
}

// KalshiSignedRequest returns canonical RSA-PSS signature metadata (never private key material).
type KalshiSignedRequest struct {
	Environment       string `json:"environment"`
	KeyID             string `json:"keyId"`
	TimestampMs       int64  `json:"timestampMs"`
	Method            string `json:"method"`
	Path              string `json:"path"`
	SignatureBase64   string `json:"signatureBase64"`
	PublicKeySHA256   string `json:"publicKeySha256"`
	OperationID       string `json:"operationId"`
	EstimatedMicroUSD uint64 `json:"estimatedMicroUsd,omitempty"`
}

func parseUint256Decimal(raw string) (*big.Int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 80 {
		return nil, errors.New("uint256 value out of bounds")
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return nil, errors.New("uint256 must be unsigned base-10 digits")
		}
	}
	v, ok := new(big.Int).SetString(trimmed, 10)
	if !ok || v.Sign() < 0 || v.BitLen() > 256 {
		return nil, errors.New("uint256 overflow or invalid format")
	}
	return v, nil
}

func encodeABIWordBigInt(v *big.Int) [32]byte {
	var word [32]byte
	if v != nil && v.Sign() > 0 {
		v.FillBytes(word[:])
	}
	return word
}

func encodeABIWordUint64(v uint64) [32]byte {
	var word [32]byte
	for i := 0; i < 8; i++ {
		word[31-i] = byte(v >> (8 * i))
	}
	return word
}

func encodeABIWordAddress(canonAddr string) ([32]byte, error) {
	canon, err := ValidateEthereumAddress(canonAddr)
	if err != nil {
		return [32]byte{}, err
	}
	raw, err := hex.DecodeString(canon[2:])
	if err != nil || len(raw) != 20 {
		return [32]byte{}, errors.New("invalid Ethereum address")
	}
	var word [32]byte
	copy(word[12:], raw)
	return word, nil
}

// PolymarketOrderStructHash computes the EIP-712 structHash for a Polymarket CTF Exchange Order.
func PolymarketOrderStructHash(intent PolymarketOrderIntent) ([32]byte, error) {
	salt, err := parseUint256Decimal(intent.Salt)
	if err != nil {
		return [32]byte{}, fmt.Errorf("invalid polymarket order salt: %w", err)
	}
	tokenID, err := parseUint256Decimal(intent.TokenID)
	if err != nil {
		return [32]byte{}, fmt.Errorf("invalid polymarket order tokenId: %w", err)
	}
	makerAmount, err := parseUint256Decimal(intent.MakerAmount)
	if err != nil || makerAmount.Sign() <= 0 {
		return [32]byte{}, errors.New("polymarket makerAmount must be positive uint256")
	}
	takerAmount, err := parseUint256Decimal(intent.TakerAmount)
	if err != nil || takerAmount.Sign() <= 0 {
		return [32]byte{}, errors.New("polymarket takerAmount must be positive uint256")
	}
	if intent.Side > 1 {
		return [32]byte{}, errors.New("polymarket order side must be 0 (BUY) or 1 (SELL)")
	}
	if intent.SignatureType > 2 {
		return [32]byte{}, errors.New("unsupported polymarket signatureType")
	}
	makerWord, err := encodeABIWordAddress(intent.Maker)
	if err != nil {
		return [32]byte{}, err
	}
	signerWord, err := encodeABIWordAddress(intent.Signer)
	if err != nil {
		return [32]byte{}, err
	}
	takerWord, err := encodeABIWordAddress(intent.Taker)
	if err != nil {
		return [32]byte{}, err
	}

	var buf bytes.Buffer
	buf.Write(polymarketOrderTypeHash[:])
	wSalt := encodeABIWordBigInt(salt)
	buf.Write(wSalt[:])
	buf.Write(makerWord[:])
	buf.Write(signerWord[:])
	buf.Write(takerWord[:])
	wToken := encodeABIWordBigInt(tokenID)
	buf.Write(wToken[:])
	wMakerAmt := encodeABIWordBigInt(makerAmount)
	buf.Write(wMakerAmt[:])
	wTakerAmt := encodeABIWordBigInt(takerAmount)
	buf.Write(wTakerAmt[:])
	wExp := encodeABIWordUint64(intent.Expiration)
	buf.Write(wExp[:])
	wNonce := encodeABIWordUint64(intent.Nonce)
	buf.Write(wNonce[:])
	wFee := encodeABIWordUint64(intent.FeeRateBps)
	buf.Write(wFee[:])
	wSide := encodeABIWordUint64(uint64(intent.Side))
	buf.Write(wSide[:])
	wSigType := encodeABIWordUint64(uint64(intent.SignatureType))
	buf.Write(wSigType[:])
	return Keccak256(buf.Bytes()), nil
}

// PolymarketOrderDigest computes EIP-712 domainSeparator, structHash, digest, and pinned Exchange address.
func PolymarketOrderDigest(intent PolymarketOrderIntent) ([32]byte, [32]byte, [32]byte, string, error) {
	net := strings.ToLower(strings.TrimSpace(intent.Network))
	if net == "mainnet" || net == "polygon" || intent.ChainID == PolymarketMainnetChainID {
		if !PolymarketActivationEnabled {
			return [32]byte{}, [32]byte{}, [32]byte{}, "", ErrUnavailable
		}
	}
	if net != "amoy" {
		return [32]byte{}, [32]byte{}, [32]byte{}, "", errors.New("polymarket signing requires amoy testnet network")
	}
	chainID := intent.ChainID
	if chainID == 0 {
		chainID = PolymarketAmoyChainID
	}
	if chainID != PolymarketAmoyChainID {
		return [32]byte{}, [32]byte{}, [32]byte{}, "", errors.New("polymarket signing requires Polygon Amoy chainId 80002")
	}
	contract := PolymarketAmoyExchangeContract
	if intent.NegRisk {
		contract = PolymarketAmoyNegRiskExchangeContract
	}
	canonContract, err := ValidateEthereumAddress(strings.ToLower(contract))
	if err != nil {
		return [32]byte{}, [32]byte{}, [32]byte{}, "", err
	}
	domainSep, err := EIP712DomainSeparator(EIP712Domain{
		Name:              "Polymarket CTF Exchange",
		Version:           "1",
		ChainID:           big.NewInt(int64(chainID)),
		VerifyingContract: canonContract,
	})
	if err != nil {
		return [32]byte{}, [32]byte{}, [32]byte{}, "", err
	}
	structHash, err := PolymarketOrderStructHash(intent)
	if err != nil {
		return [32]byte{}, [32]byte{}, [32]byte{}, "", err
	}
	digest := EIP712Digest(domainSep, structHash)
	return domainSep, structHash, digest, canonContract, nil
}

// VerifyKalshiPSSSignature verifies a Kalshi V2 RSA-PSS SHA-256 request signature against a SPKI PEM public key.
func VerifyKalshiPSSSignature(pubKeyPEM string, timestampMs int64, method, path, sigBase64 string) error {
	block, _ := pem.Decode([]byte(pubKeyPEM))
	if block == nil {
		return errors.New("invalid public key PEM")
	}
	pubAny, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return err
	}
	rsaPub, ok := pubAny.(*rsa.PublicKey)
	if !ok {
		return errors.New("public key is not RSA")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigBase64))
	if err != nil {
		return err
	}
	preSign := strconv.FormatInt(timestampMs, 10) + strings.ToUpper(strings.TrimSpace(method)) + strings.TrimSpace(path)
	digest := sha256.Sum256([]byte(preSign))
	return rsa.VerifyPSS(rsaPub, crypto.SHA256, digest[:], sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
}
