package signer

import "github.com/fased-ai/fased-app/internal/venuecrypto"

func FormatPublicKey(publicKey string) (string, error) {
	return venuecrypto.FormatPublicKey(publicKey)
}

func ParsePublicAddress(address string) (string, error) {
	return venuecrypto.ParsePublicAddress(address)
}
