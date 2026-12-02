package onchain

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestSprint6BDeFiBuildersExactIDLsAndValidation(t *testing.T) {
	t.Parallel()
	owner := randomPub32(t)
	var bh [32]byte
	bh[0] = 0x42
	bh[31] = 0x99

	// 1. Meteora DLMM: SkipInitPosition=true omits initialize_position_pda & deduplicates same bin_array.
	mPool := MeteoraDLMMPoolMeta{
		LbPair:   MeteoraMainnetSOLUSDCDLMM,
		MintX:    SOL,
		MintY:    USDC,
		ReserveX: randomPubB58(t),
		ReserveY: randomPubB58(t),
		ActiveID: 10, // bins 5..14 all live inside bin array 0
		BinStep:  10,
	}
	msgExisting, err := BuildMeteoraDLMMAddLiquidityPDAMessage(MeteoraDLMMAddLiquidityParams{
		Owner:            owner,
		Blockhash:        bh,
		Pool:             mPool,
		AmountX:          200_000_000,
		LowerBinID:       5,
		Width:            10,
		SkipInitPosition: true,
	})
	if err != nil {
		t.Fatalf("BuildMeteoraDLMMAddLiquidityPDAMessage(SkipInitPosition): %v", err)
	}
	if bytes.Contains(msgExisting, discMeteoraInitPosPDA[:]) {
		t.Fatal("SkipInitPosition=true must omit initialize_position_pda instruction")
	}
	b64Existing, _ := WrapUnsignedLegacyMessagePacket(msgExisting, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(b64Existing, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.deposit", ExpectedProgramID: MeteoraDLMMProgram,
		InputMint: SOL, MaxInputRaw: 200_000_000,
	}); err != nil {
		t.Fatalf("strict validation of SkipInitPosition Meteora tx failed: %v", err)
	}

	// 2. Kamino Reserve decoder + SupplyV2 (existing obligation -> refresh_obligation + SysvarInstructions).
	rawReserve := make([]byte, 5300)
	mktPK, _ := mustKey32(KaminoMainnetMarket)
	usdcPK, _ := mustKey32(USDC)
	liqSup := randomPub32(t)
	colMint := randomPub32(t)
	colVault := randomPub32(t)
	scopeOr := randomPub32(t)
	copy(rawReserve[32:64], mktPK[:])
	copy(rawReserve[128:160], usdcPK[:])
	copy(rawReserve[160:192], liqSup[:])
	copy(rawReserve[2560:2592], colMint[:])
	copy(rawReserve[2600:2632], colVault[:])
	copy(rawReserve[5112:5144], scopeOr[:])
	decodedK, err := DecodeKaminoReserveAccount(KaminoMainnetUSDCReserve, rawReserve)
	if err != nil {
		t.Fatalf("DecodeKaminoReserveAccount: %v", err)
	}
	if decodedK.LendingMarket != KaminoMainnetMarket || decodedK.LiquidityMint != USDC || decodedK.ScopeOracle != Base58(scopeOr[:]) {
		t.Fatalf("unexpected decoded Kamino reserve: %+v", decodedK)
	}
	decodedK.Owner = owner
	decodedK.Blockhash = bh
	decodedK.Amount = 100_000_000
	decodedK.InitObligation = false
	kMsg, err := BuildKaminoSupplyV2Message(decodedK)
	if err != nil {
		t.Fatalf("BuildKaminoSupplyV2Message(existing obligation): %v", err)
	}
	if !bytes.Contains(kMsg, discKaminoRefreshOblig[:]) {
		t.Fatal("existing Kamino obligation deposit must emit refresh_obligation")
	}
	sysInstrPK, _ := mustKey32(SolanaSysvarInstructions)
	if !bytes.Contains(kMsg, sysInstrPK[:]) {
		t.Fatal("Kamino deposit_v2 must include SysvarInstructions")
	}
	kB64, _ := WrapUnsignedLegacyMessagePacket(kMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(kB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.supply", ExpectedProgramID: KaminoLendProgram,
		InputMint: USDC, MaxInputRaw: 100_000_000,
	}); err != nil {
		t.Fatalf("strict Kamino supply_v2 existing obligation failed: %v", err)
	}

	// 3. Raydium CLMM decrease_liquidity_v2 (liquidity=0 fee claim & non-zero withdrawal).
	rayClaimMsg, err := BuildRaydiumCLMMDecreaseLiquidityV2Message(CLMMLiquidityParams{
		Owner: owner, Blockhash: bh, PoolAddress: RaydiumMainnetSOLUSDCCLMM,
		PositionMint: randomPubB58(t), TokenVault0: randomPubB58(t), TokenVault1: randomPubB58(t),
		Mint0: SOL, Mint1: USDC, TickLower: -600, TickUpper: 600, TickSpacing: 10, Liquidity: 0,
	})
	if err != nil {
		t.Fatalf("BuildRaydiumCLMMDecreaseLiquidityV2Message: %v", err)
	}
	rayClaimB64, _ := WrapUnsignedLegacyMessagePacket(rayClaimMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(rayClaimB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.claim", ExpectedProgramID: RaydiumCLMMProgram,
	}); err != nil {
		t.Fatalf("strict Raydium CLMM fee claim validation failed: %v", err)
	}

	// 4. Orca Whirlpool: fail closed without PositionMint; collect_fees_v2 emits update_fees_and_rewards first; decrease_liquidity_v2 validates.
	if _, err := BuildOrcaWhirlpoolCollectFeesV2Message(CLMMLiquidityParams{
		Owner: owner, Blockhash: bh, PoolAddress: OrcaMainnetSOLUSDCWhirl,
		PositionAddr: randomPubB58(t), TokenVault0: randomPubB58(t), TokenVault1: randomPubB58(t),
		Mint0: SOL, Mint1: USDC,
	}); err == nil || !strings.Contains(err.Error(), "PositionMint") {
		t.Fatalf("expected PositionMint rejection, got %v", err)
	}
	orcaParams := CLMMLiquidityParams{
		Owner: owner, Blockhash: bh, PoolAddress: OrcaMainnetSOLUSDCWhirl,
		PositionAddr: randomPubB58(t), PositionMint: randomPubB58(t),
		TokenVault0: randomPubB58(t), TokenVault1: randomPubB58(t),
		Mint0: SOL, Mint1: USDC, TickLower: -640, TickUpper: 640, TickSpacing: 64, Liquidity: 50_000,
	}
	orcaCollect, err := BuildOrcaWhirlpoolCollectFeesV2Message(orcaParams)
	if err != nil {
		t.Fatalf("BuildOrcaWhirlpoolCollectFeesV2Message: %v", err)
	}
	idxUpdate := bytes.Index(orcaCollect, discOrcaUpdateFees[:])
	idxCollect := bytes.Index(orcaCollect, discOrcaCollectFeesV2[:])
	if idxUpdate < 0 || idxCollect < 0 || idxUpdate >= idxCollect {
		t.Fatalf("expected update_fees_and_rewards before collect_fees_v2 (idxUpdate=%d idxCollect=%d)", idxUpdate, idxCollect)
	}
	orcaDec, err := BuildOrcaWhirlpoolDecreaseLiquidityV2Message(orcaParams)
	if err != nil {
		t.Fatalf("BuildOrcaWhirlpoolDecreaseLiquidityV2Message: %v", err)
	}
	orcaDecB64, _ := WrapUnsignedLegacyMessagePacket(orcaDec, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(orcaDecB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.withdraw", ExpectedProgramID: OrcaWhirlpoolProgram,
	}); err != nil {
		t.Fatalf("strict Orca Whirlpool decrease_liquidity_v2 validation failed: %v", err)
	}
	// Sanity-check Raydium tick-array start index serialization helper.
	if got := clmmTickArrayStartIndex(-1, 60, 10); got != -600 {
		t.Fatalf("expected clmmTickArrayStartIndex(-1,60,10)=-600, got %d", got)
	}
	var chk [4]byte
	binary.LittleEndian.PutUint32(chk[:], uint32(clmmTickArrayStartIndex(600, 60, 10)))
	if binary.LittleEndian.Uint32(chk[:]) != 600 {
		t.Fatal("unexpected positive tick array start index")
	}
}
