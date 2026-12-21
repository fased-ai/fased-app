package wallets

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func (s *Service) ManualReview(ctx context.Context, svc custody.Backend, id string, in custody.PrepareReviewRequest, price func(context.Context) float64) (custody.WalletReview, error) {
	if in.IsBotOrAuto || in.AgentID != "" || in.SkillGrantID != "" {
		return custody.WalletReview{}, fmt.Errorf("%w: manual wallet reviews cannot request automation grants", custody.ErrPolicyDenied)
	}
	w, err := lookupWallet(ctx, svc, id)
	if err != nil {
		return custody.WalletReview{}, err
	}
	if w.Role == custody.RoleWatch || w.Custody == custody.CustodyWatch {
		return custody.WalletReview{}, custody.ErrRoleDenied
	}
	if err = s.checkNetwork(w); err != nil {
		return custody.WalletReview{}, err
	}
	in.WalletID = w.ID
	in.PanicEvacuate = false
	in.AllowBridgeDeposit = false
	in.RawUnsignedTxBase64 = ""
	var amount uint64
	switch strings.TrimSpace(in.Operation) {
	case "", "solana.nativeTransfer":
		amount = in.AmountRaw
	case "solana.batchNativeTransfer":
		for _, leg := range in.BatchTransfers {
			if leg.AmountRaw > ^uint64(0)-amount {
				return custody.WalletReview{}, errors.New("transfer amount overflow")
			}
			amount += leg.AmountRaw
		}
	}
	if amount > 0 && price != nil {
		if px := price(ctx); px > 0 {
			in.EstimatedUSD = max(in.EstimatedUSD, float64(amount)/1e9*px)
		}
	}
	return svc.PrepareReview(ctx, in)
}

func (s *Service) ExecutionReview(ctx context.Context, svc custody.Backend, id, review string) (custody.WalletReview, bool, error) {
	rev, err := svc.GetReview(ctx, id, review)
	if err != nil {
		return rev, false, err
	}
	w, err := lookupWallet(ctx, svc, id)
	if err != nil {
		return custody.WalletReview{}, false, err
	}
	if rev.WalletID != w.ID || rev.ID != review || rev.GenesisHash != w.RPC.GenesisHash || rev.Role != w.Role || rev.Custody != w.Custody || rev.PolicyHash != w.Policy.PolicyHash {
		return custody.WalletReview{}, false, custody.ErrPolicyConflict
	}
	if err = s.checkNetwork(w); err != nil {
		return custody.WalletReview{}, false, err
	}
	return rev, custody.AllowInteractiveAutoExecution(w, rev, "owner"), nil
}

// Resolve the selector once and check the stop again after signer I/O.
func (s *Service) dispatchSource(ctx context.Context, svc custody.Backend, id, mode, actor string) (string, error) {
	if s.Stopped(ctx) {
		return "", tradeexec.ErrGlobalKillSwitchActive
	}
	w, err := lookupWallet(ctx, svc, id)
	if err != nil {
		return "", err
	}
	if w.Custody != mode || w.Role == custody.RoleWatch || w.Role == custody.RoleVault && actor != "owner" && actor != "batch-disperse" {
		return "", custody.ErrRoleDenied
	}
	if w.Policy.Archived || w.Policy.Frozen {
		return "", custody.ErrPolicyDenied
	}
	if err = s.checkNetwork(w); err != nil {
		return "", err
	}
	if s.Stopped(ctx) {
		return "", tradeexec.ErrGlobalKillSwitchActive
	}
	return w.ID, ctx.Err()
}

func (s *Service) Execute(ctx context.Context, svc custody.Backend, id, review, actor string) (custody.LedgerEntry, error) {
	id, err := s.dispatchSource(ctx, svc, id, custody.CustodyNativeSigner, actor)
	if err != nil {
		return custody.LedgerEntry{}, err
	}
	defer s.Invalidate("")
	return svc.ExecuteNativeReview(ctx, id, review, actor)
}

func (s *Service) Hardware(ctx context.Context, svc custody.Backend, id, review, signature string) (custody.LedgerEntry, error) {
	id, err := s.dispatchSource(ctx, svc, id, custody.CustodyHardware, "owner")
	if err != nil {
		return custody.LedgerEntry{}, err
	}
	defer s.Invalidate("")
	return svc.SubmitHardwareSignedReview(ctx, id, review, signature, "hardware-device")
}

func (s *Service) SignTypedData(ctx context.Context, svc custody.Backend, id string, req custody.EVMSignTypedDataRequest) (custody.EVMSignedTypedData, error) {
	if s.Stopped(ctx) {
		return custody.EVMSignedTypedData{}, tradeexec.ErrGlobalKillSwitchActive
	}
	w, err := lookupEVM(ctx, svc, id)
	if err != nil {
		return custody.EVMSignedTypedData{}, err
	}
	if w.Policy.Frozen || w.Policy.Archived {
		return custody.EVMSignedTypedData{}, custody.ErrPolicyDenied
	}
	if !tradeaccounts.TradingEVMWallet(w) {
		return custody.EVMSignedTypedData{}, custody.ErrRoleDenied
	}
	if s.Stopped(ctx) {
		return custody.EVMSignedTypedData{}, tradeexec.ErrGlobalKillSwitchActive
	}
	return svc.SignEVMTypedData(ctx, w.ID, req, "owner")
}

func (s *Service) SweepPlan(ctx context.Context, svc custody.Backend, id string) (custody.SweepPlan, error) {
	plan, err := svc.PlanWalletSweep(ctx, id)
	if err == nil && plan.Eligible && (plan.WalletID != id || plan.Destination == "") {
		return custody.SweepPlan{}, custody.ErrPolicyDenied
	}
	return plan, err
}

func sweepLegs(plan custody.SweepPlan, auto bool) []custody.PrepareReviewRequest {
	var legs []custody.PrepareReviewRequest
	if plan.SweepLamports > 0 {
		legs = append(legs, custody.PrepareReviewRequest{WalletID: plan.WalletID, Operation: "solana.nativeTransfer", Destination: plan.Destination, AmountRaw: plan.SweepLamports, IsBotOrAuto: auto})
	}
	for _, tok := range plan.TokenSweeps {
		if tok.AmountRaw == 0 {
			continue
		}
		legs = append(legs, custody.PrepareReviewRequest{WalletID: plan.WalletID, Operation: "solana.splTransferChecked", Destination: plan.Destination, Mint: tok.Mint, TokenProgram: tok.TokenProgram, Decimals: tok.Decimals, AmountRaw: tok.AmountRaw, CreateDestATA: true, IsBotOrAuto: auto})
	}
	return legs
}

func (s *Service) PrepareSweep(ctx context.Context, svc custody.Backend, id string) (custody.SweepPlan, []custody.WalletReview, error) {
	plan, err := s.SweepPlan(ctx, svc, id)
	if err != nil {
		return plan, nil, err
	}
	if !plan.Eligible {
		return plan, nil, errors.New(nonEmpty(plan.Reason, "Wallet is not eligible for sweep"))
	}
	if err = s.CheckMainnetCustodyAllowed(ctx, svc, id); err != nil {
		return plan, nil, err
	}
	var reviews []custody.WalletReview
	for _, in := range sweepLegs(plan, false) {
		rev, err := svc.PrepareReview(ctx, in)
		if err != nil {
			return plan, nil, err
		}
		reviews = append(reviews, rev)
	}
	if len(reviews) == 0 {
		return plan, nil, errors.New("no eligible transfers")
	}
	return plan, reviews, nil
}

func (s *Service) PlanTaskSweep(ctx context.Context, id string) (custody.SweepPlan, error) {
	svc, err := s.Backend()
	if err != nil {
		return custody.SweepPlan{}, err
	}
	if err = s.CheckMainnetCustodyAllowed(ctx, svc, id); err != nil {
		return custody.SweepPlan{}, err
	}
	return s.SweepPlan(ctx, svc, id)
}

func (s *Service) RunSweep(ctx context.Context, plan custody.SweepPlan, task string) ([]string, error) {
	var sent []string
	if !plan.Eligible || strings.TrimSpace(task) == "" {
		return nil, custody.ErrPolicyDenied
	}
	svc, err := s.Backend()
	if err != nil {
		return nil, err
	}
	current, err := s.SweepPlan(ctx, svc, plan.WalletID)
	if err != nil {
		return nil, err
	}
	if !current.Eligible || current.Destination != plan.Destination || current.SweepLamports != plan.SweepLamports || !slices.Equal(current.TokenSweeps, plan.TokenSweeps) {
		return nil, custody.ErrPolicyConflict
	}
	legs := sweepLegs(current, true)
	for i, in := range legs {
		rev, err := svc.PrepareReview(ctx, in)
		if err != nil {
			return sent, err
		}
		if !rev.SimulationOK {
			return sent, errors.New(nonEmpty(rev.SimulationError, "sweep simulation failed"))
		}
		entry, err := s.Execute(ctx, svc, in.WalletID, rev.ID, "task:"+task)
		if entry.ID != "" {
			sent = append(sent, nonEmpty(entry.TxSignature, entry.ID))
		}
		if err != nil {
			return sent, err
		}
		if i+1 < len(legs) {
			entry = waitCustodyLedgerTerminal(ctx, svc, in.WalletID, entry, 20*time.Second)
		}
		if entry.State == custody.LedgerFailed {
			return sent, errors.New("sweep transaction failed")
		}
		if i+1 < len(legs) && entry.State != custody.LedgerConfirmed {
			return sent, custody.ErrAmbiguousState
		}
	}
	return sent, nil
}
