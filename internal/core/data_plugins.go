package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	return &sealedPluginSecret{Nonce: nonce, Ciphertext: ct, Masked: dataplugins.MaskPluginSecret(trimmed)}, nil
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
	return pluginReadKey(key).open(pluginID, field, sec)
}

type pluginReadKey []byte

func openPluginReader(s *Store) (dataplugins.Unsealer, func(), error) {
	key, err := s.pluginSecretKey(false)
	if err != nil {
		return nil, nil, err
	}
	return pluginReadKey(key).open, func() { clear(key) }, nil
}

func (key pluginReadKey) open(pluginID, field string, sec *sealedPluginSecret) (string, error) {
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

// The wallet routes share transport checks, but Helius project mutations
// additionally require a scoped owner confirmation.
func (h *HTTPHandler) walletProviderSettings(w http.ResponseWriter, r *http.Request, token, rel string) {
	feeds, ctx := &h.store.feeds, r.Context()
	if r.Method != http.MethodGet && !h.walletMethod(w, r, token, http.MethodPut, true) {
		return
	}
	switch {
	case rel == "jupiter/config" && r.Method == http.MethodGet:
		writeJSON(w, 200, feeds.GetJupiterConfig())
	case rel == "jupiter/config":
		var in struct {
			APIKey string `json:"apiKey"`
		}
		if httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			cfg, err := feeds.SaveJupiterConfig(in.APIKey)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
		}
	case rel == "rpc/helius-usage":
		if r.Method == http.MethodPut {
			var in dataplugins.HeliusProjectChange
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			var ok bool
			ctx, ok = h.requireStepUpCtx(w, r, token, "rpc", "helius-usage")
			if !ok {
				return
			}
			if err := feeds.ChangeHeliusProject(in); err != nil {
				writePluginFailure(w, err)
				return
			}
		}
		writeJSON(w, 200, feeds.FetchHeliusAdminUsage(ctx))
	}
}

func (h *HTTPHandler) dataPluginsAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "data-plugins", 120) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	feeds := &h.store.feeds
	const root = "/api/v1/data-plugins"
	rel, child := strings.CutPrefix(r.URL.Path, root+"/")
	id, tail, sub := strings.Cut(rel, "/")
	var result any
	var err error
	switch {
	case r.URL.Path == root:
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		result, err = feeds.ListDataPlugins()
	case !child, !dataplugins.ValidPluginID(id), strings.Contains(strings.ToLower(r.URL.RawPath), "%2f"),
		sub && !dataplugins.ValidPluginID(tail), sub && id != "custom" && tail != "test":
		writeError(w, 404, "unknown data-plugins operation")
		return
	case id == "custom" && !sub:
		var in dataplugins.CustomDataPluginInput
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.decodeMutation(w, r, token, true, 64<<10, &in) {
			return
		}
		result, err = feeds.AddCustomDataPlugin(ctx, in)
	case id == "custom":
		if !httpapi.RequireMethod(w, r, http.MethodDelete) || !h.v2Mutation(w, r, token, false) {
			return
		}
		var deleted bool
		deleted, err = feeds.DeleteCustomDataPlugin(ctx, tail)
		if err == nil && !deleted {
			writeError(w, 404, "custom plugin not found")
			return
		}
		result = map[string]any{"deleted": deleted, "id": tail}
	case tail == "test":
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.v2Mutation(w, r, token, false) {
			return
		}
		result, err = feeds.TestDataPlugin(ctx, id)
	default:
		var patch *dataplugins.DataPluginPatch
		if !httpapi.RequireMethod(w, r, http.MethodPut) || !h.decodeMutation(w, r, token, true, 64<<10, &patch) {
			return
		}
		if patch == nil {
			writeError(w, 400, "plugin settings required")
			return
		}
		if patch.Endpoint != nil || patch.APIKey != nil || patch.APISecret != nil || patch.TradingEnabled != nil {
			if _, ok := h.requireStepUpIfOwnerAuthConfigured(w, r, token, "data-plugin", "*"); !ok {
				return
			}
		}
		result, err = feeds.UpdateDataPlugin(ctx, id, *patch)
	}
	// A wrapped filesystem error is a storage failure, not an unknown ID.
	if err == nil {
		writeJSON(w, 200, result)
	} else if err == os.ErrNotExist {
		writeError(w, 404, "data plugin not found")
	} else {
		writePluginFailure(w, err)
	}
}

func writePluginFailure(w http.ResponseWriter, err error) {
	if invalid, ok := errors.AsType[dataplugins.ValidationError](err); ok {
		writeError(w, 400, invalid.Error())
	} else {
		writeError(w, 500, "data plugins unavailable")
	}
}

func isLoopbackPluginURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	return err == nil && netguard.IsLoopbackHostname(u.Hostname())
}
