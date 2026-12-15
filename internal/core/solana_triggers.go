package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
)

const (
	jupiterTriggerV1CreateURL       = "https://api.jup.ag/trigger/v1/createOrder"
	jupiterTriggerV1CancelURL       = "https://api.jup.ag/trigger/v1/cancelOrder"
	jupiterTriggerV1OrdersURL       = "https://api.jup.ag/trigger/v1/getTriggerOrders"
	jupiterTriggerV1LiteCreateURL   = "https://lite-api.jup.ag/trigger/v1/createOrder"
	jupiterTriggerV1LiteCancelURL   = "https://lite-api.jup.ag/trigger/v1/cancelOrder"
	jupiterTriggerV1LiteOrdersURL   = "https://lite-api.jup.ag/trigger/v1/getTriggerOrders"
	jupiterRecurringV1CreateURL     = "https://api.jup.ag/recurring/v1/createOrder"
	jupiterRecurringV1CancelURL     = "https://api.jup.ag/recurring/v1/cancelOrder"
	jupiterRecurringV1OrdersURL     = "https://api.jup.ag/recurring/v1/getRecurringOrders"
	jupiterRecurringV1LiteCreateURL = "https://lite-api.jup.ag/recurring/v1/createOrder"
	jupiterRecurringV1LiteCancelURL = "https://lite-api.jup.ag/recurring/v1/cancelOrder"
	jupiterRecurringV1LiteOrdersURL = "https://lite-api.jup.ag/recurring/v1/getRecurringOrders"
)

func (s *Store) jupiterOrderEndpoint(apiURL, liteURL string) string {
	if strings.TrimSpace(s.jupiterAPIKey()) != "" {
		return apiURL
	}
	return liteURL
}

func extractJupiterErrMsg(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var parsed struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Cause   string `json:"cause"`
	}
	if json.Unmarshal(raw, &parsed) == nil {
		msg := firstNonEmptyStr(parsed.Error, firstNonEmptyStr(parsed.Message, parsed.Cause))
		if len(msg) > 180 {
			msg = msg[:180]
		}
		return msg
	}
	txt := strings.TrimSpace(string(raw))
	if len(txt) > 120 {
		txt = txt[:120]
	}
	return txt
}

func isSolanaStableMint(mint string) bool {
	m := strings.TrimSpace(mint)
	return m == onchain.USDC || m == onchain.USDT
}

func resolveDefaultSolanaTrackMint(inMint, outMint, inSym, outSym string) (string, string) {
	// Track the non-quote asset so USDC->TOKEN, USDT->TOKEN, SOL->TOKEN, TOKEN->USDC,
	// TOKEN->USDT, and TOKEN->SOL all target TOKEN's USD price naturally.
	if isSolanaStableMint(inMint) {
		return outMint, outSym
	}
	if strings.TrimSpace(inMint) == onchain.SOL && !isSolanaStableMint(outMint) {
		return outMint, outSym
	}
	return inMint, inSym
}

type preparedJupiterOrderPlan struct {
	orderPub    string
	walletID    string
	revID       string
	txDigest    string
	actor       string
	autoAllowed bool
}

func (s *Store) executePreparedJupiterOrder(ctx context.Context, plan preparedJupiterOrderPlan) (string, error) {
	if plan.revID == "" {
		return plan.orderPub, nil
	}
	cs, csErr := s.custodyBackend()
	if csErr != nil || cs == nil {
		return "", errors.New("custody signer unavailable for Jupiter order execution")
	}
	if _, eErr := cs.ExecuteNativeReview(ctx, plan.walletID, plan.revID, plan.actor); eErr != nil {
		return "", fmt.Errorf("broadcast jupiter order tx: %w", eErr)
	}
	return firstNonEmptyStr(plan.orderPub, plan.revID), nil
}

func (s *Store) prepareJupiterTriggerV1Order(
	ctx context.Context,
	w custody.WalletPublic,
	inMint, outMint string,
	inDec, outDec uint8,
	amountHuman string,
	targetPriceUSD float64,
	inPriceUSD float64,
	expiresAt int64,
) (preparedJupiterOrderPlan, error) {
	if s.providerFixture && s.marketDataTransport == nil {
		return preparedJupiterOrderPlan{orderPub: "JupTrigV1FixtureOrder1111111111111111111111"}, nil
	}
	if s.isGlobalKillActive(ctx) {
		return preparedJupiterOrderPlan{}, errGlobalKillSwitchActive
	}
	cs, csErr := s.custodyBackend()
	if csErr != nil || cs == nil {
		return preparedJupiterOrderPlan{}, errors.New("custody signer unavailable for Jupiter Trigger V1 order")
	}
	if err := s.checkMainnetCustodyAllowed(ctx, cs, w.ID); err != nil {
		return preparedJupiterOrderPlan{}, err
	}
	inRaw, err := custody.ParseHumanAmountToRaw(amountHuman, inDec)
	if err != nil || inRaw == 0 {
		return preparedJupiterOrderPlan{}, errors.New("invalid making amount for on-chain Trigger V1")
	}
	if targetPriceUSD <= 0 {
		return preparedJupiterOrderPlan{}, errors.New("targetPriceUsd required for on-chain Trigger V1")
	}
	// Derive takingAmount and conservative USD valuation from input notional / targetPriceUSD.
	// Support USDC/USDT and SOL as quote assets without hardcoding prices or clamping takingRaw = 0 to 1 atomic unit.
	var takingRaw uint64
	var estUSD float64
	resolveMintUSD := func(mint string, hint float64) float64 {
		if hint > 0 {
			return hint
		}
		if isSolanaStableMint(mint) {
			return 1.0
		}
		if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
			if pMap := eng.FetchPrices(ctx, []string{mint}); pMap[mint].USDPrice > 0 {
				return pMap[mint].USDPrice
			}
			if mMap := eng.LookupMints(ctx, []string{mint}, s.walletAccountReader(cs, w.ID)); mMap[mint].PriceUSD > 0 {
				return mMap[mint].PriceUSD
			}
		}
		return 0
	}
	switch {
	case isSolanaStableMint(inMint):
		estUSD = float64(inRaw) / math.Pow10(int(inDec))
		takingRaw = uint64(math.Round((estUSD / targetPriceUSD) * math.Pow10(int(outDec))))
	case isSolanaStableMint(outMint):
		tokIn := float64(inRaw) / math.Pow10(int(inDec))
		estUSD = tokIn * targetPriceUSD
		if inPriceUSD > 0 {
			estUSD = tokIn * inPriceUSD
		}
		takingRaw = uint64(math.Round(tokIn * targetPriceUSD * math.Pow10(int(outDec))))
	case strings.TrimSpace(outMint) == onchain.SOL && !isSolanaStableMint(inMint):
		// Selling TOKEN -> SOL at targetPriceUSD for TOKEN: compute SOL out using live SOL USD price.
		solPriceUSD := resolveMintUSD(onchain.SOL, 0)
		if solPriceUSD <= 0 {
			return preparedJupiterOrderPlan{}, errors.New("unable to price SOL quote mint for Jupiter Trigger V1 order")
		}
		tokIn := float64(inRaw) / math.Pow10(int(inDec))
		targetNotionalUSD := tokIn * targetPriceUSD
		estUSD = targetNotionalUSD
		if curInPx := resolveMintUSD(inMint, inPriceUSD); curInPx > 0 {
			estUSD = tokIn * curInPx
		}
		takingRaw = uint64(math.Round((targetNotionalUSD / solPriceUSD) * math.Pow10(int(outDec))))
	default:
		// Buying SOL -> TOKEN (or TOKEN_A -> TOKEN_B) at targetPriceUSD for output token.
		inPx := resolveMintUSD(inMint, inPriceUSD)
		if inPx <= 0 {
			return preparedJupiterOrderPlan{}, errors.New("unable to price input mint for Jupiter Trigger V1 order")
		}
		estUSD = (float64(inRaw) / math.Pow10(int(inDec))) * inPx
		takingRaw = uint64(math.Round((estUSD / targetPriceUSD) * math.Pow10(int(outDec))))
	}
	if estUSD <= 0 {
		return preparedJupiterOrderPlan{}, errors.New("unable to determine USD valuation for Jupiter Trigger V1 order")
	}
	if takingRaw == 0 {
		return preparedJupiterOrderPlan{}, errors.New("computed takingAmount is zero; check target price, quantity, and token decimals")
	}
	params := map[string]any{
		"makingAmount": strconv.FormatUint(inRaw, 10),
		"takingAmount": strconv.FormatUint(takingRaw, 10),
	}
	if expiresAt > 0 {
		params["expiredAt"] = strconv.FormatInt(expiresAt, 10)
	}
	bodyBytes, _ := json.Marshal(map[string]any{
		"inputMint":  inMint,
		"outputMint": outMint,
		"maker":      w.PublicKey,
		"payer":      w.PublicKey,
		"params":     params,
	})
	createURL := s.jupiterOrderEndpoint(jupiterTriggerV1CreateURL, jupiterTriggerV1LiteCreateURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, createURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return preparedJupiterOrderPlan{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if apiKey := s.jupiterAPIKey(); apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
	}
	resp, err := s.jupiterHTTPClient().Do(req)
	if err != nil {
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter trigger v1 unreachable: %w", err)
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxJupiterRespBytes+1))
	_ = resp.Body.Close()
	if rErr != nil || resp.StatusCode != http.StatusOK || len(raw) > maxJupiterRespBytes {
		if detail := extractJupiterErrMsg(raw); detail != "" {
			return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter trigger v1 createOrder failed (HTTP %d): %s", resp.StatusCode, detail)
		}
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter trigger v1 createOrder failed (HTTP %d)", resp.StatusCode)
	}
	var parsed struct {
		Order       string `json:"order"`
		Transaction string `json:"transaction"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || strings.TrimSpace(parsed.Order) == "" {
		return preparedJupiterOrderPlan{}, errors.New("malformed jupiter trigger v1 response")
	}
	plan := preparedJupiterOrderPlan{
		orderPub: strings.TrimSpace(parsed.Order),
		walletID: w.ID,
		actor:    "owner:jupiter-trigger-v1-create",
	}
	txB64 := strings.TrimSpace(parsed.Transaction)
	if txB64 != "" {
		rev, pErr := cs.PrepareReview(ctx, custody.PrepareReviewRequest{
			WalletID:            w.ID,
			Operation:           "jupiter.triggerV1",
			Mint:                inMint,
			OutputMint:          outMint,
			Decimals:            inDec,
			OutputDecimals:      outDec,
			AmountRaw:           inRaw,
			MinOutputRaw:        takingRaw,
			AmountHuman:         amountHuman,
			EstimatedUSD:        estUSD,
			RawUnsignedTxBase64: txB64,
		})
		if pErr != nil {
			return preparedJupiterOrderPlan{}, fmt.Errorf("prepare jupiter trigger v1 tx: %w", pErr)
		}
		if !rev.SimulationOK {
			return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter trigger v1 simulation failed: %s", firstNonEmptyStr(rev.SimulationError, "rejected"))
		}
		plan.revID = rev.ID
		plan.txDigest = rev.TxDigest
		plan.autoAllowed = custody.AllowInteractiveAutoExecution(w, rev, plan.actor)
	}
	return plan, nil
}

func (s *Store) createJupiterTriggerV1Order(
	ctx context.Context,
	w custody.WalletPublic,
	inMint, outMint string,
	inDec, outDec uint8,
	amountHuman string,
	targetPriceUSD float64,
	inPriceUSD float64,
	expiresAt int64,
) (string, error) {
	plan, err := s.prepareJupiterTriggerV1Order(ctx, w, inMint, outMint, inDec, outDec, amountHuman, targetPriceUSD, inPriceUSD, expiresAt)
	if err != nil {
		return "", err
	}
	return s.executePreparedJupiterOrder(ctx, plan)
}

func (s *Store) prepareCancelJupiterTriggerV1Order(ctx context.Context, tr trade.SolanaTrigger) (preparedJupiterOrderPlan, error) {
	if s.providerFixture && s.marketDataTransport == nil {
		return preparedJupiterOrderPlan{}, nil
	}
	if strings.TrimSpace(tr.OnchainOrderPubkey) == "" {
		return preparedJupiterOrderPlan{}, nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return preparedJupiterOrderPlan{}, errors.New("custody signer unavailable for Jupiter Trigger V1 cancel")
	}
	w, err := cs.GetWallet(ctx, tr.WalletID)
	if err != nil {
		return preparedJupiterOrderPlan{}, err
	}
	if err := s.checkMainnetCustodyAllowed(ctx, cs, w.ID); err != nil {
		return preparedJupiterOrderPlan{}, err
	}
	bodyBytes, _ := json.Marshal(map[string]any{
		"maker": w.PublicKey,
		"order": strings.TrimSpace(tr.OnchainOrderPubkey),
	})
	cancelURL := s.jupiterOrderEndpoint(jupiterTriggerV1CancelURL, jupiterTriggerV1LiteCancelURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cancelURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return preparedJupiterOrderPlan{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if apiKey := s.jupiterAPIKey(); apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
	}
	resp, err := s.jupiterHTTPClient().Do(req)
	if err != nil {
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter trigger v1 cancel unreachable: %w", err)
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxJupiterRespBytes+1))
	_ = resp.Body.Close()
	if rErr != nil || resp.StatusCode != http.StatusOK || len(raw) > maxJupiterRespBytes {
		if detail := extractJupiterErrMsg(raw); detail != "" {
			return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter trigger v1 cancelOrder failed (HTTP %d): %s", resp.StatusCode, detail)
		}
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter trigger v1 cancelOrder failed (HTTP %d)", resp.StatusCode)
	}
	var parsed struct {
		Transaction string `json:"transaction"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || strings.TrimSpace(parsed.Transaction) == "" {
		return preparedJupiterOrderPlan{}, errors.New("malformed jupiter trigger v1 cancel response")
	}
	rev, pErr := cs.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:            w.ID,
		Operation:           "jupiter.triggerV1",
		Mint:                tr.InputMint,
		OutputMint:          tr.OutputMint,
		AmountHuman:         "0",
		RawUnsignedTxBase64: strings.TrimSpace(parsed.Transaction),
	})
	if pErr != nil {
		return preparedJupiterOrderPlan{}, fmt.Errorf("prepare jupiter trigger v1 cancel tx: %w", pErr)
	}
	if !rev.SimulationOK {
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter trigger v1 cancel simulation failed: %s", firstNonEmptyStr(rev.SimulationError, "rejected"))
	}
	actor := "owner:jupiter-trigger-v1-cancel"
	return preparedJupiterOrderPlan{
		orderPub:    strings.TrimSpace(tr.OnchainOrderPubkey),
		walletID:    w.ID,
		revID:       rev.ID,
		txDigest:    rev.TxDigest,
		actor:       actor,
		autoAllowed: custody.AllowInteractiveAutoExecution(w, rev, actor),
	}, nil
}

func (s *Store) cancelJupiterTriggerV1Order(ctx context.Context, tr trade.SolanaTrigger) error {
	plan, err := s.prepareCancelJupiterTriggerV1Order(ctx, tr)
	if err != nil {
		return err
	}
	_, err = s.executePreparedJupiterOrder(ctx, plan)
	return err
}

func (s *Store) evaluateSolanaTriggers(ctx context.Context, ts *trade.Service) (trade.SolanaTriggerEvalSummary, error) {
	if s == nil || ts == nil {
		return trade.SolanaTriggerEvalSummary{}, nil
	}
	if s.isExternalKillActiveForTrade(ctx) || s.isCustodyGlobalFrozen(ctx) {
		return trade.SolanaTriggerEvalSummary{Halted: true}, nil
	}
	priceLookup := func(pCtx context.Context, mints []string) map[string]trade.SolanaPricePoint {
		out := make(map[string]trade.SolanaPricePoint, len(mints))
		solMints := make([]string, 0, len(mints))
		wantBTC := false
		for _, m := range mints {
			if strings.EqualFold(strings.TrimSpace(m), "BTC") {
				wantBTC = true
				continue
			}
			solMints = append(solMints, m)
		}
		if wantBTC {
			if mEng := s.loadedWENMiningEngine(); mEng != nil {
				if pr := mEng.PriceRecorder(); pr != nil {
					if _, livePrice, _, stale, ok := pr.LiveQuote(pCtx); ok && !stale && livePrice > 0 {
						out["BTC"] = trade.SolanaPricePoint{PriceUSD: livePrice}
					} else if tick, ok := pr.CurrentTick(); ok && tick.Quote > 0 {
						out["BTC"] = trade.SolanaPricePoint{PriceUSD: tick.Quote}
					}
				}
			}
		}
		eng, err := s.solTokens()
		if err != nil || eng == nil || len(solMints) == 0 {
			return out
		}
		prices := eng.FetchPrices(pCtx, solMints)
		metas := eng.LookupMints(pCtx, solMints, nil)
		for _, m := range solMints {
			meta := metas[m]
			freezeActive := meta.FreezeAuthorityDisabled != nil && !*meta.FreezeAuthorityDisabled
			liq := prices[m].LiquidityUSD
			if liq <= 0 {
				liq = meta.LiquidityUSD
			}
			pt := trade.SolanaPricePoint{
				PriceUSD:              prices[m].USDPrice,
				MarketCapUSD:          meta.MarketCapUSD,
				LiquidityUSD:          liq,
				FreezeAuthorityActive: freezeActive,
				IsSus:                 meta.IsSus,
			}
			if pt.PriceUSD <= 0 {
				pt.PriceUSD = meta.PriceUSD
			}
			out[m] = pt
		}
		return out
	}
	swapExec := func(eCtx context.Context, trig trade.SolanaTrigger, _ string, inMint, outMint, amtHuman string) (string, error) {
		cs, err := s.custodyBackend()
		if err != nil || cs == nil {
			return "", errors.New("custody signer unavailable")
		}
		res, err := s.quoteJupiterSwap(eCtx, trig.WalletID, JupiterSwapQuoteRequest{
			WalletID:               trig.WalletID,
			InputMint:              inMint,
			OutputMint:             outMint,
			AmountHuman:            amtHuman,
			SlippageBps:            trig.SlippageBps,
			DynamicSlippage:        trig.DynamicSlippage,
			MevProtectMode:         trig.MevProtectMode,
			MevTipLamports:         trig.MevTipLamports,
			MaxPriorityFeeLamports: trig.MaxPriorityFeeLamports,
			PrepareReview:          true,
			IsBotOrAuto:            true,
			SkillGrantID:           trig.SkillGrantID,
			Venue:                  marketdata.VenueSolana,
		})
		if err != nil {
			return "", err
		}
		if trig.MaxPriceImpactBps > 0 {
			if impactPct, pErr := strconv.ParseFloat(strings.TrimSpace(res.PriceImpactPct), 64); pErr == nil {
				impactBps := math.Abs(impactPct) * 100.0
				if impactBps > float64(trig.MaxPriceImpactBps) {
					return "", fmt.Errorf("price impact %.2f%% exceeds maxPriceImpactBps %d", math.Abs(impactPct), trig.MaxPriceImpactBps)
				}
			}
		}
		if res.Review == nil {
			return "", errors.New("signer review unavailable")
		}
		if !res.Review.SimulationOK {
			return "", errors.New(firstNonEmptyStr(res.Review.SimulationError, "swap simulation failed"))
		}
		entry, err := cs.ExecuteNativeReview(eCtx, trig.WalletID, res.Review.ID, "sovereign-trigger:"+trig.ID)
		if err != nil {
			return "", err
		}
		sig := firstNonEmptyStr(entry.TxSignature, entry.ID)
		if outHuman := strings.TrimSpace(res.OutAmountHuman); outHuman != "" && outHuman != "0" {
			return sig + "|out=" + outHuman, nil
		}
		if outRaw, pErr := strconv.ParseUint(strings.TrimSpace(res.OutAmountRaw), 10, 64); pErr == nil && outRaw > 0 {
			outDec := res.OutputDecimals
			if outDec == 0 && outMint == onchain.SOL {
				outDec = 9
			} else if outDec == 0 && outMint == onchain.USDC {
				outDec = 6
			}
			outF := float64(outRaw) / math.Pow10(int(outDec))
			if outHuman := strconv.FormatFloat(outF, 'f', -1, 64); outHuman != "" && outHuman != "0" {
				return sig + "|out=" + outHuman, nil
			}
		}
		return sig, nil
	}
	sum, err := ts.EvaluateSolanaTriggers(ctx, priceLookup, swapExec)
	if err != nil && !errors.Is(err, context.Canceled) {
		coreLogger.Warn("solana triggers sweep held", "err", sanitizeDiagValue(err.Error(), 200))
	}
	_, _ = s.reconcileOnchainJupiterTriggers(ctx, ts)
	return sum, err
}

type jupTriggerOrderSnapshot struct {
	OrderKey    string `json:"orderKey"`
	Order       string `json:"order"`
	Status      string `json:"status"`
	CloseTx     string `json:"closeTx"`
	TxSignature string `json:"txSignature"`
}

func (s *Store) fetchJupiterTriggerV1Orders(ctx context.Context, makerPubkey, orderStatus string) ([]jupTriggerOrderSnapshot, error) {
	ordersURL := s.jupiterOrderEndpoint(jupiterTriggerV1OrdersURL, jupiterTriggerV1LiteOrdersURL)
	reqURL := fmt.Sprintf("%s?user=%s&orderStatus=%s", ordersURL, makerPubkey, orderStatus)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey := s.jupiterAPIKey(); apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
	}
	resp, err := s.jupiterHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxJupiterRespBytes+1))
	_ = resp.Body.Close()
	if rErr != nil || resp.StatusCode != http.StatusOK || len(raw) > maxJupiterRespBytes {
		return nil, fmt.Errorf("jupiter trigger v1 status HTTP %d", resp.StatusCode)
	}
	var out struct {
		Orders []jupTriggerOrderSnapshot `json:"orders"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Orders, nil
}

func (s *Store) reconcileOnchainJupiterTriggers(ctx context.Context, ts *trade.Service) (int, error) {
	if ts == nil {
		return 0, nil
	}
	all, err := ts.ListSolanaTriggers(ctx, "", trade.TriggerStatusActive)
	if err != nil {
		return 0, err
	}
	hasTriggerV1 := false
	hasRecurringV1 := false
	for _, tr := range all {
		if tr.Engine == trade.TriggerEngineOnchainJupV1 {
			hasTriggerV1 = true
		} else if tr.Engine == trade.TriggerEngineOnchainJupRecurring {
			hasRecurringV1 = true
		}
	}
	if !hasTriggerV1 && !hasRecurringV1 {
		return 0, nil
	}
	if s.providerFixture && s.marketDataTransport == nil {
		return ts.ReconcileOnchainSolanaTriggers(ctx, nil)
	}
	cs, _ := s.custodyBackend()
	type walletOrderCache struct {
		activeFetched           bool
		activeOrders            map[string]jupTriggerOrderSnapshot
		historyFetched          bool
		historyOrders           map[string]jupTriggerOrderSnapshot
		recurringActiveFetched  bool
		recurringActiveOrders   map[string]jupTriggerOrderSnapshot
		recurringHistoryFetched bool
		recurringHistoryOrders  map[string]jupTriggerOrderSnapshot
	}
	cacheByWallet := map[string]*walletOrderCache{}
	return ts.ReconcileOnchainSolanaTriggers(ctx, func(rCtx context.Context, tr trade.SolanaTrigger) (string, string, string, error) {
		orderKey := strings.TrimSpace(tr.OnchainOrderPubkey)
		if orderKey == "" || cs == nil {
			return "", "", "", nil
		}
		wc, ok := cacheByWallet[tr.WalletID]
		if !ok {
			wc = &walletOrderCache{
				activeOrders:           map[string]jupTriggerOrderSnapshot{},
				historyOrders:          map[string]jupTriggerOrderSnapshot{},
				recurringActiveOrders:  map[string]jupTriggerOrderSnapshot{},
				recurringHistoryOrders: map[string]jupTriggerOrderSnapshot{},
			}
			cacheByWallet[tr.WalletID] = wc
			w, wErr := cs.GetWallet(rCtx, tr.WalletID)
			if wErr == nil && strings.TrimSpace(w.PublicKey) != "" {
				if hasTriggerV1 {
					if actList, aErr := s.fetchJupiterTriggerV1Orders(rCtx, w.PublicKey, "active"); aErr == nil {
						wc.activeFetched = true
						for _, o := range actList {
							k := firstNonEmptyStr(o.OrderKey, o.Order)
							if k != "" {
								wc.activeOrders[k] = o
							}
						}
					}
					if histList, hErr := s.fetchJupiterTriggerV1Orders(rCtx, w.PublicKey, "history"); hErr == nil {
						wc.historyFetched = true
						for _, o := range histList {
							k := firstNonEmptyStr(o.OrderKey, o.Order)
							if k != "" {
								wc.historyOrders[k] = o
							}
						}
					}
				}
				if hasRecurringV1 {
					if rAct, rErr := s.fetchJupiterRecurringV1Orders(rCtx, w.PublicKey, "active"); rErr == nil {
						wc.recurringActiveFetched = true
						for _, o := range rAct {
							k := firstNonEmptyStr(o.OrderKey, o.Order)
							if k != "" {
								wc.recurringActiveOrders[k] = o
							}
						}
					}
					if rHist, rErr := s.fetchJupiterRecurringV1Orders(rCtx, w.PublicKey, "history"); rErr == nil {
						wc.recurringHistoryFetched = true
						for _, o := range rHist {
							k := firstNonEmptyStr(o.OrderKey, o.Order)
							if k != "" {
								wc.recurringHistoryOrders[k] = o
							}
						}
					}
				}
			}
		}
		activeMap := wc.activeOrders
		histMap := wc.historyOrders
		activeFetched := wc.activeFetched
		historyFetched := wc.historyFetched
		if tr.Engine == trade.TriggerEngineOnchainJupRecurring {
			activeMap = wc.recurringActiveOrders
			histMap = wc.recurringHistoryOrders
			activeFetched = wc.recurringActiveFetched
			historyFetched = wc.recurringHistoryFetched
		}
		if ord, found := histMap[orderKey]; found {
			st := strings.ToLower(strings.TrimSpace(ord.Status))
			sig := firstNonEmptyStr(ord.CloseTx, ord.TxSignature)
			switch {
			case strings.Contains(st, "complet") || strings.Contains(st, "execut") || strings.Contains(st, "fill"):
				return trade.TriggerStatusFilled, sig, "", nil
			case strings.Contains(st, "cancel"):
				return trade.TriggerStatusCancelled, sig, "cancelled on-chain", nil
			case strings.Contains(st, "expir"):
				return trade.TriggerStatusExpired, sig, "expired on-chain", nil
			}
		}
		if activeFetched {
			if _, stillActive := activeMap[orderKey]; !stillActive && tr.ExpiresAt > 0 && time.Now().UTC().Unix() >= tr.ExpiresAt {
				return trade.TriggerStatusExpired, "", "expired on-chain", nil
			}
		}
		if !activeFetched && !historyFetched {
			return "", "", "", errors.New("jupiter on-chain order status unavailable")
		}
		return "", "", "", nil
	})
}

func firstNonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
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
			if strings.EqualFold(strings.TrimSpace(req.Kind), trade.TriggerKindWhaleCopy) {
				writeError(w, 400, "whale_copy triggers require an active on-chain whale tx watcher (not yet enabled)")
				return
			}
			cs, err := h.store.custodyBackend()
			if err != nil || cs == nil {
				writeError(w, 503, "custody signer unavailable")
				return
			}
			wallet, err := cs.GetWallet(ctx, strings.TrimSpace(req.WalletID))
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			if wallet.Custody == custody.CustodyWatch || wallet.Role == custody.RoleWatch {
				writeError(w, 403, "watch-only wallet cannot arm triggers")
				return
			}
			if wallet.Policy.Frozen {
				writeError(w, 403, "wallet is frozen")
				return
			}
			inMint, _, err := custody.ValidateSolanaPublicAddress(req.InputMint)
			if err != nil {
				writeError(w, 400, "invalid inputMint Solana address")
				return
			}
			outMint, _, err := custody.ValidateSolanaPublicAddress(req.OutputMint)
			if err != nil {
				writeError(w, 400, "invalid outputMint Solana address")
				return
			}
			req.WalletID = wallet.ID
			req.WalletHandle = wallet.Handle
			req.Cluster = wallet.RPC.Cluster
			req.InputMint = inMint
			req.OutputMint = outMint

			// Enrich symbols, decimals, and live reference price from Universal Token Engine.
			metaMap := map[string]soltokens.TokenMeta{}
			priceMap := map[string]soltokens.TokenPrice{}
			if eng, tErr := h.store.solTokens(); tErr == nil && eng != nil {
				metaMap = eng.LookupMints(ctx, []string{inMint, outMint}, h.store.walletAccountReader(cs, wallet.ID))
				priceMap = eng.FetchPrices(ctx, []string{inMint, outMint})
			}
			inSym, inDec, _, inKnownDec := resolveTokenMeta(inMint, wallet, req.InputDecimals, metaMap)
			outSym, outDec, _, outKnownDec := resolveTokenMeta(outMint, wallet, req.OutputDecimals, metaMap)
			if !(h.store.providerFixture && h.store.marketDataTransport == nil) {
				if !inKnownDec {
					writeError(w, 400, fmt.Sprintf("unable to resolve decimals for inputMint %s; provide inputDecimals or verify token metadata", inMint))
					return
				}
				if !outKnownDec {
					writeError(w, 400, fmt.Sprintf("unable to resolve decimals for outputMint %s; provide outputDecimals or verify token metadata", outMint))
					return
				}
			}
			req.InputSymbol = firstNonEmptyStr(req.InputSymbol, inSym)
			req.InputDecimals = inDec
			req.OutputSymbol = firstNonEmptyStr(req.OutputSymbol, outSym)
			req.OutputDecimals = outDec
			if strings.TrimSpace(req.TrackMint) == "" {
				req.TrackMint, req.TrackSymbol = resolveDefaultSolanaTrackMint(inMint, outMint, inSym, outSym)
			} else if strings.TrimSpace(req.TrackSymbol) == "" {
				if req.TrackMint == inMint {
					req.TrackSymbol = inSym
				} else if req.TrackMint == outMint {
					req.TrackSymbol = outSym
				}
			}
			if req.PeakPriceUSD <= 0 && strings.EqualFold(strings.TrimSpace(req.Kind), trade.TriggerKindTrailingStop) {
				if p := priceMap[req.TrackMint].USDPrice; p > 0 {
					req.PeakPriceUSD = p
				}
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
			if strings.EqualFold(strings.TrimSpace(req.Engine), trade.TriggerEngineOnchainJupV1) {
				inPx := priceMap[inMint].USDPrice
				res, ok := h.executeBoundTriggerOrder(w, r, token, "trade/solana/triggers/create-v1", wallet.ID, req, func(pCtx context.Context) (string, bool, func(context.Context) (any, error), error) {
					plan, pErr := h.store.prepareJupiterTriggerV1Order(
						pCtx, wallet, inMint, outMint, inDec, outDec, req.AmountHuman, req.TargetPriceUSD, inPx, req.ExpiresAt,
					)
					if pErr != nil {
						return "", false, nil, pErr
					}
					return plan.txDigest, plan.autoAllowed, func(execCtx context.Context) (any, error) {
						return h.store.executePreparedJupiterOrder(execCtx, plan)
					}, nil
				})
				if !ok {
					return
				}
				if orderPub, okStr := res.(string); okStr {
					req.OnchainOrderPubkey = orderPub
				}
			} else if strings.EqualFold(strings.TrimSpace(req.Engine), trade.TriggerEngineOnchainJupRecurring) {
				inPx := priceMap[inMint].USDPrice
				res, ok := h.executeBoundTriggerOrder(w, r, token, "trade/solana/triggers/create-recurring", wallet.ID, req, func(pCtx context.Context) (string, bool, func(context.Context) (any, error), error) {
					plan, pErr := h.store.prepareJupiterRecurringV1Order(
						pCtx, wallet, inMint, outMint, inDec, req.AmountHuman, req.TotalSlices, req.IntervalSeconds, req.MinPriceUSD, req.MaxPriceUSD, inPx,
					)
					if pErr != nil {
						return "", false, nil, pErr
					}
					return plan.txDigest, plan.autoAllowed, func(execCtx context.Context) (any, error) {
						return h.store.executePreparedJupiterOrder(execCtx, plan)
					}, nil
				})
				if !ok {
					return
				}
				if orderPub, okStr := res.(string); okStr {
					req.OnchainOrderPubkey = orderPub
				}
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
		updated, err := h.store.reconcileOnchainJupiterTriggers(ctx, svc)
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
					var (
						plan preparedJupiterOrderPlan
						pErr error
					)
					if cand.Engine == trade.TriggerEngineOnchainJupRecurring {
						plan, pErr = h.store.prepareCancelJupiterRecurringV1Order(pCtx, cand)
					} else {
						plan, pErr = h.store.prepareCancelJupiterTriggerV1Order(pCtx, cand)
					}
					if pErr != nil {
						return "", false, nil, pErr
					}
					return plan.txDigest, plan.autoAllowed, func(execCtx context.Context) (any, error) {
						return h.store.executePreparedJupiterOrder(execCtx, plan)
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
