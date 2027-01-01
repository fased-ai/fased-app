package tradeexec

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func FormatEIP712SigHex(rHex, sHex string, v uint8) string {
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

type PredictionOrder struct {
	fixture           bool
	balance           func(context.Context) (int64, uint64, error)
	Intent            venuecrypto.PolymarketOrderIntent
	Domain            venuecrypto.EIP712Domain
	Hash              [32]byte
	WalletID, Address string
	Record            predictions.OrderRecord
}

func (o PredictionOrder) Request() custody.EVMSignTypedDataRequest {
	return custody.EVMSignTypedDataRequest{Domain: o.Domain, PrimaryType: "Order", StructHashHex: "0x" + hex.EncodeToString(o.Hash[:])}
}

func (o PredictionOrder) Execute(ctx context.Context, risk *trade.Service, recheck func(context.Context, bool) error,
	sign func(context.Context, string, custody.EVMSignTypedDataRequest, string) (custody.EVMSignedTypedData, error),
	submit func(context.Context, venuecrypto.PolymarketOrderIntent, string, string, *predictions.L2Credentials) (string, error),
	creds *predictions.L2Credentials, orders *predictions.Store) (predictions.OrderRecord, error) {
	var zero predictions.OrderRecord
	if err := recheck(ctx, false); err != nil {
		return zero, err
	}
	sep, err := venuecrypto.EIP712DomainSeparator(o.Domain)
	if err != nil {
		return zero, err
	}
	digest := venuecrypto.EIP712Digest(sep, o.Hash)
	id := "poly_" + hex.EncodeToString(digest[:])
	rec := o.Record
	rec.WalletID = o.WalletID
	rec.SignerAddress = o.Address
	rec.OrderHash = "0x" + hex.EncodeToString(digest[:])
	rec.ID = id
	r := predictionRisk(rec, o.Intent.ChainID)
	prior := func(ctx context.Context) (predictions.OrderRecord, bool, error) {
		saved, ok, err := orders.GetOrder(ctx, id)
		if err != nil {
			return zero, false, err
		}
		if ok {
			evidence, _, valid, e := PredictionEvidence(saved)
			if e != nil || !valid || evidence != r || !strings.EqualFold(saved.SignerAddress, o.Address) || saved.OrderHash != rec.OrderHash || saved.TokenID != rec.TokenID {
				return zero, false, trade.ErrExecutionUncertain
			}
		}
		return saved, ok, nil
	}
	if saved, ok, err := prior(ctx); err != nil || ok {
		if ok {
			err = risk.ReconcilePrediction(ctx, r, saved.VenueOrderID)
		}
		return saved, err
	}
	replayed := errors.New("prediction receipt already recorded")
	err = risk.ExecutePrediction(ctx, r, func(ctx context.Context) (string, error) {
		// A concurrent call may have completed between the first read and reservation.
		if saved, ok, err := prior(ctx); err != nil {
			return "", err
		} else if ok {
			rec = saved
			return "", replayed
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// Trade has atomically checked and reserved this exact exposure. An
		// unsubmitted signature or a changed grant must release that reservation.
		if err := recheck(ctx, true); err != nil {
			return "", err
		}
		if o.Intent.ChainID == 137 && !o.fixture && o.balance == nil {
			return "", errors.New("missing prediction funding check")
		}
		if o.balance != nil {
			hash, e := venuecrypto.PolymarketOrderStructHash(o.Intent)
			maker, taker := rec.NotionalUSD, rec.Shares
			if rec.Side == "sell" {
				maker, taker = taker, maker
			}
			if e != nil || hash != o.Hash || !strings.EqualFold(o.Intent.Signer, o.Address) || o.Intent.TokenID != rec.TokenID ||
				(o.Intent.Side == 1) != (rec.Side == "sell") || o.Intent.MakerAmount != strconv.FormatInt(int64(math.Round(maker*1e6)), 10) || o.Intent.TakerAmount != strconv.FormatInt(int64(math.Round(taker*1e6)), 10) {
				return "", errors.New("prediction hold differs from signed order")
			}
			if err := orders.ReserveVenue(ctx, rec, o.Intent.Maker, o.Domain.VerifyingContract, o.balance); err != nil {
				return "", err
			}
		}
		unsent := func(cause error) (string, error) {
			if o.balance == nil {
				return "", cause
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			return "", errors.Join(cause, orders.ReleaseUnsent(cleanup, rec.ID))
		}
		signed, err := sign(ctx, o.WalletID, o.Request(), "owner")
		if err != nil {
			return unsent(err)
		}
		if err := recheck(ctx, true); err != nil {
			return unsent(err)
		}
		// Persist reviewed terms before the only POST. A lost reply cannot
		// justify another signature or invent a venue receipt.
		var pending predictions.OrderRecord
		if o.balance != nil {
			pending = rec
			pending.Status, pending.VenueOrderID, pending.MatchedShares, pending.SignatureHex = "dispatch_pending", "", "", ""
			pending, err = orders.SaveOrder(ctx, pending)
			if err != nil {
				return unsent(err)
			}
		}
		rec.SignatureHex = FormatEIP712SigHex(signed.R, signed.S, signed.V)
		id, err := submit(ctx, o.Intent, rec.SignatureHex, rec.BuilderCode, creds)
		if err != nil || strings.TrimSpace(id) == "" || (o.balance != nil && !strings.EqualFold(id, rec.OrderHash)) {
			return "", errors.Join(trade.ErrExecutionUncertain, err)
		}
		rec.Status = "submitted_live"
		rec.VenueOrderID = id
		commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		var saved predictions.OrderRecord
		if o.balance != nil {
			saved, err = orders.ConfirmDispatch(commit, pending, id, rec.Status, "", rec.SignatureHex)
		} else {
			saved, err = orders.SaveOrder(commit, rec)
		}
		if err != nil {
			return "", errors.Join(trade.ErrExecutionUncertain, err)
		}
		rec = saved
		return id, nil
	})
	if err != nil && !errors.Is(err, replayed) {
		return zero, err
	}
	return rec, nil
}

func predictionRisk(rec predictions.OrderRecord, chain uint64) trade.PredictionRisk {
	return trade.PredictionRisk{ID: rec.ID, Account: rec.WalletID, Network: strconv.FormatUint(chain, 10), Market: rec.MarketID, Side: rec.Side, Story: rec.StoryID, Cluster: rec.ClusterKey, Task: rec.TaskID, Amount: rec.NotionalUSD + rec.FeeEstimateUSD}
}

// PredictionEvidence intentionally omits the signature and API credentials.
func PredictionEvidence(rec predictions.OrderRecord) (trade.PredictionRisk, string, bool, error) {
	hash, err := hex.DecodeString(strings.TrimPrefix(rec.OrderHash, "0x"))
	_, chain, netErr := predictions.NetworkChainID(rec.Network)
	if err != nil || len(hash) != 32 || rec.ID != "poly_"+hex.EncodeToString(hash) || netErr != nil ||
		rec.ExecutionMode != "live" || rec.WalletID == "" || strings.TrimSpace(rec.Network) == "" || strings.TrimSpace(rec.VenueOrderID) == "" ||
		(rec.Status != "submitted_live" && rec.Status != "filled_live" && rec.Status != "cancelled" && rec.Status != "partially_filled_cancelled" && rec.Status != "cancel_pending") {
		return trade.PredictionRisk{}, "", false, nil
	}
	return predictionRisk(rec, chain), rec.VenueOrderID, true, nil
}

// PredictionExecution is deliberately separate from the perpetuals router.
type PredictionExecution struct {
	*VenueServices
	*PredictionKeys
	Runtime     func() (*PredictionRuntime, error)
	Targets     func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error)
	Credentials func(string, uint64) (*predictions.L2Credentials, error)
	Funding     func(string) (tradeaccounts.PredictionFunding, error)
}

func (s PredictionExecution) open() (*predictions.PolymarketClient, *predictions.Store, error) {
	rt, err := s.Runtime()
	if err != nil {
		return nil, nil, err
	}
	return rt.Client, rt.Store, nil
}

func (s PredictionExecution) Lookup(ctx context.Context, id string) (trade.PredictionRisk, string, bool, error) {
	_, orders, err := s.open()
	if err != nil {
		return trade.PredictionRisk{}, "", false, err
	}
	rec, ok, err := orders.GetOrder(ctx, id)
	if err != nil || !ok {
		return trade.PredictionRisk{}, "", false, err
	}
	return PredictionEvidence(rec)
}

// Execute runs the mandatory skeptic resolution-rule audit, global kill & story risk checks,
// and executes either a Paper fill or a locally Custody V2 EIP-712 signed Polymarket CLOB V2 Live order.
func (s PredictionExecution) Execute(ctx context.Context, req predictions.OrderRequest) (predictions.OrderRecord, error) {
	if strings.EqualFold(strings.TrimSpace(req.ExecutionMode), "live") {
		_, _, execute, err := s.PrepareLive(ctx, req)
		if err != nil {
			var veto PredictionVeto
			if errors.As(err, &veto) {
				return veto.Record, err
			}
			return predictions.OrderRecord{}, err
		}
		result, err := execute(ctx)
		if err != nil {
			return predictions.OrderRecord{}, err
		}
		return result.(predictions.OrderRecord), nil
	}
	if s.IsGlobalKillActive(ctx) {
		return predictions.OrderRecord{}, errors.New("global kill switch is active; Polymarket execution halted")
	}
	client, orders, err := s.open()
	if err != nil {
		return predictions.OrderRecord{}, err
	}

	ts, err := s.TradeService()
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	if ts == nil {
		return predictions.OrderRecord{}, errors.New("Paper account unavailable")
	}
	p, err := paperIntent(req)
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	if saved, e := ts.PaperPredictionReceipt(ctx, p.ID, p.Terms); e != nil {
		return predictions.OrderRecord{}, e
	} else if saved != "" {
		return projectPaper(ctx, orders, p.ID, saved)
	}
	rec, _, err := client.PrepareOrder(ctx, req, s.Now().UTC())
	if errors.Is(err, predictions.ErrRuleVeto) {
		return rec, PredictionVeto{Record: rec, err: err}
	}
	if err != nil {
		return rec, err
	}
	builderSched := onchain.EffectivePolymarketBuilderSchedule()
	rec.BuilderCode, rec.BuilderHeaderMode = builderSched.BuilderCode, builderSched.AttributionMode
	rec.ID = p.ID
	raw, err := json.Marshal(rec)
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	p.Receipt = string(raw)
	net, _, e := predictions.NetworkChainID(rec.Network)
	if e != nil {
		return predictions.OrderRecord{}, e
	}
	p.Market, p.Outcome, p.Token, p.Side = rec.MarketID, rec.Outcome, rec.TokenID, rec.Side
	p.Scope = net + "|" + strings.ToLower(rec.ConditionID)
	p.Story, p.Cluster, p.Task = rec.StoryID, rec.ClusterKey, rec.TaskID
	p.Shares, p.Cost, p.Fee = int64(math.Round(rec.Shares*1e6)), int64(math.Round(rec.NotionalUSD*1e6)), int64(math.Round(rec.FeeUSD*1e6))
	saved, err := ts.PostPaperPrediction(ctx, p)
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	return projectPaper(ctx, orders, p.ID, saved)
}

// Requests without a client identity are distinct orders. Never infer a retry
// from coincident prices, quantities, or recurring Task IDs.
func paperIntent(req predictions.OrderRequest) (trade.PaperPrediction, error) {
	var p trade.PaperPrediction
	id := strings.TrimSpace(req.PaperIntentID)
	if len(id) > 128 {
		return p, errors.New("invalid Paper intent")
	}
	if id == "" {
		var b [16]byte
		if _, e := rand.Read(b[:]); e != nil {
			return p, e
		}
		id = hex.EncodeToString(b[:])
	}
	p.ID = fmt.Sprintf("pm_%x", sha256.Sum256([]byte(id)))
	req.PaperIntentID = ""
	req.ExecutionMode = strings.ToLower(strings.TrimSpace(req.ExecutionMode))
	if req.ExecutionMode == "" {
		req.ExecutionMode = "paper"
	}
	req.Outcome = strings.ToUpper(strings.TrimSpace(req.Outcome))
	req.Side = strings.ToLower(strings.TrimSpace(req.Side))
	if req.Side == "" {
		req.Side = "buy"
	}
	req.MarketID, req.Slug = strings.TrimSpace(req.MarketID), strings.TrimSpace(req.Slug)
	net, _, err := predictions.NetworkChainID(req.Network)
	if err != nil {
		return p, err
	}
	req.Network = net
	raw, err := json.Marshal(req)
	p.Terms = fmt.Sprintf("%x", sha256.Sum256(raw))
	return p, err
}

func projectPaper(ctx context.Context, orders *predictions.Store, id, raw string) (predictions.OrderRecord, error) {
	var rec predictions.OrderRecord
	if json.Unmarshal([]byte(raw), &rec) != nil || rec.ID != id || rec.ExecutionMode != "paper" || rec.Status != "filled_paper" {
		return predictions.OrderRecord{}, trade.ErrExecutionUncertain
	}
	saved, err := orders.SaveOrder(ctx, rec)
	if err == nil {
		return saved, nil
	}
	existing, ok, e := orders.GetOrder(ctx, id)
	if ok && e == nil {
		b, e := json.Marshal(existing)
		if e == nil && string(b) == raw {
			return existing, nil
		}
	}
	return rec, fmt.Errorf("Paper fill %s committed, history pending: %w", id, trade.ErrExecutionUncertain)
}

func (s PredictionExecution) checkPredictionExposure(ctx context.Context, req predictions.OrderRequest) error {
	if strings.TrimSpace(req.StoryID) == "" && strings.TrimSpace(req.ClusterKey) == "" {
		return nil
	}
	ts, err := s.TradeService()
	if err != nil {
		return err
	}
	_, chain, err := predictions.NetworkChainID(req.Network)
	if err != nil {
		return err
	}
	return ts.CheckStoryExposure(ctx, req.StoryID, req.ClusterKey, req.NotionalUSD, fmt.Sprint(chain), !strings.EqualFold(strings.TrimSpace(req.ExecutionMode), "live"))
}

func (s PredictionExecution) reviewPredictionWallet(w custody.EVMWalletPublic, chain uint64, req predictions.OrderRequest) (string, tradeaccounts.PredictionFunding, error) {
	cfg, err := s.Funding(w.ID)
	if err != nil {
		return "", cfg, err
	}
	digest, err := tradeaccounts.ReviewPrediction(w, chain, cfg, tradeaccounts.PredictionFunding{SignatureType: req.SignatureType, FunderAddress: req.FunderAddress})
	return digest, cfg, err
}

type PredictionVeto struct {
	Record predictions.OrderRecord
	err    error
}

func (e PredictionVeto) Error() string { return e.err.Error() }
func (e PredictionVeto) Unwrap() error { return e.err }

// PrepareLive runs full rule-audit, story-risk, wallet/L2 checks, and builds a fixed
// EIP-712 Order structHash so the step-up bindingDigest matches the exact order signed on retry.
func (s PredictionExecution) PrepareLive(ctx context.Context, req predictions.OrderRequest) (string, custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	if s.IsGlobalKillActive(ctx) {
		return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("global kill switch is active; Polymarket execution halted")
	}
	client, orders, err := s.open()
	if err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, err
	}
	walletID := strings.TrimSpace(req.WalletID)
	if walletID == "" {
		return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("walletId (Custody V2 EVM wallet) is required for live Polymarket execution")
	}
	now := s.Now().UTC()
	req.ExecutionMode = "live"
	rec, book, err := client.PrepareOrder(ctx, req, now)
	if errors.Is(err, predictions.ErrRuleVeto) {
		return "", custody.EVMSignTypedDataRequest{}, nil, PredictionVeto{Record: rec, err: err}
	}
	if err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, err
	}
	if err := s.checkPredictionExposure(ctx, req); err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, err
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("custody signer unavailable for live Polymarket signing")
	}
	ew, wErr := cs.GetEVMWallet(ctx, walletID)
	if wErr != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, fmt.Errorf("EVM wallet lookup failed: %w", wErr)
	}
	chain, _, err := predictions.ExchangeContractForNetwork(req.Network, book.NegRisk)
	if err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, err
	}
	if chain == 137 && !s.ProviderFixture() {
		if book.Fees == nil || book.Version != "v1" && book.Version != "v2" {
			return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("missing Polymarket protocol or fee evidence")
		}
		if req.ExpectedAsset != rec.TokenID || req.ExpectedVersion != book.Version || req.ExpectedSpend != strconv.FormatInt(int64(math.Round((rec.NotionalUSD+rec.FeeEstimateUSD)*1e6)), 10) {
			return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("market or fee changed, review again")
		}
		if err := client.VerifyOrderBook(ctx, book, rec.TokenID); err != nil {
			return "", custody.EVMSignTypedDataRequest{}, nil, err
		}
		if onchain.EffectivePolymarketBuilderSchedule().Enabled {
			return "", custody.EVMSignTypedDataRequest{}, nil, errors.New("unverified builder fees")
		}
	}
	original := req
	review, config, err := s.reviewPredictionWallet(ew, chain, original)
	if err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, err
	}
	req.SignatureType, req.FunderAddress = config.SignatureType, config.FunderAddress
	req.Builder = onchain.EffectivePolymarketBuilderSchedule().BuilderCode
	intent, domain, structHash, exactShares, bErr := predictions.BuildOrderIntent(req, book, ew.Address, now)
	if bErr != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, bErr
	}
	l2Creds, l2Err := s.Credentials(ew.ID, intent.ChainID)
	if l2Err != nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, l2Err
	}
	if !s.ProviderFixture() && l2Creds == nil {
		return "", custody.EVMSignTypedDataRequest{}, nil, predictions.ErrL2CredentialsRequired
	}
	if chain == 137 && !s.ProviderFixture() {
		rec.WalletID = ew.ID
		ready, e := s.CheckPolymarketPolygonReadiness(ctx, ew.ID, "polygon", book.NegRisk, true)
		if e != nil {
			return "", custody.EVMSignTypedDataRequest{}, nil, e
		}
		if e = ready.CheckOrder(book, rec); e != nil {
			return "", custody.EVMSignTypedDataRequest{}, nil, e
		}
	}
	builderSched := onchain.EffectivePolymarketBuilderSchedule()
	rec.Shares = exactShares
	rec.BuilderCode, rec.BuilderHeaderMode = builderSched.BuilderCode, builderSched.AttributionMode
	order := PredictionOrder{fixture: s.ProviderFixture(), Intent: intent, Domain: domain, Hash: structHash, WalletID: ew.ID, Address: ew.Address, Record: rec}
	if chain == 137 && !order.fixture {
		order.balance = func(ctx context.Context) (int64, uint64, error) {
			ready, e := s.CheckPolymarketPolygonReadiness(ctx, ew.ID, "polygon", book.NegRisk, true)
			if e != nil {
				return 0, 0, e
			}
			maker := ready.FunderAddress
			if maker == "" {
				maker = ready.Address
			}
			if ready.Fixture || !strings.EqualFold(maker, intent.Maker) || !strings.EqualFold(ready.Address, ew.Address) {
				return 0, 0, errors.New("prediction balance scope changed")
			}
			if e = ready.CheckOrder(book, rec); e != nil {
				return 0, 0, e
			}
			return client.VenueBalance(ctx, intent.Maker, domain.VerifyingContract, rec.TokenID, rec.Side)
		}
	}
	signReq := order.Request()
	// Re-read after owner approval and again before handing a signature to the venue.
	recheck := func(ctx context.Context, submitting bool) error {
		if err := s.GuardLiveOrder(ctx); err != nil {
			return err
		}
		current, err := cs.GetEVMWallet(ctx, ew.ID)
		if err != nil {
			return err
		}
		fresh, _, err := s.reviewPredictionWallet(current, intent.ChainID, original)
		if err != nil || fresh != review {
			return errors.New("prediction wallet or funding identity changed; review again")
		}
		creds, err := s.Credentials(ew.ID, intent.ChainID)
		if err != nil {
			return err
		}
		if (creds == nil) != (l2Creds == nil) || (creds != nil && (*creds != *l2Creds || creds.ChainID != intent.ChainID || !strings.EqualFold(creds.Address, ew.Address))) {
			return errors.New("prediction credentials changed; review again")
		}
		// Expired terms must not prevent lookup of a previously persisted receipt.
		if submitting {
			audit, err := client.RecheckLive(original, book, s.Now().UTC())
			if err != nil {
				rejected := rec
				rejected.Status, rejected.RuleAudit = "rejected", audit
				return PredictionVeto{Record: rejected, err: err}
			}
		}
		return nil
	}
	execFn := func(execCtx context.Context) (any, error) {
		ts, err := s.TradeService()
		if err != nil {
			return nil, err
		}
		return order.Execute(execCtx, ts, recheck, cs.SignEVMTypedData, client.SubmitSignedOrder, l2Creds, orders)
	}
	return ew.ID, signReq, execFn, nil
}

// PolymarketOrderSyncResult summarizes live CLOB open-order reconciliation.
type PolymarketOrderSyncResult struct {
	WalletID     string                      `json:"walletId"`
	Network      string                      `json:"network"`
	ChainID      uint64                      `json:"chainId"`
	OpenCount    int                         `json:"openCount"`
	UpdatedCount int                         `json:"updatedCount"`
	OpenOrders   []predictions.LiveOpenOrder `json:"openOrders"`
	Orders       []predictions.OrderRecord   `json:"orders"`
}

// Sync reconciles local submitted_live Polymarket orders against live CLOB GET /data/orders.
func (s PredictionExecution) Sync(ctx context.Context, walletID, network string) (PolymarketOrderSyncResult, error) {
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return PolymarketOrderSyncResult{}, errors.New("walletId is required")
	}
	normNet, chainID, err := predictions.NetworkChainID(network)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	client, orders, err := s.open()
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	creds, err := s.Credentials(walletID, chainID)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	if !s.ProviderFixture() && creds == nil {
		return PolymarketOrderSyncResult{}, predictions.ErrL2CredentialsRequired
	}
	var credsVal predictions.L2Credentials
	if creds != nil {
		if creds.ChainID != chainID || strings.TrimSpace(creds.Address) == "" {
			return PolymarketOrderSyncResult{}, errors.New("prediction credentials do not match sync scope")
		}
		credsVal = *creds
	}
	if chainID == 137 && !s.ProviderFixture() {
		var funder string
		if s.Funding != nil {
			cfg, e := s.Funding(walletID)
			if e != nil {
				return PolymarketOrderSyncResult{}, errors.Join(trade.ErrExecutionUncertain, e)
			}
			funder = cfg.FunderAddress
		}
		if e := orders.CheckVenueHolds(ctx, walletID, credsVal.Address, funder); e != nil {
			return PolymarketOrderSyncResult{}, errors.Join(trade.ErrExecutionUncertain, e)
		}
	}
	// Only reconcile the orders that existed before this venue read.
	pending, err := orders.PendingOrders(ctx, walletID)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	var uncertain []predictions.OrderRecord
	scoped := pending[:0]
	for _, rec := range pending {
		recNet, _, e := predictions.NetworkChainID(rec.Network)
		if e != nil || strings.TrimSpace(rec.Network) == "" || recNet != normNet || (rec.VenueOrderID == "" && rec.Status != "dispatch_pending") {
			continue
		}
		if creds != nil && !strings.EqualFold(rec.SignerAddress, creds.Address) {
			return PolymarketOrderSyncResult{}, errors.New("prediction credentials do not match order signer")
		}
		if rec.Status == "dispatch_pending" {
			if chainID == 137 && !s.ProviderFixture() {
				uncertain = append(uncertain, rec)
			}
			continue
		}
		scoped = append(scoped, rec)
	}
	openOrders, err := client.FetchOpenOrders(ctx, credsVal)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	openByID := make(map[string]predictions.LiveOpenOrder, len(openOrders))
	for _, oo := range openOrders {
		if id := predictionOrderKey(oo.ID); id != "" {
			if previous, found := openByID[id]; found && previous != oo {
				return PolymarketOrderSyncResult{}, trade.ErrExecutionUncertain
			}
			openByID[id] = oo
		}
	}

	ts := s.LoadedOrExistingTradeService()
	updatedCount := 0
	for _, rec := range scoped {
		if ts != nil {
			if r, venue, ok, _ := PredictionEvidence(rec); ok {
				if err := ts.ReconcilePrediction(ctx, r, venue); err != nil {
					return PolymarketOrderSyncResult{}, err
				}
			}
		}
		observation, found := openByID[predictionOrderKey(rec.VenueOrderID)]
		if !found {
			// Open orders omit completed orders. Only a receipt for this exact ID can settle its status.
			observation, err = client.FetchOrder(ctx, credsVal, rec.VenueOrderID)
			if err != nil {
				return PolymarketOrderSyncResult{}, err
			}
		}
		status, matched := predictionProgress(rec, observation)
		if status == "" {
			continue
		}
		if _, err = orders.TransitionOrder(ctx, rec, status, matched); err != nil {
			return PolymarketOrderSyncResult{}, err
		}
		updatedCount++
	}
	if chainID == 137 && !s.ProviderFixture() {
		if err = orders.ReconcileVenue(ctx, client, walletID, credsVal.Address); err != nil {
			return PolymarketOrderSyncResult{}, err
		}
	}
	// Unknown dispatches use only this authenticated list. Never look up a
	// guessed ID. Terminal observations still require ordinary settlement.
	var unresolved error
	for _, rec := range uncertain {
		observation, found := openByID[rec.OrderHash]
		candidate := rec
		candidate.VenueOrderID = rec.OrderHash
		status, matched := predictionProgress(candidate, observation)
		if !found || rec.LimitPrice <= 0 || status == "" {
			unresolved = trade.ErrExecutionUncertain
			continue
		}
		saved, e := orders.ConfirmDispatch(ctx, rec, observation.ID, status, matched, "")
		if e != nil {
			return PolymarketOrderSyncResult{}, errors.Join(trade.ErrExecutionUncertain, e)
		}
		if ts != nil {
			if e = ts.ReconcilePrediction(ctx, predictionRisk(saved, chainID), saved.VenueOrderID); e != nil {
				return PolymarketOrderSyncResult{}, e
			}
		}
		updatedCount++
	}
	if unresolved != nil {
		return PolymarketOrderSyncResult{}, unresolved
	}
	localOrders, err := orders.SyncedOrders(ctx, walletID, normNet)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	if openOrders == nil {
		openOrders = []predictions.LiveOpenOrder{}
	}
	return PolymarketOrderSyncResult{
		WalletID:     walletID,
		Network:      normNet,
		ChainID:      chainID,
		OpenCount:    len(openOrders),
		UpdatedCount: updatedCount,
		OpenOrders:   openOrders,
		Orders:       localOrders,
	}, nil
}

// Conflicting case variants of a hash must not count as separate orders.
func predictionOrderKey(id string) string {
	id = strings.TrimSpace(id)
	if len(id) == 66 && strings.EqualFold(id[:2], "0x") {
		return strings.ToLower(id)
	}
	return id
}

// Keep cumulative venue quantities separate from the signed order and settled trades.
func predictionProgress(rec predictions.OrderRecord, o predictions.LiveOpenOrder) (string, string) {
	if rec.ConditionID != "" && !strings.EqualFold(rec.ConditionID, o.Market) {
		return "", ""
	}
	if o.ID == "" || o.ID != rec.VenueOrderID || o.AssetID == "" || o.AssetID != rec.TokenID || o.Side == "" || !strings.EqualFold(o.Side, rec.Side) {
		return "", ""
	}
	if rec.LimitPrice != 0 {
		price, ok := trade.Decimal(o.Price)
		reviewed, valid := trade.Decimal(strconv.FormatFloat(rec.LimitPrice, 'f', -1, 64))
		if !ok || !valid || price.Sign() <= 0 || price.Cmp(reviewed) != 0 {
			return "", ""
		}
	}
	orig, ok := trade.Decimal(o.OrigSize)
	size, valid := trade.Decimal(strconv.FormatFloat(rec.Shares, 'f', -1, 64))
	matched, known := predictions.MatchedMicros(o.SizeMatched)
	total, exact := predictions.MatchedMicros(o.OrigSize)
	if !ok || !valid || !known || !exact || orig.Sign() <= 0 || orig.Cmp(size) != 0 || matched > total {
		return "", ""
	}
	var prior int64
	if rec.MatchedShares != "" {
		prior, ok = predictions.MatchedMicros(rec.MatchedShares)
		if !ok || matched < prior {
			return "", ""
		}
	}
	switch strings.ToUpper(strings.TrimSpace(o.Status)) {
	case "LIVE", "OPEN":
		if rec.Status == "dispatch_pending" && matched < total {
			return "submitted_live", o.SizeMatched
		}
		if matched < total && matched > prior {
			return rec.Status, o.SizeMatched
		}
	case "MATCHED", "FILLED":
		if matched == total {
			return "filled_live", o.SizeMatched
		}
	case "CANCELED", "CANCELLED":
		if matched == 0 {
			return "cancelled", "0"
		}
		if matched < total {
			return "partially_filled_cancelled", o.SizeMatched
		}
	}
	return "", ""
}

func (rt *PredictionRuntime) ReviewBook(ctx context.Context, id, slug string, now func() time.Time) (map[string]any, error) {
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
