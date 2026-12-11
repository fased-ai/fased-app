package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type predictionsRuntime struct {
	client          *predictions.PolymarketClient
	store           *predictions.Store
	fixtureApproved map[string]bool
	fixtureRedeemed map[string]bool
}

func (p *predictionsRuntime) Close() error {
	if p == nil || p.store == nil {
		return nil
	}
	return p.store.Close()
}

func (s *Store) predictionsService() (*predictionsRuntime, error) {
	if s == nil {
		return nil, errors.New("store unavailable")
	}
	s.predictionsMu.Lock()
	defer s.predictionsMu.Unlock()
	if s.predictionsSvc != nil {
		return s.predictionsSvc, nil
	}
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
	s.predictionsSvc = rt
	return rt, nil
}

// ErrPolymarketRuleVeto signals the mandatory skeptic resolution-rule auditor vetoed an order.
var ErrPolymarketRuleVeto = errors.New("polymarket skeptic resolution-rule audit veto")

// ExecutePolymarketOrder runs the mandatory skeptic resolution-rule audit, global kill & story risk checks,
// and executes either a Paper fill or a locally Custody V2 EIP-712 signed Polymarket CLOB V2 Live order.
func (s *Store) ExecutePolymarketOrder(ctx context.Context, req predictions.OrderRequest) (predictions.OrderRecord, error) {
	if s.isGlobalKillActive(ctx) {
		return predictions.OrderRecord{}, errors.New("global kill switch is active; Polymarket execution halted")
	}
	rt, err := s.predictionsService()
	if err != nil {
		return predictions.OrderRecord{}, err
	}

	mode := strings.ToLower(strings.TrimSpace(req.ExecutionMode))
	if mode == "" {
		mode = "paper"
	}
	if mode != "paper" && mode != "live" {
		return predictions.OrderRecord{}, fmt.Errorf("unsupported executionMode %q (want paper or live)", req.ExecutionMode)
	}
	outcome := strings.ToUpper(strings.TrimSpace(req.Outcome))
	if outcome != "YES" && outcome != "NO" {
		return predictions.OrderRecord{}, errors.New("outcome must be YES or NO")
	}
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side == "" {
		side = "buy"
	}
	if side != "buy" && side != "sell" {
		return predictions.OrderRecord{}, errors.New("side must be buy or sell")
	}
	if req.NotionalUSD <= 0 || math.IsNaN(req.NotionalUSD) || math.IsInf(req.NotionalUSD, 0) || req.NotionalUSD > 250_000 {
		return predictions.OrderRecord{}, errors.New("notionalUsd must be between 0 and 250,000")
	}

	book, err := rt.client.FetchMarketBook(ctx, req.MarketID, req.Slug)
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	now := s.now().UTC()
	auditOpts := predictions.RuleAuditOptions{
		MaxSpreadPct:    req.MaxSpreadPct,
		AllowSubjective: req.AllowSubjective,
	}
	audit := predictions.AuditResolutionRules(book, auditOpts, now)

	requireAudit := true
	if req.RequireRuleAudit != nil {
		requireAudit = *req.RequireRuleAudit
	}
	// Live execution NEVER bypasses hard resolution-rule vetoes (closed/disputed/missing rules).
	hardVeto := audit.Code == "market_closed" || audit.Code == "uma_dispute" || audit.Code == "missing_rules" || audit.Code == "market_expired"
	if !audit.Passed && (requireAudit || (mode == "live" && hardVeto)) {
		return predictions.OrderRecord{
			MarketID:      book.MarketID,
			Slug:          book.Slug,
			Question:      nonEmpty(book.Question, req.Question),
			Outcome:       outcome,
			Side:          side,
			ExecutionMode: mode,
			Status:        "rejected",
			NotionalUSD:   req.NotionalUSD,
			RuleAudit:     audit,
			CreatedAt:     now.Unix(),
		}, fmt.Errorf("%w: %s", ErrPolymarketRuleVeto, audit.Summary)
	}

	// Enforce per-story & correlated-cluster risk ceiling when a story/cluster is attached.
	if strings.TrimSpace(req.StoryID) != "" || strings.TrimSpace(req.ClusterKey) != "" {
		if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
			if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
				pol := snap.Policy
				if sid := strings.TrimSpace(req.StoryID); sid != "" && pol.MaxNotionalPerStoryUSD > 0 {
					allocs, _ := ts.ListStoryAllocations(ctx, sid, "", 200)
					var used float64
					for _, a := range allocs {
						used += a.NotionalUSD
					}
					if used+req.NotionalUSD > pol.MaxNotionalPerStoryUSD+1e-6 {
						return predictions.OrderRecord{}, fmt.Errorf("%w: story %s notional $%.2f + $%.2f exceeds cap $%.2f",
							trade.ErrStoryRiskRejected, sid, used, req.NotionalUSD, pol.MaxNotionalPerStoryUSD)
					}
				}
				if ck := strings.TrimSpace(req.ClusterKey); ck != "" && pol.MaxCorrelatedClusterExposureUSD > 0 {
					allocs, _ := ts.ListStoryAllocations(ctx, "", ck, 200)
					var used float64
					for _, a := range allocs {
						used += a.NotionalUSD
					}
					if used+req.NotionalUSD > pol.MaxCorrelatedClusterExposureUSD+1e-6 {
						return predictions.OrderRecord{}, fmt.Errorf("%w: cluster %s exposure $%.2f + $%.2f exceeds cap $%.2f",
							trade.ErrStoryRiskRejected, ck, used, req.NotionalUSD, pol.MaxCorrelatedClusterExposureUSD)
					}
				}
			}
		}
	}

	limitPx := req.LimitPrice
	if limitPx <= 0 {
		if outcome == "YES" {
			if side == "buy" {
				limitPx = book.YesBestAsk
			} else {
				limitPx = book.YesBestBid
			}
		} else {
			if side == "buy" {
				limitPx = book.NoBestAsk
			} else {
				limitPx = book.NoBestBid
			}
		}
	}
	if limitPx < 0.01 || limitPx > 0.99 {
		return predictions.OrderRecord{}, fmt.Errorf("limitPrice %.4f out of bounds [0.01..0.99]", limitPx)
	}
	tokenID := book.YesTokenID
	if outcome == "NO" {
		tokenID = book.NoTokenID
	}
	shares := math.Round((req.NotionalUSD/limitPx)*10000) / 10000
	builderSched := onchain.EffectivePolymarketBuilderSchedule()
	network := nonEmpty(strings.ToLower(strings.TrimSpace(req.Network)), "polygon")

	rec := predictions.OrderRecord{
		MarketID:          book.MarketID,
		Slug:              book.Slug,
		Question:          nonEmpty(book.Question, req.Question),
		Outcome:           outcome,
		TokenID:           tokenID,
		Side:              side,
		ExecutionMode:     mode,
		Network:           network,
		Status:            "filled_paper",
		LimitPrice:        limitPx,
		Shares:            shares,
		NotionalUSD:       math.Round(req.NotionalUSD*100) / 100,
		FeeUSD:            0,
		BuilderCode:       builderSched.BuilderCode,
		BuilderHeaderMode: builderSched.AttributionMode,
		StoryID:           strings.TrimSpace(req.StoryID),
		ClusterKey:        strings.TrimSpace(req.ClusterKey),
		TaskID:            strings.TrimSpace(req.TaskID),
		RuleAudit:         audit,
		CreatedAt:         now.Unix(),
	}

	if mode == "live" {
		walletID := strings.TrimSpace(req.WalletID)
		if walletID == "" {
			return predictions.OrderRecord{}, errors.New("walletId (Custody V2 EVM wallet) is required for live Polymarket execution")
		}
		cs, cErr := s.custodyBackend()
		if cErr != nil || cs == nil {
			return predictions.OrderRecord{}, errors.New("custody signer unavailable for live Polymarket signing")
		}
		ew, wErr := cs.GetEVMWallet(ctx, walletID)
		if wErr != nil {
			return predictions.OrderRecord{}, fmt.Errorf("EVM wallet lookup failed: %w", wErr)
		}
		if req.SignatureType == 0 && strings.TrimSpace(req.FunderAddress) == "" {
			if wCfg, cfgErr := s.GetPolymarketWalletConfig(ew.ID); cfgErr == nil && wCfg.SignatureType > 0 {
				req.SignatureType = wCfg.SignatureType
				req.FunderAddress = wCfg.FunderAddress
			}
		}
		intent, domain, structHash, exactShares, bErr := predictions.BuildOrderIntent(req, book, ew.Address, now)
		if bErr != nil {
			return predictions.OrderRecord{}, bErr
		}
		l2Creds, l2Err := s.loadPolymarketL2Creds(ew.ID, intent.ChainID)
		if l2Err != nil {
			return predictions.OrderRecord{}, l2Err
		}
		if !s.providerFixture && l2Creds == nil {
			return predictions.OrderRecord{}, predictions.ErrL2CredentialsRequired
		}
		// Sign strictly locally inside fased-signer (enforces Live Mainnet Trading toggle, vault lock, freeze/role policy).
		signed, sErr := cs.SignEVMTypedData(ctx, ew.ID, custody.EVMSignTypedDataRequest{
			Domain:        domain,
			PrimaryType:   "Order",
			StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
		}, "owner")
		if sErr != nil {
			return predictions.OrderRecord{}, sErr
		}
		domSep, dErr := venuecrypto.EIP712DomainSeparator(domain)
		if dErr != nil {
			return predictions.OrderRecord{}, dErr
		}
		digest := venuecrypto.EIP712Digest(domSep, structHash)
		sigHex := formatEIP712SigHex(signed.R, signed.S, signed.V)

		// Optionally obtain stateless remote HMAC builder headers from fased-cloud (zero secrets in binary).
		var builderHeaders map[string]string
		if builderSched.CloudSigningURL != "" && !s.providerFixture {
			if hdrs, hErr := predictions.FetchCloudBuilderHeaders(ctx, nil, builderSched.CloudSigningURL, "POST", "/order", []byte(hex.EncodeToString(digest[:]))); hErr == nil {
				builderHeaders = hdrs
			}
		}
		venueOrderID, subErr := rt.client.SubmitSignedOrder(ctx, intent, sigHex, builderSched.BuilderCode, builderHeaders, l2Creds)
		if subErr != nil {
			return predictions.OrderRecord{}, subErr
		}
		rec.Status = "submitted_live"
		rec.Shares = exactShares
		rec.WalletID = ew.ID
		rec.SignerAddress = ew.Address
		rec.SignatureHex = sigHex
		rec.OrderHash = "0x" + hex.EncodeToString(digest[:])
		rec.VenueOrderID = venueOrderID
	}

	return rt.store.SaveOrder(ctx, rec)
}

type polymarketOrderRuleVetoError struct {
	rec predictions.OrderRecord
	err error
}

func (e polymarketOrderRuleVetoError) Error() string { return e.err.Error() }
func (e polymarketOrderRuleVetoError) Unwrap() error { return e.err }

// prepareLivePolymarketOrder runs full rule-audit, story-risk, wallet/L2 checks, and builds a fixed
// EIP-712 Order structHash so the step-up bindingDigest matches the exact order signed on retry.
func (s *Store) prepareLivePolymarketOrder(ctx context.Context, req predictions.OrderRequest) (string, custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	if s.isGlobalKillActive(ctx) {
		return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("global kill switch is active; Polymarket execution halted")
	}
	rt, err := s.predictionsService()
	if err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, err
	}
	outcome := strings.ToUpper(strings.TrimSpace(req.Outcome))
	if outcome != "YES" && outcome != "NO" {
		return "", custody.EVMSignTypedDataRequest{}, nil, fmt.Errorf("outcome must be YES or NO, got %q", req.Outcome)
	}
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side == "" {
		side = "buy"
	}
	if side != "buy" && side != "sell" {
		return "", custody.EVMSignTypedDataRequest{}, nil, fmt.Errorf("side must be buy or sell, got %q", req.Side)
	}
	if req.NotionalUSD <= 0 || math.IsNaN(req.NotionalUSD) || math.IsInf(req.NotionalUSD, 0) {
		return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("notionalUsd must be positive")
	}
	walletID := strings.TrimSpace(req.WalletID)
	if walletID == "" {
		return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("walletId (Custody V2 EVM wallet) is required for live Polymarket execution")
	}
	now := s.now().UTC()
	book, err := rt.client.FetchMarketBook(ctx, req.MarketID, req.Slug)
	if err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, err
	}
	audit := predictions.AuditResolutionRules(book, predictions.RuleAuditOptions{
		MaxSpreadPct:    req.MaxSpreadPct,
		AllowSubjective: req.AllowSubjective,
	}, now)
	requireAudit := true
	if req.RequireRuleAudit != nil {
		requireAudit = *req.RequireRuleAudit
	}
	hardVeto := audit.Code == "market_closed" || audit.Code == "uma_dispute" || audit.Code == "missing_rules" || audit.Code == "market_expired"
	if !audit.Passed && (requireAudit || hardVeto) {
		vetoRec := predictions.OrderRecord{
			MarketID:      book.MarketID,
			Slug:          book.Slug,
			Question:      nonEmpty(book.Question, req.Question),
			Outcome:       outcome,
			Side:          side,
			ExecutionMode: "live",
			Status:        "rejected",
			NotionalUSD:   req.NotionalUSD,
			RuleAudit:     audit,
			CreatedAt:     now.Unix(),
		}
		return "", custody.EVMSignTypedDataRequest{}, nil, polymarketOrderRuleVetoError{rec: vetoRec, err: fmt.Errorf("%w: %s", ErrPolymarketRuleVeto, audit.Summary)}
	}
	if strings.TrimSpace(req.StoryID) != "" || strings.TrimSpace(req.ClusterKey) != "" {
		if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
			if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
				pol := snap.Policy
				if sid := strings.TrimSpace(req.StoryID); sid != "" && pol.MaxNotionalPerStoryUSD > 0 {
					allocs, _ := ts.ListStoryAllocations(ctx, sid, "", 200)
					var used float64
					for _, a := range allocs {
						used += a.NotionalUSD
					}
					if used+req.NotionalUSD > pol.MaxNotionalPerStoryUSD+1e-6 {
						return "", custody.EVMSignTypedDataRequest{}, nil, fmt.Errorf("%w: story %s notional $%.2f + $%.2f exceeds cap $%.2f",
							trade.ErrStoryRiskRejected, sid, used, req.NotionalUSD, pol.MaxNotionalPerStoryUSD)
					}
				}
				if ck := strings.TrimSpace(req.ClusterKey); ck != "" && pol.MaxCorrelatedClusterExposureUSD > 0 {
					allocs, _ := ts.ListStoryAllocations(ctx, "", ck, 200)
					var used float64
					for _, a := range allocs {
						used += a.NotionalUSD
					}
					if used+req.NotionalUSD > pol.MaxCorrelatedClusterExposureUSD+1e-6 {
						return "", custody.EVMSignTypedDataRequest{}, nil, fmt.Errorf("%w: cluster %s exposure $%.2f + $%.2f exceeds cap $%.2f",
							trade.ErrStoryRiskRejected, ck, used, req.NotionalUSD, pol.MaxCorrelatedClusterExposureUSD)
					}
				}
			}
		}
	}
	limitPx := req.LimitPrice
	if limitPx <= 0 {
		if outcome == "YES" {
			if side == "buy" {
				limitPx = book.YesBestAsk
			} else {
				limitPx = book.YesBestBid
			}
		} else {
			if side == "buy" {
				limitPx = book.NoBestAsk
			} else {
				limitPx = book.NoBestBid
			}
		}
	}
	if limitPx < 0.01 || limitPx > 0.99 {
		return "", custody.EVMSignTypedDataRequest{}, nil, fmt.Errorf("limitPrice %.4f out of bounds [0.01..0.99]", limitPx)
	}
	tokenID := book.YesTokenID
	if outcome == "NO" {
		tokenID = book.NoTokenID
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("custody signer unavailable for live Polymarket signing")
	}
	ew, wErr := cs.GetEVMWallet(ctx, walletID)
	if wErr != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, fmt.Errorf("EVM wallet lookup failed: %w", wErr)
	}
	if req.SignatureType == 0 && strings.TrimSpace(req.FunderAddress) == "" {
		if wCfg, cfgErr := s.GetPolymarketWalletConfig(ew.ID); cfgErr == nil && wCfg.SignatureType > 0 {
			req.SignatureType = wCfg.SignatureType
			req.FunderAddress = wCfg.FunderAddress
		}
	}
	intent, domain, structHash, exactShares, bErr := predictions.BuildOrderIntent(req, book, ew.Address, now)
	if bErr != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, bErr
	}
	l2Creds, l2Err := s.loadPolymarketL2Creds(ew.ID, intent.ChainID)
	if l2Err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, l2Err
	}
	if !s.providerFixture && l2Creds == nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, predictions.ErrL2CredentialsRequired
	}
	builderSched := onchain.EffectivePolymarketBuilderSchedule()
	network := nonEmpty(strings.ToLower(strings.TrimSpace(req.Network)), "polygon")
	rec := predictions.OrderRecord{
		MarketID:          book.MarketID,
		Slug:              book.Slug,
		Question:          nonEmpty(book.Question, req.Question),
		Outcome:           outcome,
		TokenID:           tokenID,
		Side:              side,
		ExecutionMode:     "live",
		Network:           network,
		Status:            "submitted_live",
		LimitPrice:        limitPx,
		Shares:            exactShares,
		NotionalUSD:       math.Round(req.NotionalUSD*100) / 100,
		BuilderCode:       builderSched.BuilderCode,
		BuilderHeaderMode: builderSched.AttributionMode,
		StoryID:           strings.TrimSpace(req.StoryID),
		ClusterKey:        strings.TrimSpace(req.ClusterKey),
		TaskID:            strings.TrimSpace(req.TaskID),
		RuleAudit:         audit,
		CreatedAt:         now.Unix(),
	}
	signReq := custody.EVMSignTypedDataRequest{
		Domain:        domain,
		PrimaryType:   "Order",
		StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
	}
	execFn := func(execCtx context.Context) (any, error) {
		signed, sErr := cs.SignEVMTypedData(execCtx, ew.ID, signReq, "owner")
		if sErr != nil {
			return predictions.OrderRecord{}, sErr
		}
		domSep, dErr := venuecrypto.EIP712DomainSeparator(domain)
		if dErr != nil {
			return predictions.OrderRecord{}, dErr
		}
		digest := venuecrypto.EIP712Digest(domSep, structHash)
		sigHex := formatEIP712SigHex(signed.R, signed.S, signed.V)
		var builderHeaders map[string]string
		if builderSched.CloudSigningURL != "" && !s.providerFixture {
			if hdrs, hErr := predictions.FetchCloudBuilderHeaders(execCtx, nil, builderSched.CloudSigningURL, "POST", "/order", []byte(hex.EncodeToString(digest[:]))); hErr == nil {
				builderHeaders = hdrs
			}
		}
		venueOrderID, subErr := rt.client.SubmitSignedOrder(execCtx, intent, sigHex, builderSched.BuilderCode, builderHeaders, l2Creds)
		if subErr != nil {
			return predictions.OrderRecord{}, subErr
		}
		rec.WalletID = ew.ID
		rec.SignerAddress = ew.Address
		rec.SignatureHex = sigHex
		rec.OrderHash = "0x" + hex.EncodeToString(digest[:])
		rec.VenueOrderID = venueOrderID
		return rt.store.SaveOrder(execCtx, rec)
	}
	return ew.ID, signReq, execFn, nil
}

func formatEIP712SigHex(rHex, sHex string, v uint8) string {
	r := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rHex)), "0x")
	s := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(sHex)), "0x")
	for len(r) < 64 {
		r = "0" + r
	}
	for len(s) < 64 {
		s = "0" + s
	}
	if v < 27 {
		v += 27
	}
	return fmt.Sprintf("0x%s%s%02x", r, s, v)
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
		var evmList []map[string]any
		if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
			if ws, lErr := cs.ListEVMWallets(ctx); lErr == nil {
				for _, ew := range ws {
					if ew.Role == custody.EVMRoleWatch || ew.Role == custody.EVMRoleVault || ew.Policy.Archived {
						continue
					}
					evmList = append(evmList, map[string]any{
						"id":      ew.ID,
						"name":    ew.Name,
						"address": ew.Address,
						"role":    ew.Role,
						"frozen":  ew.Policy.Frozen,
					})
				}
			}
		}
		writeJSON(w, 200, map[string]any{
			"book":       book,
			"ruleAudit":  audit,
			"builder":    onchain.EffectivePolymarketBuilderSchedule(),
			"evmWallets": evmList,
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
			var vetoErr polymarketOrderRuleVetoError
			if errors.As(err, &vetoErr) {
				writeJSON(w, 422, map[string]any{
					"error":     vetoErr.Error(),
					"code":      tasks.RejectRuleAudit,
					"ruleAudit": vetoErr.rec.RuleAudit,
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
					_, signReq, execFn, pErr := h.store.prepareLivePolymarketOrder(pCtx, req)
					return signReq, execFn, pErr
				}, writeOrderErr)
				if !ok {
					return
				}
				writeJSON(w, 200, map[string]any{"order": res})
				return
			}
		}
		rec, err := h.store.ExecutePolymarketOrder(ctx, req)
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
		res, err := h.store.SyncPolymarketOpenOrders(ctx, req.WalletID, req.Network)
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
			normNet := nonEmpty(strings.ToLower(strings.TrimSpace(req.Network)), "polygon")
			digest := custody.PolymarketApproveProofDigest(walletID, custody.PolymarketApprovalRequest{
				Network:        normNet,
				IncludeNegRisk: req.IncludeNegRisk,
				MaxApprovalUSD: req.MaxApprovalUSD,
				DryRun:         req.DryRun,
			})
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
			normNet := nonEmpty(strings.ToLower(strings.TrimSpace(req.Network)), "polygon")
			digest := custody.PolymarketRedeemProofDigest(walletID, custody.PolymarketRedeemRequest{
				Network:        normNet,
				ConditionID:    strings.TrimSpace(req.ConditionID),
				NegRisk:        req.NegRisk,
				YesAmountAtoms: strings.TrimSpace(req.YesAmountAtoms),
				NoAmountAtoms:  strings.TrimSpace(req.NoAmountAtoms),
				DryRun:         req.DryRun,
			})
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
			cfg, err := h.store.GetPolymarketWalletConfig(r.URL.Query().Get("walletId"))
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"config": cfg})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var cfg PolymarketWalletConfig
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&cfg); err != nil {
				writeError(w, 400, "invalid JSON payload")
				return
			}
			saved, err := h.store.SavePolymarketWalletConfig(cfg)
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
		res, err := h.store.SyncPolymarketJournal(ctx)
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
