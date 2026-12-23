package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/vault"
)

type sealedPluginSecret = providersecrets.SealedValue

func pluginAAD(pluginID, field string) []byte {
	return []byte("fased-data-plugin-v1:" + pluginID + ":" + field)
}

type sealedPluginKeyEnvelope struct {
	Version    int    `json:"version"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

const dataPluginsKeyPurpose = "fased-data-plugins-key:v1"

func dataPluginsKEKInstanceID(dir string) string {
	sum := sha256.Sum256([]byte("fased-data-plugins-kek-instance:v1\x00" + filepath.Clean(dir)))
	return "fased-data-plugins-" + hex.EncodeToString(sum[:16])
}

func openLegacyDataPluginsSealedKey(dir string) providersecrets.LegacyKeyOpener {
	return func(ctx context.Context, src providersecrets.Source, raw []byte) ([]byte, error) {
		var env sealedPluginKeyEnvelope
		if jErr := json.Unmarshal(raw, &env); jErr != nil || env.Version != 1 {
			return nil, errors.New("corrupt sealed data-plugins key")
		}
		if src == nil {
			return nil, providersecrets.ErrUnavailable
		}
		// Try legacy per-dir hashed instance ID first, then Linux raw-path fallback.
		candidates := []string{dataPluginsKEKInstanceID(dir)}
		if runtime.GOOS == "linux" {
			candidates = append(candidates, dir+":data-plugins")
		}
		for _, id := range candidates {
			legacyK, lErr := src.Key(ctx, id, false)
			if lErr != nil || len(legacyK) != 32 {
				if legacyK != nil {
					clear(legacyK)
				}
				continue
			}
			plain, oErr := providersecrets.Open(legacyK, env.Nonce, env.Ciphertext, []byte("fased-data-plugins-kek:v1"))
			clear(legacyK)
			if oErr == nil && len(plain) == 32 {
				return plain, nil
			}
			if plain != nil {
				clear(plain)
			}
		}
		return nil, errors.New("failed to unwrap legacy sealed data-plugins key")
	}
}

func (s *Store) pluginSecretKey(create bool) ([]byte, error) {
	ctx := context.Background()
	sealedPath := filepath.Join(s.dir, "data-plugins.key.sealed")
	legacyPlainPath := filepath.Join(s.dir, "data-plugins.key")

	// Migrate legacy plaintext data-plugins.key into data-plugins.key.sealed if sealed file does not exist yet.
	if _, sErr := os.Stat(sealedPath); errors.Is(sErr, os.ErrNotExist) {
		if raw, pErr := ReadPrivateFile(legacyPlainPath); pErr == nil && len(raw) == 32 {
			defer clear(raw)
			if _, sealErr := providersecrets.SealRawKey(ctx, s.taskSecrets, sealedPath, dataPluginsKeyPurpose, raw, false); sealErr == nil {
				_ = os.Remove(legacyPlainPath)
			}
			out := make([]byte, 32)
			copy(out, raw)
			return out, nil
		}
	}

	legacyOpener := openLegacyDataPluginsSealedKey(s.dir)
	if !create {
		key, _, err := providersecrets.LoadExistingSealedKeyWithLegacy(ctx, s.taskSecrets, sealedPath, dataPluginsKeyPurpose, legacyOpener)
		return key, err
	}
	if err := EnsurePrivateDirectory(s.dir); err != nil {
		return nil, err
	}
	key, _, err := providersecrets.LoadOrCreateSealedKeyWithLegacy(ctx, s.taskSecrets, sealedPath, dataPluginsKeyPurpose, false, legacyOpener)
	return key, err
}

func (s *Store) sealPluginValue(pluginID, field, plain string) (*sealedPluginSecret, error) {
	trimmed := strings.TrimSpace(plain)
	if trimmed == "" {
		return nil, nil
	}
	key, err := s.pluginSecretKey(true)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	nonce, err := vault.RandomBytes(12)
	if err != nil {
		return nil, err
	}
	ct, err := vault.SealAESGCM(key, nonce, []byte(trimmed), pluginAAD(pluginID, field))
	if err != nil {
		return nil, err
	}
	return &sealedPluginSecret{
		Nonce:      nonce,
		Ciphertext: ct,
		Masked:     dataplugins.MaskPluginSecret(trimmed),
	}, nil
}

func (s *Store) unsealPluginValue(pluginID, field string, sec *sealedPluginSecret) (string, error) {
	if sec == nil || len(sec.Ciphertext) == 0 {
		return "", nil
	}
	key, err := s.pluginSecretKey(false)
	if err != nil {
		return "", err
	}
	defer clear(key)
	plain, err := vault.OpenAESGCM(key, sec.Nonce, sec.Ciphertext, pluginAAD(pluginID, field))
	if err != nil {
		return "", err
	}
	defer clear(plain)
	return string(plain), nil
}

func (s *Store) syncSolanaRPCPluginFromCustody(ctx context.Context, cluster, rawPrimaryURL string) {
	if s == nil || s.dir == "" || !s.rpcAdmission {
		return
	}
	raw := strings.TrimSpace(rawPrimaryURL)
	if raw == "" || strings.EqualFold(raw, custody.OfficialDevnetRPC) || strings.EqualFold(raw, custody.OfficialMainnetRPC) {
		return
	}
	c := strings.ToLower(strings.TrimSpace(cluster))
	var targetID string
	switch c {
	case "mainnet-beta":
		targetID = "solana-mainnet"
	case "devnet":
		targetID = "solana-devnet"
	default:
		return
	}
	en := true
	patch := dataplugins.DataPluginPatch{Enabled: &en, Endpoint: &raw}
	if !onchain.IsReleaseBuild() && os.Getenv("FASED_ALLOW_LOOPBACK_RPC") == "1" && isLoopbackPluginURL(raw) {
		allowLocal := true
		patch.AllowLocalhost = &allowLocal
	}
	_, _ = s.feeds.UpdateDataPlugin(ctx, targetID, patch)
	if eng := s.loadedWENMiningEngine(); eng != nil && eng.IsMiningEnabled() {
		eng.RestartWSWatcherIfEnabled(c)
	}
}

func (h *HTTPHandler) dataPluginsAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "data-plugins", 120) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/data-plugins"), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	switch {
	case rel == "":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		resp, err := h.store.feeds.ListDataPlugins()
		if err != nil {
			writeError(w, 500, "data plugins unavailable")
			return
		}
		writeJSON(w, 200, resp)

	case rel == "custom":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in dataplugins.CustomDataPluginInput
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		created, err := h.store.feeds.AddCustomDataPlugin(ctx, in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, created)

	case strings.HasPrefix(rel, "custom/") && !strings.Contains(strings.TrimPrefix(rel, "custom/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "custom/")
		deleted, err := h.store.feeds.DeleteCustomDataPlugin(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "custom plugin not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	case strings.HasSuffix(rel, "/test"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(rel, "/test")
		view, err := h.store.feeds.TestDataPlugin(ctx, id)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "data plugin not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, view)

	case !strings.Contains(rel, "/"):
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var patch dataplugins.DataPluginPatch
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &patch) {
			return
		}
		if patch.Endpoint != nil || patch.APIKey != nil || patch.APISecret != nil || patch.TradingEnabled != nil {
			if _, ok := h.requireStepUpIfOwnerAuthConfigured(w, r, token, "data-plugin", "*", false); !ok {
				return
			}
		}
		updated, err := h.store.feeds.UpdateDataPlugin(ctx, rel, patch)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "data plugin not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, updated)

	default:
		writeError(w, 404, "unknown data-plugins operation")
	}
}

func isLoopbackPluginURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return false
	}
	if netguard.IsLoopbackHostname(host) {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}
