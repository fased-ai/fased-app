package tradeexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
)

type JupiterSnapshot struct {
	UserPubkey  string `json:"userPubkey"`
	UserClosed  bool   `json:"userClosed"`
	OrderKey    string `json:"orderKey"`
	Order       string `json:"order"`
	Status      string `json:"status"`
	CloseTx     string `json:"closeTx"`
	TxSignature string `json:"txSignature"`
}

type JupiterOrders struct {
	Client *http.Client
	APIKey string
}
type JupiterReview func(context.Context, custody.PrepareReviewRequest) (custody.WalletReview, error)
type JupiterPlan struct {
	Order, WalletID, ReviewID, Digest, Actor string
	AutoAllowed                              bool
	cancel                                   bool
}

func (j JupiterOrders) request(ctx context.Context, product, op string, body any, query url.Values, out any) error {
	base := "https://lite-api.jup.ag/"
	if strings.TrimSpace(j.APIKey) != "" {
		base = "https://api.jup.ag/"
	}
	endpoint := base + product + "/v1/" + op
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		method = http.MethodPost
		reader = bytes.NewReader(b)
	} else {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if j.APIKey != "" {
		req.Header.Set("x-api-key", j.APIKey)
	}
	resp, err := j.Client.Do(req)
	if err != nil {
		return fmt.Errorf("jupiter %s v1 unreachable: %w", product, err)
	}
	defer resp.Body.Close()
	const limit = 512 * 1024
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit || resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jupiter %s v1 %s failed (HTTP %d)", product, op, resp.StatusCode)
	}
	if err = json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("malformed jupiter %s v1 response: %w", product, err)
	}
	return nil
}

func (j JupiterOrders) Orders(ctx context.Context, maker, status string, recurring bool) ([]JupiterSnapshot, error) {
	q := url.Values{"user": {maker}, "orderStatus": {status}}
	product, op := "trigger", "getTriggerOrders"
	if recurring {
		product, op = "recurring", "getRecurringOrders"
		q.Set("recurringType", "time")
		q.Set("includeFailedTx", "false")
	}
	// Never publish a partial wallet history as a complete snapshot.
	const maxPages = 32
	rows := []JupiterSnapshot{}
	total := 0
	for n := 1; ; n++ {
		var out struct {
			User         string
			Page         int
			TotalPages   *int
			HasMoreData  *bool
			Orders, Time []JupiterSnapshot
		}
		if n > 1 {
			q.Set("page", strconv.Itoa(n))
		}
		if err := j.request(ctx, product, op, nil, q, &out); err != nil {
			return nil, err
		}
		if out.User != "" && out.User != maker || out.Page != 0 && out.Page != n {
			return nil, trade.ErrExecutionUncertain
		}
		// V1 documents both numbered pages and a continuation-only response.
		// Never accept a missing or contradictory end marker after page one.
		more := out.HasMoreData != nil && *out.HasMoreData
		if out.TotalPages != nil {
			count := *out.TotalPages
			if count < 0 || count > maxPages || count > 1 && out.Page != n ||
				n > 1 && count != total || out.HasMoreData != nil && more != (n < count) {
				return nil, trade.ErrExecutionUncertain
			}
			total, more = count, n < count
		} else if n > 1 && (total != 0 || out.HasMoreData == nil) {
			return nil, trade.ErrExecutionUncertain
		}
		if more && n >= maxPages {
			return nil, trade.ErrExecutionUncertain
		}
		batch := out.Orders
		if recurring && out.Time != nil {
			batch = out.Time
		}
		if batch == nil {
			return nil, errors.New("missing Jupiter orders")
		}
		for _, o := range batch {
			if o.UserPubkey != "" && o.UserPubkey != maker {
				return nil, trade.ErrExecutionUncertain
			}
		}
		rows = append(rows, batch...)
		if !more {
			return rows, nil
		}
	}
}

func (j JupiterOrders) prepare(ctx context.Context, review JupiterReview, w custody.WalletPublic, product, order string, body any, req custody.PrepareReviewRequest) (JupiterPlan, error) {
	var zero JupiterPlan
	action := "create"
	if order != "" {
		action = "cancel"
	}
	var result struct {
		Order       string `json:"order"`
		Transaction string `json:"transaction"`
	}
	if err := j.request(ctx, product, action+"Order", body, nil, &result); err != nil {
		return zero, err
	}
	if action == "create" {
		order = strings.TrimSpace(result.Order)
	}
	req.RawUnsignedTxBase64 = strings.TrimSpace(result.Transaction)
	if req.RawUnsignedTxBase64 == "" || order == "" {
		return zero, fmt.Errorf("malformed jupiter %s v1 response", product)
	}
	req.WalletID = w.ID
	req.Operation = "jupiter." + product + "V1"
	rev, err := review(ctx, req)
	if err != nil {
		return zero, fmt.Errorf("prepare jupiter %s v1 tx: %w", product, err)
	}
	if rev.WalletID != w.ID || !rev.SimulationOK || rev.ID == "" || rev.TxDigest == "" {
		return zero, fmt.Errorf("jupiter %s v1 simulation failed: %s", product, rev.SimulationError)
	}
	actor := "owner:jupiter-" + product + "-v1-" + action
	return JupiterPlan{cancel: action == "cancel", Order: order, WalletID: w.ID, ReviewID: rev.ID, Digest: rev.TxDigest, Actor: actor, AutoAllowed: custody.AllowInteractiveAutoExecution(w, rev, actor)}, nil
}

func (j JupiterOrders) Trigger(ctx context.Context, review JupiterReview, w custody.WalletPublic, inMint, outMint string, inDec, outDec uint8, amountHuman string, inRaw, takingRaw uint64, estUSD float64, expiresAt int64) (JupiterPlan, error) {
	params := map[string]any{
		"makingAmount": strconv.FormatUint(inRaw, 10),
		"takingAmount": strconv.FormatUint(takingRaw, 10),
	}
	if expiresAt > 0 {
		params["expiredAt"] = strconv.FormatInt(expiresAt, 10)
	}
	body := map[string]any{
		"inputMint":  inMint,
		"outputMint": outMint,
		"maker":      w.PublicKey,
		"payer":      w.PublicKey,
		"params":     params,
	}

	return j.prepare(ctx, review, w, "trigger", "", body, custody.PrepareReviewRequest{
		Mint:           inMint,
		OutputMint:     outMint,
		Decimals:       inDec,
		OutputDecimals: outDec,
		AmountRaw:      inRaw,
		MinOutputRaw:   takingRaw,
		AmountHuman:    amountHuman,
		EstimatedUSD:   estUSD,
	})
}
func (j JupiterOrders) Recurring(ctx context.Context, review JupiterReview, w custody.WalletPublic, inMint, outMint string, inDec uint8, amountHuman string, inRaw uint64, totalSlices int, intervalSeconds int64, minPriceUSD, maxPriceUSD, estUSD float64) (JupiterPlan, error) {
	var minPrice any
	if minPriceUSD > 0 {
		minPrice = minPriceUSD
	}
	var maxPrice any
	if maxPriceUSD > 0 {
		maxPrice = maxPriceUSD
	}
	body := map[string]any{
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
	}

	return j.prepare(ctx, review, w, "recurring", "", body, custody.PrepareReviewRequest{Mint: inMint, OutputMint: outMint, Decimals: inDec, AmountRaw: inRaw, AmountHuman: amountHuman, EstimatedUSD: estUSD})
}

func (j JupiterOrders) Cancel(ctx context.Context, review JupiterReview, w custody.WalletPublic, tr trade.SolanaTrigger, recurring bool) (JupiterPlan, error) {
	terms, err := PrepareTriggerCancel(tr, w)
	if err != nil {
		return JupiterPlan{}, err
	}
	var body any = terms
	product := "trigger"
	if recurring {
		product = "recurring"
		body = map[string]any{"user": terms.Maker, "order": terms.Order, "recurringType": "time"}
	}
	return j.prepare(ctx, review, w, product, terms.Order, body, custody.PrepareReviewRequest{Mint: tr.InputMint, OutputMint: tr.OutputMint, AmountHuman: "0"})
}

func (s SolanaExecution) ExecutePrepared(ctx context.Context, plan JupiterPlan) (custody.LedgerEntry, error) {
	if !plan.cancel {
		if err := s.GuardLiveOrder(ctx); err != nil {
			return custody.LedgerEntry{}, err
		}
	}
	if plan.ReviewID == "" && s.Fixture() {
		return custody.LedgerEntry{State: custody.LedgerConfirmed, TxSignature: "fixture:" + plan.Order}, nil
	}
	if plan.ReviewID == "" || plan.WalletID == "" {
		return custody.LedgerEntry{}, custody.ErrPolicyDenied
	}
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return custody.LedgerEntry{}, errors.New("custody signer unavailable for Jupiter order execution")
	}
	if err := s.CheckNetwork(ctx, cs, plan.WalletID); err != nil {
		return custody.LedgerEntry{}, err
	}
	return ExecuteNative(ctx, cs.ExecuteNativeReview, plan.WalletID, plan.ReviewID, plan.Actor)
}

// Bind the review and execution to the same stored trigger. The HTTP host
// can defer preparation until it has checked its single-use review cache.
type TriggerCancellation struct {
	WalletID, Order string
	Prepare         PrepareSigner
}

func (s SolanaExecution) TriggerCancellation(ctx context.Context, ts *trade.Service, id string) (TriggerCancellation, error) {
	tr, err := ts.GetSolanaTrigger(ctx, id)
	if err != nil {
		return TriggerCancellation{}, err
	}
	return TriggerCancellation{WalletID: tr.WalletID, Order: tr.OnchainOrderPubkey, Prepare: func() (string, func(context.Context) (any, error), any, error) {
		if tr.Engine == trade.TriggerEngineLocal || tr.Status != trade.TriggerStatusActive {
			result, e := ts.CancelSolanaTrigger(ctx, tr.ID)
			return "", nil, result, e
		}
		if tr.PendingAction != "" {
			return "", nil, nil, trade.ErrExecutionUncertain
		}
		plan, err := s.PrepareCancel(ctx, tr)
		if err != nil {
			return "", nil, nil, err
		}
		return s.escrow(ctx, ts, trade.CreateSolanaTriggerRequest{WalletID: tr.WalletID, OnchainOrderPubkey: tr.OnchainOrderPubkey}, tr.ID, plan)
	}}, nil
}

func (s SolanaExecution) CreateEscrow(ctx context.Context, ts *trade.Service, w custody.WalletPublic, req trade.CreateSolanaTriggerRequest, px float64) PrepareSigner {
	return func() (string, func(context.Context) (any, error), any, error) {
		plan, err := s.PrepareTriggerOrder(ctx, w, req, px)
		if err != nil {
			return "", nil, nil, err
		}
		return s.escrow(ctx, ts, req, "", plan)
	}
}

func (s SolanaExecution) escrow(ctx context.Context, ts *trade.Service, req trade.CreateSolanaTriggerRequest, id string, plan JupiterPlan) (string, func(context.Context) (any, error), any, error) {
	if plan.Order == "" || plan.WalletID != req.WalletID || id != "" && plan.Order != req.OnchainOrderPubkey {
		return "", nil, nil, custody.ErrPolicyDenied
	}
	req.OnchainOrderPubkey = plan.Order
	exec := func(run context.Context) (any, error) {
		return ts.ExecuteEscrow(run, req, id, func(send context.Context) (string, bool, error) {
			entry, e := s.ExecutePrepared(send, plan)
			return entry.TxSignature, entry.State == custody.LedgerConfirmed, e
		})
	}
	if plan.AutoAllowed || s.Fixture() {
		result, e := exec(ctx)
		return "", nil, result, e
	}
	return plan.Digest, exec, nil, nil
}

func (s SolanaExecution) PrepareTriggerOrder(ctx context.Context, w custody.WalletPublic, req trade.CreateSolanaTriggerRequest, inPx float64) (JupiterPlan, error) {
	switch strings.ToLower(strings.TrimSpace(req.Engine)) {
	case trade.TriggerEngineOnchainJupV1:
		return s.PrepareTrigger(ctx, w, req.InputMint, req.OutputMint, req.InputDecimals, req.OutputDecimals, req.AmountHuman, req.TargetPriceUSD, inPx, req.ExpiresAt)
	case trade.TriggerEngineOnchainJupRecurring:
		return s.prepareRecurring(ctx, w, req.InputMint, req.OutputMint, req.InputDecimals, req.AmountHuman, req.TotalSlices, req.IntervalSeconds, req.MinPriceUSD, req.MaxPriceUSD, inPx)
	default:
		return JupiterPlan{}, errors.New("expected an on-chain Jupiter engine")
	}
}

func (s SolanaExecution) PrepareTrigger(
	ctx context.Context,
	w custody.WalletPublic,
	inMint, outMint string,
	inDec, outDec uint8,
	amountHuman string,
	targetPriceUSD float64,
	inPriceUSD float64,
	expiresAt int64,
) (JupiterPlan, error) {
	if s.Fixture() {
		return JupiterPlan{Order: PrepareID("JupTrigFixture"), WalletID: w.ID}, nil
	}
	if err := s.GuardLiveOrder(ctx); err != nil {
		return JupiterPlan{}, err
	}
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return JupiterPlan{}, errors.New("custody signer unavailable for Jupiter Trigger V1 order")
	}
	if err := s.CheckNetwork(ctx, cs, w.ID); err != nil {
		return JupiterPlan{}, err
	}
	resolveMintUSD := func(mint string, hint float64) float64 {
		if hint > 0 {
			return hint
		}
		if stableMint(mint) {
			return 1
		}
		return s.Price(ctx, cs, w, mint)
	}
	inRaw, takingRaw, estUSD, err := TriggerAmounts(inMint, outMint, inDec, outDec, amountHuman, targetPriceUSD, inPriceUSD, resolveMintUSD)
	if err != nil {
		return JupiterPlan{}, err
	}
	return s.Orders().Trigger(ctx, cs.PrepareReview, w, inMint, outMint, inDec, outDec, amountHuman, inRaw, takingRaw, estUSD, expiresAt)
}

func (s SolanaExecution) prepareRecurring(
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
) (JupiterPlan, error) {
	if s.Fixture() {
		return JupiterPlan{Order: PrepareID("JupRecFixture"), WalletID: w.ID}, nil
	}
	if err := s.GuardLiveOrder(ctx); err != nil {
		return JupiterPlan{}, err
	}
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return JupiterPlan{}, errors.New("custody signer unavailable for Jupiter Recurring order")
	}
	if err := s.CheckNetwork(ctx, cs, w.ID); err != nil {
		return JupiterPlan{}, err
	}
	inRaw, err := custody.ParseHumanAmountToRaw(amountHuman, inDec)
	if err != nil || inRaw == 0 {
		return JupiterPlan{}, errors.New("invalid input amount for on-chain Jupiter Recurring DCA")
	}
	if totalSlices < 2 || totalSlices > 100 {
		return JupiterPlan{}, errors.New("numberOfOrders must be between 2 and 100")
	}
	if intervalSeconds < 60 {
		return JupiterPlan{}, errors.New("interval must be >= 60 seconds")
	}
	if inPriceUSD <= 0 && stableMint(inMint) {
		inPriceUSD = 1.0
	}
	if inPriceUSD <= 0 {
		inPriceUSD = s.Price(ctx, cs, w, inMint)
	}
	if inPriceUSD <= 0 {
		return JupiterPlan{}, errors.New("unable to price input mint for on-chain Jupiter Recurring order")
	}
	estUSD := (float64(inRaw) / math.Pow10(int(inDec))) * inPriceUSD
	if estUSD <= 0 {
		return JupiterPlan{}, errors.New("unable to determine USD valuation for Jupiter Recurring order")
	}
	return s.Orders().Recurring(ctx, cs.PrepareReview, w, inMint, outMint, inDec, amountHuman, inRaw, totalSlices, intervalSeconds, minPriceUSD, maxPriceUSD, estUSD)
}

func (s SolanaExecution) PrepareCancel(ctx context.Context, tr trade.SolanaTrigger) (JupiterPlan, error) {
	if s.Fixture() {
		return JupiterPlan{cancel: true, Order: tr.OnchainOrderPubkey, WalletID: tr.WalletID}, nil
	}
	if strings.TrimSpace(tr.OnchainOrderPubkey) == "" {
		return JupiterPlan{}, errors.New("Jupiter cancellation requires an on-chain order")
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return JupiterPlan{}, errors.New("custody signer unavailable for Jupiter Trigger V1 cancel")
	}
	w, err := cs.GetWallet(ctx, tr.WalletID)
	if err != nil {
		return JupiterPlan{}, err
	}
	if err := s.CheckNetwork(ctx, cs, w.ID); err != nil {
		return JupiterPlan{}, err
	}
	return s.Orders().Cancel(ctx, cs.PrepareReview, w, tr, tr.Engine == trade.TriggerEngineOnchainJupRecurring)
}

func (s SolanaExecution) Evaluate(ctx context.Context, ts *trade.Service, priceLookup func(context.Context, []string) map[string]trade.SolanaPricePoint) (trade.SolanaTriggerEvalSummary, error) {
	var confirmed []custody.LedgerEntry
	swapExec := func(eCtx context.Context, trig trade.SolanaTrigger, _ string, inMint, outMint, amtHuman string) (string, error) {
		cs, err := s.CustodyBackend()
		if err != nil || cs == nil {
			return "", errors.New("custody signer unavailable")
		}
		res, err := s.QuoteSwap(eCtx, trig.WalletID, JupiterSwapQuoteRequest{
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
			impactPct, pErr := strconv.ParseFloat(strings.TrimSpace(res.PriceImpactPct), 64)
			if pErr != nil || math.IsNaN(impactPct) || math.IsInf(impactPct, 0) {
				return "", errors.New("price impact unavailable")
			}
			if math.Abs(impactPct)*100 > float64(trig.MaxPriceImpactBps) {
				return "", fmt.Errorf("price impact %.2f%% exceeds maxPriceImpactBps %d", math.Abs(impactPct), trig.MaxPriceImpactBps)
			}
		}
		if res.Review == nil || res.Review.ID == "" || res.Review.WalletID != trig.WalletID || res.InputMint != inMint || res.OutputMint != outMint {
			return "", errors.New("signer review unavailable")
		}
		if !res.Review.SimulationOK {
			return "", errors.New(nonEmpty(res.Review.SimulationError, "swap simulation failed"))
		}
		if err := s.GuardLiveOrder(eCtx); err != nil {
			return "", err
		}
		entry, err := ExecuteNative(eCtx, cs.ExecuteNativeReview, trig.WalletID, res.Review.ID, "sovereign-trigger:"+trig.ID)
		if err != nil {
			return "", err
		}
		if entry.State != custody.LedgerConfirmed {
			return entry.TxSignature, trade.ErrExecutionUncertain
		}
		if trig.Kind == trade.TriggerKindOTOCO || trig.Kind == trade.TriggerKindGrid || trig.Kind == trade.TriggerKindLadder {
			confirmed = append(confirmed, entry)
			return entry.TxSignature, trade.ErrExecutionUncertain
		}
		return entry.TxSignature, nil
	}
	sum, err := ts.EvaluateSolanaTriggers(ctx, priceLookup, swapExec)
	// Evaluate releases the risk lock only after it has durably paused the attempt.
	for _, entry := range confirmed {
		if cs, e := s.CustodyBackend(); e == nil && cs != nil {
			if e = ReconcileWalletEntry(ctx, ts, entry, cs.ListCachedWalletHistory); e != nil && !errors.Is(e, trade.ErrExecutionUncertain) {
				err = errors.Join(err, e)
			}
		}
	}
	return sum, err
}

// Reconcile fetches each active/history pair once per wallet and product.
// Missing rows and partial executions alone are not terminal receipts.
func (s SolanaExecution) Reconcile(ctx context.Context, ts *trade.Service) (int, error) {
	if ts == nil {
		return 0, nil
	}
	if s.Fixture() {
		return ts.ReconcileOnchainSolanaTriggers(ctx, nil)
	}
	type scope struct {
		wallet    string
		recurring bool
	}
	type page struct {
		orders map[string]JupiterSnapshot
		err    error
	}
	pairs := map[scope][2]page{}
	return ts.ReconcileOnchainSolanaTriggers(ctx, func(rctx context.Context, tr trade.SolanaTrigger) (string, string, string, error) {
		id := strings.TrimSpace(tr.OnchainOrderPubkey)
		if id == "" {
			return "", "", "", nil
		}
		k := scope{tr.WalletID, tr.Engine == trade.TriggerEngineOnchainJupRecurring}
		pages, ok := pairs[k]
		if !ok {
			cs, err := s.CustodyBackend()
			if err != nil || cs == nil {
				return "", "", "", errors.New("custody signer unavailable")
			}
			w, err := cs.GetWallet(rctx, k.wallet)
			if err != nil || strings.TrimSpace(w.PublicKey) == "" {
				return "", "", "", errors.New("Jupiter wallet unavailable")
			}
			client := s.Orders()
			for i, status := range []string{"active", "history"} {
				list, err := client.Orders(rctx, w.PublicKey, status, k.recurring)
				pages[i] = page{orders: map[string]JupiterSnapshot{}, err: err}
				if err != nil {
					continue
				}
				for _, o := range list {
					key := nonEmpty(o.OrderKey, strings.TrimSpace(o.Order))
					if key == "" {
						continue
					}
					if old, found := pages[i].orders[key]; found && old != o {
						return "", "", "", trade.ErrExecutionUncertain
					}
					pages[i].orders[key] = o
				}
			}
			pairs[k] = pages
		}
		active, history := pages[0], pages[1]
		if active.err != nil || history.err != nil {
			return "", "", "", errors.New("jupiter on-chain order status unavailable")
		}
		if o, found := history.orders[id]; found {
			if _, activeToo := active.orders[id]; activeToo {
				return "", "", "", trade.ErrExecutionUncertain
			}
			if k.recurring && o.UserClosed && o.Status == "" && strings.TrimSpace(o.CloseTx) != "" {
				return trade.TriggerStatusCancelled, strings.TrimSpace(o.CloseTx), "cancelled on-chain", nil
			}
			sig := nonEmpty(o.CloseTx, strings.TrimSpace(o.TxSignature))
			switch strings.ToLower(strings.TrimSpace(o.Status)) {
			case "completed", "executed", "filled":
				return trade.TriggerStatusFilled, sig, "", nil
			case "cancelled", "canceled":
				return trade.TriggerStatusCancelled, sig, "cancelled on-chain", nil
			case "expired":
				return trade.TriggerStatusExpired, sig, "expired on-chain", nil
			}
			return "", "", "", nil
		}
		if _, ok := active.orders[id]; ok {
			return trade.TriggerStatusActive, "", "", nil
		}
		// A passed deadline is not a venue receipt. Keep tracking until confirmed.
		return "", "", "", nil
	})
}
