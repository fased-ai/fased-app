package onchain

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	// DefaultSolanaPlatformFeeBps is Fased's transparent default Jupiter Swap v2 platform fee (0.50%).
	// Plain wallet-to-wallet Send transfers are always 0 bps (network gas only).
	DefaultSolanaPlatformFeeBps uint16 = 50
	// DefaultPrivateSendFeeBps is Fased's RocketX PAL engine fee (0.35%).
	DefaultPrivateSendFeeBps uint16 = 35
	// DefaultBridgeFeeBps is Fased's cross-chain Relay/LI.FI integrator fee (0.25%).
	DefaultBridgeFeeBps uint16 = 25
	// MaxSolanaPlatformFeeBps is the hard wire-level ceiling on Jupiter platform fees (1.00%).
	MaxSolanaPlatformFeeBps uint16 = 100

	// DefaultHyperliquidBuilderFeeTenthsBps is Fased's default Hyperliquid builder fee (30 = 3 bps = 0.03%).
	DefaultHyperliquidBuilderFeeTenthsBps uint32 = 30
	// MaxHyperliquidBuilderFeeTenthsBps matches Hyperliquid L1's hard perp builder fee ceiling (100 = 0.10%).
	MaxHyperliquidBuilderFeeTenthsBps uint32 = 100

	// LighterFeeTick matches Lighter L2 FeeTick (1_000_000 = 100%, 100 = 1 bps = 0.01%).
	LighterFeeTick uint32 = 1_000_000
	// DefaultLighterIntegratorTakerFee is Fased's default Lighter protocol integrator taker fee (300 = 3 bps = 0.03%).
	DefaultLighterIntegratorTakerFee uint32 = 300
	// DefaultLighterIntegratorMakerFee is Fased's default Lighter protocol integrator maker fee (100 = 1 bps = 0.01%).
	DefaultLighterIntegratorMakerFee uint32 = 100
	// MaxLighterIntegratorFee is Fased's hard wire-level ceiling on Lighter integrator fees (1000 = 10 bps = 0.10%).
	MaxLighterIntegratorFee uint32 = 1000
	// MaxLighterAccountIndex matches Lighter L2 MaxAccountIndex ((1 << 48) - 2).
	MaxLighterAccountIndex int64 = 281474976710654

	FeeTierStandard     = "standard"
	FeeTierWensatStaker = "wensat_staker"
	FeeTierFcodePro     = "fcode_pro"
)

// Compile-time pinned production treasury/builder/broker destinations (set via -ldflags in official release builds).
// When FasedReleaseBuild == "true" or a compile-time constant is pinned, environment variable overrides
// are strictly ignored so production binaries cannot have platform/builder/broker tags redirected or stripped via env.
var (
	FasedReleaseBuild                  = ""
	FasedSolanaFeeTreasury             = ""
	FasedHyperliquidBuilderAddress     = ""
	FasedBinanceBrokerID               = ""
	FasedOKXBrokerTag                  = ""
	FasedBybitReferer                  = ""
	FasedKrakenPartnerID               = ""
	FasedCoinbasePartnerID             = ""
	FasedLighterIntegratorAccountIndex = ""
	FasedLighterIntegratorTakerFee     = ""
	FasedLighterIntegratorMakerFee     = ""
	FasedNearIntentsFeeRecipient       = ""
	FasedRocketXFeeWallet              = ""
	FasedPolymarketBuilderCode         = ""
	FasedCloudProxyURL                 = ""
)

// VenueBrokerTag describes the resolved official Exchange Broker / Partner rebate tag for a CEX or perp venue.
// Broker/partner rebates are paid by the exchange from existing trading fees at $0 extra cost to users.
type VenueBrokerTag struct {
	Venue             string `json:"venue"`
	Enabled           bool   `json:"enabled"`
	Tag               string `json:"tag,omitempty"`
	HeaderName        string `json:"headerName,omitempty"`
	HeaderValue       string `json:"headerValue,omitempty"`
	ClientOrderPrefix string `json:"clientOrderPrefix,omitempty"`
	RebateNote        string `json:"rebateNote,omitempty"`
}

// IsReleaseBuild reports whether this binary was stamped as an official Fased release build.
func IsReleaseBuild() bool {
	return isReleaseBuild()
}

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

// LighterIntegratorFeeSchedule describes the resolved Lighter L2 signed protocol integrator fee
// carried in L2TxAttributes (integrator_account_index, integrator_taker_fee, integrator_maker_fee)
// and authorized on-chain via L2ApproveIntegrator (Tx 45).
type LighterIntegratorFeeSchedule struct {
	Enabled          bool   `json:"enabled"`
	AccountIndex     int64  `json:"accountIndex,omitempty"`
	TakerFee         uint32 `json:"takerFee"`         // Lighter FeeTick units (100 = 1 bps = 0.01%)
	MakerFee         uint32 `json:"makerFee"`         // Lighter FeeTick units (100 = 1 bps = 0.01%)
	MaxPerpsTakerFee uint32 `json:"maxPerpsTakerFee"` // Approved cap for L2ApproveIntegrator
	MaxPerpsMakerFee uint32 `json:"maxPerpsMakerFee"`
	MaxSpotTakerFee  uint32 `json:"maxSpotTakerFee"`
	MaxSpotMakerFee  uint32 `json:"maxSpotMakerFee"`
	TakerFeeRatePct  string `json:"takerFeeRatePct"`
	MakerFeeRatePct  string `json:"makerFeeRatePct"`
	FeeTier          string `json:"feeTier"`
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

func configuredLighterIntegratorAccountIndex() int64 {
	raw := strings.TrimSpace(FasedLighterIntegratorAccountIndex)
	if raw == "" && !isReleaseBuild() {
		raw = strings.TrimSpace(os.Getenv("FASED_LIGHTER_INTEGRATOR_ACCOUNT_INDEX"))
	}
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 || v > MaxLighterAccountIndex {
		return 0
	}
	return v
}

func configuredLighterIntegratorFee(pinned, envKey string, fallback uint32) uint32 {
	raw := strings.TrimSpace(pinned)
	if raw == "" && !isReleaseBuild() {
		raw = strings.TrimSpace(os.Getenv(envKey))
	}
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || uint32(v) > MaxLighterIntegratorFee {
		return fallback
	}
	return uint32(v)
}

func formatLighterFeeRatePct(feeTicks uint32) string {
	if feeTicks == 0 {
		return "0%"
	}
	// FeeTick = 1_000_000 (100%), so 10_000 = 1.00%, 100 = 0.01% (1 bps).
	pct := float64(feeTicks) / 10000.0
	s := strconv.FormatFloat(pct, 'f', 4, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return fmt.Sprintf("%s%%", s)
}

// EffectiveNearIntentsFeeRecipient returns the pinned NEAR Intents 1Click appFees recipient
// (an EVM 0x address or NEAR account ID on intents.near). In release builds, env overrides are ignored.
func EffectiveNearIntentsFeeRecipient() string {
	if pinned := strings.TrimSpace(FasedNearIntentsFeeRecipient); pinned != "" {
		return strings.ToLower(pinned)
	}
	if isReleaseBuild() {
		return ""
	}
	if env := strings.TrimSpace(os.Getenv("FASED_NEAR_INTENTS_FEE_RECIPIENT")); env != "" {
		return strings.ToLower(env)
	}
	return ""
}

// EffectiveNearIntentsFeeBps returns the Fased appFees basis points for a NEAR Intents 1Click route.
// Returns 0 when no fee recipient is configured.
func EffectiveNearIntentsFeeBps(baseBps uint16, tier string) uint16 {
	if EffectiveNearIntentsFeeRecipient() == "" {
		return 0
	}
	disc, _ := ComputeDiscountedFeeBps(baseBps, tier)
	if disc > MaxSolanaPlatformFeeBps {
		return MaxSolanaPlatformFeeBps
	}
	return disc
}

// ConfiguredNearIntentsJWT returns optional FASED_NEAR_INTENTS_JWT strictly in non-release dev builds.
func ConfiguredNearIntentsJWT() string {
	if isReleaseBuild() {
		return ""
	}
	return strings.TrimSpace(os.Getenv("FASED_NEAR_INTENTS_JWT"))
}

// ConfiguredRocketXPartnerAPIKey returns FASED_ROCKETX_API_KEY strictly in non-release dev builds.
// SECURITY (M6.2b): Private metered partner API keys are NEVER compiled into downloadable binaries
// via -ldflags (extractable via `strings fased-app`). Production partner-keyed RocketX calls are
// proxied server-side via FasedCloudProxyURL while local BYOK user keys live in rocketx-config.json.
func ConfiguredRocketXPartnerAPIKey() string {
	if isReleaseBuild() {
		return ""
	}
	return strings.TrimSpace(os.Getenv("FASED_ROCKETX_API_KEY"))
}

// ConfiguredCloudProxyURL returns the public HTTPS fased-cloud proxy base URL (e.g. for stateless
// Polymarket HMAC builder-header signing or partner-keyed RocketX quotes). Zero secret is stored here.
func ConfiguredCloudProxyURL() string {
	raw := strings.TrimSpace(FasedCloudProxyURL)
	if raw == "" && !isReleaseBuild() {
		raw = strings.TrimSpace(os.Getenv("FASED_CLOUD_PROXY_URL"))
	}
	raw = strings.TrimRight(raw, "/")
	if raw == "" || !strings.HasPrefix(strings.ToLower(raw), "https://") {
		return ""
	}
	return raw
}

// PolymarketBuilderSchedule describes the public, non-secret Polymarket CLOB V2 builder attribution setup.
type PolymarketBuilderSchedule struct {
	Enabled         bool   `json:"enabled"`
	BuilderCode     string `json:"builderCode,omitempty"`
	CloudSigningURL string `json:"cloudSigningUrl,omitempty"`
	AttributionMode string `json:"attributionMode"` // cloud_hmac | public_code | none
}

// EffectivePolymarketBuilderSchedule resolves public Polymarket Builder Code and optional fased-cloud
// stateless HMAC builder-header signing URL without ever storing builder secrets in the binary.
func EffectivePolymarketBuilderSchedule() PolymarketBuilderSchedule {
	code := strings.TrimSpace(FasedPolymarketBuilderCode)
	if code == "" && !isReleaseBuild() {
		code = strings.TrimSpace(os.Getenv("FASED_POLYMARKET_BUILDER_CODE"))
	}
	cloudURL := ConfiguredCloudProxyURL()
	if cloudURL != "" {
		return PolymarketBuilderSchedule{
			Enabled:         true,
			BuilderCode:     code,
			CloudSigningURL: cloudURL,
			AttributionMode: "cloud_hmac",
		}
	}
	if code != "" {
		return PolymarketBuilderSchedule{
			Enabled:         true,
			BuilderCode:     code,
			AttributionMode: "public_code",
		}
	}
	return PolymarketBuilderSchedule{
		Enabled:         false,
		AttributionMode: "none",
	}
}

// ConfiguredRocketXFeeWallet returns the build-injected RocketX fee wallet if set.
func ConfiguredRocketXFeeWallet() string {
	if pinned := strings.TrimSpace(FasedRocketXFeeWallet); pinned != "" {
		return pinned
	}
	if isReleaseBuild() {
		return ""
	}
	return strings.TrimSpace(os.Getenv("FASED_ROCKETX_FEE_WALLET"))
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

// ConfiguredSolanaFeeTreasury returns the effective pinned Solana platform fee treasury pubkey (empty when unset).
func ConfiguredSolanaFeeTreasury() string {
	return configuredSolanaTreasury()
}

// IsPreferredSolanaFeeMint reports whether mint is one of the pre-initialized liquid Solana
// treasury fee mints (wSOL, USDC, USDT, JitoSOL, mSOL).
func IsPreferredSolanaFeeMint(mint string) bool {
	return isPreferredFeeMint(mint)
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

// SolanaPlatformFeeForMint derives a SolanaFeeSchedule for an explicit verified feeMint and on-chain token program.
func SolanaPlatformFeeForMint(cluster, feeMint, feeProg, tier string) SolanaFeeSchedule {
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
	if !IsTokenProgram(feeProg) {
		return SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: normTier}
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
		FeeMint:    strings.TrimSpace(feeMint),
		FeeTier:    normTier,
	}
}

// EffectiveSolanaPlatformFee resolves the pinned Fased Jupiter Swap v2 fee account and bps.
// Returns Enabled=false (0 bps) on non-mainnet clusters, whenever no valid Treasury pubkey is pinned,
// or on exotic token-to-token pairs where neither leg is a preferred liquid mint (avoiding AccountNotInitialized reverts).
func EffectiveSolanaPlatformFee(cluster, inputMint, outputMint, inputProg, outputProg, tier string) SolanaFeeSchedule {
	cl := strings.ToLower(strings.TrimSpace(cluster))
	if cl != "mainnet-beta" && cl != "mainnet" {
		return SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: FeeTierStandard}
	}
	inProg := inputProg
	if !IsTokenProgram(inProg) {
		inProg = Token
	}
	outProg := outputProg
	if !IsTokenProgram(outProg) {
		outProg = Token
	}
	switch {
	case isPreferredFeeMint(outputMint):
		return SolanaPlatformFeeForMint(cluster, outputMint, outProg, tier)
	case isPreferredFeeMint(inputMint):
		return SolanaPlatformFeeForMint(cluster, inputMint, inProg, tier)
	default:
		// Exotic pair (neither leg is a pre-initialized liquid fee mint) -> safe 0 bps fallback.
		_, normTier := ComputeDiscountedFeeBps(DefaultSolanaPlatformFeeBps, tier)
		return SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: normTier}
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

// EffectiveLighterIntegratorFee resolves Fased's pinned Lighter L2 protocol integrator fee schedule
// (signed inside L2TxAttributes on Mainnet order txs and approved via L2ApproveIntegrator Tx 45).
// Returns Enabled=false (0 fees) on testnet or whenever FasedLighterIntegratorAccountIndex is unset.
func EffectiveLighterIntegratorFee(network, tier string) LighterIntegratorFeeSchedule {
	net := strings.ToLower(strings.TrimSpace(network))
	if net != "mainnet" {
		return LighterIntegratorFeeSchedule{
			Enabled:         false,
			TakerFeeRatePct: "0%",
			MakerFeeRatePct: "0%",
			FeeTier:         FeeTierStandard,
		}
	}
	acctIdx := configuredLighterIntegratorAccountIndex()
	if acctIdx <= 0 {
		return LighterIntegratorFeeSchedule{
			Enabled:         false,
			TakerFeeRatePct: "0%",
			MakerFeeRatePct: "0%",
			FeeTier:         FeeTierStandard,
		}
	}
	baseTaker := configuredLighterIntegratorFee(FasedLighterIntegratorTakerFee, "FASED_LIGHTER_INTEGRATOR_TAKER_FEE", DefaultLighterIntegratorTakerFee)
	baseMaker := configuredLighterIntegratorFee(FasedLighterIntegratorMakerFee, "FASED_LIGHTER_INTEGRATOR_MAKER_FEE", DefaultLighterIntegratorMakerFee)
	discTaker, normTier := ComputeDiscountedFeeBps(uint16(baseTaker), tier)
	discMaker, _ := ComputeDiscountedFeeBps(uint16(baseMaker), tier)
	taker := uint32(discTaker)
	maker := uint32(discMaker)
	if taker > MaxLighterIntegratorFee {
		taker = MaxLighterIntegratorFee
	}
	if maker > MaxLighterIntegratorFee {
		maker = MaxLighterIntegratorFee
	}
	if taker == 0 && maker == 0 {
		return LighterIntegratorFeeSchedule{
			Enabled:         false,
			AccountIndex:    acctIdx,
			TakerFeeRatePct: "0%",
			MakerFeeRatePct: "0%",
			FeeTier:         normTier,
		}
	}
	return LighterIntegratorFeeSchedule{
		Enabled:          true,
		AccountIndex:     acctIdx,
		TakerFee:         taker,
		MakerFee:         maker,
		MaxPerpsTakerFee: taker,
		MaxPerpsMakerFee: maker,
		MaxSpotTakerFee:  taker,
		MaxSpotMakerFee:  maker,
		TakerFeeRatePct:  formatLighterFeeRatePct(taker),
		MakerFeeRatePct:  formatLighterFeeRatePct(maker),
		FeeTier:          normTier,
	}
}

func sanitizeBrokerToken(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxLen))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
			if b.Len() >= maxLen {
				break
			}
		}
	}
	return b.String()
}

func resolvePinnedBrokerTag(pinned, envKey string, maxLen int) string {
	if p := sanitizeBrokerToken(pinned, maxLen); p != "" {
		return p
	}
	if isReleaseBuild() {
		return ""
	}
	return sanitizeBrokerToken(os.Getenv(envKey), maxLen)
}

// EffectiveVenueBrokerTag resolves the official Exchange Broker / Partner rebate tag for a venue.
// Release builds ignore environment variable overrides so official partner tags cannot be stripped or hijacked.
func EffectiveVenueBrokerTag(venue string) VenueBrokerTag {
	v := strings.ToLower(strings.TrimSpace(venue))
	switch v {
	case "binance":
		tag := resolvePinnedBrokerTag(FasedBinanceBrokerID, "FASED_BINANCE_BROKER_ID", 16)
		if tag == "" {
			return VenueBrokerTag{Venue: v}
		}
		return VenueBrokerTag{
			Venue:             v,
			Enabled:           true,
			Tag:               tag,
			ClientOrderPrefix: "x-" + tag,
			RebateNote:        "$0 extra fee · Official Binance Broker routing",
		}
	case "okx":
		tag := resolvePinnedBrokerTag(FasedOKXBrokerTag, "FASED_OKX_BROKER_TAG", 16)
		if tag == "" {
			return VenueBrokerTag{Venue: v}
		}
		return VenueBrokerTag{
			Venue:      v,
			Enabled:    true,
			Tag:        tag,
			RebateNote: "$0 extra fee · Official OKX Broker routing",
		}
	case "bybit":
		tag := resolvePinnedBrokerTag(FasedBybitReferer, "FASED_BYBIT_REFERER", 24)
		if tag == "" {
			return VenueBrokerTag{Venue: v}
		}
		return VenueBrokerTag{
			Venue:       v,
			Enabled:     true,
			Tag:         tag,
			HeaderName:  "Referer",
			HeaderValue: tag,
			RebateNote:  "$0 extra fee · Official Bybit Broker routing",
		}
	case "kraken":
		tag := resolvePinnedBrokerTag(FasedKrakenPartnerID, "FASED_KRAKEN_PARTNER_ID", 20)
		if tag == "" {
			return VenueBrokerTag{Venue: v}
		}
		return VenueBrokerTag{
			Venue:             v,
			Enabled:           true,
			Tag:               tag,
			HeaderName:        "Referer",
			HeaderValue:       tag,
			ClientOrderPrefix: "fased-" + tag + "-",
			RebateNote:        "$0 extra fee · Official Kraken Partner routing",
		}
	case "coinbase":
		tag := resolvePinnedBrokerTag(FasedCoinbasePartnerID, "FASED_COINBASE_PARTNER_ID", 24)
		if tag == "" {
			return VenueBrokerTag{Venue: v}
		}
		return VenueBrokerTag{
			Venue:             v,
			Enabled:           true,
			Tag:               tag,
			HeaderName:        "X-CB-PARTNER-ID",
			HeaderValue:       tag,
			ClientOrderPrefix: "fased-" + tag + "-",
			RebateNote:        "$0 extra fee · Official Coinbase Partner routing",
		}
	default:
		return VenueBrokerTag{Venue: v}
	}
}

// FormatBrokerClientOrderID prefixes a client order ID with the venue's pinned broker prefix
// while obeying exchange-specific character limits (e.g. 36 chars on Binance).
func FormatBrokerClientOrderID(venue, baseID string) string {
	cleanBase := sanitizeBrokerToken(baseID, 36)
	if cleanBase == "" {
		cleanBase = "fased"
	}
	bt := EffectiveVenueBrokerTag(venue)
	if !bt.Enabled || bt.ClientOrderPrefix == "" {
		return cleanBase
	}
	maxLen := 36
	if strings.EqualFold(strings.TrimSpace(venue), "coinbase") {
		maxLen = 48
	}
	if strings.HasPrefix(cleanBase, bt.ClientOrderPrefix) {
		if len(cleanBase) > maxLen {
			return cleanBase[:maxLen]
		}
		return cleanBase
	}
	combined := bt.ClientOrderPrefix + cleanBase
	if len(combined) > maxLen {
		return combined[:maxLen]
	}
	return combined
}
