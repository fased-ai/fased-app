package custody

import (
	"context"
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

func (s *Service) lockVaultLocked(ctx context.Context, reason, actor, auditDetail string) VaultLockStatus {
	s.rpcCacheBlocked.Store(true)
	s.rpcRT.clearAll()
	clear(s.masterKey)
	s.masterKey = nil
	s.proofMu.Lock()
	clear(s.ownerProofs)
	clear(s.passkeyChallenges)
	s.proofMu.Unlock()

	if !s.vaultLocked {
		s.vaultLocked = true
		s.vaultLockedAt = s.now().UTC().Unix()
		s.vaultLockedReason = firstStr(reason, "manual")
		if s.db != nil && !s.closed {
			detail := firstStr(auditDetail, "Locked custody vault and zeroized in-memory master key ("+s.vaultLockedReason+")")
			_ = s.appendAuditLocked(ctx, "global", "vault_locked", firstStr(actor, "owner"), detail, "")
		}
	}
	return s.vaultLockStatusLocked()
}

func (s *Service) checkIdleLockLocked(ctx context.Context) bool {
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		return true
	}
	if s.idleLockAfter <= 0 || s.lastActivityAt.IsZero() {
		return false
	}
	if s.now().UTC().Sub(s.lastActivityAt) < s.idleLockAfter {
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
	return s.lockVaultLocked(ctx, reason, actor, ""), nil
}

// UnlockVault verifies owner authorization and unwraps the sealed master key back into memory.
func (s *Service) UnlockVault(ctx context.Context, password string) (VaultLockStatus, error) {
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return VaultLockStatus{}, errors.New("custody store closed")
	}
	if !s.checkIdleLockLocked(ctx) {
		s.lastActivityAt = s.now().UTC()
		st := s.vaultLockStatusLocked()
		s.mu.Unlock()
		return st, nil
	}
	s.mu.Unlock()

	hasOwner, err := s.HasOwnerAuth(ctx)
	if err != nil {
		return VaultLockStatus{}, err
	}
	hasPasskeys, err := s.HasOwnerPasskeys(ctx)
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
	} else if s.cfg.RequireOwnerAuth || hasPasskeys {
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
	clear(s.masterKey)
	s.masterKey = masterKey
	s.kekProtection = kekProt
	s.vaultLocked = false
	s.rpcCacheBlocked.Store(false)
	s.vaultLockedAt = 0
	s.vaultLockedReason = ""
	s.lastActivityAt = s.now().UTC()
	_ = s.appendAuditLocked(ctx, "global", "vault_unlocked", "owner", "Unlocked custody vault and restored master key in memory", "")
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
	if _, err := s.db.ExecContext(ctx, `UPDATE signer_meta SET idle_lock_minutes = ? WHERE id = 1`, minutes); err != nil {
		return VaultLockStatus{}, err
	}
	s.idleLockAfter = time.Duration(minutes) * time.Minute
	if !s.vaultLocked {
		s.lastActivityAt = s.now().UTC()
	}
	_ = s.appendAuditLocked(ctx, "global", "vault_idle_lock_updated", firstStr(actor, "owner"), fmt.Sprintf("Set custody vault idle auto-lock to %d minutes", minutes), "")
	s.signalIdleWatcher()
	return s.vaultLockStatusLocked(), nil
}
