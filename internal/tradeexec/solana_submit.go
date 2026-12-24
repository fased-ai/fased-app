package tradeexec

import (
	"context"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
)

type NativeReview func(context.Context, string, string, string) (custody.LedgerEntry, error)

func SubmitSwap(ctx context.Context, execute NativeReview, wallet, review, actor, cluster string, terms trade.SwapBounds) (trade.LiveExecReceipt, error) {
	if !terms.Valid() || cluster == "" {
		return trade.LiveExecReceipt{}, custody.ErrPolicyDenied
	}
	led, err := ExecuteNative(ctx, execute, wallet, review, actor)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if led.ID == "" || led.Cluster != cluster || led.Operation != "jupiter.swap" {
		return trade.LiveExecReceipt{}, trade.ErrExecutionUncertain
	}
	// Even a finalized signature is just an acknowledgement until exact owner
	// deltas arrive. Quotes cannot create fill events.
	return trade.LiveExecReceipt{VenueOrderID: led.ID, TxSignature: led.TxSignature, ExecutionNetwork: led.Cluster, Swap: &terms}, nil
}

func ExecuteNative(ctx context.Context, execute NativeReview, wallet, review, actor string) (custody.LedgerEntry, error) {
	led, err := execute(ctx, wallet, review, actor)
	if err != nil {
		if errors.Is(err, custody.ErrPolicyDenied) {
			return custody.LedgerEntry{}, err
		}
		return custody.LedgerEntry{}, errors.Join(trade.ErrExecutionUncertain, err)
	}
	if led.State != custody.LedgerConfirmed && led.State != custody.LedgerBroadcast {
		return custody.LedgerEntry{}, trade.ErrExecutionUncertain
	}

	if led.WalletID != wallet || led.ReviewID != review || strings.TrimSpace(led.TxSignature) == "" {
		return custody.LedgerEntry{}, trade.ErrExecutionUncertain
	}
	return led, nil
}

func ReconcileSwap(ctx context.Context, s *trade.Service, e custody.LedgerEntry) error {
	if e.Operation != "jupiter.swap" || e.Cluster == "" || e.TxSignature == "" {
		return nil
	}
	r := trade.CustodyReceipt{Wallet: e.WalletID, Cluster: e.Cluster, Entry: e.ID, Signature: e.TxSignature}
	switch e.State {
	case custody.LedgerConfirmed:
		r.Status = trade.StatusFilled
	case custody.LedgerFailed:
		r.Status = trade.StatusCancelled
	default:
		return nil
	}
	return s.ReconcileCustody(ctx, r)
}

// ReconcileWalletEntry first records terminal status. A linked trigger may
// still need measured movements from the same wallet, network and signature.
func ReconcileWalletEntry(ctx context.Context, s *trade.Service, entry custody.LedgerEntry, history func(context.Context, string, int) ([]custody.OnchainTxRecord, error)) error {
	err := ReconcileSwap(ctx, s, entry)
	if entry.State != custody.LedgerConfirmed || !errors.Is(err, trade.ErrExecutionUncertain) || history == nil {
		return err
	}
	rows, readErr := history(ctx, entry.WalletID, 500)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	var matched []custody.OnchainTxRecord
	for _, row := range rows {
		if row.Signature == entry.TxSignature && row.Cluster == entry.Cluster {
			matched = append(matched, row)
		}
	}
	effects := accounting.WalletEffects(entry.WalletID, entry.Cluster, []custody.LedgerEntry{entry}, matched)
	if len(effects) != 1 || effects[0].Kind != "" {
		return err
	}
	if writeErr := s.RecordEffects(ctx, effects); writeErr != nil {
		return errors.Join(err, writeErr)
	}
	return ReconcileSwap(ctx, s, entry)
}

type SolanaExecution struct {
	*VenueServices
	Orders        func() JupiterOrders
	Fixture       func() bool
	CheckNetwork  func(context.Context, custody.Backend, string) error
	Tokens        func() (*soltokens.Engine, error)
	AccountReader func(custody.Backend, string) *soltokens.AccountReader
	CheckQuota    func(context.Context) error
	RecordUsage   func(context.Context)
	SOLPrice      func(context.Context) float64
	Price         func(context.Context, custody.Backend, custody.WalletPublic, string) float64
}

type manualSwapKey struct{}
type ManualSwap struct {
	Retry    bool
	Quantity float64
	Quote    JupiterSwapQuoteResponse
}

func WithManualSwap(ctx context.Context, m *ManualSwap) context.Context {
	return context.WithValue(ctx, manualSwapKey{}, m)
}
func ManualSwapFrom(ctx context.Context) *ManualSwap {
	m, _ := ctx.Value(manualSwapKey{}).(*ManualSwap)
	return m
}

// JupiterSwapQuoteRequest requests a live Jupiter route quote and optionally prepares
// a signer-verified custody WalletReview (operation: jupiter.swap).
type JupiterSwapQuoteRequest struct {
	WalletID               string `json:"walletId,omitempty"`
	InputMint              string `json:"inputMint"`
	OutputMint             string `json:"outputMint"`
	AmountHuman            string `json:"amountHuman,omitempty"`
	AmountRaw              uint64 `json:"amountRaw,string,omitempty"`
	InputDecimals          uint8  `json:"inputDecimals,omitempty"`
	OutputDecimals         uint8  `json:"outputDecimals,omitempty"`
	SlippageBps            uint32 `json:"slippageBps,omitempty"`
	DynamicSlippage        bool   `json:"dynamicSlippage,omitempty"`
	FeeTier                string `json:"feeTier,omitempty"`
	MevProtectMode         string `json:"mevProtectMode,omitempty"` // standard | jito_turbo | helius_sender
	MevTipLamports         uint64 `json:"mevTipLamports,omitempty"`
	MaxPriorityFeeLamports uint64 `json:"maxPriorityFeeLamports,string,omitempty"`
	FastSwap               bool   `json:"fastSwap,omitempty"`
	PrepareReview          bool   `json:"prepareReview,omitempty"`
	IsBotOrAuto            bool   `json:"-"`
	AgentID                string `json:"-"`
	SkillGrantID           string `json:"-"`
	Venue                  string `json:"-"`
}

// JupiterSwapQuoteResponse returns a bounded route preview, rich token metadata, Shield
// safety signals, canonical onchain.Quote, and (when prepareReview=true) the WalletReview.
type JupiterSwapQuoteResponse struct {
	WalletID              string                `json:"walletId"`
	WalletHandle          string                `json:"walletHandle"`
	Cluster               string                `json:"cluster"`
	SwapEngine            string                `json:"swapEngine,omitempty"` // jupiter-v2 | jupiter-v1 | fixture
	InputMint             string                `json:"inputMint"`
	OutputMint            string                `json:"outputMint"`
	InputSymbol           string                `json:"inputSymbol"`
	OutputSymbol          string                `json:"outputSymbol"`
	InputName             string                `json:"inputName,omitempty"`
	OutputName            string                `json:"outputName,omitempty"`
	InputLogoURI          string                `json:"inputLogoUri,omitempty"`
	OutputLogoURI         string                `json:"outputLogoUri,omitempty"`
	InputTokenProgram     string                `json:"inputTokenProgram,omitempty"`
	OutputTokenProgram    string                `json:"outputTokenProgram,omitempty"`
	InputDecimals         uint8                 `json:"inputDecimals"`
	OutputDecimals        uint8                 `json:"outputDecimals"`
	InputPriceUSD         float64               `json:"inputPriceUsd,omitempty"`
	OutputPriceUSD        float64               `json:"outputPriceUsd,omitempty"`
	InputValueUSD         float64               `json:"inputValueUsd,omitempty"`
	OutputValueUSD        float64               `json:"outputValueUsd,omitempty"`
	OutputVerified        *bool                 `json:"outputVerified,omitempty"`
	OutputFreezeAuthority bool                  `json:"outputFreezeAuthority,omitempty"`
	OutputOrganicScore    *float64              `json:"outputOrganicScore,omitempty"`
	OutputIsSus           bool                  `json:"outputIsSus,omitempty"`
	AmountRaw             string                `json:"amountRaw"`
	AmountHuman           string                `json:"amountHuman"`
	OutAmountRaw          string                `json:"outAmountRaw"`
	OutAmountHuman        string                `json:"outAmountHuman"`
	MinOutAmountRaw       string                `json:"minOutAmountRaw"`
	MinOutAmountHuman     string                `json:"minOutAmountHuman"`
	PriceImpactPct        string                `json:"priceImpactPct"`
	SlippageBps           uint32                `json:"slippageBps"`
	PlatformFeeBps        uint16                `json:"platformFeeBps,omitempty"`
	PlatformFeeHuman      string                `json:"platformFeeHuman,omitempty"`
	PlatformFeeSymbol     string                `json:"platformFeeSymbol,omitempty"`
	PlatformFeeUSD        float64               `json:"platformFeeUsd,omitempty"`
	FeeTier               string                `json:"feeTier,omitempty"`
	MevProtectMode        string                `json:"mevProtectMode,omitempty"`
	RouteHops             []string              `json:"routeHops"`
	JupiterQuote          *onchain.Quote        `json:"jupiterQuote,omitempty"`
	Review                *custody.WalletReview `json:"review,omitempty"`
}

// Resolve identity from the authenticated manual route or an internal
// scheduler assignment. The signer separately checks the wallet grant.
func swapAuthority(ctx context.Context, req trade.OrderRequest) (string, string, error) {
	if req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent {
		if id := strings.TrimSpace(req.AgentID); id != "" {
			return "agent:" + id, "", nil
		}
		if id := strings.TrimSpace(req.BotID); req.Mode == trade.ModeBot && id != "" {
			return "skill:" + id, id, nil
		}
	} else if req.Mode == trade.ModeManual && ManualSwapFrom(ctx) != nil && req.AgentID == "" && req.BotID == "" {
		return "owner", "", nil
	}
	return "", "", custody.ErrRoleDenied
}

func (m *ManualSwap) review(w custody.WalletPublic, quantity float64, q JupiterSwapQuoteResponse) error {
	rev := q.Review
	if rev == nil || rev.ID == "" || rev.TxDigest == "" || rev.WalletID != w.ID || rev.Operation != "jupiter.swap" || rev.IsBotOrAuto || !rev.SimulationOK {
		return errors.New("invalid manual swap review")
	}
	if custody.AllowInteractiveAutoExecution(w, *rev, "owner") {
		return nil
	}
	m.Quantity = quantity
	m.Quote = JupiterSwapQuoteResponse{
		WalletID: w.ID, Cluster: q.Cluster, MinOutAmountHuman: q.MinOutAmountHuman, InputMint: q.InputMint, OutputMint: q.OutputMint, AmountHuman: q.AmountHuman, OutAmountHuman: q.OutAmountHuman, InputValueUSD: q.InputValueUSD, OutputValueUSD: q.OutputValueUSD,
		Review: &custody.WalletReview{ID: rev.ID, WalletID: w.ID, TxDigest: rev.TxDigest, SimulationOK: true},
	}
	return trade.ErrReviewRequired
}

func (s SolanaExecution) Dispatch(ctx context.Context, order Order) (trade.LiveExecReceipt, error) {
	req, effPrice := order.Request, order.Price
	resolvedWallet := &order.Binding.Wallet
	isBotOrAuto := req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent
	custodyBackend, err := s.CustodyBackend()
	if err != nil || custodyBackend == nil || resolvedWallet.ID == "" {
		return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
	}
	pair, err := SolanaPair(req, func(base string) string {
		return s.mint(ctx, base)
	})
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	inMint, outMint := pair.Input, pair.Output
	actor, skillID, authErr := swapAuthority(ctx, req)
	if authErr != nil {
		return trade.LiveExecReceipt{}, authErr
	}
	m := ManualSwapFrom(ctx)
	var qRes JupiterSwapQuoteResponse
	if m != nil && m.Retry {
		qRes = m.Quote
		if isBotOrAuto || resolvedWallet.ID != qRes.WalletID || req.Quantity != m.Quantity || inMint != qRes.InputMint || outMint != qRes.OutputMint {
			return trade.LiveExecReceipt{}, errors.New("wallet or swap terms changed; review again")
		}
	} else {
		var qErr error
		amtHuman, err := pair.Amount(req, effPrice, func() float64 {
			return s.SOLPrice(ctx)
		})
		if err != nil {
			return trade.LiveExecReceipt{}, err
		}
		qRes, qErr = s.QuoteSwap(ctx, resolvedWallet.ID, JupiterSwapQuoteRequest{
			WalletID:      resolvedWallet.ID,
			InputMint:     inMint,
			OutputMint:    outMint,
			AmountHuman:   amtHuman,
			FastSwap:      req.FastSwap,
			PrepareReview: true,
			IsBotOrAuto:   isBotOrAuto,
			AgentID:       req.AgentID, SkillGrantID: skillID,
			Venue: marketdata.VenueSolana,
		})
		if qErr != nil {
			return trade.LiveExecReceipt{}, qErr
		}
	}
	if qRes.Review == nil || !qRes.Review.SimulationOK {
		simErr := "swap simulation failed"
		if qRes.Review != nil && qRes.Review.SimulationError != "" {
			simErr = qRes.Review.SimulationError
		}
		return trade.LiveExecReceipt{}, errors.New(simErr)
	}
	if !isBotOrAuto && !m.Retry {
		if err := m.review(*resolvedWallet, req.Quantity, qRes); err != nil {
			return trade.LiveExecReceipt{}, err
		}
	}
	if err := s.GuardLiveOrder(ctx); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if err := s.TradeAccounts().Recheck(ctx, req, order.Binding); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if qRes.InputMint != inMint || qRes.OutputMint != outMint || qRes.Cluster != order.Binding.Network() || qRes.WalletID != resolvedWallet.ID {
		return trade.LiveExecReceipt{}, custody.ErrPolicyDenied
	}
	return SubmitSwap(ctx, custodyBackend.ExecuteNativeReview, resolvedWallet.ID, qRes.Review.ID, actor, order.Binding.Network(), trade.SwapBounds{Input: inMint, Output: outMint, Amount: qRes.AmountHuman, Minimum: qRes.MinOutAmountHuman})
}

// PrepareSwap binds the signed request to the quote's effective amounts,
// decimals, fee route and authenticated automation identity.
func (s SolanaExecution) PrepareSwap(ctx context.Context, svc custody.Backend, req JupiterSwapQuoteRequest, res JupiterSwapQuoteResponse, amountRaw, minOutRaw uint64, estUSD float64) (JupiterSwapQuoteResponse, error) {
	if err := s.GuardLiveOrder(ctx); err != nil {
		return res, err
	}
	if err := s.CheckNetwork(ctx, svc, res.WalletID); err != nil {
		return res, err
	}
	quoteFetchedAtMs := s.Now().UTC().UnixMilli()
	rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:              res.WalletID,
		Operation:             "jupiter.swap",
		Destination:           res.OutputMint,
		Mint:                  res.InputMint,
		OutputMint:            res.OutputMint,
		Decimals:              res.InputDecimals,
		OutputDecimals:        res.OutputDecimals,
		SlippageBps:           res.SlippageBps,
		AmountRaw:             amountRaw,
		AmountHuman:           res.AmountHuman,
		MinOutputRaw:          minOutRaw,
		EstimatedUSD:          estUSD,
		OutputFreezeAuthority: res.OutputFreezeAuthority,
		OutputOrganicScore:    res.OutputOrganicScore,
		IsBotOrAuto:           req.IsBotOrAuto,
		MevProtectMode:        res.MevProtectMode,
		FastSwap:              req.FastSwap,
		QuoteFetchedAtMs:      quoteFetchedAtMs,
		AgentID:               req.AgentID,
		SkillGrantID:          req.SkillGrantID,
		Venue:                 req.Venue,
		JupiterQuote:          res.JupiterQuote,
	})
	if rErr != nil {
		return res, rErr
	}
	res.Review = &rev
	return res, nil
}
