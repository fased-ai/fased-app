package providers

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/providersecrets"
)

// NormalizeStagedAIVaultForPortableBackup upgrades any pre-PR-S4 path/UID-bound OS-protected
// entries inside the staged ai-credentials.json copy to portable :os:v2 sealing using ai-vault.key.
func NormalizeStagedAIVaultForPortableBackup(ctx context.Context, dataDir, stageDir, instanceID string, src providersecrets.Source, deks map[string][]byte) error {
	stagedPath := filepath.Join(stageDir, "ai-credentials.json")
	raw, err := os.ReadFile(stagedPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc AiVaultCollection
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	if src == nil {
		src = providersecrets.Native{}
	}
	var legacyOSKey []byte
	defer func() {
		if legacyOSKey != nil {
			clear(legacyOSKey)
		}
	}()
	loadLegacyKey := func() []byte {
		if legacyOSKey != nil {
			return legacyOSKey
		}
		if k, kErr := src.Key(ctx, instanceID, false); kErr == nil && len(k) == 32 {
			legacyOSKey = k
		}
		return legacyOSKey
	}

	identity := Connections{Dir: absDir, InstanceID: func() string { return instanceID }}
	changed := false
	ensureAIVaultDEK := func() ([]byte, error) {
		if existing, ok := deks["ai-vault.key"]; ok && len(existing) == 32 {
			return existing, nil
		}
		fresh := make([]byte, 32)
		if _, err := rand.Read(fresh); err != nil {
			return nil, err
		}
		deks["ai-vault.key"] = fresh
		return fresh, nil
	}

	upgradeEntry := func(env *AiVaultEnvelope) error {
		if env == nil || !env.OSProtected || len(env.Nonce) != 12 || len(env.Ciphertext) == 0 {
			return nil
		}
		aadV2 := identity.AiVaultAAD(*env)
		if dek, ok := deks["ai-vault.key"]; ok && len(dek) == 32 {
			derived := DeriveOSVaultKey(dek, env.Salt)
			plain, oErr := OpenAIGCM(derived, *env, aadV2)
			clear(derived)
			if oErr == nil {
				clear(plain)
				return nil // Already portable :os:v2
			}
		}
		lk := loadLegacyKey()
		if len(lk) != 32 {
			return nil
		}
		legacyDerived := DeriveOSVaultKey(lk, env.Salt)
		plain, oErr := OpenAIGCM(legacyDerived, *env, identity.AiVaultAADLegacy(*env))
		clear(legacyDerived)
		if oErr != nil {
			return nil
		}
		defer clear(plain)
		dek, dErr := ensureAIVaultDEK()
		if dErr != nil {
			return dErr
		}
		newDerived := DeriveOSVaultKey(dek, env.Salt)
		nonce, ct, sErr := providersecrets.Seal(newDerived, plain, aadV2)
		clear(newDerived)
		if sErr != nil {
			return sErr
		}
		env.Nonce = nonce
		env.Ciphertext = ct
		changed = true
		return nil
	}

	var output any = &doc
	entries := doc.Accounts
	if len(entries) == 0 {
		var single AiVaultEnvelope
		if json.Unmarshal(raw, &single) != nil || !single.OSProtected {
			return nil
		}
		entries = []AiVaultEnvelope{single}
		output = &entries[0]
	}
	for i := range entries {
		if err := upgradeEntry(&entries[i]); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	outRaw, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(stagedPath, append(outRaw, '\n'), 0600)
}
