package venuecrypto

import "errors"

// ErrUnavailable is returned fail-closed whenever a venue or execution mode is disabled or locked.
var ErrUnavailable = errors.New("real wallets and financial execution are unavailable")

const (
	// ExecutionProfileOff keeps live Stage 4 financial execution disabled (default).
	ExecutionProfileOff = "off"
	// ExecutionProfileTestnet enables non-WEN Solana Devnet & Hyperliquid Testnet signing under owner policy.
	ExecutionProfileTestnet = "testnet"
	// ExecutionProfileMainnetCapped enables owner-confirmed, small-cap non-WEN Mainnet
	// execution strictly bounded by hard per-order ($250) and daily ($1,000) ceilings.
	ExecutionProfileMainnetCapped = "mainnet-capped"

	// MainnetCappedHardMaxOrderMicroUSD caps any single Mainnet-capped order at $250.
	MainnetCappedHardMaxOrderMicroUSD uint64 = 250_000_000

	// MainnetCappedHardMaxDailyMicroUSD caps aggregate daily Mainnet-capped spend at $1,000.
	MainnetCappedHardMaxDailyMicroUSD uint64 = 1_000_000_000
)

// MainnetCappedPolicy defines hard owner-confirmed runtime ceilings for non-WEN
// Stage 4/5 execution when --execution-profile=mainnet-capped is explicitly selected.
type MainnetCappedPolicy struct {
	Confirmed        bool   `json:"confirmed"`
	MaxOrderMicroUSD uint64 `json:"maxOrderMicroUsd,string"`
	MaxDailyMicroUSD uint64 `json:"maxDailyMicroUsd,string"`
}

// Validate enforces explicit confirmation and hard $250/order, $1,000/day ceilings.
func (p MainnetCappedPolicy) Validate() error {
	if !p.Confirmed {
		return errors.New("mainnet-capped execution requires explicit owner confirmation")
	}
	if p.MaxOrderMicroUSD == 0 || p.MaxOrderMicroUSD > MainnetCappedHardMaxOrderMicroUSD {
		return errors.New("mainnet-capped max order must be between 1 and 250000000 micro-USD ($250)")
	}
	if p.MaxDailyMicroUSD < p.MaxOrderMicroUSD || p.MaxDailyMicroUSD > MainnetCappedHardMaxDailyMicroUSD {
		return errors.New("mainnet-capped max daily spend must be between max-order and 1000000000 micro-USD ($1000)")
	}
	return nil
}

// AgentVaultPolicy defines signer-enforced custody bounds for a delegated agent vault.
// WEN/SAT mining venues are strictly excluded until explicit owner authorization.
type AgentVaultPolicy struct {
	Version            int      `json:"version"`
	VaultID            string   `json:"vaultId"`
	AgentID            string   `json:"agentId"`
	AllowedVenues      []string `json:"allowedVenues"`
	AllowedAssets      []string `json:"allowedAssets"`
	MaxOrderMicroUSD   uint64   `json:"maxOrderMicroUsd,string"`
	DailySpendMicroUSD uint64   `json:"dailySpendMicroUsd,string"`
	DailyLossMicroUSD  uint64   `json:"dailyLossMicroUsd,string"`
	MaxLeverage        uint32   `json:"maxLeverage"`
	ExpiresAt          int64    `json:"expiresAt"`
	Revoked            bool     `json:"revoked,omitempty"`
}

// AgentVaultUsage projects an agent vault policy alongside its accumulated spend and
// realized loss for the current UTC day.
type AgentVaultUsage struct {
	Policy             AgentVaultPolicy `json:"policy"`
	DayUTC             string           `json:"dayUtc"`
	DailySpentMicroUSD uint64           `json:"dailySpentMicroUsd,string"`
	DailyLossMicroUSD  uint64           `json:"dailyLossMicroUsd,string"`
}
