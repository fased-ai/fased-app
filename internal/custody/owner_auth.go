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
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/vault"
)

const (
	ownerProofHeader         = "X-Fased-Signer-Proof"
	ownerProofTTL            = 90 * time.Second
	ownerMinPassChars        = 8
	ownerMinLocalPassChars   = 6
	ownerMaxPassBytes        = 1024
	maxOwnerProofs           = 64
	ownerMaxFailsPerMn       = 5
	batchManifestTTL         = 120 * time.Second
	maxPendingBatchManifests = 64
)

type registeredBatchManifest struct {
	actor     string
	digest    string
	remaining map[string]BatchManifestItem
	expiresAt time.Time
}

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

// NormalizeOwnerScope binds host step-up and independent signer checks to the same action and wallet.
func NormalizeOwnerScope(action, walletID string) (string, string) {
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "panic-evacuate" || act == "export-raw-key" {
		return "", ""
	}
	wid := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(walletID), "@wallet:"))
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

func validOwnerPassword(password string, minChars int) bool {
	if !utf8.ValidString(password) || len(password) > ownerMaxPassBytes {
		return false
	}
	return utf8.RuneCountInString(strings.TrimSpace(password)) >= minChars
}

func validateStoredKDFParams(tParam, mParam uint32, pParam uint8) error {
	if tParam < 1 || tParam > 16 || pParam < 1 || pParam > 8 || mParam < 64 || mParam > 512*1024 {
		return errors.New("stored Argon2id parameters out of safe bounds")
	}
	if onchain.IsReleaseBuild() && mParam < 16*1024 {
		return errors.New("stored Argon2id memory parameter below release minimum")
	}
	return nil
}

// ConfigureOwnerAuth enrolls an independent Argon2id owner password verifier inside signer-vault/.
// Once enrolled, it cannot be overwritten without direct vault reset so a compromised app cannot replace it.
func (s *Service) ConfigureOwnerAuth(ctx context.Context, password string) error {
	if len(password) > ownerMaxPassBytes {
		return errors.New("owner password exceeds maximum length")
	}
	minChars := s.minOwnerPassChars()
	if !validOwnerPassword(password, minChars) {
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
	derived := vault.DerivePasswordKey(password, salt, s.kdfTime, s.kdfMemory, s.kdfThreads)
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

var (
	ErrOwnerUnavailable = errors.New("custody signer unavailable")
	ErrOwnerUnenrolled  = errors.New("signer owner authorization is not enrolled")
)

// PasswordProof checks signer enrollment after any attempted handoff. A
// successful concurrent enrollment is sufficient, but the signer must verify
// the password before returning a proof for a protected operation.
func PasswordProof(ctx context.Context, cs Backend, password, action, wallet, digest string, enroll func() error) (string, error) {
	has, err := cs.HasOwnerAuth(ctx)
	var enrollment error
	if err == nil && !has {
		enrollment = enroll()
		has, err = cs.HasOwnerAuth(ctx)
	}
	if err != nil {
		return "", ErrOwnerUnavailable
	}
	if !RequiresOwnerProof(action) {
		return "", nil
	}
	if has {
		proof, _, err := cs.AuthorizeOwnerActionBound(ctx, password, action, wallet, digest)
		return proof, err
	}
	sec, err := cs.SecurityStatus(ctx)
	if err != nil {
		return "", ErrOwnerUnavailable
	}
	if sec.OwnerAuthEnforced {
		return "", errors.Join(ErrOwnerUnenrolled, enrollment)
	}
	return "", nil
}

// RotateEnrolledOwner runs only after Core verifies its current password.
// If the signer committed before the Core write failed, verify the same desired
// credential through the existing enrollment check without rotating again.
func RotateEnrolledOwner(ctx context.Context, cs Backend, current, next string) error {
	has, err := cs.HasOwnerAuth(ctx)
	if err != nil {
		return ErrOwnerUnavailable
	}
	if !has {
		return nil
	}
	err = cs.RotateOwnerPassword(ctx, current, next)
	if errors.Is(err, ErrWrongPassword) {
		_, _, err = cs.AuthorizeOwnerAction(ctx, next, "unlock", "owner-enrollment")
	}
	return err
}

// RotateOwnerPassword verifies currentPassword inside fased-signer and atomically replaces the
// enrolled Argon2id owner password verifier with newPassword, invalidating outstanding owner proofs.
func (s *Service) RotateOwnerPassword(ctx context.Context, currentPassword, newPassword string) error {
	if len(newPassword) > ownerMaxPassBytes {
		return errors.New("owner password exceeds maximum length")
	}
	minChars := s.minOwnerPassChars()
	if !validOwnerPassword(newPassword, minChars) {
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
	derived := vault.DerivePasswordKey(newPassword, salt, s.kdfTime, s.kdfMemory, s.kdfThreads)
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
	s.clearApprovalsLocked()
	s.vaultEpoch++
	s.proofMu.Unlock()
	_ = s.appendAuditExecLocked(ctx, s.db, "*", "signer_owner_auth_rotated", "owner", "Rotated Argon2id owner credential inside signer", "")
	return nil
}

// RecoverOwnerPasswordOffline replaces the enrolled signer Argon2id owner password verifier while
// fased-signer is stopped (enforced by acquiring the vault lock). Returns (false, nil) when no
// signer vault or enrolled owner password exists under signerDataDir.
func RecoverOwnerPasswordOffline(ctx context.Context, signerDataDir, newPassword string) (bool, error) {
	return RecoverOwnersOffline(ctx, []string{signerDataDir}, newPassword, false, func() error { return nil })
}

// RecoverOwnersOffline holds each enrolled vault lock and uncommitted verifier
// until Core accepts recovery. A busy signer cannot leave Core changed.
func RecoverOwnersOffline(ctx context.Context, dirs []string, newPassword string, requireSigner bool, replaceCore func() error) (bool, error) {
	if !validOwnerPassword(newPassword, ownerMinLocalPassChars) {
		return false, fmt.Errorf("owner password must be between %d and %d bytes", ownerMinLocalPassChars, ownerMaxPassBytes)
	}
	if len(dirs) == 0 {
		if requireSigner {
			return false, errors.New("no enrolled signer in specified directory")
		}
		return false, replaceCore()
	}
	next := func() (bool, error) {
		return RecoverOwnersOffline(ctx, dirs[1:], newPassword, requireSigner, replaceCore)
	}
	cleanDir := strings.TrimSpace(dirs[0])
	if cleanDir == "" {
		return next()
	}
	vaultDir := filepath.Join(cleanDir, vaultDirName)
	dbPath := filepath.Join(vaultDir, custodyDBName)
	if _, err := os.Stat(vaultDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return next()
		}
		return false, err
	}
	lockFile, err := acquireVaultLock(vaultDir)
	if err != nil {
		return false, fmt.Errorf("stop fased-signer before recovering signer password: %w", err)
	}
	defer releaseVaultLock(lockFile)
	if err := backup.CheckRestoreComplete(dbPath); err != nil {
		return false, err
	}
	info, err := os.Lstat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		return next()
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false, errors.New("signer database unavailable for recovery")
	}

	if err := sqliteutil.CheckWALCoverage(dbPath); err != nil {
		return false, errors.New("signer WAL evidence incomplete; preserve the vault for offline recovery")
	}
	dsn := sqliteURI(dbPath) + signerDBOptions + "&mode=rw"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := signerSchema(ctx, db); err != nil {
		return false, err
	}

	var existingSalt, existingHash []byte
	err = db.QueryRowContext(ctx, `SELECT owner_pw_salt, owner_pw_hash FROM signer_meta WHERE id = 1`).Scan(&existingSalt, &existingHash)
	if errors.Is(err, sql.ErrNoRows) {
		return next()
	}
	if err != nil {
		return false, err
	}
	if len(existingSalt) == 0 && len(existingHash) == 0 {
		return next()
	}
	if len(existingSalt) != 16 || len(existingHash) != 32 {
		return false, errors.New("invalid signer owner verifier")
	}

	salt, err := vault.RandomBytes(16)
	if err != nil {
		return false, err
	}
	kdfT, kdfM, kdfP := vault.ProdKDFTime, vault.ProdKDFMemory, vault.ProdKDFThreads
	if !onchain.IsReleaseBuild() && testing.Testing() && os.Getenv("FASED_FAST_TEST_KDF") == "1" {
		kdfT, kdfM, kdfP = 1, 64, 1
	}
	derived := vault.DerivePasswordKey(newPassword, salt, kdfT, kdfM, kdfP)
	defer clear(derived)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
UPDATE signer_meta
SET owner_pw_salt = ?, owner_pw_hash = ?, owner_pw_time = ?, owner_pw_memory = ?, owner_pw_threads = ?
WHERE id = 1`,
		salt, derived, kdfT, kdfM, kdfP,
	); err != nil {
		return false, err
	}
	if _, err = RecoverOwnersOffline(ctx, dirs[1:], newPassword, false, replaceCore); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("Core password changed but signer commit failed; retry offline recovery with the same password: %w", err)
	}
	return true, nil
}

// Password and passkey ceremonies share the signer's scope and digest format.
func ownerAuthorizationScope(action, walletID, bindingDigest string) (string, string, string, error) {
	act, wid := NormalizeOwnerScope(action, walletID)
	if act == "" {
		return "", "", "", errors.New("owner authorization action required")
	}
	if wid == "*" && !isWildcardAllowedOwnerAction(act) {
		return "", "", "", fmt.Errorf("%w: explicit walletId required for %s authorization", ErrOwnerAuthRequired, act)
	}
	cleanBinding := strings.ToLower(strings.TrimSpace(bindingDigest))
	if cleanBinding != "" {
		if _, decErr := hex.DecodeString(cleanBinding); decErr != nil || len(cleanBinding) != 64 {
			return "", "", "", errors.New("bindingDigest must be a 64-character hex SHA-256 digest")
		}
	}
	return act, wid, cleanBinding, nil
}

// AuthorizeOwnerAction verifies the owner password directly inside fased-signer and mints a
// single-use, 90-second, action-and-wallet-scoped proof that is consumed on first use.
func (s *Service) AuthorizeOwnerAction(ctx context.Context, password, action, walletID string) (string, time.Time, error) {
	return s.AuthorizeOwnerActionBound(ctx, password, action, walletID, "")
}

// AuthorizeOwnerActionBound verifies the owner password directly inside fased-signer and mints
// a single-use proof optionally bound to an exact SHA-256 bindingDigest (e.g. txDigest or nextPolicyHash).
func (s *Service) AuthorizeOwnerActionBound(ctx context.Context, password, action, walletID, bindingDigest string) (string, time.Time, error) {
	act, wid, cleanBinding, err := ownerAuthorizationScope(action, walletID, bindingDigest)
	if err != nil {
		return "", time.Time{}, err
	}
	if !validOwnerPassword(password, s.minOwnerPassChars()) {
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
	if !validOwnerPassword(password, s.minOwnerPassChars()) {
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
	if err := validateStoredKDFParams(tParam, mParam, pParam); err != nil {
		return true, err
	}

	if err := s.acquireKDFSlot(ctx); err != nil {
		return true, err
	}
	// Run Argon2id outside DB mutex so concurrent reads do not stall.
	derived := vault.DerivePasswordKey(password, salt, tParam, mParam, pParam)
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

// Caller holds proofMu. A wall clock reversal invalidates the entire set:
// checking just the presented proof could revive a different expired grant.
func (s *Service) proofNowLocked() time.Time {
	now := s.now().UTC()
	if now.Before(s.proofClock) {
		s.clearApprovalsLocked()
	}
	s.proofClock = now
	return now
}

func (s *Service) clearApprovalsLocked() {
	clear(s.ownerProofs)
	clear(s.passkeyChallenges)
	clear(s.batchManifests)
}

func (s *Service) mintOwnerProof(act, wid, bindingDigest string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	proof := base64.RawURLEncoding.EncodeToString(raw)
	clear(raw)

	s.proofMu.Lock()
	now := s.proofNowLocked()
	exp := now.Add(ownerProofTTL)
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
	return s.checkOwnerProof(action, walletID, expectedBindingDigest, proof, true)
}

// VerifyReusableOwnerProof is restricted to the two multi-wallet ceremonies.
func (s *Service) VerifyReusableOwnerProof(action, walletID, proof string) error {
	act, _ := NormalizeOwnerScope(action, walletID)
	if act != "unfreeze-cluster" && act != "mining-claim-all" {
		return fmt.Errorf("%w: action %q does not allow reusable owner proofs", ErrOwnerAuthRequired, act)
	}
	return s.checkOwnerProof(act, walletID, "", proof, false)
}

// Look up and consume under the same lock. Invalid requests never spend a valid proof.
func (s *Service) ownerProofLocked(key string, now time.Time) (ownerProofEntry, error) {
	entry, ok := s.ownerProofs[key]
	if !ok || !now.Before(entry.expiresAt) {
		delete(s.ownerProofs, key)
		return ownerProofEntry{}, fmt.Errorf("%w: signer owner proof expired, already used, or invalid", ErrOwnerAuthRequired)
	}
	return entry, nil
}

func (s *Service) checkOwnerProof(action, walletID, digest, proof string, consume bool) error {
	act, wid := NormalizeOwnerScope(action, walletID)
	key := hashOwnerProof(strings.TrimSpace(proof))
	s.proofMu.Lock()
	defer s.proofMu.Unlock()
	entry, err := s.ownerProofLocked(key, s.proofNowLocked())
	if err != nil {
		return err
	}
	if entry.action != act || (entry.walletID != wid && (entry.walletID != "*" || !isWildcardAllowedOwnerAction(act))) {
		return fmt.Errorf("%w: signer owner proof scope mismatch (want %s/%s)", ErrOwnerAuthRequired, act, wid)
	}
	if subtle.ConstantTimeCompare([]byte(entry.bindingDigest), []byte(strings.ToLower(strings.TrimSpace(digest)))) != 1 {
		return fmt.Errorf("%w: signer owner proof digest binding mismatch", ErrOwnerAuthRequired)
	}
	if consume {
		delete(s.ownerProofs, key)
	}
	return nil
}

// ConsumeOwnerProofAnyWallet requires one explicit account from the allowed set.
func (s *Service) ConsumeOwnerProofAnyWallet(action string, allowedWalletIDs []string, proof string) error {
	act, _ := NormalizeOwnerScope(action, "")
	key := hashOwnerProof(strings.TrimSpace(proof))
	s.proofMu.Lock()
	defer s.proofMu.Unlock()
	entry, err := s.ownerProofLocked(key, s.proofNowLocked())
	if err != nil {
		return err
	}
	if act != "" && entry.action == act && entry.walletID != "*" && entry.bindingDigest == "" {
		for _, raw := range allowedWalletIDs {
			if _, wid := NormalizeOwnerScope(act, raw); wid == entry.walletID {
				delete(s.ownerProofs, key)
				return nil
			}
		}
	}
	return fmt.Errorf("%w: signer owner proof scope mismatch for %s", ErrOwnerAuthRequired, act)
}

// RegisterBatchManifest validates a concrete set of prepared reviews inside fased-signer,
// binds them to a canonical manifest digest, and stores the single-batch consumption map
// so an "execute-batch" owner proof can execute ONLY those exact reviews once.
func (s *Service) RegisterBatchManifest(ctx context.Context, actor string, items []BatchManifestItem) (string, error) {
	actorClean := strings.TrimSpace(actor)
	switch actorClean {
	case "batch-disperse", "batch-consolidate", "rent-reclaim", "batch-swap":
	default:
		return "", fmt.Errorf("%w: unsupported batch manifest actor %q", ErrPolicyDenied, actorClean)
	}
	if len(items) == 0 || len(items) > 64 {
		return "", fmt.Errorf("%w: batch manifest requires 1..64 reviews", ErrPolicyDenied)
	}

	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return "", errors.New("custody store closed")
	}
	nowUnix := s.now().UTC().Unix()
	resolved := make([]BatchManifestItem, 0, len(items))
	remaining := make(map[string]BatchManifestItem, len(items))
	for _, rawItem := range items {
		wid := strings.TrimSpace(rawItem.WalletID)
		rid := strings.TrimSpace(rawItem.ReviewID)
		if wid == "" || rid == "" {
			s.mu.Unlock()
			return "", fmt.Errorf("%w: batch manifest item requires walletId and reviewId", ErrPolicyDenied)
		}
		if _, dup := remaining[rid]; dup {
			s.mu.Unlock()
			return "", fmt.Errorf("%w: duplicate reviewId %s in batch manifest", ErrPolicyDenied, rid)
		}
		rev, rErr := s.getReviewLocked(ctx, wid, rid)
		if rErr != nil {
			s.mu.Unlock()
			return "", rErr
		}
		if rev.Status != ReviewStatusPrepared || rev.ExpiresAt <= nowUnix {
			s.mu.Unlock()
			return "", fmt.Errorf("%w: review %s is not active/prepared", ErrPolicyDenied, rid)
		}
		if rev.AllowBridgeDeposit || rev.PanicEvacuate {
			s.mu.Unlock()
			return "", fmt.Errorf("%w: review %s cannot be authorized via execute-batch", ErrPolicyDenied, rid)
		}
		if strings.TrimSpace(rev.TxDigest) == "" {
			s.mu.Unlock()
			return "", fmt.Errorf("%w: review %s missing txDigest", ErrPolicyDenied, rid)
		}
		w, wErr := s.getWalletLocked(ctx, wid)
		if wErr != nil {
			s.mu.Unlock()
			return "", wErr
		}
		destSafe := func() bool {
			dest := strings.TrimSpace(rev.Destination)
			if dest == "" {
				return false
			}
			ownDest, _ := s.isOwnedWalletAddressLocked(ctx, dest)
			return ownDest || slices.Contains(w.Policy.Destinations, dest)
		}
		allowed := false
		switch actorClean {
		case "batch-disperse":
			allowed = rev.Operation == "solana.batchNativeTransfer" || (rev.Operation == "solana.nativeTransfer" && destSafe())
		case "batch-consolidate":
			allowed = (rev.Operation == "solana.nativeTransfer" || rev.Operation == "solana.splTransferChecked") && destSafe()
		case "rent-reclaim":
			if rev.Operation == "solana.burnAndCloseTokenAccount" {
				allowed = w.Role != RoleVault && destSafe()
			} else {
				allowed = (rev.Operation == "solana.closeTokenAccount" || rev.Operation == "solana.batchCloseTokenAccount") && destSafe()
			}
		case "batch-swap":
			allowed = rev.Operation == "jupiter.swap"
		}
		if !allowed {
			s.mu.Unlock()
			return "", fmt.Errorf("%w: review %s (%s) not eligible for %s batch manifest", ErrPolicyDenied, rid, rev.Operation, actorClean)
		}
		item := BatchManifestItem{
			WalletID:  rev.WalletID,
			ReviewID:  rev.ID,
			Operation: rev.Operation,
			TxDigest:  strings.ToLower(strings.TrimSpace(rev.TxDigest)),
		}
		resolved = append(resolved, item)
		remaining[rev.ID] = item
	}
	s.mu.Unlock()

	digest := ComputeBatchManifestDigest(actorClean, resolved)
	s.proofMu.Lock()
	now := s.proofNowLocked()
	defer s.proofMu.Unlock()
	if s.batchManifests == nil {
		s.batchManifests = make(map[string]registeredBatchManifest)
	}
	for k, v := range s.batchManifests {
		if !now.Before(v.expiresAt) || len(v.remaining) == 0 {
			delete(s.batchManifests, k)
		}
	}
	if len(s.batchManifests) >= maxPendingBatchManifests {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range s.batchManifests {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(s.batchManifests, oldestKey)
		}
	}
	s.batchManifests[digest] = registeredBatchManifest{
		actor:     actorClean,
		digest:    digest,
		remaining: remaining,
		expiresAt: now.Add(batchManifestTTL),
	}
	return digest, nil
}

// ConsumeBatchManifestOwnerProof verifies a manifest-digest-bound "execute-batch" owner proof
// against a signer-registered batch manifest, consumes this exact review leg once, and destroys
// the proof and manifest as soon as the final review leg in the batch is consumed.
func (s *Service) ConsumeBatchManifestOwnerProof(proof, actor, walletID, reviewID, operation, txDigest string) error {
	clean := strings.TrimSpace(proof)
	if clean == "" {
		return fmt.Errorf("%w: missing signer owner proof for execute-batch", ErrOwnerAuthRequired)
	}
	actorClean := strings.TrimSpace(actor)
	wid := strings.TrimSpace(walletID)
	rid := strings.TrimSpace(reviewID)
	op := strings.TrimSpace(operation)
	dig := strings.ToLower(strings.TrimSpace(txDigest))
	if actorClean == "" || wid == "" || rid == "" || op == "" || dig == "" {
		return fmt.Errorf("%w: incomplete batch manifest verification context", ErrOwnerAuthRequired)
	}

	key := hashOwnerProof(clean)
	s.proofMu.Lock()
	now := s.proofNowLocked()
	defer s.proofMu.Unlock()
	for k, v := range s.batchManifests {
		if !now.Before(v.expiresAt) || len(v.remaining) == 0 {
			delete(s.batchManifests, k)
		}
	}
	entry, err := s.ownerProofLocked(key, now)
	if err != nil {
		return err
	}
	if entry.action != "execute-batch" || entry.bindingDigest == "" {
		return fmt.Errorf("%w: execute-batch proof must be bound to a registered batch manifest digest", ErrOwnerAuthRequired)
	}
	manifest, mOK := s.batchManifests[entry.bindingDigest]
	if !mOK || !now.Before(manifest.expiresAt) {
		return fmt.Errorf("%w: registered batch manifest expired or unknown", ErrOwnerAuthRequired)
	}
	if manifest.actor != actorClean {
		return fmt.Errorf("%w: batch manifest actor mismatch (want %s)", ErrOwnerAuthRequired, manifest.actor)
	}
	item, iOK := manifest.remaining[rid]
	if !iOK {
		return fmt.Errorf("%w: review %s is not in authorized batch manifest or already executed", ErrOwnerAuthRequired, rid)
	}
	if item.WalletID != wid || item.Operation != op || subtle.ConstantTimeCompare([]byte(item.TxDigest), []byte(dig)) != 1 {
		return fmt.Errorf("%w: review %s does not match authorized batch manifest item", ErrOwnerAuthRequired, rid)
	}
	delete(manifest.remaining, rid)
	if len(manifest.remaining) == 0 {
		delete(s.batchManifests, entry.bindingDigest)
		delete(s.ownerProofs, key)
	} else {
		s.batchManifests[entry.bindingDigest] = manifest
	}
	return nil
}

// Signer proof actions are either target-specific or global. Login and bot
// confirmation also use scope checks but do not request a signer action proof.
func ownerProofScope(act string) (target, global bool) {
	switch act {
	case "execute", "policy", "unfreeze", "connections", "rpc", "backup", "delete", "trigger-order", "mining-claim-all", "hyperliquid-key", "hyperliquid-sign", "lighter-key", "lighter-sign", "evm-send", "evm-sign", "polymarket-approve", "polymarket-redeem":
		return true, false
	case "restore-preview", "restore", "passkey-register", "passkey-delete", "execute-batch", "unfreeze-cluster", "wallet-create", "vault-unlock", "vault-policy", "default-rpc", "custody-mainnet-toggle", "system-backup", "system-restore":
		return false, true
	}
	return false, false
}

func RequiresOwnerProof(act string) bool {
	target, global := ownerProofScope(act)
	return target || global
}

func isWildcardAllowedOwnerAction(act string) bool {
	_, global := ownerProofScope(act)
	return global || act == "auth-login"
}

func WalletScopedOwnerAction(act string) bool {
	target, _ := ownerProofScope(act)
	return target || act == "bot"
}
