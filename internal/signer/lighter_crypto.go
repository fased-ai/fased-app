package signer

import (
	"math/big"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	LighterTxTypeCreateOrder = venuecrypto.LighterTxTypeCreateOrder
	LighterTxTypeCancelOrder = venuecrypto.LighterTxTypeCancelOrder
	LighterTxTypeUpdateLev   = venuecrypto.LighterTxTypeUpdateLev
)

func LighterPoseidon2HashToFp5(elems []uint64) [5]uint64 {
	return venuecrypto.LighterPoseidon2HashToFp5(elems)
}

func DeriveLighterScalarFromSeed(seed []byte) (*big.Int, error) {
	return venuecrypto.DeriveLighterScalarFromSeed(seed)
}

func LighterPubKeyFromScalar(sk *big.Int) [40]byte {
	return venuecrypto.LighterPubKeyFromScalar(sk)
}

func LighterSignHashedMessageDeterministic(hashedMsg [5]uint64, sk, k *big.Int) ([80]byte, error) {
	return venuecrypto.LighterSignHashedMessageDeterministic(hashedMsg, sk, k)
}

func LighterSignHashedMessage(hashedMsg [5]uint64, sk *big.Int) ([80]byte, error) {
	return venuecrypto.LighterSignHashedMessage(hashedMsg, sk)
}

func LighterVerifySignature(pubKey40, hashedMsg40, sig80 []byte) error {
	return venuecrypto.LighterVerifySignature(pubKey40, hashedMsg40, sig80)
}

func LighterCreateOrderHash(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, marketIndex, clientOrderIndex, baseAmount int64, price uint32, isAsk, orderType, tif, reduceOnly uint8, triggerPrice uint32, orderExpiry int64) ([40]byte, [5]uint64, error) {
	return venuecrypto.LighterCreateOrderHash(chainID, nonce, expiredAt, accountIndex, apiKeyIndex, marketIndex, clientOrderIndex, baseAmount, price, isAsk, orderType, tif, reduceOnly, triggerPrice, orderExpiry)
}

func LighterCancelOrderHash(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, marketIndex, orderIndex int64) ([40]byte, [5]uint64, error) {
	return venuecrypto.LighterCancelOrderHash(chainID, nonce, expiredAt, accountIndex, apiKeyIndex, marketIndex, orderIndex)
}

func LighterUpdateLeverageHash(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, marketIndex int64, initialMarginFraction uint16, marginMode uint8) ([40]byte, [5]uint64, error) {
	return venuecrypto.LighterUpdateLeverageHash(chainID, nonce, expiredAt, accountIndex, apiKeyIndex, marketIndex, initialMarginFraction, marginMode)
}
