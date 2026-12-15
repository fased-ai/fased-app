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
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
)

func (s *Store) prepareJupiterRecurringV1Order(
	ctx context.Context,
	w custody.WalletPublic,
	inMint, outMint string,
	inDec uint8,
	amountHuman string,
	totalSlices int,
	intervalSeconds int64,
	minPriceUSD float64,
	maxPriceUSD float64,
	inPriceUSD float64,
) (preparedJupiterOrderPlan, error) {
	if s.providerFixture && s.marketDataTransport == nil {
		return preparedJupiterOrderPlan{orderPub: "JupRecV1FixtureOrder11111111111111111111111"}, nil
	}
	if s.isGlobalKillActive(ctx) {
		return preparedJupiterOrderPlan{}, errGlobalKillSwitchActive
	}
	cs, csErr := s.custodyBackend()
	if csErr != nil || cs == nil {
		return preparedJupiterOrderPlan{}, errors.New("custody signer unavailable for Jupiter Recurring order")
	}
	if err := s.checkMainnetCustodyAllowed(ctx, cs, w.ID); err != nil {
		return preparedJupiterOrderPlan{}, err
	}
	inRaw, err := custody.ParseHumanAmountToRaw(amountHuman, inDec)
	if err != nil || inRaw == 0 {
		return preparedJupiterOrderPlan{}, errors.New("invalid input amount for on-chain Jupiter Recurring DCA")
	}
	if totalSlices < 2 || totalSlices > 100 {
		return preparedJupiterOrderPlan{}, errors.New("numberOfOrders must be between 2 and 100")
	}
	if intervalSeconds < 60 {
		return preparedJupiterOrderPlan{}, errors.New("interval must be >= 60 seconds")
	}
	if inPriceUSD <= 0 && isSolanaStableMint(inMint) {
		inPriceUSD = 1.0
	}
	if inPriceUSD <= 0 {
		if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
			if pMap := eng.FetchPrices(ctx, []string{inMint}); pMap[inMint].USDPrice > 0 {
				inPriceUSD = pMap[inMint].USDPrice
			} else if mMap := eng.LookupMints(ctx, []string{inMint}, s.walletAccountReader(cs, w.ID)); mMap[inMint].PriceUSD > 0 {
				inPriceUSD = mMap[inMint].PriceUSD
			}
		}
	}
	if inPriceUSD <= 0 {
		return preparedJupiterOrderPlan{}, errors.New("unable to price input mint for on-chain Jupiter Recurring order")
	}
	estUSD := (float64(inRaw) / math.Pow10(int(inDec))) * inPriceUSD
	if estUSD <= 0 {
		return preparedJupiterOrderPlan{}, errors.New("unable to determine USD valuation for Jupiter Recurring order")
	}
	var minPrice any
	if minPriceUSD > 0 {
		minPrice = minPriceUSD
	}
	var maxPrice any
	if maxPriceUSD > 0 {
		maxPrice = maxPriceUSD
	}
	bodyBytes, _ := json.Marshal(map[string]any{
		"user":       w.PublicKey,
		"inputMint":  inMint,
		"outputMint": outMint,
		"params": map[string]any{
			"time": map[string]any{
				"inAmount":       inRaw,
				"numberOfOrders": totalSlices,
				"interval":       intervalSeconds,
				"minPrice":       minPrice,
				"maxPrice":       maxPrice,
				"startAt":        nil,
			},
		},
	})
	createURL := s.jupiterOrderEndpoint(jupiterRecurringV1CreateURL, jupiterRecurringV1LiteCreateURL)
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
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter recurring v1 unreachable: %w", err)
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxJupiterRespBytes+1))
	_ = resp.Body.Close()
	if rErr != nil || resp.StatusCode != http.StatusOK || len(raw) > maxJupiterRespBytes {
		if detail := extractJupiterErrMsg(raw); detail != "" {
			return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter recurring v1 createOrder failed (HTTP %d): %s", resp.StatusCode, detail)
		}
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter recurring v1 createOrder failed (HTTP %d)", resp.StatusCode)
	}
	var parsed struct {
		Order       string `json:"order"`
		Transaction string `json:"transaction"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || strings.TrimSpace(parsed.Transaction) == "" {
		return preparedJupiterOrderPlan{}, errors.New("malformed jupiter recurring v1 response")
	}
	rev, pErr := cs.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:            w.ID,
		Operation:           "jupiter.recurringV1",
		Mint:                inMint,
		OutputMint:          outMint,
		Decimals:            inDec,
		AmountRaw:           inRaw,
		AmountHuman:         amountHuman,
		EstimatedUSD:        estUSD,
		RawUnsignedTxBase64: strings.TrimSpace(parsed.Transaction),
	})
	if pErr != nil {
		return preparedJupiterOrderPlan{}, fmt.Errorf("prepare jupiter recurring v1 tx: %w", pErr)
	}
	if !rev.SimulationOK {
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter recurring v1 simulation failed: %s", firstNonEmptyStr(rev.SimulationError, "rejected"))
	}
	actor := "owner:jupiter-recurring-v1-create"
	return preparedJupiterOrderPlan{
		orderPub:    firstNonEmptyStr(strings.TrimSpace(parsed.Order), rev.ID),
		walletID:    w.ID,
		revID:       rev.ID,
		txDigest:    rev.TxDigest,
		actor:       actor,
		autoAllowed: custody.AllowInteractiveAutoExecution(w, rev, actor),
	}, nil
}

func (s *Store) createJupiterRecurringV1Order(
	ctx context.Context,
	w custody.WalletPublic,
	inMint, outMint string,
	inDec uint8,
	amountHuman string,
	totalSlices int,
	intervalSeconds int64,
	minPriceUSD float64,
	maxPriceUSD float64,
	inPriceUSD float64,
) (string, error) {
	plan, err := s.prepareJupiterRecurringV1Order(ctx, w, inMint, outMint, inDec, amountHuman, totalSlices, intervalSeconds, minPriceUSD, maxPriceUSD, inPriceUSD)
	if err != nil {
		return "", err
	}
	return s.executePreparedJupiterOrder(ctx, plan)
}

func (s *Store) prepareCancelJupiterRecurringV1Order(ctx context.Context, tr trade.SolanaTrigger) (preparedJupiterOrderPlan, error) {
	if s.providerFixture && s.marketDataTransport == nil {
		return preparedJupiterOrderPlan{}, nil
	}
	if strings.TrimSpace(tr.OnchainOrderPubkey) == "" {
		return preparedJupiterOrderPlan{}, nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return preparedJupiterOrderPlan{}, errors.New("custody signer unavailable for Jupiter Recurring cancel")
	}
	w, err := cs.GetWallet(ctx, tr.WalletID)
	if err != nil {
		return preparedJupiterOrderPlan{}, err
	}
	if err := s.checkMainnetCustodyAllowed(ctx, cs, w.ID); err != nil {
		return preparedJupiterOrderPlan{}, err
	}
	bodyBytes, _ := json.Marshal(map[string]any{
		"user":          w.PublicKey,
		"order":         strings.TrimSpace(tr.OnchainOrderPubkey),
		"recurringType": "time",
	})
	cancelURL := s.jupiterOrderEndpoint(jupiterRecurringV1CancelURL, jupiterRecurringV1LiteCancelURL)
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
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter recurring v1 cancel unreachable: %w", err)
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxJupiterRespBytes+1))
	_ = resp.Body.Close()
	if rErr != nil || resp.StatusCode != http.StatusOK || len(raw) > maxJupiterRespBytes {
		if detail := extractJupiterErrMsg(raw); detail != "" {
			return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter recurring v1 cancelOrder failed (HTTP %d): %s", resp.StatusCode, detail)
		}
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter recurring v1 cancelOrder failed (HTTP %d)", resp.StatusCode)
	}
	var parsed struct {
		Transaction string `json:"transaction"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || strings.TrimSpace(parsed.Transaction) == "" {
		return preparedJupiterOrderPlan{}, errors.New("malformed jupiter recurring v1 cancel response")
	}
	rev, pErr := cs.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:            w.ID,
		Operation:           "jupiter.recurringV1",
		Mint:                tr.InputMint,
		OutputMint:          tr.OutputMint,
		AmountHuman:         "0",
		RawUnsignedTxBase64: strings.TrimSpace(parsed.Transaction),
	})
	if pErr != nil {
		return preparedJupiterOrderPlan{}, fmt.Errorf("prepare jupiter recurring v1 cancel tx: %w", pErr)
	}
	if !rev.SimulationOK {
		return preparedJupiterOrderPlan{}, fmt.Errorf("jupiter recurring v1 cancel simulation failed: %s", firstNonEmptyStr(rev.SimulationError, "rejected"))
	}
	actor := "owner:jupiter-recurring-v1-cancel"
	return preparedJupiterOrderPlan{
		orderPub:    strings.TrimSpace(tr.OnchainOrderPubkey),
		walletID:    w.ID,
		revID:       rev.ID,
		txDigest:    rev.TxDigest,
		actor:       actor,
		autoAllowed: custody.AllowInteractiveAutoExecution(w, rev, actor),
	}, nil
}

func (s *Store) cancelJupiterRecurringV1Order(ctx context.Context, tr trade.SolanaTrigger) error {
	plan, err := s.prepareCancelJupiterRecurringV1Order(ctx, tr)
	if err != nil {
		return err
	}
	_, err = s.executePreparedJupiterOrder(ctx, plan)
	return err
}

func (s *Store) fetchJupiterRecurringV1Orders(ctx context.Context, makerPubkey, orderStatus string) ([]jupTriggerOrderSnapshot, error) {
	ordersURL := s.jupiterOrderEndpoint(jupiterRecurringV1OrdersURL, jupiterRecurringV1LiteOrdersURL)
	reqURL := fmt.Sprintf("%s?user=%s&orderStatus=%s&recurringType=time", ordersURL, makerPubkey, orderStatus)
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
		return nil, fmt.Errorf("jupiter recurring v1 status HTTP %d", resp.StatusCode)
	}
	var out struct {
		Time   []jupTriggerOrderSnapshot `json:"time"`
		Orders []jupTriggerOrderSnapshot `json:"orders"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if len(out.Time) > 0 {
		return out.Time, nil
	}
	return out.Orders, nil
}
