package custody

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

func idleMinutesFromDuration(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	mins := int(d / time.Minute)
	if mins == 0 {
		return 1
	}
	return mins
}

func idleCheckInterval(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	step := d / 2
	if step < 20*time.Millisecond {
		return 20 * time.Millisecond
	}
	if step > 15*time.Second {
		return 15 * time.Second
	}
	return step
}

func (s *Service) vaultLockStatusLocked() VaultLockStatus {
	var lastAct int64
	if !s.lastActivityAt.IsZero() {
		lastAct = s.lastActivityAt.Unix()
	}
	return VaultLockStatus{
		Locked:          s.vaultLocked || len(s.masterKey) != masterKeyBytes,
		IdleLockMinutes: idleMinutesFromDuration(s.idleLockAfter),
		LastActivityAt:  lastAct,
		LockedAt:        s.vaultLockedAt,
		LockedReason:    s.vaultLockedReason,
	}
}

type vaultLatch struct {
	At     int64
	Reason string
}

// Cold startup and hot replacement both need a durable latch before
// exposing the signer. A replacement candidate has no live RPC runtime.
func (s *Service) readVaultLockLocked(ctx context.Context) (string, error) {
	exists, err := s.tableHasColumnLocked(ctx, "signer_meta", "vault_lock")
	if err != nil {
		return "", err
	}
	if !exists {
		if _, err = s.db.ExecContext(ctx, "ALTER TABLE signer_meta ADD COLUMN vault_lock TEXT NOT NULL DEFAULT ''"); err != nil {
			return "", err
		}
	}
	var raw string
	if err = s.db.QueryRowContext(ctx, "SELECT vault_lock FROM signer_meta WHERE id=1").Scan(&raw); err != nil {
		return "", err
	}
	return raw, nil
}

// The audit key is initialized first. Restore the latch before starting the
// watcher or exposing any signer methods. Existing profiles have no latch.
func (s *Service) restoreVaultLockLocked(ctx context.Context) error {
	raw, err := s.readVaultLockLocked(ctx)
	if err != nil {
		return err
	}
	if raw == "" {
		return nil
	}
	var latch vaultLatch
	if json.Unmarshal([]byte(raw), &latch) != nil || latch.Reason == "" {
		return errors.New("invalid signer vault lock")
	}
	s.clearVaultLocked()
	s.vaultLockedAt, s.vaultLockedReason = latch.At, latch.Reason
	return nil
}

// Caller holds s.mu. Restrictions commit before diagnostics. Relaxations
// require intact history and the state change and receipt in one transaction.
func (s *Service) vaultControlLocked(ctx context.Context, restrict bool, subject, action, actor, detail, policyHash, query string, args ...any) error {
	if restrict {
		durable, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		ctx = durable
		if err := requireSignerRow(s.db.ExecContext(ctx, query, args...)); err != nil {
			return err
		}
	} else if _, err := s.verifyAuditChainLocked(ctx); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !restrict {
		if err = requireSignerRow(tx.ExecContext(ctx, query, args...)); err != nil {
			return err
		}
	}
	if err = s.appendAuditExecLocked(ctx, tx, subject, action, actor, detail, policyHash); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) clearVaultLocked() {
	s.vaultEpoch++
	s.vaultLocked = true
	s.rpcCacheBlocked.Store(true)
	s.rpcRT.clearAll()
	clear(s.masterKey)
	s.masterKey = nil
	s.proofMu.Lock()
	s.clearApprovalsLocked()
	s.proofMu.Unlock()
}

func (s *Service) lockVaultLocked(ctx context.Context, reason, actor, detail string) (VaultLockStatus, error) {
	if !s.vaultLocked {
		s.vaultLockedAt = s.now().UTC().Unix()
		s.vaultLockedReason = firstStr(reason, "manual")
	}
	s.clearVaultLocked()
	raw, err := json.Marshal(vaultLatch{s.vaultLockedAt, s.vaultLockedReason})
	if err == nil {
		err = s.vaultControlLocked(ctx, true, "global", "vault_locked", firstStr(actor, "owner"), firstStr(detail, "Locked custody vault and zeroized in-memory master key ("+s.vaultLockedReason+")"), "", "UPDATE signer_meta SET vault_lock=? WHERE id=1", string(raw))
	}
	return s.vaultLockStatusLocked(), err
}

func (s *Service) checkIdleLockLocked(ctx context.Context) bool {
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		return true
	}
	if s.idleLockAfter <= 0 || s.lastActivityAt.IsZero() {
		return false
	}
	if elapsed := s.now().UTC().Sub(s.lastActivityAt); elapsed >= 0 && elapsed < s.idleLockAfter {
		return false
	}
	s.lockVaultLocked(ctx, "idle_timeout", "system", "Auto-locked custody vault after idle timeout and zeroized master key")
	return true
}

func (s *Service) signalIdleWatcher() {
	if s == nil || s.idleResetCh == nil {
		return
	}
	select {
	case s.idleResetCh <- struct{}{}:
	default:
	}
}

func (s *Service) startIdleLockWatcher() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	resetCh := s.idleResetCh
	s.idleStopCh = stopCh
	s.idleDoneCh = doneCh
	s.mu.Unlock()
	go func() {
		defer close(doneCh)
		walTicker := time.NewTicker(15 * time.Minute)
		defer walTicker.Stop()
		for {
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return
			}
			locked := s.checkIdleLockLocked(context.Background())
			interval := time.Duration(0)
			if !locked {
				interval = idleCheckInterval(s.idleLockAfter)
			}
			s.mu.Unlock()

			if interval <= 0 {
				select {
				case <-stopCh:
					return
				case <-resetCh:
					continue
				case <-walTicker.C:
					s.checkpointCustodyWAL()
					continue
				}
			}

			timer := time.NewTimer(interval)
			select {
			case <-stopCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-resetCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-walTicker.C:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				s.checkpointCustodyWAL()
			case <-timer.C:
			}
		}
	}()
}

func (s *Service) checkpointCustodyWAL() {
	s.mu.Lock()
	closed := s.closed
	db := s.db
	s.mu.Unlock()
	if closed || db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var busy, logPages, checkpointed int
	_ = db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logPages, &checkpointed)
}

// GetVaultLockStatus reports whether the custody vault master key is locked in memory.
func (s *Service) GetVaultLockStatus(ctx context.Context) (VaultLockStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return VaultLockStatus{}, errors.New("custody store closed")
	}
	s.checkIdleLockLocked(ctx)
	return s.vaultLockStatusLocked(), nil
}

// LockVault immediately zeroizes s.masterKey in memory and blocks all signing/decryption until unlocked.
func (s *Service) LockVault(ctx context.Context, reason, actor string) (VaultLockStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return VaultLockStatus{}, errors.New("custody store closed")
	}
	return s.lockVaultLocked(ctx, reason, actor, "")
}

// UnlockVault verifies owner authorization and unwraps the sealed master key back into memory.
func (s *Service) UnlockVault(ctx context.Context, password string) (VaultLockStatus, error) {
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return VaultLockStatus{}, errors.New("custody store closed")
	}
	if !s.checkIdleLockLocked(ctx) {
		st := s.vaultLockStatusLocked()
		s.mu.Unlock()
		return st, nil
	}
	epoch, db := s.vaultEpoch, s.db
	s.mu.Unlock()

	hasOwner, err := s.HasOwnerAuth(ctx)
	if err != nil {
		return VaultLockStatus{}, err
	}
	if proof := OwnerProofFromContext(ctx); proof != "" {
		if cErr := s.ConsumeOwnerProof("vault-unlock", "*", proof); cErr != nil {
			return VaultLockStatus{}, cErr
		}
	} else if hasOwner {
		if _, pErr := s.verifyOwnerPassword(ctx, password); pErr != nil {
			return VaultLockStatus{}, pErr
		}
	} else {
		return VaultLockStatus{}, fmt.Errorf("%w: owner credential or passkey required to unlock vault", ErrOwnerAuthRequired)
	}

	uCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	masterKey, kekProt, err := loadExistingMasterKeyWithKEK(uCtx, s.dir, s.cfg)
	if err != nil {
		return VaultLockStatus{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		clear(masterKey)
		return VaultLockStatus{}, errors.New("custody store closed")
	}
	if db != s.db || epoch != s.vaultEpoch || !s.vaultLocked {
		clear(masterKey)
		return s.vaultLockStatusLocked(), ErrVaultLocked
	}
	if err = s.vaultControlLocked(uCtx, false, "global", "vault_unlocked", "owner", "Unlocked custody vault and restored master key in memory", "", "UPDATE signer_meta SET vault_lock='' WHERE id=1"); err != nil {
		clear(masterKey)
		return s.vaultLockStatusLocked(), err
	}
	s.vaultEpoch++
	clear(s.masterKey)
	s.masterKey = masterKey
	s.kekProtection = kekProt
	s.vaultLocked = false
	s.rpcCacheBlocked.Store(false)
	s.vaultLockedAt = 0
	s.vaultLockedReason = ""
	s.lastActivityAt = s.now().UTC()
	s.signalIdleWatcher()
	return s.vaultLockStatusLocked(), nil
}

// SetIdleLockMinutes configures and persists the idle auto-lock timeout in minutes (0 disables).
func (s *Service) SetIdleLockMinutes(ctx context.Context, minutes int, actor string) (VaultLockStatus, error) {
	if minutes < 0 || minutes > 1440 {
		return VaultLockStatus{}, errors.New("idle lock minutes must be between 0 and 1440")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return VaultLockStatus{}, errors.New("custody store closed")
	}
	s.checkIdleLockLocked(ctx)
	next := time.Duration(minutes) * time.Minute
	restrict := next > 0 && (s.idleLockAfter == 0 || next < s.idleLockAfter)
	err := s.vaultControlLocked(ctx, restrict, "global", "vault_idle_lock_updated", firstStr(actor, "owner"), fmt.Sprintf("Set custody vault idle auto-lock to %d minutes", minutes), "", "UPDATE signer_meta SET idle_lock_minutes=? WHERE id=1", minutes)
	if err != nil && !restrict {
		return s.vaultLockStatusLocked(), err
	}
	s.idleLockAfter = next
	s.checkIdleLockLocked(ctx)
	s.signalIdleWatcher()
	return s.vaultLockStatusLocked(), err
}
