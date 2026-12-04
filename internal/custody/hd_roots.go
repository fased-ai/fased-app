package custody

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/vault"
)

const hdRootRecoveryFormat = "fased-hd-root-recovery-v1"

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
	if nextIdx < 0 || nextIdx >= 10000 {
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

	pol := DefaultBaselinePolicy(cleanRole)
	if len(policyTmpl) > 0 {
		pol, err = ApplyClusterPolicyTemplate(cleanRole, policyTmpl[0])
		if err != nil {
			return WalletPublic{}, err
		}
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

	base := normalizeWalletSlug(wName, cleanRole)
	candidate := base
	found := false
	for suffix := 0; suffix < 100; suffix++ {
		if suffix > 0 {
			candidate = fmt.Sprintf("%s-%d", base, suffix+1)
		}
		var exists int
		if qErr := tx.QueryRowContext(ctx, `SELECT 1 FROM wallets WHERE id = ?`, candidate).Scan(&exists); errors.Is(qErr, sql.ErrNoRows) {
			found = true
			break
		}
	}
	if !found {
		candidate, err = randomHexID(base, 4)
		if err != nil {
			return WalletPublic{}, err
		}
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
		Version:    1,
		Format:     hdRootRecoveryFormat,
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
	ct, err := vault.SealAESGCM(key, nonce, rootSeed, hdRootRecoveryAAD(pkg))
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
// stores the master seed in hd_roots, and deterministically re-derives count child wallets (0..count-1).
func (s *Service) ImportEncryptedHDRootRecovery(ctx context.Context, archiveRaw []byte, passphrase, namePrefix string, count int, role, primaryRPCURL string) (string, []WalletPublic, error) {
	if len(archiveRaw) == 0 || len(archiveRaw) > 64*1024 {
		return "", nil, errors.New("invalid HD root recovery archive size")
	}
	var pkg HDRootRecoveryPackage
	if err := json.Unmarshal(archiveRaw, &pkg); err != nil || pkg.Version != 1 || pkg.Format != hdRootRecoveryFormat {
		return "", nil, errors.New("unsupported encrypted HD root recovery package")
	}
	if pkg.KDF != "argon2id" || len(pkg.Salt) != 16 || len(pkg.Nonce) != 12 {
		return "", nil, errors.New("invalid HD root recovery KDF parameters")
	}
	if pkg.KDFTime < 1 || pkg.KDFTime > 8 || pkg.KDFThreads < 1 || pkg.KDFThreads > 8 {
		return "", nil, errors.New("HD root recovery KDF time/threads out of safe bounds")
	}
	minMem := uint32(16384)
	if s.cfg.FastKDF {
		minMem = 64
	}
	if pkg.KDFMemory < minMem || pkg.KDFMemory > 262144 {
		return "", nil, errors.New("HD root recovery KDF memory out of safe bounds")
	}

	if err := s.acquireKDFSlot(ctx); err != nil {
		return "", nil, err
	}
	key := vault.DeriveKey(passphrase, pkg.Salt, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads)
	s.releaseKDFSlot()
	defer clear(key)

	rootSeed, err := vault.OpenAESGCM(key, pkg.Nonce, pkg.Ciphertext, hdRootRecoveryAAD(pkg))
	if err != nil || len(rootSeed) != 64 {
		clear(rootSeed)
		return "", nil, ErrWrongPassword
	}
	defer clear(rootSeed)

	if count <= 0 {
		count = pkg.NextIndex
	}
	if count < 1 || count > 25 {
		return "", nil, errors.New("restored HD cluster count must be between 1 and 25")
	}
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if cleanRole == "" {
		cleanRole = RoleTrading
	}
	if !ValidRole(cleanRole) || cleanRole == RoleWatch {
		return "", nil, errors.New("wallet role must be agent, trading, vault, or mining")
	}
	cleanPrefix := strings.TrimSpace(namePrefix)
	if cleanPrefix == "" {
		cleanPrefix = firstStr(pkg.Name, "Restored Cluster")
	}
	if len(cleanPrefix) > 54 {
		cleanPrefix = cleanPrefix[:54]
	}

	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return "", nil, err
	}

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
		child, dErr := DeriveSLIP10Ed25519(rootSeed, SolanaDerivationPath(uint32(i)))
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
	rootNonce, rootCT, err := s.sealBytes("custody-hd-root:"+rootID, rootSeed)
	if err != nil {
		return "", nil, err
	}
	pol := DefaultBaselinePolicy(cleanRole)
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
	reservedIDs := make(map[string]bool, count)
	for _, sp := range specs {
		base := normalizeWalletSlug(sp.name, cleanRole)
		candidate := base
		found := false
		for suffix := 0; suffix < 100; suffix++ {
			if suffix > 0 {
				candidate = fmt.Sprintf("%s-%d", base, suffix+1)
			}
			if reservedIDs[candidate] {
				continue
			}
			var exists int
			if qErr := tx.QueryRowContext(ctx, `SELECT 1 FROM wallets WHERE id = ?`, candidate).Scan(&exists); errors.Is(qErr, sql.ErrNoRows) {
				found = true
				break
			}
		}
		if !found {
			candidate, err = randomHexID(base, 4)
			if err != nil {
				return "", nil, err
			}
		}
		reservedIDs[candidate] = true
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
		if err := s.appendAuditExecLocked(ctx, tx, candidate, "wallet_created", "owner-cluster-restore",
			fmt.Sprintf("Restored SLIP-0010 %s wallet %s (%s, root=%s) from encrypted HD root backup", cleanRole, sp.derivationPath, sp.pubB58, rootID),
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
