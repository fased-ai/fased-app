package onchain

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

func buildCustomDeFiTestTx(t *testing.T, feePayer [32]byte, extraAccounts [][32]byte, ixs []struct {
	progIdx byte
	accts   []byte
	data    []byte
}) string {
	t.Helper()
	var bh [32]byte
	bh[0] = 0x42
	bh[31] = 0x99

	accounts := make([][32]byte, 0, 1+len(extraAccounts))
	accounts = append(accounts, feePayer)
	accounts = append(accounts, extraAccounts...)

	msg := make([]byte, 0, 512)
	msg = append(msg, 1, 0, 0)
	msg = append(msg, short(len(accounts))...)
	for _, a := range accounts {
		msg = append(msg, a[:]...)
	}
	msg = append(msg, bh[:]...)
	msg = append(msg, short(len(ixs))...)
	for _, ix := range ixs {
		msg = append(msg, ix.progIdx)
		msg = append(msg, short(len(ix.accts))...)
		msg = append(msg, ix.accts...)
		msg = append(msg, short(len(ix.data))...)
		msg = append(msg, ix.data...)
	}

	pkt := make([]byte, 0, 1+64+len(msg))
	pkt = append(pkt, 1)
	pkt = append(pkt, make([]byte, 64)...)
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt)
}

func randomPub32(t *testing.T) [32]byte {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var out [32]byte
	copy(out[:], pub)
	return out
}

func randomPubB58(t *testing.T) string {
	t.Helper()
	pk := randomPub32(t)
	return Base58(pk[:])
}

func TestExtractAndValidateSolanaDeFiStrictAndBuilders(t *testing.T) {
	t.Parallel()
	owner := randomPub32(t)
	var bh [32]byte
	bh[0] = 0x77
	bh[31] = 0x11

	// 1. Jito Stake Pool DepositSolWithSlippage + WithdrawSolWithSlippage round-trip through strict validator.
	rawPool := make([]byte, 280)
	rawPool[0] = 1
	reservePK := randomPub32(t)
	poolMintPK, _ := mustKey32(JitoSOLMainnetMint)
	mgrFeePK := randomPub32(t)
	tokPK, _ := mustKey32(Token)
	copy(rawPool[130:162], reservePK[:])
	copy(rawPool[162:194], poolMintPK[:])
	copy(rawPool[194:226], mgrFeePK[:])
	copy(rawPool[226:258], tokPK[:])
	binary.LittleEndian.PutUint64(rawPool[258:266], 1_100_000_000_000) // 1100 SOL
	binary.LittleEndian.PutUint64(rawPool[266:274], 1_000_000_000_000) // 1000 JitoSOL

	jPool, err := DecodeJitoStakePoolAccount(JitoMainnetStakePool, rawPool)
	if err != nil {
		t.Fatalf("DecodeJitoStakePoolAccount: %v", err)
	}
	expOut, minOut := QuoteJitoDepositOut(jPool, 1_100_000_000, 50)
	if expOut != 1_000_000_000 || minOut != 995_000_000 {
		t.Fatalf("unexpected Jito quote: exp=%d min=%d", expOut, minOut)
	}
	jitoDepMsg, err := BuildJitoDepositSolWithSlippageMessage(JitoStakeParams{
		Owner: owner, Blockhash: bh, Pool: jPool, AmountIn: 1_100_000_000, MinAmountOut: minOut, CreateATA: true,
	})
	if err != nil {
		t.Fatalf("BuildJitoDepositSolWithSlippageMessage: %v", err)
	}
	jitoDepB64, _ := WrapUnsignedLegacyMessagePacket(jitoDepMsg, 1)
	if pkt, err := ExtractAndValidateSolanaDeFiPacketStrict(jitoDepB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.stake", ExpectedProgramID: JitoStakePoolProgram,
		InputMint: SOL, OutputMint: JitoSOLMainnetMint, MaxInputRaw: 1_100_000_000, MinOutputRaw: minOut,
	}); err != nil || len(pkt.Message) == 0 {
		t.Fatalf("strict Jito deposit validation failed: %v", err)
	}
	// Exceeding MaxInputRaw MUST fail closed.
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(jitoDepB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.stake", ExpectedProgramID: JitoStakePoolProgram,
		InputMint: SOL, MaxInputRaw: 500_000_000,
	}); err == nil || !strings.Contains(err.Error(), "exceeds reviewed cap") {
		t.Fatalf("expected Jito cap rejection, got %v", err)
	}
	// Jito WithdrawSolWithSlippage round-trip.
	jitoWdMsg, err := BuildJitoWithdrawSolWithSlippageMessage(JitoStakeParams{
		Owner: owner, Blockhash: bh, Pool: jPool, AmountIn: 500_000_000, MinAmountOut: 540_000_000,
	})
	if err != nil {
		t.Fatalf("BuildJitoWithdrawSolWithSlippageMessage: %v", err)
	}
	jitoWdB64, _ := WrapUnsignedLegacyMessagePacket(jitoWdMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(jitoWdB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.withdraw", ExpectedProgramID: JitoStakePoolProgram,
		InputMint: JitoSOLMainnetMint, OutputMint: SOL, MaxInputRaw: 500_000_000, MinOutputRaw: 540_000_000,
	}); err != nil {
		t.Fatalf("strict Jito withdraw validation failed: %v", err)
	}

	// 2. Marinade deposit + liquid_unstake round-trip through strict validator.
	marDepMsg, err := BuildMarinadeDepositMessage(MarinadeTxParams{
		Owner: owner, Blockhash: bh, State: DefaultMainnetMarinadeState(), AmountIn: 2_000_000_000, CreateATA: true,
	})
	if err != nil {
		t.Fatalf("BuildMarinadeDepositMessage: %v", err)
	}
	marDepB64, _ := WrapUnsignedLegacyMessagePacket(marDepMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(marDepB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.stake", ExpectedProgramID: MarinadeFinanceProgram,
		InputMint: SOL, MaxInputRaw: 2_000_000_000,
	}); err != nil {
		t.Fatalf("strict Marinade deposit validation failed: %v", err)
	}
	marUnstakeMsg, err := BuildMarinadeLiquidUnstakeMessage(MarinadeTxParams{
		Owner: owner, Blockhash: bh, State: DefaultMainnetMarinadeState(), AmountIn: 1_000_000_000,
	})
	if err != nil {
		t.Fatalf("BuildMarinadeLiquidUnstakeMessage: %v", err)
	}
	marUnstakeB64, _ := WrapUnsignedLegacyMessagePacket(marUnstakeMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(marUnstakeB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.withdraw", ExpectedProgramID: MarinadeFinanceProgram,
		InputMint: MarinadeMSOLMainnetMint, MaxInputRaw: 1_000_000_000,
	}); err != nil {
		t.Fatalf("strict Marinade liquid_unstake validation failed: %v", err)
	}

	// 3. Meteora DLMM 1-signer PDA deposit, remove, & claim_fee2 round-trip through strict validator.
	mPool := MeteoraDLMMPoolMeta{
		LbPair:   MeteoraMainnetSOLUSDCDLMM,
		MintX:    SOL,
		MintY:    USDC,
		ReserveX: randomPubB58(t),
		ReserveY: randomPubB58(t),
		ActiveID: -1200,
		BinStep:  4,
	}
	mDepMsg, err := BuildMeteoraDLMMAddLiquidityPDAMessage(MeteoraDLMMAddLiquidityParams{
		Owner: owner, Blockhash: bh, Pool: mPool, AmountX: 1_000_000_000, AmountY: 150_000_000,
		LowerBinID: -1210, Width: 20, MaxActiveBinSlippage: 10,
	})
	if err != nil {
		t.Fatalf("BuildMeteoraDLMMAddLiquidityPDAMessage: %v", err)
	}
	mDepB64, _ := WrapUnsignedLegacyMessagePacket(mDepMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(mDepB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.deposit", ExpectedProgramID: MeteoraDLMMProgram,
		InputMint: SOL, MaxInputRaw: 1_000_000_000,
	}); err != nil {
		t.Fatalf("strict Meteora DLMM deposit validation failed: %v", err)
	}
	// Exceeding WSOL wrap cap MUST fail closed!
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(mDepB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.deposit", ExpectedProgramID: MeteoraDLMMProgram,
		InputMint: SOL, MaxInputRaw: 250_000_000,
	}); err == nil || !strings.Contains(err.Error(), "WSOL wrap") {
		t.Fatalf("expected WSOL wrap cap rejection, got %v", err)
	}
	posAddr, _ := DeriveMeteoraDLMMPositionPDA(mPool.LbPair, owner, -1210, 20)
	mRmMsg, err := BuildMeteoraDLMMRemoveLiquidityMessage(owner, bh, mPool, posAddr, -1210, -1191, 10_000, 0, 0)
	if err != nil {
		t.Fatalf("BuildMeteoraDLMMRemoveLiquidityMessage: %v", err)
	}
	mRmB64, _ := WrapUnsignedLegacyMessagePacket(mRmMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(mRmB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.withdraw", ExpectedProgramID: MeteoraDLMMProgram,
	}); err != nil {
		t.Fatalf("strict Meteora DLMM remove validation failed: %v", err)
	}
	mClaimMsg, err := BuildMeteoraDLMMClaimFeeMessage(owner, bh, mPool, posAddr, -1210, -1191, 0, 0)
	if err != nil {
		t.Fatalf("BuildMeteoraDLMMClaimFeeMessage: %v", err)
	}
	mClaimB64, _ := WrapUnsignedLegacyMessagePacket(mClaimMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(mClaimB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.claim", ExpectedProgramID: MeteoraDLMMProgram,
	}); err != nil {
		t.Fatalf("strict Meteora DLMM claim_fee2 validation failed: %v", err)
	}

	// 4. Kamino Lend supply_v2 + withdraw_v2 round-trip through strict validator.
	kParams := KaminoReserveParams{
		Owner:                  owner,
		Blockhash:              bh,
		LendingMarket:          KaminoMainnetMarket,
		Reserve:                KaminoMainnetUSDCReserve,
		LiquidityMint:          USDC,
		ReserveLiquiditySupply: randomPubB58(t),
		ReserveCollateralMint:  randomPubB58(t),
		ReserveCollateralVault: randomPubB58(t),
		Amount:                 250_000_000,
		InitObligation:         true,
	}
	kSupMsg, err := BuildKaminoSupplyV2Message(kParams)
	if err != nil {
		t.Fatalf("BuildKaminoSupplyV2Message: %v", err)
	}
	kSupB64, _ := WrapUnsignedLegacyMessagePacket(kSupMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(kSupB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.supply", ExpectedProgramID: KaminoLendProgram,
		InputMint: USDC, MaxInputRaw: 250_000_000,
	}); err != nil {
		t.Fatalf("strict Kamino supply_v2 validation failed: %v", err)
	}
	kWdMsg, err := BuildKaminoWithdrawV2Message(kParams)
	if err != nil {
		t.Fatalf("BuildKaminoWithdrawV2Message: %v", err)
	}
	kWdB64, _ := WrapUnsignedLegacyMessagePacket(kWdMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(kWdB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.withdraw", ExpectedProgramID: KaminoLendProgram,
		OutputMint: USDC,
	}); err != nil {
		t.Fatalf("strict Kamino withdraw_v2 validation failed: %v", err)
	}

	// 5. Raydium CLMM co-signed Token-2022 NFT open_position + Orca Whirlpool collect_fees_v2 round-trip.
	rayB64, nftMint, err := BuildRaydiumCLMMOpenPositionNFTPacket(CLMMLiquidityParams{
		Owner: owner, Blockhash: bh, PoolAddress: RaydiumMainnetSOLUSDCCLMM,
		TokenVault0: randomPubB58(t), TokenVault1: randomPubB58(t),
		Mint0: SOL, Mint1: USDC, TickLower: -100, TickUpper: 100, Liquidity: 1000,
		Amount0Bound: 1_000_000_000, Amount1Bound: 150_000_000,
	})
	if err != nil || nftMint == "" {
		t.Fatalf("BuildRaydiumCLMMOpenPositionNFTPacket: err=%v nft=%s", err, nftMint)
	}
	if pkt, err := ExtractAndValidateSolanaDeFiPacketStrict(rayB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.deposit", ExpectedProgramID: RaydiumCLMMProgram,
		InputMint: SOL, MaxInputRaw: 1_000_000_000,
	}); err != nil || pkt.RequiredSignatures != 2 {
		t.Fatalf("strict Raydium CLMM co-signed NFT validation failed: pkt=%+v err=%v", pkt, err)
	}
	orcaMsg, err := BuildOrcaWhirlpoolCollectFeesV2Message(CLMMLiquidityParams{
		Owner: owner, Blockhash: bh, PoolAddress: OrcaMainnetSOLUSDCWhirl,
		PositionAddr: randomPubB58(t),
		PositionMint: randomPubB58(t),
		TokenVault0:  randomPubB58(t), TokenVault1: randomPubB58(t),
		Mint0: SOL, Mint1: USDC,
	})
	if err != nil {
		t.Fatalf("BuildOrcaWhirlpoolCollectFeesV2Message: %v", err)
	}
	orcaB64, _ := WrapUnsignedLegacyMessagePacket(orcaMsg, 1)
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(orcaB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.claim", ExpectedProgramID: OrcaWhirlpoolProgram,
	}); err != nil {
		t.Fatalf("strict Orca Whirlpool collect_fees_v2 validation failed: %v", err)
	}

	// 6. Security rejections: unknown discriminator, smuggled Jupiter, ATA for attacker, cumulative CreateAccount > 0.1 SOL, wrong op.
	meteoraPK, _ := mustKey32(MeteoraDLMMProgram)
	jupPK, _ := mustKey32(Jupiter)
	ataPK, _ := mustKey32(AssociatedToken)
	sysPK, _ := mustKey32(System)
	attacker := randomPub32(t)

	// 6a. Unknown DeFi discriminator MUST be rejected.
	badDiscTx := buildCustomDeFiTestTx(t, owner, [][32]byte{meteoraPK}, []struct {
		progIdx byte
		accts   []byte
		data    []byte
	}{{progIdx: 1, accts: []byte{0}, data: []byte{0xde, 0xad, 0xbe, 0xef, 1, 2, 3, 4}}})
	if _, err := ExtractAndValidateSolanaDeFiPacket(badDiscTx, owner, MeteoraDLMMProgram); err == nil || !strings.Contains(err.Error(), "disallowed Meteora DLMM instruction discriminator") {
		t.Fatalf("expected unknown discriminator rejection, got %v", err)
	}

	// 6b. Smuggled Jupiter inside DeFi tx MUST be rejected!
	smuggledJupTx := buildCustomDeFiTestTx(t, owner, [][32]byte{meteoraPK, jupPK}, []struct {
		progIdx byte
		accts   []byte
		data    []byte
	}{
		{progIdx: 1, accts: []byte{0}, data: append([]byte{}, discMeteoraClaimFee2[:]...)},
		{progIdx: 2, accts: []byte{0}, data: []byte{1, 2, 3, 4}},
	})
	if _, err := ExtractAndValidateSolanaDeFiPacket(smuggledJupTx, owner, MeteoraDLMMProgram); err == nil || !strings.Contains(err.Error(), "disallowed program") {
		t.Fatalf("expected smuggled Jupiter rejection, got %v", err)
	}

	// 6c. AssociatedToken creation for attacker wallet MUST be rejected!
	badATATx := buildCustomDeFiTestTx(t, owner, [][32]byte{attacker, ataPK, meteoraPK}, []struct {
		progIdx byte
		accts   []byte
		data    []byte
	}{
		{progIdx: 2, accts: []byte{0, 1, 1, 1, 1, 1}, data: []byte{1}}, // wallet=attacker != owner
		{progIdx: 3, accts: []byte{0}, data: append([]byte{}, discMeteoraClaimFee2[:]...)},
	})
	if _, err := ExtractAndValidateSolanaDeFiPacket(badATATx, owner, MeteoraDLMMProgram); err == nil || !strings.Contains(err.Error(), "AssociatedToken") {
		t.Fatalf("expected attacker ATA creation rejection, got %v", err)
	}

	// 6d. Cumulative System::CreateAccount (2 x 0.06 SOL = 0.12 SOL > 0.1 SOL cap) MUST be rejected!
	create60M := make([]byte, 52)
	binary.LittleEndian.PutUint32(create60M[:4], 0)
	binary.LittleEndian.PutUint64(create60M[4:12], 60_000_000)
	cumCreateTx := buildCustomDeFiTestTx(t, owner, [][32]byte{attacker, sysPK, meteoraPK}, []struct {
		progIdx byte
		accts   []byte
		data    []byte
	}{
		{progIdx: 2, accts: []byte{0, 1}, data: create60M},
		{progIdx: 2, accts: []byte{0, 1}, data: create60M},
		{progIdx: 3, accts: []byte{0}, data: append([]byte{}, discMeteoraClaimFee2[:]...)},
	})
	if _, err := ExtractAndValidateSolanaDeFiPacket(cumCreateTx, owner, MeteoraDLMMProgram); err == nil || !strings.Contains(err.Error(), "0.1 SOL") {
		t.Fatalf("expected cumulative CreateAccount >0.1 SOL rejection, got %v", err)
	}

	// 6e. Passing deposit tx (with WSOL wrap) under claim op MUST be rejected (no WSOL wrap on claim),
	//     and passing withdraw instruction under claim op MUST be rejected for op mismatch!
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(mDepB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.claim", ExpectedProgramID: MeteoraDLMMProgram,
	}); err == nil || !strings.Contains(err.Error(), "WSOL wrap") {
		t.Fatalf("expected WSOL wrap rejection under claim op, got %v", err)
	}
	if _, err := ExtractAndValidateSolanaDeFiPacketStrict(mRmB64, DeFiValidationSpec{
		Owner: owner, Op: "solana.defi.claim", ExpectedProgramID: MeteoraDLMMProgram,
	}); err == nil || !strings.Contains(err.Error(), "does not match reviewed operation") {
		t.Fatalf("expected op mismatch rejection, got %v", err)
	}
}

func TestBuildSolanaDeFiRehearsalMessage(t *testing.T) {
	t.Parallel()
	owner := randomPub32(t)
	var bh [32]byte
	bh[0] = 11

	msg, err := BuildSolanaDeFiRehearsalMessage(owner, bh, OrcaWhirlpoolProgram, "deposit_lp", "orca-sol-usdc-whirlpool", "10", 80_000, 1_000)
	if err != nil {
		t.Fatalf("BuildSolanaDeFiRehearsalMessage: %v", err)
	}
	if !strings.Contains(string(msg), "fased-defi-rehearsal-v1|prog="+OrcaWhirlpoolProgram) {
		t.Fatalf("rehearsal memo missing expected program marker")
	}

	if _, err := BuildSolanaDeFiRehearsalMessage(owner, bh, "NotAValidProgram111111111111111111111111111", "deposit_lp", "bad", "10", 80_000, 0); err == nil {
		t.Fatal("expected non-allowlisted program rejection")
	}
}
