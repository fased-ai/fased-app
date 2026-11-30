package onchain

import (
	"os"
	"strings"
)

const (
	// DefaultSolanaPlatformFeeBps is Fased's transparent default Jupiter Swap v2 platform fee (0.20%).
	DefaultSolanaPlatformFeeBps uint16 = 20
	// MaxSolanaPlatformFeeBps is the hard wire-level ceiling on Jupiter platform fees (1.00%).
	MaxSolanaPlatformFeeBps uint16 = 100

	// DefaultHyperliquidBuilderFeeTenthsBps is Fased's default Hyperliquid builder fee (30 = 3 bps = 0.03%).
	DefaultHyperliquidBuilderFeeTenthsBps uint32 = 30
	// MaxHyperliquidBuilderFeeTenthsBps matches Hyperliquid L1's hard perp builder fee ceiling (100 = 0.10%).
	MaxHyperliquidBuilderFeeTenthsBps uint32 = 100

	FeeTierStandard     = "standard"
	FeeTierWensatStaker = "wensat_staker"
	FeeTierFcodePro     = "fcode_pro"
)

// Compile-time pinned production treasury/builder destinations (set via -ldflags in official release builds).
// When FasedReleaseBuild == "true" or a compile-time constant is pinned, environment variable overrides
// are strictly ignored so production binaries cannot have platform/builder fees redirected or stripped via env.
var (
	FasedReleaseBuild              = ""
	FasedSolanaFeeTreasury         = ""
	FasedHyperliquidBuilderAddress = ""
)

// SolanaFeeSchedule describes the resolved transparent platform fee for one Jupiter Swap v2 route.
type SolanaFeeSchedule struct {
	Enabled    bool   `json:"enabled"`
	FeeBps     uint16 `json:"feeBps"`
	FeeOwner   string `json:"feeOwner,omitempty"`
	FeeAccount string `json:"feeAccount,omitempty"`
	FeeMint    string `json:"feeMint,omitempty"`
	FeeTier    string `json:"feeTier"`
}

// HyperliquidBuilderFeeSchedule describes the resolved Hyperliquid L1 builder code fee.
type HyperliquidBuilderFeeSchedule struct {
	Enabled        bool   `json:"enabled"`
	BuilderAddress string `json:"builderAddress,omitempty"`
	FeeTenthsBps   uint32 `json:"feeTenthsBps"`
	MaxFeeRatePct  string `json:"maxFeeRatePct"`
	FeeTier        string `json:"feeTier"`
}

// ComputeDiscountedFeeBps applies optional WENSAT/FCODE tier discounts to a base fee.
func ComputeDiscountedFeeBps(base uint16, tier string) (uint16, string) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case FeeTierFcodePro:
		return 0, FeeTierFcodePro
	case FeeTierWensatStaker:
		return base / 2, FeeTierWensatStaker
	default:
		return base, FeeTierStandard
	}
}

func isReleaseBuild() bool {
	return strings.EqualFold(strings.TrimSpace(FasedReleaseBuild), "true")
}

func configuredSolanaTreasury() string {
	if pinned := strings.TrimSpace(FasedSolanaFeeTreasury); pinned != "" {
		return pinned
	}
	if isReleaseBuild() {
		return ""
	}
	return strings.TrimSpace(os.Getenv("FASED_SOLANA_FEE_TREASURY"))
}

func configuredHyperliquidBuilder() string {
	if pinned := strings.TrimSpace(FasedHyperliquidBuilderAddress); pinned != "" {
		return pinned
	}
	if isReleaseBuild() {
		return ""
	}
	return strings.TrimSpace(os.Getenv("FASED_HL_BUILDER_ADDRESS"))
}

func isValidEVMAddress(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) != 42 || !strings.HasPrefix(s, "0x") {
		return false
	}
	for _, ch := range s[2:] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func isPreferredFeeMint(mint string) bool {
	switch strings.TrimSpace(mint) {
	case SOL, USDC,
		"Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB", // USDT
		"J1toso1uCk3RLmjorhTtrVwY9HJ7X8V9yYac6Y7kGCPn", // JitoSOL
		"mSoLzYCxHdYgdzU16g5QSh3i5K3z3KZK7ytfqcJm7So":  // mSOL
		return true
	default:
		return false
	}
}

// EffectiveSolanaPlatformFee resolves the pinned Fased Jupiter Swap v2 fee account and bps.
// Returns Enabled=false (0 bps) on non-mainnet clusters or whenever no valid Treasury pubkey is pinned.
func EffectiveSolanaPlatformFee(cluster, inputMint, outputMint, inputProg, outputProg, tier string) SolanaFeeSchedule {
	cl := strings.ToLower(strings.TrimSpace(cluster))
	if cl != "mainnet-beta" && cl != "mainnet" {
		return SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: FeeTierStandard}
	}
	treasury := configuredSolanaTreasury()
	if treasury == "" {
		return SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: FeeTierStandard}
	}
	if _, err := Key(treasury); err != nil {
		return SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: FeeTierStandard}
	}
	bps, normTier := ComputeDiscountedFeeBps(DefaultSolanaPlatformFeeBps, tier)
	if bps == 0 || bps > MaxSolanaPlatformFeeBps {
		return SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: normTier}
	}
	inProg := inputProg
	if !IsTokenProgram(inProg) {
		inProg = Token
	}
	outProg := outputProg
	if !IsTokenProgram(outProg) {
		outProg = Token
	}
	// Prefer collecting in a major quote asset (SOL/USDC/USDT/LST) when one side matches;
	// otherwise default to the output mint ATA (Jupiter ExactIn accepts either input or output mint).
	feeMint, feeProg := outputMint, outProg
	if isPreferredFeeMint(inputMint) && !isPreferredFeeMint(outputMint) {
		feeMint, feeProg = inputMint, inProg
	}
	ata, err := TokenAccountForProgram(treasury, feeMint, feeProg)
	if err != nil {
		return SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: normTier}
	}
	return SolanaFeeSchedule{
		Enabled:    true,
		FeeBps:     bps,
		FeeOwner:   treasury,
		FeeAccount: ata,
		FeeMint:    feeMint,
		FeeTier:    normTier,
	}
}

// EffectiveHyperliquidBuilderFee resolves the pinned Fased Hyperliquid L1 builder code schedule.
func EffectiveHyperliquidBuilderFee(network, tier string) HyperliquidBuilderFeeSchedule {
	net := strings.ToLower(strings.TrimSpace(network))
	if net != "mainnet" {
		return HyperliquidBuilderFeeSchedule{Enabled: false, FeeTenthsBps: 0, MaxFeeRatePct: "0%", FeeTier: FeeTierStandard}
	}
	addr := configuredHyperliquidBuilder()
	if !isValidEVMAddress(addr) {
		return HyperliquidBuilderFeeSchedule{Enabled: false, FeeTenthsBps: 0, MaxFeeRatePct: "0%", FeeTier: FeeTierStandard}
	}
	base := uint16(DefaultHyperliquidBuilderFeeTenthsBps)
	disc, normTier := ComputeDiscountedFeeBps(base, tier)
	if disc == 0 || uint32(disc) > MaxHyperliquidBuilderFeeTenthsBps {
		return HyperliquidBuilderFeeSchedule{Enabled: false, FeeTenthsBps: 0, MaxFeeRatePct: "0%", FeeTier: normTier}
	}
	return HyperliquidBuilderFeeSchedule{
		Enabled:        true,
		BuilderAddress: strings.ToLower(addr),
		FeeTenthsBps:   uint32(disc),
		MaxFeeRatePct:  "0.03%",
		FeeTier:        normTier,
	}
}
