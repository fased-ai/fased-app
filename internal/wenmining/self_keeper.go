package wenmining

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	sessionEntryCutoffSec   = 65 // Stop scheduling and dispatch before the 60s on-chain cutoff.
	revealWindowStartRemSec = 58 // Start Auto-Reveal at <= 58s remaining (on-chain opens at 60s)
	revealWindowEndRemSec   = 30 // Strictly > 30s remaining (on-chain locks at <= 30s)
	revealFastPollInterval  = 3 * time.Second
)

// Start begins the background sovereign Personal Self-Keeper loop (Auto-Reveal, Auto-Claim,
// CloseNonce rent recovery, Yield Autopilot, optional Tier 2 Fallback Crank, and 6h manifest sync).
// Safe and idempotent to call more than once.
func (e *Engine) Start(ctx context.Context) {
	e.keeperMu.Lock()
	if e.keeperStarted || e.closed {
		e.keeperMu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	e.keeperStarted = true
	e.keeperStop = cancel
	e.lastKeeperStatus.Running = true
	interval := e.keeperInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	e.keeperWG.Add(1)
	e.keeperMu.Unlock()

	go func() {
		defer e.keeperWG.Done()
		defer func() {
			e.keeperMu.Lock()
			e.keeperStarted = false
			e.lastKeeperStatus.Running = false
			e.keeperMu.Unlock()
		}()

		// Run initial sweep promptly unless in fixture mode with stopped ticker.
		var lastWakeSweep time.Time
		if !e.fixture {
			_, _ = e.TriggerSelfKeeperSweep(runCtx)
			lastWakeSweep = time.Now()
		}
		// Go timers can stop during suspend. Compare wall elapsed time to a
		// monotonic duration locally, without polling RPC or SQLite on each tick.
		resumeCheck := time.NewTicker(2 * time.Second)
		defer resumeCheck.Stop()
		for runCtx.Err() == nil {
			wait := e.nextKeeperDelay(runCtx, interval)
			timer := time.NewTimer(wait)
			started, wall := time.Now(), e.now().UnixMilli()
			woken := false
		waitLoop:
			for {
				select {
				case <-runCtx.Done():
					timer.Stop()
					return
				case <-e.keeperWakeCh:
					woken = true
				case <-timer.C:
				case <-resumeCheck.C:
					elapsed := time.Since(started).Milliseconds()
					if wait == time.Minute && interval < 30*time.Second && elapsed >= 30000 && !e.devnetStreamCovers(e.now().Unix()) {
						break waitLoop
					}
					if e.now().UnixMilli()-wall-elapsed < 3000 {
						continue
					}
				}
				break waitLoop
			}
			timer.Stop()
			if e.now().UnixMilli()-wall-time.Since(started).Milliseconds() >= 3000 {
				// Never replay elapsed rounds. Re-read current state on the normal
				// guarded sweep, retaining slot floors, quotas and wallet policies.
				for _, cluster := range []string{"devnet", "mainnet-beta"} {
					e.clearWSHealthy(cluster)
					e.invalidateRPCCacheScoped(cluster, "", false)
				}
			} else if woken && !lastWakeSweep.IsZero() {
				if rem := time.Second - time.Since(lastWakeSweep); rem > 0 {
					cool := time.NewTimer(rem)
					select {
					case <-runCtx.Done():
						cool.Stop()
						return
					case <-cool.C:
					}
				}
			}
			_, _ = e.TriggerSelfKeeperSweep(runCtx)
			lastWakeSweep = time.Now()
		}
	}()
}

type keeperOpBackoff struct {
	failures  int
	nextTryAt int64
}

func (e *Engine) keeperOpBackedOff(key string, nowSec int64) bool {
	e.keeperMu.Lock()
	defer e.keeperMu.Unlock()
	if b, ok := e.keeperFailBackoff[key]; ok && nowSec < b.nextTryAt {
		return true
	}
	return false
}

func (e *Engine) recordKeeperOpOutcome(key string, ok bool, nowSec int64) {
	e.recordKeeperOpOutcomeWithDelay(key, ok, nowSec, 0)
}

func (e *Engine) recordKeeperOpOutcomeWithDelay(key string, ok bool, nowSec, fixedDelaySec int64) {
	e.keeperMu.Lock()
	defer e.keeperMu.Unlock()
	e.recordKeeperOpOutcomeLocked(key, ok, nowSec, fixedDelaySec)
}

func (e *Engine) recordKeeperOpOutcomeLocked(key string, ok bool, nowSec, fixedDelaySec int64) {
	if e.keeperFailBackoff == nil {
		e.keeperFailBackoff = make(map[string]keeperOpBackoff)
	}
	if ok {
		delete(e.keeperFailBackoff, key)
		return
	}
	if len(e.keeperFailBackoff) > 512 {
		clear(e.keeperFailBackoff)
	}
	cur := e.keeperFailBackoff[key]
	cur.failures++
	delaySec := fixedDelaySec
	if delaySec <= 0 {
		delaySec = int64(15) << min(cur.failures-1, 4) // 15s, 30s, 60s, 120s, 240s
		if delaySec > 240 {
			delaySec = 240
		}
	}
	cur.nextTryAt = nowSec + delaySec
	e.keeperFailBackoff[key] = cur
}

func (e *Engine) devnetStreamCovers(until int64) bool {
	e.cacheMu.RLock()
	defer e.cacheMu.RUnlock()
	return e.wsHealthyUntil["devnet"] >= until
}

// Only relax periodic reads for idle Devnet wallets. Task dispatch, commits,
// WebSocket invalidations and reconnects retain their immediate wakeups.
func (e *Engine) quietMiningWallets(ctx context.Context) bool {
	if e.db == nil || e.IsMiningStopping() {
		return false
	}
	now := e.now().Unix()
	if !e.devnetStreamCovers(now + 60) {
		return false
	}
	var busy bool
	err := e.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mining_pending_commits)
 OR EXISTS(SELECT 1 FROM mining_sessions WHERE status!='closed')
 OR EXISTS(SELECT 1 FROM mining_entries WHERE status NOT IN ('confirmed','failed')
 OR (status='confirmed' AND (created_at>=? OR (kind='commit' AND
 (revealed=0 OR nonce_closed=0 OR sol_claimed=0 OR sat_claimed=0 OR btc_claimed=0)))))`, now-300).Scan(&busy)
	return err == nil && !busy
}

func needsKeeperCadence(targets []sweepTarget) bool {
	for _, t := range targets {
		p := t.wallet.Policy
		if t.cluster != "devnet" || p.Mining == nil || p.Draining || p.Mining.AllowSelfKeeper ||
			p.Mining.AllowFallbackCrank || p.Mining.AutoStakeWensat || (p.Sweep != nil && p.Sweep.Enabled) {
			return true
		}
	}
	return false
}

// fundedWaitReady allows one quiet minute only when all unfinished work is
// confirmed in a single Devnet commit window. A stale sweep count, a different
// round or an unreadable store keeps the normal cadence.
func (e *Engine) fundedWaitReady(ctx context.Context, active int, revealAt int64) bool {
	if e.db == nil || e.IsMiningStopping() || revealAt-e.chainNowUnix() < 120 || !e.devnetStreamCovers(e.now().Unix()+60) {
		return false
	}
	var ready bool
	err := e.db.QueryRowContext(ctx, `SELECT
 NOT EXISTS(SELECT 1 FROM mining_pending_commits)
 AND NOT EXISTS(SELECT 1 FROM mining_sessions WHERE status!='closed')
 AND COUNT(*)=? AND MIN(round_slot)=MAX(round_slot) AND MIN(round_slot)>0
 AND MIN(cluster='devnet' AND status='confirmed' AND kind='commit' AND revealed=0 AND tx_signature!='')=1
 FROM mining_entries WHERE status NOT IN ('confirmed','failed')
 OR (status='confirmed' AND kind='commit' AND
 (revealed=0 OR nonce_closed=0 OR sol_claimed=0 OR sat_claimed=0 OR btc_claimed=0))`, active).Scan(&ready)
	return err == nil && ready
}

// nextKeeperDelay steps sweep cadence down to <= 4s while locally sealed commits
// are approaching or inside the 30s on-chain reveal window (30s < remaining <= 90s),
// backs off exponentially on consecutive sweep errors (capped at 30s, or 5s in reveal window),
// and relaxes idle or paused-runtime cadence to >= 30s.
func (e *Engine) nextKeeperDelay(ctx context.Context, base time.Duration) time.Duration {
	e.keeperMu.Lock()
	activeCommits := e.lastKeeperStatus.ActiveRoundCommits
	pendingClaims := e.lastKeeperStatus.PendingClaimsCount
	sweptWallets := e.lastKeeperStatus.SweptWallets
	nextRev := e.lastKeeperStatus.NextRevealAt
	errStreak := e.keeperErrStreak
	paused := e.keeperRuntimePaused
	quiet := !e.keeperNeedsCadence && e.lastKeeperStatus.Cluster == "devnet" &&
		e.lastKeeperStatus.LastSweepSummary == "idle" && errStreak == 0
	e.keeperMu.Unlock()

	inRevealWindow := false
	if activeCommits > 0 && nextRev > 0 {
		nowSec := e.now().UTC().Unix()
		endsAt := nextRev + revealWindowStartRemSec
		rem := endsAt - nowSec
		if rem > revealWindowEndRemSec && rem <= 90 {
			inRevealWindow = true
		}
	}
	if errStreak > 0 {
		backoff := min(30*time.Second, time.Duration(1<<min(errStreak-1, 4))*2*time.Second)
		if inRevealWindow && backoff > 5*time.Second {
			backoff = 5 * time.Second
		}
		if backoff > base {
			return backoff
		}
	}
	if paused {
		if base < 30*time.Second {
			return 30 * time.Second
		}
		return base
	}
	if base <= revealFastPollInterval {
		return base
	}
	if inRevealWindow {
		return revealFastPollInterval
	}
	// When no mining wallets are active OR no active commits/claims/running sessions exist, sleep 30s between sweeps.
	if sweptWallets == 0 {
		if base < 30*time.Second {
			return 30 * time.Second
		}
		return base
	}
	if quiet && base < 30*time.Second && activeCommits > 0 && pendingClaims == 0 && nextRev > 0 && e.fundedWaitReady(ctx, activeCommits, nextRev) {
		return time.Minute
	}
	if activeCommits == 0 && pendingClaims == 0 {
		var runningSessions int
		if e.db != nil {
			_ = e.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_sessions WHERE status = 'active'`).Scan(&runningSessions)
		}
		if runningSessions == 0 && base < 30*time.Second {
			if quiet && nextRev == 0 && e.quietMiningWallets(ctx) {
				return time.Minute
			}
			return 30 * time.Second
		}
	}
	return base
}

// cancelKeeperAsync signals the background Self-Keeper loop to exit without waiting
// on keeperWG (safe to invoke from inside a sweep goroutine).
func (e *Engine) cancelKeeperAsync() {
	e.keeperMu.Lock()
	cancel := e.keeperStop
	e.keeperStop = nil
	e.keeperMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// StopKeeper halts the background Self-Keeper loop and waits for exit.
func (e *Engine) StopKeeper() {
	e.cancelKeeperAsync()
	e.keeperWG.Wait()
}

func (e *Engine) manifestHTTPClient() *http.Client {
	if len(e.manifestURLs) > 0 && e.httpClient != nil {
		return e.httpClient
	}
	if e.safeHTTPClient != nil {
		return e.safeHTTPClient
	}
	return netguard.NewSafeClient(8*time.Second, netguard.Options{})
}

// SyncManifest fetches the WEN signed deployment manifest (with mirror fallback), verifies its
// Ed25519 signature + anti-rollback sequence inside fased-signer, and pins it in custody.
func (e *Engine) SyncManifest(ctx context.Context) (ManifestStatus, error) {
	if e.custody == nil {
		return ManifestStatus{}, custody.ErrWalletNotFound
	}
	urls := e.manifestURLs
	if len(urls) == 0 {
		urls = onchain.WENMiningManifestDefaultURLs()
	}
	cli := e.manifestHTTPClient()
	var lastErr error
	var verified *onchain.WENMiningVerifiedManifest
	var usedSource string
	var usedEmbedded bool
	for _, rawURL := range urls {
		clean := strings.TrimSpace(rawURL)
		if clean == "" {
			continue
		}
		if len(e.manifestURLs) == 0 {
			if _, vErr := netguard.ValidatePublicHTTPURL(clean, false); vErr != nil {
				lastErr = vErr
				continue
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, clean, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := cli.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		_ = resp.Body.Close()
		if rErr != nil {
			lastErr = rErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("manifest endpoint status %d", resp.StatusCode)
			continue
		}
		vm, vErr := e.custody.SetVerifiedMiningManifest(ctx, body)
		if vErr != nil {
			lastErr = vErr
			continue
		}
		verified = &vm
		usedSource = clean
		break
	}
	if verified == nil && len(e.embeddedManifest) > 0 {
		if cur, curErr := e.custody.GetVerifiedMiningManifest(ctx); curErr == nil && cur == nil {
			if vm, vErr := e.custody.SetVerifiedMiningManifest(ctx, e.embeddedManifest); vErr == nil {
				verified = &vm
				usedSource = "embedded"
				usedEmbedded = true
			}
		}
	}

	nowSec := e.now().UTC().Unix()
	e.keeperMu.Lock()
	e.lastManifestSync = nowSec
	if verified != nil {
		e.lastManifestSource = usedSource
		if usedEmbedded && lastErr != nil {
			e.lastSyncErr = fmt.Sprintf("live mirrors unreachable (%v); seeded embedded fallback", lastErr)
		} else {
			e.lastSyncErr = ""
		}
	} else if lastErr != nil {
		e.lastSyncErr = lastErr.Error()
	}
	e.keeperMu.Unlock()

	if verified != nil {
		e.publish(MiningEvent{
			Event:   "manifest.updated",
			Cluster: "mainnet-beta",
		})
	}
	st := e.GetManifestStatus(ctx)
	if verified == nil && lastErr != nil {
		return st, lastErr
	}
	return st, nil
}

// GetManifestStatus returns the custody-pinned WEN mining deployment manifest state.
func (e *Engine) GetManifestStatus(ctx context.Context) ManifestStatus {
	out := ManifestStatus{
		DevnetProgramID: custody.EffectiveDevnetProgramID(),
		Status:          "unpinned",
	}
	e.keeperMu.Lock()
	out.LastSyncAt = e.lastManifestSync
	out.Source = e.lastManifestSource
	out.LastSyncError = e.lastSyncErr
	e.keeperMu.Unlock()

	if e.custody == nil {
		return out
	}
	vm, err := e.custody.GetVerifiedMiningManifest(ctx)
	if err != nil {
		out.CompatibilityError = err.Error()
		return out
	}
	if vm == nil {
		return out
	}
	out.Pinned = true
	out.KeyID = vm.KeyID
	out.Sequence = vm.SequenceNum
	out.Status = "pinned"
	out.Compatible = vm.Compatible
	out.CompatibilityError = vm.CompatibilityError
	out.IssuedAt = vm.Payload.IssuedAt
	out.ExpiresAt = vm.Payload.ExpiresAt
	out.VerifiedAt = vm.VerifiedAt
	if cl, ok := vm.Payload.Clusters["mainnet-beta"]; ok {
		out.MainnetStatus = cl.Status
		out.MainnetProgramID = cl.ProgramID
		out.MainnetLedgerID = cl.LedgerID
		out.MainnetELFSHA256 = cl.ExpectedELFSHA256
	}
	return out
}

func (e *Engine) emitUniqueEvent(key string, ev MiningEvent) {
	nowSec := e.now().UTC().Unix()
	e.keeperMu.Lock()
	if e.emittedEvents == nil {
		e.emittedEvents = make(map[string]int64)
	}
	if prev, ok := e.emittedEvents[key]; ok && nowSec-prev < 120 {
		e.keeperMu.Unlock()
		return
	}
	if len(e.emittedEvents) > 512 {
		clear(e.emittedEvents)
	}
	e.emittedEvents[key] = nowSec
	e.keeperMu.Unlock()
	e.publish(ev)
}

func (e *Engine) reconcileWalletPending(ctx context.Context, walletID string) {
	if e.custody == nil || strings.TrimSpace(walletID) == "" {
		return
	}
	receipts, _ := e.custody.ReconcileWalletPending(custody.WithMiningRPC(ctx, e.miningRPCGate), walletID)
	_ = e.applyMiningReceipts(ctx, walletID, receipts)
}

// SelfKeeperStatus returns the latest telemetry, next Auto-Reveal timestamp, and manifest health.
func (e *Engine) SelfKeeperStatus(ctx context.Context) SelfKeeperStatus {
	e.keeperMu.Lock()
	st := e.lastKeeperStatus
	st.Traffic = e.traffic.snapshot()
	st.Running = e.keeperStarted
	st.LastManifestSyncAt = e.lastManifestSync
	if st.LastError == "" && e.lastSyncErr != "" {
		st.LastError = e.lastSyncErr
	}
	e.keeperMu.Unlock()

	if st.Cluster == "" {
		st.Cluster = "devnet"
		if e.IsMainnetEnabled(ctx) {
			if w := e.resolveMiningWallet(ctx, "mainnet-beta", ""); w != nil && w.Policy.Mining != nil && w.Policy.Mining.AllowMainnet {
				st.Cluster = "mainnet-beta"
			}
		}
	}
	if w := e.resolveMiningWallet(ctx, st.Cluster, st.WalletID); w != nil {
		st.WalletID = w.ID
		st.WalletPublicKey = w.PublicKey
		if w.Policy.Mining != nil {
			st.AutoClaim = w.Policy.Mining.AutoClaim
			st.AutoStakeWensat = w.Policy.Mining.AutoStakeWensat
			st.AllowFallbackCrank = w.Policy.Mining.AllowFallbackCrank
		}
	}
	if st.NextRevealAt == 0 {
		rt := e.CurrentRound(ctx, st.Cluster)
		var unrevealed int
		if st.WalletID != "" {
			_ = e.db.QueryRowContext(
				ctx,
				`SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND round_slot = ? AND kind = 'commit' AND revealed = 0 AND COALESCE(status, '') != 'failed'`,
				st.WalletID, int64(rt.RoundSlot),
			).Scan(&unrevealed)
		}
		st.ActiveRoundCommits = unrevealed
		if unrevealed > 0 && rt.EndsAt > revealWindowStartRemSec {
			st.NextRevealAt = rt.EndsAt - revealWindowStartRemSec
		}
	}
	ms := e.GetManifestStatus(ctx)
	st.ManifestSequence = ms.Sequence
	st.ManifestStatus = nonEmptyStr(ms.MainnetStatus, ms.Status)
	st.ManifestVerifiedAt = ms.VerifiedAt
	st.ManifestCompatible = ms.Compatible
	if st.ManifestError == "" {
		st.ManifestError = ms.CompatibilityError
	}
	if e.IsMiningEnabled() && !e.fixture {
		if err := e.CheckAutomation(ctx); err != nil {
			st.LastError = err.Error()
		}
	}
	return st
}

// TriggerSelfKeeperSweep runs one complete deterministic Self-Keeper pass across ALL active
// native RoleMining wallets (preventing 10% unrevealed forfeiture on secondary mining wallets):
// 1. Lifecycle events (`round.opened`, `round.reveal_window`, `round.settled`, `stake.matured`)
// 2. Auto-Reveal unrevealed active commits in (30s .. 58s] for EVERY mining wallet
// 3. Auto-Claim settled SOL / SAT / cbBTC (w/ solEscape) + CloseNonce(18) rent reclaim
// 4. Yield Autopilot: ActivateStake(22), ClaimStakingReward(25), optional AutoStakeWensat(21)
// 5. Optional Tier 2 Fallback Settlement Crank (>180s stalled user rounds, <=0.005 SOL/day)
// 6. Optional Post-Claim Auto-Sweep to Vault (when Policy.Sweep.Enabled on non-manual wallet)
// 7. Periodic 6h signed manifest sync
func (e *Engine) TriggerSelfKeeperSweep(ctx context.Context) (SelfKeeperStatus, error) {
	if !e.IsMiningEnabled() || (!e.IsSelfKeeperEnabled() && !e.IsMiningStopping()) {
		st := e.SelfKeeperStatus(ctx)
		st.Running = false
		if !e.IsMiningEnabled() {
			st.LastSweepSummary = "inactive"
		} else {
			st.LastSweepSummary = "standby (auto-mining disabled)"
		}
		return st, nil
	}
	// Timer, wakeups and manual sweeps must not submit the same work twice.
	if !e.keeperSweepMu.TryLock() {
		e.keeperMu.Lock()
		defer e.keeperMu.Unlock()
		return e.lastKeeperStatus, nil
	}
	defer e.keeperSweepMu.Unlock()
	nowSec := e.now().UTC().Unix()

	var targets []sweepTarget
	seenWallets := make(map[string]bool)
	if e.IsMainnetEnabled(ctx) {
		for _, mw := range e.listMiningWallets(ctx, "mainnet-beta") {
			if mw.Policy.Mining != nil && mw.Policy.Mining.Cluster == "mainnet-beta" && mw.Policy.Mining.AllowMainnet && !seenWallets[mw.ID] {
				seenWallets[mw.ID] = true
				targets = append(targets, sweepTarget{cluster: "mainnet-beta", wallet: mw})
			}
		}
	}
	for _, dw := range e.listMiningWallets(ctx, "devnet") {
		if !seenWallets[dw.ID] {
			seenWallets[dw.ID] = true
			targets = append(targets, sweepTarget{cluster: "devnet", wallet: dw})
		}
	}

	priority := e.prioritizeReveals(ctx, targets)
	e.keeperMu.Lock()
	// Sync manifest when explicit URLs are configured OR at least 1 active mining wallet exists (never burn idle HTTP/RPC on 0-wallet installs).
	dueManifest := len(e.manifestURLs) > 0 || (!e.fixture && len(targets) > 0)
	lastSync := e.lastManifestSync
	sinceSync := nowSec - lastSync
	e.keeperMu.Unlock()
	if dueManifest && (lastSync == 0 || sinceSync >= int64(e.manifestSyncInterval.Seconds())) {
		_, _ = e.SyncManifest(ctx)
	}

	primaryCluster := "devnet"
	var primaryWallet *custody.WalletPublic
	if len(targets) > 0 {
		primaryCluster = targets[0].cluster
		cp := targets[0].wallet
		primaryWallet = &cp
	}

	var summaryParts []string
	var lastErr string
	var earliestReveal int64
	var totalActiveCommits int
	var totalPendingClaims int
	anyPaused := false
	allPaused := len(targets) > 0

	// Zero active mining wallets -> check auto-drain completion if stopping, otherwise strictly 0 Solana RPC calls while idle.
	if len(targets) == 0 {
		idleSummary := "idle (0 mining wallets)"
		runningNow := false
		if e.IsMiningStopping() {
			if finalized, drainSummary, drainErr := e.maybeFinalizeAutoDrain(ctx, primaryCluster); drainSummary != "" {
				idleSummary = drainSummary
				if drainErr != nil {
					lastErr = drainErr.Error()
				}
				if finalized {
					runningNow = false
				}
			}
		} else {
			e.keeperMu.Lock()
			runningNow = e.keeperStarted && e.keeperStop != nil
			e.keeperMu.Unlock()
		}
		ms := e.GetManifestStatus(ctx)
		if lastErr == "" && ms.LastSyncError != "" {
			lastErr = ms.LastSyncError
		}
		e.keeperMu.Lock()
		if !e.IsMiningEnabled() {
			runningNow = false
		}
		st := SelfKeeperStatus{
			Running:            runningNow,
			Cluster:            primaryCluster,
			LastSweepAt:        nowSec,
			LastSweepSummary:   idleSummary,
			SweptWallets:       0,
			ManifestSequence:   ms.Sequence,
			ManifestStatus:     nonEmptyStr(ms.MainnetStatus, ms.Status),
			ManifestVerifiedAt: ms.VerifiedAt,
			ManifestCompatible: ms.Compatible,
			ManifestError:      ms.CompatibilityError,
			LastManifestSyncAt: e.lastManifestSync,
			LastError:          lastErr,
		}
		e.lastKeeperStatus = st
		e.keeperMu.Unlock()
		return st, nil
	}

	var history historySweep
	for i, tgt := range targets {
		wRes := e.sweepMiningWallet(ctx, tgt.cluster, tgt.wallet, nowSec, priority[i])
		history.add(wRes, tgt.wallet.ID, tgt.wallet.PublicKey)
		totalActiveCommits += wRes.activeCommits
		totalPendingClaims += wRes.pendingClaims
		if wRes.runtimePaused {
			anyPaused = true
		} else {
			allPaused = false
		}
		if wRes.nextReveal > 0 && (earliestReveal == 0 || wRes.nextReveal < earliestReveal) {
			earliestReveal = wRes.nextReveal
		}
		if len(wRes.summaryParts) > 0 {
			if len(targets) > 1 {
				summaryParts = append(summaryParts, fmt.Sprintf("%s: %s", nonEmptyStr(tgt.wallet.Name, tgt.wallet.ID), strings.Join(wRes.summaryParts, ", ")))
			} else {
				summaryParts = append(summaryParts, wRes.summaryParts...)
			}
		}
		if wRes.lastErr != "" {
			lastErr = wRes.lastErr
		}
	}

	if len(history.wallets) > 0 && !e.IsMiningStopping() {
		e.scheduleHistoricalRecovery(history, nowSec)
	}
	drainFinalized := false
	if e.IsMiningStopping() {
		finalized, drainSummary, drainErr := e.maybeFinalizeAutoDrain(ctx, primaryCluster)
		drainFinalized = finalized
		if drainSummary != "" {
			summaryParts = append(summaryParts, drainSummary)
		}
		if drainErr != nil && lastErr == "" {
			lastErr = drainErr.Error()
		}
	}

	summary := "idle"
	if len(summaryParts) > 0 {
		summary = strings.Join(summaryParts, "; ")
	}
	ms := e.GetManifestStatus(ctx)
	if lastErr == "" && ms.LastSyncError != "" {
		lastErr = ms.LastSyncError
	}

	e.keeperMu.Lock()
	runningNow := !drainFinalized && e.keeperStarted && e.keeperStop != nil && e.IsMiningEnabled()
	st := SelfKeeperStatus{
		Running:            runningNow,
		Cluster:            primaryCluster,
		WalletID:           "",
		NextRevealAt:       earliestReveal,
		ActiveRoundCommits: totalActiveCommits,
		PendingClaimsCount: totalPendingClaims,
		LastSweepAt:        nowSec,
		LastSweepSummary:   summary,
		SweptWallets:       len(targets),
		ManifestSequence:   ms.Sequence,
		ManifestStatus:     nonEmptyStr(ms.MainnetStatus, ms.Status),
		ManifestVerifiedAt: ms.VerifiedAt,
		ManifestCompatible: ms.Compatible,
		ManifestError:      ms.CompatibilityError,
		LastManifestSyncAt: e.lastManifestSync,
		LastError:          lastErr,
	}
	if primaryWallet != nil {
		st.WalletID = primaryWallet.ID
		st.WalletPublicKey = primaryWallet.PublicKey
		if primaryWallet.Policy.Mining != nil {
			st.AutoClaim = primaryWallet.Policy.Mining.AutoClaim
			st.AutoStakeWensat = primaryWallet.Policy.Mining.AutoStakeWensat
			st.AllowFallbackCrank = primaryWallet.Policy.Mining.AllowFallbackCrank
		}
	}
	if lastErr != "" {
		e.keeperErrStreak++
	} else {
		e.keeperErrStreak = 0
	}
	e.keeperRuntimePaused = anyPaused && allPaused
	e.keeperNeedsCadence = needsKeeperCadence(targets)
	e.lastKeeperStatus = st
	e.keeperMu.Unlock()

	return st, nil
}

type sweepTarget struct {
	cluster string
	wallet  custody.WalletPublic
}

// Prioritize deadline-sensitive reveals over manifest refresh, claims and cleanup.
// Only distinct wallets run concurrently. Keep a single global round read per
// cluster and no additional network reads when there are no pending commits.
func (e *Engine) prioritizeReveals(ctx context.Context, targets []sweepTarget) []walletSweepResult {
	results := make([]walletSweepResult, len(targets))
	if len(targets) == 0 {
		return results
	}
	rounds := make(map[string]RoundTelemetry)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 2)
	// Rotate only urgent work, preserving the primary status identity.
	start := int(e.sweepCursor % uint64(len(targets)))
	e.sweepCursor++
	for offset := range targets {
		i := (start + offset) % len(targets)
		t := targets[i]
		if ctx.Err() != nil {
			break
		}
		var pending int
		if err := e.db.QueryRowContext(ctx, `SELECT 1 FROM mining_entries WHERE wallet_id=? AND cluster=? AND kind='commit' AND revealed=0 AND COALESCE(status,'')!='failed' LIMIT 1`, t.wallet.ID, t.cluster).Scan(&pending); err != nil {
			continue
		}
		round, ok := rounds[t.cluster]
		if !ok {
			round = e.CurrentRound(ctx, t.cluster)
			rounds[t.cluster] = round
		}
		if round.RoundSlot == 0 || round.RemainingSec <= revealWindowEndRemSec || round.RemainingSec > revealWindowStartRemSec {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return results
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			results[i].revealSlot = round.RoundSlot
			remaining := round.RemainingSec
			if !e.fixture {
				remaining = round.EndsAt - e.chainNowUnix()
			}
			if remaining <= revealWindowEndRemSec || remaining > revealWindowStartRemSec {
				results[i].lastErr = "reveal window changed while waiting"
				return
			}
			// Bound queue occupancy, leaving time for the other wallets and a retry.
			budget := min(int64(8), remaining-revealWindowEndRemSec)
			revealCtx, cancel := context.WithTimeout(ctx, time.Duration(budget)*time.Second)
			defer cancel()
			e.revealWallet(revealCtx, t.cluster, t.wallet.ID, e.now().Unix(), round, e.resolveClusterBinding(revealCtx, t.cluster), &results[i])
		}()
	}
	wg.Wait()
	return results
}

// The signer refuses a second review while an earlier broadcast is unresolved.
// Only wait when another page depends on it. Never resend the first signature.
func (e *Engine) confirmRevealPage(ctx context.Context, cluster, wid string, sent *custody.LedgerEntry, jobs []groupedRevealJob) error {
	if sent == nil || sent.ID == "" || sent.TxSignature == "" || sent.WalletID != wid || sent.Cluster != cluster || sent.Operation != custody.MiningOpReveal {
		return custody.ErrAmbiguousState
	}
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	for _, delay := range []time.Duration{420 * time.Millisecond, 550 * time.Millisecond, 750 * time.Millisecond} {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		rec, err := e.custody.ReconcileLedgerEntry(custody.WithMiningRPC(ctx, e.miningRPCGate), wid, sent.ID)
		if err != nil {
			return err
		}
		if rec.ID != sent.ID || rec.WalletID != wid || rec.TxSignature != sent.TxSignature || rec.Cluster != cluster || rec.Operation != sent.Operation {
			return custody.ErrAmbiguousState
		}
		if awaitingConfirmation(&rec) {
			continue
		}
		if err := e.applyMiningReceipts(ctx, wid, []custody.LedgerEntry{rec}); err != nil {
			return err
		}
		if rec.State != custody.LedgerConfirmed {
			return errors.New("preceding reveal page failed")
		}
		for _, job := range jobs {
			if _, err := e.db.ExecContext(ctx, "UPDATE mining_entries SET revealed=1 WHERE id=? AND wallet_id=? AND cluster=? AND kind='commit' AND nonce=?", job.ID, wid, cluster, job.Nonce); err != nil {
				return err
			}
		}
		return nil
	}
	return custody.ErrAmbiguousState
}

func (e *Engine) revealWallet(ctx context.Context, cluster, wid string, nowSec int64, round RoundTelemetry, bind clusterBinding, res *walletSweepResult) {
	_ = e.db.QueryRowContext(
		ctx,
		`SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND kind = 'commit' AND revealed = 0 AND COALESCE(status, '') != 'failed'`,
		wid, cluster, int64(round.RoundSlot),
	).Scan(&res.activeCommits)
	if res.activeCommits > 0 && round.EndsAt > revealWindowStartRemSec {
		res.nextReveal = round.EndsAt - revealWindowStartRemSec
	}

	// 1. Auto-Reveal strictly inside the on-chain reveal window (30s < RemainingSec <= 58s).
	// Always decoupled from AutoClaim so turning off AutoClaim NEVER causes 10% forfeiture.
	// Scoped invalidation (wake=false) + short 6s backoff prevent 0ms spin-loops on error/slow confirm
	// while still allowing multiple retries inside the 28s reveal window.
	if res.activeCommits > 0 && round.RemainingSec > revealWindowEndRemSec && round.RemainingSec <= revealWindowStartRemSec {
		revealOpKey := fmt.Sprintf("reveal:%s:%s:%d", wid, cluster, round.RoundSlot)
		if !e.keeperOpBackedOff(revealOpKey, nowSec) {
			e.invalidateRPCCacheScoped(cluster, wid, false)
			plan, pErr := e.buildGroupedRevealRequests(ctx, wid, cluster, round.RoundSlot)
			if pErr != nil {
				res.lastErr = pErr.Error()
				e.recordKeeperOpOutcomeWithDelay(revealOpKey, false, nowSec, 6)
			} else {
				batchHadErr := false
				if plan.UnsealErr != nil {
					res.lastErr = plan.UnsealErr.Error()
					batchHadErr = true
				}
				revealedCnt := plan.AlreadyRevealed
				for i, batch := range plan.Batches {
					if ctx.Err() != nil {
						return
					}
					if !e.fixture && round.EndsAt-e.chainNowUnix() <= revealWindowEndRemSec {
						res.lastErr = "reveal window closed"
						batchHadErr = true
						break
					}
					bReq := batch.Request
					bReq.Autonomous = true
					_, revLedger, rErr := e.submitRevealBatchWithJobs(ctx, cluster, bind, bReq, batch.Jobs)
					if rErr != nil {
						res.lastErr = rErr.Error()
						batchHadErr = true
						break
					}
					if revLedger != nil && revLedger.State == custody.LedgerConfirmed {
						revealedCnt += len(batch.Jobs)
					} else if i+1 < len(plan.Batches) {
						if !awaitingConfirmation(revLedger) {
							batchHadErr = true
							res.lastErr = "preceding reveal page was not confirmed"
							break
						}
						if err := e.confirmRevealPage(ctx, cluster, wid, revLedger, batch.Jobs); err != nil {
							res.lastErr = err.Error()
							batchHadErr = true
							break
						}
						revealedCnt += len(batch.Jobs)
					}
				}
				if revealedCnt > 0 {
					res.summaryParts = append(res.summaryParts, fmt.Sprintf("revealed %d", revealedCnt))
					res.activeCommits = max(0, res.activeCommits-revealedCnt)
				}
				if res.activeCommits == 0 && !batchHadErr {
					e.recordKeeperOpOutcomeWithDelay(revealOpKey, true, nowSec, 0)
				} else {
					e.recordKeeperOpOutcomeWithDelay(revealOpKey, false, nowSec, 6)
				}
			}
		}
	}

}

type walletSweepResult struct {
	postClaim      bool
	historySlot    uint64
	historyBinding clusterBinding
	costWindowEnd  int64
	revealSlot     uint64
	summaryParts   []string
	lastErr        string
	nextReveal     int64
	activeCommits  int
	pendingClaims  int
	runtimePaused  bool
}

func (e *Engine) hasRoundParticipation(ctx context.Context, cluster string, roundSlot uint64) bool {
	if e == nil || e.db == nil || roundSlot == 0 {
		return false
	}
	normCluster := normalizeCluster(cluster)
	var exists int
	if err := e.db.QueryRowContext(ctx,
		`SELECT 1 FROM mining_entries WHERE cluster = ? AND round_slot = ? LIMIT 1`,
		normCluster, int64(roundSlot),
	).Scan(&exists); err == nil && exists == 1 {
		return true
	}
	if err := e.db.QueryRowContext(ctx,
		`SELECT 1 FROM mining_pending_commits WHERE cluster = ? AND round_slot = ? LIMIT 1`,
		normCluster, int64(roundSlot),
	).Scan(&exists); err == nil && exists == 1 {
		return true
	}
	return false
}

// Reconcile before submitting another transaction for the same wallet, even
// after a restart. Other wallets retain independent sweep and reveal windows.
func (e *Engine) pendingSettlement(ctx context.Context, cluster, wid string) (bool, error) {
	var pending bool
	err := e.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mining_entries
 WHERE wallet_id=? AND cluster=? AND kind IN ('claim_sol','claim_sat','claim_btc','claim_staking','activate_stake','stake','close_nonce')
 AND status IN ('reserved','broadcasting','broadcast','unknown'))`, wid, cluster).Scan(&pending)
	return pending, err
}

func awaitingConfirmation(entry *custody.LedgerEntry) bool {
	return entry != nil && entry.State != custody.LedgerConfirmed && entry.State != custody.LedgerFailed
}

func (res *walletSweepResult) awaitingSettlement() walletSweepResult {
	res.pendingClaims = max(1, res.pendingClaims)
	res.summaryParts = append(res.summaryParts, "settlement confirming")
	return *res
}

func (e *Engine) sweepMiningWallet(ctx context.Context, cluster string, wallet custody.WalletPublic, nowSec int64, res walletSweepResult) walletSweepResult {
	if res.revealSlot != 0 && res.activeCommits > 0 {
		return res
	}
	wid := wallet.ID
	if !e.fixture {
		e.reconcileWalletPending(ctx, wid)
		e.recoverMiningReceipts(ctx, wid)
	}
	snap := e.readSnapshot(ctx, cluster, wid)
	if snap.Runtime != nil && snap.Runtime.Paused {
		res.runtimePaused = true
	}
	round := e.roundTelemetryFromSnapshot(ctx, cluster, snap)
	bind := e.resolveClusterBinding(ctx, cluster)

	// Emit round lifecycle events.
	e.emitUniqueEvent(fmt.Sprintf("opened:%s:%d", cluster, round.RoundSlot), MiningEvent{
		Event:     "round.opened",
		Cluster:   cluster,
		RoundSlot: round.RoundSlot,
	})
	if round.RemainingSec <= 60 {
		e.emitUniqueEvent(fmt.Sprintf("reveal:%s:%d", cluster, round.RoundSlot), MiningEvent{
			Event:        "round.reveal_window",
			Cluster:      cluster,
			RoundSlot:    round.RoundSlot,
			Participated: e.hasRoundParticipation(ctx, cluster, round.RoundSlot),
		})
	}
	if round.RoundSlot > 1 && !e.fixture {
		// Reuse snap.LiveRaceRound (slot-1) already fetched by readSnapshot; only query slot-2 if not already emitted/settled.
		if snap.LiveRaceRound != nil && snap.LiveRaceRound.Stage >= 3 {
			prev1 := round.RoundSlot - 1
			e.emitUniqueEvent(fmt.Sprintf("settled:%s:%d", cluster, prev1), MiningEvent{
				Event:        "round.settled",
				Cluster:      cluster,
				RoundSlot:    prev1,
				Participated: e.hasRoundParticipation(ctx, cluster, prev1),
			})
		}
		if round.RoundSlot > 2 {
			prev2 := round.RoundSlot - 2
			evKey := fmt.Sprintf("settled:%s:%d", cluster, prev2)
			e.keeperMu.Lock()
			_, alreadyEmitted := e.emittedEvents[evKey]
			e.keeperMu.Unlock()
			if !alreadyEmitted {
				var settledStage int
				if e.db.QueryRowContext(ctx, `SELECT stage FROM mining_settled_rounds WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND round_slot = ?`,
					normalizeCluster(cluster), bind.ProgramID, bind.LedgerID, int64(prev2)).Scan(&settledStage) == nil && settledStage >= 3 {
					e.emitUniqueEvent(evKey, MiningEvent{
						Event:        "round.settled",
						Cluster:      cluster,
						RoundSlot:    prev2,
						Participated: e.hasRoundParticipation(ctx, cluster, prev2),
					})
				} else {
					tombKey := fmt.Sprintf("%s:%s:%s:%d", normalizeCluster(cluster), bind.ProgramID, bind.LedgerID, prev2)
					e.cacheMu.RLock()
					tombstoned := e.nilSlotTombstones[tombKey]
					e.cacheMu.RUnlock()
					checkKey := "prev2chk:" + evKey
					e.keeperMu.Lock()
					prevChk := e.emittedEvents[checkKey]
					dueChk := !tombstoned && (nowSec < prevChk || nowSec-prevChk >= globalSnapshotTTLSec)
					if dueChk {
						e.emittedEvents[checkKey] = nowSec
					}
					e.keeperMu.Unlock()
					if dueChk {
						if rkAddr, err := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, prev2); err == nil {
							if raws, _, _, fErr := e.fetchAccounts(ctx, cluster, wid, []string{rkAddr}); fErr == nil && len(raws) > 0 {
								if len(raws[0]) == onchain.WENMiningSpaceRound {
									if prevRk, dErr := onchain.DecodeWENMiningRound(raws[0]); dErr == nil && prevRk.Stage >= 3 {
										e.emitUniqueEvent(evKey, MiningEvent{
											Event:        "round.settled",
											Cluster:      cluster,
											RoundSlot:    prev2,
											Participated: e.hasRoundParticipation(ctx, cluster, prev2),
										})
									}
								} else if len(raws[0]) == 0 {
									e.cacheMu.Lock()
									if len(e.nilSlotTombstones) > 2048 {
										clear(e.nilSlotTombstones)
									}
									e.nilSlotTombstones[tombKey] = true
									e.cacheMu.Unlock()
								}
							}
						}
					}
				}
			}
		}
	}
	if snap.StakePos != nil && snap.StakePos.PendingStake > 0 && nowSec >= snap.StakePos.PendingMatureAt {
		e.emitUniqueEvent(fmt.Sprintf("stake_matured:%s:%d", wid, snap.StakePos.PendingMatureAt), MiningEvent{
			Event:   "stake.matured",
			Cluster: cluster,
		})
	}

	if wallet.Policy.Mining == nil {
		return res
	}
	mPol := wallet.Policy.Mining

	// Expire funding holds at cutoff. Dispatch still requires an open entry window.
	if !e.IsMiningStopping() && !wallet.Policy.Frozen && !wallet.Policy.Draining && round.RoundSlot > 0 {
		e.dispatchActiveSessionsForWallet(ctx, cluster, wallet, round, nowSec, &res)
	}

	if res.revealSlot == 0 || res.revealSlot != round.RoundSlot {
		e.revealWallet(ctx, cluster, wid, nowSec, round, bind, &res)
	}

	// Reserve the last minute before the reveal deadline for pending work.
	// Do not let claim discovery, historical repair or rent sweeps consume it.
	if res.activeCommits > 0 && round.RemainingSec > revealWindowEndRemSec && round.RemainingSec <= 90 {
		return res
	}
	// Frozen wallets still execute Step 1 Auto-Reveal (preventing 10% forfeiture), then stop here.
	if wallet.Policy.Frozen {
		return res
	}

	// A new vesting claim can return early every sweep. Keep earlier
	// finalized fees eligible even while this wallet awaits confirmation.
	// Reveal deadlines from all wallets are still applied by historySweep.
	if snap.Runtime != nil && snap.Runtime.Phase == 1 && !res.runtimePaused && receiptProgram(bind) && wallet.PublicKey != "" && !e.IsMiningStopping() {
		if round.RemainingSec > 120 {
			res.historySlot, res.historyBinding = round.RoundSlot, bind
		} else if round.RemainingSec > 0 && round.RemainingSec <= 60 && res.activeCommits == 0 {
			// The installation-wide pending check runs after every wallet.
			res.historySlot, res.historyBinding, res.costWindowEnd = round.RoundSlot, bind, round.EndsAt
		}
	}

	if pending, err := e.pendingSettlement(ctx, cluster, wid); err != nil {
		res.lastErr = err.Error()
		return res
	} else if pending {
		return res.awaitingSettlement()
	}

	// 2. Auto-Claim (SOL + Vested SAT + BTC w/ SolEscape, coalesced per page) + CloseNonce(18).
	didClaimOrUnstake := false
	var claimedSolEstLamports uint64
	items, _ := e.ListClaimableItemsForCluster(ctx, cluster, wid)
	res.pendingClaims = len(items)
	if (mPol.AutoClaim || wallet.Policy.Draining || e.IsMiningStopping()) && len(items) > 0 {
		claimedCnt := 0
		closedNonces := 0
		closedGroups := make(map[string]bool)
		for _, asset := range []string{"sol", "sat", "btc"} {
			for _, b := range coalesceClaimItemsByPage(items, asset) {
				// The protocol keeper already returns principal and full SOL
				// fallback during Devnet cleanup. Leave token claims immediate.
				if asset == "sol" && protocolPayoutWindow(cluster, round, b.RoundSlot) ||
					asset == "btc" && b.SolEscape && !b.PartialDualEscape && protocolCleanupWindow(cluster, round, b.RoundSlot) {
					continue
				}
				opKey := fmt.Sprintf("claim:%s:%s:%s:%d:%d:%d", wid, cluster, asset, b.RoundSlot, b.ShardID, b.Page)
				if e.keeperOpBackedOff(opKey, nowSec) {
					continue
				}
				createATA := asset == "sat" || (asset == "btc" && (!b.SolEscape || b.PartialDualEscape))
				if _, entry, cErr := e.SubmitClaim(ctx, ClaimRequest{
					WalletID: wid, Cluster: cluster, Asset: asset,
					RoundSlot: b.RoundSlot, ShardID: b.ShardID, Page: b.Page,
					EntryRow: b.FirstEntryRow, EntriesMask: b.EntriesMask,
					Batch: true, SolEscape: b.SolEscape, PartialDualEscape: b.PartialDualEscape,
					CreateATA:           createATA,
					Autonomous:          true,
					skipCacheInvalidate: true,
					preClaimItems:       items,
				}); cErr == nil {
					e.recordKeeperOpOutcome(opKey, true, nowSec)
					if awaitingConfirmation(entry) {
						return res.awaitingSettlement()
					}
					claimedCnt++
					didClaimOrUnstake = true
					for _, it := range items {
						if it.RoundSlot == b.RoundSlot && it.ShardID == b.ShardID && it.Page == b.Page && (b.EntriesMask&(1<<(it.EntryRow&7))) != 0 {
							if asset == "sol" {
								claimedSolEstLamports += it.SolLamports
							} else if asset == "btc" {
								claimedSolEstLamports += it.EscapeSolLamports
							}
						}
					}
				} else {
					e.recordKeeperOpOutcome(opKey, false, nowSec)
					res.lastErr = cErr.Error()
					if entry != nil || errors.Is(cErr, custody.ErrAmbiguousState) {
						return res
					}
				}
			}
		}
		for _, it := range items {
			if !it.NonceClosed && it.Nonce > 0 {
				// Let the protocol keeper finish its own cleanup before paying
				// for a competing close. Claims above remain immediate.
				if protocolCleanupWindow(cluster, round, it.RoundSlot) {
					continue
				}
				gk := fmt.Sprintf("%d:%d", it.RoundSlot, it.Nonce/64)
				if !closedGroups[gk] {
					closedGroups[gk] = true
					opKey := fmt.Sprintf("closenonce:%s:%s:%s", wid, cluster, gk)
					if e.keeperOpBackedOff(opKey, nowSec) {
						continue
					}
					if closed, err := e.confirmedNonceGroup(ctx, wid, cluster, it.RoundSlot, it.Nonce); err != nil {
						res.lastErr = err.Error()
						continue
					} else if closed {
						continue
					}
					if review, entry, nErr := e.SubmitCloseNonce(ctx, CloseNonceRequest{
						WalletID: wid, Cluster: cluster, RoundSlot: it.RoundSlot, Nonce: it.Nonce, Autonomous: true,
						skipCacheInvalidate: true,
					}); nErr == nil {
						e.recordKeeperOpOutcome(opKey, true, nowSec)
						if awaitingConfirmation(entry) {
							return res.awaitingSettlement()
						}
						closedNonces++
						didClaimOrUnstake = true
						claimedSolEstLamports += 3_000_000 // conservative upper bound for 64-nonce PDA rent reclaim
					} else {
						e.recordKeeperOpOutcome(opKey, false, nowSec)
						// Keep enough context after the next clean sweep clears LastError.
						// Never journal provider messages, wallet IDs or signatures.
						slog.Warn("mining nonce close failed", "round", it.RoundSlot, "reviewPrepared", review.ID != "", "ledgerReturned", entry != nil, "policyDenied", errors.Is(nErr, custody.ErrPolicyDenied), "timeout", errors.Is(nErr, context.DeadlineExceeded))
						res.lastErr = fmt.Sprintf("close nonce for round #%d: %v", it.RoundSlot, nErr)
					}
				}
			}
		}
		if claimedCnt > 0 || closedNonces > 0 {
			e.invalidateRPCCacheScoped(cluster, wid, false)
			if !e.fixture {
				e.reconcileWalletPending(ctx, wid)
			}
		}
		if claimedCnt > 0 {
			res.summaryParts = append(res.summaryParts, fmt.Sprintf("claimed %d", claimedCnt))
		}
		if closedNonces > 0 {
			res.summaryParts = append(res.summaryParts, fmt.Sprintf("closed %d nonces", closedNonces))
		}
	}

	// 3. Yield Autopilot (zero-principal ActivateStake + ClaimStakingReward; opt-in AutoStakeWensat).
	if mPol.AutoClaim && snap.StakePos != nil {
		if snap.StakePos.PendingStake > 0 && nowSec >= snap.StakePos.PendingMatureAt {
			if _, entry, sErr := e.submitStakingOpWithAuth(ctx, StakeActionRequest{WalletID: wid, Cluster: cluster}, custody.MiningOpActivateStake, "activate_stake", true, ""); sErr == nil {
				if awaitingConfirmation(entry) {
					return res.awaitingSettlement()
				}
				res.summaryParts = append(res.summaryParts, "activated stake")
				if !e.fixture {
					e.reconcileWalletPending(ctx, wid)
				}
			} else {
				res.lastErr = sErr.Error()
			}
		}
		var rtPhase uint8
		if snap.Runtime != nil {
			rtPhase = snap.Runtime.Phase
		}
		if computeClaimableStakingBtcAtomsForPhase(snap.Staking, snap.StakePos, nowSec, rtPhase) > 0 {
			if _, entry, sErr := e.submitStakingOpWithAuth(ctx, StakeActionRequest{WalletID: wid, Cluster: cluster, CreateATA: true}, custody.MiningOpClaimStaking, "claim_staking", true, ""); sErr == nil {
				if awaitingConfirmation(entry) {
					return res.awaitingSettlement()
				}
				res.summaryParts = append(res.summaryParts, "claimed staking btc")
				didClaimOrUnstake = true
				if !e.fixture {
					e.reconcileWalletPending(ctx, wid)
				}
			} else {
				res.lastErr = sErr.Error()
			}
		}
	}
	if mPol.AutoStakeWensat && !e.IsMiningStopping() && !wallet.Policy.Draining && wallet.Policy.ApprovalMode == custody.ApprovalBoundedAuto && snap.WalletSat >= 1.0 {
		if _, entry, sErr := e.submitStakingOpWithAuth(ctx, StakeActionRequest{WalletID: wid, Cluster: cluster, AmountSAT: float64(uint64(snap.WalletSat))}, custody.MiningOpStake, "stake", true, ""); sErr == nil {
			if awaitingConfirmation(entry) {
				return res.awaitingSettlement()
			}
			res.summaryParts = append(res.summaryParts, fmt.Sprintf("auto-staked %d SAT", uint64(snap.WalletSat)))
			if !e.fixture {
				e.reconcileWalletPending(ctx, wid)
			}
		} else {
			res.lastErr = sErr.Error()
		}
	}

	// 4. Opt-in Tier 2 Fallback Settlement Crank (>180s stalled round where this wallet committed).
	if mPol.AllowFallbackCrank {
		rows, fErr := e.db.QueryContext(ctx, `
SELECT DISTINCT round_slot FROM mining_entries
WHERE wallet_id = ? AND cluster = ? AND kind = 'commit' AND round_slot < ?
ORDER BY round_slot DESC LIMIT 4`,
			wid, cluster, int64(round.RoundSlot),
		)
		if fErr == nil {
			var rawSlots []uint64
			for rows.Next() {
				var sl uint64
				if rows.Scan(&sl) == nil {
					rawSlots = append(rawSlots, sl)
				}
			}
			_ = rows.Close()
			var slots []uint64
			for _, sl := range rawSlots {
				var settledStage int
				if e.db.QueryRowContext(ctx, `SELECT stage FROM mining_settled_rounds WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND round_slot = ?`,
					normalizeCluster(cluster), bind.ProgramID, bind.LedgerID, int64(sl)).Scan(&settledStage) == nil && settledStage >= 3 {
					continue
				}
				slots = append(slots, sl)
			}
			if len(slots) > 0 {
				cachedRounds := make(map[uint64]onchain.WENMiningRoundAccount, len(slots))
				candAddrBySlot := make(map[uint64]string, len(slots))
				candAddrs := make([]string, 0, len(slots))
				candFetchSlots := make([]uint64, 0, len(slots))
				for _, candSlot := range slots {
					rkAddr, err := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, candSlot)
					if err != nil {
						continue
					}
					// Reuse already-fetched snap.LiveRaceRound for slot-1 to avoid redundant RPC every 10s.
					if snap.LiveRaceRound != nil && snap.LiveRaceRound.Slot == candSlot {
						lr := *snap.LiveRaceRound
						expectedEnd := lr.Start + onchain.WENMiningRoundIntervalSec
						if lr.Stage >= 3 || expectedEnd <= 0 || nowSec-expectedEnd <= 180 {
							continue
						}
						cachedRounds[candSlot] = lr
						candAddrBySlot[candSlot] = rkAddr
						continue
					}
					// Also skip fetching slot-1 before its 180s grace window has elapsed when current round start is known.
					if snap.RoundSlot > 0 && candSlot == snap.RoundSlot-1 && snap.Round != nil && snap.Round.Slot == snap.RoundSlot && snap.Round.Start > 0 && nowSec-snap.Round.Start <= 180 {
						continue
					}
					candAddrBySlot[candSlot] = rkAddr
					candAddrs = append(candAddrs, rkAddr)
					candFetchSlots = append(candFetchSlots, candSlot)
				}
				if len(candAddrs) > 0 {
					if raws, _, _, rErr := e.fetchAccounts(ctx, cluster, wid, candAddrs); rErr == nil {
						for idx, candSlot := range candFetchSlots {
							if idx >= len(raws) || len(raws[idx]) != onchain.WENMiningSpaceRound {
								continue
							}
							rk, dErr := onchain.DecodeWENMiningRound(raws[idx])
							if dErr != nil || rk.Stage >= 3 {
								continue
							}
							expectedEnd := rk.Start + onchain.WENMiningRoundIntervalSec
							if expectedEnd <= 0 || nowSec-expectedEnd <= 180 {
								continue
							}
							cachedRounds[candSlot] = rk
						}
					}
				}
				for _, candSlot := range slots {
					rk, ok := cachedRounds[candSlot]
					if !ok {
						continue
					}
					alts := e.loadClusterALT(ctx, cluster, wid, bind)
					req, ok := e.planTier2FallbackStepWithALT(ctx, cluster, wid, bind.ProgramID, candAddrBySlot[candSlot], candSlot, rk, snap.Runtime, alts)
					if !ok {
						continue
					}
					if _, _, crErr := e.SubmitFallbackSettle(ctx, req); crErr == nil {
						res.summaryParts = append(res.summaryParts, fmt.Sprintf("fallback %s #%d", req.FallbackStep, candSlot))
						if !e.fixture {
							e.reconcileWalletPending(ctx, wid)
						}
					} else {
						res.lastErr = crErr.Error()
					}
					break
				}
			}
		}
	}

	// 4b. Autonomous Self-Keeper Public OpenRound (waits >= cut+15s for non-admin wallets).
	if mPol.AllowSelfKeeper && !res.runtimePaused && !e.IsMiningStopping() {
		if openReq, ok := e.planPublicOpenRoundStep(ctx, cluster, wid, wallet.PublicKey, bind, snap, nowSec); ok {
			opKey := fmt.Sprintf("openround:%s:%s:%d", wid, cluster, openReq.RoundSlot)
			if !e.keeperOpBackedOff(opKey, nowSec) {
				if _, _, oErr := e.SubmitOpenRound(ctx, openReq); oErr == nil {
					e.recordKeeperOpOutcome(opKey, true, nowSec)
					res.summaryParts = append(res.summaryParts, fmt.Sprintf("opened round #%d", openReq.RoundSlot))
					if !e.fixture {
						e.reconcileWalletPending(ctx, wid)
					}
				} else {
					e.recordKeeperOpOutcome(opKey, false, nowSec)
					res.lastErr = oErr.Error()
				}
			}
		}
	}

	// 4c. Standalone Oracle Relay (SubmitPriceWindow Tag 8 during [start+2, +30) & [start+602, +660)).
	if (mPol.AllowSelfKeeper || mPol.AllowFallbackCrank) && !res.runtimePaused {
		e.runOracleRelayPass(ctx, cluster, wid, bind, snap, nowSec, &res)
	}

	// 4d. Round Rent Reclamation on settled rounds (Stage 4) owned by this wallet as RentPayer.
	if mPol.AllowSelfKeeper && !res.runtimePaused && wallet.PublicKey != "" {
		e.runReclaimRentPass(ctx, cluster, wid, wallet.PublicKey, bind, snap, nowSec, &res)
	}

	if !res.runtimePaused && round.RemainingSec > 120 && !e.IsMiningStopping() {
		if cluster == "devnet" && receiptProgram(bind) && wallet.PublicKey != "" {
			// pendingClaims describes the pre-submit snapshot. Check the durable
			// result too, including confirmations reconciled on a later sweep.
			res.postClaim = e.recentSettlementConfirmed(ctx, cluster, wid, round.RoundSlot, nowSec)
			if res.pendingClaims == 0 || res.postClaim {
				res.historySlot = round.RoundSlot
				res.historyBinding = bind
			}
		}
	}

	// 5. Post-Claim Auto-Sweep to Vault when enabled on non-manual wallet policy.
	// Guarded so idle wallets NEVER burn 10-credit Helius DAS getAssetsByOwner every 10s:
	// only check PlanWalletSweep right after a claim/unstake OR once every 15 minutes (and pre-check snap.WalletSol first!).
	if wallet.Policy.Sweep != nil && wallet.Policy.Sweep.Enabled && wallet.Policy.ApprovalMode != custody.ApprovalManualReview && e.custody != nil {
		e.keeperMu.Lock()
		lastCheck := e.lastSweepCheckAt[wid]
		e.keeperMu.Unlock()
		dueSweep := didClaimOrUnstake || (lastCheck > 0 && nowSec-lastCheck >= autoSweepFallbackIntervalSec)
		// Also run if we have never checked yet AND snap.WalletSol already exceeds the trigger (or tokens sweep enabled).
		if !dueSweep && lastCheck == 0 {
			if snap.WalletSol > 0 {
				solLamports := uint64(math.Round(snap.WalletSol * 1e9))
				if wallet.Policy.Sweep.TriggerAboveLamports > 0 && solLamports > wallet.Policy.Sweep.TriggerAboveLamports {
					dueSweep = true
				}
			} else if e.fixture {
				dueSweep = true
			}
			if !dueSweep {
				e.keeperMu.Lock()
				e.lastSweepCheckAt[wid] = nowSec
				e.keeperMu.Unlock()
			}
		}
		if dueSweep && !wallet.Policy.Sweep.SweepTokens && !e.fixture && wallet.Policy.Sweep.TriggerAboveLamports > 0 && (snap.WalletSolLamports > 0 || snap.WalletSol > 0) {
			solLamports := snap.WalletSolLamports
			if solLamports == 0 {
				solLamports = uint64(math.Round(snap.WalletSol * 1e9))
			}
			estLamports := solLamports + claimedSolEstLamports
			if estLamports <= wallet.Policy.Sweep.TriggerAboveLamports {
				dueSweep = false
				e.keeperMu.Lock()
				e.lastSweepCheckAt[wid] = nowSec
				e.keeperMu.Unlock()
			}
		}
		if dueSweep {
			e.keeperMu.Lock()
			e.lastSweepCheckAt[wid] = nowSec
			e.keeperMu.Unlock()
		}
		if dueSweep {
			if plan, pErr := e.custody.PlanWalletSweep(custody.WithMiningRPC(ctx, e.miningRPCGate), wid); pErr == nil && plan.Eligible && plan.Destination != "" {
				reconcileSweep := func(entry custody.LedgerEntry) {
					if entry.ID == "" || entry.State == custody.LedgerConfirmed || entry.State == custody.LedgerFailed {
						return
					}
					deadline := time.Now().Add(20 * time.Second)
					pollDelays := []time.Duration{1 * time.Second, 2 * time.Second, 3 * time.Second}
					for attempt := 0; time.Now().Before(deadline) && ctx.Err() == nil; attempt++ {
						if rec, err := e.custody.ReconcileLedgerEntry(custody.WithMiningRPC(ctx, e.miningRPCGate), wid, entry.ID); err == nil {
							if rec.State == custody.LedgerConfirmed || rec.State == custody.LedgerFailed {
								return
							}
						}
						delay := pollDelays[min(attempt, len(pollDelays)-1)]
						select {
						case <-ctx.Done():
							return
						case <-time.After(delay):
						}
					}
				}
				sweptCount := 0
				if plan.SweepLamports > 0 {
					if rev, rErr := e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
						WalletID:    wid,
						Operation:   "solana.nativeTransfer",
						Destination: plan.Destination,
						AmountRaw:   plan.SweepLamports,
						IsBotOrAuto: true,
					}); rErr == nil && rev.SimulationOK {
						if led, eErr := e.executeNativeReview(ctx, wid, rev.ID, "self-keeper:auto-sweep"); eErr == nil {
							sweptCount++
							if len(plan.TokenSweeps) > 0 {
								reconcileSweep(led)
							}
						}
					}
				}
				for idx, tok := range plan.TokenSweeps {
					if tok.AmountRaw == 0 {
						continue
					}
					if rev, rErr := e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
						WalletID:      wid,
						Operation:     "solana.splTransferChecked",
						Destination:   plan.Destination,
						Mint:          tok.Mint,
						TokenProgram:  tok.TokenProgram,
						Decimals:      tok.Decimals,
						AmountRaw:     tok.AmountRaw,
						CreateDestATA: true,
						IsBotOrAuto:   true,
					}); rErr == nil && rev.SimulationOK {
						if led, eErr := e.executeNativeReview(ctx, wid, rev.ID, "self-keeper:auto-sweep"); eErr == nil {
							sweptCount++
							if idx+1 < len(plan.TokenSweeps) {
								reconcileSweep(led)
							}
						}
					}
				}
				if sweptCount > 0 {
					res.summaryParts = append(res.summaryParts, fmt.Sprintf("swept %d to vault", sweptCount))
				}
			}
		}
	}

	return res
}

// planTier2FallbackStep determines the next exact on-chain settlement instruction for a stalled
// round (>180s post-end) matching token/sat settlement.rs:
//
//	Stage 0: MergeShardsBatch(38) until MergedShardsMask == fullMask, then BeginSettlement(9)
//	Stage 1: ScanPagesBatch(40) per active unscanned shard (or unsharded Scanned/8)
//	Stage 2: AllocatePagesBatch(41) per active unallocated shard (or unsharded Allocated/8),
//	         then FinishSettlement(12): Normal rounds (OriginalPhase==1) decouple from
//	         PreviousSlot once Runtime.Phase != 0 && != 2; Bootstrap rounds still require
//	         PreviousSlot == Runtime.SettledSlot.
func (e *Engine) loadClusterALT(ctx context.Context, cluster, walletID string, bind clusterBinding) []onchain.AddressLookupTable {
	if bind.Manifest == nil {
		return nil
	}
	cl, ok := bind.Manifest.Payload.Clusters[normalizeCluster(cluster)]
	if !ok {
		return nil
	}
	altKey := strings.TrimSpace(cl.LookupTable)
	if altKey == "" {
		return nil
	}
	cacheKey := normalizeCluster(cluster) + ":" + altKey
	e.cacheMu.RLock()
	cached := e.altCache[cacheKey]
	e.cacheMu.RUnlock()
	if len(cached) > 0 {
		return []onchain.AddressLookupTable{{AccountKey: altKey, Addresses: append([]string(nil), cached...)}}
	}
	raws, _, _, err := e.fetchAccounts(ctx, cluster, walletID, []string{altKey})
	if err != nil || len(raws) == 0 || len(raws[0]) == 0 {
		return nil
	}
	addrs, dErr := custody.DecodeAddressLookupTableData(raws[0])
	if dErr != nil || len(addrs) == 0 {
		return nil
	}
	e.cacheMu.Lock()
	e.altCache[cacheKey] = append([]string(nil), addrs...)
	e.cacheMu.Unlock()
	return []onchain.AddressLookupTable{{AccountKey: altKey, Addresses: addrs}}
}

func (e *Engine) planTier2FallbackStep(
	ctx context.Context,
	cluster, walletID, prog, rkAddr string,
	slot uint64,
	rk onchain.WENMiningRoundAccount,
	rt *onchain.WENMiningRuntimeAccount,
) (FallbackSettleRequest, bool) {
	return e.planTier2FallbackStepWithALT(ctx, cluster, walletID, prog, rkAddr, slot, rk, rt, nil)
}

func (e *Engine) planTier2FallbackStepWithALT(
	ctx context.Context,
	cluster, walletID, prog, rkAddr string,
	slot uint64,
	rk onchain.WENMiningRoundAccount,
	rt *onchain.WENMiningRuntimeAccount,
	alts []onchain.AddressLookupTable,
) (FallbackSettleRequest, bool) {
	base := FallbackSettleRequest{
		WalletID:   walletID,
		Cluster:    cluster,
		RoundSlot:  slot,
		ShardID:    onchain.WENMiningUnshardedShardID,
		Autonomous: true,
	}

	switch rk.Stage {
	case 0:
		if rk.ShardCount > 0 {
			var fullMask uint32
			if rk.ShardCount >= 32 {
				fullMask = 0xFFFFFFFF
			} else {
				fullMask = (uint32(1) << rk.ShardCount) - 1
			}
			if rk.MergedShardsMask != fullMask {
				unmerged := make([]uint8, 0, int(rk.ShardCount))
				for sid := uint8(0); sid < rk.ShardCount; sid++ {
					if (rk.MergedShardsMask & (uint32(1) << sid)) == 0 {
						unmerged = append(unmerged, sid)
					}
				}
				if len(unmerged) > 0 {
					capShards := 8
					if len(alts) > 0 {
						capShards = 16
						base.AddressLookupTables = alts
					}
					if len(unmerged) > capShards {
						unmerged = unmerged[:capShards]
					}
					base.FallbackStep = "merge_shards"
					base.ShardID = unmerged[0]
					base.ShardIDs = unmerged
					return base, true
				}
			}
		}
		base.FallbackStep = "begin"
		return base, true

	case 1:
		// Bootstrap rounds enforce previous_slot == rt.settled_slot on the final ScanPagesBatch (settlement.rs:100).
		predecessorSettled := rk.PreviousSlot == nil || (rt != nil && rt.SettledSlot != nil && *rk.PreviousSlot == *rt.SettledSlot)
		if rk.ShardCount > 0 {
			sid, startPg, pgCnt, ok := e.nextPendingShardPageBatch(ctx, cluster, walletID, prog, rkAddr, rk, false)
			if !ok {
				return FallbackSettleRequest{}, false
			}
			pendingShards := rk.ActiveShardsMask &^ rk.ScannedShardsMask
			isLastShard := pendingShards == (uint32(1) << sid)
			if rk.OriginalPhase == 0 && isLastShard && !predecessorSettled {
				return FallbackSettleRequest{}, false
			}
			base.FallbackStep = "scan_pages"
			base.ShardID = sid
			base.StartPage = startPg
			base.PageCount = pgCnt
			return base, true
		}
		if rk.Scanned >= rk.Count {
			return FallbackSettleRequest{}, false
		}
		totalPages := (rk.Count + uint32(onchain.WENMiningPageEntries) - 1) / uint32(onchain.WENMiningPageEntries)
		startPg := rk.Scanned / uint32(onchain.WENMiningPageEntries)
		if startPg >= totalPages {
			return FallbackSettleRequest{}, false
		}
		pgCnt := min(uint32(8), totalPages-startPg)
		if rk.OriginalPhase == 0 && startPg+pgCnt >= totalPages && !predecessorSettled {
			return FallbackSettleRequest{}, false
		}
		base.FallbackStep = "scan_pages"
		base.ShardID = onchain.WENMiningUnshardedShardID
		base.StartPage = startPg
		base.PageCount = pgCnt
		return base, true

	case 2:
		if rk.ShardCount > 0 {
			if rk.AllocatedShardsMask != rk.ActiveShardsMask {
				sid, startPg, pgCnt, ok := e.nextPendingShardPageBatch(ctx, cluster, walletID, prog, rkAddr, rk, true)
				if !ok {
					return FallbackSettleRequest{}, false
				}
				base.FallbackStep = "allocate_pages"
				base.ShardID = sid
				base.StartPage = startPg
				base.PageCount = pgCnt
				return base, true
			}
		} else if rk.Allocated < rk.Count {
			totalPages := (rk.Count + uint32(onchain.WENMiningPageEntries) - 1) / uint32(onchain.WENMiningPageEntries)
			startPg := rk.Allocated / uint32(onchain.WENMiningPageEntries)
			if startPg >= totalPages {
				return FallbackSettleRequest{}, false
			}
			base.FallbackStep = "allocate_pages"
			base.ShardID = onchain.WENMiningUnshardedShardID
			base.StartPage = startPg
			base.PageCount = min(uint32(8), totalPages-startPg)
			return base, true
		}
		// Wave 3 settlement.rs HoL decoupling:
		// - Normal rounds (OriginalPhase == 1): only require rt.Phase != 0 && rt.Phase != 2 (no PreviousSlot lock).
		// - Bootstrap rounds (OriginalPhase == 0): still require PreviousSlot == Runtime.SettledSlot.
		if rk.OriginalPhase == 1 {
			if rt == nil || rt.Phase == 0 || rt.Phase == 2 {
				return FallbackSettleRequest{}, false
			}
		} else if rk.PreviousSlot != nil {
			if rt == nil || rt.SettledSlot == nil || *rk.PreviousSlot != *rt.SettledSlot {
				return FallbackSettleRequest{}, false
			}
		}
		base.FallbackStep = "finish"
		return base, true

	default:
		return FallbackSettleRequest{}, false
	}
}

func (e *Engine) nextPendingShardPageBatch(
	ctx context.Context,
	cluster, walletID, prog, rkAddr string,
	rk onchain.WENMiningRoundAccount,
	allocate bool,
) (uint8, uint32, uint32, bool) {
	doneMask := rk.ScannedShardsMask
	if allocate {
		doneMask = rk.AllocatedShardsMask
	}
	pendingMask := rk.ActiveShardsMask &^ doneMask
	if pendingMask == 0 {
		return 0, 0, 0, false
	}
	var sids []uint8
	var addrs []string
	for sid := uint8(0); sid < rk.ShardCount; sid++ {
		if (pendingMask & (uint32(1) << sid)) == 0 {
			continue
		}
		if shAddr, err := onchain.WENMiningShardPDA(prog, rkAddr, sid); err == nil {
			sids = append(sids, sid)
			addrs = append(addrs, shAddr)
		}
	}
	if len(addrs) == 0 {
		return 0, 0, 0, false
	}
	raws, _, _, err := e.fetchAccounts(ctx, cluster, walletID, addrs)
	if err != nil {
		return 0, 0, 0, false
	}
	for idx, raw := range raws {
		if idx >= len(sids) || len(raw) != onchain.WENMiningSpaceRoundShard {
			continue
		}
		sh, dErr := onchain.DecodeWENMiningRoundShard(raw)
		if dErr != nil || sh.Count == 0 {
			continue
		}
		totalPages := (sh.Count + uint32(onchain.WENMiningPageEntries) - 1) / uint32(onchain.WENMiningPageEntries)
		startPg := sh.ScannedPages
		if allocate {
			startPg = sh.AllocatedPages
		}
		if startPg >= totalPages {
			continue
		}
		return sh.ShardID, startPg, min(uint32(8), totalPages-startPg), true
	}
	return 0, 0, 0, false
}

// dispatchActiveSessionsForWallet executes scheduled multi-round (2r+) and future-scheduled (1r Next/+2)
// mining_sessions autonomously during the open entry window (RemainingSec > 65s) with strict per-slot
// idempotency, budget/balance safety guards, and auto-completion.
func (e *Engine) dispatchActiveSessionsForWallet(
	ctx context.Context,
	cluster string,
	wallet custody.WalletPublic,
	round RoundTelemetry,
	nowSec int64,
	res *walletSweepResult,
) {
	sessions, err := e.ListSessionsForWallet(ctx, wallet.ID)
	if err != nil || len(sessions) == 0 {
		return
	}
	saveSession := func(rec SessionRecord) {
		rec.UpdatedAt = nowSec
		up, mErr := json.Marshal(rec)
		if mErr != nil {
			return
		}
		result, err := e.db.ExecContext(ctx, `UPDATE mining_sessions SET status = ?, payload_json = ?, updated_at = ? WHERE id = ? AND status='active'`, rec.Status, string(up), rec.UpdatedAt, rec.ID)
		if err != nil {
			res.lastErr = err.Error()
			return
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return
		}
		e.publish(MiningEvent{Event: "session.updated", Cluster: rec.Cluster, SessionID: rec.ID, RoundSlot: round.RoundSlot})
	}

	for _, sess := range sessions {
		if sess.Status != "active" || normalizeCluster(sess.Cluster) != normalizeCluster(cluster) {
			continue
		}
		// Closing the entry window must never turn a missed allocation into
		// a new slot. Preserve the reason even if the keeper missed the cutoff sweep.
		if h := sess.FundingHold; h != nil {
			if h.RoundSlot > round.RoundSlot {
				continue
			}
			if h.RoundSlot < round.RoundSlot || round.RemainingSec <= sessionEntryCutoffSec {
				sess.FundingHold = nil
				sess.LastLowSOLRound = h.RoundSlot
				sess.LastDecision = fmt.Sprintf("Skipped #%d · Low SOL", h.RoundSlot)
				if len(sess.SelectedSlots) > 0 && !slices.ContainsFunc(sess.SelectedSlots, func(slot uint64) bool {
					return slot > round.RoundSlot || slot == round.RoundSlot && round.RemainingSec > sessionEntryCutoffSec
				}) {
					sess.Status = "closed"
				}
				saveSession(sess)
				if sess.Status == "closed" {
					continue
				}
			}
		}
		if round.RemainingSec <= sessionEntryCutoffSec {
			continue
		}
		if !IsAutoSessionMode(sess.Mode) {
			msg := "Manual session — awaiting owner execution"
			if sess.LastDecision != msg {
				sess.LastDecision = msg
				saveSession(sess)
			}
			continue
		}
		if sess.SessionPolicyHash != "" && (wallet.Policy.PolicyHash != sess.SessionPolicyHash || wallet.Policy.Mining == nil || !wallet.Policy.Mining.AllowPasswordlessSessions || wallet.Policy.ExpiresAt > 0 && wallet.Policy.ExpiresAt <= nowSec) {
			sess.Status = "stopped"
			sess.FundingHold = nil
			sess.LastDecision = "Wallet policy changed or expired. Review a new schedule."
			saveSession(sess)
			continue
		}
		if sess.RoundsCount > 0 && sess.RoundsPlayed >= sess.RoundsCount {
			sess.Status = "closed"
			sess.LastDecision = "Completed all scheduled rounds"
			saveSession(sess)
			continue
		}
		if sess.LastRoundSlot == round.RoundSlot {
			continue
		}

		// Determine if current open round.RoundSlot is scheduled for this session.
		inSchedule := true
		hasFutureSlots := false
		if len(sess.SelectedSlots) > 0 {
			inSchedule = false
			for _, sl := range sess.SelectedSlots {
				if sl == round.RoundSlot {
					inSchedule = true
				} else if sl > round.RoundSlot {
					hasFutureSlots = true
				}
			}
			if !inSchedule && !hasFutureSlots {
				sess.Status = "closed"
				sess.LastDecision = "All scheduled slots elapsed"
				saveSession(sess)
				continue
			}
		}
		if !inSchedule {
			continue
		}

		// Require bounded_auto wallet policy for autonomous session commits (semi_auto permits Auto-Claim only).
		if wallet.Policy.ApprovalMode != custody.ApprovalBoundedAuto {
			msg := "Waiting for Auto with limits (bounded_auto) wallet mode"
			if sess.LastDecision != msg {
				sess.LastDecision = msg
				saveSession(sess)
			}
			continue
		}

		if h := sess.FundingHold; h != nil {
			if nowSec < h.RetryAt {
				res.summaryParts = append(res.summaryParts, sess.LastDecision)
				continue
			}
			// The next decision supersedes the old quote, including any strategy guard.
			sess.FundingHold = nil
		}

		// Evaluate StopOnReversal after at least 1 committed round if the most recent settled outcome reversed
		// against a directional session bias (>50% weight bearish vs bullish settle, or vice versa).
		if sess.StopOnReversal && sess.RoundsPlayed > 0 {
			if settledSlot, winRange, moveBps, ok := e.latestSettledOutcome(ctx, cluster); ok && settledSlot >= sess.StartSlot {
				wBps := BucketsFromCurve(sess.Curve)
				bearBps := int(wBps[0]) + int(wBps[1])
				bullBps := int(wBps[3]) + int(wBps[4])
				reversed := (bearBps > 5000 && winRange >= 3) || (bullBps > 5000 && winRange <= 1)
				if reversed {
					sess.Status = "stopped"
					sess.LastDecision = fmt.Sprintf("Stopped by reversal guard after round #%d (%+dbps)", settledSlot, moveBps)
					saveSession(sess)
					continue
				}
			}
		}

		// Enforce fixed session deposit budget unless RollingBudget is enabled.
		if !sess.RollingBudget && sess.DepositSOL > 0 && sess.TotalCommitted+sess.PerRoundSOL > sess.DepositSOL+1e-6 {
			sess.Status = "closed"
			sess.LastDecision = "Session budget completed"
			saveSession(sess)
			continue
		}

		// News shock catalyst guard: pause new auto-commits on critical shock (reveals/claims still run above).
		shock := e.ActiveNewsShock()
		if shock != nil && shock.Action == "pause" {
			msg := fmt.Sprintf("Paused by BTC news guard (%s)", shock.Severity)
			if sess.LastDecision != msg {
				sess.LastDecision = msg
				saveSession(sess)
			}
			continue
		}

		// Dynamic wen-strategy-pipeline/1 evaluation: check sessionWindow, everyN cadence,
		// maxDrawdownSol circuit breaker, and select live curve weights from 10m BTC candles.
		var savedStrat SavedStrategy
		if strings.HasPrefix(sess.StrategyID, "strat-") {
			var found bool
			savedStrat, found = e.GetSavedStrategy(ctx, sess.StrategyID)
			if !found || sess.StrategyVersion == 0 || savedStrat.UpdatedAt != sess.StrategyVersion {
				const msg = "Saved strategy changed or unavailable. Review before resuming."
				if sess.LastDecision != msg {
					sess.LastDecision = msg
					saveSession(sess)
				}
				continue
			}
		}
		commitCurve := sess.Curve
		pipelineBranch := ""
		pipelinePreset := ""
		if sess.Pipeline != nil {
			pipe := SanitizePipeline(*sess.Pipeline)
			if !IsInSessionWindow(nowSec, pipe.Schedule.SessionWindow) {
				msg := fmt.Sprintf("Paused outside %s UTC window", strings.ToUpper(pipe.Schedule.SessionWindow))
				if sess.LastDecision != msg {
					sess.LastDecision = msg
					saveSession(sess)
				}
				continue
			}
			if len(sess.SelectedSlots) == 0 && pipe.Schedule.EveryN > 1 {
				base := sess.StartSlot
				if base == 0 {
					base = round.RoundSlot
				}
				if round.RoundSlot >= base && (round.RoundSlot-base)%uint64(pipe.Schedule.EveryN) != 0 {
					continue
				}
			}
			if pipe.Sizing.MaxDrawdownSol != nil && *pipe.Sizing.MaxDrawdownSol > 0 {
				realizedDD, totalClaimedSOL, settledRounds := e.sessionRealizedDrawdownSOL(ctx, cluster, wallet.ID, sess, round.RoundSlot)
				if totalClaimedSOL > sess.TotalClaimedSOL {
					sess.TotalClaimedSOL = totalClaimedSOL
					saveSession(sess)
				}
				if settledRounds > 0 && realizedDD >= *pipe.Sizing.MaxDrawdownSol {
					sess.Status = "stopped"
					sess.LastDecision = fmt.Sprintf("Stopped by max drawdown guard (%.3f >= %.3f SOL across %d settled rounds)", realizedDD, *pipe.Sizing.MaxDrawdownSol, settledRounds)
					saveSession(sess)
					continue
				}
			}
			var bars []CandleBar
			if cResp, cErr := e.GetCandles(ctx, "10m", 96); cErr == nil && len(cResp.Candles) > 0 {
				// Slice strictly to closed 10m bars before the current round start so in-progress candles never cause intra-bar signal flicker.
				cutoffSec := round.EndsAt - onchain.WENMiningRoundIntervalSec
				if cutoffSec <= 0 {
					cutoffSec = nowSec
				}
				closed := make([]CandleBar, 0, len(cResp.Candles))
				for _, b := range cResp.Candles {
					if b.Time+onchain.WENMiningRoundIntervalSec <= cutoffSec {
						closed = append(closed, b)
					}
				}
				if len(closed) >= 22 {
					bars = closed
				} else {
					bars = cResp.Candles
				}
			}
			eval := EvaluatePipelineLive(pipe, bars, round.InnerBps, round.OuterBps)
			commitCurve = WeightsBpsToCurve(eval.RecommendedWeights)
			pipelineBranch = eval.ActiveBranch
			pipelinePreset = eval.PresetKey
		} else if sess.StrategyID != "" {
			if len(savedStrat.UTCWindows) > 0 || len(savedStrat.Conditions) > 0 || len(savedStrat.Rules) > 0 || savedStrat.Schedule != nil {
				if okGate, skipReason := e.checkSavedStrategyScheduleGate(ctx, wallet.ID, cluster, sess, savedStrat.Name, savedStrat.Schedule, round.RoundSlot, nowSec); !okGate {
					if sess.LastDecision != skipReason {
						sess.LastDecision = skipReason
						saveSession(sess)
					}
					continue
				}
				if !isInUTCWindows(nowSec, savedStrat.UTCWindows) {
					msg := fmt.Sprintf("Paused outside %s UTC window", savedStrat.Name)
					if sess.LastDecision != msg {
						sess.LastDecision = msg
						saveSession(sess)
					}
					continue
				}
				streak, _ := e.ListStreak(ctx, 144)
				priorMoves := make([]float64, 0, len(streak))
				for _, s := range streak {
					priorMoves = append(priorMoves, float64(s.MoveBps))
				}
				if len(savedStrat.Conditions) > 0 && !evalStrategyConditions(savedStrat.Conditions, priorMoves) {
					msg := fmt.Sprintf("Skipped #%d: entry filter not met (%s)", round.RoundSlot, savedStrat.Name)
					if sess.LastDecision != msg {
						sess.LastDecision = msg
						saveSession(sess)
					}
					continue
				}
				if len(savedStrat.Rules) > 0 {
					wBps := resolveStrategyBuckets(savedStrat.Buckets, savedStrat.Rules, priorMoves)
					commitCurve = WeightsBpsToCurve([5]int{int(wBps[0]), int(wBps[1]), int(wBps[2]), int(wBps[3]), int(wBps[4])})
				}
			}
		}
		if shock != nil && shock.Action == "wide" {
			if BucketsFromCurve(commitCurve) != BuiltInPresetWeights["wide"] {
				const msg = "Paused during volatility to preserve the reviewed allocation."
				if sess.LastDecision != msg {
					sess.LastDecision = msg
					saveSession(sess)
				}
				continue
			}
		}

		fundingKey := fmt.Sprintf("funding:%s:%s:%d", cluster, sess.ID, round.RoundSlot)
		if e.keeperOpBackedOff(fundingKey, nowSec) {
			continue
		}

		_, entry, cErr := e.SubmitCommit(ctx, CommitRequest{
			ExpectedRound:     round.RoundSlot,
			WalletID:          wallet.ID,
			Cluster:           cluster,
			StrategyID:        sess.StrategyID,
			AmountSOL:         sess.PerRoundSOL,
			Curve:             commitCurve,
			Autonomous:        true,
			TaskID:            "session:" + sess.ID,
			sessionPolicyHash: sess.SessionPolicyHash,
			sessionID:         sess.ID,
		})
		var low *FundingShortfall
		if errors.As(cErr, &low) {
			// The balance is known and the attempt ended before signing. Persist
			// the retry deadline across restarts without slowing healthy wallets.
			sess.FundingHold = &SessionFundingHold{RoundSlot: round.RoundSlot, ShortLamports: low.Short, RetryAt: nowSec + 20}
			sess.LastDecision = fmt.Sprintf("Low SOL · #%d short %d.%09d SOL", round.RoundSlot, low.Short/1e9, low.Short%1e9)
			saveSession(sess)
			res.summaryParts = append(res.summaryParts, sess.LastDecision)
			continue
		}
		if errors.Is(cErr, errFunding) {
			e.recordKeeperOpOutcomeWithDelay(fundingKey, false, nowSec, 20)
		}
		if cErr != nil {
			res.lastErr = cErr.Error()
			sess.LastDecision = fmt.Sprintf("Round #%d held: %s", round.RoundSlot, cErr.Error())
			saveSession(sess)
			continue
		}

		sess.RoundsPlayed++
		sess.TotalCommitted += sess.PerRoundSOL
		sess.LastRoundSlot = round.RoundSlot
		if pipelineBranch != "" {
			sess.Curve = commitCurve
			sess.LastPipelineBranch = pipelineBranch
		}
		if entry != nil {
			sess.LastTxSignature = entry.TxSignature
		}
		if pipelineBranch != "" {
			sess.LastDecision = fmt.Sprintf("Entered #%d via %s → %s (%.4f SOL)", round.RoundSlot, pipelineBranch, pipelinePreset, sess.PerRoundSOL)
		} else {
			sess.LastDecision = fmt.Sprintf("Entered round #%d (%.4f SOL)", round.RoundSlot, sess.PerRoundSOL)
		}
		if (sess.RoundsCount > 0 && sess.RoundsPlayed >= sess.RoundsCount) || (len(sess.SelectedSlots) > 0 && !hasFutureSlots) {
			sess.Status = "closed"
		}
		saveSession(sess)
		res.summaryParts = append(res.summaryParts, fmt.Sprintf("session %s entered #%d", sess.ID, round.RoundSlot))
	}
}

func (e *Engine) latestSettledOutcome(ctx context.Context, cluster string) (slot uint64, winRange uint8, moveBps int, ok bool) {
	bind := e.resolveClusterBinding(ctx, cluster)
	if sl, wr, mv, found := e.latestSettledRoundSummary(ctx, cluster, bind.ProgramID, bind.LedgerID); found {
		return sl, wr, mv, true
	}
	if streak, err := e.ListStreak(ctx, 1); err == nil && len(streak) > 0 {
		last := streak[len(streak)-1]
		return last.RoundSlot, last.WinningRange, last.MoveBps, true
	}
	return 0, 2, 0, false
}

// sessionRealizedDrawdownSOL computes the peak-to-trough realized net SOL drawdown
// across settled rounds committed during this session, plus total claimed SOL.
// Open/unsettled rounds (>= activeSlot unless already claimed) are excluded so
// Round 1 never falsely registers as a 100% loss before settlement.
func (e *Engine) checkSavedStrategyScheduleGate(
	ctx context.Context,
	walletID, cluster string,
	sess SessionRecord,
	stratName string,
	sched *StrategySchedule,
	roundSlot uint64,
	nowSec int64,
) (bool, string) {
	if sched == nil {
		return true, ""
	}
	everyNth := max(1, max(sched.EveryNthRound, sched.Cadence))
	if everyNth > 1 && sess.StartSlot > 0 && roundSlot >= sess.StartSlot && (roundSlot-sess.StartSlot)%uint64(everyNth) != 0 {
		return false, fmt.Sprintf("Skipped #%d: cadence 1/%d (%s)", roundSlot, everyNth, stratName)
	}
	cooldown := max(0, sched.CooldownRounds)
	if cooldown > 0 && sess.LastRoundSlot > 0 && roundSlot > sess.LastRoundSlot && roundSlot-sess.LastRoundSlot <= uint64(cooldown) {
		return false, fmt.Sprintf("Cooldown active for #%d (%s)", roundSlot, stratName)
	}
	maxDay := max(0, sched.MaxRoundsPerUtcDay)
	if maxDay > 0 && e != nil && e.db != nil {
		utcMidnight := time.Unix(nowSec, 0).UTC().Truncate(24 * time.Hour).Unix()
		var todayCount int
		err := e.db.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM mining_entries WHERE wallet_id = ? AND cluster = ? AND kind = 'commit' AND created_at >= ? AND COALESCE(status, '') != 'failed'`,
			walletID, normalizeCluster(cluster), utcMidnight,
		).Scan(&todayCount)
		if err == nil && todayCount >= maxDay {
			return false, fmt.Sprintf("Daily cap (%d/%d) reached (%s)", todayCount, maxDay, stratName)
		}
	}
	return true, ""
}

func (e *Engine) sessionRealizedDrawdownSOL(ctx context.Context, cluster, walletID string, sess SessionRecord, activeSlot uint64) (maxDrawdownSOL float64, totalClaimedSOL float64, settledRounds int) {
	if e == nil || e.db == nil || strings.TrimSpace(walletID) == "" {
		return 0, sess.TotalClaimedSOL, 0
	}
	c := normalizeCluster(cluster)
	committedBySlot := map[uint64]float64{}
	normSessStrat := NormalizeSessionStrategyID(sess.StrategyID)
	query := `
SELECT round_slot, SUM(amount_sol)
FROM mining_entries
WHERE wallet_id = ? AND cluster = ? AND kind = 'commit' AND created_at >= ? AND COALESCE(status, '') != 'failed'`
	args := []any{walletID, c, sess.CreatedAt}
	if strings.TrimSpace(sess.StrategyID) != "" {
		query += ` AND (strategy_id = ? OR strategy_id = ? OR strategy_id = '')`
		args = append(args, strings.TrimSpace(sess.StrategyID), normSessStrat)
	}
	query += ` GROUP BY round_slot`
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err == nil {
		for rows.Next() {
			var slot uint64
			var amt float64
			if sErr := rows.Scan(&slot, &amt); sErr == nil {
				if sess.StartSlot == 0 || slot >= sess.StartSlot {
					committedBySlot[slot] += amt
				}
			}
		}
		_ = rows.Close()
	}
	if len(committedBySlot) == 0 {
		return 0, sess.TotalClaimedSOL, 0
	}

	claimedBySlot := map[uint64]float64{}
	cRows, err := e.db.QueryContext(ctx, `
SELECT round_slot, SUM(amount_sol)
FROM mining_entries
WHERE wallet_id = ? AND cluster = ? AND kind = 'claim_sol' AND created_at >= ? AND COALESCE(status, '') != 'failed'
GROUP BY round_slot`, walletID, c, sess.CreatedAt)
	if err == nil {
		for cRows.Next() {
			var slot uint64
			var amt float64
			if sErr := cRows.Scan(&slot, &amt); sErr == nil {
				if _, ok := committedBySlot[slot]; ok {
					claimedBySlot[slot] += amt
					totalClaimedSOL += amt
				}
			}
		}
		_ = cRows.Close()
	}

	unclaimedReturnBySlot := map[uint64]float64{}
	settledSet := map[uint64]bool{}
	for slot := range claimedBySlot {
		settledSet[slot] = true
	}
	if items, iErr := e.ListSettledItemsForCluster(ctx, c, walletID); iErr == nil {
		for _, it := range items {
			if _, ok := committedBySlot[it.RoundSlot]; !ok {
				continue
			}
			if activeSlot > 0 && it.RoundSlot >= activeSlot && claimedBySlot[it.RoundSlot] == 0 {
				continue
			}
			if it.WinningRange != nil || it.SolClaimed || it.SolLamports > 0 {
				settledSet[it.RoundSlot] = true
				if !it.SolClaimed && it.SolLamports > 0 {
					unclaimedReturnBySlot[it.RoundSlot] += float64(it.SolLamports) / 1e9
				}
			}
		}
	}

	if len(settledSet) == 0 {
		return 0, totalClaimedSOL, 0
	}
	slots := make([]uint64, 0, len(settledSet))
	for s := range settledSet {
		slots = append(slots, s)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })

	cumNet := 0.0
	peak := 0.0
	for _, slot := range slots {
		returned := claimedBySlot[slot] + unclaimedReturnBySlot[slot]
		cumNet += returned - committedBySlot[slot]
		if cumNet > peak {
			peak = cumNet
		}
		if dd := peak - cumNet; dd > maxDrawdownSOL {
			maxDrawdownSOL = dd
		}
	}
	return maxDrawdownSOL, totalClaimedSOL, len(slots)
}

func (e *Engine) recentVolatilityBars(ctx context.Context) []CandleBar {
	if fp := e.getFeedProvider(); fp != nil {
		if resp, err := fp.GetCandles(ctx, "10m", 144); err == nil && len(resp.Candles) > 0 {
			return resp.Candles
		}
	}
	if e.candleProvider != nil {
		if bars, _, err := e.candleProvider(ctx, "10m", 144); err == nil && len(bars) > 0 {
			return bars
		}
	}
	return nil
}

func (e *Engine) planPublicOpenRoundStep(
	ctx context.Context,
	cluster, wid, walletPubkey string,
	bind clusterBinding,
	snap rpcSnapshot,
	nowSec int64,
) (OpenRoundRequest, bool) {
	c := normalizeCluster(cluster)
	rt := snap.Runtime
	if rt == nil || rt.Paused || rt.Epoch <= 0 || nowSec < rt.Epoch {
		return OpenRoundRequest{}, false
	}
	curIdx := uint64((nowSec - rt.Epoch) / onchain.WENMiningRoundIntervalSec)
	cut := rt.Epoch + int64(curIdx)*onchain.WENMiningRoundIntervalSec
	targetSlot := curIdx + 1
	nextStart := cut + onchain.WENMiningRoundIntervalSec
	if !isOpenRoundPhaseEligible(rt, targetSlot) {
		return OpenRoundRequest{}, false
	}
	if rt.Issuance.LatestSlot != nil && targetSlot <= *rt.Issuance.LatestSlot {
		return OpenRoundRequest{}, false
	}
	if (snap.Round != nil && (snap.Round.Slot >= targetSlot || snap.Round.Start >= nextStart)) ||
		(snap.LiveRaceRound != nil && (snap.LiveRaceRound.Slot >= targetSlot || snap.LiveRaceRound.Start >= nextStart)) {
		return OpenRoundRequest{}, false
	}
	isAdmin := walletPubkey != "" && slices.Contains(rt.Admins[:], walletPubkey)
	if isAdmin {
		if nowSec < cut || nowSec >= cut+30 {
			return OpenRoundRequest{}, false
		}
	} else {
		if nowSec < cut+15 || nowSec >= cut+30 {
			return OpenRoundRequest{}, false
		}
	}
	if !e.fixture {
		rkAddr, err := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, targetSlot)
		if err != nil {
			return OpenRoundRequest{}, false
		}
		raws, _, _, fErr := e.fetchAccounts(ctx, c, wid, []string{rkAddr})
		if fErr != nil {
			return OpenRoundRequest{}, false
		}
		if len(raws) > 0 && len(raws[0]) > 0 {
			return OpenRoundRequest{}, false
		}
	}
	shardCount := uint8(4)
	if snap.LiveRaceRound != nil && snap.LiveRaceRound.ShardCount > 0 {
		shardCount = snap.LiveRaceRound.ShardCount
	} else if snap.Round != nil && snap.Round.ShardCount > 0 {
		shardCount = snap.Round.ShardCount
	}
	req := OpenRoundRequest{
		WalletID:   wid,
		Cluster:    c,
		RoundSlot:  targetSlot,
		ShardCount: shardCount,
		Autonomous: true,
	}
	if snap.Runtime != nil && snap.Runtime.HasGovConfig {
		if govAddr, gErr := onchain.WENMiningGovernanceConfigPDA(bind.ProgramID, bind.LedgerID); gErr == nil {
			req.GovernanceConfigAddr = govAddr
		}
	}
	if isAdmin {
		volBps, cnt := ComputeRealizedVolBps(e.recentVolatilityBars(ctx))
		e.keeperMu.Lock()
		prevState := e.keeperVolState[c]
		dec := SelectVolatilityRegime(prevState, volBps, cnt, nowSec)
		e.keeperVolState[c] = dec.NextState
		e.keeperMu.Unlock()
		req.InnerBps = dec.Params.InnerBps
		req.OuterBps = dec.Params.OuterBps
	}
	return req, true
}

func (e *Engine) runOracleRelayPass(
	ctx context.Context,
	cluster, wid string,
	bind clusterBinding,
	snap rpcSnapshot,
	nowSec int64,
	res *walletSweepResult,
) {
	if e.oracle == nil || snap.Runtime == nil {
		return
	}
	var rtRecs [3][32]byte
	for i := 0; i < 3; i++ {
		raw, err := onchain.Key(strings.TrimSpace(snap.Runtime.Recorders[i]))
		if err != nil || len(raw) != 32 {
			return
		}
		copy(rtRecs[i][:], raw)
	}
	cands := make([]*onchain.WENMiningRoundAccount, 0, 2)
	if snap.Round != nil {
		cands = append(cands, snap.Round)
	}
	if snap.LiveRaceRound != nil && (snap.Round == nil || snap.LiveRaceRound.Slot != snap.Round.Slot) {
		cands = append(cands, snap.LiveRaceRound)
	}
	eps := e.resolveOracleEndpoints(bind)
	for _, rk := range cands {
		if rk == nil || rk.Stage != 0 {
			continue
		}
		var phase uint8
		var existing *onchain.WENMiningWindowVotes
		switch {
		case rk.OpenVotes.FinalizedPrice == nil && nowSec >= rk.Start+2 && nowSec < rk.Start+30:
			phase = 0
			existing = &rk.OpenVotes
		case rk.CloseVotes.FinalizedPrice == nil && nowSec >= rk.Start+onchain.WENMiningRoundIntervalSec+2 && nowSec < rk.Start+onchain.WENMiningRoundIntervalSec+60:
			phase = 1
			existing = &rk.CloseVotes
		default:
			continue
		}
		opKey := fmt.Sprintf("oracle:%s:%s:%d:%d", wid, cluster, rk.Slot, phase)
		if e.keeperOpBackedOff(opKey, nowSec) {
			continue
		}
		clique, fErr := e.oracle.FetchVerifiedQuorumReports(ctx, bind.ProgramID, bind.LedgerID, rk.Slot, phase, rtRecs, eps, existing)
		if fErr != nil {
			res.lastErr = fErr.Error()
			continue
		}
		payloads := make([]onchain.WENMiningOracleReportPayload, 0, len(clique))
		for _, r := range clique {
			if existing != nil && (existing.VotedMask&(1<<r.Report.Recorder)) != 0 {
				continue
			}
			payloads = append(payloads, VerifiedOracleReportToPayload(r))
		}
		if len(payloads) == 0 {
			continue
		}
		if _, _, sErr := e.SubmitOracleReports(ctx, OracleSubmitRequest{
			WalletID:         wid,
			Cluster:          cluster,
			RoundSlot:        rk.Slot,
			OracleReports:    payloads,
			RuntimeRecorders: snap.Runtime.Recorders[:],
			Autonomous:       true,
		}); sErr == nil {
			e.recordKeeperOpOutcome(opKey, true, nowSec)
			res.summaryParts = append(res.summaryParts, fmt.Sprintf("relayed %d oracle reports #%d p%d", len(payloads), rk.Slot, phase))
			if !e.fixture {
				e.reconcileWalletPending(ctx, wid)
			}
		} else {
			e.recordKeeperOpOutcome(opKey, false, nowSec)
			res.lastErr = sErr.Error()
		}
		return
	}
}

func (e *Engine) runReclaimRentPass(
	ctx context.Context,
	cluster, wid, walletPubkey string,
	bind clusterBinding,
	snap rpcSnapshot,
	nowSec int64,
	res *walletSweepResult,
) {
	if walletPubkey == "" {
		return
	}
	seenSlots := make(map[uint64]bool)
	var slots []uint64
	if snap.LiveRaceRound != nil && snap.LiveRaceRound.Stage == 3 && snap.LiveRaceRound.RentPayer == walletPubkey {
		seenSlots[snap.LiveRaceRound.Slot] = true
		slots = append(slots, snap.LiveRaceRound.Slot)
	}
	if e.db != nil {
		rows, qErr := e.db.QueryContext(ctx, `
SELECT round_slot FROM mining_settled_rounds
WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage = 3
ORDER BY round_slot DESC LIMIT 6`,
			normalizeCluster(cluster), bind.ProgramID, bind.LedgerID,
		)
		if qErr == nil {
			for rows.Next() {
				var sl uint64
				if rows.Scan(&sl) == nil && !seenSlots[sl] {
					seenSlots[sl] = true
					slots = append(slots, sl)
				}
			}
			_ = rows.Close()
		}
	}
	if len(slots) == 0 {
		return
	}
	skipPrefix := fmt.Sprintf("%s:%s:%s:%s:", normalizeCluster(cluster), bind.ProgramID, bind.LedgerID, walletPubkey)
	e.cacheMu.RLock()
	addrs := make([]string, 0, len(slots))
	validSlots := make([]uint64, 0, len(slots))
	for _, sl := range slots {
		if e.reclaimSkippedSlots[fmt.Sprintf("%s%d", skipPrefix, sl)] {
			continue
		}
		if rkAddr, err := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, sl); err == nil {
			addrs = append(addrs, rkAddr)
			validSlots = append(validSlots, sl)
		}
	}
	e.cacheMu.RUnlock()
	if len(addrs) == 0 {
		return
	}
	raws, _, _, fErr := e.fetchAccounts(ctx, cluster, wid, addrs)
	if fErr != nil {
		return
	}
	alts := e.loadClusterALT(ctx, cluster, wid, bind)
	var skipNow []uint64
	defer func() {
		if len(skipNow) > 0 {
			e.cacheMu.Lock()
			if len(e.reclaimSkippedSlots) > 2048 {
				clear(e.reclaimSkippedSlots)
			}
			for _, sl := range skipNow {
				e.reclaimSkippedSlots[fmt.Sprintf("%s%d", skipPrefix, sl)] = true
			}
			e.cacheMu.Unlock()
		}
	}()
	for i, raw := range raws {
		if i >= len(validSlots) {
			continue
		}
		if len(raw) != onchain.WENMiningSpaceRound {
			skipNow = append(skipNow, validSlots[i])
			continue
		}
		rk, dErr := onchain.DecodeWENMiningRound(raw)
		if dErr != nil {
			continue
		}
		if rk.Stage >= 4 || rk.RentPayer != walletPubkey {
			skipNow = append(skipNow, validSlots[i])
			continue
		}
		req, ok := e.planReclaimRoundRentStep(ctx, cluster, wid, bind.ProgramID, addrs[i], rk, walletPubkey, alts)
		if !ok {
			continue
		}
		opKey := fmt.Sprintf("reclaim:%s:%s:%d:%s:%d", wid, cluster, rk.Slot, req.Action, req.ShardID)
		if e.keeperOpBackedOff(opKey, nowSec) {
			continue
		}
		if _, _, rErr := e.SubmitReclaimRent(ctx, req); rErr == nil {
			e.recordKeeperOpOutcome(opKey, true, nowSec)
			res.summaryParts = append(res.summaryParts, fmt.Sprintf("reclaim %s #%d", req.Action, rk.Slot))
			if !e.fixture {
				e.reconcileWalletPending(ctx, wid)
			}
		} else {
			e.recordKeeperOpOutcome(opKey, false, nowSec)
			res.lastErr = rErr.Error()
		}
		return
	}
}

func (e *Engine) planReclaimRoundRentStep(
	ctx context.Context,
	cluster, walletID, prog, rkAddr string,
	rk onchain.WENMiningRoundAccount,
	walletPubkey string,
	alts []onchain.AddressLookupTable,
) (ReclaimRentRequest, bool) {
	if rk.Stage != 3 || walletPubkey == "" || rk.RentPayer != walletPubkey {
		return ReclaimRentRequest{}, false
	}
	base := ReclaimRentRequest{
		WalletID:   walletID,
		Cluster:    cluster,
		RoundSlot:  rk.Slot,
		RentPayer:  rk.RentPayer,
		Autonomous: true,
	}
	if rk.ShardCount > 0 {
		var fullMask uint32
		if rk.ShardCount >= 32 {
			fullMask = 0xFFFFFFFF
		} else {
			fullMask = (uint32(1) << rk.ShardCount) - 1
		}
		activeUnclosed := rk.ActiveShardsMask &^ rk.ClosedShardsMask
		if activeUnclosed != 0 {
			var sids []uint8
			var shAddrs []string
			for sid := uint8(0); sid < rk.ShardCount; sid++ {
				if (activeUnclosed & (uint32(1) << sid)) == 0 {
					continue
				}
				if shAddr, err := onchain.WENMiningShardPDA(prog, rkAddr, sid); err == nil {
					sids = append(sids, sid)
					shAddrs = append(shAddrs, shAddr)
				}
			}
			if len(shAddrs) > 0 {
				if raws, _, _, err := e.fetchAccounts(ctx, cluster, walletID, shAddrs); err == nil {
					for idx, raw := range raws {
						if idx >= len(sids) || len(raw) != onchain.WENMiningSpaceRoundShard {
							continue
						}
						sh, dErr := onchain.DecodeWENMiningRoundShard(raw)
						if dErr != nil || sh.Count == 0 {
							continue
						}
						totalPages := (sh.Count + uint32(onchain.WENMiningPageEntries) - 1) / uint32(onchain.WENMiningPageEntries)
						if sh.ClosedPages < totalPages {
							cnt := min(uint32(4), totalPages-sh.ClosedPages)
							pages := make([]uint32, cnt)
							for k := uint32(0); k < cnt; k++ {
								pages[k] = sh.ClosedPages + k
							}
							base.Action = "close_shard_pages"
							base.ShardID = sh.ShardID
							base.Pages = pages
							return base, true
						}
					}
				}
			}
		}
		if rk.ClosedShardsMask != fullMask {
			unclosed := make([]uint8, 0, int(rk.ShardCount))
			for sid := uint8(0); sid < rk.ShardCount; sid++ {
				if (rk.ClosedShardsMask & (uint32(1) << sid)) == 0 {
					unclosed = append(unclosed, sid)
				}
			}
			if len(unclosed) > 0 {
				capShards := 8
				if len(alts) > 0 {
					capShards = 16
					base.AddressLookupTables = alts
				}
				if len(unclosed) > capShards {
					unclosed = unclosed[:capShards]
				}
				base.Action = "close_shards"
				base.ShardIDs = unclosed
				return base, true
			}
		}
		base.Action = "close_round"
		return base, true
	}

	totalPages := (rk.Count + uint32(onchain.WENMiningPageEntries) - 1) / uint32(onchain.WENMiningPageEntries)
	if rk.TotalPages > totalPages {
		totalPages = rk.TotalPages
	}
	if rk.ClosedPages < totalPages {
		cnt := min(uint32(4), totalPages-rk.ClosedPages)
		pages := make([]uint32, cnt)
		for k := uint32(0); k < cnt; k++ {
			pages[k] = rk.ClosedPages + k
		}
		base.Action = "close_pages"
		base.Pages = pages
		return base, true
	}
	base.Action = "close_round"
	return base, true
}
