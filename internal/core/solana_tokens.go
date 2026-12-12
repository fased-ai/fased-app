package core

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/soltokens"
)

func (s *Store) loadedSolTokens() *soltokens.Engine {
	s.solTokensMu.Lock()
	defer s.solTokensMu.Unlock()
	return s.solTokensSvc
}

func (s *Store) solTokens() (*soltokens.Engine, error) {
	s.solTokensMu.Lock()
	defer s.solTokensMu.Unlock()
	if s.solTokensSvc != nil {
		return s.solTokensSvc, nil
	}
	eng, err := soltokens.NewEngine(soltokens.Config{
		DataDir:          s.dir,
		HTTPTransport:    s.marketDataTransport,
		APIKeyFunc:       s.jupiterAPIKey,
		GoPlusAPIKeyFunc: func() string { k, _ := s.marketDataProviderKey("goplus"); return k },
		QuotaCheck: func(source string) error {
			dec, qErr := s.CheckServiceQuotaForSource(context.Background(), "jupiter", source)
			if qErr == nil && !dec.Allowed && (dec.FailClosed || strings.Contains(strings.ToLower(dec.Reason), "paused")) {
				return errors.New("Jupiter API quota exceeded: " + dec.Reason)
			}
			return nil
		},
		QuotaRecord: func(source, host string, count int) {
			s.RecordServiceUsageWithSourceAndHost(context.Background(), "jupiter", source, host, 0, int64(count))
		},
		FixtureMode: s.providerFixture,
		Now:         s.now,
	})
	if err != nil {
		return nil, err
	}
	s.solTokensSvc = eng
	return eng, nil
}

func (s *Store) walletAccountReader(svc custody.Backend, walletID string) soltokens.AccountReader {
	wid := strings.TrimSpace(walletID)
	if svc == nil || wid == "" {
		return nil
	}
	return func(ctx context.Context, addrs []string) (custody.WalletAccountsRPCResult, error) {
		return svc.ReadWalletAccountsRPC(ctx, wid, addrs)
	}
}

func (h *HTTPHandler) solanaTokensAPI(w http.ResponseWriter, r *http.Request, token string) {
	if strings.HasPrefix(r.URL.Path, "/api/v1/solana/defi/") {
		if !h.allowRate(r, "solana-defi", 120) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		h.handleSolanaDeFiAPI(w, r, token)
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.allowRate(r, "solana-tokens", 240) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	eng, err := h.store.solTokens()
	if err != nil {
		writeError(w, 500, "solana token engine unavailable")
		return
	}
	ctx := r.Context()
	switch r.URL.Path {
	case "/api/v1/solana/tokens/search":
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		limit := 20
		if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
			if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 40 {
				limit = n
			}
		}
		tokens := eng.Search(ctx, q, limit)
		writeJSON(w, 200, map[string]any{"tokens": tokens})

	case "/api/v1/solana/tokens/discover":
		category := strings.TrimSpace(r.URL.Query().Get("category"))
		limit := 30
		if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
			if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 60 {
				limit = n
			}
		}
		tokens := eng.Discover(ctx, category, limit)
		writeJSON(w, 200, map[string]any{"tokens": tokens, "category": category})

	case "/api/v1/solana/tokens/meta":
		rawMints := strings.TrimSpace(r.URL.Query().Get("mints"))
		if rawMints == "" {
			writeJSON(w, 200, map[string]any{"tokens": map[string]soltokens.TokenMeta{}})
			return
		}
		parts := strings.Split(rawMints, ",")
		mints := make([]string, 0, len(parts))
		for _, p := range parts {
			clean := strings.TrimSpace(p)
			if clean == "" {
				continue
			}
			if canon, _, vErr := custody.ValidateSolanaPublicAddress(clean); vErr == nil {
				mints = append(mints, canon)
				if len(mints) >= 50 {
					break
				}
			}
		}
		var reader soltokens.AccountReader
		if wid := strings.TrimSpace(r.URL.Query().Get("walletId")); wid != "" {
			if svc, sErr := h.store.custodyBackend(); sErr == nil && svc != nil {
				reader = h.store.walletAccountReader(svc, wid)
			}
		}
		meta := eng.LookupMints(ctx, mints, reader)
		writeJSON(w, 200, map[string]any{"tokens": meta})

	case "/api/v1/solana/tokens/audit":
		rawMint := strings.TrimSpace(r.URL.Query().Get("mint"))
		canonMint, _, vErr := custody.ValidateSolanaPublicAddress(rawMint)
		if vErr != nil {
			writeError(w, 400, "invalid Solana mint address")
			return
		}
		var reader soltokens.AccountReader
		if svc, sErr := h.store.custodyBackend(); sErr == nil && svc != nil {
			wid := strings.TrimSpace(r.URL.Query().Get("walletId"))
			if wid == "" {
				if wallets, wErr := svc.ListWallets(ctx); wErr == nil {
					for _, wItem := range wallets {
						if !wItem.Policy.Archived && strings.EqualFold(wItem.RPC.Cluster, "mainnet-beta") {
							wid = wItem.ID
							break
						}
					}
					if wid == "" && len(wallets) > 0 {
						wid = wallets[0].ID
					}
				}
			}
			if wid != "" {
				reader = h.store.walletAccountReader(svc, wid)
			}
		}
		fresh := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("fresh")), "true") || strings.TrimSpace(r.URL.Query().Get("fresh")) == "1"
		audit := eng.AuditToken(ctx, canonMint, reader, soltokens.AuditOptions{Fresh: fresh})
		writeJSON(w, 200, audit)

	case "/api/v1/solana/prices":
		rawMints := strings.TrimSpace(r.URL.Query().Get("mints"))
		if rawMints == "" {
			writeJSON(w, 200, map[string]any{"prices": map[string]soltokens.TokenPrice{}})
			return
		}
		parts := strings.Split(rawMints, ",")
		mints := make([]string, 0, len(parts))
		for _, p := range parts {
			clean := strings.TrimSpace(p)
			if clean == "" {
				continue
			}
			if canon, _, vErr := custody.ValidateSolanaPublicAddress(clean); vErr == nil {
				mints = append(mints, canon)
				if len(mints) >= 50 {
					break
				}
			}
		}
		prices := eng.FetchPrices(ctx, mints)
		writeJSON(w, 200, map[string]any{"prices": prices})

	case "/api/v1/solana/token-icons":
		rawMints := strings.TrimSpace(r.URL.Query().Get("mints"))
		if rawMints == "" {
			writeJSON(w, 200, map[string]any{"icons": map[string]string{}})
			return
		}
		parts := strings.Split(rawMints, ",")
		mints := make([]string, 0, len(parts))
		for _, p := range parts {
			clean := strings.TrimSpace(p)
			if clean == "" {
				continue
			}
			if canon, _, vErr := custody.ValidateSolanaPublicAddress(clean); vErr == nil {
				mints = append(mints, canon)
				if len(mints) >= 36 {
					break
				}
			}
		}
		w.Header().Set("Cache-Control", "private, max-age=3600")
		writeJSON(w, 200, map[string]any{"icons": eng.GetTokenIconsBatch(ctx, mints)})

	case "/api/v1/solana/token-icon":
		rawMint := strings.TrimSpace(r.URL.Query().Get("mint"))
		canonMint, _, vErr := custody.ValidateSolanaPublicAddress(rawMint)
		if vErr != nil {
			writeError(w, 400, "invalid Solana mint address")
			return
		}
		data, ct, iErr := eng.GetTokenIcon(ctx, canonMint)
		if iErr != nil {
			writeError(w, 404, "token icon unavailable")
			return
		}
		if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "datauri") {
			writeJSON(w, 200, map[string]any{
				"mint":    canonMint,
				"dataUri": soltokens.IconDataURI(data, ct),
			})
			return
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)

	default:
		writeError(w, 404, "unknown solana token route")
	}
}
