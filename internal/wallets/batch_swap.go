package wallets

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// BatchSwapRequest executes or dry-runs a synchronized Jupiter swap across 1..20 native Solana wallets.
type BatchSwapRequest struct {
	WalletIDs              []string `json:"walletIds"`
	InputMint              string   `json:"inputMint"`
	OutputMint             string   `json:"outputMint"`
	AmountMode             string   `json:"amountMode,omitempty"` // fixed | percent
	AmountHuman            string   `json:"amountHuman,omitempty"`
	Percent                float64  `json:"percent,omitempty"` // 1..100
	SlippageBps            uint32   `json:"slippageBps,omitempty"`
	DynamicSlippage        bool     `json:"dynamicSlippage,omitempty"`
	MevProtectMode         string   `json:"mevProtectMode,omitempty"`
	MevTipLamports         uint64   `json:"mevTipLamports,omitempty"`
	MaxPriorityFeeLamports uint64   `json:"maxPriorityFeeLamports,omitempty"`
	DryRun                 bool     `json:"dryRun"`
}

// BatchSwapWalletResult captures per-wallet preview or execution outcome in a multi-wallet fan-out swap.
type BatchSwapWalletResult struct {
	WalletID       string `json:"walletId"`
	WalletName     string `json:"walletName,omitempty"`
	PublicKey      string `json:"publicKey,omitempty"`
	Status         string `json:"status"` // quoted | skipped | executed | pending | failed
	AmountHuman    string `json:"amountHuman,omitempty"`
	OutAmountHuman string `json:"outAmountHuman,omitempty"`
	ReviewID       string `json:"reviewId,omitempty"`
	TxSignature    string `json:"txSignature,omitempty"`
	Error          string `json:"error,omitempty"`
}

// BatchSwapResponse summarizes a multi-wallet swap fan-out request.
type BatchSwapResponse struct {
	DryRun     bool                    `json:"dryRun"`
	InputMint  string                  `json:"inputMint"`
	OutputMint string                  `json:"outputMint"`
	AmountMode string                  `json:"amountMode"`
	Results    []BatchSwapWalletResult `json:"results"`
	Quoted     int                     `json:"quoted"`
	Executed   int                     `json:"executed"`
	Skipped    int                     `json:"skipped"`
	Pending    int                     `json:"pending,omitempty"`
	Failed     int                     `json:"failed"`
}

// RunBatchSolanaSwap fans out a Jupiter swap preview or execution ("batch-swap") across 1..20 selected Solana wallets.
func (s *Service) RunBatchSolanaSwap(ctx context.Context, req BatchSwapRequest) (BatchSwapResponse, error) {
	return runBatch(ctx, req, s.PrepareBatchSolanaSwap)
}

func (s *Service) PrepareBatchSolanaSwap(ctx context.Context, req BatchSwapRequest) (string, []custody.BatchManifestItem, func(context.Context) (any, error), BatchSwapResponse, error) {
	if s == nil {
		return "", nil, nil, BatchSwapResponse{}, errors.New("store unavailable")
	}
	inMint, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(req.InputMint))
	if err != nil {
		return "", nil, nil, BatchSwapResponse{}, errors.New("valid inputMint required")
	}
	outMint, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(req.OutputMint))
	if err != nil {
		return "", nil, nil, BatchSwapResponse{}, errors.New("valid outputMint required")
	}
	if inMint == outMint {
		return "", nil, nil, BatchSwapResponse{}, errors.New("inputMint and outputMint must differ")
	}
	if !req.DryRun && s.Stopped(ctx) {
		return "", nil, nil, BatchSwapResponse{}, tradeexec.ErrGlobalKillSwitchActive
	}
	if len(req.WalletIDs) == 0 {
		return "", nil, nil, BatchSwapResponse{}, errors.New("at least one walletId is required")
	}
	seen := make(map[string]bool, len(req.WalletIDs))
	uniqueIDs := make([]string, 0, len(req.WalletIDs))
	for _, rawID := range req.WalletIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return "", nil, nil, BatchSwapResponse{}, errors.New("at least one valid walletId is required")
	}
	if len(uniqueIDs) > 20 {
		return "", nil, nil, BatchSwapResponse{}, errors.New("batch swap cannot exceed 20 wallets per call")
	}
	mode := strings.ToLower(strings.TrimSpace(req.AmountMode))
	if mode == "" {
		mode = "fixed"
	}
	if mode != "fixed" && mode != "percent" {
		return "", nil, nil, BatchSwapResponse{}, fmt.Errorf("unsupported amountMode %q", req.AmountMode)
	}
	var share big.Rat
	if mode == "fixed" {
		v, pErr := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
		if pErr != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return "", nil, nil, BatchSwapResponse{}, errors.New("positive amountHuman is required for fixed batch swap")
		}
	} else if math.IsNaN(req.Percent) || math.IsInf(req.Percent, 0) || req.Percent <= 0 || req.Percent > 100 {
		return "", nil, nil, BatchSwapResponse{}, errors.New("percent must be between 0 and 100")
	} else {
		// Preserve the requested decimal percentage, even at a whole-unit boundary.
		share.SetString(strconv.FormatFloat(req.Percent, 'f', -1, 64))
		share.Quo(&share, big.NewRat(100, 1))
	}

	svc, err := s.Backend()
	if err != nil || svc == nil {
		return "", nil, nil, BatchSwapResponse{}, errors.New("custody service unavailable")
	}
	allWallets, err := listWallets(ctx, svc)
	if err != nil {
		return "", nil, nil, BatchSwapResponse{}, err
	}
	byID := make(map[string]custody.WalletPublic, len(allWallets))
	for _, w := range allWallets {
		byID[w.ID] = w
	}

	resp := BatchSwapResponse{
		DryRun:     req.DryRun,
		InputMint:  inMint,
		OutputMint: outMint,
		AmountMode: mode,
		Results:    make([]BatchSwapWalletResult, len(uniqueIDs)),
	}
	preparedRevs := make([]*custody.WalletReview, len(uniqueIDs))

	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for idx, wid := range uniqueIDs {
		idx, wid := idx, wid
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			res := BatchSwapWalletResult{WalletID: wid}
			w, exists := byID[wid]
			if !exists {
				res.Status = "failed"
				res.Error = "wallet not found"
				resp.Results[idx] = res
				return
			}
			res.WalletName = w.Name
			res.PublicKey = w.PublicKey
			if !batchSource(w) {
				res.Status = "skipped"
				res.Error = "wallet role, custody mode, or freeze/archive status ineligible"
				resp.Results[idx] = res
				return
			}
			if !req.DryRun {
				if mErr := s.CheckMainnetCustodyAllowed(ctx, svc, wid); mErr != nil {
					res.Status = "failed"
					res.Error = mErr.Error()
					resp.Results[idx] = res
					return
				}
			}

			var amountRaw uint64
			amtHuman := strings.TrimSpace(req.AmountHuman)
			if mode == "percent" {
				bal, bErr := VerifiedBalance(ctx, svc, w)
				if bErr != nil {
					res.Status = "failed"
					res.Error = fmt.Sprintf("balance unavailable: %v", bErr)
					resp.Results[idx] = res
					return
				}
				available := spendable(bal.Lamports, max(w.Policy.MinReserveLamports, 5_000_000), 0)
				decimals := uint8(9)
				if inMint != onchain.SOL {
					available = 0
					found := false
					for _, tok := range bal.Tokens {
						if tok.Mint != inMint {
							continue
						}
						// Custody aggregates by exact mint. Duplicate rows are ambiguous.
						if found || tok.Decimals > 18 {
							available = 0
							break
						}
						found, available, decimals = true, tok.AmountRaw, tok.Decimals
					}
				}
				// Floor once in base units. Never round into the fee reserve.
				units := new(big.Int).SetUint64(available)
				units.Mul(units, share.Num())
				amountRaw = units.Quo(units, share.Denom()).Uint64()
				if amountRaw == 0 {
					res.Status = "skipped"
					res.Error = "no unambiguous spendable amount at supported precision"
					resp.Results[idx] = res
					return
				}
				amtHuman = custody.FormatRawAmount(amountRaw, decimals)
			}
			res.AmountHuman = amtHuman

			quoteRes, qErr := s.QuoteSwap(ctx, wid, tradeexec.JupiterSwapQuoteRequest{
				WalletID:               wid,
				InputMint:              inMint,
				OutputMint:             outMint,
				AmountHuman:            amtHuman,
				AmountRaw:              amountRaw,
				SlippageBps:            req.SlippageBps,
				DynamicSlippage:        req.DynamicSlippage,
				MevProtectMode:         req.MevProtectMode,
				MevTipLamports:         req.MevTipLamports,
				MaxPriorityFeeLamports: req.MaxPriorityFeeLamports,
				PrepareReview:          !req.DryRun,
			})
			if qErr != nil {
				res.Status = "failed"
				res.Error = qErr.Error()
				resp.Results[idx] = res
				return
			}
			res.OutAmountHuman = quoteRes.OutAmountHuman
			if req.DryRun {
				res.Status = "quoted"
				resp.Results[idx] = res
				return
			}
			if quoteRes.Review == nil {
				res.Status = "failed"
				res.Error = "review missing from quote"
				resp.Results[idx] = res
				return
			}
			res.ReviewID = quoteRes.Review.ID
			if !quoteRes.Review.SimulationOK {
				res.Status = "failed"
				res.Error = nonEmpty(quoteRes.Review.SimulationError, "simulation failed")
				resp.Results[idx] = res
				return
			}
			revCopy := *quoteRes.Review
			preparedRevs[idx] = &revCopy
			resp.Results[idx] = res
		}()
	}
	wg.Wait()

	manifestItems := make([]custody.BatchManifestItem, 0, len(uniqueIDs))
	for idx, rev := range preparedRevs {
		if rev == nil {
			continue
		}
		manifestItems = append(manifestItems, custody.BatchManifestItem{
			WalletID:  uniqueIDs[idx],
			ReviewID:  rev.ID,
			Operation: rev.Operation,
			TxDigest:  rev.TxDigest,
		})
	}
	countResults := func() {
		resp.Quoted, resp.Executed, resp.Skipped, resp.Failed, resp.Pending = 0, 0, 0, 0, 0
		for _, r := range resp.Results {
			switch r.Status {
			case "quoted":
				resp.Quoted++
			case "executed":
				resp.Executed++
			case "skipped":
				resp.Skipped++
			case "pending":
				resp.Pending++
			default:
				resp.Failed++
			}
		}
	}
	if req.DryRun || len(manifestItems) == 0 {
		countResults()
		return "batch-swap", nil, nil, resp, nil
	}

	execFn := func(execCtx context.Context) (any, error) {
		var execWG sync.WaitGroup
		for idx, rev := range preparedRevs {
			if rev == nil {
				continue
			}
			idx, wid, revID := idx, uniqueIDs[idx], rev.ID
			execWG.Add(1)
			go func() {
				defer execWG.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				res := resp.Results[idx]
				entry, err := s.confirmed(execCtx, svc, wid, revID, "batch-swap", nil)
				res.Status, res.Error = batchStatus(err)
				res.TxSignature = entry.TxSignature
				resp.Results[idx] = res
			}()
		}
		execWG.Wait()
		countResults()
		return resp, nil
	}
	return "batch-swap", manifestItems, execFn, resp, nil
}
