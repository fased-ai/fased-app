package signer

import "github.com/fased-ai/fased-app/internal/venuecrypto"

type ECDSASignature = venuecrypto.ECDSASignature

func Keccak256(parts ...[]byte) [32]byte { return venuecrypto.Keccak256(parts...) }

func ParseECDSASignature(raw string) (ECDSASignature, error) {
	return venuecrypto.ParseECDSASignature(raw)
}

func ValidateSecp256k1PrivateKey(priv []byte) error {
	return venuecrypto.ValidateSecp256k1PrivateKey(priv)
}

func DeriveSecp256k1KeyFromSeed(seed []byte, domain string) ([]byte, error) {
	return venuecrypto.DeriveSecp256k1KeyFromSeed(seed, domain)
}

func Secp256k1PublicKey(priv []byte) ([]byte, []byte, error) {
	return venuecrypto.Secp256k1PublicKey(priv)
}

func EthereumAddressFromPublicKey(uncompressed65 []byte) (string, error) {
	return venuecrypto.EthereumAddressFromPublicKey(uncompressed65)
}

func ValidateEthereumAddress(addr string) (string, error) {
	return venuecrypto.ValidateEthereumAddress(addr)
}

func SignSecp256k1Digest(priv []byte, digest [32]byte) (ECDSASignature, error) {
	return venuecrypto.SignSecp256k1Digest(priv, digest)
}

func RecoverSecp256k1PublicKey(digest [32]byte, sig ECDSASignature) ([]byte, error) {
	return venuecrypto.RecoverSecp256k1PublicKey(digest, sig)
}

func VerifySecp256k1Signature(expectedAddr string, digest [32]byte, sig ECDSASignature) error {
	return venuecrypto.VerifySecp256k1Signature(expectedAddr, digest, sig)
}
