package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

type JupiterSwapQuoteRequest = tradeexec.JupiterSwapQuoteRequest
type JupiterSwapQuoteResponse = tradeexec.JupiterSwapQuoteResponse

// JupiterConfigResponse reports non-secret Jupiter routing API key status.
type JupiterConfigResponse struct {
	HasAPIKey    bool   `json:"hasApiKey"`
	Source       string `json:"source"` // user | plugin | none
	MaskedAPIKey string `json:"maskedApiKey,omitempty"`
	UpdatedAt    int64  `json:"updatedAt,omitempty"`
}

type jupiterConfigDoc struct {
	Version      int                 `json:"version"`
	SealedAPIKey *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	UpdatedAt    int64               `json:"updatedAt,omitempty"`
}

func (s *Store) jupiterConfigPath() string {
	return filepath.Join(s.dir, "jupiter-config.json")
}

func (s *Store) loadJupiterConfigDoc() (jupiterConfigDoc, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return jupiterConfigDoc{Version: 1}, nil
	}
	raw, err := readPrivateFile(s.jupiterConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return jupiterConfigDoc{Version: 1}, nil
	}
	if err != nil {
		return jupiterConfigDoc{Version: 1}, err
	}
	var doc jupiterConfigDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return jupiterConfigDoc{Version: 1}, nil
	}
	if doc.Version <= 0 {
		doc.Version = 1
	}
	return doc, nil
}

func (s *Store) resolveJupiterAPIKey() (apiKey, source, masked string, updatedAt int64) {
	if s == nil {
		return "", "none", "", 0
	}
	if doc, err := s.loadJupiterConfigDoc(); err == nil && doc.SealedAPIKey != nil && len(doc.SealedAPIKey.Ciphertext) > 0 {
		if plain, uErr := s.unsealPluginValue("jupiter", "apiKey", doc.SealedAPIKey); uErr == nil && strings.TrimSpace(plain) != "" {
			m := doc.SealedAPIKey.Masked
			if m == "" {
				m = maskPluginSecret(plain)
			}
			return strings.TrimSpace(plain), "user", m, doc.UpdatedAt
		}
	}
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	s.pluginsMu.Unlock()
	if err == nil && doc != nil {
		for _, p := range doc.Plugins {
			if p.ID == "solana" && p.SealedAPIKey != nil {
				if k, kErr := s.unsealPluginValue(p.ID, "apiKey", p.SealedAPIKey); kErr == nil && strings.TrimSpace(k) != "" {
					m := p.SealedAPIKey.Masked
					if m == "" {
						m = maskPluginSecret(k)
					}
					return strings.TrimSpace(k), "plugin", m, 0
				}
			}
		}
	}
	return "", "none", "", 0
}

// GetJupiterConfig returns non-secret metadata for the configured Jupiter Swap API key.
func (s *Store) GetJupiterConfig() JupiterConfigResponse {
	key, src, masked, updatedAt := s.resolveJupiterAPIKey()
	return JupiterConfigResponse{
		HasAPIKey:    key != "",
		Source:       src,
		MaskedAPIKey: masked,
		UpdatedAt:    updatedAt,
	}
}

// SaveJupiterConfig stores or clears the user's sealed Jupiter API key on disk (0o600).
func (s *Store) SaveJupiterConfig(apiKey string) (JupiterConfigResponse, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return JupiterConfigResponse{}, errors.New("workspace store unavailable")
	}
	trimmed := strings.TrimSpace(apiKey)
	if trimmed == "" {
		_ = os.Remove(s.jupiterConfigPath())
		return s.GetJupiterConfig(), nil
	}
	sealed, err := s.sealPluginValue("jupiter", "apiKey", trimmed)
	if err != nil {
		return JupiterConfigResponse{}, err
	}
	doc := jupiterConfigDoc{
		Version:      1,
		SealedAPIKey: sealed,
		UpdatedAt:    time.Now().UnixMilli(),
	}
	if err := WritePrivateJSON(s.jupiterConfigPath(), doc); err != nil {
		return JupiterConfigResponse{}, err
	}
	return s.GetJupiterConfig(), nil
}

func (s *Store) jupiterAPIKey() string {
	key, _, _, _ := s.resolveJupiterAPIKey()
	return key
}

func (s *Store) jupiterHTTPClient() *http.Client {
	var rt http.RoundTripper
	if s != nil && s.marketDataTransport != nil {
		rt = s.marketDataTransport
	}
	if rt == nil {
		rt = getSharedSafeTransport(false)
	}
	return &http.Client{
		Transport: rt,
		Timeout:   12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("jupiter redirects denied")
		},
	}
}

func (h *HTTPHandler) handleJupiterQuoteAPI(w http.ResponseWriter, r *http.Request, token, pathWalletID string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.v2Mutation(w, r, token, false) {
		return
	}
	if !h.allowRate(r, "jupiter-quote", 40) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	var req JupiterSwapQuoteRequest
	if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	res, err := h.store.solanaExecution().QuoteSwap(ctx, pathWalletID, req)
	if err != nil {
		writeCustodyError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
