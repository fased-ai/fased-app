package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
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
	Status         string `json:"status"` // quoted | skipped | executed | failed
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
	Failed     int                     `json:"failed"`
}

// RunBatchSolanaSwap fans out a Jupiter swap preview or execution ("batch-swap") across 1..20 selected Solana wallets.
func (s *Store) RunBatchSolanaSwap(ctx context.Context, req BatchSwapRequest) (BatchSwapResponse, error) {
	_, _, execFn, immediate, err := s.prepareBatchSolanaSwap(ctx, req)
	if err != nil {
		return BatchSwapResponse{}, err
	}
	if execFn == nil {
		return immediate, nil
	}
	res, err := execFn(ctx)
	if err != nil {
		return BatchSwapResponse{}, err
	}
	return res.(BatchSwapResponse), nil
}

func (s *Store) prepareBatchSolanaSwap(ctx context.Context, req BatchSwapRequest) (string, []custody.BatchManifestItem, func(context.Context) (any, error), BatchSwapResponse, error) {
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
	if !req.DryRun && s.isGlobalKillActive(ctx) {
		return "", nil, nil, BatchSwapResponse{}, errGlobalKillSwitchActive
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
	if mode == "fixed" {
		v, pErr := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
		if pErr != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return "", nil, nil, BatchSwapResponse{}, errors.New("positive amountHuman is required for fixed batch swap")
		}
	} else if math.IsNaN(req.Percent) || math.IsInf(req.Percent, 0) || req.Percent <= 0 || req.Percent > 100 {
		return "", nil, nil, BatchSwapResponse{}, errors.New("percent must be between 0 and 100")
	}

	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return "", nil, nil, BatchSwapResponse{}, errors.New("custody service unavailable")
	}
	allWallets, err := svc.ListWallets(ctx)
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
			if w.Custody != custody.CustodyNativeSigner || w.Role == custody.RoleVault || w.Role == custody.RoleWatch || w.Policy.Archived || w.Policy.Frozen {
				res.Status = "skipped"
				res.Error = "wallet role, custody mode, or freeze/archive status ineligible"
				resp.Results[idx] = res
				return
			}
			if !req.DryRun {
				if mErr := s.checkMainnetCustodyAllowed(ctx, svc, wid); mErr != nil {
					res.Status = "failed"
					res.Error = mErr.Error()
					resp.Results[idx] = res
					return
				}
			}

			amtHuman := strings.TrimSpace(req.AmountHuman)
			if mode == "percent" {
				bal, bErr := svc.FetchBalance(ctx, wid)
				if bErr != nil {
					res.Status = "failed"
					res.Error = fmt.Sprintf("balance unavailable: %v", bErr)
					resp.Results[idx] = res
					return
				}
				var availHuman float64
				inDec := uint8(6)
				if inMint == onchain.SOL {
					inDec = 9
					feeReserveLamports := w.Policy.MinReserveLamports
					if feeReserveLamports < 5_000_000 {
						feeReserveLamports = 5_000_000
					}
					if bal.Lamports > feeReserveLamports {
						availHuman = float64(bal.Lamports-feeReserveLamports) / 1e9
					}
				} else {
					for _, tok := range bal.Tokens {
						if strings.EqualFold(strings.TrimSpace(tok.Mint), inMint) {
							inDec = tok.Decimals
							if f, fErr := strconv.ParseFloat(strings.TrimSpace(tok.AmountHuman), 64); fErr == nil && f > 0 {
								availHuman = f
							}
							break
						}
					}
				}
				swapFloat := availHuman * (req.Percent / 100.0)
				if swapFloat <= 0 {
					res.Status = "skipped"
					res.Error = "insufficient swappable balance"
					resp.Results[idx] = res
					return
				}
				prec := 6
				if int(inDec) < prec {
					prec = int(inDec)
				}
				amtHuman = strconv.FormatFloat(swapFloat, 'f', prec, 64)
				if prec > 0 {
					amtHuman = strings.TrimRight(strings.TrimRight(amtHuman, "0"), ".")
				}
				if amtHuman == "" || amtHuman == "0" {
					res.Status = "skipped"
					res.Error = "swap amount rounds to zero"
					resp.Results[idx] = res
					return
				}
			}
			res.AmountHuman = amtHuman

			quoteRes, qErr := s.quoteJupiterSwap(ctx, wid, JupiterSwapQuoteRequest{
				WalletID:               wid,
				InputMint:              inMint,
				OutputMint:             outMint,
				AmountHuman:            amtHuman,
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
				res.Error = firstNonEmptyStr(quoteRes.Review.SimulationError, "simulation failed")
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
		resp.Quoted, resp.Executed, resp.Skipped, resp.Failed = 0, 0, 0, 0
		for _, r := range resp.Results {
			switch r.Status {
			case "quoted":
				resp.Quoted++
			case "executed":
				resp.Executed++
			case "skipped":
				resp.Skipped++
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
				entry, eErr := svc.ExecuteNativeReview(execCtx, wid, revID, "batch-swap")
				if eErr != nil {
					res.Status = "failed"
					res.Error = eErr.Error()
					resp.Results[idx] = res
					return
				}
				res.Status = "executed"
				res.TxSignature = firstNonEmptyStr(entry.TxSignature, entry.ID)
				resp.Results[idx] = res
			}()
		}
		execWG.Wait()
		countResults()
		return resp, nil
	}
	return "batch-swap", manifestItems, execFn, resp, nil
}
