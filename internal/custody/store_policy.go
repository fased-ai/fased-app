package custody

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
)

// CheckPolicyRole accepts an omitted role for partial settings. A role is
// assigned at enrollment and cannot be replaced by a policy update.
func (w WalletPublic) CheckPolicyRole(role string) error {
	if role != "" && role != w.Role {
		return ErrRoleDenied
	}
	return nil
}

// UpdatePolicy validates and applies a signer policy update.
// Lifecycle changes bind the reviewed revision even when tightening. Other
// tightening (including emergency freeze) does not require confirmation.
func (s *Service) UpdatePolicy(ctx context.Context, walletID string, rawNext WalletPolicy, confirmLoosen bool, expectedPolicyHash, actor string) (WalletPublic, error) {
	if _, err := policyMicros(rawNext); err != nil {
		return WalletPublic{}, err
	}
	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cur, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletPublic{}, err
	}
	if err := cur.CheckPolicyRole(rawNext.Role); err != nil {
		return WalletPublic{}, err
	}
	next := NormalizePolicy(rawNext)
	next.Role = cur.Role
	next = NormalizePolicy(next)
	if cur.Custody == CustodyHardware {
		next.AutoConfirmManual = false
	}

	// Validate approval mode, numeric bounds, destinations, programs, and token caps strictly.
	switch next.ApprovalMode {
	case ApprovalManualReview, ApprovalSemiAuto, ApprovalBoundedAuto:
	default:
		return WalletPublic{}, fmt.Errorf("invalid approval mode %q", next.ApprovalMode)
	}
	if err := ValidateWalletPolicyNumbers(rawNext); err != nil {
		return WalletPublic{}, err
	}
	if err := ValidateWalletPolicyNumbers(next); err != nil {
		return WalletPublic{}, err
	}
	next.Operations = normalizeMiningOps(next.Operations)
	seenMints := map[string]bool{}
	for _, tc := range next.TokenCaps {
		mint := strings.TrimSpace(tc.Mint)
		if _, _, mErr := ValidateSolanaPublicAddress(mint); mErr != nil {
			return WalletPublic{}, fmt.Errorf("invalid token cap mint %q", tc.Mint)
		}
		if seenMints[mint] {
			return WalletPublic{}, fmt.Errorf("duplicate token cap mint %q", mint)
		}
		seenMints[mint] = true
		if tc.Decimals > 18 {
			return WalletPublic{}, fmt.Errorf("invalid token decimals %d for %s", tc.Decimals, mint)
		}
		if tc.MaxDailyRaw > 0 && tc.MaxPerTxRaw > tc.MaxDailyRaw {
			return WalletPublic{}, fmt.Errorf("token cap maxPerTxRaw exceeds maxDailyRaw for %s", mint)
		}
	}
	for _, p := range next.Programs {
		if _, _, pErr := ValidateSolanaPublicAddress(p); pErr != nil {
			return WalletPublic{}, fmt.Errorf("invalid program ID %q", p)
		}
	}
	for _, d := range next.Destinations {
		if !strings.HasPrefix(d, "@wallet:") {
			if _, _, dErr := ValidateSolanaPublicAddress(d); dErr != nil {
				return WalletPublic{}, fmt.Errorf("invalid destination address %q", d)
			}
		}
	}
	if next.Mining != nil {
		if cur.Role != RoleMining {
			return WalletPublic{}, fmt.Errorf("%w: MiningPolicy requires role=mining", ErrRoleDenied)
		}
		var vm *onchain.WENMiningVerifiedManifest
		if m, mErr := s.getVerifiedMiningManifestLocked(ctx); mErr == nil {
			vm = m
		}
		// An unbound, disabled policy can be edited (including a freeze) before
		// Mainnet deployment. Reviews and signing always validate the manifest.
		if !dormantMainnetPolicy(cur.Policy.Mining) || !dormantMainnetPolicy(next.Mining) {
			if mErr := ValidateMiningPolicyWithManifest(next.Mining, vm); mErr != nil {
				return WalletPublic{}, mErr
			}
		}
		normM := NormalizeMiningPolicy(next.Mining)
		if cur.RPC.Cluster != "" && cur.RPC.Cluster != "custom" && normM != nil && normM.Cluster != cur.RPC.Cluster {
			return WalletPublic{}, fmt.Errorf("%w: mining cluster %q does not match wallet pinned RPC cluster %q", ErrPolicyDenied, normM.Cluster, cur.RPC.Cluster)
		}
		if next.Mining.Cluster == "mainnet-beta" && next.Mining.AllowMainnet {
			rpcCreds, rErr := s.unsealRPCLocked(ctx, cur.ID)
			if rErr != nil {
				return WalletPublic{}, rErr
			}
			origHash := cur.Policy.PolicyHash
			origRPCVersion := cur.RPC.Version
			origRPCCluster := cur.RPC.Cluster
			cl := vm.Payload.Clusters["mainnet-beta"]
			locked = false
			s.mu.Unlock()
			bErr := s.verifyMiningProgramOnChain(ctx, rpcCreds.PrimaryURL, next.Mining, cl)
			s.mu.Lock()
			locked = true
			if s.closed || s.db == nil {
				return WalletPublic{}, errors.New("custody store closed")
			}
			if bErr != nil {
				return WalletPublic{}, fmt.Errorf("%w: Mainnet WEN mining on-chain verification failed: %v", ErrPolicyDenied, bErr)
			}
			cur, err = s.getWalletLocked(ctx, cur.ID)
			if err != nil {
				return WalletPublic{}, err
			}
			if cur.Role != RoleMining {
				return WalletPublic{}, fmt.Errorf("%w: MiningPolicy requires role=mining", ErrRoleDenied)
			}
			if cur.Policy.PolicyHash != origHash || cur.RPC.Version != origRPCVersion || cur.RPC.Cluster != origRPCCluster {
				return WalletPublic{}, ErrPolicyConflict
			}
			var vm2 *onchain.WENMiningVerifiedManifest
			if m2, mErr := s.getVerifiedMiningManifestLocked(ctx); mErr == nil {
				vm2 = m2
			}
			if mErr := ValidateMiningPolicyWithManifest(next.Mining, vm2); mErr != nil {
				return WalletPublic{}, mErr
			}
			if vm2 == nil || !reflect.DeepEqual(vm2.Payload.Clusters["mainnet-beta"], cl) {
				return WalletPublic{}, ErrPolicyConflict
			}
		}
	}

	tightening := IsPolicyTighterOrEqual(cur.Policy, next)
	if !tightening && !confirmLoosen {
		return WalletPublic{}, fmt.Errorf("%w: expanding policy requires explicit owner confirmation", ErrPolicyDenied)
	}
	lifecycle := cur.Policy.Archived != next.Archived || cur.Policy.Draining != next.Draining
	if (!tightening || lifecycle) && strings.TrimSpace(expectedPolicyHash) != cur.Policy.PolicyHash {
		return WalletPublic{}, ErrPolicyConflict
	}

	next.Version = cur.Policy.Version + 1
	next.PolicyHash = ComputePolicyHash(next)
	polBytes, _ := json.Marshal(next)
	nowSec := s.now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE wallets SET policy_json = ?, policy_acknowledged = 1, updated_at = ? WHERE id = ?`,
		string(polBytes), nowSec, cur.ID,
	); err != nil {
		return WalletPublic{}, err
	}
	kind := "policy_tightened"
	if !tightening {
		kind = "policy_updated"
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur.ID, kind, firstStr(actor, "owner"), fmt.Sprintf("Policy v%d applied (mode=%s frozen=%t)", next.Version, next.ApprovalMode, next.Frozen), next.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, cur.ID)
}

// RenameWallet updates a Solana wallet's display label without changing its handle, key, or policy.
func (s *Service) RenameWallet(ctx context.Context, walletID, name, actor string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" || len([]rune(cleanName)) > 64 {
		return WalletPublic{}, errors.New("wallet name must be 1–64 characters")
	}
	cur, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletPublic{}, err
	}
	nowSec := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE wallets SET name = ?, updated_at = ? WHERE id = ?`, cleanName, nowSec, cur.ID); err != nil {
		return WalletPublic{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur.ID, "wallet_renamed", firstStr(actor, "owner"),
		fmt.Sprintf("Renamed wallet %q -> %q", cur.Name, cleanName), cur.Policy.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, cur.ID)
}

// SetFreeze toggles emergency freeze immediately on a wallet without requiring loosen confirmation.
func (s *Service) SetFreeze(ctx context.Context, walletID string, frozen bool, reason, actor string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cur, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletPublic{}, err
	}
	if !frozen && cur.Policy.Frozen {
		// Unfreezing is an authority expansion -> bump version cleanly.
		cur.Policy.Frozen = false
		cur.Policy.FreezeReason = ""
	} else {
		cur.Policy.Frozen = frozen
		cur.Policy.FreezeReason = strings.TrimSpace(reason)
	}
	cur.Policy.Version++
	cur.Policy.PolicyHash = ComputePolicyHash(cur.Policy)
	polBytes, _ := json.Marshal(cur.Policy)
	nowSec := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE wallets SET policy_json = ?, updated_at = ? WHERE id = ?`,
		string(polBytes), nowSec, cur.ID,
	); err != nil {
		return WalletPublic{}, err
	}
	action := "wallet_frozen"
	if !frozen {
		action = "wallet_unfrozen"
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur.ID, action, firstStr(actor, "owner"), fmt.Sprintf("%s: %s", action, cur.Policy.FreezeReason), cur.Policy.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, cur.ID)
}

// UpdateConnections updates explicit module/agent bindings enforcing role constraints.
func (s *Service) UpdateConnections(ctx context.Context, walletID string, rawConn WalletConnections, actor string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cur, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletPublic{}, err
	}
	conn, err := ValidateConnectionsForRole(cur.Role, rawConn)
	if err != nil {
		return WalletPublic{}, err
	}
	nowSec := s.now().UTC().Unix()
	if conn.DefaultAgentWallet {
		// Ensure singleton default agent wallet across custody store.
		rows, rErr := s.db.QueryContext(ctx, `SELECT id, connections_json FROM wallets WHERE id != ?`, cur.ID)
		if rErr == nil {
			var updates []struct {
				id  string
				raw string
			}
			for rows.Next() {
				var oid, craw string
				if rows.Scan(&oid, &craw) == nil {
					var oc WalletConnections
					if json.Unmarshal([]byte(craw), &oc) == nil && oc.DefaultAgentWallet {
						oc.DefaultAgentWallet = false
						b, _ := json.Marshal(oc)
						updates = append(updates, struct {
							id  string
							raw string
						}{oid, string(b)})
					}
				}
			}
			_ = rows.Close()
			for _, u := range updates {
				_, _ = s.db.ExecContext(ctx, `UPDATE wallets SET connections_json = ?, updated_at = ? WHERE id = ?`, u.raw, nowSec, u.id)
			}
		}
	}
	conBytes, _ := json.Marshal(conn)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE wallets SET connections_json = ?, updated_at = ? WHERE id = ?`,
		string(conBytes), nowSec, cur.ID,
	); err != nil {
		return WalletPublic{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur.ID, "connections_updated", firstStr(actor, "owner"), fmt.Sprintf("agents=%v manual=%t bots=%t venues=%v", conn.AgentIDs, conn.AllowTradeManual, conn.AllowTradeBots, conn.AllowedVenues), cur.Policy.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, cur.ID)
}

// UpdatePolicyAndConnections validates role-scoped connections first and then applies
// both policy and connections updates cleanly under a single owner authorization.
func (s *Service) UpdatePolicyAndConnections(ctx context.Context, walletID string, next WalletPolicy, rawConn WalletConnections, confirmLoosen bool, expectedPolicyHash, actor string) (WalletPublic, error) {
	cur, err := s.GetWallet(ctx, walletID)
	if err != nil {
		return WalletPublic{}, err
	}
	if _, err := ValidateConnectionsForRole(cur.Role, rawConn); err != nil {
		return WalletPublic{}, err
	}
	if _, err := s.UpdatePolicy(ctx, walletID, next, confirmLoosen, expectedPolicyHash, actor); err != nil {
		return WalletPublic{}, err
	}
	return s.UpdateConnections(ctx, walletID, rawConn, actor)
}

const fallbackSOLPriceUSD = 250.0

// effectiveSOLPriceUSD returns the live SOL/USD price for policy USD cap checks,
// preferring cfg.SOLPriceUSD, then the 5-minute Helius DAS price cache, and falling
// back to a conservative $250/SOL offline ceiling when unpriced. Must be called outside s.mu.
func (s *Service) effectiveSOLPriceUSD(ctx context.Context) float64 {
	if s != nil && s.cfg.SOLPriceUSD != nil {
		if px := s.cfg.SOLPriceUSD(ctx); px > 0 && !math.IsNaN(px) && !math.IsInf(px, 0) {
			if s.rpcRT != nil {
				s.rpcRT.recordSOLPrice(px, s.now())
			}
			return px
		}
	}
	if s != nil && s.rpcRT != nil {
		if px := s.rpcRT.cachedSOLPrice(s.now()); px > 0 && !math.IsNaN(px) && !math.IsInf(px, 0) {
			return px
		}
	}
	return fallbackSOLPriceUSD
}

func effectiveSOLValuationUSD(solPriceUSD float64, lamports uint64, callerHintUSD float64) float64 {
	if solPriceUSD <= 0 || math.IsNaN(solPriceUSD) || math.IsInf(solPriceUSD, 0) {
		solPriceUSD = fallbackSOLPriceUSD
	}
	signerEst := (float64(lamports) / 1e9) * solPriceUSD
	if callerHintUSD > signerEst && !math.IsNaN(callerHintUSD) && !math.IsInf(callerHintUSD, 0) {
		return callerHintUSD
	}
	return signerEst
}

// ResolveWallet enforces deterministic wallet selection precedence and role boundaries.
func (s *Service) ResolveWallet(ctx context.Context, sel WalletSelector) (WalletPublic, error) {
	wallets, err := s.ListWallets(ctx)
	if err != nil {
		return WalletPublic{}, err
	}
	checkEligible := func(w WalletPublic) error {
		if w.Custody == CustodyWatch || w.Role == RoleWatch {
			return fmt.Errorf("%w: watch-only wallet cannot execute", ErrRoleDenied)
		}
		if w.Policy.Frozen {
			return fmt.Errorf("%w: wallet %s is frozen", ErrPolicyDenied, w.Handle)
		}
		isMiningVenue := strings.HasPrefix(strings.ToLower(strings.TrimSpace(sel.Venue)), "wen-mining")
		if sel.IsAutonomous && (w.Role == RoleVault || (w.Role == RoleMining && !isMiningVenue) || (w.Role != RoleMining && !w.Connections.AllowTradeBots)) {
			return fmt.Errorf("%w: wallet %s is not authorized for autonomous execution", ErrRoleDenied, w.Handle)
		}
		if sel.Venue != "" {
			cleanVenue := strings.ToLower(strings.TrimSpace(sel.Venue))
			if sel.IsAutonomous {
				if len(w.Connections.AllowedVenues) == 0 || !slices.Contains(w.Connections.AllowedVenues, cleanVenue) {
					return fmt.Errorf("%w: wallet %s does not authorize autonomous execution on venue %s", ErrPolicyDenied, w.Handle, sel.Venue)
				}
			} else if len(w.Connections.AllowedVenues) > 0 && !slices.Contains(w.Connections.AllowedVenues, cleanVenue) {
				return fmt.Errorf("%w: wallet %s is not connected to venue %s", ErrPolicyDenied, w.Handle, sel.Venue)
			}
		}
		return nil
	}

	// 1. Explicit handle or walletId.
	if target := firstStr(strings.TrimPrefix(strings.TrimSpace(sel.WalletHandle), "@wallet:"), strings.TrimSpace(sel.WalletID)); target != "" {
		for _, w := range wallets {
			if w.ID == target || w.Handle == sel.WalletHandle {
				if err := checkEligible(w); err != nil {
					return WalletPublic{}, err
				}
				return w, nil
			}
		}
		return WalletPublic{}, ErrWalletNotFound
	}

	// 2. Calling skill's approved wallet grant.
	if sk := strings.TrimSpace(sel.SkillGrantID); sk != "" {
		var matches []WalletPublic
		for _, w := range wallets {
			for _, g := range w.Connections.SkillGrants {
				if g.SkillID == sk && (!sel.IsAutonomous || g.ScheduledAllowed) {
					if checkEligible(w) == nil {
						matches = append(matches, w)
					}
					break
				}
			}
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return WalletPublic{}, fmt.Errorf("%w: multiple wallets match skill %q; specify @wallet:<id>", ErrPolicyDenied, sk)
		}
	}

	// 3. Explicit agent assignment.
	if aid := strings.TrimSpace(sel.AgentID); aid != "" {
		var matches []WalletPublic
		for _, w := range wallets {
			if slices.Contains(w.Connections.AgentIDs, aid) && checkEligible(w) == nil {
				matches = append(matches, w)
			}
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return WalletPublic{}, fmt.Errorf("%w: multiple wallets assigned to agent %q; specify @wallet:<id>", ErrPolicyDenied, aid)
		}
	}

	// 4. Optional Default Agent wallet fallback.
	for _, w := range wallets {
		if w.Connections.DefaultAgentWallet && checkEligible(w) == nil {
			return w, nil
		}
	}
	return WalletPublic{}, fmt.Errorf("%w: no authorized wallet matched selection contract", ErrPolicyDenied)
}

func (s *Service) resolveDestinationAddressLocked(ctx context.Context, raw string) (canonical string, pubKey [32]byte, allowedForm string, err error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "@wallet:") {
		targetW, wErr := s.getWalletLocked(ctx, trimmed)
		if wErr != nil {
			return "", pubKey, "", wErr
		}
		canon, pk, vErr := ValidateSolanaPublicAddress(targetW.PublicKey)
		return canon, pk, targetW.Handle, vErr
	}
	canon, pk, err := ValidateSolanaPublicAddress(trimmed)
	return canon, pk, canon, err
}

func (s *Service) hasUnresolvedBroadcastLocked(ctx context.Context, walletID string) bool {
	var cnt int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM ledger WHERE wallet_id = ? AND state IN (?, ?, ?)`,
		walletID, LedgerReserved, LedgerBroadcast, LedgerUnknown,
	).Scan(&cnt)
	return err != nil || cnt > 0
}

func (s *Service) fetchBlockhashOrFixture(ctx context.Context, walletID, primaryURL, fallbackURL string) ([32]byte, uint64, error) {
	var bh [32]byte
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return sha256.Sum256([]byte("fixture-blockhash-" + walletID + "-" + fmt.Sprintf("%d", s.now().UnixNano()))), 0, nil
	}
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	cacheKey := rpcURLHashKey(primaryURL)
	if s.rpcRT != nil {
		now := s.now()
		s.rpcRT.mu.Lock()
		if hit, ok := s.rpcRT.blockhashCache[cacheKey]; ok && now.Before(hit.expiresAt) {
			s.rpcRT.mu.Unlock()
			return hit.blockhash, hit.lastValidBlockHeight, nil
		}
		s.rpcRT.mu.Unlock()
		entry, err := s.rpcRT.blockhashFlight.Do(cacheKey, func() (cachedBlockhashEntry, error) {
			b, lvh, fErr := s.fetchBlockhashUncached(ctx, primaryURL, fallbackURL)
			if fErr != nil {
				return cachedBlockhashEntry{}, fErr
			}
			ent := cachedBlockhashEntry{
				blockhash:            b,
				lastValidBlockHeight: lvh,
				expiresAt:            s.now().Add(blockhashCacheTTL),
			}
			s.rpcRT.mu.Lock()
			if len(s.rpcRT.blockhashCache) > 64 {
				clear(s.rpcRT.blockhashCache)
			}
			s.rpcRT.blockhashCache[cacheKey] = ent
			s.rpcRT.mu.Unlock()
			return ent, nil
		})
		if err != nil {
			return bh, 0, err
		}
		return entry.blockhash, entry.lastValidBlockHeight, nil
	}
	return s.fetchBlockhashUncached(ctx, primaryURL, fallbackURL)
}

func (s *Service) fetchBlockhashUncached(ctx context.Context, primaryURL, fallbackURL string) ([32]byte, uint64, error) {
	var bh [32]byte
	var bhResp struct {
		Value struct {
			Blockhash            string `json:"blockhash"`
			LastValidBlockHeight uint64 `json:"lastValidBlockHeight"`
		} `json:"value"`
	}
	_, err := rpcJSONCall(ctx, s.cfg.RPCTransport, primaryURL, "getLatestBlockhash", []any{map[string]string{"commitment": "confirmed"}}, &bhResp)
	if err != nil && strings.TrimSpace(fallbackURL) != "" {
		_, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, fallbackURL, "getLatestBlockhash", []any{map[string]string{"commitment": "confirmed"}}, &bhResp)
		if fbErr == nil {
			err = nil
		}
	}
	if err != nil {
		return bh, 0, fmt.Errorf("fetch blockhash failed: %w", err)
	}
	rawBH, err := Base58Decode(bhResp.Value.Blockhash)
	if err != nil || len(rawBH) != 32 {
		return bh, 0, errors.New("invalid recent blockhash from RPC")
	}
	copy(bh[:], rawBH)
	return bh, bhResp.Value.LastValidBlockHeight, nil
}

func (s *Service) isOwnedWalletAddressLocked(ctx context.Context, pubkey string) (owned bool, isVault bool) {
	if strings.TrimSpace(pubkey) == "" {
		return false, false
	}
	var role string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM wallets WHERE public_key = ? LIMIT 1`, strings.TrimSpace(pubkey)).Scan(&role); err != nil {
		return false, false
	}
	return true, role == RoleVault
}

func isNonTestnetSolanaCluster(cluster string) bool {
	cl := strings.ToLower(strings.TrimSpace(cluster))
	return cl != "devnet" && cl != "testnet"
}

func (s *Service) mainnetCustodyBlocked(w WalletPublic, op string) bool {
	if isMiningOperation(op) || w.Custody != CustodyNativeSigner {
		return false
	}
	// Fail closed on mainnet-beta AND unknown/"custom" genesis clusters unless mainnet custody is explicitly unlocked.
	if !isNonTestnetSolanaCluster(w.RPC.Cluster) {
		return false
	}
	return !s.cfg.FixtureMode && !s.isMainnetCustodyAllowedLocked()
}

func isOutgoingValueOp(op string) bool {
	switch op {
	case "solana.nativeTransfer", "solana.batchNativeTransfer", "solana.splTransferChecked",
		"jupiter.swap", "jupiter.triggerV1", "jupiter.recurringV1",
		DeFiOpDeposit, DeFiOpStake, DeFiOpSupply:
		return true
	default:
		return false
	}
}

func reviewSOLDebit(rev WalletReview) (uint64, error) {
	switch rev.Operation {
	case "solana.nativeTransfer", "solana.batchNativeTransfer", MiningOpCommit, MiningOpSession:
		if rev.AmountRaw > math.MaxUint64-rev.EstimatedFeeLamports {
			return 0, errors.New("debit overflows uint64")
		}
		return rev.AmountRaw + rev.EstimatedFeeLamports, nil
	case "jupiter.swap":
		if rev.Mint == onchain.SOL {
			if rev.AmountRaw > math.MaxUint64-rev.EstimatedFeeLamports {
				return 0, errors.New("debit overflows uint64")
			}
			return rev.AmountRaw + rev.EstimatedFeeLamports, nil
		}
		return rev.EstimatedFeeLamports, nil
	case "jupiter.triggerV1", "jupiter.recurringV1", DeFiOpDeposit, DeFiOpStake, DeFiOpSupply:
		if rev.Mint == onchain.SOL && rev.AmountRaw > 0 {
			if rev.AmountRaw > math.MaxUint64-rev.EstimatedFeeLamports {
				return 0, errors.New("debit overflows uint64")
			}
			return rev.AmountRaw + rev.EstimatedFeeLamports, nil
		}
		return rev.EstimatedFeeLamports, nil
	case "solana.closeTokenAccount", "solana.batchCloseTokenAccount", "solana.burnAndCloseTokenAccount":
		// Closing empty or burned dust token accounts reclaims ~0.00203928 SOL rent per account (net positive SOL).
		return 0, nil
	default:
		return rev.EstimatedFeeLamports, nil
	}
}

func reviewSPLDebit(rev WalletReview) (mint string, amountRaw uint64) {
	switch rev.Operation {
	case "solana.splTransferChecked":
		if rev.Mint != "" && rev.AmountRaw > 0 {
			return rev.Mint, rev.AmountRaw
		}
	case "jupiter.swap", "jupiter.triggerV1", "jupiter.recurringV1", DeFiOpDeposit, DeFiOpStake, DeFiOpSupply:
		if rev.Mint != "" && rev.Mint != onchain.SOL && rev.AmountRaw > 0 {
			return rev.Mint, rev.AmountRaw
		}
	}
	return "", 0
}

func findTokenCap(caps []AssetCap, mint string) (AssetCap, bool) {
	for _, tc := range caps {
		if strings.TrimSpace(tc.Mint) == mint {
			return tc, true
		}
	}
	return AssetCap{}, false
}

// PolicyProof binds host step-up and signer verification to the same role and revision.
// A pure tightening needs no proof. Connection changes always require one.
func PolicyProof(current WalletPublic, next WalletPolicy, conn *WalletConnections) string {
	next.Role = current.Role
	next.Version = current.Policy.Version + 1
	if conn != nil {
		return ComputePolicyAndConnectionsDigest(next, *conn)
	}
	if IsPolicyTighterOrEqual(current.Policy, next) {
		return ""
	}
	return ComputePolicyHash(next)
}
func EVMPolicyProof(current EVMWalletPublic, next EVMPolicy) (string, error) {
	norm, err := NormalizeEVMPolicy(current.Role, next)
	if err != nil || IsEVMPolicyTighterOrEqual(current.Policy, norm) {
		return "", err
	}
	return ComputeEVMPolicyHash(current.Role, norm), nil
}
