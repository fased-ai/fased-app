package venuecrypto

import (
	"errors"
	"strings"
)

const (
	// LighterActivationEnabled remains false until explicit owner Live Mainnet authorization.
	LighterActivationEnabled = false

	// LighterTestnetChainID is the Lighter L2 Testnet ZK rollup chain id.
	LighterTestnetChainID uint32 = 300

	// LighterMainnetChainID is the Lighter L2 Mainnet chain id (locked while !LighterActivationEnabled).
	LighterMainnetChainID uint32 = 304
)

// LighterStatus reports non-secret Lighter Testnet ECgFp5 signer readiness.
type LighterStatus struct {
	Enabled       bool   `json:"enabled"`
	Network       string `json:"network"`
	ChainID       uint32 `json:"chainId"`
	PublicKeyHex  string `json:"publicKeyHex,omitempty"`
	MainnetLocked bool   `json:"mainnetLocked"`
}

// LighterOrderIntent describes a bounded Lighter L2CreateOrder transaction for Poseidon2+Schnorr signing.
type LighterOrderIntent struct {
	Network           string `json:"network"`
	ChainID           uint32 `json:"chainId"`
	OperationID       string `json:"operationId"`
	Asset             string `json:"asset"`
	EstimatedMicroUSD uint64 `json:"estimatedMicroUsd"`
	Leverage          uint32 `json:"leverage,omitempty"`
	AccountIndex      int64  `json:"accountIndex"`
	ApiKeyIndex       uint8  `json:"apiKeyIndex"`
	MarketIndex       int64  `json:"marketIndex"`
	ClientOrderIndex  int64  `json:"clientOrderIndex"`
	BaseAmount        int64  `json:"baseAmount"`
	Price             uint32 `json:"price"`
	SizeDecimals      uint8  `json:"sizeDecimals,omitempty"`
	PriceDecimals     uint8  `json:"priceDecimals,omitempty"`
	IsAsk             uint8  `json:"isAsk"`
	OrderType         uint8  `json:"orderType"`
	TimeInForce       uint8  `json:"timeInForce"`
	ReduceOnly        uint8  `json:"reduceOnly"`
	TriggerPrice      uint32 `json:"triggerPrice"`
	OrderExpiry       int64  `json:"orderExpiry"`
	Nonce             int64  `json:"nonce"`
	ExpiredAt         int64  `json:"expiredAt"`
	IntentExpiresAt   int64  `json:"intentExpiresAt"`
}

// LighterCancelIntent describes a bounded Lighter L2CancelOrder transaction.
type LighterCancelIntent struct {
	Network         string `json:"network"`
	ChainID         uint32 `json:"chainId"`
	OperationID     string `json:"operationId"`
	Asset           string `json:"asset,omitempty"`
	AccountIndex    int64  `json:"accountIndex"`
	ApiKeyIndex     uint8  `json:"apiKeyIndex"`
	MarketIndex     int64  `json:"marketIndex"`
	OrderIndex      int64  `json:"orderIndex"`
	Nonce           int64  `json:"nonce"`
	ExpiredAt       int64  `json:"expiredAt"`
	IntentExpiresAt int64  `json:"intentExpiresAt"`
}

// LighterUpdateLeverageIntent describes a bounded Lighter L2UpdateLeverage transaction.
type LighterUpdateLeverageIntent struct {
	Network         string `json:"network"`
	ChainID         uint32 `json:"chainId"`
	OperationID     string `json:"operationId"`
	Asset           string `json:"asset"`
	AccountIndex    int64  `json:"accountIndex"`
	ApiKeyIndex     uint8  `json:"apiKeyIndex"`
	MarketIndex     int64  `json:"marketIndex"`
	Leverage        uint32 `json:"leverage"`
	MarginMode      uint8  `json:"marginMode"` // 0 = cross, 1 = isolated
	Nonce           int64  `json:"nonce"`
	ExpiredAt       int64  `json:"expiredAt"`
	IntentExpiresAt int64  `json:"intentExpiresAt"`
}

// LighterSignedTx returns the signed ECgFp5 Schnorr tx packet ready for POST /api/v1/sendTx.
type LighterSignedTx struct {
	Network           string `json:"network"`
	ChainID           uint32 `json:"chainId"`
	TxType            uint8  `json:"txType"`
	PublicKeyHex      string `json:"publicKeyHex"`
	TxHashHex         string `json:"txHashHex"`
	SignatureHex      string `json:"signatureHex"`
	SignatureBase64   string `json:"signatureBase64"`
	TxInfoJSON        string `json:"txInfoJson"`
	Nonce             int64  `json:"nonce"`
	OperationID       string `json:"operationId"`
	EstimatedMicroUSD uint64 `json:"estimatedMicroUsd,omitempty"`
}

// ValidateLighterNetworkAndChain validates Lighter network/chain ID fail-closed.
func ValidateLighterNetworkAndChain(network string, chainID uint32) (uint32, error) {
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName == "mainnet" || chainID == LighterMainnetChainID {
		if !LighterActivationEnabled {
			return 0, ErrUnavailable
		}
	}
	if netName != "testnet" {
		return 0, errors.New("lighter signing requires testnet network")
	}
	if chainID == 0 {
		chainID = LighterTestnetChainID
	}
	if chainID != LighterTestnetChainID {
		return 0, errors.New("lighter signing requires testnet chainId 300")
	}
	return chainID, nil
}
