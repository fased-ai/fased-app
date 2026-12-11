package custody

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/vault"
)

const (
	ownerProofHeader       = "X-Fased-Signer-Proof"
	ownerProofTTL          = 90 * time.Second
	ownerMinPassChars      = 8
	ownerMinLocalPassChars = 6
	ownerMaxPassBytes      = 1024
	maxOwnerProofs         = 64
	ownerMaxFailsPerMn     = 5
)

type ownerProofCtxKey struct{}
type ownerBootstrapTokenCtxKey struct{}

// WithOwnerBootstrapToken attaches a one-time root-minted bootstrap token to ctx for initial remote owner enrollment.
func WithOwnerBootstrapToken(ctx context.Context, token string) context.Context {
	clean := strings.TrimSpace(token)
	if clean == "" {
		return ctx
	}
	return context.WithValue(ctx, ownerBootstrapTokenCtxKey{}, clean)
}

// OwnerBootstrapTokenFromContext extracts the one-time owner enrollment bootstrap token from ctx, if present.
func OwnerBootstrapTokenFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ownerBootstrapTokenCtxKey{}).(string)
	return strings.TrimSpace(v)
}

// WithOwnerProof attaches a single-use, action-scoped signer owner proof to ctx.
func WithOwnerProof(ctx context.Context, proof string) context.Context {
	clean := strings.TrimSpace(proof)
	if clean == "" {
		return ctx
	}
	return context.WithValue(ctx, ownerProofCtxKey{}, clean)
}

// OwnerProofFromContext extracts the signer owner proof from ctx, if present.
func OwnerProofFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ownerProofCtxKey{}).(string)
	return strings.TrimSpace(v)
}

type ownerProofEntry struct {
	action        string
	walletID      string
	bindingDigest string
	expiresAt     time.Time
}

func hashOwnerProof(proof string) string {
	sum := sha256.Sum256([]byte("fased-signer-proof:v1\x00" + proof))
	return hex.EncodeToString(sum[:])
}

func normalizeOwnerScope(action, walletID string) (string, string) {
	act := strings.ToLower(strings.TrimSpace(action))
	wid := strings.TrimPrefix(strings.TrimSpace(walletID), "@wallet:")
	if wid == "" {
		wid = "*"
	}
	return act, wid
}

// HasOwnerAuth reports whether an independent owner password verifier is enrolled inside the signer vault.
func (s *Service) HasOwnerAuth(ctx context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	return s.hasOwnerAuthLocked(ctx)
}

func (s *Service) hasOwnerAuthLocked(ctx context.Context) (bool, error) {
	var salt, hash []byte
	err := s.db.QueryRowContext(ctx, `SELECT owner_pw_salt, owner_pw_hash FROM signer_meta WHERE id = 1`).Scan(&salt, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(salt) == 16 && len(hash) == 32, nil
}

func (s *Service) minOwnerPassChars() int {
	if s != nil && s.cfg.MinOwnerPassChars >= ownerMinLocalPassChars && s.cfg.MinOwnerPassChars < ownerMinPassChars {
		return s.cfg.MinOwnerPassChars
	}
	return ownerMinPassChars
}

// ConfigureOwnerAuth enrolls an independent Argon2id owner password verifier inside signer-vault/.
// Once enrolled, it cannot be overwritten without direct vault reset so a compromised app cannot replace it.
func (s *Service) ConfigureOwnerAuth(ctx context.Context, password string) error {
	if len(password) > ownerMaxPassBytes {
		return errors.New("owner password exceeds maximum length")
	}
	minChars := s.minOwnerPassChars()
	if len(strings.TrimSpace(password)) < minChars {
		return fmt.Errorf("owner password must be at least %d characters", minChars)
	}
	if err := s.acquireKDFSlot(ctx); err != nil {
		return err
	}
	defer s.releaseKDFSlot()

	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return errors.New("custody store closed")
	}
	enrolled, err := s.hasOwnerAuthLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if enrolled {
		return fmt.Errorf("%w: signer owner authorization already configured", ErrOwnerAuthRequired)
	}

	salt, err := vault.RandomBytes(16)
	if err != nil {
		return err
	}
	// Run Argon2id outside s.mu so concurrent signer RPCs never stall.
	derived := vault.DeriveKey(password, salt, s.kdfTime, s.kdfMemory, s.kdfThreads)
	defer clear(derived)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return errors.New("custody store closed")
	}
	return s.persistOwnerAuthLocked(ctx, salt, derived, s.kdfTime, s.kdfMemory, s.kdfThreads, false)
}

func (s *Service) persistOwnerAuthLocked(ctx context.Context, salt, derived []byte, tParam, mParam uint32, pParam uint8, allowAlreadySet bool) error {
	enrolled, err := s.hasOwnerAuthLocked(ctx)
	if err != nil {
		return err
	}
	if enrolled {
		if allowAlreadySet {
			return nil
		}
		return fmt.Errorf("%w: signer owner authorization already configured", ErrOwnerAuthRequired)
	}
	_, err = s.db.ExecContext(ctx, `
UPDATE signer_meta
SET owner_pw_salt = ?, owner_pw_hash = ?, owner_pw_time = ?, owner_pw_memory = ?, owner_pw_threads = ?
WHERE id = 1`,
		salt, derived, tParam, mParam, pParam,
	)
	if err != nil {
		return err
	}
	_ = s.appendAuditExecLocked(ctx, s.db, "*", "signer_owner_auth_enrolled", "owner", "Enrolled independent Argon2id owner credential inside signer", "")
	return nil
}

// RotateOwnerPassword verifies currentPassword inside fased-signer and atomically replaces the
// enrolled Argon2id owner password verifier with newPassword, invalidating outstanding owner proofs.
func (s *Service) RotateOwnerPassword(ctx context.Context, currentPassword, newPassword string) error {
	if len(newPassword) > ownerMaxPassBytes {
		return errors.New("owner password exceeds maximum length")
	}
	minChars := s.minOwnerPassChars()
	if len(strings.TrimSpace(newPassword)) < minChars {
		return fmt.Errorf("owner password must be at least %d characters", minChars)
	}
	if _, err := s.verifyOwnerPassword(ctx, currentPassword); err != nil {
		return err
	}
	if err := s.acquireKDFSlot(ctx); err != nil {
		return err
	}
	salt, err := vault.RandomBytes(16)
	if err != nil {
		s.releaseKDFSlot()
		return err
	}
	// Derive outside s.mu so concurrent signer RPCs never stall.
	derived := vault.DeriveKey(newPassword, salt, s.kdfTime, s.kdfMemory, s.kdfThreads)
	s.releaseKDFSlot()
	defer clear(derived)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return errors.New("custody store closed")
	}
	enrolled, err := s.hasOwnerAuthLocked(ctx)
	if err != nil {
		return err
	}
	if !enrolled {
		return fmt.Errorf("%w: signer owner authorization not configured", ErrOwnerAuthRequired)
	}
	_, err = s.db.ExecContext(ctx, `
UPDATE signer_meta
SET owner_pw_salt = ?, owner_pw_hash = ?, owner_pw_time = ?, owner_pw_memory = ?, owner_pw_threads = ?
WHERE id = 1`,
		salt, derived, s.kdfTime, s.kdfMemory, s.kdfThreads,
	)
	if err != nil {
		return err
	}
	s.proofMu.Lock()
	clear(s.ownerProofs)
	s.proofMu.Unlock()
	_ = s.appendAuditExecLocked(ctx, s.db, "*", "signer_owner_auth_rotated", "owner", "Rotated Argon2id owner credential inside signer", "")
	return nil
}

// RecoverOwnerPasswordOffline replaces the enrolled signer Argon2id owner password verifier while
// fased-signer is stopped (enforced by acquiring the vault lock). Returns (false, nil) when no
// signer vault or enrolled owner password exists under signerDataDir.
func RecoverOwnerPasswordOffline(ctx context.Context, signerDataDir, newPassword string) (bool, error) {
	if len(newPassword) > ownerMaxPassBytes || len(strings.TrimSpace(newPassword)) < ownerMinLocalPassChars {
		return false, fmt.Errorf("owner password must be between %d and %d bytes", ownerMinLocalPassChars, ownerMaxPassBytes)
	}
	cleanDir := strings.TrimSpace(signerDataDir)
	if cleanDir == "" {
		return false, nil
	}
	vaultDir := filepath.Join(cleanDir, vaultDirName)
	dbPath := filepath.Join(vaultDir, custodyDBName)
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	lockFile, err := acquireVaultLock(vaultDir)
	if err != nil {
		return false, fmt.Errorf("stop fased-signer before recovering signer password: %w", err)
	}
	defer releaseVaultLock(lockFile)

	dsn := sqliteURI(dbPath) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	var existingSalt, existingHash []byte
	err = db.QueryRowContext(ctx, `SELECT owner_pw_salt, owner_pw_hash FROM signer_meta WHERE id = 1`).Scan(&existingSalt, &existingHash)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(existingSalt) != 16 || len(existingHash) != 32 {
		return false, nil
	}

	salt, err := vault.RandomBytes(16)
	if err != nil {
		return false, err
	}
	kdfT, kdfM, kdfP := vault.ProdKDFTime, vault.ProdKDFMemory, vault.ProdKDFThreads
	if os.Getenv("FASED_FAST_TEST_KDF") == "1" {
		kdfT, kdfM, kdfP = 1, 64, 1
	}
	derived := vault.DeriveKey(newPassword, salt, kdfT, kdfM, kdfP)
	defer clear(derived)

	if _, err := db.ExecContext(ctx, `
UPDATE signer_meta
SET owner_pw_salt = ?, owner_pw_hash = ?, owner_pw_time = ?, owner_pw_memory = ?, owner_pw_threads = ?
WHERE id = 1`,
		salt, derived, kdfT, kdfM, kdfP,
	); err != nil {
		return false, err
	}
	return true, nil
}

// AuthorizeOwnerAction verifies the owner password directly inside fased-signer and mints a
// single-use, 90-second, action-and-wallet-scoped proof that is consumed on first use.
func (s *Service) AuthorizeOwnerAction(ctx context.Context, password, action, walletID string) (string, time.Time, error) {
	return s.AuthorizeOwnerActionBound(ctx, password, action, walletID, "")
}

// AuthorizeOwnerActionBound verifies the owner password directly inside fased-signer and mints
// a single-use proof optionally bound to an exact SHA-256 bindingDigest (e.g. txDigest or nextPolicyHash).
func (s *Service) AuthorizeOwnerActionBound(ctx context.Context, password, action, walletID, bindingDigest string) (string, time.Time, error) {
	act, wid := normalizeOwnerScope(action, walletID)
	if act == "" {
		return "", time.Time{}, errors.New("owner authorization action required")
	}
	if wid == "*" && !isWildcardAllowedOwnerAction(act) {
		return "", time.Time{}, fmt.Errorf("%w: explicit walletId required for %s authorization", ErrOwnerAuthRequired, act)
	}
	cleanBinding := strings.ToLower(strings.TrimSpace(bindingDigest))
	if cleanBinding != "" {
		if _, decErr := hex.DecodeString(cleanBinding); decErr != nil || len(cleanBinding) != 64 {
			return "", time.Time{}, errors.New("bindingDigest must be a 64-character hex SHA-256 digest")
		}
	}
	if len(password) > ownerMaxPassBytes || len(strings.TrimSpace(password)) < s.minOwnerPassChars() {
		return "", time.Time{}, ErrWrongPassword
	}
	if _, err := s.verifyOwnerPassword(ctx, password); err != nil {
		return "", time.Time{}, err
	}
	return s.mintOwnerProof(act, wid, cleanBinding)
}

func (s *Service) verifyOwnerPassword(ctx context.Context, password string) (bool, error) {
	now := s.now().UTC()
	if err := s.checkOwnerAuthRateLocked(now); err != nil {
		return true, err
	}
	if len(password) > ownerMaxPassBytes || len(strings.TrimSpace(password)) < s.minOwnerPassChars() {
		return true, ErrWrongPassword
	}

	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return false, errors.New("custody store closed")
	}
	var (
		salt, hash []byte
		tParam     uint32
		mParam     uint32
		pParam     uint8
	)
	err := s.db.QueryRowContext(ctx, `
SELECT owner_pw_salt, owner_pw_hash, owner_pw_time, owner_pw_memory, owner_pw_threads
FROM signer_meta WHERE id = 1`).Scan(&salt, &hash, &tParam, &mParam, &pParam)
	defer clear(hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return false, err
	}
	enrolled := len(salt) == 16 && len(hash) == 32
	s.mu.Unlock()
	if !enrolled {
		// Fail closed: never auto-enroll arbitrary caller passwords on authorize.
		return false, fmt.Errorf("%w: signer owner authorization not configured", ErrOwnerAuthRequired)
	}

	if err := s.acquireKDFSlot(ctx); err != nil {
		return true, err
	}
	// Run Argon2id outside DB mutex so concurrent reads do not stall.
	derived := vault.DeriveKey(password, salt, tParam, mParam, pParam)
	s.releaseKDFSlot()
	ok := subtle.ConstantTimeCompare(derived, hash) == 1
	clear(derived)
	if !ok {
		s.recordOwnerAuthFailure(s.now().UTC())
		return true, ErrWrongPassword
	}
	s.resetOwnerAuthFailures()
	return true, nil
}

func (s *Service) mintOwnerProof(act, wid, bindingDigest string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	proof := base64.RawURLEncoding.EncodeToString(raw)
	clear(raw)

	now := s.now().UTC()
	exp := now.Add(ownerProofTTL)
	s.proofMu.Lock()
	if s.ownerProofs == nil {
		s.ownerProofs = make(map[string]ownerProofEntry)
	}
	for k, v := range s.ownerProofs {
		if !now.Before(v.expiresAt) {
			delete(s.ownerProofs, k)
		}
	}
	if len(s.ownerProofs) >= maxOwnerProofs {
		s.proofMu.Unlock()
		return "", time.Time{}, errors.New("too many pending signer owner authorizations; retry shortly")
	}
	s.ownerProofs[hashOwnerProof(proof)] = ownerProofEntry{
		action:        act,
		walletID:      wid,
		bindingDigest: strings.ToLower(strings.TrimSpace(bindingDigest)),
		expiresAt:     exp,
	}
	s.proofMu.Unlock()
	return proof, exp, nil
}

func (s *Service) acquireKDFSlot(ctx context.Context) error {
	if s.kdfSlots == nil {
		return nil
	}
	select {
	case s.kdfSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	default:
		return errors.New("signer KDF busy; retry shortly")
	}
}

func (s *Service) releaseKDFSlot() {
	if s.kdfSlots == nil {
		return
	}
	select {
	case <-s.kdfSlots:
	default:
	}
}

func (s *Service) checkOwnerAuthRateLocked(now time.Time) error {
	s.authFailMu.Lock()
	defer s.authFailMu.Unlock()
	if now.Before(s.authLockUntil) {
		return fmt.Errorf("%w: signer owner authorization temporarily rate-limited", ErrRateLimited)
	}
	cutoff := now.Add(-time.Minute)
	kept := s.authFailTimes[:0]
	for _, ts := range s.authFailTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	s.authFailTimes = kept
	if len(s.authFailTimes) >= ownerMaxFailsPerMn {
		return fmt.Errorf("%w: signer owner authorization rate limit exceeded", ErrRateLimited)
	}
	return nil
}

func (s *Service) recordOwnerAuthFailure(now time.Time) {
	s.authFailMu.Lock()
	defer s.authFailMu.Unlock()
	s.authFailTimes = append(s.authFailTimes, now)
	s.authConsecFails++
	if s.authConsecFails >= ownerMaxFailsPerMn {
		shift := min(s.authConsecFails-ownerMaxFailsPerMn, 4)
		backoff := (5 * time.Second) << shift
		if backoff > 60*time.Second {
			backoff = 60 * time.Second
		}
		s.authLockUntil = now.Add(backoff)
	}
}

func (s *Service) resetOwnerAuthFailures() {
	s.authFailMu.Lock()
	defer s.authFailMu.Unlock()
	s.authConsecFails = 0
	s.authLockUntil = time.Time{}
}

// ConsumeOwnerProof validates and atomically consumes a single-use signer owner proof for (action, walletID).
func (s *Service) ConsumeOwnerProof(action, walletID, proof string) error {
	return s.ConsumeOwnerProofBound(action, walletID, "", proof)
}

// ConsumeOwnerProofBound validates and atomically consumes a single-use signer owner proof,
// enforcing cryptographic digest binding (txDigest or nextPolicyHash) whenever the proof carries one.
func (s *Service) ConsumeOwnerProofBound(action, walletID, expectedBindingDigest, proof string) error {
	clean := strings.TrimSpace(proof)
	if clean == "" {
		return fmt.Errorf("%w: missing signer owner proof for %s", ErrOwnerAuthRequired, action)
	}
	act, wid := normalizeOwnerScope(action, walletID)
	wantDigest := strings.ToLower(strings.TrimSpace(expectedBindingDigest))
	key := hashOwnerProof(clean)
	now := s.now().UTC()

	s.proofMu.Lock()
	defer s.proofMu.Unlock()
	for k, v := range s.ownerProofs {
		if !now.Before(v.expiresAt) {
			delete(s.ownerProofs, k)
		}
	}
	entry, ok := s.ownerProofs[key]
	if !ok {
		return fmt.Errorf("%w: signer owner proof expired, already used, or invalid", ErrOwnerAuthRequired)
	}
	if entry.action != act || (entry.walletID != wid && (entry.walletID != "*" || isWalletScopedOwnerAction(act))) {
		return fmt.Errorf("%w: signer owner proof scope mismatch (want %s/%s)", ErrOwnerAuthRequired, act, wid)
	}
	if wantDigest != "" {
		if entry.bindingDigest == "" || subtle.ConstantTimeCompare([]byte(entry.bindingDigest), []byte(wantDigest)) != 1 {
			return fmt.Errorf("%w: signer owner proof digest binding mismatch", ErrOwnerAuthRequired)
		}
	} else if entry.bindingDigest != "" {
		return fmt.Errorf("%w: digest-bound proof cannot be used for unbound action", ErrOwnerAuthRequired)
	}
	// Single-use: consume immediately.
	delete(s.ownerProofs, key)
	return nil
}

// VerifyReusableOwnerProof validates (without consuming) an owner proof strictly for
// short-lived (90s) multi-wallet orchestration ceremonies ("execute-batch", "panic-evacuate",
// "unfreeze-cluster") that must authorize multiple wallet calls within one interactive step-up.
func (s *Service) VerifyReusableOwnerProof(action, walletID, proof string) error {
	clean := strings.TrimSpace(proof)
	if clean == "" {
		return fmt.Errorf("%w: missing signer owner proof for %s", ErrOwnerAuthRequired, action)
	}
	act, wid := normalizeOwnerScope(action, walletID)
	switch act {
	case "execute-batch", "panic-evacuate", "unfreeze-cluster", "mining-claim-all":
	default:
		return fmt.Errorf("%w: action %q does not allow reusable owner proofs", ErrOwnerAuthRequired, act)
	}
	key := hashOwnerProof(clean)
	now := s.now().UTC()

	s.proofMu.Lock()
	defer s.proofMu.Unlock()
	for k, v := range s.ownerProofs {
		if !now.Before(v.expiresAt) {
			delete(s.ownerProofs, k)
		}
	}
	entry, ok := s.ownerProofs[key]
	if !ok {
		return fmt.Errorf("%w: signer owner proof expired, already used, or invalid", ErrOwnerAuthRequired)
	}
	if entry.action != act || (entry.walletID != wid && (entry.walletID != "*" || isWalletScopedOwnerAction(act))) {
		return fmt.Errorf("%w: signer owner proof scope mismatch (want %s/%s)", ErrOwnerAuthRequired, act, wid)
	}
	if entry.bindingDigest != "" {
		return fmt.Errorf("%w: digest-bound proof cannot be reused for batch action", ErrOwnerAuthRequired)
	}
	return nil
}

func isWildcardAllowedOwnerAction(act string) bool {
	switch act {
	case "restore", "auth-login", "passkey-register", "passkey-delete", "execute-batch", "panic-evacuate", "unfreeze-cluster", "wallet-create", "vault-unlock", "vault-policy", "hyperliquid-key":
		return true
	default:
		return false
	}
}

func isWalletScopedOwnerAction(act string) bool {
	switch act {
	case "execute", "policy", "unfreeze", "connections", "rpc", "backup", "delete", "bot", "export-raw-key", "trigger-order", "mining-claim-all", "hyperliquid-sign", "polymarket-approve", "polymarket-redeem":
		return true
	default:
		return false
	}
}
