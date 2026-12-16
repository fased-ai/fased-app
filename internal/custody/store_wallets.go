package custody

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fased-ai/fased-app/internal/vault"
)

func (s *Service) getWalletLocked(ctx context.Context, idOrHandle string) (WalletPublic, error) {
	if s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	clean := strings.TrimSpace(idOrHandle)
	cleanID := strings.TrimPrefix(clean, "@wallet:")
	var (
		w      WalletPublic
		polRaw string
		ackInt int
		conRaw string
		rpcRaw string
	)
	err := s.db.QueryRowContext(ctx, `
SELECT id, handle, name, custody, role, public_key, hd_root_id, derivation_path, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at
FROM wallets WHERE id = ? OR handle = ?`, cleanID, clean).Scan(
		&w.ID, &w.Handle, &w.Name, &w.Custody, &w.Role, &w.PublicKey,
		&w.HDRootID, &w.DerivationPath,
		&polRaw, &ackInt, &conRaw, &rpcRaw, &w.CreatedAt, &w.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return WalletPublic{}, ErrWalletNotFound
	}
	if err != nil {
		return WalletPublic{}, err
	}
	w.PolicyAcknowledged = ackInt != 0
	_ = json.Unmarshal([]byte(polRaw), &w.Policy)
	w.Policy.Operations = normalizeMiningOps(w.Policy.Operations)
	_ = json.Unmarshal([]byte(conRaw), &w.Connections)
	_ = json.Unmarshal([]byte(rpcRaw), &w.RPC)
	if w.RPC.UsingDefaultRPC || !w.RPC.Configured {
		if defRPC, dErr := s.getDefaultRPCStatusLocked(ctx); dErr == nil && defRPC.Configured {
			defRPC.UsingDefaultRPC = true
			w.RPC = defRPC
		}
	}

	day := s.dayUTC()
	cluster := firstStr(w.RPC.Cluster, "mainnet-beta")
	w.DayUTC = day
	_ = s.db.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_usage WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, w.ID, cluster, day).
		Scan(&w.DailySpentLamports, &w.DailyReservedLamports)
	if tRows, tErr := s.db.QueryContext(ctx, `SELECT asset_key, spent_raw, reserved_raw FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, w.ID, cluster, day); tErr == nil {
		for tRows.Next() {
			var aKey string
			var sp, res uint64
			if tRows.Scan(&aKey, &sp, &res) == nil && strings.HasPrefix(aKey, "spl:") {
				if w.DailyTokenUsage == nil {
					w.DailyTokenUsage = make(map[string]TokenDailyUsage)
				}
				w.DailyTokenUsage[strings.TrimPrefix(aKey, "spl:")] = TokenDailyUsage{
					SpentRaw:    sp,
					ReservedRaw: res,
				}
			}
		}
		_ = tRows.Close()
	}
	w.Capabilities = ComputeWalletCapabilities(w)
	return w, nil
}

// ListWallets returns all public wallet metadata with daily signer usage in constant queries (no N+1).
func (s *Service) ListWallets(ctx context.Context) ([]WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}

	defRPC, defRPCErr := s.getDefaultRPCStatusLocked(ctx)
	hasDefRPC := defRPCErr == nil && defRPC.Configured

	rows, err := s.db.QueryContext(ctx, `
SELECT id, handle, name, custody, role, public_key, hd_root_id, derivation_path, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at
FROM wallets ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	type rawWallet struct {
		w      WalletPublic
		polRaw string
		ackInt int
		conRaw string
		rpcRaw string
	}
	var scanned []rawWallet
	for rows.Next() {
		var rw rawWallet
		if sErr := rows.Scan(
			&rw.w.ID, &rw.w.Handle, &rw.w.Name, &rw.w.Custody, &rw.w.Role, &rw.w.PublicKey,
			&rw.w.HDRootID, &rw.w.DerivationPath,
			&rw.polRaw, &rw.ackInt, &rw.conRaw, &rw.rpcRaw, &rw.w.CreatedAt, &rw.w.UpdatedAt,
		); sErr != nil {
			_ = rows.Close()
			return nil, sErr
		}
		scanned = append(scanned, rw)
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, rErr
	}
	_ = rows.Close()

	if len(scanned) == 0 {
		return []WalletPublic{}, nil
	}

	day := s.dayUTC()
	type usageKey struct {
		walletID string
		cluster  string
	}
	dailyUsageMap := make(map[usageKey][2]uint64, len(scanned))
	if uRows, uErr := s.db.QueryContext(ctx, `SELECT wallet_id, cluster, spent_raw, reserved_raw FROM daily_usage WHERE day_utc = ?`, day); uErr == nil {
		for uRows.Next() {
			var wid, cl string
			var sp, res uint64
			if uRows.Scan(&wid, &cl, &sp, &res) == nil {
				dailyUsageMap[usageKey{walletID: wid, cluster: cl}] = [2]uint64{sp, res}
			}
		}
		_ = uRows.Close()
	}

	tokenUsageMap := make(map[usageKey]map[string]TokenDailyUsage)
	if tRows, tErr := s.db.QueryContext(ctx, `SELECT wallet_id, cluster, asset_key, spent_raw, reserved_raw FROM daily_asset_usage WHERE day_utc = ? AND asset_key LIKE 'spl:%'`, day); tErr == nil {
		for tRows.Next() {
			var wid, cl, aKey string
			var sp, res uint64
			if tRows.Scan(&wid, &cl, &aKey, &sp, &res) == nil {
				k := usageKey{walletID: wid, cluster: cl}
				m := tokenUsageMap[k]
				if m == nil {
					m = make(map[string]TokenDailyUsage)
					tokenUsageMap[k] = m
				}
				m[strings.TrimPrefix(aKey, "spl:")] = TokenDailyUsage{
					SpentRaw:    sp,
					ReservedRaw: res,
				}
			}
		}
		_ = tRows.Close()
	}

	out := make([]WalletPublic, 0, len(scanned))
	for _, rw := range scanned {
		w := rw.w
		w.PolicyAcknowledged = rw.ackInt != 0
		_ = json.Unmarshal([]byte(rw.polRaw), &w.Policy)
		w.Policy.Operations = normalizeMiningOps(w.Policy.Operations)
		_ = json.Unmarshal([]byte(rw.conRaw), &w.Connections)
		_ = json.Unmarshal([]byte(rw.rpcRaw), &w.RPC)
		if (w.RPC.UsingDefaultRPC || !w.RPC.Configured) && hasDefRPC {
			d := defRPC
			d.UsingDefaultRPC = true
			w.RPC = d
		}
		cluster := firstStr(w.RPC.Cluster, "mainnet-beta")
		w.DayUTC = day
		k := usageKey{walletID: w.ID, cluster: cluster}
		if u, ok := dailyUsageMap[k]; ok {
			w.DailySpentLamports = u[0]
			w.DailyReservedLamports = u[1]
		}
		if tu := tokenUsageMap[k]; len(tu) > 0 {
			w.DailyTokenUsage = tu
		}
		w.Capabilities = ComputeWalletCapabilities(w)
		out = append(out, w)
	}
	return out, nil
}

// GetWallet returns public wallet metadata for id or @wallet:<id>.
func (s *Service) GetWallet(ctx context.Context, idOrHandle string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	return s.getWalletLocked(ctx, idOrHandle)
}

// GetReview returns an immutable prepared transaction review for walletID/reviewID.
func (s *Service) GetReview(ctx context.Context, walletID, reviewID string) (WalletReview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getReviewLocked(ctx, walletID, reviewID)
}

func (s *Service) getReviewLocked(ctx context.Context, walletID, reviewID string) (WalletReview, error) {
	if s.closed || s.db == nil {
		return WalletReview{}, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletReview{}, err
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, strings.TrimSpace(reviewID), w.ID).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return WalletReview{}, ErrReviewNotFound
	} else if err != nil {
		return WalletReview{}, err
	}
	var rev WalletReview
	if err := json.Unmarshal([]byte(raw), &rev); err != nil {
		return WalletReview{}, err
	}
	return rev, nil
}

func (s *Service) allowLoopbackRPC() bool {
	return s.cfg.FixtureMode || s.cfg.AllowLoopbackRPC || s.cfg.RPCTransport != nil
}

func (s *Service) checkRPCURLsAllowed(primaryURL, fallbackURL string) error {
	if _, _, err := ValidateSolanaRPCURLWithOptions(primaryURL, s.allowLoopbackRPC()); err != nil {
		return err
	}
	if strings.TrimSpace(fallbackURL) != "" {
		if _, _, err := ValidateSolanaRPCURLWithOptions(fallbackURL, s.allowLoopbackRPC()); err != nil {
			return err
		}
	}
	return nil
}

func normalizeWalletSlug(name, role string) string {
	base := strings.ToLower(strings.TrimSpace(name))
	if base == "" {
		base = role
	}
	var b strings.Builder
	prevDash := false
	for i := 0; i < len(base) && b.Len() < 24; i++ {
		c := base[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = role
	}
	return slug
}

// The app retains receipts and task references after a key is removed.
// Audit rows outlive deletion and reserve the old ID even across restarts.
// With a transaction, earlier inserts in the same group are already visible.
func uniqueWalletID(ctx context.Context, q sqlExecQuerier, name, role string) (string, error) {
	base := normalizeWalletSlug(name, role)
	for i := 0; i <= 100; i++ {
		candidate := base
		if i == 100 {
			var err error
			candidate, err = randomHexID(base, 8)
			if err != nil {
				return "", err
			}
		} else if i > 0 {
			candidate = fmt.Sprintf("%s-%d", base, i+1)
		}
		var used bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM wallets WHERE id=?) OR EXISTS(SELECT 1 FROM audit_log WHERE wallet_id=?)`, candidate, candidate).Scan(&used); err != nil {
			return "", err
		}
		if !used {
			return candidate, nil
		}
	}
	return "", errors.New("unable to allocate a fresh wallet identity")
}

// CreateNativeWallet creates a brand-new Ed25519 key inside the signer, pins the RPC genesis,
// applies a fail-closed read-only policy baseline, and returns ONLY public metadata.
func (s *Service) CreateNativeWallet(ctx context.Context, name, role, primaryRPCURL string) (WalletPublic, error) {
	return s.CreateNativeWalletWithOptions(ctx, NativeWalletCreateOptions{
		Name:          name,
		Role:          role,
		PrimaryRPCURL: primaryRPCURL,
		ReadyDefaults: false,
	})
}

// CreateNativeWalletWithOptions creates a brand-new Ed25519 key inside the signer, pins the RPC genesis,
// and when ReadyDefaults is true initializes clean role-scoped ready defaults in one atomic insert.
func (s *Service) CreateNativeWalletWithOptions(ctx context.Context, opts NativeWalletCreateOptions) (WalletPublic, error) {
	cleanRole := strings.ToLower(strings.TrimSpace(opts.Role))
	if !ValidRole(cleanRole) {
		return WalletPublic{}, errors.New("wallet role must be agent, trading, vault, or mining")
	}
	if cleanRole == RoleWatch {
		return WalletPublic{}, errors.New("watch role cannot create native signing key")
	}
	cleanName := strings.TrimSpace(opts.Name)
	if cleanName == "" {
		cleanName = strings.ToUpper(cleanRole[:1]) + cleanRole[1:]
	}
	if len(cleanName) > 64 {
		cleanName = cleanName[:64]
	}

	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, opts.PrimaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return WalletPublic{}, err
	}
	seed := append([]byte(nil), priv.Seed()...)
	clear(priv)
	defer clear(seed)

	pubB58 := Base58Encode(pub)
	pol := DefaultBaselinePolicy(cleanRole)
	con := DefaultConnections()
	if opts.ReadyDefaults {
		pol = ReadyPolicyForRole(cleanRole, rpcStatus.Cluster, opts.MaxPerTxLamports, opts.MaxDailyLamports)
		con = ReadyConnectionsForRole(cleanRole)
	}
	return s.insertWalletRecordWithState(ctx, cleanName, CustodyNativeSigner, cleanRole, pubB58, seed, rpcStatus, canonRPC, "", "owner-create", pol, con)
}

// UpgradeLegacyUnconfiguredWallets binds only untouched Mining baselines.
// A daemon restart must never grant operations or acknowledge policy for an owner.
func (s *Service) UpgradeLegacyUnconfiguredWallets(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	def, err := s.getDefaultRPCStatusLocked(ctx)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id, policy_json, connections_json, rpc_status_json FROM wallets WHERE role=? AND custody=?`, RoleMining, CustodyNativeSigner)
	if err != nil {
		return err
	}
	defer rows.Close()
	type update struct {
		id     string
		policy WalletPolicy
	}
	var eligible []update
	baseline := DefaultBaselinePolicy(RoleMining)
	for rows.Next() {
		var id, polRaw, conRaw, rpcRaw string
		if err := rows.Scan(&id, &polRaw, &conRaw, &rpcRaw); err != nil {
			return err
		}
		var pol WalletPolicy
		var con WalletConnections
		var rpc WalletRPCStatus
		if json.Unmarshal([]byte(polRaw), &pol) != nil || pol.Version != 1 || pol.Role != RoleMining ||
			pol.PolicyHash != baseline.PolicyHash || ComputePolicyHash(pol) != baseline.PolicyHash ||
			json.Unmarshal([]byte(conRaw), &con) != nil || ComputeConnectionsHash(con) != ComputeConnectionsHash(DefaultConnections()) ||
			json.Unmarshal([]byte(rpcRaw), &rpc) != nil {
			continue
		}
		if rpc.UsingDefaultRPC || !rpc.Configured {
			rpc = def
		}
		if !rpc.Configured || !supportedMiningRPC(rpc) {
			continue
		}
		pol.Version++
		eligible = append(eligible, update{id, bindMiningNetwork(pol, rpc.Cluster)})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, u := range eligible {
		raw, err := json.Marshal(u.policy)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE wallets SET policy_json=?,updated_at=? WHERE id=?`, string(raw), s.now().UTC().Unix(), u.id); err != nil {
			return err
		}
		if err := s.appendAuditExecLocked(ctx, tx, u.id, "wallet_mining_network_bound", "system", "Bound inactive mining policy to verified RPC", u.policy.PolicyHash); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ApplyClusterPolicyTemplate applies an optional initial ClusterPolicyTemplate onto
// DefaultBaselinePolicy(role) and returns the normalized policy with updated PolicyHash.
func ApplyClusterPolicyTemplate(role string, tmpl ClusterPolicyTemplate) (WalletPolicy, error) {
	pol := DefaultBaselinePolicy(role)
	if tmpl.MaxPerTxLamports > 0 {
		pol.SOLCap.MaxPerTxRaw = tmpl.MaxPerTxLamports
	}
	if tmpl.MaxDailyLamports > 0 {
		pol.SOLCap.MaxDailyRaw = tmpl.MaxDailyLamports
	}
	if m := strings.ToLower(strings.TrimSpace(tmpl.ApprovalMode)); m != "" {
		switch m {
		case ApprovalManualReview, ApprovalSemiAuto, ApprovalBoundedAuto:
			pol.ApprovalMode = m
		default:
			return WalletPolicy{}, fmt.Errorf("invalid approval mode %q", tmpl.ApprovalMode)
		}
	}
	if pol.SOLCap.MaxDailyRaw > 0 && pol.SOLCap.MaxPerTxRaw > pol.SOLCap.MaxDailyRaw {
		pol.SOLCap.MaxPerTxRaw = pol.SOLCap.MaxDailyRaw
	}
	pol = NormalizePolicy(pol)
	pol.PolicyHash = ComputePolicyHash(pol)
	return pol, nil
}

func (s *Service) initialClusterPolicyLocked(ctx context.Context, role string, rpc WalletRPCStatus, templates []ClusterPolicyTemplate) (WalletPolicy, error) {
	if err := s.checkCreateRPCLocked(ctx, role, rpc); err != nil {
		return WalletPolicy{}, err
	}
	var tmpl ClusterPolicyTemplate
	if len(templates) > 0 {
		tmpl = templates[0]
	}
	p, err := ApplyClusterPolicyTemplate(role, tmpl)
	if err != nil {
		return WalletPolicy{}, err
	}
	return bindMiningNetwork(p, rpc.Cluster), nil
}

// CreateNativeWalletCluster generates a single 64-byte CSPRNG master seed sealed inside
// signer-vault's hd_roots table and derives count Ed25519 wallets along SLIP-0010 hardened
// Solana paths m/44'/501'/0'/0' .. m/44'/501'/(count-1)'/0' atomically in one transaction.
func (s *Service) CreateNativeWalletCluster(ctx context.Context, namePrefix string, count int, role, primaryRPCURL string, policyTmpl ...ClusterPolicyTemplate) (string, []WalletPublic, error) {
	if count < 1 || count > 25 {
		return "", nil, errors.New("HD wallet cluster count must be between 1 and 25")
	}
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if !ValidRole(cleanRole) || cleanRole == RoleWatch {
		return "", nil, errors.New("wallet role must be agent, trading, vault, or mining")
	}
	cleanPrefix := strings.TrimSpace(namePrefix)
	if cleanPrefix == "" {
		cleanPrefix = strings.ToUpper(cleanRole[:1]) + cleanRole[1:] + " Cluster"
	}
	if len(cleanPrefix) > 54 {
		cleanPrefix = cleanPrefix[:54]
	}

	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return "", nil, err
	}

	var rootSeed [64]byte
	if _, err := rand.Read(rootSeed[:]); err != nil {
		return "", nil, err
	}
	defer clear(rootSeed[:])

	rootID, err := randomHexID("hdroot", 8)
	if err != nil {
		return "", nil, err
	}

	type derivedSpec struct {
		name           string
		pubB58         string
		seed           []byte
		derivationPath string
	}
	specs := make([]derivedSpec, 0, count)
	defer func() {
		for i := range specs {
			clear(specs[i].seed)
		}
	}()
	for i := 0; i < count; i++ {
		child, dErr := DeriveSLIP10Ed25519(rootSeed[:], SolanaDerivationPath(uint32(i)))
		if dErr != nil {
			return "", nil, dErr
		}
		pub, priv := child.Ed25519KeyPair()
		seedCopy := append([]byte(nil), priv.Seed()...)
		clear(priv)
		child.Clear()
		wName := fmt.Sprintf("%s #%d", cleanPrefix, i+1)
		if len(wName) > 64 {
			wName = wName[:64]
		}
		specs = append(specs, derivedSpec{
			name:           wName,
			pubB58:         Base58Encode(pub),
			seed:           seedCopy,
			derivationPath: FormatSolanaDerivationPath(uint32(i)),
		})
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return "", nil, errors.New("custody store closed")
	}

	rootNonce, rootCT, err := s.sealBytes("custody-hd-root:"+rootID, rootSeed[:])
	if err != nil {
		return "", nil, err
	}
	pol, err := s.initialClusterPolicyLocked(ctx, cleanRole, rpcStatus, policyTmpl)
	if err != nil {
		return "", nil, err
	}
	con := DefaultConnections()
	polBytes, _ := json.Marshal(pol)
	conBytes, _ := json.Marshal(con)
	rpcBytes, _ := json.Marshal(rpcStatus)
	nowSec := s.now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO hd_roots (id, name, seed_nonce, seed_ciphertext, next_index, created_at)
VALUES (?, ?, ?, ?, ?, ?)`,
		rootID, cleanPrefix, rootNonce, rootCT, count, nowSec,
	); err != nil {
		return "", nil, err
	}

	createdIDs := make([]string, 0, count)
	for _, sp := range specs {
		candidate, err := uniqueWalletID(ctx, tx, sp.name, cleanRole)
		if err != nil {
			return "", nil, err
		}
		handle := "@wallet:" + candidate

		keyNonce, keyCT, sErr := s.sealBytes("custody-key:"+candidate+":"+sp.pubB58, sp.seed)
		if sErr != nil {
			return "", nil, sErr
		}
		rpcNonce, rpcCT := []byte{}, []byte{}
		if strings.TrimSpace(canonRPC) != "" {
			rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonRPC})
			rpcNonce, rpcCT, sErr = s.sealBytes("custody-rpc:"+candidate, rpcSecretBytes)
			clear(rpcSecretBytes)
			if sErr != nil {
				return "", nil, sErr
			}
		}

		if _, err := tx.ExecContext(ctx, `
INSERT INTO wallets (id, handle, name, custody, role, public_key, hd_root_id, derivation_path, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
			candidate, handle, sp.name, CustodyNativeSigner, cleanRole, sp.pubB58, rootID, sp.derivationPath,
			string(polBytes), string(conBytes), string(rpcBytes), nowSec, nowSec,
		); err != nil {
			return "", nil, err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO wallet_keys (wallet_id, key_nonce, key_ciphertext, rpc_nonce, rpc_ciphertext)
VALUES (?, ?, ?, ?, ?)`,
			candidate, keyNonce, keyCT, rpcNonce, rpcCT,
		); err != nil {
			return "", nil, err
		}
		if err := s.appendAuditExecLocked(ctx, tx, candidate, "wallet_created", "owner-cluster-hd",
			fmt.Sprintf("Derived SLIP-0010 %s wallet %s (%s, root=%s) pinned to %s", cleanRole, sp.derivationPath, sp.pubB58, rootID, rpcStatus.Cluster),
			pol.PolicyHash); err != nil {
			return "", nil, err
		}
		createdIDs = append(createdIDs, candidate)
	}

	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	wallets := make([]WalletPublic, 0, len(createdIDs))
	for _, id := range createdIDs {
		w, gErr := s.getWalletLocked(ctx, id)
		if gErr != nil {
			return rootID, wallets, gErr
		}
		wallets = append(wallets, w)
	}
	return rootID, wallets, nil
}

// AttachExternalWallet attaches a Hardware Wallet Standard account or Watch-Only address (public key only).
func (s *Service) AttachExternalWallet(ctx context.Context, custodyType, name, role, publicKey, primaryRPCURL string) (WalletPublic, error) {
	cleanCustody := strings.ToLower(strings.TrimSpace(custodyType))
	if cleanCustody != CustodyHardware && cleanCustody != CustodyWatch {
		return WalletPublic{}, errors.New("external attach custody must be hardware_standard or watch_only")
	}
	cleanPub, _, err := ValidateSolanaPublicAddress(publicKey)
	if err != nil {
		return WalletPublic{}, err
	}
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if cleanCustody == CustodyWatch {
		cleanRole = RoleWatch
	} else if cleanRole == "" {
		cleanRole = RoleVault
	}
	if !ValidRole(cleanRole) {
		return WalletPublic{}, errors.New("unsupported external wallet role")
	}
	if cleanCustody == CustodyHardware && cleanRole != RoleVault {
		return WalletPublic{}, errors.New("external hardware wallets are restricted to vault custody; create an internal signer wallet for mining, trading, or agent automation")
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		if cleanCustody == CustodyHardware {
			cleanName = "Hardware Vault"
		} else {
			cleanName = "Watch Wallet"
		}
	}
	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}
	return s.insertWalletRecord(ctx, cleanName, cleanCustody, cleanRole, cleanPub, nil, rpcStatus, canonRPC, "", "owner-attach")
}

func (s *Service) insertWalletRecord(ctx context.Context, name, custodyType, role, pubB58 string, seed []byte, rpcStatus WalletRPCStatus, canonPrimary, canonFallback, actor string) (WalletPublic, error) {
	return s.insertWalletRecordWithState(ctx, name, custodyType, role, pubB58, seed, rpcStatus, canonPrimary, canonFallback, actor, DefaultBaselinePolicy(role), DefaultConnections())
}

func (s *Service) insertWalletRecordWithState(ctx context.Context, name, custodyType, role, pubB58 string, seed []byte, rpcStatus WalletRPCStatus, canonPrimary, canonFallback, actor string, pol WalletPolicy, con WalletConnections) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	if err := s.checkCreateRPCLocked(ctx, role, rpcStatus); err != nil {
		return WalletPublic{}, err
	}
	if custodyType == CustodyNativeSigner {
		pol = bindMiningNetwork(pol, rpcStatus.Cluster)
	}
	id, err := uniqueWalletID(ctx, s.db, name, role)
	if err != nil {
		return WalletPublic{}, err
	}
	handle := "@wallet:" + id
	polBytes, _ := json.Marshal(pol)
	conBytes, _ := json.Marshal(con)
	rpcBytes, _ := json.Marshal(rpcStatus)
	nowSec := s.now().UTC().Unix()

	var keyNonce, keyCT []byte
	if len(seed) > 0 {
		keyNonce, keyCT, err = s.sealBytes("custody-key:"+id+":"+pubB58, seed)
		if err != nil {
			return WalletPublic{}, err
		}
	}
	rpcNonce, rpcCT := []byte{}, []byte{}
	if strings.TrimSpace(canonPrimary) != "" {
		rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonPrimary, FallbackURL: canonFallback})
		rpcNonce, rpcCT, err = s.sealBytes("custody-rpc:"+id, rpcSecretBytes)
		clear(rpcSecretBytes)
		if err != nil {
			return WalletPublic{}, err
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO wallets (id, handle, name, custody, role, public_key, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
		id, handle, name, custodyType, role, pubB58, string(polBytes), string(conBytes), string(rpcBytes), nowSec, nowSec,
	); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return WalletPublic{}, errors.New("wallet with this public key already exists")
		}
		return WalletPublic{}, err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO wallet_keys (wallet_id, key_nonce, key_ciphertext, rpc_nonce, rpc_ciphertext)
VALUES (?, ?, ?, ?, ?)`,
		id, keyNonce, keyCT, rpcNonce, rpcCT,
	); err != nil {
		return WalletPublic{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, id, "wallet_created", actor, fmt.Sprintf("Created %s %s wallet (%s) pinned to %s", role, custodyType, pubB58, rpcStatus.Cluster), pol.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, id)
}
func recoveryV2AAD(pkg RecoveryPackage) []byte {
	return []byte(fmt.Sprintf("%s:v2:%s:%s:%s:%s:%d:%d:%d",
		pkg.Format, pkg.WalletID, pkg.Role, pkg.PublicKey, pkg.KDF, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads))
}

// ExportEncryptedRecovery seals the native signer key into an Argon2id+AES-GCM recovery archive + SHA-256 checksum.
func (s *Service) ExportEncryptedRecovery(ctx context.Context, walletID, passphrase, actor string) (archive []byte, fingerprint string, err error) {
	if len(strings.TrimSpace(passphrase)) < recoveryMinPass {
		return nil, "", fmt.Errorf("recovery passphrase must be at least %d characters", recoveryMinPass)
	}
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return nil, "", errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	if w.Custody != CustodyNativeSigner {
		s.mu.Unlock()
		return nil, "", fmt.Errorf("%w: only native signer wallets have an exportable key", ErrRoleDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	seed, err := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
	kdfT, kdfM, kdfP := s.kdfTime, s.kdfMemory, s.kdfThreads
	s.mu.Unlock()
	if err != nil {
		return nil, "", err
	}
	defer clear(seed)

	salt, err := vault.RandomBytes(16)
	if err != nil {
		return nil, "", err
	}
	nonce, err := vault.RandomBytes(12)
	if err != nil {
		return nil, "", err
	}
	if err := s.acquireKDFSlot(ctx); err != nil {
		return nil, "", err
	}
	// Run Argon2id outside s.mu so concurrent signer RPCs never stall.
	key := vault.DeriveKey(passphrase, salt, kdfT, kdfM, kdfP)
	s.releaseKDFSlot()
	defer clear(key)
	pkg := RecoveryPackage{
		Version:    2,
		Format:     recoveryFormat,
		WalletID:   w.ID,
		Role:       w.Role,
		PublicKey:  w.PublicKey,
		KDF:        "argon2id",
		KDFTime:    kdfT,
		KDFMemory:  kdfM,
		KDFThreads: kdfP,
		Salt:       salt,
		Nonce:      nonce,
	}
	ct, err := vault.SealAESGCM(key, nonce, seed, recoveryV2AAD(pkg))
	if err != nil {
		return nil, "", err
	}
	pkg.Ciphertext = ct
	archive, err = json.MarshalIndent(pkg, "", "  ")
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(archive)
	fp := hex.EncodeToString(sum[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, "", errors.New("custody store closed")
	}
	if err := s.appendAuditLocked(ctx, w.ID, "encrypted_recovery_exported", firstStr(actor, "owner"), "Exported Argon2id v2 encrypted backup fp="+fp[:16], w.Policy.PolicyHash); err != nil {
		return nil, "", err
	}
	return archive, fp, nil
}

// ImportEncryptedRecovery decrypts an Argon2id RecoveryPackage inside signer and imports the wallet.
func (s *Service) ImportEncryptedRecovery(ctx context.Context, archiveRaw []byte, passphrase, name, role, primaryRPCURL string) (WalletPublic, error) {
	if len(archiveRaw) == 0 || len(archiveRaw) > 64*1024 {
		return WalletPublic{}, errors.New("invalid recovery archive size")
	}
	var pkg RecoveryPackage
	if err := json.Unmarshal(archiveRaw, &pkg); err != nil || (pkg.Version != 1 && pkg.Version != 2) || pkg.Format != recoveryFormat {
		return WalletPublic{}, errors.New("unsupported encrypted recovery package")
	}
	if pkg.KDF != "argon2id" || len(pkg.Salt) != 16 || len(pkg.Nonce) != 12 {
		return WalletPublic{}, errors.New("invalid recovery KDF parameters")
	}
	if pkg.KDFTime < 1 || pkg.KDFTime > 8 || pkg.KDFThreads < 1 || pkg.KDFThreads > 8 {
		return WalletPublic{}, errors.New("recovery KDF time/threads out of safe bounds")
	}
	minMem := uint32(16384)
	if s.cfg.FastKDF {
		minMem = 64
	}
	if pkg.KDFMemory < minMem || pkg.KDFMemory > 262144 {
		return WalletPublic{}, errors.New("recovery KDF memory out of safe bounds")
	}
	if err := s.acquireKDFSlot(ctx); err != nil {
		return WalletPublic{}, err
	}
	key := vault.DeriveKey(passphrase, pkg.Salt, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads)
	s.releaseKDFSlot()
	defer clear(key)
	var aad []byte
	if pkg.Version == 2 {
		aad = recoveryV2AAD(pkg)
	} else {
		aad = []byte(recoveryFormat + ":" + pkg.PublicKey)
	}
	seed, err := vault.OpenAESGCM(key, pkg.Nonce, pkg.Ciphertext, aad)
	if err != nil || len(seed) != ed25519.SeedSize {
		return WalletPublic{}, ErrWrongPassword
	}
	defer clear(seed)
	priv := ed25519.NewKeyFromSeed(seed)
	derivedPub := Base58Encode(priv[32:])
	clear(priv)
	if derivedPub != pkg.PublicKey {
		return WalletPublic{}, errors.New("recovered keypair does not match package public key")
	}
	targetRole := strings.ToLower(strings.TrimSpace(role))
	if targetRole == "" {
		targetRole = pkg.Role
	}
	// Legacy v1 backups did not bind pkg.Role inside AES-GCM AAD; refuse non-vault target roles
	// on v1 imports to prevent plaintext role-downgrade attacks against Vault backups.
	if pkg.Version == 1 && targetRole != RoleVault {
		return WalletPublic{}, fmt.Errorf("%w: legacy v1 recovery archive lacks authenticated role metadata and may only be restored into role %q", ErrRoleDenied, RoleVault)
	}
	if pkg.Role == RoleVault && targetRole != RoleVault {
		return WalletPublic{}, fmt.Errorf("%w: vault recovery backup cannot be restored into role %q", ErrRoleDenied, targetRole)
	}
	if !ValidRole(targetRole) || targetRole == RoleWatch {
		return WalletPublic{}, errors.New("invalid restored wallet role")
	}
	targetName := strings.TrimSpace(name)
	if targetName == "" {
		targetName = "Restored " + targetRole
	}
	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}
	return s.insertWalletRecord(ctx, targetName, CustodyNativeSigner, targetRole, derivedPub, seed, rpcStatus, canonRPC, "", "owner-restore")
}

// ImportSolanaKeypairFile is strictly for native Local owner/CLI use: reads a 0o600 regular
// non-symlink single-link Solana CLI keypair JSON file directly into signer custody.
func (s *Service) ImportSolanaKeypairFile(ctx context.Context, absPath, name, role, primaryRPCURL string) (WalletPublic, error) {
	clean := strings.TrimSpace(absPath)
	if !filepath.IsAbs(clean) || filepath.Clean(clean) != clean {
		return WalletPublic{}, errors.New("--file must be a clean absolute path")
	}
	raw, err := readPrivateRegularFile(clean, 16*1024)
	if err != nil {
		return WalletPublic{}, err
	}
	priv, pubB58, err := ParseSolanaKeypair64(raw)
	clear(raw)
	if err != nil {
		return WalletPublic{}, err
	}
	seed := append([]byte(nil), priv.Seed()...)
	clear(priv)
	defer clear(seed)

	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if !ValidRole(cleanRole) || cleanRole == RoleWatch {
		return WalletPublic{}, errors.New("role must be agent, trading, vault, or mining")
	}
	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}
	return s.insertWalletRecord(ctx, firstStr(name, "Imported "+cleanRole), CustodyNativeSigner, cleanRole, pubB58, seed, rpcStatus, canonRPC, "", "owner-cli-import")
}

// ExportRawKeypairFile is strictly for native Local owner/CLI use (never exposed over HTTP):
// writes an atomic O_CREATE|O_EXCL 0o600 64-byte Solana CLI keypair JSON file after explicit
// custody-reduction acknowledgement and logs an immutable audit event.
func (s *Service) ExportRawKeypairFile(ctx context.Context, walletID, absOutPath string, acknowledgeCustodyReduction bool) error {
	if !acknowledgeCustodyReduction {
		return errors.New("--acknowledge-custody-reduction is required for raw keypair export")
	}
	clean := strings.TrimSpace(absOutPath)
	if !filepath.IsAbs(clean) || filepath.Clean(clean) != clean {
		return errors.New("--output must be a clean absolute path")
	}
	if _, err := os.Lstat(clean); err == nil {
		return errors.New("output file already exists; choose a new path")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return err
	}
	if w.Custody != CustodyNativeSigner {
		return fmt.Errorf("%w: only native signer wallets have raw key material", ErrRoleDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		return err
	}
	seed, err := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
	if err != nil {
		return err
	}
	priv := ed25519.NewKeyFromSeed(seed)
	clear(seed)
	defer clear(priv)

	nums := make([]int, len(priv))
	for i, by := range priv {
		nums[i] = int(by)
	}
	defer clear(nums)
	rawJSON, _ := json.Marshal(nums)
	rawJSON = append(rawJSON, '\n')
	defer clear(rawJSON)

	f, err := os.OpenFile(clean, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, wErr := f.Write(rawJSON); wErr != nil {
		_ = f.Close()
		_ = os.Remove(clean)
		return wErr
	}
	if sErr := f.Sync(); sErr != nil {
		_ = f.Close()
		_ = os.Remove(clean)
		return sErr
	}
	_ = f.Close()
	s.appendAuditLocked(ctx, w.ID, "raw_keypair_exported", "owner-cli", "Exported 0600 raw Solana CLI keypair with custody-reduction ack", w.Policy.PolicyHash)
	return nil
}

// DeleteWallet removes a wallet entry when no unresolved broadcast/unknown tx remains.
func (s *Service) DeleteWallet(ctx context.Context, walletID string) (bool, error) {
	prior, err := s.GetWallet(ctx, walletID)
	if errors.Is(err, ErrWalletNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var verified BalanceResult
	if prior.Custody == CustodyNativeSigner {
		if removalDigest(ctx) == "" {
			return false, fmt.Errorf("%w: review wallet removal and confirm backup first", ErrPolicyDenied)
		}
		verified, err = s.FetchBalance(ForRemovalBalance(ctx), prior.ID)
		if err != nil {
			return false, err
		}
		if !verified.RecoveryExported || verified.RemovalDigest != removalDigest(ctx) {
			return false, ErrPolicyConflict
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if errors.Is(err, ErrWalletNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if w.PublicKey != prior.PublicKey || w.Custody != prior.Custody || (w.Custody == CustodyNativeSigner && removalFingerprint(w, verified) != removalDigest(ctx)) {
		return false, ErrPolicyConflict
	}
	if s.hasUnresolvedBroadcastLocked(ctx, w.ID) {
		return false, ErrAmbiguousState
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM wallets WHERE id = ?`, w.ID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if err := s.appendAuditExecLocked(ctx, tx, w.ID, "wallet_deleted", "owner", "Removed wallet "+w.PublicKey, w.Policy.PolicyHash); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if n > 0 && s.rpcRT != nil {
		s.rpcRT.purgeWallet(w.ID)
	}
	return n > 0, nil
}
