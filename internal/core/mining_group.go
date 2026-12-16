package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func fixedTaskStrategy(id string, weights [5]uint16) string {
	id = strings.ReplaceAll(strings.ToLower(id), "_", "-")
	if canonical, ok := wenmining.BuiltInPresetWeights[id]; ok && canonical == weights {
		return id
	}
	return "custom"
}

// Only server-built, finite mining members can use the signer schedule grant.
// A general task, a client-supplied flag, or another member cannot confer it.
func validateMiningMember(ctx context.Context, m *wenmining.Engine, member tasks.Task) (bool, error) {
	a, c, b := member.Attachments, member.Constraints, member.ExecutionBinding
	if member.Tainted || member.GoalDomain != tasks.GoalMining || member.ApprovalPolicy != tasks.ApprovalAuto ||
		member.ExecMode != tasks.ExecStandalone || !strings.HasPrefix(member.SwarmGroupID, "mine_") ||
		b.Cluster != "devnet" || b.Venue != "wen_mining" || !strings.HasPrefix(b.WalletHandle, "@wallet:") ||
		c.MiningRoundLimit() == 0 || len(a.MiningWeights) != 5 || member.PolicyHash != tasks.ComputeTaskPolicyHash(member) {
		return false, errors.New("invalid bounded mining task")
	}
	strategy := a.StrategyID
	switch strategy {
	case "auto-claim", "auto-sweep", "yield-sweep":
		return false, errors.New("select a mining allocation")
	}
	saved, found := m.GetSavedStrategy(ctx, strategy)
	weights, err := miningTaskPlan(a, strategy, saved, found)
	if err != nil {
		return false, err
	}
	fixed := [5]uint16(a.MiningWeights)
	if weights != nil {
		strategy = fixedTaskStrategy(strategy, *weights)
	} else if len(saved.Rules) > 0 || saved.Buckets != fixed {
		return false, errors.New("review the saved fixed allocation")
	}
	if err := wenmining.ValidateFixedAllocation(c.MaxSpendLamports, fixed); err != nil {
		return false, err
	}
	return m.CheckTaskBinding(ctx, strings.TrimPrefix(b.WalletHandle, "@wallet:"), a.MiningPublicKey, a.MiningPolicyHash, strategy, c.MaxSpendLamports)
}

func validateMiningGroup(ctx context.Context, m *wenmining.Engine, plan tasks.MiningGroup) (bool, error) {
	members, err := plan.Tasks()
	if err != nil {
		return false, err
	}
	allGranted := true
	for i, member := range members {
		granted, err := validateMiningMember(ctx, m, member)
		if err != nil {
			return false, fmt.Errorf("wallet %d: %w", i+1, err)
		}
		allGranted = allGranted && granted
	}
	return allGranted, nil
}

func (h *HTTPHandler) createMiningGroup(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, eng *tasks.Engine) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.v2Mutation(w, r, token, true) {
		return
	}
	var in tasks.MiningGroup
	if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
		return
	}
	mining, err := h.store.wenMiningEngine()
	if err != nil {
		writeError(w, 503, "mining unavailable")
		return
	}
	granted, err := validateMiningGroup(ctx, mining, in)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if !granted {
		raw, _ := json.Marshal(in)
		digest := sha256.Sum256(raw)
		if _, ok := h.requireStepUpCtxBound(w, r, token, "task-activate", in.RequestID, hex.EncodeToString(digest[:])); !ok {
			return
		}
	}
	round := mining.CurrentRound(ctx, "devnet")
	if round.RoundSlot == 0 || round.EndsAt <= 0 {
		writeError(w, 503, "mining round unavailable")
		return
	}
	first := round.RoundSlot
	if round.TaskWindowClosed() {
		first++
	}
	rows, err := eng.CreateMiningGroupAt(ctx, in, first)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"tasks": rows})
}

// The Tasks database is a projection. Rebuild it from durable commit legs
// before any new spend and after confirmation, even if RecordRun never ran.
func syncMiningUsage(ctx context.Context, store *tasks.Store, m *wenmining.Engine, t tasks.Task) (*wenmining.TaskLimit, bool, bool, error) {
	if !t.Constraints.HasMiningLimits() {
		return nil, false, false, nil
	}
	if t.GoalDomain != tasks.GoalMining || t.ExecutionBinding.Cluster != "devnet" || t.Attachments.MiningPolicyHash == "" || t.PolicyHash != tasks.ComputeTaskPolicyHash(t) || !strings.HasPrefix(t.SwarmGroupID, "mine_") {
		return nil, false, false, errors.New("invalid bounded mining task")
	}
	limit := &wenmining.TaskLimit{ID: t.ID, Amount: t.Constraints.MaxSpendLamports, Rounds: t.Constraints.MiningRoundLimit()}
	wallet := strings.TrimPrefix(t.ExecutionBinding.WalletHandle, "@wallet:")
	evidence, err := m.TaskCommitEvidence(ctx, wallet, *limit)
	if err != nil && !errors.Is(err, wenmining.ErrTaskCommitFailed) {
		return nil, false, false, err
	}
	window, done, syncErr := store.ReconcileMining(ctx, t, evidence.Confirmed, evidence.Pending, evidence.Failed)
	if err != nil || syncErr != nil {
		return nil, false, false, errors.Join(err, syncErr)
	}
	limit.First, limit.Step = window.First, window.Step
	limit.FeeLimit = t.Constraints.MiningFeeLimit
	limit.RentLimit = t.Constraints.MiningRentLimit
	return limit, done, evidence.Pending != 0 || window.Awaiting, nil
}

func (s *Store) recoverMiningGroups(ctx context.Context, store *tasks.Store) {
	if err := store.RecoverMiningPreflights(ctx); err != nil {
		return
	}
	s.syncMiningGroups(ctx, store, false)
}

func (s *Store) syncMiningGroups(ctx context.Context, store *tasks.Store, pendingOnly bool) {
	active, err := store.MiningRecoveryTasks(ctx, pendingOnly)
	if err != nil {
		return
	}
	for _, t := range active {
		if !t.Constraints.HasMiningLimits() {
			continue
		}
		m, err := s.wenMiningEngine()
		if err != nil {
			return
		}
		// Every execution rechecks this against the ledger and fails closed if
		// recovery was interrupted or the database is not yet available.
		_, _, _, _ = syncMiningUsage(ctx, store, m, t)
	}
}
