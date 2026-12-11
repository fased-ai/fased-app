package venuecrypto

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

func limbs5ToLE40Big(limbs [5]uint64) *big.Int {
	var be [40]byte
	for i := 0; i < 5; i++ {
		binary.BigEndian.PutUint64(be[i*8:], limbs[4-i])
	}
	return new(big.Int).SetBytes(be[:])
}

func limbs5ToLE40Bytes(limbs [5]uint64) [40]byte {
	var out [40]byte
	for i := 0; i < 5; i++ {
		binary.LittleEndian.PutUint64(out[i*8:], limbs[i])
	}
	return out
}

func TestLighterComparativeSchnorrVectors(t *testing.T) {
	t.Parallel()
	// Official comparative vectors from github.com/elliottech/poseidon_crypto/signature/schnorr/schnorr_test.go
	sks := [][5]uint64{
		{12235002942052073545, 1175977464658719998, 8536934969147463310, 6524687619313720391, 2922072024880609112},
		{14609471659974493146, 15558617123161593410, 853367204868339037, 17594253198278631904, 368396584122947478},
		{846395111423676945, 1354180063821346280, 5751371120309175011, 4898038106472090654, 1076345918732914302},
	}
	hashedMessages := [][5]uint64{
		{8398652514106806347, 11069112711939986896, 9732488227085561369, 18076754337204438535, 17155407358725346236},
		{14569490467507212064, 2707063505563578676, 7506743487465742335, 12569771346154554175, 4305083698940175790},
		{17529153479246803593, 1743712677205511695, 4834285972617397460, 5486672566342530358, 7254989001695704129},
	}
	ks := [][5]uint64{
		{5245666847777449560, 15178169970799106939, 4403065012435293749, 15306540389399388999, 8935555081913173844},
		{1980123857560067020, 10696795398834097509, 3211831869376171671, 6194822139276031840, 3482023782412490864},
		{10299597990997564957, 8547298489021408803, 12250978550108858722, 5282281975236198197, 5328603554431393061},
	}
	expectedSs := [][5]uint64{
		{6950590877883398434, 17178336263794770543, 11012823478139181320, 16445091359523510936, 5882925226143600273},
		{15189311883262425203, 16924634885527914505, 11098200095411565797, 11441434601417451505, 2245797172600273048},
		{1747989245728027396, 18083435619737379521, 18276259610811995786, 15101757397705334408, 5007814817019340642},
	}
	expectedEs := [][5]uint64{
		{4544744459434870309, 4180764085957612004, 3024669018778978615, 15433417688859446606, 6775027260348937828},
		{4905460437060282008, 9275377852059362729, 10383772785796962929, 6858067464918579610, 7078247668913970626},
		{4911725746357568132, 12205663641120664338, 16433506899074513700, 14763562571101437023, 2547950465160283358},
	}

	for i := range sks {
		sk := limbs5ToLE40Big(sks[i])
		k := limbs5ToLE40Big(ks[i])
		sig, err := LighterSignHashedMessageDeterministic(hashedMessages[i], sk, k)
		if err != nil {
			t.Fatalf("vector %d sign failed: %v", i, err)
		}
		for j := 0; j < 5; j++ {
			gotS := binary.LittleEndian.Uint64(sig[j*8:])
			gotE := binary.LittleEndian.Uint64(sig[40+j*8:])
			if gotS != expectedSs[i][j] {
				t.Fatalf("vector %d sig.S[%d] = %d, want %d", i, j, gotS, expectedSs[i][j])
			}
			if gotE != expectedEs[i][j] {
				t.Fatalf("vector %d sig.E[%d] = %d, want %d", i, j, gotE, expectedEs[i][j])
			}
		}
		pk := LighterPubKeyFromScalar(sk)
		msgBytes := limbs5ToLE40Bytes(hashedMessages[i])
		if err := LighterVerifySignature(pk[:], msgBytes[:], sig[:]); err != nil {
			t.Fatalf("vector %d verify failed: %v", i, err)
		}
	}
}

func TestLighterKeyDerivationAndNonCanonicalRejection(t *testing.T) {
	t.Parallel()
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	sk, err := DeriveLighterScalarFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	defer sk.SetInt64(0)

	pk := LighterPubKeyFromScalar(sk)
	digest, limbs, err := LighterCreateOrderHash(300, 1, 1_760_000_000_000, 42, 0, 0, 777, 1000, 250000, 0, 0, 1, 0, 0, 1_760_003_600_000)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		t.Fatal(err)
	}
	if err := LighterVerifySignature(pk[:], digest[:], sig[:]); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	// Mutating signature rejects.
	badSig := sig
	badSig[0] ^= 0xff
	if err := LighterVerifySignature(pk[:], digest[:], badSig[:]); err == nil {
		t.Fatal("expected modified signature failure")
	}

	// Non-canonical s >= curve order rejects.
	nonCanon := sig
	orderBytes := scalarToLE40(new(big.Int).Sub(ecgfp5Order, big.NewInt(1)))
	copy(nonCanon[:40], orderBytes[:])
	// Force all bytes 0xff which exceeds ecgfp5Order (< 2^319).
	for i := 0; i < 40; i++ {
		nonCanon[i] = 0xff
	}
	if err := LighterVerifySignature(pk[:], digest[:], nonCanon[:]); err == nil {
		t.Fatal("expected non-canonical scalar rejection")
	}

	// Deterministic tx hash stability check.
	digest2, _, err := LighterCreateOrderHash(300, 1, 1_760_000_000_000, 42, 0, 0, 777, 1000, 250000, 0, 0, 1, 0, 0, 1_760_003_600_000)
	if err != nil || hex.EncodeToString(digest[:]) != hex.EncodeToString(digest2[:]) {
		t.Fatalf("tx hash nondeterministic: %x vs %x", digest, digest2)
	}
}

func TestPR5H2LighterAllL2TxTypesIntegratorAttrsAndAuthToken(t *testing.T) {
	t.Parallel()

	// 1. Key generation + round-trip hex parsing.
	privLE, pubLE, err := GenerateLighterPrivateKey()
	if err != nil {
		t.Fatalf("GenerateLighterPrivateKey: %v", err)
	}
	sk, parsedLE, err := ParseLighterPrivateKeyHex("0x" + hex.EncodeToString(privLE[:]))
	if err != nil {
		t.Fatalf("ParseLighterPrivateKeyHex: %v", err)
	}
	defer sk.SetInt64(0)
	if parsedLE != privLE || LighterPubKeyFromScalar(sk) != pubLE {
		t.Fatalf("parsed key mismatch")
	}

	// 2. Network/chain validation: Testnet 300 allowed, Mainnet 304 gated by allowMainnet.
	if _, _, err := ValidateLighterNetworkAndChainCustodyV2("mainnet", 304, false); err == nil {
		t.Fatal("expected mainnet rejected when allowMainnet=false")
	}
	if netName, cid, err := ValidateLighterNetworkAndChainCustodyV2("mainnet", 0, true); err != nil || netName != "mainnet" || cid != 304 {
		t.Fatalf("expected mainnet 304 allowed, got (%q, %d, %v)", netName, cid, err)
	}
	if netName, cid, err := ValidateLighterNetworkAndChainCustodyV2("testnet", 0, false); err != nil || netName != "testnet" || cid != 300 {
		t.Fatalf("expected testnet 300 allowed, got (%q, %d, %v)", netName, cid, err)
	}
	if _, _, err := ValidateLighterNetworkAndChainCustodyV2("testnet", 304, true); err == nil {
		t.Fatal("expected mismatched testnet/304 rejected")
	}

	verifySigned := func(t *testing.T, signed LighterSignedTx, wantTxType uint8) {
		t.Helper()
		if signed.TxType != wantTxType {
			t.Fatalf("txType = %d, want %d", signed.TxType, wantTxType)
		}
		pkB, err := hex.DecodeString(signed.PublicKeyHex)
		if err != nil {
			t.Fatal(err)
		}
		hB, err := hex.DecodeString(signed.TxHashHex)
		if err != nil {
			t.Fatal(err)
		}
		sB, err := hex.DecodeString(signed.SignatureHex)
		if err != nil {
			t.Fatal(err)
		}
		if err := LighterVerifySignature(pkB, hB, sB); err != nil {
			t.Fatalf("txType %d sig verify failed: %v", wantTxType, err)
		}
	}

	const (
		expAt   int64 = 1_760_000_600_000
		ordExp  int64 = 1_760_600_000_000
		acctIdx int64 = 141
		keyIdx  uint8 = 3
	)

	// 3. L2CreateOrder (Tx 14) with vs without signed Integrator Fee attributes.
	orderBase := LighterOrderIntent{
		Network:           "mainnet",
		ChainID:           304,
		OperationID:       "op-ord-1",
		Asset:             "BTC",
		EstimatedMicroUSD: 100_000_000,
		AccountIndex:      acctIdx,
		ApiKeyIndex:       keyIdx,
		MarketIndex:       4096, // Verify >255 market index works
		ClientOrderIndex:  1001,
		BaseAmount:        1000,
		Price:             500000,
		IsAsk:             0,
		OrderType:         LighterOrderTypeLimit,
		TimeInForce:       LighterTIFGoodTillTime,
		ReduceOnly:        0,
		OrderExpiry:       ordExp,
		Nonce:             1,
		ExpiredAt:         expAt,
	}
	signedNoInteg, err := SignLighterCreateOrderTx(sk, orderBase, true)
	if err != nil {
		t.Fatalf("SignLighterCreateOrderTx(no attrs): %v", err)
	}
	verifySigned(t, signedNoInteg, LighterTxTypeCreateOrder)

	orderWithInteg := orderBase
	orderWithInteg.Attributes = LighterIntegratorAttrs{
		IntegratorAccountIndex: 424242,
		IntegratorTakerFee:     300,
		IntegratorMakerFee:     100,
	}
	signedWithInteg, err := SignLighterCreateOrderTx(sk, orderWithInteg, true)
	if err != nil {
		t.Fatalf("SignLighterCreateOrderTx(with integrator): %v", err)
	}
	verifySigned(t, signedWithInteg, LighterTxTypeCreateOrder)
	if signedNoInteg.TxHashHex == signedWithInteg.TxHashHex {
		t.Fatal("expected integrator fee attributes to change Poseidon2 tx hash")
	}
	if !strings.Contains(signedWithInteg.TxInfoJSON, `"L2TxAttributes"`) || !strings.Contains(signedWithInteg.TxInfoJSON, `"1":424242`) {
		t.Fatalf("expected serialized L2TxAttributes in txInfoJson: %s", signedWithInteg.TxInfoJSON)
	}

	// Non-zero integrator fees without integrator account index MUST fail closed.
	badInteg := orderBase
	badInteg.Attributes = LighterIntegratorAttrs{IntegratorTakerFee: 300}
	if _, err := SignLighterCreateOrderTx(sk, badInteg, true); err == nil {
		t.Fatal("expected integrator fee without integratorAccountIndex to fail closed")
	}

	// 4. L2ChangePubKey (Tx 8) + exact L1 message format + AttachLighterL1Sig.
	changeTx, err := SignLighterChangePubKeyTx(sk, LighterChangePubKeyIntent{
		Network:      "testnet",
		ChainID:      300,
		OperationID:  "op-cpk-1",
		AccountIndex: acctIdx,
		ApiKeyIndex:  keyIdx,
		Nonce:        0,
		ExpiredAt:    expAt,
	}, "", false)
	if err != nil {
		t.Fatalf("SignLighterChangePubKeyTx: %v", err)
	}
	verifySigned(t, changeTx, LighterTxTypeChangePubKey)
	wantL1Prefix := "Register Lighter Account\n\npubkey: 0x" + hex.EncodeToString(pubLE[:]) +
		"\nnonce: 0x0000000000000000\naccount index: 0x000000000000008d\napi key index: 0x0000000000000003\nOnly sign this message for a trusted client!"
	if changeTx.MessageToSign != wantL1Prefix {
		t.Fatalf("L2ChangePubKey L1 message mismatch:\ngot:  %q\nwant: %q", changeTx.MessageToSign, wantL1Prefix)
	}
	dummyL1Sig := "0x" + strings.Repeat("ab", 65)
	withL1, err := AttachLighterL1Sig(changeTx.TxInfoJSON, dummyL1Sig)
	if err != nil {
		t.Fatalf("AttachLighterL1Sig: %v", err)
	}
	var parsedCPK map[string]any
	if err := json.Unmarshal([]byte(withL1), &parsedCPK); err != nil || parsedCPK["L1Sig"] != dummyL1Sig {
		t.Fatalf("AttachLighterL1Sig output invalid: %v (%s)", err, withL1)
	}

	// 5. L2CancelOrder (Tx 15) & L2CancelAllOrders (Tx 16) w/ CancelAllMarketIndex.
	cancelTx, err := SignLighterCancelOrderTx(sk, LighterCancelIntent{
		Network:      "testnet",
		ChainID:      300,
		OperationID:  "op-cxl-1",
		AccountIndex: acctIdx,
		ApiKeyIndex:  keyIdx,
		MarketIndex:  4096,
		OrderIndex:   1001,
		Nonce:        2,
		ExpiredAt:    expAt,
	}, false)
	if err != nil {
		t.Fatalf("SignLighterCancelOrderTx: %v", err)
	}
	verifySigned(t, cancelTx, LighterTxTypeCancelOrder)

	mkt := int64(4096)
	cancelAllTx, err := SignLighterCancelAllOrdersTx(sk, LighterCancelAllIntent{
		Network:      "testnet",
		ChainID:      300,
		OperationID:  "op-cxlall-1",
		AccountIndex: acctIdx,
		ApiKeyIndex:  keyIdx,
		TimeInForce:  LighterCancelAllImmediate,
		Time:         0,
		Nonce:        3,
		ExpiredAt:    expAt,
		Attributes:   LighterIntegratorAttrs{CancelAllMarketIndex: &mkt},
	}, false)
	if err != nil {
		t.Fatalf("SignLighterCancelAllOrdersTx: %v", err)
	}
	verifySigned(t, cancelAllTx, LighterTxTypeCancelAll)
	// Scheduled cancel-all with specific market index MUST fail closed.
	if _, err := SignLighterCancelAllOrdersTx(sk, LighterCancelAllIntent{
		Network:      "testnet",
		ChainID:      300,
		AccountIndex: acctIdx,
		ApiKeyIndex:  keyIdx,
		TimeInForce:  LighterCancelAllScheduled,
		Time:         expAt,
		Nonce:        3,
		ExpiredAt:    expAt,
		Attributes:   LighterIntegratorAttrs{CancelAllMarketIndex: &mkt},
	}, false); err == nil {
		t.Fatal("expected scheduled market-specific cancel-all to fail closed")
	}

	// 6. L2ModifyOrder (Tx 17).
	modTx, err := SignLighterModifyOrderTx(sk, LighterModifyIntent{
		Network:      "mainnet",
		ChainID:      304,
		OperationID:  "op-mod-1",
		Asset:        "BTC",
		AccountIndex: acctIdx,
		ApiKeyIndex:  keyIdx,
		MarketIndex:  4096,
		OrderIndex:   1001,
		BaseAmount:   2000,
		Price:        505000,
		TriggerPrice: 0,
		Nonce:        4,
		ExpiredAt:    expAt,
		Attributes:   orderWithInteg.Attributes,
	}, true)
	if err != nil {
		t.Fatalf("SignLighterModifyOrderTx: %v", err)
	}
	verifySigned(t, modTx, LighterTxTypeModifyOrder)

	// 7. L2UpdateLeverage (Tx 20) & L2UpdateMargin (Tx 29 incl. >2^32 hi/lo split).
	levTx, err := SignLighterUpdateLeverageTx(sk, LighterUpdateLeverageIntent{
		Network:      "mainnet",
		ChainID:      304,
		OperationID:  "op-lev-1",
		Asset:        "BTC",
		AccountIndex: acctIdx,
		ApiKeyIndex:  keyIdx,
		MarketIndex:  4096,
		Leverage:     10,
		MarginMode:   LighterMarginModeIsolated,
		Nonce:        5,
		ExpiredAt:    expAt,
	}, true)
	if err != nil {
		t.Fatalf("SignLighterUpdateLeverageTx: %v", err)
	}
	verifySigned(t, levTx, LighterTxTypeUpdateLev)

	marginTx, err := SignLighterUpdateMarginTx(sk, LighterUpdateMarginIntent{
		Network:      "mainnet",
		ChainID:      304,
		OperationID:  "op-mgn-1",
		Asset:        "BTC",
		AccountIndex: acctIdx,
		ApiKeyIndex:  keyIdx,
		MarketIndex:  4096,
		USDCAmount:   5_000_000_000, // > 2^32 (tests 32-bit lo/hi Goldilocks split)
		Direction:    LighterMarginAdd,
		Nonce:        6,
		ExpiredAt:    expAt,
	}, true)
	if err != nil {
		t.Fatalf("SignLighterUpdateMarginTx: %v", err)
	}
	verifySigned(t, marginTx, LighterTxTypeUpdateMargin)

	// 8. L2CreateGroupedOrders (Tx 28 OTO).
	grpTx, err := SignLighterGroupedOrdersTx(sk, LighterGroupedOrdersIntent{
		Network:      "testnet",
		ChainID:      300,
		OperationID:  "op-grp-1",
		Asset:        "BTC",
		AccountIndex: acctIdx,
		ApiKeyIndex:  keyIdx,
		GroupingType: LighterGroupingOTO,
		Orders: []LighterGroupedOrderLeg{
			{MarketIndex: 4096, ClientOrderIndex: 10, BaseAmount: 1000, Price: 500000, IsAsk: 0, OrderType: LighterOrderTypeLimit, TimeInForce: LighterTIFGoodTillTime, OrderExpiry: ordExp},
			{MarketIndex: 4096, ClientOrderIndex: 11, BaseAmount: 0, Price: 520000, IsAsk: 1, OrderType: LighterOrderTypeTakeProfit, TimeInForce: LighterTIFImmediateOrCancel, ReduceOnly: 1, TriggerPrice: 515000, OrderExpiry: ordExp},
		},
		Nonce:     7,
		ExpiredAt: expAt,
	}, false)
	if err != nil {
		t.Fatalf("SignLighterGroupedOrdersTx: %v", err)
	}
	verifySigned(t, grpTx, LighterTxTypeGroupedOrders)

	// 9. L2ApproveIntegrator (Tx 45) + exact L1 message + revocation guard.
	approveTx, err := SignLighterApproveIntegratorTx(sk, LighterApproveIntegratorIntent{
		Network:                "mainnet",
		ChainID:                304,
		OperationID:            "op-int-1",
		AccountIndex:           acctIdx,
		ApiKeyIndex:            keyIdx,
		IntegratorAccountIndex: 424242,
		MaxPerpsTakerFee:       300,
		MaxPerpsMakerFee:       100,
		MaxSpotTakerFee:        300,
		MaxSpotMakerFee:        100,
		ApprovalExpiry:         ordExp,
		Nonce:                  8,
		ExpiredAt:              expAt,
	}, "", true)
	if err != nil {
		t.Fatalf("SignLighterApproveIntegratorTx: %v", err)
	}
	verifySigned(t, approveTx, LighterTxTypeApproveInteg)
	if !strings.HasPrefix(approveTx.MessageToSign, "Approve Integrator\n\nnonce: 0x0000000000000008\naccount index: 0x000000000000008d\napi key index: 0x0000000000000003\nintegrator account index: 0x0000000000067932\n") {
		t.Fatalf("unexpected ApproveIntegrator L1 message: %q", approveTx.MessageToSign)
	}
	if !strings.Contains(approveTx.MessageToSign, "\nchainId: 0x0000000000000130\nOnly sign this message for a trusted client!") {
		t.Fatalf("expected chainId 304 (0x130) in ApproveIntegrator L1 message: %q", approveTx.MessageToSign)
	}
	// Revocation with non-zero fee MUST fail closed.
	if _, err := SignLighterApproveIntegratorTx(sk, LighterApproveIntegratorIntent{
		Network:                "mainnet",
		ChainID:                304,
		AccountIndex:           acctIdx,
		ApiKeyIndex:            keyIdx,
		IntegratorAccountIndex: 424242,
		MaxPerpsTakerFee:       300,
		ApprovalExpiry:         0,
		Nonce:                  9,
		ExpiredAt:              expAt,
	}, "", true); err == nil {
		t.Fatal("expected revocation with non-zero fee to fail closed")
	}

	// 10. Private Auth Token sign + verify round-trip.
	token, err := LighterCreateAuthToken(sk, 1_760_000_900, acctIdx, keyIdx)
	if err != nil {
		t.Fatalf("LighterCreateAuthToken: %v", err)
	}
	dl, gotAcct, gotKey, err := LighterVerifyAuthToken(pubLE[:], token)
	if err != nil || dl != 1_760_000_900 || gotAcct != acctIdx || gotKey != keyIdx {
		t.Fatalf("LighterVerifyAuthToken = (%d,%d,%d,%v)", dl, gotAcct, gotKey, err)
	}
	// Mutated token MUST fail verification (guarantee last hex char differs from original).
	tamperChar := "0"
	if token[len(token)-1] == '0' {
		tamperChar = "1"
	}
	if _, _, _, err := LighterVerifyAuthToken(pubLE[:], token[:len(token)-1]+tamperChar); err == nil {
		t.Fatal("expected tampered auth token rejected")
	}
}
