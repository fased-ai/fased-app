package signer

import "github.com/fased-ai/fased-app/internal/venuecrypto"

type EIP712Domain = venuecrypto.EIP712Domain

func EIP712DomainSeparator(d EIP712Domain) ([32]byte, error) {
	return venuecrypto.EIP712DomainSeparator(d)
}

func EIP712Digest(domainSeparator, structHash [32]byte) [32]byte {
	return venuecrypto.EIP712Digest(domainSeparator, structHash)
}

func HyperliquidExchangeDomain() EIP712Domain {
	return venuecrypto.HyperliquidExchangeDomain()
}

func EncodeHyperliquidOrderAction(intent HyperliquidOrderIntent) ([]byte, error) {
	return venuecrypto.EncodeHyperliquidOrderAction(intent)
}

func EncodeHyperliquidUpdateLeverageAction(intent HyperliquidUpdateLeverageIntent) ([]byte, error) {
	return venuecrypto.EncodeHyperliquidUpdateLeverageAction(intent)
}

func EncodeHyperliquidCancelAction(intent HyperliquidCancelIntent) ([]byte, error) {
	return venuecrypto.EncodeHyperliquidCancelAction(intent)
}

func HyperliquidActionConnectionID(actionMsgpack []byte, nonce uint64, vaultAddress string) ([32]byte, error) {
	return venuecrypto.HyperliquidActionConnectionID(actionMsgpack, nonce, vaultAddress)
}

func HyperliquidAgentDigest(network string, connectionID [32]byte) ([32]byte, error) {
	return venuecrypto.HyperliquidAgentDigest(network, connectionID)
}

func HyperliquidUserSignedDomain(network string) (EIP712Domain, string, error) {
	return venuecrypto.HyperliquidUserSignedDomain(network)
}

func HyperliquidApproveBuilderFeeDigest(network, builderAddress, maxFeeRatePct string, nonce uint64) ([32]byte, error) {
	return venuecrypto.HyperliquidApproveBuilderFeeDigest(network, builderAddress, maxFeeRatePct, nonce)
}

func VerifyHyperliquidApproveBuilderFeeSignature(expectedSigner, network, builderAddress, maxFeeRatePct string, nonce uint64, rHex, sHex string, v uint8) error {
	return venuecrypto.VerifyHyperliquidApproveBuilderFeeSignature(expectedSigner, network, builderAddress, maxFeeRatePct, nonce, rHex, sHex, v)
}

func SignHyperliquidApproveBuilderFeeWithKey(privKeyHex, network, builderAddress, maxFeeRatePct string, nonce uint64) (string, string, uint8, string, error) {
	return venuecrypto.SignHyperliquidApproveBuilderFeeWithKey(privKeyHex, network, builderAddress, maxFeeRatePct, nonce)
}
