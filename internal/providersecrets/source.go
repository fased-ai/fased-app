// Package providersecrets accesses an OS-held encryption key. It never stores a
// key next to application data and never grants permission to use a provider.
package providersecrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

// SealedValue is the shared on-disk envelope for encrypted provider fields.
type SealedValue struct {
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
	Masked     string `json:"masked,omitempty"`
}

var ErrUnavailable = errors.New("protected credential storage unavailable")
var ErrMissing = errors.New("protected credential key not created")

const (
	// AppMasterKeyName is the canonical OS keychain / systemd-creds root for all
	// non-custody Fased application DEKs (derived via HKDF-SHA256).
	AppMasterKeyName = "fased-app-master-key"
	// SignerKEKName is the strictly process-isolated OS keychain / systemd-creds root
	// used exclusively by fased-signer to seal signer-master.key.
	SignerKEKName = "fased-signer-kek"
	// CredentialName is the legacy systemd-creds / keychain identifier retained for
	// seamless read-migration of existing installations.
	CredentialName = "fased-provider-task-key"
)

type Source interface {
	Key(context.Context, string, bool) ([]byte, error)
}

type Native struct{}

func Seal(key, plain, aad []byte) ([]byte, []byte, error) {
	if len(key) != 32 {
		return nil, nil, ErrUnavailable
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return nonce, g.Seal(nil, nonce, plain, aad), nil
}

func Open(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, ErrUnavailable
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil || len(nonce) != g.NonceSize() {
		return nil, ErrUnavailable
	}
	return g.Open(nil, nonce, ciphertext, aad)
}
