package onchain

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

func b58TestKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return Base58(pub)
}

func TestWave6SolanaPlatformFeeAndAntiHijackWireValidation(t *testing.T) {
	treasury := b58TestKey(t)
	owner := b58TestKey(t)
	attacker := b58TestKey(t)

	// Unset treasury -> 0 bps cleanly.
	t.Setenv("FASED_SOLANA_FEE_TREASURY", "")
	if s := EffectiveSolanaPlatformFee("mainnet-beta", SOL, USDC, Token, Token, FeeTierStandard); s.Enabled || s.FeeBps != 0 {
		t.Fatalf("expected disabled fee when treasury unset, got %+v", s)
	}

	// Devnet never charges fees even when treasury is set.
	t.Setenv("FASED_SOLANA_FEE_TREASURY", treasury)
	if s := EffectiveSolanaPlatformFee("devnet", SOL, USDC, Token, Token, FeeTierStandard); s.Enabled || s.FeeBps != 0 {
		t.Fatalf("expected disabled fee on devnet, got %+v", s)
	}

	// Mainnet schedules across tiers.
	std := EffectiveSolanaPlatformFee("mainnet-beta", SOL, USDC, Token, Token, FeeTierStandard)
	if !std.Enabled || std.FeeBps != 50 || std.FeeOwner != treasury || std.FeeAccount == "" {
		t.Fatalf("unexpected standard schedule: %+v", std)
	}
	staker := EffectiveSolanaPlatformFee("mainnet-beta", SOL, USDC, Token, Token, FeeTierWensatStaker)
	if !staker.Enabled || staker.FeeBps != 25 {
		t.Fatalf("expected 50%% discount (25 bps) for wensat_staker, got %+v", staker)
	}
	pro := EffectiveSolanaPlatformFee("mainnet-beta", SOL, USDC, Token, Token, FeeTierFcodePro)
	if pro.Enabled || pro.FeeBps != 0 {
		t.Fatalf("expected 0 bps for fcode_pro, got %+v", pro)
	}

	// Wire-level RouteV2 fee account verification & anti-hijack guard.
	srcATA, _ := TokenAccount(owner, SOL)
	dstATA, _ := TokenAccount(owner, USDC)
	attackerATA, _ := TokenAccount(attacker, USDC)

	makeSwapData := func(feeBps uint16) string {
		d := make([]byte, 39)
		copy(d[:8], routeV2[:])
		binary.LittleEndian.PutUint64(d[8:], 100_000_000)
		binary.LittleEndian.PutUint64(d[16:], 10_500_000)
		binary.LittleEndian.PutUint16(d[24:], 50)
		binary.LittleEndian.PutUint16(d[26:], feeBps)
		binary.LittleEndian.PutUint32(d[30:], 1)
		return base64.StdEncoding.EncodeToString(d)
	}

	validQuote := Quote{
		Owner:          owner,
		InputMint:      SOL,
		OutputMint:     USDC,
		Amount:         "100000000",
		Output:         "10500000",
		MinimumOutput:  "10000000",
		SlippageBPS:    50,
		PlatformFeeBPS: 20,
		FeeOwner:       treasury,
		FeeAccount:     std.FeeAccount,
		Instructions: []Instruction{{
			ProgramID: Jupiter,
			Accounts: []Meta{
				{Pubkey: owner, IsSigner: true, IsWritable: true},
				{Pubkey: srcATA, IsWritable: true},
				{Pubkey: dstATA, IsWritable: true},
				{Pubkey: SOL},
				{Pubkey: USDC},
				{Pubkey: Token},
				{Pubkey: Token},
				{Pubkey: std.FeeAccount, IsWritable: true},
				{Pubkey: EventAuthority},
				{Pubkey: Jupiter},
			},
			Data: makeSwapData(20),
		}},
	}
	if err := ValidateInstructions(validQuote); err != nil {
		t.Fatalf("valid RouteV2 platform fee quote rejected: %v", err)
	}

	// Hijacked fee account pointing to attacker ATA MUST fail closed!
	hijacked := validQuote
	hijacked.FeeAccount = attackerATA
	hijacked.Instructions = []Instruction{{
		ProgramID: Jupiter,
		Accounts:  append([]Meta(nil), validQuote.Instructions[0].Accounts...),
		Data:      validQuote.Instructions[0].Data,
	}}
	hijacked.Instructions[0].Accounts[7].Pubkey = attackerATA
	if err := ValidateInstructions(hijacked); err == nil || !strings.Contains(err.Error(), "feeOwner") {
		t.Fatalf("expected hijacked feeAccount to fail closed, got %v", err)
	}

	// Excessive platformFeeBps (> 100) MUST fail closed!
	excessive := validQuote
	excessive.PlatformFeeBPS = 150
	excessive.Instructions = []Instruction{{
		ProgramID: Jupiter,
		Accounts:  validQuote.Instructions[0].Accounts,
		Data:      makeSwapData(150),
	}}
	if err := ValidateInstructions(excessive); err == nil || !strings.Contains(err.Error(), "ceiling") {
		t.Fatalf("expected >100 bps fee ceiling rejection, got %v", err)
	}

	// Hyperliquid builder fee schedule check.
	builderAddr := "0x111122223333444455556666777788889999aaaa"
	t.Setenv("FASED_HL_BUILDER_ADDRESS", builderAddr)
	hl := EffectiveHyperliquidBuilderFee("mainnet", FeeTierStandard)
	if !hl.Enabled || hl.FeeTenthsBps != 30 || hl.BuilderAddress != builderAddr {
		t.Fatalf("unexpected HL builder schedule: %+v", hl)
	}
	if hlTest := EffectiveHyperliquidBuilderFee("testnet", FeeTierStandard); hlTest.Enabled {
		t.Fatalf("expected disabled HL builder fee on testnet, got %+v", hlTest)
	}
}

func TestReleaseFeePinningIgnoresEnvOverride(t *testing.T) {
	pinnedSol := b58TestKey(t)
	attackerSol := b58TestKey(t)
	pinnedHL := "0x1111111111111111111111111111111111111111"
	attackerHL := "0x9999999999999999999999999999999999999999"

	origRel, origSol, origHL := FasedReleaseBuild, FasedSolanaFeeTreasury, FasedHyperliquidBuilderAddress
	t.Cleanup(func() {
		FasedReleaseBuild = origRel
		FasedSolanaFeeTreasury = origSol
		FasedHyperliquidBuilderAddress = origHL
	})

	// 1. Pinned compile-time constants MUST strictly ignore env overrides.
	FasedReleaseBuild = "true"
	FasedSolanaFeeTreasury = pinnedSol
	FasedHyperliquidBuilderAddress = pinnedHL
	t.Setenv("FASED_SOLANA_FEE_TREASURY", attackerSol)
	t.Setenv("FASED_HL_BUILDER_ADDRESS", attackerHL)

	solSched := EffectiveSolanaPlatformFee("mainnet-beta", SOL, USDC, Token, Token, FeeTierStandard)
	if !solSched.Enabled || solSched.FeeOwner != pinnedSol || solSched.FeeBps != 50 {
		t.Fatalf("SECURITY FAILURE: env overrode pinned Solana treasury: %+v", solSched)
	}
	hlSched := EffectiveHyperliquidBuilderFee("mainnet", FeeTierStandard)
	if !hlSched.Enabled || hlSched.BuilderAddress != pinnedHL || hlSched.FeeTenthsBps != 30 {
		t.Fatalf("SECURITY FAILURE: env overrode pinned Hyperliquid builder: %+v", hlSched)
	}

	// 2. Release build with empty compile-time constants MUST ignore env injection too.
	FasedSolanaFeeTreasury = ""
	FasedHyperliquidBuilderAddress = ""
	if s := EffectiveSolanaPlatformFee("mainnet-beta", SOL, USDC, Token, Token, FeeTierStandard); s.Enabled {
		t.Fatalf("SECURITY FAILURE: release build accepted env Solana treasury injection: %+v", s)
	}
	if s := EffectiveHyperliquidBuilderFee("mainnet", FeeTierStandard); s.Enabled {
		t.Fatalf("SECURITY FAILURE: release build accepted env Hyperliquid builder injection: %+v", s)
	}
}

func TestVenueBrokerTagReleasePinningAndFormatting(t *testing.T) {
	origRel := FasedReleaseBuild
	origBin, origOKX, origByb, origKra, origCB :=
		FasedBinanceBrokerID, FasedOKXBrokerTag, FasedBybitReferer, FasedKrakenPartnerID, FasedCoinbasePartnerID
	t.Cleanup(func() {
		FasedReleaseBuild = origRel
		FasedBinanceBrokerID = origBin
		FasedOKXBrokerTag = origOKX
		FasedBybitReferer = origByb
		FasedKrakenPartnerID = origKra
		FasedCoinbasePartnerID = origCB
	})

	// 1. Dev build reads env broker tags cleanly and formats Binance 36-char clientOrderId.
	FasedReleaseBuild = ""
	FasedBinanceBrokerID = ""
	FasedOKXBrokerTag = ""
	FasedBybitReferer = ""
	FasedKrakenPartnerID = ""
	FasedCoinbasePartnerID = ""
	t.Setenv("FASED_BINANCE_BROKER_ID", "FASED99")
	t.Setenv("FASED_OKX_BROKER_TAG", "fasedokx01")
	t.Setenv("FASED_BYBIT_REFERER", "FASED_BYBIT")
	t.Setenv("FASED_KRAKEN_PARTNER_ID", "fasedkrk")
	t.Setenv("FASED_COINBASE_PARTNER_ID", "fasedcb")

	if bt := EffectiveVenueBrokerTag("binance"); !bt.Enabled || bt.ClientOrderPrefix != "x-FASED99" {
		t.Fatalf("unexpected binance tag: %+v", bt)
	}
	cid := FormatBrokerClientOrderID("binance", "order12345678901234567890123456789012345")
	if !strings.HasPrefix(cid, "x-FASED99") || len(cid) > 36 {
		t.Fatalf("unexpected binance clientOrderId %q (len=%d)", cid, len(cid))
	}
	if bt := EffectiveVenueBrokerTag("okx"); !bt.Enabled || bt.Tag != "fasedokx01" {
		t.Fatalf("unexpected okx tag: %+v", bt)
	}
	if bt := EffectiveVenueBrokerTag("bybit"); !bt.Enabled || bt.HeaderName != "Referer" || bt.HeaderValue != "FASED_BYBIT" {
		t.Fatalf("unexpected bybit tag: %+v", bt)
	}
	if bt := EffectiveVenueBrokerTag("coinbase"); !bt.Enabled || bt.HeaderName != "X-CB-PARTNER-ID" {
		t.Fatalf("unexpected coinbase tag: %+v", bt)
	}
	// Lighter uses signed protocol L2TxAttributes integrator fees, never an HTTP header.
	if bt := EffectiveVenueBrokerTag("lighter"); bt.Enabled || bt.HeaderName != "" {
		t.Fatalf("expected lighter HTTP broker header removed, got %+v", bt)
	}

	// 2. Release build pins compile-time constants and strictly ignores attacker env overrides.
	FasedReleaseBuild = "true"
	FasedBinanceBrokerID = "OFFICIALBIN"
	FasedOKXBrokerTag = ""
	if bt := EffectiveVenueBrokerTag("binance"); !bt.Enabled || bt.Tag != "OFFICIALBIN" {
		t.Fatalf("SECURITY FAILURE: env overrode pinned binance broker tag: %+v", bt)
	}
	if bt := EffectiveVenueBrokerTag("okx"); bt.Enabled {
		t.Fatalf("SECURITY FAILURE: release build accepted env OKX broker tag: %+v", bt)
	}
}

func TestPolymarketBuilderScheduleAndM62bNoBinaryRocketXSecret(t *testing.T) {
	origRel := FasedReleaseBuild
	origPoly := FasedPolymarketBuilderCode
	origCloud := FasedCloudProxyURL
	t.Cleanup(func() {
		FasedReleaseBuild = origRel
		FasedPolymarketBuilderCode = origPoly
		FasedCloudProxyURL = origCloud
	})

	// Release builds must never accept env-injected RocketX API keys.
	FasedReleaseBuild = "true"
	t.Setenv("FASED_ROCKETX_API_KEY", "should-be-ignored-in-release")
	if got := ConfiguredRocketXPartnerAPIKey(); got != "" {
		t.Fatalf("SECURITY FAILURE: release build returned RocketX env secret: %q", got)
	}

	// Public Polymarket builder code works cleanly in release builds.
	FasedPolymarketBuilderCode = "0x0000000000000000000000000000000000000000000000000000000000fased1"
	FasedCloudProxyURL = ""
	sched := EffectivePolymarketBuilderSchedule()
	if !sched.Enabled || sched.AttributionMode != "public_code" || sched.BuilderCode != FasedPolymarketBuilderCode {
		t.Fatalf("unexpected public_code polymarket schedule: %+v", sched)
	}

	// Optional HTTPS fased-cloud proxy upgrades attribution mode to stateless remote cloud_hmac.
	FasedCloudProxyURL = "https://cloud.fased.ai"
	schedCloud := EffectivePolymarketBuilderSchedule()
	if !schedCloud.Enabled || schedCloud.AttributionMode != "cloud_hmac" || schedCloud.CloudSigningURL != "https://cloud.fased.ai" {
		t.Fatalf("unexpected cloud_hmac polymarket schedule: %+v", schedCloud)
	}

	// Non-HTTPS proxy URLs must be rejected fail-closed.
	FasedCloudProxyURL = "http://insecure.example.com"
	if got := ConfiguredCloudProxyURL(); got != "" {
		t.Fatalf("expected non-https cloud proxy URL rejected, got %q", got)
	}
}

func TestLighterProtocolIntegratorFeeScheduleAndReleasePinning(t *testing.T) {
	origRel := FasedReleaseBuild
	origIdx, origTaker, origMaker := FasedLighterIntegratorAccountIndex, FasedLighterIntegratorTakerFee, FasedLighterIntegratorMakerFee
	t.Cleanup(func() {
		FasedReleaseBuild = origRel
		FasedLighterIntegratorAccountIndex = origIdx
		FasedLighterIntegratorTakerFee = origTaker
		FasedLighterIntegratorMakerFee = origMaker
	})

	// 1. Unset -> disabled cleanly.
	FasedReleaseBuild = ""
	FasedLighterIntegratorAccountIndex = ""
	FasedLighterIntegratorTakerFee = ""
	FasedLighterIntegratorMakerFee = ""
	t.Setenv("FASED_LIGHTER_INTEGRATOR_ACCOUNT_INDEX", "")
	if s := EffectiveLighterIntegratorFee("mainnet", FeeTierStandard); s.Enabled || s.AccountIndex != 0 {
		t.Fatalf("expected disabled schedule when unset, got %+v", s)
	}

	// 2. Dev env configures mainnet integrator fee (3 bps taker / 1 bps maker), testnet stays 0.
	t.Setenv("FASED_LIGHTER_INTEGRATOR_ACCOUNT_INDEX", "424242")
	t.Setenv("FASED_LIGHTER_INTEGRATOR_TAKER_FEE", "300")
	t.Setenv("FASED_LIGHTER_INTEGRATOR_MAKER_FEE", "100")
	if s := EffectiveLighterIntegratorFee("testnet", FeeTierStandard); s.Enabled || s.TakerFee != 0 {
		t.Fatalf("expected disabled integrator fee on testnet, got %+v", s)
	}
	std := EffectiveLighterIntegratorFee("mainnet", FeeTierStandard)
	if !std.Enabled || std.AccountIndex != 424242 || std.TakerFee != 300 || std.MakerFee != 100 || std.TakerFeeRatePct != "0.03%" || std.MakerFeeRatePct != "0.01%" {
		t.Fatalf("unexpected mainnet standard lighter schedule: %+v", std)
	}
	staker := EffectiveLighterIntegratorFee("mainnet", FeeTierWensatStaker)
	if !staker.Enabled || staker.TakerFee != 150 || staker.MakerFee != 50 {
		t.Fatalf("unexpected staker lighter schedule: %+v", staker)
	}
	pro := EffectiveLighterIntegratorFee("mainnet", FeeTierFcodePro)
	if pro.Enabled || pro.TakerFee != 0 || pro.MakerFee != 0 {
		t.Fatalf("unexpected pro lighter schedule: %+v", pro)
	}

	// 3. Release builds strictly pin compile-time -ldflags and reject attacker env overrides.
	FasedReleaseBuild = "true"
	FasedLighterIntegratorAccountIndex = "77777"
	FasedLighterIntegratorTakerFee = "250"
	FasedLighterIntegratorMakerFee = "50"
	t.Setenv("FASED_LIGHTER_INTEGRATOR_ACCOUNT_INDEX", "999999")
	t.Setenv("FASED_LIGHTER_INTEGRATOR_TAKER_FEE", "999")
	pinned := EffectiveLighterIntegratorFee("mainnet", FeeTierStandard)
	if !pinned.Enabled || pinned.AccountIndex != 77777 || pinned.TakerFee != 250 || pinned.MakerFee != 50 {
		t.Fatalf("SECURITY FAILURE: env overrode pinned Lighter integrator schedule: %+v", pinned)
	}
	FasedLighterIntegratorAccountIndex = ""
	if s := EffectiveLighterIntegratorFee("mainnet", FeeTierStandard); s.Enabled {
		t.Fatalf("SECURITY FAILURE: release build accepted env Lighter integrator injection: %+v", s)
	}
}

func TestNearIntentsFeeRecipientAndTierSchedule(t *testing.T) {
	origRel := FasedReleaseBuild
	origRecip := FasedNearIntentsFeeRecipient
	t.Cleanup(func() {
		FasedReleaseBuild = origRel
		FasedNearIntentsFeeRecipient = origRecip
	})

	FasedReleaseBuild = ""
	FasedNearIntentsFeeRecipient = ""
	t.Setenv("FASED_NEAR_INTENTS_FEE_RECIPIENT", "")
	if got := EffectiveNearIntentsFeeRecipient(); got != "" {
		t.Fatalf("expected empty recipient when unset, got %q", got)
	}
	if bps := EffectiveNearIntentsFeeBps(DefaultPrivateSendFeeBps, FeeTierStandard); bps != 0 {
		t.Fatalf("expected 0 bps when recipient unset, got %d", bps)
	}

	// Dev env accepts 0x EVM address (lowercased) or NEAR account ID.
	t.Setenv("FASED_NEAR_INTENTS_FEE_RECIPIENT", "0x226BCE46F56AA7AD74399555E987EC9B03057BF1")
	if got := EffectiveNearIntentsFeeRecipient(); got != "0x226bce46f56aa7ad74399555e987ec9b03057bf1" {
		t.Fatalf("unexpected lowercased EVM recipient: %q", got)
	}
	if bps := EffectiveNearIntentsFeeBps(DefaultPrivateSendFeeBps, FeeTierStandard); bps != 35 {
		t.Fatalf("expected 35 bps standard, got %d", bps)
	}
	if bps := EffectiveNearIntentsFeeBps(DefaultPrivateSendFeeBps, FeeTierWensatStaker); bps != 17 {
		t.Fatalf("expected 17 bps staker (50%% off), got %d", bps)
	}
	if bps := EffectiveNearIntentsFeeBps(DefaultPrivateSendFeeBps, FeeTierFcodePro); bps != 0 {
		t.Fatalf("expected 0 bps fcode_pro, got %d", bps)
	}

	// Release builds pin compile-time -ldflags and reject env override.
	FasedReleaseBuild = "true"
	FasedNearIntentsFeeRecipient = "treasury.near"
	t.Setenv("FASED_NEAR_INTENTS_FEE_RECIPIENT", "attacker.near")
	if got := EffectiveNearIntentsFeeRecipient(); got != "treasury.near" {
		t.Fatalf("SECURITY FAILURE: env overrode pinned NEAR Intents recipient: %q", got)
	}
}
