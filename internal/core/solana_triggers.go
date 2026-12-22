package core

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/wallets"
)

func (s *Store) jupiterOrders() tradeexec.JupiterOrders {
	return tradeexec.JupiterOrders{Client: s.jupiterHTTPClient(), APIKey: s.feeds.JupiterAPIKey()}
}
func (s *Store) solanaExecution() tradeexec.SolanaExecution {
	return tradeexec.SolanaExecution{
		VenueServices: s.execution,
		Orders:        s.jupiterOrders,
		Fixture:       func() bool { return s.providerFixture && s.marketDataTransport == nil },
		Tokens:        s.solTokens, AccountReader: s.walletAccountReader,
		CheckQuota: func(ctx context.Context) error {
			if dec, err := s.CheckServiceQuota(ctx, "jupiter"); err == nil && !dec.Allowed {
				return errors.New("Jupiter API quota exceeded: " + dec.Reason)
			}
			return nil
		},
		RecordUsage:  func(ctx context.Context) { _, _ = s.RecordServiceUsage(ctx, "jupiter", 0, 1) },
		CheckNetwork: s.funds.CheckMainnetCustodyAllowed,
		SOLPrice: func(ctx context.Context) float64 {
			if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
				return eng.FetchPrices(ctx, []string{onchain.SOL})[onchain.SOL].USDPrice
			}
			return 0
		},
		Price: func(ctx context.Context, cs custody.Backend, w custody.WalletPublic, mint string) float64 {
			if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
				if pMap := eng.FetchPrices(ctx, []string{mint}); pMap[mint].USDPrice > 0 {
					return pMap[mint].USDPrice
				}
				if mMap := eng.LookupMints(ctx, []string{mint}, s.walletAccountReader(cs, w.ID)); mMap[mint].PriceUSD > 0 {
					return mMap[mint].PriceUSD
				}
			}
			return 0
		},
	}
}

func (s *Store) evaluateSolanaTriggers(ctx context.Context, ts *trade.Service) (trade.SolanaTriggerEvalSummary, error) {
	if s == nil || ts == nil {
		return trade.SolanaTriggerEvalSummary{}, nil
	}
	if s.isExternalKillActiveForTrade(ctx) || s.isCustodyGlobalFrozen(ctx) {
		return trade.SolanaTriggerEvalSummary{Halted: true}, nil
	}
	exec := s.solanaExecution()
	priceLookup := exec.TriggerPrices(func(pCtx context.Context) float64 {
		if mEng := s.loadedWENMiningEngine(); mEng != nil {
			if pr := mEng.PriceRecorder(); pr != nil {
				if _, price, _, stale, ok := pr.LiveQuote(pCtx); ok && !stale && price > 0 {
					return price
				}
				if tick, ok := pr.CurrentTick(); ok {
					return tick.Quote
				}
			}
		}
		return 0
	})
	sum, err := exec.Evaluate(ctx, ts, priceLookup)
	if err != nil && !errors.Is(err, context.Canceled) {
		coreLogger.Warn("solana triggers sweep held", "err", providers.SanitizeDiagValue(err.Error(), 200))
	}
	_, _ = exec.Reconcile(ctx, ts)
	return sum, err
}

func (h *HTTPHandler) handleSolanaTriggersAPI(w http.ResponseWriter, r *http.Request, token, rel string, svc *trade.Service) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	switch {
	case rel == "solana/triggers":
		switch r.Method {
		case http.MethodGet:
			wid := strings.TrimPrefix(strings.TrimSpace(r.URL.Query().Get("walletId")), "@wallet:")
			st := strings.TrimSpace(r.URL.Query().Get("status"))
			list, err := svc.ListSolanaTriggers(ctx, wid, st)
			if err != nil {
				writeError(w, 500, "solana triggers unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"triggers": list, "count": len(list)})

		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var req trade.CreateSolanaTriggerRequest
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
				return
			}
			if kind, _ := trade.NormalizeTriggerKind(req.Kind); kind == trade.TriggerKindWhaleCopy {
				writeError(w, 400, "whale_copy triggers require an active on-chain whale tx watcher (not yet enabled)")
				return
			}
			cs, err := h.store.custodyBackend()
			if err != nil || cs == nil {
				writeError(w, 503, "custody signer unavailable")
				return
			}
			wallet, err := wallets.TriggerWallet(ctx, cs, req.WalletID)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			req, inPx, err := h.store.solanaExecution().TriggerTerms(ctx, cs, wallet, req)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			// Pre-validate trigger schema, bounds, and kill switch BEFORE preparing or broadcasting
			// any on-chain Jupiter Trigger V1 / Recurring V1 escrow transaction.
			if vErr := svc.ValidateSolanaTriggerRequest(ctx, req); vErr != nil {
				if errors.Is(vErr, trade.ErrKillSwitchActive) {
					writeError(w, 403, vErr.Error())
					return
				}
				writeError(w, 400, vErr.Error())
				return
			}
			// Optional On-Chain Jupiter Trigger V1 / Recurring V1 PDA escrow creation with txDigest-bound step-up.
			engine := strings.ToLower(strings.TrimSpace(req.Engine))
			if engine == trade.TriggerEngineOnchainJupV1 || engine == trade.TriggerEngineOnchainJupRecurring {
				route := "trade/solana/triggers/create-v1"
				if engine == trade.TriggerEngineOnchainJupRecurring {
					route = "trade/solana/triggers/create-recurring"
				}
				res, ok := h.executeBoundTriggerOrder(w, r, token, route, wallet.ID, req, func(pCtx context.Context) (string, bool, func(context.Context) (any, error), error) {
					plan, err := h.store.solanaExecution().PrepareTriggerOrder(pCtx, wallet, req, inPx)
					if err != nil {
						return "", false, nil, err
					}
					return plan.Digest, plan.AutoAllowed, func(execCtx context.Context) (any, error) {
						return h.store.solanaExecution().ExecutePrepared(execCtx, plan)
					}, nil
				})
				if !ok {
					return
				}
				req.OnchainOrderPubkey, _ = res.(string)
			}
			created, err := svc.CreateSolanaTrigger(ctx, req)
			if err != nil {
				if errors.Is(err, trade.ErrKillSwitchActive) {
					writeError(w, 403, err.Error())
					return
				}
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, created)

		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "solana/triggers/evaluate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		sum, err := h.store.evaluateSolanaTriggers(ctx, svc)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, sum)

	case rel == "solana/triggers/reconcile":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		updated, err := h.store.solanaExecution().Reconcile(ctx, svc)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"reconciled": updated})

	case strings.HasPrefix(rel, "solana/triggers/") && strings.HasSuffix(rel, "/cancel"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "solana/triggers/"), "/cancel")
		if cand, gErr := svc.GetSolanaTrigger(ctx, id); gErr == nil {
			if (cand.Engine == trade.TriggerEngineOnchainJupV1 || cand.Engine == trade.TriggerEngineOnchainJupRecurring) && cand.OnchainOrderPubkey != "" && cand.Status == trade.TriggerStatusActive {
				route := "trade/solana/triggers/cancel-v1:" + cand.ID
				if cand.Engine == trade.TriggerEngineOnchainJupRecurring {
					route = "trade/solana/triggers/cancel-recurring:" + cand.ID
				}
				_, ok := h.executeBoundTriggerOrder(w, r, token, route, cand.WalletID, map[string]string{"id": cand.ID, "order": cand.OnchainOrderPubkey}, func(pCtx context.Context) (string, bool, func(context.Context) (any, error), error) {
					plan, pErr := h.store.solanaExecution().PrepareCancel(pCtx, cand)
					if pErr != nil {
						return "", false, nil, pErr
					}
					return plan.Digest, plan.AutoAllowed, func(execCtx context.Context) (any, error) {
						return h.store.solanaExecution().ExecutePrepared(execCtx, plan)
					}, nil
				})
				if !ok {
					return
				}
			}
		}
		tr, err := svc.CancelSolanaTrigger(ctx, id)
		if err != nil {
			if errors.Is(err, trade.ErrTriggerNotFound) {
				writeError(w, 404, "solana trigger not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, tr)

	case strings.HasPrefix(rel, "solana/triggers/"):
		id := strings.TrimPrefix(rel, "solana/triggers/")
		if strings.Contains(id, "/") {
			writeError(w, 404, "unknown solana trigger route")
			return
		}
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			var patch trade.UpdateSolanaTriggerRequest
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &patch) {
				return
			}
			tr, err := svc.UpdateSolanaTrigger(ctx, id, patch)
			if err != nil {
				if errors.Is(err, trade.ErrTriggerNotFound) {
					writeError(w, 404, "solana trigger not found")
					return
				}
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, tr)

		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			if err := svc.DeleteSolanaTrigger(ctx, id); err != nil {
				if errors.Is(err, trade.ErrTriggerNotFound) {
					writeError(w, 404, "solana trigger not found")
					return
				}
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

		default:
			writeError(w, 405, "method not allowed")
		}

	default:
		writeError(w, 404, "unknown solana trigger route")
	}
}
