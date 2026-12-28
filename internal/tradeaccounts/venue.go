package tradeaccounts

import (
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
)

// VenueAccountPolicy enforces unified capital guardrails across Hyperliquid API wallets and Lighter API wallets.
type VenueAccountPolicy struct {
	ApprovalMode       string   `json:"approvalMode"` // manual_review | semi_auto | bounded_auto
	MaxOrderUSD        float64  `json:"maxOrderUsd"`
	MaxDailyVolumeUSD  float64  `json:"maxDailyVolumeUsd"`
	MaxDailyLossUSD    float64  `json:"maxDailyLossUsd"`
	MaxLeverage        uint32   `json:"maxLeverage,omitempty"`
	MarginMode         string   `json:"marginMode,omitempty"` // isolated | cross
	SpotOnly           bool     `json:"spotOnly,omitempty"`
	AllowedPairs       []string `json:"allowedPairs,omitempty"`
	AllowTasks         bool     `json:"allowTasks"`
	AllowAgents        bool     `json:"allowAgents"`
	Frozen             bool     `json:"frozen"`
	LiveTradingEnabled *bool    `json:"liveTradingEnabled,omitempty"`
}

// VenueAccountPublic is the safe API representation of a Hyperliquid or Lighter API wallet.
type VenueAccountPublic struct {
	RecoveryPending               bool                        `json:"recoveryPending,omitempty"`
	ID                            string                      `json:"id"`
	Name                          string                      `json:"name"`
	AccountType                   string                      `json:"accountType"` // hyperliquid_api | lighter_api
	Venue                         string                      `json:"venue"`       // hyperliquid | lighter
	Network                       string                      `json:"network,omitempty"`
	MainAddress                   string                      `json:"mainAddress,omitempty"`
	AgentAddress                  string                      `json:"agentAddress,omitempty"`
	AgentName                     string                      `json:"agentName,omitempty"`
	AgentApproved                 bool                        `json:"agentApproved,omitempty"`
	VaultAddress                  string                      `json:"vaultAddress,omitempty"`
	LighterAccountIndex           int64                       `json:"lighterAccountIndex,omitempty"`
	LighterApiKeyIndex            uint8                       `json:"lighterApiKeyIndex,omitempty"`
	LighterPublicKeyHex           string                      `json:"lighterPublicKeyHex,omitempty"`
	LighterKeyRegistered          bool                        `json:"lighterKeyRegistered,omitempty"`
	LighterNextNonce              int64                       `json:"lighterNextNonce,omitempty"`
	LighterUserTier               string                      `json:"lighterUserTier,omitempty"`
	LighterUserTierName           string                      `json:"lighterUserTierName,omitempty"`
	LighterSubAccounts            []lighter.SubAccountSummary `json:"lighterSubAccounts,omitempty"`
	IntegratorAccountIndex        int64                       `json:"integratorAccountIndex,omitempty"`
	IntegratorTakerFee            uint32                      `json:"integratorTakerFee,omitempty"`
	IntegratorMakerFee            uint32                      `json:"integratorMakerFee,omitempty"`
	IntegratorFeeApproved         bool                        `json:"integratorFeeApproved,omitempty"`
	IntegratorFeeRatePct          string                      `json:"integratorFeeRatePct,omitempty"`
	IntegratorMakerFeeRatePct     string                      `json:"integratorMakerFeeRatePct,omitempty"`
	AccountMode                   string                      `json:"accountMode,omitempty"`
	SpotBalances                  []hyperliquid.SpotBalance   `json:"spotBalances,omitempty"`
	MaskedKey                     string                      `json:"maskedKey,omitempty"`
	HasCredentials                bool                        `json:"hasCredentials"`
	CustodyV2Managed              bool                        `json:"custodyV2Managed,omitempty"`
	WithdrawalsEnabled            bool                        `json:"withdrawalsEnabled"`
	BuilderFeeApproved            bool                        `json:"builderFeeApproved,omitempty"`
	BuilderFeeTenthsBps           uint32                      `json:"builderFeeTenthsBps,omitempty"`
	BuilderFeeRatePct             string                      `json:"builderFeeRatePct,omitempty"`
	BuilderAddress                string                      `json:"builderAddress,omitempty"`
	ApprovedBuilderFeeTenthsBps   uint64                      `json:"approvedBuilderFeeTenthsBps,omitempty"`
	AccountValueUSD               float64                     `json:"accountValueUsd,omitempty"`
	WithdrawableUSD               float64                     `json:"withdrawableUsd,omitempty"`
	MarginUsedUSD                 float64                     `json:"marginUsedUsd,omitempty"`
	TotalNtlPosUSD                float64                     `json:"totalNtlPosUsd,omitempty"`
	TotalRawUSD                   float64                     `json:"totalRawUsd,omitempty"`
	CrossMaintenanceMarginUsedUSD float64                     `json:"crossMaintenanceMarginUsedUsd,omitempty"`
	OpenPositions                 int                         `json:"openPositions,omitempty"`
	OpenOrders                    int                         `json:"openOrders,omitempty"`
	BalanceFetchedAt              int64                       `json:"balanceFetchedAt,omitempty"`
	LastConnectionOK              bool                        `json:"lastConnectionOk,omitempty"`
	LastConnectionNote            string                      `json:"lastConnectionNote,omitempty"`
	LastTestedAt                  int64                       `json:"lastTestedAt,omitempty"`
	Policy                        VenueAccountPolicy          `json:"policy"`
	CreatedAt                     int64                       `json:"createdAt"`
	UpdatedAt                     int64                       `json:"updatedAt"`
}
