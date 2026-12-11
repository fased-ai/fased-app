package venuecrypto

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// LighterActivationEnabled remains false for legacy non-Custody-V2 callers.
	// Custody V2 wallets gate Mainnet (304) strictly on fased-signer's Live Mainnet Trading policy.
	LighterActivationEnabled = false

	// LighterTestnetChainID is the Lighter L2 Testnet ZK rollup chain id.
	LighterTestnetChainID uint32 = 300

	// LighterMainnetChainID is the Lighter L2 Mainnet ZK rollup chain id.
	LighterMainnetChainID uint32 = 304

	// LighterMainnetBaseURL / WSURL are the canonical pinned Lighter L2 Mainnet endpoints.
	LighterMainnetBaseURL = "https://mainnet.zklighter.elliot.ai"
	LighterMainnetWSURL   = "wss://mainnet.zklighter.elliot.ai/stream"

	// LighterTestnetBaseURL / WSURL are the canonical pinned Lighter L2 Testnet endpoints.
	LighterTestnetBaseURL = "https://api.testnet.lighter.xyz"
	LighterTestnetWSURL   = "wss://api.testnet.lighter.xyz/stream"

	// LighterMaxHardLeverage is the hard leverage ceiling enforced by fased-signer.
	LighterMaxHardLeverage uint32 = 50
	// LighterMaxHardNotionalMicroUSD is the hard single-order/daily notional ceiling ($100,000).
	LighterMaxHardNotionalMicroUSD uint64 = 100_000_000_000

	// LighterDefaultApiKeyIndex avoids Lighter's reserved web/mobile slots 0..2.
	LighterDefaultApiKeyIndex uint8 = 3
)

// Lighter order types matching elliottech/lighter-go/types/txtypes/constants.go.
const (
	LighterOrderTypeLimit           uint8 = 0
	LighterOrderTypeMarket          uint8 = 1
	LighterOrderTypeStopLoss        uint8 = 2
	LighterOrderTypeStopLossLimit   uint8 = 3
	LighterOrderTypeTakeProfit      uint8 = 4
	LighterOrderTypeTakeProfitLimit uint8 = 5
	LighterOrderTypeTWAP            uint8 = 6
)

// Lighter order time-in-force values.
const (
	LighterTIFImmediateOrCancel uint8 = 0
	LighterTIFGoodTillTime      uint8 = 1
	LighterTIFPostOnly          uint8 = 2
)

// Lighter grouped order types (Tx 28).
const (
	LighterGroupingNone  uint8 = 0
	LighterGroupingOTO   uint8 = 1
	LighterGroupingOCO   uint8 = 2
	LighterGroupingOTOCO uint8 = 3
)

// Lighter cancel-all time-in-force values (Tx 16).
const (
	LighterCancelAllImmediate      uint8 = 0
	LighterCancelAllScheduled      uint8 = 1
	LighterCancelAllAbortScheduled uint8 = 2
)

// Lighter margin modes & isolated margin update directions (Tx 20 / Tx 29).
const (
	LighterMarginModeCross    uint8 = 0
	LighterMarginModeIsolated uint8 = 1

	LighterMarginRemove uint8 = 0
	LighterMarginAdd    uint8 = 1
)

// Lighter L2 protocol bounds matching elliottech/lighter-go/types/txtypes/constants.go.
const (
	LighterFeeTick             uint32 = 1_000_000
	LighterMarginFractionTick  uint16 = 10_000
	LighterMaxAccountIndex     int64  = 281474976710654 // (1 << 48) - 2
	LighterMaxApiKeyIndex      uint8  = 254
	LighterNilMarketIndex      int64  = 255
	LighterMaxMarketIndex      int64  = (1 << 48) - 1
	LighterMaxClientOrderIndex int64  = (1 << 48) - 1
	LighterMaxOrderIndex       int64  = (1 << 60) - 1
	LighterMaxOrderBaseAmount  int64  = (1 << 48) - 1
	LighterMaxTimestamp        int64  = (1 << 48) - 1
	LighterMaxTransferAmount   int64  = (1 << 60) - 1
	LighterMaxGroupedOrders    int    = 3
)

// Lighter L2TxAttributes keys matching elliottech/lighter-go/types/txtypes/tx_attributes.go.
const (
	LighterAttrIntegratorAccountIndex uint8 = 1
	LighterAttrIntegratorTakerFee     uint8 = 2
	LighterAttrIntegratorMakerFee     uint8 = 3
	LighterAttrSkipTxNonce            uint8 = 4
	LighterAttrCancelAllMarketIndex   uint8 = 5
	LighterNbAttributesPerTx          int   = 4
)

// LighterIntegratorAttrs specifies optional protocol-level L2TxAttributes carried and signed inside Lighter txs.
type LighterIntegratorAttrs struct {
	IntegratorAccountIndex int64  `json:"integratorAccountIndex,omitempty"`
	IntegratorTakerFee     uint32 `json:"integratorTakerFee,omitempty"`
	IntegratorMakerFee     uint32 `json:"integratorMakerFee,omitempty"`
	SkipNonce              uint8  `json:"skipNonce,omitempty"`
	CancelAllMarketIndex   *int64 `json:"cancelAllMarketIndex,omitempty"`
}

// LighterPolicy carries signer-enforced guardrails for a Lighter Custody V2 signing request.
type LighterPolicy struct {
	Network                   string `json:"network"`
	MaxNotionalMicroUSD       uint64 `json:"maxNotionalMicroUsd"`
	MaxLeverage               uint32 `json:"maxLeverage"`
	MaxOrderPriceBpsDeviation uint32 `json:"maxOrderPriceBpsDeviation,omitempty"`
	ExpiresAt                 int64  `json:"expiresAt,omitempty"`
}

// LighterStatus reports non-secret Lighter ECgFp5 signer readiness.
type LighterStatus struct {
	Enabled       bool   `json:"enabled"`
	Network       string `json:"network"`
	ChainID       uint32 `json:"chainId"`
	PublicKeyHex  string `json:"publicKeyHex,omitempty"`
	MainnetLocked bool   `json:"mainnetLocked"`
}

// LighterOrderIntent describes a bounded Lighter L2CreateOrder (Tx 14) transaction for Poseidon2+Schnorr signing.
type LighterOrderIntent struct {
	Network            string                 `json:"network"`
	ChainID            uint32                 `json:"chainId"`
	OperationID        string                 `json:"operationId"`
	Asset              string                 `json:"asset"`
	EstimatedMicroUSD  uint64                 `json:"estimatedMicroUsd"`
	ReferenceMarkPrice string                 `json:"referenceMarkPrice,omitempty"`
	LimitPriceDecimal  string                 `json:"limitPriceDecimal,omitempty"`
	Leverage           uint32                 `json:"leverage,omitempty"`
	AccountIndex       int64                  `json:"accountIndex"`
	ApiKeyIndex        uint8                  `json:"apiKeyIndex"`
	MarketIndex        int64                  `json:"marketIndex"`
	ClientOrderIndex   int64                  `json:"clientOrderIndex"`
	BaseAmount         int64                  `json:"baseAmount"`
	Price              uint32                 `json:"price"`
	SizeDecimals       uint8                  `json:"sizeDecimals,omitempty"`
	PriceDecimals      uint8                  `json:"priceDecimals,omitempty"`
	IsAsk              uint8                  `json:"isAsk"`
	OrderType          uint8                  `json:"orderType"`
	TimeInForce        uint8                  `json:"timeInForce"`
	ReduceOnly         uint8                  `json:"reduceOnly"`
	TriggerPrice       uint32                 `json:"triggerPrice"`
	OrderExpiry        int64                  `json:"orderExpiry"`
	Nonce              int64                  `json:"nonce"`
	ExpiredAt          int64                  `json:"expiredAt"`
	IntentExpiresAt    int64                  `json:"intentExpiresAt"`
	Attributes         LighterIntegratorAttrs `json:"attributes,omitempty"`
}

// LighterModifyIntent describes a bounded Lighter L2ModifyOrder (Tx 17) transaction.
type LighterModifyIntent struct {
	Network            string                 `json:"network"`
	ChainID            uint32                 `json:"chainId"`
	OperationID        string                 `json:"operationId"`
	Asset              string                 `json:"asset"`
	EstimatedMicroUSD  uint64                 `json:"estimatedMicroUsd"`
	ReferenceMarkPrice string                 `json:"referenceMarkPrice,omitempty"`
	LimitPriceDecimal  string                 `json:"limitPriceDecimal,omitempty"`
	AccountIndex       int64                  `json:"accountIndex"`
	ApiKeyIndex        uint8                  `json:"apiKeyIndex"`
	MarketIndex        int64                  `json:"marketIndex"`
	OrderIndex         int64                  `json:"orderIndex"`
	BaseAmount         int64                  `json:"baseAmount"`
	Price              uint32                 `json:"price"`
	TriggerPrice       uint32                 `json:"triggerPrice"`
	Nonce              int64                  `json:"nonce"`
	ExpiredAt          int64                  `json:"expiredAt"`
	IntentExpiresAt    int64                  `json:"intentExpiresAt"`
	Attributes         LighterIntegratorAttrs `json:"attributes,omitempty"`
}

// LighterCancelIntent describes a bounded Lighter L2CancelOrder (Tx 15) transaction.
type LighterCancelIntent struct {
	Network         string                 `json:"network"`
	ChainID         uint32                 `json:"chainId"`
	OperationID     string                 `json:"operationId"`
	Asset           string                 `json:"asset,omitempty"`
	AccountIndex    int64                  `json:"accountIndex"`
	ApiKeyIndex     uint8                  `json:"apiKeyIndex"`
	MarketIndex     int64                  `json:"marketIndex"`
	OrderIndex      int64                  `json:"orderIndex"`
	Nonce           int64                  `json:"nonce"`
	ExpiredAt       int64                  `json:"expiredAt"`
	IntentExpiresAt int64                  `json:"intentExpiresAt"`
	Attributes      LighterIntegratorAttrs `json:"attributes,omitempty"`
}

// LighterCancelAllIntent describes a bounded Lighter L2CancelAllOrders (Tx 16) transaction.
type LighterCancelAllIntent struct {
	Network         string                 `json:"network"`
	ChainID         uint32                 `json:"chainId"`
	OperationID     string                 `json:"operationId"`
	AccountIndex    int64                  `json:"accountIndex"`
	ApiKeyIndex     uint8                  `json:"apiKeyIndex"`
	TimeInForce     uint8                  `json:"timeInForce"`
	Time            int64                  `json:"time"`
	Nonce           int64                  `json:"nonce"`
	ExpiredAt       int64                  `json:"expiredAt"`
	IntentExpiresAt int64                  `json:"intentExpiresAt"`
	Attributes      LighterIntegratorAttrs `json:"attributes,omitempty"`
}

// LighterUpdateLeverageIntent describes a bounded Lighter L2UpdateLeverage (Tx 20) transaction.
type LighterUpdateLeverageIntent struct {
	Network         string                 `json:"network"`
	ChainID         uint32                 `json:"chainId"`
	OperationID     string                 `json:"operationId"`
	Asset           string                 `json:"asset"`
	AccountIndex    int64                  `json:"accountIndex"`
	ApiKeyIndex     uint8                  `json:"apiKeyIndex"`
	MarketIndex     int64                  `json:"marketIndex"`
	Leverage        uint32                 `json:"leverage"`
	MarginMode      uint8                  `json:"marginMode"` // 0 = cross, 1 = isolated
	Nonce           int64                  `json:"nonce"`
	ExpiredAt       int64                  `json:"expiredAt"`
	IntentExpiresAt int64                  `json:"intentExpiresAt"`
	Attributes      LighterIntegratorAttrs `json:"attributes,omitempty"`
}

// LighterUpdateMarginIntent describes a bounded Lighter L2UpdateMargin (Tx 29) isolated margin adjustment.
type LighterUpdateMarginIntent struct {
	Network         string                 `json:"network"`
	ChainID         uint32                 `json:"chainId"`
	OperationID     string                 `json:"operationId"`
	Asset           string                 `json:"asset"`
	AccountIndex    int64                  `json:"accountIndex"`
	ApiKeyIndex     uint8                  `json:"apiKeyIndex"`
	MarketIndex     int64                  `json:"marketIndex"`
	USDCAmount      int64                  `json:"usdcAmount"` // micro-USDC (1e6 = 1 USDC)
	Direction       uint8                  `json:"direction"`  // 0 = remove, 1 = add
	Nonce           int64                  `json:"nonce"`
	ExpiredAt       int64                  `json:"expiredAt"`
	IntentExpiresAt int64                  `json:"intentExpiresAt"`
	Attributes      LighterIntegratorAttrs `json:"attributes,omitempty"`
}

// LighterGroupedOrderLeg describes a single leg inside L2CreateGroupedOrders (Tx 28).
type LighterGroupedOrderLeg struct {
	MarketIndex      int64  `json:"marketIndex"`
	ClientOrderIndex int64  `json:"clientOrderIndex"`
	BaseAmount       int64  `json:"baseAmount"`
	Price            uint32 `json:"price"`
	IsAsk            uint8  `json:"isAsk"`
	OrderType        uint8  `json:"orderType"`
	TimeInForce      uint8  `json:"timeInForce"`
	ReduceOnly       uint8  `json:"reduceOnly"`
	TriggerPrice     uint32 `json:"triggerPrice"`
	OrderExpiry      int64  `json:"orderExpiry"`
}

// LighterGroupedOrdersIntent describes a bounded Lighter L2CreateGroupedOrders (Tx 28) transaction.
type LighterGroupedOrdersIntent struct {
	Network           string                   `json:"network"`
	ChainID           uint32                   `json:"chainId"`
	OperationID       string                   `json:"operationId"`
	Asset             string                   `json:"asset"`
	EstimatedMicroUSD uint64                   `json:"estimatedMicroUsd"`
	AccountIndex      int64                    `json:"accountIndex"`
	ApiKeyIndex       uint8                    `json:"apiKeyIndex"`
	GroupingType      uint8                    `json:"groupingType"` // 1=OTO, 2=OCO, 3=OTOCO
	Orders            []LighterGroupedOrderLeg `json:"orders"`
	Nonce             int64                    `json:"nonce"`
	ExpiredAt         int64                    `json:"expiredAt"`
	IntentExpiresAt   int64                    `json:"intentExpiresAt"`
	Attributes        LighterIntegratorAttrs   `json:"attributes,omitempty"`
}

// LighterChangePubKeyIntent describes a Lighter L2ChangePubKey (Tx 8) API key registration/rotation.
type LighterChangePubKeyIntent struct {
	Network         string                 `json:"network"`
	ChainID         uint32                 `json:"chainId"`
	OperationID     string                 `json:"operationId"`
	AccountIndex    int64                  `json:"accountIndex"`
	ApiKeyIndex     uint8                  `json:"apiKeyIndex"`
	PubKeyHex       string                 `json:"pubKeyHex,omitempty"` // 80-hex canonical LE40 ECgFp5 pubkey
	Nonce           int64                  `json:"nonce"`
	ExpiredAt       int64                  `json:"expiredAt"`
	IntentExpiresAt int64                  `json:"intentExpiresAt"`
	Attributes      LighterIntegratorAttrs `json:"attributes,omitempty"`
}

// LighterApproveIntegratorIntent describes a Lighter L2ApproveIntegrator (Tx 45) integrator fee authorization.
type LighterApproveIntegratorIntent struct {
	Network                string                 `json:"network"`
	ChainID                uint32                 `json:"chainId"`
	OperationID            string                 `json:"operationId"`
	AccountIndex           int64                  `json:"accountIndex"`
	ApiKeyIndex            uint8                  `json:"apiKeyIndex"`
	IntegratorAccountIndex int64                  `json:"integratorAccountIndex"`
	MaxPerpsTakerFee       uint32                 `json:"maxPerpsTakerFee"`
	MaxPerpsMakerFee       uint32                 `json:"maxPerpsMakerFee"`
	MaxSpotTakerFee        uint32                 `json:"maxSpotTakerFee"`
	MaxSpotMakerFee        uint32                 `json:"maxSpotMakerFee"`
	ApprovalExpiry         int64                  `json:"approvalExpiry"` // unix ms (0 = revocation with all fees 0)
	Nonce                  int64                  `json:"nonce"`
	ExpiredAt              int64                  `json:"expiredAt"`
	IntentExpiresAt        int64                  `json:"intentExpiresAt"`
	Attributes             LighterIntegratorAttrs `json:"attributes,omitempty"`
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
	MessageToSign     string `json:"messageToSign,omitempty"`
	L1Sig             string `json:"l1Sig,omitempty"`
	Nonce             int64  `json:"nonce"`
	OperationID       string `json:"operationId"`
	EstimatedMicroUSD uint64 `json:"estimatedMicroUsd,omitempty"`
}

// LighterBaseURL returns the pinned REST API base URL for mainnet or testnet.
func LighterBaseURL(network string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet":
		return LighterMainnetBaseURL, nil
	case "testnet":
		return LighterTestnetBaseURL, nil
	default:
		return "", fmt.Errorf("lighter network must be mainnet or testnet, got %q", network)
	}
}

// LighterWSURL returns the pinned WebSocket endpoint for mainnet or testnet.
func LighterWSURL(network string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet":
		return LighterMainnetWSURL, nil
	case "testnet":
		return LighterTestnetWSURL, nil
	default:
		return "", fmt.Errorf("lighter network must be mainnet or testnet, got %q", network)
	}
}

// LighterChainIDForNetwork returns 304 for mainnet and 300 for testnet.
func LighterChainIDForNetwork(network string) (uint32, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet":
		return LighterMainnetChainID, nil
	case "testnet":
		return LighterTestnetChainID, nil
	default:
		return 0, fmt.Errorf("lighter network must be mainnet or testnet, got %q", network)
	}
}

// ValidateLighterNetworkAndChainCustodyV2 validates Lighter Mainnet (304) and Testnet (300)
// strictly enforcing allowMainnet for Mainnet operations.
func ValidateLighterNetworkAndChainCustodyV2(network string, chainID uint32, allowMainnet bool) (string, uint32, error) {
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName == "" {
		switch chainID {
		case LighterMainnetChainID:
			netName = "mainnet"
		case LighterTestnetChainID:
			netName = "testnet"
		default:
			return "", 0, errors.New("lighter network must be mainnet or testnet")
		}
	}
	switch netName {
	case "mainnet":
		if !allowMainnet {
			return "", 0, ErrUnavailable
		}
		if chainID == 0 {
			chainID = LighterMainnetChainID
		}
		if chainID != LighterMainnetChainID {
			return "", 0, errors.New("lighter mainnet requires chainId 304")
		}
		return "mainnet", LighterMainnetChainID, nil
	case "testnet":
		if chainID == 0 {
			chainID = LighterTestnetChainID
		}
		if chainID != LighterTestnetChainID {
			return "", 0, errors.New("lighter testnet requires chainId 300")
		}
		return "testnet", LighterTestnetChainID, nil
	default:
		return "", 0, errors.New("lighter network must be mainnet or testnet")
	}
}

// ValidateLighterNetworkAndChain validates Lighter network/chain ID fail-closed
// for legacy non-Custody-V2 callers (mainnet requires LighterActivationEnabled).
func ValidateLighterNetworkAndChain(network string, chainID uint32) (uint32, error) {
	_, cid, err := ValidateLighterNetworkAndChainCustodyV2(network, chainID, LighterActivationEnabled)
	return cid, err
}
