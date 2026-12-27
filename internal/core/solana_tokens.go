package core

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/wallets"
)

func (s *Store) solTokens() (*soltokens.Engine, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.solTokensSvc.get(s, s.openSolTokens)
}

func (s *Store) openSolTokens(in serviceInputs) (*soltokens.Engine, error) {
	return soltokens.NewEngine(soltokens.Config{
		DataDir:          in.dir,
		HTTPTransport:    s.marketDataTransport,
		APIKeyFunc:       s.feeds.JupiterAPIKey,
		GoPlusAPIKeyFunc: func() string { k, _ := s.feeds.EnabledPluginKey("goplus"); return k },
		QuotaCheck: func(source string) error {
			dec, qErr := s.Quotas.CheckServiceQuotaForSource(context.Background(), "jupiter", source)
			if qErr == nil && !dec.Allowed && (dec.FailClosed || strings.Contains(strings.ToLower(dec.Reason), "paused")) {
				return errors.New("Jupiter API quota exceeded: " + dec.Reason)
			}
			return nil
		},
		QuotaRecord: func(source, host string, count int) {
			s.Quotas.RecordServiceUsageWithSourceAndHost(context.Background(), "jupiter", source, host, 0, int64(count))
		},
		FixtureMode: in.fixture,
		Now:         in.now,
	})
}

func (s *Store) walletAccountReader(svc custody.Backend, walletID string) *soltokens.AccountReader {
	id := strings.TrimSpace(walletID)
	if svc == nil || id == "" {
		return nil
	}
	return &soltokens.AccountReader{WalletID: id, Read: svc.ReadWalletAccountsRPC}
}

func tokenReader(ctx context.Context, s *Store, id string, allowDefault bool) *soltokens.AccountReader {
	id = strings.TrimSpace(id)
	if ctx.Err() != nil || (id == "" && !allowDefault) {
		return nil
	}
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return nil
	}
	if id == "" {
		id = wallets.TokenReaderID(ctx, svc)
	}
	return s.walletAccountReader(svc, id)
}

func (h *HTTPHandler) solanaTokensAPI(w http.ResponseWriter, r *http.Request, token string) {
	if strings.HasPrefix(r.URL.Path, "/api/v1/solana/defi/") {
		writeError(w, 404, "unknown Solana endpoint")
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
	q := r.URL.Query()
	param := func(key string) string { return strings.TrimSpace(q.Get(key)) }
	batch := func(limit int) []string { return soltokens.ParseMintBatch(param("mints"), limit) }
	path := r.URL.Path
	switch path {
	case "/api/v1/solana/tokens/search":
		tokens := eng.Search(ctx, param("q"), walletLimit(r, 20, 40))
		writeJSON(w, 200, map[string]any{"tokens": tokens})

	case "/api/v1/solana/tokens/discover":
		category := param("category")
		tokens := eng.Discover(ctx, category, walletLimit(r, 30, 60))
		writeJSON(w, 200, map[string]any{"tokens": tokens, "category": category})

	case "/api/v1/solana/tokens/meta":
		mints := batch(soltokens.MetadataBatchLimit)
		var reader *soltokens.AccountReader
		if len(mints) > 0 {
			reader = tokenReader(ctx, h.store, param("walletId"), false)
		}
		writeJSON(w, 200, map[string]any{"tokens": eng.LookupMints(ctx, mints, reader)})

	case "/api/v1/solana/prices":
		writeJSON(w, 200, map[string]any{"prices": eng.FetchPrices(ctx, batch(50))})

	case "/api/v1/solana/token-icons":
		if param("mints") != "" {
			w.Header().Set("Cache-Control", "private, max-age=3600")
		}
		writeJSON(w, 200, map[string]any{"icons": eng.GetTokenIconsBatch(ctx, batch(36))})

	case "/api/v1/solana/tokens/audit", "/api/v1/solana/token-icon":
		canonMint, _, err := custody.ValidateSolanaPublicAddress(param("mint"))
		if err != nil {
			writeError(w, 400, "invalid Solana mint address")
			return
		}
		if path == "/api/v1/solana/tokens/audit" {
			reader := tokenReader(ctx, h.store, param("walletId"), !q.Has("walletId"))
			fresh := param("fresh")
			opts := soltokens.AuditOptions{Fresh: fresh == "1" || strings.EqualFold(fresh, "true")}
			writeJSON(w, 200, eng.AuditToken(ctx, canonMint, reader, opts))
			return
		}
		data, ct, iErr := eng.GetTokenIcon(ctx, canonMint)
		if iErr != nil {
			writeError(w, 404, "token icon unavailable")
			return
		}
		if strings.EqualFold(param("format"), "datauri") {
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
