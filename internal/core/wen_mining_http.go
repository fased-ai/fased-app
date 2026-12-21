package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

var (
	wenMiningMu        sync.RWMutex
	wenMiningEngines   = map[*Store]*wenmining.Engine{}
	wenMiningKeeperCtx = map[*Store]context.Context{}
	miningReviewMu     sync.Mutex
	miningReviewByTxDg = map[string]string{}
)

func rememberMiningReview(walletID, digest, reviewID string) {
	if walletID == "" || digest == "" || reviewID == "" {
		return
	}
	miningReviewMu.Lock()
	defer miningReviewMu.Unlock()
	if len(miningReviewByTxDg) > 512 {
		clear(miningReviewByTxDg)
	}
	miningReviewByTxDg[walletID+":"+strings.ToLower(strings.TrimSpace(digest))] = reviewID
}

func consumeMiningReview(walletID, digest string) string {
	miningReviewMu.Lock()
	defer miningReviewMu.Unlock()
	key := walletID + ":" + strings.ToLower(strings.TrimSpace(digest))
	id := miningReviewByTxDg[key]
	delete(miningReviewByTxDg, key)
	return id
}

func (h *HTTPHandler) miningStepUpNeeded(ctx context.Context) bool {
	if conf, _ := h.ownerAuthConfigured(ctx); conf {
		return true
	}
	if cs, err := h.store.custodyBackend(); err == nil && cs != nil {
		if sec, sErr := cs.SecurityStatus(ctx); sErr == nil && sec.OwnerAuthEnforced {
			return true
		}
	}
	return false
}

// resolveMiningExecuteStepUp runs a dry-run review when no X-Fased-Step-Up header
// is present, returns a step_up_required challenge bound to rev.TxDigest, and
// consumes + authenticates with X-Fased-Signer-Proof once presented.
func (h *HTTPHandler) resolveMiningExecuteStepUp(
	w http.ResponseWriter,
	r *http.Request,
	token, walletID string,
	prepareFn func(ctx context.Context) (custody.WalletReview, error),
) (context.Context, string, bool) {
	ctx := r.Context()
	if !h.miningStepUpNeeded(ctx) {
		return ctx, "", true
	}
	presented := strings.TrimSpace(r.Header.Get(stepUpHeaderName))
	if presented != "" {
		digest := strings.TrimSpace(h.presentedStepUpDigest(r, token, "execute", walletID))
		if digest == "" {
			// Never accept an unbound step-up token on mining execute; force fresh dry-run WYSIWYS challenge.
			rev, err := prepareFn(ctx)
			if err != nil {
				writeMiningErr(w, err)
				return nil, "", false
			}
			rememberMiningReview(walletID, rev.TxDigest, rev.ID)
			h.requireStepUpCtxBound(w, r, token, "execute", walletID, rev.TxDigest)
			return nil, "", false
		}
		revID := consumeMiningReview(walletID, digest)
		if revID == "" {
			rev, err := prepareFn(ctx)
			if err != nil {
				writeMiningErr(w, err)
				return nil, "", false
			}
			rememberMiningReview(walletID, rev.TxDigest, rev.ID)
			h.requireStepUpCtxBound(w, r, token, "execute", walletID, rev.TxDigest)
			return nil, "", false
		}
		authCtx, ok := h.requireStepUpCtxBound(w, r, token, "execute", walletID, digest)
		if !ok {
			return nil, "", false
		}
		return authCtx, revID, true
	}
	// Trigger owner_password_required immediately if no owner password/passkey exists.
	hasOwnerAuth, _ := h.ownerAuthConfigured(ctx)
	if !hasOwnerAuth {
		h.requireStepUpCtxBound(w, r, token, "execute", walletID, "")
		return nil, "", false
	}
	rev, err := prepareFn(ctx)
	if err != nil {
		writeMiningErr(w, err)
		return nil, "", false
	}
	if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
		if wPub, wErr := cs.GetWallet(ctx, walletID); wErr == nil && custody.AllowInteractiveAutoExecution(wPub, rev, "owner") {
			return ctx, rev.ID, true
		}
	}
	rememberMiningReview(walletID, rev.TxDigest, rev.ID)
	h.requireStepUpCtxBound(w, r, token, "execute", walletID, rev.TxDigest)
	return nil, "", false
}

func init() {
	registerStoreCloseHook(func(s *Store) {
		wenMiningMu.Lock()
		eng := wenMiningEngines[s]
		delete(wenMiningEngines, s)
		delete(wenMiningKeeperCtx, s)
		wenMiningMu.Unlock()
		if eng != nil {
			_ = eng.Close()
		}
	})
}

func (s *Store) loadedWENMiningEngine() *wenmining.Engine {
	if s == nil {
		return nil
	}
	wenMiningMu.RLock()
	eng := wenMiningEngines[s]
	wenMiningMu.RUnlock()
	return eng
}

func (s *Store) miningPriceRecorder() (*wenmining.MiningPriceRecorder, error) {
	eng, err := s.wenMiningEngine()
	if err != nil {
		return nil, err
	}
	rec := eng.PriceRecorder()
	if rec == nil {
		return nil, errors.New("mining price recorder unavailable")
	}
	return rec, nil
}

func (s *Store) hasCustodyState() bool {
	if s == nil {
		return false
	}
	s.custodyMu.Lock()
	sockPath := strings.TrimSpace(s.custodySocketPath)
	loaded := s.custodySvc != nil || s.custodyClient != nil
	s.custodyMu.Unlock()
	if loaded || sockPath != "" {
		return true
	}
	if s.dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(s.dir, "signer-vault", "custody.sqlite"))
	return err == nil
}

func (s *Store) wenMiningEngine() (*wenmining.Engine, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	if existing := s.loadedWENMiningEngine(); existing != nil {
		return existing, nil
	}
	cust, _ := s.custodyBackend()
	isFixture := !s.rpcAdmission
	wenMiningMu.Lock()
	if existing := wenMiningEngines[s]; existing != nil {
		wenMiningMu.Unlock()
		return existing, nil
	}
	defProfile := wenmining.DevnetProfileRelease
	if !isFixture {
		defProfile = wenmining.DevnetProfileQA
	}
	eng, err := wenmining.NewEngine(wenmining.Config{
		DataDir:              s.dir,
		Custody:              cust,
		KEKSource:            s.taskSecretSource(),
		FixtureMode:          isFixture,
		RequireActivation:    !isFixture,
		DefaultDevnetProfile: defProfile,
		MiningRPCGate:        s.beginMiningRPC,
		ResolveSolanaRPC:     s.feeds.ResolveSolanaRPC,
	})
	if err != nil {
		wenMiningMu.Unlock()
		return nil, err
	}
	wenMiningEngines[s] = eng
	keeperCtx := wenMiningKeeperCtx[s]
	wenMiningMu.Unlock()
	s.notifyReactiveBus()
	if keeperCtx != nil {
		eng.SetKeeperBaseContext(keeperCtx)
		if eng.IsMiningEnabled() {
			if rec := eng.PriceRecorder(); rec != nil {
				rec.Start(keeperCtx)
			}
			if !isFixture {
				eng.StartWSWatcher(keeperCtx, "devnet")
				if eng.IsMainnetEnabled(keeperCtx) {
					eng.StartWSWatcher(keeperCtx, "mainnet-beta")
				}
			}
			if !eng.EnsureSelfKeeperActive(keeperCtx) && (eng.IsSelfKeeperEnabled() || eng.IsMiningStopping()) {
				eng.Start(keeperCtx)
			}
		}
	}
	return eng, nil
}

func (s *Store) startWENMiningSelfKeeper(ctx context.Context) {
	if s == nil || s.dir == "" || !s.rpcAdmission {
		return
	}
	wenMiningMu.Lock()
	wenMiningKeeperCtx[s] = ctx
	wenMiningMu.Unlock()
	if !s.hasCustodyState() {
		return
	}
	// Register the keeper context on fresh installations without creating
	// wallets or a mining database until the user opens Mine.
	if _, statErr := os.Stat(filepath.Join(s.dir, "mining", "mining.sqlite")); errors.Is(statErr, os.ErrNotExist) {
		return
	}
	eng, err := s.wenMiningEngine()
	if err != nil {
		reason := "Mining database unavailable or incompatible. Restore a compatible Fased build before scheduling."
		s.miningStartupIssue.Store(&reason)
		return
	}
	if err := eng.CheckAutomation(ctx); err != nil {
		reason := err.Error()
		s.miningStartupIssue.Store(&reason)
		return
	}
	s.miningStartupIssue.Store(nil)
}

func writeMiningErr(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	if errors.Is(err, custody.ErrPolicyDenied) || errors.Is(err, custody.ErrRoleDenied) {
		code = http.StatusForbidden
	}
	writeError(w, code, err.Error())
}

func (h *HTTPHandler) wenMiningAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "mining", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	eng, err := h.store.wenMiningEngine()
	if err != nil {
		writeError(w, 500, "WEN mining engine unavailable")
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/mining"), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	switch {
	case rel == "" || rel == "status":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		st, sErr := eng.StatusForWallet(ctx, r.URL.Query().Get("cluster"), r.URL.Query().Get("walletId"))
		if sErr != nil {
			writeError(w, 500, sErr.Error())
			return
		}
		writeJSON(w, 200, st)

	case rel == "lifecycle":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, eng.GetLifecycleStatus(ctx, r.URL.Query().Get("cluster"), r.URL.Query().Get("walletId")))

	case rel == "lifecycle/activate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		st, aErr := eng.ActivateMining(ctx)
		if aErr != nil {
			writeMiningErr(w, aErr)
			return
		}
		writeJSON(w, 200, st)

	case rel == "lifecycle/resume":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		st, rErr := eng.ResumeMining(ctx)
		if rErr != nil {
			writeMiningErr(w, rErr)
			return
		}
		writeJSON(w, 200, st)

	case rel == "lifecycle/preflight-stop":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		// Always preflight across ALL active mining wallets so stopping globally never blindsides another wallet.
		pf, pErr := eng.PreflightStop(ctx, r.URL.Query().Get("cluster"), "")
		if pErr != nil {
			writeMiningErr(w, pErr)
			return
		}
		writeJSON(w, 200, pf)

	case rel == "lifecycle/reconcile":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.ReconcileStopRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		// Global stop lifecycle always drains across all mining wallets and pauses active mining tasks.
		in.WalletID = ""
		h.pauseMiningTasks(ctx, "", "mining stopped")
		res, rErr := eng.ReconcileForStop(ctx, in)
		if rErr != nil {
			writeMiningErr(w, rErr)
			return
		}
		writeJSON(w, 200, res)

	case rel == "lifecycle/deactivate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.DeactivateMiningRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		in.WalletID = ""
		st, pf, dErr := eng.DeactivateMining(ctx, in)
		if dErr != nil {
			if errors.Is(dErr, wenmining.ErrStopBlocked) {
				writeJSON(w, http.StatusConflict, map[string]any{"error": dErr.Error(), "preflight": pf})
				return
			}
			writeMiningErr(w, dErr)
			return
		}
		h.pauseMiningTasks(ctx, "", "mining stopped")
		writeJSON(w, 200, map[string]any{"lifecycle": st, "preflight": pf})

	case rel == "self-keeper/toggle":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		st, tErr := eng.SetSelfKeeperEnabled(ctx, in.Enabled)
		if tErr != nil {
			writeMiningErr(w, tErr)
			return
		}
		writeJSON(w, 200, st)

	case rel == "settings":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			DevnetProfile string `json:"devnetProfile"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		st, sErr := eng.SetDevnetProfile(ctx, in.DevnetProfile)
		if sErr != nil {
			writeMiningErr(w, sErr)
			return
		}
		writeJSON(w, 200, st)

	case rel == "rpc/test":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.RPCTestRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
			return
		}
		writeJSON(w, 200, eng.TestMiningRPC(ctx, in))

	case rel == "round":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, eng.CurrentRound(ctx, r.URL.Query().Get("cluster")))

	case rel == "presets":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, map[string]any{"presets": wenmining.BuiltInPresets()})

	case rel == "manifest":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, eng.GetManifestStatus(ctx))

	case rel == "oracle/history":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		slot, err := strconv.ParseUint(r.URL.Query().Get("round"), 10, 64)
		if err != nil {
			writeError(w, 400, "invalid round")
			return
		}
		rows, err := eng.OracleHistory(ctx, r.URL.Query().Get("cluster"), slot)
		if err != nil {
			writeError(w, 503, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"round": strconv.FormatUint(slot, 10), "reports": rows})

	case rel == "oracle":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, eng.OracleStatus(ctx, r.URL.Query().Get("cluster")))

	case rel == "manifest/sync":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		st, sErr := eng.SyncManifest(ctx)
		errStr := ""
		if sErr != nil {
			errStr = sErr.Error()
		}
		writeJSON(w, 200, map[string]any{"manifest": st, "synced": sErr == nil, "error": errStr})

	case rel == "self-keeper":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, eng.SelfKeeperStatus(ctx))

	case rel == "self-keeper/sweep":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		st, sErr := eng.TriggerSelfKeeperSweep(ctx)
		if sErr != nil {
			writeMiningErr(w, sErr)
			return
		}
		writeJSON(w, 200, st)

	case rel == "candles":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		resp, cErr := eng.GetCandles(ctx, r.URL.Query().Get("interval"), limit)
		if cErr != nil {
			writeError(w, 500, cErr.Error())
			return
		}
		writeJSON(w, 200, resp)

	case rel == "stream":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		h.miningStreamSSE(w, r, eng)

	case rel == "protocol-stats":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		resp, pErr := eng.ProtocolStats(ctx, r.URL.Query().Get("cluster"))
		if pErr != nil {
			writeError(w, 500, pErr.Error())
			return
		}
		writeJSON(w, 200, resp)

	case rel == "leaderboard":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		resp, lErr := eng.Leaderboard(ctx, r.URL.Query().Get("cluster"), r.URL.Query().Get("window"))
		if lErr != nil {
			writeError(w, 500, lErr.Error())
			return
		}
		writeJSON(w, 200, resp)

	case rel == "funding":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		q := r.URL.Query()
		slot, parseErr := strconv.ParseUint(q.Get("roundSlot"), 10, 53)
		legs, _ := strconv.Atoi(q.Get("legs"))
		rounds, _ := strconv.Atoi(q.Get("rounds"))
		if parseErr != nil || slot == 0 {
			writeError(w, 400, "invalid funding round")
			return
		}
		quote, err := eng.Funding(ctx, q.Get("cluster"), q.Get("walletId"), slot, legs, rounds)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, quote)

	case rel == "portfolio":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		resp, pErr := eng.Portfolio(ctx, r.URL.Query().Get("cluster"), r.URL.Query().Get("walletId"))
		if pErr != nil {
			writeError(w, 500, pErr.Error())
			return
		}
		writeJSON(w, 200, resp)

	case rel == "staking":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		resp, sErr := eng.StakingOverview(ctx, r.URL.Query().Get("cluster"), r.URL.Query().Get("walletId"))
		if sErr != nil {
			writeError(w, 500, sErr.Error())
			return
		}
		writeJSON(w, 200, resp)

	case rel == "history":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		streak, sErr := eng.ListStreakForWallet(ctx, limit, r.URL.Query().Get("walletId"))
		if sErr != nil {
			writeError(w, 500, sErr.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"streak": streak})

	case rel == "strategies":
		switch r.Method {
		case http.MethodGet:
			list, sErr := eng.ListSavedStrategies(ctx)
			if sErr != nil {
				writeError(w, 500, sErr.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"strategies": list, "presets": wenmining.BuiltInPresets()})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in wenmining.SavedStrategy
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			saved, sErr := eng.SaveStrategy(ctx, in)
			if sErr != nil {
				writeError(w, 400, sErr.Error())
				return
			}
			writeJSON(w, 201, map[string]any{"strategy": saved})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "strategies/simulate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.SimulateRequest
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		sim, sErr := eng.SimulateStrategy(ctx, in)
		if sErr != nil {
			writeError(w, 400, sErr.Error())
			return
		}
		writeJSON(w, 200, sim)

	case strings.HasPrefix(rel, "strategies/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimPrefix(rel, "strategies/")
		if err := eng.DeleteStrategy(ctx, id); err != nil {
			writeError(w, 404, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": id})

	case rel == "salts/export":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.SaltBackupExportRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
			return
		}
		callCtx := ctx
		if h.miningStepUpNeeded(ctx) {
			var ok bool
			callCtx, ok = h.requireStepUpCtxBound(w, r, token, "execute", in.WalletID, "")
			if !ok {
				return
			}
		}
		bundle, bErr := eng.ExportSaltBackup(callCtx, in)
		if bErr != nil {
			writeMiningErr(w, bErr)
			return
		}
		writeJSON(w, 200, map[string]any{"bundle": bundle})

	case rel == "salts/import":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.SaltBackupImportRequest
		if !httpapi.DecodeStrictJSON(w, r, 256*1024, &in) {
			return
		}
		res, iErr := eng.ImportSaltBackup(ctx, in)
		if iErr != nil {
			writeMiningErr(w, iErr)
			return
		}
		writeJSON(w, 200, res)

	case rel == "preview":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.CommitRequest
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		writeJSON(w, 200, eng.PreviewCommit(ctx, in))

	case rel == "commit":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.CommitRequest
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		if strings.TrimSpace(in.WalletID) == "" {
			writeError(w, 400, "walletId is required")
			return
		}
		// Never trust client-supplied Autonomous over HTTP; only internal Self-Keeper/Tasks loops run autonomously.
		in.Autonomous = false
		execCtx := ctx
		if !in.DryRunPreview {
			authCtx, revID, ok := h.resolveMiningExecuteStepUp(w, r, token, in.WalletID, func(pCtx context.Context) (custody.WalletReview, error) {
				dry := in
				dry.DryRunPreview = true
				dry.ReviewID = ""
				rev, _, err := eng.SubmitCommit(pCtx, dry)
				return rev, err
			})
			if !ok {
				return
			}
			execCtx = authCtx
			if revID != "" {
				in.ReviewID = revID
			}
		}
		if !in.DryRunPreview {
			defer h.store.trackMiningExecution()()
		}
		rev, led, cErr := eng.SubmitCommit(execCtx, in)
		if cErr != nil {
			writeMiningErr(w, cErr)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev, "ledger": led})

	case rel == "reveal":
		if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.RevealRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
			return
		}
		if strings.TrimSpace(in.WalletID) == "" {
			writeError(w, 400, "walletId is required")
			return
		}
		in.Autonomous = false
		execCtx := ctx
		if !in.DryRunPreview {
			authCtx, revID, ok := h.resolveMiningExecuteStepUp(w, r, token, in.WalletID, func(pCtx context.Context) (custody.WalletReview, error) {
				dry := in
				dry.DryRunPreview = true
				dry.ReviewID = ""
				rev, _, err := eng.SubmitReveal(pCtx, dry)
				return rev, err
			})
			if !ok {
				return
			}
			execCtx = authCtx
			if revID != "" {
				in.ReviewID = revID
			}
		}
		if !in.DryRunPreview {
			defer h.store.trackMiningExecution()()
		}
		rev, led, rErr := eng.SubmitReveal(execCtx, in)
		if rErr != nil {
			writeMiningErr(w, rErr)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev, "ledger": led})

	case rel == "claim":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.ClaimRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
			return
		}
		if strings.TrimSpace(in.WalletID) == "" {
			writeError(w, 400, "walletId is required")
			return
		}
		in.Autonomous = false
		execCtx := ctx
		if !in.DryRunPreview {
			authCtx, revID, ok := h.resolveMiningExecuteStepUp(w, r, token, in.WalletID, func(pCtx context.Context) (custody.WalletReview, error) {
				dry := in
				dry.DryRunPreview = true
				dry.ReviewID = ""
				rev, _, err := eng.SubmitClaim(pCtx, dry)
				return rev, err
			})
			if !ok {
				return
			}
			execCtx = authCtx
			if revID != "" {
				in.ReviewID = revID
			}
		}
		if !in.DryRunPreview {
			defer h.store.trackMiningExecution()()
		}
		rev, led, cErr := eng.SubmitClaim(execCtx, in)
		if cErr != nil {
			writeMiningErr(w, cErr)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev, "ledger": led})

	case rel == "claim-all":
		if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.ClaimAllRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
			return
		}
		if strings.TrimSpace(in.WalletID) == "" {
			writeError(w, 400, "walletId is required")
			return
		}
		in.Autonomous = false
		execCtx := ctx
		if h.miningStepUpNeeded(ctx) {
			autoAllowed := false
			if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
				if wPub, wErr := cs.GetWallet(ctx, in.WalletID); wErr == nil {
					if wPub.Custody == custody.CustodyNativeSigner && !wPub.Policy.Frozen &&
						wPub.Role != custody.RoleWatch && wPub.Role != custody.RoleVault &&
						wPub.Policy.AutoConfirmManual && wPub.Policy.ApprovalMode == custody.ApprovalBoundedAuto {
						autoAllowed = true
					}
				}
			}
			if !autoAllowed {
				authCtx, ok := h.requireStepUpCtx(w, r, token, "mining-claim-all", in.WalletID)
				if !ok {
					return
				}
				execCtx = authCtx
			}
		}
		defer h.store.trackMiningExecution()()
		ledgers, cErr := eng.SubmitClaimAll(execCtx, in)
		if cErr != nil {
			writeMiningErr(w, cErr)
			return
		}
		writeJSON(w, 200, map[string]any{"ledgers": ledgers, "count": len(ledgers)})

	case rel == "close-nonce", rel == "reclaim-lp":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		if rel == "reclaim-lp" {
			var in wenmining.ClaimRequest
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
			if strings.TrimSpace(in.WalletID) == "" {
				writeError(w, 400, "walletId is required")
				return
			}
			in.Autonomous = false
			execCtx := ctx
			if !in.DryRunPreview {
				authCtx, revID, ok := h.resolveMiningExecuteStepUp(w, r, token, in.WalletID, func(pCtx context.Context) (custody.WalletReview, error) {
					dry := in
					dry.DryRunPreview = true
					dry.ReviewID = ""
					rev, _, err := eng.SubmitReclaimLp(pCtx, dry)
					return rev, err
				})
				if !ok {
					return
				}
				execCtx = authCtx
				if revID != "" {
					in.ReviewID = revID
				}
			}
			rev, led, lpErr := eng.SubmitReclaimLp(execCtx, in)
			if lpErr != nil {
				writeMiningErr(w, lpErr)
				return
			}
			writeJSON(w, 200, map[string]any{"review": rev, "ledger": led})
			return
		}
		var in wenmining.CloseNonceRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
			return
		}
		if strings.TrimSpace(in.WalletID) == "" {
			writeError(w, 400, "walletId is required")
			return
		}
		in.Autonomous = false
		execCtx := ctx
		if !in.DryRunPreview {
			authCtx, revID, ok := h.resolveMiningExecuteStepUp(w, r, token, in.WalletID, func(pCtx context.Context) (custody.WalletReview, error) {
				dry := in
				dry.DryRunPreview = true
				dry.ReviewID = ""
				rev, _, err := eng.SubmitCloseNonce(pCtx, dry)
				return rev, err
			})
			if !ok {
				return
			}
			execCtx = authCtx
			if revID != "" {
				in.ReviewID = revID
			}
		}
		rev, led, nErr := eng.SubmitCloseNonce(execCtx, in)
		if nErr != nil {
			writeMiningErr(w, nErr)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev, "ledger": led})

	case rel == "stake", rel == "activate-stake", rel == "unstake", rel == "claim-staking":
		if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.StakeActionRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
			return
		}
		if strings.TrimSpace(in.WalletID) == "" {
			writeError(w, 400, "walletId is required")
			return
		}
		runStakeFn := func(callCtx context.Context, req wenmining.StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
			switch rel {
			case "stake":
				return eng.SubmitStake(callCtx, req)
			case "activate-stake":
				return eng.SubmitActivateStake(callCtx, req)
			case "unstake":
				return eng.SubmitUnstake(callCtx, req)
			default:
				return eng.SubmitClaimStaking(callCtx, req)
			}
		}
		execCtx := ctx
		if !in.DryRunPreview {
			authCtx, revID, ok := h.resolveMiningExecuteStepUp(w, r, token, in.WalletID, func(pCtx context.Context) (custody.WalletReview, error) {
				dry := in
				dry.DryRunPreview = true
				dry.ReviewID = ""
				rev, _, err := runStakeFn(pCtx, dry)
				return rev, err
			})
			if !ok {
				return
			}
			execCtx = authCtx
			if revID != "" {
				in.ReviewID = revID
			}
		}
		rev, led, sErr := runStakeFn(execCtx, in)
		if sErr != nil {
			writeMiningErr(w, sErr)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev, "ledger": led})

	case rel == "sessions":
		switch r.Method {
		case http.MethodGet:
			var (
				list []wenmining.SessionRecord
				lErr error
			)
			if cl := strings.TrimSpace(r.URL.Query().Get("cluster")); cl != "" {
				list, lErr = eng.ListSessionsForCluster(ctx, cl, r.URL.Query().Get("walletId"))
			} else {
				list, lErr = eng.ListSessionsForWallet(ctx, r.URL.Query().Get("walletId"))
			}
			if lErr != nil {
				writeError(w, 500, lErr.Error())
				return
			}
			if r.URL.Query().Has("entrySlot") {
				slot, err := strconv.ParseUint(r.URL.Query().Get("entrySlot"), 10, 53)
				cluster := r.URL.Query().Get("cluster")
				if err != nil || slot == 0 || (cluster != "devnet" && cluster != "mainnet-beta") {
					writeError(w, 400, "invalid mining activity scope")
					return
				}
				activity, err := eng.WalletRoundActivity(ctx, cluster, r.URL.Query().Get("walletId"), slot)
				if err != nil {
					writeError(w, 500, "mining activity unavailable")
					return
				}
				writeJSON(w, 200, map[string]any{"sessions": list, "activity": activity})
				return
			}
			writeJSON(w, 200, map[string]any{"sessions": list})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in wenmining.SessionRecord
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			// A hash requests policy authorization. CreateSession checks the current
			// signer wallet and binds the schedule before it can wake the keeper.
			if wenmining.IsAutoSessionMode(in.Mode) && in.SessionPolicyHash == "" {
				if _, ok := h.requireStepUpCtx(w, r, token, "mining-session", nonEmpty(in.WalletID, "session")); !ok {
					return
				}
			}
			sess, sErr := eng.CreateSession(ctx, in)
			if sErr != nil {
				writeMiningErr(w, sErr)
				return
			}
			writeJSON(w, 201, map[string]any{"session": sess})
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "sessions/"):
		parts := strings.Split(rel, "/")
		if len(parts) != 3 || (parts[2] != "stop" && parts[2] != "close" && parts[2] != "deposit") {
			writeError(w, 404, "not found")
			return
		}
		if r.Method != http.MethodPost || !h.v2Mutation(w, r, token, true) {
			return
		}
		if parts[2] == "deposit" {
			var body struct {
				DepositSOL float64 `json:"depositSol"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &body) {
				return
			}
			sess, dErr := eng.DepositSession(ctx, parts[1], body.DepositSOL)
			if dErr != nil {
				writeError(w, 400, dErr.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"session": sess})
			return
		}
		nextStatus := "stopped"
		if parts[2] == "close" {
			nextStatus = "closed"
		}
		sess, sErr := eng.SetSessionStatus(ctx, parts[1], nextStatus)
		if sErr != nil {
			writeError(w, 404, sErr.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"session": sess})

	case rel == "policy":
		cust, cErr := h.store.custodyBackend()
		if cErr != nil || cust == nil {
			writeError(w, 503, "custody signer unavailable")
			return
		}
		walletID := strings.TrimSpace(r.URL.Query().Get("walletId"))
		switch r.Method {
		case http.MethodGet:
			if walletID == "" {
				writeError(w, 400, "walletId required")
				return
			}
			wPub, gErr := cust.GetWallet(ctx, walletID)
			if gErr != nil {
				writeError(w, 404, gErr.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": wPub})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				WalletID           string               `json:"walletId"`
				ApprovalMode       string               `json:"approvalMode"`
				AutoApproveMaxUSD  float64              `json:"autoApproveMaxUsd"`
				AutoConfirmManual  *bool                `json:"autoConfirmManual,omitempty"`
				MaxPerTxLamports   uint64               `json:"maxPerTxLamports,string"`
				MaxDailyLamports   uint64               `json:"maxDailyLamports,string"`
				Mining             custody.MiningPolicy `json:"mining"`
				ConfirmLoosen      bool                 `json:"confirmLoosen"`
				ExpectedPolicyHash string               `json:"expectedPolicyHash"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			if strings.TrimSpace(in.WalletID) == "" {
				writeError(w, 400, "walletId is required")
				return
			}
			cur, gErr := cust.GetWallet(ctx, in.WalletID)
			if gErr != nil {
				writeError(w, 404, gErr.Error())
				return
			}
			in.Mining.AutoClaim = true
			nextPol := cur.Policy
			if in.ApprovalMode != "" {
				nextPol.ApprovalMode = in.ApprovalMode
			} else if cur.Role == custody.RoleMining {
				nextPol.ApprovalMode = custody.ApprovalBoundedAuto
			}
			if in.AutoApproveMaxUSD > 0 {
				nextPol.AutoApproveMaxUSD = in.AutoApproveMaxUSD
			}
			if in.AutoConfirmManual != nil {
				nextPol.AutoConfirmManual = *in.AutoConfirmManual
			} else if cur.Role == custody.RoleMining && nextPol.ApprovalMode == custody.ApprovalBoundedAuto {
				nextPol.AutoConfirmManual = true
			}
			if cur.Role == custody.RoleMining && nextPol.ApprovalMode == custody.ApprovalBoundedAuto {
				maxRoundLam := max(in.MaxPerTxLamports, in.Mining.MaxSOLPerRoundLamport)
				minUSD := max(250.0, float64(maxRoundLam)/1e9*1000.0)
				if nextPol.AutoApproveMaxUSD < minUSD {
					nextPol.AutoApproveMaxUSD = minUSD
				}
			}
			ops := append([]string{}, custody.AllMiningOperations()...)
			ops = append(ops, "solana.nativeTransfer", "solana.splTransferChecked")
			ops = append(ops, cur.Policy.Operations...)
			nextPol.Operations = ops
			progFallback := custody.EffectiveDevnetProgramID()
			if !strings.EqualFold(strings.TrimSpace(in.Mining.Cluster), "mainnet-beta") && eng.DevnetProfile() == wenmining.DevnetProfileQA && progFallback == onchain.WENMiningDevnetProgramID {
				progFallback = onchain.WENMiningDevnetQAProgramID
				if strings.TrimSpace(in.Mining.LedgerID) == "" {
					in.Mining.LedgerID = onchain.WENMiningDevnetQALedgerID
				}
				if strings.TrimSpace(in.Mining.ExpectedELFSHA256) == "" {
					in.Mining.ExpectedELFSHA256 = onchain.WENMiningDevnetQAELFSHA256
				}
			}
			if strings.EqualFold(strings.TrimSpace(in.Mining.Cluster), "mainnet-beta") {
				if mp := strings.TrimSpace(eng.GetManifestStatus(ctx).MainnetProgramID); mp != "" {
					progFallback = mp
				}
			}
			prog := nonEmpty(in.Mining.ProgramID, progFallback)
			in.Mining.ProgramID = prog
			progs := []string{
				custody.SolanaSystemProgram,
				custody.SolanaComputeBudget,
				custody.SolanaTokenProgram,
				custody.SolanaToken2022,
				custody.SolanaATAProgram,
				prog,
			}
			vm, _ := cust.GetVerifiedMiningManifest(ctx)
			if fcodProg, _, _, ok := custody.EffectiveFcodStakingConfigFromManifest(in.Mining.Cluster, vm); ok && fcodProg != "" {
				progs = append(progs, fcodProg)
			}
			progs = append(progs, cur.Policy.Programs...)
			nextPol.Programs = progs
			if in.MaxPerTxLamports > 0 {
				nextPol.SOLCap.MaxPerTxRaw = in.MaxPerTxLamports
			}
			if in.MaxDailyLamports > 0 {
				nextPol.SOLCap.MaxDailyRaw = in.MaxDailyLamports
			}
			nextPol.Mining = &in.Mining
			callCtx := ctx
			if !custody.IsPolicyTighterOrEqual(cur.Policy, nextPol) || h.miningStepUpNeeded(ctx) {
				nextForHash := nextPol
				nextForHash.Role = cur.Role
				nextForHash.Version = cur.Policy.Version + 1
				var ok bool
				callCtx, ok = h.requireStepUpCtxBound(w, r, token, "policy", in.WalletID, custody.ComputePolicyHash(nextForHash))
				if !ok {
					return
				}
			}
			expHash := nonEmpty(in.ExpectedPolicyHash, cur.Policy.PolicyHash)
			upW, uErr := cust.UpdatePolicy(callCtx, in.WalletID, nextPol, in.ConfirmLoosen, expHash, "owner")
			if uErr != nil {
				writeMiningErr(w, uErr)
				return
			}
			eng.EnsureSelfKeeperActive(callCtx)
			raw, _ := json.Marshal(upW)
			var out map[string]any
			_ = json.Unmarshal(raw, &out)
			writeJSON(w, 200, map[string]any{"wallet": out})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "wallet-ledger":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		cluster := r.URL.Query().Get("cluster")
		walletID := r.URL.Query().Get("walletId")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 500 {
			limit = 200
		}
		syncParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sync")))
		var rounds []wenmining.ArchivedWalletRound
		var lErr error
		if syncParam == "1" || syncParam == "true" {
			rounds, lErr = eng.SyncWalletLedger(ctx, cluster, walletID, true)
		} else {
			rounds, lErr = eng.ListArchivedWalletRounds(ctx, cluster, walletID, limit)
		}
		if lErr != nil {
			writeMiningErr(w, lErr)
			return
		}
		writeJSON(w, 200, map[string]any{"rounds": rounds})

	case rel == "journal-notes":
		switch r.Method {
		case http.MethodGet:
			notes, nErr := eng.GetJournalNotes(ctx, r.URL.Query().Get("cluster"), r.URL.Query().Get("walletId"))
			if nErr != nil {
				writeMiningErr(w, nErr)
				return
			}
			writeJSON(w, 200, map[string]any{"notes": notes})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Cluster   string   `json:"cluster"`
				WalletID  string   `json:"walletId"`
				RoundSlot uint64   `json:"roundSlot"`
				Note      string   `json:"note"`
				Tags      []string `json:"tags"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
			rec, uErr := eng.UpsertJournalNote(ctx, in.Cluster, in.WalletID, in.RoundSlot, in.Note, in.Tags)
			if uErr != nil {
				writeMiningErr(w, uErr)
				return
			}
			writeJSON(w, 200, map[string]any{"note": rec})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "pipeline/backtest":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			Cluster  string                 `json:"cluster"`
			Pipeline wenmining.PipelineSpec `json:"pipeline"`
			Limit    int                    `json:"limit"`
			InnerBps int                    `json:"innerBps"`
			OuterBps int                    `json:"outerBps"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		lim := in.Limit
		if lim <= 0 || lim > 500 {
			lim = 144
		}
		cResp, cErr := eng.GetCandles(ctx, "10m", lim+24)
		if cErr != nil {
			writeMiningErr(w, cErr)
			return
		}
		innerBps, outerBps := in.InnerBps, in.OuterBps
		if innerBps < 4 || outerBps < innerBps*2 {
			rnd := eng.CurrentRound(ctx, in.Cluster)
			if innerBps < 4 {
				innerBps = rnd.InnerBps
			}
			if outerBps < innerBps*2 {
				outerBps = rnd.OuterBps
			}
		}
		res := wenmining.BacktestPipeline(in.Pipeline, cResp.Candles, innerBps, outerBps)
		writeJSON(w, 200, res)

	case rel == "fcod-staking/state":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		st, fErr := eng.GetFcodStakingState(ctx, r.URL.Query().Get("cluster"), r.URL.Query().Get("walletId"))
		if fErr != nil {
			writeMiningErr(w, fErr)
			return
		}
		writeJSON(w, 200, st)

	case rel == "fcod-staking/deposit", rel == "fcod-staking/redeem":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in wenmining.FcodStakeActionRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		if strings.TrimSpace(in.WalletID) == "" {
			writeError(w, 400, "walletId is required")
			return
		}
		act := strings.TrimPrefix(rel, "fcod-staking/")
		execCtx := ctx
		if !in.DryRunPreview {
			authCtx, revID, ok := h.resolveMiningExecuteStepUp(w, r, token, in.WalletID, func(pCtx context.Context) (custody.WalletReview, error) {
				dry := in
				dry.DryRunPreview = true
				dry.ReviewID = ""
				rev, _, err := eng.SubmitFcodStakeAction(pCtx, act, dry)
				return rev, err
			})
			if !ok {
				return
			}
			execCtx = authCtx
			if revID != "" {
				in.ReviewID = revID
			}
		}
		rev, led, fErr := eng.SubmitFcodStakeAction(execCtx, act, in)
		if fErr != nil {
			writeMiningErr(w, fErr)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev, "ledger": led})

	default:
		writeError(w, 404, "not found")
	}
}

func (h *HTTPHandler) miningStreamSSE(w http.ResponseWriter, r *http.Request, eng *wenmining.Engine) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode == "" {
		mode = "price"
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeSSE := func(event string, payload any) bool {
		b, err := json.Marshal(payload)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	hb := time.NewTicker(20 * time.Second)
	defer hb.Stop()

	if mode == "all" {
		rec, recErr := h.store.miningPriceRecorder()
		var readyPayload = map[string]any{"mode": "all", "timestamp": time.Now().UTC().UnixMilli()}
		if recErr == nil && rec != nil {
			snap := rec.Snapshot(r.Context())
			readyPayload["activeFeed"] = snap.ActiveFeed
			readyPayload["stale"] = snap.Stale
		} else {
			readyPayload["stale"] = true
		}
		if !writeSSE("ready", readyPayload) {
			return
		}
		evCh, evUnsub := eng.Subscribe()
		defer evUnsub()
		var priceCh <-chan marketdata.USDQuoteTick
		if recErr == nil && rec != nil {
			ch, pUnsub := rec.Subscribe()
			defer pUnsub()
			priceCh = ch
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case <-hb.C:
				if !writeSSE("heartbeat", map[string]any{"timestamp": time.Now().UTC().UnixMilli()}) {
					return
				}
			case evt, ok := <-evCh:
				if !ok {
					return
				}
				if !writeSSE(nonEmpty(evt.Event, "mining"), evt) {
					return
				}
			case tick, ok := <-priceCh:
				if !ok {
					priceCh = nil
					continue
				}
				if !writeSSE("tick", tick) {
					return
				}
			}
		}
	}

	if mode == "events" {
		if !writeSSE("ready", map[string]any{"mode": "events", "timestamp": time.Now().UTC().UnixMilli()}) {
			return
		}
		ch, unsub := eng.Subscribe()
		defer unsub()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-hb.C:
				if !writeSSE("heartbeat", map[string]any{"timestamp": time.Now().UTC().UnixMilli()}) {
					return
				}
			case evt, ok := <-ch:
				if !ok {
					return
				}
				if !writeSSE(nonEmpty(evt.Event, "mining"), evt) {
					return
				}
			}
		}
	}

	rec, err := h.store.miningPriceRecorder()
	if err != nil {
		_ = writeSSE("ready", map[string]any{"mode": "price", "stale": true, "timestamp": time.Now().UTC().UnixMilli()})
		return
	}
	snap := rec.Snapshot(r.Context())
	if !writeSSE("ready", map[string]any{"mode": "price", "activeFeed": snap.ActiveFeed, "stale": snap.Stale, "timestamp": time.Now().UTC().UnixMilli()}) {
		return
	}
	ch, unsub := rec.Subscribe()
	defer unsub()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-hb.C:
			if !writeSSE("heartbeat", map[string]any{"timestamp": time.Now().UTC().UnixMilli()}) {
				return
			}
		case tick, ok := <-ch:
			if !ok {
				return
			}
			if !writeSSE("tick", tick) {
				return
			}
		}
	}
}
