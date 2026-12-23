package wallets

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func (s *Service) ManualReview(ctx context.Context, svc custody.Backend, id string, in custody.PrepareReviewRequest) (custody.WalletReview, error) {
	if in.IsBotOrAuto || in.AgentID != "" || in.SkillGrantID != "" {
		return custody.WalletReview{}, fmt.Errorf("%w: manual wallet reviews cannot request automation grants", custody.ErrPolicyDenied)
	}
	w, err := Lookup(ctx, svc, id)
	if err != nil {
		return custody.WalletReview{}, err
	}
	if err = transferSource(w, true); err != nil {
		return custody.WalletReview{}, err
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
	if amount > 0 {
		if px := s.SOLPriceUSD(ctx); px > 0 {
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
	w, err := Lookup(ctx, svc, id)
	if err != nil {
		return custody.WalletReview{}, false, err
	}
	if err = transferSource(w, true); err != nil {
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

// Recheck authority after preparation. Only custody may sign or broadcast.
func (s *Service) dispatch(ctx context.Context, svc custody.Backend, id, review, actor string, hardware *string, grant func(context.Context) error) (custody.LedgerEntry, error) {
	var entry custody.LedgerEntry
	if s.Stopped(ctx) {
		return entry, tradeexec.ErrGlobalKillSwitchActive
	}
	w, err := Lookup(ctx, svc, id)
	if err != nil {
		return entry, err
	}
	if (hardware != nil) != (w.Custody == custody.CustodyHardware) {
		return entry, custody.ErrRoleDenied
	}
	if err = transferSource(w, actor == "owner" || actor == "batch-disperse"); err != nil {
		return entry, err
	}
	if err = s.checkNetwork(w); err != nil {
		return entry, err
	}
	if grant != nil {
		if err = grant(ctx); err != nil {
			return entry, err
		}
	}
	if s.Stopped(ctx) {
		return entry, tradeexec.ErrGlobalKillSwitchActive
	}
	if err = ctx.Err(); err != nil {
		return entry, err
	}
	defer s.Invalidate("")
	if hardware != nil {
		entry, err = svc.SubmitHardwareSignedReview(ctx, w.ID, review, *hardware, "hardware-device")
	} else {
		entry, err = svc.ExecuteNativeReview(ctx, w.ID, review, actor)
	}
	if err != nil && entry.ID == "" {
		return custody.LedgerEntry{}, err
	}
	if entry.ID == "" || entry.WalletID != w.ID || review == "" || entry.ReviewID != review || entry.Cluster != w.RPC.Cluster || entry.PolicyHash != w.Policy.PolicyHash || entry.TxSignature == "" {
		return custody.LedgerEntry{}, custody.ErrAmbiguousState
	}
	if err == nil && entry.State != custody.LedgerConfirmed && entry.State != custody.LedgerBroadcast {
		err = custody.ErrAmbiguousState
	}
	return entry, err
}

// SubmitManual cannot impersonate a task or a manifest-bound batch.
func (s *Service) SubmitManual(ctx context.Context, svc custody.Backend, id, review string, hardware *string) (custody.LedgerEntry, error) {
	if strings.TrimSpace(review) == "" || hardware != nil && strings.TrimSpace(*hardware) == "" {
		return custody.LedgerEntry{}, custody.ErrPolicyDenied
	}
	return s.dispatch(ctx, svc, id, review, "owner", hardware, nil)
}

// Read the original signature only. A pending transaction cannot fund a later leg.
func (s *Service) confirmed(ctx context.Context, svc custody.Backend, id, review, actor string, grant func(context.Context) error) (custody.LedgerEntry, error) {
	entry, err := s.dispatch(ctx, svc, id, review, actor, nil, grant)
	if err != nil {
		if entry.ID != "" && entry.State != custody.LedgerFailed {
			return entry, errors.Join(custody.ErrAmbiguousState, err)
		}
		return entry, err
	}
	if entry.State == custody.LedgerBroadcast {
		entry = waitCustodyLedgerTerminal(ctx, svc, entry.WalletID, entry, 0)
		s.Invalidate("")
	}
	switch entry.State {
	case custody.LedgerConfirmed:
		return entry, nil
	case custody.LedgerFailed:
		return entry, errors.New("transfer failed")
	default:
		return entry, custody.ErrAmbiguousState
	}
}

func (s *Service) Reconcile(ctx context.Context, svc custody.Backend, id, ledger string, loaded func() *trade.Service) (custody.LedgerEntry, error) {
	entry, err := svc.ReconcileLedgerEntry(ctx, id, ledger)
	if err != nil {
		return custody.LedgerEntry{}, err
	}
	if id == "" || ledger == "" || entry.ID != ledger || entry.WalletID != id {
		return custody.LedgerEntry{}, custody.ErrAmbiguousState
	}
	s.Invalidate("")
	if ts := loaded(); ts != nil {
		err = tradeexec.ReconcileWalletEntry(ctx, ts, entry, svc.ListCachedWalletHistory)
	}
	return entry, err
}

func (s *Service) SignTypedData(ctx context.Context, svc custody.Backend, id string, req custody.EVMSignTypedDataRequest) (custody.EVMSignedTypedData, error) {
	if s.Stopped(ctx) {
		return custody.EVMSignedTypedData{}, tradeexec.ErrGlobalKillSwitchActive
	}
	w, err := LookupEVM(ctx, svc, id)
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

func (s *Service) RunSweep(ctx context.Context, plan custody.SweepPlan, task string, grant func(context.Context) error) ([]string, error) {
	var sent []string
	if grant == nil || !plan.Enabled || !plan.Eligible || strings.TrimSpace(task) == "" {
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
	if !current.Enabled || !current.Eligible || current.ReserveLamports != plan.ReserveLamports || current.Destination != plan.Destination || current.SweepLamports != plan.SweepLamports || !slices.Equal(current.TokenSweeps, plan.TokenSweeps) {
		return nil, custody.ErrPolicyConflict
	}
	legs := sweepLegs(current, true)
	if len(legs) == 0 {
		return nil, custody.ErrPolicyDenied
	}
	for _, in := range legs {
		rev, err := svc.PrepareReview(ctx, in)
		if err != nil {
			return sent, err
		}
		if !rev.SimulationOK {
			return sent, errors.New(nonEmpty(rev.SimulationError, "sweep simulation failed"))
		}
		entry, err := s.confirmed(ctx, svc, in.WalletID, rev.ID, "task:"+task, grant)
		if err != nil {
			return sent, err
		}
		sent = append(sent, entry.TxSignature)
	}
	return sent, nil
}

type PolicyChange struct {
	Policy             custody.WalletPolicy       `json:"policy"`
	Connections        *custody.WalletConnections `json:"connections,omitempty"`
	ConfirmLoosen      bool                       `json:"confirmLoosen"`
	ExpectedPolicyHash string                     `json:"expectedPolicyHash"`
}

// SettingsProof reserves archiving and starting a drain for their own commands.
// The existing Resume action clears draining with a bound owner proof.
func (p PolicyChange) SettingsProof(cur custody.WalletPublic) (string, error) {
	if p.Policy.Archived != cur.Policy.Archived || (p.Policy.Draining && !cur.Policy.Draining) {
		return "", fmt.Errorf("%w: use the wallet lifecycle command", custody.ErrPolicyDenied)
	}
	return custody.PolicyProof(cur, p.Policy, p.Connections), nil
}

func (p PolicyChange) Apply(ctx context.Context, svc custody.Backend, id string) (custody.WalletPublic, error) {
	if p.Connections != nil {
		return svc.UpdatePolicyAndConnections(ctx, id, p.Policy, *p.Connections, p.ConfirmLoosen, p.ExpectedPolicyHash, "owner")
	}
	return svc.UpdatePolicy(ctx, id, p.Policy, p.ConfirmLoosen, p.ExpectedPolicyHash, "owner")
}

type Lifecycle uint8

const (
	Drain Lifecycle = iota + 1
	Archive
	Reactivate
)

// Change builds the exact terms used by both step-up and the conditional write.
func (op Lifecycle) Change(cur custody.WalletPublic) (PolicyChange, bool) {
	p := PolicyChange{Policy: cur.Policy, ExpectedPolicyHash: cur.Policy.PolicyHash}
	switch op {
	case Drain:
		if cur.Role != custody.RoleMining || cur.Policy.Archived || cur.Policy.Draining {
			return PolicyChange{}, false
		}
		p.Policy.Draining = true
	case Archive:
		if cur.Policy.Archived {
			return PolicyChange{}, false
		}
		p.Policy.Archived = true
		p.Policy.Draining = false
	case Reactivate:
		if !cur.Policy.Archived && !cur.Policy.Draining {
			return PolicyChange{}, false
		}
		p.Policy.Archived = false
		p.Policy.Draining = false
		p.ConfirmLoosen = true
	default:
		return PolicyChange{}, false
	}
	return p, true
}
func SetLifecycle(ctx context.Context, svc custody.Backend, cur custody.WalletPublic, op Lifecycle) (custody.WalletPublic, error) {
	p, changed := op.Change(cur)
	if !changed {
		return cur, nil
	}
	return p.Apply(ctx, svc, cur.ID)
}

type EVMPolicyChange struct {
	Policy        custody.EVMPolicy `json:"policy"`
	ConfirmLoosen bool              `json:"confirmLoosen"`
}

// Prepare binds the update to the same wallet and policy used for owner authentication.
func (p EVMPolicyChange) Prepare(ctx context.Context, svc custody.Backend, id string) (string, string, func(context.Context) (custody.EVMWalletPublic, error), error) {
	cur, err := LookupEVM(ctx, svc, id)
	if err != nil {
		return "", "", nil, err
	}
	digest, err := custody.EVMPolicyProof(cur, p.Policy)
	if err != nil {
		return "", "", nil, err
	}
	return cur.ID, digest, func(auth context.Context) (custody.EVMWalletPublic, error) {
		return svc.UpdateEVMPolicy(auth, cur.ID, p.Policy, p.ConfirmLoosen || digest != "", "owner")
	}, nil
}
