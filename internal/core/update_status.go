package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"runtime"
	"strings"
	"time"
)

var ErrCorePaused = errors.New("core metadata paused for update")

func metadataWriteError(e error) error {
	if e != nil && strings.Contains(e.Error(), ErrCorePaused.Error()) {
		return ErrCorePaused
	}
	return e
}

type snapshotReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// UpdateStatus is an observation, never an installation receipt or a grant.
// It deliberately excludes owner inventory, financial counters and recovery
// images. The app-owned pause and the public signer reply are sampled separately.
type UpdateStatus struct {
	Version            int                `json:"version"`
	ObservedAt         time.Time          `json:"observedAt"`
	ReadOnly           bool               `json:"readOnly"`
	State              string             `json:"state"`
	Core               UpdateCoreStatus   `json:"core"`
	Signer             UpdateSignerStatus `json:"signer"`
	Guidance           []UpdateGuidance   `json:"guidance"`
	WalletSigner       bool               `json:"walletSigner"`
	FinancialExecution bool               `json:"financialExecution"`
	AutomaticUpdates   bool               `json:"automaticUpdates"`
}
type UpdateCoreStatus struct {
	Phase    string `json:"phase"`
	IntentID string `json:"intentId,omitempty"`
}
type UpdateSignerStatus struct {
	State            string `json:"state"`
	Locked           *bool  `json:"locked"`
	UpdateHeld       *bool  `json:"updateHeld"`
	RecoveryRequired *bool  `json:"recoveryRequired"`
}
type UpdateGuidance struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Command string `json:"command,omitempty"`
}

func (s *Store) ReadUpdateStatus(ctx context.Context) UpdateStatus {
	v := UpdateStatus{Version: 1, ReadOnly: true, Core: UpdateCoreStatus{Phase: "idle"}, Signer: UpdateSignerStatus{State: "not-configured"}}
	v.ObservedAt = s.now().UTC()
	if s != nil {
		s.custodyMu.Lock()
		sockPath := strings.TrimSpace(s.custodySocketPath)
		unavailReason := strings.TrimSpace(s.custodyUnavailableReason)
		s.custodyMu.Unlock()
		switch {
		case sockPath != "":
			probeCtx := ctx
			if probeCtx == nil {
				probeCtx = context.Background()
			}
			probeCtx, cancel := context.WithTimeout(probeCtx, 2*time.Second)
			svc, err := s.custodyBackend()
			if err == nil && svc != nil {
				if sec, secErr := svc.SecurityStatus(probeCtx); secErr == nil {
					locked := sec.VaultLocked
					updateHeld := s.HasInFlightMiningExecution() || sec.MiningCompatibility.Check() != nil || sec.PendingTransactions
					recoveryRequired := false
					v.Signer = UpdateSignerStatus{
						State:            "available",
						Locked:           &locked,
						UpdateHeld:       &updateHeld,
						RecoveryRequired: &recoveryRequired,
					}
				} else {
					v.Signer = UpdateSignerStatus{State: "unavailable"}
				}
			} else {
				v.Signer = UpdateSignerStatus{State: "unavailable"}
			}
			cancel()
		case unavailReason != "":
			v.Signer = UpdateSignerStatus{State: "unavailable"}
		}
	}
	switch {
	case v.Core.Phase == "unavailable":
		v.State = "unavailable"
	case v.Signer.RecoveryRequired != nil && *v.Signer.RecoveryRequired:
		v.State = "recovery-required"
	case v.Core.Phase == "paused":
		v.State = "paused"
	case v.Signer.State == "unavailable":
		v.State = "unavailable"
	case v.Signer.UpdateHeld != nil && *v.Signer.UpdateHeld:
		v.State = "signer-held"
	case v.Signer.State == "not-configured":
		v.State = "not-configured"
	default:
		v.State = "observed"
	}
	v.Guidance = []UpdateGuidance{
		{Code: "scope", Message: "Read-only observations can change independently. This is not proof of an installed or latest release."},
	}
	if v.Core.Phase == "unavailable" {
		v.Guidance = append(v.Guidance, UpdateGuidance{Code: "core-unavailable", Message: "Core pause metadata could not be verified. Preserve existing state and use the owner terminal to diagnose; do not reset or restore a database."})
	} else if v.Core.Phase == "paused" {
		v.Guidance = append(v.Guidance, UpdateGuidance{Code: "paused", Message: "Core metadata writes are paused. Keep this instance and its recovery files. Review the existing intent in the protected owner terminal before retrying the same operation."})
	} else if v.Core.Phase == "released" {
		v.Guidance = append(v.Guidance, UpdateGuidance{Code: "released", Message: "The core metadata fence was released. This app-owned record does not prove signer completion or permit trading."})
	}
	switch v.Signer.State {
	case "not-configured":
		message := "No managed signer is configured for this core. An ordinary installation has no wallet custody."
		if s.unconfiguredProtectedSigner {
			message = "No wallet network is configured. Signer files and recovery holds have not been checked by this view."
		}
		v.Guidance = append(v.Guidance, UpdateGuidance{Code: "not-configured", Message: message})
	case "unavailable":
		v.Guidance = append(v.Guidance, UpdateGuidance{Code: "signer-unavailable", Message: "The configured signer did not return supported public status. Its lock, update hold and recovery state are unknown. Reconnect to the existing services and refresh; do not create a replacement wallet."})
	case "available":
		if *v.Signer.UpdateHeld {
			v.Guidance = append(v.Guidance, UpdateGuidance{Code: "signer-held", Message: "The signer reports an update or storage hold. Public status cannot identify its installation phase or clear it. Inspect current owner inventory before choosing recovery."})
		}
		if *v.Signer.RecoveryRequired {
			v.Guidance = append(v.Guidance, UpdateGuidance{Code: "recovery-required", Message: "The signer reports a recovery hold. Key-only recovery cannot reconstruct financial history. Preserve keys, original records, counters and holds; never restore old signer databases or unlock automatically."})
		}
		if !*v.Signer.UpdateHeld && !*v.Signer.RecoveryRequired {
			v.Guidance = append(v.Guidance, UpdateGuidance{Code: "signer-available", Message: "Custody signer is reachable. Vault lock and update hold observations reflect live signer status."})
		}
	}
	if issue := s.miningStartupIssue.Load(); issue != nil {
		v.State = "unavailable"
		v.Guidance = append(v.Guidance, UpdateGuidance{Code: "mining-startup", Message: *issue})
	}
	return v
}

// RestartProbePath adds aggregate readiness only to explicit local maintenance reads.
const RestartProbePath = "/api/v1/health?restart=check"

func (s *Store) restartReadiness(ctx context.Context) (ready, protected bool) {
	if s.restorePending.Load() {
		return false, false
	}
	ready, protected = s.restartWork(ctx)
	return ready && !s.restorePending.Load(), protected
}

func (s *Store) restartWork(ctx context.Context) (ready, protected bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if s.closing.Load() || s.miningStartupIssue.Load() != nil || s.HasInFlightMiningExecution() {
		return false, false
	}
	s.custodyMu.Lock()
	offline := s.custodyUnavailableReason != "" || s.unconfiguredProtectedSigner
	attached := s.custodySocketPath != "" || s.custodySvc != nil || s.custodyClient != nil
	s.custodyMu.Unlock()
	if offline || !attached && s.hasCustodyState() {
		return false, false
	}
	if attached {
		svc, err := s.custodyBackend()
		if err != nil || svc == nil {
			return false, false
		}
		sec, err := svc.SecurityStatus(ctx)
		if err != nil || sec.MiningCompatibility.Check() != nil || !sec.AuditAnchorValid {
			return false, false
		}
		protected = sec.ProtectedProcess()
		if sec.PendingTransactions || sec.ProcessIsolated && !protected {
			return false, protected
		}
	}
	return s.tradeSlot.current.Load().RestartReady(ctx, s.dir) && s.taskSlot.current.Load().RestartReady(ctx, s.dir) && ctx.Err() == nil, protected
}

// Only the local socket or the Linux root updater can hold admission closed.
// Closing the request on a failed stop releases the lock. Server shutdown
// cancels the request only after the periodic producers have been joined.
func (h *HTTPHandler) holdRestart(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost || r.URL.Path != "/api/v1/health" || r.URL.Query().Get("restart") != "hold" {
		return false
	}
	ctx := r.Context()
	trusted := ctx.Value(privateIPCKey{}) == true
	if !trusted && runtime.GOOS == "linux" && h.hosts[r.Host] && r.Host != h.publicHost && r.Header.Get("Origin") == "" {
		local, _ := ctx.Value(http.LocalAddrContextKey).(*net.TCPAddr)
		remote, err := net.ResolveTCPAddr("tcp", r.RemoteAddr)
		if local != nil && err == nil && remote.IP.IsLoopback() {
			uid, found, e := linuxLoopbackPeerUID(remote, local)
			trusted = e == nil && found && uid == 0
		}
	}
	if !trusted || ctx.Value(remoteIdentityKey{}) != nil || r.Header.Get("X-Fased-Instance") == "" || r.Header.Get("X-Fased-Instance") != h.store.instanceID {
		writeError(w, 403, "local update identity required")
		return true
	}
	release, err := h.store.beginMaintenance(ctx, h)
	if err != nil {
		writeError(w, 409, "maintenance busy")
		return true
	}
	defer release()
	health := h.store.Health()
	health.Capabilities["restartReady"], health.Capabilities["protectedSigner"] = h.store.restartWork(ctx)
	if !health.Capabilities["restartReady"] {
		writeError(w, 409, "restart deferred")
		return true
	}
	send := func() bool {
		w.Header().Set("X-Fased-Drain", "held")
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(health) == nil && http.NewResponseController(w).Flush() == nil
	}
	if mode := r.Header.Get("X-Fased-Paper-Drill"); mode != "" {
		if mode != "close-v1" || ctx.Value(privateIPCKey{}) != true || !health.Capabilities["protectedSigner"] || h.store.paperDrill == nil {
			writeError(w, 409, "Paper drill unavailable")
			return true
		}
		sent := false
		_ = h.store.paperDrill(ctx, func() {
			sent = true
			w.Header().Set("X-Fased-Paper-Drill", "pending-close")
			if send() {
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
				}
			}
		})
		if !sent {
			writeError(w, 409, "Paper drill deferred")
		}
	} else if send() {
		<-ctx.Done()
	}
	return true
}

func (c *SelfUpdateController) restartSafety() (ready, protected bool) {
	if c.cfg.CanRestartSafely != nil && !c.cfg.CanRestartSafely() {
		return false, false
	}
	if c.store == nil {
		return true, false
	}
	return c.store.restartReadiness(context.Background())
}

func (c *SelfUpdateController) drainForUpdate(ctx context.Context) (func(), bool, error) {
	var release func()
	if c.store != nil {
		var err error
		release, err = c.store.beginMaintenance(ctx, c.handler)
		if err != nil {
			return nil, false, err
		}
	}
	ready, protected := c.checkHeld(ctx)
	if !ready {
		if release != nil {
			release()
		}
		return nil, false, errors.New("protected activity or unresolved restart checks, deferring update")
	}
	if release == nil {
		return nil, protected, nil
	}
	c.store.updateHeld.Store(true)
	return func() { c.store.updateHeld.Store(false); release() }, protected, nil
}

func (c *SelfUpdateController) checkHeld(ctx context.Context) (bool, bool) {
	if ctx.Err() != nil || c.cfg.CanRestartSafely != nil && !c.cfg.CanRestartSafely() {
		return false, false
	}
	if c.store == nil {
		return true, false
	}
	return c.store.restartWork(ctx)
}

func (c *SelfUpdateController) restartAfterDrain(release func(), required bool) {
	defer recoverBackgroundPanic("self-update-restart")
	if release != nil {
		defer release()
	}
	if !waitDelay(c.runCtx, c.cfg.RestartDelay) {
		return
	}
	if ready, protected := c.checkHeld(c.runCtx); !ready || required && !protected {
		c.mu.Lock()
		c.status.Restarting = false
		c.status.Phase = "error"
		c.status.LastError = "Verified update staged. Restart deferred until protected activity is resolved."
		c.mu.Unlock()
		return
	}
	c.cfg.OnRestart(c.exePath)
	if release != nil {
		<-c.runCtx.Done()
	}
}
