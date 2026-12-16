package custody

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

func (s *Service) resolveWalletCreateRPC(ctx context.Context, primaryRPCURL string) (WalletRPCStatus, string, error) {
	if strings.TrimSpace(primaryRPCURL) == "" {
		s.mu.Lock()
		if s.closed || s.db == nil {
			s.mu.Unlock()
			return WalletRPCStatus{}, "", errors.New("custody store closed")
		}
		defRPC, err := s.getDefaultRPCStatusLocked(ctx)
		s.mu.Unlock()
		if err != nil {
			return WalletRPCStatus{}, "", err
		}
		if !defRPC.Configured {
			return WalletRPCStatus{}, "", errors.New("Solana RPC URL is required (or configure a workspace default RPC first)")
		}
		return WalletRPCStatus{UsingDefaultRPC: true, Cluster: defRPC.Cluster, GenesisHash: defRPC.GenesisHash}, "", nil
	}
	if err := s.checkRPCURLsAllowed(primaryRPCURL, ""); err != nil {
		return WalletRPCStatus{}, "", err
	}
	rpcStatus, canonRPC, _, err := VerifyAndPinRPC(ctx, s.cfg.RPCTransport, primaryRPCURL, "", "", s.cfg.FixtureMode)
	if err != nil {
		return WalletRPCStatus{}, "", err
	}
	rpcStatus.UsingDefaultRPC = false
	return rpcStatus, canonRPC, nil
}

func supportedMiningRPC(rpc WalletRPCStatus) bool {
	return (rpc.Cluster == "devnet" && rpc.GenesisHash == SolanaDevnetGenesis) ||
		(rpc.Cluster == "mainnet-beta" && rpc.GenesisHash == SolanaMainnetGenesis)
}

// RPC verification runs outside the store lock. Check the identity again at
// insertion so a concurrent default switch cannot bind a key to stale pins.
func (s *Service) checkCreateRPCLocked(ctx context.Context, role string, rpc WalletRPCStatus) error {
	if rpc.UsingDefaultRPC {
		def, err := s.getDefaultRPCStatusLocked(ctx)
		if err != nil {
			return err
		}
		if !def.Configured || def.GenesisHash != rpc.GenesisHash || def.Cluster != rpc.Cluster {
			return errors.New("workspace RPC network changed during wallet creation, refresh and retry")
		}
	}
	if role == RoleMining && !supportedMiningRPC(rpc) {
		return fmt.Errorf("%w: mining requires verified Devnet or Mainnet RPC", ErrPolicyDenied)
	}
	return nil
}

func checkMiningRPC(role string, policy WalletPolicy, next WalletRPCStatus) error {
	if role == RoleMining && (!supportedMiningRPC(next) || (policy.Mining != nil && policy.Mining.Cluster != next.Cluster)) {
		return fmt.Errorf("%w: mining policy is pinned to another network, keep a matching wallet RPC override", ErrPolicyDenied)
	}
	return nil
}

func (s *Service) getDefaultRPCStatusLocked(ctx context.Context) (WalletRPCStatus, error) {
	if s.db == nil {
		return WalletRPCStatus{}, errors.New("custody store closed")
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT default_rpc_status_json FROM signer_meta WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || strings.TrimSpace(raw) == "" {
		return WalletRPCStatus{}, nil
	}
	if err != nil {
		return WalletRPCStatus{}, err
	}
	var out WalletRPCStatus
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return WalletRPCStatus{}, nil
	}
	return out, nil
}

func (s *Service) unsealDefaultRPCLocked(ctx context.Context) (sealedRPCPayload, error) {
	var nonce, ct []byte
	err := s.db.QueryRowContext(ctx, `SELECT default_rpc_nonce, default_rpc_ciphertext FROM signer_meta WHERE id = 1`).Scan(&nonce, &ct)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	if len(ct) == 0 {
		return sealedRPCPayload{}, errors.New("workspace default Solana RPC is not configured")
	}
	plain, err := s.openBytes("custody-rpc:default", nonce, ct)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	defer clear(plain)
	var out sealedRPCPayload
	if err := json.Unmarshal(plain, &out); err != nil {
		return sealedRPCPayload{}, err
	}
	return out, nil
}

// GetDefaultRPC returns the sanitized Workspace Default Solana RPC status (never raw URLs or keys).
func (s *Service) GetDefaultRPC(ctx context.Context) (WalletRPCStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletRPCStatus{}, errors.New("custody store closed")
	}
	return s.getDefaultRPCStatusLocked(ctx)
}

// SetDefaultRPC verifies, encrypts, and stores the Workspace Default Solana RPC inherited by all wallets
// without a per-wallet override. Refuses switching networks if any inheriting wallet has an unconfirmed broadcast.
func (s *Service) SetDefaultRPC(ctx context.Context, primaryURL, fallbackURL, actor string) (WalletRPCStatus, error) {
	if err := s.checkRPCURLsAllowed(primaryURL, fallbackURL); err != nil {
		return WalletRPCStatus{}, err
	}
	nextStatus, canonPrimary, canonFallback, err := VerifyAndPinRPC(ctx, s.cfg.RPCTransport, primaryURL, fallbackURL, "", s.cfg.FixtureMode)
	if err != nil {
		return WalletRPCStatus{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletRPCStatus{}, errors.New("custody store closed")
	}
	curDef, err := s.getDefaultRPCStatusLocked(ctx)
	if err != nil {
		return WalletRPCStatus{}, err
	}
	if curDef.GenesisHash != nextStatus.GenesisHash {
		// Use the same inheritance rule as GetWallet, including old rows
		// without encrypted per-wallet credentials. Fail closed on read errors.
		rows, err := s.db.QueryContext(ctx, `SELECT id,role,rpc_status_json,policy_json FROM wallets`)
		if err != nil {
			return WalletRPCStatus{}, err
		}
		defer rows.Close()
		var inheriting []string
		for rows.Next() {
			var wid, role, rpcRaw, polRaw string
			if err := rows.Scan(&wid, &role, &rpcRaw, &polRaw); err != nil {
				return WalletRPCStatus{}, err
			}
			var rpc WalletRPCStatus
			if err := json.Unmarshal([]byte(rpcRaw), &rpc); err != nil {
				return WalletRPCStatus{}, err
			}
			if rpc.Configured && !rpc.UsingDefaultRPC {
				continue
			}
			if role == RoleMining {
				var pol WalletPolicy
				if err := json.Unmarshal([]byte(polRaw), &pol); err != nil {
					return WalletRPCStatus{}, err
				}
				if err := checkMiningRPC(role, pol, nextStatus); err != nil {
					return WalletRPCStatus{}, err
				}
			}
			inheriting = append(inheriting, wid)
		}
		if err := rows.Err(); err != nil {
			return WalletRPCStatus{}, err
		}
		if err := rows.Close(); err != nil {
			return WalletRPCStatus{}, err
		}
		for _, wid := range inheriting {
			if s.hasUnresolvedBroadcastLocked(ctx, wid) {
				return WalletRPCStatus{}, fmt.Errorf("%w: cannot switch workspace RPC network while wallet %s has an unconfirmed transaction; reconcile first", ErrAmbiguousState, wid)
			}
		}
	}

	nextStatus.Version = curDef.Version + 1
	nextStatus.UsingDefaultRPC = false
	rpcBytes, _ := json.Marshal(nextStatus)
	rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonPrimary, FallbackURL: canonFallback})
	rpcNonce, rpcCT, err := s.sealBytes("custody-rpc:default", rpcSecretBytes)
	clear(rpcSecretBytes)
	if err != nil {
		return WalletRPCStatus{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletRPCStatus{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE signer_meta SET default_rpc_status_json = ?, default_rpc_nonce = ?, default_rpc_ciphertext = ? WHERE id = 1`, string(rpcBytes), rpcNonce, rpcCT); err != nil {
		return WalletRPCStatus{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, "*", "default_rpc_updated", firstStr(actor, "owner"), fmt.Sprintf("Workspace RPC v%d -> %s (%s)", nextStatus.Version, nextStatus.Host, nextStatus.Cluster), ""); err != nil {
		return WalletRPCStatus{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletRPCStatus{}, err
	}
	s.rpcRT.clearAll()
	return nextStatus, nil
}

// KeepWalletPrimary is deliberately not a URL. Older signers reject this
// request instead of interpreting an empty primary as reset-to-default.
const KeepWalletPrimary = "keep-primary"

// SetWalletRPC sets a per-wallet encrypted execution RPC override, or clears the override to inherit
// the Workspace Default Solana RPC when primaryURL is empty. Network/cluster derives automatically from
// the RPC's verified genesis hash, blocking mid-flight cluster switches during unresolved broadcasts.
func (s *Service) SetWalletRPC(ctx context.Context, walletID, primaryURL, fallbackURL, actor string) (WalletPublic, error) {
	s.mu.Lock()
	cur, err := s.getWalletLocked(ctx, walletID)
	keep := primaryURL == KeepWalletPrimary
	expected := ""
	if err == nil && keep {
		if !cur.RPC.Configured || cur.RPC.GenesisHash == "" {
			err = errors.New("wallet has no pinned primary RPC")
		} else {
			var sealed sealedRPCPayload
			sealed, err = s.unsealRPCLocked(ctx, cur.ID)
			primaryURL = sealed.PrimaryURL
			expected = cur.RPC.GenesisHash
			if err == nil && strings.TrimSpace(primaryURL) == "" {
				err = errors.New("missing stored primary RPC")
			}
		}
	}
	s.mu.Unlock()
	if err != nil {
		return WalletPublic{}, err
	}

	if strings.TrimSpace(primaryURL) == "" {
		if strings.TrimSpace(fallbackURL) != "" {
			return WalletPublic{}, errors.New("a backup RPC needs a primary")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.db == nil {
			return WalletPublic{}, errors.New("custody store closed")
		}
		cur2, err := s.getWalletLocked(ctx, cur.ID)
		if err != nil {
			return WalletPublic{}, err
		}
		defRPC, err := s.getDefaultRPCStatusLocked(ctx)
		if err != nil {
			return WalletPublic{}, err
		}
		if !defRPC.Configured {
			return WalletPublic{}, errors.New("workspace default Solana RPC is not configured")
		}
		if err := checkMiningRPC(cur2.Role, cur2.Policy, defRPC); err != nil {
			return WalletPublic{}, err
		}
		if cur2.RPC.GenesisHash != "" && defRPC.GenesisHash != "" && cur2.RPC.GenesisHash != defRPC.GenesisHash && s.hasUnresolvedBroadcastLocked(ctx, cur2.ID) {
			return WalletPublic{}, fmt.Errorf("%w: cannot switch wallet RPC network while an unconfirmed transaction is pending; reconcile first", ErrAmbiguousState)
		}
		inheritBytes, _ := json.Marshal(WalletRPCStatus{UsingDefaultRPC: true, Version: cur2.RPC.Version + 1})
		nowSec := s.now().UTC().Unix()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return WalletPublic{}, err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `UPDATE wallets SET rpc_status_json = ?, updated_at = ? WHERE id = ?`, string(inheritBytes), nowSec, cur2.ID); err != nil {
			return WalletPublic{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE wallet_keys SET rpc_nonce = ?, rpc_ciphertext = ? WHERE wallet_id = ?`, []byte{}, []byte{}, cur2.ID); err != nil {
			return WalletPublic{}, err
		}
		if err := s.appendAuditExecLocked(ctx, tx, cur2.ID, "rpc_updated", firstStr(actor, "owner"), fmt.Sprintf("RPC reset to workspace default (%s)", defRPC.Host), cur2.Policy.PolicyHash); err != nil {
			return WalletPublic{}, err
		}
		if err := tx.Commit(); err != nil {
			return WalletPublic{}, err
		}
		s.rpcRT.purgeWallet(cur2.ID)
		return s.getWalletLocked(ctx, cur2.ID)
	}

	if err := s.checkRPCURLsAllowed(primaryURL, fallbackURL); err != nil {
		return WalletPublic{}, err
	}
	nextStatus, canonPrimary, canonFallback, err := VerifyAndPinRPC(ctx, s.cfg.RPCTransport, primaryURL, fallbackURL, expected, s.cfg.FixtureMode)
	if err != nil {
		return WalletPublic{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cur2, err := s.getWalletLocked(ctx, cur.ID)
	if err != nil {
		return WalletPublic{}, err
	}
	if keep && cur2.RPC != cur.RPC {
		return WalletPublic{}, errors.New("wallet RPC changed during verification, refresh and retry")
	}
	if err := checkMiningRPC(cur2.Role, cur2.Policy, nextStatus); err != nil {
		return WalletPublic{}, err
	}
	if cur2.RPC.GenesisHash != "" && nextStatus.GenesisHash != "" && cur2.RPC.GenesisHash != nextStatus.GenesisHash && s.hasUnresolvedBroadcastLocked(ctx, cur2.ID) {
		return WalletPublic{}, fmt.Errorf("%w: cannot switch wallet RPC network while an unconfirmed transaction is pending; reconcile first", ErrAmbiguousState)
	}
	nextStatus.Version = cur2.RPC.Version + 1
	nextStatus.UsingDefaultRPC = false
	rpcBytes, _ := json.Marshal(nextStatus)
	rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonPrimary, FallbackURL: canonFallback})
	rpcNonce, rpcCT, err := s.sealBytes("custody-rpc:"+cur2.ID, rpcSecretBytes)
	clear(rpcSecretBytes)
	if err != nil {
		return WalletPublic{}, err
	}
	nowSec := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE wallets SET rpc_status_json = ?, updated_at = ? WHERE id = ?`, string(rpcBytes), nowSec, cur2.ID); err != nil {
		return WalletPublic{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE wallet_keys SET rpc_nonce = ?, rpc_ciphertext = ? WHERE wallet_id = ?`, rpcNonce, rpcCT, cur2.ID); err != nil {
		return WalletPublic{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur2.ID, "rpc_updated", firstStr(actor, "owner"), fmt.Sprintf("RPC v%d -> %s (%s)", nextStatus.Version, nextStatus.Host, nextStatus.Cluster), cur2.Policy.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	s.rpcRT.purgeWallet(cur2.ID)
	return s.getWalletLocked(ctx, cur2.ID)
}

func (s *Service) unsealRPCLocked(ctx context.Context, walletID string) (sealedRPCPayload, error) {
	var nonce, ct []byte
	err := s.db.QueryRowContext(ctx, `SELECT rpc_nonce, rpc_ciphertext FROM wallet_keys WHERE wallet_id = ?`, walletID).Scan(&nonce, &ct)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	if len(ct) == 0 {
		return s.unsealDefaultRPCLocked(ctx)
	}
	plain, err := s.openBytes("custody-rpc:"+walletID, nonce, ct)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	defer clear(plain)
	var out sealedRPCPayload
	if err := json.Unmarshal(plain, &out); err != nil {
		return sealedRPCPayload{}, err
	}
	return out, nil
}

// FetchBalance queries SOL, SPL, and Token-2022 balances using the wallet's signer-encrypted RPC.
// On Helius RPC endpoints it uses a 1-call DAS getAssetsByOwner fast path with seamless fallback
// to getBalance + dual-program (SPL + Token-2022) getTokenAccountsByOwner, guarded by a 20s TTL
// cache + singleflight coalescer so parallel UI/task callers never burst Helius DAS RPS limits.
type removalBalanceKey struct{}

// ForRemovalBalance requests fresh, complete evidence through the existing signer.
func ForRemovalBalance(ctx context.Context) context.Context {
	return context.WithValue(ctx, removalBalanceKey{}, true)
}
func isRemovalBalance(ctx context.Context) bool { return ctx.Value(removalBalanceKey{}) == true }

func (s *Service) FetchBalance(ctx context.Context, walletID string) (BalanceResult, error) {
	if !isRemovalBalance(ctx) && s.rpcRT != nil && !s.rpcCacheBlocked.Load() && walletID != "" && !strings.HasPrefix(walletID, "@") {
		now := s.now()
		s.rpcRT.mu.Lock()
		hit, ok := s.rpcRT.balanceCache[walletID]
		s.rpcRT.mu.Unlock()
		if ok && now.Before(hit.expiresAt) && !s.rpcCacheBlocked.Load() {
			return hit.val, nil
		}
	}

	s.mu.Lock()
	var (
		w        WalletPublic
		rpcCreds sealedRPCPayload
		rpcGen   uint64
		err      error
	)
	if s.closed || s.db == nil {
		err = errors.New("custody store closed")
	} else {
		w, err = s.getWalletLocked(ctx, walletID)
		if err == nil {
			rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
		}
		if err == nil && s.rpcRT != nil {
			rpcGen = s.rpcRT.gen()
		}
	}
	s.mu.Unlock()
	if err != nil {
		return BalanceResult{}, err
	}

	if !isRemovalBalance(ctx) && s.rpcRT != nil && !s.rpcCacheBlocked.Load() {
		now := s.now()
		s.rpcRT.mu.Lock()
		if hit, ok := s.rpcRT.balanceCache[w.ID]; ok && now.Before(hit.expiresAt) && !s.rpcCacheBlocked.Load() {
			s.rpcRT.mu.Unlock()
			return hit.val, nil
		}
		s.rpcRT.mu.Unlock()
		return s.rpcRT.balanceFlight.Do(fmt.Sprintf("%s:%d", w.ID, rpcGen), func() (BalanceResult, error) {
			return s.fetchBalanceUncached(ctx, w, rpcCreds, rpcGen)
		})
	}
	return s.fetchBalanceUncached(ctx, w, rpcCreds, rpcGen)
}

func (s *Service) fetchBalanceUncached(ctx context.Context, w WalletPublic, rpcCreds sealedRPCPayload, rpcGen uint64) (BalanceResult, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	if isRemovalBalance(ctx) {
		if !w.RPC.Configured || w.PublicKey == "" || rpcCreds.PrimaryURL == "" {
			return BalanceResult{}, errors.New("wallet RPC unavailable")
		}
		var out struct {
			Value *uint64 `json:"value"`
		}
		_, err := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, "getBalance", []any{w.PublicKey, map[string]string{"commitment": "finalized"}}, &out)
		if err != nil || out.Value == nil {
			return BalanceResult{}, errors.New("fresh SOL balance unavailable")
		}
		tokens, err := fetchSPLBalancesRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, w.PublicKey)
		if err != nil {
			return BalanceResult{}, errors.New("complete token balances unavailable")
		}
		return s.removalEvidence(ctx, w, BalanceResult{WalletID: w.ID, PublicKey: w.PublicKey, Cluster: w.RPC.Cluster, Lamports: *out.Value, Tokens: tokens, RemovalVerified: true})
	}
	var lamports uint64
	var latency int64
	var solPriceUSD, solValueUSD float64
	var dasUsed bool
	var tokens []TokenBalance
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		lamports = 2_500_000_000
		latency = 3
		solPriceUSD = 150.0
		solValueUSD = 375.0
		tokens = []TokenBalance{
			{
				Mint:         "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
				TokenProgram: "spl",
				AmountRaw:    250_000_000,
				Decimals:     6,
				AmountHuman:  "250",
				Symbol:       "USDC",
				Name:         "USD Coin",
				PriceUSD:     1.0,
				ValueUSD:     250.0,
			},
		}
	} else {
		activeURL := rpcCreds.PrimaryURL
		dasOK := false
		var primaryDASErr error
		if isHeliusRPCHost(activeURL) {
			if das, dErr := fetchDASAssetsRPC(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey); dErr == nil {
				lamports = das.Lamports
				latency = das.LatencyMs
				solPriceUSD = das.SOLPriceUSD
				solValueUSD = das.SOLValueUSD
				tokens = das.Tokens
				dasUsed = true
				dasOK = true
			} else {
				primaryDASErr = dErr
			}
		}
		if !dasOK {
			// Never amplify a 429 rate-limited primary Helius host with getBalance + 2x getTokenAccountsByOwner on the same host.
			if primaryDASErr != nil && isRateLimitError(primaryDASErr) {
				if strings.TrimSpace(rpcCreds.FallbackURL) == "" {
					return BalanceResult{}, primaryDASErr
				}
				activeURL = rpcCreds.FallbackURL
				if isHeliusRPCHost(activeURL) {
					if das, dErr := fetchDASAssetsRPC(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey); dErr == nil {
						lamports = das.Lamports
						latency = das.LatencyMs
						solPriceUSD = das.SOLPriceUSD
						solValueUSD = das.SOLValueUSD
						tokens = das.Tokens
						dasUsed = true
						dasOK = true
					}
				}
				if !dasOK {
					var out struct {
						Value uint64 `json:"value"`
					}
					fbLat, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, activeURL, "getBalance", []any{w.PublicKey}, &out)
					if fbErr != nil {
						return BalanceResult{}, primaryDASErr
					}
					lamports = out.Value
					latency = fbLat
					if splTokens, sErr := fetchSPLBalancesRPC(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey); sErr == nil {
						tokens = splTokens
					}
				}
			} else {
				var out struct {
					Value uint64 `json:"value"`
				}
				lat, rErr := rpcJSONCall(ctx, s.cfg.RPCTransport, activeURL, "getBalance", []any{w.PublicKey}, &out)
				if rErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
					if isHeliusRPCHost(rpcCreds.FallbackURL) {
						if das, dErr := fetchDASAssetsRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey); dErr == nil {
							lamports = das.Lamports
							latency = das.LatencyMs
							solPriceUSD = das.SOLPriceUSD
							solValueUSD = das.SOLValueUSD
							tokens = das.Tokens
							dasUsed = true
							dasOK = true
							rErr = nil
						}
					}
					if !dasOK {
						if fbLat, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, "getBalance", []any{w.PublicKey}, &out); fbErr == nil {
							activeURL = rpcCreds.FallbackURL
							lat, rErr = fbLat, nil
						}
					}
				}
				if rErr != nil {
					return BalanceResult{}, rErr
				}
				if !dasOK {
					lamports = out.Value
					latency = lat
					if splTokens, sErr := fetchSPLBalancesRPC(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey); sErr == nil {
						tokens = splTokens
					} else if !isRateLimitError(sErr) && activeURL == rpcCreds.PrimaryURL && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
						if splTokens, fbErr := fetchSPLBalancesRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey); fbErr == nil {
							tokens = splTokens
						}
					}
				}
			}
		}
	}
	totalUSD := solValueUSD
	for _, tok := range tokens {
		totalUSD += tok.ValueUSD
	}
	res := BalanceResult{
		WalletID:    w.ID,
		PublicKey:   w.PublicKey,
		Cluster:     w.RPC.Cluster,
		RPCHost:     w.RPC.Host,
		Lamports:    lamports,
		SOL:         FormatLamportsToSOL(lamports),
		SOLPriceUSD: solPriceUSD,
		SOLValueUSD: solValueUSD,
		TotalUSD:    totalUSD,
		DASUsed:     dasUsed,
		Tokens:      tokens,
		LatencyMs:   latency,
	}
	if s.rpcRT != nil {
		if dasUsed && solPriceUSD > 0 && !math.IsNaN(solPriceUSD) && !math.IsInf(solPriceUSD, 0) {
			s.rpcRT.recordSOLPrice(solPriceUSD, s.now())
		}
		s.rpcRT.mu.Lock()
		if s.rpcRT.cacheGen == rpcGen && !s.rpcCacheBlocked.Load() {
			if len(s.rpcRT.balanceCache) > 256 {
				clear(s.rpcRT.balanceCache)
			}
			s.rpcRT.balanceCache[w.ID] = cachedBalanceEntry{
				val:       res,
				expiresAt: s.now().Add(balanceCacheTTL),
			}
		}
		s.rpcRT.mu.Unlock()
	}
	return res, nil
}

// FetchClosableTokenAccounts returns all SPL & Token-2022 accounts owned by walletID including
// 0-balance Associated Token Accounts (showZeroBalance: true on DAS; retain amt == 0 on RPC fallback)
// so Rent Reclaim & Token Incinerator find real closable accounts on live RPC.
func (s *Service) FetchClosableTokenAccounts(ctx context.Context, walletID string) ([]TokenBalance, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		bal, bErr := s.FetchBalance(ctx, w.ID)
		if bErr != nil {
			return nil, bErr
		}
		return bal.Tokens, nil
	}
	activeURL := rpcCreds.PrimaryURL
	if isHeliusRPCHost(activeURL) {
		if das, dErr := fetchDASAssetsRPCWithOptions(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey, true); dErr == nil {
			return das.Tokens, nil
		}
	}
	if toks, sErr := fetchSPLBalancesRPCWithOptions(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey, true); sErr == nil {
		return toks, nil
	}
	if fb := strings.TrimSpace(rpcCreds.FallbackURL); fb != "" {
		if isHeliusRPCHost(fb) {
			if das, dErr := fetchDASAssetsRPCWithOptions(ctx, s.cfg.RPCTransport, fb, w.PublicKey, true); dErr == nil {
				return das.Tokens, nil
			}
		}
		if toks, fbErr := fetchSPLBalancesRPCWithOptions(ctx, s.cfg.RPCTransport, fb, w.PublicKey, true); fbErr == nil {
			return toks, nil
		}
	}
	return []TokenBalance{}, nil
}

// FetchWalletHistory queries recent on-chain transactions (including incoming receives and swaps)
// via the wallet's signer-encrypted RPC, using a 60s TTL cache + singleflight + incremental
// `until` signature cursor and immutable per-signature decoded tx cache.
func (s *Service) FetchWalletHistory(ctx context.Context, walletID string, limit int) ([]OnchainTxRecord, error) {
	if limit <= 0 {
		limit = 15
	}
	if limit > 20 {
		limit = 20
	}
	if s.rpcRT != nil && !s.rpcCacheBlocked.Load() && walletID != "" && !strings.HasPrefix(walletID, "@") {
		now := s.now()
		s.rpcRT.mu.Lock()
		prev, hasPrev := s.rpcRT.historyCache[walletID]
		s.rpcRT.mu.Unlock()
		if hasPrev && now.Before(prev.expiresAt) && prev.limit >= limit && !s.rpcCacheBlocked.Load() {
			out := prev.records
			if len(out) > limit {
				out = out[:limit]
			}
			cp := make([]OnchainTxRecord, len(out))
			copy(cp, out)
			return cp, nil
		}
	}

	s.mu.Lock()
	var (
		w        WalletPublic
		rpcCreds sealedRPCPayload
		rpcGen   uint64
		err      error
	)
	if s.closed || s.db == nil {
		err = errors.New("custody store closed")
	} else {
		w, err = s.getWalletLocked(ctx, walletID)
		if err == nil {
			rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
		}
		if err == nil && s.rpcRT != nil {
			rpcGen = s.rpcRT.gen()
		}
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return []OnchainTxRecord{
			{
				Signature:        "5FixtureReceiveTx11111111111111111111111111111111111111111111111111111111111111111111",
				Slot:             300_000_001,
				BlockTime:        time.Now().Add(-5 * time.Minute).Unix(),
				Status:           "confirmed",
				FeeLamports:      5000,
				Direction:        "in",
				SOLDeltaLamports: 500_000_000,
				Counterparty:     "11111111111111111111111111111111",
				Cluster:          w.RPC.Cluster,
			},
		}, nil
	}
	if s.rpcRT != nil && !s.rpcCacheBlocked.Load() {
		now := s.now()
		s.rpcRT.mu.Lock()
		prev, hasPrev := s.rpcRT.historyCache[w.ID]
		s.rpcRT.mu.Unlock()
		if hasPrev && now.Before(prev.expiresAt) && prev.limit >= limit && !s.rpcCacheBlocked.Load() {
			out := prev.records
			if len(out) > limit {
				out = out[:limit]
			}
			cp := make([]OnchainTxRecord, len(out))
			copy(cp, out)
			return cp, nil
		}
		return s.rpcRT.historyFlight.Do(fmt.Sprintf("%s:%d", w.ID, rpcGen), func() ([]OnchainTxRecord, error) {
			rCtx, _ := withRPCRuntime(ctx, s.rpcRT)
			untilSig := ""
			if hasPrev && prev.limit >= limit && prev.newestSig != "" {
				untilSig = prev.newestSig
			}
			fresh, rErr := fetchWalletHistoryIncrementalRPC(rCtx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, w.PublicKey, w.RPC.Cluster, limit, untilSig)
			if rErr != nil && !isRateLimitError(rErr) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				if fbTxs, fbErr := fetchWalletHistoryIncrementalRPC(rCtx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey, w.RPC.Cluster, limit, untilSig); fbErr == nil {
					fresh, rErr = fbTxs, nil
				}
			}
			if rErr != nil {
				if hasPrev && !s.rpcCacheBlocked.Load() && s.rpcRT.gen() == rpcGen {
					out := prev.records
					if len(out) > limit {
						out = out[:limit]
					}
					cp := make([]OnchainTxRecord, len(out))
					copy(cp, out)
					return cp, nil
				}
				return nil, rErr
			}
			merged := fresh
			if untilSig != "" && len(prev.records) > 0 {
				seen := make(map[string]bool, len(fresh)+len(prev.records))
				merged = make([]OnchainTxRecord, 0, min(limit, len(fresh)+len(prev.records)))
				for _, r := range fresh {
					if !seen[r.Signature] {
						seen[r.Signature] = true
						merged = append(merged, r)
					}
				}
				for _, r := range prev.records {
					if len(merged) >= limit {
						break
					}
					if !seen[r.Signature] {
						seen[r.Signature] = true
						merged = append(merged, r)
					}
				}
			}
			newest := ""
			if len(merged) > 0 {
				newest = merged[0].Signature
			}
			s.rpcRT.mu.Lock()
			if s.rpcRT.cacheGen == rpcGen && !s.rpcCacheBlocked.Load() {
				if len(s.rpcRT.historyCache) > 256 {
					clear(s.rpcRT.historyCache)
				}
				s.rpcRT.historyCache[w.ID] = cachedHistoryEntry{
					records:   merged,
					newestSig: newest,
					limit:     limit,
					expiresAt: s.now().Add(historyCacheTTL),
				}
			}
			s.rpcRT.mu.Unlock()
			cp := make([]OnchainTxRecord, len(merged))
			copy(cp, merged)
			return cp, nil
		})
	}
	rCtx, _ := withRPCRuntime(ctx, s.rpcRT)
	txs, err := fetchWalletHistoryRPC(rCtx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, w.PublicKey, w.RPC.Cluster, limit)
	if err != nil && !isRateLimitError(err) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
		if fbTxs, fbErr := fetchWalletHistoryRPC(rCtx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey, w.RPC.Cluster, limit); fbErr == nil {
			return fbTxs, nil
		}
	}
	return txs, err
}

// FetchWalletHistoryPage fetches a paginated slice of decoded on-chain transactions (up to 100 per page)
// using an optional `beforeSig` cursor while reusing the immutable per-signature rpcRuntime.txBySig cache.
func (s *Service) FetchWalletHistoryPage(ctx context.Context, walletID string, limit int, beforeSig string) ([]OnchainTxRecord, error) {
	return s.FetchWalletHistoryPageFiltered(ctx, walletID, limit, beforeSig, nil)
}

// FetchWalletHistoryPageFiltered fetches a paginated slice of decoded on-chain transactions while
// skipping `getTransaction` RPC calls for any signature already present in skipSigs.
func (s *Service) FetchWalletHistoryPageFiltered(ctx context.Context, walletID string, limit int, beforeSig string, skipSigs []string) ([]OnchainTxRecord, error) {
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		if strings.TrimSpace(beforeSig) != "" {
			return []OnchainTxRecord{}, nil
		}
		return []OnchainTxRecord{
			{
				Signature:        "5FixtureReceiveTx11111111111111111111111111111111111111111111111111111111111111111111",
				Slot:             300_000_001,
				BlockTime:        time.Now().Add(-5 * time.Minute).Unix(),
				Status:           "confirmed",
				FeeLamports:      5000,
				Direction:        "in",
				SOLDeltaLamports: 500_000_000,
				Counterparty:     "11111111111111111111111111111111",
				Cluster:          w.RPC.Cluster,
			},
		}, nil
	}
	var skipSet map[string]struct{}
	if len(skipSigs) > 0 {
		skipSet = make(map[string]struct{}, len(skipSigs))
		for _, sig := range skipSigs {
			if clean := strings.TrimSpace(sig); clean != "" {
				skipSet[clean] = struct{}{}
			}
		}
	}
	rCtx, _ := withRPCRuntime(ctx, s.rpcRT)
	txs, err := fetchWalletHistoryCursorWithSkipRPC(rCtx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, w.PublicKey, w.RPC.Cluster, limit, "", beforeSig, 100, skipSet)
	if err != nil && !isRateLimitError(err) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
		if fbTxs, fbErr := fetchWalletHistoryCursorWithSkipRPC(rCtx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey, w.RPC.Cluster, limit, "", beforeSig, 100, skipSet); fbErr == nil {
			return fbTxs, nil
		}
	}
	return txs, err
}
