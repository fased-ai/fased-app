package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/wallets"
)

type predictionsRuntime struct {
	client   *predictions.PolymarketClient
	store    *predictions.Store
	fixtures tradeexec.PredictionFixtures
}

func (p *predictionsRuntime) Close() error {
	if p == nil || p.store == nil {
		return nil
	}
	return p.store.Close()
}

func (s *Store) predictionsService() (*predictionsRuntime, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.predictionsSvc.get(s, s.openPredictionsService)
}

func (s *Store) openPredictionsService(in serviceInputs) (*predictionsRuntime, error) {
	st, err := predictions.OpenStore(s.dir)
	if err != nil {
		return nil, err
	}
	var hc *http.Client
	if s.worldIntelTransport != nil {
		hc = &http.Client{Transport: s.worldIntelTransport, Timeout: 12 * time.Second}
	}
	cli := predictions.NewPolymarketClient(predictions.ClientConfig{
		HTTPClient:  hc,
		FixtureMode: s.providerFixture,
		Now:         s.now,
	})
	rt := &predictionsRuntime{client: cli, store: st}
	return rt, nil
}

// ErrPolymarketRuleVeto signals the mandatory skeptic resolution-rule auditor vetoed an order.
var ErrPolymarketRuleVeto = predictions.ErrRuleVeto

func (s *Store) predictionExecution() tradeexec.PredictionExecution {
	return tradeexec.PredictionExecution{
		VenueServices: s.execution,
		Open: func() (*predictions.PolymarketClient, *predictions.Store, error) {
			rt, err := s.predictionsService()
			if err != nil {
				return nil, nil, err
			}
			return rt.client, rt.store, nil
		},
		Credentials: s.loadPolymarketL2Creds,
		Funding:     s.funds.PredictionFunding,
	}
}

func (h *HTTPHandler) predictionsAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "predictions", 120) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	rt, err := h.store.predictionsService()
	if err != nil {
		writeError(w, 500, "predictions service unavailable")
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/predictions/"), "/")
	reqTimeout := 20 * time.Second
	if rel == "polymarket/approve" || rel == "polymarket/redeem" {
		reqTimeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), reqTimeout)
	defer cancel()

	switch rel {
	case "polymarket/book":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		q := r.URL.Query()
		book, bErr := rt.client.FetchMarketBook(ctx, q.Get("marketId"), q.Get("slug"))
		if bErr != nil {
			writeError(w, 502, bErr.Error())
			return
		}
		audit := predictions.AuditResolutionRules(book, predictions.RuleAuditOptions{}, h.store.now().UTC())
		writeJSON(w, 200, map[string]any{
			"book":       book,
			"ruleAudit":  audit,
			"builder":    onchain.EffectivePolymarketBuilderSchedule(),
			"evmWallets": h.store.funds.PredictionAccounts(ctx),
		})

	case "polymarket/orders":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		q := r.URL.Query()
		limit, lErr := queryPositiveInt(q.Get("limit"), 50, 200)
		if lErr != nil {
			writeError(w, 400, lErr.Error())
			return
		}
		orders, err := rt.store.ListOrders(ctx, q.Get("marketId"), limit)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"orders": orders,
			"count":  len(orders),
		})

	case "polymarket/order":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req predictions.OrderRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil {
			writeError(w, 400, "invalid JSON payload")
			return
		}
		writeOrderErr := func(w http.ResponseWriter, err error) {
			var vetoErr tradeexec.PredictionVeto
			if errors.As(err, &vetoErr) {
				writeJSON(w, 422, map[string]any{
					"error":     vetoErr.Error(),
					"code":      tasks.RejectRuleAudit,
					"ruleAudit": vetoErr.Record.RuleAudit,
				})
				return
			}
			if errors.Is(err, ErrPolymarketRuleVeto) {
				writeJSON(w, 422, map[string]any{
					"error": err.Error(),
					"code":  tasks.RejectRuleAudit,
				})
				return
			}
			if errors.Is(err, trade.ErrStoryRiskRejected) {
				writeJSON(w, 422, map[string]any{
					"error": err.Error(),
					"code":  tasks.RejectStoryRiskCap,
				})
				return
			}
			if errors.Is(err, predictions.ErrL2CredentialsRequired) {
				writeJSON(w, 422, map[string]any{
					"error": err.Error(),
					"code":  "l2_creds_required",
				})
				return
			}
			if errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrPolicyDenied) || errors.Is(err, custody.ErrRoleDenied) || errors.Is(err, custody.ErrWalletNotFound) || errors.Is(err, custody.ErrOwnerAuthRequired) {
				writeCustodyError(w, err)
				return
			}
			writeError(w, 400, err.Error())
		}
		if strings.EqualFold(strings.TrimSpace(req.ExecutionMode), "live") {
			walletID := strings.TrimSpace(req.WalletID)
			if walletID == "" {
				writeError(w, 400, "walletId (Custody V2 EVM wallet) is required for live Polymarket execution")
				return
			}
			if h.hasAnyOwnerAuth(ctx) {
				res, ok := h.executeBoundEVMSign(w, r, ctx, token, rel, walletID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					_, signReq, execFn, pErr := h.store.predictionExecution().PrepareLive(pCtx, req)
					return signReq, execFn, pErr
				}, writeOrderErr)
				if !ok {
					return
				}
				writeJSON(w, 200, map[string]any{"order": res})
				return
			}
		}
		rec, err := h.store.predictionExecution().Execute(ctx, req)
		if err != nil {
			if errors.Is(err, ErrPolymarketRuleVeto) {
				writeJSON(w, 422, map[string]any{
					"error":     err.Error(),
					"code":      tasks.RejectRuleAudit,
					"ruleAudit": rec.RuleAudit,
				})
				return
			}
			writeOrderErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"order": rec})

	case "polymarket/l2-status":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		q := r.URL.Query()
		status, err := h.store.GetPolymarketL2Status(q.Get("walletId"), q.Get("network"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"status": status})

	case "polymarket/l2-derive":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			WalletID string `json:"walletId"`
			Network  string `json:"network"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req); err != nil {
			writeError(w, 400, "invalid JSON payload")
			return
		}
		walletID := strings.TrimSpace(req.WalletID)
		if walletID == "" {
			writeError(w, 400, "walletId (Custody V2 EVM wallet) is required")
			return
		}
		writeDeriveErr := func(w http.ResponseWriter, err error) {
			if errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrPolicyDenied) || errors.Is(err, custody.ErrRoleDenied) || errors.Is(err, custody.ErrWalletNotFound) || errors.Is(err, custody.ErrOwnerAuthRequired) {
				writeCustodyError(w, err)
				return
			}
			writeError(w, 400, err.Error())
		}
		if h.hasAnyOwnerAuth(ctx) {
			res, ok := h.executeBoundEVMSign(w, r, ctx, token, rel, walletID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
				return h.store.prepareDerivePolymarketL2Credentials(pCtx, walletID, req.Network)
			}, writeDeriveErr)
			if !ok {
				return
			}
			writeJSON(w, 200, map[string]any{"status": res})
			return
		}
		status, err := h.store.DerivePolymarketL2Credentials(ctx, walletID, req.Network)
		if err != nil {
			writeDeriveErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"status": status})

	case "polymarket/orders/cancel":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			OrderID string `json:"orderId"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req); err != nil {
			writeError(w, 400, "invalid JSON payload")
			return
		}
		execCtx := ctx
		if existing, found, gErr := rt.store.GetOrder(ctx, req.OrderID); gErr == nil && found && strings.EqualFold(existing.ExecutionMode, "live") {
			cancelWalletID := strings.TrimSpace(existing.WalletID)
			if cancelWalletID == "" {
				writeError(w, 400, "live order missing bound walletId")
				return
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, "polymarket-order", cancelWalletID)
			if !ok {
				return
			}
			execCtx = attachOwnerProofFromCtx(ctx, authCtx)
		}
		rec, err := h.store.CancelPolymarketOrder(execCtx, req.OrderID)
		if err != nil {
			if errors.Is(err, predictions.ErrL2CredentialsRequired) {
				writeJSON(w, 422, map[string]any{
					"error": err.Error(),
					"code":  "l2_creds_required",
				})
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"order": rec})

	case "polymarket/orders/sync":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			WalletID string `json:"walletId"`
			Network  string `json:"network"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req); err != nil {
			writeError(w, 400, "invalid JSON payload")
			return
		}
		res, err := h.store.predictionExecution().Sync(ctx, req.WalletID, req.Network)
		if err != nil {
			if errors.Is(err, predictions.ErrL2CredentialsRequired) {
				writeJSON(w, 422, map[string]any{
					"error": err.Error(),
					"code":  "l2_creds_required",
				})
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"sync":   res,
			"orders": res.Orders,
		})

	case "polymarket/readiness":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		q := r.URL.Query()
		negRisk := strings.EqualFold(strings.TrimSpace(q.Get("negRisk")), "true") || strings.TrimSpace(q.Get("negRisk")) == "1"
		force := strings.EqualFold(strings.TrimSpace(q.Get("force")), "true") || strings.TrimSpace(q.Get("force")) == "1"
		readiness, err := h.store.CheckPolymarketPolygonReadiness(ctx, q.Get("walletId"), q.Get("network"), negRisk, force)
		if err != nil {
			if errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrPolicyDenied) || errors.Is(err, custody.ErrRoleDenied) || errors.Is(err, custody.ErrWalletNotFound) {
				writeCustodyError(w, err)
				return
			}
			if strings.Contains(err.Error(), "required") || strings.Contains(err.Error(), "unsupported") {
				writeError(w, 400, err.Error())
				return
			}
			writeError(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"readiness": readiness})

	case "polymarket/approve":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			WalletID       string  `json:"walletId"`
			Network        string  `json:"network"`
			IncludeNegRisk *bool   `json:"includeNegRisk,omitempty"`
			MaxApprovalUSD float64 `json:"maxApprovalUsd,omitempty"`
			DryRun         bool    `json:"dryRun,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req); err != nil {
			writeError(w, 400, "invalid JSON payload")
			return
		}
		walletID := strings.TrimSpace(req.WalletID)
		if walletID == "" {
			writeError(w, 400, "walletId (Custody V2 EVM wallet) is required")
			return
		}
		execCtx := ctx
		if !req.DryRun {
			request, _, err := tradeexec.PredictionApprovalRequest(req.Network, req.IncludeNegRisk, req.MaxApprovalUSD, req.DryRun)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			digest := custody.PolymarketApproveProofDigest(walletID, request)
			authCtx, ok := h.requireStepUpCtxBound(w, r, token, "polymarket-approve", walletID, digest)
			if !ok {
				return
			}
			execCtx = attachOwnerProofFromCtx(ctx, authCtx)
		}
		result, readiness, err := h.store.ApprovePolymarketContracts(execCtx, walletID, req.Network, req.IncludeNegRisk, req.MaxApprovalUSD, req.DryRun)
		if err != nil {
			if errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrPolicyDenied) || errors.Is(err, custody.ErrRoleDenied) || errors.Is(err, custody.ErrWalletNotFound) || errors.Is(err, custody.ErrOwnerAuthRequired) {
				writeCustodyError(w, err)
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"approval":  result,
			"readiness": readiness,
		})

	case "polymarket/positions":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		q := r.URL.Query()
		force := strings.EqualFold(strings.TrimSpace(q.Get("force")), "true") || strings.TrimSpace(q.Get("force")) == "1"
		summary, err := h.store.ListPolymarketPositions(ctx, q.Get("walletId"), force)
		if err != nil {
			if errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrPolicyDenied) || errors.Is(err, custody.ErrRoleDenied) || errors.Is(err, custody.ErrWalletNotFound) {
				writeCustodyError(w, err)
				return
			}
			writeError(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"summary": summary})

	case "polymarket/redeem":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			WalletID       string `json:"walletId"`
			Network        string `json:"network"`
			ConditionID    string `json:"conditionId"`
			NegRisk        bool   `json:"negRisk,omitempty"`
			YesAmountAtoms string `json:"yesAmountAtoms,omitempty"`
			NoAmountAtoms  string `json:"noAmountAtoms,omitempty"`
			DryRun         bool   `json:"dryRun,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req); err != nil {
			writeError(w, 400, "invalid JSON payload")
			return
		}
		walletID := strings.TrimSpace(req.WalletID)
		if walletID == "" {
			writeError(w, 400, "walletId (Custody V2 EVM wallet) is required")
			return
		}
		execCtx := ctx
		if !req.DryRun {
			request, _, err := tradeexec.PredictionRedeemRequest(req.Network, req.ConditionID, req.NegRisk, req.YesAmountAtoms, req.NoAmountAtoms, req.DryRun)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			digest := custody.PolymarketRedeemProofDigest(walletID, request)
			authCtx, ok := h.requireStepUpCtxBound(w, r, token, "polymarket-redeem", walletID, digest)
			if !ok {
				return
			}
			execCtx = attachOwnerProofFromCtx(ctx, authCtx)
		}
		result, positions, err := h.store.RedeemPolymarketPosition(execCtx, walletID, req.Network, req.ConditionID, req.NegRisk, req.YesAmountAtoms, req.NoAmountAtoms, req.DryRun)
		if err != nil {
			if errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrPolicyDenied) || errors.Is(err, custody.ErrRoleDenied) || errors.Is(err, custody.ErrWalletNotFound) || errors.Is(err, custody.ErrOwnerAuthRequired) {
				writeCustodyError(w, err)
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"redeem":  result,
			"summary": positions,
		})

	case "polymarket/search":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		q := r.URL.Query()
		limit, lErr := queryPositiveInt(q.Get("limit"), 20, 50)
		if lErr != nil {
			writeError(w, 400, lErr.Error())
			return
		}
		markets, err := h.store.SearchPolymarketMarkets(ctx, q.Get("q"), limit)
		if err != nil {
			if strings.Contains(err.Error(), "required") {
				writeError(w, 400, err.Error())
				return
			}
			writeError(w, 502, err.Error())
			return
		}
		if markets == nil {
			markets = []predictions.SearchMarketResult{}
		}
		writeJSON(w, 200, map[string]any{
			"markets": markets,
			"count":   len(markets),
		})

	case "polymarket/wallet-config":
		switch r.Method {
		case http.MethodGet:
			cfg, err := h.store.funds.GetPolymarketWalletConfig(r.URL.Query().Get("walletId"))
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"config": cfg})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var cfg wallets.PolymarketWalletConfig
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&cfg); err != nil {
				writeError(w, 400, "invalid JSON payload")
				return
			}
			saved, err := h.store.funds.SavePolymarketWalletConfig(cfg)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"config": saved})
		default:
			writeError(w, 405, "method not allowed")
		}

	case "polymarket/journal/sync":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		res, err := h.store.journalSources().SyncPolymarketJournal(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, res)

	default:
		writeError(w, 404, "unknown predictions route")
	}
}

func toolPolymarketRuleAudit(ctx context.Context, s *Store, _ string, args json.RawMessage) (any, error) {
	var in struct {
		MarketID string `json:"marketId"`
		Slug     string `json:"slug"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	rt, err := s.predictionsService()
	if err != nil {
		return nil, err
	}
	book, err := rt.client.FetchMarketBook(ctx, in.MarketID, in.Slug)
	if err != nil {
		return nil, err
	}
	audit := predictions.AuditResolutionRules(book, predictions.RuleAuditOptions{}, s.now().UTC())
	return map[string]any{
		"book":      book,
		"ruleAudit": audit,
		"builder":   onchain.EffectivePolymarketBuilderSchedule(),
	}, nil
}
