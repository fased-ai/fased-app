package wenmining

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

// ErrStopBlocked is returned (409 Conflict) when attempting to deactivate mining
// while open commits, claimable rewards, open nonces, active sessions, or stakes remain.
var ErrStopBlocked = errors.New("mining stop blocked by active positions or rewards")

const (
	settingMiningEnabled          = "mining_enabled"
	settingMiningStopping         = "mining_stopping"
	settingStoppingIncludeStaking = "mining_stopping_include_staking"
	settingStoppingCluster        = "mining_stopping_cluster"
	settingStoppingWalletID       = "mining_stopping_wallet_id"
	settingSelfKeeperEnabled      = "self_keeper_enabled"
	settingDevnetProfile          = "devnet_profile"

	DevnetProfileQA      = "qa"
	DevnetProfileRelease = "release"
)

func (e *Engine) hydrateSettingsCache() {
	if e == nil || e.db == nil {
		return
	}
	rows, err := e.db.Query(`SELECT key, value FROM mining_settings`)
	if err != nil {
		return
	}
	defer rows.Close()
	loaded := make(map[string]string, 8)
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			loaded[k] = v
		}
	}
	e.settingsMu.Lock()
	e.settingsCache = loaded
	e.settingsLoaded = true
	e.settingsMu.Unlock()
}

func (e *Engine) readSettingCached(key string) (string, bool) {
	if e == nil || e.db == nil {
		return "", false
	}
	e.settingsMu.RLock()
	if e.settingsLoaded {
		v, ok := e.settingsCache[key]
		e.settingsMu.RUnlock()
		return v, ok
	}
	e.settingsMu.RUnlock()

	e.hydrateSettingsCache()
	e.settingsMu.RLock()
	if e.settingsLoaded {
		v, ok := e.settingsCache[key]
		e.settingsMu.RUnlock()
		return v, ok
	}
	e.settingsMu.RUnlock()

	var raw string
	if err := e.db.QueryRow(`SELECT value FROM mining_settings WHERE key = ?`, key).Scan(&raw); err != nil {
		return "", false
	}
	return raw, true
}

func (e *Engine) readSettingBool(key string, fallback bool) bool {
	raw, ok := e.readSettingCached(key)
	if !ok {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes":
		return true
	case "false", "0", "no":
		return false
	default:
		return fallback
	}
}

func (e *Engine) readSettingString(key, fallback string) string {
	raw, ok := e.readSettingCached(key)
	if !ok {
		return fallback
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return fallback
	}
	return clean
}

func (e *Engine) writeSetting(ctx context.Context, key, value string) error {
	if e == nil || e.db == nil {
		return errors.New("mining store unavailable")
	}
	now := e.now().UTC().Unix()
	_, err := e.db.ExecContext(
		ctx,
		`INSERT INTO mining_settings(key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, now,
	)
	if err == nil {
		e.settingsMu.Lock()
		if e.settingsCache == nil {
			e.settingsCache = make(map[string]string, 8)
		}
		e.settingsCache[key] = value
		e.settingsMu.Unlock()
	}
	return err
}

func (e *Engine) seedSettingIfMissing(ctx context.Context, key, value string) error {
	if e == nil || e.db == nil {
		return nil
	}
	now := e.now().UTC().Unix()
	res, err := e.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO mining_settings(key, value, updated_at) VALUES (?, ?, ?)`,
		key, value, now,
	)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			e.settingsMu.Lock()
			if e.settingsCache == nil {
				e.settingsCache = make(map[string]string, 8)
			}
			e.settingsCache[key] = value
			e.settingsMu.Unlock()
		}
	}
	return err
}

func (e *Engine) IsMiningEnabled() bool {
	return e.readSettingBool(settingMiningEnabled, !e.requireActivation)
}

func (e *Engine) IsMiningStopping() bool {
	return e.readSettingBool(settingMiningStopping, false)
}

func (e *Engine) isStoppingIncludeStaking() bool {
	return e.readSettingBool(settingStoppingIncludeStaking, false)
}

func (e *Engine) stoppingTarget() (cluster, walletID string) {
	c := e.readSettingString(settingStoppingCluster, "devnet")
	w := e.readSettingString(settingStoppingWalletID, "")
	return normalizeCluster(c), w
}

func (e *Engine) clearStoppingMetadata(ctx context.Context) {
	_ = e.writeSetting(ctx, settingStoppingIncludeStaking, "false")
	_ = e.writeSetting(ctx, settingStoppingCluster, "")
	_ = e.writeSetting(ctx, settingStoppingWalletID, "")
}

func (e *Engine) IsSelfKeeperEnabled() bool {
	return e.readSettingBool(settingSelfKeeperEnabled, !e.requireActivation)
}

func (e *Engine) DevnetProfile() string {
	v := strings.ToLower(strings.TrimSpace(e.readSettingString(settingDevnetProfile, nonEmptyStr(e.defaultDevnetProfile, DevnetProfileRelease))))
	if v == DevnetProfileQA {
		return DevnetProfileQA
	}
	return DevnetProfileRelease
}

func (e *Engine) SetDevnetProfile(ctx context.Context, rawProfile string) (MiningLifecycleStatus, error) {
	p := strings.ToLower(strings.TrimSpace(rawProfile))
	if p != DevnetProfileQA && p != DevnetProfileRelease {
		return MiningLifecycleStatus{}, errors.New("devnetProfile must be 'qa' or 'release'")
	}
	if err := e.writeSetting(ctx, settingDevnetProfile, p); err != nil {
		return MiningLifecycleStatus{}, err
	}
	e.cacheMu.Lock()
	clear(e.indexerCache)
	clear(e.progAuthCache)
	e.cacheMu.Unlock()
	e.invalidateRPCCache("devnet")
	e.publish(MiningEvent{Event: "lifecycle.updated", Cluster: "devnet"})
	return e.GetLifecycleStatus(ctx, "devnet", ""), nil
}

func (e *Engine) SetKeeperBaseContext(ctx context.Context) {
	if e == nil || ctx == nil {
		return
	}
	e.keeperMu.Lock()
	e.keeperBaseCtx = ctx
	e.keeperMu.Unlock()
}

func (e *Engine) longLivedCtx() context.Context {
	if e == nil {
		return context.Background()
	}
	e.keeperMu.Lock()
	ctx := e.keeperBaseCtx
	e.keeperMu.Unlock()
	if ctx != nil && ctx.Err() == nil {
		return ctx
	}
	return context.Background()
}

func (e *Engine) PriceRecorder() *MiningPriceRecorder {
	if e == nil {
		return nil
	}
	return e.priceRecorder
}

func (e *Engine) recordRPCSource(host string, publicFallback bool) {
	if e == nil {
		return
	}
	e.cacheMu.Lock()
	e.lastRPCHost = strings.TrimSpace(host)
	e.lastUsingPublicFallback = publicFallback
	e.cacheMu.Unlock()
}

func (e *Engine) resolveActiveRPCHostAndFallback(ctx context.Context, cluster, walletID string) (rpcHost string, rpcVerified bool, usingPublicFallback bool, wallet *custody.WalletPublic) {
	c := normalizeCluster(cluster)
	if w := e.resolveMiningWallet(ctx, c, walletID); w != nil {
		wallet = w
		if w.RPC.Configured {
			host := strings.TrimSpace(w.RPC.Host)
			pubFB := host == "" || strings.EqualFold(host, custody.OfficialDevnetRPC) || strings.EqualFold(host, custody.OfficialMainnetRPC)
			return host, w.RPC.GenesisHash != "" || e.fixture, pubFB, wallet
		}
	}
	if e.custody != nil {
		if defRPC, err := e.custody.GetDefaultRPC(ctx); err == nil && defRPC.Configured {
			host := strings.TrimSpace(defRPC.Host)
			pubFB := host == "" || strings.EqualFold(host, custody.OfficialDevnetRPC) || strings.EqualFold(host, custody.OfficialMainnetRPC)
			return host, defRPC.GenesisHash != "" || e.fixture, pubFB, wallet
		}
	}
	e.cacheMu.RLock()
	lastHost := e.lastRPCHost
	e.cacheMu.RUnlock()
	if lastHost != "" {
		return lastHost, false, true, wallet
	}
	return sanitizeRPCHost(e.devnetRPC), false, c == "devnet", wallet
}

// GetLifecycleStatus returns the current 3-stage Sovereign WEN Mining lifecycle state.
func (e *Engine) GetLifecycleStatus(ctx context.Context, cluster, walletID string) MiningLifecycleStatus {
	c := normalizeCluster(cluster)
	enabled := e.IsMiningEnabled()
	stopping := e.IsMiningStopping()
	keeperEnabled := e.IsSelfKeeperEnabled()
	profile := e.DevnetProfile()
	rpcHost, rpcVerified, pubFallback, wallet := e.resolveActiveRPCHostAndFallback(ctx, c, walletID)

	walletBound := wallet != nil && wallet.Policy.Mining != nil
	stage := "inactive"
	if enabled {
		if stopping {
			stage = "stopping"
		} else if walletBound && (rpcVerified || e.fixture) {
			stage = "ready"
		} else {
			stage = "pricing_only"
		}
	}
	recSnap := MiningRecorderStatus{ActiveFeed: "stopped", Connection: "stopped", Stale: true}
	if e.priceRecorder != nil {
		recSnap = e.priceRecorder.Snapshot(ctx)
	}
	st := MiningLifecycleStatus{
		Stage:               stage,
		MiningEnabled:       enabled,
		MiningStopping:      stopping,
		SelfKeeperEnabled:   keeperEnabled,
		DevnetProfile:       profile,
		WalletBound:         walletBound,
		RPCVerified:         rpcVerified,
		UsingPublicFallback: pubFallback,
		RPCHost:             rpcHost,
		Recorder:            recSnap,
		SelfKeeper:          e.SelfKeeperStatus(ctx),
	}
	if wallet != nil {
		st.WalletID = wallet.ID
		st.WalletPublicKey = wallet.PublicKey
	}
	return st
}

// ActivateMining transitions Stage 0 -> Stage 1 (starts isolated MiningPriceRecorder).
func (e *Engine) ActivateMining(ctx context.Context) (MiningLifecycleStatus, error) {
	if err := e.writeSetting(ctx, settingMiningEnabled, "true"); err != nil {
		return MiningLifecycleStatus{}, err
	}
	if err := e.writeSetting(ctx, settingMiningStopping, "false"); err != nil {
		return MiningLifecycleStatus{}, err
	}
	e.clearStoppingMetadata(ctx)
	if e.priceRecorder != nil {
		e.priceRecorder.Start(e.longLivedCtx())
	}
	if !e.fixture {
		_ = e.EnsureSelfKeeperActive(ctx)
		e.StartWSWatcher(e.longLivedCtx(), "devnet")
		if e.IsMainnetEnabled(ctx) {
			e.StartWSWatcher(e.longLivedCtx(), "mainnet-beta")
		}
	}
	e.publish(MiningEvent{Event: "lifecycle.updated", Cluster: "devnet"})
	return e.GetLifecycleStatus(ctx, "devnet", ""), nil
}

// EnsureSelfKeeperActive automatically enables and starts SelfKeeper whenever mining is active
// (not stopping) and at least one mining wallet with verified RPC is ready.
func (e *Engine) EnsureSelfKeeperActive(ctx context.Context) bool {
	if e == nil || !e.IsMiningEnabled() || e.IsMiningStopping() {
		return false
	}
	clusters := []string{"devnet"}
	if e.IsMainnetEnabled(ctx) {
		clusters = append(clusters, "mainnet-beta")
	}
	var activeCluster string
	var activeWalletID string
	for _, c := range clusters {
		_, rpcVerified, _, wallet := e.resolveActiveRPCHostAndFallback(ctx, c, "")
		if wallet == nil || wallet.Policy.Mining == nil {
			continue
		}
		if !e.fixture && !rpcVerified {
			continue
		}
		activeCluster = normalizeCluster(wallet.Policy.Mining.Cluster)
		activeWalletID = wallet.ID
		break
	}
	if activeWalletID == "" {
		return false
	}
	if err := e.writeSetting(ctx, settingSelfKeeperEnabled, "true"); err != nil {
		return false
	}
	e.Start(e.longLivedCtx())
	if !e.fixture {
		e.StartWSWatcher(e.longLivedCtx(), activeCluster)
	}
	return true
}

// ResumeMining clears a pending stop/drain hold while keeping mining activated.
func (e *Engine) ResumeMining(ctx context.Context) (MiningLifecycleStatus, error) {
	if err := e.writeSetting(ctx, settingMiningStopping, "false"); err != nil {
		return MiningLifecycleStatus{}, err
	}
	e.clearStoppingMetadata(ctx)
	e.publish(MiningEvent{Event: "lifecycle.updated", Cluster: "devnet"})
	return e.GetLifecycleStatus(ctx, "devnet", ""), nil
}

// SetSelfKeeperEnabled starts or stops the user's personal SelfKeeper automation loop.
func (e *Engine) SetSelfKeeperEnabled(ctx context.Context, enabled bool) (MiningLifecycleStatus, error) {
	if !enabled {
		if err := e.writeSetting(ctx, settingSelfKeeperEnabled, "false"); err != nil {
			return MiningLifecycleStatus{}, err
		}
		e.StopKeeper()
		e.publish(MiningEvent{Event: "lifecycle.updated", Cluster: "devnet"})
		return e.GetLifecycleStatus(ctx, "devnet", ""), nil
	}
	if !e.IsMiningEnabled() {
		return MiningLifecycleStatus{}, errors.New("activate mining first before enabling auto-mining")
	}
	if e.IsMiningStopping() {
		return MiningLifecycleStatus{}, errors.New("cannot enable auto-mining while stopping; resume mining first")
	}
	_, rpcVerified, _, wallet := e.resolveActiveRPCHostAndFallback(ctx, "devnet", "")
	if wallet == nil || wallet.Policy.Mining == nil {
		return MiningLifecycleStatus{}, errors.New("bind a RoleMining wallet before enabling auto-mining")
	}
	if !e.fixture && !rpcVerified {
		return MiningLifecycleStatus{}, errors.New("verify a personal Solana RPC before enabling auto-mining")
	}
	if err := e.writeSetting(ctx, settingSelfKeeperEnabled, "true"); err != nil {
		return MiningLifecycleStatus{}, err
	}
	e.Start(e.longLivedCtx())
	if !e.fixture {
		e.StartWSWatcher(e.longLivedCtx(), wallet.Policy.Mining.Cluster)
	}
	e.publish(MiningEvent{Event: "lifecycle.updated", Cluster: wallet.Policy.Mining.Cluster})
	return e.GetLifecycleStatus(ctx, wallet.Policy.Mining.Cluster, wallet.ID), nil
}

// Count one claim per wallet/round, and one rent account per 64-nonce group.
func addWalletObligations(out *StopPreflightStatus, items []ClaimableRoundItem) {
	rounds := map[uint64]bool{}
	groups := map[[2]uint64]bool{}
	for _, it := range items {
		if it.HistoryOnly {
			continue
		}
		var sol, btc uint64
		if !it.SolClaimed {
			sol = it.SolLamports
		}
		if !it.BtcClaimed {
			btc = it.BtcAtoms
			if it.SolEscape || it.PartialDualEscape {
				sol += it.EscapeSolLamports
			}
		}
		if sol > 0 || btc > 0 || it.VestedAtoms > 0 {
			rounds[it.RoundSlot] = true
			out.ClaimableSolLamports += sol
			out.ClaimableSatAtoms += it.VestedAtoms
			out.ClaimableBtcAtoms += btc
		}
		if it.Nonce > 0 && !it.NonceClosed {
			groups[[2]uint64{it.RoundSlot, it.Nonce / 64}] = true
		}
	}
	out.ClaimableRounds += len(rounds)
	out.OpenNonces += len(groups)
}

// A cached absence or a partial RPC result must never authorize wallet removal.
// Require a live runtime for the expected ledger and explicit nulls for every
// unresolved historical account. This says nothing about prior payout amounts.
func finalizedExitClear(raw []byte, program string, count int) bool {
	var r struct {
		Context struct {
			Slot uint64 `json:"slot"`
		} `json:"context"`
		Value []*struct {
			Owner    string `json:"owner"`
			Lamports uint64 `json:"lamports"`
		} `json:"value"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Context.Slot == 0 || count < 2 || len(r.Value) != count || r.Value[0] == nil || r.Value[0].Owner != program || r.Value[0].Lamports == 0 {
		return false
	}
	for _, account := range r.Value[1:] {
		if account != nil {
			return false
		}
	}
	return true
}

func (e *Engine) historicalExitClear(ctx context.Context, c string, w custody.WalletPublic, items []ClaimableRoundItem) bool {
	if e.fixture {
		return true
	}
	// Include locally unresolved commits even if a read missed a page or a
	// retired round. Live decoded rows are already checked by addWalletObligations.
	type key struct {
		slot  uint64
		shard uint8
		page  uint32
		row   uint8
		nonce uint64
	}
	live := map[key]bool{}
	for _, it := range items {
		if !it.HistoryOnly {
			live[key{it.RoundSlot, it.ShardID, it.Page, it.EntryRow, it.Nonce}] = true
		}
	}
	rows, err := e.db.QueryContext(ctx, `SELECT round_slot,shard_id,page,entry_row,nonce FROM mining_entries WHERE cluster=? AND wallet_id=? AND kind='commit' AND COALESCE(status,'')!='failed' AND (sol_claimed=0 OR sat_claimed=0 OR btc_claimed=0 OR nonce_closed=0)`, c, w.ID)
	if err != nil {
		return false
	}
	defer rows.Close()
	pending := []key{}
	for rows.Next() {
		var k key
		if rows.Scan(&k.slot, &k.shard, &k.page, &k.row, &k.nonce) != nil {
			return false
		}
		if !live[k] {
			pending = append(pending, k)
		}
	}
	if rows.Err() != nil {
		return false
	}
	if len(pending) == 0 {
		return true
	}
	b := e.resolveClusterBinding(ctx, c)
	runtimeAddr, err := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	if err != nil {
		return false
	}
	addrs := []string{runtimeAddr}
	seen := map[string]bool{}
	add := func(addr string, err error) bool {
		if err != nil || addr == "" {
			return false
		}
		if !seen[addr] {
			addrs = append(addrs, addr)
			seen[addr] = true
		}
		return true
	}
	for _, k := range pending {
		round, err := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, k.slot)
		if !add(round, err) {
			return false
		}
		if k.shard == onchain.WENMiningUnshardedShardID {
			if !add(onchain.WENMiningPagePDA(b.ProgramID, round, k.page)) {
				return false
			}
		} else if !add(onchain.WENMiningShardPagePDA(b.ProgramID, round, k.shard, k.page)) {
			return false
		}
		if !add(onchain.WENMiningNoncePDA(b.ProgramID, round, w.PublicKey, k.nonce/64)) {
			return false
		}
	}
	for start := 1; start < len(addrs); start += 99 {
		batch := append([]string{runtimeAddr}, addrs[start:min(start+99, len(addrs))]...)
		raw, err := e.callSolanaRPCForCluster(ctx, c, "getMultipleAccounts", []any{batch, map[string]any{"encoding": "base64", "commitment": "finalized", "dataSlice": map[string]int{"offset": 0, "length": 1}}})
		if err != nil || !finalizedExitClear(raw, b.ProgramID, len(batch)) {
			return false
		}
	}
	return true
}

const pendingExitReason = "Wallet exit verification incomplete. Check unsettled rounds, reward pages and rent accounts again."

// PreflightStop inventories every open commitment, reward, nonce, or stake before shutdown.
func (e *Engine) PreflightStop(ctx context.Context, cluster, walletID string) (StopPreflightStatus, error) {
	c := normalizeCluster(cluster)
	out := StopPreflightStatus{
		Cluster:         c,
		WalletID:        strings.TrimSpace(walletID),
		BlockingReasons: []string{},
	}
	if e == nil || e.db == nil {
		return out, errors.New("mining store unavailable")
	}

	var activeSessions int
	if out.WalletID != "" {
		_ = e.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_sessions WHERE wallet_id = ? AND status IN ('active', 'paused')`, out.WalletID).Scan(&activeSessions)
	} else {
		_ = e.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_sessions WHERE status IN ('active', 'paused')`).Scan(&activeSessions)
	}
	out.ActiveSessions = activeSessions

	var roundSlot uint64
	if e.IsMiningEnabled() {
		round := e.CurrentRound(ctx, c)
		roundSlot = round.RoundSlot
	} else {
		bind := e.resolveClusterBinding(ctx, c)
		_ = bind
		roundSlot, _ = deriveWENMiningSlot(e.chainNowUnix(), nil)
	}

	if out.WalletID != "" {
		_ = e.db.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND cluster = ? AND round_slot >= ? AND kind = 'commit' AND revealed = 0`,
			out.WalletID, c, int64(roundSlot),
		).Scan(&out.UnrevealedCommits)
	} else {
		_ = e.db.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM mining_entries WHERE cluster = ? AND round_slot >= ? AND kind = 'commit' AND revealed = 0`,
			c, int64(roundSlot),
		).Scan(&out.UnrevealedCommits)
	}

	// Count revealed entries in active/unsettled rounds not yet settled.
	inFlightQuery := `
SELECT COUNT(DISTINCT me.round_slot)
FROM mining_entries me
WHERE me.cluster = ? AND me.kind = 'commit' AND me.revealed = 1
  AND me.sol_claimed = 0 AND me.sat_claimed = 0 AND me.btc_claimed = 0
  AND NOT EXISTS (
    SELECT 1 FROM mining_settled_rounds ms
    WHERE ms.cluster = me.cluster AND ms.round_slot = me.round_slot AND ms.stage >= 3
  )`
	if out.WalletID != "" {
		_ = e.db.QueryRowContext(ctx, inFlightQuery+` AND me.wallet_id = ?`, c, out.WalletID).Scan(&out.InFlightRounds)
	} else {
		_ = e.db.QueryRowContext(ctx, inFlightQuery, c).Scan(&out.InFlightRounds)
	}

	var wallets []custody.WalletPublic
	if out.WalletID != "" {
		if w := e.resolveMiningWallet(ctx, c, out.WalletID); w != nil && w.ID == out.WalletID {
			wallets = append(wallets, *w)
		}
	} else {
		wallets = e.listMiningWallets(ctx, c)
	}
	for _, w := range wallets {
		if out.WalletID == "" {
			out.WalletID = w.ID
		}
		items, err := e.ListSettledItemsForCluster(ctx, c, w.ID)
		if err != nil || !e.historicalExitClear(ctx, c, w, items) {
			out.VerificationPending = true
		}
		addWalletObligations(&out, items)
		if stk, err := e.StakingOverview(ctx, c, w.ID); err == nil {
			out.WensatWarmingAtoms += uint64(math.Round(maxFloat(0, stk.UserPendingSat) * 1e9))
			out.WensatActiveAtoms += uint64(math.Round(maxFloat(0, stk.UserActiveSat) * 1e9))
			out.WensatPendingRewardAtoms += uint64(math.Round(maxFloat(0, stk.ClaimableBtc) * 1e8))
		}
		if fcod, err := e.GetFcodStakingState(ctx, c, w.ID); err == nil && fcod.Configured {
			out.FcodDepositedAtoms += uint64(math.Round(maxFloat(0, fcod.WalletPositionFcod) * 1e9))
			out.FcodXfcodAtoms += uint64(math.Round(maxFloat(0, fcod.WalletXfcodBalance) * 1e9))
		}
	}

	out.HasStaking = out.WensatWarmingAtoms > 0 || out.WensatActiveAtoms > 0 || out.WensatPendingRewardAtoms > 0 || out.FcodXfcodAtoms > 0
	if out.ActiveSessions > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d active mining session(s)", out.ActiveSessions))
	}
	if out.UnrevealedCommits > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d unrevealed commit(s) risking 10%% forfeiture", out.UnrevealedCommits))
	}
	if out.InFlightRounds > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d round(s) still awaiting settlement", out.InFlightRounds))
	}
	if out.ClaimableRounds > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d settled round(s) with unclaimed rewards", out.ClaimableRounds))
	}
	if out.OpenNonces > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d unclosed nonce PDA(s) holding SOL rent", out.OpenNonces))
	}
	if out.VerificationPending {
		out.BlockingReasons = append(out.BlockingReasons, pendingExitReason)
	}
	out.CanStopCompletely = len(out.BlockingReasons) == 0
	return out, nil
}

// ReconcileForStop enters stopping mode, stops active sessions, claims/closes rewards & nonces,
// optionally unstakes/redeems WENSAT & FCOD staking, and refreshes StopPreflightStatus.
func (e *Engine) ReconcileForStop(ctx context.Context, req ReconcileStopRequest) (ReconcileStopResult, error) {
	c := normalizeCluster(req.Cluster)
	if err := e.writeSetting(ctx, settingMiningStopping, "true"); err != nil {
		return ReconcileStopResult{}, err
	}
	incStaking := "false"
	if req.IncludeStaking {
		incStaking = "true"
	}
	_ = e.writeSetting(ctx, settingStoppingIncludeStaking, incStaking)
	_ = e.writeSetting(ctx, settingStoppingCluster, c)
	_ = e.writeSetting(ctx, settingStoppingWalletID, strings.TrimSpace(req.WalletID))
	var actions []ReconcileStopAction

	// 1. Stop & close all active or paused sessions immediately so no new commits fire.
	sessions, sErr := e.ListSessionsForWallet(ctx, req.WalletID)
	stoppedSessions := 0
	if sErr == nil {
		for _, sess := range sessions {
			if sess.Status == "active" || sess.Status == "paused" {
				if _, err := e.SetSessionStatus(ctx, sess.ID, "stopped"); err == nil {
					stoppedSessions++
				}
			}
		}
	}
	if stoppedSessions > 0 {
		actions = append(actions, ReconcileStopAction{
			Step:   "sessions",
			Status: "done",
			Detail: fmt.Sprintf("Stopped %d mining session(s)", stoppedSessions),
		})
	} else {
		actions = append(actions, ReconcileStopAction{
			Step:   "sessions",
			Status: "skipped",
			Detail: "No active sessions",
		})
	}

	var wallets []custody.WalletPublic
	if strings.TrimSpace(req.WalletID) != "" {
		if w := e.resolveMiningWallet(ctx, c, req.WalletID); w != nil {
			wallets = append(wallets, *w)
		}
	} else {
		wallets = e.listMiningWallets(ctx, c)
	}

	for _, w := range wallets {
		wid := w.ID
		// 2. Reveal any unrevealed active-round commits if inside the reveal window.
		round := e.CurrentRound(ctx, c)
		if round.RoundSlot > 0 {
			var unrevealed int
			_ = e.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND kind = 'commit' AND revealed = 0`, wid, c, int64(round.RoundSlot)).Scan(&unrevealed)
			if unrevealed > 0 {
				if round.RemainingSec > revealWindowEndRemSec && round.RemainingSec <= revealWindowStartRemSec {
					if !e.fixture {
						e.invalidateRPCCacheScoped(c, wid, false)
					}
					plan, pErr := e.buildGroupedRevealRequests(ctx, wid, c, round.RoundSlot)
					if pErr != nil {
						actions = append(actions, ReconcileStopAction{Step: "reveal", Status: "error", Detail: pErr.Error()})
					} else if len(plan.Batches) == 0 && plan.UnsealErr != nil {
						actions = append(actions, ReconcileStopAction{Step: "reveal", Status: "error", Detail: plan.UnsealErr.Error()})
					} else {
						revealedCount := plan.AlreadyRevealed
						lastSig := ""
						var firstErr error
						bind := e.resolveClusterBinding(ctx, c)
						for _, batch := range plan.Batches {
							bReq := batch.Request
							bReq.Autonomous = true
							if _, led, rErr := e.submitRevealBatchWithJobs(ctx, c, bind, bReq, batch.Jobs); rErr != nil {
								if firstErr == nil {
									firstErr = rErr
								}
							} else {
								if led != nil && led.TxSignature != "" {
									lastSig = led.TxSignature
								}
								if led != nil && led.State == custody.LedgerConfirmed {
									revealedCount += len(batch.Jobs)
								}
							}
						}
						if firstErr != nil {
							actions = append(actions, ReconcileStopAction{Step: "reveal", Status: "error", Detail: firstErr.Error()})
						} else if revealedCount > 0 {
							actions = append(actions, ReconcileStopAction{Step: "reveal", Status: "done", Detail: fmt.Sprintf("Revealed %d commit(s) for round #%d", revealedCount, round.RoundSlot), TxSignature: lastSig})
						}
					}
				} else {
					actions = append(actions, ReconcileStopAction{
						Step:   "reveal",
						Status: "skipped",
						Detail: fmt.Sprintf("%d commit(s) awaiting reveal window (round #%d ends in %ds)", unrevealed, round.RoundSlot, round.RemainingSec),
					})
				}
			}
		}

		// 3. Claim all settled SOL / WENSAT / BTC rewards.
		claimedEntries, cErr := e.SubmitClaimAll(ctx, ClaimAllRequest{WalletID: wid, Cluster: c})
		if cErr != nil {
			actions = append(actions, ReconcileStopAction{Step: "claim", Status: "error", Detail: cErr.Error()})
		} else if len(claimedEntries) > 0 {
			actions = append(actions, ReconcileStopAction{
				Step:        "claim",
				Status:      "done",
				Detail:      fmt.Sprintf("Submitted %d reward claim tx(s)", len(claimedEntries)),
				TxSignature: claimedEntries[len(claimedEntries)-1].TxSignature,
			})
		} else {
			actions = append(actions, ReconcileStopAction{Step: "claim", Status: "skipped", Detail: "No claimable round rewards"})
		}

		// 4. Close open spent nonces to recover SOL rent.
		if len(claimedEntries) > 0 {
			e.invalidateRPCCacheScoped(c, wid, false)
		}
		settledItems, _ := e.ListSettledItemsForCluster(ctx, c, wid)
		seenNonces := make(map[string]bool)
		closedNonces := 0
		var lastNonceSig string
		for _, it := range settledItems {
			if it.HistoryOnly || it.Nonce == 0 || it.NonceClosed {
				continue
			}
			// Only close nonces once all claimable rewards for the round are already settled cleanly.
			needsClaim := (!it.SolClaimed && (it.SolLamports > 0 || (it.SolEscape && it.EscapeSolLamports > 0))) ||
				it.VestedAtoms > 0 ||
				(!it.BtcClaimed && it.BtcAtoms > 0)
			if needsClaim {
				continue
			}
			key := fmt.Sprintf("%d:%d", it.RoundSlot, it.Nonce/64)
			if seenNonces[key] {
				continue
			}
			seenNonces[key] = true
			if _, led, nErr := e.SubmitCloseNonce(ctx, CloseNonceRequest{WalletID: wid, Cluster: c, RoundSlot: it.RoundSlot, Nonce: it.Nonce}); nErr != nil {
				actions = append(actions, ReconcileStopAction{Step: "close_nonce", Status: "error", Detail: nErr.Error()})
			} else {
				closedNonces++
				if led != nil {
					lastNonceSig = led.TxSignature
				}
			}
		}
		if closedNonces > 0 {
			actions = append(actions, ReconcileStopAction{
				Step:        "close_nonce",
				Status:      "done",
				Detail:      fmt.Sprintf("Closed %d nonce PDA(s) & reclaimed SOL rent", closedNonces),
				TxSignature: lastNonceSig,
			})
		}

		// 5. Optional staking unwind (WENSAT claim reward / activate / unstake + FCOD redeem).
		if req.IncludeStaking {
			actions = append(actions, e.unwindStakingForStop(ctx, c, w)...)
		}
	}

	e.invalidateRPCCacheScoped(c, req.WalletID, true)
	preflight, pErr := e.PreflightStop(ctx, c, req.WalletID)
	if pErr != nil {
		return ReconcileStopResult{Actions: actions}, pErr
	}
	if !preflight.CanStopCompletely && !e.fixture && e.IsMiningEnabled() {
		// Ensure background SelfKeeper drains remaining reveals, settlements, claims, nonces & staking.
		e.Start(e.longLivedCtx())
	}
	e.publish(MiningEvent{Event: "lifecycle.updated", Cluster: c})
	return ReconcileStopResult{Actions: actions, Preflight: preflight}, nil
}

func (e *Engine) unwindStakingForStop(ctx context.Context, c string, w custody.WalletPublic) []ReconcileStopAction {
	wid := w.ID
	var actions []ReconcileStopAction
	if stk, err := e.StakingOverview(ctx, c, wid); err == nil {
		if stk.ClaimableBtc > 0 {
			if _, led, cErr := e.SubmitClaimStaking(ctx, StakeActionRequest{WalletID: wid, Cluster: c}); cErr != nil {
				actions = append(actions, ReconcileStopAction{Step: "stake_claim", Status: "error", Detail: cErr.Error()})
			} else {
				sig := ""
				if led != nil {
					sig = led.TxSignature
				}
				actions = append(actions, ReconcileStopAction{Step: "stake_claim", Status: "done", Detail: "Claimed pending BTC staking rewards", TxSignature: sig})
			}
		}
		if stk.UserPendingSat > 0 && stk.CanActivate {
			if _, led, aErr := e.SubmitActivateStake(ctx, StakeActionRequest{WalletID: wid, Cluster: c}); aErr != nil {
				actions = append(actions, ReconcileStopAction{Step: "stake_activate", Status: "error", Detail: aErr.Error()})
			} else {
				sig := ""
				if led != nil {
					sig = led.TxSignature
				}
				actions = append(actions, ReconcileStopAction{Step: "stake_activate", Status: "done", Detail: "Activated warmed WENSAT stake", TxSignature: sig})
				stk.UserActiveSat += stk.UserPendingSat
			}
		} else if stk.UserPendingSat > 0 {
			actions = append(actions, ReconcileStopAction{Step: "stake_activate", Status: "skipped", Detail: "Pending WENSAT stake still in warmup window"})
		}
		if stk.UserActiveSat > 0 {
			if _, led, uErr := e.SubmitUnstake(ctx, StakeActionRequest{WalletID: wid, Cluster: c, AmountSAT: stk.UserActiveSat}); uErr != nil {
				actions = append(actions, ReconcileStopAction{Step: "unstake_wensat", Status: "error", Detail: uErr.Error()})
			} else {
				sig := ""
				if led != nil {
					sig = led.TxSignature
				}
				actions = append(actions, ReconcileStopAction{Step: "unstake_wensat", Status: "done", Detail: fmt.Sprintf("Unstaked %.4f WENSAT", stk.UserActiveSat), TxSignature: sig})
			}
		}
	}
	if fcod, err := e.GetFcodStakingState(ctx, c, wid); err == nil && fcod.Configured && fcod.WalletXfcodBalance > 0 {
		if _, led, fErr := e.SubmitFcodStakeAction(ctx, "redeem", FcodStakeActionRequest{WalletID: wid, Cluster: c, Amount: fcod.WalletXfcodBalance, SlippageBps: 100}); fErr != nil {
			actions = append(actions, ReconcileStopAction{Step: "redeem_fcod", Status: "error", Detail: fErr.Error()})
		} else {
			sig := ""
			if led != nil {
				sig = led.TxSignature
			}
			actions = append(actions, ReconcileStopAction{Step: "redeem_fcod", Status: "done", Detail: fmt.Sprintf("Redeemed %.4f xFCOD", fcod.WalletXfcodBalance), TxSignature: sig})
		}
	}
	return actions
}

// maybeFinalizeAutoDrain checks if all open rounds, claims, nonces & optional stakes are clear
// while mining_stopping=true and automatically finalizes DeactivateMining without blocking the keeper goroutine.
func (e *Engine) maybeFinalizeAutoDrain(ctx context.Context, fallbackCluster string) (bool, string, error) {
	if !e.IsMiningEnabled() || !e.IsMiningStopping() {
		return false, "", nil
	}
	drainCluster, drainWalletID := e.stoppingTarget()
	if drainCluster == "" {
		drainCluster = normalizeCluster(nonEmptyStr(fallbackCluster, "devnet"))
	}
	var errMsg string
	didUnwind := false
	if e.isStoppingIncludeStaking() {
		var wallets []custody.WalletPublic
		if strings.TrimSpace(drainWalletID) != "" {
			if w := e.resolveMiningWallet(ctx, drainCluster, drainWalletID); w != nil {
				wallets = append(wallets, *w)
			}
		} else {
			wallets = e.listMiningWallets(ctx, drainCluster)
		}
		for _, w := range wallets {
			for _, act := range e.unwindStakingForStop(ctx, drainCluster, w) {
				if act.Status == "done" {
					didUnwind = true
				}
				if act.Status == "error" && errMsg == "" {
					errMsg = act.Detail
				}
			}
		}
	}
	if didUnwind {
		e.invalidateRPCCacheScoped(drainCluster, drainWalletID, false)
	}
	preflight, pErr := e.PreflightStop(ctx, drainCluster, drainWalletID)
	if pErr != nil {
		return false, "draining", pErr
	}
	if !preflight.CanStopCompletely || (e.isStoppingIncludeStaking() && preflight.HasStaking) {
		summary := "draining"
		reasons := append([]string(nil), preflight.BlockingReasons...)
		if e.isStoppingIncludeStaking() && preflight.HasStaking {
			reasons = append(reasons, "awaiting staking unwind")
		}
		if len(reasons) > 0 {
			summary = "draining: " + strings.Join(reasons, "; ")
		}
		var outErr error
		if errMsg != "" {
			outErr = errors.New(errMsg)
		}
		return false, summary, outErr
	}
	if _, _, dErr := e.deactivateMiningInternal(ctx, DeactivateMiningRequest{
		Cluster:  drainCluster,
		WalletID: drainWalletID,
	}, false); dErr != nil {
		return false, "draining", dErr
	}
	return true, "drain complete; mining stopped", nil
}

// DeactivateMining verifies all commitments/rewards/nonces/stakes are clear (or forced safely)
// and shuts down both SelfKeeper and MiningPriceRecorder back to Stage 0 (inactive).
func (e *Engine) DeactivateMining(ctx context.Context, req DeactivateMiningRequest) (MiningLifecycleStatus, *StopPreflightStatus, error) {
	return e.deactivateMiningInternal(ctx, req, true)
}

func (e *Engine) deactivateMiningInternal(ctx context.Context, req DeactivateMiningRequest, waitForKeeper bool) (MiningLifecycleStatus, *StopPreflightStatus, error) {
	c := normalizeCluster(req.Cluster)
	preflight, err := e.PreflightStop(ctx, c, req.WalletID)
	if err != nil {
		return MiningLifecycleStatus{}, nil, err
	}
	if !preflight.CanStopCompletely {
		if !req.Force {
			return MiningLifecycleStatus{}, &preflight, fmt.Errorf("%w: %s", ErrStopBlocked, strings.Join(preflight.BlockingReasons, "; "))
		}
		if preflight.UnrevealedCommits > 0 && !req.AcknowledgeForfeit {
			return MiningLifecycleStatus{}, &preflight, fmt.Errorf("%w: %d unrevealed commit(s) require acknowledgeForfeit=true to force shutdown", ErrStopBlocked, preflight.UnrevealedCommits)
		}
	}
	if err := e.writeSetting(ctx, settingSelfKeeperEnabled, "false"); err != nil {
		return MiningLifecycleStatus{}, nil, err
	}
	if err := e.writeSetting(ctx, settingMiningStopping, "false"); err != nil {
		return MiningLifecycleStatus{}, nil, err
	}
	e.clearStoppingMetadata(ctx)
	if err := e.writeSetting(ctx, settingMiningEnabled, "false"); err != nil {
		return MiningLifecycleStatus{}, nil, err
	}
	if waitForKeeper {
		e.StopKeeper()
	} else {
		e.cancelKeeperAsync()
	}
	e.stopWSWatcher()
	if e.priceRecorder != nil {
		e.priceRecorder.Stop()
	}
	e.publish(MiningEvent{Event: "lifecycle.updated", Cluster: c})
	return e.GetLifecycleStatus(ctx, c, req.WalletID), &preflight, nil
}

// TestMiningRPC checks connectivity, genesis hash, cluster, slot, and latency for either
// a candidate RPC URL or the currently configured wallet/default RPC, without leaking keys.
func (e *Engine) TestMiningRPC(ctx context.Context, req RPCTestRequest) RPCTestResult {
	c := normalizeCluster(req.Cluster)
	rawURL := strings.TrimSpace(req.RPCURL)
	if rawURL != "" {
		allowLoopback := e.fixture || strings.HasPrefix(strings.ToLower(rawURL), "http://127.0.0.1") || strings.HasPrefix(strings.ToLower(rawURL), "http://localhost")
		canonURL, hostOnly, err := custody.ValidateSolanaRPCURLWithOptions(rawURL, allowLoopback)
		if err != nil {
			return RPCTestResult{OK: false, Error: err.Error()}
		}
		var transport http.RoundTripper
		if e.httpClient != nil && e.httpClient != e.safeHTTPClient && e.httpClient.Transport != nil {
			transport = e.httpClient.Transport
		} else {
			transport = netguard.NewSafeTransport(netguard.Options{AllowLoopback: allowLoopback})
		}
		start := time.Now()
		st, _, _, err := custody.VerifyAndPinRPC(ctx, transport, canonURL, "", "", false)
		if err != nil {
			return RPCTestResult{OK: false, SanitizedHost: hostOnly, Error: err.Error()}
		}
		slot := e.fetchSlotDirect(ctx, &http.Client{Transport: transport, Timeout: 6 * time.Second}, canonURL)
		latMs := st.LatencyMs
		if latMs <= 0 {
			latMs = time.Since(start).Milliseconds()
		}
		return RPCTestResult{
			OK:            true,
			SanitizedHost: st.Host,
			GenesisHash:   st.GenesisHash,
			Cluster:       st.Cluster,
			Slot:          slot,
			LatencyMs:     latMs,
			WitnessStatus: st.WitnessStatus,
		}
	}

	// No URL supplied: test already-configured RoleMining wallet or Workspace Default RPC inside custody.
	var probeKeyBytes [32]byte
	_, _ = rand.Read(probeKeyBytes[:])
	probeAddr := onchain.Base58(probeKeyBytes[:])
	start := time.Now()
	if e.custody != nil {
		wid := strings.TrimSpace(req.WalletID)
		if wid == "" {
			if w := e.resolveMiningWallet(ctx, c, ""); w != nil {
				wid = w.ID
			}
		}
		if wid != "" {
			res, err := e.custody.ReadWalletAccountsSlicedRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), wid, []string{probeAddr}, 0, 1)
			latMs := time.Since(start).Milliseconds()
			if err != nil {
				return RPCTestResult{OK: false, Error: err.Error()}
			}
			w, _ := e.custody.GetWallet(ctx, wid)
			return RPCTestResult{
				OK:            true,
				SanitizedHost: nonEmptyStr(res.RPCHost, w.RPC.Host),
				GenesisHash:   w.RPC.GenesisHash,
				Cluster:       nonEmptyStr(res.Cluster, w.RPC.Cluster),
				LatencyMs:     latMs,
				WitnessStatus: w.RPC.WitnessStatus,
			}
		}
		defStatus, dErr := e.custody.GetDefaultRPC(ctx)
		if dErr == nil && defStatus.Configured {
			res, err := e.custody.ReadDefaultSolanaAccountsSlicedRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), []string{probeAddr}, 0, 1)
			latMs := time.Since(start).Milliseconds()
			if err != nil {
				return RPCTestResult{OK: false, SanitizedHost: defStatus.Host, Error: err.Error()}
			}
			return RPCTestResult{
				OK:            true,
				SanitizedHost: nonEmptyStr(res.RPCHost, defStatus.Host),
				GenesisHash:   defStatus.GenesisHash,
				Cluster:       nonEmptyStr(res.Cluster, defStatus.Cluster),
				LatencyMs:     latMs,
				WitnessStatus: defStatus.WitnessStatus,
			}
		}
	}
	if e.fixture {
		return RPCTestResult{
			OK:            true,
			SanitizedHost: "simulation",
			GenesisHash:   custody.SolanaDevnetGenesis,
			Cluster:       c,
			Slot:          528_605_500,
			LatencyMs:     1,
			WitnessStatus: "verified",
		}
	}
	return RPCTestResult{OK: false, SanitizedHost: sanitizeRPCHost(e.devnetRPC), Error: "no personal Solana RPC configured"}
}

func (e *Engine) fetchSlotDirect(ctx context.Context, cli *http.Client, rpcURL string) uint64 {
	if cli == nil || strings.TrimSpace(rpcURL) == "" {
		return 0
	}
	reqBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"getSlot","params":[{"commitment":"confirmed"}]}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcURL, strings.NewReader(string(reqBody)))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cli.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var parsed struct {
		Result uint64 `json:"result"`
	}
	if json.NewDecoder(resp.Body).Decode(&parsed) == nil {
		return parsed.Result
	}
	return 0
}

// StopSessionsForWallet stops all active or paused 2r+ mining sessions for walletID.
func (e *Engine) StopSessionsForWallet(ctx context.Context, walletID string) int {
	if e == nil || e.db == nil {
		return 0
	}
	wid := strings.TrimPrefix(strings.TrimSpace(walletID), "@wallet:")
	if wid == "" {
		return 0
	}
	sessions, err := e.ListSessionsForWallet(ctx, wid)
	if err != nil {
		return 0
	}
	stopped := 0
	for _, sess := range sessions {
		if sess.Status == "active" || sess.Status == "paused" {
			if _, sErr := e.SetSessionStatus(ctx, sess.ID, "stopped"); sErr == nil {
				stopped++
			}
		}
	}
	return stopped
}

// PreflightWalletRemoval inventories all mining sessions, unrevealed commits, in-flight rounds,
// unclaimed rewards, open nonce rent PDAs, and staking positions blocking wallet removal or archiving.
func (e *Engine) PreflightWalletRemoval(ctx context.Context, walletID string) (WalletRemovalPreflight, error) {
	wid := strings.TrimPrefix(strings.TrimSpace(walletID), "@wallet:")
	out := WalletRemovalPreflight{
		WalletID:              wid,
		BlockingReasons:       []string{},
		DeleteBlockingReasons: []string{},
	}
	if e == nil || e.db == nil {
		return out, errors.New("mining store unavailable")
	}
	if wid == "" {
		return out, errors.New("walletId is required")
	}
	clusters := []string{"devnet"}
	seenCluster := map[string]bool{"devnet": true}
	if e.IsMainnetEnabled(ctx) {
		clusters = append(clusters, "mainnet-beta")
		seenCluster["mainnet-beta"] = true
	}
	if e.custody != nil {
		if w, err := e.custody.GetWallet(ctx, wid); err == nil {
			out.Draining = w.Policy.Draining
			out.Archived = w.Policy.Archived
			if c := normalizeCluster(w.RPC.Cluster); (c == "devnet" || c == "mainnet-beta") && !seenCluster[c] {
				clusters = append(clusters, c)
				seenCluster[c] = true
			}
			if w.Policy.Mining != nil {
				if c := normalizeCluster(w.Policy.Mining.Cluster); (c == "devnet" || c == "mainnet-beta") && !seenCluster[c] {
					clusters = append(clusters, c)
					seenCluster[c] = true
				}
			}
		}
	}
	for _, c := range clusters {
		pf, err := e.PreflightStop(ctx, c, wid)
		if err != nil || pf.VerificationPending {
			out.BlockingReasons = append(out.BlockingReasons, pendingExitReason)
		}
		if err != nil {
			continue
		}
		if pf.ActiveSessions > out.ActiveSessions {
			out.ActiveSessions = pf.ActiveSessions
		}
		out.UnrevealedCommits += pf.UnrevealedCommits
		out.InFlightRounds += pf.InFlightRounds
		out.ClaimableRounds += pf.ClaimableRounds
		out.OpenNonces += pf.OpenNonces
		out.WensatWarmingAtoms += pf.WensatWarmingAtoms
		out.WensatActiveAtoms += pf.WensatActiveAtoms
		out.WensatPendingRewardAtoms += pf.WensatPendingRewardAtoms
		out.FcodDepositedAtoms += pf.FcodDepositedAtoms
		out.FcodXfcodAtoms += pf.FcodXfcodAtoms
	}
	out.HasStaking = out.WensatWarmingAtoms > 0 || out.WensatActiveAtoms > 0 || out.WensatPendingRewardAtoms > 0 || out.FcodXfcodAtoms > 0
	if out.ActiveSessions > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d active mining session(s)", out.ActiveSessions))
	}
	if out.UnrevealedCommits > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d unrevealed commit(s) risking 10%% forfeiture", out.UnrevealedCommits))
	}
	if out.InFlightRounds > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d round(s) still awaiting settlement", out.InFlightRounds))
	}
	if out.ClaimableRounds > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d settled round(s) with unclaimed rewards", out.ClaimableRounds))
	}
	if out.OpenNonces > 0 {
		out.BlockingReasons = append(out.BlockingReasons, fmt.Sprintf("%d unclosed nonce PDA(s) holding SOL rent", out.OpenNonces))
	}
	if out.HasStaking {
		out.BlockingReasons = append(out.BlockingReasons, "open WENSAT or FCOD/xFCOD staking position")
	}
	out.CanArchive = len(out.BlockingReasons) == 0
	out.DeleteBlockingReasons = append([]string(nil), out.BlockingReasons...)
	out.CanDelete = len(out.DeleteBlockingReasons) == 0
	return out, nil
}

// Keep unused sql import check satisfied cleanly if SQL scanning helpers expand later.
var _ = sql.ErrNoRows
