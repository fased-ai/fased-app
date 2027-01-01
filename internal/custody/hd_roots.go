package custody

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/vault"
)

const hdRootRecoveryFormat = "fased-hd-root-recovery-v1"
const hdRootRecoveryV2 = "fased-hd-root-recovery-v2"
const maxHDPaths = 10000

// Immutable v2 wire order. One encrypted byte per derivation index, with
// missing (removed) children recovered as restricted vaults.
var hdRoleCodes = [...]string{RoleVault, RoleTrading, RoleAgent, RoleMining}

func (s *Service) hdRolesLocked(ctx context.Context, id string, count int) ([]byte, error) {
	if count < 1 || count > maxHDPaths {
		return nil, errors.New("invalid HD derivation count")
	}
	paths := make(map[string]int, count)
	for i := 0; i < count; i++ {
		paths[FormatSolanaDerivationPath(uint32(i))] = i
	}
	rows, err := s.db.QueryContext(ctx, "SELECT derivation_path,role FROM wallets WHERE hd_root_id=?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := make([]byte, count)
	for rows.Next() {
		var path, role string
		if err := rows.Scan(&path, &role); err != nil {
			return nil, err
		}
		i, ok := paths[path]
		code := slices.Index(hdRoleCodes[:], role)
		if !ok || code < 0 {
			return nil, errors.New("invalid HD child path or role")
		}
		roles[i] = byte(code)
		delete(paths, path)
	}
	return roles, rows.Err()
}

// HDRootRecoveryPackage is an Argon2id + AES-256-GCM encrypted backup of a 64-byte SLIP-0010 master seed.
type HDRootRecoveryPackage struct {
	Version    int    `json:"version"`
	Format     string `json:"format"`
	RootID     string `json:"rootId"`
	Name       string `json:"name"`
	NextIndex  int    `json:"nextIndex"`
	KDF        string `json:"kdf"`
	KDFTime    uint32 `json:"kdfTime"`
	KDFMemory  uint32 `json:"kdfMemory"`
	KDFThreads uint8  `json:"kdfThreads"`
	Salt       []byte `json:"salt"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

func hdRootRecoveryAAD(pkg HDRootRecoveryPackage) []byte {
	if pkg.Version == 2 {
		// Bind the entire header unambiguously. V1's exact AAD is retained below.
		pkg.Ciphertext = nil
		header, _ := json.Marshal(pkg)
		return header
	}
	return []byte(fmt.Sprintf("%s:v1:%s:%s:%d:%s:%d:%d:%d",
		pkg.Format, pkg.RootID, pkg.Name, pkg.NextIndex, pkg.KDF, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads))
}

// DeriveNextClusterWallet derives the next SLIP-0010 child wallet (m/44'/501'/<next_index>'/0')
// from an existing sealed hd_roots master seed inside fased-signer and increments next_index atomically.
func (s *Service) DeriveNextClusterWallet(ctx context.Context, hdRootID, name, role, primaryRPCURL string, policyTmpl ...ClusterPolicyTemplate) (WalletPublic, error) {
	cleanRootID := strings.TrimSpace(hdRootID)
	if cleanRootID == "" {
		return WalletPublic{}, errors.New("hdRootId is required")
	}
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if !ValidRole(cleanRole) || cleanRole == RoleWatch {
		return WalletPublic{}, errors.New("wallet role must be agent, trading, vault, or mining")
	}

	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}

	var (
		rootName  string
		rootNonce []byte
		rootCT    []byte
		nextIdx   int
	)
	err = s.db.QueryRowContext(ctx,
		`SELECT name, seed_nonce, seed_ciphertext, next_index FROM hd_roots WHERE id = ?`,
		cleanRootID,
	).Scan(&rootName, &rootNonce, &rootCT, &nextIdx)
	if errors.Is(err, sql.ErrNoRows) {
		return WalletPublic{}, fmt.Errorf("%w: HD root %q not found", ErrWalletNotFound, cleanRootID)
	}
	if err != nil {
		return WalletPublic{}, err
	}
	if nextIdx < 0 || nextIdx >= maxHDPaths {
		return WalletPublic{}, errors.New("HD root derivation index out of bounds")
	}

	rootSeed, err := s.openBytes("custody-hd-root:"+cleanRootID, rootNonce, rootCT)
	if err != nil {
		return WalletPublic{}, err
	}
	defer clear(rootSeed)

	child, err := DeriveSLIP10Ed25519(rootSeed, SolanaDerivationPath(uint32(nextIdx)))
	if err != nil {
		return WalletPublic{}, err
	}
	pub, priv := child.Ed25519KeyPair()
	seedCopy := append([]byte(nil), priv.Seed()...)
	clear(priv)
	child.Clear()
	defer clear(seedCopy)

	pubB58 := Base58Encode(pub)
	derivationPath := FormatSolanaDerivationPath(uint32(nextIdx))
	wName := strings.TrimSpace(name)
	if wName == "" {
		wName = fmt.Sprintf("%s #%d", firstStr(rootName, "Cluster"), nextIdx+1)
	}
	if len(wName) > 64 {
		wName = wName[:64]
	}

	pol, err := s.initialClusterPolicyLocked(ctx, cleanRole, rpcStatus, policyTmpl)
	if err != nil {
		return WalletPublic{}, err
	}
	con := DefaultConnections()
	polBytes, _ := json.Marshal(pol)
	conBytes, _ := json.Marshal(con)
	rpcBytes, _ := json.Marshal(rpcStatus)
	nowSec := s.now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()

	candidate, err := uniqueWalletID(ctx, tx, wName, cleanRole)
	if err != nil {
		return WalletPublic{}, err
	}
	handle := "@wallet:" + candidate

	keyNonce, keyCT, err := s.sealBytes("custody-key:"+candidate+":"+pubB58, seedCopy)
	if err != nil {
		return WalletPublic{}, err
	}
	rpcNonce, rpcCT := []byte{}, []byte{}
	if strings.TrimSpace(canonRPC) != "" {
		rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonRPC})
		rpcNonce, rpcCT, err = s.sealBytes("custody-rpc:"+candidate, rpcSecretBytes)
		clear(rpcSecretBytes)
		if err != nil {
			return WalletPublic{}, err
		}
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE hd_roots SET next_index = next_index + 1 WHERE id = ? AND next_index = ?`,
		cleanRootID, nextIdx,
	)
	if err != nil {
		return WalletPublic{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return WalletPublic{}, errors.New("concurrent HD root derivation conflict; retry")
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO wallets (id, handle, name, custody, role, public_key, hd_root_id, derivation_path, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
		candidate, handle, wName, CustodyNativeSigner, cleanRole, pubB58, cleanRootID, derivationPath,
		string(polBytes), string(conBytes), string(rpcBytes), nowSec, nowSec,
	); err != nil {
		return WalletPublic{}, err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO wallet_keys (wallet_id, key_nonce, key_ciphertext, rpc_nonce, rpc_ciphertext)
VALUES (?, ?, ?, ?, ?)`,
		candidate, keyNonce, keyCT, rpcNonce, rpcCT,
	); err != nil {
		return WalletPublic{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, candidate, "wallet_created", "owner-cluster-hd",
		fmt.Sprintf("Derived SLIP-0010 %s wallet %s (%s, root=%s) pinned to %s", cleanRole, derivationPath, pubB58, cleanRootID, rpcStatus.Cluster),
		pol.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, candidate)
}

// ExportEncryptedHDRootRecovery seals an HD cluster master seed into an Argon2id + AES-256-GCM
// recovery archive without exposing the raw seed outside fased-signer.
func (s *Service) ExportEncryptedHDRootRecovery(ctx context.Context, hdRootID, passphrase, actor string) ([]byte, string, error) {
	if len(strings.TrimSpace(passphrase)) < recoveryMinPass {
		return nil, "", fmt.Errorf("recovery passphrase must be at least %d characters", recoveryMinPass)
	}
	cleanRootID := strings.TrimSpace(hdRootID)
	if cleanRootID == "" {
		return nil, "", errors.New("hdRootId is required")
	}

	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return nil, "", errors.New("custody store closed")
	}
	var (
		rootName  string
		rootNonce []byte
		rootCT    []byte
		nextIdx   int
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT name, seed_nonce, seed_ciphertext, next_index FROM hd_roots WHERE id = ?`,
		cleanRootID,
	).Scan(&rootName, &rootNonce, &rootCT, &nextIdx)
	if errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return nil, "", fmt.Errorf("%w: HD root %q not found", ErrWalletNotFound, cleanRootID)
	}
	if err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	roles, err := s.hdRolesLocked(ctx, cleanRootID, nextIdx)
	if err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	rootSeed, oErr := s.openBytes("custody-hd-root:"+cleanRootID, rootNonce, rootCT)
	kdfT, kdfM, kdfP := s.kdfTime, s.kdfMemory, s.kdfThreads
	s.mu.Unlock()
	if oErr != nil {
		return nil, "", oErr
	}
	defer clear(rootSeed)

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
	key := vault.DeriveKey(passphrase, salt, kdfT, kdfM, kdfP)
	s.releaseKDFSlot()
	defer clear(key)

	pkg := HDRootRecoveryPackage{
		Version:    2,
		Format:     hdRootRecoveryV2,
		RootID:     cleanRootID,
		Name:       rootName,
		NextIndex:  nextIdx,
		KDF:        "argon2id",
		KDFTime:    kdfT,
		KDFMemory:  kdfM,
		KDFThreads: kdfP,
		Salt:       salt,
		Nonce:      nonce,
	}
	payload := append(rootSeed, roles...)
	defer clear(payload)
	ct, err := vault.SealAESGCM(key, nonce, payload, hdRootRecoveryAAD(pkg))
	if err != nil {
		return nil, "", err
	}
	pkg.Ciphertext = ct
	archive, err := json.MarshalIndent(pkg, "", "  ")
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
	if err := s.appendAuditLocked(ctx, cleanRootID, "hd_root_recovery_exported", firstStr(actor, "owner"),
		fmt.Sprintf("Exported Argon2id encrypted HD root backup (nextIndex=%d) fp=%s", nextIdx, fp[:16]), ""); err != nil {
		return nil, "", err
	}
	return archive, fp, nil
}

// ImportEncryptedHDRootRecovery decrypts an Argon2id HDRootRecoveryPackage inside fased-signer,
// restoring every authenticated path. Old clients may still send count and role overrides.
func (s *Service) ImportEncryptedHDRootRecovery(ctx context.Context, archiveRaw []byte, passphrase, namePrefix string, _ int, _, primaryRPCURL string) (string, []WalletPublic, error) {
	return s.importHDRoot(ctx, archiveRaw, passphrase, namePrefix, primaryRPCURL, true, nil)
}

type hdOperationKey struct{}

// WithHDOperation carries the journaled root ID only on the approved import.
// The signer still decrypts the archive and inserts the root exactly once.
func WithHDOperation(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, hdOperationKey{}, id)
}

func hdOperation(ctx context.Context) string {
	id, _ := ctx.Value(hdOperationKey{}).(string)
	return id
}

type HDRecoveryAddress struct {
	Address string `json:"address"`
	Role    string `json:"role"`
}

// Authenticate the archive and its derivation range identically for preview
// and import. Callers must clear the returned seed.
func (s *Service) openHDRecovery(ctx context.Context, archiveRaw []byte, passphrase string) (string, []byte, []byte, error) {
	if len(archiveRaw) == 0 || len(archiveRaw) > 64*1024 {
		return "", nil, nil, errors.New("invalid HD root recovery archive size")
	}
	var pkg HDRootRecoveryPackage
	if err := json.Unmarshal(archiveRaw, &pkg); err != nil || !(pkg.Version == 1 && pkg.Format == hdRootRecoveryFormat || pkg.Version == 2 && pkg.Format == hdRootRecoveryV2) {
		return "", nil, nil, errors.New("unsupported encrypted HD root recovery package")
	}
	if pkg.KDF != "argon2id" || len(pkg.Salt) != 16 || len(pkg.Nonce) != 12 {
		return "", nil, nil, errors.New("invalid HD root recovery KDF parameters")
	}
	if pkg.KDFTime < 1 || pkg.KDFTime > 8 || pkg.KDFThreads < 1 || pkg.KDFThreads > 8 {
		return "", nil, nil, errors.New("HD root recovery KDF time/threads out of safe bounds")
	}
	minMem := uint32(16384)
	if s.cfg.FastKDF {
		minMem = 64
	}
	if pkg.KDFMemory < minMem || pkg.KDFMemory > 262144 {
		return "", nil, nil, errors.New("HD root recovery KDF memory out of safe bounds")
	}

	if err := s.acquireKDFSlot(ctx); err != nil {
		return "", nil, nil, err
	}
	key := vault.DeriveKey(passphrase, pkg.Salt, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads)
	s.releaseKDFSlot()
	defer clear(key)

	payload, err := vault.OpenAESGCM(key, pkg.Nonce, pkg.Ciphertext, hdRootRecoveryAAD(pkg))
	defer clear(payload)
	if err != nil || len(payload) < 64 {
		return "", nil, nil, ErrWrongPassword
	}
	rootSeed := payload[:64]
	count := pkg.NextIndex
	if count < 1 || count > maxHDPaths {
		return "", nil, nil, errors.New("invalid HD derivation count")
	}
	// V1 bound the count but had no roles. Zero selects a frozen vault.
	roles := make([]byte, count)
	if pkg.Version == 2 {
		roles = payload[64:]
	}
	if len(roles) != count || (pkg.Version == 1 && len(payload) != 64) {
		return "", nil, nil, errors.New("invalid HD recovery payload")
	}
	for _, code := range roles {
		if int(code) >= len(hdRoleCodes) {
			return "", nil, nil, errors.New("unknown HD wallet role")
		}
	}

	return pkg.Name, slices.Clone(rootSeed), slices.Clone(roles), nil
}

func (s *Service) PreviewEncryptedHDRootRecovery(ctx context.Context, raw []byte, passphrase string) ([]HDRecoveryAddress, error) {
	unlocked := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.closed && !s.checkIdleLockLocked(ctx)
	}
	if !unlocked() {
		return nil, ErrVaultLocked
	}
	_, seed, roles, err := s.openHDRecovery(ctx, raw, passphrase)
	if err != nil {
		return nil, err
	}
	defer clear(seed)
	rows := make([]HDRecoveryAddress, len(roles))
	for i, code := range roles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		child, err := DeriveSLIP10Ed25519(seed, SolanaDerivationPath(uint32(i)))
		if err != nil {
			return nil, err
		}
		pub, priv := child.Ed25519KeyPair()
		child.Clear()
		clear(priv)
		rows[i] = HDRecoveryAddress{Address: Base58Encode(pub), Role: hdRoleCodes[code]}
	}
	if !unlocked() {
		return nil, ErrVaultLocked
	}
	return rows, nil
}

func (s *Service) importHDRoot(ctx context.Context, archiveRaw []byte, passphrase, namePrefix, primaryRPCURL string, paged bool, receipt *recoveryReceipt) (string, []WalletPublic, error) {
	name, rootSeed, roles, err := s.openHDRecovery(ctx, archiveRaw, passphrase)
	if err != nil {
		return "", nil, err
	}
	defer clear(rootSeed)
	count := len(roles)
	cleanPrefix := strings.TrimSpace(namePrefix)
	if cleanPrefix == "" {
		cleanPrefix = firstStr(name, "Restored Cluster")
	}
	if len(cleanPrefix) > 54 {
		cleanPrefix = cleanPrefix[:54]
	}

	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return "", nil, err
	}

	rootID := hdOperation(ctx)
	if rootID == "" {
		rootID, err = randomHexID("hdroot", 8)
		if err != nil {
			return "", nil, err
		}
	} else if b, e := hex.DecodeString(strings.TrimPrefix(rootID, "hdroot-")); e != nil || len(b) != 16 || rootID != "hdroot-"+hex.EncodeToString(b) {
		return "", nil, ErrPolicyConflict
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return "", nil, errors.New("custody store closed")
	}
	rootNonce, rootCT, err := s.sealBytes("custody-hd-root:"+rootID, rootSeed)
	if err != nil {
		return "", nil, err
	}
	// Old socket clients expect a single reply and cannot safely recover
	// oversized inventories. Paged callers only receive a commit receipt here.
	budget := walletReplyLimit
	if !paged {
		current, err := s.listWalletsLocked(ctx)
		if err != nil {
			return "", nil, err
		}
		inventory, err := json.Marshal(current)
		if err != nil {
			return "", nil, err
		}
		budget -= max(len(inventory), len(rootID)+32) + 1
	}
	var costs [len(hdRoleCodes)]int
	for _, code := range roles {
		if costs[code] == 0 {
			role := hdRoleCodes[code]
			if err := s.checkCreateRPCLocked(ctx, role, rpcStatus); err != nil {
				return "", nil, err
			}
			if paged {
				costs[code] = 1
				continue
			}
			// Longest possible slug with its collision suffix and base58 key.
			sample := recoveredChild(rootID, cleanPrefix, role, count-1, strings.Repeat("x", 41), strings.Repeat("x", 44), rpcStatus, s.dayUTC(), s.now().UTC().Unix(), bindMiningNetwork(recoveredPolicy(role), rpcStatus.Cluster))
			data, err := json.Marshal(sample)
			if err != nil {
				return "", nil, err
			}
			costs[code] = len(data) + 1
		}
		budget -= costs[code]
		if !paged && budget < 0 {
			return "", nil, errors.New("cluster exceeds signer response limit, no wallets restored")
		}
	}
	con := DefaultConnections()
	conBytes, _ := json.Marshal(con)
	rpcBytes, _ := json.Marshal(rpcStatus)
	nowSec := s.now().UTC().Unix()

	// Verify the existing chain before extending it. The store lock covers
	// verification through commit. No intermediate state is published.
	auditCount, err := s.verifyAuditChainLocked(ctx)
	if err != nil {
		return "", nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := requireSignerRow(tx.ExecContext(ctx, `
INSERT INTO hd_roots (id, name, seed_nonce, seed_ciphertext, next_index, created_at)
VALUES (?, ?, ?, ?, ?, ?)`,
		rootID, cleanPrefix, rootNonce, rootCT, count, nowSec,
	)); err != nil {
		return "", nil, err
	}

	var auditHead string
	if err = tx.QueryRowContext(ctx, "SELECT audit_head_hash FROM signer_meta WHERE id=1").Scan(&auditHead); err != nil {
		return "", nil, err
	}
	ids, err := recoveryIDs(ctx, tx, cleanPrefix, roles)
	if err != nil {
		return "", nil, err
	}
	walletRows := recoveryInsert{query: `INSERT INTO wallets (id, handle, name, custody, role, public_key, hd_root_id, derivation_path, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`}
	keyRows := recoveryInsert{query: `INSERT INTO wallet_keys (wallet_id, key_nonce, key_ciphertext, rpc_nonce, rpc_ciphertext) VALUES (?, ?, ?, ?, ?)`}
	auditRows := recoveryInsert{query: insertAuditSQL}
	var policies [len(hdRoleCodes)]WalletPolicy
	var policyJSON [len(hdRoleCodes)]string
	var wallets []WalletPublic
	if receipt != nil {
		*receipt = recoveryReceipt{RootID: rootID, Role: hdRoleCodes[roles[0]], IDs: ids, Total: count}
	} else {
		wallets = make([]WalletPublic, 0, count)
	}
	day := s.dayUTC()
	for i, code := range roles {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		cleanRole := hdRoleCodes[code]
		candidate := ids[i]
		child, err := DeriveSLIP10Ed25519(rootSeed, SolanaDerivationPath(uint32(i)))
		if err != nil {
			return "", nil, err
		}
		pub, priv := child.Ed25519KeyPair()
		child.Clear()
		if policyJSON[code] == "" {
			policies[code] = bindMiningNetwork(recoveredPolicy(cleanRole), rpcStatus.Cluster)
			enc, err := json.Marshal(policies[code])
			if err != nil {
				return "", nil, err
			}
			policyJSON[code] = string(enc)
		}
		w := recoveredChild(rootID, cleanPrefix, cleanRole, i, candidate, Base58Encode(pub), rpcStatus, day, nowSec, policies[code])
		seed := priv.Seed()
		clear(priv)
		keyNonce, keyCT, sErr := s.sealBytes("custody-key:"+candidate+":"+w.PublicKey, seed)
		clear(seed)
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
		walletRows.args = append(walletRows.args, candidate, w.Handle, w.Name, CustodyNativeSigner, cleanRole, w.PublicKey, rootID, w.DerivationPath, policyJSON[code], string(conBytes), string(rpcBytes), nowSec, nowSec)
		keyRows.args = append(keyRows.args, candidate, keyNonce, keyCT, rpcNonce, rpcCT)
		entry, raw, err := s.makeAuditEntry(auditHead, candidate, "wallet_created", "owner-cluster-restore",
			fmt.Sprintf("Restored SLIP-0010 %s wallet %s (%s, root=%s) from encrypted HD root backup", cleanRole, w.DerivationPath, w.PublicKey, rootID),
			w.Policy.PolicyHash)
		if err != nil {
			return "", nil, err
		}
		auditRows.args = append(auditRows.args, entry.ID, entry.WalletID, raw, entry.Timestamp)
		auditHead = entry.EntryHash
		if receipt == nil {
			wallets = append(wallets, w)
		}
		if n := i%recoveryBatchSize + 1; n == recoveryBatchSize || i+1 == count {
			for _, batch := range []*recoveryInsert{&walletRows, &keyRows, &auditRows} {
				if err := batch.flush(ctx, tx, n); err != nil {
					return "", nil, err
				}
			}
		}
	}
	if err := s.writeAuditAnchor(ctx, tx, auditCount+count, auditHead); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return rootID, wallets, nil
}

func recoveredChild(rootID, prefix, role string, index int, id, pub string, rpc WalletRPCStatus, day string, now int64, pol WalletPolicy) WalletPublic {
	w := WalletPublic{
		ID: id, Handle: "@wallet:" + id, Name: fmt.Sprintf("%s #%d", prefix, index+1), Custody: CustodyNativeSigner, Role: role, PublicKey: pub,
		HDRootID: rootID, DerivationPath: FormatSolanaDerivationPath(uint32(index)),
		Policy: pol, PolicyAcknowledged: true,
		Connections: DefaultConnections(), RPC: rpc, DayUTC: day, CreatedAt: now, UpdatedAt: now,
	}
	w.Capabilities = ComputeWalletCapabilities(w)
	return w
}
