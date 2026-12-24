package wallets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// waitCustodyLedgerTerminal reconciles a broadcast ledger entry until it reaches a terminal state
// (confirmed or failed) or times out, preventing sequential multi-tx loops on the same wallet from
// tripping ErrAmbiguousState on live RPC. Returns immediately when already confirmed/failed (e.g. fixtures).
func waitCustodyLedgerTerminal(ctx context.Context, svc custody.Backend, walletID string, entry custody.LedgerEntry, maxWait time.Duration) custody.LedgerEntry {
	if entry.ID == "" || entry.State == custody.LedgerConfirmed || entry.State == custody.LedgerFailed {
		return entry
	}
	if maxWait <= 0 {
		maxWait = 20 * time.Second
	}
	deadline := time.Now().Add(maxWait)
	cur := entry
	delays := []time.Duration{1 * time.Second, 1500 * time.Millisecond, 2500 * time.Millisecond, 3 * time.Second}
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		if ctx.Err() != nil {
			return cur
		}
		if rec, err := svc.ReconcileLedgerEntry(ctx, walletID, cur.ID); err == nil {
			if rec.ID != entry.ID || rec.WalletID != walletID || rec.ReviewID != entry.ReviewID || rec.TxSignature != entry.TxSignature || rec.Cluster != entry.Cluster || rec.PolicyHash != entry.PolicyHash {
				return cur
			}
			cur = rec
			if cur.State == custody.LedgerConfirmed || cur.State == custody.LedgerFailed {
				return cur
			}
		}
		wait := delays[min(attempt, len(delays)-1)]
		select {
		case <-ctx.Done():
			return cur
		case <-time.After(min(wait, time.Until(deadline))):
		}
	}
	return cur
}

// A pending item keeps its signature for reconciliation and stops dependent legs.
func batchStatus(err error) (string, string) {
	if err == nil {
		return "executed", ""
	}
	if errors.Is(err, custody.ErrAmbiguousState) {
		return "pending", err.Error()
	}
	return "failed", err.Error()
}

func (s *Service) RunBatchDisperse(ctx context.Context, req BatchDisperseRequest) (BatchDisperseResponse, error) {
	return runBatch(ctx, req, s.PrepareBatchDisperse)
}

func (s *Service) PrepareBatchDisperse(ctx context.Context, req BatchDisperseRequest) (string, []custody.BatchManifestItem, func(context.Context) (any, error), BatchDisperseResponse, error) {
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := listWallets(ctx, svc)
	if err != nil {
		return "", nil, nil, BatchDisperseResponse{}, err
	}
	var src *custody.WalletPublic
	for i := range allWallets {
		if allWallets[i].ID == strings.TrimSpace(req.SourceWalletID) {
			src = &allWallets[i]
			break
		}
	}
	if src == nil {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("sourceWalletId not found")
	}
	if !manualSource(*src) {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("batch disperse requires an active native signer source wallet")
	}
	if !req.DryRun {
		if s.Stopped(ctx) {
			return "", nil, nil, BatchDisperseResponse{}, tradeexec.ErrGlobalKillSwitchActive
		}
		if err := s.CheckMainnetCustodyAllowed(ctx, svc, src.ID); err != nil {
			return "", nil, nil, BatchDisperseResponse{}, err
		}
	}

	targets, err := s.ResolveTargetWallets(ctx, req.ClusterID, req.TargetWalletIDs, allWallets)
	if err != nil {
		return "", nil, nil, BatchDisperseResponse{}, err
	}
	filteredTargets := make([]custody.WalletPublic, 0, len(targets))
	for _, w := range targets {
		if w.ID != src.ID && w.PublicKey != src.PublicKey {
			if !custody.SameWalletNetwork(*src, w) {
				return "", nil, nil, BatchDisperseResponse{}, networkMismatch
			}
			filteredTargets = append(filteredTargets, w)
		}
	}
	if len(filteredTargets) == 0 {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("at least one target wallet distinct from source is required")
	}

	srcBal, err := VerifiedBalance(ctx, svc, *src)
	if err != nil {
		return "", nil, nil, BatchDisperseResponse{}, fmt.Errorf("fetch source balance: %w", err)
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "equal", "custom", "smart_top_up":
	default:
		mode = "equal"
	}

	var equalEach uint64
	if mode == "equal" {
		totalLam, pErr := custody.ParseHumanSOLToLamports(req.TotalSol)
		if pErr != nil || totalLam == 0 {
			return "", nil, nil, BatchDisperseResponse{}, errors.New("valid positive totalSol required for equal mode")
		}
		equalEach = totalLam / uint64(len(filteredTargets))
		if equalEach == 0 {
			return "", nil, nil, BatchDisperseResponse{}, errors.New("totalSol is too small to split across targets")
		}
	}

	var targetBalLam uint64
	if mode == "smart_top_up" {
		tLam, pErr := custody.ParseHumanSOLToLamports(req.TargetBalanceSol)
		if pErr != nil || tLam == 0 {
			return "", nil, nil, BatchDisperseResponse{}, errors.New("valid positive targetBalanceSol required for smart_top_up mode")
		}
		targetBalLam = tLam
	}

	out := BatchDisperseResponse{
		DryRun:           req.DryRun,
		Mode:             mode,
		SourceWalletID:   src.ID,
		SourceBalanceSol: custody.FormatLamportsToSOL(srcBal.Lamports),
		Items:            make([]BatchTransferItem, 0, len(filteredTargets)),
	}

	// Pre-batch SOL balances for smart_top_up targets using 1-credit getMultipleAccounts (ReadWalletAccountsRPC)
	// instead of N × 10-credit Helius DAS FetchBalance calls!
	targetLamports := make(map[string]uint64, len(filteredTargets))
	targetLamportsOK := make(map[string]bool, len(filteredTargets))
	if mode == "smart_top_up" && len(filteredTargets) > 0 {
		for off := 0; off < len(filteredTargets); off += 100 {
			end := min(off+100, len(filteredTargets))
			chunk := filteredTargets[off:end]
			addrs := make([]string, len(chunk))
			for i, tw := range chunk {
				addrs[i] = tw.PublicKey
			}
			if res, rErr := svc.ReadWalletAccountsRPC(ctx, src.ID, addrs); rErr == nil && res.Cluster == src.RPC.Cluster && len(res.Lamports) == len(chunk) {
				// Fixture mode returns empty 0 lamports for ReadWalletAccountsRPC; only trust live RPC lamports when non-fixture.
				if !(s.Fixture() && !s.CustomTransport()) {
					for i, tw := range chunk {
						targetLamports[tw.ID] = res.Lamports[i]
						targetLamportsOK[tw.ID] = true
					}
				}
			}
		}
	}

	type pendingLeg struct {
		itemIdx int
		dest    string
		amount  uint64
	}
	var totalNeeded uint64
	pending := make([]pendingLeg, 0, len(filteredTargets))
	for _, tw := range filteredTargets {
		var amt uint64
		curStr := ""
		switch mode {
		case "equal":
			amt = equalEach
		case "custom":
			rawAmt := strings.TrimSpace(req.CustomAmountsSol[tw.ID])
			if rawAmt == "" {
				rawAmt = strings.TrimSpace(req.CustomAmountsSol[tw.PublicKey])
			}
			if rawAmt != "" {
				v, pErr := custody.ParseHumanSOLToLamports(rawAmt)
				if pErr != nil {
					return "", nil, nil, BatchDisperseResponse{}, fmt.Errorf("invalid custom amount for %s: %w", tw.Name, pErr)
				}
				amt = v
			}
		case "smart_top_up":
			if targetLamportsOK[tw.ID] {
				lamps := targetLamports[tw.ID]
				curStr = custody.FormatLamportsToSOL(lamps)
				if lamps < targetBalLam {
					amt = targetBalLam - lamps
				}
			} else {
				tb, bErr := VerifiedBalance(ctx, svc, tw)
				if bErr != nil {
					out.Items = append(out.Items, BatchTransferItem{
						WalletID:       tw.ID,
						WalletName:     tw.Name,
						Address:        tw.PublicKey,
						AmountLamports: "0",
						AmountSol:      "0",
						Status:         "failed",
						Message:        "Could not read balance: " + bErr.Error(),
					})
					continue
				}
				curStr = custody.FormatLamportsToSOL(tb.Lamports)
				if tb.Lamports < targetBalLam {
					amt = targetBalLam - tb.Lamports
				}
			}
		}

		item := BatchTransferItem{
			WalletID:       tw.ID,
			WalletName:     tw.Name,
			Address:        tw.PublicKey,
			CurrentSol:     curStr,
			AmountLamports: fmt.Sprintf("%d", amt),
			AmountSol:      custody.FormatLamportsToSOL(amt),
		}
		if amt == 0 {
			item.Status = "skipped"
			item.Message = "Already at or above target balance"
			out.Items = append(out.Items, item)
			continue
		}
		if amt > ^uint64(0)-totalNeeded {
			return "", nil, nil, BatchDisperseResponse{}, errors.New("funding amount overflow")
		}
		totalNeeded += amt
		item.Status = "planned"
		item.Message = fmt.Sprintf("Ready to send %s SOL", item.AmountSol)
		idx := len(out.Items)
		out.Items = append(out.Items, item)
		pending = append(pending, pendingLeg{itemIdx: idx, dest: tw.PublicKey, amount: amt})
	}

	const gasReserve uint64 = 2_000_000
	out.TotalLamports = fmt.Sprintf("%d", totalNeeded)
	out.TotalSol = custody.FormatLamportsToSOL(totalNeeded)
	out.SufficientBalance = spendable(srcBal.Lamports, src.Policy.MinReserveLamports, gasReserve) >= totalNeeded
	if !out.SufficientBalance && !req.DryRun {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("insufficient balance after wallet reserve and fees")
	}

	if req.DryRun || len(pending) == 0 {
		return "batch-disperse", nil, nil, out, nil
	}

	type preparedDisperseChunk struct {
		chunk []pendingLeg
		rev   custody.WalletReview
	}
	preparedChunks := make([]preparedDisperseChunk, 0, (len(pending)+15)/16)
	manifestItems := make([]custody.BatchManifestItem, 0, (len(pending)+15)/16)

	// Pack up to 16 recipients per atomic Solana batch transaction so live RPC never stalls
	// with ErrAmbiguousState and priority fees are amortized across the cluster.
	const maxBatchLegs = 16
	for start := 0; start < len(pending); start += maxBatchLegs {
		end := start + maxBatchLegs
		if end > len(pending) {
			end = len(pending)
		}
		chunk := pending[start:end]
		var (
			rev  custody.WalletReview
			rErr error
		)
		if len(chunk) == 1 {
			rev, rErr = svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:    src.ID,
				Operation:   "solana.nativeTransfer",
				Destination: chunk[0].dest,
				AmountRaw:   chunk[0].amount,
			})
		} else {
			legs := make([]custody.BatchTransferInput, 0, len(chunk))
			for _, pl := range chunk {
				legs = append(legs, custody.BatchTransferInput{
					Destination: pl.dest,
					AmountRaw:   pl.amount,
				})
			}
			rev, rErr = svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:       src.ID,
				Operation:      "solana.batchNativeTransfer",
				BatchTransfers: legs,
			})
		}
		if rErr != nil {
			for _, pl := range chunk {
				out.Items[pl.itemIdx].Status = "failed"
				out.Items[pl.itemIdx].Message = rErr.Error()
			}
			continue
		}
		if !rev.SimulationOK {
			msg := nonEmpty(rev.SimulationError, "simulation failed")
			for _, pl := range chunk {
				out.Items[pl.itemIdx].Status = "failed"
				out.Items[pl.itemIdx].Message = msg
			}
			continue
		}
		preparedChunks = append(preparedChunks, preparedDisperseChunk{chunk: chunk, rev: rev})
		manifestItems = append(manifestItems, custody.BatchManifestItem{
			WalletID:  src.ID,
			ReviewID:  rev.ID,
			Operation: rev.Operation,
			TxDigest:  rev.TxDigest,
		})
	}
	if len(preparedChunks) == 0 {
		return "batch-disperse", nil, nil, out, nil
	}
	srcID := src.ID
	execFn := func(execCtx context.Context) (any, error) {
		for _, pc := range preparedChunks {
			led, err := s.confirmed(execCtx, svc, srcID, pc.rev.ID, "batch-disperse", nil)
			status, message := batchStatus(err)
			for _, pl := range pc.chunk {
				item := &out.Items[pl.itemIdx]
				item.Status, item.Message, item.TxSignature = status, message, led.TxSignature
				if err == nil {
					out.ExecutedCount++
				}
			}
			if status == "pending" {
				break
			}
		}
		return out, nil
	}
	return "batch-disperse", manifestItems, execFn, out, nil
}

func (s *Service) RunBatchConsolidate(ctx context.Context, req BatchConsolidateRequest) (BatchConsolidateResponse, error) {
	return runBatch(ctx, req, s.PrepareBatchConsolidate)
}

func (s *Service) PrepareBatchConsolidate(ctx context.Context, req BatchConsolidateRequest) (string, []custody.BatchManifestItem, func(context.Context) (any, error), BatchConsolidateResponse, error) {
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return "", nil, nil, BatchConsolidateResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := listWallets(ctx, svc)
	if err != nil {
		return "", nil, nil, BatchConsolidateResponse{}, err
	}
	dest, err := destination(req.DestinationVault, allWallets)
	if err != nil {
		return "", nil, nil, BatchConsolidateResponse{}, err
	}
	destID, destAddr := dest.ID, dest.PublicKey
	reserve := uint64(5_000_000) // default keep 0.005 SOL
	if strings.TrimSpace(req.KeepReserveSol) != "" {
		v, pErr := custody.ParseHumanSOLToLamports(req.KeepReserveSol)
		if pErr != nil {
			return "", nil, nil, BatchConsolidateResponse{}, fmt.Errorf("invalid keepReserveSol: %w", pErr)
		}
		reserve = v
	}

	sources, err := s.ResolveTargetWallets(ctx, req.ClusterID, req.SourceWalletIDs, allWallets)
	if err != nil {
		return "", nil, nil, BatchConsolidateResponse{}, err
	}
	if !req.DryRun {
		if s.Stopped(ctx) {
			return "", nil, nil, BatchConsolidateResponse{}, tradeexec.ErrGlobalKillSwitchActive
		}
		for _, w := range sources {
			if !batchSource(w) || w.ID == destID || w.PublicKey == destAddr {
				continue
			}
			if err := s.CheckMainnetCustodyAllowed(ctx, svc, w.ID); err != nil {
				return "", nil, nil, BatchConsolidateResponse{}, err
			}
		}
	}

	out := BatchConsolidateResponse{
		DryRun:             req.DryRun,
		DestinationAddress: destAddr,
		Items:              make([]BatchTransferItem, 0, len(sources)),
	}
	type preparedTokenSweep struct {
		label string
		rev   custody.WalletReview
	}
	type preparedWalletConsolidate struct {
		itemIdx     int
		walletID    string
		tokenSweeps []preparedTokenSweep
		solRev      *custody.WalletReview
		prepErrs    []string
	}
	preparedWallets := make([]preparedWalletConsolidate, 0, len(sources))
	manifestItems := make([]custody.BatchManifestItem, 0, len(sources))
	var totalLam uint64
	for _, w := range sources {
		if !batchSource(w) || w.ID == destID || w.PublicKey == destAddr {
			continue
		}
		if dest.ID != "" && !custody.SameWalletNetwork(w, dest) {
			return "", nil, nil, BatchConsolidateResponse{}, networkMismatch
		}
		bal, bErr := VerifiedBalance(ctx, svc, w)
		if bErr != nil {
			out.Items = append(out.Items, BatchTransferItem{
				WalletID:   w.ID,
				WalletName: w.Name,
				Address:    w.PublicKey,
				Status:     "skipped",
				Message:    bErr.Error(),
			})
			continue
		}

		var tokensToSweep []custody.TokenBalance
		if req.IncludeTokens || strings.TrimSpace(req.TokenMint) != "" {
			filterMint := strings.TrimSpace(req.TokenMint)
			for _, tok := range bal.Tokens {
				if tok.AmountRaw == 0 {
					continue
				}
				if filterMint != "" && tok.Mint != filterMint {
					continue
				}
				tokensToSweep = append(tokensToSweep, tok)
			}
		}
		// Preview and dispatch use the same conservative fee and account-rent budget.
		const perTokenFeeAndRent uint64 = 2054280
		budget := max(reserve, w.Policy.MinReserveLamports)
		fees := uint64(len(tokensToSweep)) * perTokenFeeAndRent
		if spendable(bal.Lamports, budget, 0) < fees {
			tokensToSweep = nil
		}
		sweep := spendable(bal.Lamports, budget, fees+5000)
		item := BatchTransferItem{
			WalletID:       w.ID,
			WalletName:     w.Name,
			Address:        w.PublicKey,
			CurrentSol:     custody.FormatLamportsToSOL(bal.Lamports),
			AmountLamports: fmt.Sprintf("%d", sweep),
			AmountSol:      custody.FormatLamportsToSOL(sweep),
		}
		if sweep == 0 && len(tokensToSweep) == 0 {
			item.Status = "skipped"
			item.Message = "Balance at or below reserve"
			out.Items = append(out.Items, item)
			continue
		}
		if sweep > ^uint64(0)-totalLam {
			return "", nil, nil, BatchConsolidateResponse{}, errors.New("consolidation amount overflow")
		}
		totalLam += sweep
		if req.DryRun {
			item.Status = "planned"
			if len(tokensToSweep) > 0 {
				item.Message = fmt.Sprintf("Ready to consolidate %s SOL + %d token(s)", item.AmountSol, len(tokensToSweep))
			} else {
				item.Message = fmt.Sprintf("Ready to consolidate %s SOL", item.AmountSol)
			}
			out.Items = append(out.Items, item)
			continue
		}
		itemIdx := len(out.Items)
		out.Items = append(out.Items, item)
		pw := preparedWalletConsolidate{
			itemIdx:  itemIdx,
			walletID: w.ID,
		}
		// 1. Prepare SPL/Token-2022 consolidation reviews up front so the batch manifest covers every leg.
		for _, tok := range tokensToSweep {
			label := nonEmpty(tok.Symbol, tok.Mint[:min(6, len(tok.Mint))])
			tRev, trErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:      w.ID,
				Operation:     "solana.splTransferChecked",
				Destination:   destAddr,
				Mint:          tok.Mint,
				TokenProgram:  tok.TokenProgram,
				Decimals:      tok.Decimals,
				AmountRaw:     tok.AmountRaw,
				CreateDestATA: true,
			})
			if trErr != nil {
				pw.prepErrs = append(pw.prepErrs, fmt.Sprintf("%s: %v", label, trErr))
				continue
			}
			if !tRev.SimulationOK {
				pw.prepErrs = append(pw.prepErrs, fmt.Sprintf("%s: %s", label, nonEmpty(tRev.SimulationError, "simulation failed")))
				continue
			}
			pw.tokenSweeps = append(pw.tokenSweeps, preparedTokenSweep{label: label, rev: tRev})
			manifestItems = append(manifestItems, custody.BatchManifestItem{
				WalletID:  w.ID,
				ReviewID:  tRev.ID,
				Operation: tRev.Operation,
				TxDigest:  tRev.TxDigest,
			})
		}
		if sweep > 0 {
			rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:    w.ID,
				Operation:   "solana.nativeTransfer",
				Destination: destAddr,
				AmountRaw:   sweep,
			})
			if rErr != nil {
				pw.prepErrs = append(pw.prepErrs, "SOL: "+rErr.Error())
			} else if !rev.SimulationOK {
				pw.prepErrs = append(pw.prepErrs, "SOL: "+nonEmpty(rev.SimulationError, "simulation failed"))
			} else {
				revCopy := rev
				pw.solRev = &revCopy
				manifestItems = append(manifestItems, custody.BatchManifestItem{
					WalletID:  w.ID,
					ReviewID:  rev.ID,
					Operation: rev.Operation,
					TxDigest:  rev.TxDigest,
				})
			}
		}
		if len(pw.tokenSweeps) == 0 && pw.solRev == nil {
			out.Items[itemIdx].Status = "failed"
			out.Items[itemIdx].Message = nonEmpty(strings.Join(pw.prepErrs, "; "), "consolidation failed")
			continue
		}
		preparedWallets = append(preparedWallets, pw)
	}
	out.TotalLamports = fmt.Sprintf("%d", totalLam)
	out.TotalSol = custody.FormatLamportsToSOL(totalLam)

	if req.DryRun || len(manifestItems) == 0 {
		return "batch-consolidate", nil, nil, out, nil
	}
	execFn := func(execCtx context.Context) (any, error) {
		for _, pw := range preparedWallets {
			item := &out.Items[pw.itemIdx]
			var (
				didAny  bool
				lastSig string
				errMsgs = append([]string(nil), pw.prepErrs...)
			)
			for _, ts := range pw.tokenSweeps {
				tLed, teErr := s.confirmed(execCtx, svc, pw.walletID, ts.rev.ID, "batch-consolidate", nil)
				if teErr != nil {
					if errors.Is(teErr, custody.ErrAmbiguousState) {
						item.Status, item.Message = batchStatus(teErr)
						item.TxSignature = tLed.TxSignature
						return out, nil
					}
					errMsgs = append(errMsgs, fmt.Sprintf("%s: %v", ts.label, teErr))
					continue
				}
				didAny = true
				out.TokensConsolidated++
				lastSig = tLed.TxSignature
			}
			if pw.solRev != nil {
				if led, eErr := s.confirmed(execCtx, svc, pw.walletID, pw.solRev.ID, "batch-consolidate", nil); eErr != nil {
					if errors.Is(eErr, custody.ErrAmbiguousState) {
						item.Status, item.Message = batchStatus(eErr)
						item.TxSignature = led.TxSignature
						return out, nil
					}
					errMsgs = append(errMsgs, "SOL: "+eErr.Error())
				} else {
					didAny = true
					lastSig = led.TxSignature
				}
			}
			if didAny {
				item.Status = "executed"
				item.TxSignature = lastSig
				if len(errMsgs) > 0 {
					item.Message = "Partial consolidation (" + strings.Join(errMsgs, "; ") + ")"
				}
				out.ExecutedCount++
			} else {
				item.Status = "failed"
				item.Message = nonEmpty(strings.Join(errMsgs, "; "), "consolidation failed")
			}
		}
		return out, nil
	}
	return "batch-consolidate", manifestItems, execFn, out, nil
}

// ScanReclaimRent scans wallets (or an entire Cluster) for 0-balance SPL/Token-2022 accounts and optional dust
// to calculate exact reclaimable SOL rent (~0.00203928 SOL per closed token account).
func (s *Service) ScanReclaimRent(ctx context.Context, req RentReclaimRequest) (RentReclaimResponse, error) {
	return runBatch(ctx, req, s.PrepareReclaimRent)
}

var devnetWENSATProtectedCoreMint = func() string {
	m, _ := onchain.WENMiningMintPDA(onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID)
	return m
}()

func (s *Service) PrepareReclaimRent(ctx context.Context, req RentReclaimRequest) (string, []custody.BatchManifestItem, func(context.Context) (any, error), RentReclaimResponse, error) {
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return "", nil, nil, RentReclaimResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := listWallets(ctx, svc)
	if err != nil {
		return "", nil, nil, RentReclaimResponse{}, err
	}
	targets, err := s.ResolveTargetWallets(ctx, req.ClusterID, req.WalletIDs, allWallets)
	if err != nil {
		return "", nil, nil, RentReclaimResponse{}, err
	}
	if req.Execute {
		if s.Stopped(ctx) {
			return "", nil, nil, RentReclaimResponse{}, tradeexec.ErrGlobalKillSwitchActive
		}
		for _, w := range targets {
			if !batchSource(w) {
				continue
			}
			if err := s.CheckMainnetCustodyAllowed(ctx, svc, w.ID); err != nil {
				return "", nil, nil, RentReclaimResponse{}, err
			}
		}
	}

	destAddr := ""
	if raw := strings.TrimSpace(req.DestinationVault); raw != "" {
		dest, err := destination(raw, allWallets)
		if err != nil {
			return "", nil, nil, RentReclaimResponse{}, err
		}
		for _, w := range targets {
			if batchSource(w) && dest.ID != "" && !custody.SameWalletNetwork(w, dest) {
				return "", nil, nil, RentReclaimResponse{}, networkMismatch
			}
		}
		destAddr = dest.PublicKey
	}
	out := RentReclaimResponse{
		Executed:           req.Execute,
		DestinationAddress: destAddr,
		Items:              make([]RentReclaimAccountItem, 0),
	}
	type preparedReclaimOp struct {
		walletID string
		rev      custody.WalletReview
		itemIdxs []int
		isDust   bool
	}
	preparedOps := make([]preparedReclaimOp, 0)
	manifestItems := make([]custody.BatchManifestItem, 0)

	var totalRent uint64
	for _, w := range targets {
		if !batchSource(w) {
			continue
		}
		out.ScannedWallets++
		// Fetch ALL token accounts including 0-balance ATAs (FetchBalance strips 0-balance accounts).
		closableToks, bErr := svc.FetchClosableTokenAccounts(ctx, w.ID)
		if bErr != nil {
			continue
		}
		if req.IncludeDust && len(closableToks) > 0 {
			if tokEng, tErr := s.Tokens(); tErr == nil && tokEng != nil {
				enriched := tokEng.EnrichBalance(ctx, custody.BalanceResult{
					WalletID:  w.ID,
					PublicKey: w.PublicKey,
					Cluster:   w.RPC.Cluster,
					Tokens:    closableToks,
				}, s.AccountReader(svc, w.ID))
				closableToks = enriched.Tokens
			}
		}
		type emptyCloseTarget struct {
			itemIdx      int
			mint         string
			tokenProgram string
		}
		type dustBurnTarget struct {
			itemIdx      int
			mint         string
			amountRaw    uint64
			decimals     uint8
			tokenProgram string
			valueUSD     float64
		}
		emptyForWallet := make([]emptyCloseTarget, 0)
		dustForWallet := make([]dustBurnTarget, 0)
		confirmBurnSet := make(map[string]bool, len(req.ConfirmBurnMints))
		for _, m := range req.ConfirmBurnMints {
			if clean := strings.TrimSpace(m); clean != "" {
				confirmBurnSet[clean] = true
			}
		}
		for _, tok := range closableToks {
			isEmpty := tok.AmountRaw == 0
			isProtectedMint := tok.Mint == onchain.SOL ||
				tok.Mint == onchain.USDC ||
				tok.Mint == onchain.USDT ||
				tok.Mint == onchain.JitoSOLMainnetMint ||
				tok.Mint == onchain.MarinadeMSOLMainnetMint ||
				tok.Mint == onchain.FcodStakingDevnetMint ||
				tok.Mint == onchain.WENMiningMainnetBTCMint ||
				tok.Mint == onchain.WENMiningDevnetBTCMint ||
				tok.Mint == onchain.WENMiningDevnetQABTCMint ||
				tok.Mint == onchain.WENMiningDevnetQAMint ||
				(devnetWENSATProtectedCoreMint != "" && tok.Mint == devnetWENSATProtectedCoreMint)
			isPricedDust := tok.ValueUSD > 0 && tok.ValueUSD < 0.01
			isExplicitBurn := confirmBurnSet[tok.Mint]
			// Fail-closed: never auto-burn an unpriced token (ValueUSD == 0) unless explicitly listed in ConfirmBurnMints.
			isDust := !isEmpty && req.IncludeDust && !isProtectedMint && (isPricedDust || isExplicitBurn)
			if !isEmpty && !isDust {
				continue
			}
			kind := "empty_ata"
			if isDust {
				kind = "dust_token"
			}
			totalRent += solanaTokenAccountRentLamports
			item := RentReclaimAccountItem{
				WalletID:     w.ID,
				WalletName:   w.Name,
				Mint:         tok.Mint,
				Symbol:       nonEmpty(tok.Symbol, tok.Mint[:min(6, len(tok.Mint))]),
				TokenProgram: nonEmpty(tok.TokenProgram, "spl-token"),
				BalanceHuman: nonEmpty(tok.AmountHuman, "0"),
				Kind:         kind,
				RentLamports: fmt.Sprintf("%d", solanaTokenAccountRentLamports),
				RentSol:      custody.FormatLamportsToSOL(solanaTokenAccountRentLamports),
				Status:       "planned",
			}
			idx := len(out.Items)
			out.Items = append(out.Items, item)
			if req.Execute && isEmpty {
				emptyForWallet = append(emptyForWallet, emptyCloseTarget{
					itemIdx:      idx,
					mint:         tok.Mint,
					tokenProgram: tok.TokenProgram,
				})
			} else if req.Execute && isDust {
				dustForWallet = append(dustForWallet, dustBurnTarget{
					itemIdx:      idx,
					mint:         tok.Mint,
					amountRaw:    tok.AmountRaw,
					decimals:     tok.Decimals,
					tokenProgram: tok.TokenProgram,
					valueUSD:     tok.ValueUSD,
				})
			}
		}
		if req.Execute && len(emptyForWallet) > 0 {
			const maxCloseBatch = 16
			for start := 0; start < len(emptyForWallet); start += maxCloseBatch {
				end := start + maxCloseBatch
				if end > len(emptyForWallet) {
					end = len(emptyForWallet)
				}
				chunk := emptyForWallet[start:end]
				var (
					rev  custody.WalletReview
					rErr error
				)
				if len(chunk) == 1 {
					rev, rErr = svc.PrepareReview(ctx, custody.PrepareReviewRequest{
						WalletID:     w.ID,
						Operation:    "solana.closeTokenAccount",
						Mint:         chunk[0].mint,
						TokenProgram: chunk[0].tokenProgram,
						Destination:  destAddr,
					})
				} else {
					closeLegs := make([]custody.BatchCloseInput, 0, len(chunk))
					for _, ec := range chunk {
						closeLegs = append(closeLegs, custody.BatchCloseInput{
							Mint:         ec.mint,
							TokenProgram: ec.tokenProgram,
						})
					}
					rev, rErr = svc.PrepareReview(ctx, custody.PrepareReviewRequest{
						WalletID:           w.ID,
						Operation:          "solana.batchCloseTokenAccount",
						Destination:        destAddr,
						BatchCloseAccounts: closeLegs,
					})
				}
				if rErr != nil {
					for _, ec := range chunk {
						out.Items[ec.itemIdx].Status = "failed"
						out.Items[ec.itemIdx].Message = rErr.Error()
					}
					continue
				}
				if !rev.SimulationOK {
					msg := nonEmpty(rev.SimulationError, "simulation failed")
					for _, ec := range chunk {
						out.Items[ec.itemIdx].Status = "failed"
						out.Items[ec.itemIdx].Message = msg
					}
					continue
				}
				idxs := make([]int, 0, len(chunk))
				for _, ec := range chunk {
					idxs = append(idxs, ec.itemIdx)
				}
				preparedOps = append(preparedOps, preparedReclaimOp{walletID: w.ID, rev: rev, itemIdxs: idxs, isDust: false})
				manifestItems = append(manifestItems, custody.BatchManifestItem{
					WalletID:  w.ID,
					ReviewID:  rev.ID,
					Operation: rev.Operation,
					TxDigest:  rev.TxDigest,
				})
			}
		}
		if req.Execute && len(dustForWallet) > 0 {
			const maxBurnBatch = 8
			for start := 0; start < len(dustForWallet); start += maxBurnBatch {
				end := start + maxBurnBatch
				if end > len(dustForWallet) {
					end = len(dustForWallet)
				}
				chunk := dustForWallet[start:end]
				burnLegs := make([]custody.BatchBurnCloseInput, 0, len(chunk))
				var totalDustUSD float64
				for _, dc := range chunk {
					if dc.valueUSD > 0 {
						totalDustUSD += dc.valueUSD
					}
					burnLegs = append(burnLegs, custody.BatchBurnCloseInput{
						Mint:         dc.mint,
						AmountRaw:    dc.amountRaw,
						Decimals:     dc.decimals,
						TokenProgram: dc.tokenProgram,
					})
				}
				rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
					WalletID:               w.ID,
					Operation:              "solana.burnAndCloseTokenAccount",
					Destination:            destAddr,
					EstimatedUSD:           totalDustUSD,
					BatchBurnCloseAccounts: burnLegs,
				})
				if rErr != nil {
					for _, dc := range chunk {
						out.Items[dc.itemIdx].Status = "failed"
						out.Items[dc.itemIdx].Message = rErr.Error()
					}
					continue
				}
				if !rev.SimulationOK {
					msg := nonEmpty(rev.SimulationError, "simulation failed")
					for _, dc := range chunk {
						out.Items[dc.itemIdx].Status = "failed"
						out.Items[dc.itemIdx].Message = msg
					}
					continue
				}
				idxs := make([]int, 0, len(chunk))
				for _, dc := range chunk {
					idxs = append(idxs, dc.itemIdx)
				}
				preparedOps = append(preparedOps, preparedReclaimOp{walletID: w.ID, rev: rev, itemIdxs: idxs, isDust: true})
				manifestItems = append(manifestItems, custody.BatchManifestItem{
					WalletID:  w.ID,
					ReviewID:  rev.ID,
					Operation: rev.Operation,
					TxDigest:  rev.TxDigest,
				})
			}
		}
	}
	out.ReclaimableAccounts = len(out.Items)
	out.TotalRentLamports = fmt.Sprintf("%d", totalRent)
	out.TotalRentSol = custody.FormatLamportsToSOL(totalRent)
	if !req.Execute || len(manifestItems) == 0 {
		return "rent-reclaim", nil, nil, out, nil
	}
	execFn := func(execCtx context.Context) (any, error) {
		for _, op := range preparedOps {
			led, err := s.confirmed(execCtx, svc, op.walletID, op.rev.ID, "rent-reclaim", nil)
			status, message := batchStatus(err)
			if err == nil && op.isDust {
				message = "Burned dust & reclaimed rent"
			}
			for _, idx := range op.itemIdxs {
				item := &out.Items[idx]
				item.Status, item.Message, item.TxSignature = status, message, led.TxSignature
				if err == nil {
					out.ClosedCount++
				}
			}
			if status == "pending" {
				break
			}
		}
		return out, nil
	}
	return "rent-reclaim", manifestItems, execFn, out, nil
}

type batchPreparation[Request, Response any] func(context.Context, Request) (string, []custody.BatchManifestItem, func(context.Context) (any, error), Response, error)

// BindBatch captures the same typed request reviewed by Core for signer preparation.
func BindBatch[Request, Response any](req Request, prepare batchPreparation[Request, Response]) tradeexec.ManifestPreparation {
	return func(ctx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
		return prepare(ctx, req)
	}
}

func runBatch[Request, Response any](ctx context.Context, req Request, prepare batchPreparation[Request, Response]) (Response, error) {
	_, _, execute, preview, err := prepare(ctx, req)
	if err != nil || execute == nil {
		return preview, err
	}
	result, err := execute(ctx)
	if err != nil {
		var zero Response
		return zero, err
	}
	return result.(Response), nil
}
