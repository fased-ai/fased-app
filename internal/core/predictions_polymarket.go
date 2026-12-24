package core

import (
	"context"
	"encoding/json"
	"errors"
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

func (s *Store) predictionsService() (*tradeexec.PredictionRuntime, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.predictionsSvc.get(s, s.openPredictionsService)
}

func (s *Store) openPredictionsService(in serviceInputs) (*tradeexec.PredictionRuntime, error) {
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
	rt := &tradeexec.PredictionRuntime{Client: cli, Store: st}
	return rt, nil
}

// ErrPolymarketRuleVeto signals the mandatory skeptic resolution-rule auditor vetoed an order.
var ErrPolymarketRuleVeto = predictions.ErrRuleVeto

func (s *Store) predictionExecution() tradeexec.PredictionExecution {
	return tradeexec.PredictionExecution{
		VenueServices: s.execution,
		Runtime:       s.predictionsService, PredictionKeys: &s.predictionKeys, Targets: s.funds.PredictionTargets,
		Credentials: s.predictionKeys.LoadCredentials,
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

	exec := h.store.predictionExecution()
	q := r.URL.Query()
	flag := func(key string) bool {
		v := strings.TrimSpace(q.Get(key))
		return strings.EqualFold(v, "true") || v == "1"
	}
	method := func(want string) bool {
		if r.Method != want {
			writeError(w, 405, "method not allowed")
			return false
		}
		return true
	}
	requireWallet := func(raw string) (string, bool) {
		id := strings.TrimSpace(raw)
		if id == "" {
			writeError(w, 400, "walletId (Custody V2 EVM wallet) is required")
		}
		return id, id != ""
	}
	type account struct {
		WalletID string `json:"walletId"`
		Network  string `json:"network"`
	}
	switch rel {
	case "polymarket/book":
		if !method(http.MethodGet) {
			return
		}
		out, err := predictionBook(ctx, rt, q.Get("marketId"), q.Get("slug"), h.store.now)
		if err != nil {
			writeError(w, 502, err.Error())
			return
		}
		out["evmWallets"] = h.store.funds.PredictionAccounts(ctx)
		writeJSON(w, 200, out)

	case "polymarket/orders":
		if !method(http.MethodGet) {
			return
		}
		limit, lErr := queryPositiveInt(q.Get("limit"), 50, 200)
		if lErr != nil {
			writeError(w, 400, lErr.Error())
			return
		}
		orders, err := rt.Store.ListOrders(ctx, q.Get("marketId"), limit)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"orders": orders,
			"count":  len(orders),
		})

	case "polymarket/order":
		var req predictions.OrderRequest
		if !method(http.MethodPost) || !h.decodeMutation(w, r, token, true, 32*1024, &req) {
			return
		}
		if strings.EqualFold(strings.TrimSpace(req.ExecutionMode), "live") {
			walletID := strings.TrimSpace(req.WalletID)
			if walletID == "" {
				writeError(w, 400, "walletId (Custody V2 EVM wallet) is required for live Polymarket execution")
				return
			}
			if h.hasAnyOwnerAuth(ctx) {
				res, ok := h.executeBoundEVMSign(w, r, ctx, token, rel, walletID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					_, signReq, execFn, pErr := exec.PrepareLive(pCtx, req)
					return signReq, execFn, pErr
				}, writePredictionError)
				if !ok {
					return
				}
				writeJSON(w, 200, map[string]any{"order": res})
				return
			}
		}
		rec, err := exec.Execute(ctx, req)
		if err != nil {
			writePredictionError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"order": rec})

	case "polymarket/l2-status":
		if !method(http.MethodGet) {
			return
		}
		status, err := h.store.predictionKeys.GetPolymarketL2Status(q.Get("walletId"), q.Get("network"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"status": status})

	case "polymarket/l2-derive":
		var req account
		if !method(http.MethodPost) || !h.decodeMutation(w, r, token, true, 8*1024, &req) {
			return
		}
		walletID, ok := requireWallet(req.WalletID)
		if !ok {
			return
		}
		if h.hasAnyOwnerAuth(ctx) {
			res, ok := h.executeBoundEVMSign(w, r, ctx, token, rel, walletID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
				return exec.PrepareDerivePolymarketL2Credentials(pCtx, walletID, req.Network)
			}, writeCustodyError)
			if !ok {
				return
			}
			writeJSON(w, 200, map[string]any{"status": res})
			return
		}
		status, err := exec.DerivePolymarketL2Credentials(ctx, walletID, req.Network)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"status": status})

	case "polymarket/orders/cancel":
		var req struct {
			OrderID string `json:"orderId"`
		}
		if !method(http.MethodPost) || !h.decodeMutation(w, r, token, true, 8*1024, &req) {
			return
		}
		denied := errors.New("step-up response sent")
		rec, err := exec.CancelPolymarketOrder(ctx, req.OrderID, func(wallet string) (context.Context, error) {
			auth, ok := h.requireStepUpCtx(w, r, token, "polymarket-order", wallet)
			if !ok {
				return nil, denied
			}
			return attachOwnerProofFromCtx(ctx, auth), nil
		})
		if err != nil {
			if err != denied {
				writePredictionError(w, err)
			}
			return
		}
		writeJSON(w, 200, map[string]any{"order": rec})

	case "polymarket/orders/sync":
		var req account
		if !method(http.MethodPost) || !h.decodeMutation(w, r, token, true, 8*1024, &req) {
			return
		}
		res, err := exec.Sync(ctx, req.WalletID, req.Network)
		if err != nil {
			writePredictionError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{
			"sync":   res,
			"orders": res.Orders,
		})

	case "polymarket/readiness":
		if !method(http.MethodGet) {
			return
		}
		readiness, err := exec.CheckPolymarketPolygonReadiness(ctx, q.Get("walletId"), q.Get("network"), flag("negRisk"), flag("force"))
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
		var req struct {
			WalletID string `json:"walletId"`
			custody.PolymarketApprovalRequest
		}
		if !method(http.MethodPost) || !h.decodeMutation(w, r, token, true, 8*1024, &req) {
			return
		}
		walletID, ok := requireWallet(req.WalletID)
		if !ok {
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
		result, readiness, err := exec.ApprovePolymarketContracts(execCtx, walletID, req.Network, req.IncludeNegRisk, req.MaxApprovalUSD, req.DryRun)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{
			"approval":  result,
			"readiness": readiness,
		})

	case "polymarket/positions":
		if !method(http.MethodGet) {
			return
		}
		summary, err := exec.ListPolymarketPositions(ctx, q.Get("walletId"), flag("force"))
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
		var req struct {
			WalletID string `json:"walletId"`
			custody.PolymarketRedeemRequest
		}
		if !method(http.MethodPost) || !h.decodeMutation(w, r, token, true, 8*1024, &req) {
			return
		}
		walletID, ok := requireWallet(req.WalletID)
		if !ok {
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
		result, positions, err := exec.RedeemPolymarketPosition(execCtx, walletID, req.Network, req.ConditionID, req.NegRisk, req.YesAmountAtoms, req.NoAmountAtoms, req.DryRun)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{
			"redeem":  result,
			"summary": positions,
		})

	case "polymarket/search":
		if !method(http.MethodGet) {
			return
		}
		limit, lErr := queryPositiveInt(q.Get("limit"), 20, 50)
		if lErr != nil {
			writeError(w, 400, lErr.Error())
			return
		}
		markets, err := exec.SearchPolymarketMarkets(ctx, q.Get("q"), limit)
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
			cfg, err := h.store.funds.GetPolymarketWalletConfig(q.Get("walletId"))
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"config": cfg})
		case http.MethodPut:
			var cfg wallets.PolymarketWalletConfig
			if !h.decodeMutation(w, r, token, true, 8*1024, &cfg) {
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
		if !method(http.MethodPost) {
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
	if err := decodeToolArgs(args, &in); err != nil {
		return nil, err
	}
	rt, err := s.predictionsService()
	if err != nil {
		return nil, err
	}
	return predictionBook(ctx, rt, in.MarketID, in.Slug, s.now)
}

func predictionBook(ctx context.Context, rt *tradeexec.PredictionRuntime, id, slug string, now func() time.Time) (map[string]any, error) {
	book, err := rt.Client.FetchMarketBook(ctx, id, slug)
	if err != nil {
		return nil, err
	}
	audit := predictions.AuditResolutionRules(book, predictions.RuleAuditOptions{}, now().UTC())
	return map[string]any{
		"book":      book,
		"ruleAudit": audit,
		"builder":   onchain.EffectivePolymarketBuilderSchedule(),
	}, nil
}

func writePredictionError(w http.ResponseWriter, err error) {
	body := map[string]any{"error": err.Error()}
	var veto tradeexec.PredictionVeto
	switch {
	case errors.Is(err, ErrPolymarketRuleVeto):
		body["code"] = tasks.RejectRuleAudit
		if errors.As(err, &veto) {
			body["ruleAudit"] = veto.Record.RuleAudit
		}
	case errors.Is(err, trade.ErrStoryRiskRejected):
		body["code"] = tasks.RejectStoryRiskCap
	case errors.Is(err, predictions.ErrL2CredentialsRequired):
		body["code"] = "l2_creds_required"
	default:
		writeCustodyError(w, err)
		return
	}
	writeJSON(w, 422, body)
}
